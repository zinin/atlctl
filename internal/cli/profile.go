package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/attach"
	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

func newProfileCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Manage atlctl profiles and directory bindings",
	}
	cmd.AddCommand(
		newProfileListCmd(a),
		newProfileResolveCmd(a),
		newProfileAddCmd(a),
		newProfileRemoveCmd(a),
		newProfileUseCmd(a),
		newProfileUnuseCmd(a),
		newProfileDefaultCmd(a),
	)
	return cmd
}

func newProfileListCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "List configured profiles and active directory binding",
		Example: "  atlctl profile list\n  atlctl profile list --json",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			cwd := a.cwd()
			foldCase := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
			activeProf, activeRule := "", ""
			if dp, _, ok := profile.MatchDirProfile(cfg, cwd, foldCase); ok {
				activeProf, activeRule = dp, "dir"
			} else if cfg.DefaultProfile != "" {
				activeProf, activeRule = cfg.DefaultProfile, "default"
			}

			type item struct {
				Name        string   `json:"name"`
				Default     bool     `json:"default"`
				Active      bool     `json:"active"`
				ActiveRule  string   `json:"active_rule,omitempty"`
				Jira        string   `json:"jira,omitempty"`
				Confluence  string   `json:"confluence,omitempty"`
				Description string   `json:"description,omitempty"`
				Paths       []string `json:"paths"`
			}
			names := cfg.OrderedProfiles()
			items := make([]item, 0, len(names))
			tbl := output.Table{
				Headers: []string{"NAME", "ACTIVE", "JIRA", "CONFLUENCE", "DESCRIPTION", "PATHS"},
			}
			for _, name := range names {
				p := cfg.Profiles[name]
				isDef := name == cfg.DefaultProfile
				isActive := name == activeProf
				rule := ""
				if isActive {
					rule = activeRule
				}
				paths := p.Paths
				if paths == nil {
					paths = []string{}
				}
				items = append(items, item{
					Name:        name,
					Default:     isDef,
					Active:      isActive,
					ActiveRule:  rule,
					Jira:        p.Jira,
					Confluence:  p.Confluence,
					Description: p.Description,
					Paths:       paths,
				})
				displayName := name
				if isDef {
					displayName += "*"
				}
				jiraHost := "—"
				if p.Jira != "" {
					jiraHost = config.DisplayHost(p.Jira)
				}
				wikiHost := "—"
				if p.Confluence != "" {
					wikiHost = config.DisplayHost(p.Confluence)
				}
				activeStr := ""
				if isActive {
					activeStr = rule
				}
				tbl.Rows = append(tbl.Rows, []string{
					displayName,
					activeStr,
					jiraHost,
					wikiHost,
					p.Description,
					strings.Join(p.Paths, ", "),
				})
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", "", map[string]any{
					"active_profile": activeProf,
					"active_rule":    activeRule,
					"profiles":       items,
				})
			}
			if len(items) == 0 {
				return w.WriteText("No profiles configured.\n")
			}
			var b strings.Builder
			if activeProf != "" {
				fmt.Fprintf(&b, "Active profile in %s: %s (%s)\n\n", cwd, activeProf, activeRule)
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
}

