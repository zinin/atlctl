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
	srv                   *httptest.Server
	mu                    sync.Mutex
	spaces                map[string]*mockSpace
	spaceOrder            []string
	pages                 map[string]*mockSpacePage
	shortLinks            map[string]string
	allReqs               []recordedReq
	mutations             []recordedReq
	failMutate            bool
	failWriteStatus       int
	failGetStatus         int
	omitPutHomepage       bool
	putExpandableHomepage bool
	createHomepageID      string
	listPageCap           int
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
			"300": {ID: "300", Type: "blogpost", SpaceKey: "DEV", Title: "Release Blog"},
		},
		shortLinks: map[string]string{
			"AbCd12": "/pages/viewpage.action?pageId=101",
		},
		createHomepageID: "500",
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
			if ws.failWriteStatus > 0 {
				status := ws.failWriteStatus
				ws.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"message":"echoed auth: ` + r.Header.Get("Authorization") + `"}`))
				return
			}
		}

		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/x/") {
			code := strings.TrimPrefix(r.URL.Path, "/x/")
			loc, ok := ws.shortLinks[code]
			ws.mu.Unlock()
			if !ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"short link not found"}`))
				return
			}
			w.Header().Set("Location", loc)
			w.WriteHeader(http.StatusFound)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/space":
			ws.handleListSpacesLocked(w, r)
			ws.mu.Unlock()
			return
		case r.Method == http.MethodPost && (r.URL.Path == "/rest/api/space" || r.URL.Path == "/rest/api/space/_private"):
			ws.handleCreateSpaceLocked(w, bodyBytes)
			ws.mu.Unlock()
			return
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/space/"):
			if ws.failGetStatus > 0 {
				status := ws.failGetStatus
				ws.mu.Unlock()
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"message":"get space failed"}`))
				return
			}
			key := strings.TrimPrefix(r.URL.Path, "/rest/api/space/")
			ws.handleGetSpaceLocked(w, key)
			ws.mu.Unlock()
			return
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/rest/api/space/"):
			key := strings.TrimPrefix(r.URL.Path, "/rest/api/space/")
			ws.handleUpdateSpaceLocked(w, key, bodyBytes)
			ws.mu.Unlock()
			return
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content":
			ws.handleFindPageByTitleLocked(w, r)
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

func (ws *wikiSpaceTestServer) handleCreateSpaceLocked(w http.ResponseWriter, bodyBytes []byte) {
	var req struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Description struct {
			Plain struct {
				Value          string `json:"value"`
				Representation string `json:"representation"`
			} `json:"plain"`
		} `json:"description"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"invalid json"}`))
		return
	}
	if ws.lookupSpaceLocked(req.Key) != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"space already exists"}`))
		return
	}
	hpID := ws.createHomepageID
	if hpID == "" {
		hpID = "500"
	}
	hpTitle := req.Name + " Home"
	sp := &mockSpace{
		ID:            1000 + int64(len(ws.spaces)+1),
		Key:           req.Key,
		Name:          req.Name,
		Type:          "global",
		Status:        "current",
		Description:   req.Description.Plain.Value,
		HomepageID:    hpID,
		HomepageTitle: hpTitle,
		Labels:        []string{},
	}
	ws.spaces[sp.Key] = sp
	ws.spaceOrder = append(ws.spaceOrder, sp.Key)
	ws.pages[hpID] = &mockSpacePage{ID: hpID, Type: "page", SpaceKey: sp.Key, Title: hpTitle}
	_ = json.NewEncoder(w).Encode(encodeMockSpaceDetails(sp))
}

