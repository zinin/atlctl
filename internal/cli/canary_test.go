package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
)

func TestTokenCanaryStage1(t *testing.T) {
	canary := "atlctl-canary-s1-secret-948271"

	// Normal reads + --debug + --json.
	cfgPath, jiraURL, _, cleanup := setupStage1TestEnv(t, canary)
	defer cleanup()
	tmp := t.TempDir()
	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": filepath.Join(tmp, "state"),
	}

	readInvocations := [][]string{
		{"jira", "issue", "get", "PROJ-123", "--debug"},
		{"jira", "issue", "get", "PROJ-123", "--debug", "--json"},
		{"jira", "search", "project = PROJ", "--debug"},
		{"jira", "attachment", "list", "PROJ-123", "--debug"},
		{"jira", "attachment", "download", "PROJ-123", "upload.log", "--dir", filepath.Join(tmp, "dl"), "--debug"},
		{"wiki", "page", "get", "123456", "--debug"},
		{"wiki", "page", "get", "123456", "--debug", "--json"},
		{"wiki", "page", "children", "123456", "--debug"},
		{"wiki", "comment", "list", "123456", "--debug"},
		{"wiki", "search", "--text", "camera", "--debug"},
		{"wiki", "attachment", "list", "123456", "--debug"},
		{"wiki", "attachment", "download", "123456", "notes.txt", "--dir", filepath.Join(tmp, "wiki-dl"), "--debug"},
		{"config", "show"},
		{"profile", "list"},
	}
	for _, args := range readInvocations {
		_, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
			t.Fatalf("CANARY LEAKED on %v!\nstdout: %s\nstderr: %s", args, out, errOut)
		}
	}

	// auth login with --debug and --json must never leak the token.
	loginCfg := filepath.Join(t.TempDir(), "login-config.yaml")
	for _, args := range [][]string{
		{"auth", "login", jiraURL, "--debug"},
		{"auth", "login", jiraURL, "--debug", "--json"},
	} {
		_, out, errOut := runCLI(t, loginCfg, tmp, canary+"\n", env, args...)
		if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
			t.Fatalf("CANARY LEAKED on %v!\nstdout: %s\nstderr: %s", args, out, errOut)
		}
	}

	// Error statuses (400, 401, 403, 404, 409, 500) where server echoes Authorization header in JSON body.
	for _, status := range []int{400, 401, 403, 404, 409, 500} {
		errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"message":"echoed header: %s"}`, r.Header.Get("Authorization"))
		}))
		errCfgPath := filepath.Join(t.TempDir(), "config.yaml")
		cfg := config.Empty(errCfgPath)
		cfg.DefaultProfile = "p"
		cfg.Profiles["p"] = config.Profile{Jira: errSrv.URL, Confluence: errSrv.URL}
		cfg.ProfileOrder = []string{"p"}
		cfg.Instances[errSrv.URL] = config.Instance{Token: config.NewSecret(canary)}
		cfg.InstanceOrder = []string{errSrv.URL}
		_ = cfg.Save()

		for _, args := range [][]string{
			{"jira", "issue", "get", "PROJ-1", "--debug"},
			{"jira", "issue", "get", "PROJ-1", "--debug", "--json"},
			{"wiki", "page", "get", "123456", "--debug"},
			{"wiki", "page", "get", "123456", "--debug", "--json"},
			{"wiki", "comment", "list", "123456", "--debug"},
			{"wiki", "search", "--text", "x", "--debug"},
			{"auth", "login", errSrv.URL, "--debug"},
			{"auth", "status", "--debug"},
			{"doctor", "--debug"},
		} {
			stdin := ""
			if args[0] == "auth" && args[1] == "login" {
				stdin = canary + "\n"
			}
			_, out, errOut := runCLI(t, errCfgPath, tmp, stdin, env, args...)
			if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
				t.Fatalf("CANARY LEAKED on status %d %v!\nstdout: %s\nstderr: %s", status, args, out, errOut)
			}
		}
		errSrv.Close()
	}
}
