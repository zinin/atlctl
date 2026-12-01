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
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:     "add INSTANCE_URL ALIAS_URL",
			Short:   "Add an alias URL that maps links to INSTANCE_URL (tokens are never sent to aliases)",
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
				cfg, err := a.loadConfig()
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
				cfg, err := a.loadConfig()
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
