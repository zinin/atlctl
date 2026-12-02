package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func newConfigCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect configuration path, redacted config, and instance aliases",
		Long:  "Inspect the active config.yaml location, view a token-redacted copy of the configuration, and manage alternative host aliases for instances.",
	}
	cmd.AddCommand(
		newConfigShowCmd(a),
		newConfigPathCmd(a),
		newConfigAliasCmd(a),
	)
	return cmd
}

func newConfigShowCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "show",
		Short:   "Print config.yaml with tokens replaced by <set>/<missing>",
		Long:    "Render the active configuration (from config.yaml or the ATLCTL_URL environment profile) as YAML with every token replaced by <set> or <missing>. Safe to share in logs or agent context.",
		Example: "  atlctl config show",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			redacted, err := cfg.RedactedYAML()
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", "", map[string]any{
					"path": cfg.Path,
					"yaml": redacted,
				})
			}
			return w.WriteText(redacted)
		},
	}
}

func newConfigPathCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "path",
		Short:   "Print the active config.yaml path",
		Long:    "Print the resolved config file path using precedence --config > ATLCTL_CONFIG > OS default directory.",
		Example: "  atlctl config path",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			p, err := a.configPath()
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", "", map[string]any{"path": p})
			}
			return w.WriteText(p + "\n")
		},
	}
}

func newConfigAliasCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "alias",
		Short: "Manage alternative URL aliases for an instance",
		Long:  "Add or remove alternative URL aliases for an instance in config.yaml so pasted links on legacy or secondary hostnames resolve to the primary instance URL without sending tokens to the alias.",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:     "add INSTANCE_URL ALIAS_URL",
			Short:   "Add an alias URL that maps links to INSTANCE_URL (tokens are never sent to aliases)",
			Long:    "Register ALIAS_URL as an alias of INSTANCE_URL in config.yaml. Rejects aliases matching INSTANCE_URL itself (exit 2) or conflicting with another instance (exit 3).",
			Example: "  atlctl config alias add https://wiki.work.example.com https://confluence.work.example.com",
			Args:    cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				instURL, err := config.NormalizeURL(args[0])
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
				}
				aliasURL, err := config.NormalizeURL(args[1])
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
				}
				if config.SameHostIgnoreScheme(instURL, aliasURL) {
					return output.NewError(output.ExitUsage, "invalid_alias",
						fmt.Sprintf("alias %s matches instance URL %s itself", aliasURL, instURL),
						"specify a different host or path as an alias")
				}
				cfg, err := a.loadConfigFile()
				if err != nil {
					return err
				}
				if _, err := cfg.EnsureInstance(instURL); err != nil {
					return err
				}
				inst := cfg.Instances[instURL]
				if !slices.Contains(inst.Aliases, aliasURL) {
					inst.Aliases = append(inst.Aliases, aliasURL)
					cfg.Instances[instURL] = inst
				}
				if err := cfg.Save(); err != nil {
					return err
				}
				w := a.writer()
				if w.JSON {
					return w.WriteJSON("", instURL, map[string]any{"instance": instURL, "alias": aliasURL, "action": "added"})
				}
				return w.WriteText(fmt.Sprintf("Added alias %s -> %s.\n", aliasURL, instURL))
			},
		},
		&cobra.Command{
			Use:     "remove INSTANCE_URL ALIAS_URL",
			Short:   "Remove an alias URL from INSTANCE_URL",
			Long:    "Remove ALIAS_URL (matched ignoring http/https scheme) from INSTANCE_URL in config.yaml. Exits 4 if the instance or alias is not found.",
			Example: "  atlctl config alias remove https://wiki.work.example.com https://confluence.work.example.com",
			Args:    cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				instURL, err := config.NormalizeURL(args[0])
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
				}
				aliasURL, err := config.NormalizeURL(args[1])
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
				}
				cfg, err := a.loadConfigFile()
				if err != nil {
					return err
				}
				inst, ok := cfg.Instances[instURL]
				if !ok {
					return output.NewError(output.ExitNotFound, "instance_not_found", fmt.Sprintf("instance %s not found", instURL), "")
				}
				before := len(inst.Aliases)
				inst.Aliases = slices.DeleteFunc(inst.Aliases, func(s string) bool {
					return config.SameHostIgnoreScheme(s, aliasURL)
				})
				if len(inst.Aliases) == before {
					return output.NewError(output.ExitNotFound, "alias_not_found", fmt.Sprintf("alias %s not found on %s", aliasURL, instURL), "")
				}
				cfg.Instances[instURL] = inst
				if err := cfg.Save(); err != nil {
					return err
				}
				w := a.writer()
				if w.JSON {
					return w.WriteJSON("", instURL, map[string]any{"instance": instURL, "alias": aliasURL, "action": "removed"})
				}
				return w.WriteText(fmt.Sprintf("Removed alias %s from %s.\n", aliasURL, instURL))
			},
		},
	)
	return cmd
}