func newProfileResolveCmd(a *app) *cobra.Command {
	var productFlag string
	cmd := &cobra.Command{
		Use:     "resolve [TARGET]",
		Short:   "Explain which profile and instance would be selected for a target",
		Example: "  atlctl profile resolve\n  atlctl profile resolve PROJ-123\n  atlctl profile resolve https://wiki.example.com/pages/viewpage.action?pageId=123 --product confluence",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			target := ""
			if len(args) == 1 {
				target = args[0]
			}

			req := profile.ResolveRequest{
				ExplicitProfile: a.effectiveProfile(),
				CWD:             a.cwd(),
			}
			prod := strings.ToLower(strings.TrimSpace(productFlag))
			switch prod {
			case "":
				if target != "" {
					if jt, err := profile.ParseJiraTarget(target); err == nil {
						req.Product = profile.ProductJira
						req.TargetURL = jt.RawURL
						req.ProjectKey = jt.ProjectKey
					} else if ct, err := profile.ParseConfluenceTarget(target); err == nil {
						req.Product = profile.ProductConfluence
						req.TargetURL = ct.RawURL
					} else {
						return output.NewError(output.ExitUsage, "invalid_target",
							fmt.Sprintf("cannot determine product for target %q", target),
							"pass --product jira or --product confluence")
					}
				} else {
					req.Product = profile.ProductJira
				}
			case "jira":
				req.Product = profile.ProductJira
				if target != "" {
					jt, err := profile.ParseJiraTarget(target)
					if err != nil {
						return err
					}
					req.TargetURL = jt.RawURL
					req.ProjectKey = jt.ProjectKey
				}
			case "confluence", "wiki":
				req.Product = profile.ProductConfluence
				if target != "" {
					ct, err := profile.ParseConfluenceTarget(target)
					if err != nil {
						return err
					}
					req.TargetURL = ct.RawURL
				}
			default:
				return output.NewError(output.ExitUsage, "invalid_product", fmt.Sprintf("unknown product %q (use jira or confluence)", prod), "")
			}

			res, err := a.newResolver(cfg).Resolve(cmd.Context(), req)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"product":   string(req.Product),
					"profile":   res.ProfileName,
					"instance":  res.InstanceURL,
					"rule":      res.Rule,
					"detail":    res.Detail,
					"has_token": !res.Instance.Token.IsEmpty(),
					"read_only": res.Instance.ReadOnly,
				})
			}
			tokenState := "set"
			if res.Instance.Token.IsEmpty() {
				tokenState = "missing"
			}
			return w.WriteText(fmt.Sprintf("Profile:  %s\nProduct:  %s\nInstance: %s\nRule:     %s (%s)\nToken:    %s\nReadOnly: %v\n",
				res.ProfileName, req.Product, res.InstanceURL, res.Rule, res.Detail, tokenState, res.Instance.ReadOnly))
		},
	}
	cmd.Flags().StringVar(&productFlag, "product", "", "Product to resolve (jira|confluence)")
	return cmd
}

func newProfileAddCmd(a *app) *cobra.Command {
	var desc, jiraURL, confURL string
	var paths []string
	var makeDefault bool
	cmd := &cobra.Command{
		Use:     "add NAME",
		Short:   "Create or update a profile",
		Example: "  atlctl profile add personal --description \"Personal\" --jira https://jira.example.com --confluence https://wiki.example.com --default",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if !config.IsValidProfileName(name) {
				return output.NewError(output.ExitUsage, "invalid_profile_name",
					fmt.Sprintf("invalid profile name %q (allowed: lowercase letters, digits, _, -; max 32 chars)", name), "")
			}
			cfg, err := a.loadConfigOrEmpty()
			if err != nil {
				return err
			}
			prof := cfg.Profiles[name]
			if desc != "" {
				prof.Description = desc
			}
			var missingTokens []string
			if jiraURL != "" {
				norm, err := config.NormalizeURL(jiraURL)
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
				}
				prof.Jira = norm
				if _, err := cfg.EnsureInstance(norm); err != nil {
					return err
				}
				if cfg.Instances[norm].Token.IsEmpty() {
					missingTokens = append(missingTokens, norm)
				}
			}
			if confURL != "" {
				norm, err := config.NormalizeURL(confURL)
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
				}
				prof.Confluence = norm
				if _, err := cfg.EnsureInstance(norm); err != nil {
					return err
				}
				if cfg.Instances[norm].Token.IsEmpty() && !slices.Contains(missingTokens, norm) {
					missingTokens = append(missingTokens, norm)
				}
			}
			for _, p := range paths {
				if p = strings.TrimSpace(p); p != "" && !slices.Contains(prof.Paths, p) {
					prof.Paths = append(prof.Paths, p)
				}
			}
			if prof.Jira == "" && prof.Confluence == "" {
				return output.NewError(output.ExitUsage, "missing_product",
					"specify at least one of --jira or --confluence", "")
			}
			cfg.Profiles[name] = prof
			if !slices.Contains(cfg.ProfileOrder, name) {
				cfg.ProfileOrder = append(cfg.ProfileOrder, name)
			}
			if makeDefault {
				cfg.DefaultProfile = name
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(name, "", map[string]any{
					"profile":        name,
					"jira":           prof.Jira,
					"confluence":     prof.Confluence,
					"default":        cfg.DefaultProfile == name,
					"missing_tokens": missingTokens,
				})
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Saved profile %q to %s\n", name, cfg.Path)
			for _, u := range missingTokens {
				fmt.Fprintf(&b, "Next step (user terminal): atlctl auth login %s\n", u)
			}
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().StringVar(&desc, "description", "", "Human-readable profile description")
	cmd.Flags().StringVar(&jiraURL, "jira", "", "Jira DC base URL")
	cmd.Flags().StringVar(&confURL, "confluence", "", "Confluence DC base URL")
	cmd.Flags().StringArrayVar(&paths, "path", nil, "Directory bound to this profile (repeatable)")
	cmd.Flags().BoolVar(&makeDefault, "default", false, "Set as default profile")
	return cmd
}

func newProfileRemoveCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "remove NAME",
		Short:   "Remove a profile (preserves stored instance tokens)",
		Example: "  atlctl profile remove work",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			if _, ok := cfg.Profiles[name]; !ok {
				return output.NewError(output.ExitNotFound, "profile_not_found", fmt.Sprintf("profile %q not found", name), "")
			}
			delete(cfg.Profiles, name)
			cfg.ProfileOrder = slices.DeleteFunc(cfg.ProfileOrder, func(s string) bool { return s == name })
			if cfg.DefaultProfile == name {
				cfg.DefaultProfile = ""
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", "", map[string]any{"removed": name})
			}
			return w.WriteText(fmt.Sprintf("Removed profile %q (instance records preserved; use 'atlctl auth logout URL' to remove tokens).\n", name))
		},
	}
}

func newProfileUseCmd(a *app) *cobra.Command {
	var dirFlag string
	cmd := &cobra.Command{
		Use:     "use NAME",
		Short:   "Bind a directory (default: enclosing git root or cwd) to a profile",
		Example: "  atlctl profile use work\n  atlctl profile use personal --path ~/src/home-lab",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			prof, ok := cfg.Profiles[name]
			if !ok {
				return output.NewError(output.ExitConfig, "profile_not_found", fmt.Sprintf("profile %q does not exist", name), "")
			}
			targetDir := strings.TrimSpace(dirFlag)
			if targetDir == "" {
				targetDir = attach.GitRootOrCWD(a.cwd())
			} else {
				exp, err := config.ExpandHome(targetDir)
				if err != nil {
					return err
				}
				if abs, err := filepath.Abs(exp); err == nil {
					targetDir = abs
				}
			}
			targetNorm := canonicalBindPath(targetDir)
			// Remove the same path from any other profile (§11.2).
			for otherName, other := range cfg.Profiles {
				if otherName == name {
					continue
				}
				filtered := make([]string, 0, len(other.Paths))
				for _, p := range other.Paths {
					if canonicalBindPath(p) != targetNorm {
						filtered = append(filtered, p)
					}
				}
				if len(filtered) != len(other.Paths) {
					other.Paths = filtered
					cfg.Profiles[otherName] = other
				}
			}
			already := false
			for _, p := range prof.Paths {
				if canonicalBindPath(p) == targetNorm {
					already = true
					break
				}
			}
			if !already {
				prof.Paths = append(prof.Paths, targetDir)
				cfg.Profiles[name] = prof
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(name, "", map[string]any{"profile": name, "path": targetDir})
			}
			return w.WriteText(fmt.Sprintf("Bound %s to profile %q.\n", targetDir, name))
		},
	}
	cmd.Flags().StringVar(&dirFlag, "path", "", "Directory to bind (default: git root or current directory)")
	return cmd
}

