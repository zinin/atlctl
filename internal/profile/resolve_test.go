package profile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func TestResolveAllSixRules(t *testing.T) {
	tmp := t.TempDir()
	realWorkDir := filepath.Join(tmp, "work", "proj-a")
	realSiblingDir := filepath.Join(tmp, "work", "proj-ab")
	subDir := filepath.Join(realWorkDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.MkdirAll(realSiblingDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Review Focus #2: symlink to realWorkDir must resolve before prefix matching.
	symDir := filepath.Join(tmp, "sym-proj-a")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(realWorkDir, symDir); err != nil {
			t.Fatalf("symlink: %v", err)
		}
	}

	cfg := &config.Config{
		Version:        1,
		DefaultProfile: "personal",
		Profiles: map[string]config.Profile{
			"personal": {
				Description: "Personal",
				Jira:        "https://jira.home.example.com",
				Confluence:  "https://wiki.home.example.com",
			},
			"work-a": {
				Description: "Work A",
				Jira:        "https://jira-a.work.example.com",
				Confluence:  "https://corp.example.com/confluence",
				Paths:       []string{realWorkDir},
			},
			"work-b": {
				Description: "Work B",
				Jira:        "https://jira-b.work.example.com",
				Confluence:  "https://corp.example.com/confluence",
			},
		},
		ProfileOrder: []string{"personal", "work-a", "work-b"},
		Instances: map[string]config.Instance{
			"https://jira.home.example.com":       {Token: config.NewSecret("th")},
			"https://wiki.home.example.com":       {Token: config.NewSecret("tw")},
			"https://jira-a.work.example.com":     {Token: config.NewSecret("ta")},
			"https://jira-b.work.example.com":     {Token: config.NewSecret("tb")},
			"https://corp.example.com/confluence": {Token: config.NewSecret("tc"), Aliases: []string{"https://old-wiki.work.example.com"}},
		},
		InstanceOrder: []string{
			"https://jira.home.example.com",
			"https://wiki.home.example.com",
			"https://jira-a.work.example.com",
			"https://jira-b.work.example.com",
			"https://corp.example.com/confluence",
		},
	}

	cache, _ := LoadProjectCache(filepath.Join(tmp, "projects.json"))
	now := time.Now().UTC()
	cache.Set("https://jira-a.work.example.com", []string{"ONLYA", "SHARED"}, now)
	cache.Set("https://jira-b.work.example.com", []string{"ONLYB", "SHARED"}, now)

	r := &Resolver{Cfg: cfg, Cache: cache}
	ctx := context.Background()

	// Rule 1: explicit profile + mismatch URL check.
	res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ExplicitProfile: "work-b"})
	if err != nil || res.ProfileName != "work-b" || res.Rule != "explicit" {
		t.Fatalf("Rule 1 failed: res=%+v err=%v", res, err)
	}
	_, err = r.Resolve(ctx, ResolveRequest{Product: ProductJira, ExplicitProfile: "work-b", TargetURL: "https://jira-a.work.example.com/browse/ONLYA-1"})
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("Rule 1 mismatch URL exit = %d, want 3", output.ExitCodeOf(err))
	}

	// Rule 2: URL via alias + http/https equivalence + shared wiki tiebreaker by cwd (work-a).
	res, err = r.Resolve(ctx, ResolveRequest{
		Product:   ProductConfluence,
		TargetURL: "http://old-wiki.work.example.com/pages/viewpage.action?pageId=1",
		CWD:       subDir,
	})
	if err != nil || res.InstanceURL != "https://corp.example.com/confluence" || res.ProfileName != "work-a" || res.Rule != "url" {
		t.Fatalf("Rule 2 alias+dir tiebreak failed: res=%+v err=%v", res, err)
	}
	// Review Focus #1: context path boundary (/confluence2 must NOT match /confluence).
	_, err = r.Resolve(ctx, ResolveRequest{
		Product:   ProductConfluence,
		TargetURL: "https://corp.example.com/confluence2/pages/viewpage.action?pageId=1",
	})
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("Rule 2 sibling context path must fail with code 3, got %d (err=%v)", output.ExitCodeOf(err), err)
	}

	// Rule 3: Jira key unique hit, ambiguous with dir tiebreak, ambiguous without tiebreak -> code 3.
	res, err = r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "ONLYB", CWD: tmp})
	if err != nil || res.ProfileName != "work-b" || res.Rule != "project_key" {
		t.Fatalf("Rule 3 unique hit failed: res=%+v err=%v", res, err)
	}
	res, err = r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "SHARED", CWD: subDir})
	if err != nil || res.ProfileName != "work-a" || res.Rule != "project_key" {
		t.Fatalf("Rule 3 ambiguous dir tiebreak failed: res=%+v err=%v", res, err)
	}
	_, err = r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "SHARED", CWD: tmp})
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("Rule 3 ambiguous without tiebreak must fail with code 3, got %d", output.ExitCodeOf(err))
	}

	// Rule 4: component-wise path matching (/proj-a does NOT match /proj-ab) & symlink resolution.
	res, err = r.Resolve(ctx, ResolveRequest{Product: ProductJira, CWD: subDir})
	if err != nil || res.ProfileName != "work-a" || res.Rule != "dir" {
		t.Fatalf("Rule 4 subdir failed: res=%+v err=%v", res, err)
	}
	res, err = r.Resolve(ctx, ResolveRequest{Product: ProductJira, CWD: realSiblingDir})
	if err != nil || res.ProfileName != "personal" || res.Rule != "default" {
		t.Fatalf("Rule 4 sibling /proj-ab must not match /proj-a (should fall through to default): res=%+v err=%v", res, err)
	}
	if runtime.GOOS != "windows" {
		res, err = r.Resolve(ctx, ResolveRequest{Product: ProductJira, CWD: symDir})
		if err != nil || res.ProfileName != "work-a" || res.Rule != "dir" {
			t.Fatalf("Rule 4 symlink cwd failed: res=%+v err=%v", res, err)
		}
	}

	// Rule 4 case folding (macOS/Windows behavior).
	rFold := &Resolver{Cfg: cfg, Cache: cache, FoldCase: true}
	res, err = rFold.Resolve(ctx, ResolveRequest{Product: ProductJira, CWD: strings.ToUpper(realWorkDir)})
	if err != nil || res.ProfileName != "work-a" || res.Rule != "dir" {
		t.Fatalf("Rule 4 FoldCase failed: res=%+v err=%v", res, err)
	}

	// Rule 5 & 6: without default_profile, unmatched cwd fails with code 3 listing profiles.
	cfgNoDef := *cfg
	cfgNoDef.DefaultProfile = ""
	rNoDef := &Resolver{Cfg: &cfgNoDef, Cache: cache}
	_, err = rNoDef.Resolve(ctx, ResolveRequest{Product: ProductJira, CWD: tmp})
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("Rule 6 exit = %d, want 3", output.ExitCodeOf(err))
	}
	if !strings.Contains(err.Error(), "personal") || !strings.Contains(err.Error(), "work-a") {
		t.Fatalf("Rule 6 error must list configured profiles: %v", err)
	}
}

