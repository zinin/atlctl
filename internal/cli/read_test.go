package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func mustReadTestdata(t *testing.T, parts ...string) []byte {
	t.Helper()
	p := filepath.Join(append([]string{"..", "..", "testdata"}, parts...)...)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return b
}

func setupStage1TestEnv(t *testing.T, token string) (cfgPath string, jiraURL string, wikiURL string, cleanup func()) {
	t.Helper()
	jiraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/2/field":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "jira", "fields.json"))
		case "/rest/api/2/issue/PROJ-123":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "jira", "issue_full.json"))
		case "/rest/api/2/issue/PROJ-123/remotelink":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "jira", "remotelinks.json"))
		case "/rest/api/2/issue/PROJ-123/comment":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("startAt") == "2" {
				_, _ = w.Write(mustReadTestdata(t, "jira", "comments_page2.json"))
			} else {
				_, _ = w.Write(mustReadTestdata(t, "jira", "comments_page1.json"))
			}
		case "/rest/api/2/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "jira", "search.json"))
		case "/secure/attachment/10501/upload.log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("L", 4096)))
		case "/secure/attachment/10500/screen 1.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(make([]byte, 1258291))
		default:
			w.WriteHeader(404)
		}
	}))

	wikiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/content/123456":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "confluence", "page.json"))
		case "/rest/api/content/999":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"999","title":"Empty","status":"current","space":{"key":"DEV","name":"Dev"},"version":{"number":1,"when":"2026-11-30T10:00:00+03:00"},"history":{"createdDate":"2026-11-30T10:00:00+03:00"},"body":{"storage":{"value":""}}}`))
		case "/rest/api/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "confluence", "search.json"))
		case "/rest/api/content/123456/child/page":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "confluence", "children_page2.json"))
		case "/rest/api/content/123456/child/comment":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "confluence", "comments.json"))
		case "/rest/api/content/123456/child/attachment":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"id":"att2","title":"notes.txt","version":{"number":1,"when":"2026-11-30T11:00:00+03:00","by":{"username":"asmirnova","displayName":"Anna Smirnova"}},"extensions":{"mediaType":"text/plain","fileSize":11},"_links":{"download":"/download/attachments/123456/notes.txt"}}]}`))
		case "/download/attachments/123456/notes.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("SECRET_FILE"))
		default:
			w.WriteHeader(404)
		}
	}))

	tmp := t.TempDir()
	cfgPath = filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "personal"
	cfg.Profiles["personal"] = config.Profile{
		Description: "Personal",
		Jira:        jiraSrv.URL,
		Confluence:  wikiSrv.URL,
	}
	cfg.ProfileOrder = []string{"personal"}
	cfg.Instances[jiraSrv.URL] = config.Instance{Token: config.NewSecret(token)}
	cfg.Instances[wikiSrv.URL] = config.Instance{Token: config.NewSecret(token)}
	cfg.InstanceOrder = []string{jiraSrv.URL, wikiSrv.URL}
	if err := cfg.Save(); err != nil {
		t.Fatalf("save cfg: %v", err)
	}
	return cfgPath, jiraSrv.URL, wikiSrv.URL, func() {
		jiraSrv.Close()
		wikiSrv.Close()
	}
}

func TestJiraIssueGetTextJSONAndOutputFile(t *testing.T) {
	cfgPath, jiraURL, _, cleanup := setupStage1TestEnv(t, "tok")
	defer cleanup()
	tmp := t.TempDir()

	// Text golden comparison.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-123", "--comments", "2")
	if code != 0 {
		t.Fatalf("jira issue get failed: code=%d err=%q", code, errOut)
	}
	want := strings.ReplaceAll(string(mustReadTestdata(t, "golden", "jira_issue_get.txt")), "<HOST>", config.DisplayHost(jiraURL))
	if out != want {
		t.Fatalf("golden mismatch:\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}

	// JSON output check.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-123", "--json")
	if code != 0 {
		t.Fatalf("jira issue get --json failed: code=%d err=%q", code, errOut)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if env["schema_version"] != float64(1) || env["profile"] != "personal" {
		t.Fatalf("unexpected envelope: %v", env)
	}

	// -o FILE writes full output and prints "written: ..."
	outFile := filepath.Join(tmp, "issue.txt")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-123", "-o", outFile)
	if code != 0 || !strings.Contains(out, "written: "+outFile) {
		t.Fatalf("jira issue get -o failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if raw, err := os.ReadFile(outFile); err != nil || !strings.Contains(string(raw), "PROJ-123:") {
		t.Fatalf("written file invalid: err=%v", err)
	}

	// Missing token returns ExitConfig (3) before network calls.
	cfgPathNoTok, _, _, cleanup2 := setupStage1TestEnv(t, "")
	defer cleanup2()
	code, _, errOut = runCLI(t, cfgPathNoTok, tmp, "", nil, "jira", "issue", "get", "PROJ-123")
	if code != output.ExitConfig || !strings.Contains(errOut, "auth login") {
		t.Fatalf("missing token exit = %d (want 3), err=%q", code, errOut)
	}
}

func TestJiraSearchAndAttachments(t *testing.T) {
	cfgPath, _, _, cleanup := setupStage1TestEnv(t, "tok")
	defer cleanup()
	tmp := t.TempDir()

	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "search", "project = PROJ", "--limit", "2")
	if code != 0 || !strings.Contains(out, "PROJ-123") || !strings.Contains(out, "shown 2 of 3") {
		t.Fatalf("jira search failed: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "attachment", "list", "PROJ-123")
	if code != 0 || !strings.Contains(out, "upload.log") || !strings.Contains(out, "screen 1.jpg") {
		t.Fatalf("jira attachment list failed: code=%d out=%q err=%q", code, out, errOut)
	}

	dlDir := filepath.Join(tmp, "dl")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "attachment", "download", "PROJ-123", "upload.log", "--dir", dlDir)
	if code != 0 || !strings.Contains(out, "downloaded") || strings.Contains(out, "LLLLLLLL") {
		t.Fatalf("jira attachment download failed or printed file contents: code=%d out=%q err=%q", code, out, errOut)
	}
	if fi, err := os.Stat(filepath.Join(dlDir, "upload.log")); err != nil || fi.Size() != 4096 {
		t.Fatalf("downloaded file missing or wrong size: err=%v", err)
	}
}

func TestWikiPageGetFormatsOutputFileAndEmptyPage(t *testing.T) {
	cfgPath, _, wikiURL, cleanup := setupStage1TestEnv(t, "tok")
	defer cleanup()
	tmp := t.TempDir()

	// Golden text check.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456")
	if code != 0 {
		t.Fatalf("wiki page get failed: code=%d err=%q", code, errOut)
	}
	want := strings.ReplaceAll(string(mustReadTestdata(t, "golden", "wiki_page_get.txt")), "<HOST>", config.DisplayHost(wikiURL))
	if out != want {
		t.Fatalf("wiki golden mismatch:\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}

	// --format storage -o FILE writes ONLY body to FILE and metadata + "body: ..." to stdout.
	bodyFile := filepath.Join(tmp, "page.xml")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456", "--format", "storage", "-o", bodyFile)
	if code != 0 || !strings.Contains(out, "body: "+bodyFile) || strings.Contains(out, "<p>Camera setup guide.</p>") {
		t.Fatalf("wiki page get -o failed: code=%d out=%q err=%q", code, out, errOut)
	}
	rawBody, err := os.ReadFile(bodyFile)
	if err != nil || string(rawBody) != "<p>Camera setup guide.</p>" {
		t.Fatalf("saved body = %q err=%v", string(rawBody), err)
	}

	// --json -o FILE returns body.{format,file,bytes}
	bodyFile2 := filepath.Join(tmp, "page.md")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456", "--json", "-o", bodyFile2)
	if code != 0 || !strings.Contains(out, `"file"`) || !strings.Contains(out, `"bytes"`) {
		t.Fatalf("wiki page get --json -o failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// -o - rejected with ExitUsage (2).
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456", "-o", "-")
	if code != output.ExitUsage {
		t.Fatalf("-o - exit = %d, want 2", code)
	}

	// Empty page prints "(empty page)".
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "999")
	if code != 0 || !strings.Contains(out, "(empty page)") {
		t.Fatalf("empty page output: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestWikiSearchChildrenCommentsAndAttachments(t *testing.T) {
	cfgPath, _, wikiURL, cleanup := setupStage1TestEnv(t, "tok")
	defer cleanup()
	tmp := t.TempDir()

	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "search", "--text", "camera")
	if code != 0 || !strings.Contains(out, "Cameras") || !strings.Contains(out, "**camera**") {
		t.Fatalf("wiki search failed: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "children", "123456")
	if code != 0 || !strings.Contains(out, "Child Three") {
		t.Fatalf("wiki page children failed: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "comment", "list", "123456")
	if code != 0 || !strings.Contains(out, "Looks good") || !strings.Contains(out, "inline") || !strings.Contains(out, "501") {
		t.Fatalf("wiki comment list failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Attachment download via /download/attachments/<pageId>/<file> URL auto-filters to <file> and never prints contents.
	dlDir := filepath.Join(tmp, "wiki-dl")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "attachment", "download", wikiURL+"/download/attachments/123456/notes.txt", "--dir", dlDir)
	if code != 0 || !strings.Contains(out, "notes.txt") || strings.Contains(out, "SECRET_FILE") {
		t.Fatalf("wiki attachment download failed or leaked content: code=%d out=%q err=%q", code, out, errOut)
	}
}
