package storage

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
)

const defaultReadPoolConns = 8

type sqlQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *ChatStore) initNormalWALReadPool(ctx context.Context, baseURL url.URL, readConns int) error {
	if readConns <= 0 {
		readConns = defaultReadPoolConns
	}
	var lockMode string
	if err := s.conn.QueryRowContext(ctx, "PRAGMA locking_mode=NORMAL").Scan(&lockMode); err != nil || lockMode != "normal" {
		return errors.Join(err, errors.New("normal locking_mode unavailable"))
	}
	var journalMode string
	if err := s.conn.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journalMode); err != nil || journalMode != "wal" {
		return errors.Join(err, errors.New("WAL unavailable"))
	}
	if _, err := s.conn.ExecContext(ctx, "PRAGMA synchronous=NORMAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000"); err != nil {
		return err
	}
	var fk, syncMode, timeout int
	if err := s.conn.QueryRowContext(ctx, "SELECT foreign_keys,synchronous,timeout FROM pragma_foreign_keys,pragma_synchronous,pragma_busy_timeout").Scan(&fk, &syncMode, &timeout); err != nil || fk != 1 || syncMode != 1 || timeout != 5000 {
		return errors.Join(err, errors.New("writer connection pragma mismatch"))
	}

	roURL := baseURL
	q := url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(1)", "busy_timeout(5000)", "foreign_keys(1)"},
	}
	roURL.RawQuery = q.Encode()
	readers, err := sql.Open("sqlite", roURL.String())
	if err != nil {
		return err
	}
	readers.SetMaxOpenConns(readConns)
	readers.SetMaxIdleConns(readConns)

	var roFK, roQueryOnly, roTimeout int
	if err := readers.QueryRowContext(ctx, "SELECT foreign_keys,query_only,timeout FROM pragma_foreign_keys,pragma_query_only,pragma_busy_timeout").Scan(&roFK, &roQueryOnly, &roTimeout); err != nil || roFK != 1 || roQueryOnly != 1 || roTimeout != 5000 {
		_ = readers.Close()
		return errors.Join(err, errors.New("reader pool pragma mismatch"))
	}
	s.readers = readers
	return nil
}

// roTx runs fn against a consistent MVCC WAL read snapshot from the N-reader pool
// without blocking or waiting on the single writer gate. Internal pre-pool views
// (such as runImport's in-gate view) fall back to the pinned connection.
func (s *ChatStore) roTx(ctx context.Context, fn func(sqlQueryer) error) error {
	s.lifeMu.RLock()
	readers := s.readers
	closed := s.closed
	if closed {
		s.lifeMu.RUnlock()
		return sql.ErrConnDone
	}
	if readers == nil {
		s.lifeMu.RUnlock()
		return s.serial(ctx, func() error { return fn(s.conn) })
	}
	defer s.lifeMu.RUnlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := readers.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(tx)
}
