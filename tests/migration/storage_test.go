package migration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"cpa-quota-mygo/internal/core/storage"
	_ "modernc.org/sqlite"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func digest(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
func entry(id, text string, files ...string) storage.Entry {
	e := storage.Entry{Message: storage.Message{ID: id, Role: "user", Progress: storage.Progress{State: "completed", DisplayText: text}}}
	for _, v := range files {
		e.Files = append(e.Files, storage.Blob{MIMEType: "image/png", Data: strings.NewReader(v)})
	}
	return e
}
func create(t *testing.T, s *storage.ChatStore, id string, entries ...storage.Entry) int64 {
	t.Helper()
	v, e := s.Create(t.Context(), storage.Conversation{ID: id, Title: "placeholder", IsPlaceholderTitle: true}, entries...)
	must(t, e)
	return v
}
func hits(t *testing.T, s *storage.ChatStore, text string, ids ...string) {
	t.Helper()
	got, e := s.SearchConversations(t.Context(), text)
	must(t, e)
	if !slices.Equal(got, ids) {
		t.Fatalf("search %q: got %v want %v", text, got, ids)
	}
}
func assertFile(t *testing.T, root, text string, exists bool) {
	t.Helper()
	_, err := os.Stat(filepath.Join(root, "attachments", digest(text)))
	if (exists && err != nil) || (!exists && !errors.Is(err, os.ErrNotExist)) {
		t.Fatalf("blob %q want exists=%v, stat=%v", text, exists, err)
	}
}
func blobIs(t *testing.T, s *storage.ChatStore, text string) {
	t.Helper()
	b, e := s.ReadAttachment(t.Context(), digest(text))
	must(t, e)
	if string(b) != text {
		t.Fatal("wrong verified bytes")
	}
}
func TestDeathAtMediaBoundaries(t *testing.T) {
	const rootEnv = "WP11_TEST_CRASH_ROOT"
	const pointEnv = "WP11_TEST_CRASH_POINT"
	if root := os.Getenv(rootEnv); root != "" {
		p := storage.FaultPoint(os.Getenv(pointEnv))
		armed := false
		s := open(t, root, storage.Options{Fault: func(got storage.FaultPoint) {
			if armed && got == p {
				os.Exit(23)
			}
		}})
		v := create(t, s, "stream")
		a := storage.Attempt{ID: "previous", State: "failed", FailureKind: "requestRejected", CompletedAt: 4}
		b := storage.Attempt{ID: "current", State: "streaming", Protocol: "anthropicMessages", ModelID: "claude", Usage: storage.Usage{Input: math.MaxUint64, Output: 3}}
		prog := storage.Progress{State: "streaming", DisplayText: "initial", Attempts: []storage.Attempt{a, b}}
		v, e := s.Append(t.Context(), "stream", v, storage.Entry{Message: storage.Message{ID: "answer", Role: "assistant", Progress: prog}})
		must(t, e)
		prog.DisplayText = "persisted checkpoint"
		prog.Reasoning = "partial reasoning"
		_, e = s.Checkpoint(t.Context(), "stream", v, "answer", prog)
		must(t, e)
		c, _, e := s.Read(t.Context(), "drop")
		must(t, e)
		armed = true
		switch p {
		case storage.AfterTempSync, storage.AfterRename:
			_, e = s.Append(t.Context(), "drop", c.Version, entry("uncommitted", "ghostword", "ghost"))
			must(t, e)
		case storage.AfterCommit, storage.DuringGC:
			must(t, s.Delete(t.Context(), "drop", c.Version))
		}
		t.Fatal("fault point not reached")
	}
	for _, point := range []storage.FaultPoint{storage.AfterTempSync, storage.AfterRename, storage.AfterCommit, storage.DuringGC} {
		t.Run(string(point), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "db # %")
			s := open(t, root, storage.Options{})
			create(t, s, "keep", entry("kept", "stableword", "shared"))
			create(t, s, "drop", entry("dropped", "discardword", "shared", "unreferenced-a", "unreferenced-b"))
			must(t, s.Close())
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDeathAtMediaBoundaries$")
			cmd.Env = append(os.Environ(), rootEnv+"="+root, pointEnv+"="+string(point))
			out, e := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 23 {
				t.Fatalf("child: %v %s", e, out)
			}
			wal, e := os.Stat(filepath.Join(root, "chat.db-wal"))
			if e != nil || wal.Size() == 0 {
				t.Fatal("missing active WAL", e)
			}
			temps, e := filepath.Glob(filepath.Join(root, "attachments", ".pending-*"))
			must(t, e)
			if (len(temps) == 1) != (point == storage.AfterTempSync) {
				t.Fatalf("unexpected staging files %v", temps)
			}
			assertFile(t, root, "ghost", point == storage.AfterRename)
			deleted := point == storage.AfterCommit || point == storage.DuringGC
			for _, v := range []string{"shared", "unreferenced-a", "unreferenced-b"} {
				if point != storage.DuringGC || v == "shared" {
					assertFile(t, root, v, true)
				}
			}
			if point == storage.DuringGC {
				files, e := os.ReadDir(filepath.Join(root, "attachments"))
				must(t, e)
				if len(files) != 2 {
					t.Fatalf("GC did not stop after first unlink: %v", files)
				}
			}
			s = open(t, root, storage.Options{})
			c, msgs, e := s.Read(t.Context(), "stream")
			must(t, e)
			if c.LastMessageState != "interrupted" || c.SummaryText != "persisted checkpoint" || c.MessageCount != 1 || len(msgs) != 1 {
				t.Fatal(c, msgs)
			}
			m := msgs[0]
			if m.State != "interrupted" || m.FailureKind != "generationInterrupted" || m.Reasoning != "partial reasoning" || len(m.Attempts) != 2 {
				t.Fatal(m)
			}
			if a, b := m.Attempts[0], m.Attempts[1]; a.State != "failed" || a.CompletedAt != 4 || b.State != "interrupted" || b.FailureKind != "generationInterrupted" || b.CompletedAt == 0 || b.Usage.Input != math.MaxUint64 || b.Usage.Output != 3 {
				t.Fatal(m.Attempts)
			}
			temps, e = filepath.Glob(filepath.Join(root, "attachments", ".pending-*"))
			must(t, e)
			if len(temps) != 0 {
				t.Fatal(temps)
			}
			assertFile(t, root, "ghost", false)
			blobIs(t, s, "shared")
			_, kept, e := s.Read(t.Context(), "keep")
			must(t, e)
			if len(kept) != 1 || len(kept[0].Attachments) != 1 || kept[0].Attachments[0].SHA256 != digest("shared") {
				t.Fatal(kept)
			}
			_, dropped, e := s.Read(t.Context(), "drop")
			if deleted {
				if !errors.Is(e, storage.ErrNotFound) {
					t.Fatal(e)
				}
				hits(t, s, "discardword")
			} else {
				must(t, e)
				if len(dropped) != 1 || len(dropped[0].Attachments) != 3 {
					t.Fatal(dropped)
				}
				hits(t, s, "discardword", "drop")
			}
			assertFile(t, root, "unreferenced-a", !deleted)
			assertFile(t, root, "unreferenced-b", !deleted)
			hits(t, s, "stableword", "keep")
			hits(t, s, "persisted checkpoint", "stream")
			hits(t, s, "initial")
			hits(t, s, "ghostword")
			must(t, s.CheckSearch(t.Context(), false))
			must(t, s.Close())
			s = open(t, root, storage.Options{})
			again, _, e := s.Read(t.Context(), "stream")
			must(t, e)
			if again.Version != c.Version {
				t.Fatal("recovery was not idempotent")
			}
		})
	}
}

