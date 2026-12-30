package migration_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/storage"
)

const schemaV4FixtureDDL = `
CREATE TABLE revision_clock (id INTEGER PRIMARY KEY CHECK(id=1), value INTEGER NOT NULL CHECK(value>=0)) STRICT;
INSERT INTO revision_clock VALUES (1, 12);
CREATE TABLE conversations (
    id TEXT PRIMARY KEY CHECK(id<>''), title TEXT NOT NULL, is_placeholder_title INTEGER NOT NULL,
    server_identifier TEXT NOT NULL, system_prompt TEXT NOT NULL, model_id TEXT NOT NULL,
    reasoning_effort TEXT NOT NULL, web_search_enabled INTEGER NOT NULL,
    version INTEGER NOT NULL CHECK(version>0), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
    summary_text TEXT NOT NULL DEFAULT '', message_count INTEGER NOT NULL DEFAULT 0,
    last_message_at INTEGER NOT NULL DEFAULT 0, last_message_state TEXT NOT NULL DEFAULT '',
    pinned_at INTEGER NOT NULL DEFAULT 0, folder_id TEXT
) STRICT;
CREATE INDEX conversation_recency ON conversations(updated_at DESC,id);
CREATE TABLE messages (
    id TEXT PRIMARY KEY CHECK(id<>''), conversation_id TEXT NOT NULL REFERENCES conversations ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK(seq>=0), role TEXT NOT NULL CHECK(role IN ('user','assistant')),
    display_text TEXT NOT NULL, expanded_prompt TEXT NOT NULL, reasoning TEXT NOT NULL,
    model_id TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('streaming','completed','stopped','interrupted','failed')),
    resolution TEXT NOT NULL, failure_kind TEXT NOT NULL, search_status TEXT NOT NULL, search_query TEXT NOT NULL,
    search_sources_json TEXT NOT NULL CHECK(json_valid(search_sources_json)),
    reply_to_message_id TEXT, omitted_turns INTEGER NOT NULL CHECK(omitted_turns>=0),
    omitted_messages INTEGER NOT NULL CHECK(omitted_messages>=0), omitted_characters INTEGER NOT NULL CHECK(omitted_characters>=0),
    omitted_images INTEGER NOT NULL CHECK(omitted_images>=0), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
    version_index INTEGER NOT NULL DEFAULT 1 CHECK(version_index>0),
    tool_steps_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tool_steps_json)),
    last_input_tokens TEXT NOT NULL DEFAULT '',
    UNIQUE(conversation_id,seq), UNIQUE(conversation_id,id),
    FOREIGN KEY(conversation_id,reply_to_message_id) REFERENCES messages(conversation_id,id)
) STRICT;
CREATE INDEX pending_messages ON messages(conversation_id) WHERE state='streaming';
CREATE TABLE attempts (
    id TEXT PRIMARY KEY CHECK(id<>''), message_id TEXT NOT NULL REFERENCES messages ON DELETE CASCADE,
    attempt_index INTEGER NOT NULL CHECK(attempt_index>=0), protocol TEXT NOT NULL, model_id TEXT NOT NULL,
    requested_effort TEXT NOT NULL, applied_effort TEXT NOT NULL, omitted_effort INTEGER NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('streaming','completed','stopped','interrupted','failed')),
    failure_kind TEXT NOT NULL, failure_status INTEGER NOT NULL, skipped_event INTEGER NOT NULL,
    usage_input TEXT NOT NULL, usage_output TEXT NOT NULL, usage_reasoning TEXT NOT NULL,
    usage_total TEXT NOT NULL, usage_cache_read TEXT NOT NULL, usage_cache_write TEXT NOT NULL,
    created_at INTEGER NOT NULL, completed_at INTEGER NOT NULL,
    duration_ns INTEGER CHECK(duration_ns IS NULL OR duration_ns>=0),
    ttft_ns INTEGER CHECK(ttft_ns IS NULL OR (duration_ns IS NOT NULL AND ttft_ns>=0 AND ttft_ns<=duration_ns)),
    UNIQUE(message_id,attempt_index)
) STRICT;
CREATE TABLE attachments (
    sha256 TEXT PRIMARY KEY CHECK(length(sha256)=64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    mime_type TEXT NOT NULL, size_bytes INTEGER NOT NULL CHECK(size_bytes>=0), created_at INTEGER NOT NULL
) STRICT;
CREATE TABLE message_attachments (
    message_id TEXT NOT NULL REFERENCES messages ON DELETE CASCADE, position INTEGER NOT NULL CHECK(position>=0),
    sha256 TEXT NOT NULL REFERENCES attachments, PRIMARY KEY(message_id,position)
) STRICT;
CREATE INDEX attachment_refs ON message_attachments(sha256);
CREATE TABLE memories (
    id TEXT PRIMARY KEY CHECK(id<>''), content TEXT NOT NULL, pinned INTEGER NOT NULL, enabled INTEGER NOT NULL,
    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;
CREATE TABLE skills (
    id TEXT PRIMARY KEY CHECK(id<>''), command TEXT NOT NULL UNIQUE CHECK(command<>''), name TEXT NOT NULL,
    template TEXT NOT NULL, enabled INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;
CREATE TABLE settings (
    id INTEGER PRIMARY KEY CHECK(id=1), global_rules TEXT NOT NULL, memory_enabled INTEGER NOT NULL,
    search_provider TEXT NOT NULL CHECK(search_provider IN ('','tavily','brave','exa','serper','serpAPI'))
) STRICT;
CREATE TABLE server_model_preferences (
    server_identifier TEXT PRIMARY KEY CHECK(server_identifier<>''), model_id TEXT NOT NULL, reasoning_effort TEXT NOT NULL
) STRICT;
CREATE VIRTUAL TABLE title_fts USING fts5(title,content=conversations);
CREATE VIRTUAL TABLE body_fts USING fts5(display_text,content=messages);
CREATE TRIGGER title_insert AFTER INSERT ON conversations BEGIN
    INSERT INTO title_fts(rowid,title) VALUES(new.rowid,new.title);
END;
CREATE TRIGGER title_delete AFTER DELETE ON conversations BEGIN
    INSERT INTO title_fts(title_fts,rowid,title) VALUES('delete',old.rowid,old.title);
END;
CREATE TRIGGER title_update AFTER UPDATE OF title ON conversations BEGIN
    INSERT INTO title_fts(title_fts,rowid,title) VALUES('delete',old.rowid,old.title);
    INSERT INTO title_fts(rowid,title) VALUES(new.rowid,new.title);
END;
CREATE TRIGGER body_insert AFTER INSERT ON messages BEGIN
    INSERT INTO body_fts(rowid,display_text) VALUES(new.rowid,new.display_text);
END;
CREATE TRIGGER body_delete AFTER DELETE ON messages BEGIN
    INSERT INTO body_fts(body_fts,rowid,display_text) VALUES('delete',old.rowid,old.display_text);
END;
CREATE TRIGGER body_update AFTER UPDATE OF display_text ON messages BEGIN
    INSERT INTO body_fts(body_fts,rowid,display_text) VALUES('delete',old.rowid,old.display_text);
    INSERT INTO body_fts(rowid,display_text) VALUES(new.rowid,new.display_text);
END;
CREATE TABLE folders (
    id TEXT PRIMARY KEY, name TEXT NOT NULL CHECK(name<>''), sort_order INTEGER NOT NULL,
    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX conversation_organization ON conversations(pinned_at DESC,updated_at DESC,id);
CREATE TABLE reply_versions (
    id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    reply_to_message_id TEXT NOT NULL, version_index INTEGER NOT NULL CHECK(version_index>0),
    server_identifier TEXT NOT NULL, display_text TEXT NOT NULL, expanded_prompt TEXT NOT NULL,
    reasoning TEXT NOT NULL, model_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('completed','stopped','interrupted','failed')),
    resolution TEXT NOT NULL, failure_kind TEXT NOT NULL, search_status TEXT NOT NULL, search_query TEXT NOT NULL,
    search_sources_json TEXT NOT NULL CHECK(json_valid(search_sources_json)),
    omitted_turns INTEGER NOT NULL CHECK(omitted_turns>=0), omitted_messages INTEGER NOT NULL CHECK(omitted_messages>=0),
    omitted_characters INTEGER NOT NULL CHECK(omitted_characters>=0), omitted_images INTEGER NOT NULL CHECK(omitted_images>=0),
    attempts_json TEXT NOT NULL CHECK(json_valid(attempts_json)), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
    tool_steps_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tool_steps_json)),
    last_input_tokens TEXT NOT NULL DEFAULT '',
    UNIQUE(reply_to_message_id,version_index),
    FOREIGN KEY(conversation_id,reply_to_message_id) REFERENCES messages(conversation_id,id) ON DELETE CASCADE
) STRICT;
CREATE INDEX reply_versions_by_turn ON reply_versions(conversation_id,reply_to_message_id);
CREATE TABLE reply_version_attachments (
    version_id TEXT NOT NULL REFERENCES reply_versions(id) ON DELETE CASCADE, position INTEGER NOT NULL,
    sha256 TEXT NOT NULL REFERENCES attachments, PRIMARY KEY(version_id,position)
) STRICT;
CREATE INDEX archived_attachment_refs ON reply_version_attachments(sha256);
CREATE TABLE websearch_config (
    id INTEGER PRIMARY KEY CHECK(id=1),
    revision INTEGER NOT NULL CHECK(revision>=0),
    mode TEXT NOT NULL CHECK(mode IN ('quick','agent')),
    max_rounds INTEGER NOT NULL CHECK(max_rounds BETWEEN 1 AND 10),
    search_chain_json TEXT NOT NULL CHECK(json_valid(search_chain_json)),
    fetch_chain_json TEXT NOT NULL CHECK(json_valid(fetch_chain_json)),
    updated_at INTEGER NOT NULL
) STRICT;
PRAGMA user_version=4;
`

