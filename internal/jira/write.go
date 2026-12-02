package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zinin/atlctl/internal/attach"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

// Visibility restricts who can view a Jira comment ("role:NAME" or "group:NAME").
type Visibility = CommentVisibility

// UploadFile describes one local file to attach to a Jira issue.
type UploadFile struct {
	Path        string
	Name        string
	ContentType string
}

// ParseVisibility parses "role:NAME" or "group:NAME" into a *Visibility (§11.4).
func ParseVisibility(raw string) (*Visibility, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	kind, val, ok := strings.Cut(trimmed, ":")
	kind = strings.ToLower(strings.TrimSpace(kind))
	val = strings.TrimSpace(val)
	if !ok || (kind != "role" && kind != "group") || val == "" {
		return nil, output.NewError(output.ExitUsage, "invalid_visibility",
			fmt.Sprintf("invalid visibility %q (expected role:NAME or group:NAME)", raw), "")
	}
	return &Visibility{Type: kind, Value: val}, nil
}

// CoerceFieldValue converts a CLI string value into the JSON structure expected by
// Jira DC REST v2 according to meta.Schema (§11.4).
func CoerceFieldValue(meta FieldMeta, raw string) (any, error) {
	t := strings.ToLower(strings.TrimSpace(meta.Schema.Type))
	switch t {
	case "", "string", "any":
		return raw, nil
	case "date", "datetime":
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, nil
		}
		return trimmed, nil
	case "number":
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, nil
		}
		n, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, output.WrapError(output.ExitUsage, "invalid_field_value",
				fmt.Sprintf("field %q expects a number, got %q", fieldDisplayName(meta), raw), "", err)
		}
		return n, nil
	case "user":
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, nil
		}
		return map[string]string{"name": trimmed}, nil
	case "option":
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, nil
		}
		return map[string]string{"value": canonicalAllowed(meta.AllowedValues, trimmed, true)}, nil
	case "priority", "resolution", "issuetype", "version", "component", "securitylevel", "group":
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, nil
		}
		return map[string]string{"name": canonicalAllowed(meta.AllowedValues, trimmed, false)}, nil
	case "project":
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, nil
		}
		return map[string]string{"key": trimmed}, nil
	case "object":
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, nil
		}
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var parsed any
			if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
				return parsed, nil
			}
		}
		return map[string]string{"name": trimmed}, nil
	case "array":
		return coerceArrayField(meta, raw)
	default:
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var parsed any
			if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
				return parsed, nil
			}
		}
		return raw, nil
	}
}

func coerceArrayField(meta FieldMeta, raw string) (any, error) {
	items := splitCommaList(raw)
	itemType := strings.ToLower(strings.TrimSpace(meta.Schema.Items))
	switch itemType {
	case "option":
		out := make([]map[string]string, 0, len(items))
		for _, it := range items {
			out = append(out, map[string]string{"value": canonicalAllowed(meta.AllowedValues, it, true)})
		}
		return out, nil
	case "user":
		out := make([]map[string]string, 0, len(items))
		for _, it := range items {
			out = append(out, map[string]string{"name": it})
		}
		return out, nil
	case "component", "version", "priority", "group", "resolution":
		out := make([]map[string]string, 0, len(items))
		for _, it := range items {
			out = append(out, map[string]string{"name": canonicalAllowed(meta.AllowedValues, it, false)})
		}
		return out, nil
	case "number":
		out := make([]float64, 0, len(items))
		for _, it := range items {
			n, err := strconv.ParseFloat(it, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return nil, output.WrapError(output.ExitUsage, "invalid_field_value",
					fmt.Sprintf("field %q expects numeric items, got %q", fieldDisplayName(meta), it), "", err)
			}
			out = append(out, n)
		}
		return out, nil
	default:
		return items, nil
	}
}

func canonicalAllowed(allowed []AllowedValue, raw string, preferValue bool) string {
	for _, av := range allowed {
		if preferValue && av.Value != "" && strings.EqualFold(av.Value, raw) {
			return av.Value
		}
		if !preferValue && av.Name != "" && strings.EqualFold(av.Name, raw) {
			return av.Name
		}
		if av.Value != "" && strings.EqualFold(av.Value, raw) {
			return av.Value
		}
		if av.Name != "" && strings.EqualFold(av.Name, raw) {
			return av.Name
		}
	}
	return raw
}

