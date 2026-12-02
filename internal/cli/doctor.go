package cli

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

type doctorCheck struct {
	Check  string `json:"check"`
	Status string `json:"status"` // ok, warn, fail
	Detail string `json:"detail"`
}

func newDoctorCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "doctor",
		Short:   "Diagnose config, permissions, connectivity, tokens, server versions, and storage paths",
		Long:    "Run end-to-end health checks across config.yaml (or the ATLCTL_URL environment profile), file permissions, bound profile directories, instance reachability, PAT validity, server versions, baseUrl mismatches, writable cache/journal paths, and proxy settings (with credentials redacted). Exits 0 when healthy (warnings allowed) or 1 if any check fails.",
		Example: "  atlctl doctor\n  atlctl doctor --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var checks []doctorCheck
			failed := false
			add := func(name, status, detail string) {
				if status == "fail" {
					failed = true
				}
				checks = append(checks, doctorCheck{Check: name, Status: status, Detail: detail})
			}

			// 1. Config check.
			var cfg *config.Config
			if envCfg, envOK, envErr := config.LoadFromEnv(a.rt.LookupEnv); envOK {
				if envErr != nil {
					add("config", "fail", envErr.Error())
				} else {
					cfg = envCfg
					add("config", "ok", "environment profile (ATLCTL_URL)")
				}
			} else {
				cfgPath, err := a.configPath()
				if err != nil {
					add("config", "fail", err.Error())
				} else {
					loaded, cfgErr := config.Load(cfgPath)
					if cfgErr != nil {
						add("config", "fail", cfgErr.Error())
					} else {
						cfg = loaded
						add("config", "ok", fmt.Sprintf("%s (%d profile(s), %d instance(s))", cfgPath, len(cfg.Profiles), len(cfg.Instances)))
					}
				}
			}

			// 2. Profile paths check.
			if cfg != nil {
				for _, name := range cfg.OrderedProfiles() {
					p := cfg.Profiles[name]
					for _, rawPath := range p.Paths {
						exp, err := config.ExpandHome(rawPath)
						if err != nil {
							add("profile:"+name, "warn", fmt.Sprintf("cannot expand path %q: %v", rawPath, err))
							continue
						}
						if _, statErr := os.Stat(exp); statErr != nil {
							add("profile:"+name, "warn", fmt.Sprintf("bound path does not exist: %s", rawPath))
						} else {
							add("profile:"+name, "ok", fmt.Sprintf("path exists: %s", rawPath))
						}
					}
				}
			}

			// 3. Instance checks (DNS/TLS/HTTP, version, token validity, baseUrl match).
			if cfg != nil {
				for _, u := range allKnownInstances(cfg) {
					inst := cfg.Instances[u]
					label := "instance:" + config.DisplayHost(u)
					prod, verNoAuth, derr := a.detectInstanceProduct(cmd.Context(), cfg, u, inst)
					if derr != nil {
						add(label, "fail", derr.Error())
						continue
					}
					hc, cerr := a.newHTTPClient(u, inst)
					if cerr != nil {
						add(label, "fail", cerr.Error())
						continue
					}

					reportedVer := verNoAuth
					reportedBase := ""
					var probeErr error
					if prod == profile.ProductJira {
						if si, serr := a.jiraClient(hc).ServerInfo(cmd.Context(), false); serr == nil {
							if si.Version != "" {
								reportedVer = si.Version
							}
							if si.BaseURL != "" {
								reportedBase = si.BaseURL
							}
						} else {
							probeErr = serr
						}
					} else {
						if si, serr := a.confluenceClient(hc).ServerInfo(cmd.Context()); serr == nil {
							if si.Version != "" {
								reportedVer = si.Version
							}
						} else {
							probeErr = serr
						}
					}

					if inst.Token.IsEmpty() {
						if probeErr != nil && output.ExitCodeOf(probeErr) == output.ExitNetwork {
							add(label, "fail", fmt.Sprintf("unreachable: %v; token missing (run: atlctl auth login %s)", probeErr, u))
						} else {
							verPart := ""
							if reportedVer != "" {
								verPart = " " + reportedVer
							}
							add(label, "fail", fmt.Sprintf("%s%s reachable, but token missing (run: atlctl auth login %s)", prod, verPart, u))
						}
						continue
					}

					if prod == profile.ProductJira {
						jc := a.jiraClient(hc)
						me, merr := jc.Myself(cmd.Context())
						if merr != nil {
							add(label, "fail", fmt.Sprintf("auth failed: %v", merr))
							continue
						}
						if si, serr := jc.ServerInfo(cmd.Context(), true); serr == nil {
							if si.Version != "" {
								reportedVer = si.Version
							}
							if si.BaseURL != "" {
								reportedBase = si.BaseURL
							}
						}
						add(label, "ok", fmt.Sprintf("jira %s, logged in as %s", reportedVer, output.FormatUser(me.DisplayName, me.Username)))
					} else {
						cc := a.confluenceClient(hc)
						me, linksBase, merr := cc.CurrentUser(cmd.Context())
						if merr != nil {
							add(label, "fail", fmt.Sprintf("auth failed: %v", merr))
							continue
						}
						if linksBase != "" {
							reportedBase = linksBase
						}
						add(label, "ok", fmt.Sprintf("confluence %s, logged in as %s", reportedVer, output.FormatUser(me.DisplayName, me.Username)))
					}

					if reportedVer != "" && !isSupportedVersion(prod, reportedVer) {
						add(label+":version", "warn", fmt.Sprintf("%s version %s is outside tested range (Jira 9.12-11.x, Confluence 10.x)", prod, reportedVer))
					}

					if reportedBase != "" {
						if normRep, err := config.NormalizeURL(reportedBase); err == nil && !matchesConfiguredOrAlias(normRep, u, inst) {
							add(label+":baseurl", "warn", fmt.Sprintf("server reports base URL %s (differs from %s); consider: atlctl config alias add %s %s", normRep, u, u, normRep))
						}
					}
				}
			}

			// 4. Writable cache and journal directories.
			if cachePath, err := config.DefaultCachePath(a.rt.LookupEnv); err == nil {
				if werr := checkDirWritable(filepath.Dir(cachePath)); werr != nil {
					add("cache_dir", "fail", fmt.Sprintf("%s not writable: %v", filepath.Dir(cachePath), werr))
				} else {
					add("cache_dir", "ok", filepath.Dir(cachePath))
				}
			}
			if journalPath, err := config.DefaultJournalPath(a.rt.LookupEnv); err == nil {
				if werr := checkDirWritable(filepath.Dir(journalPath)); werr != nil {
					add("journal_dir", "fail", fmt.Sprintf("%s not writable: %v", filepath.Dir(journalPath), werr))
				} else {
					add("journal_dir", "ok", filepath.Dir(journalPath))
				}
			}

			// 5. Proxy info from environment (redact credentials from proxy URLs).
			var proxies []string
			for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy"} {
				if v := a.env(k); v != "" {
					if strings.EqualFold(k, "NO_PROXY") {
						proxies = append(proxies, k+"="+v)
					} else {
						proxies = append(proxies, k+"="+sanitizeProxyValue(v))
					}
				}
			}
			if len(proxies) == 0 {
				add("proxy", "ok", "none")
			} else {
				add("proxy", "ok", strings.Join(proxies, ", "))
			}

			w := a.writer()
			if w.JSON {
				_ = w.WriteJSON("", "", map[string]any{"healthy": !failed, "checks": checks})
			} else {
				tbl := output.Table{Headers: []string{"CHECK", "STATUS", "DETAIL"}}
				for _, ch := range checks {
					tbl.Rows = append(tbl.Rows, []string{ch.Check, strings.ToUpper(ch.Status), ch.Detail})
				}
				_ = w.WriteText(tbl.Render(""))
			}
			if failed {
				return output.NewError(output.ExitError, "doctor_failed", "one or more doctor checks failed", "")
			}
			return nil
		},
	}
}

func sanitizeProxyValue(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	toParse := v
	if !strings.Contains(toParse, "://") {
		toParse = "http://" + toParse
	}
	u, err := url.Parse(toParse)
	if err != nil || u.Host == "" || u.Scheme == "" {
		return "<set, unparseable>"
	}
	return u.Scheme + "://" + u.Host
}

func isSupportedVersion(prod profile.Product, ver string) bool {
	parts := strings.Split(strings.TrimSpace(ver), ".")
	if len(parts) < 2 {
		return true
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return true
	}
	if prod == profile.ProductJira {
		return (major == 9 && minor >= 12) || (major >= 10 && major <= 11)
	}
	return major == 10
}

func matchesConfiguredOrAlias(reportedURL, instURL string, inst config.Instance) bool {
	if config.SameHostIgnoreScheme(reportedURL, instURL) {
		return true
	}
	for _, a := range inst.Aliases {
		if config.SameHostIgnoreScheme(reportedURL, a) {
			return true
		}
	}
	return false
}

func checkDirWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".atlctl-write-check-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(name)
	return nil
}
