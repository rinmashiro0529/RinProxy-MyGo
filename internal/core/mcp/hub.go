package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/websearch"
)

const maxInboundMCPBodyBytes = 4 << 20

var inboundBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 4096))
	},
}

// Upstream abstracts a hosted MCP tool provider (@builtin/websearch, stdio, or Streamable HTTP).
type Upstream interface {
	ServerID() string
	Kind() ports.MCPServerKind
	Tools() []ports.MCPToolDescriptor
	RefreshTools(ctx context.Context) ([]ports.MCPToolDescriptor, error)
	CallTool(ctx context.Context, upstreamToolName string, args json.RawMessage) (CallToolResult, error)
	Close() error
}

type ServerRuntimeStatus struct {
	Config    ports.MCPServerConfig     `json:"config"`
	Connected bool                      `json:"connected"`
	LastError string                    `json:"lastError,omitempty"`
	Tools     []ports.MCPToolDescriptor `json:"tools"`
}

type StudioToolCallRequest struct {
	WinGen         uint64
	ConversationID string
	ToolName       string
	Arguments      json.RawMessage
}

type HubConfig struct {
	ConfigStore     ports.MCPConfigStore
	Vault           ports.SecretStore
	Supervisor      ports.ProcessSupervisor
	Guard           *netguard.Guard
	WebSearchRouter *websearch.Router
	WebSearchChains WebSearchChainsFunc
	Clock           ports.Clock
	ApprovalTTL     time.Duration
	ToolExecTimeout time.Duration
}

type catalogToolEntry struct {
	desc     ports.MCPToolDescriptor
	wire     ToolWireSpec
	upstream Upstream
}

type toolCatalogSnapshot struct {
	ordered    []catalogToolEntry
	byName     map[string]catalogToolEntry
	writeTools []string
}

type managedServerEntry struct {
	cfg       ports.MCPServerConfig
	upstream  Upstream
	connected bool
	lastErr   string
}

// Hub unifies @builtin/websearch, external stdio MCP servers, and external Streamable HTTP
// MCP servers behind a single zero-deadlock dual-track governance plane.
type Hub struct {
	clock           ports.Clock
	configStore     ports.MCPConfigStore
	vault           ports.SecretStore
	supervisor      ports.ProcessSupervisor
	guard           *netguard.Guard
	toolExecTimeout time.Duration

	approvals *ApprovalRegistry
	gate      *SubKeyMCPGate
	catalog   atomic.Pointer[toolCatalogSnapshot]

	mu       sync.Mutex
	closed   bool
	builtin  Upstream
	servers  map[string]*managedServerEntry
	orderIDs []string
}

func NewHub(cfg HubConfig) *Hub {
	clock := cfg.Clock
	if clock == nil {
		clock = ports.SystemClock{}
	}
	guard := cfg.Guard
	if guard == nil {
		guard = netguard.NewGuard()
	}
	execTimeout := cfg.ToolExecTimeout
	if execTimeout <= 0 {
		execTimeout = ports.DefaultMCPToolExecTimeout
	}
	approvalTTL := cfg.ApprovalTTL
	if approvalTTL <= 0 {
		approvalTTL = ports.StudioInteractiveApprovalTTL
	}

	h := &Hub{
		clock:           clock,
		configStore:     cfg.ConfigStore,
		vault:           cfg.Vault,
		supervisor:      cfg.Supervisor,
		guard:           guard,
		toolExecTimeout: execTimeout,
		approvals:       NewApprovalRegistry(clock, approvalTTL),
		gate:            NewSubKeyMCPGate(clock),
		builtin:         NewBuiltinWebSearchUpstream(cfg.WebSearchRouter, cfg.WebSearchChains),
		servers:         make(map[string]*managedServerEntry),
	}
	h.rebuildCatalogLocked()
	return h
}

func (h *Hub) Approvals() *ApprovalRegistry { return h.approvals }
func (h *Hub) Gate() *SubKeyMCPGate         { return h.gate }
func (h *Hub) Guard() *netguard.Guard       { return h.guard }

