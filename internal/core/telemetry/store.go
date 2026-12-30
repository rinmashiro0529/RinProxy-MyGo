package telemetry

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

//go:embed schema_v1.sql
var schemaV1 string

const (
	schemaVersion                  = 1
	defaultReadPoolConns           = 8
	sentinelFileName               = "telemetry.db.sentinel"
	DefaultFlightRecorderMaxBytes  = int64(64 << 20)
	DefaultFlightRecorderTTLMillis = int64(24 * time.Hour / time.Millisecond)
)

var (
	ErrSchemaVersion          = errors.New("unsupported telemetry schema")
	ErrInvalid                = errors.New("invalid telemetry record")
	ErrNotFound               = errors.New("telemetry record not found")
	ErrConflict               = errors.New("telemetry state conflict")
	ErrLedgerCorruptOrMissing = errors.New("telemetry_ledger_corrupt_or_missing")
	ErrTelemetryBackpressure  = errors.New("telemetry_backpressure")
	ErrWriterClosed           = errors.New("telemetry_writer_closed")
)

type ReservationState string

const (
	ReservationReserved             ReservationState = "reserved"
	ReservationSettled              ReservationState = "settled"
	ReservationReleased             ReservationState = "released"
	ReservationInterruptedUnsettled ReservationState = "interrupted_unsettled"
)

type FlightRecorderStatus string

const (
	FlightStatusActiveClean      FlightRecorderStatus = "active_clean"
	FlightStatusDisabled         FlightRecorderStatus = "disabled"
	FlightStatusShredding        FlightRecorderStatus = "shredding"
	FlightStatusShredIncomplete  FlightRecorderStatus = "shred_incomplete"
	FlightStatusVaultUnavailable FlightRecorderStatus = "vault_unavailable"
)

type StoreOptions struct {
	ReadPoolConns       int
	Now                 func() time.Time
	UncleanShutdownHint bool
}

type StartupRecoveryAudit struct {
	RecoveredInterruptedCount int64
	UncleanRecoveriesTotal    int64
	LedgerCorruptOrMissing    bool
	Diagnostic                string
}

type ReservationRecord struct {
	ReservationID       string
	RequestID           string
	VirtualKeyID        string
	BillingTier         ports.BillingTier
	ReservedMicros      int64
	SettledActualMicros int64
	Currency            string
	State               ReservationState
	CreatedAtMs         int64
	UpdatedAtMs         int64
}

type TraceRecord struct {
	RequestID       string
	RootRequestID   string
	ParentRequestID string
	NodeID          string
	Scope           string
	VirtualKeyID    string
	Protocol        ports.WireProtocol
	RequestedModel  string
	Continuation    ports.ContinuationKind
	BillingTier     ports.BillingTier
	StatusCode      int
	Outcome         string
	AttemptCount    int
	Published       bool
	TTFTMs          int64
	DurationMs      int64
	StartedAtMs     int64
	CompletedAtMs   int64
}

type AttemptRecord struct {
	RequestID       string
	AttemptNo       int
	NodeID          string
	ProviderID      string
	AccountID       string
	UpstreamModel   string
	Protocol        ports.WireProtocol
	StatusCode      int
	Outcome         string
	ErrorKind       string
	RouteGeneration int
	TTFTMs          int64
	DurationMs      int64
	StartedAtMs     int64
	CompletedAtMs   int64
}

type LedgerRecord struct {
	RequestID                  string
	AttemptNo                  int
	ReservationID              string
	RootRequestID              string
	ParentRequestID            string
	NodeID                     string
	VirtualKeyID               string
	ProviderID                 string
	AccountID                  string
	Model                      string
	BillingTier                ports.BillingTier
	CacheClass                 ports.CacheClass
	GatewayCacheHit            bool
	InputUncachedTokens        int64
	UpstreamCacheReadTokens    int64
	UpstreamCacheWrite5mTokens int64
	UpstreamCacheWrite1hTokens int64
	OutputTokens               int64
	ReasoningTokens            int64
	CostTotalMicros            int64
	Currency                   string
	RecordedAtMs               int64
}

type FlightRecord struct {
	RequestID        string
	VirtualKeyID     string
	DEKGeneration    uint64
	Ciphertext       []byte
	CiphertextBytes  int64
	PayloadTruncated bool
	CreatedAtMs      int64
	ExpiresAtMs      int64
}

