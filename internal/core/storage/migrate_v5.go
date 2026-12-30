package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

//go:embed v5_tables.sql
var v5Tables string

func verifyBackupQuickCheck(ctx context.Context, backupPath string, wantVersion int) error {
	p := filepath.ToSlash(backupPath)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro"}
	ro, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer ro.Close()

	var gotVersion int
	if err := ro.QueryRowContext(ctx, "PRAGMA user_version").Scan(&gotVersion); err != nil {
		return err
	}
	if gotVersion != wantVersion {
		return fmt.Errorf("backup user_version mismatch: got %d want %d", gotVersion, wantVersion)
	}
	var qc string
	if err := ro.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&qc); err != nil {
		return err
	}
	if qc != "ok" {
		return fmt.Errorf("backup quick_check failed: %s", qc)
	}
	return nil
}

type activeMigrationRow struct {
	id         string
	convID     string
	role       string
	seq        int64
	convServer string
}

type archivedMigrationRow struct {
	id               string
	convID           string
	replyToMessageID string
	versionIndex     int
	serverIdentifier string
	displayText      string
	expandedPrompt   string
	reasoning        string
	modelID          string
	state            string
	resolution       string
	failureKind      string
	searchStatus     string
	searchQuery      string
	searchSources    string
	omittedTurns     int
	omittedMessages  int
	omittedChars     int
	omittedImages    int
	attemptsJSON     string
	createdAt        int64
	updatedAt        int64
	toolStepsJSON    string
	lastInputTokens  string
}

type archivedAttachmentMigrationRow struct {
	versionID string
	position  int
	sha256    string
}

