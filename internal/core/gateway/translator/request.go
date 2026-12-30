package translator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"cpa-quota-mygo/internal/core/ports"
)

const defaultAnthropicMaxTokens = 4096

// TranslateRequestOptions configures a single request translation invocation.
type TranslateRequestOptions struct {
	SourceProtocol ports.WireProtocol
	TargetProtocol ports.WireProtocol
	Continuation   ports.ContinuationKind
	TargetModel    string
	Body           []byte
}

// TranslateRequest decodes Body from SourceProtocol into the canonical IR,
// enforces all cross-protocol safety invariants (returning 422
// ports.ErrUnsupportedConversion on any non-lossless feature or
// LockedContinuation), optionally rewrites TargetModel, and encodes to
// TargetProtocol.
func TranslateRequest(opts TranslateRequestOptions) ([]byte, error) {
	if !isKnownProtocol(opts.SourceProtocol) || !isKnownProtocol(opts.TargetProtocol) {
		return nil, newUnsupportedConversionError(opts.SourceProtocol, opts.TargetProtocol, "unknown wire protocol", "unknown_protocol")
	}

	// Fast-fail LockedContinuation before even parsing heterogeneous payloads.
	if opts.SourceProtocol != opts.TargetProtocol && opts.Continuation == ports.LockedContinuation {
		return nil, newUnsupportedConversionError(
			opts.SourceProtocol,
			opts.TargetProtocol,
			"locked stateful continuation cannot be translated across protocols",
			"locked_continuation",
		)
	}

	if opts.SourceProtocol == opts.TargetProtocol {
		if opts.TargetModel == "" {
			return append([]byte(nil), opts.Body...), nil
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(opts.Body, &raw); err != nil {
			return nil, fmt.Errorf("decode homogeneous request: %w", err)
		}
		encodedModel, err := json.Marshal(opts.TargetModel)
		if err != nil {
			return nil, err
		}
		raw["model"] = encodedModel
		return json.Marshal(raw)
	}

	canonical, err := DecodeRequest(opts.SourceProtocol, opts.Body)
	if err != nil {
		return nil, err
	}
	if err := ValidateConversion(canonical, opts.TargetProtocol, opts.Continuation); err != nil {
		return nil, err
	}
	if opts.TargetModel != "" {
		canonical.Model = opts.TargetModel
	}
	return EncodeRequest(opts.TargetProtocol, canonical)
}

// DecodeRequest parses a protocol-specific JSON request into CanonicalRequest.
func DecodeRequest(protocol ports.WireProtocol, body []byte) (*CanonicalRequest, error) {
	switch protocol {
	case ports.ProtocolOpenAIChat:
		return decodeOpenAIChatRequest(body)
	case ports.ProtocolOpenAIResponses:
		return decodeOpenAIResponsesRequest(body)
	case ports.ProtocolAnthropic:
		return decodeAnthropicRequest(body)
	case ports.ProtocolGemini:
		return decodeGeminiRequest(body)
	default:
		return nil, newUnsupportedConversionError(protocol, "", "unsupported source protocol", "unknown_protocol")
	}
}

// EncodeRequest serializes a validated CanonicalRequest into target protocol wire JSON.
func EncodeRequest(target ports.WireProtocol, req *CanonicalRequest) ([]byte, error) {
	if req == nil {
		return nil, newUnsupportedConversionError("", target, "nil canonical request", "empty_request")
	}
	switch target {
	case ports.ProtocolOpenAIChat:
		return encodeOpenAIChatRequest(req)
	case ports.ProtocolOpenAIResponses:
		return encodeOpenAIResponsesRequest(req)
	case ports.ProtocolAnthropic:
		return encodeAnthropicRequest(req)
	case ports.ProtocolGemini:
		return encodeGeminiRequest(req)
	default:
		return nil, newUnsupportedConversionError(req.SourceProtocol, target, "unsupported target protocol", "unknown_protocol")
	}
}

// ---------------------------------------------------------------------------
// OpenAI Chat Completions Decode / Encode
// ---------------------------------------------------------------------------

type openAIChatRequest struct {
	Model               string                  `json:"model"`
	Stream              bool                    `json:"stream,omitempty"`
	Messages            []openAIChatMessage     `json:"messages"`
	Tools               []openAIChatTool        `json:"tools,omitempty"`
	ToolChoice          json.RawMessage         `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool                   `json:"parallel_tool_calls,omitempty"`
	ResponseFormat      json.RawMessage         `json:"response_format,omitempty"`
	Temperature         *float64                `json:"temperature,omitempty"`
	TopP                *float64                `json:"top_p,omitempty"`
	MaxTokens           *int                    `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int                    `json:"max_completion_tokens,omitempty"`
	Stop                json.RawMessage         `json:"stop,omitempty"`
	PreviousResponseID  string                  `json:"previous_response_id,omitempty"`
}

type openAIChatMessage struct {
	Role             string                `json:"role"`
	Content          json.RawMessage       `json:"content,omitempty"`
	ToolCalls        []openAIChatToolCall  `json:"tool_calls,omitempty"`
	ToolCallID       string                `json:"tool_call_id,omitempty"`
	EncryptedContent string                `json:"encrypted_content,omitempty"`
}

type openAIChatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAIChatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
		Strict      bool            `json:"strict,omitempty"`
	} `json:"function"`
}

