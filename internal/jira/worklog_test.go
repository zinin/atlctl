package jira

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func strPtr(s string) *string {
	return &s
}

func timePtr(t time.Time) *time.Time {
	return &t
}

func newWorklogTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	hc, err := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("httpx.New: %v", err)
	}
	return New(hc)
}

func assertInt64Ptr(t *testing.T, name string, got *int64, want *int64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s = %d, want nil", name, *got)
		}
		return
	}
	if got == nil {
		t.Fatalf("%s = nil, want %d", name, *want)
	}
	if *got != *want {
		t.Fatalf("%s = %d, want %d", name, *got, *want)
	}
}

func assertNoAdjustKeysInBody(t *testing.T, body map[string]any) {
	t.Helper()
	for _, k := range []string{"adjustEstimate", "newEstimate", "reduceBy", "increaseBy"} {
		if _, exists := body[k]; exists {
			t.Fatalf("query param %q must never be sent in JSON body: %#v", k, body)
		}
	}
}

func TestGetIssueTimeTracking(t *testing.T) {
	ctx := context.Background()

	t.Run("populated_timetracking", func(t *testing.T) {
		var gotURI string
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			gotURI = r.URL.RequestURI()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"key": "PROJ-123",
				"fields": {
					"summary": "Upload fails for files with spaces",
					"timetracking": {
						"originalEstimate": "4h",
						"remainingEstimate": "2h 30m",
						"timeSpent": "1h 30m",
						"originalEstimateSeconds": 14400,
						"remainingEstimateSeconds": 9000,
						"timeSpentSeconds": 5400
					}
				}
			}`))
		})

		summary, tt, err := c.GetIssueTimeTracking(ctx, "PROJ-123")
		if err != nil {
			t.Fatalf("GetIssueTimeTracking: %v", err)
		}
		if gotURI != "/rest/api/2/issue/PROJ-123?fields=summary,timetracking" {
			t.Fatalf("request URI = %q, want %q", gotURI, "/rest/api/2/issue/PROJ-123?fields=summary,timetracking")
		}
		if summary != "Upload fails for files with spaces" {
			t.Fatalf("summary = %q", summary)
		}
		if tt.OriginalEstimate != "4h" || tt.RemainingEstimate != "2h 30m" || tt.TimeSpent != "1h 30m" {
			t.Fatalf("timetracking strings = %+v", tt)
		}
		assertInt64Ptr(t, "OriginalEstimateSeconds", tt.OriginalEstimateSeconds, int64PtrForTest(14400))
		assertInt64Ptr(t, "RemainingEstimateSeconds", tt.RemainingEstimateSeconds, int64PtrForTest(9000))
		assertInt64Ptr(t, "TimeSpentSeconds", tt.TimeSpentSeconds, int64PtrForTest(5400))
	})

	t.Run("unset_timetracking_has_nil_pointers", func(t *testing.T) {
		for _, body := range []string{
			`{"key":"PROJ-123","fields":{"summary":"No estimates","timetracking":{}}}`,
			`{"key":"PROJ-123","fields":{"summary":"No estimates","timetracking":null}}`,
			`{"key":"PROJ-123","fields":{"summary":"No estimates"}}`,
		} {
			c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			})
			summary, tt, err := c.GetIssueTimeTracking(ctx, "PROJ-123")
			if err != nil {
				t.Fatalf("body=%s: %v", body, err)
			}
			if summary != "No estimates" {
				t.Fatalf("summary = %q", summary)
			}
			assertInt64Ptr(t, "OriginalEstimateSeconds", tt.OriginalEstimateSeconds, nil)
			assertInt64Ptr(t, "RemainingEstimateSeconds", tt.RemainingEstimateSeconds, nil)
			assertInt64Ptr(t, "TimeSpentSeconds", tt.TimeSpentSeconds, nil)
		}
	})

	t.Run("explicit_zero_seconds_has_non_nil_zero_pointers", func(t *testing.T) {
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"key": "PROJ-123",
				"fields": {
					"summary": "Zeroed out",
					"timetracking": {
						"originalEstimate": "0m",
						"remainingEstimate": "0m",
						"timeSpent": "0m",
						"originalEstimateSeconds": 0,
						"remainingEstimateSeconds": 0,
						"timeSpentSeconds": 0
					}
				}
			}`))
		})

		_, tt, err := c.GetIssueTimeTracking(ctx, "PROJ-123")
		if err != nil {
			t.Fatalf("GetIssueTimeTracking: %v", err)
		}
		assertInt64Ptr(t, "OriginalEstimateSeconds", tt.OriginalEstimateSeconds, int64PtrForTest(0))
		assertInt64Ptr(t, "RemainingEstimateSeconds", tt.RemainingEstimateSeconds, int64PtrForTest(0))
		assertInt64Ptr(t, "TimeSpentSeconds", tt.TimeSpentSeconds, int64PtrForTest(0))
	})
}

func TestGetTimeTrackingConfig(t *testing.T) {
	ctx := context.Background()

	t.Run("enabled_with_fractional_hours", func(t *testing.T) {
		var gotURI string
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			gotURI = r.URL.RequestURI()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"timeTrackingEnabled": true,
				"timeTrackingConfiguration": {
					"workingHoursPerDay": 7.5,
					"workingDaysPerWeek": 5,
					"timeFormat": "pretty",
					"defaultUnit": "minute"
				}
			}`))
		})

		cfg, err := c.GetTimeTrackingConfig(ctx)
		if err != nil {
			t.Fatalf("GetTimeTrackingConfig: %v", err)
		}
		if gotURI != "/rest/api/2/configuration" {
			t.Fatalf("request URI = %q, want /rest/api/2/configuration", gotURI)
		}
		if !cfg.Enabled || cfg.WorkingHoursPerDay != 7.5 || cfg.WorkingDaysPerWeek != 5 {
			t.Fatalf("cfg = %+v", cfg)
		}
	})

	t.Run("disabled_without_nested_config", func(t *testing.T) {
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"timeTrackingEnabled": false}`))
		})

		cfg, err := c.GetTimeTrackingConfig(ctx)
		if err != nil {
			t.Fatalf("GetTimeTrackingConfig: %v", err)
		}
		if cfg.Enabled || cfg.WorkingHoursPerDay != 0 || cfg.WorkingDaysPerWeek != 0 {
			t.Fatalf("cfg = %+v, want disabled zero config", cfg)
		}
	})

	t.Run("missing_time_tracking_enabled_returns_invalid_response", func(t *testing.T) {
		for _, body := range []string{
			``,
			`{}`,
			`{"timeTrackingEnabled": null}`,
			`{"timeTrackingConfiguration": {"workingHoursPerDay": 8, "workingDaysPerWeek": 5}}`,
		} {
			c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			})
			cfg, err := c.GetTimeTrackingConfig(ctx)
			if cfg != nil {
				t.Fatalf("body=%q: expected nil cfg, got %+v", body, cfg)
			}
			ce := assertCLIError(t, err, output.ExitError, "invalid_response")
			assertNoCLIFlags(t, ce)
		}
	})
}

