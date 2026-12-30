import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { App } from "@/app";
import type {
  AccountDetailDTO,
  CAPRegionDTO,
  CAPSnapshotDTO,
  CAPWorkspaceSnapshot,
  ChatConversation,
  ChatEvent,
  ChatMessage,
  DesktopStateDTO,
  QuotaWorkspaceSnapshot,
} from "@/bindings/system";
import { REPLY_COMPLETED_ANNOUNCEMENT } from "@/features/chat/chat-workspace";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { createInitialAdminSnapshot, useAdminStore } from "@/stores/admin-store";
import { createInitialCapSnapshot, useCapStore } from "@/stores/cap-store";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useDesktopStore } from "@/stores/desktop-store";
import {
  type AdminSection,
  type SettingsSection,
  useNavigationStore,
} from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

/** G2: every button and menu item exposes a non-empty accessible name. */

const NAMED_CONTROL_SELECTOR =
  'button, [role="menuitem"], [role="menuitemradio"], [role="menuitemcheckbox"]';

function visibleText(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) {
    return node.textContent ?? "";
  }
  if (!(node instanceof Element) || node.getAttribute("aria-hidden") === "true") {
    return "";
  }
  if (node instanceof HTMLImageElement) {
    return node.alt;
  }
  return Array.from(node.childNodes).map(visibleText).join("");
}

function accessibleName(el: Element): string {
  const labelledBy = el.getAttribute("aria-labelledby");
  if (labelledBy) {
    const text = labelledBy
      .split(/\s+/)
      .map((id) => document.getElementById(id)?.textContent ?? "")
      .join(" ")
      .trim();
    if (text) {
      return text;
    }
  }
  return (
    el.getAttribute("aria-label")?.trim() ||
    visibleText(el).trim() ||
    el.getAttribute("title")?.trim() ||
    ""
  );
}

function expectAllControlsNamed(context: string, minimum = 1) {
  const controls = Array.from(document.querySelectorAll(NAMED_CONTROL_SELECTOR));
  const unnamed = controls
    .filter((el) => accessibleName(el) === "")
    .map((el) => el.outerHTML.slice(0, 200));
  expect({ context, unnamed }).toEqual({ context, unnamed: [] });
  expect(controls.length).toBeGreaterThanOrEqual(minimum);
}

function menuItems() {
  return document.querySelectorAll('[role="menuitem"], [role="menuitemradio"]');
}

async function openMenuAndCheck(triggerTestId: string) {
  fireEvent.keyDown(screen.getByTestId(triggerTestId), { key: "Enter" });
  await waitFor(() => {
    expect(menuItems().length).toBeGreaterThan(0);
  });
  expectAllControlsNamed(`menu ${triggerTestId}`);
  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  await waitFor(() => {
    expect(menuItems()).toHaveLength(0);
  });
}

function message(overrides: Partial<ChatMessage> & Pick<ChatMessage, "id" | "role">): ChatMessage {
  return {
    seq: "0",
    state: "completed",
    text: "",
    expandedPrompt: "",
    reasoning: "",
    failure: "",
    resolution: "",
    replyTo: "",
    searchStatus: "",
    searchQuery: "",
    sources: [],
    omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
    imageCount: 0,
    attempts: [],
    usage: { ...EMPTY_TOKEN_COUNTS },
    modelId: "",
    createdAt: "1795800000000",
    updatedAt: "1795800000000",
    versionIndex: 1,
    ...overrides,
  };
}

const MODELS = [
  { id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 },
];

function resetStores() {
  resetWorkspaceBridgeClient();
  useWorkspaceStore.getState().resetWorkspaceForTest();
  useChatStore.getState().resetChatForTest();
  useCapStore.getState().resetCapForTest();
  useAdminStore.getState().resetAdminStoreForTest();
  useDesktopStore.getState().resetDesktopForTest();
  useNavigationStore.getState().resetNavigationForTest();
}

beforeEach(resetStores);
afterEach(resetStores);

