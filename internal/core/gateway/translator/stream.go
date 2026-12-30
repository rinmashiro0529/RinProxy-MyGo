package translator

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"cpa-quota-mygo/internal/core/ports"
)

// TranslateSSEStream wraps an upstream SSE response body, translating each SSE
// frame from source protocol to target protocol via CanonicalStreamEvent.
// Uses bufio.Reader.ReadBytes('\n') rather than bufio.Scanner so arbitrarily
// large valid JSON SSE lines are never truncated or rejected at 64 KiB.
func TranslateSSEStream(source, target ports.WireProtocol, body io.ReadCloser) io.ReadCloser {
	if body == nil || source == target {
		return body
	}
	pr, pw := io.Pipe()
	go func() {
		defer body.Close()
		err := TranslateSSE(source, target, body, pw)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()
	return pr
}

// TranslateSSE reads SSE frames from r in source protocol and writes translated
// SSE frames to w in target protocol.
func TranslateSSE(source, target ports.WireProtocol, r io.Reader, w io.Writer) error {
	if !isKnownProtocol(source) || !isKnownProtocol(target) {
		return newUnsupportedConversionError(source, target, "unknown wire protocol", "unknown_protocol")
	}
	if source == target {
		_, err := io.Copy(w, r)
		return err
	}

	dec := NewStreamDecoder(source)
	enc := NewStreamEncoder(target)
	br := bufio.NewReaderSize(r, 32*1024)

	var eventName string
	var dataLines []string

	flushEvent := func() error {
		if len(dataLines) == 0 && eventName == "" {
			return nil
		}
		payload := strings.Join(dataLines, "\n")
		evName := eventName
		eventName = ""
		dataLines = dataLines[:0]

		events, err := dec.DecodeFrame(evName, payload)
		if err != nil {
			return err
		}
		for _, ev := range events {
			if err := enc.WriteEvent(w, ev); err != nil {
				return err
			}
		}
		return nil
	}

	for {
		lineBytes, readErr := br.ReadBytes('\n')
		if len(lineBytes) > 0 {
			line := strings.TrimRight(string(lineBytes), "\r\n")
			if line == "" {
				if err := flushEvent(); err != nil {
					return err
				}
			} else if strings.HasPrefix(line, ":") {
				// SSE comment keepalive: ignore.
			} else if strings.HasPrefix(line, "event:") {
				eventName = strings.TrimSpace(line[len("event:"):])
			} else if strings.HasPrefix(line, "data:") {
				data := line[len("data:"):]
				if strings.HasPrefix(data, " ") {
					data = data[1:]
				}
				dataLines = append(dataLines, data)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if err := flushEvent(); err != nil {
					return err
				}
				return enc.Finish(w)
			}
			return readErr
		}
	}
}

// StreamDecoder converts wire SSE frames from one protocol into CanonicalStreamEvents.
type StreamDecoder struct {
	protocol    ports.WireProtocol
	started     bool
	responseID  string
	model       string
	lastUsage   *CanonicalUsage
}

func NewStreamDecoder(protocol ports.WireProtocol) *StreamDecoder {
	return &StreamDecoder{protocol: protocol}
}

func (d *StreamDecoder) DecodeFrame(eventName, data string) ([]CanonicalStreamEvent, error) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return nil, nil
	}
	if trimmed == "[DONE]" {
		return []CanonicalStreamEvent{{Kind: EventMessageStop, ResponseID: d.responseID, Model: d.model}}, nil
	}

	switch d.protocol {
	case ports.ProtocolOpenAIChat:
		return d.decodeOpenAIChatFrame(trimmed)
	case ports.ProtocolOpenAIResponses:
		return d.decodeOpenAIResponsesFrame(eventName, trimmed)
	case ports.ProtocolAnthropic:
		return d.decodeAnthropicFrame(eventName, trimmed)
	case ports.ProtocolGemini:
		return d.decodeGeminiFrame(trimmed)
	default:
		return nil, newUnsupportedConversionError(d.protocol, "", "unsupported stream source", "unknown_protocol")
	}
}