func decodeOpenAIChatRequest(body []byte) (*CanonicalRequest, error) {
	var wire openAIChatRequest
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode openai_chat request: %w", err)
	}
	req := &CanonicalRequest{
		SourceProtocol:     ports.ProtocolOpenAIChat,
		Model:              wire.Model,
		Stream:             wire.Stream,
		Temperature:        wire.Temperature,
		TopP:               wire.TopP,
		MaxTokens:          wire.MaxTokens,
		PreviousResponseID: wire.PreviousResponseID,
	}
	if req.MaxTokens == nil && wire.MaxCompletionTokens != nil {
		req.MaxTokens = wire.MaxCompletionTokens
	}
	req.Stop = decodeStopField(wire.Stop)

	for _, m := range wire.Messages {
		if m.EncryptedContent != "" {
			req.HasEncryptedReasoning = true
		}
		blocks, flags, err := decodeOpenAIMessageContent(m.Content)
		if err != nil {
			return nil, fmt.Errorf("decode openai_chat message content: %w", err)
		}
		applyContentFlags(req, flags)

		if m.EncryptedContent != "" {
			blocks = append(blocks, CanonicalContentBlock{
				Kind:             BlockEncryptedContent,
				EncryptedContent: m.EncryptedContent,
			})
		}

		for _, tc := range m.ToolCalls {
			blocks = append(blocks, CanonicalContentBlock{
				Kind:       BlockToolUse,
				ToolCallID: tc.ID,
				ToolName:   tc.Function.Name,
				ToolInput:  normalizeJSONArgs(tc.Function.Arguments),
			})
		}

		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system", "developer":
			req.System = append(req.System, blocks...)
		case "tool":
			text := joinTextBlocks(blocks)
			req.Messages = append(req.Messages, CanonicalMessage{
				Role: "tool",
				Blocks: []CanonicalContentBlock{{
					Kind:       BlockToolResult,
					ToolCallID: m.ToolCallID,
					Text:       text,
				}},
			})
		default:
			if role == "" {
				role = "user"
			}
			req.Messages = append(req.Messages, CanonicalMessage{
				Role:   role,
				Blocks: blocks,
			})
		}
	}

	for _, t := range wire.Tools {
		if t.Type != "" && t.Type != "function" {
			req.UnsupportedFeatures = append(req.UnsupportedFeatures, "non_function_tool:"+t.Type)
			continue
		}
		req.Tools = append(req.Tools, CanonicalTool{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			Parameters:  cloneRaw(t.Function.Parameters),
			Strict:      t.Function.Strict,
		})
	}

	req.ToolChoice = decodeOpenAIToolChoice(wire.ToolChoice, wire.ParallelToolCalls)
	req.StructuredOutput = decodeOpenAIResponseFormat(wire.ResponseFormat)
	return req, nil
}

func encodeOpenAIChatRequest(req *CanonicalRequest) ([]byte, error) {
	out := openAIChatRequest{
		Model:       req.Model,
		Stream:      req.Stream,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		MaxTokens:   req.MaxTokens,
	}
	if len(req.Stop) > 0 {
		out.Stop, _ = json.Marshal(req.Stop)
	}
	if len(req.System) > 0 {
		sysText := joinTextBlocks(req.System)
		rawContent, _ := json.Marshal(sysText)
		out.Messages = append(out.Messages, openAIChatMessage{
			Role:    "system",
			Content: rawContent,
		})
	}

	for _, m := range req.Messages {
		if m.Role == "tool" || hasOnlyToolResults(m.Blocks) {
			for _, b := range m.Blocks {
				if b.Kind != BlockToolResult {
					continue
				}
				rawContent, _ := json.Marshal(b.Text)
				out.Messages = append(out.Messages, openAIChatMessage{
					Role:       "tool",
					ToolCallID: b.ToolCallID,
					Content:    rawContent,
				})
			}
			continue
		}

		msg := openAIChatMessage{Role: m.Role}
		var parts []map[string]any
		var plainTexts []string
		hasNonText := false

		for _, b := range m.Blocks {
			switch b.Kind {
			case BlockText:
				plainTexts = append(plainTexts, b.Text)
				parts = append(parts, map[string]any{"type": "text", "text": b.Text})
			case BlockImageURL:
				hasNonText = true
				parts = append(parts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": b.ImageURL},
				})
			case BlockImageBase64:
				hasNonText = true
				mime := b.MediaType
				if mime == "" {
					mime = "image/png"
				}
				parts = append(parts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": "data:" + mime + ";base64," + b.Base64Data},
				})
			case BlockToolUse:
				tc := openAIChatToolCall{ID: b.ToolCallID, Type: "function"}
				tc.Function.Name = b.ToolName
				tc.Function.Arguments = rawJSONAsString(b.ToolInput)
				msg.ToolCalls = append(msg.ToolCalls, tc)
			case BlockToolResult:
				rawContent, _ := json.Marshal(b.Text)
				out.Messages = append(out.Messages, openAIChatMessage{
					Role:       "tool",
					ToolCallID: b.ToolCallID,
					Content:    rawContent,
				})
			}
		}

		if hasNonText {
			msg.Content, _ = json.Marshal(parts)
		} else if len(plainTexts) > 0 {
			msg.Content, _ = json.Marshal(strings.Join(plainTexts, ""))
		} else if len(msg.ToolCalls) > 0 {
			msg.Content = json.RawMessage("null")
		}
		if len(msg.Content) > 0 || len(msg.ToolCalls) > 0 {
			out.Messages = append(out.Messages, msg)
		}
	}

	for _, t := range req.Tools {
		wt := openAIChatTool{Type: "function"}
		wt.Function.Name = t.Name
		wt.Function.Description = t.Description
		wt.Function.Parameters = cloneRaw(t.Parameters)
		wt.Function.Strict = t.Strict
		out.Tools = append(out.Tools, wt)
	}

	if req.ToolChoice != nil {
		if req.ToolChoice.DisableParallelToolUse != nil {
			v := !*req.ToolChoice.DisableParallelToolUse
			out.ParallelToolCalls = &v
		}
		switch req.ToolChoice.Kind {
		case ToolChoiceAuto:
			out.ToolChoice = json.RawMessage(`"auto"`)
		case ToolChoiceNone:
			out.ToolChoice = json.RawMessage(`"none"`)
		case ToolChoiceRequired:
			out.ToolChoice = json.RawMessage(`"required"`)
		case ToolChoiceSpecific:
			out.ToolChoice, _ = json.Marshal(map[string]any{
				"type":     "function",
				"function": map[string]any{"name": req.ToolChoice.ToolName},
			})
		}
	}

	if req.StructuredOutput != nil {
		switch req.StructuredOutput.Kind {
		case "json_object":
			out.ResponseFormat = json.RawMessage(`{"type":"json_object"}`)
		case "json_schema":
			name := req.StructuredOutput.Name
			if name == "" {
				name = "response_schema"
			}
			out.ResponseFormat, _ = json.Marshal(map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   name,
					"schema": json.RawMessage(req.StructuredOutput.Schema),
					"strict": req.StructuredOutput.Strict,
				},
			})
		}
	}

	return json.Marshal(out)
}

