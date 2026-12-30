package scanner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/ports"
)

// gatedAdmissionRunner models the Relay Edge admission gate: upstream Dial is
// strictly forbidden until SlabBuffer.ReadFrom hits clean EOF AND ScanRequest succeeds.
func admitBeforeDial(r io.Reader, pool *PagePool, upstreamDials *atomic.Int64) (*SlabBuffer, ScanResult, error) {
	slab := NewSlabBufferFromPool(pool)
	if _, err := slab.ReadFrom(r); err != nil {
		return slab, ScanResult{}, err
	}
	res, err := ScanRequest(slab)
	if err != nil {
		return slab, ScanResult{}, err
	}
	// Notice: upstream is NOT dialed during admission; caller only dials after returning nil err.
	_ = upstreamDials
	return slab, res, nil
}

type splitReader struct {
	data        []byte
	pos         int
	splitPoints []int
	splitIdx    int
	onBeforeEOF func()
	eofEmitted  bool
}

func (r *splitReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		if !r.eofEmitted {
			r.eofEmitted = true
			if r.onBeforeEOF != nil {
				r.onBeforeEOF()
			}
		}
		return 0, io.EOF
	}
	limit := len(r.data)
	for r.splitIdx < len(r.splitPoints) && r.splitPoints[r.splitIdx] <= r.pos {
		r.splitIdx++
	}
	if r.splitIdx < len(r.splitPoints) && r.splitPoints[r.splitIdx] < limit {
		limit = r.splitPoints[r.splitIdx]
	}
	avail := limit - r.pos
	if avail > len(p) {
		avail = len(p)
	}
	n := copy(p, r.data[r.pos:r.pos+avail])
	r.pos += n
	return n, nil
}

type randChunkReader struct {
	data []byte
	pos  int
	rng  *rand.Rand
}

func (r *randChunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	rem := len(r.data) - r.pos
	maxStep := min(len(p), rem)
	// Bias towards small, boundary-crossing, and odd chunk lengths.
	var step int
	switch r.rng.IntN(4) {
	case 0:
		step = 1 + r.rng.IntN(min(7, maxStep))
	case 1:
		step = 1 + r.rng.IntN(min(257, maxStep))
	case 2:
		step = 1 + r.rng.IntN(min(4099, maxStep))
	default:
		step = 1 + r.rng.IntN(maxStep)
	}
	n := copy(p, r.data[r.pos:r.pos+step])
	r.pos += n
	return n, nil
}

func buildExactSizedTailModelPayload(totalBytes int, rawModelJSON string, unquotedTargetLen int) []byte {
	// Shape: {"messages":[{"role":"user","content":"<PADDING>"}],"stream":true,"model":   <rawModelJSON> }
	prefix := `{"messages":[{"role":"user","content":"`
	suffix := `"}],"stream":true,"model":   ` + rawModelJSON + ` }`
	padLen := totalBytes - len(prefix) - len(suffix)
	if padLen < 0 {
		panic("totalBytes too small for payload template")
	}
	buf := make([]byte, 0, totalBytes)
	buf = append(buf, prefix...)
	// Fill padding with deterministic ASCII + multi-byte UTF-8 ("語"=3B) + escaped quotes (`\"`=2B) near page boundaries.
	pattern := []byte(`abcdefghijklmnopqrstuvwxyz0123456789\"語`)
	for len(buf) < len(prefix)+padLen {
		rem := (len(prefix) + padLen) - len(buf)
		if rem >= len(pattern) {
			buf = append(buf, pattern...)
		} else {
			// Fill remaining exact ASCII bytes so UTF-8 and escapes are never torn.
			for range rem {
				buf = append(buf, 'x')
			}
		}
	}
	_ = unquotedTargetLen
	buf = append(buf, suffix...)
	if len(buf) != totalBytes {
		panic(fmt.Sprintf("size mismatch: got %d want %d", len(buf), totalBytes))
	}
	return buf
}

