package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/version"
)

func TestVersionCommandTextAndJSON(t *testing.T) {
	origV, origC, origD := version.Version, version.Commit, version.Date
	t.Cleanup(func() { version.Version, version.Commit, version.Date = origV, origC, origD })
	version.Version, version.Commit, version.Date = "0.1.0", "abc1234", "2026-12-10"

	var out, errBuf bytes.Buffer
	rt := &Runtime{
		In:        strings.NewReader(""),
		Out:       &out,
		Err:       &errBuf,
		Getwd:     func() (string, error) { return "/tmp", nil },
		LookupEnv: func(string) (string, bool) { return "", false },
	}
	cmd := NewRootCmd(rt)
	cmd.SetArgs([]string{"version"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("version text failed: %v", err)
	}
	if got, want := strings.TrimSpace(out.String()), version.Current().String(); got != want {
		t.Fatalf("text output = %q, want %q", got, want)
	}

	out.Reset()
	errBuf.Reset()
	cmd = NewRootCmd(rt)
	cmd.SetArgs([]string{"version", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("version --json failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	for _, k := range []string{"version", "commit", "date", "os", "arch", "go"} {
		if _, ok := payload[k]; !ok {
			t.Fatalf("missing key %q in %v", k, payload)
		}
	}
	if payload["version"] != "0.1.0" || payload["commit"] != "abc1234" {
		t.Fatalf("unexpected payload: %v", payload)
	}
}
