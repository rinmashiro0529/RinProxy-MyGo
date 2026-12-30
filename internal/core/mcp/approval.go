package mcp

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const (
	approvalStatePending uint32 = iota
	approvalStateAllowOnce
	approvalStateLease15m
	approvalStateDenied
	approvalStateExpired
	approvalStateCanceled

	maxRetainedTerminalApprovals = 16384
)

func decodeApprovalState(raw uint32) ports.MCPApprovalTerminalState {
	switch raw {
	case approvalStateAllowOnce:
		return ports.MCPApprovalStateAllowOnce
	case approvalStateLease15m:
		return ports.MCPApprovalStateLease15m
	case approvalStateDenied:
		return ports.MCPApprovalStateDenied
	case approvalStateExpired:
		return ports.MCPApprovalStateExpired
	case approvalStateCanceled:
		return ports.MCPApprovalStateCanceled
	default:
		return ports.MCPApprovalStatePending
	}
}

func encodeApprovalAction(action ports.MCPApprovalAction) (uint32, bool) {
	switch action {
	case ports.MCPApprovalAllowOnce:
		return approvalStateAllowOnce, true
	case ports.MCPApprovalLease15m:
		return approvalStateLease15m, true
	case ports.MCPApprovalDeny:
		return approvalStateDenied, true
	default:
		return 0, false
	}
}

func terminalStateError(st ports.MCPApprovalTerminalState) error {
	switch st {
	case ports.MCPApprovalStateDenied:
		return ports.ErrMCPApprovalDenied
	case ports.MCPApprovalStateExpired:
		return ports.ErrMCPApprovalExpired
	case ports.MCPApprovalStateCanceled:
		return ports.ErrMCPApprovalCanceled
	default:
		return ports.ErrMCPApprovalNotFound
	}
}

type ApprovalRequest struct {
	WinGen            uint64
	ConversationID    string
	ServerID          string
	ToolName          string
	ArgumentsPreview  string
	CanonicalArgsHash string
	PolicyRev         uint64
}

type PendingApproval struct {
	ApprovalID        string                         `json:"approvalId"`
	WinGen            uint64                         `json:"winGen"`
	ConversationID    string                         `json:"conversationId"`
	ServerID          string                         `json:"serverId"`
	ToolName          string                         `json:"toolName"`
	ArgumentsPreview  string                         `json:"argumentsPreview"`
	CanonicalArgsHash string                         `json:"canonicalArgsHash"`
	PolicyRev         uint64                         `json:"policyRev"`
	State             ports.MCPApprovalTerminalState `json:"state"`
	CreatedAtMs       int64                          `json:"createdAtMs"`
	ExpiresAtMs       int64                          `json:"expiresAtMs"`
}

type ResolveOptions struct {
	ApprovalID                string
	Action                    ports.MCPApprovalAction
	ExpectedWinGen            uint64
	RequireWinGenMatch        bool
	ExpectedConversationID    string
	ExpectedCanonicalArgsHash string
	CurrentPolicyRev          uint64
}

// ApprovalHandle represents a single Studio interactive tool approval (Clock 2: 330s).
// An atomic CompareAndSwap guarantees each handle transitions out of pending at most once
// into a unique terminal state.
type ApprovalHandle struct {
	id                string
	winGen            uint64
	conversationID    string
	serverID          string
	toolName          string
	argumentsPreview  string
	canonicalArgsHash string
	policyRev         uint64
	createdAt         time.Time
	expiresAt         time.Time
	parentCtx         context.Context
	stopAfter         func() bool

	state       atomic.Uint32
	transitions atomic.Uint32
	done        chan struct{}
}

func (h *ApprovalHandle) ID() string { return h.id }

func (h *ApprovalHandle) TerminalState() ports.MCPApprovalTerminalState {
	if h == nil {
		return ports.MCPApprovalStateCanceled
	}
	return decodeApprovalState(h.state.Load())
}

// TransitionCount returns how many terminal state transitions occurred (always 0 while pending, 1 once terminal).
func (h *ApprovalHandle) TransitionCount() uint32 {
	if h == nil {
		return 0
	}
	return h.transitions.Load()
}