describe("accessible names (G2)", () => {
  it("chat page: controls and every menu have accessible names", async () => {
    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-a", title: "限流设计" })],
      models: MODELS,
    });
    harness.spies.readConversation.mockImplementation(async (conversationId: string) => ({
      systemPrompt: "",
      summary: makeShellSummary({ id: conversationId, title: "限流设计" }),
      messages: [
        message({ id: "u-1", role: "user", text: "分析三级信号量" }),
        message({
          id: "a-1",
          seq: "1",
          role: "assistant",
          text: "上限固定为 3 个并发许可。",
          reasoning: "先确认边界。",
          usage: { ...EMPTY_TOKEN_COUNTS, input: "12", output: "8", total: "20" },
        }),
      ],
    }));
    setWorkspaceBridgeClient(harness.client);

    render(<App />);
    await screen.findByTestId("chat-message-a-1");
    expectAllControlsNamed("chat page", 10);

    for (const trigger of [
      "shell-connection-badge",
      "chat-header-more-btn",
      "chat-row-more-btn-conv-a",
      "chat-message-more-btn-a-1",
      "chat-composer-plus-btn",
      "chat-effort-picker-trigger",
    ]) {
      await openMenuAndCheck(trigger);
    }
  });

  it("quotas page: list, cards and table views", async () => {
    const window5h = {
      id: "primary",
      title: "5-hour limit",
      durationSeconds: "18000",
      usedFraction: 0.4,
      remainingFraction: 0.6,
      resetAt: "2099-11-29T14:00:00Z",
      allowed: true,
      limitReached: false,
    };
    const account = (
      accountId: string,
      displayName: string,
      overrides: Partial<AccountDetailDTO> = {},
    ): AccountDetailDTO => ({
      accountId,
      displayName,
      provider: "codex",
      reader: "plugin",
      disabled: false,
      unavailable: false,
      plan: "Pro",
      source: "live",
      fetchedAt: "2026-11-29T09:00:00Z",
      observedAt: "2026-11-29T09:00:00Z",
      isStale: false,
      fiveHour: window5h,
      sevenDay: null,
      windows: [window5h],
      metrics: [],
      credits: null,
      lastError: null,
      ...overrides,
    });
    const quota: QuotaWorkspaceSnapshot = {
      epoch: "5",
      seq: "2",
      loaded: true,
      accounts: [
        account("acc-1", "主力池 •••"),
        account("acc-2", "限流账号 •••", {
          lastError: { code: "rateLimited", scope: "upstream", status: 429, retryAt: "" },
        }),
      ],
      operation: {
        operationId: "op-q",
        phase: "completed",
        busy: false,
        planned: 2,
        processed: 2,
        succeeded: 1,
        failed: 1,
        skipped: 0,
      },
      capabilityWarning: null,
      lastError: null,
    };
    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      quota: {
        ...harness.client.quota,
        getSnapshot: async () => quota,
        watch(onSnapshot) {
          queueMicrotask(() => onSnapshot(quota));
          return () => {};
        },
      },
    });

    render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("quotas");
    });
    await waitFor(() => {
      expect(screen.getByTestId("quota-accounts-list").children).toHaveLength(2);
    });
    expectAllControlsNamed("quotas list", 5);
    await openMenuAndCheck("quota-row-menu-acc-1");
    await openMenuAndCheck("quota-sync-menu-btn");

    act(() => {
      useNavigationStore.getState().setQuotaView("cards");
    });
    await screen.findByTestId("quota-accounts-grid");
    expectAllControlsNamed("quotas cards", 5);

    act(() => {
      useNavigationStore.getState().setQuotaView("table");
    });
    await waitFor(() => {
      expect(screen.queryByTestId("quota-accounts-grid")).toBeNull();
    });
    expectAllControlsNamed("quotas table", 5);
  });

  it("usage page", async () => {
    const win = { range: "86400", start: "2026-11-28T10:00:00Z", end: "2026-11-29T10:00:00Z" };
    const snapshot = (overrides: Partial<CAPSnapshotDTO> = {}): CAPSnapshotDTO => ({
      window: win,
      query: { window: win, accessMode: "anonymous", offset: null, limit: null },
      schemaVersion: "1",
      generatedAt: win.end,
      range: win.range,
      lastUsed: win.end,
      retainedSince: "2026-01-01T00:00:00Z",
      coverage: "covered",
      bucketSeconds: "3600",
      currency: "USD",
      estimateBasis: "price_book",
      priceBookRevision: "7",
      total: null,
      offset: null,
      limit: null,
      summary: null,
      models: [],
      monthlyModels: [],
      series: [],
      modelSeries: [],
      items: [],
      missingPrices: [],
      sources: [],
      completeness: "",
      truncatedReason: "",
      ...overrides,
    });
    const ready = (snap: CAPSnapshotDTO): CAPRegionDTO => ({
      status: "ready",
      operationId: "",
      snapshot: snap,
      requestedQuery: snap.query,
      error: null,
    });
    const cap: CAPWorkspaceSnapshot = {
      ...createInitialCapSnapshot("5"),
      seq: "4",
      selectedRange: "86400",
      initial: ready(
        snapshot({
          summary: {
            requests: "62",
            failedRequests: "2",
            inputTokens: "9000",
            outputTokens: "300",
            totalTokens: "9300",
          },
        }),
      ),
      groups: ready(
        snapshot({
          total: "1",
          offset: "0",
          limit: "50",
          items: [{ provider: "openai", model: "gpt-5-codex", requests: "62", totalTokens: "9300" }],
        }),
      ),
    };
    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      cap: {
        isAvailable: () => true,
        getSnapshot: async () => cap,
        setAccessMode: async () => cap,
        loadOverview: async () => ({ epoch: "5", operationId: "op-cap" }),
        loadGroupsPage: async () => ({ epoch: "5", operationId: "op-cap" }),
        loadRequestsPage: async () => ({ epoch: "5", operationId: "op-cap" }),
        retryResource: async () => ({ epoch: "5", operationId: "op-cap" }),
        cancelOperation: async () => {},
        watch(onSnapshot) {
          queueMicrotask(() => onSnapshot(cap));
          return () => {};
        },
      },
    });

    render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });
    await waitFor(() => {
      expect(screen.getByTestId("cap-groups-table")).toHaveTextContent("gpt-5-codex");
    });
    expectAllControlsNamed("usage page", 5);
    await openMenuAndCheck("cap-range-more-btn");
  });

  it("settings center: all seven sections", async () => {
    const desktopState: DesktopStateDTO = {
      seq: "4",
      trayAvailable: true,
      notificationsAvailable: true,
      notificationPermission: "unknown",
      sharingEnabled: true,
      privacyShield: false,
      sharedProjection: { accountCount: 3, label: "Accounts (identities hidden)" },
      pendingNavigation: null,
      lastNotice: null,
    };
    const unused = async (): Promise<never> => {
      throw new Error("not used in a11y names");
    };
    const harness = createShellHarness({ models: MODELS });
    const client: WorkspaceBridgeClient = {
      ...harness.client,
      desktop: {
        isAvailable: () => true,
        getState: async () => desktopState,
        setSharingEnabled: unused,
        handleDeepLink: unused,
        openExternalLink: unused,
        sendTestNotification: unused,
        watch(onState) {
          queueMicrotask(() => onState(desktopState));
          return () => {};
        },
      },
    };
    setWorkspaceBridgeClient(client);

    render(<App />);
    act(() => {
      useNavigationStore.getState().openSettings("connection");
    });
    await screen.findByTestId("connected-server-address");

    const sections: readonly SettingsSection[] = [
      "connection",
      "inference",
      "web",
      "appearance",
      "library",
      "desktop",
      "advanced",
    ];
    for (const section of sections) {
      act(() => {
        useNavigationStore.getState().openSettings(section);
      });
      await waitFor(() => {
        expect(useNavigationStore.getState().settingsSection).toBe(section);
      });
      expectAllControlsNamed(`settings/${section}`, 8);
    }
  });

  it("admin workspace: all six sections have accessible names", async () => {
    const adminSnap = {
      ...createInitialAdminSnapshot("5"),
      seq: "2",
      lastLoadedAt: "2026-11-30T10:00:00Z",
      meta: {
        version: "v7.3.12-3-plus",
        commit: "8f22abcb",
        buildDate: "2026-11-20",
        latestVersion: "v7.4.0",
        capabilities: { "GET /config": "supported", "DELETE /logs": "blocked" },
      },
      config: {
        settings: { debug: true },
        routing: { strategy: "round-robin" },
        quotaExceeded: {},
        proxyHostMasked: "proxy.internal:8443",
        poolCounts: { codex: 1 },
        clientKeyCount: 1,
      },
    };
    const harness = createShellHarness({ models: MODELS });
    setWorkspaceBridgeClient({
      ...harness.client,
      cpaAdmin: {
        isAvailable: () => true,
        getSnapshot: async () => adminSnap,
        watch(onEvent) {
          queueMicrotask(() =>
            onEvent({
              version: 1,
              epoch: "5",
              seq: "2",
              kind: "snapshot",
              payload: adminSnap,
            }),
          );
          return () => {};
        },
        setReadOnlyLock: async (locked) => ({ ...adminSnap, readOnlyLock: locked, seq: "3" }),
        refreshOverview: async () => adminSnap,
        refreshSection: async () => adminSnap,
        loadAuthFileModels: async (name) => ({ name, models: [] }),
        loadPluginConfig: async (id) => ({ id, maskedJson: "{}", redactedFieldCount: 0 }),
        loadLogs: async () => ({
          nextCursor: "",
          lines: ["2026-11-30T10:00:00Z INFO 200 /v1/models ••••"],
          lineCount: 1,
          latestTimestamp: 1,
          cursorReset: false,
        }),
        loadErrorLog: async () => ({
          requestInfo: { Method: "POST" },
          headers: { Authorization: "Bearer ••••" },
          status: 500,
          errorSummary: "Internal Server Error",
          truncated: false,
        }),
        loadRequestLog: async () => ({
          requestInfo: { Method: "POST" },
          headers: {},
          status: 429,
          errorSummary: "Too Many Requests",
          truncated: false,
        }),
        promptConfirm: async () => ({
          cancelled: true,
          handleId: "",
          planHash: "",
        }),
        promptAdminSecret: async () => ({
          cancelled: true,
          handleId: "",
          hint: "",
        }),
        setAuthFileStatus: async () => ({
          status: "runtime_verified",
          persistedVerified: true,
          runtimeVerified: true,
          readBackSummary: "readback_matched",
          affectedAreas: ["accounts"],
        }),
        patchAuthFileFields: async () => ({
          status: "runtime_verified",
          persistedVerified: true,
          runtimeVerified: true,
          readBackSummary: "readback_matched",
          affectedAreas: ["accounts"],
        }),
        refreshAuthFile: async () => ({
          status: "runtime_verified",
          persistedVerified: true,
          runtimeVerified: true,
          readBackSummary: "readback_matched",
          affectedAreas: ["accounts"],
          succeeded: 1,
          failed: 0,
        }),
        resetQuota: async () => ({
          status: "runtime_verified",
          persistedVerified: true,
          runtimeVerified: true,
          readBackSummary: "readback_matched",
          affectedAreas: ["accounts"],
        }),
        updateRuntimeSetting: async () => ({
          status: "persisted_verified",
          persistedVerified: true,
          runtimeVerified: false,
          readBackSummary: "readback_matched",
          affectedAreas: ["config"],
        }),
        patchProvider: async () => ({
          status: "persisted_verified",
          persistedVerified: true,
          runtimeVerified: false,
          readBackSummary: "readback_matched",
          affectedAreas: ["providers"],
        }),
        deleteProvider: async () => ({
          status: "persisted_verified",
          persistedVerified: true,
          runtimeVerified: false,
          readBackSummary: "readback_matched",
          affectedAreas: ["providers"],
        }),
        addClientAPIKey: async () => ({
          status: "persisted_verified",
          persistedVerified: true,
          runtimeVerified: false,
          readBackSummary: "readback_matched",
          affectedAreas: ["providers"],
        }),
        replaceClientAPIKey: async () => ({
          status: "persisted_verified",
          persistedVerified: true,
          runtimeVerified: false,
          readBackSummary: "readback_matched",
          affectedAreas: ["providers"],
        }),
        deleteClientAPIKey: async () => ({
          status: "persisted_verified",
          persistedVerified: true,
          runtimeVerified: false,
          readBackSummary: "readback_matched",
          affectedAreas: ["providers"],
        }),
        clearLogs: async () => ({
          status: "persisted_verified",
          persistedVerified: true,
          runtimeVerified: false,
          readBackSummary: "readback_matched",
          affectedAreas: ["logs"],
          removed: 0,
        }),
      },
    });

    render(<App />);
    const adminSections: readonly AdminSection[] = [
      "overview",
      "accounts",
      "providers",
      "config",
      "plugins",
      "logs",
    ];
    for (const section of adminSections) {
      act(() => {
        useNavigationStore.getState().openAdmin(section);
      });
      await waitFor(() => {
        expect(useNavigationStore.getState().adminSection).toBe(section);
      });
      expectAllControlsNamed(`admin/${section}`, 8);
    }
  });
});

