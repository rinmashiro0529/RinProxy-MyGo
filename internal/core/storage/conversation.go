package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
)

type Conversation struct {
	PinnedAt                                                            int64
	FolderID                                                            string
	ID, Title, ServerIdentifier, SystemPrompt, ModelID, ReasoningEffort string
	IsPlaceholderTitle, WebSearchEnabled                                bool
	Version, CreatedAt, UpdatedAt                                       int64
	SummaryText, LastMessageState                                       string
	MessageCount, LastMessageAt                                         int64
}
type Usage struct{ Input, Output, Reasoning, Total, CacheRead, CacheWrite uint64 }
type Attempt struct {
	ID, Protocol, ModelID, RequestedEffort, AppliedEffort string
	OmittedEffort                                         bool
	State, FailureKind                                    string
	FailureStatus                                         int
	SkippedEvent                                          bool
	Usage                                                 Usage
	CreatedAt, CompletedAt                                int64
	DurationNS, TTFTNS                                    sql.NullInt64
}

// ToolStep contains a summary, never a raw tool call or fetched body. Target
// is a query summary for search and only the hostname for fetch.
type ToolStep struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Target      string `json:"hostOrQuerySummary"`
	Provider    string `json:"provider"`
	Reason      string `json:"reason"`
	SourceCount int    `json:"sourceCount"`
	Chars       int    `json:"chars"`
	ElapsedMs   int64  `json:"elapsedMs"`
	CostMicros  *int64 `json:"costMicros"`
}

func encodeSteps(steps []ToolStep) (string, error) {
	if len(steps) == 0 {
		return "[]", nil
	}
	for _, step := range steps {
		if (step.Kind == "fetch" || step.Kind == "web_fetch") && strings.ContainsAny(step.Target, "/?#@\\\\ \t\r\n") {
			return "", ErrInvalid
		}
	}
	b, err := json.Marshal(steps)
	return string(b), err
}

func decodeSteps(raw string) ([]ToolStep, error) {
	var steps []ToolStep
	err := json.Unmarshal([]byte(raw), &steps)
	if len(steps) == 0 {
		steps = nil
	}
	return steps, err
}

type Progress struct {
	// Nil steps and an empty token count leave earlier checkpoints intact.
	ToolSteps                                              []ToolStep
	LastInputTokens                                        string
	DisplayText, Reasoning, State, Resolution, FailureKind string
	Attempts                                               []Attempt // complete ordered history, oldest first
}
type Source struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Snippet   string `json:"snippet"`
	ID        int    `json:"id,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Fetched   bool   `json:"fetched,omitempty"`
	Published string `json:"published,omitempty"`
}
type Message struct {
	VersionIndex int
	Progress
	ID, Role, ExpandedPrompt, ModelID, SearchStatus, SearchQuery, ReplyToMessageID string
	SearchSources                                                                  []Source
	OmittedTurns, OmittedMessages, OmittedCharacters, OmittedImages                int
	Seq, CreatedAt, UpdatedAt                                                      int64
	Attachments                                                                    []Attachment // output; new references are supplied as Entry.Files
}
type Entry struct {
	Message Message
	Files   []Blob
}

// Create inserts only (never upserts). Supplying the first turn here makes the
// new conversation, messages, attachment references and search results atomic.
func (s *ChatStore) Create(ctx context.Context, c Conversation, entries ...Entry) (int64, error) {
	var v int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		v, err = nextVersion(ctx, tx)
		if err != nil {
			return err
		}
		return s.create(ctx, tx, c, entries, v)
	})
	if err != nil {
		return 0, err
	}
	return v, nil
}
func (s *ChatStore) create(ctx context.Context, tx *sql.Tx, c Conversation, entries []Entry, v int64) error {
	if c.ServerIdentifier != "" && !validServer(c.ServerIdentifier) {
		return ErrInvalid
	}
	if c.CreatedAt == 0 {
		c.CreatedAt = now()
	}
	if c.UpdatedAt == 0 {
		c.UpdatedAt = c.CreatedAt
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO conversations(id,title,is_placeholder_title,server_identifier,system_prompt,model_id,reasoning_effort,web_search_enabled,version,created_at,updated_at)
	 VALUES(?,?,?,?,?,?,?,?,?,?,?)`, c.ID, c.Title, c.IsPlaceholderTitle, c.ServerIdentifier, c.SystemPrompt, c.ModelID, c.ReasoningEffort, c.WebSearchEnabled, v, c.CreatedAt, c.UpdatedAt)
	if err != nil {
		return err
	}
	if err = s.append(ctx, tx, c.ID, entries); err != nil {
		return err
	}
	return project(ctx, tx, c.ID, v, c.UpdatedAt)
}

