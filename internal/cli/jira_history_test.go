package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

// newHistoryCLIServer serves history_fields.json and the given issue body; status != 0 answers every request with that status.
func newHistoryCLIServer(t *testing.T, issueBody []byte, status int) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"errorMessages":["synthetic failure"]}`))
			return
		}
		switch r.URL.Path {
		case "/rest/api/2/project": // bare keys refresh the project cache; a 404 here would add a stderr warning
			_, _ = w.Write([]byte(`[{"key":"PROJ"}]`))
		case "/rest/api/2/field":
			_, _ = w.Write(mustReadTestdata(t, "jira", "history_fields.json"))
		case "/rest/api/2/issue/PROJ-123":
			_, _ = w.Write(issueBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

func TestJiraIssueHistoryTextGoldenAndOutputFiles(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	tmp := t.TempDir()
	want := strings.ReplaceAll(string(mustReadTestdata(t, "golden", "jira_issue_history.txt")), "<HOST>", config.DisplayHost(url))
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123")
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("golden mismatch code=%d err=%q\n--- got ---\n%s\n--- want ---\n%s", code, errOut, out, want)
	}
	txt := filepath.Join(tmp, "h.txt")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "-o", txt)
	raw, err := os.ReadFile(txt)
	if err != nil {
		t.Fatalf("-o text read %s: %v", txt, err)
	}
	if code != 0 || errOut != "" || !strings.HasPrefix(out, "written: "+txt+" (") || string(raw) != want {
		t.Fatalf("-o text: code=%d err=%q out=%q", code, errOut, out)
	}
	js := filepath.Join(tmp, "h.json")
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--json", "-o", js)
	raw, err = os.ReadFile(js)
	if err != nil {
		t.Fatalf("-o json read %s: %v", js, err)
	}
	if code != 0 || errOut != "" || !strings.Contains(string(raw), `"key": "PROJ-123"`) {
		t.Fatalf("-o json: code=%d err=%q\n%s", code, errOut, raw)
	}
}

func TestJiraIssueHistoryJSONEnvelope(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	code, out, errOut := runCLI(t, cfgPath, t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123", "--json")
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	var env struct {
		SchemaVersion int    `json:"schema_version"`
		Profile       string `json:"profile"`
		Data          struct {
			Key       string `json:"key"`
			Total     int    `json:"total"`
			Shown     int    `json:"shown"`
			Histories []struct {
				ID     string          `json:"id"`
				Author json.RawMessage `json:"author"`
				Items  []struct {
					Field    string `json:"field"`
					FieldID  string `json:"field_id"`
					ToString string `json:"to_string"`
				} `json:"items"`
			} `json:"histories"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	d := env.Data
	if env.SchemaVersion != 1 || env.Profile != "personal" || d.Key != "PROJ-123" || d.Total != 7 || d.Shown != 7 || len(d.Histories) != 7 {
		t.Fatalf("envelope: %+v", env)
	}
	if string(d.Histories[1].Author) != "null" || string(d.Histories[2].Author) != "null" || strings.Contains(out, `"truncated"`) || !strings.Contains(out, `"items":[]`) {
		t.Fatalf("null author / truncated / empty items:\n%s", out)
	}
	if d.Histories[4].Items[1].Field != "Team" || d.Histories[4].Items[1].FieldID != "" || d.Histories[1].Items[0].FieldID != "customfield_10104" {
		t.Fatalf("field ids: %+v", d.Histories)
	}
	wantDesc := "Reproduced on *develop* with {{a b.txt}}.\nSteps:\n1. Upload a file whose name contains spaces\n2. Observe HTTP 500 from the upload endpoint"
	if got := d.Histories[3].Items[1].ToString; got != wantDesc {
		t.Fatalf("description to_string = %q, want %q", got, wantDesc)
	}
}

