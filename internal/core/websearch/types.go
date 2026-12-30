package websearch

import (
	"context"
	"time"
)

type Capability string

const (
	CapSearch Capability = "search"
	CapFetch  Capability = "fetch"
)

type Recency string

const (
	RecencyAny   Recency = ""
	RecencyDay   Recency = "day"
	RecencyWeek  Recency = "week"
	RecencyMonth Recency = "month"
	RecencyYear  Recency = "year"
)

type Reason string

const (
	ReasonCompleted      Reason = "completed"
	ReasonNotConfigured  Reason = "notConfigured"
	ReasonKeyRejected    Reason = "keyRejected"
	ReasonOutOfCredits   Reason = "outOfCredits"
	ReasonRateLimited    Reason = "rateLimited"
	ReasonUnavailable    Reason = "unavailable"
	ReasonBlocked        Reason = "blocked"
	ReasonInvalidRequest Reason = "invalidRequest"
	ReasonFailed         Reason = "failed"
)

// Tier values identify how a provider is implemented. Built-in providers are
// native fixed-endpoint adapters; MCP-backed providers remain a later opt-in.
const (
	TierNative = "native"
	TierMCP    = "mcp"
)

type Features struct {
	Recency bool `json:"recency"`
}

type Descriptor struct {
	ID           string       `json:"id"`
	DisplayName  string       `json:"displayName"`
	Capabilities []Capability `json:"capabilities"`
	NeedsKey     bool         `json:"needsKey"`
	Endpoint     string       `json:"-"`
	Supports     Features     `json:"supports"`
	Tier         string       `json:"tier"`
	LegacyV1     bool         `json:"legacyV1"`
}

type Source struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Excerpt   string `json:"excerpt"`
	Published string `json:"published,omitempty"`
	Provider  string `json:"provider"`
}

type SearchOutcome struct {
	Reason     Reason        `json:"reason"`
	Sources    []Source      `json:"sources,omitempty"`
	RetryAfter time.Duration `json:"retryAfter"`
	// CostMicros is nil when cost is unknown and zero only when the provider
	// explicitly reports a free response.
	CostMicros *int64        `json:"costMicros,omitempty"`
	Provider   string        `json:"provider"`
	Elapsed    time.Duration `json:"elapsed"`
}

type FetchOutcome struct {
	Reason     Reason        `json:"reason"`
	Title      string        `json:"title"`
	URL        string        `json:"url"`
	Content    string        `json:"content"`
	RetryAfter time.Duration `json:"retryAfter"`
	CostMicros *int64        `json:"costMicros,omitempty"`
	Provider   string        `json:"provider"`
	Elapsed    time.Duration `json:"elapsed"`
}

type SearchQuery struct {
	Text    string  `json:"text"`
	Max     int     `json:"max"`
	Recency Recency `json:"recency,omitempty"`
}

type FetchRequest struct {
	URL   string `json:"url"`
	Focus string `json:"focus,omitempty"`
}

type Searcher interface {
	Search(ctx context.Context, key []byte, q SearchQuery) SearchOutcome
}

type Fetcher interface {
	Fetch(ctx context.Context, key []byte, req FetchRequest) FetchOutcome
}