// ---------------------------------------------------------------------------
// OpenAI Responses API Decode / Encode
// ---------------------------------------------------------------------------

type openAIResponsesRequest struct {
	Model              string          `json:"model"`
	Stream             bool            `json:"stream,omitempty"`
	Instructions       string          `json:"instructions,omitempty"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	Input              json.RawMessage `json:"input,omitempty"`
	Tools              json.RawMessage `json:"tools,omitempty"`
	ToolChoice         json.RawMessage `json:"tool_choice,omitempty"`
	ParallelToolCalls  *bool           `json:"parallel_tool_calls,omitempty"`
	Text               *struct {
		Format json.RawMessage `json:"format,omitempty"`
	} `json:"text,omitempty"`
	Reasoning *struct {
		EncryptedContent string `json:"encrypted_content,omitempty"`
	} `json:"reasoning,omitempty"`
	Include         []string `json:"include,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"top_p,omitempty"`
	MaxOutputTokens *int     `json:"max_output_tokens,omitempty"`
}

func decodeOpenAIResponsesRequest(body []byte) (*CanonicalRequest, error) {
	var wire openAIResponsesRequest
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode openai_responses request: %w", err)
	}
	req := &CanonicalRequest{
		SourceProtocol:     ports.ProtocolOpenAIResponses,
		Model:              wire.Model,
		Stream:             wire.Stream,
		Temperature:        wire.Temperature,
		TopP:               wire.TopP,
		MaxTokens:          wire.MaxOutputTokens,
		PreviousResponseID: wire.PreviousResponseID,
	}
	if wire.Instructions != "" {
		req.System = append(req.System, CanonicalContentBlock{Kind: BlockText, Text: wire.Instructions})
	}
	for _, inc := range wire.Include {
		if strings.Contains(inc, "encrypted_content") {
			req.HasEncryptedReasoning = true
		}
	}
	if wire.Reasoning != nil && wire.Reasoning.EncryptedContent != "" {
		req.HasEncryptedReasoning = true
	}

	trimmedInput := bytes.TrimSpace(wire.Input)
	if len(trimmedInput) > 0 && trimmedInput[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmedInput, &text); err != nil {
			return nil, fmt.Errorf("decode openai_responses string input: %w", err)
		}
		req.Messages = append(req.Messages, CanonicalMessage{
			Role:   "user",
			Blocks: []CanonicalContentBlock{{Kind: BlockText, Text: text}},
		})
	} else if len(trimmedInput) > 0 && trimmedInput[0] == '[' {
		var items []struct {
			Type             string          `json:"type"`
			Role             string          `json:"role"`
			Content          json.RawMessage `json:"content"`
			CallID           string          `json:"call_id"`
			Name             string          `json:"name"`
			Arguments        string          `json:"arguments"`
			Output           json.RawMessage `json:"output"`
			EncryptedContent string          `json:"encrypted_content"`
			Signature        string          `json:"signature"`
		}
		if err := json.Unmarshal(trimmedInput, &items); err != nil {
			return nil, fmt.Errorf("decode openai_responses input items: %w", err)
		}
		for _, item := range items {
			if item.EncryptedContent != "" {
				req.HasEncryptedReasoning = true
				req.Messages = append(req.Messages, CanonicalMessage{
					Role: "assistant",
					Blocks: []CanonicalContentBlock{{
						Kind:             BlockEncryptedContent,
						EncryptedContent: item.EncryptedContent,
					}},
				})
				continue
			}
			if item.Signature != "" {
				req.HasThinkingSignature = true
			}
			switch item.Type {
			case "reasoning":
				if item.EncryptedContent != "" {
					req.HasEncryptedReasoning = true
				}
			case "function_call":
				req.Messages = append(req.Messages, CanonicalMessage{
					Role: "assistant",
					Blocks: []CanonicalContentBlock{{
						Kind:       BlockToolUse,
						ToolCallID: item.CallID,
						ToolName:   item.Name,
						ToolInput:  normalizeJSONArgs(item.Arguments),
					}},
				})
			case "function_call_output":
				var outStr string
				if len(bytes.TrimSpace(item.Output)) > 0 && bytes.TrimSpace(item.Output)[0] == '"' {
					_ = json.Unmarshal(item.Output, &outStr)
				} else {
					outStr = string(bytes.TrimSpace(item.Output))
				}
				req.Messages = append(req.Messages, CanonicalMessage{
					Role: "tool",
					Blocks: []CanonicalContentBlock{{
						Kind:       BlockToolResult,
						ToolCallID: item.CallID,
						Text:       outStr,
					}},
				})
			default:
				blocks, flags, err := decodeOpenAIMessageContent(item.Content)
				if err != nil {
					return nil, fmt.Errorf("decode openai_responses message content: %w", err)
				}
				applyContentFlags(req, flags)
				role := strings.ToLower(strings.TrimSpace(item.Role))
				if role == "system" || role == "developer" {
					req.System = append(req.System, blocks...)
				} else {
					if role == "" {
						role = "user"
					}
					req.Messages = append(req.Messages, CanonicalMessage{Role: role, Blocks: blocks})
				}
			}
		}
	}

	if len(bytes.TrimSpace(wire.Tools)) > 0 {
		var tools []struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
			Strict      bool            `json:"strict"`
		}
		if err := json.Unmarshal(wire.Tools, &tools); err == nil {
			for _, t := range tools {
				if t.Type != "" && t.Type != "function" {
					req.UnsupportedFeatures = append(req.UnsupportedFeatures, "non_function_tool:"+t.Type)
					continue
				}
				req.Tools = append(req.Tools, CanonicalTool{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  cloneRaw(t.Parameters),
					Strict:      t.Strict,
				})
			}
		}
	}

	req.ToolChoice = decodeOpenAIToolChoice(wire.ToolChoice, wire.ParallelToolCalls)
	if wire.Text != nil && len(bytes.TrimSpace(wire.Text.Format)) > 0 {
		req.StructuredOutput = decodeResponsesTextFormat(wire.Text.Format)
	}
	return req, nil
}

