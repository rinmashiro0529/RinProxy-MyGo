package telemetry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultBatchSize      = 256
	DefaultFlushInterval  = 500 * time.Millisecond
	DefaultLedgerCapacity = 4096
	DefaultObsCapacity    = 2048

	slotClosedBit int64 = 1 << 62
	slotCountMask int64 = (1 << 62) - 1
)

type WriterOptions struct {
	BatchSize      int
	FlushInterval  time.Duration
	LedgerCapacity int
	ObsCapacity    int
	FlightMaxBytes int64
}

type ledgerOpKind uint8

const (
	ledgerOpReserve ledgerOpKind = iota + 1
	ledgerOpSettle
	ledgerOpRelease
)

type ledgerEvent struct {
	kind        ledgerOpKind
	reservation ReservationRecord
	attempts    []LedgerRecord
	terminal    bool
}

type obsOpKind uint8

const (
	obsOpTrace obsOpKind = iota + 1
	obsOpAttempt
	obsOpFlight
)

type obsEvent struct {
	kind    obsOpKind
	trace   TraceRecord
	attempt AttemptRecord
	flight  FlightRecord
}

type flushReq struct {
	ctx  context.Context
	done chan error
}

// LedgerSlot represents 1 pre-admitted capacity token in GroupCommitWriter's
// bounded 4096-slot accounting pipeline. Holding a LedgerSlot guarantees that
// the request's terminal Settle or Release enqueue will never block on disk I/O
// and will never be silently dropped.
type LedgerSlot struct {
	writer       *GroupCommitWriter
	reservedSent atomic.Bool
	terminalSent atomic.Bool
}

func (s *LedgerSlot) RecordReserved(r ReservationRecord) error {
	if s == nil || s.writer == nil {
		return ErrInvalid
	}
	if r.ReservationID == "" || r.RequestID == "" {
		return ErrInvalid
	}
	if s.terminalSent.Load() {
		return nil
	}
	if !s.reservedSent.CompareAndSwap(false, true) {
		return nil
	}
	s.writer.ledgerCh <- ledgerEvent{
		kind:        ledgerOpReserve,
		reservation: r,
		terminal:    false,
	}
	s.writer.maybeWakeOnBatch()
	return nil
}

func (s *LedgerSlot) Settle(r ReservationRecord, attempts ...LedgerRecord) error {
	if s == nil || s.writer == nil {
		return ErrInvalid
	}
	if r.ReservationID == "" || r.RequestID == "" {
		return ErrInvalid
	}
	if !s.terminalSent.CompareAndSwap(false, true) {
		return ErrConflict
	}
	s.writer.ledgerCh <- ledgerEvent{
		kind:        ledgerOpSettle,
		reservation: r,
		attempts:    slices.Clone(attempts),
		terminal:    true,
	}
	s.writer.maybeWakeOnBatch()
	return nil
}

func (s *LedgerSlot) Release(r ReservationRecord) error {
	if s == nil || s.writer == nil {
		return ErrInvalid
	}
	if r.ReservationID == "" || r.RequestID == "" {
		return ErrInvalid
	}
	if !s.terminalSent.CompareAndSwap(false, true) {
		return ErrConflict
	}
	s.writer.ledgerCh <- ledgerEvent{
		kind:        ledgerOpRelease,
		reservation: r,
		terminal:    true,
	}
	s.writer.maybeWakeOnBatch()
	return nil
}

// CancelUnused releases a pre-admitted slot that failed before any reservation
// record was queued. If RecordReserved was already called, use Release instead.
func (s *LedgerSlot) CancelUnused() bool {
	if s == nil || s.writer == nil {
		return false
	}
	if s.reservedSent.Load() {
		return false
	}
	if !s.terminalSent.CompareAndSwap(false, true) {
		return false
	}
	s.writer.releaseCommittedSlots(1)
	return true
}

type GroupCommitWriter struct {
	store          *Store
	batchSize      int
	flushInterval  time.Duration
	ledgerCap      int
	obsCap         int
	flightMaxBytes int64

	slotState       atomic.Int64
	dropped         atomic.Uint64
	ledgerCommitted atomic.Uint64
	ledgerRejected  atomic.Uint64

	ledgerCh  chan ledgerEvent
	obsCh     chan obsEvent
	wakeCh    chan struct{}
	flushCh   chan flushReq
	closingCh chan struct{}
	doneCh    chan struct{}
	closeOnce sync.Once
}

