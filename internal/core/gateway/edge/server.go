package edge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/gateway/budget"
	"cpa-quota-mygo/internal/core/gateway/cooldown"
	"cpa-quota-mygo/internal/core/gateway/flight_recorder"
	"cpa-quota-mygo/internal/core/gateway/passthrough"
	"cpa-quota-mygo/internal/core/gateway/scanner"
	"cpa-quota-mygo/internal/core/gateway/translator"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
)

const (
	DefaultListenAddr            = "127.0.0.1:8317"
	DefaultReserveEstimateMicros = int64(1_000)
	studioInternalVirtualKeyID   = "studio-internal"
	modelCatalogCacheTTL         = 10 * time.Second
)

type studioTrustCtxKey struct{}
type sharedRetryCtxKey struct{}

type sharedRetryState struct {
	budget  *ports.RetryBudget
	barrier *ports.PublishBarrier
}

// WithSharedRetry attaches an upstream RetryBudget and PublishBarrier to ctx so
// Relay Edge inherits the caller's exact budget without multiplying retries.
func WithSharedRetry(ctx context.Context, retryBudget *ports.RetryBudget, barrier *ports.PublishBarrier) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if retryBudget == nil && barrier == nil {
		return ctx
	}
	if barrier == nil && retryBudget != nil {
		barrier = ports.NewPublishBarrier(retryBudget)
	}
	return context.WithValue(ctx, sharedRetryCtxKey{}, sharedRetryState{
		budget:  retryBudget,
		barrier: barrier,
	})
}

type Config struct {
	ListenAddr            string
	Adapter               ports.ExecutionAdapter
	ChatStore             *storage.ChatStore
	TelemetryStore        *telemetry.Store
	TelemetryWriter       *telemetry.GroupCommitWriter
	FlightRecorder        *flight_recorder.Recorder
	BudgetLedger          *budget.Ledger
	MicroHold             *cooldown.MicroHold
	LoopBreaker           *cooldown.LoopBreaker
	PagePool              *scanner.PagePool
	Clock                 ports.Clock
	DefaultEstimateMicros int64
	// AllowAnonymousLocal permits unauthenticated loopback requests only when
	// explicitly enabled for local test harnesses; defaults to false (strict vk check).
	AllowAnonymousLocal bool
	// HandlesServer optionally determines whether a logical CPA server identifier
	// is currently served by this local Relay Edge instance.
	HandlesServer func(serverIdentifier string) bool
	// CandidateAccounts optionally supplies candidate account IDs for MicroHold checks.
	CandidateAccounts func(model string) []string
	// EstimateCostMicros optionally computes actual metered cost from usage metrics.
	EstimateCostMicros func(model string, usage ports.GatewayUsageMetrics) int64
	// MCPHandler optionally mounts the unified local /mcp Hub on the Relay Edge listener.
	MCPHandler ports.MCPHTTPHandler
}

type HealthReport struct {
	Ready            bool                           `json:"ready"`
	Draining         bool                           `json:"draining"`
	InFlight         int64                          `json:"inFlight"`
	TelemetryDropped uint64                         `json:"telemetryDropped"`
	LedgerCorrupt    bool                           `json:"ledgerCorrupt"`
	ScannerReady     bool                           `json:"scannerReady"`
	AdapterReady     bool                           `json:"adapterReady"`
	ModelsCount      int                            `json:"modelsCount"`
	ListenAddr       string                         `json:"listenAddr,omitempty"`
	Mode             string                         `json:"mode"`
	FlightRecorder   flight_recorder.RecorderStatus `json:"flightRecorder"`
}

// Server implements the local 127.0.0.1:8317 Relay Edge data plane.
type Server struct {
	cfg             Config
	adapter         ports.ExecutionAdapter
	chatStore       *storage.ChatStore
	telemetryStore  *telemetry.Store
	telemetryWriter *telemetry.GroupCommitWriter
	flightRecorder  *flight_recorder.Recorder
	budgetLedger    *budget.Ledger
	microHold       *cooldown.MicroHold
	loopBreaker     *cooldown.LoopBreaker
	pagePool        *scanner.PagePool
	clock           ports.Clock
	inflight        *InFlightRegistry
	scannerReady    bool

	vkMu          sync.RWMutex
	vkeysByHash   map[string]storage.ControlVirtualKey
	vkeysByID     map[string]storage.ControlVirtualKey
	configuredVKs map[string]int64 // virtualKeyID -> updatedAt
	vkSnap        atomic.Pointer[map[string]storage.ControlVirtualKey]
	mcpHandler    atomic.Pointer[ports.MCPHTTPHandler]

	handledMu      sync.RWMutex
	handledServers map[string]bool

	modelsMu        sync.Mutex
	cachedModelList []string
	modelsFetchedAt time.Time

	httpMu      sync.Mutex
	httpSrv     *http.Server
	listener    net.Listener
	boundAddr   string
	mode        string // "embedded_active", "headless_active", "observer_only", "in_process"
	observerErr string

	closed atomic.Bool
}

func NewServer(cfg Config) *Server {
	clock := cfg.Clock
	if clock == nil {
		clock = ports.SystemClock{}
	}
	pool := cfg.PagePool
	if pool == nil {
		pool = scanner.DefaultPagePool
	}
	ledger := cfg.BudgetLedger
	if ledger == nil {
		ledger = budget.NewLedger()
	}
	mh := cfg.MicroHold
	if mh == nil {
		mh = cooldown.NewMicroHold(clock)
	}
	lb := cfg.LoopBreaker
	if lb == nil {
		lb = cooldown.NewLoopBreaker(cooldown.DefaultLoopThreshold)
	}
	if cfg.DefaultEstimateMicros <= 0 {
		cfg.DefaultEstimateMicros = DefaultReserveEstimateMicros
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}

	_ = ledger.ConfigureKey(budget.KeyBudgetConfig{
		VirtualKeyID:    studioInternalVirtualKeyID,
		Spillover:       ports.SpilloverFailClosed,
		Tier0Enabled:    true,
		Tier0LimitUnits: 1 << 50,
	})

	s := &Server{
		cfg:             cfg,
		adapter:         cfg.Adapter,
		chatStore:       cfg.ChatStore,
		telemetryStore:  cfg.TelemetryStore,
		telemetryWriter: cfg.TelemetryWriter,
		flightRecorder:  cfg.FlightRecorder,
		budgetLedger:    ledger,
		microHold:       mh,
		loopBreaker:     lb,
		pagePool:        pool,
		clock:           clock,
		inflight:        NewInFlightRegistry(),
		scannerReady:    runScannerSelfTest(pool),
		vkeysByHash:     make(map[string]storage.ControlVirtualKey),
		vkeysByID:       make(map[string]storage.ControlVirtualKey),
		configuredVKs:   make(map[string]int64),
		handledServers:  make(map[string]bool),
		mode:            "in_process",
	}
	emptyVKSnap := make(map[string]storage.ControlVirtualKey)
	s.vkSnap.Store(&emptyVKSnap)
	if cfg.MCPHandler != nil {
		h := cfg.MCPHandler
		s.mcpHandler.Store(&h)
	}
	if cfg.ChatStore != nil {
		_ = s.ReloadVirtualKeys(context.Background())
	}
	return s
}