func (h *ApprovalHandle) Snapshot() PendingApproval {
	return PendingApproval{
		ApprovalID:        h.id,
		WinGen:            h.winGen,
		ConversationID:    h.conversationID,
		ServerID:          h.serverID,
		ToolName:          h.toolName,
		ArgumentsPreview:  h.argumentsPreview,
		CanonicalArgsHash: h.canonicalArgsHash,
		PolicyRev:         h.policyRev,
		State:             h.TerminalState(),
		CreatedAtMs:       h.createdAt.UnixMilli(),
		ExpiresAtMs:       h.expiresAt.UnixMilli(),
	}
}

func (h *ApprovalHandle) tryFinish(target uint32) bool {
	if target == approvalStatePending {
		return false
	}
	if !h.state.CompareAndSwap(approvalStatePending, target) {
		return false
	}
	h.transitions.Add(1)
	if h.stopAfter != nil {
		h.stopAfter()
	}
	close(h.done)
	return true
}

// ApprovalRegistry governs Clock 2 (330s Studio interactive non-modal write-tool approvals)
// physically isolated from Clock 1 (2m L3 modal confirm) and Clock 3 (15m write leases)
// as well as the 120s per-step tool execution timeout.
type ApprovalRegistry struct {
	clock  ports.Clock
	ttl    time.Duration
	nextID atomic.Uint64
	prefix string

	mu            sync.Mutex
	closed        bool
	pending       map[string]*ApprovalHandle
	terminal      map[string]*ApprovalHandle
	terminalOrder []string
	changed       chan struct{}
}

func NewApprovalRegistry(clock ports.Clock, ttl time.Duration) *ApprovalRegistry {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	if ttl <= 0 {
		ttl = ports.StudioInteractiveApprovalTTL
	}
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return &ApprovalRegistry{
		clock:   clock,
		ttl:     ttl,
		prefix:  "appr-" + hex.EncodeToString(raw[:]) + "-",
		pending: make(map[string]*ApprovalHandle),
		terminal: make(map[string]*ApprovalHandle),
		changed: make(chan struct{}),
	}
}

func (r *ApprovalRegistry) mintID() string {
	seq := r.nextID.Add(1)
	return r.prefix + strconv.FormatUint(seq, 10)
}

func (r *ApprovalRegistry) Create(parentCtx context.Context, req ApprovalRequest) (*ApprovalHandle, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if strings.TrimSpace(req.ToolName) == "" || strings.TrimSpace(req.CanonicalArgsHash) == "" {
		return nil, ports.ErrMCPInvalidConfig
	}

	now := r.clock.NowUTC()
	h := &ApprovalHandle{
		id:                r.mintID(),
		winGen:            req.WinGen,
		conversationID:    strings.TrimSpace(req.ConversationID),
		serverID:          strings.TrimSpace(req.ServerID),
		toolName:          strings.TrimSpace(req.ToolName),
		argumentsPreview:  req.ArgumentsPreview,
		canonicalArgsHash: strings.TrimSpace(req.CanonicalArgsHash),
		policyRev:         req.PolicyRev,
		createdAt:         now,
		expiresAt:         now.Add(r.ttl),
		parentCtx:         parentCtx,
		done:              make(chan struct{}),
	}

	if parentCtx.Err() != nil {
		h.tryFinish(approvalStateCanceled)
		r.mu.Lock()
		r.recordTerminalLocked(h)
		r.mu.Unlock()
		return h, ports.ErrMCPApprovalCanceled
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		h.tryFinish(approvalStateCanceled)
		return h, ports.ErrMCPApprovalCanceled
	}
	r.pending[h.id] = h
	r.notifyLocked()
	r.mu.Unlock()

	h.stopAfter = context.AfterFunc(parentCtx, func() {
		r.finishHandle(h, approvalStateCanceled)
	})
	if parentCtx.Err() != nil {
		r.finishHandle(h, approvalStateCanceled)
	}
	return h, nil
}

func (r *ApprovalRegistry) finishHandle(h *ApprovalHandle, target uint32) bool {
	if h == nil || !h.tryFinish(target) {
		return false
	}
	r.mu.Lock()
	delete(r.pending, h.id)
	r.recordTerminalLocked(h)
	r.notifyLocked()
	r.mu.Unlock()
	return true
}

