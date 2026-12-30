package cooldown

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const MaxMicroHoldDuration = 6 * time.Second

var (
	ErrCooldownExceedsHold        = errors.New("cooldown_exceeds_micro_hold_cap")
	ErrNoCandidates               = errors.New("no_candidate_accounts")
	ErrStaleRouteGeneration       = errors.New("stale_route_generation")
	ErrUpstreamSlotHeldDuringWait = errors.New("upstream_slot_held_during_micro_hold")
	ErrDuplicateBudgetReservation = errors.New("duplicate_budget_reservation_on_switch")
)

type HoldOutcome string

const (
	HoldOutcomeReady       HoldOutcome = "ready"
	HoldOutcomeWaitedReady HoldOutcome = "waited_ready"
	HoldOutcomeSwitchedNow HoldOutcome = "switched_now"
)

type HoldRequest struct {
	RequestID        string
	ReservationID    string
	RetryBudget      *ports.RetryBudget
	Candidates       []string
	ExplicitWait     time.Duration
	UpstreamSlotHeld bool
}

type HoldDecision struct {
	Outcome           HoldOutcome
	SelectedAccountID string
	RouteGeneration   uint64
	ReservationID     string
	RetryBudget       *ports.RetryBudget
	Waited            time.Duration
}

type routeSession struct {
	requestID              string
	reservationID          string
	retryBudget            *ports.RetryBudget
	routeGen               atomic.Uint64
	cancelled              atomic.Bool
	holding                atomic.Bool
	switchCh               chan uint64
	staleCallbacksFenced   atomic.Int64
	budgetReservationBinds atomic.Int64
}

// MicroHold coordinates short in-memory waits (<= 6s) when all candidate
// accounts are in brief cooldown, driven by a controllable ports.Clock.
// Waiting requests never hold shard locks or upstream concurrency slots.
type MicroHold struct {
	clock     ports.Clock
	mu        sync.Mutex
	cooldowns map[string]time.Time
	sessions  map[string]*routeSession
	holdingN  atomic.Int64
}

func NewMicroHold(clock ports.Clock) *MicroHold {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	return &MicroHold{
		clock:     clock,
		cooldowns: make(map[string]time.Time),
		sessions:  make(map[string]*routeSession),
	}
}

func (m *MicroHold) HoldingCount() int64 {
	return m.holdingN.Load()
}

func (m *MicroHold) SetCooldown(accountID string, d time.Duration) {
	if accountID == "" {
		return
	}
	until := m.clock.NowUTC().Add(d)
	m.mu.Lock()
	if d <= 0 {
		delete(m.cooldowns, accountID)
	} else {
		m.cooldowns[accountID] = until
	}
	m.mu.Unlock()
}

func (m *MicroHold) ClearCooldown(accountID string) {
	m.mu.Lock()
	delete(m.cooldowns, accountID)
	m.mu.Unlock()
}

func (m *MicroHold) RemainingCooldown(accountID string) time.Duration {
	now := m.clock.NowUTC()
	m.mu.Lock()
	until, ok := m.cooldowns[accountID]
	m.mu.Unlock()
	if !ok || !until.After(now) {
		return 0
	}
	return until.Sub(now)
}

func (m *MicroHold) getOrCreateSession(req HoldRequest) (*routeSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if s, ok := m.sessions[req.RequestID]; ok {
		if req.ReservationID != "" && s.reservationID != "" && req.ReservationID != s.reservationID {
			return nil, ErrDuplicateBudgetReservation
		}
		if req.RetryBudget != nil && s.retryBudget != nil && req.RetryBudget != s.retryBudget {
			return nil, errors.New("retry_budget_replaced_on_reroute")
		}
		return s, nil
	}

	s := &routeSession{
		requestID:     req.RequestID,
		reservationID: req.ReservationID,
		retryBudget:   req.RetryBudget,
		switchCh:      make(chan uint64, 1),
	}
	s.routeGen.Store(1)
	if req.ReservationID != "" {
		s.budgetReservationBinds.Store(1)
	}
	m.sessions[req.RequestID] = s
	return s, nil
}

func (m *MicroHold) FinishRequest(requestID string) {
	m.mu.Lock()
	if s, ok := m.sessions[requestID]; ok {
		s.cancelled.Store(true)
		delete(m.sessions, requestID)
	}
	m.mu.Unlock()
}

