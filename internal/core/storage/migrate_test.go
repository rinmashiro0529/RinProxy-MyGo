package storage

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

//go:embed testdata/schema_v1.sql
var originalSchema string

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func v1Fixture(t *testing.T) (string, *sql.DB) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "v1 user's chat")
	requireOK(t, os.Mkdir(root, 0700))
	db, err := sql.Open("sqlite", filepath.Join(root, "chat.db"))
	requireOK(t, err)
	_, err = db.Exec(originalSchema + `INSERT INTO conversations VALUES('x','title needle',0,'','rules','m','high',0,4,11,20,'needle',2,17,'completed');
 INSERT INTO messages VALUES('q','x',0,'user','question','expanded','','','completed','','','','','[]',NULL,0,0,0,0,13,13);
 INSERT INTO messages VALUES('a','x',1,'assistant','body needle','','thought','m','completed','','','ok','query','[]','q',1,2,3,4,17,19);
 INSERT INTO attempts VALUES('at','a',0,'openAI','m','high','low',0,'completed','',0,0,'1','2','3','18446744073709551615','5','6',17,19);
 UPDATE revision_clock SET value=4;`)
	requireOK(t, err)
	return root, db
}

func snapshotRows(t *testing.T, db *sql.DB, query string) [][]any {
	t.Helper()
	rows, e := db.Query(query)
	requireOK(t, e)
	defer rows.Close()
	cols, e := rows.Columns()
	requireOK(t, e)
	var out [][]any
	for rows.Next() {
		v := make([]any, len(cols))
		ptr := make([]any, len(v))
		for i := range v {
			ptr[i] = &v[i]
		}
		requireOK(t, rows.Scan(ptr...))
		out = append(out, v)
	}
	requireOK(t, rows.Err())
	return out
}
func migrationQueries(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var qs []string
	for _, table := range []string{"conversations", "messages", "attempts", "revision_clock"} {
		var fields string
		requireOK(t, db.QueryRow(`SELECT group_concat(name,',') FROM pragma_table_info(?)`, table).Scan(&fields))
		qs = append(qs, "SELECT "+fields+" FROM "+table+" ORDER BY id")
	}
	return append(qs, `SELECT rowid,title FROM title_fts WHERE title_fts MATCH 'needle' ORDER BY rowid`, `SELECT rowid,display_text FROM body_fts WHERE body_fts MATCH 'needle' ORDER BY rowid`)
}

// Replay historical DDL so each test starts with the original table layout.
func historicalFixture(t *testing.T, version int) (string, *sql.DB) {
	t.Helper()
	root, db := v1Fixture(t)
	tx, err := db.Begin()
	requireOK(t, err)
	if version >= 2 {
		requireOK(t, migrateV1ToV2(tx))
	}
	if version >= 3 {
		requireOK(t, migrateV2ToV3(tx))
		_, err = tx.Exec(`INSERT INTO websearch_config VALUES(1,1,'agent',4,'["brave"]','[]',42)`)
		requireOK(t, err)
	}
	if version >= 4 {
		requireOK(t, migrateV3ToV4(tx))
	}
	_, err = tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", version))
	requireOK(t, err)
	requireOK(t, tx.Commit())
	return root, db
}

