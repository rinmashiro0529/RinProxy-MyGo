package chat

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/gateway/flight_recorder"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
	"cpa-quota-mygo/internal/core/websearch"
)

type controllableClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *controllableClock) NowUTC() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now.UTC()
}

func (c *controllableClock) NewTimer(d time.Duration) ports.Timer {
	return ports.SystemClock{}.NewTimer(d)
}

func (c *controllableClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// testStdAEADCipher implements ports.AEADCipher using Go standard library AES-256-GCM
// so internal/core/chat tests never pull in golang.org/x/crypto or golang.org/x/sys.
type testStdAEADCipher struct {
	mu          sync.Mutex
	gen         uint64
	keys        map[uint64][]byte
	shreddedUp  uint64
	openCalls   atomic.Int64
}

func newTestStdAEADCipher() *testStdAEADCipher {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return &testStdAEADCipher{
		gen:  1,
		keys: map[uint64][]byte{1: k},
	}
}

func (c *testStdAEADCipher) Available() bool { return true }

func (c *testStdAEADCipher) CurrentGeneration() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen, nil
}

func (c *testStdAEADCipher) Seal(aad ports.AEADRecordAAD, plaintext []byte) (uint64, []byte, error) {
	aadBytes, err := aad.CanonicalBytes()
	if err != nil {
		return 0, nil, err
	}
	c.mu.Lock()
	gen := c.gen
	key := append([]byte(nil), c.keys[gen]...)
	c.mu.Unlock()
	defer clear(key)
	if aad.DEKGeneration != gen {
		return gen, nil, nil
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return 0, nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return 0, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	ct := gcm.Seal(nonce, nonce, plaintext, aadBytes)
	return gen, ct, nil
}

func (c *testStdAEADCipher) Open(generation uint64, aad ports.AEADRecordAAD, ciphertext []byte) ([]byte, error) {
	c.openCalls.Add(1)
	aadBytes, err := aad.CanonicalBytes()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if generation <= c.shreddedUp {
		c.mu.Unlock()
		return nil, ports.ErrAEADKeyShredded
	}
	rawKey, ok := c.keys[generation]
	var key []byte
	if ok {
		key = append([]byte(nil), rawKey...)
	}
	c.mu.Unlock()
	if !ok {
		return nil, ports.ErrAEADKeyShredded
	}
	defer clear(key)

	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(ciphertext) < ns {
		return nil, errors.New("short_ciphertext")
	}
	return gcm.Open(nil, ciphertext[:ns], ciphertext[ns:], aadBytes)
}

func (c *testStdAEADCipher) RotateAndDestroyOldKey(upToGeneration uint64) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for g, k := range c.keys {
		if g <= upToGeneration {
			clear(k)
			delete(c.keys, g)
		}
	}
	if upToGeneration > c.shreddedUp {
		c.shreddedUp = upToGeneration
	}
	if c.gen <= upToGeneration {
		c.gen = upToGeneration + 1
	}
	fresh := make([]byte, 32)
	_, _ = rand.Read(fresh)
	c.keys[c.gen] = fresh
	return c.gen, nil
}