func (m *MicroHold) CurrentGeneration(requestID string) uint64 {
	m.mu.Lock()
	s := m.sessions[requestID]
	m.mu.Unlock()
	if s == nil {
		return 0
	}
	return s.routeGen.Load()
}

func (m *MicroHold) StaleCallbacksFenced(requestID string) int64 {
	m.mu.Lock()
	s := m.sessions[requestID]
	m.mu.Unlock()
	if s == nil {
		return 0
	}
	return s.staleCallbacksFenced.Load()
}

// SwitchNow increments routeGeneration for an active request and immediately
// wakes any in-flight MicroHold wait without re-reserving budget or resetting RetryBudget.
func (m *MicroHold) SwitchNow(requestID string) (uint64, bool) {
	m.mu.Lock()
	s := m.sessions[requestID]
	m.mu.Unlock()
	if s == nil || s.cancelled.Load() {
		return 0, false
	}
	newGen := s.routeGen.Add(1)
	// Drain any older queued generation notification and push the latest generation.
	select {
	case <-s.switchCh:
	default:
	}
	select {
	case s.switchCh <- newGen:
	default:
	}
	return newGen, true
}

// ExecuteForGeneration runs fn (such as dialing upstream) only if ctx is live,
// the session has not been cancelled, and gen matches the current routeGeneration.
func (m *MicroHold) ExecuteForGeneration(ctx context.Context, requestID string, gen uint64, fn func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	s := m.sessions[requestID]
	m.mu.Unlock()
	if s == nil || s.cancelled.Load() {
		return context.Canceled
	}
	if s.routeGen.Load() != gen {
		s.staleCallbacksFenced.Add(1)
		return ErrStaleRouteGeneration
	}
	return fn(ctx)
}

// ScheduleGenerationCallback schedules a timer bound to a specific routeGeneration.
// If SwitchNow advances routeGeneration or the client cancels before expiry, fn is strictly fenced out.
func (m *MicroHold) ScheduleGenerationCallback(ctx context.Context, requestID string, gen uint64, d time.Duration, fn func()) ports.Timer {
	timer := m.clock.NewTimer(d)
	m.mu.Lock()
	s := m.sessions[requestID]
	m.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			timer.Stop()
			if s != nil {
				s.cancelled.Store(true)
			}
			return
		case <-timer.C():
			if ctx.Err() != nil {
				if s != nil {
					s.cancelled.Store(true)
				}
				return
			}
			if s == nil || s.cancelled.Load() {
				return
			}
			if s.routeGen.Load() != gen {
				s.staleCallbacksFenced.Add(1)
				return
			}
			fn()
		}
	}()
	return timer
}

func (m *MicroHold) selectCandidate(candidates []string) (readyAcc string, soonestAcc string, minWait time.Duration) {
	now := m.clock.NowUTC()
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, acc := range candidates {
		until, ok := m.cooldowns[acc]
		if !ok || !until.After(now) {
			return acc, "", 0
		}
		rem := until.Sub(now)
		if soonestAcc == "" || rem < minWait {
			soonestAcc = acc
			minWait = rem
		}
	}
	return "", soonestAcc, minWait
}

