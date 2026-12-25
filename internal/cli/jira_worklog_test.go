package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func runCLIWithNow(t *testing.T, cfgPath, cwd, stdin string, env map[string]string, nowFn func() time.Time, args ...string) (int, string, string) {
	t.Helper()
	defaultTmp := t.TempDir()
	defaultCache := filepath.Join(defaultTmp, "cache")
	defaultState := filepath.Join(defaultTmp, "state")
	defaultLocalAppData := filepath.Join(defaultTmp, "localappdata")
	var out, errBuf bytes.Buffer
	rt := &Runtime{
		In:    strings.NewReader(stdin),
		Out:   &out,
		Err:   &errBuf,
		Getwd: func() (string, error) { return cwd, nil },
		Now:   nowFn,
		LookupEnv: func(k string) (string, bool) {
			if k == "ATLCTL_CONFIG" && cfgPath != "" {
				return cfgPath, true
			}
			if env != nil {
				if v, ok := env[k]; ok {
					return v, true
				}
			}
			switch k {
			case "XDG_CACHE_HOME":
				return defaultCache, true
			case "XDG_STATE_HOME":
				return defaultState, true
			case "LOCALAPPDATA":
				if env != nil {
					if v, ok := env["XDG_STATE_HOME"]; ok {
						return v, true
					}
				}
				return defaultLocalAppData, true
			}
			return "", false
		},
	}
	code := ExecuteWithRuntime(rt, args)
	return code, out.String(), errBuf.String()
}

type worklogTestServer struct {
	srv             *httptest.Server
	hits            atomic.Int32
	status          int
	issueKey        string
	issueBody       []byte
	worklogPageBody []byte
}

