package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

var defaultIssueFields = []string{
	"summary", "issuetype", "status", "priority", "resolution",
	"assignee", "reporter", "creator", "created", "updated", "duedate",
	"labels", "components", "fixVersions", "versions",
	"parent", "subtasks", "issuelinks", "attachment",
	"description", "environment",
}

var defaultSearchFields = []string{
	"summary", "issuetype", "status", "priority", "assignee", "updated",
}

// Client talks to Jira Data Center REST API v2 via httpx.Client.
type Client struct {
	http *httpx.Client

	fieldsMu    sync.Mutex
	fieldsCache []Field
}

// New constructs a Jira DC REST v2 client backed by httpClient.
func New(httpClient *httpx.Client) *Client {
	return &Client{http: httpClient}
}

// BaseURL returns the normalized Jira base URL.
func (c *Client) BaseURL() string {
	return c.http.BaseURL()
}

// ServerInfo fetches /rest/api/2/serverInfo (with or without Bearer auth).
func (c *Client) ServerInfo(ctx context.Context, withAuth bool) (*ServerInfo, error) {
	var raw struct {
		BaseURL        string `json:"baseUrl"`
		Version        string `json:"version"`
		DeploymentType string `json:"deploymentType"`
		ServerTitle    string `json:"serverTitle"`
	}
	var err error
	if withAuth {
		_, err = c.http.GetJSON(ctx, "/rest/api/2/serverInfo", &raw)
	} else {
		err = c.http.GetJSONNoAuth(ctx, "/rest/api/2/serverInfo", &raw)
	}
	if err != nil {
		return nil, err
	}
	return &ServerInfo{
		BaseURL:        raw.BaseURL,
		Version:        raw.Version,
		DeploymentType: raw.DeploymentType,
		ServerTitle:    raw.ServerTitle,
	}, nil
}

// Myself fetches the currently authenticated user (/rest/api/2/myself).
func (c *Client) Myself(ctx context.Context) (*User, error) {
	var raw rawUser
	if _, err := c.http.GetJSON(ctx, "/rest/api/2/myself", &raw); err != nil {
		return nil, err
	}
	u := raw.toUser()
	if u == nil {
		return nil, output.NewError(output.ExitPermission, "unauthorized",
			"Jira returned no user identity (token not accepted)",
			fmt.Sprintf("ask the user to run: atlctl auth login %s", c.http.BaseURL()))
	}
	return u, nil
}

// Projects returns the keys of all Jira projects visible to the current user.
func (c *Client) Projects(ctx context.Context) ([]string, error) {
	var raw []struct {
		Key string `json:"key"`
	}
	if _, err := c.http.GetJSON(ctx, "/rest/api/2/project", &raw); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		if k := strings.ToUpper(strings.TrimSpace(p.Key)); k != "" {
			out = append(out, k)
		}
	}
	return out, nil
}

// GetFields fetches and caches /rest/api/2/field for this client instance.
func (c *Client) GetFields(ctx context.Context) ([]Field, error) {
	c.fieldsMu.Lock()
	if c.fieldsCache != nil {
		cp := append([]Field(nil), c.fieldsCache...)
		c.fieldsMu.Unlock()
		return cp, nil
	}
	c.fieldsMu.Unlock()

	var raw []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Custom bool   `json:"custom"`
		Schema struct {
			Type     string `json:"type"`
			Items    string `json:"items"`
			System   string `json:"system"`
			Custom   string `json:"custom"`
			CustomID int    `json:"customId"`
		} `json:"schema"`
	}
	if _, err := c.http.GetJSON(ctx, "/rest/api/2/field", &raw); err != nil {
		return nil, err
	}
	fields := make([]Field, 0, len(raw))
	for _, f := range raw {
		fields = append(fields, Field{
			ID:     f.ID,
			Name:   f.Name,
			Custom: f.Custom,
			Schema: FieldSchema{
				Type:     f.Schema.Type,
				Items:    f.Schema.Items,
				System:   f.Schema.System,
				Custom:   f.Schema.Custom,
				CustomID: f.Schema.CustomID,
			},
		})
	}
	c.fieldsMu.Lock()
	c.fieldsCache = fields
	c.fieldsMu.Unlock()
	return append([]Field(nil), fields...), nil
}

// GetIssueOptions configures jira issue get (§11.3).
type GetIssueOptions struct {
	ExtraFields  []string
	AllFields    bool
	CommentLimit int  // <0 => default 100; 0 => no comments
	AllComments  bool // fetch all comments regardless of CommentLimit
}

