package chat

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/storage"
)

type modelClock struct{ ns atomic.Int64 }

func (c *modelClock) now() time.Time          { return time.Unix(1000, c.ns.Load()) }
func (c *modelClock) advance(d time.Duration) { c.ns.Add(d.Nanoseconds()) }

func TestFirstTokenFrames(t *testing.T) {
	const (
		usage    = `{"usage":{"prompt_tokens":10}}`
		thinking = `{"choices":[{"index":0,"delta":{"reasoning_content":"plan"}}]}`
		space    = `{"choices":[{"index":0,"delta":{"content":" "}}]}`
		empty    = `{"choices":[{"index":0,"delta":{"content":"","reasoning":""}}]}`
		toolID   = `{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"id"}]}}]}`
		toolName = `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"run"}}]}}]}`
		toolArgs = `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{}"}}]}}]}`
		start    = `{"type":"content_block_start","index":0,"content_block":`
		delta    = `{"type":"content_block_delta","index":0,"delta":`
	)
	for _, tc := range []struct {
		name     string
		protocol Protocol
		events   []string
		first    int // 1-based; 0 means no observable first token
	}{
		{"usage then reasoning then text", ChatCompletions, []string{usage, thinking, space}, 2},
		{"whitespace", ChatCompletions, []string{empty, space}, 2},
		{"function name", ChatCompletions, []string{toolID, toolName, toolArgs}, 2},
		{"function arguments", ChatCompletions, []string{toolID, toolArgs, toolName}, 2},
		{"wrong choice", ChatCompletions, []string{usage, `{"choices":[{"index":1,"delta":{"content":"no"}}]}`, "[DONE]"}, 0},
		{"usage only", ChatCompletions, []string{usage, "[DONE]"}, 0},
		{"error with text", ChatCompletions, []string{`{"choices":[{"index":0,"delta":{"content":"no"}}],"error":{}}`}, 0},
		{"corrupt before", ChatCompletions, []string{"{", space}, 0},
		{"corrupt after", ChatCompletions, []string{space, "{"}, 1},
		{"bad tool type", ChatCompletions, []string{`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"invalid","function":{"name":"run"}}]}}]}`}, 0},
		{"bad tool index", ChatCompletions, []string{`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":-1,"function":{"arguments":"{}"}}]}}]}`}, 0},
		{"empty then text", Messages, []string{start + `{"type":"text","text":""}}`, delta + `{"type":"text_delta","text":" "}}`}, 2},
		{"thinking delta", Messages, []string{`{"type":"message_start","message":{"usage":{"input_tokens":1}}}`, start + `{"type":"thinking","thinking":""}}`, delta + `{"type":"thinking_delta","thinking":"plan"}}`}, 3},
		{"named no-arg tool", Messages, []string{start + `{"type":"tool_use","name":"run","id":"id","input":{}}}`}, 1},
		{"partial json", Messages, []string{start + `{"type":"tool_use","name":" ","id":"id","input":{}}}`, delta + `{"type":"input_json_delta","partial_json":""}}`, delta + `{"type":"input_json_delta","partial_json":"{"}}`}, 3},
		{"orphan partial json", Messages, []string{delta + `{"type":"input_json_delta","partial_json":"{"}}`}, 0},
		{"private blocks", Messages, []string{`{"type":"ping"}`, start + `{"type":"thinking","thinking":"","signature":"sig"}}`, delta + `{"type":"signature_delta","signature":"more"}}`, `{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"hidden"}}`, `{"type":"message_stop"}`}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c modelClock
			s := stream{now: c.now}
			// Publishing usage/text has its own cost, and cannot move the TTFT sample.
			s.publish = func(Snapshot) { c.advance(time.Minute) }
			var want time.Time
			for i, event := range tc.events {
				c.advance(time.Second)
				if tc.first == i+1 {
					want = c.now()
				}
				s.frame(Plan{Protocol: tc.protocol, Tools: true}, []byte(event))
				if s.hasFirstToken != !want.IsZero() || s.firstTokenAt != want {
					t.Fatalf("frame %d: firstTokenAt=%v, recorded=%t, want %v", i+1, s.firstTokenAt, s.hasFirstToken, want)
				}
			}
		})
	}
}

