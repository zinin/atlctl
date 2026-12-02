package confluence

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

	// Verify reply ancestors on AddComment payload.
	anc, ok := seen[2].body["ancestors"].([]any)
	if !ok || len(anc) != 1 || anc[0].(map[string]any)["id"] != "9000" {
		t.Fatalf("AddComment reply ancestors missing: %#v", seen[2].body)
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
