package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/ports"
)

type blockedSlowStore struct {
	mu   sync.Mutex
	hits atomic.Int64
}

func (s *blockedSlowStore) LoadServers(ctx context.Context) ([]ports.MCPServerConfig, error) {
	s.hits.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *blockedSlowStore) SaveServers(ctx context.Context, _ []ports.MCPServerConfig) error {
	s.hits.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

type zeroAllocResponseRecorder struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func newZeroAllocRecorder() *zeroAllocResponseRecorder {
	return &zeroAllocResponseRecorder{
		header: make(http.Header, 2),
	}
}

func (r *zeroAllocResponseRecorder) Reset() {
	clear(r.header)
	r.status = 0
	r.buf.Reset()
}

func (r *zeroAllocResponseRecorder) Header() http.Header  { return r.header }
func (r *zeroAllocResponseRecorder) WriteHeader(code int) { r.status = code }
func (r *zeroAllocResponseRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.buf.Write(p)
}

func TestT18HeadlessMCPFastRejectUnderSQLiteLockBlockedDNSAndNoGUI(t *testing.T) {
	// 1. Simulate SQLite exclusive write-lock contention: store holds mutex for the entire test.
	slowSQLite := &blockedSlowStore{}
	slowSQLite.mu.Lock()
	defer slowSQLite.mu.Unlock()

	// 2. Simulate blocked DNS resolver inside netguard.Guard.
	var dnsHits atomic.Int64
	blockedGuard := netguard.NewGuard()
	blockedGuard.Lookup = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		dnsHits.Add(1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return nil, context.DeadlineExceeded
		}
	}

	// 3. Headless context (zero GUI / zero NativeConfirmInput) + write tool upstream tracking calls.
	var upstreamWriteExecHits atomic.Int64
	hub := NewHub(HubConfig{
		ConfigStore: slowSQLite,
		Guard:       blockedGuard,
	})
	defer hub.Close()

	writeUpstream := &mockWriteUpstream{
		id: "fs",
		execFn: func(_ context.Context, _ string, _ json.RawMessage) (CallToolResult, error) {
			upstreamWriteExecHits.Add(1)
			return TextToolResult("wrote_file", false), nil
		},
	}
	if err := hub.RegisterCustomUpstream(context.Background(), ports.MCPServerConfig{
		ServerID: "fs",
		Name:     "Filesystem",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
	}, writeUpstream); err != nil {
		t.Fatalf("RegisterCustomUpstream: %v", err)
	}

	headlessCaller := ports.MCPCaller{
		VirtualKeyID: "vk-external-cli",
		Scope:        "codex",
		IsStudio:     false,
	}

	// 4. Verify gate check itself performs 0 heap allocations.
	nowNano := time.Now().UTC().UnixNano()
	gateAllocs := testing.AllocsPerRun(1000, func() {
		if hub.Gate().TryAuthorizeWrite("vk-external-cli", "exec_mutation", nowNano) {
			t.Fatal("unexpected write authorization without lease")
		}
		if hub.Gate().CanViewWriteTool("vk-external-cli", "exec_mutation", nowNano) {
			t.Fatal("unexpected write visibility without lease")
		}
	})
	if gateAllocs != 0 {
		t.Fatalf("expected 0 allocs/op on SubKeyMCPGate fast-reject check, got %.2f", gateAllocs)
	}

	// 5. Verify tools/list hides SafetyWriteExec ("exec_mutation") while keeping SafetyReadSafe ("web_search", "web_fetch").
	rec := newZeroAllocRecorder()
	listBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	listReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:8317/mcp", bytes.NewReader(listBody))
	hub.ServeMCPHTTP(rec, listReq, headlessCaller)
	if rec.status != http.StatusOK {
		t.Fatalf("tools/list status=%d", rec.status)
	}
	var listResp struct {
		Result ToolsListResult `json:"result"`
		Error  *ErrorObject    `json:"error"`
	}
	if err := json.Unmarshal(rec.buf.Bytes(), &listResp); err != nil || listResp.Error != nil {
		t.Fatalf("tools/list decode err=%v rpcErr=%+v", err, listResp.Error)
	}
	for _, tool := range listResp.Result.Tools {
		if tool.Name == "exec_mutation" {
			t.Fatal("SafetyWriteExec tool exec_mutation MUST be hidden from unleased headless sub-key in tools/list")
		}
	}
	if len(listResp.Result.Tools) < 2 {
		t.Fatalf("expected builtin read-safe web_search/web_fetch tools in tools/list, got %+v", listResp.Result.Tools)
	}

	// 6. Measure 2,000 unauthorized tools/call attempts under simultaneous SQLite lock + blocked DNS + headless UI:
	//    Assert 100% "Do NOT retry" JSON-RPC error, 0 slow-dependency hits, and p99 < 50 µs!
	callPayload := []byte(`{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":"exec_mutation","arguments":{"path":"/etc/hosts"}}}`)
	bodyReader := bytes.NewReader(callPayload)
	baseReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:8317/mcp", bodyReader)

	// Warmup pools & instruction cache.
	for i := 0; i < 250; i++ {
		rec.Reset()
		bodyReader.Reset(callPayload)
		hub.ServeMCPHTTP(rec, baseReq, headlessCaller)
	}

	var firstErrResp Response
	if err := json.Unmarshal(rec.buf.Bytes(), &firstErrResp); err != nil {
		t.Fatalf("invalid JSON-RPC fast-reject response: %v (%s)", err, rec.buf.String())
	}
	if firstErrResp.Error == nil || !strings.Contains(firstErrResp.Error.Message, "Do NOT retry") {
		t.Fatalf("expected standard MCP JSON-RPC error containing 'Do NOT retry', got %+v", firstErrResp)
	}

	// Measure 200 micro-batches x 32 requests (6,400 requests) so Windows InterruptTime
	// tick granularity (~0.5ms) does not alias single-call 1.5µs measurements while any real
	// stall (>1.6ms) still trips p99 >= 50µs deterministically.
	const batchCount = 200
	const batchSize = 32
	latencies := make([]time.Duration, batchCount)
	runtime.GC()

	totalStart := time.Now()
	for b := 0; b < batchCount; b++ {
		t0 := time.Now()
		for j := 0; j < batchSize; j++ {
			rec.Reset()
			bodyReader.Reset(callPayload)
			hub.ServeMCPHTTP(rec, baseReq, headlessCaller)
			if rec.status != http.StatusOK || !bytes.Contains(rec.buf.Bytes(), []byte("Do NOT retry")) {
				t.Fatalf("batch %d req %d unexpected response (%d): %s", b, j, rec.status, rec.buf.String())
			}
		}
		latencies[b] = time.Since(t0) / batchSize
	}
	avgLatency := time.Since(totalStart) / (batchCount * batchSize)

	if got := slowSQLite.hits.Load(); got != 0 {
		t.Fatalf("expected 0 SQLite hits on /mcp fast-reject path, got %d", got)
	}
	if got := dnsHits.Load(); got != 0 {
		t.Fatalf("expected 0 DNS lookups on /mcp fast-reject path, got %d", got)
	}
	if got := len(hub.Approvals().ListPending()); got != 0 {
		t.Fatalf("headless /mcp MUST NEVER enqueue interactive desktop UI approvals, got %d", got)
	}
	if got := upstreamWriteExecHits.Load(); got != 0 {
		t.Fatalf("expected 0 upstream write tool executions, got %d", got)
	}

	slices.Sort(latencies)
	p50 := latencies[batchCount*50/100]
	p99 := latencies[batchCount*99/100]
	t.Logf("T18 /mcp fast-reject latencies over %d requests: avg=%v, p50=%v, p99=%v", batchCount*batchSize, avgLatency, p50, p99)
	if p99 >= 50*time.Microsecond || avgLatency >= 50*time.Microsecond {
		t.Fatalf("T18 SLA violated: avg=%v p99=%v >= 50µs", avgLatency, p99)
	}

	// 7. Verify bounded lease grant (MaxCalls=2, TTL=15m) exposes tool, allows 2 calls, rejects 3rd,
	//    and RevokeAllLeases() instantaneously revokes remaining active leases.
	if _, err := hub.Gate().GrantSubKeyLease("vk-external-cli", []string{"exec_mutation"}, 15*time.Minute, 2, 1234, "cpa mcp grant"); err != nil {
		t.Fatalf("GrantSubKeyLease: %v", err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		rec.Reset()
		bodyReader.Reset(callPayload)
		hub.ServeMCPHTTP(rec, baseReq, headlessCaller)
		if bytes.Contains(rec.buf.Bytes(), []byte("Do NOT retry")) {
			t.Fatalf("leased attempt %d unexpectedly rejected: %s", attempt, rec.buf.String())
		}
	}
	if upstreamWriteExecHits.Load() != 2 {
		t.Fatalf("expected 2 leased executions, got %d", upstreamWriteExecHits.Load())
	}

	// 3rd call exceeds MaxCalls=2 -> immediate fast-reject!
	rec.Reset()
	bodyReader.Reset(callPayload)
	hub.ServeMCPHTTP(rec, baseReq, headlessCaller)
	if !bytes.Contains(rec.buf.Bytes(), []byte("Do NOT retry")) {
		t.Fatalf("expected 3rd call past MaxCalls=2 to fast-reject, got %s", rec.buf.String())
	}

	// Grant fresh 15m lease, then immediately RevokeAllLeases -> instant O(1) denial!
	if _, err := hub.Gate().GrantSubKeyLease("vk-external-cli", []string{"exec_mutation"}, 15*time.Minute, 50, 1234, "cpa mcp grant"); err != nil {
		t.Fatalf("GrantSubKeyLease 2: %v", err)
	}
	newRev, revoked := hub.RevokeAllLeases()
	if newRev < 2 || revoked != 1 {
		t.Fatalf("expected RevokeAllLeases to bump policyRev>=2 and revoke 1 lease, got rev=%d revoked=%d", newRev, revoked)
	}
	rec.Reset()
	bodyReader.Reset(callPayload)
	hub.ServeMCPHTTP(rec, baseReq, headlessCaller)
	if !bytes.Contains(rec.buf.Bytes(), []byte("Do NOT retry")) {
		t.Fatalf("expected post-revocation call to fast-reject immediately, got %s", rec.buf.String())
	}
}

func BenchmarkSubKeyMCPGateFastReject(b *testing.B) {
	gate := NewSubKeyMCPGate(ports.SystemClock{})
	_, _ = gate.GrantSubKeyLease("vk-other", []string{"exec_mutation"}, 15*time.Minute, 64, 100, "test")
	nowNano := time.Now().UTC().UnixNano()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if gate.TryAuthorizeWrite("vk-unleased", "exec_mutation", nowNano) {
			b.Fatal("unexpected authorization")
		}
	}
}
