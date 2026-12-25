package jira

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/zinin/atlctl/internal/output"
)

// WorklogListOptions configures client-side filtering in GetWorklogs.
type WorklogListOptions struct {
	Authors []string
	Since   *TimeBound
	Until   *TimeBound
}

// AddWorklogInput describes a new worklog entry to create via AddWorklog.
type AddWorklogInput struct {
	TimeSpent  string
	Started    time.Time
	Comment    *string
	Visibility *Visibility
	Adjust     AdjustEstimate
}

// EditWorklogInput describes partial or full updates to an existing worklog via EditWorklog.
type EditWorklogInput struct {
	TimeSpent  *string
	Started    *time.Time
	Comment    *string
	Visibility *Visibility
	Adjust     AdjustEstimate
}

// DeleteWorklogInput configures remaining-estimate handling in DeleteWorklog.
type DeleteWorklogInput struct {
	Adjust AdjustEstimate
}

type rawTimeTracking struct {
	OriginalEstimate         string `json:"originalEstimate"`
	RemainingEstimate        string `json:"remainingEstimate"`
	TimeSpent                string `json:"timeSpent"`
	OriginalEstimateSeconds  *int64 `json:"originalEstimateSeconds"`
	RemainingEstimateSeconds *int64 `json:"remainingEstimateSeconds"`
	TimeSpentSeconds         *int64 `json:"timeSpentSeconds"`
}

func (r *rawTimeTracking) toTimeTracking() TimeTracking {
	if r == nil {
		return TimeTracking{}
	}
	return TimeTracking{
		OriginalEstimate:         r.OriginalEstimate,
		RemainingEstimate:        r.RemainingEstimate,
		TimeSpent:                r.TimeSpent,
		OriginalEstimateSeconds:  cloneInt64Ptr(r.OriginalEstimateSeconds),
		RemainingEstimateSeconds: cloneInt64Ptr(r.RemainingEstimateSeconds),
		TimeSpentSeconds:         cloneInt64Ptr(r.TimeSpentSeconds),
	}
}

type rawIssueTimeTracking struct {
	Key    string `json:"key"`
	Fields struct {
		Summary      string           `json:"summary"`
		TimeTracking *rawTimeTracking `json:"timetracking"`
	} `json:"fields"`
}

type rawJiraConfig struct {
	TimeTrackingEnabled       *bool `json:"timeTrackingEnabled"`
	TimeTrackingConfiguration *struct {
		WorkingHoursPerDay float64 `json:"workingHoursPerDay"`
		WorkingDaysPerWeek float64 `json:"workingDaysPerWeek"`
	} `json:"timeTrackingConfiguration"`
}

type rawWorklog struct {
	ID               any         `json:"id"`
	IssueID          any         `json:"issueId"`
	Author           *rawUser    `json:"author"`
	UpdateAuthor     *rawUser    `json:"updateAuthor"`
	Started          string      `json:"started"`
	Created          string      `json:"created"`
	Updated          string      `json:"updated"`
	TimeSpent        string      `json:"timeSpent"`
	TimeSpentSeconds int64       `json:"timeSpentSeconds"`
	Comment          string      `json:"comment"`
	Visibility       *Visibility `json:"visibility"`
}

func (rw rawWorklog) toWorklog() Worklog {
	startedAt, startedOK := parseJiraTime(rw.Started)
	var vis *Visibility
	if rw.Visibility != nil && (rw.Visibility.Type != "" || rw.Visibility.Value != "") {
		v := *rw.Visibility
		vis = &v
	}
	return Worklog{
		ID:               stringifyAny(rw.ID),
		IssueID:          stringifyAny(rw.IssueID),
		Author:           rw.Author.toUser(),
		UpdateAuthor:     rw.UpdateAuthor.toUser(),
		Started:          normalizeRFC3339(rw.Started),
		Created:          normalizeRFC3339(rw.Created),
		Updated:          normalizeRFC3339(rw.Updated),
		TimeSpent:        rw.TimeSpent,
		TimeSpentSeconds: rw.TimeSpentSeconds,
		Comment:          rw.Comment,
		Visibility:       vis,
		startedAt:        startedAt,
		startedOK:        startedOK,
	}
}

type rawWorklogPage struct {
	StartAt    int          `json:"startAt"`
	MaxResults int          `json:"maxResults"`
	Total      *int         `json:"total"`
	Worklogs   []rawWorklog `json:"worklogs"`
}