func (ws *wikiSpaceTestServer) handleUpdateSpaceLocked(w http.ResponseWriter, key string, bodyBytes []byte) {
	sp := ws.lookupSpaceLocked(key)
	if sp == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No space found with key : ` + key + `"}`))
		return
	}
	var req struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Description *struct {
			Plain *struct {
				Value          string `json:"value"`
				Representation string `json:"representation"`
			} `json:"plain"`
		} `json:"description"`
		Homepage *struct {
			ID string `json:"id"`
		} `json:"homepage"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"invalid json"}`))
		return
	}
	sp.Name = req.Name
	if req.Description != nil && req.Description.Plain != nil {
		sp.Description = req.Description.Plain.Value
	}
	if req.Homepage != nil && strings.TrimSpace(req.Homepage.ID) != "" {
		sp.HomepageID = strings.TrimSpace(req.Homepage.ID)
		if pg, ok := ws.pages[sp.HomepageID]; ok {
			sp.HomepageTitle = pg.Title
		} else {
			sp.HomepageTitle = ""
		}
	}
	resp := encodeMockSpaceDetails(sp)
	if ws.omitPutHomepage {
		delete(resp, "homepage")
	} else if ws.putExpandableHomepage && sp.HomepageID != "" {
		delete(resp, "homepage")
		resp["_expandable"] = map[string]any{
			"homepage": "/rest/api/content/" + sp.HomepageID,
		}
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func encodeMockSpacePage(pg *mockSpacePage) map[string]any {
	return map[string]any{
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
	}
}

func (ws *wikiSpaceTestServer) handleFindPageByTitleLocked(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	spaceKey := q.Get("spaceKey")
	title := q.Get("title")
	typ := q.Get("type")
	results := make([]map[string]any, 0, 1)
	for _, pg := range ws.pages {
		if strings.EqualFold(pg.SpaceKey, spaceKey) && pg.Title == title && (typ == "" || pg.Type == typ) {
			results = append(results, encodeMockSpacePage(pg))
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
}

func (ws *wikiSpaceTestServer) handleGetPageLocked(w http.ResponseWriter, id string) {
	pg, ok := ws.pages[id]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No content found with id : ` + id + `"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(encodeMockSpacePage(pg))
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

func (ws *wikiSpaceTestServer) mutationCount() int {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return len(ws.mutations)
}

func (ws *wikiSpaceTestServer) lastMutation() recordedReq {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if len(ws.mutations) == 0 {
		return recordedReq{}
	}
	return ws.mutations[len(ws.mutations)-1]
}

func (ws *wikiSpaceTestServer) resetReqs() {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.allReqs = nil
	ws.mutations = nil
}

func writeWikiSpaceConfig(t *testing.T, wikiURL string) string {
	t.Helper()
	return writeWikiSpaceConfigOpts(t, wikiURL, false, "tok")
}

func writeWikiSpaceConfigOpts(t *testing.T, wikiURL string, readOnly bool, token string) string {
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
	cfg.Instances[wikiURL] = config.Instance{
		Token:    config.NewSecret(token),
		ReadOnly: readOnly,
	}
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
		fi, err := os.Stat(txtFile)
		if err != nil {
			t.Fatalf("stat %s: %v", txtFile, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("text -o file mode = %v, want 0600", fi.Mode().Perm())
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
		fi, err := os.Stat(jsonFile)
		if err != nil {
			t.Fatalf("stat %s: %v", jsonFile, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("json -o file mode = %v, want 0600", fi.Mode().Perm())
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
		fi, err := os.Stat(txtFile)
		if err != nil {
			t.Fatalf("stat %s: %v", txtFile, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("get -o text mode = %v, want 0600", fi.Mode().Perm())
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
		fi, err := os.Stat(jsonFile)
		if err != nil {
			t.Fatalf("stat %s: %v", jsonFile, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("get -o json mode = %v, want 0600", fi.Mode().Perm())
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

func parseCLIErrorCode(t *testing.T, errOut string) (string, string) {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(errOut), &env); err != nil {
		t.Fatalf("unmarshal error JSON: %v (raw=%q)", err, errOut)
	}
	return env.Error.Code, env.Error.Message
}

func TestWikiSpaceCreateValidationGuardsPreviewAndApply(t *testing.T) {
	ws := newWikiSpaceTestServer(t)
	cfgPath := writeWikiSpaceConfig(t, ws.srv.URL)
	tmp := t.TempDir()

	descFile := filepath.Join(tmp, "desc.txt")
	if err := os.WriteFile(descFile, []byte("Description from file.\r\nSecond line."), 0o600); err != nil {
		t.Fatal(err)
	}
	badUTF8File := filepath.Join(tmp, "bad-utf8.txt")
	if err := os.WriteFile(badUTF8File, []byte{0xff, 0xfe, 0xfd}, 0o600); err != nil {
		t.Fatal(err)
	}

	// Invalid --key, missing --name, conflicting description flags, invalid UTF-8 -> exit 2, 0 HTTP calls.
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode string
	}{
		{"personal_key", []string{"wiki", "space", "create", "--key", "~user", "--name", "N", "--json"}, "invalid_space_key"},
		{"hyphen_key", []string{"wiki", "space", "create", "--key", "DEV-1", "--name", "N", "--json"}, "invalid_space_key"},
		{"empty_key", []string{"wiki", "space", "create", "--key", "", "--name", "N", "--json"}, "invalid_space_key"},
		{"missing_key", []string{"wiki", "space", "create", "--name", "N", "--json"}, "invalid_space_key"},
		{"too_long_key", []string{"wiki", "space", "create", "--key", strings.Repeat("A", 256), "--name", "N", "--json"}, "invalid_space_key"},
		{"missing_name", []string{"wiki", "space", "create", "--key", "NEW1", "--json"}, "missing_name"},
		{"blank_name", []string{"wiki", "space", "create", "--key", "NEW1", "--name", "   ", "--json"}, "missing_name"},
		{"conflicting_desc", []string{"wiki", "space", "create", "--key", "NEW1", "--name", "N", "--description", "inline", "--description-file", descFile, "--json"}, "conflicting_flags"},
		{"invalid_utf8_desc", []string{"wiki", "space", "create", "--key", "NEW1", "--name", "N", "--description-file", badUTF8File, "--json"}, "invalid_utf8"},
		{"empty_desc_file", []string{"wiki", "space", "create", "--key", "NEW1", "--name", "N", "--description-file", "", "--json"}, "invalid_description_file"},
		{"blank_desc_file", []string{"wiki", "space", "create", "--key", "NEW1", "--name", "N", "--description-file", "   ", "--json"}, "invalid_description_file"},
		{"output_flag_rejected", []string{"wiki", "space", "create", "--key", "NEW1", "--name", "N", "-o", filepath.Join(tmp, "out.txt"), "--json"}, "unsupported_output_flag"},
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
			gotCode, _ := parseCLIErrorCode(t, errOut)
			if gotCode != tc.wantCode {
				t.Errorf("%s error code = %q, want %q", tc.name, gotCode, tc.wantCode)
			}
		})
	}

	// read_only: true -> exit 5, 0 HTTP calls (before pre-check & preview).
	roCfg := writeWikiSpaceConfigOpts(t, ws.srv.URL, true, "tok")
	for _, extra := range [][]string{{}, {"--yes"}} {
		ws.resetReqs()
		args := append([]string{"wiki", "space", "create", "--key", "NEW1", "--name", "New Space", "--json"}, extra...)
		code, _, errOut := runCLI(t, roCfg, tmp, "", nil, args...)
		if code != output.ExitPermission {
			t.Fatalf("read_only %v exit = %d, want %d (err=%q)", extra, code, output.ExitPermission, errOut)
		}
		if ws.reqCount() != 0 {
			t.Fatalf("read_only %v made %d HTTP requests, want 0", extra, ws.reqCount())
		}
		gotCode, _ := parseCLIErrorCode(t, errOut)
		if gotCode != "read_only" {
			t.Errorf("read_only error code = %q, want read_only", gotCode)
		}
	}

	// Duplicate key (--key DEV) -> exit 6 (space_already_exists), 0 POSTs.
	ws.mu.Lock()
	ws.failMutate = true
	ws.mu.Unlock()
	ws.resetReqs()
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "create", "--key", "DEV", "--name", "Dup", "--json")
	if code != output.ExitConflict {
		t.Fatalf("duplicate key exit = %d, want %d (err=%q)", code, output.ExitConflict, errOut)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("duplicate key made %d mutations, want 0", ws.mutationCount())
	}
	if gotCode, _ := parseCLIErrorCode(t, errOut); gotCode != "space_already_exists" {
		t.Errorf("duplicate key error code = %q, want space_already_exists", gotCode)
	}

	// Non-404 pre-check errors must propagate (403 -> exit 5, 500 -> exit 7), 0 POSTs.
	for _, tc := range []struct {
		status   int
		wantExit int
	}{
		{http.StatusForbidden, output.ExitPermission},
		{http.StatusInternalServerError, output.ExitNetwork},
	} {
		ws.mu.Lock()
		ws.failGetStatus = tc.status
		ws.mu.Unlock()
		ws.resetReqs()
		code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "create", "--key", "NEW1", "--name", "New Space")
		ws.mu.Lock()
		ws.failGetStatus = 0
		ws.mu.Unlock()
		if code != tc.wantExit {
			t.Fatalf("pre-check HTTP %d exit = %d, want %d (err=%q)", tc.status, code, tc.wantExit, errOut)
		}
		if ws.mutationCount() != 0 {
			t.Fatalf("pre-check HTTP %d made %d mutations, want 0", tc.status, ws.mutationCount())
		}
	}

	// Preview without --yes (text & --json): exit 10, 0 POSTs.
	ws.resetReqs()
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "create", "--key", "NEW1", "--name", "New Space", "--description", "My description")
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("create preview text exit=%d err=%q (out=%q)", code, errOut, out)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("create preview made %d mutations, want 0", ws.mutationCount())
	}
	for _, want := range []string{
		"PREVIEW",
		"Operation: create space NEW1 (New Space)",
		"Key: NEW1 | Name: New Space | Visibility: public",
		"Description (1 line):",
		"| My description",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("create preview text missing %q:\n%s", want, out)
		}
	}

	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "create", "--key", "NEW1", "--name", "New Space", "--description", "My description", "--json")
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("create preview --json exit=%d err=%q (out=%q)", code, errOut, out)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("create preview --json made %d mutations, want 0", ws.mutationCount())
	}
	if !strings.Contains(out, `"warnings":[]`) {
		t.Errorf("expected empty warnings array [] in preview JSON:\n%s", out)
	}
	var prevEnv map[string]any
	if err := json.Unmarshal([]byte(out), &prevEnv); err != nil {
		t.Fatalf("unmarshal create preview json: %v\n%s", err, out)
	}
	prevData := prevEnv["data"].(map[string]any)
	if prevData["preview"] != true || prevData["operation"] != "create space NEW1 (New Space)" {
		t.Errorf("unexpected preview data: %+v", prevData)
	}
	prevTarget := prevData["target"].(map[string]any)
	if prevTarget["key"] != "NEW1" || prevTarget["name"] != "New Space" || prevTarget["private"] != false {
		t.Errorf("unexpected preview target: %+v", prevTarget)
	}
	prevChanges := prevData["changes"].(map[string]any)
	if prevChanges["key"] != "NEW1" || prevChanges["name"] != "New Space" || prevChanges["private"] != false || prevChanges["description"] != "My description" {
		t.Errorf("unexpected preview changes: %+v", prevChanges)
	}

	// Private preview shows private operation and visibility without mutating.
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "create", "--key", "PRIV1", "--name", "Private Space", "--private")
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("private create preview exit=%d err=%q (out=%q)", code, errOut, out)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("private create preview made %d mutations, want 0", ws.mutationCount())
	}
	if !strings.Contains(out, "Operation: create private space PRIV1 (Private Space)") ||
		!strings.Contains(out, "Key: PRIV1 | Name: Private Space | Visibility: private") {
		t.Errorf("unexpected private preview text:\n%s", out)
	}

	// Allow mutations for --yes tests.
	ws.mu.Lock()
	ws.failMutate = false
	ws.mu.Unlock()

	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": stateDir,
	}

	// --yes public space with --description-file (file).
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"wiki", "space", "create", "--key", "NEW1", "--name", "New Space", "--description-file", descFile, "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("create --yes (file) failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut := ws.lastMutation()
	if mut.Method != http.MethodPost || mut.Path != "/rest/api/space" {
		t.Fatalf("unexpected mutation: %+v", mut)
	}
	if !strings.Contains(mut.Body, `"value":"Description from file.\nSecond line."`) {
		t.Errorf("expected LF-normalized description in POST body, got %s", mut.Body)
	}
	for _, want := range []string{
		"Created space NEW1: New Space\n",
		"Homepage: 500 (New Space Home)\n",
		"URL: " + ws.srv.URL + "/display/NEW1\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("create --yes text missing %q:\n%s", want, out)
		}
	}

	// --yes public space with --description-file - (stdin) + --json.
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "Stdin description.\n", env,
		"wiki", "space", "create", "--key", "NEW2", "--name", "New Space 2", "--description-file", "-", "--yes", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("create --yes (stdin --json) failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut = ws.lastMutation()
	if mut.Method != http.MethodPost || mut.Path != "/rest/api/space" {
		t.Fatalf("unexpected stdin mutation: %+v", mut)
	}
	var stdinPayload map[string]any
	if err := json.Unmarshal([]byte(mut.Body), &stdinPayload); err != nil {
		t.Fatalf("unmarshal stdin POST body: %v", err)
	}
	stdinDesc, ok := stdinPayload["description"].(map[string]any)
	if !ok {
		t.Fatalf("missing description in stdin POST body: %s", mut.Body)
	}
	stdinPlain, ok := stdinDesc["plain"].(map[string]any)
	if !ok || stdinPlain["value"] != "Stdin description.\n" || stdinPlain["representation"] != "plain" {
		t.Errorf("expected stdin description.plain.value=%q, got %+v (body=%s)", "Stdin description.\n", stdinPlain, mut.Body)
	}
	var createEnv map[string]any
	if err := json.Unmarshal([]byte(out), &createEnv); err != nil {
		t.Fatalf("unmarshal create --json: %v\n%s", err, out)
	}
	createData := createEnv["data"].(map[string]any)
	if createData["journal"] != true {
		t.Errorf("expected data.journal=true, got %+v", createData)
	}
	createRes := createData["result"].(map[string]any)
	hp, ok := createRes["homepage"].(map[string]any)
	if !ok || hp["id"] != "500" || hp["title"] != "New Space 2 Home" {
		t.Errorf("expected data.result.homepage.id==500, got %+v", createRes["homepage"])
	}
	if createRes["key"] != "NEW2" || createRes["private"] != false {
		t.Errorf("unexpected create result: %+v", createRes)
	}

	// --yes --private hits POST /rest/api/space/_private and logs private:true, homepage_id:500 to journal.jsonl.
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"wiki", "space", "create", "--key", "PRIV1", "--name", "Private Space", "--private", "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("create --yes --private failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut = ws.lastMutation()
	if mut.Method != http.MethodPost || mut.Path != "/rest/api/space/_private" {
		t.Fatalf("expected POST /rest/api/space/_private, got %+v", mut)
	}
	if !strings.Contains(out, "Created private space PRIV1: Private Space\n") {
		t.Errorf("expected 'Created private space' in stdout:\n%s", out)
	}
	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal %s: %v", journalPath, err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawJournal)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 journal lines, got %d:\n%s", len(lines), string(rawJournal))
	}
	var lastJ struct {
		Command string         `json:"command"`
		Target  string         `json:"target"`
		Result  string         `json:"result"`
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &lastJ); err != nil {
		t.Fatalf("unmarshal last journal entry: %v", err)
	}
	if lastJ.Command != "wiki space create" || lastJ.Target != "PRIV1" || lastJ.Result != "ok" {
		t.Errorf("unexpected journal header: %+v", lastJ)
	}
	if lastJ.Details["space_key"] != "PRIV1" || lastJ.Details["private"] != true || lastJ.Details["homepage_id"] != "500" {
		t.Errorf("unexpected private create journal details: %+v", lastJ.Details)
	}
}

