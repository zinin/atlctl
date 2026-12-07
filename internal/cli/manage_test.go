package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func runCLI(t *testing.T, cfgPath, cwd, stdin string, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	defaultTmp := t.TempDir()
	defaultCache := filepath.Join(defaultTmp, "cache")
	defaultState := filepath.Join(defaultTmp, "state")
	defaultLocalAppData := filepath.Join(defaultTmp, "localappdata")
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
				if v, ok := env[k]; ok {
					return v, true
				}
			}
			switch k {
			case "XDG_CACHE_HOME":
				return defaultCache, true
			case "XDG_STATE_HOME":
				return defaultState, true
			case "LOCALAPPDATA":
				if env != nil {
					if v, ok := env["XDG_STATE_HOME"]; ok {
						return v, true
					}
				}
				return defaultLocalAppData, true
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

func TestDoctorProxyRedactionEnvProfileUnreachableAndConfigPathFailure(t *testing.T) {
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/serverInfo":
			_, _ = w.Write([]byte(`{"baseUrl":"` + "http://" + r.Host + `","version":"10.3.0"}`))
		case "/rest/api/2/myself":
			_, _ = w.Write([]byte(`{"name":"ipetrov","displayName":"Ivan Petrov","active":true}`))
		}
	}))
	defer jiraSrv.Close()

	tmp := t.TempDir()
	// Env profile works without config file + proxy credentials redacted in text and --json.
	envWithProxy := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": filepath.Join(tmp, "state"),
		"ATLCTL_URL":     jiraSrv.URL,
		"ATLCTL_TOKEN":   "env-tok",
		"ATLCTL_PRODUCT": "jira",
		"HTTPS_PROXY":    "http://alice:super-secret-pass@proxy.corp:3128/sub?x=1",
		"HTTP_PROXY":     "bob:another-secret@proxy2.corp:8080",
		"http_proxy":     "http://",
		"NO_PROXY":       "localhost,127.0.0.1",
	}
	code, out, errOut := runCLI(t, "", tmp, "", envWithProxy, "doctor")
	if code != 0 {
		t.Fatalf("doctor env profile failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "environment profile (ATLCTL_URL)") {
		t.Fatalf("expected env profile ok row, got:\n%s", out)
	}
	for _, secret := range []string{"super-secret-pass", "another-secret", "alice", "bob"} {
		if strings.Contains(out, secret) {
			t.Fatalf("doctor text leaked proxy credential %q:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "HTTPS_PROXY=http://proxy.corp:3128") ||
		!strings.Contains(out, "HTTP_PROXY=http://proxy2.corp:8080") ||
		!strings.Contains(out, "http_proxy=<set, unparseable>") ||
		!strings.Contains(out, "NO_PROXY=localhost,127.0.0.1") {
		t.Fatalf("unexpected sanitized proxy output:\n%s", out)
	}

	code, jsonOut, _ := runCLI(t, "", tmp, "", envWithProxy, "doctor", "--json")
	if code != 0 {
		t.Fatalf("doctor --json env profile failed: code=%d out=%q", code, jsonOut)
	}
	for _, secret := range []string{"super-secret-pass", "another-secret"} {
		if strings.Contains(jsonOut, secret) {
			t.Fatalf("doctor --json leaked proxy credential %q:\n%s", secret, jsonOut)
		}
	}

	// Unreachable instance with missing token reports "unreachable:" (not "reachable").
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadAddr := "http://" + ln.Addr().String()
	_ = ln.Close()

	auth401Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer auth401Srv.Close()

	cfgPath := filepath.Join(tmp, "unreach.yaml")
	cfg := config.Empty(cfgPath)
	cfg.Profiles["p"] = config.Profile{Jira: deadAddr, Confluence: auth401Srv.URL}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances[deadAddr] = config.Instance{}
	cfg.Instances[auth401Srv.URL] = config.Instance{}
	cfg.InstanceOrder = []string{deadAddr, auth401Srv.URL}
	_ = cfg.Save()

	baseEnv := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": filepath.Join(tmp, "state"),
	}
	code, out, _ = runCLI(t, cfgPath, tmp, "", baseEnv, "doctor", "--timeout", "2s")
	if code != 1 {
		t.Fatalf("expected doctor fail (1), got %d", code)
	}
	if !strings.Contains(out, "unreachable:") {
		t.Fatalf("expected unreachable for dead server:\n%s", out)
	}
	if !strings.Contains(out, "reachable, but token missing") {
		t.Fatalf("expected reachable for 401 server:\n%s", out)
	}

	// Single config fail row when configPath fails.
	t.Setenv("HOME", "")
	code, jsonOut, _ = runCLI(t, "", tmp, "", map[string]string{}, "doctor", "--json")
	if code != 1 {
		t.Fatalf("expected doctor fail when HOME empty, got %d", code)
	}
	var docPayload struct {
		Data struct {
			Checks []doctorCheck `json:"checks"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &docPayload); err != nil {
		t.Fatalf("parse doctor json: %v\n%s", err, jsonOut)
	}
	cfgRows := 0
	for _, ch := range docPayload.Data.Checks {
		if ch.Check == "config" {
			cfgRows++
		}
	}
	if cfgRows != 1 {
		t.Fatalf("expected exactly 1 config row when configPath fails, got %d: %+v", cfgRows, docPayload.Data.Checks)
	}
}

func TestAuthEmptyIdentityUnreachableAndManifestDetection(t *testing.T) {
	// Jira 200 {} and Confluence 200 {} -> exit 5, no panic, nothing saved.
	emptyJira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/serverInfo" {
			_, _ = w.Write([]byte(`{"version":"10.3.0"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer emptyJira.Close()

	emptyWiki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/applinks/1.0/manifest" {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<manifest><typeId>confluence</typeId><version>10.2.0</version></manifest>`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer emptyWiki.Close()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "empty-id.yaml")

	code, _, errOut := runCLI(t, cfgPath, tmp, "tok1\n", nil, "auth", "login", emptyJira.URL)
	if code != output.ExitPermission {
		t.Fatalf("Jira {} login exit = %d, want 5 (err=%q)", code, errOut)
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "tok2\n", nil, "auth", "login", emptyWiki.URL)
	if code != output.ExitPermission {
		t.Fatalf("Confluence {} login exit = %d, want 5 (err=%q)", code, errOut)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("auth login must not save anything on {} identity")
	}

	// auth status & doctor must not panic when server returns 200 {}.
	cfg := config.Empty(cfgPath)
	cfg.Profiles["p"] = config.Profile{Jira: emptyJira.URL, Confluence: emptyWiki.URL}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances[emptyJira.URL] = config.Instance{Token: config.NewSecret("tok1")}
	cfg.Instances[emptyWiki.URL] = config.Instance{Token: config.NewSecret("tok2")}
	cfg.InstanceOrder = []string{emptyJira.URL, emptyWiki.URL}
	_ = cfg.Save()

	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "auth", "status")
	if code != 0 {
		t.Fatalf("auth status should not panic/crash on {}, got code %d", code)
	}
	code, _, _ = runCLI(t, cfgPath, tmp, "", map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": filepath.Join(tmp, "state"),
	}, "doctor")
	if code != 1 {
		t.Fatalf("doctor should report fail without panic on {}, got code %d", code)
	}

	// Jira with anonymous serverInfo 401 + applinks manifest typeId=jira -> detected as Jira.
	closedJira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/2/serverInfo":
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"10.4.0"}`))
		case "/rest/applinks/1.0/manifest":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<manifest><typeId>jira</typeId><version>10.4.0</version></manifest>`))
		case "/rest/api/2/myself":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"jdoe","displayName":"John Doe","active":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer closedJira.Close()

	jiraDetectCfg := filepath.Join(tmp, "detect-jira.yaml")
	code, out, errOut := runCLI(t, jiraDetectCfg, tmp, "valid-tok\n", nil, "auth", "login", closedJira.URL)
	if code != 0 || !strings.Contains(out, "on jira") {
		t.Fatalf("expected Jira detection via manifest typeId=jira: code=%d out=%q err=%q", code, out, errOut)
	}

	// Unreachable server in auth login -> exit 7 (not 5), nothing saved.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadURL := "http://" + ln.Addr().String()
	_ = ln.Close()

	deadCfgPath := filepath.Join(tmp, "dead.yaml")
	deadCfg := config.Empty(deadCfgPath)
	deadCfg.Profiles["p"] = config.Profile{Jira: deadURL}
	deadCfg.ProfileOrder = []string{"p"}
	deadCfg.Instances[deadURL] = config.Instance{}
	deadCfg.InstanceOrder = []string{deadURL}
	_ = deadCfg.Save()

	code, _, errOut = runCLI(t, deadCfgPath, tmp, "tok\n", nil, "auth", "login", deadURL, "--timeout", "2s")
	if code != output.ExitNetwork {
		t.Fatalf("unreachable auth login exit = %d, want 7 (err=%q)", code, errOut)
	}
	reloaded, _ := config.Load(deadCfgPath)
	if !reloaded.Instances[deadURL].Token.IsEmpty() {
		t.Fatalf("token must not be saved when server is unreachable")
	}
}

