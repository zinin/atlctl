package confluence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zinin/atlctl/internal/attach"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

const (
	defaultMovePollInterval = 1 * time.Second
	defaultMovePollTimeout  = 30 * time.Second
)

// GetVersions fetches version history via Data Center's /rest/experimental/content/{id}/version (§11.5).
func (c *Client) GetVersions(ctx context.Context, pageID string, limit int) ([]VersionEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	out := []VersionEntry{}
	start := 0
	for len(out) < limit {
		want := 50
		if rem := limit - len(out); rem < want {
			want = rem
		}
		q := url.Values{}
		q.Set("limit", strconv.Itoa(want))
		q.Set("start", strconv.Itoa(start))
		path := fmt.Sprintf("/rest/experimental/content/%s/version?%s", url.PathEscape(pageID), q.Encode())

		var raw struct {
			Results []struct {
				Number    int      `json:"number"`
				When      string   `json:"when"`
				By        *rawUser `json:"by"`
				Message   string   `json:"message"`
				MinorEdit bool     `json:"minorEdit"`
			} `json:"results"`
		}
		if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
			return nil, err
		}
		for _, r := range raw.Results {
			out = append(out, VersionEntry{
				Number:    r.Number,
				When:      normalizeRFC3339(r.When),
				By:        r.By.toUser(),
				Message:   r.Message,
				MinorEdit: r.MinorEdit,
			})
			if len(out) >= limit {
				break
			}
		}
		if len(raw.Results) < want {
			break
		}
		start += len(raw.Results)
	}
	return out, nil
}

// FindDuplicateTitle checks for an existing page with the same title (case-insensitive)
// in spaceKey, excluding excludePageID (§10.4).
func (c *Client) FindDuplicateTitle(ctx context.Context, spaceKey, title, excludePageID string) (*Page, error) {
	spaceKey = strings.TrimSpace(spaceKey)
	title = strings.TrimSpace(title)
	if spaceKey == "" || title == "" {
		return nil, nil
	}

	// 1. Direct exact-title lookup.
	q := url.Values{}
	q.Set("spaceKey", spaceKey)
	q.Set("title", title)
	q.Set("type", "page")
	q.Set("expand", "space,version")
	var exact struct {
		Results []rawContent `json:"results"`
	}
	if _, err := c.http.GetJSON(ctx, "/rest/api/content?"+q.Encode(), &exact); err != nil {
		return nil, err
	}
	for i := range exact.Results {
		if exact.Results[i].ID != excludePageID && strings.EqualFold(strings.TrimSpace(exact.Results[i].Title), title) {
			return c.parsePage(&exact.Results[i]), nil
		}
	}

	// 2. Case-insensitive CQL fallback (Confluence DC title= can be case-sensitive).
	sr, err := c.Search(ctx, SearchOptions{
		Title: title,
		Space: spaceKey,
		Type:  "page",
		Limit: 50,
	})
	if err != nil {
		return nil, err
	}
	for _, it := range sr.Results {
		if it.ID != "" && it.ID != excludePageID && strings.EqualFold(strings.TrimSpace(it.Title), title) {
			return &Page{
				ID:    it.ID,
				Title: it.Title,
				URL:   it.URL,
				Space: Space{Key: spaceKey},
			}, nil
		}
	}
	return nil, nil
}

// CreatePage creates a new Confluence page in spaceKey with optional parentID (§11.6).
func (c *Client) CreatePage(ctx context.Context, spaceKey, parentID, title, storageBody string) (*Page, error) {
	payload := map[string]any{
		"type":  "page",
		"title": title,
		"space": map[string]string{"key": spaceKey},
		"body": map[string]any{
			"storage": map[string]string{
				"value":          storageBody,
				"representation": "storage",
			},
		},
	}
	if strings.TrimSpace(parentID) != "" {
		payload["ancestors"] = []map[string]string{{"id": strings.TrimSpace(parentID)}}
	}
	var raw rawContent
	if _, err := c.http.PostJSON(ctx, "/rest/api/content", payload, &raw); err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response", "Confluence returned no page ID when creating page", "")
	}
	return c.parsePage(&raw), nil
}

