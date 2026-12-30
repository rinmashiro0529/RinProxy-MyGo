package chat

import (
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/storage"
)

func TestReplayUsesRawSubstantialFullTargets(t *testing.T) {
	for _, tc := range []struct {
		base, in, want string
		pending        bool
	}{
		{"123456abcdefghij", "123456abcdefghij!", "!", false},
		{"123456abcdefghi", "123456abcdefghi!", "123456abcdefghi!", false},
		{"12345...........", "12345...........", "12345...........", false},
		{"123456abcdefghij", "abcdefghij!", "abcdefghij!", false},
		{"123456abcdefghij", "123456", "123456", true},
		{"abcdef-e\u0301-abcdefg", "abcdef-é-abcdefg", "abcdef-é-abcdefg", false},
		{"甲乙丙丁戊己", "甲乙丙丁戊己!", "!", false},
	} {
		b := boundary(tc.base, "")
		if got := b.suffix(tc.in, false); tc.pending && got != "" || !tc.pending && got != tc.want {
			t.Fatal(tc, got)
		}
		if got := b.suffix(tc.in, true); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
func TestContinuationPinsQuestionAndExcerpt(t *testing.T) {
	q := Turn{Role: "user", Text: strings.Repeat("q", 60001)}
	base := "HEAD" + strings.Repeat("甲", 70000) + "TAIL"
	h, excerpt, o := pinnedHistory([]Turn{{Role: "user", Text: "earlier"}}, q, base)
	if len(h) != 2 || h[0].Text != q.Text || h[1].Text != excerpt || len([]rune(excerpt)) < 1024 || len([]rune(excerpt)) > 1100 || !strings.HasPrefix(excerpt, "HEAD") || !strings.HasSuffix(excerpt, "TAIL") || o.Turns != 1 {
		t.Fatal("lost pinned context")
	}
	b := boundary(base, excerpt)
	if b.suffix(excerpt[:4], false) != "" || b.suffix(excerpt+"next", true) != "next" {
		t.Fatal("excerpt replay")
	}
}
func TestContinuationFailureWhitelist(t *testing.T) {
	for _, k := range []string{"network", "timeout", "streamInterrupted", "continuationAddedNothing", "unauthorized", "forbidden", "modelUnavailable", "rateLimited", "upstream", "invalidResponse", "connectionChanged"} {
		for _, n := range []int{1, 2} {
			m := storage.Message{Role: "assistant", Progress: storage.Progress{State: "failed", FailureKind: k, Attempts: make([]storage.Attempt, n)}}
			want := k == "network" || k == "timeout" || k == "streamInterrupted" || k == "continuationAddedNothing" || n > 1 && (k == "unauthorized" || k == "forbidden" || k == "modelUnavailable" || k == "rateLimited" || k == "upstream")
			if continuable(m) != want {
				t.Fatal(k, n)
			}
		}
	}
}
