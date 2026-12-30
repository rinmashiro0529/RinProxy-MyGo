package translator_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/gateway/passthrough"
	"cpa-quota-mygo/internal/core/gateway/translator"
	"cpa-quota-mygo/internal/core/ports"
)

// T04 (Part 1): Homogeneous Raw Passthrough preserves prefix/suffix SHA-256
// byte-for-byte after model alias rewriting and exhausts RetryBudget before the
// first response header/byte is published downstream.
func TestT04_HomogeneousRawPassthroughSHA256AndPublishBarrier(t *testing.T) {
	prefix := "{\n\t\"metadata\": {\"nested\": [1, 2, {\"keep_ws\": \"a   b\\tc\", \"jp\": \"日本語\"}], \"precision\": 0.10000},\n\t\"unknown_vendor_ext\": {\"trace_flags\": [true, false, null]},\n\t\"model\" :   "
	origQuoted := `"alias/fast-default"`
	suffix := "  ,\n\t\"stream\": true,\n\t\"messages\": [\n\t\t{\"role\": \"user\", \"content\": \"preserve every single byte!\"}\n\t]\n}\n"
	raw := []byte(prefix + origQuoted + suffix)

	modelStart := int64(len(prefix))
	modelEnd := modelStart + int64(len(origQuoted))
	wantPrefixSHA := sha256.Sum256(raw[:modelStart])
	wantSuffixSHA := sha256.Sum256(raw[modelEnd:])

	targetModel := "claude-sonnet-4-6"
	rewrittenReader, rewrittenLen, err := passthrough.RewriteModelSpan(raw, modelStart, modelEnd, targetModel)
	if err != nil {
		t.Fatalf("RewriteModelSpan failed: %v", err)
	}
	rewritten, err := io.ReadAll(rewrittenReader)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if int64(len(rewritten)) != rewrittenLen {
		t.Fatalf("rewritten length mismatch: got=%d reported=%d", len(rewritten), rewrittenLen)
	}

	targetQuoted := strconv.Quote(targetModel)
	gotPrefixSHA := sha256.Sum256(rewritten[:modelStart])
	gotSuffixSHA := sha256.Sum256(rewritten[modelStart+int64(len(targetQuoted)):])
	if gotPrefixSHA != wantPrefixSHA {
		t.Fatalf("prefix SHA-256 mismatch: got=%x want=%x", gotPrefixSHA, wantPrefixSHA)
	}
	if gotSuffixSHA != wantSuffixSHA {
		t.Fatalf("suffix SHA-256 mismatch: got=%x want=%x", gotSuffixSHA, wantSuffixSHA)
	}
	if string(rewritten[modelStart:modelStart+int64(len(targetQuoted))]) != targetQuoted {
		t.Fatalf("model span mismatch: got=%s want=%s", rewritten[modelStart:modelStart+int64(len(targetQuoted))], targetQuoted)
	}

	// Verify PublishBarrier marks published BEFORE first header/byte and zeros RetryBudget.
	budget := ports.NewRetryBudget(4)
	if _, ok := budget.TryAcquireAttempt(); !ok {
		t.Fatalf("expected initial attempt to acquire")
	}
	if budget.Remaining() != 3 {
		t.Fatalf("expected 3 remaining attempts, got %d", budget.Remaining())
	}
	barrier := ports.NewPublishBarrier(budget)

	rec := httptest.NewRecorder()
	streamBody := io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
	written, err := passthrough.WriteDownstreamResponse(rec, http.StatusOK, http.Header{"Content-Type": {"text/event-stream"}}, streamBody, barrier)
	if err != nil {
		t.Fatalf("WriteDownstreamResponse failed: %v", err)
	}
	if written == 0 {
		t.Fatalf("expected non-zero downstream bytes")
	}
	if !barrier.Published() {
		t.Fatalf("expected barrier.Published() == true after downstream write")
	}
	if budget.Remaining() != 0 {
		t.Fatalf("expected RetryBudget.Remaining() == 0 after publish, got %d", budget.Remaining())
	}
}