func newWorklogTestServer(t *testing.T, issueBody, worklogPageBody []byte) *worklogTestServer {
	t.Helper()
	ws := &worklogTestServer{
		issueKey:        "PROJ-123",
		issueBody:       issueBody,
		worklogPageBody: worklogPageBody,
	}
	ws.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws.hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if ws.status != 0 {
			w.WriteHeader(ws.status)
			_, _ = w.Write([]byte(`{"errorMessages":["synthetic failure"]}`))
			return
		}
		switch r.URL.Path {
		case "/rest/api/2/project":
			_, _ = w.Write([]byte(`[{"key":"PROJ"}]`))
		case "/rest/api/2/issue/" + ws.issueKey:
			_, _ = w.Write(ws.issueBody)
		case "/rest/api/2/issue/" + ws.issueKey + "/worklog":
			_, _ = w.Write(ws.worklogPageBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(ws.srv.Close)
	return ws
}

func TestRuntimeNowSeam(t *testing.T) {
	loc := time.FixedZone("UTC+3", 3*3600)
	fixed := time.Date(2026, 12, 24, 15, 30, 45, 0, loc)

	a := &app{rt: &Runtime{Now: func() time.Time { return fixed }}}
	got := a.now()
	if !got.Equal(fixed) || got.Location() != loc {
		t.Fatalf("injected now = %v (%v), want %v (%v)", got, got.Location(), fixed, loc)
	}

	before := time.Now()
	fallback := (&app{rt: &Runtime{}}).now()
	after := time.Now()
	if fallback.Before(before) || fallback.After(after) {
		t.Fatalf("nil Now fallback %v not in [%v, %v]", fallback, before, after)
	}

	def := DefaultRuntime()
	if def.Now == nil {
		t.Fatal("DefaultRuntime().Now must not be nil")
	}
}

func TestJiraWorklogListTextJSONAndOutputFile(t *testing.T) {
	longComment := "Investigated upload timeout\nwith spaces in filename and verified the full proxy retry path across all nodes"
	issueBody := []byte(`{
		"key": "PROJ-123",
		"fields": {
			"summary": "Upload fails",
			"timetracking": {
				"originalEstimate": "4h",
				"remainingEstimate": "2h 30m",
				"timeSpent": "1h 30m",
				"originalEstimateSeconds": 14400,
				"remainingEstimateSeconds": 9000,
				"timeSpentSeconds": 5400
			}
		}
	}`)
	worklogBody := []byte(`{
		"startAt": 0,
		"maxResults": 100,
		"total": 2,
		"worklogs": [
			{
				"id": "10422",
				"issueId": "10001",
				"author": {"name": "asmirnova", "key": "JIRAUSER2", "displayName": "Anna Smirnova", "active": false},
				"updateAuthor": {"name": "asmirnova", "key": "JIRAUSER2", "displayName": "Anna Smirnova", "active": false},
				"started": "2026-12-21T14:30:00.000+0300",
				"created": "2026-12-21T15:00:00.000+0300",
				"updated": "2026-12-21T15:00:00.000+0300",
				"timeSpent": "30m",
				"timeSpentSeconds": 1800,
				"comment": ""
			},
			{
				"id": "10421",
				"issueId": "10001",
				"author": {"name": "ipetrov", "key": "JIRAUSER1", "displayName": "Ivan Petrov", "active": true},
				"updateAuthor": {"name": "ipetrov", "key": "JIRAUSER1", "displayName": "Ivan Petrov", "active": true},
				"started": "2026-12-20T10:00:00.000+0300",
				"created": "2026-12-20T11:00:00.000+0300",
				"updated": "2026-12-20T11:00:00.000+0300",
				"timeSpent": "1h",
				"timeSpentSeconds": 3600,
				"comment": ` + mustJSONString(t, longComment) + `
			}
		]
	}`)

	ws := newWorklogTestServer(t, issueBody, worklogBody)
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	fixedNow := func() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) }

	// Default text output (oldest first).
	code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123")
	if code != 0 || errOut != "" {
		t.Fatalf("list text failed: code=%d err=%q\nout:\n%s", code, errOut, out)
	}
	wantTruncComment, cut := output.OneLine(longComment, 80)
	if !cut || !strings.HasSuffix(wantTruncComment, "…") {
		t.Fatalf("test comment did not truncate as expected: %q", wantTruncComment)
	}
	for _, want := range []string{
		"[personal · " + config.DisplayHost(ws.srv.URL) + "]\n",
		"PROJ-123: Upload fails\n",
		"ID",
		"STARTED",
		"AUTHOR",
		"SPENT",
		"COMMENT",
		"10421",
		"2026-12-20 10:00+03:00",
		"ipetrov",
		"1h",
		wantTruncComment,
		"10422",
		"2026-12-21 14:30+03:00",
		"asmirnova (inactive)",
		"30m",
		"shown 2 of 2 worklogs (total shown: 1h 30m)\n",
		"Time tracking: Original: 4h | Logged: 1h 30m | Remaining: 2h 30m\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in output:\n%s", want, out)
		}
	}
	if strings.Index(out, "10421") > strings.Index(out, "10422") {
		t.Fatalf("expected oldest-first order (10421 before 10422):\n%s", out)
	}
	// Empty comment renders as em-dash.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !strings.HasSuffix(lines[4], "—") {
		t.Fatalf("expected empty comment row to end with —, got line %q", lines[4])
	}

	// --reverse reverses row order in text and JSON.
	code, revOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123", "--reverse")
	if code != 0 || errOut != "" {
		t.Fatalf("list --reverse failed: code=%d err=%q", code, errOut)
	}
	if strings.Index(revOut, "10422") > strings.Index(revOut, "10421") {
		t.Fatalf("expected --reverse order (10422 before 10421):\n%s", revOut)
	}

	// --json output contract including full comment and RFC 3339 timestamps.
	code, jsonOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow, "jira", "worklog", "list", ws.srv.URL+"/browse/proj-123", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("list --json failed: code=%d err=%q", code, errOut)
	}
	var env struct {
		SchemaVersion int    `json:"schema_version"`
		Profile       string `json:"profile"`
		Instance      string `json:"instance"`
		Data          struct {
			Key            string `json:"key"`
			Summary        string `json:"summary"`
			Total          int    `json:"total"`
			Shown          int    `json:"shown"`
			ShownSeconds   int64  `json:"shown_seconds"`
			ShownFormatted string `json:"shown_formatted"`
			TimeTracking   struct {
				OriginalEstimate         string `json:"original_estimate"`
				RemainingEstimate        string `json:"remaining_estimate"`
				TimeSpent                string `json:"time_spent"`
				OriginalEstimateSeconds  *int64 `json:"original_estimate_seconds"`
				RemainingEstimateSeconds *int64 `json:"remaining_estimate_seconds"`
				TimeSpentSeconds         *int64 `json:"time_spent_seconds"`
			} `json:"time_tracking"`
			Worklogs []struct {
				ID               string `json:"id"`
				Started          string `json:"started"`
				Created          string `json:"created"`
				Updated          string `json:"updated"`
				TimeSpent        string `json:"time_spent"`
				TimeSpentSeconds int64  `json:"time_spent_seconds"`
				Comment          string `json:"comment"`
			} `json:"worklogs"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &env); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, jsonOut)
	}
	if env.SchemaVersion != 1 || env.Profile != "personal" || env.Instance != ws.srv.URL {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	d := env.Data
	if d.Key != "PROJ-123" || d.Summary != "Upload fails" || d.Total != 2 || d.Shown != 2 ||
		d.ShownSeconds != 5400 || d.ShownFormatted != "1h 30m" || len(d.Worklogs) != 2 {
		t.Fatalf("unexpected data: %+v", d)
	}
	if d.Worklogs[0].ID != "10421" || d.Worklogs[0].Started != "2026-12-20T10:00:00+03:00" ||
		d.Worklogs[0].Comment != longComment || d.Worklogs[1].ID != "10422" {
		t.Fatalf("unexpected worklogs: %+v", d.Worklogs)
	}
	if d.TimeTracking.OriginalEstimateSeconds == nil || *d.TimeTracking.OriginalEstimateSeconds != 14400 ||
		d.TimeTracking.RemainingEstimateSeconds == nil || *d.TimeTracking.RemainingEstimateSeconds != 9000 ||
		d.TimeTracking.TimeSpentSeconds == nil || *d.TimeTracking.TimeSpentSeconds != 5400 {
		t.Fatalf("unexpected time_tracking: %+v", d.TimeTracking)
	}
	if strings.Contains(jsonOut, `"truncated"`) {
		t.Fatalf("truncated must be omitted when false:\n%s", jsonOut)
	}

	// Unset time_tracking *_seconds marshal as JSON null.
	unsetWS := newWorklogTestServer(t,
		[]byte(`{"key":"PROJ-123","fields":{"summary":"Unestimated","timetracking":{"timeSpent":"30m","timeSpentSeconds":1800}}}`),
		[]byte(`{"startAt":0,"maxResults":100,"total":1,"worklogs":[{"id":"1","started":"2026-12-20T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}]}`),
	)
	unsetCfg := writeTestConfig(t, unsetWS.srv.URL, false, "tok")
	code, unsetJSON, errOut := runCLIWithNow(t, unsetCfg, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("unset json failed: code=%d err=%q", code, errOut)
	}
	for _, wantNull := range []string{
		`"original_estimate_seconds":null`,
		`"remaining_estimate_seconds":null`,
		`"time_spent_seconds":1800`,
	} {
		if !strings.Contains(unsetJSON, wantNull) {
			t.Fatalf("expected %s in json:\n%s", wantNull, unsetJSON)
		}
	}

	// -o FILE in text mode.
	txtPath := filepath.Join(tmp, "worklogs.txt")
	code, fileOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123", "-o", txtPath)
	if code != 0 || errOut != "" || !strings.HasPrefix(fileOut, "written: "+txtPath+" (") {
		t.Fatalf("-o text failed: code=%d out=%q err=%q", code, fileOut, errOut)
	}
	rawTxt, err := os.ReadFile(txtPath)
	if err != nil {
		t.Fatalf("read %s: %v", txtPath, err)
	}
	if string(rawTxt) != out {
		t.Fatalf("-o text mismatch:\n--- file ---\n%s\n--- stdout ---\n%s", string(rawTxt), out)
	}

	// -o FILE in --json mode.
	jsonPath := filepath.Join(tmp, "worklogs.json")
	code, fileJSONOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123", "--json", "-o", jsonPath)
	if code != 0 || errOut != "" {
		t.Fatalf("-o json failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(fileJSONOut, `"written":`) {
		t.Fatalf("-o json stdout missing written field: %s", fileJSONOut)
	}
	rawJSON, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read %s: %v", jsonPath, err)
	}
	if !strings.Contains(string(rawJSON), `"shown_formatted": "1h 30m"`) || !strings.Contains(string(rawJSON), `"schema_version": 1`) {
		t.Fatalf("-o json file content unexpected:\n%s", string(rawJSON))
	}
}

func TestJiraWorklogListFiltersWarningsEmptyAndSanitization(t *testing.T) {
	fixedNow := func() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) }
	tmp := t.TempDir()

	// 1. Filtering by --author, --since, --until + stderr warnings for Truncated, UnparsedDates, UnmatchedAuthors.
	issueBody := []byte(`{
		"key": "PROJ-123",
		"fields": {
			"summary": "Upload fails",
			"timetracking": {
				"originalEstimate": "8h",
				"remainingEstimate": "5h",
				"timeSpent": "3h",
				"originalEstimateSeconds": 28800,
				"remainingEstimateSeconds": 18000,
				"timeSpentSeconds": 10800
			}
		}
	}`)
	truncWorklogBody := []byte(`{
		"startAt": 0,
		"maxResults": 3,
		"total": 5,
		"worklogs": [
			{
				"id": "101",
				"author": {"name": "ipetrov", "key": "JIRAUSER1", "displayName": "Ivan Petrov", "active": true},
				"started": "2026-12-20T10:00:00.000+0300",
				"timeSpent": "1h",
				"timeSpentSeconds": 3600,
				"comment": "first"
			},
			{
				"id": "102",
				"author": {"name": "asmirnova", "key": "JIRAUSER2", "displayName": "Anna Smirnova", "active": true},
				"started": "2026-12-22T12:00:00.000+0300",
				"timeSpent": "2h",
				"timeSpentSeconds": 7200,
				"comment": "second"
			},
			{
				"id": "103",
				"author": {"name": "ipetrov", "key": "JIRAUSER1", "displayName": "Ivan Petrov", "active": true},
				"started": "not-a-timestamp",
				"timeSpent": "15m",
				"timeSpentSeconds": 900,
				"comment": "bad date"
			}
		]
	}`)
	ws := newWorklogTestServer(t, issueBody, truncWorklogBody)
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

	code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow,
		"jira", "worklog", "list", "PROJ-123",
		"--author", "ipetrov",
		"--author", "nobody",
		"--since", "2026-12-20",
		"--until", "2026-12-21",
		"--json",
	)
	if code != 0 {
		t.Fatalf("filtered list failed: code=%d err=%q", code, errOut)
	}
	wantWarnings := "warning: Jira returned 3 of 5 worklogs; the rest is not available through the REST API\n" +
		"warning: 1 worklog(s) excluded by --since/--until: their timestamps could not be parsed\n" +
		"warning: --author \"nobody\" did not match any author in this issue's worklogs\n"
	if errOut != wantWarnings {
		t.Fatalf("warnings mismatch:\n--- got ---\n%s\n--- want ---\n%s", errOut, wantWarnings)
	}
	var filteredEnv struct {
		Data struct {
			Total          int    `json:"total"`
			Shown          int    `json:"shown"`
			Truncated      bool   `json:"truncated"`
			ShownSeconds   int64  `json:"shown_seconds"`
			ShownFormatted string `json:"shown_formatted"`
			Worklogs       []struct {
				ID string `json:"id"`
			} `json:"worklogs"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &filteredEnv); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if filteredEnv.Data.Total != 5 || filteredEnv.Data.Shown != 1 || !filteredEnv.Data.Truncated ||
		filteredEnv.Data.ShownSeconds != 3600 || filteredEnv.Data.ShownFormatted != "1h" ||
		len(filteredEnv.Data.Worklogs) != 1 || filteredEnv.Data.Worklogs[0].ID != "101" {
		t.Fatalf("unexpected filtered data: %+v", filteredEnv.Data)
	}

	// 2. Empty filter match (total > 0, shown == 0) prints empty-match message AND Time tracking line.
	code, out, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow,
		"jira", "worklog", "list", "PROJ-123", "--author", "nobody",
	)
	if code != 0 {
		t.Fatalf("empty match failed: code=%d err=%q", code, errOut)
	}
	for _, want := range []string{
		"no worklogs match the filters\n",
		"shown 0 of 5 worklogs (total shown: 0m)\n",
		"Time tracking: Original: 8h | Logged: 3h | Remaining: 5h\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("empty filter match missing %q:\n%s", want, out)
		}
	}

	// Warnings still go to stderr when -o FILE --json is used.
	warnFile := filepath.Join(tmp, "warn.json")
	code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow,
		"jira", "worklog", "list", "PROJ-123", "--author", "nobody", "--json", "-o", warnFile,
	)
	if code != 0 || !strings.Contains(errOut, `warning: --author "nobody" did not match any author in this issue's worklogs`) {
		t.Fatalf("-o json warnings: code=%d err=%q", code, errOut)
	}

	// 3. Empty issue (total == 0): UnmatchedAuthors warning is skipped, Time tracking line still printed, JSON has [].
	emptyIssueBody := []byte(`{
		"key": "PROJ-123",
		"fields": {
			"summary": "Fresh task",
			"timetracking": {
				"originalEstimate": "2h",
				"remainingEstimate": "2h",
				"originalEstimateSeconds": 7200,
				"remainingEstimateSeconds": 7200
			}
		}
	}`)
	emptyWorklogsBody := []byte(`{"startAt": 0, "maxResults": 100, "total": 0, "worklogs": []}`)
	emptyWS := newWorklogTestServer(t, emptyIssueBody, emptyWorklogsBody)
	emptyCfg := writeTestConfig(t, emptyWS.srv.URL, false, "tok")

	code, out, errOut = runCLIWithNow(t, emptyCfg, tmp, "", nil, fixedNow,
		"jira", "worklog", "list", "PROJ-123", "--author", "nobody",
	)
	if code != 0 || errOut != "" {
		t.Fatalf("empty issue failed: code=%d err=%q", code, errOut)
	}
	for _, want := range []string{
		"PROJ-123: Fresh task\n",
		"PROJ-123: no worklogs\n",
		"shown 0 of 0 worklogs (total shown: 0m)\n",
		"Time tracking: Original: 2h | Logged: — | Remaining: 2h\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("empty issue missing %q:\n%s", want, out)
		}
	}
	code, emptyJSON, errOut := runCLIWithNow(t, emptyCfg, tmp, "", nil, fixedNow,
		"jira", "worklog", "list", "PROJ-123", "--json",
	)
	if code != 0 || errOut != "" || !strings.Contains(emptyJSON, `"worklogs":[]`) {
		t.Fatalf("empty issue json: code=%d err=%q\n%s", code, errOut, emptyJSON)
	}

	// 4. Pre-HTTP filter errors return exit 2 with 0 HTTP requests.
	noHitWS := newWorklogTestServer(t, issueBody, truncWorklogBody)
	noHitCfg := writeTestConfig(t, noHitWS.srv.URL, false, "tok")
	errCases := []struct {
		args     []string
		wantCode string
		wantMsg  string
		wantHint string
	}{
		{[]string{"PROJ-123", "--author", ""}, "empty_author_filter", "--author requires a non-empty username, user key, or display name", ""},
		{[]string{"PROJ-123", "--author", "   "}, "empty_author_filter", "--author requires a non-empty username, user key, or display name", ""},
		{[]string{"PROJ-123", "--since", "2026/12/01"}, "invalid_time", `invalid --since value "2026/12/01"`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--since", ""}, "invalid_time", `invalid --since value ""`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--until", "tomorrow"}, "invalid_time", `invalid --until value "tomorrow"`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--until", " "}, "invalid_time", `invalid --until value " "`, historyTimeBoundHint},
		{[]string{"PROJ-123", "--since", "2026-12-25", "--until", "2026-12-20"}, "invalid_time_range", "--since is after --until", ""},
		{[]string{""}, "invalid_jira_target", "invalid Jira target", ""},
		{[]string{"not-a-key"}, "invalid_jira_target", "invalid Jira target", ""},
	}
	for _, tc := range errCases {
		code, _, errOut := runCLIWithNow(t, noHitCfg, tmp, "", nil, fixedNow, append([]string{"jira", "worklog", "list"}, tc.args...)...)
		if code != output.ExitUsage || !strings.Contains(errOut, tc.wantMsg) {
			t.Fatalf("%v: code=%d err=%q", tc.args, code, errOut)
		}
		if tc.wantHint != "" && !strings.Contains(errOut, tc.wantHint) {
			t.Fatalf("%v: missing hint %q in err=%q", tc.args, tc.wantHint, errOut)
		}

		jsonArgs := append(append([]string{"jira", "worklog", "list"}, tc.args...), "--json")
		code, out, errOut := runCLIWithNow(t, noHitCfg, tmp, "", nil, fixedNow, jsonArgs...)
		if code != output.ExitUsage || out != "" {
			t.Fatalf("%v --json: code=%d out=%q err=%q", tc.args, code, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
				Message  string `json:"message"`
				Hint     string `json:"hint"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("%v --json: invalid error json: %v\n%s", tc.args, err, errOut)
		}
		if errEnv.Error.Code != tc.wantCode || errEnv.Error.ExitCode != output.ExitUsage || !strings.Contains(errEnv.Error.Message, tc.wantMsg) {
			t.Fatalf("%v --json: got %+v", tc.args, errEnv.Error)
		}
		if tc.wantHint != "" && errEnv.Error.Hint != tc.wantHint {
			t.Fatalf("%v --json: hint=%q want %q", tc.args, errEnv.Error.Hint, tc.wantHint)
		}
	}
	if n := noHitWS.hits.Load(); n != 0 {
		t.Fatalf("pre-HTTP filter errors sent %d HTTP requests, want 0", n)
	}

	// 5. Hostile ANSI/control characters in summary, comment, and timetracking strings are sanitized.
	hostileIssueBody := []byte(`{
		"key": "PROJ-123",
		"fields": {
			"summary": "Fix \u001b[31mred\u001b[0m\nboom",
			"timetracking": {
				"originalEstimate": "4h\u001b[32m\norig",
				"remainingEstimate": "2h\u001b[33m\rrem",
				"timeSpent": "2h\u001b[34m\tspent",
				"originalEstimateSeconds": 14400,
				"remainingEstimateSeconds": 7200,
				"timeSpentSeconds": 7200
			}
		}
	}`)
	hostileWorklogBody := []byte(`{
		"startAt": 0,
		"maxResults": 100,
		"total": 1,
		"worklogs": [
			{
				"id": "501",
				"author": {"name": "ipetrov", "active": true},
				"started": "2026-12-20T10:00:00.000+0300",
				"timeSpent": "2h\u001b[35m",
				"timeSpentSeconds": 7200,
				"comment": "Line1\u001b[31m\nLine2\u0007"
			}
		]
	}`)
	hostileWS := newWorklogTestServer(t, hostileIssueBody, hostileWorklogBody)
	hostileCfg := writeTestConfig(t, hostileWS.srv.URL, false, "tok")

	code, out, errOut = runCLIWithNow(t, hostileCfg, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123")
	if code != 0 || errOut != "" {
		t.Fatalf("hostile list failed: code=%d err=%q", code, errOut)
	}
	if strings.Contains(out, "\x1b") || strings.Contains(out, "\x07") {
		t.Fatalf("stdout must not contain raw control/ANSI bytes:\n%q", out)
	}
	for _, want := range []string{
		"PROJ-123: Fix \uFFFD[31mred\uFFFD[0m boom\n",
		"Line1\uFFFD[31m Line2\uFFFD",
		"Time tracking: Original: 4h\uFFFD[32m orig | Logged: 2h\uFFFD[34m spent | Remaining: 2h\uFFFD[33m rem\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("sanitized output missing %q:\n%q", want, out)
		}
	}
}

func TestJiraWorklogListHelpAndHTTPErrors(t *testing.T) {
	fixedNow := func() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) }
	tmp := t.TempDir()

	// Verify --help documents hidden Log Work field caveat and server-offset timezone note.
	code, helpOut, errOut := runCLIWithNow(t, "", tmp, "", nil, fixedNow, "jira", "worklog", "list", "--help")
	if code != 0 || errOut != "" {
		t.Fatalf("worklog list --help failed: code=%d err=%q", code, errOut)
	}
	lowerHelp := strings.ToLower(helpOut)
	if !strings.Contains(lowerHelp, "log work") || !strings.Contains(lowerHelp, "server offset") {
		t.Fatalf("worklog list --help should mention Log Work field caveat and server offset:\n%s", helpOut)
	}

	// Verify `jira --help` mentions worklogs.
	code, jiraHelp, errOut := runCLIWithNow(t, "", tmp, "", nil, fixedNow, "jira", "--help")
	if code != 0 || errOut != "" || !strings.Contains(strings.ToLower(jiraHelp), "worklog") {
		t.Fatalf("jira --help should mention worklog: code=%d err=%q\n%s", code, errOut, jiraHelp)
	}

	// Verify HTTP status code mapping and network failure.
	for status, want := range map[int]int{
		404: output.ExitNotFound,
		401: output.ExitPermission,
		403: output.ExitPermission,
		500: output.ExitNetwork,
	} {
		ws := newWorklogTestServer(t, nil, nil)
		ws.status = status
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
		code, _, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123")
		if code != want {
			t.Fatalf("status %d: code=%d want %d err=%q", status, code, want, errOut)
		}
	}
	closedSrv := httptest.NewServer(http.NotFoundHandler())
	closedURL := closedSrv.URL
	closedSrv.Close()
	code, _, _ = runCLIWithNow(t, writeTestConfig(t, closedURL, false, "tok"), tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123")
	if code != output.ExitNetwork {
		t.Fatalf("closed server: code=%d want %d", code, output.ExitNetwork)
	}

	// Verify --reverse with JSON preserves exact inverse order.
	worklogBody := []byte(`{"startAt":0,"maxResults":100,"total":2,"worklogs":[` +
		`{"id":"10","started":"2026-12-20T09:00:00.000+0300","timeSpent":"15m","timeSpentSeconds":900},` +
		`{"id":"20","started":"2026-12-20T11:00:00.000+0300","timeSpent":"45m","timeSpentSeconds":2700}]}`)
	ws := newWorklogTestServer(t, []byte(`{"key":"PROJ-123","fields":{"summary":"S"}}`), worklogBody)
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedNow, "jira", "worklog", "list", "PROJ-123", "--reverse", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("reverse json failed: code=%d err=%q", code, errOut)
	}
	var env struct {
		Data struct {
			Worklogs []struct {
				ID string `json:"id"`
			} `json:"worklogs"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	gotIDs := make([]string, 0, len(env.Data.Worklogs))
	for _, w := range env.Data.Worklogs {
		gotIDs = append(gotIDs, w.ID)
	}
	if !slices.Equal(gotIDs, []string{"20", "10"}) {
		t.Fatalf("reverse json IDs = %v, want [20 10]", gotIDs)
	}
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type worklogWriteTestServer struct {
	srv *httptest.Server
	mu  sync.Mutex

	reqs      []recordedReq
	mutations []recordedReq

	configStatus      int
	configContentType string
	configLocation    string
	configBody        string

	issueStatus int
	issueBody   string

	worklogsGetStatus      int
	worklogsGetContentType string
	worklogsGetLocation    string
	worklogsGetBody        string

	myselfStatus int
	myselfBody   string

	postStatus int
	postBody   string
	onPost     func(r *http.Request, body []byte)
}

func newWorklogWriteTestServer(t *testing.T) *worklogWriteTestServer {
	t.Helper()
	ws := &worklogWriteTestServer{
		configStatus:      http.StatusOK,
		configContentType: "application/json",
		configBody:        `{"timeTrackingEnabled":true,"timeTrackingConfiguration":{"workingHoursPerDay":8,"workingDaysPerWeek":5}}`,
		issueStatus:       http.StatusOK,
		issueBody: `{
			"key": "PROJ-123",
			"fields": {
				"summary": "Upload fails",
				"timetracking": {
					"originalEstimate": "8h",
					"remainingEstimate": "4h",
					"timeSpent": "4h",
					"originalEstimateSeconds": 28800,
					"remainingEstimateSeconds": 14400,
					"timeSpentSeconds": 14400
				}
			}
		}`,
		worklogsGetStatus:      http.StatusOK,
		worklogsGetContentType: "application/json",
		worklogsGetBody: `{
			"startAt": 0,
			"maxResults": 100,
			"total": 1,
			"worklogs": [
				{
					"id": "10420",
					"issueId": "10001",
					"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
					"started": "2026-12-25T09:00:00.000+0300",
					"created": "2026-12-25T09:30:00.000+0300",
					"updated": "2026-12-25T09:30:00.000+0300",
					"timeSpent": "30m",
					"timeSpentSeconds": 1800,
					"comment": "Morning check"
				}
			]
		}`,
		myselfStatus: http.StatusOK,
		myselfBody:   `{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov","active":true}`,
		postStatus:   http.StatusCreated,
		postBody: `{
			"id": "10500",
			"issueId": "10001",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-25T11:45:37.000+0300",
			"created": "2026-12-25T11:45:37.000+0300",
			"updated": "2026-12-25T11:45:37.000+0300",
			"timeSpent": "30m",
			"timeSpentSeconds": 1800
		}`,
	}
	ws.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		ws.mu.Lock()
		rec := recordedReq{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Body:   string(bodyBytes),
		}
		ws.reqs = append(ws.reqs, rec)
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			ws.mutations = append(ws.mutations, rec)
		}
		cfgStatus := ws.configStatus
		cfgCT := ws.configContentType
		cfgLoc := ws.configLocation
		cfgBody := ws.configBody
		issueStatus := ws.issueStatus
		issueBody := ws.issueBody
		wlGetStatus := ws.worklogsGetStatus
		wlGetCT := ws.worklogsGetContentType
		wlGetLoc := ws.worklogsGetLocation
		wlGetBody := ws.worklogsGetBody
		meStatus := ws.myselfStatus
		meBody := ws.myselfBody
		postStatus := ws.postStatus
		postBody := ws.postBody
		onPost := ws.onPost
		ws.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/project":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"key":"PROJ"}]`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/configuration":
			if cfgLoc != "" {
				w.Header().Set("Location", cfgLoc)
			}
			if cfgCT != "" {
				w.Header().Set("Content-Type", cfgCT)
			}
			w.WriteHeader(cfgStatus)
			_, _ = w.Write([]byte(cfgBody))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(issueStatus)
			_, _ = w.Write([]byte(issueBody))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog":
			if wlGetLoc != "" {
				w.Header().Set("Location", wlGetLoc)
			}
			if wlGetCT != "" {
				w.Header().Set("Content-Type", wlGetCT)
			}
			w.WriteHeader(wlGetStatus)
			_, _ = w.Write([]byte(wlGetBody))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/myself":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(meStatus)
			_, _ = w.Write([]byte(meBody))

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog":
			if onPost != nil {
				onPost(r, bodyBytes)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(postStatus)
			_, _ = w.Write([]byte(postBody))

		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":["unexpected path"]}`))
		}
	}))
	t.Cleanup(ws.srv.Close)
	return ws
}

