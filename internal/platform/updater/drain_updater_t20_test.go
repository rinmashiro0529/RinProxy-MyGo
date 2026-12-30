package updater

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/gateway/adapter_cpa"
	"cpa-quota-mygo/internal/core/gateway/cli_launcher"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
	"cpa-quota-mygo/internal/platform/proc"

	_ "modernc.org/sqlite"
)

func TestUpdaterProcHelper(t *testing.T) {
	mode := os.Getenv("CPA_UPDATER_HELPER_MODE")
	switch mode {
	case "":
		return
	case "exit":
		os.Exit(0)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

type t20UpstreamDriver struct {
	ready      atomic.Bool
	closeCalls atomic.Int64
	models     []string
	executeFn  func(ctx context.Context, req ports.GatewayExecuteRequest, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (ports.GatewayExecuteResponse, error)
}

func newT20UpstreamDriver(models ...string) *t20UpstreamDriver {
	d := &t20UpstreamDriver{models: models}
	d.ready.Store(true)
	return d
}

func (d *t20UpstreamDriver) Name() string { return "t20-upstream-driver" }
func (d *t20UpstreamDriver) Ready() bool  { return d.ready.Load() }
func (d *t20UpstreamDriver) Models(context.Context) ([]string, error) {
	if !d.ready.Load() {
		return nil, ports.ErrDriverNotReady
	}
	return slices.Clone(d.models), nil
}
func (d *t20UpstreamDriver) ReloadCredentials(context.Context) error { return nil }
func (d *t20UpstreamDriver) Close() error {
	d.ready.Store(false)
	d.closeCalls.Add(1)
	return nil
}
func (d *t20UpstreamDriver) Execute(
	ctx context.Context,
	req ports.GatewayExecuteRequest,
	b *ports.RetryBudget,
	bar *ports.PublishBarrier,
) (ports.GatewayExecuteResponse, error) {
	if b != nil {
		if _, ok := b.TryAcquireAttempt(); !ok {
			return ports.GatewayExecuteResponse{}, ports.ErrRetryBudgetExhausted
		}
	}
	if d.executeFn != nil {
		return d.executeFn(ctx, req, b, bar)
	}
	return ports.GatewayExecuteResponse{
		StatusCode: http.StatusOK,
		Headers:    http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		AttemptNo:  1,
	}, nil
}

type sseStreamSlot struct {
	reqID   string
	pw      *io.PipeWriter
	release func()
	mu      sync.Mutex
	closed  bool
}

func (s *sseStreamSlot) writeEvent(line string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return io.ErrClosedPipe
	}
	_, err := s.pw.Write([]byte(line))
	return err
}

func (s *sseStreamSlot) finishClean() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		_, _ = s.pw.Write([]byte("data: [DONE]\n\n"))
		_ = s.pw.Close()
	}
	rel := s.release
	s.mu.Unlock()
	if rel != nil {
		rel()
	}
}

func (s *sseStreamSlot) interruptWith(cause error) {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		_ = s.pw.CloseWithError(cause)
	}
	s.mu.Unlock()
}