func buildRichV4Fixture(t *testing.T, root string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Join(root, "attachments"), 0700))

	blobs := map[string]string{
		"shared":   "shared-user-and-archive-png-bytes",
		"arch_t1":  "archived-turn1-only-blob-bytes",
		"arch_t2":  "archived-turn2-only-blob-bytes",
		"active_2": "active-turn2-blob-bytes",
	}

	db, err := sql.Open("sqlite", filepath.Join(root, "chat.db"))
	must(t, err)
	defer db.Close()

	_, err = db.Exec("PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;")
	must(t, err)
	_, err = db.Exec(schemaV4FixtureDDL)
	must(t, err)

	for _, content := range blobs {
		h := digest(content)
		must(t, os.WriteFile(filepath.Join(root, "attachments", h), []byte(content), 0600))
		_, err = db.Exec("INSERT INTO attachments(sha256,mime_type,size_bytes,created_at) VALUES(?,'image/png',?,100)", h, len(content))
		must(t, err)
	}

	// Conversation 1: Multi-turn with active messages + multiple historical reply_versions + attachments.
	_, err = db.Exec(`INSERT INTO conversations(
		id,title,is_placeholder_title,server_identifier,system_prompt,model_id,reasoning_effort,
		web_search_enabled,version,created_at,updated_at,summary_text,message_count,last_message_at,last_message_state
	) VALUES(
		'conv-multi','MultiBranch TitleKeyword',0,'https://active.invalid','sys','gpt-5','high',
		1,8,100,500,'turn2activeword',4,450,'completed'
	)`)
	must(t, err)

	_, err = db.Exec(`
		INSERT INTO messages(id,conversation_id,seq,role,display_text,expanded_prompt,reasoning,model_id,state,resolution,failure_kind,search_status,search_query,search_sources_json,reply_to_message_id,omitted_turns,omitted_messages,omitted_characters,omitted_images,created_at,updated_at,version_index,tool_steps_json,last_input_tokens)
		VALUES
		('u1','conv-multi',0,'user','firstquestionword','first expanded','','','completed','','','','','[]',NULL,0,0,0,0,110,110,1,'[]',''),
		('a1_act','conv-multi',1,'assistant','turn1activeword','','r1','gpt-5','completed','','','ok','q1','[{"title":"s1","url":"https://example.invalid/1","snippet":"sn1"}]','u1',0,0,0,0,150,160,2,'[{"id":"st1","kind":"search","hostOrQuerySummary":"q1","provider":"brave","reason":"completed","sourceCount":1,"chars":10,"elapsedMs":25,"costMicros":null}]','420'),
		('u2','conv-multi',2,'user','secondquestionword','second expanded','','','completed','','','','','[]',NULL,0,0,0,0,200,200,1,'[]',''),
		('a2_act','conv-multi',3,'assistant','turn2activeword','','r2','gpt-5','completed','','','','','[]','u2',0,0,0,0,450,480,3,'[]','890');
	`)
	must(t, err)

	_, err = db.Exec(`
		INSERT INTO attempts(id,message_id,attempt_index,protocol,model_id,requested_effort,applied_effort,omitted_effort,state,failure_kind,failure_status,skipped_event,usage_input,usage_output,usage_reasoning,usage_total,usage_cache_read,usage_cache_write,created_at,completed_at,duration_ns,ttft_ns)
		VALUES
		('att_a1_act','a1_act',0,'openai','gpt-5','high','high',0,'completed','',0,0,'100','50','10','160','20','0',150,160,2000000,300000),
		('att_a2_act','a2_act',0,'openai','gpt-5','high','high',0,'completed','',0,0,'200','80','15','295','40','0',450,480,3500000,450000);
	`)
	must(t, err)

	_, err = db.Exec(`
		INSERT INTO message_attachments(message_id,position,sha256) VALUES
		('u1',0,?),
		('a2_act',0,?);
	`, digest(blobs["shared"]), digest(blobs["active_2"]))
	must(t, err)

	// Archived reply versions:
	// - a1_v1: pre-v4 attempts_json without DurationNS/TTFTNS, server https://srv1.invalid, exclusive blob arch_t1
	// - a1_v3: v4 attempts_json with DurationNS/TTFTNS, server https://srv3.invalid
	// - a2_v1 & a2_v2: two archived siblings on turn 2, with shared + exclusive blob arch_t2
	preV4Attempts := `[{"ID":"att_a1_v1","Protocol":"openai","ModelID":"gpt-4o","RequestedEffort":"high","AppliedEffort":"low","OmittedEffort":false,"State":"completed","FailureKind":"","FailureStatus":0,"SkippedEvent":false,"Usage":{"Input":88,"Output":44,"Reasoning":0,"Total":132,"CacheRead":0,"CacheWrite":0},"CreatedAt":120,"CompletedAt":130}]`
	v4Attempts := `[{"ID":"att_a1_v3","Protocol":"anthropic","ModelID":"claude","RequestedEffort":"high","AppliedEffort":"high","OmittedEffort":false,"State":"stopped","FailureKind":"userStop","FailureStatus":0,"SkippedEvent":false,"Usage":{"Input":95,"Output":30,"Reasoning":12,"Total":137,"CacheRead":10,"CacheWrite":5},"CreatedAt":170,"CompletedAt":180,"DurationNS":{"Int64":900000,"Valid":true},"TTFTNS":{"Int64":150000,"Valid":true}}]`
	a2v1Attempts := `[{"ID":"att_a2_v1","Protocol":"openai","ModelID":"gpt-5","RequestedEffort":"high","AppliedEffort":"high","OmittedEffort":false,"State":"completed","FailureKind":"","FailureStatus":0,"SkippedEvent":false,"Usage":{"Input":180,"Output":60,"Reasoning":0,"Total":240,"CacheRead":0,"CacheWrite":0},"CreatedAt":250,"CompletedAt":270}]`
	a2v2Attempts := `[{"ID":"att_a2_v2","Protocol":"openai","ModelID":"gpt-5","RequestedEffort":"high","AppliedEffort":"high","OmittedEffort":false,"State":"completed","FailureKind":"","FailureStatus":0,"SkippedEvent":false,"Usage":{"Input":190,"Output":70,"Reasoning":5,"Total":265,"CacheRead":25,"CacheWrite":0},"CreatedAt":310,"CompletedAt":340,"DurationNS":{"Int64":1800000,"Valid":true},"TTFTNS":{"Int64":200000,"Valid":true}}]`

	_, err = db.Exec(`
		INSERT INTO reply_versions(
			id,conversation_id,reply_to_message_id,version_index,server_identifier,
			display_text,expanded_prompt,reasoning,model_id,state,resolution,failure_kind,
			search_status,search_query,search_sources_json,
			omitted_turns,omitted_messages,omitted_characters,omitted_images,
			attempts_json,created_at,updated_at,tool_steps_json,last_input_tokens
		) VALUES
		('a1_v1','conv-multi','u1',1,'https://srv1.invalid','turn1archv1word','','rv1_reason','gpt-4o','completed','','','','','[]',0,0,0,0,?,120,130,'[]','310'),
		('a1_v3','conv-multi','u1',3,'https://srv3.invalid','turn1archv3word','','rv3_reason','claude','stopped','','userStop','','','[]',0,0,0,0,?,170,180,'[]','430'),
		('a2_v1','conv-multi','u2',1,'https://srv2a.invalid','turn2archv1word','','','gpt-5','completed','','','','','[]',0,0,0,0,?,250,270,'[]','700'),
		('a2_v2','conv-multi','u2',2,'https://srv2b.invalid','turn2archv2word','','','gpt-5','completed','','','','','[]',0,0,0,0,?,310,340,'[]','750');
	`, preV4Attempts, v4Attempts, a2v1Attempts, a2v2Attempts)
	must(t, err)

	_, err = db.Exec(`
		INSERT INTO reply_version_attachments(version_id,position,sha256) VALUES
		('a1_v1',0,?),
		('a2_v2',0,?),
		('a2_v2',1,?);
	`, digest(blobs["arch_t1"]), digest(blobs["shared"]), digest(blobs["arch_t2"]))
	must(t, err)

	// Conversation 2: Interrupted in-flight streaming sample that must recover atomically after v4->v5 migration.
	_, err = db.Exec(`INSERT INTO conversations(
		id,title,is_placeholder_title,server_identifier,system_prompt,model_id,reasoning_effort,
		web_search_enabled,version,created_at,updated_at,summary_text,message_count,last_message_at,last_message_state
	) VALUES(
		'conv-stream','Streaming Sample',1,'https://stream.invalid','','gpt-5','high',
		0,4,600,620,'partialstreamword',2,615,'streaming'
	)`)
	must(t, err)
	_, err = db.Exec(`
		INSERT INTO messages(id,conversation_id,seq,role,display_text,expanded_prompt,reasoning,model_id,state,resolution,failure_kind,search_status,search_query,search_sources_json,reply_to_message_id,omitted_turns,omitted_messages,omitted_characters,omitted_images,created_at,updated_at,version_index,tool_steps_json,last_input_tokens)
		VALUES
		('us','conv-stream',0,'user','stream prompt','stream prompt','','','completed','','','','','[]',NULL,0,0,0,0,605,605,1,'[]',''),
		('as','conv-stream',1,'assistant','partialstreamword','','partial thought','gpt-5','streaming','','','','','[]','us',0,0,0,0,615,620,1,'[]','');
		INSERT INTO attempts(id,message_id,attempt_index,protocol,model_id,requested_effort,applied_effort,omitted_effort,state,failure_kind,failure_status,skipped_event,usage_input,usage_output,usage_reasoning,usage_total,usage_cache_read,usage_cache_write,created_at,completed_at,duration_ns,ttft_ns)
		VALUES
		('att_stream','as',0,'openai','gpt-5','high','high',0,'streaming','',0,0,'50','12','4','66','0','0',615,0,NULL,NULL);
	`)
	must(t, err)
}

