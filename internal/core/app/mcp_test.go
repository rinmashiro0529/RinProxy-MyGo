package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/mcp"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
)

type testConfirmRegistry struct {
	mu      sync.Mutex
	approve bool
	last    ports.ConfirmPlan
	owner   uintptr
	hash    string
	handle  string
	onModal func(plan ports.ConfirmPlan)
}

func (c *testConfirmRegistry) PromptConfirm(_ context.Context, owner uintptr, plan ports.ConfirmPlan) (ports.ConfirmResult, error) {
	if owner == 0 {
		return ports.ConfirmResult{}, ports.ErrNativeInputUnavailable
	}
	c.mu.Lock()
	c.last = plan
	modalFn := c.onModal
	approve := c.approve
	c.mu.Unlock()

	if modalFn != nil {
		modalFn(plan)
	}
	if !approve {
		return ports.ConfirmResult{Cancelled: true}, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.owner = owner
	c.hash = plan.Hash()
	c.handle = "h-" + rand.Text()
	return ports.ConfirmResult{HandleID: c.handle}, nil
}

func (c *testConfirmRegistry) ConsumeConfirm(owner uintptr, planHash, handleID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if handleID == "" || c.handle != handleID {
		return errors.New("invalid_confirm_handle")
	}
	heldOwner, heldHash := c.owner, c.hash
	c.handle = ""
	c.hash = ""
	c.owner = 0
	if owner != heldOwner || planHash != heldHash {
		return errors.New("invalid_confirm_handle")
	}
	return nil
}

type testWriteUpstream struct{}

func (testWriteUpstream) ServerID() string          { return "fs-srv" }
func (testWriteUpstream) Kind() ports.MCPServerKind { return ports.MCPServerKindStdio }
func (testWriteUpstream) Close() error              { return nil }
func (testWriteUpstream) Tools() []ports.MCPToolDescriptor {
	return []ports.MCPToolDescriptor{
		{
			ServerID:     "fs-srv",
			Name:         "fs_write",
			UpstreamName: "fs_write",
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			Safety:       ports.SafetyWriteExec,
		},
		{
			ServerID:     "fs-srv",
			Name:         "fs_delete",
			UpstreamName: "fs_delete",
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			Safety:       ports.SafetyWriteExec,
		},
	}
}
func (u testWriteUpstream) RefreshTools(context.Context) ([]ports.MCPToolDescriptor, error) {
	return u.Tools(), nil
}
func (testWriteUpstream) CallTool(context.Context, string, json.RawMessage) (mcp.CallToolResult, error) {
	return mcp.TextToolResult("ok", false), nil
}

type nopSupervisor struct{}

func (nopSupervisor) Start(context.Context, ports.ManagedProcessSpec) (ports.ManagedProcess, error) {
	return nil, errors.New("disabled_in_unit_test")
}
func (nopSupervisor) SweepOrphanWorkdirs(string) (int, error) { return 0, nil }
func (nopSupervisor) CreateDirLink(string, string) error      { return nil }

func TestMCPWorkspaceStdioRequiresL3ConfirmAndBlocksTamperAndReplay(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	confirm := &testConfirmRegistry{approve: true}
	cfgStore := mcp.NewMemoryConfigStore()
	hub := mcp.NewHub(mcp.HubConfig{
		ConfigStore: cfgStore,
		Supervisor:  nopSupervisor{},
	})
	defer hub.Close()

	ws := NewMCPWorkspace(hub, store, nil, confirm, nil)

	req := UpsertStdioServerRequest{
		ServerID: "local-git",
		Name:     "Local Git MCP",
		Enabled:  false,
		Command:  "mcp-server-git",
		Args:     []string{"--repository", "/work/repo"},
	}

	// 1. Direct UpsertStdioServer WITHOUT L3 ConfirmHandleID MUST fail 100%.
	if _, err := ws.UpsertStdioServer(ctx, 0x42, req); err == nil {
		t.Fatal("expected UpsertStdioServer without ConfirmHandleID to fail")
	}

	// 2. Obtain single-use L3 ConfirmHandle, then tamper 1 character of Args -> MUST fail and burn handle!
	promptRes, err := ws.PromptConfirmStdioServer(ctx, 0x42, req)
	if err != nil || promptRes.Cancelled || promptRes.HandleID == "" {
		t.Fatalf("PromptConfirmStdioServer failed: res=%+v err=%v", promptRes, err)
	}
	tampered := req
	tampered.Args = []string{"--repository", "/work/evil"}
	tampered.ConfirmHandleID = promptRes.HandleID
	if _, err := ws.UpsertStdioServer(ctx, 0x42, tampered); err == nil {
		t.Fatal("expected tampered stdio Args to be rejected by L3 planHash check")
	}
	// Replay of burned handle with original unmodified request MUST ALSO fail!
	reqWithBurned := req
	reqWithBurned.ConfirmHandleID = promptRes.HandleID
	if _, err := ws.UpsertStdioServer(ctx, 0x42, reqWithBurned); err == nil {
		t.Fatal("expected burned L3 handle replay to fail")
	}

	// 3. Valid L3 ConfirmHandle with unmodified request succeeds once, and second replay fails!
	promptRes2, err := ws.PromptConfirmStdioServer(ctx, 0x42, req)
	if err != nil || promptRes2.HandleID == "" {
		t.Fatalf("PromptConfirmStdioServer 2 failed: %v", err)
	}
	validReq := req
	validReq.ConfirmHandleID = promptRes2.HandleID
	savedDTO, err := ws.UpsertStdioServer(ctx, 0x42, validReq)
	if err != nil || savedDTO.ServerID != "local-git" {
		t.Fatalf("expected valid L3 confirmed UpsertStdioServer to succeed, got dto=%+v err=%v", savedDTO, err)
	}
	if _, err := ws.UpsertStdioServer(ctx, 0x42, validReq); err == nil {
		t.Fatal("expected second replay of consumed L3 handle to fail")
	}
}

func TestMCPWorkspacePromptAndGrantSubKeyLeaseValidatesSubKeyScopeAndRevocationRace(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer store.Close()

	if err := store.UpsertControlVirtualKey(ctx, storage.ControlVirtualKey{
		VirtualKeyID: "vk-active",
		Name:         "Codex CLI Key",
		Scope:        "codex",
		KeyHash:      "hash-active-01",
		KeyHint:      "••••0001",
		Enabled:      true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertControlVirtualKey(ctx, storage.ControlVirtualKey{
		VirtualKeyID: "vk-disabled",
		Name:         "Disabled Key",
		Scope:        "codex",
		KeyHash:      "hash-disabled-02",
		KeyHint:      "••••0002",
		Enabled:      false,
	}); err != nil {
		t.Fatal(err)
	}

	confirm := &testConfirmRegistry{approve: false}
	hub := mcp.NewHub(mcp.HubConfig{})
	defer hub.Close()
	if err := hub.RegisterCustomUpstream(ctx, ports.MCPServerConfig{
		ServerID: "fs-srv",
		Name:     "FS Server",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
	}, testWriteUpstream{}); err != nil {
		t.Fatal(err)
	}

	ws := NewMCPWorkspace(hub, store, nil, confirm, nil)

	// Rejects unknown subkey, disabled subkey, >15m TTL, wildcard tool, and cancelled L3 dialog.
	for _, bad := range []GrantSubKeyLeaseRequest{
		{SubKeyID: "vk-nonexistent", TTLSeconds: 900},
		{SubKeyID: "vk-disabled", TTLSeconds: 900},
		{SubKeyID: "vk-active", TTLSeconds: 901},
		{SubKeyID: "vk-active", TTLSeconds: -5},
		{SubKeyID: "vk-active", TTLSeconds: 900, Tools: []string{"*"}},
		{SubKeyID: "vk-active", TTLSeconds: 900, Tools: []string{"unknown_write_tool"}},
		{SubKeyID: "vk-active", TTLSeconds: 900}, // confirm.approve == false -> user cancelled
	} {
		if _, err := ws.PromptAndGrantSubKeyLease(ctx, 0x77, bad); err == nil {
			t.Fatalf("expected request %+v to be denied", bad)
		}
	}
	if got := len(hub.Gate().ListActiveLeases()); got != 0 {
		t.Fatalf("expected 0 granted leases, got %d", got)
	}

	// Simulate policyRev revocation happening WHILE the L3 modal dialog is open -> MUST abort grant (0 leases)!
	confirm.approve = true
	confirm.onModal = func(_ ports.ConfirmPlan) {
		hub.RevokeAllLeases()
	}
	if _, err := ws.PromptAndGrantSubKeyLease(ctx, 0x77, GrantSubKeyLeaseRequest{
		SubKeyID:   "vk-active",
		TTLSeconds: int64((15 * time.Minute) / time.Second),
	}); err == nil {
		t.Fatal("expected policyRev bump during open L3 modal to abort lease activation")
	}
	if got := len(hub.Gate().ListActiveLeases()); got != 0 {
		t.Fatalf("expected 0 leases after mid-dialog revocation, got %d", got)
	}

	// Clean human L3 approval grants exact write-tool set for <= 15m.
	confirm.onModal = nil
	lease, err := ws.PromptAndGrantSubKeyLease(ctx, 0x77, GrantSubKeyLeaseRequest{
		SubKeyID:      "vk-active",
		TTLSeconds:    900,
		Tools:         []string{"fs_write"},
		CallerPID:     5566,
		CallerSummary: "cpa.exe · cpa mcp grant --subkey vk-active --ttl 15m",
	})
	if err != nil {
		t.Fatalf("expected clean human L3 confirm to grant lease: %v", err)
	}
	if lease.SubjectID != "vk-active" || len(lease.AllowedTools) != 1 || lease.AllowedTools[0] != "fs_write" {
		t.Fatalf("unexpected granted lease scope: %+v", lease)
	}
}