func TestBadBlobIsIsolated(t *testing.T) {
	for _, kind := range []string{"missing", "truncated", "same size"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			s := open(t, root, storage.Options{})
			create(t, s, "a", entry("ma", "bad image", "aaaa"))
			create(t, s, "b", entry("mb", "valid image", "bbbb"))
			p := filepath.Join(root, "attachments", digest("aaaa"))
			want := storage.ErrAttachmentCorrupt
			switch kind {
			case "missing":
				must(t, os.Remove(p))
				want = storage.ErrAttachmentMissing
			case "truncated":
				must(t, os.WriteFile(p, []byte("a"), 0600))
			default:
				must(t, os.WriteFile(p, []byte("xxxx"), 0600))
			}
			must(t, s.Close())
			s = open(t, root, storage.Options{})
			b, e := s.ReadAttachment(t.Context(), digest("aaaa"))
			if b != nil || !errors.Is(e, want) {
				t.Fatal(b, e)
			}
			blobIs(t, s, "bbbb")
			hits(t, s, "valid image", "b")
			_, m, e := s.Read(t.Context(), "a")
			must(t, e)
			if len(m) != 1 || len(m[0].Attachments) != 1 {
				t.Fatal("lost damaged reference")
			}
		})
	}
}

func TestVersionsRefuseLateWrites(t *testing.T) {
	ctx := t.Context()
	s := open(t, t.TempDir(), storage.Options{})
	e := storage.Entry{Message: storage.Message{ID: "answer", Role: "assistant", Progress: storage.Progress{State: "streaming"}}}
	v := create(t, s, "c", e)
	manual, err := s.Rename(ctx, "c", v, "manual title")
	must(t, err)
	for _, expected := range []int64{v, manual} {
		if _, e := s.AutoTitle(ctx, "c", expected, "clobber"); !errors.Is(e, storage.ErrConflict) {
			t.Fatal(e)
		}
	}
	partial := storage.Progress{State: "streaming", DisplayText: "drafted response"}
	final := storage.Progress{State: "completed", DisplayText: "approved"}
	if _, err = s.Checkpoint(ctx, "c", v, "answer", partial); !errors.Is(err, storage.ErrConflict) {
		t.Fatal(err)
	}
	if _, err = s.Finish(ctx, "c", v, "answer", final); !errors.Is(err, storage.ErrConflict) {
		t.Fatal(err)
	}
	v, err = s.Finish(ctx, "c", manual, "answer", final)
	must(t, err)
	if _, err = s.Checkpoint(ctx, "c", v, "answer", partial); !errors.Is(err, storage.ErrConflict) {
		t.Fatal(err)
	}
	hits(t, s, "approved", "c")
	hits(t, s, "manual title", "c")
	hits(t, s, "placeholder")
	must(t, s.Delete(ctx, "c", v))
	for range 12 {
		_, a := s.Checkpoint(ctx, "c", v, "answer", partial)
		_, b := s.AutoTitle(ctx, "c", v, "late")
		_, c := s.Finish(ctx, "c", v, "answer", final)
		for _, e := range []error{a, b, c} {
			if !errors.Is(e, storage.ErrNotFound) {
				t.Fatal(e)
			}
		}
	}
	l, err := s.List(ctx)
	must(t, err)
	if len(l) != 0 {
		t.Fatal(l)
	}
	hits(t, s, "approved")
	hits(t, s, "manual title")
	reused := create(t, s, "c", e)
	if _, err = s.AutoTitle(ctx, "c", v, "old generation"); !errors.Is(err, storage.ErrConflict) {
		t.Fatal(err)
	}
	_, err = s.AutoTitle(ctx, "c", reused, "new generation")
	must(t, err)
	hits(t, s, "new generation", "c")
}

