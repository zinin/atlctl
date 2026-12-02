package confluence

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func TestGetVersionsAndFindDuplicateTitleCaseInsensitive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/experimental/content/123456/version":
			_, _ = w.Write(readFixture(t, "versions.json"))
		case "/rest/api/content":
			// Simulate case-sensitive exact title lookup returning empty for "my page".
			_, _ = w.Write([]byte(`{"results":[]}`))
		case "/rest/api/search":
			_, _ = w.Write([]byte(`{"totalSize":1,"results":[{"content":{"id":"777","type":"page","title":"My Page","space":{"key":"DEV"},"_links":{"webui":"/pages/viewpage.action?pageId=777"}}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	vers, err := c.GetVersions(ctx, "123456", 50)
	if err != nil {
		t.Fatalf("GetVersions: %v", err)
	}
	if len(vers) != 3 || vers[0].Number != 3 || vers[0].Message != "Updated diagram" || !vers[1].MinorEdit {
		t.Fatalf("unexpected versions: %+v", vers)
	}

	// Case-insensitive duplicate detected via CQL fallback.
	dup, err := c.FindDuplicateTitle(ctx, "DEV", "my page", "")
	if err != nil {
		t.Fatalf("FindDuplicateTitle: %v", err)
	}
	if dup == nil || dup.ID != "777" || dup.Title != "My Page" {
		t.Fatalf("expected duplicate page 777, got %+v", dup)
	}

	// Excluding its own ID returns nil.
	selfDup, err := c.FindDuplicateTitle(ctx, "DEV", "my page", "777")
	if err != nil || selfDup != nil {
		t.Fatalf("expected nil when excluding self 777, got dup=%+v err=%v", selfDup, err)
	}
}

func TestFindDuplicateTitleCQLPaginationAndBudget(t *testing.T) {
	makeNonMatching := func(n int, prefix string) []map[string]any {
		out := make([]map[string]any, 0, n)
		for i := 0; i < n; i++ {
			id := prefix + strconv.Itoa(i)
			out = append(out, map[string]any{
				"content": map[string]any{
					"id":     id,
					"type":   "page",
					"title":  "Other Page " + id,
					"space":  map[string]any{"key": "DEV"},
					"_links": map[string]any{"webui": "/pages/viewpage.action?pageId=" + id},
				},
			})
		}
		return out
	}

	t.Run("finds_duplicate_on_second_page_with_start_200", func(t *testing.T) {
		var starts []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/rest/api/content":
				_, _ = w.Write([]byte(`{"results":[]}`))
			case "/rest/api/search":
				st := r.URL.Query().Get("start")
				starts = append(starts, st)
				var results []map[string]any
				if st == "0" {
					results = makeNonMatching(200, "p1-")
				} else {
					results = append(makeNonMatching(5, "p2-"), map[string]any{
						"content": map[string]any{
							"id":     "999",
							"type":   "page",
							"title":  "My Page",
							"space":  map[string]any{"key": "DEV"},
							"_links": map[string]any{"webui": "/pages/viewpage.action?pageId=999"},
						},
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"totalSize": 250, "results": results})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)
		dup, err := c.FindDuplicateTitle(context.Background(), "DEV", "my page", "")
		if err != nil {
			t.Fatalf("FindDuplicateTitle: %v", err)
		}
		if dup == nil || dup.ID != "999" || dup.Title != "My Page" {
			t.Fatalf("expected duplicate 999 on second page, got %+v", dup)
		}
		if len(starts) != 2 || starts[0] != "0" || starts[1] != "200" {
			t.Fatalf("expected search starts [0 200], got %v", starts)
		}
	})

	t.Run("caps_at_5_requests_when_full_pages_never_match", func(t *testing.T) {
		var searchCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/rest/api/content":
				_, _ = w.Write([]byte(`{"results":[]}`))
			case "/rest/api/search":
				n := searchCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"totalSize": 5000,
					"results":   makeNonMatching(200, "p"+strconv.Itoa(int(n))+"-"),
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)
		dup, err := c.FindDuplicateTitle(context.Background(), "DEV", "my page", "")
		if err != nil || dup != nil {
			t.Fatalf("expected nil, nil after cap, got dup=%+v err=%v", dup, err)
		}
		if got := searchCalls.Load(); got != 5 {
			t.Fatalf("expected 5 search calls (1000 results cap), got %d", got)
		}
	})

	t.Run("stops_after_one_request_on_short_first_page", func(t *testing.T) {
		var searchCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/rest/api/content":
				_, _ = w.Write([]byte(`{"results":[]}`))
			case "/rest/api/search":
				searchCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"totalSize": 3,
					"results":   makeNonMatching(3, "s-"),
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)
		dup, err := c.FindDuplicateTitle(context.Background(), "DEV", "my page", "")
		if err != nil || dup != nil {
			t.Fatalf("expected nil, nil on short page, got dup=%+v err=%v", dup, err)
		}
		if got := searchCalls.Load(); got != 1 {
			t.Fatalf("expected 1 search call on short first page, got %d", got)
		}
	})
}

func TestCreateUpdateDeletePageAndComments(t *testing.T) {
	var seen []struct {
		method string
		path   string
		body   map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			if len(b) > 0 {
				_ = json.Unmarshal(b, &body)
			}
		}
		seen = append(seen, struct {
			method string
			path   string
			body   map[string]any
		}{r.Method, r.URL.Path, body})

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			if body["type"] == "comment" {
				_, _ = w.Write([]byte(`{"id":"9001","type":"comment","body":{"storage":{"value":"<p>hi</p>"}},"history":{"createdDate":"2026-11-30T10:00:00Z","createdBy":{"username":"ipetrov","displayName":"Ivan Petrov"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"8001","type":"page","status":"current","title":"New Page","space":{"key":"DEV"},"version":{"number":1,"when":"2026-11-30T10:00:00Z"},"_links":{"webui":"/pages/viewpage.action?pageId=8001"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/content/8001":
			_, _ = w.Write([]byte(`{"id":"8001","type":"page","status":"current","title":"Renamed","space":{"key":"DEV"},"version":{"number":2,"when":"2026-11-30T11:00:00Z","message":"edit","minorEdit":true},"_links":{"webui":"/pages/viewpage.action?pageId=8001"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/content/8001":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/9001":
			_, _ = w.Write([]byte(`{"id":"9001","type":"comment","container":{"id":"8001","type":"page"},"history":{"createdDate":"2026-11-30T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-1","displayName":"Ivan Petrov"}},"body":{"storage":{"value":"<p>hi</p>"}}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/content/9001":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	p, err := c.CreatePage(ctx, "DEV", "100", "New Page", "<p>hello</p>")
	if err != nil || p.ID != "8001" || p.Version.Number != 1 {
		t.Fatalf("CreatePage: p=%+v err=%v", p, err)
	}
	p2, err := c.UpdatePage(ctx, "8001", "DEV", "Renamed", 2, "edit", true, "<p>v2</p>")
	if err != nil || p2.Version.Number != 2 || !p2.Version.Minor {
		t.Fatalf("UpdatePage: p=%+v err=%v", p2, err)
	}
	cm, err := c.AddComment(ctx, "8001", "9000", "<p>reply</p>")
	if err != nil || cm.ID != "9001" {
		t.Fatalf("AddComment: cm=%+v err=%v", cm, err)
	}
	fetched, pageID, err := c.GetCommentByID(ctx, "9001")
	if err != nil || fetched.ID != "9001" || pageID != "8001" {
		t.Fatalf("GetCommentByID: cm=%+v pageID=%q err=%v", fetched, pageID, err)
	}
	if err := c.DeleteComment(ctx, "9001"); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	if err := c.DeletePage(ctx, "8001"); err != nil {
		t.Fatalf("DeletePage: %v", err)
	}

	// Verify CreatePage request payload.
	createBody := seen[0].body
	if createBody["type"] != "page" || createBody["title"] != "New Page" {
		t.Fatalf("CreatePage type/title mismatch: %#v", createBody)
	}
	if sp, ok := createBody["space"].(map[string]any); !ok || sp["key"] != "DEV" {
		t.Fatalf("CreatePage space.key mismatch: %#v", createBody["space"])
	}
	if anc, ok := createBody["ancestors"].([]any); !ok || len(anc) != 1 || anc[0].(map[string]any)["id"] != "100" {
		t.Fatalf("CreatePage ancestors mismatch: %#v", createBody["ancestors"])
	}
	if bodyMap, ok := createBody["body"].(map[string]any); !ok {
		t.Fatalf("CreatePage body missing: %#v", createBody)
	} else if st, ok := bodyMap["storage"].(map[string]any); !ok || st["representation"] != "storage" || st["value"] != "<p>hello</p>" {
		t.Fatalf("CreatePage body.storage mismatch: %#v", bodyMap["storage"])
	}

	// Verify UpdatePage request payload.
	updateBody := seen[1].body
	if ver, ok := updateBody["version"].(map[string]any); !ok || ver["number"] != float64(2) || ver["minorEdit"] != true || ver["message"] != "edit" {
		t.Fatalf("UpdatePage version payload mismatch: %#v", updateBody["version"])
	}

	// Verify AddComment container and reply ancestors payload.
	commentBody := seen[2].body
	if cont, ok := commentBody["container"].(map[string]any); !ok || cont["id"] != "8001" || cont["type"] != "page" {
		t.Fatalf("AddComment container mismatch: %#v", commentBody["container"])
	}
	anc, ok := commentBody["ancestors"].([]any)
	if !ok || len(anc) != 1 || anc[0].(map[string]any)["id"] != "9000" {
		t.Fatalf("AddComment reply ancestors missing: %#v", commentBody)
	}
}

func TestGetCommentByIDDoesNotFallbackToVersionAuthor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"9001","type":"comment","container":{"id":"8001","type":"page"},"version":{"when":"2026-11-30T10:00:00Z","by":{"username":"editor","userKey":"uk-2"}},"body":{"storage":{"value":"<p>hi</p>"}}}`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	cm, pageID, err := c.GetCommentByID(context.Background(), "9001")
	if err != nil {
		t.Fatalf("GetCommentByID: %v", err)
	}
	if pageID != "8001" || cm.Author != nil {
		t.Fatalf("expected nil Author when history.createdBy absent, got author=%+v pageID=%q", cm.Author, pageID)
	}
}

func TestGetCommentByIDExpandsAndParsesRepliesCount(t *testing.T) {
	var gotExpand string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotExpand = r.URL.Query().Get("expand")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/content/9001":
			_, _ = w.Write([]byte(`{"id":"9001","type":"comment","container":{"id":"8001","type":"page"},"history":{"createdDate":"2026-11-30T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-1"}},"children":{"comment":{"size":2,"limit":25}},"body":{"storage":{"value":"<p>parent</p>"}}}`))
		case "/rest/api/content/9002":
			_, _ = w.Write([]byte(`{"id":"9002","type":"comment","container":{"id":"8001","type":"page"},"history":{"createdDate":"2026-11-30T10:00:00Z","createdBy":{"username":"ipetrov","userKey":"uk-1"}},"children":{"comment":{"size":25,"limit":25}},"body":{"storage":{"value":"<p>many replies</p>"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	cm, _, err := c.GetCommentByID(context.Background(), "9001")
	if err != nil {
		t.Fatalf("GetCommentByID(9001): %v", err)
	}
	if !strings.Contains(gotExpand, "children.comment") {
		t.Fatalf("expected children.comment in expand query, got %q", gotExpand)
	}
	if cm.RepliesCount != 2 || cm.RepliesPartial {
		t.Fatalf("9001 replies = (%d, partial=%v), want (2, false)", cm.RepliesCount, cm.RepliesPartial)
	}

	cm2, _, err := c.GetCommentByID(context.Background(), "9002")
	if err != nil {
		t.Fatalf("GetCommentByID(9002): %v", err)
	}
	if cm2.RepliesCount != 25 || !cm2.RepliesPartial {
		t.Fatalf("9002 replies = (%d, partial=%v), want (25, true)", cm2.RepliesCount, cm2.RepliesPartial)
	}
}

func TestMovePagePollsUntilConfirmedAndTimesOutWithExit7(t *testing.T) {
	var polls atomic.Int32
	var gotNoCheck string
	var confirmAfter atomic.Int32
	confirmAfter.Store(2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pages/movepage.action":
			gotNoCheck = r.Header.Get("X-Atlassian-Token")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("[]"))
		case "/rest/api/content/123":
			w.Header().Set("Content-Type", "application/json")
			n := polls.Add(1)
			if n >= confirmAfter.Load() {
				_, _ = w.Write([]byte(`{"id":"123","title":"Moved","space":{"key":"TARGET"},"ancestors":[{"id":"500","title":"New Parent"}],"version":{"number":4}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"123","title":"Moved","space":{"key":"OLD"},"ancestors":[{"id":"100","title":"Old Parent"}],"version":{"number":4}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	moved, err := c.MovePage(ctx, "123", "TARGET", "500", "500", "append", 5*time.Millisecond, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("MovePage(confirm): %v", err)
	}
	if gotNoCheck != "no-check" {
		t.Fatalf("X-Atlassian-Token = %q, want no-check", gotNoCheck)
	}
	if moved.Space.Key != "TARGET" || moved.Parent == nil || moved.Parent.ID != "500" {
		t.Fatalf("unexpected moved page: %+v", moved)
	}

	// Never confirming -> ExitNetwork (7).
	polls.Store(0)
	confirmAfter.Store(999)
	_, err = c.MovePage(ctx, "123", "TARGET", "500", "500", "append", 5*time.Millisecond, 30*time.Millisecond)
	if output.ExitCodeOf(err) != output.ExitNetwork {
		t.Fatalf("timeout exit code = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitNetwork, err)
	}
}

func TestMovePagePollErrorsAndDeadlineBoundsInFlightRequest(t *testing.T) {
	t.Run("poll_403_included_in_unconfirmed_error", func(t *testing.T) {
		var postCount atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pages/movepage.action":
				postCount.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("[]"))
			case "/rest/api/content/123":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"permission denied"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		_, err := c.MovePage(context.Background(), "123", "TARGET", "500", "500", "append", 5*time.Millisecond, 35*time.Millisecond)
		if output.ExitCodeOf(err) != output.ExitNetwork {
			t.Fatalf("exit code = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitNetwork, err)
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "move_unconfirmed" {
			t.Fatalf("expected move_unconfirmed error, got %v", err)
		}
		if !strings.Contains(err.Error(), "last poll error:") || !strings.Contains(strings.ToLower(err.Error()), "permission denied") {
			t.Fatalf("expected last poll 403 error in message, got: %v", err)
		}
		if postCount.Load() != 1 {
			t.Fatalf("expected movepage POST exactly once, got %d", postCount.Load())
		}
	})

	t.Run("slow_poll_bounded_by_poll_deadline", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pages/movepage.action":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("[]"))
			case "/rest/api/content/123":
				select {
				case <-r.Context().Done():
				case <-release:
				}
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok"), Timeout: 5 * time.Second})
		c := New(hc)

		start := time.Now()
		_, err := c.MovePage(context.Background(), "123", "TARGET", "500", "500", "append", 10*time.Millisecond, 60*time.Millisecond)
		elapsed := time.Since(start)
		if output.ExitCodeOf(err) != output.ExitNetwork {
			t.Fatalf("exit code = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitNetwork, err)
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "move_unconfirmed" {
			t.Fatalf("expected move_unconfirmed (not move_cancelled), got %v", err)
		}
		if elapsed > time.Second {
			t.Fatalf("MovePage took %v despite 60ms poll timeout", elapsed)
		}
	})
}

func TestLabelsUploadReplaceAndDeleteAttachmentSilentFailureDetection(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o600); err != nil {
		t.Fatal(err)
	}

	var uploadHeader, uploadCT, uploadMinor string
	var hitReplaceData bool
	var deleteLabelQuery string
	var stillPresent atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/123/label":
			_, _ = w.Write([]byte(`{"results":[{"name":"alpha"}]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/content/123/label":
			deleteLabelQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/123/child/attachment":
			uploadHeader = r.Header.Get("X-Atlassian-Token")
			mr, _ := r.MultipartReader()
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(part)
				if part.FormName() == "file" {
					uploadCT = part.Header.Get("Content-Type")
				}
				if part.FormName() == "minorEdit" {
					uploadMinor = string(b)
				}
			}
			_, _ = w.Write([]byte(`{"results":[{"id":"att1","title":"pic.png","version":{"number":1},"extensions":{"mediaType":"image/png","fileSize":12}}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content/123/child/attachment/att1/data":
			hitReplaceData = true
			_, _ = w.Write([]byte(`{"id":"att1","title":"pic.png","version":{"number":2},"extensions":{"mediaType":"image/png","fileSize":12}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/content/att1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/content/123/child/attachment":
			if stillPresent.Load() {
				_, _ = w.Write([]byte(`{"results":[{"id":"att1","title":"pic.png","version":{"number":2},"extensions":{"mediaType":"image/png","fileSize":12}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	if err := c.AddLabels(ctx, "123", []string{"alpha", "beta"}); err != nil {
		t.Fatalf("AddLabels: %v", err)
	}
	if err := c.RemoveLabel(ctx, "123", "alpha"); err != nil {
		t.Fatalf("RemoveLabel: %v", err)
	}
	if deleteLabelQuery != "name=alpha" {
		t.Fatalf("RemoveLabel query = %q, want name=alpha", deleteLabelQuery)
	}

	att, err := c.UploadAttachment(ctx, "123", UploadFile{Path: imgPath}, "v1", "")
	if err != nil || att.ID != "att1" || att.Version != 1 {
		t.Fatalf("UploadAttachment: att=%+v err=%v", att, err)
	}
	if uploadHeader != "nocheck" || uploadCT != "image/png" || uploadMinor != "true" {
		t.Fatalf("upload headers/fields: token=%q ct=%q minor=%q", uploadHeader, uploadCT, uploadMinor)
	}

	att2, err := c.UploadAttachment(ctx, "123", UploadFile{Path: imgPath}, "v2", "att1")
	if err != nil || !hitReplaceData || att2.Version != 2 {
		t.Fatalf("UploadAttachment(replace): hit=%v att=%+v err=%v", hitReplaceData, att2, err)
	}

	// Silent delete failure (#1729): DELETE 204 but attachment still listed -> error!
	stillPresent.Store(true)
	if err := c.DeleteAttachment(ctx, "123", "att1"); err == nil {
		t.Fatal("expected error when deleted attachment still appears in re-list (#1729)")
	}

	// Normal delete: re-list empty -> nil.
	stillPresent.Store(false)
	if err := c.DeleteAttachment(ctx, "123", "att1"); err != nil {
		t.Fatalf("DeleteAttachment(ok): %v", err)
	}
}

func TestUploadAttachmentRejectsEmptyIDInResults(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"a.txt"}]}`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	_, err := c.UploadAttachment(context.Background(), "123", UploadFile{Path: p}, "", "")
	if err == nil {
		t.Fatal("expected invalid_response error when results[0].id is empty")
	}
	var ce *output.CLIError
	if !errors.As(err, &ce) || ce.Code != "invalid_response" {
		t.Fatalf("expected invalid_response error, got %v", err)
	}
}