func (r *ApprovalRegistry) recordTerminalLocked(h *ApprovalHandle) {
	if _, exists := r.terminal[h.id]; exists {
		return
	}
	if len(r.terminalOrder) >= maxRetainedTerminalApprovals {
		evict := r.terminalOrder[0]
		r.terminalOrder[0] = ""
		r.terminalOrder = r.terminalOrder[1:]
		delete(r.terminal, evict)
	}
	r.terminal[h.id] = h
	r.terminalOrder = append(r.terminalOrder, h.id)
}

func (r *ApprovalRegistry) notifyLocked() {
	close(r.changed)
	r.changed = make(chan struct{})
}

// Wait blocks until the approval handle reaches its single terminal state via user
// resolution, 330s clock expiry, parent context cancellation, window close, or shutdown.
func (r *ApprovalRegistry) Wait(parentCtx context.Context, h *ApprovalHandle) ports.MCPApprovalTerminalState {
	if h == nil {
		return ports.MCPApprovalStateCanceled
	}
	if st := h.TerminalState(); st != ports.MCPApprovalStatePending {
		return st
	}
	if parentCtx == nil {
		parentCtx = h.parentCtx
	}
	now := r.clock.NowUTC()
	if !now.Before(h.expiresAt) {
		r.finishHandle(h, approvalStateExpired)
		return h.TerminalState()
	}
	if parentCtx != nil && parentCtx.Err() != nil {
		r.finishHandle(h, approvalStateCanceled)
		return h.TerminalState()
	}

	timer := r.clock.NewTimer(h.expiresAt.Sub(now))
	defer timer.Stop()

	if parentCtx != nil {
		select {
		case <-h.done:
			return h.TerminalState()
		case <-parentCtx.Done():
			r.finishHandle(h, approvalStateCanceled)
			return h.TerminalState()
		case <-timer.C():
			r.finishHandle(h, approvalStateExpired)
			return h.TerminalState()
		}
	}

	select {
	case <-h.done:
		return h.TerminalState()
	case <-timer.C():
		r.finishHandle(h, approvalStateExpired)
		return h.TerminalState()
	}
}

// Resolve transitions a pending approval handle according to a Studio user decision.
// At t >= 330,000ms (!now.Before(expiresAt)), the handle is strictly expired and never approves.
func (r *ApprovalRegistry) Resolve(opts ResolveOptions) (PendingApproval, error) {
	targetState, ok := encodeApprovalAction(opts.Action)
	if !ok || strings.TrimSpace(opts.ApprovalID) == "" {
		return PendingApproval{}, ports.ErrMCPInvalidConfig
	}

	r.mu.Lock()
	h, isPending := r.pending[opts.ApprovalID]
	var termHandle *ApprovalHandle
	if !isPending {
		termHandle = r.terminal[opts.ApprovalID]
	}
	r.mu.Unlock()

	if !isPending {
		if termHandle != nil {
			return termHandle.Snapshot(), terminalStateError(termHandle.TerminalState())
		}
		return PendingApproval{}, ports.ErrMCPApprovalNotFound
	}

	now := r.clock.NowUTC()
	if !now.Before(h.expiresAt) {
		r.finishHandle(h, approvalStateExpired)
		return h.Snapshot(), terminalStateError(h.TerminalState())
	}
	if h.parentCtx != nil && h.parentCtx.Err() != nil {
		r.finishHandle(h, approvalStateCanceled)
		return h.Snapshot(), terminalStateError(h.TerminalState())
	}
	if opts.CurrentPolicyRev != 0 && h.policyRev != opts.CurrentPolicyRev {
		r.finishHandle(h, approvalStateCanceled)
		return h.Snapshot(), ports.ErrMCPApprovalCanceled
	}
	if opts.RequireWinGenMatch && h.winGen != opts.ExpectedWinGen {
		return h.Snapshot(), ports.ErrMCPApprovalNotFound
	}
	if opts.ExpectedConversationID != "" && h.conversationID != opts.ExpectedConversationID {
		return h.Snapshot(), ports.ErrMCPApprovalNotFound
	}
	if opts.ExpectedCanonicalArgsHash != "" && h.canonicalArgsHash != opts.ExpectedCanonicalArgsHash {
		return h.Snapshot(), ports.ErrMCPInvalidConfig
	}

	if !r.finishHandle(h, targetState) {
		return h.Snapshot(), terminalStateError(h.TerminalState())
	}
	return h.Snapshot(), nil
}