func (h *Hub) SetWebSearchRouter(router *websearch.Router, chains WebSearchChainsFunc) {
	h.mu.Lock()
	h.builtin = NewBuiltinWebSearchUpstream(router, chains)
	h.rebuildCatalogLocked()
	h.mu.Unlock()
}

// RegisterCustomUpstream attaches an in-memory or test Upstream directly and updates the atomic catalog.
func (h *Hub) RegisterCustomUpstream(ctx context.Context, cfg ports.MCPServerConfig, u Upstream) error {
	if u == nil || strings.TrimSpace(cfg.ServerID) == "" {
		return ports.ErrMCPInvalidConfig
	}
	tools, err := u.RefreshTools(ctx)
	lastErr := ""
	connected := err == nil
	if err != nil {
		lastErr = err.Error()
	}
	_ = tools

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		_ = u.Close()
		return errors.New("mcp: hub closed")
	}
	if prev, ok := h.servers[cfg.ServerID]; ok && prev.upstream != nil && prev.upstream != u {
		_ = prev.upstream.Close()
	} else if !ok {
		h.orderIDs = append(h.orderIDs, cfg.ServerID)
		slices.Sort(h.orderIDs)
	}
	h.servers[cfg.ServerID] = &managedServerEntry{
		cfg:       cloneServerConfig(cfg),
		upstream:  u,
		connected: connected,
		lastErr:   lastErr,
	}
	h.rebuildCatalogLocked()
	return err
}

func (h *Hub) buildUpstream(cfg ports.MCPServerConfig) (Upstream, error) {
	switch cfg.Kind {
	case ports.MCPServerKindStdio:
		return NewStdioUpstream(cfg, h.supervisor, h.vault)
	case ports.MCPServerKindStreamableHTTP:
		return NewHTTPUpstream(cfg, h.guard, h.vault)
	default:
		return nil, ports.ErrMCPInvalidConfig
	}
}

func (h *Hub) ReloadServers(ctx context.Context) error {
	if h.configStore == nil {
		return nil
	}
	saved, err := h.configStore.LoadServers(ctx)
	if err != nil {
		return err
	}

	built := make([]*managedServerEntry, 0, len(saved))
	for _, cfg := range saved {
		entry := &managedServerEntry{cfg: cloneServerConfig(cfg)}
		if cfg.Enabled {
			u, buildErr := h.buildUpstream(cfg)
			if buildErr != nil {
				entry.lastErr = buildErr.Error()
			} else {
				entry.upstream = u
				if _, refErr := u.RefreshTools(ctx); refErr != nil {
					entry.lastErr = refErr.Error()
				} else {
					entry.connected = true
				}
			}
		}
		built = append(built, entry)
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		for _, e := range built {
			if e.upstream != nil {
				_ = e.upstream.Close()
			}
		}
		return errors.New("mcp: hub closed")
	}
	oldServers := h.servers
	h.servers = make(map[string]*managedServerEntry, len(built))
	h.orderIDs = make([]string, 0, len(built))
	for _, e := range built {
		h.servers[e.cfg.ServerID] = e
		h.orderIDs = append(h.orderIDs, e.cfg.ServerID)
	}
	slices.Sort(h.orderIDs)
	h.rebuildCatalogLocked()
	h.mu.Unlock()

	for _, old := range oldServers {
		if old.upstream != nil {
			_ = old.upstream.Close()
		}
	}
	return nil
}

