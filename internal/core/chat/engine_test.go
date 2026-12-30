package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
)

func TestModelWindowAliases(t *testing.T) {
	for _, field := range []string{"context_length", "context_window", "max_context_length"} {
		t.Run(field, func(t *testing.T) {
			e := NewEngine(trip(func(*http.Request) (*http.Response, error) {
				return response(200, `{"data":[{"id":"a","`+field+`":12345},{"id":"b"}]}`), nil
			}))
			models, err := binding(t, e, "https://fixture.invalid", 1).Models(t.Context())
			if err != nil || len(models) != 2 || models[0].ContextWindow != 12345 || models[1].ContextWindow != 0 {
				t.Fatal(models, err)
			}
		})
	}
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func binding(t *testing.T, e *Engine, addr string, revision uint64) *Binding {
	t.Helper()
	server, err := domain.NewCPAServer(addr)
	if err != nil {
		t.Fatal(err)
	}
	key, err := domain.NewCPAClientAPIKey(fmt.Sprintf("synthetic-fixture-%d", revision))
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Bind(server, key, revision)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../testdata/chat/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func request(model string, effort Effort) Request {
	return Request{ConversationID: "conversation-a", Model: Model{ID: model}, Prompt: "new prompt", Effort: effort}
}

func done(path string) string {
	if strings.HasSuffix(path, "/messages") {
		return "data: {\"type\":\"message_stop\"}\n\n"
	}
	return "data: [DONE]\n\n"
}

func readWire(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestProtocolAndWire(t *testing.T) {
	for _, tc := range []struct {
		id, owner string
		anthropic bool
	}{
		{"alias", "cLaUdE", true}, {"alias", "AnThRoPiC", true}, {"org/ClAuDe", "", true}, {"ns/CLAUDE_42", "", true}, {"ns/claude-custom", "", true},
		{"alias", "not-anthropic", false}, {"claudette", "", false}, {"claude/other", "", false}, {"openai/alias", "", false}, {"responses", "", false},
	} {
		t.Run(tc.id+tc.owner, func(t *testing.T) {
			calls := 0
			e := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Scheme != "https" || r.URL.Host != "relay.invalid" || r.Method != "POST" || r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Cookie") != "" || r.Header.Get("Cache-Control") != "no-store" {
					t.Fatal("unsafe inference request")
				}
				body := readWire(t, r)
				if body["model"] != tc.id || body["stream"] != true {
					t.Fatal("wrong model/stream")
				}
				turns := body["messages"].([]any)
				if tc.anthropic {
					if r.URL.Path != "/proxy/v1/messages" || r.Header.Get("X-Api-Key") != "synthetic-fixture-1" || r.Header.Get("Authorization") != "" ||
						body["system"] != "rules" || body["max_tokens"] != float64(16384) || body["thinking"] != nil || len(turns) != 3 {
						t.Fatal("Anthropic envelope/auth")
					}
				} else {
					if r.URL.Path != "/proxy/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer synthetic-fixture-1" || r.Header.Get("X-Api-Key") != "" ||
						body["stream_options"].(map[string]any)["include_usage"] != true || body["reasoning_effort"] != nil || body["system"] != nil || len(turns) != 4 ||
						!reflect.DeepEqual(turns[0], map[string]any{"role": "system", "content": "rules"}) {
						t.Fatal("OpenAI envelope/auth")
					}
					turns = turns[1:]
				}
				for _, i := range []int{0, 2} {
					msg := turns[i].(map[string]any)
					parts := msg["content"].([]any)
					if msg["role"] != "user" || len(parts) != 2 || parts[0].(map[string]any)["type"] != "text" {
						t.Fatal("missing user image/text segments")
					}
					img := parts[1].(map[string]any)
					if tc.anthropic {
						if img["type"] != "image" || !reflect.DeepEqual(img["source"], map[string]any{"type": "base64", "media_type": "image/png", "data": "AQI="}) {
							t.Fatal(img)
						}
					} else if img["type"] != "image_url" || img["image_url"].(map[string]any)["url"] != "data:image/png;base64,AQI=" {
						t.Fatal(img)
					}
				}
				if !reflect.DeepEqual(turns[1], map[string]any{"role": "assistant", "content": "old answer"}) {
					t.Fatal(turns[1])
				}
				return response(200, done(r.URL.Path)), nil
			}))
			b := binding(t, e, "https://relay.invalid/proxy/v1", 1)
			r := request(tc.id, Automatic)
			r.Model.Owner = tc.owner
			r.Instructions = "rules"
			r.Images = []Image{{"image/png", []byte{1, 2}}}
			r.History = []Turn{{"user", "old prompt", r.Images}, {"assistant", "old answer", nil}}
			r.PreviousServer = b.server.Identifier()
			if got := b.Send(t.Context(), r, nil, nil); got.State != "completed" || calls != 1 {
				t.Fatal(got.State, calls)
			}
		})
	}
}

