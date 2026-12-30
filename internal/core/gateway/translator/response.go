package translator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"cpa-quota-mygo/internal/core/ports"
)

// TranslateResponse converts a non-streaming JSON response from source protocol to target protocol.
func TranslateResponse(source, target ports.WireProtocol, body []byte) ([]byte, error) {
	if !isKnownProtocol(source) || !isKnownProtocol(target) {
		return nil, newUnsupportedConversionError(source, target, "unknown wire protocol", "unknown_protocol")
	}
	if source == target {
		return append([]byte(nil), body...), nil
	}
	resp, err := DecodeResponse(source, body)
	if err != nil {
		return nil, err
	}
	return EncodeResponse(target, resp)
}

// DecodeResponse parses a protocol-specific JSON completion response into CanonicalResponse.
func DecodeResponse(protocol ports.WireProtocol, body []byte) (*CanonicalResponse, error) {
	switch protocol {
	case ports.ProtocolOpenAIChat:
		return decodeOpenAIChatResponse(body)
	case ports.ProtocolOpenAIResponses:
		return decodeOpenAIResponsesResponse(body)
	case ports.ProtocolAnthropic:
		return decodeAnthropicResponse(body)
	case ports.ProtocolGemini:
		return decodeGeminiResponse(body)
	default:
		return nil, newUnsupportedConversionError(protocol, "", "unsupported source protocol", "unknown_protocol")
	}
}

// EncodeResponse serializes a CanonicalResponse into target protocol wire JSON.
func EncodeResponse(target ports.WireProtocol, resp *CanonicalResponse) ([]byte, error) {
	if resp == nil {
		return nil, newUnsupportedConversionError("", target, "nil canonical response", "empty_response")
	}
	switch target {
	case ports.ProtocolOpenAIChat:
		return encodeOpenAIChatResponse(resp)
	case ports.ProtocolOpenAIResponses:
		return encodeOpenAIResponsesResponse(resp)
	case ports.ProtocolAnthropic:
		return encodeAnthropicResponse(resp)
	case ports.ProtocolGemini:
		return encodeGeminiResponse(resp)
	default:
		return nil, newUnsupportedConversionError("", target, "unsupported target protocol", "unknown_protocol")
	}
}

func decodeOpenAIChatResponse(body []byte) (*CanonicalResponse, error) {
	var wire struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role      string               `json:"role"`
				Content   *string              `json:"content"`
				ToolCalls []openAIChatToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        int64 `json:"prompt_tokens"`
			CompletionTokens    int64 `json:"completion_tokens"`
			PromptTokensDetails *struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails *struct {
				ReasoningTokens int64 `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode openai_chat response: %w", err)
	}
	out := &CanonicalResponse{
		ID:    wire.ID,
		Model: wire.Model,
		Role:  "assistant",
		Usage: CanonicalUsage{
			InputTokens:  wire.Usage.PromptTokens,
			OutputTokens: wire.Usage.CompletionTokens,
		},
	}
	if wire.Usage.PromptTokensDetails != nil {
		out.Usage.CacheReadTokens = wire.Usage.PromptTokensDetails.CachedTokens
	}
	if wire.Usage.CompletionTokensDetails != nil {
		out.Usage.ReasoningTokens = wire.Usage.CompletionTokensDetails.ReasoningTokens
	}
	if len(wire.Choices) > 0 {
		ch := wire.Choices[0]
		if ch.Message.Role != "" {
			out.Role = ch.Message.Role
		}
		if ch.Message.Content != nil && *ch.Message.Content != "" {
			out.Blocks = append(out.Blocks, CanonicalContentBlock{Kind: BlockText, Text: *ch.Message.Content})
		}
		for _, tc := range ch.Message.ToolCalls {
			out.Blocks = append(out.Blocks, CanonicalContentBlock{
				Kind:       BlockToolUse,
				ToolCallID: tc.ID,
				ToolName:   tc.Function.Name,
				ToolInput:  normalizeJSONArgs(tc.Function.Arguments),
			})
		}
		out.FinishReason = normalizeFinishReason(ch.FinishReason)
	}
	return out, nil
}

func encodeOpenAIChatResponse(resp *CanonicalResponse) ([]byte, error) {
	text := joinTextBlocks(resp.Blocks)
	var toolCalls []openAIChatToolCall
	for _, b := range resp.Blocks {
		if b.Kind == BlockToolUse {
			tc := openAIChatToolCall{ID: b.ToolCallID, Type: "function"}
			tc.Function.Name = b.ToolName
			tc.Function.Arguments = rawJSONAsString(b.ToolInput)
			toolCalls = append(toolCalls, tc)
		}
	}
	msg := map[string]any{
		"role": "assistant",
	}
	if text != "" || len(toolCalls) == 0 {
		msg["content"] = text
	} else {
		msg["content"] = nil
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	finishReason := resp.FinishReason
	if finishReason == "" {
		if len(toolCalls) > 0 {
			finishReason = "tool_calls"
		} else {
			finishReason = "stop"
		}
	}
	payload := map[string]any{
		"id":     resp.ID,
		"object": "chat.completion",
		"model":  resp.Model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       msg,
			"finish_reason": finishReason,
		}},
		"usage": map[string]any{
			"prompt_tokens":     resp.Usage.InputTokens,
			"completion_tokens": resp.Usage.OutputTokens,
			"total_tokens":      resp.Usage.InputTokens + resp.Usage.OutputTokens,
		},
	}
	return json.Marshal(payload)
}

func decodeOpenAIResponsesResponse(body []byte) (*CanonicalResponse, error) {
	var wire struct {
		ID     string `json:"id"`
		Model  string `json:"model"`
		Status string `json:"status"`
		Output []struct {
			Type      string `json:"type"`
			Role      string `json:"role"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			InputTokens        int64 `json:"input_tokens"`
			OutputTokens       int64 `json:"output_tokens"`
			InputTokensDetails *struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"input_tokens_details"`
			OutputTokensDetails *struct {
				ReasoningTokens int64 `json:"reasoning_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode openai_responses response: %w", err)
	}
	out := &CanonicalResponse{
		ID:           wire.ID,
		Model:        wire.Model,
		Role:         "assistant",
		FinishReason: "stop",
		Usage: CanonicalUsage{
			InputTokens:  wire.Usage.InputTokens,
			OutputTokens: wire.Usage.OutputTokens,
		},
	}
	if wire.Usage.InputTokensDetails != nil {
		out.Usage.CacheReadTokens = wire.Usage.InputTokensDetails.CachedTokens
	}
	if wire.Usage.OutputTokensDetails != nil {
		out.Usage.ReasoningTokens = wire.Usage.OutputTokensDetails.ReasoningTokens
	}
	hasToolCall := false
	for _, item := range wire.Output {
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				if c.Text != "" {
					out.Blocks = append(out.Blocks, CanonicalContentBlock{Kind: BlockText, Text: c.Text})
				}
			}
		case "function_call":
			hasToolCall = true
			out.Blocks = append(out.Blocks, CanonicalContentBlock{
				Kind:       BlockToolUse,
				ToolCallID: item.CallID,
				ToolName:   item.Name,
				ToolInput:  normalizeJSONArgs(item.Arguments),
			})
		}
	}
	if hasToolCall {
		out.FinishReason = "tool_calls"
	} else if wire.Status == "incomplete" {
		out.FinishReason = "length"
	}
	return out, nil
}