describe("reply completion announcement (G2)", () => {
  const LIVE_FRAME: ChatEvent = {
    version: "1",
    epoch: "5",
    operationId: "stream-chat-1",
    seq: "1",
    kind: "snapshot",
    payload: [
      {
        conversationId: "conv-live",
        messageId: "a-1",
        operationId: "op-gen-1",
        epoch: "5",
        version: "2",
        text: "正在生成的部分回复",
        reasoning: "",
        usage: { ...EMPTY_TOKEN_COUNTS },
        steps: [],
      },
    ],
  };

  function streamingHarness() {
    const summary = makeShellSummary({ id: "conv-live", title: "流式对话", lastState: "streaming" });
    let conversation: ChatConversation = {
      systemPrompt: "",
      summary,
      messages: [
        message({ id: "u-1", role: "user", text: "写一首短诗" }),
        message({ id: "a-1", seq: "1", role: "assistant", state: "streaming" }),
      ],
    };
    let currentFrame = LIVE_FRAME;
    let emit: ((event: ChatEvent) => void) | null = null;
    const harness = createShellHarness({ summaries: [summary], models: MODELS });
    harness.spies.readConversation.mockImplementation(async () => conversation);
    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...harness.client.chat!,
        listSummaries: async () => [conversation.summary],
        getSnapshot: async () => currentFrame,
        watch(onEvent) {
          emit = onEvent;
          queueMicrotask(() => onEvent(currentFrame));
          return () => {
            emit = null;
          };
        },
      },
    });
    return {
      finish(state: string) {
        conversation = {
          systemPrompt: "",
          summary: { ...summary, version: "3", lastState: state },
          messages: [
            conversation.messages[0]!,
            message({ id: "a-1", seq: "1", role: "assistant", state, text: "完整回复" }),
          ],
        };
        currentFrame = { ...LIVE_FRAME, seq: "2", payload: [] };
        act(() => {
          emit?.(currentFrame);
        });
      },
    };
  }

  it("announces 回复已完成 via a polite live region when the active stream completes", async () => {
    const stream = streamingHarness();
    render(<App />);
    await screen.findByTestId("chat-stop-generation-btn");

    const announcer = screen.getByTestId("chat-completion-announcer");
    expect(announcer).toHaveAttribute("aria-live", "polite");
    expect(announcer).toHaveAttribute("role", "status");
    expect(announcer).toHaveTextContent("");

    stream.finish("completed");
    await waitFor(() => {
      expect(announcer).toHaveTextContent(REPLY_COMPLETED_ANNOUNCEMENT);
    });
    expect(REPLY_COMPLETED_ANNOUNCEMENT).toBe("回复已完成");
  });

  it("stays silent when the stream ends as stopped (never reported as completed, INV-020)", async () => {
    const stream = streamingHarness();
    render(<App />);
    await screen.findByTestId("chat-stop-generation-btn");

    stream.finish("stopped");
    await screen.findByTestId("chat-continue-btn-a-1");
    expect(screen.getByTestId("chat-completion-announcer")).toHaveTextContent("");
  });
});
