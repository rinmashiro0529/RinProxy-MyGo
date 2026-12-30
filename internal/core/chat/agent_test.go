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
	"time"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/websearch"
)

type modelRequest struct {
	Tools    []json.RawMessage
	Messages []struct {
		Role    string
		Content json.RawMessage
		CallID  string `json:"tool_call_id"`
	}
}

func decodeModel(t *testing.T, r *http.Request) modelRequest {
	t.Helper()
	var body modelRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
	}
	return body
}

func (r modelRequest) lastResults() []ToolResult {
	var results []ToolResult
	for _, m := range r.Messages {
		if m.Role == "assistant" {
			results = nil
		}
		if m.Role == "tool" {
			var text string
			_ = json.Unmarshal(m.Content, &text)
			results = append(results, ToolResult{CallID: m.CallID, Content: text})
		}
		if m.Role == "user" {
			var blocks []struct {
				Type, Content string
				ID            string `json:"tool_use_id"`
				Error         bool   `json:"is_error"`
			}
			_ = json.Unmarshal(m.Content, &blocks)
			for _, b := range blocks {
				if b.Type == "tool_result" {
					results = append(results, ToolResult{b.ID, b.Content, b.Error})
				}
			}
		}
	}
	return results
}

func toolStream(protocol Protocol, input int, calls ...ToolCall) *http.Response {
	var s strings.Builder
	if protocol == Messages {
		fmt.Fprintf(&s, "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":%d}}}\n\n", input)
		s.WriteString("data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"plan\",\"signature\":\"fixture-signature\"}}\n\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		for i, c := range calls {
			fmt.Fprintf(&s, "data: {\"type\":\"content_block_start\",\"index\":%d,\"content_block\":{\"type\":\"tool_use\",\"id\":%q,\"name\":%q,\"input\":%s}}\n\ndata: {\"type\":\"content_block_stop\",\"index\":%d}\n\n", i+1, c.ID, c.Name, c.Arguments, i+1)
		}
		s.WriteString("data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
	} else {
		var batch []map[string]any
		for i, c := range calls {
			batch = append(batch, map[string]any{"index": i, "id": c.ID, "type": "function", "function": map[string]string{"name": c.Name, "arguments": c.Arguments}})
		}
		b, _ := json.Marshal(batch)
		fmt.Fprintf(&s, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":%s},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":%d}}\n\ndata: [DONE]\n\n", b, input)
	}
	return response(200, s.String())
}

func answerStream(protocol Protocol, input int) *http.Response {
	if protocol == Messages {
		return response(200, fmt.Sprintf("data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":%d}}}\n\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"answer [1]\"}}\n\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\ndata: {\"type\":\"message_stop\"}\n\n", input))
	}
	return response(200, fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"answer [1]\"}}],\"usage\":{\"prompt_tokens\":%d}}\n\ndata: [DONE]\n\n", input))
}

const (
	fixtureURL     = "https://8.8.8.8/doc?edition=1"
	searchResponse = `{"results":[{"title":"Paper","url":"` + fixtureURL + `","text":"short <quote>"}],"costDollars":{"total":0.001}}`
	readResponse   = `{"results":[{"title":"Paper","url":"` + fixtureURL + `","text":"full <paper>"}]}`
)

