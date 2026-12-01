package httpx

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func TestAuthSentOnlyToOriginAndStrippedOnCrossOriginRedirect(t *testing.T) {
	canary := "atlctl-canary-redirect-token"
	var otherAuth atomic.Value
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"from":"other"}`))
	}))
	defer otherSrv.Close()

	var sameAuth atomic.Value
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

	var out map[string]string
	if _, err := c.GetJSON(context.Background(), "/redirect-same", &out); err != nil {
		t.Fatalf("same-origin redirect failed: %v", err)
	}
	if got := sameAuth.Load(); got != "Bearer "+canary {
		t.Fatalf("same-origin auth = %v, want Bearer token", got)
	}

	if _, err := c.GetJSON(context.Background(), "/redirect-other", &out); err != nil {
		t.Fatalf("cross-origin redirect failed: %v", err)
	}
	if got := otherAuth.Load(); got != "" {
		t.Fatalf("cross-origin redirect leaked Authorization header: %v", got)
	}

	if _, err := c.GetJSON(context.Background(), "/loop", &out); err == nil {
		t.Fatalf("expected error on >5 redirects")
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
	defer sr.Body.Close()
	_, readErr := io.ReadAll(sr.Body)
	if readErr == nil {
		t.Fatalf("expected stream idle timeout error")
	}
}