type FlightRecorderMeta struct {
	Status       FlightRecorderStatus
	ActiveDEKGen uint64
	TargetDEKGen uint64
	UpdatedAtMs  int64
}

type sqlQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Store struct {
	root    string
	dbPath  string
	db      *sql.DB
	conn    *sql.Conn
	readers *sql.DB
	gate    chan struct{}
	lifeMu  sync.RWMutex
	closed  bool
	corrupt bool
	audit   StartupRecoveryAudit
	nowFn   func() time.Time
}

func Open(ctx context.Context, root string, opts StoreOptions) (_ *Store, err error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || filepath.Dir(root) == root {
		return nil, ErrInvalid
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, ErrInvalid
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	dbPath := filepath.Join(root, "telemetry.db")
	sentinelPath := filepath.Join(root, sentinelFileName)

	hasDB := false
	hasSidecar := false
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, e := os.Lstat(dbPath + suffix)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if !info.Mode().IsRegular() {
			return nil, ErrInvalid
		}
		if suffix == "" {
			hasDB = true
		} else {
			hasSidecar = true
		}
	}

	hasSentinel := false
	if sInfo, e := os.Lstat(sentinelPath); e == nil {
		if !sInfo.Mode().IsRegular() {
			return nil, ErrInvalid
		}
		hasSentinel = true
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}

	newDegraded := func(reason string) *Store {
		s := &Store{
			root:    root,
			dbPath:  dbPath,
			gate:    make(chan struct{}, 1),
			corrupt: true,
			nowFn:   nowFn,
			audit: StartupRecoveryAudit{
				LedgerCorruptOrMissing: true,
				Diagnostic:             reason,
			},
		}
		s.gate <- struct{}{}
		return s
	}

	if !hasDB && (hasSentinel || hasSidecar) {
		return newDegraded("previously initialized telemetry.db is missing"), nil
	}

	p := filepath.ToSlash(dbPath)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}

	if hasDB {
		ro := u
		ro.RawQuery = "mode=ro"
		probe, e := sql.Open("sqlite", ro.String())
		if e != nil {
			return newDegraded("telemetry.db open probe failed: " + e.Error()), nil
		}
		var v int
		vErr := probe.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
		var qc string
		qcErr := probe.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&qc)
		_ = probe.Close()

		if vErr != nil || qcErr != nil || qc != "ok" {
			return newDegraded("telemetry.db integrity probe failed"), nil
		}
		if v < 0 || v > schemaVersion {
			return nil, fmt.Errorf("%w: %d", ErrSchemaVersion, v)
		}
		if v == 0 {
			// An existing 0-version file after prior sentinel initialization indicates truncation/corruption.
			if hasSentinel {
				return newDegraded("telemetry.db header reset to user_version=0 after initialization"), nil
			}
		}
	}

	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	s := &Store{
		root:   root,
		dbPath: dbPath,
		db:     db,
		gate:   make(chan struct{}, 1),
		nowFn:  nowFn,
	}
	s.gate <- struct{}{}
	defer func() {
		if err != nil {
			_ = s.Close()
		}
	}()

	if s.conn, err = db.Conn(ctx); err != nil {
		return nil, err
	}
	var mode string
	if err = s.conn.QueryRowContext(ctx, "PRAGMA locking_mode=NORMAL").Scan(&mode); err != nil || mode != "normal" {
		return nil, errors.Join(err, errors.New("normal locking_mode unavailable"))
	}
	var version int
	if err = s.conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		if hasSentinel || hasDB {
			_ = s.conn.Close()
			_ = s.db.Close()
			s.conn, s.db = nil, nil
			return newDegraded("telemetry.db writer probe failed"), nil
		}
		return nil, err
	}
	if version < 0 || version > schemaVersion {
		return nil, fmt.Errorf("%w: %d", ErrSchemaVersion, version)
	}
	if version == 0 {
		var tables int
		if err = s.conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil {
			return nil, err
		}
		if tables != 0 {
			if hasSentinel {
				_ = s.conn.Close()
				_ = s.db.Close()
				s.conn, s.db = nil, nil
				return newDegraded("telemetry.db unexpected schema at user_version=0"), nil
			}
			return nil, ErrSchemaVersion
		}
	}
	if err = s.conn.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		return nil, errors.Join(err, errors.New("WAL unavailable"))
	}
	if _, err = s.conn.ExecContext(ctx, "PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON"); err != nil {
		return nil, err
	}

	nowMs := s.nowMs()
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if version == 0 {
			if _, e := tx.ExecContext(ctx, schemaV1); e != nil {
				return e
			}
			if _, e := tx.ExecContext(ctx, `INSERT INTO telemetry_meta(id,retained_since_ms,created_at_ms,unclean_recoveries,last_recovered_interrupted,last_recovery_at_ms)
				VALUES(1,?,?,0,0,0)`, nowMs, nowMs); e != nil {
				return e
			}
			if _, e := tx.ExecContext(ctx, `INSERT INTO flight_recorder_meta(id,status,active_dek_gen,target_dek_gen,updated_at_ms)
				VALUES(1,'active_clean',1,0,?)`, nowMs); e != nil {
				return e
			}
			return nil
		}

		res, e := tx.ExecContext(ctx, `UPDATE telemetry_reservations
			SET state='interrupted_unsettled', updated_at_ms=?
			WHERE state='reserved'`, nowMs)
		if e != nil {
			return e
		}
		recovered, e := res.RowsAffected()
		if e != nil {
			return e
		}
		s.audit.RecoveredInterruptedCount = recovered
		if recovered > 0 || opts.UncleanShutdownHint {
			if _, e := tx.ExecContext(ctx, `UPDATE telemetry_meta
				SET unclean_recoveries = unclean_recoveries + 1,
				    last_recovered_interrupted = ?,
				    last_recovery_at_ms = ?
				WHERE id = 1`, recovered, nowMs); e != nil {
				return e
			}
		}
		return tx.QueryRowContext(ctx, "SELECT unclean_recoveries FROM telemetry_meta WHERE id=1").Scan(&s.audit.UncleanRecoveriesTotal)
	})
	if err != nil {
		return nil, err
	}

	if !hasSentinel {
		if err = writeSentinelFile(sentinelPath, nowMs); err != nil {
			return nil, err
		}
	}

	if _, err = s.conn.ExecContext(ctx, "PRAGMA synchronous=NORMAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000"); err != nil {
		return nil, err
	}
	var fk, syncMode, timeout int
	if err = s.conn.QueryRowContext(ctx, "SELECT foreign_keys,synchronous,timeout FROM pragma_foreign_keys,pragma_synchronous,pragma_busy_timeout").Scan(&fk, &syncMode, &timeout); err != nil || fk != 1 || syncMode != 1 || timeout != 5000 {
		return nil, errors.Join(err, errors.New("telemetry writer pragma mismatch"))
	}

	readConns := opts.ReadPoolConns
	if readConns <= 0 {
		readConns = defaultReadPoolConns
	}
	roURL := u
	q := url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(1)", "busy_timeout(5000)", "foreign_keys(1)"},
	}
	roURL.RawQuery = q.Encode()
	readers, err := sql.Open("sqlite", roURL.String())
	if err != nil {
		return nil, err
	}
	readers.SetMaxOpenConns(readConns)
	readers.SetMaxIdleConns(readConns)
	var roFK, roQO, roTimeout int
	if err = readers.QueryRowContext(ctx, "SELECT foreign_keys,query_only,timeout FROM pragma_foreign_keys,pragma_query_only,pragma_busy_timeout").Scan(&roFK, &roQO, &roTimeout); err != nil || roFK != 1 || roQO != 1 || roTimeout != 5000 {
		_ = readers.Close()
		return nil, errors.Join(err, errors.New("telemetry reader pragma mismatch"))
	}
	s.readers = readers
	return s, nil
}

