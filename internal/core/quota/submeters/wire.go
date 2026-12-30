package submeters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

const maxMeterResponseBytes = 4 << 20 // 4 MiB

type raw = json.RawMessage
type object map[string]raw

func upstreamErr(kind domain.ErrorKind, status int) *domain.CPAError {
	return &domain.CPAError{Kind: kind, Layer: domain.Upstream, StatusCode: status}
}

func invalidResponse() error {
	return upstreamErr(domain.InvalidResponse, 0)
}

func doMeterRequest(doer HTTPDoer, req *http.Request, now time.Time) ([]byte, error) {
	resp, err := doer.Do(req)
	if err != nil {
		var netErr net.Error
		switch {
		case errors.Is(err, context.Canceled):
			return nil, upstreamErr(domain.Cancelled, 0)
		case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
			return nil, upstreamErr(domain.Timeout, 0)
		default:
			return nil, upstreamErr(domain.Network, 0)
		}
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, maxMeterResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, upstreamErr(domain.Cancelled, 0)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, upstreamErr(domain.Timeout, 0)
		}
		return nil, upstreamErr(domain.Network, 0)
	}
	if len(body) > maxMeterResponseBytes {
		return nil, upstreamErr(domain.ResponseTooLarge, resp.StatusCode)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, nil
	}
	return nil, mapHTTPStatus(resp.StatusCode, resp.Header, now)
}

func mapHTTPStatus(status int, h http.Header, now time.Time) error {
	var kind domain.ErrorKind
	switch {
	case status == http.StatusUnauthorized:
		kind = domain.UpstreamUnauthorized
	case status == http.StatusForbidden:
		kind = domain.RequestRejected
	case status == http.StatusTooManyRequests:
		kind = domain.RateLimited
	case status == http.StatusNotFound || status == http.StatusNotImplemented:
		kind = domain.EndpointUnavailable
	case status >= 300 && status < 400:
		kind = domain.RedirectRefused
	case status >= 500:
		kind = domain.UpstreamFailure
	default:
		kind = domain.RequestRejected
	}
	err := upstreamErr(kind, status)
	if kind == domain.RateLimited && h != nil {
		if retryAt := parseRetryAfter(h.Get("Retry-After"), now); retryAt != nil {
			err.RetryAt = retryAt
		}
	}
	return err
}

