package transport

import (
	"container/list"
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
)

// Scope{} is management-only. Retain one anonymous scope per CAP client, not per route.
type Scope struct {
	account   string
	capClient *byte
}

func AccountScope(id string) Scope { return Scope{account: id} }
func NewAnonymousCAPScope() Scope  { return Scope{capClient: new(byte)} }

type Lane uint8

const (
	LaneInteractive Lane = iota
	LaneBulk
)

const (
	InteractiveLanePermits = 4
	BulkLanePermits        = 2
	MaxCoordinatorWaiters  = 64
	RouteForbiddenTTL      = 5 * time.Minute
)

type AuthState uint8

const (
	AuthHealthy AuthState = iota
	AuthOpen
	AuthHalfOpen
)

var authBackoffSteps = [...]time.Duration{
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

// NormalizeRouteKey canonicalizes management endpoint paths or route identifiers
// into comparable relative route keys (e.g. "/v8/management/observability/logs?x=1" -> "observability/logs").
func NormalizeRouteKey(routeKey string) string {
	k := strings.TrimSpace(routeKey)
	if i := strings.IndexAny(k, "?#"); i >= 0 {
		k = k[:i]
	}
	k = strings.ToLower(strings.Trim(k, "/"))
	for _, prefix := range []string{"v8/management/", "v0/management/"} {
		if strings.HasPrefix(k, prefix) {
			k = strings.TrimPrefix(k, prefix)
			break
		}
	}
	if k == "v8/management" || k == "v0/management" {
		return ""
	}
	return strings.Trim(k, "/")
}

// IsRootAuthRoute reports whether HTTP 403 on routeKey indicates node-wide
// management credential rejection rather than a sub-endpoint/WAF restriction.
func IsRootAuthRoute(routeKey string) bool {
	switch NormalizeRouteKey(routeKey) {
	case "", "config", "credentials", "auth-files", "handshake":
		return true
	default:
		return false
	}
}

func defaultLaneForScope(s Scope) Lane {
	if s.capClient != nil {
		return LaneBulk
	}
	return LaneInteractive
}

func normalizeLane(lane Lane) Lane {
	if lane == LaneBulk {
		return LaneBulk
	}
	return LaneInteractive
}

func copyTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	v := t
	return &v
}

type waiter struct {
	ctx        context.Context
	lane       Lane
	scope      Scope
	routeKey   string
	ready      chan struct{}
	err        error
	granted    bool
	isProbe    bool
	authGen    uint64
	dispatched bool
}

type lanePool struct {
	active int
	limit  int
	queue  list.List
}

type permitLease struct {
	lane    Lane
	isProbe bool
	authGen uint64
}

type ManagementCoordinator struct {
	mu                  sync.Mutex
	clock               ports.Clock
	lanes               [2]lanePool
	authState           AuthState
	authStatus          int
	authFailures        int
	authOpenUntil       time.Time
	probeInFlight       bool
	authGen             uint64
	routeForbiddenUntil map[string]time.Time
	deadlines           map[Scope]time.Time
}

func NewManagementCoordinator(clock ports.Clock) *ManagementCoordinator {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	c := &ManagementCoordinator{
		clock:               clock,
		routeForbiddenUntil: make(map[string]time.Time),
		deadlines:           make(map[Scope]time.Time),
	}
	c.lanes[LaneInteractive].limit = InteractiveLanePermits
	c.lanes[LaneBulk].limit = BulkLanePermits
	return c
}

func (s Scope) layer() domain.Layer {
	if s.capClient != nil {
		return domain.CAPResource
	}
	if s.account != "" {
		return domain.Upstream
	}
	return domain.Management
}

func (c *ManagementCoordinator) advanceExpiredAuthLocked(now time.Time) {
	if c.authState == AuthOpen && !now.Before(c.authOpenUntil) {
		c.authState = AuthHalfOpen
	}
}

func (c *ManagementCoordinator) authOpenErrorLocked() error {
	k := domain.ManagementUnauthorized
	status := c.authStatus
	if status == 403 {
		k = domain.ManagementForbidden
	} else if status == 0 {
		status = 401
	}
	err := failure(k, domain.Management, status)
	err.RetryAt = copyTime(c.authOpenUntil)
	return err
}