func (ws *worklogWriteTestServer) reset() {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.reqs = nil
	ws.mutations = nil
}

func (ws *worklogWriteTestServer) snapshot() ([]recordedReq, []recordedReq) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	reqs := make([]recordedReq, len(ws.reqs))
	copy(reqs, ws.reqs)
	muts := make([]recordedReq, len(ws.mutations))
	copy(muts, ws.mutations)
	return reqs, muts
}

func fixedWorklogAddNow() time.Time {
	loc := time.FixedZone("UTC+3", 3*3600)
	return time.Date(2026, 12, 25, 11, 45, 37, 456_000_000, loc)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type failOnReadReader struct {
	reads atomic.Int32
}

func (r *failOnReadReader) Read(_ []byte) (int, error) {
	r.reads.Add(1)
	return 0, io.EOF
}

func TestJiraWorklogAddValidationZeroHTTP(t *testing.T) {
	ws := newWorklogWriteTestServer(t)
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	commentFile := filepath.Join(tmp, "comment.txt")
	if err := os.WriteFile(commentFile, []byte("from file"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		args     []string
		wantCode string
		wantHint string
	}{
		{"missing time", []string{"PROJ-123"}, "missing_required_flags", ""},
		{"empty time", []string{"PROJ-123", "--time", ""}, "missing_required_flags", ""},
		{"unitless time", []string{"PROJ-123", "--time", "30"}, "invalid_duration", "specify units"},
		{"decimal time", []string{"PROJ-123", "--time", "1.5h"}, "invalid_duration", "integer units"},
		{"duplicate unit", []string{"PROJ-123", "--time", "1h 2h"}, "invalid_duration", ""},
		{"zero time", []string{"PROJ-123", "--time", "0m"}, "invalid_duration", ""},
		{"date-only started", []string{"PROJ-123", "--time", "30m", "--started", "2026-12-24"}, "invalid_started", ""},
		{"wall-clock fractional started", []string{"PROJ-123", "--time", "30m", "--started", "2026-12-24 10:00:00.123"}, "invalid_started", ""},
		{"empty started", []string{"PROJ-123", "--time", "30m", "--started", ""}, "invalid_started", ""},
		{"blank visibility", []string{"PROJ-123", "--time", "30m", "--visibility", ""}, "invalid_visibility", ""},
		{"spaces visibility", []string{"PROJ-123", "--time", "30m", "--visibility", "   "}, "invalid_visibility", ""},
		{"invalid visibility", []string{"PROJ-123", "--time", "30m", "--visibility", "bad"}, "invalid_visibility", ""},
		{"comment and comment-file", []string{"PROJ-123", "--time", "30m", "--comment", "a", "--comment-file", commentFile}, "conflicting_flags", ""},
		{"unpaired new-estimate", []string{"PROJ-123", "--time", "30m", "--new-estimate", "2h"}, "invalid_flag_combination", "--adjust-estimate new"},
		{"adjust new without new-estimate", []string{"PROJ-123", "--time", "30m", "--adjust-estimate", "new"}, "invalid_flag_combination", "--new-estimate"},
		{"adjust auto with new-estimate", []string{"PROJ-123", "--time", "30m", "--adjust-estimate", "auto", "--new-estimate", "2h"}, "invalid_flag_combination", "--adjust-estimate new"},
		{"unpaired reduce-by", []string{"PROJ-123", "--time", "30m", "--reduce-by", "30m"}, "invalid_flag_combination", "--adjust-estimate manual"},
		{"adjust manual without reduce-by", []string{"PROJ-123", "--time", "30m", "--adjust-estimate", "manual"}, "invalid_flag_combination", "--reduce-by"},
		{"unitless zero new-estimate", []string{"PROJ-123", "--time", "30m", "--adjust-estimate", "new", "--new-estimate", "0"}, "invalid_duration", "specify units"},
		{"zero reduce-by", []string{"PROJ-123", "--time", "30m", "--adjust-estimate", "manual", "--reduce-by", "0m"}, "invalid_duration", ""},
		{"invalid adjust mode", []string{"PROJ-123", "--time", "30m", "--adjust-estimate", "bogus"}, "invalid_adjust_estimate", ""},
		{"invalid target", []string{"not-a-key", "--time", "30m"}, "invalid_jira_target", ""},
		{"invalid target before missing comment-file", []string{"not-a-key", "--time", "30m", "--comment-file", filepath.Join(tmp, "missing-comment.txt")}, "invalid_jira_target", ""},
		{"invalid visibility before missing comment-file", []string{"PROJ-123", "--time", "30m", "--visibility", "bad", "--comment-file", filepath.Join(tmp, "missing-comment.txt")}, "invalid_visibility", ""},
		{"unpaired new-estimate before missing comment-file", []string{"PROJ-123", "--time", "30m", "--new-estimate", "2h", "--comment-file", filepath.Join(tmp, "missing-comment.txt")}, "invalid_flag_combination", "--adjust-estimate new"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmdArgs := append([]string{"jira", "worklog", "add"}, tc.args...)
			code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, cmdArgs...)
			if code != output.ExitUsage || out != "" {
				t.Fatalf("text: code=%d (want %d) out=%q err=%q", code, output.ExitUsage, out, errOut)
			}
			if tc.wantHint != "" && !strings.Contains(errOut, tc.wantHint) {
				t.Fatalf("text: missing hint %q in err=%q", tc.wantHint, errOut)
			}

			jsonArgs := append(append([]string{"jira", "worklog", "add"}, tc.args...), "--json")
			code, out, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, jsonArgs...)
			if code != output.ExitUsage || out != "" {
				t.Fatalf("json: code=%d (want %d) out=%q err=%q", code, output.ExitUsage, out, errOut)
			}
			var errEnv struct {
				Error struct {
					Code     string `json:"code"`
					ExitCode int    `json:"exit_code"`
					Hint     string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
				t.Fatalf("invalid error json: %v\n%s", err, errOut)
			}
			if errEnv.Error.Code != tc.wantCode || errEnv.Error.ExitCode != output.ExitUsage {
				t.Fatalf("json error = %+v, want code=%q exit=%d", errEnv.Error, tc.wantCode, output.ExitUsage)
			}
		})
	}

	// Stdin (--comment-file -) must not be read when a pure flag or target check fails.
	t.Run("invalid_target_does_not_read_stdin", func(t *testing.T) {
		stdinReader := &failOnReadReader{}
		var outBuf, errBuf bytes.Buffer
		rt := &Runtime{
			In:    stdinReader,
			Out:   &outBuf,
			Err:   &errBuf,
			Getwd: func() (string, error) { return tmp, nil },
			Now:   fixedWorklogAddNow,
			LookupEnv: func(k string) (string, bool) {
				if k == "ATLCTL_CONFIG" {
					return cfgPath, true
				}
				return "", false
			},
		}
		code := ExecuteWithRuntime(rt, []string{
			"jira", "worklog", "add", "not-a-key",
			"--time", "30m", "--comment-file", "-", "--json",
		})
		if code != output.ExitUsage || outBuf.String() != "" || !strings.Contains(errBuf.String(), `"invalid_jira_target"`) {
			t.Fatalf("stdin invalid target: code=%d out=%q err=%q", code, outBuf.String(), errBuf.String())
		}
		if n := stdinReader.reads.Load(); n != 0 {
			t.Fatalf("stdin was read %d times on invalid target, want 0", n)
		}
	})

	reqs, _ := ws.snapshot()
	if len(reqs) != 0 {
		t.Fatalf("validation errors sent %d HTTP requests, want 0: %+v", len(reqs), reqs)
	}
}