func TestCrossServerConfirmation(t *testing.T) {
	calls := 0
	e := NewEngine(trip(func(r *http.Request) (*http.Response, error) { calls++; return response(200, done(r.URL.Path)), nil }))
	for _, origin := range []string{"", "https://old.invalid"} {
		b := binding(t, e, "https://new.invalid", 1)
		r := request("gpt", Low)
		r.PreviousServer = origin
		r.History = []Turn{{"user", "old", []Image{{"image/png", []byte{1}}}}}
		c := b.RequiredChange(r)
		if c == nil || c.ConversationID != r.ConversationID || c.PreviousServer != origin || c.CurrentServer != b.server.Identifier() || c.CredentialRevision != 1 || c.Messages != 1 || c.Images != 1 {
			t.Fatal("wrong confirmation")
		}
		base := calls
		for _, mutate := range []func(*ServerChange){func(c *ServerChange) { c.ConversationID = "other" }, func(c *ServerChange) { c.PreviousServer = "other" }, func(c *ServerChange) { c.CurrentServer = "other" }, func(c *ServerChange) { c.CredentialRevision++ }} {
			v := *c
			mutate(&v)
			if got := b.Send(t.Context(), r, &v, nil); got.Failure.Kind != "confirmationRequired" || calls != base {
				t.Fatal("invalid proof used")
			}
		}
		if got := b.Send(t.Context(), r, nil, nil); got.State != "failed" || calls != base {
			t.Fatal("cross-server disclosure")
		}
		if got := b.Send(t.Context(), r, c, nil); got.State != "completed" || calls != base+1 {
			t.Fatal("valid confirmation rejected")
		}
		next := binding(t, e, b.server.Identifier(), 2)
		if got := next.Send(t.Context(), r, c, nil); got.Failure.Kind != "confirmationRequired" || calls != base+1 {
			t.Fatal("stale proof used")
		}
		if got := b.Send(t.Context(), r, c, nil); got.Failure.Kind != "connectionChanged" || len(got.Attempts) != 0 || calls != base+1 {
			t.Fatal("retired key used")
		}
	}
}

func TestConfirmationAfterHistoryPruning(t *testing.T) {
	calls := 0
	e := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
		calls++
		return response(200, done(r.URL.Path)), nil
	}))
	b := binding(t, e, "https://relay.invalid", 1)
	r := request("gpt", Low)
	r.History = []Turn{{Role: "user", Text: "first"}, {Role: "assistant", Text: "answer"}, {Role: "user", Text: "second"}}
	proof := b.RequiredChange(r)
	r.History = r.History[2:]
	if got := b.Send(t.Context(), r, proof, nil); got.State != "completed" || calls != 1 {
		t.Fatal("confirmed full transcript could not be pruned", got)
	}
	r.History[0].Images = []Image{{"image/png", []byte{1}}}
	if got := b.Send(t.Context(), r, proof, nil); got.Failure.Kind != "confirmationRequired" || calls != 1 {
		t.Fatal("unconfirmed additional image")
	}
	r.History = nil
	next := binding(t, e, b.server.Identifier(), 2)
	if got := next.Send(t.Context(), r, proof, nil); got.Failure.Kind != "confirmationRequired" || calls != 1 {
		t.Fatal("old proof accepted after complete pruning")
	}
}

