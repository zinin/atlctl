package jira

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func newHistoryTestClient(t *testing.T, issueJSON string) (*Client, *[]string) {
	t.Helper()
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/field":
			_, _ = w.Write(readFixture(t, "history_fields.json"))
		case "/rest/api/2/issue/PROJ-123":
			_, _ = w.Write([]byte(issueJSON))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	return New(hc), &reqs
}

func historyIDs(h *IssueHistory) []string {
	out := []string{}
	for _, r := range h.Histories {
		out = append(out, r.ID)
	}
	return out
}

func historyPairs(h *IssueHistory) []string {
	out := []string{}
	for _, r := range h.Histories {
		for _, it := range r.Items {
			out = append(out, r.ID+":"+it.Field)
		}
	}
	return out
}

func TestGetIssueHistoryNormalizesSortsAndDerivesIDs(t *testing.T) {
	c, reqs := newHistoryTestClient(t, string(readFixture(t, "history_issue.json")))
	h, err := c.GetIssueHistory(context.Background(), "PROJ-123", HistoryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/rest/api/2/issue/PROJ-123?expand=changelog&fields=summary", "/rest/api/2/field"}; !slices.Equal(*reqs, want) {
		t.Fatalf("requests = %q, want %q", *reqs, want)
	}
	if h.Key != "PROJ-123" || h.Summary != "Upload fails for files with spaces" || h.Total != 7 || h.Shown != 7 || h.Truncated {
		t.Fatalf("header fields: %+v", h)
	}
	if got := historyIDs(h); !slices.Equal(got, []string{"10001", "10002", "10003", "10004", "10005", "10006", "10007"}) {
		t.Fatalf("order = %q", got)
	}
	if h.Histories[3].Created != "2026-12-01T09:12:45+03:00" || h.Histories[1].Author != nil || h.Histories[2].Author != nil {
		t.Fatalf("created/author normalization: %+v", h.Histories[1:4])
	}
	if a := h.Histories[3].Author; a == nil || a.Username != "osidorov" || a.Active {
		t.Fatalf("inactive author: %+v", a)
	}
	if h.Histories[6].Items == nil || len(h.Histories[6].Items) != 0 {
		t.Fatal("empty items must be a non-nil empty slice")
	}
	ids := map[string]string{}
	for _, r := range h.Histories {
		for _, it := range r.Items {
			ids[it.Field] = it.FieldID
		}
	}
	want := map[string]string{
		"status": "status", "assignee": "assignee", "Sprint": "customfield_10104", "Fix Version": "fixVersions",
		"Link": "issuelinks", "Old Due Window": "", "description": "description", "Due Window": "customfield_10500",
		"Team": "", "environment": "environment", "Environment": "customfield_10700", "WorklogId": "worklog",
		"WorklogTimeSpent": "worklog", "Готовность, %": "customfield_10800", "Workflow": "", "priority": "priority",
	}
	if !maps.Equal(ids, want) {
		t.Fatalf("field ids = %v, want %v", ids, want)
	}
	assignee := h.Histories[0].Items[1]
	priority := h.Histories[5].Items[6]
	if assignee.From != "" || assignee.FromString != "" || priority.FromString != "" || priority.From != "3" {
		t.Fatalf("null/empty values: %+v %+v", assignee, priority)
	}
	wantDesc := "Reproduced on *develop* with {{a b.txt}}.\nSteps:\n1. Upload a file whose name contains spaces\n2. Observe HTTP 500 from the upload endpoint"
	if got := h.Histories[3].Items[1].ToString; got != wantDesc {
		t.Fatalf("description toString = %q, want %q", got, wantDesc)
	}
}

