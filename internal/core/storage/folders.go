package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"strings"
)

type Folder struct {
	ID, Name                        string
	SortOrder, CreatedAt, UpdatedAt int64
}

const folderFields = "id,name,sort_order,created_at,updated_at"

func scanFolder(r scanner) (f Folder, err error) {
	err = lookup(r.Scan(&f.ID, &f.Name, &f.SortOrder, &f.CreatedAt, &f.UpdatedAt))
	return
}
func (s *ChatStore) CreateFolder(ctx context.Context, name string) (f Folder, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return f, ErrInvalid
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		at := now()
		f, e = scanFolder(tx.QueryRowContext(ctx, `INSERT INTO folders SELECT ?,?,coalesce(max(sort_order),0)+1,?,? FROM folders RETURNING `+folderFields, rand.Text(), name, at, at))
		return e
	})
	return
}
func (s *ChatStore) RenameFolder(ctx context.Context, id, name string) (f Folder, err error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return f, ErrInvalid
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		f, e = scanFolder(tx.QueryRowContext(ctx, `UPDATE folders SET name=?,updated_at=? WHERE id=? RETURNING `+folderFields, name, now(), id))
		return e
	})
	return
}
func (s *ChatStore) ListFolders(ctx context.Context) (out []Folder, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, `SELECT `+folderFields+` FROM folders ORDER BY sort_order,id`)
		if e != nil {
			return e
		}
		out, e = collect(rows, func(r *sql.Rows) (Folder, error) { return scanFolder(r) })
		return e
	})
	return
}

type RevisionChange struct {
	ID            string
	Before, After int64
}

func (s *ChatStore) DeleteFolder(ctx context.Context, id string) error {
	_, err := s.DeleteFolderRevisions(ctx, id)
	return err
}
func (s *ChatStore) DeleteFolderRevisions(ctx context.Context, id string) ([]RevisionChange, error) {
	var changes []RevisionChange
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var deleted string
		if err := tx.QueryRowContext(ctx, `DELETE FROM folders WHERE id=? RETURNING id`, id).Scan(&deleted); err != nil {
			return lookup(err)
		}
		rows, err := tx.QueryContext(ctx, `UPDATE conversations SET folder_id=NULL WHERE folder_id=? RETURNING id,version`, id)
		if err != nil {
			return err
		}
		changes, err = collect(rows, func(r *sql.Rows) (c RevisionChange, e error) { e = r.Scan(&c.ID, &c.Before); return })
		if err != nil {
			return err
		}
		for i := range changes {
			c := &changes[i]
			if c.After, err = nextVersion(ctx, tx); err != nil {
				return err
			}
			if err = project(ctx, tx, c.ID, c.After, now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return changes, nil
}
func (s *ChatStore) SetPinned(ctx context.Context, id string, want int64, pinned bool) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		var at int64
		if pinned {
			at = now()
		}
		_, err := tx.ExecContext(ctx, `UPDATE conversations SET pinned_at=? WHERE id=?`, at, id)
		return err
	})
}
func (s *ChatStore) MoveToFolder(ctx context.Context, id string, want int64, folderID string) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		if folderID != "" {
			var one int
			if err := tx.QueryRowContext(ctx, `SELECT 1 FROM folders WHERE id=?`, folderID).Scan(&one); err != nil {
				return lookup(err)
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE conversations SET folder_id=nullif(?,'') WHERE id=?`, folderID, id)
		return err
	})
}
func (s *ChatStore) SetWebSearch(ctx context.Context, id string, want int64, webSearch bool) (int64, error) {
	return s.mutate(ctx, id, want, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE conversations SET web_search_enabled=? WHERE id=?`, webSearch, id)
		return err
	})
}