func (c *ManagementCoordinator) blockedLocked(s Scope, routeKey string, now time.Time) error {
	c.advanceExpiredAuthLocked(now)
	if c.authState == AuthOpen {
		return c.authOpenErrorLocked()
	}
	if s.capClient == nil {
		if norm := NormalizeRouteKey(routeKey); norm != "" {
			if until, ok := c.routeForbiddenUntil[norm]; ok {
				if until.After(now) {
					err := failure(domain.ManagementForbidden, domain.Management, 403)
					err.RetryAt = copyTime(until)
					return err
				}
				delete(c.routeForbiddenUntil, norm)
			}
		}
	}
	for _, key := range []Scope{{}, s} {
		if t, ok := c.deadlines[key]; ok {
			if t.After(now) {
				return &domain.CPAError{Kind: domain.RateLimited, Layer: key.layer(), StatusCode: 429, RetryAt: copyTime(t)}
			}
			delete(c.deadlines, key)
		}
	}
	return nil
}

// AuthState reports the node-wide management authentication circuit state.
func (c *ManagementCoordinator) AuthState() AuthState {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.advanceExpiredAuthLocked(c.clock.NowUTC())
	return c.authState
}

// ResetAuthCircuit immediately heals the management authentication circuit,
// clears sub-route 403 isolation timers, resets backoff to step 0, and wakes waiters.
func (c *ManagementCoordinator) ResetAuthCircuit() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.authGen++
	c.healAuthLocked()
	clear(c.routeForbiddenUntil)
	c.dispatchLocked()
}

// Check has no side effects on permit ownership. Even a cache-bypassing caller
// must enter WithPermit before doing I/O: a previous Check can already be stale.
func (c *ManagementCoordinator) Check(s Scope) error {
	return c.CheckRoute(s, "")
}

func (c *ManagementCoordinator) CheckRoute(s Scope, routeKey string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blockedLocked(s, routeKey, c.clock.NowUTC())
}

func (c *ManagementCoordinator) checkRequestLocked(ctx context.Context, s Scope, routeKey string, now time.Time) error {
	if e := ctx.Err(); e != nil {
		return ioFailure(e, domain.Local)
	}
	return c.blockedLocked(s, routeKey, now)
}

func (c *ManagementCoordinator) tryAdmitLocked(lane Lane, s Scope) (permitLease, bool) {
	p := &c.lanes[lane]
	if p.active >= p.limit {
		return permitLease{}, false
	}
	if c.authState == AuthHalfOpen {
		if c.probeInFlight {
			return permitLease{}, false
		}
		if s.capClient == nil {
			c.probeInFlight = true
			p.active++
			return permitLease{lane: lane, isProbe: true, authGen: c.authGen}, true
		}
	}
	p.active++
	return permitLease{lane: lane, isProbe: false, authGen: c.authGen}, true
}

// dispatchLocked visits blocked/cancelled waiters even when all permits are held,
// prioritizing LaneInteractive over LaneBulk for Half-Open probe selection.
func (c *ManagementCoordinator) dispatchLocked() {
	now := c.clock.NowUTC()
	for _, lane := range []Lane{LaneInteractive, LaneBulk} {
		p := &c.lanes[lane]
		for it := p.queue.Front(); it != nil; {
			next := it.Next()
			w := it.Value.(*waiter)
			w.err = c.checkRequestLocked(w.ctx, w.scope, w.routeKey, now)
			if w.err != nil {
				w.dispatched = true
				p.queue.Remove(it)
				close(w.ready)
				it = next
				continue
			}
			if lease, ok := c.tryAdmitLocked(lane, w.scope); ok {
				w.granted = true
				w.isProbe = lease.isProbe
				w.authGen = lease.authGen
				w.dispatched = true
				p.queue.Remove(it)
				close(w.ready)
			}
			it = next
		}
	}
}

