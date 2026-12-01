package safety

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestJournalAppendPermissionsAndRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state", "journal.jsonl")
	j := &Journal{Path: path, maxBytes: 220}

	e1 := JournalEntry{
		AtlctlVersion: "0.1.0",
		Profile:       "personal",
		Instance:      "https://jira.example.com",
		Command:       "jira comment add",
		Target:        "PROJ-123",
		Result:        "ok",
		ExitCode:      0,
		Details:       map[string]any{"comment_id": "20001"},
		CWD:           "/tmp/work",
	}
	if err := j.Append(e1); err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("journal perms = %o, want 0600", fi.Mode().Perm())
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	var decoded JournalEntry
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("invalid jsonl %q: %v", string(raw), err)
	}
	if decoded.TS == "" || decoded.Command != "jira comment add" || decoded.Target != "PROJ-123" {
		t.Fatalf("unexpected decoded entry: %+v", decoded)
	}

	// Append enough entries to trigger rotation to journal.jsonl.1.
	for i := 0; i < 3; i++ {
		if err := j.Append(e1); err != nil {
			t.Fatalf("Append %d: %v", i+2, err)
		}
	}
	rotPath := path + ".1"
	rotBytes, err := os.ReadFile(rotPath)
	if err != nil || !strings.Contains(string(rotBytes), `"jira comment add"`) {
		t.Fatalf("expected rotated file %s: err=%v content=%q", rotPath, err, string(rotBytes))
	}
}
