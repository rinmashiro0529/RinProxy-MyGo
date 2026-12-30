package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"

	"cpa-quota-mygo/internal/core/domain"
)

type Memory struct {
	ID, Content          string
	Pinned, Enabled      bool
	CreatedAt, UpdatedAt int64
}
type Skill struct {
	ID, Command, Name, Template string
	Enabled                     bool
	CreatedAt, UpdatedAt        int64
}
type Settings struct {
	GlobalRules, SearchProvider string
	MemoryEnabled               bool
}
type Library struct {
	Settings *Settings
	Memories []Memory
	Skills   []Skill
}
type ModelPreference struct{ ServerIdentifier, ModelID, ReasoningEffort string }

func validServer(id string) bool {
	// Parse as a management endpoint so an identifier whose literal final
	// component is itself /v0/management is not normalized twice.
	server, err := domain.NewCPAServer(id + "/v0/management")
	return err == nil && server.Identifier() == id
}
func command(raw string) (string, error) {
	v := strings.ToLower(strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(raw), "/")), ""))
	if v == "" || strings.ContainsAny(v, `/\`) || strings.ContainsFunc(v, unicode.IsControl) {
		return "", ErrInvalid
	}
	return v, nil
}
func insertLibrary(ctx context.Context, tx *sql.Tx, l Library) error {
	if v := l.Settings; v != nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings(id,global_rules,memory_enabled,search_provider) VALUES(1,?,?,?)", v.GlobalRules, v.MemoryEnabled, v.SearchProvider); err != nil {
			return err
		}
	}
	for _, m := range l.Memories {
		if _, err := tx.ExecContext(ctx, "INSERT INTO memories(id,content,pinned,enabled,created_at,updated_at) VALUES(?,?,?,?,?,?)", m.ID, m.Content, m.Pinned, m.Enabled, m.CreatedAt, m.UpdatedAt); err != nil {
			return err
		}
	}
	for _, sk := range l.Skills {
		cmd, err := command(sk.Command)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO skills(id,command,name,template,enabled,created_at,updated_at) VALUES(?,?,?,?,?,?,?)", sk.ID, cmd, sk.Name, sk.Template, sk.Enabled, sk.CreatedAt, sk.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}

// SaveLibrary replaces one explicit settings/library snapshot atomically. Nil
// settings is reserved for "never configured" on read, not a reset command.
func (s *ChatStore) SaveLibrary(ctx context.Context, l Library) error {
	if l.Settings == nil {
		return ErrInvalid
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM settings; DELETE FROM memories; DELETE FROM skills"); err != nil {
			return err
		}
		return insertLibrary(ctx, tx, l)
	})
}
func (s *ChatStore) ReadLibrary(ctx context.Context) (Library, error) {
	var l Library
	err := s.roTx(ctx, func(q sqlQueryer) error {
		var v Settings
		err := q.QueryRowContext(ctx, "SELECT global_rules,memory_enabled,search_provider FROM settings WHERE id=1").Scan(&v.GlobalRules, &v.MemoryEnabled, &v.SearchProvider)
		switch {
		case err == nil:
			l.Settings = &v
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		rows, err := q.QueryContext(ctx, "SELECT id,content,pinned,enabled,created_at,updated_at FROM memories ORDER BY pinned DESC,created_at,id")
		if err != nil {
			return err
		}
		l.Memories, err = collect(rows, func(r *sql.Rows) (m Memory, e error) {
			e = r.Scan(&m.ID, &m.Content, &m.Pinned, &m.Enabled, &m.CreatedAt, &m.UpdatedAt)
			return
		})
		if err != nil {
			return err
		}
		rows, err = q.QueryContext(ctx, "SELECT id,command,name,template,enabled,created_at,updated_at FROM skills ORDER BY command")
		if err != nil {
			return err
		}
		l.Skills, err = collect(rows, func(r *sql.Rows) (v Skill, e error) {
			e = r.Scan(&v.ID, &v.Command, &v.Name, &v.Template, &v.Enabled, &v.CreatedAt, &v.UpdatedAt)
			return
		})
		return err
	})
	if err != nil {
		return Library{}, err
	}
	return l, nil
}

const insertPref = `INSERT INTO server_model_preferences(server_identifier,model_id,reasoning_effort) VALUES(?,?,?)`

func (s *ChatStore) SavePreference(ctx context.Context, p ModelPreference) error {
	if !validServer(p.ServerIdentifier) {
		return ErrInvalid
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, insertPref+" ON CONFLICT(server_identifier) DO UPDATE SET model_id=excluded.model_id,reasoning_effort=excluded.reasoning_effort", p.ServerIdentifier, p.ModelID, p.ReasoningEffort)
		return err
	})
}
func (s *ChatStore) Preferences(ctx context.Context) (out []ModelPreference, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, "SELECT server_identifier,model_id,reasoning_effort FROM server_model_preferences ORDER BY server_identifier")
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (p ModelPreference, e error) {
			e = r.Scan(&p.ServerIdentifier, &p.ModelID, &p.ReasoningEffort)
			return
		})
		return e
	})
	return
}

type Transcript struct {
	Conversation Conversation
	Entries      []Entry
}
type Records struct {
	Transcripts []Transcript
	Library     Library
	Preferences []ModelPreference
}

// InsertRecords is the insert-only transaction for WP-16's preflighted
// logical batch. The package parser, consent and replay comparison are NOT
// delegated to SQLite. No raw SQL, secret store or arbitrary paths cross it.
func (s *ChatStore) InsertRecords(ctx context.Context, b Records) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		for _, t := range b.Transcripts {
			for _, entry := range t.Entries {
				if entry.Message.State == "streaming" {
					return ErrInvalid
				}
				for _, blob := range entry.Files {
					if !validDigest(blob.SHA256) {
						return ErrInvalid
					}
				}
			}
			v, err := nextVersion(ctx, tx)
			if err != nil {
				return err
			}
			if err = s.create(ctx, tx, t.Conversation, t.Entries, v); err != nil {
				return err
			}
		}
		if err := insertLibrary(ctx, tx, b.Library); err != nil {
			return err
		}
		for _, p := range b.Preferences {
			if !validServer(p.ServerIdentifier) {
				return ErrInvalid
			}
			if _, err := tx.ExecContext(ctx, insertPref, p.ServerIdentifier, p.ModelID, p.ReasoningEffort); err != nil {
				return err
			}
		}
		return nil
	})
}
