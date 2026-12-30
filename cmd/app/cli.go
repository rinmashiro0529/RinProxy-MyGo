package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/gateway/cli_launcher"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/gateway/flight_recorder"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
	"cpa-quota-mygo/internal/platform/paths"
	"cpa-quota-mygo/internal/platform/proc"
	"cpa-quota-mygo/internal/platform/secret"
)

type cliCmdKind uint8

const (
	cmdNone cliCmdKind = iota
	cmdGateway
	cmdFlightRecorder
	cmdStatus
	cmdLaunchTool
	cmdMCPGrant
	cmdFutureDisabled
	cmdInvalidUsage
)

const localDefaultCLIVirtualKeyID = "vk-local-cli"

type cliCommand struct {
	kind         cliCmdKind
	addr         string
	addrExplicit bool
	action       string
	tool         cli_launcher.ToolKind
	toolArgs     []string
	mcpGrant     mcpGrantCLIFlags
	errReason    string
}

type cliEnv struct {
	DataDir          string
	ConfigDir        string
	SessionBaseDir   string
	Vault            ports.SecretStore
	Supervisor       ports.ProcessSupervisor
	Stdin            io.Reader
	Stdout           io.Writer
	Stderr           io.Writer
	GatewayStartedCh chan<- string
}

func parseSubcommand(exe string, args []string) (cliCommand, bool) {
	if os.Getenv("MYGO_GENERATE") != "" || len(args) == 0 {
		return cliCommand{}, false
	}
	first := args[0]
	if first == "--cpa-preview-helper" {
		return cliCommand{}, false
	}

	if first == "--gateway" {
		addr, explicit, ok := parseAddrFlag(args[1:])
		if !ok {
			return cliCommand{kind: cmdInvalidUsage, errReason: "invalid --gateway arguments"}, true
		}
		return cliCommand{kind: cmdGateway, addr: addr, addrExplicit: explicit}, true
	}
	if strings.HasPrefix(first, "--gateway=") {
		addr := strings.TrimSpace(strings.TrimPrefix(first, "--gateway="))
		if addr == "" {
			return cliCommand{kind: cmdInvalidUsage, errReason: "empty --gateway address"}, true
		}
		return cliCommand{kind: cmdGateway, addr: addr, addrExplicit: true}, true
	}

	base := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe")
	tokens := args
	explicitCPA := base == "cpa"
	if first == "cpa" {
		explicitCPA = true
		tokens = args[1:]
	}

	if len(tokens) == 0 {
		if explicitCPA {
			return cliCommand{kind: cmdInvalidUsage, errReason: "usage: cpa <gateway|status|flight-recorder|mcp|codex|claude|gemini|opencode|run>"}, true
		}
		return cliCommand{}, false
	}

	sub := tokens[0]
	rest := tokens[1:]

	switch sub {
	case "gateway":
		addr, explicit, ok := parseAddrFlag(rest)
		if !ok {
			return cliCommand{kind: cmdInvalidUsage, errReason: "usage: cpa gateway [--addr 127.0.0.1:8317]"}, true
		}
		return cliCommand{kind: cmdGateway, addr: addr, addrExplicit: explicit}, true

	case "flight-recorder":
		action := "status"
		if len(rest) > 0 {
			action = strings.ToLower(strings.TrimSpace(rest[0]))
		}
		switch action {
		case "status", "on", "off", "shred":
			if len(rest) > 1 {
				return cliCommand{kind: cmdInvalidUsage, errReason: "usage: cpa flight-recorder <status|on|off|shred>"}, true
			}
			return cliCommand{kind: cmdFlightRecorder, action: action}, true
		default:
			return cliCommand{kind: cmdInvalidUsage, errReason: "usage: cpa flight-recorder <status|on|off|shred>"}, true
		}

	case "status":
		addr, explicit, ok := parseAddrFlag(rest)
		if !ok {
			return cliCommand{kind: cmdInvalidUsage, errReason: "usage: cpa status [--addr 127.0.0.1:8317]"}, true
		}
		return cliCommand{kind: cmdStatus, addr: addr, addrExplicit: explicit}, true

	case "codex", "claude", "gemini", "opencode", "run":
		return cliCommand{
			kind:     cmdLaunchTool,
			tool:     cli_launcher.ToolKind(sub),
			toolArgs: append([]string(nil), rest...),
		}, true

	case "mcp":
		if !explicitCPA && len(rest) == 1 && rest[0] == "grant" {
			return cliCommand{kind: cmdFutureDisabled, action: sub}, true
		}
		flags, reason, ok := parseMCPSubcommand(rest)
		if !ok {
			return cliCommand{kind: cmdInvalidUsage, errReason: reason}, true
		}
		return cliCommand{kind: cmdMCPGrant, mcpGrant: flags}, true

	case "doctor", "quota", "accounts", "usage", "admin":
		return cliCommand{kind: cmdFutureDisabled, action: sub}, true
	}

	if explicitCPA {
		return cliCommand{kind: cmdInvalidUsage, errReason: fmt.Sprintf("unknown cpa subcommand %q", sub)}, true
	}
	return cliCommand{}, false
}

