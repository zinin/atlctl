package config

import (
	"fmt"
	"net/url"
	"strings"
)

// NormalizeURL lowercases scheme and host, strips default ports (80/443), and removes trailing slashes.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported URL scheme %q (must be http or https)", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", fmt.Errorf("URL %q has no host", raw)
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	netloc := host
	if strings.Contains(host, ":") {
		netloc = "[" + host + "]"
	}
	if port != "" {
		netloc += ":" + port
	}
	p := strings.TrimRight(u.Path, "/")
	return scheme + "://" + netloc + p, nil
}

// DisplayHost returns host + non-default port + context path for compact headers (§9.1).
func DisplayHost(normalizedURL string) string {
	u, err := url.Parse(normalizedURL)
	if err != nil || u.Host == "" {
		return normalizedURL
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	netloc := host
	if strings.Contains(host, ":") {
		netloc = "[" + host + "]"
	}
	if port != "" {
		netloc += ":" + port
	}
	p := strings.TrimRight(u.Path, "/")
	return netloc + p
}

// Origin returns scheme://host[:non-default-port] for origin comparison.
func Origin(raw string) (string, error) {
	norm, err := NormalizeURL(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(norm)
	if err != nil {
		return "", err
	}
	return u.Scheme + "://" + u.Host, nil
}

// SameOrigin reports whether two URLs share exact scheme, host, and effective port.
func SameOrigin(a, b string) bool {
	oa, errA := Origin(a)
	ob, errB := Origin(b)
	return errA == nil && errB == nil && oa == ob
}

func hostPortPath(raw string) (host, port, path string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", "", false
	}
	host = strings.ToLower(u.Hostname())
	if host == "" {
		return "", "", "", false
	}
	port = u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	path = strings.TrimRight(u.Path, "/")
	return host, port, path, true
}

// SameHostIgnoreScheme compares two URLs ignoring http vs https when default ports are used (§7.2).
func SameHostIgnoreScheme(a, b string) bool {
	ha, pa, pathA, okA := hostPortPath(a)
	hb, pb, pathB, okB := hostPortPath(b)
	return okA && okB && ha == hb && pa == pb && pathA == pathB
}

// URLHasPrefix reports whether targetURL falls under baseURL (ignoring http/https default ports)
// and enforces a path segment boundary so /confluence does not match /confluence2.
// On match it returns the remaining path after baseURL's context path.
func URLHasPrefix(targetURL, baseURL string) (string, bool) {
	ht, pt, pathT, okT := hostPortPath(targetURL)
	hb, pb, pathB, okB := hostPortPath(baseURL)
	if !okT || !okB || ht != hb || pt != pb {
		return "", false
	}
	if pathB == "" {
		return pathT, true
	}
	if pathT == pathB {
		return "", true
	}
	if strings.HasPrefix(pathT, pathB+"/") {
		return pathT[len(pathB):], true
	}
	return "", false
}
