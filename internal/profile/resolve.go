package profile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

// ResolveRequest describes the contextual inputs for profile/instance selection (§7.3).
type ResolveRequest struct {
	Product         Product
	ExplicitProfile string
	TargetURL       string
	ProjectKey      string
	CWD             string
}

// Resolved holds the selected profile, instance, and trace of which rule matched.
type Resolved struct {
	ProfileName string          `json:"profile"`
	InstanceURL string          `json:"instance"`
	Instance    config.Instance `json:"-"`
	Rule        string          `json:"rule"`
	Detail      string          `json:"detail"`
}

// Resolver implements the 6-rule profile/instance resolution algorithm (§7.3).
type Resolver struct {
	Cfg           *config.Config
	Cache         *ProjectCache
	FetchProjects ProjectFetcher
	WarnOut       io.Writer
	FoldCase      bool
}

// RequireToken ensures the resolved instance has a non-empty PAT (§7.2).
func RequireToken(res Resolved) error {
	if res.Instance.Token.IsEmpty() {
		return output.NewError(
			output.ExitConfig,
			"missing_token",
			fmt.Sprintf("no token configured for %s", res.InstanceURL),
			fmt.Sprintf("ask the user to run: atlctl auth login %s", res.InstanceURL),
		)
	}
	return nil
}

