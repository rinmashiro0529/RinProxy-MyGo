package storage

import (
	"context"
	"database/sql"
	"encoding/json"
)

const replyFields = `display_text,expanded_prompt,reasoning,model_id,state,resolution,failure_kind,search_status,search_query,search_sources_json,omitted_turns,omitted_messages,omitted_characters,omitted_images,created_at,updated_at,version_index,tool_steps_json,last_input_tokens`

type ReplyVersion struct {
	ID              string
	Index           int
	ToolSteps       []ToolStep
	LastInputTokens string
}

func listVersions(ctx context.Context, q sqlQueryer, id string) (map[string][]ReplyVersion, error) {
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE active_ids(id, parent_id, step) AS (
		SELECT m.id, coalesce(m.parent_id,''), 0
		FROM conversations c
		JOIN messages m ON m.conversation_id = c.id AND m.id = c.active_leaf_message_id
		WHERE c.id = ?1
		UNION ALL
		SELECT p.id, coalesce(p.parent_id,''), a.step + 1
		FROM active_ids a
		JOIN messages p ON p.conversation_id = ?1 AND p.id = a.parent_id
		WHERE a.parent_id <> '' AND a.step < 65536
	)
	SELECT coalesce(nullif(m.reply_to_message_id,''), coalesce(m.parent_id,'')),
	       m.id, m.version_index, m.tool_steps_json, m.last_input_tokens
	FROM messages m
	WHERE m.conversation_id = ?1
	  AND m.role = 'assistant'
	  AND m.id NOT IN (SELECT id FROM active_ids)
	  AND coalesce(nullif(m.reply_to_message_id,''), coalesce(m.parent_id,'')) <> ''
	ORDER BY 1 ASC, m.version_index ASC, m.seq ASC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]ReplyVersion{}
	for rows.Next() {
		var parent, steps string
		var r ReplyVersion
		if err = rows.Scan(&parent, &r.ID, &r.Index, &steps, &r.LastInputTokens); err != nil {
			return nil, err
		}
		if r.ToolSteps, err = decodeSteps(steps); err != nil {
			return nil, err
		}
		out[parent] = append(out[parent], r)
	}
	return out, rows.Err()
}

func (s *ChatStore) ListReplyVersions(ctx context.Context, id string) (out map[string][]ReplyVersion, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		out, e = listVersions(ctx, q, id)
		return e
	})
	return
}

type ArchivedReply struct {
	Message
	ServerIdentifier string
}

func archivedReply(ctx context.Context, q sqlQueryer, id, vid string) (r ArchivedReply, err error) {
	var sources, steps string
	r.Role = "assistant"
	err = lookup(q.QueryRowContext(ctx, `WITH RECURSIVE active_ids(id, parent_id, step) AS (
		SELECT m.id, coalesce(m.parent_id,''), 0
		FROM conversations c
		JOIN messages m ON m.conversation_id = c.id AND m.id = c.active_leaf_message_id
		WHERE c.id = ?1
		UNION ALL
		SELECT p.id, coalesce(p.parent_id,''), a.step + 1
		FROM active_ids a
		JOIN messages p ON p.conversation_id = ?1 AND p.id = a.parent_id
		WHERE a.parent_id <> '' AND a.step < 65536
	)
	SELECT m.id, coalesce(nullif(m.reply_to_message_id,''), coalesce(m.parent_id,'')),
	       m.origin_server_identifier, `+replyFields+`
	FROM messages m
	WHERE m.conversation_id = ?1
	  AND m.id = ?2
	  AND m.role = 'assistant'
	  AND m.id NOT IN (SELECT id FROM active_ids)`, id, vid).Scan(
		&r.ID, &r.ReplyToMessageID, &r.ServerIdentifier,
		&r.DisplayText, &r.ExpandedPrompt, &r.Reasoning, &r.ModelID, &r.State, &r.Resolution, &r.FailureKind,
		&r.SearchStatus, &r.SearchQuery, &sources,
		&r.OmittedTurns, &r.OmittedMessages, &r.OmittedCharacters, &r.OmittedImages,
		&r.CreatedAt, &r.UpdatedAt, &r.VersionIndex, &steps, &r.LastInputTokens,
	))
	if err != nil {
		return
	}
	if r.ToolSteps, err = decodeSteps(steps); err != nil {
		return
	}
	if err = json.Unmarshal([]byte(sources), &r.SearchSources); err != nil {
		return
	}
	if r.Seq, err = messageTreeDepth(ctx, q, id, vid); err != nil {
		return
	}
	if r.Attempts, err = attempts(ctx, q, vid); err != nil {
		return
	}
	r.Attachments, err = messageAttachments(ctx, q, vid)
	return
}

func (s *ChatStore) ReadReplyVersion(ctx context.Context, id, vid string) (r ArchivedReply, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var e error
		r, e = archivedReply(ctx, q, id, vid)
		return e
	})
	return
}

func (s *ChatStore) SelectReplyVersion(ctx context.Context, id string, want int64, vid string) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		return selectBranchTx(ctx, tx, id, vid, true)
	})
}
