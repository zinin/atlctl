package jira

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/zinin/atlctl/internal/output"
)

type rawFieldSchema struct {
	Type     string `json:"type"`
	Items    string `json:"items"`
	System   string `json:"system"`
	Custom   string `json:"custom"`
	CustomID int    `json:"customId"`
}

func (r rawFieldSchema) toSchema() FieldSchema {
	return FieldSchema{
		Type:     r.Type,
		Items:    r.Items,
		System:   r.System,
		Custom:   r.Custom,
		CustomID: r.CustomID,
	}
}

type rawFieldMeta struct {
	FieldID         string         `json:"fieldId"`
	Key             string         `json:"key"`
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Required        bool           `json:"required"`
	Schema          rawFieldSchema `json:"schema"`
	Operations      []string       `json:"operations"`
	AllowedValues   []any          `json:"allowedValues"`
	HasDefaultValue bool           `json:"hasDefaultValue"`
}

func parseAllowedValues(raw []any) []AllowedValue {
	if len(raw) == 0 {
		return []AllowedValue{}
	}
	out := make([]AllowedValue, 0, len(raw))
	for _, item := range raw {
		switch v := item.(type) {
		case map[string]any:
			av := AllowedValue{
				ID:    stringifyAny(v["id"]),
				Name:  stringField(v["name"]),
				Value: stringField(v["value"]),
			}
			if av.Value == "" && av.Name == "" {
				// Some Jira fields (e.g., key-based objects) expose "key" or "label".
				if k := stringField(v["key"]); k != "" {
					av.Name = k
				} else if lbl := stringField(v["label"]); lbl != "" {
					av.Name = lbl
				}
			}
			if av.ID != "" || av.Name != "" || av.Value != "" {
				out = append(out, av)
			}
		case string:
			if v != "" {
				out = append(out, AllowedValue{Value: v})
			}
		}
	}
	return out
}

func (r rawFieldMeta) toFieldMeta(fallbackID string) FieldMeta {
	id := r.FieldID
	if id == "" {
		id = r.Key
	}
	if id == "" {
		id = r.ID
	}
	if id == "" {
		id = fallbackID
	}
	ops := append([]string(nil), r.Operations...)
	if ops == nil {
		ops = []string{}
	}
	return FieldMeta{
		ID:              id,
		Name:            r.Name,
		Required:        r.Required,
		Schema:          r.Schema.toSchema(),
		Operations:      ops,
		AllowedValues:   parseAllowedValues(r.AllowedValues),
		HasDefaultValue: r.HasDefaultValue,
	}
}

// MyPermissions queries GET /rest/api/2/mypermissions for projectKey and perms (§10.3, Appendix A).
func (c *Client) MyPermissions(ctx context.Context, projectKey string, perms ...string) (map[string]bool, error) {
	return c.myPermissions(ctx, "projectKey", projectKey, perms...)
}

// MyIssuePermissions queries GET /rest/api/2/mypermissions scoped to a specific issueKey
// so issue-level grants (reporter/assignee/security level) are evaluated accurately.
func (c *Client) MyIssuePermissions(ctx context.Context, issueKey string, perms ...string) (map[string]bool, error) {
	return c.myPermissions(ctx, "issueKey", issueKey, perms...)
}

func (c *Client) myPermissions(ctx context.Context, scopeParam, scopeVal string, perms ...string) (map[string]bool, error) {
	q := url.Values{}
	if strings.TrimSpace(scopeVal) != "" {
		q.Set(scopeParam, strings.TrimSpace(scopeVal))
	}
	if len(perms) > 0 {
		q.Set("permissions", strings.Join(perms, ","))
	}
	path := "/rest/api/2/mypermissions"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var raw struct {
		Permissions map[string]struct {
			Key            string `json:"key"`
			HavePermission bool   `json:"havePermission"`
		} `json:"permissions"`
	}
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(raw.Permissions))
	for k, v := range raw.Permissions {
		if k != "" {
			out[k] = v.HavePermission
		}
		if v.Key != "" {
			out[v.Key] = v.HavePermission
		}
	}
	return out, nil
}

