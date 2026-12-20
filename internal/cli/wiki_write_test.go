package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

type wikiWriteTestServer struct {
	srv                   *httptest.Server
	mu                    sync.Mutex
	failMutate            bool
	failWriteStatus       int
	requests              int
	dupCheckCalls         int
	mutations             []recordedReq
	currentUser           string
	currentUserKey        string
	pageVersion           int
	pageTitle             string
	pageStorage           string
	pageChildrenCnt       int
	pageChildrenPartial   bool
	histVersion2Title     string
	histVersion2Storage   string
	dupTitleInSpace       string
	dupIDInSpace          string
	movedToParent         string
	movedToSpace          string
	attExists             bool
	attDeleted            bool
	attCreatorUser        string
	attCreatorKey         string
	attVersionByUser      string
	attVersionByKey       string
	failUploadOnCall      int
	uploadCalls           int
	commentAuthorUser     string
	commentAuthorKey      string
	commentContainerEmpty bool
	commentRepliesCount   int
	commentRepliesPartial bool
}

func newWikiWriteTestServer(t *testing.T) *wikiWriteTestServer {
	t.Helper()
	ws := &wikiWriteTestServer{
		currentUser:         "ipetrov",
		currentUserKey:      "uk-100",
		pageVersion:         5,
		pageTitle:           "Architecture",
		pageStorage:         "<p>Current body.</p>",
		histVersion2Title:   "Old Architecture",
		histVersion2Storage: "<p>Version 2 body.</p>",
		attExists:           true,
		attCreatorUser:      "ipetrov",
		attCreatorKey:       "uk-100",
		attVersionByUser:    "ipetrov",
		attVersionByKey:     "uk-100",
		commentAuthorUser:   "ipetrov",
		commentAuthorKey:    "uk-100",
	}
	ws.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		ws.mu.Lock()
		ws.requests++
		failWriteStatus := ws.failWriteStatus
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			ws.mutations = append(ws.mutations, recordedReq{
				Method: r.Method,
				Path:   r.URL.Path,
				Query:  r.URL.RawQuery,
				Body:   string(bodyBytes),
			})
			if ws.failMutate {
				ws.mu.Unlock()
				t.Errorf("UNEXPECTED WIKI MUTATION WITHOUT --yes: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if failWriteStatus > 0 {
				ws.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(failWriteStatus)
				_, _ = w.Write([]byte(`{"message":"echoed auth: ` + r.Header.Get("Authorization") + `"}`))
				return
			}
		}
		curUser := ws.currentUser
		curKey := ws.currentUserKey
		ver := ws.pageVersion
		title := ws.pageTitle
		storage := ws.pageStorage
		childrenCnt := ws.pageChildrenCnt
		childrenPartial := ws.pageChildrenPartial
		hist2Title := ws.histVersion2Title
		hist2Storage := ws.histVersion2Storage
		dupTitle := ws.dupTitleInSpace
		dupID := ws.dupIDInSpace
		movedParent := ws.movedToParent
		movedSpace := ws.movedToSpace
		attExists := ws.attExists
		attDeleted := ws.attDeleted
		attCreatorUser := ws.attCreatorUser
		attCreatorKey := ws.attCreatorKey
		attVersionByUser := ws.attVersionByUser
		attVersionByKey := ws.attVersionByKey
		failUploadOnCall := ws.failUploadOnCall
		commentAuthorUser := ws.commentAuthorUser
		commentAuthorKey := ws.commentAuthorKey
		commentContainerEmpty := ws.commentContainerEmpty
		commentRepliesCount := ws.commentRepliesCount
		commentRepliesPartial := ws.commentRepliesPartial
		ws.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/user/current":
			_, _ = w.Write([]byte(`{"username":"` + curUser + `","userKey":"` + curKey + `","displayName":"Current User","type":"known"}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/experimental/content/100/version":
			_, _ = w.Write(mustReadTestdata(t, "confluence", "versions.json"))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/100":
			if r.URL.Query().Get("status") == "historical" && r.URL.Query().Get("version") == "2" {
				histObj := map[string]any{
					"id": "100", "type": "page", "status": "historical", "title": hist2Title,
					"space":   map[string]any{"key": "DEV", "name": "Dev"},
					"version": map[string]any{"number": 2, "when": "2026-11-28T10:00:00Z", "by": map[string]any{"username": "ipetrov", "userKey": "uk-100", "displayName": "Ivan Petrov"}},
					"history": map[string]any{"createdDate": "2026-11-20T10:00:00Z", "createdBy": map[string]any{"username": "ipetrov", "userKey": "uk-100", "displayName": "Ivan Petrov"}},
					"body":    map[string]any{"storage": map[string]any{"value": hist2Storage}},
					"_links":  map[string]any{"webui": "/pages/viewpage.action?pageId=100"},
				}
				_ = json.NewEncoder(w).Encode(histObj)
				return
			}
			sp := "DEV"
			ancJSON := `[{"id":"50","title":"Root"}]`
			if movedParent != "" {
				sp = movedSpace
				ancJSON = `[{"id":"` + movedParent + `","title":"Target Parent"}]`
			}
			pageChildrenObj := map[string]any{"size": childrenCnt}
			if childrenPartial {
				pageChildrenObj["limit"] = childrenCnt
				pageChildrenObj["_links"] = map[string]any{"next": "/rest/api/content/100/child/page?start=25"}
			}
			respObj := map[string]any{
				"id": "100", "type": "page", "status": "current", "title": title,
				"space":     map[string]any{"key": sp, "name": "Dev"},
				"version":   map[string]any{"number": ver, "when": "2026-11-30T10:00:00Z", "by": map[string]any{"username": "ipetrov", "userKey": "uk-100", "displayName": "Ivan Petrov"}},
				"history":   map[string]any{"createdDate": "2026-11-20T10:00:00Z", "createdBy": map[string]any{"username": "ipetrov", "userKey": "uk-100", "displayName": "Ivan Petrov"}},
				"ancestors": json.RawMessage(ancJSON),
				"metadata":  map[string]any{"labels": map[string]any{"results": []map[string]any{{"name": "ops"}}}},
				"children": map[string]any{
					"page":       pageChildrenObj,
					"attachment": map[string]any{"size": 1},
				},
				"body":   map[string]any{"storage": map[string]any{"value": storage}},
				"_links": map[string]any{"webui": "/pages/viewpage.action?pageId=100"},
			}
			_ = json.NewEncoder(w).Encode(respObj)

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/101":
			_, _ = w.Write([]byte(`{"id":"101","type":"page","status":"current","title":"Sibling Page","space":{"key":"DEV","name":"Dev"},"version":{"number":1,"when":"2026-11-20T10:00:00Z"},"history":{"createdDate":"2026-11-20T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"ancestors":[{"id":"50","title":"Root"}],"children":{"page":{"size":0},"attachment":{"size":0}},"body":{"storage":{"value":"<p>Sibling</p>"}},"_links":{"webui":"/pages/viewpage.action?pageId=101"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/150":
			_, _ = w.Write([]byte(`{"id":"150","type":"page","status":"current","title":"Child Page","space":{"key":"DEV","name":"Dev"},"version":{"number":1,"when":"2026-11-20T10:00:00Z"},"history":{"createdDate":"2026-11-20T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"ancestors":[{"id":"50","title":"Root"},{"id":"100","title":"Architecture"}],"children":{"page":{"size":0},"attachment":{"size":0}},"body":{"storage":{"value":"<p>Child</p>"}},"_links":{"webui":"/pages/viewpage.action?pageId=150"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/200":
			_, _ = w.Write([]byte(`{"id":"200","type":"page","status":"current","title":"Target Parent","space":{"key":"TARGET","name":"Target"},"version":{"number":1,"when":"2026-11-20T10:00:00Z"},"history":{"createdDate":"2026-11-20T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"ancestors":[{"id":"10","title":"Space Home"}],"children":{"page":{"size":0},"attachment":{"size":0}},"body":{"storage":{"value":"<p>Parent</p>"}},"_links":{"webui":"/pages/viewpage.action?pageId=200"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/9001":
			containerID := "100"
			if commentContainerEmpty {
				containerID = ""
			}
			replyColl := map[string]any{"size": commentRepliesCount, "limit": 25}
			if commentRepliesPartial {
				replyColl["limit"] = commentRepliesCount
				replyColl["_links"] = map[string]any{"next": "/rest/api/content/9001/child/comment?start=25"}
			}
			cmObj := map[string]any{
				"id":        "9001",
				"type":      "comment",
				"container": map[string]any{"id": containerID, "type": "page"},
				"history": map[string]any{
					"createdDate": "2026-11-30T10:00:00Z",
					"createdBy":   map[string]any{"username": commentAuthorUser, "userKey": commentAuthorKey, "displayName": "Comment Author"},
				},
				"children": map[string]any{"comment": replyColl},
				"body":     map[string]any{"storage": map[string]any{"value": "<p>Comment text</p>"}},
			}
			_ = json.NewEncoder(w).Encode(cmObj)

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content":
			ws.mu.Lock()
			ws.dupCheckCalls++
			ws.mu.Unlock()
			_, _ = w.Write([]byte(`{"results":[]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/search":
			ws.mu.Lock()
			ws.dupCheckCalls++
			ws.mu.Unlock()
			if dupTitle != "" {
				id := dupID
				if id == "" {
					id = "777"
				}
				_, _ = w.Write([]byte(`{"totalSize":1,"results":[{"content":{"id":"` + id + `","type":"page","title":"` + dupTitle + `","space":{"key":"DEV"},"_links":{"webui":"/pages/viewpage.action?pageId=` + id + `"}}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"totalSize":0,"results":[]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			var reqBody map[string]any
			_ = json.Unmarshal(bodyBytes, &reqBody)
			if reqBody["type"] == "comment" {
				_, _ = w.Write([]byte(`{"id":"9002","type":"comment","history":{"createdDate":"2026-11-30T10:00:00Z","createdBy":{"username":"ipetrov","displayName":"Ivan Petrov"}},"body":{"storage":{"value":"<p>ok</p>"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"300","type":"page","status":"current","title":"New Page","space":{"key":"DEV"},"version":{"number":1,"when":"2026-11-30T10:00:00Z"},"_links":{"webui":"/pages/viewpage.action?pageId=300"}}`))

		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/content/100":
			var reqBody map[string]any
			_ = json.Unmarshal(bodyBytes, &reqBody)
			nextVer := ver + 1
			newTitle := title
			if tStr, ok := reqBody["title"].(string); ok && tStr != "" {
				newTitle = tStr
			}
			ws.mu.Lock()
			ws.pageVersion = nextVer
			ws.mu.Unlock()
			resp := map[string]any{
				"id": "100", "type": "page", "status": "current", "title": newTitle,
				"space":   map[string]any{"key": "DEV"},
				"version": map[string]any{"number": nextVer, "when": "2026-11-30T12:00:00Z"},
				"_links":  map[string]any{"webui": "/pages/viewpage.action?pageId=100"},
			}
			_ = json.NewEncoder(w).Encode(resp)

		case r.Method == http.MethodPost && r.URL.Path == "/pages/movepage.action":
			form, _ := url.ParseQuery(string(bodyBytes))
			ws.mu.Lock()
			if form.Get("position") == "append" || form.Get("targetId") == "200" {
				ws.movedToParent = form.Get("targetId")
				ws.movedToSpace = form.Get("spaceKey")
			}
			ws.mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("[]"))

		case r.Method == http.MethodDelete && (r.URL.Path == "/rest/api/content/100" || r.URL.Path == "/rest/api/content/9001"):
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/100/label":
			_, _ = w.Write([]byte(`{"results":[{"name":"newlabel"}]}`))

		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/content/100/label":
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/100/child/attachment":
			if attExists && !attDeleted {
				attObj := map[string]any{
					"id":    "att1",
					"title": "existing.png",
					"version": map[string]any{
						"number": 2,
						"when":   "2026-11-30T10:00:00Z",
						"by":     map[string]any{"username": attVersionByUser, "userKey": attVersionByKey, "displayName": "Version Uploader"},
					},
					"history": map[string]any{
						"createdDate": "2026-11-29T10:00:00Z",
						"createdBy":   map[string]any{"username": attCreatorUser, "userKey": attCreatorKey, "displayName": "Original Creator"},
					},
					"extensions": map[string]any{"mediaType": "image/png", "fileSize": 10},
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{attObj}})
				return
			}
			_, _ = w.Write([]byte(`{"results":[]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/100/child/attachment":
			ws.mu.Lock()
			ws.uploadCalls++
			call := ws.uploadCalls
			ws.mu.Unlock()
			if failUploadOnCall > 0 && call == failUploadOnCall {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"upload failed"}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[{"id":"att2","title":"new.txt","version":{"number":1},"extensions":{"mediaType":"text/plain","fileSize":5}}]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/100/child/attachment/att1/data":
			_, _ = w.Write([]byte(`{"id":"att1","title":"existing.png","version":{"number":2},"extensions":{"mediaType":"image/png","fileSize":10}}`))

		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/content/att1":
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

func writeWikiTestConfig(t *testing.T, wikiURL string, readOnly bool, token string) string {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "personal"
	cfg.Profiles["personal"] = config.Profile{Confluence: wikiURL}
	cfg.ProfileOrder = []string{"personal"}
	cfg.Instances[wikiURL] = config.Instance{Token: config.NewSecret(token), ReadOnly: readOnly}
	cfg.InstanceOrder = []string{wikiURL}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestNoMutationSentWithoutYesAcrossAllWikiWrites(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	ws.failMutate = true

	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	mdFile := filepath.Join(tmp, "body.md")
	_ = os.WriteFile(mdFile, []byte("# Updated\n\nNew content.\n"), 0o600)
	upFile := filepath.Join(tmp, "new.txt")
	_ = os.WriteFile(upFile, []byte("hello"), 0o600)
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	commands := [][]string{
		{"wiki", "page", "create", "--space", "DEV", "--title", "Fresh Page", "--body-file", mdFile},
		{"wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile},
		{"wiki", "page", "move", "100", "--parent", "200"},
		{"wiki", "page", "delete", "100"},
		{"wiki", "page", "restore", "100", "--version", "2"},
		{"wiki", "comment", "add", "100", "--body", "Looks good!"},
		{"wiki", "comment", "delete", "9001", "--page", "100"},
		{"wiki", "label", "add", "100", "release-notes"},
		{"wiki", "label", "remove", "100", "ops"},
		{"wiki", "attachment", "upload", "100", upFile},
		{"wiki", "attachment", "delete", "100", "att1"},
	}
	for _, args := range commands {
		code, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if code != output.ExitPreview {
			t.Errorf("%v: exit=%d want %d\nstdout:\n%s\nstderr:\n%s", args, code, output.ExitPreview, out, errOut)
		}
		if !strings.Contains(out, "PREVIEW — nothing has been changed") {
			t.Errorf("%v: missing PREVIEW banner:\n%s", args, out)
		}
	}
	if len(ws.mutations) != 0 {
		t.Fatalf("expected 0 mutations without --yes, got %+v", ws.mutations)
	}
}

func TestWikiPageCreateValidationAndDuplicateTitle(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Unknown extension without --format -> code 2.
	txtFile := filepath.Join(tmp, "note.txt")
	_ = os.WriteFile(txtFile, []byte("hello"), 0o600)
	code, _, _ := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "create", "--space", "DEV", "--title", "T", "--body-file", txtFile)
	if code != output.ExitUsage {
		t.Fatalf("unknown ext exit=%d, want %d", code, output.ExitUsage)
	}

	// 2. Invalid XHTML in .xml -> code 2 with line number.
	badXML := filepath.Join(tmp, "bad.xml")
	_ = os.WriteFile(badXML, []byte("<p>ok</p>\n<p><unclosed"), 0o600)
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "create", "--space", "DEV", "--title", "T", "--body-file", badXML)
	if code != output.ExitUsage || !strings.Contains(errOut, "line ") {
		t.Fatalf("invalid XHTML: code=%d err=%s", code, errOut)
	}

	// 3. Case-insensitive duplicate title -> code 6 unless --allow-duplicate-title.
	ws.dupTitleInSpace = "Existing Page"
	mdFile := filepath.Join(tmp, "page.md")
	_ = os.WriteFile(mdFile, []byte("# Hi\n"), 0o600)
	code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "create", "--space", "DEV", "--title", "existing page", "--body-file", mdFile)
	if code != output.ExitConflict {
		t.Fatalf("duplicate title exit=%d, want %d", code, output.ExitConflict)
	}
	code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "create", "--space", "DEV", "--title", "existing page", "--body-file", mdFile, "--allow-duplicate-title")
	if code != output.ExitPreview {
		t.Fatalf("allow-duplicate-title preview exit=%d, want %d", code, output.ExitPreview)
	}
}

func TestWikiPageUpdateVersionConflictLossyMDAndNoOp(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	mdFile := filepath.Join(tmp, "edit.md")
	_ = os.WriteFile(mdFile, []byte("Updated body.\n"), 0o600)

	// 1. Stale --base-version -> code 6.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "4", "--body-file", mdFile)
	if code != output.ExitConflict || !strings.Contains(errOut, "page changed since version 4 (now 5") {
		t.Fatalf("stale version: code=%d err=%s", code, errOut)
	}

	// 2. --format md on lossy page (contains status macro) -> code 6 with storage hint before PUT.
	ws.pageStorage = `<p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">DONE</ac:parameter></ac:structured-macro></p>`
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile)
	if code != output.ExitConflict || !strings.Contains(errOut, "--format storage -o page.xml") {
		t.Fatalf("lossy page md edit: code=%d err=%s", code, errOut)
	}

	// 3. Rename conflicting case-insensitively with another page -> code 6 unless --allow-duplicate-title.
	ws.pageStorage = `<p>Current body.</p>`
	ws.dupTitleInSpace = "Taken Title"
	ws.dupIDInSpace = "888"
	code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--title", "taken title")
	if code != output.ExitConflict {
		t.Fatalf("duplicate rename exit=%d, want %d", code, output.ExitConflict)
	}
	code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--title", "taken title", "--allow-duplicate-title")
	if code != output.ExitPreview {
		t.Fatalf("duplicate rename with override exit=%d, want %d", code, output.ExitPreview)
	}
	ws.dupTitleInSpace = ""

	// 4. Identical canonical body & title -> "No changes", code 0, zero PUT.
	sameFile := filepath.Join(tmp, "same.xml")
	_ = os.WriteFile(sameFile, []byte("<p>Current   body.</p><p></p>"), 0o600)
	ws.mutations = nil
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", sameFile, "--yes")
	if code != 0 || !strings.Contains(strings.ToLower(out), "no changes") || len(ws.mutations) != 0 {
		t.Fatalf("no-op update: code=%d out=%q err=%q mutations=%d", code, out, errOut, len(ws.mutations))
	}

	// 5. Storage preview shows canonicalized unified diff.
	diffFile := filepath.Join(tmp, "diff.xml")
	_ = os.WriteFile(diffFile, []byte("<p>New body.</p>"), 0o600)
	code, out, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", diffFile)
	if code != output.ExitPreview || !strings.Contains(out, "-<p>Current body.</p>") || !strings.Contains(out, "+<p>New body.</p>") {
		t.Fatalf("storage diff preview: code=%d out=\n%s", code, out)
	}
}

func TestWikiPageDeleteOwnerAndChildrenGuard(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Non-owner -> code 5.
	ws.currentUser = "other"
	ws.currentUserKey = "uk-999"
	code, _, _ := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "delete", "100")
	if code != output.ExitPermission {
		t.Fatalf("non-owner delete exit=%d, want %d", code, output.ExitPermission)
	}

	// 2. Owner, but page has children -> code 5.
	ws.currentUser = "ipetrov"
	ws.currentUserKey = "uk-100"
	ws.pageChildrenCnt = 2
	code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "delete", "100")
	if code != output.ExitPermission {
		t.Fatalf("page with children delete exit=%d, want %d", code, output.ExitPermission)
	}

	// 3. Owner with 0 children -> deletes and prints "moved to trash".
	ws.pageChildrenCnt = 0
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "delete", "100", "--yes")
	if code != 0 || !strings.Contains(strings.ToLower(out), "moved to trash") {
		t.Fatalf("owner delete --yes: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestWikiPageMoveRestoreCommentsLabelsAttachments(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Versions read command (column order: NUMBER, WHEN, BY, MESSAGE, MINOR).
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "versions", "100")
	if code != 0 || !strings.Contains(out, "Updated diagram") {
		t.Fatalf("page versions: code=%d err=%s out=\n%s", code, errOut, out)
	}
	msgIdx := strings.Index(out, "MESSAGE")
	minorIdx := strings.Index(out, "MINOR")
	if msgIdx < 0 || minorIdx < 0 || msgIdx > minorIdx {
		t.Fatalf("expected MESSAGE before MINOR in versions table header:\n%s", out)
	}

	// 2. Move preview shows old -> new path without sibling warning; --yes confirms move.
	code, out, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "200")
	if code != output.ExitPreview || !strings.Contains(out, "DEV › Root") || !strings.Contains(out, "TARGET › Space Home › Target Parent") {
		t.Fatalf("move preview: code=%d out=\n%s", code, out)
	}
	if strings.Contains(out, "cannot be confirmed") {
		t.Fatalf("unexpected sibling warning on move to different parent:\n%s", out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "200", "--yes")
	if code != 0 || !strings.Contains(out, "Moved page 100") || strings.Contains(out, "could not be confirmed") {
		t.Fatalf("move --yes: code=%d err=%s out=%q", code, errOut, out)
	}

	// 3. Restore uses default message "Restored from version 2".
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2", "--yes")
	if code != 0 || len(ws.mutations) == 0 || !strings.Contains(ws.mutations[0].Body, "Restored from version 2") {
		t.Fatalf("restore: code=%d err=%s mutations=%+v", code, errOut, ws.mutations)
	}

	// 4. Label validation: uppercase or spaces rejected with code 2.
	for _, bad := range []string{"Upper", "two words"} {
		code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "label", "add", "100", bad)
		if code != output.ExitUsage {
			t.Fatalf("invalid label %q exit=%d, want %d", bad, code, output.ExitUsage)
		}
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "label", "add", "100", "valid-label", "--yes")
	if code != 0 {
		t.Fatalf("label add --yes: code=%d err=%s", code, errOut)
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "label", "remove", "100", "ops", "--yes")
	if code != 0 {
		t.Fatalf("label remove --yes: code=%d err=%s", code, errOut)
	}

	// 5. Attachment duplicate without --replace -> code 6; with --replace -> /data.
	dupFile := filepath.Join(tmp, "existing.png")
	_ = os.WriteFile(dupFile, []byte("PNG"), 0o600)
	code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "upload", "100", dupFile)
	if code != output.ExitConflict {
		t.Fatalf("duplicate attachment without --replace exit=%d, want %d", code, output.ExitConflict)
	}
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "upload", "100", dupFile, "--replace", "--yes")
	if code != 0 || len(ws.mutations) == 0 || !strings.HasSuffix(ws.mutations[0].Path, "/att1/data") {
		t.Fatalf("replace attachment: code=%d err=%s mutations=%+v", code, errOut, ws.mutations)
	}

	// 6. Attachment delete verifies owner and membership.
	code, _, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "delete", "100", "att999")
	if code != output.ExitPermission {
		t.Fatalf("foreign attachment delete exit=%d, want %d", code, output.ExitPermission)
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "delete", "100", "att1", "--yes")
	if code != 0 {
		t.Fatalf("attachment delete --yes: code=%d err=%s", code, errOut)
	}

	// 7. Comment add & delete.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "add", "100", "--body", "Hello **wiki**", "--yes")
	if code != 0 {
		t.Fatalf("comment add --yes: code=%d err=%s", code, errOut)
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "delete", "9001", "--page", "100", "--yes")
	if code != 0 {
		t.Fatalf("comment delete --yes: code=%d err=%s", code, errOut)
	}
}

func TestWikiAttachmentDeleteChecksCreatorNotVersionBy(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// Case 1: version.by is current user, but history.createdBy is another user -> exit 5, no DELETE.
	ws.attCreatorUser = "other"
	ws.attCreatorKey = "uk-999"
	ws.attVersionByUser = "ipetrov"
	ws.attVersionByKey = "uk-100"
	ws.mutations = nil
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "delete", "100", "att1", "--yes")
	if code != output.ExitPermission || len(ws.mutations) != 0 {
		t.Fatalf("non-creator attachment delete: code=%d mutations=%d err=%s", code, len(ws.mutations), errOut)
	}

	// Case 2: history.createdBy is current user while version.by is someone else -> preview & delete allowed.
	ws.attCreatorUser = "ipetrov"
	ws.attCreatorKey = "uk-100"
	ws.attVersionByUser = "other"
	ws.attVersionByKey = "uk-999"
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "delete", "100", "att1")
	if code != output.ExitPreview || !strings.Contains(out, "Creator:") || !strings.Contains(out, "Last version: v2 by") {
		t.Fatalf("attachment delete preview: code=%d err=%s out=\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "delete", "100", "att1", "--json")
	if code != output.ExitPreview {
		t.Fatalf("attachment delete JSON preview: code=%d err=%s", code, errOut)
	}
	var envJSON map[string]any
	if err := json.Unmarshal([]byte(out), &envJSON); err != nil {
		t.Fatalf("unmarshal preview JSON: %v\n%s", err, out)
	}
	target := envJSON["data"].(map[string]any)["target"].(map[string]any)
	if target["creator"] != "ipetrov" {
		t.Fatalf("expected target.creator=ipetrov, got %#v", target)
	}
	if _, hasAuthor := target["author"]; hasAuthor {
		t.Fatalf("unexpected target.author key in JSON preview: %#v", target)
	}

	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "delete", "100", "att1", "--yes")
	if code != 0 {
		t.Fatalf("creator attachment delete --yes: code=%d err=%s", code, errOut)
	}
}

func TestWikiPageUpdateSameSpaceRoundTripNoOpAndHappyPathMD(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Export page with same-space link without ri:space-key, re-apply unchanged -> No changes., exit 0, no PUT.
	ws.pageStorage = `<p>See <ac:link><ri:page ri:content-title="Home"/></ac:link>.</p>`
	mdPath := filepath.Join(tmp, "page.md")
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "get", "100", "--format", "md", "-o", mdPath)
	if code != 0 {
		t.Fatalf("wiki page get -o: code=%d err=%s", code, errOut)
	}
	ws.mutations = nil
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdPath, "--yes")
	if code != 0 || !strings.Contains(out, "No changes.") || len(ws.mutations) != 0 {
		t.Fatalf("unchanged export round-trip: code=%d mutations=%d out=%q err=%q", code, len(ws.mutations), out, errOut)
	}

	// 2. Whitespace-only storage diff with unchanged title shows quoted diff (not "(title change only)").
	ws.pageStorage = `<p><span style="color:red"> </span></p>`
	xmlPath := filepath.Join(tmp, "empty_diff.xml")
	_ = os.WriteFile(xmlPath, []byte(`<p><span style="color:red"/></p>`), 0o600)
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", xmlPath)
	if code != output.ExitPreview || strings.Contains(out, "(title change only)") || !strings.Contains(out, "(whitespace-only changes; text is shown quoted)") {
		t.Fatalf("whitespace-only storage diff unchanged title: code=%d err=%s out=\n%s", code, errOut, out)
	}

	// 3. wiki page update --format md --yes happy path asserts PUT body storage.
	ws.pageStorage = `<p>Current body.</p>`
	editMD := filepath.Join(tmp, "edit.md")
	_ = os.WriteFile(editMD, []byte("# Updated\n\nWith **bold** text.\n"), 0o600)
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", editMD, "--format", "md", "--yes")
	if code != 0 || len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodPut {
		t.Fatalf("md update --yes: code=%d err=%s mutations=%+v", code, errOut, ws.mutations)
	}
	var putBody map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &putBody); err != nil {
		t.Fatalf("unmarshal PUT body: %v", err)
	}
	storageVal := putBody["body"].(map[string]any)["storage"].(map[string]any)["value"].(string)
	if storageVal != "<h1>Updated</h1><p>With <strong>bold</strong> text.</p>" {
		t.Fatalf("unexpected PUT storage body: %q", storageVal)
	}
}

func TestWikiPageWriteSafetyChecksAndEdgeCases(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Non-page content ID (comment 9001) rejected by wiki page delete -> exit 2, no DELETE.
	ws.mutations = nil
	code, _, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "delete", "9001", "--yes")
	if code != output.ExitUsage || !strings.Contains(errOut, "expected page") || len(ws.mutations) != 0 {
		t.Fatalf("page delete on comment: code=%d mutations=%d err=%s", code, len(ws.mutations), errOut)
	}

	// 2. Move into own subtree rejected before preview for every position.
	for _, pos := range []string{"append", "above", "below"} {
		ws.mutations = nil
		code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "150", "--position", pos)
		if code != output.ExitUsage || !strings.Contains(errOut, "own subtree") || len(ws.mutations) != 0 {
			t.Fatalf("move into subtree (%s): code=%d mutations=%d err=%s", pos, code, len(ws.mutations), errOut)
		}
	}

	// 3. Duplicate upload filenames rejected before preview (with and without --replace).
	d1 := filepath.Join(tmp, "dir1")
	d2 := filepath.Join(tmp, "dir2")
	_ = os.MkdirAll(d1, 0o700)
	_ = os.MkdirAll(d2, 0o700)
	f1 := filepath.Join(d1, "report.pdf")
	f2 := filepath.Join(d2, "report.pdf")
	_ = os.WriteFile(f1, []byte("a"), 0o600)
	_ = os.WriteFile(f2, []byte("b"), 0o600)
	for _, extra := range [][]string{{}, {"--replace"}} {
		args := append([]string{"wiki", "attachment", "upload", "100", f1, f2}, extra...)
		ws.mutations = nil
		code, _, errOut = runCLI(t, cfgPath, tmp, "", env, args...)
		if code != output.ExitUsage || !strings.Contains(errOut, "duplicate") || len(ws.mutations) != 0 {
			t.Fatalf("duplicate upload %v: code=%d mutations=%d err=%s", extra, code, len(ws.mutations), errOut)
		}
	}

	// 4. wiki page create --json preview includes raw body in changes.body.
	mdFile := filepath.Join(tmp, "create.md")
	rawMD := "# Hello\n\nPreview body.\n"
	_ = os.WriteFile(mdFile, []byte(rawMD), 0o600)
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "create", "--space", "DEV", "--title", "Fresh", "--body-file", mdFile, "--json")
	if code != output.ExitPreview {
		t.Fatalf("create JSON preview: code=%d err=%s", code, errOut)
	}
	var createEnv map[string]any
	if err := json.Unmarshal([]byte(out), &createEnv); err != nil {
		t.Fatalf("unmarshal create preview: %v", err)
	}
	if gotBody := createEnv["data"].(map[string]any)["changes"].(map[string]any)["body"]; gotBody != rawMD {
		t.Fatalf("create preview changes.body = %#v, want %q", gotBody, rawMD)
	}

	// 5. wiki page restore to identical version -> No changes., exit 0, no PUT.
	ws.histVersion2Title = ws.pageTitle
	ws.histVersion2Storage = ws.pageStorage
	ws.mutations = nil
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2", "--yes")
	if code != 0 || !strings.Contains(out, "No changes.") || len(ws.mutations) != 0 {
		t.Fatalf("restore identical text: code=%d mutations=%d out=%q err=%q", code, len(ws.mutations), out, errOut)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2", "--json")
	if code != 0 || !strings.Contains(out, `"changed":false`) || len(ws.mutations) != 0 {
		t.Fatalf("restore identical json: code=%d mutations=%d out=%q err=%q", code, len(ws.mutations), out, errOut)
	}

	// 6. Partial children count appends '+' on wiki page delete.
	ws.pageChildrenCnt = 25
	ws.pageChildrenPartial = true
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "delete", "100")
	if code != output.ExitPermission || !strings.Contains(errOut, "25+ child page(s)") {
		t.Fatalf("partial children delete: code=%d err=%s", code, errOut)
	}
	ws.pageChildrenCnt = 0
	ws.pageChildrenPartial = false

	// 7. Comment delete with empty container ID refuses when --page is specified.
	ws.commentContainerEmpty = true
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "delete", "9001", "--page", "100", "--yes")
	if code != output.ExitPermission || !strings.Contains(errOut, "cannot verify that comment 9001 belongs to page 100") || len(ws.mutations) != 0 {
		t.Fatalf("empty container comment delete: code=%d mutations=%d err=%s", code, len(ws.mutations), errOut)
	}
	ws.commentContainerEmpty = false

	// 8. Comment delete of another user's comment -> exit 5, no DELETE.
	ws.commentAuthorUser = "someoneelse"
	ws.commentAuthorKey = "uk-777"
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "delete", "9001", "--page", "100", "--yes")
	if code != output.ExitPermission || len(ws.mutations) != 0 {
		t.Fatalf("foreign comment delete: code=%d mutations=%d err=%s", code, len(ws.mutations), errOut)
	}
	ws.commentAuthorUser = "ipetrov"
	ws.commentAuthorKey = "uk-100"

	// 9. Invalid UTF-8 Markdown rejected before conversion in page create, page update, and comment add.
	badMD := filepath.Join(tmp, "cp1251.md")
	_ = os.WriteFile(badMD, []byte{0xcf, 0xf0, 0xe8, 0xe2, 0xe5, 0xf2}, 0o600)
	for _, args := range [][]string{
		{"wiki", "page", "create", "--space", "DEV", "--title", "BadUTF8", "--body-file", badMD},
		{"wiki", "page", "update", "100", "--base-version", "5", "--body-file", badMD},
		{"wiki", "comment", "add", "100", "--body-file", badMD},
	} {
		ws.mutations = nil
		code, _, errOut = runCLI(t, cfgPath, tmp, "", env, args...)
		if code != output.ExitUsage || !strings.Contains(errOut, "UTF-8") || len(ws.mutations) != 0 {
			t.Fatalf("invalid UTF-8 %v: code=%d mutations=%d err=%s", args, code, len(ws.mutations), errOut)
		}
	}

	// 10. Read-only instance blocks wiki writes with exit 5 before any HTTP request.
	roCfg := writeWikiTestConfig(t, ws.srv.URL, true, "tok")
	ws.mu.Lock()
	reqBefore := ws.requests
	ws.mu.Unlock()
	code, _, errOut = runCLI(t, roCfg, tmp, "", env, "wiki", "comment", "add", "100", "--body", "hi", "--yes")
	ws.mu.Lock()
	reqAfter := ws.requests
	ws.mu.Unlock()
	if code != output.ExitPermission || reqAfter != reqBefore {
		t.Fatalf("read_only wiki write: code=%d requests=%d->%d err=%s", code, reqBefore, reqAfter, errOut)
	}

	// 11. Partial upload: two files, second fails -> exit 8 with per-file table.
	up1 := filepath.Join(tmp, "one.txt")
	up2 := filepath.Join(tmp, "two.txt")
	_ = os.WriteFile(up1, []byte("111"), 0o600)
	_ = os.WriteFile(up2, []byte("222"), 0o600)
	ws.mu.Lock()
	ws.uploadCalls = 0
	ws.failUploadOnCall = 2
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "attachment", "upload", "100", up1, up2, "--yes")
	if code != output.ExitPartial || !strings.Contains(out, "uploaded") || !strings.Contains(out, "failed") || !strings.Contains(out, "two.txt") {
		t.Fatalf("partial upload: code=%d err=%s out=\n%s", code, errOut, out)
	}

	// 12. wiki page get text and JSON for a non-editable page (and editable page omitting diff).
	ws.mu.Lock()
	ws.pageStorage = `<p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">DONE</ac:parameter></ac:structured-macro></p>`
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "get", "100")
	if code != 0 || !strings.Contains(out, "Markdown editable: no (") || !strings.Contains(out, "status macro") ||
		!strings.Contains(out, "; first diff at ") || !strings.Contains(out, ": before ") || !strings.Contains(out, " | after ") {
		t.Fatalf("wiki page get non-editable text: code=%d err=%s out=\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "get", "100", "--json")
	if code != 0 {
		t.Fatalf("wiki page get non-editable json: code=%d err=%s", code, errOut)
	}
	var getEnv map[string]any
	if err := json.Unmarshal([]byte(out), &getEnv); err != nil {
		t.Fatalf("unmarshal get JSON: %v", err)
	}
	getData := getEnv["data"].(map[string]any)
	if getData["markdown_editable"] != false {
		t.Fatalf("expected markdown_editable=false, got %#v", getData["markdown_editable"])
	}
	reasons, ok := getData["markdown_editable_reasons"].([]any)
	if !ok || len(reasons) == 0 {
		t.Fatalf("expected non-empty markdown_editable_reasons, got %#v", getData["markdown_editable_reasons"])
	}
	diffObj, ok := getData["markdown_editable_diff"].(map[string]any)
	if !ok {
		t.Fatalf("expected markdown_editable_diff object in JSON, got %#v", getData["markdown_editable_diff"])
	}
	diffLoc, _ := diffObj["location"].(string)
	diffBefore, _ := diffObj["before"].(string)
	diffAfter, _ := diffObj["after"].(string)
	if diffLoc == "" || diffBefore == "" || diffAfter == "" || diffBefore == diffAfter {
		t.Fatalf("invalid markdown_editable_diff: %#v", diffObj)
	}

	ws.mu.Lock()
	ws.pageStorage = `<p>Editable plain body.</p>`
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "get", "100", "--json")
	if code != 0 {
		t.Fatalf("wiki page get editable json: code=%d err=%s", code, errOut)
	}
	var editableEnv map[string]any
	if err := json.Unmarshal([]byte(out), &editableEnv); err != nil {
		t.Fatalf("unmarshal editable get JSON: %v", err)
	}
	editableData := editableEnv["data"].(map[string]any)
	if editableData["markdown_editable"] != true {
		t.Fatalf("expected markdown_editable=true, got %#v", editableData["markdown_editable"])
	}
	if _, hasDiff := editableData["markdown_editable_diff"]; hasDiff {
		t.Fatalf("editable page must omit markdown_editable_diff, got %#v", editableData["markdown_editable_diff"])
	}

	// 13. Deeply nested Markdown exits 2 with markdown_too_deep (not invalid_storage_xhtml).
	deepMD := filepath.Join(tmp, "deep.md")
	_ = os.WriteFile(deepMD, []byte(strings.Repeat(">", 200)+"0\n"), 0o600)
	ws.mutations = nil
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "create", "--space", "DEV", "--title", "Deep", "--body-file", deepMD, "--format", "md", "--json")
	if code != output.ExitUsage || len(ws.mutations) != 0 {
		t.Fatalf("deep markdown create: code=%d mutations=%d out=%s err=%s", code, len(ws.mutations), out, errOut)
	}
	var deepEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &deepEnv); err != nil {
		t.Fatalf("unmarshal deep markdown JSON error: %v\nstderr=%s\nstdout=%s", err, errOut, out)
	}
	errObj := deepEnv["error"].(map[string]any)
	if errObj["code"] != "markdown_too_deep" {
		t.Fatalf("deep markdown error.code = %#v, want markdown_too_deep", errObj["code"])
	}

	// 14. Unsafe URL scheme in Markdown exits 2 with unsafe_url and sends no POST.
	unsafeMD := filepath.Join(tmp, "unsafe.md")
	_ = os.WriteFile(unsafeMD, []byte("Click [here](javascript:alert(1))\n"), 0o600)
	ws.mutations = nil
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "create", "--space", "DEV", "--title", "Unsafe", "--body-file", unsafeMD, "--format", "md", "--yes", "--json")
	if code != output.ExitUsage || len(ws.mutations) != 0 {
		t.Fatalf("unsafe url create: code=%d mutations=%d out=%s err=%s", code, len(ws.mutations), out, errOut)
	}
	var unsafeEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &unsafeEnv); err != nil {
		t.Fatalf("unmarshal unsafe url JSON error: %v\nstderr=%s\nstdout=%s", err, errOut, out)
	}
	unsafeErrObj := unsafeEnv["error"].(map[string]any)
	if unsafeErrObj["code"] != "unsafe_url" {
		t.Fatalf("unsafe url error.code = %#v, want unsafe_url", unsafeErrObj["code"])
	}

	// 15. Malformed storage XHTML (<p><b>x</p>) rejected strictly with invalid_storage_xhtml before any PUT.
	malformedXML := filepath.Join(tmp, "malformed.xml")
	_ = os.WriteFile(malformedXML, []byte("<p><b>x</p>"), 0o600)
	ws.mutations = nil
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", malformedXML, "--format", "storage", "--yes", "--json")
	if code != output.ExitUsage || len(ws.mutations) != 0 {
		t.Fatalf("malformed storage update: code=%d mutations=%d out=%s err=%s", code, len(ws.mutations), out, errOut)
	}
	var badXMLEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &badXMLEnv); err != nil {
		t.Fatalf("unmarshal malformed storage JSON error: %v\nstderr=%s\nstdout=%s", err, errOut, out)
	}
	badXMLErrObj := badXMLEnv["error"].(map[string]any)
	if badXMLErrObj["code"] != "invalid_storage_xhtml" {
		t.Fatalf("malformed storage error.code = %#v, want invalid_storage_xhtml", badXMLErrObj["code"])
	}
}