// T04 (Part 2): Heterogeneous translation MUST reject thinking.signature,
// redacted_thinking, encrypted_content, previous_response_id, LockedContinuation,
// and non-mappable constraints with ports.ErrUnsupportedConversion (HTTP 422)
// strictly BEFORE issuing any upstream call (upstream call count == 0).
func TestT04_HeterogeneousSafetyRedlinesReturn422WithZeroUpstreamCalls(t *testing.T) {
	cases := []struct {
		name         string
		src          ports.WireProtocol
		dst          ports.WireProtocol
		continuation ports.ContinuationKind
		body         string
	}{
		{
			name:         "anthropic_thinking_signature_to_openai_chat",
			src:          ports.ProtocolAnthropic,
			dst:          ports.ProtocolOpenAIChat,
			continuation: ports.CleanTurnBoundary,
			body: `{
				"model":"claude-sonnet-4-6",
				"max_tokens":1024,
				"messages":[
					{"role":"user","content":"solve this"},
					{"role":"assistant","content":[
						{"type":"thinking","thinking":"step 1","signature":"sig_opaque_abc123"},
						{"type":"text","text":"answer"}
					]},
					{"role":"user","content":"follow up"}
				]
			}`,
		},
		{
			name:         "anthropic_redacted_thinking_to_gemini",
			src:          ports.ProtocolAnthropic,
			dst:          ports.ProtocolGemini,
			continuation: ports.CleanTurnBoundary,
			body: `{
				"model":"claude-sonnet-4-6",
				"max_tokens":1024,
				"messages":[
					{"role":"assistant","content":[{"type":"redacted_thinking","data":"opaque_blob"}]},
					{"role":"user","content":"continue"}
				]
			}`,
		},
		{
			name:         "responses_encrypted_content_to_anthropic",
			src:          ports.ProtocolOpenAIResponses,
			dst:          ports.ProtocolAnthropic,
			continuation: ports.CleanTurnBoundary,
			body: `{
				"model":"gpt-5",
				"input":[
					{"type":"reasoning","encrypted_content":"enc_v1_secret_blob"},
					{"type":"message","role":"user","content":[{"type":"input_text","text":"next"}]}
				]
			}`,
		},
		{
			name:         "responses_previous_response_id_to_openai_chat",
			src:          ports.ProtocolOpenAIResponses,
			dst:          ports.ProtocolOpenAIChat,
			continuation: ports.CleanTurnBoundary,
			body: `{
				"model":"gpt-5",
				"previous_response_id":"resp_01abc",
				"input":"continue"
			}`,
		},
		{
			name:         "locked_continuation_clean_body_rejected",
			src:          ports.ProtocolOpenAIChat,
			dst:          ports.ProtocolAnthropic,
			continuation: ports.LockedContinuation,
			body:         `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:         "strict_json_schema_to_anthropic_rejected",
			src:          ports.ProtocolOpenAIChat,
			dst:          ports.ProtocolAnthropic,
			continuation: ports.CleanTurnBoundary,
			body: `{
				"model":"gpt-4o",
				"messages":[{"role":"user","content":"return json"}],
				"response_format":{"type":"json_schema","json_schema":{"name":"out","strict":true,"schema":{"type":"object"}}}
			}`,
		},
		{
			name:         "anthropic_disable_parallel_tool_use_to_gemini_rejected",
			src:          ports.ProtocolAnthropic,
			dst:          ports.ProtocolGemini,
			continuation: ports.CleanTurnBoundary,
			body: `{
				"model":"claude-sonnet-4-6",
				"max_tokens":512,
				"messages":[{"role":"user","content":"call tool"}],
				"tools":[{"name":"lookup","input_schema":{"type":"object"}}],
				"tool_choice":{"type":"auto","disable_parallel_tool_use":true}
			}`,
		},
		{
			name:         "gemini_thought_signature_to_openai_chat_rejected",
			src:          ports.ProtocolGemini,
			dst:          ports.ProtocolOpenAIChat,
			continuation: ports.CleanTurnBoundary,
			body: `{
				"model":"gemini-2.5-pro",
				"contents":[{"role":"model","parts":[{"thought":true,"text":"hmm","thoughtSignature":"gem_sig_99"}]}]
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32
			simulateUpstream := func(_ []byte) {
				upstreamCalls.Add(1)
			}

			translated, err := translator.TranslateRequest(translator.TranslateRequestOptions{
				SourceProtocol: tc.src,
				TargetProtocol: tc.dst,
				Continuation:   tc.continuation,
				TargetModel:    "target-model",
				Body:           []byte(tc.body),
			})
			if err == nil {
				simulateUpstream(translated)
				t.Fatalf("expected 422 ErrUnsupportedConversion, got nil (output=%s)", string(translated))
			}
			if !errors.Is(err, ports.ErrUnsupportedConversion) {
				t.Fatalf("expected errors.Is(err, ports.ErrUnsupportedConversion), got %v", err)
			}
			var convErr *translator.UnsupportedConversionError
			if !errors.As(err, &convErr) {
				t.Fatalf("expected *UnsupportedConversionError, got %T", err)
			}
			if convErr.StatusCode() != http.StatusUnprocessableEntity {
				t.Fatalf("expected HTTP 422, got %d", convErr.StatusCode())
			}
			if upstreamCalls.Load() != 0 {
				t.Fatalf("upstream call count = %d, want 0", upstreamCalls.Load())
			}
		})
	}
}