// Every successful mutation issues a fresh database-wide revision. Even a
// later explicit import with the same ID cannot match an old operation.
func (s *ChatStore) mutate(ctx context.Context, id string, want int64, fn func(*sql.Tx) error) (int64, error) {
	var v int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := check(ctx, tx, id, want); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		var err error
		v, err = nextVersion(ctx, tx)
		if err != nil {
			return err
		}
		return project(ctx, tx, id, v, now())
	})
	if err != nil {
		return 0, err
	}
	return v, nil
}
func (s *ChatStore) Append(ctx context.Context, id string, want int64, entries ...Entry) (int64, error) {
	return s.appendWithServer(ctx, id, want, nil, entries)
}
func (s *ChatStore) AppendWithServer(ctx context.Context, id string, want int64, server string, entries ...Entry) (int64, error) {
	return s.appendWithServer(ctx, id, want, &server, entries)
}
func updateServer(ctx context.Context, tx *sql.Tx, id string, server *string) error {
	if server == nil {
		return nil
	}
	if !validServer(*server) {
		return ErrInvalid
	}
	_, err := tx.ExecContext(ctx, "UPDATE conversations SET server_identifier=? WHERE id=?", *server, id)
	return err
}
func (s *ChatStore) appendWithServer(ctx context.Context, id string, want int64, server *string, entries []Entry) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		if len(entries) == 0 {
			return ErrInvalid
		}
		if err := updateServer(ctx, tx, id, server); err != nil {
			return err
		}
		return s.append(ctx, tx, id, entries)
	})
}
func (s *ChatStore) append(ctx context.Context, tx *sql.Tx, id string, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	var curParentID, convServer string
	if err := tx.QueryRowContext(ctx, "SELECT active_leaf_message_id, server_identifier FROM conversations WHERE id=?", id).Scan(&curParentID, &convServer); err != nil {
		return lookup(err)
	}
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(seq)+1,0) FROM messages WHERE conversation_id=?", id).Scan(&seq); err != nil {
		return err
	}
	for _, entry := range entries {
		m := entry.Message
		if len(m.Attachments) != 0 || (m.Role == "user" && (m.State != "completed" || len(m.Attempts) > 0)) {
			return ErrInvalid
		}
		if m.CreatedAt == 0 {
			m.CreatedAt = now()
		}
		if m.UpdatedAt == 0 {
			m.UpdatedAt = m.CreatedAt
		}
		sources, err := json.Marshal(m.SearchSources)
		if err != nil {
			return err
		}
		steps, err := encodeSteps(m.ToolSteps)
		if err != nil {
			return err
		}
		originServer := ""
		if m.Role == "assistant" {
			originServer = convServer
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,seq,role,display_text,expanded_prompt,reasoning,model_id,state,resolution,failure_kind,search_status,search_query,search_sources_json,reply_to_message_id,omitted_turns,omitted_messages,omitted_characters,omitted_images,created_at,updated_at,version_index,tool_steps_json,last_input_tokens,parent_id,origin_server_identifier)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,nullif(?,''),?,?,?,?,?,?,?,?,?,nullif(?,''),?)`,
			m.ID, id, seq, m.Role, m.DisplayText, m.ExpandedPrompt, m.Reasoning, m.ModelID, m.State, m.Resolution, m.FailureKind, m.SearchStatus, m.SearchQuery, string(sources), m.ReplyToMessageID, m.OmittedTurns, m.OmittedMessages, m.OmittedCharacters, m.OmittedImages, m.CreatedAt, m.UpdatedAt, max(1, m.VersionIndex), steps, m.LastInputTokens, curParentID, originServer)
		if err != nil {
			return err
		}
		if err = storeAttempts(ctx, tx, m.ID, m.Progress, nil); err != nil {
			return err
		}
		for pos, b := range entry.Files {
			digest, err := s.stage(ctx, tx, b)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO message_attachments(message_id,position,sha256) VALUES(?,?,?)", m.ID, pos, digest); err != nil {
				return err
			}
		}
		curParentID = m.ID
		seq++
	}
	_, err := tx.ExecContext(ctx, "UPDATE conversations SET active_leaf_message_id=? WHERE id=?", curParentID, id)
	return err
}

const attemptFields = `id,protocol,model_id,requested_effort,applied_effort,omitted_effort,state,failure_kind,failure_status,skipped_event,
 usage_input,usage_output,usage_reasoning,usage_total,usage_cache_read,usage_cache_write,created_at,completed_at,duration_ns,ttft_ns`

func scanAttempt(r *sql.Rows) (a Attempt, err error) {
	u := &a.Usage
	err = r.Scan(&a.ID, &a.Protocol, &a.ModelID, &a.RequestedEffort, &a.AppliedEffort, &a.OmittedEffort, &a.State, &a.FailureKind, &a.FailureStatus, &a.SkippedEvent,
		&u.Input, &u.Output, &u.Reasoning, &u.Total, &u.CacheRead, &u.CacheWrite, &a.CreatedAt, &a.CompletedAt, &a.DurationNS, &a.TTFTNS)
	return
}
func attempts(ctx context.Context, q sqlQueryer, mid string) ([]Attempt, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+attemptFields+" FROM attempts WHERE message_id=? ORDER BY attempt_index", mid)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanAttempt)
}
func storeAttempts(ctx context.Context, tx *sql.Tx, mid string, p Progress, old []Attempt) error {
	if len(p.Attempts) < len(old) {
		return ErrConflict
	}
	for i, a := range p.Attempts {
		if a.State == "streaming" && (i != len(p.Attempts)-1 || p.State != "streaming" || a.CompletedAt != 0) {
			return ErrInvalid
		}
		if i < len(old) {
			if a == old[i] {
				continue
			}
			if old[i].State != "streaming" || old[i].ID != a.ID {
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM attempts WHERE message_id=? AND attempt_index=?", mid, i); err != nil {
				return err
			}
		}
		text := func(u uint64) string { return strconv.FormatUint(u, 10) }
		u := a.Usage
		_, err := tx.ExecContext(ctx, "INSERT INTO attempts(message_id,attempt_index,"+attemptFields+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			mid, i, a.ID, a.Protocol, a.ModelID, a.RequestedEffort, a.AppliedEffort, a.OmittedEffort, a.State, a.FailureKind, a.FailureStatus, a.SkippedEvent,
			text(u.Input), text(u.Output), text(u.Reasoning), text(u.Total), text(u.CacheRead), text(u.CacheWrite), a.CreatedAt, a.CompletedAt, a.DurationNS, a.TTFTNS)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *ChatStore) Checkpoint(ctx context.Context, id string, want int64, mid string, p Progress) (int64, error) {
	return s.progress(ctx, id, want, mid, p, false)
}
func (s *ChatStore) Finish(ctx context.Context, id string, want int64, mid string, p Progress) (int64, error) {
	return s.progress(ctx, id, want, mid, p, true)
}
func (s *ChatStore) progress(ctx context.Context, id string, want int64, mid string, p Progress, terminal bool) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		if (p.State == "streaming") == terminal {
			return ErrInvalid
		}
		var state string
		if err := tx.QueryRowContext(ctx, "SELECT state FROM messages WHERE conversation_id=? AND id=?", id, mid).Scan(&state); err != nil {
			return lookup(err)
		}
		if state != "streaming" {
			return ErrConflict
		}
		old, err := attempts(ctx, tx, mid)
		if err != nil {
			return err
		}
		if err = storeAttempts(ctx, tx, mid, p, old); err != nil {
			return err
		}
		var steps any
		if p.ToolSteps != nil {
			steps, err = encodeSteps(p.ToolSteps)
			if err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE messages SET display_text=?,reasoning=?,state=?,resolution=?,failure_kind=?,updated_at=?,tool_steps_json=coalesce(?,tool_steps_json),last_input_tokens=coalesce(nullif(?,''),last_input_tokens) WHERE conversation_id=? AND id=?`,
			p.DisplayText, p.Reasoning, p.State, p.Resolution, p.FailureKind, now(), steps, p.LastInputTokens, id, mid)
		return err
	})
}
func (s *ChatStore) Rename(ctx context.Context, id string, want int64, title string) (int64, error) {
	return s.title(ctx, id, want, title, false)
}
func (s *ChatStore) AutoTitle(ctx context.Context, id string, want int64, title string) (int64, error) {
	return s.title(ctx, id, want, title, true)
}
func (s *ChatStore) title(ctx context.Context, id string, want int64, title string, auto bool) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE conversations SET title=?,is_placeholder_title=0 WHERE id=? AND (NOT ? OR is_placeholder_title=1)`, title, id, auto)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrConflict
		}
		return err
	})
}
func (s *ChatStore) UpdateSettings(ctx context.Context, id string, want int64, systemPrompt string, webSearch bool) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE conversations SET system_prompt=?,web_search_enabled=? WHERE id=?", systemPrompt, webSearch, id)
		return err
	})
}

// CleanupError means SQL committed and must NOT be replayed. Open or GC can
// retry the physical unlink. Live references never depend on this cleanup.
type CleanupError struct{ Err error }

func (e *CleanupError) Error() string {
	return "committed; attachment cleanup incomplete: " + e.Err.Error()
}
func (e *CleanupError) Unwrap() error { return e.Err }
func (s *ChatStore) removeReferences(ctx context.Context, change func(*sql.Tx) error) error {
	return s.serial(ctx, func() error {
		err := s.inTx(ctx, func(tx *sql.Tx) error {
			if err := change(tx); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, pruneMetadata)
			return err
		})
		if err != nil {
			return err
		}
		s.hit(AfterCommit)
		if err = s.gc(ctx); err != nil {
			return &CleanupError{err}
		}
		return nil
	})
}

func (s *ChatStore) Delete(ctx context.Context, id string, want int64) error {
	return s.removeReferences(ctx, func(tx *sql.Tx) error {
		if err := check(ctx, tx, id, want); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM conversations WHERE id=?", id)
		return err
	})
}

// ReplaceTail is the storage half of a confirmed edit/truncation. Reusing
// blobs from the removed suffix is valid until this entire transaction ends.
func (s *ChatStore) ReplaceTail(ctx context.Context, id string, want, fromSeq int64, entries ...Entry) (int64, error) {
	return s.replaceTail(ctx, id, want, fromSeq, nil, false, entries)
}
func (s *ChatStore) ReplaceTailWithServer(ctx context.Context, id string, want, fromSeq int64, server string, entries ...Entry) (int64, error) {
	return s.replaceTail(ctx, id, want, fromSeq, &server, false, entries)
}
func (s *ChatStore) ArchiveTailReply(ctx context.Context, id string, want, fromSeq int64, server string, entry Entry) (int64, error) {
	return s.replaceTail(ctx, id, want, fromSeq, &server, true, []Entry{entry})
}
func (s *ChatStore) replaceTail(ctx context.Context, id string, want, fromSeq int64, server *string, archive bool, entries []Entry) (int64, error) {
	var v int64
	err := s.removeReferences(ctx, func(tx *sql.Tx) error {
		if err := check(ctx, tx, id, want); err != nil {
			return err
		}
		if fromSeq < 0 {
			if archive {
				return ErrNotFound
			}
			return ErrInvalid
		}
		activeChain, err := loadActiveChainMeta(ctx, tx, id)
		if err != nil {
			return err
		}
		if int(fromSeq) >= len(activeChain) {
			return ErrNotFound
		}
		target := activeChain[fromSeq]
		if archive {
			var streamingCount int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE conversation_id=? AND state='streaming'", id).Scan(&streamingCount); err != nil {
				return err
			}
			if streamingCount > 0 || len(entries) == 0 {
				return ErrConflict
			}
			userID := ""
			for i := int(fromSeq) - 1; i >= 0; i-- {
				if activeChain[i].Role == "user" {
					userID = activeChain[i].ID
					break
				}
			}
			repl := &entries[0].Message
			if target.Role != "assistant" || !terminal(target.State) || repl.Role != "assistant" || userID == "" || repl.ReplyToMessageID != userID || (target.ReplyToMessageID != "" && target.ReplyToMessageID != userID) {
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `UPDATE messages
				SET origin_server_identifier=(SELECT server_identifier FROM conversations WHERE id=?1)
				WHERE conversation_id=?1 AND id=?2 AND origin_server_identifier=''`, id, target.ID); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(version_index),0)+1
				FROM messages
				WHERE conversation_id=?1 AND role='assistant' AND (parent_id=?2 OR reply_to_message_id=?2)`,
				id, userID).Scan(&repl.VersionIndex); err != nil {
				return err
			}
			if err := updateServer(ctx, tx, id, server); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE conversations SET active_leaf_message_id=? WHERE id=?", userID, id); err != nil {
				return err
			}
			if err := s.append(ctx, tx, id, entries); err != nil {
				return err
			}
		} else {
			if err := updateServer(ctx, tx, id, server); err != nil {
				return err
			}
			newParentID := ""
			if fromSeq > 0 {
				newParentID = activeChain[fromSeq-1].ID
			}
			if fromSeq == 0 {
				if _, err := tx.ExecContext(ctx, "DELETE FROM messages WHERE conversation_id=?", id); err != nil {
					return err
				}
			} else {
				_, err := tx.ExecContext(ctx, `WITH RECURSIVE doomed(id, depth) AS (
					SELECT ?2, 0
					UNION
					SELECT m.id, d.depth + 1
					FROM messages m
					JOIN doomed d ON m.conversation_id = ?1 AND (m.parent_id = d.id OR m.reply_to_message_id = d.id)
					WHERE d.depth < 65536
				)
				DELETE FROM messages WHERE conversation_id = ?1 AND id IN (SELECT id FROM doomed)`, id, target.ID)
				if err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, "UPDATE conversations SET active_leaf_message_id=? WHERE id=?", newParentID, id); err != nil {
				return err
			}
			if err := s.append(ctx, tx, id, entries); err != nil {
				return err
			}
		}
		if v, err = nextVersion(ctx, tx); err != nil {
			return err
		}
		return project(ctx, tx, id, v, now())
	})
	if err != nil {
		if _, committed := err.(*CleanupError); !committed {
			return 0, err
		}
	}
	return v, err
}