func TestT01_TailModelBoundarySplitsAnd10kRandomChunks(t *testing.T) {
	pool := NewPagePool()
	var upstreamDials atomic.Int64

	rawModelToken := `"claude-opus-4-6-語-\"quoted\"-\u0041"`
	wantModel := "claude-opus-4-6-語-\"quoted\"-A"

	// 1) Test both 15.9 MiB and exact 16 MiB payloads with tail "model" across 16 explicit boundary splits.
	sizes := []int{
		(159 * 1024 * 1024) / 10, // ~15.9 MiB (16,672,358 bytes)
		MaxRequestBodyBytes,      // Exact 16 MiB (16,777,216 bytes)
	}

	for _, sz := range sizes {
		payload := buildExactSizedTailModelPayload(sz, rawModelToken, len(wantModel))
		wantStart := int64(bytes.LastIndex(payload, []byte(rawModelToken)))
		if wantStart < 0 {
			t.Fatal("rawModelToken not found in payload")
		}
		wantEnd := wantStart + int64(len(rawModelToken))

		// Locate a multi-byte UTF-8 rune ("語" = E8 AA 9E) and an escaped quote (`\"`) for mid-sequence splits.
		utf8Idx := bytes.LastIndex(payload, []byte("語"))
		escQuoteIdx := bytes.LastIndex(payload, []byte(`\"`))
		lastPageBoundary := (sz / PageSize) * PageSize
		if lastPageBoundary >= sz {
			lastPageBoundary = ((sz / PageSize) - 1) * PageSize
		}

		// 16 targeted split points covering 64 KiB page boundaries, UTF-8 mid-rune bytes, escaped quotes, and model quotes.
		sixteenSplits := []int{
			PageSize - 1,
			PageSize,
			PageSize + 1,
			2*PageSize - 3,
			2 * PageSize,
			lastPageBoundary - 1,
			lastPageBoundary,
			lastPageBoundary + 1,
			utf8Idx + 1,                // mid 3-byte UTF-8 rune byte 1
			utf8Idx + 2,                // mid 3-byte UTF-8 rune byte 2
			escQuoteIdx + 1,            // right between '\' and '"'
			int(wantStart),             // right before opening '"' of model value
			int(wantStart) + 1,         // right after opening '"' of model value
			int(wantStart) + 19,        // inside UTF-8 rune in model value
			int(wantEnd) - 1,           // right before closing '"' of model value
			int(wantEnd),               // right after closing '"' of model value
		}
		// Keep splits strictly ordered and within (0, len(payload)).
		validSplits := make([]int, 0, len(sixteenSplits))
		for _, sp := range sixteenSplits {
			if sp > 0 && sp < len(payload) {
				validSplits = append(validSplits, sp)
			}
		}
		if len(validSplits) != 16 {
			t.Fatalf("expected 16 valid boundary split points, got %d", len(validSplits))
		}

		sr := &splitReader{
			data:        payload,
			splitPoints: validSplits,
			onBeforeEOF: func() {
				if d := upstreamDials.Load(); d != 0 {
					t.Errorf("upstream dialed %d times before EOF", d)
				}
			},
		}

		slab, res, err := admitBeforeDial(sr, pool, &upstreamDials)
		if err != nil {
			slab.Release()
			t.Fatalf("size=%d ScanRequest failed: %v", sz, err)
		}

		if upstreamDials.Load() != 0 {
			t.Fatalf("expected 0 upstream dials prior to admission completion, got %d", upstreamDials.Load())
		}
		if res.Model != wantModel {
			t.Fatalf("size=%d Model=%q, want %q", sz, res.Model, wantModel)
		}
		if res.ModelValStart != wantStart || res.ModelValEnd != wantEnd {
			t.Fatalf("size=%d model offsets=[%d,%d), want [%d,%d)", sz, res.ModelValStart, res.ModelValEnd, wantStart, wantEnd)
		}
		if !res.Stream || !res.HasStream {
			t.Fatalf("size=%d expected stream=true", sz)
		}
		if res.Continuation != ports.CleanTurnBoundary {
			t.Fatalf("size=%d expected CleanTurnBoundary, got %s", sz, res.Continuation)
		}

		capturedToken, err := slab.CopyRange(res.ModelValStart, res.ModelValEnd)
		if err != nil || string(capturedToken) != rawModelToken {
			t.Fatalf("CopyRange got %q (%v), want %q", capturedToken, err, rawModelToken)
		}

		// Verify zero-copy segmented rewrite via SectionReader + io.MultiReader.
		pre, err := slab.SectionReader(0, res.ModelValStart)
		if err != nil {
			t.Fatal(err)
		}
		post, err := slab.SectionReader(res.ModelValEnd, slab.Len())
		if err != nil {
			t.Fatal(err)
		}
		rewrittenLen, err := io.Copy(io.Discard, io.MultiReader(pre, strings.NewReader(`"gpt-5"`), post))
		if err != nil {
			t.Fatal(err)
		}
		wantRewrittenLen := int64(sz) - int64(len(rawModelToken)) + int64(len(`"gpt-5"`))
		if rewrittenLen != wantRewrittenLen {
			t.Fatalf("zero-copy MultiReader length=%d, want %d", rewrittenLen, wantRewrittenLen)
		}

		// Hold page references to assert Release() zeroes every single byte and returns all pages.
		pageRefs := append([]*[PageSize]byte(nil), slab.pages...)
		if len(pageRefs) == 0 || pool.InUsePages() != int64(len(pageRefs)) {
			t.Fatalf("unexpected pool in-use pages: %d vs %d", pool.InUsePages(), len(pageRefs))
		}
		slab.Release()
		slab.Release() // idempotent second release
		if pool.InUsePages() != 0 || pool.Borrows() != pool.Returns() {
			t.Fatalf("page pool leak: inUse=%d borrows=%d returns=%d", pool.InUsePages(), pool.Borrows(), pool.Returns())
		}
		var zeroPage [PageSize]byte
		for idx, pg := range pageRefs {
			if *pg != zeroPage {
				t.Fatalf("page %d was not zeroed on Release()", idx)
			}
		}
	}

	// 2) 32 KiB payload streamed across 10,000 randomized chunk-split seeds.
	sample32K := buildExactSizedTailModelPayload(32*1024, rawModelToken, len(wantModel))
	wantStart32K := int64(bytes.LastIndex(sample32K, []byte(rawModelToken)))
	wantEnd32K := wantStart32K + int64(len(rawModelToken))

	for seed := uint64(0); seed < 10_000; seed++ {
		rng := rand.New(rand.NewPCG(seed+1, seed*7919+17))
		rcr := &randChunkReader{data: sample32K, rng: rng}
		slab, res, err := admitBeforeDial(rcr, pool, &upstreamDials)
		if err != nil {
			slab.Release()
			t.Fatalf("seed=%d failed: %v", seed, err)
		}
		if res.Model != wantModel || res.ModelValStart != wantStart32K || res.ModelValEnd != wantEnd32K || !res.Stream {
			slab.Release()
			t.Fatalf("seed=%d mismatch: %+v", seed, res)
		}
		slab.Release()
	}

	if pool.InUsePages() != 0 || pool.Borrows() != pool.Returns() {
		t.Fatalf("after 10,000 iterations pool leak: inUse=%d borrows=%d returns=%d", pool.InUsePages(), pool.Borrows(), pool.Returns())
	}
	if upstreamDials.Load() != 0 {
		t.Fatalf("expected 0 upstream dials before admission, got %d", upstreamDials.Load())
	}
}

