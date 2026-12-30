package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Attachment struct {
	SHA256, MIMEType     string
	SizeBytes, CreatedAt int64
}

// With Data nil, reuse an existing verified reference by digest. With Data
// non-nil, SHA256 is an optional expected digest (required by import callers).
type Blob struct {
	SHA256, MIMEType string
	Data             io.Reader
}

func validDigest(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range []byte(v) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func (s *ChatStore) verify(a Attachment, out io.Writer) error {
	p := filepath.Join(s.dir, a.SHA256)
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return ErrAttachmentMissing
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() != a.SizeBytes {
		return ErrAttachmentCorrupt
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(hash, out), io.LimitReader(f, a.SizeBytes))
	if err != nil {
		return err
	}
	if n != a.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		return ErrAttachmentCorrupt
	}
	return nil
}
func (s *ChatStore) ReadAttachment(ctx context.Context, digest string) ([]byte, error) {
	if !validDigest(digest) {
		return nil, ErrInvalid
	}
	var buf bytes.Buffer
	err := s.serial(ctx, func() error {
		a, err := metadata(s.conn.QueryRowContext(ctx, attachmentSelect+" WHERE sha256=?", digest))
		if err != nil {
			return err
		}
		return s.verify(a, &buf)
	})
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const attachmentSelect = `SELECT sha256,mime_type,size_bytes,created_at FROM attachments`

func metadata(row *sql.Row) (a Attachment, err error) {
	err = lookup(row.Scan(&a.SHA256, &a.MIMEType, &a.SizeBytes, &a.CreatedAt))
	return
}
func (s *ChatStore) stage(ctx context.Context, tx *sql.Tx, b Blob) (string, error) {
	if b.SHA256 != "" && !validDigest(b.SHA256) {
		return "", ErrInvalid
	}
	if b.Data == nil {
		if b.SHA256 == "" {
			return "", ErrInvalid
		}
		a, err := metadata(tx.QueryRowContext(ctx, attachmentSelect+" WHERE sha256=?", b.SHA256))
		if err != nil {
			return "", err
		}
		if b.MIMEType != "" && b.MIMEType != a.MIMEType {
			return "", ErrConflict
		}
		return a.SHA256, s.verify(a, io.Discard)
	}
	if b.MIMEType == "" {
		return "", ErrInvalid
	}
	f, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, hash), b.Data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if b.SHA256 != "" && b.SHA256 != digest {
		return "", ErrAttachmentCorrupt
	}
	s.hit(AfterTempSync)
	path := filepath.Join(s.dir, digest)
	a := Attachment{digest, b.MIMEType, size, now()}
	existing, err := metadata(tx.QueryRowContext(ctx, attachmentSelect+" WHERE sha256=?", digest))
	switch {
	case err == nil:
		if existing.SizeBytes != size || existing.MIMEType != b.MIMEType {
			return "", ErrConflict
		}
		return digest, s.verify(existing, io.Discard)
	case !errors.Is(err, ErrNotFound):
		return "", err
	}
	switch err = s.verify(a, io.Discard); {
	case errors.Is(err, ErrAttachmentMissing):
		if err = os.Rename(f.Name(), path); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	}
	// Sync the directory entry too wherever directory fsync is supported.
	if runtime.GOOS != "windows" {
		d, err := os.Open(s.dir)
		if err != nil {
			return "", err
		}
		if err = errors.Join(d.Sync(), d.Close()); err != nil {
			return "", err
		}
	}
	s.hit(AfterRename)
	_, err = tx.ExecContext(ctx, "INSERT INTO attachments(sha256,mime_type,size_bytes,created_at) VALUES(?,?,?,?)", digest, b.MIMEType, size, a.CreatedAt)
	return digest, err
}

const pruneMetadata = `DELETE FROM attachments WHERE NOT EXISTS (SELECT 1 FROM message_attachments WHERE sha256=attachments.sha256) AND NOT EXISTS (SELECT 1 FROM reply_version_attachments WHERE sha256=attachments.sha256)`

// GC never follows unknown names or directories. Admission and SQLite's
// process lock are both held until the last unlink, including temp cleanup.
func (s *ChatStore) GC(ctx context.Context) error {
	return s.serial(ctx, func() error { return s.gc(ctx) })
}
func (s *ChatStore) gc(ctx context.Context) error {
	rows, err := s.conn.QueryContext(ctx, "SELECT sha256 FROM message_attachments UNION SELECT sha256 FROM reply_version_attachments")
	if err != nil {
		return err
	}
	hashes, err := collect(rows, func(r *sql.Rows) (v string, e error) { e = r.Scan(&v); return })
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, v := range hashes {
		live[v] = true
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		suffix, temp := strings.CutPrefix(name, ".pending-")
		temp = temp && suffix != "" && strings.Trim(suffix, "0123456789") == ""
		if !e.Type().IsRegular() || live[name] || (!validDigest(name) && !temp) {
			continue
		}
		if err = os.Remove(filepath.Join(s.dir, name)); err != nil {
			return err
		}
		s.hit(DuringGC)
	}
	return nil
}