// GetIssue fetches an issue, its remote links, and its paginated comments.
func (c *Client) GetIssue(ctx context.Context, key string, opts GetIssueOptions) (*Issue, error) {
	extraIDs, idToLabel, err := c.resolveFieldSpecs(ctx, opts.ExtraFields)
	if err != nil {
		return nil, err
	}

	q := url.Values{}
	q.Set("expand", "names")
	if opts.AllFields {
		q.Set("fields", "*all")
	} else {
		reqFields := append([]string(nil), defaultIssueFields...)
		for _, fid := range extraIDs {
			if !slices.Contains(reqFields, fid) {
				reqFields = append(reqFields, fid)
			}
		}
		q.Set("fields", strings.Join(reqFields, ","))
	}

	var raw rawIssue
	path := fmt.Sprintf("/rest/api/2/issue/%s?%s", url.PathEscape(key), q.Encode())
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}

	issue := c.parseIssue(&raw, extraIDs, idToLabel, opts.AllFields)

	remoteLinks, err := c.GetRemoteLinks(ctx, key)
	if err == nil {
		issue.RemoteLinks = remoteLinks
	} else {
		var ce *output.CLIError
		if errors.As(err, &ce) && ce.Message != "" {
			issue.RemoteLinksError = ce.Message
		} else {
			issue.RemoteLinksError = err.Error()
		}
	}

	commentLimit := opts.CommentLimit
	if commentLimit < 0 {
		commentLimit = 100
	}
	if opts.AllComments || commentLimit > 0 {
		cp, cerr := c.GetComments(ctx, key, commentLimit, opts.AllComments)
		if cerr != nil {
			return nil, cerr
		}
		issue.Comments = cp
	}
	return issue, nil
}