func parseRetryAfter(rawHeader string, now time.Time) *time.Time {
	s := strings.TrimSpace(rawHeader)
	if s == "" {
		return nil
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil && secs >= 0 {
		t := now.Add(time.Duration(secs) * time.Second).UTC()
		return &t
	}
	if parsed, err := http.ParseTime(s); err == nil {
		t := parsed.UTC()
		return &t
	}
	return nil
}

func newSnapshot(provider ProviderID, o object, now time.Time) *MeterSnapshot {
	fetched := now.UTC()
	return &MeterSnapshot{
		Provider:   provider,
		ObservedAt: timestamp(o.get("observed_at", "observedAt")),
		FetchedAt:  &fetched,
	}
}

func attachPace(w *MeterWindow, now time.Time) {
	if w == nil {
		return
	}
	// Derive WindowStart only when ResetAt and positive DurationSeconds are both known.
	if w.WindowStart == nil && w.ResetAt != nil && w.DurationSeconds != nil && *w.DurationSeconds > 0 {
		const maxSecs = math.MaxInt64 / int64(time.Second)
		if *w.DurationSeconds <= maxSecs {
			start := w.ResetAt.UTC().Add(-time.Duration(*w.DurationSeconds) * time.Second)
			w.WindowStart = &start
		}
	}
	if w.WindowStart == nil || w.ResetAt == nil || w.UsedFraction == nil {
		w.PaceDeltaFraction = nil
		return
	}
	w.PaceDeltaFraction = ComputePaceDeltaFraction(now, *w.WindowStart, *w.ResetAt, *w.UsedFraction)
}

func obj(v raw) object {
	if len(v) == 0 {
		return nil
	}
	var o object
	if json.Unmarshal(v, &o) != nil {
		return nil
	}
	return o
}

func array(v raw) []raw {
	if len(v) == 0 {
		return nil
	}
	var a []raw
	if json.Unmarshal(v, &a) != nil {
		return nil
	}
	return a
}

func missing(v raw) bool {
	return len(v) == 0 || bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

func (o object) get(keys ...string) raw {
	if o == nil {
		return nil
	}
	for _, k := range keys {
		if !missing(o[k]) {
			return o[k]
		}
	}
	return nil
}

func text(v raw) string {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

func (o object) str(keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(text(o[k])); s != "" {
			return s
		}
	}
	return ""
}

func scalar(v raw) string {
	v = bytes.TrimSpace(v)
	if len(v) > 0 && v[0] == '"' {
		return strings.TrimSpace(text(v))
	}
	return string(v)
}

func number(v raw) *float64 {
	if missing(v) {
		return nil
	}
	n, err := strconv.ParseFloat(scalar(v), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil
	}
	return &n
}

func boolean(v raw) *bool {
	if missing(v) {
		return nil
	}
	switch strings.ToLower(scalar(v)) {
	case "true", "1":
		return ptr(true)
	case "false", "0":
		return ptr(false)
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

func durationSeconds(v raw) *int64 {
	n := number(v)
	if n == nil || *n <= 0 {
		return nil
	}
	if *n >= float64(math.MaxInt64/int64(time.Second)) || math.Trunc(*n) != *n {
		return nil
	}
	return ptr(int64(*n))
}

func timestamp(v raw) *time.Time {
	if missing(v) {
		return nil
	}
	if s := strings.TrimSpace(text(v)); s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return ptr(t.UTC())
		}
		if t, err := time.Parse("2006-01-02", s); err == nil {
			return ptr(t.UTC())
		}
	}
	if n := number(v); n != nil && *n >= -62135596800 && *n < 253402300800 {
		sec, frac := math.Modf(*n)
		return ptr(time.Unix(int64(sec), int64(frac*1e9)).UTC())
	}
	return nil
}

func resetTime(abs, rel raw, now time.Time) *time.Time {
	if t := timestamp(abs); t != nil {
		return t
	}
	if n := number(rel); n != nil && *n >= 0 && *n < float64(math.MaxInt64)/1e9 {
		return ptr(now.UTC().Add(time.Duration(*n * 1e9)))
	}
	return nil
}

func percentFraction(v raw) *float64 {
	n := number(v)
	if n == nil || *n < 0 {
		return nil
	}
	return ptr(*n / 100)
}

func usedFractionFromObject(w object) *float64 {
	if f := number(w.get("used_fraction", "usedFraction")); f != nil && *f >= 0 {
		return f
	}
	if p := percentFraction(w.get("used_percent", "usedPercent", "utilization")); p != nil {
		return p
	}
	if rem := number(w.get("remaining_fraction", "remainingFraction")); rem != nil && *rem >= 0 && *rem <= 1 {
		return ptr(1 - *rem)
	}
	if remPct := percentFraction(w.get("percent_remaining", "remaining_percent", "remainingPercent")); remPct != nil && *remPct <= 1 {
		return ptr(1 - *remPct)
	}
	used := number(w.get("used", "consumed", "acu_used", "usage"))
	limit := number(w.get("limit", "entitlement", "quota", "acu_limit", "max"))
	if used != nil && limit != nil && *limit > 0 && *used >= 0 {
		r := *used / *limit
		if !math.IsNaN(r) && !math.IsInf(r, 0) {
			return ptr(r)
		}
	}
	rem := number(w.get("remaining"))
	if rem != nil && limit != nil && *limit > 0 && *rem >= 0 {
		usedVal := *limit - *rem
		if usedVal < 0 {
			usedVal = 0
		}
		r := usedVal / *limit
		if !math.IsNaN(r) && !math.IsInf(r, 0) {
			return ptr(r)
		}
	}
	return nil
}

func creditsFromObject(c object) *domain.QuotaCredits {
	if c == nil {
		return nil
	}
	q := domain.QuotaCredits{
		HasCredits: boolean(c.get("has_credits", "hasCredits")),
		Unlimited:  boolean(c.get("unlimited")),
		Balance:    number(c.get("balance", "available_balance", "availableBalance", "remaining_credits")),
	}
	if q.HasCredits == nil && q.Unlimited == nil && q.Balance == nil {
		return nil
	}
	return &q
}

func parseGenericWindow(w object, defaultID, defaultTitle string, now time.Time) MeterWindow {
	id := firstNonEmpty(w.str("id", "name", "window", "key"), defaultID)
	title := firstNonEmpty(w.str("title", "label", "description", "name"), defaultTitle, id)
	mw := MeterWindow{
		QuotaWindow: domain.QuotaWindow{
			ID:              id,
			Title:           title,
			DurationSeconds: durationSeconds(w.get("duration_seconds", "durationSeconds", "window_seconds", "windowSeconds", "limit_window_seconds")),
			UsedFraction:    usedFractionFromObject(w),
			ResetAt:         resetTime(w.get("reset_at", "resetAt", "resets_at", "resetsAt", "reset_time", "resetTime", "cycle_end", "cycleEnd", "window_end", "windowEnd"), w.get("reset_after_seconds", "resetAfterSeconds"), now),
			Allowed:         boolean(w.get("allowed")),
			LimitReached:    boolean(w.get("limit_reached", "limitReached")),
		},
		WindowStart: timestamp(w.get("window_start", "windowStart", "started_at", "startedAt", "cycle_start", "cycleStart", "billing_period_start", "billingPeriodStart")),
	}
	attachPace(&mw, now)
	return mw
}

func parseMetricsArray(rawMetrics raw) []domain.QuotaMetric {
	items := array(rawMetrics)
	if len(items) == 0 {
		return nil
	}
	out := make([]domain.QuotaMetric, 0, len(items))
	for i, item := range items {
		m := obj(item)
		if m == nil {
			continue
		}
		id := firstNonEmpty(m.str("id", "key"), "metric-"+strconv.Itoa(i+1))
		out = append(out, domain.QuotaMetric{
			ID:       id,
			Label:    firstNonEmpty(m.str("label", "name"), id),
			Unit:     m.str("unit"),
			Format:   m.str("format"),
			Currency: m.str("currency"),
			Value:    number(m.get("value", "val")),
		})
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func slug(s string) string {
	parts := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	return strings.Join(parts, "-")
}
