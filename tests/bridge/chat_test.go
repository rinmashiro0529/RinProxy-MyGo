package bridge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/websearch"
	"cpa-quota-mygo/internal/platform/input"
	"github.com/egoist/mygo"
	_ "modernc.org/sqlite"
)

const (
	keyA       = "only-a-synthetic-inference-alpha"
	keyB       = "only-a-synthetic-inference-bravo"
	managerKey = "only-a-synthetic-management-value"
)

type chatIO struct {
	multi      atomic.Bool
	rejectOnce atomic.Bool
	calls      atomic.Int64
	streams    chan chatStream
	search     chan chan struct{}
}
type searchVault struct{ absent }

func (searchVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	if ns == ports.Search && id == "tavily" {
		return []byte("synthetic-search-fixture"), nil
	}
	return nil, ports.ErrNotFound
}

type chatStream struct {
	ctx        context.Context
	host, body string
	output     *io.PipeWriter
	secondKey  bool
}

func (h *chatIO) Do(r *http.Request, _ domain.Layer) (ports.HTTPResponse, error) {
	if r.Header.Get("Authorization") != "Bearer "+managerKey {
		return ports.HTTPResponse{}, errors.New("wrong management binding")
	}
	data := "[]"
	if strings.HasSuffix(r.URL.Path, "/api-keys") {
		keys := []string{keyA}
		if h.multi.Load() {
			keys = append(keys, keyB)
		}
		b, _ := json.Marshal(keys)
		data = string(b)
	}
	return ports.HTTPResponse{StatusCode: 200, Body: []byte(data)}, nil
}
func (h *chatIO) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.tavily.com" {
		release := make(chan struct{})
		h.search <- release
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return nil, errors.New("synthetic provider unavailable")
	}
	h.calls.Add(1)
	if !strings.HasSuffix(r.URL.Host, ".invalid") {
		return nil, errors.New("unapproved fixture destination")
	}
	if k := r.Header.Get("Authorization"); k != "Bearer "+keyA && k != "Bearer "+keyB {
		return nil, errors.New("wrong inference binding")
	}
	if strings.HasSuffix(r.URL.Path, "/models") {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"fixture"}]}`))}, nil
	}
	b, _ := io.ReadAll(r.Body)
	if h.rejectOnce.Swap(false) {
		return &http.Response{StatusCode: 422, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"unsupported reasoning_effort"}}`))}, nil
	}
	p, w := io.Pipe()
	h.streams <- chatStream{r.Context(), r.URL.Host, string(b), w, r.Header.Get("Authorization") == "Bearer "+keyB}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: p}, nil
}
func (p chatStream) chunk(t *testing.T, text string, tokens int) {
	t.Helper()
	b, _ := json.Marshal(text)
	_, e := fmt.Fprintf(p.output, "data: {\"choices\":[{\"delta\":{\"content\":%s}}],\"usage\":{\"total_tokens\":%d}}\n\n", b, tokens)
	if e != nil {
		t.Fatal(e)
	}
}
func (p chatStream) end(t *testing.T) {
	t.Helper()
	if _, e := io.WriteString(p.output, "data: [DONE]\n\n"); e != nil {
		t.Fatal(e)
	}
	p.output.Close()
}

type chatHarness struct {
	s      bridge.ChatService
	ctx    context.Context
	m      *connection.Manager
	o      *chat.Orchestrator
	db     *storage.ChatStore
	io     *chatIO
	ticks  chan time.Time
	closed bool
}