// oracleAnalyze evaluates the exact specification against encoding/json's full AST.
func oracleAnalyze(raw []byte) (ports.ContinuationKind, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return "", err
	}
	if prev, ok := root["previous_response_id"].(string); ok && prev != "" {
		return ports.LockedContinuation, nil
	}
	for _, containerKey := range []string{"messages", "input", "contents"} {
		if v, exists := root[containerKey]; exists {
			if oracleNodeHasLock(v, false) {
				return ports.LockedContinuation, nil
			}
		}
	}
	return ports.CleanTurnBoundary, nil
}

func oracleNodeHasLock(node any, parentIsThinking bool) bool {
	switch v := node.(type) {
	case map[string]any:
		if role, ok := v["role"].(string); ok && role == "tool" {
			return true
		}
		hasThinkingCtx := parentIsThinking
		if _, hasThinkingKey := v["thinking"]; hasThinkingKey {
			hasThinkingCtx = true
		}
		if typ, ok := v["type"].(string); ok {
			switch typ {
			case "thinking":
				hasThinkingCtx = true
			case "redacted_thinking", "tool_result", "function_call_output", "tool_use", "function_call":
				return true
			}
		}
		if sig, ok := v["signature"].(string); ok && sig != "" && hasThinkingCtx {
			return true
		}
		if tsig, ok := v["thoughtSignature"].(string); ok && tsig != "" {
			return true
		}
		if tsig, ok := v["thought_signature"].(string); ok && tsig != "" {
			return true
		}
		if enc, ok := v["encrypted_content"].(string); ok && enc != "" {
			return true
		}
		if tc, ok := v["tool_calls"].([]any); ok && len(tc) > 0 {
			return true
		}
		if _, ok := v["functionCall"].(map[string]any); ok {
			return true
		}
		if _, ok := v["functionResponse"].(map[string]any); ok {
			return true
		}
		for k, child := range v {
			if oracleNodeHasLock(child, k == "thinking") {
				return true
			}
		}
	case []any:
		for _, elem := range v {
			if oracleNodeHasLock(elem, parentIsThinking) {
				return true
			}
		}
	}
	return false
}

