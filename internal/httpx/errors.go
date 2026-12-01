package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

var (
	errLoginRedirect    = errors.New("redirected to login page")
	errTooManyRedirects = errors.New("too many redirects")
)

type jiraErrorBody struct {
	ErrorMessages []string          `json:"errorMessages"`
	Errors        map[string]string `json:"errors"`
	Message       string            `json:"message"`
}

func isLoginRedirect(target *url.URL, instanceOrigin string) bool {
	if target == nil {
		return false
	}
	rawSegs := strings.Split(strings.ToLower(target.Path), "/")
	segs := make([]string, 0, len(rawSegs))
	for _, s := range rawSegs {
		if s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return false
	}
	last := segs[len(segs)-1]
	switch last {
	case "login.jsp", "login.action", "dologin.action":
		return true
	}
	for i := 0; i+2 < len(segs); i++ {
		if segs[i] == "plugins" && segs[i+1] == "servlet" {
			switch segs[i+2] {
			case "samlsso", "samlconsumer", "oidc":
				return true
			}
		}
	}
	if !config.SameOrigin(target.String(), instanceOrigin) {
		if last == "login" {
			return true
		}
		for _, seg := range segs {
			if seg == "sso" || seg == "saml" {
				return true
			}
		}
	}
	return false
}

func (c *Client) isLoginLocation(reqURL *url.URL, rawLocation string) bool {
	rawLocation = strings.TrimSpace(rawLocation)
	if rawLocation == "" || reqURL == nil {
		return false
	}
	ref, err := url.Parse(rawLocation)
	if err != nil {
		return false
	}
	return isLoginRedirect(reqURL.ResolveReference(ref), c.origin)
}

func isHTMLContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	return strings.HasPrefix(ct, "text/html") || strings.Contains(ct, "application/xhtml+xml")
}

func loginError(baseURL string) *output.CLIError {
	target := strings.TrimSpace(baseURL)
	if target == "" {
		target = "<url>"
	}
	return output.NewError(
		output.ExitPermission,
		"auth_login_redirect",
		"authentication failed (redirected to login page)",
		fmt.Sprintf("verify your token or ask the user to run: atlctl auth login %s", target),
	)
}

func (c *Client) loginError() *output.CLIError {
	return loginError(c.baseURL)
}

func (c *Client) redactToken(s string) string {
	tok := c.token.Value()
	if tok == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, tok, "***")
}

func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<unparseable URL>"
	}
	return u.Scheme + "://" + u.Host + u.Path
}

func extractServerError(body []byte, redact func(string) string) string {
	if len(body) == 0 {
		return ""
	}
	var parsed jiraErrorBody
	if err := json.Unmarshal(body, &parsed); err == nil {
		var parts []string
		for _, m := range parsed.ErrorMessages {
			if s := strings.TrimSpace(m); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parsed.Errors) > 0 {
			keys := make([]string, 0, len(parsed.Errors))
			for k := range parsed.Errors {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				if s := strings.TrimSpace(parsed.Errors[k]); s != "" {
					parts = append(parts, fmt.Sprintf("%s: %s", k, s))
				}
			}
		}
		if len(parts) == 0 && strings.TrimSpace(parsed.Message) != "" {
			parts = append(parts, strings.TrimSpace(parsed.Message))
		}
		if len(parts) > 0 {
			joined := strings.Join(parts, "; ")
			if redact != nil {
				joined = redact(joined)
			}
			return joined
		}
	}
	text := strings.TrimSpace(string(body))
	if redact != nil {
		text = redact(text)
	}
	runes := []rune(text)
	if len(runes) > 300 {
		text = string(runes[:300]) + "…"
	}
	return text
}

func (c *Client) mapHTTPStatusError(status int, body []byte, contentType string) error {
	if isHTMLContentType(contentType) && (status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusOK) {
		return c.loginError()
	}
	detail := ""
	if !isHTMLContentType(contentType) {
		detail = extractServerError(body, c.redactToken)
	}
	switch status {
	case http.StatusBadRequest:
		msg := "bad request (HTTP 400)"
		if detail != "" {
			msg = fmt.Sprintf("HTTP 400: %s", detail)
		}
		return output.NewError(output.ExitError, "bad_request", msg, "")
	case http.StatusUnauthorized:
		return output.NewError(
			output.ExitPermission,
			"unauthorized",
			fmt.Sprintf("token rejected for %s (HTTP 401)", c.baseURL),
			fmt.Sprintf("ask the user to run: atlctl auth login %s", c.baseURL),
		)
	case http.StatusForbidden:
		msg := "permission denied (HTTP 403)"
		if detail != "" {
			msg = fmt.Sprintf("permission denied (HTTP 403): %s", detail)
		}
		return output.NewError(output.ExitPermission, "forbidden", msg, "")
	case http.StatusNotFound:
		msg := "resource not found (HTTP 404)"
		if detail != "" {
			msg = fmt.Sprintf("not found (HTTP 404): %s", detail)
		}
		return output.NewError(output.ExitNotFound, "not_found", msg, "verify the target; do not retry another profile automatically")
	case http.StatusConflict:
		msg := "conflict (HTTP 409)"
		if detail != "" {
			msg = fmt.Sprintf("conflict (HTTP 409): %s", detail)
		}
		return output.NewError(output.ExitConflict, "conflict", msg, "re-read the resource and retry")
	case http.StatusRequestEntityTooLarge:
		return output.NewError(output.ExitError, "too_large", "request payload too large (HTTP 413)", "")
	case http.StatusTooManyRequests:
		return output.NewError(output.ExitNetwork, "rate_limited", "server rate limited requests (HTTP 429)", "check network/VPN and retry later")
	default:
		if status >= 500 {
			msg := fmt.Sprintf("server error (HTTP %d)", status)
			if detail != "" {
				msg = fmt.Sprintf("server error (HTTP %d): %s", status, detail)
			}
			return output.NewError(output.ExitNetwork, "server_error", msg, "check network/VPN or server health")
		}
		msg := fmt.Sprintf("unexpected HTTP %d", status)
		if detail != "" {
			msg = fmt.Sprintf("HTTP %d: %s", status, detail)
		}
		return output.NewError(output.ExitError, "http_error", msg, "")
	}
}

func (c *Client) wrapTransportError(err error, targetURL string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errLoginRedirect) {
		return c.loginError()
	}
	var ce *output.CLIError
	if errors.As(err, &ce) {
		return ce
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return output.NewError(output.ExitNetwork, "timeout",
			fmt.Sprintf("request timed out for %s", safeURL(targetURL)),
			"check network/VPN or increase --timeout")
	}
	// Strip url.Error raw URL so query strings or userinfo can never leak.
	var ue *url.Error
	cause := err
	if errors.As(err, &ue) && ue.Err != nil {
		cause = ue.Err
	}
	return output.WrapError(
		output.ExitNetwork,
		"network_error",
		fmt.Sprintf("request to %s failed: %v", safeURL(targetURL), cause),
		"check network/VPN, DNS, or TLS settings",
		cause,
	)
}