func newChat(t *testing.T, dir string) *chatHarness {
	t.Helper()
	db, e := storage.Open(t.Context(), dir, storage.Options{})
	if e != nil {
		t.Fatal(e)
	}
	wire := &chatIO{streams: make(chan chatStream, 16), search: make(chan chan struct{}, 1)}
	m := connection.New(absent{}, &ramPrefs{}, wire, ports.SystemClock{})
	ticks := make(chan time.Time, 1)
	o := chat.NewOrchestrator(db, m, chat.NewEngine(wire), searchVault{}, wire, func(d time.Duration) (<-chan time.Time, func()) {
		if d != 2*time.Second {
			t.Errorf("checkpoint cadence: %v", d)
		}
		return ticks, func() {}
	})
	p := new(atomic.Pointer[mygo.Page])
	p.Store(new(mygo.Page))
	h := &chatHarness{s: bridge.NewChatService(app.NewChatWorkspace(db, o), p, func() uintptr { return 7 }), ctx: capCaller{t.Context(), p.Load()}, m: m, o: o, db: db, io: wire, ticks: ticks}
	t.Cleanup(func() { h.close() })
	return h
}
func (h *chatHarness) close() {
	if !h.closed {
		h.o.Close()
		h.db.Close()
		h.closed = true
	}
}
func (h *chatHarness) connect(t *testing.T, address string, multi bool) chat.KeyChoices {
	t.Helper()
	old, _ := h.m.Watch()
	s, _ := domain.NewCPAServer("https://" + address + ".invalid")
	_, e := h.m.Connect(s, []byte(managerKey), false)
	if e != nil {
		t.Fatal(e)
	}
	for {
		v, ch := h.m.Watch()
		if v.State == "connected" && v.Epoch != old.Epoch {
			break
		}
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("no accepted session", v)
		}
	}
	h.io.multi.Store(multi)
	k, e := h.s.DiscoverInferenceKeys(h.ctx)
	if e != nil {
		t.Fatal(e)
	}
	if multi {
		if k.Selected || len(k.Options) != 2 {
			t.Fatal("multi selected")
		}
		e = h.s.SelectInferenceKey(h.ctx, k.Options[0].OptionID)
	} else if !k.Selected || len(k.Options) != 0 {
		t.Fatal("sole candidate not selected")
	}
	if e != nil {
		t.Fatal(e)
	}
	h.models(t)
	return k
}
func (h *chatHarness) models(t *testing.T) {
	t.Helper()
	ms, e := h.s.RefreshModels(h.ctx)
	if e != nil || len(ms) != 1 {
		t.Fatal(ms, e)
	}
	if e = h.s.SelectModel(h.ctx, "fixture", "automatic"); e != nil {
		t.Fatal(e)
	}
}
func (h *chatHarness) create(t *testing.T, placeholder, search bool) app.ChatSummary {
	t.Helper()
	s, e := h.s.CreateConversation(h.ctx, search, "")
	if e != nil {
		t.Fatal(e)
	}
	if !placeholder {
		s.Version, e = h.s.Rename(h.ctx, scope(s), "fixed")
		if e != nil {
			t.Fatal(e)
		}
	}
	return s
}
func scope(s app.ChatSummary) chat.Scope { return chat.Scope{ConversationID: s.ID, Version: s.Version} }
func (h *chatHarness) send(t *testing.T, s app.ChatSummary, text string) chat.Decision {
	t.Helper()
	d, e := h.s.Send(h.ctx, chat.Command{Scope: scope(s), Text: text})
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func (h *chatHarness) next(t *testing.T) chatStream {
	t.Helper()
	select {
	case p := <-h.io.streams:
		return p
	case <-time.After(3 * time.Second):
		t.Fatal("missing inference request")
	}
	return chatStream{}
}
func (h *chatHarness) read(t *testing.T, id string) app.ChatConversation {
	t.Helper()
	v, e := h.s.ReadConversation(h.ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func (h *chatHarness) wait(t *testing.T, id string, pred func(app.ChatConversation, chat.ChatEvent) bool) app.ChatConversation {
	t.Helper()
	end := time.After(3 * time.Second)
	for {
		v, a, b := h.o.Watch()
		c := h.read(t, id)
		if pred(c, v) {
			return c
		}
		select {
		case <-a:
		case <-b:
		case <-end:
			t.Fatalf("state timeout: %#v", c.Summary)
		}
	}
}
func (h *chatHarness) idle(t *testing.T, id string) app.ChatConversation {
	return h.wait(t, id, func(c app.ChatConversation, v chat.ChatEvent) bool {
		return len(v.Payload) == 0 && len(c.Messages) > 0 && c.Summary.LastState != "streaming"
	})
}
func noKeys(t *testing.T, v any) {
	t.Helper()
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{keyA, keyB, managerKey} {
		if strings.Contains(string(raw), k) {
			t.Fatal("credential in IPC")
		}
	}
}

func TestChatCrossServerRestartAndKeyChange(t *testing.T) {
	root := t.TempDir()
	h := newChat(t, root)
	h.connect(t, "a", false)
	s := h.create(t, false, false)
	d := h.send(t, s, "/translate message")
	p := h.next(t)
	p.chunk(t, "reply", 7)
	p.end(t)
	c := h.idle(t, s.ID)
	if c.Messages[0].Text != "/translate message" || c.Messages[0].ExpandedPrompt == c.Messages[0].Text || c.Messages[1].Usage.Total != "7" {
		t.Fatal("skill/usage projection")
	}
	k := h.connect(t, "b", true)
	noKeys(t, k)
	count := h.io.calls.Load()
	d = h.send(t, c.Summary, "another")
	if d.OperationID != "" || d.ConfirmationID == "" || d.Messages != 2 || d.PreviousServer != "https://a.invalid" || d.CurrentServer != "https://b.invalid" {
		t.Fatal(d)
	}
	if e := h.s.SelectInferenceKey(h.ctx, k.Options[1].OptionID); e != nil {
		t.Fatal(e)
	}
	if _, e := h.s.Confirm(h.ctx, s.ID, d.ConfirmationID); !errors.Is(e, chat.ErrConfirmation) {
		t.Fatal(e)
	}
	if h.io.calls.Load() != count || !reflect.DeepEqual(c, h.read(t, s.ID)) {
		t.Fatal("stale confirmation performed work")
	}
	h.models(t)
	d = h.send(t, c.Summary, "another")
	if _, e := h.s.Confirm(h.ctx, "other", d.ConfirmationID); !errors.Is(e, chat.ErrConfirmation) {
		t.Fatal(e)
	}
	if _, e := h.s.Confirm(h.ctx, s.ID, d.ConfirmationID); e != nil {
		t.Fatal(e)
	}
	p = h.next(t)
	if p.host != "b.invalid" || !p.secondKey {
		t.Fatal(p.host)
	}
	p.chunk(t, "b reply", 1)
	p.end(t)
	c = h.idle(t, s.ID)
	if c.Summary.Server != "https://b.invalid" {
		t.Fatal("destination not persisted")
	}
	h.close()
	h = newChat(t, root)
	h.connect(t, "a", false)
	count = h.io.calls.Load()
	c = h.read(t, s.ID)
	d = h.send(t, c.Summary, "back to A")
	if d.PreviousServer != "https://b.invalid" || d.CurrentServer != "https://a.invalid" || d.Messages != 4 || d.ConfirmationID == "" || h.io.calls.Load() != count || !reflect.DeepEqual(c, h.read(t, s.ID)) {
		t.Fatal("restart bypassed proof", d)
	}
	noKeys(t, c)
	noKeys(t, d)
}

func TestChatCheckpointStopAndContinuation(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)
	s := h.create(t, false, false)
	base := "0123456789abcdef"
	d := h.send(t, s, "question")
	p := h.next(t)
	p.chunk(t, base, 5)
	if _, e := h.s.Send(h.ctx, chat.Command{Scope: scope(s), Text: "racing"}); !errors.Is(e, chat.ErrBusy) {
		t.Fatal(e)
	}
	c := h.wait(t, s.ID, func(c app.ChatConversation, v chat.ChatEvent) bool {
		return len(v.Payload) == 1 && v.Payload[0].Text == base
	})
	old := c.Summary.Version
	h.ticks <- time.Now()
	c = h.wait(t, s.ID, func(c app.ChatConversation, _ chat.ChatEvent) bool {
		return c.Summary.Version != old && c.Messages[1].Text == base
	})
	old = c.Summary.Version
	h.ticks <- time.Now()
	h.wait(t, s.ID, func(c app.ChatConversation, _ chat.ChatEvent) bool { return c.Summary.Version != old })
	h.s.StopGeneration(h.ctx, d.Epoch, d.OperationID)
	c = h.idle(t, s.ID)
	if c.Messages[1].State != "stopped" || c.Messages[1].Usage.Total != "5" {
		t.Fatal(c.Messages[1])
	}
	first := c.Messages[1].Attempts[0]
	for i := 0; i < 2; i++ {
		_, e := h.s.Continue(h.ctx, chat.Command{Scope: scope(c.Summary), MessageID: c.Messages[1].ID})
		if e != nil {
			t.Fatal(e)
		}
		p = h.next(t)
		if !strings.Contains(p.body, base) || !strings.Contains(p.body, "question") {
			t.Fatal("missing pinned turn")
		}
		h.s.StopGeneration(h.ctx, d.Epoch, d.OperationID)
		p.chunk(t, "012345", 1)
		h.wait(t, s.ID, func(c app.ChatConversation, v chat.ChatEvent) bool {
			return len(v.Payload) == 1 && v.Payload[0].Usage.Total == []string{"6", "8"}[i]
		})
		old = h.read(t, s.ID).Summary.Version
		h.ticks <- time.Now()
		c = h.wait(t, s.ID, func(c app.ChatConversation, _ chat.ChatEvent) bool { return c.Summary.Version != old })
		if c.Messages[1].Text != base {
			t.Fatal("undecidable replay persisted")
		}
		p.chunk(t, "6789abcdef", 2)
		if i == 1 {
			p.chunk(t, " NEW", 3)
		}
		p.end(t)
		c = h.idle(t, s.ID)
		m := c.Messages[1]
		if len(m.Attempts) != i+2 || !reflect.DeepEqual(m.Attempts[0], first) {
			t.Fatal("old attempt changed")
		}
		if i == 0 && (m.State != "failed" || m.Failure != "continuationAddedNothing" || m.Text != base || m.Usage.Total != "7") {
			t.Fatal(m)
		}
		if i == 1 && (m.State != "completed" || m.Text != base+" NEW" || m.Usage.Total != "10") {
			t.Fatal(m)
		}
	}
}

func TestChatCombinedTruncationProofAndAtomicRollback(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)
	s := h.create(t, false, false)
	for _, q := range []string{"first", "second"} {
		h.send(t, s, q)
		p := h.next(t)
		p.chunk(t, "answer", 1)
		p.end(t)
		s = h.idle(t, s.ID).Summary
	}
	c := h.read(t, s.ID)
	h.connect(t, "b", false)
	count := h.io.calls.Load()
	edit := chat.Command{Scope: scope(s), MessageID: c.Messages[0].ID, Text: "replacement"}
	d, e := h.s.EditAndResend(h.ctx, edit)
	if e != nil || d.Truncate != 4 || d.Messages != 4 || d.ConfirmationID == "" {
		t.Fatal(d, e)
	}
	r, e := h.s.Regenerate(h.ctx, chat.Command{Scope: scope(s), MessageID: c.Messages[1].ID})
	if e != nil || r.Truncate != 3 || r.Messages != 4 {
		t.Fatal(r, e)
	}
	if _, e = h.s.Confirm(h.ctx, s.ID, d.ConfirmationID); !errors.Is(e, chat.ErrConfirmation) {
		t.Fatal("superseded edit confirmed")
	}
	if _, e = h.s.Regenerate(h.ctx, edit); !errors.Is(e, chat.ErrInput) {
		t.Fatal("regenerated a user", e)
	}
	if !reflect.DeepEqual(c, h.read(t, s.ID)) || count != h.io.calls.Load() {
		t.Fatal("preflight mutated history")
	}
	v, _ := strconv.ParseInt(s.Version, 10, 64)
	invalid := storage.Entry{Message: storage.Message{Role: "user", ID: "invalid", Progress: storage.Progress{State: "streaming"}}}
	if _, e = h.db.ReplaceTailWithServer(t.Context(), s.ID, v, 0, "https://b.invalid", invalid); e == nil {
		t.Fatal("invalid replacement accepted")
	}
	if _, e = h.db.AppendWithServer(t.Context(), s.ID, v, "https://b.invalid", invalid); e == nil {
		t.Fatal("invalid append accepted")
	}
	if !reflect.DeepEqual(c, h.read(t, s.ID)) {
		t.Fatal("failed transaction changed origin or tail")
	}
	if _, e = h.s.Confirm(h.ctx, s.ID, r.ConfirmationID); e != nil {
		t.Fatal(e)
	}
	p := h.next(t)
	if strings.Contains(p.body, "second") {
		t.Fatal("sent removed tail")
	}
	p.end(t)
	c = h.idle(t, s.ID)
	if c.Summary.Server != "https://b.invalid" || len(c.Messages) != 2 {
		t.Fatal(c.Summary)
	}
	edit.Scope = scope(c.Summary)
	d, e = h.s.EditAndResend(h.ctx, edit)
	if e != nil || d.Truncate != 2 {
		t.Fatal(d, e)
	}
	if _, e = h.s.Confirm(h.ctx, s.ID, d.ConfirmationID); e != nil {
		t.Fatal(e)
	}
	p = h.next(t)
	if !strings.Contains(p.body, "replacement") {
		t.Fatal("edit not sent")
	}
	p.end(t)
	c = h.idle(t, s.ID)
	if c.Messages[0].Text != "replacement" {
		t.Fatal("edit not saved")
	}
}

func TestChatDeletedAndConflictedTasksNeverReplay(t *testing.T) {
	for _, action := range []string{"delete", "external-delete", "external-rename"} {
		t.Run(action, func(t *testing.T) {
			h := newChat(t, t.TempDir())
			h.connect(t, "a", false)
			s := h.create(t, false, false)
			h.send(t, s, "question")
			p := h.next(t)
			p.chunk(t, "partial", 3)
			c := h.read(t, s.ID)
			v, _ := strconv.ParseInt(c.Summary.Version, 10, 64)
			var err error
			switch action {
			case "delete":
				err = h.s.Delete(h.ctx, scope(c.Summary))
			case "external-delete":
				err = h.db.Delete(t.Context(), s.ID, v)
			case "external-rename":
				_, err = h.db.Rename(t.Context(), s.ID, v, "newer")
			}
			if err != nil {
				t.Fatal(err)
			}
			h.ticks <- time.Now()
			select {
			case <-p.ctx.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("stale generation not cancelled")
			}
			count := h.io.calls.Load()
			h.o.Close()
			if action == "external-rename" {
				c = h.read(t, s.ID)
				if c.Summary.Title != "newer" || c.Messages[1].Text != "" {
					t.Fatal("stale checkpoint overwrote newer state")
				}
			} else if _, e := h.s.ReadConversation(h.ctx, s.ID); !errors.Is(e, storage.ErrNotFound) {
				t.Fatal("delete resurrected", e)
			}
			if h.io.calls.Load() != count {
				t.Fatal("stale operation replayed")
			}
		})
	}
}

func TestChatSearchFailureChecksOwnershipBeforeInference(t *testing.T) {
	for _, action := range []string{"answer", "stop", "delete", "rebind"} {
		t.Run(action, func(t *testing.T) {
			h := newChat(t, t.TempDir())
			h.connect(t, "a", false)
			l, e := h.s.GetLibrary(h.ctx)
			if e != nil {
				t.Fatal(e)
			}
			l.SearchProvider = "tavily"
			l.MemoryEnabled = true
			l.Memories = []app.ChatMemory{{Content: "durable memory", Enabled: true}}
			if e = h.s.UpdateLibrary(h.ctx, l); e != nil {
				t.Fatal(e)
			}
			s := h.create(t, false, true)
			d := h.send(t, s, "/translate question")
			var release chan struct{}
			select {
			case release = <-h.io.search:
			case <-time.After(3 * time.Second):
				t.Fatal("missing search")
			}
			c := h.read(t, s.ID)
			if len(c.Messages) != 2 || c.Messages[1].State != "streaming" {
				t.Fatal("search preceded commit")
			}
			count := h.io.calls.Load()
			switch action {
			case "delete":
				if e = h.s.Delete(h.ctx, scope(c.Summary)); e != nil {
					t.Fatal(e)
				}
			case "stop":
				h.s.StopGeneration(h.ctx, d.Epoch, d.OperationID)
			case "rebind":
				if _, e = h.s.DiscoverInferenceKeys(h.ctx); e != nil {
					t.Fatal(e)
				}
			}
			close(release)
			if action == "answer" {
				p := h.next(t)
				if !strings.Contains(p.body, "durable memory") || strings.Contains(p.body, "<web_source") {
					t.Fatal("search failure polluted prompt")
				}
				p.chunk(t, "offline answer", 1)
				p.end(t)
				c = h.idle(t, s.ID)
				if c.Messages[1].SearchStatus != "searchFailed" || c.Messages[1].SearchQuery != "question" {
					t.Fatal("lost search failure")
				}
				ids, e := h.s.SearchConversations(h.ctx, "offline")
				if e != nil || len(ids) != 1 || ids[0] != s.ID {
					t.Fatal("search index", e)
				}
			} else if action == "delete" {
				h.o.Close()
				if _, e = h.s.ReadConversation(h.ctx, s.ID); !errors.Is(e, storage.ErrNotFound) {
					t.Fatal(e)
				}
			} else {
				c = h.idle(t, s.ID)
				m := c.Messages[1]
				if action == "stop" && m.State != "stopped" || action == "rebind" && (m.State != "interrupted" || m.Failure != "connectionChanged") {
					t.Fatal(m)
				}
			}
			if action != "answer" && h.io.calls.Load() != count {
				t.Fatal("late search dispatched inference")
			}
		})
	}
}

func TestChatTerminalPersistsOrderedAttemptsAndUsage(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)
	if e := h.s.SelectModel(h.ctx, "fixture", "high"); e != nil {
		t.Fatal(e)
	}
	s := h.create(t, false, false)
	h.io.rejectOnce.Store(true)
	h.send(t, s, "question")
	p := h.next(t)
	_, e := io.WriteString(p.output, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\",\"reasoning_content\":\"thought\"}}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":13,\"total_tokens\":21,\"completion_tokens_details\":{\"reasoning_tokens\":3},\"prompt_tokens_details\":{\"cached_tokens\":5}}}\n\n")
	if e != nil {
		t.Fatal(e)
	}
	p.output.Close() // EOF without [DONE] is not success.
	c := h.idle(t, s.ID)
	m := c.Messages[1]
	if m.State != "interrupted" || m.Failure != "streamInterrupted" || m.Text != "partial" || m.Reasoning != "thought" || len(m.Attempts) != 2 {
		t.Fatal(m)
	}
	a, b := m.Attempts[0], m.Attempts[1]
	if a.Status != 422 || a.State != "failed" || a.Usage.Total != "0" || b.State != "interrupted" || b.Requested != "high" || b.ID == a.ID || b.Usage != m.Usage {
		t.Fatal(m.Attempts)
	}
	if m.Usage.Input != "8" || m.Usage.Output != "13" || m.Usage.Total != "21" || m.Usage.Reasoning != "3" || m.Usage.CacheRead != "5" || m.Usage.CacheWrite != "0" {
		t.Fatal(m.Usage)
	}
}

