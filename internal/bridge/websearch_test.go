package bridge

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"github.com/egoist/mygo"
)

func TestWebSearchUnauthorized(t *testing.T) {
	var owner atomic.Pointer[mygo.Page]
	workspace := app.NewWebSearchWorkspace(nil, nil, nil, time.Now)
	service := NewWebSearchService(workspace, &owner, func() uintptr { return 9 })
	value := reflect.ValueOf(service)
	if value.NumMethod() != 7 {
		t.Fatalf("WebSearchService method count = %d", value.NumMethod())
	}
	for i := 0; i < value.NumMethod(); i++ {
		method := value.Method(i)
		t.Run(value.Type().Method(i).Name, func(t *testing.T) {
			args := []reflect.Value{reflect.ValueOf(t.Context())}
			for j := 1; j < method.Type().NumIn(); j++ {
				args = append(args, reflect.Zero(method.Type().In(j)))
			}
			out := method.Call(args)
			err, _ := out[len(out)-1].Interface().(error)
			if !errors.Is(err, errCaller) {
				t.Fatalf("untrusted caller error = %v", err)
			}
		})
	}
}

type webSearchPageContext struct {
	context.Context
	page *mygo.Page
}

func (c webSearchPageContext) Value(any) any { return c.page }

type webSearchBridgeVault struct {
	mu      sync.Mutex
	records map[string][]byte
}

func (v *webSearchBridgeVault) key(ns ports.Namespace, id string) string {
	return string(ns) + "\x00" + id
}

func (v *webSearchBridgeVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	raw, ok := v.records[v.key(ns, id)]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), raw...), nil
}

func (v *webSearchBridgeVault) Put(ns ports.Namespace, id string, raw []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.records == nil {
		v.records = map[string][]byte{}
	}
	v.records[v.key(ns, id)] = append([]byte(nil), raw...)
	return nil
}

func (v *webSearchBridgeVault) Delete(ns ports.Namespace, id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	key := v.key(ns, id)
	if _, ok := v.records[key]; !ok {
		return ports.ErrNotFound
	}
	delete(v.records, key)
	return nil
}

var errWebSearchBridgeInput = errors.New("input mismatch")

type webSearchBridgeInput struct {
	mu       sync.Mutex
	secret   []byte
	owner    uintptr
	target   string
	consumed bool
}

func (i *webSearchBridgeInput) Prompt(_ context.Context, owner uintptr, target string) (ports.SecretInputResult, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.owner = owner
	i.target = target
	i.consumed = false
	return ports.SecretInputResult{HandleID: "bridge-handle", Hint: "••••"}, nil
}

func (i *webSearchBridgeInput) Consume(owner uintptr, target, handleID string) ([]byte, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.consumed || handleID != "bridge-handle" || owner != i.owner || target != i.target {
		return nil, errWebSearchBridgeInput
	}
	i.consumed = true
	return append([]byte(nil), i.secret...), nil
}

type webSearchBridgeConfigStore struct {
	mu                sync.Mutex
	cfg               storage.WebSearchConfig
	found             bool
	expectedRevisions []int64
}

func (s *webSearchBridgeConfigStore) ReadWebSearchConfig(context.Context) (storage.WebSearchConfig, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.cfg
	cfg.SearchChain = append([]string(nil), cfg.SearchChain...)
	cfg.FetchChain = append([]string(nil), cfg.FetchChain...)
	return cfg, s.found, nil
}

func (s *webSearchBridgeConfigStore) SaveWebSearchConfig(_ context.Context, cfg storage.WebSearchConfig, expected int64) (storage.WebSearchConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expectedRevisions = append(s.expectedRevisions, expected)
	if expected == 0 {
		if s.found {
			return storage.WebSearchConfig{}, storage.ErrConflict
		}
		cfg.Revision = 1
		s.found = true
	} else {
		if !s.found || s.cfg.Revision != expected {
			return storage.WebSearchConfig{}, storage.ErrConflict
		}
		cfg.Revision = s.cfg.Revision + 1
	}
	s.cfg = cfg
	s.cfg.SearchChain = append([]string(nil), cfg.SearchChain...)
	s.cfg.FetchChain = append([]string(nil), cfg.FetchChain...)
	return cfg, nil
}