func TestAttemptTimingBoundaries(t *testing.T) {
	for _, d := range []time.Duration{0, 500 * time.Nanosecond, -1} {
		t.Run(d.String(), func(t *testing.T) {
			var c modelClock
			e := NewEngine(trip(func(*http.Request) (*http.Response, error) {
				c.advance(d)
				return answerStream(ChatCompletions, 12), nil
			}))
			e.now = c.now
			b := binding(t, e, "https://relay.invalid", 1)
			r := b.Send(t.Context(), request("gpt", Automatic), nil, nil)
			a := r.Attempts[0]
			if r.State != "completed" || a.HasDuration != (d >= 0) || a.HasTTFT != (d >= 0) || d >= 0 && (a.Duration != d || a.TTFT != d) {
				t.Fatal(a)
			}
		})
	}
	for _, first := range []time.Duration{-1, 11} {
		a := Attempt{StartedAt: time.Unix(0, 0)}
		a.finishTiming(a.StartedAt.Add(10), &stream{hasFirstToken: true, firstTokenAt: a.StartedAt.Add(first)})
		if !a.HasDuration || a.Duration != 10 || a.HasTTFT {
			t.Fatal(a)
		}
	}
}

// Exercise diagnostic reads and response cleanup after the status was observed.
type delayedBody struct {
	io.Reader
	clock *modelClock
}

func (b delayedBody) Read(p []byte) (int, error) {
	b.clock.advance(time.Second)
	return b.Reader.Read(p)
}
func (b delayedBody) Close() error { b.clock.advance(time.Minute); return nil }

func checkStoredTime(t *testing.T, a storage.Attempt, duration, first time.Duration) {
	t.Helper()
	nullable := func(d time.Duration) sql.NullInt64 {
		if d < 0 {
			return sql.NullInt64{}
		}
		return sql.NullInt64{Int64: d.Nanoseconds(), Valid: true}
	}
	if a.DurationNS != nullable(duration) || a.TTFTNS != nullable(first) {
		t.Fatalf("stored duration=%v, TTFT=%v; want %v, %v", a.DurationNS, a.TTFTNS, nullable(duration), nullable(first))
	}
}

func TestRetryTimingAndProgress(t *testing.T) {
	var c modelClock
	calls := 0
	e := NewEngine(trip(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			c.advance(120 * time.Millisecond)
			r := response(400, `{"error":{"param":"reasoning_effort","message":"Invalid value 'high'"}}`)
			r.Body = delayedBody{r.Body, &c}
			return r, nil
		}
		c.advance(300 * time.Millisecond)
		return answerStream(ChatCompletions, 12), nil
	}))
	e.now = c.now
	b := binding(t, e, "https://relay.invalid", 1)
	r := b.Send(t.Context(), request("gpt", High), nil, func(Snapshot) { c.advance(1200 * time.Millisecond) })
	if r.State != "completed" || len(r.Attempts) != 2 || calls != 2 || r.Attempts[1].Plan.Wire != "medium" {
		t.Fatal(r)
	}
	g := generation{snapshot: r.Snapshot, attemptID: "first"}
	rows := g.progress(r.State, &r).Attempts
	checkStoredTime(t, rows[0], 120*time.Millisecond, -1)
	checkStoredTime(t, rows[1], 1500*time.Millisecond, 300*time.Millisecond)
	if rows[0].Usage != (storage.Usage{}) || rows[1].Usage.Input != 12 || rows[0].State != "failed" || rows[1].State != "completed" || rows[0].CompletedAt >= rows[1].CreatedAt {
		t.Fatal(rows)
	}
	for i, a := range r.Attempts {
		if rows[i].CreatedAt != a.StartedAt.UnixMilli() || rows[i].CompletedAt != a.CompletedAt.UnixMilli() {
			t.Fatal(rows[i], a)
		}
	}

	// Historical wall time in the future must not change either measured interval.
	historical := storage.Attempt{CreatedAt: c.now().Add(time.Hour).UnixMilli()}
	g.reply.Attempts = []storage.Attempt{historical}
	rows = g.progress(r.State, &r).Attempts
	for _, row := range rows[1:] {
		if row.CreatedAt != historical.CreatedAt || row.CompletedAt != row.CreatedAt {
			t.Fatal(row)
		}
	}
	checkStoredTime(t, rows[1], 120*time.Millisecond, -1)
	checkStoredTime(t, rows[2], 1500*time.Millisecond, 300*time.Millisecond)
}