func runScannerSelfTest(pool *scanner.PagePool) bool {
	slab := scanner.NewSlabBufferFromPool(pool)
	defer slab.Release()
	if _, err := slab.ReadFrom(strings.NewReader(`{"model":"cpa-selftest","messages":[{"role":"user","content":"ping"}]}`)); err != nil {
		return false
	}
	res, err := scanner.ScanRequest(slab)
	return err == nil && res.Model == "cpa-selftest" && res.Continuation == ports.CleanTurnBoundary
}

func HashVirtualKey(rawKey string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawKey)))
	return hex.EncodeToString(sum[:])
}

func VirtualKeyHint(rawKey string) string {
	trimmed := strings.TrimSpace(rawKey)
	r := []rune(trimmed)
	if len(r) <= 4 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}

func (s *Server) InFlight() *InFlightRegistry         { return s.inflight }
func (s *Server) BudgetLedger() *budget.Ledger        { return s.budgetLedger }
func (s *Server) MicroHold() *cooldown.MicroHold      { return s.microHold }
func (s *Server) LoopBreaker() *cooldown.LoopBreaker  { return s.loopBreaker }
func (s *Server) FlightRecorder() *flight_recorder.Recorder { return s.flightRecorder }

func (s *Server) BoundAddr() string {
	s.httpMu.Lock()
	defer s.httpMu.Unlock()
	if s.boundAddr != "" {
		return s.boundAddr
	}
	return s.cfg.ListenAddr
}

func (s *Server) Mode() string {
	s.httpMu.Lock()
	defer s.httpMu.Unlock()
	return s.mode
}

func (s *Server) SetHandledServer(serverIdentifier string, enabled bool) {
	id := strings.TrimSpace(serverIdentifier)
	if id == "" {
		return
	}
	s.handledMu.Lock()
	if enabled {
		s.handledServers[id] = true
	} else {
		delete(s.handledServers, id)
	}
	s.handledMu.Unlock()
}

func (s *Server) HandlesServer(serverIdentifier string) bool {
	id := strings.TrimSpace(serverIdentifier)
	if id == "" {
		return false
	}
	if s.cfg.HandlesServer != nil {
		return s.cfg.HandlesServer(id)
	}
	s.handledMu.RLock()
	ok := s.handledServers[id] || s.handledServers["*"]
	s.handledMu.RUnlock()
	return ok
}

func (s *Server) InvalidateModelCache() {
	s.modelsMu.Lock()
	s.cachedModelList = nil
	s.modelsFetchedAt = time.Time{}
	s.modelsMu.Unlock()
}

func (s *Server) RegisterVirtualKey(vk storage.ControlVirtualKey, rawSecretForScrubber string) error {
	if vk.VirtualKeyID == "" || vk.KeyHash == "" {
		return errors.New("invalid_virtual_key")
	}
	if vk.Scope == "" {
		vk.Scope = "default"
	}
	if vk.PrimaryTier == "" {
		vk.PrimaryTier = string(ports.BillingTier0Subscription)
	}
	if vk.SpilloverPolicy == "" {
		vk.SpilloverPolicy = string(ports.SpilloverFailClosed)
	}
	if vk.UpdatedAt == 0 {
		vk.UpdatedAt = s.clock.NowUTC().UnixMilli()
	}

	s.vkMu.Lock()
	if prev, exists := s.vkeysByID[vk.VirtualKeyID]; exists && prev.KeyHash != vk.KeyHash {
		delete(s.vkeysByHash, prev.KeyHash)
	}
	s.vkeysByHash[vk.KeyHash] = vk
	s.vkeysByID[vk.VirtualKeyID] = vk
	s.applyKeyBudgetLocked(vk)
	snap := maps.Clone(s.vkeysByHash)
	s.vkSnap.Store(&snap)
	s.vkMu.Unlock()

	if rawSecretForScrubber != "" && s.flightRecorder != nil {
		s.flightRecorder.RegisterVaultSecrets(rawSecretForScrubber)
	}
	return nil
}

func (s *Server) ReloadVirtualKeys(ctx context.Context) error {
	if s.chatStore == nil {
		return nil
	}
	list, err := s.chatStore.ListControlVirtualKeys(ctx)
	if err != nil {
		return err
	}
	s.vkMu.Lock()
	clear(s.vkeysByHash)
	clear(s.vkeysByID)
	for _, vk := range list {
		s.vkeysByHash[vk.KeyHash] = vk
		s.vkeysByID[vk.VirtualKeyID] = vk
		s.applyKeyBudgetLocked(vk)
	}
	snap := maps.Clone(s.vkeysByHash)
	s.vkSnap.Store(&snap)
	s.vkMu.Unlock()
	return nil
}

func (s *Server) SetMCPHandler(h ports.MCPHTTPHandler) {
	if h == nil {
		s.mcpHandler.Store(nil)
		return
	}
	s.mcpHandler.Store(&h)
}

func (s *Server) applyKeyBudgetLocked(vk storage.ControlVirtualKey) {
	if prevUpdated, ok := s.configuredVKs[vk.VirtualKeyID]; ok && prevUpdated == vk.UpdatedAt && vk.UpdatedAt != 0 {
		return
	}
	spill := ports.SpilloverPolicy(vk.SpilloverPolicy)
	if spill == "" {
		spill = ports.SpilloverFailClosed
	}
	tier := ports.BillingTier(vk.PrimaryTier)
	cfg := budget.KeyBudgetConfig{
		VirtualKeyID: vk.VirtualKeyID,
		Spillover:    spill,
	}
	if tier == ports.BillingTier1Metered {
		cfg.Tier0Enabled = false
		cfg.Tier1Enabled = true
		cfg.Tier1BudgetMicros = vk.BudgetLimitMicros
	} else {
		cfg.Tier0Enabled = true
		cfg.Tier0LimitUnits = 1 << 50
		cfg.Tier1Enabled = vk.BudgetLimitMicros > 0
		cfg.Tier1BudgetMicros = vk.BudgetLimitMicros
	}
	if err := s.budgetLedger.ConfigureKey(cfg); err == nil {
		s.configuredVKs[vk.VirtualKeyID] = vk.UpdatedAt
	}
}

