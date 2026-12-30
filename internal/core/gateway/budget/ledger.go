package budget

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/ports"
)

const NumShards = 64

// CacheLinePad prevents CPU cache-line false sharing across adjacent shards
// and hot atomic counters on 64-byte cache-line architectures.
type CacheLinePad [64]byte

var (
	ErrBudgetExceeded       = errors.New("budget_exceeded")
	ErrTier0Exhausted       = errors.New("tier0_subscription_exhausted")
	ErrSpilloverBlocked     = errors.New("tier_spillover_fail_closed")
	ErrKeyNotConfigured     = errors.New("virtual_key_budget_not_configured")
	ErrInvalidAmount        = errors.New("invalid_budget_amount")
	ErrReservationFinalized = errors.New("reservation_already_finalized")
)

func HTTPStatus(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, ErrBudgetExceeded),
		errors.Is(err, ErrSpilloverBlocked),
		errors.Is(err, ErrTier0Exhausted):
		return http.StatusPaymentRequired
	case errors.Is(err, ErrInvalidAmount):
		return http.StatusBadRequest
	case errors.Is(err, ErrKeyNotConfigured):
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

const (
	resStateReserved uint32 = 0
	resStateSettled  uint32 = 1
	resStateReleased uint32 = 2
)

type paddedAtomicPool struct {
	_         CacheLinePad
	limit     atomic.Int64
	remaining atomic.Int64
	reserved  atomic.Int64
	spent     atomic.Int64
	attempts  atomic.Int64
	admitted  atomic.Int64
	rejected  atomic.Int64
	_         CacheLinePad
}

type keyEntry struct {
	virtualKeyID string
	shardIdx     int
	spillover    ports.SpilloverPolicy
	tier0Enabled bool
	tier1Enabled bool
	tier0        paddedAtomicPool
	tier1        paddedAtomicPool
}

type shardTable struct {
	entries map[string]*keyEntry
}

type budgetShard struct {
	_        CacheLinePad
	table    atomic.Pointer[shardTable]
	configMu sync.Mutex // cold path only (ConfigureKey); never acquired on Reserve/Settle/Release
	resSeq   atomic.Uint64
	admitted atomic.Int64
	rejected atomic.Int64
	_        CacheLinePad
}

// KeyBudgetConfig defines Tier 0 (subscription) and Tier 1 (metered microdollar)
// pools and the inter-tier spillover policy (defaults to SpilloverFailClosed).
type KeyBudgetConfig struct {
	VirtualKeyID      string
	Spillover         ports.SpilloverPolicy
	Tier0Enabled      bool
	Tier0LimitUnits   int64
	Tier1Enabled      bool
	Tier1BudgetMicros int64
}

type ReserveRequest struct {
	ReservationID string
	RequestID     string
	VirtualKeyID  string
	Tier          ports.BillingTier
	AmountMicros  int64
	Tier0Units    int64
}

type KeySnapshot struct {
	VirtualKeyID         string
	ShardIndex           int
	Spillover            ports.SpilloverPolicy
	Tier0LimitUnits      int64
	Tier0RemainingUnits  int64
	Tier0ReservedUnits   int64
	Tier0SpentUnits      int64
	Tier0Attempts        int64
	Tier0Admitted        int64
	Tier0Rejected        int64
	Tier1LimitMicros     int64
	Tier1RemainingMicros int64
	Tier1ReservedMicros  int64
	Tier1SpentMicros     int64
	Tier1Attempts        int64
	Tier1Admitted        int64
	Tier1Rejected        int64
}

// Reservation represents an active lock-free in-memory budget hold.
// Exactly one call to Settle or Release can win finalization.
type Reservation struct {
	id             string
	requestID      string
	virtualKeyID   string
	shardIdx       int
	effectiveTier  ports.BillingTier
	reservedMicros int64
	reservedUnits  int64
	settledMicros  atomic.Int64
	state          atomic.Uint32
	entry          *keyEntry
}

