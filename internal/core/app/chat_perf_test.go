package app

import (
	"database/sql"
	"math"
	"reflect"
	"testing"

	"cpa-quota-mygo/internal/core/storage"
	_ "modernc.org/sqlite"
)

func validNS(ns int64) sql.NullInt64 { return sql.NullInt64{Int64: ns, Valid: true} }
func perfTestAttempt(state string, output uint64, duration, ttft sql.NullInt64) storage.Attempt {
	return storage.Attempt{State: state, Usage: storage.Usage{Output: output}, DurationNS: duration, TTFTNS: ttft}
}
func closeFloat(t *testing.T, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-9*math.Max(1, math.Abs(want)) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMessagePerformanceWeightedEndToEnd(t *testing.T) {
	p := messagePerformance([]storage.Attempt{
		perfTestAttempt("completed", 100, validNS(2_000_000_000), sql.NullInt64{}),
		perfTestAttempt("completed", 900, validNS(30_000_000_000), sql.NullInt64{}),
	})
	if p == nil || p.EndToEndSamples != 2 || p.GenerationSamples != 0 || p.GenerationTPS != nil || p.TTFTMs != nil {
		t.Fatal(p)
	}
	closeFloat(t, p.EndToEndTPS, 31.25)
	closeFloat(t, p.DurationMs, 32_000)
}

func TestMessagePerformanceMixedTTFTSubset(t *testing.T) {
	p := messagePerformance([]storage.Attempt{
		perfTestAttempt("completed", 100, validNS(2_000_000_000), validNS(500_000_000)),
		perfTestAttempt("completed", 900, validNS(30_000_000_000), sql.NullInt64{}),
	})
	if p == nil || p.EndToEndSamples != 2 || p.GenerationSamples != 1 {
		t.Fatal(p)
	}
	closeFloat(t, p.EndToEndTPS, 31.25)
	closeFloat(t, p.GenerationTPS, 100.0/1.5)
	closeFloat(t, p.TTFTMs, 500)
}

func TestMessagePerformanceTTFTFirstCompletedOnly(t *testing.T) {
	missing := messagePerformance([]storage.Attempt{
		perfTestAttempt("completed", 10, validNS(2_000_000_000), sql.NullInt64{}),
		perfTestAttempt("completed", 10, validNS(1_000_000_000), validNS(100_000_000)),
	})
	if missing == nil || missing.TTFTMs != nil {
		t.Fatal(missing)
	}
	first := messagePerformance([]storage.Attempt{
		perfTestAttempt("failed", 0, validNS(50_000_000), validNS(10_000_000)),
		perfTestAttempt("completed", 0, validNS(500_000_000), validNS(100_000_000)),
		perfTestAttempt("completed", 10, validNS(1_000_000_000), validNS(200_000_000)),
	})
	if first == nil || first.EndToEndSamples != 1 {
		t.Fatal(first)
	}
	closeFloat(t, first.TTFTMs, 100)
	closeFloat(t, first.DurationMs, 1000)
}

func TestPerformanceEdgeSamples(t *testing.T) {
	zeroOutput := attemptPerformance(perfTestAttempt("completed", 0, validNS(1_000_000_000), validNS(100_000_000)))
	if zeroOutput == nil || zeroOutput.EndToEndTPS != nil || zeroOutput.GenerationTPS != nil || zeroOutput.EndToEndSamples != 0 {
		t.Fatal(zeroOutput)
	}
	closeFloat(t, zeroOutput.DurationMs, 1000)
	closeFloat(t, zeroOutput.TTFTMs, 100)

	zeroDurations := attemptPerformance(perfTestAttempt("completed", 10, validNS(0), validNS(0)))
	if zeroDurations == nil || zeroDurations.EndToEndTPS != nil || zeroDurations.GenerationTPS != nil || zeroDurations.EndToEndSamples != 0 {
		t.Fatal(zeroDurations)
	}
	closeFloat(t, zeroDurations.DurationMs, 0)
	closeFloat(t, zeroDurations.TTFTMs, 0)

	equal := attemptPerformance(perfTestAttempt("completed", 10, validNS(1_000_000_000), validNS(1_000_000_000)))
	if equal == nil || equal.GenerationTPS != nil || equal.GenerationSamples != 0 || equal.EndToEndSamples != 1 {
		t.Fatal(equal)
	}
	closeFloat(t, equal.EndToEndTPS, 10)
	closeFloat(t, equal.TTFTMs, 1000)

	failed := perfTestAttempt("failed", 10, validNS(2_000_000_000), validNS(100_000_000))
	m := chatMessage(storage.Message{Attempts: []storage.Attempt{failed}})
	if m.Performance != nil || len(m.Attempts) != 1 || m.Attempts[0].Performance == nil || m.Attempts[0].Performance.EndToEndTPS != nil {
		t.Fatal(m)
	}
	closeFloat(t, m.Attempts[0].Performance.DurationMs, 2000)
	closeFloat(t, m.Attempts[0].Performance.TTFTMs, 100)
}

func TestMessagePerformanceMaxUint64NoOverflow(t *testing.T) {
	p := messagePerformance([]storage.Attempt{
		perfTestAttempt("completed", math.MaxUint64, validNS(1_000_000_000), sql.NullInt64{}),
		perfTestAttempt("completed", math.MaxUint64, validNS(1_000_000_000), sql.NullInt64{}),
	})
	if p == nil || p.EndToEndSamples != 2 || p.EndToEndTPS == nil || math.IsNaN(*p.EndToEndTPS) || math.IsInf(*p.EndToEndTPS, 0) || *p.EndToEndTPS <= 0 {
		t.Fatal(p)
	}
	closeFloat(t, p.EndToEndTPS, float64(math.MaxUint64))
}

func TestPerformanceOutputDoesNotDoubleCountReasoning(t *testing.T) {
	a := perfTestAttempt("completed", 1827, validNS(1_000_000_000), sql.NullInt64{})
	a.Usage.Reasoning = 712
	p := attemptPerformance(a)
	if p == nil {
		t.Fatal(p)
	}
	closeFloat(t, p.EndToEndTPS, 1827)
	mp := messagePerformance([]storage.Attempt{a})
	if mp == nil {
		t.Fatal(mp)
	}
	closeFloat(t, mp.EndToEndTPS, 1827)
}

func TestMessagePerformanceStoppedFinalAttempt(t *testing.T) {
	m := chatMessage(storage.Message{Attempts: []storage.Attempt{
		perfTestAttempt("completed", 100, validNS(2_000_000_000), validNS(500_000_000)),
		perfTestAttempt("stopped", 20, validNS(1_000_000_000), validNS(100_000_000)),
	}})
	p := m.Performance
	if p == nil || p.EndToEndSamples != 1 || p.GenerationSamples != 1 {
		t.Fatal(p)
	}
	closeFloat(t, p.EndToEndTPS, 50)
	closeFloat(t, p.GenerationTPS, 100.0/1.5)
	closeFloat(t, p.DurationMs, 2000)
	closeFloat(t, p.TTFTMs, 500)
	if len(m.Attempts) != 2 {
		t.Fatal(m.Attempts)
	}
	stopped := m.Attempts[1].Performance
	if stopped == nil || stopped.EndToEndTPS != nil || stopped.GenerationTPS != nil || stopped.EndToEndSamples != 0 || stopped.GenerationSamples != 0 {
		t.Fatal(stopped)
	}
	closeFloat(t, stopped.DurationMs, 1000)
	closeFloat(t, stopped.TTFTMs, 100)
}

func TestChatPerformanceArchivedReplyMatchesRead(t *testing.T) {
	ctx := t.Context()
	store, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	attempt := perfTestAttempt("completed", 100, validNS(2_000_000_000), validNS(500_000_000))
	attempt.ID = "attempt"
	attempt.Usage.Input = 10
	attempt.Usage.Reasoning = 7
	attempt.Usage.Total = 117
	q := storage.Entry{Message: storage.Message{ID: "q", Role: "user", Progress: storage.Progress{State: "completed"}}}
	a := storage.Entry{Message: storage.Message{ID: "a", Role: "assistant", ReplyToMessageID: "q", Progress: storage.Progress{State: "completed", DisplayText: "old", Attempts: []storage.Attempt{attempt}}}}
	v, err := store.Create(ctx, storage.Conversation{ID: "c", ServerIdentifier: "https://a.invalid"}, q, a)
	if err != nil {
		t.Fatal(err)
	}
	workspace := NewChatWorkspace(store, nil)
	before, err := workspace.Read(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Messages) != 2 {
		t.Fatal(before.Messages)
	}
	want := before.Messages[1]
	replacement := storage.Entry{Message: storage.Message{ID: "b", Role: "assistant", ReplyToMessageID: "q", Progress: storage.Progress{State: "streaming"}}}
	if _, err = store.ArchiveTailReply(ctx, "c", v, 1, "https://b.invalid", replacement); err != nil {
		t.Fatal(err)
	}
	archived, err := workspace.ReadReplyVersion(ctx, "c", "a")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(archived.Performance, want.Performance) {
		t.Fatal(archived.Performance, want.Performance)
	}
	if len(archived.Attempts) != len(want.Attempts) {
		t.Fatal(archived.Attempts, want.Attempts)
	}
	for i := range archived.Attempts {
		if !reflect.DeepEqual(archived.Attempts[i].Performance, want.Attempts[i].Performance) {
			t.Fatal(archived.Attempts[i].Performance, want.Attempts[i].Performance)
		}
	}
}