func TestProfileAddAbsPathMissingTokensResolveFallbackAndLocalCommandsUnderEnv(t *testing.T) {
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "workspace")
	_ = os.MkdirAll(workDir, 0o755)
	cfgPath := filepath.Join(tmp, "config.yaml")

	// profile add --path . stores absolute path.
	code, _, errOut := runCLI(t, cfgPath, workDir, "", nil,
		"profile", "add", "work", "--jira", "https://jira.example.com", "--path", ".")
	if code != 0 {
		t.Fatalf("profile add --path . failed: code=%d err=%q", code, errOut)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Profiles["work"].Paths) != 1 || cfg.Profiles["work"].Paths[0] != workDir {
		t.Fatalf("stored paths = %v, want [%s]", cfg.Profiles["work"].Paths, workDir)
	}

	// profile add --json with token already present serializes missing_tokens as [] (not null).
	cfg.Instances["https://jira.example.com"] = config.Instance{Token: config.NewSecret("tok")}
	_ = cfg.Save()
	code, out, errOut := runCLI(t, cfgPath, workDir, "", nil,
		"profile", "add", "work", "--jira", "https://jira.example.com", "--json")
	if code != 0 {
		t.Fatalf("profile add --json failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, `"missing_tokens":[]`) {
		t.Fatalf("expected missing_tokens as [], got: %s", out)
	}

	// config alias add rejects alias matching instance URL itself (exit 2).
	code, _, errOut = runCLI(t, cfgPath, workDir, "", nil,
		"config", "alias", "add", "https://jira.example.com", "http://jira.example.com")
	if code != output.ExitUsage {
		t.Fatalf("self alias exit = %d, want 2 (err=%q)", code, errOut)
	}

	// Confluence-only profile: `profile resolve` without target/--product falls back to Confluence.
	wikiOnlyCfgPath := filepath.Join(tmp, "wiki-only.yaml")
	wcfg := config.Empty(wikiOnlyCfgPath)
	wcfg.DefaultProfile = "docs"
	wcfg.Profiles["docs"] = config.Profile{Confluence: "https://wiki.example.com"}
	wcfg.ProfileOrder = []string{"docs"}
	wcfg.Instances["https://wiki.example.com"] = config.Instance{}
	wcfg.InstanceOrder = []string{"https://wiki.example.com"}
	_ = wcfg.Save()

	code, out, errOut = runCLI(t, wikiOnlyCfgPath, tmp, "", nil, "profile", "resolve")
	if code != 0 || !strings.Contains(out, "Product:  confluence") || !strings.Contains(out, "https://wiki.example.com") {
		t.Fatalf("Confluence-only profile resolve failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Local config commands still edit config file even when ATLCTL_URL/ATLCTL_TOKEN are set.
	envProfile := map[string]string{
		"ATLCTL_URL":     "https://ci-jira.example.com",
		"ATLCTL_TOKEN":   "ci-token",
		"ATLCTL_PRODUCT": "jira",
	}
	otherDir := filepath.Join(tmp, "other-repo")
	_ = os.MkdirAll(otherDir, 0o755)
	for _, args := range [][]string{
		{"config", "alias", "add", "https://jira.example.com", "https://legacy-jira.example.com"},
		{"config", "alias", "remove", "https://jira.example.com", "https://legacy-jira.example.com"},
		{"profile", "default", "work"},
		{"profile", "use", "work", "--path", otherDir},
		{"profile", "unuse", "--path", otherDir},
		{"auth", "logout", "https://jira.example.com"},
		{"profile", "remove", "work"},
	} {
		code, out, errOut = runCLI(t, cfgPath, tmp, "", envProfile, args...)
		if code != 0 {
			t.Fatalf("local command %v failed under env profile: code=%d out=%q err=%q", args, code, out, errOut)
		}
	}

	// auth logout when no token is stored -> exit 0, clear message and logged_out: false.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", envProfile, "auth", "logout", "https://jira.example.com")
	if code != 0 || !strings.Contains(out, "No token stored for https://jira.example.com.") {
		t.Fatalf("logout without token text: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", envProfile, "auth", "logout", "https://jira.example.com", "--json")
	if code != 0 || !strings.Contains(out, `"logged_out":false`) {
		t.Fatalf("logout without token json: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestRootFlagsValidationDebugOverrideUsageMatcherAndLongHelp(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "p"
	cfg.Profiles["p"] = config.Profile{Jira: "https://jira.example.com"}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances["https://jira.example.com"] = config.Instance{Token: config.NewSecret("tok")}
	cfg.InstanceOrder = []string{"https://jira.example.com"}
	_ = cfg.Save()

	// -o on unsupported command -> exit 2 before running command.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "profile", "list", "-o", filepath.Join(tmp, "out.txt"))
	if code != output.ExitUsage || !strings.Contains(errOut, `flag -o/--output is not supported by "atlctl profile list"`) {
		t.Fatalf("unsupported -o exit=%d err=%q", code, errOut)
	}
	// -o - rejected early with exit 2 (before any API call).
	code, _, errOut = runCLI(t, filepath.Join(tmp, "nonexistent.yaml"), tmp, "", nil, "jira", "issue", "get", "PROJ-1", "-o", "-")
	if code != output.ExitUsage || !strings.Contains(errOut, "'-' is not allowed") {
		t.Fatalf("-o - early rejection exit=%d err=%q", code, errOut)
	}

	// --debug=false overrides ATLCTL_DEBUG=1.
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/issue/PROJ-1" {
			_, _ = w.Write([]byte(`{"id":"1","key":"PROJ-1","fields":{"summary":"S","issuetype":{"name":"Task"},"status":{"name":"Open"}}}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer jiraSrv.Close()

	dbgCfg := filepath.Join(tmp, "dbg.yaml")
	dcfg := config.Empty(dbgCfg)
	dcfg.DefaultProfile = "p"
	dcfg.Profiles["p"] = config.Profile{Jira: jiraSrv.URL}
	dcfg.ProfileOrder = []string{"p"}
	dcfg.Instances[jiraSrv.URL] = config.Instance{Token: config.NewSecret("tok"), Insecure: true}
	dcfg.InstanceOrder = []string{jiraSrv.URL}
	_ = dcfg.Save()

	envDbg := map[string]string{"ATLCTL_DEBUG": "1"}
	code, _, errOut = runCLI(t, dbgCfg, tmp, "", envDbg, "jira", "issue", "get", "PROJ-1", "--comments", "0", "--debug=false")
	if code != 0 {
		t.Fatalf("jira issue get --debug=false failed: code=%d err=%q", code, errOut)
	}
	if strings.Contains(errOut, "debug:") {
		t.Fatalf("--debug=false did not override ATLCTL_DEBUG=1: err=%q", errOut)
	}

	// Insecure TLS warning printed at most once per instance URL per CLI run.
	var warnOut bytes.Buffer
	a := &app{rt: &Runtime{Err: &warnOut}}
	_, _ = a.newHTTPClient(jiraSrv.URL, config.Instance{Insecure: true})
	_, _ = a.newHTTPClient(jiraSrv.URL, config.Instance{Insecure: true})
	if count := strings.Count(warnOut.String(), "TLS certificate verification is disabled"); count != 1 {
		t.Fatalf("expected insecure warning once per URL, got %d in %q", count, warnOut.String())
	}

	// isCobraUsageError matches prefixes only.
	if !isCobraUsageError(errors.New("accepts 1 arg(s), received 0")) {
		t.Fatalf("expected prefix match to be classified as usage error")
	}
	if isCobraUsageError(errors.New("server accepts only application/json")) {
		t.Fatalf("non-prefix substring must not be classified as usage error")
	}

	// Every atlctl command has non-empty Use, Short, and Long help.
	root := NewRootCmd(&Runtime{})
	var checkCmd func(*cobra.Command)
	checkCmd = func(c *cobra.Command) {
		if c.Name() == "completion" || c.Name() == "help" {
			return
		}
		if strings.TrimSpace(c.Use) == "" || strings.TrimSpace(c.Short) == "" || strings.TrimSpace(c.Long) == "" {
			t.Errorf("command %q missing Use/Short/Long: Use=%q Short=%q Long=%q", c.CommandPath(), c.Use, c.Short, c.Long)
		}
		for _, sub := range c.Commands() {
			checkCmd(sub)
		}
	}
	checkCmd(root)
}

type hookReader struct {
	before func()
	fired  bool
	r      io.Reader
}

func (h *hookReader) Read(p []byte) (int, error) {
	if !h.fired {
		h.fired = true
		if h.before != nil {
			h.before()
		}
	}
	return h.r.Read(p)
}

func TestAuthLoginPreservesConcurrentConfigChanges(t *testing.T) {
	const goodToken = "atlctl-concurrent-login-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/serverInfo":
			_, _ = w.Write([]byte(`{"baseUrl":"` + "http://" + r.Host + `","version":"10.3.2"}`))
		case "/rest/api/2/myself":
			if r.Header.Get("Authorization") != "Bearer "+goodToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"name":"ipetrov","key":"u1","displayName":"Ivan Petrov","active":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	initial := config.Empty(cfgPath)
	initial.Profiles["work"] = config.Profile{Jira: srv.URL}
	initial.ProfileOrder = []string{"work"}
	initial.Instances[srv.URL] = config.Instance{}
	initial.InstanceOrder = []string{srv.URL}
	if err := initial.Save(); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	var out, errBuf bytes.Buffer
	rt := &Runtime{
		In: &hookReader{
			before: func() {
				// Simulate another command modifying config.yaml while auth login waits for stdin.
				other, err := config.Load(cfgPath)
				if err != nil {
					t.Errorf("concurrent load: %v", err)
					return
				}
				other.Profiles["concurrent"] = config.Profile{Confluence: "https://wiki.other.example.com"}
				other.ProfileOrder = append(other.ProfileOrder, "concurrent")
				inst := other.Instances[srv.URL]
				inst.Aliases = append(inst.Aliases, "https://alias-jira.example.com")
				other.Instances[srv.URL] = inst
				if err := other.Save(); err != nil {
					t.Errorf("concurrent save: %v", err)
				}
			},
			r: strings.NewReader(goodToken + "\n"),
		},
		Out:   &out,
		Err:   &errBuf,
		Getwd: func() (string, error) { return tmp, nil },
		LookupEnv: func(k string) (string, bool) {
			if k == "ATLCTL_CONFIG" {
				return cfgPath, true
			}
			return "", false
		},
	}

	code := ExecuteWithRuntime(rt, []string{"auth", "login", srv.URL})
	if code != 0 {
		t.Fatalf("auth login failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if got := reloaded.Instances[srv.URL].Token.Value(); got != goodToken {
		t.Fatalf("saved token = %q, want %q", got, goodToken)
	}
	if _, ok := reloaded.Profiles["concurrent"]; !ok {
		t.Fatalf("concurrent profile was overwritten by auth login")
	}
	aliases := reloaded.Instances[srv.URL].Aliases
	if len(aliases) != 1 || aliases[0] != "https://alias-jira.example.com" {
		t.Fatalf("concurrent alias was overwritten by auth login: %v", aliases)
	}
}

func TestAuthLogoutAndProfileUnuseWithYAMLMergeKeys(t *testing.T) {
	tmp := t.TempDir()
	dirA := filepath.Join(tmp, "dir-a")
	dirB := filepath.Join(tmp, "dir-b")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)

	cfgPath := filepath.Join(tmp, "config.yaml")
	yamlBody := "version: 1\n" +
		"profiles:\n" +
		"  a: &baseprof\n" +
		"    jira: https://a.example.com\n" +
		"    paths:\n" +
		"      - " + dirA + "\n" +
		"  b:\n" +
		"    <<: *baseprof\n" +
		"    jira: https://b.example.com\n" +
		"    paths:\n" +
		"      - " + dirB + "\n" +
		"instances:\n" +
		"  https://a.example.com: &baseinst\n" +
		"    token: X\n" +
		"  https://b.example.com:\n" +
		"    <<: *baseinst\n"
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// auth logout on b removes b's inherited token without affecting a.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "auth", "logout", "https://b.example.com")
	if code != 0 || !strings.Contains(out, "Removed token for https://b.example.com.") {
		t.Fatalf("auth logout b failed: code=%d out=%q err=%q", code, out, errOut)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload after logout: %v", err)
	}
	if !cfg.Instances["https://b.example.com"].Token.IsEmpty() {
		t.Fatalf("b still has token after logout: %q", cfg.Instances["https://b.example.com"].Token.Value())
	}
	if cfg.Instances["https://a.example.com"].Token.Value() != "X" {
		t.Fatalf("a token changed: %q", cfg.Instances["https://a.example.com"].Token.Value())
	}

	// profile unuse on b's path removes it permanently without resurrecting a's inherited path.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "profile", "unuse", "--path", dirB)
	if code != 0 {
		t.Fatalf("profile unuse failed: code=%d err=%q", code, errOut)
	}
	cfg2, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload after unuse: %v", err)
	}
	if len(cfg2.Profiles["b"].Paths) != 0 {
		t.Fatalf("b paths resurrected after unuse: %v", cfg2.Profiles["b"].Paths)
	}
	if len(cfg2.Profiles["a"].Paths) != 1 || cfg2.Profiles["a"].Paths[0] != dirA {
		t.Fatalf("a paths altered: %v", cfg2.Profiles["a"].Paths)
	}
}

func TestProfileResolveConfluenceSpaceTargets(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.Profiles["personal"] = config.Profile{Confluence: "https://wiki-a.example.com"}
	cfg.Profiles["work"] = config.Profile{Confluence: "https://wiki-b.example.com"}
	cfg.ProfileOrder = []string{"personal", "work"}
	cfg.Instances["https://wiki-a.example.com"] = config.Instance{}
	cfg.Instances["https://wiki-b.example.com"] = config.Instance{}
	cfg.InstanceOrder = []string{"https://wiki-a.example.com", "https://wiki-b.example.com"}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Space URL without --product infers Confluence and resolves by URL rule.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "profile", "resolve", "https://wiki-b.example.com/display/DEV")
	if code != 0 || !strings.Contains(out, "Profile:  work") || !strings.Contains(out, "Product:  confluence") || !strings.Contains(out, "Rule:     url") {
		t.Fatalf("resolve space URL failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Space overview URL with --product confluence resolves by URL rule.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "profile", "resolve", "https://wiki-a.example.com/spaces/~jdoe/overview", "--product", "confluence")
	if code != 0 || !strings.Contains(out, "Profile:  personal") || !strings.Contains(out, "Product:  confluence") || !strings.Contains(out, "Rule:     url") {
		t.Fatalf("resolve space overview URL failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Bare space key with --product confluence and explicit --profile resolves cleanly.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "profile", "resolve", "DEV", "--product", "confluence", "--profile", "work")
	if code != 0 || !strings.Contains(out, "Profile:  work") || !strings.Contains(out, "Product:  confluence") {
		t.Fatalf("resolve bare space key failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Bare space key without --product still fails with exit 2 (invalid_target).
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "profile", "resolve", "DEV")
	if code != output.ExitUsage {
		t.Fatalf("resolve bare DEV without --product: exit=%d, want %d (out=%q err=%q)", code, output.ExitUsage, out, errOut)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "profile", "resolve", "DEV", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"code":"invalid_target"`) {
		t.Fatalf("resolve bare DEV --json without --product: exit=%d out=%q err=%q", code, out, errOut)
	}

	// Neither a page nor a space target with --product confluence: exit 2, hint lists page and space forms.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "profile", "resolve", "~", "--product", "confluence", "--json")
	if code != output.ExitUsage {
		t.Fatalf("resolve '~' --product confluence --json: exit=%d, want %d (out=%q err=%q)", code, output.ExitUsage, out, errOut)
	}
	var tildeErr struct {
		Error struct {
			Code string `json:"code"`
			Hint string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(errOut), &tildeErr); err != nil {
		t.Fatalf("unmarshal error JSON: %v (raw=%q)", err, errOut)
	}
	if tildeErr.Error.Code != "invalid_confluence_target" {
		t.Errorf("resolve '~' error code = %q, want invalid_confluence_target", tildeErr.Error.Code)
	}
	if !strings.Contains(tildeErr.Error.Hint, "PAGE_ID") || !strings.Contains(tildeErr.Error.Hint, "~username") {
		t.Errorf("resolve '~' hint must list page and space forms, got %q", tildeErr.Error.Hint)
	}
}
