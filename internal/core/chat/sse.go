package chat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const sseLimit = 1 << 20

// scanSSE never buffers an unbounded line. Once poisoned, an entire event
// (including a subsequent data: [DONE] line) is discarded up to its delimiter.
func scanSSE(r io.Reader, event func([]byte) bool, skipped func()) error {
	br := bufio.NewReader(r)
	var line, data []byte
	var poisoned, hasData bool
	flush := func() bool {
		stop := false
		if poisoned {
			skipped()
		} else if hasData {
			stop = event(data)
		}
		data, hasData, poisoned = data[:0], false, false
		return stop
	}
	var longLine bool
	for {
		part, err := br.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull && err != io.EOF {
			return err // a read error is not EOF: don't flush an uncertain tail
		}
		part = bytes.TrimSuffix(part, []byte{'\n'})
		if !longLine && len(line)+len(part) <= sseLimit+1 {
			line = append(line, part...)
		} else {
			longLine = true
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != io.EOF {
			line = bytes.TrimSuffix(line, []byte{'\r'})
		}
		switch {
		case longLine || len(line) > sseLimit:
			poisoned = true
		case len(line) == 0:
			if flush() {
				return nil
			}
		case !poisoned && bytes.HasPrefix(line, []byte("data:")):
			value := bytes.TrimPrefix(line[5:], []byte{' '})
			n := len(data) + len(value)
			if hasData {
				n++
			}
			if n > sseLimit {
				poisoned = true
			} else {
				if hasData {
					data = append(data, '\n')
				}
				data, hasData = append(data, value...), true
			}
		}
		line, longLine = line[:0], false
		if err == io.EOF {
			flush()
			return nil
		}
	}
}

type Usage struct{ Input, Output, Reasoning, Total, CacheRead, CacheWrite uint64 }

// Snapshot is cumulative within one Send, including usage (not an increment).
type Snapshot struct {
	Text, Reasoning string
	Usage           Usage
}

type stream struct {
	now                                                        func() time.Time
	firstTokenAt                                               time.Time
	hasFirstToken                                              bool
	text, primary, secondary                                   strings.Builder
	usage                                                      Usage
	published, skipped, done                                   bool
	hasTool, finished, toolStop, badBatch, hasReasoningContent bool
	blocks                                                     map[int]*wireBlock
	callCount, argumentBytes                                   int
	failure                                                    *Failure
	rejection                                                  rejection
	publish                                                    func(Snapshot)
	publishDelta                                               func(DeltaChunk)
	barrier                                                    *ports.PublishBarrier
	responseID                                                 string
}

func (s *stream) emitProgress(answer, first, second string, usageChanged bool) {
	s.text.WriteString(answer)
	s.primary.WriteString(first)
	s.secondary.WriteString(second)
	s.published = true
	if s.barrier != nil {
		s.barrier.MarkPublished()
	}
	if s.publishDelta != nil {
		s.publishDelta(DeltaChunk{
			TextDelta:      answer,
			PrimaryDelta:   first,
			SecondaryDelta: second,
			Usage:          s.usage,
			UsageChanged:   usageChanged,
		})
	}
	if s.publish != nil {
		s.publish(s.snapshot())
	}
}

// The retry barrier also observes usage and tool envelopes. Neither establishes TTFT.
func (s *stream) markFirstToken() {
	if !s.hasFirstToken && !s.skipped && !s.badBatch {
		s.firstTokenAt, s.hasFirstToken = s.now(), true
	}
}

func (s *stream) snapshot() Snapshot {
	reason := s.primary.String()
	if reason == "" {
		reason = s.secondary.String()
	}
	return Snapshot{s.text.String(), reason, s.usage}
}

type object map[string]json.RawMessage

func unpack(raw json.RawMessage) object {
	var m object
	_ = json.Unmarshal(raw, &m)
	return m
}

func text(m object, name string) string {
	var v string
	_ = json.Unmarshal(m[name], &v)
	return v
}

func stringField(m object, key string) bool {
	v := m[key]
	return len(v) > 0 && v[0] == '"'
}

func nonNull(raw json.RawMessage) bool {
	return len(raw) != 0 && !bytes.Equal(raw, []byte("null"))
}

func tokens(m object, name string) uint64 {
	var v uint64
	_ = json.Unmarshal(m[name], &v)
	return v
}

const (
	maxToolCalls      = 16
	maxCallArguments  = 16 << 10
	maxBatchArguments = 64 << 10
)

// Indexed wire data is separate from UI snapshots. Original Messages fields
// (notably redacted data) survive; only streamed fields are replaced at seal.
type wireBlock struct {
	original         object
	kind             string
	id, name, args   strings.Builder
	value, signature strings.Builder
	closed           bool
}

func jsonObject(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && json.Valid(raw)
}

func (s *stream) addBlock(index int, kind string) *wireBlock {
	if kind == "tool_use" {
		s.hasTool, s.published = true, true
		s.callCount++
		if s.callCount > maxToolCalls {
			s.badBatch = true
			return nil
		}
	}
	if s.blocks == nil {
		s.blocks = make(map[int]*wireBlock)
	}
	b := &wireBlock{kind: kind}
	s.blocks[index] = b
	return b
}

func (s *stream) addArguments(b *wireBlock, fragment string) {
	if b.args.Len()+len(fragment) > maxCallArguments || s.argumentBytes+len(fragment) > maxBatchArguments {
		s.badBatch = true
		return
	}
	s.argumentBytes += len(fragment)
	b.args.WriteString(fragment)
}

func (s *stream) messageBlock(event string, m, block object) {
	kind := text(block, "type")
	if kind == "tool_use" || kind == "input_json_delta" {
		s.hasTool, s.published = true, true
	}
	var index *int
	if json.Unmarshal(m["index"], &index) != nil || index == nil || *index < 0 {
		s.badBatch = true
		return
	}
	b := s.blocks[*index]
	if event == "content_block_start" {
		if b != nil || kind == "" {
			s.badBatch = true
			return
		}
		b = s.addBlock(*index, kind)
		if b == nil {
			return
		}
		b.original = block
		switch kind {
		case "text", "thinking":
			if !stringField(block, kind) {
				s.badBatch = true
				return
			}
			b.value.WriteString(text(block, kind))
			if kind == "thinking" && block["signature"] != nil {
				if !stringField(block, "signature") {
					s.badBatch = true
					return
				}
				b.signature.WriteString(text(block, "signature"))
			}
		case "redacted_thinking":
			if !stringField(block, "data") {
				s.badBatch = true
			}
		case "tool_use":
			b.id.WriteString(text(block, "id"))
			b.name.WriteString(text(block, "name"))
			if input := block["input"]; input != nil && !bytes.Equal(input, []byte("{}")) {
				if len(input) > maxCallArguments || !jsonObject(input) {
					s.badBatch = true
					return
				}
				if len(unpack(input)) != 0 {
					s.addArguments(b, string(input))
				}
			}
		default:
			s.badBatch = true
		}
		return
	}
	if b == nil || b.closed {
		s.badBatch = true
		return
	}
	if event == "content_block_stop" {
		b.closed = true
		return
	}
	var key string
	var dst *strings.Builder
	switch {
	case b.kind == "text" && kind == "text_delta":
		key, dst = "text", &b.value
	case b.kind == "thinking" && kind == "thinking_delta":
		key, dst = "thinking", &b.value
	case b.kind == "thinking" && kind == "signature_delta":
		key, dst = "signature", &b.signature
	case b.kind == "tool_use" && kind == "input_json_delta":
		key = "partial_json"
	default:
		s.badBatch = true
		return
	}
	var fragment *string
	if json.Unmarshal(block[key], &fragment) != nil || fragment == nil {
		s.badBatch = true
		return
	}
	if dst != nil {
		dst.WriteString(*fragment)
	} else {
		s.addArguments(b, *fragment)
	}
}

func (s *stream) chatTools(raw json.RawMessage) bool {
	if !nonNull(raw) {
		return false
	}
	var calls []struct {
		Index    *int
		ID, Type string
		Function struct {
			Name      string
			Arguments json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &calls); err != nil {
		s.hasTool, s.published, s.badBatch = true, true, true
		return false
	}
	output := false
	for _, d := range calls {
		s.hasTool, s.published = true, true
		if d.Index == nil || *d.Index < 0 || *d.Index >= maxToolCalls || d.Type != "" && d.Type != "function" {
			s.badBatch = true
			continue
		}
		b := s.blocks[*d.Index]
		if b == nil {
			b = s.addBlock(*d.Index, "tool_use")
			if b == nil {
				continue
			}
		}
		b.id.WriteString(d.ID)
		b.name.WriteString(d.Function.Name)
		output = output || d.Function.Name != ""
		if d.Function.Arguments != nil {
			var fragment *string
			if json.Unmarshal(d.Function.Arguments, &fragment) != nil || fragment == nil {
				s.badBatch = true
				continue
			}
			s.addArguments(b, *fragment)
			output = output || *fragment != ""
		}
	}
	return output
}

// Validate the whole batch before exposing any executable calls or wire state.
func (s *stream) toolBatch(q Plan, specs []ToolSpec) ([]ToolCall, any, bool) {
	if !s.done || !s.toolStop || s.skipped || s.badBatch || s.callCount == 0 || s.callCount > maxToolCalls {
		return nil, nil, false
	}
	var calls []ToolCall
	var content, functions []any
	seen := make(map[string]bool)
	total := 0
	for i, index := range slices.Sorted(maps.Keys(s.blocks)) {
		b := s.blocks[index]
		if i != index || q.Protocol == Messages && !b.closed {
			return nil, nil, false
		}
		if b.kind == "tool_use" {
			c := ToolCall{b.id.String(), b.name.String(), b.args.String()}
			if c.Arguments == "" {
				c.Arguments = "{}"
			}
			total += len(c.Arguments)
			if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Name) == "" || seen[c.ID] || total > maxBatchArguments || !jsonObject([]byte(c.Arguments)) || !slices.ContainsFunc(specs, func(spec ToolSpec) bool { return spec.Name == c.Name }) {
				return nil, nil, false
			}
			seen[c.ID] = true
			calls = append(calls, c)
			if q.Protocol == Messages {
				b.original["input"] = json.RawMessage(c.Arguments)
			} else {
				functions = append(functions, map[string]any{"type": "function", "id": c.ID, "function": map[string]string{"name": c.Name, "arguments": c.Arguments}})
			}
		} else if b.kind == "text" || b.kind == "thinking" {
			b.original[b.kind], _ = json.Marshal(b.value.String())
			if b.kind == "thinking" && (b.signature.Len() > 0 || b.original["signature"] != nil) {
				b.original["signature"], _ = json.Marshal(b.signature.String())
			}
		}
		if q.Protocol == Messages {
			content = append(content, b.original)
		}
	}
	assistant := map[string]any{"role": "assistant"}
	if q.Protocol == Messages {
		assistant["content"] = content
	} else {
		assistant["tool_calls"] = functions
		if s.text.Len() > 0 {
			assistant["content"] = s.text.String()
		}
		if s.hasReasoningContent {
			assistant["reasoning_content"] = s.primary.String()
		}
	}
	return calls, assistant, true
}

func (s *stream) finish(reason, toolReason string) {
	if reason != "" {
		if s.finished {
			s.badBatch = true
		}
		s.finished, s.toolStop = true, reason == toolReason
	}
}

func (s *stream) frame(q Plan, data []byte) bool {
	if q.Protocol == Responses {
		return s.responsesFrame(q, data)
	}
	if q.Protocol == ChatCompletions && bytes.Equal(bytes.Trim(data, " \t"), []byte("[DONE]")) {
		s.done = true
		return true
	}
	m := unpack(data)
	if m == nil {
		s.skipped = true
		return false
	}
	before := s.usage
	var answer, first, second string
	var toolOutput bool
	kind := text(m, "type")
	providerError := kind == "error" || nonNull(m["error"])
	if q.Protocol == Messages {
		switch kind {
		case "message_stop":
			if !providerError {
				s.done = true
				return true
			}
		case "content_block_start", "content_block_delta", "content_block_stop":
			block := unpack(m["delta"])
			if kind == "content_block_start" {
				block = unpack(m["content_block"])
			}
			if q.Tools || text(block, "type") == "tool_use" || text(block, "type") == "input_json_delta" {
				if s.finished {
					s.badBatch = true
				}
				s.messageBlock(kind, m, block)
			}
			switch text(block, "type") {
			case "tool_use":
				toolOutput = kind == "content_block_start" && strings.TrimSpace(text(block, "name")) != ""
			case "input_json_delta":
				toolOutput = kind == "content_block_delta" && text(block, "partial_json") != ""
			case "text_delta", "text":
				answer = text(block, "text")
			case "thinking_delta", "thinking":
				first = text(block, "thinking")
			}
		case "message_start", "message_delta":
			if kind == "message_delta" {
				s.finish(text(unpack(m["delta"]), "stop_reason"), "tool_use")
			}
			usage := unpack(m["usage"])
			if kind == "message_start" {
				usage = unpack(unpack(m["message"])["usage"])
			}
			s.usage.Input = max(s.usage.Input, tokens(usage, "input_tokens"))
			s.usage.Output = max(s.usage.Output, tokens(usage, "output_tokens"))
			s.usage.CacheRead = max(s.usage.CacheRead, tokens(usage, "cache_read_input_tokens"))
			s.usage.CacheWrite = max(s.usage.CacheWrite, tokens(usage, "cache_creation_input_tokens"))
		case "ping", "error":
		default:
			if q.Tools {
				s.skipped = true
			}
		}
	} else {
		var choices []object
		raw := m["choices"]
		if raw == nil && q.Tools && m["usage"] == nil && !providerError || raw != nil && json.Unmarshal(raw, &choices) != nil {
			s.skipped = true
		} else {
			selected := false
			for _, c := range choices {
				var index *int
				if c["index"] != nil && json.Unmarshal(c["index"], &index) != nil {
					s.skipped = true
					continue
				}
				// Legacy text-only relays omit the index on their sole choice.
				// Tool transcripts must never infer which choice owns a call.
				if index == nil && (q.Tools || len(choices) != 1) {
					s.skipped = true
					continue
				}
				if index != nil && *index != 0 {
					continue
				}
				if selected {
					s.skipped = true
					continue
				}
				selected = true
				d, reason := unpack(c["delta"]), text(c, "finish_reason")
				if q.Tools {
					// A final choice may omit delta, but a malformed one is not empty.
					if s.finished || d == nil && (nonNull(c["delta"]) || reason == "") ||
						nonNull(c["finish_reason"]) && !stringField(c, "finish_reason") {
						s.badBatch = true
					}
					for _, key := range []string{"content", "reasoning", "reasoning_content"} {
						if nonNull(d[key]) && !stringField(d, key) {
							s.badBatch = true
						}
					}
				}
				answer, first, second = text(d, "content"), text(d, "reasoning_content"), text(d, "reasoning")
				if stringField(d, "reasoning_content") {
					s.hasReasoningContent = true
				}
				toolOutput = s.chatTools(d["tool_calls"])
				s.finish(reason, "tool_calls")
			}
		}
		u := unpack(m["usage"])
		s.usage.Input = max(s.usage.Input, tokens(u, "prompt_tokens"))
		s.usage.Output = max(s.usage.Output, tokens(u, "completion_tokens"))
		s.usage.Total = max(s.usage.Total, tokens(u, "total_tokens"))
		s.usage.Reasoning = max(s.usage.Reasoning, tokens(unpack(u["completion_tokens_details"]), "reasoning_tokens"))
		s.usage.CacheRead = max(s.usage.CacheRead, tokens(unpack(u["prompt_tokens_details"]), "cached_tokens"))
	}
	if !providerError && (answer != "" || first != "" || second != "" || toolOutput) {
		s.markFirstToken()
	}
	if answer != "" || first != "" || second != "" || s.usage != before {
		s.emitProgress(answer, first, second, s.usage != before)
	}
	if providerError {
		s.failure = &Failure{"providerError", 200}
		if !s.published && !s.skipped && !s.badBatch {
			s.rejection = classify(q, data)
		}
		return true
	}
	return false
}