// UpsertServer persists and activates (or updates) an external MCP server configuration.
// Notice network/process startup runs outside h.mu so slow upstreams never block catalog readers.
func (h *Hub) UpsertServer(ctx context.Context, cfg ports.MCPServerConfig) (ServerRuntimeStatus, error) {
	if err := ValidateServerConfig(cfg); err != nil {
		return ServerRuntimeStatus{}, err
	}
	nowMs := h.clock.NowUTC().UnixMilli()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return ServerRuntimeStatus{}, errors.New("mcp: hub closed")
	}
	if prev, exists := h.servers[cfg.ServerID]; exists && prev.cfg.CreatedAt > 0 {
		cfg.CreatedAt = prev.cfg.CreatedAt
	} else if cfg.CreatedAt == 0 {
		cfg.CreatedAt = nowMs
	}
	cfg.UpdatedAt = nowMs

	nextConfigs := make([]ports.MCPServerConfig, 0, len(h.servers)+1)
	replaced := false
	for _, id := range h.orderIDs {
		if id == cfg.ServerID {
			nextConfigs = append(nextConfigs, cloneServerConfig(cfg))
			replaced = true
		} else if existing, ok := h.servers[id]; ok {
			nextConfigs = append(nextConfigs, cloneServerConfig(existing.cfg))
		}
	}
	if !replaced {
		nextConfigs = append(nextConfigs, cloneServerConfig(cfg))
	}
	h.mu.Unlock()

	slices.SortFunc(nextConfigs, func(a, b ports.MCPServerConfig) int {
		return cmp.Compare(a.ServerID, b.ServerID)
	})
	if h.configStore != nil {
		if err := h.configStore.SaveServers(ctx, nextConfigs); err != nil {
			return ServerRuntimeStatus{}, err
		}
	}

	var newUpstream Upstream
	var connected bool
	var lastErr string
	if cfg.Enabled {
		u, err := h.buildUpstream(cfg)
		if err != nil {
			lastErr = err.Error()
		} else {
			newUpstream = u
			if _, refErr := u.RefreshTools(ctx); refErr != nil {
				lastErr = refErr.Error()
			} else {
				connected = true
			}
		}
	}

	var oldUpstream Upstream
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		if newUpstream != nil {
			_ = newUpstream.Close()
		}
		return ServerRuntimeStatus{}, errors.New("mcp: hub closed")
	}
	if prev, exists := h.servers[cfg.ServerID]; exists {
		oldUpstream = prev.upstream
	} else {
		h.orderIDs = append(h.orderIDs, cfg.ServerID)
		slices.Sort(h.orderIDs)
	}
	entry := &managedServerEntry{
		cfg:       cloneServerConfig(cfg),
		upstream:  newUpstream,
		connected: connected,
		lastErr:   lastErr,
	}
	h.servers[cfg.ServerID] = entry
	h.rebuildCatalogLocked()
	status := toRuntimeStatus(entry)
	h.mu.Unlock()

	if oldUpstream != nil {
		_ = oldUpstream.Close()
	}
	return status, nil
}

func (h *Hub) DeleteServer(ctx context.Context, serverID string) error {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" || serverID == ports.BuiltinWebSearchServerID {
		return ports.ErrMCPInvalidConfig
	}

	h.mu.Lock()
	if _, exists := h.servers[serverID]; !exists {
		h.mu.Unlock()
		return ports.ErrMCPServerNotFound
	}
	remaining := make([]ports.MCPServerConfig, 0, len(h.servers)-1)
	for _, id := range h.orderIDs {
		if id != serverID {
			if e, ok := h.servers[id]; ok {
				remaining = append(remaining, cloneServerConfig(e.cfg))
			}
		}
	}
	h.mu.Unlock()

	if h.configStore != nil {
		if err := h.configStore.SaveServers(ctx, remaining); err != nil {
			return err
		}
	}

	var oldUpstream Upstream
	h.mu.Lock()
	if prev, exists := h.servers[serverID]; exists {
		oldUpstream = prev.upstream
		delete(h.servers, serverID)
		h.orderIDs = slices.DeleteFunc(h.orderIDs, func(id string) bool { return id == serverID })
		h.rebuildCatalogLocked()
	}
	h.mu.Unlock()

	if oldUpstream != nil {
		_ = oldUpstream.Close()
	}
	return nil
}

