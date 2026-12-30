package storage

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestWebSearchConfigIsolationAndRevision(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	s, err := Open(ctx, root, Options{})
	requireOK(t, err)
	defer s.Close()
	cfg, found, err := s.ReadWebSearchConfig(ctx)
	requireOK(t, err)
	if found || cfg.Mode != "quick" || cfg.MaxRounds != 6 || cfg.Revision != 0 {
		t.Fatal(cfg, found)
	}
	cfg.Mode = "agent"
	cfg.MaxRounds = 10
	cfg.SearchChain = []string{"next", "exa", "next"}
	cfg.FetchChain = []string{"exa", "exa"}
	if _, err = s.SaveWebSearchConfig(ctx, cfg, 1); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	cfg, err = s.SaveWebSearchConfig(ctx, cfg, 0)
	requireOK(t, err)
	if cfg.Revision != 1 || cfg.UpdatedAt <= 0 || !slices.Equal(cfg.SearchChain, []string{"next", "exa"}) || !slices.Equal(cfg.FetchChain, []string{"exa"}) {
		t.Fatal(cfg)
	}
	l, err := s.ReadLibrary(ctx)
	requireOK(t, err)
	if l.Settings != nil || len(l.Skills) != 0 {
		t.Fatal("disabled default skill fallback", l)
	}
	settings := Settings{GlobalRules: "keep", SearchProvider: "brave", MemoryEnabled: true}
	l.Settings = &settings
	requireOK(t, s.SaveLibrary(ctx, l))
	old := cfg
	cfg.Mode = "quick"
	cfg.MaxRounds = 1
	cfg.FetchChain = nil
	cfg, err = s.SaveWebSearchConfig(ctx, cfg, 1)
	requireOK(t, err)
	if cfg.Revision != 2 || len(cfg.FetchChain) != 0 {
		t.Fatal(cfg)
	}
	for _, stale := range []int64{-1, 0, 1, 3} {
		if _, err = s.SaveWebSearchConfig(ctx, old, stale); !errors.Is(err, ErrConflict) {
			t.Fatal(stale, err)
		}
	}
	for _, edit := range []func(*WebSearchConfig){func(c *WebSearchConfig) { c.Mode = "unknown" }, func(c *WebSearchConfig) { c.MaxRounds = 0 }, func(c *WebSearchConfig) { c.MaxRounds = 11 }, func(c *WebSearchConfig) { c.SearchChain = []string{""} }, func(c *WebSearchConfig) { c.FetchChain = []string{"exa/key"} }, func(c *WebSearchConfig) { c.SearchChain = make([]string, 9) }} {
		invalid := cfg
		edit(&invalid)
		if _, err = s.SaveWebSearchConfig(ctx, invalid, 2); !errors.Is(err, ErrInvalid) {
			t.Fatal(invalid, err)
		}
	}
	read, err := s.ReadLibrary(ctx)
	requireOK(t, err)
	if !reflect.DeepEqual(l, read) {
		t.Fatal(l, read)
	}
	requireOK(t, s.SaveLibrary(ctx, l))
	requireOK(t, s.Close())
	s, err = Open(ctx, root, Options{})
	requireOK(t, err)
	defer s.Close()
	got, found, err := s.ReadWebSearchConfig(ctx)
	requireOK(t, err)
	if !found || !reflect.DeepEqual(got, cfg) {
		t.Fatal(got, cfg)
	}
}

func TestToolHistoryAcrossCheckpointsAndVersionSelection(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir(), Options{})
	requireOK(t, err)
	defer s.Close()
	zero := int64(0)
	step := ToolStep{ID: "lookup", Kind: "search", Target: "topic", Provider: "one", Reason: "completed", SourceCount: 1, Chars: 52, ElapsedMs: 71}
	fetch := ToolStep{ID: "read", Kind: "fetch", Target: "example.invalid", Provider: "two", Reason: "completed", Chars: 150, ElapsedMs: 57, CostMicros: &zero}
	src := Source{Title: "one", URL: "https://example.invalid/doc", Snippet: "excerpt", ID: 1, Provider: "two", Fetched: true, Published: "2026-06-01"}
	q := Entry{Message: Message{ID: "q", Role: "user", Progress: Progress{State: "completed"}}}
	a := Entry{Message: Message{ID: "a", Role: "assistant", ReplyToMessageID: "q", SearchStatus: "ok", SearchQuery: "topic", SearchSources: []Source{src}, Progress: Progress{State: "streaming", ToolSteps: []ToolStep{step}, LastInputTokens: "55"}}}
	v, err := s.Create(ctx, Conversation{ID: "c"}, q, a)
	requireOK(t, err)
	check := func(m Message, steps []ToolStep, tokens string) {
		t.Helper()
		if !reflect.DeepEqual(m.ToolSteps, steps) || m.LastInputTokens != tokens {
			t.Fatal(m, steps, tokens)
		}
	}
	read := func() Message { t.Helper(); _, ms, err := s.Read(ctx, "c"); requireOK(t, err); return ms[1] }
	check(read(), []ToolStep{step}, "55")
	steps := []ToolStep{step, fetch}
	v, err = s.Checkpoint(ctx, "c", v, "a", Progress{State: "streaming", ToolSteps: steps, LastInputTokens: "18446744073709551615"})
	requireOK(t, err)
	v, err = s.Finish(ctx, "c", v, "a", Progress{State: "completed"})
	requireOK(t, err)
	first := read()
	check(first, steps, "18446744073709551615")
	b := Entry{Message: Message{ID: "b", Role: "assistant", ReplyToMessageID: "q", SearchStatus: "none", SearchQuery: "other", Progress: Progress{State: "completed", LastInputTokens: "0"}}}
	v, err = s.ArchiveTailReply(ctx, "c", v, 1, "https://example.invalid", b)
	requireOK(t, err)
	second := read()
	check(second, nil, "0")
	for _, want := range []Message{first, second, first} {
		r, err := s.ReadReplyVersion(ctx, "c", want.ID)
		requireOK(t, err)
		if !reflect.DeepEqual(r.Message, want) {
			t.Fatal(r.Message, want)
		}
		list, err := s.ListReplyVersions(ctx, "c")
		requireOK(t, err)
		entry := list["q"][0]
		if len(list["q"]) != 1 || entry.LastInputTokens != want.LastInputTokens || !reflect.DeepEqual(entry.ToolSteps, want.ToolSteps) {
			t.Fatal(list, want)
		}
		v, err = s.SelectReplyVersion(ctx, "c", v, want.ID)
		requireOK(t, err)
		if got := read(); !reflect.DeepEqual(got, want) {
			t.Fatal(got, want)
		}
	}
}