func TestResolveMissingProductAndCrossInstancePair(t *testing.T) {
	cfg := &config.Config{
		Version: 1,
		Profiles: map[string]config.Profile{
			"jira-only": {Jira: "https://j1.example.com"},
			"jira-two":  {Jira: "https://j2.example.com"},
		},
		ProfileOrder: []string{"jira-only", "jira-two"},
		Instances: map[string]config.Instance{
			"https://j1.example.com": {}, // missing token
			"https://j2.example.com": {Token: config.NewSecret("t2")},
		},
		InstanceOrder: []string{"https://j1.example.com", "https://j2.example.com"},
	}
	r := &Resolver{Cfg: cfg}
	ctx := context.Background()

	_, err := r.Resolve(ctx, ResolveRequest{Product: ProductConfluence, ExplicitProfile: "jira-only"})
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("missing product exit = %d, want 3", output.ExitCodeOf(err))
	}

	res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ExplicitProfile: "jira-only"})
	if err != nil {
		t.Fatalf("resolve without token should succeed: %v", err)
	}
	if err := RequireToken(res); output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("RequireToken missing token exit = %d, want 3", output.ExitCodeOf(err))
	}

	_, err = r.ResolvePair(ctx,
		ResolveRequest{Product: ProductJira, TargetURL: "https://j1.example.com/browse/A-1"},
		ResolveRequest{Product: ProductJira, TargetURL: "https://j2.example.com/browse/B-2"},
	)
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("cross-instance pair exit = %d, want 3", output.ExitCodeOf(err))
	}
	var jErr *output.CLIError
	if !errors.As(err, &jErr) || !strings.Contains(jErr.Message, "Jira instances") || !strings.Contains(jErr.Hint, "issue keys") {
		t.Fatalf("unexpected Jira cross-instance error: %+v", err)
	}

	wikiCfg := &config.Config{
		Version: 1,
		Profiles: map[string]config.Profile{
			"w1": {Confluence: "https://w1.example.com"},
			"w2": {Confluence: "https://w2.example.com"},
		},
		ProfileOrder: []string{"w1", "w2"},
		Instances: map[string]config.Instance{
			"https://w1.example.com": {Token: config.NewSecret("t1")},
			"https://w2.example.com": {Token: config.NewSecret("t2")},
		},
		InstanceOrder: []string{"https://w1.example.com", "https://w2.example.com"},
	}
	wr := &Resolver{Cfg: wikiCfg}
	_, err = wr.ResolvePair(ctx,
		ResolveRequest{Product: ProductConfluence, TargetURL: "https://w1.example.com/pages/viewpage.action?pageId=1"},
		ResolveRequest{Product: ProductConfluence, TargetURL: "https://w2.example.com/pages/viewpage.action?pageId=2"},
	)
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("cross-instance Confluence pair exit = %d, want 3", output.ExitCodeOf(err))
	}
	var cErr *output.CLIError
	if !errors.As(err, &cErr) ||
		!strings.Contains(cErr.Message, "targets belong to different Confluence instances") ||
		!strings.Contains(cErr.Message, "cross-instance moves are not possible") ||
		cErr.Hint != "verify both pages belong to the same Confluence instance" {
		t.Fatalf("unexpected Confluence cross-instance error: %+v", err)
	}
}

