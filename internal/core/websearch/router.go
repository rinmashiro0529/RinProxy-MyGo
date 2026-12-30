package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/ports"
)

const (
	RouterSearchTimeout = 10 * time.Second
	RouterFetchTimeout  = 20 * time.Second
)

type routeEntry struct {
	Descriptor
	NewSearch func(http.RoundTripper) Searcher
	NewFetch  func(http.RoundTripper, netguard.Guard) Fetcher
}

func (r *Registry) routeEntry(id string) (routeEntry, bool) {
	if id == "corefetch" {
		return coreFetchEntry(), true
	}
	entry, ok := r.entry(id)
	if !ok {
		return routeEntry{}, false
	}
	if id == "exa" {
		return exaEntry(), true
	}
	return routeEntry{Descriptor: entry.descriptor, NewSearch: entry.newSearcher}, true
}

// RouteProviders includes fetch-only providers; List retains its v1 search contract.
func (r *Registry) RouteProviders() []Descriptor {
	list := make([]Descriptor, 0, len(r.order)+1)
	for _, id := range r.order {
		entry, _ := r.routeEntry(id)
		list = append(list, copyDescriptor(entry.Descriptor))
	}
	return append(list, coreFetchEntry().Descriptor)
}

type Router struct {
	registry *Registry
	vault    ports.SecretStore
	wire     http.RoundTripper
	cooldown *CooldownTracker
	cpaHosts func() ([]string, error)
	now      func() time.Time
	guard    netguard.Guard
}

func NewRouter(registry *Registry, vault ports.SecretStore, wire http.RoundTripper, tracker *CooldownTracker, cpaHosts func() ([]string, error), clock func() time.Time) *Router {
	if registry == nil {
		registry = DefaultRegistry()
	}
	if wire == nil {
		wire = NewTransport()
	}
	if clock == nil {
		clock = time.Now
	}
	if tracker == nil {
		tracker = NewCooldownTracker(clock)
	}
	return &Router{registry: registry, vault: vault, wire: wire, cooldown: tracker, cpaHosts: cpaHosts, now: clock}
}

type RequestBudget struct {
	MaxRequests int
	// Optional live generation/binding permission, checked before cache and dispatch.
	Authorized func() bool
}
type RouteAttempt struct {
	Provider string
	Reason   Reason
	Sent     bool
	Elapsed  time.Duration
}
type routeResult[T any] struct {
	Outcome                    T
	Attempts                   []RouteAttempt
	FromCache, BudgetExhausted bool
	FallbackFrom               string
	FallbackReason             Reason
}
type RouteSearchResult = routeResult[SearchOutcome]
type RouteFetchResult = routeResult[FetchOutcome]
type flight[T any] struct {
	done   chan struct{}
	result T
}
type Session struct {
	router     *Router
	mu         sync.Mutex
	remaining  int
	authorized func() bool
	searches   map[string]*flight[RouteSearchResult]
	fetches    map[string]*flight[RouteFetchResult]
}

func (r *Router) NewSession(b RequestBudget) *Session {
	n := b.MaxRequests
	if n <= 0 || n > 16 {
		n = 16
	}
	return &Session{router: r, remaining: n, authorized: b.Authorized, searches: map[string]*flight[RouteSearchResult]{}, fetches: map[string]*flight[RouteFetchResult]{}}
}
func (s *Session) permission(ctx context.Context) Reason {
	if ctx.Err() != nil {
		return ReasonFailed
	}
	if s.authorized != nil && !s.authorized() {
		return ReasonBlocked
	}
	return ReasonCompleted
}
func (s *Session) reserve() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.remaining == 0 {
		return false
	}
	s.remaining--
	return true
}

// The chain is supplied by the caller from user configuration, never by the model.
func (s *Session) Search(ctx context.Context, q SearchQuery, chain []string) RouteSearchResult {
	fail := func(reason Reason) RouteSearchResult {
		return RouteSearchResult{Outcome: SearchOutcome{Reason: reason}}
	}
	if r := s.permission(ctx); r != ReasonCompleted {
		return fail(r)
	}
	q.Text = strings.Join(strings.Fields(q.Text), " ")
	q.Max = ClampMax(q.Max)
	if q.Text == "" || !validRecency(q.Recency) {
		return fail(ReasonInvalidRequest)
	}
	out := once(ctx, s, s.searches, cacheKey(q, chain), fail, func() RouteSearchResult {
		return route(ctx, s, chain, CapSearch, RouterSearchTimeout, func(id string, r Reason) SearchOutcome { return SearchOutcome{Provider: id, Reason: r} }, func(ctx context.Context, e routeEntry, key []byte) (SearchOutcome, Reason, time.Duration) {
			res := e.NewSearch(s.router.wire).Search(ctx, key, q)
			return res, res.Reason, res.RetryAfter
		})
	})
	out.Outcome.Sources = slices.Clone(out.Outcome.Sources)
	out.Outcome.CostMicros = copyCost(out.Outcome.CostMicros)
	return out
}
func copyCost(p *int64) *int64 {
	if p == nil {
		return nil
	}
	n := *p
	return &n
}

