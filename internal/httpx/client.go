package httpx

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/version"
)

const (
	defaultAPITimeout   = 60 * time.Second
	defaultIdleTimeout  = 60 * time.Second
	defaultMaxJSONBytes = 64 * 1024 * 1024
	maxRedirects        = 5
	maxGetRetries       = 3
	maxRetryAfter       = 30 * time.Second
	maxDebugQueryLen    = 300
)

// Options configures an httpx.Client for a single Atlassian DC instance.
type Options struct {
	BaseURL  string
	Token    config.Secret
	CAFile   string
	Insecure bool
	Timeout  time.Duration
	Debug    bool
	DebugOut io.Writer
}

// Client is the sole HTTP transport used by atlctl domain clients (§8).
type Client struct {
	baseURL    string
	baseScheme string
	baseHost   string
	basePath   string
	origin     string
	token      config.Secret
	timeout    time.Duration
	debug      bool
	debugOut   io.Writer

	transport *http.Transport
	apiClient *http.Client
	rawClient *http.Client // no redirect following, uses api timeout

	maxJSONBytes      int64
	streamIdleTimeout time.Duration
	sleep             func(context.Context, time.Duration) error
}

type responseMeta struct {
	StatusCode int
	Header     http.Header
}

// New constructs a hardened HTTP client locked to opts.BaseURL's origin.
func New(opts Options) (*Client, error) {
	norm, err := config.NormalizeURL(opts.BaseURL)
	if err != nil {
		return nil, output.WrapError(output.ExitConfig, "invalid_url", err.Error(), "", err)
	}
	u, err := url.Parse(norm)
	if err != nil {
		return nil, output.WrapError(output.ExitConfig, "invalid_url", err.Error(), "", err)
	}
	origin, err := config.Origin(norm)
	if err != nil {
		return nil, output.WrapError(output.ExitConfig, "invalid_url", err.Error(), "", err)
	}

	tlsCfg, err := buildTLSConfig(opts.CAFile, opts.Insecure)
	if err != nil {
		return nil, err
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultAPITimeout
	}

	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		TLSClientConfig:       tlsCfg,
	}

	c := &Client{
		baseURL:           norm,
		baseScheme:        u.Scheme,
		baseHost:          u.Host,
		basePath:          strings.TrimRight(u.Path, "/"),
		origin:            origin,
		token:             opts.Token,
		timeout:           timeout,
		debug:             opts.Debug,
		debugOut:          opts.DebugOut,
		transport:         tr,
		maxJSONBytes:      defaultMaxJSONBytes,
		streamIdleTimeout: defaultIdleTimeout,
		sleep:             sleepWithContext,
	}

	c.apiClient = &http.Client{
		Transport:     tr,
		Timeout:       timeout,
		CheckRedirect: c.checkRedirect,
	}
	c.rawClient = &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return c, nil
}