// T04 (Part 3): Clean cross-protocol request, JSON response, and SSE stream
// translations across OpenAI Chat, OpenAI Responses, Anthropic, and Gemini.
func TestT04_CleanCrossProtocolRequestResponseAndSSETranslation(t *testing.T) {
	openAIChatReq := `{
		"model": "gpt-4o",
		"stream": true,
		"temperature": 0.2,
		"max_tokens": 512,
		"messages": [
			{"role": "system", "content": "You are terse."},
			{"role": "user", "content": "What is the weather in Tokyo?"}
		],
		"tools": [{
			"type": "function",
			"function": {
				"name": "get_weather",
				"description": "Fetch weather",
				"parameters": {"type": "object", "properties": {"city": {"type": "string"}}}
			}
		}],
		"tool_choice": "auto"
	}`

	// 1. OpenAI Chat -> Anthropic request
	anthBytes, err := translator.TranslateRequest(translator.TranslateRequestOptions{
		SourceProtocol: ports.ProtocolOpenAIChat,
		TargetProtocol: ports.ProtocolAnthropic,
		Continuation:   ports.CleanTurnBoundary,
		TargetModel:    "claude-sonnet-4-6",
		Body:           []byte(openAIChatReq),
	})
	if err != nil {
		t.Fatalf("OpenAI Chat -> Anthropic failed: %v", err)
	}
	var anthMap map[string]any
	if err := json.Unmarshal(anthBytes, &anthMap); err != nil {
		t.Fatalf("invalid Anthropic JSON: %v", err)
	}
	if anthMap["model"] != "claude-sonnet-4-6" || anthMap["system"] != "You are terse." {
		t.Fatalf("unexpected Anthropic request payload: %s", string(anthBytes))
	}

	// 2. Anthropic -> Gemini request
	gemBytes, err := translator.TranslateRequest(translator.TranslateRequestOptions{
		SourceProtocol: ports.ProtocolAnthropic,
		TargetProtocol: ports.ProtocolGemini,
		Continuation:   ports.CleanTurnBoundary,
		TargetModel:    "gemini-2.5-pro",
		Body:           anthBytes,
	})
	if err != nil {
		t.Fatalf("Anthropic -> Gemini failed: %v", err)
	}
	var gemMap map[string]any
	if err := json.Unmarshal(gemBytes, &gemMap); err != nil {
		t.Fatalf("invalid Gemini JSON: %v", err)
	}
	if gemMap["model"] != "gemini-2.5-pro" || gemMap["systemInstruction"] == nil {
		t.Fatalf("unexpected Gemini request payload: %s", string(gemBytes))
	}

	// 3. Gemini -> OpenAI Responses request
	respReqBytes, err := translator.TranslateRequest(translator.TranslateRequestOptions{
		SourceProtocol: ports.ProtocolGemini,
		TargetProtocol: ports.ProtocolOpenAIResponses,
		Continuation:   ports.CleanTurnBoundary,
		TargetModel:    "gpt-5",
		Body:           gemBytes,
	})
	if err != nil {
		t.Fatalf("Gemini -> OpenAI Responses failed: %v", err)
	}
	var respReqMap map[string]any
	if err := json.Unmarshal(respReqBytes, &respReqMap); err != nil {
		t.Fatalf("invalid OpenAI Responses JSON: %v", err)
	}
	if respReqMap["model"] != "gpt-5" || respReqMap["instructions"] != "You are terse." {
		t.Fatalf("unexpected OpenAI Responses request payload: %s", string(respReqBytes))
	}

	// 4. Non-streaming response: Anthropic -> OpenAI Chat
	anthResp := `{
		"id":"msg_01",
		"type":"message",
		"role":"assistant",
		"model":"claude-sonnet-4-6",
		"content":[{"type":"text","text":"Sunny, 22C."}],
		"stop_reason":"end_turn",
		"usage":{"input_tokens":12,"output_tokens":5}
	}`
	chatRespBytes, err := translator.TranslateResponse(ports.ProtocolAnthropic, ports.ProtocolOpenAIChat, []byte(anthResp))
	if err != nil {
		t.Fatalf("TranslateResponse Anthropic -> OpenAI Chat failed: %v", err)
	}
	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(chatRespBytes, &chatResp); err != nil {
		t.Fatalf("unmarshal translated chat response: %v", err)
	}
	if len(chatResp.Choices) != 1 || chatResp.Choices[0].Message.Content != "Sunny, 22C." || chatResp.Choices[0].FinishReason != "stop" {
		t.Fatalf("unexpected translated chat response: %s", string(chatRespBytes))
	}
	if chatResp.Usage.PromptTokens != 12 || chatResp.Usage.CompletionTokens != 5 {
		t.Fatalf("unexpected usage: %+v", chatResp.Usage)
	}

	// 5. SSE Stream: Anthropic SSE -> OpenAI Chat SSE
	anthSSE := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_stream_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":10}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world!"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
		``,
	}, "\n")

	translatedStream := translator.TranslateSSEStream(ports.ProtocolAnthropic, ports.ProtocolOpenAIChat, io.NopCloser(strings.NewReader(anthSSE)))
	sseOut, err := io.ReadAll(translatedStream)
	_ = translatedStream.Close()
	if err != nil {
		t.Fatalf("TranslateSSEStream Anthropic -> OpenAI Chat failed: %v", err)
	}
	sseStr := string(sseOut)
	if !strings.Contains(sseStr, `"content":"Hello "`) || !strings.Contains(sseStr, `"content":"world!"`) {
		t.Fatalf("translated OpenAI Chat SSE missing text deltas:\n%s", sseStr)
	}
	if !strings.Contains(sseStr, `"finish_reason":"stop"`) || !strings.Contains(sseStr, "data: [DONE]") {
		t.Fatalf("translated OpenAI Chat SSE missing stop/DONE:\n%s", sseStr)
	}

	// 6. SSE Stream round-trip: OpenAI Chat SSE -> Anthropic SSE
	var backToAnth bytes.Buffer
	if err := translator.TranslateSSE(ports.ProtocolOpenAIChat, ports.ProtocolAnthropic, bytes.NewReader(sseOut), &backToAnth); err != nil {
		t.Fatalf("TranslateSSE OpenAI Chat -> Anthropic failed: %v", err)
	}
	anthOut := backToAnth.String()
	if !strings.Contains(anthOut, "event: message_start") ||
		!strings.Contains(anthOut, `"text":"Hello "`) ||
		!strings.Contains(anthOut, `"text":"world!"`) ||
		!strings.Contains(anthOut, "event: message_stop") {
		t.Fatalf("round-trip Anthropic SSE incomplete:\n%s", anthOut)
	}

	// 7. SSE Stream: Gemini SSE -> OpenAI Responses SSE
	gemSSE := "data: {\"modelVersion\":\"gemini-2.5-pro\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Hi \"}]}}]}\n\n" +
		"data: {\"modelVersion\":\"gemini-2.5-pro\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"there\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":2}}\n\n"
	var respSSE bytes.Buffer
	if err := translator.TranslateSSE(ports.ProtocolGemini, ports.ProtocolOpenAIResponses, strings.NewReader(gemSSE), &respSSE); err != nil {
		t.Fatalf("TranslateSSE Gemini -> OpenAI Responses failed: %v", err)
	}
	respSSEStr := respSSE.String()
	if !strings.Contains(respSSEStr, "event: response.created") ||
		!strings.Contains(respSSEStr, `"delta":"Hi "`) ||
		!strings.Contains(respSSEStr, `"delta":"there"`) ||
		!strings.Contains(respSSEStr, "event: response.completed") {
		t.Fatalf("Gemini -> OpenAI Responses SSE incomplete:\n%s", respSSEStr)
	}
}
