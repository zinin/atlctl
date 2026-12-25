package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
)

type writeTestServer struct {
	srv             *httptest.Server
	mu              sync.Mutex
	failMutate      bool
	failWriteStatus int
	allReqs         []recordedReq
	mutations       []recordedReq
	myselfUser      string
	myselfKey       string
	subCreatorUser  string
	subCreatorKey   string
	subCreatorNil   bool
	canDelete       bool
	hasSubtasks     bool
	attDeleted      bool
	keepAttAfterDel bool
	partialUp       bool
	ambigTrans      bool
	editMetaJSON    string
	createMetaJSON  string
	transitionsJSON string
	uploadRespJSON  string
	worklogComment  string
}

type recordedReq struct {
	Method string
	Path   string
	Query  string
	Body   string
}

func newWriteTestServer(t *testing.T) *writeTestServer {
	t.Helper()
	ws := &writeTestServer{
		myselfUser:     "ipetrov",
		myselfKey:      "JIRAUSER100",
		subCreatorUser: "ipetrov",
		subCreatorKey:  "JIRAUSER100",
		canDelete:      true,
		worklogComment: "Initial investigation",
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
		ws.allReqs = append(ws.allReqs, rec)
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			ws.mutations = append(ws.mutations, rec)
			if ws.failMutate {
				ws.mu.Unlock()
				t.Errorf("UNEXPECTED MUTATION WITHOUT --yes: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if ws.failWriteStatus != 0 {
				status := ws.failWriteStatus
				ws.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"errorMessages":["Server rejected write"],"errors":{}}`))
				return
			}
		}
		myselfUser := ws.myselfUser
		myselfKey := ws.myselfKey
		subCreatorUser := ws.subCreatorUser
		subCreatorKey := ws.subCreatorKey
		subCreatorNil := ws.subCreatorNil
		canDelete := ws.canDelete
		hasSubtasks := ws.hasSubtasks
		attDeleted := ws.attDeleted
		keepAttAfterDel := ws.keepAttAfterDel
		partialUp := ws.partialUp
		ambigTrans := ws.ambigTrans
		editMetaJSON := ws.editMetaJSON
		createMetaJSON := ws.createMetaJSON
		transitionsJSON := ws.transitionsJSON
		uploadRespJSON := ws.uploadRespJSON
		worklogComment := ws.worklogComment
		ws.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/configuration":
			_, _ = w.Write([]byte(`{"timeTrackingEnabled":true,"timeTrackingConfiguration":{"workingHoursPerDay":8,"workingDaysPerWeek":5}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/myself":
			_, _ = w.Write([]byte(`{"name":"` + myselfUser + `","key":"` + myselfKey + `","displayName":"Current User","active":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/mypermissions":
			permStr := "false"
			if canDelete {
				permStr = "true"
			}
			// Jira DC REST v2 uses singular DELETE_ISSUE (while newer schemas/Cloud use DELETE_ISSUES).
			_, _ = w.Write([]byte(`{"permissions":{"DELETE_ISSUE":{"key":"DELETE_ISSUE","havePermission":` + permStr + `}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123":
			subtasksJSON := `[]`
			if hasSubtasks {
				subtasksJSON = `[{"key":"PROJ-124","fields":{"summary":"Sub","status":{"name":"Open"}}}]`
			}
			attsJSON := `[{"id":"10500","filename":"screen.png","size":123,"mimeType":"image/png","created":"2026-11-30T10:00:00.000+0300","author":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov"},"content":"http://` + r.Host + `/secure/attachment/10500/screen.png"}]`
			if attDeleted {
				attsJSON = `[]`
			}
			_, _ = w.Write([]byte(`{
				"id":"10001","key":"PROJ-123",
				"names":{"summary":"Summary","description":"Description","labels":"Labels","customfield_10200":"Environment Type"},
				"fields":{
					"summary":"Upload fails",
					"issuetype":{"name":"Bug"},
					"status":{"name":"Open","statusCategory":{"name":"To Do"}},
					"priority":{"name":"Major"},
					"creator":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov"},
					"reporter":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov"},
					"created":"2026-11-28T10:00:00.000+0300",
					"updated":"2026-11-30T10:00:00.000+0300",
					"labels":["upload"],
					"subtasks":` + subtasksJSON + `,
					"attachment":` + attsJSON + `,
					"description":"See !screen.png|thumbnail! for error",
					"customfield_10200":{"value":"Staging"},
					"timetracking":{"originalEstimate":"8h","remainingEstimate":"4h","timeSpent":"4h","originalEstimateSeconds":28800,"remainingEstimateSeconds":14400,"timeSpentSeconds":14400}
				}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog":
			wlCommentJSON, _ := json.Marshal(worklogComment)
			_, _ = w.Write([]byte(`{"startAt":0,"maxResults":100,"total":1,"worklogs":[{"id":"10421","issueId":"10001","author":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov","active":true},"started":"2026-11-29T10:00:00.000+0300","created":"2026-11-29T11:00:00.000+0300","updated":"2026-11-29T11:00:00.000+0300","timeSpent":"1h","timeSpentSeconds":3600,"comment":` + string(wlCommentJSON) + `,"visibility":{"type":"role","value":"Developers"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog/10421":
			wlCommentJSON, _ := json.Marshal(worklogComment)
			_, _ = w.Write([]byte(`{"id":"10421","issueId":"10001","author":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov","active":true},"started":"2026-11-29T10:00:00.000+0300","created":"2026-11-29T11:00:00.000+0300","updated":"2026-11-29T11:00:00.000+0300","timeSpent":"1h","timeSpentSeconds":3600,"comment":` + string(wlCommentJSON) + `,"visibility":{"type":"role","value":"Developers"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"10422","issueId":"10001","author":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov","active":true},"started":"2026-11-30T10:00:00.000+0300","timeSpent":"30m","timeSpentSeconds":1800}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog/10421":
			_, _ = w.Write([]byte(`{"id":"10421","issueId":"10001","author":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov","active":true},"started":"2026-11-29T10:00:00.000+0300","timeSpent":"1h 30m","timeSpentSeconds":5400}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/issue/PROJ-123/worklog/10421":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/remotelink":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-124":
			creatorJSON := `{"name":"` + subCreatorUser + `","key":"` + subCreatorKey + `","displayName":"Ivan Petrov"}`
			if subCreatorUser != "ipetrov" {
				creatorJSON = `{"name":"` + subCreatorUser + `","key":"` + subCreatorKey + `","displayName":"Other User"}`
			}
			if subCreatorNil {
				creatorJSON = `null`
			}
			_, _ = w.Write([]byte(`{
				"id":"10002","key":"PROJ-124",
				"names":{"summary":"Summary"},
				"fields":{
					"summary":"Follow-up task",
					"issuetype":{"name":"Task"},
					"status":{"name":"Open","statusCategory":{"name":"To Do"}},
					"priority":{"name":"Minor"},
					"creator":` + creatorJSON + `,
					"reporter":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov"},
					"created":"2026-11-28T11:00:00.000+0300",
					"updated":"2026-11-30T11:00:00.000+0300",
					"labels":[],
					"subtasks":[],
					"attachment":[]
				}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-124/remotelink":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/comment":
			_, _ = w.Write([]byte(`{"startAt":0,"maxResults":100,"total":1,"comments":[{"id":"20001","author":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov"},"created":"2026-11-29T09:00:00.000+0300","updated":"2026-11-29T09:00:00.000+0300","body":"Attached [^screen.png] here"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/comment/20001":
			_, _ = w.Write(mustReadTestdata(t, "jira", "comment_rendered.json"))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/transitions":
			if transitionsJSON != "" {
				_, _ = w.Write([]byte(transitionsJSON))
				return
			}
			if ambigTrans {
				_, _ = w.Write([]byte(`{"transitions":[
					{"id":"11","name":"Close as Fixed","to":{"name":"Closed"},"fields":{}},
					{"id":"12","name":"Close as Duplicate","to":{"name":"Closed"},"fields":{}}
				]}`))
				return
			}
			_, _ = w.Write(mustReadTestdata(t, "jira", "transitions.json"))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/createmeta/PROJ/issuetypes":
			_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_types.json"))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/createmeta/PROJ/issuetypes/10001":
			if createMetaJSON != "" {
				_, _ = w.Write([]byte(createMetaJSON))
				return
			}
			if r.URL.Query().Get("startAt") == "2" {
				_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_fields_page2.json"))
			} else {
				_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_fields.json"))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/editmeta":
			if editMetaJSON != "" {
				_, _ = w.Write([]byte(editMetaJSON))
				return
			}
			_, _ = w.Write(mustReadTestdata(t, "jira", "editmeta.json"))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issueLinkType":
			_, _ = w.Write(mustReadTestdata(t, "jira", "link_types.json"))
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue/PROJ-123/comment":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"30001","body":"saved","author":{"name":"ipetrov","displayName":"Ivan Petrov"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/2/issue/PROJ-123/comment/20001":
			_, _ = w.Write([]byte(`{"id":"20001","body":"edited","author":{"name":"ipetrov","displayName":"Ivan Petrov"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/issue/PROJ-123/comment/20001":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"50001","key":"PROJ-999"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/2/issue/PROJ-123":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/issue/PROJ-123":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue/PROJ-123/transitions":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issueLink":
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue/PROJ-123/attachments":
			if uploadRespJSON != "" {
				_, _ = w.Write([]byte(uploadRespJSON))
				return
			}
			if partialUp {
				_, _ = w.Write([]byte(`[{"id":"10600","filename":"a.txt","size":1,"mimeType":"text/plain"}]`))
				return
			}
			_, _ = w.Write([]byte(`[
				{"id":"10600","filename":"a.txt","size":1,"mimeType":"text/plain"},
				{"id":"10601","filename":"b.txt","size":1,"mimeType":"text/plain"}
			]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/attachment/10500":
			if !keepAttAfterDel {
				ws.mu.Lock()
				ws.attDeleted = true
				ws.mu.Unlock()
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return ws
}

func writeTestConfig(t *testing.T, jiraURL string, readOnly bool, token string) string {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "personal"
	cfg.Profiles["personal"] = config.Profile{Jira: jiraURL}
	cfg.ProfileOrder = []string{"personal"}
	cfg.Instances[jiraURL] = config.Instance{Token: config.NewSecret(token), ReadOnly: readOnly}
	cfg.InstanceOrder = []string{jiraURL}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestNoMutationSentWithoutYesAcrossAllJiraWrites(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.failMutate = true

	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	uploadFile := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(uploadFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	commands := [][]string{
		{"jira", "comment", "add", "PROJ-123", "--body", "**bold** preview"},
		{"jira", "comment", "edit", "PROJ-123", "20001", "--body", "updated body"},
		{"jira", "comment", "delete", "PROJ-123", "20001"},
		{"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "New bug", "--field", "Environment Type=Staging"},
		{"jira", "issue", "update", "PROJ-123", "--summary", "Renamed", "--add-label", "v2"},
		{"jira", "issue", "delete", "PROJ-123"},
		{"jira", "issue", "transition", "PROJ-123", "Resolve Issue", "--resolution", "Fixed"},
		{"jira", "link", "create", "PROJ-123", "blocks", "PROJ-124"},
		{"jira", "attachment", "upload", "PROJ-123", uploadFile},
		{"jira", "attachment", "delete", "PROJ-123", "10500"},
		{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--comment", "preview"},
		{"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "1h 30m", "--comment", "updated"},
		{"jira", "worklog", "delete", "PROJ-123", "10421"},
	}
	for _, args := range commands {
		code, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if code != output.ExitPreview {
			t.Errorf("%v: exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", args, code, output.ExitPreview, out, errOut)
		}
		if !strings.Contains(out, "PREVIEW — nothing has been changed") {
			t.Errorf("%v: missing PREVIEW banner:\n%s", args, out)
		}
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("expected 0 mutations without --yes, got %+v", ws.mutations)
	}
}

func TestJiraWriteReadOnlyAndOwnershipEnforcement(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.failMutate = true
	tmp := t.TempDir()

	// 1. read_only rejects before preview with code 5.
	roCfg := writeTestConfig(t, ws.srv.URL, true, "tok")
	code, out, _ := runCLI(t, roCfg, tmp, "", nil, "jira", "comment", "add", "PROJ-123", "--body", "hi")
	if code != output.ExitPermission || out != "" {
		t.Fatalf("read_only exit=%d out=%q, want code 5 and empty stdout", code, out)
	}

	// 2. Non-owner cannot delete comment, attachment, or issue, or edit/delete worklog -> code 5.
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	ws.myselfUser = "otheruser"
	ws.myselfKey = "JIRAUSER999"
	for _, args := range [][]string{
		{"jira", "comment", "delete", "PROJ-123", "20001"},
		{"jira", "attachment", "delete", "PROJ-123", "10500"},
		{"jira", "issue", "delete", "PROJ-123"},
		{"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "2h"},
		{"jira", "worklog", "delete", "PROJ-123", "10421"},
	} {
		code, _, _ = runCLI(t, cfgPath, tmp, "", nil, args...)
		if code != output.ExitPermission {
			t.Errorf("non-owner %v exit=%d, want %d", args, code, output.ExitPermission)
		}
	}

	// 3. Owner, but missing DELETE_ISSUES -> code 5.
	ws.myselfUser = "ipetrov"
	ws.myselfKey = "JIRAUSER100"
	ws.canDelete = false
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "delete", "PROJ-123")
	if code != output.ExitPermission {
		t.Fatalf("missing DELETE_ISSUES exit=%d, want %d", code, output.ExitPermission)
	}

	// 4. Owner + DELETE_ISSUES, but issue has subtasks and --with-subtasks not passed -> code 5.
	ws.canDelete = true
	ws.hasSubtasks = true
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "delete", "PROJ-123")
	if code != output.ExitPermission {
		t.Fatalf("issue with subtasks without --with-subtasks exit=%d, want %d", code, output.ExitPermission)
	}
	// Passing --with-subtasks reaches preview (code 10).
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "delete", "PROJ-123", "--with-subtasks")
	if code != output.ExitPreview {
		t.Fatalf("issue with --with-subtasks preview exit=%d, want %d", code, output.ExitPreview)
	}

	// 5. Attachment not belonging to target issue -> code 5.
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "attachment", "delete", "PROJ-123", "99999")
	if code != output.ExitPermission {
		t.Fatalf("foreign attachment exit=%d, want %d", code, output.ExitPermission)
	}

	// 6. Attachment delete preview lists mentions (!screen.png and [^screen.png]).
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "attachment", "delete", "PROJ-123", "10500")
	if code != output.ExitPreview {
		t.Fatalf("attachment delete preview exit=%d, want %d", code, output.ExitPreview)
	}
	if !strings.Contains(out, "description") || !strings.Contains(out, "comment 20001") {
		t.Fatalf("attachment delete preview missing mention locations:\n%s", out)
	}

	// 7. Actual attachment delete with --yes deletes and re-lists to confirm removal.
	ws.failMutate = false
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "jira", "attachment", "delete", "PROJ-123", "10500", "--yes")
	if code != 0 {
		t.Fatalf("attachment delete --yes exit=%d: %s", code, errOut)
	}
}

func TestJiraIssueCreateUpdateTransitionValidation(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Missing required createmeta field (Environment Type) rejected before write.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "Missing env")
	if code != output.ExitUsage || !strings.Contains(errOut, "Environment Type") {
		t.Fatalf("missing required createmeta field: code=%d err=%s", code, errOut)
	}

	// 2. Non-editable field in editmeta rejected before write.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "jira", "issue", "update", "PROJ-123", "--field", "Priority=Blocker")
	if code != output.ExitUsage || !strings.Contains(strings.ToLower(errOut), "not editable") {
		t.Fatalf("non-editable field: code=%d err=%s", code, errOut)
	}

	// 3. --add-label and --remove-label build update payload on --yes.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "jira", "issue", "update", "PROJ-123", "--add-label", "newlbl", "--remove-label", "upload", "--yes")
	if code != 0 {
		t.Fatalf("issue update labels exit=%d: %s", code, errOut)
	}
	if len(ws.mutations) == 0 || !strings.Contains(ws.mutations[len(ws.mutations)-1].Body, `"add":"newlbl"`) || !strings.Contains(ws.mutations[len(ws.mutations)-1].Body, `"remove":"upload"`) {
		t.Fatalf("expected label update ops in payload, got %+v", ws.mutations)
	}

	// 4. Missing required transition field (resolution) rejected before write.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "jira", "issue", "transition", "PROJ-123", "Resolve Issue")
	if code != output.ExitUsage || !strings.Contains(strings.ToLower(errOut), "resolution") {
		t.Fatalf("missing required transition field: code=%d err=%s", code, errOut)
	}

	// 5. Ambiguous transition target status -> code 2 listing matches.
	ws.ambigTrans = true
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "jira", "issue", "transition", "PROJ-123", "Closed")
	if code != output.ExitUsage || !strings.Contains(errOut, "Close as Fixed") || !strings.Contains(errOut, "Close as Duplicate") {
		t.Fatalf("ambiguous transition: code=%d err=%s", code, errOut)
	}

	// 6. --body-file - reads stdin and normalizes CRLF -> LF.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "line1\r\nline2\r\n", env, "jira", "comment", "add", "PROJ-123", "--body-file", "-", "--yes")
	if code != 0 {
		t.Fatalf("comment add stdin exit=%d: %s", code, errOut)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["body"] != "line1\nline2\n" {
		t.Fatalf("CRLF not normalized: got %q", payload["body"])
	}
}

func TestJiraAttachmentUploadPartialAndFilenameWarning(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Reject directory.
	code, _, _ := runCLI(t, cfgPath, tmp, "", env, "jira", "attachment", "upload", "PROJ-123", tmp)
	if code != output.ExitUsage {
		t.Fatalf("directory upload exit=%d, want %d", code, output.ExitUsage)
	}

	// 2. Filename with space triggers warning in preview.
	spaceFile := filepath.Join(tmp, "my screen.png")
	_ = os.WriteFile(spaceFile, []byte("x"), 0o600)
	code, out, _ := runCLI(t, cfgPath, tmp, "", env, "jira", "attachment", "upload", "PROJ-123", spaceFile)
	if code != output.ExitPreview {
		t.Fatalf("space file preview exit=%d, want %d", code, output.ExitPreview)
	}
	if !strings.Contains(out, "Warnings:") || !strings.Contains(out, "my screen.png") {
		t.Fatalf("expected filename warning in preview:\n%s", out)
	}

	// 3. Server omitting one file returns ExitPartial (8) and still prints table.
	fileA := filepath.Join(tmp, "a.txt")
	fileB := filepath.Join(tmp, "b.txt")
	_ = os.WriteFile(fileA, []byte("a"), 0o600)
	_ = os.WriteFile(fileB, []byte("b"), 0o600)
	ws.partialUp = true
	code, out, _ = runCLI(t, cfgPath, tmp, "", env, "jira", "attachment", "upload", "PROJ-123", fileA, fileB, "--yes")
	if code != output.ExitPartial {
		t.Fatalf("partial upload exit=%d, want %d\nout:\n%s", code, output.ExitPartial, out)
	}
	if !strings.Contains(out, "a.txt") || !strings.Contains(out, "b.txt") || !strings.Contains(out, "missing") {
		t.Fatalf("expected partial upload status table:\n%s", out)
	}
}

func TestJiraLinkCreateDirectionAndCrossInstanceReject(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer otherSrv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "p1"
	cfg.Profiles["p1"] = config.Profile{Jira: ws.srv.URL}
	cfg.Profiles["p2"] = config.Profile{Jira: otherSrv.URL}
	cfg.ProfileOrder = []string{"p1", "p2"}
	cfg.Instances[ws.srv.URL] = config.Instance{Token: config.NewSecret("tok1")}
	cfg.Instances[otherSrv.URL] = config.Instance{Token: config.NewSecret("tok2")}
	cfg.InstanceOrder = []string{ws.srv.URL, otherSrv.URL}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}

	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Outward phrase ("blocks"): inward=PROJ-123, outward=PROJ-124.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "jira", "link", "create", "PROJ-123", "blocks", "PROJ-124", "--yes")
	if code != 0 {
		t.Fatalf("link outward exit=%d: %s", code, errOut)
	}
	var p1 map[string]any
	_ = json.Unmarshal([]byte(ws.mutations[0].Body), &p1)
	if p1["inwardIssue"].(map[string]any)["key"] != "PROJ-123" || p1["outwardIssue"].(map[string]any)["key"] != "PROJ-124" {
		t.Fatalf("outward link payload = %#v", p1)
	}

	// 2. Inward phrase ("is blocked by"): swaps sides -> inward=PROJ-124, outward=PROJ-123.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "jira", "link", "create", "PROJ-123", "is blocked by", "PROJ-124", "--yes")
	if code != 0 {
		t.Fatalf("link inward exit=%d: %s", code, errOut)
	}
	var p2 map[string]any
	_ = json.Unmarshal([]byte(ws.mutations[0].Body), &p2)
	if p2["inwardIssue"].(map[string]any)["key"] != "PROJ-124" || p2["outwardIssue"].(map[string]any)["key"] != "PROJ-123" {
		t.Fatalf("inward link must swap sides, got payload = %#v", p2)
	}

	// 3. Cross-instance URLs rejected with ExitConfig (3).
	code, _, _ = runCLI(t, cfgPath, tmp, "", env,
		"jira", "link", "create",
		ws.srv.URL+"/browse/PROJ-123", "blocks", otherSrv.URL+"/browse/OTHER-1")
	if code != output.ExitConfig {
		t.Fatalf("cross-instance link exit=%d, want %d", code, output.ExitConfig)
	}
}

func TestJiraIssueCreateAndUpdateFieldOverridesAndWarnings(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.createMetaJSON = `{
		"startAt": 0, "maxResults": 50, "total": 5, "isLast": true,
		"values": [
			{"fieldId":"project","name":"Project","required":true,"schema":{"type":"project","system":"project"},"operations":["set"]},
			{"fieldId":"issuetype","name":"Issue Type","required":true,"schema":{"type":"issuetype","system":"issuetype"},"operations":["set"]},
			{"fieldId":"summary","name":"Summary","required":true,"schema":{"type":"string","system":"summary"},"operations":["set"]},
			{"fieldId":"description","name":"Description","required":false,"schema":{"type":"string","system":"description"},"operations":["set"]},
			{"fieldId":"customfield_10200","name":"Environment Type","required":true,"schema":{"type":"option"},"operations":["set"],"allowedValues":[{"id":"100","value":"Staging"}]}
		]
	}`
	ws.editMetaJSON = `{
		"fields": {
			"summary": {"required":false,"name":"Summary","schema":{"type":"string","system":"summary"},"operations":["set"]},
			"description": {"required":false,"name":"Description","schema":{"type":"string","system":"description"},"operations":["set"]}
		}
	}`
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// 1. issue create with --fields-json overriding summary and description shows overriding values and wiki warnings.
	overrideFile := filepath.Join(tmp, "override.json")
	if err := os.WriteFile(overrideFile, []byte(`{"summary":"Overridden Summary","description":"See **bold trap** here"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create", "--profile", "personal",
		"--project", "PROJ", "--type", "Bug", "--summary", "Original Summary",
		"--field", "Environment Type=Staging", "--fields-json", overrideFile)
	if code != output.ExitPreview {
		t.Fatalf("create override preview exit=%d err=%s out=%s", code, errOut, out)
	}
	if !strings.Contains(out, "Summary: Overridden Summary") || strings.Contains(out, "Original Summary") {
		t.Fatalf("expected overridden summary in preview:\n%s", out)
	}
	if !strings.Contains(out, "Description (Jira wiki markup") || !strings.Contains(out, "See **bold trap** here") || !strings.Contains(out, "Warnings:") {
		t.Fatalf("expected overridden description and wiki warning in preview:\n%s", out)
	}

	// 2. issue create with non-string description (null) prints ordinary field line.
	nullDescFile := filepath.Join(tmp, "null_desc.json")
	if err := os.WriteFile(nullDescFile, []byte(`{"description":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create", "--profile", "personal",
		"--project", "PROJ", "--type", "Bug", "--summary", "Null desc",
		"--field", "Environment Type=Staging", "--fields-json", nullDescFile)
	if code != output.ExitPreview {
		t.Fatalf("create null desc exit=%d err=%s out=%s", code, errOut, out)
	}
	if !strings.Contains(out, "Description (description): null") {
		t.Fatalf("expected ordinary field line for null description:\n%s", out)
	}

	// 3. --fields-json containing "project" exits 2 with no HTTP request at all.
	projFile := filepath.Join(tmp, "proj.json")
	if err := os.WriteFile(projFile, []byte(`{"project":{"key":"OTHER"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ws.allReqs = nil
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create", "--profile", "personal",
		"--project", "PROJ", "--type", "Bug", "--summary", "Bad",
		"--field", "Environment Type=Staging", "--fields-json", projFile, "--yes", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"conflicting_fields"`) {
		t.Fatalf("--fields-json project exit=%d err=%s", code, errOut)
	}
	if len(ws.allReqs) != 0 {
		t.Fatalf("--fields-json project must send 0 HTTP requests, got %+v", ws.allReqs)
	}

	// 4. --field naming the issue type field exits 2 with no mutation request.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create", "--profile", "personal",
		"--project", "PROJ", "--type", "Bug", "--summary", "Bad",
		"--field", "Issue Type=Task", "--field", "Environment Type=Staging", "--yes", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"conflicting_fields"`) {
		t.Fatalf("--field Issue Type exit=%d err=%s", code, errOut)
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("--field Issue Type must send 0 mutations, got %+v", ws.mutations)
	}

	// 5. issue update with description from --fields-json yields wiki warnings.
	updDescFile := filepath.Join(tmp, "upd_desc.json")
	if err := os.WriteFile(updDescFile, []byte(`{"description":"Check **markdown bold**"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--profile", "personal", "--fields-json", updDescFile)
	if code != output.ExitPreview {
		t.Fatalf("update desc json exit=%d err=%s out=%s", code, errOut, out)
	}
	if !strings.Contains(out, "Warnings:") {
		t.Fatalf("expected wiki warnings on update with --fields-json description:\n%s", out)
	}

	// 6. issue update with "description": null shows no "<nil>" in diff.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--profile", "personal", "--fields-json", nullDescFile)
	if code != output.ExitPreview {
		t.Fatalf("update null desc exit=%d err=%s out=%s", code, errOut, out)
	}
	if strings.Contains(out, "<nil>") {
		t.Fatalf("update null description preview must not contain <nil>:\n%s", out)
	}
}

func TestJiraCommentEditPreservesVisibilityAndDiffPreview(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// Text preview shows Visibility: role:Developers (kept) and removed/added diff lines.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", "updated body")
	if code != output.ExitPreview {
		t.Fatalf("comment edit preview exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, "Visibility: role:Developers (kept)") {
		t.Fatalf("comment edit text preview missing kept visibility:\n%s", out)
	}
	if !strings.Contains(out, "-*Bold* and {{mono}} text.") || !strings.Contains(out, "+updated body") {
		t.Fatalf("comment edit preview missing diff lines:\n%s", out)
	}

	// JSON preview changes includes visibility.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", "updated body", "--json")
	if code != output.ExitPreview {
		t.Fatalf("comment edit json preview exit=%d err=%s", code, errOut)
	}
	var env struct {
		Data struct {
			Changes map[string]any `json:"changes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if env.Data.Changes["visibility"] != "role:Developers" {
		t.Fatalf("json preview changes.visibility = %v, want role:Developers", env.Data.Changes["visibility"])
	}

	// --yes sends PUT payload with body AND visibility.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", "updated body", "--yes")
	if code != 0 {
		t.Fatalf("comment edit --yes exit=%d err=%s", code, errOut)
	}
	if len(ws.mutations) != 1 {
		t.Fatalf("expected 1 mutation, got %d", len(ws.mutations))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &payload); err != nil {
		t.Fatalf("unmarshal put body: %v", err)
	}
	wantPayload := map[string]any{
		"body":       "updated body",
		"visibility": map[string]any{"type": "role", "value": "Developers"},
	}
	if !reflect.DeepEqual(payload, wantPayload) {
		t.Fatalf("comment edit PUT body = %#v, want %#v", payload, wantPayload)
	}
}

func TestJiraIssueUpdateStandardFieldDisplay(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.editMetaJSON = `{
		"fields": {
			"reporter": {"required":false,"name":"Reporter","schema":{"type":"user","system":"reporter"},"operations":["set"]}
		}
	}`
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--field", "Reporter=otheruser")
	if code != output.ExitPreview {
		t.Fatalf("issue update reporter preview exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, "Ivan Petrov (ipetrov) -> otheruser") {
		t.Fatalf("expected current reporter in preview, not —:\n%s", out)
	}

	// Verify resolution, issuetype, parent via currentIssueFieldDisplay directly.
	res := "Fixed"
	issue := &jira.Issue{
		Reporter:   &jira.User{Username: "ipetrov", DisplayName: "Ivan Petrov"},
		Resolution: &res,
		Type:       "Bug",
		Parent:     &jira.IssueRef{Key: "PROJ-10"},
	}
	if got := currentIssueFieldDisplay(issue, jira.FieldMeta{ID: "resolution"}); got != "Fixed" {
		t.Fatalf("resolution display = %q, want Fixed", got)
	}
	if got := currentIssueFieldDisplay(issue, jira.FieldMeta{ID: "issuetype"}); got != "Bug" {
		t.Fatalf("issuetype display = %q, want Bug", got)
	}
	if got := currentIssueFieldDisplay(issue, jira.FieldMeta{ID: "parent"}); got != "PROJ-10" {
		t.Fatalf("parent display = %q, want PROJ-10", got)
	}
	if got := currentIssueFieldDisplay(&jira.Issue{}, jira.FieldMeta{ID: "resolution"}); got != "" {
		t.Fatalf("nil resolution display = %q, want empty", got)
	}
	if got := currentIssueFieldDisplay(&jira.Issue{}, jira.FieldMeta{ID: "parent"}); got != "" {
		t.Fatalf("nil parent display = %q, want empty", got)
	}
}

func TestJiraAttachmentDeleteStillPresent(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.keepAttAfterDel = true
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "attachment", "delete", "PROJ-123", "10500", "--yes", "--json")
	if code != output.ExitError || !strings.Contains(errOut, `"attachment_still_present"`) {
		t.Fatalf("expected exit 1 attachment_still_present, got code=%d err=%s", code, errOut)
	}
}

func TestJiraAllTenWriteCommandsReadOnlyNoRequests(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	roCfg := writeTestConfig(t, ws.srv.URL, true, "tok")
	tmp := t.TempDir()
	uploadFile := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(uploadFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	commands := [][]string{
		{"jira", "comment", "add", "PROJ-123", "--body", "hi", "--profile", "personal"},
		{"jira", "comment", "edit", "PROJ-123", "20001", "--body", "hi", "--profile", "personal"},
		{"jira", "comment", "delete", "PROJ-123", "20001", "--profile", "personal"},
		{"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "S", "--profile", "personal"},
		{"jira", "issue", "update", "PROJ-123", "--summary", "S", "--profile", "personal"},
		{"jira", "issue", "delete", "PROJ-123", "--profile", "personal"},
		{"jira", "issue", "transition", "PROJ-123", "Resolve Issue", "--profile", "personal"},
		{"jira", "link", "create", "PROJ-123", "blocks", "PROJ-124", "--profile", "personal"},
		{"jira", "attachment", "upload", "PROJ-123", uploadFile, "--profile", "personal"},
		{"jira", "attachment", "delete", "PROJ-123", "10500", "--profile", "personal"},
		{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--profile", "personal"},
		{"jira", "worklog", "edit", "PROJ-123", "10421", "--time", "2h", "--profile", "personal"},
		{"jira", "worklog", "delete", "PROJ-123", "10421", "--profile", "personal"},
	}
	for _, args := range commands {
		ws.allReqs = nil
		code, out, errOut := runCLI(t, roCfg, tmp, "", nil, args...)
		if code != output.ExitPermission || out != "" {
			t.Errorf("%v: exit=%d out=%q err=%q, want exit 5 and empty stdout", args, code, out, errOut)
		}
		if len(ws.allReqs) != 0 {
			t.Errorf("%v: read_only must send 0 HTTP requests, got %+v", args, ws.allReqs)
		}
	}
}

func TestJiraWritePayloadsExactJSON(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.createMetaJSON = `{
		"startAt": 0, "maxResults": 50, "total": 4, "isLast": true,
		"values": [
			{"fieldId":"summary","name":"Summary","required":true,"schema":{"type":"string","system":"summary"},"operations":["set"]},
			{"fieldId":"priority","name":"Priority","required":false,"schema":{"type":"priority","system":"priority"},"operations":["set"],"allowedValues":[{"id":"1","name":"Blocker"},{"id":"3","name":"Major"}]},
			{"fieldId":"components","name":"Components","required":false,"schema":{"type":"array","items":"component","system":"components"},"operations":["set"],"allowedValues":[{"id":"10","name":"Backend"},{"id":"11","name":"API"}]},
			{"fieldId":"customfield_10200","name":"Environment Type","required":true,"schema":{"type":"option"},"operations":["set"],"allowedValues":[{"id":"100","value":"Staging"},{"id":"101","value":"Production"}]}
		]
	}`
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// 1. issue create with --parent, --assignee, --labels, --components, --priority (lowercased -> canonical), --field, --fields-json.
	extraFile := filepath.Join(tmp, "extra.json")
	if err := os.WriteFile(extraFile, []byte(`{"customfield_10999":"raw-val"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ws.mutations = nil
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create",
		"--project", "PROJ", "--type", "Bug", "--summary", "Exact create",
		"--parent", "PROJ-10", "--assignee", "ipetrov",
		"--labels", "a,b", "--components", "backend,api", "--priority", "major",
		"--field", "Environment Type=staging", "--fields-json", extraFile, "--yes")
	if code != 0 {
		t.Fatalf("issue create exit=%d err=%s", code, errOut)
	}
	var createBody map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &createBody); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}
	wantCreate := map[string]any{
		"fields": map[string]any{
			"project":           map[string]any{"key": "PROJ"},
			"issuetype":         map[string]any{"id": "10001"},
			"summary":           "Exact create",
			"parent":            map[string]any{"key": "PROJ-10"},
			"assignee":          map[string]any{"name": "ipetrov"},
			"labels":            []any{"a", "b"},
			"components":        []any{map[string]any{"name": "Backend"}, map[string]any{"name": "API"}},
			"priority":          map[string]any{"name": "Major"},
			"customfield_10200": map[string]any{"value": "Staging"},
			"customfield_10999": "raw-val",
		},
	}
	if !reflect.DeepEqual(createBody, wantCreate) {
		t.Fatalf("issue create JSON =\n%#v\nwant:\n%#v", createBody, wantCreate)
	}

	// 2. issue update --field.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--field", "Environment Type=production", "--yes")
	if code != 0 {
		t.Fatalf("issue update exit=%d err=%s", code, errOut)
	}
	var updateBody map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &updateBody); err != nil {
		t.Fatalf("unmarshal update: %v", err)
	}
	wantUpdate := map[string]any{
		"fields": map[string]any{
			"customfield_10200": map[string]any{"value": "Production"},
		},
	}
	if !reflect.DeepEqual(updateBody, wantUpdate) {
		t.Fatalf("issue update JSON = %#v, want %#v", updateBody, wantUpdate)
	}

	// 3. issue transition with --resolution and --comment.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "transition", "PROJ-123", "Resolve Issue",
		"--resolution", "fixed", "--comment", "Deployed.", "--yes")
	if code != 0 {
		t.Fatalf("issue transition exit=%d err=%s", code, errOut)
	}
	var transBody map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &transBody); err != nil {
		t.Fatalf("unmarshal transition: %v", err)
	}
	wantTrans := map[string]any{
		"transition": map[string]any{"id": "31"},
		"fields": map[string]any{
			"resolution": map[string]any{"name": "Fixed"},
		},
		"update": map[string]any{
			"comment": []any{
				map[string]any{"add": map[string]any{"body": "Deployed."}},
			},
		},
	}
	if !reflect.DeepEqual(transBody, wantTrans) {
		t.Fatalf("issue transition JSON = %#v, want %#v", transBody, wantTrans)
	}

	// 4. issue delete --with-subtasks --yes sends deleteSubtasks=true.
	ws.hasSubtasks = true
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "delete", "PROJ-123", "--with-subtasks", "--yes")
	if code != 0 {
		t.Fatalf("issue delete exit=%d err=%s", code, errOut)
	}
	if len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodDelete || ws.mutations[0].Query != "deleteSubtasks=true" {
		t.Fatalf("issue delete mutation = %+v, want DELETE with deleteSubtasks=true", ws.mutations)
	}
}

func TestJiraWriteJSONPreviewContents(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.editMetaJSON = `{
		"fields": {
			"summary": {"required":false,"name":"Summary","schema":{"type":"string","system":"summary"},"operations":["set"]},
			"description": {"required":false,"name":"Description","schema":{"type":"string","system":"description"},"operations":["set"]},
			"labels": {"required":false,"name":"Labels","schema":{"type":"array","items":"string","system":"labels"},"operations":["add","set","remove"]},
			"duedate": {"required":false,"name":"Due Date","schema":{"type":"date","system":"duedate"},"operations":["set"]}
		}
	}`
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	parsePreview := func(t *testing.T, raw string) map[string]any {
		t.Helper()
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			t.Fatalf("unmarshal preview json: %v\n%s", err, raw)
		}
		return env.Data
	}

	// comment add --json preview includes body and body_lines.
	code, out, _ := runCLI(t, cfgPath, tmp, "", nil, "jira", "comment", "add", "PROJ-123", "--body", "hello preview", "--json")
	if code != output.ExitPreview {
		t.Fatalf("comment add json exit=%d", code)
	}
	ch := parsePreview(t, out)["changes"].(map[string]any)
	if ch["body"] != "hello preview" || ch["body_lines"] != float64(1) {
		t.Fatalf("comment add changes = %#v", ch)
	}

	// comment delete --json preview includes existing body.
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "comment", "delete", "PROJ-123", "20001", "--json")
	if code != output.ExitPreview {
		t.Fatalf("comment delete json exit=%d", code)
	}
	ch = parsePreview(t, out)["changes"].(map[string]any)
	if ch["body"] != "*Bold* and {{mono}} text." {
		t.Fatalf("comment delete changes = %#v", ch)
	}

	// issue transition --json preview includes comment when given.
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "transition", "PROJ-123", "Start Progress", "--comment", "starting", "--json")
	if code != output.ExitPreview {
		t.Fatalf("transition json exit=%d", code)
	}
	ch = parsePreview(t, out)["changes"].(map[string]any)
	if ch["comment"] != "starting" || ch["has_comment"] != true {
		t.Fatalf("transition changes = %#v", ch)
	}

	// link create --json preview includes comment when non-empty.
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "link", "create", "PROJ-123", "blocks", "PROJ-124", "--comment", "dep note", "--json")
	if code != output.ExitPreview {
		t.Fatalf("link create json exit=%d", code)
	}
	ch = parsePreview(t, out)["changes"].(map[string]any)
	if ch["comment"] != "dep note" {
		t.Fatalf("link create changes = %#v", ch)
	}

	// issue update --json preview includes before (with null for empty field) and labels_before.
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--summary", "New title", "--field", "duedate=2026-12-31", "--add-label", "v2", "--json")
	if code != output.ExitPreview {
		t.Fatalf("issue update json exit=%d", code)
	}
	ch = parsePreview(t, out)["changes"].(map[string]any)
	before, ok := ch["before"].(map[string]any)
	if !ok {
		t.Fatalf("issue update missing before map: %#v", ch)
	}
	if before["summary"] != "Upload fails" {
		t.Fatalf("before.summary = %#v, want Upload fails", before["summary"])
	}
	if val, exists := before["duedate"]; !exists || val != nil {
		t.Fatalf("before.duedate = %#v (exists=%v), want nil", val, exists)
	}
	if !reflect.DeepEqual(ch["labels_before"], []any{"upload"}) {
		t.Fatalf("labels_before = %#v, want [upload]", ch["labels_before"])
	}
}

func TestJiraWriteJournalPathErrorWarnsAndExitsZero(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	env := map[string]string{
		"XDG_STATE_HOME": "",
		"LOCALAPPDATA":   "",
	}

	// Preview must not warn.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "add", "PROJ-123", "--body", "hi", "--profile", "personal")
	if code != output.ExitPreview {
		t.Fatalf("preview exit=%d err=%q", code, errOut)
	}
	if strings.Contains(errOut, "warning: failed to write journal") {
		t.Fatalf("preview must not print journal warning, got %q", errOut)
	}

	// --yes prints warning and still exits 0.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "add", "PROJ-123", "--body", "hi", "--profile", "personal", "--yes")
	if code != 0 {
		t.Fatalf("--yes exit=%d, want 0 (err=%q)", code, errOut)
	}
	if !strings.Contains(errOut, "warning: failed to write journal:") {
		t.Fatalf("expected journal warning on stderr, got %q", errOut)
	}
}

func TestJiraIssueUpdateLabelConflictsAndBlankLabels(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// 1. --field labels=... + --add-label -> conflicting_label_changes.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--field", "labels=a,b", "--add-label", "c", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"conflicting_label_changes"`) {
		t.Fatalf("conflicting labels via --field: code=%d err=%s", code, errOut)
	}

	// 2. --fields-json {"labels":[...]} + --remove-label -> conflicting_label_changes.
	lblFile := filepath.Join(tmp, "labels.json")
	if err := os.WriteFile(lblFile, []byte(`{"labels":["x"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--fields-json", lblFile, "--remove-label", "upload", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"conflicting_label_changes"`) {
		t.Fatalf("conflicting labels via --fields-json: code=%d err=%s", code, errOut)
	}

	// 3. Blank --add-label / --remove-label rejected with invalid_label before any HTTP request.
	ws.allReqs = nil
	for _, args := range [][]string{
		{"jira", "issue", "update", "PROJ-123", "--profile", "personal", "--add-label", " ", "--json"},
		{"jira", "issue", "update", "PROJ-123", "--profile", "personal", "--remove-label", "", "--json"},
	} {
		code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, args...)
		if code != output.ExitUsage || !strings.Contains(errOut, `"invalid_label"`) {
			t.Fatalf("%v: code=%d err=%s, want ExitUsage invalid_label", args, code, errOut)
		}
	}
	if len(ws.allReqs) != 0 {
		t.Fatalf("blank label must send 0 HTTP requests, got %+v", ws.allReqs)
	}

	// 4. Trimmed labels show cleanly in preview.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "update", "PROJ-123", "--add-label", " v2 ", "--remove-label", " upload ")
	if code != output.ExitPreview {
		t.Fatalf("trimmed label preview exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, "(+v2, -upload)") {
		t.Fatalf("expected trimmed labels in preview:\n%s", out)
	}
}

func TestJiraRequiredFieldEmptyValueCheck(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// Empty coerced --field value (nil) fails required check.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "S",
		"--field", "Environment Type=", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"missing_required_fields"`) {
		t.Fatalf("--field empty nil: code=%d err=%s", code, errOut)
	}

	// null, "", [] in --fields-json all fail required check.
	for name, payload := range map[string]string{
		"null":  `{"customfield_10200": null}`,
		"empty": `{"customfield_10200": ""}`,
		"space": `{"customfield_10200": "   "}`,
		"slice": `{"customfield_10200": []}`,
	} {
		p := filepath.Join(tmp, name+".json")
		_ = os.WriteFile(p, []byte(payload), 0o600)
		code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
			"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "S",
			"--fields-json", p, "--json")
		if code != output.ExitUsage || !strings.Contains(errOut, `"missing_required_fields"`) {
			t.Fatalf("fields-json %s: code=%d err=%s", name, code, errOut)
		}
	}

	// Transition required field set to empty fails.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "transition", "PROJ-123", "Resolve Issue", "--field", "resolution=", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"missing_required_fields"`) {
		t.Fatalf("transition empty required field: code=%d err=%s", code, errOut)
	}

	// 0 and false count as present for required fields.
	ws.createMetaJSON = `{
		"startAt": 0, "maxResults": 50, "total": 3, "isLast": true,
		"values": [
			{"fieldId":"summary","name":"Summary","required":true,"schema":{"type":"string"},"operations":["set"]},
			{"fieldId":"customfield_10800","name":"Points","required":true,"schema":{"type":"number"},"operations":["set"]},
			{"fieldId":"customfield_10801","name":"Flag","required":true,"schema":{"type":"boolean"},"operations":["set"]}
		]
	}`
	zeroFalse := filepath.Join(tmp, "zf.json")
	_ = os.WriteFile(zeroFalse, []byte(`{"customfield_10800":0,"customfield_10801":false}`), 0o600)
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "S",
		"--fields-json", zeroFalse)
	if code != output.ExitPreview {
		t.Fatalf("0/false required fields should pass, got code=%d err=%s", code, errOut)
	}

	// Unit-test isEmptyFieldValue directly across nil, strings, slices, maps, 0, false.
	for _, emptyVal := range []any{nil, "", "   ", []any{}, []string{}, []map[string]string{}, [0]int{}, map[string]any{}} {
		if !isEmptyFieldValue(emptyVal) {
			t.Fatalf("isEmptyFieldValue(%#v) = false, want true", emptyVal)
		}
	}
	for _, nonEmptyVal := range []any{0, 0.0, false, "ok", []string{"a"}, [1]int{0}, map[string]any{"k": "v"}} {
		if isEmptyFieldValue(nonEmptyVal) {
			t.Fatalf("isEmptyFieldValue(%#v) = true, want false", nonEmptyVal)
		}
	}
}

func TestJiraTransitionDefaultsMatchingAndOffScreenResolution(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// 1. Off-screen --resolution rejected with field_not_on_screen.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "transition", "PROJ-123", "Start Progress", "--resolution", "Fixed", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"field_not_on_screen"`) {
		t.Fatalf("off-screen --resolution: code=%d err=%s", code, errOut)
	}

	// 2. Required transition field with hasDefaultValue: true is skipped in missing check.
	ws.transitionsJSON = `{
		"transitions": [{
			"id":"31","name":"Resolve Issue","to":{"id":"5","name":"Resolved"},
			"fields": {
				"resolution": {"required":true,"hasDefaultValue":true,"name":"Resolution","schema":{"type":"resolution"}}
			}
		}]
	}`
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "transition", "PROJ-123", "Resolve Issue")
	if code != output.ExitPreview {
		t.Fatalf("required transition field with default should succeed preview, got code=%d err=%s", code, errOut)
	}

	// 3. matchTransition prioritizes transition name over target status: "Done" matches "Done -> Done" even when "Won't Do -> Done" exists.
	ws.transitionsJSON = `{
		"transitions": [
			{"id":"21","name":"Done","to":{"id":"6","name":"Done"},"fields":{}},
			{"id":"22","name":"Won't Do","to":{"id":"6","name":"Done"},"fields":{}}
		]
	}`
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "transition", "PROJ-123", "Done")
	if code != output.ExitPreview || !strings.Contains(out, "Transition: Done (id 21)") {
		t.Fatalf("expected name match Done (id 21), got code=%d out=%s err=%s", code, out, errOut)
	}

	// 4. Duplicate transition names still return ambiguous_transition.
	ws.transitionsJSON = `{
		"transitions": [
			{"id":"21","name":"Close","to":{"id":"6","name":"Done"},"fields":{}},
			{"id":"22","name":"Close","to":{"id":"7","name":"Rejected"},"fields":{}}
		]
	}`
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "transition", "PROJ-123", "Close", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"ambiguous_transition"`) {
		t.Fatalf("duplicate transition names: code=%d err=%s", code, errOut)
	}
}

func TestJiraWriteFileSizeLimitAndConflictingStdin(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// 1. File just over maxTextInputBytes -> ExitUsage input_too_large.
	hugePath := filepath.Join(tmp, "huge.txt")
	f, err := os.Create(hugePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxTextInputBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "comment", "add", "PROJ-123", "--body-file", hugePath, "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"input_too_large"`) {
		t.Fatalf("oversized file: code=%d err=%s", code, errOut)
	}

	// 2. Multiple '-' stdin inputs rejected with conflicting_stdin in create, update, transition.
	for _, args := range [][]string{
		{"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "S", "--description-file", "-", "--fields-json", "-", "--json"},
		{"jira", "issue", "update", "PROJ-123", "--description-file", "-", "--fields-json", "-", "--json"},
		{"jira", "issue", "transition", "PROJ-123", "Start Progress", "--comment-file", "-", "--fields-json", "-", "--json"},
	} {
		code, _, errOut = runCLI(t, cfgPath, tmp, "{}", nil, args...)
		if code != output.ExitUsage || !strings.Contains(errOut, `"conflicting_stdin"`) {
			t.Fatalf("%v: code=%d err=%s, want ExitUsage conflicting_stdin", args, code, errOut)
		}
	}
}

func TestJiraAttachmentUploadValidationTrimAndJournalDetails(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{"XDG_STATE_HOME": stateDir}

	regularFile := filepath.Join(tmp, "a.txt")
	if err := os.WriteFile(regularFile, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Reject invalid --name values before any request.
	ws.allReqs = nil
	for _, badName := range []string{"../shot.png", "dir/shot.png", `dir\shot.png`, ".", "..", "bad\x00name"} {
		code, _, errOut := runCLI(t, cfgPath, tmp, "", env,
			"jira", "attachment", "upload", "PROJ-123", regularFile, "--name", badName, "--profile", "personal", "--json")
		if code != output.ExitUsage || !strings.Contains(errOut, `"invalid_name_flag"`) {
			t.Fatalf("--name %q: code=%d err=%s, want ExitUsage invalid_name_flag", badName, code, errOut)
		}
	}
	if len(ws.allReqs) != 0 {
		t.Fatalf("invalid --name sent HTTP requests: %+v", ws.allReqs)
	}

	// 2. Reject FIFO with not_regular_file (skip on Windows).
	if runtime.GOOS != "windows" {
		fifoPath := filepath.Join(tmp, "pipe.fifo")
		if out, err := exec.Command("mkfifo", fifoPath).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v (%s)", err, out)
		}
		ws.allReqs = nil
		code, _, errOut := runCLI(t, cfgPath, tmp, "", env,
			"jira", "attachment", "upload", "PROJ-123", fifoPath, "--profile", "personal", "--json")
		if code != output.ExitUsage || !strings.Contains(errOut, `"not_regular_file"`) {
			t.Fatalf("FIFO upload: code=%d err=%s, want ExitUsage not_regular_file", code, errOut)
		}
		if len(ws.allReqs) != 0 {
			t.Fatalf("FIFO upload sent HTTP requests: %+v", ws.allReqs)
		}
	}

	// 3. File with trailing space in filename reconciles cleanly (exit 0) and records details.files in journal.
	trailFile := filepath.Join(tmp, "trail.txt ")
	if err := os.WriteFile(trailFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws.uploadRespJSON = `[{"id":"10650","filename":"trail.txt","size":5,"mimeType":"text/plain"}]`
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env,
		"jira", "attachment", "upload", "PROJ-123", trailFile, "--yes")
	if code != 0 {
		t.Fatalf("trailing space upload exit=%d out=%s err=%s", code, out, errOut)
	}

	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	var entry struct {
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(rawJournal))), &entry); err != nil {
		t.Fatalf("unmarshal journal: %v\n%s", err, rawJournal)
	}
	files, ok := entry.Details["files"].([]any)
	if !ok || len(files) != 1 {
		t.Fatalf("expected details.files with 1 entry, got %#v", entry.Details)
	}
	f0 := files[0].(map[string]any)
	if f0["id"] != "10650" || f0["filename"] != "trail.txt" || f0["status"] != "uploaded" {
		t.Fatalf("unexpected journal file entry: %#v", f0)
	}
}

func TestJiraWritePreviewsIncludeIssueSummariesAndValidateLinkTargets(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	uploadFile := filepath.Join(tmp, "a.txt")
	_ = os.WriteFile(uploadFile, []byte("a"), 0o600)

	// comment edit preview includes summary in text and JSON.
	code, out, _ := runCLI(t, cfgPath, tmp, "", nil, "jira", "comment", "edit", "PROJ-123", "20001", "--body", "x")
	if code != output.ExitPreview || !strings.Contains(out, "PROJ-123 (Upload fails)") {
		t.Fatalf("comment edit preview missing summary:\n%s", out)
	}
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "comment", "edit", "PROJ-123", "20001", "--body", "x", "--json")
	if code != output.ExitPreview || !strings.Contains(out, `"summary":"Upload fails"`) {
		t.Fatalf("comment edit json target missing summary:\n%s", out)
	}

	// comment delete preview includes summary in text and JSON.
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "comment", "delete", "PROJ-123", "20001")
	if code != output.ExitPreview || !strings.Contains(out, "PROJ-123 (Upload fails)") {
		t.Fatalf("comment delete preview missing summary:\n%s", out)
	}
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "comment", "delete", "PROJ-123", "20001", "--json")
	if code != output.ExitPreview || !strings.Contains(out, `"summary":"Upload fails"`) {
		t.Fatalf("comment delete json target missing summary:\n%s", out)
	}

	// attachment upload preview includes summary in text and JSON.
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "attachment", "upload", "PROJ-123", uploadFile)
	if code != output.ExitPreview || !strings.Contains(out, "PROJ-123 (Upload fails)") {
		t.Fatalf("attachment upload preview missing summary:\n%s", out)
	}
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "attachment", "upload", "PROJ-123", uploadFile, "--json")
	if code != output.ExitPreview || !strings.Contains(out, `"summary":"Upload fails"`) {
		t.Fatalf("attachment upload json target missing summary:\n%s", out)
	}

	// link create preview includes both summaries in text and JSON.
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "link", "create", "PROJ-123", "blocks", "PROJ-124")
	if code != output.ExitPreview || !strings.Contains(out, "Upload fails") || !strings.Contains(out, "Follow-up task") {
		t.Fatalf("link create preview missing summaries:\n%s", out)
	}
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "link", "create", "PROJ-123", "blocks", "PROJ-124", "--json")
	if code != output.ExitPreview || !strings.Contains(out, `"from_summary":"Upload fails"`) || !strings.Contains(out, `"to_summary":"Follow-up task"`) {
		t.Fatalf("link create json target missing summaries:\n%s", out)
	}

	// Non-existent TO key fails with ExitNotFound before any mutation.
	ws.mutations = nil
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "link", "create", "PROJ-123", "blocks", "PROJ-9999", "--yes")
	if code != output.ExitNotFound {
		t.Fatalf("non-existent TO key exit=%d, want %d (err=%s)", code, output.ExitNotFound, errOut)
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("non-existent TO key must not send mutation, got %+v", ws.mutations)
	}
}

func TestFindAttachmentMentionsAliasedLink(t *testing.T) {
	issue := &jira.Issue{
		Description: "Download [the screenshot|^screen.png] here.",
		Comments: jira.CommentsPage{
			Items: []jira.Comment{
				{ID: "20002", Body: "See [alias|^screen.png] in comment."},
			},
		},
	}
	places := findAttachmentMentions(issue, "screen.png")
	want := []string{"description", "comment 20002"}
	if !reflect.DeepEqual(places, want) {
		t.Fatalf("findAttachmentMentions = %v, want %v", places, want)
	}
}

func TestJiraWriteRejectsWhitespacePositionalArgs(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	for _, args := range [][]string{
		{"jira", "comment", "edit", "PROJ-123", " ", "--body", "hi", "--profile", "personal"},
		{"jira", "comment", "delete", "PROJ-123", " ", "--profile", "personal"},
		{"jira", "attachment", "delete", "PROJ-123", " ", "--profile", "personal"},
	} {
		ws.allReqs = nil
		code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, args...)
		if code != output.ExitUsage {
			t.Fatalf("%v: exit=%d, want %d (err=%q)", args, code, output.ExitUsage, errOut)
		}
		if len(ws.allReqs) != 0 {
			t.Fatalf("%v: expected 0 HTTP requests, got %+v", args, ws.allReqs)
		}
	}
}

func TestJiraIssueDeleteSubtaskOwnershipAndPreview(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{"XDG_STATE_HOME": stateDir}

	// 1. Issue without subtasks: --json preview has empty subtasks_to_delete array (not null) and no subtask GET.
	ws.allReqs = nil
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "delete", "PROJ-123", "--profile", "personal", "--json")
	if code != output.ExitPreview {
		t.Fatalf("delete no subtasks preview exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, `"subtasks_to_delete":[]`) {
		t.Fatalf("expected empty subtasks_to_delete array in JSON preview:\n%s", out)
	}
	for _, req := range ws.allReqs {
		if req.Path == "/rest/api/2/issue/PROJ-124" {
			t.Fatalf("unexpected subtask fetch when issue has no subtasks")
		}
	}

	// 2. Issue with subtasks without --with-subtasks: exit 5 issue_has_subtasks and no subtask GET.
	ws.hasSubtasks = true
	ws.allReqs = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "delete", "PROJ-123", "--profile", "personal", "--json")
	if code != output.ExitPermission || !strings.Contains(errOut, `"issue_has_subtasks"`) {
		t.Fatalf("without --with-subtasks: code=%d err=%s", code, errOut)
	}
	for _, req := range ws.allReqs {
		if req.Path == "/rest/api/2/issue/PROJ-124" {
			t.Fatalf("unexpected subtask fetch when --with-subtasks is not set")
		}
	}

	// 3. --with-subtasks where all subtasks are created by current user:
	// text preview lists each subtask with creator, JSON preview has changes.subtasks_to_delete,
	// and --yes sends deleteSubtasks=true and records details.subtasks in journal.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "delete", "PROJ-123", "--with-subtasks", "--profile", "personal")
	if code != output.ExitPreview {
		t.Fatalf("owned subtask text preview exit=%d err=%s", code, errOut)
	}
	wantLine := "  PROJ-124 | Follow-up task | Creator: Ivan Petrov (ipetrov) | Status: Open"
	if !strings.Contains(out, "Subtasks: 1 (deleteSubtasks=true)\n"+wantLine+"\n") {
		t.Fatalf("text preview missing subtask detail line:\n%s", out)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "delete", "PROJ-123", "--with-subtasks", "--profile", "personal", "--json")
	if code != output.ExitPreview {
		t.Fatalf("owned subtask json preview exit=%d err=%s", code, errOut)
	}
	var prevEnv struct {
		Data struct {
			Target  map[string]any `json:"target"`
			Changes map[string]any `json:"changes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &prevEnv); err != nil {
		t.Fatalf("unmarshal json preview: %v\n%s", err, out)
	}
	if prevEnv.Data.Target["subtasks"] != float64(1) {
		t.Fatalf("target.subtasks = %#v, want 1", prevEnv.Data.Target["subtasks"])
	}
	wantSubs := []any{
		map[string]any{
			"key":     "PROJ-124",
			"summary": "Follow-up task",
			"creator": "ipetrov",
			"status":  "Open",
		},
	}
	if !reflect.DeepEqual(prevEnv.Data.Changes["subtasks_to_delete"], wantSubs) {
		t.Fatalf("changes.subtasks_to_delete = %#v, want %#v", prevEnv.Data.Changes["subtasks_to_delete"], wantSubs)
	}

	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "delete", "PROJ-123", "--with-subtasks", "--profile", "personal", "--yes")
	if code != 0 {
		t.Fatalf("owned subtask delete --yes exit=%d err=%s", code, errOut)
	}
	if len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodDelete || ws.mutations[0].Query != "deleteSubtasks=true" {
		t.Fatalf("expected DELETE with deleteSubtasks=true, got %+v", ws.mutations)
	}
	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	var jEntry struct {
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(rawJournal))), &jEntry); err != nil {
		t.Fatalf("unmarshal journal: %v\n%s", err, rawJournal)
	}
	if !reflect.DeepEqual(jEntry.Details["subtasks"], []any{"PROJ-124"}) {
		t.Fatalf("journal details.subtasks = %#v, want [PROJ-124]", jEntry.Details)
	}

	// 4. Subtask created by another user -> exit 5 not_owner, no preview, no DELETE sent.
	ws.mu.Lock()
	ws.subCreatorUser = "asmirnova"
	ws.subCreatorKey = "JIRAUSER200"
	ws.mutations = nil
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "delete", "PROJ-123", "--with-subtasks", "--profile", "personal", "--yes", "--json")
	if code != output.ExitPermission || !strings.Contains(errOut, `"not_owner"`) || out != "" {
		t.Fatalf("foreign subtask delete: code=%d out=%q err=%s, want exit 5 not_owner and empty stdout", code, out, errOut)
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("foreign subtask delete must send 0 DELETE requests, got %+v", ws.mutations)
	}

	// 5. Subtask with nil creator fails closed -> exit 5 not_owner, no DELETE sent.
	ws.mu.Lock()
	ws.subCreatorNil = true
	ws.mutations = nil
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "delete", "PROJ-123", "--with-subtasks", "--profile", "personal", "--yes", "--json")
	if code != output.ExitPermission || !strings.Contains(errOut, `"not_owner"`) || out != "" {
		t.Fatalf("nil-creator subtask delete: code=%d out=%q err=%s, want exit 5 not_owner and empty stdout", code, out, errOut)
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("nil-creator subtask delete must send 0 DELETE requests, got %+v", ws.mutations)
	}
}

func TestJiraIssueCreateParentFlagKeyOnly(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()

	// 1. --parent with a URL exits 2 (invalid_parent) and sends no HTTP requests at all.
	parentURL := strings.Replace(ws.srv.URL, "http://", "https://", 1) + "/browse/PROJ-1"
	ws.allReqs = nil
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create",
		"--project", "PROJ", "--type", "Sub-task", "--summary", "Sub",
		"--parent", parentURL, "--field", "Environment Type=Staging", "--yes", "--json")
	if code != output.ExitUsage || !strings.Contains(errOut, `"invalid_parent"`) {
		t.Fatalf("--parent URL: code=%d err=%s, want ExitUsage invalid_parent", code, errOut)
	}
	if !strings.Contains(errOut, "pass --parent PROJ-1 if that issue is in the same Jira instance as project PROJ") {
		t.Fatalf("--parent URL missing hint: %s", errOut)
	}
	if len(ws.allReqs) != 0 {
		t.Fatalf("--parent URL must send 0 HTTP requests, got %+v", ws.allReqs)
	}

	// 2. --parent with a lowercase key still sends {"parent":{"key":"PROJ-1"}}.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"jira", "issue", "create",
		"--project", "PROJ", "--type", "Bug", "--summary", "Sub",
		"--parent", "proj-1", "--field", "Environment Type=Staging", "--yes")
	if code != 0 {
		t.Fatalf("--parent proj-1 exit=%d err=%s", code, errOut)
	}
	if len(ws.mutations) != 1 {
		t.Fatalf("expected 1 mutation, got %d", len(ws.mutations))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	fields := payload["fields"].(map[string]any)
	if !reflect.DeepEqual(fields["parent"], map[string]any{"key": "PROJ-1"}) {
		t.Fatalf("fields.parent = %#v, want {\"key\":\"PROJ-1\"}", fields["parent"])
	}
}

func TestJiraCommentEditNoOpAndTrailingNewlineDiff(t *testing.T) {
	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.editMetaJSON = `{
		"fields": {
			"description": {"required":false,"name":"Description","schema":{"type":"string","system":"description"},"operations":["set"]}
		}
	}`
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{"XDG_STATE_HOME": stateDir}
	const curBody = "*Bold* and {{mono}} text."

	// 1. Exact current body in preview mode -> exit 0, "No changes", no PUT, no journal.
	ws.mutations = nil
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", curBody)
	if code != 0 {
		t.Fatalf("comment edit unchanged exit=%d err=%s out=%s", code, errOut, out)
	}
	if !strings.Contains(out, "No changes: comment 20001 on PROJ-123 already has this text") {
		t.Fatalf("expected No changes message, got:\n%s", out)
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("unchanged comment edit must send 0 PUTs, got %+v", ws.mutations)
	}

	// 2. Exact current body with --yes --json -> exit 0, result.changed == false, journal == false, no PUT, no journal file.
	ws.mutations = nil
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", curBody, "--yes", "--json")
	if code != 0 {
		t.Fatalf("comment edit unchanged --yes --json exit=%d err=%s out=%s", code, errOut, out)
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("unchanged comment edit --yes must send 0 PUTs, got %+v", ws.mutations)
	}
	var resEnv struct {
		Data struct {
			Operation string         `json:"operation"`
			Target    map[string]any `json:"target"`
			Result    map[string]any `json:"result"`
			Journal   bool           `json:"journal"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &resEnv); err != nil {
		t.Fatalf("unmarshal no-op json: %v\n%s", err, out)
	}
	if resEnv.Data.Result["changed"] != false || resEnv.Data.Result["id"] != "20001" || resEnv.Data.Result["issue"] != "PROJ-123" || resEnv.Data.Journal {
		t.Fatalf("unexpected no-op json result: %+v", resEnv.Data)
	}
	if resEnv.Data.Target["summary"] != "Upload fails" || resEnv.Data.Target["comment_id"] != "20001" {
		t.Fatalf("unexpected no-op json target: %+v", resEnv.Data.Target)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "atlctl", "journal.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("no-op comment edit must not write journal.jsonl, stat err=%v", err)
	}

	// 3. Body differing only by trailing newline behaves identically (no-op, exit 0, no PUT).
	ws.mutations = nil
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", curBody+"\n")
	if code != 0 || !strings.Contains(out, "No changes: comment 20001 on PROJ-123 already has this text") {
		t.Fatalf("trailing newline comment edit text: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", curBody+"\n", "--yes", "--json")
	if code != 0 || !strings.Contains(out, `"changed":false`) {
		t.Fatalf("trailing newline comment edit --yes --json: code=%d out=%s err=%s", code, out, errOut)
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("trailing newline comment edit must send 0 PUTs, got %+v", ws.mutations)
	}

	// 4. Real change still shows diff in preview (exit 10) and sends PUT with --yes.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", "Changed text")
	if code != output.ExitPreview || !strings.Contains(out, "+Changed text") {
		t.Fatalf("real comment edit preview: code=%d out=%s err=%s", code, out, errOut)
	}
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "comment", "edit", "PROJ-123", "20001", "--body", "Changed text", "--yes")
	if code != 0 || len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodPut {
		t.Fatalf("real comment edit --yes: code=%d err=%s mutations=%+v", code, errOut, ws.mutations)
	}

	// 5. issue update with description differing only by trailing newline shows "Description: (no changes)".
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"jira", "issue", "update", "PROJ-123", "--description", "See !screen.png|thumbnail! for error\n")
	if code != output.ExitPreview {
		t.Fatalf("issue update trailing newline preview exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, "Description: (no changes)") {
		t.Fatalf("expected 'Description: (no changes)' in preview:\n%s", out)
	}
}