type webSearchBridgeWire func(*http.Request) (*http.Response, error)

func (f webSearchBridgeWire) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebSearchAuthorizedForwardsToWorkspace(t *testing.T) {
	page := new(mygo.Page)
	var owner atomic.Pointer[mygo.Page]
	owner.Store(page)
	vault := &webSearchBridgeVault{}
	input := &webSearchBridgeInput{secret: []byte("abcdefgh1234")}
	wire := webSearchBridgeWire(func(*http.Request) (*http.Response, error) {
		t.Fatal("a missing key dispatched network traffic")
		return nil, nil
	})
	workspace := app.NewWebSearchWorkspace(vault, input, wire, time.Now)
	configStore := &webSearchBridgeConfigStore{}
	workspace.SetConfigStore(configStore)
	service := NewWebSearchService(workspace, &owner, func() uintptr { return 9 })
	ctx := webSearchPageContext{Context: t.Context(), page: page}

	providers, err := service.ListProviders(ctx)
	if err != nil || len(providers) != 6 {
		t.Fatalf("ListProviders() = %+v, %v", providers, err)
	}
	if providers[0].ID != "tavily" || providers[0].Status != "notConfigured" {
		t.Fatalf("wrong first provider projection: %+v", providers[0])
	}

	config, err := service.GetConfig(ctx)
	if err != nil || config.Configured || config.Revision != "0" || config.Mode != "quick" {
		t.Fatalf("GetConfig() = %+v, %v", config, err)
	}
	config, err = service.SaveConfig(ctx, app.SaveWebSearchConfigRequest{
		ExpectedRevision: "0",
		Mode:             "quick",
		MaxRounds:        6,
		SearchChain:      []string{"exa", "serper"},
		FetchChain:       []string{"exa", "corefetch"},
	})
	if err != nil || !config.Configured || config.Revision != "1" || !reflect.DeepEqual(config.SearchChain, []string{"exa", "serper"}) || !reflect.DeepEqual(config.FetchChain, []string{"exa", "corefetch"}) {
		t.Fatalf("SaveConfig() = %+v, %v", config, err)
	}
	if !reflect.DeepEqual(configStore.expectedRevisions, []int64{0}) {
		t.Fatalf("forwarded revisions: %v", configStore.expectedRevisions)
	}

	probe, err := service.TestProvider(ctx, "tavily")
	if err != nil || probe.Provider != "tavily" || probe.Reason != "notConfigured" {
		t.Fatalf("TestProvider() = %+v, %v", probe, err)
	}

	prompt, err := service.PromptKey(ctx, "tavily")
	if err != nil || prompt.HandleID != "bridge-handle" {
		t.Fatalf("PromptKey() = %+v, %v", prompt, err)
	}
	if input.owner != 9 || input.target != "Tavily (https://api.tavily.com/search)" {
		t.Fatalf("forwarded owner/target = %d %q", input.owner, input.target)
	}

	saved, err := service.SaveKey(ctx, "tavily", prompt.HandleID)
	if err != nil || saved.Status != "configured" || saved.Hint != "••••1234" {
		t.Fatalf("SaveKey() = %+v, %v", saved, err)
	}
	cleared, err := service.ClearKey(ctx, "tavily")
	if err != nil || cleared.Status != "notConfigured" {
		t.Fatalf("ClearKey() = %+v, %v", cleared, err)
	}

	otherPage := new(mygo.Page)
	if _, err := service.ListProviders(webSearchPageContext{Context: t.Context(), page: otherPage}); !errors.Is(err, errCaller) {
		t.Fatalf("foreign page error = %v", err)
	}
}