func parseAddrFlag(args []string) (string, bool, bool) {
	addr, _ := resolveConfiguredListenAddr()
	explicit := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--addr" {
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", false, false
			}
			addr = strings.TrimSpace(args[i+1])
			explicit = true
			i++
			continue
		}
		if strings.HasPrefix(a, "--addr=") {
			v := strings.TrimSpace(strings.TrimPrefix(a, "--addr="))
			if v == "" {
				return "", false, false
			}
			addr = v
			explicit = true
			continue
		}
		return "", false, false
	}
	return addr, explicit, true
}

func executeCLIWithSignals(cmd cliCommand, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return executeCLICommand(ctx, cmd, cliEnv{
		Stdin:  os.Stdin,
		Stdout: stdout,
		Stderr: stderr,
	})
}

func (e *cliEnv) resolveDefaults() error {
	if e.Stdin == nil {
		e.Stdin = os.Stdin
	}
	if e.Stdout == nil {
		e.Stdout = os.Stdout
	}
	if e.Stderr == nil {
		e.Stderr = os.Stderr
	}
	if e.DataDir == "" {
		if envDir := strings.TrimSpace(os.Getenv("CPA_DATA_DIR")); envDir != "" {
			e.DataDir = envDir
		} else {
			d, err := paths.DataDir()
			if err != nil {
				return err
			}
			e.DataDir = d
		}
	}
	if e.ConfigDir == "" {
		if envCfg := strings.TrimSpace(os.Getenv("CPA_CONFIG_DIR")); envCfg != "" {
			e.ConfigDir = envCfg
		} else if cfg, err := os.UserConfigDir(); err == nil {
			e.ConfigDir = cfg
		}
	}
	if e.Vault == nil {
		var vs secret.Store
		if e.ConfigDir != "" {
			vs.Dir = filepath.Join(e.ConfigDir, "CPAQuota.vault")
		}
		e.Vault = vs
	}
	if e.Supervisor == nil {
		e.Supervisor = proc.NewSupervisor()
	}
	if e.SessionBaseDir == "" {
		e.SessionBaseDir = filepath.Join(os.TempDir(), "cpa-cli-sessions")
	}
	return nil
}

func executeCLICommand(ctx context.Context, cmd cliCommand, env cliEnv) int {
	if cmd.StderrWriter(&env) != nil && cmd.kind == cmdInvalidUsage {
		_, _ = fmt.Fprintln(cmd.StderrWriter(&env), cmd.errReason)
		return 2
	}
	if cmd.kind == cmdFutureDisabled {
		_, _ = fmt.Fprintf(cmd.StderrWriter(&env), "subcommand %q not yet enabled\n", cmd.action)
		return 2
	}
	if err := env.resolveDefaults(); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa: environment unavailable: %v\n", err)
		return 1
	}

	switch cmd.kind {
	case cmdGateway:
		return runHeadlessGateway(ctx, cmd.addr, cmd.addrExplicit, env)
	case cmdFlightRecorder:
		return runFlightRecorderCLI(ctx, cmd.action, env)
	case cmdStatus:
		return runStatusCLI(ctx, cmd.addr, cmd.addrExplicit, env)
	case cmdLaunchTool:
		return runZeroPollutionToolCLI(ctx, cmd.tool, cmd.toolArgs, env)
	case cmdMCPGrant:
		return runMCPGrantCLI(ctx, cmd.mcpGrant, env)
	default:
		return 2
	}
}

func (c cliCommand) StderrWriter(env *cliEnv) io.Writer {
	if env != nil && env.Stderr != nil {
		return env.Stderr
	}
	return os.Stderr
}