func (h *Hub) ListServers() []ServerRuntimeStatus {
	h.mu.Lock()
	defer h.mu.Unlock()

	out := make([]ServerRuntimeStatus, 0, 1+len(h.orderIDs))
	if h.builtin != nil {
		out = append(out, ServerRuntimeStatus{
			Config: ports.MCPServerConfig{
				ServerID: ports.BuiltinWebSearchServerID,
				Name:     "Built-in WebSearch",
				Kind:     ports.MCPServerKindBuiltin,
				Enabled:  true,
			},
			Connected: true,
			Tools:     h.builtin.Tools(),
		})
	}
	for _, id := range h.orderIDs {
		if e, ok := h.servers[id]; ok {
			out = append(out, toRuntimeStatus(e))
		}
	}
	return out
}

func (h *Hub) GetServerConfig(serverID string) (ports.MCPServerConfig, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.servers[strings.TrimSpace(serverID)]
	if !ok || e == nil {
		return ports.MCPServerConfig{}, false
	}
	return cloneServerConfig(e.cfg), true
}

func toRuntimeStatus(e *managedServerEntry) ServerRuntimeStatus {
	var tools []ports.MCPToolDescriptor
	if e.upstream != nil {
		tools = e.upstream.Tools()
	}
	if tools == nil {
		tools = []ports.MCPToolDescriptor{}
	}
	return ServerRuntimeStatus{
		Config:    cloneServerConfig(e.cfg),
		Connected: e.connected,
		LastError: e.lastErr,
		Tools:     tools,
	}
}

func (h *Hub) rebuildCatalogLocked() {
	ordered := make([]catalogToolEntry, 0, 8)
	byName := make(map[string]catalogToolEntry, 8)
	var writeTools []string

	register := func(u Upstream, rawDesc ports.MCPToolDescriptor, allowDirectName bool) {
		desc := rawDesc
		upstreamName := desc.UpstreamName
		if upstreamName == "" {
			upstreamName = desc.Name
		}
		desc.UpstreamName = upstreamName
		qualified := desc.ServerID + "__" + upstreamName

		exposedName := desc.Name
		if !allowDirectName {
			if _, taken := byName[exposedName]; taken {
				exposedName = qualified
			}
		}
		desc.Name = exposedName

		readOnly := desc.Safety == ports.SafetyReadSafe
		destructive := desc.Safety == ports.SafetyWriteExec
		entry := catalogToolEntry{
			desc: desc,
			wire: ToolWireSpec{
				Name:        exposedName,
				Description: desc.Description,
				InputSchema: slices.Clone(desc.InputSchema),
				Annotations: &ToolAnnotations{
					ReadOnlyHint:    &readOnly,
					DestructiveHint: &destructive,
				},
			},
			upstream: u,
		}
		ordered = append(ordered, entry)
		byName[exposedName] = entry
		if desc.ServerID != ports.BuiltinWebSearchServerID && qualified != exposedName {
			if _, exists := byName[qualified]; !exists {
				byName[qualified] = entry
			}
		}
		if desc.Safety == ports.SafetyWriteExec {
			writeTools = append(writeTools, exposedName)
		}
	}

	if h.builtin != nil {
		for _, td := range h.builtin.Tools() {
			register(h.builtin, td, true)
		}
	}
	for _, id := range h.orderIDs {
		e := h.servers[id]
		if e == nil || !e.cfg.Enabled || e.upstream == nil {
			continue
		}
		for _, td := range e.upstream.Tools() {
			register(e.upstream, td, false)
		}
	}
	slices.Sort(writeTools)
	h.catalog.Store(&toolCatalogSnapshot{
		ordered:    ordered,
		byName:     byName,
		writeTools: writeTools,
	})
}

// WriteToolNames returns the sorted list of all currently registered SafetyWriteExec tool names.
func (h *Hub) WriteToolNames() []string {
	snap := h.catalog.Load()
	if snap == nil || len(snap.writeTools) == 0 {
		return nil
	}
	return slices.Clone(snap.writeTools)
}