func (d *StreamDecoder) decodeOpenAIChatFrame(data string) ([]CanonicalStreamEvent, error) {
	var chunk struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Index int `json:"index"`
			Delta struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				ToolCalls []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return nil, fmt.Errorf("decode openai_chat sse frame: %w", err)
	}
	var events []CanonicalStreamEvent
	if chunk.ID != "" {
		d.responseID = chunk.ID
	}
	if chunk.Model != "" {
		d.model = chunk.Model
	}
	if !d.started {
		d.started = true
		events = append(events, CanonicalStreamEvent{
			Kind:       EventMessageStart,
			ResponseID: d.responseID,
			Model:      d.model,
		})
	}
	for _, ch := range chunk.Choices {
		if ch.Delta.Content != "" {
			events = append(events, CanonicalStreamEvent{
				Kind:       EventTextDelta,
				ResponseID: d.responseID,
				Model:      d.model,
				Index:      ch.Index,
				Text:       ch.Delta.Content,
			})
		}
		for _, tc := range ch.Delta.ToolCalls {
			if tc.ID != "" || tc.Function.Name != "" {
				events = append(events, CanonicalStreamEvent{
					Kind:          EventToolCallStart,
					ResponseID:    d.responseID,
					Model:         d.model,
					Index:         tc.Index,
					ToolCallID:    tc.ID,
					ToolName:      tc.Function.Name,
					ToolArgsDelta: tc.Function.Arguments,
				})
			} else if tc.Function.Arguments != "" {
				events = append(events, CanonicalStreamEvent{
					Kind:          EventToolCallDelta,
					ResponseID:    d.responseID,
					Model:         d.model,
					Index:         tc.Index,
					ToolArgsDelta: tc.Function.Arguments,
				})
			}
		}
		if ch.FinishReason != "" {
			var u *CanonicalUsage
			if chunk.Usage != nil {
				u = &CanonicalUsage{
					InputTokens:  chunk.Usage.PromptTokens,
					OutputTokens: chunk.Usage.CompletionTokens,
				}
			}
			events = append(events, CanonicalStreamEvent{
				Kind:         EventMessageDelta,
				ResponseID:   d.responseID,
				Model:        d.model,
				FinishReason: normalizeFinishReason(ch.FinishReason),
				Usage:        u,
			})
		}
	}
	if len(chunk.Choices) == 0 && chunk.Usage != nil {
		events = append(events, CanonicalStreamEvent{
			Kind:       EventMessageDelta,
			ResponseID: d.responseID,
			Model:      d.model,
			Usage: &CanonicalUsage{
				InputTokens:  chunk.Usage.PromptTokens,
				OutputTokens: chunk.Usage.CompletionTokens,
			},
		})
	}
	return events, nil
}

