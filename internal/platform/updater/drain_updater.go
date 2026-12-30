package updater

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/gateway/edge"

	"github.com/egoist/mygo"
)

// State represents the lifecycle phase of DrainUpdater.
type State string

const (
	StateIdle             State = "idle"
	StateChecking         State = "checking"
	StateStaged           State = "staged"
	StateDrainingInFlight State = "draining_inflight"
	StateFinalizing       State = "finalizing"
	StateRelaunched       State = "relaunched"
	StateFailed           State = "failed"

	DefaultDrainDeadline = 15 * time.Second
	DefaultFinalizeLimit = 5 * time.Second
	DefaultUnwindGrace   = 2 * time.Second
)

var (
	ErrUpdateNotStaged        = errors.New("updater: no verified update is staged")
	ErrSignatureNotVerified   = errors.New("updater: update signature is not verified")
	ErrEmptyVersion           = errors.New("updater: staged update version is empty")
	ErrDrainDeadlineExceeded  = errors.New("updater: in-flight stream interrupted at drain deadline")
	ErrForcedRelaunch         = errors.New("updater: in-flight stream interrupted by explicit user force relaunch")
)

// InFlightDrainer coordinates data-plane stream counting and 503 drain mode.
// *edge.InFlightRegistry satisfies this interface directly.
type InFlightDrainer interface {
	ActiveCount() int64
	BeginDrain()
}

var _ InFlightDrainer = (*edge.InFlightRegistry)(nil)

type contextDrainer interface {
	Drain(ctx context.Context) error
}

type waitZeroDrainer interface {
	WaitZero(ctx context.Context) error
}

// StagedUpdate describes a downloaded, Ed25519-signature-verified update ready
// for drain-aware process cutover.
type StagedUpdate struct {
	Version           string
	Notes             string
	PublishedAt       time.Time
	SignatureVerified bool
}

// UpdateInstaller abstracts update discovery, signature verification, and staging.
type UpdateInstaller interface {
	Enabled() bool
	CheckAndStage(ctx context.Context, progress func(downloaded, total int64)) (*StagedUpdate, error)
}

// MyGoUpdateInstaller wraps mygo.Updater's Ed25519-signed manifest/archive installer.
type MyGoUpdateInstaller struct{}

func (MyGoUpdateInstaller) Enabled() bool {
	return mygo.Updater.Enabled()
}

func (MyGoUpdateInstaller) CheckAndStage(ctx context.Context, progress func(downloaded, total int64)) (*StagedUpdate, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil || up == nil {
		return nil, err
	}
	if err := up.Install(ctx, progress); err != nil {
		return nil, err
	}
	return &StagedUpdate{
		Version:           up.Version,
		Notes:             up.Notes,
		PublishedAt:       up.Date,
		SignatureVerified: true,
	}, nil
}

// Config configures DrainUpdater dependencies and bounded drain timers.
type Config struct {
	Drainer         InFlightDrainer
	Installer       UpdateInstaller
	DrainDeadline   time.Duration
	UnwindGrace     time.Duration
	FinalizeTimeout time.Duration

	// MarkInterrupted is optionally invoked when DrainDeadline expires (or when
	// ForceRelaunch is triggered) while active streams remain open, after any
	// streams registered via TrackStream have been signaled.
	MarkInterrupted func(ctx context.Context) error

	// Flush persists buffered telemetry/ledger/storage state strictly once
	// before upstream shutdown and process relaunch.
	Flush func(ctx context.Context) error

	// Shutdown closes upstream SDK/driver/HTTP listeners strictly once.
	Shutdown func(ctx context.Context) error

	// Relaunch starts the updated binary strictly once. Defaults to mygo.App.Relaunch.
	Relaunch func() error

	// OnStateChange is optionally notified whenever State transitions.
	OnStateChange func(next State)
}

// ApplyResult summarizes a completed DrainUpdater cutover execution.
type ApplyResult struct {
	Version              string
	InitialActiveStreams int64
	EnteredDrainWait     bool
	Forced               bool
	DeadlineExpired      bool
	InterruptedCount     int
	InterruptedStreamIDs []string
}

