package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	worklogsGetBlock       bool

	myselfStatus int
	myselfBody   string

	postStatus int
	postBody   string
	onPost     func(r *http.Request, body []byte)

	worklogID        string
	worklogGetStatus int
	worklogGetBody   string
	putStatus        int
	putBody          string
	deleteStatus     int
	deleteBody       string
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
		worklogID:        "10421",
		worklogGetStatus: http.StatusOK,
		worklogGetBody: `{
			"id": "10421",
			"issueId": "10001",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"updateAuthor": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-24T10:00:00.000+0300",
			"created": "2026-12-24T11:00:00.000+0300",
			"updated": "2026-12-24T11:00:00.000+0300",
			"timeSpent": "1h",
			"timeSpentSeconds": 3600,
			"comment": "Initial work",
			"visibility": {"type": "role", "value": "Developers"}
		}`,
		putStatus: http.StatusOK,
		putBody: `{
			"id": "10421",
			"issueId": "10001",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-24T10:00:00.000+0300",
			"timeSpent": "1h",
			"timeSpentSeconds": 3600
		}`,
		deleteStatus: http.StatusNoContent,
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
		wlGetBlock := ws.worklogsGetBlock
		meStatus := ws.myselfStatus
		meBody := ws.myselfBody
		postStatus := ws.postStatus
		postBody := ws.postBody
		onPost := ws.onPost
		wlID := ws.worklogID
		wlOneStatus := ws.worklogGetStatus
		wlOneBody := ws.worklogGetBody
		putStatus := ws.putStatus
		putBody := ws.putBody
		delStatus := ws.deleteStatus
		delBody := ws.deleteBody
		ws.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/project":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"key":"PROJ"}]`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/configuration":
			if cfgStatus == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "0")
			}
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
			if wlGetBlock {
				<-r.Context().Done()
				return
			}
			if wlGetStatus == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "0")
			}
			if wlGetLoc != "" {
				w.Header().Set("Location", wlGetLoc)
			}
			if wlGetCT != "" {
				w.Header().Set("Content-Type", wlGetCT)
			}
			w.WriteHeader(wlGetStatus)
			_, _ = w.Write([]byte(wlGetBody))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/myself":
			if meStatus == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "0")
			}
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

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog/"+wlID:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(wlOneStatus)
			_, _ = w.Write([]byte(wlOneBody))

		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog/"+wlID:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(putStatus)
			_, _ = w.Write([]byte(putBody))

		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog/"+wlID:
			if delBody != "" {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(delStatus)
			if delBody != "" {
				_, _ = w.Write([]byte(delBody))
			}

		case strings.HasPrefix(r.URL.Path, "/rest/api/2/issue/PROJ-123/worklog/"):
			// Jira DC 10.3 empty-JSON 404 for wrong-issue / unknown worklog ID.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":[],"errors":{}}`))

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

func countReqs(reqs []recordedReq, method, path string) int {
	n := 0
	for _, r := range reqs {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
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
		{"empty comment-file", []string{"PROJ-123", "--time", "30m", "--comment-file", ""}, "invalid_file_path", ""},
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
	if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123"); got != 1 {
		t.Fatalf("preview made %d GET /issue/PROJ-123 calls, want exactly 1: %+v", got, reqs)
	}
	if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123/worklog"); got != 1 {
		t.Fatalf("preview made %d GET /issue/PROJ-123/worklog calls, want exactly 1: %+v", got, reqs)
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

	// 5. Duplicate check degradation: GET .../worklog HTTP 500 degrades without re-fetching /issue/{key} or blocking add.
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
		reqs, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("worklog 500 fallback preview sent mutations: %+v", muts)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123"); got != 1 {
			t.Fatalf("worklog 500 fallback preview made %d GET /issue/PROJ-123 calls, want exactly 1: %+v", got, reqs)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123/worklog"); got != 1 {
			t.Fatalf("worklog 500 fallback preview made %d GET /issue/PROJ-123/worklog calls, want exactly 1: %+v", got, reqs)
		}

		ws.reset()
		code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--yes",
		)
		if code != 0 || !strings.Contains(errOut, "warning: duplicate check skipped:") {
			t.Fatalf("worklog 500 fallback --yes: code=%d err=%q", code, errOut)
		}
		reqs, muts = ws.snapshot()
		if len(muts) != 1 {
			t.Fatalf("expected POST to succeed after duplicate check fallback, got %d mutations", len(muts))
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123"); got != 1 {
			t.Fatalf("worklog 500 fallback --yes made %d GET /issue/PROJ-123 calls, want exactly 1: %+v", got, reqs)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123/worklog"); got != 1 {
			t.Fatalf("worklog 500 fallback --yes made %d GET /issue/PROJ-123/worklog calls, want exactly 1: %+v", got, reqs)
		}
	})

	t.Run("duplicate_check_worklog_empty_object_fallback", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetBody = "{}"
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m",
		)
		if code != output.ExitPreview || errOut != "" || !strings.Contains(out, "duplicate check skipped:") {
			t.Fatalf("worklog empty object fallback preview: code=%d err=%q\n%s", code, errOut, out)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("worklog empty object fallback preview sent mutations: %+v", muts)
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
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123"); got != 1 {
			t.Fatalf("myself 500 should fetch issue once (want 1 GET /issue/PROJ-123, got %d): %+v", got, reqs)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123/worklog"); got != 1 {
			t.Fatalf("myself 500 made %d GET /issue/PROJ-123/worklog calls, want exactly 1: %+v", got, reqs)
		}
	})

	// 7. Missing issue (404 on GET /issue/PROJ-123) fails add with exit 4 (not_found) in a single issue GET.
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
		reqs, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("missing issue 404 sent mutations: %+v", muts)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123"); got != 1 {
			t.Fatalf("missing issue 404 made %d GET /issue/PROJ-123 calls, want exactly 1: %+v", got, reqs)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123/worklog"); got != 0 {
			t.Fatalf("missing issue 404 made %d GET /issue/PROJ-123/worklog calls, want 0: %+v", got, reqs)
		}
	})

	// 8. Duplicate check: 401 and login redirect on GET .../worklog propagate immediately without repeating /issue or POST.
	t.Run("worklog_401_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetStatus = http.StatusUnauthorized
		ws.worklogsGetBody = `{"errorMessages":["unauthorized"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--yes",
		)
		if code != output.ExitPermission || out != "" || !strings.Contains(errOut, "atlctl auth login") {
			t.Fatalf("worklog 401: code=%d out=%q err=%q", code, out, errOut)
		}
		reqs, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("worklog 401 must not send POST, got %+v", muts)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123"); got != 1 {
			t.Fatalf("worklog 401 made %d GET /issue/PROJ-123 calls, want 1: %+v", got, reqs)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/myself"); got != 0 {
			t.Fatalf("worklog 401 should not call /myself, got %d: %+v", got, reqs)
		}
	})

	t.Run("worklog_login_redirect_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetStatus = http.StatusFound
		ws.worklogsGetLocation = "/login.jsp"
		ws.worklogsGetBody = ""
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--yes", "--json",
		)
		if code != output.ExitPermission || out != "" || !strings.Contains(errOut, `"auth_login_redirect"`) {
			t.Fatalf("worklog login redirect: code=%d out=%q err=%q", code, out, errOut)
		}
		reqs, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("worklog login redirect must not send POST, got %+v", muts)
		}
		if got := countReqs(reqs, http.MethodGet, "/rest/api/2/issue/PROJ-123"); got != 1 {
			t.Fatalf("worklog login redirect made %d GET /issue/PROJ-123 calls, want 1: %+v", got, reqs)
		}
	})

	// 9. Duplicate check: 401 on Myself propagates exit 5 with auth hint (no POST).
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

	// 10. Duplicate check: timeout on GET .../worklog propagates exit 7 (timeout) with no POST.
	t.Run("worklog_timeout_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetBlock = true
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--timeout", "1s", "--yes", "--json",
		)
		if code != output.ExitNetwork || out != "" {
			t.Fatalf("worklog timeout: code=%d (want %d) out=%q err=%q", code, output.ExitNetwork, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "timeout" || errEnv.Error.ExitCode != output.ExitNetwork {
			t.Fatalf("worklog timeout error = %+v, want code=timeout exit=%d", errEnv.Error, output.ExitNetwork)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("worklog timeout must not send POST, got %+v", muts)
		}
	})

	// 11. /configuration 429 and 400 stop the command without issuing requests to other paths.
	t.Run("config_429_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.configStatus = http.StatusTooManyRequests
		ws.configBody = `{"errorMessages":["rate limited"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--json",
		)
		if code != output.ExitNetwork || out != "" {
			t.Fatalf("config 429: code=%d (want %d) out=%q err=%q", code, output.ExitNetwork, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "rate_limited" || errEnv.Error.ExitCode != output.ExitNetwork {
			t.Fatalf("config 429 error = %+v, want code=rate_limited exit=%d", errEnv.Error, output.ExitNetwork)
		}
		reqs, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("config 429 sent mutations: %+v", muts)
		}
		if len(reqs) == 0 {
			t.Fatal("config 429 recorded 0 requests")
		}
		for _, r := range reqs {
			if r.Path != "/rest/api/2/configuration" {
				t.Fatalf("config 429 made unexpected request to %s: %+v", r.Path, reqs)
			}
		}
	})

	t.Run("config_400_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.configStatus = http.StatusBadRequest
		ws.configBody = `{"errorMessages":["bad request"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--json",
		)
		if code != output.ExitError || out != "" {
			t.Fatalf("config 400: code=%d (want %d) out=%q err=%q", code, output.ExitError, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "bad_request" || errEnv.Error.ExitCode != output.ExitError {
			t.Fatalf("config 400 error = %+v, want code=bad_request exit=%d", errEnv.Error, output.ExitError)
		}
		reqs, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("config 400 sent mutations: %+v", muts)
		}
		if len(reqs) != 1 || reqs[0].Path != "/rest/api/2/configuration" {
			t.Fatalf("config 400 made unexpected calls: %+v", reqs)
		}
	})

	// 12. Duplicate check: 429 on GET .../worklog or /myself stops add --yes without POST; 400 degrades.
	t.Run("worklog_429_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetStatus = http.StatusTooManyRequests
		ws.worklogsGetBody = `{"errorMessages":["rate limited"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--yes", "--json",
		)
		if code != output.ExitNetwork || out != "" {
			t.Fatalf("worklog 429: code=%d (want %d) out=%q err=%q", code, output.ExitNetwork, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "rate_limited" || errEnv.Error.ExitCode != output.ExitNetwork {
			t.Fatalf("worklog 429 error = %+v, want code=rate_limited exit=%d", errEnv.Error, output.ExitNetwork)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("worklog 429 must not send POST, got %+v", muts)
		}
	})

	t.Run("myself_429_propagates", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.myselfStatus = http.StatusTooManyRequests
		ws.myselfBody = `{"errorMessages":["rate limited"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal", "--yes", "--json",
		)
		if code != output.ExitNetwork || out != "" {
			t.Fatalf("myself 429: code=%d (want %d) out=%q err=%q", code, output.ExitNetwork, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "rate_limited" || errEnv.Error.ExitCode != output.ExitNetwork {
			t.Fatalf("myself 429 error = %+v, want code=rate_limited exit=%d", errEnv.Error, output.ExitNetwork)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("myself 429 must not send POST, got %+v", muts)
		}
	})

	t.Run("duplicate_check_worklog_400_fallback", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogsGetStatus = http.StatusBadRequest
		ws.worklogsGetBody = `{"errorMessages":["bad request"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal",
		)
		if code != output.ExitPreview || errOut != "" || !strings.Contains(out, "duplicate check skipped:") {
			t.Fatalf("worklog 400 fallback preview: code=%d err=%q\n%s", code, errOut, out)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("worklog 400 fallback preview sent mutations: %+v", muts)
		}
	})
}

func TestIsDegradableConfigAndDuplicateCheckError(t *testing.T) {
	activeCtx := context.Background()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name       string
		ctx        context.Context
		err        error
		wantConfig bool
		wantDup    bool
	}{
		{"timeout", activeCtx, output.NewError(output.ExitNetwork, "timeout", "timed out", ""), false, false},
		{"network_error", activeCtx, output.NewError(output.ExitNetwork, "network_error", "dial failed", ""), false, false},
		{"unauthorized", activeCtx, output.NewError(output.ExitPermission, "unauthorized", "401", ""), false, false},
		{"auth_login_redirect", activeCtx, output.NewError(output.ExitPermission, "auth_login_redirect", "login redirect", ""), false, false},
		{"plain_error", activeCtx, errors.New("plain error"), false, false},
		{"rate_limited", activeCtx, output.NewError(output.ExitNetwork, "rate_limited", "429", ""), false, false},

		{"forbidden", activeCtx, output.NewError(output.ExitPermission, "forbidden", "403", ""), true, true},
		{"not_found", activeCtx, output.NewError(output.ExitNotFound, "not_found", "404", ""), true, true},
		{"server_error", activeCtx, output.NewError(output.ExitNetwork, "server_error", "500", ""), true, true},
		{"invalid_json", activeCtx, output.NewError(output.ExitError, "invalid_json", "bad json", ""), true, true},
		{"invalid_response", activeCtx, output.NewError(output.ExitError, "invalid_response", "bad body", ""), true, true},

		{"bad_request", activeCtx, output.NewError(output.ExitError, "bad_request", "400", ""), false, true},
		{"http_error", activeCtx, output.NewError(output.ExitError, "http_error", "418", ""), false, true},

		{"forbidden_canceled", canceledCtx, output.NewError(output.ExitPermission, "forbidden", "403", ""), false, false},
		{"not_found_canceled", canceledCtx, output.NewError(output.ExitNotFound, "not_found", "404", ""), false, false},
		{"server_error_canceled", canceledCtx, output.NewError(output.ExitNetwork, "server_error", "500", ""), false, false},
		{"invalid_json_canceled", canceledCtx, output.NewError(output.ExitError, "invalid_json", "bad json", ""), false, false},
		{"invalid_response_canceled", canceledCtx, output.NewError(output.ExitError, "invalid_response", "bad body", ""), false, false},
		{"bad_request_canceled", canceledCtx, output.NewError(output.ExitError, "bad_request", "400", ""), false, false},
		{"http_error_canceled", canceledCtx, output.NewError(output.ExitError, "http_error", "418", ""), false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDegradableConfigError(tc.ctx, tc.err); got != tc.wantConfig {
				t.Fatalf("isDegradableConfigError(%s) = %v, want %v", tc.name, got, tc.wantConfig)
			}
			if got := isDegradableDuplicateCheckError(tc.ctx, tc.err); got != tc.wantDup {
				t.Fatalf("isDegradableDuplicateCheckError(%s) = %v, want %v", tc.name, got, tc.wantDup)
			}
		})
	}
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

func TestJiraWorklogEditValidationOwnershipNoOpAndApply(t *testing.T) {
	tmp := t.TempDir()
	commentFile := filepath.Join(tmp, "edit-comment.txt")
	if err := os.WriteFile(commentFile, []byte("from file"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 0-HTTP exit 2 validation errors.
	t.Run("validation_zero_http", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		cases := []struct {
			name     string
			args     []string
			wantCode string
			wantHint string
		}{
			{"bare edit", []string{"PROJ-123", "10421"}, "no_changes", ""},
			{"dotdot id", []string{"PROJ-123", "..", "--time", "1h"}, "invalid_worklog_id", ""},
			{"alpha id", []string{"PROJ-123", "abc", "--time", "1h"}, "invalid_worklog_id", ""},
			{"empty id", []string{"PROJ-123", "", "--time", "1h"}, "invalid_worklog_id", ""},
			{"adjust manual with time", []string{"PROJ-123", "10421", "--time", "2h", "--adjust-estimate", "manual"}, "invalid_adjust_estimate", ""},
			{"adjust manual bare", []string{"PROJ-123", "10421", "--adjust-estimate", "manual"}, "invalid_adjust_estimate", ""},
			{"unpaired new-estimate", []string{"PROJ-123", "10421", "--time", "2h", "--new-estimate", "2h"}, "invalid_flag_combination", "--adjust-estimate new"},
			{"adjust new without new-estimate", []string{"PROJ-123", "10421", "--time", "2h", "--adjust-estimate", "new"}, "invalid_flag_combination", "--new-estimate"},
			{"blank visibility", []string{"PROJ-123", "10421", "--visibility", ""}, "invalid_visibility", ""},
			{"spaces visibility", []string{"PROJ-123", "10421", "--visibility", "   "}, "invalid_visibility", ""},
			{"invalid visibility", []string{"PROJ-123", "10421", "--visibility", "bad"}, "invalid_visibility", ""},
			{"decimal time", []string{"PROJ-123", "10421", "--time", "1.5h"}, "invalid_duration", "integer units"},
			{"zero time", []string{"PROJ-123", "10421", "--time", "0m"}, "invalid_duration", ""},
			{"date-only started", []string{"PROJ-123", "10421", "--started", "2026-12-24"}, "invalid_started", ""},
			{"conflicting comment flags", []string{"PROJ-123", "10421", "--comment", "a", "--comment-file", commentFile}, "conflicting_flags", ""},
			{"empty comment-file", []string{"PROJ-123", "10421", "--comment-file", ""}, "invalid_file_path", ""},
			{"invalid target", []string{"not-a-key", "10421", "--time", "2h"}, "invalid_jira_target", ""},
			{"invalid target before missing comment-file", []string{"not-a-key", "10421", "--comment-file", filepath.Join(tmp, "missing.txt")}, "invalid_jira_target", ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmdArgs := append([]string{"jira", "worklog", "edit"}, tc.args...)
				code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, cmdArgs...)
				if code != output.ExitUsage || out != "" {
					t.Fatalf("text: code=%d (want %d) out=%q err=%q", code, output.ExitUsage, out, errOut)
				}
				if tc.wantHint != "" && !strings.Contains(errOut, tc.wantHint) {
					t.Fatalf("text: missing hint %q in err=%q", tc.wantHint, errOut)
				}

				jsonArgs := append(append([]string{"jira", "worklog", "edit"}, tc.args...), "--json")
				code, out, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, jsonArgs...)
				if code != output.ExitUsage || out != "" {
					t.Fatalf("json: code=%d (want %d) out=%q err=%q", code, output.ExitUsage, out, errOut)
				}
				var errEnv struct {
					Error struct {
						Code     string `json:"code"`
						ExitCode int    `json:"exit_code"`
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

		// Invalid ID/target must not read stdin (--comment-file -).
		for _, badArgs := range [][]string{
			{"jira", "worklog", "edit", "PROJ-123", "..", "--comment-file", "-", "--json"},
			{"jira", "worklog", "edit", "not-a-key", "10421", "--comment-file", "-", "--json"},
		} {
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
			code := ExecuteWithRuntime(rt, badArgs)
			if code != output.ExitUsage || outBuf.String() != "" {
				t.Fatalf("%v: code=%d out=%q err=%q", badArgs, code, outBuf.String(), errBuf.String())
			}
			if n := stdinReader.reads.Load(); n != 0 {
				t.Fatalf("%v: stdin was read %d times, want 0", badArgs, n)
			}
		}

		reqs, _ := ws.snapshot()
		if len(reqs) != 0 {
			t.Fatalf("validation errors sent %d HTTP requests, want 0: %+v", len(reqs), reqs)
		}
	})

	// 2. read_only: exit 5, 0 HTTP requests.
	t.Run("read_only_zero_http", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		roCfg := writeTestConfig(t, ws.srv.URL, true, "tok")
		for _, args := range [][]string{
			{"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "2h", "--profile", "personal"},
			{"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "2h", "--yes", "--json", "--profile", "personal"},
		} {
			code, out, errOut := runCLIWithNow(t, roCfg, tmp, "", nil, fixedWorklogAddNow, args...)
			if code != output.ExitPermission || out != "" || !strings.Contains(errOut, "read_only") {
				t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errOut)
			}
		}
		reqs, _ := ws.snapshot()
		if len(reqs) != 0 {
			t.Fatalf("read_only sent %d HTTP requests, want 0: %+v", len(reqs), reqs)
		}
	})

	// 3. Non-owner: exit 5 (not_owner) BEFORE no-op check, even with identical field values.
	t.Run("non_owner_before_noop", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.myselfBody = `{"name":"otheruser","key":"JIRAUSER999","displayName":"Other User","active":true}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "1h",
			"--started", "2026-12-24T10:00:00+03:00",
			"--comment", "Initial work",
			"--visibility", "role:Developers",
			"--json",
		)
		if code != output.ExitPermission || out != "" ||
			!strings.Contains(errOut, `"not_owner"`) ||
			!strings.Contains(errOut, "cannot edit worklog 10421") {
			t.Fatalf("non-owner: code=%d out=%q err=%q", code, out, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("non-owner sent mutations: %+v", muts)
		}
	})

	// 4. Wrong-issue empty-JSON 404 from Jira 10.3 -> exit 4 with clean message and list hint.
	t.Run("wrong_issue_404", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "99999", "--time", "2h", "--json",
		)
		if code != output.ExitNotFound || out != "" {
			t.Fatalf("wrong issue 404: code=%d out=%q err=%q", code, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Hint    string `json:"hint"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "not_found" ||
			errEnv.Error.Message != "worklog 99999 not found on PROJ-123" ||
			errEnv.Error.Hint != "list worklogs with 'atlctl jira worklog list PROJ-123'" {
			t.Fatalf("unexpected 404 error: %+v", errEnv.Error)
		}
	})

	// 5. No-op with matching fields (different offset representing same second, trailing \n on comment).
	t.Run("noop_matching_fields", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		args := []string{
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "60m",
			"--started", "2026-12-24T07:00:00Z",
			"--comment", "Initial work\n",
			"--visibility", "role:Developers",
		}
		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, args...)
		if code != 0 || errOut != "" || !strings.Contains(out, "No changes:") {
			t.Fatalf("noop text: code=%d out=%q err=%q", code, out, errOut)
		}

		jsonArgs := append(append([]string{}, args...), "--yes", "--json")
		code, jsonOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, jsonArgs...)
		if code != 0 || errOut != "" {
			t.Fatalf("noop json: code=%d out=%q err=%q", code, jsonOut, errOut)
		}
		var env struct {
			Data struct {
				Result  map[string]any `json:"result"`
				Journal bool           `json:"journal"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(jsonOut), &env); err != nil {
			t.Fatalf("unmarshal noop json: %v\n%s", err, jsonOut)
		}
		if env.Data.Journal ||
			env.Data.Result["changed"] != false ||
			env.Data.Result["id"] != "10421" ||
			env.Data.Result["issue"] != "PROJ-123" {
			t.Fatalf("unexpected noop json: %+v", env.Data)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("noop sent mutations: %+v", muts)
		}
	})

	// 6. No-op fields + explicit --adjust-estimate new --new-estimate 2h -> exit 2 (no_changes) with hint.
	t.Run("noop_with_adjust_new_fails", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "1h",
			"--adjust-estimate", "new", "--new-estimate", "2h",
			"--yes", "--json",
		)
		if code != output.ExitUsage || out != "" ||
			!strings.Contains(errOut, `"no_changes"`) ||
			!strings.Contains(errOut, "atlctl jira issue update") {
			t.Fatalf("noop + adjust new: code=%d out=%q err=%q", code, out, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("noop + adjust new sent mutations: %+v", muts)
		}
	})

	// 7. Non-time edit (--comment without --adjust-estimate): preview + PUT?adjustEstimate=leave preserving visibility.
	t.Run("non_time_edit_leave_and_keep_visibility", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--comment", "Updated **bold** note",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("non-time preview: code=%d err=%q\n%s", code, errOut, out)
		}
		for _, want := range []string{
			"PREVIEW — nothing has been changed.",
			"Operation: edit worklog 10421 on PROJ-123 (Upload fails)",
			"Visibility: role:Developers (kept)",
			"Remaining estimate: 4h (unchanged, adjust: leave)",
			"-Initial work",
			"+Updated **bold** note",
			"Warnings:",
			`"**...**" looks like Markdown`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("non-time preview missing %q:\n%s", want, out)
			}
		}

		ws.reset()
		code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--comment", "Updated **bold** note",
			"--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("non-time --yes: code=%d err=%q", code, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 1 || muts[0].Method != http.MethodPut || muts[0].Path != "/rest/api/2/issue/PROJ-123/worklog/10421" {
			t.Fatalf("unexpected mutations: %+v", muts)
		}
		q, _ := url.ParseQuery(muts[0].Query)
		if q.Get("adjustEstimate") != "leave" {
			t.Fatalf("non-time edit query = %q, want adjustEstimate=leave", muts[0].Query)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(muts[0].Body), &body); err != nil {
			t.Fatalf("unmarshal PUT body: %v", err)
		}
		if body["comment"] != "Updated **bold** note" {
			t.Fatalf("PUT body.comment = %v", body["comment"])
		}
		visMap, ok := body["visibility"].(map[string]any)
		if !ok || visMap["type"] != "role" || visMap["value"] != "Developers" {
			t.Fatalf("PUT body must preserve visibility, got %#v", body["visibility"])
		}
		if _, hasTime := body["timeSpent"]; hasTime {
			t.Fatalf("non-time edit must omit timeSpent, got %#v", body)
		}
		if _, hasStarted := body["started"]; hasStarted {
			t.Fatalf("non-time edit must omit started, got %#v", body)
		}
	})

	// 8. Passing unchanged --visibility role:Developers + --time 1h STILL sends visibility in PUT body.
	t.Run("unchanged_visibility_still_sent_in_put", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogGetBody = `{
			"id": "10421",
			"issueId": "10001",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-24T10:00:00.000+0300",
			"timeSpent": "30m",
			"timeSpentSeconds": 1800,
			"comment": "Initial work",
			"visibility": {"type": "role", "value": "Developers"}
		}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, _, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "1h",
			"--visibility", "role:Developers",
			"--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("edit unchanged vis: code=%d err=%q", code, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 1 {
			t.Fatalf("expected 1 PUT, got %d", len(muts))
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(muts[0].Body), &body); err != nil {
			t.Fatal(err)
		}
		visMap, ok := body["visibility"].(map[string]any)
		if !ok || visMap["type"] != "role" || visMap["value"] != "Developers" {
			t.Fatalf("unchanged --visibility must still be sent in PUT body, got %#v", body)
		}
		if _, hasComment := body["comment"]; hasComment {
			t.Fatalf("omitted --comment must omit comment from PUT body, got %#v", body)
		}
		if body["timeSpent"] != "1h" {
			t.Fatalf("PUT body.timeSpent = %v, want 1h", body["timeSpent"])
		}
	})

	// 9. Clearing comment with --comment "" sends "comment": "" in PUT; omitting --comment omits it.
	t.Run("clear_comment_vs_omit_comment", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, _, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--comment", "",
			"--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("clear comment: code=%d err=%q", code, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 1 {
			t.Fatalf("expected 1 PUT, got %d", len(muts))
		}
		var clearBody map[string]any
		if err := json.Unmarshal([]byte(muts[0].Body), &clearBody); err != nil {
			t.Fatal(err)
		}
		val, exists := clearBody["comment"]
		if !exists || val != "" {
			t.Fatalf("clearing comment must send \"comment\":\"\", got exists=%v val=%#v", exists, val)
		}

		ws.reset()
		code, _, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "2h",
			"--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("omit comment: code=%d err=%q", code, errOut)
		}
		_, muts = ws.snapshot()
		var omitBody map[string]any
		if err := json.Unmarshal([]byte(muts[0].Body), &omitBody); err != nil {
			t.Fatal(err)
		}
		if _, exists := omitBody["comment"]; exists {
			t.Fatalf("omitting --comment must omit \"comment\" from PUT body, got %#v", omitBody)
		}
	})

	// 10. --yes text & JSON data.result + journal.jsonl (with --adjust-estimate new --new-estimate 2h, no comment text).
	t.Run("yes_text_json_and_journal", func(t *testing.T) {
		const secretComment = "SECRET_EDIT_COMMENT_8842"
		const secretToken = "SECRET_PAT_EDIT_9941"

		ws := newWorklogWriteTestServer(t)
		ws.putBody = `{
			"id": "10421",
			"issueId": "10001",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-24T12:00:00.000+0300",
			"timeSpent": "2h",
			"timeSpentSeconds": 7200
		}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, secretToken)
		stateDir := filepath.Join(tmp, "edit-state")
		env := map[string]string{"XDG_STATE_HOME": stateDir}

		code, jsonOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "2h",
			"--started", "2026-12-24 12:00",
			"--comment", secretComment,
			"--adjust-estimate", "new",
			"--new-estimate", "2h",
			"--yes", "--json",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("edit --yes --json: code=%d out=%q err=%q", code, jsonOut, errOut)
		}
		if strings.Contains(jsonOut, secretComment) || strings.Contains(jsonOut, secretToken) {
			t.Fatalf("edit --yes --json leaked comment or token:\n%s", jsonOut)
		}

		_, muts := ws.snapshot()
		if len(muts) != 1 {
			t.Fatalf("expected 1 PUT, got %d", len(muts))
		}
		q, _ := url.ParseQuery(muts[0].Query)
		if q.Get("adjustEstimate") != "new" || q.Get("newEstimate") != "2h" {
			t.Fatalf("unexpected edit query: %q", muts[0].Query)
		}
		var putBody map[string]any
		if err := json.Unmarshal([]byte(muts[0].Body), &putBody); err != nil {
			t.Fatalf("unmarshal PUT body: %v\n%s", err, muts[0].Body)
		}
		if putBody["started"] != "2026-12-24T12:00:00.000+0300" ||
			putBody["timeSpent"] != "2h" ||
			putBody["comment"] != secretComment {
			t.Fatalf("unexpected PUT body: %+v", putBody)
		}

		var envOut struct {
			SchemaVersion int `json:"schema_version"`
			Data          struct {
				Operation string         `json:"operation"`
				Result    map[string]any `json:"result"`
				Journal   bool           `json:"journal"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(jsonOut), &envOut); err != nil {
			t.Fatalf("unmarshal edit json: %v\n%s", err, jsonOut)
		}
		r := envOut.Data.Result
		if !envOut.Data.Journal ||
			r["id"] != "10421" ||
			r["issue"] != "PROJ-123" ||
			r["url"] != ws.srv.URL+"/browse/PROJ-123" ||
			r["started"] != "2026-12-24T12:00:00+03:00" ||
			r["time_spent"] != "2h" ||
			r["time_spent_seconds"] != float64(7200) ||
			r["adjust_estimate"] != "new" {
			t.Fatalf("unexpected edit result: %+v", r)
		}
		if _, hasComment := r["comment"]; hasComment {
			t.Fatalf("edit data.result must not contain comment: %+v", r)
		}
		ufRaw, ok := r["updated_fields"].([]any)
		if !ok || len(ufRaw) != 3 {
			t.Fatalf("unexpected updated_fields: %#v", r["updated_fields"])
		}

		journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
		rawJournal, err := os.ReadFile(journalPath)
		if err != nil {
			t.Fatalf("read journal: %v", err)
		}
		if strings.Contains(string(rawJournal), secretComment) || strings.Contains(string(rawJournal), secretToken) || strings.Contains(string(rawJournal), `"comment":`) {
			t.Fatalf("journal leaked comment or token:\n%s", string(rawJournal))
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
		if _, hasCommentKey := jEntry.Details["comment"]; hasCommentKey {
			t.Fatalf("journal details must not contain comment key: %+v", jEntry.Details)
		}
		if jEntry.Command != "jira worklog edit" || jEntry.Target != "PROJ-123/10421" || jEntry.Result != "ok" || jEntry.ExitCode != 0 {
			t.Fatalf("unexpected journal entry: %+v", jEntry)
		}
		if jEntry.Details["worklog_id"] != "10421" ||
			jEntry.Details["adjust_estimate"] != "new" ||
			jEntry.Details["new_estimate"] != "2h" ||
			jEntry.Details["time_spent"] != "2h" ||
			jEntry.Details["time_spent_seconds"] != float64(7200) {
			t.Fatalf("unexpected journal details: %+v", jEntry.Details)
		}
		jUFRaw, ok := jEntry.Details["updated_fields"].([]any)
		if !ok {
			t.Fatalf("journal details missing updated_fields: %+v", jEntry.Details)
		}
		jUF := make([]string, 0, len(jUFRaw))
		for _, item := range jUFRaw {
			s, ok := item.(string)
			if !ok {
				t.Fatalf("journal updated_fields element = %#v, want string", item)
			}
			jUF = append(jUF, s)
		}
		if !slices.Equal(jUF, []string{"time_spent", "started", "comment"}) {
			t.Fatalf("journal updated_fields = %q, want [time_spent started comment]", jUF)
		}

		// Text output check (also verify ANSI sanitization on returned ID).
		ws.putBody = `{"id":"10421\u001b[31m","started":"2026-12-24T12:00:00.000+0300","timeSpent":"2h","timeSpentSeconds":7200}`
		code, textOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "2h", "--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("edit --yes text: code=%d err=%q\n%s", code, errOut, textOut)
		}
		if strings.Contains(textOut, "\x1b") {
			t.Fatalf("edit --yes text leaked raw ANSI:\n%q", textOut)
		}
		for _, want := range []string{
			"[personal · " + config.DisplayHost(ws.srv.URL) + "]\n",
			"Updated worklog 10421\uFFFD[31m on PROJ-123 (",
			"URL: " + ws.srv.URL + "/browse/PROJ-123\n",
		} {
			if !strings.Contains(textOut, want) {
				t.Fatalf("edit --yes text missing %q:\n%s", want, textOut)
			}
		}
	})

	// 11. Visibility change preview (none -> role, role -> group) + timeTrackingEnabled: false + degraded config 1d no-op.
	t.Run("visibility_change_config_disabled_and_degraded_noop", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.configBody = `{"timeTrackingEnabled":false}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "2h", "--json",
		)
		if code != output.ExitError || out != "" || !strings.Contains(errOut, `"time_tracking_disabled"`) {
			t.Fatalf("edit time_tracking_disabled: code=%d out=%q err=%q", code, out, errOut)
		}

		// Visibility change from existing role:Developers -> group:jira-developers,
		// plus --time and --started preview assertions (text and JSON).
		wsVis := newWorklogWriteTestServer(t)
		cfgVis := writeTestConfig(t, wsVis.srv.URL, false, "tok")
		code, roleToGroupOut, errOut := runCLIWithNow(t, cfgVis, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "2h",
			"--started", "2026-12-24 12:00",
			"--visibility", "group:jira-developers",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("edit time/started/vis text preview: code=%d err=%q\n%s", code, errOut, roleToGroupOut)
		}
		for _, want := range []string{
			"Time spent: 1h -> 2h",
			"Started: 2026-12-24 10:00+03:00 -> 2026-12-24 12:00+03:00",
			"Visibility: role:Developers -> group:jira-developers",
			"Remaining estimate: 4h -> 3h (adjust: auto)",
		} {
			if !strings.Contains(roleToGroupOut, want) {
				t.Fatalf("edit preview text missing %q:\n%s", want, roleToGroupOut)
			}
		}

		code, roleToGroupJSON, errOut := runCLIWithNow(t, cfgVis, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "2h",
			"--started", "2026-12-24 12:00",
			"--visibility", "group:jira-developers",
			"--json",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("edit time/started/vis json preview: code=%d err=%q\n%s", code, errOut, roleToGroupJSON)
		}
		var editPrevEnv struct {
			Data struct {
				Preview bool           `json:"preview"`
				Changes map[string]any `json:"changes"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(roleToGroupJSON), &editPrevEnv); err != nil {
			t.Fatalf("unmarshal edit preview json: %v\n%s", err, roleToGroupJSON)
		}
		ec := editPrevEnv.Data.Changes
		if !editPrevEnv.Data.Preview ||
			ec["time_spent_before"] != "1h" ||
			ec["time_spent_after"] != "2h" ||
			ec["started_before"] != "2026-12-24T10:00:00+03:00" ||
			ec["started_after"] != "2026-12-24T12:00:00+03:00" ||
			ec["visibility_before"] != "role:Developers" ||
			ec["visibility_after"] != "group:jira-developers" ||
			ec["adjust_estimate"] != "auto" ||
			ec["remaining_before"] != "4h" ||
			ec["remaining_after"] != "3h" {
			t.Fatalf("unexpected edit preview changes: %+v", ec)
		}
		if _, muts := wsVis.snapshot(); len(muts) != 0 {
			t.Fatalf("edit preview sent mutations: %+v", muts)
		}

		// Visibility change from nil -> role:Developers.
		ws2 := newWorklogWriteTestServer(t)
		ws2.worklogGetBody = `{
			"id": "10421",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-24T10:00:00.000+0300",
			"timeSpent": "1d",
			"timeSpentSeconds": 28800,
			"comment": "Initial work"
		}`
		cfg2 := writeTestConfig(t, ws2.srv.URL, false, "tok")
		code, prevOut, errOut := runCLIWithNow(t, cfg2, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421", "--visibility", "role:Developers",
		)
		if code != output.ExitPreview || errOut != "" || !strings.Contains(prevOut, "Visibility: none -> role:Developers") {
			t.Fatalf("vis nil->role preview: code=%d err=%q\n%s", code, errOut, prevOut)
		}
		code, prevJSON, errOut := runCLIWithNow(t, cfg2, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421", "--visibility", "role:Developers", "--json",
		)
		if code != output.ExitPreview || errOut != "" ||
			!strings.Contains(prevJSON, `"visibility_before":null`) ||
			!strings.Contains(prevJSON, `"visibility_after":"role:Developers"`) {
			t.Fatalf("vis nil->role json: code=%d err=%q\n%s", code, errOut, prevJSON)
		}

		// Non-time edit when existing.Visibility is nil omits "visibility" from PUT body.
		ws2.reset()
		code, _, errOut = runCLIWithNow(t, cfg2, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421", "--comment", "New note", "--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("edit nil vis --yes: code=%d err=%q", code, errOut)
		}
		_, muts := ws2.snapshot()
		var body map[string]any
		_ = json.Unmarshal([]byte(muts[0].Body), &body)
		if _, hasVis := body["visibility"]; hasVis {
			t.Fatalf("expected visibility omitted when nil, got %#v", body)
		}

		// Degraded /configuration (403): --time "1D" matches existing "1d" -> No changes.
		ws2.configStatus = http.StatusForbidden
		ws2.configBody = `{"errorMessages":["forbidden"]}`
		ws2.reset()
		code, noopOut, errOut := runCLIWithNow(t, cfg2, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "1D",
		)
		if code != 0 || errOut != "" || !strings.Contains(noopOut, "No changes:") {
			t.Fatalf("degraded 1D noop: code=%d out=%q err=%q", code, noopOut, errOut)
		}
		_, muts = ws2.snapshot()
		if len(muts) != 0 {
			t.Fatalf("degraded 1D noop sent mutations: %+v", muts)
		}
	})

	t.Run("started_subminute_change_preview_shows_seconds", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogGetBody = strings.Replace(ws.worklogGetBody, "2026-12-24T10:00:00.000+0300", "2026-12-25T11:45:37.000+0300", 1)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--started", "2026-12-25 11:45",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("subminute started preview: code=%d (want %d) err=%q\nout:\n%s", code, output.ExitPreview, errOut, out)
		}
		want := "Started: 2026-12-25T11:45:37+03:00 -> 2026-12-25T11:45:00+03:00"
		if !strings.Contains(out, want) {
			t.Fatalf("subminute started preview missing %q:\n%s", want, out)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("preview sent mutations: %+v", muts)
		}
	})

	t.Run("non_time_edit_explicit_adjust_and_started_only", func(t *testing.T) {
		t.Run("comment_with_adjust_new", func(t *testing.T) {
			ws := newWorklogWriteTestServer(t)
			cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

			code, _, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "edit", "PROJ-123", "10421",
				"--comment", "New note",
				"--adjust-estimate", "new",
				"--new-estimate", "2h",
				"--yes",
			)
			if code != 0 || errOut != "" {
				t.Fatalf("edit comment + adjust new: code=%d err=%q", code, errOut)
			}
			_, muts := ws.snapshot()
			if len(muts) != 1 || muts[0].Method != http.MethodPut {
				t.Fatalf("expected 1 PUT, got %+v", muts)
			}
			q, _ := url.ParseQuery(muts[0].Query)
			if q.Get("adjustEstimate") != "new" || q.Get("newEstimate") != "2h" {
				t.Fatalf("unexpected query: %q", muts[0].Query)
			}
		})

		t.Run("comment_with_adjust_auto", func(t *testing.T) {
			ws := newWorklogWriteTestServer(t)
			cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

			code, _, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "edit", "PROJ-123", "10421",
				"--comment", "New note",
				"--adjust-estimate", "auto",
				"--yes",
			)
			if code != 0 || errOut != "" {
				t.Fatalf("edit comment + adjust auto: code=%d err=%q", code, errOut)
			}
			_, muts := ws.snapshot()
			if len(muts) != 1 || muts[0].Method != http.MethodPut {
				t.Fatalf("expected 1 PUT, got %+v", muts)
			}
			q, _ := url.ParseQuery(muts[0].Query)
			if q.Get("adjustEstimate") != "auto" {
				t.Fatalf("unexpected query: %q", muts[0].Query)
			}
		})

		t.Run("started_only_sends_leave_and_started_body", func(t *testing.T) {
			ws := newWorklogWriteTestServer(t)
			cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

			code, _, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "edit", "PROJ-123", "10421",
				"--started", "2026-12-24 12:00",
				"--yes",
			)
			if code != 0 || errOut != "" {
				t.Fatalf("edit started only: code=%d err=%q", code, errOut)
			}
			_, muts := ws.snapshot()
			if len(muts) != 1 || muts[0].Method != http.MethodPut {
				t.Fatalf("expected 1 PUT, got %+v", muts)
			}
			q, _ := url.ParseQuery(muts[0].Query)
			if q.Get("adjustEstimate") != "leave" {
				t.Fatalf("unexpected query: %q, want adjustEstimate=leave", muts[0].Query)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(muts[0].Body), &body); err != nil {
				t.Fatalf("unmarshal PUT body: %v\n%s", err, muts[0].Body)
			}
			if body["started"] != "2026-12-24T12:00:00.000+0300" {
				t.Fatalf("PUT body.started = %#v, want 2026-12-24T12:00:00.000+0300", body["started"])
			}
			if _, hasTime := body["timeSpent"]; hasTime {
				t.Fatalf("started-only edit must omit timeSpent, got %#v", body)
			}
			if _, hasComment := body["comment"]; hasComment {
				t.Fatalf("started-only edit must omit comment, got %#v", body)
			}
		})
	})

	t.Run("put_404_normalized", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.putStatus = http.StatusNotFound
		ws.putBody = `{"errorMessages":[],"errors":{}}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "2h", "--yes", "--json",
		)
		if code != output.ExitNotFound || out != "" {
			t.Fatalf("PUT 404: code=%d (want %d) out=%q err=%q", code, output.ExitNotFound, out, errOut)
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
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "not_found" ||
			errEnv.Error.ExitCode != output.ExitNotFound ||
			errEnv.Error.Message != "worklog 10421 not found on PROJ-123" ||
			errEnv.Error.Hint != "list worklogs with 'atlctl jira worklog list PROJ-123'" {
			t.Fatalf("unexpected PUT 404 error: %+v", errEnv.Error)
		}
		_, muts := ws.snapshot()
		if len(muts) != 1 || muts[0].Method != http.MethodPut {
			t.Fatalf("expected 1 PUT mutation, got %+v", muts)
		}
	})

	t.Run("noop_started_subsecond_truncation", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.worklogGetBody = strings.Replace(ws.worklogGetBody, "2026-12-24T10:00:00.000+0300", "2026-12-24T10:00:00.500+0300", 1)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--started", "2026-12-24T10:00:00+03:00",
		)
		if code != 0 || errOut != "" || !strings.Contains(out, "No changes:") {
			t.Fatalf("subsecond noop: code=%d out=%q err=%q", code, out, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("subsecond noop sent mutations: %+v", muts)
		}
	})

	t.Run("noop_with_adjust_leave_and_auto", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		for _, mode := range []string{"leave", "auto"} {
			ws.reset()
			code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
				"jira", "worklog", "edit", "PROJ-123", "10421",
				"--time", "1h",
				"--adjust-estimate", mode,
				"--yes",
			)
			if code != 0 || errOut != "" || !strings.Contains(out, "No changes:") {
				t.Fatalf("noop + adjust %s: code=%d out=%q err=%q", mode, code, out, errOut)
			}
			_, muts := ws.snapshot()
			if len(muts) != 0 {
				t.Fatalf("noop + adjust %s sent mutations: %+v", mode, muts)
			}
		}
	})

	t.Run("comment_file_stdin_normalizes_crlf", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, _, errOut := runCLIWithNow(t, cfgPath, tmp, "Line 1\r\nLine 2\r\n", nil, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--comment-file", "-",
			"--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("edit stdin comment: code=%d err=%q", code, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 1 || muts[0].Method != http.MethodPut {
			t.Fatalf("expected 1 PUT, got %+v", muts)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(muts[0].Body), &body); err != nil {
			t.Fatalf("unmarshal PUT body: %v\n%s", err, muts[0].Body)
		}
		if body["comment"] != "Line 1\nLine 2\n" {
			t.Fatalf("PUT body.comment = %q, want %q", body["comment"], "Line 1\nLine 2\n")
		}
	})
}

func TestJiraWorklogDeleteValidationOwnershipPreviewAndApply(t *testing.T) {
	tmp := t.TempDir()

	// 1. 0-HTTP exit 2 validation errors.
	t.Run("validation_zero_http", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		cases := []struct {
			name     string
			args     []string
			wantCode string
			wantHint string
		}{
			{"dotdot id", []string{"PROJ-123", ".."}, "invalid_worklog_id", ""},
			{"empty id", []string{"PROJ-123", ""}, "invalid_worklog_id", ""},
			{"alpha id", []string{"PROJ-123", "abc"}, "invalid_worklog_id", ""},
			{"unpaired new-estimate", []string{"PROJ-123", "10421", "--new-estimate", "2h"}, "invalid_flag_combination", "--adjust-estimate new"},
			{"adjust new without new-estimate", []string{"PROJ-123", "10421", "--adjust-estimate", "new"}, "invalid_flag_combination", "--new-estimate"},
			{"unpaired increase-by", []string{"PROJ-123", "10421", "--increase-by", "30m"}, "invalid_flag_combination", "--adjust-estimate manual"},
			{"adjust manual without increase-by", []string{"PROJ-123", "10421", "--adjust-estimate", "manual"}, "invalid_flag_combination", "--increase-by"},
			{"zero increase-by", []string{"PROJ-123", "10421", "--adjust-estimate", "manual", "--increase-by", "0m"}, "invalid_duration", ""},
			{"unitless new-estimate", []string{"PROJ-123", "10421", "--adjust-estimate", "new", "--new-estimate", "0"}, "invalid_duration", "specify units"},
			{"invalid adjust mode", []string{"PROJ-123", "10421", "--adjust-estimate", "bogus"}, "invalid_adjust_estimate", ""},
			{"invalid target", []string{"not-a-key", "10421"}, "invalid_jira_target", ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmdArgs := append([]string{"jira", "worklog", "delete"}, tc.args...)
				code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, cmdArgs...)
				if code != output.ExitUsage || out != "" {
					t.Fatalf("text: code=%d (want %d) out=%q err=%q", code, output.ExitUsage, out, errOut)
				}
				if tc.wantHint != "" && !strings.Contains(errOut, tc.wantHint) {
					t.Fatalf("text: missing hint %q in err=%q", tc.wantHint, errOut)
				}

				jsonArgs := append(append([]string{"jira", "worklog", "delete"}, tc.args...), "--json")
				code, out, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow, jsonArgs...)
				if code != output.ExitUsage || out != "" {
					t.Fatalf("json: code=%d (want %d) out=%q err=%q", code, output.ExitUsage, out, errOut)
				}
				var errEnv struct {
					Error struct {
						Code     string `json:"code"`
						ExitCode int    `json:"exit_code"`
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

		reqs, _ := ws.snapshot()
		if len(reqs) != 0 {
			t.Fatalf("validation errors sent %d HTTP requests, want 0: %+v", len(reqs), reqs)
		}
	})

	// 2. read_only: exit 5, 0 HTTP requests.
	t.Run("read_only_zero_http", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		roCfg := writeTestConfig(t, ws.srv.URL, true, "tok")
		for _, args := range [][]string{
			{"jira", "worklog", "delete", "PROJ-123", "10421", "--profile", "personal"},
			{"jira", "worklog", "delete", "PROJ-123", "10421", "--yes", "--json", "--profile", "personal"},
		} {
			code, out, errOut := runCLIWithNow(t, roCfg, tmp, "", nil, fixedWorklogAddNow, args...)
			if code != output.ExitPermission || out != "" || !strings.Contains(errOut, "read_only") {
				t.Fatalf("%v: code=%d out=%q err=%q", args, code, out, errOut)
			}
		}
		reqs, _ := ws.snapshot()
		if len(reqs) != 0 {
			t.Fatalf("read_only sent %d HTTP requests, want 0: %+v", len(reqs), reqs)
		}
	})

	// 3. Non-owner: exit 5 (not_owner, "cannot delete worklog 10421").
	t.Run("non_owner", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.myselfBody = `{"name":"otheruser","key":"JIRAUSER999","displayName":"Other User","active":true}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421", "--json",
		)
		if code != output.ExitPermission || out != "" ||
			!strings.Contains(errOut, `"not_owner"`) ||
			!strings.Contains(errOut, "cannot delete worklog 10421") {
			t.Fatalf("non-owner: code=%d out=%q err=%q", code, out, errOut)
		}
		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("non-owner sent mutations: %+v", muts)
		}
	})

	// 4. Wrong-issue empty-JSON 404 -> exit 4 with clean message and list hint.
	t.Run("wrong_issue_404", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "99999", "--json",
		)
		if code != output.ExitNotFound || out != "" {
			t.Fatalf("wrong issue 404: code=%d out=%q err=%q", code, out, errOut)
		}
		var errEnv struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Hint    string `json:"hint"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "not_found" ||
			errEnv.Error.Message != "worklog 99999 not found on PROJ-123" ||
			errEnv.Error.Hint != "list worklogs with 'atlctl jira worklog list PROJ-123'" {
			t.Fatalf("unexpected 404 error: %+v", errEnv.Error)
		}
	})

	// 5. Preview (exit 10, 0 mutations): text and JSON.
	t.Run("preview_text_and_json", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("delete preview text: code=%d err=%q\n%s", code, errOut, out)
		}
		for _, want := range []string{
			"PREVIEW — nothing has been changed.",
			"Operation: delete worklog 10421 on PROJ-123 (Upload fails)",
			"ID: 10421 | Author: Ivan Petrov (ipetrov) | Started: 2026-12-24 10:00+03:00",
			"Time spent: 1h",
			"Visibility: role:Developers",
			"Remaining estimate: 4h -> 5h (adjust: auto)",
			"| Initial work",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("delete preview text missing %q:\n%s", want, out)
			}
		}

		code, jsonOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421", "--json",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("delete preview json: code=%d err=%q\n%s", code, errOut, jsonOut)
		}
		var prevEnv struct {
			Data struct {
				Preview  bool           `json:"preview"`
				Target   map[string]any `json:"target"`
				Changes  map[string]any `json:"changes"`
				Warnings []string       `json:"warnings"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(jsonOut), &prevEnv); err != nil {
			t.Fatalf("unmarshal delete preview json: %v\n%s", err, jsonOut)
		}
		if !prevEnv.Data.Preview ||
			prevEnv.Data.Target["issue"] != "PROJ-123" ||
			prevEnv.Data.Target["worklog_id"] != "10421" ||
			prevEnv.Data.Target["author"] != "ipetrov" ||
			prevEnv.Data.Changes["time_spent"] != "1h" ||
			prevEnv.Data.Changes["time_spent_seconds"] != float64(3600) ||
			prevEnv.Data.Changes["adjust_estimate"] != "auto" ||
			prevEnv.Data.Changes["remaining_before"] != "4h" ||
			prevEnv.Data.Changes["remaining_after"] != "5h" ||
			prevEnv.Data.Changes["visibility"] != "role:Developers" ||
			prevEnv.Data.Changes["comment"] != "Initial work" ||
			prevEnv.Data.Warnings == nil || len(prevEnv.Data.Warnings) != 0 {
			t.Fatalf("unexpected delete preview data: %+v", prevEnv.Data)
		}

		// Manual mode preview (--adjust-estimate manual --increase-by 1h): text and JSON.
		code, manOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421",
			"--adjust-estimate", "manual", "--increase-by", "1h",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("delete manual preview text: code=%d err=%q\n%s", code, errOut, manOut)
		}
		for _, want := range []string{
			"Remaining estimate: 4h -> 5h (adjust: manual)",
			"Increase by: 1h",
		} {
			if !strings.Contains(manOut, want) {
				t.Fatalf("delete manual preview text missing %q:\n%s", want, manOut)
			}
		}

		code, manJSON, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421",
			"--adjust-estimate", "manual", "--increase-by", "1h",
			"--json",
		)
		if code != output.ExitPreview || errOut != "" {
			t.Fatalf("delete manual preview json: code=%d err=%q\n%s", code, errOut, manJSON)
		}
		var manPrevEnv struct {
			Data struct {
				Preview bool           `json:"preview"`
				Changes map[string]any `json:"changes"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(manJSON), &manPrevEnv); err != nil {
			t.Fatalf("unmarshal delete manual preview json: %v\n%s", err, manJSON)
		}
		mc := manPrevEnv.Data.Changes
		if !manPrevEnv.Data.Preview ||
			mc["adjust_estimate"] != "manual" ||
			mc["increase_by"] != "1h" ||
			mc["remaining_before"] != "4h" ||
			mc["remaining_before_seconds"] != float64(14400) ||
			mc["remaining_after"] != "5h" ||
			mc["remaining_after_seconds"] != float64(18000) {
			t.Fatalf("unexpected delete manual preview changes: %+v", mc)
		}

		_, muts := ws.snapshot()
		if len(muts) != 0 {
			t.Fatalf("delete preview sent mutations: %+v", muts)
		}
	})

	// 6. --yes (exit 0) across auto, leave, new+newEstimate, manual+increaseBy + JSON + journal (no comment text).
	t.Run("yes_adjust_modes_and_journal", func(t *testing.T) {
		const secretComment = "SECRET_DELETE_COMMENT_7713"
		const secretToken = "SECRET_PAT_DELETE_9918"

		ws := newWorklogWriteTestServer(t)
		ws.worklogGetBody = `{
			"id": "10421",
			"issueId": "10001",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-24T10:00:00.000+0300",
			"timeSpent": "1h",
			"timeSpentSeconds": 3600,
			"comment": "` + secretComment + `",
			"visibility": {"type": "role", "value": "Developers"}
		}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, secretToken)

		modes := []struct {
			name           string
			extraArgs      []string
			wantQuery      map[string]string
			wantMode       string
			wantNewEst     string
			wantIncreaseBy string
		}{
			{"auto", nil, map[string]string{"adjustEstimate": "auto"}, "auto", "", ""},
			{"leave", []string{"--adjust-estimate", "leave"}, map[string]string{"adjustEstimate": "leave"}, "leave", "", ""},
			{"new", []string{"--adjust-estimate", "new", "--new-estimate", "2h"}, map[string]string{"adjustEstimate": "new", "newEstimate": "2h"}, "new", "2h", ""},
			{"manual", []string{"--adjust-estimate", "manual", "--increase-by", "30m"}, map[string]string{"adjustEstimate": "manual", "increaseBy": "30m"}, "manual", "", "30m"},
		}

		for _, tc := range modes {
			t.Run(tc.name, func(t *testing.T) {
				ws.reset()
				stateDir := filepath.Join(tmp, "del-state-"+tc.name)
				env := map[string]string{"XDG_STATE_HOME": stateDir}

				args := append([]string{"jira", "worklog", "delete", "PROJ-123", "10421"}, tc.extraArgs...)
				args = append(args, "--yes", "--json")
				code, jsonOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow, args...)
				if code != 0 || errOut != "" {
					t.Fatalf("delete --yes --json: code=%d out=%q err=%q", code, jsonOut, errOut)
				}
				if strings.Contains(jsonOut, secretComment) || strings.Contains(jsonOut, secretToken) {
					t.Fatalf("delete --yes --json leaked comment or token:\n%s", jsonOut)
				}

				_, muts := ws.snapshot()
				if len(muts) != 1 || muts[0].Method != http.MethodDelete || muts[0].Path != "/rest/api/2/issue/PROJ-123/worklog/10421" {
					t.Fatalf("unexpected DELETE mutations: %+v", muts)
				}
				q, _ := url.ParseQuery(muts[0].Query)
				for k, v := range tc.wantQuery {
					if q.Get(k) != v {
						t.Fatalf("query[%q] = %q, want %q (full query %q)", k, q.Get(k), v, muts[0].Query)
					}
				}

				var envOut struct {
					Data struct {
						Result  map[string]any `json:"result"`
						Journal bool           `json:"journal"`
					} `json:"data"`
				}
				if err := json.Unmarshal([]byte(jsonOut), &envOut); err != nil {
					t.Fatalf("unmarshal delete json: %v\n%s", err, jsonOut)
				}
				r := envOut.Data.Result
				if !envOut.Data.Journal ||
					r["deleted"] != true ||
					r["issue"] != "PROJ-123" ||
					r["worklog_id"] != "10421" ||
					r["adjust_estimate"] != tc.wantMode {
					t.Fatalf("unexpected delete result: %+v", r)
				}

				journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
				rawJournal, err := os.ReadFile(journalPath)
				if err != nil {
					t.Fatalf("read journal: %v", err)
				}
				if strings.Contains(string(rawJournal), secretComment) || strings.Contains(string(rawJournal), secretToken) || strings.Contains(string(rawJournal), `"comment"`) {
					t.Fatalf("delete journal leaked comment or token:\n%s", string(rawJournal))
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
				if jEntry.Command != "jira worklog delete" || jEntry.Target != "PROJ-123/10421" || jEntry.Result != "ok" || jEntry.ExitCode != 0 {
					t.Fatalf("unexpected journal entry: %+v", jEntry)
				}
				if jEntry.Details["worklog_id"] != "10421" ||
					jEntry.Details["time_spent"] != "1h" ||
					jEntry.Details["time_spent_seconds"] != float64(3600) ||
					jEntry.Details["adjust_estimate"] != tc.wantMode {
					t.Fatalf("unexpected journal details: %+v", jEntry.Details)
				}
				if tc.wantNewEst != "" && jEntry.Details["new_estimate"] != tc.wantNewEst {
					t.Fatalf("journal new_estimate = %v, want %q", jEntry.Details["new_estimate"], tc.wantNewEst)
				}
				if tc.wantIncreaseBy != "" && jEntry.Details["increase_by"] != tc.wantIncreaseBy {
					t.Fatalf("journal increase_by = %v, want %q", jEntry.Details["increase_by"], tc.wantIncreaseBy)
				}
			})
		}

		// Text output check for --yes.
		code, textOut, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421", "--yes",
		)
		if code != 0 || errOut != "" {
			t.Fatalf("delete --yes text: code=%d err=%q\n%s", code, errOut, textOut)
		}
		if strings.Contains(textOut, secretComment) {
			t.Fatalf("delete --yes text leaked comment:\n%s", textOut)
		}
		wantText := "[personal · " + config.DisplayHost(ws.srv.URL) + "]\nDeleted worklog 10421 from PROJ-123\n"
		if textOut != wantText {
			t.Fatalf("delete --yes text = %q, want %q", textOut, wantText)
		}
	})

	// 7. Unestimated issue preview (— -> 1h) + timeTrackingEnabled: false.
	t.Run("unestimated_preview_and_config_disabled", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.issueBody = `{"key":"PROJ-123","fields":{"summary":"Unestimated","timetracking":{"timeSpent":"1h","timeSpentSeconds":3600}}}`
		ws.worklogGetBody = `{
			"id": "10421",
			"author": {"name": "ipetrov", "key": "JIRAUSER100", "displayName": "Ivan Petrov", "active": true},
			"started": "2026-12-24T10:00:00.000+0300",
			"timeSpent": "1h",
			"timeSpentSeconds": 3600
		}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421",
		)
		if code != output.ExitPreview || errOut != "" ||
			!strings.Contains(out, "Remaining estimate: — -> 1h (adjust: auto)") ||
			strings.Contains(out, "Visibility:") ||
			strings.Contains(out, "Comment") {
			t.Fatalf("unestimated delete preview: code=%d err=%q\n%s", code, errOut, out)
		}

		ws.configBody = `{"timeTrackingEnabled":false}`
		code, out, errOut = runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421", "--json",
		)
		if code != output.ExitError || out != "" || !strings.Contains(errOut, `"time_tracking_disabled"`) {
			t.Fatalf("delete time_tracking_disabled: code=%d out=%q err=%q", code, out, errOut)
		}
	})

	t.Run("delete_404_normalized", func(t *testing.T) {
		ws := newWorklogWriteTestServer(t)
		ws.deleteStatus = http.StatusNotFound
		ws.deleteBody = `{"errorMessages":[],"errors":{}}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")

		code, out, errOut := runCLIWithNow(t, cfgPath, tmp, "", nil, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421", "--yes", "--json",
		)
		if code != output.ExitNotFound || out != "" {
			t.Fatalf("DELETE 404: code=%d (want %d) out=%q err=%q", code, output.ExitNotFound, out, errOut)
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
			t.Fatalf("invalid error json: %v\n%s", err, errOut)
		}
		if errEnv.Error.Code != "not_found" ||
			errEnv.Error.ExitCode != output.ExitNotFound ||
			errEnv.Error.Message != "worklog 10421 not found on PROJ-123" ||
			errEnv.Error.Hint != "list worklogs with 'atlctl jira worklog list PROJ-123'" {
			t.Fatalf("unexpected DELETE 404 error: %+v", errEnv.Error)
		}
		_, muts := ws.snapshot()
		if len(muts) != 1 || muts[0].Method != http.MethodDelete {
			t.Fatalf("expected 1 DELETE mutation, got %+v", muts)
		}
	})
}