func (s *Server) Start(addr, modeName string) error {
	if addr == "" {
		addr = s.cfg.ListenAddr
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if modeName == "" {
		modeName = "headless_active"
	}
	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 15 * time.Second,
	}
	s.httpMu.Lock()
	s.listener = ln
	s.httpSrv = srv
	s.boundAddr = ln.Addr().String()
	s.mode = modeName
	s.observerErr = ""
	s.httpMu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// TryStartOrObserve attempts to bind 127.0.0.1:8317 for embedded desktop hosting.
// If the port is already occupied by a local --gateway process, it falls back
// gracefully to observer_only mode without crashing the desktop host.
func (s *Server) TryStartOrObserve(addr string) (listening bool, err error) {
	if addr == "" {
		addr = s.cfg.ListenAddr
	}
	if startErr := s.Start(addr, "embedded_active"); startErr != nil {
		s.httpMu.Lock()
		s.boundAddr = addr
		s.mode = "observer_only"
		s.observerErr = startErr.Error()
		s.httpMu.Unlock()
		return false, startErr
	}
	return true, nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.closed.Store(true)
	s.inflight.BeginDrain()
	drainErr := s.inflight.Drain(ctx)

	s.httpMu.Lock()
	srv := s.httpSrv
	s.httpSrv = nil
	s.listener = nil
	s.httpMu.Unlock()

	var srvErr error
	if srv != nil {
		srvErr = srv.Shutdown(ctx)
	}
	return errors.Join(drainErr, srvErr)
}

func (s *Server) cachedModels(ctx context.Context) ([]string, error) {
	if s.adapter == nil || !s.adapter.Ready() {
		return nil, ports.ErrDriverNotReady
	}
	now := s.clock.NowUTC()
	s.modelsMu.Lock()
	if len(s.cachedModelList) > 0 && now.Sub(s.modelsFetchedAt) < modelCatalogCacheTTL {
		out := slices.Clone(s.cachedModelList)
		s.modelsMu.Unlock()
		return out, nil
	}
	s.modelsMu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	models, err := s.adapter.Models(probeCtx)
	if err != nil {
		return nil, err
	}
	s.modelsMu.Lock()
	s.cachedModelList = slices.Clone(models)
	s.modelsFetchedAt = now
	s.modelsMu.Unlock()
	return models, nil
}

// Ready returns true strictly when storage/telemetry health, scanner self-check,
// upstream adapter readiness, and non-empty model catalog are all verified.
func (s *Server) Ready() bool {
	if s == nil || s.closed.Load() || s.inflight.Draining() || !s.scannerReady {
		return false
	}
	if s.telemetryStore != nil && s.telemetryStore.LedgerCorruptOrMissing() {
		return false
	}
	if s.adapter == nil || !s.adapter.Ready() {
		return false
	}
	models, err := s.cachedModels(context.Background())
	return err == nil && len(models) > 0
}

func (s *Server) HealthSnapshot(ctx context.Context) HealthReport {
	var dropped uint64
	if s.telemetryWriter != nil {
		dropped = s.telemetryWriter.TelemetryDropped()
	}
	corrupt := s.telemetryStore != nil && s.telemetryStore.LedgerCorruptOrMissing()
	adapterReady := s.adapter != nil && s.adapter.Ready()
	var modelsCount int
	if adapterReady {
		if ms, err := s.cachedModels(ctx); err == nil {
			modelsCount = len(ms)
		}
	}
	var frStatus flight_recorder.RecorderStatus
	if s.flightRecorder != nil {
		frStatus = s.flightRecorder.Status()
	} else {
		frStatus = flight_recorder.RecorderStatus{Enabled: false, DisabledReason: "not_configured"}
	}

	ready := !s.closed.Load() &&
		!s.inflight.Draining() &&
		s.scannerReady &&
		!corrupt &&
		adapterReady &&
		modelsCount > 0

	return HealthReport{
		Ready:            ready,
		Draining:         s.inflight.Draining(),
		InFlight:         s.inflight.ActiveCount(),
		TelemetryDropped: dropped,
		LedgerCorrupt:    corrupt,
		ScannerReady:     s.scannerReady,
		AdapterReady:     adapterReady,
		ModelsCount:      modelsCount,
		ListenAddr:       s.BoundAddr(),
		Mode:             s.Mode(),
		FlightRecorder:   frStatus,
	}
}

// RoundTripInternal executes an in-process Studio Chat request against the Relay Edge
// pipeline without traversing an external socket, streaming response chunks directly
// via an io.Pipe while sharing a single RetryBudget and PublishBarrier.
func (s *Server) RoundTripInternal(req *http.Request, retryBudget *ports.RetryBudget, barrier *ports.PublishBarrier) (*http.Response, error) {
	if s == nil || s.closed.Load() {
		return nil, ports.ErrDriverNotReady
	}
	if req == nil || req.URL == nil {
		return nil, errors.New("invalid_internal_request")
	}

	ctx := context.WithValue(req.Context(), studioTrustCtxKey{}, true)
	ctx = WithSharedRetry(ctx, retryBudget, barrier)
	cloned := req.Clone(ctx)
	cloned.Host = "127.0.0.1:8317"
	cloned.URL.Scheme = "http"
	cloned.URL.Host = "127.0.0.1:8317"

	pr, pw := io.Pipe()
	rw := newPipeResponseWriter(pw)

	go func() {
		s.ServeHTTP(rw, cloned)
		rw.finish()
	}()

	select {
	case <-rw.headerReady:
		return &http.Response{
			StatusCode: rw.status,
			Status:     fmt.Sprintf("%d %s", rw.status, http.StatusText(rw.status)),
			Header:     rw.headerSnap,
			Body:       pr,
			Request:    cloned,
		}, nil
	case <-ctx.Done():
		_ = pr.CloseWithError(ctx.Err())
		return nil, ctx.Err()
	}
}

type pipeResponseWriter struct {
	header      http.Header
	headerSnap  http.Header
	pw          *io.PipeWriter
	status      int
	headerOnce  sync.Once
	headerReady chan struct{}
	streamErr   error
}

func newPipeResponseWriter(pw *io.PipeWriter) *pipeResponseWriter {
	return &pipeResponseWriter{
		header:      make(http.Header),
		pw:          pw,
		headerReady: make(chan struct{}),
	}
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }

func (w *pipeResponseWriter) WriteHeader(statusCode int) {
	w.headerOnce.Do(func() {
		if statusCode <= 0 {
			statusCode = http.StatusOK
		}
		w.status = statusCode
		w.headerSnap = w.header.Clone()
		close(w.headerReady)
	})
}

func (w *pipeResponseWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.pw.Write(p)
}

func (w *pipeResponseWriter) Flush() {}

func (w *pipeResponseWriter) setStreamError(err error) {
	if err != nil {
		w.streamErr = err
	}
}

func (w *pipeResponseWriter) finish() {
	w.WriteHeader(http.StatusOK)
	if w.streamErr != nil {
		_ = w.pw.CloseWithError(io.ErrUnexpectedEOF)
		return
	}
	_ = w.pw.Close()
}

func writeJSONError(w http.ResponseWriter, statusCode int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	payload := map[string]any{
		"error": map[string]any{
			"code":    code,
			"type":    code,
			"message": message,
		},
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := ValidateLocalBoundary(r); err != nil {
		code := "forbidden_host"
		if errors.Is(err, ErrForbiddenOrigin) {
			code = "forbidden_origin"
		}
		writeJSONError(w, http.StatusForbidden, code, "request violates local loopback security boundary")
		return
	}

	cleanPath := path.Clean(r.URL.Path)
	if cleanPath == "/health" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required")
			return
		}
		snap := s.HealthSnapshot(r.Context())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(snap)
		}
		return
	}

	// Data-plane drain admission gate: reject new arrivals with 503 + Retry-After: 2 while draining.
	releaseInFlight, admitted := s.inflight.TryEnter()
	if !admitted {
		w.Header().Set("Retry-After", "2")
		writeJSONError(w, http.StatusServiceUnavailable, "server_draining", "gateway is draining active streams")
		return
	}
	defer releaseInFlight()

	if mcpScope, isMCP := parseScopedMCPEndpoint(cleanPath); isMCP {
		hPtr := s.mcpHandler.Load()
		if hPtr == nil || *hPtr == nil {
			writeJSONError(w, http.StatusNotFound, "mcp_not_configured", "local MCP hub is not enabled")
			return
		}
		caller, authStatus, authCode, authMsg := s.authenticateMCPFast(r, mcpScope)
		if authStatus != 0 {
			writeJSONError(w, authStatus, authCode, authMsg)
			return
		}
		(*hPtr).ServeMCPHTTP(w, r, caller)
		return
	}

	scope, endpointPath, ok := parseScopedEndpoint(cleanPath)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "not_found", "unknown gateway route")
		return
	}

	vk, rawSecret, authStatus, authCode, authMsg := s.authenticateVirtualKey(r, scope)
	if authStatus != 0 {
		writeJSONError(w, authStatus, authCode, authMsg)
		return
	}
	if rawSecret != "" && s.flightRecorder != nil {
		s.flightRecorder.RegisterVaultSecrets(rawSecret)
	}

	// Fail-closed ledger health check for restricted metered virtual keys.
	billingTier := ports.BillingTier(vk.PrimaryTier)
	if billingTier == "" {
		billingTier = ports.BillingTier0Subscription
	}
	if s.telemetryStore != nil && s.telemetryStore.LedgerCorruptOrMissing() {
		if billingTier == ports.BillingTier1Metered || vk.BudgetLimitMicros > 0 {
			writeJSONError(w, http.StatusServiceUnavailable, "ledger_unavailable", "telemetry ledger is missing or degraded; metered virtual key fail-closed")
			return
		}
	}

	if endpointPath == "/v1/models" {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required")
			return
		}
		s.handleListModels(w, r, vk)
		return
	}

	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}

	proto, geminiURLModel, geminiStreaming, matched := classifyInferenceEndpoint(endpointPath)
	if !matched {
		writeJSONError(w, http.StatusNotFound, "not_found", "unsupported inference endpoint")
		return
	}

	s.handleInference(w, r, scope, endpointPath, proto, geminiURLModel, geminiStreaming, vk, billingTier)
}

