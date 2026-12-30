package cap

import (
	"math"
	"testing"
)

func TestWeightedRatesAndPrecedence(t *testing.T) {
	sample := func(p, e string, out, ns uint64) Row {
		return Row{Text: map[string]string{"provider": p, "executor_type": e}, Flags: map[string]bool{"failed": false}, Counts: map[string]uint64{"output_tokens": out, "latency_ns": ns}}
	}
	a, b := sample("openai", "", 100, 2e9), sample("openai", "", 900, 30e9)
	a.Counts["ttft_ns"] = 1e9
	got := ByModel([]Row{a, b}, false)[0]
	if got.Numbers["endToEndTps"] != 31.25 || got.Numbers["generationTps"] != 100 || got.Counts["endToEndSampleCount"] != 2 || got.Counts["generationSampleCount"] != 1 {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		p, e   string
		reason int
		want   float64
	}{
		{" OpenAI ", " GeminiExecutor ", 5, 15}, {"openai", "gemini", -1, 0}, {"gemini", "OPENAICOMPATEXECUTOR", 5, 10}, {"openai-compatibility", "vertex", 5, 10}, {"openai-compatible-x", "vertex", 5, 10}, {"anthropic", "gemini", 5, 10}, {"claude", "vertex", 5, 10}, {"gemini", "openai", 5, 15}, {"unknown", "", 0, 10}, {"unknown", "", 5, 0}, {"kimi", "", -1, 10},
	} {
		r := sample(tc.p, tc.e, 10, 1e9)
		if tc.reason >= 0 {
			r.Counts["reasoning_tokens"] = uint64(tc.reason)
		}
		r.Counts["ttft_ns"] = 1e9
		s := ByModel([]Row{r}, false)[0]
		rate, ok := s.Numbers["endToEndTps"]
		if rate != tc.want || ok != (tc.want > 0) || s.Counts["generationSampleCount"] != 0 {
			t.Fatal(tc, s)
		}
		if _, ok := s.Numbers["generationTps"]; ok {
			t.Fatal("invalid TTFT accepted")
		}
	}
}
func TestIndependentSumsAndDimensions(t *testing.T) {
	a := Row{Counts: map[string]uint64{"input_tokens": math.MaxUint64, "output_tokens": 2}, Flags: map[string]bool{"failed": true}}
	b := Row{Counts: map[string]uint64{"input_tokens": 1, "output_tokens": 3}}
	r := ByModel([]Row{a, b, {Text: map[string]string{"provider": ""}}, {Text: map[string]string{"model": ""}}, {Flags: map[string]bool{"stream": false}}, {Flags: map[string]bool{"stream": true}}}, false)
	if len(r) != 5 || r[0].Counts["requests"] != 2 || r[0].Counts["output_tokens"] != 5 {
		t.Fatal(r)
	}
	for _, key := range []string{"input_tokens", "failed_requests", "total_tokens"} {
		if _, ok := r[0].Counts[key]; ok {
			t.Fatal("invented sum", key)
		}
	}
	if r[0].Counts["endToEndSampleCount"] != 0 || len(r[0].Numbers) != 0 {
		t.Fatal(r[0])
	}
}
