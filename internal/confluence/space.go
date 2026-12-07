package confluence

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/zinin/atlctl/internal/output"
)

var (
	newSpaceKeyRe         = regexp.MustCompile(`^[A-Za-z0-9]{1,255}$`)
	expandableContentIDRe = regexp.MustCompile(`/content/([0-9]+)$`)
)

// ListSpacesOptions configures GET /rest/api/space.
type ListSpacesOptions struct {
	Type   string
	Status string
	Limit  int
	All    bool
}

// ValidateNewSpaceKey validates a Confluence Data Center global space key for creation
// (1..255 ASCII letters or digits, preserving case).
func ValidateNewSpaceKey(key string) error {
	if !newSpaceKeyRe.MatchString(key) {
		return output.NewError(
			output.ExitUsage,
			"invalid_space_key",
			fmt.Sprintf("invalid space key %q: must be 1..255 ASCII letters or digits (A-Z, a-z, 0-9)", key),
			"use only ASCII letters and digits without spaces or symbols (e.g. DEV or ds)",
		)
	}
	return nil
}

// ListSpaces lists Confluence spaces via GET /rest/api/space with pagination.
// The second return value is true when pagination stopped at limit/cap and more spaces exist.
func (c *Client) ListSpaces(ctx context.Context, opts ListSpacesOptions) ([]SpaceSummary, bool, error) {
	maxItems := opts.Limit
	if opts.All {
		maxItems = maxAllSpaces
	} else if maxItems <= 0 {
		maxItems = defaultSpacePage
	}
	pageSize := c.spacesPageSize
	if pageSize <= 0 || pageSize > defaultSpacePage {
		pageSize = defaultSpacePage
	}

	out := []SpaceSummary{}
	start := 0
	lastHadNext := false
	trimmedMidPage := false
	for len(out) < maxItems {
		want := pageSize
		if rem := maxItems - len(out); rem < want {
			want = rem
		}
		q := url.Values{}
		q.Set("limit", strconv.Itoa(want))
		q.Set("start", strconv.Itoa(start))
		q.Set("expand", spaceListExpand)
		if t := strings.TrimSpace(opts.Type); t != "" {
			q.Set("type", t)
		}
		if s := strings.TrimSpace(opts.Status); s != "" {
			q.Set("status", s)
		}
		path := "/rest/api/space?" + q.Encode()

		var page struct {
			Results []rawSpace `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		if _, err := c.http.GetJSON(ctx, path, &page); err != nil {
			return nil, false, err
		}
		if len(page.Results) == 0 {
			lastHadNext = false
			break
		}
		lastHadNext = strings.TrimSpace(page.Links.Next) != ""
		for i := range page.Results {
			out = append(out, c.parseRawSpaceSummary(&page.Results[i]))
			if len(out) >= maxItems {
				if i+1 < len(page.Results) {
					trimmedMidPage = true
				}
				break
			}
		}
		if len(page.Results) < want && !lastHadNext {
			break
		}
		start += len(page.Results)
	}
	more := len(out) >= maxItems && (lastHadNext || trimmedMidPage)
	return out, more, nil
}

// GetSpace fetches a Confluence space by key (including personal spaces such as ~jdoe).
func (c *Client) GetSpace(ctx context.Context, spaceKey string) (*SpaceDetails, error) {
	q := url.Values{}
	q.Set("expand", spaceGetExpand)
	path := fmt.Sprintf("/rest/api/space/%s?%s", url.PathEscape(spaceKey), q.Encode())
	var raw rawSpace
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.Key) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response", "Confluence returned no space key when reading space", "")
	}
	return c.parseRawSpaceDetails(&raw), nil
}

// CreateSpace creates a public (POST /rest/api/space) or private (POST /rest/api/space/_private)
// Confluence space. If the create response does not include an expanded homepage, it performs a
// best-effort follow-up GetSpace so callers receive homepage.id and homepage.title when available.
func (c *Client) CreateSpace(ctx context.Context, key, name, description string, private bool) (*SpaceDetails, error) {
	path := "/rest/api/space"
	if private {
		path = "/rest/api/space/_private"
	}
	payload := map[string]any{
		"key":  key,
		"name": name,
		"description": map[string]any{
			"plain": map[string]string{
				"value":          description,
				"representation": "plain",
			},
		},
	}
	var raw rawSpace
	if _, err := c.http.PostJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.Key) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response", "Confluence returned no space key when creating space", "")
	}
	parsed := c.parseRawSpaceDetails(&raw)
	if parsed.Homepage == nil || parsed.Homepage.ID == "" || parsed.Homepage.Title == "" {
		if enriched, err := c.GetSpace(ctx, parsed.Key); err == nil && enriched != nil {
			if enriched.Homepage == nil && parsed.Homepage != nil {
				enriched.Homepage = parsed.Homepage
			}
			return enriched, nil
		}
	}
	return parsed, nil
}

// UpdateSpace updates a Confluence space's metadata via PUT /rest/api/space/{key}.
// description.plain is always sent (never null) to preserve or explicitly clear the description.
// homepage is included in the request body only when homepageID is non-empty.
func (c *Client) UpdateSpace(ctx context.Context, key, name, description, homepageID string) (*SpaceDetails, error) {
	payload := map[string]any{
		"key":  key,
		"name": name,
		"description": map[string]any{
			"plain": map[string]string{
				"value":          description,
				"representation": "plain",
			},
		},
	}
	if hpID := strings.TrimSpace(homepageID); hpID != "" {
		payload["homepage"] = map[string]string{"id": hpID}
	}
	path := fmt.Sprintf("/rest/api/space/%s", url.PathEscape(key))
	var raw rawSpace
	if _, err := c.http.PutJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.Key) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response", "Confluence returned no space key after update", "")
	}
	return c.parseRawSpaceDetails(&raw), nil
}

type rawSpace struct {
	ID          int64  `json:"id"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Description struct {
		Plain struct {
			Value string `json:"value"`
		} `json:"plain"`
	} `json:"description"`
	Homepage *struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"homepage"`
	Metadata struct {
		Labels struct {
			Results []struct {
				Name string `json:"name"`
			} `json:"results"`
		} `json:"labels"`
	} `json:"metadata"`
	Expandable struct {
		Homepage string `json:"homepage"`
	} `json:"_expandable"`
	Links struct {
		WebUI string `json:"webui"`
	} `json:"_links"`
}

func extractExpandableContentID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimRight(raw, "/")
	m := expandableContentIDRe.FindStringSubmatch(raw)
	if len(m) != 2 {
		return ""
	}
	return m[1]
}

func parseRawSpaceHomepage(raw *rawSpace) *SpaceHomepage {
	if raw == nil {
		return nil
	}
	var id, title string
	if raw.Homepage != nil {
		id = strings.TrimSpace(raw.Homepage.ID)
		title = raw.Homepage.Title
	}
	if id == "" {
		id = extractExpandableContentID(raw.Expandable.Homepage)
	}
	if id == "" {
		return nil
	}
	return &SpaceHomepage{
		ID:    id,
		Title: title,
	}
}

func (c *Client) spaceURL(key, webui string) string {
	if strings.TrimSpace(webui) != "" {
		if abs, err := c.http.RewriteToBase(webui); err == nil {
			return abs
		}
	}
	return fmt.Sprintf("%s/display/%s", c.http.BaseURL(), url.PathEscape(key))
}

func (c *Client) parseRawSpaceSummary(raw *rawSpace) SpaceSummary {
	return SpaceSummary{
		ID:       raw.ID,
		Key:      raw.Key,
		Name:     raw.Name,
		Type:     raw.Type,
		Status:   raw.Status,
		Homepage: parseRawSpaceHomepage(raw),
		URL:      c.spaceURL(raw.Key, raw.Links.WebUI),
	}
}

func (c *Client) parseRawSpaceDetails(raw *rawSpace) *SpaceDetails {
	labels := make([]string, 0, len(raw.Metadata.Labels.Results))
	for _, l := range raw.Metadata.Labels.Results {
		if name := strings.TrimSpace(l.Name); name != "" {
			labels = append(labels, name)
		}
	}
	return &SpaceDetails{
		ID:          raw.ID,
		Key:         raw.Key,
		Name:        raw.Name,
		Type:        raw.Type,
		Status:      raw.Status,
		Description: strings.ReplaceAll(raw.Description.Plain.Value, "\r\n", "\n"),
		Homepage:    parseRawSpaceHomepage(raw),
		Labels:      labels,
		URL:         c.spaceURL(raw.Key, raw.Links.WebUI),
	}
}