func TestWikiPageMoveSameParentUnconfirmedReporting(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{"XDG_STATE_HOME": stateDir}

	const wantWarn = "page is already under this parent: the move can be requested but its new position among siblings cannot be confirmed"
	const wantNote = "Note: the page was already under this parent, so its new position could not be confirmed; check the order in the browser."

	// 1. Sibling reorder under same parent: preview warns (text and JSON).
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "101", "--position", "below")
	if code != output.ExitPreview || !strings.Contains(out, wantWarn) {
		t.Fatalf("same-parent preview text: code=%d err=%s out=\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "101", "--position", "below", "--json")
	if code != output.ExitPreview || !strings.Contains(out, wantWarn) {
		t.Fatalf("same-parent preview json: code=%d err=%s out=\n%s", code, errOut, out)
	}

	// 2. Sibling reorder with --yes: text prints note; JSON + journal report move_confirmed: false.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "101", "--position", "below", "--yes")
	if code != 0 || !strings.Contains(out, "Moved page 100") || !strings.Contains(out, wantNote) {
		t.Fatalf("same-parent --yes text: code=%d err=%s out=\n%s", code, errOut, out)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "101", "--position", "below", "--yes", "--json")
	if code != 0 {
		t.Fatalf("same-parent --yes json: code=%d err=%s out=\n%s", code, errOut, out)
	}
	var sibEnv map[string]any
	if err := json.Unmarshal([]byte(out), &sibEnv); err != nil {
		t.Fatalf("unmarshal sibling move json: %v\n%s", err, out)
	}
	sibResult := sibEnv["data"].(map[string]any)["result"].(map[string]any)
	if sibResult["move_confirmed"] != false {
		t.Fatalf("sibling move result.move_confirmed = %#v, want false", sibResult["move_confirmed"])
	}

	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawJournal)), "\n")
	var lastEntry map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &lastEntry); err != nil {
		t.Fatalf("unmarshal journal entry: %v", err)
	}
	details := lastEntry["details"].(map[string]any)
	if details["move_confirmed"] != false {
		t.Fatalf("sibling move journal details.move_confirmed = %#v, want false", details["move_confirmed"])
	}

	// 3. Move to a different parent: no warning, JSON result + journal report move_confirmed: true.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "200", "--json")
	if code != output.ExitPreview || strings.Contains(out, wantWarn) {
		t.Fatalf("different-parent preview json: code=%d err=%s out=\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "200", "--yes", "--json")
	if code != 0 {
		t.Fatalf("different-parent --yes json: code=%d err=%s out=\n%s", code, errOut, out)
	}
	var diffEnv map[string]any
	if err := json.Unmarshal([]byte(out), &diffEnv); err != nil {
		t.Fatalf("unmarshal different-parent move json: %v\n%s", err, out)
	}
	diffResult := diffEnv["data"].(map[string]any)["result"].(map[string]any)
	if diffResult["move_confirmed"] != true {
		t.Fatalf("different-parent move result.move_confirmed = %#v, want true", diffResult["move_confirmed"])
	}
	rawJournal, err = os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("re-read journal: %v", err)
	}
	lines = strings.Split(strings.TrimSpace(string(rawJournal)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &lastEntry); err != nil {
		t.Fatalf("unmarshal journal entry 2: %v", err)
	}
	details = lastEntry["details"].(map[string]any)
	if details["move_confirmed"] != true {
		t.Fatalf("different-parent move journal details.move_confirmed = %#v, want true", details["move_confirmed"])
	}
}

func TestWikiStorageWhitespaceOnlyDiffQuotedPreview(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	const wantNotice = "(whitespace-only changes; text is shown quoted)"

	// 1. wiki page update --format storage removing only the space between <b>A</b> and <i>B</i>.
	ws.pageStorage = `<p><b>A</b> <i>B</i></p>`
	noSpaceFile := filepath.Join(tmp, "nospace.xml")
	_ = os.WriteFile(noSpaceFile, []byte(`<p><b>A</b><i>B</i></p>`), 0o600)

	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", noSpaceFile, "--format", "storage")
	if code != output.ExitPreview || !strings.Contains(out, wantNotice) || !strings.Contains(out, `-  " "`) {
		t.Fatalf("update whitespace-only text preview: code=%d err=%s out=\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", noSpaceFile, "--format", "storage", "--json")
	if code != output.ExitPreview {
		t.Fatalf("update whitespace-only json preview: code=%d err=%s", code, errOut)
	}
	var updEnv map[string]any
	if err := json.Unmarshal([]byte(out), &updEnv); err != nil {
		t.Fatalf("unmarshal update preview json: %v\n%s", err, out)
	}
	updChanges := updEnv["data"].(map[string]any)["changes"].(map[string]any)
	if diffStr, _ := updChanges["diff"].(string); !strings.Contains(diffStr, `-  " "`) {
		t.Fatalf("expected quoted diff in update JSON preview, got %#v", updChanges)
	}
	if rem, _ := updChanges["removed_lines"].(float64); rem < 1 {
		t.Fatalf("expected removed_lines >= 1 in update JSON preview, got %#v", updChanges)
	}

	// 2. wiki page restore when historical body differs only by inline whitespace.
	ws.pageStorage = `<p><b>A</b><i>B</i></p>`
	ws.histVersion2Title = ws.pageTitle
	ws.histVersion2Storage = `<p><b>A</b> <i>B</i></p>`

	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2")
	if code != output.ExitPreview || !strings.Contains(out, wantNotice) || !strings.Contains(out, `+  " "`) {
		t.Fatalf("restore whitespace-only text preview: code=%d err=%s out=\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2", "--json")
	if code != output.ExitPreview {
		t.Fatalf("restore whitespace-only json preview: code=%d err=%s", code, errOut)
	}
	var rstEnv map[string]any
	if err := json.Unmarshal([]byte(out), &rstEnv); err != nil {
		t.Fatalf("unmarshal restore preview json: %v\n%s", err, out)
	}
	rstChanges := rstEnv["data"].(map[string]any)["changes"].(map[string]any)
	if diffStr, _ := rstChanges["diff"].(string); !strings.Contains(diffStr, `+  " "`) {
		t.Fatalf("expected quoted diff in restore JSON preview, got %#v", rstChanges)
	}
	if add, _ := rstChanges["added_lines"].(float64); add < 1 {
		t.Fatalf("expected added_lines >= 1 in restore JSON preview, got %#v", rstChanges)
	}
}

func TestWikiPageRestoreDuplicateTitleCheck(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Historical title ("Old Architecture") collides case-insensitively with another page -> exit 6, duplicate_title, no PUT.
	ws.dupTitleInSpace = "old architecture"
	ws.dupIDInSpace = "888"
	ws.mutations = nil
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2", "--yes", "--json")
	if code != output.ExitConflict || len(ws.mutations) != 0 {
		t.Fatalf("duplicate restore: code=%d mutations=%d out=%s err=%s", code, len(ws.mutations), out, errOut)
	}
	var errEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
		t.Fatalf("unmarshal duplicate restore JSON error: %v\nstderr=%s", err, errOut)
	}
	if errObj := errEnv["error"].(map[string]any); errObj["code"] != "duplicate_title" {
		t.Fatalf("duplicate restore error.code = %#v, want duplicate_title", errObj["code"])
	}

	// 2. With --allow-duplicate-title --yes -> PUT sent.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2", "--allow-duplicate-title", "--yes")
	if code != 0 || len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodPut {
		t.Fatalf("restore with --allow-duplicate-title: code=%d err=%s mutations=%+v", code, errOut, ws.mutations)
	}

	// 3. Restoring a version with the same title as current does not invoke the duplicate check.
	ws.histVersion2Title = ws.pageTitle
	ws.histVersion2Storage = "<p>Different historical body.</p>"
	ws.mu.Lock()
	ws.dupCheckCalls = 0
	ws.mutations = nil
	ws.mu.Unlock()
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "restore", "100", "--version", "2", "--yes")
	ws.mu.Lock()
	dupCalls := ws.dupCheckCalls
	ws.mu.Unlock()
	if code != 0 || dupCalls != 0 {
		t.Fatalf("same-title restore: code=%d dupCheckCalls=%d err=%s", code, dupCalls, errOut)
	}
}

func TestWikiCommentDeleteRefusesCommentWithReplies(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	// 1. Own comment with 1 reply -> exit 5, comment_has_replies, no DELETE.
	ws.commentRepliesCount = 1
	ws.commentRepliesPartial = false
	ws.mutations = nil
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "delete", "9001", "--page", "100", "--yes", "--json")
	if code != output.ExitPermission || len(ws.mutations) != 0 {
		t.Fatalf("comment with replies delete: code=%d mutations=%d out=%s err=%s", code, len(ws.mutations), out, errOut)
	}
	var errEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
		t.Fatalf("unmarshal comment_has_replies error: %v\nstderr=%s", err, errOut)
	}
	errObj := errEnv["error"].(map[string]any)
	if errObj["code"] != "comment_has_replies" || !strings.Contains(errObj["message"].(string), "1 reply(ies)") {
		t.Fatalf("unexpected comment_has_replies error: %#v", errObj)
	}

	// 2. Partial reply count appends '+'.
	ws.commentRepliesCount = 25
	ws.commentRepliesPartial = true
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "delete", "9001", "--page", "100", "--yes")
	if code != output.ExitPermission || !strings.Contains(errOut, "25+ reply(ies)") || len(ws.mutations) != 0 {
		t.Fatalf("comment with partial replies: code=%d mutations=%d err=%s", code, len(ws.mutations), errOut)
	}

	// 3. Own comment with 0 replies -> deletes cleanly.
	ws.commentRepliesCount = 0
	ws.commentRepliesPartial = false
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "delete", "9001", "--page", "100", "--yes")
	if code != 0 || len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodDelete {
		t.Fatalf("comment without replies delete: code=%d err=%s mutations=%+v", code, errOut, ws.mutations)
	}
}