func parseScopedEndpoint(cleanPath string) (scope string, endpoint string, ok bool) {
	if strings.HasPrefix(cleanPath, "/s/") {
		rest := strings.TrimPrefix(cleanPath, "/s/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return "", "", false
		}
		scope = rest[:slash]
		if !isValidScopeSegment(scope) {
			return "", "", false
		}
		endpoint = rest[slash:]
	} else {
		scope = "default"
		endpoint = cleanPath
	}

	if strings.HasPrefix(endpoint, "/v1/") || strings.HasPrefix(endpoint, "/v1beta/") {
		return scope, endpoint, true
	}
	return "", "", false
}

func parseScopedMCPEndpoint(cleanPath string) (scope string, ok bool) {
	if cleanPath == "/mcp" {
		return "default", true
	}
	if strings.HasPrefix(cleanPath, "/s/") {
		rest := strings.TrimPrefix(cleanPath, "/s/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return "", false
		}
		scope = rest[:slash]
		if !isValidScopeSegment(scope) {
			return "", false
		}
		if rest[slash:] == "/mcp" {
			return scope, true
		}
	}
	return "", false
}

func (s *Server) authenticateMCPFast(r *http.Request, scope string) (ports.MCPCaller, int, string, string) {
	if trusted, _ := r.Context().Value(studioTrustCtxKey{}).(bool); trusted {
		return ports.MCPCaller{
			VirtualKeyID: studioInternalVirtualKeyID,
			Scope:        "*",
			IsStudio:     true,
		}, 0, "", ""
	}
	raw := extractRawVirtualKey(r)
	if raw == "" {
		if s.cfg.AllowAnonymousLocal {
			return ports.MCPCaller{
				VirtualKeyID: "anonymous-local",
				Scope:        scope,
				IsStudio:     false,
			}, 0, "", ""
		}
		return ports.MCPCaller{}, http.StatusUnauthorized, "missing_virtual_key", "virtual sub-key required"
	}
	hash := HashVirtualKey(raw)
	var vk storage.ControlVirtualKey
	var found bool
	if snapPtr := s.vkSnap.Load(); snapPtr != nil {
		vk, found = (*snapPtr)[hash]
	}
	if !found || !vk.Enabled {
		return ports.MCPCaller{}, http.StatusUnauthorized, "invalid_virtual_key", "virtual sub-key is invalid or disabled"
	}
	if vk.Scope != "" && vk.Scope != "*" && vk.Scope != "default" && vk.Scope != scope {
		return ports.MCPCaller{}, http.StatusForbidden, "scope_mismatch", "virtual sub-key is not authorized for this route scope"
	}
	return ports.MCPCaller{
		VirtualKeyID: vk.VirtualKeyID,
		Scope:        scope,
		IsStudio:     false,
	}, 0, "", ""
}