// GetComment fetches a single Jira comment, optionally expanding renderedBody (§11.3).
func (c *Client) GetComment(ctx context.Context, issueKey, commentID string, rendered bool) (*Comment, error) {
	path := fmt.Sprintf("/rest/api/2/issue/%s/comment/%s", url.PathEscape(issueKey), url.PathEscape(commentID))
	if rendered {
		path += "?expand=renderedBody"
	}
	var raw rawComment
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	cm := raw.toComment()
	return &cm, nil
}

// GetTransitions fetches available workflow transitions with expanded fields (§11.3).
func (c *Client) GetTransitions(ctx context.Context, issueKey string) ([]Transition, error) {
	path := fmt.Sprintf("/rest/api/2/issue/%s/transitions?expand=transitions.fields", url.PathEscape(issueKey))
	var raw struct {
		Transitions []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			To   struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"to"`
			Fields map[string]rawFieldMeta `json:"fields"`
		} `json:"transitions"`
	}
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	out := make([]Transition, 0, len(raw.Transitions))
	for _, rt := range raw.Transitions {
		fields := make([]TransitionField, 0, len(rt.Fields))
		for fid, rf := range rt.Fields {
			fm := rf.toFieldMeta(fid)
			fields = append(fields, TransitionField{
				ID:              fm.ID,
				Name:            fm.Name,
				Required:        fm.Required,
				HasDefaultValue: fm.HasDefaultValue,
				Type:            FormatSchemaType(fm.Schema),
				Schema:          fm.Schema,
				AllowedValues:   fm.AllowedValues,
			})
		}
		slices.SortFunc(fields, func(a, b TransitionField) int {
			if a.Required != b.Required {
				if a.Required {
					return -1
				}
				return 1
			}
			return cmp.Compare(a.ID, b.ID)
		})
		out = append(out, Transition{
			ID:       rt.ID,
			Name:     rt.Name,
			ToStatus: rt.To.Name,
			Fields:   fields,
		})
	}
	return out, nil
}

// CreateMetaIssueTypes lists issue types available for creating issues in projectKey (Jira 9+ DC createmeta).
func (c *Client) CreateMetaIssueTypes(ctx context.Context, projectKey string) ([]IssueTypeMeta, error) {
	const pageSize = 50
	const maxPages = 100
	startAt := 0
	var out []IssueTypeMeta

	for page := 0; page < maxPages; page++ {
		q := url.Values{}
		q.Set("startAt", strconv.Itoa(startAt))
		q.Set("maxResults", strconv.Itoa(pageSize))
		path := fmt.Sprintf("/rest/api/2/issue/createmeta/%s/issuetypes?%s", url.PathEscape(projectKey), q.Encode())

		var raw struct {
			StartAt    int             `json:"startAt"`
			MaxResults int             `json:"maxResults"`
			Total      int             `json:"total"`
			IsLast     bool            `json:"isLast"`
			Values     []IssueTypeMeta `json:"values"`
			IssueTypes []IssueTypeMeta `json:"issueTypes"`
		}
		if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
			return nil, err
		}
		items := raw.Values
		if len(items) == 0 && len(raw.IssueTypes) > 0 {
			items = raw.IssueTypes
		}
		out = append(out, items...)
		if raw.IsLast || len(items) == 0 {
			break
		}
		nextStart := startAt + len(items)
		if raw.Total > 0 && nextStart >= raw.Total {
			break
		}
		if raw.Total == 0 && len(items) < pageSize {
			break
		}
		startAt = nextStart
	}
	if out == nil {
		out = []IssueTypeMeta{}
	}
	return out, nil
}

// CreateMetaFields fetches paginated field creation metadata for projectKey and issueTypeID (Jira 9+ DC).
func (c *Client) CreateMetaFields(ctx context.Context, projectKey, issueTypeID string) ([]FieldMeta, error) {
	const pageSize = 50
	const maxPages = 100
	startAt := 0
	var out []FieldMeta

	for page := 0; page < maxPages; page++ {
		q := url.Values{}
		q.Set("startAt", strconv.Itoa(startAt))
		q.Set("maxResults", strconv.Itoa(pageSize))
		path := fmt.Sprintf("/rest/api/2/issue/createmeta/%s/issuetypes/%s?%s",
			url.PathEscape(projectKey), url.PathEscape(issueTypeID), q.Encode())

		var raw struct {
			StartAt    int            `json:"startAt"`
			MaxResults int            `json:"maxResults"`
			Total      int            `json:"total"`
			IsLast     bool           `json:"isLast"`
			Values     []rawFieldMeta `json:"values"`
		}
		if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
			return nil, err
		}
		for _, rf := range raw.Values {
			out = append(out, rf.toFieldMeta(""))
		}
		if raw.IsLast || len(raw.Values) == 0 {
			break
		}
		nextStart := startAt + len(raw.Values)
		if raw.Total > 0 && nextStart >= raw.Total {
			break
		}
		if raw.Total == 0 && len(raw.Values) < pageSize {
			break
		}
		startAt = nextStart
	}
	if out == nil {
		out = []FieldMeta{}
	}
	return out, nil
}

// GetEditMeta fetches editable field metadata for an existing issue (§11.3, §11.4).
func (c *Client) GetEditMeta(ctx context.Context, issueKey string) (map[string]FieldMeta, error) {
	path := fmt.Sprintf("/rest/api/2/issue/%s/editmeta", url.PathEscape(issueKey))
	var raw struct {
		Fields map[string]rawFieldMeta `json:"fields"`
	}
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]FieldMeta, len(raw.Fields))
	for fid, rf := range raw.Fields {
		fm := rf.toFieldMeta(fid)
		out[fm.ID] = fm
	}
	return out, nil
}

// SearchFields searches /rest/api/2/field by case-insensitive substring in name or id,
// ordering exact matches first (§11.3).
func (c *Client) SearchFields(ctx context.Context, query string, customOnly bool) ([]Field, error) {
	fields, err := c.GetFields(ctx)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(query)
	qLower := strings.ToLower(q)

	var matches []Field
	for _, f := range fields {
		if customOnly && !f.Custom {
			continue
		}
		if qLower != "" && !strings.Contains(strings.ToLower(f.Name), qLower) && !strings.Contains(strings.ToLower(f.ID), qLower) {
			continue
		}
		matches = append(matches, f)
	}

	isExact := func(f Field) bool {
		return q != "" && (strings.EqualFold(f.Name, q) || strings.EqualFold(f.ID, q))
	}
	slices.SortFunc(matches, func(a, b Field) int {
		ae, be := isExact(a), isExact(b)
		if ae != be {
			if ae {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if matches == nil {
		matches = []Field{}
	}
	return matches, nil
}

// ResolveIssueType finds an IssueTypeMeta in projectKey by ID or case-insensitive Name.
func (c *Client) ResolveIssueType(ctx context.Context, projectKey, typeSpec string) (*IssueTypeMeta, error) {
	types, err := c.CreateMetaIssueTypes(ctx, projectKey)
	if err != nil {
		return nil, err
	}
	spec := strings.TrimSpace(typeSpec)
	for i := range types {
		if strings.EqualFold(types[i].ID, spec) || strings.EqualFold(types[i].Name, spec) {
			t := types[i]
			return &t, nil
		}
	}
	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, t.Name)
	}
	hint := fmt.Sprintf("available issue types in %s: %s", projectKey, strings.Join(names, ", "))
	if len(names) == 0 {
		hint = fmt.Sprintf("run 'atlctl jira project meta %s' to list issue types", projectKey)
	}
	return nil, output.NewError(output.ExitNotFound, "unknown_issue_type",
		fmt.Sprintf("issue type %q not found in project %s", typeSpec, projectKey), hint)
}

// MatchFieldMeta looks up a field by exact ID or case-insensitive Name within a FieldMeta slice.
func MatchFieldMeta(fields []FieldMeta, spec string) (*FieldMeta, error) {
	spec = strings.TrimSpace(spec)
	for i := range fields {
		if strings.EqualFold(fields[i].ID, spec) {
			fm := fields[i]
			return &fm, nil
		}
	}
	var nameMatches []FieldMeta
	for _, f := range fields {
		if strings.EqualFold(f.Name, spec) {
			nameMatches = append(nameMatches, f)
		}
	}
	switch len(nameMatches) {
	case 0:
		return nil, output.NewError(output.ExitNotFound, "unknown_field",
			fmt.Sprintf("field %q not found in metadata", spec),
			"use 'atlctl jira field search' or 'atlctl jira project meta' to find exact field names or IDs")
	case 1:
		fm := nameMatches[0]
		return &fm, nil
	default:
		ids := make([]string, 0, len(nameMatches))
		for _, f := range nameMatches {
			ids = append(ids, f.ID)
		}
		slices.Sort(ids)
		return nil, output.NewError(output.ExitUsage, "ambiguous_field",
			fmt.Sprintf("field name %q matches multiple fields: %s", spec, strings.Join(ids, ", ")),
			"specify the field ID instead of the name")
	}
}

// GetFieldOptions resolves field metadata and allowed values from either editmeta (--issue)
// or createmeta (--project + --type) (§11.3).
func (c *Client) GetFieldOptions(ctx context.Context, fieldNameOrID, projectKey, issueType, issueKey string) (*FieldMeta, error) {
	if strings.TrimSpace(issueKey) != "" {
		editMap, err := c.GetEditMeta(ctx, issueKey)
		if err != nil {
			return nil, err
		}
		slice := make([]FieldMeta, 0, len(editMap))
		for _, fm := range editMap {
			slice = append(slice, fm)
		}
		return MatchFieldMeta(slice, fieldNameOrID)
	}
	if strings.TrimSpace(projectKey) == "" || strings.TrimSpace(issueType) == "" {
		return nil, output.NewError(output.ExitUsage, "invalid_usage",
			"specify either an issue key or both a project key and an issue type", "")
	}
	it, err := c.ResolveIssueType(ctx, projectKey, issueType)
	if err != nil {
		return nil, err
	}
	fields, err := c.CreateMetaFields(ctx, projectKey, it.ID)
	if err != nil {
		return nil, err
	}
	return MatchFieldMeta(fields, fieldNameOrID)
}

// GetLinkTypes fetches all configured Jira issue link types (§11.3).
func (c *Client) GetLinkTypes(ctx context.Context) ([]LinkType, error) {
	var raw struct {
		IssueLinkTypes []LinkType `json:"issueLinkTypes"`
	}
	if _, err := c.http.GetJSON(ctx, "/rest/api/2/issueLinkType", &raw); err != nil {
		return nil, err
	}
	if raw.IssueLinkTypes == nil {
		return []LinkType{}, nil
	}
	return raw.IssueLinkTypes, nil
}

// GetComponents fetches all components for a Jira project (§11.3).
func (c *Client) GetComponents(ctx context.Context, projectKey string) ([]Component, error) {
	path := fmt.Sprintf("/rest/api/2/project/%s/components", url.PathEscape(projectKey))
	var raw []struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Lead        *rawUser `json:"lead"`
	}
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	out := make([]Component, 0, len(raw))
	for _, rc := range raw {
		out = append(out, Component{
			ID:          rc.ID,
			Name:        rc.Name,
			Description: rc.Description,
			Lead:        rc.Lead.toUser(),
		})
	}
	return out, nil
}

// SearchUsers searches Jira DC users using the Data Center `username=` query parameter (never `query=`) (§11.3).
func (c *Client) SearchUsers(ctx context.Context, query, projectKey, issueKey string) ([]User, error) {
	q := url.Values{}
	q.Set("username", query)

	endpoint := "/rest/api/2/user/search"
	if strings.TrimSpace(issueKey) != "" {
		endpoint = "/rest/api/2/user/assignable/search"
		q.Set("issueKey", strings.TrimSpace(issueKey))
	} else if strings.TrimSpace(projectKey) != "" {
		endpoint = "/rest/api/2/user/assignable/search"
		q.Set("project", strings.TrimSpace(projectKey))
	}

	var raw []rawUser
	if _, err := c.http.GetJSON(ctx, endpoint+"?"+q.Encode(), &raw); err != nil {
		return nil, err
	}
	out := make([]User, 0, len(raw))
	for i := range raw {
		if u := raw[i].toUser(); u != nil {
			out = append(out, *u)
		}
	}
	return out, nil
}