func NewGroupCommitWriter(store *Store, opts WriterOptions) *GroupCommitWriter {
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = DefaultFlushInterval
	}
	if opts.LedgerCapacity <= 0 {
		opts.LedgerCapacity = DefaultLedgerCapacity
	}
	if opts.ObsCapacity <= 0 {
		opts.ObsCapacity = DefaultObsCapacity
	}
	if opts.FlightMaxBytes <= 0 {
		opts.FlightMaxBytes = DefaultFlightRecorderMaxBytes
	}
	// Each pre-admitted slot can emit at most 1 non-terminal RecordReserved
	// event + 1 terminal Settle/Release event, so 2*LedgerCapacity guarantees
	// mathematical zero-blocking enqueues for every admitted in-flight stream.
	w := &GroupCommitWriter{
		store:          store,
		batchSize:      opts.BatchSize,
		flushInterval:  opts.FlushInterval,
		ledgerCap:      opts.LedgerCapacity,
		obsCap:         opts.ObsCapacity,
		flightMaxBytes: opts.FlightMaxBytes,
		ledgerCh:       make(chan ledgerEvent, opts.LedgerCapacity*2),
		obsCh:          make(chan obsEvent, opts.ObsCapacity),
		wakeCh:         make(chan struct{}, 1),
		flushCh:        make(chan flushReq, 16),
		closingCh:      make(chan struct{}),
		doneCh:         make(chan struct{}),
	}
	go w.run()
	return w
}

// AcquireLedgerSlot atomically pre-reserves 1 bounded terminal accounting slot.
// When all 4096 slots remain occupied by in-flight or unflushed metered requests,
// newly arriving metered admissions immediately receive ErrTelemetryBackpressure.
func (w *GroupCommitWriter) AcquireLedgerSlot() (*LedgerSlot, error) {
	if w == nil || w.store == nil {
		return nil, ErrInvalid
	}
	if err := w.store.CheckMeteredAdmission(); err != nil {
		return nil, err
	}
	for {
		cur := w.slotState.Load()
		if cur&slotClosedBit != 0 {
			return nil, ErrWriterClosed
		}
		used := cur & slotCountMask
		if used >= int64(w.ledgerCap) {
			return nil, ErrTelemetryBackpressure
		}
		if w.slotState.CompareAndSwap(cur, cur+1) {
			return &LedgerSlot{writer: w}, nil
		}
	}
}

func (w *GroupCommitWriter) InFlightLedgerSlots() int64 {
	return w.slotState.Load() & slotCountMask
}

func (w *GroupCommitWriter) TelemetryDropped() uint64 {
	return w.dropped.Load()
}

func (w *GroupCommitWriter) LedgerCommitted() uint64 {
	return w.ledgerCommitted.Load()
}

func (w *GroupCommitWriter) LedgerRejected() uint64 {
	return w.ledgerRejected.Load()
}

func (w *GroupCommitWriter) EnqueueTrace(t TraceRecord) bool {
	return w.enqueueObs(obsEvent{kind: obsOpTrace, trace: t})
}

func (w *GroupCommitWriter) EnqueueAttempt(a AttemptRecord) bool {
	return w.enqueueObs(obsEvent{kind: obsOpAttempt, attempt: a})
}

func (w *GroupCommitWriter) EnqueueFlightRecord(rec FlightRecord) bool {
	if rec.Ciphertext != nil {
		rec.Ciphertext = slices.Clone(rec.Ciphertext)
	}
	return w.enqueueObs(obsEvent{kind: obsOpFlight, flight: rec})
}

func (w *GroupCommitWriter) enqueueObs(ev obsEvent) bool {
	if w.slotState.Load()&slotClosedBit != 0 || w.store.LedgerCorruptOrMissing() {
		w.dropped.Add(1)
		return false
	}
	select {
	case w.obsCh <- ev:
		w.maybeWakeOnBatch()
		return true
	default:
		w.dropped.Add(1)
		return false
	}
}

func (w *GroupCommitWriter) maybeWakeOnBatch() {
	if len(w.ledgerCh)+len(w.obsCh) >= w.batchSize {
		w.notifyWake()
	}
}

