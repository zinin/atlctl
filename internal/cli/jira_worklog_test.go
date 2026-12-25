package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