func (d *StreamDecoder) decodeOpenAIResponsesFrame(eventName, data string) ([]CanonicalStreamEvent, error) {
	var frame struct {
		Type     string `json:"type"`
		Delta    string `json:"delta"`
		CallID   string `json:"call_id"`
		Name     string `json:"name"`
		Response *struct {
			ID     string `json:"id"`
			Model  string `json:"model"`
			Status string `json:"status"`
			Usage  *struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		} `json:"response"`
		Item *struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
			Name   string `json:"name"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(data), &frame); err != nil {
		return nil, fmt.Errorf("decode openai_responses sse frame: %w", err)
	}
	typ := frame.Type
	if typ == "" {
		typ = eventName
	}
	switch typ {
	case "response.created":
		if frame.Response != nil {
			d.responseID = frame.Response.ID
			d.model = frame.Response.Model
		}
		d.started = true
		return []CanonicalStreamEvent{{
			Kind:       EventMessageStart,
			ResponseID: d.responseID,
			Model:      d.model,
		}}, nil
	case "response.output_text.delta":
		return []CanonicalStreamEvent{{
			Kind:       EventTextDelta,
			ResponseID: d.responseID,
			Model:      d.model,
			Text:       frame.Delta,
		}}, nil
	case "response.output_item.added":
		if frame.Item != nil && frame.Item.Type == "function_call" {
			return []CanonicalStreamEvent{{
				Kind:       EventToolCallStart,
				ResponseID: d.responseID,
				Model:      d.model,
				ToolCallID: frame.Item.CallID,
				ToolName:   frame.Item.Name,
			}}, nil
		}
		return nil, nil
	case "response.function_call_arguments.delta":
		return []CanonicalStreamEvent{{
			Kind:          EventToolCallDelta,
			ResponseID:    d.responseID,
			Model:         d.model,
			ToolCallID:    frame.CallID,
			ToolName:      frame.Name,
			ToolArgsDelta: frame.Delta,
		}}, nil
	case "response.completed":
		var u *CanonicalUsage
		if frame.Response != nil && frame.Response.Usage != nil {
			u = &CanonicalUsage{
				InputTokens:  frame.Response.Usage.InputTokens,
				OutputTokens: frame.Response.Usage.OutputTokens,
			}
		}
		return []CanonicalStreamEvent{
			{
				Kind:         EventMessageDelta,
				ResponseID:   d.responseID,
				Model:        d.model,
				FinishReason: "stop",
				Usage:        u,
			},
			{
				Kind:       EventMessageStop,
				ResponseID: d.responseID,
				Model:      d.model,
			},
		}, nil
	default:
		return nil, nil
	}
}

func (d *StreamDecoder) decodeAnthropicFrame(eventName, data string) ([]CanonicalStreamEvent, error) {
	var frame struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message *struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage *struct {
				InputTokens int64 `json:"input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		ContentBlock *struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"content_block"`
		Delta *struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
		Usage *struct {
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &frame); err != nil {
		return nil, fmt.Errorf("decode anthropic sse frame: %w", err)
	}
	typ := frame.Type
	if typ == "" {
		typ = eventName
	}
	switch typ {
	case "message_start":
		if frame.Message != nil {
			d.responseID = frame.Message.ID
			d.model = frame.Message.Model
			if frame.Message.Usage != nil {
				d.lastUsage = &CanonicalUsage{InputTokens: frame.Message.Usage.InputTokens}
			}
		}
		d.started = true
		return []CanonicalStreamEvent{{
			Kind:       EventMessageStart,
			ResponseID: d.responseID,
			Model:      d.model,
		}}, nil
	case "content_block_start":
		if frame.ContentBlock != nil && frame.ContentBlock.Type == "tool_use" {
			return []CanonicalStreamEvent{{
				Kind:       EventToolCallStart,
				ResponseID: d.responseID,
				Model:      d.model,
				Index:      frame.Index,
				ToolCallID: frame.ContentBlock.ID,
				ToolName:   frame.ContentBlock.Name,
			}}, nil
		}
		return nil, nil
	case "content_block_delta":
		if frame.Delta == nil {
			return nil, nil
		}
		switch frame.Delta.Type {
		case "text_delta":
			return []CanonicalStreamEvent{{
				Kind:       EventTextDelta,
				ResponseID: d.responseID,
				Model:      d.model,
				Index:      frame.Index,
				Text:       frame.Delta.Text,
			}}, nil
		case "thinking_delta":
			return []CanonicalStreamEvent{{
				Kind:       EventThinkingDelta,
				ResponseID: d.responseID,
				Model:      d.model,
				Index:      frame.Index,
				Thinking:   frame.Delta.Thinking,
			}}, nil
		case "input_json_delta":
			return []CanonicalStreamEvent{{
				Kind:          EventToolCallDelta,
				ResponseID:    d.responseID,
				Model:         d.model,
				Index:         frame.Index,
				ToolArgsDelta: frame.Delta.PartialJSON,
			}}, nil
		}
		return nil, nil
	case "message_delta":
		var u *CanonicalUsage
		if d.lastUsage != nil || frame.Usage != nil {
			u = &CanonicalUsage{}
			if d.lastUsage != nil {
				u.InputTokens = d.lastUsage.InputTokens
			}
			if frame.Usage != nil {
				u.OutputTokens = frame.Usage.OutputTokens
			}
		}
		reason := ""
		if frame.Delta != nil {
			reason = normalizeFinishReason(frame.Delta.StopReason)
		}
		return []CanonicalStreamEvent{{
			Kind:         EventMessageDelta,
			ResponseID:   d.responseID,
			Model:        d.model,
			FinishReason: reason,
			Usage:        u,
		}}, nil
	case "message_stop":
		return []CanonicalStreamEvent{{
			Kind:       EventMessageStop,
			ResponseID: d.responseID,
			Model:      d.model,
		}}, nil
	default:
		return nil, nil
	}
}

func (d *StreamDecoder) decodeGeminiFrame(data string) ([]CanonicalStreamEvent, error) {
	var frame struct {
		ModelVersion string `json:"modelVersion"`
		Candidates   []struct {
			Content      geminiContent `json:"content"`
			FinishReason string        `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata *struct {
			PromptTokenCount     int64 `json:"promptTokenCount"`
			CandidatesTokenCount int64 `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal([]byte(data), &frame); err != nil {
		return nil, fmt.Errorf("decode gemini sse frame: %w", err)
	}
	if frame.ModelVersion != "" {
		d.model = frame.ModelVersion
	}
	var events []CanonicalStreamEvent
	if !d.started {
		d.started = true
		events = append(events, CanonicalStreamEvent{
			Kind:  EventMessageStart,
			Model: d.model,
		})
	}
	for _, cand := range frame.Candidates {
		for _, p := range cand.Content.Parts {
			if p.FunctionCall != nil {
				events = append(events, CanonicalStreamEvent{
					Kind:          EventToolCallStart,
					Model:         d.model,
					ToolCallID:    "call_" + p.FunctionCall.Name,
					ToolName:      p.FunctionCall.Name,
					ToolArgsDelta: rawJSONAsString(p.FunctionCall.Args),
				})
			} else if p.Thought && p.Text != "" {
				events = append(events, CanonicalStreamEvent{
					Kind:     EventThinkingDelta,
					Model:    d.model,
					Thinking: p.Text,
				})
			} else if p.Text != "" {
				events = append(events, CanonicalStreamEvent{
					Kind:  EventTextDelta,
					Model: d.model,
					Text:  p.Text,
				})
			}
		}
		if cand.FinishReason != "" {
			var u *CanonicalUsage
			if frame.UsageMetadata != nil {
				u = &CanonicalUsage{
					InputTokens:  frame.UsageMetadata.PromptTokenCount,
					OutputTokens: frame.UsageMetadata.CandidatesTokenCount,
				}
			}
			events = append(events, CanonicalStreamEvent{
				Kind:         EventMessageDelta,
				Model:        d.model,
				FinishReason: normalizeFinishReason(cand.FinishReason),
				Usage:        u,
			})
		}
	}
	return events, nil
}

// StreamEncoder converts CanonicalStreamEvents into wire SSE frames for a target protocol.
type StreamEncoder struct {
	protocol         ports.WireProtocol
	started          bool
	textBlockOpen    bool
	toolBlockOpen    bool
	currentBlockIdx  int
	finished         bool
	responseID       string
	model            string
	lastFinishReason string
	lastUsage        *CanonicalUsage
}

func NewStreamEncoder(protocol ports.WireProtocol) *StreamEncoder {
	return &StreamEncoder{protocol: protocol}
}

func (e *StreamEncoder) ensureMeta(ev CanonicalStreamEvent) {
	if ev.ResponseID != "" {
		e.responseID = ev.ResponseID
	}
	if e.responseID == "" {
		e.responseID = "msg_translated"
	}
	if ev.Model != "" {
		e.model = ev.Model
	}
}

func (e *StreamEncoder) WriteEvent(w io.Writer, ev CanonicalStreamEvent) error {
	e.ensureMeta(ev)
	switch e.protocol {
	case ports.ProtocolOpenAIChat:
		return e.writeOpenAIChat(w, ev)
	case ports.ProtocolOpenAIResponses:
		return e.writeOpenAIResponses(w, ev)
	case ports.ProtocolAnthropic:
		return e.writeAnthropic(w, ev)
	case ports.ProtocolGemini:
		return e.writeGemini(w, ev)
	default:
		return newUnsupportedConversionError("", e.protocol, "unsupported stream target", "unknown_protocol")
	}
}

func (e *StreamEncoder) Finish(w io.Writer) error {
	if e.finished {
		return nil
	}
	return e.WriteEvent(w, CanonicalStreamEvent{
		Kind:         EventMessageStop,
		ResponseID:   e.responseID,
		Model:        e.model,
		FinishReason: e.lastFinishReason,
		Usage:        e.lastUsage,
	})
}

func writeSSEFrame(w io.Writer, eventName string, payload any) error {
	var buf bytes.Buffer
	if eventName != "" {
		buf.WriteString("event: ")
		buf.WriteString(eventName)
		buf.WriteByte('\n')
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	buf.WriteString("data: ")
	buf.Write(raw)
	buf.WriteString("\n\n")
	_, err = w.Write(buf.Bytes())
	return err
}

func (e *StreamEncoder) writeOpenAIChat(w io.Writer, ev CanonicalStreamEvent) error {
	switch ev.Kind {
	case EventMessageStart:
		e.started = true
		return writeSSEFrame(w, "", map[string]any{
			"id":     e.responseID,
			"object": "chat.completion.chunk",
			"model":  e.model,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant"},
				"finish_reason": nil,
			}},
		})
	case EventTextDelta:
		if !e.started {
			if err := e.writeOpenAIChat(w, CanonicalStreamEvent{Kind: EventMessageStart, ResponseID: e.responseID, Model: e.model}); err != nil {
				return err
			}
		}
		return writeSSEFrame(w, "", map[string]any{
			"id":     e.responseID,
			"object": "chat.completion.chunk",
			"model":  e.model,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"content": ev.Text},
				"finish_reason": nil,
			}},
		})
	case EventToolCallStart:
		if !e.started {
			if err := e.writeOpenAIChat(w, CanonicalStreamEvent{Kind: EventMessageStart, ResponseID: e.responseID, Model: e.model}); err != nil {
				return err
			}
		}
		return writeSSEFrame(w, "", map[string]any{
			"id":     e.responseID,
			"object": "chat.completion.chunk",
			"model":  e.model,
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index": ev.Index,
						"id":    ev.ToolCallID,
						"type":  "function",
						"function": map[string]any{
							"name":      ev.ToolName,
							"arguments": ev.ToolArgsDelta,
						},
					}},
				},
				"finish_reason": nil,
			}},
		})
	case EventToolCallDelta:
		return writeSSEFrame(w, "", map[string]any{
			"id":     e.responseID,
			"object": "chat.completion.chunk",
			"model":  e.model,
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index":    ev.Index,
						"function": map[string]any{"arguments": ev.ToolArgsDelta},
					}},
				},
				"finish_reason": nil,
			}},
		})
	case EventMessageDelta:
		if ev.FinishReason != "" {
			e.lastFinishReason = ev.FinishReason
		}
		if ev.Usage != nil {
			e.lastUsage = ev.Usage
		}
		reason := ev.FinishReason
		if reason == "" {
			reason = "stop"
		}
		frame := map[string]any{
			"id":     e.responseID,
			"object": "chat.completion.chunk",
			"model":  e.model,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{},
				"finish_reason": reason,
			}},
		}
		if ev.Usage != nil {
			frame["usage"] = map[string]any{
				"prompt_tokens":     ev.Usage.InputTokens,
				"completion_tokens": ev.Usage.OutputTokens,
				"total_tokens":      ev.Usage.InputTokens + ev.Usage.OutputTokens,
			}
		}
		return writeSSEFrame(w, "", frame)
	case EventMessageStop:
		if e.finished {
			return nil
		}
		e.finished = true
		_, err := io.WriteString(w, "data: [DONE]\n\n")
		return err
	default:
		return nil
	}
}