func fieldDisplayName(meta FieldMeta) string {
	if meta.Name != "" {
		return meta.Name
	}
	return meta.ID
}

func splitCommaList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// AddComment posts a new Jira wiki-markup comment to issueKey (§11.4).
func (c *Client) AddComment(ctx context.Context, issueKey, body string, vis *Visibility) (*Comment, error) {
	payload := map[string]any{"body": body}
	if vis != nil {
		payload["visibility"] = vis
	}
	path := fmt.Sprintf("/rest/api/2/issue/%s/comment", url.PathEscape(issueKey))
	var raw rawComment
	if _, err := c.http.PostJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	cm := raw.toComment()
	if strings.TrimSpace(cm.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response",
			"Jira did not return the created comment id; check the issue before retrying", "")
	}
	return &cm, nil
}

// EditComment replaces the body of an existing Jira comment (§11.4).
func (c *Client) EditComment(ctx context.Context, issueKey, commentID, body string, vis *Visibility) (*Comment, error) {
	payload := map[string]any{"body": body}
	if vis != nil {
		payload["visibility"] = vis
	}
	path := fmt.Sprintf("/rest/api/2/issue/%s/comment/%s", url.PathEscape(issueKey), url.PathEscape(commentID))
	var raw rawComment
	if _, err := c.http.PutJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	cm := raw.toComment()
	if strings.TrimSpace(cm.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response",
			"Jira did not return the updated comment id; check the issue before retrying", "")
	}
	return &cm, nil
}

// DeleteComment deletes an existing Jira comment (§11.4).
func (c *Client) DeleteComment(ctx context.Context, issueKey, commentID string) error {
	path := fmt.Sprintf("/rest/api/2/issue/%s/comment/%s", url.PathEscape(issueKey), url.PathEscape(commentID))
	_, err := c.http.Delete(ctx, path)
	return err
}

// CreateIssue creates a Jira issue and returns its generated key and ID (§11.4).
func (c *Client) CreateIssue(ctx context.Context, fields map[string]any) (string, string, error) {
	var raw struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if _, err := c.http.PostJSON(ctx, "/rest/api/2/issue", map[string]any{"fields": fields}, &raw); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(raw.Key) == "" || strings.TrimSpace(raw.ID) == "" {
		return "", "", output.NewError(output.ExitError, "invalid_response",
			"Jira did not return the created issue key and id; check the project before retrying", "")
	}
	return raw.Key, raw.ID, nil
}

// UpdateIssue updates fields and/or update operations on an existing Jira issue (§11.4).
func (c *Client) UpdateIssue(ctx context.Context, issueKey string, fields map[string]any, update map[string]any) error {
	if len(fields) == 0 && len(update) == 0 {
		return output.NewError(output.ExitUsage, "no_changes", "nothing to update", "")
	}
	payload := map[string]any{}
	if len(fields) > 0 {
		payload["fields"] = fields
	}
	if len(update) > 0 {
		payload["update"] = update
	}
	path := fmt.Sprintf("/rest/api/2/issue/%s", url.PathEscape(issueKey))
	_, err := c.http.PutJSON(ctx, path, payload, nil)
	return err
}

// DeleteIssue deletes a Jira issue with the deleteSubtasks query parameter (§11.4).
func (c *Client) DeleteIssue(ctx context.Context, issueKey string, deleteSubtasks bool) error {
	path := fmt.Sprintf("/rest/api/2/issue/%s?deleteSubtasks=%t", url.PathEscape(issueKey), deleteSubtasks)
	_, err := c.http.Delete(ctx, path)
	return err
}

