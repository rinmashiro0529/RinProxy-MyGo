package submeters

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
)

type fixedClock struct {
	now time.Time
}

func (c fixedClock) NowUTC() time.Time { return c.now.UTC() }
func (c fixedClock) NewTimer(d time.Duration) ports.Timer {
	return ports.SystemClock{}.NewTimer(d)
}

func almostEqual(a, b, eps float64) bool {
	return math.Abs(a-b) <= eps
}

func TestAllTenProvidersRegistered(t *testing.T) {
	want := []ProviderID{
		ProviderCodex,
		ProviderClaude,
		ProviderGemini,
		ProviderGrok,
		ProviderKimi,
		ProviderDevin,
		ProviderCopilot,
		ProviderMeta,
		ProviderOpenCodeGo,
		ProviderCommandCode,
	}
	if got := AllProviders(); !reflect.DeepEqual(got, want) {
		t.Fatalf("AllProviders() = %v, want %v", got, want)
	}
	for _, id := range want {
		desc, ok := Descriptor(id)
		if !ok {
			t.Fatalf("Descriptor(%q) not found", id)
		}
		if desc.DefaultBaseURL == "" || desc.EndpointPath == "" || desc.Method == "" {
			t.Fatalf("incomplete descriptor for %q: %+v", id, desc)
		}
	}
}

func TestComputePaceDeltaFractionMathAndStrictNullability(t *testing.T) {
	start := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	reset := time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC) // 4h window

	validCases := []struct {
		name string
		now  time.Time
		used float64
		want float64
	}{
		{
			name: "on linear pace",
			now:  start.Add(2 * time.Hour), // elapsed = 0.50
			used: 0.50,
			want: 0.0,
		},
		{
			name: "burning faster than schedule",
			now:  start.Add(1 * time.Hour), // elapsed = 0.25
			used: 0.75,
			want: 0.50,
		},
		{
			name: "burning slower than schedule",
			now:  start.Add(3 * time.Hour), // elapsed = 0.75
			used: 0.20,
			want: -0.55,
		},
		{
			name: "now before windowStart clamps elapsed to 0",
			now:  start.Add(-30 * time.Minute),
			used: 0.15,
			want: 0.15,
		},
		{
			name: "now after windowReset clamps elapsed to 1",
			now:  reset.Add(30 * time.Minute),
			used: 0.80,
			want: -0.20,
		},
		{
			name: "overage usage above 1.0",
			now:  start.Add(2 * time.Hour), // elapsed = 0.50
			used: 1.25,
			want: 0.75,
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputePaceDeltaFraction(tc.now, start, reset, tc.used)
			if got == nil {
				t.Fatalf("ComputePaceDeltaFraction returned nil, want %v", tc.want)
			}
			if !almostEqual(*got, tc.want, 1e-9) {
				t.Fatalf("got %v, want %v", *got, tc.want)
			}
		})
	}

	nilCases := []struct {
		name        string
		now         time.Time
		windowStart time.Time
		windowReset time.Time
		used        float64
	}{
		{name: "zero now", now: time.Time{}, windowStart: start, windowReset: reset, used: 0.5},
		{name: "zero windowStart", now: start.Add(time.Hour), windowStart: time.Time{}, windowReset: reset, used: 0.5},
		{name: "zero windowReset", now: start.Add(time.Hour), windowStart: start, windowReset: time.Time{}, used: 0.5},
		{name: "reset equals start", now: start, windowStart: start, windowReset: start, used: 0.5},
		{name: "reset before start", now: start, windowStart: reset, windowReset: start, used: 0.5},
		{name: "negative usedFraction", now: start.Add(time.Hour), windowStart: start, windowReset: reset, used: -0.01},
		{name: "NaN usedFraction", now: start.Add(time.Hour), windowStart: start, windowReset: reset, used: math.NaN()},
		{name: "+Inf usedFraction", now: start.Add(time.Hour), windowStart: start, windowReset: reset, used: math.Inf(1)},
		{name: "-Inf usedFraction", now: start.Add(time.Hour), windowStart: start, windowReset: reset, used: math.Inf(-1)},
	}

	for _, tc := range nilCases {
		t.Run("nil_"+tc.name, func(t *testing.T) {
			got := ComputePaceDeltaFraction(tc.now, tc.windowStart, tc.windowReset, tc.used)
			if got != nil {
				t.Fatalf("expected nil for %s, got %v", tc.name, *got)
			}
		})
	}
}