func buildTLSConfig(caFile string, insecure bool) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: insecure, //nolint:gosec // explicitly configured by user via instances.<url>.insecure
	}
	if strings.TrimSpace(caFile) != "" {
		expanded, err := config.ExpandHome(strings.TrimSpace(caFile))
		if err != nil {
			return nil, output.WrapError(output.ExitConfig, "invalid_ca_file", fmt.Sprintf("expand ca_file %q: %v", caFile, err), "", err)
		}
		pemBytes, err := os.ReadFile(expanded)
		if err != nil {
			return nil, output.WrapError(output.ExitConfig, "invalid_ca_file", fmt.Sprintf("read ca_file %s: %v", expanded, err), "", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, output.NewError(output.ExitConfig, "invalid_ca_file", fmt.Sprintf("ca_file %s contains no valid PEM certificates", expanded), "")
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

// BaseURL returns the normalized instance base URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if isLoginRedirect(req.URL, c.origin) {
		return errLoginRedirect
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects: %w", maxRedirects, errTooManyRedirects)
	}
	if len(via) > 0 && via[0].Method != http.MethodGet && via[0].Method != http.MethodHead {
		return http.ErrUseLastResponse
	}
	if !config.SameOrigin(req.URL.String(), c.origin) {
		req.Header.Del("Authorization")
		req.Header.Del("Referer")
	}
	return nil
}

// RewriteToBase rehosts absolute http/https or relative URLs onto the client's BaseURL
// while preserving context path without duplication and rejecting non-http/https schemes (§8).
func (c *Client) RewriteToBase(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", output.NewError(output.ExitError, "invalid_url", "empty URL", "")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", output.WrapError(output.ExitError, "invalid_url", fmt.Sprintf("invalid URL %q", safeURL(rawURL)), "", err)
	}
	if u.Scheme != "" {
		s := strings.ToLower(u.Scheme)
		if s != "http" && s != "https" {
			return "", output.NewError(output.ExitError, "invalid_url",
				fmt.Sprintf("unsupported URL scheme %q (only http/https allowed)", u.Scheme), "")
		}
	}
	p := u.Path
	rawP := ""
	if u.RawPath != "" {
		rawP = u.EscapedPath()
	}
	if p == "" {
		p = "/"
		if rawP != "" {
			rawP = "/"
		}
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
		if rawP != "" && !strings.HasPrefix(rawP, "/") {
			rawP = "/" + rawP
		}
	}
	if c.basePath != "" {
		if p != c.basePath && !strings.HasPrefix(p, c.basePath+"/") {
			p = c.basePath + p
			if rawP != "" {
				baseEsc := (&url.URL{Path: c.basePath}).EscapedPath()
				rawP = baseEsc + rawP
			}
		}
	}
	rebuilt := url.URL{
		Scheme:   c.baseScheme,
		Host:     c.baseHost,
		Path:     p,
		RawPath:  rawP,
		RawQuery: u.RawQuery,
	}
	return rebuilt.String(), nil
}

func (c *Client) applyHeaders(req *http.Request, withAuth bool, extra map[string]string) {
	req.Header.Set("User-Agent", version.UserAgent())
	if withAuth && !c.token.IsEmpty() && config.SameOrigin(req.URL.String(), c.origin) {
		req.Header.Set("Authorization", "Bearer "+c.token.Value())
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
}

func (c *Client) logDebug(method, rawURL string, status int, dur time.Duration, nbytes int64) {
	if !c.debug || c.debugOut == nil {
		return
	}
	_, _ = fmt.Fprintf(c.debugOut, "debug: %s %s -> %d (%s, %d bytes)\n",
		method, truncateDebugURL(rawURL), status, dur.Round(time.Millisecond), nbytes)
}

func truncateDebugURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return safeURL(raw)
	}
	u.User = nil
	if len(u.RawQuery) > maxDebugQueryLen {
		u.RawQuery = u.RawQuery[:maxDebugQueryLen] + "..."
	}
	return u.String()
}

func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func retryDelay(attempt int, retryAfterHeader string) time.Duration {
	if retryAfterHeader != "" {
		if secs, err := strconv.Atoi(strings.TrimSpace(retryAfterHeader)); err == nil && secs >= 0 {
			d := time.Duration(secs) * time.Second
			if d > maxRetryAfter {
				return maxRetryAfter
			}
			return d
		}
		if t, err := http.ParseTime(retryAfterHeader); err == nil {
			d := time.Until(t)
			if d < 0 {
				d = 0
			}
			if d > maxRetryAfter {
				return maxRetryAfter
			}
			return d
		}
	}
	base := 500 * time.Millisecond << attempt // 0.5s, 1s, 2s
	jitter := time.Duration(rand.Int64N(int64(base / 4)))
	return base + jitter
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func isNonRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errLoginRedirect) || errors.Is(err, errTooManyRedirects) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	var unknownAuth x509.UnknownAuthorityError
	if errors.As(err, &unknownAuth) {
		return true
	}
	var certInvalid x509.CertificateInvalidError
	if errors.As(err, &certInvalid) {
		return true
	}
	var hostErr x509.HostnameError
	if errors.As(err, &hostErr) {
		return true
	}
	var tlsCertErr *tls.CertificateVerificationError
	return errors.As(err, &tlsCertErr)
}

