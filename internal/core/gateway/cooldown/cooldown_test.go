package cooldown

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/gateway/budget"
	"cpa-quota-mygo/internal/core/ports"
)

type fakeTimer struct {
	clock   *fakeClock
	fireAt  time.Time
	ch      chan time.Time
	stopped bool
	fired   bool
}

func (t *fakeTimer) C() <-chan time.Time { return t.ch }

func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	active := !t.stopped && !t.fired
	t.stopped = true
	return active
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start.UTC()}
}

func (c *fakeClock) NowUTC() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) NewTimer(d time.Duration) ports.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	ft := &fakeTimer{
		clock:  c,
		fireAt: c.now.Add(d),
		ch:     make(chan time.Time, 1),
	}
	if d <= 0 {
		ft.fired = true
		ft.ch <- c.now
	} else {
		c.timers = append(c.timers, ft)
	}
	return ft
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var ready []*fakeTimer
	for _, ft := range c.timers {
		if !ft.stopped && !ft.fired && !ft.fireAt.After(now) {
			ft.fired = true
			ready = append(ready, ft)
		}
	}
	c.mu.Unlock()

	for _, ft := range ready {
		select {
		case ft.ch <- now:
		default:
		}
	}
}

func TestT08_MicroHoldSwitchNowGenerationFencingAndClientAbort(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC))
	mh := NewMicroHold(clock)

	// Guardrail: holding an upstream concurrency slot while entering MicroHold is strictly forbidden.
	if _, err := mh.Hold(context.Background(), HoldRequest{
		RequestID:        "req-slot-violation",
		Candidates:       []string{"acc-a"},
		UpstreamSlotHeld: true,
	}); !errors.Is(err, ErrUpstreamSlotHeldDuringWait) {
		t.Fatalf("expected ErrUpstreamSlotHeldDuringWait, got %v", err)
	}

	// Guardrail: cooldown > 6s must fail fast with 429 instead of queuing in memory.
	mh.SetCooldown("acc-long", 6*time.Second+time.Millisecond)
	if _, err := mh.Hold(context.Background(), HoldRequest{
		RequestID:  "req-too-long",
		Candidates: []string{"acc-long"},
	}); !errors.Is(err, ErrCooldownExceedsHold) || HTTPStatus(err) != http.StatusTooManyRequests {
		t.Fatalf("expected ErrCooldownExceedsHold (429), got %v", err)
	}

	// Scenario 1: 6s MicroHold + [立即切号] SwitchNow:
	// - routeGeneration increments (1 -> 2)
	// - Single budget reservation (10,000 micros out of 25,000) is NOT double-deducted
	// - RetryBudget (1 attempt already used out of 4) is NOT reset
	// - Old-generation (gen=1) timer callback is strictly fenced out when clock advances past 3s/6s!
	ledger := budget.NewLedger()
	const vk = "vk-t08"
	if err := ledger.ConfigureKey(budget.KeyBudgetConfig{
		VirtualKeyID:      vk,
		Spillover:         ports.SpilloverFailClosed,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 25_000,
	}); err != nil {
		t.Fatal(err)
	}
	resv, err := ledger.Reserve(budget.ReserveRequest{
		ReservationID: "res-single-t08",
		RequestID:     "req-switch",
		VirtualKeyID:  vk,
		Tier:          ports.BillingTier1Metered,
		AmountMicros:  10_000,
	})
	if err != nil {
		t.Fatal(err)
	}

	retryBudget := ports.NewRetryBudget(4)
	if attemptNo, ok := retryBudget.TryAcquireAttempt(); !ok || attemptNo != 1 {
		t.Fatalf("expected initial attempt 1/4, got %d (%v)", attemptNo, ok)
	}

	mh.SetCooldown("acc-1", 6*time.Second)
	mh.SetCooldown("acc-2", 3*time.Second)

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()

	type holdRes struct {
		dec HoldDecision
		err error
	}
	resCh := make(chan holdRes, 1)
	go func() {
		dec, err := mh.Hold(ctx1, HoldRequest{
			RequestID:     "req-switch",
			ReservationID: resv.ID(),
			RetryBudget:   retryBudget,
			Candidates:    []string{"acc-1", "acc-2"}, // minWait = 3s <= 6s
		})
		resCh <- holdRes{dec: dec, err: err}
	}()

	// Wait until goroutine enters MicroHold.
	deadline := time.Now().Add(2 * time.Second)
	for mh.HoldingCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for request to enter MicroHold")
		}
		time.Sleep(time.Millisecond)
	}

	// Arm an async timer callback on old generation 1 (e.g. delayed retry callback at 3s) to verify generation fencing.
	var staleGen1Dials atomic.Int64
	mh.ScheduleGenerationCallback(ctx1, "req-switch", 1, 3*time.Second, func() {
		staleGen1Dials.Add(1)
	})

	// Advance clock by 1s (still < 3s), then user triggers [立即切号] SwitchNow!
	clock.Advance(1 * time.Second)
	newGen, ok := mh.SwitchNow("req-switch")
	if !ok || newGen != 2 {
		t.Fatalf("expected SwitchNow to advance routeGeneration to 2, got %d (%v)", newGen, ok)
	}

	got1 := <-resCh
	if got1.err != nil {
		t.Fatalf("Hold after SwitchNow returned error: %v", got1.err)
	}
	if got1.dec.Outcome != HoldOutcomeSwitchedNow || got1.dec.RouteGeneration != 2 {
		t.Fatalf("expected HoldOutcomeSwitchedNow at gen 2, got %+v", got1.dec)
	}
	if got1.dec.Waited != 1*time.Second {
		t.Fatalf("expected waited=1s before SwitchNow, got %v", got1.dec.Waited)
	}
	if got1.dec.ReservationID != resv.ID() {
		t.Fatalf("ReservationID mutated: %s vs %s", got1.dec.ReservationID, resv.ID())
	}

	// Assert budget was NOT double-deducted (still 10,000 reserved, 15,000 remaining).
	snap, _ := ledger.Snapshot(vk)
	if snap.Tier1ReservedMicros != 10_000 || snap.Tier1RemainingMicros != 15_000 {
		t.Fatalf("budget double-deducted or corrupted on SwitchNow: %+v", snap)
	}
	// Attempting to re-enter Hold for the same RequestID with a DIFFERENT second reservation must be rejected!
	if _, err := mh.Hold(ctx1, HoldRequest{
		RequestID:     "req-switch",
		ReservationID: "res-illegal-duplicate",
		RetryBudget:   retryBudget,
		Candidates:    []string{"acc-1"},
	}); !errors.Is(err, ErrDuplicateBudgetReservation) {
		t.Fatalf("expected ErrDuplicateBudgetReservation, got %v", err)
	}

	// Assert RetryBudget was NOT reset (still 1 used, 3 remaining out of 4).
	if got1.dec.RetryBudget != retryBudget || retryBudget.UsedAttempts() != 1 || retryBudget.Remaining() != 3 {
		t.Fatalf("RetryBudget was reset or replaced: used=%d rem=%d", retryBudget.UsedAttempts(), retryBudget.Remaining())
	}

	// Advance clock past 6s so gen=1's 3s callback timer fires; verify gen=1 is strictly fenced out!
	clock.Advance(6 * time.Second)
	time.Sleep(10 * time.Millisecond) // allow timer goroutine to drain fakeTimer channel
	if staleGen1Dials.Load() != 0 {
		t.Fatalf("old generation 1 timer callback leaked %d upstream dials!", staleGen1Dials.Load())
	}
	if err := mh.ExecuteForGeneration(ctx1, "req-switch", 1, func(context.Context) error {
		staleGen1Dials.Add(1)
		return nil
	}); !errors.Is(err, ErrStaleRouteGeneration) || staleGen1Dials.Load() != 0 {
		t.Fatalf("expected ErrStaleRouteGeneration for gen 1, got %v", err)
	}

	var gen2Dials atomic.Int64
	if err := mh.ExecuteForGeneration(ctx1, "req-switch", 2, func(context.Context) error {
		gen2Dials.Add(1)
		return nil
	}); err != nil || gen2Dials.Load() != 1 {
		t.Fatalf("expected active generation 2 execution to succeed once, got dials=%d err=%v", gen2Dials.Load(), err)
	}
	if mh.StaleCallbacksFenced("req-switch") < 2 {
		t.Fatalf("expected >= 2 fenced stale callbacks, got %d", mh.StaleCallbacksFenced("req-switch"))
	}
	mh.FinishRequest("req-switch")
	_ = resv.Release()

	// Scenario 2: Client TCP RST (ctx.Done()) during 6s MicroHold -> immediate abort + 0 subsequent upstream dials!
	mh.SetCooldown("acc-rst", 6*time.Second)
	ctxRST, cancelRST := context.WithCancel(context.Background())
	var postRSTDials atomic.Int64

	rstCh := make(chan holdRes, 1)
	go func() {
		dec, err := mh.Hold(ctxRST, HoldRequest{
			RequestID:  "req-tcp-rst",
			Candidates: []string{"acc-rst"},
		})
		if err == nil {
			_ = mh.ExecuteForGeneration(ctxRST, "req-tcp-rst", dec.RouteGeneration, func(context.Context) error {
				postRSTDials.Add(1)
				return nil
			})
		}
		rstCh <- holdRes{dec: dec, err: err}
	}()

	deadline = time.Now().Add(2 * time.Second)
	for mh.HoldingCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for req-tcp-rst to enter MicroHold")
		}
		time.Sleep(time.Millisecond)
	}

	mh.ScheduleGenerationCallback(ctxRST, "req-tcp-rst", 1, 3*time.Second, func() {
		postRSTDials.Add(1)
	})

	// Simulate client TCP RST at t+500ms without advancing clock to 6s!
	clock.Advance(500 * time.Millisecond)
	startCancel := time.Now()
	cancelRST()

	rstRes := <-rstCh
	if !errors.Is(rstRes.err, context.Canceled) {
		t.Fatalf("expected context.Canceled on TCP RST, got %v", rstRes.err)
	}
	if elapsed := time.Since(startCancel); elapsed > 200*time.Millisecond {
		t.Fatalf("TCP RST abort took too long: %v", elapsed)
	}

	// Advance clock well past the 6s cooldown window and verify 0 subsequent upstream dials or callbacks!
	clock.Advance(10 * time.Second)
	time.Sleep(10 * time.Millisecond)
	if postRSTDials.Load() != 0 {
		t.Fatalf("expected 0 upstream dials after client TCP RST, got %d", postRSTDials.Load())
	}
}

