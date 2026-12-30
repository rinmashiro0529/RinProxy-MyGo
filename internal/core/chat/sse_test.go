package chat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func runFrames(t *testing.T, model, frames string, observer func(Snapshot)) Result {
	t.Helper()
	calls := 0
	b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
		calls++
		if calls > 1 {
			t.Fatal("unexpected transparent retry")
		}
		return response(200, frames), nil
	})), "https://relay.invalid", 1)
	return b.Send(t.Context(), request(model, High), nil, observer)
}

func TestStreamFixturesAndPartialEOF(t *testing.T) {
	for _, tc := range []struct {
		name, model, text, marker string
		usage                     Usage
	}{
		{"openai", "gpt", "hello", "data: [DONE]", Usage{Input: 7, Output: 3, Reasoning: 2, Total: 10}},
		{"anthropic", "claude", "literal message_stop", "data: {\"type\":\"message_stop\"}", Usage{Input: 8, Output: 4}},
	} {
		raw := strings.TrimRight(fixture(t, tc.name+".sse"), "\n")
		for _, sep := range []string{"\n", "\r\n"} {
			for _, full := range []bool{true, false} {
				frames := raw
				want := "completed"
				if !full {
					frames = strings.TrimSuffix(frames, tc.marker)
					want = "interrupted"
				}
				var snapshots []Snapshot
				got := runFrames(t, tc.model, strings.ReplaceAll(frames, "\n", sep), func(s Snapshot) { snapshots = append(snapshots, s) })
				if got.State != want || got.Text != tc.text || got.Usage != tc.usage || got.Reasoning != "plan" || len(got.Attempts) != 1 || len(snapshots) == 0 || snapshots[len(snapshots)-1] != got.Snapshot {
					t.Fatalf("%s full=%v: %+v", tc.name, full, got)
				}
			}
		}
	}
	for _, tc := range []struct {
		model, data string
		complete    bool
	}{
		{"gpt", "data:\t [DONE] \t", true}, {"gpt", "data: [DONE]\r", false}, {"gpt", "data: \u00a0[DONE]", false}, {"gpt", "data: [done]", false}, {"gpt", `data: {"type":"message_stop"}`, false},
		{"claude", "event: message_stop\n\n", false}, {"claude", "data: [DONE]", false}, {"claude", `data: {"Type":"message_stop"}`, false}, {"claude", `data: {"delta":{"type":"message_stop"}}`, false},
		{"claude", `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"\"message_stop\""}}`, false},
	} {
		if got := runFrames(t, tc.model, tc.data, nil); (got.State == "completed") != tc.complete {
			t.Fatal(tc, got.State)
		}
	}
}

func TestOversizeCannotComplete(t *testing.T) {
	big := strings.Repeat("x", sseLimit)
	multi := "data: " + big[:len(big)/2] + "\ndata: " + big[:len(big)/2] + "\n"
	for _, tc := range []struct {
		name, frames       string
		skipped, completed bool
	}{
		{"single line", "data:" + big + "\ndata: [DONE]", true, false},
		{"oversize comment", ":" + big + "\r\ndata: [DONE]\r\n\r\n", true, false},
		{"aggregate", multi + "data: [DONE]\n\n", true, false},
		{"separate valid event", multi + "\ndata: [DONE]", true, true},
		{"line exact", "data:" + strings.Repeat(" ", sseLimit-5-6) + "[DONE]\r\n\r\n", false, true},
		{"event exact", "data:" + strings.Repeat(" ", sseLimit/2) + "\ndata:" + strings.Repeat(" ", sseLimit/2-1) + "\n\ndata: [DONE]", true, true}, // exactly 1 MiB, but not valid JSON
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runFrames(t, "gpt", tc.frames, nil)
			if (got.State == "completed") != tc.completed || got.Attempts[0].SkippedEvent != tc.skipped {
				t.Fatal(got.State, got.Attempts)
			}
		})
	}
	// Distinguish the aggregate byte limit from invalid JSON handling.
	for _, size := range []int{sseLimit, sseLimit + 1} {
		line := "data:" + big[:size/2] + "\ndata:" + big[:size-size/2-1]
		n, skip := 0, 0
		err := scanSSE(strings.NewReader(line), func(d []byte) bool { n = len(d); return false }, func() { skip++ })
		if err != nil || size == sseLimit && (n != size || skip != 0) || size > sseLimit && (n != 0 || skip != 1) {
			t.Fatal(size, n, skip, err)
		}
	}
}

