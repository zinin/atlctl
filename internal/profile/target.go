package profile

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zinin/atlctl/internal/output"
)

// Product identifies which Atlassian product a command targets.
type Product string

const (
	ProductJira       Product = "jira"
	ProductConfluence Product = "confluence"
)

var (
	jiraKeyRe       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]+-[0-9]+$`)
	jiraBrowseRe    = regexp.MustCompile(`/browse/([A-Za-z][A-Za-z0-9_]+-[0-9]+)(?:/|$)`)
	jiraProjectsRe  = regexp.MustCompile(`/projects/[^/]+/issues/([A-Za-z][A-Za-z0-9_]+-[0-9]+)(?:/|$)`)
	jiraRestIssueRe = regexp.MustCompile(`/rest/api/2/issue/([A-Za-z][A-Za-z0-9_]+-[0-9]+)(?:/|$)`)

	asciiDigitsRe  = regexp.MustCompile(`^[0-9]+$`)
	spaceKeyRe     = regexp.MustCompile(`^~?[A-Za-z0-9_.-]+$`)
	confSpacesIDRe = regexp.MustCompile(`/spaces/[^/]+/pages/([0-9]+)(?:/|$)`)
	confTinyRe     = regexp.MustCompile(`/x/([A-Za-z0-9_-]+)(?:/|$)`)
	confDownloadRe = regexp.MustCompile(`/download/attachments/([0-9]+)/([^/?#]+)`)
)

// JiraTarget holds the parsed Jira issue key, project prefix, and optional source URL.
type JiraTarget struct {
	Key        string
	ProjectKey string
	RawURL     string
}

// ParseJiraTarget parses a Jira issue key or supported DC URL (§7.4).
func ParseJiraTarget(raw string) (JiraTarget, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return JiraTarget{}, jiraTargetErr(raw)
	}
	if jiraKeyRe.MatchString(v) {
		key := strings.ToUpper(v)
		return JiraTarget{Key: key, ProjectKey: projectOfKey(key)}, nil
	}
	if strings.Contains(v, "://") {
		u, err := url.Parse(v)
		if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") || u.Host == "" {
			return JiraTarget{}, jiraTargetErr(raw)
		}
		for _, re := range []*regexp.Regexp{jiraBrowseRe, jiraProjectsRe, jiraRestIssueRe} {
			if m := re.FindStringSubmatch(u.Path); len(m) == 2 {
				key := strings.ToUpper(m[1])
				return JiraTarget{Key: key, ProjectKey: projectOfKey(key), RawURL: v}, nil
			}
		}
		return JiraTarget{}, jiraTargetErr(raw)
	}
	return JiraTarget{}, jiraTargetErr(raw)
}

func projectOfKey(key string) string {
	if idx := strings.LastIndexByte(key, '-'); idx > 0 {
		return key[:idx]
	}
	return ""
}

func jiraTargetErr(raw string) error {
	return output.NewError(
		output.ExitUsage,
		"invalid_jira_target",
		fmt.Sprintf("invalid Jira target %q", raw),
		"supported forms: PROJ-123, <base>/browse/PROJ-123, <base>/projects/P/issues/PROJ-123, <base>/rest/api/2/issue/PROJ-123",
	)
}

// ConfluenceTarget holds a parsed Confluence page ID, SPACE:Title, short link, or attachment URL (§7.4).
type ConfluenceTarget struct {
	PageID         string
	SpaceKey       string
	Title          string
	ShortCode      string
	AttachmentName string
	RawURL         string
}

// ParseConfluenceTarget parses a Confluence page ID, SPACE:Title, or supported DC URL (§7.4).
func ParseConfluenceTarget(raw string) (ConfluenceTarget, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ConfluenceTarget{}, confTargetErr(raw)
	}
	if asciiDigitsRe.MatchString(v) {
		return ConfluenceTarget{PageID: v}, nil
	}
	if strings.Contains(v, "://") {
		return parseConfluenceURL(v)
	}
	if space, title, found := strings.Cut(v, ":"); found {
		space = strings.TrimSpace(space)
		title = strings.TrimSpace(title)
		if title != "" && !strings.HasPrefix(title, "/") && spaceKeyRe.MatchString(space) {
			return ConfluenceTarget{SpaceKey: space, Title: title}, nil
		}
	}
	return ConfluenceTarget{}, confTargetErr(raw)
}

