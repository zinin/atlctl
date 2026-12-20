package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

func TestWriteErrorJSONWithAndWithoutDetails(t *testing.T) {
	// Plain NewError omits "details" completely, preserving golden output.
	plainErr := NewError(ExitNotFound, "not_found", "issue PROJ-999 not found", "check the key; do not retry another profile")
	var out, errBuf bytes.Buffer
	w := &Writer{Out: &out, Err: &errBuf, JSON: true}
	w.WriteError(plainErr)

	golden, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "output_error.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if errBuf.String() != string(golden) {
		t.Fatalf("plain JSON error = %q, want golden %q", errBuf.String(), string(golden))
	}
	if strings.Contains(errBuf.String(), `"details"`) {
		t.Fatalf("plain JSON error must omit details key, got %q", errBuf.String())
	}

	// NewError(...).WithDetails(...) includes "details":{"k":"v"} in JSON error output.
	out.Reset()
	errBuf.Reset()
	detailErr := NewError(ExitConflict, "not_markdown_editable", "cannot edit via Markdown", "use storage").
		WithDetails(map[string]any{"k": "v"})
	w.WriteError(detailErr)

	if out.Len() != 0 {
		t.Fatalf("stdout must be empty on JSON error, got %q", out.String())
	}
	if !strings.Contains(errBuf.String(), `"details":{"k":"v"}`) {
		t.Fatalf("expected details in JSON error, got %q", errBuf.String())
	}
	var env map[string]any
	if err := json.Unmarshal(errBuf.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal JSON error: %v\n%s", err, errBuf.String())
	}
	errObj := env["error"].(map[string]any)
	details, ok := errObj["details"].(map[string]any)
	if !ok || details["k"] != "v" {
		t.Fatalf("error.details = %#v, want map[k:v]", errObj["details"])
	}

	// Text mode prints error and hint cleanly even when Details is set.
	out.Reset()
	errBuf.Reset()
	w.JSON = false
	w.WriteError(detailErr)
	if errBuf.String() != "error: cannot edit via Markdown\nhint: use storage\n" {
		t.Fatalf("text mode with details = %q", errBuf.String())
	}

	// Nil receiver safety on WithDetails.
	var nilErr *CLIError
	if got := nilErr.WithDetails(map[string]any{"k": "v"}); got != nil {
		t.Fatalf("nil.WithDetails() = %v, want nil", got)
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

	// > 100 KiB emits hint for WriteText
	out.Reset()
	errBuf.Reset()
	large := strings.Repeat("b", LargeOutputThreshold+1)
	if err := w.WriteText(large); err != nil {
		t.Fatalf("WriteText large: %v", err)
	}
	if !strings.Contains(errBuf.String(), "consider -o FILE") {
		t.Fatalf("expected consider -o FILE hint, got %q", errBuf.String())
	}

	// > 100 KiB emits hint for WriteJSON too.
	out.Reset()
	errBuf.Reset()
	w.JSON = true
	if err := w.WriteJSON("personal", "https://jira.example.com", map[string]string{"big": large}); err != nil {
		t.Fatalf("WriteJSON large: %v", err)
	}
	if !strings.Contains(errBuf.String(), "consider -o FILE") {
		t.Fatalf("expected consider -o FILE hint for WriteJSON, got %q", errBuf.String())
	}

	// MarshalEnvelopeIndented must not HTML-escape <, >, &.
	b, err := MarshalEnvelopeIndented("personal", "https://jira.example.com", map[string]string{"expr": "a < b && c > d"})
	if err != nil {
		t.Fatalf("MarshalEnvelopeIndented: %v", err)
	}
	if strings.Contains(string(b), `\u003c`) || !strings.Contains(string(b), `"a < b && c > d"`) {
		t.Fatalf("MarshalEnvelopeIndented unexpectedly escaped HTML:\n%s", string(b))
	}
}