func TestAllTenProvidersDirectFetchAndPaceDelta(t *testing.T) {
	// Window: 2026-12-29T10:00:00Z -> 2026-12-29T14:00:00Z (4h = 14400s).
	// Fixed now: 2026-12-29T11:00:00Z -> elapsedFraction = 0.25.
	windowStart := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	windowReset := time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC)

	// Claude five_hour window: resets at 14:00Z -> start is 09:00Z, now 11:00Z -> elapsed = 2/5 = 0.40.
	// With utilization = 70% (0.70), paceDelta = 0.70 - 0.40 = +0.30.
	cases := []struct {
		provider      ProviderID
		accountID     string
		wantMethod    string
		wantPath      string
		wantHeaderKey string
		wantHeaderVal string
		payload       string
		wantPlan      string
		wantWindowID  string
		wantStart     time.Time
		wantUsed      float64
		wantPaceDelta float64
	}{
		{
			provider:      ProviderCodex,
			accountID:     "acct-codex-1",
			wantMethod:    http.MethodGet,
			wantPath:      "/backend-api/wham/usage",
			wantHeaderKey: "Chatgpt-Account-Id",
			wantHeaderVal: "acct-codex-1",
			payload: `{
				"plan_type": "pro",
				"credits": {"has_credits": true, "unlimited": false, "balance": 25.5},
				"rate_limit": {
					"allowed": true,
					"limit_reached": false,
					"primary_window": {
						"used_percent": 65,
						"limit_window_seconds": 14400,
						"reset_at": "2026-12-29T14:00:00Z"
					}
				}
			}`,
			wantPlan:      "pro",
			wantWindowID:  "primary",
			wantStart:     windowStart,
			wantUsed:      0.65,
			wantPaceDelta: 0.40, // 0.65 - 0.25
		},
		{
			provider:      ProviderClaude,
			wantMethod:    http.MethodGet,
			wantPath:      "/api/oauth/usage",
			wantHeaderKey: "anthropic-beta",
			wantHeaderVal: "oauth-2025-04-20",
			payload: `{
				"plan": "max",
				"five_hour": {
					"utilization": 70,
					"resets_at": "2026-12-29T14:00:00Z"
				}
			}`,
			wantPlan:      "max",
			wantWindowID:  "five-hour",
			wantStart:     windowReset.Add(-5 * time.Hour),
			wantUsed:      0.70,
			wantPaceDelta: 0.30, // 0.70 - 2/5
		},
		{
			provider:   ProviderGemini,
			accountID:  "proj-gemini-1",
			wantMethod: http.MethodPost,
			wantPath:   "/v1internal:retrieveUserQuota",
			payload: `{
				"tierName": "standard",
				"buckets": [{
					"modelId": "gemini-2.5-pro",
					"remainingFraction": 0.40,
					"windowStart": "2026-12-29T10:00:00Z",
					"resetTime": "2026-12-29T14:00:00Z"
				}]
			}`,
			wantPlan:      "standard",
			wantWindowID:  "gemini-2-5-pro",
			wantStart:     windowStart,
			wantUsed:      0.60,
			wantPaceDelta: 0.35, // 0.60 - 0.25
		},
		{
			provider:   ProviderGrok,
			wantMethod: http.MethodGet,
			wantPath:   "/v1/billing",
			payload: `{
				"plan": "supergrok",
				"config": {
					"monthlyLimit": 2000,
					"used": 1000,
					"onDemandCap": 500,
					"billingPeriodStart": "2026-12-29T10:00:00Z",
					"billingPeriodEnd": "2026-12-29T14:00:00Z"
				}
			}`,
			wantPlan:      "supergrok",
			wantWindowID:  "monthly",
			wantStart:     windowStart,
			wantUsed:      0.50,
			wantPaceDelta: 0.25, // 0.50 - 0.25
		},
		{
			provider:   ProviderKimi,
			wantMethod: http.MethodGet,
			wantPath:   "/v1/users/me/quota",
			payload: `{
				"membership": "kimi-pro",
				"available_balance": 120.0,
				"currency": "CNY",
				"limits": [{
					"id": "rolling",
					"used": 30,
					"limit": 100,
					"window_start": "2026-12-29T10:00:00Z",
					"reset_at": "2026-12-29T14:00:00Z"
				}]
			}`,
			wantPlan:      "kimi-pro",
			wantWindowID:  "rolling",
			wantStart:     windowStart,
			wantUsed:      0.30,
			wantPaceDelta: 0.05, // 0.30 - 0.25
		},
		{
			provider:   ProviderDevin,
			wantMethod: http.MethodGet,
			wantPath:   "/v1/usage/quota",
			payload: `{
				"plan": "team",
				"acu_used": 20,
				"acu_limit": 100,
				"cycle_start": "2026-12-29T10:00:00Z",
				"cycle_end": "2026-12-29T14:00:00Z"
			}`,
			wantPlan:      "team",
			wantWindowID:  "acu",
			wantStart:     windowStart,
			wantUsed:      0.20,
			wantPaceDelta: -0.05, // 0.20 - 0.25
		},
		{
			provider:      ProviderCopilot,
			wantMethod:    http.MethodGet,
			wantPath:      "/copilot_internal/user",
			wantHeaderKey: "Accept",
			wantHeaderVal: "application/vnd.github+json",
			payload: `{
				"copilot_plan": "individual_pro",
				"quota_start_date_utc": "2026-12-29T10:00:00Z",
				"quota_reset_date_utc": "2026-12-29T14:00:00Z",
				"quota_snapshots": {
					"premium_interactions": {
						"entitlement": 300,
						"remaining": 150,
						"percent_remaining": 50,
						"unlimited": false,
						"overage_permitted": true
					}
				}
			}`,
			wantPlan:      "individual_pro",
			wantWindowID:  "premium-interactions",
			wantStart:     windowStart,
			wantUsed:      0.50,
			wantPaceDelta: 0.25, // 0.50 - 0.25
		},
		{
			provider:   ProviderMeta,
			wantMethod: http.MethodGet,
			wantPath:   "/v1/quota",
			payload: `{
				"plan": "llama-plus",
				"windows": [{
					"id": "daily",
					"used_percent": 15,
					"window_start": "2026-12-29T10:00:00Z",
					"reset_at": "2026-12-29T14:00:00Z"
				}]
			}`,
			wantPlan:      "llama-plus",
			wantWindowID:  "daily",
			wantStart:     windowStart,
			wantUsed:      0.15,
			wantPaceDelta: -0.10, // 0.15 - 0.25
		},
		{
			provider:   ProviderOpenCodeGo,
			wantMethod: http.MethodGet,
			wantPath:   "/v1/subscription/quota",
			payload: `{
				"plan": "go-pro",
				"windows": [{
					"id": "session",
					"used_fraction": 0.80,
					"duration_seconds": 14400,
					"reset_at": "2026-12-29T14:00:00Z"
				}]
			}`,
			wantPlan:      "go-pro",
			wantWindowID:  "session",
			wantStart:     windowStart,
			wantUsed:      0.80,
			wantPaceDelta: 0.55, // 0.80 - 0.25
		},
		{
			provider:   ProviderCommandCode,
			wantMethod: http.MethodGet,
			wantPath:   "/v1/quota",
			payload: `{
				"tier": "pro-seat",
				"usage": {
					"used": 90,
					"limit": 100,
					"window_start": "2026-12-29T10:00:00Z",
					"reset_at": "2026-12-29T14:00:00Z"
				}
			}`,
			wantPlan:      "pro-seat",
			wantWindowID:  "usage",
			wantStart:     windowStart,
			wantUsed:      0.90,
			wantPaceDelta: 0.65, // 0.90 - 0.25
		},
	}

	for _, tc := range cases {
		t.Run(string(tc.provider), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.wantMethod {
					t.Errorf("method = %s, want %s", r.Method, tc.wantMethod)
				}
				if r.URL.Path != tc.wantPath {
					t.Errorf("path = %s, want %s", r.URL.Path, tc.wantPath)
				}
				if r.Header.Get("Authorization") != "Bearer test-token-"+string(tc.provider) {
					t.Errorf("unexpected Authorization header: %q", r.Header.Get("Authorization"))
				}
				if tc.wantHeaderKey != "" && r.Header.Get(tc.wantHeaderKey) != tc.wantHeaderVal {
					t.Errorf("header %s = %q, want %q", tc.wantHeaderKey, r.Header.Get(tc.wantHeaderKey), tc.wantHeaderVal)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.payload))
			}))
			defer srv.Close()

			client := NewClient(ClientConfig{
				HTTP:  srv.Client(),
				Clock: fixedClock{now: now},
				BaseURLs: map[ProviderID]string{
					tc.provider: srv.URL,
				},
			})

			snap, err := client.Fetch(context.Background(), FetchRequest{
				Provider:    tc.provider,
				AccessToken: "test-token-" + string(tc.provider),
				AccountID:   tc.accountID,
			})
			if err != nil {
				t.Fatalf("Fetch(%s) failed: %v", tc.provider, err)
			}
			if snap.Provider != tc.provider {
				t.Fatalf("Provider = %q, want %q", snap.Provider, tc.provider)
			}
			if snap.Plan != tc.wantPlan {
				t.Fatalf("Plan = %q, want %q", snap.Plan, tc.wantPlan)
			}
			if len(snap.Windows) == 0 {
				t.Fatalf("expected at least 1 parsed window")
			}
			w := snap.Windows[0]
			if w.ID != tc.wantWindowID {
				t.Fatalf("window ID = %q, want %q", w.ID, tc.wantWindowID)
			}
			if w.UsedFraction == nil || !almostEqual(*w.UsedFraction, tc.wantUsed, 1e-9) {
				t.Fatalf("UsedFraction = %v, want %v", w.UsedFraction, tc.wantUsed)
			}
			if w.WindowStart == nil || !w.WindowStart.Equal(tc.wantStart) {
				t.Fatalf("WindowStart = %v, want %v", w.WindowStart, tc.wantStart)
			}
			if w.ResetAt == nil || !w.ResetAt.Equal(windowReset) {
				t.Fatalf("ResetAt = %v, want %v", w.ResetAt, windowReset)
			}
			if w.PaceDeltaFraction == nil || !almostEqual(*w.PaceDeltaFraction, tc.wantPaceDelta, 1e-9) {
				t.Fatalf("PaceDeltaFraction = %v, want %v", w.PaceDeltaFraction, tc.wantPaceDelta)
			}

			domSnap := snap.ToDomainSnapshot()
			if domSnap == nil || domSnap.Source != domain.Live || len(domSnap.Windows) != len(snap.Windows) {
				t.Fatalf("ToDomainSnapshot() invalid: %+v", domSnap)
			}
		})
	}
}

