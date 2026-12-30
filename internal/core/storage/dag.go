package storage

import (
	"context"
	"database/sql"
	"encoding/json"
)

// DAGNode exposes the full Schema v5 tree-DAG linkage and provenance metadata
// for a message without altering legacy Message equality projections.
type DAGNode struct {
	Message
	ParentID               string
	ArenaGroupID           string
	TraceID                string
	ExecutedNodeID         string
	OriginServerIdentifier string
	Active                 bool
}

type activeChainMeta struct {
	ID               string
	Role             string
	State            string
	ReplyToMessageID string
	ParentID         string
}

func loadActiveChainMeta(ctx context.Context, q sqlQueryer, convID string) ([]activeChainMeta, error) {
	var leafID string
	if err := q.QueryRowContext(ctx, "SELECT active_leaf_message_id FROM conversations WHERE id=?", convID).Scan(&leafID); err != nil {
		return nil, lookup(err)
	}
	if leafID == "" {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE chain(step, id, role, state, reply_to_message_id, parent_id) AS (
		SELECT 0, id, role, state, coalesce(reply_to_message_id,''), coalesce(parent_id,'')
		FROM messages
		WHERE conversation_id = ?1 AND id = ?2
		UNION ALL
		SELECT c.step + 1, p.id, p.role, p.state, coalesce(p.reply_to_message_id,''), coalesce(p.parent_id,'')
		FROM chain c
		JOIN messages p ON p.conversation_id = ?1 AND p.id = c.parent_id
		WHERE c.parent_id <> '' AND c.step < 65536
	)
	SELECT id, role, state, reply_to_message_id, parent_id
	FROM chain
	ORDER BY step DESC`, convID, leafID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r *sql.Rows) (m activeChainMeta, e error) {
		e = r.Scan(&m.ID, &m.Role, &m.State, &m.ReplyToMessageID, &m.ParentID)
		return
	})
}

func loadActiveMessages(ctx context.Context, q sqlQueryer, convID, leafID string) ([]Message, error) {
	if leafID == "" {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE chain(
		step, id, role, display_text, expanded_prompt, reasoning, model_id,
		state, resolution, failure_kind, search_status, search_query, search_sources_json,
		reply_to_message_id, omitted_turns, omitted_messages, omitted_characters, omitted_images,
		created_at, updated_at, version_index, tool_steps_json, last_input_tokens, parent_id
	) AS (
		SELECT 0, id, role, display_text, expanded_prompt, reasoning, model_id,
		       state, resolution, failure_kind, search_status, search_query, search_sources_json,
		       coalesce(reply_to_message_id,''), omitted_turns, omitted_messages, omitted_characters, omitted_images,
		       created_at, updated_at, version_index, tool_steps_json, last_input_tokens, coalesce(parent_id,'')
		FROM messages
		WHERE conversation_id = ?1 AND id = ?2
		UNION ALL
		SELECT c.step + 1, p.id, p.role, p.display_text, p.expanded_prompt, p.reasoning, p.model_id,
		       p.state, p.resolution, p.failure_kind, p.search_status, p.search_query, p.search_sources_json,
		       coalesce(p.reply_to_message_id,''), p.omitted_turns, p.omitted_messages, p.omitted_characters, p.omitted_images,
		       p.created_at, p.updated_at, p.version_index, p.tool_steps_json, p.last_input_tokens, coalesce(p.parent_id,'')
		FROM chain c
		JOIN messages p ON p.conversation_id = ?1 AND p.id = c.parent_id
		WHERE c.parent_id <> '' AND c.step < 65536
	)
	SELECT id, role, display_text, expanded_prompt, reasoning, model_id,
	       state, resolution, failure_kind, search_status, search_query, search_sources_json,
	       reply_to_message_id, omitted_turns, omitted_messages, omitted_characters, omitted_images,
	       created_at, updated_at, version_index, tool_steps_json, last_input_tokens
	FROM chain
	ORDER BY step DESC`, convID, leafID)
	if err != nil {
		return nil, err
	}
	msgs, err := collect(rows, func(r *sql.Rows) (m Message, e error) {
		var raw, steps string
		e = r.Scan(
			&m.ID, &m.Role, &m.DisplayText, &m.ExpandedPrompt, &m.Reasoning, &m.ModelID,
			&m.State, &m.Resolution, &m.FailureKind, &m.SearchStatus, &m.SearchQuery, &raw,
			&m.ReplyToMessageID, &m.OmittedTurns, &m.OmittedMessages, &m.OmittedCharacters, &m.OmittedImages,
			&m.CreatedAt, &m.UpdatedAt, &m.VersionIndex, &steps, &m.LastInputTokens,
		)
		if e == nil {
			m.ToolSteps, e = decodeSteps(steps)
		}
		if e == nil {
			e = json.Unmarshal([]byte(raw), &m.SearchSources)
		}
		return
	})
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		m := &msgs[i]
		m.Seq = int64(i)
		if m.Attempts, err = attempts(ctx, q, m.ID); err != nil {
			return nil, err
		}
		if m.Attachments, err = messageAttachments(ctx, q, m.ID); err != nil {
			return nil, err
		}
	}
	return msgs, nil
}