func (s *ChatStore) migrateV4ToV5(ctx context.Context, tx *sql.Tx) error {
	var origMsgCount, rvCount, origAttRefCount, rvAttRefCount int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM messages").Scan(&origMsgCount); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM reply_versions").Scan(&rvCount); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM message_attachments").Scan(&origAttRefCount); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM reply_version_attachments").Scan(&rvAttRefCount); err != nil {
		return err
	}

	const alterV5 = `
ALTER TABLE conversations ADD COLUMN active_leaf_message_id TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN parent_id TEXT;
ALTER TABLE messages ADD COLUMN arena_group_id TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN trace_id TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN executed_node_id TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN origin_server_identifier TEXT NOT NULL DEFAULT '';
CREATE INDEX messages_by_parent ON messages(conversation_id,parent_id,version_index,seq);
`
	if _, err := tx.ExecContext(ctx, alterV5+v5Tables); err != nil {
		return err
	}
	at := now()
	if _, err := tx.ExecContext(ctx, "UPDATE control_nodes SET created_at=?1, updated_at=?1 WHERE node_id='local'", at); err != nil {
		return err
	}
	s.hit(DuringMigrationDDL)

	rows, err := tx.QueryContext(ctx, `SELECT m.id, m.conversation_id, m.role, m.seq, c.server_identifier
		FROM messages m JOIN conversations c ON c.id = m.conversation_id
		ORDER BY m.conversation_id ASC, m.seq ASC`)
	if err != nil {
		return err
	}
	activeRows, err := collect(rows, func(r *sql.Rows) (row activeMigrationRow, e error) {
		e = r.Scan(&row.id, &row.convID, &row.role, &row.seq, &row.convServer)
		return
	})
	if err != nil {
		return err
	}

	maxSeqByConv := make(map[string]int64)
	lastIDByConv := make(map[string]string)
	for _, row := range activeRows {
		prevID, hasPrev := lastIDByConv[row.convID]
		var parent any
		if hasPrev {
			parent = prevID
		}
		originServer := ""
		if row.role == "assistant" {
			originServer = row.convServer
		}
		if _, err := tx.ExecContext(ctx, "UPDATE messages SET parent_id=?, origin_server_identifier=? WHERE id=?", parent, originServer, row.id); err != nil {
			return err
		}
		lastIDByConv[row.convID] = row.id
		if cur, ok := maxSeqByConv[row.convID]; !ok || row.seq > cur {
			maxSeqByConv[row.convID] = row.seq
		}
	}
	for convID, leafID := range lastIDByConv {
		if _, err := tx.ExecContext(ctx, "UPDATE conversations SET active_leaf_message_id=? WHERE id=?", leafID, convID); err != nil {
			return err
		}
	}

	rvRows, err := tx.QueryContext(ctx, `SELECT id,conversation_id,reply_to_message_id,version_index,server_identifier,
		display_text,expanded_prompt,reasoning,model_id,state,resolution,failure_kind,
		search_status,search_query,search_sources_json,
		omitted_turns,omitted_messages,omitted_characters,omitted_images,
		attempts_json,created_at,updated_at,tool_steps_json,last_input_tokens
		FROM reply_versions
		ORDER BY conversation_id ASC, created_at ASC, version_index ASC, id ASC`)
	if err != nil {
		return err
	}
	archived, err := collect(rvRows, func(r *sql.Rows) (row archivedMigrationRow, e error) {
		e = r.Scan(
			&row.id, &row.convID, &row.replyToMessageID, &row.versionIndex, &row.serverIdentifier,
			&row.displayText, &row.expandedPrompt, &row.reasoning, &row.modelID, &row.state, &row.resolution, &row.failureKind,
			&row.searchStatus, &row.searchQuery, &row.searchSources,
			&row.omittedTurns, &row.omittedMessages, &row.omittedChars, &row.omittedImages,
			&row.attemptsJSON, &row.createdAt, &row.updatedAt, &row.toolStepsJSON, &row.lastInputTokens,
		)
		return
	})
	if err != nil {
		return err
	}

	rvaRows, err := tx.QueryContext(ctx, "SELECT version_id, position, sha256 FROM reply_version_attachments ORDER BY version_id ASC, position ASC")
	if err != nil {
		return err
	}
	archivedAtts, err := collect(rvaRows, func(r *sql.Rows) (row archivedAttachmentMigrationRow, e error) {
		e = r.Scan(&row.versionID, &row.position, &row.sha256)
		return
	})
	if err != nil {
		return err
	}

	textUint := func(u uint64) string { return strconv.FormatUint(u, 10) }
	for _, rv := range archived {
		nextSeq := int64(0)
		if cur, ok := maxSeqByConv[rv.convID]; ok {
			nextSeq = cur + 1
		}
		maxSeqByConv[rv.convID] = nextSeq

		_, err := tx.ExecContext(ctx, `INSERT INTO messages(
			id,conversation_id,seq,role,display_text,expanded_prompt,reasoning,model_id,
			state,resolution,failure_kind,search_status,search_query,search_sources_json,
			reply_to_message_id,omitted_turns,omitted_messages,omitted_characters,omitted_images,
			created_at,updated_at,version_index,tool_steps_json,last_input_tokens,
			parent_id,arena_group_id,trace_id,executed_node_id,origin_server_identifier
		) VALUES(?,?,?,'assistant',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'','','',?)`,
			rv.id, rv.convID, nextSeq, rv.displayText, rv.expandedPrompt, rv.reasoning, rv.modelID,
			rv.state, rv.resolution, rv.failureKind, rv.searchStatus, rv.searchQuery, rv.searchSources,
			rv.replyToMessageID, rv.omittedTurns, rv.omittedMessages, rv.omittedChars, rv.omittedImages,
			rv.createdAt, rv.updatedAt, rv.versionIndex, rv.toolStepsJSON, rv.lastInputTokens,
			rv.replyToMessageID, rv.serverIdentifier,
		)
		if err != nil {
			return err
		}

		var parsedAttempts []Attempt
		if err := json.Unmarshal([]byte(rv.attemptsJSON), &parsedAttempts); err != nil {
			return err
		}
		for i, a := range parsedAttempts {
			u := a.Usage
			_, err := tx.ExecContext(ctx, "INSERT INTO attempts(message_id,attempt_index,"+attemptFields+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
				rv.id, i, a.ID, a.Protocol, a.ModelID, a.RequestedEffort, a.AppliedEffort, a.OmittedEffort, a.State, a.FailureKind, a.FailureStatus, a.SkippedEvent,
				textUint(u.Input), textUint(u.Output), textUint(u.Reasoning), textUint(u.Total), textUint(u.CacheRead), textUint(u.CacheWrite),
				a.CreatedAt, a.CompletedAt, a.DurationNS, a.TTFTNS,
			)
			if err != nil {
				return err
			}
		}
	}

	for _, att := range archivedAtts {
		if _, err := tx.ExecContext(ctx, "INSERT INTO message_attachments(message_id,position,sha256) VALUES(?,?,?)", att.versionID, att.position, att.sha256); err != nil {
			return err
		}
	}

	s.hit(DuringMigrationDAG)

	var newMsgCount, newAttRefCount, missingAttRefs int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM messages").Scan(&newMsgCount); err != nil {
		return err
	}
	if newMsgCount != origMsgCount+rvCount {
		return fmt.Errorf("migrated message count mismatch: got %d want %d", newMsgCount, origMsgCount+rvCount)
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM message_attachments").Scan(&newAttRefCount); err != nil {
		return err
	}
	if newAttRefCount != origAttRefCount+rvAttRefCount {
		return fmt.Errorf("migrated attachment ref count mismatch: got %d want %d", newAttRefCount, origAttRefCount+rvAttRefCount)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM reply_version_attachments rva
		WHERE NOT EXISTS (
			SELECT 1 FROM message_attachments ma
			WHERE ma.message_id = rva.version_id AND ma.position = rva.position AND ma.sha256 = rva.sha256
		)`).Scan(&missingAttRefs); err != nil {
		return err
	}
	if missingAttRefs != 0 {
		return fmt.Errorf("missing %d migrated attachment references", missingAttRefs)
	}

	for _, index := range []string{"title_fts", "body_fts"} {
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+index+"("+index+",rank) VALUES('integrity-check',1)"); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM reply_version_attachments; DELETE FROM reply_versions;"); err != nil {
		return err
	}

	s.hit(BeforeMigrationCheck)
	return verifySchemaV5Invariants(ctx, tx)
}

func verifySchemaV5Invariants(ctx context.Context, tx *sql.Tx) error {
	fkRows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	hasFKViolation := fkRows.Next()
	fkErr := errors.Join(fkRows.Err(), fkRows.Close())
	if fkErr != nil {
		return fkErr
	}
	if hasFKViolation {
		return errors.New("schema v5 foreign_key_check violation")
	}

	var integrity string
	if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return fmt.Errorf("schema v5 integrity_check failed: %s", integrity)
	}

	var badEdges int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM messages m
		LEFT JOIN messages p ON p.id = m.parent_id
		WHERE m.parent_id IS NOT NULL
		  AND (m.parent_id = m.id OR p.id IS NULL OR p.conversation_id <> m.conversation_id)`).Scan(&badEdges); err != nil {
		return err
	}
	if badEdges != 0 {
		return fmt.Errorf("schema v5 DAG invalid parent edges: %d", badEdges)
	}

	var badLeaves int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM conversations c
		WHERE (c.active_leaf_message_id <> '' AND NOT EXISTS (
			SELECT 1 FROM messages m WHERE m.conversation_id = c.id AND m.id = c.active_leaf_message_id
		)) OR (c.active_leaf_message_id = '' AND EXISTS (
			SELECT 1 FROM messages m WHERE m.conversation_id = c.id
		))`).Scan(&badLeaves); err != nil {
		return err
	}
	if badLeaves != 0 {
		return fmt.Errorf("schema v5 invalid active_leaf_message_id count: %d", badLeaves)
	}

	var totalMsgs, reachableMsgs int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM messages").Scan(&totalMsgs); err != nil {
		return err
	}
	if totalMsgs > 0 {
		if err := tx.QueryRowContext(ctx, `WITH RECURSIVE tree(id, conversation_id, depth) AS (
			SELECT id, conversation_id, 0 FROM messages WHERE parent_id IS NULL
			UNION ALL
			SELECT m.id, m.conversation_id, t.depth + 1
			FROM messages m
			JOIN tree t ON m.conversation_id = t.conversation_id AND m.parent_id = t.id
			WHERE t.depth <= ?1
		)
		SELECT count(DISTINCT id) FROM tree`, totalMsgs).Scan(&reachableMsgs); err != nil {
			return err
		}
		if reachableMsgs != totalMsgs {
			return fmt.Errorf("schema v5 DAG cycle detected: reachable %d of %d messages", reachableMsgs, totalMsgs)
		}
	}
	return nil
}
