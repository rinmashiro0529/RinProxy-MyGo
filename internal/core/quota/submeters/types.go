// Package submeters implements direct official quota query and response parsing
// adapters for the 10 supported subscription ecosystems, including burn-rate
// PaceDeltaFraction computation with strict nullability guarantees.
package submeters

import (
	"context"
	"math"
	"net/http"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
)

// ProviderID identifies one of the 10 supported subscription quota meter ecosystems.
type ProviderID string

const (
	ProviderCodex       ProviderID = "codex"
	ProviderClaude      ProviderID = "claude"
	ProviderGemini      ProviderID = "gemini"
	ProviderGrok        ProviderID = "grok"
	ProviderKimi        ProviderID = "kimi"
	ProviderDevin       ProviderID = "devin"
	ProviderCopilot     ProviderID = "copilot"
	ProviderMeta        ProviderID = "meta"
	ProviderOpenCodeGo  ProviderID = "opencode-go"
	ProviderCommandCode ProviderID = "commandcode"
)

// HTTPDoer abstracts outbound HTTP requests so direct quota meters execute
// deterministically offline against injected transports or httptest servers.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// MeterWindow extends domain.QuotaWindow with optional WindowStart and
// PaceDeltaFraction burn-rate telemetry. Unknown fields strictly remain nil.
type MeterWindow struct {
	domain.QuotaWindow
	WindowStart       *time.Time `json:"window_start,omitempty"`
	PaceDeltaFraction *float64   `json:"pace_delta_fraction,omitempty"`
}

// MeterSnapshot holds the parsed official quota state for a subscription provider.
type MeterSnapshot struct {
	Provider   ProviderID           `json:"provider"`
	Plan       string               `json:"plan,omitempty"`
	ObservedAt *time.Time           `json:"observed_at,omitempty"`
	FetchedAt  *time.Time           `json:"fetched_at,omitempty"`
	Windows    []MeterWindow        `json:"windows,omitempty"`
	Metrics    []domain.QuotaMetric `json:"metrics,omitempty"`
	Credits    *domain.QuotaCredits `json:"credits,omitempty"`
}

// ToDomainSnapshot projects a MeterSnapshot into a domain.QuotaSnapshot while
// preserving strict nullability of all pointer fields.
func (s *MeterSnapshot) ToDomainSnapshot() *domain.QuotaSnapshot {
	if s == nil {
		return nil
	}
	out := &domain.QuotaSnapshot{
		Source: domain.Live,
		Plan:   s.Plan,
	}
	if s.ObservedAt != nil {
		t := *s.ObservedAt
		out.ObservedAt = &t
	}
	if s.FetchedAt != nil {
		t := *s.FetchedAt
		out.FetchedAt = &t
	}
	if len(s.Windows) > 0 {
		out.Windows = make([]domain.QuotaWindow, len(s.Windows))
		for i, w := range s.Windows {
			out.Windows[i] = cloneDomainWindow(w.QuotaWindow)
		}
	}
	if len(s.Metrics) > 0 {
		out.Metrics = make([]domain.QuotaMetric, len(s.Metrics))
		for i, m := range s.Metrics {
			if m.Value != nil {
				v := *m.Value
				m.Value = &v
			}
			out.Metrics[i] = m
		}
	}
	if s.Credits != nil {
		c := domain.QuotaCredits{}
		if s.Credits.HasCredits != nil {
			v := *s.Credits.HasCredits
			c.HasCredits = &v
		}
		if s.Credits.Unlimited != nil {
			v := *s.Credits.Unlimited
			c.Unlimited = &v
		}
		if s.Credits.Balance != nil {
			v := *s.Credits.Balance
			c.Balance = &v
		}
		out.Credits = &c
	}
	return out
}

func cloneDomainWindow(w domain.QuotaWindow) domain.QuotaWindow {
	if w.DurationSeconds != nil {
		v := *w.DurationSeconds
		w.DurationSeconds = &v
	}
	if w.UsedFraction != nil {
		v := *w.UsedFraction
		w.UsedFraction = &v
	}
	if w.ResetAt != nil {
		v := *w.ResetAt
		w.ResetAt = &v
	}
	if w.Allowed != nil {
		v := *w.Allowed
		w.Allowed = &v
	}
	if w.LimitReached != nil {
		v := *w.LimitReached
		w.LimitReached = &v
	}
	return w
}