func runHeadlessGateway(ctx context.Context, addr string, addrExplicit bool, env cliEnv) int {
	openCtx := context.WithoutCancel(ctx)
	chatStore, err := storage.Open(openCtx, env.DataDir, storage.Options{})
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa gateway: open state store failed: %v\n", err)
		return 1
	}
	defer chatStore.Close()

	var connPrefs preferences
	if env.ConfigDir != "" {
		connPrefs.file = filepath.Join(env.ConfigDir, "CPAQuota.connection.json")
	}

	rt, err := openGatewayRuntime(openCtx, env.DataDir, chatStore, env.Vault, connPrefs)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa gateway: open telemetry runtime failed: %v\n", err)
		return 1
	}

	if err := rt.StartHeadless(openCtx, addr, addrExplicit); err != nil {
		_ = rt.Close(context.Background())
		_, _ = fmt.Fprintf(env.Stderr, "cpa gateway: listen %s failed: %v\n", addr, err)
		return 1
	}

	grantCtrl, _ := startMCPGrantControlServer(mcpGrantControlConfig{
		DataDir:  env.DataDir,
		Headless: true,
	})

	bound := rt.Edge.BoundAddr()
	if env.GatewayStartedCh != nil {
		select {
		case env.GatewayStartedCh <- bound:
		default:
		}
	}

	<-ctx.Done()

	if grantCtrl != nil {
		_ = grantCtrl.Close()
	}

	// Graceful drain sequence: BeginDrain() -> Drain(10s) -> Shutdown HTTP & flush stores.
	rt.Edge.InFlight().BeginDrain()
	drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_ = rt.Edge.InFlight().Drain(drainCtx)
	_ = rt.ShutdownHTTP(drainCtx)
	cancel()

	_ = rt.Close(context.Background())
	return 0
}

func runFlightRecorderCLI(ctx context.Context, action string, env cliEnv) int {
	telStore, err := telemetry.Open(ctx, env.DataDir, telemetry.StoreOptions{})
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa flight-recorder: open telemetry.db failed: %v\n", err)
		return 1
	}
	defer telStore.Close()

	aead := secret.NewAEADEnvelope(env.Vault)
	defer aead.Close()

	fr, err := flight_recorder.New(ctx, flight_recorder.Config{
		Persistence: flight_recorder.NewTelemetryPersistence(telStore),
		Cipher:      aead,
	})
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa flight-recorder: init failed: %v\n", err)
		return 1
	}
	defer fr.Close()

	switch action {
	case "status":
	case "on":
		if err := fr.SetEnabled(ctx, true); err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "cpa flight-recorder on failed: %v\n", err)
			return 1
		}
	case "off":
		if err := fr.SetEnabled(ctx, false); err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "cpa flight-recorder off failed: %v\n", err)
			return 1
		}
	case "shred":
		if err := fr.CryptoShred(ctx); err != nil {
			_, _ = fmt.Fprintf(env.Stderr, "cpa flight-recorder shred failed: %v\n", err)
			return 1
		}
	}

	st := fr.Status()
	out := map[string]any{
		"action":           action,
		"enabled":          st.Enabled,
		"shredding":        st.Shredding,
		"disabledReason":   st.DisabledReason,
		"dekGeneration":    st.DEKGeneration,
		"enqueued":         st.Enqueued,
		"persisted":        st.Persisted,
		"droppedQueueFull": st.DroppedQueueFull,
		"sealFailures":     st.SealFailures,
	}
	enc := json.NewEncoder(env.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func runStatusCLI(ctx context.Context, addr string, addrExplicit bool, env cliEnv) int {
	if addr == "" {
		addr, _ = resolveConfiguredListenAddr()
	}
	addr = resolveEffectiveClientGatewayAddr(ctx, env.DataDir, addr, addrExplicit)

	type ledgerDigest struct {
		Available                 bool   `json:"available"`
		LedgerCorrupt             bool   `json:"ledgerCorrupt"`
		Diagnostic                string `json:"diagnostic,omitempty"`
		SettledCount              int64  `json:"settledCount"`
		ReleasedCount             int64  `json:"releasedCount"`
		InterruptedUnsettledCount int64  `json:"interruptedUnsettledCount"`
		SettledActualMicros       int64  `json:"settledActualMicros"`
		LedgerCostTotalMicros     int64  `json:"ledgerCostTotalMicros"`
	}

	report := struct {
		GatewayReachable bool               `json:"gatewayReachable"`
		GatewayAddr      string             `json:"gatewayAddr"`
		Health           *edge.HealthReport `json:"health,omitempty"`
		Ledger           ledgerDigest       `json:"ledger"`
	}{
		GatewayAddr: addr,
	}

	client := &http.Client{Timeout: 1500 * time.Millisecond}
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if reqErr == nil {
		req.Host = addr
		if resp, doErr := client.Do(req); doErr == nil {
			var h edge.HealthReport
			if resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&h) == nil {
				report.GatewayReachable = true
				report.Health = &h
			}
			_ = resp.Body.Close()
		}
	}

	telDBFile := filepath.Join(env.DataDir, "telemetry.db")
	telSentinel := filepath.Join(env.DataDir, "telemetry.db.sentinel")
	_, errDB := os.Stat(telDBFile)
	_, errSent := os.Stat(telSentinel)
	if errDB == nil || errSent == nil {
		if telStore, err := telemetry.Open(ctx, env.DataDir, telemetry.StoreOptions{ReadPoolConns: 2}); err == nil {
			audit := telStore.StartupAudit()
			report.Ledger.Available = !telStore.LedgerCorruptOrMissing()
			report.Ledger.LedgerCorrupt = telStore.LedgerCorruptOrMissing()
			report.Ledger.Diagnostic = audit.Diagnostic
			if !telStore.LedgerCorruptOrMissing() {
				if usage, qErr := telStore.QueryVirtualKeyUsage(ctx, "", 0, 0); qErr == nil {
					report.Ledger.SettledCount = usage.SettledCount
					report.Ledger.ReleasedCount = usage.ReleasedCount
					report.Ledger.InterruptedUnsettledCount = usage.InterruptedUnsettledCount
					report.Ledger.SettledActualMicros = usage.SettledActualMicros
					report.Ledger.LedgerCostTotalMicros = usage.LedgerCostTotalMicros
				}
			}
			_ = telStore.Close()
		}
	}

	enc := json.NewEncoder(env.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}

func runZeroPollutionToolCLI(ctx context.Context, tool cli_launcher.ToolKind, toolArgs []string, env cliEnv) int {
	// Step 1: Always sweep dead-PID orphan workdirs before launching.
	_, _ = env.Supervisor.SweepOrphanWorkdirs(env.SessionBaseDir)

	launcher, err := cli_launcher.New(env.Supervisor)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa %s: init launcher failed: %v\n", tool, err)
		return 1
	}

	origin := strings.TrimSpace(os.Getenv("CPA_GATEWAY_ORIGIN"))
	if origin == "" {
		if envAddr, explicitEnv := resolveConfiguredListenAddr(); explicitEnv {
			origin = "http://" + envAddr
		} else if rec, ok := readRecordedGatewayAddr(env.DataDir); ok && isActiveGatewayAt(ctx, rec) {
			origin = "http://" + rec
		} else {
			origin = cli_launcher.DefaultGatewayOrigin
		}
	}
	scope := strings.TrimSpace(os.Getenv("CPA_SCOPE"))
	if scope == "" {
		if tool == cli_launcher.ToolRun {
			scope = cli_launcher.DefaultScope
		} else {
			scope = string(tool)
		}
	}

	vkSecret := strings.TrimSpace(os.Getenv("CPA_VIRTUAL_KEY"))
	if vkSecret == "" {
		vkSecret = ensureLocalDefaultCLIVirtualKey(ctx, env)
	}

	workDir, _ := os.Getwd()
	sess, err := launcher.Launch(context.WithoutCancel(ctx), cli_launcher.LaunchRequest{
		Tool:           tool,
		Args:           toolArgs,
		GatewayOrigin:  origin,
		Scope:          scope,
		VirtualKey:     vkSecret,
		WorkDir:        workDir,
		SessionBaseDir: env.SessionBaseDir,
		Stdin:          env.Stdin,
		Stdout:         env.Stdout,
		Stderr:         env.Stderr,
		SweepOrphans:   false, // Already swept above via Supervisor.SweepOrphanWorkdirs
	})
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa %s: launch failed: %v\n", tool, err)
		return 1
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- sess.Wait()
	}()

	select {
	case waitErr := <-waitDone:
		return exitCodeFromWaitErr(waitErr)
	case <-ctx.Done():
		_ = sess.Terminate(5 * time.Second)
		waitErr := <-waitDone
		code := exitCodeFromWaitErr(waitErr)
		if code == 0 {
			return 130
		}
		return code
	}
}