// Resolve selects a profile and product instance following rules 1..6 of §7.3.
func (r *Resolver) Resolve(ctx context.Context, req ResolveRequest) (Resolved, error) {
	if r.Cfg == nil {
		return Resolved{}, output.NewError(output.ExitConfig, "no_config", "no configuration loaded",
			"ask the user to create a profile: atlctl profile add ...")
	}
	foldCase := r.FoldCase || runtime.GOOS == "windows" || runtime.GOOS == "darwin"

	// Rule 1: Explicit profile (--profile or ATLCTL_PROFILE).
	if name := strings.TrimSpace(req.ExplicitProfile); name != "" {
		prof, ok := r.Cfg.Profiles[name]
		if !ok {
			return Resolved{}, output.NewError(output.ExitConfig, "profile_not_found",
				fmt.Sprintf("profile %q does not exist", name),
				r.profilesListHint())
		}
		instURL, err := productURL(name, prof, req.Product)
		if err != nil {
			return Resolved{}, err
		}
		inst := r.Cfg.Instances[instURL]
		if req.TargetURL != "" && !matchesInstance(req.TargetURL, instURL, inst) {
			return Resolved{}, output.NewError(output.ExitConfig, "url_profile_mismatch",
				fmt.Sprintf("URL host %s does not belong to profile %q (%s)", config.DisplayHost(req.TargetURL), name, instURL),
				"omit --profile or pass the matching profile")
		}
		return Resolved{
			ProfileName: name,
			InstanceURL: instURL,
			Instance:    inst,
			Rule:        "explicit",
			Detail:      fmt.Sprintf("explicit profile %q", name),
		}, nil
	}

	// Rule 2: Target URL matching primary URL or aliases (ignoring http/https).
	if req.TargetURL != "" {
		matchedURL, detail := r.matchURLInstance(req.Product, req.TargetURL)
		if matchedURL == "" {
			return Resolved{}, output.NewError(output.ExitConfig, "instance_not_configured",
				fmt.Sprintf("instance %s is not configured for %s", config.DisplayHost(req.TargetURL), req.Product),
				"ask the user to add it with 'atlctl profile add', or add this address to its aliases with 'atlctl config alias add'")
		}
		profName := r.pickDisplayProfile(req.Product, matchedURL, req.CWD, foldCase)
		return Resolved{
			ProfileName: profName,
			InstanceURL: matchedURL,
			Instance:    r.Cfg.Instances[matchedURL],
			Rule:        "url",
			Detail:      detail,
		}, nil
	}

	// Rule 3: Jira project key via project cache (Jira only).
	if req.Product == ProductJira && strings.TrimSpace(req.ProjectKey) != "" && r.Cache != nil {
		key := strings.ToUpper(strings.TrimSpace(req.ProjectKey))
		candidates := r.filterConfiguredJira(r.Cache.Lookup(key))
		needRefresh := len(candidates) == 0
		if !needRefresh {
			now := time.Now().UTC()
			for _, u := range candidates {
				if r.Cache.IsStale(u, now) {
					needRefresh = true
					break
				}
			}
		}
		if !needRefresh {
			for _, u := range jiraInstances(r.Cfg) {
				if !r.Cfg.Instances[u].Token.IsEmpty() && !r.Cache.Has(u) {
					needRefresh = true
					break
				}
			}
		}
		if needRefresh && r.FetchProjects != nil {
			r.Cache.Refresh(ctx, r.Cfg, r.FetchProjects, r.WarnOut)
			candidates = r.filterConfiguredJira(r.Cache.Lookup(key))
		}
		if len(candidates) == 1 {
			u := candidates[0]
			profName := r.pickDisplayProfile(ProductJira, u, req.CWD, foldCase)
			return Resolved{
				ProfileName: profName,
				InstanceURL: u,
				Instance:    r.Cfg.Instances[u],
				Rule:        "project_key",
				Detail:      fmt.Sprintf("project %s found in project cache on %s", key, config.DisplayHost(u)),
			}, nil
		}
		if len(candidates) > 1 {
			if dirProf, _, ok := MatchDirProfile(r.Cfg, req.CWD, foldCase); ok {
				if ju := r.Cfg.Profiles[dirProf].Jira; slices.Contains(candidates, ju) {
					return Resolved{
						ProfileName: dirProf,
						InstanceURL: ju,
						Instance:    r.Cfg.Instances[ju],
						Rule:        "project_key",
						Detail:      fmt.Sprintf("project %s matched multiple Jira instances; disambiguated by directory profile %q", key, dirProf),
					}, nil
				}
			}
			if def := r.Cfg.DefaultProfile; def != "" {
				if ju := r.Cfg.Profiles[def].Jira; slices.Contains(candidates, ju) {
					return Resolved{
						ProfileName: def,
						InstanceURL: ju,
						Instance:    r.Cfg.Instances[ju],
						Rule:        "project_key",
						Detail:      fmt.Sprintf("project %s matched multiple Jira instances; disambiguated by default profile %q", key, def),
					}, nil
				}
			}
			return Resolved{}, output.NewError(output.ExitConfig, "ambiguous_project",
				fmt.Sprintf("project %s exists on multiple Jira instances: %s", key, strings.Join(candidates, ", ")),
				"pass a full URL or --profile NAME; if the user has not said which instance to use, ask them")
		}
	}

	// Rule 4: Working directory matching profile paths (longest component-wise prefix).
	if dirProf, matchedPath, ok := MatchDirProfile(r.Cfg, req.CWD, foldCase); ok {
		instURL, err := productURL(dirProf, r.Cfg.Profiles[dirProf], req.Product)
		if err != nil {
			return Resolved{}, err
		}
		return Resolved{
			ProfileName: dirProf,
			InstanceURL: instURL,
			Instance:    r.Cfg.Instances[instURL],
			Rule:        "dir",
			Detail:      fmt.Sprintf("directory matched %s in profile %q", matchedPath, dirProf),
		}, nil
	}

	// Rule 5: Default profile.
	if def := r.Cfg.DefaultProfile; def != "" {
		prof := r.Cfg.Profiles[def]
		instURL, err := productURL(def, prof, req.Product)
		if err != nil {
			return Resolved{}, err
		}
		return Resolved{
			ProfileName: def,
			InstanceURL: instURL,
			Instance:    r.Cfg.Instances[instURL],
			Rule:        "default",
			Detail:      fmt.Sprintf("default_profile %q", def),
		}, nil
	}

	// Rule 6: Unresolved — exit code 3 with list of profiles.
	return Resolved{}, output.NewError(
		output.ExitConfig,
		"profile_unresolved",
		fmt.Sprintf("cannot determine %s profile (%s)", req.Product, r.profilesSummary()),
		"pass a full URL or --profile NAME; if the user has not said which instance to use, ask them",
	)
}

