package edge

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

var (
	ErrForbiddenHost   = errors.New("forbidden_host")
	ErrForbiddenOrigin = errors.New("forbidden_cross_origin")
)

func isLoopbackHostname(host string) bool {
	h := strings.TrimSpace(host)
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	switch strings.ToLower(h) {
	case "127.0.0.1", "::1", "localhost":
		return true
	default:
		return false
	}
}

func extractHostOnly(hostPort string) (string, bool) {
	raw := strings.TrimSpace(hostPort)
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "[") {
		if strings.HasSuffix(raw, "]") {
			return raw[1 : len(raw)-1], true
		}
		h, p, err := net.SplitHostPort(raw)
		if err != nil || p == "" {
			return "", false
		}
		return h, true
	}
	if strings.Contains(raw, ":") {
		h, p, err := net.SplitHostPort(raw)
		if err != nil || p == "" {
			return "", false
		}
		return h, true
	}
	return raw, true
}

// ValidateLocalBoundary defends the local :8317 Relay Edge against DNS Rebinding
// and cross-site browser requests:
// 1. Host header MUST exist and resolve strictly to 127.0.0.1, [::1], or localhost;
// 2. Sec-Fetch-Site: cross-site is rejected with 403;
// 3. Any non-empty Origin header MUST be http/https on a loopback hostname.
func ValidateLocalBoundary(r *http.Request) error {
	if r == nil {
		return ErrForbiddenHost
	}
	host, ok := extractHostOnly(r.Host)
	if !ok || !isLoopbackHostname(host) {
		return ErrForbiddenHost
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return ErrForbiddenOrigin
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			return ErrForbiddenOrigin
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !isLoopbackHostname(u.Hostname()) {
			return ErrForbiddenOrigin
		}
	}
	return nil
}