// ComputePaceDeltaFraction computes burn-rate delta relative to linear window
// schedule:
//
//	elapsedFraction = clamp((now - windowStart) / (windowReset - windowStart), 0, 1)
//	paceDelta       = usedFraction - elapsedFraction
//
// Positive values indicate burning faster than a linear pace; negative values
// indicate burning slower than pace.
//
// Strict Nullability Redline: returns nil whenever now, windowStart, or
// windowReset is zero, !windowReset.After(windowStart), or usedFraction is
// negative, NaN, or infinite. Never fabricates 0 or synthetic timestamps.
func ComputePaceDeltaFraction(now, windowStart, windowReset time.Time, usedFraction float64) *float64 {
	if now.IsZero() || windowStart.IsZero() || windowReset.IsZero() {
		return nil
	}
	if !windowReset.After(windowStart) {
		return nil
	}
	if math.IsNaN(usedFraction) || math.IsInf(usedFraction, 0) || usedFraction < 0 {
		return nil
	}

	total := windowReset.Sub(windowStart)
	if total <= 0 {
		return nil
	}
	elapsed := now.Sub(windowStart)
	elapsedFraction := float64(elapsed) / float64(total)
	if elapsedFraction < 0 {
		elapsedFraction = 0
	} else if elapsedFraction > 1 {
		elapsedFraction = 1
	}

	delta := usedFraction - elapsedFraction
	if math.IsNaN(delta) || math.IsInf(delta, 0) {
		return nil
	}
	return &delta
}

// ProviderDescriptor describes the official HTTP endpoint for a direct meter.
type ProviderDescriptor struct {
	Provider       ProviderID
	DisplayName    string
	DefaultBaseURL string
	EndpointPath   string
	Method         string
}

// FetchRequest configures a direct official quota query for a single provider.
type FetchRequest struct {
	Provider     ProviderID
	AccessToken  string
	AccountID    string
	BaseURL      string
	ExtraHeaders map[string]string
}

// ClientConfig configures a direct quota meter Client.
type ClientConfig struct {
	HTTP     HTTPDoer
	Clock    ports.Clock
	BaseURLs map[ProviderID]string
}

// Client executes direct official quota queries across all 10 subscription providers.
type Client struct {
	http     HTTPDoer
	clock    ports.Clock
	baseURLs map[ProviderID]string
}

// NewClient creates a direct quota meter Client with injectable HTTPDoer, Clock,
// and per-provider base URL overrides.
func NewClient(cfg ClientConfig) *Client {
	clock := cfg.Clock
	if clock == nil {
		clock = ports.SystemClock{}
	}
	urls := make(map[ProviderID]string, len(cfg.BaseURLs))
	for k, v := range cfg.BaseURLs {
		if norm, ok := NormalizeProviderID(string(k)); ok && strings.TrimSpace(v) != "" {
			urls[norm] = strings.TrimRight(strings.TrimSpace(v), "/")
		}
	}
	return &Client{
		http:     cfg.HTTP,
		clock:    clock,
		baseURLs: urls,
	}
}

// Fetch executes a direct official quota query for req.Provider and returns a
// parsed MeterSnapshot with PaceDeltaFraction populated where window bounds exist.
func (c *Client) Fetch(ctx context.Context, req FetchRequest) (*MeterSnapshot, error) {
	if c == nil || c.http == nil {
		return nil, &domain.CPAError{Kind: domain.Network, Layer: domain.Local}
	}
	if err := ctx.Err(); err != nil {
		return nil, &domain.CPAError{Kind: domain.Cancelled, Layer: domain.Local}
	}
	prov, ok := NormalizeProviderID(string(req.Provider))
	if !ok {
		return nil, &domain.CPAError{Kind: domain.UnsupportedProvider, Layer: domain.Local}
	}
	token := strings.TrimSpace(req.AccessToken)
	if token == "" {
		return nil, &domain.CPAError{Kind: domain.InvalidCredential, Layer: domain.Local}
	}

	adapter, ok := providerAdapters[prov]
	if !ok {
		return nil, &domain.CPAError{Kind: domain.UnsupportedProvider, Layer: domain.Local}
	}

	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if baseURL == "" {
		baseURL = c.baseURLs[prov]
	}
	if baseURL == "" {
		baseURL = adapter.descriptor.DefaultBaseURL
	}

	httpReq, err := adapter.buildRequest(ctx, baseURL, token, req)
	if err != nil {
		return nil, err
	}
	for k, v := range req.ExtraHeaders {
		if strings.TrimSpace(k) != "" {
			httpReq.Header.Set(k, v)
		}
	}

	now := c.clock.NowUTC()
	body, err := doMeterRequest(c.http, httpReq, now)
	if err != nil {
		return nil, err
	}
	return adapter.parse(body, now)
}