func (c *Client) retryBackoff(ctx context.Context, attempt int, retryAfter, fullURL string) error {
	if serr := c.sleep(ctx, retryDelay(attempt, retryAfter)); serr != nil {
		return c.wrapTransportError(serr, fullURL)
	}
	return nil
}

// doGetRequestWithRetries retries only the request phase of an idempotent GET
// (before any response body byte is consumed by the caller).
func (c *Client) doGetRequestWithRetries(ctx context.Context, httpClient *http.Client, fullURL string, withAuth bool, headers map[string]string) (*http.Response, time.Duration, error) {
	attempts := 1 + maxGetRetries
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return nil, 0, c.wrapTransportError(err, fullURL)
		}
		c.applyHeaders(req, withAuth, headers)

		start := time.Now()
		resp, err := httpClient.Do(req)
		dur := time.Since(start)
		if err != nil {
			c.logDebug(http.MethodGet, fullURL, 0, dur, 0)
			if errors.Is(err, errLoginRedirect) {
				return nil, dur, c.loginError()
			}
			lastErr = c.wrapTransportError(err, fullURL)
			if isNonRetryableError(err) || attempt == attempts-1 || ctx.Err() != nil {
				return nil, dur, lastErr
			}
			if serr := c.retryBackoff(ctx, attempt, "", fullURL); serr != nil {
				return nil, dur, serr
			}
			continue
		}

		if isRetryableStatus(resp.StatusCode) && attempt < attempts-1 {
			drain := newIdleTimeoutReader(resp.Body, c.streamIdleTimeout, fullURL)
			_, _ = io.Copy(io.Discard, io.LimitReader(drain, 4096))
			_ = drain.Close()
			c.logDebug(http.MethodGet, fullURL, resp.StatusCode, dur, 0)
			if serr := c.retryBackoff(ctx, attempt, resp.Header.Get("Retry-After"), fullURL); serr != nil {
				return nil, dur, serr
			}
			continue
		}
		return resp, dur, nil
	}
	return nil, 0, lastErr
}

func (c *Client) doWithRetries(ctx context.Context, method, relOrAbsURL string, bodyBytes []byte, withAuth bool, headers map[string]string) (responseMeta, []byte, error) {
	fullURL, err := c.RewriteToBase(relOrAbsURL)
	if err != nil {
		return responseMeta{}, nil, err
	}
	callCtx := ctx
	if c.timeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	canRetry := method == http.MethodGet || method == http.MethodHead
	attempts := 1
	if canRetry {
		attempts = 1 + maxGetRetries
	}

	var lastMeta responseMeta
	var lastBody []byte
	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(callCtx, method, fullURL, bodyReader)
		if err != nil {
			return responseMeta{}, nil, c.wrapTransportError(err, fullURL)
		}
		c.applyHeaders(req, withAuth, headers)

		start := time.Now()
		resp, err := c.apiClient.Do(req)
		dur := time.Since(start)
		if err != nil {
			c.logDebug(method, fullURL, 0, dur, 0)
			if errors.Is(err, errLoginRedirect) {
				return responseMeta{}, nil, c.loginError()
			}
			lastErr = c.wrapTransportError(err, fullURL)
			if !canRetry || isNonRetryableError(err) || attempt == attempts-1 || callCtx.Err() != nil {
				return responseMeta{}, nil, lastErr
			}
			if serr := c.retryBackoff(callCtx, attempt, "", fullURL); serr != nil {
				return responseMeta{}, nil, serr
			}
			continue
		}

		// Detect non-GET login redirect returned via ErrUseLastResponse.
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			reqURL := req.URL
			if resp.Request != nil && resp.Request.URL != nil {
				reqURL = resp.Request.URL
			}
			if loc := resp.Header.Get("Location"); c.isLoginLocation(reqURL, loc) {
				_ = resp.Body.Close()
				c.logDebug(method, fullURL, resp.StatusCode, dur, 0)
				return responseMeta{}, nil, c.loginError()
			}
		}

		limited := io.LimitReader(resp.Body, c.maxJSONBytes+1)
		data, rerr := io.ReadAll(limited)
		_ = resp.Body.Close()
		c.logDebug(method, fullURL, resp.StatusCode, dur, int64(len(data)))
		if rerr != nil {
			lastErr = c.wrapTransportError(rerr, fullURL)
			if !canRetry || attempt == attempts-1 || callCtx.Err() != nil {
				return responseMeta{}, nil, lastErr
			}
			if serr := c.retryBackoff(callCtx, attempt, "", fullURL); serr != nil {
				return responseMeta{}, nil, serr
			}
			continue
		}
		if int64(len(data)) > c.maxJSONBytes {
			return responseMeta{}, nil, output.NewError(output.ExitError, "response_too_large",
				fmt.Sprintf("response from %s exceeded %d byte limit", safeURL(fullURL), c.maxJSONBytes), "")
		}

		if canRetry && isRetryableStatus(resp.StatusCode) && attempt < attempts-1 {
			if serr := c.retryBackoff(callCtx, attempt, resp.Header.Get("Retry-After"), fullURL); serr != nil {
				return responseMeta{}, nil, serr
			}
			continue
		}

		lastMeta = responseMeta{StatusCode: resp.StatusCode, Header: resp.Header}
		lastBody = data
		return lastMeta, lastBody, nil
	}
	return lastMeta, lastBody, lastErr
}

