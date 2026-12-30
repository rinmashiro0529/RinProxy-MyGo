package websearch

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	coretransport "cpa-quota-mygo/internal/core/transport"
)

func ValidateKey(raw []byte) (string, Reason) {
	key := strings.TrimSpace(string(raw))
	switch {
	case key == "":
		return "", ReasonNotConfigured
	case !utf8.ValidString(key), len(key) > 4096, strings.ContainsFunc(key, unicode.IsControl):
		return "", ReasonInvalidRequest
	}
	return key, ReasonCompleted
}

// ValidatePublicURL performs the syntactic validation applied to provider
// results. Fetching a model-selected URL requires the stronger network-layer
// checks in the fetch path; this helper never performs DNS or network I/O.
func ValidatePublicURL(raw string) bool {
	if raw == "" || raw != strings.TrimSpace(raw) || strings.Contains(raw, `\`) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

func ContainsPrivateData(value, key, endpoint string) bool {
	decoded, _ := url.QueryUnescape(value)
	escapedKey := url.QueryEscape(key)
	for _, candidate := range []string{value, decoded} {
		if key != "" && strings.Contains(candidate, key) {
			return true
		}
		if escapedKey != "" && strings.Contains(candidate, escapedKey) {
			return true
		}
		lower := strings.ToLower(candidate)
		if strings.Contains(lower, "api_key") || endpoint != "" && strings.Contains(lower, strings.ToLower(endpoint)) {
			return true
		}
	}
	return false
}

// ReadBoundedJSON reads a response body at most once and never exposes body
// or transport diagnostics. A declared length over limit is rejected without
// consuming a single byte; cancellation closes the body exactly once.
func ReadBoundedJSON(ctx context.Context, resp *http.Response, limit int64) ([]byte, bool) {
	if resp == nil || resp.Body == nil || limit < 0 {
		return nil, false
	}
	closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
	stop := context.AfterFunc(ctx, closeBody)
	defer func() { stop(); closeBody() }()
	if resp.ContentLength > limit {
		return nil, false
	}
	reader := io.Reader(resp.Body)
	if limit < math.MaxInt64 {
		reader = io.LimitReader(resp.Body, limit+1)
	}
	body, err := io.ReadAll(reader)
	if err != nil || int64(len(body)) > limit || ctx.Err() != nil {
		return nil, false
	}
	return body, true
}

func ClassifyHTTPStatus(status int, retryAfter string, at time.Time) (Reason, time.Duration) {
	var reason Reason
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		reason = ReasonKeyRejected
	case status == http.StatusPaymentRequired:
		reason = ReasonOutOfCredits
	case status == http.StatusTooManyRequests:
		reason = ReasonRateLimited
	case status >= 500 && status <= 599:
		reason = ReasonUnavailable
	case status >= 400 && status <= 499:
		reason = ReasonInvalidRequest
	default:
		reason = ReasonFailed
	}
	var wait time.Duration
	if retryAt := coretransport.ParseRetryAfter(retryAfter, at); retryAt != nil {
		wait = retryAt.Sub(at)
		if wait < 0 {
			wait = 0
		}
	}
	return reason, wait
}