func (c *Client) getIssueTimeTracking(ctx context.Context, key string) (string, string, TimeTracking, error) {
	path := fmt.Sprintf("/rest/api/2/issue/%s?fields=summary,timetracking", url.PathEscape(key))
	var raw rawIssueTimeTracking
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return "", "", TimeTracking{}, err
	}
	issueKey := strings.TrimSpace(raw.Key)
	if issueKey == "" {
		issueKey = key
	}
	return issueKey, raw.Fields.Summary, raw.Fields.TimeTracking.toTimeTracking(), nil
}

// GetIssueTimeTracking fetches an issue's summary and time-tracking fields.
func (c *Client) GetIssueTimeTracking(ctx context.Context, key string) (string, TimeTracking, error) {
	_, summary, tt, err := c.getIssueTimeTracking(ctx, key)
	if err != nil {
		return "", TimeTracking{}, err
	}
	return summary, tt, nil
}

// GetTimeTrackingConfig fetches Jira DC time-tracking settings from /rest/api/2/configuration.
func (c *Client) GetTimeTrackingConfig(ctx context.Context) (*TimeTrackingConfig, error) {
	var raw rawJiraConfig
	if _, err := c.http.GetJSON(ctx, "/rest/api/2/configuration", &raw); err != nil {
		return nil, err
	}
	if raw.TimeTrackingEnabled == nil {
		return nil, output.NewError(output.ExitError, "invalid_response",
			"Jira configuration response is missing timeTrackingEnabled", "")
	}
	cfg := &TimeTrackingConfig{
		Enabled: *raw.TimeTrackingEnabled,
	}
	if raw.TimeTrackingConfiguration != nil {
		cfg.WorkingHoursPerDay = raw.TimeTrackingConfiguration.WorkingHoursPerDay
		cfg.WorkingDaysPerWeek = raw.TimeTrackingConfiguration.WorkingDaysPerWeek
	}
	return cfg, nil
}

// WorklogsPage holds the normalized, sorted worklogs returned by GET /rest/api/2/issue/{key}/worklog.
type WorklogsPage struct {
	Total         int
	Fetched       int
	ReportedTotal int
	Truncated     bool
	Worklogs      []Worklog
}

// GetIssueWorklogs fetches, normalizes, and sorts worklogs for a Jira issue
// without making a separate issue metadata request.
func (c *Client) GetIssueWorklogs(ctx context.Context, key string) (*WorklogsPage, error) {
	path := fmt.Sprintf("/rest/api/2/issue/%s/worklog", url.PathEscape(key))
	var raw rawWorklogPage
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	if raw.Worklogs == nil {
		return nil, output.NewError(output.ExitError, "invalid_response",
			fmt.Sprintf("Jira returned no worklog list for %s", key), "")
	}

	worklogs := make([]Worklog, 0, len(raw.Worklogs))
	allStartedParsed := true
	for _, rw := range raw.Worklogs {
		wl := rw.toWorklog()
		if !wl.startedOK {
			allStartedParsed = false
		}
		worklogs = append(worklogs, wl)
	}

	if allStartedParsed {
		slices.SortStableFunc(worklogs, func(a, b Worklog) int {
			return a.startedAt.Compare(b.startedAt)
		})
	}

	fetched := len(worklogs)
	reportedTotal := 0
	if raw.Total != nil {
		reportedTotal = *raw.Total
	}
	total := fetched
	truncated := false
	if raw.Total != nil && *raw.Total > fetched {
		total = *raw.Total
		truncated = true
	}

	return &WorklogsPage{
		Total:         total,
		Fetched:       fetched,
		ReportedTotal: reportedTotal,
		Truncated:     truncated,
		Worklogs:      worklogs,
	}, nil
}

