import { Channel, isMyGo } from "mygo-runtime";
import {
  type AccountDetailDTO,
  type ArenaLaneHandle,
  type ArenaLaneSpec,
  type AuthFileFieldsPatch,
  type AuthFileModels,
  type CAPPageRequest,
  type CAPQueryRequest,
  CAPService,
  type CAPWorkspaceSnapshot,
  type ChatConversation,
  type ChatDeltaFrame,
  type ChatEvent,
  type ChatFolder,
  type ChatLibrary,
  type ChatMessage,
  ChatService,
  type ChatSummary,
  type ClearLogsResult,
  type Command,
  type ConfirmPromptResult,
  type ConfirmRequest,
  type ConnectionEvent,
  type ConnectionReceipt,
  ConnectionService,
  type ConnectionSnapshot,
  type ConnectRequest,
  type CPAAdminEvent,
  CPAAdminService,
  type CPAAdminSnapshot,
  type Decision,
  type DeepLinkResultDTO,
  DesktopService,
  type DesktopStateDTO,
  type DiagnosticsSnapshotDTO,
  type ErrorLogDiagnosis,
  type ExportResult,
  type ForkEligibility,
  type ForkFromTraceRequest,
  type ForkFromTraceResult,
  type ForkMode,
  type FrozenHistoricalTool,
  type HealthInfo,
  type InferenceState,
  type KeyChoices,
  type LinkResult,
  type LiveStreamSnapshot,
  type LogsPage,
  type Model,
  type NotificationResultDTO,
  type OperationReceipt,
  OperationsService,
  type PickImagesResult,
  type PluginConfigView,
  PreferencesService,
  type ProviderPatchRequest,
  QuotaService,
  type QuotaWorkspaceSnapshot,
  type RefreshAuthResult,
  type ResourceRef,
  type RuntimeSettingUpdateRequest,
  type SaveWebSearchConfigRequest,
  type Scope,
  type SecretInputResult,
  type StartArenaRequest,
  type StartArenaResult,
  SystemService,
  type UIPreferences,
  type WebSearchConfigDTO,
  type WebSearchProviderDTO,
  WebSearchService,
  type WebSearchTestResultDTO,
  type Frame as WireFrame,
  type Snapshot as WireSnapshot,
  type WriteOutcome,
} from "../bindings/system";

export type {
  ArenaLaneHandle,
  ArenaLaneSpec,
  ChatDeltaFrame,
  ForkEligibility,
  ForkFromTraceRequest,
  ForkFromTraceResult,
  ForkMode,
  FrozenHistoricalTool,
  LiveStreamSnapshot,
  StartArenaRequest,
  StartArenaResult,
};

/**
 * Bridge client seam for MyGo IPC services (ARCHITECTURE.md §4, CONTRACTS.md §5).
 *
 * Rules:
 * - Never edit `src/bindings/*`; import generated bindings read-only here.
 * - Never issue browser `fetch` / `WebSocket` to CPA/CAP endpoints from UI.
 * - Gracefully surface `offline-preview` ("未连接桌面宿主运行时") when rendered
 *   outside the MyGo WebView host, never fabricating live Core truth.
 */

export type HostBridgeMode = "checking" | "connected-host" | "offline-preview";

export interface HostHealthSnapshot {
  mode: HostBridgeMode;
  health: HealthInfo | null;
  detail: string;
}

export const UNCONNECTED_HOST_RUNTIME_LABEL = "当前为离线界面预览模式";

function formatHealthStatusLabel(rawStatus: string): string {
  const normalized = rawStatus.trim().toLowerCase();
  if (normalized === "ok" || normalized === "healthy") {
    return "正常";
  }
  if (normalized === "degraded") {
    return "部分异常";
  }
  if (normalized === "unavailable" || normalized === "error") {
    return "不可用";
  }
  return "已连接";
}

function formatHealthCheckedAt(rawCheckedAt: string): string {
  const parsedMs = Date.parse(rawCheckedAt);
  if (Number.isFinite(parsedMs)) {
    return new Date(parsedMs).toLocaleTimeString("zh-CN", { hour12: false });
  }
  return "";
}

export async function probeLocalCoreHealth(): Promise<HostHealthSnapshot> {
  try {
    const info = await SystemService.health();
    if (
      info &&
      typeof info.status === "string" &&
      typeof info.checkedAt === "string"
    ) {
      const statusLabel = formatHealthStatusLabel(info.status);
      const checkedLabel = formatHealthCheckedAt(info.checkedAt);
      return {
        mode: "connected-host",
        health: info,
        detail: checkedLabel
          ? `后台服务：${statusLabel} · ${checkedLabel}`
          : `后台服务：${statusLabel}`,
      };
    }
    return {
      mode: "offline-preview",
      health: null,
      detail: UNCONNECTED_HOST_RUNTIME_LABEL,
    };
  } catch {
    return {
      mode: "offline-preview",
      health: null,
      detail: isMyGo()
        ? "后台服务状态检查失败"
        : UNCONNECTED_HOST_RUNTIME_LABEL,
    };
  }
}

export type UInt64Input = string | number | bigint;

export interface OperationReceiptDTO {
  readonly epoch: UInt64Input;
  readonly operationId: string;
}

export interface OperationFrameDTO<TPayload = unknown> {
  readonly version: number;
  readonly epoch: UInt64Input;
  readonly operationId: string;
  readonly seq: UInt64Input;
  readonly kind:
    | "progress"
    | "delta"
    | "reasoning"
    | "usage"
    | "resyncRequired"
    | "completed"
    | "failed"
    | "cancelled"
    | (string & {});
  readonly payload: TPayload;
}

