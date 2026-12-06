package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

type mockSpace struct {
	ID            int64
	Key           string
	Name          string
	Type          string
	Status        string
	Description   string
	HomepageID    string
	HomepageTitle string
	Labels        []string
}

type mockSpacePage struct {
	ID       string
	Type     string
	SpaceKey string
	Title    string
}

type wikiSpaceTestServer struct {
	srv         *httptest.Server
	mu          sync.Mutex
	spaces      map[string]*mockSpace
	spaceOrder  []string
	pages       map[string]*mockSpacePage
	allReqs     []recordedReq
	mutations   []recordedReq
	failMutate  bool
	listPageCap int
}

func newWikiSpaceTestServer(t *testing.T) *wikiSpaceTestServer {
	t.Helper()
	ws := &wikiSpaceTestServer{
		spaces: map[string]*mockSpace{
			"DEV": {
				ID:            1001,
				Key:           "DEV",
				Name:          "Development",
				Type:          "global",
				Status:        "current",
				Description:   "Development space description.",
				HomepageID:    "100",
				HomepageTitle: "Home",
				Labels:        []string{"engineering", "docs"},
			},
			"OLD": {
				ID:            1002,
				Key:           "OLD",
				Name:          "Legacy Archive",
				Type:          "global",
				Status:        "archived",
				Description:   "Archived space.",
				HomepageID:    "200",
				HomepageTitle: "Archive Home",
				Labels:        []string{},
			},
			"~jdoe": {
				ID:            1003,
				Key:           "~jdoe",
				Name:          "Jane Doe",
				Type:          "personal",
				Status:        "current",
				Description:   "",
				HomepageID:    "",
				HomepageTitle: "",
				Labels:        []string{},
			},
		},
		spaceOrder: []string{"DEV", "OLD", "~jdoe"},
		pages: map[string]*mockSpacePage{
			"100": {ID: "100", Type: "page", SpaceKey: "DEV", Title: "Home"},
			"101": {ID: "101", Type: "page", SpaceKey: "DEV", Title: "Overview"},
			"200": {ID: "200", Type: "page", SpaceKey: "OLD", Title: "Archive Home"},
		},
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
				t.Errorf("UNEXPECTED SPACE MUTATION WITHOUT --yes: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/space":
			ws.handleListSpacesLocked(w, r)
			ws.mu.Unlock()
			return
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/space/"):
			key := strings.TrimPrefix(r.URL.Path, "/rest/api/space/")
			ws.handleGetSpaceLocked(w, key)
			ws.mu.Unlock()
			return
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/content/"):
			id := strings.TrimPrefix(r.URL.Path, "/rest/api/content/")
			ws.handleGetPageLocked(w, id)
			ws.mu.Unlock()
			return
		default:
			ws.mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		}
	}))
	t.Cleanup(ws.srv.Close)
	return ws
}

func (ws *wikiSpaceTestServer) lookupSpaceLocked(key string) *mockSpace {
	if sp, ok := ws.spaces[key]; ok {
		return sp
	}
	for k, sp := range ws.spaces {
		if strings.EqualFold(k, key) {
			return sp
		}
	}
	return nil
}

func (ws *wikiSpaceTestServer) handleListSpacesLocked(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typeFilter := q.Get("type")
	statusFilter := q.Get("status")
	if statusFilter == "" {
		statusFilter = "current"
	}
	start, _ := strconv.Atoi(q.Get("start"))
	if start < 0 {
		start = 0
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if ws.listPageCap > 0 && limit > ws.listPageCap {
		limit = ws.listPageCap
	}

	filtered := make([]*mockSpace, 0, len(ws.spaceOrder))
	for _, key := range ws.spaceOrder {
		sp := ws.spaces[key]
		if sp == nil {
			continue
		}
		if typeFilter != "" && sp.Type != typeFilter {
			continue
		}
		if statusFilter != "" && sp.Status != statusFilter {
			continue
		}
		filtered = append(filtered, sp)
	}

	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + limit
	if end > len(filtered) {
		end = len(filtered)
	}

	results := make([]map[string]any, 0, end-start)
	for _, sp := range filtered[start:end] {
		results = append(results, encodeMockSpaceSummary(sp))
	}
	links := map[string]string{}
	if end < len(filtered) {
		links["next"] = "/rest/api/space?start=" + strconv.Itoa(end) + "&limit=" + strconv.Itoa(limit)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"results": results,
		"_links":  links,
	})
}

