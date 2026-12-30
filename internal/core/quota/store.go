package quota

import (
	"context"
	"errors"
	"strconv"
	"sync"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/transport"
)

var ErrBusy = errors.New("quota operation already active")

type State struct {
	Inventory
	Loaded, Busy                 bool
	Operation                    domain.QuotaOperation
	LastError, CapabilityWarning *domain.CPAError
}
type QuotaStore struct {
	client  *CPAClient
	mu      sync.Mutex
	state   State
	seq     uint64
	changed chan struct{}
}

func NewQuotaStore(client *CPAClient) *QuotaStore {
	return &QuotaStore{client: client, changed: make(chan struct{})}
}

// Watch atomically returns an owned snapshot and an invalidation signal. After it
// closes, read again; consumers never block a worker or miss the final state.
func (s *QuotaStore) Watch() (State, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyState(s.state), s.changed
}
func (s *QuotaStore) Snapshot() State                         { v, _ := s.Watch(); return v }
func (s *QuotaStore) publish()                                { close(s.changed); s.changed = make(chan struct{}) }
func (s *QuotaStore) LoadInventory(ctx context.Context) error { return s.run(ctx, true, nil, false) }
func (s *QuotaStore) RefreshAll(ctx context.Context, force bool) error {
	return s.run(ctx, false, nil, force)
}
func (s *QuotaStore) RefreshAccount(ctx context.Context, id string, force bool) error {
	return s.run(ctx, false, &id, force)
}
func newer(old, next *domain.QuotaSnapshot) *domain.QuotaSnapshot {
	a, b := old.ObservationTime(), next.ObservationTime()
	if next == nil || a != nil && (b == nil || a.After(*b)) {
		return old
	}
	return next
}
func (s *QuotaStore) merge(inv Inventory) {
	old := map[string]domain.QuotaAccountRecord{}
	for _, a := range s.state.Accounts {
		old[a.Identity.ID] = a
	}
	for i := range inv.Accounts {
		a := &inv.Accounts[i]
		if prev, ok := old[a.Identity.ID]; ok && prev.Identity == a.Identity {
			a.Snapshot = newer(prev.Snapshot, a.Snapshot)
			a.LastError = prev.LastError
			if a.Snapshot == prev.Snapshot {
				a.Reader = prev.Reader
			}
		}
	}
	s.state.Inventory = inv
	s.state.Loaded = true
}
func (s *QuotaStore) run(ctx context.Context, inventoryOnly bool, only *string, force bool) (err error) {
	s.mu.Lock()
	if s.state.Busy {
		s.mu.Unlock()
		return ErrBusy
	}
	s.seq++
	s.state.Busy = true
	s.state.Operation = domain.QuotaOperation{ID: strconv.FormatUint(s.seq, 10), Phase: domain.Loading, Planned: domain.AccountSet{}, Processed: domain.AccountSet{}, Skipped: domain.AccountSet{}, Succeeded: domain.AccountSet{}, Failed: domain.AccountSet{}}
	load := inventoryOnly || !s.state.Loaded
	s.publish()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		o := &s.state.Operation
		for id := range o.Planned {
			if _, ok := o.Processed[id]; !ok {
				o.Skipped[id] = struct{}{}
			}
		}
		switch {
		case ctx.Err() != nil || failure(err) != nil && failure(err).Kind == domain.Cancelled:
			err = local(domain.Cancelled)
			o.Phase = domain.OperationCancelled
		case err != nil:
			o.Phase = domain.Failed
			s.state.LastError = copyError(failure(err))
		default:
			o.Phase = domain.Completed
			s.state.LastError = nil
		}
		s.state.Busy = false
		s.publish()
	}()
	if load {
		inv, e := s.client.LoadInventory(ctx)
		if e != nil {
			return e
		}
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return local(domain.Cancelled)
		}
		s.merge(inv)
		s.publish()
		s.mu.Unlock()
	}
	if inventoryOnly {
		return nil
	}
	s.mu.Lock()
	var work []int
	o := &s.state.Operation
	for i, a := range s.state.Accounts {
		id := a.Identity.ID
		if only != nil && *only != id {
			continue
		}
		o.Planned[id] = struct{}{}
		if a.Disabled {
			o.Skipped[id] = struct{}{}
		} else {
			work = append(work, i)
		}
	}
	o.Phase = domain.Refreshing
	s.publish()
	s.mu.Unlock()
	if only != nil && len(o.Planned) == 0 {
		return local(domain.AccountNotFound)
	}
	if len(work) == 0 {
		// A no-op refresh is not evidence that a blocked management connection recovered.
		return s.client.coord.Check(transport.Scope{})
	}
	providers, warning, e := s.client.DiscoverProviders(ctx)
	if e != nil {
		return e
	}
	s.mu.Lock()
	s.state.CapabilityWarning = warning
	s.publish()
	s.mu.Unlock()
	batch, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		i        int
		snapshot *domain.QuotaSnapshot
		err      error
	}
	done := make(chan result, 3)
	active, next := 0, 0
	for next < len(work) || active > 0 {
		for err == nil && batch.Err() == nil && active < 3 && next < len(work) {
			i := work[next]
			a := s.state.Accounts[i]
			next++
			active++
			go func() { snap, e := s.client.FetchAccountQuota(batch, a, providers, force); done <- result{i, snap, e} }()
		}
		if active == 0 {
			break
		}
		r := <-done
		active--
		if err != nil || batch.Err() != nil {
			continue
		}
		ce := failure(r.err)
		if ce != nil && ce.Kind == domain.Cancelled {
			err = r.err
			cancel()
			continue
		}
		s.mu.Lock()
		a := &s.state.Accounts[r.i]
		id := a.Identity.ID
		o.Processed[id] = struct{}{}
		a.LastError = copyError(ce)
		if ce != nil {
			o.Failed[id] = struct{}{}
		} else {
			o.Succeeded[id] = struct{}{}
			a.Snapshot = newer(a.Snapshot, r.snapshot)
			a.Reader = reader(*a, providers)
		}
		s.publish()
		s.mu.Unlock()
		if managementBlock(ce) {
			err = r.err
			cancel()
		}
	}
	return err
}