func encodeOpenAIResponsesRequest(req *CanonicalRequest) ([]byte, error) {
	out := openAIResponsesRequest{
		Model:           req.Model,
		Stream:          req.Stream,
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		MaxOutputTokens: req.MaxTokens,
	}
	if len(req.System) > 0 {
		out.Instructions = joinTextBlocks(req.System)
	}

	items := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		var contentParts []map[string]any
		textType := "input_text"
		if m.Role == "assistant" {
			textType = "output_text"
		}

		flushMessage := func() {
			if len(contentParts) == 0 {
				return
			}
			role := m.Role
			if role == "" || role == "tool" {
				role = "user"
			}
			items = append(items, map[string]any{
				"type":    "message",
				"role":    role,
				"content": contentParts,
			})
			contentParts = nil
		}

		for _, b := range m.Blocks {
			switch b.Kind {
			case BlockText:
				contentParts = append(contentParts, map[string]any{"type": textType, "text": b.Text})
			case BlockImageURL:
				contentParts = append(contentParts, map[string]any{"type": "input_image", "image_url": b.ImageURL})
			case BlockImageBase64:
				mime := b.MediaType
				if mime == "" {
					mime = "image/png"
				}
				contentParts = append(contentParts, map[string]any{
					"type":      "input_image",
					"image_url": "data:" + mime + ";base64," + b.Base64Data,
				})
			case BlockToolUse:
				flushMessage()
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   b.ToolCallID,
					"name":      b.ToolName,
					"arguments": rawJSONAsString(b.ToolInput),
				})
			case BlockToolResult:
				flushMessage()
				items = append(items, map[string]any{
					"type":    "function_call_output",
					"call_id": b.ToolCallID,
					"output":  b.Text,
				})
			}
		}
		flushMessage()
	}
	out.Input, _ = json.Marshal(items)

	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			entry := map[string]any{
				"type": "function",
				"name": t.Name,
			}
			if t.Description != "" {
				entry["description"] = t.Description
			}
			if len(t.Parameters) > 0 {
				entry["parameters"] = json.RawMessage(t.Parameters)
			}
			if t.Strict {
				entry["strict"] = true
			}
			tools = append(tools, entry)
		}
		out.Tools, _ = json.Marshal(tools)
	}

	if req.ToolChoice != nil {
		if req.ToolChoice.DisableParallelToolUse != nil {
			v := !*req.ToolChoice.DisableParallelToolUse
			out.ParallelToolCalls = &v
		}
		switch req.ToolChoice.Kind {
		case ToolChoiceAuto:
			out.ToolChoice = json.RawMessage(`"auto"`)
		case ToolChoiceNone:
			out.ToolChoice = json.RawMessage(`"none"`)
		case ToolChoiceRequired:
			out.ToolChoice = json.RawMessage(`"required"`)
		case ToolChoiceSpecific:
			out.ToolChoice, _ = json.Marshal(map[string]any{
				"type": "function",
				"name": req.ToolChoice.ToolName,
			})
		}
	}

	if req.StructuredOutput != nil {
		switch req.StructuredOutput.Kind {
		case "json_object":
			out.Text = &struct {
				Format json.RawMessage `json:"format,omitempty"`
			}{Format: json.RawMessage(`{"type":"json_object"}`)}
		case "json_schema":
			name := req.StructuredOutput.Name
			if name == "" {
				name = "response_schema"
			}
			fmtBytes, _ := json.Marshal(map[string]any{
				"type":   "json_schema",
				"name":   name,
				"schema": json.RawMessage(req.StructuredOutput.Schema),
				"strict": req.StructuredOutput.Strict,
			})
			out.Text = &struct {
				Format json.RawMessage `json:"format,omitempty"`
			}{Format: fmtBytes}
		}
	}

	return json.Marshal(out)
}

// ---------------------------------------------------------------------------
// Anthropic Messages API Decode / Encode
// ---------------------------------------------------------------------------

type anthropicRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int                `json:"max_tokens"`
	Stream        bool               `json:"stream,omitempty"`
	System        json.RawMessage    `json:"system,omitempty"`
	Messages      []anthropicMessage `json:"messages"`
	Tools         []anthropicTool    `json:"tools,omitempty"`
	ToolChoice    json.RawMessage    `json:"tool_choice,omitempty"`
	Temperature   *float64           `json:"temperature,omitempty"`
	TopP          *float64           `json:"top_p,omitempty"`
	StopSequences []string           `json:"stop_sequences,omitempty"`
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

func decodeAnthropicRequest(body []byte) (*CanonicalRequest, error) {
	var wire anthropicRequest
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode anthropic request: %w", err)
	}
	req := &CanonicalRequest{
		SourceProtocol: ports.ProtocolAnthropic,
		Model:          wire.Model,
		Stream:         wire.Stream,
		Temperature:    wire.Temperature,
		TopP:           wire.TopP,
		Stop:           append([]string(nil), wire.StopSequences...),
	}
	if wire.MaxTokens > 0 {
		mt := wire.MaxTokens
		req.MaxTokens = &mt
	}

	if len(bytes.TrimSpace(wire.System)) > 0 {
		sysBlocks, flags, err := decodeAnthropicContent(wire.System)
		if err != nil {
			return nil, fmt.Errorf("decode anthropic system: %w", err)
		}
		applyContentFlags(req, flags)
		req.System = append(req.System, sysBlocks...)
	}

	for _, m := range wire.Messages {
		blocks, flags, err := decodeAnthropicContent(m.Content)
		if err != nil {
			return nil, fmt.Errorf("decode anthropic message: %w", err)
		}
		applyContentFlags(req, flags)
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "" {
			role = "user"
		}
		req.Messages = append(req.Messages, CanonicalMessage{
			Role:   role,
			Blocks: blocks,
		})
	}

	for _, t := range wire.Tools {
		req.Tools = append(req.Tools, CanonicalTool{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  cloneRaw(t.InputSchema),
		})
	}

	if len(bytes.TrimSpace(wire.ToolChoice)) > 0 {
		var tc struct {
			Type                   string `json:"type"`
			Name                   string `json:"name"`
			DisableParallelToolUse *bool  `json:"disable_parallel_tool_use"`
		}
		if err := json.Unmarshal(wire.ToolChoice, &tc); err != nil {
			req.ToolChoice = &CanonicalToolChoice{Kind: ToolChoiceUnsupported, Raw: cloneRaw(wire.ToolChoice)}
		} else {
			choice := &CanonicalToolChoice{
				DisableParallelToolUse: tc.DisableParallelToolUse,
				Raw:                    cloneRaw(wire.ToolChoice),
			}
			switch tc.Type {
			case "auto":
				choice.Kind = ToolChoiceAuto
			case "any":
				choice.Kind = ToolChoiceRequired
			case "none":
				choice.Kind = ToolChoiceNone
			case "tool":
				choice.Kind = ToolChoiceSpecific
				choice.ToolName = tc.Name
			default:
				choice.Kind = ToolChoiceUnsupported
			}
			req.ToolChoice = choice
		}
	}

	return req, nil
}

