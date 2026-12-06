package confluence

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

const (
	maxUserLookupCalls = 50
	defaultChildPage   = 50
	maxAllChildren     = 2000
	defaultSpacePage   = 50
	maxAllSpaces       = 2000
	pageExpandCurrent  = "body.storage,version,space,ancestors,history,metadata.labels,children.page,children.attachment"
	pageExpandHistoric = "body.storage,version,space,history"
	spaceListExpand    = "homepage,status"
	spaceGetExpand     = "description.plain,homepage,metadata.labels,status"
)

// Client talks to Confluence Data Center REST API via httpx.Client.
type Client struct {
	http *httpx.Client

	childrenPageSize int
	spacesPageSize   int

	userMu    sync.Mutex
	userCache map[string]*User
	userCalls int
}

// New constructs a Confluence DC client backed by httpClient.
func New(httpClient *httpx.Client) *Client {
	return &Client{
		http:             httpClient,
		childrenPageSize: defaultChildPage,
		spacesPageSize:   defaultSpacePage,
		userCache:        map[string]*User{},
	}
}

// BaseURL returns the normalized Confluence base URL.
func (c *Client) BaseURL() string {
	return c.http.BaseURL()
}

// ServerInfo fetches /rest/applinks/1.0/manifest without authentication (§11.2, Appendix A).
func (c *Client) ServerInfo(ctx context.Context) (*ServerInfo, error) {
	data, _, err := c.http.GetBytesNoAuth(ctx, "/rest/applinks/1.0/manifest")
	if err != nil {
		return nil, err
	}
	var manifest struct {
		Name    string `xml:"name"`
		TypeID  string `xml:"typeId"`
		Version string `xml:"version"`
		URL     string `xml:"url"`
	}
	if err := xml.Unmarshal(data, &manifest); err != nil {
		return nil, output.WrapError(output.ExitError, "manifest_parse_error",
			fmt.Sprintf("parse Confluence manifest: %v", err), "", err)
	}
	return &ServerInfo{
		Name:    strings.TrimSpace(manifest.Name),
		TypeID:  strings.TrimSpace(manifest.TypeID),
		Version: strings.TrimSpace(manifest.Version),
		URL:     strings.TrimSpace(manifest.URL),
	}, nil
}

// CurrentUser fetches /rest/api/user/current and returns the user plus any server _links.base.
func (c *Client) CurrentUser(ctx context.Context) (*User, string, error) {
	var raw struct {
		Username    string `json:"username"`
		UserKey     string `json:"userKey"`
		DisplayName string `json:"displayName"`
		Type        string `json:"type"`
		Links       struct {
			Base string `json:"base"`
		} `json:"_links"`
	}
	if _, err := c.http.GetJSON(ctx, "/rest/api/user/current", &raw); err != nil {
		return nil, "", err
	}
	if raw.Type == "anonymous" || (raw.Username == "" && raw.UserKey == "") {
		return nil, raw.Links.Base, output.NewError(output.ExitPermission, "unauthorized",
			"Confluence returned anonymous user (token not accepted)", "")
	}
	return &User{
		Username:    raw.Username,
		UserKey:     raw.UserKey,
		DisplayName: raw.DisplayName,
		Active:      true,
	}, raw.Links.Base, nil
}

// GetUserByKey resolves a Confluence userKey via /rest/api/user?key=..., cached per run
// and capped at 50 network requests (§12.2).
func (c *Client) GetUserByKey(ctx context.Context, userKey string) (*User, error) {
	userKey = strings.TrimSpace(userKey)
	if userKey == "" {
		return nil, fmt.Errorf("empty userKey")
	}
	return c.lookupUser(ctx, "key:"+userKey, "/rest/api/user?key="+url.QueryEscape(userKey), userKey)
}

// GetUserByUsername resolves a Confluence username via /rest/api/user?username=..., cached per run
// and sharing the 50 network request cap with GetUserByKey (§12.2).
func (c *Client) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, fmt.Errorf("empty username")
	}
	return c.lookupUser(ctx, "user:"+username, "/rest/api/user?username="+url.QueryEscape(username), username)
}

