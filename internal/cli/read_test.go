package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/convert"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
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
		case "/rest/api/2/serverInfo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"baseUrl":"` + "http://" + r.Host + `","version":"10.3.2"}`))
		case "/rest/api/2/myself":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"ipetrov","key":"u1","displayName":"Ivan Petrov","active":true}`))
		case "/rest/api/2/field":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(mustReadTestdata(t, "jira", "fields.json"))
		case "/rest/api/2/issue/PROJ-123":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("expand") == "changelog" {
				_, _ = w.Write(mustReadTestdata(t, "jira", "history_issue.json"))
			} else if r.URL.Query().Get("fields") == "summary,timetracking" {
				_, _ = w.Write([]byte(`{"key":"PROJ-123","fields":{"summary":"Upload fails for files with spaces","timetracking":{"originalEstimate":"4h","remainingEstimate":"2h 30m","timeSpent":"1h 30m","originalEstimateSeconds":14400,"remainingEstimateSeconds":9000,"timeSpentSeconds":5400}}}`))
			} else {
				_, _ = w.Write(mustReadTestdata(t, "jira", "issue_full.json"))
			}
		case "/rest/api/2/issue/PROJ-123/worklog":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"startAt":0,"maxResults":100,"total":1,"worklogs":[{"id":"10421","issueId":"10001","author":{"name":"ipetrov","key":"u1","displayName":"Ivan Petrov","active":true},"updateAuthor":{"name":"ipetrov","key":"u1","displayName":"Ivan Petrov","active":true},"started":"2026-11-30T10:00:00.000+0300","created":"2026-11-30T10:30:00.000+0300","updated":"2026-11-30T10:30:00.000+0300","timeSpent":"1h 30m","timeSpentSeconds":5400,"comment":"Investigated upload timeout."}]}`))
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

	// Unmatched selector exits 4 and creates no directory or files.
	missingDir := filepath.Join(tmp, "should-not-exist")
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "attachment", "download", "PROJ-123", "typo.log", "--dir", missingDir)
	if code != output.ExitNotFound || !strings.Contains(errOut, "no attachment matches: typo.log") {
		t.Fatalf("unmatched jira attachment selector: code=%d err=%q", code, errOut)
	}
	if _, err := os.Stat(missingDir); !os.IsNotExist(err) {
		t.Fatalf("target directory %s should not be created on unmatched selector", missingDir)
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
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(bodyFile)
		if err != nil {
			t.Fatalf("stat %s: %v", bodyFile, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("wiki page get -o mode = %04o, want 0600", fi.Mode().Perm())
		}
		// Replacing an existing 0644 file with wiki page get -o leaves it 0600.
		existing := filepath.Join(tmp, "existing-page.md")
		if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
			t.Fatalf("seed 0644 file: %v", err)
		}
		_ = os.Chmod(existing, 0o644)
		code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456", "-o", existing)
		if code != 0 {
			t.Fatalf("wiki page get -o replace failed: code=%d err=%q", code, errOut)
		}
		fi2, err := os.Stat(existing)
		if err != nil {
			t.Fatalf("stat %s: %v", existing, err)
		}
		if fi2.Mode().Perm() != 0o600 {
			t.Fatalf("wiki page get -o replaced mode = %04o, want 0600", fi2.Mode().Perm())
		}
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

	// Non-existent attachment URL auto-selector exits 4 and creates no directory.
	missingWikiDir := filepath.Join(tmp, "wiki-missing-dl")
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "attachment", "download", wikiURL+"/download/attachments/123456/missing.txt", "--dir", missingWikiDir)
	if code != output.ExitNotFound || !strings.Contains(errOut, "no attachment matches: missing.txt") {
		t.Fatalf("unmatched wiki attachment URL: code=%d err=%q", code, errOut)
	}
	if _, err := os.Stat(missingWikiDir); !os.IsNotExist(err) {
		t.Fatalf("wiki target directory %s should not be created on unmatched selector", missingWikiDir)
	}
}