func (c *ManagementCoordinator) acquire(ctx context.Context, lane Lane, s Scope, routeKey string) (permitLease, error) {
	lane = normalizeLane(lane)
	c.mu.Lock()
	now := c.clock.NowUTC()
	if e := c.checkRequestLocked(ctx, s, routeKey, now); e != nil {
		c.mu.Unlock()
		return permitLease{}, e
	}
	p := &c.lanes[lane]
	if p.queue.Len() == 0 {
		if lease, ok := c.tryAdmitLocked(lane, s); ok {
			c.mu.Unlock()
			return lease, nil
		}
	}
	if p.queue.Len() >= MaxCoordinatorWaiters {
		c.mu.Unlock()
		return permitLease{}, failure(domain.RequestRejected, domain.Local, 0)
	}
	w := &waiter{ctx: ctx, lane: lane, scope: s, routeKey: routeKey, ready: make(chan struct{})}
	it := p.queue.PushBack(w)
	c.mu.Unlock()

	select {
	case <-w.ready:
		if w.err != nil {
			return permitLease{}, w.err
		}
		return permitLease{lane: lane, isProbe: w.isProbe, authGen: w.authGen}, nil
	case <-ctx.Done():
		c.mu.Lock()
		if !w.dispatched {
			p.queue.Remove(it)
		}
		if w.granted {
			p.active--
			if w.isProbe && w.authGen == c.authGen {
				c.probeInFlight = false
			}
		}
		c.dispatchLocked()
		c.mu.Unlock()
		return permitLease{}, ioFailure(ctx.Err(), domain.Local)
	}
}

func (c *ManagementCoordinator) releasePermitLocked(lease permitLease) {
	c.lanes[lease.lane].active--
	if lease.isProbe && lease.authGen == c.authGen && c.authState == AuthHalfOpen {
		c.probeInFlight = false
	}
	c.dispatchLocked()
}

func (c *ManagementCoordinator) healAuthLocked() {
	c.authState = AuthHealthy
	c.authStatus = 0
	c.authFailures = 0
	c.authOpenUntil = time.Time{}
	c.probeInFlight = false
}

func (c *ManagementCoordinator) openAuthLocked(status int, now time.Time) {
	if status != 403 {
		status = 401
	}
	c.advanceExpiredAuthLocked(now)
	if c.authState == AuthOpen && now.Before(c.authOpenUntil) {
		c.probeInFlight = false
		return
	}
	idx := min(c.authFailures, len(authBackoffSteps)-1)
	d := authBackoffSteps[idx]
	if c.authFailures < len(authBackoffSteps) {
		c.authFailures++
	}
	c.authState = AuthOpen
	c.authStatus = status
	c.authOpenUntil = now.Add(d)
	c.probeInFlight = false
}

func (c *ManagementCoordinator) recordRateLimitLocked(s Scope, layer domain.Layer, retryAt *time.Time, now time.Time) {
	key := s
	switch layer {
	case domain.Management:
		if s.capClient != nil {
			return
		}
		key = Scope{}
	case domain.Upstream:
		if s.account == "" {
			return
		}
	case domain.CAPResource:
		if s.capClient == nil {
			return
		}
	default:
		return
	}
	deadline := now.Add(time.Minute)
	if retryAt != nil && (layer != domain.CAPResource || retryAt.After(now)) {
		deadline = *retryAt
	}
	if deadline.After(c.deadlines[key]) {
		c.deadlines[key] = deadline
	}
}

func (c *ManagementCoordinator) recordManagementStatusLocked(routeKey string, statusCode int, retryAt *time.Time, gen uint64, now time.Time) {
	if gen != c.authGen {
		return
	}
	c.advanceExpiredAuthLocked(now)
	switch {
	case statusCode == 401:
		c.openAuthLocked(401, now)
		return
	case statusCode == 403:
		if IsRootAuthRoute(routeKey) {
			c.openAuthLocked(403, now)
			return
		}
		norm := NormalizeRouteKey(routeKey)
		until := now.Add(RouteForbiddenTTL)
		if until.After(c.routeForbiddenUntil[norm]) {
			c.routeForbiddenUntil[norm] = until
		}
		if c.authState == AuthHalfOpen {
			c.healAuthLocked()
		}
		return
	case statusCode == 429:
		c.recordRateLimitLocked(Scope{}, domain.Management, retryAt, now)
	}
	if statusCode >= 100 && statusCode <= 599 && c.authState == AuthHalfOpen {
		c.healAuthLocked()
	}
}

// RecordManagementStatus records an observed HTTP status on an authenticated
// management route, isolating non-root 403 responses and healing Half-Open probes.
func (c *ManagementCoordinator) RecordManagementStatus(routeKey string, statusCode int, retryAt *time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.NowUTC()
	c.recordManagementStatusLocked(routeKey, statusCode, retryAt, c.authGen, now)
	c.dispatchLocked()
}