func TestJiraWorklogAddReadOnlyZeroHTTP(t *testing.T) {
	ws := newWorklogWriteTestServer(t)
	cfgPath := writeTestConfig(t, ws.srv.URL, true, "tok")
	tmp := t.TempDir()

	for _, args := range [][]string{
		{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal"},
		{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--yes", "--profile", "personal"},
		{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--json", "--profile", "personal"},
		{"jira", "worklog", "add", ws.srv.URL + "/browse/PROJ-123", "--time", "30m", "--yes", "--json"},
	} {
		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, args...)
		if code != output.ExitPermission || out != "" || !strings.Contains(errOut, "read_only") {
			t.Fatalf("%v: code=%d (want %d) out=%q err=%q", args, code, output.ExitPermission, out, errOut)
		}
	}

	reqs, _ := ws.snapshot()
	if len(reqs) != 0 {
		t.Fatalf("read_only sent %d HTTP requests, want 0: %+v", len(reqs), reqs)
	}
}

func TestJiraWorklogAddPreviewAndYes(t *testing.T) {
	const (
		secretToken   = "SECRET_PAT_WORKLOG_ADD_999"
		secretComment = "Investigated **bold** timeout SECRET_COMMENT_TOKEN_777"
	)

	ws := newWorklogWriteTestServer(t)
	cfgPath := writeTestConfig(t, ws.srv.URL, false, secretToken)
	tmp := t.TempDir()

	// 1. Preview without --yes (text): exit 10, 0 mutating requests, only 1 issue GET.
	code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123",
		"--time", "30m",
		"--comment", secretComment,
		"--visibility", "role:Developers",
	)
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("preview text: code=%d (want %d) err=%q\nout:\n%s", code, output.ExitPreview, errOut, out)
	}
	reqs, muts := ws.snapshot()
	if len(muts) != 0 {
		t.Fatalf("preview sent mutations: %+v", muts)
	}
	issueGETs := 0
	for _, r := range reqs {
		if r.Method == http.MethodGet && r.Path == "/rest/api/2/issue/PROJ-123" {
			issueGETs++
		}
	}
	if issueGETs != 1 {
		t.Fatalf("preview made %d GET /issue/PROJ-123 calls, want exactly 1 (reuse GetWorklogs Summary/TimeTracking): %+v", issueGETs, reqs)
	}
	for _, want := range []string{
		"PREVIEW — nothing has been changed.",
		"Operation: add worklog to PROJ-123 (Upload fails)",
		"Time spent: 30m",
		`(now; re-evaluated on --yes — pin with --started "2026-12-25 11:45+03:00")`,
		"Visibility: role:Developers",
		"Remaining estimate: 4h -> 3h 30m (adjust: auto)",
		"| " + secretComment,
		"Warnings:",
		`"**...**" looks like Markdown`,
		"10420",
		"30m",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("preview text missing %q:\n%s", want, out)
		}
	}

	// 2. Preview --json: verifies full preview schema.
	ws.reset()
	code, jsonOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123",
		"--time", "30m",
		"--comment", secretComment,
		"--visibility", "role:Developers",
		"--json",
	)
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("preview json: code=%d err=%q\n%s", code, errOut, jsonOut)
	}
	_, muts = ws.snapshot()
	if len(muts) != 0 {
		t.Fatalf("preview json sent mutations: %+v", muts)
	}
	var prevEnv struct {
		SchemaVersion int `json:"schema_version"`
		Data          struct {
			Preview   bool           `json:"preview"`
			Operation string         `json:"operation"`
			Target    map[string]any `json:"target"`
			Changes   struct {
				TimeSpent              string `json:"time_spent"`
				TimeSpentSeconds       *int64 `json:"time_spent_seconds"`
				Started                string `json:"started"`
				StartedDefaulted       bool   `json:"started_defaulted"`
				AdjustEstimate         string `json:"adjust_estimate"`
				RemainingBefore        string `json:"remaining_before"`
				RemainingBeforeSeconds *int64 `json:"remaining_before_seconds"`
				RemainingAfter         string `json:"remaining_after"`
				RemainingAfterSeconds  *int64 `json:"remaining_after_seconds"`
				Comment                string `json:"comment"`
				CommentLines           int    `json:"comment_lines"`
				Visibility             string `json:"visibility"`
			} `json:"changes"`
			Warnings []string `json:"warnings"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &prevEnv); err != nil {
		t.Fatalf("invalid preview json: %v\n%s", err, jsonOut)
	}
	pd := prevEnv.Data
	if prevEnv.SchemaVersion != 1 || !pd.Preview || pd.Target["issue"] != "PROJ-123" || pd.Target["summary"] != "Upload fails" {
		t.Fatalf("unexpected preview envelope/target: %+v", prevEnv)
	}
	ch := pd.Changes
	if ch.TimeSpent != "30m" || ch.TimeSpentSeconds == nil || *ch.TimeSpentSeconds != 1800 ||
		ch.Started != "2026-12-25T11:45:37+03:00" || !ch.StartedDefaulted ||
		ch.AdjustEstimate != "auto" ||
		ch.RemainingBefore != "4h" || ch.RemainingBeforeSeconds == nil || *ch.RemainingBeforeSeconds != 14400 ||
		ch.RemainingAfter != "3h 30m" || ch.RemainingAfterSeconds == nil || *ch.RemainingAfterSeconds != 12600 ||
		ch.Comment != secretComment || ch.CommentLines != 1 || ch.Visibility != "role:Developers" {
		t.Fatalf("unexpected preview changes: %+v", ch)
	}
	hasWikiWarn := false
	hasDupWarn := false
	for _, w := range pd.Warnings {
		if strings.Contains(w, "**...**") {
			hasWikiWarn = true
		}
		if strings.Contains(w, "10420") {
			hasDupWarn = true
		}
	}
	if !hasWikiWarn || !hasDupWarn {
		t.Fatalf("expected wiki and duplicate warnings in preview JSON, got %v", pd.Warnings)
	}

	// 3. --yes execution (JSON): POST payload, stderr duplicate warning BEFORE POST, result schema (NO comment), journal (NO comment/token).
	ws.reset()
	stateDir := filepath.Join(tmp, "state1")
	env := map[string]string{"XDG_STATE_HOME": stateDir}
	var beforePostMu sync.Mutex
	var errOutBeforePost string
	var liveErrBuf syncBuffer
	ws.mu.Lock()
	ws.onPost = func(_ *http.Request, _ []byte) {
		snap := liveErrBuf.String()
		beforePostMu.Lock()
		errOutBeforePost = snap
		beforePostMu.Unlock()
	}
	ws.mu.Unlock()

	var liveOutBuf bytes.Buffer
	rt := &Runtime{
		In:    strings.NewReader(""),
		Out:   &liveOutBuf,
		Err:   &liveErrBuf,
		Getwd: func() (string, error) { return tmp, nil },
		Now:   fixedWorklogAddNow,
		LookupEnv: func(k string) (string, bool) {
			if k == "ATLCTL_CONFIG" {
				return cfgPath, true
			}
			if k == "XDG_STATE_HOME" || k == "LOCALAPPDATA" {
				return stateDir, true
			}
			if k == "XDG_CACHE_HOME" {
				return filepath.Join(tmp, "cache1"), true
			}
			return "", false
		},
	}
	code = ExecuteWithRuntime(rt, []string{
		"jira", "worklog", "add", "PROJ-123",
		"--time", "30m",
		"--comment", secretComment,
		"--visibility", "role:Developers",
		"--yes", "--json",
	})
	ws.mu.Lock()
	ws.onPost = nil
	ws.mu.Unlock()
	yesOut := liveOutBuf.String()
	yesErr := liveErrBuf.String()
	beforePostMu.Lock()
	gotErrBeforePost := errOutBeforePost
	beforePostMu.Unlock()
	if code != 0 {
		t.Fatalf("--yes json failed: code=%d out=%s err=%s", code, yesOut, yesErr)
	}
	if !strings.Contains(gotErrBeforePost, "warning:") || !strings.Contains(gotErrBeforePost, "10420") {
		t.Fatalf("expected duplicate warning on stderr BEFORE POST, got beforePost=%q fullErr=%q", gotErrBeforePost, yesErr)
	}
	_, muts = ws.snapshot()
	if len(muts) != 1 {
		t.Fatalf("expected 1 POST mutation, got %d: %+v", len(muts), muts)
	}
	if muts[0].Method != http.MethodPost || muts[0].Path != "/rest/api/2/issue/PROJ-123/worklog" {
		t.Fatalf("unexpected POST target: %+v", muts[0])
	}
	q, err := url.ParseQuery(muts[0].Query)
	if err != nil || q.Get("adjustEstimate") != "auto" {
		t.Fatalf("unexpected POST query %q: %v", muts[0].Query, err)
	}
	var sentBody map[string]any
	if err := json.Unmarshal([]byte(muts[0].Body), &sentBody); err != nil {
		t.Fatalf("invalid POST body: %v\n%s", err, muts[0].Body)
	}
	if sentBody["timeSpent"] != "30m" ||
		sentBody["started"] != "2026-12-25T11:45:37.000+0300" ||
		sentBody["comment"] != secretComment {
		t.Fatalf("unexpected POST payload: %+v", sentBody)
	}
	visMap, ok := sentBody["visibility"].(map[string]any)
	if !ok || visMap["type"] != "role" || visMap["value"] != "Developers" {
		t.Fatalf("unexpected visibility in POST body: %+v", sentBody["visibility"])
	}

	if strings.Contains(yesOut, secretComment) || strings.Contains(yesOut, secretToken) {
		t.Fatalf("--yes JSON stdout leaked comment or token:\n%s", yesOut)
	}
	var yesEnv struct {
		SchemaVersion int `json:"schema_version"`
		Data          struct {
			Operation string         `json:"operation"`
			Result    map[string]any `json:"result"`
			Journal   bool           `json:"journal"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(yesOut), &yesEnv); err != nil {
		t.Fatalf("invalid --yes json: %v\n%s", err, yesOut)
	}
	resMap := yesEnv.Data.Result
	if !yesEnv.Data.Journal ||
		resMap["id"] != "10500" ||
		resMap["issue"] != "PROJ-123" ||
		resMap["url"] != ws.srv.URL+"/browse/PROJ-123" ||
		resMap["started"] != "2026-12-25T11:45:37+03:00" ||
		resMap["time_spent"] != "30m" ||
		resMap["time_spent_seconds"] != float64(1800) ||
		resMap["adjust_estimate"] != "auto" {
		t.Fatalf("unexpected --yes result: %+v", resMap)
	}
	if _, hasCommentKey := resMap["comment"]; hasCommentKey {
		t.Fatalf("--yes data.result must NOT include comment: %+v", resMap)
	}

	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	if strings.Contains(string(rawJournal), secretComment) || strings.Contains(string(rawJournal), secretToken) || strings.Contains(string(rawJournal), `"comment"`) {
		t.Fatalf("journal.jsonl leaked comment or token:\n%s", string(rawJournal))
	}
	var jEntry struct {
		Command  string         `json:"command"`
		Target   string         `json:"target"`
		Result   string         `json:"result"`
		ExitCode int            `json:"exit_code"`
		Details  map[string]any `json:"details"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(rawJournal))), &jEntry); err != nil {
		t.Fatalf("unmarshal journal: %v\n%s", err, rawJournal)
	}
	if jEntry.Command != "jira worklog add" || jEntry.Target != "PROJ-123" || jEntry.Result != "ok" || jEntry.ExitCode != 0 {
		t.Fatalf("unexpected journal entry: %+v", jEntry)
	}
	if jEntry.Details["worklog_id"] != "10500" ||
		jEntry.Details["time_spent"] != "30m" ||
		jEntry.Details["time_spent_seconds"] != float64(1800) ||
		jEntry.Details["started"] != "2026-12-25T11:45:37+03:00" ||
		jEntry.Details["adjust_estimate"] != "auto" ||
		jEntry.Details["visibility"] != "role:Developers" {
		t.Fatalf("unexpected journal details: %+v", jEntry.Details)
	}

	// 4. --yes text output check.
	code, textOut, textErr := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--yes",
	)
	if code != 0 {
		t.Fatalf("--yes text failed: code=%d out=%q err=%q", code, textOut, textErr)
	}
	for _, want := range []string{
		"[personal · " + config.DisplayHost(ws.srv.URL) + "]\n",
		"Added worklog 10500 to PROJ-123 (30m, started 2026-12-25 11:45+03:00)\n",
		"URL: " + ws.srv.URL + "/browse/PROJ-123\n",
	} {
		if !strings.Contains(textOut, want) {
			t.Fatalf("--yes text missing %q:\n%s", want, textOut)
		}
	}

	// 5. --comment-file - (stdin CRLF -> LF) + explicit --started + --adjust-estimate new --new-estimate 0m.
	ws.reset()
	stateDir2 := filepath.Join(tmp, "state2")
	env2 := map[string]string{"XDG_STATE_HOME": stateDir2}
	code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "Line 1\r\nLine 2\r\n", env2, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123",
		"--time", "1h",
		"--started", "2026-12-24 10:00",
		"--comment-file", "-",
		"--adjust-estimate", "new",
		"--new-estimate", "0m",
		"--yes",
	)
	if code != 0 || errOut != "" {
		t.Fatalf("--adjust-estimate new failed: code=%d err=%q", code, errOut)
	}
	_, muts = ws.snapshot()
	if len(muts) != 1 {
		t.Fatalf("expected 1 POST, got %d", len(muts))
	}
	q, _ = url.ParseQuery(muts[0].Query)
	if q.Get("adjustEstimate") != "new" || q.Get("newEstimate") != "0m" {
		t.Fatalf("unexpected query for adjust new: %q", muts[0].Query)
	}
	var newBody map[string]any
	_ = json.Unmarshal([]byte(muts[0].Body), &newBody)
	if newBody["comment"] != "Line 1\nLine 2\n" || newBody["started"] != "2026-12-24T10:00:00.000+0300" || newBody["timeSpent"] != "1h" {
		t.Fatalf("unexpected POST body for stdin/new: %+v", newBody)
	}
	rawJ2, _ := os.ReadFile(filepath.Join(stateDir2, "atlctl", "journal.jsonl"))
	var jEntry2 struct {
		Details map[string]any `json:"details"`
	}
	_ = json.Unmarshal([]byte(strings.TrimSpace(string(rawJ2))), &jEntry2)
	if jEntry2.Details["adjust_estimate"] != "new" || jEntry2.Details["new_estimate"] != "0m" {
		t.Fatalf("unexpected journal details for new: %+v", jEntry2.Details)
	}

	// 6. --adjust-estimate manual --reduce-by 1h.
	ws.reset()
	stateDir3 := filepath.Join(tmp, "state3")
	env3 := map[string]string{"XDG_STATE_HOME": stateDir3}
	code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", env3, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123",
		"--time", "1h",
		"--started", "2026-12-24 10:00",
		"--adjust-estimate", "manual",
		"--reduce-by", "1h",
		"--yes",
	)
	if code != 0 || errOut != "" {
		t.Fatalf("--adjust-estimate manual failed: code=%d err=%q", code, errOut)
	}
	_, muts = ws.snapshot()
	q, _ = url.ParseQuery(muts[0].Query)
	if q.Get("adjustEstimate") != "manual" || q.Get("reduceBy") != "1h" {
		t.Fatalf("unexpected query for manual: %q", muts[0].Query)
	}
	var manBody map[string]any
	_ = json.Unmarshal([]byte(muts[0].Body), &manBody)
	if _, hasComment := manBody["comment"]; hasComment {
		t.Fatalf("omitted comment must not be sent in POST body: %+v", manBody)
	}
	rawJ3, _ := os.ReadFile(filepath.Join(stateDir3, "atlctl", "journal.jsonl"))
	var jEntry3 struct {
		Details map[string]any `json:"details"`
	}
	_ = json.Unmarshal([]byte(strings.TrimSpace(string(rawJ3))), &jEntry3)
	if jEntry3.Details["adjust_estimate"] != "manual" || jEntry3.Details["reduce_by"] != "1h" {
		t.Fatalf("unexpected journal details for manual: %+v", jEntry3.Details)
	}

	// 7. --adjust-estimate leave (preview + --yes).
	ws.reset()
	code, leavePrev, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123",
		"--time", "1h",
		"--started", "2026-12-24 10:00",
		"--adjust-estimate", "leave",
	)
	if code != output.ExitPreview || errOut != "" || !strings.Contains(leavePrev, "Remaining estimate: 4h (unchanged, adjust: leave)") {
		t.Fatalf("leave preview: code=%d err=%q\n%s", code, errOut, leavePrev)
	}
	ws.reset()
	stateDir4 := filepath.Join(tmp, "state4")
	env4 := map[string]string{"XDG_STATE_HOME": stateDir4}
	code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", env4, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123",
		"--time", "1h",
		"--started", "2026-12-24 10:00",
		"--adjust-estimate", "leave",
		"--yes",
	)
	if code != 0 || errOut != "" {
		t.Fatalf("--adjust-estimate leave failed: code=%d err=%q", code, errOut)
	}
	_, muts = ws.snapshot()
	q, _ = url.ParseQuery(muts[0].Query)
	if q.Get("adjustEstimate") != "leave" || q.Get("newEstimate") != "" || q.Get("reduceBy") != "" {
		t.Fatalf("unexpected query for leave: %q", muts[0].Query)
	}
	rawJ4, _ := os.ReadFile(filepath.Join(stateDir4, "atlctl", "journal.jsonl"))
	var jEntry4 struct {
		Details map[string]any `json:"details"`
	}
	_ = json.Unmarshal([]byte(strings.TrimSpace(string(rawJ4))), &jEntry4)
	if jEntry4.Details["adjust_estimate"] != "leave" {
		t.Fatalf("unexpected journal details for leave: %+v", jEntry4.Details)
	}

	// 8. Hostile unparseable started value returned on 201 is sanitized in --yes text output.
	hostileWS := newWorklogWriteTestServer(t)
	hostileWS.postBody = `{"id":"10501","started":"bad\u001b[31m\n\u0007started","timeSpent":"30m","timeSpentSeconds":1800}`
	hostileCfg := writeTestConfig(t, hostileWS.srv.URL, false, "tok")
	code, hostileOut, hostileErr := runCLIWithNow(t, hostileCfg, tmp, "", nil, fixedWorklogAddNow,
		"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--started", "2026-12-24 10:00", "--yes",
	)
	if code != 0 || hostileErr != "" {
		t.Fatalf("hostile started --yes failed: code=%d err=%q\n%s", code, hostileErr, hostileOut)
	}
	if strings.Contains(hostileOut, "\x1b") || strings.Contains(hostileOut, "\x07") {
		t.Fatalf("hostile started leaked raw ANSI/control bytes to stdout:\n%q", hostileOut)
	}
	if !strings.Contains(hostileOut, "Added worklog 10501 to PROJ-123 (30m, started bad\uFFFD[31m \uFFFDstarted)\n") {
		t.Fatalf("expected sanitized started in --yes text output:\n%q", hostileOut)
	}
}

func TestJiraWorklogAddConfigAndDuplicateDegradation(t *testing.T) {
	tmp := t.TempDir()

	// 1. timeTrackingEnabled: false -> exit 1 (time_tracking_disabled) before preview, no extra calls.
	t.Run("time_tracking_disabled", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.configBody = `{"timeTrackingEnabled":false}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--json",
		)
		if code != output.ExitError || out != "" || !strings.Contains(errOut, `"time_tracking_disabled"`) {
			t.Fatalf("disabled: code=%d out=%q err=%q", code, out, errOut)
		}
		reqs, _ := ws.snapshot()
		if len(reqs) != 1 || reqs[0].Path != "/rest/api/2/configuration" {
			t.Fatalf("expected only /configuration request, got %+v", reqs)
		}
	})

	// 2. /configuration 403 / 500 / malformed JSON / missing field -> degrades gracefully (cfg=nil).
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"403", http.StatusForbidden, `{"errorMessages":["forbidden"]}`},
		{"500", http.StatusInternalServerError, `{"errorMessages":["boom"]}`},
		{"malformed_json", http.StatusOK, `{not-json`},
		{"missing_enabled_field", http.StatusOK, `{}`},
	} {
		t.Run("config_degrade_"+tc.name, func(t *testing.T) {
			ws := newWorklogWriteTestServer(t)
			ws.configStatus = tc.status
			ws.configBody = tc.body
			cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

			// 30m still computes Remaining estimate locally.
			code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "add", "PROJ-123", "--time", "30m",
			)
			if code != output.ExitPreview || errOut != "" || !strings.Contains(out, "Remaining estimate: 4h -> 3h 30m (adjust: auto)") {
				t.Fatalf("degraded 30m: code=%d err=%q\n%s", code, errOut, out)
			}

			// 1d shows server-calculated and time_spent_seconds: null.
			code, out, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "add", "PROJ-123", "--time", "1d",
			)
			if code != output.ExitPreview || errOut != "" || !strings.Contains(out, "Remaining estimate: 4h -> server-calculated (adjust: auto)") {
				t.Fatalf("degraded 1d text: code=%d err=%q\n%s", code, errOut, out)
			}
			code, jsonOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "add", "PROJ-123", "--time", "1d", "--json",
			)
			if code != output.ExitPreview || errOut != "" ||
				!strings.Contains(jsonOut, `"time_spent_seconds":null`) ||
				!strings.Contains(jsonOut, `"remaining_after":"server-calculated"`) ||
				!strings.Contains(jsonOut, `"remaining_after_seconds":null`) {
				t.Fatalf("degraded 1d json: code=%d err=%q\n%s", code, errOut, jsonOut)
			}
		})
	}

	// 3. /configuration 401 / login redirect / network error propagates immediately without extra calls.
	t.Run("config_401_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.configStatus = http.StatusUnauthorized
		ws.configBody = `{"errorMessages":["unauthorized"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--json",
		)
		if code != output.ExitPermission || out != "" || !strings.Contains(errOut, `"unauthorized"`) {
			t.Fatalf("config 401: code=%d out=%q err=%q", code, out, errOut)
		}
		reqs, _ := ws.snapshot()
		if len(reqs) != 1 || reqs[0].Path != "/rest/api/2/configuration" {
			t.Fatalf("config 401 made extra calls: %+v", reqs)
		}
	})

	t.Run("config_login_redirect_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.configStatus = http.StatusFound
		ws.configLocation = "/login.jsp"
		ws.configBody = ""
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--json",
		)
		if code != output.ExitPermission || out != "" || !strings.Contains(errOut, `"auth_login_redirect"`) {
			t.Fatalf("config login redirect: code=%d out=%q err=%q", code, out, errOut)
		}
		reqs, _ := ws.snapshot()
		if len(reqs) != 1 || reqs[0].Path != "/rest/api/2/configuration" {
			t.Fatalf("config login redirect made extra calls: %+v", reqs)
		}
	})

	t.Run("config_network_error_propagates", func(t *testing.T) {
		closedSrv := httptest.NewServer(http.NotFoundHandler())
		closedURL := closedSrv.URL
		closedSrv.Close()
		cfgPath := writeTestConfig(t, closedURL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--json",
		)
		if code != output.ExitNetwork || out != "" || !strings.Contains(errOut, `"network_error"`) {
			t.Fatalf("config network error: code=%d out=%q err=%q", code, out, errOut)
		}
	})

	// 4. Duplicate check degradation: Truncated: true.
	t.Run("duplicate_check_truncated", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetBody = `{
			"startAt": 0,
			"maxResults": 1,
			"total": 5,
			"worklogs": [
				{
					"id": "10420",
					"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
					"started": "2026-12-25T09:00:00.000+0300",
					"timeSpent": "30m",
					"timeSpentSeconds": 1800
				}
			]
		}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m",
		)
		if code != output.ExitPreview || errOut != "" ||
			!strings.Contains(out, "duplicate check incomplete: Jira returned 1 of 5 worklogs") ||
			!strings.Contains(out, "10420") {
			t.Fatalf("truncated preview: code=%d err=%q\n%s", code, errOut, out)
		}

		code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--yes",
		)
		if code != 0 ||
			!strings.Contains(errOut, "warning: ") ||
			!strings.Contains(errOut, "duplicate check incomplete: Jira returned 1 of 5 worklogs") {
			t.Fatalf("truncated --yes: code=%d err=%q", code, errOut)
		}
	})

	// 5. Duplicate check degradation: GET .../worklog HTTP 500 falls back to GetIssueTimeTracking and does not block add.
	t.Run("duplicate_check_worklog_500_fallback", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetStatus = http.StatusInternalServerError
		ws.worklogsGetBody = `{"errorMessages":["worklog endpoint unavailable"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m",
		)
		if code != output.ExitPreview || errOut != "" ||
			!strings.Contains(out, "Upload fails") ||
			!strings.Contains(out, "Remaining estimate: 4h -> 3h 30m (adjust: auto)") ||
			!strings.Contains(out, "duplicate check skipped:") {
			t.Fatalf("worklog 500 fallback preview: code=%d err=%q\n%s", code, errOut, out)
		}

		ws.reset()
		code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--yes",
		)
		if code != 0 || !strings.Contains(errOut, "warning: duplicate check skipped:") {
			t.Fatalf("worklog 500 fallback --yes: code=%d err=%q", code, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 1 {
			t.Fatalf("expected POST to succeed after duplicate check fallback, got %d mutations", len(muts))
		}
	})

	// 6. Duplicate check: non-auth HTTP 500 on Myself skips duplicate check without blocking add or re-fetching issue.
	t.Run("myself_500_skips_duplicate_check", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.myselfStatus = http.StatusInternalServerError
		ws.myselfBody = `{"errorMessages":["myself unavailable"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal",
		)
		if code != output.ExitPreview || errOut != "" || !strings.Contains(out, "duplicate check skipped:") {
			t.Fatalf("myself 500 preview: code=%d err=%q\n%s", code, errOut, out)
		}
		reqs, _ := ws.snapshot()
		issueGETs := 0
		for _, r := range reqs {
			if r.Method == http.MethodGet && r.Path == "/rest/api/2/issue/PROJ-123" {
				issueGETs++
			}
		}
		if issueGETs != 1 {
			t.Fatalf("myself 500 should reuse GetWorklogs issue data (want 1 GET /issue/PROJ-123, got %d): %+v", issueGETs, reqs)
		}
	})

	// 7. Missing issue (404 on GET /issue/PROJ-123) still fails add with exit 4 (not_found).
	t.Run("missing_issue_404_not_swallowed", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.issueStatus = http.StatusNotFound
		ws.issueBody = `{"errorMessages":["Issue Does Not Exist"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--json",
		)
		if code != output.ExitNotFound || out != "" || !strings.Contains(errOut, `"not_found"`) {
			t.Fatalf("missing issue 404: code=%d out=%q err=%q", code, out, errOut)
		}
	})

	// 8. Duplicate check: 401 on Myself propagates exit 5 with auth hint (no POST).
	t.Run("myself_401_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.myselfStatus = http.StatusUnauthorized
		ws.myselfBody = `{"errorMessages":["unauthorized"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--yes",
		)
		if code != output.ExitPermission || out != "" || !strings.Contains(errOut, "atlctl auth login") {
			t.Fatalf("myself 401: code=%d out=%q err=%q", code, out, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("myself 401 must not send POST, got %+v", muts)
		}
	})
}