// UpdatePage publishes nextVersion of pageID without modifying ancestors (§11.6).
func (c *Client) UpdatePage(ctx context.Context, pageID, spaceKey, title string, nextVersion int, message string, minor bool, storageBody string) (*Page, error) {
	verObj := map[string]any{
		"number":    nextVersion,
		"minorEdit": minor,
	}
	if message != "" {
		verObj["message"] = message
	}
	payload := map[string]any{
		"id":      pageID,
		"type":    "page",
		"title":   title,
		"space":   map[string]string{"key": spaceKey},
		"version": verObj,
		"body": map[string]any{
			"storage": map[string]string{
				"value":          storageBody,
				"representation": "storage",
			},
		},
	}
	path := fmt.Sprintf("/rest/api/content/%s", url.PathEscape(pageID))
	var raw rawContent
	if _, err := c.http.PutJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response", "Confluence returned no page data after update", "")
	}
	return c.parsePage(&raw), nil
}

// MovePage moves pageID via POST /pages/movepage.action and polls GET /rest/api/content/{id}
// until space and immediate parent match (up to pollTimeout; ExitNetwork 7 on timeout) (§11.6).
// Never retries movepage.action automatically.
func (c *Client) MovePage(ctx context.Context, pageID, targetSpaceKey, targetID, expectedParentID, position string, pollInterval, pollTimeout time.Duration) (*Page, error) {
	if position == "" {
		position = "append"
	}
	if pollInterval <= 0 {
		pollInterval = defaultMovePollInterval
	}
	if pollTimeout <= 0 {
		pollTimeout = defaultMovePollTimeout
	}

	form := url.Values{}
	form.Set("pageId", pageID)
	form.Set("spaceKey", targetSpaceKey)
	form.Set("targetId", targetID)
	form.Set("position", position)

	_, _, _, err := c.http.PostForm(ctx, "/pages/movepage.action", form, map[string]string{
		"X-Atlassian-Token": "no-check",
	})
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(pollTimeout)
	pollCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	unconfirmedErr := func(lastErr error) error {
		if lastErr != nil {
			return output.NewError(output.ExitNetwork, "move_unconfirmed",
				fmt.Sprintf("move requested but not confirmed (last poll error: %v); re-read the page before retrying", lastErr), "")
		}
		return output.NewError(output.ExitNetwork, "move_unconfirmed",
			"move requested but not confirmed; re-read the page before retrying", "")
	}

	pollPath := fmt.Sprintf("/rest/api/content/%s?expand=ancestors,space,version", url.PathEscape(pageID))
	var lastPollErr error
	for {
		var raw rawContent
		if _, gerr := c.http.GetJSON(pollCtx, pollPath, &raw); gerr == nil {
			lastPollErr = nil
			p := c.parsePage(&raw)
			if moveConfirmed(p, targetSpaceKey, expectedParentID) {
				return p, nil
			}
		} else {
			if ctx.Err() != nil {
				return nil, output.WrapError(output.ExitNetwork, "move_cancelled",
					"move requested but polling was cancelled; re-read the page before retrying", "", ctx.Err())
			}
			if pollCtx.Err() != nil {
				return nil, unconfirmedErr(lastPollErr)
			}
			lastPollErr = gerr
		}
		if ctx.Err() != nil {
			return nil, output.WrapError(output.ExitNetwork, "move_cancelled",
				"move requested but polling was cancelled; re-read the page before retrying", "", ctx.Err())
		}
		if pollCtx.Err() != nil || !time.Now().Before(deadline) {
			return nil, unconfirmedErr(lastPollErr)
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return nil, output.WrapError(output.ExitNetwork, "move_cancelled",
					"move requested but polling was cancelled; re-read the page before retrying", "", ctx.Err())
			}
			return nil, unconfirmedErr(lastPollErr)
		case <-timer.C:
		}
	}
}

