package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/output"
)

func TestSecretNeverLeaksInFormattingOrJSON(t *testing.T) {
	raw := "pat-super-secret-canary-12345"
	s := NewSecret(raw)
	if s.Value() != raw {
		t.Fatalf("Value() mismatch")
	}
	if s.IsEmpty() {
		t.Fatalf("expected non-empty secret")
	}
	formatted := fmt.Sprintf("%s | %v | %#v", s, s, s)
	if strings.Contains(formatted, raw) {
		t.Fatalf("Secret leaked into fmt formatting: %q", formatted)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(b), raw) {
		t.Fatalf("Secret leaked into JSON: %s", string(b))
	}
	tb, err := s.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText: %v", err)
	}
	if strings.Contains(string(tb), raw) {
		t.Fatalf("Secret leaked into MarshalText: %s", string(tb))
	}
}

func TestLoadValidateAndSavePreservesComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	initial := `# top comment about atlctl
version: 1
default_profile: personal
profiles:
  # personal setup
  personal:
    description: "Personal instances"
    jira: https://jira.example.com/
    confluence: https://wiki.example.com
    paths:
      - ~/src/home-lab
instances:
  https://jira.example.com:
    token: "secret-one"
  https://wiki.example.com:
    token: "secret-two"
    read_only: true
`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DefaultProfile != "personal" {
		t.Fatalf("DefaultProfile = %q", cfg.DefaultProfile)
	}
	if got := cfg.Profiles["personal"].Jira; got != "https://jira.example.com" {
		t.Fatalf("normalized jira = %q", got)
	}
	if !cfg.Instances["https://wiki.example.com"].ReadOnly {
		t.Fatalf("expected read_only true")
	}

	// Mutate via TokenStore and add a profile, then Save and check comments + perms.
	store := &ConfigTokenStore{Cfg: cfg}
	if err := store.Set("https://jira.work.example.com/", NewSecret("secret-work")); err != nil {
		t.Fatalf("store.Set: %v", err)
	}
	cfg.Profiles["work"] = Profile{
		Description: "Work A",
		Jira:        "https://jira.work.example.com",
	}
	cfg.ProfileOrder = append(cfg.ProfileOrder, "work")
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved: %v", err)
	}
	if !strings.Contains(string(raw), "# top comment about atlctl") || !strings.Contains(string(raw), "# personal setup") {
		t.Fatalf("comments were lost:\n%s", string(raw))
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("saved perms = %o, want 0600", fi.Mode().Perm())
		}
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(reloaded.ProfileOrder) != 2 || reloaded.ProfileOrder[0] != "personal" || reloaded.ProfileOrder[1] != "work" {
		t.Fatalf("ProfileOrder = %v", reloaded.ProfileOrder)
	}
	tok, ok, err := (&ConfigTokenStore{Cfg: reloaded}).Get("https://jira.work.example.com")
	if err != nil || !ok || tok.Value() != "secret-work" {
		t.Fatalf("reloaded token mismatch: ok=%v err=%v", ok, err)
	}
}

func TestLoadRejectsLoosePermissionsOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permissions check is Unix-only")
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("version: 1\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, err := Load(path)
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("expected ExitConfig (3), got %v (code %d)", err, output.ExitCodeOf(err))
	}
	var ce *output.CLIError
	if !errors.As(err, &ce) || !strings.Contains(ce.Hint, "chmod 600") {
		t.Fatalf("expected chmod 600 hint, got err=%v", err)
	}
}

func TestSchemaValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"unknown_key", "version: 1\nbogus: true\n"},
		{"bad_version", "version: 2\n"},
		{"bad_profile_name", "version: 1\nprofiles:\n  BadName:\n    jira: https://j.example.com\n"},
		{"profile_no_products", "version: 1\nprofiles:\n  p:\n    description: empty\n"},
		{"missing_default", "version: 1\ndefault_profile: nope\nprofiles:\n  p:\n    jira: https://j.example.com\n"},
		{"duplicate_paths", "version: 1\nprofiles:\n  a:\n    jira: https://a.example.com\n    paths: [/tmp/same]\n  b:\n    jira: https://b.example.com\n    paths: [/tmp/same]\n"},
		{"relative_path", "version: 1\nprofiles:\n  a:\n    jira: https://a.example.com\n    paths: [.]\n"},
		{"empty_path", "version: 1\nprofiles:\n  a:\n    jira: https://a.example.com\n    paths: [\"\"]\n"},
		{"http_https_twin_instances", "version: 1\nprofiles:\n  a:\n    jira: https://a.example.com\ninstances:\n  https://a.example.com: {}\n  http://a.example.com: {}\n"},
		{"duplicate_aliases", "version: 1\nprofiles:\n  a:\n    jira: https://a.example.com\n  b:\n    jira: https://b.example.com\ninstances:\n  https://a.example.com:\n    aliases: [https://shared.example.com]\n  https://b.example.com:\n    aliases: [http://shared.example.com]\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			_, err := Load(path)
			if output.ExitCodeOf(err) != output.ExitConfig {
				t.Fatalf("%s: expected ExitConfig (3), got err=%v (code %d)", tc.name, err, output.ExitCodeOf(err))
			}
		})
	}
}

func TestLoadFromEnvAndRedactedYAML(t *testing.T) {
	env := map[string]string{
		"ATLCTL_URL":     "https://jira.ci.example.com/",
		"ATLCTL_TOKEN":   "env-secret-token-xyz",
		"ATLCTL_PRODUCT": "jira",
	}
	lookup := func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
	cfg, ok, err := LoadFromEnv(lookup)
	if err != nil || !ok {
		t.Fatalf("LoadFromEnv: ok=%v err=%v", ok, err)
	}
	if cfg.DefaultProfile != "env" || cfg.Profiles["env"].Jira != "https://jira.ci.example.com" {
		t.Fatalf("unexpected env config: %+v", cfg)
	}
	cfg.Instances["https://wiki.missing.example.com"] = Instance{}
	redacted, err := cfg.RedactedYAML()
	if err != nil {
		t.Fatalf("RedactedYAML: %v", err)
	}
	if strings.Contains(redacted, "env-secret-token-xyz") {
		t.Fatalf("RedactedYAML leaked token:\n%s", redacted)
	}
	if !strings.Contains(redacted, "<set>") || !strings.Contains(redacted, "<missing>") {
		t.Fatalf("expected <set> and <missing> in RedactedYAML:\n%s", redacted)
	}

	// Missing config file returns ExitConfig with profile add hint.
	_, err = Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("missing config exit code = %d, want 3", output.ExitCodeOf(err))
	}

	// Empty env vars are treated as unset, not as an invalid env profile.
	emptyEnv := map[string]string{
		"ATLCTL_URL":     "",
		"ATLCTL_TOKEN":   "   ",
		"ATLCTL_PRODUCT": "",
	}
	cfgEmpty, okEmpty, errEmpty := LoadFromEnv(func(k string) (string, bool) {
		v, ok := emptyEnv[k]
		return v, ok
	})
	if errEmpty != nil || okEmpty || cfgEmpty != nil {
		t.Fatalf("empty ATLCTL_* should be treated as unset, got cfg=%v ok=%v err=%v", cfgEmpty, okEmpty, errEmpty)
	}
}

func TestValidateRejectsSymlinkedDuplicatePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires Unix")
	}
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cfg := &Config{
		Version: 1,
		Profiles: map[string]Profile{
			"a": {Jira: "https://a.example.com", Paths: []string{realDir}},
			"b": {Jira: "https://b.example.com", Paths: []string{linkDir}},
		},
		Instances: map[string]Instance{},
	}
	err := cfg.Validate()
	if output.ExitCodeOf(err) != output.ExitConfig {
		t.Fatalf("expected ExitConfig (3) for symlinked duplicate paths, got err=%v", err)
	}
}

