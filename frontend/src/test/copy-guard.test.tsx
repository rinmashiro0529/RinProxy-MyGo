import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { App } from "@/app";
import { VirtualRequestsTable } from "@/components/virtual/virtual-requests-table";
import type {
  AccountDetailDTO,
  CAPRegionDTO,
  CAPSnapshotDTO,
  CAPWorkspaceSnapshot,
  ConnectionSnapshot,
  DesktopStateDTO,
  DiagnosticsSnapshotDTO,
  QuotaWorkspaceSnapshot,
} from "@/bindings/system";
import { resetWorkspaceBridgeClient, setWorkspaceBridgeClient } from "@/lib/bridge-client";
import { createInitialCapSnapshot, useCapStore } from "@/stores/cap-store";
import {
  CHAT_EFFORT_OPTIONS,
  CHAT_ERROR_LABELS,
  EMPTY_TOKEN_COUNTS,
  describeChatError,
  describeMessageFailure,
  resolveMessageFailureRecovery,
  useChatStore,
} from "@/stores/chat-store";
import { INSPECTOR_LEVEL_LABELS } from "@/features/inspector/inspector-types";
import { useDesktopStore } from "@/stores/desktop-store";
import {
  ADMIN_SECTION_LABELS,
  NEXUS_CABIN_LABELS,
  SETTINGS_SECTION_LABELS,
  type SettingsSection,
  useNavigationStore,
} from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";
import {
  ACTION_COPY,
  FORBIDDEN_USER_TERMS,
  findForbiddenUserTerms,
  STATUS_COPY,
} from "@/lib/copy";
import {
  describeCapTruncatedReason,
  describeErrorCode,
  formatCapCompleteness,
  formatCapCoverage,
  formatCreditsSummary,
  formatFreshnessBadge,
  formatResetTime,
  formatWindowResetLabel,
} from "@/lib/formatters";