func TestWikiCommentAddInfersFormatFromBodyFileExtension(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": filepath.Join(tmp, "state")}

	extractPostedStorage := func(t *testing.T) string {
		t.Helper()
		if len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodPost {
			t.Fatalf("expected 1 POST mutation, got %+v", ws.mutations)
		}
		var reqBody map[string]any
		if err := json.Unmarshal([]byte(ws.mutations[0].Body), &reqBody); err != nil {
			t.Fatalf("unmarshal POST body: %v", err)
		}
		return reqBody["body"].(map[string]any)["storage"].(map[string]any)["value"].(string)
	}

	// 1. --body-file reply.xml infers storage: preview shows Body (storage) and --yes posts unchanged.
	xmlStorage := `<p>Hi <strong>there</strong></p>`
	xmlFile := filepath.Join(tmp, "reply.xml")
	_ = os.WriteFile(xmlFile, []byte(xmlStorage), 0o600)

	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "add", "100", "--body-file", xmlFile)
	if code != output.ExitPreview || !strings.Contains(out, "Body (storage") {
		t.Fatalf("reply.xml preview: code=%d err=%s out=\n%s", code, errOut, out)
	}
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "add", "100", "--body-file", xmlFile, "--yes")
	if code != 0 {
		t.Fatalf("reply.xml --yes: code=%d err=%s", code, errOut)
	}
	if got := extractPostedStorage(t); got != xmlStorage {
		t.Fatalf("reply.xml posted storage = %q, want %q", got, xmlStorage)
	}

	// 2. --body-file reply.xml --format md overrides extension and escapes HTML as Markdown.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "add", "100", "--body-file", xmlFile, "--format", "md", "--yes")
	if code != 0 {
		t.Fatalf("reply.xml --format md --yes: code=%d err=%s", code, errOut)
	}
	if got := extractPostedStorage(t); !strings.Contains(got, "&lt;p&gt;Hi &lt;strong&gt;there&lt;/strong&gt;&lt;/p&gt;") {
		t.Fatalf("reply.xml --format md posted storage = %q, want escaped HTML", got)
	}

	// 3. --body and --body-file with unknown extension (.txt) default to md.
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "add", "100", "--body", "Hello **inline**", "--yes")
	if code != 0 {
		t.Fatalf("--body --yes: code=%d err=%s", code, errOut)
	}
	if got := extractPostedStorage(t); got != "<p>Hello <strong>inline</strong></p>" {
		t.Fatalf("--body posted storage = %q, want Markdown conversion", got)
	}

	txtFile := filepath.Join(tmp, "reply.txt")
	_ = os.WriteFile(txtFile, []byte("Hello **txt**"), 0o600)
	ws.mutations = nil
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "add", "100", "--body-file", txtFile, "--yes")
	if code != 0 {
		t.Fatalf("reply.txt --yes: code=%d err=%s", code, errOut)
	}
	if got := extractPostedStorage(t); got != "<p>Hello <strong>txt</strong></p>" {
		t.Fatalf("reply.txt posted storage = %q, want Markdown conversion", got)
	}

	// 4. Invalid XHTML in reply.xml exits 2 with invalid_storage_xhtml and sends no POST.
	badXMLFile := filepath.Join(tmp, "bad_reply.xml")
	_ = os.WriteFile(badXMLFile, []byte("<p><b>unclosed</p>"), 0o600)
	ws.mutations = nil
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "comment", "add", "100", "--body-file", badXMLFile, "--yes", "--json")
	if code != output.ExitUsage || len(ws.mutations) != 0 {
		t.Fatalf("bad_reply.xml: code=%d mutations=%d out=%s err=%s", code, len(ws.mutations), out, errOut)
	}
	var errEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
		t.Fatalf("unmarshal bad_reply.xml JSON error: %v\nstderr=%s", err, errOut)
	}
	if errObj := errEnv["error"].(map[string]any); errObj["code"] != "invalid_storage_xhtml" {
		t.Fatalf("bad_reply.xml error.code = %#v, want invalid_storage_xhtml", errObj["code"])
	}
}