func TestSingleWriterAndActiveBlob(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	paused, resume := make(chan struct{}), make(chan struct{})
	s := open(t, root, storage.Options{Fault: func(p storage.FaultPoint) {
		if p == storage.AfterTempSync {
			close(paused)
			<-resume
		}
	}})
	v := create(t, s, "c")
	appendDone := make(chan error, 1)
	go func() { _, e := s.Append(ctx, "c", v, entry("m", "body", "live")); appendDone <- e }()
	<-paused
	other, e := storage.Open(ctx, root, storage.Options{})
	if e == nil {
		close(resume)
		other.Close()
		t.Fatal("second owner recovered a live store")
	}
	gcDone := make(chan error, 1)
	go func() { gcDone <- s.GC(ctx) }()
	close(resume)
	must(t, <-appendDone)
	must(t, <-gcDone)
	blobIs(t, s, "live")
	c, _, e := s.Read(ctx, "c")
	must(t, e)
	var wg sync.WaitGroup
	results := make(chan error, 32)
	for i := range 32 {
		wg.Go(func() { _, e := s.Append(ctx, "c", c.Version, entry(fmt.Sprint(i), "concurrent")); results <- e })
	}
	wg.Wait()
	close(results)
	wins := 0
	for e := range results {
		if e == nil {
			wins++
		} else if !errors.Is(e, storage.ErrConflict) {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatal(wins)
	}
	c, _, e = s.Read(ctx, "c")
	must(t, e)
	if c.MessageCount != 2 {
		t.Fatal(c)
	}
}

func TestInsertRecordsRollbackAndLibrary(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	l, e := s.ReadLibrary(ctx)
	must(t, e)
	if l.Settings != nil {
		t.Fatal("invented persisted settings")
	}
	mem := storage.Memory{ID: "mem", Content: "remember", Pinned: true, Enabled: true, CreatedAt: 4, UpdatedAt: 5}
	skill := storage.Skill{ID: "s", Command: " / Te ST", Name: "name", Template: "template", Enabled: true, CreatedAt: 1, UpdatedAt: 2}
	a := storage.ModelPreference{ServerIdentifier: "https://a.invalid", ModelID: "model A", ReasoningEffort: "off"}
	b := storage.ModelPreference{ServerIdentifier: "https://b.invalid", ModelID: "model B", ReasoningEffort: "high"}
	lib := storage.Library{Settings: &storage.Settings{MemoryEnabled: true, GlobalRules: "rules", SearchProvider: "serpAPI"}, Memories: []storage.Memory{mem}, Skills: []storage.Skill{skill}}
	must(t, s.SaveLibrary(ctx, lib))
	must(t, s.SavePreference(ctx, a))
	must(t, s.SavePreference(ctx, b))
	a.ModelID = "updated"
	must(t, s.SavePreference(ctx, a))
	duplicate := skill
	duplicate.Command = "TEST"
	duplicate.ID = "other"
	colliding := lib
	colliding.Skills = append([]storage.Skill{skill}, duplicate)
	if e = s.SaveLibrary(ctx, colliding); !errors.Is(e, storage.ErrConflict) {
		t.Fatal(e)
	}
	bad := lib
	bad.Settings = &storage.Settings{SearchProvider: "unknown private configuration"}
	if e = s.SaveLibrary(ctx, bad); !errors.Is(e, storage.ErrInvalid) {
		t.Fatal(e)
	}
	if e = s.SavePreference(ctx, storage.ModelPreference{ServerIdentifier: "https://bad.invalid/?key=no"}); !errors.Is(e, storage.ErrInvalid) {
		t.Fatal(e)
	}
	one := entry("m1", "unique import", "bytes")
	one.Files[0].SHA256 = digest("bytes")
	batch := storage.Records{Transcripts: []storage.Transcript{{Conversation: storage.Conversation{ID: "i"}, Entries: []storage.Entry{one}}}, Preferences: []storage.ModelPreference{b}}
	if e = s.InsertRecords(ctx, batch); !errors.Is(e, storage.ErrConflict) {
		t.Fatal(e)
	}
	hits(t, s, "unique import")
	assertFile(t, root, "bytes", true)
	must(t, s.GC(ctx))
	assertFile(t, root, "bytes", false)
	for _, hash := range []string{"../escape", strings.ToUpper(digest("bytes")), digest("different")} {
		one.Files[0] = storage.Blob{SHA256: hash, MIMEType: "image/png", Data: strings.NewReader("bytes")}
		batch.Preferences = nil
		e = s.InsertRecords(ctx, batch)
		if !errors.Is(e, storage.ErrInvalid) && !errors.Is(e, storage.ErrAttachmentCorrupt) {
			t.Fatal(e)
		}
		if got, e := s.ReadAttachment(ctx, hash); len(got) != 0 || e == nil {
			t.Fatal("unverified reference accepted")
		}
	}
	one.Files[0] = storage.Blob{SHA256: digest("bytes"), MIMEType: "image/png", Data: bytes.NewBufferString("bytes")}
	must(t, s.InsertRecords(ctx, batch))
	blobIs(t, s, "bytes")
	hits(t, s, "unique import", "i")
	must(t, s.Close())
	s = open(t, root, storage.Options{})
	l, e = s.ReadLibrary(ctx)
	must(t, e)
	skill.Command = "test"
	lib.Skills = []storage.Skill{skill}
	if !reflect.DeepEqual(lib, l) {
		t.Fatal(l)
	}
	p, e := s.Preferences(ctx)
	must(t, e)
	if !reflect.DeepEqual(p, []storage.ModelPreference{a, b}) {
		t.Fatal(p)
	}
	must(t, s.CheckSearch(ctx, true))
	hits(t, s, "unique import", "i")
}

func open(t *testing.T, root string, opts storage.Options) *storage.ChatStore {
	t.Helper()
	s, err := storage.Open(t.Context(), root, opts)
	must(t, err)
	t.Cleanup(func() { must(t, s.Close()) })
	return s
}

func TestFutureVersionUntouched(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "chat.db")
	db, err := sql.Open("sqlite", p)
	must(t, err)
	_, err = db.Exec(`CREATE TABLE future_only(content); INSERT INTO future_only VALUES('preserve'); PRAGMA user_version=27`)
	must(t, err)
	must(t, db.Close())
	before, err := os.ReadFile(p)
	must(t, err)
	_, err = storage.Open(context.Background(), root, storage.Options{})
	if !errors.Is(err, storage.ErrSchemaVersion) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(p)
	must(t, err)
	entries, err := os.ReadDir(root)
	must(t, err)
	if string(before) != string(after) || len(entries) != 1 {
		t.Fatal("opening a future schema changed the store")
	}
}