// GetWorklogs fetches, normalizes, sorts, and filters worklogs for a Jira issue.
func (c *Client) GetWorklogs(ctx context.Context, key string, opts WorklogListOptions) (*WorklogsResult, error) {
	issueKey, summary, tt, err := c.getIssueTimeTracking(ctx, key)
	if err != nil {
		return nil, err
	}

	page, err := c.GetIssueWorklogs(ctx, key)
	if err != nil {
		return nil, err
	}

	worklogs := page.Worklogs
	diag := WorklogDiagnostics{
		Fetched:       page.Fetched,
		ReportedTotal: page.ReportedTotal,
	}

	authors := normalizeAuthors(opts.Authors)
	if len(worklogs) > 0 && len(authors) > 0 {
		for _, want := range authors {
			if !anyWorklogMatchesAuthor(worklogs, want) {
				diag.UnmatchedAuthors = append(diag.UnmatchedAuthors, want)
			}
		}
	}

	hasTimeFilter := opts.Since != nil || opts.Until != nil
	filtered := worklogs
	if hasTimeFilter || len(authors) > 0 {
		filtered = make([]Worklog, 0, len(worklogs))
		for _, w := range worklogs {
			if hasTimeFilter {
				if !w.startedOK {
					diag.UnparsedDates++
					continue
				}
				if opts.Since != nil && !opts.Since.AllowsSince(w.startedAt) {
					continue
				}
				if opts.Until != nil && !opts.Until.AllowsUntil(w.startedAt) {
					continue
				}
			}
			if len(authors) > 0 && !authorMatchesAny(w.Author, authors) {
				continue
			}
			filtered = append(filtered, w)
		}
	}

	if filtered == nil {
		filtered = []Worklog{}
	}
	var shownSec int64
	for _, w := range filtered {
		if w.TimeSpentSeconds > 0 {
			shownSec = safeAddSaturating(shownSec, w.TimeSpentSeconds)
		}
	}

	return &WorklogsResult{
		Key:            issueKey,
		Summary:        summary,
		Total:          page.Total,
		Shown:          len(filtered),
		Truncated:      page.Truncated,
		ShownSeconds:   shownSec,
		ShownFormatted: FormatDurationHM(shownSec),
		TimeTracking:   tt,
		Worklogs:       filtered,
		Diagnostics:    diag,
	}, nil
}

// GetWorklog fetches a single worklog entry on an issue.
func (c *Client) GetWorklog(ctx context.Context, key, worklogID string) (*Worklog, error) {
	id, err := ValidateWorklogID(worklogID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/rest/api/2/issue/%s/worklog/%s", url.PathEscape(key), id)
	var raw rawWorklog
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	wl := raw.toWorklog()
	if strings.TrimSpace(wl.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response",
			fmt.Sprintf("Jira returned no data for worklog %s", id), "")
	}
	return &wl, nil
}

// AddWorklog creates a new worklog on an issue via POST /rest/api/2/issue/{key}/worklog.
func (c *Client) AddWorklog(ctx context.Context, key string, in AddWorklogInput) (*Worklog, error) {
	q, err := buildAdjustQuery(WorklogOpAdd, in.Adjust)
	if err != nil {
		return nil, err
	}
	ts := strings.TrimSpace(in.TimeSpent)
	if ts == "" {
		return nil, output.NewError(output.ExitUsage, "invalid_duration", "duration cannot be empty", "")
	}
	if in.Started.IsZero() {
		return nil, output.NewError(output.ExitUsage, "invalid_started", "started timestamp cannot be empty", "")
	}

	payload := map[string]any{
		"timeSpent": ts,
		"started":   FormatJiraStarted(in.Started),
	}
	if in.Comment != nil {
		payload["comment"] = *in.Comment
	}
	if in.Visibility != nil {
		payload["visibility"] = in.Visibility
	}

	path := fmt.Sprintf("/rest/api/2/issue/%s/worklog?%s", url.PathEscape(key), q.Encode())
	var raw rawWorklog
	if _, err := c.http.PostJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	wl := raw.toWorklog()
	if strings.TrimSpace(wl.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response",
			"Jira did not return the created worklog id; check the issue before retrying", "")
	}
	return &wl, nil
}