func TestHistoricalMigrationToV4(t *testing.T) {
	for _, version := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			root, db := historicalFixture(t, version)
			qs := migrationQueries(t, db)
			if version == 3 {
				qs = append(qs, "SELECT * FROM websearch_config")
			}
			var expected [][][]any
			for _, q := range qs {
				expected = append(expected, snapshotRows(t, db, q))
			}
			requireOK(t, db.Close())
			s, e := Open(t.Context(), root, Options{})
			requireOK(t, e)
			requireOK(t, s.CheckSearch(t.Context(), false))
			requireOK(t, s.Close())
			backups, e := filepath.Glob(filepath.Join(root, "chat.db.v*-backup-*.db"))
			requireOK(t, e)
			if len(backups) != 1 {
				t.Fatal(backups)
			}
			matched, e := filepath.Match(fmt.Sprintf("chat.db.v%d-backup-????????T??????Z.db", version), filepath.Base(backups[0]))
			requireOK(t, e)
			if !matched {
				t.Fatal(backups)
			}
			for _, f := range []struct {
				name    string
				version int
			}{{backups[0], version}, {filepath.Join(root, "chat.db"), 5}} {
				db, e := sql.Open("sqlite", f.name)
				requireOK(t, e)
				var v int
				requireOK(t, db.QueryRow("PRAGMA user_version").Scan(&v))
				if v != f.version {
					t.Fatal(f, v)
				}
				for i, q := range qs {
					if got := snapshotRows(t, db, q); !reflect.DeepEqual(expected[i], got) {
						t.Fatal(q, got, expected[i])
					}
				}
				if v == 5 {
					if got := snapshotRows(t, db, "SELECT duration_ns,ttft_ns FROM attempts"); !reflect.DeepEqual(got, [][]any{{nil, nil}}) {
						t.Fatal("historical timing was backfilled", got)
					}
					var pin, index int
					var folder sql.NullString
					requireOK(t, db.QueryRow("SELECT pinned_at,folder_id,version_index FROM conversations,messages LIMIT 1").Scan(&pin, &folder, &index))
					if pin != 0 || folder.Valid || index != 1 {
						t.Fatal(pin, folder, index)
					}
					var leaf, qParent, aParent string
					requireOK(t, db.QueryRow("SELECT active_leaf_message_id FROM conversations WHERE id='x'").Scan(&leaf))
					requireOK(t, db.QueryRow("SELECT coalesce(parent_id,'') FROM messages WHERE id='q'").Scan(&qParent))
					requireOK(t, db.QueryRow("SELECT coalesce(parent_id,'') FROM messages WHERE id='a'").Scan(&aParent))
					if leaf != "a" || qParent != "" || aParent != "q" {
						t.Fatal(leaf, qParent, aParent)
					}
				}
				requireOK(t, db.Close())
			}
		})
	}
}
func TestNewV4(t *testing.T) {
	root := t.TempDir()
	s, err := Open(t.Context(), root, Options{})
	requireOK(t, err)
	defer s.Close()
	for _, table := range []string{"websearch_config", "attempts", "control_nodes", "control_virtual_keys", "control_routing_rules", "control_desired_changes", "control_migration_journal"} {
		var version, strict int
		requireOK(t, s.conn.QueryRowContext(t.Context(), `SELECT user_version,strict FROM pragma_user_version,pragma_table_list WHERE name=?`, table).Scan(&version, &strict))
		if version != 5 || strict != 1 {
			t.Fatal(table, version, strict)
		}
	}
	localNode, err := s.GetControlNode(t.Context(), "local")
	requireOK(t, err)
	if localNode.NodeID != "local" || localNode.Kind != "local" {
		t.Fatal(localNode)
	}
	_, err = s.Create(t.Context(), Conversation{ID: "c"}, Entry{Message: Message{ID: "a", Role: "assistant", Progress: Progress{State: "completed", Attempts: []Attempt{{ID: "at", State: "completed"}}}}})
	requireOK(t, err)
	for _, tc := range []struct {
		duration, ttft any
		valid          bool
	}{
		{nil, nil, true}, {-1, nil, false}, {nil, 0, false}, {5, -1, false}, {5, 6, false},
		{0, 0, true}, {5, 0, true}, {5, 5, true}, {5, nil, true},
	} {
		_, err := s.conn.ExecContext(t.Context(), "UPDATE attempts SET duration_ns=?,ttft_ns=? WHERE id='at'", tc.duration, tc.ttft)
		if tc.valid && err != nil || !tc.valid && !errors.Is(constraint(err), ErrInvalid) {
			t.Fatalf("duration=%v ttft=%v: %v", tc.duration, tc.ttft, err)
		}
	}
	for _, table := range []string{"messages", "reply_versions"} {
		var steps, tokens string
		requireOK(t, s.conn.QueryRowContext(t.Context(), `SELECT max(CASE WHEN name='tool_steps_json' THEN dflt_value END),max(CASE WHEN name='last_input_tokens' THEN dflt_value END) FROM pragma_table_info(?)`, table).Scan(&steps, &tokens))
		if steps != "'[]'" || tokens != "''" {
			t.Fatal(table, steps, tokens)
		}
	}
}