func moveConfirmed(p *Page, targetSpaceKey, expectedParentID string) bool {
	if p == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(p.Space.Key), strings.TrimSpace(targetSpaceKey)) {
		return false
	}
	expParent := strings.TrimSpace(expectedParentID)
	if expParent == "" {
		return p.Parent == nil
	}
	return p.Parent != nil && p.Parent.ID == expParent
}

// MovePageViaAncestors is the §11.6 / §20.1 fallback that moves a page via PUT /rest/api/content/{id}
// with updated ancestors and space while keeping the existing body unchanged (version +1).
func (c *Client) MovePageViaAncestors(ctx context.Context, page *Page, targetSpaceKey, targetParentID string) (*Page, error) {
	if page == nil {
		return nil, output.NewError(output.ExitError, "invalid_page", "page is nil", "")
	}
	ancestors := []map[string]string{}
	if strings.TrimSpace(targetParentID) != "" {
		ancestors = append(ancestors, map[string]string{"id": strings.TrimSpace(targetParentID)})
	}
	payload := map[string]any{
		"id":        page.ID,
		"type":      "page",
		"title":     page.Title,
		"space":     map[string]string{"key": targetSpaceKey},
		"ancestors": ancestors,
		"version": map[string]any{
			"number":    page.Version.Number + 1,
			"minorEdit": true,
		},
		"body": map[string]any{
			"storage": map[string]string{
				"value":          page.StorageBody,
				"representation": "storage",
			},
		},
	}
	path := fmt.Sprintf("/rest/api/content/%s", url.PathEscape(page.ID))
	var raw rawContent
	if _, err := c.http.PutJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	return c.parsePage(&raw), nil
}

// DeletePage moves pageID to the Confluence space trash via DELETE /rest/api/content/{id} (§11.6).
func (c *Client) DeletePage(ctx context.Context, pageID string) error {
	path := fmt.Sprintf("/rest/api/content/%s", url.PathEscape(pageID))
	_, err := c.http.Delete(ctx, path)
	return err
}

// AddComment posts a comment (or threaded reply when replyToID != "") onto pageID (§11.6).
func (c *Client) AddComment(ctx context.Context, pageID, replyToID, storageBody string) (*Comment, error) {
	payload := map[string]any{
		"type": "comment",
		"container": map[string]string{
			"id":   pageID,
			"type": "page",
		},
		"body": map[string]any{
			"storage": map[string]string{
				"value":          storageBody,
				"representation": "storage",
			},
		},
	}
	if strings.TrimSpace(replyToID) != "" {
		payload["ancestors"] = []map[string]string{{"id": strings.TrimSpace(replyToID)}}
	}
	var raw struct {
		ID      string `json:"id"`
		History struct {
			CreatedDate string   `json:"createdDate"`
			CreatedBy   *rawUser `json:"createdBy"`
		} `json:"history"`
		Version struct {
			When string   `json:"when"`
			By   *rawUser `json:"by"`
		} `json:"version"`
		Body struct {
			Storage struct {
				Value string `json:"value"`
			} `json:"storage"`
		} `json:"body"`
	}
	if _, err := c.http.PostJSON(ctx, "/rest/api/content", payload, &raw); err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response", "Confluence returned no comment ID", "")
	}
	author := raw.History.CreatedBy.toUser()
	if author == nil {
		author = raw.Version.By.toUser()
	}
	created := raw.History.CreatedDate
	if created == "" {
		created = raw.Version.When
	}
	return &Comment{
		ID:          raw.ID,
		Author:      author,
		Created:     normalizeRFC3339(created),
		Location:    "footer",
		ParentID:    strings.TrimSpace(replyToID),
		StorageBody: raw.Body.Storage.Value,
	}, nil
}