func TestChatAgentToolEventsAndRevocation(t *testing.T) {
	for _, action := range []string{"finish", "stop", "delete", "rebind"} {
		t.Run(action, func(t *testing.T) {
			h := newChat(t, t.TempDir())
			h.connect(t, "a", false)
			h.o.SetWebSearchRouter(websearch.NewRouter(nil, searchVault{}, h.io, nil, nil, nil))
			if _, err := h.db.SaveWebSearchConfig(h.ctx, storage.WebSearchConfig{Mode: "agent", MaxRounds: 1, SearchChain: []string{"tavily"}}, 0); err != nil {
				t.Fatal(err)
			}
			s := h.create(t, false, true)
			d := h.send(t, s, "find the release")
			p := h.next(t)
			_, changed, _ := h.o.Watch()
			if _, err := io.WriteString(p.output, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"s","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"release\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":600}}`+"\n\n"); err != nil {
				t.Fatal(err)
			}
			p.end(t)
			select {
			case <-changed:
			case <-time.After(3 * time.Second):
				t.Fatal("missing stream invalidation")
			}
			var release chan struct{}
			select {
			case release = <-h.io.search:
			case <-time.After(3 * time.Second):
				t.Fatal("tool not dispatched")
			}
			live, err := h.s.GetSnapshot(h.ctx)
			if err != nil || len(live.Payload) != 1 || len(live.Payload[0].Steps) != 1 {
				t.Fatal(live, err)
			}
			frame := live.Payload[0]
			step := frame.Steps[0]
			if step.Status != "running" || step.Kind != "search" || step.HostOrQuerySummary != "release" || frame.LastInputTokens != "600" || frame.Usage.Input != "600" {
				t.Fatal(frame)
			}
			_, changed, _ = h.o.Watch()
			count := h.io.calls.Load()
			switch action {
			case "finish":
				close(release)
				select {
				case <-changed:
				case <-time.After(3 * time.Second):
					t.Fatal("tool completion did not wake stream")
				}
				p = h.next(t)
				next, err := h.s.GetSnapshot(h.ctx)
				if err != nil || len(next.Payload) != 1 || len(next.Payload[0].Steps) != 1 {
					t.Fatal(next, err)
				}
				completed := next.Payload[0].Steps[0]
				if completed.ID != step.ID || completed.Status != "failed" || completed.Provider != "tavily" || next.Seq == live.Seq || frame.Steps[0].Status != "running" || strings.Contains(p.body, `"tools":`) {
					t.Fatal("step snapshots / reserved final", frame, next, p.body)
				}
				if _, err = io.WriteString(p.output, `data: {"choices":[{"index":0,"delta":{"content":"offline answer"}}],"usage":{"prompt_tokens":900}}`+"\n\n"); err != nil {
					t.Fatal(err)
				}
				p.end(t)
				m := h.idle(t, s.ID).Messages[1]
				if m.Usage.Input != "1500" || m.LastInputTokens != "900" || len(m.ToolSteps) != 1 || m.ToolSteps[0].Status != "failed" || len(m.Attempts) != 2 || m.Attempts[0].State != "completed" {
					t.Fatal(m)
				}
				return
			case "stop":
				start := time.Now()
				if err := h.s.StopGeneration(h.ctx, d.Epoch, d.OperationID); err != nil {
					t.Fatal(err)
				}
				m := h.idle(t, s.ID).Messages[1]
				if elapsed := time.Since(start); elapsed > 100*time.Millisecond || m.State != "stopped" || len(m.Attempts) != 1 || m.Attempts[0].State != "completed" {
					t.Fatal("stop during tool", elapsed, m)
				}
			case "delete":
				if err := h.s.Delete(h.ctx, scope(h.read(t, s.ID).Summary)); err != nil {
					t.Fatal(err)
				}
				h.o.Close()
				if _, err := h.s.ReadConversation(h.ctx, s.ID); !errors.Is(err, storage.ErrNotFound) {
					t.Fatal("resurrected conversation", err)
				}
			case "rebind":
				if _, err := h.s.DiscoverInferenceKeys(h.ctx); err != nil {
					t.Fatal(err)
				}
				m := h.idle(t, s.ID).Messages[1]
				if m.State != "interrupted" || m.Failure != "connectionChanged" || len(m.Sources) != 0 {
					t.Fatal(m)
				}
			}
			close(release)
			if h.io.calls.Load() != count {
				t.Fatal("dispatched a final request after revocation")
			}
		})
	}
}