func (r *Reservation) ID() string                      { return r.id }
func (r *Reservation) RequestID() string               { return r.requestID }
func (r *Reservation) VirtualKeyID() string            { return r.virtualKeyID }
func (r *Reservation) ShardIndex() int                 { return r.shardIdx }
func (r *Reservation) EffectiveTier() ports.BillingTier { return r.effectiveTier }
func (r *Reservation) ReservedMicros() int64           { return r.reservedMicros }
func (r *Reservation) ReservedUnits() int64            { return r.reservedUnits }
func (r *Reservation) SettledMicros() int64            { return r.settledMicros.Load() }

// Settle finalizes the reservation with actualMicros consumed and refunds any
// unused reservation delta via atomic lock-free operations.
func (r *Reservation) Settle(actualMicros int64) error {
	if r == nil || r.entry == nil {
		return ErrInvalidAmount
	}
	if actualMicros < 0 {
		return ErrInvalidAmount
	}
	if r.effectiveTier == ports.BillingTier0Subscription {
		if actualMicros != 0 {
			return ErrInvalidAmount
		}
		if !r.state.CompareAndSwap(resStateReserved, resStateSettled) {
			return ErrReservationFinalized
		}
		r.entry.tier0.reserved.Add(-r.reservedUnits)
		r.entry.tier0.spent.Add(r.reservedUnits)
		return nil
	}

	if !r.state.CompareAndSwap(resStateReserved, resStateSettled) {
		return ErrReservationFinalized
	}

	if actualMicros <= r.reservedMicros {
		refund := r.reservedMicros - actualMicros
		if refund > 0 {
			r.entry.tier1.remaining.Add(refund)
		}
		r.entry.tier1.reserved.Add(-r.reservedMicros)
		r.entry.tier1.spent.Add(actualMicros)
		r.settledMicros.Store(actualMicros)
		return nil
	}

	// actualMicros > reservedMicros: never allow negative remaining or overspend past limit.
	extra := actualMicros - r.reservedMicros
	var deducted int64
	for {
		rem := r.entry.tier1.remaining.Load()
		take := extra
		if rem < take {
			take = rem
		}
		if take <= 0 {
			deducted = 0
			break
		}
		if r.entry.tier1.remaining.CompareAndSwap(rem, rem-take) {
			deducted = take
			break
		}
	}
	charged := r.reservedMicros + deducted
	r.entry.tier1.reserved.Add(-r.reservedMicros)
	r.entry.tier1.spent.Add(charged)
	r.settledMicros.Store(charged)
	if deducted < extra {
		return ErrBudgetExceeded
	}
	return nil
}

// Release cancels an unused reservation and atomically restores the held quota.
func (r *Reservation) Release() error {
	if r == nil || r.entry == nil {
		return ErrInvalidAmount
	}
	if !r.state.CompareAndSwap(resStateReserved, resStateReleased) {
		return ErrReservationFinalized
	}
	if r.effectiveTier == ports.BillingTier0Subscription {
		r.entry.tier0.reserved.Add(-r.reservedUnits)
		r.entry.tier0.remaining.Add(r.reservedUnits)
		return nil
	}
	r.entry.tier1.reserved.Add(-r.reservedMicros)
	r.entry.tier1.remaining.Add(r.reservedMicros)
	return nil
}

// Ledger implements the 64-shard cache-line-padded atomic in-memory hot ledger
// with a hard FAIL_CLOSED firewall between Tier 0 and Tier 1.
type Ledger struct {
	shards [NumShards]budgetShard
}

func NewLedger() *Ledger {
	l := &Ledger{}
	empty := &shardTable{entries: map[string]*keyEntry{}}
	for i := range l.shards {
		l.shards[i].table.Store(empty)
	}
	return l
}

// ShardIndex maps a virtualKeyID deterministically onto [0, 63] using FNV-1a.
func ShardIndex(virtualKeyID string) int {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	var h uint64 = offset64
	for i := 0; i < len(virtualKeyID); i++ {
		h ^= uint64(virtualKeyID[i])
		h *= prime64
	}
	return int(h & (NumShards - 1))
}