func writeSentinelFile(sentinelPath string, createdAtMs int64) error {
	tmp := sentinelPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, `{"schemaVersion":1,"initializedAtMs":%d}`+"\n", createdAtMs)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, sentinelPath)
}

func (s *Store) nowMs() int64 {
	return s.nowFn().UTC().UnixMilli()
}

func (s *Store) LedgerCorruptOrMissing() bool {
	return s.corrupt
}

func (s *Store) StartupAudit() StartupRecoveryAudit {
	return s.audit
}

// CheckMeteredAdmission enforces Fail-Closed protection for restricted metered
// virtual sub-keys when a previously initialized ledger is missing or corrupt.
func (s *Store) CheckMeteredAdmission() error {
	if s.corrupt {
		return ErrLedgerCorruptOrMissing
	}
	return nil
}

func (s *Store) DBPath() string {
	return s.dbPath
}

func (s *Store) Close() error {
	<-s.gate
	defer func() { s.gate <- struct{}{} }()
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	s.closed = true
	var err error
	if s.readers != nil {
		err = errors.Join(err, s.readers.Close())
		s.readers = nil
	}
	if s.conn != nil {
		err = errors.Join(err, s.conn.Close())
		s.conn = nil
	}
	if s.db != nil {
		err = errors.Join(err, s.db.Close())
		s.db = nil
	}
	return err
}