// ResolvePair resolves two targets (e.g. jira link create FROM TYPE TO) and rejects
// cross-instance links with ExitConfig (3) (§7.3).
func (r *Resolver) ResolvePair(ctx context.Context, req1, req2 ResolveRequest) (Resolved, error) {
	res1, err := r.Resolve(ctx, req1)
	if err != nil {
		return Resolved{}, err
	}
	if req2.TargetURL != "" || req2.ProjectKey != "" {
		res2, err2 := r.Resolve(ctx, req2)
		if err2 != nil {
			if req2.TargetURL != "" {
				return Resolved{}, err2
			}
			var ce *output.CLIError
			if errors.As(err2, &ce) && ce.Code == "profile_unresolved" {
				// Second key simply isn't in cache yet; assume same Jira as first.
				return res1, nil
			}
			return Resolved{}, err2
		}
		if res2.InstanceURL != res1.InstanceURL {
			if req1.Product == ProductConfluence {
				return Resolved{}, output.NewError(output.ExitConfig, "cross_instance_move",
					fmt.Sprintf("targets belong to different Confluence instances (%s vs %s); cross-instance moves are not possible",
						config.DisplayHost(res1.InstanceURL), config.DisplayHost(res2.InstanceURL)),
					"verify both pages belong to the same Confluence instance")
			}
			return Resolved{}, output.NewError(output.ExitConfig, "cross_instance_link",
				fmt.Sprintf("targets belong to different Jira instances (%s vs %s); cross-instance links are not possible",
					config.DisplayHost(res1.InstanceURL), config.DisplayHost(res2.InstanceURL)),
				"verify both issue keys belong to the same Jira instance")
		}
	}
	return res1, nil
}

func productURL(profileName string, p config.Profile, product Product) (string, error) {
	switch product {
	case ProductJira:
		if p.Jira == "" {
			return "", output.NewError(output.ExitConfig, "missing_product",
				fmt.Sprintf("profile %q has no Jira instance", profileName),
				"select a profile with Jira configured or pass a full Jira URL")
		}
		return p.Jira, nil
	case ProductConfluence:
		if p.Confluence == "" {
			return "", output.NewError(output.ExitConfig, "missing_product",
				fmt.Sprintf("profile %q has no Confluence instance", profileName),
				"select a profile with Confluence configured or pass a full Confluence URL")
		}
		return p.Confluence, nil
	default:
		return "", output.NewError(output.ExitUsage, "invalid_product", fmt.Sprintf("unknown product %q", product), "")
	}
}

func matchesInstance(targetURL, instURL string, inst config.Instance) bool {
	if _, ok := config.URLHasPrefix(targetURL, instURL); ok {
		return true
	}
	for _, alias := range inst.Aliases {
		if _, ok := config.URLHasPrefix(targetURL, alias); ok {
			return true
		}
	}
	return false
}

func (r *Resolver) matchURLInstance(product Product, targetURL string) (string, string) {
	var candidates []string
	for _, name := range r.Cfg.OrderedProfiles() {
		p := r.Cfg.Profiles[name]
		u := p.Jira
		if product == ProductConfluence {
			u = p.Confluence
		}
		if u != "" && !slices.Contains(candidates, u) {
			candidates = append(candidates, u)
		}
	}
	bestURL := ""
	bestPrefixLen := -1
	bestDetail := ""
	for _, u := range candidates {
		inst := r.Cfg.Instances[u]
		if _, ok := config.URLHasPrefix(targetURL, u); ok && len(u) > bestPrefixLen {
			bestURL = u
			bestPrefixLen = len(u)
			bestDetail = fmt.Sprintf("URL matched instance %s", u)
		}
		for _, alias := range inst.Aliases {
			if _, ok := config.URLHasPrefix(targetURL, alias); ok && len(alias) > bestPrefixLen {
				bestURL = u
				bestPrefixLen = len(alias)
				bestDetail = fmt.Sprintf("URL matched alias %s of instance %s", alias, u)
			}
		}
	}
	return bestURL, bestDetail
}