func encodeOpenAIResponsesResponse(resp *CanonicalResponse) ([]byte, error) {
	output := make([]map[string]any, 0, len(resp.Blocks))
	var textParts []map[string]any
	for _, b := range resp.Blocks {
		switch b.Kind {
		case BlockText:
			textParts = append(textParts, map[string]any{
				"type": "output_text",
				"text": b.Text,
			})
		case BlockToolUse:
			output = append(output, map[string]any{
				"type":      "function_call",
				"call_id":   b.ToolCallID,
				"name":      b.ToolName,
				"arguments": rawJSONAsString(b.ToolInput),
			})
		}
	}
	if len(textParts) > 0 {
		output = append([]map[string]any{{
			"type":    "message",
			"role":    "assistant",
			"status":  "completed",
			"content": textParts,
		}}, output...)
	}
	status := "completed"
	if resp.FinishReason == "length" {
		status = "incomplete"
	}
	payload := map[string]any{
		"id":     resp.ID,
		"object": "response",
		"status": status,
		"model":  resp.Model,
		"output": output,
		"usage": map[string]any{
			"input_tokens":  resp.Usage.InputTokens,
			"output_tokens": resp.Usage.OutputTokens,
			"total_tokens":  resp.Usage.InputTokens + resp.Usage.OutputTokens,
		},
	}
	return json.Marshal(payload)
}

func decodeAnthropicResponse(body []byte) (*CanonicalResponse, error) {
	var wire struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
		Usage      struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode anthropic response: %w", err)
	}
	blocks, _, err := decodeAnthropicContent(wire.Content)
	if err != nil {
		return nil, fmt.Errorf("decode anthropic response content: %w", err)
	}
	role := wire.Role
	if role == "" {
		role = "assistant"
	}
	return &CanonicalResponse{
		ID:           wire.ID,
		Model:        wire.Model,
		Role:         role,
		Blocks:       blocks,
		FinishReason: normalizeFinishReason(wire.StopReason),
		Usage: CanonicalUsage{
			InputTokens:      wire.Usage.InputTokens,
			OutputTokens:     wire.Usage.OutputTokens,
			CacheReadTokens:  wire.Usage.CacheReadInputTokens,
			CacheWriteTokens: wire.Usage.CacheCreationInputTokens,
		},
	}, nil
}

