// Package attach provides safe attachment naming and streaming downloads.
// Naming and symlink safety invariants adapted from atlassian-scout
// (scripts/atlassian_attachments/naming.py, MIT License).
package attach

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/zinin/atlctl/internal/output"
)

const (
	maxNameBytes = 255
	fallbackName = "attachment"
)

var (
	controlRe        = regexp.MustCompile(`[\x00-\x1f\x7f]`)
	dashesRe         = regexp.MustCompile(`-{2,}`)
	windowsInvalidRe = regexp.MustCompile(`[<>:"|?*]`)
	windowsReserved  = map[string]struct{}{
		"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
		"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
		"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
	}
)

func truncateBytes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	b := s[:limit]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

func windowsSafe(name string) string {
	cleaned := windowsInvalidRe.ReplaceAllString(name, "-")
	cleaned = strings.TrimRight(cleaned, ". ")
	if cleaned == "" {
		return fallbackName
	}
	head := cleaned
	if idx := strings.IndexByte(cleaned, '.'); idx >= 0 {
		head = cleaned[:idx]
	}
	if _, reserved := windowsReserved[strings.ToUpper(head)]; reserved {
		cleaned = "_" + cleaned
	}
	return cleaned
}

// SanitizeFilename makes an untrusted attachment filename safe for the target OS (§13.1).
func SanitizeFilename(name string, windows bool) string {
	cleaned := controlRe.ReplaceAllString(name, "")
	cleaned = strings.ReplaceAll(cleaned, `\`, "/")
	if idx := strings.LastIndexByte(cleaned, '/'); idx >= 0 {
		cleaned = cleaned[idx+1:]
	}
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return fallbackName
	}
	if windows {
		cleaned = windowsSafe(cleaned)
	}
	if len(cleaned) <= maxNameBytes {
		return cleaned
	}
	if idx := strings.LastIndexByte(cleaned, '.'); idx > 0 {
		stem := cleaned[:idx]
		suffix := cleaned[idx+1:]
		if len(suffix) < 32 {
			room := maxNameBytes - len(suffix) - 1
			return truncateBytes(stem, room) + "." + suffix
		}
	}
	return truncateBytes(cleaned, maxNameBytes)
}

// PartialName returns the temporary ".part" filename fitting within the 255-byte FS limit.
func PartialName(name string) string {
	const suffix = ".part"
	room := maxNameBytes - len(suffix)
	return truncateBytes(name, room) + suffix
}

// SlugifyTitle turns a Confluence page title into a directory slug.
func SlugifyTitle(title string, limit int, windows bool) string {
	if limit <= 0 {
		limit = 60
	}
	cleaned := controlRe.ReplaceAllString(title, "")
	cleaned = strings.ReplaceAll(cleaned, `\`, "")
	cleaned = strings.ReplaceAll(cleaned, "/", "")
	if windows {
		cleaned = windowsInvalidRe.ReplaceAllString(cleaned, "-")
	}
	cleaned = strings.Join(strings.Fields(cleaned), "-")
	cleaned = dashesRe.ReplaceAllString(cleaned, "-")
	cleaned = strings.Trim(cleaned, "-")
	runes := []rune(cleaned)
	if len(runes) > limit {
		cleaned = strings.TrimRight(string(runes[:limit]), "-")
	}
	if windows {
		cleaned = strings.TrimRight(cleaned, ". ")
	}
	if cleaned == "" {
		return fallbackName
	}
	return cleaned
}

func insertCollisionMarker(name, marker string) string {
	if idx := strings.LastIndexByte(name, '.'); idx > 0 {
		stem := name[:idx]
		suffix := name[idx+1:]
		if len(suffix) < 32 {
			tail := fmt.Sprintf(" (%s).%s", marker, suffix)
			room := maxNameBytes - len(tail)
			return truncateBytes(stem, room) + tail
		}
	}
	tail := fmt.Sprintf(" (%s)", marker)
	room := maxNameBytes - len(tail)
	return truncateBytes(name, room) + tail
}

func nameKey(name string, foldNames bool) string {
	if !foldNames {
		return name
	}
	return strings.ToLower(norm.NFC.String(name))
}

func nameFree(name string, taken map[string]struct{}, foldNames bool) bool {
	if _, ok := taken[nameKey(name, foldNames)]; ok {
		return false
	}
	if _, ok := taken[nameKey(PartialName(name), foldNames)]; ok {
		return false
	}
	return true
}

func claimName(name string, taken map[string]struct{}, foldNames bool) {
	taken[nameKey(name, foldNames)] = struct{}{}
	taken[nameKey(PartialName(name), foldNames)] = struct{}{}
}

func sanitizeMarker(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
			if b.Len() == 64 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return "dup"
	}
	return b.String()
}

// UniquePath returns a collision-free destination path inside dir, adding " (<id>)"
// before the extension on conflict and reserving the ".part" neighbor (§13.1).
func UniquePath(dir, filename, id string, taken map[string]struct{}, foldNames, windows bool) string {
	safe := SanitizeFilename(filename, windows)
	if nameFree(safe, taken, foldNames) {
		claimName(safe, taken, foldNames)
		return filepath.Join(dir, safe)
	}
	marker := sanitizeMarker(id)
	candidate := insertCollisionMarker(safe, marker)
	for counter := 2; !nameFree(candidate, taken, foldNames); counter++ {
		candidate = insertCollisionMarker(safe, fmt.Sprintf("%s-%d", marker, counter))
	}
	claimName(candidate, taken, foldNames)
	return filepath.Join(dir, candidate)
}

// GitRootOrCWD returns the enclosing git repository root for cwd, or cwd itself outside git.
func GitRootOrCWD(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = cwd
	}
	cmd := exec.Command("git", "-C", abs, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err == nil {
		if root := strings.TrimSpace(string(out)); root != "" {
			if resolved, rerr := filepath.Abs(root); rerr == nil {
				return resolved
			}
			return root
		}
	}
	return abs
}

// DefaultJiraDir returns <base>/docs/jira-attachments/<KEY>.
func DefaultJiraDir(base, key string) string {
	return filepath.Join(base, "docs", "jira-attachments", key)
}

// DefaultWikiDir returns <base>/docs/wiki-attachments/<pageId>-<slug>, reusing an existing
// non-symlink <pageId>-* directory if the page was renamed.
func DefaultWikiDir(base, pageID, title string) string {
	parent := filepath.Join(base, "docs", "wiki-attachments")
	prefix := sanitizeMarker(pageID) + "-"
	if entries, err := os.ReadDir(parent); err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			cand := filepath.Join(parent, name)
			if fi, err := os.Lstat(cand); err == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
				return cand
			}
		}
	}
	room := maxNameBytes - len(prefix)
	if room < 0 {
		room = 0
	}
	slug := SlugifyTitle(title, 60, runtime.GOOS == "windows")
	slug = strings.TrimRight(truncateBytes(slug, room), "-")
	return filepath.Join(parent, prefix+slug)
}

// ValidateTargetDir rejects symlinks at target or any intermediate component inside base
// that would escape base (§13.1).
func ValidateTargetDir(base, target string) error {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return output.WrapError(output.ExitError, "invalid_dir", fmt.Sprintf("resolve base dir: %v", err), "", err)
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return output.WrapError(output.ExitError, "invalid_dir", fmt.Sprintf("resolve target dir: %v", err), "", err)
	}
	if fi, err := os.Lstat(targetAbs); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return output.NewError(output.ExitError, "symlink_rejected",
				fmt.Sprintf("target directory is a symlink: %s", target), "")
		}
		if !fi.IsDir() {
			return output.NewError(output.ExitError, "invalid_dir",
				fmt.Sprintf("target path exists and is not a directory: %s", target), "")
		}
	}

	// Check intermediate components between baseAbs and targetAbs for symlinks.
	rel, relErr := filepath.Rel(baseAbs, targetAbs)
	if relErr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		cur := baseAbs
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			if part == "" || part == "." {
				continue
			}
			cur = filepath.Join(cur, part)
			if fi, err := os.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				return output.NewError(output.ExitError, "symlink_rejected",
					fmt.Sprintf("directory component is a symlink: %s", cur), "")
			}
		}
	}

	// Resolve both base and target through their deepest existing ancestors so
	// symlinks on macOS (/var -> /private/var) and non-existent --dir targets
	// are compared consistently while catching any symlink escape.
	baseReal := resolvePathWithSymlinks(baseAbs)
	targetReal := resolvePathWithSymlinks(targetAbs)
	relReal, err := filepath.Rel(baseReal, targetReal)
	if err != nil || relReal == ".." || strings.HasPrefix(relReal, ".."+string(filepath.Separator)) {
		return output.NewError(output.ExitError, "symlink_rejected",
			fmt.Sprintf("target directory %s escapes base directory %s", target, baseReal), "")
	}
	return nil
}

func resolvePathWithSymlinks(absPath string) string {
	cur := filepath.Clean(absPath)
	var tail []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		resolved = cur
	}
	for i := len(tail) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, tail[i])
	}
	return filepath.Clean(resolved)
}