func messageAttachments(ctx context.Context, q sqlQueryer, mid string) ([]Attachment, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.sha256,a.mime_type,a.size_bytes,a.created_at
		FROM attachments a JOIN message_attachments r ON r.sha256=a.sha256
		WHERE r.message_id=? ORDER BY r.position`, mid)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r *sql.Rows) (a Attachment, e error) {
		e = r.Scan(&a.SHA256, &a.MIMEType, &a.SizeBytes, &a.CreatedAt)
		return
	})
}

func messageTreeDepth(ctx context.Context, q sqlQueryer, convID, msgID string) (int64, error) {
	var depth int64
	err := q.QueryRowContext(ctx, `WITH RECURSIVE anc(id, parent_id, depth) AS (
		SELECT id, coalesce(parent_id,''), 0
		FROM messages
		WHERE conversation_id = ?1 AND id = ?2
		UNION ALL
		SELECT p.id, coalesce(p.parent_id,''), a.depth + 1
		FROM anc a
		JOIN messages p ON p.conversation_id = ?1 AND p.id = a.parent_id
		WHERE a.parent_id <> '' AND a.depth < 65536
	)
	SELECT coalesce(max(depth), 0) FROM anc`, convID, msgID).Scan(&depth)
	return depth, err
}

// SelectDAGBranch switches a conversation's active branch to targetLeafOrBranchMsgID
// at any finished turn in the DAG. If targetLeafOrBranchMsgID has descendants,
// active_leaf_message_id follows its latest descendant leaf; otherwise it points
// directly to targetLeafOrBranchMsgID.
func (s *ChatStore) SelectDAGBranch(ctx context.Context, convID string, wantVersion int64, targetLeafOrBranchMsgID string) (int64, error) {
	return s.mutate(ctx, convID, wantVersion, func(tx *sql.Tx) error {
		return selectBranchTx(ctx, tx, convID, targetLeafOrBranchMsgID, false)
	})
}

func selectBranchTx(ctx context.Context, tx *sql.Tx, convID, targetMsgID string, requireAssistant bool) error {
	var streamingCount int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE conversation_id=? AND state='streaming'", convID).Scan(&streamingCount); err != nil {
		return err
	}
	if streamingCount > 0 {
		return ErrReplyNotSelectable
	}

	var role, state, targetOrigin string
	err := tx.QueryRowContext(ctx, `SELECT role, state, origin_server_identifier
		FROM messages WHERE conversation_id=? AND id=?`, convID, targetMsgID).Scan(&role, &state, &targetOrigin)
	if err != nil {
		return lookup(err)
	}
	if requireAssistant && role != "assistant" {
		return ErrNotFound
	}
	if !terminal(state) {
		return ErrReplyNotSelectable
	}

	var newLeafID, leafOrigin string
	err = tx.QueryRowContext(ctx, `WITH RECURSIVE sub(id, depth) AS (
		SELECT ?2, 0
		UNION ALL
		SELECT m.id, s.depth + 1
		FROM messages m
		JOIN sub s ON m.conversation_id = ?1 AND m.parent_id = s.id
		WHERE s.depth < 65536
	)
	SELECT m.id, m.origin_server_identifier
	FROM sub s
	JOIN messages m ON m.conversation_id = ?1 AND m.id = s.id
	WHERE NOT EXISTS (
		SELECT 1 FROM messages child WHERE child.conversation_id = ?1 AND child.parent_id = m.id
	)
	ORDER BY m.updated_at DESC, m.seq DESC
	LIMIT 1`, convID, targetMsgID).Scan(&newLeafID, &leafOrigin)
	if err != nil {
		return lookup(err)
	}

	origin := targetOrigin
	if origin == "" {
		origin = leafOrigin
	}
	if origin != "" {
		_, err = tx.ExecContext(ctx, "UPDATE conversations SET active_leaf_message_id=?, server_identifier=? WHERE id=?", newLeafID, origin, convID)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE conversations SET active_leaf_message_id=? WHERE id=?", newLeafID, convID)
	}
	return err
}

// ReadDAG returns the conversation header, current active_leaf_message_id, and
// all DAG nodes in deterministic insertion order with Active marked along the
// active ancestor chain.
func (s *ChatStore) ReadDAG(ctx context.Context, convID string) (Conversation, string, []DAGNode, error) {
	var c Conversation
	var activeLeafID string
	var nodes []DAGNode
	err := s.roTx(ctx, func(q sqlQueryer) error {
		var err error
		c, err = scanConversation(q.QueryRowContext(ctx, "SELECT "+conversationFields+" FROM conversations WHERE id=?", convID))
		if err != nil {
			return err
		}
		if err = q.QueryRowContext(ctx, "SELECT active_leaf_message_id FROM conversations WHERE id=?", convID).Scan(&activeLeafID); err != nil {
			return lookup(err)
		}
		rows, err := q.QueryContext(ctx, `SELECT
			id, seq, role, display_text, expanded_prompt, reasoning, model_id,
			state, resolution, failure_kind, search_status, search_query, search_sources_json,
			coalesce(reply_to_message_id,''), omitted_turns, omitted_messages, omitted_characters, omitted_images,
			created_at, updated_at, version_index, tool_steps_json, last_input_tokens,
			coalesce(parent_id,''), arena_group_id, trace_id, executed_node_id, origin_server_identifier
			FROM messages WHERE conversation_id=? ORDER BY seq ASC`, convID)
		if err != nil {
			return err
		}
		nodes, err = collect(rows, func(r *sql.Rows) (n DAGNode, e error) {
			var raw, steps string
			m := &n.Message
			e = r.Scan(
				&m.ID, &m.Seq, &m.Role, &m.DisplayText, &m.ExpandedPrompt, &m.Reasoning, &m.ModelID,
				&m.State, &m.Resolution, &m.FailureKind, &m.SearchStatus, &m.SearchQuery, &raw,
				&m.ReplyToMessageID, &m.OmittedTurns, &m.OmittedMessages, &m.OmittedCharacters, &m.OmittedImages,
				&m.CreatedAt, &m.UpdatedAt, &m.VersionIndex, &steps, &m.LastInputTokens,
				&n.ParentID, &n.ArenaGroupID, &n.TraceID, &n.ExecutedNodeID, &n.OriginServerIdentifier,
			)
			if e == nil {
				m.ToolSteps, e = decodeSteps(steps)
			}
			if e == nil {
				e = json.Unmarshal([]byte(raw), &m.SearchSources)
			}
			return
		})
		if err != nil {
			return err
		}
		byID := make(map[string]int, len(nodes))
		for i := range nodes {
			byID[nodes[i].ID] = i
			if nodes[i].Attempts, err = attempts(ctx, q, nodes[i].ID); err != nil {
				return err
			}
			if nodes[i].Attachments, err = messageAttachments(ctx, q, nodes[i].ID); err != nil {
				return err
			}
		}
		for cur, guard := activeLeafID, 0; cur != "" && guard <= len(nodes); guard++ {
			idx, ok := byID[cur]
			if !ok {
				break
			}
			nodes[idx].Active = true
			cur = nodes[idx].ParentID
		}
		return nil
	})
	if err != nil {
		return Conversation{}, "", nil, err
	}
	return c, activeLeafID, nodes, nil
}

// SetMessageLineageMetadata records optional L1-02/04 gateway & arena lineage
// tags on an existing message row without altering legacy transcript APIs.
func (s *ChatStore) SetMessageLineageMetadata(ctx context.Context, convID, msgID, arenaGroupID, traceID, executedNodeID string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var found string
		return lookup(tx.QueryRowContext(ctx, `UPDATE messages
			SET arena_group_id=?, trace_id=?, executed_node_id=?
			WHERE conversation_id=? AND id=? RETURNING id`,
			arenaGroupID, traceID, executedNodeID, convID, msgID).Scan(&found))
	})
}
