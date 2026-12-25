package safety

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func TestCheckReadOnlyRejectsBeforePreview(t *testing.T) {
	var out, errBuf bytes.Buffer
	executed := false
	req := WriteRequest{
		Profile:     "work",
		InstanceURL: "https://jira.example.com",
		Command:     "jira comment add",
		Target:      "PROJ-1",
		Instance:    config.Instance{ReadOnly: true},
		Yes:         false,
		Preview: output.PreviewData{
			Operation: "add comment to PROJ-1",
		},
		RenderPreview: func() string { return "preview text\n" },
		Execute: func() (any, map[string]any, func() string, error) {
			executed = true
			return nil, nil, nil, nil
		},
		Writer: &output.Writer{Out: &out, Err: &errBuf},
	}

	err := ExecuteWrite(req)
	if output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("ExitCodeOf(err) = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitPermission, err)
	}
	if executed {
		t.Fatal("Execute must not be called when read_only is true")
	}
	if out.Len() != 0 {
		t.Fatalf("expected no preview output on read_only, got %q", out.String())
	}

	if err := CheckReadOnly(config.Instance{ReadOnly: false}, "https://jira.example.com"); err != nil {
		t.Fatalf("CheckReadOnly(false) = %v, want nil", err)
	}
}

func TestWriteGatePreviewVsExecuteAndJournal(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.jsonl")
	j := &Journal{Path: journalPath}

	// 1. Preview mode (Yes=false): exit 10, Execute not called, journal untouched.
	t.Run("preview text", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		executed := false
		err := ExecuteWrite(WriteRequest{
			Profile:     "personal",
			InstanceURL: "https://jira.example.com",
			Command:     "jira comment add",
			Target:      "PROJ-123",
			Yes:         false,
			Preview: output.PreviewData{
				Operation: "add comment to PROJ-123",
				Target:    map[string]any{"issue": "PROJ-123"},
				Warnings:  []string{"line 1: warning"},
			},
			RenderPreview: func() string {
				return output.RenderPreviewText("personal", "jira.example.com", "add comment to PROJ-123", "Body:\n| hi\n", []string{"line 1: warning"})
			},
			Execute: func() (any, map[string]any, func() string, error) {
				executed = true
				return nil, nil, nil, nil
			},
			Writer:  &output.Writer{Out: &out, Err: &errBuf},
			Journal: j,
		})
		if output.ExitCodeOf(err) != output.ExitPreview {
			t.Fatalf("exit code = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitPreview, err)
		}
		if executed {
			t.Fatal("Execute called during preview")
		}
		if !strings.Contains(out.String(), "PREVIEW — nothing has been changed") {
			t.Fatalf("missing preview banner in %q", out.String())
		}
		if _, statErr := os.Stat(journalPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("journal must not be created on preview, stat err=%v", statErr)
		}
	})

	// 2. Preview JSON mode: envelope with preview:true and warnings array.
	t.Run("preview json", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		err := ExecuteWrite(WriteRequest{
			Profile:     "personal",
			InstanceURL: "https://jira.example.com",
			Command:     "jira comment add",
			Target:      "PROJ-123",
			Yes:         false,
			Preview: output.PreviewData{
				Operation: "add comment to PROJ-123",
				Target:    map[string]any{"issue": "PROJ-123"},
			},
			Execute: func() (any, map[string]any, func() string, error) {
				t.Fatal("Execute called during JSON preview")
				return nil, nil, nil, nil
			},
			Writer:  &output.Writer{Out: &out, Err: &errBuf, JSON: true},
			Journal: j,
		})
		if output.ExitCodeOf(err) != output.ExitPreview {
			t.Fatalf("exit code = %d, want %d", output.ExitCodeOf(err), output.ExitPreview)
		}
		var env map[string]any
		if uerr := json.Unmarshal(out.Bytes(), &env); uerr != nil {
			t.Fatalf("invalid json preview: %v (%q)", uerr, out.String())
		}
		data := env["data"].(map[string]any)
		if data["preview"] != true {
			t.Fatalf("data.preview = %v, want true", data["preview"])
		}
		if _, isSlice := data["warnings"].([]any); !isSlice {
			t.Fatalf("data.warnings must be JSON array, got %T (%v)", data["warnings"], data["warnings"])
		}
	})

	// 3. Execute success (Yes=true): calls Execute, writes JSON result & journal ok entry.
	t.Run("execute ok", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		err := ExecuteWrite(WriteRequest{
			Profile:     "personal",
			InstanceURL: "https://jira.example.com",
			Command:     "jira comment add",
			Target:      "PROJ-123",
			Yes:         true,
			Preview: output.PreviewData{
				Operation: "add comment to PROJ-123",
				Target:    map[string]any{"issue": "PROJ-123"},
			},
			Execute: func() (any, map[string]any, func() string, error) {
				return map[string]any{"id": "20001"}, map[string]any{"comment_id": "20001"}, func() string { return "added\n" }, nil
			},
			CWD:     "/work/repo",
			Writer:  &output.Writer{Out: &out, Err: &errBuf, JSON: true},
			Journal: j,
		})
		if err != nil {
			t.Fatalf("ExecuteWrite(ok) = %v", err)
		}
		var env struct {
			Data WriteResult `json:"data"`
		}
		if uerr := json.Unmarshal(out.Bytes(), &env); uerr != nil {
			t.Fatalf("unmarshal write result: %v (%q)", uerr, out.String())
		}
		if !env.Data.Journal || env.Data.Operation != "add comment to PROJ-123" {
			t.Fatalf("unexpected write result: %+v", env.Data)
		}
		raw, rerr := os.ReadFile(journalPath)
		if rerr != nil {
			t.Fatalf("read journal: %v", rerr)
		}
		if !strings.Contains(string(raw), `"result":"ok"`) || !strings.Contains(string(raw), `"comment_id":"20001"`) {
			t.Fatalf("unexpected journal line: %s", string(raw))
		}
	})

	// 4. Execute error (Yes=true): writes error journal entry and returns error.
	t.Run("execute error", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		wantErr := output.NewError(output.ExitConflict, "conflict", "stale version", "")
		err := ExecuteWrite(WriteRequest{
			Profile:     "personal",
			InstanceURL: "https://jira.example.com",
			Command:     "jira issue update",
			Target:      "PROJ-123",
			Yes:         true,
			Execute: func() (any, map[string]any, func() string, error) {
				return nil, map[string]any{"reason": "conflict"}, nil, wantErr
			},
			Writer:  &output.Writer{Out: &out, Err: &errBuf},
			Journal: j,
		})
		if output.ExitCodeOf(err) != output.ExitConflict {
			t.Fatalf("exit code = %d, want %d", output.ExitCodeOf(err), output.ExitConflict)
		}
		raw, _ := os.ReadFile(journalPath)
		if !strings.Contains(string(raw), `"result":"error"`) || !strings.Contains(string(raw), `"exit_code":6`) {
			t.Fatalf("expected error journal entry, got:\n%s", string(raw))
		}
	})

	// 5. Execute partial (Yes=true, ExitPartial): renders partial result AND returns ExitPartial.
	t.Run("execute partial renders result", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		partialErr := output.NewError(output.ExitPartial, "partial_upload", "1 of 2 failed", "")
		err := ExecuteWrite(WriteRequest{
			Profile:     "personal",
			InstanceURL: "https://jira.example.com",
			Command:     "jira attachment upload",
			Target:      "PROJ-123",
			Yes:         true,
			Execute: func() (any, map[string]any, func() string, error) {
				return map[string]any{"uploaded": 1}, map[string]any{"uploaded": 1, "failed": 1}, func() string {
					return "TABLE PARTIAL\n"
				}, partialErr
			},
			Writer:  &output.Writer{Out: &out, Err: &errBuf},
			Journal: j,
		})
		if output.ExitCodeOf(err) != output.ExitPartial {
			t.Fatalf("exit code = %d, want %d", output.ExitCodeOf(err), output.ExitPartial)
		}
		if !strings.Contains(out.String(), "TABLE PARTIAL") {
			t.Fatalf("expected partial table in stdout, got %q", out.String())
		}
	})

	// 6. Journal write failure warns to stderr without failing the command.
	t.Run("journal failure warns only", func(t *testing.T) {
		blockingFile := filepath.Join(dir, "not-a-dir")
		if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		badJournal := &Journal{Path: filepath.Join(blockingFile, "journal.jsonl")}
		var out, errBuf bytes.Buffer
		err := ExecuteWrite(WriteRequest{
			Profile:     "personal",
			InstanceURL: "https://jira.example.com",
			Command:     "jira comment delete",
			Target:      "PROJ-123/1",
			Yes:         true,
			Execute: func() (any, map[string]any, func() string, error) {
				return map[string]any{"deleted": true}, nil, func() string { return "deleted\n" }, nil
			},
			Writer:  &output.Writer{Out: &out, Err: &errBuf, JSON: true},
			Journal: badJournal,
		})
		if err != nil {
			t.Fatalf("command must succeed despite journal error, got %v", err)
		}
		if !strings.Contains(errBuf.String(), "warning:") || !strings.Contains(errBuf.String(), "journal") {
			t.Fatalf("expected journal warning on stderr, got %q", errBuf.String())
		}
		var env struct {
			Data WriteResult `json:"data"`
		}
		if uerr := json.Unmarshal(out.Bytes(), &env); uerr != nil {
			t.Fatalf("unmarshal: %v", uerr)
		}
		if env.Data.Journal {
			t.Fatal("expected data.journal=false when journal append fails")
		}
	})

	// 7. Journal PathErr or empty Path warns on --yes only, not in preview mode.
	t.Run("journal path error warns on yes only", func(t *testing.T) {
		cases := []struct {
			name    string
			journal *Journal
			wantMsg string
		}{
			{
				name:    "with PathErr",
				journal: &Journal{PathErr: errors.New("HOME is not set")},
				wantMsg: "warning: failed to write journal: HOME is not set\n",
			},
			{
				name:    "empty Path without PathErr",
				journal: &Journal{Path: ""},
				wantMsg: "warning: failed to write journal: journal path is not set\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				// Preview mode must not emit warning.
				var prevOut, prevErr bytes.Buffer
				perr := ExecuteWrite(WriteRequest{
					Profile:     "personal",
					InstanceURL: "https://jira.example.com",
					Command:     "jira comment add",
					Target:      "PROJ-123",
					Yes:         false,
					Preview:     output.PreviewData{Operation: "add comment"},
					Writer:      &output.Writer{Out: &prevOut, Err: &prevErr},
					Journal:     tc.journal,
				})
				if output.ExitCodeOf(perr) != output.ExitPreview {
					t.Fatalf("preview exit = %d, want %d", output.ExitCodeOf(perr), output.ExitPreview)
				}
				if prevErr.Len() != 0 {
					t.Fatalf("preview must not warn on journal path error, got %q", prevErr.String())
				}

				// --yes mode emits warning, leaves journal=false, exits 0.
				var out, errBuf bytes.Buffer
				err := ExecuteWrite(WriteRequest{
					Profile:     "personal",
					InstanceURL: "https://jira.example.com",
					Command:     "jira comment add",
					Target:      "PROJ-123",
					Yes:         true,
					Execute: func() (any, map[string]any, func() string, error) {
						return map[string]any{"ok": true}, nil, func() string { return "ok\n" }, nil
					},
					Writer:  &output.Writer{Out: &out, Err: &errBuf, JSON: true},
					Journal: tc.journal,
				})
				if err != nil {
					t.Fatalf("ExecuteWrite = %v, want nil", err)
				}
				if errBuf.String() != tc.wantMsg {
					t.Fatalf("stderr = %q, want %q", errBuf.String(), tc.wantMsg)
				}
				var env struct {
					Data WriteResult `json:"data"`
				}
				if uerr := json.Unmarshal(out.Bytes(), &env); uerr != nil {
					t.Fatalf("unmarshal: %v", uerr)
				}
				if env.Data.Journal {
					t.Fatal("expected data.journal=false")
				}
			})
		}
	})
}