func (r *Resolver) pickDisplayProfile(product Product, instURL, cwd string, foldCase bool) string {
	hasInst := func(name string) bool {
		p, ok := r.Cfg.Profiles[name]
		if !ok {
			return false
		}
		if product == ProductJira {
			return p.Jira == instURL
		}
		return p.Confluence == instURL
	}
	if dirProf, _, ok := MatchDirProfile(r.Cfg, cwd, foldCase); ok && hasInst(dirProf) {
		return dirProf
	}
	if def := r.Cfg.DefaultProfile; def != "" && hasInst(def) {
		return def
	}
	for _, name := range r.Cfg.OrderedProfiles() {
		if hasInst(name) {
			return name
		}
	}
	return ""
}

func (r *Resolver) filterConfiguredJira(urls []string) []string {
	configured := jiraInstances(r.Cfg)
	var out []string
	for _, u := range urls {
		if slices.Contains(configured, u) {
			out = append(out, u)
		}
	}
	return out
}

// MatchDirProfile matches cwd against all configured profile paths using symlink-resolved
// component-wise longest prefix matching (§7.3 rule 4).
func MatchDirProfile(cfg *config.Config, cwd string, foldCase bool) (profileName, matchedPath string, ok bool) {
	if cfg == nil || strings.TrimSpace(cwd) == "" {
		return "", "", false
	}
	cwdComps := resolvePathComponents(cwd, foldCase)
	if len(cwdComps) == 0 {
		return "", "", false
	}
	bestLen := -1
	for _, name := range cfg.OrderedProfiles() {
		for _, raw := range cfg.Profiles[name].Paths {
			pComps := resolvePathComponents(raw, foldCase)
			if len(pComps) == 0 || len(pComps) > len(cwdComps) {
				continue
			}
			if componentPrefixMatch(cwdComps, pComps) && len(pComps) > bestLen {
				bestLen = len(pComps)
				profileName = name
				matchedPath = raw
				ok = true
			}
		}
	}
	return profileName, matchedPath, ok
}

func resolvePathComponents(raw string, foldCase bool) []string {
	exp, err := config.ExpandHome(strings.TrimSpace(raw))
	if err != nil || exp == "" {
		return nil
	}
	abs, err := filepath.Abs(exp)
	if err != nil {
		return nil
	}
	if realPath, err := filepath.EvalSymlinks(abs); err == nil {
		abs = realPath
	}
	cleaned := filepath.Clean(abs)
	if foldCase {
		cleaned = strings.ToLower(cleaned)
	}
	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(cleaned, vol)
	parts := splitNonEmpty(filepath.ToSlash(rest), "/")
	if vol != "" {
		return append([]string{vol}, parts...)
	}
	return append([]string{"/"}, parts...)
}

func componentPrefixMatch(target, prefix []string) bool {
	if len(prefix) > len(target) {
		return false
	}
	for i := range prefix {
		if target[i] != prefix[i] {
			return false
		}
	}
	return true
}

func (r *Resolver) profilesSummary() string {
	names := r.Cfg.OrderedProfiles()
	if len(names) == 0 {
		return "no profiles configured"
	}
	var parts []string
	for _, name := range names {
		p := r.Cfg.Profiles[name]
		var hosts []string
		if p.Jira != "" {
			hosts = append(hosts, "jira="+config.DisplayHost(p.Jira))
		}
		if p.Confluence != "" {
			hosts = append(hosts, "wiki="+config.DisplayHost(p.Confluence))
		}
		desc := p.Description
		if desc != "" {
			parts = append(parts, fmt.Sprintf("%s (%s; %s)", name, desc, strings.Join(hosts, ", ")))
		} else {
			parts = append(parts, fmt.Sprintf("%s (%s)", name, strings.Join(hosts, ", ")))
		}
	}
	return "available profiles: " + strings.Join(parts, "; ")
}

func (r *Resolver) profilesListHint() string {
	return r.profilesSummary()
}
