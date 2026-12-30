// Package storage owns the chat authority. OpenSpike is the separate M0 fixture.
package storage

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
)

type Document struct {
	ID   int64
	Body string
}
type write struct {
	ctx    context.Context
	docs   []Document
	result chan error
}
type Store struct {
	writer, readers *sql.DB
	queue           chan write
	done            chan struct{}
	mu              sync.RWMutex
	closed          bool
}

// OpenSpike opens an experiment DB in an existing private local directory.
// The composition root registers the modernc driver; Core imports no native adapter.
func OpenSpike(ctx context.Context, path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	open := func(mode string, limit int) (*sql.DB, error) {
		q := url.Values{"mode": {mode}, "_pragma": {"busy_timeout(5000)", "foreign_keys(1)"}}
		u := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
		db, e := sql.Open("sqlite", u.String())
		if e == nil {
			db.SetMaxOpenConns(limit)
		}
		return db, e
	}
	w, err := open("rwc", 1)
	if err != nil {
		return nil, err
	}
	var mode string
	if err = w.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		w.Close()
		return nil, errors.Join(err, errors.New("WAL unavailable"))
	}
	// DDL is intentionally limited to a new spike DB; production migrations are separate.
	tx, err := w.BeginTx(ctx, nil)
	if err == nil {
		_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS spike_docs(id INTEGER PRIMARY KEY,body TEXT NOT NULL); CREATE VIRTUAL TABLE IF NOT EXISTS spike_fts USING fts5(body);`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
	}
	if err != nil {
		w.Close()
		return nil, err
	}
	r, err := open("ro", 4)
	if err != nil {
		w.Close()
		return nil, err
	}
	for _, db := range []*sql.DB{w, r} {
		var fk, timeout int
		err = db.QueryRowContext(ctx, `SELECT foreign_keys,timeout FROM pragma_foreign_keys,pragma_busy_timeout`).Scan(&fk, &timeout)
		if err != nil || fk != 1 || timeout != 5000 {
			r.Close()
			w.Close()
			return nil, errors.Join(err, errors.New("connection pragma mismatch"))
		}
	}
	s := &Store{writer: w, readers: r, queue: make(chan write, 16), done: make(chan struct{})}
	go s.run()
	return s, nil
}
func (s *Store) run() {
	defer close(s.done)
	for j := range s.queue {
		j.result <- s.apply(j)
	}
}
func (s *Store) apply(j write) error {
	tx, err := s.writer.BeginTx(j.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range j.docs {
		if _, err := tx.ExecContext(j.ctx, "INSERT INTO spike_docs VALUES(?,?)", d.ID, d.Body); err != nil {
			return err
		}
		if _, err := tx.ExecContext(j.ctx, "INSERT INTO spike_fts(rowid,body) VALUES(?,?)", d.ID, d.Body); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Insert waits for the actual commit or rollback once a batch is accepted.
func (s *Store) Insert(ctx context.Context, docs ...Document) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return sql.ErrConnDone
	}
	j := write{ctx, docs, make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.queue <- j:
	}
	return <-j.result
}

// Search uses FTS5 phrase semantics (unicode61), not a raw MATCH expression or substring search.
func (s *Store) Search(ctx context.Context, text string) ([]int64, error) {
	if strings.ContainsRune(text, 0) {
		return nil, errors.New("invalid query")
	}
	phrase := `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
	rows, err := s.readers.QueryContext(ctx, "SELECT rowid FROM spike_fts WHERE spike_fts MATCH ? ORDER BY rowid LIMIT 100", phrase)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	close(s.queue)
	<-s.done
	return errors.Join(s.readers.Close(), s.writer.Close())
}