func TestLoopBreakerTripsAt5ConsecutiveToolCallsOrErrors(t *testing.T) {
	lb := NewLoopBreaker(5)
	scope := ScopeKey("vk-loop", "conv-42")

	// Equivalent JSON arguments with different key order/whitespace must hash identically.
	h1 := HashToolCall("search_files", []byte(`{"path":"/src","pattern":"*.go"}`))
	h2 := HashToolCall("search_files", []byte(`{ "pattern" : "*.go" , "path" : "/src" }`))
	if h1 != h2 {
		t.Fatalf("canonical tool call hash mismatch: %s vs %s", h1, h2)
	}

	// Attempts 1..4 pass; 5th consecutive identical tool call trips 429 loop_detected!
	for i := 1; i <= 4; i++ {
		streak, err := lb.RecordToolCall(scope, h1)
		if err != nil || streak != i {
			t.Fatalf("call %d: expected nil err and streak=%d, got streak=%d err=%v", i, i, streak, err)
		}
	}
	if streak, err := lb.RecordToolCall(scope, h2); !errors.Is(err, ErrLoopDetected) || streak != 5 || HTTPStatus(err) != http.StatusTooManyRequests || ErrorCode(err) != "loop_detected" {
		t.Fatalf("5th call: expected 429 loop_detected, got streak=%d status=%d code=%s err=%v",
			streak, HTTPStatus(err), ErrorCode(err), err)
	}

	// A different tool call resets streak back to 1.
	hOther := HashToolCall("read_file", []byte(`{"path":"/README.md"}`))
	if streak, err := lb.RecordToolCall(scope, hOther); err != nil || streak != 1 {
		t.Fatalf("expected reset to streak 1 on distinct tool call, got %d (%v)", streak, err)
	}

	// Consecutive identical error signature >= 5 trips 429 loop_detected!
	errSig := HashErrorSignature(502, "bad_gateway", "upstream reset by peer")
	for i := 1; i <= 4; i++ {
		if _, err := lb.RecordError(scope, errSig); err != nil {
			t.Fatalf("error %d tripped prematurely: %v", i, err)
		}
	}
	if _, err := lb.RecordError(scope, errSig); !errors.Is(err, ErrLoopDetected) {
		t.Fatalf("expected 5th identical error to trip ErrLoopDetected, got %v", err)
	}

	lb.ResetErrors(scope)
	if streak, err := lb.RecordError(scope, errSig); err != nil || streak != 1 {
		t.Fatalf("expected error streak reset to 1, got %d (%v)", streak, err)
	}
}