func isValidScopeSegment(s string) bool {
	if s == "" || len(s) > 64 || s == "." || s == ".." || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func classifyInferenceEndpoint(endpoint string) (proto ports.WireProtocol, geminiModel string, geminiStream bool, ok bool) {
	switch endpoint {
	case "/v1/chat/completions":
		return ports.ProtocolOpenAIChat, "", false, true
	case "/v1/messages":
		return ports.ProtocolAnthropic, "", false, true
	case "/v1/responses":
		return ports.ProtocolOpenAIResponses, "", false, true
	}

	for _, prefix := range []string{"/v1/models/", "/v1beta/models/"} {
		if strings.HasPrefix(endpoint, prefix) {
			tail := strings.TrimPrefix(endpoint, prefix)
			if m, found := strings.CutSuffix(tail, ":generateContent"); found && m != "" && !strings.Contains(m, "/") {
				return ports.ProtocolGemini, m, false, true
			}
			if m, found := strings.CutSuffix(tail, ":streamGenerateContent"); found && m != "" && !strings.Contains(m, "/") {
				return ports.ProtocolGemini, m, true, true
			}
		}
	}
	return "", "", false, false
}

func extractRawVirtualKey(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	if k := strings.TrimSpace(r.Header.Get("x-api-key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.Header.Get("x-goog-api-key")); k != "" {
		return k
	}
	return ""
}

func (s *Server) authenticateVirtualKey(r *http.Request, scope string) (storage.ControlVirtualKey, string, int, string, string) {
	if trusted, _ := r.Context().Value(studioTrustCtxKey{}).(bool); trusted {
		return storage.ControlVirtualKey{
			VirtualKeyID:          studioInternalVirtualKeyID,
			Name:                  "Built-in Studio",
			Scope:                 "*",
			PrimaryTier:           string(ports.BillingTier0Subscription),
			SpilloverPolicy:       string(ports.SpilloverFailClosed),
			FlightRecorderEnabled: true,
			Enabled:               true,
		}, "", 0, "", ""
	}

	raw := extractRawVirtualKey(r)
	if raw == "" {
		if s.cfg.AllowAnonymousLocal {
			return storage.ControlVirtualKey{
				VirtualKeyID:          studioInternalVirtualKeyID,
				Scope:                 "*",
				PrimaryTier:           string(ports.BillingTier0Subscription),
				SpilloverPolicy:       string(ports.SpilloverFailClosed),
				FlightRecorderEnabled: true,
				Enabled:               true,
			}, "", 0, "", ""
		}
		return storage.ControlVirtualKey{}, "", http.StatusUnauthorized, "missing_virtual_key", "virtual sub-key required"
	}

	hash := HashVirtualKey(raw)
	s.vkMu.RLock()
	vk, found := s.vkeysByHash[hash]
	s.vkMu.RUnlock()

	if !found && s.chatStore != nil {
		if dbVK, err := s.chatStore.GetControlVirtualKeyByHash(r.Context(), hash); err == nil {
			_ = s.RegisterVirtualKey(dbVK, raw)
			vk = dbVK
			found = true
		}
	}

	if !found || !vk.Enabled {
		return storage.ControlVirtualKey{}, raw, http.StatusUnauthorized, "invalid_virtual_key", "virtual sub-key is invalid or disabled"
	}

	if vk.Scope != "" && vk.Scope != "*" && vk.Scope != "default" && vk.Scope != scope {
		return storage.ControlVirtualKey{}, raw, http.StatusForbidden, "scope_mismatch", "virtual sub-key is not authorized for this route scope"
	}
	return vk, raw, 0, "", ""
}

func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request, vk storage.ControlVirtualKey) {
	if s.adapter == nil || !s.adapter.Ready() {
		writeJSONError(w, http.StatusServiceUnavailable, "driver_not_ready", "upstream execution adapter is not ready")
		return
	}
	models, err := s.adapter.Models(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream_models_failed", "failed to load model catalog")
		return
	}
	s.modelsMu.Lock()
	s.cachedModelList = slices.Clone(models)
	s.modelsFetchedAt = s.clock.NowUTC()
	s.modelsMu.Unlock()

	type modelObj struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		OwnedBy string `json:"owned_by"`
	}
	items := make([]modelObj, 0, len(models))
	for _, m := range models {
		if len(vk.AllowedModels) > 0 && !slices.Contains(vk.AllowedModels, m) {
			continue
		}
		items = append(items, modelObj{ID: m, Object: "model", OwnedBy: "cpa"})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   items,
	})
}