func newProfileUnuseCmd(a *app) *cobra.Command {
	var dirFlag string
	cmd := &cobra.Command{
		Use:     "unuse",
		Short:   "Remove a directory binding from profiles",
		Example: "  atlctl profile unuse\n  atlctl profile unuse --path ~/src/home-lab",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			targetDir := strings.TrimSpace(dirFlag)
			if targetDir == "" {
				targetDir = attach.GitRootOrCWD(a.cwd())
			} else if exp, err := config.ExpandHome(targetDir); err == nil {
				if abs, err := filepath.Abs(exp); err == nil {
					targetDir = abs
				}
			}
			targetNorm := canonicalBindPath(targetDir)
			removedFrom := ""
			for name, prof := range cfg.Profiles {
				filtered := make([]string, 0, len(prof.Paths))
				for _, p := range prof.Paths {
					if canonicalBindPath(p) == targetNorm {
						removedFrom = name
						continue
					}
					filtered = append(filtered, p)
				}
				if len(filtered) != len(prof.Paths) {
					prof.Paths = filtered
					cfg.Profiles[name] = prof
				}
			}
			if removedFrom == "" {
				return output.NewError(output.ExitNotFound, "binding_not_found",
					fmt.Sprintf("directory %s is not bound to any profile", targetDir), "")
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", "", map[string]any{"unbound_path": targetDir, "profile": removedFrom})
			}
			return w.WriteText(fmt.Sprintf("Removed binding %s from profile %q.\n", targetDir, removedFrom))
		},
	}
	cmd.Flags().StringVar(&dirFlag, "path", "", "Directory to unbind (default: git root or current directory)")
	return cmd
}

func newProfileDefaultCmd(a *app) *cobra.Command {
	var unset bool
	cmd := &cobra.Command{
		Use:     "default [NAME]",
		Short:   "Set or clear the default profile",
		Example: "  atlctl profile default personal\n  atlctl profile default --unset",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			if unset {
				cfg.DefaultProfile = ""
			} else {
				if len(args) != 1 {
					return output.NewError(output.ExitUsage, "missing_profile_name", "specify a profile NAME or pass --unset", "")
				}
				if _, ok := cfg.Profiles[args[0]]; !ok {
					return output.NewError(output.ExitConfig, "profile_not_found", fmt.Sprintf("profile %q does not exist", args[0]), "")
				}
				cfg.DefaultProfile = args[0]
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", "", map[string]any{"default_profile": cfg.DefaultProfile})
			}
			if cfg.DefaultProfile == "" {
				return w.WriteText("Cleared default profile.\n")
			}
			return w.WriteText(fmt.Sprintf("Default profile set to %q.\n", cfg.DefaultProfile))
		},
	}
	cmd.Flags().BoolVar(&unset, "unset", false, "Clear default_profile")
	return cmd
}

func canonicalBindPath(raw string) string {
	exp, err := config.ExpandHome(strings.TrimSpace(raw))
	if err != nil {
		exp = raw
	}
	if abs, err := filepath.Abs(exp); err == nil {
		exp = abs
	}
	if real, err := filepath.EvalSymlinks(exp); err == nil {
		exp = real
	}
	cleaned := filepath.Clean(exp)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

// detectInstanceProduct determines whether instanceURL is Jira or Confluence from profiles
// or by probing unauthenticated serverInfo/manifest endpoints (§11.2).
func (a *app) detectInstanceProduct(ctx context.Context, cfg *config.Config, instURL string, inst config.Instance) (profile.Product, string, error) {
	if cfg != nil {
		for _, p := range cfg.Profiles {
			if p.Jira == instURL {
				return profile.ProductJira, "", nil
			}
			if p.Confluence == instURL {
				return profile.ProductConfluence, "", nil
			}
		}
	}
	hc, err := a.newHTTPClient(instURL, inst)
	if err != nil {
		return "", "", err
	}
	if si, err := a.jiraClient(hc).ServerInfo(ctx, false); err == nil && si.Version != "" {
		return profile.ProductJira, si.Version, nil
	}
	if si, err := a.confluenceClient(hc).ServerInfo(ctx); err == nil && (strings.EqualFold(si.TypeID, "confluence") || si.Version != "") {
		return profile.ProductConfluence, si.Version, nil
	}
	return "", "", output.NewError(output.ExitNetwork, "product_detect_failed",
		fmt.Sprintf("could not detect whether %s is Jira or Confluence", instURL),
		"add it to a profile first with 'atlctl profile add' or check network/VPN")
}