type trackedStream struct {
	id        string
	interrupt func(error)
	once      sync.Once
}

// DrainUpdater coordinates Ed25519-verified staged updates with InFlightRegistry
// draining, bounded SSE completion or explicit ForceRelaunch interruption, and
// single-shot telemetry flush + single-shot SDK shutdown + single-shot Relaunch.
type DrainUpdater struct {
	cfg Config

	mu     sync.Mutex
	state  State
	staged *StagedUpdate

	streamsMu  sync.Mutex
	nextSeq    uint64
	openStream map[uint64]*trackedStream

	forceCh   chan struct{}
	forceOnce sync.Once
	forced    atomic.Bool

	applyOnce   sync.Once
	applyDoneCh chan struct{}
	applyRes    ApplyResult
	applyErr    error

	interruptOnce sync.Once
	interrupted   []string
	interruptErr  error

	flushOnce    sync.Once
	flushErr     error
	shutdownOnce sync.Once
	shutdownErr  error
	relaunchOnce sync.Once
	relaunchErr  error
}

// New constructs a DrainUpdater with safe bounded defaults.
func New(cfg Config) *DrainUpdater {
	if cfg.Installer == nil {
		cfg.Installer = MyGoUpdateInstaller{}
	}
	if cfg.DrainDeadline <= 0 {
		cfg.DrainDeadline = DefaultDrainDeadline
	}
	if cfg.UnwindGrace <= 0 {
		cfg.UnwindGrace = DefaultUnwindGrace
	}
	if cfg.FinalizeTimeout <= 0 {
		cfg.FinalizeTimeout = DefaultFinalizeLimit
	}
	if cfg.Relaunch == nil {
		cfg.Relaunch = func() error {
			mygo.App.Relaunch()
			return nil
		}
	}
	return &DrainUpdater{
		cfg:         cfg,
		state:       StateIdle,
		openStream:  make(map[uint64]*trackedStream),
		forceCh:     make(chan struct{}),
		applyDoneCh: make(chan struct{}),
	}
}

// State returns the current lifecycle state of the updater.
func (u *DrainUpdater) State() State {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state
}

// Staged returns a copy of the currently staged signed update, if any.
func (u *DrainUpdater) Staged() (StagedUpdate, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.staged == nil {
		return StagedUpdate{}, false
	}
	return *u.staged, true
}

func (u *DrainUpdater) setState(next State) {
	u.mu.Lock()
	changed := u.state != next
	u.state = next
	cb := u.cfg.OnStateChange
	u.mu.Unlock()

	if changed && cb != nil {
		cb(next)
	}
}

// TrackStream registers an active data-plane SSE stream with an interrupt hook.
// If the stream completes naturally within DrainDeadline, calling the returned
// release closure unregisters it so it is never marked interrupted.
func (u *DrainUpdater) TrackStream(requestID string, interrupt func(cause error)) (release func()) {
	ts := &trackedStream{
		id:        requestID,
		interrupt: interrupt,
	}
	u.streamsMu.Lock()
	u.nextSeq++
	seq := u.nextSeq
	u.openStream[seq] = ts
	u.streamsMu.Unlock()

	var releaseOnce sync.Once
	return func() {
		releaseOnce.Do(func() {
			u.streamsMu.Lock()
			delete(u.openStream, seq)
			u.streamsMu.Unlock()
		})
	}
}

// MarkStaged records a signature-verified update ready for cutover.
// Unverified or empty-version updates are rejected Fail-Closed.
func (u *DrainUpdater) MarkStaged(up StagedUpdate) error {
	up.Version = strings.TrimSpace(up.Version)
	if up.Version == "" {
		return ErrEmptyVersion
	}
	if !up.SignatureVerified {
		return ErrSignatureNotVerified
	}

	u.mu.Lock()
	if u.state == StateDrainingInFlight || u.state == StateFinalizing || u.state == StateRelaunched {
		u.mu.Unlock()
		return nil
	}
	cp := up
	u.staged = &cp
	u.state = StateStaged
	cb := u.cfg.OnStateChange
	u.mu.Unlock()

	if cb != nil {
		cb(StateStaged)
	}
	return nil
}

