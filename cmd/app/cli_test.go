package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

type cliMemVault struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newCLIMemVault() *cliMemVault {
	return &cliMemVault{data: make(map[string][]byte)}
}

func (m *cliMemVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[string(ns)+"\x00"+id]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *cliMemVault) Put(ns ports.Namespace, id string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[string(ns)+"\x00"+id] = append([]byte(nil), b...)
	return nil
}

func (m *cliMemVault) Delete(ns ports.Namespace, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := string(ns) + "\x00" + id
	if _, ok := m.data[k]; !ok {
		return ports.ErrNotFound
	}
	delete(m.data, k)
	return nil
}

type fakeManagedProc struct{}

func (fakeManagedProc) PID() int                      { return 4242 }
func (fakeManagedProc) Wait() error                   { return nil }
func (fakeManagedProc) Terminate(time.Duration) error { return nil }
func (fakeManagedProc) KillTree() error               { return nil }

type recordingSupervisor struct {
	sweepCalls atomic.Int32
	lastSpec   ports.ManagedProcessSpec
}

func (s *recordingSupervisor) Start(_ context.Context, spec ports.ManagedProcessSpec) (ports.ManagedProcess, error) {
	s.lastSpec = spec
	return fakeManagedProc{}, nil
}

func (s *recordingSupervisor) SweepOrphanWorkdirs(_ string) (int, error) {
	s.sweepCalls.Add(1)
	return 1, nil
}

func (s *recordingSupervisor) CreateDirLink(linkPath, _ string) error {
	return os.MkdirAll(linkPath, 0o700)
}

