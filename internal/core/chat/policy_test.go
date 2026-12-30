package chat

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCompatibilityVectors(t *testing.T) {
	var rows []struct {
		Name, Model, Wire, Style  string
		Effort, Applied           Effort
		Error                     json.RawMessage
		Status, Budget, MaxTokens int
		Omitted                   bool
	}
	if err := json.Unmarshal([]byte(fixture(t, "compatibility.json")), &rows); err != nil || len(rows) != 8 {
		t.Fatal(len(rows), err)
	}
	for _, v := range rows {
		t.Run(v.Name, func(t *testing.T) {
			calls := 0
			b := binding(t, NewEngine(trip(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return response(v.Status, string(v.Error)), nil
				}
				body := readWire(t, r)
				if v.Style == "budget" && !reflect.DeepEqual(body["thinking"], map[string]any{"type": "enabled", "budget_tokens": float64(v.Budget)}) {
					t.Fatal(body)
				}
				if v.Style == "adaptive" && (!reflect.DeepEqual(body["thinking"], map[string]any{"type": "adaptive"}) || !reflect.DeepEqual(body["output_config"], map[string]any{"effort": v.Wire})) {
					t.Fatal(body)
				}
				if v.MaxTokens > 0 && body["max_tokens"] != float64(v.MaxTokens) || v.Omitted && (body["reasoning_effort"] != nil || body["thinking"] != nil || body["output_config"] != nil) || v.Wire != "" && v.Style == "" && body["reasoning_effort"] != v.Wire {
					t.Fatal(body)
				}
				return response(200, done(r.URL.Path)), nil
			})), "https://relay.invalid", 1)
			r := request(v.Model, v.Effort)
			got := b.Send(t.Context(), r, nil, nil)
			if got.State != "completed" || calls != 2 {
				t.Fatal(got, calls)
			}
			q := got.Attempts[1].Plan
			if q.Requested != v.Effort || q.Wire != v.Wire || q.Style != v.Style || q.Budget != v.Budget || q.MaxTokens != v.MaxTokens || q.Applied != v.Applied || q.Omitted != v.Omitted {
				t.Fatal(q)
			}
			cached := b.Send(t.Context(), r, nil, nil)
			if calls != 3 || cached.State != "completed" || cached.Attempts[0].Plan != q {
				t.Fatal("verified restriction not reused", cached)
			}
		})
	}
}

func TestMaximumAttemptsIncludesFirst(t *testing.T) {
	for _, tc := range []struct {
		model  string
		effort Effort
		want   []string
	}{
		{"gpt", Max, []string{"max", "xhigh", "high", "medium", "low", ""}},
		{"claude", Max, []string{"messages", "max", "xhigh", "high", "medium", ""}},
		{"gpt", Off, []string{"none", "minimal", "low", ""}},
		{"gpt", High, []string{"high", "medium", "low", ""}},
		{"gpt", Automatic, []string{""}},
	} {
		var sent []string
		b := binding(t, NewEngine(trip(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/messages") {
				sent = append(sent, "messages")
				return response(405, ""), nil
			}
			raw := readWire(t, r)
			wire, _ := raw["reasoning_effort"].(string)
			sent = append(sent, wire)
			return response(400, `{"error":{"message":"Invalid value for reasoning_effort"}}`), nil
		})), "https://relay.invalid", 1)
		got := b.Send(t.Context(), request(tc.model, tc.effort), nil, nil)
		if !reflect.DeepEqual(sent, tc.want) || len(got.Attempts) != len(sent) || got.State != "failed" || len(sent) > 6 || got.Failure.Status != 400 {
			t.Fatal(tc.model, sent, got)
		}
		q := got.Attempts[len(sent)-1].Plan
		if q.Omitted != (tc.effort != Automatic) || q.Applied != "" {
			t.Fatal(q)
		}
	}
}

func TestAnthropicBudgetsAndDefault(t *testing.T) {
	for i, eff := range []Effort{Low, Medium, High, XHigh, Max} {
		want := []int{2048, 8192, 16384, 24576, 32768}[i]
		b := binding(t, NewEngine(trip(func(r *http.Request) (*http.Response, error) {
			body := readWire(t, r)
			if body["thinking"].(map[string]any)["budget_tokens"] != float64(want) || body["max_tokens"] != float64(max(16384, want+8192)) {
				t.Fatal(body)
			}
			return response(200, done(r.URL.Path)), nil
		})), "https://relay.invalid", 1)
		got := b.Send(t.Context(), request("vendor/claude-sonnet-4-20250514", eff), nil, nil)
		if got.State != "completed" || got.Attempts[0].Plan.Applied != eff {
			t.Fatal(got)
		}
	}
	for _, eff := range []Effort{Automatic, Off, Max} {
		for _, cap := range []int{1024, 1025, 4096} {
			q := planFor(Model{ID: "claude-3-7", MaxTokens: cap}, eff, Messages, profile{}, false)
			if q.MaxTokens != cap || q.Budget >= cap || q.Budget != 0 && q.Budget < 1024 || (q.Style == "budget") != (eff == Max && cap > 1024) ||
				q.Omitted != (eff == Max && cap <= 1024) || eff == Off && q.Applied != Off {
				t.Fatal(eff, cap, q)
			}
		}
	}
}

