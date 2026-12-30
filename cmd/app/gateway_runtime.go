package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/gateway/adapter_cpa"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/gateway/flight_recorder"
	"cpa-quota-mygo/internal/core/mcp"
	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
	"cpa-quota-mygo/internal/core/websearch"
	"cpa-quota-mygo/internal/platform/cpasdk"
	"cpa-quota-mygo/internal/platform/proc"
	"cpa-quota-mygo/internal/platform/secret"
)

const (
	fallbackLoopbackListenAddr = "127.0.0.1:18317"
	gatewayAddrFilename        = "gateway.addr"
)

type gatewayRuntime struct {
	dataRoot        string
	addrFileOwned   bool
	recordedAddr    string
	TelemetryStore  *telemetry.Store
	TelemetryWriter *telemetry.GroupCommitWriter
	AEAD            *secret.AEADEnvelope
	FlightRecorder  *flight_recorder.Recorder
	Driver          *cpasdk.Driver
	Adapter         *adapter_cpa.Adapter
	MCPHub          *mcp.Hub
	Edge            *edge.Server
	Workspace       *app.GatewayWorkspace
}

type connPrefLoader interface {
	Load() (ports.ConnectionPreferences, error)
}

func openGatewayRuntime(
	ctx context.Context,
	dataRoot string,
	chatStore *storage.ChatStore,
	vault ports.SecretStore,
	connPrefs connPrefLoader,
) (*gatewayRuntime, error) {
	telStore, err := telemetry.Open(ctx, dataRoot, telemetry.StoreOptions{})
	if err != nil {
		return nil, err
	}

	var telWriter *telemetry.GroupCommitWriter
	if !telStore.LedgerCorruptOrMissing() {
		telWriter = telemetry.NewGroupCommitWriter(telStore, telemetry.WriterOptions{})
	}

	aead := secret.NewAEADEnvelope(vault)
	fr, err := flight_recorder.New(ctx, flight_recorder.Config{
		Persistence: flight_recorder.NewTelemetryPersistence(telStore),
		Cipher:      aead,
	})
	if err != nil {
		if telWriter != nil {
			_ = telWriter.Close(ctx)
		}
		_ = aead.Close()
		_ = telStore.Close()
		return nil, err
	}

	rt := &gatewayRuntime{
		dataRoot:        dataRoot,
		TelemetryStore:  telStore,
		TelemetryWriter: telWriter,
		AEAD:            aead,
		FlightRecorder:  fr,
	}

	driver, err := cpasdk.NewDriver(cpasdk.RuntimeConfig{
		Name: "cpa-local-edge",
		CredentialLoader: func(loadCtx context.Context) ([]cpasdk.CredentialRecord, error) {
			return rt.loadCredentials(loadCtx, chatStore, vault, connPrefs), nil
		},
	})
	if err != nil {
		_ = rt.Close(ctx)
		return nil, err
	}
	rt.Driver = driver
	rt.Adapter = adapter_cpa.New(driver, adapter_cpa.Options{})

	cpaHostsFn := func() ([]string, error) {
		return collectConfiguredCPAHosts(context.Background(), chatStore, connPrefs), nil
	}
	wsChainsFn := func(cCtx context.Context) ([]string, []string) {
		if chatStore == nil {
			return nil, nil
		}
		cfg, found, readErr := chatStore.ReadWebSearchConfig(cCtx)
		if readErr != nil || !found {
			return nil, nil
		}
		return cfg.SearchChain, cfg.FetchChain
	}
	mcpGuard := netguard.NewGuard()
	mcpGuard.SetExcludedHosts(collectConfiguredCPAHosts(ctx, chatStore, connPrefs))
	wsRouter := websearch.NewRouter(
		websearch.DefaultRegistry(),
		vault,
		websearch.NewTransport(),
		websearch.NewCooldownTracker(time.Now),
		cpaHostsFn,
		time.Now,
	)
	rt.MCPHub = mcp.NewHub(mcp.HubConfig{
		ConfigStore:     mcp.NewFileConfigStore(filepath.Join(dataRoot, "mcp_servers.json")),
		Vault:           vault,
		Supervisor:      proc.NewSupervisor(),
		Guard:           mcpGuard,
		WebSearchRouter: wsRouter,
		WebSearchChains: wsChainsFn,
		Clock:           ports.SystemClock{},
	})
	_ = rt.MCPHub.ReloadServers(ctx)

	prefAddr, _ := resolveConfiguredListenAddr()
	rt.Edge = edge.NewServer(edge.Config{
		ListenAddr:      prefAddr,
		Adapter:         rt.Adapter,
		ChatStore:       chatStore,
		TelemetryStore:  telStore,
		TelemetryWriter: telWriter,
		FlightRecorder:  fr,
		MCPHandler:      rt.MCPHub,
	})
	rt.Workspace = app.NewGatewayWorkspace(rt.Edge, chatStore, telStore, vault)

	_ = rt.RefreshUpstream(ctx, chatStore, vault, connPrefs)
	return rt, nil
}