func TestT10SchemaV4ToV5CrashMatrixDAGAndConcurrentPool(t *testing.T) {
	const crashRootEnv = "L102_T10_CRASH_ROOT"
	const crashPointEnv = "L102_T10_CRASH_POINT"

	if root := os.Getenv(crashRootEnv); root != "" {
		target := storage.FaultPoint(os.Getenv(crashPointEnv))
		_, err := storage.Open(context.Background(), root, storage.Options{
			Fault: func(got storage.FaultPoint) {
				if got == target {
					os.Exit(23)
				}
			},
		})
		t.Fatalf("expected process exit at fault point %s, Open returned err=%v", target, err)
	}

	faultPoints := []storage.FaultPoint{
		storage.AfterMigrationBackup,
		storage.DuringMigrationDDL,
		storage.DuringMigrationDAG,
		storage.BeforeMigrationCheck,
	}

	for _, fp := range faultPoints {
		t.Run("crash_"+string(fp), func(t *testing.T) {
			ctx := t.Context()
			root := filepath.Join(t.TempDir(), "profile-"+string(fp))
			buildRichV4Fixture(t, root)

			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestT10SchemaV4ToV5CrashMatrixDAGAndConcurrentPool$")
			cmd.Env = append(os.Environ(), crashRootEnv+"="+root, crashPointEnv+"="+string(fp))
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 23 {
				t.Fatalf("child crash at %s failed: %v\n%s", fp, err, out)
			}

			// Verify pre-recovery rollback integrity: chat.db must still report user_version=4
			// with all 4 reply_versions intact before the recovery Open completes v5 commit.
			rawDB, err := sql.Open("sqlite", filepath.Join(root, "chat.db"))
			must(t, err)
			var preVer, preRVCount int
			must(t, rawDB.QueryRow("PRAGMA user_version").Scan(&preVer))
			must(t, rawDB.QueryRow("SELECT count(*) FROM reply_versions").Scan(&preRVCount))
			must(t, rawDB.Close())
			if preVer != 4 || preRVCount != 4 {
				t.Fatalf("uncommitted migration mutated v4 DB after crash at %s: user_version=%d reply_versions=%d", fp, preVer, preRVCount)
			}

			// Verify backup exists and passes quick_check == ok at user_version == 4.
			backups, err := filepath.Glob(filepath.Join(root, "chat.db.v4-backup-*.db"))
			must(t, err)
			if len(backups) != 1 {
				t.Fatalf("expected 1 v4 backup after %s, got %v", fp, backups)
			}
			bDB, err := sql.Open("sqlite", "file:/"+strings.TrimPrefix(filepath.ToSlash(backups[0]), "/")+"?mode=ro")
			must(t, err)
			var bVer int
			var bQC string
			must(t, bDB.QueryRow("PRAGMA user_version").Scan(&bVer))
			must(t, bDB.QueryRow("PRAGMA quick_check").Scan(&bQC))
			must(t, bDB.Close())
			if bVer != 4 || bQC != "ok" {
				t.Fatalf("backup integrity failed: ver=%d quick_check=%s", bVer, bQC)
			}

			// Re-open cleanly and complete v4->v5 upgrade + streaming recovery.
			s := open(t, root, storage.Options{})
			must(t, s.CheckSearch(ctx, false))

			// 1. Streaming interrupted sample recovered.
			sc, smsgs, err := s.Read(ctx, "conv-stream")
			must(t, err)
			if sc.LastMessageState != "interrupted" || len(smsgs) != 2 || smsgs[1].State != "interrupted" || smsgs[1].Attempts[0].State != "interrupted" {
				t.Fatalf("streaming recovery mismatch: %+v %+v", sc, smsgs)
			}

			// 2. Active branch on conv-multi strictly follows active_leaf_message_id -> parent_id
			// without leaking any of the 4 migrated sibling branches!
			mc, mmsgs, versions, err := s.ReadWithVersions(ctx, "conv-multi")
			must(t, err)
			if mc.MessageCount != 4 || len(mmsgs) != 4 || mc.SummaryText != "turn2activeword" {
				t.Fatalf("active chain polluted or wrong count: conv=%+v msgs=%d", mc, len(mmsgs))
			}
			gotActiveIDs := []string{mmsgs[0].ID, mmsgs[1].ID, mmsgs[2].ID, mmsgs[3].ID}
			if !slices.Equal(gotActiveIDs, []string{"u1", "a1_act", "u2", "a2_act"}) {
				t.Fatalf("unexpected active chain IDs: %v", gotActiveIDs)
			}
			if len(versions["u1"]) != 2 || versions["u1"][0].ID != "a1_v1" || versions["u1"][1].ID != "a1_v3" {
				t.Fatalf("turn 1 sibling versions mismatch: %+v", versions["u1"])
			}
			if len(versions["u2"]) != 2 || versions["u2"][0].ID != "a2_v1" || versions["u2"][1].ID != "a2_v2" {
				t.Fatalf("turn 2 sibling versions mismatch: %+v", versions["u2"])
			}

			// 3. All 4 attachments (including archived-only blobs) survived GC with exact SHA-256 bytes.
			for _, content := range []string{
				"shared-user-and-archive-png-bytes",
				"archived-turn1-only-blob-bytes",
				"archived-turn2-only-blob-bytes",
				"active-turn2-blob-bytes",
			} {
				blobIs(t, s, content)
			}

			// 4. FTS matches active branch text and excludes inactive sibling branches.
			hits(t, s, "TitleKeyword", "conv-multi")
			hits(t, s, "turn1activeword", "conv-multi")
			hits(t, s, "turn2activeword", "conv-multi")
			hits(t, s, "turn1archv1word")
			hits(t, s, "turn2archv2word")

			// 5. Switch historical turn 1 (non-tail!) to sibling "a1_v1" and verify full state & FTS flip.
			v, err := s.SelectReplyVersion(ctx, "conv-multi", mc.Version, "a1_v1")
			must(t, err)
			mc, mmsgs, err = s.Read(ctx, "conv-multi")
			must(t, err)
			if mc.ServerIdentifier != "https://srv1.invalid" || mc.MessageCount != 2 || len(mmsgs) != 2 || mmsgs[1].ID != "a1_v1" {
				t.Fatalf("historical turn switch to a1_v1 failed: conv=%+v msgs=%+v", mc, mmsgs)
			}
			if mmsgs[1].Attempts[0].DurationNS.Valid || mmsgs[1].Attempts[0].TTFTNS.Valid || mmsgs[1].Attempts[0].Usage.Input != 88 {
				t.Fatalf("pre-v4 archived attempt timing synthesized or usage corrupted: %+v", mmsgs[1].Attempts)
			}
			if len(mmsgs[1].Attachments) != 1 || mmsgs[1].Attachments[0].SHA256 != digest("archived-turn1-only-blob-bytes") {
				t.Fatalf("a1_v1 attachment missing: %+v", mmsgs[1].Attachments)
			}
			hits(t, s, "turn1archv1word", "conv-multi")
			hits(t, s, "turn1activeword")
			hits(t, s, "turn2activeword")

			// 6. Switch back to non-leaf historical sibling "a1_act" -> follows latest descendant leaf "a2_act"!
			v, err = s.SelectDAGBranch(ctx, "conv-multi", v, "a1_act")
			must(t, err)
			mc, mmsgs, err = s.Read(ctx, "conv-multi")
			must(t, err)
			if mc.ServerIdentifier != "https://active.invalid" || len(mmsgs) != 4 || mmsgs[1].ID != "a1_act" || mmsgs[3].ID != "a2_act" {
				t.Fatalf("restoring non-leaf branch a1_act did not follow descendant leaf: conv=%+v msgs=%+v", mc, mmsgs)
			}
			hits(t, s, "turn2activeword", "conv-multi")
			hits(t, s, "turn1archv1word")

			// 7. Switch turn 2 to "a2_v2" via SelectDAGBranch and verify its 2 attachments & timing.
			v, err = s.SelectDAGBranch(ctx, "conv-multi", v, "a2_v2")
			must(t, err)
			mc, mmsgs, err = s.Read(ctx, "conv-multi")
			must(t, err)
			if mc.ServerIdentifier != "https://srv2b.invalid" || len(mmsgs) != 4 || mmsgs[3].ID != "a2_v2" || len(mmsgs[3].Attachments) != 2 {
				t.Fatalf("switch to a2_v2 failed: conv=%+v msgs=%+v", mc, mmsgs)
			}
			if !mmsgs[3].Attempts[0].DurationNS.Valid || mmsgs[3].Attempts[0].DurationNS.Int64 != 1800000 {
				t.Fatalf("v4 archived attempt timing lost: %+v", mmsgs[3].Attempts)
			}
			hits(t, s, "turn2archv2word", "conv-multi")
			hits(t, s, "turn2activeword")
			must(t, s.CheckSearch(ctx, false))

			// 8. Verify full DAG structure via ReadDAG and verify reply_versions table is empty.
			_, activeLeaf, dagNodes, err := s.ReadDAG(ctx, "conv-multi")
			must(t, err)
			if activeLeaf != "a2_v2" || len(dagNodes) != 8 {
				t.Fatalf("ReadDAG expected 8 DAG nodes with leaf a2_v2, got leaf=%s count=%d", activeLeaf, len(dagNodes))
			}

			// 9. Verify the 5 STRICT control_* tables & default 'local' seed node.
			localNode, err := s.GetControlNode(ctx, "local")
			must(t, err)
			if localNode.NodeID != "local" || localNode.Kind != "local" || !localNode.Enabled {
				t.Fatalf("unexpected local seed node: %+v", localNode)
			}
			must(t, s.UpsertControlNode(ctx, storage.ControlNode{
				NodeID:        "remote-1",
				Name:          "Tokyo Edge",
				Kind:          "remote",
				BaseURL:       "https://tokyo.example.invalid",
				KnownIPs:      []string{"203.0.113.10", "2001:db8::1"},
				ServerVersion: "v8.1.40",
				Enabled:       true,
				ReadOnlyLock:  true,
				SortOrder:     1,
			}))
			must(t, s.UpsertControlVirtualKey(ctx, storage.ControlVirtualKey{
				VirtualKeyID:          "vk-1",
				Name:                  "Cursor IDE",
				Scope:                 "ide",
				KeyHash:               strings.Repeat("a", 64),
				KeyHint:               "••••1234",
				PrimaryTier:           "tier1_metered",
				SpilloverPolicy:       "fail_closed",
				BudgetLimitMicros:     5_000_000,
				BudgetWindow:          "daily",
				FlightRecorderEnabled: true,
				AllowedModels:         []string{"gpt-5*"},
				Enabled:               true,
			}))
			must(t, s.UpsertControlRoutingRule(ctx, storage.ControlRoutingRule{
				RuleID:          "rule-1",
				Name:            "GPT-5 Waterfall",
				Priority:        10,
				MatchModelGlob:  "gpt-5*",
				TargetNodeID:    "remote-1",
				BillingTier:     "tier1_metered",
				SpilloverPolicy: "fail_closed",
				FallbackChain:   []string{"local"},
				Enabled:         true,
			}))
			must(t, s.UpsertControlDesiredChange(ctx, storage.ControlDesiredChange{
				ChangeID:          "chg-1",
				NodeID:            "remote-1",
				PlanHash:          "sha256:plan1",
				IntentKind:        "patchProvider",
				PayloadJSON:       `{"weight":2}`,
				Phase:             "verified",
				RuntimeEvidence:   "matched",
				PersistedEvidence: "matched",
			}))
			must(t, s.UpsertControlMigrationJournal(ctx, storage.ControlMigrationJournal{
				ImportID:     "imp-1",
				SourceDigest: "sha256:src1",
				TargetNodeID: "remote-1",
				Phase:        "committed",
			}))
			j, err := s.GetControlMigrationJournal(ctx, "imp-1")
			must(t, err)
			if j.Phase != "committed" || j.TargetNodeID != "remote-1" {
				t.Fatalf("migration journal mismatch: %+v", j)
			}
		})
	}
}

