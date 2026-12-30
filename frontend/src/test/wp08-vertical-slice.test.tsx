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
  AccountDetailDTO,
  ConnectionEvent,
  ConnectionReceipt,
  ConnectionSnapshot,
  ConnectRequest,
  DiagnosticsSnapshotDTO,
  OperationReceipt,
  QuotaWorkspaceSnapshot,
  SecretInputResult,
} from "@/bindings/system";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { formatCreditsSummary } from "@/lib/formatters";
import { useNavigationStore } from "@/stores/navigation-store";
import { usePreferencesStore } from "@/stores/preferences-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

/** 5A-Refined shell navigation helper: Studio <-> Nexus 4-cabin LeftRail + TopBar Settings modal. */
function gotoWorkspace(label: "对话" | "额度" | "用量" | "设置") {
  const closeSettingsBtn = screen.queryByTestId("settings-modal-close-btn");
  if (label === "设置") {
    if (!closeSettingsBtn) {
      fireEvent.click(screen.getByTestId("topbar-settings-btn"));
    }
    return;
  }
  if (closeSettingsBtn) {
    fireEvent.click(closeSettingsBtn);
  }
  if (label === "对话") {
    fireEvent.click(
      within(screen.getByTestId("lens-switcher")).getByRole("button", {
        name: "对话",
      }),
    );
    return;
  }
  fireEvent.click(
    within(screen.getByTestId("lens-switcher")).getByRole("button", {
      name: "控制台",
    }),
  );
  const cabinLabel = label === "额度" ? "额度与账号" : "用量与日志";
  fireEvent.click(
    within(screen.getByRole("navigation", { name: "主工作区导航" })).getByRole(
      "button",
      { name: cabinLabel },
    ),
  );
}

interface MockBridgeHarness {
  client: WorkspaceBridgeClient;
  emitConnection: (snapshot: ConnectionSnapshot, kind?: string) => void;
  emitQuota: (snapshot: QuotaWorkspaceSnapshot) => void;
  connectionWatchClosedCount: () => number;
  quotaWatchClosedCount: () => number;
  spies: {
    getConnectionSnapshot: ReturnType<typeof vi.fn<() => Promise<ConnectionSnapshot>>>;
    promptManagementKey: ReturnType<
      typeof vi.fn<(serverAddress: string) => Promise<SecretInputResult>>
    >;
    connect: ReturnType<
      typeof vi.fn<(req: ConnectRequest) => Promise<ConnectionReceipt>>
    >;
    cancelConnect: ReturnType<typeof vi.fn<(intentId: string) => Promise<void>>>;
    forgetConnection: ReturnType<typeof vi.fn<() => Promise<void>>>;
    restoreSaved: ReturnType<typeof vi.fn<() => Promise<ConnectionSnapshot>>>;
    getQuotaSnapshot: ReturnType<
      typeof vi.fn<() => Promise<QuotaWorkspaceSnapshot>>
    >;
    refreshAll: ReturnType<
      typeof vi.fn<(force: boolean) => Promise<OperationReceipt>>
    >;
    refreshAccount: ReturnType<
      typeof vi.fn<
        (accountId: string, force: boolean) => Promise<OperationReceipt>
      >
    >;
    cancelRefresh: ReturnType<
      typeof vi.fn<(epoch: string, operationId: string) => Promise<void>>
    >;
    getAccountDetail: ReturnType<
      typeof vi.fn<(accountId: string) => Promise<AccountDetailDTO>>
    >;
    getDiagnostics: ReturnType<
      typeof vi.fn<() => Promise<DiagnosticsSnapshotDTO>>
    >;
  };
}