func TestGetIssueHistoryFieldFilterAndDiagnostics(t *testing.T) {
	fixture := string(readFixture(t, "history_issue.json"))
	cases := []struct {
		name      string
		fields    []string
		pairs     []string
		unknown   []string
		shared    []SharedName
		ambiguous []AmbiguousSpec
		unmatched []string
	}{
		{"current name hints old name", []string{"Due Window"}, []string{"10005:Due Window"}, []string{"Old Due Window"}, nil, nil, nil},
		{"id hints old name", []string{"customfield_10500"}, []string{"10005:Due Window"}, []string{"Old Due Window"}, nil, nil, nil},
		{"old and new names", []string{"Old Due Window,Due Window"}, []string{"10004:Old Due Window", "10005:Due Window"}, nil, nil, nil, nil},
		{"shared name via id", []string{"customfield_10601"}, []string{"10005:Team"}, []string{"Old Due Window"},
			[]SharedName{{Name: "Team", FieldIDs: []string{"customfield_10601", "customfield_10602"}}}, nil, nil},
		{"system vs custom ambiguity", []string{"Environment"}, []string{"10006:environment", "10006:Environment"}, []string{"Old Due Window"},
			nil, []AmbiguousSpec{{Spec: "Environment", FieldIDs: []string{"customfield_10700", "environment"}}}, nil},
		{"system only", []string{"environment"}, []string{"10006:environment"}, nil, nil, nil, nil},
		{"exact id followed by broader cased name", []string{"environment", "Environment"}, []string{"10006:environment", "10006:Environment"}, []string{"Old Due Window"},
			nil, []AmbiguousSpec{{Spec: "Environment", FieldIDs: []string{"customfield_10700", "environment"}}}, nil},
		{"comma-separated exact id and broader cased name", []string{"environment,Environment"}, []string{"10006:environment", "10006:Environment"}, []string{"Old Due Window"},
			nil, []AmbiguousSpec{{Spec: "Environment", FieldIDs: []string{"customfield_10700", "environment"}}}, nil},
		{"typo", []string{"Stauts"}, []string{}, []string{"Old Due Window"}, nil, nil, []string{"Stauts"}},
		{"pseudo field", []string{"Workflow"}, []string{"10006:Workflow"}, nil, nil, nil, nil},
		{"comma inside a field name", []string{"Готовность, %"}, []string{"10006:Готовность, %"}, []string{"Old Due Window"}, nil, nil, nil},
		{"duplicates collapse", []string{"status", "Status"}, []string{"10001:status"}, nil, nil, nil, nil},
		{"id and history name overlap", []string{"fixVersions", "Fix Version"}, []string{"10003:Fix Version"}, nil, nil, nil, nil},
	}
	for _, tc := range cases {
		c, _ := newHistoryTestClient(t, fixture)
		h, err := c.GetIssueHistory(context.Background(), "PROJ-123", HistoryOptions{Fields: tc.fields})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		d := h.Diagnostics
		if got := historyPairs(h); !slices.Equal(got, tc.pairs) {
			t.Fatalf("%s: pairs = %q, want %q", tc.name, got, tc.pairs)
		}
		if !slices.Equal(d.UnknownCustomNames, tc.unknown) || !reflect.DeepEqual(d.SharedNames, tc.shared) ||
			!reflect.DeepEqual(d.AmbiguousFields, tc.ambiguous) || !slices.Equal(d.UnmatchedFields, tc.unmatched) {
			t.Fatalf("%s: diagnostics = %+v", tc.name, d)
		}
		if h.Total != 7 || h.Shown != len(h.Histories) {
			t.Fatalf("%s: total/shown = %d/%d", tc.name, h.Total, h.Shown)
		}
	}
}

func TestGetIssueHistoryAuthorsAndTimeFilters(t *testing.T) {
	fixture := string(readFixture(t, "history_issue.json"))
	cases := []struct {
		name      string
		opts      HistoryOptions
		ids       []string
		unmatched []string
	}{
		{"username", HistoryOptions{Authors: []string{"ipetrov"}}, []string{"10001", "10006", "10007"}, nil},
		{"key", HistoryOptions{Authors: []string{"JIRAUSER10200"}}, []string{"10005"}, nil},
		{"display name folded", HistoryOptions{Authors: []string{"anna smirnova"}}, []string{"10005"}, nil},
		{"inactive", HistoryOptions{Authors: []string{"osidorov"}}, []string{"10004"}, nil},
		{"several", HistoryOptions{Authors: []string{"ipetrov", "asmirnova"}}, []string{"10001", "10005", "10006", "10007"}, nil},
		{"comma is not split", HistoryOptions{Authors: []string{"ipetrov, asmirnova"}}, []string{}, []string{"ipetrov, asmirnova"}},
		{"author check uses the full history", HistoryOptions{Authors: []string{"asmirnova"}, Since: mustBound(t, "2026-12-03")}, []string{}, nil},
		{"day range", HistoryOptions{Since: mustBound(t, "2026-12-01"), Until: mustBound(t, "2026-12-02")}, []string{"10004", "10005"}, nil},
		{"until second includes millis", HistoryOptions{Until: mustBound(t, "2026-12-01T09:12:45+03:00")}, []string{"10001", "10002", "10003", "10004"}, nil},
		{"until wall minute", HistoryOptions{Until: mustBound(t, "2026-12-01 09:12")}, []string{"10001", "10002", "10003", "10004"}, nil},
		{"since wall minute", HistoryOptions{Since: mustBound(t, "2026-12-01T09:13")}, []string{"10005", "10006", "10007"}, nil},
	}
	for _, tc := range cases {
		c, _ := newHistoryTestClient(t, fixture)
		h, err := c.GetIssueHistory(context.Background(), "PROJ-123", tc.opts)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := historyIDs(h); !slices.Equal(got, tc.ids) || !slices.Equal(h.Diagnostics.UnmatchedAuthors, tc.unmatched) {
			t.Fatalf("%s: ids=%q unmatched=%q", tc.name, got, h.Diagnostics.UnmatchedAuthors)
		}
	}
}