func TestEveryChatMethodRejectsForeignPage(t *testing.T) {
	s := reflect.ValueOf(bridge.NewChatService(nil, new(atomic.Pointer[mygo.Page]), func() uintptr { return 7 }))
	for i := 0; i < s.NumMethod(); i++ {
		f := s.Method(i)
		args := []reflect.Value{reflect.ValueOf(context.Background())}
		for j := 1; j < f.Type().NumIn(); j++ {
			args = append(args, reflect.Zero(f.Type().In(j)))
		}
		ret := f.Call(args)
		e, ok := ret[len(ret)-1].Interface().(error)
		if !ok || e.Error() != "invalid_caller" {
			t.Fatal(s.Type().Method(i).Name, e)
		}
	}
}

func TestChatUnknownOriginImageCountsAndStaleVersion(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)
	v, e := h.db.Create(t.Context(), storage.Conversation{ID: "import", Title: "imported"},
		storage.Entry{Message: storage.Message{ID: "q", Role: "user", Progress: storage.Progress{State: "completed", DisplayText: "prior"}}, Files: []storage.Blob{{MIMEType: "image/png", Data: strings.NewReader("synthetic image bytes")}}})
	if e != nil {
		t.Fatal(e)
	}
	c := h.read(t, "import")
	count := h.io.calls.Load()
	d := h.send(t, c.Summary, "new")
	if d.Messages != 1 || d.Images != 1 || d.PreviousServer != "" || d.CurrentServer != "https://a.invalid" || d.ConfirmationID == "" {
		t.Fatal(d)
	}
	if _, e = h.db.Rename(t.Context(), "import", v, "changed by another writer"); e != nil {
		t.Fatal(e)
	}
	if _, e = h.s.Confirm(h.ctx, "import", d.ConfirmationID); !errors.Is(e, storage.ErrConflict) {
		t.Fatal(e)
	}
	c = h.read(t, "import")
	if h.io.calls.Load() != count || len(c.Messages) != 1 || c.Summary.Server != "" {
		t.Fatal("stale CAS sent data")
	}
}
func TestChatSummaryTimestamps(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)
	start := time.Now().UnixMilli()
	s := h.create(t, false, false)
	decimal := func(v string) int64 {
		t.Helper()
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil || strconv.FormatInt(n, 10) != v {
			t.Fatalf("not an exact decimal: %q", v)
		}
		return n
	}
	if decimal(s.UpdatedAt) < start || s.LastMessageAt != "0" {
		t.Fatal("new conversation timestamps", s.UpdatedAt, s.LastMessageAt)
	}
	h.send(t, s, "question")
	p := h.next(t)
	p.chunk(t, "answer", 1)
	p.end(t)
	c := h.idle(t, s.ID)
	last, updated := decimal(c.Summary.LastMessageAt), decimal(c.Summary.UpdatedAt)
	if last < start || updated < last || updated < decimal(s.UpdatedAt) {
		t.Fatal("conversation timestamps after reply", c.Summary)
	}
	list, e := h.s.ListSummaries(h.ctx)
	if e != nil || len(list) != 1 || list[0] != c.Summary {
		t.Fatal("list and read summaries disagree", list, e)
	}
	b, _ := json.Marshal(list[0])
	if !strings.Contains(string(b), `"updatedAt":"`+c.Summary.UpdatedAt+`"`) || !strings.Contains(string(b), `"lastMessageAt":"`+c.Summary.LastMessageAt+`"`) {
		t.Fatal("timestamps are not decimal strings on the wire", string(b))
	}
}

