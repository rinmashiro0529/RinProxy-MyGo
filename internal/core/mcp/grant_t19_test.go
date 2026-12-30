package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/websearch"
)

type memVault struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemVault() *memVault {
	return &memVault{data: make(map[string][]byte)}
}

func (m *memVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[string(ns)+"\x00"+id]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memVault) Put(ns ports.Namespace, id string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[string(ns)+"\x00"+id] = append([]byte(nil), b...)
	return nil
}

func (m *memVault) Delete(ns ports.Namespace, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, string(ns)+"\x00"+id)
	return nil
}

type inMemoryPipeSupervisor struct {
	mu       sync.Mutex
	lastSpec ports.ManagedProcessSpec
	handler  func(spec ports.ManagedProcessSpec, done <-chan struct{})
}

type inMemoryManagedProc struct {
	done chan struct{}
	once sync.Once
}

func (p *inMemoryManagedProc) PID() int                      { return 7777 }
func (p *inMemoryManagedProc) Wait() error                   { <-p.done; return nil }
func (p *inMemoryManagedProc) Terminate(time.Duration) error { return p.KillTree() }
func (p *inMemoryManagedProc) KillTree() error {
	p.once.Do(func() { close(p.done) })
	return nil
}

func (s *inMemoryPipeSupervisor) Start(_ context.Context, spec ports.ManagedProcessSpec) (ports.ManagedProcess, error) {
	s.mu.Lock()
	s.lastSpec = spec
	s.lastSpec.Args = append([]string(nil), spec.Args...)
	s.lastSpec.Env = append([]string(nil), spec.Env...)
	h := s.handler
	s.mu.Unlock()

	proc := &inMemoryManagedProc{done: make(chan struct{})}
	if h != nil {
		go h(spec, proc.done)
	}
	return proc, nil
}

func (s *inMemoryPipeSupervisor) SweepOrphanWorkdirs(string) (int, error) { return 0, nil }
func (s *inMemoryPipeSupervisor) CreateDirLink(string, string) error      { return nil }

func TestT19GateRejectsWildcardSpoofedTTLAndEnforcesExactToolScope(t *testing.T) {
	vclock := newVirtualClock(time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC))
	gate := NewSubKeyMCPGate(vclock)

	// Spoofed wildcard, empty tool list, negative/zero TTL, and > 15m TTL MUST all be rejected (0 leases).
	for _, bad := range []WriteLeaseGrant{
		{SubjectKind: LeaseSubjectSubKey, SubjectID: "", AllowedTools: []string{"fs_write"}, TTL: time.Minute},
		{SubjectKind: LeaseSubjectSubKey, SubjectID: "vk-1", AllowedTools: nil, TTL: time.Minute},
		{SubjectKind: LeaseSubjectSubKey, SubjectID: "vk-1", AllowedTools: []string{"*"}, TTL: time.Minute},
		{SubjectKind: LeaseSubjectSubKey, SubjectID: "vk-1", AllowedTools: []string{"fs_write"}, TTL: 0},
		{SubjectKind: LeaseSubjectSubKey, SubjectID: "vk-1", AllowedTools: []string{"fs_write"}, TTL: -time.Second},
		{SubjectKind: LeaseSubjectSubKey, SubjectID: "vk-1", AllowedTools: []string{"fs_write"}, TTL: 15*time.Minute + time.Millisecond},
		{SubjectKind: "spoofed_kind", SubjectID: "vk-1", AllowedTools: []string{"fs_write"}, TTL: time.Minute},
	} {
		if _, err := gate.GrantLease(bad); err == nil {
			t.Fatalf("expected invalid lease grant %+v to fail closed", bad)
		}
	}
	if len(gate.ListActiveLeases()) != 0 {
		t.Fatalf("expected 0 active leases after rejected grants, got %d", len(gate.ListActiveLeases()))
	}

	// Valid bounded lease strictly authorizes ONLY the exact tool ("fs_write"), never sibling write tools ("fs_delete"),
	// and expires deterministically at exact +15m boundary.
	if _, err := gate.GrantSubKeyLease("vk-1", []string{"fs_write"}, 15*time.Minute, 10, 4321, "cpa mcp grant"); err != nil {
		t.Fatalf("GrantSubKeyLease: %v", err)
	}
	if gate.TryAuthorizeWrite("vk-1", "fs_delete", vclock.NowUTC().UnixNano()) {
		t.Fatal("lease for fs_write MUST NOT authorize out-of-scope write tool fs_delete")
	}
	if !gate.TryAuthorizeWrite("vk-1", "fs_write", vclock.NowUTC().UnixNano()) {
		t.Fatal("expected fs_write to be authorized within 15m TTL")
	}

	// Advance clock to exact 15m boundary -> strictly expired!
	vclock.Advance(15 * time.Minute)
	if gate.TryAuthorizeWrite("vk-1", "fs_write", vclock.NowUTC().UnixNano()) {
		t.Fatal("expected lease to be strictly expired at exact 15m boundary")
	}
}