func (e *StreamEncoder) writeOpenAIResponses(w io.Writer, ev CanonicalStreamEvent) error {
	switch ev.Kind {
	case EventMessageStart:
		e.started = true
		return writeSSEFrame(w, "response.created", map[string]any{
			"type": "response.created",
			"response": map[string]any{
				"id":    e.responseID,
				"model": e.model,
			},
		})
	case EventTextDelta:
		if !e.started {
			if err := e.writeOpenAIResponses(w, CanonicalStreamEvent{Kind: EventMessageStart, ResponseID: e.responseID, Model: e.model}); err != nil {
				return err
			}
		}
		return writeSSEFrame(w, "response.output_text.delta", map[string]any{
			"type":  "response.output_text.delta",
			"delta": ev.Text,
		})
	case EventToolCallStart:
		if !e.started {
			if err := e.writeOpenAIResponses(w, CanonicalStreamEvent{Kind: EventMessageStart, ResponseID: e.responseID, Model: e.model}); err != nil {
				return err
			}
		}
		if err := writeSSEFrame(w, "response.output_item.added", map[string]any{
			"type": "response.output_item.added",
			"item": map[string]any{
				"type":    "function_call",
				"call_id": ev.ToolCallID,
				"name":    ev.ToolName,
			},
		}); err != nil {
			return err
		}
		if ev.ToolArgsDelta != "" {
			return writeSSEFrame(w, "response.function_call_arguments.delta", map[string]any{
				"type":    "response.function_call_arguments.delta",
				"call_id": ev.ToolCallID,
				"name":    ev.ToolName,
				"delta":   ev.ToolArgsDelta,
			})
		}
		return nil
	case EventToolCallDelta:
		return writeSSEFrame(w, "response.function_call_arguments.delta", map[string]any{
			"type":    "response.function_call_arguments.delta",
			"call_id": ev.ToolCallID,
			"delta":   ev.ToolArgsDelta,
		})
	case EventMessageDelta:
		if ev.FinishReason != "" {
			e.lastFinishReason = ev.FinishReason
		}
		if ev.Usage != nil {
			e.lastUsage = ev.Usage
		}
		return nil
	case EventMessageStop:
		if e.finished {
			return nil
		}
		e.finished = true
		respObj := map[string]any{
			"id":     e.responseID,
			"status": "completed",
			"model":  e.model,
		}
		if e.lastUsage != nil {
			respObj["usage"] = map[string]any{
				"input_tokens":  e.lastUsage.InputTokens,
				"output_tokens": e.lastUsage.OutputTokens,
			}
		}
		return writeSSEFrame(w, "response.completed", map[string]any{
			"type":     "response.completed",
			"response": respObj,
		})
	default:
		return nil
	}
}