func TestNeverDowngradeNonReasoning(t *testing.T) {
	for _, body := range []string{
		`{"error":{"param":"temperature","message":"Invalid value for temperature when using reasoning_effort"}}`,
		`{"error":{"type":"invalid_request_error","message":"Invalid value for temperature on reasoning models"}}`,
		`{"error":{"param":"max_tokens","message":"Invalid value for max_tokens"}}`,
	} {
		if got := runFrames(t, "gpt", "data: "+body, nil); got.State != "failed" || got.Failure.Kind != "providerError" {
			t.Fatal(got)
		}
	}
	for _, marker := range []string{"context_length_exceeded", "image", "billing", "insufficient_quota", "content_filter", "rate_limit", "invalid_api_key", "invalid_key"} {
		for _, code := range []int{200, 400, 422} {
			calls := 0
			b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
				calls++
				raw := `{"error":{"param":"reasoning_effort","message":"Invalid value 'high'","code":"` + marker + `"}}`
				if code == 200 {
					raw = "data: " + raw
				}
				return response(code, raw), nil
			})), "https://relay.invalid", 1)
			got := b.Send(t.Context(), request("gpt", High), nil, nil)
			if calls != 1 || got.State != "failed" {
				t.Fatal(marker, code, got)
			}
		}
	}
	for _, status := range []int{401, 403, 404, 405, 409, 413, 429, 500, 501} {
		calls := 0
		b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
			calls++
			return response(status, `{"error":{"message":"Invalid value for reasoning_effort"}}`), nil
		})), "https://relay.invalid", 1)
		got := b.Send(t.Context(), request("gpt", High), nil, nil)
		if got.State != "failed" || calls != 1 {
			t.Fatal(status, got)
		}
	}
}

func TestAnthropicStyleDoesNotPingPong(t *testing.T) {
	var styles []string
	b := binding(t, NewEngine(trip(func(r *http.Request) (*http.Response, error) {
		body := readWire(t, r)
		if v, ok := body["thinking"].(map[string]any); ok {
			style := v["type"].(string)
			styles = append(styles, style)
			msg := "thinking.type should be 'enabled'"
			if style == "enabled" {
				msg = "thinking.budget_tokens not supported"
			}
			return response(400, `{"error":{"message":"`+msg+`"}}`), nil
		}
		styles = append(styles, "default")
		return response(200, done(r.URL.Path)), nil
	})), "https://relay.invalid", 1)
	for i := 0; i < 2; i++ {
		got := b.Send(t.Context(), request("claude", Max), nil, nil)
		if got.State != "completed" || !got.Attempts[len(got.Attempts)-1].Plan.Omitted {
			t.Fatal(got)
		}
	}
	if !reflect.DeepEqual(styles, []string{"adaptive", "enabled", "default", "default"}) {
		t.Fatal(styles)
	}
}

type countedReader struct {
	io.Reader
	read int
}

func (c *countedReader) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.read += n
	return n, err
}

func TestErrorReadBudget(t *testing.T) {
	for _, declared := range []int64{-1, 1, errorLimit, errorLimit + 1} {
		raw := "Invalid value for reasoning_effort " + strings.Repeat("x", errorLimit)
		reader := &countedReader{Reader: strings.NewReader(raw)}
		calls := 0
		b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
			calls++
			v := response(400, "")
			v.Body = io.NopCloser(reader)
			v.ContentLength = declared
			return v, nil
		})), "https://relay.invalid", 1)
		got := b.Send(t.Context(), request("gpt", Max), nil, nil)
		want := errorLimit
		if declared > errorLimit {
			want = 0
		}
		if calls != 1 || got.State != "failed" || reader.read != want || strings.Contains(fmt.Sprint(got.Failure), "Invalid value") {
			t.Fatal(declared, calls, reader.read, got.State)
		}
	}
}