func TestWikiShortLinkRelativeLocationRootAndContextPath(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ctxPath  string
		location string
	}{
		{"root_base", "", "/pages/viewpage.action?pageId=123456"},
		{"context_path_base", "/confluence", "/confluence/pages/viewpage.action?pageId=123456"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case tc.ctxPath + "/x/ABC":
					w.Header().Set("Location", tc.location)
					w.WriteHeader(http.StatusFound)
				case tc.ctxPath + "/rest/api/content/123456":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write(mustReadTestdata(t, "confluence", "page.json"))
				default:
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()

			base := srv.URL + tc.ctxPath
			tmp := t.TempDir()
			cfgPath := filepath.Join(tmp, "config.yaml")
			cfg := config.Empty(cfgPath)
			cfg.DefaultProfile = "p"
			cfg.Profiles["p"] = config.Profile{Confluence: base}
			cfg.ProfileOrder = []string{"p"}
			cfg.Instances[base] = config.Instance{Token: config.NewSecret("tok")}
			cfg.InstanceOrder = []string{base}
			_ = cfg.Save()

			code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", base+"/x/ABC")
			if code != 0 || !strings.Contains(out, "Page 123456: Cameras") {
				t.Fatalf("%s short link failed: code=%d out=%q err=%q", tc.name, code, out, errOut)
			}
		})
	}
}