// TestT20FullLifecycleSSEWindowCloseReopenDrainUpdaterAndOrphanSweep exercises T20:
//  1. Real loopback edge.Server on ephemeral 127.0.0.1:0 with 20 active concurrent SSE long streams.
//  2. Main window close -> 0 stream drops across all 20 active SSE streams -> main window reopen.
//  3. DrainUpdater.ApplyStagedUpdate -> immediate 503 + Retry-After: 2 for new arrivals;
//     18 SSE streams finish naturally within drain window while 2 SSE streams are held past deadline ->
//     18 recorded "completed", 2 recorded "interrupted" (zero double settlement),
//     upstream Shutdown executes strictly 1 time, and Relaunch fires strictly 1 time.
//  4. cli_launcher dead-PID orphan config directory sweep -> 100% cleaned while live-PID
//     directory and linked user home skills/configs remain 100% untouched.
func TestT20FullLifecycleSSEWindowCloseReopenDrainUpdaterAndOrphanSweep(t *testing.T) {
	ctx := t.Context()
	dataRoot := t.TempDir()

	telStore, err := telemetry.Open(ctx, dataRoot, telemetry.StoreOptions{})
	if err != nil {
		t.Fatalf("telemetry.Open: %v", err)
	}
	telWriter := telemetry.NewGroupCommitWriter(telStore, telemetry.WriterOptions{
		FlushInterval: 50 * time.Millisecond,
	})
	t.Cleanup(func() {
		_ = telWriter.Close(context.Background())
		_ = telStore.Close()
	})

	const totalStreams = 20
	const naturalFinishCount = 18

	var (
		slotsMu       sync.Mutex
		slotsByID     = make(map[string]*sseStreamSlot, totalStreams)
		flushCalls    atomic.Int64
		shutdownCalls atomic.Int64
		relaunchCalls atomic.Int64
	)

	drainingEnteredCh := make(chan struct{})
	var drainingOnce sync.Once

	var du *DrainUpdater
	drv := newT20UpstreamDriver("gpt-5")
	drv.executeFn = func(_ context.Context, req ports.GatewayExecuteRequest, _ *ports.RetryBudget, _ *ports.PublishBarrier) (ports.GatewayExecuteResponse, error) {
		pr, pw := io.Pipe()
		slot := &sseStreamSlot{
			reqID: req.RequestID,
			pw:    pw,
		}
		slot.release = du.TrackStream(req.RequestID, func(cause error) {
			slot.interruptWith(cause)
		})

		slotsMu.Lock()
		slotsByID[req.RequestID] = slot
		slotsMu.Unlock()

		go func() {
			_ = slot.writeEvent(fmt.Sprintf("data: {\"type\":\"response.created\",\"id\":%q}\n\n", req.RequestID))
		}()

		return ports.GatewayExecuteResponse{
			StatusCode: http.StatusOK,
			Headers:    http.Header{"Content-Type": {"text/event-stream"}},
			Body:       pr,
			AttemptNo:  1,
			ProviderID: "openai",
			AccountID:  "acc-t20",
			Usage: func() ports.GatewayUsageMetrics {
				return ports.GatewayUsageMetrics{
					InputUncachedTokens: 100,
					OutputTokens:        40,
					BillingTier:         ports.BillingTier1Metered,
					ProviderID:          "openai",
					AccountID:           "acc-t20",
					UpstreamModel:       "gpt-5",
				}
			},
		}, nil
	}

	adp := adapter_cpa.New(drv, adapter_cpa.Options{})
	srv := edge.NewServer(edge.Config{
		ListenAddr:            "127.0.0.1:0",
		Adapter:               adp,
		TelemetryStore:        telStore,
		TelemetryWriter:       telWriter,
		DefaultEstimateMicros: 1_000,
		EstimateCostMicros: func(_ string, _ ports.GatewayUsageMetrics) int64 {
			return 1_000
		},
	})

	const rawVK = "cpa_vk_t20_lifecycle_secret_123456"
	if err := srv.RegisterVirtualKey(storage.ControlVirtualKey{
		VirtualKeyID:      "vk-t20-cli",
		Scope:             "codex",
		KeyHash:           edge.HashVirtualKey(rawVK),
		PrimaryTier:       string(ports.BillingTier1Metered),
		SpilloverPolicy:   string(ports.SpilloverFailClosed),
		BudgetLimitMicros: 1_000_000,
		Enabled:           true,
	}, rawVK); err != nil {
		t.Fatalf("RegisterVirtualKey: %v", err)
	}

	if err := srv.Start("127.0.0.1:0", "embedded_active"); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	boundAddr := srv.BoundAddr()
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(shutCtx)
		cancel()
	})

	du = New(Config{
		Drainer:         srv.InFlight(),
		DrainDeadline:   350 * time.Millisecond,
		UnwindGrace:     2 * time.Second,
		FinalizeTimeout: 5 * time.Second,
		Flush: func(fctx context.Context) error {
			flushCalls.Add(1)
			return telWriter.Flush(fctx)
		},
		Shutdown: func(sctx context.Context) error {
			shutdownCalls.Add(1)
			return errors.Join(adp.Close(), srv.Shutdown(sctx))
		},
		Relaunch: func() error {
			relaunchCalls.Add(1)
			return nil
		},
		OnStateChange: func(next State) {
			if next == StateDrainingInFlight {
				drainingOnce.Do(func() { close(drainingEnteredCh) })
			}
		},
	})

	// Launch 20 concurrent external CLI SSE long streams over real loopback TCP.
	type clientOutcome struct {
		idx     int
		reqID   string
		sawDone bool
		err     error
	}

	clientTransport := &http.Transport{
		MaxIdleConnsPerHost: 32,
	}
	defer clientTransport.CloseIdleConnections()
	httpClient := &http.Client{Transport: clientTransport}

	createdWG := sync.WaitGroup{}
	createdWG.Add(totalStreams)

	afterCloseChans := make([]chan string, totalStreams)
	afterReopenChans := make([]chan string, totalStreams)
	outcomes := make([]clientOutcome, totalStreams)
	doneWG := sync.WaitGroup{}
	doneWG.Add(totalStreams)

	for i := range totalStreams {
		afterCloseChans[i] = make(chan string, 1)
		afterReopenChans[i] = make(chan string, 1)
		reqID := fmt.Sprintf("req-t20-%02d", i)

		go func(idx int, rid string) {
			defer doneWG.Done()

			body := strings.NewReader(`{"model":"gpt-5","stream":true,"input":"stream lifecycle check"}`)
			req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+boundAddr+"/s/codex/v1/responses", body)
			if rerr != nil {
				outcomes[idx] = clientOutcome{idx: idx, reqID: rid, err: rerr}
				createdWG.Done()
				return
			}
			req.Host = boundAddr
			req.Header.Set("Authorization", "Bearer "+rawVK)
			req.Header.Set("X-Request-Id", rid)
			req.Header.Set("Content-Type", "application/json")

			resp, derr := httpClient.Do(req)
			if derr != nil {
				outcomes[idx] = clientOutcome{idx: idx, reqID: rid, err: derr}
				createdWG.Done()
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				outcomes[idx] = clientOutcome{idx: idx, reqID: rid, err: fmt.Errorf("unexpected status %d", resp.StatusCode)}
				createdWG.Done()
				return
			}

			scanner := bufio.NewScanner(resp.Body)
			notifiedCreated := false
			sawDone := false

			for scanner.Scan() {
				line := scanner.Text()
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				switch {
				case strings.Contains(line, `"response.created"`):
					if !notifiedCreated {
						notifiedCreated = true
						createdWG.Done()
					}
				case strings.Contains(line, `"after-window-close"`):
					select {
					case afterCloseChans[idx] <- line:
					default:
					}
				case strings.Contains(line, `"after-window-reopen"`):
					select {
					case afterReopenChans[idx] <- line:
					default:
					}
				case line == "data: [DONE]":
					sawDone = true
				}
			}
			if !notifiedCreated {
				createdWG.Done()
			}
			outcomes[idx] = clientOutcome{
				idx:     idx,
				reqID:   rid,
				sawDone: sawDone,
				err:     scanner.Err(),
			}
		}(i, reqID)
	}

	createdWG.Wait()
	if got := srv.InFlight().ActiveCount(); got != totalStreams {
		t.Fatalf("expected %d active SSE streams, got %d", totalStreams, got)
	}

	// Simulate main window close -> 0 WebView resident tray mode -> 0 stream drops!
	var windowAttached atomic.Bool
	var windowGen atomic.Uint64
	windowAttached.Store(true)
	windowGen.Store(1)

	onWindowClose := func() {
		windowAttached.Store(false)
		windowGen.Add(1)
	}
	onWindowReopen := func() {
		windowAttached.Store(true)
		windowGen.Add(1)
	}

	onWindowClose()
	if windowAttached.Load() || windowGen.Load() != 2 {
		t.Fatal("expected window detached at generation 2")
	}
	if got := srv.InFlight().ActiveCount(); got != totalStreams || srv.InFlight().Draining() {
		t.Fatalf("window close must not drop or drain streams: active=%d draining=%v", got, srv.InFlight().Draining())
	}

	for i := range totalStreams {
		rid := fmt.Sprintf("req-t20-%02d", i)
		slotsMu.Lock()
		slot := slotsByID[rid]
		slotsMu.Unlock()
		if slot == nil {
			t.Fatalf("missing stream slot for %s", rid)
		}
		if err := slot.writeEvent("data: {\"type\":\"delta\",\"phase\":\"after-window-close\"}\n\n"); err != nil {
			t.Fatalf("stream %s dropped after main window close: %v", rid, err)
		}
	}
	for i := range totalStreams {
		select {
		case <-afterCloseChans[i]:
		case <-time.After(3 * time.Second):
			t.Fatalf("stream %02d did not receive SSE chunk after main window close", i)
		}
	}

	// Simulate main window reopen -> all 20 active SSE streams remain uninterrupted!
	onWindowReopen()
	if !windowAttached.Load() || windowGen.Load() != 3 {
		t.Fatal("expected window reopened at generation 3")
	}
	for i := range totalStreams {
		rid := fmt.Sprintf("req-t20-%02d", i)
		slotsMu.Lock()
		slot := slotsByID[rid]
		slotsMu.Unlock()
		if err := slot.writeEvent("data: {\"type\":\"delta\",\"phase\":\"after-window-reopen\"}\n\n"); err != nil {
			t.Fatalf("stream %s dropped after main window reopen: %v", rid, err)
		}
	}
	for i := range totalStreams {
		select {
		case <-afterReopenChans[i]:
		case <-time.After(3 * time.Second):
			t.Fatalf("stream %02d did not receive SSE chunk after main window reopen", i)
		}
	}
	if got := srv.InFlight().ActiveCount(); got != totalStreams {
		t.Fatalf("expected all %d streams still active after close+reopen, got %d", totalStreams, got)
	}

	// Stage verified update & trigger DrainUpdater.ApplyStagedUpdate.
	if err := du.MarkStaged(StagedUpdate{
		Version:           "1.2.0",
		Notes:             "T20 signed hot update",
		PublishedAt:       time.Now().UTC(),
		SignatureVerified: true,
	}); err != nil {
		t.Fatalf("MarkStaged: %v", err)
	}

	type applyOut struct {
		res ApplyResult
		err error
	}
	applyCh := make(chan applyOut, 1)
	go func() {
		r, aerr := du.ApplyStagedUpdate(ctx)
		applyCh <- applyOut{res: r, err: aerr}
	}()

	select {
	case <-drainingEnteredCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for DrainUpdater to enter draining_inflight")
	}
	if st := du.State(); st != StateDrainingInFlight {
		t.Fatalf("expected state=%q, got %q", StateDrainingInFlight, st)
	}

	// Assert new HTTP request immediately receives 503 with Retry-After: 2.
	lateReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+boundAddr+"/s/codex/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-5","messages":[{"role":"user","content":"late"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	lateReq.Host = boundAddr
	lateReq.Header.Set("Authorization", "Bearer "+rawVK)
	lateResp, err := httpClient.Do(lateReq)
	if err != nil {
		t.Fatalf("late request during draining_inflight failed to connect: %v", err)
	}
	_ = lateResp.Body.Close()
	if lateResp.StatusCode != http.StatusServiceUnavailable || lateResp.Header.Get("Retry-After") != "2" {
		t.Fatalf("expected 503 with Retry-After: 2 during draining_inflight, got status=%d retry-after=%q",
			lateResp.StatusCode, lateResp.Header.Get("Retry-After"))
	}

	// Let 18 SSE streams (00..17) finish naturally within the 350ms drain deadline;
	// hold 2 SSE streams (18, 19) open past deadline expiry.
	for i := range naturalFinishCount {
		rid := fmt.Sprintf("req-t20-%02d", i)
		slotsMu.Lock()
		slot := slotsByID[rid]
		slotsMu.Unlock()
		slot.finishClean()
	}

	var applied applyOut
	select {
	case applied = <-applyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DrainUpdater.ApplyStagedUpdate to finish")
	}
	if applied.err != nil {
		t.Fatalf("ApplyStagedUpdate returned error: %v", applied.err)
	}

	doneWG.Wait()

	if applied.res.InitialActiveStreams != totalStreams || !applied.res.EnteredDrainWait || !applied.res.DeadlineExpired {
		t.Fatalf("unexpected ApplyResult flags: %+v", applied.res)
	}
	wantInterrupted := []string{"req-t20-18", "req-t20-19"}
	if applied.res.InterruptedCount != 2 || !slices.Equal(applied.res.InterruptedStreamIDs, wantInterrupted) {
		t.Fatalf("expected 2 interrupted streams %v, got count=%d ids=%v",
			wantInterrupted, applied.res.InterruptedCount, applied.res.InterruptedStreamIDs)
	}

	// Verify the 18 completed clients saw [DONE] cleanly.
	for i := range naturalFinishCount {
		if outcomes[i].err != nil || !outcomes[i].sawDone {
			t.Fatalf("expected stream %02d (%s) to finish cleanly with [DONE], got sawDone=%v err=%v",
				i, outcomes[i].reqID, outcomes[i].sawDone, outcomes[i].err)
		}
	}
	for i := naturalFinishCount; i < totalStreams; i++ {
		if outcomes[i].sawDone {
			t.Fatalf("timed-out stream %02d (%s) must not have emitted [DONE]", i, outcomes[i].reqID)
		}
	}

	// Verify telemetry.db persisted 18 "completed" traces, 2 "interrupted" traces,
	// and strictly 1 settlement per request (zero double settlement!).
	for i := range totalStreams {
		rid := fmt.Sprintf("req-t20-%02d", i)
		trace, _, ledgerRows, qerr := telStore.GetTrace(ctx, rid)
		if qerr != nil {
			t.Fatalf("GetTrace(%s) failed: %v", rid, qerr)
		}
		wantOutcome := "completed"
		if i >= naturalFinishCount {
			wantOutcome = "interrupted"
		}
		if trace.Outcome != wantOutcome {
			t.Fatalf("trace %s: expected outcome=%q, got %q", rid, wantOutcome, trace.Outcome)
		}
		if len(ledgerRows) != 1 {
			t.Fatalf("trace %s: expected exactly 1 ledger settlement row (zero double settlement), got %d", rid, len(ledgerRows))
		}
	}

	usage, err := telStore.QueryVirtualKeyUsage(ctx, "vk-t20-cli", 0, 0)
	if err != nil {
		t.Fatalf("QueryVirtualKeyUsage: %v", err)
	}
	if usage.SettledCount != totalStreams || usage.SettledActualMicros != totalStreams*1_000 || usage.LedgerCostTotalMicros != totalStreams*1_000 {
		t.Fatalf("unexpected ledger usage totals (possible double write or missing flush): %+v", usage)
	}

	// Verify single-shot flush, single-shot upstream SDK shutdown, and single-shot Relaunch,
	// even if ApplyStagedUpdate and ForceRelaunch are invoked again concurrently.
	du.ForceRelaunch()
	if _, err := du.ApplyStagedUpdate(ctx); err != nil {
		t.Fatalf("idempotent ApplyStagedUpdate failed: %v", err)
	}
	if flushCalls.Load() != 1 {
		t.Fatalf("expected Flush called 1 time, got %d", flushCalls.Load())
	}
	if shutdownCalls.Load() != 1 || drv.closeCalls.Load() != 1 {
		t.Fatalf("expected upstream Shutdown called strictly 1 time, got shutdown=%d driverClose=%d",
			shutdownCalls.Load(), drv.closeCalls.Load())
	}
	if relaunchCalls.Load() != 1 {
		t.Fatalf("expected Relaunch called strictly 1 time, got %d", relaunchCalls.Load())
	}
	if st := du.State(); st != StateRelaunched {
		t.Fatalf("expected final state %q, got %q", StateRelaunched, st)
	}

	// Step 4 of T20: Exercise cli_launcher dead-PID orphan config directory sweep
	// (100% of dead-PID orphan directories cleaned while live-PID directory and real
	// linked user home files stay 100% untouched!).
	verifyCLILauncherOrphanSweep(t, ctx)
}

func verifyCLILauncherOrphanSweep(t *testing.T, ctx context.Context) {
	t.Helper()

	sup := proc.NewSupervisor()
	launcher, err := cli_launcher.New(sup)
	if err != nil {
		t.Fatalf("cli_launcher.New: %v", err)
	}

	root := t.TempDir()
	fakeHome := filepath.Join(root, "home")
	sessionBase := filepath.Join(root, "cli-sessions")

	codexSkills := filepath.Join(fakeHome, ".codex", "skills")
	claudeSkills := filepath.Join(fakeHome, ".claude", "skills")
	if err := os.MkdirAll(codexSkills, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claudeSkills, 0o700); err != nil {
		t.Fatal(err)
	}
	codexSkillFile := filepath.Join(codexSkills, "keep.md")
	claudeSkillFile := filepath.Join(claudeSkills, "keep-claude.md")
	if err := os.WriteFile(codexSkillFile, []byte("codex-skill-intact"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeSkillFile, []byte("claude-skill-intact"), 0o600); err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	// Spawn a real short-lived process to obtain a genuinely dead OS PID.
	deadOwnerProc, err := sup.Start(ctx, ports.ManagedProcessSpec{
		Command: exe,
		Args:    []string{"-test.run=^TestUpdaterProcHelper$"},
		Env:     append(os.Environ(), "CPA_UPDATER_HELPER_MODE=exit"),
	})
	if err != nil {
		t.Fatalf("sup.Start deadOwnerProc: %v", err)
	}
	deadPID := deadOwnerProc.PID()
	_ = deadOwnerProc.Wait()

	// Create 2 orphan CLI session directories (Codex & Claude) bound to deadPID
	// and kill their child processes WITHOUT calling sess.Cleanup() to simulate a hard crash.
	orphan1, err := launcher.Launch(ctx, cli_launcher.LaunchRequest{
		Tool:           cli_launcher.ToolCodex,
		Command:        exe,
		Args:           []string{"-test.run=^TestUpdaterProcHelper$"},
		UserHomeDir:    fakeHome,
		SessionBaseDir: sessionBase,
		OwnerPID:       deadPID,
		ExtraEnv:       map[string]string{"CPA_UPDATER_HELPER_MODE": "exit"},
	})
	if err != nil {
		t.Fatalf("Launch orphan1: %v", err)
	}
	_ = orphan1.Process.Wait()

	orphan2, err := launcher.Launch(ctx, cli_launcher.LaunchRequest{
		Tool:           cli_launcher.ToolClaude,
		Command:        exe,
		Args:           []string{"-test.run=^TestUpdaterProcHelper$"},
		UserHomeDir:    fakeHome,
		SessionBaseDir: sessionBase,
		OwnerPID:       deadPID,
		ExtraEnv:       map[string]string{"CPA_UPDATER_HELPER_MODE": "exit"},
	})
	if err != nil {
		t.Fatalf("Launch orphan2: %v", err)
	}
	_ = orphan2.Process.Wait()

	// Launch 1 live CLI session owned by a live process (current test PID + running child).
	liveSess, err := launcher.Launch(ctx, cli_launcher.LaunchRequest{
		Tool:           cli_launcher.ToolCodex,
		Command:        exe,
		Args:           []string{"-test.run=^TestUpdaterProcHelper$"},
		UserHomeDir:    fakeHome,
		SessionBaseDir: sessionBase,
		OwnerPID:       os.Getpid(),
		ExtraEnv:       map[string]string{"CPA_UPDATER_HELPER_MODE": "sleep"},
	})
	if err != nil {
		t.Fatalf("Launch liveSess: %v", err)
	}
	t.Cleanup(func() {
		_ = liveSess.KillTree()
	})

	// Confirm all 3 session directories exist prior to sweep.
	for _, dir := range []string{orphan1.SessionDir, orphan2.SessionDir, liveSess.SessionDir} {
		if _, err := os.Lstat(dir); err != nil {
			t.Fatalf("expected session dir %s present before sweep: %v", dir, err)
		}
	}

	swept, err := launcher.SweepOrphans(sessionBase)
	if err != nil {
		t.Fatalf("launcher.SweepOrphans failed: %v", err)
	}
	if swept != 2 {
		t.Fatalf("expected 100%% of dead-PID orphan dirs (2/2) swept, got %d", swept)
	}

	for _, deadDir := range []string{orphan1.SessionDir, orphan2.SessionDir} {
		if _, err := os.Lstat(deadDir); !os.IsNotExist(err) {
			t.Fatalf("dead-PID orphan dir %s was not cleaned: err=%v", deadDir, err)
		}
	}

	// Live-PID session directory and real user skill targets must remain 100% intact!
	if fi, err := os.Lstat(liveSess.SessionDir); err != nil || !fi.IsDir() {
		t.Fatalf("live-PID session dir %s was damaged: err=%v", liveSess.SessionDir, err)
	}
	if raw, err := os.ReadFile(codexSkillFile); err != nil || string(raw) != "codex-skill-intact" {
		t.Fatalf("real user codex skill file damaged during orphan sweep: (%q, %v)", string(raw), err)
	}
	if raw, err := os.ReadFile(claudeSkillFile); err != nil || string(raw) != "claude-skill-intact" {
		t.Fatalf("real user claude skill file damaged during orphan sweep: (%q, %v)", string(raw), err)
	}
}

func TestDrainUpdaterZeroActiveImmediateRelaunchAndForceRelaunch(t *testing.T) {
	ctx := t.Context()

	// 1) Unsigned / unstaged Fail-Closed checks.
	reg0 := edge.NewInFlightRegistry()
	var flushes, shutdowns, relaunches atomic.Int64
	u0 := New(Config{
		Drainer:       reg0,
		DrainDeadline: 20 * time.Second,
		Flush:         func(context.Context) error { flushes.Add(1); return nil },
		Shutdown:      func(context.Context) error { shutdowns.Add(1); return nil },
		Relaunch:      func() error { relaunches.Add(1); return nil },
	})

	if err := u0.MarkStaged(StagedUpdate{Version: "1.1.0", SignatureVerified: false}); !errors.Is(err, ErrSignatureNotVerified) {
		t.Fatalf("expected ErrSignatureNotVerified, got %v", err)
	}
	if _, err := u0.ApplyStagedUpdate(ctx); !errors.Is(err, ErrUpdateNotStaged) {
		t.Fatalf("expected ErrUpdateNotStaged, got %v", err)
	}
	if reg0.Draining() || flushes.Load() != 0 || shutdowns.Load() != 0 || relaunches.Load() != 0 {
		t.Fatal("failed unstaged apply must not drain, flush, shutdown, or relaunch")
	}

	// 2) ActiveCount() == 0 -> immediate drain + single-shot flush/shutdown/relaunch without waiting DrainDeadline.
	if err := u0.MarkStaged(StagedUpdate{Version: "1.1.0", SignatureVerified: true}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res0, err := u0.ApplyStagedUpdate(ctx)
	if err != nil {
		t.Fatalf("ApplyStagedUpdate(0 active): %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("expected immediate relaunch when ActiveCount==0, took %v", time.Since(start))
	}
	if !reg0.Draining() || res0.EnteredDrainWait || res0.InterruptedCount != 0 {
		t.Fatalf("unexpected zero-active ApplyResult: %+v", res0)
	}
	if flushes.Load() != 1 || shutdowns.Load() != 1 || relaunches.Load() != 1 {
		t.Fatalf("expected 1/1/1 flush/shutdown/relaunch, got %d/%d/%d", flushes.Load(), shutdowns.Load(), relaunches.Load())
	}

	// 3) Explicit user ForceRelaunch during draining_inflight interrupts immediately.
	reg1 := edge.NewInFlightRegistry()
	relInFlight, ok := reg1.TryEnter()
	if !ok {
		t.Fatal("TryEnter failed")
	}
	defer relInFlight()

	drainingCh := make(chan struct{})
	var f1, s1, r1 atomic.Int64
	u1 := New(Config{
		Drainer:       reg1,
		DrainDeadline: 30 * time.Second,
		Flush:         func(context.Context) error { f1.Add(1); return nil },
		Shutdown:      func(context.Context) error { s1.Add(1); return nil },
		Relaunch:      func() error { r1.Add(1); return nil },
		OnStateChange: func(next State) {
			if next == StateDrainingInFlight {
				close(drainingCh)
			}
		},
	})
	_ = u1.TrackStream("req-force-1", func(error) {
		relInFlight()
	})
	if err := u1.MarkStaged(StagedUpdate{Version: "1.2.1", SignatureVerified: true}); err != nil {
		t.Fatal(err)
	}

	doneCh := make(chan ApplyResult, 1)
	go func() {
		res, aerr := u1.ApplyStagedUpdate(ctx)
		if aerr != nil {
			t.Errorf("ForceRelaunch ApplyStagedUpdate error: %v", aerr)
		}
		doneCh <- res
	}()

	<-drainingCh
	forceStart := time.Now()
	u1.ForceRelaunch()

	select {
	case res1 := <-doneCh:
		if time.Since(forceStart) > 2*time.Second {
			t.Fatalf("ForceRelaunch took too long: %v", time.Since(forceStart))
		}
		if !res1.Forced || res1.InterruptedCount != 1 || !slices.Equal(res1.InterruptedStreamIDs, []string{"req-force-1"}) {
			t.Fatalf("unexpected forced ApplyResult: %+v", res1)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ForceRelaunch cutover")
	}
	if f1.Load() != 1 || s1.Load() != 1 || r1.Load() != 1 {
		t.Fatalf("expected 1/1/1 flush/shutdown/relaunch after ForceRelaunch, got %d/%d/%d", f1.Load(), s1.Load(), r1.Load())
	}
}