func isUnexpectedHTMLResponse(statusCode int, contentType string, body []byte) bool {
	if statusCode == http.StatusNoContent {
		return false
	}
	if statusCode == http.StatusCreated && len(bytes.TrimSpace(body)) == 0 {
		return false
	}
	return isHTMLContentType(contentType)
}

// GetJSON performs an authenticated GET expecting JSON (up to 64 MiB).
func (c *Client) GetJSON(ctx context.Context, relPath string, dst any) (http.Header, error) {
	headers := map[string]string{"Accept": "application/json"}
	resp, data, err := c.doWithRetries(ctx, http.MethodGet, relPath, nil, true, headers)
	if err != nil {
		return nil, err
	}
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.Header, c.mapHTTPStatusError(resp.StatusCode, data, ct)
	}
	if isUnexpectedHTMLResponse(resp.StatusCode, ct, data) {
		return resp.Header, c.loginError()
	}
	if dst != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return resp.Header, output.WrapError(output.ExitError, "invalid_json",
				fmt.Sprintf("invalid JSON response from %s: %v", safeURL(c.baseURL+relPath), err), "", err)
		}
	}
	return resp.Header, nil
}

// GetJSONNoAuth performs an unauthenticated GET expecting JSON (e.g., Jira serverInfo).
func (c *Client) GetJSONNoAuth(ctx context.Context, relPath string, dst any) error {
	headers := map[string]string{"Accept": "application/json"}
	resp, data, err := c.doWithRetries(ctx, http.MethodGet, relPath, nil, false, headers)
	if err != nil {
		return err
	}
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.mapHTTPStatusError(resp.StatusCode, data, ct)
	}
	if isUnexpectedHTMLResponse(resp.StatusCode, ct, data) {
		return c.loginError()
	}
	if dst != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return output.WrapError(output.ExitError, "invalid_json",
				fmt.Sprintf("invalid JSON response from %s: %v", safeURL(c.baseURL+relPath), err), "", err)
		}
	}
	return nil
}

// GetBytesNoAuth performs an unauthenticated GET returning raw bytes (e.g., Confluence XML manifest).
func (c *Client) GetBytesNoAuth(ctx context.Context, relPath string) ([]byte, int, error) {
	resp, data, err := c.doWithRetries(ctx, http.MethodGet, relPath, nil, false, nil)
	if err != nil {
		return nil, 0, err
	}
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, resp.StatusCode, c.mapHTTPStatusError(resp.StatusCode, data, ct)
	}
	if isUnexpectedHTMLResponse(resp.StatusCode, ct, data) {
		return data, resp.StatusCode, c.loginError()
	}
	return data, resp.StatusCode, nil
}