// ReapExpired sweeps any pending handles whose 330s deadline has passed at the current clock time.
func (r *ApprovalRegistry) ReapExpired() int {
	now := r.clock.NowUTC()
	r.mu.Lock()
	var due []*ApprovalHandle
	for _, h := range r.pending {
		if !now.Before(h.expiresAt) {
			due = append(due, h)
		}
	}
	r.mu.Unlock()

	reaped := 0
	for _, h := range due {
		if r.finishHandle(h, approvalStateExpired) {
			reaped++
		}
	}
	return reaped
}

func (r *ApprovalRegistry) ListPending() []PendingApproval {
	v, _ := r.Watch()
	return v
}

func (r *ApprovalRegistry) Watch() ([]PendingApproval, <-chan struct{}) {
	r.ReapExpired()
	now := r.clock.NowUTC()

	r.mu.Lock()
	ch := r.changed
	out := make([]PendingApproval, 0, len(r.pending))
	for _, h := range r.pending {
		if now.Before(h.expiresAt) && h.TerminalState() == ports.MCPApprovalStatePending {
			out = append(out, h.Snapshot())
		}
	}
	r.mu.Unlock()

	slices.SortFunc(out, func(a, b PendingApproval) int {
		if c := cmp.Compare(a.CreatedAtMs, b.CreatedAtMs); c != 0 {
			return c
		}
		return cmp.Compare(a.ApprovalID, b.ApprovalID)
	})
	return out, ch
}

func (r *ApprovalRegistry) GetSnapshot(approvalID string) (PendingApproval, bool) {
	r.ReapExpired()
	r.mu.Lock()
	h, ok := r.pending[approvalID]
	if !ok {
		h, ok = r.terminal[approvalID]
	}
	r.mu.Unlock()
	if !ok || h == nil {
		return PendingApproval{}, false
	}
	return h.Snapshot(), true
}

func (r *ApprovalRegistry) InvalidateWindowGen(winGen uint64) int {
	r.mu.Lock()
	var targets []*ApprovalHandle
	for _, h := range r.pending {
		if h.winGen == winGen {
			targets = append(targets, h)
		}
	}
	r.mu.Unlock()

	canceled := 0
	for _, h := range targets {
		if r.finishHandle(h, approvalStateCanceled) {
			canceled++
		}
	}
	return canceled
}

func (r *ApprovalRegistry) InvalidateConversation(conversationID string) int {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return 0
	}
	r.mu.Lock()
	var targets []*ApprovalHandle
	for _, h := range r.pending {
		if h.conversationID == conversationID {
			targets = append(targets, h)
		}
	}
	r.mu.Unlock()

	canceled := 0
	for _, h := range targets {
		if r.finishHandle(h, approvalStateCanceled) {
			canceled++
		}
	}
	return canceled
}

func (r *ApprovalRegistry) InvalidateBelowPolicyRev(minPolicyRev uint64) int {
	r.mu.Lock()
	var targets []*ApprovalHandle
	for _, h := range r.pending {
		if h.policyRev < minPolicyRev {
			targets = append(targets, h)
		}
	}
	r.mu.Unlock()

	canceled := 0
	for _, h := range targets {
		if r.finishHandle(h, approvalStateCanceled) {
			canceled++
		}
	}
	return canceled
}

func (r *ApprovalRegistry) Close() {
	r.mu.Lock()
	r.closed = true
	targets := make([]*ApprovalHandle, 0, len(r.pending))
	for _, h := range r.pending {
		targets = append(targets, h)
	}
	r.mu.Unlock()

	for _, h := range targets {
		r.finishHandle(h, approvalStateCanceled)
	}
}