func TestEndpointProbeAndOriginal401(t *testing.T) {
	for _, status := range []int{401, 404, 405, 501} {
		var paths []string
		secondFails := true
		b := binding(t, NewEngine(trip(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			if strings.HasSuffix(r.URL.Path, "/messages") {
				return response(status, ""), nil
			}
			if secondFails {
				return response(502, ""), nil
			}
			return response(200, done(r.URL.Path)), nil
		})), "https://relay.invalid", 1)
		r := request("claude", Automatic)
		got := b.Send(t.Context(), r, nil, nil)
		want := 502
		if status == 401 {
			want = 401
		}
		if got.State != "failed" || got.Failure.Status != want || len(got.Attempts) != 2 || got.Attempts[1].Failure.Status != 502 {
			t.Fatal(status, got)
		}
		secondFails = false
		good := b.Send(t.Context(), r, nil, nil)
		cached := b.Send(t.Context(), r, nil, nil)
		if good.State != "completed" || cached.State != "completed" || (good.Attempts[0].Plan.Protocol == Messages) != (status == 401) ||
			len(cached.Attempts) != 1 || cached.Attempts[0].Plan.Protocol != ChatCompletions || paths[0] != "/v1/messages" || paths[1] != "/v1/chat/completions" {
			t.Fatal(status, paths, good, cached)
		}
		r.Model.ID = "claude-other"
		if other := b.Send(t.Context(), r, nil, nil); other.Attempts[0].Plan.Protocol != Messages {
			t.Fatal("cross-model cache leak")
		}
	}
	for _, partial := range []bool{false, true} {
		b := binding(t, NewEngine(trip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v1/messages" {
				return response(401, ""), nil
			}
			data := ""
			if partial {
				data = `data: {"choices":[{"delta":{"content":"partial"}}]}`
			}
			return response(200, data), nil
		})), "https://relay.invalid", 1)
		got := b.Send(t.Context(), request("claude", Automatic), nil, nil)
		if partial && (got.State != "interrupted" || got.Text != "partial") || !partial && got.Failure.Status != 401 {
			t.Fatal(got)
		}
	}
}

func TestMalformed200NeverProbes(t *testing.T) {
	for _, tc := range []struct{ media, raw string }{{"application/json", `{"error":{"code":404}}`}, {"text/event-stream", "{malformed-json"}, {"text/event-stream", "data: {bad json}\n\n"}, {"text/event-stream", ""}} {
		calls := 0
		b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
			calls++
			v := response(200, tc.raw)
			v.Header.Set("Content-Type", tc.media)
			return v, nil
		})), "https://relay.invalid", 1)
		got := b.Send(t.Context(), request("claude", Max), nil, nil)
		if got.State == "completed" || calls != 1 || len(got.Attempts) != 1 {
			t.Fatal(tc, got)
		}
	}
}

func TestCacheIsolationOnRefreshAndRebind(t *testing.T) {
	e := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" {
			return response(200, `{"data":[]}`), nil
		}
		if readWire(t, r)["reasoning_effort"] == "max" {
			return response(400, `{"error":{"message":"Unsupported parameter reasoning_effort"}}`), nil
		}
		return response(200, done("")), nil
	}))
	for _, v := range []struct {
		addr string
		rev  uint64
	}{{"https://a.invalid", 1}, {"https://a.invalid", 2}, {"https://a.invalid", 2}, {"https://b.invalid", 2}} {
		b := binding(t, e, v.addr, v.rev)
		r := request("gpt", Max)
		for _, want := range []int{2, 1, 2} {
			got := b.Send(t.Context(), r, nil, nil)
			if got.State != "completed" || len(got.Attempts) != want {
				t.Fatal(v, want, got)
			}
			if want == 1 {
				if _, err := b.Models(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestLateRejectionDoesNotRepopulateCache(t *testing.T) {
	start, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	b := binding(t, NewEngine(trip(func(r *http.Request) (*http.Response, error) {
		if r.Method == "GET" {
			return response(200, `{"data":[]}`), nil
		}
		if calls.Add(1) == 1 {
			close(start)
			<-release
			return response(400, `{"error":{"message":"Unsupported parameter reasoning_effort"}}`), nil
		}
		return response(200, done("")), nil
	})), "https://relay.invalid", 1)
	r := request("gpt", Max)
	ch := make(chan Result, 1)
	go func() { ch <- b.Send(t.Context(), r, nil, nil) }()
	<-start
	if _, err := b.Models(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(release)
	if got := <-ch; got.State != "completed" || len(got.Attempts) != 2 {
		t.Fatal(got)
	}
	if got := b.Send(t.Context(), r, nil, nil); got.Attempts[0].Plan.Wire != "max" {
		t.Fatal("stale generation poisoned cache")
	}
}