func TestJiraWorklogAddPostAmbiguousFailureHint(t *testing.T) {
	tmp := t.TempDir()

	cases := []struct {
		name             string
		status           int
		body             string
		wantExit         int
		wantCode         string
		wantRetryHint    bool
		wantOriginalHint string
	}{
		{
			name:             "http_500_network",
			status:           http.StatusInternalServerError,
			body:             `{"errorMessages":["internal error"]}`,
			wantExit:         output.ExitNetwork,
			wantCode:         "server_error",
			wantRetryHint:    true,
			wantOriginalHint: "check network/VPN or server health",
		},
		{
			name:          "truncated_json_201",
			status:        http.StatusCreated,
			body:          `{"id":"10`,
			wantExit:      output.ExitError,
			wantCode:      "invalid_json",
			wantRetryHint: true,
		},
		{
			name:          "missing_id_201",
			status:        http.StatusCreated,
			body:          `{"timeSpent":"30m","timeSpentSeconds":1800}`,
			wantExit:      output.ExitError,
			wantCode:      "invalid_response",
			wantRetryHint: true,
		},
		{
			name:          "http_400_no_retry_hint",
			status:        http.StatusBadRequest,
			body:          `{"errorMessages":["Time spent invalid"]}`,
			wantExit:      output.ExitError,
			wantCode:      "bad_request",
			wantRetryHint: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := newWorklogWriteTestServer(t)
			ws.postStatus = tc.status
			ws.postBody = tc.body
			cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

			code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--started", "2026-12-24 10:00", "--yes", "--json",
			)
			if code != tc.wantExit || out != "" {
				t.Fatalf("code=%d (want %d) out=%q err=%q", code, tc.wantExit, out, errOut)
			}
			var errEnv struct {
				Error struct {
					Code     string `json:"code"`
					ExitCode int    `json:"exit_code"`
					Hint     string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
				t.Fatalf("invalid error json: %v\n%s", err, errOut)
			}
			if errEnv.Error.Code != tc.wantCode || errEnv.Error.ExitCode != tc.wantExit {
				t.Fatalf("error = %+v, want code=%q exit=%d", errEnv.Error, tc.wantCode, tc.wantExit)
			}
			hasListHint := strings.Contains(errEnv.Error.Hint, "atlctl jira worklog list PROJ-123")
			if tc.wantRetryHint && !hasListHint {
				t.Fatalf("expected retry hint mentioning 'atlctl jira worklog list PROJ-123', got hint=%q", errEnv.Error.Hint)
			}
			if !tc.wantRetryHint && hasListHint {
				t.Fatalf("unexpected retry hint on %s: %q", tc.name, errEnv.Error.Hint)
			}
			if tc.wantOriginalHint != "" && !strings.Contains(errEnv.Error.Hint, tc.wantOriginalHint) {
				t.Fatalf("existing hint %q was not preserved in %q", tc.wantOriginalHint, errEnv.Error.Hint)
			}
		})
	}
}