func TestGetIssueHistoryEdgeResponses(t *testing.T) {
	ctx := context.Background()
	rec := func(id, created, items string) string {
		return `{"id":"` + id + `","created":"` + created + `","items":[` + items + `]}`
	}
	status := `{"field":"status","fieldtype":"jira","fromString":"Open","toString":"Done"}`
	issue := func(key, changelog string) string {
		return `{"key":"` + key + `","fields":{"summary":"S"}` + changelog + `}`
	}

	t.Run("missing changelog", func(t *testing.T) {
		c, reqs := newHistoryTestClient(t, issue("PROJ-123", ""))
		_, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.ExitCode != output.ExitError || ce.Code != "changelog_missing" {
			t.Fatalf("want changelog_missing exit 1, got %v", err)
		}
		if want := []string{"/rest/api/2/issue/PROJ-123?expand=changelog&fields=summary"}; !slices.Equal(*reqs, want) {
			t.Fatalf("missing changelog must not fetch /field; requests = %q", *reqs)
		}
	})
	t.Run("empty changelog object", func(t *testing.T) {
		c, reqs := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{}`))
		_, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.ExitCode != output.ExitError || ce.Code != "changelog_missing" {
			t.Fatalf("want changelog_missing exit 1, got %v", err)
		}
		if want := []string{"/rest/api/2/issue/PROJ-123?expand=changelog&fields=summary"}; !slices.Equal(*reqs, want) {
			t.Fatalf("empty changelog object must not fetch /field; requests = %q", *reqs)
		}
	})
	t.Run("null histories", func(t *testing.T) {
		c, reqs := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":0,"histories":null}`))
		_, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.ExitCode != output.ExitError || ce.Code != "changelog_missing" {
			t.Fatalf("want changelog_missing exit 1, got %v", err)
		}
		if want := []string{"/rest/api/2/issue/PROJ-123?expand=changelog&fields=summary"}; !slices.Equal(*reqs, want) {
			t.Fatalf("null histories must not fetch /field; requests = %q", *reqs)
		}
	})
	t.Run("issue error skips fields fetch", func(t *testing.T) {
		c, reqs := newHistoryTestClient(t, issue("PROJ-123", ""))
		_, err := c.GetIssueHistory(ctx, "PROJ-404", HistoryOptions{})
		if err == nil {
			t.Fatal("expected error for 404 issue")
		}
		if want := []string{"/rest/api/2/issue/PROJ-404?expand=changelog&fields=summary"}; !slices.Equal(*reqs, want) {
			t.Fatalf("failed issue GET must not fetch /field; requests = %q", *reqs)
		}
	})
	t.Run("truncated", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":5,"histories":[`+
			rec("1", "2026-12-01T10:00:00.000+0300", status)+`,`+rec("2", "2026-12-02T10:00:00.000+0300", status)+`]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if h.Total != 5 || !h.Truncated || h.Diagnostics.Fetched != 2 || h.Diagnostics.ReportedTotal != 5 {
			t.Fatalf("truncation: %+v", h)
		}
	})
	t.Run("total absent or smaller", func(t *testing.T) {
		for _, cl := range []string{`"histories":[`, `"total":0,"histories":[`} {
			c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{`+cl+rec("1", "2026-12-01T10:00:00.000+0300", status)+`]}`))
			h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if h.Total != 1 || h.Truncated {
				t.Fatalf("%s: total=%d truncated=%v", cl, h.Total, h.Truncated)
			}
		}
	})
	t.Run("empty history skips not-found checks", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":0,"histories":[]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Authors: []string{"nobody"}, Fields: []string{"Typo"}})
		if err != nil {
			t.Fatal(err)
		}
		if h.Histories == nil || h.Shown != 0 || len(h.Diagnostics.UnmatchedAuthors) != 0 || len(h.Diagnostics.UnmatchedFields) != 0 {
			t.Fatalf("empty history: %+v", h)
		}
	})
	t.Run("unparsed created", func(t *testing.T) {
		body := issue("PROJ-123", `,"changelog":{"total":3,"histories":[`+
			rec("3", "2026-12-03T10:00:00.000+0300", status)+`,`+
			rec("2", "2026-12-02T10:00:00.000+0300", status)+`,`+
			rec("1", "garbage", status)+`]}`)
		c, _ := newHistoryTestClient(t, body)
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(historyIDs(h), []string{"3", "2", "1"}) {
			t.Fatalf("no time filter keeps server order: %q", historyIDs(h))
		}
		c, _ = newHistoryTestClient(t, body)
		h, err = c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Since: mustBound(t, "2026-12-01")})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(historyIDs(h), []string{"3", "2"}) || h.Diagnostics.UnparsedDates != 1 {
			t.Fatalf("time filter drops unparsed records: %q %+v", historyIDs(h), h.Diagnostics)
		}
	})
	t.Run("moved key", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("NEW-5", `,"changelog":{"total":0,"histories":[]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if h.Key != "NEW-5" {
			t.Fatalf("key = %q, want NEW-5", h.Key)
		}
	})
	t.Run("empty response key falls back to requested key", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("", `,"changelog":{"total":0,"histories":[]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if h.Key != "PROJ-123" {
			t.Fatalf("key = %q, want PROJ-123", h.Key)
		}
	})
	t.Run("numeric values", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":1,"histories":[`+
			`{"id":10099,"created":"2026-12-01T10:00:00.000+0300","items":[`+
			`{"field":"timespent","fieldtype":"jira","from":3600,"fromString":"3600","to":7200,"toString":"7200"},`+
			`{"field":"Story Points","fieldtype":"custom","from":1.5,"fromString":"1.5","to":2.5,"toString":"2.5"}]}]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if err != nil {
			t.Fatalf("numeric values err: %v", err)
		}
		if h.Histories[0].ID != "10099" || h.Histories[0].Items[0].From != "3600" || h.Histories[0].Items[0].To != "7200" {
			t.Fatalf("numeric values: %+v", h.Histories[0])
		}
		if h.Histories[0].Items[1].From != "1.5" || h.Histories[0].Items[1].To != "2.5" {
			t.Fatalf("fractional numeric values: %+v", h.Histories[0].Items[1])
		}
	})
	t.Run("rename candidates and server fieldId", func(t *testing.T) {
		items := `{"field":"Team","fieldtype":"custom","fieldId":"customfield_10601","fromString":"A","toString":"B"},` +
			`{"field":"Epic Child","fieldtype":"custom","fromString":"","toString":"PROJ-7"},` +
			`{"field":"Summary","fieldtype":"custom","fromString":"x","toString":"y"}`
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":1,"histories":[`+rec("1", "2026-12-01T10:00:00.000+0300", items)+`]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Fields: []string{"customfield_10601"}})
		if err != nil {
			t.Fatal(err)
		}
		if h.Diagnostics.SharedNames != nil || h.Histories[0].Items[0].FieldID != "customfield_10601" {
			t.Fatalf("server fieldId must win and suppress the shared-name warning: %+v", h)
		}
		// Epic Child is never a candidate; an old custom name equal to a system field name ("Summary") is.
		if !slices.Equal(h.Diagnostics.UnknownCustomNames, []string{"Summary"}) {
			t.Fatalf("rename candidates = %q", h.Diagnostics.UnknownCustomNames)
		}
	})
	t.Run("orphan custom name matching current system field", func(t *testing.T) {
		items := `{"field":"Team","fieldtype":"custom","fieldId":"customfield_10601","fromString":"A","toString":"B"},` +
			`{"field":"Epic Child","fieldtype":"custom","fromString":"","toString":"PROJ-7"},` +
			`{"field":"Summary","fieldtype":"custom","fromString":"x","toString":"y"}`
		body := issue("PROJ-123", `,"changelog":{"total":1,"histories":[`+rec("1", "2026-12-01T10:00:00.000+0300", items)+`]}`)

		c, _ := newHistoryTestClient(t, body)
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Fields: []string{"customfield_10601", "Summary"}})
		if err != nil {
			t.Fatal(err)
		}
		if got := historyPairs(h); !slices.Equal(got, []string{"1:Team", "1:Summary"}) {
			t.Fatalf("name spec pairs = %q, want [1:Team 1:Summary]", got)
		}
		if h.Diagnostics.UnknownCustomNames != nil {
			t.Fatalf("name spec UnknownCustomNames = %q, want nil", h.Diagnostics.UnknownCustomNames)
		}
		wantOrphans := []OrphanNameMatch{{Spec: "Summary", FieldIDs: []string{"summary"}}}
		if !reflect.DeepEqual(h.Diagnostics.OrphanNameMatches, wantOrphans) {
			t.Fatalf("name spec OrphanNameMatches = %+v, want %+v", h.Diagnostics.OrphanNameMatches, wantOrphans)
		}

		c, _ = newHistoryTestClient(t, body)
		h, err = c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Fields: []string{"customfield_10601", "summary"}})
		if err != nil {
			t.Fatal(err)
		}
		if got := historyPairs(h); !slices.Equal(got, []string{"1:Team"}) {
			t.Fatalf("exact ID pairs = %q, want [1:Team]", got)
		}
		if !slices.Equal(h.Diagnostics.UnknownCustomNames, []string{"Summary"}) {
			t.Fatalf("exact ID UnknownCustomNames = %q, want [Summary]", h.Diagnostics.UnknownCustomNames)
		}
		if h.Diagnostics.OrphanNameMatches != nil {
			t.Fatalf("exact ID OrphanNameMatches = %+v, want nil", h.Diagnostics.OrphanNameMatches)
		}
	})
	t.Run("rename hints respect time filter", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, string(readFixture(t, "history_issue.json")))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{
			Fields: []string{"Due Window"},
			Since:  mustBound(t, "2026-12-02"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if h.Diagnostics.UnknownCustomNames != nil {
			t.Fatalf("Old Due Window outside time filter must not appear in UnknownCustomNames: %q", h.Diagnostics.UnknownCustomNames)
		}
	})
	t.Run("identical created keeps server order", func(t *testing.T) {
		same := "2026-12-01T10:00:00.000+0300"
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":2,"histories":[`+rec("2", same, status)+`,`+rec("1", same, status)+`]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(historyIDs(h), []string{"2", "1"}) {
			t.Fatalf("stable order: %q", historyIDs(h))
		}
	})
	t.Run("author surrounding whitespace", func(t *testing.T) {
		body := issue("PROJ-123", `,"changelog":{"total":1,"histories":[`+
			`{"id":"1","author":{"name":" ipetrov ","key":"JIRAUSER1","displayName":" Ivan Petrov ","active":true},`+
			`"created":"2026-12-01T10:00:00.000+0300","items":[`+status+`]}]}`)
		for _, author := range []string{"ipetrov", "Ivan Petrov"} {
			c, _ := newHistoryTestClient(t, body)
			h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Authors: []string{author}})
			if err != nil {
				t.Fatalf("author %q: %v", author, err)
			}
			if got := historyIDs(h); !slices.Equal(got, []string{"1"}) || len(h.Diagnostics.UnmatchedAuthors) != 0 {
				t.Fatalf("author %q: ids=%q unmatched=%q", author, got, h.Diagnostics.UnmatchedAuthors)
			}
		}
	})
	t.Run("built-in system field IDs work when omitted from /field", func(t *testing.T) {
		// history_fields.json omits components, versions, and issuekey.
		items := `{"field":"Component","fieldtype":"jira","fromString":"","toString":"Backend"},` +
			`{"field":"Old Custom","fieldtype":"custom","fromString":"a","toString":"b"}`
		body := issue("PROJ-123", `,"changelog":{"total":1,"histories":[`+rec("1", "2026-12-01T10:00:00.000+0300", items)+`]}`)
		c, _ := newHistoryTestClient(t, body)
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Fields: []string{"components"}})
		if err != nil {
			t.Fatal(err)
		}
		if got := historyPairs(h); !slices.Equal(got, []string{"1:Component"}) {
			t.Fatalf("pairs = %q, want [1:Component]", got)
		}
		if h.Histories[0].Items[0].FieldID != "components" {
			t.Fatalf("field_id = %q, want components", h.Histories[0].Items[0].FieldID)
		}
		if h.Diagnostics.UnmatchedFields != nil || h.Diagnostics.UnknownCustomNames != nil {
			t.Fatalf("unexpected diagnostics for built-in system ID: %+v", h.Diagnostics)
		}
	})
}
