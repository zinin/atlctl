package profile

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/config"
)

func TestProjectCacheTTLRefreshAndUnreachablePreservation(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "projects.json")
	c, err := LoadProjectCache(cachePath)
	if err != nil {
		t.Fatalf("LoadProjectCache: %v", err)
	}
	now := time.Now().UTC()
	c.Set("https://jira-a.example.com", []string{"ALPHA"}, now.Add(-1*time.Hour))
	c.Set("https://jira-b.example.com", []string{"STALE"}, now.Add(-10*24*time.Hour)) // expired
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := LoadProjectCache(cachePath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := reloaded.Lookup("ALPHA"); len(got) != 1 || got[0] != "https://jira-a.example.com" {
		t.Fatalf("Lookup(ALPHA) = %v", got)
	}

	cfg := &config.Config{
		Version: 1,
		Profiles: map[string]config.Profile{
			"a": {Jira: "https://jira-a.example.com"},
			"b": {Jira: "https://jira-b.example.com"},
		},
		ProfileOrder: []string{"a", "b"},
		Instances: map[string]config.Instance{
			"https://jira-a.example.com": {Token: config.NewSecret("t1")},
			"https://jira-b.example.com": {Token: config.NewSecret("t2")},
		},
		InstanceOrder: []string{"https://jira-a.example.com", "https://jira-b.example.com"},
	}

	var calls atomic.Int32
	fetch := func(_ context.Context, u string, _ config.Instance) ([]string, error) {
		calls.Add(1)
		if u == "https://jira-a.example.com" {
			return []string{"ALPHA", "NEW"}, nil
		}
		return nil, errors.New("network unreachable")
	}

	var warn bytes.Buffer
	reloaded.Refresh(context.Background(), cfg, fetch, &warn)
	if !strings.Contains(warn.String(), "jira-b.example.com") {
		t.Fatalf("expected stderr warning for unreachable jira-b, got %q", warn.String())
	}
	if got := reloaded.Lookup("NEW"); len(got) != 1 || got[0] != "https://jira-a.example.com" {
		t.Fatalf("expected refreshed NEW project, got %v", got)
	}
	if got := reloaded.Lookup("STALE"); len(got) != 1 || got[0] != "https://jira-b.example.com" {
		t.Fatalf("expected stale entry preserved on unreachable instance, got %v", got)
	}

	// Once-per-run guard: second Refresh does not hit network again.
	before := calls.Load()
	reloaded.Refresh(context.Background(), cfg, fetch, &warn)
	if calls.Load() != before {
		t.Fatalf("expected once-per-run refresh guard, calls went %d -> %d", before, calls.Load())
	}
}

func TestProjectCacheHasAndInvalidate(t *testing.T) {
	c, err := LoadProjectCache(filepath.Join(t.TempDir(), "projects.json"))
	if err != nil {
		t.Fatalf("LoadProjectCache: %v", err)
	}
	const u = "https://jira-a.example.com"
	if c.Has(u) {
		t.Fatalf("empty cache should not have %s", u)
	}
	if c.Invalidate(u) {
		t.Fatalf("Invalidate on absent entry should return false")
	}
	c.Set(u, []string{"ALPHA"}, time.Now().UTC())
	if !c.Has(u) || !c.Has(u+"/") {
		t.Fatalf("Has should match normalized URL %s", u)
	}
	if !c.Invalidate(u + "/") {
		t.Fatalf("Invalidate should return true for present entry")
	}
	if c.Has(u) || len(c.Lookup("ALPHA")) != 0 {
		t.Fatalf("entry should be gone after Invalidate")
	}
}