func (c *Client) lookupUser(ctx context.Context, cacheKey, path, label string) (*User, error) {
	c.userMu.Lock()
	if cached, ok := c.userCache[cacheKey]; ok {
		c.userMu.Unlock()
		if cached == nil {
			return nil, fmt.Errorf("user %s not found (cached)", label)
		}
		return cached, nil
	}
	if c.userCalls >= maxUserLookupCalls {
		c.userMu.Unlock()
		return nil, fmt.Errorf("user lookup cap (%d) reached", maxUserLookupCalls)
	}
	c.userCalls++
	c.userMu.Unlock()

	var raw rawUser
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		c.userMu.Lock()
		c.userCache[cacheKey] = nil
		c.userMu.Unlock()
		return nil, err
	}
	u := raw.toUser()
	c.userMu.Lock()
	c.userCache[cacheKey] = u
	c.userMu.Unlock()
	if u == nil {
		return nil, fmt.Errorf("empty user response for %s", label)
	}
	return u, nil
}

// GetPageByID fetches a Confluence page by numeric ID (or historical version if version > 0) (§11.5).
func (c *Client) GetPageByID(ctx context.Context, pageID string, version int) (*Page, string, error) {
	q := url.Values{}
	if version > 0 {
		q.Set("status", "historical")
		q.Set("version", strconv.Itoa(version))
		q.Set("expand", pageExpandHistoric)
	} else {
		q.Set("expand", pageExpandCurrent)
	}
	path := fmt.Sprintf("/rest/api/content/%s?%s", url.PathEscape(pageID), q.Encode())
	var raw rawContent
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, "", err
	}
	return c.parsePage(&raw), raw.Links.Base, nil
}

// GetPageByTitle fetches a page by exact spaceKey and title (§11.5).
func (c *Client) GetPageByTitle(ctx context.Context, spaceKey, title string) (*Page, string, error) {
	q := url.Values{}
	q.Set("spaceKey", spaceKey)
	q.Set("title", title)
	q.Set("type", "page")
	q.Set("expand", pageExpandCurrent)
	var resp struct {
		Results []rawContent `json:"results"`
		Links   struct {
			Base string `json:"base"`
		} `json:"_links"`
	}
	if _, err := c.http.GetJSON(ctx, "/rest/api/content?"+q.Encode(), &resp); err != nil {
		return nil, "", err
	}
	if len(resp.Results) == 0 {
		return nil, resp.Links.Base, output.NewError(
			output.ExitNotFound,
			"page_not_found",
			fmt.Sprintf("page not found: %s:%s", spaceKey, title),
			"",
		)
	}
	p := c.parsePage(&resp.Results[0])
	base := resp.Links.Base
	if base == "" {
		base = resp.Results[0].Links.Base
	}
	return p, base, nil
}

// ResolveShortLink resolves a Confluence /x/<tiny> link via a no-redirect GET against BaseURL (§7.4).
func (c *Client) ResolveShortLink(ctx context.Context, shortCode string) (string, error) {
	status, loc, err := c.http.HeadOrGetNoRedirect(ctx, "/x/"+url.PathEscape(shortCode))
	if err != nil {
		return "", err
	}
	if loc == "" {
		return "", output.NewError(output.ExitNotFound, "short_link_unresolved",
			fmt.Sprintf("short link /x/%s did not redirect (HTTP %d)", shortCode, status),
			"pass the full page URL or numeric page ID")
	}
	return loc, nil
}

// SearchOptions configures GET /rest/api/search (§11.5).
type SearchOptions struct {
	CQL   string
	Text  string
	Title string
	Space string
	Type  string
	Start int
	Limit int // default 25, max 200
}

