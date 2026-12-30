package storage

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestDigestIsSingleCanonicalComponent(t *testing.T) {
	good := strings.Repeat("01abcdef", 8)
	if !validDigest(good) {
		t.Fatal("rejected lowercase digest")
	}
	for _, bad := range []string{"", ".", "..", good + "0", good[1:], strings.ToUpper(good), "../" + good, good[:62] + `\\`, good[:63] + "\x00", good[:63] + "g"} {
		if validDigest(bad) {
			t.Fatal("accepted invalid digest")
		}
	}
}
func TestSkillCommandMatchesPromptLibrary(t *testing.T) {
	v, e := command(" // AL Pha ")
	if e != nil || v != "alpha" {
		t.Fatal(v, e)
	}
	for _, s := range []string{"///", `a/b`, `a\b`, "x\x00y"} {
		if _, e := command(s); !errors.Is(e, ErrInvalid) {
			t.Fatal(s, e)
		}
	}
}
func TestUpdateSettingsIsVersionedAndLeavesTranscript(t *testing.T) {
	ctx := t.Context()
	s, e := Open(ctx, t.TempDir(), Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	user := Entry{Message: Message{ID: "q", Role: "user", Progress: Progress{State: "completed", DisplayText: "hello"}}}
	v, e := s.Create(ctx, Conversation{ID: "c", Title: "kept", SystemPrompt: "old rules"}, user)
	if e != nil {
		t.Fatal(e)
	}
	before, msgs, e := s.Read(ctx, "c")
	if e != nil {
		t.Fatal(e)
	}
	n, e := s.UpdateSettings(ctx, "c", v, "new rules", true)
	if e != nil || n <= v {
		t.Fatal(n, e)
	}
	after, rows, e := s.Read(ctx, "c")
	if e != nil || after.SystemPrompt != "new rules" || !after.WebSearchEnabled || after.Version != n || after.Title != "kept" || after.MessageCount != 1 || after.LastMessageAt != before.LastMessageAt || after.UpdatedAt < before.UpdatedAt || !reflect.DeepEqual(rows, msgs) {
		t.Fatal("settings update", after, e)
	}
	if _, e = s.UpdateSettings(ctx, "c", v, "stale", false); !errors.Is(e, ErrConflict) {
		t.Fatal("stale version accepted", e)
	}
	if _, e = s.UpdateSettings(ctx, "missing", n, "x", false); !errors.Is(e, ErrNotFound) {
		t.Fatal("missing conversation", e)
	}
	if c, _, _ := s.Read(ctx, "c"); c != after {
		t.Fatal("rejected update changed state", c)
	}
	if n2, e := s.UpdateSettings(ctx, "c", n, "", false); e != nil || n2 <= n {
		t.Fatal("clearing settings", n2, e)
	}
	if c, _, _ := s.Read(ctx, "c"); c.SystemPrompt != "" || c.WebSearchEnabled {
		t.Fatal("cleared settings not persisted", c)
	}
}