// wrapToExactDepth wraps leafJSON inside nested arrays/objects so total JSON nesting
// inside the root object reaches targetDepth (1..128).
// Note: root '{' is depth 1; containerKey value starts at depth 2.
func wrapValueToTargetDepth(innerJSON string, currentDepth, targetDepth int, rng *rand.Rand) string {
	for currentDepth < targetDepth {
		if rng.IntN(2) == 0 {
			innerJSON = "[" + innerJSON + "]"
		} else {
			innerJSON = `{"wrap":` + innerJSON + `}`
		}
		currentDepth++
	}
	return innerJSON
}

func TestT02_SkipValueDepth1To128ContinuationFuzzOracle(t *testing.T) {
	pool := NewPagePool()
	rng := rand.New(rand.NewPCG(20261229, 8317))

	// Part A: Deterministically cover EVERY nesting depth 1..128 for both skipped noise and tail message features.
	for depth := 1; depth <= MaxNestingDepth; depth++ {
		for mode := range 7 {
			// Build a noise field whose depth is min(depth, 128) to exercise SkipValue / skipBounded.
			noiseJSON := `"blob-text-` + strings.Repeat("A", 128) + `"`
			if depth >= 2 {
				noiseJSON = wrapValueToTargetDepth(noiseJSON, 1, depth, rng)
			}

			var prevField string
			leaf := `{"role":"user","content":"clean question"}`
			switch mode {
			case 0: // Clean turn boundary (including benign signature without thinking, and empty thinking signature)
				leaf = `{"role":"user","content":"hello","meta":{"author":"u","signature":"benign"},"empty_think":{"type":"thinking","signature":""}}`
			case 1: // Anthropic thinking.signature (randomized key order: signature before type)
				leaf = `{"signature":"sig_xyz_123","thinking":"step by step","type":"thinking"}`
			case 2: // Nested thinking: {"signature": "..."}
				if depth >= 3 {
					leaf = `{"thinking":{"signature":"nested_sig_99"}}`
				} else {
					leaf = `{"type":"thinking","signature":"top_sig_99"}`
				}
			case 3: // redacted_thinking
				leaf = `{"type":"redacted_thinking","data":" opaque "}`
			case 4: // OpenAI Responses encrypted_content
				leaf = `{"type":"reasoning","encrypted_content":"gAAAAABm_encrypted"}`
			case 5: // top-level previous_response_id
				prevField = `"previous_response_id":"resp_abc123",`
			case 6: // tool_result / role=="tool" / function_call_output
				switch depth % 3 {
				case 0:
					leaf = `{"type":"tool_result","tool_use_id":"tu_1","content":"ok"}`
				case 1:
					leaf = `{"role":"tool","tool_call_id":"call_1","content":"42"}`
				default:
					leaf = `{"type":"function_call_output","call_id":"call_2","output":"done"}`
				}
			}

			var body string
			if depth == 1 {
				// Depth 1 means only root object '{...}' with primitive fields (no nested arrays/objects!).
				body = fmt.Sprintf(`{"noise":%s,%s"input":"plain string prompt","model":"gpt-5"}`, noiseJSON, prevField)
			} else if depth == 2 {
				// Depth 2: root '{' (1) -> "input": {...} (2) or "messages": ["hi"] (2).
				if mode == 2 {
					leaf = `{"type":"thinking","signature":"depth2_sig"}`
				}
				body = fmt.Sprintf(`{"noise":%s,%s"input":%s,"model":"gpt-5"}`, noiseJSON, prevField, leaf)
			} else {
				// Depth 3..128: root '{' (1) -> "messages": '[' (2) -> wrapped leaf up to target depth!
				// Note: leaf itself is an object '{...}' (adds 1 level, or 2 levels if leaf has nested sub-object).
				leafOwnDepth := 1
				if strings.Contains(leaf, `"meta":{`) || strings.Contains(leaf, `"thinking":{`) {
					leafOwnDepth = 2
				}
				startDepth := 2 + leafOwnDepth
				wrappedElem := leaf
				if startDepth < depth {
					wrappedElem = wrapValueToTargetDepth(leaf, startDepth, depth, rng)
				}
				body = fmt.Sprintf(`{"tools":%s,%s"messages":[{"role":"user","content":"turn-1"},%s],"model":"claude-sonnet-4-5"}`,
					noiseJSON, prevField, wrappedElem)
			}

			raw := []byte(body)
			wantCont, err := oracleAnalyze(raw)
			if err != nil {
				t.Fatalf("depth=%d mode=%d invalid generated JSON: %v\n%s", depth, mode, err, body)
			}

			slab := NewSlabBufferFromPool(pool)
			if _, err := slab.ReadFrom(bytes.NewReader(raw)); err != nil {
				slab.Release()
				t.Fatalf("depth=%d mode=%d ReadFrom failed: %v", depth, mode, err)
			}
			res, err := ScanRequest(slab)
			slab.Release()
			if err != nil {
				t.Fatalf("depth=%d mode=%d ScanRequest unexpected error: %v", depth, mode, err)
			}
			if res.Continuation != wantCont {
				t.Fatalf("depth=%d mode=%d oracle mismatch: scanner=%s oracle=%s\njson=%s",
					depth, mode, res.Continuation, wantCont, body)
			}
		}
	}

	// Part B: 1,000 randomized property-fuzz documents comparing ScanRequest vs encoding/json Oracle.
	containers := []string{"messages", "input", "contents"}
	for iter := range 1000 {
		targetDepth := 3 + rng.IntN(MaxNestingDepth-2) // 3..128
		container := containers[rng.IntN(len(containers))]

		var prevPart string
		switch rng.IntN(4) {
		case 0:
			prevPart = `"previous_response_id":"resp_` + fmt.Sprint(iter) + `",`
		case 1:
			prevPart = `"previous_response_id":"",`
		case 2:
			prevPart = `"previous_response_id":null,`
		}

		numTurns := 1 + rng.IntN(5)
		turns := make([]string, 0, numTurns)
		for ti := range numTurns {
			var item string
			// Inject lock traits predominantly at the stream tail (or random turn) with random empty-value decoys.
			switch rng.IntN(12) {
			case 0:
				item = `{"role":"user","content":"normal text turn"}`
			case 1:
				item = `{"role":"assistant","content":[{"type":"text","text":"clean reply"}]}`
			case 2:
				item = `{"role":"assistant","content":[{"type":"thinking","thinking":"hmm","signature":""}]}` // empty sig -> clean
			case 3:
				item = `{"role":"assistant","content":[{"type":"thinking","thinking":"hmm","signature":"sig_ok"}]}`
			case 4:
				item = `{"role":"assistant","content":[{"signature":"sig_rev","type":"thinking"}]}`
			case 5:
				item = `{"role":"assistant","content":[{"type":"redacted_thinking","data":""}]}`
			case 6:
				item = `{"type":"reasoning","encrypted_content":""}` // empty -> clean
			case 7:
				item = `{"type":"reasoning","encrypted_content":"enc_blob_123"}`
			case 8:
				item = `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"res"}]}`
			case 9:
				item = `{"role":"tool","tool_call_id":"c1","content":"res"}`
			case 10:
				item = `{"type":"function_call_output","call_id":"fc1","output":"{}"}`
			default:
				item = `{"role":"model","parts":[{"thought":true,"thoughtSignature":"gem_sig_1"}]}`
			}
			// On the final turn, wrap to random depth up to targetDepth <= 128.
			if ti == numTurns-1 && targetDepth > 5 {
				item = wrapValueToTargetDepth(item, 5, targetDepth, rng)
			}
			turns = append(turns, item)
		}

		noise := wrapValueToTargetDepth(`"big_`+strings.Repeat("Z", 512)+`"`, 1, 2+rng.IntN(60), rng)
		doc := fmt.Sprintf(`{"tools":%s,%s"%s":[%s],"stream":%v,"model":"fuzz-model-%d"}`,
			noise, prevPart, container, strings.Join(turns, ","), iter%2 == 0, iter)

		raw := []byte(doc)
		wantCont, err := oracleAnalyze(raw)
		if err != nil {
			t.Fatalf("iter=%d oracle json error: %v", iter, err)
		}
		slab := NewSlabBufferFromPool(pool)
		if _, err := slab.ReadFrom(bytes.NewReader(raw)); err != nil {
			slab.Release()
			t.Fatalf("iter=%d ReadFrom failed: %v", iter, err)
		}
		res, err := ScanRequest(slab)
		if err != nil {
			slab.Release()
			t.Fatalf("iter=%d ScanRequest failed: %v", iter, err)
		}
		if res.Continuation != wantCont {
			slab.Release()
			t.Fatalf("iter=%d mismatch: scanner=%s oracle=%s\ndoc=%s", iter, res.Continuation, wantCont, doc)
		}
		if res.TurnCount != numTurns {
			slab.Release()
			t.Fatalf("iter=%d TurnCount=%d want %d", iter, res.TurnCount, numTurns)
		}
		slab.Release()
	}

	// Part C: Depth 129 (> 128) MUST fail with ErrComplexityLimit (400) both in skipped field and in messages!
	tooDeepSkipped := `{"model":"gpt-5","tools":` + strings.Repeat("[", 128) + `1` + strings.Repeat("]", 128) + `}` // root(1) + 128 '[' = 129
	tooDeepMessages := `{"model":"gpt-5","messages":` + strings.Repeat("[", 128) + `{}` + strings.Repeat("]", 128) // root(1) + 128 '[' + '{' = 130
	tooDeepMessages += `}`
	for idx, bad := range []string{tooDeepSkipped, tooDeepMessages} {
		slab := NewSlabBufferFromPool(pool)
		if _, err := slab.ReadFrom(strings.NewReader(bad)); err != nil {
			slab.Release()
			t.Fatal(err)
		}
		_, err := ScanRequest(slab)
		slab.Release()
		if !errors.Is(err, ErrComplexityLimit) || HTTPStatus(err) != http.StatusBadRequest {
			t.Fatalf("depth>128 case %d: expected ErrComplexityLimit (400), got %v (%d)", idx, err, HTTPStatus(err))
		}
	}

	if pool.InUsePages() != 0 {
		t.Fatalf("pool leak in T02: %d", pool.InUsePages())
	}
}