func (h *Hub) HasWriteTool(name string) bool {
	snap := h.catalog.Load()
	if snap == nil {
		return false
	}
	entry, ok := snap.byName[strings.TrimSpace(name)]
	return ok && entry.desc.Safety == ports.SafetyWriteExec
}

// RevokeAllLeases bumps the policy revision on SubKeyMCPGate (Clock 3) AND cancels any
// pending Studio interactive approvals (Clock 2) created under older policy revisions.
func (h *Hub) RevokeAllLeases() (newPolicyRev uint64, revokedLeases int) {
	newPolicyRev, revokedLeases = h.gate.RevokeAllLeases()
	h.approvals.InvalidateBelowPolicyRev(newPolicyRev)
	return newPolicyRev, revokedLeases
}

func (h *Hub) InvalidateWindowGen(winGen uint64) int {
	return h.approvals.InvalidateWindowGen(winGen)
}

func (h *Hub) InvalidateAllApprovals() {
	h.approvals.InvalidateBelowPolicyRev(h.gate.CurrentPolicyRev() + 1)
}

// ResolveApproval resolves a pending Clock 2 Studio interactive approval handle.
func (h *Hub) ResolveApproval(opts ResolveOptions) (PendingApproval, error) {
	opts.CurrentPolicyRev = h.gate.CurrentPolicyRev()
	return h.approvals.Resolve(opts)
}

// CallStudioTool executes an MCP tool on behalf of built-in Studio:
//   - SafetyReadSafe tools run immediately under the 120s execution clock.
//   - Unleased SafetyWriteExec tools open a non-modal 330s Clock 2 approval handle WITHOUT
//     starting the 120s tool execution clock and WITHOUT holding any Hub or transport lock.
//   - Only after approval succeeds does the 120s tool execution timer begin.
//   - Expired, denied, or canceled approvals guarantee 0 upstream tool executions.
func (h *Hub) CallStudioTool(parentCtx context.Context, req StudioToolCallRequest) (CallToolResult, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	snap := h.catalog.Load()
	if snap == nil {
		return CallToolResult{}, ports.ErrMCPToolNotFound
	}
	entry, ok := snap.byName[strings.TrimSpace(req.ToolName)]
	if !ok {
		return CallToolResult{}, ports.ErrMCPToolNotFound
	}
	argsHash, err := CanonicalArgsHash(req.Arguments)
	if err != nil {
		return CallToolResult{}, ports.ErrMCPInvalidConfig
	}

	if entry.desc.Safety == ports.SafetyWriteExec {
		convID := strings.TrimSpace(req.ConversationID)
		authorizedByLease := convID != "" && h.gate.TryAuthorizeStudioSession(convID, entry.desc.Name, h.clock.NowUTC().UnixNano())
		if !authorizedByLease {
			policyRevAtRequest := h.gate.CurrentPolicyRev()
			handle, createErr := h.approvals.Create(parentCtx, ApprovalRequest{
				WinGen:            req.WinGen,
				ConversationID:    convID,
				ServerID:          entry.desc.ServerID,
				ToolName:          entry.desc.Name,
				ArgumentsPreview:  PreviewArgs(req.Arguments, 240),
				CanonicalArgsHash: argsHash,
				PolicyRev:         policyRevAtRequest,
			})
			if createErr != nil {
				return CallToolResult{}, createErr
			}

			// Wait on Clock 2 (330s) with ZERO Hub locks held and 120s execution clock PAUSED.
			termState := h.approvals.Wait(parentCtx, handle)
			switch termState {
			case ports.MCPApprovalStateAllowOnce:
				if parentCtx.Err() != nil || h.gate.CurrentPolicyRev() != policyRevAtRequest {
					return CallToolResult{}, ports.ErrMCPApprovalCanceled
				}
			case ports.MCPApprovalStateLease15m:
				if parentCtx.Err() != nil || h.gate.CurrentPolicyRev() != policyRevAtRequest {
					return CallToolResult{}, ports.ErrMCPApprovalCanceled
				}
				if convID != "" {
					// Mint a 15m conversation lease for future calls in this Studio conversation;
					// the current call was already explicitly authorized by this approval handle.
					_, _ = h.gate.GrantLease(WriteLeaseGrant{
						SubjectKind:  LeaseSubjectStudioConversation,
						SubjectID:    convID,
						AllowedTools: []string{entry.desc.Name},
						TTL:          ports.MaxMCPWriteLeaseTTL,
						MaxCalls:     ports.DefaultMCPWriteLeaseMaxCalls,
					})
				}
			case ports.MCPApprovalStateDenied:
				return CallToolResult{}, ports.ErrMCPApprovalDenied
			case ports.MCPApprovalStateExpired:
				return CallToolResult{}, ports.ErrMCPApprovalExpired
			default:
				return CallToolResult{}, ports.ErrMCPApprovalCanceled
			}
		}
	}

	if parentCtx.Err() != nil {
		return CallToolResult{}, parentCtx.Err()
	}

	// Start the 120s per-step tool execution timeout clock ONLY AFTER approval succeeded.
	execCtx, cancelExec := withClockTimeout(parentCtx, h.clock, h.toolExecTimeout)
	defer cancelExec()

	return entry.upstream.CallTool(execCtx, entry.desc.UpstreamName, defaultJSONObject(req.Arguments))
}

