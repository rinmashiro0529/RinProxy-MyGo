package chat

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/websearch"
)

func TestGenerationRouterFallbackSourcesStepsAndRestart(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db, err := storage.Open(ctx, root, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}

	const keyCanary = "router-search-key-canary"
	const providerDiagnostic = "raw provider diagnostic must never surface"
	inferenceBodies := make(chan string, 2)
	var clock modelClock
	var searchHosts []string
	wire := trip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.exa.ai":
			clock.advance(time.Hour)
			searchHosts = append(searchHosts, "exa")
			if got := r.Header.Get("Authorization"); got != "Bearer "+keyCanary {
				t.Errorf("wrong exa authorization header %q", got)
			}
			return response(402, `{"tag":"NO_MORE_CREDITS","error":{"message":"`+providerDiagnostic+`"}}`), nil
		case "google.serper.dev":
			searchHosts = append(searchHosts, "serper")
			if got := r.Header.Get("X-API-KEY"); got != keyCanary {
				t.Errorf("wrong serper key header %q", got)
			}
			return response(200, `{"organic":[{"title":"Fallback Doc","link":"https://docs.invalid/fallback","snippet":"safe fallback excerpt"}]}`), nil
		case "mock.invalid":
			clock.advance(7 * time.Millisecond)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			inferenceBodies <- string(body)
			return response(200, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\ndata: [DONE]\n\n"), nil
		default:
			return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
		}
	})
	vault := testVault{get: func(ns ports.Namespace, id string) ([]byte, error) {
		if ns != ports.Search || (id != "exa" && id != "serper") {
			return nil, ports.ErrNotFound
		}
		return []byte(keyCanary), nil
	}}
	tracker := websearch.NewCooldownTracker(time.Now)
	router := websearch.NewRouter(websearch.DefaultRegistry(), vault, wire, tracker, func() ([]string, error) { return []string{"mock.invalid"}, nil }, time.Now)
	o := NewOrchestrator(db, nil, NewEngine(wire), vault, wire, nil)
	o.SetWebSearchRouter(router)
	defer o.Close()
	server, err := domain.NewCPAServer("https://mock.invalid")
	if err != nil {
		t.Fatal(err)
	}
	o.credentials = connection.InferenceCredentials{Server: server, Lifetime: ctx, Epoch: "1"}
	o.engine.now = clock.now
	o.b = binding(t, o.engine, server.Identifier(), 1)
	o.selected = Model{ID: "fixture"}
	o.effort = Automatic

	_, err = db.SaveWebSearchConfig(ctx, storage.WebSearchConfig{Mode: "quick", MaxRounds: 6, SearchChain: []string{"exa", "serper"}, FetchChain: []string{"corefetch"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	version, err := db.Create(ctx, storage.Conversation{ID: "c", Title: "fixed", WebSearchEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	decision, err := o.Start(ctx, "send", Command{Scope: Scope{ConversationID: "c", Version: fmt.Sprint(version)}, Text: "latest go release"})
	if err != nil {
		t.Fatal(err)
	}
	if decision.ConfirmationID != "" {
		t.Fatal("unexpected confirmation", decision)
	}
	o.wg.Wait()

	assertMessage := func(m storage.Message) {
		t.Helper()
		if len(m.Attempts) != 1 {
			t.Fatal(m.Attempts)
		}
		checkStoredTime(t, m.Attempts[0], 7*time.Millisecond, 7*time.Millisecond)
		if m.SearchStatus != string(SearchCompleted) || len(m.SearchSources) != 1 {
			t.Fatalf("search projection: status=%q sources=%+v", m.SearchStatus, m.SearchSources)
		}
		source := m.SearchSources[0]
		if source.ID != 1 || source.Provider != "serper" || source.Title != "Fallback Doc" || source.URL != "https://docs.invalid/fallback" || source.Snippet != "safe fallback excerpt" {
			t.Fatalf("wrong stable source row: %+v", source)
		}
		if len(m.ToolSteps) != 2 {
			t.Fatalf("wrong search steps: %+v", m.ToolSteps)
		}
		first, second := m.ToolSteps[0], m.ToolSteps[1]
		if first.ID != "search-0" || first.Kind != "search" || first.Target != "latest go release" || first.Provider != "exa" || first.Reason != string(websearch.ReasonOutOfCredits) || first.SourceCount != 0 {
			t.Fatalf("wrong fallback step: %+v", first)
		}
		if second.ID != "search-1" || second.Kind != "search" || second.Target != "latest go release" || second.Provider != "serper" || second.Reason != string(websearch.ReasonCompleted) || second.SourceCount != 1 {
			t.Fatalf("wrong successful step: %+v", second)
		}
		if note := SearchNote(m.SearchStatus, m.ToolSteps); note != "Exa 额度不足，已自动改用 Serper (Google)" {
			t.Fatalf("wrong fixed search note %q", note)
		}
		view, err := json.Marshal(struct {
			Note    string             `json:"note"`
			Steps   []storage.ToolStep `json:"steps"`
			Sources []storage.Source   `json:"sources"`
		}{SearchNote(m.SearchStatus, m.ToolSteps), m.ToolSteps, m.SearchSources})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(view), providerDiagnostic) || strings.Contains(string(view), keyCanary) {
			t.Fatalf("search projection leaked provider diagnostics or key material: %s", view)
		}
	}

	_, messages, err := db.Read(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatal(messages)
	}
	assertMessage(messages[1])
	if !reflect.DeepEqual(searchHosts, []string{"exa", "serper"}) {
		t.Fatalf("provider fallback order: %v", searchHosts)
	}
	inferenceBody := <-inferenceBodies
	if !strings.Contains(inferenceBody, "Fallback Doc") || strings.Contains(inferenceBody, providerDiagnostic) || strings.Contains(inferenceBody, keyCanary) {
		t.Fatalf("wrong prompt source projection: %s", inferenceBody)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.Open(ctx, root, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, messages, err = db.Read(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatal(messages)
	}
	assertMessage(messages[1])
}

func TestSearchNoteFixedFailureTemplates(t *testing.T) {
	step := func(provider, reason string) storage.ToolStep {
		return storage.ToolStep{ID: "search-0", Kind: "search", Provider: provider, Reason: reason}
	}
	for _, tc := range []struct {
		reason websearch.Reason
		want   string
	}{
		{websearch.ReasonRateLimited, "搜索服务限流中，请稍后重试"},
		{websearch.ReasonKeyRejected, "搜索密钥无效，请在设置中重新录入"},
		{websearch.ReasonBlocked, "当前查询被搜索服务策略拒绝"},
	} {
		if got := SearchNote(string(SearchFailed), []storage.ToolStep{step("exa", string(tc.reason))}); got != tc.want {
			t.Fatalf("%s note = %q, want %q", tc.reason, got, tc.want)
		}
	}
	if got := SearchNote(string(SearchCompleted), []storage.ToolStep{step("exa", string(websearch.ReasonCompleted))}); got != "" {
		t.Fatalf("successful direct search invented note %q", got)
	}
}