// GetCommentByID fetches a single Confluence comment and its container page ID for owner checks (§11.6).
func (c *Client) GetCommentByID(ctx context.Context, commentID string) (*Comment, string, error) {
	path := fmt.Sprintf("/rest/api/content/%s?expand=history,container,version,body.storage,extensions,ancestors", url.PathEscape(commentID))
	var raw struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		Container struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"container"`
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
	}
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, "", err
	}
	if raw.Type != "" && raw.Type != "comment" {
		return nil, "", output.NewError(output.ExitUsage, "not_a_comment",
			fmt.Sprintf("content %s has type %q, expected comment", commentID, raw.Type), "")
	}
	author := raw.History.CreatedBy.toUser()
	created := raw.History.CreatedDate
	if created == "" {
		created = raw.Version.When
	}
	loc := strings.ToLower(strings.TrimSpace(raw.Extensions.Location))
	if loc == "" {
		loc = "footer"
	}
	parentID := ""
	for i := len(raw.Ancestors) - 1; i >= 0; i-- {
		if raw.Ancestors[i].Type == "comment" {
			parentID = raw.Ancestors[i].ID
			break
		}
	}
	return &Comment{
		ID:          raw.ID,
		Author:      author,
		Created:     normalizeRFC3339(created),
		Location:    loc,
		ParentID:    parentID,
		StorageBody: raw.Body.Storage.Value,
	}, raw.Container.ID, nil
}

// DeleteComment deletes a Confluence comment by ID (§11.6).
func (c *Client) DeleteComment(ctx context.Context, commentID string) error {
	path := fmt.Sprintf("/rest/api/content/%s", url.PathEscape(commentID))
	_, err := c.http.Delete(ctx, path)
	return err
}

// AddLabels adds one or more global labels to pageID (§11.6).
func (c *Client) AddLabels(ctx context.Context, pageID string, labels []string) error {
	payload := make([]map[string]string, 0, len(labels))
	for _, l := range labels {
		payload = append(payload, map[string]string{"prefix": "global", "name": l})
	}
	path := fmt.Sprintf("/rest/api/content/%s/label", url.PathEscape(pageID))
	_, err := c.http.PostJSON(ctx, path, payload, nil)
	return err
}

// RemoveLabel deletes a label from pageID via DELETE /rest/api/content/{id}/label?name=L (§11.6, §20.2).
func (c *Client) RemoveLabel(ctx context.Context, pageID, label string) error {
	path := fmt.Sprintf("/rest/api/content/%s/label?name=%s", url.PathEscape(pageID), url.QueryEscape(label))
	_, err := c.http.Delete(ctx, path)
	return err
}

type rawAttachment struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Version struct {
		Number int      `json:"number"`
		When   string   `json:"when"`
		By     *rawUser `json:"by"`
	} `json:"version"`
	History struct {
		CreatedDate string   `json:"createdDate"`
		CreatedBy   *rawUser `json:"createdBy"`
	} `json:"history"`
	Extensions struct {
		MediaType string `json:"mediaType"`
		FileSize  int64  `json:"fileSize"`
	} `json:"extensions"`
	Links struct {
		Download string `json:"download"`
	} `json:"_links"`
}

func (c *Client) parseRawAttachment(pageID string, r rawAttachment) *Attachment {
	dl := ""
	if r.Links.Download != "" {
		if abs, err := c.http.RewriteToBase(r.Links.Download); err == nil {
			dl = abs
		}
	}
	author := r.Version.By.toUser()
	if author == nil {
		author = r.History.CreatedBy.toUser()
	}
	when := r.Version.When
	if when == "" {
		when = r.History.CreatedDate
	}
	mimeType := r.Extensions.MediaType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return &Attachment{
		ID:          r.ID,
		Filename:    r.Title,
		Size:        r.Extensions.FileSize,
		MIMEType:    mimeType,
		Created:     normalizeRFC3339(when),
		Author:      author,
		Creator:     r.History.CreatedBy.toUser(),
		Version:     r.Version.Number,
		PageID:      pageID,
		DownloadURL: dl,
	}
}

// UploadAttachment uploads a file to pageID (or publishes a new version to replaceID/data when replaceID != "")
// with X-Atlassian-Token: nocheck, minorEdit=true, and explicit per-part Content-Type (§11.6).
func (c *Client) UploadAttachment(ctx context.Context, pageID string, file UploadFile, comment string, replaceID string) (*Attachment, error) {
	fi, err := os.Stat(file.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, output.WrapError(output.ExitUsage, "file_not_found", fmt.Sprintf("file not found: %s", file.Path), "", err)
		}
		return nil, output.WrapError(output.ExitError, "file_stat_error", fmt.Sprintf("stat %s: %v", file.Path, err), "", err)
	}
	if fi.IsDir() {
		return nil, output.NewError(output.ExitUsage, "directory_not_allowed",
			fmt.Sprintf("cannot upload directory %s; specify individual files", file.Path), "")
	}
	if !fi.Mode().IsRegular() {
		return nil, output.NewError(output.ExitUsage, "non_regular_file",
			fmt.Sprintf("cannot upload non-regular file %s", file.Path), "")
	}

	f, err := os.Open(file.Path)
	if err != nil {
		return nil, output.WrapError(output.ExitError, "file_open_error", fmt.Sprintf("open %s: %v", file.Path, err), "", err)
	}
	defer func() { _ = f.Close() }()

	name := file.Name
	if name == "" {
		name = filepath.Base(file.Path)
	}
	ct := strings.TrimSpace(file.ContentType)
	if ct == "" {
		ct = attach.DetectMIME(name)
	}

	fields := map[string]string{"minorEdit": "true"}
	if comment != "" {
		fields["comment"] = comment
	}
	parts := []httpx.MultipartFile{{
		FieldName:   "file",
		FileName:    name,
		ContentType: ct,
		Reader:      f,
	}}

	var path string
	if strings.TrimSpace(replaceID) != "" {
		path = fmt.Sprintf("/rest/api/content/%s/child/attachment/%s/data", url.PathEscape(pageID), url.PathEscape(replaceID))
	} else {
		path = fmt.Sprintf("/rest/api/content/%s/child/attachment", url.PathEscape(pageID))
	}

	var rawMsg json.RawMessage
	if _, err := c.http.PostMultipart(ctx, path, parts, fields, map[string]string{"X-Atlassian-Token": "nocheck"}, &rawMsg); err != nil {
		return nil, err
	}

	// Confluence returns {"results":[...]} on create and a single object on /data replace.
	var wrapped struct {
		Results []rawAttachment `json:"results"`
	}
	if err := json.Unmarshal(rawMsg, &wrapped); err == nil && len(wrapped.Results) > 0 && strings.TrimSpace(wrapped.Results[0].ID) != "" {
		return c.parseRawAttachment(pageID, wrapped.Results[0]), nil
	}
	var single rawAttachment
	if err := json.Unmarshal(rawMsg, &single); err == nil && strings.TrimSpace(single.ID) != "" {
		return c.parseRawAttachment(pageID, single), nil
	}
	return nil, output.NewError(output.ExitError, "invalid_response", "Confluence returned no attachment metadata after upload", "")
}

// DeleteAttachment deletes attachmentID and re-lists pageID's attachments to detect silent
// server-side 403/permission swallows (§10.4, upstream mcp-atlassian #1729).
func (c *Client) DeleteAttachment(ctx context.Context, pageID, attachmentID string) error {
	path := fmt.Sprintf("/rest/api/content/%s", url.PathEscape(attachmentID))
	if _, err := c.http.Delete(ctx, path); err != nil {
		return err
	}
	remaining, err := c.GetAttachments(ctx, pageID)
	if err != nil {
		return err
	}
	for _, att := range remaining {
		if att.ID == attachmentID {
			return output.NewError(output.ExitError, "attachment_still_present",
				fmt.Sprintf("attachment %s still appears on page %s after DELETE (permission denied silently?)", attachmentID, pageID), "")
		}
	}
	return nil
}