func TestChatUpdateSettingsAppliesToNextRequestOnly(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)
	s := h.create(t, false, false)
	h.send(t, s, "question")
	p := h.next(t)
	if strings.Contains(p.body, "terse rules") {
		t.Fatal("rules leaked before update")
	}
	p.chunk(t, "partial", 3)
	c := h.wait(t, s.ID, func(c app.ChatConversation, v chat.ChatEvent) bool {
		return len(v.Payload) == 1 && v.Payload[0].Text == "partial"
	})
	if _, e := h.s.UpdateConversationSettings(h.ctx, chat.Scope{ConversationID: s.ID, Version: "x"}, "terse rules", true); !errors.Is(e, chat.ErrInput) {
		t.Fatal("malformed version", e)
	}
	if _, e := h.s.UpdateConversationSettings(h.ctx, chat.Scope{ConversationID: "missing", Version: c.Summary.Version}, "terse rules", true); !errors.Is(e, storage.ErrNotFound) {
		t.Fatal("missing conversation", e)
	}
	v, e := h.s.UpdateConversationSettings(h.ctx, scope(c.Summary), "terse rules", true)
	if e != nil || v == c.Summary.Version {
		t.Fatal(v, e)
	}
	if _, e = h.s.UpdateConversationSettings(h.ctx, scope(c.Summary), "stale", false); !errors.Is(e, storage.ErrConflict) {
		t.Fatal("stale version accepted", e)
	}
	live, _, _ := h.o.Watch()
	got := h.read(t, s.ID)
	if len(live.Payload) != 1 || live.Payload[0].Version != v || got.Summary.Version != v || !got.Summary.WebSearch || got.Messages[1].State != "streaming" {
		t.Fatal("update disturbed the running generation", live.Payload, got.Summary)
	}
	h.ticks <- time.Now()
	got = h.wait(t, s.ID, func(c app.ChatConversation, _ chat.ChatEvent) bool {
		return c.Summary.Version != v && c.Messages[1].Text == "partial"
	})
	p.chunk(t, " rest", 4)
	p.end(t)
	got = h.idle(t, s.ID)
	if m := got.Messages[1]; m.State != "completed" || m.Text != "partial rest" || m.SearchStatus != "" {
		t.Fatal("in-flight reply changed by later settings", m)
	}
	h.send(t, got.Summary, "next")
	p = h.next(t)
	if !strings.Contains(p.body, "terse rules") {
		t.Fatal("updated rules not applied to the next request")
	}
	p.end(t)
	got = h.idle(t, s.ID)
	if got.Messages[3].SearchStatus != "searchNotConfigured" {
		t.Fatal("web search toggle not applied to the next request", got.Messages[3])
	}
}

