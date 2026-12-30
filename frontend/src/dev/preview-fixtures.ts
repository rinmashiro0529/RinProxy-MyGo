import type {
  AccountDetailDTO,
  CAPRowDTO,
  CAPSnapshotDTO,
  CAPWorkspaceSnapshot,
  ChatConversation,
  ChatEvent,
  ChatFolder,
  ChatMessage,
  ChatSummary,
  ConnectionSnapshot,
  Decision,
  InferenceState,
  QuotaWorkspaceSnapshot,
  TokenCounts,
  WindowDTO,
} from "@/bindings/system";
import {
  type CAPBridgePort,
  type ChatBridgePort,
  type ConnectionBridgePort,
  type DesktopBridgePort,
  type QuotaBridgePort,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { createInitialCapSnapshot } from "@/stores/cap-store";

export const PREVIEW_FIXTURE_SERVER = "https://preview.example.internal";
const EPOCH = "700";

const unavailable = () => Promise.reject(new Error("host_runtime_unavailable"));

function watchUnavailable(onDone?: (error?: unknown) => void): () => void {
  queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
  return () => {};
}

function isoFromNow(now: Date, offsetMs: number): string {
  return new Date(now.getTime() + offsetMs).toISOString();
}

function makeWindow(
  id: string,
  title: string,
  durationSeconds: string,
  usedFraction: number | null,
  resetAt: string,
): WindowDTO {
  return {
    id,
    title,
    durationSeconds,
    usedFraction,
    remainingFraction: usedFraction === null ? null : Math.max(0, 1 - usedFraction),
    resetAt,
    allowed: usedFraction === null ? null : usedFraction < 1,
    limitReached: usedFraction === null ? null : usedFraction >= 1,
  };
}

function makeAccount(
  now: Date,
  overrides: Partial<AccountDetailDTO> &
    Pick<AccountDetailDTO, "accountId" | "displayName">,
  fiveHourUsed: number | null,
  sevenDayUsed: number | null,
): AccountDetailDTO {
  const fiveHour = makeWindow("primary", "5-hour limit", "18000", fiveHourUsed, isoFromNow(now, 4 * 3_600_000));
  const sevenDay = makeWindow("secondary", "7-day limit", "604800", sevenDayUsed, isoFromNow(now, 4 * 86_400_000));
  return {
    provider: "codex",
    reader: "codex",
    disabled: false,
    unavailable: false,
    plan: "Pro",
    source: "live",
    fetchedAt: isoFromNow(now, -3 * 60_000),
    observedAt: isoFromNow(now, -3 * 60_000),
    isStale: false,
    fiveHour,
    sevenDay,
    windows: [fiveHour, sevenDay],
    metrics: [],
    credits: null,
    lastError: null,
    ...overrides,
  };
}

function createConnectionPort(): ConnectionBridgePort {
  const snapshot: ConnectionSnapshot = {
    state: "connected",
    epoch: EPOCH,
    credentialRevision: "1",
    seq: "1",
    serverAddress: PREVIEW_FIXTURE_SERVER,
    candidateAddress: "",
    intentId: "",
    isRememberedInVault: true,
    lastAttempt: "accepted",
    lastError: "",
    tainted: false,
  };
  return {
    isAvailable: () => true,
    getSnapshot: async () => snapshot,
    promptManagementKey: async () => ({ cancelled: true, handleId: "", hint: "" }),
    connect: async () => ({ epoch: EPOCH, operationId: "preview-connect", intentId: "preview-connect" }),
    cancelConnect: async () => {},
    forgetConnection: async () => {},
    restoreSaved: async () => snapshot,
    watch(onEvent) {
      queueMicrotask(() =>
        onEvent({ version: 1, epoch: EPOCH, operationId: "", seq: "1", kind: "snapshot", payload: snapshot }),
      );
      return () => {};
    },
  };
}

function createQuotaPort(now: Date): QuotaBridgePort {
  const accounts: AccountDetailDTO[] = [
    makeAccount(now, { accountId: "preview-main", displayName: "主力账号" }, 0.42, 0.18),
    makeAccount(now, { accountId: "preview-low", displayName: "备用账号 A" }, 0.86, 0.64),
    makeAccount(now, { accountId: "preview-over", displayName: "备用账号 B" }, 1.25, 0.91),
    makeAccount(
      now,
      { accountId: "preview-plugin", displayName: "Claude 团队", provider: "anthropic", reader: "plugin" },
      null,
      null,
    ),
    makeAccount(now, { accountId: "preview-disabled", displayName: "已停用账号", disabled: true }, 0.05, 0.02),
  ];
  const snapshot: QuotaWorkspaceSnapshot = {
    epoch: EPOCH,
    seq: "1",
    loaded: true,
    accounts,
    operation: {
      operationId: "",
      phase: "completed",
      busy: false,
      planned: accounts.length,
      processed: accounts.length,
      succeeded: accounts.length,
      failed: 0,
      skipped: 0,
    },
    capabilityWarning: null,
    lastError: null,
  };
  return {
    isAvailable: () => true,
    getSnapshot: async () => snapshot,
    refreshAll: async () => ({ epoch: EPOCH, operationId: "preview-refresh" }),
    refreshAccount: async () => ({ epoch: EPOCH, operationId: "preview-refresh-one" }),
    cancelRefresh: async () => {},
    getAccountDetail: async (accountId) => {
      const found = accounts.find((a) => a.accountId === accountId);
      if (!found) throw new Error("accountNotFound");
      return found;
    },
    getDiagnostics: async () => ({ epoch: EPOCH, accounts: [] }),
    watch(onSnapshot) {
      queueMicrotask(() => onSnapshot(snapshot));
      return () => {};
    },
  };
}

function createCapPort(now: Date): CAPBridgePort {
  const listeners = new Set<(snapshot: CAPWorkspaceSnapshot) => void>();
  let seq = 1n;

  const buildSnapshot = (range: string): CAPSnapshotDTO => {
    const window = { range, start: isoFromNow(now, -86_400_000), end: now.toISOString() };
    const models: CAPRowDTO[] = [
      { model: "claude-sonnet-4", provider: "anthropic", requests: "1284", totalTokens: "9053000", totalUsd: 18.42 },
      { model: "gpt-5-codex", provider: "openai", requests: "862", totalTokens: "5120400", totalUsd: 9.87 },
      { model: "gemini-2.5-pro", provider: "google", requests: "211", totalTokens: "1302000", totalUsd: 2.11 },
    ];
    const series: CAPRowDTO[] = Array.from({ length: 24 }, (_, i) => ({
      hour: isoFromNow(now, (i - 23) * 3_600_000),
      requests: String(60 + ((i * 37) % 90)),
      totalTokens: String(400000 + ((i * 7919) % 300000)),
    }));
    return {
      window,
      query: { window, accessMode: "anonymous", offset: null, limit: null },
      schemaVersion: "1",
      generatedAt: window.end,
      range,
      lastUsed: window.end,
      retainedSince: isoFromNow(now, -90 * 86_400_000),
      coverage: "covered",
      bucketSeconds: "3600",
      currency: "USD",
      estimateBasis: "price_book",
      priceBookRevision: "1",
      total: null,
      offset: null,
      limit: null,
      summary: {
        requests: "2357",
        failedRequests: "14",
        inputTokens: "11203400",
        outputTokens: "4272000",
        reasoningTokens: "980000",
        totalTokens: "15475400",
        totalUsd: 30.4,
      },
      models,
      monthlyModels: [],
      series,
      modelSeries: [],
      items: [],
      missingPrices: [],
      sources: ["[redacted]"],
      completeness: "",
      truncatedReason: "",
    };
  };

  const readyRegions = (range: string): Partial<CAPWorkspaceSnapshot> => {
    const snapshot = buildSnapshot(range);
    const region = { status: "ready", operationId: "", snapshot, requestedQuery: snapshot.query, error: null };
    return {
      selectedRange: range,
      monthlyOverview: range.startsWith("months:"),
      initial: region,
      trends: region,
      costs: region,
    };
  };

  let current: CAPWorkspaceSnapshot = {
    ...createInitialCapSnapshot(EPOCH),
    seq: "1",
    ...readyRegions("86400"),
  };

  const emit = (next: CAPWorkspaceSnapshot) => {
    current = next;
    for (const fn of listeners) fn(next);
  };

  return {
    isAvailable: () => true,
    getSnapshot: async () => current,
    setAccessMode: async (mode) => {
      seq += 1n;
      current = { ...current, seq: seq.toString(), accessMode: mode };
      return current;
    },
    loadOverview: async (req) => {
      const operationId = `preview-cap-${seq + 1n}`;
      queueMicrotask(() => {
        seq += 1n;
        emit({ ...current, seq: seq.toString(), ...readyRegions(req.range) });
      });
      return { epoch: EPOCH, operationId };
    },
    loadGroupsPage: async () => ({ epoch: EPOCH, operationId: "preview-cap-groups" }),
    loadRequestsPage: async () => ({ epoch: EPOCH, operationId: "preview-cap-requests" }),
    retryResource: async () => ({ epoch: EPOCH, operationId: "preview-cap-retry" }),
    cancelOperation: async () => {},
    watch(onSnapshot) {
      listeners.add(onSnapshot);
      queueMicrotask(() => onSnapshot(current));
      return () => {
        listeners.delete(onSnapshot);
      };
    },
  };
}

const ZERO_COUNTS: TokenCounts = {
  input: "0",
  output: "0",
  reasoning: "0",
  total: "0",
  cacheRead: "0",
  cacheWrite: "0",
};

function makeMessage(
  overrides: Partial<ChatMessage> & Pick<ChatMessage, "id" | "seq" | "role" | "text">,
): ChatMessage {
  return {
    state: "completed",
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
    usage: ZERO_COUNTS,
    modelId: "",
    createdAt: "1795800000000",
    updatedAt: "1795800000000",
    versionIndex: 1,
    ...overrides,
  };
}

function makeSummary(
  overrides: Partial<ChatSummary> & Pick<ChatSummary, "id" | "title">,
): ChatSummary {
  return {
    version: "1",
    placeholder: false,
    server: PREVIEW_FIXTURE_SERVER,
    summary: "",
    messageCount: "0",
    lastState: "completed",
    webSearch: false,
    updatedAt: "1795800000000",
    lastMessageAt: "1795800000000",
    pinned: false,
    folderId: "",
    ...overrides,
  };
}

function createChatPort(): ChatBridgePort {
  const folders: ChatFolder[] = [];
  const conversations = new Map<string, ChatConversation>([
    [
      "preview-conv-1",
      {
        systemPrompt: "",
        summary: makeSummary({ id: "preview-conv-1", title: "重构额度卡片的状态逻辑", messageCount: "2" }),
        messages: [
          makeMessage({
            id: "preview-msg-1",
            seq: "1",
            role: "user",
            text: "帮我把额度卡片里“未知 / 不限额 / 超限”三种状态的判断抽成一个纯函数。",
          }),
          makeMessage({
            id: "preview-msg-2",
            seq: "2",
            role: "assistant",
            replyTo: "preview-msg-1",
            text: [
              "可以把读数先归一成三态，再由展示层决定文案：",
              "",
              "```ts",
              "type Reading =",
              '  | { kind: "unknown" }',
              '  | { kind: "unlimited" }',
              '  | { kind: "finite"; value: number };',
              "```",
              "",
              "- **未知**：不画进度条，只显示“—”。",
              "- **超限**：显示“已超限”，进度条封顶 100%。",
              "",
              "比例换算：$r = \\min(1, \\max(0, 1 - u))$。",
            ].join("\n"),
            usage: { ...ZERO_COUNTS, input: "412", output: "238", total: "650" },
          }),
        ],
      },
    ],
    [
      "preview-conv-2",
      {
        systemPrompt: "",
        summary: makeSummary({ id: "preview-conv-2", title: "周报润色", messageCount: "0", webSearch: true }),
        messages: [],
      },
    ],
  ]);

  const inference: InferenceState = {
    epoch: EPOCH,
    credentialRevision: "1",
    bound: true,
    options: [{ optionId: "preview-key", hint: "sk-•••7c9a" }],
    models: [
      { id: "claude-sonnet-4", owned_by: "anthropic", max_output_tokens: 64000, contextWindow: 200000 },
      { id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 128000 },
    ],
    modelId: "claude-sonnet-4",
    effort: "automatic",
  };

  const snapshot: ChatEvent = {
    version: "1",
    epoch: EPOCH,
    operationId: "preview-chat-stream",
    seq: "1",
    kind: "snapshot",
    payload: [],
  };

  const noopDecision: Decision = {
    epoch: EPOCH,
    operationId: "",
    confirmationId: "",
    previousServer: "",
    currentServer: "",
    messages: 0,
    images: 0,
    truncate: 0,
  };

  return {
    isAvailable: () => true,
    createConversation: async (webSearch, systemPrompt) => {
      const id = `preview-conv-${conversations.size + 1}`;
      const summary = makeSummary({ id, title: "新对话", placeholder: true, webSearch });
      conversations.set(id, { systemPrompt, summary, messages: [] });
      return summary;
    },
    listSummaries: async () => [...conversations.values()].map((c) => c.summary),
    readConversation: async (conversationId) => {
      const found = conversations.get(conversationId);
      if (!found) throw new Error("notFound");
      return found;
    },
    rename: async (scope, title) => {
      const found = conversations.get(scope.conversationId);
      if (!found) throw new Error("notFound");
      const version = (BigInt(found.summary.version) + 1n).toString();
      found.summary = { ...found.summary, title, placeholder: false, version };
      return version;
    },
    updateConversationSettings: async (scope, systemPrompt, webSearch) => {
      const found = conversations.get(scope.conversationId);
      if (!found) throw new Error("notFound");
      const version = (BigInt(found.summary.version) + 1n).toString();
      found.systemPrompt = systemPrompt;
      found.summary = { ...found.summary, webSearch, version };
      return version;
    },
    setPinned: async (scope, pinned) => {
      const found = conversations.get(scope.conversationId);
      if (!found) throw new Error("notFound");
      const version = (BigInt(found.summary.version) + 1n).toString();
      found.summary = { ...found.summary, pinned, version };
      return version;
    },
    listFolders: async () => [...folders],
    createFolder: async (name) => {
      const folder: ChatFolder = {
        id: `preview-folder-${folders.length + 1}`,
        name,
        sortOrder: String(folders.length),
        createdAt: "1795800000000",
        updatedAt: "1795800000000",
      };
      folders.push(folder);
      return folder;
    },
    renameFolder: async (id, name) => {
      const found = folders.find((f) => f.id === id);
      if (!found) throw new Error("notFound");
      found.name = name;
      return { ...found };
    },
    deleteFolder: async (id) => {
      const idx = folders.findIndex((f) => f.id === id);
      if (idx >= 0) folders.splice(idx, 1);
      for (const conv of conversations.values()) {
        if (conv.summary.folderId === id) {
          conv.summary = { ...conv.summary, folderId: "" };
        }
      }
    },
    moveToFolder: async (scope, folderId) => {
      const found = conversations.get(scope.conversationId);
      if (!found) throw new Error("notFound");
      const version = (BigInt(found.summary.version) + 1n).toString();
      found.summary = { ...found.summary, folderId, version };
      return version;
    },
    setWebSearch: async (scope, webSearch) => {
      const found = conversations.get(scope.conversationId);
      if (!found) throw new Error("notFound");
      const version = (BigInt(found.summary.version) + 1n).toString();
      found.summary = { ...found.summary, webSearch, version };
      return version;
    },
    selectReplyVersion: async (scope) => scope.version,
    readReplyVersion: async () => {
      throw new Error("notFound");
    },
    pickImages: async () => ({ accepted: [], rejected: [] }),
    getMessageImageThumbnails: async () => [],
    exportConversation: async () => ({ status: "saved" }),
    delete: async (scope) => {
      conversations.delete(scope.conversationId);
    },
    searchConversations: async (query) =>
      [...conversations.values()]
        .filter((c) => c.summary.title.includes(query.trim()))
        .map((c) => c.summary.id),
    getLibrary: async () => ({
      globalRules: "",
      memoryEnabled: false,
      searchProvider: "",
      memories: [],
      skills: [{ id: "preview-skill", command: "translate", name: "翻译", template: "请翻译：", enabled: true }],
    }),
    updateLibrary: async () => {},
    getInferenceState: async () => inference,
    discoverInferenceKeys: async () => ({ selected: true, options: inference.options }),
    selectInferenceKey: async () => {},
    refreshModels: async () => inference.models,
    selectModel: async (modelId, effort) => {
      inference.modelId = modelId;
      inference.effort = effort;
    },
    send: async () => noopDecision,
    editAndResend: async () => noopDecision,
    regenerate: async () => noopDecision,
    continue: async () => noopDecision,
    confirm: async () => noopDecision,
    stopGeneration: async () => {},
    getSnapshot: async () => snapshot,
    watch(onEvent) {
      queueMicrotask(() => onEvent(snapshot));
      return () => {};
    },
  };
}

const desktopUnavailable: DesktopBridgePort = {
  isAvailable: () => false,
  getState: unavailable,
  setSharingEnabled: unavailable,
  handleDeepLink: unavailable,
  openExternalLink: async () => ({ status: "unavailable" }),
  sendTestNotification: unavailable,
  watch: (_onState, onDone) => watchUnavailable(onDone),
};

export function createPreviewBridgeClient(now: Date = new Date()): WorkspaceBridgeClient {
  return {
    connection: createConnectionPort(),
    quota: createQuotaPort(now),
    cap: createCapPort(now),
    chat: createChatPort(),
    desktop: desktopUnavailable,
  };
}

export function installPreviewFixtures(): void {
  setWorkspaceBridgeClient(createPreviewBridgeClient());
}
