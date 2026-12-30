package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func toolRequest(model string) Request {
	r := request(model, Low)
	r.Tools = []ToolSpec{{Name: "lookup", Description: "find", Parameters: json.RawMessage(`{"type":"object"}`)}}
	return r
}

func checkWireJSON(t *testing.T, got any, want string) {
	t.Helper()
	var expected any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		raw, _ := json.Marshal(got)
		t.Fatalf("wire mismatch:\n got %s\nwant %s", raw, want)
	}
}

func TestToolRoundsReplayOnlyConfirmedTranscript(t *testing.T) {
	for _, tc := range []struct {
		model, fixture, path, tools, messages string
	}{
		{"claude-sonnet-4-6", "anthropic", "/v1/messages", `[{"name":"lookup","description":"find","input_schema":{"type":"object"}}]`, `[
			{"role":"assistant","content":"old answer"},
			{"role":"user","content":[{"type":"text","text":"new prompt"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AQI="}}]},
			{"role":"assistant","content":[{"type":"thinking","thinking":"plan","signature":"signed-fixture"},{"type":"redacted_thinking","data":"redacted-fixture"},{"type":"text","text":"checking"},{"type":"tool_use","id":"a","name":"lookup","input":{"q":1}},{"type":"tool_use","id":"b","name":"lookup","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"b","content":"unavailable","is_error":true},{"type":"tool_result","tool_use_id":"a","content":"found","is_error":false}]}
		]`},
		{"gpt-5.6-sol", "openai", "/v1/chat/completions", `[{"type":"function","function":{"name":"lookup","description":"find","parameters":{"type":"object"}}}]`, `[
			{"role":"system","content":"rules"},{"role":"assistant","content":"old answer"},
			{"role":"user","content":[{"type":"text","text":"new prompt"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AQI="}}]},
			{"role":"assistant","content":"checking","reasoning_content":"plan","tool_calls":[{"type":"function","id":"a","function":{"name":"lookup","arguments":"{\"q\":1}"}},{"type":"function","id":"b","function":{"name":"lookup","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"b","content":"unavailable"},{"role":"tool","tool_call_id":"a","content":"found"}
		]`},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			wireCalls := 0
			b := binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
				wireCalls++
				body := readWire(t, req)
				if req.URL.Path != tc.path || body["model"] != tc.model {
					t.Fatal("route changed", req.URL.Path, body["model"])
				}
				checkWireJSON(t, body["tools"], tc.tools)
				switch wireCalls {
				case 1:
					return response(200, fixture(t, tc.fixture+"-tools.sse")), nil
				case 2:
					checkWireJSON(t, body["messages"], tc.messages)
					if tc.fixture == "anthropic" {
						if body["system"] != "rules" {
							t.Fatal(body["system"])
						}
						checkWireJSON(t, body["output_config"], `{"effort":"low"}`)
					} else if body["reasoning_effort"] != "low" {
						t.Fatal(body["reasoning_effort"])
					}
					if tc.fixture == "openai" {
						return response(200, `data: {"choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}]}`+"\n\n"+done(tc.path)), nil
					}
					return response(200, fixture(t, "anthropic.sse")), nil
				default:
					t.Fatal("unexpected retry")
					return nil, nil
				}
			})), "https://relay.invalid", 1)
			r := toolRequest(tc.model)
			r.PreviousServer = "https://old.invalid"
			r.History = []Turn{{Role: "assistant", Text: "old answer"}}
			r.Instructions = "rules"
			r.Images = []Image{{"image/png", []byte{1, 2}}}
			proof := b.RequiredChange(r)
			if proof == nil || proof.Messages != 1 || proof.Images != 0 {
				t.Fatal("confirmation should count only old history")
			}
			if got := b.Send(t.Context(), r, nil, nil); got.Failure == nil || got.Failure.Kind != "confirmationRequired" || wireCalls != 0 {
				t.Fatal("unconfirmed history sent", got)
			}
			first := b.Send(t.Context(), r, proof, nil)
			wantCalls := []ToolCall{{"a", "lookup", `{"q":1}`}, {"b", "lookup", `{}`}}
			if first.State != "completed" || !first.StopForTools || first.NextContinuation == nil || !reflect.DeepEqual(first.Calls, wantCalls) ||
				first.Snapshot != (Snapshot{Text: "checking", Reasoning: "plan", Usage: Usage{Output: 4}}) {
				t.Fatal(first)
			}
			public, err := json.Marshal(first)
			if err != nil || strings.Contains(string(public), "fixture") || strings.Contains(string(public), "lookup") || strings.Contains(string(public), "Continuation") {
				t.Fatal("private tool transcript in result DTO", string(public), err)
			}
			// Results are keyed by ID, not position. No second proof or rebuilt
			// user input is needed; reusing the original request is also safe.
			r.Continuation = first.NextContinuation
			r.ToolResults = []ToolResult{{"b", "unavailable", true}, {"a", "found", false}}
			r.Effort = High
			if tc.fixture == "anthropic" {
				r.History, r.Images, r.Prompt, r.Instructions = nil, nil, "", ""
			}
			second := b.Send(t.Context(), r, nil, nil)
			if second.State != "completed" || second.Text == "" || second.StopForTools || second.NextContinuation != nil || wireCalls != 2 ||
				len(second.Attempts) != 1 || second.Attempts[0].Plan != first.Attempts[0].Plan {
				t.Fatal(second)
			}
		})
	}
}

