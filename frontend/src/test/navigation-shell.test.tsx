import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/app";
import { useInspectorStore } from "@/features/inspector";
import { resetWorkspaceBridgeClient } from "@/lib/bridge-client";
import { useAdminStore } from "@/stores/admin-store";
import {
  INITIAL_FLIGHT_RECORDER_STATUS,
  INITIAL_GATEWAY_STATUS,
  resetFleetBridgeClient,
  resetGatewayBridgeClient,
  setFleetBridgeClient,
  setGatewayBridgeClient,
  useFleetStore,
} from "@/stores/fleet-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { usePreviewStore } from "@/stores/preview-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

function seedConnectedQuota() {
  useWorkspaceStore.getState().ingestConnectionSnapshot({
    state: "connected",
    epoch: "1",
    credentialRevision: "1",
    seq: "1",
    serverAddress: "https://cpa.example.internal",
    candidateAddress: "",
    intentId: "",
    isRememberedInVault: true,
    lastAttempt: "accepted",
    lastError: "",
    tainted: false,
  });
  useWorkspaceStore.getState().ingestQuotaSnapshot({
    epoch: "1",
    seq: "1",
    loaded: true,
    accounts: [
      {
        accountId: "alias-codex-01",
        displayName: "Codex 主力研发池 #01",
        provider: "codex",
        reader: "plugin",
        disabled: false,
        unavailable: false,
        plan: "Pro",
        source: "live",
        fetchedAt: "2026-11-28T17:19:40Z",
        observedAt: "2026-11-28T17:19:40Z",
        isStale: false,
        fiveHour: {
          id: "primary",
          title: "5h 主窗口",
          durationSeconds: "18000",
          usedFraction: 0.4,
          remainingFraction: 0.6,
          resetAt: "2026-11-28T22:00:00Z",
          allowed: true,
          limitReached: false,
        },
        sevenDay: null,
        windows: [],
        metrics: [],
        credits: null,
        lastError: null,
      },
    ],
    operation: {
      operationId: "op-1",
      phase: "completed",
      busy: false,
      planned: 1,
      processed: 1,
      succeeded: 1,
      failed: 0,
      skipped: 0,
    },
    capabilityWarning: null,
    lastError: null,
  });
}

function switchLens(lens: "studio" | "nexus") {
  const label = lens === "studio" ? "对话" : "控制台";
  fireEvent.click(
    within(screen.getByTestId("lens-switcher")).getByRole("button", {
      name: label,
    }),
  );
}