func TestRule3ProjectCacheTTL(t *testing.T) {
	const (
		jiraA = "https://jira-a.example.com"
		jiraB = "https://jira-b.example.com"
	)
	makeCfg := func() *config.Config {
		return &config.Config{
			Version: 1,
			Profiles: map[string]config.Profile{
				"a": {Jira: jiraA},
				"b": {Jira: jiraB},
			},
			ProfileOrder: []string{"a", "b"},
			Instances: map[string]config.Instance{
				jiraA: {Token: config.NewSecret("ta")},
				jiraB: {Token: config.NewSecret("tb")},
			},
			InstanceOrder: []string{jiraA, jiraB},
		}
	}

	ctx := context.Background()
	now := time.Now().UTC()

	// (a) A fresh hit makes no fetch.
	t.Run("fresh_hit_no_fetch", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"ALPHA"}, now.Add(-1*time.Hour))
		cache.Set(jiraB, []string{"BETA"}, now.Add(-1*time.Hour))
		var fetches atomic.Int32
		r := &Resolver{
			Cfg:   makeCfg(),
			Cache: cache,
			FetchProjects: func(_ context.Context, _ string, _ config.Instance) ([]string, error) {
				fetches.Add(1)
				return nil, nil
			},
		}
		res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "ALPHA"})
		if err != nil || res.InstanceURL != jiraA || res.Rule != "project_key" {
			t.Fatalf("Resolve(ALPHA) = %+v err=%v", res, err)
		}
		if fetches.Load() != 0 {
			t.Fatalf("fresh hit triggered %d fetch(es), want 0", fetches.Load())
		}
	})

	// (b) A hit older than 7 days triggers one refresh and resolves to the new instance when moved.
	t.Run("stale_hit_refreshes_and_follows_moved_project", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"MOVED"}, now.Add(-8*24*time.Hour))
		cache.Set(jiraB, []string{"OTHER"}, now.Add(-8*24*time.Hour))
		var refreshA, refreshB atomic.Int32
		r := &Resolver{
			Cfg:   makeCfg(),
			Cache: cache,
			FetchProjects: func(_ context.Context, u string, _ config.Instance) ([]string, error) {
				if u == jiraA {
					refreshA.Add(1)
					return []string{"STAYED"}, nil
				}
				refreshB.Add(1)
				return []string{"OTHER", "MOVED"}, nil
			},
		}
		res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "MOVED"})
		if err != nil || res.InstanceURL != jiraB || res.Rule != "project_key" {
			t.Fatalf("Resolve(MOVED) = %+v err=%v, want %s", res, err, jiraB)
		}
		if refreshA.Load() != 1 || refreshB.Load() != 1 {
			t.Fatalf("expected exactly one fetch per instance, got a=%d b=%d", refreshA.Load(), refreshB.Load())
		}
		// Second resolve in the same run must not fetch again.
		res2, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "MOVED"})
		if err != nil || res2.InstanceURL != jiraB || refreshA.Load() != 1 || refreshB.Load() != 1 {
			t.Fatalf("second Resolve triggered extra fetch: res=%+v err=%v a=%d b=%d", res2, err, refreshA.Load(), refreshB.Load())
		}
	})

	// (c) A stale hit whose fetch fails is still used and a warning is printed.
	t.Run("stale_hit_fetch_failure_keeps_stale_entry_with_warning", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"LEGACY"}, now.Add(-10*24*time.Hour))
		cache.Set(jiraB, []string{"BETA"}, now.Add(-1*time.Hour))
		var warn bytes.Buffer
		var fetches atomic.Int32
		r := &Resolver{
			Cfg:     makeCfg(),
			Cache:   cache,
			WarnOut: &warn,
			FetchProjects: func(_ context.Context, u string, _ config.Instance) ([]string, error) {
				fetches.Add(1)
				if u == jiraA {
					return nil, errors.New("connection refused")
				}
				return []string{"BETA"}, nil
			},
		}
		res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "LEGACY"})
		if err != nil || res.InstanceURL != jiraA || res.Rule != "project_key" {
			t.Fatalf("Resolve(LEGACY) = %+v err=%v, want stale %s", res, err, jiraA)
		}
		if fetches.Load() == 0 {
			t.Fatalf("expected refresh attempt for stale candidate")
		}
		if !strings.Contains(warn.String(), "jira-a.example.com") {
			t.Fatalf("expected warning mentioning jira-a.example.com, got %q", warn.String())
		}
	})

	// (d) A stale entry of another unrelated instance does not trigger a fetch when candidate is fresh.
	t.Run("unrelated_stale_instance_does_not_trigger_fetch", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"FRESH"}, now.Add(-1*time.Hour))
		cache.Set(jiraB, []string{"OLD"}, now.Add(-10*24*time.Hour))
		var fetches atomic.Int32
		r := &Resolver{
			Cfg:   makeCfg(),
			Cache: cache,
			FetchProjects: func(_ context.Context, _ string, _ config.Instance) ([]string, error) {
				fetches.Add(1)
				return nil, nil
			},
		}
		res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "FRESH"})
		if err != nil || res.InstanceURL != jiraA || res.Rule != "project_key" {
			t.Fatalf("Resolve(FRESH) = %+v err=%v", res, err)
		}
		if fetches.Load() != 0 {
			t.Fatalf("unrelated stale instance triggered %d fetch(es), want 0", fetches.Load())
		}
	})

	// (e) A miss still triggers the refresh.
	t.Run("miss_triggers_refresh", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"ALPHA"}, now.Add(-1*time.Hour))
		var fetches atomic.Int32
		r := &Resolver{
			Cfg:   makeCfg(),
			Cache: cache,
			FetchProjects: func(_ context.Context, u string, _ config.Instance) ([]string, error) {
				fetches.Add(1)
				if u == jiraB {
					return []string{"BRANDNEW"}, nil
				}
				return []string{"ALPHA"}, nil
			},
		}
		res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "BRANDNEW"})
		if err != nil || res.InstanceURL != jiraB || res.Rule != "project_key" {
			t.Fatalf("Resolve(BRANDNEW) = %+v err=%v, want %s", res, err, jiraB)
		}
		if fetches.Load() != 2 {
			t.Fatalf("miss fetches = %d, want 2 (one per configured Jira)", fetches.Load())
		}
	})

	// (f) A newly configured Jira instance with a token that is absent from the cache must be
	// fetched before trusting a unique cached match on another instance.
	t.Run("uncached_instance_with_token_triggers_refresh_before_unique_match", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"SHARED"}, now.Add(-1*time.Hour))
		// jiraB is configured with a token but not yet present in projects.json.
		cfg := makeCfg()
		cfg.DefaultProfile = "b"
		var fetches atomic.Int32
		r := &Resolver{
			Cfg:   cfg,
			Cache: cache,
			FetchProjects: func(_ context.Context, u string, _ config.Instance) ([]string, error) {
				fetches.Add(1)
				if u == jiraB {
					return []string{"SHARED", "ONLYB"}, nil
				}
				return []string{"SHARED"}, nil
			},
		}
		res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "SHARED"})
		if err != nil || res.InstanceURL != jiraB || res.ProfileName != "b" {
			t.Fatalf("Resolve(SHARED) with uncached jiraB = %+v err=%v, want disambiguated to %s", res, err, jiraB)
		}
		if fetches.Load() != 2 {
			t.Fatalf("expected refresh of both configured Jira instances, got %d fetch(es)", fetches.Load())
		}
	})

	// (g) Without dir/default tiebreaker, discovering the shared project on an uncached instance
	// produces ambiguous_project rather than silently picking the previously cached instance.
	t.Run("uncached_instance_discovers_ambiguity", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"SHARED"}, now.Add(-1*time.Hour))
		r := &Resolver{
			Cfg:   makeCfg(),
			Cache: cache,
			FetchProjects: func(_ context.Context, _ string, _ config.Instance) ([]string, error) {
				return []string{"SHARED"}, nil
			},
		}
		_, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "SHARED"})
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.ExitCode != output.ExitConfig || ce.Code != "ambiguous_project" {
			t.Fatalf("expected ambiguous_project (exit 3), got err=%v", err)
		}
	})

	// (h) An uncached Jira instance without a token cannot be queried and must not trigger fetches.
	t.Run("uncached_instance_without_token_does_not_trigger_fetch", func(t *testing.T) {
		cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
		cache.Set(jiraA, []string{"ALPHA"}, now.Add(-1*time.Hour))
		cfg := makeCfg()
		cfg.Instances[jiraB] = config.Instance{} // no token
		var fetches atomic.Int32
		r := &Resolver{
			Cfg:   cfg,
			Cache: cache,
			FetchProjects: func(_ context.Context, _ string, _ config.Instance) ([]string, error) {
				fetches.Add(1)
				return []string{"ALPHA"}, nil
			},
		}
		res, err := r.Resolve(ctx, ResolveRequest{Product: ProductJira, ProjectKey: "ALPHA"})
		if err != nil || res.InstanceURL != jiraA {
			t.Fatalf("Resolve(ALPHA) = %+v err=%v, want %s", res, err, jiraA)
		}
		if fetches.Load() != 0 {
			t.Fatalf("uncached tokenless instance triggered %d fetch(es), want 0", fetches.Load())
		}
	})
}