// EditWorklog updates an existing worklog via PUT /rest/api/2/issue/{key}/worklog/{id}.
func (c *Client) EditWorklog(ctx context.Context, key, worklogID string, in EditWorklogInput) (*Worklog, error) {
	id, err := ValidateWorklogID(worklogID)
	if err != nil {
		return nil, err
	}
	q, err := buildAdjustQuery(WorklogOpEdit, in.Adjust)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{}
	if in.TimeSpent != nil {
		ts := strings.TrimSpace(*in.TimeSpent)
		if ts == "" {
			return nil, output.NewError(output.ExitUsage, "invalid_duration", "duration cannot be empty", "")
		}
		payload["timeSpent"] = ts
	}
	if in.Started != nil {
		if in.Started.IsZero() {
			return nil, output.NewError(output.ExitUsage, "invalid_started", "started timestamp cannot be empty", "")
		}
		payload["started"] = FormatJiraStarted(*in.Started)
	}
	if in.Comment != nil {
		payload["comment"] = *in.Comment
	}
	if in.Visibility != nil {
		payload["visibility"] = in.Visibility
	}
	if len(payload) == 0 {
		return nil, output.NewError(output.ExitUsage, "no_changes", "nothing to update", "")
	}

	path := fmt.Sprintf("/rest/api/2/issue/%s/worklog/%s?%s", url.PathEscape(key), id, q.Encode())
	var raw rawWorklog
	if _, err := c.http.PutJSON(ctx, path, payload, &raw); err != nil {
		return nil, err
	}
	wl := raw.toWorklog()
	if strings.TrimSpace(wl.ID) == "" {
		return nil, output.NewError(output.ExitError, "invalid_response",
			"Jira did not return the updated worklog id; check the issue before retrying", "")
	}
	return &wl, nil
}

// DeleteWorklog deletes an existing worklog via DELETE /rest/api/2/issue/{key}/worklog/{id}
// and requires HTTP 204 No Content.
func (c *Client) DeleteWorklog(ctx context.Context, key, worklogID string, in DeleteWorklogInput) error {
	id, err := ValidateWorklogID(worklogID)
	if err != nil {
		return err
	}
	q, err := buildAdjustQuery(WorklogOpDelete, in.Adjust)
	if err != nil {
		return err
	}

	path := fmt.Sprintf("/rest/api/2/issue/%s/worklog/%s?%s", url.PathEscape(key), id, q.Encode())
	status, err := c.http.Delete(ctx, path)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return output.NewError(output.ExitError, "unexpected_status",
			fmt.Sprintf("expected HTTP 204 deleting worklog %s, got %d", id, status), "")
	}
	return nil
}

func buildAdjustQuery(op WorklogOp, adjust AdjustEstimate) (url.Values, error) {
	mode := strings.ToLower(strings.TrimSpace(adjust.Mode))
	if mode == "" {
		mode = "auto"
	}
	newEst := strings.TrimSpace(adjust.NewEstimate)
	red := strings.TrimSpace(adjust.ReduceBy)
	inc := strings.TrimSpace(adjust.IncreaseBy)

	q := url.Values{}
	switch mode {
	case "auto", "leave":
		q.Set("adjustEstimate", mode)
	case "new":
		if newEst == "" {
			return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
				`new estimate duration is required when adjust estimate mode is "new"`, "")
		}
		q.Set("adjustEstimate", "new")
		q.Set("newEstimate", newEst)
	case "manual":
		switch op {
		case WorklogOpAdd:
			if red == "" {
				return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
					`reduce-by duration is required when adjust estimate mode is "manual"`, "")
			}
			q.Set("adjustEstimate", "manual")
			q.Set("reduceBy", red)
		case WorklogOpDelete:
			if inc == "" {
				return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
					`increase-by duration is required when adjust estimate mode is "manual"`, "")
			}
			q.Set("adjustEstimate", "manual")
			q.Set("increaseBy", inc)
		case WorklogOpEdit:
			return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
				`adjust estimate mode "manual" is not supported when editing a worklog`,
				"use auto, leave, or new")
		default:
			return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
				fmt.Sprintf("unsupported worklog operation for adjust estimate mode %q", mode), "")
		}
	default:
		allowed := "auto, leave, new, or manual"
		if op == WorklogOpEdit {
			allowed = "auto, leave, or new"
		}
		return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
			fmt.Sprintf("invalid adjust estimate mode %q", adjust.Mode),
			fmt.Sprintf("use %s", allowed))
	}

	if newEst != "" && mode != "new" {
		return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
			`new estimate duration is only allowed when adjust estimate mode is "new"`, "")
	}
	if red != "" && (mode != "manual" || op != WorklogOpAdd) {
		return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
			`reduce-by duration is only allowed when adding a worklog with adjust estimate mode "manual"`, "")
	}
	if inc != "" && (mode != "manual" || op != WorklogOpDelete) {
		return nil, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
			`increase-by duration is only allowed when deleting a worklog with adjust estimate mode "manual"`, "")
	}
	return q, nil
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func anyWorklogMatchesAuthor(worklogs []Worklog, want string) bool {
	for _, w := range worklogs {
		if authorMatches(w.Author, want) {
			return true
		}
	}
	return false
}