func (s *Server) handleInference(
	w http.ResponseWriter,
	r *http.Request,
	scope string,
	endpointPath string,
	reqProto ports.WireProtocol,
	geminiURLModel string,
	geminiStreaming bool,
	vk storage.ControlVirtualKey,
	billingTier ports.BillingTier,
) {
	startedAt := s.clock.NowUTC()
	startedMs := startedAt.UnixMilli()
	reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if reqID == "" {
		reqID = "req-" + strings.ToLower(rand.Text())
	}

	// Stage 2: Pre-admit bounded 4096 telemetry ledger slot for metered requests.
	var ledgerSlot *telemetry.LedgerSlot
	if billingTier == ports.BillingTier1Metered && s.telemetryWriter != nil {
		slot, err := s.telemetryWriter.AcquireLedgerSlot()
		if err != nil {
			if errors.Is(err, telemetry.ErrTelemetryBackpressure) {
				writeJSONError(w, http.StatusServiceUnavailable, "telemetry_backpressure", "bounded telemetry ledger queue is full")
				return
			}
			writeJSONError(w, http.StatusServiceUnavailable, "ledger_unavailable", "telemetry ledger admission unavailable")
			return
		}
		ledgerSlot = slot
		defer func() {
			// Safe no-op if RecordReserved/Settle/Release already ran.
			ledgerSlot.CancelUnused()
		}()
	}

	// Stage 3: SlabBuffer (<= 16 MiB) admission + jsontext single-pass ScanRequest.
	slab := scanner.NewSlabBufferFromPool(s.pagePool)
	defer slab.Release()

	if r.Body != nil {
		_, err := slab.ReadFrom(r.Body)
		if err != nil {
			if errors.Is(err, scanner.ErrRequestBodyTooLarge) {
				writeJSONError(w, http.StatusRequestEntityTooLarge, "request_body_too_large", "request body exceeds 16 MiB cap")
				return
			}
			writeJSONError(w, http.StatusBadRequest, "invalid_request_stream", "failed reading request body")
			return
		}
	}

	scanRes, scanErr := scanner.ScanRequest(slab)
	if scanErr != nil {
		status := scanner.HTTPStatus(scanErr)
		code := scanner.ErrorCode(scanErr)
		writeJSONError(w, status, code, scanErr.Error())
		return
	}

	requestedModel := scanRes.Model
	if requestedModel == "" && geminiURLModel != "" {
		requestedModel = geminiURLModel
	}
	if len(vk.AllowedModels) > 0 && !slices.Contains(vk.AllowedModels, requestedModel) {
		writeJSONError(w, http.StatusForbidden, "model_not_allowed", "requested model is not permitted for this virtual key")
		return
	}

	streaming := scanRes.Stream
	if reqProto == ports.ProtocolGemini {
		streaming = geminiStreaming || strings.Contains(r.URL.RawQuery, "alt=sse")
	}

	// Stage 4a: LoopBreaker check (>= 5 consecutive identical tool continuations -> 429 loop_detected).
	sessionID := strings.TrimSpace(r.Header.Get("X-Session-Id"))
	if sessionID == "" {
		sessionID = scanRes.PreviousResponseID
	}
	loopScope := cooldown.ScopeKey(vk.VirtualKeyID, sessionID)
	if toolHash := strings.TrimSpace(r.Header.Get("X-CPA-Tool-Hash")); toolHash != "" {
		if _, err := s.loopBreaker.RecordToolCall(loopScope, toolHash); errors.Is(err, cooldown.ErrLoopDetected) {
			writeJSONError(w, http.StatusTooManyRequests, "loop_detected", "consecutive identical tool call loop detected")
			return
		}
	} else if scanRes.HasToolContinuation {
		bodySig := hashSlabDigest(slab)
		if _, err := s.loopBreaker.RecordToolCall(loopScope, bodySig); errors.Is(err, cooldown.ErrLoopDetected) {
			writeJSONError(w, http.StatusTooManyRequests, "loop_detected", "consecutive identical tool continuation loop detected")
			return
		}
	}

	// Stage 4b: Atomic 64-shard budget reservation (Tier 0 / Tier 1 FAIL_CLOSED firewall).
	estimateMicros := int64(0)
	if billingTier == ports.BillingTier1Metered {
		estimateMicros = s.cfg.DefaultEstimateMicros
	}
	resv, resErr := s.budgetLedger.Reserve(budget.ReserveRequest{
		RequestID:    reqID,
		VirtualKeyID: vk.VirtualKeyID,
		Tier:         billingTier,
		AmountMicros: estimateMicros,
	})
	if resErr != nil {
		writeJSONError(w, budget.HTTPStatus(resErr), "budget_exceeded", resErr.Error())
		return
	}

	effectiveTier := resv.EffectiveTier()
	resRecord := telemetry.ReservationRecord{
		ReservationID:  resv.ID(),
		RequestID:      reqID,
		VirtualKeyID:   vk.VirtualKeyID,
		BillingTier:    effectiveTier,
		ReservedMicros: resv.ReservedMicros(),
		Currency:       "USD",
		CreatedAtMs:    startedMs,
		UpdatedAtMs:    startedMs,
	}
	if ledgerSlot != nil {
		_ = ledgerSlot.RecordReserved(resRecord)
	}

	var finalizeOnce sync.Once
	releaseAll := func() {
		finalizeOnce.Do(func() {
			_ = resv.Release()
			if ledgerSlot != nil {
				resRecord.UpdatedAtMs = s.clock.NowUTC().UnixMilli()
				_ = ledgerSlot.Release(resRecord)
			}
		})
	}
	defer releaseAll()

	// Stage 5: Inherit shared RetryBudget & PublishBarrier from context or construct a single request budget (Max=4).
	var (
		retryBudget *ports.RetryBudget
		barrier     *ports.PublishBarrier
	)
	if inherited, ok := r.Context().Value(sharedRetryCtxKey{}).(sharedRetryState); ok && inherited.budget != nil {
		retryBudget = inherited.budget
		barrier = inherited.barrier
		if barrier == nil {
			barrier = ports.NewPublishBarrier(retryBudget)
		}
	} else {
		retryBudget = ports.NewRetryBudget(ports.DefaultMaxTotalAttempts)
		barrier = ports.NewPublishBarrier(retryBudget)
	}

	// Stage 4c: MicroHold check when all candidate accounts are in short cooldown (<= 6s).
	if s.cfg.CandidateAccounts != nil {
		if candidates := s.cfg.CandidateAccounts(requestedModel); len(candidates) > 0 {
			_, holdErr := s.microHold.Hold(r.Context(), cooldown.HoldRequest{
				RequestID:     reqID,
				ReservationID: resv.ID(),
				RetryBudget:   retryBudget,
				Candidates:    candidates,
			})
			defer s.microHold.FinishRequest(reqID)
			if holdErr != nil {
				if errors.Is(holdErr, cooldown.ErrCooldownExceedsHold) {
					writeJSONError(w, http.StatusTooManyRequests, "cooldown_exceeds_hold", holdErr.Error())
					return
				}
				return
			}
		}
	}

	if s.adapter == nil || !s.adapter.Ready() {
		writeJSONError(w, http.StatusServiceUnavailable, "driver_not_ready", "upstream execution adapter is not ready")
		return
	}

	// Stage 6: Resolve routing rule (model alias / heterogeneous target protocol).
	targetModel, targetProto := s.resolveRoute(r.Context(), scope, reqProto, requestedModel)
	heterogeneous := targetProto != "" && targetProto != reqProto

	var (
		outBody   io.Reader
		outLen    int64
		outPath   = endpointPath
		outProto  = reqProto
	)
	if heterogeneous {
		rawSlabBytes, err := slab.CopyRange(0, slab.Len())
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "slab_read_failed", "failed reading buffered request")
			return
		}
		translatedReq, transErr := translator.TranslateRequest(translator.TranslateRequestOptions{
			SourceProtocol: reqProto,
			TargetProtocol: targetProto,
			Continuation:   scanRes.Continuation,
			TargetModel:    targetModel,
			Body:           rawSlabBytes,
		})
		if transErr != nil {
			if errors.Is(transErr, ports.ErrUnsupportedConversion) {
				writeJSONError(w, http.StatusUnprocessableEntity, "unsupported_feature", transErr.Error())
				return
			}
			writeJSONError(w, http.StatusBadRequest, "invalid_request", transErr.Error())
			return
		}
		outBody = strings.NewReader(string(translatedReq))
		outLen = int64(len(translatedReq))
		outProto = targetProto
		outPath = defaultUpstreamPath(targetProto, targetModel, streaming, endpointPath)
	} else {
		// Homogeneous zero-copy model span rewrite directly over pooled SlabBuffer pages.
		rewritten, newLen, rwErr := passthrough.RewriteModelSpanReaderAt(
			slabReaderAt{slab: slab},
			slab.Len(),
			scanRes.ModelValStart,
			scanRes.ModelValEnd,
			targetModel,
		)
		if rwErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "rewrite_failed", rwErr.Error())
			return
		}
		outBody = rewritten
		outLen = newLen
	}

	cleanHeaders := stripDownstreamAuthHeaders(r.Header)
	execReq := ports.GatewayExecuteRequest{
		RequestID:     reqID,
		Scope:         scope,
		VirtualKeyID:  vk.VirtualKeyID,
		Protocol:      outProto,
		Method:        http.MethodPost,
		Path:          outPath,
		RawQuery:      r.URL.RawQuery,
		Model:         targetModel,
		Headers:       cleanHeaders,
		Body:          outBody,
		ContentLength: outLen,
		Streaming:     streaming,
		BillingTier:   effectiveTier,
		Continuation:  scanRes.Continuation,
	}

	var reqCapture []byte
	if vk.FlightRecorderEnabled && s.flightRecorder != nil {
		capLen := min(slab.Len(), int64(flight_recorder.MaxRecordPlaintextBytes)+1)
		reqCapture, _ = slab.CopyRange(0, capLen)
	}

	execResp, execErr := s.adapter.Execute(r.Context(), execReq, retryBudget, barrier)
	if execErr != nil {
		statusCode, errCode := classifyAdapterError(execErr)
		if statusCode >= 400 {
			_, loopErr := s.loopBreaker.RecordError(loopScope, cooldown.HashErrorSignature(statusCode, errCode, execErr.Error()))
			if errors.Is(loopErr, cooldown.ErrLoopDetected) {
				statusCode = http.StatusTooManyRequests
				errCode = "loop_detected"
			}
		}
		s.recordTraceAndFlight(
			reqID, scope, vk, reqProto, requestedModel, scanRes.Continuation, effectiveTier,
			statusCode, "failed", retryBudget.UsedAttempts(), barrier.Published(), startedMs,
			r.Header, nil, reqCapture, nil, execErr.Error(), execResp,
		)
		if !barrier.Published() {
			writeJSONError(w, statusCode, errCode, execErr.Error())
		} else if prw, ok := w.(*pipeResponseWriter); ok {
			prw.setStreamError(execErr)
		}
		return
	}

	// If edge performed heterogeneous request translation above, translate upstream response back to reqProto.
	respBody := execResp.Body
	if heterogeneous && execResp.StatusCode >= 200 && execResp.StatusCode < 300 && respBody != nil {
		if streaming {
			respBody = translator.TranslateSSEStream(outProto, reqProto, respBody)
		} else {
			rawUp, readErr := io.ReadAll(io.LimitReader(respBody, scanner.MaxRequestBodyBytes+1))
			_ = respBody.Close()
			if readErr != nil {
				writeJSONError(w, http.StatusBadGateway, "upstream_read_failed", readErr.Error())
				return
			}
			transDown, tErr := translator.TranslateResponse(outProto, reqProto, rawUp)
			if tErr != nil {
				writeJSONError(w, http.StatusBadGateway, "response_translation_failed", tErr.Error())
				return
			}
			respBody = io.NopCloser(strings.NewReader(string(transDown)))
		}
	}

	// Pre-publish upstream error responses (4xx/5xx): do NOT settle metered budget on rejected requests.
	if execResp.StatusCode >= 400 {
		errBytes, _ := readAndCloseBounded(respBody, 64*1024)
		_, loopErr := s.loopBreaker.RecordError(loopScope, cooldown.HashErrorSignature(execResp.StatusCode, "upstream_error", string(errBytes)))
		if errors.Is(loopErr, cooldown.ErrLoopDetected) {
			s.recordTraceAndFlight(
				reqID, scope, vk, reqProto, requestedModel, scanRes.Continuation, effectiveTier,
				http.StatusTooManyRequests, "loop_detected", retryBudget.UsedAttempts(), false, startedMs,
				r.Header, execResp.Headers, reqCapture, errBytes, "loop_detected", execResp,
			)
			writeJSONError(w, http.StatusTooManyRequests, "loop_detected", "consecutive identical upstream error loop detected")
			return
		}
		// Forward upstream error response via WriteDownstreamResponse while releasing budget reservation.
		_, _ = passthrough.WriteDownstreamResponse(
			w,
			execResp.StatusCode,
			execResp.Headers,
			io.NopCloser(strings.NewReader(string(errBytes))),
			barrier,
		)
		s.recordTraceAndFlight(
			reqID, scope, vk, reqProto, requestedModel, scanRes.Continuation, effectiveTier,
			execResp.StatusCode, "upstream_error", retryBudget.UsedAttempts(), barrier.Published(), startedMs,
			r.Header, execResp.Headers, reqCapture, errBytes, "", execResp,
		)
		return
	}

	s.loopBreaker.ResetErrors(loopScope)

	// Wrap response body to capture up to 2 MiB for FlightRecorder without delaying SSE chunks.
	var capStream *captureReadCloser
	streamSource := respBody
	if vk.FlightRecorderEnabled && s.flightRecorder != nil && respBody != nil {
		capStream = newCaptureReadCloser(respBody, flight_recorder.MaxRecordPlaintextBytes+1)
		streamSource = capStream
	}

	// Stage 6b: WriteDownstreamResponse strictly trips barrier.MarkPublished() BEFORE first header/byte!
	_, streamErr := passthrough.WriteDownstreamResponse(w, execResp.StatusCode, execResp.Headers, streamSource, barrier)
	if streamErr != nil {
		if prw, ok := w.(*pipeResponseWriter); ok {
			prw.setStreamError(streamErr)
		}
	}

	// Stage 7: Settle budget & bounded telemetry ledger slot once!
	var usage ports.GatewayUsageMetrics
	if execResp.Usage != nil {
		usage = execResp.Usage()
	}
	actualMicros := int64(0)
	if effectiveTier == ports.BillingTier1Metered {
		if s.cfg.EstimateCostMicros != nil {
			actualMicros = s.cfg.EstimateCostMicros(targetModel, usage)
		} else {
			actualMicros = defaultCalculateCostMicros(usage, estimateMicros)
		}
		if actualMicros < 0 {
			actualMicros = 0
		}
	}

	finalizeOnce.Do(func() {
		_ = resv.Settle(actualMicros)
		settledMicros := resv.SettledMicros()
		if ledgerSlot != nil {
			nowMs := s.clock.NowUTC().UnixMilli()
			resRecord.SettledActualMicros = settledMicros
			resRecord.UpdatedAtMs = nowMs
			attemptNo := execResp.AttemptNo
			if attemptNo <= 0 {
				attemptNo = max(1, retryBudget.UsedAttempts())
			}
			providerID := usage.ProviderID
			if providerID == "" {
				providerID = execResp.ProviderID
			}
			accountID := usage.AccountID
			if accountID == "" {
				accountID = execResp.AccountID
			}
			upModel := usage.UpstreamModel
			if upModel == "" {
				upModel = targetModel
			}
			cacheClass := usage.CacheClass
			if cacheClass == "" {
				cacheClass = ports.CacheClassNone
			}
			if usage.GatewayCacheHit || cacheClass == ports.CacheClassGatewayResponse || cacheClass == ports.CacheClassShadowTraffic {
				settledMicros = 0
				resRecord.SettledActualMicros = 0
			}
			_ = ledgerSlot.Settle(resRecord, telemetry.LedgerRecord{
				RequestID:                  reqID,
				AttemptNo:                  attemptNo,
				ReservationID:              resv.ID(),
				NodeID:                     "local",
				VirtualKeyID:               vk.VirtualKeyID,
				ProviderID:                 providerID,
				AccountID:                  accountID,
				Model:                      upModel,
				BillingTier:                effectiveTier,
				CacheClass:                 cacheClass,
				GatewayCacheHit:            usage.GatewayCacheHit,
				InputUncachedTokens:        usage.InputUncachedTokens,
				UpstreamCacheReadTokens:    usage.UpstreamCacheReadTokens,
				UpstreamCacheWrite5mTokens: usage.UpstreamCacheWrite5mTokens,
				UpstreamCacheWrite1hTokens: usage.UpstreamCacheWrite1hTokens,
				OutputTokens:               usage.OutputTokens,
				ReasoningTokens:            usage.ReasoningTokens,
				CostTotalMicros:            settledMicros,
				Currency:                   "USD",
				RecordedAtMs:               nowMs,
			})
		}
	})

	outcome := "completed"
	errStr := ""
	if streamErr != nil {
		outcome = "interrupted"
		errStr = streamErr.Error()
	}
	var respCaptured []byte
	if capStream != nil {
		respCaptured = capStream.Bytes()
	}
	s.recordTraceAndFlight(
		reqID, scope, vk, reqProto, requestedModel, scanRes.Continuation, effectiveTier,
		execResp.StatusCode, outcome, retryBudget.UsedAttempts(), barrier.Published(), startedMs,
		r.Header, execResp.Headers, reqCapture, respCaptured, errStr, execResp,
	)
}