func TestResolvePairPropagatesAmbiguousSecondProject(t *testing.T) {
	const (
		jiraA = "https://jira-a.example.com"
		jiraB = "https://jira-b.example.com"
	)
	cfg := &config.Config{
		Version: 1,
		Profiles: map[string]config.Profile{
			"a": {Jira: jiraA},
			"b": {Jira: jiraB},
		},
		ProfileOrder: []string{"a", "b"},
		Instances: map[string]config.Instance{
			jiraA: {Token: config.NewSecret("ta")},
			jiraB: {Token: config.NewSecret("tb")},
		},
		InstanceOrder: []string{jiraA, jiraB},
	}
	cache, _ := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
	now := time.Now().UTC()
	cache.Set(jiraA, []string{"ONLYA", "SHARED"}, now)
	cache.Set(jiraB, []string{"ONLYB", "SHARED"}, now)

	r := &Resolver{Cfg: cfg, Cache: cache}
	ctx := context.Background()

	// FROM is a full URL for jiraA, TO is a bare key whose project exists on BOTH instances -> must fail ambiguous_project.
	_, err := r.ResolvePair(ctx,
		ResolveRequest{Product: ProductJira, TargetURL: jiraA + "/browse/ONLYA-1", ProjectKey: "ONLYA"},
		ResolveRequest{Product: ProductJira, ProjectKey: "SHARED"},
	)
	var ce *output.CLIError
	if !errors.As(err, &ce) || ce.ExitCode != output.ExitConfig || ce.Code != "ambiguous_project" {
		t.Fatalf("expected ambiguous_project (exit 3), got err=%v", err)
	}

	// FROM is a full URL for jiraA, TO is a genuinely unknown/uncached bare key -> falls back to jiraA.
	res, err := r.ResolvePair(ctx,
		ResolveRequest{Product: ProductJira, TargetURL: jiraA + "/browse/ONLYA-1", ProjectKey: "ONLYA"},
		ResolveRequest{Product: ProductJira, ProjectKey: "NEWPROJ"},
	)
	if err != nil || res.InstanceURL != jiraA {
		t.Fatalf("expected fallback to %s for uncached second key, got res=%+v err=%v", jiraA, res, err)
	}
}