func TestToolDeltaClosesRetryGateWithoutAuthorizing(t *testing.T) {
	for _, tc := range []struct{ model, delta string }{
		{"gpt", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a"}]}}]}`},
		{"claude", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"a","name":"lookup","input":{}}}`},
	} {
		for _, tail := range []string{"", `data: {"error":{"param":"reasoning_effort","message":"Invalid value 'low'"}}`} {
			t.Run(tc.model+"/"+fmt.Sprint(tail != ""), func(t *testing.T) {
				calls := 0
				b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
					calls++
					return response(200, "data: "+tc.delta+"\n\n"+tail), nil
				})), "https://relay.invalid", 1)
				r := toolRequest(tc.model)
				r.Effort = High // A zero-publication rejection could retry at medium.
				got := b.Send(t.Context(), r, nil, func(Snapshot) { t.Fatal("private delta published to UI") })
				if got.Failure == nil || calls != 1 || len(got.Attempts) != 1 || got.StopForTools || got.Calls != nil || got.NextContinuation != nil || got.ToolsRejected {
					t.Fatal(got, calls)
				}
			})
		}
	}
}

func TestToolBatchSeal(t *testing.T) {
	// Generate wire input independently of the engine's limits and builders.
	batch := func(args ...string) string {
		var entries []string
		for i, a := range args {
			raw, _ := json.Marshal(a)
			entries = append(entries, fmt.Sprintf(`{"index":%d,"id":"c%d","type":"function","function":{"name":"lookup","arguments":%s}}`, i, i, raw))
		}
		return `data: {"choices":[{"index":0,"delta":{"tool_calls":[` + strings.Join(entries, ",") + `]},"finish_reason":"tool_calls"}]}` + "\n\n" + done("")
	}
	valid := batch(`{"q":1}`, "")
	openBatch := strings.Replace(strings.TrimSuffix(valid, done("")), `,"finish_reason":"tool_calls"`, "", 1)
	atLimit := `{"x":"` + strings.Repeat("x", (16<<10)-8) + `"}`
	many := make([]string, 17)
	anthropic := fixture(t, "anthropic-tools.sse")
	for _, tc := range []struct {
		name, model, frames string
		wantCalls           int
	}{
		{"two calls", "gpt", valid, 2},
		{"16 calls", "gpt", batch(many[:16]...), 16},
		{"64 KiB", "gpt", batch(atLimit, atLimit, atLimit, atLimit), 4},
		{"17 calls", "gpt", batch(many...), 0},
		{"single limit", "gpt", batch("{}", atLimit+" "), 0},
		{"total limit", "gpt", batch(atLimit, atLimit, atLimit, atLimit, ""), 0},
		{"bad JSON", "gpt", batch("{}", "{"), 0},
		{"array", "gpt", batch("{}", "[]"), 0},
		{"null", "gpt", batch("{}", "null"), 0},
		{"duplicate ID", "gpt", strings.Replace(valid, `"c1"`, `"c0"`, 1), 0},
		{"missing ID", "gpt", strings.Replace(valid, `"c1"`, `""`, 1), 0},
		{"missing name", "gpt", strings.Replace(valid, `"lookup"`, `" "`, 1), 0},
		{"wrong finish", "gpt", strings.Replace(valid, `"finish_reason":"tool_calls"`, `"finish_reason":"stop"`, 1), 0},
		{"no calls", "gpt", batch(), 0},
		{"EOF after finish", "gpt", strings.TrimSuffix(valid, done("")), 0},
		{"implicit choice", "gpt", strings.Replace(valid, `"index":0,"delta"`, `"delta"`, 1), 0},
		{"nonzero choice", "gpt", strings.Replace(valid, `"index":0,"delta"`, `"index":1,"delta"`, 1), 0},
		{"bad frame", "gpt", "data: {bad}\n\n" + valid, 0},
		{"malformed choice delta", "gpt", `data: {"choices":[{"index":0,"delta":["broken"]}]}` + "\n\n" + valid, 0},
		{"malformed terminal delta", "gpt", openBatch + `data: {"choices":[{"index":0,"delta":[],"finish_reason":"tool_calls"}]}` + "\n\n" + done(""), 0},
		{"malformed assistant content", "gpt", strings.Replace(valid, `"delta":{`, `"delta":{"content":42,`, 1), 0},
		{"delta after finish", "gpt", strings.Replace(valid, done(""), `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"late"}]}}]}`+"\n\n"+done(""), 1), 0},
		{"skipped event", "gpt", ":" + strings.Repeat("a", 1<<20) + "\n\n" + valid, 0},
		{"unclosed block", "claude", strings.Replace(anthropic, `data: {"type":"content_block_stop","index":3}`, "", 1), 0},
		{"unknown message event", "claude", "data: {}\n\n" + anthropic, 0},
		{"error in terminal frame", "claude", strings.Replace(anthropic, `"type":"message_stop"`, `"type":"message_stop","error":{"message":"aborted"}`, 1), 0},
		{"invalid partial", "claude", strings.Replace(anthropic, `"partial_json":"1}"`, `"partial_json":1`, 1), 0},
		{"null signature", "claude", strings.Replace(anthropic, `"signature":"signed"`, `"signature":null`, 1), 0},
		{"invalid redacted block", "claude", strings.Replace(anthropic, `"data":"redacted-fixture"`, `"data":42`, 1), 0},
		{"missing block", "claude", strings.ReplaceAll(anthropic, `"index":3`, `"index":5`), 0},
		{"wrong stop reason", "claude", strings.Replace(anthropic, `"stop_reason":"tool_use"`, `"stop_reason":"end_turn"`, 1), 0},
		{"EOF after stop reason", "claude", strings.Replace(anthropic, `data: {"type":"message_stop"}`, "", 1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
				return response(200, tc.frames), nil
			})), "https://relay.invalid", 1)
			got := b.Send(t.Context(), toolRequest(tc.model), nil, nil)
			if got.StopForTools != (tc.wantCalls != 0) || (got.NextContinuation != nil) != got.StopForTools ||
				len(got.Calls) != tc.wantCalls || got.ToolsRejected || len(got.Attempts) != 1 ||
				(tc.wantCalls > 0 && got.State != "completed") {
				t.Fatalf("state=%s failure=%v stop=%t calls=%d", got.State, got.Failure, got.StopForTools, len(got.Calls))
			}
		})
	}
}

func TestToolContinuationNeverRetriesOrCachesARejection(t *testing.T) {
	for _, status := range []int{400, 422, 401, 405} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			b := binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Path != "/v1/messages" {
					t.Fatal(req.URL.Path)
				}
				if calls == 2 {
					return response(status, `{"error":{"message":"Model does not support tools"}}`), nil
				}
				return response(200, fixture(t, "anthropic-tools.sse")), nil
			})), "https://relay.invalid", 1)
			r := toolRequest("claude")
			first := b.Send(t.Context(), r, nil, nil)
			next := r
			next.Continuation = first.NextContinuation
			next.ToolResults = []ToolResult{{CallID: "a"}, {CallID: "b"}}
			got := b.Send(t.Context(), next, nil, nil)
			if got.ToolsRejected || got.StopForTools || got.Failure == nil || got.Failure.Status != status || len(got.Attempts) != 1 || calls != 2 {
				t.Fatal(got)
			}
			if good := b.Send(t.Context(), r, nil, nil); !good.StopForTools || calls != 3 {
				t.Fatal("continuation poisoned first-round cache", good)
			}
		})
	}
}

func TestToolCompatibility(t *testing.T) {
	var rows []struct {
		Status   int
		Detail   json.RawMessage
		Rejected bool
	}
	if err := json.Unmarshal([]byte(fixture(t, "tools-compatibility.json")), &rows); err != nil || len(rows) == 0 {
		t.Fatal(err, len(rows))
	}
	for _, model := range []string{"gpt", "claude"} {
		for i, row := range rows {
			t.Run(fmt.Sprintf("%s/%d", model, i), func(t *testing.T) {
				wire := 0
				b := binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
					wire++
					if wire == 1 {
						msg := `{"error":` + string(row.Detail) + `}`
						if row.Status == 200 {
							msg = "data: " + msg + "\n\n"
						}
						return response(row.Status, msg), nil
					}
					return response(200, done(req.URL.Path)), nil
				})), "https://relay.invalid", 1)
				r := toolRequest(model)
				r.Effort = High
				first := b.Send(t.Context(), r, nil, nil)
				if wire != 1 || len(first.Attempts) != 1 || first.Attempts[0].Plan.Applied != High || first.Failure == nil || first.ToolsRejected != row.Rejected || first.StopForTools {
					t.Fatal(wire, first)
				}
				next := b.Send(t.Context(), r, nil, nil)
				if row.Rejected {
					if wire != 1 || len(next.Attempts) != 0 || !next.ToolsRejected || next.Failure == nil {
						t.Fatal("cache miss", next)
					}
				} else if wire != 2 || len(next.Attempts) != 1 || next.State != "completed" {
					t.Fatal("spurious cache hit", next)
				}
				r.Tools = nil
				if quick := b.Send(t.Context(), r, nil, nil); quick.State != "completed" || len(quick.Attempts) != 1 || quick.Attempts[0].Plan.Applied != High || quick.Attempts[0].Plan.Tools {
					t.Fatal("quick effort changed", quick)
				}
			})
		}
	}
}

func TestToolCacheScope(t *testing.T) {
	wire := 0
	b := binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
		if req.Method == "GET" {
			return response(200, `{"data":[]}`), nil
		}
		wire++
		return response(422, `{"error":{"param":"tools","code":"unsupported_parameter"}}`), nil
	})), "https://relay.invalid", 1)
	r := toolRequest("alias")
	check := func(wantWire int) {
		t.Helper()
		if got := b.Send(t.Context(), r, nil, nil); !got.ToolsRejected || wire != wantWire {
			t.Fatal(wire, got)
		}
	}
	check(1)
	check(1)
	r.Effort = Max
	check(2)
	r.Model.Owner = "anthropic"
	check(3)
	r.Model.ID = "another"
	check(4)
	r = toolRequest("alias")
	check(4)
	if _, err := b.Models(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(5)
}

func TestToolLateRejectionAfterRefresh(t *testing.T) {
	var b *Binding
	wire := 0
	b = binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
		if req.Method == "GET" {
			return response(200, `{"data":[]}`), nil
		}
		wire++
		if wire == 1 {
			// Complete a catalog refresh while the first POST is still in flight.
			if _, err := b.Models(t.Context()); err != nil {
				t.Fatal(err)
			}
			return response(422, `{"error":{"message":"Tools not supported"}}`), nil
		}
		return response(200, done(req.URL.Path)), nil
	})), "https://relay.invalid", 1)
	r := toolRequest("gpt")
	if first := b.Send(t.Context(), r, nil, nil); !first.ToolsRejected {
		t.Fatal(first)
	}
	if next := b.Send(t.Context(), r, nil, nil); next.State != "completed" || wire != 2 {
		t.Fatal(next, wire)
	}
}

func TestToolRejectionOnFailedAuthProbe(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprint(cached), func(t *testing.T) {
			b := binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/messages" {
					return response(401, ""), nil
				}
				return response(400, `{"error":{"message":"Tools not supported"}}`), nil
			})), "https://relay.invalid", 1)
			r := toolRequest("alias")
			if cached {
				if got := b.Send(t.Context(), r, nil, nil); !got.ToolsRejected {
					t.Fatal(got)
				}
			}
			r.Model.Owner = "anthropic"
			got := b.Send(t.Context(), r, nil, nil)
			if got.ToolsRejected || got.Failure == nil || got.Failure.Status != 401 {
				t.Fatal(got)
			}
		})
	}
}

func TestToolContinuationPinsResolvedRouteAndFinishesWithoutTools(t *testing.T) {
	// The catalog refresh restores the normal Messages route. It must not
	// redirect a transcript already negotiated on Chat Completions.
	wire := 0
	b := binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
		if req.Method == "GET" {
			return response(200, `{"data":[]}`), nil
		}
		wire++
		if wire == 1 {
			if req.URL.Path != "/v1/messages" {
				t.Fatal(req.URL.Path)
			}
			return response(405, ""), nil
		}
		if req.URL.Path != "/v1/chat/completions" {
			t.Fatal(req.URL.Path)
		}
		body := readWire(t, req)
		switch wire {
		case 2, 3:
			id := fmt.Sprintf("round%d", wire-1)
			data := `data: {"choices":[{"index":0,"delta":{"reasoning":"UI only","tool_calls":[{"index":0,"id":"` + id + `","function":{"name":"look","arguments":""}}]}}]}`
			data += "\n\n" + `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"-call","function":{"name":"up"}}]},"finish_reason":"tool_calls"}]}`
			return response(200, data+"\n\n"+done("")), nil
		case 4:
			if _, hasTools := body["tools"]; hasTools || body["reasoning_effort"] != "low" {
				t.Fatal(body)
			}
			checkWireJSON(t, body["messages"], `[
				{"role":"user","content":"new prompt"},
				{"role":"assistant","tool_calls":[{"type":"function","id":"round1-call","function":{"name":"lookup","arguments":"{}"}}]},
				{"role":"tool","tool_call_id":"round1-call","content":"first"},
				{"role":"assistant","tool_calls":[{"type":"function","id":"round2-call","function":{"name":"lookup","arguments":"{}"}}]},
				{"role":"tool","tool_call_id":"round2-call","content":"second"}]`)
			return response(200, done("")), nil
		default:
			t.Fatal("unexpected retry")
			return nil, nil
		}
	})), "https://relay.invalid", 1)
	r := toolRequest("claude")
	for i, result := range []string{"first", "second"} {
		got := b.Send(t.Context(), r, nil, nil)
		id := fmt.Sprintf("round%d-call", i+1)
		if !got.StopForTools || got.Reasoning != "UI only" || len(got.Calls) != 1 || got.Calls[0].ID != id {
			t.Fatal(got)
		}
		r.Continuation, r.ToolResults = got.NextContinuation, []ToolResult{{CallID: id, Content: result}}
		if i == 0 {
			if _, err := b.Models(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.Tools, r.Effort = nil, Off
	got := b.Send(t.Context(), r, nil, nil)
	if got.State != "completed" || got.StopForTools || len(got.Attempts) != 1 || got.Attempts[0].Plan.Tools || wire != 4 {
		t.Fatal(got)
	}
}

func TestToolContinuationScopeAndResults(t *testing.T) {
	calls := 0
	e := NewEngine(trip(func(*http.Request) (*http.Response, error) {
		calls++
		return response(200, fixture(t, "openai-tools.sse")), nil
	}))
	b := binding(t, e, "https://relay.invalid", 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := toolRequest("gpt")
	first := b.Send(ctx, r, nil, nil)
	if !first.StopForTools {
		t.Fatal(first)
	}
	first.Calls[0].ID = "modified"
	r.Continuation = first.NextContinuation
	denied := func(ctx context.Context, b *Binding, kind string) {
		t.Helper()
		got := b.Send(ctx, r, nil, nil)
		if got.Failure == nil || got.Failure.Kind != kind || len(got.Attempts) != 0 || got.ToolsRejected || got.StopForTools || calls != 1 {
			t.Fatal("not denied locally", kind, got, calls)
		}
	}
	for _, ids := range [][]string{nil, {"a"}, {"a", "b", "c"}, {"a", "a"}, {"a", "x"}, {"modified", "b"}} {
		r.ToolResults = nil
		for _, id := range ids {
			r.ToolResults = append(r.ToolResults, ToolResult{CallID: id})
		}
		denied(ctx, b, "invalidRequest")
	}
	r.ToolResults = []ToolResult{{CallID: "a"}, {CallID: "b"}}
	denied(t.Context(), b, "invalidRequest")
	next := binding(t, e, "https://relay.invalid", 1)
	denied(ctx, next, "invalidRequest")
	denied(ctx, b, "connectionChanged")
	r.Continuation = nil
	denied(ctx, next, "invalidRequest")
}

func TestNoToolsWireGolden(t *testing.T) {
	for _, tc := range []struct{ model, golden string }{
		{"claude", `{"max_tokens":16384,"messages":[{"content":"old","role":"assistant"},{"content":"new prompt","role":"user"}],"model":"claude","output_config":{"effort":"low"},"stream":true,"system":"rules","thinking":{"type":"adaptive"}}`},
		{"gpt", `{"messages":[{"content":"rules","role":"system"},{"content":"old","role":"assistant"},{"content":"new prompt","role":"user"}],"model":"gpt","reasoning_effort":"low","stream":true,"stream_options":{"include_usage":true}}`},
	} {
		t.Run(tc.model, func(t *testing.T) {
			b := binding(t, NewEngine(trip(func(req *http.Request) (*http.Response, error) {
				got, err := io.ReadAll(req.Body)
				if err != nil || string(got) != tc.golden {
					t.Fatalf("%v\n got %s\nwant %s", err, got, tc.golden)
				}
				return response(200, done(req.URL.Path)), nil
			})), "https://relay.invalid", 1)
			r := request(tc.model, Low)
			r.PreviousServer, r.Instructions = "https://relay.invalid", "rules"
			r.History = []Turn{{Role: "assistant", Text: "old"}}
			for _, r.Tools = range [][]ToolSpec{nil, {}} {
				if got := b.Send(t.Context(), r, nil, nil); got.State != "completed" {
					t.Fatal(got)
				}
			}
		})
	}
}
