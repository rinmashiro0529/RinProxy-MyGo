package storage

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
)

//go:embed schema.sql
var schemaV5 string

var (
	ErrSchemaVersion      = errors.New("unsupported chat schema")
	ErrMissingCatalog     = errors.New("attachment directory has no authoritative catalog")
	ErrConflict           = errors.New("chat version or state conflict")
	ErrReplyNotSelectable = errors.New("only a terminal tail reply can switch versions")
	ErrNotFound           = errors.New("chat record not found")
	ErrInvalid            = errors.New("invalid chat record")
	ErrAttachmentMissing  = errors.New("referenced attachment missing")
	ErrAttachmentCorrupt  = errors.New("attachment integrity failure")
)

type FaultPoint string

const (
	AfterTempSync        FaultPoint = "afterTempSync"
	AfterRename          FaultPoint = "afterRename"
	AfterCommit          FaultPoint = "afterCommit"
	DuringGC             FaultPoint = "duringGC"
	AfterMigrationBackup FaultPoint = "afterMigrationBackup"
	DuringMigrationDDL   FaultPoint = "duringMigrationDDL"
	DuringMigrationDAG   FaultPoint = "duringMigrationDAG"
	BeforeMigrationCheck FaultPoint = "beforeMigrationCheck"
)

type Options struct {
	// Fault is for process-death tests. It runs on the writer; do not re-enter the store.
	Fault func(FaultPoint)
}

// ChatStore owns a serialized single writer connection and an N-connection
// read-only WAL pool. The cancellable admission gate covers filesystem writes as well as SQL writes.
type ChatStore struct {
	db      *sql.DB
	conn    *sql.Conn
	readers *sql.DB
	lifeMu  sync.RWMutex
	closed  bool
	gate    chan struct{}
	dir     string
	opts    Options
}