func encodeAnthropicRequest(req *CanonicalRequest) ([]byte, error) {
	maxTokens := defaultAnthropicMaxTokens
	if req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxTokens = *req.MaxTokens
	}
	out := anthropicRequest{
		Model:         req.Model,
		MaxTokens:     maxTokens,
		Stream:        req.Stream,
		Temperature:   req.Temperature,
		TopP:          req.TopP,
		StopSequences: append([]string(nil), req.Stop...),
	}
	if len(req.System) > 0 {
		out.System, _ = json.Marshal(joinTextBlocks(req.System))
	}

	for _, m := range req.Messages {
		role := m.Role
		if role == "tool" {
			role = "user"
		}
		if role != "user" && role != "assistant" {
			role = "user"
		}

		blocks := make([]map[string]any, 0, len(m.Blocks))
		for _, b := range m.Blocks {
			switch b.Kind {
			case BlockText:
				blocks = append(blocks, map[string]any{"type": "text", "text": b.Text})
			case BlockImageBase64:
				mime := b.MediaType
				if mime == "" {
					mime = "image/png"
				}
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": mime,
						"data":       b.Base64Data,
					},
				})
			case BlockImageURL:
				if mime, data, ok := parseDataURI(b.ImageURL); ok {
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": mime,
							"data":       data,
						},
					})
				} else {
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type": "url",
							"url":  b.ImageURL,
						},
					})
				}
			case BlockToolUse:
				input := b.ToolInput
				if len(bytes.TrimSpace(input)) == 0 {
					input = json.RawMessage(`{}`)
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    b.ToolCallID,
					"name":  b.ToolName,
					"input": json.RawMessage(input),
				})
			case BlockToolResult:
				entry := map[string]any{
					"type":        "tool_result",
					"tool_use_id": b.ToolCallID,
					"content":     b.Text,
				}
				if b.IsError {
					entry["is_error"] = true
				}
				blocks = append(blocks, entry)
			}
		}
		rawContent, _ := json.Marshal(blocks)
		out.Messages = append(out.Messages, anthropicMessage{
			Role:    role,
			Content: rawContent,
		})
	}

	for _, t := range req.Tools {
		schema := t.Parameters
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		out.Tools = append(out.Tools, anthropicTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: schema,
		})
	}

	if req.ToolChoice != nil && req.ToolChoice.Kind != ToolChoiceUnspecified {
		tc := map[string]any{}
		switch req.ToolChoice.Kind {
		case ToolChoiceAuto:
			tc["type"] = "auto"
		case ToolChoiceRequired:
			tc["type"] = "any"
		case ToolChoiceNone:
			tc["type"] = "none"
		case ToolChoiceSpecific:
			tc["type"] = "tool"
			tc["name"] = req.ToolChoice.ToolName
		}
		if req.ToolChoice.DisableParallelToolUse != nil {
			tc["disable_parallel_tool_use"] = *req.ToolChoice.DisableParallelToolUse
		}
		if len(tc) > 0 {
			out.ToolChoice, _ = json.Marshal(tc)
		}
	}

	return json.Marshal(out)
}

// ---------------------------------------------------------------------------
// Gemini Contents API Decode / Encode
// ---------------------------------------------------------------------------

type geminiRequest struct {
	Model             string            `json:"model,omitempty"`
	SystemInstruction *geminiContent    `json:"systemInstruction,omitempty"`
	Contents          []geminiContent   `json:"contents"`
	Tools             []geminiToolGroup `json:"tools,omitempty"`
	ToolConfig        *geminiToolConfig `json:"toolConfig,omitempty"`
	GenerationConfig  *geminiGenConfig  `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	InlineData       *geminiBlob             `json:"inlineData,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

type geminiBlob struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiFunctionCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response,omitempty"`
}

type geminiToolGroup struct {
	FunctionDeclarations []geminiFunctionDecl `json:"functionDeclarations,omitempty"`
}

type geminiFunctionDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type geminiToolConfig struct {
	FunctionCallingConfig *geminiFunctionCallingConfig `json:"functionCallingConfig,omitempty"`
}