func TestJiraIssueHistoryReverseAndURLTarget(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	code, out, errOut := runCLI(t, cfgPath, t.TempDir(), "", nil, "jira", "issue", "history", url+"/browse/proj-123", "--reverse", "--json")
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	var env struct {
		Data struct {
			Histories []struct {
				ID string `json:"id"`
			} `json:"histories"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, h := range env.Data.Histories {
		got = append(got, h.ID)
	}
	if !slices.Equal(got, []string{"10007", "10006", "10005", "10004", "10003", "10002", "10001"}) {
		t.Fatalf("reverse order = %q", got)
	}
	code, out, errOut = runCLI(t, cfgPath, t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123", "--reverse")
	if code != 0 || errOut != "" {
		t.Fatalf("text reverse failed: code=%d err=%q", code, errOut)
	}
	lines := strings.Split(out, "\n")
	if len(lines) <= 3 || !strings.HasPrefix(lines[3], "2026-12-04 10:00+03:00") {
		t.Fatalf("text reverse first row: lines=%q", lines)
	}

	// Identical created timestamps must be in exact inverse order under --reverse.
	tiedBody := []byte(`{"key":"PROJ-123","fields":{"summary":"Tied"},"changelog":{"total":3,"histories":[` +
		`{"id":"20001","created":"2026-12-01T10:00:00.000+0300","items":[{"field":"status","fieldtype":"jira","fromString":"Open","toString":"In Progress"}]},` +
		`{"id":"20002","created":"2026-12-01T10:00:00.000+0300","items":[{"field":"priority","fieldtype":"jira","fromString":"Low","toString":"High"}]},` +
		`{"id":"20003","created":"2026-12-01T10:00:00.000+0300","items":[{"field":"status","fieldtype":"jira","fromString":"In Progress","toString":"Done"}]}]}}`)
	tiedURL, _ := newHistoryCLIServer(t, tiedBody, 0)
	tiedCfg := writeTestConfig(t, tiedURL, false, "tok")
	code, ascOut, errOut := runCLI(t, tiedCfg, t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123", "--json")
	if code != 0 {
		t.Fatalf("tied ascending failed: code=%d err=%q", code, errOut)
	}
	code, revOut, errOut := runCLI(t, tiedCfg, t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123", "--reverse", "--json")
	if code != 0 {
		t.Fatalf("tied reverse failed: code=%d err=%q", code, errOut)
	}
	var ascEnv, revEnv struct {
		Data struct {
			Histories []struct {
				ID string `json:"id"`
			} `json:"histories"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(ascOut), &ascEnv); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(revOut), &revEnv); err != nil {
		t.Fatal(err)
	}
	ascIDs := make([]string, 0, len(ascEnv.Data.Histories))
	for _, h := range ascEnv.Data.Histories {
		ascIDs = append(ascIDs, h.ID)
	}
	revIDs := make([]string, 0, len(revEnv.Data.Histories))
	for _, h := range revEnv.Data.Histories {
		revIDs = append(revIDs, h.ID)
	}
	if !slices.Equal(ascIDs, []string{"20001", "20002", "20003"}) || !slices.Equal(revIDs, []string{"20003", "20002", "20001"}) {
		t.Fatalf("tied timestamps order: asc=%q rev=%q", ascIDs, revIDs)
	}

	// Browse URL with lowercase key resolves non-default profile by URL.
	otherURL, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	multiCfgPath := filepath.Join(t.TempDir(), "multi.yaml")
	cfg := config.Empty(multiCfgPath)
	cfg.DefaultProfile = "personal"
	cfg.Profiles["personal"] = config.Profile{Jira: url}
	cfg.Profiles["work"] = config.Profile{Jira: otherURL}
	cfg.ProfileOrder = []string{"personal", "work"}
	cfg.Instances[url] = config.Instance{Token: config.NewSecret("tok1")}
	cfg.Instances[otherURL] = config.Instance{Token: config.NewSecret("tok2")}
	cfg.InstanceOrder = []string{url, otherURL}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI(t, multiCfgPath, t.TempDir(), "", nil, "jira", "issue", "history", otherURL+"/browse/proj-123", "--json")
	if code != 0 {
		t.Fatalf("URL profile resolution failed: code=%d err=%q", code, errOut)
	}
	var urlEnv struct {
		Profile  string `json:"profile"`
		Instance string `json:"instance"`
		Data     struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &urlEnv); err != nil {
		t.Fatal(err)
	}
	if urlEnv.Profile != "work" || urlEnv.Instance != otherURL || urlEnv.Data.Key != "PROJ-123" {
		t.Fatalf("URL target resolved unexpectedly: %+v", urlEnv)
	}
}