// TestStrictNullabilityWhenResetWindowOmitted verifies across all 10 providers that
// omitting reset/window bounds keeps PaceDeltaFraction, ResetAt, and WindowStart strictly nil
// (never fabricating 0 or synthetic timestamps).
func TestStrictNullabilityWhenResetWindowOmitted(t *testing.T) {
	now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)

	cases := []struct {
		provider ProviderID
		payload  string
	}{
		{
			provider: ProviderCodex,
			payload:  `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":42}}}`,
		},
		{
			provider: ProviderClaude,
			payload:  `{"plan":"max","five_hour":{"utilization":42}}`,
		},
		{
			provider: ProviderGemini,
			payload:  `{"buckets":[{"modelId":"gemini-2.5-pro","remainingFraction":0.58}]}`,
		},
		{
			provider: ProviderGrok,
			payload:  `{"config":{"monthlyLimit":1000,"used":420}}`,
		},
		{
			provider: ProviderKimi,
			payload:  `{"limits":[{"id":"daily","used":42,"limit":100}]}`,
		},
		{
			provider: ProviderDevin,
			payload:  `{"acu_used":42,"acu_limit":100}`,
		},
		{
			provider: ProviderCopilot,
			payload:  `{"copilot_plan":"pro","quota_snapshots":{"premium_interactions":{"entitlement":100,"remaining":58}}}`,
		},
		{
			provider: ProviderMeta,
			payload:  `{"windows":[{"id":"daily","used_percent":42}]}`,
		},
		{
			provider: ProviderOpenCodeGo,
			payload:  `{"windows":[{"id":"session","used_fraction":0.42}]}`,
		},
		{
			provider: ProviderCommandCode,
			payload:  `{"usage":{"used":42,"limit":100}}`,
		},
	}

	for _, tc := range cases {
		t.Run(string(tc.provider), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.payload))
			}))
			defer srv.Close()

			client := NewClient(ClientConfig{
				HTTP:  srv.Client(),
				Clock: fixedClock{now: now},
			})
			snap, err := client.Fetch(context.Background(), FetchRequest{
				Provider:    tc.provider,
				AccessToken: "tok",
				BaseURL:     srv.URL,
			})
			if err != nil {
				t.Fatalf("Fetch(%s) failed: %v", tc.provider, err)
			}
			if len(snap.Windows) != 1 {
				t.Fatalf("Windows len = %d, want 1", len(snap.Windows))
			}
			w := snap.Windows[0]
			if w.UsedFraction == nil || !almostEqual(*w.UsedFraction, 0.42, 1e-9) {
				t.Fatalf("UsedFraction = %v, want 0.42", w.UsedFraction)
			}
			if w.ResetAt != nil {
				t.Fatalf("ResetAt = %v, want nil when omitted", w.ResetAt)
			}
			if w.WindowStart != nil {
				t.Fatalf("WindowStart = %v, want nil when omitted", w.WindowStart)
			}
			if w.PaceDeltaFraction != nil {
				t.Fatalf("PaceDeltaFraction = %v, want nil (never fabricate 0!)", *w.PaceDeltaFraction)
			}
		})
	}
}

func TestStrictNullabilityWhenOnlyResetPresentWithoutStartOrDuration(t *testing.T) {
	now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	snap, err := ParseCopilot([]byte(`{
		"copilot_plan": "pro",
		"quota_reset_date_utc": "2027-01-01T00:00:00Z",
		"quota_snapshots": {
			"premium_interactions": {
				"entitlement": 300,
				"remaining": 150
			}
		}
	}`), now)
	if err != nil {
		t.Fatalf("ParseCopilot failed: %v", err)
	}
	if len(snap.Windows) != 1 {
		t.Fatalf("Windows len = %d, want 1", len(snap.Windows))
	}
	w := snap.Windows[0]
	if w.ResetAt == nil {
		t.Fatalf("expected ResetAt to be parsed")
	}
	if w.WindowStart != nil {
		t.Fatalf("WindowStart = %v, want nil when start/duration unknown", w.WindowStart)
	}
	if w.PaceDeltaFraction != nil {
		t.Fatalf("PaceDeltaFraction = %v, want nil when windowStart is unknown", *w.PaceDeltaFraction)
	}
}

func TestMeterErrorMappingAndValidation(t *testing.T) {
	now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Test-Mode") {
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
		case "429":
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
		case "bad-json":
			_, _ = w.Write([]byte("{not-json"))
		case "empty-obj":
			_, _ = w.Write([]byte("{}"))
		case "too-large":
			_, _ = w.Write([]byte(strings.Repeat("a", maxMeterResponseBytes+16)))
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"windows": []any{}})
		}
	}))
	defer srv.Close()

	client := NewClient(ClientConfig{
		HTTP:  srv.Client(),
		Clock: fixedClock{now: now},
	})

	checkCPA := func(name string, req FetchRequest, wantKind domain.ErrorKind) *domain.CPAError {
		t.Helper()
		_, err := client.Fetch(context.Background(), req)
		var cpaErr *domain.CPAError
		if !errors.As(err, &cpaErr) {
			t.Fatalf("%s: expected *domain.CPAError, got %v", name, err)
		}
		if cpaErr.Kind != wantKind {
			t.Fatalf("%s: Kind = %q, want %q", name, cpaErr.Kind, wantKind)
		}
		return cpaErr
	}

	checkCPA("unsupported provider", FetchRequest{Provider: "unknown", AccessToken: "tok", BaseURL: srv.URL}, domain.UnsupportedProvider)
	checkCPA("empty token", FetchRequest{Provider: ProviderMeta, AccessToken: "  ", BaseURL: srv.URL}, domain.InvalidCredential)
	checkCPA("401", FetchRequest{Provider: ProviderMeta, AccessToken: "tok", BaseURL: srv.URL, ExtraHeaders: map[string]string{"X-Test-Mode": "401"}}, domain.UpstreamUnauthorized)

	rl := checkCPA("429", FetchRequest{Provider: ProviderMeta, AccessToken: "tok", BaseURL: srv.URL, ExtraHeaders: map[string]string{"X-Test-Mode": "429"}}, domain.RateLimited)
	if rl.RetryAt == nil || !rl.RetryAt.Equal(now.Add(45*time.Second)) {
		t.Fatalf("429 RetryAt = %v, want %v", rl.RetryAt, now.Add(45*time.Second))
	}

	checkCPA("bad-json", FetchRequest{Provider: ProviderMeta, AccessToken: "tok", BaseURL: srv.URL, ExtraHeaders: map[string]string{"X-Test-Mode": "bad-json"}}, domain.InvalidResponse)
	checkCPA("empty-obj", FetchRequest{Provider: ProviderMeta, AccessToken: "tok", BaseURL: srv.URL, ExtraHeaders: map[string]string{"X-Test-Mode": "empty-obj"}}, domain.InvalidResponse)
	checkCPA("too-large", FetchRequest{Provider: ProviderMeta, AccessToken: "tok", BaseURL: srv.URL, ExtraHeaders: map[string]string{"X-Test-Mode": "too-large"}}, domain.ResponseTooLarge)
}