function createMockBridgeHarness(options?: {
  initialConnection?: ConnectionSnapshot;
  initialQuota?: QuotaWorkspaceSnapshot;
  initialDiagnostics?: DiagnosticsSnapshotDTO;
}): MockBridgeHarness {
  let currentConn: ConnectionSnapshot = options?.initialConnection ?? {
    state: "unconfigured",
    epoch: "100",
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

  let currentQuota: QuotaWorkspaceSnapshot = options?.initialQuota ?? {
    epoch: "100",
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

  const currentDiagnostics: DiagnosticsSnapshotDTO =
    options?.initialDiagnostics ?? {
      epoch: currentConn.epoch,
      accounts: [],
    };

  const connListeners = new Set<(ev: ConnectionEvent) => void>();
  const quotaListeners = new Set<(snap: QuotaWorkspaceSnapshot) => void>();
  let connClosed = 0;
  let quotaClosed = 0;

  const spies = {
    getConnectionSnapshot: vi.fn(async () => currentConn),
    promptManagementKey: vi.fn(
      async (_serverAddress: string): Promise<SecretInputResult> => ({
        cancelled: false,
        handleId: "hdl-once-001",
        hint: "••••7c9a",
      }),
    ),
    connect: vi.fn(
      async (_req: ConnectRequest): Promise<ConnectionReceipt> => ({
        epoch: currentConn.epoch,
        operationId: "intent-op-1",
        intentId: "intent-op-1",
      }),
    ),
    cancelConnect: vi.fn(async (_intentId: string) => {}),
    forgetConnection: vi.fn(async () => {}),
    restoreSaved: vi.fn(async () => currentConn),
    getQuotaSnapshot: vi.fn(async () => currentQuota),
    refreshAll: vi.fn(
      async (_force: boolean): Promise<OperationReceipt> => ({
        epoch: currentQuota.epoch,
        operationId: "op-manual-refresh",
      }),
    ),
    refreshAccount: vi.fn(
      async (_accountId: string, _force: boolean): Promise<OperationReceipt> => ({
        epoch: currentQuota.epoch,
        operationId: "op-single-refresh",
      }),
    ),
    cancelRefresh: vi.fn(async (_epoch: string, _operationId: string) => {}),
    getAccountDetail: vi.fn(async (accountId: string) => {
      const found = currentQuota.accounts.find((a) => a.accountId === accountId);
      if (!found) {
        throw new Error("accountNotFound");
      }
      return found;
    }),
    getDiagnostics: vi.fn(async () => currentDiagnostics),
  };

  const emitConnection = (snapshot: ConnectionSnapshot, kind = "snapshot") => {
    currentConn = snapshot;
    const ev: ConnectionEvent = {
      version: 1,
      epoch: snapshot.epoch,
      operationId: snapshot.intentId,
      seq: snapshot.seq,
      kind,
      payload: snapshot,
    };
    for (const fn of connListeners) {
      fn(ev);
    }
  };

  const emitQuota = (snapshot: QuotaWorkspaceSnapshot) => {
    currentQuota = snapshot;
    for (const fn of quotaListeners) {
      fn(snapshot);
    }
  };

  const client: WorkspaceBridgeClient = {
    connection: {
      isAvailable: () => true,
      getSnapshot: () => spies.getConnectionSnapshot(),
      promptManagementKey: (addr) => spies.promptManagementKey(addr),
      connect: (req) => spies.connect(req),
      cancelConnect: (id) => spies.cancelConnect(id),
      forgetConnection: () => spies.forgetConnection(),
      restoreSaved: () => spies.restoreSaved(),
      watch(onEvent) {
        connListeners.add(onEvent);
        queueMicrotask(() => {
          if (connListeners.has(onEvent)) {
            onEvent({
              version: 1,
              epoch: currentConn.epoch,
              operationId: currentConn.intentId,
              seq: currentConn.seq,
              kind: "snapshot",
              payload: currentConn,
            });
          }
        });
        return () => {
          connListeners.delete(onEvent);
          connClosed++;
        };
      },
    },
    quota: {
      isAvailable: () => true,
      getSnapshot: () => spies.getQuotaSnapshot(),
      refreshAll: (force) => spies.refreshAll(force),
      refreshAccount: (id, force) => spies.refreshAccount(id, force),
      cancelRefresh: (ep, opId) => spies.cancelRefresh(ep, opId),
      getAccountDetail: (id) => spies.getAccountDetail(id),
      getDiagnostics: () => spies.getDiagnostics(),
      watch(onSnapshot) {
        quotaListeners.add(onSnapshot);
        queueMicrotask(() => {
          if (quotaListeners.has(onSnapshot)) {
            onSnapshot(currentQuota);
          }
        });
        return () => {
          quotaListeners.delete(onSnapshot);
          quotaClosed++;
        };
      },
    },
  };

  return {
    client,
    emitConnection,
    emitQuota,
    connectionWatchClosedCount: () => connClosed,
    quotaWatchClosedCount: () => quotaClosed,
    spies,
  };
}

function makeSampleAccount(
  overrides: Partial<AccountDetailDTO> & Pick<AccountDetailDTO, "accountId" | "displayName">,
): AccountDetailDTO {
  return {
    provider: "codex",
    reader: "plugin",
    disabled: false,
    unavailable: false,
    plan: "Pro",
    source: "live",
    fetchedAt: "2026-11-28T18:00:00Z",
    observedAt: "2026-11-28T18:00:00Z",
    isStale: false,
    fiveHour: {
      id: "primary",
      title: "5h 主窗口",
      durationSeconds: "18000",
      usedFraction: 1.25,
      remainingFraction: 0,
      resetAt: "2026-11-28T23:00:00Z",
      allowed: false,
      limitReached: true,
    },
    sevenDay: {
      id: "secondary",
      title: "7d 周窗口",
      durationSeconds: "604800",
      usedFraction: 0.35,
      remainingFraction: 0.65,
      resetAt: "2026-12-05T00:00:00Z",
      allowed: true,
      limitReached: false,
    },
    windows: [
      {
        id: "primary",
        title: "5h 主窗口",
        durationSeconds: "18000",
        usedFraction: 1.25,
        remainingFraction: 0,
        resetAt: "2026-11-28T23:00:00Z",
        allowed: false,
        limitReached: true,
      },
      {
        id: "secondary",
        title: "7d 周窗口",
        durationSeconds: "604800",
        usedFraction: 0.35,
        remainingFraction: 0.65,
        resetAt: "2026-12-05T00:00:00Z",
        allowed: true,
        limitReached: false,
      },
    ],
    metrics: [
      {
        id: "monthly_spend",
        label: "月度已用账单",
        unit: "USD",
        format: "currency",
        currency: "USD",
        value: 5,
      },
      {
        id: "unknown_ratio",
        label: "附加摘要未定指标",
        unit: "",
        format: "text",
        currency: "",
        value: null,
      },
    ],
    credits: null,
    lastError: null,
    ...overrides,
  };
}

describe("WP-08 Vertical Slice: Connection + Quota + Diagnostics (INV-002/003/011/012/032/033)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
  });

  it("guides from unconfigured Quotas -> Connection, enforces zero plaintext key input in DOM, handles native prompt cancel/accept, invalidates handleId on URL edit, and cancels in-flight connect", async () => {
    const harness = createMockBridgeHarness();
    setWorkspaceBridgeClient(harness.client);

    const { container, unmount } = render(<App />);

    // Open Quotas (chat is the default home) in unconfigured state -> shows unconnected guidance card
    gotoWorkspace("额度");
    await waitFor(() => {
      expect(screen.getByTestId("quota-unconnected-guide")).toBeInTheDocument();
    });
    expect(harness.spies.restoreSaved).toHaveBeenCalledTimes(1);

    // Click shortcut button to jump to Connection workspace
    fireEvent.click(screen.getByTestId("goto-connection-btn"));
    // Connection phase is shown in Chinese, never the raw enum
    expect(screen.getByTestId("connection-state-badge")).toHaveTextContent("未连接");
    expect(screen.getByTestId("connection-state-badge")).not.toHaveTextContent("unconfigured");

    // INV-002: Strictly zero password / plaintext management key input elements in DOM (including portals)!
    expect(document.querySelector('input[type="password"]')).toBeNull();
    const allInputs = screen
      .getByTestId("settings-modal-dialog")
      .querySelectorAll("input");
    expect(allInputs).toHaveLength(1);
    expect(allInputs[0]?.id).toBe("cpa-server-url-input");

    const urlInput = screen.getByLabelText("CPA 服务器 HTTPS 地址");
    fireEvent.change(urlInput, {
      target: { value: "https://cpa-one.example.com" },
    });

    // 1. User cancels native secret dialog -> no handle stored, submit stays disabled
    harness.spies.promptManagementKey.mockResolvedValueOnce({
      cancelled: true,
      handleId: "",
      hint: "",
    });
    fireEvent.click(screen.getByTestId("prompt-management-key-btn"));

    await waitFor(() => {
      expect(screen.getByTestId("prompt-secret-notice")).toHaveTextContent(
        "已取消输入服务管理密钥。",
      );
    });
    expect(screen.getByTestId("submit-connect-btn")).toBeDisabled();

    // 2. User completes native secret dialog -> handle stored in memory, only hint shown in DOM
    harness.spies.promptManagementKey.mockResolvedValueOnce({
      cancelled: false,
      handleId: "secret-handle-sensitive-id-1",
      hint: "••••88aa",
    });
    fireEvent.click(screen.getByTestId("prompt-management-key-btn"));

    await waitFor(() => {
      expect(screen.getByTestId("secret-handle-badge")).toHaveTextContent(
        "已就绪 · ••••88aa",
      );
    });
    expect(screen.getByTestId("submit-connect-btn")).not.toBeDisabled();
    // Raw handleId itself is never printed into visible DOM
    expect(container.textContent).not.toContain("secret-handle-sensitive-id-1");

    // 3. Modifying serverAddress immediately invalidates old handleId!
    fireEvent.change(urlInput, {
      target: { value: "https://cpa-changed.example.com" },
    });
    expect(screen.getByTestId("handle-invalidated-warning")).toBeInTheDocument();
    expect(screen.getByTestId("secret-handle-badge")).toHaveTextContent(
      "尚未输入密钥",
    );
    expect(screen.getByTestId("submit-connect-btn")).toBeDisabled();

    // 4. Re-prompt for the new address, toggle remember=false, submit connect, and cancel in-flight connect
    harness.spies.promptManagementKey.mockResolvedValueOnce({
      cancelled: false,
      handleId: "secret-handle-valid-2",
      hint: "••••99bb",
    });
    fireEvent.click(screen.getByTestId("prompt-management-key-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("submit-connect-btn")).not.toBeDisabled();
    });

    fireEvent.click(
      screen.getByRole("switch", { name: "记住连接凭据到系统保险箱" }),
    );

    harness.spies.connect.mockImplementationOnce(async () => {
      harness.emitConnection({
        state: "connecting",
        epoch: "100",
        credentialRevision: "0",
        seq: "2",
        serverAddress: "",
        candidateAddress: "https://cpa-changed.example.com",
        intentId: "intent-cancel-77",
        isRememberedInVault: false,
        lastAttempt: "validating",
        lastError: "",
        tainted: false,
      });
      return {
        epoch: "100",
        operationId: "intent-cancel-77",
        intentId: "intent-cancel-77",
      };
    });

    fireEvent.click(screen.getByTestId("submit-connect-btn"));

    await waitFor(() => {
      expect(harness.spies.connect).toHaveBeenCalledWith({
        serverAddress: "https://cpa-changed.example.com",
        secretHandleId: "secret-handle-valid-2",
        remember: false,
      });
      expect(screen.getByTestId("connection-state-badge")).toHaveTextContent("连接中");
    });
    // Handle was consumed and cleared immediately upon submit
    expect(screen.getByTestId("secret-handle-badge")).toHaveTextContent(
      "尚未输入密钥",
    );

    // Click Cancel Connect -> passes exact intentId
    fireEvent.click(screen.getByTestId("cancel-connect-btn"));
    await waitFor(() => {
      expect(harness.spies.cancelConnect).toHaveBeenCalledWith(
        "intent-cancel-77",
      );
    });

    // Unmount closes watch channels cleanly
    unmount();
    expect(harness.connectionWatchClosedCount()).toBe(1);
    expect(harness.quotaWatchClosedCount()).toBe(1);
  });

  it("streams progressive quota refresh after connect, passes exact (epoch, operationId) to cancelRefresh, and preserves live state across workspace navigation", async () => {
    const harness = createMockBridgeHarness();
    setWorkspaceBridgeClient(harness.client);

    render(<App />);
    gotoWorkspace("额度");
    await waitFor(() => {
      expect(screen.getByTestId("quota-unconnected-guide")).toBeInTheDocument();
    });

    // Simulate accepted connection + automatic progressive refresh via watch channels
    const acc1 = makeSampleAccount({
      accountId: "ep101-acc-1",
      displayName: "Codex 生产池 •••",
    });
    const acc2 = makeSampleAccount({
      accountId: "ep101-acc-2",
      displayName: "Codex 被动备份 •••",
      source: "passive",
      isStale: true,
      disabled: true,
      fiveHour: null,
      sevenDay: null,
      windows: [],
    });

    act(() => {
      harness.emitConnection({
        state: "connected",
        epoch: "101",
        credentialRevision: "1",
        seq: "2",
        serverAddress: "https://cpa-prod.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      });
      harness.emitQuota({
        epoch: "101",
        seq: "2",
        loaded: true,
        accounts: [acc1, acc2],
        operation: {
          operationId: "op-auto-refresh-901",
          phase: "refreshing",
          busy: true,
          planned: 4,
          processed: 2,
          succeeded: 1,
          failed: 0,
          skipped: 1,
        },
        capabilityWarning: {
          code: "upstreamFailure",
          scope: "management",
          status: 503,
          retryAt: "",
        },
        lastError: null,
      });
    });

    await waitFor(() => {
      expect(screen.getByTestId("shell-connection-badge")).toHaveTextContent(
        "CPA 服务 · cpa-prod.example.com",
      );
      // INV-033: the accepted epoch is kept as a machine-readable attribute, never visible copy
      expect(screen.getByTestId("shell-connection-badge")).toHaveAttribute("data-epoch", "101");
      expect(screen.getByTestId("shell-connection-badge").textContent).not.toContain("epoch");
      expect(screen.getByTestId("quota-operation-counters")).toHaveAttribute(
        "data-phase",
        "refreshing",
      );
    });

    // INV-012: exact processed / planned plus the succeeded / failed / skipped partition
    const counters = screen.getByTestId("quota-operation-counters");
    expect(counters).toHaveTextContent("2/4");
    expect(counters).toHaveTextContent("成功 1");
    expect(counters).toHaveTextContent("失败 0");
    expect(counters).toHaveTextContent("跳过 1");
    expect(within(counters).getByRole("progressbar")).toHaveAttribute(
      "aria-valuenow",
      "50",
    );
    // busy never opens a second batch
    expect(screen.getByTestId("quota-refresh-all-btn")).toBeDisabled();
    expect(screen.getByTestId("quota-sync-menu-btn")).toBeDisabled();
    expect(
      screen.getByTestId("quota-capability-warning"),
    ).toBeInTheDocument();

    // Navigate to Usage -> Chat -> back to Quotas: subscribed state is never lost
    gotoWorkspace("用量");
    gotoWorkspace("对话");
    gotoWorkspace("额度");

    expect(
      screen.getByTestId("quota-account-row-ep101-acc-1"),
    ).toHaveTextContent("已用 125%");
    expect(
      screen.getByTestId("quota-account-row-ep101-acc-1"),
    ).toHaveTextContent("余 0%");

    // Click Cancel Refresh -> exact (epoch, operationId) passed to QuotaService.cancelRefresh
    fireEvent.click(screen.getByTestId("quota-cancel-refresh-btn"));
    await waitFor(() => {
      expect(harness.spies.cancelRefresh).toHaveBeenCalledWith(
        "101",
        "op-auto-refresh-901",
      );
    });

    // Finish operation -> manual refresh, force refresh, and single-account refresh become clickable
    act(() => {
      harness.emitQuota({
        epoch: "101",
        seq: "3",
        loaded: true,
        accounts: [acc1, acc2],
        operation: {
          operationId: "op-auto-refresh-901",
          phase: "cancelled",
          busy: false,
          planned: 4,
          processed: 2,
          succeeded: 1,
          failed: 0,
          skipped: 2,
        },
        capabilityWarning: null,
        lastError: null,
      });
    });

    // Progress strip is gone once idle; the cancelled batch is summarised in one toast
    expect(screen.queryByTestId("quota-operation-counters")).toBeNull();
    expect(
      await screen.findByText("已取消同步 · 已同步 1 个账号，跳过 2 个"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("quota-refresh-all-btn"));
    expect(harness.spies.refreshAll).toHaveBeenCalledWith(false);

    // Split button: 强制同步 lives in the dropdown
    fireEvent.keyDown(screen.getByTestId("quota-sync-menu-btn"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("quota-force-refresh-all-btn"));
    expect(harness.spies.refreshAll).toHaveBeenCalledWith(true);

    // Row ⋯ menu: 刷新此账号
    fireEvent.keyDown(screen.getByTestId("quota-row-menu-ep101-acc-1"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("refresh-account-ep101-acc-1"));
    expect(harness.spies.refreshAccount).toHaveBeenCalledWith(
      "ep101-acc-1",
      true,
    );
  });

  it("retains previous connected server & quota list when switching servers fails, warns on tainted/decrypt_failed/storage_unavailable/pending, and cleans up on confirmed forgetConnection", async () => {
    const existingAcc = makeSampleAccount({
      accountId: "ep200-acc-keep",
      displayName: "保留的旧服务器账号 •••",
    });

    const harness = createMockBridgeHarness({
      initialConnection: {
        state: "connected",
        epoch: "200",
        credentialRevision: "1",
        seq: "1",
        serverAddress: "https://cpa-old.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      },
      initialQuota: {
        epoch: "200",
        seq: "1",
        loaded: true,
        accounts: [existingAcc],
        operation: {
          operationId: "op-200",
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
      },
    });
    setWorkspaceBridgeClient(harness.client);

    const { unmount } = render(<App />);
    gotoWorkspace("额度");
    await waitFor(() => {
      expect(
        screen.getByTestId("quota-account-row-ep200-acc-keep"),
      ).toBeInTheDocument();
    });

    // Switch to Settings (connection section) and attempt switching to a failing candidate server
    gotoWorkspace("设置");

    const urlInput = screen.getByLabelText("CPA 服务器 HTTPS 地址");
    fireEvent.change(urlInput, {
      target: { value: "https://cpa-bad-key.example.com" },
    });
    fireEvent.click(screen.getByTestId("prompt-management-key-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("submit-connect-btn")).not.toBeDisabled();
    });

    harness.spies.connect.mockImplementationOnce(async () => {
      harness.emitConnection({
        state: "connected",
        epoch: "200",
        credentialRevision: "1",
        seq: "3",
        serverAddress: "https://cpa-old.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "failed",
        lastError: "managementUnauthorized",
        tainted: false,
      });
      return {
        epoch: "200",
        operationId: "intent-bad-1",
        intentId: "intent-bad-1",
      };
    });

    fireEvent.click(screen.getByTestId("submit-connect-btn"));

    // Shows redacted error AND explicitly states old connection & old quota data are preserved
    await waitFor(() => {
      const alert = screen.getByTestId("switch-server-failed-alert");
      expect(alert).toHaveTextContent("managementUnauthorized");
      expect(alert).toHaveTextContent("已保留旧连接（https://cpa-old.example.com");
      expect(alert).toHaveTextContent("旧额度数据");
    });

    // Old quota list is completely intact!
    gotoWorkspace("额度");
    expect(
      screen.getByTestId("quota-account-row-ep200-acc-keep"),
    ).toBeInTheDocument();

    // Test forgetConnection with explicit secondary confirmation dialog
    gotoWorkspace("设置");
    fireEvent.click(screen.getByTestId("forget-connection-btn"));
    // Not called until secondary confirmation button is clicked
    expect(harness.spies.forgetConnection).not.toHaveBeenCalled();

    harness.spies.forgetConnection.mockImplementationOnce(async () => {
      const forgottenSnap: ConnectionSnapshot = {
        state: "unconfigured",
        epoch: "201",
        credentialRevision: "2",
        seq: "4",
        serverAddress: "",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: false,
        lastAttempt: "forgotten",
        lastError: "",
        tainted: false,
      };
      harness.spies.getConnectionSnapshot.mockResolvedValue(forgottenSnap);
      harness.spies.getQuotaSnapshot.mockResolvedValue({
        epoch: "201",
        seq: "2",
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
      });
      harness.emitConnection(forgottenSnap);
    });

    fireEvent.click(screen.getByTestId("confirm-forget-connection-btn"));

    await waitFor(() => {
      expect(harness.spies.forgetConnection).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId("connection-state-badge")).toHaveTextContent("未连接");
    });

    gotoWorkspace("额度");
    expect(screen.getByTestId("quota-unconnected-guide")).toBeInTheDocument();
    unmount();

    // Verify cold-start restoreSaved() failure surfacing (`decrypt_failed`, `storage_unavailable`, `pending`) + `tainted`
    for (const restoreErrCode of [
      "decrypt_failed",
      "storage_unavailable",
      "pending",
    ]) {
      useWorkspaceStore.getState().resetWorkspaceForTest();
      useNavigationStore.getState().resetNavigationForTest();

      const restoreHarness = createMockBridgeHarness({
        initialConnection: {
          state: "unconfigured",
          epoch: "300",
          credentialRevision: "0",
          seq: "2",
          serverAddress: "",
          candidateAddress: "https://cpa-corrupt.example.com",
          intentId: "",
          isRememberedInVault: false,
          lastAttempt: "failed",
          lastError: restoreErrCode,
          tainted: true,
        },
      });
      restoreHarness.spies.restoreSaved.mockRejectedValueOnce(
        new Error(restoreErrCode),
      );
      setWorkspaceBridgeClient(restoreHarness.client);

      const view = render(<App />);
      gotoWorkspace("设置");

      await waitFor(() => {
        expect(
          screen.getByTestId("connection-tainted-alert"),
        ).toBeInTheDocument();
        expect(screen.getByTestId("restore-error-banner")).toBeInTheDocument();
      });

      // Clicking "重新输入管理密钥" triggers native prompt entry
      fireEvent.click(screen.getByTestId("restore-reprompt-btn"));
      await waitFor(() => {
        expect(
          restoreHarness.spies.promptManagementKey,
        ).toHaveBeenCalledWith("https://cpa-corrupt.example.com");
      });

      view.unmount();
    }
  });

  it("drops stale-epoch and duplicate/out-of-order seq snapshots without rolling back workspace state (INV-033)", () => {
    const store = useWorkspaceStore.getState();

    // Apply authoritative huge 64-bit epoch = 2^53 + 1 ("9007199254740993"), seq = "5"
    expect(
      store.ingestConnectionSnapshot({
        state: "connected",
        epoch: "9007199254740993",
        credentialRevision: "1",
        seq: "5",
        serverAddress: "https://authoritative.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      }),
    ).toBe("applied");

    expect(
      useWorkspaceStore.getState().ingestQuotaSnapshot({
        epoch: "9007199254740993",
        seq: "5",
        loaded: true,
        accounts: [
          makeSampleAccount({
            accountId: "acc-fresh",
            displayName: "最新有效快照 •••",
          }),
        ],
        operation: {
          operationId: "op-5",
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
      }),
    ).toBe("applied");

    // 1. Stale epoch ("9007199254740992" == 2^53, which collides in IEEE-754 float!) MUST be rejected
    expect(
      useWorkspaceStore.getState().ingestConnectionSnapshot({
        state: "unconfigured",
        epoch: "9007199254740992",
        credentialRevision: "0",
        seq: "99",
        serverAddress: "",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: false,
        lastAttempt: "none",
        lastError: "",
        tainted: false,
      }),
    ).toBe("stale-epoch");

    expect(
      useWorkspaceStore.getState().ingestQuotaSnapshot({
        epoch: "9007199254740992",
        seq: "99",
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
      }),
    ).toBe("stale-epoch");

    // 2. Duplicate seq ("5") and late out-of-order seq ("4") in same epoch MUST be rejected
    expect(
      useWorkspaceStore.getState().ingestQuotaSnapshot({
        epoch: "9007199254740993",
        seq: "5",
        loaded: true,
        accounts: [],
        operation: {
          operationId: "op-dup",
          phase: "failed",
          busy: false,
          planned: 0,
          processed: 0,
          succeeded: 0,
          failed: 0,
          skipped: 0,
        },
        capabilityWarning: null,
        lastError: null,
      }),
    ).toBe("duplicate-or-late-seq");

    expect(
      useWorkspaceStore.getState().ingestConnectionSnapshot({
        state: "connecting",
        epoch: "9007199254740993",
        credentialRevision: "1",
        seq: "4",
        serverAddress: "https://stale-seq.example.com",
        candidateAddress: "https://stale-seq.example.com",
        intentId: "old",
        isRememberedInVault: false,
        lastAttempt: "validating",
        lastError: "",
        tainted: false,
      }),
    ).toBe("duplicate-or-late-seq");

    // Authoritative state remained completely intact!
    expect(useWorkspaceStore.getState().connectionSnapshot.serverAddress).toBe(
      "https://authoritative.example.com",
    );
    expect(useWorkspaceStore.getState().quotaSnapshot.accounts).toHaveLength(1);
    expect(
      useWorkspaceStore.getState().quotaSnapshot.accounts[0]?.displayName,
    ).toBe("最新有效快照 •••");
  });

  it("renders full AccountDetail in right-side detail panel (windows + metrics + all 5 credits states), enforces single unified account list without duplicate diagnostics-table, and keeps identical Go-masked text for visual and screen-reader aria-label/title (INV-032)", async () => {
    // Verify all 5 Credits states in pure formatter first
    expect(formatCreditsSummary(null).kind).toBe("missing");
    expect(
      formatCreditsSummary({
        hasCredits: null,
        unlimited: null,
        balance: null,
      }).kind,
    ).toBe("unknown");
    expect(
      formatCreditsSummary({
        hasCredits: false,
        unlimited: false,
        balance: null,
      }).kind,
    ).toBe("none");
    expect(
      formatCreditsSummary({
        hasCredits: true,
        unlimited: true,
        balance: null,
      }).kind,
    ).toBe("unlimited");
    expect(
      formatCreditsSummary({
        hasCredits: true,
        unlimited: false,
        balance: 42.5,
      }),
    ).toMatchObject({
      kind: "balance",
      headline: "余额 42.50",
    });

    const accounts: AccountDetailDTO[] = [
      makeSampleAccount({
        accountId: "acc-credits-balance",
        displayName: "主力池 •••",
        credits: { hasCredits: true, unlimited: false, balance: 18.75 },
        lastError: {
          code: "rateLimited",
          scope: "upstream",
          status: 429,
          retryAt: "2026-11-28T18:05:00Z",
        },
      }),
      makeSampleAccount({
        accountId: "acc-credits-unlimited",
        displayName: "企业无限池 •••",
        credits: { hasCredits: true, unlimited: true, balance: null },
      }),
      makeSampleAccount({
        accountId: "acc-credits-none",
        displayName: "无点数账号 •••",
        credits: { hasCredits: false, unlimited: false, balance: null },
      }),
      makeSampleAccount({
        accountId: "acc-credits-unknown",
        displayName: "被动未知账号 •••",
        credits: { hasCredits: null, unlimited: null, balance: null },
      }),
      makeSampleAccount({
        accountId: "acc-credits-missing",
        displayName: "缺失字段账号 •••",
        credits: null,
      }),
    ];

    const harness = createMockBridgeHarness({
      initialConnection: {
        state: "connected",
        epoch: "500",
        credentialRevision: "1",
        seq: "1",
        serverAddress: "https://cpa-diag.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      },
      initialQuota: {
        epoch: "500",
        seq: "1",
        loaded: true,
        accounts,
        operation: {
          operationId: "op-500",
          phase: "completed",
          busy: false,
          planned: 5,
          processed: 4,
          succeeded: 3,
          failed: 1,
          skipped: 1,
        },
        capabilityWarning: null,
        lastError: null,
      },
      initialDiagnostics: {
        epoch: "500",
        accounts: [
          {
            accountId: "diag-01",
            displayName: "•••",
            email: "•••",
            provider: "codex",
            reader: "plugin",
            status: "已启用",
            statusKind: "enabled",
            isStale: false,
            lastSuccess: "2026-11-28T18:00:00Z",
            lastError: null,
          },
          {
            accountId: "diag-02",
            displayName: "研发备份 •••",
            email: "未提供邮箱标识",
            provider: "xai",
            reader: "不支持",
            status: "unsupportedProvider",
            statusKind: "unavailable",
            isStale: true,
            lastSuccess: "",
            lastError: {
              code: "unsupportedProvider",
              scope: "local",
              status: 0,
              retryAt: "",
            },
          },
        ],
      },
    });
    setWorkspaceBridgeClient(harness.client);

    render(<App />);
    gotoWorkspace("额度");

    await waitFor(() => {
      expect(
        screen.getByTestId("detail-account-acc-credits-balance"),
      ).toBeInTheDocument();
    });

    // Open Account Detail -> calls QuotaService.getAccountDetail("acc-credits-balance")
    // Inside <App />, opens unified right-side 详情面板 (omni-inspector-dock)
    fireEvent.click(screen.getByTestId("detail-account-acc-credits-balance"));
    await waitFor(() => {
      expect(harness.spies.getAccountDetail).toHaveBeenCalledWith(
        "acc-credits-balance",
      );
      expect(
        screen.getByTestId("quota-account-detail-panel"),
      ).toBeInTheDocument();
    });
    expect(screen.getByTestId("omni-inspector-dock")).toBeInTheDocument();
    expect(
      screen.getByRole("complementary", { name: "详情面板" }),
    ).toBeInTheDocument();

    // Default: windows render, raw diagnostic identifiers stay hidden
    expect(screen.getByTestId("detail-windows-list")).toHaveTextContent(
      "5h 主窗口",
    );
    expect(screen.getByTestId("detail-windows-list")).not.toHaveTextContent(
      "18000s",
    );
    expect(screen.queryByTestId("detail-window-diagnostics")).toBeNull();
    expect(screen.getByTestId("detail-metrics-list")).toHaveTextContent(
      "$5.00",
    );
    expect(screen.getByTestId("detail-metrics-list")).toHaveTextContent("未知");
    expect(screen.getByTestId("detail-credits-headline")).toHaveTextContent(
      "余额 18.75",
    );
    expect(screen.getByTestId("detail-last-error")).toHaveTextContent(
      "请求过于频繁，请稍后再试",
    );
    expect(screen.getByTestId("detail-last-error")).not.toHaveTextContent(
      "rateLimited",
    );

    // Collapsible 详情: local time shown, exact upstream ISO kept as machine-readable datetime
    fireEvent.click(screen.getByRole("button", { name: "详情" }));
    expect(screen.getByTestId("detail-fetched-at")).toHaveAttribute(
      "datetime",
      "2026-11-28T18:00:00Z",
    );
    expect(screen.getByTestId("detail-fetched-at").textContent).not.toContain(
      "2026-11-28T",
    );
    // Localized reader label keeps visual === aria-label === title parity (INV-032)
    const detailReaderEl = within(
      screen.getByTestId("detail-meta-disclosure"),
    ).getByText("扩展渠道");
    expect(detailReaderEl.getAttribute("aria-label")).toBe("扩展渠道");
    expect(detailReaderEl.getAttribute("title")).toBe("扩展渠道");

    // "显示诊断字段" on -> window id / duration seconds and detailed error scope/status appear
    act(() => {
      usePreferencesStore.getState().update({ showDiagnosticFields: true });
    });
    expect(screen.getByTestId("detail-windows-list")).toHaveTextContent(
      "18000s",
    );
    expect(screen.getByTestId("detail-windows-list")).toHaveTextContent(
      "窗口标识：primary",
    );
    expect(screen.getByTestId("detail-last-error")).toHaveTextContent(
      "范围: 上游服务",
    );
    expect(screen.getByTestId("detail-last-error")).toHaveTextContent(
      "状态码 429",
    );
    act(() => {
      usePreferencesStore.getState().update({ showDiagnosticFields: false });
    });

    // Check remaining Credits variants via detail panel navigation
    const expectedHeadlines: ReadonlyArray<[string, string]> = [
      ["acc-credits-unlimited", "不限额"],
      ["acc-credits-none", "无积分额度"],
      ["acc-credits-unknown", "积分状态未知"],
    ];

    for (const [accId, expectedHeadline] of expectedHeadlines) {
      fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));
      fireEvent.click(screen.getByTestId(`detail-account-${accId}`));
      await waitFor(() => {
        expect(screen.getByTestId("detail-credits-headline")).toHaveTextContent(
          expectedHeadline,
        );
      });
    }

    // Missing credits (`credits: null`) hides the empty 积分 block in non-diagnostic mode,
    // and renders friendly "无积分数据" (zero "Credits"/"null") when showDiagnosticFields is enabled.
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));
    fireEvent.click(screen.getByTestId("detail-account-acc-credits-missing"));
    await waitFor(() => {
      expect(screen.getByTestId("quota-account-detail-panel")).toBeInTheDocument();
    });
    expect(screen.queryByTestId("detail-credits-panel")).toBeNull();
    expect(screen.queryByTestId("detail-credits-headline")).toBeNull();

    act(() => {
      usePreferencesStore.getState().update({ showDiagnosticFields: true });
    });
    expect(screen.getByTestId("detail-credits-headline")).toHaveTextContent("无积分数据");
    expect(screen.getByTestId("detail-credits-headline").textContent).not.toContain("Credits");
    expect(screen.getByTestId("detail-credits-headline").textContent).not.toContain("null");
    act(() => {
      usePreferencesStore.getState().update({ showDiagnosticFields: false });
    });

    // Close the right-side detail panel before inspecting the single unified accounts table
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));
    expect(screen.queryByTestId("quota-account-detail-panel")).toBeNull();

    // Single-table unification: QuotaPage renders ONLY quota-accounts-list (zero duplicate diagnostics-table!)
    gotoWorkspace("额度");
    expect(useNavigationStore.getState().quotaView).toBe("table");
    expect(
      within(screen.getByRole("group", { name: "额度视图" })).getByRole("button", {
        name: "列表",
      }),
    ).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("quota-accounts-list")).toBeInTheDocument();
    expect(screen.queryByTestId("diagnostics-table")).toBeNull();
    expect(screen.queryByTestId("quota-table-view")).toBeNull();

    // INV-032: Go-masked identity text shares exact string across visual text, aria-label, and title
    const checkIdentityMaskParity = (accountId: string, expectedMasked: string) => {
      const btn = screen.getByTestId(`detail-account-${accountId}`);
      const nameEl = within(btn).getByText(expectedMasked);
      expect(nameEl.textContent).toBe(expectedMasked);
      expect(nameEl.getAttribute("aria-label")).toBe(expectedMasked);
      expect(nameEl.getAttribute("title")).toBe(expectedMasked);
    };

    checkIdentityMaskParity("acc-credits-balance", "主力池 •••");
    checkIdentityMaskParity("acc-credits-unlimited", "企业无限池 •••");
    checkIdentityMaskParity("acc-credits-none", "无点数账号 •••");
    checkIdentityMaskParity("acc-credits-unknown", "被动未知账号 •••");
    checkIdentityMaskParity("acc-credits-missing", "缺失字段账号 •••");
  });

  it("handles LNK-05 detail request guards, quotaPresetSearch consumption, LNK-09 fallback windows & whole-row/card clicks, and single-table unification", async () => {
    const pluginAcc = makeSampleAccount({
      accountId: "acc-anthropic-plugin",
      displayName: "主力研发池 •••",
      provider: "anthropic",
      reader: "plugin",
      fiveHour: null,
      sevenDay: null,
      windows: [
        {
          id: "sonnet-bucket",
          title: "Monthly limit",
          durationSeconds: "2592000",
          usedFraction: 0.4,
          remainingFraction: 0.6,
          resetAt: "2099-12-01T00:00:00Z",
          allowed: true,
          limitReached: false,
        },
      ],
      metrics: [],
      credits: { hasCredits: true, unlimited: false, balance: 25.5 },
    });
    const codexAcc = makeSampleAccount({
      accountId: "acc-codex-pool",
      displayName: "Codex 工程池 •••",
      provider: "codex",
      metrics: [],
      credits: null,
    });

    const harness = createMockBridgeHarness({
      initialConnection: {
        state: "connected",
        epoch: "600",
        credentialRevision: "1",
        seq: "1",
        serverAddress: "https://cpa-lnk.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      },
      initialQuota: {
        epoch: "600",
        seq: "1",
        loaded: true,
        accounts: [pluginAcc, codexAcc],
        operation: {
          operationId: "op-600",
          phase: "completed",
          busy: false,
          planned: 2,
          processed: 2,
          succeeded: 2,
          failed: 0,
          skipped: 0,
        },
        capabilityWarning: null,
        lastError: null,
      },
      initialDiagnostics: {
        epoch: "600",
        accounts: [],
      },
    });
    setWorkspaceBridgeClient(harness.client);

    render(<App />);

    // Wait for epoch 600 connection + quota inventory to settle first
    gotoWorkspace("额度");
    await waitFor(() => {
      expect(screen.getByTestId("quota-accounts-list")).toBeInTheDocument();
    });

    // 1. LNK-05: Non-existent detailAccountId or background workspace never triggers getAccountDetail
    act(() => {
      useNavigationStore.getState().openQuotaDetail("stale-ghost-account");
    });
    expect(screen.getByTestId("quota-detail-empty")).toHaveTextContent(
      "该账号已不在当前列表中。",
    );
    expect(harness.spies.getAccountDetail).not.toHaveBeenCalled();

    // Close the ghost detail panel, switch back to Chat, and set a valid detailAccountId while QuotaPage is hidden:
    // must wait until QuotaPage becomes active before requesting detail!
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));
    gotoWorkspace("对话");
    act(() => {
      useNavigationStore.getState().openQuotaDetail("acc-codex-pool");
    });
    expect(harness.spies.getAccountDetail).not.toHaveBeenCalled();

    gotoWorkspace("额度");
    await waitFor(() => {
      expect(harness.spies.getAccountDetail).toHaveBeenCalledTimes(1);
      expect(harness.spies.getAccountDetail).toHaveBeenCalledWith("acc-codex-pool");
    });
    // Empty metrics & missing credits are both hidden in non-diagnostic mode
    expect(screen.queryByTestId("detail-metrics-list")).toBeNull();
    expect(screen.queryByText("暂无附加指标。")).toBeNull();
    expect(screen.queryByTestId("detail-credits-panel")).toBeNull();
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    // 2. Single-table unification: QuotaPage renders ONLY a single list/grid and ZERO duplicate diagnostics-table
    expect(screen.getByTestId("quota-accounts-list")).toBeInTheDocument();
    expect(screen.queryByTestId("quota-accounts-grid")).toBeNull();
    expect(screen.queryByTestId("diagnostics-table")).toBeNull();
    expect(screen.queryByTestId("quota-table-view")).toBeNull();

    // 3. LNK-09: Fallback windows render in both List row and Card view, and whole-row / whole-card clicks open right-side 详情面板
    const pluginRow = screen.getByTestId("quota-account-row-acc-anthropic-plugin");
    expect(pluginRow).toHaveTextContent("月度额度");
    expect(pluginRow).toHaveTextContent("60% 剩余");
    expect(pluginRow).toHaveTextContent("Anthropic · Pro");

    // Clicking the row's ⋯ menu trigger stops propagation and does NOT open detail
    fireEvent.click(screen.getByTestId("quota-row-menu-acc-anthropic-plugin"));
    expect(useNavigationStore.getState().quotaDetailAccountId).toBeNull();

    // Whole-row click opens right-side 详情面板 showing both window and credits details
    fireEvent.click(pluginRow);
    expect(useNavigationStore.getState().quotaDetailAccountId).toBe("acc-anthropic-plugin");
    const inspector = await screen.findByRole("complementary", { name: "详情面板" });
    expect(within(inspector).getByTestId("quota-account-detail-panel")).toBeInTheDocument();
    expect(within(inspector).getByTestId("detail-windows-list")).toHaveTextContent("月度额度");
    expect(within(inspector).getByTestId("detail-credits-headline")).toHaveTextContent("余额 25.50");
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));
    expect(screen.queryByRole("complementary", { name: "详情面板" })).toBeNull();

    // Switch to Cards view -> single grid only (still ZERO diagnostics-table) and test whole-card click + fallback window
    fireEvent.click(
      within(screen.getByRole("group", { name: "额度视图" })).getByRole("button", {
        name: "卡片",
      }),
    );
    expect(screen.getByTestId("quota-accounts-grid")).toBeInTheDocument();
    expect(screen.queryByTestId("quota-accounts-list")).toBeNull();
    expect(screen.queryByTestId("diagnostics-table")).toBeNull();
    expect(screen.queryByTestId("quota-table-view")).toBeNull();
    const pluginCard = screen.getByTestId("quota-account-card-acc-anthropic-plugin");
    expect(pluginCard).toHaveTextContent("月度额度");
    fireEvent.click(pluginCard);
    expect(useNavigationStore.getState().quotaDetailAccountId).toBe("acc-anthropic-plugin");
    expect(await screen.findByRole("complementary", { name: "详情面板" })).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    // Switch back to List view -> single list only (still ZERO diagnostics-table)
    fireEvent.click(
      within(screen.getByRole("group", { name: "额度视图" })).getByRole("button", {
        name: "列表",
      }),
    );
    expect(screen.getByTestId("quota-accounts-list")).toBeInTheDocument();
    expect(screen.queryByTestId("quota-accounts-grid")).toBeNull();
    expect(screen.queryByTestId("diagnostics-table")).toBeNull();
    expect(screen.queryByTestId("quota-table-view")).toBeNull();

    // 4. quotaPresetSearch: jumpToQuotaFilter("claude") populates search input, matches provider="anthropic", and clears preset
    gotoWorkspace("对话");
    act(() => {
      useNavigationStore.getState().jumpToQuotaFilter("claude");
    });
    await waitFor(() => {
      expect(screen.getByTestId("quota-search-input")).toHaveValue("claude");
      expect(useNavigationStore.getState().quotaPresetSearch).toBe("");
    });
    expect(screen.getByTestId("quota-accounts-list").children).toHaveLength(1);
    expect(
      screen.getByTestId("quota-account-row-acc-anthropic-plugin"),
    ).toBeInTheDocument();
  });
});