func (ws *wikiSpaceTestServer) handleGetSpaceLocked(w http.ResponseWriter, key string) {
	sp := ws.lookupSpaceLocked(key)
	if sp == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No space found with key : ` + key + `"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(encodeMockSpaceDetails(sp))
}

func (ws *wikiSpaceTestServer) handleGetPageLocked(w http.ResponseWriter, id string) {
	pg, ok := ws.pages[id]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No content found with id : ` + id + `"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":     pg.ID,
		"type":   pg.Type,
		"status": "current",
		"title":  pg.Title,
		"space":  map[string]any{"key": pg.SpaceKey},
		"version": map[string]any{
			"number": 1,
			"when":   "2026-12-01T10:00:00Z",
		},
		"history": map[string]any{
			"createdDate": "2026-12-01T10:00:00Z",
		},
		"body":   map[string]any{"storage": map[string]any{"value": "<p>Body</p>"}},
		"_links": map[string]any{"webui": "/pages/viewpage.action?pageId=" + pg.ID},
	})
}

func encodeMockSpaceSummary(sp *mockSpace) map[string]any {
	obj := map[string]any{
		"id":     sp.ID,
		"key":    sp.Key,
		"name":   sp.Name,
		"type":   sp.Type,
		"status": sp.Status,
		"_links": map[string]any{"webui": "/display/" + sp.Key},
	}
	if sp.HomepageID != "" {
		hp := map[string]any{"id": sp.HomepageID}
		if sp.HomepageTitle != "" {
			hp["title"] = sp.HomepageTitle
		}
		obj["homepage"] = hp
	}
	return obj
}

func encodeMockSpaceDetails(sp *mockSpace) map[string]any {
	obj := encodeMockSpaceSummary(sp)
	obj["description"] = map[string]any{
		"plain": map[string]any{
			"value":          sp.Description,
			"representation": "plain",
		},
	}
	labelResults := make([]map[string]any, 0, len(sp.Labels))
	for _, l := range sp.Labels {
		labelResults = append(labelResults, map[string]any{"name": l})
	}
	obj["metadata"] = map[string]any{
		"labels": map[string]any{
			"results": labelResults,
		},
	}
	return obj
}

func (ws *wikiSpaceTestServer) reqCount() int {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return len(ws.allReqs)
}

func (ws *wikiSpaceTestServer) lastReq() recordedReq {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if len(ws.allReqs) == 0 {
		return recordedReq{}
	}
	return ws.allReqs[len(ws.allReqs)-1]
}

func (ws *wikiSpaceTestServer) resetReqs() {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.allReqs = nil
	ws.mutations = nil
}

func writeWikiSpaceConfig(t *testing.T, wikiURL string) string {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "personal"
	cfg.Profiles["personal"] = config.Profile{
		Description: "Personal",
		Confluence:  wikiURL,
	}
	cfg.ProfileOrder = []string{"personal"}
	cfg.Instances[wikiURL] = config.Instance{Token: config.NewSecret("tok")}
	cfg.InstanceOrder = []string{wikiURL}
	if err := cfg.Save(); err != nil {
		t.Fatalf("save cfg: %v", err)
	}
	return cfgPath
}

