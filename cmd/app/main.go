package main

import (
	"bytes"
	"context"
	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/transport"
	"cpa-quota-mygo/internal/core/websearch"
	"cpa-quota-mygo/internal/platform/desktop"
	"cpa-quota-mygo/internal/platform/input"
	"cpa-quota-mygo/internal/platform/paths"
	"cpa-quota-mygo/internal/platform/preview"
	"cpa-quota-mygo/internal/platform/secret"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	_ "modernc.org/sqlite"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--cpa-preview-helper" {
		if !preview.Supported() {
			os.Exit(1)
		}
		os.Exit(preview.RunHelper())
	}
	if handled, code := dispatchSubcommand(os.Args[0], os.Args[1:], os.Stderr); handled {
		os.Exit(code)
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	registry := app.NewOperationRegistry()
	defer registry.ChangeEpoch()

	session := NewHostWindowSession()
	var drainer InFlightDrainer = NoopDrainer{}

	var v secret.Store
	var prefs preferences
	var uiPrefs uiPreferences
	if root, e := os.UserConfigDir(); e == nil {
		v.Dir = filepath.Join(root, "CPAQuota.vault")
		prefs.file = filepath.Join(root, "CPAQuota.connection.json")
		uiPrefs.file = filepath.Join(root, "CPAQuota.ui.json")
	}

	mgmtInput := input.New(input.NativeDialog, time.Now, 2*time.Minute)
	adminSecretInput := input.NewAdminSecret(input.AdminSecretDialog, time.Now, 2*time.Minute)
	adminConfirmInput := input.NewConfirm(input.NativeConfirmDialog, time.Now)
	mcpConfirmInput := input.NewConfirm(input.NativeConfirmDialog, time.Now)
	mcpSecretInput := input.New(input.MCPSecretDialog, time.Now, 2*time.Minute)
	searchInput := input.NewSearch(input.SearchDialog, time.Now, 2*time.Minute)
	imageInput := input.NewAttachmentPool(input.AttachmentPoolOptions{Now: time.Now})

	session.RegisterRegistry(mgmtInput.InvalidateOwner, mgmtInput.Reset)
	session.RegisterRegistry(adminSecretInput.InvalidateOwner, adminSecretInput.Reset)
	session.RegisterRegistry(adminConfirmInput.InvalidateOwner, adminConfirmInput.Reset)
	session.RegisterRegistry(mcpConfirmInput.InvalidateOwner, mcpConfirmInput.Reset)
	session.RegisterRegistry(mcpSecretInput.InvalidateOwner, mcpSecretInput.Reset)
	session.RegisterRegistry(searchInput.InvalidateOwner, searchInput.Reset)
	session.RegisterRegistry(imageInput.InvalidateOwner, imageInput.Reset)

	root, err := paths.DataDir()
	if err != nil {
		log.Fatal("chat data directory unavailable")
	}
	store, err := storage.Open(context.Background(), root, storage.Options{})
	if err != nil {
		log.Fatal("chat storage unavailable")
	}
	if _, migErr := prefs.MigrateLegacy(context.Background(), store, v); migErr != nil {
		log.Print("legacy connection migration deferred")
	}

	clock := ports.SystemClock{}
	mgmtHTTP := transport.NewClient(transport.NewManagementRoundTripper(), clock)
	nodeRegistry, err := connection.NewNodeRegistry(context.Background(), store, v, mgmtHTTP, clock)
	if err != nil {
		_ = store.Close()
		log.Fatal("node registry unavailable")
	}
	prefs.bridge = nodeRegistry

	m := connection.New(v, prefs, mgmtHTTP, clock)
	m.AttachRegistry(nodeRegistry)
	ws := app.NewWorkspace(m, mgmtInput, clock)
	adminWorkspace := app.NewCPAAdminWorkspace(m, adminSecretInput, adminConfirmInput)
	adminWorkspace.SetControlStore(store)
	adminWorkspace.SetSecretStore(v)
	defer adminWorkspace.Close()

	fleetWorkspace := app.NewFleetWorkspace(store, v, adminConfirmInput, app.FleetNodeResolverFunc(func(ctx context.Context, nodeID string) (app.FleetNodeLease, error) {
		sess, ok := nodeRegistry.Session(nodeID)
		if !ok {
			var connErr error
			sess, connErr = nodeRegistry.ConnectNodeFromVault(ctx, nodeID)
			if connErr != nil {
				return app.FleetNodeLease{}, connErr
			}
		}
		return app.FleetNodeLease{
			NodeID:       sess.NodeID(),
			Epoch:        sess.NodeEpoch(),
			Server:       sess.Server(),
			Key:          sess.Key(),
			Coord:        sess.Coordinator(),
			HTTP:         mgmtHTTP,
			Lifetime:     sess.Lifetime(),
			LocalManaged: !sess.MetadataOnly(),
			ReadOnlyLock: sess.ReadOnlyLock(),
		}, nil
	}))

	gwRuntime, err := openGatewayRuntime(context.Background(), root, store, v, prefs)
	if err != nil {
		nodeRegistry.Close()
		_ = store.Close()
		log.Fatal("telemetry storage unavailable")
	}
	drainer = gwRuntime.Edge.InFlight()
	edgeListening, _ := gwRuntime.StartEmbeddedOrObserve(context.Background())

	searchWire := websearch.NewTransport()
	cpaHosts := func() ([]string, error) {
		connectionPrefs, err := prefs.Load()
		if err != nil {
			return nil, err
		}
		state, _ := m.Watch()
		var hosts []string
		seen := make(map[string]bool)
		addHost := func(h string) {
			h = strings.TrimSpace(h)
			if h != "" && !seen[h] {
				seen[h] = true
				hosts = append(hosts, h)
			}
		}
		for _, raw := range append(connectionPrefs.Pending, connectionPrefs.Saved, state.ServerAddress, state.CandidateAddress) {
			if raw == "" {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil || u.Hostname() == "" {
				return nil, preview.ErrUnavailable
			}
			addHost(u.Hostname())
		}
		for _, excluded := range nodeRegistry.ExcludedNodes() {
			addHost(excluded.Hostname)
			for _, ip := range excluded.CachedIPs {
				if ip.IsValid() {
					addHost(ip.Unmap().String())
				}
			}
		}
		return hosts, nil
	}
	tracker := websearch.NewCooldownTracker(time.Now)
	router := websearch.NewRouter(websearch.DefaultRegistry(), v, searchWire, tracker, cpaHosts, time.Now)
	if gwRuntime.MCPHub != nil {
		gwRuntime.MCPHub.SetWebSearchRouter(router, func(cCtx context.Context) ([]string, []string) {
			cfg, found, readErr := store.ReadWebSearchConfig(cCtx)
			if readErr != nil || !found {
				return nil, nil
			}
			return cfg.SearchChain, cfg.FetchChain
		})
		session.RegisterRegistry(nil, gwRuntime.MCPHub.InvalidateAllApprovals)
	}
	mcpWorkspace := app.NewMCPWorkspace(gwRuntime.MCPHub, store, v, mcpConfirmInput, mcpSecretInput)
	chatEngine := chat.NewEngine(http.DefaultTransport)
	chatEngine.SetLocalRelay(gwRuntime.Edge)
	chatEngine.SetResponsesOptions(chat.ResponsesOptions{Enabled: true, PreferWebSocket: true})
	tasks := chat.NewOrchestrator(store, m, chatEngine, v, searchWire, nil)
	tasks.SetWebSearchRouter(router)
	tasks.SetTraceReplaySource(chat.NewTelemetryTraceSource(
		gwRuntime.TelemetryStore,
		gwRuntime.AEAD,
		clock,
		func(checkCtx context.Context, nodeID string) (bool, bool) {
			if nodeID == "" || nodeID == "local" {
				return false, true
			}
			n, getErr := store.GetControlNode(checkCtx, nodeID)
			if getErr != nil {
				return true, false
			}
			return n.Kind != "local", true
		},
	))
	tasks.SetNodeBindingResolver(func(resCtx context.Context, nodeID string) (chat.ResolvedNodeBinding, error) {
		n, getErr := store.GetControlNode(resCtx, nodeID)
		if getErr != nil {
			return chat.ResolvedNodeBinding{}, getErr
		}
		if !n.Enabled {
			return chat.ResolvedNodeBinding{}, chat.ErrConnectionChanged
		}
		baseURL := strings.TrimRight(strings.TrimSpace(n.BaseURL), "/")
		srv, srvErr := domain.NewCPAServer(baseURL)
		if srvErr != nil {
			return chat.ResolvedNodeBinding{}, chat.ErrInput
		}
		var rawKey []byte
		if ref := strings.TrimSpace(n.InferenceSecretRef); ref != "" {
			rawKey, _ = v.Get(ports.NodeSecret, ref)
		}
		if len(rawKey) == 0 {
			rawKey, _ = v.Get(ports.Inference, srv.Identifier())
		}
		defer clear(rawKey)
		if len(rawKey) == 0 {
			return chat.ResolvedNodeBinding{}, chat.ErrKey
		}
		apiKey, keyErr := domain.NewCPAClientAPIKey(string(bytes.TrimSpace(rawKey)))
		if keyErr != nil {
			return chat.ResolvedNodeBinding{}, chat.ErrKey
		}
		b, bindErr := chatEngine.NewDetachedBinding(srv, apiKey, 1)
		if bindErr != nil {
			return chat.ResolvedNodeBinding{}, bindErr
		}
		nodeEpoch := "1"
		var credRev uint64 = 1
		if sess, ok := nodeRegistry.Session(nodeID); ok && sess != nil {
			if ep := sess.NodeEpoch(); ep != "" {
				nodeEpoch = ep
			}
		}
		return chat.ResolvedNodeBinding{
			NodeID:             n.NodeID,
			TopologyEpoch:      nodeRegistry.TopologyEpoch(),
			NodeEpoch:          nodeEpoch,
			CredentialRevision: credRev,
			ServerIdentifier:   srv.Identifier(),
			Binding:            b,
			OwnedBinding:       true,
		}, nil
	})

	webSearch := app.NewWebSearchWorkspace(v, searchInput, searchWire, time.Now)
	webSearch.SetHooks(tracker.CooldownUntil, tracker.NotifyKeyChanged)
	webSearch.SetConfigStore(store)

	tray := desktop.NewManager()
	desk := app.NewDesktopWorkspace(tray.Notify)
	ctx, cancel := context.WithCancel(context.Background())

	ph := preview.NewManager(cpaHosts)
	input.ConfigureHost(input.HostConfig{
		ResolveWindow:     session.ResolveDialogWindow,
		SuspendVisibility: ph.SuspendVisibility,
	})

	var grantControlSrv *mcpGrantControlServer
	if edgeListening {
		grantControlSrv, _ = startMCPGrantControlServer(mcpGrantControlConfig{
			DataDir:   root,
			Headless:  false,
			HostOwner: session.HostOwnerToken(),
			Workspace: mcpWorkspace,
		})
	}

	var shutdownOnce sync.Once
	shutdown := func() {
		shutdownOnce.Do(func() {
			cancel()
			if grantControlSrv != nil {
				_ = grantControlSrv.Close()
			}
			_ = ph.Close()
			tasks.Close()
			_ = runExplicitShutdown(drainer, session, func() error {
				nodeRegistry.Close()
				_ = gwRuntime.Close(context.Background())
				return store.Close()
			})
		})
	}
	defer shutdown()
	mygo.App.OnQuit(func() { shutdown() })

	blacklistedRoots := []string{root}
	if v.Dir != "" {
		blacklistedRoots = append(blacklistedRoots, v.Dir)
	}
	dropQueue := bridge.NewHostDropQueue()
	chatWorkspace := app.NewChatWorkspace(store, tasks)
	dropHandler := bridge.NewHostFileDropHandler(chatWorkspace, imageInput, dropQueue, blacklistedRoots, session.Generation)

	dialogs := bridge.ChatDialogs{
		Open: func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: session.Window(), Title: "添加图片", Multiple: true, Filters: []mygo.FileFilter{{Name: "图片", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp", "bmp"}}}})
		},
		Save: func(name string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: session.Window(), Title: "导出对话", DefaultPath: name, Filters: []mygo.FileFilter{{Name: "Markdown", Extensions: []string{"md"}}}})
		},
		ClipboardReadImage: mygo.Clipboard.ReadImage,
		ClipboardReadFiles: mygo.Clipboard.ReadFiles,
		BlacklistedRoots:   blacklistedRoots,
		Drafts:             session,
		DropQueue:          dropQueue,
		WindowGeneration:   session.Generation,
	}
	links := bridge.LinkActions{
		Confirm: func(link app.ExternalLink) (bool, error) {
			r, e := mygo.Dialog.Message(mygo.MessageOptions{Parent: session.Window(), Type: mygo.MessageQuestion, Title: "打开外部链接？", Message: "主机：" + link.ASCIIHost + "（" + link.UnicodeHost + "）", Detail: link.URL, Buttons: []string{"在浏览器中打开", "取消"}, CancelButton: 1, DefaultButton: 1, CheckboxLabel: "允许打开此地址", CheckboxChecked: true})
			return e == nil && r.Button == 0 && r.CheckboxChecked, e
		},
		Open: mygo.Shell.OpenExternal,
		SetContentProtection: func(enabled bool) {
			if cur := session.Window(); cur != nil && !cur.IsDestroyed() {
				cur.SetContentProtection(enabled)
			}
		},
	}
	ps := bridge.NewPreviewService(tasks, ph, session.OwnerPtr(), session.HWND, func(name string) (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: session.Window(), Title: "导出预览源码", DefaultPath: name, Filters: []mygo.FileFilter{{Name: "源码", Extensions: []string{strings.TrimPrefix(filepath.Ext(name), ".")}}}})
	})

	mygo.Bind(
		ps,
		bridge.NewSystemService(app.NewHealth(time.Now)),
		bridge.NewOperationsService(registry, session.OwnerPtr()),
		bridge.NewConnectionService(ws, session.OwnerPtr(), session.HWND),
		bridge.NewQuotaService(ws, session.OwnerPtr(), session.HWND),
		bridge.NewCAPService(ws, session.OwnerPtr(), session.HWND),
		bridge.NewCPAAdminService(adminWorkspace, session.OwnerPtr(), session.HWND),
		bridge.NewChatServiceWithDialogs(chatWorkspace, session.OwnerPtr(), session.HWND, dialogs, imageInput),
		bridge.NewWebSearchService(webSearch, session.OwnerPtr(), session.HWND),
		bridge.NewDesktopServiceWithLinks(desk, session.OwnerPtr(), session.HWND, links),
		bridge.NewPreferencesService(uiPrefs, session.OwnerPtr(), session.HWND),
		bridge.NewGatewayService(gwRuntime.Workspace, session.OwnerPtr(), session.HWND),
		bridge.NewFleetService(fleetWorkspace, session.OwnerPtr(), session.HWND),
		bridge.NewMCPService(mcpWorkspace, session.OwnerPtr(), session.HWND),
	)

	var trayAvailable atomic.Bool
	var winMu sync.Mutex
	ensureMainWindow := func() *mygo.Window {
		winMu.Lock()
		defer winMu.Unlock()
		if cur := session.Window(); cur != nil && !cur.IsDestroyed() {
			cur.Show()
			if cur.IsMinimized() {
				cur.Restore()
			}
			cur.Focus()
			return cur
		}
		w := mygo.NewWindow(mainWindowOptions())
		winPage := w.Page()
		winHWND := w.NativeHandle()
		winGen := session.AttachWindow(w, winPage, winHWND)
		if desk.PrivacyShield() {
			w.SetContentProtection(true)
		}
		w.OnFileDrop(func(ev *mygo.FileDropEvent) {
			if ev == nil || len(ev.Paths) == 0 {
				return
			}
			pathsCopy := append([]string(nil), ev.Paths...)
			go func() {
				dropCtx, cancelDrop := context.WithTimeout(ctx, 30*time.Second)
				defer cancelDrop()
				dropHandler(dropCtx, winHWND, pathsCopy)
			}()
		})
		w.OnReadyToShow(func() { w.Show() })
		w.OnClose(func(*mygo.CloseEvent) {
			_ = ph.Close()
		})
		w.OnClosed(func() {
			if gwRuntime.MCPHub != nil {
				gwRuntime.MCPHub.InvalidateWindowGen(winGen)
			}
			session.DetachWindow(w, winPage, winHWND)
			if !trayAvailable.Load() {
				mygo.App.Quit()
			}
		})
		return w
	}
	closeMainWindow := func() {
		if cur := session.Window(); cur != nil && !cur.IsDestroyed() {
			cur.Close()
		}
	}

	navigate := func(raw string) {
		if _, err := desk.Navigate(raw); err == nil {
			ensureMainWindow()
		}
	}
	handleArgs := func(args []string) {
		for _, raw := range args {
			navigate(raw)
		}
	}

	// Keep the process resident at <35 MB when the user closes the main window
	// and a system tray is available; OnClosed calls Quit when no tray exists.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnOpenURL(navigate)
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		if len(args) == 0 {
			ensureMainWindow()
			return
		}
		handleArgs(args)
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			ensureMainWindow()
		}
	})

	mygo.App.WhenReady(func() {
		hasTray, hasNotify := tray.Attach(desktop.HostCallbacks{
			EnsureWindow: func() { ensureMainWindow() },
			CloseWindow:  closeMainWindow,
			Navigate:     navigate,
			Quit:         mygo.App.Quit,
			DrainAndQuit: func() {
				cancel()
				if drainer != nil {
					drainer.BeginDrain()
				}
				mygo.App.Quit()
			},
			OpenStudio: func() {
				ensureMainWindow()
				_, _ = desk.Navigate(studioChatDeepLink)
			},
			ReadPrivacyShield: desk.PrivacyShield,
			ReadFlyoutSnapshot: func() desktop.FlyoutSnapshot {
				now := time.Now()
				gwStatus, gwErr := gwRuntime.Workspace.GetStatus(ctx)
				nodeSnaps := nodeRegistry.Snapshots()
				nodes := make([]desktop.FederatedNodeSummary, 0, len(nodeSnaps))
				for _, ns := range nodeSnaps {
					st := "healthy"
					if !ns.Online {
						st = "offline"
					}
					nodes = append(nodes, desktop.FederatedNodeSummary{
						ID:     ns.NodeID,
						Name:   ns.Name,
						Status: st,
					})
				}
				leases, _ := mcpWorkspace.ListActiveLeases()
				leaseSummary := ""
				if len(leases) > 0 {
					leaseSummary = fmt.Sprintf("外部工具临时写权限生效中 (%d 项)", len(leases))
				}
				gwState := "healthy"
				if gwErr != nil || !gwStatus.Ready {
					gwState = "degraded"
				} else if gwStatus.InFlight > 0 {
					gwState = "active"
				}
				quotaSnap, _, _ := ws.QuotaWatch()
				quotaPaces, quotaNote := buildFlyoutQuotaSummary(quotaSnap, now)
				return desktop.FlyoutSnapshot{
					GatewayAddr:             gwStatus.ListenAddr,
					GatewayOnline:           gwErr == nil && gwStatus.Ready,
					GatewayState:            gwState,
					PrivacyShield:           desk.PrivacyShield(),
					InFlightStreams:         int(gwStatus.InFlight),
					Nodes:                   nodes,
					MCPWriteLeaseActive:     len(leases) > 0,
					MCPWriteLeaseSummary:    leaseSummary,
					QuotaPaces:              quotaPaces,
					QuotaStatusNote:         quotaNote,
					FlightRecorderEnabled:   gwStatus.FlightRecorder.Enabled,
					FlightRecorderShredding: gwStatus.FlightRecorder.Shredding,
					FreshnessTag:            "实时",
					SnapshotAt:              now,
				}
			},
			TogglePrivacyShield: func(enabled bool) (bool, error) {
				st := desk.SetPrivacyShield(enabled)
				if cur := session.Window(); cur != nil && !cur.IsDestroyed() {
					cur.SetContentProtection(st.PrivacyShield)
				}
				return st.PrivacyShield, nil
			},
			GrantMCPWriteLease: func(ttl time.Duration) error {
				vks, err := gwRuntime.Workspace.ListVirtualKeys(ctx)
				if err != nil {
					return fmt.Errorf("读取本机代理密钥失败：%w", err)
				}
				vk, err := selectFirstEnabledVirtualKey(vks)
				if err != nil {
					return err
				}
				_, err = mcpWorkspace.PromptAndGrantSubKeyLease(ctx, session.HostOwnerToken(), app.GrantSubKeyLeaseRequest{
					SubKeyID:   vk.VirtualKeyID,
					TTLSeconds: int64(ttl / time.Second),
				})
				return err
			},
			SetFlightRecorderEnabled: func(enabled bool) (bool, error) {
				st, err := gwRuntime.Workspace.SetFlightRecorderEnabled(ctx, enabled)
				return st.FlightRecorder.Enabled, err
			},
			ShredFlightRecorder: func() error {
				_, err := gwRuntime.Workspace.ShredFlightRecorder(ctx)
				return err
			},
			ConfirmHighRiskAction: func(item desktop.LauncherItem) (bool, error) {
				return input.NativeConfirmDialog(ctx, session.HostOwnerToken(), buildHighRiskConfirmPlan(item))
			},
			ReadClipboardExplicit: func() (desktop.ClipboardPayload, error) {
				if txt := mygo.Clipboard.ReadText(); strings.TrimSpace(txt) != "" {
					return desktop.ClipboardPayload{
						Kind:            "text",
						Text:            txt,
						RedactedPreview: desktop.RedactClipboardPreview(txt),
					}, nil
				}
				if img := mygo.Clipboard.ReadImage(); len(img) > 0 {
					kb := max(1, (len(img)+512)/1024)
					summary := fmt.Sprintf("剪贴板图片 (%d KB)", kb)
					return desktop.ClipboardPayload{
						Kind:            "screenshot",
						ImageBytes:      len(img),
						ImageSummary:    summary,
						RedactedPreview: summary,
					}, nil
				}
				return desktop.ClipboardPayload{}, desktop.ErrClipboardEmpty
			},
			CommitStudioHandoff: func(draft desktop.StudioHandoffDraft) error {
				return commitStudioHandoffDraft(session, draft, func() { ensureMainWindow() }, desk.Navigate)
			},
		})
		trayAvailable.Store(hasTray)
		desk.SetAvailable(hasTray, hasNotify)
		ensureMainWindow()
		handleArgs(os.Args[1:])
		go func() {
			for ctx.Err() == nil {
				connSnap, connCh := m.Watch()
				if connSnap.ServerAddress != "" {
					gwRuntime.Edge.SetHandledServer(connSnap.ServerAddress, true)
					_ = gwRuntime.RefreshUpstream(ctx, store, v, prefs)
				}
				select {
				case <-ctx.Done():
					return
				case <-connCh:
				}
			}
		}()
		go func() {
			for ctx.Err() == nil {
				_, _, s, a, b := m.Quota()
				desk.UpdateAccountCount(len(s.Accounts))
				select {
				case <-ctx.Done():
					return
				case <-a:
				case <-b:
				}
			}
		}()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
