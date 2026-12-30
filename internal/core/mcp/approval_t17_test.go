package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

type virtualTimer struct {
	clock    *virtualClock
	deadline time.Time
	ch       chan time.Time
	fired    bool
	stopped  bool
}

func (vt *virtualTimer) C() <-chan time.Time { return vt.ch }

func (vt *virtualTimer) Stop() bool {
	return vt.clock.stopTimer(vt)
}

type virtualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*virtualTimer
}

func newVirtualClock(start time.Time) *virtualClock {
	return &virtualClock{now: start.UTC()}
}

func (vc *virtualClock) NowUTC() time.Time {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	return vc.now
}

func (vc *virtualClock) NewTimer(d time.Duration) ports.Timer {
	vc.mu.Lock()
	vt := &virtualTimer{
		clock:    vc,
		deadline: vc.now.Add(d),
		ch:       make(chan time.Time, 1),
	}
	if d <= 0 {
		vt.fired = true
		vt.ch <- vc.now
	} else {
		vc.timers = append(vc.timers, vt)
	}
	vc.mu.Unlock()
	return vt
}

func (vc *virtualClock) stopTimer(target *virtualTimer) bool {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	if target.fired || target.stopped {
		return false
	}
	target.stopped = true
	vc.timers = slices.DeleteFunc(vc.timers, func(item *virtualTimer) bool {
		return item == target
	})
	return true
}

func (vc *virtualClock) Advance(delta time.Duration) time.Time {
	vc.mu.Lock()
	if delta > 0 {
		vc.now = vc.now.Add(delta)
	}
	cur := vc.now
	var due []*virtualTimer
	remaining := vc.timers[:0]
	for _, vt := range vc.timers {
		if vt.stopped || vt.fired {
			continue
		}
		if !cur.Before(vt.deadline) {
			vt.fired = true
			due = append(due, vt)
		} else {
			remaining = append(remaining, vt)
		}
	}
	vc.timers = remaining
	vc.mu.Unlock()

	slices.SortFunc(due, func(a, b *virtualTimer) int {
		return cmp.Compare(a.deadline.UnixNano(), b.deadline.UnixNano())
	})
	for _, vt := range due {
		select {
		case vt.ch <- vt.deadline:
		default:
		}
	}
	return cur
}

type mockWriteUpstream struct {
	id     string
	execFn func(ctx context.Context, tool string, args json.RawMessage) (CallToolResult, error)
}

func (m *mockWriteUpstream) ServerID() string          { return m.id }
func (m *mockWriteUpstream) Kind() ports.MCPServerKind { return ports.MCPServerKindStdio }
func (m *mockWriteUpstream) Close() error              { return nil }

func (m *mockWriteUpstream) Tools() []ports.MCPToolDescriptor {
	return []ports.MCPToolDescriptor{
		{
			ServerID:     m.id,
			Name:         "exec_mutation",
			UpstreamName: "exec_mutation",
			Description:  "Test mutating write tool",
			InputSchema:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			Safety:       ports.SafetyWriteExec,
		},
	}
}

func (m *mockWriteUpstream) RefreshTools(_ context.Context) ([]ports.MCPToolDescriptor, error) {
	return m.Tools(), nil
}

func (m *mockWriteUpstream) CallTool(ctx context.Context, tool string, args json.RawMessage) (CallToolResult, error) {
	if m.execFn != nil {
		return m.execFn(ctx, tool, args)
	}
	return TextToolResult("executed", false), nil
}