describe("copy guard (S9): implementation terms stay out of default user UI", () => {
  it("covers every term class listed in audit §3.2", () => {
    for (const term of [
      "句柄",
      "epoch",
      "seq",
      "水位",
      "墓碑",
      "保旧窗",
      "有界采样",
      "双加权",
      "HTTP ",
      "completed",
      "connected",
      "plugin",
    ]) {
      expect(FORBIDDEN_USER_TERMS).toContain(term);
    }
  });

  it("detects forbidden terms, raw ISO timestamps and HTTP status codes", () => {
    expect(findForbiddenUserTerms("会话 Epoch 12 · 修订 rev 3")).toContain("epoch");
    expect(findForbiddenUserTerms("重置：2026-11-29T14:00:00Z")).toContain("2026-11-29T14:00");
    expect(findForbiddenUserTerms("completed · HTTP 200")).toEqual(
      expect.arrayContaining(["completed", "HTTP 200"]),
    );
    expect(findForbiddenUserTerms("已连接 · 4 小时后重置 · 今天 22:00")).toEqual([]);
  });

  it("keeps the glossary and all navigation/inspector/error dictionaries free of forbidden terms", () => {
    const glossary = [
      ...Object.values(ACTION_COPY),
      ...Object.values(STATUS_COPY),
      ...Object.values(NEXUS_CABIN_LABELS),
      ...Object.values(ADMIN_SECTION_LABELS),
      ...Object.values(SETTINGS_SECTION_LABELS),
      ...Object.values(INSPECTOR_LEVEL_LABELS),
      ...CHAT_EFFORT_OPTIONS.map((o) => o.label),
    ].join(" ");
    expect(findForbiddenUserTerms(glossary)).toEqual([]);

    const errorCodes = [
      "network",
      "timeout",
      "cancelled",
      "managementUnauthorized",
      "managementForbidden",
      "rateLimited",
      "upstreamUnauthorized",
      "upstreamFailure",
      "accountDisabled",
      "unsupportedProvider",
      "decrypt_failed",
      "storage_unavailable",
      "secureStorageFailure",
      "secureStorageUnavailable",
      "credential_state_uncertain",
      "pending",
      "redirectRefused",
      "pluginUnavailable",
      "unknown_future_snake_case_code",
    ];
    for (const code of errorCodes) {
      expect(findForbiddenUserTerms(describeErrorCode(code)), `describeErrorCode(${code})`).toEqual([]);
    }

    for (const reason of [
      "duplicateSequence",
      "totalDrift",
      "exceedsTotal",
      "shortPage",
      "pageLimit",
      "byteReserve",
      "unknownReason",
    ]) {
      expect(
        findForbiddenUserTerms(describeCapTruncatedReason(reason) ?? ""),
        `describeCapTruncatedReason(${reason})`,
      ).toEqual([]);
      const comp = formatCapCompleteness("truncated", reason);
      expect(
        findForbiddenUserTerms(`${comp.label} ${comp.reasonLabel ?? ""}`),
        `formatCapCompleteness(truncated, ${reason})`,
      ).toEqual([]);
    }

    for (const cov of ["covered", "partial", "noOverlap", "unknown"]) {
      expect(findForbiddenUserTerms(formatCapCoverage(cov).label), `formatCapCoverage(${cov})`).toEqual([]);
    }
  });

  it("keeps all five credits summary states free of forbidden terms", () => {
    const cases = [
      { expected: "missing", credits: null },
      {
        expected: "unknown",
        credits: { hasCredits: null, unlimited: null, balance: null },
      },
      {
        expected: "none",
        credits: { hasCredits: false, unlimited: false, balance: null },
      },
      {
        expected: "unlimited",
        credits: { hasCredits: true, unlimited: true, balance: null },
      },
      {
        expected: "balance",
        credits: { hasCredits: true, unlimited: false, balance: 42.5 },
      },
      {
        expected: "balance",
        credits: { hasCredits: true, unlimited: false, balance: 0 },
      },
    ];

    for (const { expected, credits } of cases) {
      const summary = formatCreditsSummary(credits);
      expect(summary.kind).toBe(expected);
      const copy = [
        summary.headline,
        summary.hasCreditsLabel,
        summary.unlimitedLabel,
        summary.balanceLabel,
      ].join(" ");
      expect(findForbiddenUserTerms(copy), `credits ${expected}: ${copy}`).toEqual([]);
    }
    expect(
      formatCreditsSummary({ hasCredits: true, unlimited: false, balance: 0 }).balanceLabel,
    ).toBe("0.00");
  });

  it("keeps the request details table default state free of drill copy", () => {
    const { container, unmount } = render(<VirtualRequestsTable />);
    const text = container.textContent ?? "";
    expect(findForbiddenUserTerms(text)).toEqual([]);
    for (const drillCopy of ["含精确零值 (0)", "含未知占位 (null)", "视口挂载", "中位"]) {
      expect(text).not.toContain(drillCopy);
    }
    expect(screen.getByTestId("virtual-scroll-viewport")).toBeInTheDocument();
    unmount();
  });

  it("keeps every chat error label and message failure copy free of forbidden terms", () => {
    for (const [key, label] of Object.entries(CHAT_ERROR_LABELS)) {
      expect(findForbiddenUserTerms(label), `CHAT_ERROR_LABELS[${key}]`).toEqual([]);
    }

    const failureKinds = [
      "continuationAddedNothing",
      "streamInterrupted",
      "invalidEventStream",
      "network",
      "timeout",
      "unauthorized",
      "forbidden",
      "modelUnavailable",
      "rateLimited",
      "upstream",
      "providerError",
      "requestRejected",
      "invalidRequest",
      "endpointUnavailable",
      "responseTooLarge",
      "invalidResponse",
      "redirectRefused",
      "connectionChanged",
      "invalidBinding",
      "invalidCatalog",
      "confirmationRequired",
      "superseded",
      "userStop",
      "externalCancellation",
      "canceled",
      "cancelled",
      "someUnknownFutureKind",
      "",
    ];
    for (const kind of failureKinds) {
      expect(findForbiddenUserTerms(describeMessageFailure(kind)), `describeMessageFailure(${kind})`).toEqual([]);
    }

    // Raw backend/network error strings must never leak status codes or jargon into user copy.
    const rawErrors = [
      "HTTP 401",
      "HTTP 403 Forbidden",
      "HTTP 404 model not found",
      "HTTP 429 too many requests",
      "HTTP 500 internal error",
      "HTTP 502 bad gateway",
      "unauthorized",
      "upstream",
      "connectionChanged",
      "totally unknown backend jargon epoch seq 42",
      "",
    ];
    for (const raw of rawErrors) {
      const copy = describeChatError(raw);
      expect(findForbiddenUserTerms(copy), `describeChatError(${raw})`).toEqual([]);
      expect(copy).not.toMatch(/\b(401|403|404|429|5\d{2})\b/);
    }
    expect(describeChatError("HTTP 401")).toBe(CHAT_ERROR_LABELS.unauthorized);
    expect(describeChatError("HTTP 429")).toBe(CHAT_ERROR_LABELS.rateLimited);
    expect(describeChatError("HTTP 503")).toBe(CHAT_ERROR_LABELS.upstream);
  });

  it("maps message failure kinds to stable recovery categories for action buttons", () => {
    expect(resolveMessageFailureRecovery("")).toBe("none");
    expect(resolveMessageFailureRecovery("unauthorized")).toBe("auth");
    expect(resolveMessageFailureRecovery("forbidden")).toBe("auth");
    expect(resolveMessageFailureRecovery("rateLimited")).toBe("rateLimit");
    expect(resolveMessageFailureRecovery("network")).toBe("network");
    expect(resolveMessageFailureRecovery("timeout")).toBe("network");
    expect(resolveMessageFailureRecovery("modelUnavailable")).toBe("model");
    expect(resolveMessageFailureRecovery("endpointUnavailable")).toBe("model");
    expect(resolveMessageFailureRecovery("upstream")).toBe("service");
    expect(resolveMessageFailureRecovery("invalidChatInput")).toBe("input");
    expect(resolveMessageFailureRecovery("someUnknownFutureKind")).toBe("generic");
  });

  it("keeps shared formatter output free of forbidden terms", () => {
    const now = new Date("2026-11-29T10:00:00Z");
    const samples = [
      formatResetTime("2026-11-29T14:00:00Z", now),
      formatResetTime("2026-12-03T00:00:00Z", now),
      formatWindowResetLabel(
        {
          id: "primary",
          title: "5-hour limit",
          durationSeconds: "18000",
          usedFraction: 0.4,
          remainingFraction: 0.6,
          resetAt: "2026-11-29T14:00:00Z",
          allowed: true,
          limitReached: false,
        },
        now,
      ),
      formatFreshnessBadge({
        source: "live",
        observedAt: "2026-11-29T10:05:00Z",
        now,
      }).label,
    ];
    for (const text of samples) {
      expect(findForbiddenUserTerms(text)).toEqual([]);
    }
    expect(samples[3]).toContain("时间可能不准确");
  });

  // Page default states join this guard as each workspace is rebuilt (phases B–E).
  it("chat workspace default state", async () => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-go", title: "Go 并发协调器设计" })],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    harness.spies.readConversation.mockImplementation(async (conversationId: string) => ({
      systemPrompt: "",
      summary: makeShellSummary({ id: conversationId, title: "Go 并发协调器设计" }),
      messages: [
        {
          id: "u-1",
          seq: "0",
          role: "user",
          state: "completed",
          text: "分析三级信号量限流设计",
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
        },
        {
          id: "a-1",
          seq: "1",
          role: "assistant",
          state: "completed",
          text: "管理协调器上限固定为 3 个并发许可。",
          expandedPrompt: "",
          reasoning: "先确认上游限流边界。",
          failure: "",
          resolution: "high",
          replyTo: "",
          searchStatus: "",
          searchQuery: "",
          sources: [],
          omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
          imageCount: 0,
          attempts: [
            {
              id: "att-1",
              model: "gpt-5-codex",
              protocol: "openAIChatCompletions",
              requested: "high",
              applied: "high",
              omitted: false,
              state: "completed",
              failure: "",
              status: 200,
              skipped: false,
              usage: { ...EMPTY_TOKEN_COUNTS, input: "12", output: "8", total: "20" },
              createdAt: "1795800000000",
              completedAt: "1795800001000",
            },
          ],
          usage: { ...EMPTY_TOKEN_COUNTS, input: "12", output: "8", total: "20" },
          modelId: "gpt-5-codex",
          createdAt: "1795800000000",
          updatedAt: "1795800001000",
          versionIndex: 1,
        },
      ],
    }));
    setWorkspaceBridgeClient(harness.client);

    try {
      const { unmount } = render(<App />);
      await waitFor(() => {
        expect(screen.getByTestId("chat-message-a-1")).toBeInTheDocument();
      });
      // Scoped to the chat panel; the nav rail joins with the shell pass.
      const chatPanel = document.querySelector('[data-workspace="chat"]');
      expect(chatPanel).not.toBeNull();
      expect(findForbiddenUserTerms(chatPanel!.textContent ?? "")).toEqual([]);
      unmount();
    } finally {
      resetWorkspaceBridgeClient();
      useChatStore.getState().resetChatForTest();
    }
  });
  it("quota workspace default state", async () => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useNavigationStore.getState().resetNavigationForTest();
    const window5h = {
      id: "primary",
      title: "5-hour limit",
      durationSeconds: "18000",
      usedFraction: 1.25,
      remainingFraction: 0,
      resetAt: "2099-11-29T14:00:00Z",
      allowed: false,
      limitReached: true,
    };
    const window7d = {
      ...window5h,
      id: "secondary",
      title: "7-day limit",
      durationSeconds: "604800",
      usedFraction: 0.4,
      remainingFraction: 0.6,
      allowed: true,
      limitReached: false,
    };
    const unknownWindow = {
      ...window7d,
      usedFraction: null,
      remainingFraction: null,
      resetAt: "",
      allowed: null,
      limitReached: null,
    };
    const account = (accountId: string, displayName: string, overrides: Partial<AccountDetailDTO> = {}): AccountDetailDTO => ({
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
      sevenDay: window7d,
      windows: [window5h, window7d],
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
        account("acc-over", "主力池 •••"),
        account("acc-unknown", "被动账号 •••", { provider: "anthropic", source: "passive", fiveHour: unknownWindow, sevenDay: null, windows: [] }),
        account("acc-error", "限流账号 •••", {
          provider: "xai",
          lastError: { code: "rateLimited", scope: "upstream", status: 429, retryAt: "2026-11-29T10:05:00Z" },
        }),
        account("acc-off", "停用账号 •••", { disabled: true }),
      ],
      operation: {
        operationId: "op-q",
        phase: "completed",
        busy: false,
        planned: 4,
        processed: 4,
        succeeded: 3,
        failed: 1,
        skipped: 0,
      },
      capabilityWarning: { code: "upstreamFailure", scope: "management", status: 503, retryAt: "" },
      lastError: null,
    };
    const diagnostics: DiagnosticsSnapshotDTO = {
      epoch: "5",
      accounts: [
        {
          accountId: "diag-1",
          displayName: "主力池 •••",
          email: "•••",
          provider: "codex",
          reader: "plugin",
          status: "已启用",
          statusKind: "enabled",
          isStale: false,
          lastSuccess: "2026-11-29T09:00:00Z",
          lastError: null,
        },
        {
          accountId: "diag-2",
          displayName: "停用账号 •••",
          email: "未提供邮箱标识",
          provider: "xai",
          reader: "内置读取器（插件优先）",
          status: "已停用",
          statusKind: "disabled",
          isStale: true,
          lastSuccess: "",
          lastError: { code: "rateLimited", scope: "upstream", status: 429, retryAt: "2026-11-29T10:05:00Z" },
        },
      ],
    };
    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      quota: {
        ...harness.client.quota,
        getSnapshot: async () => quota,
        getDiagnostics: async () => diagnostics,
        watch(onSnapshot) {
          queueMicrotask(() => onSnapshot(quota));
          return () => {};
        },
      },
    });

    try {
      const { unmount } = render(<App />);
      act(() => {
        useNavigationStore.getState().setWorkspace("quotas");
      });
      await waitFor(() => {
        expect(screen.getByTestId("quota-accounts-list").children).toHaveLength(4);
      });
      expect(screen.queryByTestId("diagnostics-table")).toBeNull();
      const panel = document.querySelector('[data-workspace="quotas"]');
      expect(panel).not.toBeNull();
      expect(panel!.textContent).toContain("4 个账号 · 1 个偏低 · 1 个异常");
      expect(findForbiddenUserTerms(panel!.textContent ?? "")).toEqual([]);

      act(() => {
        useNavigationStore.getState().setQuotaView("cards");
      });
      expect(screen.getByTestId("quota-accounts-grid").children).toHaveLength(4);
      expect(findForbiddenUserTerms(panel!.textContent ?? "")).toEqual([]);
      unmount();
    } finally {
      resetWorkspaceBridgeClient();
    }
  });
  it("usage workspace default state", async () => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useCapStore.getState().resetCapForTest();
    useNavigationStore.getState().resetNavigationForTest();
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
            requests: "18446744073709551615",
            failedRequests: "12",
            inputTokens: "9053000",
            outputTokens: "0",
            totalTokens: undefined,
          },
        }),
      ),
      trends: ready(
        snapshot({
          modelSeries: [
            { hour: "2026-11-29T08:00:00Z", model: "claude-sonnet-4", requests: "40", totalTokens: "52000" },
            { hour: "2026-11-29T09:00:00Z", model: "gpt-5-codex", requests: "22", totalTokens: "31000" },
          ],
        }),
      ),
      groups: ready(
        snapshot({
          total: "2",
          offset: "0",
          limit: "50",
          items: [
            { provider: "anthropic", model: "claude-sonnet-4", stream: true, requests: "40", inputTokens: "9000", outputTokens: "0", totalTokens: "52000" },
            { provider: "openai", model: "gpt-5-codex", requests: "22", totalTokens: undefined },
          ],
        }),
      ),
      costs: ready(
        snapshot({
          summary: { totalUsd: 4.25, inputUsd: 1.25, outputUsd: 3, pricedRequests: "60", unpricedRequests: "2" },
          models: [{ model: "claude-sonnet-4", totalUsd: 4.25, unpricedRequests: "0" }],
          missingPrices: [{ provider: "openai", model: "gpt-5-codex", requests: "2" }],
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

    try {
      const { unmount } = render(<App />);
      act(() => {
        useNavigationStore.getState().setWorkspace("usage");
      });
      await waitFor(() => {
        expect(screen.getByTestId("cap-groups-table")).toHaveTextContent("gpt-5-codex");
        expect(screen.getByTestId("usage-kpi-requests")).toHaveAttribute(
          "data-exact-uint64",
          "18446744073709551615",
        );
      });
      const panel = document.querySelector('[data-workspace="usage"]');
      expect(panel).not.toBeNull();
      // Compact display, exact value preserved; unknown is "—", never 0
      expect(screen.getByTestId("usage-kpi-requests")).toHaveTextContent("18,446,744 万亿");
      expect(screen.getByTestId("usage-kpi-tokens")).toHaveAttribute("data-unknown", "true");
      expect(screen.getByTestId("usage-kpi-failure-rate")).toHaveTextContent("0.0%");
      expect(screen.getByTestId("usage-access-banner")).toHaveTextContent(
        "当前为匿名访问，部分数据不可见 · 切换",
      );
      expect(findForbiddenUserTerms(panel!.textContent ?? "")).toEqual([]);
      unmount();
    } finally {
      resetWorkspaceBridgeClient();
      useCapStore.getState().resetCapForTest();
    }
  });
  it("settings center default state (excluding 高级与诊断)", async () => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useDesktopStore.getState().resetDesktopForTest();
    useNavigationStore.getState().resetNavigationForTest();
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
      throw new Error("not used in copy guard");
    };
    const harness = createShellHarness({
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    setWorkspaceBridgeClient({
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
    });

    try {
      const { unmount } = render(<App />);
      act(() => {
        useNavigationStore.getState().openSettings("connection");
      });
      await waitFor(() => {
        expect(screen.getByTestId("connection-state-badge")).toHaveTextContent("已连接");
      });
      const panel = document.querySelector('[data-workspace="settings"]');
      expect(panel).not.toBeNull();

      const readiness: Readonly<Record<string, string>> = {
        connection: "connected-server-address",
        inference: "settings-inference-section",
        appearance: "settings-appearance-section",
        library: "library-section",
        desktop: "desktop-shared-projection",
        advanced: "settings-advanced-section",
      };
      for (const [section, testId] of Object.entries(readiness)) {
        act(() => {
          useNavigationStore.getState().openSettings(section as SettingsSection);
        });
        await waitFor(() => {
          expect(screen.getByTestId(testId)).toBeInTheDocument();
        });
        expect({ section, hits: findForbiddenUserTerms(panel!.textContent ?? "") }).toEqual({
          section,
          hits: [],
        });
      }
      unmount();
    } finally {
      resetWorkspaceBridgeClient();
      useDesktopStore.getState().resetDesktopForTest();
      useChatStore.getState().resetChatForTest();
    }
  });

  it("onboarding flow default state", async () => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest({ onboardingDismissed: false });
    const unconfigured: ConnectionSnapshot = {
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
    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      connection: {
        ...harness.client.connection,
        getSnapshot: async () => unconfigured,
        restoreSaved: async () => unconfigured,
        promptManagementKey: async () => ({ cancelled: false, handleId: "hdl-guard", hint: "••••7c9a" }),
        watch(onEvent) {
          queueMicrotask(() =>
            onEvent({ version: 1, epoch: "1", operationId: "", seq: "1", kind: "snapshot", payload: unconfigured }),
          );
          return () => {};
        },
      },
    });

    try {
      const { unmount } = render(<App />);
      const flow = await screen.findByTestId("onboarding-flow");
      expect(findForbiddenUserTerms(flow.textContent ?? "")).toEqual([]);

      fireEvent.change(screen.getByLabelText("CPA 服务器 HTTPS 地址"), {
        target: { value: "https://cpa.example.com/management.html" },
      });
      expect(findForbiddenUserTerms(flow.textContent ?? "")).toEqual([]);
      fireEvent.click(screen.getByTestId("onboarding-next-btn"));
      fireEvent.click(screen.getByTestId("onboarding-prompt-key-btn"));
      await waitFor(() => {
        expect(screen.getByTestId("onboarding-key-badge")).toHaveTextContent("已就绪 · ••••7c9a");
      });
      expect(findForbiddenUserTerms(flow.textContent ?? "")).toEqual([]);
      unmount();
    } finally {
      resetWorkspaceBridgeClient();
      useNavigationStore.getState().resetNavigationForTest();
    }
  });
});