func (s *Store) serial(ctx context.Context, fn func() error) error {
	if s.corrupt {
		return ErrLedgerCorruptOrMissing
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.gate:
	}
	defer func() { s.gate <- struct{}{} }()
	if s.db == nil || s.conn == nil {
		return sql.ErrConnDone
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

func (s *Store) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	return s.serial(ctx, func() error {
		tx, err := s.conn.BeginTx(context.WithoutCancel(ctx), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = fn(tx); err != nil {
			return mapConstraint(err)
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return mapConstraint(tx.Commit())
	})
}

func (s *Store) roTx(ctx context.Context, fn func(sqlQueryer) error) error {
	if s.corrupt {
		return ErrLedgerCorruptOrMissing
	}
	s.lifeMu.RLock()
	defer s.lifeMu.RUnlock()
	if s.closed || s.readers == nil {
		return sql.ErrConnDone
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := s.readers.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(tx)
}

func mapConstraint(err error) error {
	var sc interface{ Code() int }
	if errors.As(err, &sc) {
		switch sc.Code() {
		case 1555, 2067:
			return errors.Join(ErrConflict, err)
		case 275, 787, 1299:
			return errors.Join(ErrInvalid, err)
		}
	}
	return err
}

func lookupErr(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func normalizeCurrency(c string) string {
	if c == "" {
		return "USD"
	}
	return c
}

func normalizeBillingTier(t ports.BillingTier) ports.BillingTier {
	if t == "" {
		return ports.BillingTier0Subscription
	}
	return t
}

func normalizeCacheClass(c ports.CacheClass) ports.CacheClass {
	if c == "" {
		return ports.CacheClassNone
	}
	return c
}

func applyReserveTx(ctx context.Context, tx *sql.Tx, r ReservationRecord, defaultNowMs int64) error {
	if r.ReservationID == "" || r.RequestID == "" {
		return ErrInvalid
	}
	tier := normalizeBillingTier(r.BillingTier)
	created := r.CreatedAtMs
	if created == 0 {
		created = defaultNowMs
	}
	updated := r.UpdatedAtMs
	if updated == 0 {
		updated = created
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO telemetry_reservations(
		reservation_id,request_id,virtual_key_id,billing_tier,reserved_micros,settled_actual_micros,currency,state,created_at_ms,updated_at_ms
	) VALUES(?,?,?,?,?,0,?,'reserved',?,?)
	ON CONFLICT(reservation_id) DO NOTHING`,
		r.ReservationID, r.RequestID, r.VirtualKeyID, string(tier), r.ReservedMicros,
		normalizeCurrency(r.Currency), created, updated,
	)
	return err
}

func applySettleTx(ctx context.Context, tx *sql.Tx, r ReservationRecord, attempts []LedgerRecord, defaultNowMs int64) (bool, error) {
	if err := applyReserveTx(ctx, tx, r, defaultNowMs); err != nil {
		return false, err
	}
	updated := r.UpdatedAtMs
	if updated == 0 {
		updated = defaultNowMs
	}
	res, err := tx.ExecContext(ctx, `UPDATE telemetry_reservations
		SET state='settled', settled_actual_micros=?, updated_at_ms=?
		WHERE reservation_id=? AND state='reserved'`,
		r.SettledActualMicros, updated, r.ReservationID,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	won := affected == 1
	if !won {
		// Check whether this reservation had already settled so late per-attempt
		// idempotent inserts (ON CONFLICT DO NOTHING) only attach to settled reservations,
		// never to released or interrupted_unsettled ones.
		var curState string
		if err := tx.QueryRowContext(ctx, "SELECT state FROM telemetry_reservations WHERE reservation_id=?", r.ReservationID).Scan(&curState); err != nil {
			return false, lookupErr(err)
		}
		if curState != string(ReservationSettled) {
			return false, nil
		}
	}
	for _, entry := range attempts {
		if entry.ReservationID == "" {
			entry.ReservationID = r.ReservationID
		}
		if entry.RequestID == "" {
			entry.RequestID = r.RequestID
		}
		if entry.VirtualKeyID == "" {
			entry.VirtualKeyID = r.VirtualKeyID
		}
		if entry.BillingTier == "" {
			entry.BillingTier = normalizeBillingTier(r.BillingTier)
		}
		if err := insertLedgerEntryTx(ctx, tx, entry, updated); err != nil {
			return false, err
		}
	}
	return won, nil
}

func applyReleaseTx(ctx context.Context, tx *sql.Tx, r ReservationRecord, defaultNowMs int64) (bool, error) {
	if err := applyReserveTx(ctx, tx, r, defaultNowMs); err != nil {
		return false, err
	}
	updated := r.UpdatedAtMs
	if updated == 0 {
		updated = defaultNowMs
	}
	res, err := tx.ExecContext(ctx, `UPDATE telemetry_reservations
		SET state='released', settled_actual_micros=0, updated_at_ms=?
		WHERE reservation_id=? AND state='reserved'`,
		updated, r.ReservationID,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	return affected == 1, err
}

func insertLedgerEntryTx(ctx context.Context, tx *sql.Tx, e LedgerRecord, defaultNowMs int64) error {
	if e.RequestID == "" || e.AttemptNo <= 0 || e.ReservationID == "" {
		return ErrInvalid
	}
	recAt := e.RecordedAtMs
	if recAt == 0 {
		recAt = defaultNowMs
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO telemetry_ledger(
		request_id,attempt_no,reservation_id,root_request_id,parent_request_id,node_id,virtual_key_id,
		provider_id,account_id,model,billing_tier,cache_class,gateway_cache_hit,
		input_uncached_tokens,upstream_cache_read_tokens,upstream_cache_write_5m_tokens,upstream_cache_write_1h_tokens,
		output_tokens,reasoning_tokens,cost_total_micros,currency,recorded_at_ms
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(request_id, attempt_no) DO NOTHING`,
		e.RequestID, e.AttemptNo, e.ReservationID, e.RootRequestID, e.ParentRequestID,
		defaultStr(e.NodeID, "local"), e.VirtualKeyID, e.ProviderID, e.AccountID, e.Model,
		string(normalizeBillingTier(e.BillingTier)), string(normalizeCacheClass(e.CacheClass)),
		boolToInt(e.GatewayCacheHit),
		e.InputUncachedTokens, e.UpstreamCacheReadTokens, e.UpstreamCacheWrite5mTokens, e.UpstreamCacheWrite1hTokens,
		e.OutputTokens, e.ReasoningTokens, e.CostTotalMicros, normalizeCurrency(e.Currency), recAt,
	)
	return err
}

func upsertTraceTx(ctx context.Context, tx *sql.Tx, t TraceRecord, defaultNowMs int64) error {
	if t.RequestID == "" {
		return ErrInvalid
	}
	started := t.StartedAtMs
	if started == 0 {
		started = defaultNowMs
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO telemetry_traces(
		request_id,root_request_id,parent_request_id,node_id,scope,virtual_key_id,
		protocol,requested_model,continuation,billing_tier,status_code,outcome,
		attempt_count,published,ttft_ms,duration_ms,started_at_ms,completed_at_ms
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(request_id) DO UPDATE SET
		status_code=excluded.status_code,
		outcome=excluded.outcome,
		attempt_count=max(telemetry_traces.attempt_count, excluded.attempt_count),
		published=max(telemetry_traces.published, excluded.published),
		ttft_ms=CASE WHEN excluded.ttft_ms > 0 THEN excluded.ttft_ms ELSE telemetry_traces.ttft_ms END,
		duration_ms=max(telemetry_traces.duration_ms, excluded.duration_ms),
		completed_at_ms=max(telemetry_traces.completed_at_ms, excluded.completed_at_ms)`,
		t.RequestID, t.RootRequestID, t.ParentRequestID, defaultStr(t.NodeID, "local"),
		defaultStr(t.Scope, "default"), t.VirtualKeyID, string(t.Protocol), t.RequestedModel,
		string(t.Continuation), string(normalizeBillingTier(t.BillingTier)),
		t.StatusCode, t.Outcome, t.AttemptCount, boolToInt(t.Published),
		t.TTFTMs, t.DurationMs, started, t.CompletedAtMs,
	)
	return err
}

func upsertAttemptTx(ctx context.Context, tx *sql.Tx, a AttemptRecord, defaultNowMs int64) error {
	if a.RequestID == "" || a.AttemptNo <= 0 {
		return ErrInvalid
	}
	started := a.StartedAtMs
	if started == 0 {
		started = defaultNowMs
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO telemetry_attempts(
		request_id,attempt_no,node_id,provider_id,account_id,upstream_model,protocol,
		status_code,outcome,error_kind,route_generation,ttft_ms,duration_ms,started_at_ms,completed_at_ms
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(request_id, attempt_no) DO UPDATE SET
		status_code=excluded.status_code,
		outcome=excluded.outcome,
		error_kind=excluded.error_kind,
		ttft_ms=CASE WHEN excluded.ttft_ms > 0 THEN excluded.ttft_ms ELSE telemetry_attempts.ttft_ms END,
		duration_ms=max(telemetry_attempts.duration_ms, excluded.duration_ms),
		completed_at_ms=max(telemetry_attempts.completed_at_ms, excluded.completed_at_ms)`,
		a.RequestID, a.AttemptNo, defaultStr(a.NodeID, "local"), a.ProviderID, a.AccountID,
		a.UpstreamModel, string(a.Protocol), a.StatusCode, a.Outcome, a.ErrorKind,
		a.RouteGeneration, a.TTFTMs, a.DurationMs, started, a.CompletedAtMs,
	)
	return err
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func (s *Store) Reserve(ctx context.Context, r ReservationRecord) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		return applyReserveTx(ctx, tx, r, s.nowMs())
	})
}

func (s *Store) Settle(ctx context.Context, r ReservationRecord, attempts ...LedgerRecord) (won bool, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		won, e = applySettleTx(ctx, tx, r, attempts, s.nowMs())
		return e
	})
	return
}

func (s *Store) Release(ctx context.Context, r ReservationRecord) (won bool, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		won, e = applyReleaseTx(ctx, tx, r, s.nowMs())
		return e
	})
	return
}