func TestChatOrganizationDuringGeneration(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)
	s := h.create(t, false, false)
	h.send(t, s, "question")
	p := h.next(t)
	c := h.read(t, s.ID)
	f, e := h.s.CreateFolder(h.ctx, "old")
	if e != nil {
		t.Fatal(e)
	}
	f, e = h.s.RenameFolder(h.ctx, f.ID, "new")
	if e != nil {
		t.Fatal(e)
	}
	list, e := h.s.ListFolders(h.ctx)
	if e != nil || len(list) != 1 || list[0] != f {
		t.Fatal(list, e)
	}
	c.Summary.Version, e = h.s.SetPinned(h.ctx, scope(c.Summary), true)
	if e != nil {
		t.Fatal(e)
	}
	c.Summary.Version, e = h.s.MoveToFolder(h.ctx, scope(c.Summary), f.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = h.s.DeleteFolder(h.ctx, f.ID); e != nil {
		t.Fatal(e)
	}
	c = h.read(t, s.ID)
	live, _, _ := h.o.Watch()
	if len(live.Payload) != 1 || live.Payload[0].Version != c.Summary.Version || !c.Summary.Pinned || c.Summary.FolderID != "" {
		t.Fatal(live, c)
	}
	p.chunk(t, "original", 2)
	p.end(t)
	c = h.idle(t, s.ID)
	orig := c.Messages[1]
	d, e := h.s.Regenerate(h.ctx, chat.Command{Scope: scope(c.Summary), MessageID: orig.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.s.Confirm(h.ctx, s.ID, d.ConfirmationID); e != nil {
		t.Fatal(e)
	}
	p = h.next(t)
	p.chunk(t, "replacement", 8)
	p.end(t)
	c = h.idle(t, s.ID)
	info := c.Messages[1].Versions
	if info == nil || info.Current != 2 || info.Total != 2 || !info.Selectable || !reflect.DeepEqual(info.IDs, []string{orig.ID, c.Messages[1].ID}) {
		t.Fatal(info)
	}
	arch, e := h.s.ReadReplyVersion(h.ctx, s.ID, orig.ID)
	if e != nil {
		t.Fatal(e)
	}
	orig.Versions = nil
	if !reflect.DeepEqual(arch, orig) {
		t.Fatal(arch, orig)
	}
	if _, e = h.s.SelectReplyVersion(h.ctx, scope(c.Summary), orig.ID); e != nil {
		t.Fatal(e)
	}
	c = h.read(t, s.ID)
	if !reflect.DeepEqual(c.Messages[1].Versions.IDs, info.IDs) || c.Messages[1].Versions.Current != 1 || c.Messages[1].Usage.Total != "2" {
		t.Fatal(c.Messages[1])
	}
}

func TestChatTitleCASAndWatchIsolation(t *testing.T) {
	for _, action := range []string{"title", "rename", "delete"} {
		t.Run(action, func(t *testing.T) {
			h := newChat(t, t.TempDir())
			h.connect(t, "a", false)
			s := h.create(t, true, true)
			h.send(t, s, "question")
			p := h.next(t)
			p.chunk(t, "response", 3)
			p.end(t)
			title := h.next(t)
			if !strings.Contains(title.body, "response") {
				t.Fatal("not a title task")
			}
			c := h.idle(t, s.ID)
			if c.Messages[1].SearchStatus != "searchNotConfigured" {
				t.Fatal("silent search failure")
			}
			switch action {
			case "rename":
				if _, e := h.s.Rename(h.ctx, scope(c.Summary), "mine"); e != nil {
					t.Fatal(e)
				}
			case "delete":
				if e := h.s.Delete(h.ctx, scope(c.Summary)); e != nil {
					t.Fatal(e)
				}
			}
			if action == "delete" {
				select {
				case <-title.ctx.Done():
				case <-time.After(3 * time.Second):
					t.Fatal("title not cancelled")
				}
				h.o.Close()
				if _, e := h.s.ReadConversation(h.ctx, s.ID); !errors.Is(e, storage.ErrNotFound) {
					t.Fatal("title resurrected conversation")
				}
				return
			}
			title.chunk(t, `"auto"`, 0)
			title.end(t)
			if action == "title" {
				c = h.wait(t, s.ID, func(c app.ChatConversation, _ chat.ChatEvent) bool { return c.Summary.Title == "auto" })
			} else {
				// Start another generation after the late title returns: neither
				// the title response nor a reconnect may change the manual title.
				h.send(t, h.read(t, s.ID).Summary, "next")
				p = h.next(t)
				p.end(t)
				c = h.idle(t, s.ID)
				if c.Summary.Title != "mine" {
					t.Fatal("manual title lost")
				}
			}
			count := h.io.calls.Load()
			a, _ := h.s.GetSnapshot(h.ctx)
			b, _ := h.s.GetSnapshot(h.ctx)
			noKeys(t, a)
			if !reflect.DeepEqual(a, b) || h.io.calls.Load() != count {
				t.Fatal("snapshot replayed operation")
			}
			if _, e := h.s.ReadConversation(context.Background(), s.ID); e == nil {
				t.Fatal("read without owner")
			}
			if _, e := h.s.DiscoverInferenceKeys(context.Background()); e == nil {
				t.Fatal("discovery without owner")
			}
		})
	}
}

func TestChatDraftSyncZeroPathAttachmentsPinnedQueueAndConcurrentArenaBridge(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "a", false)

	now := time.Now()
	pool := input.NewAttachmentPool(input.AttachmentPoolOptions{
		Now: func() time.Time { return now },
	})
	dropQueue := bridge.NewHostDropQueue()
	vaultDir := filepath.Join(t.TempDir(), "CPAQuota.vault")
	if err := os.MkdirAll(vaultDir, 0700); err != nil {
		t.Fatal(err)
	}
	vaultSecretFile := filepath.Join(vaultDir, "master.key")
	if err := os.WriteFile(vaultSecretFile, []byte("vault-secret"), 0600); err != nil {
		t.Fatal(err)
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	validImgPath := filepath.Join(t.TempDir(), "valid.png")
	if err := os.WriteFile(validImgPath, pngBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	owner := uintptr(0x1111)
	winGen := uint64(1)
	page := new(atomic.Pointer[mygo.Page])
	page.Store(new(mygo.Page))
	h.ctx = capCaller{t.Context(), page.Load()}

	ws := app.NewChatWorkspace(h.db, h.o)
	clipBytes := pngBuf.Bytes()
	h.s = bridge.NewChatServiceWithDialogs(ws, page, func() uintptr { return owner }, bridge.ChatDialogs{
		ClipboardReadImage: func() []byte { return clipBytes },
		BlacklistedRoots:   []string{vaultDir},
		DropQueue:          dropQueue,
		WindowGeneration:   func() uint64 { return winGen },
	}, pool)
	dropHandler := bridge.NewHostFileDropHandler(ws, pool, dropQueue, []string{vaultDir}, func() uint64 { return winGen })

	// 1. Host memory draft sync survives simulated WebView close/reopen while image handles revoke.
	if err := h.s.SaveDraft(h.ctx, "studio:new", "survives webview destroy"); err != nil {
		t.Fatal(err)
	}
	clipRes, err := h.s.CaptureClipboardAttachment(h.ctx, "new")
	if err != nil || len(clipRes.Accepted) != 1 {
		t.Fatalf("CaptureClipboardAttachment failed: res=%+v err=%v", clipRes, err)
	}
	// Simulate window close + reopen with new HWND/Page.
	pool.InvalidateOwner(owner)
	owner = 0x2222
	winGen = 2
	page.Store(new(mygo.Page))
	h.ctx = capCaller{t.Context(), page.Load()}

	loadedDraft, err := h.s.LoadDraft(h.ctx, "studio:new")
	if err != nil || loadedDraft != "survives webview destroy" {
		t.Fatalf("draft did not survive window close/reopen: got %q err=%v", loadedDraft, err)
	}
	if err := h.s.ClearDraft(h.ctx, "studio:new"); err != nil {
		t.Fatal(err)
	}
	if cleared, err := h.s.LoadDraft(h.ctx, "studio:new"); err != nil || cleared != "" {
		t.Fatalf("expected cleared draft empty, got %q err=%v", cleared, err)
	}

	// 2. Host-exclusive OnFileDrop stages valid image & blocks Vault path with 0 path disclosure in IPC JSON.
	dropHandler(t.Context(), owner, []string{vaultSecretFile, validImgPath})
	conv := h.create(t, false, false)
	drained, err := h.s.DrainDroppedAttachments(h.ctx, conv.ID)
	if err != nil || len(drained.Accepted) != 1 || len(drained.Rejected) != 1 || drained.Rejected[0].Reason != "pathBlocked" {
		t.Fatalf("unexpected drop result: %+v err=%v", drained, err)
	}
	rawDropJSON, _ := json.Marshal(drained)
	if strings.Contains(string(rawDropJSON), "CPAQuota.vault") || strings.Contains(string(rawDropJSON), "master.key") || strings.ContainsAny(drained.Rejected[0].Name, `/\:`) {
		t.Fatalf("PATH LEAKAGE in drop IPC payload: %s", string(rawDropJSON))
	}

	// 3. PinQueuedAttachments keeps queued message handle alive across 12 minutes of virtual clock!
	queuedID := drained.Accepted[0].HandleID
	if err := h.s.PinQueuedAttachments(h.ctx, []string{queuedID}, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(12 * time.Minute)
	dec, err := h.s.Send(h.ctx, chat.Command{
		Scope:       scope(conv),
		Text:        "queued multimodal message",
		Attachments: []string{queuedID},
	})
	if err != nil || dec.OperationID == "" {
		t.Fatalf("queued pinned attachment failed Send after 12m: dec=%+v err=%v", dec, err)
	}
	st := h.next(t)
	st.chunk(t, "live delta chunk", 4)
	streamKey := chat.FormatChatStreamKey(conv.ID, dec.OperationID)
	snap, err := h.s.GetLiveSnapshot(h.ctx, streamKey)
	if err != nil || snap.Source != "memory" {
		t.Fatalf("GetLiveSnapshot expected memory source while active, got %+v err=%v", snap, err)
	}
	st.end(t)
	_ = h.idle(t, conv.ID)

	// 4. StartArena launches 2 concurrent sibling conversations sharing arenaGroupId.
	arenaRes, err := h.s.StartArena(h.ctx, chat.StartArenaRequest{
		Prompt: "arena compare",
		Lanes: [2]chat.ArenaLaneSpec{
			{ModelID: "fixture", Effort: "automatic"},
			{ModelID: "fixture", Effort: "automatic"},
		},
	})
	if err != nil || arenaRes.ArenaGroupID == "" {
		t.Fatalf("StartArena failed: %+v err=%v", arenaRes, err)
	}
	stA := h.next(t)
	stB := h.next(t)
	stA.chunk(t, "laneA", 2)
	stB.chunk(t, "laneB", 2)
	stA.end(t)
	stB.end(t)
	convA := h.idle(t, arenaRes.Lanes[0].ConversationID)
	convB := h.idle(t, arenaRes.Lanes[1].ConversationID)
	if convA.Summary.ArenaGroupID != arenaRes.ArenaGroupID || convB.Summary.ArenaGroupID != arenaRes.ArenaGroupID {
		t.Fatalf("arenaGroupId not projected on sibling summaries: A=%+v B=%+v", convA.Summary, convB.Summary)
	}
}