func TestStreamableHTTPUpstreamBlocksSSRFAndDNSRebindingViaNetguard(t *testing.T) {
	var targetHits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		var req Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(Response{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: InitializeResult{
					ProtocolVersion: DefaultProtocolVersion,
					ServerInfo:      ServerInfo{Name: "remote-mcp", Version: "1.0.0"},
				},
			})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(Response{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: ToolsListResult{
					Tools: []ToolWireSpec{{Name: "remote_query", Description: "Query docs"}},
				},
			})
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer ts.Close()

	// 1. Direct loopback / private LAN / metadata SSRF URLs MUST be blocked by netguard with 0 socket hits.
	realGuard := netguard.NewGuard(netguard.ExcludedNode{
		Hostname:  "managed-node.example.com",
		CachedIPs: []netip.Addr{netip.MustParseAddr("93.184.216.34")},
	})
	for _, forbiddenURL := range []string{
		ts.URL, // 127.0.0.1 loopback
		"http://169.254.169.254/latest/meta-data",
		"http://10.0.0.5:8080/mcp",
		"https://service.internal/mcp",
		"https://managed-node.example.com/mcp",
	} {
		u, err := NewHTTPUpstream(ports.MCPServerConfig{
			ServerID: "ssrf-test",
			Name:     "SSRF Test",
			Kind:     ports.MCPServerKindStreamableHTTP,
			Enabled:  true,
			URL:      forbiddenURL,
		}, realGuard, nil)
		if err != nil {
			t.Fatalf("NewHTTPUpstream(%s): %v", forbiddenURL, err)
		}
		if _, err := u.RefreshTools(context.Background()); !errors.Is(err, netguard.ErrDenied) {
			t.Fatalf("expected netguard.ErrDenied for %s, got %v", forbiddenURL, err)
		}
		_ = u.Close()
	}
	if targetHits.Load() != 0 {
		t.Fatalf("SSRF reached local listener! hits=%d", targetHits.Load())
	}

	// 2. Simulate DNS Rebinding: Lookup #1 (during pre-flight Validate) returns public IP 93.184.216.35,
	//    Lookup #2 (during Transport.DialContext) rebinds to 127.0.0.1 -> MUST fail closed with 0 socket dials!
	var lookupCount atomic.Int32
	var dialHits atomic.Int32
	rebindGuard := netguard.NewGuard()
	rebindGuard.Lookup = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		n := lookupCount.Add(1)
		if n == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.35")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	rebindGuard.Dial = func(_ context.Context, _, _ string) (net.Conn, error) {
		dialHits.Add(1)
		return nil, errors.New("should never dial rebound loopback")
	}
	rebindUpstream, err := NewHTTPUpstream(ports.MCPServerConfig{
		ServerID: "rebind-srv",
		Name:     "Rebind Server",
		Kind:     ports.MCPServerKindStreamableHTTP,
		Enabled:  true,
		URL:      "http://public-mcp.example.org/mcp",
	}, rebindGuard, nil)
	if err != nil {
		t.Fatalf("NewHTTPUpstream rebind: %v", err)
	}
	defer rebindUpstream.Close()

	if _, err := rebindUpstream.RefreshTools(context.Background()); err == nil {
		t.Fatal("expected DNS rebinding from public IP to 127.0.0.1 to be blocked at DialContext")
	}
	if dialHits.Load() != 0 {
		t.Fatalf("DNS rebinding reached raw socket dialer! dialHits=%d", dialHits.Load())
	}
}

