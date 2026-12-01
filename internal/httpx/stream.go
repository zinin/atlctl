package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zinin/atlctl/internal/output"
)

// MultipartFile describes one file part for multipart uploads.
type MultipartFile struct {
	FieldName   string
	FileName    string
	ContentType string
	Reader      io.Reader
}

// StreamResponse holds an open download stream with response metadata.
type StreamResponse struct {
	Body          io.ReadCloser
	ContentLength int64
	Chunked       bool
	ContentType   string
	StatusCode    int
}

// OpenStream opens a streaming GET rehosted to BaseURL without a total request timeout,
// enforcing an idle read timeout (60s by default) between chunks (§8).
func (c *Client) OpenStream(ctx context.Context, rawURL string) (*StreamResponse, error) {
	fullURL, err := c.RewriteToBase(rawURL)
	if err != nil {
		return nil, err
	}
	streamClient := &http.Client{
		Transport:     c.transport,
		CheckRedirect: c.checkRedirect,
	}
	resp, dur, err := c.doGetRequestWithRetries(ctx, streamClient, fullURL, true, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errReader := newIdleTimeoutReader(resp.Body, c.streamIdleTimeout, fullURL)
		data, _ := io.ReadAll(io.LimitReader(errReader, 64*1024))
		_ = errReader.Close()
		_ = resp.Body.Close()
		c.logDebug(http.MethodGet, fullURL, resp.StatusCode, dur, int64(len(data)))
		return nil, c.mapHTTPStatusError(resp.StatusCode, data, resp.Header.Get("Content-Type"))
	}
	c.logDebug(http.MethodGet, fullURL, resp.StatusCode, dur, resp.ContentLength)

	chunked := resp.ContentLength < 0
	for _, te := range resp.TransferEncoding {
		if strings.EqualFold(te, "chunked") {
			chunked = true
			break
		}
	}
	body := newIdleTimeoutReader(resp.Body, c.streamIdleTimeout, fullURL)
	return &StreamResponse{
		Body:          body,
		ContentLength: resp.ContentLength,
		Chunked:       chunked,
		ContentType:   resp.Header.Get("Content-Type"),
		StatusCode:    resp.StatusCode,
	}, nil
}

type idleTimeoutReader struct {
	rc       io.ReadCloser
	timeout  time.Duration
	url      string
	timedOut atomic.Bool
	closeMu  sync.Mutex
	closed   bool
}

func newIdleTimeoutReader(rc io.ReadCloser, timeout time.Duration, targetURL string) io.ReadCloser {
	if timeout <= 0 {
		return rc
	}
	return &idleTimeoutReader{rc: rc, timeout: timeout, url: targetURL}
}

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	timer := time.AfterFunc(r.timeout, func() {
		r.timedOut.Store(true)
		_ = r.Close()
	})
	n, err := r.rc.Read(p)
	timer.Stop()
	if err != nil && r.timedOut.Load() {
		return n, output.NewError(output.ExitNetwork, "stream_idle_timeout",
			fmt.Sprintf("download stalled for %s (>%s idle)", safeURL(r.url), r.timeout),
			"check network/VPN and retry")
	}
	return n, err
}

func (r *idleTimeoutReader) Close() error {
	r.closeMu.Lock()
	defer r.closeMu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	return r.rc.Close()
}

var quoteEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "%0D", "\n", "%0A")

func escapeQuotes(s string) string {
	return quoteEscaper.Replace(s)
}

// PostMultipart streams a multipart/form-data POST with explicit per-file Content-Type headers.
func (c *Client) PostMultipart(ctx context.Context, relPath string, files []MultipartFile, fields map[string]string, extraHeaders map[string]string, dst any) (int, error) {
	fullURL, err := c.RewriteToBase(relPath)
	if err != nil {
		return 0, err
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, pr)
	if err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return 0, c.wrapTransportError(err, fullURL)
	}

	errCh := make(chan error, 1)
	go func() {
		defer func() { _ = pw.Close() }()
		for k, v := range fields {
			h := make(textproto.MIMEHeader)
			h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"`, escapeQuotes(k)))
			part, err := mw.CreatePart(h)
			if err != nil {
				_ = pw.CloseWithError(err)
				errCh <- err
				return
			}
			if _, err := io.WriteString(part, v); err != nil {
				_ = pw.CloseWithError(err)
				errCh <- err
				return
			}
		}
		for _, f := range files {
			ct := f.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			fieldName := f.FieldName
			if fieldName == "" {
				fieldName = "file"
			}
			h := make(textproto.MIMEHeader)
			h.Set("Content-Disposition",
				fmt.Sprintf(`form-data; name="%s"; filename="%s"`, escapeQuotes(fieldName), escapeQuotes(f.FileName)))
			h.Set("Content-Type", ct)
			part, err := mw.CreatePart(h)
			if err != nil {
				_ = pw.CloseWithError(err)
				errCh <- err
				return
			}
			if _, err := io.Copy(part, f.Reader); err != nil {
				_ = pw.CloseWithError(err)
				errCh <- err
				return
			}
		}
		if err := mw.Close(); err != nil {
			_ = pw.CloseWithError(err)
			errCh <- err
			return
		}
		errCh <- nil
	}()
	headers := map[string]string{
		"Accept":       "application/json",
		"Content-Type": contentType,
	}
	for k, v := range extraHeaders {
		headers[k] = v
	}
	c.applyHeaders(req, true, headers)

	start := time.Now()
	resp, err := c.apiClient.Do(req)
	dur := time.Since(start)
	_ = pr.Close()
	writeErr := <-errCh
	if err != nil {
		c.logDebug(http.MethodPost, fullURL, 0, dur, 0)
		if errors.Is(err, errLoginRedirect) {
			return 0, c.loginError()
		}
		return 0, c.wrapTransportError(err, fullURL)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		reqURL := req.URL
		if resp.Request != nil && resp.Request.URL != nil {
			reqURL = resp.Request.URL
		}
		if loc := resp.Header.Get("Location"); c.isLoginLocation(reqURL, loc) {
			_ = resp.Body.Close()
			c.logDebug(http.MethodPost, fullURL, resp.StatusCode, dur, 0)
			return 0, c.loginError()
		}
	}
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, c.maxJSONBytes+1))
	_ = resp.Body.Close()
	c.logDebug(http.MethodPost, fullURL, resp.StatusCode, dur, int64(len(data)))
	if rerr != nil {
		return 0, c.wrapTransportError(rerr, fullURL)
	}
	if int64(len(data)) > c.maxJSONBytes {
		return 0, output.NewError(output.ExitError, "response_too_large",
			fmt.Sprintf("response from %s exceeded %d byte limit", safeURL(fullURL), c.maxJSONBytes), "")
	}
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, c.mapHTTPStatusError(resp.StatusCode, data, ct)
	}
	if writeErr != nil {
		return 0, output.WrapError(output.ExitError, "upload_error", fmt.Sprintf("stream upload body: %v", writeErr), "", writeErr)
	}
	if isUnexpectedHTMLResponse(resp.StatusCode, ct, data) {
		return resp.StatusCode, c.loginError()
	}
	if dst != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return resp.StatusCode, output.WrapError(output.ExitError, "invalid_json",
				fmt.Sprintf("invalid JSON upload response: %v", err), "", err)
		}
	}
	return resp.StatusCode, nil
}
