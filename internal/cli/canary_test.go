package cli

import (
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
	cfgPath, _, _, cleanup := setupStage1TestEnv(t, canary)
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
		{"wiki", "search", "--text", "camera", "--debug"},
		{"config", "show"},
		{"profile", "list"},
	}
	for _, args := range readInvocations {
		_, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
			t.Fatalf("CANARY LEAKED on %v!\nstdout: %s\nstderr: %s", args, out, errOut)
		}
	}

	// Error statuses (401, 403, 404, 500) + auth status + doctor with --debug and --json.
	for _, status := range []int{401, 403, 404, 500} {
		errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"err"}`))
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
			{"auth", "status", "--debug"},
			{"doctor", "--debug"},
		} {
			_, out, errOut := runCLI(t, errCfgPath, tmp, "", env, args...)
			if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
				t.Fatalf("CANARY LEAKED on status %d %v!\nstdout: %s\nstderr: %s", status, args, out, errOut)
			}
		}
		errSrv.Close()
	}
}
