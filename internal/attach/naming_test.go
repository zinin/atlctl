package attach

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFilenameAndWindowsRules(t *testing.T) {
	if got := SanitizeFilename("a\x00/../../etc/passwd", false); got != "passwd" {
		t.Fatalf("traversal sanitize = %q, want passwd", got)
	}
	if got := SanitizeFilename(`..\..\secret.txt`, false); got != "secret.txt" {
		t.Fatalf("backslash traversal = %q", got)
	}
	if got := SanitizeFilename("..", false); got != "attachment" {
		t.Fatalf("dotdot = %q", got)
	}
	if got := SanitizeFilename("CON.log", true); got != "_CON.log" {
		t.Fatalf("Windows CON.log = %q", got)
	}
	if got := SanitizeFilename("report. ", true); got != "report" {
		t.Fatalf("Windows trailing dot/space = %q", got)
	}
	if got := SanitizeFilename("a:b?.png", true); got != "a-b-.png" {
		t.Fatalf("Windows invalid chars = %q", got)
	}
	// Long Cyrillic name > 255 bytes must preserve valid UTF-8 and extension.
	longName := strings.Repeat("ж", 150) + ".pdf"
	got := SanitizeFilename(longName, false)
	if len(got) > 255 || !utf8.ValidString(got) || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("long Cyrillic sanitize failed: len=%d valid=%v suffix=%v", len(got), utf8.ValidString(got), strings.HasSuffix(got, ".pdf"))
	}
	part := PartialName(got)
	if len(part) > 255 || !utf8.ValidString(part) || !strings.HasSuffix(part, ".part") {
		t.Fatalf("PartialName failed: len=%d valid=%v", len(part), utf8.ValidString(part))
	}
}

func TestUniquePathCollisionsAndNFCFolding(t *testing.T) {
	dir := t.TempDir()
	taken := map[string]struct{}{}

	p1 := UniquePath(dir, "file.log", "101", taken, true, false)
	p2 := UniquePath(dir, "file.log", "102", taken, true, false)
	if filepath.Base(p1) != "file.log" {
		t.Fatalf("p1 = %q", p1)
	}
	if filepath.Base(p2) != "file (102).log" {
		t.Fatalf("p2 = %q, want 'file (102).log'", filepath.Base(p2))
	}

	// NFC vs NFD and case folding.
	p3 := UniquePath(dir, "e\u0301.txt", "103", taken, true, false)
	p4 := UniquePath(dir, "\u00e9.txt", "104", taken, true, false)
	if filepath.Base(p4) == filepath.Base(p3) || !strings.Contains(filepath.Base(p4), "(104)") {
		t.Fatalf("expected NFC/NFD collision suffix, got p3=%q p4=%q", filepath.Base(p3), filepath.Base(p4))
	}
	p5 := UniquePath(dir, "Report.log", "105", taken, true, false)
	p6 := UniquePath(dir, "report.log", "106", taken, true, false)
	if filepath.Base(p5) != "Report.log" || filepath.Base(p6) != "report (106).log" {
		t.Fatalf("case fold collision failed: p5=%q p6=%q", filepath.Base(p5), filepath.Base(p6))
	}

	// Neighbor .part reservation.
	p7 := UniquePath(dir, "file.log.part", "107", taken, true, false)
	if filepath.Base(p7) == "file.log.part" {
		t.Fatalf("must not collide with reserved .part neighbor, got %q", filepath.Base(p7))
	}
}

func TestValidateTargetDirRejectsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires Unix")
	}
	base := t.TempDir()
	outside := t.TempDir()

	// Target itself is a symlink.
	linkTarget := filepath.Join(base, "link-dir")
	if err := os.Symlink(outside, linkTarget); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := ValidateTargetDir(base, linkTarget); err == nil {
		t.Fatalf("expected error for symlink target dir")
	}

	// Intermediate directory is a symlink escaping base.
	docsLink := filepath.Join(base, "docs")
	if err := os.Symlink(outside, docsLink); err != nil {
		t.Fatalf("symlink docs: %v", err)
	}
	if err := ValidateTargetDir(base, filepath.Join(docsLink, "jira-attachments", "PROJ-1")); err == nil {
		t.Fatalf("expected error for intermediate symlink escaping base")
	}

	// Clean normal directory passes.
	okDir := filepath.Join(base, "safe", "nested")
	if err := ValidateTargetDir(base, okDir); err != nil {
		t.Fatalf("expected valid target dir, got %v", err)
	}

	// Non-existent explicit --dir where base == target must pass.
	explicitNew := filepath.Join(base, "explicit-new-dir")
	if err := ValidateTargetDir(explicitNew, explicitNew); err != nil {
		t.Fatalf("expected non-existent base==target dir to pass, got %v", err)
	}
}

func TestDefaultWikiDirReusesRenamedPageDir(t *testing.T) {
	base := t.TempDir()
	oldDir := filepath.Join(base, "docs", "wiki-attachments", "123-Old-Title")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	got := DefaultWikiDir(base, "123", "New Title")
	if got != oldDir {
		t.Fatalf("DefaultWikiDir = %q, want reused %q", got, oldDir)
	}
	fresh := DefaultWikiDir(base, "456", "Camera Setup: Home")
	if !strings.HasPrefix(filepath.Base(fresh), "456-") {
		t.Fatalf("fresh wiki dir = %q", fresh)
	}
}

func TestUniquePathSanitizesMaliciousID(t *testing.T) {
	dir := t.TempDir()
	taken := map[string]struct{}{}
	_ = UniquePath(dir, "report.txt", "1", taken, true, false)

	for _, badID := range []string{"../../../../evil", "/../../etc/x", `a\b`, "../..", strings.Repeat("a", 100)} {
		got := UniquePath(dir, "report.txt", badID, taken, true, false)
		if filepath.Dir(got) != dir {
			t.Fatalf("UniquePath with id %q escaped dir: got %q, want dir %q", badID, got, dir)
		}
		if strings.Contains(filepath.Base(got), "..") || strings.ContainsAny(filepath.Base(got), `/\`) {
			t.Fatalf("UniquePath base contains traversal chars for id %q: %q", badID, filepath.Base(got))
		}
	}
}

func TestDefaultWikiDirSanitizesMaliciousPageID(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "docs", "wiki-attachments")
	for _, badID := range []string{"../../../../evil", "/../../etc/x", `a\b`, "../.."} {
		got := DefaultWikiDir(base, badID, "Some Title")
		if filepath.Dir(got) != parent {
			t.Fatalf("DefaultWikiDir with pageID %q escaped parent: got %q, want parent %q", badID, got, parent)
		}
	}
}
