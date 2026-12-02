package safety

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// JournalMaxBytes is the 10 MiB rotation threshold for journal.jsonl (§10.5).
const JournalMaxBytes = 10 * 1024 * 1024

// JournalEntry records metadata for one executed (--yes) write command (§10.5).
// Never populate Details with text bodies, file contents, or tokens.
type JournalEntry struct {
	TS            string         `json:"ts"`
	AtlctlVersion string         `json:"atlctl_version"`
	Profile       string         `json:"profile,omitempty"`
	Instance      string         `json:"instance,omitempty"`
	Command       string         `json:"command"`
	Target        string         `json:"target,omitempty"`
	Result        string         `json:"result"`
	ExitCode      int            `json:"exit_code"`
	Details       map[string]any `json:"details,omitempty"`
	CWD           string         `json:"cwd,omitempty"`
}

// Journal appends structured JSONL audit records to Path with 0600 perms and rotation.
type Journal struct {
	Path     string
	PathErr  error
	mu       sync.Mutex
	maxBytes int64
}

// Append writes one JSON line to the journal, rotating to Path+".1" when size exceeds 10 MiB.
func (j *Journal) Append(e JournalEntry) error {
	if j == nil || j.Path == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339)
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	dir := filepath.Dir(j.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	unlock, err := lockJournalFile(j.Path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()

	limit := j.maxBytes
	if limit <= 0 {
		limit = JournalMaxBytes
	}
	if fi, err := os.Stat(j.Path); err == nil && fi.Size()+int64(len(line)) > limit {
		rot := j.Path + ".1"
		_ = os.Remove(rot)
		_ = os.Rename(j.Path, rot)
	}

	f, err := os.OpenFile(j.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