func (l *Ledger) ConfigureKey(cfg KeyBudgetConfig) error {
	if cfg.VirtualKeyID == "" {
		return ErrInvalidAmount
	}
	if cfg.Tier0LimitUnits < 0 || cfg.Tier1BudgetMicros < 0 {
		return ErrInvalidAmount
	}
	spill := cfg.Spillover
	if spill == "" {
		spill = ports.SpilloverFailClosed
	}

	idx := ShardIndex(cfg.VirtualKeyID)
	sh := &l.shards[idx]
	sh.configMu.Lock()
	defer sh.configMu.Unlock()

	oldTbl := sh.table.Load()
	nextMap := make(map[string]*keyEntry, len(oldTbl.entries)+1)
	for k, v := range oldTbl.entries {
		nextMap[k] = v
	}

	e := &keyEntry{
		virtualKeyID: cfg.VirtualKeyID,
		shardIdx:     idx,
		spillover:    spill,
		tier0Enabled: cfg.Tier0Enabled,
		tier1Enabled: cfg.Tier1Enabled,
	}
	newTier0Rem := cfg.Tier0LimitUnits
	newTier1Rem := cfg.Tier1BudgetMicros
	if oldEntry, exists := oldTbl.entries[cfg.VirtualKeyID]; exists && oldEntry != nil {
		oldTier0Spent := max(int64(0), oldEntry.tier0.limit.Load()-oldEntry.tier0.remaining.Load())
		newTier0Rem = max(int64(0), cfg.Tier0LimitUnits-oldTier0Spent)

		oldTier1Spent := max(int64(0), oldEntry.tier1.limit.Load()-oldEntry.tier1.remaining.Load())
		newTier1Rem = max(int64(0), cfg.Tier1BudgetMicros-oldTier1Spent)

		e.tier0.spent.Store(oldEntry.tier0.spent.Load())
		e.tier0.attempts.Store(oldEntry.tier0.attempts.Load())
		e.tier0.admitted.Store(oldEntry.tier0.admitted.Load())
		e.tier0.rejected.Store(oldEntry.tier0.rejected.Load())
		e.tier1.spent.Store(oldEntry.tier1.spent.Load())
		e.tier1.attempts.Store(oldEntry.tier1.attempts.Load())
		e.tier1.admitted.Store(oldEntry.tier1.admitted.Load())
		e.tier1.rejected.Store(oldEntry.tier1.rejected.Load())
	}
	e.tier0.limit.Store(cfg.Tier0LimitUnits)
	e.tier0.remaining.Store(newTier0Rem)
	e.tier1.limit.Store(cfg.Tier1BudgetMicros)
	e.tier1.remaining.Store(newTier1Rem)

	nextMap[cfg.VirtualKeyID] = e
	sh.table.Store(&shardTable{entries: nextMap})
	return nil
}

// Reserve performs a 0-disk-I/O, lock-free atomic CAS reservation on the owning shard.
func (l *Ledger) Reserve(req ReserveRequest) (*Reservation, error) {
	if req.VirtualKeyID == "" {
		return nil, ErrKeyNotConfigured
	}
	idx := ShardIndex(req.VirtualKeyID)
	sh := &l.shards[idx]
	tbl := sh.table.Load()
	entry, ok := tbl.entries[req.VirtualKeyID]
	if !ok {
		sh.rejected.Add(1)
		return nil, ErrKeyNotConfigured
	}

	switch req.Tier {
	case ports.BillingTier0Subscription:
		units := req.Tier0Units
		if units <= 0 {
			units = 1
		}
		entry.tier0.attempts.Add(1)
		if entry.tier0Enabled {
			for {
				rem := entry.tier0.remaining.Load()
				if rem < units {
					break
				}
				if entry.tier0.remaining.CompareAndSwap(rem, rem-units) {
					entry.tier0.reserved.Add(units)
					entry.tier0.admitted.Add(1)
					sh.admitted.Add(1)
					return &Reservation{
						id:            l.nextResID(sh, idx, req.ReservationID),
						requestID:     req.RequestID,
						virtualKeyID:  req.VirtualKeyID,
						shardIdx:      idx,
						effectiveTier: ports.BillingTier0Subscription,
						reservedUnits: units,
						entry:         entry,
					}, nil
				}
			}
		}
		entry.tier0.rejected.Add(1)

		// Hard FAIL_CLOSED firewall: Tier 0 exhaustion NEVER spills into Tier 1 metered balance unless explicitly allowed.
		if entry.spillover != ports.SpilloverAllow {
			sh.rejected.Add(1)
			return nil, fmt.Errorf("%w: %w", ErrSpilloverBlocked, ErrTier0Exhausted)
		}
		if !entry.tier1Enabled || req.AmountMicros <= 0 {
			sh.rejected.Add(1)
			return nil, ErrBudgetExceeded
		}
		return l.reserveTier1(sh, idx, entry, req)

	case ports.BillingTier1Metered:
		if req.AmountMicros < 0 {
			return nil, ErrInvalidAmount
		}
		// Hard FAIL_CLOSED firewall: Tier 1 metered requests NEVER cross over into Tier 0 subscription quota.
		return l.reserveTier1(sh, idx, entry, req)

	default:
		return nil, ErrInvalidAmount
	}
}