func TestJiraWorklogWriteErrorJournalDetails(t *testing.T) {
	tmp := t.TempDir()

	readSingleJournal := func(t *testing.T, stateDir, secretMarker string) struct {
		Command  string         `json:"command"`
		Target   string         `json:"target"`
		Result   string         `json:"result"`
		ExitCode int            `json:"exit_code"`
		Details  map[string]any `json:"details"`
	} {
		t.Helper()
		rawJournal, err := os.ReadFile(filepath.Join(stateDir, "atlctl", "journal.jsonl"))
		if err != nil {
			t.Fatalf("read journal: %v", err)
		}
		rawStr := string(rawJournal)
		if strings.Contains(rawStr, secretMarker) || strings.Contains(rawStr, `"comment":`) {
			t.Fatalf("journal leaked secret comment or comment key:\n%s", rawStr)
		}
		var entry struct {
			Command  string         `json:"command"`
			Target   string         `json:"target"`
			Result   string         `json:"result"`
			ExitCode int            `json:"exit_code"`
			Details  map[string]any `json:"details"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(rawStr)), &entry); err != nil {
			t.Fatalf("unmarshal journal: %v\n%s", err, rawStr)
		}
		if _, hasCommentKey := entry.Details["comment"]; hasCommentKey {
			t.Fatalf("journal details must not contain comment key: %+v", entry.Details)
		}
		return entry
	}

	t.Run("add_default_started_and_manual_reduce_by", func(t *testing.T) {
		const secretMarker = "SECRET_ADD_ERROR_COMMENT_1101"
		ws := newWorklogWriteTestServer(t)
		ws.postStatus = http.StatusInternalServerError
		ws.postBody = `{"errorMessages":["boom"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
		stateDir := filepath.Join(tmp, "err-add-state")
		env := map[string]string{"XDG_STATE_HOME": stateDir}

		code, _, _ := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123",
			"--time", "30m",
			"--comment", secretMarker,
			"--visibility", "role:Developers",
			"--adjust-estimate", "manual",
			"--reduce-by", "15m",
			"--yes",
		)
		if code != output.ExitNetwork {
			t.Fatalf("add 500: exit=%d, want %d", code, output.ExitNetwork)
		}
		j := readSingleJournal(t, stateDir, secretMarker)
		if j.Command != "jira worklog add" || j.Target != "PROJ-123" || j.Result != "error" || j.ExitCode != output.ExitNetwork {
			t.Fatalf("unexpected journal entry: %+v", j)
		}
		if j.Details["time_spent"] != "30m" ||
			j.Details["time_spent_seconds"] != float64(1800) ||
			j.Details["started"] != "2026-12-25T11:45:37+03:00" ||
			j.Details["adjust_estimate"] != "manual" ||
			j.Details["reduce_by"] != "15m" ||
			j.Details["visibility"] != "role:Developers" {
			t.Fatalf("unexpected add error journal details: %+v", j.Details)
		}
		if _, hasID := j.Details["worklog_id"]; hasID {
			t.Fatalf("failed add must not record worklog_id: %+v", j.Details)
		}
	})

	t.Run("add_unknown_seconds_and_new_estimate", func(t *testing.T) {
		const secretMarker = "SECRET_ADD_ERROR_COMMENT_1102"
		ws := newWorklogWriteTestServer(t)
		ws.configStatus = http.StatusForbidden
		ws.configBody = `{"errorMessages":["forbidden"]}`
		ws.postStatus = http.StatusInternalServerError
		ws.postBody = `{"errorMessages":["boom"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
		stateDir := filepath.Join(tmp, "err-add-unknown-state")
		env := map[string]string{"XDG_STATE_HOME": stateDir}

		code, _, _ := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow,
			"jira", "worklog", "add", "PROJ-123",
			"--time", "1d",
			"--comment", secretMarker,
			"--adjust-estimate", "new",
			"--new-estimate", "2h",
			"--yes",
		)
		if code != output.ExitNetwork {
			t.Fatalf("add 500 (unknown seconds): exit=%d, want %d", code, output.ExitNetwork)
		}
		j := readSingleJournal(t, stateDir, secretMarker)
		if j.Result != "error" || j.ExitCode != output.ExitNetwork {
			t.Fatalf("unexpected journal entry: %+v", j)
		}
		if j.Details["time_spent"] != "1d" ||
			j.Details["started"] != "2026-12-25T11:45:37+03:00" ||
			j.Details["adjust_estimate"] != "new" ||
			j.Details["new_estimate"] != "2h" {
			t.Fatalf("unexpected add error journal details: %+v", j.Details)
		}
		if _, hasSec := j.Details["time_spent_seconds"]; hasSec {
			t.Fatalf("unknown seconds must omit time_spent_seconds: %+v", j.Details)
		}
	})

	t.Run("edit_500_records_details", func(t *testing.T) {
		const secretMarker = "SECRET_EDIT_ERROR_COMMENT_2201"
		ws := newWorklogWriteTestServer(t)
		ws.putStatus = http.StatusInternalServerError
		ws.putBody = `{"errorMessages":["boom"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
		stateDir := filepath.Join(tmp, "err-edit-state")
		env := map[string]string{"XDG_STATE_HOME": stateDir}

		code, _, _ := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow,
			"jira", "worklog", "edit", "PROJ-123", "10421",
			"--time", "2h",
			"--comment", secretMarker,
			"--adjust-estimate", "new",
			"--new-estimate", "1h",
			"--yes",
		)
		if code != output.ExitNetwork {
			t.Fatalf("edit 500: exit=%d, want %d", code, output.ExitNetwork)
		}
		j := readSingleJournal(t, stateDir, secretMarker)
		if j.Command != "jira worklog edit" || j.Target != "PROJ-123/10421" || j.Result != "error" || j.ExitCode != output.ExitNetwork {
			t.Fatalf("unexpected journal entry: %+v", j)
		}
		if j.Details["worklog_id"] != "10421" ||
			j.Details["adjust_estimate"] != "new" ||
			j.Details["new_estimate"] != "1h" ||
			j.Details["time_spent"] != "2h" ||
			j.Details["time_spent_seconds"] != float64(7200) ||
			j.Details["visibility"] != "role:Developers" {
			t.Fatalf("unexpected edit error journal details: %+v", j.Details)
		}
		ufRaw, ok := j.Details["updated_fields"].([]any)
		if !ok || len(ufRaw) != 2 || ufRaw[0] != "time_spent" || ufRaw[1] != "comment" {
			t.Fatalf("unexpected updated_fields: %#v", j.Details["updated_fields"])
		}
	})

	t.Run("delete_500_records_details", func(t *testing.T) {
		const secretMarker = "SECRET_DELETE_ERROR_COMMENT_3301"
		ws := newWorklogWriteTestServer(t)
		ws.worklogGetBody = strings.Replace(ws.worklogGetBody, "Initial work", secretMarker, 1)
		ws.deleteStatus = http.StatusInternalServerError
		ws.deleteBody = `{"errorMessages":["boom"]}`
		cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
		stateDir := filepath.Join(tmp, "err-delete-state")
		env := map[string]string{"XDG_STATE_HOME": stateDir}

		code, _, _ := runCLIWithNow(t, cfgPath, tmp, "", env, fixedWorklogAddNow,
			"jira", "worklog", "delete", "PROJ-123", "10421",
			"--adjust-estimate", "manual",
			"--increase-by", "30m",
			"--yes",
		)
		if code != output.ExitNetwork {
			t.Fatalf("delete 500: exit=%d, want %d", code, output.ExitNetwork)
		}
		j := readSingleJournal(t, stateDir, secretMarker)
		if j.Command != "jira worklog delete" || j.Target != "PROJ-123/10421" || j.Result != "error" || j.ExitCode != output.ExitNetwork {
			t.Fatalf("unexpected journal entry: %+v", j)
		}
		if j.Details["worklog_id"] != "10421" ||
			j.Details["time_spent"] != "1h" ||
			j.Details["time_spent_seconds"] != float64(3600) ||
			j.Details["adjust_estimate"] != "manual" ||
			j.Details["increase_by"] != "30m" {
			t.Fatalf("unexpected delete error journal details: %+v", j.Details)
		}
	})
}
