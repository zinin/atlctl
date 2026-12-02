package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func TestAuthSentOnlyToOriginAndStrippedOnCrossOriginRedirect(t *testing.T) {
	canary := "atlctl-canary-redirect-token"
	var otherAuth, otherReferer atomic.Value
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherAuth.Store(r.Header.Get("Authorization"))
		otherReferer.Store(r.Header.Get("Referer"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"from":"other"}`))
	}))
	defer otherSrv.Close()

	var sameAuth atomic.Value
	var loopHits atomic.Int32
	mainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect-other":
			http.Redirect(w, r, otherSrv.URL+"/dest", http.StatusFound)
		case "/redirect-same":
			http.Redirect(w, r, "/same-dest", http.StatusFound)
		case "/same-dest":
			sameAuth.Store(r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"from":"same"}`))
		case "/loop":
			loopHits.Add(1)
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mainSrv.Close()

	c, err := New(Options{BaseURL: mainSrv.URL, Token: config.NewSecret(canary)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.sleep = func(context.Context, time.Duration) error { return nil }

	var out map[string]string
	if _, err := c.GetJSON(context.Background(), "/redirect-same", &out); err != nil {
		t.Fatalf("same-origin redirect failed: %v", err)
	}
	if got := sameAuth.Load(); got != "Bearer "+canary {
		t.Fatalf("same-origin auth = %v, want Bearer token", got)
	}

	if _, err := c.GetJSON(context.Background(), "/redirect-other?jql=secret", &out); err != nil {
		t.Fatalf("cross-origin redirect failed: %v", err)
	}
	if got := otherAuth.Load(); got != "" {
		t.Fatalf("cross-origin redirect leaked Authorization header: %v", got)
	}
	if got := otherReferer.Load(); got != "" {
		t.Fatalf("cross-origin redirect leaked Referer header: %v", got)
	}

	if _, err := c.GetJSON(context.Background(), "/loop", &out); err == nil {
		t.Fatalf("expected error on >5 redirects")
	}
	// 5 requests return 302; CheckRedirect aborts before the 6th request with no retries.
	if got := loopHits.Load(); got != maxRedirects {
		t.Fatalf("redirect loop hits = %d, want %d (single attempt, no retries)", got, maxRedirects)
	}
}

func TestLoginPageAndHTMLDetection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-login":
			http.Redirect(w, r, "/login.jsp?os_destination=%2F", http.StatusFound)
		case "/login.jsp":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html>Login</html>"))
		case "/html-200":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>SSO</html>"))
		}
	}))
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var dst map[string]any
	if _, err := c.GetJSON(context.Background(), "/to-login", &dst); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("login redirect exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}
	if _, err := c.GetJSON(context.Background(), "/html-200", &dst); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("html 200 exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}
}

func TestRetryGETOnlyAndRespectsRetryAfter(t *testing.T) {
	var getAttempts, postAttempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			n := getAttempts.Add(1)
			if n < 3 {
				w.Header().Set("Retry-After", "120") // must be capped at 30s
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		postAttempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var sleeps []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		return nil
	}

	var dst map[string]bool
	if _, err := c.GetJSON(context.Background(), "/retry", &dst); err != nil {
		t.Fatalf("GET retry failed: %v", err)
	}
	if getAttempts.Load() != 3 {
		t.Fatalf("getAttempts = %d, want 3", getAttempts.Load())
	}
	if len(sleeps) != 2 || sleeps[0] != 30*time.Second || sleeps[1] != 30*time.Second {
		t.Fatalf("expected Retry-After capped at 30s, got %v", sleeps)
	}

	if _, err := c.PostJSON(context.Background(), "/mutate", map[string]string{"a": "b"}, nil); output.ExitCodeOf(err) != output.ExitNetwork {
		t.Fatalf("POST 503 exit = %d, want 7", output.ExitCodeOf(err))
	}
	if postAttempts.Load() != 1 {
		t.Fatalf("POST must never retry, got %d attempts", postAttempts.Load())
	}
}

func TestStatusCodeMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/400-jira":
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"errorMessages":["Field summary is required"],"errors":{"summary":"required"}}`))
		case "/400-conf":
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"message":"Invalid space key"}`))
		case "/401":
			w.WriteHeader(401)
		case "/403":
			w.WriteHeader(403)
		case "/404":
			w.WriteHeader(404)
		case "/409":
			w.WriteHeader(409)
		case "/413":
			w.WriteHeader(413)
		case "/502":
			w.WriteHeader(502)
		}
	}))
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.sleep = func(context.Context, time.Duration) error { return nil }

	cases := []struct {
		path     string
		wantExit int
		wantSub  string
	}{
		{"/400-jira", output.ExitError, "Field summary is required"},
		{"/400-conf", output.ExitError, "Invalid space key"},
		{"/401", output.ExitPermission, "atlctl auth login"},
		{"/403", output.ExitPermission, "permission"},
		{"/404", output.ExitNotFound, "not found"},
		{"/409", output.ExitConflict, "conflict"},
		{"/413", output.ExitError, "too large"},
		{"/502", output.ExitNetwork, "network/VPN"},
	}
	for _, tc := range cases {
		var dst map[string]any
		_, err := c.GetJSON(context.Background(), tc.path, &dst)
		if output.ExitCodeOf(err) != tc.wantExit {
			t.Errorf("%s: exit = %d, want %d (err=%v)", tc.path, output.ExitCodeOf(err), tc.wantExit, err)
			continue
		}
		var ce *output.CLIError
		full := err.Error()
		if ce2, ok := err.(*output.CLIError); ok {
			ce = ce2
			full += " " + ce.Hint
		}
		if !strings.Contains(strings.ToLower(full), strings.ToLower(tc.wantSub)) {
			t.Errorf("%s: err+hint %q missing %q", tc.path, full, tc.wantSub)
		}
	}
}

