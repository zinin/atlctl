package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExitCodesAndJSONError(t *testing.T) {
	codes := []int{ExitOK, ExitError, ExitUsage, ExitConfig, ExitNotFound, ExitPermission, ExitConflict, ExitNetwork, ExitPartial, ExitPreview}
	want := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 10}
	for i := range codes {
		if codes[i] != want[i] {
			t.Fatalf("exit code[%d] = %d, want %d", i, codes[i], want[i])
		}
	}

	if ExitCodeOf(nil) != ExitOK {
		t.Fatalf("ExitCodeOf(nil) = %d, want 0", ExitCodeOf(nil))
	}
	if ExitCodeOf(errors.New("plain")) != ExitError {
		t.Fatalf("ExitCodeOf(plain) = %d, want 1", ExitCodeOf(errors.New("plain")))
	}

	err := NewError(ExitNotFound, "not_found", "issue PROJ-999 not found", "check the key; do not retry another profile")
	if ExitCodeOf(err) != ExitNotFound {
		t.Fatalf("ExitCodeOf = %d, want 4", ExitCodeOf(err))
	}

	var out, errBuf bytes.Buffer
	w := &Writer{Out: &out, Err: &errBuf, JSON: true}
	w.WriteError(err)

	if out.Len() != 0 {
		t.Fatalf("stdout must be empty on JSON error, got %q", out.String())
	}
	golden, gerr := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "output_error.json"))
	if gerr != nil {
		t.Fatalf("read golden: %v", gerr)
	}
	if errBuf.String() != string(golden) {
		t.Fatalf("stderr = %q, want %q", errBuf.String(), string(golden))
	}

	// Text mode error
	out.Reset()
	errBuf.Reset()
	w.JSON = false
	w.WriteError(err)
	if !strings.Contains(errBuf.String(), "error: issue PROJ-999 not found\n") || !strings.Contains(errBuf.String(), "hint: check the key") {
		t.Fatalf("unexpected text error: %q", errBuf.String())
	}
}

func TestEnvelopeAndLargeOutputHint(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := &Writer{Out: &out, Err: &errBuf, JSON: true}
	if err := w.WriteJSON("personal", "https://jira.example.com", map[string]string{"key": "PROJ-1"}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var env map[string]any
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if env["schema_version"] != float64(SchemaVersion) || env["profile"] != "personal" || env["instance"] != "https://jira.example.com" {
		t.Fatalf("unexpected envelope: %v", env)
	}

	// <= 100 KiB does not emit hint
	out.Reset()
	errBuf.Reset()
	w.JSON = false
	small := strings.Repeat("a", LargeOutputThreshold)
	if err := w.WriteText(small); err != nil {
		t.Fatalf("WriteText small: %v", err)
	}
	if errBuf.Len() != 0 {
		t.Fatalf("unexpected stderr hint for <=100KiB: %q", errBuf.String())
	}

	// > 100 KiB emits hint
	out.Reset()
	errBuf.Reset()
	large := strings.Repeat("b", LargeOutputThreshold+1)
	if err := w.WriteText(large); err != nil {
		t.Fatalf("WriteText large: %v", err)
	}
	if !strings.Contains(errBuf.String(), "consider -o FILE") {
		t.Fatalf("expected consider -o FILE hint, got %q", errBuf.String())
	}
}

func TestWriteToFileRejectsDash(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := &Writer{Out: &out, Err: &errBuf}
	err := w.WriteToFile("-", "hello")
	if ExitCodeOf(err) != ExitUsage {
		t.Fatalf("WriteToFile(-) exit = %d, want ExitUsage (2)", ExitCodeOf(err))
	}

	dest := filepath.Join(t.TempDir(), "out.txt")
	if err := w.WriteToFile(dest, "line1\r\nline2\r\n"); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if string(raw) != "line1\nline2\n" {
		t.Fatalf("file content = %q, want normalized LF", string(raw))
	}
	if !strings.Contains(out.String(), "written: "+dest+" (12 bytes)") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestFormattersAndTable(t *testing.T) {
	if got := FormatHeader("personal", "jira.example.com"); got != "[personal · jira.example.com]" {
		t.Fatalf("FormatHeader = %q", got)
	}
	if got := FormatTime("2026-11-28T10:02:15.000+0300"); got != "2026-11-28 10:02+03:00" {
		t.Fatalf("FormatTime Jira = %q", got)
	}
	if got := FormatTime("2026-11-28T10:02:15Z"); got != "2026-11-28 10:02+00:00" {
		t.Fatalf("FormatTime UTC = %q", got)
	}
	if got := FormatUser("Ivan Petrov", "ipetrov"); got != "Ivan Petrov (ipetrov)" {
		t.Fatalf("FormatUser = %q", got)
	}
	if got := FormatUser("", "ipetrov"); got != "ipetrov" {
		t.Fatalf("FormatUser no display = %q", got)
	}
	if got := FormatUser("Unknown User (legacy@example.com)", "legacy@example.com"); got != "Unknown User (legacy@example.com)" {
		t.Fatalf("FormatUser must not duplicate parenthesized username, got %q", got)
	}
	if got := FormatBytes(512); got != "512 B" {
		t.Fatalf("FormatBytes(512) = %q", got)
	}
	if got := FormatBytes(4096); got != "4.0 KB" {
		t.Fatalf("FormatBytes(4096) = %q", got)
	}
	if got := FormatBytes(1258291); got != "1.2 MB" {
		t.Fatalf("FormatBytes(1.2MB) = %q", got)
	}
	if got := Truncate("abcdefghij", 5); got != "abcd…" {
		t.Fatalf("Truncate = %q", got)
	}

	tbl := Table{
		Headers: []string{"ID", "SIZE", "NAME"},
		Rows: [][]string{
			{"10500", "1.2 MB", "screen 1.jpg"},
			{"10501", "4.0 KB", "upload.log"},
		},
	}
	rendered := tbl.Render("  ")
	wantLines := []string{
		"  ID     SIZE    NAME",
		"  10500  1.2 MB  screen 1.jpg",
		"  10501  4.0 KB  upload.log",
	}
	if rendered != strings.Join(wantLines, "\n")+"\n" {
		t.Fatalf("Table.Render =\n%q\nwant:\n%q", rendered, strings.Join(wantLines, "\n")+"\n")
	}

	// Preview golden check
	previewText := RenderPreviewText("personal", "jira.example.com", "add comment to PROJ-123 (Upload fails)", "Body:\n| line 1\n| line 2", []string{`line 1: "**...**" looks like Markdown; Jira wiki bold is *...*`})
	golden, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "output_preview.txt"))
	if err != nil {
		t.Fatalf("read preview golden: %v", err)
	}
	if previewText != string(golden) {
		t.Fatalf("preview =\n%q\nwant:\n%q", previewText, string(golden))
	}
}
