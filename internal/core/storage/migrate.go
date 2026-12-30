package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

//go:embed v2_tables.sql
var v2Tables string

//go:embed v3_tables.sql
var v3Tables string

const schemaVersion = 5

var migrations = []func(*sql.Tx) error{migrateV1ToV2, migrateV2ToV3, migrateV3ToV4}

func migrateV3ToV4(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE attempts ADD COLUMN duration_ns INTEGER CHECK(duration_ns IS NULL OR duration_ns>=0);
 ALTER TABLE attempts ADD COLUMN ttft_ns INTEGER CHECK(ttft_ns IS NULL OR (duration_ns IS NOT NULL AND ttft_ns>=0 AND ttft_ns<=duration_ns));`)
	return err
}

func migrateV2ToV3(tx *sql.Tx) error {
	_, err := tx.Exec(v3Tables+`
 ALTER TABLE messages ADD COLUMN tool_steps_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tool_steps_json));
 ALTER TABLE messages ADD COLUMN last_input_tokens TEXT NOT NULL DEFAULT '';
 ALTER TABLE reply_versions ADD COLUMN tool_steps_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tool_steps_json));
 ALTER TABLE reply_versions ADD COLUMN last_input_tokens TEXT NOT NULL DEFAULT '';
 INSERT INTO websearch_config(id,revision,mode,max_rounds,search_chain_json,fetch_chain_json,updated_at)
 SELECT 1,1,'quick',6,json_array(search_provider),'[]',? FROM settings WHERE search_provider<>'';`, now())
	return err
}

func migrateV1ToV2(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE conversations ADD COLUMN pinned_at INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE conversations ADD COLUMN folder_id TEXT;
 ALTER TABLE messages ADD COLUMN version_index INTEGER NOT NULL DEFAULT 1 CHECK(version_index>0);` + v2Tables)
	return err
}

func (s *ChatStore) migrate(ctx context.Context, path string, version int) error {
	var verifiedBackup string
	existing, err := filepath.Glob(fmt.Sprintf("%s.v%d-backup-*.db", path, version))
	if err != nil {
		return err
	}
	for _, candidate := range existing {
		if verifiedBackup == "" && verifyBackupQuickCheck(ctx, candidate, version) == nil {
			verifiedBackup = candidate
			continue
		}
		if err := os.Remove(candidate); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if verifiedBackup == "" {
		verifiedBackup = fmt.Sprintf("%s.v%d-backup-%s.db", path, version, time.Now().UTC().Format("20060102T150405Z"))
		if _, err := s.conn.ExecContext(ctx, "VACUUM INTO ?", verifiedBackup); err != nil {
			return err
		}
		if err := verifyBackupQuickCheck(ctx, verifiedBackup, version); err != nil {
			return err
		}
	}
	s.hit(AfterMigrationBackup)
	return s.transaction(ctx, func(tx *sql.Tx) error {
		for v := version; v < schemaVersion; v++ {
			if v == 4 {
				if err := s.migrateV4ToV5(ctx, tx); err != nil {
					return err
				}
			} else {
				if err := migrations[v-1](tx); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", v+1)); err != nil {
				return err
			}
		}
		return nil
	})
}