func TestRewriteToBaseAndContextPath(t *testing.T) {
	c, err := New(Options{BaseURL: "https://corp.example.com/confluence"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, err := c.RewriteToBase("http://internal-node:8090/confluence/download/attachments/123/a.png?version=1")
	if err != nil || got != "https://corp.example.com/confluence/download/attachments/123/a.png?version=1" {
		t.Fatalf("rehost absolute = %q, err=%v", got, err)
	}
	got, err = c.RewriteToBase("/download/attachments/123/a.png")
	if err != nil || got != "https://corp.example.com/confluence/download/attachments/123/a.png" {
		t.Fatalf("relative without ctx = %q, err=%v", got, err)
	}
	got, err = c.RewriteToBase("/confluence/rest/api/content?start=50")
	if err != nil || got != "https://corp.example.com/confluence/rest/api/content?start=50" {
		t.Fatalf("relative with ctx must not duplicate: %q, err=%v", got, err)
	}
	got, err = c.RewriteToBase("http://internal-node:8090/confluence/download/attachments/123/foo%2Fbar.png")
	if err != nil || got != "https://corp.example.com/confluence/download/attachments/123/foo%2Fbar.png" {
		t.Fatalf("preserve %%2F with ctx: %q, err=%v", got, err)
	}
	got, err = c.RewriteToBase("/download/attachments/123/foo%2Fbar.png")
	if err != nil || got != "https://corp.example.com/confluence/download/attachments/123/foo%2Fbar.png" {
		t.Fatalf("preserve %%2F without ctx: %q, err=%v", got, err)
	}
	got, err = c.RewriteToBase("/download/attachments/123/a%3Bb.txt")
	if err != nil || got != "https://corp.example.com/confluence/download/attachments/123/a%3Bb.txt" {
		t.Fatalf("preserve %%3B: %q, err=%v", got, err)
	}
	if _, err := c.RewriteToBase("file:///etc/passwd"); err == nil {
		t.Fatalf("file:// scheme must be rejected")
	}
	if _, err := c.RewriteToBase("data:text/plain,hi"); err == nil {
		t.Fatalf("data: scheme must be rejected")
	}
}

func TestDebugOutputTruncatesQueryAndNeverLogsTokenOrHeaders(t *testing.T) {
	canary := "atlctl-canary-debug-secret-999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"message":"bad auth"}`))
	}))
	defer srv.Close()

	var dbg bytes.Buffer
	c, err := New(Options{
		BaseURL:  srv.URL,
		Token:    config.NewSecret(canary),
		Debug:    true,
		DebugOut: &dbg,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	longJQL := strings.Repeat("a", 450)
	var dst map[string]any
	_, err = c.GetJSON(context.Background(), "/rest/api/2/search?jql="+longJQL, &dst)
	if err == nil {
		t.Fatalf("expected 401 error")
	}
	if strings.Contains(dbg.String(), canary) || strings.Contains(err.Error(), canary) {
		t.Fatalf("canary leaked! debug=%q err=%q", dbg.String(), err.Error())
	}
	if strings.Contains(dbg.String(), "Authorization") {
		t.Fatalf("headers must never be logged in debug: %q", dbg.String())
	}
	if strings.Contains(dbg.String(), longJQL) {
		t.Fatalf("expected long JQL query to be truncated to <=300 chars in debug output: %q", dbg.String())
	}
}

func TestJSONSizeLimitAndStreamIdleTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/huge":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":"` + strings.Repeat("x", 2048) + `"}`))
		case "/stall":
			w.Header().Set("Content-Type", "application/octet-stream")
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("chunk1"))
			if fl != nil {
				fl.Flush()
			}
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte("chunk2"))
		}
	}))
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.maxJSONBytes = 1024
	c.streamIdleTimeout = 60 * time.Millisecond

	var dst map[string]string
	if _, err := c.GetJSON(context.Background(), "/huge", &dst); err == nil {
		t.Fatalf("expected error when JSON exceeds maxJSONBytes")
	}

	sr, err := c.OpenStream(context.Background(), "/stall")
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer func() { _ = sr.Body.Close() }()
	_, readErr := io.ReadAll(sr.Body)
	if readErr == nil {
		t.Fatalf("expected stream idle timeout error")
	}
}

func TestNoRetryOnBadCertificate(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var sleeps atomic.Int32
	c.sleep = func(context.Context, time.Duration) error {
		sleeps.Add(1)
		return nil
	}

	var dst map[string]any
	_, err = c.GetJSON(context.Background(), "/test", &dst)
	if output.ExitCodeOf(err) != output.ExitNetwork {
		t.Fatalf("expected ExitNetwork for untrusted cert, got %v", err)
	}
	if sleeps.Load() != 0 || conns.Load() != 1 {
		t.Fatalf("expected single attempt without retries on bad cert: conns=%d sleeps=%d", conns.Load(), sleeps.Load())
	}
}

func TestUnauthorizedAndLoginHintUseFullContextBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/confluence/401":
			w.WriteHeader(http.StatusUnauthorized)
		case "/confluence/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login</html>"))
		}
	}))
	defer srv.Close()

	base := srv.URL + "/confluence"
	c, err := New(Options{BaseURL: base, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var dst map[string]any
	_, err = c.GetJSON(context.Background(), "/401", &dst)
	var ce *output.CLIError
	if !errors.As(err, &ce) || !strings.Contains(ce.Hint, "atlctl auth login "+base) || !strings.Contains(ce.Message, base) {
		t.Fatalf("401 should reference full base URL %q, got msg=%q hint=%q", base, ce.Message, ce.Hint)
	}
	_, err = c.GetJSON(context.Background(), "/html", &dst)
	if !errors.As(err, &ce) || !strings.Contains(ce.Hint, "atlctl auth login "+base) {
		t.Fatalf("loginError should reference full base URL %q, got hint=%q", base, ce.Hint)
	}
}

func TestExtractServerErrorRobustnessAndTokenScrubbing(t *testing.T) {
	// Rune-safe truncation on multi-byte Cyrillic text.
	cyr := strings.Repeat("Ж", 350)
	got := extractServerError([]byte(cyr), nil)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated Cyrillic is not valid UTF-8")
	}
	if utf8.RuneCountInString(got) != 301 || !strings.HasSuffix(got, "…") {
		t.Fatalf("expected 300 runes + ellipsis, got %d runes", utf8.RuneCountInString(got))
	}

	// Deterministic sorted order of errors map keys.
	jsonBody := []byte(`{"errors":{"z_field":"z err","a_field":"a err","m_field":"m err"}}`)
	gotSorted := extractServerError(jsonBody, nil)
	wantSorted := "a_field: a err; m_field: m err; z_field: z err"
	if gotSorted != wantSorted {
		t.Fatalf("errors order = %q, want %q", gotSorted, wantSorted)
	}

	// HTML bodies on 400/404/409/500 are not included in messages, and echoed tokens are scrubbed.
	secret := "pat-echo-secret-canary-42"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html-400":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(400)
			_, _ = w.Write([]byte("<html><body>WAF blocked secret-html-marker</body></html>"))
		case "/html-404":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(404)
			_, _ = w.Write([]byte("<html><body>Not found html-marker</body></html>"))
		case "/echo-400":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"message":"bad header ` + r.Header.Get("Authorization") + `"}`))
		case "/echo-500":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(500)
			_, _ = w.Write([]byte("proxy saw " + r.Header.Get("Authorization")))
		}
	}))
	defer srv.Close()

	c, _ := New(Options{BaseURL: srv.URL, Token: config.NewSecret(secret)})
	c.sleep = func(context.Context, time.Duration) error { return nil }
	var dst map[string]any
	for _, p := range []string{"/html-400", "/html-404"} {
		_, err := c.GetJSON(context.Background(), p, &dst)
		if err == nil || strings.Contains(err.Error(), "html-marker") || strings.Contains(err.Error(), "<html>") {
			t.Fatalf("%s leaked HTML body into error: %v", p, err)
		}
	}
	for _, p := range []string{"/echo-400", "/echo-500"} {
		_, err := c.GetJSON(context.Background(), p, &dst)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("%s leaked PAT into error: %v", p, err)
		}
		if !strings.Contains(err.Error(), "***") {
			t.Fatalf("%s expected redacted *** marker, got %v", p, err)
		}
	}
}

func TestPostMultipartEarly401AndHeaderEscaping(t *testing.T) {
	var capturedBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/early-401":
			// Answer immediately without reading the large multipart body.
			w.Header().Set("Connection", "close")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
		case "/login-302":
			w.Header().Set("Location", "/login.action")
			w.WriteHeader(http.StatusFound)
		case "/html-200":
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login</html>"))
		case "/huge-resp":
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"x":"` + strings.Repeat("a", 2048) + `"}`))
		case "/escape":
			raw, _ := io.ReadAll(r.Body)
			capturedBody.Store(string(raw))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	c, _ := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c.maxJSONBytes = 1024

	// Early 401 on large upload -> exit 5, not upload_error (exit 1).
	large := bytes.NewReader(bytes.Repeat([]byte("A"), 2*1024*1024))
	_, err := c.PostMultipart(context.Background(), "/early-401", []MultipartFile{{
		FieldName: "file", FileName: "big.bin", Reader: large,
	}}, nil, nil, nil)
	if output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("early 401 exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}

	// 3xx login redirect -> exit 5.
	_, err = c.PostMultipart(context.Background(), "/login-302", []MultipartFile{{
		FieldName: "file", FileName: "a.txt", Reader: strings.NewReader("hi"),
	}}, nil, nil, nil)
	if output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("302 login exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}

	// 200 HTML with dst == nil -> exit 5.
	_, err = c.PostMultipart(context.Background(), "/html-200", []MultipartFile{{
		FieldName: "file", FileName: "a.txt", Reader: strings.NewReader("hi"),
	}}, nil, nil, nil)
	if output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("200 HTML dst=nil exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}

	// Response size limit enforced.
	_, err = c.PostMultipart(context.Background(), "/huge-resp", []MultipartFile{{
		FieldName: "file", FileName: "a.txt", Reader: strings.NewReader("hi"),
	}}, nil, nil, nil)
	var ce *output.CLIError
	if !errors.As(err, &ce) || ce.Code != "response_too_large" {
		t.Fatalf("expected response_too_large, got %v", err)
	}

	// CR/LF in field/file names escaped per WHATWG (%0D / %0A).
	_, err = c.PostMultipart(context.Background(), "/escape", []MultipartFile{{
		FieldName: "f\r\nX-Injected: 1", FileName: "evil\r\nX-Evil: yes.txt", Reader: strings.NewReader("ok"),
	}}, map[string]string{"k\r\nX-Field: 1": "val"}, nil, nil)
	if err != nil {
		t.Fatalf("escape upload failed: %v", err)
	}
	raw, _ := capturedBody.Load().(string)
	if !strings.Contains(raw, `filename="evil%0D%0AX-Evil: yes.txt"`) || !strings.Contains(raw, `name="f%0D%0AX-Injected: 1"`) || !strings.Contains(raw, `name="k%0D%0AX-Field: 1"`) {
		t.Fatalf("CR/LF not properly escaped in multipart body:\n%s", raw)
	}
	if strings.Contains(raw, "\r\nX-Evil:") || strings.Contains(raw, "\r\nX-Injected:") || strings.Contains(raw, "\r\nX-Field:") {
		t.Fatalf("injected header line present in multipart body:\n%s", raw)
	}
}

func TestMutationsAndGetBytesReject2xxHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>SSO Login</html>"))
	}))
	defer srv.Close()

	c, _ := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if _, err := c.PostJSON(context.Background(), "/p", map[string]string{"a": "b"}, nil); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("PostJSON dst=nil HTML exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}
	if _, err := c.PutJSON(context.Background(), "/p", map[string]string{"a": "b"}, nil); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("PutJSON dst=nil HTML exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}
	if _, err := c.Delete(context.Background(), "/d"); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("Delete HTML exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}
	if _, _, err := c.GetBytesNoAuth(context.Background(), "/manifest"); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("GetBytesNoAuth HTML exit = %d, want 5 (err=%v)", output.ExitCodeOf(err), err)
	}
}

func TestOpenStreamStalledErrorBodyAndRetries(t *testing.T) {
	release := make(chan struct{})
	var streamHits, shortHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stall-err":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusInternalServerError)
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("partial"))
			if fl != nil {
				fl.Flush()
			}
			<-release
		case "/stream-retry":
			if streamHits.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("stream-ok"))
		case "/short-retry":
			if shortHits.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Location", "/pages/viewpage.action?pageId=42")
			w.WriteHeader(http.StatusFound)
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	c, _ := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c.streamIdleTimeout = 60 * time.Millisecond
	c.sleep = func(context.Context, time.Duration) error { return nil }

	start := time.Now()
	_, err := c.OpenStream(context.Background(), "/stall-err")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected error on stalled 500 response")
	}
	if elapsed > time.Second {
		t.Fatalf("stalled error body took too long (%s), idle timeout did not apply", elapsed)
	}

	sr, err := c.OpenStream(context.Background(), "/stream-retry")
	if err != nil {
		t.Fatalf("OpenStream retry failed: %v", err)
	}
	defer func() { _ = sr.Body.Close() }()
	got, _ := io.ReadAll(sr.Body)
	if string(got) != "stream-ok" || streamHits.Load() != 2 {
		t.Fatalf("OpenStream retry = %q hits=%d", string(got), streamHits.Load())
	}

	code, loc, err := c.HeadOrGetNoRedirect(context.Background(), "/short-retry")
	if err != nil || code != http.StatusFound || loc != "/pages/viewpage.action?pageId=42" || shortHits.Load() != 2 {
		t.Fatalf("HeadOrGetNoRedirect retry = code=%d loc=%q err=%v hits=%d", code, loc, err, shortHits.Load())
	}
}

func TestIsLoginRedirectTableAndHTTPFlow(t *testing.T) {
	const origin = "https://wiki.example.com"
	cases := []struct {
		name      string
		target    string
		wantLogin bool
	}{
		// Same-origin ordinary content pages -> NOT login.
		{"same_origin_display_sso", "https://wiki.example.com/display/SSO/Guide", false},
		{"same_origin_display_dev_login", "https://wiki.example.com/display/DEV/Login", false},
		{"same_origin_spaces_saml", "https://wiki.example.com/spaces/SAML/pages/1", false},
		{"same_origin_projects_sso", "https://wiki.example.com/projects/SSO/issues", false},
		{"same_origin_query_login", "https://wiki.example.com/x/abc?next=/login", false},
		{"same_origin_fragment_login_jsp", "https://wiki.example.com/display/DEV/Guide#login.jsp", false},

		// Same-origin Atlassian login/SSO endpoints -> login.
		{"same_origin_login_jsp", "https://wiki.example.com/login.jsp?os_destination=%2Fbrowse%2FX", true},
		{"same_origin_login_action", "https://wiki.example.com/confluence/login.action", true},
		{"same_origin_dologin_action", "https://wiki.example.com/confluence/dologin.action", true},
		{"same_origin_plugins_samlsso", "https://wiki.example.com/plugins/servlet/samlsso?redirectTo=%2F", true},
		{"same_origin_plugins_samlconsumer", "https://wiki.example.com/confluence/plugins/servlet/samlconsumer", true},
		{"same_origin_plugins_oidc", "https://wiki.example.com/plugins/servlet/oidc/auth", true},

		// Cross-origin IdP paths -> login.
		{"cross_origin_sso_login", "https://idp.example.com/sso/login", true},
		{"cross_origin_saml", "https://idp.example.com/saml/x", true},
		{"cross_origin_auth_login", "https://idp.example.com/auth/login", true},
		{"cross_origin_login_jsp", "https://idp.example.com/login.jsp", true},
		{"cross_origin_plugins_samlsso", "https://idp.example.com/plugins/servlet/samlsso", true},

		// Cross-origin non-login paths -> NOT login.
		{"cross_origin_cdn", "https://cdn.example.com/assets/guide.pdf", false},
		{"cross_origin_login_midsegment", "https://idp.example.com/login/callback", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.target)
			if err != nil {
				t.Fatalf("url.Parse(%q): %v", tc.target, err)
			}
			if got := isLoginRedirect(u, origin); got != tc.wantLogin {
				t.Fatalf("isLoginRedirect(%q, %q) = %v, want %v", tc.target, origin, got, tc.wantLogin)
			}
		})
	}

	// Integration: GET redirects and HeadOrGetNoRedirect short links.
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer idpSrv.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redir-sso-guide":
			http.Redirect(w, r, "/display/SSO/Guide", http.StatusFound)
		case "/redir-dev-login":
			http.Redirect(w, r, "/display/DEV/Login", http.StatusFound)
		case "/redir-saml-space":
			http.Redirect(w, r, "/spaces/SAML/pages/1", http.StatusFound)
		case "/redir-projects-sso":
			http.Redirect(w, r, "/projects/SSO/issues", http.StatusFound)
		case "/redir-query-login":
			http.Redirect(w, r, "/x/abc?next=/login", http.StatusFound)
		case "/redir-login-jsp":
			http.Redirect(w, r, "/login.jsp?os_destination=%2Fbrowse%2FX", http.StatusFound)
		case "/redir-login-action":
			http.Redirect(w, r, "/confluence/login.action", http.StatusFound)
		case "/redir-samlsso":
			http.Redirect(w, r, "/plugins/servlet/samlsso?redirectTo=%2F", http.StatusFound)
		case "/redir-idp-sso":
			http.Redirect(w, r, idpSrv.URL+"/sso/login", http.StatusFound)
		case "/redir-idp-saml":
			http.Redirect(w, r, idpSrv.URL+"/saml/x", http.StatusFound)
		case "/redir-idp-auth-login":
			http.Redirect(w, r, idpSrv.URL+"/auth/login", http.StatusFound)
		case "/x/short-content":
			w.Header().Set("Location", "/display/SSO/Guide")
			w.WriteHeader(http.StatusFound)
		case "/x/short-login-page":
			w.Header().Set("Location", "/display/DEV/Login")
			w.WriteHeader(http.StatusFound)
		case "/x/short-rel-login-jsp":
			w.Header().Set("Location", "/login.jsp")
			w.WriteHeader(http.StatusFound)
		case "/post-rel-login":
			w.Header().Set("Location", "/login.jsp")
			w.WriteHeader(http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"path":"` + r.URL.Path + `"}`))
		}
	}))
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.sleep = func(context.Context, time.Duration) error { return nil }
	ctx := context.Background()

	// Unparseable Location is not treated as a login redirect; relative /login.jsp resolves and is detected.
	baseReqURL, _ := url.Parse(srv.URL + "/x/abc")
	if c.isLoginLocation(baseReqURL, "://unparseable") {
		t.Fatalf("unparseable Location must not be classified as login redirect")
	}
	if !c.isLoginLocation(baseReqURL, "/login.jsp") {
		t.Fatalf("relative Location /login.jsp must resolve and be detected as login redirect")
	}

	// Same-origin content redirects are followed cleanly.
	for _, p := range []string{"/redir-sso-guide", "/redir-dev-login", "/redir-saml-space", "/redir-projects-sso", "/redir-query-login"} {
		var dst map[string]string
		if _, err := c.GetJSON(ctx, p, &dst); err != nil {
			t.Fatalf("GET %s should follow redirect, got err=%v", p, err)
		}
	}

	// Same-origin login endpoints and cross-origin IdP paths return ExitPermission (5).
	for _, p := range []string{"/redir-login-jsp", "/redir-login-action", "/redir-samlsso", "/redir-idp-sso", "/redir-idp-saml", "/redir-idp-auth-login"} {
		var dst map[string]string
		if _, err := c.GetJSON(ctx, p, &dst); output.ExitCodeOf(err) != output.ExitPermission {
			t.Fatalf("GET %s exit = %d (err=%v), want ExitPermission (5)", p, output.ExitCodeOf(err), err)
		}
	}

	// Short links via HeadOrGetNoRedirect.
	if status, loc, err := c.HeadOrGetNoRedirect(ctx, "/x/short-content"); err != nil || status != http.StatusFound || loc != "/display/SSO/Guide" {
		t.Fatalf("short-content = status=%d loc=%q err=%v", status, loc, err)
	}
	if status, loc, err := c.HeadOrGetNoRedirect(ctx, "/x/short-login-page"); err != nil || status != http.StatusFound || loc != "/display/DEV/Login" {
		t.Fatalf("short-login-page = status=%d loc=%q err=%v", status, loc, err)
	}
	if _, _, err := c.HeadOrGetNoRedirect(ctx, "/x/short-rel-login-jsp"); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("relative Location /login.jsp on short link exit = %d (err=%v), want 5", output.ExitCodeOf(err), err)
	}

	// Non-GET relative Location: /login.jsp resolves and is detected.
	if _, err := c.PostJSON(ctx, "/post-rel-login", map[string]string{"a": "b"}, nil); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("POST relative Location /login.jsp exit = %d (err=%v), want 5", output.ExitCodeOf(err), err)
	}
}

func TestFailFastOnDNSAndDialErrorsAndWholeCallTimeoutBudget(t *testing.T) {
	ctx := context.Background()

	// 1. DNS failure (nonexistent.invalid) makes exactly one attempt without sleeping.
	t.Run("dns_failure_single_attempt", func(t *testing.T) {
		c, err := New(Options{BaseURL: "http://nonexistent.invalid", Token: config.NewSecret("tok")})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		var dials, sleeps atomic.Int32
		origDial := c.transport.DialContext
		c.transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			dials.Add(1)
			return origDial(ctx, network, addr)
		}
		c.sleep = func(context.Context, time.Duration) error {
			sleeps.Add(1)
			return nil
		}

		var dst map[string]any
		_, err = c.GetJSON(ctx, "/rest/api/2/myself", &dst)
		if output.ExitCodeOf(err) != output.ExitNetwork {
			t.Fatalf("DNS error exit = %d (err=%v), want ExitNetwork (7)", output.ExitCodeOf(err), err)
		}
		if dials.Load() != 1 || sleeps.Load() != 0 {
			t.Fatalf("DNS failure retried: dials=%d sleeps=%d, want 1/0", dials.Load(), sleeps.Load())
		}
	})

	// 2. Refused connection on a closed local port makes exactly one attempt across all GET paths.
	t.Run("connection_refused_single_attempt", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		closedURL := "http://" + ln.Addr().String()
		_ = ln.Close()

		c, err := New(Options{BaseURL: closedURL, Token: config.NewSecret("tok")})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		var dials, sleeps atomic.Int32
		origDial := c.transport.DialContext
		c.transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			dials.Add(1)
			return origDial(ctx, network, addr)
		}
		c.sleep = func(context.Context, time.Duration) error {
			sleeps.Add(1)
			return nil
		}

		var dst map[string]any
		_, err = c.GetJSON(ctx, "/test", &dst)
		if output.ExitCodeOf(err) != output.ExitNetwork || dials.Load() != 1 || sleeps.Load() != 0 {
			t.Fatalf("GetJSON refused: err=%v dials=%d sleeps=%d", err, dials.Load(), sleeps.Load())
		}

		dials.Store(0)
		_, _, err = c.HeadOrGetNoRedirect(ctx, "/x/abc")
		if output.ExitCodeOf(err) != output.ExitNetwork || dials.Load() != 1 || sleeps.Load() != 0 {
			t.Fatalf("HeadOrGetNoRedirect refused: err=%v dials=%d sleeps=%d", err, dials.Load(), sleeps.Load())
		}

		dials.Store(0)
		_, err = c.OpenStream(ctx, "/file.bin")
		if output.ExitCodeOf(err) != output.ExitNetwork || dials.Load() != 1 || sleeps.Load() != 0 {
			t.Fatalf("OpenStream refused: err=%v dials=%d sleeps=%d", err, dials.Load(), sleeps.Load())
		}
	})

	// 3. 503, 503, 200 sequence still succeeds via retries.
	t.Run("retry_503_503_200_succeeds", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if hits.Add(1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer srv.Close()

		c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		c.sleep = func(context.Context, time.Duration) error { return nil }

		var dst map[string]bool
		if _, err := c.GetJSON(ctx, "/flaky", &dst); err != nil || !dst["ok"] || hits.Load() != 3 {
			t.Fatalf("503,503,200 failed: err=%v dst=%v hits=%d", err, dst, hits.Load())
		}
	})

	// 4. Whole-call timeout budget covers retries and Retry-After backoff sleeps.
	t.Run("whole_call_timeout_budget_on_503_retry_after", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		c, err := New(Options{
			BaseURL: srv.URL,
			Token:   config.NewSecret("tok"),
			Timeout: 100 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		// Keep short per-retry wait respecting ctx so multiple attempts fit inside budget and then expire.
		c.sleep = func(sleepCtx context.Context, _ time.Duration) error {
			return sleepWithContext(sleepCtx, 40*time.Millisecond)
		}

		start := time.Now()
		var dst map[string]any
		_, err = c.GetJSON(ctx, "/always-503", &dst)
		elapsed := time.Since(start)
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.ExitCode != output.ExitNetwork || ce.Code != "timeout" {
			t.Fatalf("GetJSON timeout budget: got err=%v, want ExitNetwork timeout", err)
		}
		if elapsed > time.Second {
			t.Fatalf("GetJSON exceeded timeout budget: elapsed=%s", elapsed)
		}

		start = time.Now()
		_, _, err = c.HeadOrGetNoRedirect(ctx, "/x/always-503")
		elapsed = time.Since(start)
		if !errors.As(err, &ce) || ce.ExitCode != output.ExitNetwork || ce.Code != "timeout" {
			t.Fatalf("HeadOrGetNoRedirect timeout budget: got err=%v, want ExitNetwork timeout", err)
		}
		if elapsed > time.Second {
			t.Fatalf("HeadOrGetNoRedirect exceeded timeout budget: elapsed=%s", elapsed)
		}
	})
}

