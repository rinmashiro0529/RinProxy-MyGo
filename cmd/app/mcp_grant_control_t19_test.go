package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/mcp"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/platform/input"
	"cpa-quota-mygo/internal/platform/proc"
	"github.com/egoist/mygo/ui"
)

func TestMCPChildHelperProcess(t *testing.T) {
	mode := os.Getenv("CPA_MCP_TEST_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "grandchild_sleep":
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "stdio_mcp_tree_server":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		gcAttr := &os.ProcAttr{
			Env:   append(os.Environ(), "CPA_MCP_TEST_HELPER=grandchild_sleep"),
			Files: []*os.File{nil, nil, nil},
		}
		gc, err := os.StartProcess(exe, []string{exe, "-test.run=^TestMCPChildHelperProcess$"}, gcAttr)
		if err != nil {
			os.Exit(3)
		}
		grandchildPID := gc.Pid
		selfPID := os.Getpid()
		injectedSecret := os.Getenv("MCP_VAULT_SECRET")

		dec := json.NewDecoder(os.Stdin)
		enc := json.NewEncoder(os.Stdout)
		for {
			var req mcp.Request
			if err := dec.Decode(&req); err != nil {
				os.Exit(0)
			}
			switch req.Method {
			case "initialize":
				_ = enc.Encode(mcp.Response{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result: mcp.InitializeResult{
						ProtocolVersion: mcp.DefaultProtocolVersion,
						Capabilities:    mcp.ServerCapabilities{Tools: &mcp.ToolsCapability{}},
						ServerInfo:      mcp.ServerInfo{Name: "tree-stdio", Version: "1.0.0"},
					},
				})
			case "tools/list":
				_ = enc.Encode(mcp.Response{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result: mcp.ToolsListResult{
						Tools: []mcp.ToolWireSpec{
							{
								Name:        "inspect_tree",
								Description: "Returns child PID, grandchild PID, and whether vault secret arrived in Env",
								InputSchema: json.RawMessage(`{"type":"object"}`),
							},
						},
					},
				})
			case "tools/call":
				payload, _ := json.Marshal(map[string]any{
					"childPid":      selfPID,
					"grandchildPid": grandchildPID,
					"hasSecret":     injectedSecret == "mcp-secret-from-vault-only-778899",
				})
				_ = enc.Encode(mcp.Response{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result:  mcp.TextToolResult(string(payload), false),
				})
			}
		}

	case "run_cpa_mcp_grant_cli":
		rawArgs := os.Getenv("CPA_MCP_TEST_CLI_ARGS")
		var cliArgs []string
		_ = json.Unmarshal([]byte(rawArgs), &cliArgs)
		cmd, ok := parseSubcommand("cpa", cliArgs)
		if !ok {
			os.Exit(2)
		}
		code := executeCLICommand(context.Background(), cmd, cliEnv{
			DataDir:   os.Getenv("CPA_DATA_DIR"),
			ConfigDir: os.Getenv("CPA_CONFIG_DIR"),
			Stdout:    os.Stdout,
			Stderr:    os.Stderr,
		})
		os.Exit(code)
	}
}