func (c *ManagementCoordinator) recordErrorLocked(s Scope, routeKey string, err *domain.CPAError, isProbe bool, gen uint64, now time.Time) {
	if gen != c.authGen {
		return
	}
	c.advanceExpiredAuthLocked(now)
	if s.capClient == nil && err.Layer == domain.Management {
		switch err.Kind {
		case domain.ManagementUnauthorized:
			c.openAuthLocked(401, now)
			return
		case domain.ManagementForbidden:
			if IsRootAuthRoute(routeKey) {
				c.openAuthLocked(403, now)
				return
			}
			norm := NormalizeRouteKey(routeKey)
			until := now.Add(RouteForbiddenTTL)
			if until.After(c.routeForbiddenUntil[norm]) {
				c.routeForbiddenUntil[norm] = until
			}
			if isProbe && c.authState == AuthHalfOpen {
				c.healAuthLocked()
			}
			return
		}
		if err.Kind == domain.RateLimited {
			c.recordRateLimitLocked(s, err.Layer, err.RetryAt, now)
		}
		if isProbe && c.authState == AuthHalfOpen {
			if err.StatusCode >= 100 && err.StatusCode <= 599 {
				c.healAuthLocked()
			} else {
				c.probeInFlight = false
			}
		}
		return
	}
	if err.Kind == domain.RateLimited {
		c.recordRateLimitLocked(s, err.Layer, err.RetryAt, now)
	}
	// An upstream envelope status means the management endpoint itself returned 2xx.
	if isProbe && s.capClient == nil && err.Layer == domain.Upstream && c.authState == AuthHalfOpen {
		c.healAuthLocked()
	}
}

// AcquireLane acquires a permit on the requested concurrency lane for routeKey.
// Callers must invoke the returned release function exactly once when finished.
func (c *ManagementCoordinator) AcquireLane(ctx context.Context, lane Lane, routeKey string) (func(), error) {
	return c.AcquireScopeLane(ctx, lane, Scope{}, routeKey)
}

// AcquireScopeLane acquires a permit on lane for scope s and routeKey.
func (c *ManagementCoordinator) AcquireScopeLane(ctx context.Context, lane Lane, s Scope, routeKey string) (func(), error) {
	lease, err := c.acquire(ctx, lane, s, routeKey)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.releasePermitLocked(lease)
		})
	}, nil
}

// WithPermit surrounds one bounded request, including api-call envelope parsing.
// No force flag is accepted: cache policy cannot override a circuit. Record an
// observed block before releasing the permit, even if the caller just cancelled.
func (c *ManagementCoordinator) WithPermit(ctx context.Context, s Scope, op func() error) error {
	return c.WithLanePermit(ctx, defaultLaneForScope(s), s, "", op)
}

// WithLanePermit surrounds one bounded request on an explicit concurrency lane and routeKey.
func (c *ManagementCoordinator) WithLanePermit(ctx context.Context, lane Lane, s Scope, routeKey string, op func() error) error {
	lease, e := c.acquire(ctx, lane, s, routeKey)
	if e != nil {
		return e
	}
	c.mu.Lock()
	e = c.checkRequestLocked(ctx, s, routeKey, c.clock.NowUTC())
	if e != nil {
		c.releasePermitLocked(lease)
		c.mu.Unlock()
		return e
	}
	c.mu.Unlock()

	e = op()

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.NowUTC()
	if e == nil {
		if lease.authGen == c.authGen && s.capClient == nil && c.authState == AuthHalfOpen {
			c.healAuthLocked()
		}
	} else {
		var ce *domain.CPAError
		if errors.As(e, &ce) {
			c.recordErrorLocked(s, routeKey, ce, lease.isProbe, lease.authGen, now)
			e = ce
		} else {
			if lease.isProbe && lease.authGen == c.authGen && c.authState == AuthHalfOpen {
				c.probeInFlight = false
			}
			e = ioFailure(e, domain.Local)
		}
	}
	c.releasePermitLocked(lease)
	if block := c.checkRequestLocked(ctx, s, routeKey, now); block != nil {
		return block
	}
	return e
}