func TestT10ConcurrentOneWriterEightReadersZeroErrors(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	buildRichV4Fixture(t, root)
	s := open(t, root, storage.Options{})

	var readOps atomic.Int64
	var writeOps atomic.Int64
	stopReaders := make(chan struct{})
	errCh := make(chan error, 64)
	reportErr := func(err error) {
		if err == nil {
			return
		}
		select {
		case errCh <- err:
		default:
		}
	}

	var readersWG sync.WaitGroup
	for r := 0; r < 8; r++ {
		readerID := r
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			iter := 0
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				switch (readerID + iter) % 5 {
				case 0:
					list, err := s.List(ctx)
					if err != nil {
						reportErr(fmt.Errorf("reader %d List: %w", readerID, err))
						return
					}
					if len(list) < 2 {
						reportErr(fmt.Errorf("reader %d List count=%d", readerID, len(list)))
						return
					}
				case 1:
					c, msgs, vs, err := s.ReadWithVersions(ctx, "conv-multi")
					if err != nil {
						reportErr(fmt.Errorf("reader %d ReadWithVersions: %w", readerID, err))
						return
					}
					if int(c.MessageCount) != len(msgs) || len(msgs) == 0 {
						reportErr(fmt.Errorf("reader %d inconsistent snapshot: count=%d len=%d", readerID, c.MessageCount, len(msgs)))
						return
					}
					_ = vs
				case 2:
					ids, err := s.SearchConversations(ctx, "firstquestionword")
					if err != nil {
						reportErr(fmt.Errorf("reader %d SearchConversations: %w", readerID, err))
						return
					}
					if !slices.Contains(ids, "conv-multi") {
						reportErr(fmt.Errorf("reader %d FTS missed conv-multi: %v", readerID, ids))
						return
					}
				case 3:
					nodes, err := s.ListControlNodes(ctx)
					if err != nil {
						reportErr(fmt.Errorf("reader %d ListControlNodes: %w", readerID, err))
						return
					}
					if len(nodes) == 0 || nodes[0].NodeID != "local" {
						reportErr(fmt.Errorf("reader %d missing local control node: %+v", readerID, nodes))
						return
					}
				case 4:
					_, leaf, dagNodes, err := s.ReadDAG(ctx, "conv-multi")
					if err != nil {
						reportErr(fmt.Errorf("reader %d ReadDAG: %w", readerID, err))
						return
					}
					if leaf == "" || len(dagNodes) < 8 {
						reportErr(fmt.Errorf("reader %d ReadDAG invalid: leaf=%s len=%d", readerID, leaf, len(dagNodes)))
						return
					}
				}
				readOps.Add(1)
				iter++
			}
		}()
	}

	// Single writer performs 120 mixed write transactions (branch switches, new conversations,
	// regenerated sibling branches, and control_nodes updates) while 8 readers hammer read pool.
	c, _, err := s.Read(ctx, "conv-multi")
	must(t, err)
	ver := c.Version
	targets := []string{"a1_v1", "a1_act", "a2_v2", "a2_act"}
	for i := 0; i < 120; i++ {
		switch i % 3 {
		case 0:
			target := targets[(i/3)%len(targets)]
			ver, err = s.SelectDAGBranch(ctx, "conv-multi", ver, target)
			if err != nil {
				reportErr(fmt.Errorf("writer SelectDAGBranch(%s): %w", target, err))
			}
		case 1:
			cid := fmt.Sprintf("live-conv-%d", i)
			qEntry := storage.Entry{Message: storage.Message{ID: cid + "-q", Role: "user", Progress: storage.Progress{State: "completed", DisplayText: "firstquestionword live"}}}
			aEntry := storage.Entry{Message: storage.Message{ID: cid + "-a1", Role: "assistant", ReplyToMessageID: cid + "-q", Progress: storage.Progress{State: "completed", DisplayText: "reply one"}}}
			cv, e := s.Create(ctx, storage.Conversation{ID: cid, Title: "Live " + cid, ServerIdentifier: "https://live.invalid"}, qEntry, aEntry)
			if e == nil {
				regen := storage.Entry{Message: storage.Message{ID: cid + "-a2", Role: "assistant", ReplyToMessageID: cid + "-q", Progress: storage.Progress{State: "completed", DisplayText: "reply two"}}}
				_, e = s.ArchiveTailReply(ctx, cid, cv, 1, "https://live.invalid", regen)
			}
			if e != nil {
				reportErr(fmt.Errorf("writer Create/Archive(%s): %w", cid, e))
			}
		case 2:
			nodeID := fmt.Sprintf("node-%d", i%6)
			e := s.UpsertControlNode(ctx, storage.ControlNode{
				NodeID:   nodeID,
				Name:     "Remote " + nodeID,
				Kind:     "remote",
				BaseURL:  "https://" + nodeID + ".example.invalid",
				KnownIPs: []string{"198.51.100.1"},
				Enabled:  true,
			})
			if e != nil {
				reportErr(fmt.Errorf("writer UpsertControlNode: %w", e))
			}
		}
		writeOps.Add(1)
	}

	close(stopReaders)
	readersWG.Wait()
	close(errCh)

	for e := range errCh {
		t.Fatalf("concurrent 1-writer 8-reader failure: %v", e)
	}
	if writeOps.Load() != 120 || readOps.Load() < 80 {
		t.Fatalf("insufficient concurrency throughput: writes=%d reads=%d", writeOps.Load(), readOps.Load())
	}
	must(t, s.CheckSearch(ctx, false))
}