func TestJiraIssueHistoryWarningsText(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	tmp := t.TempDir()
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123",
		"--field", "Stauts", "--field", "Environment", "--field", "customfield_10601")
	wantErr := `warning: --field "Stauts" is not a Jira field and does not occur in this issue's history
warning: --field "Environment" matches several fields (customfield_10700, environment); pass a field ID to narrow the result
warning: history field name "Team" is shared by fields customfield_10601, customfield_10602; Jira Data Center stores only names in history, so these changes may belong to any of them
hint: the history also has custom fields that are not current Jira fields (renamed or deleted): "Old Due Window"; if one of them is an old name of the field you need, add it to --field
`
	if code != 0 || errOut != wantErr || !strings.HasSuffix(out, "shown 2 of 7 history records\n") {
		t.Fatalf("code=%d\nstderr:\n%s\nstdout:\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--author", "nobody")
	if code != 0 || errOut != "warning: --author \"nobody\" did not match any author in this issue's history\n" ||
		!strings.Contains(out, "no history records match the filters\nshown 0 of 7 history records\n") {
		t.Fatalf("author warning: code=%d err=%q out=%q", code, errOut, out)
	}

	// Field name containing a comma must survive flag parsing (StringArrayVar) intact.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--field", "Готовность, %")
	if code != 0 || strings.Contains(errOut, "warning:") || !strings.Contains(errOut, `"Old Due Window"`) ||
		!strings.Contains(out, "Готовность, %") || !strings.HasSuffix(out, "shown 1 of 7 history records\n") {
		t.Fatalf("comma field name: code=%d err=%q out=%q", code, errOut, out)
	}

	// Warnings still go to stderr when -o FILE --json is used.
	warnOutFile := filepath.Join(tmp, "warn.json")
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--author", "nobody", "--json", "-o", warnOutFile)
	if code != 0 || errOut != "warning: --author \"nobody\" did not match any author in this issue's history\n" {
		t.Fatalf("-o json warnings: code=%d err=%q", code, errOut)
	}

	emptyURL, _ := newHistoryCLIServer(t, []byte(`{"key":"PROJ-123","fields":{"summary":"S"},"changelog":{"total":0,"histories":[]}}`), 0)
	emptyCfg := writeTestConfig(t, emptyURL, false, "tok")
	code, out, errOut = runCLI(t, emptyCfg, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--author", "nobody")
	if code != 0 || errOut != "" || !strings.Contains(out, "PROJ-123: no history records\nshown 0 of 0 history records\n") {
		t.Fatalf("empty history: code=%d err=%q out=%q", code, errOut, out)
	}

	truncURL, _ := newHistoryCLIServer(t, []byte(`{"key":"PROJ-123","fields":{"summary":"S"},"changelog":{"total":5,"histories":[`+
		`{"id":"1","created":"garbage","items":[{"field":"status","fieldtype":"jira","fromString":"Open","toString":"Done"}]},`+
		`{"id":"2","created":"2026-12-02T10:00:00.000+0300","items":[{"field":"status","fieldtype":"jira","fromString":"Done","toString":"Open"}]}]}}`), 0)
	truncCfg := writeTestConfig(t, truncURL, false, "tok")
	code, out, errOut = runCLI(t, truncCfg, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--since", "2026-12-01", "--json")
	if code != 0 || errOut != "warning: Jira returned 2 of 5 history records; the rest is not available through the REST API\n"+
		"warning: 1 history record(s) excluded by --since/--until: their timestamps could not be parsed\n" || !strings.Contains(out, `"truncated":true`) {
		t.Fatalf("truncated: code=%d err=%q out=%q", code, errOut, out)
	}
}

func TestHistoryWarningsCapsRenameHint(t *testing.T) {
	names := []string{}
	for i := 1; i <= 12; i++ {
		names = append(names, fmt.Sprintf("F%02d", i))
	}
	got := historyWarnings(&jira.IssueHistory{Diagnostics: jira.HistoryDiagnostics{UnknownCustomNames: names}})
	want := `hint: the history also has custom fields that are not current Jira fields (renamed or deleted): "F01", "F02", "F03", "F04", "F05", "F06", "F07", "F08", "F09", "F10", … and 2 more; if one of them is an old name of the field you need, add it to --field`
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q", got)
	}
}

func TestHistoryWarningsOrphanNameMatch(t *testing.T) {
	got := historyWarnings(&jira.IssueHistory{
		Diagnostics: jira.HistoryDiagnostics{
			OrphanNameMatches: []jira.OrphanNameMatch{{Spec: "Summary", FieldIDs: []string{"summary"}}},
		},
	})
	want := `warning: --field "Summary" also matched history entries of a renamed or deleted custom field with this name; pass a field ID (summary) to get only current fields`
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q, want [%q]", got, want)
	}
}

