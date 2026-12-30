package migration_test

import (
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/storage"
)

// The store is closed before an independent connection injects damage. Test
// roots are disposable; no corruption/repair hooks exist in the product API.
func fixtureDB(t *testing.T, root string) *sql.DB {
	t.Helper()
	db, e := sql.Open("sqlite", filepath.Join(root, "chat.db"))
	must(t, e)
	t.Cleanup(func() { must(t, db.Close()) })
	return db
}

func TestRecoveryRollbackAndFTSRepair(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	a := storage.Attempt{ID: "a", State: "streaming", CreatedAt: 2}
	m := storage.Message{ID: "m", Role: "assistant", Progress: storage.Progress{State: "streaming", DisplayText: "partial", Attempts: []storage.Attempt{a}}}
	v := create(t, s, "c", storage.Entry{Message: m})
	must(t, s.Close())
	db := fixtureDB(t, root)
	var uv, drafts int
	var journal string
	must(t, db.QueryRow("SELECT user_version,journal_mode,(SELECT count(*) FROM sqlite_schema WHERE name LIKE '%draft%') FROM pragma_user_version,pragma_journal_mode").Scan(&uv, &journal, &drafts))
	if uv != 5 || journal != "wal" || drafts != 0 {
		t.Fatal(uv, journal, drafts)
	}
	_, e := db.Exec(`CREATE TRIGGER reject_recovery BEFORE UPDATE OF version ON conversations BEGIN SELECT raise(ABORT,'injected recovery failure'); END;`)
	must(t, e)
	must(t, db.Close())
	if _, e = storage.Open(ctx, root, storage.Options{}); e == nil {
		t.Fatal("ignored recovery failure")
	}
	db = fixtureDB(t, root)
	var msg, attempt, summary string
	var rev int64
	must(t, db.QueryRow(`SELECT m.state,a.state,c.last_message_state,c.version FROM conversations c JOIN messages m ON m.conversation_id=c.id JOIN attempts a ON a.message_id=m.id`).Scan(&msg, &attempt, &summary, &rev))
	if msg != "streaming" || attempt != "streaming" || summary != "streaming" || rev != v {
		t.Fatal("partial recovery commit", msg, attempt, summary, rev)
	}
	_, e = db.Exec(`DROP TRIGGER reject_recovery`)
	must(t, e)
	must(t, db.Close())
	s = open(t, root, storage.Options{})
	c, ms, e := s.Read(ctx, "c")
	must(t, e)
	recovered := ms[0].Attempts[0]
	if c.LastMessageState != "interrupted" || recovered.State != "interrupted" || recovered.DurationNS.Valid || recovered.TTFTNS.Valid {
		t.Fatal(c, ms)
	}
	must(t, s.Close())
	db = fixtureDB(t, root)
	_, e = db.Exec(`INSERT INTO body_fts(body_fts) VALUES('delete-all'); INSERT INTO title_fts(title_fts) VALUES('delete-all')`)
	must(t, e)
	must(t, db.Close())
	s = open(t, root, storage.Options{})
	hits(t, s, "partial")
	hits(t, s, "placeholder")
	if e = s.CheckSearch(ctx, false); e == nil {
		t.Fatal("content/index mismatch undetected")
	}
	must(t, s.CheckSearch(ctx, true))
	hits(t, s, "partial", "c")
	hits(t, s, "placeholder", "c")
	hits(t, s, `no" OR partial`)
}