func TestWikiSpaceListTextJSONFiltersPaginationAndOutputFile(t *testing.T) {
	ws := newWikiSpaceTestServer(t)
	cfgPath := writeWikiSpaceConfig(t, ws.srv.URL)
	tmp := t.TempDir()

	// Default list returns current spaces (DEV and ~jdoe) with table headers and total shown.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space list failed: code=%d out=%q err=%q", code, out, errOut)
	}
	wantHeader := "[personal · " + config.DisplayHost(ws.srv.URL) + "]"
	if !strings.HasPrefix(out, wantHeader+"\n") {
		t.Fatalf("missing header %q in:\n%s", wantHeader, out)
	}
	for _, want := range []string{"KEY", "TYPE", "STATUS", "NAME", "HOMEPAGE", "DEV", "Development", "100", "~jdoe", "Jane Doe", "—", "total shown: 2\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in list output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "OLD") {
		t.Errorf("default list should not contain archived space OLD:\n%s", out)
	}
	if q := ws.lastReq().Query; strings.Contains(q, "type=") || strings.Contains(q, "status=") {
		t.Errorf("default list should omit type/status query params, got %q", q)
	}

	// --type personal passes exact query param and filters output (including case/whitespace normalization).
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--type", " Personal ")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space list --type personal failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(ws.lastReq().Query, "type=personal") {
		t.Errorf("expected type=personal in query, got %q", ws.lastReq().Query)
	}
	if !strings.Contains(out, "~jdoe") || strings.Contains(out, "DEV") || !strings.Contains(out, "total shown: 1\n") {
		t.Errorf("unexpected --type personal output:\n%s", out)
	}

	// --status archived passes exact query param and filters output.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--status", " ARCHIVED ")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space list --status archived failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(ws.lastReq().Query, "status=archived") {
		t.Errorf("expected status=archived in query, got %q", ws.lastReq().Query)
	}
	if !strings.Contains(out, "OLD") || !strings.Contains(out, "200") || strings.Contains(out, "DEV") || !strings.Contains(out, "total shown: 1\n") {
		t.Errorf("unexpected --status archived output:\n%s", out)
	}

	// Empty result prints "No spaces found." in text and "spaces":[] (not null) in --json.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--type", "personal", "--status", "archived")
	if code != 0 || errOut != "" {
		t.Fatalf("empty list failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if out != wantHeader+"\nNo spaces found.\n" {
		t.Fatalf("empty list output = %q, want %q", out, wantHeader+"\nNo spaces found.\n")
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--type", "personal", "--status", "archived", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("empty list --json failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, `"spaces":[]`) {
		t.Fatalf("expected non-null empty spaces array in JSON:\n%s", out)
	}
	var emptyEnv map[string]any
	if err := json.Unmarshal([]byte(out), &emptyEnv); err != nil {
		t.Fatalf("unmarshal empty list json: %v", err)
	}
	emptyData := emptyEnv["data"].(map[string]any)
	if _, hasTrunc := emptyData["truncated"]; hasTrunc {
		t.Errorf("empty list should not set truncated: %+v", emptyData)
	}

	// --limit 1 prints truncation note to stderr and sets truncated:true in --json.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--limit", "1")
	if code != 0 {
		t.Fatalf("wiki space list --limit 1 failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, "note: showing first 1 spaces; more exist") {
		t.Errorf("expected stderr truncation note, got %q", errOut)
	}
	if !strings.Contains(out, "DEV") || strings.Contains(out, "~jdoe") || !strings.Contains(out, "total shown: 1\n") {
		t.Errorf("unexpected --limit 1 text output:\n%s", out)
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--limit", "1", "--json")
	if code != 0 {
		t.Fatalf("wiki space list --limit 1 --json failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, "note: showing first 1 spaces; more exist") {
		t.Errorf("expected stderr truncation note in --json, got %q", errOut)
	}
	var limEnv map[string]any
	if err := json.Unmarshal([]byte(out), &limEnv); err != nil {
		t.Fatalf("unmarshal --limit 1 json: %v\n%s", err, out)
	}
	if limEnv["schema_version"] != float64(1) || limEnv["profile"] != "personal" || limEnv["instance"] != ws.srv.URL {
		t.Fatalf("unexpected envelope: %+v", limEnv)
	}
	limData := limEnv["data"].(map[string]any)
	if limData["truncated"] != true {
		t.Errorf("expected data.truncated=true, got %+v", limData)
	}
	if spaces, ok := limData["spaces"].([]any); !ok || len(spaces) != 1 {
		t.Errorf("expected 1 space in data.spaces, got %+v", limData["spaces"])
	}

	// --all fetches all spaces across pages without truncated.
	ws.mu.Lock()
	ws.listPageCap = 1
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--all", "--json")
	ws.mu.Lock()
	ws.listPageCap = 0
	ws.mu.Unlock()
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space list --all --json failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var allEnv map[string]any
	if err := json.Unmarshal([]byte(out), &allEnv); err != nil {
		t.Fatalf("unmarshal --all json: %v\n%s", err, out)
	}
	allData := allEnv["data"].(map[string]any)
	if _, hasTrunc := allData["truncated"]; hasTrunc {
		t.Errorf("--all should not set truncated when all items fetched: %+v", allData)
	}
	if spaces, ok := allData["spaces"].([]any); !ok || len(spaces) != 2 {
		t.Errorf("expected 2 spaces with --all, got %+v", allData["spaces"])
	}

	// -o FILE in text mode writes file with 0600 perms and prints "written: <path>".
	txtFile := filepath.Join(tmp, "spaces.txt")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "-o", txtFile)
	if code != 0 || errOut != "" || !strings.Contains(out, "written: "+txtFile) {
		t.Fatalf("wiki space list -o failed: code=%d out=%q err=%q", code, out, errOut)
	}
	rawTxt, err := os.ReadFile(txtFile)
	if err != nil {
		t.Fatalf("read %s: %v", txtFile, err)
	}
	if !strings.Contains(string(rawTxt), "DEV") || !strings.Contains(string(rawTxt), "~jdoe") || !strings.Contains(string(rawTxt), "total shown: 2\n") {
		t.Errorf("unexpected text file content:\n%s", string(rawTxt))
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(txtFile); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("text -o file mode = %v err=%v, want 0600", fi.Mode().Perm(), err)
		}
	}

	// -o FILE in --json mode writes indented JSON envelope with 0600 perms and prints {"written":...,"bytes":...}.
	jsonFile := filepath.Join(tmp, "spaces.json")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "--json", "-o", jsonFile)
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space list --json -o failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var outFileEnv map[string]any
	if err := json.Unmarshal([]byte(out), &outFileEnv); err != nil {
		t.Fatalf("unmarshal -o stdout json: %v\n%s", err, out)
	}
	outFileData := outFileEnv["data"].(map[string]any)
	if outFileData["written"] != jsonFile || outFileData["bytes"].(float64) <= 0 {
		t.Fatalf("unexpected -o stdout data: %+v", outFileData)
	}
	rawJSON, err := os.ReadFile(jsonFile)
	if err != nil {
		t.Fatalf("read %s: %v", jsonFile, err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(jsonFile); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("json -o file mode = %v err=%v, want 0600", fi.Mode().Perm(), err)
		}
	}
	var savedEnv map[string]any
	if err := json.Unmarshal(rawJSON, &savedEnv); err != nil {
		t.Fatalf("unmarshal saved json file: %v\n%s", err, string(rawJSON))
	}
	if savedEnv["schema_version"] != float64(1) || savedEnv["profile"] != "personal" || savedEnv["instance"] != ws.srv.URL {
		t.Errorf("unexpected saved json envelope: %+v", savedEnv)
	}
	savedData := savedEnv["data"].(map[string]any)
	if spaces, ok := savedData["spaces"].([]any); !ok || len(spaces) != 2 {
		t.Errorf("expected 2 spaces in saved json file, got %+v", savedData["spaces"])
	}

	// -o - is rejected with exit 2.
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "list", "-o", "-")
	if code != output.ExitUsage {
		t.Errorf("wiki space list -o - exit = %d, want %d", code, output.ExitUsage)
	}

	// Invalid flags return exit 2 with exact error codes and 0 HTTP requests.
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode string
	}{
		{"invalid_type", []string{"wiki", "space", "list", "--type", "foo", "--json"}, "invalid_type"},
		{"invalid_status", []string{"wiki", "space", "list", "--status", "foo", "--json"}, "invalid_status"},
		{"invalid_limit_zero", []string{"wiki", "space", "list", "--limit", "0", "--json"}, "invalid_limit"},
		{"invalid_limit_negative", []string{"wiki", "space", "list", "--limit", "-5", "--json"}, "invalid_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws.resetReqs()
			code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, tc.args...)
			if code != output.ExitUsage {
				t.Fatalf("%s exit = %d, want %d (err=%q)", tc.name, code, output.ExitUsage, errOut)
			}
			if ws.reqCount() != 0 {
				t.Fatalf("%s made %d HTTP requests, want 0", tc.name, ws.reqCount())
			}
			var errEnv struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(errOut), &errEnv); err != nil {
				t.Fatalf("%s invalid error json: %v (%q)", tc.name, err, errOut)
			}
			if errEnv.Error.Code != tc.wantCode {
				t.Errorf("%s error code = %q, want %q", tc.name, errEnv.Error.Code, tc.wantCode)
			}
		})
	}
}