func TestWikiPageUpdateDiagnosticsAndReplaceBody(t *testing.T) {
	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, "tok")
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{"XDG_STATE_HOME": stateDir}

	mdFile := filepath.Join(tmp, "replacement.md")
	_ = os.WriteFile(mdFile, []byte("# Replaced\n\nNew body content.\n"), 0o600)
	xmlFile := filepath.Join(tmp, "body.xml")
	_ = os.WriteFile(xmlFile, []byte("<p>Storage body.</p>"), 0o600)

	// 1. Non-editable page update without --replace-body: exit 6 with first diff, dual hint, and JSON error.details.
	ws.mu.Lock()
	ws.pageStorage = `<h2>Overview</h2><p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">DONE</ac:parameter></ac:structured-macro></p>`
	ws.mutations = nil
	ws.mu.Unlock()

	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile)
	if code != output.ExitConflict || len(ws.mutations) != 0 {
		t.Fatalf("non-editable text update: code=%d mutations=%d out=%q err=%q", code, len(ws.mutations), out, errOut)
	}
	if !strings.Contains(errOut, "error: page 100 cannot be edited via Markdown without data loss (") ||
		!strings.Contains(errOut, "first diff at ") ||
		!strings.Contains(errOut, ": before ") ||
		!strings.Contains(errOut, " | after ") {
		t.Fatalf("non-editable text update missing first diff diagnostics:\n%s", errOut)
	}
	if !strings.Contains(errOut, "hint:") ||
		!strings.Contains(errOut, "--format storage -o page.xml") ||
		!strings.Contains(errOut, "--replace-body") {
		t.Fatalf("non-editable text update hint missing storage or --replace-body guidance:\n%s", errOut)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--json")
	if code != output.ExitConflict || out != "" {
		t.Fatalf("non-editable json update: code=%d out=%q err=%q", code, out, errOut)
	}
	var conflictEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &conflictEnv); err != nil {
		t.Fatalf("unmarshal non-editable JSON error: %v\n%s", err, errOut)
	}
	errObj := conflictEnv["error"].(map[string]any)
	if errObj["code"] != "not_markdown_editable" {
		t.Fatalf("error.code = %#v, want not_markdown_editable", errObj["code"])
	}
	details, ok := errObj["details"].(map[string]any)
	if !ok {
		t.Fatalf("expected error.details object, got %#v", errObj["details"])
	}
	reasons, ok := details["reasons"].([]any)
	if !ok || len(reasons) == 0 {
		t.Fatalf("expected non-empty error.details.reasons, got %#v", details["reasons"])
	}
	firstDiff, ok := details["first_diff"].(map[string]any)
	if !ok {
		t.Fatalf("expected error.details.first_diff object, got %#v", details["first_diff"])
	}
	loc, _ := firstDiff["location"].(string)
	before, _ := firstDiff["before"].(string)
	after, _ := firstDiff["after"].(string)
	if loc == "" || before == "" || after == "" || before == after {
		t.Fatalf("invalid error.details.first_diff: %#v", firstDiff)
	}

	// 2. --replace-body with --format storage (explicit and inferred) exits 2 (invalid_flag_combination) before any HTTP request.
	ws.mu.Lock()
	reqBefore := ws.requests
	ws.mu.Unlock()
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", xmlFile, "--format", "storage", "--replace-body", "--json")
	ws.mu.Lock()
	reqAfter := ws.requests
	ws.mu.Unlock()
	if code != output.ExitUsage || reqAfter != reqBefore {
		t.Fatalf("--replace-body --format storage: code=%d requests=%d->%d err=%s", code, reqBefore, reqAfter, errOut)
	}
	var badFlagEnv map[string]any
	if err := json.Unmarshal([]byte(errOut), &badFlagEnv); err != nil {
		t.Fatalf("unmarshal invalid_flag_combination JSON: %v\n%s", err, errOut)
	}
	if badFlagEnv["error"].(map[string]any)["code"] != "invalid_flag_combination" {
		t.Fatalf("error.code = %#v, want invalid_flag_combination", badFlagEnv["error"].(map[string]any)["code"])
	}
	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", xmlFile, "--replace-body")
	ws.mu.Lock()
	reqAfterInferred := ws.requests
	ws.mu.Unlock()
	if code != output.ExitUsage || reqAfterInferred != reqBefore {
		t.Fatalf("--replace-body inferred storage: code=%d requests=%d->%d err=%s", code, reqBefore, reqAfterInferred, errOut)
	}
	if !strings.Contains(errOut, "--replace-body can only be used with --format md") {
		t.Fatalf("--replace-body inferred storage stderr = %q, want substring %q", errOut, "--replace-body can only be used with --format md")
	}

	// 3. --replace-body with --format md on page with toc macro + colgroup (preview without --yes).
	const lossyPage = `<p><ac:structured-macro ac:name="toc"/></p><table><colgroup><col/></colgroup><tbody><tr><th><p>A</p></th></tr><tr><td><p>1</p></td></tr></tbody></table>`
	const wantReplaceWarn = "--replace-body skips Markdown round-trip verification and overwrites the entire page body"
	const wantTocWarn = `will remove macro "toc" (1)`
	const wantColgroupWarn = "will remove table column widths (colgroup) (1)"

	ws.mu.Lock()
	ws.pageStorage = lossyPage
	ws.mutations = nil
	ws.mu.Unlock()

	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--format", "md", "--replace-body")
	if code != output.ExitPreview || len(ws.mutations) != 0 {
		t.Fatalf("--replace-body text preview: code=%d mutations=%d err=%s out=\n%s", code, len(ws.mutations), errOut, out)
	}
	if !strings.Contains(out, "--- current (storage)") || !strings.Contains(out, "+++ new (storage)") || strings.Contains(out, "--- current (md)") {
		t.Fatalf("--replace-body text preview must show canonical storage diff, not Markdown diff:\n%s", out)
	}
	if !strings.Contains(out, "Warnings:\n") ||
		!strings.Contains(out, wantReplaceWarn) ||
		!strings.Contains(out, wantTocWarn) ||
		!strings.Contains(out, wantColgroupWarn) {
		t.Fatalf("--replace-body text preview missing expected warnings:\n%s", out)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--format", "md", "--replace-body", "--json")
	if code != output.ExitPreview || len(ws.mutations) != 0 {
		t.Fatalf("--replace-body json preview: code=%d mutations=%d err=%s out=\n%s", code, len(ws.mutations), errOut, out)
	}
	var prevEnv map[string]any
	if err := json.Unmarshal([]byte(out), &prevEnv); err != nil {
		t.Fatalf("unmarshal --replace-body preview JSON: %v\n%s", err, out)
	}
	prevData := prevEnv["data"].(map[string]any)
	prevChanges := prevData["changes"].(map[string]any)
	if prevChanges["replace_body"] != true {
		t.Fatalf("preview changes.replace_body = %#v, want true", prevChanges["replace_body"])
	}
	diffStr, _ := prevChanges["diff"].(string)
	if !strings.Contains(diffStr, "--- current (storage)") || !strings.Contains(diffStr, "+++ new (storage)") || strings.Contains(diffStr, "--- current (md)") {
		t.Fatalf("preview JSON changes.diff must be canonical storage diff, got:\n%s", diffStr)
	}
	rawWarns, ok := prevData["warnings"].([]any)
	if !ok || len(rawWarns) < 3 {
		t.Fatalf("expected >= 3 preview warnings, got %#v", prevData["warnings"])
	}
	if rawWarns[0] != wantReplaceWarn {
		t.Fatalf("warnings[0] = %#v, want %q", rawWarns[0], wantReplaceWarn)
	}
	warnSet := map[string]bool{}
	for _, wv := range rawWarns {
		if s, ok := wv.(string); ok {
			warnSet[s] = true
		}
	}
	if !warnSet[wantTocWarn] || !warnSet[wantColgroupWarn] {
		t.Fatalf("preview warnings missing toc/colgroup entries: %#v", rawWarns)
	}

	// 4. --replace-body when current storage is unparseable still previews with fallback inspection warning.
	ws.mu.Lock()
	ws.pageStorage = `<p><unclosed`
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--replace-body", "--json")
	if code != output.ExitPreview {
		t.Fatalf("--replace-body malformed current storage preview: code=%d err=%s out=%s", code, errOut, out)
	}
	if !strings.Contains(out, "could not inspect current page storage for removed macros/elements") {
		t.Fatalf("expected DiffLostElements fallback warning in preview JSON, got:\n%s", out)
	}

	// 5. --replace-body safety invariants: stale --base-version -> exit 6; read_only -> exit 5; canonical no-op -> exit 0.
	ws.mu.Lock()
	ws.pageStorage = lossyPage
	ws.mutations = nil
	ws.mu.Unlock()

	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "4", "--body-file", mdFile, "--replace-body")
	if code != output.ExitConflict || len(ws.mutations) != 0 {
		t.Fatalf("--replace-body stale base-version: code=%d mutations=%d err=%s", code, len(ws.mutations), errOut)
	}

	roCfg := writeWikiTestConfig(t, ws.srv.URL, true, "tok")
	ws.mu.Lock()
	reqBefore = ws.requests
	ws.mu.Unlock()
	code, _, errOut = runCLI(t, roCfg, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--replace-body", "--yes")
	ws.mu.Lock()
	reqAfter = ws.requests
	ws.mu.Unlock()
	if code != output.ExitPermission || reqAfter != reqBefore {
		t.Fatalf("--replace-body read_only: code=%d requests=%d->%d err=%s", code, reqBefore, reqAfter, errOut)
	}

	ws.mu.Lock()
	ws.pageStorage = `<h1>Replaced</h1><p>New body content.</p>`
	ws.mutations = nil
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--replace-body", "--yes")
	if code != 0 || !strings.Contains(out, "No changes.") || len(ws.mutations) != 0 {
		t.Fatalf("--replace-body no-op: code=%d mutations=%d out=%q err=%q", code, len(ws.mutations), out, errOut)
	}

	// Normal (non---replace-body) JSON preview omits replace_body key.
	diffMD := filepath.Join(tmp, "diff.md")
	_ = os.WriteFile(diffMD, []byte("# Replaced\n\nDifferent text.\n"), 0o600)
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", diffMD, "--json")
	if code != output.ExitPreview {
		t.Fatalf("normal preview json: code=%d err=%s", code, errOut)
	}
	var normEnv map[string]any
	if err := json.Unmarshal([]byte(out), &normEnv); err != nil {
		t.Fatalf("unmarshal normal preview JSON: %v", err)
	}
	if _, hasRB := normEnv["data"].(map[string]any)["changes"].(map[string]any)["replace_body"]; hasRB {
		t.Fatalf("normal preview must omit replace_body key, got %#v", normEnv["data"])
	}

	// 6. --replace-body --yes sends PUT with converted storage, exits 0, and journals replace_body:true without body content.
	const bodyMarker = "REPLACE_BODY_NO_JOURNAL_MARKER_9123"
	applyMD := filepath.Join(tmp, "apply.md")
	_ = os.WriteFile(applyMD, []byte("# Fresh\n\n"+bodyMarker+"\n"), 0o600)
	ws.mu.Lock()
	ws.pageStorage = lossyPage
	ws.mutations = nil
	ws.mu.Unlock()

	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "5", "--body-file", applyMD, "--format", "md", "--replace-body", "--yes")
	if code != 0 || len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodPut {
		t.Fatalf("--replace-body --yes: code=%d err=%s out=%s mutations=%+v", code, errOut, out, ws.mutations)
	}
	var putBody map[string]any
	if err := json.Unmarshal([]byte(ws.mutations[0].Body), &putBody); err != nil {
		t.Fatalf("unmarshal PUT body: %v", err)
	}
	gotStorage := putBody["body"].(map[string]any)["storage"].(map[string]any)["value"].(string)
	wantStorage := "<h1>Fresh</h1><p>" + bodyMarker + "</p>"
	if gotStorage != wantStorage {
		t.Fatalf("PUT storage = %q, want %q", gotStorage, wantStorage)
	}

	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	jText := string(rawJournal)
	if strings.Contains(jText, bodyMarker) {
		t.Fatalf("body content leaked into journal.jsonl:\n%s", jText)
	}
	lines := strings.Split(strings.TrimSpace(jText), "\n")
	var lastEntry map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &lastEntry); err != nil {
		t.Fatalf("unmarshal journal entry: %v", err)
	}
	jDetails, ok := lastEntry["details"].(map[string]any)
	if !ok || jDetails["replace_body"] != true {
		t.Fatalf("journal details = %#v, want replace_body:true", lastEntry["details"])
	}

	// 7. Failed PUT with --replace-body --yes journals replace_body:true on the error entry without version_after or body content.
	const failBodyMarker = "FAILED_REPLACE_BODY_NO_JOURNAL_MARKER_7319"
	failMD := filepath.Join(tmp, "fail-replace.md")
	_ = os.WriteFile(failMD, []byte("# Broken\n\n"+failBodyMarker+"\n"), 0o600)
	ws.mu.Lock()
	ws.pageStorage = lossyPage
	ws.mutations = nil
	ws.failWriteStatus = http.StatusInternalServerError
	ws.mu.Unlock()
	defer func() {
		ws.mu.Lock()
		ws.failWriteStatus = 0
		ws.mu.Unlock()
	}()

	code, _, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "update", "100", "--base-version", "6", "--body-file", failMD, "--format", "md", "--replace-body", "--yes")
	if code == 0 || len(ws.mutations) != 1 || ws.mutations[0].Method != http.MethodPut {
		t.Fatalf("failed --replace-body --yes: code=%d err=%s mutations=%+v", code, errOut, ws.mutations)
	}
	rawJournal, err = os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal after failed PUT: %v", err)
	}
	jText = string(rawJournal)
	if strings.Contains(jText, failBodyMarker) {
		t.Fatalf("failed PUT body content leaked into journal.jsonl:\n%s", jText)
	}
	lines = strings.Split(strings.TrimSpace(jText), "\n")
	var failEntry map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &failEntry); err != nil {
		t.Fatalf("unmarshal failed PUT journal entry: %v", err)
	}
	if failEntry["result"] != "error" {
		t.Fatalf("failed PUT journal result = %#v, want error", failEntry["result"])
	}
	failDetails, ok := failEntry["details"].(map[string]any)
	if !ok {
		t.Fatalf("failed PUT journal missing details: %#v", failEntry)
	}
	if failDetails["replace_body"] != true || failDetails["page_id"] != "100" || failDetails["version_before"] != float64(6) || failDetails["minor"] != false {
		t.Fatalf("failed PUT journal details = %#v, want replace_body:true page_id:100 version_before:6 minor:false", failDetails)
	}
	if _, hasAfter := failDetails["version_after"]; hasAfter {
		t.Fatalf("failed PUT journal details must omit version_after, got %#v", failDetails)
	}
}