// Hold evaluates candidate cooldowns and, if all candidates are in short cooldown
// (<= 6s), waits in memory without holding any mutex or upstream concurrency slot.
func (m *MicroHold) Hold(ctx context.Context, req HoldRequest) (HoldDecision, error) {
	if req.UpstreamSlotHeld {
		return HoldDecision{}, ErrUpstreamSlotHeldDuringWait
	}
	if req.RequestID == "" {
		return HoldDecision{}, errors.New("missing_request_id")
	}
	if err := ctx.Err(); err != nil {
		return HoldDecision{}, err
	}

	sess, err := m.getOrCreateSession(req)
	if err != nil {
		return HoldDecision{}, err
	}
	if sess.cancelled.Load() {
		return HoldDecision{}, context.Canceled
	}

	var (
		waitDur    time.Duration
		soonestAcc string
	)
	if len(req.Candidates) > 0 {
		readyAcc, nextAcc, minWait := m.selectCandidate(req.Candidates)
		if readyAcc != "" {
			return HoldDecision{
				Outcome:           HoldOutcomeReady,
				SelectedAccountID: readyAcc,
				RouteGeneration:   sess.routeGen.Load(),
				ReservationID:     sess.reservationID,
				RetryBudget:       sess.retryBudget,
			}, nil
		}
		soonestAcc = nextAcc
		waitDur = minWait
	} else if req.ExplicitWait > 0 {
		waitDur = req.ExplicitWait
	} else {
		return HoldDecision{}, ErrNoCandidates
	}

	if waitDur <= 0 {
		return HoldDecision{
			Outcome:           HoldOutcomeReady,
			SelectedAccountID: soonestAcc,
			RouteGeneration:   sess.routeGen.Load(),
			ReservationID:     sess.reservationID,
			RetryBudget:       sess.retryBudget,
		}, nil
	}
	if waitDur > MaxMicroHoldDuration {
		return HoldDecision{
			RouteGeneration: sess.routeGen.Load(),
			ReservationID:   sess.reservationID,
			RetryBudget:     sess.retryBudget,
		}, ErrCooldownExceedsHold
	}

	waitGen := sess.routeGen.Load()
	startTime := m.clock.NowUTC()
	timer := m.clock.NewTimer(waitDur)
	defer timer.Stop()

	sess.holding.Store(true)
	m.holdingN.Add(1)
	defer func() {
		sess.holding.Store(false)
		m.holdingN.Add(-1)
	}()

	// Re-check generation after arming timer so a concurrent SwitchNow never races past select.
	if curGen := sess.routeGen.Load(); curGen > waitGen {
		return HoldDecision{
			Outcome:         HoldOutcomeSwitchedNow,
			RouteGeneration: curGen,
			ReservationID:   sess.reservationID,
			RetryBudget:     sess.retryBudget,
			Waited:          m.clock.NowUTC().Sub(startTime),
		}, nil
	}

	for {
		select {
		case <-ctx.Done():
			sess.cancelled.Store(true)
			return HoldDecision{}, ctx.Err()

		case switchedGen := <-sess.switchCh:
			if err := ctx.Err(); err != nil {
				sess.cancelled.Store(true)
				return HoldDecision{}, err
			}
			curGen := sess.routeGen.Load()
			if switchedGen > curGen {
				curGen = switchedGen
			}
			if curGen <= waitGen {
				sess.staleCallbacksFenced.Add(1)
				continue
			}
			return HoldDecision{
				Outcome:         HoldOutcomeSwitchedNow,
				RouteGeneration: curGen,
				ReservationID:   sess.reservationID,
				RetryBudget:     sess.retryBudget,
				Waited:          m.clock.NowUTC().Sub(startTime),
			}, nil

		case <-timer.C():
			// Always prioritize client TCP RST cancellation over simultaneous timer expiry.
			if err := ctx.Err(); err != nil {
				sess.cancelled.Store(true)
				return HoldDecision{}, err
			}
			curGen := sess.routeGen.Load()
			if curGen != waitGen {
				sess.staleCallbacksFenced.Add(1)
				return HoldDecision{
					Outcome:         HoldOutcomeSwitchedNow,
					RouteGeneration: curGen,
					ReservationID:   sess.reservationID,
					RetryBudget:     sess.retryBudget,
					Waited:          m.clock.NowUTC().Sub(startTime),
				}, nil
			}
			selected := soonestAcc
			if len(req.Candidates) > 0 {
				if readyAcc, _, _ := m.selectCandidate(req.Candidates); readyAcc != "" {
					selected = readyAcc
				}
			}
			return HoldDecision{
				Outcome:           HoldOutcomeWaitedReady,
				SelectedAccountID: selected,
				RouteGeneration:   waitGen,
				ReservationID:     sess.reservationID,
				RetryBudget:       sess.retryBudget,
				Waited:            m.clock.NowUTC().Sub(startTime),
			}, nil
		}
	}
}

func HTTPStatus(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, ErrLoopDetected), errors.Is(err, ErrCooldownExceedsHold):
		return http.StatusTooManyRequests
	case errors.Is(err, ErrNoCandidates):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func ErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrLoopDetected):
		return "loop_detected"
	case errors.Is(err, ErrCooldownExceedsHold):
		return "cooldown_exceeds_hold"
	case errors.Is(err, ErrNoCandidates):
		return "no_candidates"
	default:
		return "internal_error"
	}
}