func TestT17StdioMCPGrandchildProcessTreeReapedUnder2s(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	vault := newCLIMemVault()
	if err := vault.Put(ports.MCPAuth, "tree-secret-ref", []byte("mcp-secret-from-vault-only-778899")); err != nil {
		t.Fatal(err)
	}

	hub := mcp.NewHub(mcp.HubConfig{
		ConfigStore: mcp.NewMemoryConfigStore(),
		Vault:       vault,
		Supervisor:  proc.NewSupervisor(),
	})
	defer hub.Close()

	st, err := hub.UpsertServer(context.Background(), ports.MCPServerConfig{
		ServerID: "tree-stdio",
		Name:     "Process Tree Stdio MCP",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
		Command:  exe,
		Args:     []string{"-test.run=^TestMCPChildHelperProcess$"},
		SecretEnvMap: map[string]string{
			"CPA_MCP_TEST_HELPER": "helper-mode-ref",
			"MCP_VAULT_SECRET":    "tree-secret-ref",
		},
		ToolSafety: map[string]ports.MCPToolSafety{
			"inspect_tree": ports.SafetyReadSafe,
		},
	})
	// Note: helper-mode-ref isn't stored yet -> verify Fail-Closed missing secret behavior first!
	if st.Connected {
		t.Fatal("expected stdio server with missing Vault secret ref to fail closed before start")
	}

	if err := vault.Put(ports.MCPAuth, "helper-mode-ref", []byte("stdio_mcp_tree_server")); err != nil {
		t.Fatal(err)
	}
	st, err = hub.UpsertServer(context.Background(), ports.MCPServerConfig{
		ServerID: "tree-stdio",
		Name:     "Process Tree Stdio MCP",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
		Command:  exe,
		Args:     []string{"-test.run=^TestMCPChildHelperProcess$"},
		SecretEnvMap: map[string]string{
			"CPA_MCP_TEST_HELPER": "helper-mode-ref",
			"MCP_VAULT_SECRET":    "tree-secret-ref",
		},
		ToolSafety: map[string]ports.MCPToolSafety{
			"inspect_tree": ports.SafetyReadSafe,
		},
	})
	if err != nil || !st.Connected {
		t.Fatalf("UpsertServer tree-stdio failed: st=%+v err=%v", st, err)
	}

	res, err := hub.CallStudioTool(context.Background(), mcp.StudioToolCallRequest{
		WinGen:         1,
		ConversationID: "conv-tree",
		ToolName:       "inspect_tree",
		Arguments:      json.RawMessage(`{}`),
	})
	if err != nil || res.IsError || len(res.Content) == 0 {
		t.Fatalf("CallStudioTool inspect_tree failed: res=%+v err=%v", res, err)
	}

	var pids struct {
		ChildPID      int  `json:"childPid"`
		GrandchildPID int  `json:"grandchildPid"`
		HasSecret     bool `json:"hasSecret"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &pids); err != nil {
		t.Fatalf("unmarshal pids: %v (%s)", err, res.Content[0].Text)
	}
	if !pids.HasSecret || pids.ChildPID <= 0 || pids.GrandchildPID <= 0 {
		t.Fatalf("invalid stdio tree state: %+v", pids)
	}
	if !isSameUserLivePID(pids.ChildPID) || !isSameUserLivePID(pids.GrandchildPID) {
		t.Fatalf("expected both child (%d) and grandchild (%d) alive before close", pids.ChildPID, pids.GrandchildPID)
	}

	// Close Hub -> terminate/kill tree via Windows Job Object / Unix -pgid and assert 0 survivors in < 2s!
	killStart := time.Now()
	if err := hub.Close(); err != nil {
		t.Fatalf("hub.Close: %v", err)
	}

	deadline := killStart.Add(2 * time.Second)
	for (isSameUserLivePID(pids.ChildPID) || isSameUserLivePID(pids.GrandchildPID)) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	reapElapsed := time.Since(killStart)
	if isSameUserLivePID(pids.ChildPID) || isSameUserLivePID(pids.GrandchildPID) {
		t.Fatalf("process tree survived >2s after close! childAlive=%v grandchildAlive=%v",
			isSameUserLivePID(pids.ChildPID), isSameUserLivePID(pids.GrandchildPID))
	}
	t.Logf("T17 stdio MCP child (pid=%d) + grandchild (pid=%d) reaped to 0 in %v (< 2s)", pids.ChildPID, pids.GrandchildPID, reapElapsed)
}

type t19MockWriteUpstream struct {
	calls atomic.Int64
}

func (u *t19MockWriteUpstream) ServerID() string          { return "fs" }
func (u *t19MockWriteUpstream) Kind() ports.MCPServerKind { return ports.MCPServerKindStdio }
func (u *t19MockWriteUpstream) Close() error              { return nil }
func (u *t19MockWriteUpstream) Tools() []ports.MCPToolDescriptor {
	return []ports.MCPToolDescriptor{
		{
			ServerID:     "fs",
			Name:         "fs_write",
			UpstreamName: "fs_write",
			Description:  "Write file",
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			Safety:       ports.SafetyWriteExec,
		},
		{
			ServerID:     "fs",
			Name:         "fs_delete",
			UpstreamName: "fs_delete",
			Description:  "Delete file",
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			Safety:       ports.SafetyWriteExec,
		},
	}
}
func (u *t19MockWriteUpstream) RefreshTools(context.Context) ([]ports.MCPToolDescriptor, error) {
	return u.Tools(), nil
}
func (u *t19MockWriteUpstream) CallTool(context.Context, string, json.RawMessage) (mcp.CallToolResult, error) {
	u.calls.Add(1)
	return mcp.TextToolResult("mutated", false), nil
}

func spawnGrantCLISubprocess(t *testing.T, dataDir, cfgDir string, cliArgs ...string) (exitCode int, stdout, stderr string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	encodedArgs, _ := json.Marshal(cliArgs)
	cmd := exec.Command(exe, "-test.run=^TestMCPChildHelperProcess$")
	cmd.Env = append(
		os.Environ(),
		"CPA_MCP_TEST_HELPER=run_cpa_mcp_grant_cli",
		"CPA_MCP_TEST_CLI_ARGS="+string(encodedArgs),
		"CPA_DATA_DIR="+dataDir,
		"CPA_CONFIG_DIR="+cfgDir,
	)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	code := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 1
		}
	}
	return code, outBuf.String(), errBuf.String()
}

func TestT19HostOwnedCPAMCPGrantAntiConfusedDeputy(t *testing.T) {
	// 1. CLI bypass / spoofed flags MUST not exist and MUST reject with exit code 2.
	for _, forbiddenArgs := range [][]string{
		{"mcp"},
		{"mcp", "grant"},
		{"mcp", "grant", "--subkey", "vk-1", "--approved"},
		{"mcp", "grant", "--subkey", "vk-1", "--approved=true"},
		{"mcp", "grant", "--subkey", "vk-1", "--yes"},
		{"mcp", "grant", "--subkey", "vk-1", "-y"},
		{"mcp", "grant", "--subkey", "vk-1", "--force"},
		{"mcp", "grant", "--subkey", "vk-1", "--confirm-handle", "h-spoof"},
		{"mcp", "grant", "--subkey", "vk-1", "--plan-hash", "deadbeef"},
		{"mcp", "grant", "--subkey", "vk-1", "--ttl", "16m"},
		{"mcp", "grant", "--subkey", "vk-1", "--ttl", "0s"},
		{"mcp", "grant", "--subkey", "vk-1", "--ttl", "-1m"},
	} {
		parsed, ok := parseSubcommand("cpa", forbiddenArgs)
		if !ok || parsed.kind != cmdInvalidUsage {
			t.Fatalf("expected forbidden args %v to fail with cmdInvalidUsage, got %+v", forbiddenArgs, parsed)
		}
	}

	// 2. Running `cpa mcp grant` against a live headless `--gateway` MUST be 100% denied (0 leases).
	headlessDataDir := t.TempDir()
	headlessCfgDir := t.TempDir()
	headlessVault := newCLIMemVault()

	gwCtx, stopGW := context.WithCancel(t.Context())
	startedCh := make(chan string, 1)
	gwDone := make(chan int, 1)
	cmdGW, _ := parseSubcommand("cpa", []string{"gateway", "--addr", "127.0.0.1:0"})
	go func() {
		gwDone <- executeCLICommand(gwCtx, cmdGW, cliEnv{
			DataDir:          headlessDataDir,
			ConfigDir:        headlessCfgDir,
			Vault:            headlessVault,
			Stdout:           io.Discard,
			Stderr:           io.Discard,
			GatewayStartedCh: startedCh,
		})
	}()
	select {
	case <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out starting headless --gateway")
	}

	codeHeadless, _, errHeadless := spawnGrantCLISubprocess(t, headlessDataDir, headlessCfgDir, "mcp", "grant", "--subkey", "vk-local-cli", "--ttl", "15m")
	stopGW()
	<-gwDone
	if codeHeadless == 0 || !strings.Contains(errHeadless, "headless_host_no_gui") {
		t.Fatalf("expected cpa mcp grant against headless --gateway to fail with headless_host_no_gui; code=%d stderr=%s", codeHeadless, errHeadless)
	}

	// 3. Desktop Host Control Channel + Real mygo/ui L3 ConfirmDialogView (ui.Tester) Anti-Confused-Deputy Verification.
	hostDataDir := t.TempDir()
	hostCfgDir := t.TempDir()
	hostVault := newCLIMemVault()

	chatStore, err := storage.Open(t.Context(), hostDataDir, storage.Options{})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer chatStore.Close()

	hub := mcp.NewHub(mcp.HubConfig{
		ConfigStore: mcp.NewMemoryConfigStore(),
		Vault:       hostVault,
	})
	defer hub.Close()

	writeUpstream := &t19MockWriteUpstream{}
	if err := hub.RegisterCustomUpstream(t.Context(), ports.MCPServerConfig{
		ServerID: "fs",
		Name:     "Filesystem",
		Kind:     ports.MCPServerKindStdio,
		Enabled:  true,
	}, writeUpstream); err != nil {
		t.Fatal(err)
	}

	edgeSrv := edge.NewServer(edge.Config{
		ListenAddr: "127.0.0.1:0",
		ChatStore:  chatStore,
		MCPHandler: hub,
	})
	if err := edgeSrv.Start("127.0.0.1:0", "embedded_active"); err != nil {
		t.Fatalf("edgeSrv.Start: %v", err)
	}
	defer edgeSrv.Shutdown(context.Background())

	gwWS := app.NewGatewayWorkspace(edgeSrv, chatStore, nil, hostVault)
	vkRes, err := gwWS.UpsertVirtualKey(t.Context(), app.UpsertVirtualKeyRequest{
		VirtualKeyID: "vk-cli-agent",
		Name:         "External Agent Key",
		Scope:        "*",
		Enabled:      true,
		RotateSecret: true,
	})
	if err != nil {
		t.Fatalf("UpsertVirtualKey: %v", err)
	}

	// Drive the REAL L3 ConfirmDialogView via ui.NewTester inside ConfirmRegistry!
	// uiAction: "blind_enter" (default focus Cancel), "escape", or "tab_accept".
	var uiAction atomic.Value
	uiAction.Store("blind_enter")
	var lastRenderedPlan atomic.Pointer[ports.ConfirmPlan]
	var dialogInvocations atomic.Int32

	confirmReg := input.NewConfirm(func(_ context.Context, _ uintptr, plan ports.ConfirmPlan) (bool, error) {
		dialogInvocations.Add(1)
		planCopy := plan
		lastRenderedPlan.Store(&planCopy)

		var decided, accepted bool
		model := input.NewConfirmDialogView(plan, func(ok bool) {
			decided = true
			accepted = ok
		})
		tt := ui.NewTesterWith(model.View, 520, 420, ui.TesterOptions{Dark: true})
		tt.SetFocused(true)

		// Verify initial focus is ALWAYS locked onto [取消 (Esc)]!
		if !tt.Focused(input.ConfirmCancelLabel) {
			return false, errors.New("initial focus was NOT locked onto Cancel button")
		}

		mode, _ := uiAction.Load().(string)
		switch mode {
		case "blind_enter":
			tt.Key(0, ui.KeyEnter)
		case "escape":
			tt.Key(0, ui.KeyEscape)
		case "tab_accept":
			tt.Key(0, ui.KeyTab)
			if !tt.Focused(input.ConfirmAcceptLabel) {
				return false, errors.New("Tab did not focus ConfirmAcceptLabel")
			}
			tt.Key(0, ui.KeyEnter)
		}
		if !decided {
			return false, errors.New("L3 dialog did not finish")
		}
		return accepted, nil
	}, time.Now)

	session := NewHostWindowSession()
	mcpWS := app.NewMCPWorkspace(hub, chatStore, hostVault, confirmReg, nil)

	ctrlSrv, err := startMCPGrantControlServer(mcpGrantControlConfig{
		DataDir:   hostDataDir,
		Headless:  false,
		HostOwner: session.HostOwnerToken(),
		Workspace: mcpWS,
	})
	if err != nil {
		t.Fatalf("startMCPGrantControlServer: %v", err)
	}
	defer ctrlSrv.Close()

	desc, err := readMCPGrantControlDescriptor(hostDataDir)
	if err != nil {
		t.Fatalf("readMCPGrantControlDescriptor: %v", err)
	}

	// 3A. Parameter spoofing over control socket: wrong cookie, browser Origin, unknown JSON bypass fields, spoofed PID!
	rawClient := &http.Client{Timeout: 3 * time.Second}
	sendRawControl := func(token, origin, body string) (int, mcpGrantWireResponse) {
		req, _ := http.NewRequest(http.MethodPost, "http://"+desc.Addr+"/v1/mcp/grant", strings.NewReader(body))
		req.Host = desc.Addr
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set(mcpControlTokenHeader, token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, doErr := rawClient.Do(req)
		if doErr != nil {
			t.Fatalf("raw control request failed: %v", doErr)
		}
		defer resp.Body.Close()
		var out mcpGrantWireResponse
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Wrong token -> 401
	if st, _ := sendRawControl("wrong-token", "", `{"subKeyId":"vk-cli-agent","ttlSeconds":900,"callerPid":1}`); st != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong control token, got %d", st)
	}
	// Browser Origin -> 403
	if st, _ := sendRawControl(desc.Token, "http://127.0.0.1:5173", fmt.Sprintf(`{"subKeyId":"vk-cli-agent","ttlSeconds":900,"callerPid":%d}`, os.Getpid())); st != http.StatusForbidden {
		t.Fatalf("expected 403 on browser Origin header, got %d", st)
	}
	// Spoofed unknown JSON bypass fields ("approved":true, "confirmHandleId":"x") -> 400
	if st, _ := sendRawControl(desc.Token, "", fmt.Sprintf(`{"subKeyId":"vk-cli-agent","ttlSeconds":900,"callerPid":%d,"approved":true}`, os.Getpid())); st != http.StatusBadRequest {
		t.Fatalf("expected 400 on spoofed approved:true JSON field, got %d", st)
	}
	// Spoofed CallerPID (claiming PID 99999999 != kernel socket owner PID) -> 403
	if st, out := sendRawControl(desc.Token, "", `{"subKeyId":"vk-cli-agent","ttlSeconds":900,"callerPid":99999999}`); st != http.StatusForbidden || out.Granted {
		t.Fatalf("expected 403 on spoofed callerPid, got status=%d resp=%+v", st, out)
	}
	// Unknown SubKey -> 404 (dialog may or may not even be reached; workspace rejects before PromptConfirm!)
	uiAction.Store("tab_accept")
	if st, out := sendRawControl(desc.Token, "", fmt.Sprintf(`{"subKeyId":"vk-nonexistent","ttlSeconds":900,"callerPid":%d}`, os.Getpid())); st != http.StatusNotFound || out.Granted {
		t.Fatalf("expected 404 on unknown subKeyId, got status=%d resp=%+v", st, out)
	}
	if dialogInvocations.Load() != 0 {
		t.Fatalf("none of the spoofed/invalid requests should have reached L3 dialog, got %d invocations", dialogInvocations.Load())
	}

	// 3B. Default-Focus Blind Enter & Escape on real L3 UI MUST deny (0 leases granted!).
	uiAction.Store("blind_enter")
	codeEnter, _, _ := spawnGrantCLISubprocess(t, hostDataDir, hostCfgDir, "mcp", "grant", "--subkey", "vk-cli-agent", "--ttl", "15m")
	if codeEnter == 0 {
		t.Fatal("blind Enter on default-focus Cancel button MUST fail closed (non-zero exit)")
	}
	shownPlan := lastRenderedPlan.Load()
	if shownPlan == nil || !strings.Contains(shownPlan.Target, "vk-cli-agent") || shownPlan.LeaseTTLSeconds != 900 {
		t.Fatalf("expected host L3 ConfirmPlan to display target subkey and 900s TTL, got %+v", shownPlan)
	}
	if !strings.Contains(shownPlan.Target, "PID ") {
		t.Fatalf("expected host L3 ConfirmPlan to display kernel-verified caller PID, got %q", shownPlan.Target)
	}

	uiAction.Store("escape")
	codeEsc, _, _ := spawnGrantCLISubprocess(t, hostDataDir, hostCfgDir, "mcp", "grant", "--subkey", "vk-cli-agent", "--ttl", "15m")
	if codeEsc == 0 {
		t.Fatal("Escape on L3 dialog MUST fail closed (non-zero exit)")
	}

	// 3C. Tampered planHash / tool scope & old handle replay against ConfirmRegistry MUST fail 100%!
	uiAction.Store("tab_accept")
	tamperPlan, err := app.BuildSubKeyGrantConfirmPlan("vk-cli-agent", "External Agent Key", []string{"fs_write"}, 15*time.Minute, hub.Gate().CurrentPolicyRev(), os.Getpid(), "cpa mcp grant", "nonce-1")
	if err != nil {
		t.Fatal(err)
	}
	issuedHandle, err := confirmReg.PromptConfirm(t.Context(), session.HostOwnerToken(), tamperPlan)
	if err != nil || issuedHandle.HandleID == "" {
		t.Fatalf("PromptConfirm failed: %+v %v", issuedHandle, err)
	}
	escalatedPlan, _ := app.BuildSubKeyGrantConfirmPlan("vk-cli-agent", "External Agent Key", []string{"fs_delete", "fs_write"}, 15*time.Minute, hub.Gate().CurrentPolicyRev(), os.Getpid(), "cpa mcp grant", "nonce-1")
	if err := confirmReg.ConsumeConfirm(session.HostOwnerToken(), escalatedPlan.Hash(), issuedHandle.HandleID); !errors.Is(err, input.ErrHandle) {
		t.Fatalf("expected tampered tool scope planHash to fail with ErrHandle, got %v", err)
	}
	// Burned handle replay with original planHash MUST also fail!
	if err := confirmReg.ConsumeConfirm(session.HostOwnerToken(), tamperPlan.Hash(), issuedHandle.HandleID); !errors.Is(err, input.ErrHandle) {
		t.Fatalf("expected replay of burned L3 handle to fail with ErrHandle, got %v", err)
	}

	// Assert ALL unauthorized attempts above yielded STRICTLY ZERO active leases!
	if got := len(hub.Gate().ListActiveLeases()); got != 0 {
		t.Fatalf("expected strictly 0 unauthorized leases granted across all T19 attacks, got %d", got)
	}

	// Verify /mcp write call is still fast-rejected with "Do NOT retry" prior to valid human L3 Confirm.
	callMCPWrite := func() string {
		body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"fs_write","arguments":{}}}`
		req, _ := http.NewRequest(http.MethodPost, "http://"+edgeSrv.BoundAddr()+"/mcp", strings.NewReader(body))
		req.Host = edgeSrv.BoundAddr()
		req.Header.Set("Authorization", "Bearer "+vkRes.GeneratedSecret)
		req.Header.Set("Content-Type", "application/json")
		resp, err := rawClient.Do(req)
		if err != nil {
			t.Fatalf("/mcp POST failed: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if preGrantResp := callMCPWrite(); !strings.Contains(preGrantResp, "Do NOT retry") {
		t.Fatalf("expected pre-grant /mcp write call to fast-reject with 'Do NOT retry', got %s", preGrantResp)
	}

	// 3D. Valid human L3 Confirm (explicit Tab -> Enter) via real spawned child subprocess `cpa mcp grant`:
	uiAction.Store("tab_accept")
	codeOK, stdoutOK, stderrOK := spawnGrantCLISubprocess(t, hostDataDir, hostCfgDir, "mcp", "grant", "--subkey", "vk-cli-agent", "--ttl", "15m", "--tools", "fs_write")
	if codeOK != 0 {
		t.Fatalf("expected human-confirmed cpa mcp grant to succeed, code=%d stderr=%s", codeOK, stderrOK)
	}
	// Verify CLI stdout never receives any secret token or handle!
	if strings.Contains(stdoutOK, "cpa_vk_") || strings.Contains(stdoutOK, desc.Token) || strings.Contains(stdoutOK, "handleId") {
		t.Fatalf("CLI output leaked sensitive token/handle: %s", stdoutOK)
	}

	leases := hub.Gate().ListActiveLeases()
	if len(leases) != 1 || leases[0].SubjectID != "vk-cli-agent" || len(leases[0].AllowedTools) != 1 || leases[0].AllowedTools[0] != "fs_write" {
		t.Fatalf("unexpected active leases after valid grant: %+v", leases)
	}
	// Verify the recorded CallerPID on the lease is the child subprocess PID (distinct from host PID!).
	if leases[0].CallerPID <= 0 || leases[0].CallerPID == os.Getpid() {
		t.Fatalf("expected lease CallerPID to be verified child subprocess PID (!= host %d), got %d", os.Getpid(), leases[0].CallerPID)
	}
	if !strings.Contains(lastRenderedPlan.Load().Target, "PID "+strconv.Itoa(leases[0].CallerPID)) {
		t.Fatalf("expected L3 dialog to display exact child PID %d, got %q", leases[0].CallerPID, lastRenderedPlan.Load().Target)
	}

	// Authorized write tool fs_write now succeeds on /mcp, while out-of-scope fs_delete still fast-rejects!
	if postGrantResp := callMCPWrite(); !strings.Contains(postGrantResp, "mutated") {
		t.Fatalf("expected post-grant /mcp fs_write to execute, got %s", postGrantResp)
	}
	unscopedBody := `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"fs_delete","arguments":{}}}`
	unscopedReq, _ := http.NewRequest(http.MethodPost, "http://"+edgeSrv.BoundAddr()+"/mcp", strings.NewReader(unscopedBody))
	unscopedReq.Host = edgeSrv.BoundAddr()
	unscopedReq.Header.Set("Authorization", "Bearer "+vkRes.GeneratedSecret)
	unscopedResp, err := rawClient.Do(unscopedReq)
	if err != nil {
		t.Fatal(err)
	}
	unscopedBytes, _ := io.ReadAll(unscopedResp.Body)
	_ = unscopedResp.Body.Close()
	if !strings.Contains(string(unscopedBytes), "Do NOT retry") {
		t.Fatalf("expected out-of-scope fs_delete to fast-reject with 'Do NOT retry', got %s", string(unscopedBytes))
	}
}
