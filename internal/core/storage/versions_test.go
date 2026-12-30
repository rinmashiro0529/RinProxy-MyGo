package storage

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestReplyVersionsRoundTrip(t *testing.T) {
	ctx := t.Context()
	s, e := Open(ctx, t.TempDir(), Options{})
	requireOK(t, e)
	defer s.Close()
	q := Entry{Message: Message{ID: "q", Role: "user", Progress: Progress{State: "completed"}}}
	attempt := Attempt{
		ID: "at", Protocol: "openai", ModelID: "model", RequestedEffort: "high", AppliedEffort: "low", OmittedEffort: true,
		State: "stopped", FailureKind: "reason", FailureStatus: 418, SkippedEvent: true, Usage: Usage{1, 2, 3, ^uint64(0), 5, 6}, CreatedAt: 10, CompletedAt: 12,
		DurationNS: sql.NullInt64{Int64: 1500001, Valid: true}, TTFTNS: sql.NullInt64{Int64: 123, Valid: true},
	}
	a := Entry{Message: Message{ID: "a", Role: "assistant", ReplyToMessageID: "q", ExpandedPrompt: "expanded", ModelID: "original", OmittedTurns: 1, OmittedMessages: 2, OmittedCharacters: 3, OmittedImages: 4, CreatedAt: 10, UpdatedAt: 12, SearchQuery: "original query", SearchStatus: "ok", SearchSources: []Source{{Title: "title", URL: "url", Snippet: "snippet"}}, Progress: Progress{State: "stopped", DisplayText: "oldword", Reasoning: "detail", Resolution: "fallback", FailureKind: "reason", Attempts: []Attempt{attempt}}}, Files: []Blob{{MIMEType: "image/png", Data: strings.NewReader("example")}}}
	v, e := s.Create(ctx, Conversation{ID: "c", ServerIdentifier: "https://a.invalid"}, q, a)
	requireOK(t, e)
	_, original, e := s.Read(ctx, "c")
	requireOK(t, e)
	b := Entry{Message: Message{ID: "b", Role: "assistant", ReplyToMessageID: "q", Progress: Progress{State: "streaming", DisplayText: "newword"}}}
	v, e = s.ArchiveTailReply(ctx, "c", v, 1, "https://b.invalid", b)
	requireOK(t, e)
	if _, e = s.SelectReplyVersion(ctx, "c", v, "a"); !errors.Is(e, ErrReplyNotSelectable) {
		t.Fatal(e)
	}
	if _, e = s.ReadReplyVersion(ctx, "other", "a"); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	archived, e := s.ReadReplyVersion(ctx, "c", "a")
	requireOK(t, e)
	if !reflect.DeepEqual(archived.Message, original[1]) || archived.ServerIdentifier != "https://a.invalid" || !reflect.DeepEqual(archived.Attempts, []Attempt{attempt}) {
		t.Fatal(archived, original[1])
	}
	data, e := s.ReadAttachment(ctx, archived.Attachments[0].SHA256)
	requireOK(t, e)
	if string(data) != "example" {
		t.Fatal("archived blob lost")
	}
	v, e = s.Finish(ctx, "c", v, "b", Progress{State: "completed", DisplayText: "newword"})
	requireOK(t, e)
	_, second, e := s.Read(ctx, "c")
	requireOK(t, e)
	if second[1].VersionIndex != 2 {
		t.Fatal(second)
	}
	if _, e = s.SelectReplyVersion(ctx, "c", v-1, "a"); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	for _, target := range []string{"a", "b", "a"} {
		v, e = s.SelectReplyVersion(ctx, "c", v, target)
		requireOK(t, e)
		c, ms, e := s.Read(ctx, "c")
		requireOK(t, e)
		want := original[1]
		server := "https://a.invalid"
		if target == "b" {
			want = second[1]
			server = "https://b.invalid"
		}
		if !reflect.DeepEqual(ms[1], want) || c.ServerIdentifier != server {
			t.Fatal(ms[1], want, c)
		}
		hits, e := s.SearchConversations(ctx, want.DisplayText)
		requireOK(t, e)
		if len(hits) != 1 {
			t.Fatal(hits)
		}
		requireOK(t, s.CheckSearch(ctx, false))
	}
	b.Message.ID = "third"
	b.Message.State = "completed"
	v, e = s.ArchiveTailReply(ctx, "c", v, 1, "https://a.invalid", b)
	requireOK(t, e)
	_, ms, vs, e := s.ReadWithVersions(ctx, "c")
	requireOK(t, e)
	if ms[1].VersionIndex != 3 || !reflect.DeepEqual(vs["q"], []ReplyVersion{{ID: "a", Index: 1}, {ID: "b", Index: 2}}) {
		t.Fatal(ms[1], vs)
	}
	// A pre-v4 archive contains neither timing field. Rehydrate those same
	// attempts without synthesizing timing from their wall-clock dates.
	_, e = s.conn.ExecContext(ctx, `UPDATE attempts SET duration_ns=NULL,ttft_ns=NULL WHERE message_id='a'`)
	requireOK(t, e)
	legacy, e := s.ReadReplyVersion(ctx, "c", "a")
	requireOK(t, e)
	attempt.DurationNS, attempt.TTFTNS = sql.NullInt64{}, sql.NullInt64{}
	if !reflect.DeepEqual(legacy.Attempts, []Attempt{attempt}) {
		t.Fatal(legacy.Attempts)
	}
	v, e = s.SelectReplyVersion(ctx, "c", v, "a")
	requireOK(t, e)
	_, ms, e = s.Read(ctx, "c")
	requireOK(t, e)
	if !reflect.DeepEqual(ms[1].Attempts, legacy.Attempts) {
		t.Fatal(ms[1].Attempts)
	}
	q2 := q
	q2.Message.ID = "q2"
	v, e = s.Append(ctx, "c", v, q2)
	requireOK(t, e)
	// Schema v5 unlocks branch switching on finished historical turns; switching
	// to leaf sibling "b" activates [q, b], and switching back to "a" follows its
	// latest descendant leaf "q2" to restore [q, a, q2].
	if _, e = s.ReadReplyVersion(ctx, "c", "b"); e != nil {
		t.Fatal(e)
	}
	v, e = s.SelectReplyVersion(ctx, "c", v, "b")
	requireOK(t, e)
	_, ms, e = s.Read(ctx, "c")
	requireOK(t, e)
	if len(ms) != 2 || ms[1].ID != "b" {
		t.Fatal(ms)
	}
	v, e = s.SelectReplyVersion(ctx, "c", v, "a")
	requireOK(t, e)
	_, ms, e = s.Read(ctx, "c")
	requireOK(t, e)
	if len(ms) != 3 || ms[1].ID != "a" || ms[2].ID != "q2" {
		t.Fatal(ms)
	}
	_, e = s.ReplaceTail(ctx, "c", v, 0, q)
	requireOK(t, e)
	vs, e = s.ListReplyVersions(ctx, "c")
	requireOK(t, e)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	if _, e = s.ReadAttachment(ctx, archived.Attachments[0].SHA256); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
}
func TestConversationOrganization(t *testing.T) {
	ctx := t.Context()
	s, e := Open(ctx, t.TempDir(), Options{})
	requireOK(t, e)
	defer s.Close()
	v, e := s.Create(ctx, Conversation{ID: "a", SystemPrompt: "\n keep exactly \t"})
	requireOK(t, e)
	v, e = s.SetPinned(ctx, "a", v, true)
	requireOK(t, e)
	_, e = s.Create(ctx, Conversation{ID: "b", UpdatedAt: 1 << 60})
	requireOK(t, e)
	rows, e := s.List(ctx)
	requireOK(t, e)
	if rows[0].ID != "a" || rows[0].PinnedAt == 0 {
		t.Fatal(rows)
	}
	if _, e = s.SetPinned(ctx, "a", v-1, false); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	v, e = s.SetPinned(ctx, "a", v, false)
	requireOK(t, e)
	rows, e = s.List(ctx)
	requireOK(t, e)
	if rows[0].ID != "b" {
		t.Fatal(rows)
	}
	if _, e = s.CreateFolder(ctx, " \n"); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	f, e := s.CreateFolder(ctx, "first")
	requireOK(t, e)
	g, e := s.CreateFolder(ctx, "second")
	requireOK(t, e)
	f, e = s.RenameFolder(ctx, f.ID, "renamed")
	requireOK(t, e)
	fs, e := s.ListFolders(ctx)
	requireOK(t, e)
	if !reflect.DeepEqual(fs, []Folder{f, g}) {
		t.Fatal(fs)
	}
	if _, e = s.MoveToFolder(ctx, "a", v, "missing"); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	for _, fid := range []string{f.ID, "", g.ID} {
		v, e = s.MoveToFolder(ctx, "a", v, fid)
		requireOK(t, e)
		c, _, e := s.Read(ctx, "a")
		requireOK(t, e)
		if c.FolderID != fid {
			t.Fatal(c)
		}
	}
	v, e = s.SetWebSearch(ctx, "a", v, true)
	requireOK(t, e)
	requireOK(t, s.DeleteFolder(ctx, g.ID))
	c, _, e := s.Read(ctx, "a")
	requireOK(t, e)
	if c.FolderID != "" || c.Version <= v || !c.WebSearchEnabled || c.SystemPrompt != "\n keep exactly \t" {
		t.Fatal(c)
	}
	if e = s.DeleteFolder(ctx, g.ID); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if _, e = s.MoveToFolder(ctx, "a", v, f.ID); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
}