func TestHeadlessGatewayStatusFlightRecorderAndZeroPollutionCLI(t *testing.T) {
	dataDir := t.TempDir()
	cfgDir := t.TempDir()
	sessDir := t.TempDir()
	vault := newCLIMemVault()

	// 1) Start headless `--gateway` on ephemeral loopback port 127.0.0.1:0.
	gwCtx, stopGW := context.WithCancel(t.Context())
	startedCh := make(chan string, 1)
	gwExitCh := make(chan int, 1)
	var gwOut, gwErr bytes.Buffer

	cmdGW, ok := parseSubcommand("cpa-quota-mygo.exe", []string{"--gateway", "--addr", "127.0.0.1:0"})
	if !ok || cmdGW.kind != cmdGateway {
		t.Fatalf("failed parsing --gateway: %+v", cmdGW)
	}

	go func() {
		gwExitCh <- executeCLICommand(gwCtx, cmdGW, cliEnv{
			DataDir:          dataDir,
			ConfigDir:        cfgDir,
			Vault:            vault,
			Stdout:           &gwOut,
			Stderr:           &gwErr,
			GatewayStartedCh: startedCh,
		})
	}()

	var boundAddr string
	select {
	case boundAddr = <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for headless gateway startup; stderr=%s", gwErr.String())
	}

	// 2) Run `cpa status --addr <boundAddr>` while headless gateway is live.
	var statusOut, statusErr bytes.Buffer
	cmdStatus, _ := parseSubcommand("cpa", []string{"status", "--addr", boundAddr})
	if code := executeCLICommand(t.Context(), cmdStatus, cliEnv{
		DataDir:   dataDir,
		ConfigDir: cfgDir,
		Vault:     vault,
		Stdout:    &statusOut,
		Stderr:    &statusErr,
	}); code != 0 {
		t.Fatalf("cpa status exited %d: %s", code, statusErr.String())
	}
	var statusJSON struct {
		GatewayReachable bool `json:"gatewayReachable"`
		Ledger           struct {
			Available bool `json:"available"`
		} `json:"ledger"`
	}
	if err := json.Unmarshal(statusOut.Bytes(), &statusJSON); err != nil {
		t.Fatalf("invalid cpa status JSON: %v\n%s", err, statusOut.String())
	}
	if !statusJSON.GatewayReachable || !statusJSON.Ledger.Available {
		t.Fatalf("expected reachable gateway and healthy ledger: %s", statusOut.String())
	}

	// Stop headless gateway (simulating SIGINT/SIGTERM) -> verify BeginDrain -> Drain -> exit 0!
	stopGW()
	select {
	case code := <-gwExitCh:
		if code != 0 {
			t.Fatalf("headless gateway exited %d: %s", code, gwErr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("headless gateway hung on shutdown drain")
	}

	// 3) Run `cpa flight-recorder status|off|on|shred`.
	for _, step := range []struct {
		action  string
		wantEn  bool
		wantGen uint64
	}{
		{"status", true, 1},
		{"off", false, 0},
		{"on", true, 1},
		{"shred", true, 2},
	} {
		var frOut, frErr bytes.Buffer
		cmdFR, _ := parseSubcommand("cpa", []string{"flight-recorder", step.action})
		if code := executeCLICommand(t.Context(), cmdFR, cliEnv{
			DataDir:   dataDir,
			ConfigDir: cfgDir,
			Vault:     vault,
			Stdout:    &frOut,
			Stderr:    &frErr,
		}); code != 0 {
			t.Fatalf("flight-recorder %s exited %d: %s", step.action, code, frErr.String())
		}
		var parsed struct {
			Enabled       bool   `json:"enabled"`
			DEKGeneration uint64 `json:"dekGeneration"`
		}
		if err := json.Unmarshal(frOut.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.Enabled != step.wantEn {
			t.Fatalf("action=%s: enabled=%v want %v (%s)", step.action, parsed.Enabled, step.wantEn, frOut.String())
		}
		if step.wantGen > 0 && parsed.DEKGeneration != step.wantGen {
			t.Fatalf("action=%s: dekGeneration=%d want %d", step.action, parsed.DEKGeneration, step.wantGen)
		}
	}

	// 4) Run `cpa codex --model gpt-5`: verify SweepOrphanWorkdirs ran first,
	// virtual key minted & injected strictly via child Env, and ZERO secret in argv!
	sup := &recordingSupervisor{}
	var toolOut, toolErr bytes.Buffer
	cmdCodex, _ := parseSubcommand("cpa", []string{"codex", "--model", "gpt-5"})
	if code := executeCLICommand(t.Context(), cmdCodex, cliEnv{
		DataDir:        dataDir,
		ConfigDir:      cfgDir,
		SessionBaseDir: sessDir,
		Vault:          vault,
		Supervisor:     sup,
		Stdout:         &toolOut,
		Stderr:         &toolErr,
	}); code != 0 {
		t.Fatalf("cpa codex exited %d: %s", code, toolErr.String())
	}
	if sup.sweepCalls.Load() < 1 {
		t.Fatal("expected Supervisor.SweepOrphanWorkdirs to execute before launching CLI tool")
	}
	if sup.lastSpec.Command != "codex" || len(sup.lastSpec.Args) != 2 || sup.lastSpec.Args[0] != "--model" || sup.lastSpec.Args[1] != "gpt-5" {
		t.Fatalf("unexpected child argv: cmd=%q args=%v", sup.lastSpec.Command, sup.lastSpec.Args)
	}

	var injectedKey, injectedURL string
	for _, kv := range sup.lastSpec.Env {
		if v, ok := strings.CutPrefix(kv, "OPENAI_API_KEY="); ok {
			injectedKey = v
		}
		if v, ok := strings.CutPrefix(kv, "OPENAI_BASE_URL="); ok {
			injectedURL = v
		}
	}
	if !strings.HasPrefix(injectedKey, "cpa_vk_") {
		t.Fatalf("expected minted cpa_vk_ virtual key in child Env, got %q", injectedKey)
	}
	if injectedURL != "http://127.0.0.1:8317/s/codex/v1" {
		t.Fatalf("unexpected OPENAI_BASE_URL: %q", injectedURL)
	}
	for _, arg := range sup.lastSpec.Args {
		if strings.Contains(arg, injectedKey) || strings.Contains(arg, "cpa_vk_") {
			t.Fatalf("SECRET LEAKED INTO ARGV: %v", sup.lastSpec.Args)
		}
	}

	// Verify temporary session directory was cleaned up after child exit.
	leftovers, err := os.ReadDir(filepath.Clean(sessDir))
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("expected session directory cleaned up on exit, found %d items (%v)", len(leftovers), err)
	}
}

func TestRecordedGatewayAddrDiscoveryAndLoopbackGuard(t *testing.T) {
	if _, ok := normalizeLoopbackListenAddr("0.0.0.0:8317", false); ok {
		t.Fatal("expected non-loopback 0.0.0.0:8317 to be rejected")
	}
	if _, ok := normalizeLoopbackListenAddr("192.168.1.10:8317", false); ok {
		t.Fatal("expected LAN IP to be rejected")
	}
	if norm, ok := normalizeLoopbackListenAddr("http://127.0.0.1:18317", false); !ok || norm != "127.0.0.1:18317" {
		t.Fatalf("expected http://127.0.0.1:18317 normalized to 127.0.0.1:18317, got %q (%v)", norm, ok)
	}

	dataDir := t.TempDir()
	cfgDir := t.TempDir()
	vault := newCLIMemVault()

	gwCtx, stopGW := context.WithCancel(t.Context())
	startedCh := make(chan string, 1)
	gwExitCh := make(chan int, 1)

	cmdGW, _ := parseSubcommand("cpa", []string{"gateway", "--addr", "127.0.0.1:0"})
	go func() {
		gwExitCh <- executeCLICommand(gwCtx, cmdGW, cliEnv{
			DataDir:          dataDir,
			ConfigDir:        cfgDir,
			Vault:            vault,
			Stdout:           &bytes.Buffer{},
			Stderr:           &bytes.Buffer{},
			GatewayStartedCh: startedCh,
		})
	}()

	var boundAddr string
	select {
	case boundAddr = <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for gateway startup")
	}

	// Without passing --addr, `cpa status` discovers the active non-default port via <DataDir>/gateway.addr!
	var statusOut bytes.Buffer
	cmdStatus, _ := parseSubcommand("cpa", []string{"status"})
	if code := executeCLICommand(t.Context(), cmdStatus, cliEnv{
		DataDir:   dataDir,
		ConfigDir: cfgDir,
		Vault:     vault,
		Stdout:    &statusOut,
		Stderr:    &bytes.Buffer{},
	}); code != 0 {
		t.Fatalf("cpa status exited %d", code)
	}
	var parsed struct {
		GatewayReachable bool   `json:"gatewayReachable"`
		GatewayAddr      string `json:"gatewayAddr"`
	}
	if err := json.Unmarshal(statusOut.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.GatewayReachable || parsed.GatewayAddr != boundAddr {
		t.Fatalf("expected auto-discovered active gateway %q, got %+v", boundAddr, parsed)
	}

	stopGW()
	<-gwExitCh
	if _, err := os.Stat(filepath.Join(dataDir, gatewayAddrFilename)); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed after clean shutdown, got err=%v", gatewayAddrFilename, err)
	}
}