// Fetch requires a URL resolved by the caller from the generation's authorized
// source table. Even cache hits must pass the current CPA/public-host policy.
func (s *Session) Fetch(ctx context.Context, req FetchRequest, chain []string) RouteFetchResult {
	fail := func(reason Reason) RouteFetchResult { return RouteFetchResult{Outcome: FetchOutcome{Reason: reason}} }
	if r := s.permission(ctx); r != ReasonCompleted {
		return fail(r)
	}
	if len(chain) == 0 {
		return fail(ReasonNotConfigured)
	}
	if !ValidatePublicURL(req.URL) {
		return fail(ReasonInvalidRequest)
	}
	u, _ := url.Parse(req.URL)
	guard := s.router.guard
	if s.router.cpaHosts != nil {
		hosts, err := s.router.cpaHosts()
		if err != nil {
			return fail(ReasonBlocked)
		}
		guard.Excluded = slices.Clone(hosts)
	}
	check, cancel := context.WithTimeout(ctx, RouterFetchTimeout)
	err := guard.Validate(check, u, false)
	cancel()
	if ctx.Err() != nil {
		return fail(ReasonFailed)
	}
	if err != nil {
		return fail(ReasonBlocked)
	}
	req.Focus = strings.TrimSpace(req.Focus)
	out := once(ctx, s, s.fetches, cacheKey(req, chain), fail, func() RouteFetchResult {
		return route(ctx, s, chain, CapFetch, RouterFetchTimeout, func(id string, r Reason) FetchOutcome { return FetchOutcome{Provider: id, Reason: r} }, func(ctx context.Context, e routeEntry, key []byte) (FetchOutcome, Reason, time.Duration) {
			res := e.NewFetch(s.router.wire, guard).Fetch(ctx, key, req)
			return res, res.Reason, res.RetryAfter
		})
	})
	out.Outcome.CostMicros = copyCost(out.Outcome.CostMicros)
	return out
}
func cacheKey(q any, chain []string) string { b, _ := json.Marshal([]any{q, chain}); return string(b) }
func once[T any](ctx context.Context, s *Session, m map[string]*flight[routeResult[T]], key string, fail func(Reason) routeResult[T], run func() routeResult[T]) routeResult[T] {
	if r := s.permission(ctx); r != ReasonCompleted {
		return fail(r)
	}
	s.mu.Lock()
	f, cached := m[key]
	if !cached {
		f = &flight[routeResult[T]]{done: make(chan struct{})}
		m[key] = f
	}
	s.mu.Unlock()
	if cached {
		select {
		case <-ctx.Done():
			return fail(ReasonFailed)
		case <-f.done:
		}
	} else {
		f.result = run()
		close(f.done)
	}
	if r := s.permission(ctx); r != ReasonCompleted {
		out := fail(r)
		out.Attempts = slices.Clone(f.result.Attempts)
		return out
	}
	out := f.result
	out.FromCache = cached
	out.Attempts = slices.Clone(out.Attempts)
	return out
}
func canFallback(r Reason) bool {
	return r == ReasonNotConfigured || r == ReasonUnavailable || r == ReasonRateLimited || r == ReasonOutOfCredits
}

func route[T any](ctx context.Context, s *Session, chain []string, cap Capability, timeout time.Duration, empty func(string, Reason) T, call func(context.Context, routeEntry, []byte) (T, Reason, time.Duration)) routeResult[T] {
	r := s.router
	out := routeResult[T]{Outcome: empty("", ReasonNotConfigured)}
	for _, id := range chain {
		if reason := s.permission(ctx); reason != ReasonCompleted {
			out.Outcome = empty("", reason)
			break
		}
		entry, ok := r.registry.routeEntry(id)
		if !ok {
			out.Outcome = empty("", ReasonInvalidRequest)
			break
		}
		state := r.cooldown.snapshot(id)
		reason := ReasonNotConfigured
		var sent bool
		var elapsed time.Duration
		if !state.until.IsZero() {
			reason = state.reason
			out.Outcome = empty(id, reason)
		} else if !slices.Contains(entry.Capabilities, cap) {
			out.Outcome = empty(id, reason)
		} else {
			var key []byte
			key, reason = r.key(entry)
			if reason == ReasonCompleted {
				if reason = s.permission(ctx); reason != ReasonCompleted {
					clear(key)
					out.Outcome = empty(id, reason)
					break
				}
				if !s.reserve() {
					clear(key)
					out.Outcome = empty(id, ReasonFailed)
					out.BudgetExhausted = true
					break
				}
				started := r.now()
				attempt, cancel := context.WithTimeout(ctx, timeout)
				var retry time.Duration
				out.Outcome, reason, retry = call(attempt, entry, key)
				clear(key)
				sent = true
				elapsed = r.now().Sub(started)
				expired := attempt.Err() != nil
				cancel()
				if expired {
					reason = ReasonFailed
					out.Outcome = empty(id, reason)
				} else {
					r.cooldown.Record(id, state.revision, reason, retry)
				}
			} else {
				clear(key)
				out.Outcome = empty(id, reason)
			}
		}
		if n := len(out.Attempts); n > 0 && out.FallbackFrom == "" {
			out.FallbackFrom = out.Attempts[n-1].Provider
			out.FallbackReason = out.Attempts[n-1].Reason
		}
		out.Attempts = append(out.Attempts, RouteAttempt{Provider: id, Reason: reason, Sent: sent, Elapsed: elapsed})
		if !canFallback(reason) {
			break
		}
	}
	return out
}
func (r *Router) key(entry routeEntry) ([]byte, Reason) {
	if !entry.NeedsKey {
		return nil, ReasonCompleted
	}
	if r.vault == nil {
		return nil, ReasonNotConfigured
	}
	raw, err := r.vault.Get(ports.Search, entry.ID)
	if errors.Is(err, ports.ErrNotFound) {
		return raw, ReasonNotConfigured
	}
	if err != nil {
		return raw, ReasonFailed
	}
	_, reason := ValidateKey(raw)
	return raw, reason
}