func (s *Server) recordTraceAndFlight(
	reqID, scope string,
	vk storage.ControlVirtualKey,
	proto ports.WireProtocol,
	model string,
	cont ports.ContinuationKind,
	tier ports.BillingTier,
	statusCode int,
	outcome string,
	attempts int,
	published bool,
	startedMs int64,
	reqHeaders, respHeaders http.Header,
	reqBody, respBody []byte,
	errMsg string,
	execResp ports.GatewayExecuteResponse,
) {
	completedMs := s.clock.NowUTC().UnixMilli()
	durMs := max(int64(0), completedMs-startedMs)

	if s.telemetryWriter != nil {
		s.telemetryWriter.EnqueueTrace(telemetry.TraceRecord{
			RequestID:      reqID,
			NodeID:         "local",
			Scope:          scope,
			VirtualKeyID:   vk.VirtualKeyID,
			Protocol:       proto,
			RequestedModel: model,
			Continuation:   cont,
			BillingTier:    tier,
			StatusCode:     statusCode,
			Outcome:        outcome,
			AttemptCount:   attempts,
			Published:      published,
			DurationMs:     durMs,
			StartedAtMs:    startedMs,
			CompletedAtMs:  completedMs,
		})
		if attempts > 0 {
			s.telemetryWriter.EnqueueAttempt(telemetry.AttemptRecord{
				RequestID:     reqID,
				AttemptNo:     attempts,
				NodeID:        "local",
				ProviderID:    execResp.ProviderID,
				AccountID:     execResp.AccountID,
				UpstreamModel: model,
				Protocol:      proto,
				StatusCode:    statusCode,
				Outcome:       outcome,
				DurationMs:    durMs,
				StartedAtMs:   startedMs,
				CompletedAtMs: completedMs,
			})
		}
	}

	if vk.FlightRecorderEnabled && s.flightRecorder != nil {
		s.flightRecorder.Enqueue(flight_recorder.CaptureEvent{
			RequestID:       reqID,
			VirtualKeyID:    vk.VirtualKeyID,
			Protocol:        proto,
			Model:           model,
			StatusCode:      statusCode,
			RequestHeaders:  reqHeaders,
			ResponseHeaders: respHeaders,
			RequestBody:     reqBody,
			ResponseBody:    respBody,
			ErrorMessage:    errMsg,
		})
	}
}