// BuildCQL assembles a CQL query from SearchOptions (§11.5).
func BuildCQL(opts SearchOptions) (string, error) {
	rawCQL := strings.TrimSpace(opts.CQL)
	text := strings.TrimSpace(opts.Text)
	title := strings.TrimSpace(opts.Title)
	space := strings.TrimSpace(opts.Space)
	typ := strings.TrimSpace(opts.Type)

	if rawCQL == "" && text == "" && title == "" {
		return "", output.NewError(output.ExitUsage, "missing_search_query",
			"search requires a CQL query, text, or title", "")
	}
	if rawCQL != "" && text == "" && title == "" && space == "" && typ == "" {
		return rawCQL, nil
	}

	predicate, orderBy := splitCQLOrderBy(rawCQL)
	var clauses []string
	if predicate != "" {
		clauses = append(clauses, "("+predicate+")")
	}
	if text != "" {
		clauses = append(clauses, fmt.Sprintf(`siteSearch ~ "%s"`, escapeCQLString(opts.Text)))
	}
	if title != "" {
		clauses = append(clauses, fmt.Sprintf(`title ~ "%s"`, escapeCQLString(opts.Title)))
	}
	if space != "" {
		clauses = append(clauses, fmt.Sprintf(`space = "%s"`, escapeCQLString(space)))
	}
	if typ != "" {
		clauses = append(clauses, fmt.Sprintf(`type = %s`, typ))
	}

	joined := strings.Join(clauses, " AND ")
	if orderBy != "" {
		if joined == "" {
			return orderBy, nil
		}
		return joined + " " + orderBy, nil
	}
	return joined, nil
}

func isCQLIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// splitCQLOrderBy separates a top-level trailing ORDER BY clause from a raw CQL query,
// ignoring occurrences inside quoted strings or parenthesized subexpressions.
func splitCQLOrderBy(raw string) (predicate, orderBy string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	var quote byte
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			continue
		case '(':
			depth++
			continue
		case ')':
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth != 0 {
			continue
		}
		if i > 0 && isCQLIdentByte(s[i-1]) {
			continue
		}
		if i+5 > len(s) || !strings.EqualFold(s[i:i+5], "order") {
			continue
		}
		j := i + 5
		if j >= len(s) || !isASCIIWhitespace(s[j]) {
			continue
		}
		for j < len(s) && isASCIIWhitespace(s[j]) {
			j++
		}
		if j+2 > len(s) || !strings.EqualFold(s[j:j+2], "by") {
			continue
		}
		k := j + 2
		if k >= len(s) || !isASCIIWhitespace(s[k]) {
			continue
		}
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i:])
	}
	return s, ""
}

func escapeCQLString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

// Search queries GET /rest/api/search?cql=...&excerpt=highlight (§11.5).
func (c *Client) Search(ctx context.Context, opts SearchOptions) (*SearchResult, error) {
	cql, err := BuildCQL(opts)
	if err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 25
	}
	if limit > 200 {
		limit = 200
	}
	start := opts.Start
	if start < 0 {
		start = 0
	}

	q := url.Values{}
	q.Set("cql", cql)
	q.Set("limit", strconv.Itoa(limit))
	q.Set("start", strconv.Itoa(start))
	q.Set("excerpt", "highlight")
	q.Set("expand", "content.space")

	var raw struct {
		Start     int `json:"start"`
		Limit     int `json:"limit"`
		TotalSize int `json:"totalSize"`
		Results   []struct {
			Title                 string `json:"title"`
			Excerpt               string `json:"excerpt"`
			URL                   string `json:"url"`
			LastModified          string `json:"lastModified"`
			ResultGlobalContainer struct {
				DisplayURL string `json:"displayUrl"`
			} `json:"resultGlobalContainer"`
			Content struct {
				ID    string `json:"id"`
				Type  string `json:"type"`
				Title string `json:"title"`
				Space struct {
					Key string `json:"key"`
				} `json:"space"`
				Expandable struct {
					Space string `json:"space"`
				} `json:"_expandable"`
				Links struct {
					WebUI string `json:"webui"`
				} `json:"_links"`
			} `json:"content"`
		} `json:"results"`
	}
	if _, err := c.http.GetJSON(ctx, "/rest/api/search?"+q.Encode(), &raw); err != nil {
		return nil, err
	}

	res := &SearchResult{
		Total:   raw.TotalSize,
		Start:   start,
		Limit:   limit,
		Results: make([]SearchItem, 0, len(raw.Results)),
	}
	for _, r := range raw.Results {
		title := r.Content.Title
		if title == "" {
			title = stripHighlightTags(r.Title)
		}
		spaceKey := r.Content.Space.Key
		if spaceKey == "" && r.Content.Expandable.Space != "" {
			if idx := strings.LastIndexByte(r.Content.Expandable.Space, '/'); idx >= 0 {
				spaceKey = r.Content.Expandable.Space[idx+1:]
			}
		}
		if spaceKey == "" && strings.HasPrefix(r.ResultGlobalContainer.DisplayURL, "/display/") {
			rest := strings.TrimPrefix(r.ResultGlobalContainer.DisplayURL, "/display/")
			if idx := strings.IndexByte(rest, '/'); idx >= 0 {
				spaceKey = rest[:idx]
			} else {
				spaceKey = rest
			}
		}
		webui := r.Content.Links.WebUI
		if webui == "" {
			webui = r.URL
		}
		itemURL := webui
		if webui != "" {
			if abs, err := c.http.RewriteToBase(webui); err == nil {
				itemURL = abs
			}
		}
		res.Results = append(res.Results, SearchItem{
			ID:           r.Content.ID,
			Type:         r.Content.Type,
			Title:        title,
			Space:        spaceKey,
			URL:          itemURL,
			LastModified: normalizeRFC3339(r.LastModified),
			Excerpt:      convertHighlights(r.Excerpt),
		})
	}
	return res, nil
}

