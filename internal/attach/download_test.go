package attach

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func TestDownloadSkipForceAndSizeMismatch(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/ok.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello"))
		case "/bad.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("short")) // declared size is 100
		}
	}))
	defer srv.Close()

	client, err := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("httpx.New: %v", err)
	}
	dir := t.TempDir()
	items := []Item{
		{ID: "1", Filename: "ok.txt", MIMEType: "text/plain", Size: 5, URL: srv.URL + "/ok.txt"},
		{ID: "2", Filename: "bad.txt", MIMEType: "text/plain", Size: 100, URL: srv.URL + "/bad.txt"},
	}

	res, err := DownloadAll(context.Background(), client, items, DownloadOptions{Dir: dir, BaseDir: dir})
	if output.ExitCodeOf(err) != output.ExitPartial {
		t.Fatalf("expected ExitPartial (8), got %d (err=%v)", output.ExitCodeOf(err), err)
	}
	if len(res.Files) != 2 || res.Files[0].Status != "downloaded" || res.Files[1].Status != "failed" {
		t.Fatalf("unexpected results: %+v", res.Files)
	}
	// .part file for failed bad.txt must be removed.
	if _, statErr := os.Stat(filepath.Join(dir, "bad.txt.part")); !os.IsNotExist(statErr) {
		t.Fatalf("stale .part file left behind")
	}

	// Re-run ok.txt without --force -> skipped without hitting server.
	before := hits.Load()
	res2, err := DownloadAll(context.Background(), client, items[:1], DownloadOptions{Dir: dir, BaseDir: dir})
	if err != nil || res2.Files[0].Status != "skipped" || hits.Load() != before {
		t.Fatalf("expected skip without network hit: err=%v res=%+v hits=%d/%d", err, res2.Files, hits.Load(), before)
	}

	// Re-run with --force -> re-downloaded.
	res3, err := DownloadAll(context.Background(), client, items[:1], DownloadOptions{Dir: dir, BaseDir: dir, Force: true})
	if err != nil || res3.Files[0].Status != "downloaded" || hits.Load() != before+1 {
		t.Fatalf("expected force re-download: err=%v res=%+v", err, res3.Files)
	}
}

func TestDownloadConfluenceChunkedJPEGRebuilt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		fl, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("recompressed-jpeg-bytes"))
		if fl != nil {
			fl.Flush()
		}
	}))
	defer srv.Close()

	client, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	dir := t.TempDir()
	items := []Item{{
		ID: "10", Filename: "photo.jpg", MIMEType: "image/jpeg", Size: 99999, URL: srv.URL + "/photo.jpg", IsWiki: true,
	}, {
		ID: "11", Filename: "uploaded-without-mime.jpg", MIMEType: "application/octet-stream", Size: 99999, URL: srv.URL + "/photo.jpg", IsWiki: true,
	}}
	res, err := DownloadAll(context.Background(), client, items, DownloadOptions{Dir: dir, BaseDir: dir})
	if err != nil {
		t.Fatalf("expected rebuilt JPEG accepted, got err=%v", err)
	}
	if len(res.Files) != 2 || res.Files[0].Status != "rebuilt" || res.Files[1].Status != "rebuilt" {
		t.Fatalf("expected status rebuilt for both JPEGs, got %+v", res.Files)
	}
}

func TestDownloadRejectsHTMLForNonHTMLAttachment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>Login</html>"))
	}))
	defer srv.Close()

	client, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	dir := t.TempDir()
	items := []Item{{ID: "1", Filename: "screen.png", MIMEType: "image/png", Size: 18, URL: srv.URL + "/screen.png"}}
	res, err := DownloadAll(context.Background(), client, items, DownloadOptions{Dir: dir, BaseDir: dir})
	if output.ExitCodeOf(err) != output.ExitPartial {
		t.Fatalf("expected ExitPartial (8), got %d", output.ExitCodeOf(err))
	}
	if !strings.Contains(strings.ToLower(res.Files[0].Error), "html") {
		t.Fatalf("expected HTML login error, got %+v", res.Files[0])
	}
}

func TestDownloadRejectsSymlinkDestAndPartial(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires Unix")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("data"))
	}))
	defer srv.Close()

	client, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	dir := t.TempDir()
	// Dangling symlink at destination and at .part.
	if err := os.Symlink(filepath.Join(dir, "nonexistent-target"), filepath.Join(dir, "a.txt")); err != nil {
		t.Fatalf("symlink a: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "nonexistent-target2"), filepath.Join(dir, "b.txt.part")); err != nil {
		t.Fatalf("symlink b.part: %v", err)
	}
	items := []Item{
		{ID: "1", Filename: "a.txt", MIMEType: "text/plain", Size: 4, URL: srv.URL + "/a.txt"},
		{ID: "2", Filename: "b.txt", MIMEType: "text/plain", Size: 4, URL: srv.URL + "/b.txt"},
	}
	res, err := DownloadAll(context.Background(), client, items, DownloadOptions{Dir: dir, BaseDir: dir})
	if output.ExitCodeOf(err) != output.ExitPartial {
		t.Fatalf("expected ExitPartial (8), got %d", output.ExitCodeOf(err))
	}
	for _, f := range res.Files {
		if f.Status != "failed" {
			t.Fatalf("expected symlink target/part to fail, got %+v", f)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "nonexistent-target2")); !os.IsNotExist(err) {
		t.Fatalf("must never follow dangling .part symlink!")
	}
}