func TestT16bRealFlightRecorderToForkFromTraceFullMatrixAndZeroToolAutoExec(t *testing.T) {
	ctx := t.Context()
	clock := &controllableClock{now: time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)}

	chatStore, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer chatStore.Close()

	telStore, err := telemetry.Open(ctx, t.TempDir(), telemetry.StoreOptions{Now: clock.NowUTC})
	if err != nil {
		t.Fatal(err)
	}
	defer telStore.Close()

	aead := newTestStdAEADCipher()
	recorder, err := flight_recorder.New(ctx, flight_recorder.Config{
		Persistence: flight_recorder.NewTelemetryPersistence(telStore),
		Cipher:      aead,
		Clock:       clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer recorder.Close()

	// Trap ANY accidental outbound inference or tool/websearch execution during ForkFromTrace!
	var toolOrInferenceExecCount atomic.Int64
	trapTransport := trip(func(r *http.Request) (*http.Response, error) {
		toolOrInferenceExecCount.Add(1)
		return nil, errors.New("FORBIDDEN_AUTO_EXECUTION_TRAP")
	})

	eng := NewEngine(trapTransport)
	o := NewOrchestrator(chatStore, nil, eng, nil, trapTransport, func(time.Duration) (<-chan time.Time, func()) {
		return make(chan time.Time), func() {}
	})
	defer o.Close()
	o.SetWebSearchRouter(websearch.NewRouter(websearch.DefaultRegistry(), nil, trapTransport, nil, nil, clock.NowUTC))
	o.SetTraceReplaySource(NewTelemetryTraceSource(telStore, aead, clock, func(_ context.Context, nodeID string) (bool, bool) {
		if nodeID == "local" {
			return false, true
		}
		return true, true
	}))

	// -------------------------------------------------------------------------
	// Case 1: Complete, unexpired local AEAD record with historical tool calls,
	// previous_response_id, and encrypted_content.
	// -------------------------------------------------------------------------
	completeReq := `{
		"model": "gpt-5",
		"previous_response_id": "resp_prev_99",
		"reasoning": {"effort": "high"},
		"instructions": "Be concise.",
		"input": [
			{"role": "user", "content": "Check service health and summarize."},
			{"type": "reasoning", "encrypted_content": "enc_sig_blob_abc"},
			{"type": "function_call", "call_id": "call_priv_mcp_1", "name": "private_mcp_deploy", "arguments": "{\"env\":\"prod\"}"},
			{"type": "function_call_output", "call_id": "call_priv_mcp_1", "output": "{\"ok\":true}"},
			{"role": "user", "content": "Now write the report."}
		]
	}`
	completeResp := `{"choices":[{"message":{"content":"All healthy.","reasoning_content":"verified status"}}]}`
	enq1 := recorder.Enqueue(flight_recorder.CaptureEvent{
		RequestID:    "trace-complete-local",
		VirtualKeyID: "studio-internal",
		Protocol:     ports.ProtocolOpenAIResponses,
		Model:        "gpt-5",
		StatusCode:   200,
		RequestBody:  []byte(completeReq),
		ResponseBody: []byte(completeResp),
	})
	if !enq1.Accepted || enq1.PayloadTruncated {
		t.Fatalf("expected clean capture for complete record: %+v", enq1)
	}
	if err := recorder.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	elig1, err := o.InspectForkEligibility(ctx, "trace-complete-local", "local")
	if err != nil {
		t.Fatal(err)
	}
	if !elig1.ExactWireAvailable || !elig1.NormalizedArenaAvailable || !elig1.BlankPrefillAvailable {
		t.Fatalf("expected all 3 fork modes available for complete local record: %+v", elig1)
	}
	if !slicesContainsAll(elig1.RemovedFeatures, "previous_response_id", "encrypted_reasoning") {
		t.Fatalf("expected removedFeatures to list previous_response_id & encrypted_reasoning, got %+v", elig1.RemovedFeatures)
	}
	if len(elig1.HistoricalTools) != 1 || elig1.HistoricalTools[0].Name != "private_mcp_deploy" ||
		!elig1.HistoricalTools[0].Frozen || !elig1.HistoricalTools[0].ReadOnly {
		t.Fatalf("expected frozen historical tool projection, got %+v", elig1.HistoricalTools)
	}

	forkExact, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:      "trace-complete-local",
		SourceNodeID: "local",
		Mode:         ForkModeExactWire,
	})
	if err != nil {
		t.Fatal(err)
	}
	if forkExact.AutoExecutedToolCount != 0 || toolOrInferenceExecCount.Load() != 0 {
		t.Fatalf("IRON LAW VIOLATION: historical tool auto-executed! res=%+v trap=%d", forkExact, toolOrInferenceExecCount.Load())
	}
	if len(forkExact.FrozenTools) != 1 || !forkExact.FrozenTools[0].Frozen || !forkExact.FrozenTools[0].ReadOnly {
		t.Fatalf("expected frozen tool in forked conversation: %+v", forkExact.FrozenTools)
	}
	_, forkedMsgs, err := chatStore.Read(ctx, forkExact.ConversationID)
	if err != nil || len(forkedMsgs) == 0 {
		t.Fatalf("failed reading forked conversation: %v", err)
	}
	foundFrozenStep := false
	for _, m := range forkedMsgs {
		for _, st := range m.ToolSteps {
			if st.Kind == "frozen_tool" && ToolStepStatus(st) == "frozen" {
				foundFrozenStep = true
			}
		}
	}
	if !foundFrozenStep {
		t.Fatalf("expected persisted frozen_tool step in forked transcript: %+v", forkedMsgs)
	}

	forkNorm, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:      "trace-complete-local",
		SourceNodeID: "local",
		Mode:         ForkModeNormalizedArena,
		TargetModel:  "claude-sonnet-4-6",
	})
	if err != nil || forkNorm.ModelID != "claude-sonnet-4-6" || len(forkNorm.RemovedFeatures) != 2 || toolOrInferenceExecCount.Load() != 0 {
		t.Fatalf("NormalizedArena fork failed: res=%+v err=%v trap=%d", forkNorm, err, toolOrInferenceExecCount.Load())
	}

	// -------------------------------------------------------------------------
	// Case 2: Signed locked mid-tool-continuation record (Anthropic thinking signature
	// + redacted_thinking + trailing tool_result turn without trailing user prompt).
	// -------------------------------------------------------------------------
	lockedReq := `{
		"model": "claude-sonnet-4-6",
		"output_config": {"effort": "high"},
		"messages": [
			{"role": "user", "content": "Investigate latency spike."},
			{"role": "assistant", "content": [
				{"type": "thinking", "thinking": "checking metrics", "signature": "sig_anthropic_locked_1"},
				{"type": "redacted_thinking", "data": "redacted_blob"},
				{"type": "tool_use", "id": "tu_1", "name": "query_metrics", "input": {"window": "5m"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "tu_1", "content": "p99=412ms", "is_error": false}
			]}
		]
	}`
	recorder.Enqueue(flight_recorder.CaptureEvent{
		RequestID:    "trace-locked-midtool",
		VirtualKeyID: "studio-internal",
		Protocol:     ports.ProtocolAnthropic,
		Model:        "claude-sonnet-4-6",
		StatusCode:   200,
		RequestBody:  []byte(lockedReq),
	})
	if err := recorder.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	eligLocked, err := o.InspectForkEligibility(ctx, "trace-locked-midtool", "local")
	if err != nil {
		t.Fatal(err)
	}
	if !eligLocked.ExactWireAvailable || !eligLocked.NormalizedArenaAvailable ||
		!eligLocked.RequiresCleanUserTurnBoundary || eligLocked.CleanForkTurnIndex != 0 {
		t.Fatalf("expected requiresCleanUserTurnBoundary=true at turn 0, got %+v", eligLocked)
	}
	wantRemoved := []string{"thinking_signature", "redacted_thinking"}
	if !reflect.DeepEqual(eligLocked.RemovedFeatures, wantRemoved) {
		t.Fatalf("expected removedFeatures=%v, got %v", wantRemoved, eligLocked.RemovedFeatures)
	}
	// NormalizedArena without UseCleanUserTurnBoundary MUST reject mid-locked-turn fork.
	if _, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:                  "trace-locked-midtool",
		SourceNodeID:             "local",
		Mode:                     ForkModeNormalizedArena,
		UseCleanUserTurnBoundary: false,
	}); !errors.Is(err, ErrCleanTurnBoundaryRequired) {
		t.Fatalf("expected ErrCleanTurnBoundaryRequired, got %v", err)
	}
	// With UseCleanUserTurnBoundary=true, forks cleanly from user turn 0 with 0 tool auto-exec!
	forkCleanBoundary, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:                  "trace-locked-midtool",
		SourceNodeID:             "local",
		Mode:                     ForkModeNormalizedArena,
		TargetModel:              "gpt-5",
		UseCleanUserTurnBoundary: true,
	})
	if err != nil || !forkCleanBoundary.ForkedAtCleanUserTurnBoundary || toolOrInferenceExecCount.Load() != 0 {
		t.Fatalf("clean boundary fork failed: res=%+v err=%v", forkCleanBoundary, err)
	}
	_, cleanMsgs, err := chatStore.Read(ctx, forkCleanBoundary.ConversationID)
	if err != nil || len(cleanMsgs) != 1 || cleanMsgs[0].Role != "user" || cleanMsgs[0].DisplayText != "Investigate latency spike." {
		t.Fatalf("expected forked conversation rewound to clean user turn 0, got %+v (err=%v)", cleanMsgs, err)
	}

	// -------------------------------------------------------------------------
	// Case 3: Single record > 2 MiB truncated (payload_truncated == true).
	// -------------------------------------------------------------------------
	hugePrompt := strings.Repeat("A", flight_recorder.MaxRecordPlaintextBytes+256*1024)
	enqTrunc := recorder.Enqueue(flight_recorder.CaptureEvent{
		RequestID:    "trace-truncated-2mib",
		VirtualKeyID: "studio-internal",
		Protocol:     ports.ProtocolOpenAIChat,
		Model:        "gpt-5",
		StatusCode:   200,
		RequestBody:  []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"` + hugePrompt + `"}]}`),
	})
	if !enqTrunc.Accepted || !enqTrunc.PayloadTruncated {
		t.Fatalf("expected truncated capture for >2 MiB payload: %+v", enqTrunc)
	}
	if err := recorder.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	eligTrunc, err := o.InspectForkEligibility(ctx, "trace-truncated-2mib", "local")
	if err != nil {
		t.Fatal(err)
	}
	if eligTrunc.ExactWireAvailable || eligTrunc.NormalizedArenaAvailable || !eligTrunc.BlankPrefillAvailable ||
		eligTrunc.UnavailableCode != "payload_truncated" || eligTrunc.UnavailableReason == "" {
		t.Fatalf("expected ExactWire forbidden for >2 MiB truncated record, got %+v", eligTrunc)
	}
	if _, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:      "trace-truncated-2mib",
		SourceNodeID: "local",
		Mode:         ForkModeExactWire,
	}); !errors.Is(err, ErrForkModeForbidden) {
		t.Fatalf("expected ErrForkModeForbidden for ExactWire on truncated trace, got %v", err)
	}
	blankTrunc, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:      "trace-truncated-2mib",
		SourceNodeID: "local",
		Mode:         ForkModeBlankPrefill,
	})
	if err != nil || blankTrunc.Mode != ForkModeBlankPrefill || blankTrunc.ModelID != "gpt-5" {
		t.Fatalf("expected BlankPrefill allowed on truncated record: res=%+v err=%v", blankTrunc, err)
	}

	// -------------------------------------------------------------------------
	// Case 4: Remote Metadata-Only node (0 calls to AEAD decryption / body read!).
	// -------------------------------------------------------------------------
	opensBeforeRemote := aead.openCalls.Load()
	eligRemote, err := o.InspectForkEligibility(ctx, "trace-complete-local", "remote-tokyo-prod")
	if err != nil {
		t.Fatal(err)
	}
	if aead.openCalls.Load() != opensBeforeRemote {
		t.Fatalf("METADATA-ONLY VIOLATION: remote inspection invoked local/body decrypt %d times",
			aead.openCalls.Load()-opensBeforeRemote)
	}
	if eligRemote.ExactWireAvailable || eligRemote.NormalizedArenaAvailable || !eligRemote.BlankPrefillAvailable ||
		eligRemote.UnavailableCode != "remote_metadata_only" {
		t.Fatalf("expected ExactWire forbidden on remote Metadata-Only node, got %+v", eligRemote)
	}
	if _, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:      "trace-complete-local",
		SourceNodeID: "remote-tokyo-prod",
		Mode:         ForkModeExactWire,
	}); !errors.Is(err, ErrForkModeForbidden) {
		t.Fatalf("expected ExactWire forbidden on remote trace, got %v", err)
	}
	if aead.openCalls.Load() != opensBeforeRemote {
		t.Fatal("remote ForkFromTrace touched encrypted payload body")
	}

	// -------------------------------------------------------------------------
	// Case 5: CryptoShred-destroyed record -> ExactWire strictly forbidden!
	// -------------------------------------------------------------------------
	if err := recorder.CryptoShred(ctx); err != nil {
		t.Fatal(err)
	}
	eligShred, err := o.InspectForkEligibility(ctx, "trace-complete-local", "local")
	if err != nil {
		t.Fatal(err)
	}
	if eligShred.ExactWireAvailable || eligShred.NormalizedArenaAvailable || !eligShred.BlankPrefillAvailable ||
		eligShred.UnavailableCode != "crypto_shredded" {
		t.Fatalf("expected crypto_shredded unavailability after CryptoShred, got %+v", eligShred)
	}
	if _, err := o.ForkFromTrace(ctx, ForkFromTraceRequest{
		TraceID:      "trace-complete-local",
		SourceNodeID: "local",
		Mode:         ForkModeExactWire,
	}); !errors.Is(err, ErrForkModeForbidden) {
		t.Fatalf("expected ErrForkModeForbidden after CryptoShred, got %v", err)
	}

	// -------------------------------------------------------------------------
	// Case 6: Post-shred fresh record that then exceeds 24h retention TTL -> evicted!
	// -------------------------------------------------------------------------
	recorder.Enqueue(flight_recorder.CaptureEvent{
		RequestID:    "trace-ttl-expiry",
		VirtualKeyID: "studio-internal",
		Protocol:     ports.ProtocolOpenAIChat,
		Model:        "gpt-4o",
		StatusCode:   200,
		RequestBody:  []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"ephemeral"}]}`),
	})
	if err := recorder.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	clock.Advance(25 * time.Hour)
	eligExpired, err := o.InspectForkEligibility(ctx, "trace-ttl-expiry", "local")
	if err != nil {
		t.Fatal(err)
	}
	if eligExpired.ExactWireAvailable || eligExpired.UnavailableCode != "record_evicted" {
		t.Fatalf("expected record_evicted after 25h virtual clock, got %+v", eligExpired)
	}

	if toolOrInferenceExecCount.Load() != 0 {
		t.Fatalf("expected 0 tool/inference executions across entire T16b suite, got %d", toolOrInferenceExecCount.Load())
	}
}

func slicesContainsAll(got []string, want ...string) bool {
	for _, w := range want {
		found := false
		for _, g := range got {
			if g == w {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