// Open uses an absolute, private application directory, not a user-picked
// filename. The composition root must register modernc.org/sqlite.
func Open(ctx context.Context, root string, opts Options) (_ *ChatStore, err error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || filepath.Dir(root) == root {
		return nil, ErrInvalid
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	if err = directory(root); err != nil {
		return nil, err
	}
	path := filepath.Join(root, "chat.db")
	dir := filepath.Join(root, "attachments")
	hasDB := false
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, e := os.Lstat(path + suffix)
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
		} else if !hasDB {
			return nil, ErrMissingCatalog
		}
	}
	if !hasDB {
		if err = emptyOrAbsent(dir); err != nil {
			return nil, err
		}
	}
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	// A writable SQLite connection may checkpoint an existing WAL on its
	// last close, even if our version check itself was only a SELECT.
	if hasDB {
		ro := u
		ro.RawQuery = "mode=ro"
		probe, e := sql.Open("sqlite", ro.String())
		if e != nil {
			return nil, e
		}
		var v int
		e = probe.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
		if e = errors.Join(e, probe.Close()); e != nil {
			return nil, e
		}
		if v < 0 || v > schemaVersion {
			return nil, fmt.Errorf("%w: %d", ErrSchemaVersion, v)
		}
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &ChatStore{db: db, gate: make(chan struct{}, 1), dir: dir, opts: opts}
	s.gate <- struct{}{}
	defer func() {
		if err != nil {
			_ = s.Close()
		}
	}()
	if s.conn, err = db.Conn(ctx); err != nil {
		return nil, err
	}
	// Keep locking_mode=NORMAL so WAL permits the 1-writer + N-reader pool, while
	// busy_timeout remains 0 during startup recovery so a competing live writer fails fast.
	var mode string
	if err = s.conn.QueryRowContext(ctx, "PRAGMA locking_mode=NORMAL").Scan(&mode); err != nil || mode != "normal" {
		return nil, errors.Join(err, errors.New("normal locking_mode unavailable"))
	}
	var version, tables int
	if err = s.conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	if version < 0 || version > schemaVersion {
		return nil, fmt.Errorf("%w: %d", ErrSchemaVersion, version)
	}
	if version == 0 {
		if err = s.conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil {
			return nil, err
		}
		if tables != 0 {
			return nil, ErrSchemaVersion
		}
		if err = emptyOrAbsent(dir); err != nil {
			return nil, err
		}
	}
	if err = s.conn.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		return nil, errors.Join(err, errors.New("WAL unavailable"))
	}
	if _, err = s.conn.ExecContext(ctx, "PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON"); err != nil {
		return nil, err
	}
	var fk, sync int
	if err = s.conn.QueryRowContext(ctx, "SELECT foreign_keys,synchronous FROM pragma_foreign_keys,pragma_synchronous").Scan(&fk, &sync); err != nil || fk != 1 || sync != 2 {
		return nil, errors.Join(err, errors.New("connection pragma mismatch"))
	}
	if err = os.Mkdir(s.dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err = directory(s.dir); err != nil {
		return nil, err
	}
	if version > 0 && version < schemaVersion {
		if err = s.migrate(ctx, path, version); err != nil {
			return nil, err
		}
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if version == 0 {
			if _, e := tx.ExecContext(ctx, schemaV5+v3Tables+v5Tables); e != nil {
				return e
			}
			at := now()
			if _, e := tx.ExecContext(ctx, "UPDATE control_nodes SET created_at=?1, updated_at=?1 WHERE node_id='local'", at); e != nil {
				return e
			}
		} else {
			if _, e := tx.ExecContext(ctx, "UPDATE revision_clock SET value=value WHERE id=1"); e != nil {
				return e
			}
		}
		return recoverStreaming(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	if err = s.GC(ctx); err != nil {
		return nil, err
	}
	if err = s.initNormalWALReadPool(ctx, u, defaultReadPoolConns); err != nil {
		return nil, err
	}
	return s, nil
}

func emptyOrAbsent(dir string) error {
	err := directory(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) != 0 {
		return ErrMissingCatalog
	}
	return err
}
func directory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrInvalid
	}
	return nil
}
func (s *ChatStore) Close() error {
	<-s.gate
	defer func() { s.gate <- struct{}{} }()
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.db == nil {
		s.closed = true
		return nil
	}
	s.closed = true
	var err error
	if s.readers != nil {
		err = errors.Join(err, s.readers.Close())
		s.readers = nil
	}
	if s.conn != nil {
		err = errors.Join(err, s.conn.Close())
	}
	err = errors.Join(err, s.db.Close())
	s.db = nil
	return err
}
func (s *ChatStore) serial(ctx context.Context, f func() error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.gate:
	}
	defer func() { s.gate <- struct{}{} }()
	if s.db == nil {
		return sql.ErrConnDone
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return f()
}
func (s *ChatStore) transaction(ctx context.Context, f func(*sql.Tx) error) error {
	return s.serial(ctx, func() error { return s.inTx(ctx, f) })
}
func (s *ChatStore) inTx(ctx context.Context, f func(*sql.Tx) error) error {
	// Keep ownership of the pinned connection until rollback/commit actually
	// ends. A cancelled caller must not discard the exclusive connection.
	tx, err := s.conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = f(tx); err != nil {
		return constraint(err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return constraint(tx.Commit())
}
func constraint(err error) error {
	var sc interface{ Code() int }
	if errors.As(err, &sc) {
		switch sc.Code() {
		case 1555, 2067:
			return errors.Join(ErrConflict, err) // PRIMARY KEY, UNIQUE
		case 275, 787, 1299:
			return errors.Join(ErrInvalid, err) // CHECK, FOREIGN KEY, NOT NULL
		}
	}
	return err
}
func (s *ChatStore) hit(p FaultPoint) {
	if s.opts.Fault != nil {
		s.opts.Fault(p)
	}
}
func lookup(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
func now() int64 { return time.Now().UnixMilli() }
func nextVersion(ctx context.Context, tx *sql.Tx) (v int64, err error) {
	err = tx.QueryRowContext(ctx, "UPDATE revision_clock SET value=value+1 WHERE id=1 RETURNING value").Scan(&v)
	return
}
func check(ctx context.Context, tx *sql.Tx, id string, want int64) error {
	var actual int64
	if err := tx.QueryRowContext(ctx, "SELECT version FROM conversations WHERE id=?", id).Scan(&actual); err != nil {
		return lookup(err)
	}
	if actual != want {
		return ErrConflict
	}
	return nil
}

func project(ctx context.Context, tx *sql.Tx, id string, v, at int64) error {
	_, err := tx.ExecContext(ctx, `WITH RECURSIVE active_chain(id, parent_id) AS (
	   SELECT m.id, m.parent_id
	   FROM conversations c
	   JOIN messages m ON m.conversation_id = c.id AND m.id = c.active_leaf_message_id
	   WHERE c.id = ?1
	   UNION ALL
	   SELECT p.id, p.parent_id
	   FROM active_chain a
	   JOIN messages p ON p.conversation_id = ?1 AND p.id = a.parent_id
	   WHERE a.parent_id IS NOT NULL
	 )
	 UPDATE conversations SET version=?2, updated_at=?3,
	 message_count=(SELECT count(*) FROM active_chain),
	 (summary_text,last_message_at,last_message_state)=(
	   SELECT substr(coalesce(m.display_text,''),1,160),coalesce(m.created_at,0),coalesce(m.state,'')
	   FROM (SELECT 1) LEFT JOIN messages m ON m.conversation_id=?1 AND m.id=conversations.active_leaf_message_id)
	 WHERE id=?1`, id, v, at)
	return err
}
func recoverStreaming(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT conversation_id FROM messages WHERE state='streaming'")
	if err != nil {
		return err
	}
	ids, err := collect(rows, func(r *sql.Rows) (id string, e error) { e = r.Scan(&id); return })
	if err != nil || len(ids) == 0 {
		return err
	}
	at := now()
	if _, err = tx.ExecContext(ctx, `UPDATE attempts SET state='interrupted',failure_kind='generationInterrupted',completed_at=? WHERE state='streaming'
	 AND message_id IN (SELECT id FROM messages WHERE state='streaming')`, at); err != nil {
		return err
	}
	// Touch the indexed body through its normal trigger in this transaction.
	if _, err = tx.ExecContext(ctx, `UPDATE messages SET state='interrupted',failure_kind='generationInterrupted',updated_at=?,display_text=display_text WHERE state='streaming'`, at); err != nil {
		return err
	}
	for _, id := range ids {
		v, err := nextVersion(ctx, tx)
		if err != nil {
			return err
		}
		if err = project(ctx, tx, id, v, at); err != nil {
			return err
		}
	}
	return nil
}
func collect[T any](rows *sql.Rows, scan func(*sql.Rows) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
