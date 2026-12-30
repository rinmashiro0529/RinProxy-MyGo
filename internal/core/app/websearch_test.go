package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
)

const webSearchTestCanary = "wsa14-synthetic+/canary"

type webSearchVault struct {
	mu        sync.Mutex
	records   map[string][]byte
	getErr    error
	putErr    error
	deleteErr error
}

func newWebSearchVault() *webSearchVault {
	return &webSearchVault{records: map[string][]byte{}}
}

func webSearchVaultKey(ns ports.Namespace, id string) string {
	return string(ns) + "\x00" + id
}

func (v *webSearchVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.getErr != nil {
		return nil, v.getErr
	}
	raw, ok := v.records[webSearchVaultKey(ns, id)]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), raw...), nil
}

func (v *webSearchVault) Put(ns ports.Namespace, id string, raw []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.putErr != nil {
		return v.putErr
	}
	v.records[webSearchVaultKey(ns, id)] = append([]byte(nil), raw...)
	return nil
}

func (v *webSearchVault) Delete(ns ports.Namespace, id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.deleteErr != nil {
		return v.deleteErr
	}
	key := webSearchVaultKey(ns, id)
	if _, ok := v.records[key]; !ok {
		return ports.ErrNotFound
	}
	delete(v.records, key)
	return nil
}

func (v *webSearchVault) set(id, key string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.records[webSearchVaultKey(ports.Search, id)] = []byte(key)
}

func (v *webSearchVault) value(id string) (string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	raw, ok := v.records[webSearchVaultKey(ports.Search, id)]
	return string(raw), ok
}

type webSearchDirectVault struct {
	ports.SecretStore
	raw []byte
}

func (v webSearchDirectVault) Get(ports.Namespace, string) ([]byte, error) { return v.raw, nil }

var errWebSearchInputHandle = errors.New("invalid test handle")

type webSearchInput struct {
	mu         sync.Mutex
	secret     []byte
	handleID   string
	owner      uintptr
	target     string
	promptErr  error
	consumeErr error
	cancelled  bool
	prompts    int
	consumes   int
	lastOwner  uintptr
	lastTarget string
}

func (i *webSearchInput) Prompt(_ context.Context, owner uintptr, target string) (ports.SecretInputResult, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.prompts++
	i.lastOwner = owner
	i.lastTarget = target
	if i.promptErr != nil {
		return ports.SecretInputResult{}, i.promptErr
	}
	if i.cancelled {
		return ports.SecretInputResult{Cancelled: true}, nil
	}
	i.handleID = fmt.Sprintf("handle-%d", i.prompts)
	i.owner = owner
	i.target = target
	return ports.SecretInputResult{HandleID: i.handleID, Hint: "••••"}, nil
}

func (i *webSearchInput) Consume(owner uintptr, target, handleID string) ([]byte, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.consumes++
	if i.consumeErr != nil {
		return nil, i.consumeErr
	}
	if handleID == "" || handleID != i.handleID || owner != i.owner || target != i.target {
		return nil, errWebSearchInputHandle
	}
	raw := i.secret
	i.secret = nil
	i.handleID = ""
	return raw, nil
}

type webSearchConfigMemoryStore struct {
	mu                sync.Mutex
	cfg               storage.WebSearchConfig
	found             bool
	readErr, saveErr  error
	saves             int
	expectedRevisions []int64
}

func copyConfigChain(chain []string) []string {
	out := append([]string(nil), chain...)
	if out == nil {
		out = []string{}
	}
	return out
}