func TestCheckOwnerAndVersion(t *testing.T) {
	if err := CheckOwner("comment", "10", "IPetrov", "", "ipetrov", ""); err != nil {
		t.Fatalf("case-insensitive username match failed: %v", err)
	}
	if err := CheckOwner("comment", "10", "", "JIRAUSER100", "", "jirauser100"); err != nil {
		t.Fatalf("userKey match failed: %v", err)
	}
	if err := CheckOwner("comment", "10", "asmirnova", "JIRAUSER2", "ipetrov", "JIRAUSER1"); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("mismatched owner exit code = %d, want %d", output.ExitCodeOf(err), output.ExitPermission)
	}
	if err := CheckOwner("comment", "10", "", "", "", ""); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("empty owner/current exit code = %d, want %d", output.ExitCodeOf(err), output.ExitPermission)
	}

	if err := CheckVersion(5, 5, "ipetrov", "2026-11-30T10:00:00Z"); err != nil {
		t.Fatalf("matching version failed: %v", err)
	}
	verr := CheckVersion(5, 7, "asmirnova", "2026-11-30 10:00+03:00")
	if output.ExitCodeOf(verr) != output.ExitConflict {
		t.Fatalf("version conflict exit code = %d, want %d", output.ExitCodeOf(verr), output.ExitConflict)
	}
	wantMsg := "page changed since version 5 (now 7 by asmirnova at 2026-11-30 10:00+03:00); re-read and re-apply the edit"
	if verr.Error() != wantMsg {
		t.Fatalf("version conflict message = %q, want %q", verr.Error(), wantMsg)
	}
}

