package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/gateway/adapter_cpa"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"

	_ "modernc.org/sqlite"
)

type stubDriver struct {
	ready     atomic.Bool
	models    []string
	dials     atomic.Int64
	executeFn func(ctx context.Context, req ports.GatewayExecuteRequest, budget *ports.RetryBudget, barrier *ports.PublishBarrier) (ports.GatewayExecuteResponse, error)
}

func newStubDriver(models ...string) *stubDriver {
	d := &stubDriver{models: models}
	d.ready.Store(true)
	return d
}

func (d *stubDriver) Name() string { return "stub-driver" }
func (d *stubDriver) Ready() bool  { return d.ready.Load() }
func (d *stubDriver) Models(context.Context) ([]string, error) {
	if !d.ready.Load() {
		return nil, ports.ErrDriverNotReady
	}
	return append([]string(nil), d.models...), nil
}
func (d *stubDriver) ReloadCredentials(context.Context) error { return nil }
func (d *stubDriver) Close() error                            { return nil }
func (d *stubDriver) Execute(ctx context.Context, req ports.GatewayExecuteRequest, b *ports.RetryBudget, bar *ports.PublishBarrier) (ports.GatewayExecuteResponse, error) {
	if b != nil {
		if _, ok := b.TryAcquireAttempt(); !ok {
			return ports.GatewayExecuteResponse{}, ports.ErrRetryBudgetExhausted
		}
	}
	d.dials.Add(1)
	if d.executeFn != nil {
		return d.executeFn(ctx, req, b, bar)
	}
	body := `{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"ok"}}]}`
	return ports.GatewayExecuteResponse{
		StatusCode: http.StatusOK,
		Headers:    http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		AttemptNo:  1,
		ProviderID: "openai",
		AccountID:  "acc-1",
	}, nil
}

func TestEdgeSecurityBoundaryAndHealthReadiness(t *testing.T) {
	drv := newStubDriver() // empty model list initially -> Ready() MUST be false!
	adp := adapter_cpa.New(drv, adapter_cpa.Options{})
	srv := NewServer(Config{Adapter: adp})

	// 1) DNS Rebinding & cross-site browser boundary checks (403 Forbidden).
	badRequests := []struct {
		name   string
		host   string
		origin string
		sfs    string
	}{
		{"dns_rebind_host", "evil.attacker.invalid:8317", "", ""},
		{"lan_ip_host", "192.168.1.50:8317", "", ""},
		{"wildcard_host", "0.0.0.0:8317", "", ""},
		{"cross_origin", "127.0.0.1:8317", "https://evil.example", ""},
		{"null_origin", "127.0.0.1:8317", "null", ""},
		{"sec_fetch_cross_site", "127.0.0.1:8317", "", "cross-site"},
	}

	for _, tc := range badRequests {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8317/health", nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.sfs != "" {
			req.Header.Set("Sec-Fetch-Site", tc.sfs)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("case %s: expected 403 Forbidden, got %d", tc.name, rec.Code)
		}
	}

	// 2) Loopback hosts (127.0.0.1, [::1], localhost) succeed; empty models -> ready == false!
	for _, goodHost := range []string{"127.0.0.1:8317", "[::1]:8317", "localhost:8317", "127.0.0.1"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8317/health", nil)
		req.Host = goodHost
		req.Header.Set("Origin", "http://localhost:5173")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("host %s: expected 200 OK, got %d", goodHost, rec.Code)
		}
		var h HealthReport
		if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
			t.Fatal(err)
		}
		if h.Ready {
			t.Fatalf("expected ready=false when model catalog is empty: %+v", h)
		}
	}

	// Populate model catalog -> ready transitions to true!
	drv.models = []string{"gpt-5", "claude-sonnet-4-5"}
	srv.InvalidateModelCache()
	if !srv.Ready() {
		t.Fatal("expected srv.Ready()==true once adapter is ready and model catalog is non-empty")
	}
}