func TestGetIssueWorklogs(t *testing.T) {
	ctx := context.Background()

	worklogIDs := func(p *WorklogsPage) []string {
		out := make([]string, 0, len(p.Worklogs))
		for _, w := range p.Worklogs {
			out = append(out, w.ID)
		}
		return out
	}

	t.Run("single_request_normalization_and_stable_sort", func(t *testing.T) {
		var reqs []string
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			reqs = append(reqs, r.Method+" "+r.URL.RequestURI())
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"startAt": 0,
				"maxResults": 100,
				"total": 3,
				"worklogs": [
					{
						"id": "10423",
						"issueId": "10001",
						"author": {"name": "asmirnova", "key": "JIRAUSER200", "displayName": "Anna Smirnova", "active": true},
						"started": "2026-12-25T14:00:00.000+0300",
						"timeSpent": "1h",
						"timeSpentSeconds": 3600,
						"visibility": {"type": "role", "value": "Developers"}
					},
					{
						"id": 10421,
						"issueId": 10001,
						"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
						"started": "2026-12-24T10:00:00.500+0300",
						"timeSpent": "30m",
						"timeSpentSeconds": 1800
					},
					{
						"id": "10422",
						"issueId": "10001",
						"author": {"name": "osidorov", "key": "JIRAUSER300", "displayName": "Oleg Sidorov", "active": false},
						"started": "2026-12-24T10:00:00.500+0300",
						"timeSpent": "45m",
						"timeSpentSeconds": 2700
					}
				]
			}`))
		})

		page, err := c.GetIssueWorklogs(ctx, "PROJ-123")
		if err != nil {
			t.Fatalf("GetIssueWorklogs: %v", err)
		}
		if !slices.Equal(reqs, []string{"GET /rest/api/2/issue/PROJ-123/worklog"}) {
			t.Fatalf("requests = %q, want only GET /rest/api/2/issue/PROJ-123/worklog", reqs)
		}
		if page.Total != 3 || page.Fetched != 3 || page.ReportedTotal != 3 || page.Truncated {
			t.Fatalf("page counts = %+v", page)
		}
		if got := worklogIDs(page); !slices.Equal(got, []string{"10421", "10422", "10423"}) {
			t.Fatalf("sorted IDs = %q, want [10421 10422 10423]", got)
		}
		if page.Worklogs[0].Started != "2026-12-24T10:00:00+03:00" {
			t.Fatalf("normalized Started = %q", page.Worklogs[0].Started)
		}
		if st, ok := page.Worklogs[0].StartedTime(); !ok || st.Nanosecond() != 500_000_000 {
			t.Fatalf("StartedTime() = (%v, %v), want 500ms", st, ok)
		}
		if page.Worklogs[2].Visibility == nil || page.Worklogs[2].Visibility.Type != "role" || page.Worklogs[2].Visibility.Value != "Developers" {
			t.Fatalf("visibility = %+v", page.Worklogs[2].Visibility)
		}
	})

	t.Run("unparsed_started_preserves_server_order", func(t *testing.T) {
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"total": 3,
				"worklogs": [
					{"id":"3","started":"2026-12-25T10:00:00.000+0300","timeSpent":"1h","timeSpentSeconds":3600},
					{"id":"2","started":"bad-date","timeSpent":"30m","timeSpentSeconds":1800},
					{"id":"1","started":"2026-12-24T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}
				]
			}`))
		})

		page, err := c.GetIssueWorklogs(ctx, "PROJ-123")
		if err != nil {
			t.Fatalf("GetIssueWorklogs: %v", err)
		}
		if got := worklogIDs(page); !slices.Equal(got, []string{"3", "2", "1"}) {
			t.Fatalf("order = %q, want [3 2 1]", got)
		}
		if _, ok := page.Worklogs[1].StartedTime(); ok {
			t.Fatal("bad-date should have StartedTime ok=false")
		}
	})

	t.Run("truncation_and_empty_page", func(t *testing.T) {
		cTrunc := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"total":10,"worklogs":[{"id":"1","started":"2026-12-24T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}]}`))
		})
		page, err := cTrunc.GetIssueWorklogs(ctx, "PROJ-123")
		if err != nil {
			t.Fatalf("GetIssueWorklogs truncated: %v", err)
		}
		if !page.Truncated || page.Total != 10 || page.Fetched != 1 || page.ReportedTotal != 10 {
			t.Fatalf("truncated page = %+v", page)
		}

		cNoTotal := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"worklogs":[{"id":"1","started":"2026-12-24T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}]}`))
		})
		page, err = cNoTotal.GetIssueWorklogs(ctx, "PROJ-123")
		if err != nil {
			t.Fatalf("GetIssueWorklogs absent total: %v", err)
		}
		if page.Truncated || page.Total != 1 || page.Fetched != 1 || page.ReportedTotal != 0 {
			t.Fatalf("absent-total page = %+v", page)
		}

		cEmpty := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"total":0,"worklogs":[]}`))
		})
		page, err = cEmpty.GetIssueWorklogs(ctx, "PROJ-123")
		if err != nil {
			t.Fatalf("GetIssueWorklogs empty: %v", err)
		}
		if page.Worklogs == nil || len(page.Worklogs) != 0 || page.Total != 0 || page.Fetched != 0 || page.Truncated {
			t.Fatalf("empty page = %+v", page)
		}
	})

	t.Run("missing_worklogs_returns_invalid_response", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "empty_object", body: `{}`},
			{name: "empty_body", body: ``},
			{name: "total_only", body: `{"total":0}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(tc.body))
				})
				page, err := c.GetIssueWorklogs(ctx, "PROJ-123")
				if page != nil {
					t.Fatalf("expected nil page, got %+v", page)
				}
				ce := assertCLIError(t, err, output.ExitError, "invalid_response")
				assertNoCLIFlags(t, ce)
			})
		}
	})

	t.Run("propagates_http_error", func(t *testing.T) {
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"errorMessages":["boom"]}`))
		})
		page, err := c.GetIssueWorklogs(ctx, "PROJ-123")
		if page != nil {
			t.Fatalf("expected nil page on error, got %+v", page)
		}
		assertNoCLIFlags(t, assertCLIError(t, err, output.ExitNetwork, "server_error"))
	})
}

func TestGetWorklogs(t *testing.T) {
	ctx := context.Background()

	issueJSON := `{
		"key": "PROJ-123",
		"fields": {
			"summary": "Upload fails",
			"timetracking": {
				"originalEstimate": "4h",
				"remainingEstimate": "1h 30m",
				"timeSpent": "2h 30m",
				"originalEstimateSeconds": 14400,
				"remainingEstimateSeconds": 5400,
				"timeSpentSeconds": 9000
			}
		}
	}`

	worklogsJSON := `{
		"startAt": 0,
		"maxResults": 100,
		"total": 4,
		"worklogs": [
			{
				"id": "10423",
				"issueId": "10001",
				"author": {"name": "asmirnova", "key": "JIRAUSER200", "displayName": "Anna Smirnova", "active": true},
				"updateAuthor": {"name": "asmirnova", "key": "JIRAUSER200", "displayName": "Anna Smirnova", "active": true},
				"started": "2026-12-25T14:00:00.250+0300",
				"created": "2026-12-25T15:00:00.000+0300",
				"updated": "2026-12-25T15:05:00.000+0300",
				"timeSpent": "1h",
				"timeSpentSeconds": 3600,
				"comment": "Code review",
				"visibility": {"type": "role", "value": "Developers"}
			},
			{
				"id": 10421,
				"issueId": 10001,
				"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
				"updateAuthor": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
				"started": "2026-12-24T10:00:00.500+0300",
				"created": "2026-12-24T10:30:00.000+0300",
				"updated": "2026-12-24T10:30:00.000+0300",
				"timeSpent": "30m",
				"timeSpentSeconds": 1800,
				"comment": "Initial repro"
			},
			{
				"id": "10422",
				"issueId": "10001",
				"author": {"name": "osidorov", "key": "JIRAUSER300", "displayName": "Oleg Sidorov", "active": false},
				"updateAuthor": null,
				"started": "2026-12-24T10:00:00.500+0300",
				"created": "2026-12-24T11:00:00.000+0300",
				"updated": "2026-12-24T11:00:00.000+0300",
				"timeSpent": "45m",
				"timeSpentSeconds": 2700,
				"comment": "Checked logs"
			},
			{
				"id": "10420",
				"issueId": "10001",
				"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
				"started": "2026-12-23T09:00:00.000+0000",
				"created": "2026-12-23T09:15:00.000+0000",
				"updated": "2026-12-23T09:15:00.000+0000",
				"timeSpent": "15m",
				"timeSpentSeconds": 900,
				"comment": ""
			}
		]
	}`

	worklogIDs := func(res *WorklogsResult) []string {
		out := make([]string, 0, len(res.Worklogs))
		for _, w := range res.Worklogs {
			out = append(out, w.ID)
		}
		return out
	}

	t.Run("requests_sorting_normalization_and_totals", func(t *testing.T) {
		var reqs []string
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			reqs = append(reqs, r.Method+" "+r.URL.RequestURI())
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/rest/api/2/issue/PROJ-123":
				_, _ = w.Write([]byte(issueJSON))
			case "/rest/api/2/issue/PROJ-123/worklog":
				_, _ = w.Write([]byte(worklogsJSON))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		res, err := c.GetWorklogs(ctx, "PROJ-123", WorklogListOptions{})
		if err != nil {
			t.Fatalf("GetWorklogs: %v", err)
		}

		wantReqs := []string{
			"GET /rest/api/2/issue/PROJ-123?fields=summary,timetracking",
			"GET /rest/api/2/issue/PROJ-123/worklog",
		}
		if !slices.Equal(reqs, wantReqs) {
			t.Fatalf("requests = %q, want %q", reqs, wantReqs)
		}

		if res.Key != "PROJ-123" || res.Summary != "Upload fails" {
			t.Fatalf("key/summary = %q / %q", res.Key, res.Summary)
		}
		if res.Total != 4 || res.Shown != 4 || res.Truncated {
			t.Fatalf("counts = total:%d shown:%d truncated:%v", res.Total, res.Shown, res.Truncated)
		}
		if res.ShownSeconds != 9000 || res.ShownFormatted != "2h 30m" {
			t.Fatalf("shown duration = %ds / %q, want 9000s / 2h 30m", res.ShownSeconds, res.ShownFormatted)
		}
		assertInt64Ptr(t, "RemainingEstimateSeconds", res.TimeTracking.RemainingEstimateSeconds, int64PtrForTest(5400))

		// Stable oldest-first sort: 10420 (Dec 23), then 10421 before 10422 (identical started, preserving server order), then 10423 (Dec 25).
		if got := worklogIDs(res); !slices.Equal(got, []string{"10420", "10421", "10422", "10423"}) {
			t.Fatalf("sorted IDs = %q, want [10420 10421 10422 10423]", got)
		}

		// Check RFC3339 normalization and preserved StartedTime() (including milliseconds and offset).
		wl := res.Worklogs[1] // 10421
		if wl.ID != "10421" || wl.IssueID != "10001" {
			t.Fatalf("numeric ID/IssueID parsing: %+v", wl)
		}
		if wl.Started != "2026-12-24T10:00:00+03:00" || wl.Created != "2026-12-24T10:30:00+03:00" || wl.Updated != "2026-12-24T10:30:00+03:00" {
			t.Fatalf("normalized timestamps = started:%q created:%q updated:%q", wl.Started, wl.Created, wl.Updated)
		}
		st, ok := wl.StartedTime()
		if !ok || st.Nanosecond() != 500_000_000 {
			t.Fatalf("StartedTime() = (%v, %v), want 500ms precision", st, ok)
		}
		_, off := st.Zone()
		if off != 3*3600 {
			t.Fatalf("StartedTime() offset = %d, want +10800", off)
		}

		// Check visibility and inactive author.
		if res.Worklogs[3].Visibility == nil || res.Worklogs[3].Visibility.Type != "role" || res.Worklogs[3].Visibility.Value != "Developers" {
			t.Fatalf("visibility = %+v", res.Worklogs[3].Visibility)
		}
		if res.Worklogs[2].Author == nil || res.Worklogs[2].Author.Active || res.Worklogs[2].UpdateAuthor != nil {
			t.Fatalf("inactive author / nil updateAuthor = %+v", res.Worklogs[2])
		}
	})

	t.Run("author_and_time_filters_and_diagnostics", func(t *testing.T) {
		newClient := func() *Client {
			return newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/rest/api/2/issue/PROJ-123" {
					_, _ = w.Write([]byte(issueJSON))
					return
				}
				_, _ = w.Write([]byte(worklogsJSON))
			})
		}

		cases := []struct {
			name          string
			opts          WorklogListOptions
			wantIDs       []string
			wantShownSec  int64
			wantShownFmt  string
			wantUnmatched []string
		}{
			{
				name:         "by_username",
				opts:         WorklogListOptions{Authors: []string{"ipetrov"}},
				wantIDs:      []string{"10420", "10421"},
				wantShownSec: 2700,
				wantShownFmt: "45m",
			},
			{
				name:         "by_user_key",
				opts:         WorklogListOptions{Authors: []string{"JIRAUSER200"}},
				wantIDs:      []string{"10423"},
				wantShownSec: 3600,
				wantShownFmt: "1h",
			},
			{
				name:         "by_display_name_case_folded",
				opts:         WorklogListOptions{Authors: []string{"oleg sidorov"}},
				wantIDs:      []string{"10422"},
				wantShownSec: 2700,
				wantShownFmt: "45m",
			},
			{
				name:          "unmatched_author_recorded",
				opts:          WorklogListOptions{Authors: []string{"ipetrov", "nobody"}},
				wantIDs:       []string{"10420", "10421"},
				wantShownSec:  2700,
				wantShownFmt:  "45m",
				wantUnmatched: []string{"nobody"},
			},
			{
				name: "author_exists_in_full_list_outside_time_window_is_not_unmatched",
				opts: WorklogListOptions{
					Authors: []string{"asmirnova"},
					Until:   mustBound(t, "2026-12-24"),
				},
				wantIDs:      []string{},
				wantShownSec: 0,
				wantShownFmt: "0m",
			},
			{
				name: "since_and_until_range",
				opts: WorklogListOptions{
					Since: mustBound(t, "2026-12-24"),
					Until: mustBound(t, "2026-12-24"),
				},
				wantIDs:      []string{"10421", "10422"},
				wantShownSec: 4500,
				wantShownFmt: "1h 15m",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res, err := newClient().GetWorklogs(ctx, "PROJ-123", tc.opts)
				if err != nil {
					t.Fatalf("GetWorklogs: %v", err)
				}
				if got := worklogIDs(res); !slices.Equal(got, tc.wantIDs) {
					t.Fatalf("IDs = %q, want %q", got, tc.wantIDs)
				}
				if res.Worklogs == nil {
					t.Fatal("Worklogs slice must be non-nil")
				}
				if res.Shown != len(tc.wantIDs) || res.ShownSeconds != tc.wantShownSec || res.ShownFormatted != tc.wantShownFmt {
					t.Fatalf("shown = %d / %ds / %q", res.Shown, res.ShownSeconds, res.ShownFormatted)
				}
				if !slices.Equal(res.Diagnostics.UnmatchedAuthors, tc.wantUnmatched) {
					t.Fatalf("UnmatchedAuthors = %q, want %q", res.Diagnostics.UnmatchedAuthors, tc.wantUnmatched)
				}
			})
		}
	})

	t.Run("unparsed_started_preserves_order_and_increments_unparsed_dates_on_time_filter", func(t *testing.T) {
		body := `{
			"total": 3,
			"worklogs": [
				{"id":"3","started":"2026-12-25T10:00:00.000+0300","timeSpent":"1h","timeSpentSeconds":3600},
				{"id":"2","started":"garbage-date","timeSpent":"30m","timeSpentSeconds":1800},
				{"id":"1","started":"2026-12-24T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}
			]
		}`
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/rest/api/2/issue/PROJ-123" {
				_, _ = w.Write([]byte(issueJSON))
				return
			}
			_, _ = w.Write([]byte(body))
		})

		// Without time filter: keeps server order and UnparsedDates == 0.
		res, err := c.GetWorklogs(ctx, "PROJ-123", WorklogListOptions{})
		if err != nil {
			t.Fatalf("GetWorklogs (no filter): %v", err)
		}
		if got := worklogIDs(res); !slices.Equal(got, []string{"3", "2", "1"}) {
			t.Fatalf("order with unparsed date = %q, want [3 2 1]", got)
		}
		if res.Diagnostics.UnparsedDates != 0 {
			t.Fatalf("UnparsedDates = %d, want 0", res.Diagnostics.UnparsedDates)
		}
		if _, ok := res.Worklogs[1].StartedTime(); ok {
			t.Fatal("garbage started should have StartedTime ok=false")
		}

		// With time filter: drops unparsed entry and increments UnparsedDates.
		res, err = c.GetWorklogs(ctx, "PROJ-123", WorklogListOptions{Since: mustBound(t, "2026-12-24")})
		if err != nil {
			t.Fatalf("GetWorklogs (with Since): %v", err)
		}
		if got := worklogIDs(res); !slices.Equal(got, []string{"3", "1"}) {
			t.Fatalf("filtered IDs = %q, want [3 1]", got)
		}
		if res.Diagnostics.UnparsedDates != 1 {
			t.Fatalf("UnparsedDates = %d, want 1", res.Diagnostics.UnparsedDates)
		}
	})

	t.Run("truncated_when_total_exceeds_returned", func(t *testing.T) {
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/rest/api/2/issue/PROJ-123" {
				_, _ = w.Write([]byte(issueJSON))
				return
			}
			_, _ = w.Write([]byte(`{"total":10,"worklogs":[{"id":"1","started":"2026-12-24T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}]}`))
		})

		res, err := c.GetWorklogs(ctx, "PROJ-123", WorklogListOptions{})
		if err != nil {
			t.Fatalf("GetWorklogs: %v", err)
		}
		if !res.Truncated || res.Total != 10 || res.Shown != 1 || res.Diagnostics.Fetched != 1 || res.Diagnostics.ReportedTotal != 10 {
			t.Fatalf("truncation result = %+v", res)
		}
	})

	t.Run("total_absent_or_smaller_is_not_truncated", func(t *testing.T) {
		for _, body := range []string{
			`{"worklogs":[{"id":"1","started":"2026-12-24T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}]}`,
			`{"total":0,"worklogs":[{"id":"1","started":"2026-12-24T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}]}`,
		} {
			c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/rest/api/2/issue/PROJ-123" {
					_, _ = w.Write([]byte(issueJSON))
					return
				}
				_, _ = w.Write([]byte(body))
			})
			res, err := c.GetWorklogs(ctx, "PROJ-123", WorklogListOptions{})
			if err != nil {
				t.Fatalf("body=%s: %v", body, err)
			}
			if res.Truncated || res.Total != 1 || res.Shown != 1 {
				t.Fatalf("body=%s: total=%d shown=%d truncated=%v", body, res.Total, res.Shown, res.Truncated)
			}
		}
	})

	t.Run("empty_response_non_nil_slice_and_no_unmatched_authors", func(t *testing.T) {
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/rest/api/2/issue/PROJ-123" {
				_, _ = w.Write([]byte(`{"key":"PROJ-123","fields":{"summary":"Empty","timetracking":{}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"startAt":0,"maxResults":0,"total":0,"worklogs":[]}`))
		})

		res, err := c.GetWorklogs(ctx, "PROJ-123", WorklogListOptions{Authors: []string{"nobody"}})
		if err != nil {
			t.Fatalf("GetWorklogs: %v", err)
		}
		if res.Worklogs == nil || len(res.Worklogs) != 0 {
			t.Fatalf("Worklogs = %#v, want non-nil empty slice", res.Worklogs)
		}
		if res.ShownSeconds != 0 || res.ShownFormatted != "0m" || res.Total != 0 || res.Shown != 0 {
			t.Fatalf("empty counts = %+v", res)
		}
		if res.Diagnostics.UnmatchedAuthors != nil {
			t.Fatalf("UnmatchedAuthors must be nil when Fetched == 0, got %q", res.Diagnostics.UnmatchedAuthors)
		}
	})

	t.Run("moved_issue_key_and_issue_error_short_circuit", func(t *testing.T) {
		var reqs []string
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			reqs = append(reqs, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/rest/api/2/issue/OLD-1":
				_, _ = w.Write([]byte(`{"key":"NEW-5","fields":{"summary":"Moved","timetracking":{}}}`))
			case "/rest/api/2/issue/OLD-1/worklog":
				_, _ = w.Write([]byte(`{"total":0,"worklogs":[]}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})

		res, err := c.GetWorklogs(ctx, "OLD-1", WorklogListOptions{})
		if err != nil {
			t.Fatalf("GetWorklogs moved: %v", err)
		}
		if res.Key != "NEW-5" {
			t.Fatalf("res.Key = %q, want NEW-5", res.Key)
		}

		reqs = nil
		if _, err := c.GetWorklogs(ctx, "PROJ-404", WorklogListOptions{}); err == nil {
			t.Fatal("expected error for 404 issue")
		}
		if !slices.Equal(reqs, []string{"/rest/api/2/issue/PROJ-404"}) {
			t.Fatalf("404 on issue must skip /worklog GET, got %q", reqs)
		}
	})
}

func TestGetWorklog(t *testing.T) {
	ctx := context.Background()

	t.Run("fetches_single_worklog", func(t *testing.T) {
		var gotPath string
		c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.Method + " " + r.URL.RequestURI()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": "10421",
				"issueId": "10001",
				"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
				"updateAuthor": {"name": "asmirnova", "key": "JIRAUSER200", "displayName": "Anna Smirnova", "active": true},
				"started": "2026-12-24T10:00:00.000+0300",
				"created": "2026-12-24T10:30:00.000+0300",
				"updated": "2026-12-24T11:00:00.000+0300",
				"timeSpent": "30m",
				"timeSpentSeconds": 1800,
				"comment": "Investigated",
				"visibility": {"type": "group", "value": "jira-developers"}
			}`))
		})

		wl, err := c.GetWorklog(ctx, "PROJ-123", " 10421 ")
		if err != nil {
			t.Fatalf("GetWorklog: %v", err)
		}
		if gotPath != "GET /rest/api/2/issue/PROJ-123/worklog/10421" {
			t.Fatalf("request = %q, want GET /rest/api/2/issue/PROJ-123/worklog/10421", gotPath)
		}
		if wl.ID != "10421" || wl.IssueID != "10001" || wl.TimeSpent != "30m" || wl.TimeSpentSeconds != 1800 || wl.Comment != "Investigated" {
			t.Fatalf("worklog = %+v", wl)
		}
		if wl.Author == nil || wl.Author.Username != "ipetrov" || wl.UpdateAuthor == nil || wl.UpdateAuthor.Username != "asmirnova" {
			t.Fatalf("authors = %+v / %+v", wl.Author, wl.UpdateAuthor)
		}
		if wl.Visibility == nil || wl.Visibility.Type != "group" || wl.Visibility.Value != "jira-developers" {
			t.Fatalf("visibility = %+v", wl.Visibility)
		}
		if wl.Started != "2026-12-24T10:00:00+03:00" {
			t.Fatalf("Started = %q", wl.Started)
		}
		if st, ok := wl.StartedTime(); !ok || st.IsZero() {
			t.Fatalf("StartedTime() = (%v, %v)", st, ok)
		}
	})

	t.Run("rejects_invalid_worklog_id_with_zero_http_requests", func(t *testing.T) {
		var hits int
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.WriteHeader(http.StatusOK)
		})

		for _, badID := range []string{"..", ".", "", "12/34", "abc"} {
			_, err := c.GetWorklog(ctx, "PROJ-123", badID)
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_worklog_id")
			assertNoCLIFlags(t, ce)
		}
		if hits != 0 {
			t.Fatalf("invalid worklogID triggered %d HTTP requests, want 0", hits)
		}
	})

	t.Run("missing_id_returns_invalid_response", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "empty_object", body: `{}`},
			{name: "empty_body", body: ``},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(tc.body))
				})
				wl, err := c.GetWorklog(ctx, "PROJ-123", "10421")
				if wl != nil {
					t.Fatalf("expected nil worklog, got %+v", wl)
				}
				ce := assertCLIError(t, err, output.ExitError, "invalid_response")
				assertNoCLIFlags(t, ce)
			})
		}
	})
}