// PostJSON sends an authenticated JSON POST (never retried automatically).
func (c *Client) PostJSON(ctx context.Context, relPath string, body any, dst any) (int, error) {
	return c.mutateJSON(ctx, http.MethodPost, relPath, body, dst)
}

// PutJSON sends an authenticated JSON PUT (never retried automatically).
func (c *Client) PutJSON(ctx context.Context, relPath string, body any, dst any) (int, error) {
	return c.mutateJSON(ctx, http.MethodPut, relPath, body, dst)
}

func (c *Client) mutateJSON(ctx context.Context, method, relPath string, body any, dst any) (int, error) {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return 0, output.WrapError(output.ExitError, "marshal_error", fmt.Sprintf("encode request body: %v", err), "", err)
		}
	}
	headers := map[string]string{
		"Accept":       "application/json",
		"Content-Type": "application/json",
	}
	resp, data, err := c.doWithRetries(ctx, method, relPath, raw, true, headers)
	if err != nil {
		return 0, err
	}
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, c.mapHTTPStatusError(resp.StatusCode, data, ct)
	}
	if isUnexpectedHTMLResponse(resp.StatusCode, ct, data) {
		return resp.StatusCode, c.loginError()
	}
	if dst != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return resp.StatusCode, output.WrapError(output.ExitError, "invalid_json",
				fmt.Sprintf("invalid JSON response: %v", err), "", err)
		}
	}
	return resp.StatusCode, nil
}

// Delete sends an authenticated DELETE (never retried automatically).
func (c *Client) Delete(ctx context.Context, relPath string) (int, error) {
	headers := map[string]string{"Accept": "application/json"}
	resp, data, err := c.doWithRetries(ctx, http.MethodDelete, relPath, nil, true, headers)
	if err != nil {
		return 0, err
	}
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, c.mapHTTPStatusError(resp.StatusCode, data, ct)
	}
	if isUnexpectedHTMLResponse(resp.StatusCode, ct, data) {
		return resp.StatusCode, c.loginError()
	}
	return resp.StatusCode, nil
}

// PostForm sends an authenticated form POST (e.g., Confluence movepage.action).
func (c *Client) PostForm(ctx context.Context, relPath string, values url.Values, extraHeaders map[string]string) (int, http.Header, []byte, error) {
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for k, v := range extraHeaders {
		headers[k] = v
	}
	var raw []byte
	if values != nil {
		raw = []byte(values.Encode())
	}
	resp, data, err := c.doWithRetries(ctx, http.MethodPost, relPath, raw, true, headers)
	if err != nil {
		return 0, nil, nil, err
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, resp.Header, data, c.mapHTTPStatusError(resp.StatusCode, data, resp.Header.Get("Content-Type"))
	}
	return resp.StatusCode, resp.Header, data, nil
}

// HeadOrGetNoRedirect fetches relOrAbsURL rehosted to BaseURL without following redirects
// (used to expand Confluence /x/<tiny> short links via Location header).
func (c *Client) HeadOrGetNoRedirect(ctx context.Context, rawURL string) (int, string, error) {
	fullURL, err := c.RewriteToBase(rawURL)
	if err != nil {
		return 0, "", err
	}
	callCtx := ctx
	if c.timeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	resp, dur, err := c.doGetRequestWithRetries(callCtx, c.rawClient, fullURL, true, nil)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	c.logDebug(http.MethodGet, fullURL, resp.StatusCode, dur, 0)

	loc := resp.Header.Get("Location")
	var reqURL *url.URL
	if resp.Request != nil && resp.Request.URL != nil {
		reqURL = resp.Request.URL
	} else {
		reqURL, _ = url.Parse(fullURL)
	}
	if loc != "" && c.isLoginLocation(reqURL, loc) {
		return resp.StatusCode, "", c.loginError()
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, "", c.mapHTTPStatusError(resp.StatusCode, nil, resp.Header.Get("Content-Type"))
	}
	return resp.StatusCode, loc, nil
}