// DoTransition executes a Jira workflow transition with optional fields and comment (§11.4).
func (c *Client) DoTransition(ctx context.Context, issueKey, transitionID string, fields map[string]any, comment string) error {
	payload := map[string]any{
		"transition": map[string]string{"id": transitionID},
	}
	if len(fields) > 0 {
		payload["fields"] = fields
	}
	if comment != "" {
		payload["update"] = map[string]any{
			"comment": []map[string]any{
				{"add": map[string]string{"body": comment}},
			},
		}
	}
	path := fmt.Sprintf("/rest/api/2/issue/%s/transitions", url.PathEscape(issueKey))
	_, err := c.http.PostJSON(ctx, path, payload, nil)
	return err
}

// CreateLink creates a Jira issue link via POST /rest/api/2/issueLink (§11.4).
// In Jira DC REST v2, inwardIssue=FROM and outwardIssue=TO yields "FROM <outward-phrase> TO" on FROM (§20.3).
func (c *Client) CreateLink(ctx context.Context, typeName, inwardKey, outwardKey, comment string) error {
	payload := map[string]any{
		"type":         map[string]string{"name": typeName},
		"inwardIssue":  map[string]string{"key": inwardKey},
		"outwardIssue": map[string]string{"key": outwardKey},
	}
	if comment != "" {
		payload["comment"] = map[string]string{"body": comment}
	}
	_, err := c.http.PostJSON(ctx, "/rest/api/2/issueLink", payload, nil)
	return err
}

// UploadAttachments uploads one or more local files to a Jira issue using multipart/form-data
// with explicit per-part Content-Type and X-Atlassian-Token: no-check (§11.4).
func (c *Client) UploadAttachments(ctx context.Context, issueKey string, files []UploadFile) ([]Attachment, error) {
	if len(files) == 0 {
		return nil, output.NewError(output.ExitUsage, "no_files", "at least one file path is required", "")
	}

	parts := make([]httpx.MultipartFile, 0, len(files))
	opened := make([]*os.File, 0, len(files))
	defer func() {
		for _, f := range opened {
			_ = f.Close()
		}
	}()

	for _, uf := range files {
		fi, err := os.Stat(uf.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, output.WrapError(output.ExitUsage, "file_not_found", fmt.Sprintf("file not found: %s", uf.Path), "", err)
			}
			return nil, output.WrapError(output.ExitError, "file_stat_error", fmt.Sprintf("stat %s: %v", uf.Path, err), "", err)
		}
		if fi.IsDir() {
			return nil, output.NewError(output.ExitUsage, "directory_not_allowed",
				fmt.Sprintf("cannot upload directory %s; specify individual files", uf.Path), "")
		}
		if !fi.Mode().IsRegular() {
			return nil, output.NewError(output.ExitUsage, "not_regular_file",
				fmt.Sprintf("cannot upload %s: not a regular file", uf.Path), "")
		}
		f, err := os.Open(uf.Path)
		if err != nil {
			return nil, output.WrapError(output.ExitError, "file_open_error", fmt.Sprintf("open %s: %v", uf.Path, err), "", err)
		}
		opened = append(opened, f)

		name := strings.TrimSpace(uf.Name)
		if name == "" {
			name = strings.TrimSpace(filepath.Base(uf.Path))
		}
		ct := strings.TrimSpace(uf.ContentType)
		if ct == "" {
			ct = attach.DetectMIME(name)
		}
		parts = append(parts, httpx.MultipartFile{
			FieldName:   "file",
			FileName:    name,
			ContentType: ct,
			Reader:      f,
		})
	}

	path := fmt.Sprintf("/rest/api/2/issue/%s/attachments", url.PathEscape(issueKey))
	var raw []any
	_, err := c.http.PostMultipart(ctx, path, parts, nil, map[string]string{"X-Atlassian-Token": "no-check"}, &raw)
	if err != nil {
		return nil, err
	}
	return c.parseAttachments(raw), nil
}

// DeleteAttachment deletes a Jira attachment by ID and requires HTTP 204 No Content (§11.4).
func (c *Client) DeleteAttachment(ctx context.Context, attachmentID string) error {
	path := fmt.Sprintf("/rest/api/2/attachment/%s", url.PathEscape(attachmentID))
	status, err := c.http.Delete(ctx, path)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return output.NewError(output.ExitError, "unexpected_status",
			fmt.Sprintf("expected HTTP 204 deleting attachment %s, got %d", attachmentID, status), "")
	}
	return nil
}
