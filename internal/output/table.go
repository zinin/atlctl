package output

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// FormatHeader renders the standard first line "[<profile> · <displayHost>]" (§9.1).
func FormatHeader(profile, displayHost string) string {
	if profile == "" {
		return fmt.Sprintf("[%s]", displayHost)
	}
	return fmt.Sprintf("[%s · %s]", profile, displayHost)
}

var timeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.000-0700",
	"2006-01-02T15:04:05-0700",
	"2006-01-02T15:04:05.999999999-0700",
	"2006-01-02 15:04:05-0700",
	"2006-01-02",
}

// FormatTime formats a server timestamp as "YYYY-MM-DD HH:MM±HH:MM" (§9.1).
func FormatTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "—"
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, raw); err == nil {
			if layout == "2006-01-02" {
				return raw
			}
			_, offset := t.Zone()
			sign := "+"
			if offset < 0 {
				sign = "-"
				offset = -offset
			}
			h := offset / 3600
			m := (offset % 3600) / 60
			return fmt.Sprintf("%s%s%02d:%02d", t.Format("2006-01-02 15:04"), sign, h, m)
		}
	}
	return raw
}

// FormatUser renders "Display Name (username)" (§9.1).
func FormatUser(displayName, username string) string {
	displayName = strings.TrimSpace(displayName)
	username = strings.TrimSpace(username)
	switch {
	case displayName != "" && username != "":
		if strings.Contains(displayName, "("+username+")") {
			return displayName
		}
		return fmt.Sprintf("%s (%s)", displayName, username)
	case displayName != "":
		return displayName
	case username != "":
		return username
	default:
		return "—"
	}
}

// FormatBytes formats a byte size cleanly for human-readable tables.
func FormatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const (
		kb = 1024.0
		mb = kb * 1024
		gb = mb * 1024
	)
	switch {
	case float64(n) >= gb:
		return fmt.Sprintf("%.1f GB", float64(n)/gb)
	case float64(n) >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/mb)
	case float64(n) >= kb:
		return fmt.Sprintf("%.1f KB", float64(n)/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// Truncate shortens s to at most maxRunes runes, appending "…" when truncated.
func Truncate(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	runes := []rune(s)
	return string(runes[:maxRunes-1]) + "…"
}

// OneLine normalizes s to a single line by collapsing whitespace runs, trimming
// surrounding whitespace, replacing C0/C1/DEL control characters with U+FFFD, and
// truncating to maxRunes (if > 0). The boolean result is true only when runes
// were cut by truncation. Safe for untrusted values printed outside Table.
func OneLine(s string, maxRunes int) (string, bool) {
	var b strings.Builder
	pendingSpace := false
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' || (r > 0x9f && unicode.IsSpace(r)):
			if b.Len() > 0 {
				pendingSpace = true
			}
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			if pendingSpace {
				b.WriteByte(' ')
				pendingSpace = false
			}
			b.WriteRune('\uFFFD')
		default:
			if pendingSpace {
				b.WriteByte(' ')
				pendingSpace = false
			}
			b.WriteRune(r)
		}
	}
	result := b.String()
	if maxRunes > 0 && utf8.RuneCountInString(result) > maxRunes {
		return Truncate(result, maxRunes), true
	}
	return result, false
}

// Table renders plain-text aligned columns without borders or ANSI colors.
type Table struct {
	Headers []string
	Rows    [][]string
}

func sanitizeCell(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			return '\uFFFD'
		default:
			return r
		}
	}, s)
}

// Render returns the aligned table with indent prepended to every line.
func (t Table) Render(indent string) string {
	cols := len(t.Headers)
	for _, r := range t.Rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return ""
	}
	widths := make([]int, cols)
	headers := make([]string, len(t.Headers))
	for i, h := range t.Headers {
		headers[i] = sanitizeCell(h)
		if w := utf8.RuneCountInString(headers[i]); w > widths[i] {
			widths[i] = w
		}
	}
	rows := make([][]string, len(t.Rows))
	for rIdx, r := range t.Rows {
		sr := make([]string, len(r))
		for i, cell := range r {
			sr[i] = sanitizeCell(cell)
			if w := utf8.RuneCountInString(sr[i]); w > widths[i] {
				widths[i] = w
			}
		}
		rows[rIdx] = sr
	}

	var b strings.Builder
	writeRow := func(cells []string) {
		b.WriteString(indent)
		for i := 0; i < cols; i++ {
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			b.WriteString(cell)
			if i < cols-1 {
				pad := widths[i] - utf8.RuneCountInString(cell) + 2
				for j := 0; j < pad; j++ {
					b.WriteByte(' ')
				}
			}
		}
		b.WriteByte('\n')
	}

	if len(headers) > 0 {
		writeRow(headers)
	}
	for _, r := range rows {
		writeRow(r)
	}
	return b.String()
}