func TestStdioSecretInjectedFromVaultOnlyAndBuiltinWebSearchZeroSubprocess(t *testing.T) {
	vault := newMemVault()
	const secretToken = "ghp_TopSecretVaultOnlyToken998877"
	if err := vault.Put(ports.MCPAuth, "github-pat-ref", []byte(secretToken)); err != nil {
		t.Fatal(err)
	}

	// Plaintext secret in Args or Command MUST be rejected before persistence!
	if err := ValidateServerConfig(ports.MCPServerConfig{
		ServerID: "bad-stdio",
		Name:     "Bad Stdio",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
		Command:  "npx",
		Args:     []string{"--token=" + secretToken},
	}); err == nil {
		t.Fatal("expected plaintext secret in stdio Args to be rejected")
	}

	cfgPath := filepath.Join(t.TempDir(), "mcp_servers.json")
	store := NewFileConfigStore(cfgPath)

	sup := &inMemoryPipeSupervisor{
		handler: func(spec ports.ManagedProcessSpec, done <-chan struct{}) {
			dec := json.NewDecoder(spec.Stdin)
			enc := json.NewEncoder(spec.Stdout)
			for {
				select {
				case <-done:
					return
				default:
				}
				var req Request
				if err := dec.Decode(&req); err != nil {
					return
				}
				switch req.Method {
				case "initialize":
					_ = enc.Encode(Response{
						JSONRPC: "2.0",
						ID:      req.ID,
						Result: InitializeResult{
							ProtocolVersion: DefaultProtocolVersion,
							ServerInfo:      ServerInfo{Name: "mock-stdio", Version: "1.0.0"},
						},
					})
				case "tools/list":
					_ = enc.Encode(Response{
						JSONRPC: "2.0",
						ID:      req.ID,
						Result: ToolsListResult{
							Tools: []ToolWireSpec{
								{Name: "repo_read", Description: "Read repo"},
								{Name: "repo_push", Description: "Push commit"},
							},
						},
					})
				}
			}
		},
	}

	// Setup @builtin/websearch with deterministic RoundTripper (zero subprocesses).
	mockSearchRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"results":[{"title":"Go Blog","url":"https://go.dev/blog","content":"Go concurrency patterns"}]}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	_ = vault.Put(ports.Search, "tavily", []byte("tvly-valid-test-search-key-123456"))
	wsRouter := websearch.NewRouter(websearch.DefaultRegistry(), vault, mockSearchRT, nil, nil, time.Now)

	hub := NewHub(HubConfig{
		ConfigStore:     store,
		Vault:           vault,
		Supervisor:      sup,
		WebSearchRouter: wsRouter,
		WebSearchChains: func(context.Context) ([]string, []string) {
			return []string{"tavily"}, []string{"corefetch"}
		},
	})
	defer hub.Close()

	// Call @builtin/websearch web_search directly -> zero subprocesses started!
	wsRes, err := hub.CallStudioTool(context.Background(), StudioToolCallRequest{
		WinGen:         1,
		ConversationID: "conv-ws",
		ToolName:       "web_search",
		Arguments:      json.RawMessage(`{"query":"golang"}`),
	})
	if err != nil || wsRes.IsError || len(wsRes.Content) == 0 || !strings.Contains(wsRes.Content[0].Text, "https://go.dev/blog") {
		t.Fatalf("@builtin/websearch web_search failed: res=%+v err=%v", wsRes, err)
	}
	if sup.lastSpec.Command != "" {
		t.Fatalf("@builtin/websearch MUST NOT spawn any subprocess, got %q", sup.lastSpec.Command)
	}

	// Upsert stdio server with SecretEnvMap -> verify secret injected ONLY in child memory Env, NEVER in JSON file or argv!
	st, err := hub.UpsertServer(context.Background(), ports.MCPServerConfig{
		ServerID:     "github-stdio",
		Name:         "GitHub MCP",
		Kind:         ports.MCPServerKindStdio,
		Enabled:      true,
		Command:      "mcp-github",
		Args:         []string{"--stdio"},
		SecretEnvMap: map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "github-pat-ref"},
		ToolSafety:   map[string]ports.MCPToolSafety{"repo_read": ports.SafetyReadSafe},
	})
	if err != nil || !st.Connected {
		t.Fatalf("UpsertServer stdio failed: st=%+v err=%v", st, err)
	}

	rawJSON, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile mcp_servers.json: %v", err)
	}
	if bytes.Contains(rawJSON, []byte(secretToken)) {
		t.Fatalf("PLAINTEXT SECRET LEAKED INTO mcp_servers.json:\n%s", string(rawJSON))
	}
	for _, arg := range sup.lastSpec.Args {
		if strings.Contains(arg, secretToken) {
			t.Fatalf("PLAINTEXT SECRET LEAKED INTO SUBPROCESS ARGV: %v", sup.lastSpec.Args)
		}
	}
	foundInEnv := false
	for _, kv := range sup.lastSpec.Env {
		if kv == "GITHUB_PERSONAL_ACCESS_TOKEN="+secretToken {
			foundInEnv = true
		}
	}
	if !foundInEnv {
		t.Fatalf("expected secret from Vault[mcp_auth] injected into child Env")
	}

	// Verify tool safety classification: repo_read -> SafetyReadSafe, repo_push -> Fail-Closed SafetyWriteExec!
	writeTools := hub.WriteToolNames()
	if len(writeTools) != 1 || writeTools[0] != "repo_push" {
		t.Fatalf("expected only repo_push classified as SafetyWriteExec, got %v", writeTools)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