type clockTimeoutContext struct {
	context.Context
	clock    ports.Clock
	deadline time.Time
}

func (c *clockTimeoutContext) Deadline() (time.Time, bool) {
	if pd, ok := c.Context.Deadline(); ok && pd.Before(c.deadline) {
		return pd, true
	}
	return c.deadline, true
}

func (c *clockTimeoutContext) Err() error {
	err := c.Context.Err()
	if err == nil {
		return nil
	}
	if cause := context.Cause(c.Context); errors.Is(cause, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}

func withClockTimeout(parent context.Context, clock ports.Clock, d time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if d <= 0 {
		return context.WithCancel(parent)
	}
	deadline := clock.NowUTC().Add(d)
	baseCtx, cancel := context.WithCancelCause(parent)
	timer := clock.NewTimer(d)
	stopParent := context.AfterFunc(baseCtx, func() {
		timer.Stop()
	})
	go func() {
		select {
		case <-timer.C():
			cancel(context.DeadlineExceeded)
		case <-baseCtx.Done():
		}
	}()
	wrapped := &clockTimeoutContext{
		Context:  baseCtx,
		clock:    clock,
		deadline: deadline,
	}
	return wrapped, func() {
		stopParent()
		timer.Stop()
		cancel(nil)
	}
}

// ServeMCPHTTP implements ports.MCPHTTPHandler for http://127.0.0.1:8317/mcp.
// Unauthorized external write-tool calls take the lock-free < 50 µs fast-reject path
// (0 SQLite, 0 DNS, 0 UI waits) and return a JSON-RPC error containing "Do NOT retry".
func (h *Hub) ServeMCPHTTP(w http.ResponseWriter, r *http.Request, caller ports.MCPCaller) {
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONRPCResponse(w, http.StatusMethodNotAllowed, nil, nil, &ErrorObject{
			Code:    CodeInvalidRequest,
			Message: "POST required for /mcp JSON-RPC Streamable HTTP",
		})
		return
	}

	buf := inboundBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= 64*1024 {
			buf.Reset()
			inboundBufPool.Put(buf)
		}
	}()

	if r.Body != nil {
		_, err := buf.ReadFrom(io.LimitReader(r.Body, maxInboundMCPBodyBytes+1))
		if err != nil {
			writeJSONRPCResponse(w, http.StatusBadRequest, nil, nil, &ErrorObject{
				Code:    CodeParseError,
				Message: "failed reading JSON-RPC request body",
			})
			return
		}
		if buf.Len() > maxInboundMCPBodyBytes {
			writeJSONRPCResponse(w, http.StatusRequestEntityTooLarge, nil, nil, &ErrorObject{
				Code:    CodeInvalidRequest,
				Message: "MCP request body exceeds 4 MiB cap",
			})
			return
		}
	}

	if !caller.IsStudio {
		if rawID, toolNameBytes, ok := fastPeekToolsCall(buf.Bytes()); ok {
			if snap := h.catalog.Load(); snap != nil {
				if entry, exists := snap.byName[string(toolNameBytes)]; exists && entry.desc.Safety == ports.SafetyWriteExec {
					if !h.gate.CanViewWriteTool(caller.VirtualKeyID, entry.desc.Name, h.clock.NowUTC().UnixNano()) {
						writeFastUnauthorizedWrite(w, rawID)
						return
					}
				}
			}
		}
	}

	var req Request
	if err := json.Unmarshal(buf.Bytes(), &req); err != nil {
		writeJSONRPCResponse(w, http.StatusOK, nil, nil, &ErrorObject{
			Code:    CodeParseError,
			Message: "invalid JSON-RPC payload",
		})
		return
	}
	if req.JSONRPC != JSONRPCVersion || req.Method == "" {
		writeJSONRPCResponse(w, http.StatusOK, req.ID, nil, &ErrorObject{
			Code:    CodeInvalidRequest,
			Message: "jsonrpc 2.0 and method are required",
		})
		return
	}

	switch req.Method {
	case "tools/call":
		h.handleHTTPTooolsCall(w, r, caller, req)

	case "tools/list":
		h.handleHTTPToolsList(w, caller, req)

	case "initialize":
		protoVer := DefaultProtocolVersion
		if len(req.Params) > 0 {
			var p InitializeParams
			if json.Unmarshal(req.Params, &p) == nil && p.ProtocolVersion != "" {
				protoVer = p.ProtocolVersion
			}
		}
		writeJSONRPCResponse(w, http.StatusOK, req.ID, InitializeResult{
			ProtocolVersion: protoVer,
			Capabilities:    ServerCapabilities{Tools: &ToolsCapability{ListChanged: true}},
			ServerInfo:      ServerInfo{Name: "cpa-mcp-hub", Version: "1.0.0"},
		}, nil)

	case "ping":
		writeJSONRPCResponse(w, http.StatusOK, req.ID, map[string]any{}, nil)

	default:
		if req.IsNotification() {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPCResponse(w, http.StatusOK, req.ID, nil, &ErrorObject{
			Code:    CodeMethodNotFound,
			Message: "method not found: " + req.Method,
		})
	}
}