func collectConfiguredCPAHosts(ctx context.Context, chatStore *storage.ChatStore, connPrefs connPrefLoader) []string {
	seen := make(map[string]bool)
	var hosts []string
	addURL := func(raw string) {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return
		}
		h := strings.TrimSpace(u.Hostname())
		if h != "" && !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	if chatStore != nil {
		if nodes, err := chatStore.ListControlNodes(ctx); err == nil {
			for _, n := range nodes {
				addURL(n.BaseURL)
				for _, ip := range n.KnownIPs {
					ip = strings.TrimSpace(ip)
					if ip != "" && !seen[ip] {
						seen[ip] = true
						hosts = append(hosts, ip)
					}
				}
			}
		}
	}
	if connPrefs != nil {
		if p, err := connPrefs.Load(); err == nil {
			addURL(p.Saved)
			for _, pend := range p.Pending {
				addURL(pend)
			}
		}
	}
	return hosts
}

func (rt *gatewayRuntime) loadCredentials(
	ctx context.Context,
	chatStore *storage.ChatStore,
	vault ports.SecretStore,
	connPrefs connPrefLoader,
) []cpasdk.CredentialRecord {
	var out []cpasdk.CredentialRecord
	seenURLs := make(map[string]bool)

	readSecret := func(ns ports.Namespace, id string) string {
		if vault == nil || strings.TrimSpace(id) == "" {
			return ""
		}
		b, err := vault.Get(ns, id)
		if err != nil || len(b) == 0 {
			return ""
		}
		s := strings.TrimSpace(string(b))
		clear(b)
		if s != "" && rt.FlightRecorder != nil {
			rt.FlightRecorder.RegisterVaultSecrets(s)
		}
		return s
	}

	if chatStore != nil {
		if nodes, err := chatStore.ListControlNodes(ctx); err == nil {
			for _, n := range nodes {
				baseURL := strings.TrimRight(strings.TrimSpace(n.BaseURL), "/")
				if !n.Enabled || baseURL == "" {
					continue
				}
				apiKey := readSecret(ports.NodeSecret, n.InferenceSecretRef)
				if apiKey == "" {
					apiKey = readSecret(ports.Inference, baseURL)
				}
				out = append(out, cpasdk.CredentialRecord{
					ID:        n.NodeID,
					Provider:  n.Kind,
					AccountID: n.NodeID,
					BaseURL:   baseURL,
					APIKey:    apiKey,
				})
				seenURLs[baseURL] = true
			}
		}
	}

	if connPrefs != nil {
		if p, err := connPrefs.Load(); err == nil {
			saved := strings.TrimRight(strings.TrimSpace(p.Saved), "/")
			if saved != "" && !seenURLs[saved] {
				apiKey := readSecret(ports.Inference, saved)
				if apiKey != "" {
					out = append(out, cpasdk.CredentialRecord{
						ID:        "saved-primary",
						Provider:  "cpa",
						AccountID: "saved-primary",
						BaseURL:   saved,
						APIKey:    apiKey,
					})
					seenURLs[saved] = true
				}
			}
		}
	}

	if rt.Edge != nil {
		for u := range seenURLs {
			rt.Edge.SetHandledServer(u, true)
		}
	}
	if rt.MCPHub != nil {
		rt.MCPHub.Guard().SetExcludedHosts(collectConfiguredCPAHosts(ctx, chatStore, connPrefs))
	}
	return out
}

func (rt *gatewayRuntime) RefreshUpstream(
	ctx context.Context,
	chatStore *storage.ChatStore,
	vault ports.SecretStore,
	connPrefs connPrefLoader,
) error {
	if rt == nil || rt.Driver == nil {
		return nil
	}
	_ = rt.loadCredentials(ctx, chatStore, vault, connPrefs)
	err := rt.Driver.ReloadCredentials(ctx)
	if rt.Edge != nil {
		rt.Edge.InvalidateModelCache()
	}
	return err
}

func (rt *gatewayRuntime) ShutdownHTTP(ctx context.Context) error {
	if rt == nil || rt.Edge == nil {
		return nil
	}
	return rt.Edge.Shutdown(ctx)
}

func (rt *gatewayRuntime) Close(ctx context.Context) error {
	if rt == nil {
		return nil
	}
	rt.clearRecordedAddr()
	closeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var err error
	if rt.Edge != nil {
		err = errors.Join(err, rt.Edge.Shutdown(closeCtx))
	}
	if rt.MCPHub != nil {
		err = errors.Join(err, rt.MCPHub.Close())
	}
	if rt.Adapter != nil {
		err = errors.Join(err, rt.Adapter.Close())
	}
	if rt.FlightRecorder != nil {
		err = errors.Join(err, rt.FlightRecorder.Close())
	}
	if rt.AEAD != nil {
		err = errors.Join(err, rt.AEAD.Close())
	}
	if rt.TelemetryWriter != nil {
		err = errors.Join(err, rt.TelemetryWriter.Close(closeCtx))
	}
	if rt.TelemetryStore != nil {
		err = errors.Join(err, rt.TelemetryStore.Close())
	}
	return err
}