// GetRemoteLinks fetches /rest/api/2/issue/{key}/remotelink.
func (c *Client) GetRemoteLinks(ctx context.Context, key string) ([]RemoteLink, error) {
	var raw []struct {
		ID           any    `json:"id"`
		Relationship string `json:"relationship"`
		Application  struct {
			Name string `json:"name"`
		} `json:"application"`
		Object struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"object"`
	}
	path := fmt.Sprintf("/rest/api/2/issue/%s/remotelink", url.PathEscape(key))
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return []RemoteLink{}, err
	}
	out := make([]RemoteLink, 0, len(raw))
	for _, r := range raw {
		out = append(out, RemoteLink{
			ID:           stringifyAny(r.ID),
			Title:        r.Object.Title,
			URL:          r.Object.URL,
			Relationship: r.Relationship,
			Application:  r.Application.Name,
		})
	}
	return out, nil
}

// GetComments paginates issue comments in chronological order and returns the last limit items
// (or all when all=true) (§11.3).
func (c *Client) GetComments(ctx context.Context, key string, limit int, all bool) (CommentsPage, error) {
	var collected []Comment
	total := 0
	startAt := 0
	const pageSize = 100

	for {
		q := url.Values{}
		q.Set("startAt", strconv.Itoa(startAt))
		q.Set("maxResults", strconv.Itoa(pageSize))
		q.Set("orderBy", "created")
		path := fmt.Sprintf("/rest/api/2/issue/%s/comment?%s", url.PathEscape(key), q.Encode())

		var page struct {
			StartAt    int          `json:"startAt"`
			MaxResults int          `json:"maxResults"`
			Total      int          `json:"total"`
			Comments   []rawComment `json:"comments"`
		}
		if _, err := c.http.GetJSON(ctx, path, &page); err != nil {
			return CommentsPage{Items: []Comment{}}, err
		}
		total = page.Total
		if len(page.Comments) == 0 {
			break
		}
		nextStart := startAt + len(page.Comments)
		if !all && limit > 0 && total-limit > nextStart {
			collected = nil
			startAt = total - limit
			continue
		}
		for _, rc := range page.Comments {
			collected = append(collected, rc.toComment())
		}
		if nextStart >= total {
			break
		}
		startAt = nextStart
	}

	if !all && limit > 0 && len(collected) > limit {
		collected = collected[len(collected)-limit:]
	}
	if collected == nil {
		collected = []Comment{}
	}
	return CommentsPage{
		Total: total,
		Shown: len(collected),
		Items: collected,
	}, nil
}

// GetAttachments fetches the attachment metadata list for an issue.
func (c *Client) GetAttachments(ctx context.Context, key string) ([]Attachment, error) {
	var raw rawIssue
	path := fmt.Sprintf("/rest/api/2/issue/%s?fields=attachment", url.PathEscape(key))
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	return c.parseAttachments(raw.Fields["attachment"]), nil
}

// SearchOptions configures POST /rest/api/2/search (§11.3).
type SearchOptions struct {
	JQL         string
	Start       int
	Limit       int // default 50, max 1000
	ExtraFields []string
}

// Search executes POST /rest/api/2/search with validateQuery: true (boolean, verified on Jira DC) and paginates up to Limit (≤1000).
func (c *Client) Search(ctx context.Context, opts SearchOptions) (*SearchResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}
	start := opts.Start
	if start < 0 {
		start = 0
	}

	extraIDs, idToLabel, err := c.resolveFieldSpecs(ctx, opts.ExtraFields)
	if err != nil {
		return nil, err
	}
	fields := append([]string(nil), defaultSearchFields...)
	for _, fid := range extraIDs {
		if !slices.Contains(fields, fid) {
			fields = append(fields, fid)
		}
	}

	out := &SearchResult{
		Start:  start,
		Limit:  limit,
		Issues: []SearchItem{},
	}
	curStart := start
	for len(out.Issues) < limit {
		want := limit - len(out.Issues)
		if want > 100 {
			want = 100
		}
		reqBody := map[string]any{
			"jql":           opts.JQL,
			"startAt":       curStart,
			"maxResults":    want,
			"fields":        fields,
			"validateQuery": true,
		}
		var page struct {
			StartAt    int        `json:"startAt"`
			MaxResults int        `json:"maxResults"`
			Total      int        `json:"total"`
			Issues     []rawIssue `json:"issues"`
		}
		if _, err := c.http.PostJSON(ctx, "/rest/api/2/search", reqBody, &page); err != nil {
			return nil, err
		}
		out.Total = page.Total
		for _, ri := range page.Issues {
			item := SearchItem{
				Key:      ri.Key,
				Summary:  stringField(ri.Fields["summary"]),
				Type:     nestedName(ri.Fields["issuetype"]),
				Status:   nestedName(ri.Fields["status"]),
				Priority: nestedName(ri.Fields["priority"]),
				Assignee: mapToUser(ri.Fields["assignee"]),
				Updated:  normalizeRFC3339(stringField(ri.Fields["updated"])),
			}
			if len(extraIDs) > 0 {
				entries := make([]customFieldEntry, 0, len(extraIDs))
				for _, fid := range extraIDs {
					label := idToLabel[fid]
					if label == "" {
						label = fid
					}
					entries = append(entries, customFieldEntry{
						id:    fid,
						label: label,
						value: FormatFieldValue(ri.Fields[fid]),
					})
				}
				item.ExtraFields = buildCustomFieldsMap(entries)
			}
			out.Issues = append(out.Issues, item)
			if len(out.Issues) >= limit {
				break
			}
		}
		if len(page.Issues) == 0 || curStart+len(page.Issues) >= page.Total {
			break
		}
		curStart += len(page.Issues)
	}
	return out, nil
}

func (c *Client) resolveFieldSpecs(ctx context.Context, specs []string) ([]string, map[string]string, error) {
	if len(specs) == 0 {
		return nil, nil, nil
	}
	fields, err := c.GetFields(ctx)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	labels := map[string]string{}
	for _, rawSpec := range specs {
		spec := strings.TrimSpace(rawSpec)
		if spec == "" {
			continue
		}
		var matched *Field
		for i := range fields {
			if strings.EqualFold(fields[i].ID, spec) {
				matched = &fields[i]
				break
			}
		}
		if matched == nil {
			var nameMatches []*Field
			for i := range fields {
				if strings.EqualFold(fields[i].Name, spec) {
					nameMatches = append(nameMatches, &fields[i])
				}
			}
			switch len(nameMatches) {
			case 0:
				return nil, nil, output.NewError(output.ExitUsage, "unknown_field",
					fmt.Sprintf("unknown Jira field %q", spec),
					"use 'atlctl jira field search' to find exact field names or IDs")
			case 1:
				matched = nameMatches[0]
			default:
				matchedIDs := make([]string, 0, len(nameMatches))
				for _, f := range nameMatches {
					matchedIDs = append(matchedIDs, f.ID)
				}
				slices.Sort(matchedIDs)
				return nil, nil, output.NewError(output.ExitUsage, "ambiguous_field",
					fmt.Sprintf("Jira field name %q matches several fields: %s", spec, strings.Join(matchedIDs, ", ")),
					"pass the field ID instead of the name")
			}
		}
		if !slices.Contains(ids, matched.ID) {
			ids = append(ids, matched.ID)
		}
		labels[matched.ID] = matched.Name
	}
	return ids, labels, nil
}

type rawUser struct {
	Name        string `json:"name"`
	Key         string `json:"key"`
	DisplayName string `json:"displayName"`
	Active      bool   `json:"active"`
}

func (u *rawUser) toUser() *User {
	if u == nil || (u.Name == "" && u.DisplayName == "" && u.Key == "") {
		return nil
	}
	return &User{
		Username:    u.Name,
		Key:         u.Key,
		DisplayName: u.DisplayName,
		Active:      u.Active,
	}
}

type rawComment struct {
	ID           string             `json:"id"`
	Author       *rawUser           `json:"author"`
	Created      string             `json:"created"`
	Updated      string             `json:"updated"`
	Body         string             `json:"body"`
	RenderedBody string             `json:"renderedBody"`
	Visibility   *CommentVisibility `json:"visibility"`
}

func (rc rawComment) toComment() Comment {
	return Comment{
		ID:           rc.ID,
		Author:       rc.Author.toUser(),
		Created:      normalizeRFC3339(rc.Created),
		Updated:      normalizeRFC3339(rc.Updated),
		Body:         rc.Body,
		RenderedBody: rc.RenderedBody,
		Visibility:   rc.Visibility,
	}
}

type rawIssue struct {
	ID     string            `json:"id"`
	Key    string            `json:"key"`
	Names  map[string]string `json:"names"`
	Fields map[string]any    `json:"fields"`
}

func (c *Client) parseIssue(raw *rawIssue, extraIDs []string, idToLabel map[string]string, allFields bool) *Issue {
	f := raw.Fields
	issue := &Issue{
		Key:             raw.Key,
		ID:              raw.ID,
		URL:             fmt.Sprintf("%s/browse/%s", c.http.BaseURL(), raw.Key),
		Summary:         stringField(f["summary"]),
		Type:            nestedName(f["issuetype"]),
		Status:          nestedName(f["status"]),
		StatusCategory:  nestedNestedName(f["status"], "statusCategory"),
		Priority:        nestedName(f["priority"]),
		Assignee:        mapToUser(f["assignee"]),
		Reporter:        mapToUser(f["reporter"]),
		Creator:         mapToUser(f["creator"]),
		Created:         normalizeRFC3339(stringField(f["created"])),
		Updated:         normalizeRFC3339(stringField(f["updated"])),
		Labels:          stringSlice(f["labels"]),
		Components:      namedSlice(f["components"]),
		FixVersions:     namedSlice(f["fixVersions"]),
		AffectsVersions: namedSlice(f["versions"]),
		Parent:          parseIssueRef(f["parent"]),
		Subtasks:        parseIssueRefSlice(f["subtasks"]),
		Links:           parseIssueLinks(f["issuelinks"]),
		RemoteLinks:     []RemoteLink{},
		Attachments:     c.parseAttachments(f["attachment"]),
		Description:     stringField(f["description"]),
		Environment:     stringField(f["environment"]),
		CustomFields:    map[string]string{},
		Comments:        CommentsPage{Items: []Comment{}},
	}
	if res := nestedName(f["resolution"]); res != "" {
		issue.Resolution = &res
	}
	if due := stringField(f["duedate"]); due != "" {
		issue.Due = &due
	}

	defaultSet := make(map[string]struct{}, len(defaultIssueFields)+2)
	for _, k := range defaultIssueFields {
		defaultSet[k] = struct{}{}
	}
	defaultSet["comment"] = struct{}{}

	var customEntries []customFieldEntry
	if allFields {
		keys := make([]string, 0, len(f))
		for k := range f {
			if _, std := defaultSet[k]; std {
				continue
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			formatted := FormatFieldValue(f[k])
			if formatted == "" {
				continue
			}
			label := raw.Names[k]
			if label == "" {
				label = k
			}
			customEntries = append(customEntries, customFieldEntry{
				id:    k,
				label: label,
				value: formatted,
			})
		}
	} else {
		for _, fid := range extraIDs {
			v, exists := f[fid]
			if !exists {
				continue
			}
			formatted := FormatFieldValue(v)
			label := idToLabel[fid]
			if label == "" {
				label = raw.Names[fid]
			}
			if label == "" {
				label = fid
			}
			customEntries = append(customEntries, customFieldEntry{
				id:    fid,
				label: label,
				value: formatted,
			})
		}
	}
	issue.CustomFields = buildCustomFieldsMap(customEntries)
	return issue
}

type customFieldEntry struct {
	id    string
	label string
	value string
}

func buildCustomFieldsMap(entries []customFieldEntry) map[string]string {
	counts := make(map[string]int, len(entries))
	for _, e := range entries {
		counts[e.label]++
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		key := e.label
		if counts[e.label] > 1 {
			key = fmt.Sprintf("%s (%s)", e.label, e.id)
		}
		out[key] = e.value
	}
	return out
}

func (c *Client) parseAttachments(v any) []Attachment {
	arr, ok := v.([]any)
	if !ok {
		return []Attachment{}
	}
	out := make([]Attachment, 0, len(arr))
	for _, elem := range arr {
		m, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		rawContent := stringField(m["content"])
		rehosted := rawContent
		if rawContent != "" {
			if r, err := c.http.RewriteToBase(rawContent); err == nil {
				rehosted = r
			}
		}
		out = append(out, Attachment{
			ID:         stringifyAny(m["id"]),
			Filename:   stringField(m["filename"]),
			Size:       int64Field(m["size"]),
			MIMEType:   stringField(m["mimeType"]),
			Created:    normalizeRFC3339(stringField(m["created"])),
			Author:     mapToUser(m["author"]),
			ContentURL: rehosted,
		})
	}
	return out
}

// FormatFieldValue formats arbitrary Jira DC REST field values per §11.3.
func FormatFieldValue(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return val
	case float64:
		if val == float64(int64(val)) {
			return strconv.FormatInt(int64(val), 10)
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(val)
	case map[string]any:
		if opt, ok := val["value"].(string); ok && opt != "" {
			return opt
		}
		if dn, hasDN := val["displayName"].(string); hasDN && dn != "" {
			un, _ := val["name"].(string)
			return output.FormatUser(dn, un)
		}
		if name, ok := val["name"].(string); ok && name != "" {
			return name
		}
		b, err := json.Marshal(val)
		if err != nil {
			return ""
		}
		return string(b)
	case []any:
		if len(val) == 0 {
			return ""
		}
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if s := FormatFieldValue(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprintf("%v", val)
		}
		return string(b)
	}
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}

func int64Field(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		return 0
	}
}

func stringifyAny(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		if v == nil {
			return ""
		}
		return fmt.Sprintf("%v", v)
	}
}

func nestedName(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	return stringField(m["name"])
}

func nestedNestedName(v any, key string) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	return nestedName(m[key])
}

func mapToUser(v any) *User {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	active, _ := m["active"].(bool)
	u := &User{
		Username:    stringField(m["name"]),
		Key:         stringField(m["key"]),
		DisplayName: stringField(m["displayName"]),
		Active:      active,
	}
	if u.Username == "" && u.DisplayName == "" && u.Key == "" {
		return nil
	}
	return u
}

func stringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func namedSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if n := nestedName(x); n != "" {
			out = append(out, n)
		}
	}
	return out
}

func parseIssueRef(v any) *IssueRef {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	key := stringField(m["key"])
	if key == "" {
		return nil
	}
	ref := &IssueRef{Key: key}
	if fields, ok := m["fields"].(map[string]any); ok {
		ref.Summary = stringField(fields["summary"])
		ref.Status = nestedName(fields["status"])
	}
	return ref
}

func parseIssueRefSlice(v any) []IssueRef {
	arr, ok := v.([]any)
	if !ok {
		return []IssueRef{}
	}
	out := make([]IssueRef, 0, len(arr))
	for _, elem := range arr {
		if ref := parseIssueRef(elem); ref != nil {
			out = append(out, *ref)
		}
	}
	return out
}

func parseIssueLinks(v any) []IssueLink {
	arr, ok := v.([]any)
	if !ok {
		return []IssueLink{}
	}
	out := make([]IssueLink, 0, len(arr))
	for _, elem := range arr {
		m, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		lt, _ := m["type"].(map[string]any)
		typeName := stringField(lt["name"])
		if outRef := parseIssueRef(m["outwardIssue"]); outRef != nil {
			out = append(out, IssueLink{
				ID:        stringifyAny(m["id"]),
				Type:      typeName,
				Direction: "outward",
				Phrase:    stringField(lt["outward"]),
				Issue:     *outRef,
			})
		} else if inRef := parseIssueRef(m["inwardIssue"]); inRef != nil {
			out = append(out, IssueLink{
				ID:        stringifyAny(m["id"]),
				Type:      typeName,
				Direction: "inward",
				Phrase:    stringField(lt["inward"]),
				Issue:     *inRef,
			})
		}
	}
	return out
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
		"2006-01-02T15:04:05.999999999-0700",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format(time.RFC3339)
		}
	}
	return raw
}