// CheckAndStage checks the configured UpdateInstaller, verifies & stages any
// newer signed release, and transitions to StateStaged when an update is ready.
func (u *DrainUpdater) CheckAndStage(ctx context.Context, progress func(downloaded, total int64)) (*StagedUpdate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	u.setState(StateChecking)
	up, err := u.cfg.Installer.CheckAndStage(ctx, progress)
	if err != nil {
		u.setState(StateFailed)
		return nil, err
	}
	if up == nil {
		u.setState(StateIdle)
		return nil, nil
	}
	if err := u.MarkStaged(*up); err != nil {
		u.setState(StateFailed)
		return nil, err
	}
	cp := *up
	return &cp, nil
}

// ForceRelaunch immediately ends any in-progress DrainDeadline wait (or marks
// a pending apply as forced), interrupting remaining active streams before
// single-shot flush, single-shot shutdown, and Relaunch.
func (u *DrainUpdater) ForceRelaunch() {
	u.forced.Store(true)
	u.forceOnce.Do(func() {
		close(u.forceCh)
	})
}

// MarkInterrupted interrupts all currently tracked still-open streams at most
// once and invokes Config.MarkInterrupted if configured.
func (u *DrainUpdater) MarkInterrupted(ctx context.Context, cause error) ([]string, error) {
	if cause == nil {
		cause = ErrDrainDeadlineExceeded
	}
	u.interruptOnce.Do(func() {
		u.streamsMu.Lock()
		pending := make([]*trackedStream, 0, len(u.openStream))
		for seq, ts := range u.openStream {
			pending = append(pending, ts)
			delete(u.openStream, seq)
		}
		u.streamsMu.Unlock()

		ids := make([]string, 0, len(pending))
		for _, ts := range pending {
			if ts.id != "" {
				ids = append(ids, ts.id)
			}
			ts.once.Do(func() {
				if ts.interrupt != nil {
					ts.interrupt(cause)
				}
			})
		}
		slices.Sort(ids)
		u.interrupted = ids

		if u.cfg.MarkInterrupted != nil {
			u.interruptErr = u.cfg.MarkInterrupted(ctx)
		}
	})
	return slices.Clone(u.interrupted), u.interruptErr
}

