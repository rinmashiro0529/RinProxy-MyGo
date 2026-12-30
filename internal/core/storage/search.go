package storage

import (
	"context"
	"database/sql"
	"strings"
)

// SearchConversations returns matching conversation IDs, not an executable
// FTS expression. A title match and several body matches count only once.
func (s *ChatStore) SearchConversations(ctx context.Context, text string) (ids []string, err error) {
	if strings.ContainsRune(text, 0) {
		return nil, ErrInvalid
	}
	phrase := `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, `WITH RECURSIVE
		 matched_msgs(conversation_id, msg_id) AS (
		   SELECT conversation_id, id FROM messages WHERE rowid IN (SELECT rowid FROM body_fts WHERE body_fts MATCH ?2)
		 ),
		 active_chain(conversation_id, msg_id, parent_id, step) AS (
		   SELECT c.id, m.id, coalesce(m.parent_id,''), 0
		   FROM conversations c
		   JOIN messages m ON m.conversation_id = c.id AND m.id = c.active_leaf_message_id
		   WHERE c.id IN (SELECT DISTINCT conversation_id FROM matched_msgs)
		   UNION ALL
		   SELECT a.conversation_id, p.id, coalesce(p.parent_id,''), a.step + 1
		   FROM active_chain a
		   JOIN messages p ON p.conversation_id = a.conversation_id AND p.id = a.parent_id
		   WHERE a.parent_id <> '' AND a.step < 65536
		 )
		 SELECT id FROM conversations WHERE rowid IN (SELECT rowid FROM title_fts WHERE title_fts MATCH ?1)
		 UNION
		 SELECT m.conversation_id FROM matched_msgs m JOIN active_chain a ON a.conversation_id = m.conversation_id AND a.msg_id = m.msg_id
		 ORDER BY 1 LIMIT 100`, phrase, phrase)
		if e != nil {
			return e
		}
		ids, e = collect(rows, func(r *sql.Rows) (id string, e error) { e = r.Scan(&id); return })
		return e
	})
	return
}

// CheckSearch compares both external-content indexes against their source
// rows (FTS5 rank=1). An explicit repair and its check commit together.
func (s *ChatStore) CheckSearch(ctx context.Context, rebuild bool) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		for _, index := range []string{"title_fts", "body_fts"} {
			if rebuild {
				if _, err := tx.ExecContext(ctx, "INSERT INTO "+index+"("+index+") VALUES('rebuild')"); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO "+index+"("+index+",rank) VALUES('integrity-check',1)"); err != nil {
				return err
			}
		}
		return nil
	})
}