func TestT17Approval10000HandlesExact330sBoundariesAndSingleFinalState(t *testing.T) {
	start := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	vclock := newVirtualClock(start)
	reg := NewApprovalRegistry(vclock, ports.StudioInteractiveApprovalTTL) // 330,000 ms
	defer reg.Close()

	const totalHandles = 10_000
	const batchBefore = 3_333  // Resolved at 329,999 ms -> valid
	const batchExact = 3_333   // Tested at 330,000 ms -> expired
	const batchAfter = 3_334   // Tested at 330,001 ms -> expired

	argsHash, err := CanonicalArgsHash(json.RawMessage(`{"target":"demo.txt"}`))
	if err != nil {
		t.Fatalf("CanonicalArgsHash: %v", err)
	}

	handles := make([]*ApprovalHandle, totalHandles)
	for i := 0; i < totalHandles; i++ {
		h, createErr := reg.Create(context.Background(), ApprovalRequest{
			WinGen:            1,
			ConversationID:    fmt.Sprintf("conv-%d", i%64),
			ServerID:          "fs",
			ToolName:          "exec_mutation",
			ArgumentsPreview:  `{"target":"demo.txt"}`,
			CanonicalArgsHash: argsHash,
			PolicyRev:         1,
		})
		if createErr != nil {
			t.Fatalf("Create handle %d failed: %v", i, createErr)
		}
		handles[i] = h
	}

	// Boundary 1: 329,999 ms (1 ms before 330s TTL) -> all batchBefore handles MUST still approve cleanly.
	vclock.Advance(329_999 * time.Millisecond)
	for i := 0; i < batchBefore; i++ {
		action := ports.MCPApprovalAllowOnce
		wantState := ports.MCPApprovalStateAllowOnce
		if i%2 == 1 {
			action = ports.MCPApprovalLease15m
			wantState = ports.MCPApprovalStateLease15m
		}
		snap, resErr := reg.Resolve(ResolveOptions{
			ApprovalID:       handles[i].ID(),
			Action:           action,
			CurrentPolicyRev: 1,
		})
		if resErr != nil {
			t.Fatalf("at 329,999ms handle %d unexpectedly failed: %v", i, resErr)
		}
		if snap.State != wantState || handles[i].TerminalState() != wantState {
			t.Fatalf("at 329,999ms handle %d state=%s want %s", i, handles[i].TerminalState(), wantState)
		}
		if handles[i].TransitionCount() != 1 {
			t.Fatalf("handle %d transitions=%d want 1", i, handles[i].TransitionCount())
		}
	}

	// Boundary 2: +1 ms => exact 330,000 ms -> all batchExact handles MUST be strictly expired (0 approvals).
	vclock.Advance(1 * time.Millisecond)
	var postExpiryExecutions int
	for i := batchBefore; i < batchBefore+batchExact; i++ {
		_, resErr := reg.Resolve(ResolveOptions{
			ApprovalID:       handles[i].ID(),
			Action:           ports.MCPApprovalAllowOnce,
			CurrentPolicyRev: 1,
		})
		if !errors.Is(resErr, ports.ErrMCPApprovalExpired) {
			t.Fatalf("at exact 330,000ms handle %d err=%v, want ErrMCPApprovalExpired", i, resErr)
		}
		if handles[i].TerminalState() != ports.MCPApprovalStateExpired {
			t.Fatalf("at exact 330,000ms handle %d state=%s, want expired", i, handles[i].TerminalState())
		}
		if handles[i].TerminalState() == ports.MCPApprovalStateAllowOnce || handles[i].TerminalState() == ports.MCPApprovalStateLease15m {
			postExpiryExecutions++
		}
	}

	// Boundary 3: +1 ms => 330,001 ms -> all batchAfter handles MUST be strictly expired (0 approvals).
	vclock.Advance(1 * time.Millisecond)
	for i := batchBefore + batchExact; i < totalHandles; i++ {
		_, resErr := reg.Resolve(ResolveOptions{
			ApprovalID:       handles[i].ID(),
			Action:           ports.MCPApprovalLease15m,
			CurrentPolicyRev: 1,
		})
		if !errors.Is(resErr, ports.ErrMCPApprovalExpired) {
			t.Fatalf("at 330,001ms handle %d err=%v, want ErrMCPApprovalExpired", i, resErr)
		}
		if handles[i].TerminalState() != ports.MCPApprovalStateExpired {
			t.Fatalf("at 330,001ms handle %d state=%s, want expired", i, handles[i].TerminalState())
		}
		if handles[i].TerminalState() == ports.MCPApprovalStateAllowOnce || handles[i].TerminalState() == ports.MCPApprovalStateLease15m {
			postExpiryExecutions++
		}
	}

	if postExpiryExecutions != 0 {
		t.Fatalf("expected 0 approved executions at >=330,000ms, got %d", postExpiryExecutions)
	}
	if pendingLeft := len(reg.ListPending()); pendingLeft != 0 {
		t.Fatalf("expected 0 pending handles remaining, got %d", pendingLeft)
	}

	// Every single one of the 10,000 handles MUST have transitioned once and only once.
	for i, h := range handles {
		if c := h.TransitionCount(); c != 1 {
			t.Fatalf("handle %d transition count=%d, want exact single final state (1)", i, c)
		}
	}
}

