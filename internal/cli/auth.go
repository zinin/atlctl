package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

func newAuthCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage Personal Access Tokens (PAT) for instances",
		Long:  "Store, verify, inspect, and remove Personal Access Tokens for Jira and Confluence Data Center instances. Tokens are stored per normalized instance URL in config.yaml (0600) and never printed.",
	}
	cmd.AddCommand(
		newAuthLoginCmd(a),
		newAuthLogoutCmd(a),
		newAuthStatusCmd(a),
	)
	return cmd
}

func newAuthLoginCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "login URL",
		Short:   "Prompt for and verify a Personal Access Token for an instance",
		Long:    "Prompts for a Personal Access Token on stdin (no echo on a TTY), verifies it against Jira or Confluence, and saves it to config.yaml (0600). Tokens are never accepted as CLI arguments.",
		Example: "  atlctl auth login https://jira.example.com",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			normURL, err := config.NormalizeURL(args[0])
			if err != nil {
				return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
			}
			cfg, err := a.loadConfigOrEmpty()
			if err != nil {
				return err
			}
			rawToken, err := a.readTokenPrompt(normURL)
			if err != nil {
				return err
			}
			if rawToken == "" {
				return output.NewError(output.ExitUsage, "empty_token", "empty token provided", "")
			}

			inst := cfg.Instances[normURL]
			prod, detectedVer, err := a.detectInstanceProduct(cmd.Context(), cfg, normURL, inst)
			if err != nil {
				return err
			}

			testInst := inst
			testInst.Token = config.NewSecret(rawToken)
			hc, err := a.newHTTPClient(normURL, testInst)
			if err != nil {
				return err
			}

			userDisplay, username, srvVer, err := a.verifyToken(cmd.Context(), prod, hc, detectedVer)
			if err != nil {
				if output.ExitCodeOf(err) == output.ExitPermission {
					return output.NewError(output.ExitPermission, "auth_failed",
						fmt.Sprintf("token rejected by %s: %v", normURL, err),
						"check that the Personal Access Token is valid and not expired")
				}
				return err
			}

			fresh, err := a.loadConfigOrEmpty()
			if err != nil {
				return err
			}
			store := &config.ConfigTokenStore{Cfg: fresh}
			if err := store.Set(normURL, config.NewSecret(rawToken)); err != nil {
				return err
			}
			if err := fresh.Save(); err != nil {
				return err
			}
			if prod == profile.ProductJira {
				if cachePath, cerr := config.DefaultCachePath(a.rt.LookupEnv); cerr == nil {
					if pc, lerr := profile.LoadProjectCache(cachePath); lerr == nil && pc.Invalidate(normURL) {
						_ = pc.Save()
					}
				}
			}

			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", normURL, map[string]any{
					"instance":     normURL,
					"product":      string(prod),
					"username":     username,
					"display_name": userDisplay,
					"version":      srvVer,
				})
			}
			verPart := ""
			if srvVer != "" {
				verPart = " " + srvVer
			}
			return w.WriteText(fmt.Sprintf("logged in as %s on %s%s\n",
				output.FormatUser(userDisplay, username), prod, verPart))
		},
	}
}

func (a *app) readTokenPrompt(instanceURL string) (string, error) {
	if f, ok := a.rt.In.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		_, _ = fmt.Fprintf(a.rt.Err, "Personal Access Token for %s: ", instanceURL)
		raw, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(a.rt.Err)
		if err != nil {
			return "", output.WrapError(output.ExitError, "read_token_failed", fmt.Sprintf("read token: %v", err), "", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	scanner := bufio.NewScanner(a.rt.In)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text()), nil
	}
	if err := scanner.Err(); err != nil {
		return "", output.WrapError(output.ExitError, "read_token_failed", fmt.Sprintf("read token from stdin: %v", err), "", err)
	}
	return "", nil
}

func (a *app) verifyToken(ctx context.Context, prod profile.Product, hc *httpx.Client, fallbackVersion string) (displayName, username, srvVer string, err error) {
	switch prod {
	case profile.ProductJira:
		jc := a.jiraClient(hc)
		me, err := jc.Myself(ctx)
		if err != nil {
			return "", "", "", withAuthHint(err, hc.BaseURL())
		}
		ver := fallbackVersion
		if si, serr := jc.ServerInfo(ctx, true); serr == nil && si.Version != "" {
			ver = si.Version
		}
		return me.DisplayName, me.Username, ver, nil
	case profile.ProductConfluence:
		cc := a.confluenceClient(hc)
		me, _, err := cc.CurrentUser(ctx)
		if err != nil {
			return "", "", "", withAuthHint(err, hc.BaseURL())
		}
		ver := fallbackVersion
		if ver == "" {
			if si, serr := cc.ServerInfo(ctx); serr == nil && si.Version != "" {
				ver = si.Version
			}
		}
		return me.DisplayName, me.Username, ver, nil
	default:
		return "", "", "", fmt.Errorf("unknown product %q", prod)
	}
}

func newAuthLogoutCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "logout URL",
		Short:   "Remove stored Personal Access Token for an instance",
		Long:    "Remove the stored Personal Access Token for the normalized instance URL in config.yaml while keeping the instance entry and profile references intact. Exits 0 even when no token was stored.",
		Example: "  atlctl auth logout https://jira.example.com",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			normURL, err := config.NormalizeURL(args[0])
			if err != nil {
				return output.WrapError(output.ExitUsage, "invalid_url", err.Error(), "", err)
			}
			cfg, err := a.loadConfigFile()
			if err != nil {
				return err
			}
			existing, hasInst := cfg.Instances[normURL]
			if !hasInst || existing.Token.IsEmpty() {
				w := a.writer()
				if w.JSON {
					return w.WriteJSON("", normURL, map[string]any{"instance": normURL, "logged_out": false})
				}
				return w.WriteText(fmt.Sprintf("No token stored for %s.\n", normURL))
			}
			store := &config.ConfigTokenStore{Cfg: cfg}
			if err := store.Delete(normURL); err != nil {
				return err
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", normURL, map[string]any{"instance": normURL, "logged_out": true})
			}
			return w.WriteText(fmt.Sprintf("Removed token for %s.\n", normURL))
		},
	}
}

func newAuthStatusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Check token presence and validity across all configured instances",
		Long:    "Verify stored tokens for every instance known from profiles or instances in config.yaml (or the ATLCTL_URL environment profile) by querying Jira /rest/api/2/myself or Confluence /rest/api/user/current. Never prints token values.",
		Example: "  atlctl auth status\n  atlctl auth status --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			urls := allKnownInstances(cfg)
			type statusRow struct {
				Instance string `json:"instance"`
				Product  string `json:"product,omitempty"`
				HasToken bool   `json:"has_token"`
				Valid    bool   `json:"valid"`
				User     string `json:"user,omitempty"`
				Version  string `json:"version,omitempty"`
				Error    string `json:"error,omitempty"`
			}
			rows := make([]statusRow, 0, len(urls))
			tbl := output.Table{Headers: []string{"INSTANCE", "PRODUCT", "TOKEN", "STATUS", "USER", "VERSION"}}

			for _, u := range urls {
				inst := cfg.Instances[u]
				prod, detectedVer, derr := a.detectInstanceProduct(cmd.Context(), cfg, u, inst)
				row := statusRow{
					Instance: u,
					Product:  string(prod),
					HasToken: !inst.Token.IsEmpty(),
					Version:  detectedVer,
				}
				if inst.Token.IsEmpty() {
					row.Error = "missing token"
				} else if derr != nil {
					row.Error = derr.Error()
				} else if hc, cerr := a.newHTTPClient(u, inst); cerr != nil {
					row.Error = cerr.Error()
				} else {
					dn, un, ver, verr := a.verifyToken(cmd.Context(), prod, hc, detectedVer)
					if verr != nil {
						row.Error = verr.Error()
					} else {
						row.Valid = true
						row.User = output.FormatUser(dn, un)
						row.Version = ver
					}
				}
				rows = append(rows, row)

				tokStr := "missing"
				if row.HasToken {
					tokStr = "set"
				}
				statusStr := "ok"
				if !row.Valid {
					statusStr = "error: " + row.Error
				}
				tbl.Rows = append(tbl.Rows, []string{
					config.DisplayHost(u),
					row.Product,
					tokStr,
					statusStr,
					row.User,
					row.Version,
				})
			}

			w := a.writer()
			if w.JSON {
				return w.WriteJSON("", "", map[string]any{"instances": rows})
			}
			if len(rows) == 0 {
				return w.WriteText("No instances configured.\n")
			}
			return w.WriteText(tbl.Render(""))
		},
	}
}

func allKnownInstances(cfg *config.Config) []string {
	urls := cfg.OrderedInstances()
	for _, name := range cfg.OrderedProfiles() {
		p := cfg.Profiles[name]
		if p.Jira != "" && !slices.Contains(urls, p.Jira) {
			urls = append(urls, p.Jira)
		}
		if p.Confluence != "" && !slices.Contains(urls, p.Confluence) {
			urls = append(urls, p.Confluence)
		}
	}
	return urls
}