func TestTailReplacementAndRecordFidelity(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	orig := storage.Conversation{ID: "thread", Title: "user title", ServerIdentifier: "https://example.invalid/prefix", SystemPrompt: "system", ModelID: "m", ReasoningEffort: "high", WebSearchEnabled: true, CreatedAt: 11, UpdatedAt: 19}
	one := entry("u", "user display", "shared", "old")
	one.Message.ExpandedPrompt = "expanded separately"
	one.Message.CreatedAt = 13
	a := storage.Attempt{ID: "previous", Protocol: "openAIChatCompletions", ModelID: "m", RequestedEffort: "high", AppliedEffort: "low", OmittedEffort: true, State: "failed", FailureKind: "rateLimited", FailureStatus: 429, SkippedEvent: true, Usage: storage.Usage{Input: 11, Output: 12, Reasoning: 13, Total: 23, CacheRead: 4, CacheWrite: 5}, CreatedAt: 14, CompletedAt: 15}
	m := storage.Message{ID: "a", Role: "assistant", ReplyToMessageID: "u", ModelID: "m", SearchStatus: "searchCompleted", SearchQuery: "q", SearchSources: []storage.Source{{Title: "source", URL: "https://example.invalid", Snippet: "snippet"}}, OmittedTurns: 1, OmittedMessages: 2, OmittedCharacters: 3, OmittedImages: 4, CreatedAt: 16, UpdatedAt: 17, Progress: storage.Progress{State: "interrupted", DisplayText: "oldword", Reasoning: "detail", Resolution: "downgrade", FailureKind: "streamInterrupted", Attempts: []storage.Attempt{a}}}
	v, e := s.Create(ctx, orig, one, storage.Entry{Message: m, Files: []storage.Blob{{Data: strings.NewReader("tail only"), MIMEType: "image/png"}, {SHA256: digest("shared")}}})
	must(t, e)
	got, ms, e := s.Read(ctx, orig.ID)
	must(t, e)
	orig.Version = v
	orig.MessageCount = 2
	orig.LastMessageAt = 16
	orig.LastMessageState = "interrupted"
	orig.SummaryText = "oldword"
	if got != orig || len(ms) != 2 || ms[0].ExpandedPrompt != "expanded separately" || len(ms[1].Attachments) != 2 || ms[1].Attachments[1].SHA256 != digest("shared") {
		t.Fatal(got, ms)
	}
	m.VersionIndex = 1
	m.Seq = 1
	ms[1].Attachments = nil
	if !reflect.DeepEqual(m, ms[1]) {
		t.Fatal(m, ms[1])
	}
	repl := entry("replacement", "newword")
	repl.Files = []storage.Blob{{SHA256: digest("shared")}}
	bad := repl
	bad.Message.ReplyToMessageID = "missing-id"
	if _, e = s.ReplaceTail(ctx, orig.ID, v, 1, bad); !errors.Is(e, storage.ErrInvalid) {
		t.Fatal(e)
	}
	hits(t, s, "oldword", "thread")
	blobIs(t, s, "tail only")
	_, e = s.ReplaceTail(ctx, orig.ID, v, 1, repl)
	must(t, e)
	hits(t, s, "oldword")
	hits(t, s, "newword", "thread")
	blobIs(t, s, "shared")
	assertFile(t, root, "tail only", false)
	got, ms, e = s.Read(ctx, orig.ID)
	must(t, e)
	if got.MessageCount != 2 || got.SummaryText != "newword" || ms[1].ID != "replacement" || ms[1].Seq != 1 {
		t.Fatal(got, ms)
	}
}

func TestMissingCatalogDoesNotCollectBlobs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "attachments")
	must(t, os.Mkdir(dir, 0700))
	path := filepath.Join(dir, digest("valuable"))
	must(t, os.WriteFile(path, []byte("valuable"), 0600))
	if _, e := storage.Open(t.Context(), root, storage.Options{}); !errors.Is(e, storage.ErrMissingCatalog) {
		t.Fatal(e)
	}
	assertFile(t, root, "valuable", true)
	if _, e := os.Stat(filepath.Join(root, "chat.db")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
}

func TestFutureWALNotCheckpointed(t *testing.T) {
	const key = "WP11_TEST_FUTURE_WAL_ROOT"
	if root := os.Getenv(key); root != "" {
		db := fixtureDB(t, root)
		_, e := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE future(content); INSERT INTO future VALUES(42); PRAGMA user_version=6")
		must(t, e)
		os.Exit(24)
	}
	root := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFutureWALNotCheckpointed$")
	cmd.Env = append(os.Environ(), key+"="+root)
	out, e := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(e, &exit) || exit.ExitCode() != 24 {
		t.Fatalf("child: %v %s", e, out)
	}
	files := func() []string {
		var out []string
		for _, suffix := range []string{"", "-wal"} {
			b, e := os.ReadFile(filepath.Join(root, "chat.db") + suffix)
			must(t, e)
			out = append(out, string(b))
		}
		return out
	}
	prev := files()
	if _, e := storage.Open(t.Context(), root, storage.Options{}); !errors.Is(e, storage.ErrSchemaVersion) {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(prev, files()) {
		t.Fatal("older store modified future WAL")
	}
}