func TestT17ConcurrentCtxCancelResolveExpiryAndWindowGenRace(t *testing.T) {
	start := time.Date(2026, 12, 29, 13, 0, 0, 0, time.UTC)
	vclock := newVirtualClock(start)

	var unapprovedExecutions atomic.Int64
	var approvedExecutions atomic.Int64

	hub := NewHub(HubConfig{
		Clock:           vclock,
		ApprovalTTL:     ports.StudioInteractiveApprovalTTL,
		ToolExecTimeout: ports.DefaultMCPToolExecTimeout,
	})
	defer hub.Close()

	upstream := &mockWriteUpstream{
		id: "race-srv",
		execFn: func(ctx context.Context, _ string, _ json.RawMessage) (CallToolResult, error) {
			if ctx.Err() != nil {
				return CallToolResult{}, ctx.Err()
			}
			approvedExecutions.Add(1)
			return TextToolResult("ok", false), nil
		},
	}
	if err := hub.RegisterCustomUpstream(context.Background(), ports.MCPServerConfig{
		ServerID: "race-srv",
		Name:     "Race Server",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
	}, upstream); err != nil {
		t.Fatalf("RegisterCustomUpstream: %v", err)
	}

	// Part A: Concurrent ctx cancel vs Resolve(allow_once | deny) vs 330,000ms expiry across 500 live Studio calls.
	const workers = 500
	ctxs := make([]context.Context, workers)
	cancels := make([]context.CancelFunc, workers)
	for i := 0; i < workers; i++ {
		ctxs[i], cancels[i] = context.WithCancel(context.Background())
		defer cancels[i]()
	}

	var callWG sync.WaitGroup
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		callWG.Add(1)
		go func(idx int) {
			defer callWG.Done()
			_, err := hub.CallStudioTool(ctxs[idx], StudioToolCallRequest{
				WinGen:         uint64(1 + idx%2),
				ConversationID: fmt.Sprintf("race-conv-%d", idx),
				ToolName:       "exec_mutation",
				Arguments:      json.RawMessage(fmt.Sprintf(`{"slot":%d}`, idx)),
			})
			errs[idx] = err
			if err != nil && !errors.Is(err, ports.ErrMCPApprovalCanceled) &&
				!errors.Is(err, ports.ErrMCPApprovalDenied) &&
				!errors.Is(err, ports.ErrMCPApprovalExpired) &&
				!errors.Is(err, context.Canceled) {
				unapprovedExecutions.Add(1)
			}
		}(i)
	}

	// Wait until all 500 approvals are registered in pending state.
	deadline := time.Now().Add(3 * time.Second)
	for len(hub.Approvals().ListPending()) < workers && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	pendingSnap := hub.Approvals().ListPending()
	if len(pendingSnap) != workers {
		t.Fatalf("expected %d pending approvals, got %d", workers, len(pendingSnap))
	}

	// Fire a 4-way concurrent race:
	// 1) Cancel half the parent contexts
	// 2) Deny a subset, AllowOnce a subset
	// 3) Invalidate window generation 2
	// 4) Advance virtual clock to 330,000 ms expiry
	var raceWG sync.WaitGroup
	raceWG.Add(4)
	go func() {
		defer raceWG.Done()
		for i := 0; i < workers; i += 2 {
			cancels[i]()
		}
	}()
	go func() {
		defer raceWG.Done()
		for i, p := range pendingSnap {
			if i%3 == 0 {
				_, _ = hub.ResolveApproval(ResolveOptions{ApprovalID: p.ApprovalID, Action: ports.MCPApprovalDeny})
			} else if i%5 == 0 {
				_, _ = hub.ResolveApproval(ResolveOptions{ApprovalID: p.ApprovalID, Action: ports.MCPApprovalAllowOnce})
			}
		}
	}()
	go func() {
		defer raceWG.Done()
		hub.InvalidateWindowGen(2)
	}()
	go func() {
		defer raceWG.Done()
		vclock.Advance(330_000 * time.Millisecond)
	}()

	raceWG.Wait()
	callWG.Wait()

	if bad := unapprovedExecutions.Load(); bad != 0 {
		t.Fatalf("unexpected error or execution anomalies: %d", bad)
	}

	// Verify every handle reached a unique terminal state and any non-approved terminal state had 0 executions.
	var countApprovedHandles int64
	for _, p := range pendingSnap {
		snap, ok := hub.Approvals().GetSnapshot(p.ApprovalID)
		if !ok {
			t.Fatalf("missing terminal snapshot for %s", p.ApprovalID)
		}
		switch snap.State {
		case ports.MCPApprovalStateAllowOnce, ports.MCPApprovalStateLease15m:
			countApprovedHandles++
		case ports.MCPApprovalStateDenied, ports.MCPApprovalStateExpired, ports.MCPApprovalStateCanceled:
		default:
			t.Fatalf("handle %s stuck in non-terminal state %s", p.ApprovalID, snap.State)
		}
	}
	if gotExec := approvedExecutions.Load(); gotExec > countApprovedHandles {
		t.Fatalf("tool executions (%d) exceeded approved handle count (%d)!", gotExec, countApprovedHandles)
	}
}