func TestWikiSpaceUpdateValidationNoOpPreviewApplyAndCrossInstance(t *testing.T) {
	ws := newWikiSpaceTestServer(t)
	cfgPath := writeWikiSpaceConfig(t, ws.srv.URL)
	tmp := t.TempDir()

	descFile := filepath.Join(tmp, "upd.txt")
	if err := os.WriteFile(descFile, []byte("from file"), 0o600); err != nil {
		t.Fatal(err)
	}
	badUTF8File := filepath.Join(tmp, "bad.txt")
	if err := os.WriteFile(badUTF8File, []byte{0xff, 0xfe}, 0o600); err != nil {
		t.Fatal(err)
	}

	// Validation errors -> exit 2, 0 HTTP calls.
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode string
	}{
		{"no_updates", []string{"wiki", "space", "update", "DEV", "--json"}, "no_updates"},
		{"empty_name", []string{"wiki", "space", "update", "DEV", "--name", "", "--json"}, "invalid_name"},
		{"blank_name", []string{"wiki", "space", "update", "DEV", "--name", "   ", "--json"}, "invalid_name"},
		{"empty_name_before_missing_desc_file", []string{"wiki", "space", "update", "DEV", "--name", "", "--description-file", filepath.Join(tmp, "nonexistent.txt"), "--json"}, "invalid_name"},
		{"empty_homepage", []string{"wiki", "space", "update", "DEV", "--homepage", "", "--json"}, "invalid_homepage"},
		{"blank_homepage", []string{"wiki", "space", "update", "DEV", "--homepage", "   ", "--json"}, "invalid_homepage"},
		{"empty_homepage_before_missing_desc_file", []string{"wiki", "space", "update", "DEV", "--homepage", "", "--description-file", filepath.Join(tmp, "nonexistent.txt"), "--json"}, "invalid_homepage"},
		{"conflicting_desc", []string{"wiki", "space", "update", "DEV", "--description", "a", "--description-file", descFile, "--json"}, "conflicting_flags"},
		{"invalid_utf8", []string{"wiki", "space", "update", "DEV", "--description-file", badUTF8File, "--json"}, "invalid_utf8"},
		{"empty_desc_file_only", []string{"wiki", "space", "update", "DEV", "--description-file", "", "--json"}, "invalid_description_file"},
		{"name_with_empty_desc_file", []string{"wiki", "space", "update", "DEV", "--name", "X", "--description-file", "", "--json"}, "invalid_description_file"},
		{"desc_with_blank_desc_file", []string{"wiki", "space", "update", "DEV", "--description", "a", "--description-file", "   ", "--json"}, "invalid_description_file"},
		{"output_flag_rejected", []string{"wiki", "space", "update", "DEV", "--name", "X", "-o", filepath.Join(tmp, "u.txt"), "--json"}, "unsupported_output_flag"},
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
			gotCode, _ := parseCLIErrorCode(t, errOut)
			if gotCode != tc.wantCode {
				t.Errorf("%s error code = %q, want %q", tc.name, gotCode, tc.wantCode)
			}
		})
	}

	// read_only: true -> exit 5, 0 HTTP calls.
	roCfg := writeWikiSpaceConfigOpts(t, ws.srv.URL, true, "tok")
	for _, extra := range [][]string{{}, {"--yes"}} {
		ws.resetReqs()
		args := append([]string{"wiki", "space", "update", "DEV", "--name", "New", "--json"}, extra...)
		code, _, errOut := runCLI(t, roCfg, tmp, "", nil, args...)
		if code != output.ExitPermission {
			t.Fatalf("read_only %v exit = %d, want %d (err=%q)", extra, code, output.ExitPermission, errOut)
		}
		if ws.reqCount() != 0 {
			t.Fatalf("read_only %v made %d HTTP requests, want 0", extra, ws.reqCount())
		}
		if gotCode, _ := parseCLIErrorCode(t, errOut); gotCode != "read_only" {
			t.Errorf("read_only error code = %q, want read_only", gotCode)
		}
	}

	// Missing space NOPE -> exit 4.
	ws.mu.Lock()
	ws.failMutate = true
	ws.mu.Unlock()
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "update", "NOPE", "--name", "X")
	if code != output.ExitNotFound {
		t.Fatalf("missing space NOPE exit = %d, want %d (err=%q)", code, output.ExitNotFound, errOut)
	}

	// --homepage in another space (OLD page 200) -> exit 2 (homepage_wrong_space), 0 PUTs.
	ws.resetReqs()
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "update", "DEV", "--homepage", "200", "--json")
	if code != output.ExitUsage {
		t.Fatalf("wrong space homepage exit = %d, want %d (err=%q)", code, output.ExitUsage, errOut)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("wrong space homepage made %d mutations, want 0", ws.mutationCount())
	}
	if gotCode, _ := parseCLIErrorCode(t, errOut); gotCode != "homepage_wrong_space" {
		t.Errorf("wrong space homepage error code = %q, want homepage_wrong_space", gotCode)
	}

	// --homepage pointing to a blogpost (300) -> exit 2 (not_a_page), 0 PUTs.
	ws.resetReqs()
	code, _, errOut = runCLI(t, cfgPath, tmp, "", nil, "wiki", "space", "update", "DEV", "--homepage", "300", "--json")
	if code != output.ExitUsage {
		t.Fatalf("blogpost homepage exit = %d, want %d (err=%q)", code, output.ExitUsage, errOut)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("blogpost homepage made %d mutations, want 0", ws.mutationCount())
	}
	if gotCode, _ := parseCLIErrorCode(t, errOut); gotCode != "not_a_page" {
		t.Errorf("blogpost homepage error code = %q, want not_a_page", gotCode)
	}

	// Cross-instance URL mismatch and asymmetric URL with ambiguous profile.
	ws2 := newWikiSpaceTestServer(t)
	twoCfgPath := filepath.Join(tmp, "two.yaml")
	twoCfg := config.Empty(twoCfgPath)
	twoCfg.Profiles["personal"] = config.Profile{Confluence: ws.srv.URL}
	twoCfg.Profiles["work"] = config.Profile{Confluence: ws2.srv.URL}
	twoCfg.ProfileOrder = []string{"personal", "work"}
	twoCfg.Instances[ws.srv.URL] = config.Instance{Token: config.NewSecret("tok1")}
	twoCfg.Instances[ws2.srv.URL] = config.Instance{Token: config.NewSecret("tok2")}
	twoCfg.InstanceOrder = []string{ws.srv.URL, ws2.srv.URL}
	if err := twoCfg.Save(); err != nil {
		t.Fatalf("save two cfg: %v", err)
	}

	ws.resetReqs()
	ws2.resetReqs()
	code, _, errOut = runCLI(t, twoCfgPath, tmp, "", nil,
		"wiki", "space", "update", ws.srv.URL+"/display/DEV",
		"--homepage", ws2.srv.URL+"/pages/viewpage.action?pageId=200", "--json")
	if code != output.ExitConfig {
		t.Fatalf("cross-instance homepage exit = %d, want %d (err=%q)", code, output.ExitConfig, errOut)
	}
	if ws.reqCount() != 0 || ws2.reqCount() != 0 {
		t.Fatalf("cross-instance made HTTP calls: ws=%d ws2=%d", ws.reqCount(), ws2.reqCount())
	}
	gotCode, gotMsg := parseCLIErrorCode(t, errOut)
	if gotCode != "cross_instance_homepage" {
		t.Errorf("cross-instance error code = %q, want cross_instance_homepage", gotCode)
	}
	if strings.Contains(strings.ToLower(gotMsg), "moves") {
		t.Errorf("cross-instance message must not mention 'moves': %q", gotMsg)
	}

	// Asymmetric URL with ambiguous profile (two profiles, no default): exit 3, profile_unresolved.
	ws.resetReqs()
	ws2.resetReqs()
	code, _, errOut = runCLI(t, twoCfgPath, tmp, "", nil,
		"wiki", "space", "update", "DEV",
		"--homepage", ws2.srv.URL+"/pages/viewpage.action?pageId=200", "--json")
	if code != output.ExitConfig {
		t.Fatalf("asymmetric ambiguous exit = %d, want %d (err=%q)", code, output.ExitConfig, errOut)
	}
	if ws.reqCount() != 0 || ws2.reqCount() != 0 {
		t.Fatalf("asymmetric ambiguous made HTTP calls: ws=%d ws2=%d", ws.reqCount(), ws2.reqCount())
	}
	if gotCode, _ = parseCLIErrorCode(t, errOut); gotCode != "profile_unresolved" {
		t.Errorf("asymmetric ambiguous error code = %q, want profile_unresolved", gotCode)
	}

	// Review Focus #4 (no-op with CRLF vs LF): exit 0, "No changes.", changed:false, journal:false, 0 PUTs, no journal file.
	ws.mu.Lock()
	ws.spaces["DEV"].Description = "Line 1\r\nLine 2"
	ws.mu.Unlock()
	noopState := filepath.Join(tmp, "noop-state")
	noopEnv := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "noop-cache"),
		"XDG_STATE_HOME": noopState,
	}
	ws.resetReqs()
	code, out, errOut := runCLI(t, cfgPath, tmp, "", noopEnv,
		"wiki", "space", "update", "DEV", "--description", "Line 1\nLine 2", "--yes")
	if code != 0 || errOut != "" || !strings.Contains(out, "No changes.") {
		t.Fatalf("CRLF/LF no-op text failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("CRLF/LF no-op made %d mutations, want 0", ws.mutationCount())
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", noopEnv,
		"wiki", "space", "update", "DEV", "--description", "Line 1\nLine 2", "--yes", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("CRLF/LF no-op --json failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("CRLF/LF no-op --json made %d mutations, want 0", ws.mutationCount())
	}
	var noopEnvJSON map[string]any
	if err := json.Unmarshal([]byte(out), &noopEnvJSON); err != nil {
		t.Fatalf("unmarshal no-op json: %v\n%s", err, out)
	}
	noopData := noopEnvJSON["data"].(map[string]any)
	noopRes := noopData["result"].(map[string]any)
	if noopRes["changed"] != false || noopData["journal"] != false {
		t.Errorf("expected changed=false journal=false, got %+v", noopData)
	}
	if _, err := os.Stat(filepath.Join(noopState, "atlctl", "journal.jsonl")); !os.IsNotExist(err) {
		t.Errorf("no-op must not create journal.jsonl, stat err=%v", err)
	}

	// Review Focus #4 (trailing-newline-only edit): preview exits 10 with "(description whitespace/newline change)", --yes sends PUT and exits 0.
	ws.mu.Lock()
	ws.spaces["DEV"].Description = "Line 1"
	ws.mu.Unlock()
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "update", "DEV", "--description", "Line 1\n")
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("trailing-newline preview exit=%d err=%q out=%q", code, errOut, out)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("trailing-newline preview made %d mutations, want 0", ws.mutationCount())
	}
	if !strings.Contains(out, "(description whitespace/newline change)") {
		t.Errorf("expected trailing-newline fallback message in preview:\n%s", out)
	}
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "update", "DEV", "--description", "Line 1\n", "--json")
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("trailing-newline preview --json exit=%d err=%q out=%q", code, errOut, out)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("trailing-newline preview --json made %d mutations, want 0", ws.mutationCount())
	}
	var nlPrevEnv map[string]any
	if err := json.Unmarshal([]byte(out), &nlPrevEnv); err != nil {
		t.Fatalf("unmarshal trailing-newline preview json: %v\n%s", err, out)
	}
	nlChanges := nlPrevEnv["data"].(map[string]any)["changes"].(map[string]any)
	if nlChanges["description_whitespace_change"] != true {
		t.Errorf("expected changes.description_whitespace_change=true, got %+v", nlChanges)
	}
	ws.mu.Lock()
	ws.failMutate = false
	ws.mu.Unlock()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "update", "DEV", "--description", "Line 1\n", "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("trailing-newline --yes failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if ws.mutationCount() != 1 || ws.lastMutation().Method != http.MethodPut {
		t.Fatalf("expected 1 PUT for trailing-newline edit, got %d (%+v)", ws.mutationCount(), ws.lastMutation())
	}
	if !strings.Contains(ws.lastMutation().Body, `"value":"Line 1\n"`) {
		t.Errorf("expected trailing newline in PUT body, got %s", ws.lastMutation().Body)
	}

	// Preview without --yes (name + description + homepage changes, text & --json): exit 10, 0 PUTs.
	ws.mu.Lock()
	ws.spaces["DEV"].Name = "Development"
	ws.spaces["DEV"].Description = "Old line\n"
	ws.spaces["DEV"].HomepageID = "100"
	ws.spaces["DEV"].HomepageTitle = "Home"
	ws.failMutate = true
	ws.mu.Unlock()

	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "update", "DEV", "--name", "Engineering", "--description", "New line\n", "--homepage", "101")
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("update preview text exit=%d err=%q out=%q", code, errOut, out)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("update preview text made %d mutations, want 0", ws.mutationCount())
	}
	for _, want := range []string{
		"PREVIEW",
		"Name: Development -> Engineering\n",
		"Homepage: 100 (Home) -> 101 (Overview)\n",
		"--- current (description)\n",
		"+++ new (description)\n",
		"-Old line\n",
		"+New line\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("update preview text missing %q:\n%s", want, out)
		}
	}

	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil,
		"wiki", "space", "update", "DEV", "--name", "Engineering", "--description", "New line\n", "--homepage", "101", "--json")
	if code != output.ExitPreview || errOut != "" {
		t.Fatalf("update preview --json exit=%d err=%q out=%q", code, errOut, out)
	}
	if ws.mutationCount() != 0 {
		t.Fatalf("update preview --json made %d mutations, want 0", ws.mutationCount())
	}
	if !strings.Contains(out, `"warnings":[]`) {
		t.Errorf("expected empty warnings array [] in update preview JSON:\n%s", out)
	}
	var updPrevEnv map[string]any
	if err := json.Unmarshal([]byte(out), &updPrevEnv); err != nil {
		t.Fatalf("unmarshal update preview json: %v\n%s", err, out)
	}
	updPrevData := updPrevEnv["data"].(map[string]any)
	if updPrevData["preview"] != true {
		t.Errorf("expected data.preview=true, got %+v", updPrevData)
	}
	updChanges := updPrevData["changes"].(map[string]any)
	if updChanges["name"] != "Engineering" || updChanges["homepage_id"] != "101" || updChanges["added_lines"] != float64(1) || updChanges["removed_lines"] != float64(1) {
		t.Errorf("unexpected update preview changes: %+v", updChanges)
	}
	if diffStr, ok := updChanges["description_diff"].(string); !ok || !strings.Contains(diffStr, "+New line") {
		t.Errorf("unexpected description_diff: %+v", updChanges["description_diff"])
	}
	if _, has := updChanges["description_whitespace_change"]; has {
		t.Errorf("description_whitespace_change must be absent when the diff is non-empty: %+v", updChanges)
	}

	// Allow mutations for remaining --yes tests.
	ws.mu.Lock()
	ws.failMutate = false
	ws.mu.Unlock()

	stateDir := filepath.Join(tmp, "upd-state")
	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "upd-cache"),
		"XDG_STATE_HOME": stateDir,
	}

	// --yes name-only update: preserves existing description.plain.value and omits "homepage" from JSON payload.
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"wiki", "space", "update", "DEV", "--name", "Engineering", "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("name-only update failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut := ws.lastMutation()
	if mut.Method != http.MethodPut || mut.Path != "/rest/api/space/DEV" {
		t.Fatalf("unexpected name-only PUT: %+v", mut)
	}
	var nameOnlyPayload map[string]any
	if err := json.Unmarshal([]byte(mut.Body), &nameOnlyPayload); err != nil {
		t.Fatalf("unmarshal name-only PUT body: %v", err)
	}
	if _, hasHP := nameOnlyPayload["homepage"]; hasHP {
		t.Errorf("name-only update must NOT send homepage field, got: %s", mut.Body)
	}
	descObj := nameOnlyPayload["description"].(map[string]any)["plain"].(map[string]any)
	if descObj["value"] != "Old line\n" || descObj["representation"] != "plain" {
		t.Errorf("name-only update did not preserve description.plain.value: %+v", descObj)
	}

	// --yes clearing description (--description ""): sends description.plain.value == "" (not null).
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"wiki", "space", "update", "DEV", "--description", "", "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("clear description failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut = ws.lastMutation()
	if strings.Contains(mut.Body, `"description":null`) {
		t.Errorf("clear description must never send description:null: %s", mut.Body)
	}
	var clearPayload map[string]any
	if err := json.Unmarshal([]byte(mut.Body), &clearPayload); err != nil {
		t.Fatalf("unmarshal clear PUT body: %v", err)
	}
	clearPlain := clearPayload["description"].(map[string]any)["plain"].(map[string]any)
	if v, ok := clearPlain["value"].(string); !ok || v != "" {
		t.Errorf("expected empty string description.plain.value, got %#v (%s)", clearPlain["value"], mut.Body)
	}

	// Review Focus #5: SPACE:Title and /x/<tiny> homepage target + case-insensitive space key + unexpanded PUT response.
	ws.mu.Lock()
	ws.omitPutHomepage = true
	ws.spaces["DEV"].HomepageID = "100"
	ws.spaces["DEV"].HomepageTitle = "Home"
	ws.mu.Unlock()

	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"wiki", "space", "update", "dev", "--homepage", "DEV:Overview", "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("SPACE:Title update failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut = ws.lastMutation()
	if mut.Method != http.MethodPut || mut.Path != "/rest/api/space/DEV" {
		t.Fatalf("expected PUT /rest/api/space/DEV, got %+v", mut)
	}
	if !strings.Contains(mut.Body, `"homepage":{"id":"101"}`) {
		t.Errorf("expected homepage id 101 in PUT body, got %s", mut.Body)
	}
	if !strings.Contains(out, "Homepage: 101 (Overview)\n") {
		t.Errorf("expected 'Homepage: 101 (Overview)' even when PUT response omits homepage:\n%s", out)
	}

	// Reset homepage back to 100 and test /x/<tiny> with _expandable.homepage (ID without title) in PUT response.
	ws.mu.Lock()
	ws.omitPutHomepage = false
	ws.putExpandableHomepage = true
	ws.spaces["DEV"].HomepageID = "100"
	ws.spaces["DEV"].HomepageTitle = "Home"
	ws.mu.Unlock()

	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"wiki", "space", "update", "dev", "--homepage", ws.srv.URL+"/x/AbCd12", "--yes", "--json")
	ws.mu.Lock()
	ws.putExpandableHomepage = false
	ws.mu.Unlock()
	if code != 0 || errOut != "" {
		t.Fatalf("/x/AbCd12 update failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut = ws.lastMutation()
	if !strings.Contains(mut.Body, `"homepage":{"id":"101"}`) {
		t.Errorf("expected homepage id 101 in /x/ PUT body, got %s", mut.Body)
	}
	var tinyEnv map[string]any
	if err := json.Unmarshal([]byte(out), &tinyEnv); err != nil {
		t.Fatalf("unmarshal /x/ update json: %v\n%s", err, out)
	}
	tinyRes := tinyEnv["data"].(map[string]any)["result"].(map[string]any)
	tinyHP, ok := tinyRes["homepage"].(map[string]any)
	if !ok || tinyHP["id"] != "101" || tinyHP["title"] != "Overview" {
		t.Errorf("expected enriched homepage {id:101, title:Overview}, got %+v", tinyRes["homepage"])
	}

	// Personal space ~jdoe update hits PUT /rest/api/space/~jdoe and exits 0.
	ws.resetReqs()
	code, out, errOut = runCLI(t, cfgPath, tmp, "", env,
		"wiki", "space", "update", "~jdoe", "--name", "Jane D.", "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("personal space ~jdoe update failed: code=%d out=%q err=%q", code, out, errOut)
	}
	mut = ws.lastMutation()
	if mut.Method != http.MethodPut || mut.Path != "/rest/api/space/~jdoe" {
		t.Fatalf("expected PUT /rest/api/space/~jdoe, got %+v", mut)
	}
	if !strings.Contains(out, "Updated space ~jdoe: Jane D.\n") {
		t.Errorf("unexpected ~jdoe update output:\n%s", out)
	}

	// Verify journal.jsonl entries recorded for update calls (space_key and fields, no descriptions).
	updJournalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawUpdJournal, err := os.ReadFile(updJournalPath)
	if err != nil {
		t.Fatalf("read update journal %s: %v", updJournalPath, err)
	}
	updLines := strings.Split(strings.TrimSpace(string(rawUpdJournal)), "\n")
	if len(updLines) != 5 {
		t.Fatalf("expected 5 update journal entries, got %d:\n%s", len(updLines), string(rawUpdJournal))
	}
	var firstUpdJ struct {
		Command string `json:"command"`
		Target  string `json:"target"`
		Result  string `json:"result"`
		Details struct {
			SpaceKey string   `json:"space_key"`
			Fields   []string `json:"fields"`
		} `json:"details"`
	}
	if err := json.Unmarshal([]byte(updLines[0]), &firstUpdJ); err != nil {
		t.Fatalf("unmarshal first update journal entry: %v", err)
	}
	if firstUpdJ.Command != "wiki space update" || firstUpdJ.Target != "DEV" || firstUpdJ.Result != "ok" ||
		firstUpdJ.Details.SpaceKey != "DEV" || len(firstUpdJ.Details.Fields) != 1 || firstUpdJ.Details.Fields[0] != "name" {
		t.Errorf("unexpected first update journal entry: %+v", firstUpdJ)
	}
}

func TestWikiSpaceUpdateDescriptionFileAndStdin(t *testing.T) {
	ws := newWikiSpaceTestServer(t)
	cfgPath := writeWikiSpaceConfig(t, ws.srv.URL)
	tmp := t.TempDir()

	crlfFile := filepath.Join(tmp, "desc-crlf.txt")
	if err := os.WriteFile(crlfFile, []byte("Updated from file.\r\nSecond line.\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		descFile string
		stdin    string
		want     string
	}{
		{"file_crlf_normalized", crlfFile, "", "Updated from file.\nSecond line.\n"},
		{"stdin", "-", "Updated from stdin.\nAnother line.\n", "Updated from stdin.\nAnother line.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws.resetReqs()
			code, out, errOut := runCLI(t, cfgPath, tmp, tc.stdin, nil,
				"wiki", "space", "update", "DEV", "--description-file", tc.descFile, "--yes")
			if code != 0 || errOut != "" {
				t.Fatalf("update --description-file %s --yes failed: code=%d out=%q err=%q", tc.descFile, code, out, errOut)
			}
			if ws.mutationCount() != 1 {
				t.Fatalf("expected 1 PUT, got %d mutations", ws.mutationCount())
			}
			mut := ws.lastMutation()
			if mut.Method != http.MethodPut || mut.Path != "/rest/api/space/DEV" {
				t.Fatalf("expected PUT /rest/api/space/DEV, got %+v", mut)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(mut.Body), &payload); err != nil {
				t.Fatalf("unmarshal PUT body: %v", err)
			}
			desc, ok := payload["description"].(map[string]any)
			if !ok {
				t.Fatalf("missing description in PUT body: %s", mut.Body)
			}
			plain, ok := desc["plain"].(map[string]any)
			if !ok || plain["value"] != tc.want || plain["representation"] != "plain" {
				t.Errorf("expected description.plain.value=%q, got %+v (body=%s)", tc.want, plain, mut.Body)
			}
		})
	}
}

func TestWikiSpaceWriteCanaryNoTokenOrDescriptionLeaks(t *testing.T) {
	canary := "atlctl-canary-space-pat-839201"
	descSecret := "PRIVATE_SPACE_DESC_MARKER_6741"

	ws := newWikiSpaceTestServer(t)
	cfgPath := writeWikiSpaceConfigOpts(t, ws.srv.URL, false, canary)
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": stateDir,
	}

	okInvocations := [][]string{
		{"wiki", "space", "create", "--key", "CAN1", "--name", "Canary 1", "--description", descSecret, "--yes", "--debug", "--json"},
		{"wiki", "space", "create", "--key", "CAN2", "--name", "Canary 2", "--description", descSecret, "--private", "--yes", "--debug"},
		{"wiki", "space", "update", "DEV", "--description", descSecret, "--yes", "--debug", "--json"},
		{"wiki", "space", "update", "DEV", "--name", "DEV Canary", "--description", descSecret + "-2", "--yes", "--debug"},
	}
	for _, args := range okInvocations {
		code, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if code != 0 {
			t.Fatalf("space canary %v failed (code %d):\nstdout: %s\nstderr: %s", args, code, out, errOut)
		}
		for _, secret := range []string{canary, descSecret} {
			if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
				t.Fatalf("SPACE SECRET %q LEAKED on %v!\nstdout: %s\nstderr: %s", secret, args, out, errOut)
			}
		}
	}

	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal %s: %v", journalPath, err)
	}
	jText := string(rawJournal)
	if !strings.Contains(jText, `"wiki space create"`) || !strings.Contains(jText, `"wiki space update"`) {
		t.Fatalf("journal missing expected space commands:\n%s", jText)
	}
	for _, secret := range []string{canary, descSecret} {
		if strings.Contains(jText, secret) {
			t.Fatalf("SPACE SECRET %q LEAKED INTO journal.jsonl!\n%s", secret, jText)
		}
	}

	// Failed --yes space writes (HTTP 400 and HTTP 500 echoing Authorization header)
	// must never leak PAT or description secrets and must journal "result":"error".
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		fws := newWikiSpaceTestServer(t)
		fws.failWriteStatus = status
		fCfg := writeWikiSpaceConfigOpts(t, fws.srv.URL, false, canary)
		fTmp := t.TempDir()
		fState := filepath.Join(fTmp, "state")
		fEnv := map[string]string{
			"XDG_CACHE_HOME": filepath.Join(fTmp, "cache"),
			"XDG_STATE_HOME": fState,
		}

		failedInvocations := [][]string{
			{"wiki", "space", "create", "--key", "FAIL1", "--name", "Fail 1", "--description", descSecret, "--yes", "--debug", "--json"},
			{"wiki", "space", "create", "--key", "FAIL2", "--name", "Fail 2", "--description", descSecret, "--yes", "--debug"},
			{"wiki", "space", "update", "DEV", "--description", descSecret, "--yes", "--debug", "--json"},
			{"wiki", "space", "update", "DEV", "--description", descSecret, "--yes", "--debug"},
		}
		for _, args := range failedInvocations {
			fCode, fOut, fErr := runCLI(t, fCfg, fTmp, "", fEnv, args...)
			if fCode == 0 {
				t.Fatalf("space status %d %v unexpectedly succeeded:\nstdout: %s\nstderr: %s", status, args, fOut, fErr)
			}
			for _, secret := range []string{canary, descSecret} {
				if strings.Contains(fOut, secret) || strings.Contains(fErr, secret) {
					t.Fatalf("SPACE SECRET %q LEAKED on failed status %d %v!\nstdout: %s\nstderr: %s", secret, status, args, fOut, fErr)
				}
			}
		}

		fJournalPath := filepath.Join(fState, "atlctl", "journal.jsonl")
		fRawJournal, err := os.ReadFile(fJournalPath)
		if err != nil {
			t.Fatalf("space status %d read journal %s: %v", status, fJournalPath, err)
		}
		fJText := string(fRawJournal)
		for _, secret := range []string{canary, descSecret} {
			if strings.Contains(fJText, secret) {
				t.Fatalf("SPACE SECRET %q LEAKED INTO failed status %d journal.jsonl!\n%s", secret, status, fJText)
			}
		}
		if gotErrEntries := strings.Count(fJText, `"result":"error"`); gotErrEntries != len(failedInvocations) {
			t.Fatalf("space status %d: expected %d error journal entries, got %d:\n%s", status, len(failedInvocations), gotErrEntries, fJText)
		}
	}
}