type geminiFunctionCallingConfig struct {
	Mode                 string   `json:"mode,omitempty"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

type geminiGenConfig struct {
	Temperature      *float64        `json:"temperature,omitempty"`
	TopP             *float64        `json:"topP,omitempty"`
	MaxOutputTokens  *int            `json:"maxOutputTokens,omitempty"`
	StopSequences    []string        `json:"stopSequences,omitempty"`
	ResponseMimeType string          `json:"responseMimeType,omitempty"`
	ResponseSchema   json.RawMessage `json:"responseSchema,omitempty"`
}

func decodeGeminiRequest(body []byte) (*CanonicalRequest, error) {
	var wire geminiRequest
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("decode gemini request: %w", err)
	}
	req := &CanonicalRequest{
		SourceProtocol: ports.ProtocolGemini,
		Model:          wire.Model,
	}
	if wire.SystemInstruction != nil {
		for _, p := range wire.SystemInstruction.Parts {
			if p.Text != "" {
				req.System = append(req.System, CanonicalContentBlock{Kind: BlockText, Text: p.Text})
			}
		}
	}

	for _, c := range wire.Contents {
		role := strings.ToLower(strings.TrimSpace(c.Role))
		if role == "model" {
			role = "assistant"
		} else if role == "" {
			role = "user"
		}

		blocks := make([]CanonicalContentBlock, 0, len(c.Parts))
		for _, p := range c.Parts {
			if p.ThoughtSignature != "" {
				req.HasThinkingSignature = true
				req.UnsupportedFeatures = append(req.UnsupportedFeatures, "thought_signature")
			}
			switch {
			case p.Thought:
				blocks = append(blocks, CanonicalContentBlock{
					Kind:              BlockThinking,
					ThinkingText:      p.Text,
					ThinkingSignature: p.ThoughtSignature,
				})
			case p.FunctionCall != nil:
				blocks = append(blocks, CanonicalContentBlock{
					Kind:       BlockToolUse,
					ToolCallID: "call_" + p.FunctionCall.Name,
					ToolName:   p.FunctionCall.Name,
					ToolInput:  cloneRaw(p.FunctionCall.Args),
				})
			case p.FunctionResponse != nil:
				blocks = append(blocks, CanonicalContentBlock{
					Kind:       BlockToolResult,
					ToolCallID: "call_" + p.FunctionResponse.Name,
					ToolName:   p.FunctionResponse.Name,
					Text:       string(bytes.TrimSpace(p.FunctionResponse.Response)),
				})
			case p.InlineData != nil:
				blocks = append(blocks, CanonicalContentBlock{
					Kind:       BlockImageBase64,
					MediaType:  p.InlineData.MimeType,
					Base64Data: p.InlineData.Data,
				})
			case p.Text != "":
				blocks = append(blocks, CanonicalContentBlock{
					Kind: BlockText,
					Text: p.Text,
				})
			}
		}
		req.Messages = append(req.Messages, CanonicalMessage{Role: role, Blocks: blocks})
	}

	for _, tg := range wire.Tools {
		for _, fd := range tg.FunctionDeclarations {
			req.Tools = append(req.Tools, CanonicalTool{
				Name:        fd.Name,
				Description: fd.Description,
				Parameters:  cloneRaw(fd.Parameters),
			})
		}
	}

	if wire.ToolConfig != nil && wire.ToolConfig.FunctionCallingConfig != nil {
		fc := wire.ToolConfig.FunctionCallingConfig
		switch strings.ToUpper(fc.Mode) {
		case "AUTO":
			req.ToolChoice = &CanonicalToolChoice{Kind: ToolChoiceAuto}
		case "NONE":
			req.ToolChoice = &CanonicalToolChoice{Kind: ToolChoiceNone}
		case "ANY":
			if len(fc.AllowedFunctionNames) == 1 {
				req.ToolChoice = &CanonicalToolChoice{Kind: ToolChoiceSpecific, ToolName: fc.AllowedFunctionNames[0]}
			} else if len(fc.AllowedFunctionNames) > 1 {
				req.ToolChoice = &CanonicalToolChoice{Kind: ToolChoiceUnsupported}
			} else {
				req.ToolChoice = &CanonicalToolChoice{Kind: ToolChoiceRequired}
			}
		default:
			if fc.Mode != "" {
				req.ToolChoice = &CanonicalToolChoice{Kind: ToolChoiceUnsupported}
			}
		}
	}

	if wire.GenerationConfig != nil {
		gc := wire.GenerationConfig
		req.Temperature = gc.Temperature
		req.TopP = gc.TopP
		req.MaxTokens = gc.MaxOutputTokens
		req.Stop = append([]string(nil), gc.StopSequences...)
		if gc.ResponseMimeType == "application/json" {
			if len(bytes.TrimSpace(gc.ResponseSchema)) > 0 {
				req.StructuredOutput = &StructuredConstraint{
					Kind:   "json_schema",
					Schema: cloneRaw(gc.ResponseSchema),
				}
			} else {
				req.StructuredOutput = &StructuredConstraint{Kind: "json_object"}
			}
		}
	}

	return req, nil
}

func encodeGeminiRequest(req *CanonicalRequest) ([]byte, error) {
	out := geminiRequest{
		Model: req.Model,
	}
	if len(req.System) > 0 {
		out.SystemInstruction = &geminiContent{
			Parts: []geminiPart{{Text: joinTextBlocks(req.System)}},
		}
	}

	for _, m := range req.Messages {
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		parts := make([]geminiPart, 0, len(m.Blocks))
		for _, b := range m.Blocks {
			switch b.Kind {
			case BlockText:
				parts = append(parts, geminiPart{Text: b.Text})
			case BlockImageBase64:
				mime := b.MediaType
				if mime == "" {
					mime = "image/png"
				}
				parts = append(parts, geminiPart{
					InlineData: &geminiBlob{MimeType: mime, Data: b.Base64Data},
				})
			case BlockImageURL:
				if mime, data, ok := parseDataURI(b.ImageURL); ok {
					parts = append(parts, geminiPart{
						InlineData: &geminiBlob{MimeType: mime, Data: data},
					})
				}
			case BlockToolUse:
				args := b.ToolInput
				if len(bytes.TrimSpace(args)) == 0 {
					args = json.RawMessage(`{}`)
				}
				parts = append(parts, geminiPart{
					FunctionCall: &geminiFunctionCall{Name: b.ToolName, Args: args},
				})
			case BlockToolResult:
				name := b.ToolName
				if name == "" {
					name = strings.TrimPrefix(b.ToolCallID, "call_")
				}
				respPayload, _ := json.Marshal(map[string]any{"result": b.Text})
				parts = append(parts, geminiPart{
					FunctionResponse: &geminiFunctionResponse{Name: name, Response: respPayload},
				})
			}
		}
		if len(parts) > 0 {
			out.Contents = append(out.Contents, geminiContent{Role: role, Parts: parts})
		}
	}

	if len(req.Tools) > 0 {
		decls := make([]geminiFunctionDecl, 0, len(req.Tools))
		for _, t := range req.Tools {
			decls = append(decls, geminiFunctionDecl{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  cloneRaw(t.Parameters),
			})
		}
		out.Tools = []geminiToolGroup{{FunctionDeclarations: decls}}
	}

	if req.ToolChoice != nil && req.ToolChoice.Kind != ToolChoiceUnspecified {
		fc := &geminiFunctionCallingConfig{}
		switch req.ToolChoice.Kind {
		case ToolChoiceAuto:
			fc.Mode = "AUTO"
		case ToolChoiceNone:
			fc.Mode = "NONE"
		case ToolChoiceRequired:
			fc.Mode = "ANY"
		case ToolChoiceSpecific:
			fc.Mode = "ANY"
			fc.AllowedFunctionNames = []string{req.ToolChoice.ToolName}
		}
		if fc.Mode != "" {
			out.ToolConfig = &geminiToolConfig{FunctionCallingConfig: fc}
		}
	}

	gc := &geminiGenConfig{
		Temperature:     req.Temperature,
		TopP:            req.TopP,
		MaxOutputTokens: req.MaxTokens,
		StopSequences:   append([]string(nil), req.Stop...),
	}
	hasGC := gc.Temperature != nil || gc.TopP != nil || gc.MaxOutputTokens != nil || len(gc.StopSequences) > 0
	if req.StructuredOutput != nil {
		if req.StructuredOutput.Kind == "json_object" {
			gc.ResponseMimeType = "application/json"
			hasGC = true
		} else if req.StructuredOutput.Kind == "json_schema" {
			gc.ResponseMimeType = "application/json"
			gc.ResponseSchema = cloneRaw(req.StructuredOutput.Schema)
			hasGC = true
		}
	}
	if hasGC {
		out.GenerationConfig = gc
	}

	return json.Marshal(out)
}

// ---------------------------------------------------------------------------
// Shared Decode Helpers
// ---------------------------------------------------------------------------

type contentFlags struct {
	hasThinkingSignature  bool
	hasRedactedThinking   bool
	hasEncryptedReasoning bool
}

func applyContentFlags(req *CanonicalRequest, f contentFlags) {
	if f.hasThinkingSignature {
		req.HasThinkingSignature = true
	}
	if f.hasRedactedThinking {
		req.HasRedactedThinking = true
	}
	if f.hasEncryptedReasoning {
		req.HasEncryptedReasoning = true
	}
}

func decodeOpenAIMessageContent(raw json.RawMessage) ([]CanonicalContentBlock, contentFlags, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, contentFlags{}, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, contentFlags{}, err
		}
		return []CanonicalContentBlock{{Kind: BlockText, Text: s}}, contentFlags{}, nil
	}
	var parts []struct {
		Type             string `json:"type"`
		Text             string `json:"text"`
		Thinking         string `json:"thinking"`
		Signature        string `json:"signature"`
		Data             string `json:"data"`
		EncryptedContent string `json:"encrypted_content"`
		ImageURL         json.RawMessage `json:"image_url"`
	}
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return nil, contentFlags{}, err
	}
	var flags contentFlags
	blocks := make([]CanonicalContentBlock, 0, len(parts))
	for _, p := range parts {
		if p.EncryptedContent != "" {
			flags.hasEncryptedReasoning = true
			blocks = append(blocks, CanonicalContentBlock{Kind: BlockEncryptedContent, EncryptedContent: p.EncryptedContent})
			continue
		}
		switch p.Type {
		case "text", "input_text", "output_text":
			blocks = append(blocks, CanonicalContentBlock{Kind: BlockText, Text: p.Text})
		case "image_url", "input_image":
			u := extractImageURL(p.ImageURL)
			if mime, data, ok := parseDataURI(u); ok {
				blocks = append(blocks, CanonicalContentBlock{Kind: BlockImageBase64, MediaType: mime, Base64Data: data})
			} else {
				blocks = append(blocks, CanonicalContentBlock{Kind: BlockImageURL, ImageURL: u})
			}
		case "thinking":
			if p.Signature != "" {
				flags.hasThinkingSignature = true
			}
			blocks = append(blocks, CanonicalContentBlock{Kind: BlockThinking, ThinkingText: p.Thinking, ThinkingSignature: p.Signature})
		case "redacted_thinking":
			flags.hasRedactedThinking = true
			blocks = append(blocks, CanonicalContentBlock{Kind: BlockRedactedThinking, RedactedData: p.Data})
		default:
			if p.Signature != "" {
				flags.hasThinkingSignature = true
			}
		}
	}
	return blocks, flags, nil
}

func decodeAnthropicContent(raw json.RawMessage) ([]CanonicalContentBlock, contentFlags, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, contentFlags{}, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, contentFlags{}, err
		}
		return []CanonicalContentBlock{{Kind: BlockText, Text: s}}, contentFlags{}, nil
	}
	var parts []struct {
		Type             string          `json:"type"`
		Text             string          `json:"text"`
		Thinking         string          `json:"thinking"`
		Signature        string          `json:"signature"`
		Data             string          `json:"data"`
		EncryptedContent string          `json:"encrypted_content"`
		ID               string          `json:"id"`
		Name             string          `json:"name"`
		Input            json.RawMessage `json:"input"`
		ToolUseID        string          `json:"tool_use_id"`
		Content          json.RawMessage `json:"content"`
		IsError          bool            `json:"is_error"`
		Source           *struct {
			Type      string `json:"type"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
			URL       string `json:"url"`
		} `json:"source"`
	}
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return nil, contentFlags{}, err
	}
	var flags contentFlags
	blocks := make([]CanonicalContentBlock, 0, len(parts))
	for _, p := range parts {
		if p.EncryptedContent != "" {
			flags.hasEncryptedReasoning = true
			blocks = append(blocks, CanonicalContentBlock{Kind: BlockEncryptedContent, EncryptedContent: p.EncryptedContent})
			continue
		}
		switch p.Type {
		case "text":
			blocks = append(blocks, CanonicalContentBlock{Kind: BlockText, Text: p.Text})
		case "image":
			if p.Source != nil {
				if p.Source.Type == "base64" {
					blocks = append(blocks, CanonicalContentBlock{Kind: BlockImageBase64, MediaType: p.Source.MediaType, Base64Data: p.Source.Data})
				} else if p.Source.URL != "" {
					blocks = append(blocks, CanonicalContentBlock{Kind: BlockImageURL, ImageURL: p.Source.URL})
				}
			}
		case "tool_use":
			blocks = append(blocks, CanonicalContentBlock{
				Kind:       BlockToolUse,
				ToolCallID: p.ID,
				ToolName:   p.Name,
				ToolInput:  cloneRaw(p.Input),
			})
		case "tool_result":
			resText := extractToolResultText(p.Content)
			blocks = append(blocks, CanonicalContentBlock{
				Kind:       BlockToolResult,
				ToolCallID: p.ToolUseID,
				Text:       resText,
				IsError:    p.IsError,
			})
		case "thinking":
			if p.Signature != "" {
				flags.hasThinkingSignature = true
			}
			blocks = append(blocks, CanonicalContentBlock{
				Kind:              BlockThinking,
				ThinkingText:      p.Thinking,
				ThinkingSignature: p.Signature,
			})
		case "redacted_thinking":
			flags.hasRedactedThinking = true
			blocks = append(blocks, CanonicalContentBlock{
				Kind:         BlockRedactedThinking,
				RedactedData: p.Data,
			})
		}
	}
	return blocks, flags, nil
}