// Generate a real historical layout from the frozen v1 schema and v2 migration,
// not a current DB with its user_version changed. The archived-only blob must
// survive Open's GC, and neither archived text nor DDL may perturb active FTS.
func TestMigrateV2LibraryToV4(t *testing.T) {
	for _, name := range []string{"no settings", "empty provider", "legacy provider"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			root, db := v1Fixture(t)
			tx, err := db.Begin()
			requireOK(t, err)
			requireOK(t, migrateV1ToV2(tx))
			requireOK(t, tx.Commit())
			_, err = db.Exec(`PRAGMA user_version=2; UPDATE messages SET version_index=2 WHERE id='a'; INSERT INTO reply_versions(id,conversation_id,reply_to_message_id,version_index,server_identifier,display_text,expanded_prompt,reasoning,model_id,state,resolution,failure_kind,search_status,search_query,search_sources_json,omitted_turns,omitted_messages,omitted_characters,omitted_images,attempts_json,created_at,updated_at) VALUES('arch','x','q',1,'','archivedword','','','old','completed','','','ok','old query','[{"title":"old","url":"u","snippet":"s"}]',0,0,0,0,'[]',15,16)`)
			requireOK(t, err)
			provider := ""
			if name == "legacy provider" {
				provider = "serpAPI"
			}
			if name != "no settings" {
				_, err = db.Exec("INSERT INTO settings VALUES(1,'rules',1,?)", provider)
				requireOK(t, err)
			}
			data := []byte("archived blob")
			hash := fmt.Sprintf("%x", sha256.Sum256(data))
			requireOK(t, os.Mkdir(filepath.Join(root, "attachments"), 0700))
			requireOK(t, os.WriteFile(filepath.Join(root, "attachments", hash), data, 0600))
			_, err = db.Exec("INSERT INTO attachments VALUES(?,'text/plain',?,10)", hash, len(data))
			requireOK(t, err)
			_, err = db.Exec("INSERT INTO reply_version_attachments VALUES('arch',0,?)", hash)
			requireOK(t, err)
			qs := append(migrationQueries(t, db), "SELECT * FROM settings", "SELECT sql,rootpage FROM sqlite_schema WHERE name='settings'", "SELECT * FROM reply_version_attachments")
			var before [][][]any
			for _, q := range qs {
				before = append(before, snapshotRows(t, db, q))
			}
			requireOK(t, db.Close())
			s, err := Open(ctx, root, Options{})
			requireOK(t, err)
			defer s.Close()
			requireOK(t, s.CheckSearch(ctx, false))
			ids, err := s.SearchConversations(ctx, "archivedword")
			requireOK(t, err)
			if len(ids) != 0 {
				t.Fatal(ids)
			}
			r, err := s.ReadReplyVersion(ctx, "x", "arch")
			requireOK(t, err)
			if r.DisplayText != "archivedword" || r.SearchQuery != "old query" || len(r.ToolSteps) != 0 || r.LastInputTokens != "" || len(r.Attachments) != 1 || r.Attachments[0].SHA256 != hash || len(r.SearchSources) != 1 || r.SearchSources[0].Title != "old" {
				t.Fatal(r)
			}
			blob, err := s.ReadAttachment(ctx, hash)
			requireOK(t, err)
			if !bytes.Equal(blob, data) {
				t.Fatal("archived blob changed")
			}
			cfg, ok, err := s.ReadWebSearchConfig(ctx)
			requireOK(t, err)
			if ok != (provider != "") || cfg.Mode != "quick" || cfg.MaxRounds != 6 || len(cfg.FetchChain) != 0 || (ok && (cfg.Revision != 1 || cfg.UpdatedAt <= 0 || !reflect.DeepEqual(cfg.SearchChain, []string{provider}))) {
				t.Fatal(cfg, ok)
			}
			l, err := s.ReadLibrary(ctx)
			requireOK(t, err)
			if (l.Settings == nil) != (name == "no settings") {
				t.Fatal(l)
			}
			requireOK(t, s.Close())
			files, err := filepath.Glob(filepath.Join(root, "chat.db.v*-backup-*.db"))
			requireOK(t, err)
			if len(files) != 1 || !strings.Contains(filepath.Base(files[0]), ".v2-backup-") {
				t.Fatal(files)
			}
			backup, err := sql.Open("sqlite", files[0])
			requireOK(t, err)
			defer backup.Close()
			var v int
			requireOK(t, backup.QueryRow("PRAGMA user_version").Scan(&v))
			if v != 2 {
				t.Fatal(v)
			}
			for i, q := range qs {
				if strings.Contains(q, "rootpage") {
					continue
				}
				if !reflect.DeepEqual(snapshotRows(t, backup, q), before[i]) {
					t.Fatal("backup changed", q)
				}
			}
			db, err = sql.Open("sqlite", filepath.Join(root, "chat.db"))
			requireOK(t, err)
			defer db.Close()
			requireOK(t, db.QueryRow("PRAGMA user_version").Scan(&v))
			if v != 5 {
				t.Fatal(v)
			}
			// Settings table row and schema/rootpage remain untouched in-place; reply_versions
			// and reply_version_attachments were losslessly absorbed into messages/message_attachments.
			for _, idx := range []int{len(qs) - 3, len(qs) - 2} {
				if !reflect.DeepEqual(snapshotRows(t, db, qs[idx]), before[idx]) {
					t.Fatal("settings changed", qs[idx])
				}
			}
			var rvLeft, rvaLeft, archMsgCount, archAttCount int
			requireOK(t, db.QueryRow("SELECT (SELECT count(*) FROM reply_versions),(SELECT count(*) FROM reply_version_attachments),(SELECT count(*) FROM messages WHERE id='arch' AND parent_id='q'),(SELECT count(*) FROM message_attachments WHERE message_id='arch' AND sha256=?)", hash).Scan(&rvLeft, &rvaLeft, &archMsgCount, &archAttCount))
			if rvLeft != 0 || rvaLeft != 0 || archMsgCount != 1 || archAttCount != 1 {
				t.Fatal(rvLeft, rvaLeft, archMsgCount, archAttCount)
			}
		})
	}
}