func TestCheckOwnerAction(t *testing.T) {
	if err := CheckOwnerAction("edit", "worklog", "10421", "IPetrov", "", "ipetrov", ""); err != nil {
		t.Fatalf("case-insensitive username match failed: %v", err)
	}
	if err := CheckOwnerAction("edit", "worklog", "10421", "", "JIRAUSER100", "", "jirauser100"); err != nil {
		t.Fatalf("userKey match failed: %v", err)
	}

	assertDenied := func(t *testing.T, err error, wantMsg, wantHint string) {
		t.Helper()
		if output.ExitCodeOf(err) != output.ExitPermission {
			t.Fatalf("exit code = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitPermission, err)
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) {
			t.Fatalf("expected *output.CLIError, got %T (%v)", err, err)
		}
		if ce.Code != "not_owner" {
			t.Fatalf("Code = %q, want %q", ce.Code, "not_owner")
		}
		if ce.Message != wantMsg {
			t.Fatalf("Message = %q, want %q", ce.Message, wantMsg)
		}
		if ce.Hint != wantHint {
			t.Fatalf("Hint = %q, want %q", ce.Hint, wantHint)
		}
	}

	t.Run("edit denied", func(t *testing.T) {
		err := CheckOwnerAction("edit", "worklog", "10421", "asmirnova", "JIRAUSER2", "ipetrov", "JIRAUSER1")
		assertDenied(t, err,
			"cannot edit worklog 10421: owned by asmirnova, current user is ipetrov",
			"only your own items can be edited via atlctl; use the web UI for others",
		)
	})

	t.Run("delete denied", func(t *testing.T) {
		err := CheckOwnerAction("delete", "worklog", "10421", "asmirnova", "", "ipetrov", "")
		assertDenied(t, err,
			"cannot delete worklog 10421: owned by asmirnova, current user is ipetrov",
			"only your own items can be deleted via atlctl; use the web UI for others",
		)
	})

	t.Run("blank action defaults to delete", func(t *testing.T) {
		err := CheckOwnerAction("", "comment", "10", "asmirnova", "", "ipetrov", "")
		assertDenied(t, err,
			"cannot delete comment 10: owned by asmirnova, current user is ipetrov",
			"only your own items can be deleted via atlctl; use the web UI for others",
		)
	})
}