func parseConfluenceURL(raw string) (ConfluenceTarget, error) {
	u, err := url.Parse(raw)
	if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") || u.Host == "" {
		return ConfluenceTarget{}, confTargetErr(raw)
	}
	q := u.Query()
	if strings.HasSuffix(strings.ToLower(u.Path), "/pages/viewpage.action") {
		if id := strings.TrimSpace(q.Get("pageId")); asciiDigitsRe.MatchString(id) {
			return ConfluenceTarget{PageID: id, RawURL: raw}, nil
		}
		space := strings.TrimSpace(q.Get("spaceKey"))
		title := strings.TrimSpace(q.Get("title"))
		if space != "" && title != "" {
			return ConfluenceTarget{SpaceKey: space, Title: title, RawURL: raw}, nil
		}
	}
	if m := confSpacesIDRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return ConfluenceTarget{PageID: m[1], RawURL: raw}, nil
	}
	if m := confDownloadRe.FindStringSubmatch(u.EscapedPath()); len(m) == 3 {
		name, err := url.PathUnescape(m[2])
		if err != nil {
			name = m[2]
		}
		return ConfluenceTarget{PageID: m[1], AttachmentName: name, RawURL: raw}, nil
	}
	if m := confTinyRe.FindStringSubmatch(u.Path); len(m) == 2 {
		return ConfluenceTarget{ShortCode: m[1], RawURL: raw}, nil
	}
	// /display/<SPACE>/<Title+With+Pluses> (with optional leading context path).
	rawPath := u.EscapedPath()
	segs := splitNonEmpty(rawPath, "/")
	for i := 0; i < len(segs); i++ {
		if segs[i] == "display" && i+2 < len(segs) {
			space, err := url.PathUnescape(segs[i+1])
			if err != nil {
				space = segs[i+1]
			}
			title, err := url.QueryUnescape(segs[i+2])
			if err != nil {
				title = strings.ReplaceAll(segs[i+2], "+", " ")
			}
			if space != "" && title != "" {
				return ConfluenceTarget{SpaceKey: space, Title: title, RawURL: raw}, nil
			}
		}
	}
	return ConfluenceTarget{}, confTargetErr(raw)
}

func splitNonEmpty(s, sep string) []string {
	parts := strings.Split(s, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func confTargetErr(raw string) error {
	return output.NewError(
		output.ExitUsage,
		"invalid_confluence_target",
		fmt.Sprintf("invalid Confluence target %q", raw),
		"supported forms: PAGE_ID, SPACE:Title, <base>/pages/viewpage.action?pageId=N, <base>/display/SPACE/Title, <base>/spaces/SPACE/pages/N/..., <base>/x/<tiny>, <base>/download/attachments/N/<file>",
	)
}

// ConfluenceSpaceTarget holds a parsed Confluence space key and optional source URL.
type ConfluenceSpaceTarget struct {
	SpaceKey string
	RawURL   string
}

// ParseConfluenceSpaceTarget parses a Confluence space key (global or personal) or supported DC space URL.
func ParseConfluenceSpaceTarget(raw string) (ConfluenceSpaceTarget, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
	}
	if strings.Contains(v, "://") {
		return parseConfluenceSpaceURL(v)
	}
	if !isValidExistingSpaceKey(v) {
		return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
	}
	return ConfluenceSpaceTarget{SpaceKey: v}, nil
}

func parseConfluenceSpaceURL(raw string) (ConfluenceSpaceTarget, error) {
	u, err := url.Parse(raw)
	if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") || u.Host == "" {
		return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
	}
	lowerEscapedPath := strings.ToLower(u.EscapedPath())
	if strings.HasSuffix(strings.TrimRight(lowerEscapedPath, "/"), "/spaces/viewspace.action") {
		if !strings.HasSuffix(lowerEscapedPath, "/spaces/viewspace.action") {
			return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
		}
		key := u.Query().Get("key")
		if !isValidExistingSpaceKey(key) {
			return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
		}
		return ConfluenceSpaceTarget{SpaceKey: key, RawURL: raw}, nil
	}
	segs := splitNonEmpty(u.EscapedPath(), "/")
	var rawKey string
	fromSpaces := false
	for i := 0; i < len(segs); i++ {
		switch segs[i] {
		case "display":
			if i+1 == len(segs)-1 {
				rawKey = segs[i+1]
			} else {
				return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
			}
		case "spaces":
			if i+1 == len(segs)-1 || (i+2 == len(segs)-1 && segs[i+2] == "overview") {
				rawKey = segs[i+1]
				fromSpaces = true
			} else {
				return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
			}
		case "rest":
			if i+2 < len(segs) && segs[i+1] == "api" && segs[i+2] == "space" {
				if i+3 == len(segs)-1 {
					rawKey = segs[i+3]
				} else {
					return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
				}
			}
		}
		if rawKey != "" {
			break
		}
	}
	if rawKey == "" {
		return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
	}
	key, err := url.PathUnescape(rawKey)
	if err != nil || !isValidExistingSpaceKey(key) {
		return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
	}
	if fromSpaces && !strings.HasPrefix(key, "~") && strings.HasSuffix(strings.ToLower(key), ".action") {
		return ConfluenceSpaceTarget{}, confSpaceTargetErr(raw)
	}
	return ConfluenceSpaceTarget{SpaceKey: key, RawURL: raw}, nil
}

func isValidExistingSpaceKey(key string) bool {
	if !utf8.ValidString(key) {
		return false
	}
	if len(key) < 1 || len(key) > 255 || key == "." || key == ".." || key == "~" {
		return false
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`/\?#:[]`, r) {
			return false
		}
	}
	return true
}

func confSpaceTargetErr(raw string) error {
	return output.NewError(
		output.ExitUsage,
		"invalid_confluence_space_target",
		fmt.Sprintf("invalid Confluence space target %q", raw),
		"supported forms: SPACE_KEY, ~username, <base>/display/SPACE, <base>/spaces/SPACE[/overview], <base>/spaces/viewspace.action?key=SPACE, <base>/rest/api/space/SPACE",
	)
}