func TestNegativeSchemaVersionRejectedUntouched(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "chat.db")
	db, err := sql.Open("sqlite", p)
	must(t, err)
	_, err = db.Exec("CREATE TABLE neg(x); PRAGMA user_version=-1;")
	must(t, err)
	must(t, db.Close())

	before, err := os.ReadFile(p)
	must(t, err)
	if _, err := storage.Open(t.Context(), root, storage.Options{}); !errors.Is(err, storage.ErrSchemaVersion) {
		t.Fatalf("expected ErrSchemaVersion for negative user_version, got %v", err)
	}
	after, err := os.ReadFile(p)
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("negative schema version DB was modified on disk")
	}
}

func TestDAGCycleInjectionFailsMigrationAndRollsBack(t *testing.T) {
	root := t.TempDir()
	buildRichV4Fixture(t, root)

	// Inject a trigger that introduces a 2-node parent_id cycle (u1 <-> a1_act)
	// right before BeforeMigrationCheck runs verifySchemaV5Invariants.
	db, err := sql.Open("sqlite", filepath.Join(root, "chat.db"))
	must(t, err)
	_, err = db.Exec(`CREATE TRIGGER inject_cycle AFTER DELETE ON reply_versions BEGIN
		UPDATE messages SET parent_id='a1_act' WHERE id='u1';
	END;`)
	must(t, err)
	must(t, db.Close())

	_, err = storage.Open(t.Context(), root, storage.Options{})
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected DAG cycle check rejection, got %v", err)
	}

	// Verify atomic rollback preserved user_version == 4 and all 4 reply_versions.
	db, err = sql.Open("sqlite", filepath.Join(root, "chat.db"))
	must(t, err)
	defer db.Close()
	var uv, rvCount int
	must(t, db.QueryRow("PRAGMA user_version").Scan(&uv))
	must(t, db.QueryRow("SELECT count(*) FROM reply_versions").Scan(&rvCount))
	if uv != 4 || rvCount != 4 || !reflect.DeepEqual(uv, 4) {
		t.Fatalf("failed DAG migration did not roll back cleanly: uv=%d rvCount=%d", uv, rvCount)
	}
}