func TestEdgeInFlightDrainScopedPipelineAndDegradedLedgerFailClosed(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()

	telStore, err := telemetry.Open(ctx, tmpDir, telemetry.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	telWriter := telemetry.NewGroupCommitWriter(telStore, telemetry.WriterOptions{
		LedgerCapacity: 2, // Small capacity to test 503 telemetry_backpressure!
	})
	defer func() {
		_ = telWriter.Close(ctx)
		_ = telStore.Close()
	}()

	streamEntered := make(chan struct{})
	releaseStream := make(chan struct{})

	drv := newStubDriver("gpt-5", "claude-sonnet-4-5")
	drv.executeFn = func(_ context.Context, req ports.GatewayExecuteRequest, _ *ports.RetryBudget, _ *ports.PublishBarrier) (ports.GatewayExecuteResponse, error) {
		if req.Path == "/v1/responses" {
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write([]byte("data: {\"type\":\"response.created\"}\n\n"))
				close(streamEntered)
				<-releaseStream
				_, _ = pw.Write([]byte("data: [DONE]\n\n"))
				_ = pw.Close()
			}()
			return ports.GatewayExecuteResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"text/event-stream"}},
				Body:       pr,
				AttemptNo:  1,
			}, nil
		}
		return ports.GatewayExecuteResponse{
			StatusCode: http.StatusOK,
			Headers:    http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			AttemptNo:  1,
		}, nil
	}

	adp := adapter_cpa.New(drv, adapter_cpa.Options{
		TargetProtocol: func(model string) ports.WireProtocol {
			if model == "claude-sonnet-4-5" {
				return ports.ProtocolAnthropic
			}
			return ""
		},
	})
	srv := NewServer(Config{
		Adapter:               adp,
		TelemetryStore:        telStore,
		TelemetryWriter:       telWriter,
		DefaultEstimateMicros: 5_000,
	})

	rawTier0Key := "cpa_vk_tier0_test_secret_123456"
	if err := srv.RegisterVirtualKey(storage.ControlVirtualKey{
		VirtualKeyID:    "vk-tier0",
		Scope:           "codex",
		KeyHash:         HashVirtualKey(rawTier0Key),
		PrimaryTier:     string(ports.BillingTier0Subscription),
		SpilloverPolicy: string(ports.SpilloverFailClosed),
		Enabled:         true,
	}, rawTier0Key); err != nil {
		t.Fatal(err)
	}

	rawTier1Key := "cpa_vk_tier1_metered_secret_7890"
	if err := srv.RegisterVirtualKey(storage.ControlVirtualKey{
		VirtualKeyID:      "vk-tier1",
		Scope:             "default",
		KeyHash:           HashVirtualKey(rawTier1Key),
		PrimaryTier:       string(ports.BillingTier1Metered),
		SpilloverPolicy:   string(ports.SpilloverFailClosed),
		BudgetLimitMicros: 5_000, // Exact budget for 1 request; 2nd must get 402!
		Enabled:           true,
	}, rawTier1Key); err != nil {
		t.Fatal(err)
	}

	// 1) Scoped route mismatch (vk-tier0 scoped to "codex", hitting "claude" scope -> 403).
	badScopeReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8317/s/claude/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`))
	badScopeReq.Host = "127.0.0.1:8317"
	badScopeReq.Header.Set("Authorization", "Bearer "+rawTier0Key)
	badScopeRec := httptest.NewRecorder()
	srv.ServeHTTP(badScopeRec, badScopeReq)
	if badScopeRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on scope mismatch, got %d", badScopeRec.Code)
	}

	// 2) Heterogeneous conversion with LockedContinuation -> 422 before dialing upstream!
	dialsBefore := drv.dials.Load()
	hetLockedBody := `{"model":"claude-sonnet-4-5","previous_response_id":"resp_locked_1","input":"continue"}`
	hetReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8317/s/codex/v1/responses", strings.NewReader(hetLockedBody))
	hetReq.Host = "127.0.0.1:8317"
	hetReq.Header.Set("Authorization", "Bearer "+rawTier0Key)
	hetRec := httptest.NewRecorder()
	srv.ServeHTTP(hetRec, hetReq)
	if hetRec.Code != http.StatusUnprocessableEntity || drv.dials.Load() != dialsBefore {
		t.Fatalf("expected 422 and 0 upstream dials on LockedContinuation heterogeneous request, got code=%d dialsDelta=%d",
			hetRec.Code, drv.dials.Load()-dialsBefore)
	}

	// 3) Metered Tier 1 budget enforcement: 1st succeeds (5,000 micros), 2nd rejected with 402!
	t1Req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8317/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","messages":[{"role":"user","content":"1"}]}`))
	t1Req1.Host = "127.0.0.1:8317"
	t1Req1.Header.Set("Authorization", "Bearer "+rawTier1Key)
	t1Rec1 := httptest.NewRecorder()
	srv.ServeHTTP(t1Rec1, t1Req1)
	if t1Rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on 1st Tier 1 request, got %d: %s", t1Rec1.Code, t1Rec1.Body.String())
	}

	t1Req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8317/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","messages":[{"role":"user","content":"2"}]}`))
	t1Req2.Host = "127.0.0.1:8317"
	t1Req2.Header.Set("Authorization", "Bearer "+rawTier1Key)
	t1Rec2 := httptest.NewRecorder()
	srv.ServeHTTP(t1Rec2, t1Req2)
	if t1Rec2.Code != http.StatusPaymentRequired {
		t.Fatalf("expected 402 on exhausted Tier 1 budget, got %d", t1Rec2.Code)
	}

	// 4) InFlightRegistry drain: start a live stream, call BeginDrain(), assert new requests get 503 + Retry-After: 2 while active stream completes!
	liveDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8317/s/codex/v1/responses", strings.NewReader(`{"model":"gpt-5","stream":true,"input":"hello"}`))
		req.Host = "127.0.0.1:8317"
		req.Header.Set("Authorization", "Bearer "+rawTier0Key)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		liveDone <- rec.Code
	}()

	<-streamEntered
	if srv.InFlight().ActiveCount() != 1 {
		t.Fatalf("expected ActiveCount==1, got %d", srv.InFlight().ActiveCount())
	}

	srv.InFlight().BeginDrain()

	// New arrival during drain MUST get 503 + Retry-After: 2.
	drainProbe := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8317/s/codex/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","messages":[{"role":"user","content":"late"}]}`))
	drainProbe.Host = "127.0.0.1:8317"
	drainProbe.Header.Set("Authorization", "Bearer "+rawTier0Key)
	drainRec := httptest.NewRecorder()
	srv.ServeHTTP(drainRec, drainProbe)
	if drainRec.Code != http.StatusServiceUnavailable || drainRec.Header().Get("Retry-After") != "2" {
		t.Fatalf("expected 503 with Retry-After: 2 during drain, got code=%d retry-after=%q",
			drainRec.Code, drainRec.Header().Get("Retry-After"))
	}

	// Unblock active stream and verify Drain(ctx) completes cleanly with 200 OK for the active stream!
	close(releaseStream)
	drainCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := srv.InFlight().Drain(drainCtx); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	if code := <-liveDone; code != http.StatusOK {
		t.Fatalf("active stream interrupted during drain: status %d", code)
	}

	// 5) Degraded / missing telemetry.db after sentinel initialization -> Tier 1 metered key MUST fail-closed with 503 ledger_unavailable!
	degradedDir := t.TempDir()
	initTel, err := telemetry.Open(ctx, degradedDir, telemetry.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = initTel.Close()
	if err := os.Remove(filepath.Join(degradedDir, "telemetry.db")); err != nil {
		t.Fatal(err)
	}
	degradedStore, err := telemetry.Open(ctx, degradedDir, telemetry.StoreOptions{})
	if err != nil || !degradedStore.LedgerCorruptOrMissing() {
		t.Fatalf("expected degraded telemetry store, err=%v", err)
	}
	defer degradedStore.Close()

	degradedSrv := NewServer(Config{
		Adapter:        adp,
		TelemetryStore: degradedStore,
	})
	_ = degradedSrv.RegisterVirtualKey(storage.ControlVirtualKey{
		VirtualKeyID:      "vk-metered-degraded",
		KeyHash:           HashVirtualKey(rawTier1Key),
		PrimaryTier:       string(ports.BillingTier1Metered),
		BudgetLimitMicros: 50_000,
		Enabled:           true,
	}, rawTier1Key)

	if degradedSrv.Ready() {
		t.Fatal("expected Ready()==false when telemetry store has LedgerCorruptOrMissing")
	}

	degReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8317/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","messages":[{"role":"user","content":"blocked"}]}`))
	degReq.Host = "127.0.0.1:8317"
	degReq.Header.Set("Authorization", "Bearer "+rawTier1Key)
	degRec := httptest.NewRecorder()
	degradedSrv.ServeHTTP(degRec, degReq)
	if degRec.Code != http.StatusServiceUnavailable || !bytes.Contains(degRec.Body.Bytes(), []byte("ledger_unavailable")) {
		t.Fatalf("expected 503 ledger_unavailable on degraded ledger, got %d: %s", degRec.Code, degRec.Body.String())
	}
}

func TestEdgeTryStartOrObserveCoexistence(t *testing.T) {
	// Occupy an ephemeral loopback TCP port to simulate an already-running --gateway process.
	occupier, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupier.Close()
	addr := occupier.Addr().String()

	srv := NewServer(Config{ListenAddr: addr})
	listening, startErr := srv.TryStartOrObserve(addr)
	if listening || startErr == nil {
		t.Fatalf("expected TryStartOrObserve to detect occupied port %s, got listening=%v err=%v", addr, listening, startErr)
	}
	if srv.Mode() != "observer_only" {
		t.Fatalf("expected mode=observer_only, got %q", srv.Mode())
	}
}