func (l *Ledger) reserveTier1(sh *budgetShard, idx int, entry *keyEntry, req ReserveRequest) (*Reservation, error) {
	entry.tier1.attempts.Add(1)
	if !entry.tier1Enabled {
		entry.tier1.rejected.Add(1)
		sh.rejected.Add(1)
		return nil, ErrBudgetExceeded
	}
	amount := req.AmountMicros
	for {
		rem := entry.tier1.remaining.Load()
		if rem < amount {
			entry.tier1.rejected.Add(1)
			sh.rejected.Add(1)
			return nil, ErrBudgetExceeded
		}
		if entry.tier1.remaining.CompareAndSwap(rem, rem-amount) {
			entry.tier1.reserved.Add(amount)
			entry.tier1.admitted.Add(1)
			sh.admitted.Add(1)
			return &Reservation{
				id:             l.nextResID(sh, idx, req.ReservationID),
				requestID:      req.RequestID,
				virtualKeyID:   req.VirtualKeyID,
				shardIdx:       idx,
				effectiveTier:  ports.BillingTier1Metered,
				reservedMicros: amount,
				entry:          entry,
			}, nil
		}
	}
}

func (l *Ledger) nextResID(sh *budgetShard, idx int, explicit string) string {
	if explicit != "" {
		return explicit
	}
	seq := sh.resSeq.Add(1)
	return fmt.Sprintf("res-%02d-%d", idx, seq)
}

func (l *Ledger) Snapshot(virtualKeyID string) (KeySnapshot, bool) {
	idx := ShardIndex(virtualKeyID)
	tbl := l.shards[idx].table.Load()
	e, ok := tbl.entries[virtualKeyID]
	if !ok {
		return KeySnapshot{}, false
	}
	return KeySnapshot{
		VirtualKeyID:         e.virtualKeyID,
		ShardIndex:           idx,
		Spillover:            e.spillover,
		Tier0LimitUnits:      e.tier0.limit.Load(),
		Tier0RemainingUnits:  e.tier0.remaining.Load(),
		Tier0ReservedUnits:   e.tier0.reserved.Load(),
		Tier0SpentUnits:      e.tier0.spent.Load(),
		Tier0Attempts:        e.tier0.attempts.Load(),
		Tier0Admitted:        e.tier0.admitted.Load(),
		Tier0Rejected:        e.tier0.rejected.Load(),
		Tier1LimitMicros:     e.tier1.limit.Load(),
		Tier1RemainingMicros: e.tier1.remaining.Load(),
		Tier1ReservedMicros:  e.tier1.reserved.Load(),
		Tier1SpentMicros:     e.tier1.spent.Load(),
		Tier1Attempts:        e.tier1.attempts.Load(),
		Tier1Admitted:        e.tier1.admitted.Load(),
		Tier1Rejected:        e.tier1.rejected.Load(),
	}, true
}