func TestHistoryWarningsPseudoFieldClash(t *testing.T) {
	got := historyWarnings(&jira.IssueHistory{
		Diagnostics: jira.HistoryDiagnostics{
			PseudoFieldClashes: []jira.PseudoFieldClash{{Spec: "Workflow", FieldIDs: []string{"customfield_10900"}}},
		},
	})
	want := `warning: --field "Workflow" matches both a Jira history pseudo-field (no field ID) and custom field(s) customfield_10900 with that name; pass a field ID to get only the custom field`
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q, want [%q]", got, want)
	}
}

func TestFormatIssueHistoryTextAuthorLabelsAndEmptyItems(t *testing.T) {
	res := profile.Resolved{ProfileName: "personal", InstanceURL: "https://jira.example.com"}
	h := &jira.IssueHistory{Key: "PROJ-1", Summary: "S", Total: 3, Shown: 3, Histories: []jira.HistoryRecord{
		{ID: "1", Created: "2026-12-01T10:00:00+03:00", Author: &jira.User{DisplayName: "[X] Old User (Inactive)"}, Items: []jira.HistoryItem{{Field: "status", ToString: "Done"}}},
		{ID: "2", Created: "2026-12-01T11:00:00+03:00", Author: &jira.User{Username: "jdoe"}, Items: []jira.HistoryItem{{Field: "status", ToString: "Open"}}},
		{ID: "3", Created: "2026-12-01T12:00:00+03:00", Author: &jira.User{Key: "JIRAUSER1", Active: true}, Items: []jira.HistoryItem{}},
	}}
	out := formatIssueHistoryText(res, h)
	for _, want := range []string{"[X] Old User (Inactive)  status", "jdoe (inactive)", "JIRAUSER1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "(Inactive) (inactive)") || !strings.Contains(out, "2026-12-01 12:00+03:00  JIRAUSER1") {
		t.Fatalf("labels / empty-items row:\n%s", out)
	}
}