func TestFilterSelectorsAndOnly(t *testing.T) {
	items := []Item{
		{ID: "101", Filename: "shot.png", MIMEType: "image/png"},
		{ID: "102", Filename: "server.log", MIMEType: "text/plain"},
		{ID: "103", Filename: "doc.pdf", MIMEType: "application/pdf"},
	}
	got, err := Filter(items, nil, "image/,.log")
	if err != nil || len(got) != 2 || got[0].ID != "101" || got[1].ID != "102" {
		t.Fatalf("Filter --only = %+v err=%v", got, err)
	}
	got, err = Filter(items, []string{"103", "shot.png"}, "")
	if err != nil || len(got) != 2 {
		t.Fatalf("Filter selectors = %+v err=%v", got, err)
	}
}

func TestDownloadNameScopePreservesCollisionNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		switch r.URL.Path {
		case "/10":
			_, _ = w.Write([]byte("file10"))
		case "/11":
			_, _ = w.Write([]byte("file11"))
		}
	}))
	defer srv.Close()

	client, err := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("httpx.New: %v", err)
	}
	dir := t.TempDir()
	allItems := []Item{
		{ID: "11", Filename: "x.txt", MIMEType: "text/plain", Size: 6, URL: srv.URL + "/11"},
		{ID: "10", Filename: "x.txt", MIMEType: "text/plain", Size: 6, URL: srv.URL + "/10"},
	}

	res, err := DownloadAll(context.Background(), client, allItems, DownloadOptions{
		Dir:       dir,
		BaseDir:   dir,
		NameScope: allItems,
	})
	if err != nil {
		t.Fatalf("full download failed: %v", err)
	}
	if len(res.Files) != 2 {
		t.Fatalf("expected 2 files, got %+v", res.Files)
	}
	data10, err := os.ReadFile(filepath.Join(dir, "x.txt"))
	if err != nil || string(data10) != "file10" {
		t.Fatalf("x.txt = %q (err=%v), want file10", string(data10), err)
	}
	data11, err := os.ReadFile(filepath.Join(dir, "x (11).txt"))
	if err != nil || string(data11) != "file11" {
		t.Fatalf("x (11).txt = %q (err=%v), want file11", string(data11), err)
	}

	// Remove x (11).txt and download only id 11: must target x (11).txt and never touch x.txt.
	if err := os.Remove(filepath.Join(dir, "x (11).txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	resSingle, err := DownloadAll(context.Background(), client, allItems[:1], DownloadOptions{
		Dir:       dir,
		BaseDir:   dir,
		NameScope: allItems,
	})
	if err != nil {
		t.Fatalf("single download failed: %v", err)
	}
	if len(resSingle.Files) != 1 || filepath.Base(resSingle.Files[0].Path) != "x (11).txt" || resSingle.Files[0].Status != "downloaded" {
		t.Fatalf("unexpected single download result: %+v", resSingle.Files)
	}
	data10After, _ := os.ReadFile(filepath.Join(dir, "x.txt"))
	if string(data10After) != "file10" {
		t.Fatalf("x.txt was modified: %q", string(data10After))
	}
	data11After, _ := os.ReadFile(filepath.Join(dir, "x (11).txt"))
	if string(data11After) != "file11" {
		t.Fatalf("x (11).txt = %q, want file11", string(data11After))
	}
}

func TestDownloadRejectsXHTMLForNonHTMLAttachment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xhtml+xml; charset=utf-8")
		_, _ = w.Write([]byte("<html>Login</html>"))
	}))
	defer srv.Close()

	client, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	dir := t.TempDir()
	items := []Item{
		{ID: "1", Filename: "screen.png", MIMEType: "image/png", Size: 18, URL: srv.URL + "/screen.png"},
		{ID: "2", Filename: "page.xhtml", MIMEType: "application/xhtml+xml", Size: 18, URL: srv.URL + "/page.xhtml"},
	}
	res, err := DownloadAll(context.Background(), client, items, DownloadOptions{Dir: dir, BaseDir: dir})
	if output.ExitCodeOf(err) != output.ExitPartial {
		t.Fatalf("expected ExitPartial (8), got %d (err=%v)", output.ExitCodeOf(err), err)
	}
	if res.Files[0].Status != "failed" || !strings.Contains(strings.ToLower(res.Files[0].Error), "html") {
		t.Fatalf("expected XHTML login rejection for image, got %+v", res.Files[0])
	}
	if res.Files[1].Status != "downloaded" {
		t.Fatalf("expected XHTML attachment itself to succeed, got %+v", res.Files[1])
	}
}