func TestAddWorklog(t *testing.T) {
	ctx := context.Background()
	locPlus3 := time.FixedZone("UTC+3", 3*3600)

	t.Run("query_params_and_body_fields", func(t *testing.T) {
		cases := []struct {
			name        string
			in          AddWorklogInput
			wantQuery   url.Values
			wantStarted string
			wantComment *string
			wantVis     *Visibility
		}{
			{
				name: "default_auto_with_utc_started_and_no_optional_fields",
				in: AddWorklogInput{
					TimeSpent: "30m",
					Started:   time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
				},
				wantQuery:   url.Values{"adjustEstimate": {"auto"}},
				wantStarted: "2026-12-24T10:00:00.000+0000",
			},
			{
				name: "explicit_auto_with_empty_comment_pointer",
				in: AddWorklogInput{
					TimeSpent: "30m",
					Started:   time.Date(2026, 12, 24, 10, 0, 0, 0, locPlus3),
					Comment:   strPtr(""),
					Adjust:    AdjustEstimate{Mode: "auto"},
				},
				wantQuery:   url.Values{"adjustEstimate": {"auto"}},
				wantStarted: "2026-12-24T10:00:00.000+0300",
				wantComment: strPtr(""),
			},
			{
				name: "new_estimate_with_comment_and_visibility",
				in: AddWorklogInput{
					TimeSpent:  "1h 30m",
					Started:    time.Date(2026, 12, 24, 10, 15, 30, 0, locPlus3),
					Comment:    strPtr("Implemented fix"),
					Visibility: &Visibility{Type: "role", Value: "Developers"},
					Adjust:     AdjustEstimate{Mode: "new", NewEstimate: "2h"},
				},
				wantQuery:   url.Values{"adjustEstimate": {"new"}, "newEstimate": {"2h"}},
				wantStarted: "2026-12-24T10:15:30.000+0300",
				wantComment: strPtr("Implemented fix"),
				wantVis:     &Visibility{Type: "role", Value: "Developers"},
			},
			{
				name: "manual_reduce_by",
				in: AddWorklogInput{
					TimeSpent: "45m",
					Started:   time.Date(2026, 12, 24, 12, 0, 0, 0, locPlus3),
					Adjust:    AdjustEstimate{Mode: "manual", ReduceBy: "30m"},
				},
				wantQuery:   url.Values{"adjustEstimate": {"manual"}, "reduceBy": {"30m"}},
				wantStarted: "2026-12-24T12:00:00.000+0300",
			},
			{
				name: "leave",
				in: AddWorklogInput{
					TimeSpent: "15m",
					Started:   time.Date(2026, 12, 24, 13, 0, 0, 0, locPlus3),
					Adjust:    AdjustEstimate{Mode: "leave"},
				},
				wantQuery:   url.Values{"adjustEstimate": {"leave"}},
				wantStarted: "2026-12-24T13:00:00.000+0300",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var gotMethod, gotPath string
				var gotQuery url.Values
				var gotBody map[string]any

				c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
					gotMethod = r.Method
					gotPath = r.URL.Path
					gotQuery = r.URL.Query()
					b, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(b, &gotBody)

					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{
						"id": "10450",
						"issueId": "10001",
						"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
						"started": "2026-12-24T10:00:00.000+0300",
						"created": "2026-12-24T10:00:00.000+0300",
						"updated": "2026-12-24T10:00:00.000+0300",
						"timeSpent": "30m",
						"timeSpentSeconds": 1800
					}`))
				})

				wl, err := c.AddWorklog(ctx, "PROJ-123", tc.in)
				if err != nil {
					t.Fatalf("AddWorklog: %v", err)
				}
				if wl.ID != "10450" {
					t.Fatalf("wl.ID = %q, want 10450", wl.ID)
				}
				if gotMethod != http.MethodPost || gotPath != "/rest/api/2/issue/PROJ-123/worklog" {
					t.Fatalf("request = %s %s", gotMethod, gotPath)
				}
				if gotQuery.Encode() != tc.wantQuery.Encode() {
					t.Fatalf("query = %q, want %q", gotQuery.Encode(), tc.wantQuery.Encode())
				}
				assertNoAdjustKeysInBody(t, gotBody)

				if gotBody["timeSpent"] != tc.in.TimeSpent {
					t.Fatalf("body.timeSpent = %#v, want %q", gotBody["timeSpent"], tc.in.TimeSpent)
				}
				if gotBody["started"] != tc.wantStarted {
					t.Fatalf("body.started = %#v, want %q", gotBody["started"], tc.wantStarted)
				}

				if tc.wantComment == nil {
					if _, exists := gotBody["comment"]; exists {
						t.Fatalf("body must omit comment when nil, got %#v", gotBody)
					}
				} else if gotBody["comment"] != *tc.wantComment {
					t.Fatalf("body.comment = %#v, want %q", gotBody["comment"], *tc.wantComment)
				}

				if tc.wantVis == nil {
					if _, exists := gotBody["visibility"]; exists {
						t.Fatalf("body must omit visibility when nil, got %#v", gotBody)
					}
				} else {
					vis, ok := gotBody["visibility"].(map[string]any)
					if !ok || vis["type"] != tc.wantVis.Type || vis["value"] != tc.wantVis.Value {
						t.Fatalf("body.visibility = %#v, want %+v", gotBody["visibility"], tc.wantVis)
					}
				}
			})
		}
	})

	t.Run("missing_id_in_201_returns_invalid_response", func(t *testing.T) {
		for _, respBody := range []string{`{}`, ``} {
			c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(respBody))
			})
			_, err := c.AddWorklog(ctx, "PROJ-123", AddWorklogInput{
				TimeSpent: "30m",
				Started:   time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
			})
			ce := assertCLIError(t, err, output.ExitError, "invalid_response")
			assertNoCLIFlags(t, ce)
		}
	})

	t.Run("invalid_adjust_rejects_with_zero_http_requests", func(t *testing.T) {
		var hits int
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.WriteHeader(http.StatusCreated)
		})

		badAdjusts := []AdjustEstimate{
			{Mode: "bogus"},
			{Mode: "new"},
			{Mode: "manual"},
			{Mode: "", NewEstimate: "2h"},
			{Mode: "auto", NewEstimate: "2h"},
			{Mode: "auto", ReduceBy: "30m"},
			{Mode: "auto", IncreaseBy: "30m"},
			{Mode: "leave", NewEstimate: "2h"},
			{Mode: "leave", ReduceBy: "30m"},
			{Mode: "leave", IncreaseBy: "30m"},
			{Mode: "new", NewEstimate: "2h", ReduceBy: "30m"},
			{Mode: "new", NewEstimate: "2h", IncreaseBy: "30m"},
			{Mode: "manual", ReduceBy: "30m", NewEstimate: "2h"},
			{Mode: "manual", ReduceBy: "30m", IncreaseBy: "30m"},
		}
		for _, adj := range badAdjusts {
			_, err := c.AddWorklog(ctx, "PROJ-123", AddWorklogInput{
				TimeSpent: "30m",
				Started:   time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
				Adjust:    adj,
			})
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_adjust_estimate")
			assertNoCLIFlags(t, ce)
		}
		_, err := c.AddWorklog(ctx, "PROJ-123", AddWorklogInput{
			TimeSpent: "   ",
			Started:   time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		})
		assertNoCLIFlags(t, assertCLIError(t, err, output.ExitUsage, "invalid_duration"))

		_, err = c.AddWorklog(ctx, "PROJ-123", AddWorklogInput{
			TimeSpent: "30m",
		})
		assertNoCLIFlags(t, assertCLIError(t, err, output.ExitUsage, "invalid_started"))

		if hits != 0 {
			t.Fatalf("invalid AddWorklog inputs triggered %d HTTP requests, want 0", hits)
		}
	})
}

func TestEditWorklog(t *testing.T) {
	ctx := context.Background()
	locPlus3 := time.FixedZone("UTC+3", 3*3600)

	t.Run("rejects_manual_and_invalid_worklog_id_with_zero_http_requests", func(t *testing.T) {
		var hits int
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.WriteHeader(http.StatusOK)
		})

		// manual mode rejected before HTTP
		for _, mode := range []string{"manual", "MANUAL", " manual "} {
			_, err := c.EditWorklog(ctx, "PROJ-123", "10421", EditWorklogInput{
				TimeSpent: strPtr("1h"),
				Adjust:    AdjustEstimate{Mode: mode, ReduceBy: "30m"},
			})
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_adjust_estimate")
			assertNoCLIFlags(t, ce)
		}

		// mismatched estimate fields rejected before HTTP
		for _, badAdj := range []AdjustEstimate{
			{Mode: "", NewEstimate: "2h"},
			{Mode: "auto", NewEstimate: "2h"},
			{Mode: "auto", ReduceBy: "30m"},
			{Mode: "auto", IncreaseBy: "30m"},
			{Mode: "leave", NewEstimate: "2h"},
			{Mode: "leave", ReduceBy: "30m"},
			{Mode: "leave", IncreaseBy: "30m"},
			{Mode: "new", NewEstimate: "2h", ReduceBy: "30m"},
			{Mode: "new", NewEstimate: "2h", IncreaseBy: "30m"},
		} {
			_, err := c.EditWorklog(ctx, "PROJ-123", "10421", EditWorklogInput{
				TimeSpent: strPtr("1h"),
				Adjust:    badAdj,
			})
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_adjust_estimate")
			assertNoCLIFlags(t, ce)
		}

		// invalid worklog ID rejected before HTTP
		for _, badID := range []string{"..", ".", "", "12/34", "abc"} {
			_, err := c.EditWorklog(ctx, "PROJ-123", badID, EditWorklogInput{
				TimeSpent: strPtr("1h"),
			})
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_worklog_id")
			assertNoCLIFlags(t, ce)
		}

		// empty update rejected before HTTP
		_, err := c.EditWorklog(ctx, "PROJ-123", "10421", EditWorklogInput{})
		ce := assertCLIError(t, err, output.ExitUsage, "no_changes")
		assertNoCLIFlags(t, ce)

		// blank TimeSpent or zero Started rejected before HTTP
		_, err = c.EditWorklog(ctx, "PROJ-123", "10421", EditWorklogInput{TimeSpent: strPtr("  ")})
		assertNoCLIFlags(t, assertCLIError(t, err, output.ExitUsage, "invalid_duration"))

		_, err = c.EditWorklog(ctx, "PROJ-123", "10421", EditWorklogInput{Started: timePtr(time.Time{})})
		assertNoCLIFlags(t, assertCLIError(t, err, output.ExitUsage, "invalid_started"))

		if hits != 0 {
			t.Fatalf("rejected EditWorklog triggered %d HTTP requests, want 0", hits)
		}
	})

	t.Run("sends_only_non_nil_fields_and_preserves_empty_comment_and_visibility", func(t *testing.T) {
		cases := []struct {
			name        string
			in          EditWorklogInput
			wantQuery   url.Values
			wantKeys    []string
			wantComment *string
			wantStarted string
		}{
			{
				name: "default_auto_adjust_estimate",
				in: EditWorklogInput{
					TimeSpent: strPtr("45m"),
				},
				wantQuery: url.Values{"adjustEstimate": {"auto"}},
				wantKeys:  []string{"timeSpent"},
			},
			{
				name: "explicit_auto_adjust_estimate",
				in: EditWorklogInput{
					TimeSpent: strPtr("45m"),
					Adjust:    AdjustEstimate{Mode: "auto"},
				},
				wantQuery: url.Values{"adjustEstimate": {"auto"}},
				wantKeys:  []string{"timeSpent"},
			},
			{
				name: "omit_comment_keep_visibility_and_leave",
				in: EditWorklogInput{
					TimeSpent:  strPtr("1h"),
					Visibility: &Visibility{Type: "role", Value: "Developers"},
					Adjust:     AdjustEstimate{Mode: "leave"},
				},
				wantQuery: url.Values{"adjustEstimate": {"leave"}},
				wantKeys:  []string{"timeSpent", "visibility"},
			},
			{
				name: "clear_comment_with_empty_string",
				in: EditWorklogInput{
					Comment: strPtr(""),
					Adjust:  AdjustEstimate{Mode: "leave"},
				},
				wantQuery:   url.Values{"adjustEstimate": {"leave"}},
				wantKeys:    []string{"comment"},
				wantComment: strPtr(""),
			},
			{
				name: "update_started_and_new_estimate",
				in: EditWorklogInput{
					Started: timePtr(time.Date(2026, 12, 24, 9, 30, 0, 0, locPlus3)),
					Comment: strPtr("Updated note"),
					Adjust:  AdjustEstimate{Mode: "new", NewEstimate: "1h 30m"},
				},
				wantQuery:   url.Values{"adjustEstimate": {"new"}, "newEstimate": {"1h 30m"}},
				wantKeys:    []string{"comment", "started"},
				wantComment: strPtr("Updated note"),
				wantStarted: "2026-12-24T09:30:00.000+0300",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var gotMethod, gotPath string
				var gotQuery url.Values
				var gotBody map[string]any

				c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
					gotMethod = r.Method
					gotPath = r.URL.Path
					gotQuery = r.URL.Query()
					b, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(b, &gotBody)

					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{
						"id": "10421",
						"issueId": "10001",
						"started": "2026-12-24T09:30:00.000+0300",
						"timeSpent": "1h",
						"timeSpentSeconds": 3600
					}`))
				})

				wl, err := c.EditWorklog(ctx, "PROJ-123", "10421", tc.in)
				if err != nil {
					t.Fatalf("EditWorklog: %v", err)
				}
				if wl.ID != "10421" {
					t.Fatalf("wl.ID = %q, want 10421", wl.ID)
				}
				if gotMethod != http.MethodPut || gotPath != "/rest/api/2/issue/PROJ-123/worklog/10421" {
					t.Fatalf("request = %s %s", gotMethod, gotPath)
				}
				if gotQuery.Encode() != tc.wantQuery.Encode() {
					t.Fatalf("query = %q, want %q", gotQuery.Encode(), tc.wantQuery.Encode())
				}
				assertNoAdjustKeysInBody(t, gotBody)

				gotKeys := make([]string, 0, len(gotBody))
				for k := range gotBody {
					gotKeys = append(gotKeys, k)
				}
				slices.Sort(gotKeys)
				if !slices.Equal(gotKeys, tc.wantKeys) {
					t.Fatalf("body keys = %q, want %q (body=%#v)", gotKeys, tc.wantKeys, gotBody)
				}
				if tc.wantComment != nil && gotBody["comment"] != *tc.wantComment {
					t.Fatalf("body.comment = %#v, want %q", gotBody["comment"], *tc.wantComment)
				}
				if tc.wantStarted != "" && gotBody["started"] != tc.wantStarted {
					t.Fatalf("body.started = %#v, want %q", gotBody["started"], tc.wantStarted)
				}
			})
		}
	})

	t.Run("missing_id_in_200_returns_invalid_response", func(t *testing.T) {
		for _, respBody := range []string{`{}`, ``} {
			c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(respBody))
			})
			_, err := c.EditWorklog(ctx, "PROJ-123", "10421", EditWorklogInput{Comment: strPtr("x")})
			ce := assertCLIError(t, err, output.ExitError, "invalid_response")
			assertNoCLIFlags(t, ce)
		}
	})
}