func TestWikiVersionCommentsMentionsAndChildrenTruncation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/content/123456":
			if r.URL.Query().Get("version") == "5" {
				_, _ = w.Write([]byte(`{"id":"123456","title":"Cameras","status":"historical","space":{"key":"DEV","name":"Dev"},"version":{"number":5,"when":"2026-11-01T10:00:00+03:00"},"history":{"createdDate":"2026-10-01T10:00:00+03:00"},"body":{"storage":{"value":"<p>Old body</p>"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"123456","title":"Cameras","status":"current","space":{"key":"DEV","name":"Dev"},"version":{"number":12,"when":"2026-11-30T10:00:00+03:00"},"history":{"createdDate":"2026-10-01T10:00:00+03:00"},"body":{"storage":{"value":"<p>Mention <ac:link><ri:user ri:username=\"jdoe\"/></ac:link> and <ac:link><ri:user ri:username=\"ghost\"/></ac:link> and <ac:link><ri:user ri:userkey=\"uk1\" ri:username=\"fallback\"/></ac:link></p>"}}}`))
		case "/rest/api/user":
			if r.URL.Query().Get("username") == "jdoe" {
				_, _ = w.Write([]byte(`{"username":"jdoe","userKey":"uk_jdoe","displayName":"John Doe"}`))
				return
			}
			if r.URL.Query().Get("key") == "uk1" {
				_, _ = w.Write([]byte(`{"username":"ipetrov","userKey":"uk1","displayName":"Ivan Petrov"}`))
				return
			}
			w.WriteHeader(404)
		case "/rest/api/content/123456/child/comment":
			_, _ = w.Write([]byte(`{"results":[{"id":"c1","space":{"key":"ENG"},"extensions":{"location":"footer"},"body":{"storage":{"value":"<p>See <ac:link><ri:page ri:content-title=\"Runbook\"/></ac:link></p>"}}},{"id":"c2","space":{"key":"ENG"},"extensions":{"location":"footer"},"body":{"storage":{"value":"<p>broken <xml"}}}]}`))
		case "/rest/api/content/123456/child/page":
			_, _ = w.Write([]byte(`{"results":[{"id":"101","title":"A","version":{"when":"2026-11-01T10:00:00+03:00"}},{"id":"102","title":"B","version":{"when":"2026-11-01T10:00:00+03:00"}}],"_links":{"next":"/rest/api/content/123456/child/page?start=2&limit=2"}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "p"
	cfg.Profiles["p"] = config.Profile{Confluence: srv.URL}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances[srv.URL] = config.Instance{Token: config.NewSecret("tok")}
	cfg.InstanceOrder = []string{srv.URL}
	_ = cfg.Save()

	// #44: ri:username resolves display name via GetUserByUsername, falls back to username on failure, prefers userKey.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456")
	if code != 0 {
		t.Fatalf("wiki page get mentions failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, "[@John Doe](user:jdoe)") || !strings.Contains(out, "[@ghost](user:ghost)") || !strings.Contains(out, "[@Ivan Petrov](user:ipetrov)") {
		t.Fatalf("mention resolution mismatch:\n%s", out)
	}

	// #45: --version N omits Labels/Children/Attachments in text and sets them to null in JSON.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456", "--version", "5")
	if code != 0 || strings.Contains(out, "Labels:") || strings.Contains(out, "Children:") || strings.Contains(out, "Attachments:") {
		t.Fatalf("historic text should omit Labels/Children/Attachments: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "123456", "--version", "5", "--json")
	if code != 0 {
		t.Fatalf("historic json failed: code=%d err=%q", code, errOut)
	}
	var pageEnv map[string]any
	if err := json.Unmarshal([]byte(out), &pageEnv); err != nil {
		t.Fatalf("unmarshal historic json: %v", err)
	}
	pdata := pageEnv["data"].(map[string]any)
	for _, k := range []string{"labels", "children_count", "children_count_partial", "attachments_count", "attachments_count_partial"} {
		if v, exists := pdata[k]; !exists || v != nil {
			t.Fatalf("historic JSON %s = %#v (exists=%v), want null", k, v, exists)
		}
	}

	// #42 & #43: comment list uses comment's space.key for ri:page links and warns on conversion error.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "comment", "list", "123456")
	if code != 0 {
		t.Fatalf("wiki comment list failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, srv.URL+"/display/ENG/Runbook") {
		t.Fatalf("comment ri:page link missing space ENG:\n%s", out)
	}
	if !strings.Contains(out, "<p>broken <xml") {
		t.Fatalf("failed comment should keep raw XHTML:\n%s", out)
	}
	if !strings.Contains(errOut, "warning: comment c2: cannot convert to Markdown") || !strings.Contains(errOut, "showing storage XHTML") {
		t.Fatalf("expected stderr warning for broken comment, got %q", errOut)
	}

	// #47: wiki page children truncation note on stderr and truncated:true in JSON.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "children", "123456", "--limit", "2")
	if code != 0 || !strings.Contains(errOut, "note: showing first 2 child pages; more exist") {
		t.Fatalf("expected children truncation note on stderr: code=%d err=%q", code, errOut)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "children", "123456", "--limit", "2", "--json")
	if code != 0 || !strings.Contains(out, `"truncated":true`) || !strings.Contains(errOut, "note: showing first 2 child pages; more exist") {
		t.Fatalf("expected children truncation in JSON + stderr: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestJSONOutputFileUnescapedAndEnvelopeMetadata(t *testing.T) {
	cfgPath, jiraURL, wikiURL, cleanup := setupStage1TestEnv(t, "tok")
	defer cleanup()
	tmp := t.TempDir()

	for _, tc := range []struct {
		name     string
		wantInst string
		args     []string
		outFile  string
	}{
		{"jira_issue_get", jiraURL, []string{"jira", "issue", "get", "PROJ-123", "--json"}, filepath.Join(tmp, "issue.json")},
		{"jira_issue_history", jiraURL, []string{"jira", "issue", "history", "PROJ-123", "--json"}, filepath.Join(tmp, "history.json")},
		{"jira_search", jiraURL, []string{"jira", "search", "project = PROJ", "--json"}, filepath.Join(tmp, "jsearch.json")},
		{"wiki_search", wikiURL, []string{"wiki", "search", "--text", "camera", "--json"}, filepath.Join(tmp, "wsearch.json")},
	} {
		args := append(tc.args, "-o", tc.outFile)
		code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, args...)
		if code != 0 {
			t.Fatalf("%s failed: code=%d err=%q", tc.name, code, errOut)
		}
		var env map[string]any
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("%s invalid stdout json: %v\n%s", tc.name, err, out)
		}
		if env["profile"] != "personal" || env["instance"] != tc.wantInst {
			t.Fatalf("%s written envelope missing profile/instance: %+v", tc.name, env)
		}
		rawFile, err := os.ReadFile(tc.outFile)
		if err != nil {
			t.Fatalf("%s read file: %v", tc.name, err)
		}
		if strings.Contains(string(rawFile), `\u003c`) || strings.Contains(string(rawFile), `\u003e`) || strings.Contains(string(rawFile), `\u0026`) {
			t.Fatalf("%s output file JSON escaped HTML characters:\n%s", tc.name, string(rawFile))
		}
	}
}

func TestJiraIssueGetRemoteLinksErrorWarningAndJSON(t *testing.T) {
	// Successful remotelink call omits remote_links_error in JSON.
	cfgPathOK, _, _, cleanupOK := setupStage1TestEnv(t, "tok")
	defer cleanupOK()
	tmp := t.TempDir()
	code, outOK, errOK := runCLI(t, cfgPathOK, tmp, "", nil, "jira", "issue", "get", "PROJ-123", "--comments", "0", "--json")
	if code != 0 {
		t.Fatalf("successful jira issue get failed: code=%d err=%q", code, errOK)
	}
	if strings.Contains(outOK, "remote_links_error") {
		t.Fatalf("remote_links_error must be absent when remotelink succeeds:\n%s", outOK)
	}

	// Failing remotelink (403) exits 0, populates remote_links_error with empty remote_links, and warns on stderr.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/issue/PROJ-123":
			_, _ = w.Write(mustReadTestdata(t, "jira", "issue_full.json"))
		case "/rest/api/2/issue/PROJ-123/remotelink":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errorMessages":["forbidden links"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfgPath := filepath.Join(tmp, "rl-fail.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "p"
	cfg.Profiles["p"] = config.Profile{Jira: srv.URL}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances[srv.URL] = config.Instance{Token: config.NewSecret("tok")}
	cfg.InstanceOrder = []string{srv.URL}
	_ = cfg.Save()

	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-123", "--comments", "0", "--json")
	if code != 0 {
		t.Fatalf("jira issue get --json with 403 remotelink should exit 0, got %d (err=%q)", code, errOut)
	}
	if !strings.Contains(errOut, "warning: could not fetch remote links for PROJ-123:") {
		t.Fatalf("expected stderr warning, got %q", errOut)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	data := env["data"].(map[string]any)
	rl, ok := data["remote_links"].([]any)
	if !ok || len(rl) != 0 {
		t.Fatalf("expected remote_links=[], got %#v", data["remote_links"])
	}
	rle, ok := data["remote_links_error"].(string)
	if !ok || !strings.Contains(rle, "forbidden links") {
		t.Fatalf("expected remote_links_error, got %#v", data["remote_links_error"])
	}

	// Text mode with -o also emits stderr warning.
	outFile := filepath.Join(tmp, "issue.txt")
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-123", "--comments", "0", "-o", outFile)
	if code != 0 || !strings.Contains(errOut, "warning: could not fetch remote links for PROJ-123:") {
		t.Fatalf("text -o mode warning check failed: code=%d err=%q", code, errOut)
	}
}

func TestWikiPageGetPartialCountsTextAndJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/content/555" {
			_, _ = w.Write([]byte(`{"id":"555","title":"Many Children","status":"current","space":{"key":"DEV"},"version":{"number":1,"when":"2026-11-30T10:00:00+03:00"},"history":{"createdDate":"2026-11-01T10:00:00+03:00"},"children":{"page":{"size":25,"limit":25},"attachment":{"size":2,"limit":25}},"body":{"storage":{"value":"<p>hi</p>"}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "partial.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "p"
	cfg.Profiles["p"] = config.Profile{Confluence: srv.URL}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances[srv.URL] = config.Instance{Token: config.NewSecret("tok")}
	cfg.InstanceOrder = []string{srv.URL}
	_ = cfg.Save()

	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "555")
	if code != 0 {
		t.Fatalf("wiki page get text failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, "Children: 25+ | Attachments: 2\n") {
		t.Fatalf("expected 'Children: 25+ | Attachments: 2' in text output:\n%s", out)
	}

	code, jsonOut, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "555", "--json")
	if code != 0 {
		t.Fatalf("wiki page get --json failed: code=%d err=%q", code, errOut)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &env); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, jsonOut)
	}
	data := env["data"].(map[string]any)
	if data["children_count"] != float64(25) || data["children_count_partial"] != true ||
		data["attachments_count"] != float64(2) || data["attachments_count_partial"] != false {
		t.Fatalf("unexpected partial count JSON fields: %+v", data)
	}
}

func TestCLIErrorHintsAttachedAtCLILayer(t *testing.T) {
	deepBody := strings.Repeat("<div>", convert.MaxDepth+1) + "x" + strings.Repeat("</div>", convert.MaxDepth+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/content/777":
			bodyJSON, _ := json.Marshal(deepBody)
			_, _ = w.Write([]byte(`{"id":"777","title":"Deep","status":"current","space":{"key":"DEV"},"version":{"number":1},"body":{"storage":{"value":` + string(bodyJSON) + `}}}`))
		case "/rest/api/content":
			_, _ = w.Write([]byte(`{"results":[]}`))
		case "/rest/api/content/777/child/attachment":
			_, _ = w.Write([]byte(`{"results":[{"id":"att1","title":"keep.txt","extensions":{"mediaType":"text/plain","fileSize":4},"_links":{"download":"/download/attachments/777/keep.txt"}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "hints.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "p"
	cfg.Profiles["p"] = config.Profile{Confluence: srv.URL}
	cfg.ProfileOrder = []string{"p"}
	cfg.Instances[srv.URL] = config.Instance{Token: config.NewSecret("tok")}
	cfg.InstanceOrder = []string{srv.URL}
	_ = cfg.Save()

	// wiki page get adds --format storage hint when storage conversion fails.
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "777")
	if code != output.ExitError || !strings.Contains(errOut, "use --format storage to inspect raw XHTML") {
		t.Fatalf("expected --format storage hint on deep storage, got code=%d err=%q", code, errOut)
	}

	// wiki page get SPACE:Title adds wiki search hint when not found.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "page", "get", "DEV:Missing")
	if code != output.ExitNotFound || !strings.Contains(errOut, `atlctl wiki search --title "Missing" --space DEV`) {
		t.Fatalf("expected wiki search hint on page_not_found, got code=%d err=%q", code, errOut)
	}

	// wiki search without query or flags reports CLI flag usage message.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "search")
	if code != output.ExitUsage || !strings.Contains(errOut, "wiki search requires a CQL query, --text, or --title") {
		t.Fatalf("expected CLI search usage message, got code=%d err=%q", code, errOut)
	}

	// wiki attachment download adds wiki attachment list hint on unmatched selector.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "attachment", "download", "777", "missing.txt", "--dir", filepath.Join(tmp, "dl"))
	if code != output.ExitNotFound || !strings.Contains(errOut, "atlctl wiki attachment list 777") {
		t.Fatalf("expected wiki attachment list hint, got code=%d err=%q", code, errOut)
	}
}

func TestJiraSearchJSONCustomFieldsMirrorExtraFields(t *testing.T) {
	cfgPath, _, _, cleanup := setupStage1TestEnv(t, "tok")
	defer cleanup()
	tmp := t.TempDir()
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "search", "project = PROJ", "--fields", "Epic Link", "--json")
	if code != 0 {
		t.Fatalf("search failed: code=%d err=%q", code, errOut)
	}
	var env struct {
		Data struct {
			Issues []struct {
				CustomFields map[string]string `json:"custom_fields"`
				ExtraFields  map[string]string `json:"extra_fields"`
			} `json:"issues"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if got := env.Data.Issues[0]; got.CustomFields["Epic Link"] != "PROJ-50" || got.ExtraFields["Epic Link"] != "PROJ-50" {
		t.Fatalf("expected both keys with Epic Link: %+v", got)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "search", "project = PROJ", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("search without --fields failed: code=%d err=%q", code, errOut)
	}
	var plainEnv struct {
		Data struct {
			Issues []json.RawMessage `json:"issues"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &plainEnv); err != nil || len(plainEnv.Data.Issues) == 0 {
		t.Fatalf("expected valid JSON with at least 1 issue: err=%v out=%s", err, out)
	}
	if strings.Contains(out, "custom_fields") || strings.Contains(out, "extra_fields") {
		t.Fatalf("without --fields neither key may appear: %s", out)
	}
}

const allFieldsHint = "  (long values shortened; use --fields NAME|ID or --json for full values)\n"

func TestFormatIssueTextCompactCustomFields(t *testing.T) {
	res := profile.Resolved{ProfileName: "personal", InstanceURL: "https://jira.example.com"}
	issue := &jira.Issue{Key: "PROJ-1", Summary: "S", CustomFields: map[string]string{
		"Development": strings.Repeat("x", 130),
		"Notes":       "line1\nline2",
		"Raw":         "a\x1b[31mb",
	}}
	compact := formatIssueText(res, issue, true)
	for _, want := range []string{
		"  Development: " + strings.Repeat("x", 119) + "…\n",
		"  Notes: line1 line2\n",
		"  Raw: a\uFFFD[31mb\n",
	} {
		if !strings.Contains(compact, want) {
			t.Fatalf("compact output missing %q:\n%s", want, compact)
		}
	}
	if strings.Count(compact, allFieldsHint) != 1 {
		t.Fatalf("hint must appear exactly once:\n%s", compact)
	}
	full := formatIssueText(res, issue, false)
	if !strings.Contains(full, "  Development: "+strings.Repeat("x", 130)+"\n") || strings.Contains(full, allFieldsHint) {
		t.Fatalf("non-compact output must keep full values and no hint:\n%s", full)
	}
	short := formatIssueText(res, &jira.Issue{Key: "PROJ-1", CustomFields: map[string]string{"Notes": "line1\nline2"}}, true)
	if strings.Contains(short, allFieldsHint) {
		t.Fatalf("collapsing a short multi-line value must not print the hint:\n%s", short)
	}
}

func TestJiraIssueGetAllFieldsCompactsLongValues(t *testing.T) {
	long := strings.Repeat("y", 130)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/project":
			_, _ = w.Write([]byte(`[{"key":"PROJ"}]`))
		case "/rest/api/2/field":
			_, _ = w.Write([]byte(`[{"id":"customfield_10999","name":"Development","custom":true}]`))
		case "/rest/api/2/issue/PROJ-9":
			_, _ = w.Write([]byte(`{"id":"1","key":"PROJ-9","names":{"customfield_10999":"Development"},"fields":{"summary":"S","customfield_10999":"` + long + `"}}`))
		case "/rest/api/2/issue/PROJ-9/remotelink":
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cfgPath := writeTestConfig(t, srv.URL, false, "tok")
	tmp := t.TempDir()
	outFile := filepath.Join(tmp, "issue.txt")
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-9", "--all-fields", "--comments", "0", "-o", outFile)
	if code != 0 || errOut != "" {
		t.Fatalf("get -o failed: code=%d err=%q", code, errOut)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read output file: %v", err)
	}
	if !strings.Contains(string(raw), "  Development: "+strings.Repeat("y", 119)+"…\n") || !strings.Contains(string(raw), allFieldsHint) {
		t.Fatalf("-o FILE must use the compact form:\n%s", raw)
	}
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-9", "--all-fields", "--comments", "0")
	if code != 0 || errOut != "" || !strings.Contains(out, "  Development: "+strings.Repeat("y", 119)+"…\n") || !strings.Contains(out, allFieldsHint) {
		t.Fatalf("stdout --all-fields must use the compact form: code=%d err=%q\n%s", code, errOut, out)
	}
	code, jsonOut, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-9", "--all-fields", "--comments", "0", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("--all-fields --json failed: code=%d err=%q", code, errOut)
	}
	if strings.Contains(jsonOut, allFieldsHint) {
		t.Fatalf("--all-fields --json must not include text hint:\n%s", jsonOut)
	}
	var jsonEnv struct {
		Data struct {
			CustomFields map[string]string `json:"custom_fields"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &jsonEnv); err != nil {
		t.Fatalf("unmarshal --all-fields --json: %v\n%s", err, jsonOut)
	}
	if jsonEnv.Data.CustomFields["Development"] != long {
		t.Fatalf("--all-fields --json must preserve full value, got %q", jsonEnv.Data.CustomFields["Development"])
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-9", "--all-fields", "--fields", "Development", "--comments", "0")
	if code != 0 || errOut != "" || !strings.Contains(out, "  Development: "+long+"\n") || strings.Contains(out, allFieldsHint) {
		t.Fatalf("--all-fields with --fields must keep full values: code=%d err=%q\n%s", code, errOut, out)
	}
}
