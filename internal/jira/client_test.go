package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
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
	var seenValidate string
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
		seenValidate, _ = body["validateQuery"].(string)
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
	if seenMethod != http.MethodPost || seenPath != "/rest/api/2/search" || seenValidate != "strict" {
		t.Fatalf("search request mismatch: %s %s validate=%q", seenMethod, seenPath, seenValidate)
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
