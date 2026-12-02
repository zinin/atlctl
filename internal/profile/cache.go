package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zinin/atlctl/internal/config"
)

const (
	projectCacheTTL    = 7 * 24 * time.Hour
	projectFetchExpiry = 5 * time.Second
)

// ProjectFetcher retrieves visible Jira project keys for one Jira instance.
type ProjectFetcher func(ctx context.Context, instanceURL string, inst config.Instance) ([]string, error)

type cachedInstance struct {
	Projects  []string  `json:"projects"`
	UpdatedAt time.Time `json:"updated_at"`
}

type cacheFile struct {
	Version   int                       `json:"version"`
	Instances map[string]cachedInstance `json:"instances"`
}

// ProjectCache caches Jira project keys per instance URL (§7.5).
type ProjectCache struct {
	mu        sync.Mutex
	path      string
	entries   map[string]cachedInstance
	refreshed bool
}

// LoadProjectCache loads projects.json from path, returning an empty cache if absent or unreadable.
func LoadProjectCache(path string) (*ProjectCache, error) {
	pc := &ProjectCache{
		path:    path,
		entries: map[string]cachedInstance{},
	}
	if path == "" {
		return pc, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pc, nil
		}
		return pc, err
	}
	var cf cacheFile
	if err := json.Unmarshal(data, &cf); err != nil {
		// Corrupted cache should be rebuilt cleanly rather than breaking CLI commands.
		return pc, nil
	}
	for k, v := range cf.Instances {
		if norm, err := config.NormalizeURL(k); err == nil {
			pc.entries[norm] = v
		}
	}
	return pc, nil
}

// Set records projects and timestamp for instanceURL in memory.
func (c *ProjectCache) Set(instanceURL string, projects []string, updatedAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	norm, err := config.NormalizeURL(instanceURL)
	if err != nil {
		norm = instanceURL
	}
	upper := make([]string, 0, len(projects))
	for _, p := range projects {
		if p = strings.ToUpper(strings.TrimSpace(p)); p != "" {
			upper = append(upper, p)
		}
	}
	slices.Sort(upper)
	upper = slices.Compact(upper)
	c.entries[norm] = cachedInstance{Projects: upper, UpdatedAt: updatedAt.UTC()}
}

// Lookup returns normalized Jira instance URLs whose cached project list contains projectKey.
func (c *ProjectCache) Lookup(projectKey string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToUpper(strings.TrimSpace(projectKey))
	if key == "" {
		return nil
	}
	var matches []string
	for u, entry := range c.entries {
		if slices.Contains(entry.Projects, key) {
			matches = append(matches, u)
		}
	}
	slices.Sort(matches)
	return matches
}

// Has reports whether instanceURL has an entry in the cache (regardless of freshness).
func (c *ProjectCache) Has(instanceURL string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	norm, err := config.NormalizeURL(instanceURL)
	if err != nil {
		norm = instanceURL
	}
	_, ok := c.entries[norm]
	return ok
}

// Invalidate removes any cached project list for instanceURL and reports whether an entry was removed.
func (c *ProjectCache) Invalidate(instanceURL string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	norm, err := config.NormalizeURL(instanceURL)
	if err != nil {
		norm = instanceURL
	}
	if _, ok := c.entries[norm]; !ok {
		return false
	}
	delete(c.entries, norm)
	return true
}

// IsStale reports whether instanceURL is missing from the cache or older than projectCacheTTL at now.
func (c *ProjectCache) IsStale(instanceURL string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	norm, err := config.NormalizeURL(instanceURL)
	if err != nil {
		norm = instanceURL
	}
	entry, ok := c.entries[norm]
	if !ok {
		return true
	}
	return now.Sub(entry.UpdatedAt) >= projectCacheTTL
}

// Refresh fetches project lists from all configured Jira instances in parallel (5s timeout each),
// at most once per run, preserving stale entries for unreachable instances (§7.5).
func (c *ProjectCache) Refresh(ctx context.Context, cfg *config.Config, fetch ProjectFetcher, warnOut io.Writer) {
	if cfg == nil || fetch == nil {
		return
	}
	c.mu.Lock()
	if c.refreshed {
		c.mu.Unlock()
		return
	}
	c.refreshed = true
	c.mu.Unlock()

	urls := jiraInstances(cfg)
	if len(urls) == 0 {
		return
	}

	type result struct {
		url      string
		projects []string
		err      error
	}
	ch := make(chan result, len(urls))
	var wg sync.WaitGroup
	for _, u := range urls {
		inst := cfg.Instances[u]
		if inst.Token.IsEmpty() {
			continue
		}
		wg.Add(1)
		go func(u string, inst config.Instance) {
			defer wg.Done()
			fctx, cancel := context.WithTimeout(ctx, projectFetchExpiry)
			defer cancel()
			projs, err := fetch(fctx, u, inst)
			ch <- result{url: u, projects: projs, err: err}
		}(u, inst)
	}
	wg.Wait()
	close(ch)

	now := time.Now().UTC()
	updated := false
	for res := range ch {
		if res.err != nil {
			if warnOut != nil {
				_, _ = fmt.Fprintf(warnOut, "warning: could not refresh Jira project cache for %s: %v\n", config.DisplayHost(res.url), res.err)
			}
			continue
		}
		c.Set(res.url, res.projects, now)
		updated = true
	}
	if updated {
		if err := c.Save(); err != nil && warnOut != nil {
			_, _ = fmt.Fprintf(warnOut, "warning: could not save project cache: %v\n", err)
		}
	}
}

// Save atomically persists the project cache to disk.
func (c *ProjectCache) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.path == "" {
		return nil
	}
	cf := cacheFile{
		Version:   1,
		Instances: c.entries,
	}
	data, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".projects-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, c.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func jiraInstances(cfg *config.Config) []string {
	var out []string
	for _, name := range cfg.OrderedProfiles() {
		if u := cfg.Profiles[name].Jira; u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}