func convertHighlights(s string) string {
	s = strings.ReplaceAll(s, "@@@hl@@@", "**")
	s = strings.ReplaceAll(s, "@@@endhl@@@", "**")
	s = html.UnescapeString(s)
	return strings.TrimSpace(s)
}

func stripHighlightTags(s string) string {
	s = strings.ReplaceAll(s, "@@@hl@@@", "")
	s = strings.ReplaceAll(s, "@@@endhl@@@", "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(s)
}

// GetChildren lists child pages via GET /rest/api/content/{id}/child/page paginating in chunks of 50 (§11.5).
// The second return value is true when pagination stopped at limit/cap and more children exist.
func (c *Client) GetChildren(ctx context.Context, pageID string, limit int, all bool) ([]ChildItem, bool, error) {
	maxItems := limit
	if all {
		maxItems = maxAllChildren
	} else if maxItems <= 0 {
		maxItems = 50
	}
	pageSize := c.childrenPageSize
	if pageSize <= 0 || pageSize > 50 {
		pageSize = defaultChildPage
	}

	out := []ChildItem{}
	start := 0
	lastHadNext := false
	for len(out) < maxItems {
		want := pageSize
		if rem := maxItems - len(out); rem < want {
			want = rem
		}
		q := url.Values{}
		q.Set("limit", strconv.Itoa(want))
		q.Set("start", strconv.Itoa(start))
		q.Set("expand", "version")
		path := fmt.Sprintf("/rest/api/content/%s/child/page?%s", url.PathEscape(pageID), q.Encode())

		var page struct {
			Results []struct {
				ID      string `json:"id"`
				Title   string `json:"title"`
				Version struct {
					When string `json:"when"`
				} `json:"version"`
			} `json:"results"`
			Links struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		if _, err := c.http.GetJSON(ctx, path, &page); err != nil {
			return nil, false, err
		}
		lastHadNext = strings.TrimSpace(page.Links.Next) != ""
		for _, r := range page.Results {
			out = append(out, ChildItem{
				ID:      r.ID,
				Title:   r.Title,
				Updated: normalizeRFC3339(r.Version.When),
			})
			if len(out) >= maxItems {
				break
			}
		}
		if len(page.Results) < want {
			lastHadNext = false
			break
		}
		start += len(page.Results)
	}
	more := len(out) >= maxItems && lastHadNext
	return out, more, nil
}

// GetComments lists page comments (footer and inline, depth=all) and returns the comments plus
// the page's space key if reported by the server (§11.5).
func (c *Client) GetComments(ctx context.Context, pageID string, limit int) ([]Comment, string, error) {
	if limit <= 0 {
		limit = 100
	}
	out := []Comment{}
	spaceKey := ""
	start := 0
	for len(out) < limit {
		want := 50
		if rem := limit - len(out); rem < want {
			want = rem
		}
		q := url.Values{}
		q.Set("expand", "body.storage,version,history,extensions,ancestors,space")
		q.Set("depth", "all")
		q.Set("limit", strconv.Itoa(want))
		q.Set("start", strconv.Itoa(start))
		path := fmt.Sprintf("/rest/api/content/%s/child/comment?%s", url.PathEscape(pageID), q.Encode())

		var page struct {
			Results []struct {
				ID    string `json:"id"`
				Space struct {
					Key string `json:"key"`
				} `json:"space"`
				History struct {
					CreatedDate string   `json:"createdDate"`
					CreatedBy   *rawUser `json:"createdBy"`
				} `json:"history"`
				Version struct {
					When string   `json:"when"`
					By   *rawUser `json:"by"`
				} `json:"version"`
				Extensions struct {
					Location string `json:"location"`
				} `json:"extensions"`
				Ancestors []struct {
					ID   string `json:"id"`
					Type string `json:"type"`
				} `json:"ancestors"`
				Body struct {
					Storage struct {
						Value string `json:"value"`
					} `json:"storage"`
				} `json:"body"`
			} `json:"results"`
		}
		if _, err := c.http.GetJSON(ctx, path, &page); err != nil {
			return nil, "", err
		}
		for _, r := range page.Results {
			if spaceKey == "" && strings.TrimSpace(r.Space.Key) != "" {
				spaceKey = strings.TrimSpace(r.Space.Key)
			}
			loc := strings.ToLower(strings.TrimSpace(r.Extensions.Location))
			if loc == "" {
				loc = "footer"
			}
			parentID := ""
			for i := len(r.Ancestors) - 1; i >= 0; i-- {
				if r.Ancestors[i].Type == "comment" {
					parentID = r.Ancestors[i].ID
					break
				}
			}
			author := r.History.CreatedBy.toUser()
			if author == nil {
				author = r.Version.By.toUser()
			}
			created := r.History.CreatedDate
			if created == "" {
				created = r.Version.When
			}
			out = append(out, Comment{
				ID:          r.ID,
				Author:      author,
				Created:     normalizeRFC3339(created),
				Location:    loc,
				ParentID:    parentID,
				StorageBody: r.Body.Storage.Value,
			})
			if len(out) >= limit {
				break
			}
		}
		if len(page.Results) < want {
			break
		}
		start += len(page.Results)
	}
	return out, spaceKey, nil
}

// GetAttachments lists all attachments on pageID, following _links.next with context-path
// normalization and cycle protection (§11.5).
func (c *Client) GetAttachments(ctx context.Context, pageID string) ([]Attachment, error) {
	out := []Attachment{}
	nextPath := fmt.Sprintf("/rest/api/content/%s/child/attachment?limit=200&expand=version,extensions,history", url.PathEscape(pageID))
	seen := map[string]struct{}{}

	for nextPath != "" {
		canonicalNext := c.normalizeNextPath(nextPath)
		if _, dup := seen[canonicalNext]; dup {
			break
		}
		seen[canonicalNext] = struct{}{}

		var page struct {
			Results []rawAttachment `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		if _, err := c.http.GetJSON(ctx, canonicalNext, &page); err != nil {
			return nil, err
		}
		for _, r := range page.Results {
			out = append(out, *c.parseRawAttachment(pageID, r))
		}
		nextPath = strings.TrimSpace(page.Links.Next)
	}
	return out, nil
}

func (c *Client) normalizeNextPath(link string) string {
	u, err := url.Parse(c.http.BaseURL())
	if err != nil {
		return link
	}
	basePath := strings.TrimRight(u.Path, "/")
	if basePath != "" && strings.HasPrefix(link, basePath+"/") {
		return link[len(basePath):]
	}
	return link
}

type rawUser struct {
	Username    string `json:"username"`
	UserKey     string `json:"userKey"`
	DisplayName string `json:"displayName"`
}

func (u *rawUser) toUser() *User {
	if u == nil || (u.Username == "" && u.UserKey == "" && u.DisplayName == "") {
		return nil
	}
	return &User{
		Username:    u.Username,
		UserKey:     u.UserKey,
		DisplayName: u.DisplayName,
		Active:      true,
	}
}

type rawExpandedCollection struct {
	Size  int `json:"size"`
	Limit int `json:"limit"`
	Links struct {
		Next string `json:"next"`
	} `json:"_links"`
}

func (rc rawExpandedCollection) isPartial() bool {
	return strings.TrimSpace(rc.Links.Next) != "" || (rc.Limit > 0 && rc.Size >= rc.Limit)
}

type rawContent struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Space  struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	} `json:"space"`
	Version struct {
		Number    int      `json:"number"`
		When      string   `json:"when"`
		By        *rawUser `json:"by"`
		Message   string   `json:"message"`
		MinorEdit bool     `json:"minorEdit"`
	} `json:"version"`
	History struct {
		CreatedDate string   `json:"createdDate"`
		CreatedBy   *rawUser `json:"createdBy"`
	} `json:"history"`
	Ancestors []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"ancestors"`
	Metadata struct {
		Labels struct {
			Results []struct {
				Name string `json:"name"`
			} `json:"results"`
		} `json:"labels"`
	} `json:"metadata"`
	Children struct {
		Page       rawExpandedCollection `json:"page"`
		Attachment rawExpandedCollection `json:"attachment"`
	} `json:"children"`
	Body struct {
		Storage struct {
			Value string `json:"value"`
		} `json:"storage"`
	} `json:"body"`
	Links struct {
		Base  string `json:"base"`
		WebUI string `json:"webui"`
	} `json:"_links"`
}

func (c *Client) parsePage(raw *rawContent) *Page {
	ancestors := make([]Ancestor, 0, len(raw.Ancestors))
	for _, a := range raw.Ancestors {
		ancestors = append(ancestors, Ancestor{ID: a.ID, Title: a.Title})
	}
	var parent *Ancestor
	if len(ancestors) > 0 {
		last := ancestors[len(ancestors)-1]
		parent = &last
	}
	labels := make([]string, 0, len(raw.Metadata.Labels.Results))
	for _, l := range raw.Metadata.Labels.Results {
		if l.Name != "" {
			labels = append(labels, l.Name)
		}
	}
	pageURL := fmt.Sprintf("%s/pages/viewpage.action?pageId=%s", c.http.BaseURL(), raw.ID)
	if raw.Links.WebUI != "" {
		if abs, err := c.http.RewriteToBase(raw.Links.WebUI); err == nil {
			pageURL = abs
		}
	}
	return &Page{
		ID:     raw.ID,
		Type:   raw.Type,
		Title:  raw.Title,
		Status: raw.Status,
		URL:    pageURL,
		Space:  Space{Key: raw.Space.Key, Name: raw.Space.Name},
		Version: Version{
			Number:  raw.Version.Number,
			When:    normalizeRFC3339(raw.Version.When),
			By:      raw.Version.By.toUser(),
			Message: raw.Version.Message,
			Minor:   raw.Version.MinorEdit,
		},
		Created: Created{
			When: normalizeRFC3339(raw.History.CreatedDate),
			By:   raw.History.CreatedBy.toUser(),
		},
		Ancestors:               ancestors,
		Parent:                  parent,
		Labels:                  labels,
		ChildrenCount:           raw.Children.Page.Size,
		ChildrenCountPartial:    raw.Children.Page.isPartial(),
		AttachmentsCount:        raw.Children.Attachment.Size,
		AttachmentsCountPartial: raw.Children.Attachment.isPartial(),
		StorageBody:             raw.Body.Storage.Value,
	}
}

func normalizeRFC3339(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000-0700",
		"2006-01-02T15:04:05-0700",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format(time.RFC3339)
		}
	}
	return raw
}