func (s *Server) resolveRoute(ctx context.Context, scope string, proto ports.WireProtocol, model string) (targetModel string, targetProto ports.WireProtocol) {
	targetModel = model
	targetProto = proto
	if s.chatStore == nil {
		return targetModel, targetProto
	}
	rules, err := s.chatStore.ListControlRoutingRules(ctx)
	if err != nil {
		return targetModel, targetProto
	}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if rule.MatchScope != "" && rule.MatchScope != "*" && rule.MatchScope != scope {
			continue
		}
		if rule.MatchProtocol != "" && rule.MatchProtocol != "*" && ports.WireProtocol(rule.MatchProtocol) != proto {
			continue
		}
		if !matchSimpleGlob(rule.MatchModelGlob, model) {
			continue
		}
		if rule.TargetModel != "" {
			targetModel = rule.TargetModel
		}
		break
	}
	return targetModel, targetProto
}

func matchSimpleGlob(pattern, value string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(value, prefix)
	}
	return pattern == value
}

func stripDownstreamAuthHeaders(src http.Header) http.Header {
	out := make(http.Header, len(src))
	for k, vals := range src {
		switch strings.ToLower(k) {
		case "authorization", "x-api-key", "x-goog-api-key", "cookie", "proxy-authorization":
			continue
		}
		out[k] = slices.Clone(vals)
	}
	return out
}

func classifyAdapterError(err error) (int, string) {
	switch {
	case errors.Is(err, ports.ErrUnsupportedConversion):
		return http.StatusUnprocessableEntity, "unsupported_feature"
	case errors.Is(err, ports.ErrDriverNotReady):
		return http.StatusServiceUnavailable, "driver_not_ready"
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "upstream_timeout"
	case errors.Is(err, context.Canceled):
		return 499, "client_cancelled"
	default:
		return http.StatusBadGateway, "upstream_unavailable"
	}
}

func defaultUpstreamPath(proto ports.WireProtocol, model string, streaming bool, fallback string) string {
	switch proto {
	case ports.ProtocolOpenAIChat:
		return "/v1/chat/completions"
	case ports.ProtocolOpenAIResponses:
		return "/v1/responses"
	case ports.ProtocolAnthropic:
		return "/v1/messages"
	case ports.ProtocolGemini:
		if model != "" {
			if streaming {
				return "/v1beta/models/" + model + ":streamGenerateContent"
			}
			return "/v1beta/models/" + model + ":generateContent"
		}
		return fallback
	default:
		return fallback
	}
}

func defaultCalculateCostMicros(u ports.GatewayUsageMetrics, fallbackEstimate int64) int64 {
	totalTokens := u.InputUncachedTokens + u.UpstreamCacheReadTokens + u.UpstreamCacheWrite5mTokens +
		u.UpstreamCacheWrite1hTokens + u.OutputTokens + u.ReasoningTokens
	if totalTokens == 0 {
		return fallbackEstimate
	}
	// Default conservative microdollar accounting when explicit pricing table is absent:
	// $3/1M input (3 micros/1k) + $15/1M output+reasoning (15 micros/1k), minimum 1 micro when tokens > 0.
	inCost := (u.InputUncachedTokens*3 + u.UpstreamCacheReadTokens + u.UpstreamCacheWrite5mTokens*4 + u.UpstreamCacheWrite1hTokens*6) / 1000
	outCost := ((u.OutputTokens + u.ReasoningTokens) * 15) / 1000
	sum := inCost + outCost
	if sum <= 0 {
		return 1
	}
	return sum
}

func hashSlabDigest(slab *scanner.SlabBuffer) string {
	h := sha256.New()
	_, _ = io.Copy(h, slab.Reader())
	return hex.EncodeToString(h.Sum(nil))
}

func readAndCloseBounded(rc io.ReadCloser, maxBytes int64) ([]byte, error) {
	if rc == nil {
		return nil, nil
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxBytes))
}

type slabReaderAt struct {
	slab *scanner.SlabBuffer
}

func (s slabReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if s.slab == nil || off < 0 {
		return 0, errors.New("invalid_slab_offset")
	}
	total := s.slab.Len()
	if off >= total {
		return 0, io.EOF
	}
	end := off + int64(len(p))
	atEOF := false
	if end >= total {
		end = total
		atEOF = off+int64(len(p)) > total
	}
	sr, err := s.slab.SectionReader(off, end)
	if err != nil {
		return 0, err
	}
	n, err := io.ReadFull(sr, p[:end-off])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return n, err
	}
	if atEOF {
		return n, io.EOF
	}
	return n, nil
}

type captureReadCloser struct {
	inner io.ReadCloser
	limit int
	buf   []byte
}

func newCaptureReadCloser(rc io.ReadCloser, limit int) *captureReadCloser {
	return &captureReadCloser{inner: rc, limit: limit}
}

func (c *captureReadCloser) Read(p []byte) (int, error) {
	n, err := c.inner.Read(p)
	if n > 0 && len(c.buf) < c.limit {
		take := min(n, c.limit-len(c.buf))
		c.buf = append(c.buf, p[:take]...)
	}
	return n, err
}

func (c *captureReadCloser) Close() error {
	return c.inner.Close()
}

func (c *captureReadCloser) Bytes() []byte {
	return c.buf
}