func TestCatalogIsolation(t *testing.T) {
	for _, addr := range []string{"https://v1", "https://relay.invalid/proxy", "https://relay.invalid/proxy/v1"} {
		n := 0
		e := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
			n++
			path := "/proxy/v1/models"
			if addr == "https://v1" {
				path = "/v1/models"
			}
			if r.Method != "GET" || r.URL.Path != path || r.Header.Get("Authorization") != "Bearer synthetic-fixture-9" || r.Header.Get("Cookie") != "" || r.Header.Get("Cache-Control") != "no-store" || r.Header.Get("X-Api-Key") != "" {
				t.Fatal("catalog request shape")
			}
			if n == 1 {
				v := response(302, "")
				v.Header.Set("Location", "https://wrong.invalid")
				v.Header.Set("Set-Cookie", "testonly=1")
				return v, nil
			}
			return response(200, `{"data":[{"id":"z"},{"id":12},{"id":"a","owned_by":"Claude","max_output_tokens":8192},{"id":"a"}]}`), nil
		}))
		b := binding(t, e, addr, 9)
		if _, err := b.Models(t.Context()); err == nil || err.(*Failure).Kind != "redirectRefused" || n != 1 {
			t.Fatal(err, n)
		}
		models, err := b.Models(t.Context())
		if err != nil || !reflect.DeepEqual(models, []Model{{ID: "a", Owner: "Claude", MaxTokens: 8192}, {ID: "z"}}) || n != 2 {
			t.Fatal(models, err)
		}
	}
	bad := NewEngine(trip(func(*http.Request) (*http.Response, error) {
		t.Fatal("zero binding reached transport")
		return nil, nil
	}))
	if _, err := bad.Bind(domain.CPAServer{}, domain.CPAClientAPIKey{}, 1); err == nil {
		t.Fatal("invalid binding accepted")
	}
}

func TestLateCatalogNeverPublished(t *testing.T) {
	for _, rebind := range []bool{false, true} {
		start, release := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		e := NewEngine(trip(func(*http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				close(start)
				<-release
			}
			return response(200, `{"data":[{"id":"synthetic"}]}`), nil
		}))
		b := binding(t, e, "https://relay.invalid", 1)
		result := make(chan error, 1)
		go func() {
			models, err := b.Models(t.Context())
			if models != nil {
				err = errors.New("stale models returned")
			}
			result <- err
		}()
		<-start
		if rebind {
			binding(t, e, "https://relay.invalid", 2)
		} else if _, err := b.Models(t.Context()); err != nil {
			t.Fatal(err)
		}
		close(release)
		want := "superseded"
		if rebind {
			want = "connectionChanged"
		}
		var f *Failure
		if err := <-result; !errors.As(err, &f) || f.Kind != want {
			t.Fatal(err)
		}
	}
}

func TestFailuresDoNotEchoWire(t *testing.T) {
	const private = "synthetic-fixture-1"
	for _, status := range []int{0, 302, 400, 403, 429, 500} {
		calls := 0
		b := binding(t, NewEngine(trip(func(*http.Request) (*http.Response, error) {
			calls++
			if status == 0 {
				return nil, errors.New("Authorization: Bearer " + private)
			}
			v := response(status, `{"error":{"message":"private `+private+`"}}`)
			v.Header.Set("X-Api-Key", private)
			v.Header.Set("Location", "https://wrong.invalid")
			return v, nil
		})), "https://relay.invalid", 1)
		got := b.Send(context.Background(), request("gpt", High), nil, nil)
		data, _ := json.Marshal(got)
		if calls != 1 || got.State != "failed" || got.Failure.Status != status || strings.Contains(string(data)+fmt.Sprintf("%v %#v %v", b, b, got.Failure), private) || strings.Contains(string(data), "wrong.invalid") {
			t.Fatal("unsafe failure projection")
		}
	}
}
