package edge

import (
	"context"
	"sync"
	"sync/atomic"
)

const (
	inFlightDrainBit  int64 = 1 << 62
	inFlightCountMask int64 = (1 << 62) - 1
)

// InFlightRegistry tracks active data-plane streams lock-free and coordinates
// graceful draining during process shutdown, tray exit, or hot binary update.
type InFlightRegistry struct {
	state     atomic.Int64
	drainedCh chan struct{}
	closeOnce sync.Once
}

func NewInFlightRegistry() *InFlightRegistry {
	return &InFlightRegistry{
		drainedCh: make(chan struct{}),
	}
}

func (r *InFlightRegistry) markDrained() {
	r.closeOnce.Do(func() {
		close(r.drainedCh)
	})
}

func (r *InFlightRegistry) ActiveCount() int64 {
	if r == nil {
		return 0
	}
	return r.state.Load() & inFlightCountMask
}

func (r *InFlightRegistry) Draining() bool {
	if r == nil {
		return false
	}
	return r.state.Load()&inFlightDrainBit != 0
}

// TryEnter admits one new data-plane stream if the registry is not draining.
// When ok is true, the caller must invoke release() when the stream finishes.
func (r *InFlightRegistry) TryEnter() (release func(), ok bool) {
	if r == nil {
		return func() {}, true
	}
	for {
		cur := r.state.Load()
		if cur&inFlightDrainBit != 0 {
			return nil, false
		}
		if r.state.CompareAndSwap(cur, cur+1) {
			var once sync.Once
			return func() {
				once.Do(func() {
					next := r.state.Add(-1)
					if next&inFlightDrainBit != 0 && (next&inFlightCountMask) == 0 {
						r.markDrained()
					}
				})
			}, true
		}
	}
}

// BeginDrain transitions the registry into draining mode so new data-plane
// arrivals are rejected immediately (503 + Retry-After: 2) while in-flight
// streams continue uninterrupted.
func (r *InFlightRegistry) BeginDrain() {
	if r == nil {
		return
	}
	for {
		cur := r.state.Load()
		if cur&inFlightDrainBit != 0 {
			if (cur & inFlightCountMask) == 0 {
				r.markDrained()
			}
			return
		}
		next := cur | inFlightDrainBit
		if r.state.CompareAndSwap(cur, next) {
			if (next & inFlightCountMask) == 0 {
				r.markDrained()
			}
			return
		}
	}
}

// Drain initiates draining (if not already started) and blocks until ActiveCount
// reaches 0 or ctx expires.
func (r *InFlightRegistry) Drain(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.BeginDrain()
	select {
	case <-r.drainedCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