func TestWriteToFileRejectsDash(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := &Writer{Out: &out, Err: &errBuf}
	err := w.WriteToFile("-", "hello", "work", "https://jira.example.com")
	if ExitCodeOf(err) != ExitUsage {
		t.Fatalf("WriteToFile(-) exit = %d, want ExitUsage (2)", ExitCodeOf(err))
	}

	dest := filepath.Join(t.TempDir(), "out.txt")
	if err := w.WriteToFile(dest, "line1\r\nline2\r\n", "work", "https://jira.example.com"); err != nil {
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

	// JSON mode preserves profile and instance in the written envelope.
	out.Reset()
	w.JSON = true
	destJSON := filepath.Join(t.TempDir(), "out2.txt")
	if err := w.WriteToFile(destJSON, "abc", "work", "https://jira.example.com"); err != nil {
		t.Fatalf("WriteToFile JSON: %v", err)
	}
	var env map[string]any
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if env["profile"] != "work" || env["instance"] != "https://jira.example.com" {
		t.Fatalf("expected profile/instance in written envelope, got %+v", env)
	}

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(dest)
		if err != nil {
			t.Fatalf("stat %s: %v", dest, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("WriteToFile mode = %04o, want 0600", fi.Mode().Perm())
		}
		// Replacing an existing 0644 file leaves it 0600.
		existing := filepath.Join(t.TempDir(), "existing.txt")
		if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
			t.Fatalf("seed 0644 file: %v", err)
		}
		_ = os.Chmod(existing, 0o644)
		w.JSON = false
		if err := w.WriteToFile(existing, "new", "work", "https://jira.example.com"); err != nil {
			t.Fatalf("WriteToFile replace: %v", err)
		}
		fi2, err := os.Stat(existing)
		if err != nil {
			t.Fatalf("stat replaced: %v", err)
		}
		if fi2.Mode().Perm() != 0o600 {
			t.Fatalf("replaced file mode = %04o, want 0600", fi2.Mode().Perm())
		}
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

func TestTableRenderSanitizesControlCharacters(t *testing.T) {
	tbl := Table{
		Headers: []string{"ID", "SUMMARY"},
		Rows: [][]string{
			{"1", "line1\nforged\tcol\r\x1b[31mred\x7f\u009b"},
		},
	}
	rendered := tbl.Render("")
	lines := strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("newline forged extra table rows:\n%q", rendered)
	}
	if strings.ContainsAny(lines[1], "\t\r\x1b\x7f\u009b") {
		t.Fatalf("control characters leaked into table row: %q", lines[1])
	}
	wantRow := "1   line1 forged col \uFFFD[31mred\uFFFD\uFFFD"
	if lines[1] != wantRow {
		t.Fatalf("sanitized row = %q, want %q", lines[1], wantRow)
	}
}

func TestOneLine(t *testing.T) {
	cases := []struct {
		name, in string
		max      int
		want     string
		cut      bool
	}{
		{"collapses whitespace", "  line1\n\n\tline2\r\nline3  ", 80, "line1 line2 line3", false},
		{"short multiline is not a cut", "a\nb", 120, "a b", false},
		{"truncates with ellipsis", strings.Repeat("x", 130), 120, strings.Repeat("x", 119) + "…", true},
		{"exact length is not a cut", strings.Repeat("я", 80), 80, strings.Repeat("я", 80), false},
		{"C0 escape replaced", "a\x1b[31mb\x00c\x7fd", 80, "a\uFFFD[31mb\uFFFDc\uFFFDd", false},
		{"C1 CSI replaced", "a\u009bb", 80, "a\uFFFDb", false},
		{"C1 NEL replaced", "a\u0085b", 80, "a\uFFFDb", false},
		{"whitespace before control char", "a \x1b", 80, "a \uFFFD", false},
		{"long input collapses within maxRunes", "a" + strings.Repeat(" ", 20) + "b", 10, "a b", false},
		{"nbsp is whitespace", "a\u00a0\u00a0b", 80, "a b", false},
		{"blank", " \n\t ", 80, "", false},
		{"no limit", strings.Repeat("x", 200), 0, strings.Repeat("x", 200), false},
	}
	for _, tc := range cases {
		got, cut := OneLine(tc.in, tc.max)
		if got != tc.want || cut != tc.cut {
			t.Fatalf("%s: OneLine(%q, %d) = (%q, %v), want (%q, %v)", tc.name, tc.in, tc.max, got, cut, tc.want, tc.cut)
		}
	}
}