func TestWikiSpaceGetGlobalPersonalURLAndOutputFile(t *testing.T) {
	ws := newWikiSpaceTestServer(t)
	cfgPath := writeWikiSpaceConfig(t, ws.srv.URL)
	tmp := t.TempDir()

	// Global space DEV card output.
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "DEV")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space get DEV failed: code=%d out=%q err=%q", code, out, errOut)
	}
	wantDEV := strings.Join([]string{
		"[personal · " + config.DisplayHost(ws.srv.URL) + "]",
		"Space DEV: Development",
		"Type: global | Status: current",
		"Homepage: 100 (Home)",
		"Labels: engineering, docs",
		"URL: " + ws.srv.URL + "/display/DEV",
		"---",
		"Development space description.",
		"",
	}, "\n")
	if out != wantDEV {
		t.Fatalf("wiki space get DEV mismatch:\n--- got ---\n%s\n--- want ---\n%s", out, wantDEV)
	}

	// Personal space ~jdoe: verifies exact request path and empty description/homepage/labels rendering.
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "~jdoe")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space get ~jdoe failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if gotPath := ws.lastReq().Path; gotPath != "/rest/api/space/~jdoe" {
		t.Errorf("request path = %q, want /rest/api/space/~jdoe", gotPath)
	}
	wantPersonal := strings.Join([]string{
		"[personal · " + config.DisplayHost(ws.srv.URL) + "]",
		"Space ~jdoe: Jane Doe",
		"Type: personal | Status: current",
		"Homepage: —",
		"Labels: —",
		"URL: " + ws.srv.URL + "/display/~jdoe",
		"Description: —",
		"",
	}, "\n")
	if out != wantPersonal {
		t.Fatalf("wiki space get ~jdoe mismatch:\n--- got ---\n%s\n--- want ---\n%s", out, wantPersonal)
	}
	if strings.Contains(out, "---") {
		t.Errorf("empty description should not render '---':\n%s", out)
	}

	// Homepage with ID only (no title) renders "Homepage: <id>" without empty parentheses.
	ws.mu.Lock()
	ws.spaces["DEV"].HomepageTitle = ""
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "DEV")
	ws.mu.Lock()
	ws.spaces["DEV"].HomepageTitle = "Home"
	ws.mu.Unlock()
	if code != 0 || errOut != "" || !strings.Contains(out, "Homepage: 100\n") {
		t.Errorf("expected ID-only homepage line 'Homepage: 100', got code=%d out=%q err=%q", code, out, errOut)
	}

	// Space URL with two profiles and no default selects profile 2 via URL rule #2.
	ws2 := newWikiSpaceTestServer(t)
	ws2.mu.Lock()
	ws2.spaces["DEV"].Name = "Development Work"
	ws2.mu.Unlock()

	twoCfgPath := filepath.Join(tmp, "two-profiles.yaml")
	twoCfg := config.Empty(twoCfgPath)
	twoCfg.Profiles["personal"] = config.Profile{Confluence: ws.srv.URL}
	twoCfg.Profiles["work"] = config.Profile{Confluence: ws2.srv.URL}
	twoCfg.ProfileOrder = []string{"personal", "work"}
	twoCfg.Instances[ws.srv.URL] = config.Instance{Token: config.NewSecret("tok1")}
	twoCfg.Instances[ws2.srv.URL] = config.Instance{Token: config.NewSecret("tok2")}
	twoCfg.InstanceOrder = []string{ws.srv.URL, ws2.srv.URL}
	if err := twoCfg.Save(); err != nil {
		t.Fatalf("save two-profiles cfg: %v", err)
	}

	ws.resetReqs()
	ws2.resetReqs()
	code, out, errOut = runCLI(t, twoCfgPath, tmp, "", nil, "wiki", "space", "get", ws2.srv.URL+"/display/DEV")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space get <wiki2URL>/display/DEV failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if ws.reqCount() != 0 || ws2.reqCount() != 1 {
		t.Fatalf("expected request only to profile 2: ws1=%d ws2=%d", ws.reqCount(), ws2.reqCount())
	}
	wantWorkHeader := "[work · " + config.DisplayHost(ws2.srv.URL) + "]"
	if !strings.HasPrefix(out, wantWorkHeader+"\n") || !strings.Contains(out, "Space DEV: Development Work\n") {
		t.Errorf("unexpected profile 2 output:\n%s", out)
	}

	// --json output for DEV and ~jdoe (labels always [] never null).
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "DEV", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space get DEV --json failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var devEnv map[string]any
	if err := json.Unmarshal([]byte(out), &devEnv); err != nil {
		t.Fatalf("unmarshal DEV json: %v\n%s", err, out)
	}
	if devEnv["schema_version"] != float64(1) || devEnv["profile"] != "personal" || devEnv["instance"] != ws.srv.URL {
		t.Fatalf("unexpected DEV envelope: %+v", devEnv)
	}
	devData := devEnv["data"].(map[string]any)
	if devData["key"] != "DEV" || devData["description"] != "Development space description." || devData["url"] != ws.srv.URL+"/display/DEV" {
		t.Errorf("unexpected DEV data: %+v", devData)
	}
	hp, ok := devData["homepage"].(map[string]any)
	if !ok || hp["id"] != "100" || hp["title"] != "Home" {
		t.Errorf("unexpected DEV homepage: %+v", devData["homepage"])
	}
	if labels, ok := devData["labels"].([]any); !ok || len(labels) != 2 {
		t.Errorf("unexpected DEV labels: %+v", devData["labels"])
	}

	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "~jdoe", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space get ~jdoe --json failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, `"labels":[]`) || !strings.Contains(out, `"homepage":null`) {
		t.Errorf("expected empty labels array and null homepage in ~jdoe JSON:\n%s", out)
	}

	// -o FILE in text and --json modes writes full output to file with 0600 perms.
	txtFile := filepath.Join(tmp, "space-dev.txt")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "DEV", "-o", txtFile)
	if code != 0 || errOut != "" || !strings.Contains(out, "written: "+txtFile) {
		t.Fatalf("wiki space get -o failed: code=%d out=%q err=%q", code, out, errOut)
	}
	rawTxt, err := os.ReadFile(txtFile)
	if err != nil {
		t.Fatalf("read %s: %v", txtFile, err)
	}
	if string(rawTxt) != wantDEV {
		t.Errorf("written text file mismatch:\n--- got ---\n%s\n--- want ---\n%s", string(rawTxt), wantDEV)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(txtFile); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("get -o text mode = %v err=%v, want 0600", fi.Mode().Perm(), err)
		}
	}

	jsonFile := filepath.Join(tmp, "space-dev.json")
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "DEV", "--json", "-o", jsonFile)
	if code != 0 || errOut != "" {
		t.Fatalf("wiki space get --json -o failed: code=%d out=%q err=%q", code, out, errOut)
	}
	var getOutEnv map[string]any
	if err := json.Unmarshal([]byte(out), &getOutEnv); err != nil {
		t.Fatalf("unmarshal get -o stdout: %v\n%s", err, out)
	}
	getOutData := getOutEnv["data"].(map[string]any)
	if getOutData["written"] != jsonFile || getOutData["bytes"].(float64) <= 0 {
		t.Fatalf("unexpected get -o stdout data: %+v", getOutData)
	}
	rawJSON, err := os.ReadFile(jsonFile)
	if err != nil {
		t.Fatalf("read %s: %v", jsonFile, err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(jsonFile); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("get -o json mode = %v err=%v, want 0600", fi.Mode().Perm(), err)
		}
	}
	var savedSpaceEnv map[string]any
	if err := json.Unmarshal(rawJSON, &savedSpaceEnv); err != nil {
		t.Fatalf("unmarshal saved space json: %v\n%s", err, string(rawJSON))
	}
	savedData := savedSpaceEnv["data"].(map[string]any)
	if savedSpaceEnv["schema_version"] != float64(1) || savedData["key"] != "DEV" || savedData["description"] != "Development space description." {
		t.Errorf("unexpected saved space json: %+v", savedSpaceEnv)
	}

	// Missing space NOPE exits 4.
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "NOPE")
	if code != output.ExitNotFound {
		t.Fatalf("missing space NOPE exit = %d, want %d (err=%q)", code, output.ExitNotFound, errOut)
	}

	// Invalid target DEV:Home and empty target "" exit 2 with 0 HTTP requests.
	for _, badTarget := range []string{"DEV:Home", ""} {
		ws.resetReqs()
		code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", badTarget, "--json")
		if code != output.ExitUsage {
			t.Fatalf("invalid target %q exit = %d, want %d (err=%q)", badTarget, code, output.ExitUsage, errOut)
		}
		if ws.reqCount() != 0 {
			t.Fatalf("invalid target %q made %d HTTP requests, want 0", badTarget, ws.reqCount())
		}
		if !strings.Contains(errOut, `"code":"invalid_confluence_space_target"`) {
			t.Errorf("invalid target %q expected invalid_confluence_space_target error code, got %q", badTarget, errOut)
		}
	}

	// -o - is rejected with exit 2.
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "get", "DEV", "-o", "-")
	if code != output.ExitUsage {
		t.Errorf("wiki space get -o - exit = %d, want %d", code, output.ExitUsage)
	}
}