const conversationFields = `id,title,is_placeholder_title,server_identifier,system_prompt,model_id,reasoning_effort,web_search_enabled,version,created_at,updated_at,summary_text,message_count,last_message_at,last_message_state,pinned_at,coalesce(folder_id,'')`

type scanner interface{ Scan(...any) error }

func scanConversation(r scanner) (c Conversation, err error) {
	err = lookup(r.Scan(&c.ID, &c.Title, &c.IsPlaceholderTitle, &c.ServerIdentifier, &c.SystemPrompt, &c.ModelID, &c.ReasoningEffort, &c.WebSearchEnabled, &c.Version, &c.CreatedAt, &c.UpdatedAt, &c.SummaryText, &c.MessageCount, &c.LastMessageAt, &c.LastMessageState, &c.PinnedAt, &c.FolderID))
	return
}
func (s *ChatStore) List(ctx context.Context) (out []Conversation, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, "SELECT "+conversationFields+" FROM conversations ORDER BY pinned_at DESC,updated_at DESC,id")
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (Conversation, error) { return scanConversation(r) })
		return e
	})
	return
}
func (s *ChatStore) Read(ctx context.Context, id string) (Conversation, []Message, error) {
	c, ms, _, err := s.read(ctx, id, false)
	return c, ms, err
}
func (s *ChatStore) ReadWithVersions(ctx context.Context, id string) (Conversation, []Message, map[string][]ReplyVersion, error) {
	return s.read(ctx, id, true)
}
func (s *ChatStore) read(ctx context.Context, id string, withVersions bool) (Conversation, []Message, map[string][]ReplyVersion, error) {
	var versions map[string][]ReplyVersion
	var c Conversation
	var msgs []Message
	err := s.roTx(ctx, func(q sqlQueryer) error {
		var err error
		c, err = scanConversation(q.QueryRowContext(ctx, "SELECT "+conversationFields+" FROM conversations WHERE id=?", id))
		if err != nil {
			return err
		}
		var activeLeafID string
		if err = q.QueryRowContext(ctx, "SELECT active_leaf_message_id FROM conversations WHERE id=?", id).Scan(&activeLeafID); err != nil {
			return lookup(err)
		}
		msgs, err = loadActiveMessages(ctx, q, id, activeLeafID)
		if err != nil {
			return err
		}
		if withVersions {
			versions, err = listVersions(ctx, q, id)
			return err
		}
		return nil
	})
	if err != nil {
		return Conversation{}, nil, nil, err
	}
	return c, msgs, versions, nil
}

// Search completes after the streaming row is committed; update only its result,
// not its creation timestamp, attachments, attempts or chronological version.
func (s *ChatStore) SetReplySearch(ctx context.Context, id string, want int64, mid, status string, sources []Source) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		data, err := json.Marshal(sources)
		if err != nil {
			return err
		}
		var found string
		return lookup(tx.QueryRowContext(ctx, `UPDATE messages SET search_status=?,search_sources_json=?,updated_at=? WHERE conversation_id=? AND id=? AND state='streaming' RETURNING id`, status, string(data), now(), id, mid).Scan(&found))
	})
}