func decodeOpenAIToolChoice(raw json.RawMessage, parallelToolCalls *bool) *CanonicalToolChoice {
	trimmed := bytes.TrimSpace(raw)
	var disableParallel *bool
	if parallelToolCalls != nil {
		d := !*parallelToolCalls
		disableParallel = &d
	}
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if disableParallel != nil {
			return &CanonicalToolChoice{Kind: ToolChoiceUnspecified, DisableParallelToolUse: disableParallel}
		}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return &CanonicalToolChoice{Kind: ToolChoiceUnsupported, DisableParallelToolUse: disableParallel, Raw: cloneRaw(raw)}
		}
		switch s {
		case "auto":
			return &CanonicalToolChoice{Kind: ToolChoiceAuto, DisableParallelToolUse: disableParallel}
		case "none":
			return &CanonicalToolChoice{Kind: ToolChoiceNone, DisableParallelToolUse: disableParallel}
		case "required":
			return &CanonicalToolChoice{Kind: ToolChoiceRequired, DisableParallelToolUse: disableParallel}
		default:
			return &CanonicalToolChoice{Kind: ToolChoiceUnsupported, DisableParallelToolUse: disableParallel, Raw: cloneRaw(raw)}
		}
	}
	var obj struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return &CanonicalToolChoice{Kind: ToolChoiceUnsupported, DisableParallelToolUse: disableParallel, Raw: cloneRaw(raw)}
	}
	if obj.Type == "function" {
		name := obj.Name
		if name == "" && obj.Function != nil {
			name = obj.Function.Name
		}
		if name != "" {
			return &CanonicalToolChoice{
				Kind:                   ToolChoiceSpecific,
				ToolName:               name,
				DisableParallelToolUse: disableParallel,
				Raw:                    cloneRaw(raw),
			}
		}
	}
	return &CanonicalToolChoice{Kind: ToolChoiceUnsupported, DisableParallelToolUse: disableParallel, Raw: cloneRaw(raw)}
}