func agentFixture(t *testing.T, model string, cfg storage.WebSearchConfig, wire trip) (*Orchestrator, Scope) {
	t.Helper()
	db, err := storage.Open(t.Context(), t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	vault := testVault{get: func(ns ports.Namespace, id string) ([]byte, error) {
		if ns == ports.Search && id == "exa" {
			return []byte("fixture-search-key"), nil
		}
		return nil, ports.ErrNotFound
	}}
	o := NewOrchestrator(db, nil, NewEngine(wire), vault, wire, nil)
	t.Cleanup(o.Close)
	o.SetWebSearchRouter(websearch.NewRouter(nil, vault, wire, nil, nil, nil))
	server, err := domain.NewCPAServer("https://mock.invalid")
	if err != nil {
		t.Fatal(err)
	}
	o.credentials = connection.InferenceCredentials{Server: server, Lifetime: t.Context(), Epoch: "1"}
	o.b = binding(t, o.engine, server.Identifier(), 1)
	o.selected, o.effort = Model{ID: model}, Automatic
	cfg.Mode, cfg.SearchChain = "agent", []string{"exa"}
	if cfg.MaxRounds == 0 {
		cfg.MaxRounds = 6
	}
	if _, err := db.SaveWebSearchConfig(t.Context(), cfg, 0); err != nil {
		t.Fatal(err)
	}
	v, err := db.Create(t.Context(), storage.Conversation{ID: "c", Title: "fixed", WebSearchEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return o, Scope{"c", fmt.Sprint(v)}
}

func agentSend(t *testing.T, o *Orchestrator, scope Scope, text string) storage.Message {
	t.Helper()
	if _, err := o.Start(t.Context(), "send", Command{Scope: scope, Text: text}); err != nil {
		t.Fatal(err)
	}
	o.wg.Wait()
	_, rows, err := o.store.Read(t.Context(), scope.ConversationID)
	if err != nil || len(rows) < 2 {
		t.Fatal(rows, err)
	}
	return rows[len(rows)-1]
}

func TestAgentTranslationDoesNotPresearch(t *testing.T) {
	var external atomic.Int32
	o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "mock.invalid" {
			external.Add(1)
			return nil, fmt.Errorf("unexpected provider")
		}
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"tools"`) || !strings.Contains(string(raw), "web_fetch") {
			t.Error("first inference must offer tools")
		}
		return response(200, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"译文\"}}]}\n\ndata: [DONE]\n\n"), nil
	})
	m := agentSend(t, o, scope, "/translate confidential material")
	if m.DisplayText != "译文" || len(m.ToolSteps) != 0 || external.Load() != 0 {
		t.Fatalf("translation: %+v, external=%d", m, external.Load())
	}
}

func TestAgentLocalSkillRefusesModelInitiatedDisclosure(t *testing.T) {
	var rounds []modelRequest
	var external atomic.Int32
	o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "mock.invalid" {
			external.Add(1)
			return nil, fmt.Errorf("unexpected provider")
		}
		rounds = append(rounds, decodeModel(t, r))
		if len(rounds) == 1 {
			return toolStream(ChatCompletions, 50, ToolCall{"s", "web_search", `{"query":"private draft"}`}), nil
		}
		return answerStream(ChatCompletions, 90), nil
	})
	m := agentSend(t, o, scope, "/polish private draft")
	if external.Load() != 0 || len(rounds) != 2 || len(rounds[1].Tools) != 0 || m.State != "completed" || len(m.ToolSteps) != 1 || m.ToolSteps[0].Reason != "blocked" || m.ToolSteps[0].Target != "" {
		t.Fatal("skill disclosure", m, external.Load())
	}
}

func TestCompletedToolRoundDoesNotGrantContinuation(t *testing.T) {
	var n atomic.Int32
	o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/search" {
			return response(200, searchResponse), nil
		}
		if n.Add(1) == 1 {
			return toolStream(ChatCompletions, 300, ToolCall{"s", "web_search", `{"query":"paper"}`}), nil
		}
		return response(401, `{}`), nil
	})
	m := agentSend(t, o, scope, "look up paper")
	c, _, err := o.store.Read(t.Context(), "c")
	if err != nil || len(m.Attempts) != 2 || m.Attempts[0].State != "completed" || m.FailureKind != "unauthorized" {
		t.Fatal(m, err)
	}
	if _, err = o.Start(t.Context(), "continue", Command{Scope: Scope{"c", fmt.Sprint(c.Version)}, MessageID: m.ID}); err != ErrInput || n.Load() != 2 {
		t.Fatal("unexpected continuation", err, n.Load())
	}
}

func TestAgentSearchReadAndCite(t *testing.T) {
	for _, model := range []string{"fixture", "claude-sonnet-4-6"} {
		t.Run(model, func(t *testing.T) {
			p := protocol(Model{ID: model})
			var rounds []modelRequest
			var search, fetch atomic.Int32
			o, scope := agentFixture(t, model, storage.WebSearchConfig{FetchChain: []string{"exa"}}, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/search":
					search.Add(1)
					return response(200, searchResponse), nil
				case "/contents":
					fetch.Add(1)
					var args struct{ IDs []string }
					if err := json.NewDecoder(r.Body).Decode(&args); err != nil || !reflect.DeepEqual(args.IDs, []string{fixtureURL}) {
						t.Error("fetch destination", args, err)
					}
					return response(200, readResponse), nil
				}
				rounds = append(rounds, decodeModel(t, r))
				switch len(rounds) {
				case 1:
					return toolStream(p, 600, ToolCall{"s1", "web_search", `{"query":"paper"}`}, ToolCall{"s2", "web_search", `{"query":" paper ","recency":"any"}`}), nil
				case 2:
					return toolStream(p, 750, ToolCall{"f1", "web_fetch", `{"sourceId":1}`}), nil
				default:
					return answerStream(p, 900), nil
				}
			})
			m := agentSend(t, o, scope, "find and read the paper")
			if len(rounds) != 3 || search.Load() != 1 || fetch.Load() != 1 || m.State != "completed" || m.DisplayText != "answer [1]" || len(m.SearchSources) != 1 || !m.SearchSources[0].Fetched || m.SearchSources[0].ID != 1 || m.SearchSources[0].Snippet != "full <paper>" {
				t.Fatal("rounds/HTTP/sources", len(rounds), search.Load(), fetch.Load(), m)
			}
			got := rounds[1].lastResults()
			if len(got) != 2 || got[0].CallID != "s1" || got[1].CallID != "s2" || got[0].Content != got[1].Content || !strings.Contains(got[0].Content, `<web_source id="1" title="Paper"`) || !strings.Contains(got[0].Content, "short &lt;quote&gt;") {
				t.Fatal(got)
			}
			got = rounds[2].lastResults()
			if len(got) != 1 || got[0].CallID != "f1" || !strings.Contains(got[0].Content, "full &lt;paper&gt;") {
				t.Fatal(got)
			}
			if p == Messages {
				b, _ := json.Marshal(rounds[2].Messages)
				if !strings.Contains(string(b), `"signature":"fixture-signature"`) || strings.Contains(m.Reasoning, "fixture-signature") {
					t.Fatal("signed thinking lost or exposed")
				}
			}
			if len(m.ToolSteps) != 3 || m.ToolSteps[2].Target != "8.8.8.8" || len(m.Attempts) != 3 || Counts(m.Attempts, storage.Usage{}).Input != "2250" || m.LastInputTokens != "900" {
				t.Fatal("ledger", m.Progress)
			}
			var billed int64
			for _, s := range m.ToolSteps {
				if s.CostMicros != nil {
					billed += *s.CostMicros
				}
			}
			if billed != 1000 {
				t.Fatal("duplicate search billed", billed)
			}
			for _, a := range m.Attempts {
				if a.State != "completed" {
					t.Fatal("failed tool round", a)
				}
			}
		})
	}
}

func TestAgentDeclaredURLsLimitsAndInvalidArguments(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint("fetch=", enabled), func(t *testing.T) {
			var cfg storage.WebSearchConfig
			cfg.MaxRounds = 1
			if enabled {
				cfg.FetchChain = []string{"exa"}
			}
			var requests []modelRequest
			var external atomic.Int32
			o, scope := agentFixture(t, "fixture", cfg, func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "mock.invalid" {
					external.Add(1)
					return response(200, readResponse), nil
				}
				requests = append(requests, decodeModel(t, r))
				if len(requests) == 1 {
					return toolStream(ChatCompletions, 600, ToolCall{"ok", "web_fetch", `{"sourceId":1}`}, ToolCall{"oob", "web_fetch", `{"sourceId":6}`}, ToolCall{"missing", "web_search", `{}`}, ToolCall{"enum", "web_search", `{"query":"q","recency":"now"}`}), nil
				}
				return answerStream(ChatCompletions, 900), nil
			})
			m := agentSend(t, o, scope, "see http://127.0.0.1/ "+fixtureURL+" "+fixtureURL+"#part https://a.example https://b.example https://c.example https://d.example https://e.example")
			if len(requests) != 2 || len(requests[1].Tools) != 0 || len(m.SearchSources) != 5 || m.SearchSources[0].URL != fixtureURL || m.SearchSources[0].Fetched != enabled || m.SearchSources[4].ID != 5 || m.SearchSources[4].URL != "https://d.example" {
				t.Fatal(len(requests), m)
			}
			var prompt string
			msgs := requests[0].Messages
			_ = json.Unmarshal(msgs[len(msgs)-1].Content, &prompt)
			if !strings.Contains(prompt, `<web_source id="1" title="8.8.8.8"`) {
				t.Fatal("missing candidate IDs", prompt)
			}
			results := requests[1].lastResults()
			if len(results) != 4 || external.Load() > 1 || enabled && external.Load() != 1 || !enabled && (external.Load() != 0 || results[0].Content != "未启用网页阅读服务") {
				t.Fatal("unauthorized network call", external.Load(), results)
			}
			for _, result := range results[1:] {
				if !strings.Contains(result.Content, "无效") {
					t.Fatal(result)
				}
			}
			if Counts(m.Attempts, storage.Usage{}).Input != "1500" || m.LastInputTokens != "900" {
				t.Fatal("last-round vs aggregate input", m.Progress)
			}
		})
	}
}

func TestAgentRejectsMalformedOrUnknownBatchBeforeHTTP(t *testing.T) {
	for _, call := range []ToolCall{{"unknown", "other", `{}`}, {"invalid", "web_search", `{`}} {
		t.Run(call.ID, func(t *testing.T) {
			var n atomic.Int32
			o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
				n.Add(1)
				return toolStream(ChatCompletions, 10, call), nil
			})
			m := agentSend(t, o, scope, "search")
			if n.Load() != 1 || m.State != "failed" || m.FailureKind != "invalidToolBatch" || len(m.ToolSteps) != 0 {
				t.Fatal(n.Load(), m)
			}
		})
	}
}

func TestAgentToolsUnsupportedQuickFallback(t *testing.T) {
	var clock modelClock
	var search atomic.Int32
	var req []modelRequest
	o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/search" {
			search.Add(1)
			clock.advance(time.Hour)
			return response(200, searchResponse), nil
		}
		req = append(req, decodeModel(t, r))
		clock.advance(time.Duration(len(req)) * time.Second)
		if len(req) == 1 {
			return response(400, `{"error":{"message":"Model does not support tools"}}`), nil
		}
		return answerStream(ChatCompletions, 900), nil
	})
	o.b.now = clock.now
	m := agentSend(t, o, scope, "look up the paper")
	if search.Load() != 1 || len(req) != 2 || len(req[1].Tools) != 0 || !strings.Contains(string(req[1].Messages[len(req[1].Messages)-1].Content), "Paper") || len(m.Attempts) != 2 || m.Attempts[0].State != "failed" || m.Attempts[1].State != "completed" || SearchNote(m.SearchStatus, m.ToolSteps) != "当前模型不支持智能工具调用，已自动退回快速联网" {
		t.Fatal(req, search.Load(), m)
	}
	checkStoredTime(t, m.Attempts[0], time.Second, -1)
	checkStoredTime(t, m.Attempts[1], 2*time.Second, 2*time.Second)
}

func TestAgentSixteenProviderRequestsReserveFinalRound(t *testing.T) {
	var search atomic.Int32
	var rounds []modelRequest
	o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/search" {
			search.Add(1)
			return response(200, `{"results":[]}`), nil
		}
		rounds = append(rounds, decodeModel(t, r))
		if len(rounds) == 1 {
			var calls []ToolCall
			for i := range 16 {
				calls = append(calls, ToolCall{fmt.Sprint(i), "web_search", fmt.Sprintf(`{"query":"q%d"}`, i)})
			}
			return toolStream(ChatCompletions, 20, calls...), nil
		}
		return answerStream(ChatCompletions, 40), nil
	})
	m := agentSend(t, o, scope, "search")
	if search.Load() != 16 || len(rounds) != 2 || len(rounds[1].Tools) != 0 || len(rounds[1].lastResults()) != 16 || m.State != "completed" || len(m.ToolSteps) != 16 {
		t.Fatal(search.Load(), len(rounds), m)
	}
}

func TestAgentParallelCompletionDoesNotAllocateIDsOutOfOrder(t *testing.T) {
	type flight struct {
		query   string
		release chan struct{}
	}
	arrivals := make(chan flight, 3)
	var rounds []modelRequest
	o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{MaxRounds: 1}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/search" {
			var args struct{ Query string }
			if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
				return nil, err
			}
			f := flight{args.Query, make(chan struct{})}
			arrivals <- f
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-f.release:
			}
			return response(200, fmt.Sprintf(`{"results":[{"title":%q,"url":"https://docs.example/%s","text":"excerpt"}]}`, args.Query, args.Query)), nil
		}
		rounds = append(rounds, decodeModel(t, r))
		if len(rounds) == 1 {
			return toolStream(ChatCompletions, 10, ToolCall{"a", "web_search", `{"query":"first"}`}, ToolCall{"b", "web_search", `{"query":"second"}`}, ToolCall{"c", "web_search", `{"query":"third"}`}), nil
		}
		return answerStream(ChatCompletions, 20), nil
	})
	if _, err := o.Start(t.Context(), "send", Command{Scope: scope, Text: "find three reports"}); err != nil {
		t.Fatal(err)
	}
	next := func() flight {
		select {
		case f := <-arrivals:
			return f
		case <-time.After(2 * time.Second):
			t.Fatal("provider not dispatched")
			return flight{}
		}
	}
	a, b := next(), next()
	if a.query == "second" {
		a, b = b, a
	}
	if a.query != "first" || b.query != "second" {
		t.Fatal(a.query, b.query)
	}
	select {
	case <-arrivals:
		t.Fatal("more than two concurrent tools")
	case <-time.After(20 * time.Millisecond):
	}
	close(b.release)
	c := next()
	if c.query != "third" {
		t.Fatal(c)
	}
	_, rows, err := o.store.Read(t.Context(), "c")
	if err != nil || len(rows) != 2 || len(rows[1].ToolSteps) != 1 || rows[1].ToolSteps[0].Target != "second" || len(rows[1].SearchSources) != 0 {
		t.Fatal("completion not checkpointed independently of ID allocation", rows, err)
	}
	close(c.release)
	close(a.release)
	o.wg.Wait()
	_, rows, err = o.store.Read(t.Context(), "c")
	if err != nil || len(rounds) != 2 || len(rows[1].SearchSources) != 3 {
		t.Fatal(rounds, rows, err)
	}
	got := rounds[1].lastResults()
	if len(got) != 3 {
		t.Fatal(got)
	}
	for i, q := range []string{"first", "second", "third"} {
		source := rows[1].SearchSources[i]
		if source.ID != i+1 || source.Title != q || !strings.Contains(got[i].Content, fmt.Sprintf(`<web_source id="%d" title="%s"`, i+1, q)) {
			t.Fatal(got, source)
		}
	}
}

func TestAgentBoundedToolContentAndDiskExcerpt(t *testing.T) {
	for _, window := range []int{0, 12000} {
		t.Run(fmt.Sprint("window=", window), func(t *testing.T) {
			var req []modelRequest
			const bodyTail = "FULL_BODY_TAIL"
			o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{FetchChain: []string{"exa"}}, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/contents" {
					return response(200, `{"results":[{"title":"doc","url":"`+fixtureURL+`","text":"`+strings.Repeat("界", 7980)+bodyTail+`"}]}`), nil
				}
				req = append(req, decodeModel(t, r))
				if len(req) == 1 {
					var calls []ToolCall
					for i := range 5 {
						calls = append(calls, ToolCall{fmt.Sprint(i), "web_fetch", fmt.Sprintf(`{"sourceId":1,"focus":"part%d"}`, i)})
					}
					return toolStream(ChatCompletions, 600, calls...), nil
				}
				return answerStream(ChatCompletions, 900), nil
			})
			o.selected.ContextWindow = window
			m := agentSend(t, o, scope, "read "+fixtureURL)
			if len(req) != 2 || len(req[1].Tools) != 0 || len(m.ToolSteps) != 5 || len(m.SearchSources) != 1 {
				t.Fatal("budget/forced final", len(req), m.Progress)
			}
			var size int
			var notice bool
			for _, r := range req[1].lastResults() {
				size += utf8.RuneCountInString(r.Content)
				notice = notice || r.Content == "已达工具内容回填上限，请基于已有来源作答"
			}
			raw, _ := json.Marshal(m)
			if !notice || size > 36000 || strings.Contains(string(raw), bodyTail) || utf8.RuneCountInString(m.SearchSources[0].Snippet) != 1200 {
				t.Fatal("budget or unbounded fetch persisted", size, notice)
			}
		})
	}
}

func TestAgentContinuationAndVersionSwitch(t *testing.T) {
	var clock modelClock
	var requests []modelRequest
	var external atomic.Int32
	o, scope := agentFixture(t, "fixture", storage.WebSearchConfig{}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/search" {
			external.Add(1)
			clock.advance(time.Hour)
			return response(200, searchResponse), nil
		}
		requests = append(requests, decodeModel(t, r))
		clock.advance(time.Duration(len(requests)) * time.Second)
		switch len(requests) {
		case 1:
			return toolStream(ChatCompletions, 600, ToolCall{"s", "web_search", `{"query":"paper"}`}), nil
		case 2:
			return response(200, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}],\"usage\":{\"prompt_tokens\":900}}\n\n"), nil
		case 3:
			return answerStream(ChatCompletions, 1100), nil
		default:
			return answerStream(ChatCompletions, 300), nil
		}
	})
	o.b.now = clock.now
	m := agentSend(t, o, scope, "find paper")
	if m.State != "interrupted" || m.LastInputTokens != "900" || len(m.ToolSteps) != 1 || len(m.Attempts) != 2 {
		t.Fatal(m)
	}
	checkStoredTime(t, m.Attempts[0], time.Second, time.Second)
	checkStoredTime(t, m.Attempts[1], 2*time.Second, 2*time.Second)
	read := func() (storage.Conversation, storage.Message) {
		c, rows, err := o.store.Read(t.Context(), "c")
		if err != nil || len(rows) != 2 {
			t.Fatal(c, rows, err)
		}
		return c, rows[1]
	}
	cmd := func(mode string) {
		c, row := read()
		d, err := o.Start(t.Context(), mode, Command{Scope: Scope{"c", fmt.Sprint(c.Version)}, MessageID: row.ID})
		if err != nil {
			t.Fatal(err)
		}
		if d.ConfirmationID != "" {
			if _, err = o.Confirm(t.Context(), "c", d.ConfirmationID); err != nil {
				t.Fatal(err)
			}
		}
		o.wg.Wait()
	}
	cmd("continue")
	_, v1 := read()
	if len(requests) != 3 || len(requests[2].Tools) != 0 || !strings.Contains(string(requests[2].Messages[len(requests[2].Messages)-1].Content), "short") || !reflect.DeepEqual(v1.ToolSteps, m.ToolSteps) || !reflect.DeepEqual(v1.SearchSources, m.SearchSources) || v1.LastInputTokens != "1100" || len(v1.Attempts) != 3 {
		t.Fatal("continuation", v1, requests)
	}
	if !reflect.DeepEqual(v1.Attempts[:2], m.Attempts) {
		t.Fatal("continuation changed settled attempts", v1.Attempts)
	}
	checkStoredTime(t, v1.Attempts[2], 3*time.Second, 3*time.Second)
	cmd("regenerate")
	c, v2 := read()
	if v2.ID == m.ID || len(v2.ToolSteps) != 0 || len(v2.Attempts) != 1 || len(v2.SearchSources) != 0 || v2.LastInputTokens != "300" || external.Load() != 1 {
		t.Fatal("regeneration", v2)
	}
	checkStoredTime(t, v2.Attempts[0], 4*time.Second, 4*time.Second)
	if _, err := o.SelectReplyVersion(t.Context(), "c", c.Version, v1.ID); err != nil {
		t.Fatal(err)
	}
	_, restored := read()
	if restored.ID != v1.ID || !reflect.DeepEqual(restored.Progress, v1.Progress) || !reflect.DeepEqual(restored.SearchSources, v1.SearchSources) {
		t.Fatal("restored", restored, v1)
	}
}