func TestT17PhysicalClockSeparation250sApprovalDoesNotBurn120sToolTimeout(t *testing.T) {
	start := time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC)
	vclock := newVirtualClock(start)

	toolEntered := make(chan struct{}, 2)
	toolProceed := make(chan time.Duration, 2)

	hub := NewHub(HubConfig{
		Clock:           vclock,
		ApprovalTTL:     330 * time.Second,
		ToolExecTimeout: 120 * time.Second,
	})
	defer hub.Close()

	upstream := &mockWriteUpstream{
		id: "clock-sep-srv",
		execFn: func(ctx context.Context, _ string, _ json.RawMessage) (CallToolResult, error) {
			toolEntered <- struct{}{}
			execDuration := <-toolProceed
			vclock.Advance(execDuration)
			// Yield briefly so timer goroutine processes virtual clock advance if >= 120s.
			if execDuration >= 120*time.Second {
				deadline := time.Now().Add(500 * time.Millisecond)
				for ctx.Err() == nil && time.Now().Before(deadline) {
					time.Sleep(1 * time.Millisecond)
				}
			}
			if err := ctx.Err(); err != nil {
				return CallToolResult{}, err
			}
			return TextToolResult("completed_after_250s_review", false), nil
		},
	}
	if err := hub.RegisterCustomUpstream(context.Background(), ports.MCPServerConfig{
		ServerID: "clock-sep-srv",
		Name:     "Clock Separation Server",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
	}, upstream); err != nil {
		t.Fatalf("RegisterCustomUpstream: %v", err)
	}

	// Case 1: Human takes 250s (> 120s tool timeout, < 330s approval window) to click [allow_once],
	// then tool executes for 50s (total elapsed = 300s). MUST SUCCEED because 120s timer was paused during approval!
	type callOut struct {
		res CallToolResult
		err error
	}
	outCh := make(chan callOut, 1)
	go func() {
		res, err := hub.CallStudioTool(context.Background(), StudioToolCallRequest{
			WinGen:         1,
			ConversationID: "conv-250s",
			ToolName:       "exec_mutation",
			Arguments:      json.RawMessage(`{"path":"report.md"}`),
		})
		outCh <- callOut{res: res, err: err}
	}()

	var approvalID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		list := hub.Approvals().ListPending()
		if len(list) == 1 {
			approvalID = list[0].ApprovalID
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if approvalID == "" {
		t.Fatal("timed out waiting for pending Studio approval")
	}

	// Human reviews for 250 seconds (> 120s!). Tool MUST NOT have started or timed out.
	vclock.Advance(250 * time.Second)
	select {
	case <-toolEntered:
		t.Fatal("tool executed BEFORE user approved!")
	case early := <-outCh:
		t.Fatalf("CallStudioTool aborted prematurely during 250s approval wait: %+v", early)
	default:
	}

	// User clicks [allow_once] at t = 250s.
	if _, err := hub.ResolveApproval(ResolveOptions{
		ApprovalID: approvalID,
		Action:     ports.MCPApprovalAllowOnce,
	}); err != nil {
		t.Fatalf("ResolveApproval at 250s failed: %v", err)
	}

	select {
	case <-toolEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("tool did not start after approval at 250s")
	}

	// Tool runs for 50s (< 120s execution budget, though total wall time is now 300s).
	toolProceed <- 50 * time.Second
	got := <-outCh
	if got.err != nil || got.res.IsError || len(got.res.Content) == 0 || got.res.Content[0].Text != "completed_after_250s_review" {
		t.Fatalf("expected 250s review + 50s execution to succeed, got res=%+v err=%v", got.res, got.err)
	}

	// Case 2: Verify the 120s tool execution clock DOES enforce timeout once approval finishes (e.g. 120s tool hang).
	outCh2 := make(chan callOut, 1)
	go func() {
		res, err := hub.CallStudioTool(context.Background(), StudioToolCallRequest{
			WinGen:         1,
			ConversationID: "conv-exec-timeout",
			ToolName:       "exec_mutation",
			Arguments:      json.RawMessage(`{"path":"hang.md"}`),
		})
		outCh2 <- callOut{res: res, err: err}
	}()

	var approvalID2 string
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		list := hub.Approvals().ListPending()
		if len(list) == 1 {
			approvalID2 = list[0].ApprovalID
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := hub.ResolveApproval(ResolveOptions{
		ApprovalID: approvalID2,
		Action:     ports.MCPApprovalAllowOnce,
	}); err != nil {
		t.Fatalf("ResolveApproval 2 failed: %v", err)
	}
	<-toolEntered
	toolProceed <- 120 * time.Second
	got2 := <-outCh2
	if !errors.Is(got2.err, context.DeadlineExceeded) {
		t.Fatalf("expected 120s post-approval tool hang to fail with DeadlineExceeded, got %v", got2.err)
	}
}