func TestV4MigrationFailureRollsBackAllSteps(t *testing.T) {
	for _, v := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(v), func(t *testing.T) {
			root, db := historicalFixture(t, v)
			_, err := db.Exec("ALTER TABLE attempts ADD COLUMN ttft_ns INTEGER")
			requireOK(t, err)
			qs := append(migrationQueries(t, db), "SELECT type,name,sql FROM sqlite_schema ORDER BY name", "PRAGMA user_version")
			var want [][][]any
			for _, q := range qs {
				want = append(want, snapshotRows(t, db, q))
			}
			requireOK(t, db.Close())
			_, err = Open(t.Context(), root, Options{})
			if err == nil || !strings.Contains(err.Error(), "ttft_ns") {
				t.Fatal(err)
			}
			db, err = sql.Open("sqlite", filepath.Join(root, "chat.db"))
			requireOK(t, err)
			defer db.Close()
			for i, q := range qs {
				if !reflect.DeepEqual(snapshotRows(t, db, q), want[i]) {
					t.Fatal("partial migration", q)
				}
			}
		})
	}
}

func TestFutureV5ReadOnlyRejection(t *testing.T) {
	root, db := v1Fixture(t)
	_, err := db.Exec("PRAGMA user_version=6")
	requireOK(t, err)
	requireOK(t, db.Close())
	path := filepath.Join(root, "chat.db")
	before, err := os.ReadFile(path)
	requireOK(t, err)
	_, err = Open(t.Context(), root, Options{})
	if !errors.Is(err, ErrSchemaVersion) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	requireOK(t, err)
	files, err := os.ReadDir(root)
	requireOK(t, err)
	if !bytes.Equal(before, after) || len(files) != 1 {
		t.Fatal("future store modified", files)
	}
}

func TestMigrateRollbackOnFailure(t *testing.T) {
	root, db := v1Fixture(t)
	_, err := db.Exec(`CREATE INDEX reply_versions_by_turn ON conversations(title)`)
	requireOK(t, err)
	qs := append(migrationQueries(t, db), `SELECT type,name,sql FROM sqlite_schema ORDER BY name`)
	var before [][][]any
	for _, q := range qs {
		before = append(before, snapshotRows(t, db, q))
	}
	requireOK(t, db.Close())
	_, err = Open(t.Context(), root, Options{})
	if err == nil || !strings.Contains(err.Error(), "reply_versions_by_turn") {
		t.Fatal("did not reach injected DDL collision", err)
	}
	db, err = sql.Open("sqlite", filepath.Join(root, "chat.db"))
	requireOK(t, err)
	defer db.Close()
	var v int
	requireOK(t, db.QueryRow("PRAGMA user_version").Scan(&v))
	if v != 1 {
		t.Fatal(v)
	}
	for i, q := range qs {
		if got := snapshotRows(t, db, q); !reflect.DeepEqual(got, before[i]) {
			t.Fatal("partial migration", q, got)
		}
	}
}
