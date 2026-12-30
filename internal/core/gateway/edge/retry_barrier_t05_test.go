package edge_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/gateway/adapter_cpa"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
	"cpa-quota-mygo/internal/platform/cpasdk"

	_ "modernc.org/sqlite"
)

type panicIfDirectRoundTripper struct {
	t *testing.T
}

func (p panicIfDirectRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	p.t.Errorf("chat.Engine bypassed LocalRelay and attempted direct outbound request to %s", req.URL)
	return nil, errors.New("direct_network_forbidden_when_local_relay_ready")
}

func TestT05_FourLayerSingleRetryBudgetAndZeroPostPublishReplay(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()

	telStore, err := telemetry.Open(ctx, tmpDir, telemetry.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	telWriter := telemetry.NewGroupCommitWriter(telStore, telemetry.WriterOptions{})
	defer func() {
		_ = telWriter.Close(ctx)
		_ = telStore.Close()
	}()

	var (
		upstreamHits atomic.Int64
		mode         atomic.Int32 // 1: all 502/429 failures; 2: fail 3 times then succeed on 4th; 3: publish 1st SSE chunk then drop TCP!
		tokenSeenPtr atomic.Pointer[chan struct{}]
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"gpt-5","owned_by":"openai"}]}`)
			return
		}

		hit := upstreamHits.Add(1)
		switch mode.Load() {
		case 1:
			// Alternate 429 and 502 across multiple bad credentials to tempt every layer into retrying.
			if hit%2 == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"message":"rate limit on bad cred"}}`)
			} else {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"upstream bad gateway"}}`)
			}

		case 2:
			if hit < 4 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"transient bad cred"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Recovered on attempt 4\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")

		case 3:
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"First chunk before crash\"}}]}\n\n")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			if chPtr := tokenSeenPtr.Load(); chPtr != nil && *chPtr != nil {
				<-*chPtr
			}
			// Abruptly sever the raw TCP connection mid-SSE without sending [DONE]!
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, hErr := hj.Hijack()
				if hErr == nil && conn != nil {
					_ = conn.Close()
					return
				}
			}
			panic(http.ErrAbortHandler)
		}
	}))
	defer upstream.Close()

	// Layer 4: Real cpasdk.Driver with 8 credentials and inner retries locked to 0.
	creds := make([]cpasdk.CredentialRecord, 8)
	for i := range creds {
		creds[i] = cpasdk.CredentialRecord{
			ID:        fmt.Sprintf("cred-%d", i+1),
			Provider:  "openai",
			AccountID: fmt.Sprintf("acc-%d", i+1),
			BaseURL:   upstream.URL,
			APIKey:    fmt.Sprintf("synthetic-cred-token-%d", i+1),
			Models:    []string{"gpt-5"},
		}
	}

	var credRotation atomic.Uint64
	driver, err := cpasdk.NewDriver(cpasdk.RuntimeConfig{
		Name:            "cpa-t05-driver",
		UpstreamBaseURL: upstream.URL,
		Models:          []string{"gpt-5"},
		RequestRetry:    9, // Must be force-clamped to 0 by NormalizeConfig!
		MaxRetryInterval: 5,
		CredentialLoader: func(context.Context) ([]cpasdk.CredentialRecord, error) {
			return creds, nil
		},
		ExecutorWrapper: func(next cpasdk.OutboundExecutor) cpasdk.OutboundExecutor {
			return cpasdk.OutboundExecutorFunc(func(req *http.Request) (*http.Response, error) {
				idx := credRotation.Add(1) % uint64(len(creds))
				req.Header.Set("Authorization", "Bearer "+creds[idx].APIKey)
				return next.Do(req)
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	if err := driver.ReloadCredentials(ctx); err != nil {
		t.Fatal(err)
	}
	if rr, mri := driver.EffectiveRetryPolicy(); rr != 0 || mri != 0 {
		t.Fatalf("expected cpasdk inner retry policy locked to (0,0), got (%d,%d)", rr, mri)
	}

	// Layer 3: Real adapter_cpa.Adapter
	adapter := adapter_cpa.New(driver, adapter_cpa.Options{})

	// Layer 2: Real Relay Edge Server
	const logicalServerURL = "https://cpa-logical-prod.example.com"
	edgeSrv := edge.NewServer(edge.Config{
		Adapter:               adapter,
		TelemetryStore:        telStore,
		TelemetryWriter:       telWriter,
		DefaultEstimateMicros: 10_000,
	})
	edgeSrv.SetHandledServer(logicalServerURL, true)
	if !edgeSrv.Ready() {
		t.Fatal("expected Relay Edge to be Ready() after self-check, driver readiness, and non-empty models")
	}

	// Layer 1: Real built-in chat.Engine cut over to in-process Relay Edge while preserving logical server_identifier!
	engine := chat.NewEngine(panicIfDirectRoundTripper{t: t})
	engine.SetLocalRelay(edgeSrv)

	logicalSrv, err := domain.NewCPAServer(logicalServerURL)
	if err != nil {
		t.Fatal(err)
	}
	logicalKey, err := domain.NewCPAClientAPIKey("cpa-studio-bound-key-9999")
	if err != nil {
		t.Fatal(err)
	}
	binding, err := engine.Bind(logicalSrv, logicalKey, 1)
	if err != nil {
		t.Fatal(err)
	}

	// Verify logical server_identifier is preserved (NOT overwritten to 127.0.0.1:8317 -> zero false RequiredChange warning!).
	changeCheck := binding.RequiredChange(chat.Request{
		ConversationID: "conv-t05",
		PreviousServer: logicalServerURL,
		Model:          chat.Model{ID: "gpt-5", Owner: "openai"},
		History:        []chat.Turn{{Role: "user", Text: "prior turn"}},
		Prompt:         "follow up",
	})
	if changeCheck != nil {
		t.Fatalf("logical server_identifier was altered; unexpected RequiredChange: %+v", changeCheck)
	}

	models, err := binding.Models(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "gpt-5" {
		t.Fatalf("Models() via LocalRelay failed: models=%+v err=%v", models, err)
	}

	// =========================================================================
	// T05-1a: Continuous 429/502 failures across 8 rotated credentials:
	// Total real upstream HTTP requests across all 4 layers MUST be strictly <= 4!
	// =========================================================================
	mode.Store(1)
	upstreamHits.Store(0)

	failRes := binding.Send(ctx, chat.Request{
		ConversationID: "conv-t05",
		PreviousServer: logicalServerURL,
		Model:          chat.Model{ID: "gpt-5", Owner: "openai"},
		Prompt:         "test single retry budget cap",
	}, nil, nil)

	if failRes.State != "failed" {
		t.Fatalf("expected State=failed when all 4 budget attempts fail, got %q (failure=%v)", failRes.State, failRes.Failure)
	}
	if got := upstreamHits.Load(); got != 4 || got > 4 {
		t.Fatalf("T05 VIOLATION: expected upstream HTTP requests strictly <= 4 (exact 4), got %d!", got)
	}

	// T05-1b: 3 transient failures followed by success on the 4th attempt (within RetryBudget=4).
	mode.Store(2)
	upstreamHits.Store(0)

	recoverRes := binding.Send(ctx, chat.Request{
		ConversationID: "conv-t05",
		PreviousServer: logicalServerURL,
		Model:          chat.Model{ID: "gpt-5", Owner: "openai"},
		Prompt:         "recover on 4th attempt",
	}, nil, nil)

	if recoverRes.State != "completed" || recoverRes.Text != "Recovered on attempt 4" {
		t.Fatalf("expected recovery on 4th attempt, got state=%q text=%q failure=%v",
			recoverRes.State, recoverRes.Text, recoverRes.Failure)
	}
	if got := upstreamHits.Load(); got != 4 {
		t.Fatalf("expected 4 total upstream attempts on 4th-attempt recovery, got %d", got)
	}

	// =========================================================================
	// T05-2a: Mid-SSE TCP drop AFTER first chunk published (barrier.MarkPublished()==true)
	// through full 4-layer chat.Engine -> Relay Edge -> adapter_cpa -> cpasdk.Driver:
	// Cross-account / cross-layer replay count MUST strictly == 0 (total hits == 1),
	// and chat.Engine MUST converge to State == "interrupted"!
	// =========================================================================
	mode.Store(3)
	upstreamHits.Store(0)
	seenCh := make(chan struct{})
	tokenSeenPtr.Store(&seenCh)
	var closedTokenSeen atomic.Bool

	interruptedRes := binding.Send(ctx, chat.Request{
		ConversationID: "conv-t05",
		PreviousServer: logicalServerURL,
		Model:          chat.Model{ID: "gpt-5", Owner: "openai"},
		Prompt:         "stream then sever tcp",
	}, nil, func(snap chat.Snapshot) {
		if strings.Contains(snap.Text, "First chunk before crash") && closedTokenSeen.CompareAndSwap(false, true) {
			close(seenCh)
		}
	})

	if got := upstreamHits.Load(); got != 1 {
		t.Fatalf("T05 REPLAY VIOLATION: expected 1 total upstream hit (0 post-publish replays), got %d!", got)
	}
	if interruptedRes.State != "interrupted" {
		t.Fatalf("expected chat.Engine terminal State=\"interrupted\", got %q (failure=%v)",
			interruptedRes.State, interruptedRes.Failure)
	}
	if interruptedRes.Failure == nil || interruptedRes.Failure.Kind != "streamInterrupted" {
		t.Fatalf("expected Failure.Kind=\"streamInterrupted\", got %+v", interruptedRes.Failure)
	}
	if interruptedRes.Text != "First chunk before crash" {
		t.Fatalf("expected partial streamed text preserved, got %q", interruptedRes.Text)
	}

	// =========================================================================
	// T05-2b: Metered Tier 1 sub-key mid-SSE TCP drop over Relay Edge HTTP:
	// Verify 0 replays, single budget settlement (0 reservation leak), and single
	// telemetry_reservations / telemetry_ledger commit (0 in-flight slot leak)!
	// =========================================================================
	const rawMeteredVK = "cpa_vk_t05_metered_key_secret_9876"
	const meteredVKID = "vk-t05-metered"
	if err := edgeSrv.RegisterVirtualKey(storage.ControlVirtualKey{
		VirtualKeyID:      meteredVKID,
		Scope:             "default",
		KeyHash:           edge.HashVirtualKey(rawMeteredVK),
		PrimaryTier:       string(ports.BillingTier1Metered),
		SpilloverPolicy:   string(ports.SpilloverFailClosed),
		BudgetLimitMicros: 50_000,
		Enabled:           true,
	}, rawMeteredVK); err != nil {
		t.Fatal(err)
	}

	edgeHTTP := httptest.NewServer(edgeSrv)
	defer edgeHTTP.Close()

	upstreamHits.Store(0)
	tokenSeenPtr.Store(nil) // Let upstream drop TCP immediately after flushing first SSE chunk!

	httpReq, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		edgeHTTP.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"metered stream interrupt"}]}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+rawMeteredVK)
	httpReq.Header.Set("X-Request-Id", "req-t05-metered-interrupt")
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(httpReq)
	if err == nil && resp != nil {
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}

	if got := upstreamHits.Load(); got != 1 {
		t.Fatalf("T05 HTTP REPLAY VIOLATION: expected 1 upstream hit (0 replays), got %d!", got)
	}
	if err := telWriter.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	if slots := telWriter.InFlightLedgerSlots(); slots != 0 {
		t.Fatalf("leaked %d telemetry ledger slots after mid-stream interrupt", slots)
	}
	bSnap, ok := edgeSrv.BudgetLedger().Snapshot(meteredVKID)
	if !ok {
		t.Fatal("missing budget snapshot for vk-t05-metered")
	}
	if bSnap.Tier1ReservedMicros != 0 || bSnap.Tier1SpentMicros != 10_000 || bSnap.Tier1RemainingMicros != 40_000 {
		t.Fatalf("budget not settled cleanly once after interrupt: %+v", bSnap)
	}

	usageSum, err := telStore.QueryVirtualKeyUsage(ctx, meteredVKID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if usageSum.SettledCount != 1 || usageSum.SettledActualMicros != 10_000 {
		t.Fatalf("expected 1 settled telemetry reservation of 10,000 micros, got %+v", usageSum)
	}
	traceRec, _, _, err := telStore.GetTrace(ctx, "req-t05-metered-interrupt")
	if err != nil {
		t.Fatal(err)
	}
	if !traceRec.Published || traceRec.Outcome != "interrupted" || traceRec.AttemptCount != 1 {
		t.Fatalf("unexpected trace record after mid-SSE interrupt: %+v", traceRec)
	}
}
