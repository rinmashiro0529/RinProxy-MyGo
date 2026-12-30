package cpasdk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/ports"
)

func TestDriverLocksZeroInnerRetryConfig(t *testing.T) {
	drv, err := NewDriver(RuntimeConfig{
		UpstreamBaseURL:  "http://127.0.0.1:9999",
		RequestRetry:     7,
		MaxRetryInterval: 45,
	})
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}
	rr, mri := drv.EffectiveRetryPolicy()
	if rr != 0 || mri != 0 {
		t.Fatalf("inner retry policy not hard-locked to (0, 0): got (%d, %d)", rr, mri)
	}
	if !drv.Ready() {
		t.Fatalf("expected driver Ready() == true")
	}
}

func TestBudgetGuardRoundTripperEnforcesMaxAttemptsAndPublishBarrier(t *testing.T) {
	var upstreamHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if hit <= 4 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":"upstream_503"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	var wrapperCalls atomic.Int32
	drv, err := NewDriver(RuntimeConfig{
		Name:            "cpa-test",
		UpstreamBaseURL: srv.URL,
		Models:          []string{"gpt-4o", "claude-sonnet-4-6"},
		HTTPClient:      srv.Client(),
		ExecutorWrapper: func(next OutboundExecutor) OutboundExecutor {
			return OutboundExecutorFunc(func(req *http.Request) (*http.Response, error) {
				wrapperCalls.Add(1)
				return next.Do(req)
			})
		},
	})
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}
	defer drv.Close()

	budget := ports.NewRetryBudget(4)
	barrier := ports.NewPublishBarrier(budget)

	for i := 1; i <= 4; i++ {
		resp, err := drv.Execute(context.Background(), ports.GatewayExecuteRequest{
			RequestID: "req-1",
			Protocol:  ports.ProtocolOpenAIChat,
			Method:    http.MethodPost,
			Path:      "/v1/chat/completions",
			Model:     "gpt-4o",
			Body:      strings.NewReader(`{"model":"gpt-4o"}`),
		}, budget, barrier)
		if err != nil {
			t.Fatalf("attempt %d unexpected error: %v", i, err)
		}
		_ = resp.Body.Close()
		if resp.AttemptNo != i {
			t.Fatalf("attempt %d reported AttemptNo=%d", i, resp.AttemptNo)
		}
	}

	if upstreamHits.Load() != 4 {
		t.Fatalf("upstreamHits=%d, want 4", upstreamHits.Load())
	}
	if budget.Remaining() != 0 {
		t.Fatalf("budget.Remaining()=%d, want 0", budget.Remaining())
	}

	// 5th attempt MUST be rejected without issuing any network call.
	_, err = drv.Execute(context.Background(), ports.GatewayExecuteRequest{
		RequestID: "req-1",
		Protocol:  ports.ProtocolOpenAIChat,
		Method:    http.MethodPost,
		Path:      "/v1/chat/completions",
		Model:     "gpt-4o",
		Body:      strings.NewReader(`{"model":"gpt-4o"}`),
	}, budget, barrier)
	if !errors.Is(err, ports.ErrRetryBudgetExhausted) {
		t.Fatalf("5th attempt error = %v, want ErrRetryBudgetExhausted", err)
	}
	if upstreamHits.Load() != 4 {
		t.Fatalf("upstreamHits after exhaustion = %d, want 4", upstreamHits.Load())
	}
	if wrapperCalls.Load() != 4 {
		t.Fatalf("wrapperCalls = %d, want 4", wrapperCalls.Load())
	}

	// Direct RoundTrip check: once PublishBarrier is marked published, even a fresh
	// context with remaining budget MUST reject with ErrReplayAfterPublish and 0 hits.
	budget2 := ports.NewRetryBudget(4)
	barrier2 := ports.NewPublishBarrier(budget2)
	barrier2.MarkPublished()

	ctx2, _ := AttachBudgetGuard(context.Background(), budget2, barrier2)
	decorated := DecorateClient(ctx2, srv.Client())
	req2, err := http.NewRequestWithContext(ctx2, http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("NewRequestWithContext failed: %v", err)
	}
	_, err = decorated.Do(req2)
	if !errors.Is(err, ports.ErrReplayAfterPublish) {
		t.Fatalf("post-publish RoundTrip error = %v, want ErrReplayAfterPublish", err)
	}
	if upstreamHits.Load() != 4 {
		t.Fatalf("upstreamHits after post-publish block = %d, want 4", upstreamHits.Load())
	}
}

func TestDriverReadinessReloadAndClose(t *testing.T) {
	drv, err := NewDriver(RuntimeConfig{})
	if err != nil {
		t.Fatalf("NewDriver empty failed: %v", err)
	}
	if drv.Ready() {
		t.Fatalf("driver without upstream/credentials must not report Ready")
	}
	if _, err := drv.Execute(context.Background(), ports.GatewayExecuteRequest{}, nil, nil); !errors.Is(err, ports.ErrDriverNotReady) {
		t.Fatalf("expected ErrDriverNotReady, got %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	drv2, err := NewDriver(RuntimeConfig{
		HTTPClient: srv.Client(),
		CredentialLoader: func(ctx context.Context) ([]CredentialRecord, error) {
			return []CredentialRecord{{
				ID:        "acc-1",
				Provider:  "openai",
				AccountID: "acct_1",
				BaseURL:   srv.URL,
				APIKey:    "sk-secret-unit-test",
				Models:    []string{"gpt-4o", "gpt-5"},
			}}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}
	if drv2.Ready() {
		t.Fatalf("expected Ready() == false before ReloadCredentials")
	}
	if err := drv2.ReloadCredentials(context.Background()); err != nil {
		t.Fatalf("ReloadCredentials failed: %v", err)
	}
	if !drv2.Ready() {
		t.Fatalf("expected Ready() == true after ReloadCredentials")
	}
	models, err := drv2.Models(context.Background())
	if err != nil || len(models) != 2 {
		t.Fatalf("Models() = (%v, %v), want 2 models", models, err)
	}
	if err := drv2.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if drv2.Ready() {
		t.Fatalf("expected Ready() == false after Close")
	}
}