func decodeOpenAIResponseFormat(raw json.RawMessage) *StructuredConstraint {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var rf struct {
		Type       string `json:"type"`
		JSONSchema *struct {
			Name   string          `json:"name"`
			Schema json.RawMessage `json:"schema"`
			Strict bool            `json:"strict"`
		} `json:"json_schema"`
	}
	if err := json.Unmarshal(trimmed, &rf); err != nil {
		return &StructuredConstraint{Kind: "custom"}
	}
	switch rf.Type {
	case "", "text":
		return nil
	case "json_object":
		return &StructuredConstraint{Kind: "json_object"}
	case "json_schema":
		sc := &StructuredConstraint{Kind: "json_schema"}
		if rf.JSONSchema != nil {
			sc.Name = rf.JSONSchema.Name
			sc.Schema = cloneRaw(rf.JSONSchema.Schema)
			sc.Strict = rf.JSONSchema.Strict
		}
		return sc
	default:
		return &StructuredConstraint{Kind: "custom"}
	}
}

func decodeResponsesTextFormat(raw json.RawMessage) *StructuredConstraint {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var tf struct {
		Type   string          `json:"type"`
		Name   string          `json:"name"`
		Schema json.RawMessage `json:"schema"`
		Strict bool            `json:"strict"`
	}
	if err := json.Unmarshal(trimmed, &tf); err != nil {
		return &StructuredConstraint{Kind: "custom"}
	}
	switch tf.Type {
	case "", "text":
		return nil
	case "json_object":
		return &StructuredConstraint{Kind: "json_object"}
	case "json_schema":
		return &StructuredConstraint{
			Kind:   "json_schema",
			Name:   tf.Name,
			Schema: cloneRaw(tf.Schema),
			Strict: tf.Strict,
		}
	default:
		return &StructuredConstraint{Kind: "custom"}
	}
}

func decodeStopField(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil && s != "" {
			return []string{s}
		}
		return nil
	}
	var arr []string
	if err := json.Unmarshal(trimmed, &arr); err == nil {
		return arr
	}
	return nil
}

func extractImageURL(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		_ = json.Unmarshal(trimmed, &s)
		return s
	}
	var obj struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(trimmed, &obj)
	return obj.URL
}

func extractToolResultText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &parts); err == nil && len(parts) > 0 {
		var sb strings.Builder
		for _, p := range parts {
			sb.WriteString(p.Text)
		}
		return sb.String()
	}
	return string(trimmed)
}

func joinTextBlocks(blocks []CanonicalContentBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Kind == BlockText {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func hasOnlyToolResults(blocks []CanonicalContentBlock) bool {
	if len(blocks) == 0 {
		return false
	}
	for _, b := range blocks {
		if b.Kind != BlockToolResult {
			return false
		}
	}
	return true
}

func normalizeJSONArgs(args string) json.RawMessage {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return json.RawMessage(`{}`)
	}
	if json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	b, _ := json.Marshal(trimmed)
	return b
}

func rawJSONAsString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "{}"
	}
	return string(trimmed)
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp
}

func parseDataURI(u string) (mimeType, base64Data string, ok bool) {
	if !strings.HasPrefix(strings.ToLower(u), "data:") {
		return "", "", false
	}
	rest := u[5:]
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return "", "", false
	}
	meta := rest[:comma]
	data := rest[comma+1:]
	if !strings.Contains(strings.ToLower(meta), ";base64") {
		return "", "", false
	}
	mime := strings.SplitN(meta, ";", 2)[0]
	if mime == "" {
		mime = "application/octet-stream"
	}
	return mime, data, true
}