describe("5A-Refined shell: 40px TopBar, Studio <-> Nexus 4-cabin LeftRail, ViewTransition & Settings Modal", () => {
  const originalMatchMedia = window.matchMedia;
  const originalStartViewTransition = document.startViewTransition;

  beforeEach(() => {
    window.matchMedia = originalMatchMedia;
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: undefined,
    });
    resetWorkspaceBridgeClient();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
    useInspectorStore.getState().resetInspectorForTest();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useAdminStore.getState().resetAdminStoreForTest();
    useFleetStore.getState().resetFleetStoreForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: originalStartViewTransition,
    });
    useInspectorStore.getState().resetInspectorForTest();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
  });

  it("renders 40px TopBar + mutually-exclusive LeftRail (232px Studio / 184px Nexus 4 cabins), degrades honestly offline, and preserves per-cabin & Settings Modal state", async () => {
    render(<App />);

    // 40px TopBar with 对话 <-> 控制台 switcher
    const topBar = screen.getByTestId("top-bar");
    expect(topBar).toHaveClass("native-top-shell", "h-10");
    expect(
      within(screen.getByTestId("lens-switcher")).getByRole("button", {
        name: "对话",
      }),
    ).toHaveAttribute("aria-pressed", "true");

    // Default Studio LeftRail: 232px, mutually exclusive (NO Nexus cabin nav rendered)
    const rail = screen.getByTestId("left-rail");
    expect(rail).toHaveAttribute("data-lens", "studio");
    expect(rail).toHaveAttribute("data-width-px", "232");
    expect(
      screen.queryByRole("navigation", { name: "主工作区导航" }),
    ).toBeNull();
    expect(
      screen.queryByRole("navigation", { name: "移动端底部工作区导航" }),
    ).toBeNull();

    // Chat is the default Studio workspace; outside host it degrades honestly.
    expect(screen.getByTestId("chat-host-unavailable")).toHaveTextContent(
      "未连接桌面核心 · 对话需要在桌面应用中使用",
    );
    expect(screen.queryByTestId("toggle-chat-debug-drawer")).toBeNull();
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "未连接桌面宿主运行时",
      );
    });

    // Switch to 控制台 -> LeftRail becomes 184px with ONLY the 4 single-level console cabins
    switchLens("nexus");
    expect(rail).toHaveAttribute("data-lens", "nexus");
    expect(rail).toHaveAttribute("data-width-px", "184");
    expect(within(rail).queryByTestId("chat-conversation-sidebar")).toBeNull();

    const cabinNav = screen.getByRole("navigation", { name: "主工作区导航" });
    const entries = within(cabinNav).getAllByRole("button");
    expect(entries.map((el) => el.textContent)).toEqual([
      "额度与账号",
      "用量与日志",
      "本机代理",
      "服务管理",
    ]);
    expect(
      within(cabinNav).getByRole("button", { name: "额度与账号" }),
    ).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("quota-unconnected-guide")).toBeInTheDocument();

    // Seed an accepted snapshot and open a detail inspector in the unified right dock
    act(() => {
      seedConnectedQuota();
    });
    fireEvent.click(screen.getByTestId("detail-account-alias-codex-01"));
    expect(screen.getByTestId("quota-account-detail-panel")).toBeInTheDocument();
    expect(screen.getByTestId("omni-inspector")).toHaveTextContent(
      "Codex 主力研发池 #01",
    );

    // Switch to 用量与日志 -> CAP workspace renders while preserving quotaDetailAccountId state
    fireEvent.click(
      within(cabinNav).getByRole("button", { name: "用量与日志" }),
    );
    expect(screen.getByTestId("cap-usage-workspace")).toBeInTheDocument();
    expect(useNavigationStore.getState().quotaDetailAccountId).toBe(
      "alias-codex-01",
    );

    // Open Settings Modal from TopBar -> navigate to 桌面与通知 section
    fireEvent.click(screen.getByTestId("topbar-settings-btn"));
    const settingsModal = await screen.findByTestId("settings-modal-dialog");
    const sectionNav = within(settingsModal).getByRole("navigation", {
      name: "设置分区",
    });
    expect(
      within(sectionNav)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual([
      "服务连接",
      "对话与模型",
      "联网搜索",
      "外观",
      "记忆与技能",
      "桌面与通知",
      "高级与诊断",
    ]);
    fireEvent.click(
      within(sectionNav).getByRole("button", { name: "桌面与通知" }),
    );
    expect(screen.getByTestId("desktop-integration-card")).toBeInTheDocument();
    expect(
      within(sectionNav).getByRole("button", { name: "桌面与通知" }),
    ).toHaveAttribute("aria-current", "page");

    // Close Settings Modal -> return to 额度与账号 -> detail target preserved
    fireEvent.click(screen.getByTestId("settings-modal-close-btn"));
    await waitFor(() => {
      expect(screen.queryByTestId("settings-modal-dialog")).toBeNull();
    });
    fireEvent.click(
      within(cabinNav).getByRole("button", { name: "额度与账号" }),
    );
    expect(screen.getByTestId("quota-account-detail-panel")).toBeInTheDocument();

    // Re-open Settings Modal -> desktop section preserved
    fireEvent.click(screen.getByTestId("topbar-settings-btn"));
    expect(
      await screen.findByTestId("desktop-integration-card"),
    ).toBeInTheDocument();
  });

  it("uses document.startViewTransition for Studio <-> Nexus cross-fade and degrades gracefully under reduced motion", () => {
    const startViewTransitionSpy = vi.fn((cb: () => void) => {
      cb();
      return {
        finished: Promise.resolve(),
        ready: Promise.resolve(),
        updateCallbackDone: Promise.resolve(),
        skipTransition: () => {},
        types: new Set<string>(),
      } as unknown as ViewTransition;
    });
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: startViewTransitionSpy,
    });

    render(<App />);
    switchLens("nexus");
    expect(startViewTransitionSpy).toHaveBeenCalledTimes(1);
    expect(useNavigationStore.getState().activeLens).toBe("nexus");

    // Reduced motion enabled -> direct zero-delay switch without calling startViewTransition
    window.matchMedia = vi.fn((query: string): MediaQueryList => ({
      matches: query === "(prefers-reduced-motion: reduce)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));
    switchLens("studio");
    expect(startViewTransitionSpy).toHaveBeenCalledTimes(1);
    expect(useNavigationStore.getState().activeLens).toBe("studio");
  });

  it("supports separate TopBar LocalProxyCapsule & ServiceConnectionCapsule, FlightRecorder toggle/shred, and sensitive-info PrivacyShield masking", async () => {
    const user = userEvent.setup();
    let currentStatus = {
      ...INITIAL_GATEWAY_STATUS,
      ready: true,
      listenAddr: "127.0.0.1:18317",
    };
    const setRecorderSpy = vi.fn(async (enabled: boolean) => {
      currentStatus = {
        ...currentStatus,
        flightRecorder: {
          ...INITIAL_FLIGHT_RECORDER_STATUS,
          enabled,
          dekGeneration: 2,
        },
      };
      return currentStatus;
    });
    const shredSpy = vi.fn(async () => {
      currentStatus = {
        ...currentStatus,
        flightRecorder: {
          ...INITIAL_FLIGHT_RECORDER_STATUS,
          enabled: false,
          dekGeneration: 3,
        },
      };
      return currentStatus;
    });
    const listNodesSpy = vi.fn(async () => [
      {
        nodeId: "local",
        name: "本机联邦网关",
        kind: "local",
        baseUrl: "http://127.0.0.1:18317",
        trustZone: "loopback",
        metadataOnly: false,
        hasManagementSecret: true,
        hasInferenceSecret: true,
        knownIps: ["127.0.0.1"],
        serverVersion: "v8.4.2",
        enabled: true,
        readOnlyLock: false,
        sortOrder: 0,
        createdAt: 1795800000000,
        updatedAt: 1795800000000,
      },
    ]);

    setGatewayBridgeClient({
      isAvailable: () => true,
      getStatus: async () => currentStatus,
      setFlightRecorderEnabled: setRecorderSpy,
      shredFlightRecorder: shredSpy,
      listVirtualKeys: async () => [],
      upsertVirtualKey: async () => {
        throw new Error("unused");
      },
      listRoutingRules: async () => [],
      upsertRoutingRule: async () => {
        throw new Error("unused");
      },
      deleteRoutingRule: async () => {},
      evaluateRouteDryRun: async () => {
        throw new Error("unused");
      },
    });
    setFleetBridgeClient({
      isAvailable: () => true,
      listNodes: listNodesSpy,
      listDesiredChanges: async () => [],
      promptConfirmDistribute: async () => ({
        cancelled: true,
        handleId: "",
        planHash: "",
      }),
      distributeCredentialByRef: async () => {
        throw new Error("unused");
      },
    });

    render(<App />);

    // 1. Boot hydration loads real gateway port (:18317) into independent LocalProxyCapsule; TopBar never mounts destructive shred button
    await waitFor(() => {
      expect(listNodesSpy).toHaveBeenCalled();
    });
    const proxyPill = await screen.findByTestId("topbar-local-proxy-pill");
    expect(proxyPill).toHaveTextContent("本机代理 :18317");
    expect(
      screen.queryByTestId("topbar-shred-flight-recorder-btn"),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByTestId("topbar-flight-recorder-indicator"),
    ).not.toBeInTheDocument();

    // 2. PrivacyShield IconButton toggles dataset attribute, label copy, and masks CPA service host
    const shieldBtn = screen.getByTestId("topbar-privacy-shield-btn");
    expect(shieldBtn).toHaveAttribute("aria-pressed", "false");
    expect(shieldBtn).toHaveAccessibleName("开启隐藏敏感信息");
    expect(document.documentElement.dataset.privacyShield).toBeUndefined();
    fireEvent.click(shieldBtn);
    expect(shieldBtn).toHaveAttribute("aria-pressed", "true");
    expect(shieldBtn).toHaveAccessibleName("关闭隐藏敏感信息");
    expect(document.documentElement.dataset.privacyShield).toBe("true");
    fireEvent.click(shieldBtn);
    expect(document.documentElement.dataset.privacyShield).toBeUndefined();

    // 3. Separate LocalProxyCapsule opens 本机代理 and ServiceConnectionCapsule shows CPA service state
    const connectionCapsule = screen.getByTestId("shell-connection-badge");
    expect(connectionCapsule).toHaveTextContent("未连接服务");
    act(() => {
      seedConnectedQuota();
    });
    expect(connectionCapsule).toHaveTextContent(
      "CPA 服务 · cpa.example.internal",
    );

    await user.click(proxyPill);
    expect(await screen.findByTestId("local-proxy-menu-copy")).toHaveTextContent(
      "http://127.0.0.1:18317",
    );
    await user.click(screen.getByTestId("local-proxy-menu-manage"));
    expect(useNavigationStore.getState().activeLens).toBe("nexus");
    expect(useNavigationStore.getState().nexusCabin).toBe("routing");

    // 4. FlightRecorder toggle + 2-step irreversible Shred confirmation inside NodesSystemCabin
    act(() => {
      useNavigationStore.getState().openServerManage("overview");
    });
    const recorderSwitch = await screen.findByTestId(
      "nodes-flight-recorder-switch",
    );
    await user.click(recorderSwitch);
    await waitFor(() => {
      expect(setRecorderSpy).toHaveBeenCalledWith(true);
      const indicator = screen.getByTestId("topbar-flight-recorder-indicator");
      expect(indicator).toBeInTheDocument();
      expect(indicator).toHaveAccessibleName("本地请求录制中（前往服务管理）");
    });

    await user.click(screen.getByTestId("nodes-shred-flight-recorder-btn"));
    expect(shredSpy).not.toHaveBeenCalled();
    expect(
      await screen.findByTestId("nodes-shred-confirm-dialog"),
    ).toBeInTheDocument();
    await user.click(screen.getByTestId("nodes-shred-confirm-btn"));
    await waitFor(() => {
      expect(shredSpy).toHaveBeenCalledTimes(1);
      expect(
        screen.queryByTestId("topbar-flight-recorder-indicator"),
      ).not.toBeInTheDocument();
    });
  });

  it("cycles the theme across all 3 states (system → light → dark → system)", () => {
    const nav = () => useNavigationStore.getState();
    expect(nav().themeMode).toBe("system");
    act(() => nav().toggleTheme());
    expect(nav().themeMode).toBe("light");
    expect(document.documentElement.classList.contains("dark")).toBe(false);
    act(() => nav().toggleTheme());
    expect(nav().themeMode).toBe("dark");
    expect(document.documentElement.classList.contains("dark")).toBe(true);
    act(() => nav().toggleTheme());
    expect(nav().themeMode).toBe("system");
  });

  it("opens the status capsule menu from keyboard and routes 更换服务或密钥 to Settings Modal connection section", async () => {
    const user = userEvent.setup();
    render(<App />);

    const trigger = screen.getByTestId("shell-connection-badge");
    expect(trigger).toHaveAccessibleName("服务状态：未连接");
    trigger.focus();
    await user.keyboard("{Enter}");

    const menu = await screen.findByRole("menu", { name: "服务状态：未连接" });
    expect(within(menu).getByTestId("status-menu-server")).toHaveTextContent(
      "尚未配置",
    );
    expect(within(menu).getByTestId("status-menu-connection")).toHaveTextContent(
      "未连接",
    );
    await waitFor(() => {
      expect(
        within(menu).getByTestId("status-menu-desktop-core"),
      ).toHaveTextContent("未连接桌面宿主运行时");
    });

    await user.click(within(menu).getByTestId("status-menu-open-connection"));

    expect(screen.queryByRole("menu")).toBeNull();
    expect(useNavigationStore.getState().settingsModalOpen).toBe(true);
    expect(useNavigationStore.getState().settingsSection).toBe("connection");
    expect(screen.getByTestId("connection-state-card")).toBeInTheDocument();
  });

  it("displays aria-hidden quota alert count on 额度与账号 cabin without altering accessible names, and clears quotaDetailAccountId on epoch advance or unconfigured reset (LNK-05)", () => {
    render(<App />);
    switchLens("nexus");
    const rail = screen.getByRole("navigation", { name: "主工作区导航" });

    act(() => {
      seedConnectedQuota();
      useWorkspaceStore.getState().ingestQuotaSnapshot({
        epoch: "1",
        seq: "2",
        loaded: true,
        accounts: [
          {
            accountId: "alias-low-01",
            displayName: "Codex 低余量账号",
            provider: "codex",
            reader: "plugin",
            disabled: false,
            unavailable: false,
            plan: "Pro",
            source: "live",
            fetchedAt: "2026-11-28T17:19:40Z",
            observedAt: "2026-11-28T17:19:40Z",
            isStale: false,
            fiveHour: {
              id: "primary",
              title: "5h 主窗口",
              durationSeconds: "18000",
              usedFraction: 0.9,
              remainingFraction: 0.1,
              resetAt: "2026-11-28T22:00:00Z",
              allowed: true,
              limitReached: false,
            },
            sevenDay: null,
            windows: [],
            metrics: [],
            credits: null,
            lastError: null,
          },
        ],
        operation: {
          operationId: "op-2",
          phase: "completed",
          busy: false,
          planned: 1,
          processed: 1,
          succeeded: 1,
          failed: 0,
          skipped: 0,
        },
        capabilityWarning: null,
        lastError: null,
      });
    });

    // Accessible name stays strictly "额度与账号" even with visible badge "1" on expanded rail.
    expect(
      within(rail).getByRole("button", { name: "额度与账号" }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("nav-quota-alert-badge")).toHaveTextContent("1");

    act(() => {
      useNavigationStore.getState().openQuotaDetail("alias-low-01");
    });
    expect(useNavigationStore.getState().quotaDetailAccountId).toBe(
      "alias-low-01",
    );

    // Epoch advances -> stale quota detail target cleared immediately (LNK-05).
    act(() => {
      useWorkspaceStore.getState().ingestConnectionSnapshot({
        state: "connected",
        epoch: "2",
        credentialRevision: "1",
        seq: "1",
        serverAddress: "https://cpa-2.example.internal",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      });
    });
    expect(useNavigationStore.getState().quotaDetailAccountId).toBeNull();

    // Re-open in epoch 2, then forget connection (`unconfigured`) -> also cleared.
    act(() => {
      useNavigationStore.getState().openQuotaDetail("alias-epoch2");
    });
    expect(useNavigationStore.getState().quotaDetailAccountId).toBe(
      "alias-epoch2",
    );
    act(() => {
      useWorkspaceStore.getState().ingestConnectionSnapshot({
        state: "unconfigured",
        epoch: "3",
        credentialRevision: "0",
        seq: "1",
        serverAddress: "",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: false,
        lastAttempt: "forgotten",
        lastError: "",
        tainted: false,
      });
    });
    expect(useNavigationStore.getState().quotaDetailAccountId).toBeNull();
  });

  it("initializes 1104–1119px cold-mount widths as compact, enforces single right-slot mutual exclusion, and blocks Esc bleed-through from SettingsModal", async () => {
    let mockedRectWidth = 1110;
    const rectSpy = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(
        () =>
          ({
            width: mockedRectWidth,
            height: 900,
            top: 0,
            left: 0,
            right: mockedRectWidth,
            bottom: 900,
            x: 0,
            y: 0,
            toJSON: () => ({}),
          }) as DOMRect,
      );

    try {
      const { unmount } = render(<App />);
      expect(screen.getByTestId("app-shell")).toHaveAttribute(
        "data-layout-tier",
        "compact",
      );
      unmount();

      mockedRectWidth = 1680;
      render(<App />);
      expect(screen.getByTestId("app-shell")).toHaveAttribute(
        "data-layout-tier",
        "tri_pane",
      );

      act(() => {
        useInspectorStore.getState().openWithEntry({
          level: "L0",
          id: "req-esc-guard",
          title: "L0 Trace",
          data: {
            traceId: "req-esc-guard",
            nodeId: "local",
            nodeName: "本机 :18317",
            isRemote: false,
            metadataOnly: false,
            model: "gpt-5-codex",
            status: 200,
            ttftMs: 120,
            totalDurationMs: 480,
            spans: [],
            tokens: { coldInput: 100, cacheRead: 0, cacheWrite: 0, output: 50 },
          },
        });
      });
      expect(await screen.findByTestId("omni-inspector")).toBeInTheDocument();

      // Open SettingsModal on top of OmniInspector -> Escape must close ONLY SettingsModal, never bleeding into OmniInspector!
      act(() => {
        useNavigationStore.getState().openSettings("connection");
      });
      expect(await screen.findByTestId("settings-modal-dialog")).toBeInTheDocument();
      fireEvent.keyDown(document, { key: "Escape" });
      await waitFor(() => {
        expect(screen.queryByTestId("settings-modal-dialog")).not.toBeInTheDocument();
      });
      expect(useInspectorStore.getState().open).toBe(true);
      expect(screen.getByTestId("omni-inspector")).toBeInTheDocument();

      // Opening docked Artifact preview shares the single OmniInspectorDock slot without mounting two right panels
      act(() => {
        usePreviewStore.setState({
          open: true,
          mode: "docked",
          conversationId: "conv-1",
          messageId: "msg-1",
          blockIndex: 0,
          kind: "svg",
          title: "架构图",
          code: "<svg></svg>",
        });
      });
      expect(await screen.findByTestId("artifact-drawer")).toBeInTheDocument();
      expect(screen.queryByTestId("omni-inspector")).not.toBeInTheDocument();
    } finally {
      rectSpy.mockRestore();
      act(() => {
        useInspectorStore.getState().closeInspector();
        usePreviewStore.setState({ open: false });
      });
    }
  });
});
