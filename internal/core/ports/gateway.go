package ports

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
)

const DefaultMaxTotalAttempts = 4

type BillingTier string

const (
	BillingTier0Subscription BillingTier = "tier0_subscription"
	BillingTier1Metered      BillingTier = "tier1_metered"
)

type SpilloverPolicy string

const (
	SpilloverFailClosed SpilloverPolicy = "fail_closed"
	SpilloverAllow      SpilloverPolicy = "allow"
)

type CacheClass string

const (
	CacheClassNone            CacheClass = "none"
	CacheClassGatewayResponse CacheClass = "gateway_response_cache"
	CacheClassUpstreamPrompt  CacheClass = "upstream_prompt_cache"
	CacheClassShadowTraffic   CacheClass = "shadow_traffic"
)

type ContinuationKind string

const (
	CleanTurnBoundary  ContinuationKind = "clean_turn_boundary"
	LockedContinuation ContinuationKind = "locked_continuation"
)

type WireProtocol string

const (
	ProtocolOpenAIChat      WireProtocol = "openai_chat"
	ProtocolOpenAIResponses WireProtocol = "openai_responses"
	ProtocolAnthropic       WireProtocol = "anthropic_messages"
	ProtocolGemini          WireProtocol = "gemini_contents"
)

var (
	ErrRetryBudgetExhausted  = errors.New("retry_budget_exhausted")
	ErrReplayAfterPublish    = errors.New("replay_forbidden_after_publish")
	ErrDriverNotReady        = errors.New("gateway_driver_not_ready")
	ErrUnsupportedConversion = errors.New("unsupported_protocol_feature")
)

// PublishBarrier linearizes downstream response publication. Once MarkPublished
// runs (strictly before writing the first downstream header or body byte), any
// associated RetryBudget is exhausted immediately so mid-stream drops never replay.
type PublishBarrier struct {
	published atomic.Bool
	budget    *RetryBudget
}

func NewPublishBarrier(budget *RetryBudget) *PublishBarrier {
	b := &PublishBarrier{budget: budget}
	if budget != nil {
		budget.bindBarrier(b)
	}
	return b
}

// MarkPublished transitions the barrier to published and zeroes remaining retries.
// It returns true on the winning transition and false if already published.
func (b *PublishBarrier) MarkPublished() bool {
	if b == nil {
		return false
	}
	won := b.published.CompareAndSwap(false, true)
	if b.budget != nil {
		b.budget.Exhaust()
	}
	return won
}

func (b *PublishBarrier) Published() bool {
	return b != nil && b.published.Load()
}

// RetryBudget enforces a single request-wide upstream attempt cap shared across
// built-in Chat, Relay Edge, and CPASDKDriver (default MaxTotalAttempts = 4).
type RetryBudget struct {
	max       int32
	used      atomic.Int32
	exhausted atomic.Bool
	barrier   atomic.Pointer[PublishBarrier]
}

func NewRetryBudget(maxTotalAttempts int) *RetryBudget {
	if maxTotalAttempts <= 0 {
		maxTotalAttempts = DefaultMaxTotalAttempts
	}
	return &RetryBudget{max: int32(maxTotalAttempts)}
}

func (r *RetryBudget) bindBarrier(b *PublishBarrier) {
	if r != nil && b != nil {
		r.barrier.Store(b)
	}
}

// TryAcquireAttempt atomically consumes 1 upstream outbound attempt slot.
// Returns (1-based attemptNo, true) when permitted, or (0, false) when exhausted
// or already published downstream.
func (r *RetryBudget) TryAcquireAttempt() (int, bool) {
	if r == nil {
		return 1, true
	}
	if r.exhausted.Load() {
		return 0, false
	}
	if b := r.barrier.Load(); b != nil && b.Published() {
		r.exhausted.Store(true)
		return 0, false
	}
	for {
		cur := r.used.Load()
		if cur >= r.max || r.exhausted.Load() {
			return 0, false
		}
		next := cur + 1
		if r.used.CompareAndSwap(cur, next) {
			if b := r.barrier.Load(); b != nil && b.Published() {
				r.exhausted.Store(true)
				return 0, false
			}
			return int(next), true
		}
	}
}

func (r *RetryBudget) Exhaust() {
	if r != nil {
		r.exhausted.Store(true)
	}
}

func (r *RetryBudget) UsedAttempts() int {
	if r == nil {
		return 0
	}
	return int(r.used.Load())
}

func (r *RetryBudget) MaxAttempts() int {
	if r == nil {
		return DefaultMaxTotalAttempts
	}
	return int(r.max)
}

func (r *RetryBudget) Remaining() int {
	if r == nil {
		return DefaultMaxTotalAttempts
	}
	if r.exhausted.Load() {
		return 0
	}
	if b := r.barrier.Load(); b != nil && b.Published() {
		return 0
	}
	rem := int(r.max - r.used.Load())
	if rem < 0 {
		return 0
	}
	return rem
}

type GatewayExecuteRequest struct {
	RequestID      string
	Scope          string
	VirtualKeyID   string
	Protocol       WireProtocol
	Method         string
	Path           string
	RawQuery       string
	Model          string
	Headers        http.Header
	Body           io.Reader
	ContentLength  int64
	Streaming      bool
	BillingTier    BillingTier
	Continuation   ContinuationKind
}

type GatewayUsageMetrics struct {
	InputUncachedTokens       int64
	UpstreamCacheReadTokens   int64
	UpstreamCacheWrite5mTokens int64
	UpstreamCacheWrite1hTokens int64
	OutputTokens              int64
	ReasoningTokens           int64
	CacheClass                CacheClass
	GatewayCacheHit           bool
	BillingTier               BillingTier
	ProviderID                string
	AccountID                 string
	UpstreamModel             string
}

type GatewayExecuteResponse struct {
	StatusCode  int
	Headers     http.Header
	Body        io.ReadCloser
	AttemptNo   int
	ProviderID  string
	AccountID   string
	Usage       func() GatewayUsageMetrics
}

// ExecutionAdapter executes an admitted gateway request against an upstream pool.
type ExecutionAdapter interface {
	Name() string
	Ready() bool
	Models(ctx context.Context) ([]string, error)
	Execute(ctx context.Context, req GatewayExecuteRequest, budget *RetryBudget, barrier *PublishBarrier) (GatewayExecuteResponse, error)
	Close() error
}

// CPASDKDriver wraps github.com/router-for-me/CLIProxyAPI/v8/sdk/... inside
// internal/platform/cpasdk so Core never transitively imports golang.org/x/sys.
type CPASDKDriver interface {
	ExecutionAdapter
	ReloadCredentials(ctx context.Context) error
}