func normalizeLoopbackListenAddr(raw string, allowZeroPort bool) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if strings.HasPrefix(trimmed, "http://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			return "", false
		}
		trimmed = u.Host
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil || !domain.IsLoopbackHost(host) {
		return "", false
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 0 || p > 65535 || (!allowZeroPort && p == 0) {
		return "", false
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), true
}

func resolveConfiguredListenAddr() (addr string, explicitEnv bool) {
	for _, key := range []string{"CPA_GATEWAY_ADDR", "CPA_GATEWAY_ORIGIN"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			if norm, ok := normalizeLoopbackListenAddr(v, true); ok {
				return norm, true
			}
		}
	}
	return edge.DefaultListenAddr, false
}

func isActiveGatewayAt(ctx context.Context, addr string) bool {
	norm, ok := normalizeLoopbackListenAddr(addr, false)
	if !ok {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+norm+"/health", nil)
	if err != nil {
		return false
	}
	req.Host = norm
	client := &http.Client{Timeout: 300 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var h edge.HealthReport
	return json.NewDecoder(resp.Body).Decode(&h) == nil && h.Mode != ""
}

func readRecordedGatewayAddr(dataRoot string) (string, bool) {
	if strings.TrimSpace(dataRoot) == "" {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(dataRoot, gatewayAddrFilename))
	if err != nil {
		return "", false
	}
	return normalizeLoopbackListenAddr(string(b), false)
}

func resolveEffectiveClientGatewayAddr(ctx context.Context, dataRoot, addr string, addrExplicit bool) string {
	if addrExplicit {
		return addr
	}
	if rec, ok := readRecordedGatewayAddr(dataRoot); ok && isActiveGatewayAt(ctx, rec) {
		return rec
	}
	return addr
}

func (rt *gatewayRuntime) recordBoundAddr(addr string) {
	if rt == nil || strings.TrimSpace(rt.dataRoot) == "" {
		return
	}
	norm, ok := normalizeLoopbackListenAddr(addr, false)
	if !ok {
		return
	}
	p := filepath.Join(rt.dataRoot, gatewayAddrFilename)
	if err := os.WriteFile(p, []byte(norm+"\n"), 0o600); err == nil {
		rt.addrFileOwned = true
		rt.recordedAddr = norm
	}
}

func (rt *gatewayRuntime) clearRecordedAddr() {
	if rt == nil || !rt.addrFileOwned || strings.TrimSpace(rt.dataRoot) == "" {
		return
	}
	p := filepath.Join(rt.dataRoot, gatewayAddrFilename)
	if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) == rt.recordedAddr {
		_ = os.Remove(p)
	}
	rt.addrFileOwned = false
	rt.recordedAddr = ""
}

func (rt *gatewayRuntime) StartEmbeddedOrObserve(ctx context.Context) (bool, error) {
	if rt == nil || rt.Edge == nil {
		return false, errors.New("gateway runtime unavailable")
	}
	preferred, explicitEnv := resolveConfiguredListenAddr()
	if !explicitEnv {
		if rec, ok := readRecordedGatewayAddr(rt.dataRoot); ok && rec != preferred && isActiveGatewayAt(ctx, rec) {
			return rt.Edge.TryStartOrObserve(rec)
		}
	}
	listening, err := rt.Edge.TryStartOrObserve(preferred)
	if listening {
		rt.recordBoundAddr(rt.Edge.BoundAddr())
		return true, nil
	}
	if !explicitEnv && preferred == edge.DefaultListenAddr && !isActiveGatewayAt(ctx, preferred) {
		if fbListening, fbErr := rt.Edge.TryStartOrObserve(fallbackLoopbackListenAddr); fbListening {
			rt.recordBoundAddr(rt.Edge.BoundAddr())
			return true, nil
		} else if fbErr != nil {
			err = fbErr
		}
	}
	return false, err
}

func (rt *gatewayRuntime) StartHeadless(ctx context.Context, requestedAddr string, addrExplicit bool) error {
	if rt == nil || rt.Edge == nil {
		return errors.New("gateway runtime unavailable")
	}
	addr := requestedAddr
	if addr == "" {
		addr, _ = resolveConfiguredListenAddr()
	}
	err := rt.Edge.Start(addr, "headless_active")
	if err == nil {
		rt.recordBoundAddr(rt.Edge.BoundAddr())
		return nil
	}
	_, explicitEnv := resolveConfiguredListenAddr()
	if !addrExplicit && !explicitEnv && addr == edge.DefaultListenAddr && !isActiveGatewayAt(ctx, addr) {
		if fbErr := rt.Edge.Start(fallbackLoopbackListenAddr, "headless_active"); fbErr == nil {
			rt.recordBoundAddr(rt.Edge.BoundAddr())
			return nil
		}
	}
	return err
}
