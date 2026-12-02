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

type wikiWriteTestServer struct {
	srv             *httptest.Server
	mu              sync.Mutex
	failMutate      bool
	mutations       []recordedReq
	currentUser     string
	currentUserKey  string
	pageVersion     int
	pageTitle       string
	pageStorage     string
	pageChildrenCnt int
	dupTitleInSpace string
	dupIDInSpace    string
	movedToParent   string
	movedToSpace    string
	attExists       bool
	attDeleted      bool
}

func newWikiWriteTestServer(t *testing.T) *wikiWriteTestServer {
	t.Helper()
	ws := &wikiWriteTestServer{
		currentUser:    "ipetrov",
		currentUserKey: "uk-100",
		pageVersion:    5,
		pageTitle:      "Architecture",
		pageStorage:    "<p>Current body.</p>",
		attExists:      true,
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
				t.Errorf("UNEXPECTED WIKI MUTATION WITHOUT --yes: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		curUser := ws.currentUser
		curKey := ws.currentUserKey
		ver := ws.pageVersion
		title := ws.pageTitle
		storage := ws.pageStorage
		childrenCnt := ws.pageChildrenCnt
		dupTitle := ws.dupTitleInSpace
		dupID := ws.dupIDInSpace
		movedParent := ws.movedToParent
		movedSpace := ws.movedToSpace
		attExists := ws.attExists
		attDeleted := ws.attDeleted
		ws.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/user/current":
			_, _ = w.Write([]byte(`{"username":"` + curUser + `","userKey":"` + curKey + `","displayName":"Current User","type":"known"}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/experimental/content/100/version":
			_, _ = w.Write(mustReadTestdata(t, "confluence", "versions.json"))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/100":
			if r.URL.Query().Get("status") == "historical" && r.URL.Query().Get("version") == "2" {
				_, _ = w.Write([]byte(`{"id":"100","type":"page","status":"historical","title":"Old Architecture","space":{"key":"DEV","name":"Dev"},"version":{"number":2,"when":"2026-11-28T10:00:00Z","by":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"history":{"createdDate":"2026-11-20T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"body":{"storage":{"value":"<p>Version 2 body.</p>"}},"_links":{"webui":"/pages/viewpage.action?pageId=100"}}`))
				return
			}
			sp := "DEV"
			ancJSON := `[{"id":"50","title":"Root"}]`
			if movedParent != "" {
				sp = movedSpace
				ancJSON = `[{"id":"` + movedParent + `","title":"Target Parent"}]`
			}
			respObj := map[string]any{
				"id": "100", "type": "page", "status": "current", "title": title,
				"space":     map[string]any{"key": sp, "name": "Dev"},
				"version":   map[string]any{"number": ver, "when": "2026-11-30T10:00:00Z", "by": map[string]any{"username": "ipetrov", "userKey": "uk-100", "displayName": "Ivan Petrov"}},
				"history":   map[string]any{"createdDate": "2026-11-20T10:00:00Z", "createdBy": map[string]any{"username": "ipetrov", "userKey": "uk-100", "displayName": "Ivan Petrov"}},
				"ancestors": json.RawMessage(ancJSON),
				"metadata":  map[string]any{"labels": map[string]any{"results": []map[string]any{{"name": "ops"}}}},
				"children": map[string]any{
					"page":       map[string]any{"size": childrenCnt},
					"attachment": map[string]any{"size": 1},
				},
				"body":   map[string]any{"storage": map[string]any{"value": storage}},
				"_links": map[string]any{"webui": "/pages/viewpage.action?pageId=100"},
			}
			_ = json.NewEncoder(w).Encode(respObj)

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/200":
			_, _ = w.Write([]byte(`{"id":"200","type":"page","status":"current","title":"Target Parent","space":{"key":"TARGET","name":"Target"},"version":{"number":1,"when":"2026-11-20T10:00:00Z"},"history":{"createdDate":"2026-11-20T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"ancestors":[{"id":"10","title":"Space Home"}],"children":{"page":{"size":0},"attachment":{"size":0}},"body":{"storage":{"value":"<p>Parent</p>"}},"_links":{"webui":"/pages/viewpage.action?pageId=200"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/9001":
			_, _ = w.Write([]byte(`{"id":"9001","type":"comment","container":{"id":"100","type":"page"},"history":{"createdDate":"2026-11-30T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"body":{"storage":{"value":"<p>Comment text</p>"}}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content":
			_, _ = w.Write([]byte(`{"results":[]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/search":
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
			resp := map[string]any{
				"id": "100", "type": "page", "status": "current", "title": newTitle,
				"space":   map[string]any{"key": "DEV"},
				"version": map[string]any{"number": nextVer, "when": "2026-11-30T12:00:00Z"},
				"_links":  map[string]any{"webui": "/pages/viewpage.action?pageId=100"},
			}
			_ = json.NewEncoder(w).Encode(resp)

		case r.Method == http.MethodPost && r.URL.Path == "/pages/movepage.action":
			ws.mu.Lock()
			ws.movedToParent = "200"
			ws.movedToSpace = "TARGET"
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
				_, _ = w.Write([]byte(`{"results":[{"id":"att1","title":"existing.png","version":{"number":1,"when":"2026-11-30T10:00:00Z","by":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"history":{"createdDate":"2026-11-30T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-100","displayName":"Ivan Petrov"}},"extensions":{"mediaType":"image/png","fileSize":10}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/100/child/attachment":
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

	// 1. Versions read command.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "versions", "100")
	if code != 0 || !strings.Contains(out, "Updated diagram") {
		t.Fatalf("page versions: code=%d err=%s out=\n%s", code, errOut, out)
	}

	// 2. Move preview shows old -> new path; --yes confirms move.
	code, out, _ = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "200")
	if code != output.ExitPreview || !strings.Contains(out, "DEV › Root") || !strings.Contains(out, "TARGET › Space Home › Target Parent") {
		t.Fatalf("move preview: code=%d out=\n%s", code, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env, "wiki", "page", "move", "100", "--parent", "200", "--yes")
	if code != 0 || !strings.Contains(out, "Moved page 100") {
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
