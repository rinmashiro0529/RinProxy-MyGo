import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/app";
import type {
  ChatLibrary,
  ConnectionEvent,
  ConnectionReceipt,
  ConnectionSnapshot,
  ConnectRequest,
  DeepLinkResultDTO,
  DesktopStateDTO,
  NotificationResultDTO,
  OperationReceipt,
  QuotaWorkspaceSnapshot,
} from "@/bindings/system";
import {
  type DesktopNotificationCategory,
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { useCapStore } from "@/stores/cap-store";
import { useChatStore } from "@/stores/chat-store";
import { useDesktopStore } from "@/stores/desktop-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness } from "./helpers/shell-harness";

function openSection(label: "服务连接" | "桌面与通知" | "高级与诊断") {
  fireEvent.click(
    within(screen.getByRole("navigation", { name: "设置分区" })).getByRole(
      "button",
      {
        name: label,
      },
    ),
  );
}

interface DesktopHarness {
  client: WorkspaceBridgeClient;
  emitDesktop: (state: DesktopStateDTO) => void;
  closeDesktopStream: () => void;
  desktopWatchClosedCount: () => number;
  spies: {
    connect: ReturnType<
      typeof vi.fn<(req: ConnectRequest) => Promise<ConnectionReceipt>>
    >;
    refreshAllQuota: ReturnType<
      typeof vi.fn<(force: boolean) => Promise<OperationReceipt>>
    >;
    getDesktopState: ReturnType<typeof vi.fn<() => Promise<DesktopStateDTO>>>;
    setSharingEnabled: ReturnType<
      typeof vi.fn<(enabled: boolean) => Promise<DesktopStateDTO>>
    >;
    handleDeepLink: ReturnType<
      typeof vi.fn<(rawURL: string) => Promise<DeepLinkResultDTO>>
    >;
    sendTestNotification: ReturnType<
      typeof vi.fn<
        (
          category: DesktopNotificationCategory,
          correlationUuid: string,
        ) => Promise<NotificationResultDTO>
      >
    >;
  };
}

function createDesktopHarness(options?: {
  initialDesktop?: DesktopStateDTO;
}): DesktopHarness {
  const currentConn: ConnectionSnapshot = {
    state: "unconfigured",
    epoch: "1",
    credentialRevision: "0",
    seq: "1",
    serverAddress: "",
    candidateAddress: "",
    intentId: "",
    isRememberedInVault: false,
    lastAttempt: "none",
    lastError: "",
    tainted: false,
  };

  const currentQuota: QuotaWorkspaceSnapshot = {
    epoch: "1",
    seq: "1",
    loaded: false,
    accounts: [],
    operation: {
      operationId: "",
      phase: "",
      busy: false,
      planned: 0,
      processed: 0,
      succeeded: 0,
      failed: 0,
      skipped: 0,
    },
    capabilityWarning: null,
    lastError: null,
  };

  let currentDesktop: DesktopStateDTO = options?.initialDesktop ?? {
    seq: "1",
    trayAvailable: true,
    notificationsAvailable: true,
    notificationPermission: "unknown",
    sharingEnabled: false,
    privacyShield: false,
    sharedProjection: null,
    pendingNavigation: null,
    lastNotice: null,
  };

  const desktopListeners = new Set<{
    onState: (s: DesktopStateDTO) => void;
    onDone?: (err?: unknown) => void;
  }>();

  let desktopClosed = 0;

  const emitDesktop = (state: DesktopStateDTO) => {
    currentDesktop = state;
    for (const sub of desktopListeners) {
      sub.onState(state);
    }
  };

  const closeDesktopStream = () => {
    const subs = Array.from(desktopListeners);
    desktopListeners.clear();
    for (const sub of subs) {
      sub.onDone?.();
    }
  };

  const spies: DesktopHarness["spies"] = {
    connect: vi.fn(async () => ({
      epoch: "1",
      operationId: "op-conn",
      intentId: "op-conn",
    })),
    refreshAllQuota: vi.fn(async () => ({
      epoch: "1",
      operationId: "op-quota",
    })),
    getDesktopState: vi.fn(async () => currentDesktop),
    setSharingEnabled: vi.fn(async (enabled: boolean): Promise<DesktopStateDTO> => {
      const nextSeq = (BigInt(currentDesktop.seq) + 1n).toString();
      const next: DesktopStateDTO = {
        ...currentDesktop,
        seq: nextSeq,
        sharingEnabled: enabled,
        sharedProjection: enabled
          ? { accountCount: 3, label: "Accounts (identities hidden)" }
          : null,
      };
      emitDesktop(next);
      return next;
    }),
    handleDeepLink: vi.fn(async (rawURL: string): Promise<DeepLinkResultDTO> => {
      if (!rawURL.startsWith("cpaquota://open?")) {
        throw new Error("invalid_deep_link");
      }
      const query = rawURL.slice("cpaquota://open?".length);
      if (!query || /[#+%;]/.test(query)) {
        throw new Error("invalid_deep_link");
      }
      const parts = query.split("&");
      const seenKeys = new Set<string>();
      const params = new Map<string, string>();
      for (const part of parts) {
        if (!part || !part.includes("=")) {
          throw new Error("invalid_deep_link");
        }
        const [k, v] = part.split("=");
        if (!k || v === undefined || seenKeys.has(k)) {
          throw new Error("invalid_deep_link");
        }
        seenKeys.add(k);
        params.set(k, v);
      }
      const workspace = params.get("workspace") ?? "";
      if (
        !["quotas", "usage", "chat", "accounts", "connection"].includes(
          workspace,
        )
      ) {
        throw new Error("invalid_deep_link");
      }
      for (const k of seenKeys) {
        if (k !== "workspace" && k !== "accountId" && k !== "sessionId") {
          throw new Error("invalid_deep_link");
        }
      }
      const result: DeepLinkResultDTO = {
        workspace,
        accountId: params.get("accountId") ?? "",
        sessionId: params.get("sessionId") ?? "",
      };
      const nextSeq = (BigInt(currentDesktop.seq) + 1n).toString();
      emitDesktop({
        ...currentDesktop,
        seq: nextSeq,
        pendingNavigation: result,
      });
      return result;
    }),
    sendTestNotification: vi.fn(
      async (
        category: DesktopNotificationCategory,
        correlationUuid: string,
      ): Promise<NotificationResultDTO> => {
        const res: NotificationResultDTO = {
          category,
          correlationUuid,
          status: "submitted",
        };
        const nextSeq = (BigInt(currentDesktop.seq) + 1n).toString();
        emitDesktop({
          ...currentDesktop,
          seq: nextSeq,
          lastNotice: res,
        });
        return res;
      },
    ),
  };

  const client: WorkspaceBridgeClient = {
    connection: {
      isAvailable: () => true,
      getSnapshot: async () => currentConn,
      promptManagementKey: async () => ({
        cancelled: true,
        handleId: "",
        hint: "",
      }),
      connect: (req) => spies.connect(req),
      cancelConnect: async () => {},
      forgetConnection: async () => {},
      restoreSaved: async () => currentConn,
      watch(onEvent: (ev: ConnectionEvent) => void) {
        queueMicrotask(() =>
          onEvent({
            version: 1,
            epoch: currentConn.epoch,
            operationId: "",
            seq: currentConn.seq,
            kind: "snapshot",
            payload: currentConn,
          }),
        );
        return () => {};
      },
    },
    quota: {
      isAvailable: () => true,
      getSnapshot: async () => currentQuota,
      refreshAll: (force) => spies.refreshAllQuota(force),
      refreshAccount: async () => ({ epoch: "1", operationId: "op-acc" }),
      cancelRefresh: async () => {},
      getAccountDetail: async () => {
        throw new Error("accountNotFound");
      },
      getDiagnostics: async () => ({ epoch: "1", accounts: [] }),
      watch(onSnapshot) {
        queueMicrotask(() => onSnapshot(currentQuota));
        return () => {};
      },
    },
    desktop: {
      isAvailable: () => true,
      getState: () => spies.getDesktopState(),
      setSharingEnabled: (enabled) => spies.setSharingEnabled(enabled),
      handleDeepLink: (rawURL) => spies.handleDeepLink(rawURL),
      openExternalLink: async () => ({ status: "unavailable" }),
      sendTestNotification: (category, correlationUuid) =>
        spies.sendTestNotification(category, correlationUuid),
      watch(onState, onDone) {
        const sub = { onState, onDone };
        desktopListeners.add(sub);
        return () => {
          desktopListeners.delete(sub);
          desktopClosed += 1;
        };
      },
    },
  };

  return {
    client,
    emitDesktop,
    closeDesktopStream,
    desktopWatchClosedCount: () => desktopClosed,
    spies,
  };
}

describe("Desktop integration, Appearance preview & Library settings", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useCapStore.getState().resetCapForTest();
    useChatStore.getState().resetChatForTest();
    useDesktopStore.getState().resetDesktopForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useDesktopStore.getState().resetDesktopForTest();
  });

  it("clears redacted desktop projection immediately on disable, enforces fixed-category UUID notifications without free-text inputs, navigates deep links with zero side effects, rejects duplicate query & out-of-order seq frames, and recovers read-only on stream drop", async () => {
    const harness = createDesktopHarness();
    setWorkspaceBridgeClient(harness.client);

    const { unmount } = render(<App />);
    act(() => {
      useNavigationStore.getState().openSettings("desktop");
    });

    await waitFor(() => {
      expect(
        screen.getByTestId("desktop-integration-card"),
      ).toBeInTheDocument();
    });
    // The user-facing desktop section carries no notification-test / deep-link tools
    expect(screen.queryByTestId("desktop-notification-section")).toBeNull();
    expect(screen.queryByTestId("desktop-deeplink-input")).toBeNull();

    // 1. Default off -> projection slot is cleared
    expect(screen.getByTestId("desktop-shared-cleared")).toBeInTheDocument();
    expect(screen.queryByTestId("desktop-shared-projection")).toBeNull();

    // Enable sharing -> shows only redacted count + fixed label
    fireEvent.click(screen.getByTestId("desktop-sharing-switch"));
    await waitFor(() => {
      expect(harness.spies.setSharingEnabled).toHaveBeenCalledWith(true);
      expect(
        screen.getByTestId("desktop-shared-projection"),
      ).toHaveTextContent("Accounts (identities hidden)");
      expect(
        screen.getByTestId("desktop-shared-account-count"),
      ).toHaveTextContent("账号数：3");
    });

    // Disable sharing -> immediately clears projection display
    fireEvent.click(screen.getByTestId("desktop-sharing-switch"));
    await waitFor(() => {
      expect(harness.spies.setSharingEnabled).toHaveBeenCalledWith(false);
      expect(screen.getByTestId("desktop-shared-cleared")).toBeInTheDocument();
    });
    expect(screen.queryByTestId("desktop-shared-projection")).toBeNull();

    // 2. Out-of-order older `seq` watch frames (including > 2^53 UInt64) are rejected
    const desktopDroppedBefore =
      useDesktopStore.getState().desktopWatermark.droppedCount;
    act(() => {
      harness.emitDesktop({
        seq: "9007199254740993",
        trayAvailable: true,
        notificationsAvailable: true,
        notificationPermission: "unknown",
        sharingEnabled: false,
        privacyShield: false,
        sharedProjection: null,
        pendingNavigation: null,
        lastNotice: null,
      });
      // Late out-of-order frame with seq = 9007199254740992 trying to resurrect sharedProjection
      harness.emitDesktop({
        seq: "9007199254740992",
        trayAvailable: true,
        notificationsAvailable: true,
        notificationPermission: "unknown",
        sharingEnabled: true,
        privacyShield: false,
        sharedProjection: {
          accountCount: 99,
          label: "Stale resurrected projection",
        },
        pendingNavigation: null,
        lastNotice: null,
      });
    });

    expect(screen.queryByTestId("desktop-shared-projection")).toBeNull();
    expect(useDesktopStore.getState().desktopWatermark.droppedCount).toBe(
      desktopDroppedBefore + 1,
    );

    openSection("高级与诊断");
    expect(screen.getByTestId("desktop-dropped-frames")).toHaveTextContent(
      String(desktopDroppedBefore + 1),
    );

    // 3. Fixed-category local notification test: zero free-text input or native <select> elements, handles `notificationDenied`
    const noticeSection = screen.getByTestId("desktop-notification-section");
    expect(
      noticeSection.querySelectorAll("input, textarea, select"),
    ).toHaveLength(0);

    const categorySelectTrigger = screen.getByTestId(
      "desktop-notice-category-select",
    );
    expect(categorySelectTrigger).toHaveTextContent("额度摘要更新");
    fireEvent.keyDown(categorySelectTrigger, { key: "ArrowDown" });
    const categoryOptions = await screen.findAllByRole("option");
    expect(categoryOptions.map((o) => o.textContent)).toEqual([
      "额度摘要更新",
    ]);

    const initialUuid = screen.getByTestId("desktop-notice-uuid").textContent!;
    expect(initialUuid).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/,
    );

    harness.spies.sendTestNotification.mockImplementationOnce(
      async (category, correlationUuid) => {
        const deniedRes: NotificationResultDTO = {
          category,
          correlationUuid,
          status: "notificationDenied",
        };
        harness.emitDesktop({
          seq: "9007199254740994",
          trayAvailable: true,
          notificationsAvailable: true,
          notificationPermission: "denied",
          sharingEnabled: false,
          privacyShield: false,
          sharedProjection: null,
          pendingNavigation: null,
          lastNotice: deniedRes,
        });
        return deniedRes;
      },
    );

    fireEvent.click(
      screen.getByRole("option", { name: "额度摘要更新" }),
    );
    fireEvent.click(screen.getByTestId("desktop-send-notice-btn"));

    await waitFor(() => {
      expect(harness.spies.sendTestNotification).toHaveBeenCalledWith(
        "quota",
        initialUuid,
      );
      expect(screen.getByTestId("desktop-notice-result")).toHaveTextContent(
        "系统拒绝了通知",
      );
      expect(screen.getByTestId("desktop-notice-result")).toHaveTextContent(
        "额度摘要更新 · 已拒绝",
      );
    });
    openSection("桌面与通知");
    expect(
      screen.getByTestId("desktop-notification-permission"),
    ).toHaveTextContent("已拒绝");
    expect(
      screen.getByTestId("desktop-notification-permission"),
    ).not.toHaveTextContent("denied");
    openSection("高级与诊断");

    // 4. Controlled deep links: duplicate query key rejected, valid link navigates ONLY with zero side-effect commands
    const deepLinkInput = screen.getByTestId("desktop-deeplink-input");
    fireEvent.change(deepLinkInput, {
      target: {
        value: "cpaquota://open?workspace=quotas&workspace=chat",
      },
    });
    fireEvent.click(screen.getByTestId("desktop-deeplink-submit-btn"));

    await waitFor(() => {
      expect(screen.getByTestId("desktop-deeplink-error")).toHaveTextContent(
        "跳转链接格式无效，仅支持打开应用内指定页面",
      );
    });
    // Still on 高级与诊断 after the rejected deep link
    expect(
      screen.getByTestId("settings-advanced-section"),
    ).toBeInTheDocument();
    expect(useNavigationStore.getState().settingsSection).toBe("advanced");

    // Valid deep link via submitDeepLink -> switches workspace to Usage with zero side-effect calls
    harness.spies.handleDeepLink.mockImplementationOnce(async () => {
      const res: DeepLinkResultDTO = {
        workspace: "usage",
        accountId: "",
        sessionId: "",
      };
      harness.emitDesktop({
        seq: "9007199254740995",
        trayAvailable: true,
        notificationsAvailable: true,
        notificationPermission: "denied",
        sharingEnabled: false,
        privacyShield: false,
        sharedProjection: null,
        pendingNavigation: res,
        lastNotice: null,
      });
      return res;
    });

    fireEvent.change(deepLinkInput, {
      target: { value: "cpaquota://open?workspace=usage" },
    });
    fireEvent.click(screen.getByTestId("desktop-deeplink-submit-btn"));

    await waitFor(() => {
      expect(screen.getByTestId("cap-usage-workspace")).toBeInTheDocument();
    });

    // Zero automatic command side effects from deep link navigation
    expect(harness.spies.connect).not.toHaveBeenCalled();
    expect(harness.spies.refreshAllQuota).not.toHaveBeenCalled();

    // 5. Unexpected watch stream close recovers strictly via read-only getState, never re-executing commands
    const getDesktopCallsBefore =
      harness.spies.getDesktopState.mock.calls.length;
    const notifyCallsBefore =
      harness.spies.sendTestNotification.mock.calls.length;

    act(() => {
      harness.closeDesktopStream();
    });

    await waitFor(() => {
      expect(harness.spies.getDesktopState.mock.calls.length).toBeGreaterThan(
        getDesktopCallsBefore,
      );
    });
    expect(harness.spies.sendTestNotification).toHaveBeenCalledTimes(
      notifyCallsBefore,
    );

    unmount();
    expect(harness.desktopWatchClosedCount()).toBeGreaterThanOrEqual(1);
  });

  it("maps all 5 backend deep-link targets (quotas/usage/chat/accounts/connection) onto the desktop IA with zero command side effects, including account-alias links", async () => {
    const harness = createDesktopHarness();
    setWorkspaceBridgeClient(harness.client);
    render(<App />);

    await waitFor(() => {
      expect(useDesktopStore.getState().desktopWatermark.initialized).toBe(
        true,
      );
    });

    let seq = 100n;
    const pushDeepLink = (workspace: string, accountId = "", sessionId = "") => {
      seq += 1n;
      act(() => {
        harness.emitDesktop({
          seq: seq.toString(),
          trayAvailable: true,
          notificationsAvailable: true,
          notificationPermission: "unknown",
          sharingEnabled: false,
          privacyShield: false,
          sharedProjection: null,
          pendingNavigation: { workspace, accountId, sessionId },
          lastNotice: null,
        });
      });
    };
    const nav = () => useNavigationStore.getState();

    act(() => {
      nav().setQuotaView("cards");
    });

    // usage -> usage
    pushDeepLink("usage");
    await waitFor(() => {
      expect(nav().activeWorkspace).toBe("usage");
    });
    expect(screen.getByTestId("cap-usage-workspace")).toBeInTheDocument();

    // chat -> chat
    pushDeepLink("chat");
    await waitFor(() => {
      expect(nav().activeWorkspace).toBe("chat");
    });

    // quotas -> quotas (view untouched)
    pushDeepLink("quotas");
    await waitFor(() => {
      expect(nav().activeWorkspace).toBe("quotas");
    });
    expect(nav().quotaView).toBe("cards");
    expect(screen.getByTestId("quota-page")).toHaveAttribute(
      "data-quota-view",
      "cards",
    );

    // accounts -> navigates to 控制台 额度与账号 (`pool`) without mutating user's quotaView preference
    pushDeepLink("chat");
    await waitFor(() => {
      expect(nav().activeWorkspace).toBe("chat");
    });
    pushDeepLink("accounts");
    await waitFor(() => {
      expect(nav().activeLens).toBe("nexus");
      expect(nav().nexusCabin).toBe("pool");
    });
    expect(nav().activeWorkspace).toBe("quotas");
    expect(nav().quotaView).toBe("cards");
    expect(screen.getByTestId("quota-page")).toHaveAttribute(
      "data-quota-view",
      "cards",
    );

    // connection -> settings / connection
    pushDeepLink("connection");
    await waitFor(() => {
      expect(nav().activeWorkspace).toBe("settings");
      expect(nav().settingsSection).toBe("connection");
    });
    expect(screen.getByTestId("connection-state-card")).toBeInTheDocument();

    // Account-alias deep link keeps opening Quotas only (no detail, no reads)
    pushDeepLink("quotas", "alias-codex-01");
    await waitFor(() => {
      expect(nav().activeWorkspace).toBe("quotas");
    });
    expect(nav().quotaDetailAccountId).toBeNull();

    // Zero command side effects from any host-pushed deep link
    expect(harness.spies.connect).not.toHaveBeenCalled();
    expect(harness.spies.refreshAllQuota).not.toHaveBeenCalled();
    expect(harness.spies.setSharingEnabled).not.toHaveBeenCalled();
    expect(harness.spies.sendTestNotification).not.toHaveBeenCalled();
    expect(harness.spies.handleDeepLink).not.toHaveBeenCalled();
  });

  it("supports Appearance live preview, Library pending-item auto-merge + unsaved section-switch guard (LNK-08), and Advanced redacted diagnostics copy", async () => {
    const harness = createDesktopHarness();
    const shell = createShellHarness();
    const updateLibrarySpy = vi.fn(async (_lib: ChatLibrary) => {});
    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...shell.client.chat!,
        getLibrary: async () => ({
          globalRules: "",
          memoryEnabled: true,
          searchProvider: "",
          memories: [],
          skills: [],
        }),
        updateLibrary: updateLibrarySpy,
      },
    });

    const writeTextSpy = vi.fn(async (_text: string) => {});
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: writeTextSpy },
    });

    render(<App />);
    act(() => {
      useNavigationStore.getState().openSettings("appearance");
    });

    // 1. Appearance section: intuitive font labels + live typography preview reactivity
    const preview = await screen.findByTestId("appearance-typography-preview");
    expect(preview).toHaveAttribute("data-message-style", "bubbles");
    expect(preview).toHaveAttribute("data-reading-serif", "false");
    expect(preview).toHaveAttribute("data-font-size", "15");
    expect(
      within(screen.getByRole("group", { name: "消息字号" }))
        .getAllByRole("button")
        .map((r) => r.textContent),
    ).toEqual(["紧凑 (14)", "标准 (15)", "舒展 (16)"]);

    fireEvent.click(screen.getByRole("button", { name: "舒展 (16)" }));
    fireEvent.click(screen.getByRole("button", { name: "衬线" }));
    fireEvent.click(screen.getByRole("button", { name: "文档流" }));
    expect(preview).toHaveAttribute("data-font-size", "16");
    expect(preview).toHaveAttribute("data-reading-serif", "true");
    expect(preview).toHaveAttribute("data-message-style", "flow");

    // 2. Library section (LNK-08): Save disabled when clean; unsaved section switch shows Dialog; Save auto-merges pending inputs
    fireEvent.click(screen.getByTestId("settings-nav-library"));
    const saveBtn = await screen.findByTestId("library-save-btn");
    expect(saveBtn).toBeDisabled();

    fireEvent.change(screen.getByTestId("library-new-memory-input"), {
      target: { value: "默认输出中文技术分析" },
    });
    fireEvent.change(screen.getByTestId("library-new-skill-command"), {
      target: { value: "/Check" },
    });
    fireEvent.change(screen.getByTestId("library-new-skill-template"), {
      target: { value: "请检查以下实现的边界条件：" },
    });
    expect(saveBtn).not.toBeDisabled();

    // Attempt to switch section while dirty -> confirmation dialog blocks loss
    fireEvent.click(screen.getByTestId("settings-nav-appearance"));
    expect(
      await screen.findByTestId("settings-unsaved-dialog"),
    ).toBeInTheDocument();
    expect(useNavigationStore.getState().settingsSection).toBe("library");

    // Stay and save -> pending memory and pending skill are merged without clicking "添加"
    fireEvent.click(screen.getByTestId("settings-unsaved-stay-btn"));
    expect(screen.queryByTestId("settings-unsaved-dialog")).toBeNull();
    expect(screen.getByTestId("library-new-memory-input")).toHaveValue(
      "默认输出中文技术分析",
    );

    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(updateLibrarySpy).toHaveBeenCalledTimes(1);
    });
    expect(updateLibrarySpy.mock.calls[0]![0]).toMatchObject({
      memories: [
        expect.objectContaining({
          content: "默认输出中文技术分析",
          enabled: true,
        }),
      ],
      skills: [
        expect.objectContaining({
          command: "check",
          template: "请检查以下实现的边界条件：",
          enabled: true,
        }),
      ],
    });
    expect(screen.getByTestId("library-save-btn")).toBeDisabled();

    // Discard path: edit rules -> switch section -> confirm discard -> navigates cleanly
    fireEvent.change(screen.getByTestId("library-global-rules-input"), {
      target: { value: "临时未保存规则" },
    });
    fireEvent.click(screen.getByTestId("settings-nav-advanced"));
    expect(
      await screen.findByTestId("settings-unsaved-dialog"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("settings-unsaved-discard-btn"));

    // 3. Advanced section: plain Chinese diagnostic labels + redacted diagnostic summary copy (zero secrets/URLs)
    await waitFor(() => {
      expect(useNavigationStore.getState().settingsSection).toBe("advanced");
    });
    expect(screen.getByTestId("advanced-connection-state")).toHaveTextContent(
      "尚未配置",
    );

    fireEvent.click(screen.getByTestId("advanced-copy-diagnostics-btn"));
    await waitFor(() => {
      expect(writeTextSpy).toHaveBeenCalledTimes(1);
      expect(
        screen.getByTestId("advanced-copy-diagnostics-btn"),
      ).toHaveTextContent("已复制诊断摘要");
    });
    const copiedSummary = writeTextSpy.mock.calls[0]![0];
    expect(copiedSummary).toContain("CPA Quota 诊断摘要（已脱敏）");
    expect(copiedSummary).toContain("连接状态: 尚未配置");
    expect(copiedSummary).toContain("会话代次:");
    expect(copiedSummary).toContain("凭据修订号:");
    expect(copiedSummary).toContain("快照序号:");
    expect(copiedSummary).toContain("对话调用密钥状态:");
    expect(copiedSummary).not.toContain("https://");
  });

  it("blocks closing SettingsModal via Escape or close button when LibrarySection has unsaved edits until user explicitly discards", async () => {
    const harness = createDesktopHarness();
    const shell = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...shell.client.chat!,
        getLibrary: async () => ({
          globalRules: "",
          memoryEnabled: true,
          searchProvider: "",
          memories: [],
          skills: [],
        }),
      },
    });

    render(<App />);
    act(() => {
      useNavigationStore.getState().openSettings("library");
    });

    const modal = await screen.findByTestId("settings-modal-dialog");
    expect(modal).toBeInTheDocument();

    const rulesInput = await screen.findByTestId("library-global-rules-input");
    fireEvent.change(rulesInput, { target: { value: "未保存的预设库规则" } });
    expect(screen.getByTestId("library-unsaved-indicator")).toBeInTheDocument();

    // 1. Clicking modal close button triggers unsaved confirmation dialog instead of closing immediately
    fireEvent.click(screen.getByTestId("settings-modal-close-btn"));
    const closeGuardDialog = await screen.findByTestId("settings-unsaved-dialog");
    expect(closeGuardDialog).toBeInTheDocument();
    expect(screen.getByTestId("settings-unsaved-discard-btn")).toHaveTextContent(
      "放弃修改并关闭",
    );
    expect(useNavigationStore.getState().settingsModalOpen).toBe(true);
    expect(screen.getByTestId("settings-modal-dialog")).toBeInTheDocument();

    // Choosing "继续编辑" keeps modal open and preserves unsaved draft
    fireEvent.click(screen.getByTestId("settings-unsaved-stay-btn"));
    await waitFor(() => {
      expect(screen.queryByTestId("settings-unsaved-dialog")).toBeNull();
    });
    expect(screen.getByTestId("settings-modal-dialog")).toBeInTheDocument();
    expect(screen.getByTestId("library-global-rules-input")).toHaveValue(
      "未保存的预设库规则",
    );

    // 2. Pressing Escape on SettingsModal also triggers the unsaved confirmation guard
    fireEvent.keyDown(screen.getByTestId("settings-modal-dialog"), {
      key: "Escape",
    });
    expect(
      await screen.findByTestId("settings-unsaved-dialog"),
    ).toBeInTheDocument();
    expect(useNavigationStore.getState().settingsModalOpen).toBe(true);

    // Confirming "放弃修改并关闭" closes SettingsModal cleanly
    fireEvent.click(screen.getByTestId("settings-unsaved-discard-btn"));
    await waitFor(() => {
      expect(screen.queryByTestId("settings-modal-dialog")).toBeNull();
    });
    expect(useNavigationStore.getState().settingsModalOpen).toBe(false);
  });
});