func (e *StreamEncoder) writeAnthropic(w io.Writer, ev CanonicalStreamEvent) error {
	switch ev.Kind {
	case EventMessageStart:
		if e.started {
			return nil
		}
		e.started = true
		return writeSSEFrame(w, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":      e.responseID,
				"type":    "message",
				"role":    "assistant",
				"model":   e.model,
				"content": []any{},
				"usage":   map[string]any{"input_tokens": 0, "output_tokens": 0},
			},
		})
	case EventTextDelta:
		if !e.started {
			if err := e.writeAnthropic(w, CanonicalStreamEvent{Kind: EventMessageStart, ResponseID: e.responseID, Model: e.model}); err != nil {
				return err
			}
		}
		if !e.textBlockOpen {
			e.textBlockOpen = true
			if err := writeSSEFrame(w, "content_block_start", map[string]any{
				"type":          "content_block_start",
				"index":         e.currentBlockIdx,
				"content_block": map[string]any{"type": "text", "text": ""},
			}); err != nil {
				return err
			}
		}
		return writeSSEFrame(w, "content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": e.currentBlockIdx,
			"delta": map[string]any{"type": "text_delta", "text": ev.Text},
		})
	case EventToolCallStart:
		if !e.started {
			if err := e.writeAnthropic(w, CanonicalStreamEvent{Kind: EventMessageStart, ResponseID: e.responseID, Model: e.model}); err != nil {
				return err
			}
		}
		if e.textBlockOpen {
			if err := writeSSEFrame(w, "content_block_stop", map[string]any{
				"type":  "content_block_stop",
				"index": e.currentBlockIdx,
			}); err != nil {
				return err
			}
			e.textBlockOpen = false
			e.currentBlockIdx++
		}
		e.toolBlockOpen = true
		if err := writeSSEFrame(w, "content_block_start", map[string]any{
			"type":  "content_block_start",
			"index": e.currentBlockIdx,
			"content_block": map[string]any{
				"type":  "tool_use",
				"id":    ev.ToolCallID,
				"name":  ev.ToolName,
				"input": map[string]any{},
			},
		}); err != nil {
			return err
		}
		if ev.ToolArgsDelta != "" {
			return writeSSEFrame(w, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": e.currentBlockIdx,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": ev.ToolArgsDelta},
			})
		}
		return nil
	case EventToolCallDelta:
		return writeSSEFrame(w, "content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": e.currentBlockIdx,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": ev.ToolArgsDelta},
		})
	case EventMessageDelta:
		if ev.FinishReason != "" {
			e.lastFinishReason = ev.FinishReason
		}
		if ev.Usage != nil {
			e.lastUsage = ev.Usage
		}
		return nil
	case EventMessageStop:
		if e.finished {
			return nil
		}
		e.finished = true
		if e.textBlockOpen || e.toolBlockOpen {
			if err := writeSSEFrame(w, "content_block_stop", map[string]any{
				"type":  "content_block_stop",
				"index": e.currentBlockIdx,
			}); err != nil {
				return err
			}
			e.textBlockOpen = false
			e.toolBlockOpen = false
		}
		outTokens := int64(0)
		if e.lastUsage != nil {
			outTokens = e.lastUsage.OutputTokens
		}
		if err := writeSSEFrame(w, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": toAnthropicStopReason(e.lastFinishReason)},
			"usage": map[string]any{"output_tokens": outTokens},
		}); err != nil {
			return err
		}
		return writeSSEFrame(w, "message_stop", map[string]any{"type": "message_stop"})
	default:
		return nil
	}
}