func TestDeleteWorklog(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects_invalid_worklog_id_and_adjust_with_zero_http_requests", func(t *testing.T) {
		var hits int
		c := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.WriteHeader(http.StatusNoContent)
		})

		for _, badID := range []string{"..", ".", "", "12/34", "abc"} {
			err := c.DeleteWorklog(ctx, "PROJ-123", badID, DeleteWorklogInput{})
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_worklog_id")
			assertNoCLIFlags(t, ce)
		}
		for _, badAdj := range []AdjustEstimate{
			{Mode: "bogus"},
			{Mode: "new"},
			{Mode: "manual"},
			{Mode: "", NewEstimate: "2h"},
			{Mode: "auto", NewEstimate: "2h"},
			{Mode: "auto", ReduceBy: "30m"},
			{Mode: "auto", IncreaseBy: "30m"},
			{Mode: "leave", NewEstimate: "2h"},
			{Mode: "leave", ReduceBy: "30m"},
			{Mode: "leave", IncreaseBy: "30m"},
			{Mode: "new", NewEstimate: "2h", ReduceBy: "30m"},
			{Mode: "new", NewEstimate: "2h", IncreaseBy: "30m"},
			{Mode: "manual", IncreaseBy: "30m", NewEstimate: "2h"},
			{Mode: "manual", IncreaseBy: "30m", ReduceBy: "30m"},
		} {
			err := c.DeleteWorklog(ctx, "PROJ-123", "10421", DeleteWorklogInput{Adjust: badAdj})
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_adjust_estimate")
			assertNoCLIFlags(t, ce)
		}
		if hits != 0 {
			t.Fatalf("rejected DeleteWorklog triggered %d HTTP requests, want 0", hits)
		}
	})

	t.Run("sends_delete_with_query_params_and_requires_204", func(t *testing.T) {
		cases := []struct {
			name      string
			adjust    AdjustEstimate
			wantQuery url.Values
		}{
			{"default_auto", AdjustEstimate{}, url.Values{"adjustEstimate": {"auto"}}},
			{"explicit_auto", AdjustEstimate{Mode: "auto"}, url.Values{"adjustEstimate": {"auto"}}},
			{"leave", AdjustEstimate{Mode: "leave"}, url.Values{"adjustEstimate": {"leave"}}},
			{"new", AdjustEstimate{Mode: "new", NewEstimate: "2h"}, url.Values{"adjustEstimate": {"new"}, "newEstimate": {"2h"}}},
			{"manual", AdjustEstimate{Mode: "manual", IncreaseBy: "30m"}, url.Values{"adjustEstimate": {"manual"}, "increaseBy": {"30m"}}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var gotMethod, gotPath string
				var gotQuery url.Values
				c := newWorklogTestClient(t, func(w http.ResponseWriter, r *http.Request) {
					gotMethod = r.Method
					gotPath = r.URL.Path
					gotQuery = r.URL.Query()
					w.WriteHeader(http.StatusNoContent)
				})

				if err := c.DeleteWorklog(ctx, "PROJ-123", "10421", DeleteWorklogInput{Adjust: tc.adjust}); err != nil {
					t.Fatalf("DeleteWorklog: %v", err)
				}
				if gotMethod != http.MethodDelete || gotPath != "/rest/api/2/issue/PROJ-123/worklog/10421" {
					t.Fatalf("request = %s %s", gotMethod, gotPath)
				}
				if gotQuery.Encode() != tc.wantQuery.Encode() {
					t.Fatalf("query = %q, want %q", gotQuery.Encode(), tc.wantQuery.Encode())
				}
			})
		}

		// Unexpected 200 instead of 204 must error.
		c200 := newWorklogTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		err := c200.DeleteWorklog(ctx, "PROJ-123", "10421", DeleteWorklogInput{})
		ce := assertCLIError(t, err, output.ExitError, "unexpected_status")
		assertNoCLIFlags(t, ce)
	})
}