func TestRetryBarrier(t *testing.T) {
	const reject = `{"error":{"param":"reasoning_effort","message":"Invalid value 'high'"}}`
	for _, tc := range []struct {
		name, model, chunk string
		want               Snapshot
	}{
		{"answer", "gpt", `{"choices":[{"delta":{"content":"a"}}]}`, Snapshot{Text: "a"}},
		{"reasoning", "gpt", `{"choices":[{"delta":{"reasoning":"r"}}]}`, Snapshot{Reasoning: "r"}},
		{"reasoning content wins", "gpt", `{"choices":[{"delta":{"reasoning":"other","reasoning_content":"r"}}]}`, Snapshot{Reasoning: "r"}},
		{"usage only", "gpt", `{"usage":{"completion_tokens":3}}`, Snapshot{Usage: Usage{Output: 3}}},
		{"reasoning tokens only", "gpt", `{"usage":{"completion_tokens_details":{"reasoning_tokens":9}}}`, Snapshot{Usage: Usage{Reasoning: 9}}},
		{"cached tokens only", "gpt", `{"usage":{"prompt_tokens_details":{"cached_tokens":9}}}`, Snapshot{Usage: Usage{CacheRead: 9}}},
		{"anthropic cache only", "claude", `{"type":"message_start","message":{"usage":{"cache_creation_input_tokens":4}}}`, Snapshot{Usage: Usage{CacheWrite: 4}}},
		{"anthropic usage", "claude", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`, Snapshot{Usage: Usage{Input: 1}}},
		{"anthropic thinking", "claude", `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"r"}}`, Snapshot{Reasoning: "r"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var emitted []Snapshot
			got := runFrames(t, tc.model, "data: "+tc.chunk+"\n\ndata: "+reject+"\n\n", func(s Snapshot) { emitted = append(emitted, s) })
			if got.State != "failed" || got.Failure.Kind != "providerError" || got.Snapshot != tc.want || len(emitted) != 1 || emitted[0] != tc.want {
				t.Fatal(got, emitted)
			}
		})
	}
	// A provider can put the output and rejection in the same object.
	got := runFrames(t, "gpt", `data: {"usage":{"total_tokens":7},"error":{"param":"reasoning_effort","message":"Invalid value 'high'"}}`, nil)
	if got.Usage.Total != 7 || got.Failure.Kind != "providerError" {
		t.Fatal(got)
	}
	// Invalid/all-zero usage is not a published sample and doesn't block a
	// distinct zero-output retry. A provider error is allowed inside a 200 SSE.
	for _, u := range []string{`null`, `{}`, `{"total_tokens":0}`, `{"prompt_tokens":-1}`, `{"completion_tokens":1.5}`, `{"completion_tokens":"2"}`} {
		calls := 0
		emitted := 0
		b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return response(200, "data: {\"usage\":"+u+"}\n\ndata: "+reject), nil
			}
			return response(200, done("")), nil
		})), "https://relay.invalid", 1)
		got := b.Send(t.Context(), request("gpt", High), nil, func(Snapshot) { emitted++ })
		if calls != 2 || emitted != 0 || got.State != "completed" || got.Attempts[1].Plan.Wire != "medium" {
			t.Fatal(u, calls, emitted, got)
		}
	}
}

type stalledBody struct {
	*io.PipeReader
	closes atomic.Int32
}

func (b *stalledBody) Close() error { b.closes.Add(1); return b.PipeReader.Close() }

func TestCancelClosesAndKeepsPartial(t *testing.T) {
	for _, kind := range []string{"userStop", "externalCancellation", "connectionChanged"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			rd, w := io.Pipe()
			defer w.Close()
			body := &stalledBody{PipeReader: rd}
			e := NewEngine(trip(func(*http.Request) (*http.Response, error) { v := response(200, ""); v.Body = body; return v, nil }))
			b := binding(t, e, "https://relay.invalid", 1)
			ready := make(chan struct{})
			result := make(chan Result, 1)
			go func() { result <- b.Send(ctx, request("gpt", Max), nil, func(Snapshot) { close(ready) }) }()
			if _, err := io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"); err != nil {
				t.Fatal(err)
			}
			<-ready
			state := "interrupted"
			switch kind {
			case "userStop":
				cancel(ErrUserStop)
				state = "stopped"
			case "externalCancellation":
				cancel(errors.New("sensitive reason"))
			case "connectionChanged":
				e.Unbind()
			}
			got := <-result
			if got.State != state || got.Failure.Kind != kind || len(got.Attempts) != 1 || got.Text != "partial" || body.closes.Load() != 1 {
				t.Fatal(got, body.closes.Load())
			}
		})
	}
}
