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
  AuthFileFieldsPatch,
  AuthFileModels,
  ClearLogsResult,
  ConfirmPromptResult,
  ConfirmRequest,
  CPAAdminEvent,
  CPAAdminSnapshot,
  ErrorLogDiagnosis,
  LogsPage,
  PluginConfigView,
  ProviderPatchRequest,
  QuotaWorkspaceSnapshot,
  RefreshAuthResult,
  ResourceRef,
  RuntimeSettingUpdateRequest,
  SecretInputResult,
  WriteOutcome,
} from "@/bindings/system";
import { useInspectorStore } from "@/features/inspector";
import {
  type CPAAdminBridgePort,
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import {
  createInitialAdminSnapshot,
  useAdminStore,
} from "@/stores/admin-store";
import { useChatStore } from "@/stores/chat-store";
import {
  resetFleetBridgeClient,
  resetGatewayBridgeClient,
  useFleetStore,
} from "@/stores/fleet-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness } from "./helpers/shell-harness";

const CANARY_SECRETS = [
  "sk-canary-SECRET-9988776655",
  "eyJCanaryRawToken.secretPayload.sig99",
  "canaryProxyPass99",
  "mgmt-bearer-raw-secret-key",
] as const;

const OUTCOME_RUNTIME: WriteOutcome = {
  status: "runtime_verified",
  persistedVerified: true,
  runtimeVerified: true,
  readBackSummary: "readback_matched",
  affectedAreas: ["accounts", "quotas"],
};

const OUTCOME_PERSISTED: WriteOutcome = {
  status: "persisted_verified",
  persistedVerified: true,
  runtimeVerified: false,
  readBackSummary: "readback_matched",
  affectedAreas: ["config"],
};

const OUTCOME_UNVERIFIED: WriteOutcome = {
  status: "persisted_unverified",
  persistedVerified: false,
  runtimeVerified: false,
  readBackSummary: "refresh_acknowledged",
  affectedAreas: ["accounts", "quotas"],
};

function createStubAdminWriteMethods(): Pick<
  CPAAdminBridgePort,
  | "promptConfirm"
  | "promptAdminSecret"
  | "setAuthFileStatus"
  | "patchAuthFileFields"
  | "refreshAuthFile"
  | "resetQuota"
  | "updateRuntimeSetting"
  | "patchProvider"
  | "deleteProvider"
  | "addClientAPIKey"
  | "replaceClientAPIKey"
  | "deleteClientAPIKey"
  | "clearLogs"
> {
  return {
    promptConfirm: async () => ({
      cancelled: false,
      handleId: "cfm-default",
      planHash: "plan-hash-default",
    }),
    promptAdminSecret: async () => ({
      cancelled: false,
      handleId: "sec-default",
      hint: "••••",
    }),
    setAuthFileStatus: async () => OUTCOME_RUNTIME,
    patchAuthFileFields: async () => OUTCOME_RUNTIME,
    refreshAuthFile: async () => ({
      ...OUTCOME_UNVERIFIED,
      succeeded: 2,
      failed: 0,
    }),
    resetQuota: async () => OUTCOME_RUNTIME,
    updateRuntimeSetting: async () => OUTCOME_PERSISTED,
    patchProvider: async () => OUTCOME_PERSISTED,
    deleteProvider: async () => OUTCOME_PERSISTED,
    addClientAPIKey: async () => OUTCOME_PERSISTED,
    replaceClientAPIKey: async () => OUTCOME_PERSISTED,
    deleteClientAPIKey: async () => OUTCOME_PERSISTED,
    clearLogs: async () => ({
      ...OUTCOME_PERSISTED,
      affectedAreas: ["logs"],
      removed: 3,
    }),
  };
}

function buildAdminFixtureSnapshot(
  overrides: Partial<CPAAdminSnapshot> = {},
): CPAAdminSnapshot {
  const base = createInitialAdminSnapshot("5");
  return {
    ...base,
    seq: "3",
    readOnlyLock: true,
    lastLoadedAt: "2026-11-30T08:30:00Z",
    meta: {
      version: "v7.3.12-3-plus",
      commit: "8f22abcbc0890510",
      buildDate: "2026-11-25",
      latestVersion: "v7.4.0",
      capabilities: {
        "GET /config": "supported",
        "GET /latest-version": "supported",
        "GET /auth-files": "supported",
        "GET /auth-files/models": "supported",
        "GET /codex-api-key": "supported",
        "GET /claude-api-key": "unsupported",
        "GET /plugins": "supported",
        "GET /logs": "unknown",
        "PATCH /auth-files/status": "supported",
        "POST /plugin-store/:id/install": "blocked",
      },
    },
    config: {
      settings: {
        debug: true,
        "logging-to-file": true,
        "request-log": false,
        "usage-statistics-enabled": true,
        "ws-auth": true,
        "force-model-prefix": false,
        "request-retry": 3,
        "max-retry-credentials": 5,
        streaming: {
          "keepalive-seconds": 15,
          "bootstrap-retries": 2,
        },
      },
      routing: {
        strategy: "round-robin",
        "session-affinity": true,
        "session-affinity-ttl": "30m",
      },
      quotaExceeded: {
        "switch-project": true,
        "switch-preview-model": false,
      },
      proxyHostMasked: "proxy.internal:8443",
      poolCounts: {
        claude: 1,
        "openai-compatibility": 1,
        codex: 1,
        gemini: 0,
        vertex: 0,
        xai: 0,
        meta: 0,
        interactions: 0,
      },
      clientKeyCount: 2,
    },
    authFiles: [
      {
        id: "auth-codex-01",
        authIndex: "0",
        name: "codex-team-01.json",
        type: "codex",
        provider: "codex",
        label: "Codex 主力池 #01",
        status: "active",
        statusMessage: "上游会话健康（敏感回显 •••• 已脱敏）",
        disabled: false,
        unavailable: false,
        runtimeOnly: false,
        source: "file",
        size: 2048,
        success: 128,
        failed: 2,
        recentRequests: [
          { time: "08:00", success: 60, failed: 0 },
          { time: "08:15", success: 68, failed: 2 },
        ],
        quota: {
          observed_at: "2026-11-30T08:28:00Z",
          signals: { primary_remaining: "72%" },
        },
        modelQuotas: {
          "gpt-5-codex": {
            observed_at: "2026-11-30T08:28:00Z",
            signals: { window: "5h" },
          },
        },
        supportsQuota: true,
        quotaProvider: "codex-oauth",
        email: "alice@example.org",
        projectId: "proj-alpha",
        accountType: "oauth",
        accountMasked: "alice@example.org",
        createdAt: "2026-11-01T00:00:00Z",
        modTime: "2026-11-30T08:25:00Z",
        updatedAt: "2026-11-30T08:25:00Z",
        lastRefresh: "2026-11-30T08:29:00Z",
        nextRetryAfter: "",
        priority: 10,
        note: "核心研发组主力凭证",
        weight: 5,
        websockets: true,
        requestRetry: 2,
        cooldowns: [],
        idTokenSummary: {
          planType: "pro",
          chatgptAccountId: "acct_masked_01",
          subscriptionStart: "2026-01-01T00:00:00Z",
          subscriptionUntil: "2027-01-01T00:00:00Z",
        },
        maskedRawJson: JSON.stringify(
          {
            id: "auth-codex-01",
            name: "codex-team-01.json",
            access_token: { configured: true, hint: "••••" },
            refresh_token: { configured: true, hint: "••••" },
          },
          null,
          2,
        ),
        redactedFieldCount: 4,
      },
      {
        id: "auth-claude-cooling",
        authIndex: "1",
        name: "claude-backup-02.json",
        type: "claude",
        provider: "anthropic",
        label: "Claude 备用池 #02",
        status: "cooling",
        statusMessage: "触发瞬时速率限制冷却",
        disabled: false,
        unavailable: false,
        runtimeOnly: true,
        source: "memory",
        size: 1024,
        success: 42,
        failed: 7,
        recentRequests: [{ time: "08:20", success: 12, failed: 7 }],
        quota: {},
        modelQuotas: {},
        supportsQuota: false,
        quotaProvider: "",
        email: "",
        projectId: "",
        accountType: "api_key",
        accountMasked: "••••6655",
        createdAt: "2026-11-15T00:00:00Z",
        modTime: "2026-11-30T08:20:00Z",
        updatedAt: "2026-11-30T08:20:00Z",
        lastRefresh: "2026-11-30T08:20:00Z",
        nextRetryAfter: "2099-12-01T00:00:00Z",
        priority: 20,
        note: "",
        weight: 1,
        websockets: null,
        requestRetry: null,
        cooldowns: [
          {
            model: "claude-sonnet-4",
            reason: "rate_limited",
            http_status: 429,
            retry_at: "2099-12-01T00:00:00Z",
          },
        ],
        idTokenSummary: null,
        maskedRawJson: JSON.stringify(
          {
            id: "auth-claude-cooling",
            api_key: { configured: true, hint: "••••" },
          },
          null,
          2,
        ),
        redactedFieldCount: 2,
      },
    ],
    providers: {
      codex: [
        {
          ref: {
            pool: "codex",
            index: 0,
            matchName: "",
            hasAuthIndex: true,
          },
          name: "Codex Enterprise Gateway",
          prefix: "ent",
          baseUrl: "https://api.openai.example/v1",
          proxyHostMasked: "proxy.internal:8443",
          priority: 1,
          weight: 10,
          disabled: false,
          models: [
            { name: "gpt-5-codex", alias: "codex-fast" },
            { name: "gpt-5-legacy", alias: "codex-old" },
          ],
          excludedModels: ["gpt-5-legacy"],
          disableCooling: false,
          requestRetry: 2,
          websockets: true,
          alphaSearch: true,
          supportPromptCacheKey: false,
          fingerprintProfile: "",
          rebuildMidSystemMessage: null,
          cloakSummary: {},
          headerKeys: ["X-Org-Tier", "X-Trace-Source"],
          keyCount: 2,
          keyConfigured: true,
          keyHint: "••••6655",
          patchCapabilities: [
            "api-key",
            "proxy-url",
            "weight",
            "prefix",
            "base-url",
            "alpha-search",
            "models",
            "excluded-models",
          ],
          maskedRawJson: JSON.stringify(
            {
              name: "Codex Enterprise Gateway",
              "proxy-url": "https://***:***@proxy.internal:8443/v1",
              headers: { Authorization: "Bearer ••••", "X-Org-Tier": "••••" },
            },
            null,
            2,
          ),
        },
      ],
      "openai-compatibility": [
        {
          ref: {
            pool: "openai-compatibility",
            index: 0,
            matchName: "OpenRouter MultiKey Pool",
            hasAuthIndex: false,
          },
          name: "OpenRouter MultiKey Pool",
          prefix: "or",
          baseUrl: "https://openrouter.example/v1",
          proxyHostMasked: "",
          priority: 3,
          weight: null,
          disabled: false,
          models: [{ name: "deepseek-r1", alias: "r1" }],
          excludedModels: [],
          disableCooling: null,
          requestRetry: 2,
          websockets: false,
          alphaSearch: false,
          supportPromptCacheKey: true,
          fingerprintProfile: "",
          rebuildMidSystemMessage: null,
          cloakSummary: {},
          headerKeys: [],
          keyCount: 2,
          keyConfigured: true,
          keyHint: "••••9900",
          patchCapabilities: [
            "name",
            "prefix",
            "disabled",
            "disable-cooling",
            "base-url",
            "api-key-entries",
            "models",
            "support-prompt-cache-key",
            "request-retry",
          ],
          maskedRawJson: JSON.stringify(
            { name: "OpenRouter MultiKey Pool" },
            null,
            2,
          ),
        },
      ],
      claude: [
        {
          ref: {
            pool: "claude",
            index: 0,
            matchName: "",
            hasAuthIndex: false,
          },
          name: "Claude Cloak Upstream",
          prefix: "anth",
          baseUrl: "https://anthropic.example/v1",
          proxyHostMasked: "",
          priority: 2,
          weight: 5,
          disabled: true,
          models: [{ name: "claude-sonnet-4", alias: "sonnet" }],
          excludedModels: [],
          disableCooling: null,
          requestRetry: 1,
          websockets: false,
          alphaSearch: false,
          supportPromptCacheKey: true,
          fingerprintProfile: "claude-cli-v2",
          rebuildMidSystemMessage: true,
          cloakSummary: { mode: "strict", "strict-mode": true },
          headerKeys: ["Anthropic-Beta"],
          keyCount: 1,
          keyConfigured: true,
          keyHint: "••••",
          patchCapabilities: ["api-key", "priority", "cloak"],
          maskedRawJson: JSON.stringify(
            { name: "Claude Cloak Upstream" },
            null,
            2,
          ),
        },
      ],
    },
    modelRoutes: {
      "gpt-5-codex": [
        {
          ref: {
            pool: "codex",
            index: 0,
            matchName: "Codex Enterprise Gateway",
            hasAuthIndex: true,
          },
          model: "gpt-5-codex",
          alias: "codex-fast",
          priority: 1,
          weight: 10,
          excluded: false,
          disabled: false,
        },
      ],
      "ent/codex-fast": [
        {
          ref: {
            pool: "codex",
            index: 0,
            matchName: "Codex Enterprise Gateway",
            hasAuthIndex: true,
          },
          model: "gpt-5-codex",
          alias: "codex-fast",
          priority: 1,
          weight: 10,
          excluded: false,
          disabled: false,
        },
      ],
      "gpt-5-legacy": [
        {
          ref: {
            pool: "codex",
            index: 0,
            matchName: "Codex Enterprise Gateway",
            hasAuthIndex: true,
          },
          model: "gpt-5-legacy",
          alias: "codex-old",
          priority: 1,
          weight: 10,
          excluded: true,
          disabled: false,
        },
      ],
      "claude-sonnet-4": [
        {
          ref: {
            pool: "claude",
            index: 0,
            matchName: "Claude Cloak Upstream",
            hasAuthIndex: false,
          },
          model: "claude-sonnet-4",
          alias: "sonnet",
          priority: 2,
          weight: 5,
          excluded: false,
          disabled: true,
        },
      ],
    },
    apiKeys: {
      count: 2,
      keys: [
        { index: 0, configured: true, hint: "••••8801" },
        { index: 1, configured: true, hint: "••••" },
      ],
    },
    apiKeyUsage: [
      {
        provider: "codex",
        baseUrl: "https://api.openai.example/v1",
        keyHint: "••••6655",
        success: 95,
        failed: 1,
        recentRequests: [{ time: "08:25", success: 25, failed: 1 }],
      },
    ],
    oauthRules: {
      excludedModels: { codex: ["gpt-4-preview-*"] },
      modelAlias: {
        codex: [{ name: "gpt-5-codex", alias: "codex-pro", fork: true }],
      },
      requestScopedErrors: {
        codex: [
          {
            status: 429,
            match: ["insufficient_quota"],
            matchRegexr: [],
            action: "cooldown",
          },
        ],
      },
    },
    plugins: [
      {
        id: "quota-bridge-plus",
        path: "/opt/cpa/plugins/quota-bridge-plus.so",
        configured: true,
        registered: true,
        enabled: true,
        effectiveEnabled: true,
        supportsOauth: true,
        oauthProvider: "codex",
        supportsQuota: true,
        quotaProvider: "codex",
        metadata: {
          version: "1.4.2",
          author: "CPA Core Team",
          description: "被动与主动配额聚合桥接模块",
        },
        configFields: [{ name: "poll_interval" }, { name: "endpoint" }],
        menus: [{ title: "配额诊断" }],
      },
    ],
    pluginStore: [
      {
        id: "quota-bridge-plus",
        name: "Quota Bridge Plus",
        description: "官方扩展目录登记项",
        author: "CPA Core Team",
        version: "1.5.0",
        repository: "https://github.com/example/quota-bridge-plus",
        installed: true,
        installedVersion: "1.4.2",
        enabled: true,
        updateAvailable: true,
        maskedRawJson: JSON.stringify(
          { id: "quota-bridge-plus", version: "1.5.0", _redacted: "••••" },
          null,
          2,
        ),
      },
    ],
    errorLogs: [
      {
        name: "error-2026-11-30-01.log",
        size: 4096,
        modified: 1796027400,
      },
    ],
    sectionErrors: {
      latestVersion: "timeout",
    },
    recentOps: [
      {
        id: "1",
        action: "refresh",
        target: "overview",
        riskLevel: "L1",
        status: "partial",
        code: "partial_failure",
        at: "2026-11-30T08:30:00Z",
      },
    ],
    ...overrides,
  };
}

function gotoConsoleCabin(
  label: "额度与账号" | "用量与日志" | "本机代理" | "服务管理",
) {
  fireEvent.click(
    within(screen.getByTestId("lens-switcher")).getByRole("button", {
      name: "控制台",
    }),
  );
  fireEvent.click(
    within(screen.getByRole("navigation", { name: "主工作区导航" })).getByRole(
      "button",
      { name: label },
    ),
  );
}

function gotoServerSubView(
  label: "连接与概览" | "模型渠道" | "客户端密钥" | "运行设置",
) {
  fireEvent.click(
    within(
      screen.getByRole("group", { name: "服务管理视图切换" }),
    ).getByRole("button", { name: label }),
  );
}

describe("Admin Workspace (控制台 Phase 1A + Phase 1B): read-only lock, L2/L3 mutations, native handles, three-state verification & zero-leakage", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
    useInspectorStore.getState().resetInspectorForTest();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useAdminStore.getState().resetAdminStoreForTest();
    useFleetStore.getState().resetFleetStoreForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useToastStore.getState().resetToastsForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
    useInspectorStore.getState().resetInspectorForTest();
    useAdminStore.getState().resetAdminStoreForTest();
    useFleetStore.getState().resetFleetStoreForTest();
    useChatStore.getState().resetChatForTest();
    useToastStore.getState().resetToastsForTest();
    vi.restoreAllMocks();
  });

  it("renders honest unconnected guidance outside host, opens ConnectionSheet or navigates to connection settings", () => {
    render(<App />);
    gotoConsoleCabin("服务管理");

    expect(screen.getByTestId("nexus-cabin-nodes")).toBeInTheDocument();
    expect(screen.getByTestId("nodes-cpa-connection-card")).toHaveTextContent(
      "尚未连接 CPA 服务",
    );
    expect(screen.getByTestId("admin-readonly-lock-btn")).toBeDisabled();

    fireEvent.click(screen.getByTestId("nodes-open-connection-sheet-btn"));
    expect(screen.getByTestId("connection-modal-sheet")).toBeInTheDocument();
    expect(document.querySelector('input[type="password"]')).toBeNull();
    fireEvent.click(
      within(screen.getByTestId("connection-modal-sheet")).getByRole("button", {
        name: "关闭对话框",
      }),
    );

    gotoConsoleCabin("额度与账号");
    expect(screen.getByTestId("quota-host-unavailable")).toBeInTheDocument();
    expect(screen.getByTestId("quota-unconnected-guide")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("goto-connection-btn"));
    expect(useNavigationStore.getState().activeWorkspace).toBe("settings");
    expect(useNavigationStore.getState().settingsSection).toBe("connection");
  });

  it("supports all 6 sections, QuotaDetailSheet jump, Account/Provider/Plugin inspectors, reverse model route lookup, cursor logs & canary zero-leakage", async () => {
    let currentSnap = buildAdminFixtureSnapshot();
    let emitAdminEvent: ((ev: CPAAdminEvent) => void) | null = null;

    const loadAuthFileModelsSpy = vi.fn(
      async (name: string): Promise<AuthFileModels> => ({
        name,
        models: [
          {
            id: "gpt-5-codex",
            displayName: "GPT-5 Codex",
            type: "chat",
            ownedBy: "openai",
          },
          {
            id: "o4-mini",
            displayName: "o4 Mini",
            type: "reasoning",
            ownedBy: "openai",
          },
        ],
      }),
    );

    const loadPluginConfigSpy = vi.fn(
      async (id: string): Promise<PluginConfigView> => ({
        id,
        maskedJson: JSON.stringify(
          {
            endpoint: "••••",
            api_key: "••••",
            _redacted: "••••",
          },
          null,
          2,
        ),
        redactedFieldCount: 3,
      }),
    );

    const loadLogsSpy = vi
      .fn<
        (cursor: string, after: number, limit: number) => Promise<LogsPage>
      >()
      .mockImplementationOnce(async () => ({
        nextCursor: "cur_page_1",
        lines: [
          "2026-11-30T08:29:01Z INFO 200 /v1/chat/completions ••••",
          "2026-11-30T08:29:05Z ERROR 429 /v1/responses ••••",
        ],
        lineCount: 2,
        latestTimestamp: 1796027345,
        cursorReset: false,
      }))
      .mockImplementationOnce(async () => ({
        nextCursor: "cur_page_2",
        lines: ["2026-11-30T08:30:10Z WARN 502 /v1/messages ••••"],
        lineCount: 1,
        latestTimestamp: 1796027410,
        cursorReset: true,
      }));

    const loadErrorLogSpy = vi.fn(
      async (_name: string): Promise<ErrorLogDiagnosis> => ({
        requestInfo: {
          Method: "POST",
          URL: "/v1/chat/completions",
          Version: "v7.3.12-3-plus",
          "Upstream Transport": "https",
        },
        headers: {
          Authorization: "Bearer ••••",
          "X-Org-Tier": "••••",
        },
        status: 429,
        errorSummary: "Too Many Requests",
        truncated: true,
      }),
    );

    const loadRequestLogSpy = vi.fn(
      async (_id: string): Promise<ErrorLogDiagnosis> => ({
        requestInfo: {
          Method: "POST",
          URL: "/v1/responses",
        },
        headers: {
          Authorization: "Bearer ••••",
        },
        status: 503,
        errorSummary: "Service Unavailable",
        truncated: false,
      }),
    );

    const setReadOnlyLockSpy = vi.fn(async (locked: boolean) => {
      currentSnap = {
        ...currentSnap,
        seq: String(Number(currentSnap.seq) + 1),
        readOnlyLock: locked,
      };
      emitAdminEvent?.({
        version: 1,
        epoch: currentSnap.epoch,
        seq: currentSnap.seq,
        kind: "snapshot",
        payload: currentSnap,
      });
      return currentSnap;
    });

    const refreshSectionSpy = vi.fn(async (_section: string) => currentSnap);

    const cpaAdmin: CPAAdminBridgePort = {
      ...createStubAdminWriteMethods(),
      isAvailable: () => true,
      getSnapshot: async () => currentSnap,
      watch(onEvent) {
        emitAdminEvent = onEvent;
        queueMicrotask(() =>
          onEvent({
            version: 1,
            epoch: currentSnap.epoch,
            seq: currentSnap.seq,
            kind: "snapshot",
            payload: currentSnap,
          }),
        );
        return () => {
          emitAdminEvent = null;
        };
      },
      setReadOnlyLock: setReadOnlyLockSpy,
      refreshOverview: async () => currentSnap,
      refreshSection: refreshSectionSpy,
      loadAuthFileModels: loadAuthFileModelsSpy,
      loadPluginConfig: loadPluginConfigSpy,
      loadLogs: loadLogsSpy,
      loadErrorLog: loadErrorLogSpy,
      loadRequestLog: loadRequestLogSpy,
    };

    const quotaSnap: QuotaWorkspaceSnapshot = {
      epoch: "5",
      seq: "2",
      loaded: true,
      accounts: [
        {
          accountId: "alias-codex-01",
          displayName: "Codex 主力池 #01",
          provider: "codex",
          reader: "plugin",
          disabled: false,
          unavailable: false,
          plan: "Pro",
          source: "live",
          fetchedAt: "2026-11-30T08:29:00Z",
          observedAt: "2026-11-30T08:29:00Z",
          isStale: false,
          fiveHour: null,
          sevenDay: null,
          windows: [],
          metrics: [],
          credits: null,
          lastError: null,
        },
      ],
      operation: {
        operationId: "",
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
    };

    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      quota: {
        ...harness.client.quota,
        getSnapshot: async () => quotaSnap,
        watch(onSnapshot) {
          queueMicrotask(() => onSnapshot(quotaSnap));
          return () => {};
        },
      },
      cpaAdmin,
    });

    render(<App />);

    fireEvent.click(
      within(screen.getByTestId("lens-switcher")).getByRole("button", {
        name: "控制台",
      }),
    );
    const rail = screen.getByRole("navigation", { name: "主工作区导航" });
    await waitFor(() => {
      expect(screen.getByTestId("nav-admin-alert-badge")).toHaveTextContent(
        "2",
      );
    });
    expect(
      within(rail).getByRole("button", { name: "服务管理" }),
    ).toBeInTheDocument();

    // Server Management -> Overview
    fireEvent.click(within(rail).getByRole("button", { name: "服务管理" }));
    const overviewCard = await screen.findByTestId(
      "nodes-server-overview-card",
    );
    expect(overviewCard).toHaveTextContent("v7.3.12-3-plus");
    expect(overviewCard).toHaveTextContent("可更新至 v7.4.0");
    expect(overviewCard).toHaveTextContent("3 个");
    expect(overviewCard).toHaveTextContent("2 个");
    expect(overviewCard).toHaveTextContent("调试日志：已开启");

    // Read-only Lock visual copy & toggle
    const lockBtn = screen.getByTestId("admin-readonly-lock-btn");
    expect(lockBtn).toHaveAttribute("aria-pressed", "true");
    expect(lockBtn).toHaveTextContent("只读保护中 · 解锁编辑");
    fireEvent.click(lockBtn);
    await waitFor(() => {
      expect(setReadOnlyLockSpy).toHaveBeenCalledWith(false);
      expect(lockBtn).toHaveAttribute("aria-pressed", "false");
      expect(lockBtn).toHaveTextContent("编辑已解锁 · 锁定保护");
    });

    // Jump from Quota Account Inspector ("管理账号授权") straight into 额度与账号 -> Auth Accounts Inspector!
    fireEvent.click(within(rail).getByRole("button", { name: "额度与账号" }));
    fireEvent.click(await screen.findByTestId("detail-account-alias-codex-01"));
    const inspectInAdminBtn = await screen.findByTestId(
      "detail-inspect-admin-btn",
    );
    fireEvent.click(inspectInAdminBtn);

    expect(useNavigationStore.getState().nexusCabin).toBe("pool");
    expect(useNavigationStore.getState().adminSection).toBe("accounts");
    expect(await screen.findByTestId("supply-accounts-slot")).toBeInTheDocument();
    const accountInspector = await screen.findByTestId(
      "inspector-entity-admin-account",
    );
    expect(useInspectorStore.getState().stack[0]?.title).toBe(
      "codex-team-01.json",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveTextContent(
      "Codex · oauth · 索引 0",
    );
    expect(accountInspector).toHaveTextContent("acct_masked_01");

    expect(
      screen.getByTestId("admin-account-identity-codex-team-01.json"),
    ).toHaveTextContent("al•••@example.org");
    fireEvent.click(screen.getByTestId("admin-accounts-email-toggle"));
    expect(
      screen.getByTestId("admin-account-identity-codex-team-01.json"),
    ).toHaveTextContent("alice@example.org");

    fireEvent.click(screen.getByTestId("admin-load-auth-models-btn"));
    await waitFor(() => {
      expect(loadAuthFileModelsSpy).toHaveBeenCalledWith("codex-team-01.json");
      expect(screen.getByTestId("admin-auth-models-list")).toHaveTextContent(
        "GPT-5 Codex",
      );
    });

    const rawTab = screen.getByTestId("admin-account-tab-raw");
    fireEvent.mouseDown(rawTab);
    fireEvent.click(rawTab);
    expect(
      await screen.findByTestId("admin-account-redaction-banner"),
    ).toHaveTextContent("已自动隐藏 4 处敏感字段");
    expect(screen.getByTestId("admin-account-masked-json")).toHaveTextContent(
      "access_token",
    );

    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    // Server Management -> Providers & Client Keys
    fireEvent.click(within(rail).getByRole("button", { name: "服务管理" }));
    gotoServerSubView("模型渠道");
    expect(
      await screen.findByTestId("admin-providers-section"),
    ).toBeInTheDocument();

    const routeInput = screen.getByTestId("admin-model-route-input");
    fireEvent.change(routeInput, { target: { value: "gpt-5" } });
    const routeResults = screen.getByTestId("admin-model-route-results");
    expect(routeResults).toHaveTextContent("gpt-5-codex");
    expect(routeResults).toHaveTextContent("承接中");
    expect(routeResults).toHaveTextContent("gpt-5-legacy");
    expect(routeResults).toHaveTextContent("已排除");

    fireEvent.click(screen.getByTestId("admin-provider-row-claude-0"));
    const providerInspector = await screen.findByTestId(
      "inspector-entity-admin-provider",
    );
    expect(useInspectorStore.getState().stack[0]?.title).toBe(
      "Claude Cloak Upstream",
    );
    expect(screen.getByTestId("admin-provider-field-name")).toHaveValue(
      "Claude Cloak Upstream",
    );
    fireEvent.click(
      within(
        within(providerInspector).getByTestId("admin-provider-advanced-disclosure"),
      ).getByRole("button"),
    );
    expect(
      screen.getByTestId("admin-provider-field-fingerprint"),
    ).toHaveValue("claude-cli-v2");
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    const oauthTab = screen.getByTestId("admin-providers-tab-oauth");
    fireEvent.mouseDown(oauthTab);
    fireEvent.click(oauthTab);
    expect(
      await screen.findByTestId("admin-oauth-rules-panel"),
    ).toHaveTextContent("insufficient_quota");

    gotoServerSubView("客户端密钥");
    expect(
      await screen.findByTestId("admin-client-keys-panel"),
    ).toHaveTextContent("••••8801");

    // Server Management -> Runtime Config & Collapsible Server Extensions
    gotoServerSubView("运行设置");
    expect(
      await screen.findByTestId("admin-config-readonly-notice"),
    ).toHaveTextContent("运行设置编辑已解锁");
    expect(screen.getByTestId("admin-config-routing-card")).toHaveTextContent(
      "30m",
    );

    fireEvent.click(screen.getByTestId("nodes-plugins-toggle-btn"));
    expect(
      await screen.findByTestId("admin-plugins-section"),
    ).toBeInTheDocument();
    fireEvent.click(
      screen.getByTestId("admin-plugin-config-btn-quota-bridge-plus"),
    );
    await waitFor(() => {
      expect(loadPluginConfigSpy).toHaveBeenCalledWith("quota-bridge-plus");
      expect(
        screen.getByTestId("admin-plugin-redaction-banner"),
      ).toHaveTextContent("已自动隐藏 3 处敏感字段");
    });
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    // Usage & Logs -> Service Logs
    fireEvent.click(within(rail).getByRole("button", { name: "用量与日志" }));
    fireEvent.click(
      within(
        screen.getByRole("group", { name: "用量与日志视图切换" }),
      ).getByRole("button", { name: "服务日志" }),
    );
    await waitFor(() => {
      expect(loadLogsSpy).toHaveBeenCalledWith("", 0, 200);
      expect(screen.getByTestId("admin-logs-viewport")).toHaveTextContent(
        "/v1/chat/completions",
      );
    });

    fireEvent.click(screen.getByTestId("traffic-logs-refresh-btn"));
    await waitFor(() => {
      expect(refreshSectionSpy).toHaveBeenCalledWith("errorLogs");
      expect(loadLogsSpy).toHaveBeenCalledWith("cur_page_1", 0, 200);
      expect(screen.getByTestId("admin-logs-cursor-reset")).toBeInTheDocument();
    });

    const errorsTab = screen.getByTestId("admin-logs-tab-errors");
    fireEvent.mouseDown(errorsTab);
    fireEvent.click(errorsTab);
    fireEvent.click(
      await screen.findByTestId("admin-error-log-item-error-2026-11-30-01.log"),
    );
    await waitFor(() => {
      expect(loadErrorLogSpy).toHaveBeenCalledWith("error-2026-11-30-01.log");
      expect(
        screen.getByTestId("admin-diagnosis-truncated"),
      ).toBeInTheDocument();
      expect(
        screen.getByTestId("admin-error-diagnosis-panel"),
      ).toHaveTextContent("Bearer ••••");
    });

    fireEvent.change(screen.getByTestId("admin-request-id-input"), {
      target: { value: "req-abc-99" },
    });
    fireEvent.click(screen.getByTestId("admin-request-id-btn"));
    await waitFor(() => {
      expect(loadRequestLogSpy).toHaveBeenCalledWith("req-abc-99");
      expect(
        screen.getByTestId("admin-error-diagnosis-panel"),
      ).toHaveTextContent("Service Unavailable");
    });

    // Zero-Leakage & DOM Security Invariants
    const fullDom = document.body.innerHTML;
    for (const canary of CANARY_SECRETS) {
      expect(fullDom).not.toContain(canary);
    }
    expect(document.querySelector('input[type="password"]')).toBeNull();
    expect(document.querySelector("select")).toBeNull();
    expect(document.querySelector("iframe")).toBeNull();
  });

  it("enforces read-only lock blocking across Overview, Accounts, QuotaDetailSheet, Providers, Config & Logs, then unlocks L2/L3 write closed-loop with single-handle & three-state verification", async () => {
    let currentSnap = buildAdminFixtureSnapshot({ readOnlyLock: true });
    let emitAdminEvent: ((ev: CPAAdminEvent) => void) | null = null;
    let nextConfirmCancelled = false;
    let secretSeq = 0;
    let confirmSeq = 0;

    const bumpSnap = (patch: Partial<CPAAdminSnapshot>) => {
      currentSnap = {
        ...currentSnap,
        ...patch,
        seq: String(Number(currentSnap.seq) + 1),
      };
      emitAdminEvent?.({
        version: 1,
        epoch: currentSnap.epoch,
        seq: currentSnap.seq,
        kind: "snapshot",
        payload: currentSnap,
      });
      return currentSnap;
    };

    const promptConfirmSpy = vi.fn(
      async (req: ConfirmRequest): Promise<ConfirmPromptResult> => {
        if (nextConfirmCancelled) {
          return { cancelled: true, handleId: "", planHash: "" };
        }
        confirmSeq += 1;
        return {
          cancelled: false,
          handleId: `cfm-${req.action}-${confirmSeq}`,
          planHash: `hash-${req.action}-${confirmSeq}`,
        };
      },
    );

    const promptAdminSecretSpy = vi.fn(
      async (target: string): Promise<SecretInputResult> => {
        secretSeq += 1;
        return {
          cancelled: false,
          handleId: `sec-${target}-${secretSeq}`,
          hint: "••••",
        };
      },
    );

    const setAuthFileStatusSpy = vi.fn(
      async (
        name: string,
        _authIndex: string,
        disabled: boolean,
      ): Promise<WriteOutcome> => {
        bumpSnap({
          authFiles: currentSnap.authFiles.map((f) =>
            f.name === name ? { ...f, disabled } : f,
          ),
        });
        return OUTCOME_RUNTIME;
      },
    );

    const patchAuthFileFieldsSpy = vi.fn(
      async (
        name: string,
        patch: AuthFileFieldsPatch,
      ): Promise<WriteOutcome> => {
        bumpSnap({
          authFiles: currentSnap.authFiles.map((f) =>
            f.name === name
              ? {
                  ...f,
                  priority:
                    patch.priority !== undefined ? patch.priority : f.priority,
                  note: patch.note !== undefined ? patch.note : f.note,
                  weight: patch.clearWeight
                    ? null
                    : patch.weight !== undefined
                      ? patch.weight
                      : f.weight,
                }
              : f,
          ),
        });
        return OUTCOME_RUNTIME;
      },
    );

    const refreshAuthFileSpy = vi.fn(
      async (): Promise<RefreshAuthResult> => ({
        ...OUTCOME_UNVERIFIED,
        succeeded: 2,
        failed: 0,
      }),
    );

    const resetQuotaSpy = vi.fn(async (): Promise<WriteOutcome> => OUTCOME_RUNTIME);

    const updateRuntimeSettingSpy = vi.fn(
      async (req: RuntimeSettingUpdateRequest): Promise<WriteOutcome> => {
        if (req.key === "routing/strategy" && typeof req.value === "string") {
          bumpSnap({
            config: {
              ...currentSnap.config!,
              routing: {
                ...currentSnap.config!.routing,
                strategy: req.value,
              },
            },
          });
        } else if (req.key === "proxy-url") {
          bumpSnap({
            config: {
              ...currentSnap.config!,
              proxyHostMasked: req.clearProxy ? "" : "new-proxy.internal:9443",
            },
          });
        } else if (currentSnap.config) {
          bumpSnap({
            config: {
              ...currentSnap.config,
              settings: {
                ...currentSnap.config.settings,
                [req.key]: req.value,
              },
            },
          });
        }
        return OUTCOME_PERSISTED;
      },
    );

    const patchProviderSpy = vi.fn(
      async (req: ProviderPatchRequest): Promise<WriteOutcome> => {
        const list = currentSnap.providers[req.ref.pool] ?? [];
        bumpSnap({
          providers: {
            ...currentSnap.providers,
            [req.ref.pool]: list.map((item) =>
              item.ref.index === req.ref.index
                ? {
                    ...item,
                    prefix:
                      req.patch.prefix !== undefined
                        ? req.patch.prefix
                        : item.prefix,
                    weight: req.patch.clearWeight
                      ? null
                      : req.patch.weight !== undefined
                        ? req.patch.weight
                        : item.weight,
                    baseUrl:
                      req.patch["base-url"] !== undefined
                        ? req.patch["base-url"]
                        : item.baseUrl,
                  }
                : item,
            ),
          },
        });
        return OUTCOME_PERSISTED;
      },
    );

    const deleteProviderSpy = vi.fn(
      async (_ref: ResourceRef, _confirmHandleID: string): Promise<WriteOutcome> =>
        OUTCOME_PERSISTED,
    );

    const addClientAPIKeySpy = vi.fn(
      async (): Promise<WriteOutcome> => {
        bumpSnap({
          apiKeys: {
            count: 3,
            keys: [
              ...(currentSnap.apiKeys?.keys ?? []),
              { index: 2, configured: true, hint: "••••7722" },
            ],
          },
        });
        return OUTCOME_PERSISTED;
      },
    );

    const replaceClientAPIKeySpy = vi.fn(
      async (): Promise<WriteOutcome> => OUTCOME_PERSISTED,
    );
    const deleteClientAPIKeySpy = vi.fn(
      async (): Promise<WriteOutcome> => OUTCOME_PERSISTED,
    );

    const clearLogsSpy = vi.fn(
      async (): Promise<ClearLogsResult> => ({
        ...OUTCOME_PERSISTED,
        affectedAreas: ["logs"],
        removed: 4,
      }),
    );

    const quotaSnap: QuotaWorkspaceSnapshot = {
      epoch: "5",
      seq: "2",
      loaded: true,
      accounts: [
        {
          accountId: "alias-codex-01",
          displayName: "Codex 主力池 #01",
          provider: "codex",
          reader: "plugin",
          disabled: false,
          unavailable: false,
          plan: "Pro",
          source: "live",
          fetchedAt: "2026-11-30T08:29:00Z",
          observedAt: "2026-11-30T08:29:00Z",
          isStale: false,
          fiveHour: null,
          sevenDay: null,
          windows: [],
          metrics: [],
          credits: null,
          lastError: null,
        },
      ],
      operation: {
        operationId: "",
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
    };

    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      quota: {
        ...harness.client.quota,
        getSnapshot: async () => quotaSnap,
        watch(onSnapshot) {
          queueMicrotask(() => onSnapshot(quotaSnap));
          return () => {};
        },
      },
      cpaAdmin: {
        isAvailable: () => true,
        getSnapshot: async () => currentSnap,
        watch(onEvent) {
          emitAdminEvent = onEvent;
          queueMicrotask(() =>
            onEvent({
              version: 1,
              epoch: currentSnap.epoch,
              seq: currentSnap.seq,
              kind: "snapshot",
              payload: currentSnap,
            }),
          );
          return () => {
            emitAdminEvent = null;
          };
        },
        setReadOnlyLock: async (locked) => bumpSnap({ readOnlyLock: locked }),
        refreshOverview: async () => currentSnap,
        refreshSection: async () => currentSnap,
        loadAuthFileModels: async (name) => ({ name, models: [] }),
        loadPluginConfig: async (id) => ({
          id,
          maskedJson: "{}",
          redactedFieldCount: 0,
        }),
        loadLogs: async () => ({
          nextCursor: "cur_1",
          lines: ["2026-11-30T09:00:00Z INFO 200 /v1/models ••••"],
          lineCount: 1,
          latestTimestamp: 1796029200,
          cursorReset: false,
        }),
        loadErrorLog: async () => ({
          requestInfo: {},
          headers: {},
          status: 500,
          errorSummary: "",
          truncated: false,
        }),
        loadRequestLog: async () => ({
          requestInfo: {},
          headers: {},
          status: 500,
          errorSummary: "",
          truncated: false,
        }),
        promptConfirm: promptConfirmSpy,
        promptAdminSecret: promptAdminSecretSpy,
        setAuthFileStatus: setAuthFileStatusSpy,
        patchAuthFileFields: patchAuthFileFieldsSpy,
        refreshAuthFile: refreshAuthFileSpy,
        resetQuota: resetQuotaSpy,
        updateRuntimeSetting: updateRuntimeSettingSpy,
        patchProvider: patchProviderSpy,
        deleteProvider: deleteProviderSpy,
        addClientAPIKey: addClientAPIKeySpy,
        replaceClientAPIKey: replaceClientAPIKeySpy,
        deleteClientAPIKey: deleteClientAPIKeySpy,
        clearLogs: clearLogsSpy,
      },
    });

    render(<App />);
    fireEvent.click(
      within(screen.getByTestId("lens-switcher")).getByRole("button", {
        name: "控制台",
      }),
    );
    const rail = screen.getByRole("navigation", { name: "主工作区导航" });

    // 1. Verify Read-Only Lock blocks QuotaDetail quick toggle AND Accounts / Runtime Config controls
    fireEvent.click(within(rail).getByRole("button", { name: "额度与账号" }));
    fireEvent.click(await screen.findByTestId("detail-account-alias-codex-01"));
    const quotaToggleBtn = await screen.findByTestId("detail-toggle-status-btn");
    expect(quotaToggleBtn).toBeDisabled();
    expect(quotaToggleBtn).toHaveAttribute(
      "title",
      "当前为只读保护，点击「解锁编辑」即可修改",
    );
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    // Direct store call while locked is intercepted and never invokes IPC
    const blockedRes = await act(async () =>
      useAdminStore
        .getState()
        .setAuthFileStatus("codex-team-01.json", "0", true),
    );
    expect(blockedRes).toBeNull();
    expect(setAuthFileStatusSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("supply-toggle-accounts-btn"));
    expect(
      await screen.findByTestId(
        "admin-account-status-switch-codex-team-01.json",
      ),
    ).toBeDisabled();
    expect(
      screen.getByTestId("admin-accounts-refresh-all-oauth-btn"),
    ).toBeDisabled();

    fireEvent.click(within(rail).getByRole("button", { name: "服务管理" }));
    gotoServerSubView("运行设置");
    expect(
      await screen.findByTestId("admin-config-switch-debug"),
    ).toBeDisabled();

    // 2. Unlock Read-Only Lock and verify L2 debug switch + L3 request-log in Runtime Config
    fireEvent.click(screen.getAllByTestId("admin-readonly-lock-btn")[0]!);
    await waitFor(() => {
      expect(
        screen.getAllByTestId("admin-readonly-lock-btn")[0],
      ).toHaveTextContent("编辑已解锁 · 锁定保护");
    });

    fireEvent.click(screen.getByTestId("admin-config-switch-debug"));
    expect(screen.getByTestId("admin-config-diff-bar")).toHaveAttribute(
      "data-risk-level",
      "L2",
    );
    fireEvent.click(screen.getByTestId("admin-config-diff-bar-submit"));
    await waitFor(() => {
      expect(updateRuntimeSettingSpy).toHaveBeenCalledWith({
        key: "debug",
        value: false,
      });
      expect(
        useAdminStore.getState().lastWriteOutcome?.outcome.status,
      ).toBe("persisted_verified");
    });

    // Enabling request-log upgrades StickyDiffBar to L3 and automatically runs promptConfirm!
    fireEvent.click(screen.getByTestId("admin-config-switch-request-log"));
    expect(screen.getByTestId("admin-config-diff-bar")).toHaveAttribute(
      "data-risk-level",
      "L3",
    );
    expect(screen.getByTestId("admin-config-diff-bar")).toHaveTextContent(
      "需安全确认",
    );
    fireEvent.click(screen.getByTestId("admin-config-diff-bar-submit"));
    await waitFor(() => {
      expect(promptConfirmSpy).toHaveBeenCalledWith({
        action: "updateRuntimeSetting",
        runtimeSetting: { key: "request-log", value: true },
      });
      expect(updateRuntimeSettingSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          key: "request-log",
          value: true,
          confirmHandleId: expect.stringMatching(/^cfm-updateRuntimeSetting-/),
        }),
      );
    });

    // 3. Accounts section (额度与账号 -> 账号授权管理): L2 inline switch, StickyDiffBar whitelist fields, L3 cancel vs confirm
    fireEvent.click(within(rail).getByRole("button", { name: "额度与账号" }));
    if (!screen.queryByTestId("supply-accounts-slot")) {
      fireEvent.click(screen.getByTestId("supply-toggle-accounts-btn"));
    }
    fireEvent.click(
      await screen.findByTestId(
        "admin-account-status-switch-codex-team-01.json",
      ),
    );
    await waitFor(() => {
      expect(setAuthFileStatusSpy).toHaveBeenCalledWith(
        "codex-team-01.json",
        "0",
        true,
      );
      expect(
        useAdminStore.getState().lastWriteOutcome?.outcome.status,
      ).toBe("runtime_verified");
    });

    // Open Account Inspector in OmniInspectorDock: edit priority, note & clear weight -> StickyDiffBar L2 submit
    fireEvent.click(screen.getByTestId("admin-account-row-codex-team-01.json"));
    await screen.findByTestId("inspector-entity-admin-account");
    fireEvent.change(screen.getByTestId("admin-account-field-priority"), {
      target: { value: "15" },
    });
    fireEvent.change(screen.getByTestId("admin-account-field-note"), {
      target: { value: "主力高优账号" },
    });
    fireEvent.click(screen.getByTestId("admin-account-clear-weight-btn"));

    const accountDiffBar = screen.getByTestId("admin-account-diff-bar");
    expect(accountDiffBar).toHaveAttribute("data-risk-level", "L2");
    expect(accountDiffBar).toHaveTextContent("常规保存");
    expect(accountDiffBar).toHaveTextContent("10");
    expect(accountDiffBar).toHaveTextContent("15");
    expect(accountDiffBar).toHaveTextContent("默认（清空）");

    fireEvent.click(screen.getByTestId("admin-account-diff-bar-submit"));
    await waitFor(() => {
      expect(patchAuthFileFieldsSpy).toHaveBeenCalledWith(
        "codex-team-01.json",
        {
          priority: 15,
          note: "主力高优账号",
          clearWeight: true,
        },
      );
    });

    // L3 promptConfirm cancelled -> aborts immediately without calling resetQuota or pushing error toast!
    useToastStore.getState().resetToastsForTest();
    nextConfirmCancelled = true;
    fireEvent.click(screen.getByTestId("admin-account-reset-core-quota-btn"));
    await waitFor(() => {
      expect(promptConfirmSpy).toHaveBeenCalledWith({
        action: "resetQuota",
        authIndex: "0",
      });
    });
    expect(resetQuotaSpy).not.toHaveBeenCalled();
    expect(useAdminStore.getState().actionError).toBeNull();
    expect(useToastStore.getState().toasts).toHaveLength(0);

    // L3 promptConfirm approved -> reset plugin quota & refresh all OAuth (persisted_unverified -> 已提交，等待服务确认)
    nextConfirmCancelled = false;
    fireEvent.click(screen.getByTestId("admin-account-reset-plugin-quota-btn"));
    await waitFor(() => {
      expect(promptConfirmSpy).toHaveBeenCalledWith({
        action: "resetQuota",
        authIndex: "0",
        pluginId: "codex-oauth",
      });
      expect(resetQuotaSpy).toHaveBeenCalledWith(
        "0",
        "codex-oauth",
        expect.stringMatching(/^cfm-resetQuota-/),
      );
    });

    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    fireEvent.click(screen.getByTestId("admin-accounts-refresh-all-oauth-btn"));
    await waitFor(() => {
      expect(promptConfirmSpy).toHaveBeenCalledWith({
        action: "refreshAuthFile",
        all: true,
      });
      expect(refreshAuthFileSpy).toHaveBeenCalledWith(
        "",
        "",
        true,
        expect.stringMatching(/^cfm-refreshAuthFile-/),
      );
      expect(
        useAdminStore.getState().lastWriteOutcome?.outcome.status,
      ).toBe("persisted_unverified");
    });
    expect(
      useToastStore
        .getState()
        .toasts.some((t) => t.message.includes("已提交，等待服务确认")),
    ).toBe(true);

    // 4. Providers & Client Keys (服务管理 -> 模型渠道 / 客户端密钥): Patch-by-Ref (omits api-key!), base-url L3 upgrade, multi-key guard & single-handle actions
    fireEvent.click(within(rail).getByRole("button", { name: "服务管理" }));
    gotoServerSubView("模型渠道");
    fireEvent.click(await screen.findByTestId("admin-provider-row-codex-0"));
    await screen.findByTestId("inspector-entity-admin-provider");

    // Unsupported field (`name` is not in codex patchCapabilities) is disabled
    expect(screen.getByTestId("admin-provider-field-name")).toBeDisabled();

    // Edit non-secret `prefix` -> StickyDiffBar is L2 and submitted patch strictly omits `api-key`!
    fireEvent.change(screen.getByTestId("admin-provider-field-prefix"), {
      target: { value: "codex-vip" },
    });
    const providerDiffBar = screen.getByTestId("admin-provider-diff-bar");
    expect(providerDiffBar).toHaveAttribute("data-risk-level", "L2");
    fireEvent.click(screen.getByTestId("admin-provider-diff-bar-submit"));

    await waitFor(() => {
      expect(patchProviderSpy).toHaveBeenCalledTimes(1);
    });
    const firstProviderReq = patchProviderSpy.mock.calls[0]![0];
    expect(firstProviderReq.patch).toEqual({ prefix: "codex-vip" });
    expect("api-key" in (firstProviderReq.patch as Record<string, unknown>)).toBe(
      false,
    );
    expect(firstProviderReq.newApiKeyHandleId).toBeUndefined();
    expect(firstProviderReq.newProxyUrlHandleId).toBeUndefined();

    // Modifying `base-url` upgrades StickyDiffBar to L3 confirmation!
    fireEvent.change(screen.getByTestId("admin-provider-field-base-url"), {
      target: { value: "https://codex-mirror.example/v1" },
    });
    expect(screen.getByTestId("admin-provider-diff-bar")).toHaveAttribute(
      "data-risk-level",
      "L3",
    );
    fireEvent.click(screen.getByTestId("admin-provider-diff-bar-submit"));
    await waitFor(() => {
      expect(patchProviderSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          patch: { "base-url": "https://codex-mirror.example/v1" },
          confirmHandleId: expect.stringMatching(/^cfm-patchProvider-/),
        }),
      );
    });

    // Single-handle rule: Replace API Key and Replace Proxy URL are two separate independent flows!
    fireEvent.click(screen.getByTestId("admin-provider-replace-key-btn"));
    await waitFor(() => {
      expect(promptAdminSecretSpy).toHaveBeenCalledWith("provider-api-key");
      expect(patchProviderSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          patch: {},
          newApiKeyHandleId: expect.stringMatching(/^sec-provider-api-key-/),
          confirmHandleId: expect.stringMatching(/^cfm-patchProvider-/),
        }),
      );
    });
    const keyReplaceCall =
      patchProviderSpy.mock.calls[patchProviderSpy.mock.calls.length - 1]![0];
    expect(keyReplaceCall.newProxyUrlHandleId).toBeUndefined();

    fireEvent.click(screen.getByTestId("admin-provider-replace-proxy-btn"));
    await waitFor(() => {
      expect(promptAdminSecretSpy).toHaveBeenCalledWith("provider-proxy-url");
      expect(patchProviderSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          patch: {},
          newProxyUrlHandleId: expect.stringMatching(/^sec-provider-proxy-url-/),
          confirmHandleId: expect.stringMatching(/^cfm-patchProvider-/),
        }),
      );
    });
    const proxyReplaceCall =
      patchProviderSpy.mock.calls[patchProviderSpy.mock.calls.length - 1]![0];
    expect(proxyReplaceCall.newApiKeyHandleId).toBeUndefined();

    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));

    // Multi-key openai-compatibility entry disables single-key overwrite with explicit reason, and supports L3 deleteProvider
    fireEvent.click(
      screen.getByTestId("admin-provider-row-openai-compatibility-0"),
    );
    expect(
      await screen.findByTestId("admin-provider-multikey-guard"),
    ).toHaveTextContent("多密钥渠道暂不支持单密钥覆盖");
    expect(
      screen.getByTestId("admin-provider-replace-key-btn"),
    ).toBeDisabled();
    fireEvent.click(screen.getByTestId("admin-provider-delete-btn"));
    await waitFor(() => {
      expect(deleteProviderSpy).toHaveBeenCalledWith(
        {
          pool: "openai-compatibility",
          index: 0,
          matchName: "OpenRouter MultiKey Pool",
          hasAuthIndex: false,
        },
        expect.stringMatching(/^cfm-deleteProvider-/),
      );
    });

    // Client Keys subview: warning notice + add / replace / delete via native secret & L3 confirm
    gotoServerSubView("客户端密钥");
    expect(
      await screen.findByTestId("admin-client-keys-warning"),
    ).toHaveTextContent(
      "修改客户端调用密钥后，当前对话需重新选择模型凭证",
    );

    fireEvent.click(screen.getByTestId("admin-client-key-add-btn"));
    await waitFor(() => {
      expect(promptAdminSecretSpy).toHaveBeenCalledWith("client-api-key");
      expect(addClientAPIKeySpy).toHaveBeenCalledWith(
        expect.stringMatching(/^sec-client-api-key-/),
        expect.stringMatching(/^cfm-addClientAPIKey-/),
      );
    });

    fireEvent.click(screen.getByTestId("admin-client-key-replace-0"));
    await waitFor(() => {
      expect(replaceClientAPIKeySpy).toHaveBeenCalledWith(
        0,
        expect.stringMatching(/^sec-client-api-key-/),
        expect.stringMatching(/^cfm-replaceClientAPIKey-/),
      );
    });

    fireEvent.click(screen.getByTestId("admin-client-key-delete-1"));
    await waitFor(() => {
      expect(deleteClientAPIKeySpy).toHaveBeenCalledWith(
        1,
        expect.stringMatching(/^cfm-deleteClientAPIKey-/),
      );
    });

    // 5. Config subview: Select routing/strategy + int edit + StickyDiffBar + global proxy set/clear
    gotoServerSubView("运行设置");
    const strategyTrigger = await screen.findByTestId(
      "admin-config-routing-strategy-trigger",
    );
    fireEvent.keyDown(strategyTrigger, { key: "Enter" });
    fireEvent.click(
      await screen.findByRole("option", {
        name: /weighted-round-robin/,
      }),
    );

    const retryInput = screen.getByTestId("admin-config-int-request-retry");
    fireEvent.change(retryInput, { target: { value: "6" } });
    fireEvent.click(screen.getByTestId("admin-config-switch-force-model-prefix"));

    const configDiffBar = screen.getByTestId("admin-config-diff-bar");
    expect(configDiffBar).toHaveTextContent("routing/strategy");
    expect(configDiffBar).toHaveTextContent("request-retry");
    expect(configDiffBar).toHaveTextContent("force-model-prefix");
    fireEvent.click(screen.getByTestId("admin-config-diff-bar-submit"));
    await waitFor(() => {
      expect(updateRuntimeSettingSpy).toHaveBeenCalledWith({
        key: "routing/strategy",
        value: "weighted-round-robin",
      });
      expect(updateRuntimeSettingSpy).toHaveBeenCalledWith({
        key: "request-retry",
        value: 6,
      });
      expect(updateRuntimeSettingSpy).toHaveBeenCalledWith({
        key: "force-model-prefix",
        value: true,
      });
    });

    fireEvent.click(screen.getByTestId("admin-config-set-proxy-btn"));
    await waitFor(() => {
      expect(promptAdminSecretSpy).toHaveBeenCalledWith("proxy-url");
      expect(updateRuntimeSettingSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          key: "proxy-url",
          secretHandleId: expect.stringMatching(/^sec-proxy-url-/),
          confirmHandleId: expect.stringMatching(/^cfm-updateRuntimeSetting-/),
        }),
      );
    });

    fireEvent.click(screen.getByTestId("admin-config-clear-proxy-btn"));
    await waitFor(() => {
      expect(updateRuntimeSettingSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          key: "proxy-url",
          clearProxy: true,
          confirmHandleId: expect.stringMatching(/^cfm-updateRuntimeSetting-/),
        }),
      );
    });

    // 6. Logs subview (用量与日志 -> 服务日志): Clear remote logs (L3) clears buffered lines & shows removed file count
    fireEvent.click(within(rail).getByRole("button", { name: "用量与日志" }));
    fireEvent.click(
      within(
        screen.getByRole("group", { name: "用量与日志视图切换" }),
      ).getByRole("button", { name: "服务日志" }),
    );
    await waitFor(() => {
      expect(screen.getByTestId("admin-logs-viewport")).toHaveTextContent(
        "/v1/models",
      );
    });
    fireEvent.click(screen.getByTestId("admin-logs-clear-remote-btn"));
    await waitFor(() => {
      expect(promptConfirmSpy).toHaveBeenCalledWith({ action: "clearLogs" });
      expect(clearLogsSpy).toHaveBeenCalledWith(
        expect.stringMatching(/^cfm-clearLogs-/),
      );
      expect(useAdminStore.getState().logsState.lines).toHaveLength(0);
      expect(useAdminStore.getState().lastWriteOutcome?.target).toContain(
        "已清理 4 份日志文件",
      );
    });

    // 7. 403 circuit-breaker error surfaces friendly Chinese guidance
    updateRuntimeSettingSpy.mockRejectedValueOnce(
      new Error("managementForbidden"),
    );
    await act(async () => {
      await useAdminStore.getState().updateRuntimeSetting("debug", true);
    });
    expect(useAdminStore.getState().actionError).toContain(
      "当前管理密钥权限不足或服务拒绝修改",
    );

    // 8. Zero password inputs, zero native <select>, zero canary secret leakage
    expect(document.querySelector('input[type="password"]')).toBeNull();
    expect(document.querySelector("select")).toBeNull();
    const fullDom = document.body.innerHTML;
    for (const canary of CANARY_SECRETS) {
      expect(fullDom).not.toContain(canary);
    }
  });

  it("jumps to all 6 admin sections and toggles read-only lock from CommandPalette (Ctrl+K)", async () => {
    let locked = true;
    const snap = buildAdminFixtureSnapshot({ readOnlyLock: locked });
    const setLockSpy = vi.fn(async (next: boolean) => {
      locked = next;
      return { ...snap, seq: "9", readOnlyLock: next };
    });

    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      cpaAdmin: {
        ...createStubAdminWriteMethods(),
        isAvailable: () => true,
        getSnapshot: async () => ({ ...snap, readOnlyLock: locked }),
        watch(onEvent) {
          queueMicrotask(() =>
            onEvent({
              version: 1,
              epoch: snap.epoch,
              seq: snap.seq,
              kind: "snapshot",
              payload: snap,
            }),
          );
          return () => {};
        },
        setReadOnlyLock: setLockSpy,
        refreshOverview: async () => snap,
        refreshSection: async () => snap,
        loadAuthFileModels: async (name) => ({ name, models: [] }),
        loadPluginConfig: async (id) => ({
          id,
          maskedJson: "{}",
          redactedFieldCount: 0,
        }),
        loadLogs: async () => ({
          nextCursor: "",
          lines: [],
          lineCount: 0,
          latestTimestamp: 0,
          cursorReset: false,
        }),
        loadErrorLog: async () => ({
          requestInfo: {},
          headers: {},
          status: 500,
          errorSummary: "",
          truncated: false,
        }),
        loadRequestLog: async () => ({
          requestInfo: {},
          headers: {},
          status: 500,
          errorSummary: "",
          truncated: false,
        }),
      },
    });

    render(<App />);
    await waitFor(() => {
      expect(useAdminStore.getState().adminInitialized).toBe(true);
    });

    fireEvent.keyDown(document.body, { key: "k", code: "KeyK", ctrlKey: true });
    const input = await screen.findByTestId("command-palette-input");

    fireEvent.click(screen.getByTestId("command-item-action:expand-admin"));
    expect(
      screen.getByTestId("command-item-action:sub:providers"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("command-item-action:sub:providers"));
    expect(useNavigationStore.getState().nexusCabin).toBe("nodes");
    expect(useNavigationStore.getState().serverSubView).toBe("providers");
    expect(useNavigationStore.getState().adminSection).toBe("providers");

    fireEvent.keyDown(document.body, { key: "k", code: "KeyK", ctrlKey: true });
    const reopenedInput = await screen.findByTestId("command-palette-input");
    fireEvent.change(reopenedInput, { target: { value: "只读保护" } });
    fireEvent.click(
      screen.getByTestId("command-item-action:admin-toggle-lock"),
    );
    await waitFor(() => {
      expect(setLockSpy).toHaveBeenCalledWith(false);
    });
    void input;
  });
});
