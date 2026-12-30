package cpasdk

import (
	"context"
	"net/http"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/ports"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/httptransport"
)

type executionGuardKey struct{}

type executionGuard struct {
	budget  *ports.RetryBudget
	barrier *ports.PublishBarrier
	tracker *AttemptTracker
}

// AttemptTracker records attempt numbers acquired by BudgetGuardRoundTripper
// during a single request context lifecycle.
type AttemptTracker struct {
	lastAttempt   atomic.Int32
	outboundCalls atomic.Int32
}

// LastAttempt returns the 1-based attempt number most recently acquired from
// ports.RetryBudget (0 if no attempt was acquired).
func (t *AttemptTracker) LastAttempt() int {
	if t == nil {
		return 0
	}
	return int(t.lastAttempt.Load())
}

// OutboundCalls returns how many real outbound HTTP RoundTrip calls were
// permitted to proceed past the budget/barrier guard.
func (t *AttemptTracker) OutboundCalls() int {
	if t == nil {
		return 0
	}
	return int(t.outboundCalls.Load())
}

// WithExecutionGuard binds (*ports.RetryBudget, *ports.PublishBarrier) and an
// AttemptTracker onto ctx so BudgetGuardRoundTripper can enforce attempt caps
// and post-publish replay prohibition on every real outbound HTTP RoundTrip.
func WithExecutionGuard(ctx context.Context, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (context.Context, *AttemptTracker) {
	if ctx == nil {
		ctx = context.Background()
	}
	tracker := &AttemptTracker{}
	guard := &executionGuard{
		budget:  budget,
		barrier: barrier,
		tracker: tracker,
	}
	return context.WithValue(ctx, executionGuardKey{}, guard), tracker
}

// ExecutionGuardFromContext retrieves the bound RetryBudget and PublishBarrier.
func ExecutionGuardFromContext(ctx context.Context) (*ports.RetryBudget, *ports.PublishBarrier) {
	if ctx == nil {
		return nil, nil
	}
	guard, _ := ctx.Value(executionGuardKey{}).(*executionGuard)
	if guard == nil {
		return nil, nil
	}
	return guard.budget, guard.barrier
}

func guardFromContext(ctx context.Context) *executionGuard {
	if ctx == nil {
		return nil
	}
	guard, _ := ctx.Value(executionGuardKey{}).(*executionGuard)
	return guard
}

// BudgetGuardRoundTripper intercepts every outbound HTTP RoundTrip, rejecting
// calls immediately if PublishBarrier has tripped (ports.ErrReplayAfterPublish)
// or if ports.RetryBudget cannot atomically allocate an attempt slot
// (ports.ErrRetryBudgetExhausted).
type BudgetGuardRoundTripper struct {
	next http.RoundTripper
}

// NewBudgetGuardRoundTripper wraps next (defaulting to http.DefaultTransport).
func NewBudgetGuardRoundTripper(next http.RoundTripper) *BudgetGuardRoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return &BudgetGuardRoundTripper{next: next}
}

func (rt *BudgetGuardRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	guard := guardFromContext(req.Context())
	if guard != nil {
		if guard.barrier != nil && guard.barrier.Published() {
			return nil, ports.ErrReplayAfterPublish
		}
		if guard.budget != nil {
			attemptNo, ok := guard.budget.TryAcquireAttempt()
			if !ok {
				if guard.barrier != nil && guard.barrier.Published() {
					return nil, ports.ErrReplayAfterPublish
				}
				return nil, ports.ErrRetryBudgetExhausted
			}
			if guard.tracker != nil {
				guard.tracker.lastAttempt.Store(int32(attemptNo))
				guard.tracker.outboundCalls.Add(1)
			}
		} else if guard.tracker != nil {
			guard.tracker.outboundCalls.Add(1)
		}
	}

	next := rt.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(req)
}

// BudgetGuardDecorator returns a CLIProxyAPI/v8 sdk/httptransport.Decorator
// that wraps any executor's selected http.RoundTripper with BudgetGuardRoundTripper.
func BudgetGuardDecorator() httptransport.Decorator {
	return func(next http.RoundTripper) http.RoundTripper {
		return NewBudgetGuardRoundTripper(next)
	}
}

// AttachBudgetGuard binds the execution guard onto ctx AND attaches
// BudgetGuardDecorator via CLIProxyAPI/v8 sdk/httptransport.WithDecorator.
func AttachBudgetGuard(ctx context.Context, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (context.Context, *AttemptTracker) {
	ctx, tracker := WithExecutionGuard(ctx, budget, barrier)
	ctx = httptransport.WithDecorator(ctx, BudgetGuardDecorator())
	return ctx, tracker
}

// DecorateClient applies the CLIProxyAPI/v8 sdk/httptransport decorator from ctx
// onto client without mutating the caller's *http.Client or transport pool.
func DecorateClient(ctx context.Context, client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{Transport: http.DefaultTransport}
	}
	return httptransport.Decorate(ctx, client)
}