func (w *GroupCommitWriter) notifyWake() {
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

func (w *GroupCommitWriter) releaseCommittedSlots(n int64) {
	if n <= 0 {
		return
	}
	w.slotState.Add(-n)
}

func (w *GroupCommitWriter) Flush(ctx context.Context) error {
	if w.store.LedgerCorruptOrMissing() {
		return ErrLedgerCorruptOrMissing
	}
	req := flushReq{ctx: ctx, done: make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.doneCh:
		return ErrWriterClosed
	case w.flushCh <- req:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-req.done:
		return err
	}
}

func (w *GroupCommitWriter) Close(ctx context.Context) error {
	w.closeOnce.Do(func() {
		for {
			cur := w.slotState.Load()
			if w.slotState.CompareAndSwap(cur, cur|slotClosedBit) {
				break
			}
		}
		close(w.closingCh)
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.doneCh:
		return nil
	}
}

func (w *GroupCommitWriter) run() {
	defer close(w.doneCh)

	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	var pendingLedger []ledgerEvent
	var pendingObs []obsEvent

	popAvailable := func(limit int) {
		for len(pendingLedger) < limit {
			select {
			case ev := <-w.ledgerCh:
				pendingLedger = append(pendingLedger, ev)
			default:
				goto popObs
			}
		}
	popObs:
		for len(pendingLedger)+len(pendingObs) < limit {
			select {
			case ev := <-w.obsCh:
				pendingObs = append(pendingObs, ev)
			default:
				return
			}
		}
	}

	flushOnce := func(ctx context.Context) error {
		for {
			popAvailable(w.batchSize)
			if len(pendingLedger) == 0 && len(pendingObs) == 0 {
				return nil
			}
			if len(pendingLedger) > 0 {
				batch := pendingLedger
				if len(batch) > w.batchSize {
					batch = batch[:w.batchSize]
				}
				if err := w.commitLedgerBatch(ctx, batch); err != nil {
					if isTransientLockErr(err) {
						// Drop queued best-effort obs while disk writer lock is contended
						// so observability never amplifies writer stall; retain pendingLedger.
						if len(pendingObs) > 0 {
							w.dropped.Add(uint64(len(pendingObs)))
							pendingObs = pendingObs[:0]
						}
						return err
					}
					return err
				}
				var terminals int64
				for _, ev := range batch {
					if ev.terminal {
						terminals++
					}
				}
				w.releaseCommittedSlots(terminals)
				pendingLedger = slices.Delete(pendingLedger, 0, len(batch))
			}
			if len(pendingObs) > 0 {
				batch := pendingObs
				if len(batch) > w.batchSize {
					batch = batch[:w.batchSize]
				}
				if err := w.commitObsBatch(ctx, batch); err != nil {
					w.dropped.Add(uint64(len(batch)))
				}
				pendingObs = slices.Delete(pendingObs, 0, len(batch))
			}
			if len(w.ledgerCh) == 0 && len(w.obsCh) == 0 && len(pendingLedger) == 0 && len(pendingObs) == 0 {
				return nil
			}
		}
	}

	flushAllUntilEmpty := func(ctx context.Context) error {
		for {
			err := flushOnce(ctx)
			if err == nil {
				if len(pendingLedger) == 0 && len(w.ledgerCh) == 0 && len(pendingObs) == 0 && len(w.obsCh) == 0 {
					return nil
				}
				continue
			}
			if !isTransientLockErr(err) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(15 * time.Millisecond):
			}
		}
	}

	for {
		select {
		case <-w.closingCh:
			// Drain all queued ledger settlements before exiting.
			drainCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = flushAllUntilEmpty(drainCtx)
			cancel()
			return

		case req := <-w.flushCh:
			req.done <- flushAllUntilEmpty(req.ctx)

		case <-w.wakeCh:
			popAvailable(w.batchSize)
			if len(pendingLedger)+len(pendingObs) >= w.batchSize {
				if err := flushOnce(context.Background()); err != nil && isTransientLockErr(err) {
					time.Sleep(15 * time.Millisecond)
				}
			}

		case <-ticker.C:
			_ = flushOnce(context.Background())
		}
	}
}

func isTransientLockErr(err error) bool {
	if err == nil {
		return false
	}
	var sc interface{ Code() int }
	if errors.As(err, &sc) {
		code := sc.Code() & 0xff
		if code == 5 || code == 6 { // SQLITE_BUSY (5), SQLITE_LOCKED (6)
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database table is locked")
}

func (w *GroupCommitWriter) commitLedgerBatch(ctx context.Context, batch []ledgerEvent) error {
	if w.store.LedgerCorruptOrMissing() {
		return ErrLedgerCorruptOrMissing
	}
	nowMs := w.store.nowMs()
	var committed, rejected uint64
	err := w.store.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT sp_batch"); err != nil {
			return err
		}
		fastOK := true
		for _, ev := range batch {
			var itemErr error
			switch ev.kind {
			case ledgerOpReserve:
				itemErr = applyReserveTx(ctx, tx, ev.reservation, nowMs)
			case ledgerOpSettle:
				_, itemErr = applySettleTx(ctx, tx, ev.reservation, ev.attempts, nowMs)
			case ledgerOpRelease:
				_, itemErr = applyReleaseTx(ctx, tx, ev.reservation, nowMs)
			default:
				itemErr = ErrInvalid
			}
			if itemErr != nil {
				if isTransientLockErr(itemErr) {
					return itemErr
				}
				fastOK = false
				break
			}
			if ev.terminal {
				committed++
			}
		}
		if fastOK {
			_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sp_batch")
			return err
		}
		committed = 0
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT sp_batch"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sp_batch"); err != nil {
			return err
		}
		for i, ev := range batch {
			sp := fmt.Sprintf("sp_ledger_%d", i)
			if _, err := tx.ExecContext(ctx, "SAVEPOINT "+sp); err != nil {
				return err
			}
			var itemErr error
			switch ev.kind {
			case ledgerOpReserve:
				itemErr = applyReserveTx(ctx, tx, ev.reservation, nowMs)
			case ledgerOpSettle:
				_, itemErr = applySettleTx(ctx, tx, ev.reservation, ev.attempts, nowMs)
			case ledgerOpRelease:
				_, itemErr = applyReleaseTx(ctx, tx, ev.reservation, nowMs)
			default:
				itemErr = ErrInvalid
			}
			if itemErr != nil {
				if isTransientLockErr(itemErr) {
					return itemErr
				}
				_, _ = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+sp)
				_, _ = tx.ExecContext(ctx, "RELEASE SAVEPOINT "+sp)
				rejected++
				continue
			}
			if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT "+sp); err != nil {
				return err
			}
			if ev.terminal {
				committed++
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if committed > 0 {
		w.ledgerCommitted.Add(committed)
	}
	if rejected > 0 {
		w.ledgerRejected.Add(rejected)
	}
	return nil
}

func (w *GroupCommitWriter) commitObsBatch(ctx context.Context, batch []obsEvent) error {
	if w.store.LedgerCorruptOrMissing() {
		return ErrLedgerCorruptOrMissing
	}
	nowMs := w.store.nowMs()
	return w.store.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT sp_obs_batch"); err != nil {
			return err
		}
		fastOK := true
		for _, ev := range batch {
			var itemErr error
			switch ev.kind {
			case obsOpTrace:
				itemErr = upsertTraceTx(ctx, tx, ev.trace, nowMs)
			case obsOpAttempt:
				itemErr = upsertAttemptTx(ctx, tx, ev.attempt, nowMs)
			case obsOpFlight:
				itemErr = putFlightRecordTx(ctx, tx, ev.flight, w.flightMaxBytes, nowMs)
			}
			if itemErr != nil {
				if isTransientLockErr(itemErr) {
					return itemErr
				}
				fastOK = false
				break
			}
		}
		if fastOK {
			_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sp_obs_batch")
			return err
		}
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT sp_obs_batch"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sp_obs_batch"); err != nil {
			return err
		}
		for i, ev := range batch {
			sp := fmt.Sprintf("sp_obs_%d", i)
			if _, err := tx.ExecContext(ctx, "SAVEPOINT "+sp); err != nil {
				return err
			}
			var itemErr error
			switch ev.kind {
			case obsOpTrace:
				itemErr = upsertTraceTx(ctx, tx, ev.trace, nowMs)
			case obsOpAttempt:
				itemErr = upsertAttemptTx(ctx, tx, ev.attempt, nowMs)
			case obsOpFlight:
				itemErr = putFlightRecordTx(ctx, tx, ev.flight, w.flightMaxBytes, nowMs)
			}
			if itemErr != nil {
				if isTransientLockErr(itemErr) {
					return itemErr
				}
				_, _ = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+sp)
				_, _ = tx.ExecContext(ctx, "RELEASE SAVEPOINT "+sp)
				w.dropped.Add(1)
				continue
			}
			if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT "+sp); err != nil {
				return err
			}
		}
		return nil
	})
}