func ensureLocalDefaultCLIVirtualKey(ctx context.Context, env cliEnv) string {
	if env.Vault != nil {
		if raw, err := env.Vault.Get(ports.SubAuth, localDefaultCLIVirtualKeyID); err == nil && len(raw) > 0 {
			s := strings.TrimSpace(string(raw))
			clear(raw)
			if s != "" {
				return s
			}
		}
	}
	chatStore, err := storage.Open(ctx, env.DataDir, storage.Options{})
	if err != nil {
		return ""
	}
	defer chatStore.Close()

	gw := app.NewGatewayWorkspace(nil, chatStore, nil, env.Vault)
	res, err := gw.UpsertVirtualKey(ctx, app.UpsertVirtualKeyRequest{
		VirtualKeyID:          localDefaultCLIVirtualKeyID,
		Name:                  "Local CLI Default Key",
		Scope:                 "*",
		PrimaryTier:           string(ports.BillingTier0Subscription),
		SpilloverPolicy:       string(ports.SpilloverFailClosed),
		FlightRecorderEnabled: true,
		Enabled:               true,
		RotateSecret:          true,
	})
	if err != nil {
		return ""
	}
	return res.GeneratedSecret
}

func exitCodeFromWaitErr(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ProcessState != nil {
		if code := exitErr.ExitCode(); code > 0 {
			return code
		}
	}
	return 1
}
