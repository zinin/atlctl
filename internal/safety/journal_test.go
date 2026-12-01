package safety

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

func TestJournalCrossProcessRotationHelper(t *testing.T) {
	path := os.Getenv("ATLCTL_TEST_JOURNAL_PATH")
	worker := os.Getenv("ATLCTL_TEST_JOURNAL_WORKER")
	if path == "" || worker == "" {
		return
	}
	j := &Journal{Path: path, maxBytes: 2500}
	for i := 0; i < 6; i++ {
		if err := j.Append(JournalEntry{
			AtlctlVersion: "0.1.0",
			Profile:       "personal",
			Instance:      "https://jira.example.com",
			Command:       "jira comment add",
			Target:        fmt.Sprintf("PROJ-%s-%d", worker, i),
			Result:        "ok",
			ExitCode:      0,
		}); err != nil {
			t.Fatalf("worker %s append %d: %v", worker, i, err)
		}
	}
}

func TestJournalCrossProcessRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal.jsonl")

	const workers = 4
	const perWorker = 6
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestJournalCrossProcessRotationHelper$")
			cmd.Env = append(os.Environ(),
				"ATLCTL_TEST_JOURNAL_PATH="+path,
				fmt.Sprintf("ATLCTL_TEST_JOURNAL_WORKER=%d", id),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				errCh <- fmt.Errorf("worker %d: %v\n%s", id, err, string(out))
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	seen := map[string]bool{}
	for _, p := range []string{path, path + ".1"} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			var e JournalEntry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatalf("corrupted JSON line in %s: %q (%v)", p, line, err)
			}
			seen[e.Target] = true
		}
	}
	wantTotal := workers * perWorker
	if len(seen) != wantTotal {
		t.Fatalf("unique journal targets across journal + .1 = %d, want %d (concurrent rotation lost entries)", len(seen), wantTotal)
	}
}