func TestFormatIssueHistoryTextSanitizesHeaderFields(t *testing.T) {
	res := profile.Resolved{ProfileName: "personal", InstanceURL: "https://jira.example.com"}
	h := &jira.IssueHistory{Key: "PROJ-1", Summary: "a\x1b[31mb\nc", Total: 0, Shown: 0}
	out := formatIssueHistoryText(res, h)
	if !strings.Contains(out, "\nPROJ-1: a\uFFFD[31mb c\n") {
		t.Fatalf("missing sanitized header line:\n%s", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("output must not contain ESC:\n%q", out)
	}
	hKey := &jira.IssueHistory{Key: "PROJ\x1b[31m-1\n", Summary: "S", Total: 0, Shown: 0}
	outKey := formatIssueHistoryText(res, hKey)
	if !strings.Contains(outKey, "\nPROJ\uFFFD[31m-1: S\nPROJ\uFFFD[31m-1: no history records\n") || strings.Contains(outKey, "\x1b") {
		t.Fatalf("key was not sanitized in both lines:\n%q", outKey)
	}
}

func TestJiraIssueHistoryUsageErrorsSendNoRequests(t *testing.T) {
	url, hits := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	cases := []struct {
		args     []string
		wantCode string
		want     string
		wantHint string
	}{
		{[]string{""}, "invalid_jira_target", "invalid Jira target", ""},
		{[]string{"   "}, "invalid_jira_target", "invalid Jira target", ""},
		{[]string{"not-a-key"}, "invalid_jira_target", "invalid Jira target", ""},
		{[]string{"PROJ-123", "--since", "2026/12/01"}, "invalid_time", `invalid --since value "2026/12/01"`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--since", ""}, "invalid_time", `invalid --since value ""`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--until", "tomorrow"}, "invalid_time", `invalid --until value "tomorrow"`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--until", " "}, "invalid_time", `invalid --until value " "`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--since", "2026-12-02", "--until", "2026-12-01"}, "invalid_time_range", "--since is after --until", ""},
		{[]string{"PROJ-123", "--field", ""}, "empty_field_filter", "--field requires a non-empty field name or ID", ""},
		{[]string{"PROJ-123", "--field", " , "}, "empty_field_filter", "--field requires a non-empty field name or ID", ""},
		{[]string{"PROJ-123", "--author", "  "}, "empty_author_filter", "--author requires a non-empty username, user key, or display name", ""},
	}
	for _, tc := range cases {
		code, _, errOut := runCLI(t, cfgPath, t.TempDir(), "", nil, append([]string{"jira", "issue", "history"}, tc.args...)...)
		if code != output.ExitUsage || !strings.Contains(errOut, tc.want) {
			t.Fatalf("%v: code=%d err=%q", tc.args, code, errOut)
		}
		if tc.wantHint != "" && !strings.Contains(errOut, tc.wantHint) {
			t.Fatalf("%v: missing hint %q in stderr=%q", tc.args, tc.wantHint, errOut)
		}

		jsonArgs := append(append([]string{"jira", "issue", "history"}, tc.args...), "--json")
		code, out, errOut := runCLI(t, cfgPath, t.TempDir(), "", nil, jsonArgs...)
		if code != output.ExitUsage || out != "" {
			t.Fatalf("%v --json: code=%d out=%q err=%q", tc.args, code, out, errOut)
		}
		var env struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
				Message  string `json:"message"`
				Hint     string `json:"hint"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &env); err != nil {
			t.Fatalf("%v --json: invalid error JSON: %v\n%s", tc.args, err, errOut)
		}
		if env.Error.Code != tc.wantCode || env.Error.ExitCode != output.ExitUsage || !strings.Contains(env.Error.Message, tc.want) {
			t.Fatalf("%v --json: error=%+v, want code=%q msg~=%q", tc.args, env.Error, tc.wantCode, tc.want)
		}
		if tc.wantHint != "" && env.Error.Hint != tc.wantHint {
			t.Fatalf("%v --json: hint=%q, want %q", tc.args, env.Error.Hint, tc.wantHint)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("usage errors sent %d HTTP requests", n)
	}
}

func TestJiraIssueHistoryHTTPErrorCodes(t *testing.T) {
	for status, want := range map[int]int{404: output.ExitNotFound, 401: output.ExitPermission, 403: output.ExitPermission, 500: output.ExitNetwork} {
		url, _ := newHistoryCLIServer(t, nil, status)
		code, _, errOut := runCLI(t, writeTestConfig(t, url, false, "tok"), t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123")
		if code != want {
			t.Fatalf("status %d: code=%d want %d err=%q", status, code, want, errOut)
		}
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	closedURL := srv.URL
	srv.Close()
	code, _, _ := runCLI(t, writeTestConfig(t, closedURL, false, "tok"), t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123")
	if code != output.ExitNetwork {
		t.Fatalf("closed server: code=%d", code)
	}
}