func (h *Hub) handleHTTPToolsList(w http.ResponseWriter, caller ports.MCPCaller, req Request) {
	snap := h.catalog.Load()
	if snap == nil {
		writeJSONRPCResponse(w, http.StatusOK, req.ID, ToolsListResult{Tools: []ToolWireSpec{}}, nil)
		return
	}
	nowNano := h.clock.NowUTC().UnixNano()
	visible := make([]ToolWireSpec, 0, len(snap.ordered))
	for i := 0; i < len(snap.ordered); i++ {
		item := snap.ordered[i]
		if !caller.IsStudio && item.desc.Safety == ports.SafetyWriteExec {
			if !h.gate.CanViewWriteTool(caller.VirtualKeyID, item.desc.Name, nowNano) {
				continue
			}
		}
		visible = append(visible, item.wire)
	}
	writeJSONRPCResponse(w, http.StatusOK, req.ID, ToolsListResult{Tools: visible}, nil)
}

func (h *Hub) handleHTTPTooolsCall(w http.ResponseWriter, r *http.Request, caller ports.MCPCaller, req Request) {
	var params CallToolParams
	if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) != nil || params.Name == "" {
		writeJSONRPCResponse(w, http.StatusOK, req.ID, nil, &ErrorObject{
			Code:    CodeInvalidParams,
			Message: "tools/call requires non-empty tool name. Do NOT retry with malformed params.",
		})
		return
	}

	snap := h.catalog.Load()
	if snap == nil {
		writeFastUnauthorizedWrite(w, req.ID)
		return
	}
	entry, ok := snap.byName[params.Name]
	if !ok {
		writeJSONRPCResponse(w, http.StatusOK, req.ID, nil, &ErrorObject{
			Code:    CodeInvalidParams,
			Message: "unknown or unauthorized MCP tool. Do NOT retry.",
		})
		return
	}

	if !caller.IsStudio {
		// External Headless CLI Fast-Reject Track: < 50 µs lock-free atomic snapshot check.
		// NEVER block on UI popups, SQLite, or DNS.
		if entry.desc.Safety == ports.SafetyWriteExec {
			if !h.gate.TryAuthorizeWrite(caller.VirtualKeyID, entry.desc.Name, h.clock.NowUTC().UnixNano()) {
				writeFastUnauthorizedWrite(w, req.ID)
				return
			}
		}
		if _, err := CanonicalArgsHash(params.Arguments); err != nil {
			writeJSONRPCResponse(w, http.StatusOK, req.ID, nil, &ErrorObject{
				Code:    CodeInvalidParams,
				Message: "invalid tool JSON arguments. Do NOT retry.",
			})
			return
		}
		execCtx, cancelExec := withClockTimeout(r.Context(), h.clock, h.toolExecTimeout)
		defer cancelExec()

		res, callErr := entry.upstream.CallTool(execCtx, entry.desc.UpstreamName, defaultJSONObject(params.Arguments))
		if callErr != nil {
			writeJSONRPCResponse(w, http.StatusOK, req.ID, nil, &ErrorObject{
				Code:    CodeInternalError,
				Message: callErr.Error(),
			})
			return
		}
		writeJSONRPCResponse(w, http.StatusOK, req.ID, res, nil)
		return
	}

	// Built-in Studio Interactive Track: supports Clock 2 (330s) approval + paused 120s execution clock.
	winGen := caller.WinGen
	if winGen == 0 {
		if rawGen := strings.TrimSpace(r.Header.Get("X-CPA-Win-Gen")); rawGen != "" {
			if parsed, err := strconv.ParseUint(rawGen, 10, 64); err == nil {
				winGen = parsed
			}
		}
	}
	convID := caller.ConversationID
	if convID == "" {
		convID = strings.TrimSpace(r.Header.Get("X-CPA-Conversation-Id"))
	}

	res, err := h.CallStudioTool(r.Context(), StudioToolCallRequest{
		WinGen:         winGen,
		ConversationID: convID,
		ToolName:       entry.desc.Name,
		Arguments:      params.Arguments,
	})
	if err != nil {
		code := CodeInternalError
		if errors.Is(err, ports.ErrMCPApprovalDenied) || errors.Is(err, ports.ErrMCPApprovalExpired) || errors.Is(err, ports.ErrMCPApprovalCanceled) {
			code = CodeApprovalRejected
		}
		writeJSONRPCResponse(w, http.StatusOK, req.ID, nil, &ErrorObject{
			Code:    code,
			Message: err.Error(),
		})
		return
	}
	writeJSONRPCResponse(w, http.StatusOK, req.ID, res, nil)
}

func (h *Hub) Close() error {
	h.approvals.Close()
	h.gate.RevokeAllLeases()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	upstreams := make([]Upstream, 0, len(h.servers)+1)
	if h.builtin != nil {
		upstreams = append(upstreams, h.builtin)
	}
	for _, e := range h.servers {
		if e.upstream != nil {
			upstreams = append(upstreams, e.upstream)
		}
	}
	h.servers = make(map[string]*managedServerEntry)
	h.orderIDs = nil
	h.catalog.Store(&toolCatalogSnapshot{byName: make(map[string]catalogToolEntry)})
	h.mu.Unlock()

	var joined error
	for _, u := range upstreams {
		joined = errors.Join(joined, u.Close())
	}
	return joined
}

var _ ports.MCPHTTPHandler = (*Hub)(nil)