func putFlightRecordTx(ctx context.Context, tx *sql.Tx, rec FlightRecord, maxBytes int64, nowMs int64) error {
	if rec.RequestID == "" || rec.DEKGeneration == 0 || rec.Ciphertext == nil {
		return ErrInvalid
	}
	if rec.CiphertextBytes == 0 {
		rec.CiphertextBytes = int64(len(rec.Ciphertext))
	}
	if rec.CiphertextBytes != int64(len(rec.Ciphertext)) {
		return ErrInvalid
	}
	if rec.CreatedAtMs == 0 {
		rec.CreatedAtMs = nowMs
	}
	if rec.ExpiresAtMs == 0 {
		rec.ExpiresAtMs = rec.CreatedAtMs + DefaultFlightRecorderTTLMillis
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO flight_records(
		request_id,virtual_key_id,dek_generation,ciphertext,ciphertext_bytes,payload_truncated,created_at_ms,expires_at_ms
	) VALUES(?,?,?,?,?,?,?,?)
	ON CONFLICT(request_id) DO UPDATE SET
		virtual_key_id=excluded.virtual_key_id,
		dek_generation=excluded.dek_generation,
		ciphertext=excluded.ciphertext,
		ciphertext_bytes=excluded.ciphertext_bytes,
		payload_truncated=excluded.payload_truncated,
		created_at_ms=excluded.created_at_ms,
		expires_at_ms=excluded.expires_at_ms`,
		rec.RequestID, rec.VirtualKeyID, rec.DEKGeneration, rec.Ciphertext, rec.CiphertextBytes,
		boolToInt(rec.PayloadTruncated), rec.CreatedAtMs, rec.ExpiresAtMs,
	)
	if err != nil {
		return err
	}
	if maxBytes > 0 {
		_, err = trimFlightRecordsTx(ctx, tx, maxBytes, nowMs)
	}
	return err
}

func trimFlightRecordsTx(ctx context.Context, tx *sql.Tx, maxBytes int64, nowMs int64) (int64, error) {
	if maxBytes < 0 {
		return 0, ErrInvalid
	}
	var deleted int64
	if nowMs > 0 {
		res, err := tx.ExecContext(ctx, "DELETE FROM flight_records WHERE expires_at_ms <= ?", nowMs)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		deleted += n
	}
	var totalBytes int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(sum(ciphertext_bytes), 0) FROM flight_records").Scan(&totalBytes); err != nil {
		return deleted, err
	}
	if totalBytes <= maxBytes {
		return deleted, nil
	}

	type candidate struct {
		reqID string
		bytes int64
	}
	rows, err := tx.QueryContext(ctx, "SELECT request_id, ciphertext_bytes FROM flight_records ORDER BY created_at_ms ASC, request_id ASC")
	if err != nil {
		return deleted, err
	}
	var toDelete []string
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.reqID, &c.bytes); err != nil {
			_ = rows.Close()
			return deleted, err
		}
		if totalBytes > maxBytes {
			toDelete = append(toDelete, c.reqID)
			totalBytes -= c.bytes
		} else {
			break
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return deleted, err
	}
	for _, id := range toDelete {
		res, err := tx.ExecContext(ctx, "DELETE FROM flight_records WHERE request_id=?", id)
		if err != nil {
			return deleted, err
		}
		n, _ := res.RowsAffected()
		deleted += n
	}
	return deleted, nil
}

func (s *Store) PutFlightRecord(ctx context.Context, rec FlightRecord, maxBytes int64, nowMs int64) error {
	if nowMs == 0 {
		nowMs = s.nowMs()
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		return putFlightRecordTx(ctx, tx, rec, maxBytes, nowMs)
	})
}

// DeleteFlightRecordsUpToGen removes encrypted flight-recorder rows up to upToGen
// inside a standard SQLite write transaction and runs a non-destructive PASSIVE
// WAL checkpoint. It never truncates telemetry.db or telemetry.db-wal directly,
// preserving co-resident telemetry_ledger rows and indexes 100% intact.
func (s *Store) DeleteFlightRecordsUpToGen(ctx context.Context, upToGen uint64) (int64, error) {
	var deleted int64
	err := s.serial(ctx, func() error {
		tx, err := s.conn.BeginTx(context.WithoutCancel(ctx), nil)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM flight_records WHERE dek_generation <= ?", upToGen)
		if err != nil {
			_ = tx.Rollback()
			return mapConstraint(err)
		}
		deleted, err = res.RowsAffected()
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err = tx.Commit(); err != nil {
			return mapConstraint(err)
		}
		_, _ = s.conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA wal_checkpoint(PASSIVE)")
		return nil
	})
	return deleted, err
}

// TrimFlightRecordsBudget evicts expired rows (expires_at_ms <= nowMs) and oldest
// rows until sum(ciphertext_bytes) <= maxBytes inside a transaction, followed by
// a safe PASSIVE WAL checkpoint (never truncating shared database files).
func (s *Store) TrimFlightRecordsBudget(ctx context.Context, maxBytes int64, nowMs int64) (int64, error) {
	if maxBytes < 0 {
		return 0, ErrInvalid
	}
	var deleted int64
	err := s.serial(ctx, func() error {
		tx, err := s.conn.BeginTx(context.WithoutCancel(ctx), nil)
		if err != nil {
			return err
		}
		n, err := trimFlightRecordsTx(ctx, tx, maxBytes, nowMs)
		if err != nil {
			_ = tx.Rollback()
			return mapConstraint(err)
		}
		if err = tx.Commit(); err != nil {
			return mapConstraint(err)
		}
		deleted = n
		_, _ = s.conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA wal_checkpoint(PASSIVE)")
		return nil
	})
	return deleted, err
}

func (s *Store) SetFlightRecorderStatus(ctx context.Context, status FlightRecorderStatus, activeDEKGen, targetDEKGen uint64, updatedAtMs int64) error {
	if updatedAtMs == 0 {
		updatedAtMs = s.nowMs()
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO flight_recorder_meta(id,status,active_dek_gen,target_dek_gen,updated_at_ms)
			VALUES(1,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET
				status=excluded.status,
				active_dek_gen=excluded.active_dek_gen,
				target_dek_gen=excluded.target_dek_gen,
				updated_at_ms=excluded.updated_at_ms`,
			string(status), activeDEKGen, targetDEKGen, updatedAtMs,
		)
		return err
	})
}