func TestPreflightTimingUnknown(t *testing.T) {
	b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected dispatch"); return nil, nil })), "https://relay.invalid", 1)
	b.now = func() time.Time { t.Fatal("unexpected clock sample"); return time.Time{} }
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(ErrUserStop)
	g := generation{attemptID: "pending"}
	r := b.Send(ctx, request("gpt", High), nil, nil)
	if r.State != "stopped" || len(r.Attempts) != 0 {
		t.Fatal(r)
	}
	checkStoredTime(t, g.progress(r.State, &r).Attempts[0], -1, -1)
	checkStoredTime(t, g.progress("streaming", nil).Attempts[0], -1, -1)
	b.key = domain.CPAClientAPIKey{}
	r = b.Send(t.Context(), request("gpt", High), nil, nil)
	if r.Failure.Kind != "invalidBinding" {
		t.Fatal(r)
	}
	checkStoredTime(t, g.progress(r.State, &r).Attempts[0], -1, -1)
}

func TestStopTimingInGeneration(t *testing.T) {
	for _, stage := range []string{"before request", "during stream", "retired stream", "during tool"} {
		t.Run(stage, func(t *testing.T) {
			var c modelClock
			ready := make(chan struct{})
			calls := 0
			o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/search" {
					close(ready)
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				calls++
				c.advance(time.Second)
				if stage == "during tool" {
					return toolStream(ChatCompletions, 10, ToolCall{"s", "web_search", `{"query":"paper"}`}), nil
				}
				resp := response(200, "")
				// Enter the second read only after the first frame was published.
				resp.Body = io.NopCloser(io.MultiReader(strings.NewReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n"), readFunc(func(p []byte) (int, error) {
					close(ready)
					<-r.Context().Done()
					return copy(p, "data: {\"usage\":{\"prompt_tokens\":999}}\n\n"), io.EOF
				})))
				return resp, nil
			})
			o.b.now = c.now
			release := make(chan struct{})
			if stage == "before request" {
				o.ticker = func(time.Duration) (<-chan time.Time, func()) { close(ready); <-release; return nil, func() {} }
			}
			d, err := o.Start(t.Context(), "send", Command{Scope: scope, Text: "find paper"})
			if err != nil {
				t.Fatal(err)
			}
			<-ready
			c.advance(time.Minute)
			state := "stopped"
			if stage == "retired stream" {
				state = "interrupted"
				o.mu.Lock()
				o.retire()
				o.mu.Unlock()
			} else {
				o.Stop(d.Epoch, d.OperationID)
			}
			close(release)
			o.wg.Wait()
			_, ms, err := o.store.Read(t.Context(), scope.ConversationID)
			if err != nil || len(ms) != 2 {
				t.Fatal(ms, err)
			}
			m := ms[1]
			if m.State != state || len(m.Attempts) != 1 {
				t.Fatal(m)
			}
			a := m.Attempts[0]
			switch stage {
			case "before request":
				if calls != 0 {
					t.Fatal(calls)
				}
				checkStoredTime(t, a, -1, -1)
			case "during stream", "retired stream":
				if m.DisplayText != "partial" || a.Usage.Input != 0 {
					t.Fatal(m)
				}
				checkStoredTime(t, a, 61*time.Second, time.Second)
			case "during tool":
				if calls != 1 || a.State != "completed" {
					t.Fatal(m)
				}
				checkStoredTime(t, a, time.Second, time.Second)
			}
		})
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }
