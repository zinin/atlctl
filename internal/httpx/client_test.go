package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
