package adapter_cpa

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/ports"
)

type fakeCPADriver struct {
	name      string
	ready     bool
	models    []string
	calls     atomic.Int32
	executeFn func(ctx context.Context, req ports.GatewayExecuteRequest, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (ports.GatewayExecuteResponse, error)
}

func (f *fakeCPADriver) Name() string                               { return f.name }
func (f *fakeCPADriver) Ready() bool                                { return f.ready }
func (f *fakeCPADriver) Models(context.Context) ([]string, error)   { return f.models, nil }
func (f *fakeCPADriver) ReloadCredentials(context.Context) error    { return nil }
func (f *fakeCPADriver) Close() error                               { f.ready = false; return nil }
func (f *fakeCPADriver) Execute(ctx context.Context, req ports.GatewayExecuteRequest, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (ports.GatewayExecuteResponse, error) {
	f.calls.Add(1)
	if barrier != nil && barrier.Published() {
		return ports.GatewayExecuteResponse{}, ports.ErrReplayAfterPublish
	}
	attemptNo := 1
	if budget != nil {
		var ok bool
		attemptNo, ok = budget.TryAcquireAttempt()
		if !ok {
			if barrier != nil && barrier.Published() {
				return ports.GatewayExecuteResponse{}, ports.ErrReplayAfterPublish
			}
			return ports.GatewayExecuteResponse{}, ports.ErrRetryBudgetExhausted
		}
	}
	resp, err := f.executeFn(ctx, req, budget, barrier)
	resp.AttemptNo = attemptNo
	return resp, err
}

func TestAdapterEnforcesSingleRetryBudgetCapAndZeroReplayAfterPublish(t *testing.T) {
	drv := &fakeCPADriver{
		name:  "fake-cpa",
		ready: true,
		executeFn: func(ctx context.Context, req ports.GatewayExecuteRequest, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (ports.GatewayExecuteResponse, error) {
			return ports.GatewayExecuteResponse{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader(`{"error":"retryable"}`)),
			}, nil
		},
	}

	adapter := New(drv, Options{})
	budget := ports.NewRetryBudget(4)
	barrier := ports.NewPublishBarrier(budget)

	resp, err := adapter.Execute(context.Background(), ports.GatewayExecuteRequest{
		RequestID: "r-cap",
		Protocol:  ports.ProtocolOpenAIChat,
		Method:    http.MethodPost,
		Path:      "/v1/chat/completions",
		Model:     "gpt-4o",
		Body:      strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`),
	}, budget, barrier)
	if err != nil {
		t.Fatalf("unexpected error on final 503 response: %v", err)
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	if drv.calls.Load() != 4 {
		t.Fatalf("driver calls = %d, want 4", drv.calls.Load())
	}
	if budget.UsedAttempts() != 4 || budget.Remaining() != 0 {
		t.Fatalf("budget used=%d remaining=%d, want 4/0", budget.UsedAttempts(), budget.Remaining())
	}

	// Post-publish execution MUST fail immediately with 0 driver calls.
	budget2 := ports.NewRetryBudget(4)
	barrier2 := ports.NewPublishBarrier(budget2)
	barrier2.MarkPublished()
	callsBefore := drv.calls.Load()
	_, err = adapter.Execute(context.Background(), ports.GatewayExecuteRequest{
		Protocol: ports.ProtocolOpenAIChat,
		Model:    "gpt-4o",
		Body:     strings.NewReader(`{}`),
	}, budget2, barrier2)
	if !errors.Is(err, ports.ErrReplayAfterPublish) {
		t.Fatalf("expected ErrReplayAfterPublish, got %v", err)
	}
	if drv.calls.Load() != callsBefore {
		t.Fatalf("driver was invoked after PublishBarrier was tripped")
	}
}

func TestAdapterHeterogeneous422NeverCallsDriverAndCleanTranslatesBothWays(t *testing.T) {
	drv := &fakeCPADriver{
		name:  "fake-cpa",
		ready: true,
		executeFn: func(ctx context.Context, req ports.GatewayExecuteRequest, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (ports.GatewayExecuteResponse, error) {
			if req.Protocol != ports.ProtocolAnthropic {
				t.Errorf("expected translated Anthropic protocol, got %s", req.Protocol)
			}
			return ports.GatewayExecuteResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"id":"msg_99",
					"type":"message",
					"role":"assistant",
					"model":"claude-sonnet-4-6",
					"content":[{"type":"text","text":"translated ok"}],
					"stop_reason":"end_turn",
					"usage":{"input_tokens":7,"output_tokens":3}
				}`)),
			}, nil
		},
	}

	adapter := New(drv, Options{
		TargetProtocol: func(model string) ports.WireProtocol { return ports.ProtocolAnthropic },
		ModelAlias:     func(model string) string { return "claude-sonnet-4-6" },
	})

	// 1. LockedContinuation -> 422 ErrUnsupportedConversion with 0 driver calls & 0 budget used.
	budget := ports.NewRetryBudget(4)
	barrier := ports.NewPublishBarrier(budget)
	_, err := adapter.Execute(context.Background(), ports.GatewayExecuteRequest{
		Protocol:     ports.ProtocolOpenAIChat,
		Model:        "gpt-4o",
		Continuation: ports.LockedContinuation,
		Body:         strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`),
	}, budget, barrier)
	if !errors.Is(err, ports.ErrUnsupportedConversion) {
		t.Fatalf("expected ErrUnsupportedConversion, got %v", err)
	}
	if drv.calls.Load() != 0 || budget.UsedAttempts() != 0 {
		t.Fatalf("driver calls=%d budget used=%d, want 0/0", drv.calls.Load(), budget.UsedAttempts())
	}

	// 2. Clean boundary OpenAI Chat -> Anthropic -> OpenAI Chat response
	resp, err := adapter.Execute(context.Background(), ports.GatewayExecuteRequest{
		Protocol:     ports.ProtocolOpenAIChat,
		Model:        "gpt-4o",
		Continuation: ports.CleanTurnBoundary,
		Body:         strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}`),
	}, budget, barrier)
	if err != nil {
		t.Fatalf("clean heterogeneous Execute failed: %v", err)
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read translated response failed: %v", err)
	}
	var decoded struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(bodyBytes, &decoded); err != nil {
		t.Fatalf("unmarshal OpenAI Chat response: %v (raw=%s)", err, string(bodyBytes))
	}
	if len(decoded.Choices) != 1 || decoded.Choices[0].Message.Content != "translated ok" {
		t.Fatalf("unexpected translated response: %s", string(bodyBytes))
	}
}
