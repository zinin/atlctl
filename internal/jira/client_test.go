package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "jira", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestGetIssueWithPaginationRemoteLinksAndCustomFields(t *testing.T) {
	var requestedFieldsQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/field":
			_, _ = w.Write(readFixture(t, "fields.json"))
		case "/rest/api/2/issue/PROJ-123":
			requestedFieldsQuery = r.URL.Query().Get("fields")
			_, _ = w.Write(readFixture(t, "issue_full.json"))
		case "/rest/api/2/issue/PROJ-123/remotelink":
			_, _ = w.Write(readFixture(t, "remotelinks.json"))
		case "/rest/api/2/issue/PROJ-123/comment":
			if r.URL.Query().Get("startAt") == "2" {
				_, _ = w.Write(readFixture(t, "comments_page2.json"))
			} else {
				_, _ = w.Write(readFixture(t, "comments_page1.json"))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	issue, err := c.GetIssue(context.Background(), "PROJ-123", GetIssueOptions{
		ExtraFields:  []string{"Epic Link", "customfield_10200"},
		CommentLimit: 2,
	})
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if !strings.Contains(requestedFieldsQuery, "customfield_10100") || !strings.Contains(requestedFieldsQuery, "customfield_10200") {
		t.Fatalf("expected resolved customfield IDs in fields query, got %q", requestedFieldsQuery)
	}
	if issue.Key != "PROJ-123" || issue.Summary != "Upload fails for files with spaces" || issue.Assignee == nil || issue.Assignee.Username != "ipetrov" {
		t.Fatalf("unexpected issue metadata: %+v", issue)
	}
	if issue.CustomFields["Epic Link"] != "PROJ-50" || issue.CustomFields["Severity"] != "High" {
		t.Fatalf("unexpected custom fields: %+v", issue.CustomFields)
	}
	if len(issue.Links) != 1 || issue.Links[0].Phrase != "blocks" || issue.Links[0].Issue.Key != "PROJ-124" {
		t.Fatalf("unexpected links: %+v", issue.Links)
	}
	if len(issue.RemoteLinks) != 1 || issue.RemoteLinks[0].Title != "Page" {
		t.Fatalf("unexpected remote links: %+v", issue.RemoteLinks)
	}
	// CommentLimit=2 out of total=3 must return the LAST 2 comments (20002, 20003) in chronological order.
	if issue.Comments.Total != 3 || issue.Comments.Shown != 2 || len(issue.Comments.Items) != 2 {
		t.Fatalf("unexpected comments page: %+v", issue.Comments)
	}
	if issue.Comments.Items[0].ID != "20002" || issue.Comments.Items[1].ID != "20003" {
		t.Fatalf("expected last 2 comments [20002, 20003], got [%s, %s]", issue.Comments.Items[0].ID, issue.Comments.Items[1].ID)
	}

	// Verify FormatFieldValue rules.
	if got := FormatFieldValue(map[string]any{"value": "High"}); got != "High" {
		t.Fatalf("option format = %q", got)
	}
	if got := FormatFieldValue(map[string]any{"displayName": "Max Volkov", "name": "mvolkov"}); got != "Max Volkov (mvolkov)" {
		t.Fatalf("user format = %q", got)
	}
	if got := FormatFieldValue([]any{map[string]any{"name": "1.4"}, map[string]any{"name": "1.5"}}); got != "1.4, 1.5" {
		t.Fatalf("slice format = %q", got)
	}
}

func TestSearchUsesPostSearchAndPaginatesUpToLimit(t *testing.T) {
	var seenMethod, seenPath string
	var seenValidate bool
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/field" {
			_, _ = w.Write(readFixture(t, "fields.json"))
			return
		}
		seenMethod = r.Method
		seenPath = r.URL.Path
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenValidate, _ = body["validateQuery"].(bool)
		calls++
		if calls == 1 {
			_, _ = w.Write(readFixture(t, "search.json"))
			return
		}
		_, _ = w.Write([]byte(`{"startAt":2,"maxResults":2,"total":3,"issues":[{"key":"PROJ-125","fields":{"summary":"Third","issuetype":{"name":"Task"},"status":{"name":"Done"},"priority":{"name":"Low"},"updated":"2026-11-28T08:00:00.000+0300"}}]}`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	res, err := c.Search(context.Background(), SearchOptions{JQL: "project = PROJ", Limit: 3, ExtraFields: []string{"Epic Link"}})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if seenMethod != http.MethodPost || seenPath != "/rest/api/2/search" || !seenValidate {
		t.Fatalf("search request mismatch: %s %s validate=%v", seenMethod, seenPath, seenValidate)
	}
	if res.Total != 3 || len(res.Issues) != 3 || res.Issues[2].Key != "PROJ-125" {
		t.Fatalf("unexpected search pagination result: %+v", res)
	}
	if res.Issues[0].ExtraFields["Epic Link"] != "PROJ-50" {
		t.Fatalf("expected extra field Epic Link, got %+v", res.Issues[0].ExtraFields)
	}
}

func TestServerInfoMyselfProjectsAndAttachments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/serverInfo":
			_, _ = w.Write([]byte(`{"baseUrl":"https://jira.example.com","version":"10.3.2","deploymentType":"Server"}`))
		case "/rest/api/2/myself":
			_, _ = w.Write([]byte(`{"name":"ipetrov","key":"JIRAUSER1001","displayName":"Ivan Petrov","active":true}`))
		case "/rest/api/2/project":
			_, _ = w.Write([]byte(`[{"key":"PROJ"},{"key":"OPS"}]`))
		case "/rest/api/2/issue/PROJ-123":
			_, _ = w.Write(readFixture(t, "issue_full.json"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	si, err := c.ServerInfo(ctx, false)
	if err != nil || si.Version != "10.3.2" || si.BaseURL != "https://jira.example.com" {
		t.Fatalf("ServerInfo = %+v err=%v", si, err)
	}
	me, err := c.Myself(ctx)
	if err != nil || me.Username != "ipetrov" {
		t.Fatalf("Myself = %+v err=%v", me, err)
	}
	projs, err := c.Projects(ctx)
	if err != nil || len(projs) != 2 || projs[0] != "PROJ" {
		t.Fatalf("Projects = %v err=%v", projs, err)
	}
	atts, err := c.GetAttachments(ctx, "PROJ-123")
	if err != nil || len(atts) != 2 || !strings.HasPrefix(atts[0].ContentURL, srv.URL+"/secure/attachment/10500/") {
		t.Fatalf("GetAttachments = %+v err=%v", atts, err)
	}
}

func TestMyselfEmptyJSONReturnsExitPermission(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	u, err := c.Myself(context.Background())
	if u != nil || output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("Myself({}) = u=%v err=%v (exit %d), want nil and ExitPermission", u, err, output.ExitCodeOf(err))
	}
}

func TestGetCommentsJumpsToLastWindow(t *testing.T) {
	const total = 350
	var requestedStarts []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startAt, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
		maxResults, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
		requestedStarts = append(requestedStarts, startAt)
		end := startAt + maxResults
		if end > total {
			end = total
		}
		var comments []map[string]any
		for i := startAt; i < end; i++ {
			comments = append(comments, map[string]any{
				"id":      strconv.Itoa(i),
				"body":    fmt.Sprintf("comment-%d", i),
				"created": "2026-11-28T10:00:00.000+0300",
				"updated": "2026-11-28T10:00:00.000+0300",
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"startAt":    startAt,
			"maxResults": maxResults,
			"total":      total,
			"comments":   comments,
		})
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	page, err := c.GetComments(context.Background(), "PROJ-1", 100, false)
	if err != nil {
		t.Fatalf("GetComments: %v", err)
	}
	if len(requestedStarts) != 2 || requestedStarts[0] != 0 || requestedStarts[1] != 250 {
		t.Fatalf("requestedStarts = %v, want [0 250]", requestedStarts)
	}
	if page.Total != 350 || page.Shown != 100 || len(page.Items) != 100 {
		t.Fatalf("page counts = total:%d shown:%d len:%d", page.Total, page.Shown, len(page.Items))
	}
	for i := 0; i < 100; i++ {
		wantID := strconv.Itoa(250 + i)
		if page.Items[i].ID != wantID {
			t.Fatalf("item[%d].ID = %q, want %q", i, page.Items[i].ID, wantID)
		}
	}
}

func TestJSONSchemaPreservesEmptySpecFields(t *testing.T) {
	issue := Issue{
		Key:          "PROJ-1",
		Assignee:     &User{Username: "jdoe", DisplayName: "John Doe"},
		Parent:       &IssueRef{Key: "PROJ-0"},
		Subtasks:     []IssueRef{{Key: "PROJ-2"}},
		Links:        []IssueLink{{ID: "1", Issue: IssueRef{Key: "PROJ-3"}}},
		RemoteLinks:  []RemoteLink{{ID: "10", Title: "Doc", URL: "https://example.com"}},
		Attachments:  []Attachment{},
		CustomFields: map[string]string{},
		Comments:     CommentsPage{Items: []Comment{}},
	}
	b, err := json.Marshal(issue)
	if err != nil {
		t.Fatalf("marshal issue: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal issue: %v", err)
	}
	for _, k := range []string{"status_category", "priority"} {
		if _, ok := m[k]; !ok {
			t.Errorf("Issue JSON missing key %q: %s", k, string(b))
		}
	}
	assignee := m["assignee"].(map[string]any)
	if _, ok := assignee["key"]; !ok {
		t.Errorf("User JSON missing key 'key': %s", string(b))
	}
	parent := m["parent"].(map[string]any)
	for _, k := range []string{"summary", "status"} {
		if _, ok := parent[k]; !ok {
			t.Errorf("IssueRef JSON missing key %q: %s", k, string(b))
		}
	}
	rl := m["remote_links"].([]any)[0].(map[string]any)
	for _, k := range []string{"relationship", "application"} {
		if _, ok := rl[k]; !ok {
			t.Errorf("RemoteLink JSON missing key %q: %s", k, string(b))
		}
	}

	sb, err := json.Marshal(SearchItem{Key: "PROJ-1"})
	if err != nil {
		t.Fatalf("marshal search item: %v", err)
	}
	var sm map[string]any
	_ = json.Unmarshal(sb, &sm)
	if _, ok := sm["priority"]; !ok {
		t.Errorf("SearchItem JSON missing key 'priority': %s", string(sb))
	}
}

func TestGetIssueSurfacesRemoteLinksError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/issue/PROJ-123":
			_, _ = w.Write(readFixture(t, "issue_full.json"))
		case "/rest/api/2/issue/PROJ-123/remotelink":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errorMessages":["remote links disabled"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	issue, err := c.GetIssue(context.Background(), "PROJ-123", GetIssueOptions{CommentLimit: 0})
	if err != nil {
		t.Fatalf("GetIssue should succeed when remotelink fails: %v", err)
	}
	if issue.RemoteLinks == nil || len(issue.RemoteLinks) != 0 {
		t.Fatalf("expected empty non-nil RemoteLinks, got %#v", issue.RemoteLinks)
	}
	if !strings.Contains(issue.RemoteLinksError, "403") || !strings.Contains(issue.RemoteLinksError, "remote links disabled") {
		t.Fatalf("unexpected RemoteLinksError = %q", issue.RemoteLinksError)
	}
}

func TestDuplicateCustomFieldNamesAmbiguityAndDisambiguation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/field":
			_, _ = w.Write([]byte(`[
				{"id":"customfield_B","name":"Team","custom":true},
				{"id":"customfield_A","name":"Team","custom":true},
				{"id":"customfield_U","name":"Unique Field","custom":true}
			]`))
		case "/rest/api/2/issue/PROJ-1":
			_, _ = w.Write([]byte(`{
				"id":"1",
				"key":"PROJ-1",
				"names":{
					"customfield_A":"Team",
					"customfield_B":"Team",
					"customfield_U":"Unique Field"
				},
				"fields":{
					"summary":"Duplicate fields",
					"issuetype":{"name":"Task"},
					"status":{"name":"Open"},
					"customfield_A":"Platform",
					"customfield_B":"Payments",
					"customfield_U":"Solo"
				}
			}`))
		case "/rest/api/2/issue/PROJ-1/remotelink":
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	// 1. --fields with a duplicate name returns ExitUsage (2) ambiguous_field listing both IDs sorted ascending.
	_, err := c.GetIssue(ctx, "PROJ-1", GetIssueOptions{ExtraFields: []string{"Team"}, CommentLimit: 0})
	var ce *output.CLIError
	if !errors.As(err, &ce) || ce.ExitCode != output.ExitUsage || ce.Code != "ambiguous_field" {
		t.Fatalf("expected ExitUsage ambiguous_field, got err=%v", err)
	}
	if !strings.Contains(ce.Message, "customfield_A, customfield_B") || !strings.Contains(ce.Hint, "field ID") {
		t.Fatalf("unexpected ambiguous_field error: msg=%q hint=%q", ce.Message, ce.Hint)
	}

	// 2. --fields with a specific ID works and uses the plain name when only one is included.
	single, err := c.GetIssue(ctx, "PROJ-1", GetIssueOptions{ExtraFields: []string{"customfield_A"}, CommentLimit: 0})
	if err != nil {
		t.Fatalf("GetIssue with explicit ID failed: %v", err)
	}
	if single.CustomFields["Team"] != "Platform" || len(single.CustomFields) != 1 {
		t.Fatalf("unexpected single custom fields: %+v", single.CustomFields)
	}

	// 3. --fields with both IDs sharing a name disambiguates both with (<id>) while unique keeps plain name.
	both, err := c.GetIssue(ctx, "PROJ-1", GetIssueOptions{
		ExtraFields:  []string{"customfield_A", "customfield_B", "Unique Field"},
		CommentLimit: 0,
	})
	if err != nil {
		t.Fatalf("GetIssue with both IDs failed: %v", err)
	}
	if both.CustomFields["Team (customfield_A)"] != "Platform" ||
		both.CustomFields["Team (customfield_B)"] != "Payments" ||
		both.CustomFields["Unique Field"] != "Solo" ||
		len(both.CustomFields) != 3 {
		t.Fatalf("unexpected requested custom fields: %+v", both.CustomFields)
	}

	// 4. --all-fields returns both values under "Team (customfield_A)" and "Team (customfield_B)"
	// and keeps "Unique Field" plain, deterministically across repeated runs.
	var wantKeys = []string{"Team (customfield_A)", "Team (customfield_B)", "Unique Field"}
	for run := 0; run < 10; run++ {
		all, err := c.GetIssue(ctx, "PROJ-1", GetIssueOptions{AllFields: true, CommentLimit: 0})
		if err != nil {
			t.Fatalf("run %d AllFields failed: %v", run, err)
		}
		gotKeys := make([]string, 0, len(all.CustomFields))
		for k := range all.CustomFields {
			gotKeys = append(gotKeys, k)
		}
		slices.Sort(gotKeys)
		if !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("run %d keys = %v, want %v", run, gotKeys, wantKeys)
		}
		if all.CustomFields["Team (customfield_A)"] != "Platform" ||
			all.CustomFields["Team (customfield_B)"] != "Payments" ||
			all.CustomFields["Unique Field"] != "Solo" {
			t.Fatalf("run %d values mismatch: %+v", run, all.CustomFields)
		}
	}
}

func TestSearchCustomFieldsMirrorExtraFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/field" {
			_, _ = w.Write(readFixture(t, "fields.json"))
			return
		}
		_, _ = w.Write(readFixture(t, "search.json"))
	}))
	defer srv.Close()
	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	res, err := c.Search(context.Background(), SearchOptions{JQL: "project = PROJ", Limit: 1, ExtraFields: []string{"Epic Link"}})
	if err != nil {
		t.Fatal(err)
	}
	it := res.Issues[0]
	if it.CustomFields["Epic Link"] != "PROJ-50" || !maps.Equal(it.CustomFields, it.ExtraFields) {
		t.Fatalf("custom_fields must mirror extra_fields: %+v vs %+v", it.CustomFields, it.ExtraFields)
	}
	it.CustomFields["Epic Link"] = "changed"
	if it.ExtraFields["Epic Link"] != "PROJ-50" {
		t.Fatal("custom_fields must be a separate map copy")
	}
	res, err = c.Search(context.Background(), SearchOptions{JQL: "project = PROJ", Limit: 1})
	if err != nil || res.Issues[0].CustomFields != nil || res.Issues[0].ExtraFields != nil {
		t.Fatalf("without extra fields both maps must be nil: %+v err=%v", res.Issues[0], err)
	}
}
