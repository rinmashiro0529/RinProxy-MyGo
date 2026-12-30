package chat

import (
	"strings"
	"unicode"

	"cpa-quota-mygo/internal/core/storage"
	"github.com/go-text/typesetting/segmenter"
)

func continuable(m storage.Message) bool {
	if m.Role != "assistant" {
		return false
	}
	switch m.State {
	case "stopped", "interrupted":
		return true
	case "failed":
		switch m.FailureKind {
		case "network", "timeout", "streamInterrupted", "continuationAddedNothing":
			return true
		case "unauthorized", "forbidden", "modelUnavailable", "rateLimited", "upstream":
			// Compatibility failures in a successfully settled tool round
			// do not grant continuation rights to a later first-wire failure.
			n := len(m.Attempts)
			return n >= 2 && m.Attempts[n-1].State != "completed" && m.Attempts[n-2].State != "completed"
		}
	}
	return false
}

// Only replay persisted summaries, never a fetch body or the signed transcript.
func continuationSources(rows []storage.Source) SearchResult {
	search := SearchResult{Status: SearchCompleted}
	left := 36000
	for _, row := range rows[:min(30, len(rows))] {
		s := SearchSource{clipRunes(row.Title, 200), row.URL, clipRunes(row.Snippet, 1200)}
		size := len(s.Title) + len(s.URL) + len(s.Snippet)
		if size > left {
			break
		}
		left -= size
		search.Sources = append(search.Sources, s)
	}
	return search
}

func substantial(s string) bool {
	if len(s) < 16 {
		return false
	}
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			n++
			if n == 6 {
				return true
			}
		}
	}
	return false
}

// Only a full byte-for-byte replay (original or exact transmitted excerpt) is
// discarded. A shorter prefix is undecidable until the stream terminates.
type replayBoundary struct {
	targets []string
	skip    int
}

func boundary(base, excerpt string) replayBoundary {
	var b replayBoundary
	b.skip = -1
	if substantial(base) {
		b.targets = append(b.targets, base)
	}
	if excerpt != base && substantial(excerpt) {
		b.targets = append(b.targets, excerpt)
	}
	return b
}
func (b *replayBoundary) suffix(s string, final bool) string {
	if b.skip < 0 {
		pending := false
		for _, t := range b.targets {
			if strings.HasPrefix(s, t) {
				b.skip = len(t)
				break
			}
			pending = pending || strings.HasPrefix(t, s)
		}
		if b.skip < 0 {
			if pending && !final {
				return ""
			}
			b.skip = 0
		}
	}
	return s[min(b.skip, len(s)):]
}

func boundaries(text string) []int {
	var s segmenter.Segmenter
	s.Init([]rune(text))
	out := []int{0}
	it := s.GraphemeIterator()
	for it.Next() {
		out = append(out, out[len(out)-1]+len(string(it.Grapheme().Text)))
	}
	return out
}

const continuePrompt = "从上一条助手回复的末尾直接接写，只输出后续内容。沿用原语言、列表、缩进和未闭合的代码围栏，不要重述已有内容。"

// Reserve the triggering question and partial first. An oversized question
// may exceed the normal history budget but must never evict either one.
func pinnedHistory(earlier []Turn, question Turn, partial string) ([]Turn, string, Omissions) {
	left := 60000 - (len(boundaries(question.Text)) - 1)
	edges := boundaries(partial)
	size := len(edges) - 1
	limit := max(1024, left)
	excerpt := partial
	if size > limit {
		const marker = "\n[…中间内容已省略…]\n"
		keep := max(1024, limit-(len(boundaries(marker))-1))
		head := keep / 4
		excerpt = partial[:edges[head]] + marker + partial[edges[size-(keep-head)]:]
	}
	left -= len(boundaries(excerpt)) - 1
	old, o := boundedHistory(earlier)
	lengths := make([]int, len(old))
	for i, t := range old {
		lengths[i] = len(boundaries(t.Text)) - 1
		left -= lengths[i]
	}
	for i := 0; len(old) > 0 && left < 0; {
		o.Turns++
		for {
			o.Characters += lengths[i]
			left += lengths[i]
			i++
			o.Messages++
			o.Images += len(old[0].Images)
			old = old[1:]
			if len(old) == 0 || old[0].Role == "user" {
				break
			}
		}
	}
	if len(question.Images) > 0 {
		seen := 0
		for i := len(old) - 1; i >= 0; i-- {
			if len(old[i].Images) > 0 {
				seen++
				if seen >= 2 {
					o.Images += len(old[i].Images)
					old[i].Images = nil
				}
			}
		}
	}
	return append(old, question, Turn{Role: "assistant", Text: excerpt}), excerpt, o
}
