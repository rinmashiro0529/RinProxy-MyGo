package flight_recorder

import (
	"context"
	"database/sql"
	"errors"
)

const sqlSchemaDDL = `
CREATE TABLE IF NOT EXISTS flight_recorder_meta (
	singleton_id INTEGER PRIMARY KEY CHECK (singleton_id = 1),
	status TEXT NOT NULL CHECK (status IN ('active_clean', 'shredding', 'disabled')),
	target_dek_gen INTEGER NOT NULL DEFAULT 0,
	updated_at_ms INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS flight_records (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	request_id TEXT NOT NULL,
	virtual_key_id TEXT NOT NULL,
	dek_generation INTEGER NOT NULL,
	created_at_ms INTEGER NOT NULL,
	expires_at_ms INTEGER NOT NULL,
	payload_truncated INTEGER NOT NULL DEFAULT 0 CHECK (payload_truncated IN (0, 1)),
	ciphertext_bytes INTEGER NOT NULL CHECK (ciphertext_bytes >= 0),
	ciphertext BLOB NOT NULL
) STRICT;

CREATE INDEX IF NOT EXISTS idx_flight_records_expires ON flight_records(expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_flight_records_dek_gen ON flight_records(dek_generation);
`

// SQLPersistence implements RecordPersistence over a shared *sql.DB (such as telemetry.db)
// using standard SQLite transactions without ever truncating shared DB or WAL files.
type SQLPersistence struct {
	db *sql.DB
}

func NewSQLPersistence(ctx context.Context, db *sql.DB) (*SQLPersistence, error) {
	if db == nil {
		return nil, errors.New("nil_sql_db")
	}
	if _, err := db.ExecContext(ctx, sqlSchemaDDL); err != nil {
		return nil, err
	}
	return &SQLPersistence{db: db}, nil
}

func (p *SQLPersistence) LoadMeta(ctx context.Context) (RecorderMeta, error) {
	var (
		statusStr string
		targetGen int64
		updatedMs int64
	)
	err := p.db.QueryRowContext(ctx,
		`SELECT status, target_dek_gen, updated_at_ms FROM flight_recorder_meta WHERE singleton_id = 1`,
	).Scan(&statusStr, &targetGen, &updatedMs)
	if errors.Is(err, sql.ErrNoRows) {
		return RecorderMeta{Status: MetaStatusActiveClean, TargetDEKGen: 0}, nil
	}
	if err != nil {
		return RecorderMeta{}, err
	}
	return RecorderMeta{
		Status:       MetaStatus(statusStr),
		TargetDEKGen: uint64(targetGen),
		UpdatedAtMs:  updatedMs,
	}, nil
}

func (p *SQLPersistence) SaveMeta(ctx context.Context, meta RecorderMeta) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO flight_recorder_meta (singleton_id, status, target_dek_gen, updated_at_ms)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(singleton_id) DO UPDATE SET
			status = excluded.status,
			target_dek_gen = excluded.target_dek_gen,
			updated_at_ms = excluded.updated_at_ms
	`, string(meta.Status), int64(meta.TargetDEKGen), meta.UpdatedAtMs)
	return err
}

func (p *SQLPersistence) AppendAndPrune(ctx context.Context, recs []StoredRecord, nowMs int64, maxCiphertextBytes int64) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if len(recs) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO flight_records (
				request_id, virtual_key_id, dek_generation, created_at_ms,
				expires_at_ms, payload_truncated, ciphertext_bytes, ciphertext
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			return err
		}
		defer stmt.Close()

		for _, rec := range recs {
			trunc := 0
			if rec.PayloadTruncated {
				trunc = 1
			}
			if _, err := stmt.ExecContext(
				ctx,
				rec.RequestID,
				rec.VirtualKeyID,
				int64(rec.DEKGeneration),
				rec.CreatedAtMs,
				rec.ExpiresAtMs,
				trunc,
				int64(len(rec.Ciphertext)),
				rec.Ciphertext,
			); err != nil {
				return err
			}
		}
	}

	// TTL eviction (24h window).
	if _, err := tx.ExecContext(ctx, `DELETE FROM flight_records WHERE expires_at_ms <= ?`, nowMs); err != nil {
		return err
	}

	// Ring capacity eviction (64 MiB active ciphertext ceiling).
	if maxCiphertextBytes > 0 {
		var totalBytes int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(ciphertext_bytes), 0) FROM flight_records`).Scan(&totalBytes); err != nil {
			return err
		}
		if totalBytes > maxCiphertextBytes {
			excess := totalBytes - maxCiphertextBytes
			rows, err := tx.QueryContext(ctx, `SELECT seq, ciphertext_bytes FROM flight_records ORDER BY seq ASC`)
			if err != nil {
				return err
			}
			var (
				cutoffSeq int64
				reclaimed int64
			)
			for rows.Next() {
				var seq, sz int64
				if err := rows.Scan(&seq, &sz); err != nil {
					rows.Close()
					return err
				}
				cutoffSeq = seq
				reclaimed += sz
				if reclaimed >= excess {
					break
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()

			if cutoffSeq > 0 {
				if _, err := tx.ExecContext(ctx, `DELETE FROM flight_records WHERE seq <= ?`, cutoffSeq); err != nil {
					return err
				}
			}
		}
	}

	return tx.Commit()
}

func (p *SQLPersistence) ListRecords(ctx context.Context, limit int) ([]StoredRecord, error) {
	query := `
		SELECT seq, request_id, virtual_key_id, dek_generation, created_at_ms,
		       expires_at_ms, payload_truncated, ciphertext_bytes, ciphertext
		FROM flight_records
		ORDER BY seq ASC
	`
	var (
		rows *sql.Rows
		err  error
	)
	if limit > 0 {
		rows, err = p.db.QueryContext(ctx, query+` LIMIT ?`, limit)
	} else {
		rows, err = p.db.QueryContext(ctx, query)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []StoredRecord
	for rows.Next() {
		var (
			rec   StoredRecord
			gen   int64
			trunc int
			rawCT []byte
		)
		if err := rows.Scan(
			&rec.Seq,
			&rec.RequestID,
			&rec.VirtualKeyID,
			&gen,
			&rec.CreatedAtMs,
			&rec.ExpiresAtMs,
			&trunc,
			&rec.CiphertextBytes,
			&rawCT,
		); err != nil {
			return nil, err
		}
		rec.DEKGeneration = uint64(gen)
		rec.PayloadTruncated = trunc != 0
		rec.Ciphertext = append([]byte(nil), rawCT...)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *SQLPersistence) CompleteShredTx(ctx context.Context, upToGen uint64, nowMs int64) (int64, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `DELETE FROM flight_records WHERE dek_generation <= ?`, int64(upToGen))
	if err != nil {
		return 0, err
	}
	deleted, _ := res.RowsAffected()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO flight_recorder_meta (singleton_id, status, target_dek_gen, updated_at_ms)
		VALUES (1, 'active_clean', ?, ?)
		ON CONFLICT(singleton_id) DO UPDATE SET
			status = 'active_clean',
			target_dek_gen = excluded.target_dek_gen,
			updated_at_ms = excluded.updated_at_ms
	`, int64(upToGen), nowMs); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}

	// Best-effort non-blocking SQLite passive WAL checkpoint; never truncate DB/WAL files directly.
	_, _ = p.db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
	return deleted, nil
}

var _ RecordPersistence = (*SQLPersistence)(nil)
