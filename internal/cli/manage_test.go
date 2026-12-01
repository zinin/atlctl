package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func runCLI(t *testing.T, cfgPath, cwd, stdin string, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	rt := &Runtime{
		In:    strings.NewReader(stdin),
		Out:   &out,
		Err:   &errBuf,
		Getwd: func() (string, error) { return cwd, nil },
		LookupEnv: func(k string) (string, bool) {
			if k == "ATLCTL_CONFIG" && cfgPath != "" {
				return cfgPath, true
			}
			if env != nil {
				v, ok := env[k]
				return v, ok
			}
			return "", false
		},
	}
	code := ExecuteWithRuntime(rt, args)
	return code, out.String(), errBuf.String()
}

func TestProfileCRUDUseDefaultAndResolve(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	projDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// profile add
	code, out, errOut := runCLI(t, cfgPath, projDir, "", nil,
		"profile", "add", "personal",
		"--description", "Home lab",
		"--jira", "https://jira.example.com/",
		"--confluence", "https://wiki.example.com/",
		"--default",
	)
	if code != 0 || !strings.Contains(out, "auth login") {
		t.Fatalf("profile add failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// profile use
	code, out, errOut = runCLI(t, cfgPath, projDir, "", nil, "profile", "use", "personal", "--path", projDir)
	if code != 0 {
		t.Fatalf("profile use failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// profile list shows active profile & no tokens
	code, out, errOut = runCLI(t, cfgPath, projDir, "", nil, "profile", "list")
	if code != 0 || !strings.Contains(out, "personal") || !strings.Contains(out, "jira.example.com") {
		t.Fatalf("profile list failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// profile resolve
	code, out, errOut = runCLI(t, cfgPath, projDir, "", nil, "profile", "resolve", "https://jira.example.com/browse/PROJ-1")
	if code != 0 || !strings.Contains(out, "personal") || !strings.Contains(out, "url") {
		t.Fatalf("profile resolve failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// profile unuse + default --unset + remove (instance record must stay)
	code, _, errOut = runCLI(t, cfgPath, projDir, "", nil, "profile", "unuse", "--path", projDir)
	if code != 0 {
		t.Fatalf("profile unuse: code=%d err=%q", code, errOut)
	}
	code, _, errOut = runCLI(t, cfgPath, projDir, "", nil, "profile", "default", "--unset")
	if code != 0 {
		t.Fatalf("profile default --unset: code=%d err=%q", code, errOut)
	}
	code, _, errOut = runCLI(t, cfgPath, projDir, "", nil, "profile", "remove", "personal")
	if code != 0 {
		t.Fatalf("profile remove: code=%d err=%q", code, errOut)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if _, ok := cfg.Instances["https://jira.example.com"]; !ok {
		t.Fatalf("profile remove must preserve instance entry")
	}
}

func TestAuthLoginLogoutAndStatus(t *testing.T) {
	goodToken := "atlctl-test-valid-token-xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/serverInfo":
			_, _ = w.Write([]byte(`{"baseUrl":"` + "http://" + r.Host + `","version":"10.3.1"}`))
		case "/rest/api/2/myself":
			if r.Header.Get("Authorization") != "Bearer "+goodToken {
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(`{"name":"ipetrov","key":"u1","displayName":"Ivan Petrov","active":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")

	// Rejected token must NOT be saved and must return ExitPermission (5).
	code, out, errOut := runCLI(t, cfgPath, tmp, "wrong-token\n", nil, "auth", "login", srv.URL)
	if code != output.ExitPermission {
		t.Fatalf("bad auth login exit = %d, want 5 (out=%q err=%q)", code, out, errOut)
	}
	if strings.Contains(out+errOut, "wrong-token") {
		t.Fatalf("token leaked into output")
	}

	// Valid token auto-detects Jira, saves, prints "logged in as ...".
	code, out, errOut = runCLI(t, cfgPath, tmp, goodToken+"\n", nil, "auth", "login", srv.URL)
	if code != 0 || !strings.Contains(out, "logged in as Ivan Petrov (ipetrov)") || !strings.Contains(out, "10.3.1") {
		t.Fatalf("good auth login failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if strings.Contains(out+errOut, goodToken) {
		t.Fatalf("token leaked into output")
	}

	// auth status reports valid user + version.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "auth", "status")
	if code != 0 || !strings.Contains(out, "ipetrov") || !strings.Contains(out, "10.3.1") {
		t.Fatalf("auth status failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// auth logout removes token.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "auth", "logout", srv.URL)
	if code != 0 {
		t.Fatalf("auth logout failed: code=%d err=%q", code, errOut)
	}
	cfg, _ := config.Load(cfgPath)
	if !cfg.Instances[srv.URL].Token.IsEmpty() {
		t.Fatalf("expected token deleted after logout")
	}
}

func TestConfigShowPathAndAlias(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.Profiles["p"] = config.Profile{Jira: "https://jira.example.com"}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances["https://jira.example.com"] = config.Instance{Token: config.NewSecret("top-secret-pat")}
	cfg.InstanceOrder = []string{"https://jira.example.com"}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "config", "path")
	if code != 0 || strings.TrimSpace(out) != cfgPath {
		t.Fatalf("config path = %q (code=%d err=%q)", out, code, errOut)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "config", "show")
	if code != 0 || strings.Contains(out, "top-secret-pat") || !strings.Contains(out, "<set>") {
		t.Fatalf("config show leaked or missing <set>: code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "config", "alias", "add", "https://jira.example.com", "https://old-jira.example.com")
	if code != 0 {
		t.Fatalf("alias add: code=%d err=%q", code, errOut)
	}
	reloaded, _ := config.Load(cfgPath)
	if len(reloaded.Instances["https://jira.example.com"].Aliases) != 1 {
		t.Fatalf("expected 1 alias, got %v", reloaded.Instances["https://jira.example.com"].Aliases)
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "config", "alias", "remove", "https://jira.example.com", "https://old-jira.example.com")
	if code != 0 {
		t.Fatalf("alias remove: code=%d err=%q", code, errOut)
	}
}

func TestDoctorChecksAndExitCodes(t *testing.T) {
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/serverInfo":
			// Intentionally report a different baseUrl to verify alias hint warning!
			_, _ = w.Write([]byte(`{"baseUrl":"https://canonical-jira.example.com","version":"10.3.0"}`))
		case "/rest/api/2/myself":
			_, _ = w.Write([]byte(`{"name":"ipetrov","displayName":"Ivan Petrov","active":true}`))
		}
	}))
	defer jiraSrv.Close()

	wikiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/applinks/1.0/manifest":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<manifest><typeId>confluence</typeId><version>10.2.0</version></manifest>`))
		case "/rest/api/user/current":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"username":"ipetrov","displayName":"Ivan Petrov","_links":{"base":"` + "http://" + r.Host + `"}}`))
		}
	}))
	defer wikiSrv.Close()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.Profiles["p"] = config.Profile{Jira: jiraSrv.URL, Confluence: wikiSrv.URL, Paths: []string{tmp}}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances[jiraSrv.URL] = config.Instance{Token: config.NewSecret("tj")}
	cfg.Instances[wikiSrv.URL] = config.Instance{Token: config.NewSecret("tw")}
	cfg.InstanceOrder = []string{jiraSrv.URL, wikiSrv.URL}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": filepath.Join(tmp, "state"),
	}
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "doctor")
	if code != 0 {
		t.Fatalf("expected healthy doctor exit 0 (warnings allowed), got %d\nout:\n%s\nerr:\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "config alias add") {
		t.Fatalf("expected baseUrl mismatch hint 'config alias add' in doctor output:\n%s", out)
	}

	// Missing config -> doctor exits 1.
	code, _, _ = runCLI(t, filepath.Join(tmp, "missing.yaml"), tmp, "", env, "doctor")
	if code != 1 {
		t.Fatalf("expected doctor exit 1 on missing config, got %d", code)
	}
}