func encodeAnthropicResponse(resp *CanonicalResponse) ([]byte, error) {
	content := make([]map[string]any, 0, len(resp.Blocks))
	for _, b := range resp.Blocks {
		switch b.Kind {
		case BlockText:
			content = append(content, map[string]any{"type": "text", "text": b.Text})
		case BlockToolUse:
			in := b.ToolInput
			if len(bytes.TrimSpace(in)) == 0 {
				in = json.RawMessage(`{}`)
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    b.ToolCallID,
				"name":  b.ToolName,
				"input": json.RawMessage(in),
			})
		}
	}
	stopReason := toAnthropicStopReason(resp.FinishReason)
	payload := map[string]any{
		"id":          resp.ID,
		"type":        "message",
		"role":        "assistant",
		"model":       resp.Model,
		"content":     content,
		"stop_reason": stopReason,
		"usage": map[string]any{
			"input_tokens":  resp.Usage.InputTokens,
			"output_tokens": resp.Usage.OutputTokens,
		},
	}
	return json.Marshal(payload)
}

func decodeGeminiResponse(body []byte) (*CanonicalResponse, error) {
	var wire struct {
		ModelVersion string `json:"modelVersion"`
		Candidates   []struct {
			Content      geminiContent `json:"content"`
			FinishReason string        `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata *struct {
			PromptTokenCount        int64 `json:"promptTokenCount"`
			CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
			CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
			ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}
	out := &CanonicalResponse{
		Model: wire.ModelVersion,
		Role:  "assistant",
	}
	if wire.UsageMetadata != nil {
		out.Usage = CanonicalUsage{
			InputTokens:     wire.UsageMetadata.PromptTokenCount,
			OutputTokens:    wire.UsageMetadata.CandidatesTokenCount,
			CacheReadTokens: wire.UsageMetadata.CachedContentTokenCount,
			ReasoningTokens: wire.UsageMetadata.ThoughtsTokenCount,
		}
	}
	if len(wire.Candidates) > 0 {
		cand := wire.Candidates[0]
		for _, p := range cand.Content.Parts {
			switch {
			case p.FunctionCall != nil:
				out.Blocks = append(out.Blocks, CanonicalContentBlock{
					Kind:       BlockToolUse,
					ToolCallID: "call_" + p.FunctionCall.Name,
					ToolName:   p.FunctionCall.Name,
					ToolInput:  cloneRaw(p.FunctionCall.Args),
				})
			case p.Thought:
				out.Blocks = append(out.Blocks, CanonicalContentBlock{
					Kind:              BlockThinking,
					ThinkingText:      p.Text,
					ThinkingSignature: p.ThoughtSignature,
				})
			case p.Text != "":
				out.Blocks = append(out.Blocks, CanonicalContentBlock{Kind: BlockText, Text: p.Text})
			}
		}
		out.FinishReason = normalizeFinishReason(cand.FinishReason)
	}
	return out, nil
}

func encodeGeminiResponse(resp *CanonicalResponse) ([]byte, error) {
	parts := make([]geminiPart, 0, len(resp.Blocks))
	for _, b := range resp.Blocks {
		switch b.Kind {
		case BlockText:
			parts = append(parts, geminiPart{Text: b.Text})
		case BlockToolUse:
			args := b.ToolInput
			if len(bytes.TrimSpace(args)) == 0 {
				args = json.RawMessage(`{}`)
			}
			parts = append(parts, geminiPart{
				FunctionCall: &geminiFunctionCall{Name: b.ToolName, Args: args},
			})
		}
	}
	payload := map[string]any{
		"modelVersion": resp.Model,
		"candidates": []map[string]any{{
			"content": map[string]any{
				"role":  "model",
				"parts": parts,
			},
			"finishReason": toGeminiFinishReason(resp.FinishReason),
		}},
		"usageMetadata": map[string]any{
			"promptTokenCount":     resp.Usage.InputTokens,
			"candidatesTokenCount": resp.Usage.OutputTokens,
			"totalTokenCount":      resp.Usage.InputTokens + resp.Usage.OutputTokens,
		},
	}
	return json.Marshal(payload)
}

func normalizeFinishReason(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "stop", "end_turn", "stop_sequence":
		return "stop"
	case "length", "max_tokens":
		return "length"
	case "tool_calls", "tool_use":
		return "tool_calls"
	case "content_filter", "safety", "recitation":
		return "content_filter"
	default:
		if r == "" {
			return ""
		}
		return "stop"
	}
}

func toAnthropicStopReason(canonical string) string {
	switch canonical {
	case "length":
		return "max_tokens"
	case "tool_calls":
		return "tool_use"
	default:
		return "end_turn"
	}
}

func toGeminiFinishReason(canonical string) string {
	switch canonical {
	case "length":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return "STOP"
	}
}
