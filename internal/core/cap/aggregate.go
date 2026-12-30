package cap

import (
	"cmp"
	"math"
	"math/big"
	"slices"
	"strings"
)

func sum(rows []Row, key string, positive bool) (uint64, bool) {
	var total uint64
	for _, r := range rows {
		v, ok := r.Counts[key]
		if !ok {
			return 0, false
		}
		if positive && v > 0 {
			v = 1
		}
		if v > math.MaxUint64-total {
			return 0, false
		}
		total += v
	}
	return total, true
}

func containsAny(s string, terms ...string) bool {
	for _, term := range terms {
		if strings.Contains(s, term) {
			return true
		}
	}
	return false
}
func effective(r Row) (big.Int, bool) {
	var n big.Int
	output, ok := r.Counts["output_tokens"]
	if !ok {
		return n, false
	}
	p := strings.ToLower(strings.TrimSpace(r.Text["provider"]))
	e := strings.ToLower(strings.TrimSpace(r.Text["executor_type"]))
	both := p + " " + e
	reason, known := r.Counts["reasoning_tokens"]
	n.SetUint64(output)
	switch {
	case e == "openaicompatexecutor" || p == "openai-compatibility" || strings.HasPrefix(p, "openai-compatible-") || containsAny(both, "claude", "anthropic"):
	case containsAny(both, "gemini", "aistudio", "antigravity", "vertex", "interaction"):
		if !known {
			return n, false
		}
		var extra big.Int
		n.Add(&n, extra.SetUint64(reason))
	case containsAny(both, "openai", "codex", "xai", "grok", "kimi", "qwen", "deepseek", "openrouter") || known && reason == 0:
	default:
		return n, false
	}
	return n, n.Sign() > 0
}

// Totals for a derived rate may exceed uint64 even when every wire count fits.
// Round once, after dividing; never average individual request rates.
type speed struct {
	tokens, ns big.Int
	count      uint64
}

func (s *speed) add(n *big.Int, ns uint64) {
	s.tokens.Add(&s.tokens, n)
	var d big.Int
	s.ns.Add(&s.ns, d.SetUint64(ns))
	s.count++
}
func (s *speed) write(r Row, rate, count string) {
	r.Counts[count] = s.count
	if s.count > 0 {
		var num big.Int
		num.Mul(&s.tokens, big.NewInt(1_000_000_000))
		v, _ := new(big.Rat).SetFrac(&num, &s.ns).Float64()
		r.Numbers[rate] = v
	}
}
func summarize(rows []Row, monthly bool) Row {
	out := Row{Counts: map[string]uint64{}, Numbers: map[string]float64{}}
	if monthly {
		for k := range strings.FieldsSeq(counters) {
			if n, ok := sum(rows, k, false); ok {
				out.Counts[k] = n
			}
		}
		return out
	}
	out.Counts["requests"] = uint64(len(rows))
	for k := range strings.FieldsSeq(tokens) {
		if n, ok := sum(rows, k, false); ok {
			out.Counts[k] = n
		}
	}
	for _, pair := range [][3]string{{"latency_ns", "total_latency_ns", "latency_samples"}, {"ttft_ns", "total_ttft_ns", "ttft_samples"}} {
		if v, ok := sum(rows, pair[0], false); ok {
			out.Counts[pair[1]] = v
		}
		if v, ok := sum(rows, pair[0], true); ok {
			out.Counts[pair[2]] = v
		}
	}
	var failures uint64
	known := true
	var end, gen speed
	for _, r := range rows {
		failed, ok := r.Flags["failed"]
		if !ok {
			known = false
			continue
		}
		if failed {
			failures++
			continue
		}
		ns := r.Counts["latency_ns"]
		if ns == 0 {
			continue
		}
		n, ok := effective(r)
		if !ok {
			continue
		}
		end.add(&n, ns)
		if ttft := r.Counts["ttft_ns"]; ttft > 0 && ttft < ns {
			gen.add(&n, ns-ttft)
		}
	}
	if known {
		out.Counts["failed_requests"] = failures
	}
	end.write(out, "endToEndTps", "endToEndSampleCount")
	gen.write(out, "generationTps", "generationSampleCount")
	return out
}

type dimension struct {
	value   string
	present bool
}

func dim(m map[string]string, k string) dimension { v, ok := m[k]; return dimension{v, ok} }
func compare(a, b dimension) int {
	if a.present != b.present {
		if a.present {
			return 1
		}
		return -1
	}
	return cmp.Compare(a.value, b.value)
}

type modelKey struct {
	provider, model dimension
	stream          int
}

func ByModel(rows []Row, monthly bool) []Row {
	groups := map[modelKey][]Row{}
	var keys []modelKey
	for _, r := range rows {
		key := modelKey{model: dim(r.Text, "model")}
		if !monthly {
			key.provider = dim(r.Text, "provider")
			if b, ok := r.Flags["stream"]; ok {
				key.stream = 1
				if b {
					key.stream = 2
				}
			}
		}
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], r)
	}
	slices.SortFunc(keys, func(a, b modelKey) int {
		return cmp.Or(compare(a.provider, b.provider), compare(a.model, b.model), cmp.Compare(a.stream, b.stream))
	})
	out := make([]Row, 0, len(keys))
	for _, key := range keys {
		row := summarize(groups[key], monthly)
		row.Text = map[string]string{}
		if key.provider.present {
			row.Text["provider"] = key.provider.value
		}
		if key.model.present {
			row.Text["model"] = key.model.value
		}
		if key.stream != 0 {
			row.Flags = map[string]bool{"stream": key.stream == 2}
		}
		out = append(out, row)
	}
	return out
}