func TestSaveWithMergeKeyWritesExplicitEmptyValuesAndPreservesNonMergedOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	dirA := filepath.Join(dir, "dir-a")
	dirB := filepath.Join(dir, "dir-b")
	initial := "version: 1\n" +
		"profiles:\n" +
		"  a: &baseprof\n" +
		"    description: \"Shared\"\n" +
		"    jira: https://a.example.com\n" +
		"    paths:\n" +
		"      - '" + dirA + "'\n" +
		"  b:\n" +
		"    <<: *baseprof\n" +
		"    jira: https://b.example.com\n" +
		"    paths:\n" +
		"      - '" + dirB + "'\n" +
		"instances:\n" +
		"  https://a.example.com: &baseinst\n" +
		"    token: \"secret-X\"\n" +
		"    read_only: true\n" +
		"    ca_file: /etc/ca.pem\n" +
		"    insecure: true\n" +
		"  https://b.example.com:\n" +
		"    <<: *baseinst\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Instances["https://b.example.com"].Token.Value() != "secret-X" {
		t.Fatalf("expected b to inherit token secret-X")
	}

	// Clear token, read_only, ca_file, insecure on b, and clear paths & description on profile b.
	bInst := cfg.Instances["https://b.example.com"]
	bInst.Token = Secret{}
	bInst.ReadOnly = false
	bInst.CAFile = ""
	bInst.Insecure = false
	cfg.Instances["https://b.example.com"] = bInst

	bProf := cfg.Profiles["b"]
	bProf.Description = ""
	bProf.Paths = nil
	cfg.Profiles["b"] = bProf

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved: %v", err)
	}
	if !strings.Contains(string(raw), "&baseinst") || !strings.Contains(string(raw), "<<: *baseinst") {
		t.Fatalf("merge key or anchor lost:\n%s", string(raw))
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload after save: %v\nYAML:\n%s", err, string(raw))
	}
	if !reloaded.Instances["https://b.example.com"].Token.IsEmpty() {
		t.Fatalf("b token resurrected after reload: %q", reloaded.Instances["https://b.example.com"].Token.Value())
	}
	if reloaded.Instances["https://b.example.com"].ReadOnly || reloaded.Instances["https://b.example.com"].Insecure || reloaded.Instances["https://b.example.com"].CAFile != "" {
		t.Fatalf("b inherited fields resurrected after reload: %+v", reloaded.Instances["https://b.example.com"])
	}
	if reloaded.Instances["https://a.example.com"].Token.Value() != "secret-X" || !reloaded.Instances["https://a.example.com"].ReadOnly {
		t.Fatalf("a base instance was altered: %+v", reloaded.Instances["https://a.example.com"])
	}
	if len(reloaded.Profiles["b"].Paths) != 0 || reloaded.Profiles["b"].Description != "" {
		t.Fatalf("b profile inherited fields resurrected: %+v", reloaded.Profiles["b"])
	}
	if len(reloaded.Profiles["a"].Paths) != 1 || reloaded.Profiles["a"].Paths[0] != dirA {
		t.Fatalf("a profile was altered: %+v", reloaded.Profiles["a"])
	}

	// Non-merged config keeps exact omission behavior (no token: "", read_only: false, paths: []).
	plainPath := filepath.Join(dir, "plain.yaml")
	dirP := filepath.Join(dir, "dir-p")
	plainInit := "version: 1\n" +
		"profiles:\n" +
		"  p:\n" +
		"    jira: https://p.example.com\n" +
		"    paths:\n" +
		"      - '" + dirP + "'\n" +
		"instances:\n" +
		"  https://p.example.com:\n" +
		"    token: \"tok\"\n"
	if err := os.WriteFile(plainPath, []byte(plainInit), 0o600); err != nil {
		t.Fatalf("write plain: %v", err)
	}
	pcfg, err := Load(plainPath)
	if err != nil {
		t.Fatalf("Load plain: %v", err)
	}
	pInst := pcfg.Instances["https://p.example.com"]
	pInst.Token = Secret{}
	pcfg.Instances["https://p.example.com"] = pInst
	pp := pcfg.Profiles["p"]
	pp.Paths = nil
	pcfg.Profiles["p"] = pp
	if err := pcfg.Save(); err != nil {
		t.Fatalf("Save plain: %v", err)
	}
	plainSaved, _ := os.ReadFile(plainPath)
	wantPlain := `version: 1
profiles:
  p:
    jira: https://p.example.com
instances:
  https://p.example.com: {}
`
	if string(plainSaved) != wantPlain {
		t.Fatalf("non-merged saved YAML mismatch:\n--- got ---\n%s--- want ---\n%s", string(plainSaved), wantPlain)
	}
}
