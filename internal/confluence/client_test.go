package confluence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "confluence", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestGetPageByIDHistoricalAndByTitle(t *testing.T) {
	var seenHistorical bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/rest/api/content/123456":
			if r.URL.Query().Get("status") == "historical" && r.URL.Query().Get("version") == "5" {
				seenHistorical = true
			}
			_, _ = w.Write(readFixture(t, "page.json"))
		case r.URL.Path == "/rest/api/content" && r.URL.Query().Get("title") == "Cameras":
			_, _ = w.Write([]byte(`{"results":[` + string(readFixture(t, "page.json")) + `],"_links":{"base":"https://wiki.example.com"}}`))
		case r.URL.Path == "/rest/api/content" && r.URL.Query().Get("title") == "Missing":
			_, _ = w.Write([]byte(`{"results":[]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	p, base, err := c.GetPageByID(ctx, "123456", 0)
	if err != nil || p.Title != "Cameras" || p.Version.Number != 12 || base != "https://wiki.example.com" {
		t.Fatalf("GetPageByID = %+v base=%q err=%v", p, base, err)
	}
	if len(p.Ancestors) != 2 || p.Parent == nil || p.Parent.ID != "360001" {
		t.Fatalf("ancestors/parent mismatch: %+v %+v", p.Ancestors, p.Parent)
	}

	if _, _, err := c.GetPageByID(ctx, "123456", 5); err != nil || !seenHistorical {
		t.Fatalf("historical GetPageByID failed: err=%v seen=%v", err, seenHistorical)
	}

	p2, _, err := c.GetPageByTitle(ctx, "~user", "Cameras")
	if err != nil || p2.ID != "123456" {
		t.Fatalf("GetPageByTitle = %+v err=%v", p2, err)
	}
	_, _, err = c.GetPageByTitle(ctx, "~user", "Missing")
	if output.ExitCodeOf(err) != output.ExitNotFound {
		t.Fatalf("missing title exit = %d, want 4", output.ExitCodeOf(err))
	}
}

func TestSearchCQLBuilderAndHighlightConversion(t *testing.T) {
	var seenCQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCQL = r.URL.Query().Get("cql")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(readFixture(t, "search.json"))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	res, err := c.Search(context.Background(), SearchOptions{
		Text:  `my "camera"`,
		Space: "~user",
		Type:  "page",
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !strings.Contains(seenCQL, `siteSearch ~ "my \"camera\""`) || !strings.Contains(seenCQL, `space = "~user"`) || !strings.Contains(seenCQL, `type = page`) {
		t.Fatalf("unexpected CQL: %q", seenCQL)
	}
	if len(res.Results) != 1 || res.Results[0].Excerpt != "Setup **camera** stream" || res.Results[0].Space != "~user" {
		t.Fatalf("highlight/space conversion failed: %+v", res.Results)
	}
	if got := convertHighlights("cat a &gt;&gt; b @@@hl@@@docker@@@endhl@@@"); got != "cat a >> b **docker**" {
		t.Fatalf("entity unescape in highlight failed: %q", got)
	}
}

func TestGetChildrenPaginationAndAllCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("start") == "2" {
			_, _ = w.Write(readFixture(t, "children_page2.json"))
		} else {
			_, _ = w.Write(readFixture(t, "children_page1.json"))
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	c.childrenPageSize = 2
	items, more, err := c.GetChildren(context.Background(), "123456", 0, true)
	if err != nil || more || len(items) != 3 || items[2].ID != "103" {
		t.Fatalf("GetChildren = %+v more=%v err=%v", items, more, err)
	}
}

func TestGetChildrenReportsMoreWhenTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":"1","title":"A","version":{"when":"2026-11-01T10:00:00+03:00"}},{"id":"2","title":"B","version":{"when":"2026-11-01T10:00:00+03:00"}}],"_links":{"next":"/rest/api/content/123/child/page?start=2&limit=2"}}`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	items, more, err := c.GetChildren(context.Background(), "123", 2, false)
	if err != nil || !more || len(items) != 2 {
		t.Fatalf("GetChildren truncated = len:%d more=%v err=%v", len(items), more, err)
	}
}

func TestGetAttachmentsFollowsNextWithContextPathAndLoopGuard(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if strings.Contains(r.URL.Path, "/confluence/confluence") {
			t.Errorf("duplicated context path in request: %s", r.URL.String())
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("start") == "1" {
			_, _ = w.Write(readFixture(t, "attachments_page2.json"))
		} else {
			_, _ = w.Write(readFixture(t, "attachments_page1.json"))
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL + "/confluence", Token: config.NewSecret("tok")})
	c := New(hc)
	atts, err := c.GetAttachments(context.Background(), "123456")
	if err != nil {
		t.Fatalf("GetAttachments: %v", err)
	}
	if len(atts) != 2 || hits.Load() != 2 {
		t.Fatalf("expected 2 attachments in 2 hits (loop broken), got len=%d hits=%d", len(atts), hits.Load())
	}
	if !strings.HasPrefix(atts[0].DownloadURL, srv.URL+"/confluence/download/attachments/") {
		t.Fatalf("DownloadURL = %q", atts[0].DownloadURL)
	}
}

func TestGetUserByKeyCacheAndFiftyCallCap(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		k := r.URL.Query().Get("key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"username":"u_%s","userKey":"%s","displayName":"User %s"}`, k, k, k)
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	// Cache hit avoids repeat request.
	u1, err := c.GetUserByKey(ctx, "k0")
	u2, err2 := c.GetUserByKey(ctx, "k0")
	if err != nil || err2 != nil || u1.Username != "u_k0" || u2.Username != "u_k0" || hits.Load() != 1 {
		t.Fatalf("cache failed: u1=%+v u2=%+v hits=%d", u1, u2, hits.Load())
	}

	// Query 60 more distinct keys -> total network hits capped at 50.
	for i := 1; i <= 60; i++ {
		_, _ = c.GetUserByKey(ctx, fmt.Sprintf("k%d", i))
	}
	if hits.Load() != 50 {
		t.Fatalf("expected network hits capped at 50, got %d", hits.Load())
	}
}

func TestServerInfoManifestAndShortLinkRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/applinks/1.0/manifest":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write(readFixture(t, "manifest.xml"))
		case "/rest/api/user/current":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"username":"ipetrov","userKey":"uk1","displayName":"Ivan Petrov","_links":{"base":"https://wiki.example.com"}}`))
		case "/x/AbCd":
			w.Header().Set("Location", "https://wiki.example.com/pages/viewpage.action?pageId=123456")
			w.WriteHeader(http.StatusFound)
		case "/rest/api/content/123456/child/comment":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(readFixture(t, "comments.json"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	si, err := c.ServerInfo(ctx)
	if err != nil || si.Version != "10.2.1" || si.TypeID != "confluence" {
		t.Fatalf("ServerInfo = %+v err=%v", si, err)
	}
	me, base, err := c.CurrentUser(ctx)
	if err != nil || me.Username != "ipetrov" || base != "https://wiki.example.com" {
		t.Fatalf("CurrentUser = %+v base=%q err=%v", me, base, err)
	}
	loc, err := c.ResolveShortLink(ctx, "AbCd")
	if err != nil || !strings.Contains(loc, "pageId=123456") {
		t.Fatalf("ResolveShortLink = %q err=%v", loc, err)
	}
	comments, _, err := c.GetComments(ctx, "123456", 100)
	if err != nil || len(comments) != 2 || comments[0].Location != "footer" || comments[1].Location != "inline" || comments[1].ParentID != "501" {
		t.Fatalf("GetComments = %+v err=%v", comments, err)
	}
}

func TestCurrentUserEmptyJSONReturnsExitPermission(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	u, _, err := c.CurrentUser(context.Background())
	if u != nil || output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("CurrentUser({}) = u=%v err=%v (exit %d), want nil and ExitPermission", u, err, output.ExitCodeOf(err))
	}
}

func TestGetUserByUsernameCacheAndSharedCap(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if u := r.URL.Query().Get("username"); u != "" {
			_, _ = fmt.Fprintf(w, `{"username":"%s","userKey":"uk_%s","displayName":"Display %s"}`, u, u, u)
			return
		}
		k := r.URL.Query().Get("key")
		_, _ = fmt.Fprintf(w, `{"username":"u_%s","userKey":"%s","displayName":"Key %s"}`, k, k, k)
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	u1, err := c.GetUserByUsername(ctx, "jdoe")
	u2, err2 := c.GetUserByUsername(ctx, "jdoe")
	if err != nil || err2 != nil || u1.DisplayName != "Display jdoe" || u2.DisplayName != "Display jdoe" || hits.Load() != 1 {
		t.Fatalf("GetUserByUsername cache failed: u1=%+v u2=%+v hits=%d", u1, u2, hits.Load())
	}

	// Share the 50-call cap across key and username lookups.
	for i := 1; i <= 30; i++ {
		_, _ = c.GetUserByKey(ctx, fmt.Sprintf("k%d", i))
	}
	for i := 1; i <= 30; i++ {
		_, _ = c.GetUserByUsername(ctx, fmt.Sprintf("u%d", i))
	}
	if hits.Load() != 50 {
		t.Fatalf("expected shared lookup cap of 50, got %d", hits.Load())
	}
}

func TestGetCommentsReturnsSpaceKeyAndPreservesEmptyJSONFields(t *testing.T) {
	var seenExpand string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenExpand = r.URL.Query().Get("expand")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":"501","space":{"key":"ENG"},"extensions":{"location":"footer"},"body":{"storage":{"value":"<p>hi</p>"}}}]}`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	comments, spaceKey, err := c.GetComments(context.Background(), "123", 10)
	if err != nil || spaceKey != "ENG" || !strings.Contains(seenExpand, "space") {
		t.Fatalf("GetComments spaceKey=%q expand=%q err=%v", spaceKey, seenExpand, err)
	}
	b, err := json.Marshal(comments[0])
	if err != nil {
		t.Fatalf("marshal comment: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["parent_id"]; !ok {
		t.Errorf("Comment JSON missing key 'parent_id': %s", string(b))
	}
	ub, _ := json.Marshal(User{Username: "jdoe", DisplayName: "John"})
	var um map[string]any
	_ = json.Unmarshal(ub, &um)
	if _, ok := um["user_key"]; !ok {
		t.Errorf("User JSON missing key 'user_key': %s", string(ub))
	}
}

func TestGetPagePartialChildrenAndAttachmentCounts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/content/10":
			// size == limit -> partial; _links.next -> partial
			_, _ = w.Write([]byte(`{"id":"10","title":"Big","status":"current","space":{"key":"DEV"},"version":{"number":1},"children":{"page":{"size":25,"limit":25},"attachment":{"size":10,"limit":25,"_links":{"next":"/rest/api/content/10/child/attachment?start=10"}}}}`))
		case "/rest/api/content/11":
			// size < limit and no _links.next -> exact (not partial)
			_, _ = w.Write([]byte(`{"id":"11","title":"Small","status":"current","space":{"key":"DEV"},"version":{"number":1},"children":{"page":{"size":3,"limit":25},"attachment":{"size":2,"limit":25}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	big, _, err := c.GetPageByID(ctx, "10", 0)
	if err != nil {
		t.Fatalf("GetPageByID(10): %v", err)
	}
	if big.ChildrenCount != 25 || !big.ChildrenCountPartial || big.AttachmentsCount != 10 || !big.AttachmentsCountPartial {
		t.Fatalf("expected partial counts on big page, got children=%d(%v) att=%d(%v)",
			big.ChildrenCount, big.ChildrenCountPartial, big.AttachmentsCount, big.AttachmentsCountPartial)
	}

	small, _, err := c.GetPageByID(ctx, "11", 0)
	if err != nil {
		t.Fatalf("GetPageByID(11): %v", err)
	}
	if small.ChildrenCount != 3 || small.ChildrenCountPartial || small.AttachmentsCount != 2 || small.AttachmentsCountPartial {
		t.Fatalf("expected exact counts on small page, got children=%d(%v) att=%d(%v)",
			small.ChildrenCount, small.ChildrenCountPartial, small.AttachmentsCount, small.AttachmentsCountPartial)
	}
}

func TestDomainErrorsHaveNoCLIFlagsOrCommands(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/user/current":
			_, _ = w.Write([]byte(`{"type":"anonymous"}`))
		case "/rest/api/content":
			_, _ = w.Write([]byte(`{"results":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	checkNoCLI := func(label string, err error) {
		t.Helper()
		var ce *output.CLIError
		if !errors.As(err, &ce) {
			t.Fatalf("%s: expected *output.CLIError, got %#v", label, err)
		}
		for _, field := range []string{ce.Message, ce.Hint} {
			if strings.Contains(field, "--") || strings.Contains(field, "atlctl") {
				t.Fatalf("%s: domain error must not reference CLI flags or commands: msg=%q hint=%q", label, ce.Message, ce.Hint)
			}
		}
	}

	_, err := BuildCQL(SearchOptions{})
	checkNoCLI("BuildCQL", err)

	_, _, err = c.GetPageByTitle(context.Background(), "DEV", "Missing")
	checkNoCLI("GetPageByTitle", err)

	_, _, err = c.CurrentUser(context.Background())
	checkNoCLI("CurrentUser", err)
}

func TestBuildCQLPreservesTrailingOrderBy(t *testing.T) {
	tests := []struct {
		name string
		opts SearchOptions
		want string
	}{
		{
			name: "raw_order_by_with_space",
			opts: SearchOptions{CQL: "type = page ORDER BY created DESC", Space: "DEV"},
			want: `(type = page) AND space = "DEV" ORDER BY created DESC`,
		},
		{
			name: "raw_lowercase_order_by_with_text_and_type",
			opts: SearchOptions{CQL: "label = ops OR label = runbook order by lastModified asc, title desc", Text: "backup", Type: "page"},
			want: `(label = ops OR label = runbook) AND siteSearch ~ "backup" AND type = page order by lastModified asc, title desc`,
		},
		{
			name: "order_by_inside_double_quotes_not_split",
			opts: SearchOptions{CQL: `title ~ "how to order by date"`, Space: "DEV"},
			want: `(title ~ "how to order by date") AND space = "DEV"`,
		},
		{
			name: "order_by_inside_quotes_plus_real_trailing_order_by",
			opts: SearchOptions{CQL: `title ~ "escaped \" order by x" AND text ~ 'order by y' ORDER BY created DESC`, Space: "DEV"},
			want: `(title ~ "escaped \" order by x" AND text ~ 'order by y') AND space = "DEV" ORDER BY created DESC`,
		},
		{
			name: "order_by_only_with_space_filter",
			opts: SearchOptions{CQL: "ORDER BY created DESC", Space: "DEV"},
			want: `space = "DEV" ORDER BY created DESC`,
		},
		{
			name: "raw_order_by_without_extra_filters_kept_verbatim",
			opts: SearchOptions{CQL: "type = page ORDER BY created DESC"},
			want: "type = page ORDER BY created DESC",
		},
		{
			name: "utf8_text_and_trailing_order_by",
			opts: SearchOptions{CQL: `title ~ "Бэкап" ORDER BY lastModified DESC`, Space: "OPS"},
			want: `(title ~ "Бэкап") AND space = "OPS" ORDER BY lastModified DESC`,
		},
		{
			name: "paren_adjacent_order_by_and_multiline_ws",
			opts: SearchOptions{CQL: "(type = page)ORDER\t\nBY created DESC", Space: "DEV"},
			want: `((type = page)) AND space = "DEV" ORDER` + "\t\n" + `BY created DESC`,
		},
		{
			name: "identifier_boundaries_not_split",
			opts: SearchOptions{CQL: `label = reorder AND order_by = "1"`, Space: "DEV"},
			want: `(label = reorder AND order_by = "1") AND space = "DEV"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildCQL(tc.opts)
			if err != nil {
				t.Fatalf("BuildCQL(%+v) error: %v", tc.opts, err)
			}
			if got != tc.want {
				t.Fatalf("BuildCQL(%+v)\n got: %s\nwant: %s", tc.opts, got, tc.want)
			}
		})
	}
}
