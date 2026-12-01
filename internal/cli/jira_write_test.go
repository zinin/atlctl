package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

type writeTestServer struct {
	srv         *httptest.Server
	mu          sync.Mutex
	failMutate  bool
	mutations   []recordedReq
	myselfUser  string
	myselfKey   string
	canDelete   bool
	hasSubtasks bool
	attDeleted  bool
	partialUp   bool
	ambigTrans  bool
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
		myselfUser: "ipetrov",
		myselfKey:  "JIRAUSER100",
		canDelete:  true,
	}
	ws.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		ws.mu.Lock()
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			ws.mutations = append(ws.mutations, recordedReq{
				Method: r.Method,
				Path:   r.URL.Path,
				Query:  r.URL.RawQuery,
				Body:   string(bodyBytes),
			})
			if ws.failMutate {
				ws.mu.Unlock()
				t.Errorf("UNEXPECTED MUTATION WITHOUT --yes: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		myselfUser := ws.myselfUser
		myselfKey := ws.myselfKey
		canDelete := ws.canDelete
		hasSubtasks := ws.hasSubtasks
		attDeleted := ws.attDeleted
		partialUp := ws.partialUp
		ambigTrans := ws.ambigTrans
		ws.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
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
					"customfield_10200":{"value":"Staging"}
				}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/remotelink":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/comment":
			_, _ = w.Write([]byte(`{"startAt":0,"maxResults":100,"total":1,"comments":[{"id":"20001","author":{"name":"ipetrov","key":"JIRAUSER100","displayName":"Ivan Petrov"},"created":"2026-11-29T09:00:00.000+0300","updated":"2026-11-29T09:00:00.000+0300","body":"Attached [^screen.png] here"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/comment/20001":
			_, _ = w.Write(mustReadTestdata(t, "jira", "comment_rendered.json"))
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/transitions":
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
			if r.URL.Query().Get("startAt") == "2" {
				_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_fields_page2.json"))
			} else {
				_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_fields.json"))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/2/issue/PROJ-123/editmeta":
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
			if partialUp {
				_, _ = w.Write([]byte(`[{"id":"10600","filename":"a.txt","size":1,"mimeType":"text/plain"}]`))
				return
			}
			_, _ = w.Write([]byte(`[
				{"id":"10600","filename":"a.txt","size":1,"mimeType":"text/plain"},
				{"id":"10601","filename":"b.txt","size":1,"mimeType":"text/plain"}
			]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/attachment/10500":
			ws.mu.Lock()
			ws.attDeleted = true
			ws.mu.Unlock()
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

	// 2. Non-owner cannot delete comment, attachment, or issue -> code 5.
	cfgPath := writeTestConfig(t, ws.srv.URL, false, "tok")
	ws.myselfUser = "otheruser"
	ws.myselfKey = "JIRAUSER999"
	for _, args := range [][]string{
		{"jira", "comment", "delete", "PROJ-123", "20001"},
		{"jira", "attachment", "delete", "PROJ-123", "10500"},
		{"jira", "issue", "delete", "PROJ-123"},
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