func dedupeConfigChain(chain []string) []string {
	out := make([]string, 0, len(chain))
	seen := map[string]bool{}
	for _, id := range chain {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func copyWebSearchConfig(cfg storage.WebSearchConfig) storage.WebSearchConfig {
	cfg.SearchChain = copyConfigChain(cfg.SearchChain)
	cfg.FetchChain = copyConfigChain(cfg.FetchChain)
	return cfg
}

func (s *webSearchConfigMemoryStore) ReadWebSearchConfig(context.Context) (storage.WebSearchConfig, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return storage.WebSearchConfig{}, false, s.readErr
	}
	return copyWebSearchConfig(s.cfg), s.found, nil
}

func (s *webSearchConfigMemoryStore) SaveWebSearchConfig(_ context.Context, cfg storage.WebSearchConfig, expected int64) (storage.WebSearchConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	s.expectedRevisions = append(s.expectedRevisions, expected)
	if s.saveErr != nil {
		return storage.WebSearchConfig{}, s.saveErr
	}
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
	cfg.SearchChain = dedupeConfigChain(cfg.SearchChain)
	cfg.FetchChain = dedupeConfigChain(cfg.FetchChain)
	cfg.UpdatedAt = 1
	s.cfg = copyWebSearchConfig(cfg)
	return copyWebSearchConfig(cfg), nil
}

type webSearchRoundTrip func(*http.Request) (*http.Response, error)

func (f webSearchRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func webSearchResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func findWebSearchProvider(t *testing.T, list []app.WebSearchProviderDTO, id string) app.WebSearchProviderDTO {
	t.Helper()
	for _, provider := range list {
		if provider.ID == id {
			return provider
		}
	}
	t.Fatalf("provider %q missing", id)
	return app.WebSearchProviderDTO{}
}

func TestWebSearchListProvidersProjection(t *testing.T) {
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	newWorkspace := func(vault *webSearchVault) *app.WebSearchWorkspace {
		return app.NewWebSearchWorkspace(vault, nil, nil, func() time.Time { return fixed })
	}

	t.Run("not configured", func(t *testing.T) {
		provider := findWebSearchProvider(t, newWorkspace(newWebSearchVault()).ListProviders(), "tavily")
		if provider.Status != "notConfigured" || provider.Hint != "" || provider.CooldownUntil != 0 {
			t.Fatalf("wrong empty projection: %+v", provider)
		}
		if provider.DisplayName != "Tavily" || !reflect.DeepEqual(provider.Capabilities, []string{"search"}) || !provider.NeedsKey || !provider.LegacyV1 {
			t.Fatalf("wrong descriptor projection: %+v", provider)
		}
	})

	t.Run("configured long key masks only last four runes", func(t *testing.T) {
		vault := newWebSearchVault()
		vault.set("tavily", "12345678甲乙丙丁")
		provider := findWebSearchProvider(t, newWorkspace(vault).ListProviders(), "tavily")
		if provider.Status != "configured" || provider.Hint != "••••甲乙丙丁" {
			t.Fatalf("wrong configured projection: %+v", provider)
		}
	})

	t.Run("vault key bytes are zeroed after projection", func(t *testing.T) {
		raw := []byte("abcdefgh1234")
		workspace := app.NewWebSearchWorkspace(webSearchDirectVault{raw: raw}, nil, nil, func() time.Time { return fixed })
		provider := findWebSearchProvider(t, workspace.ListProviders(), "tavily")
		if provider.Status != "configured" {
			t.Fatalf("direct vault projection: %+v", provider)
		}
		for i, b := range raw {
			if b != 0 {
				t.Fatalf("vault key byte %d was not zeroed", i)
			}
		}
	})

	t.Run("short key never exposes suffix", func(t *testing.T) {
		vault := newWebSearchVault()
		vault.set("tavily", "abc123")
		provider := findWebSearchProvider(t, newWorkspace(vault).ListProviders(), "tavily")
		if provider.Status != "configured" || provider.Hint != "••••" || strings.Contains(provider.Hint, "abc123") || strings.Contains(provider.Hint, "c123") {
			t.Fatalf("short key leaked or was masked incorrectly: %+v", provider)
		}
	})

	t.Run("stored whitespace is not configured", func(t *testing.T) {
		vault := newWebSearchVault()
		vault.set("tavily", "  \n")
		provider := findWebSearchProvider(t, newWorkspace(vault).ListProviders(), "tavily")
		if provider.Status != "notConfigured" || provider.Hint != "" {
			t.Fatalf("whitespace key projection: %+v", provider)
		}
	})

	t.Run("vault error and invalid key are vault unavailable", func(t *testing.T) {
		vault := newWebSearchVault()
		vault.getErr = ports.ErrStorageUnavailable
		if provider := findWebSearchProvider(t, newWorkspace(vault).ListProviders(), "tavily"); provider.Status != "vaultUnavailable" || provider.Hint != "" {
			t.Fatalf("vault error projection: %+v", provider)
		}

		vault = newWebSearchVault()
		vault.set("tavily", "bad\x00key123456")
		if provider := findWebSearchProvider(t, newWorkspace(vault).ListProviders(), "tavily"); provider.Status != "vaultUnavailable" || provider.Hint != "" {
			t.Fatalf("invalid key projection: %+v", provider)
		}
	})

	t.Run("future cooldown overrides configured only", func(t *testing.T) {
		vault := newWebSearchVault()
		vault.set("tavily", "abcdefgh1234")
		workspace := newWorkspace(vault)
		until := fixed.Add(2 * time.Minute)
		workspace.SetHooks(func(id string) time.Time {
			if id != "tavily" {
				t.Fatalf("cooldown lookup for unconfigured provider %q", id)
			}
			return until
		}, nil)
		provider := findWebSearchProvider(t, workspace.ListProviders(), "tavily")
		if provider.Status != "cooldown" || provider.CooldownUntil != until.UnixMilli() || provider.Hint != "••••1234" {
			t.Fatalf("cooldown projection: %+v", provider)
		}

		workspace.SetHooks(func(string) time.Time { return fixed.Add(-time.Second) }, nil)
		if provider := findWebSearchProvider(t, workspace.ListProviders(), "tavily"); provider.Status != "configured" || provider.CooldownUntil != 0 {
			t.Fatalf("expired cooldown projection: %+v", provider)
		}
	})

	t.Run("route directory includes dual capability exa and keyless corefetch", func(t *testing.T) {
		providers := app.NewWebSearchWorkspace(nil, nil, nil, func() time.Time { return fixed }).ListProviders()
		if len(providers) != 6 {
			t.Fatalf("route provider count = %d: %+v", len(providers), providers)
		}
		exa := findWebSearchProvider(t, providers, "exa")
		if !reflect.DeepEqual(exa.Capabilities, []string{"search", "fetch"}) {
			t.Fatalf("wrong exa capabilities: %+v", exa)
		}
		corefetch := findWebSearchProvider(t, providers, "corefetch")
		if corefetch.Status != "configured" || corefetch.Hint != "" || corefetch.NeedsKey || !reflect.DeepEqual(corefetch.Capabilities, []string{"fetch"}) {
			t.Fatalf("wrong keyless corefetch projection: %+v", corefetch)
		}
	})
}

func TestWebSearchConfigDefaultsValidationAndConflict(t *testing.T) {
	ctx := t.Context()
	workspace := app.NewWebSearchWorkspace(nil, nil, nil, time.Now)
	if _, err := workspace.GetConfig(ctx); !errors.Is(err, app.ErrWebSearchUnavailable) {
		t.Fatalf("GetConfig without store error = %v", err)
	}
	if _, err := workspace.SaveConfig(ctx, app.SaveWebSearchConfigRequest{}); !errors.Is(err, app.ErrWebSearchUnavailable) {
		t.Fatalf("SaveConfig without store error = %v", err)
	}

	store := &webSearchConfigMemoryStore{}
	workspace.SetConfigStore(store)
	got, err := workspace.GetConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != "0" || got.Mode != "quick" || got.MaxRounds != 6 || got.Configured || !reflect.DeepEqual(got.SearchChain, []string{}) || !reflect.DeepEqual(got.FetchChain, []string{}) {
		t.Fatalf("default config projection: %+v", got)
	}
	if store.saves != 0 {
		t.Fatal("default projection wrote configuration state")
	}

	saved, err := workspace.SaveConfig(ctx, app.SaveWebSearchConfigRequest{
		ExpectedRevision: "0",
		Mode:             "quick",
		MaxRounds:        6,
		SearchChain:      []string{"exa", "serper", "exa"},
		FetchChain:       []string{"exa", "corefetch", "exa"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Configured || saved.Revision != "1" || !reflect.DeepEqual(saved.SearchChain, []string{"exa", "serper"}) || !reflect.DeepEqual(saved.FetchChain, []string{"exa", "corefetch"}) {
		t.Fatalf("initial saved config: %+v", saved)
	}
	if !reflect.DeepEqual(store.expectedRevisions, []int64{0}) {
		t.Fatalf("expected revisions: %v", store.expectedRevisions)
	}

	updated, err := workspace.SaveConfig(ctx, app.SaveWebSearchConfigRequest{
		ExpectedRevision: saved.Revision,
		Mode:             "agent",
		MaxRounds:        10,
		SearchChain:      []string{"serper"},
		FetchChain:       []string{"corefetch"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != "2" || updated.Mode != "agent" || updated.MaxRounds != 10 {
		t.Fatalf("updated config: %+v", updated)
	}
	readBack, err := workspace.GetConfig(ctx)
	if err != nil || !reflect.DeepEqual(readBack, updated) {
		t.Fatalf("read back config = %+v, %v; want %+v", readBack, err, updated)
	}

	if _, err = workspace.SaveConfig(ctx, app.SaveWebSearchConfigRequest{ExpectedRevision: "1", Mode: "quick", MaxRounds: 6, SearchChain: []string{"exa"}}); !errors.Is(err, app.ErrWebSearchConfigConflict) || err.Error() != "webSearchConfigConflict" {
		t.Fatalf("stale revision error = %v", err)
	}

	before := store.saves
	for _, revision := range []string{"", "-1", "+1", "1x", "18446744073709551616"} {
		if _, err = workspace.SaveConfig(ctx, app.SaveWebSearchConfigRequest{ExpectedRevision: revision, Mode: "quick", MaxRounds: 6}); !errors.Is(err, app.ErrInvalidWebSearchConfig) {
			t.Fatalf("revision %q error = %v", revision, err)
		}
	}
	for _, req := range []app.SaveWebSearchConfigRequest{
		{ExpectedRevision: "2", Mode: "unknown", MaxRounds: 6},
		{ExpectedRevision: "2", Mode: "quick", MaxRounds: 0},
		{ExpectedRevision: "2", Mode: "quick", MaxRounds: 11},
		{ExpectedRevision: "2", Mode: "quick", MaxRounds: 6, SearchChain: []string{"unknown"}},
		{ExpectedRevision: "2", Mode: "quick", MaxRounds: 6, SearchChain: []string{"corefetch"}},
		{ExpectedRevision: "2", Mode: "quick", MaxRounds: 6, FetchChain: []string{"serper"}},
		{ExpectedRevision: "2", Mode: "quick", MaxRounds: 6, FetchChain: []string{"unknown"}},
	} {
		if _, err = workspace.SaveConfig(ctx, req); !errors.Is(err, app.ErrInvalidWebSearchConfig) {
			t.Fatalf("invalid config %+v error = %v", req, err)
		}
	}
	if store.saves != before {
		t.Fatalf("invalid config reached store: before=%d after=%d", before, store.saves)
	}
}

func TestWebSearchPromptSaveClearFlow(t *testing.T) {
	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	vault := newWebSearchVault()
	secret := []byte("  abcdefgh1234\n")
	input := &webSearchInput{secret: secret}
	workspace := app.NewWebSearchWorkspace(vault, input, nil, func() time.Time { return fixed })
	var changed []string
	workspace.SetHooks(nil, func(id string) { changed = append(changed, id) })

	prompt, err := workspace.PromptKey(t.Context(), 7, "tavily")
	if err != nil || prompt.Cancelled || prompt.HandleID == "" {
		t.Fatalf("PromptKey() = %+v, %v", prompt, err)
	}
	if input.lastOwner != 7 || input.lastTarget != "Tavily (https://api.tavily.com/search)" {
		t.Fatalf("prompt target or owner wrong: owner=%d target=%q", input.lastOwner, input.lastTarget)
	}

	saved, err := workspace.SaveKey(7, "tavily", prompt.HandleID)
	if err != nil || saved.Status != "configured" || saved.Hint != "••••1234" {
		t.Fatalf("SaveKey() = %+v, %v", saved, err)
	}
	if stored, ok := vault.value("tavily"); !ok || stored != "abcdefgh1234" {
		t.Fatalf("stored key = %q, %v", stored, ok)
	}
	for i, b := range secret {
		if b != 0 {
			t.Fatalf("consumed secret byte %d was not zeroed", i)
		}
	}
	if !reflect.DeepEqual(changed, []string{"tavily"}) {
		t.Fatalf("save notifications: %v", changed)
	}

	cleared, err := workspace.ClearKey("tavily")
	if err != nil || cleared.Status != "notConfigured" || cleared.Hint != "" {
		t.Fatalf("ClearKey() = %+v, %v", cleared, err)
	}
	if _, ok := vault.value("tavily"); ok {
		t.Fatal("cleared key remains in vault")
	}
	if !reflect.DeepEqual(changed, []string{"tavily", "tavily"}) {
		t.Fatalf("clear notifications: %v", changed)
	}

	cleared, err = workspace.ClearKey("tavily")
	if err != nil || cleared.Status != "notConfigured" {
		t.Fatalf("repeated ClearKey() = %+v, %v", cleared, err)
	}
	if !reflect.DeepEqual(changed, []string{"tavily", "tavily", "tavily"}) {
		t.Fatalf("repeated clear notifications: %v", changed)
	}
}

func TestWebSearchRejectsUnknownProvider(t *testing.T) {
	input := &webSearchInput{secret: []byte("abcdefgh1234")}
	workspace := app.NewWebSearchWorkspace(newWebSearchVault(), input, nil, time.Now)
	if _, err := workspace.PromptKey(t.Context(), 7, "unknown"); !errors.Is(err, app.ErrInvalidWebSearchProvider) {
		t.Fatalf("PromptKey error: %v", err)
	}
	if _, err := workspace.SaveKey(7, "unknown", "handle"); !errors.Is(err, app.ErrInvalidWebSearchProvider) {
		t.Fatalf("SaveKey error: %v", err)
	}
	if _, err := workspace.ClearKey("unknown"); !errors.Is(err, app.ErrInvalidWebSearchProvider) {
		t.Fatalf("ClearKey error: %v", err)
	}
	if _, err := workspace.TestProvider(t.Context(), "unknown"); !errors.Is(err, app.ErrInvalidWebSearchProvider) {
		t.Fatalf("TestProvider error: %v", err)
	}
	if input.prompts != 0 || input.consumes != 0 {
		t.Fatalf("unknown provider reached native input: prompts=%d consumes=%d", input.prompts, input.consumes)
	}
}

func TestWebSearchInputValidationAndUnavailable(t *testing.T) {
	vault := newWebSearchVault()
	input := &webSearchInput{secret: []byte("bad\x00key123456")}
	workspace := app.NewWebSearchWorkspace(vault, input, nil, time.Now)
	prompt, err := workspace.PromptKey(t.Context(), 7, "tavily")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.SaveKey(7, "tavily", prompt.HandleID); !errors.Is(err, app.ErrInvalidWebSearchKey) {
		t.Fatalf("invalid key error: %v", err)
	}
	if _, ok := vault.value("tavily"); ok {
		t.Fatal("invalid key was written")
	}

	workspace = app.NewWebSearchWorkspace(vault, nil, nil, time.Now)
	if _, err := workspace.PromptKey(t.Context(), 7, "tavily"); !errors.Is(err, app.ErrWebSearchUnavailable) {
		t.Fatalf("missing input prompt error: %v", err)
	}
	if _, err := workspace.SaveKey(7, "tavily", "handle"); !errors.Is(err, app.ErrWebSearchUnavailable) {
		t.Fatalf("missing input save error: %v", err)
	}
	workspace = app.NewWebSearchWorkspace(nil, input, nil, time.Now)
	if _, err := workspace.ClearKey("tavily"); !errors.Is(err, app.ErrWebSearchUnavailable) {
		t.Fatalf("missing vault clear error: %v", err)
	}
}

func TestWebSearchTestProviderStructuredResult(t *testing.T) {
	vault := newWebSearchVault()
	vault.set("exa", webSearchTestCanary)
	calls := 0
	wire := webSearchRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != "https://api.exa.ai/search" {
			t.Fatalf("unexpected request URL %q", req.URL.String())
		}
		if req.Header.Get("Authorization") != "Bearer "+webSearchTestCanary {
			t.Fatal("search key was not confined to the authorization header")
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `"query":"OpenAI"`) {
			t.Fatalf("fixed probe query missing: %s", body)
		}
		return webSearchResponse(200, `{"results":[{"title":"One","url":"https://one.invalid/","highlights":["safe one"]},{"title":"Two","url":"https://two.invalid/","highlights":["safe two"]}],"costDollars":{"total":0.000001}}`), nil
	})
	workspace := app.NewWebSearchWorkspace(vault, nil, wire, time.Now)
	result, err := workspace.TestProvider(t.Context(), "exa")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || result.Provider != "exa" || result.Reason != "completed" || result.SourceCount != 2 || result.ElapsedMs < 0 || result.CostMicros == nil || *result.CostMicros != 1 {
		t.Fatalf("structured result = %+v, calls=%d", result, calls)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{string(encoded), fmt.Sprintf("%#v", result)} {
		if strings.Contains(view, webSearchTestCanary) || strings.Contains(view, "safe one") || strings.Contains(view, "https://one.invalid/") || strings.Contains(view, "api.exa.ai") || strings.Contains(view, "OpenAI") {
			t.Fatalf("test result leaked provider traffic or key material: %s", view)
		}
	}
}

func TestWebSearchTestProviderDoesNotExposeErrorBody(t *testing.T) {
	vault := newWebSearchVault()
	vault.set("exa", webSearchTestCanary)
	workspace := app.NewWebSearchWorkspace(vault, nil, webSearchRoundTrip(func(*http.Request) (*http.Response, error) {
		return webSearchResponse(401, `{"error":"`+webSearchTestCanary+`"}`), nil
	}), time.Now)
	result, err := workspace.TestProvider(t.Context(), "exa")
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != "keyRejected" || result.SourceCount != 0 {
		t.Fatalf("error result = %+v", result)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), webSearchTestCanary) {
		t.Fatalf("provider error body leaked into result: %s", encoded)
	}
}