func waitDrainerZero(ctx context.Context, drainer InFlightDrainer) error {
	if drainer == nil {
		return nil
	}
	if cd, ok := drainer.(contextDrainer); ok {
		return cd.Drain(ctx)
	}
	if wz, ok := drainer.(waitZeroDrainer); ok {
		return wz.WaitZero(ctx)
	}
	if drainer.ActiveCount() == 0 {
		return nil
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if drainer.ActiveCount() == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// ApplyStagedUpdate executes the drain-aware hot update cutover:
//  1. Rejects immediately if no signature-verified update is staged.
//  2. Calls BeginDrain() so new arrivals immediately receive 503 + Retry-After: 2.
//  3. If ActiveCount() == 0: flushes once, shuts down SDK once, and calls Relaunch() immediately.
//  4. If ActiveCount() > 0: enters "draining_inflight", waits up to DrainDeadline (or
//     ForceRelaunch()), marks any still-open streams "interrupted", waits for handlers
//     to unwind their single-shot settlements, then flushes once, shuts down SDK once,
//     and calls Relaunch() once.
func (u *DrainUpdater) ApplyStagedUpdate(ctx context.Context) (ApplyResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	u.mu.Lock()
	var staged StagedUpdate
	hasStaged := u.staged != nil && u.staged.SignatureVerified && u.staged.Version != ""
	if hasStaged {
		staged = *u.staged
	}
	alreadyRunningOrDone := u.state == StateDrainingInFlight || u.state == StateFinalizing || u.state == StateRelaunched
	u.mu.Unlock()

	if !hasStaged && !alreadyRunningOrDone {
		return ApplyResult{}, ErrUpdateNotStaged
	}

	u.applyOnce.Do(func() {
		defer close(u.applyDoneCh)
		u.applyRes, u.applyErr = u.executeCutover(ctx, staged)
	})

	<-u.applyDoneCh
	res := u.applyRes
	res.InterruptedStreamIDs = slices.Clone(res.InterruptedStreamIDs)
	return res, u.applyErr
}

func (u *DrainUpdater) executeCutover(ctx context.Context, staged StagedUpdate) (ApplyResult, error) {
	res := ApplyResult{
		Version: staged.Version,
	}

	// Step 1: Immediately close admission gate (new HTTP requests get 503 Retry-After: 2).
	if u.cfg.Drainer != nil {
		u.cfg.Drainer.BeginDrain()
		res.InitialActiveStreams = u.cfg.Drainer.ActiveCount()
	}

	// Step 2: If active streams exist, transition to "draining_inflight" and wait up
	// to DrainDeadline or explicit user ForceRelaunch.
	if res.InitialActiveStreams > 0 && u.cfg.Drainer != nil {
		res.EnteredDrainWait = true
		u.setState(StateDrainingInFlight)

		waitCtx, cancelWait := context.WithTimeout(ctx, u.cfg.DrainDeadline)
		stopForceWatch := make(chan struct{})
		go func() {
			select {
			case <-u.forceCh:
				cancelWait()
			case <-stopForceWatch:
			}
		}()

		drainErr := waitDrainerZero(waitCtx, u.cfg.Drainer)
		close(stopForceWatch)
		cancelWait()

		remaining := u.cfg.Drainer.ActiveCount()
		if remaining > 0 || drainErr != nil {
			wasForced := u.forced.Load()
			res.Forced = wasForced
			if !wasForced && remaining > 0 {
				res.DeadlineExpired = true
			}
			if remaining > 0 {
				cause := ErrDrainDeadlineExceeded
				if wasForced {
					cause = ErrForcedRelaunch
				}
				finCtx, cancelFin := context.WithTimeout(context.WithoutCancel(ctx), u.cfg.FinalizeTimeout)
				ids, ierr := u.MarkInterrupted(finCtx, cause)
				cancelFin()

				res.InterruptedStreamIDs = ids
				res.InterruptedCount = len(ids)
				if res.InterruptedCount == 0 {
					res.InterruptedCount = int(remaining)
				}

				// Allow interrupted HTTP handlers to complete single-shot settlement &
				// EnqueueTrace(Outcome: "interrupted") strictly before telemetry flush!
				unwindCtx, cancelUnwind := context.WithTimeout(context.WithoutCancel(ctx), u.cfg.UnwindGrace)
				_ = waitDrainerZero(unwindCtx, u.cfg.Drainer)
				cancelUnwind()

				if ierr != nil {
					u.setState(StateFailed)
					return res, ierr
				}
			}
		}
	}

	// Step 3: Single-shot flush -> single-shot upstream SDK shutdown -> single-shot Relaunch.
	u.setState(StateFinalizing)
	finCtx, cancelFin := context.WithTimeout(context.WithoutCancel(ctx), u.cfg.FinalizeTimeout)
	defer cancelFin()

	u.flushOnce.Do(func() {
		if u.cfg.Flush != nil {
			u.flushErr = u.cfg.Flush(finCtx)
		}
	})
	u.shutdownOnce.Do(func() {
		if u.cfg.Shutdown != nil {
			u.shutdownErr = u.cfg.Shutdown(finCtx)
		}
	})
	if err := errors.Join(u.flushErr, u.shutdownErr); err != nil {
		u.setState(StateFailed)
		return res, err
	}

	u.relaunchOnce.Do(func() {
		if u.cfg.Relaunch != nil {
			u.relaunchErr = u.cfg.Relaunch()
		}
	})
	if u.relaunchErr != nil {
		u.setState(StateFailed)
		return res, u.relaunchErr
	}

	u.setState(StateRelaunched)
	return res, nil
}