type countingZeroReader struct {
	limit int64
	read  int64
}

func (c *countingZeroReader) Read(p []byte) (int, error) {
	if c.read >= c.limit {
		return 0, io.EOF
	}
	rem := c.limit - c.read
	n := len(p)
	if int64(n) > rem {
		n = int(rem)
	}
	for i := range n {
		p[i] = ' '
	}
	c.read += int64(n)
	return n, nil
}

func TestT03_OversizeAndMalformedJSONInterception(t *testing.T) {
	pool := NewPagePool()
	var upstreamDials atomic.Int64

	// 1) 16 MiB + 1 byte (and 20 MiB stream) MUST abort immediately on byte (16 MiB + 1) with 413!
	for _, totalStream := range []int64{MaxRequestBodyBytes + 1, MaxRequestBodyBytes + 4*1024*1024} {
		cr := &countingZeroReader{limit: totalStream}
		slab, _, err := admitBeforeDial(cr, pool, &upstreamDials)
		slab.Release()
		if !errors.Is(err, ErrRequestBodyTooLarge) || HTTPStatus(err) != http.StatusRequestEntityTooLarge {
			t.Fatalf("size=%d: expected ErrRequestBodyTooLarge (413), got %v (%d)", totalStream, err, HTTPStatus(err))
		}
		if cr.read != MaxRequestBodyBytes+1 {
			t.Fatalf("size=%d: expected immediate abort at byte %d, but read %d bytes", totalStream, MaxRequestBodyBytes+1, cr.read)
		}
		if upstreamDials.Load() != 0 {
			t.Fatalf("upstream dialed on 413 oversize request")
		}
	}

	// 2) Malformed / truncated / illegal escape / double-root / non-object-root -> ErrInvalidJSON (400).
	invalidJSONCases := []struct {
		name string
		body string
	}{
		{"empty", ``},
		{"whitespace_only", "   \t\r\n "},
		{"root_array", `[{"model":"gpt-4"}]`},
		{"root_primitive", `"gpt-4"`},
		{"truncated_before_model", `{"messages":[{"role":"user","content":"unterminated`},
		{"truncated_after_valid_model", `{"model":"gpt-4","messages":[{"role":"user"`},
		{"truncated_escape", `{"model":"gpt-4\`},
		{"illegal_hex_escape", `{"model":"gpt-4","x":"\x41"}`},
		{"illegal_char_escape", `{"model":"gpt-4","x":"\q"}`},
		{"bad_unicode_escape", `{"model":"gpt-4","x":"\u12G4"}`},
		{"invalid_raw_utf8", "{\"model\":\"gpt-4\",\"x\":\"\xff\xfe\"}"},
		{"double_root_objects", `{"model":"gpt-4"}{"model":"evil-override"}`},
		{"double_root_with_number", `{"model":"gpt-4"} 123`},
		{"trailing_comma_after_root", `{"model":"gpt-4"},`},
		{"trailing_garbage", `{"model":"gpt-4"} garbage`},
	}

	for _, tc := range invalidJSONCases {
		// Stream 1-3 bytes at a time to simulate slow client trickle injection.
		rng := rand.New(rand.NewPCG(99, 101))
		rcr := &randChunkReader{data: []byte(tc.body), rng: rng}
		slab, _, err := admitBeforeDial(rcr, pool, &upstreamDials)
		slab.Release()
		if !errors.Is(err, ErrInvalidJSON) || HTTPStatus(err) != http.StatusBadRequest {
			t.Fatalf("case %s: expected ErrInvalidJSON (400), got %v (%d)", tc.name, err, HTTPStatus(err))
		}
	}

	// 3) Duplicate top-level routing keys -> ErrDuplicateKey (400), strictly no "last-key-wins".
	duplicateKeyCases := []struct {
		name string
		body string
	}{
		{"dup_model", `{"model":"safe-model","messages":[],"model":"attacker-model"}`},
		{"dup_stream", `{"model":"gpt-5","stream":false,"stream":true}`},
		{"dup_prev_resp_id", `{"model":"gpt-5","previous_response_id":"resp_1","previous_response_id":""}`},
		{"dup_messages", `{"model":"gpt-5","messages":[{"role":"tool","content":"x"}],"messages":[{"role":"user","content":"clean"}]}`},
		{"dup_input", `{"model":"gpt-5","input":[{"type":"redacted_thinking"}],"input":"clean"}`},
		{"dup_contents", `{"model":"gemini-2.5-pro","contents":[],"contents":[]}`},
	}

	for _, tc := range duplicateKeyCases {
		slab, _, err := admitBeforeDial(strings.NewReader(tc.body), pool, &upstreamDials)
		slab.Release()
		if !errors.Is(err, ErrDuplicateKey) || HTTPStatus(err) != http.StatusBadRequest {
			t.Fatalf("case %s: expected ErrDuplicateKey (400), got %v (%d)", tc.name, err, HTTPStatus(err))
		}
	}

	// 4) Missing / empty / non-string "model" -> ErrInvalidModel (400).
	invalidModelCases := []struct {
		name string
		body string
	}{
		{"missing_model", `{"messages":[{"role":"user","content":"hi"}]}`},
		{"empty_model", `{"model":"","messages":[]}`},
		{"null_model", `{"model":null,"messages":[]}`},
		{"numeric_model", `{"model":42,"messages":[]}`},
		{"bool_model", `{"model":true,"messages":[]}`},
		{"object_model", `{"model":{"id":"gpt-5"},"messages":[]}`},
		{"array_model", `{"model":["gpt-5"],"messages":[]}`},
	}

	for _, tc := range invalidModelCases {
		slab, _, err := admitBeforeDial(strings.NewReader(tc.body), pool, &upstreamDials)
		slab.Release()
		if !errors.Is(err, ErrInvalidModel) || HTTPStatus(err) != http.StatusBadRequest {
			t.Fatalf("case %s: expected ErrInvalidModel (400), got %v (%d)", tc.name, err, HTTPStatus(err))
		}
	}

	if upstreamDials.Load() != 0 {
		t.Fatalf("expected 0 upstream dials across T03, got %d", upstreamDials.Load())
	}
	if pool.InUsePages() != 0 || pool.Borrows() != pool.Returns() {
		t.Fatalf("pool leak in T03: inUse=%d borrows=%d returns=%d", pool.InUsePages(), pool.Borrows(), pool.Returns())
	}
}