func TestEmpty204And201WithHTMLContentTypeSucceeds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/put-204-html":
			w.Header().Set("Content-Type", "text/html;charset=UTF-8")
			w.WriteHeader(http.StatusNoContent)
		case "/post-201-empty-html":
			w.Header().Set("Content-Type", "text/html;charset=UTF-8")
			w.WriteHeader(http.StatusCreated)
		case "/delete-204-html":
			w.Header().Set("Content-Type", "text/html;charset=UTF-8")
			w.WriteHeader(http.StatusNoContent)
		case "/post-200-login-html":
			w.Header().Set("Content-Type", "text/html;charset=UTF-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><body>Sign in</body></html>"))
		case "/get-200-empty-html":
			w.Header().Set("Content-Type", "text/html;charset=UTF-8")
			w.WriteHeader(http.StatusOK)
		case "/post-201-nonempty-html":
			w.Header().Set("Content-Type", "text/html;charset=UTF-8")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("<html><body>Sign in</body></html>"))
		}
	}))
	defer srv.Close()

	c, err := New(Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	if status, err := c.PutJSON(ctx, "/put-204-html", map[string]any{"a": 1}, nil); err != nil || status != http.StatusNoContent {
		t.Fatalf("PUT 204 with empty HTML content-type failed: status=%d err=%v", status, err)
	}
	if status, err := c.PostJSON(ctx, "/post-201-empty-html", map[string]any{"a": 1}, nil); err != nil || status != http.StatusCreated {
		t.Fatalf("POST 201 with empty HTML content-type failed: status=%d err=%v", status, err)
	}
	if status, err := c.Delete(ctx, "/delete-204-html"); err != nil || status != http.StatusNoContent {
		t.Fatalf("DELETE 204 with empty HTML content-type failed: status=%d err=%v", status, err)
	}
	if _, err := c.PostJSON(ctx, "/post-200-login-html", map[string]any{"a": 1}, nil); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("POST 200 with HTML login body must fail with ExitPermission (5), got %d (%v)", output.ExitCodeOf(err), err)
	}
	var dst map[string]any
	if _, err := c.GetJSON(ctx, "/get-200-empty-html", &dst); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("GET 200 with empty HTML content-type must fail with ExitPermission (5), got %d (%v)", output.ExitCodeOf(err), err)
	}
	if _, err := c.PostJSON(ctx, "/post-201-nonempty-html", map[string]any{"a": 1}, nil); output.ExitCodeOf(err) != output.ExitPermission {
		t.Fatalf("POST 201 with non-empty HTML body must fail with ExitPermission (5), got %d (%v)", output.ExitCodeOf(err), err)
	}
}