func (e *StreamEncoder) writeGemini(w io.Writer, ev CanonicalStreamEvent) error {
	switch ev.Kind {
	case EventTextDelta:
		return writeSSEFrame(w, "", map[string]any{
			"modelVersion": e.model,
			"candidates": []map[string]any{{
				"content": map[string]any{
					"role":  "model",
					"parts": []map[string]any{{"text": ev.Text}},
				},
			}},
		})
	case EventToolCallStart:
		args := normalizeJSONArgs(ev.ToolArgsDelta)
		return writeSSEFrame(w, "", map[string]any{
			"modelVersion": e.model,
			"candidates": []map[string]any{{
				"content": map[string]any{
					"role": "model",
					"parts": []map[string]any{{
						"functionCall": map[string]any{
							"name": ev.ToolName,
							"args": json.RawMessage(args),
						},
					}},
				},
			}},
		})
	case EventMessageDelta:
		if ev.FinishReason != "" {
			e.lastFinishReason = ev.FinishReason
		}
		if ev.Usage != nil {
			e.lastUsage = ev.Usage
		}
		frame := map[string]any{
			"modelVersion": e.model,
			"candidates": []map[string]any{{
				"content":      map[string]any{"role": "model", "parts": []any{}},
				"finishReason": toGeminiFinishReason(ev.FinishReason),
			}},
		}
		if ev.Usage != nil {
			frame["usageMetadata"] = map[string]any{
				"promptTokenCount":     ev.Usage.InputTokens,
				"candidatesTokenCount": ev.Usage.OutputTokens,
			}
		}
		return writeSSEFrame(w, "", frame)
	case EventMessageStop:
		e.finished = true
		return nil
	default:
		return nil
	}
}