export interface OperationSnapshotDTO<TState = unknown> {
  readonly epoch: UInt64Input;
  readonly operationId: string;
  readonly highWaterSeq: UInt64Input;
  readonly terminal: boolean;
  readonly state: TState;
}

export interface OperationsPort {
  watch(
    operationId: string,
    afterSeq: string,
    onFrame: (frame: WireFrame) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
  cancel(epoch: string, operationId: string): Promise<void>;
  getSnapshot(operationId: string): Promise<WireSnapshot>;
}

/**
 * Production-ready OperationsService adapter bound directly to generated `src/bindings/system.ts`.
 */
export const hostOperationsAdapter: OperationsPort = {
  watch(operationId, afterSeq, onFrame, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<WireFrame>((frame) => {
      if (!closed) {
        onFrame(frame);
      }
    });
    void OperationsService.watch(operationId, afterSeq, ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
  cancel(epoch, operationId) {
    return OperationsService.cancel(epoch, operationId);
  },
  getSnapshot(operationId) {
    return OperationsService.getSnapshot(operationId);
  },
};

export function mapWireSnapshotToCursorSnapshot(
  wire: WireSnapshot,
): OperationSnapshotDTO<{ text: string; state: string }> {
  const terminal =
    wire.state === "completed" ||
    wire.state === "failed" ||
    wire.state === "cancelled" ||
    wire.state === "stopped";
  return {
    epoch: wire.epoch,
    operationId: wire.operationId,
    highWaterSeq: wire.seq,
    terminal,
    state: {
      text: wire.text,
      state: wire.state,
    },
  };
}

// ---- WP-08 Workspace Ports (ConnectionService + QuotaService) ----

export interface ConnectionBridgePort {
  isAvailable(): boolean;
  getSnapshot(): Promise<ConnectionSnapshot>;
  promptManagementKey(serverAddress: string): Promise<SecretInputResult>;
  connect(req: ConnectRequest): Promise<ConnectionReceipt>;
  cancelConnect(intentId: string): Promise<void>;
  forgetConnection(): Promise<void>;
  restoreSaved(): Promise<ConnectionSnapshot>;
  watch(
    onEvent: (event: ConnectionEvent) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
}

export interface QuotaBridgePort {
  isAvailable(): boolean;
  getSnapshot(): Promise<QuotaWorkspaceSnapshot>;
  refreshAll(force: boolean): Promise<OperationReceipt>;
  refreshAccount(accountId: string, force: boolean): Promise<OperationReceipt>;
  cancelRefresh(epoch: string, operationId: string): Promise<void>;
  getAccountDetail(accountId: string): Promise<AccountDetailDTO>;
  getDiagnostics(): Promise<DiagnosticsSnapshotDTO>;
  watch(
    onSnapshot: (snapshot: QuotaWorkspaceSnapshot) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
}

export type CapAccessMode = "anonymous" | "managementKey";

export type CapRetryableResource =
  | "initial"
  | "trends"
  | "groups"
  | "costs"
  | "requests"
  | "sample";

export interface CAPBridgePort {
  isAvailable(): boolean;
  getSnapshot(): Promise<CAPWorkspaceSnapshot>;
  setAccessMode(mode: CapAccessMode): Promise<CAPWorkspaceSnapshot>;
  loadOverview(req: CAPQueryRequest): Promise<OperationReceipt>;
  loadGroupsPage(req: CAPPageRequest): Promise<OperationReceipt>;
  loadRequestsPage(req: CAPPageRequest): Promise<OperationReceipt>;
  retryResource(resource: CapRetryableResource): Promise<OperationReceipt>;
  cancelOperation(epoch: string, operationId: string): Promise<void>;
  watch(
    onSnapshot: (snapshot: CAPWorkspaceSnapshot) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
}

export type ChatEffort =
  | "automatic"
  | "off"
  | "low"
  | "medium"
  | "high"
  | "xhigh"
  | "max"
  | (string & {});

export interface ChatBridgePort {
  isAvailable(): boolean;
  createConversation(
    webSearch: boolean,
    systemPrompt: string,
  ): Promise<ChatSummary>;
  listSummaries(): Promise<ChatSummary[]>;
  readConversation(conversationId: string): Promise<ChatConversation>;
  rename(scope: Scope, title: string): Promise<string>;
  updateConversationSettings(
    scope: Scope,
    systemPrompt: string,
    webSearch: boolean,
  ): Promise<string>;
  setPinned(scope: Scope, pinned: boolean): Promise<string>;
  listFolders(): Promise<ChatFolder[]>;
  createFolder(name: string): Promise<ChatFolder>;
  renameFolder(id: string, name: string): Promise<ChatFolder>;
  deleteFolder(id: string): Promise<void>;
  moveToFolder(scope: Scope, folderId: string): Promise<string>;
  setWebSearch(scope: Scope, webSearch: boolean): Promise<string>;
  selectReplyVersion(scope: Scope, versionId: string): Promise<string>;
  readReplyVersion(conversationId: string, versionId: string): Promise<ChatMessage>;
  pickImages(conversationId: string): Promise<PickImagesResult>;
  captureClipboardAttachment?(conversationId: string): Promise<PickImagesResult>;
  drainDroppedAttachments?(conversationId: string): Promise<PickImagesResult>;
  watchDroppedAttachments?(
    onDrop: (result: PickImagesResult) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
  pinQueuedAttachments?(handleIds: string[], pinned: boolean): Promise<void>;
  releaseAttachments?(handleIds: string[]): Promise<void>;
  saveDraft?(scopeKey: string, text: string): Promise<void>;
  loadDraft?(scopeKey: string): Promise<string>;
  clearDraft?(scopeKey: string): Promise<void>;
  getLiveSnapshot?(streamKey: string): Promise<LiveStreamSnapshot>;
  watchDelta?(
    streamKey: string,
    onFrame: (frame: ChatDeltaFrame) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
  inspectForkEligibility?(
    traceId: string,
    sourceNodeId: string,
  ): Promise<ForkEligibility>;
  forkFromTrace?(req: ForkFromTraceRequest): Promise<ForkFromTraceResult>;
  startArena?(req: StartArenaRequest): Promise<StartArenaResult>;
  getMessageImageThumbnails(
    conversationId: string,
    messageId: string,
  ): Promise<string[]>;
  exportConversation(conversationId: string): Promise<ExportResult>;
  delete(scope: Scope): Promise<void>;
  searchConversations(query: string): Promise<string[]>;
  getLibrary(): Promise<ChatLibrary>;
  updateLibrary(library: ChatLibrary): Promise<void>;
  getInferenceState(): Promise<InferenceState>;
  discoverInferenceKeys(): Promise<KeyChoices>;
  selectInferenceKey(optionId: string): Promise<void>;
  refreshModels(): Promise<Model[]>;
  selectModel(modelId: string, effort: ChatEffort): Promise<void>;
  send(cmd: Command): Promise<Decision>;
  editAndResend(cmd: Command): Promise<Decision>;
  regenerate(cmd: Command): Promise<Decision>;
  continue(cmd: Command): Promise<Decision>;
  confirm(conversationId: string, confirmationId: string): Promise<Decision>;
  stopGeneration(epoch: string, operationId: string): Promise<void>;
  getSnapshot(): Promise<ChatEvent>;
  watch(
    onEvent: (event: ChatEvent) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
}

export interface WebSearchBridgePort {
  isAvailable(): boolean;
  getConfig(): Promise<WebSearchConfigDTO>;
  saveConfig(req: SaveWebSearchConfigRequest): Promise<WebSearchConfigDTO>;
  listProviders(): Promise<WebSearchProviderDTO[]>;
  promptKey(providerId: string): Promise<SecretInputResult>;
  saveKey(providerId: string, handleId: string): Promise<WebSearchProviderDTO>;
  clearKey(providerId: string): Promise<WebSearchProviderDTO>;
  testProvider(providerId: string): Promise<WebSearchTestResultDTO>;
}

export type DesktopNotificationCategory = "quota";

export interface DesktopBridgePort {
  isAvailable(): boolean;
  getState(): Promise<DesktopStateDTO>;
  setSharingEnabled(enabled: boolean): Promise<DesktopStateDTO>;
  setPrivacyShield?(enabled: boolean): Promise<DesktopStateDTO>;
  handleDeepLink(rawURL: string): Promise<DeepLinkResultDTO>;
  openExternalLink(rawURL: string): Promise<LinkResult>;
  sendTestNotification(
    category: DesktopNotificationCategory,
    correlationUuid: string,
  ): Promise<NotificationResultDTO>;
  watch(
    onState: (state: DesktopStateDTO) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
}

/**
 * Cosmetic UI preferences (`CPAQuota.ui.json` via Core). Never carries secrets
 * or server addresses; outside the host runtime the store degrades to memory.
 */
export interface PreferencesBridgePort {
  isAvailable(): boolean;
  get(): Promise<UIPreferences>;
  save(preferences: UIPreferences): Promise<void>;
}

export interface CPAAdminBridgePort {
  isAvailable(): boolean;
  getSnapshot(): Promise<CPAAdminSnapshot>;
  watch(
    onEvent: (event: CPAAdminEvent) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
  setReadOnlyLock(locked: boolean): Promise<CPAAdminSnapshot>;
  refreshOverview(): Promise<CPAAdminSnapshot>;
  refreshSection(section: string): Promise<CPAAdminSnapshot>;
  loadAuthFileModels(name: string): Promise<AuthFileModels>;
  loadPluginConfig(id: string): Promise<PluginConfigView>;
  loadLogs(cursor: string, after: number, limit: number): Promise<LogsPage>;
  loadErrorLog(name: string): Promise<ErrorLogDiagnosis>;
  loadRequestLog(id: string): Promise<ErrorLogDiagnosis>;
  promptConfirm(req: ConfirmRequest): Promise<ConfirmPromptResult>;
  promptAdminSecret(target: string): Promise<SecretInputResult>;
  setAuthFileStatus(
    name: string,
    authIndex: string,
    disabled: boolean,
  ): Promise<WriteOutcome>;
  patchAuthFileFields(
    name: string,
    patch: AuthFileFieldsPatch,
  ): Promise<WriteOutcome>;
  refreshAuthFile(
    name: string,
    authIndex: string,
    all: boolean,
    confirmHandleID: string,
  ): Promise<RefreshAuthResult>;
  resetQuota(
    authIndex: string,
    pluginID: string,
    confirmHandleID: string,
  ): Promise<WriteOutcome>;
  updateRuntimeSetting(req: RuntimeSettingUpdateRequest): Promise<WriteOutcome>;
  patchProvider(req: ProviderPatchRequest): Promise<WriteOutcome>;
  deleteProvider(
    ref: ResourceRef,
    confirmHandleID: string,
  ): Promise<WriteOutcome>;
  addClientAPIKey(
    secretHandleID: string,
    confirmHandleID: string,
  ): Promise<WriteOutcome>;
  replaceClientAPIKey(
    index: number,
    secretHandleID: string,
    confirmHandleID: string,
  ): Promise<WriteOutcome>;
  deleteClientAPIKey(
    index: number,
    confirmHandleID: string,
  ): Promise<WriteOutcome>;
  clearLogs(confirmHandleID: string): Promise<ClearLogsResult>;
}

export interface WorkspaceBridgeClient {
  readonly connection: ConnectionBridgePort;
  readonly quota: QuotaBridgePort;
  readonly cap?: CAPBridgePort;
  readonly cpaAdmin?: CPAAdminBridgePort;
  readonly chat?: ChatBridgePort;
  readonly webSearch?: WebSearchBridgePort;
  readonly desktop?: DesktopBridgePort;
  readonly preferences?: PreferencesBridgePort;
}

export const hostConnectionAdapter: ConnectionBridgePort = {
  isAvailable: () => isMyGo(),
  getSnapshot: () => ConnectionService.getSnapshot(),
  promptManagementKey: (serverAddress) =>
    ConnectionService.promptManagementKey(serverAddress),
  connect: (req) => ConnectionService.connect(req),
  cancelConnect: (intentId) => ConnectionService.cancelConnect(intentId),
  forgetConnection: () => ConnectionService.forgetConnection(),
  restoreSaved: () => ConnectionService.restoreSaved(),
  watch(onEvent, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<ConnectionEvent>((event) => {
      if (!closed) {
        onEvent(event);
      }
    });
    void ConnectionService.watch(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
};

export const hostQuotaAdapter: QuotaBridgePort = {
  isAvailable: () => isMyGo(),
  getSnapshot: () => QuotaService.getSnapshot(),
  refreshAll: (force) => QuotaService.refreshAll(force),
  refreshAccount: (accountId, force) =>
    QuotaService.refreshAccount(accountId, force),
  cancelRefresh: (epoch, operationId) =>
    QuotaService.cancelRefresh(epoch, operationId),
  getAccountDetail: (accountId) => QuotaService.getAccountDetail(accountId),
  getDiagnostics: () => QuotaService.getDiagnostics(),
  watch(onSnapshot, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<QuotaWorkspaceSnapshot>((snapshot) => {
      if (!closed) {
        onSnapshot(snapshot);
      }
    });
    void QuotaService.watch(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
};

export const hostCapAdapter: CAPBridgePort = {
  isAvailable: () => isMyGo(),
  getSnapshot: () => CAPService.getSnapshot(),
  setAccessMode: (mode) => CAPService.setAccessMode(mode),
  loadOverview: (req) => CAPService.loadOverview(req),
  loadGroupsPage: (req) => CAPService.loadGroupsPage(req),
  loadRequestsPage: (req) => CAPService.loadRequestsPage(req),
  retryResource: (resource) => CAPService.retryResource(resource),
  cancelOperation: (epoch, operationId) =>
    CAPService.cancelOperation(epoch, operationId),
  watch(onSnapshot, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<CAPWorkspaceSnapshot>((snapshot) => {
      if (!closed) {
        onSnapshot(snapshot);
      }
    });
    void CAPService.watch(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
};

export const hostChatAdapter: ChatBridgePort = {
  isAvailable: () => isMyGo(),
  createConversation: (webSearch, systemPrompt) =>
    ChatService.createConversation(webSearch, systemPrompt),
  listSummaries: () => ChatService.listSummaries(),
  readConversation: (conversationId) =>
    ChatService.readConversation(conversationId),
  rename: (scope, title) => ChatService.rename(scope, title),
  updateConversationSettings: (scope, systemPrompt, webSearch) =>
    ChatService.updateConversationSettings(scope, systemPrompt, webSearch),
  setPinned: (scope, pinned) => ChatService.setPinned(scope, pinned),
  listFolders: () => ChatService.listFolders(),
  createFolder: (name) => ChatService.createFolder(name),
  renameFolder: (id, name) => ChatService.renameFolder(id, name),
  deleteFolder: (id) => ChatService.deleteFolder(id),
  moveToFolder: (scope, folderId) => ChatService.moveToFolder(scope, folderId),
  setWebSearch: (scope, webSearch) => ChatService.setWebSearch(scope, webSearch),
  selectReplyVersion: (scope, versionId) =>
    ChatService.selectReplyVersion(scope, versionId),
  readReplyVersion: (conversationId, versionId) =>
    ChatService.readReplyVersion(conversationId, versionId),
  pickImages: (conversationId) => ChatService.pickImages(conversationId),
  captureClipboardAttachment: (conversationId) =>
    ChatService.captureClipboardAttachment(conversationId),
  drainDroppedAttachments: (conversationId) =>
    ChatService.drainDroppedAttachments(conversationId),
  watchDroppedAttachments(onDrop, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<PickImagesResult>((result) => {
      if (!closed) {
        onDrop(result);
      }
    });
    void ChatService.watchDroppedAttachments(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
  pinQueuedAttachments: (handleIds, pinned) =>
    ChatService.pinQueuedAttachments(handleIds, pinned),
  releaseAttachments: (handleIds) =>
    ChatService.releaseAttachments(handleIds),
  saveDraft: (scopeKey, text) => ChatService.saveDraft(scopeKey, text),
  loadDraft: (scopeKey) => ChatService.loadDraft(scopeKey),
  clearDraft: (scopeKey) => ChatService.clearDraft(scopeKey),
  getLiveSnapshot: (streamKey) => ChatService.getLiveSnapshot(streamKey),
  watchDelta(streamKey, onFrame, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<ChatDeltaFrame>((frame) => {
      if (!closed) {
        onFrame(frame);
      }
    });
    void ChatService.watchDelta(streamKey, ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
  inspectForkEligibility: (traceId, sourceNodeId) =>
    ChatService.inspectForkEligibility(traceId, sourceNodeId),
  forkFromTrace: (req) => ChatService.forkFromTrace(req),
  startArena: (req) => ChatService.startArena(req),
  getMessageImageThumbnails: (conversationId, messageId) =>
    ChatService.getMessageImageThumbnails(conversationId, messageId),
  exportConversation: (conversationId) =>
    ChatService.exportConversation(conversationId),
  delete: (scope) => ChatService.delete(scope),
  searchConversations: (query) => ChatService.searchConversations(query),
  getLibrary: () => ChatService.getLibrary(),
  updateLibrary: (library) => ChatService.updateLibrary(library),
  getInferenceState: () => ChatService.getInferenceState(),
  discoverInferenceKeys: () => ChatService.discoverInferenceKeys(),
  selectInferenceKey: (optionId) => ChatService.selectInferenceKey(optionId),
  refreshModels: () => ChatService.refreshModels(),
  selectModel: (modelId, effort) => ChatService.selectModel(modelId, effort),
  send: (cmd) => ChatService.send(cmd),
  editAndResend: (cmd) => ChatService.editAndResend(cmd),
  regenerate: (cmd) => ChatService.regenerate(cmd),
  continue: (cmd) => ChatService.continue(cmd),
  confirm: (conversationId, confirmationId) =>
    ChatService.confirm(conversationId, confirmationId),
  stopGeneration: (epoch, operationId) =>
    ChatService.stopGeneration(epoch, operationId),
  getSnapshot: () => ChatService.getSnapshot(),
  watch(onEvent, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<ChatEvent>((event) => {
      if (!closed) {
        onEvent(event);
      }
    });
    void ChatService.watch(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
};

const OFFLINE_WEB_SEARCH_PROVIDERS: readonly WebSearchProviderDTO[] = [
  {
    id: "tavily",
    displayName: "Tavily",
    capabilities: ["search"],
    needsKey: true,
    supportsRecency: false,
    legacyV1: true,
    status: "vaultUnavailable",
    hint: "",
    cooldownUntil: 0,
  },
  {
    id: "brave",
    displayName: "Brave Search",
    capabilities: ["search"],
    needsKey: true,
    supportsRecency: false,
    legacyV1: true,
    status: "vaultUnavailable",
    hint: "",
    cooldownUntil: 0,
  },
  {
    id: "exa",
    displayName: "Exa",
    capabilities: ["search", "fetch"],
    needsKey: true,
    supportsRecency: true,
    legacyV1: true,
    status: "vaultUnavailable",
    hint: "",
    cooldownUntil: 0,
  },
  {
    id: "serper",
    displayName: "Serper",
    capabilities: ["search"],
    needsKey: true,
    supportsRecency: false,
    legacyV1: true,
    status: "vaultUnavailable",
    hint: "",
    cooldownUntil: 0,
  },
  {
    id: "serpAPI",
    displayName: "SerpApi",
    capabilities: ["search"],
    needsKey: true,
    supportsRecency: false,
    legacyV1: true,
    status: "vaultUnavailable",
    hint: "",
    cooldownUntil: 0,
  },
  {
    id: "corefetch",
    displayName: "Core Fetch",
    capabilities: ["fetch"],
    needsKey: false,
    supportsRecency: false,
    legacyV1: false,
    status: "configured",
    hint: "",
    cooldownUntil: 0,
  },
];

const DEFAULT_OFFLINE_WEB_SEARCH_CONFIG: WebSearchConfigDTO = {
  revision: "0",
  mode: "quick",
  maxRounds: 6,
  searchChain: ["exa", "serper"],
  fetchChain: ["exa", "corefetch"],
  configured: false,
};

function nextOfflineRevision(expectedRevision: string): string {
  const trimmed = expectedRevision.trim();
  if (/^\d+$/.test(trimmed)) {
    return (BigInt(trimmed) + 1n).toString();
  }
  return "1";
}

function cloneOfflineWebSearchProvider(providerId: string): WebSearchProviderDTO {
  const matched = OFFLINE_WEB_SEARCH_PROVIDERS.find((p) => p.id === providerId);
  if (matched) {
    return { ...matched, capabilities: [...matched.capabilities] };
  }
  return {
    id: providerId,
    displayName: providerId,
    capabilities: ["search"],
    needsKey: true,
    supportsRecency: false,
    legacyV1: false,
    status: "vaultUnavailable",
    hint: "",
    cooldownUntil: 0,
  };
}

export const hostWebSearchAdapter: WebSearchBridgePort = {
  isAvailable: () => isMyGo(),
  getConfig: () =>
    isMyGo()
      ? WebSearchService.getConfig()
      : Promise.resolve({
          ...DEFAULT_OFFLINE_WEB_SEARCH_CONFIG,
          searchChain: [...DEFAULT_OFFLINE_WEB_SEARCH_CONFIG.searchChain],
          fetchChain: [...DEFAULT_OFFLINE_WEB_SEARCH_CONFIG.fetchChain],
        }),
  saveConfig: (req) =>
    isMyGo()
      ? WebSearchService.saveConfig(req)
      : Promise.resolve({
          revision: nextOfflineRevision(req.expectedRevision),
          mode: req.mode,
          maxRounds: req.maxRounds,
          searchChain: [...req.searchChain],
          fetchChain: [...req.fetchChain],
          configured: true,
        }),
  listProviders: () =>
    isMyGo()
      ? WebSearchService.listProviders()
      : Promise.resolve(
          OFFLINE_WEB_SEARCH_PROVIDERS.map((p) => ({
            ...p,
            capabilities: [...p.capabilities],
          })),
        ),
  promptKey: (providerId) =>
    isMyGo()
      ? WebSearchService.promptKey(providerId)
      : Promise.resolve({ cancelled: true, handleId: "", hint: "" }),
  saveKey: (providerId, handleId) =>
    isMyGo()
      ? WebSearchService.saveKey(providerId, handleId)
      : Promise.resolve(cloneOfflineWebSearchProvider(providerId)),
  clearKey: (providerId) =>
    isMyGo()
      ? WebSearchService.clearKey(providerId)
      : Promise.resolve(cloneOfflineWebSearchProvider(providerId)),
  testProvider: (providerId) =>
    isMyGo()
      ? WebSearchService.testProvider(providerId)
      : Promise.resolve({
          provider: providerId,
          reason: "unavailable",
          sourceCount: 0,
          elapsedMs: 0,
        }),
};

export const hostDesktopAdapter: DesktopBridgePort = {
  isAvailable: () => isMyGo(),
  getState: () => DesktopService.getState(),
  setSharingEnabled: (enabled) => DesktopService.setSharingEnabled(enabled),
  setPrivacyShield: (enabled) => DesktopService.setPrivacyShield(enabled),
  handleDeepLink: (rawURL) => DesktopService.handleDeepLink(rawURL),
  openExternalLink: (rawURL) =>
    isMyGo()
      ? DesktopService.openExternalLink(rawURL)
      : Promise.resolve({ status: "unavailable" }),
  sendTestNotification: (category, correlationUuid) =>
    DesktopService.sendTestNotification(category, correlationUuid),
  watch(onState, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<DesktopStateDTO>((state) => {
      if (!closed) {
        onState(state);
      }
    });
    void DesktopService.watch(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
};

export const hostPreferencesAdapter: PreferencesBridgePort = {
  isAvailable: () => isMyGo(),
  get: () => PreferencesService.get(),
  save: (preferences) => PreferencesService.save(preferences),
};

function createOfflineAdminSnapshot(): CPAAdminSnapshot {
  return {
    epoch: "0",
    seq: "0",
    readOnlyLock: true,
    lastLoadedAt: "",
    meta: {
      version: "",
      commit: "",
      buildDate: "",
      latestVersion: "",
      capabilities: {},
    },
    config: null,
    authFiles: [],
    providers: {},
    modelRoutes: {},
    apiKeys: null,
    apiKeyUsage: [],
    oauthRules: null,
    plugins: [],
    pluginStore: [],
    errorLogs: [],
    sectionErrors: {},
    recentOps: [],
  };
}

export const hostCPAAdminAdapter: CPAAdminBridgePort = {
  isAvailable: () => isMyGo(),
  getSnapshot: () =>
    isMyGo()
      ? CPAAdminService.getSnapshot()
      : Promise.resolve(createOfflineAdminSnapshot()),
  setReadOnlyLock: (locked) =>
    isMyGo()
      ? CPAAdminService.setReadOnlyLock(locked)
      : Promise.reject(new Error("host_runtime_unavailable")),
  refreshOverview: () =>
    isMyGo()
      ? CPAAdminService.refreshOverview()
      : Promise.reject(new Error("host_runtime_unavailable")),
  refreshSection: (section) =>
    isMyGo()
      ? CPAAdminService.refreshSection(section)
      : Promise.reject(new Error("host_runtime_unavailable")),
  loadAuthFileModels: (name) =>
    isMyGo()
      ? CPAAdminService.loadAuthFileModels(name)
      : Promise.reject(new Error("host_runtime_unavailable")),
  loadPluginConfig: (id) =>
    isMyGo()
      ? CPAAdminService.loadPluginConfig(id)
      : Promise.reject(new Error("host_runtime_unavailable")),
  loadLogs: (cursor, after, limit) =>
    isMyGo()
      ? CPAAdminService.loadLogs(cursor, after, limit)
      : Promise.reject(new Error("host_runtime_unavailable")),
  loadErrorLog: (name) =>
    isMyGo()
      ? CPAAdminService.loadErrorLog(name)
      : Promise.reject(new Error("host_runtime_unavailable")),
  loadRequestLog: (id) =>
    isMyGo()
      ? CPAAdminService.loadRequestLog(id)
      : Promise.reject(new Error("host_runtime_unavailable")),
  promptConfirm: (req) =>
    isMyGo()
      ? CPAAdminService.promptConfirm(req)
      : Promise.reject(new Error("host_runtime_unavailable")),
  promptAdminSecret: (target) =>
    isMyGo()
      ? CPAAdminService.promptAdminSecret(target)
      : Promise.reject(new Error("host_runtime_unavailable")),
  setAuthFileStatus: (name, authIndex, disabled) =>
    isMyGo()
      ? CPAAdminService.setAuthFileStatus(name, authIndex, disabled)
      : Promise.reject(new Error("host_runtime_unavailable")),
  patchAuthFileFields: (name, patch) =>
    isMyGo()
      ? CPAAdminService.patchAuthFileFields(name, patch)
      : Promise.reject(new Error("host_runtime_unavailable")),
  refreshAuthFile: (name, authIndex, all, confirmHandleID) =>
    isMyGo()
      ? CPAAdminService.refreshAuthFile(name, authIndex, all, confirmHandleID)
      : Promise.reject(new Error("host_runtime_unavailable")),
  resetQuota: (authIndex, pluginID, confirmHandleID) =>
    isMyGo()
      ? CPAAdminService.resetQuota(authIndex, pluginID, confirmHandleID)
      : Promise.reject(new Error("host_runtime_unavailable")),
  updateRuntimeSetting: (req) =>
    isMyGo()
      ? CPAAdminService.updateRuntimeSetting(req)
      : Promise.reject(new Error("host_runtime_unavailable")),
  patchProvider: (req) =>
    isMyGo()
      ? CPAAdminService.patchProvider(req)
      : Promise.reject(new Error("host_runtime_unavailable")),
  deleteProvider: (ref, confirmHandleID) =>
    isMyGo()
      ? CPAAdminService.deleteProvider(ref, confirmHandleID)
      : Promise.reject(new Error("host_runtime_unavailable")),
  addClientAPIKey: (secretHandleID, confirmHandleID) =>
    isMyGo()
      ? CPAAdminService.addClientAPIKey(secretHandleID, confirmHandleID)
      : Promise.reject(new Error("host_runtime_unavailable")),
  replaceClientAPIKey: (index, secretHandleID, confirmHandleID) =>
    isMyGo()
      ? CPAAdminService.replaceClientAPIKey(
          index,
          secretHandleID,
          confirmHandleID,
        )
      : Promise.reject(new Error("host_runtime_unavailable")),
  deleteClientAPIKey: (index, confirmHandleID) =>
    isMyGo()
      ? CPAAdminService.deleteClientAPIKey(index, confirmHandleID)
      : Promise.reject(new Error("host_runtime_unavailable")),
  clearLogs: (confirmHandleID) =>
    isMyGo()
      ? CPAAdminService.clearLogs(confirmHandleID)
      : Promise.reject(new Error("host_runtime_unavailable")),
  watch(onEvent, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<CPAAdminEvent>((event) => {
      if (!closed) {
        onEvent(event);
      }
    });
    void CPAAdminService.watch(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
};

export const hostWorkspaceBridgeClient: WorkspaceBridgeClient = {
  connection: hostConnectionAdapter,
  quota: hostQuotaAdapter,
  cap: hostCapAdapter,
  cpaAdmin: hostCPAAdminAdapter,
  chat: hostChatAdapter,
  webSearch: hostWebSearchAdapter,
  desktop: hostDesktopAdapter,
  preferences: hostPreferencesAdapter,
};

let activeWorkspaceBridgeClient: WorkspaceBridgeClient =
  hostWorkspaceBridgeClient;
let activeCapBridgeOverride: CAPBridgePort | null = null;
let activeCPAAdminBridgeOverride: CPAAdminBridgePort | null = null;
let activeChatBridgeOverride: ChatBridgePort | null = null;
let activeWebSearchBridgeOverride: WebSearchBridgePort | null = null;
let activeDesktopBridgeOverride: DesktopBridgePort | null = null;
let activePreferencesBridgeOverride: PreferencesBridgePort | null = null;

export function getWorkspaceBridgeClient(): WorkspaceBridgeClient {
  return activeWorkspaceBridgeClient;
}

export function setWorkspaceBridgeClient(
  client: WorkspaceBridgeClient,
): void {
  activeWorkspaceBridgeClient = client;
}

export function getCapBridgeClient(): CAPBridgePort {
  return (
    activeCapBridgeOverride ??
    activeWorkspaceBridgeClient.cap ??
    hostCapAdapter
  );
}

export function setCapBridgeClient(port: CAPBridgePort): void {
  activeCapBridgeOverride = port;
}

export function resetCapBridgeClient(): void {
  activeCapBridgeOverride = null;
}

export function getChatBridgeClient(): ChatBridgePort {
  return (
    activeChatBridgeOverride ??
    activeWorkspaceBridgeClient.chat ??
    hostChatAdapter
  );
}

export function setChatBridgeClient(port: ChatBridgePort): void {
  activeChatBridgeOverride = port;
}

export function resetChatBridgeClient(): void {
  activeChatBridgeOverride = null;
}

type WebSearchConfigObserver = (cfg: WebSearchConfigDTO) => void;
const webSearchConfigObservers = new Set<WebSearchConfigObserver>();

export function subscribeWebSearchConfig(
  observer: WebSearchConfigObserver,
): () => void {
  webSearchConfigObservers.add(observer);
  return () => {
    webSearchConfigObservers.delete(observer);
  };
}

function notifyWebSearchConfigObservers(cfg: WebSearchConfigDTO): void {
  for (const observer of webSearchConfigObservers) {
    observer(cfg);
  }
}

export function getWebSearchBridgeClient(): WebSearchBridgePort {
  const base =
    activeWebSearchBridgeOverride ??
    activeWorkspaceBridgeClient.webSearch ??
    hostWebSearchAdapter;
  return {
    isAvailable: () => base.isAvailable(),
    getConfig: async () => {
      const cfg = await base.getConfig();
      if (cfg && typeof cfg.mode === "string") {
        notifyWebSearchConfigObservers(cfg);
      }
      return cfg;
    },
    saveConfig: async (req) => {
      const saved = await base.saveConfig(req);
      if (saved && typeof saved.mode === "string") {
        notifyWebSearchConfigObservers(saved);
      }
      return saved;
    },
    listProviders: () => base.listProviders(),
    promptKey: (providerId) => base.promptKey(providerId),
    saveKey: (providerId, handleId) => base.saveKey(providerId, handleId),
    clearKey: (providerId) => base.clearKey(providerId),
    testProvider: (providerId) => base.testProvider(providerId),
  };
}

export function setWebSearchBridgeClient(port: WebSearchBridgePort): void {
  activeWebSearchBridgeOverride = port;
}

export function resetWebSearchBridgeClient(): void {
  activeWebSearchBridgeOverride = null;
}

export function getDesktopBridgeClient(): DesktopBridgePort {
  return (
    activeDesktopBridgeOverride ??
    activeWorkspaceBridgeClient.desktop ??
    hostDesktopAdapter
  );
}

export function setDesktopBridgeClient(port: DesktopBridgePort): void {
  activeDesktopBridgeOverride = port;
}

export function resetDesktopBridgeClient(): void {
  activeDesktopBridgeOverride = null;
}

export function getPreferencesBridgeClient(): PreferencesBridgePort {
  return (
    activePreferencesBridgeOverride ??
    activeWorkspaceBridgeClient.preferences ??
    hostPreferencesAdapter
  );
}

export function setPreferencesBridgeClient(port: PreferencesBridgePort): void {
  activePreferencesBridgeOverride = port;
}

export function resetPreferencesBridgeClient(): void {
  activePreferencesBridgeOverride = null;
}

export function getCPAAdminBridgeClient(): CPAAdminBridgePort {
  return (
    activeCPAAdminBridgeOverride ??
    activeWorkspaceBridgeClient.cpaAdmin ??
    hostCPAAdminAdapter
  );
}

export function setCPAAdminBridgeClient(port: CPAAdminBridgePort): void {
  activeCPAAdminBridgeOverride = port;
}

export function resetCPAAdminBridgeClient(): void {
  activeCPAAdminBridgeOverride = null;
}

/** Dynamic port delegate resolving active override / workspace client / host adapter. */
export const cpaAdminPort: CPAAdminBridgePort = {
  isAvailable: () => getCPAAdminBridgeClient().isAvailable(),
  getSnapshot: () => getCPAAdminBridgeClient().getSnapshot(),
  watch: (onEvent, onDone) => getCPAAdminBridgeClient().watch(onEvent, onDone),
  setReadOnlyLock: (locked) => getCPAAdminBridgeClient().setReadOnlyLock(locked),
  refreshOverview: () => getCPAAdminBridgeClient().refreshOverview(),
  refreshSection: (section) => getCPAAdminBridgeClient().refreshSection(section),
  loadAuthFileModels: (name) =>
    getCPAAdminBridgeClient().loadAuthFileModels(name),
  loadPluginConfig: (id) => getCPAAdminBridgeClient().loadPluginConfig(id),
  loadLogs: (cursor, after, limit) =>
    getCPAAdminBridgeClient().loadLogs(cursor, after, limit),
  loadErrorLog: (name) => getCPAAdminBridgeClient().loadErrorLog(name),
  loadRequestLog: (id) => getCPAAdminBridgeClient().loadRequestLog(id),
  promptConfirm: (req) => getCPAAdminBridgeClient().promptConfirm(req),
  promptAdminSecret: (target) =>
    getCPAAdminBridgeClient().promptAdminSecret(target),
  setAuthFileStatus: (name, authIndex, disabled) =>
    getCPAAdminBridgeClient().setAuthFileStatus(name, authIndex, disabled),
  patchAuthFileFields: (name, patch) =>
    getCPAAdminBridgeClient().patchAuthFileFields(name, patch),
  refreshAuthFile: (name, authIndex, all, confirmHandleID) =>
    getCPAAdminBridgeClient().refreshAuthFile(
      name,
      authIndex,
      all,
      confirmHandleID,
    ),
  resetQuota: (authIndex, pluginID, confirmHandleID) =>
    getCPAAdminBridgeClient().resetQuota(authIndex, pluginID, confirmHandleID),
  updateRuntimeSetting: (req) =>
    getCPAAdminBridgeClient().updateRuntimeSetting(req),
  patchProvider: (req) => getCPAAdminBridgeClient().patchProvider(req),
  deleteProvider: (ref, confirmHandleID) =>
    getCPAAdminBridgeClient().deleteProvider(ref, confirmHandleID),
  addClientAPIKey: (secretHandleID, confirmHandleID) =>
    getCPAAdminBridgeClient().addClientAPIKey(secretHandleID, confirmHandleID),
  replaceClientAPIKey: (index, secretHandleID, confirmHandleID) =>
    getCPAAdminBridgeClient().replaceClientAPIKey(
      index,
      secretHandleID,
      confirmHandleID,
    ),
  deleteClientAPIKey: (index, confirmHandleID) =>
    getCPAAdminBridgeClient().deleteClientAPIKey(index, confirmHandleID),
  clearLogs: (confirmHandleID) =>
    getCPAAdminBridgeClient().clearLogs(confirmHandleID),
};

export function resetWorkspaceBridgeClient(): void {
  activeWorkspaceBridgeClient = hostWorkspaceBridgeClient;
  activeCapBridgeOverride = null;
  activeCPAAdminBridgeOverride = null;
  activeChatBridgeOverride = null;
  activeWebSearchBridgeOverride = null;
  activeDesktopBridgeOverride = null;
  activePreferencesBridgeOverride = null;
}
