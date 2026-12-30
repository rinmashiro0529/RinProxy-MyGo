import { create } from "zustand";
import {
  type ChatEffort,
  getChatBridgeClient,
  getWebSearchBridgeClient,
  subscribeWebSearchConfig,
  UNCONNECTED_HOST_RUNTIME_LABEL,
} from "@/lib/bridge-client";
import { sanitizeConversationTitle } from "@/lib/title-sanitize";
import { resetChatDraftsForTest } from "@/stores/chat-draft-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { usePreviewStore } from "@/stores/preview-store";
import {
  createSnapshotWatermark,
  evaluateReplaceableSnapshot,
  type FrameDecisionReason,
  maxUInt64Raw,
  parseUInt64Exact,
  type SnapshotWatermarkState,
} from "@/stores/operation-guard";
import {
  createFrameBatcher,
  createSingleflightResyncCoordinator,
  createStreamWatermarkTable,
  DEFAULT_LOCAL_NODE_ID,
  defaultFrameBatcherClock,
  establishNodeSessionBaseline,
  evaluateStreamEnvelope,
  FRAME_COALESCE_WINDOW_MS,
  type FrameBatcher,
  type FrameBatcherClock,
  isValidStreamNodeId,
  type LiveSnapshotEvaluationResult,
  makeStreamPartitionKey,
  markStreamPartitionResyncRequired,
  seedStrictDeltaPartition,
  setStreamViewGeneration,
  type StreamWatermarkDecisionReason,
  type StreamWatermarkEnvelope,
  type StreamWatermarkTableState,
} from "@/stores/stream-watermark";
import type {
  ArenaLaneSpec,
  ChatAttempt,
  ChatConversation,
  ChatDeltaFrame,
  ChatEvent,
  ChatFolder,
  ChatLibrary,
  ChatMessage,
  ChatPerformance,
  ChatSummary,
  ChatToolStep,
  Command,
  Decision,
  ForkEligibility,
  ForkFromTraceRequest,
  ForkFromTraceResult,
  ForkMode,
  FrozenHistoricalTool,
  ImageHandle,
  InferenceState,
  KeyChoices,
  Live,
  LiveToolStep,
  Model,
  ReplyVersionsInfo,
  Source,
  StartArenaResult,
  TokenCounts,
} from "../bindings/system";

export type ChatWebSearchMode = "quick" | "agent";

function normalizeWebSearchMode(raw: string | null | undefined): ChatWebSearchMode {
  return raw === "agent" ? "agent" : "quick";
}

export const EMPTY_TOKEN_COUNTS: TokenCounts = {
  input: "0",
  output: "0",
  reasoning: "0",
  total: "0",
  cacheRead: "0",
  cacheWrite: "0",
};

export const INITIAL_INFERENCE_STATE: InferenceState = {
  epoch: "0",
  credentialRevision: "0",
  bound: false,
  options: [],
  models: [],
  modelId: "",
  effort: "automatic",
};

export const INITIAL_CHAT_LIBRARY: ChatLibrary = {
  globalRules: "",
  memoryEnabled: true,
  searchProvider: "",
  memories: [],
  skills: [],
};

export interface BuiltinSkillDescriptor {
  readonly command: string;
  readonly title: string;
  readonly template: string;
}

export const BUILTIN_DEFAULT_SKILLS: readonly BuiltinSkillDescriptor[] = [
  {
    command: "translate",
    title: "双语精准互译",
    template:
      "将以下内容翻译成中文；如果原文已是中文，则翻译成英文。只输出译文。",
  },
  {
    command: "summarize",
    title: "提炼核心要点",
    template: "用要点总结以下内容，保留关键数字与结论。",
  },
  {
    command: "polish",
    title: "润色文字表达",
    template: "润色以下文字，使表达更清晰自然，保持原意与语言。",
  },
  {
    command: "explain",
    title: "深入原理解析",
    template: "逐段解释以下代码的作用，并指出潜在问题。",
  },
] as const;

export const CHAT_EFFORT_OPTIONS: readonly {
  readonly value: ChatEffort;
  readonly label: string;
}[] = [
  { value: "automatic", label: "自动" },
  { value: "off", label: "关闭思考" },
  { value: "low", label: "低" },
  { value: "medium", label: "中" },
  { value: "high", label: "高" },
  { value: "xhigh", label: "超高" },
  { value: "max", label: "最高" },
] as const;

export const CHAT_SEARCH_PROVIDERS: readonly {
  readonly value: string;
  readonly label: string;
}[] = [
  { value: "", label: "未设置默认搜索源" },
  { value: "tavily", label: "Tavily" },
  { value: "brave", label: "Brave Search" },
  { value: "exa", label: "Exa" },
  { value: "serper", label: "Serper" },
  { value: "serpAPI", label: "SerpAPI" },
] as const;

export function normalizeSkillCommand(raw: string): string {
  return raw.trim().replace(/^\/+/, "").toLowerCase().replace(/\s+/g, "");
}

export function resolveSkillSuggestions(
  library: ChatLibrary,
): readonly { command: string; title: string }[] {
  const result: { command: string; title: string }[] = [];
  const seen = new Set<string>();
  const disabled = new Set<string>();

  for (const item of library.skills) {
    const cmd = normalizeSkillCommand(item.command);
    if (!cmd) {
      continue;
    }
    if (!item.enabled) {
      disabled.add(cmd);
      continue;
    }
    if (!seen.has(cmd)) {
      seen.add(cmd);
      result.push({
        command: cmd,
        title: item.name.trim() || cmd,
      });
    }
  }

  for (const builtin of BUILTIN_DEFAULT_SKILLS) {
    if (!seen.has(builtin.command) && !disabled.has(builtin.command)) {
      seen.add(builtin.command);
      result.push({
        command: builtin.command,
        title: builtin.title,
      });
    }
  }

  return result;
}

/**
 * Continuable predicate aligned strictly with `internal/core/chat/continuation.go`.
 */
export function isMessageContinuable(
  msg: ChatMessage | undefined,
  isTailMessage: boolean,
): boolean {
  if (!isTailMessage || !msg || msg.role !== "assistant") {
    return false;
  }
  if (msg.state === "stopped" || msg.state === "interrupted") {
    return true;
  }
  if (msg.state === "failed") {
    switch (msg.failure) {
      case "network":
      case "timeout":
      case "streamInterrupted":
      case "continuationAddedNothing":
        return true;
      case "unauthorized":
      case "forbidden":
      case "modelUnavailable":
      case "rateLimited":
      case "upstream":
        return msg.attempts.length > 1;
      default:
        return false;
    }
  }
  return false;
}

export const CHAT_ERROR_LABELS: Readonly<Record<string, string>> = {
  chatBusy: "这条对话正在生成回复，请等待完成，或先停止当前生成",
  invalidConfirmation: "操作确认已失效，操作前的状态刚有变化，请重新确认后再试",
  invalidChatInput: "输入内容或技能命令无效，请检查后重试",
  inferenceKeyRequired: "还没有选择对话调用密钥，请先完成绑定",
  inferenceKeyRejected: "对话调用密钥未被接受，请重新选择或更换密钥",
  inferenceVaultWriteFailed: "密钥保存失败，请检查系统安全存储后重试",
  inferenceUnsynced: "推理状态还没有同步完成，请刷新模型列表后重试",
  modelRequired: "还没有选择模型，请先刷新模型目录并选择一个模型",
  connectionChanged: "服务连接或凭据在操作期间发生变化，本次请求已停止，请重试",
  session_closed: "当前连接会话已关闭，请重新连接后再试",
  not_connected: "尚未连接个人 CPA 服务，请先完成连接",
  notConnected: "尚未连接个人 CPA 服务，请先完成连接",
  conflict: "对话内容刚在其他位置更新，已同步最新版本，请重试",
  version_conflict: "对话内容刚在其他位置更新，已同步最新版本，请重试",
  notFound: "目标对话不存在或已被删除",
  not_found: "目标对话不存在或已被删除",
  "chat record not found": "目标对话不存在或已被删除",
  committedCleanupPending: "内容已经保存，旧附件会在后台自动清理",
  continuationAddedNothing: "续写没有产生新的内容，本次未追加正文",
  chatUnavailable: "本地对话服务暂时不可用，请稍后重试",
  invalidSkillCommand: "技能命令格式无效，请检查命令后重试",
  duplicateSkillCommand: "存在重复的技能命令，请确保每个命令唯一",
  "only a terminal tail reply can switch versions": "只有最新回复可以切换版本",
  replyNotSelectable: "只有最新回复可以切换版本",
  "invalid chat record": "输入内容无效，请检查后重试",
  canceled: "操作已取消",
  cancelled: "操作已取消",
  userStop: "操作已取消",
  externalCancellation: "操作已取消",
  invalidBinding: "推理连接状态异常，请重新选择密钥或模型",
  superseded: "本次操作已被更新的请求取代",
  invalidCatalog: "模型目录信息异常，请刷新模型目录后重试",
  confirmationRequired: "本次操作需要先确认后才能继续",
  invalidRequest: "请求内容未被接受，请调整后重试",
  requestRejected: "请求内容未被接受，请调整后重试",
  providerError: "模型服务暂时异常，请稍后重试",
  upstream: "模型服务暂时异常，请稍后重试",
  invalidEventStream: "回复传输在完成前中断，已保留当前内容",
  streamInterrupted: "回复传输在完成前中断，已保留当前内容",
  redirectRefused: "模型服务返回了不支持的跳转，本次请求已停止",
  network: "网络连接中断，请检查网络后重试",
  timeout: "模型响应超时，请稍后重试",
  unauthorized: "对话调用密钥已失效或未被接受，请重新选择密钥",
  forkTraceUnavailable: "该记录未保留原始对话内容，仅支持新建空白对话并带入模型设置",
  forkModeForbidden: "该记录暂不支持这种分支方式",
  cleanUserTurnBoundaryRequired: "切换不同模型继续对话时，需要从上一条用户提问的位置创建分支",
  attachmentPathBlocked: "无法读取受保护系统目录中的文件",
  attachmentPoolExhausted: "待发送图片数量或大小已达上限，请先发送或移除部分图片",
  forbidden: "当前密钥没有访问这个模型或服务的权限，请更换密钥或检查账号权限",
  modelUnavailable: "当前模型暂时不可用，请刷新模型目录或更换模型",
  rateLimited: "当前账号触发了速率或额度限制，请稍后再试，或查看额度情况",
  endpointUnavailable: "当前模型服务入口不可用，请刷新模型目录或更换模型",
  responseTooLarge: "模型返回的内容过大，本次生成已停止",
  invalidResponse: "模型返回的内容无法识别，请稍后重试",
};

export function describeChatError(err: unknown): string {
  const raw =
    typeof err === "string"
      ? err.trim()
      : err instanceof Error
        ? err.message.trim()
        : "";
  if (!raw) {
    return "对话操作未完成，请稍后重试";
  }
  if (CHAT_ERROR_LABELS[raw]) {
    return CHAT_ERROR_LABELS[raw];
  }
  const normalized = raw.toLowerCase();
  for (const [key, label] of Object.entries(CHAT_ERROR_LABELS)) {
    if (normalized.includes(key.toLowerCase())) {
      return label;
    }
  }
  if (/\bHTTP\s?401\b/i.test(raw) || /\b401\b/.test(raw)) {
    return CHAT_ERROR_LABELS.unauthorized;
  }
  if (/\bHTTP\s?403\b/i.test(raw) || /\b403\b/.test(raw)) {
    return CHAT_ERROR_LABELS.forbidden;
  }
  if (/\bHTTP\s?404\b/i.test(raw) || /\b404\b/.test(raw)) {
    return CHAT_ERROR_LABELS.modelUnavailable;
  }
  if (/\bHTTP\s?429\b/i.test(raw) || /\b429\b/.test(raw)) {
    return CHAT_ERROR_LABELS.rateLimited;
  }
  if (/\bHTTP\s?5\d{2}\b/i.test(raw) || /\b5\d{2}\b/.test(raw)) {
    return CHAT_ERROR_LABELS.upstream;
  }
  return "对话操作未完成，请稍后重试；如果持续失败，请检查网络或服务设置";
}

export type ChatMessageFailureRecovery =
  | "none"
  | "auth"
  | "rateLimit"
  | "network"
  | "model"
  | "service"
  | "input"
  | "generic";

export function resolveMessageFailureRecovery(
  failure: string,
): ChatMessageFailureRecovery {
  switch (failure) {
    case "":
      return "none";
    case "unauthorized":
    case "forbidden":
    case "inferenceKeyRequired":
    case "inferenceKeyRejected":
    case "inferenceVaultWriteFailed":
    case "invalidBinding":
      return "auth";
    case "rateLimited":
      return "rateLimit";
    case "network":
    case "timeout":
    case "streamInterrupted":
    case "invalidEventStream":
    case "connectionChanged":
      return "network";
    case "modelRequired":
    case "modelUnavailable":
    case "endpointUnavailable":
    case "invalidCatalog":
      return "model";
    case "upstream":
    case "providerError":
    case "invalidResponse":
    case "responseTooLarge":
    case "redirectRefused":
    case "chatUnavailable":
      return "service";
    case "continuationAddedNothing":
    case "invalidChatInput":
    case "invalidConfirmation":
    case "confirmationRequired":
    case "invalidRequest":
    case "requestRejected":
    case "invalidSkillCommand":
    case "duplicateSkillCommand":
    case "replyNotSelectable":
    case "only a terminal tail reply can switch versions":
    case "invalid chat record":
      return "input";
    default:
      return "generic";
  }
}

export function describeMessageFailure(failure: string): string {
  switch (failure) {
    case "continuationAddedNothing":
      return "续写未产生新增内容：模型重复了已有结尾或没有输出新的内容，本次未追加正文";
    case "streamInterrupted":
    case "invalidEventStream":
      return "回复传输在完成前中断，已保留当前生成的内容";
    case "network":
      return "网络连接中断，请检查网络后重试或继续生成";
    case "timeout":
      return "模型响应超时，请稍后重试";
    case "unauthorized":
      return "对话调用密钥已失效或未被接受，请重新选择密钥";
    case "forbidden":
      return "当前密钥没有访问这个模型或服务的权限，请更换密钥或检查账号权限";
    case "modelUnavailable":
      return "当前模型暂时不可用，请刷新模型目录或更换模型";
    case "rateLimited":
      return "当前账号触发了速率或额度限制，请稍后再试，或查看额度情况";
    case "upstream":
    case "providerError":
      return "模型服务暂时异常，请稍后重试";
    case "requestRejected":
    case "invalidRequest":
      return "请求内容未被接受，请调整后重试";
    case "endpointUnavailable":
      return "当前模型服务入口不可用，请刷新模型目录或更换模型";
    case "responseTooLarge":
      return "模型返回的内容过大，本次生成已停止";
    case "invalidResponse":
      return "模型返回的内容无法识别，请稍后重试";
    case "redirectRefused":
      return "模型服务返回了不支持的跳转，本次请求已停止";
    case "connectionChanged":
      return "服务连接或凭据在生成期间发生变化，本次回复已中断";
    case "invalidBinding":
      return "推理连接状态异常，请重新选择密钥或模型";
    case "invalidCatalog":
      return "模型目录信息异常，请刷新模型目录后重试";
    case "confirmationRequired":
      return "本次操作需要先确认后才能继续";
    case "superseded":
      return "本次请求已被更新的操作取代";
    case "userStop":
    case "externalCancellation":
    case "canceled":
    case "cancelled":
      return "生成已停止";
    default:
      return failure ? "生成未完成，请稍后重试" : "生成未完成";
  }
}

function hasArtifactPreviewTarget(): boolean {
  const preview = usePreviewStore.getState();
  return preview.open || preview.conversationId !== null || preview.messageId !== null;
}

function closeOpenArtifactPreview(): void {
  if (!hasArtifactPreviewTarget()) {
    return;
  }
  void usePreviewStore.getState().closePreview();
}

function closeArtifactPreviewForDeletedConversation(conversationId: string): void {
  const preview = usePreviewStore.getState();
  if (!hasArtifactPreviewTarget()) {
    return;
  }
  if (preview.conversationId === conversationId || preview.conversationId === null) {
    void preview.closePreview();
  }
}

function closeArtifactPreviewIfVersionMissing(
  conversationId: string,
  messagesById: Record<string, ChatMessage>,
): void {
  const preview = usePreviewStore.getState();
  if (!hasArtifactPreviewTarget()) {
    return;
  }
  if (
    preview.conversationId !== conversationId ||
    !preview.messageId ||
    !messagesById[preview.messageId]
  ) {
    void preview.closePreview();
  }
}

function areTokenCountsEqual(a: TokenCounts, b: TokenCounts): boolean {
  return (
    a.input === b.input &&
    a.output === b.output &&
    a.reasoning === b.reasoning &&
    a.total === b.total &&
    a.cacheRead === b.cacheRead &&
    a.cacheWrite === b.cacheWrite
  );
}

function areSourcesEqual(a: Source[], b: Source[]): boolean {
  if (a.length !== b.length) {
    return false;
  }
  for (let i = 0; i < a.length; i += 1) {
    const left = a[i]!;
    const right = b[i]!;
    if (
      left.title !== right.title ||
      left.url !== right.url ||
      left.snippet !== right.snippet ||
      (left.id ?? 0) !== (right.id ?? 0) ||
      (left.provider ?? "") !== (right.provider ?? "") ||
      Boolean(left.fetched) !== Boolean(right.fetched) ||
      (left.published ?? "") !== (right.published ?? "")
    ) {
      return false;
    }
  }
  return true;
}

function areToolStepsEqual(
  a: ChatToolStep[] | undefined,
  b: ChatToolStep[] | undefined,
): boolean {
  const left = a ?? [];
  const right = b ?? [];
  if (left.length !== right.length) {
    return false;
  }
  for (let i = 0; i < left.length; i += 1) {
    const l = left[i]!;
    const r = right[i]!;
    if (
      l.id !== r.id ||
      l.kind !== r.kind ||
      l.hostOrQuerySummary !== r.hostOrQuerySummary ||
      l.provider !== r.provider ||
      l.status !== r.status ||
      l.reason !== r.reason ||
      l.sourceCount !== r.sourceCount ||
      l.chars !== r.chars ||
      l.elapsedMs !== r.elapsedMs ||
      (l.costMicros ?? null) !== (r.costMicros ?? null)
    ) {
      return false;
    }
  }
  return true;
}

function sameOptionalNumber(
  a: number | null | undefined,
  b: number | null | undefined,
): boolean {
  const left = a ?? null;
  const right = b ?? null;
  if (left === right) {
    return true;
  }
  return Number.isNaN(left) && Number.isNaN(right);
}

export function arePerformanceEqual(
  a?: ChatPerformance | null,
  b?: ChatPerformance | null,
): boolean {
  if (a === b) {
    return true;
  }
  return (
    sameOptionalNumber(a?.durationMs, b?.durationMs) &&
    sameOptionalNumber(a?.ttftMs, b?.ttftMs) &&
    sameOptionalNumber(a?.endToEndTps, b?.endToEndTps) &&
    sameOptionalNumber(a?.generationTps, b?.generationTps) &&
    sameOptionalNumber(a?.endToEndSamples, b?.endToEndSamples) &&
    sameOptionalNumber(a?.generationSamples, b?.generationSamples)
  );
}

function areAttemptsEqual(a: ChatAttempt[], b: ChatAttempt[]): boolean {
  if (a.length !== b.length) {
    return false;
  }
  for (let i = 0; i < a.length; i += 1) {
    const left = a[i]!;
    const right = b[i]!;
    if (
      left.id !== right.id ||
      left.model !== right.model ||
      left.protocol !== right.protocol ||
      left.requested !== right.requested ||
      left.applied !== right.applied ||
      left.omitted !== right.omitted ||
      left.state !== right.state ||
      left.failure !== right.failure ||
      left.status !== right.status ||
      left.skipped !== right.skipped ||
      !areTokenCountsEqual(left.usage, right.usage) ||
      !arePerformanceEqual(left.performance, right.performance)
    ) {
      return false;
    }
  }
  return true;
}

function areReplyVersionsEqual(
  a: ReplyVersionsInfo | undefined,
  b: ReplyVersionsInfo | undefined,
): boolean {
  if (a === b) {
    return true;
  }
  if (!a || !b) {
    return false;
  }
  if (
    a.current !== b.current ||
    a.total !== b.total ||
    a.selectable !== b.selectable ||
    a.ids.length !== b.ids.length
  ) {
    return false;
  }
  for (let i = 0; i < a.ids.length; i += 1) {
    if (a.ids[i] !== b.ids[i]) {
      return false;
    }
  }
  return true;
}

function areMessagesEqual(a: ChatMessage, b: ChatMessage): boolean {
  return (
    a.id === b.id &&
    a.seq === b.seq &&
    a.role === b.role &&
    a.state === b.state &&
    a.text === b.text &&
    a.expandedPrompt === b.expandedPrompt &&
    a.reasoning === b.reasoning &&
    a.failure === b.failure &&
    a.resolution === b.resolution &&
    a.replyTo === b.replyTo &&
    a.searchStatus === b.searchStatus &&
    a.searchQuery === b.searchQuery &&
    (a.searchNote ?? "") === (b.searchNote ?? "") &&
    (a.lastInputTokens ?? "") === (b.lastInputTokens ?? "") &&
    a.imageCount === b.imageCount &&
    a.modelId === b.modelId &&
    a.versionIndex === b.versionIndex &&
    a.omissions.Turns === b.omissions.Turns &&
    a.omissions.Messages === b.omissions.Messages &&
    a.omissions.Characters === b.omissions.Characters &&
    a.omissions.Images === b.omissions.Images &&
    areTokenCountsEqual(a.usage, b.usage) &&
    areSourcesEqual(a.sources, b.sources) &&
    areAttemptsEqual(a.attempts, b.attempts) &&
    areToolStepsEqual(a.toolSteps, b.toolSteps) &&
    areReplyVersionsEqual(a.versions, b.versions) &&
    arePerformanceEqual(a.performance, b.performance)
  );
}

export type ChatCommandMode = "send" | "edit" | "regenerate" | "continue";

export interface PendingChatConfirmation {
  readonly conversationId: string;
  readonly confirmationId: string;
  readonly mode: ChatCommandMode;
  readonly previousServer: string;
  readonly currentServer: string;
  readonly messages: number;
  readonly images: number;
  readonly truncate: number;
}

export interface ActiveGenerationReceipt {
  readonly epoch: string;
  readonly operationId: string;
}

export const MESSAGE_QUEUE_MAX = 5;

export interface QueuedMessage {
  readonly id: string;
  readonly text: string;
  readonly attachments: readonly ImageHandle[];
  readonly createdAt: number;
  readonly pinnedInQueue?: boolean;
}

export interface ActiveArenaLaneState {
  readonly lane: 0 | 1;
  readonly arenaGroupId: string;
  readonly conversationId: string;
  readonly version: string;
  readonly messageId: string;
  readonly operationId: string;
  readonly epoch: string;
  readonly nodeId: string;
  readonly modelId: string;
  readonly effort: string;
  readonly streamKey: string;
}

export interface ActiveArenaSession {
  readonly arenaGroupId: string;
  readonly prompt: string;
  readonly lanes: readonly [ActiveArenaLaneState, ActiveArenaLaneState];
}

export interface ForkNoticeRecord {
  readonly mode: ForkMode;
  readonly removedFeatures: readonly string[];
  readonly forkedAtCleanUserTurnBoundary: boolean;
  readonly frozenTools: readonly FrozenHistoricalTool[];
}

export interface ReplyVersionPreview {
  readonly versionId: string;
  readonly index: number;
  readonly message: ChatMessage;
}

export type ChatDeltaFrameKind =
  | "delta"
  | "completed"
  | "failed"
  | "stopped"
  | "resyncRequired";

export interface ChatDeltaFrameDTO {
  readonly envelope: StreamWatermarkEnvelope;
  readonly conversationId: string;
  readonly generationId: string;
  readonly messageId: string;
  readonly kind: ChatDeltaFrameKind;
  readonly textDelta?: string;
  readonly reasoningDelta?: string;
  readonly usage?: TokenCounts;
  readonly steps?: LiveToolStep[];
  readonly lastInputTokens?: string;
  readonly failure?: string;
  readonly capturedViewGeneration?: number;
}

export interface ChatLiveSnapshotDTO {
  readonly envelope: StreamWatermarkEnvelope;
  readonly snapshotHighWaterSeq: string;
  readonly conversationId: string;
  readonly generationId: string;
  readonly messageId: string;
  readonly state:
    | "streaming"
    | "completed"
    | "failed"
    | "stopped"
    | "interrupted";
  readonly text: string;
  readonly reasoning: string;
  readonly usage: TokenCounts;
  readonly steps?: LiveToolStep[];
  readonly lastInputTokens?: string;
  readonly failure?: string;
}

export type ChatLiveSnapshotFetcher = (
  nodeId: string,
  streamKey: string,
) => Promise<ChatLiveSnapshotDTO>;

export interface ChatNodeSlice {
  readonly nodeId: string;
  readonly inferenceState: InferenceState;
  readonly liveByConversationId: Readonly<Record<string, Live>>;
  readonly activeReceiptsByConv: Readonly<
    Record<string, ActiveGenerationReceipt>
  >;
  readonly messagesById: Readonly<Record<string, ChatMessage>>;
}

export function createInitialChatNodeSlice(nodeId: string): ChatNodeSlice {
  return {
    nodeId,
    inferenceState: { ...INITIAL_INFERENCE_STATE },
    liveByConversationId: {},
    activeReceiptsByConv: {},
    messagesById: {},
  };
}

export interface ChatStoreState {
  chatHostAvailable: boolean;
  chatHostBanner: string | null;
  chatInitialized: boolean;

  activeNodeId: string;
  viewGeneration: number;
  streamWatermarks: StreamWatermarkTableState;
  chatSlicesByNode: Readonly<Record<string, ChatNodeSlice>>;
  deltaBatchCommitCount: number;

  minAcceptedEpochRaw: string;
  lastSyncedConnectionEpoch: string;
  lastSyncedCredentialRevision: string;
  chatWatermark: SnapshotWatermarkState;

  summaries: ChatSummary[];
  folders: ChatFolder[];
  isMutatingFolder: boolean;
  searchQuery: string;
  matchedConversationIds: string[] | null;
  isSearchingConversations: boolean;

  activeConversationId: string | null;
  activeSummary: ChatSummary | null;
  /** Web search choice for the conversation created by the next send (no active conversation yet). */
  pendingNewWebSearch: boolean;
  /** Global web search execution mode ("quick" | "agent") synced from WebSearchService config. */
  webSearchMode: ChatWebSearchMode;
  /** System prompt for the conversation created from the empty state (no active conversation yet). */
  pendingNewSystemPrompt: string;
  /** System prompts keyed by conversation id (hydrated from `ChatConversation.systemPrompt`). */
  knownSystemPrompts: Record<string, string>;
  isUpdatingSettings: boolean;
  messageIds: string[];
  messagesById: Record<string, ChatMessage>;
  replyVersionPreviews: Record<string, ReplyVersionPreview>;
  isSelectingVersion: boolean;
  isLoadingConversation: boolean;

  liveByConversationId: Record<string, Live>;
  activeReceiptsByConv: Record<string, ActiveGenerationReceipt>;
  messageQueueByConv: Record<string, QueuedMessage[]>;
  pausedQueueByConv: Record<string, boolean>;

  inferenceState: InferenceState;
  isDiscoveringKeys: boolean;
  isSelectingKey: boolean;
  isRefreshingModels: boolean;
  isSelectingModel: boolean;

  library: ChatLibrary;
  libraryLoaded: boolean;
  isSavingLibrary: boolean;

  arenaModeEnabled: boolean;
  arenaLaneSpecs: readonly [ArenaLaneSpec, ArenaLaneSpec];
  activeArenaSession: ActiveArenaSession | null;
  isStartingArena: boolean;
  forkNoticesByConv: Readonly<Record<string, ForkNoticeRecord>>;
  isForkingTrace: boolean;

  pendingConfirmation: PendingChatConfirmation | null;
  isConfirmingDecision: boolean;
  isSubmittingCommand: boolean;
  chatActionError: string | null;
  chatInfoNotice: string | null;

  startChatSync: () => () => void;
  setActiveChatNode: (nodeId: string, nextViewGeneration?: number) => number;
  syncNodeChatBarrier: (
    nodeId: string,
    params: {
      readonly nodeEpoch: string;
      readonly credentialRevision: string;
      readonly connectionState?: string;
    },
  ) => void;
  seedChatStreamBaseline: (envelope: StreamWatermarkEnvelope) => void;
  subscribeChatDeltaStream: (
    streamKey: string,
    options?: {
      readonly nodeId?: string;
      readonly initialWatermark?: StreamWatermarkEnvelope;
    },
  ) => () => void;
  ingestChatDeltaFrame: (
    frame: ChatDeltaFrameDTO,
  ) => StreamWatermarkDecisionReason;
  flushChatDeltaBatch: () => boolean;
  resyncChatStream: (
    nodeId: string,
    streamKey: string,
  ) => Promise<LiveSnapshotEvaluationResult | null>;
  onChatStreamChannelDrop: (
    nodeId: string,
    streamKey: string,
  ) => Promise<LiveSnapshotEvaluationResult | null>;
  configureChatLiveSnapshotFetcher: (
    fetcher: ChatLiveSnapshotFetcher | null,
  ) => void;
  configureChatDeltaBatcherClock: (clock: FrameBatcherClock | null) => void;
  syncConnectionState: (
    epochRaw: string,
    credentialRevision: string,
    connectionState: string,
  ) => void;
  ingestChatEvent: (event: ChatEvent) => FrameDecisionReason;
  resyncChatWorkspace: () => Promise<void>;

  clearChatNotice: () => void;

  loadSummaries: () => Promise<ChatSummary[]>;
  loadFolders: () => Promise<ChatFolder[]>;
  selectConversation: (conversationId: string) => Promise<void>;
  createConversation: (
    webSearch: boolean,
    systemPrompt: string,
  ) => Promise<ChatSummary | null>;
  renameConversation: (
    conversationId: string,
    version: string,
    title: string,
  ) => Promise<boolean>;
  deleteConversation: (
    conversationId: string,
    version: string,
  ) => Promise<boolean>;
  setPinned: (
    conversationId: string,
    version: string,
    pinned: boolean,
  ) => Promise<boolean>;
  createFolder: (name: string) => Promise<ChatFolder | null>;
  renameFolder: (id: string, name: string) => Promise<boolean>;
  deleteFolder: (id: string) => Promise<boolean>;
  moveToFolder: (
    conversationId: string,
    version: string,
    folderId: string,
  ) => Promise<boolean>;
  updateConversationSettings: (
    systemPrompt: string,
    webSearch: boolean,
  ) => Promise<boolean>;
  setWebSearch: (enabled: boolean) => Promise<boolean>;
  selectReplyVersion: (versionId: string) => Promise<boolean>;
  previewReplyVersion: (
    messageId: string,
    versionId: string,
    index: number,
  ) => Promise<boolean>;
  clearReplyVersionPreview: (messageId?: string) => void;
  setPendingNewWebSearch: (webSearch: boolean) => void;
  setWebSearchMode: (mode: ChatWebSearchMode) => void;
  refreshWebSearchMode: () => Promise<ChatWebSearchMode>;
  setPendingNewSystemPrompt: (systemPrompt: string) => void;
  /** Leaves the active conversation for an unsaved draft; Core creates it on the first send. */
  startNewConversationDraft: () => void;
  searchConversations: (query: string) => Promise<void>;
  queryConversationIdsOnly: (query: string) => Promise<string[]>;

  refreshInferenceState: () => Promise<InferenceState | null>;
  discoverInferenceKeys: () => Promise<KeyChoices | null>;
  selectInferenceKey: (optionId: string) => Promise<boolean>;
  refreshModels: () => Promise<Model[] | null>;
  selectModel: (modelId: string, effort: ChatEffort) => Promise<boolean>;

  sendMessage: (text: string, attachments?: readonly string[]) => Promise<Decision | null>;
  editAndResendMessage: (
    messageId: string,
    text: string,
    attachments?: readonly string[],
  ) => Promise<Decision | null>;
  regenerateMessage: (assistantMessageId: string) => Promise<Decision | null>;
  continueMessage: (assistantMessageId: string) => Promise<Decision | null>;
  enqueueMessage: (
    conversationId: string,
    text: string,
    attachments?: readonly ImageHandle[],
  ) => boolean;
  removeQueuedMessage: (
    conversationId: string,
    itemId: string,
    options?: { readonly keepAttachmentLease?: boolean },
  ) => void;
  clearMessageQueue: (conversationId: string) => void;
  pauseMessageQueue: (conversationId: string) => void;
  resumeMessageQueue: (conversationId: string) => Promise<void>;
  confirmPendingDecision: () => Promise<Decision | null>;
  cancelPendingDecision: () => void;
  stopActiveGeneration: (conversationId?: string) => Promise<void>;

  setArenaModeEnabled: (
    enabled: boolean,
    preferredSecondModelId?: string,
  ) => void;
  setArenaLaneSpec: (lane: 0 | 1, patch: Partial<ArenaLaneSpec>) => void;
  startArenaSession: (
    prompt: string,
    attachments?: readonly string[],
    draftScope?: string,
  ) => Promise<StartArenaResult | null>;
  stopArenaLane: (lane: 0 | 1) => Promise<void>;
  exitArenaSession: (focusConversationId?: string) => Promise<void>;
  inspectForkEligibility: (
    traceId: string,
    sourceNodeId: string,
  ) => Promise<ForkEligibility | null>;
  forkFromTrace: (
    req: ForkFromTraceRequest,
  ) => Promise<ForkFromTraceResult | null>;

  loadLibrary: () => Promise<ChatLibrary | null>;
  saveLibrary: (nextLibrary: ChatLibrary) => Promise<boolean>;

  resetChatForTest: () => void;
}

let activeChatSyncSessionId = 0;
let activeChatSubscriberCount = 0;
let activeChatStopWatch: (() => void) | null = null;
let activeChatReconnectTimer: ReturnType<typeof setTimeout> | null = null;
let queuedMessageCounter = 0;
const drainingQueueConvIds = new Set<string>();
const activeDeltaStreamStops = new Map<string, () => void>();
let pendingConfirmationAttachmentIds: string[] = [];

function clearActiveChatReconnectTimer(): void {
  if (activeChatReconnectTimer !== null) {
    globalThis.clearTimeout(activeChatReconnectTimer);
    activeChatReconnectTimer = null;
  }
}

function formatChatStreamKey(conversationId: string, operationId: string): string {
  return `chat:${conversationId}:${operationId}`;
}

function resolveDefaultArenaNodeId(): string {
  const nav = useNavigationStore.getState();
  return nav.topologyMode === "single_remote" && nav.selectedRemoteNodeId
    ? nav.selectedRemoteNodeId
    : "";
}

const DIRTY_SUMMARY_TITLE_HINT_RE =
  /[\r\n#`>]|(?:\*\*|__)|^\s*(?:[-*+]|\d+\.)\s|(?:^|\s)(?:[-*_]\s*){3,}|^\s*["'“”‘’].*["'“”‘’]\s*$|^\s*(?:对话标题|标题概括|概括标题|会话标题|生成标题|推荐标题|标题|概括|chat\s*title|conversation\s*title|title)\s*[:：]/i;

function normalizeSummaryTitle(summary: ChatSummary): ChatSummary {
  const raw = summary.title ?? "";
  if (!raw || !DIRTY_SUMMARY_TITLE_HINT_RE.test(raw)) {
    return summary;
  }
  const cleaned = sanitizeConversationTitle(raw);
  if (cleaned === raw) {
    return summary;
  }
  return { ...summary, title: cleaned };
}

function normalizeSummaryList(
  list: ChatSummary[] | null | undefined,
): ChatSummary[] {
  if (!list || list.length === 0) {
    return [];
  }
  let mutated = false;
  const out = list.map((item) => {
    const next = normalizeSummaryTitle(item);
    if (next !== item) {
      mutated = true;
    }
    return next;
  });
  return mutated ? out : list;
}

function pinAttachmentLeasesBestEffort(
  ids: readonly string[],
  pinned: boolean,
  releaseAfterUnpin = false,
): void {
  if (ids.length === 0) {
    return;
  }
  const port = getChatBridgeClient();
  if (!port.isAvailable()) {
    return;
  }
  const payload = [...ids];
  const pinTask =
    typeof port.pinQueuedAttachments === "function"
      ? port.pinQueuedAttachments(payload, pinned).catch(() => {})
      : Promise.resolve();
  if (!pinned && releaseAfterUnpin && typeof port.releaseAttachments === "function") {
    const releaseFn = port.releaseAttachments.bind(port);
    void pinTask.finally(() => {
      void releaseFn(payload).catch(() => {});
    });
  }
}

function mapWireDeltaFrameKind(wire: ChatDeltaFrame): ChatDeltaFrameKind {
  if (wire.resyncRequired || wire.kind === "resyncRequired") {
    return "resyncRequired";
  }
  if (
    wire.kind === "completed" ||
    wire.kind === "failed" ||
    wire.kind === "stopped"
  ) {
    return wire.kind;
  }
  if (wire.kind === "terminal" || wire.state) {
    if (wire.state === "failed") {
      return "failed";
    }
    if (wire.state === "stopped" || wire.state === "interrupted") {
      return "stopped";
    }
    if (wire.kind === "terminal" || wire.state === "completed") {
      return "completed";
    }
  }
  return "delta";
}

function isImageHandleExpired(handle: Pick<ImageHandle, "expiresAt">): boolean {
  if (!handle.expiresAt) {
    return false;
  }
  const ts = Date.parse(handle.expiresAt);
  return Number.isFinite(ts) && ts <= Date.now();
}

function resolveConversationTerminalState(conv: ChatConversation): string {
  const tail = conv.messages[conv.messages.length - 1];
  if (tail && tail.role === "assistant") {
    return tail.state;
  }
  return conv.summary.lastState;
}

function projectLiveToolStep(step: LiveToolStep): ChatToolStep {
  return {
    id: step.id,
    kind: step.kind,
    hostOrQuerySummary: step.hostOrQuerySummary,
    provider: step.provider,
    status: step.status,
    reason: step.reason,
    sourceCount: step.sourceCount,
    chars: step.chars,
    elapsedMs: step.elapsedMs,
    costMicros: step.costMicros ?? null,
  };
}

function overlayLiveOntoMessage(msg: ChatMessage, live: Live | undefined): ChatMessage {
  if (!live || live.messageId !== msg.id) {
    return msg;
  }
  const projectedSteps = Array.isArray(live.steps)
    ? live.steps.map(projectLiveToolStep)
    : msg.toolSteps;
  const projectedLastInput =
    live.lastInputTokens !== undefined && live.lastInputTokens !== ""
      ? live.lastInputTokens
      : msg.lastInputTokens;
  return {
    ...msg,
    state: "streaming",
    text: live.text,
    reasoning: live.reasoning,
    usage: { ...live.usage },
    performance: undefined,
    ...(projectedSteps !== undefined ? { toolSteps: projectedSteps } : {}),
    ...(projectedLastInput !== undefined ? { lastInputTokens: projectedLastInput } : {}),
  };
}

function mergeConversationProjection(
  prevIds: string[],
  prevById: Record<string, ChatMessage>,
  conv: ChatConversation,
  live: Live | undefined,
): {
  summary: ChatSummary;
  messageIds: string[];
  messagesById: Record<string, ChatMessage>;
} {
  const incomingIds: string[] = [];
  const nextById: Record<string, ChatMessage> = {};
  let anyChanged = false;

  for (const rawMsg of conv.messages) {
    const projected = overlayLiveOntoMessage(rawMsg, live);
    incomingIds.push(projected.id);
    const existing = prevById[projected.id];
    if (existing && areMessagesEqual(existing, projected)) {
      nextById[projected.id] = existing;
    } else {
      nextById[projected.id] = projected;
      anyChanged = true;
    }
  }

  const sameOrder =
    prevIds.length === incomingIds.length &&
    prevIds.every((id, index) => id === incomingIds[index]);

  const normalizedSummary = normalizeSummaryTitle(conv.summary);
  const prevVersionBig = parseUInt64Exact(normalizedSummary.version) ?? 0n;
  const liveVersionBig = live ? (parseUInt64Exact(live.version) ?? 0n) : 0n;
  const mergedSummary: ChatSummary =
    live && liveVersionBig > prevVersionBig
      ? { ...normalizedSummary, version: live.version, lastState: "streaming" }
      : normalizedSummary;

  return {
    summary: mergedSummary,
    messageIds: sameOrder ? prevIds : incomingIds,
    messagesById: !anyChanged && sameOrder ? prevById : nextById,
  };
}

function cloneLibrary(lib: ChatLibrary): ChatLibrary {
  return {
    globalRules: lib.globalRules,
    memoryEnabled: lib.memoryEnabled,
    searchProvider: lib.searchProvider,
    memories: (lib.memories ?? []).map((m) => ({ ...m })),
    skills: (lib.skills ?? []).map((s) => ({ ...s })),
  };
}

export const useChatStore = create<ChatStoreState>((set, get) => {
  let inferenceAction = 0;
  const idleInference = { isDiscoveringKeys: false, isSelectingKey: false, isRefreshingModels: false, isSelectingModel: false };
  const acceptInference = (next: InferenceState) => {
    const { inferenceState: prev, minAcceptedEpochRaw } = get();
    const epoch = parseUInt64Exact(next.epoch);
    const revision = parseUInt64Exact(next.credentialRevision);
    const version = parseUInt64Exact(next.stateVersion ?? "0");
    if (revision === null || version === null) return false;
    if (epoch === null || epoch < BigInt(minAcceptedEpochRaw) || epoch < BigInt(prev.epoch)) return false;
    if (next.epoch !== prev.epoch) return true;
    return revision >= BigInt(prev.credentialRevision) && version >= BigInt(prev.stateVersion ?? "0");
  };
  const readInference = async (action: number) => {
    const previous = get().inferenceState;
    let inf: InferenceState;
    try {
      inf = await getChatBridgeClient().getInferenceState();
    } catch {
      if (action !== inferenceAction || get().inferenceState !== previous) return null;
      set({ inferenceState: { ...previous, status: "unsynced", bound: false, modelId: "", models: [], options: [] } });
      throw new Error("inferenceUnsynced");
    }
    if (action !== inferenceAction || !acceptInference(inf)) return null;
    set((s) => ({
      inferenceState: inf, minAcceptedEpochRaw: maxUInt64Raw(s.minAcceptedEpochRaw, inf.epoch),
      ...(s.inferenceState.status === "unsynced" ? { chatActionError: null } : {}),
    }));
    return inf;
  };
  const applyDecisionResult = async (
    conversationId: string,
    mode: ChatCommandMode,
    decision: Decision,
    submittedAttachments?: readonly string[],
  ): Promise<Decision> => {
    const port = getChatBridgeClient();
    set((s) => ({
      minAcceptedEpochRaw: maxUInt64Raw(s.minAcceptedEpochRaw, decision.epoch),
    }));

    if (decision.confirmationId && !decision.operationId) {
      if (submittedAttachments && submittedAttachments.length > 0) {
        pendingConfirmationAttachmentIds = [...submittedAttachments];
        pinAttachmentLeasesBestEffort(pendingConfirmationAttachmentIds, true);
      } else {
        pendingConfirmationAttachmentIds = [];
      }
      set((s) => {
        const hasQueued = (s.messageQueueByConv[conversationId]?.length ?? 0) > 0;
        return {
          pendingConfirmation: {
            conversationId,
            confirmationId: decision.confirmationId,
            mode,
            previousServer: decision.previousServer,
            currentServer: decision.currentServer,
            messages: decision.messages,
            images: decision.images,
            truncate: decision.truncate,
          },
          pausedQueueByConv: hasQueued
            ? { ...s.pausedQueueByConv, [conversationId]: true }
            : s.pausedQueueByConv,
          isSubmittingCommand: false,
          isConfirmingDecision: false,
          chatActionError: null,
        };
      });
      return decision;
    }

    if (decision.operationId) {
      pendingConfirmationAttachmentIds = [];
      set((s) => ({
        pendingConfirmation: null,
        isSubmittingCommand: false,
        isConfirmingDecision: false,
        chatActionError: null,
        activeReceiptsByConv: {
          ...s.activeReceiptsByConv,
          [conversationId]: {
            epoch: decision.epoch,
            operationId: decision.operationId,
          },
        },
      }));

      if (port.isAvailable()) {
        if (typeof port.watchDelta === "function") {
          const streamKey = formatChatStreamKey(
            conversationId,
            decision.operationId,
          );
          if (!activeDeltaStreamStops.has(streamKey)) {
            get().subscribeChatDeltaStream(streamKey, {
              nodeId: get().activeNodeId || DEFAULT_LOCAL_NODE_ID,
            });
          }
        }
        const [summariesRes, convRes] = await Promise.allSettled([
          port.listSummaries(),
          port.readConversation(conversationId),
        ]);
        const currentState = get();
        const updates: Partial<ChatStoreState> = {};
        if (summariesRes.status === "fulfilled") {
          updates.summaries = normalizeSummaryList(summariesRes.value);
        }
        if (
          convRes.status === "fulfilled" &&
          currentState.activeConversationId === conversationId
        ) {
          const live = currentState.liveByConversationId[conversationId];
          const merged = mergeConversationProjection(
            currentState.messageIds,
            currentState.messagesById,
            convRes.value,
            live,
          );
          updates.activeSummary = merged.summary;
          updates.messageIds = merged.messageIds;
          updates.messagesById = merged.messagesById;
          updates.knownSystemPrompts = {
            ...currentState.knownSystemPrompts,
            [conversationId]: convRes.value.systemPrompt ?? "",
          };
          updates.replyVersionPreviews = {};
        }
        if (Object.keys(updates).length > 0) {
          set(updates);
        }
      }
      return decision;
    }

    set({
      isSubmittingCommand: false,
      isConfirmingDecision: false,
    });
    return decision;
  };

  const executeCommand = async (
    mode: ChatCommandMode,
    messageId: string,
    text: string,
    attachments?: readonly string[],
  ): Promise<Decision | null> => {
    const port = getChatBridgeClient();
    if (!port.isAvailable()) {
      set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return null;
    }

    let summary = get().activeSummary;
    if (!summary && mode === "send") {
      summary = await get().createConversation(get().pendingNewWebSearch, "");
    }
    if (!summary) {
      set({ chatActionError: "请先选择或新建一个对话" });
      return null;
    }

    const conversationId = summary.id;
    const cmd: Command = {
      scope: {
        conversationId,
        version: summary.version,
      },
      messageId,
      text,
      ...(attachments && attachments.length > 0 ? { attachments: [...attachments] } : {}),
    };

    set({
      isSubmittingCommand: true,
      chatActionError: null,
      chatInfoNotice: null,
    });

    try {
      let decision: Decision;
      switch (mode) {
        case "send":
          decision = await port.send(cmd);
          break;
        case "edit":
          decision = await port.editAndResend(cmd);
          break;
        case "regenerate":
          decision = await port.regenerate(cmd);
          break;
        case "continue":
          decision = await port.continue(cmd);
          break;
      }
      return await applyDecisionResult(
        conversationId,
        mode,
        decision,
        attachments,
      );
    } catch (err) {
      const errMsg = describeChatError(err);
      set({
        isSubmittingCommand: false,
        chatActionError: errMsg,
      });
      // On version conflict, refresh conversation + summaries passively (zero resend!)
      const raw = err instanceof Error ? err.message : String(err ?? "");
      if (raw.includes("conflict")) {
        void get().resyncChatWorkspace();
      }
      return null;
    }
  };

  /**
   * Race-safe dequeue + send for a single conversation's in-memory message queue (CHAT-20).
   * Always waits for a fresh conversation version before calling `send`; if an in-flight
   * `titleJob` bumps version concurrently (`conflict`), re-reads once and retries cleanly.
   */
  const drainNextQueuedMessage = async (
    conversationId: string,
    knownFreshVersion?: string,
  ): Promise<void> => {
    const port = getChatBridgeClient();
    if (!port.isAvailable() || !conversationId) {
      return;
    }
    if (drainingQueueConvIds.has(conversationId)) {
      return;
    }

    const before = get();
    const queue = before.messageQueueByConv[conversationId];
    if (!queue || queue.length === 0) {
      return;
    }
    if (
      before.pausedQueueByConv[conversationId] ||
      before.pendingConfirmation ||
      before.liveByConversationId[conversationId] ||
      before.activeReceiptsByConv[conversationId]?.operationId
    ) {
      return;
    }

    const nextItem = queue[0]!;
    if (
      !nextItem.pinnedInQueue &&
      nextItem.attachments.some((h) => isImageHandleExpired(h))
    ) {
      set((s) => ({
        pausedQueueByConv: { ...s.pausedQueueByConv, [conversationId]: true },
        chatActionError: "待发送消息中的图片附件已过期，请移除后重新添加",
      }));
      return;
    }

    drainingQueueConvIds.add(conversationId);
    try {
      let freshVersion = knownFreshVersion;
      if (!freshVersion) {
        const freshConv = await port.readConversation(conversationId);
        if (freshConv.summary.lastState === "streaming") {
          return;
        }
        freshVersion = freshConv.summary.version;
        const latest = get();
        if (latest.activeConversationId === conversationId) {
          const merged = mergeConversationProjection(
            latest.messageIds,
            latest.messagesById,
            freshConv,
            latest.liveByConversationId[conversationId],
          );
          set({
            activeSummary: merged.summary,
            messageIds: merged.messageIds,
            messagesById: merged.messagesById,
          });
        }
      }

      // Re-check guards after async readConversation.
      const recheck = get();
      const currentQueue = recheck.messageQueueByConv[conversationId];
      if (
        !currentQueue ||
        currentQueue[0]?.id !== nextItem.id ||
        recheck.pausedQueueByConv[conversationId] ||
        recheck.pendingConfirmation ||
        recheck.liveByConversationId[conversationId] ||
        recheck.activeReceiptsByConv[conversationId]?.operationId
      ) {
        return;
      }

      // Remove head item optimistically while sending; restore if send fails.
      set((s) => {
        const remaining = (s.messageQueueByConv[conversationId] ?? []).filter(
          (item) => item.id !== nextItem.id,
        );
        const nextQueues = { ...s.messageQueueByConv };
        if (remaining.length > 0) {
          nextQueues[conversationId] = remaining;
        } else {
          delete nextQueues[conversationId];
        }
        return {
          messageQueueByConv: nextQueues,
          isSubmittingCommand: true,
          chatActionError: null,
          chatInfoNotice: null,
        };
      });

      const sendWithVersion = (version: string): Promise<Decision> => {
        const attachmentIds = nextItem.attachments.map((h) => h.handleId);
        const cmd: Command = {
          scope: { conversationId, version },
          messageId: "",
          text: nextItem.text,
          ...(attachmentIds.length > 0 ? { attachments: attachmentIds } : {}),
        };
        return port.send(cmd);
      };

      let decision: Decision;
      try {
        decision = await sendWithVersion(freshVersion);
      } catch (err) {
        const raw = err instanceof Error ? err.message : String(err ?? "");
        if (!raw.includes("conflict")) {
          throw err;
        }
        // Single optimistic-lock retry after a concurrent background titleJob bump.
        const syncedConv = await port.readConversation(conversationId);
        if (syncedConv.summary.lastState === "streaming") {
          throw err;
        }
        decision = await sendWithVersion(syncedConv.summary.version);
      }

      await applyDecisionResult(
        conversationId,
        "send",
        decision,
        nextItem.attachments.map((h) => h.handleId),
      );
    } catch (err) {
      // Restore item at the front of the queue and pause so nothing is silently lost.
      set((s) => {
        const existing = s.messageQueueByConv[conversationId] ?? [];
        const restored = existing.some((item) => item.id === nextItem.id)
          ? existing
          : [nextItem, ...existing];
        return {
          messageQueueByConv: {
            ...s.messageQueueByConv,
            [conversationId]: restored,
          },
          pausedQueueByConv: {
            ...s.pausedQueueByConv,
            [conversationId]: true,
          },
          isSubmittingCommand: false,
          chatActionError: describeChatError(err),
        };
      });
    } finally {
      drainingQueueConvIds.delete(conversationId);
    }
  };

  interface PendingStreamDeltaAccumulator {
    nodeId: string;
    streamKey: string;
    conversationId: string;
    generationId: string;
    messageId: string;
    epochRaw: string;
    textChunks: string[];
    reasoningChunks: string[];
    latestUsage: TokenCounts | undefined;
    latestSteps: LiveToolStep[] | undefined;
    latestLastInputTokens: string | undefined;
    terminalState: "completed" | "failed" | "stopped" | null;
    failure: string | undefined;
  }

  let workingWatermarks: StreamWatermarkTableState = createStreamWatermarkTable(
    useNavigationStore.getState().viewGeneration,
  );
  let customLiveSnapshotFetcher: ChatLiveSnapshotFetcher | null = null;

  const createSynthesizedStreamingMessage = (
    messageId: string,
  ): ChatMessage => ({
    id: messageId,
    seq: "1",
    role: "assistant",
    state: "streaming",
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
    createdAt: "",
    updatedAt: "",
    versionIndex: 1,
  });

  const flushCoalescedDeltaMap = (
    batchMap: Map<string, PendingStreamDeltaAccumulator>,
  ): void => {
    if (batchMap.size === 0) {
      return;
    }
    set((s) => {
      let nextSlices = { ...s.chatSlicesByNode };
      let nextActiveMessagesById = s.messagesById;
      let nextActiveMessageIds = s.messageIds;
      let nextActiveLive = s.liveByConversationId;
      let nextActiveReceipts = s.activeReceiptsByConv;
      let activeMessagesMutated = false;
      let activeLiveMutated = false;
      let activeReceiptsMutated = false;

      for (const acc of batchMap.values()) {
        const nodeSlice =
          nextSlices[acc.nodeId] ?? createInitialChatNodeSlice(acc.nodeId);
        const isActiveNode = acc.nodeId === s.activeNodeId;
        const isForegroundConversation = Boolean(
          acc.conversationId &&
            (s.activeConversationId === acc.conversationId ||
              Boolean(s.activeReceiptsByConv[acc.conversationId]) ||
              Boolean(
                s.activeArenaSession?.lanes.some(
                  (lane) => lane.conversationId === acc.conversationId,
                ),
              )),
        );
        const shouldProjectToForeground =
          isActiveNode || isForegroundConversation;
        const baseMsg =
          nodeSlice.messagesById[acc.messageId] ??
          (shouldProjectToForeground
            ? nextActiveMessagesById[acc.messageId]
            : undefined) ??
          createSynthesizedStreamingMessage(acc.messageId);

        const appendedText =
          acc.textChunks.length > 0 ? acc.textChunks.join("") : "";
        const appendedReasoning =
          acc.reasoningChunks.length > 0 ? acc.reasoningChunks.join("") : "";
        const nextText = baseMsg.text + appendedText;
        const nextReasoning = baseMsg.reasoning + appendedReasoning;
        const nextUsage = acc.latestUsage
          ? { ...acc.latestUsage }
          : baseMsg.usage;
        const nextToolSteps =
          acc.latestSteps !== undefined
            ? acc.latestSteps.map(projectLiveToolStep)
            : baseMsg.toolSteps;
        const nextLastInput =
          acc.latestLastInputTokens !== undefined &&
          acc.latestLastInputTokens !== ""
            ? acc.latestLastInputTokens
            : baseMsg.lastInputTokens;
        const nextState = acc.terminalState ?? "streaming";

        const updatedMsg: ChatMessage = {
          ...baseMsg,
          state: nextState,
          text: nextText,
          reasoning: nextReasoning,
          usage: nextUsage,
          failure: acc.failure ?? baseMsg.failure,
          ...(nextToolSteps !== undefined ? { toolSteps: nextToolSteps } : {}),
          ...(nextLastInput !== undefined
            ? { lastInputTokens: nextLastInput }
            : {}),
        };

        const sliceLive = { ...nodeSlice.liveByConversationId };
        const sliceReceipts = { ...nodeSlice.activeReceiptsByConv };
        if (acc.terminalState === null) {
          sliceLive[acc.conversationId] = {
            conversationId: acc.conversationId,
            messageId: acc.messageId,
            operationId: acc.generationId,
            epoch: acc.epochRaw,
            version: "1",
            text: nextText,
            reasoning: nextReasoning,
            usage: nextUsage,
            steps: acc.latestSteps ?? [],
            ...(nextLastInput !== undefined
              ? { lastInputTokens: nextLastInput }
              : {}),
          };
          sliceReceipts[acc.conversationId] = {
            epoch: acc.epochRaw,
            operationId: acc.generationId,
          };
        } else {
          delete sliceLive[acc.conversationId];
          delete sliceReceipts[acc.conversationId];
        }

        nextSlices[acc.nodeId] = {
          ...nodeSlice,
          liveByConversationId: sliceLive,
          activeReceiptsByConv: sliceReceipts,
          messagesById: {
            ...nodeSlice.messagesById,
            [acc.messageId]: updatedMsg,
          },
        };

        if (shouldProjectToForeground) {
          if (!activeMessagesMutated) {
            nextActiveMessagesById = { ...nextActiveMessagesById };
            activeMessagesMutated = true;
          }
          nextActiveMessagesById[acc.messageId] = updatedMsg;
          if (
            ((isActiveNode &&
              s.activeConversationId === null &&
              s.activeArenaSession === null) ||
              s.activeConversationId === acc.conversationId) &&
            !nextActiveMessageIds.includes(acc.messageId)
          ) {
            nextActiveMessageIds = [...nextActiveMessageIds, acc.messageId];
          }

          if (!activeLiveMutated) {
            nextActiveLive = { ...nextActiveLive };
            activeLiveMutated = true;
          }
          if (!activeReceiptsMutated) {
            nextActiveReceipts = { ...nextActiveReceipts };
            activeReceiptsMutated = true;
          }
          if (acc.terminalState === null) {
            nextActiveLive[acc.conversationId] = sliceLive[acc.conversationId]!;
            nextActiveReceipts[acc.conversationId] =
              sliceReceipts[acc.conversationId]!;
          } else {
            delete nextActiveLive[acc.conversationId];
            delete nextActiveReceipts[acc.conversationId];
          }
        }
      }

      return {
        streamWatermarks: workingWatermarks,
        chatSlicesByNode: nextSlices,
        messagesById: nextActiveMessagesById,
        messageIds: nextActiveMessageIds,
        liveByConversationId: nextActiveLive,
        activeReceiptsByConv: nextActiveReceipts,
        deltaBatchCommitCount: s.deltaBatchCommitCount + 1,
      };
    });
  };

  let activeBatchMapRef: Map<string, PendingStreamDeltaAccumulator> | null =
    null;

  const buildDeltaBatcher = (
    clock: FrameBatcherClock,
  ): FrameBatcher<ChatDeltaFrameDTO> =>
    createFrameBatcher<
      ChatDeltaFrameDTO,
      Map<string, PendingStreamDeltaAccumulator>
    >({
      windowMs: FRAME_COALESCE_WINDOW_MS,
      clock,
      createEmptyBatch: () => {
        const m = new Map<string, PendingStreamDeltaAccumulator>();
        activeBatchMapRef = m;
        return m;
      },
      accumulate: (batch, frame) => {
        const streamKey =
          frame.envelope.streamKey ||
          `chat:${frame.conversationId}:${frame.generationId}`;
        const partKey = makeStreamPartitionKey(frame.envelope.nodeId, streamKey);
        let acc = batch.get(partKey);
        if (!acc) {
          acc = {
            nodeId: frame.envelope.nodeId,
            streamKey,
            conversationId: frame.conversationId,
            generationId: frame.generationId,
            messageId: frame.messageId,
            epochRaw: frame.envelope.nodeEpoch,
            textChunks: [],
            reasoningChunks: [],
            latestUsage: undefined,
            latestSteps: undefined,
            latestLastInputTokens: undefined,
            terminalState: null,
            failure: undefined,
          };
          batch.set(partKey, acc);
        }
        if (frame.textDelta) {
          acc.textChunks.push(frame.textDelta);
        }
        if (frame.reasoningDelta) {
          acc.reasoningChunks.push(frame.reasoningDelta);
        }
        if (frame.usage) {
          acc.latestUsage = frame.usage;
        }
        if (frame.steps) {
          acc.latestSteps = frame.steps;
        }
        if (frame.lastInputTokens !== undefined) {
          acc.latestLastInputTokens = frame.lastInputTokens;
        }
        if (
          frame.kind === "completed" ||
          frame.kind === "failed" ||
          frame.kind === "stopped"
        ) {
          acc.terminalState = frame.kind;
        }
        if (frame.failure !== undefined) {
          acc.failure = frame.failure;
        }
      },
      onFlush: (batch) => {
        if (activeBatchMapRef === batch) {
          activeBatchMapRef = null;
        }
        flushCoalescedDeltaMap(batch);
      },
    });

  let deltaBatcher: FrameBatcher<ChatDeltaFrameDTO> = buildDeltaBatcher(
    defaultFrameBatcherClock,
  );

  const dropPendingDeltaForNode = (targetNodeId: string): void => {
    if (!activeBatchMapRef) {
      return;
    }
    for (const [k, v] of activeBatchMapRef.entries()) {
      if (v.nodeId === targetNodeId) {
        activeBatchMapRef.delete(k);
      }
    }
    if (activeBatchMapRef.size === 0) {
      activeBatchMapRef = null;
      deltaBatcher.cancel();
    }
  };

  const dropPendingDeltaForPartition = (
    targetNodeId: string,
    targetStreamKey: string,
  ): void => {
    if (!activeBatchMapRef) {
      return;
    }
    activeBatchMapRef.delete(
      makeStreamPartitionKey(targetNodeId, targetStreamKey),
    );
    if (activeBatchMapRef.size === 0) {
      activeBatchMapRef = null;
      deltaBatcher.cancel();
    }
  };

  const resyncCoordinator =
    createSingleflightResyncCoordinator<ChatLiveSnapshotDTO>({
      getTable: () => workingWatermarks,
      setTable: (nextTable) => {
        workingWatermarks = nextTable;
        set({ streamWatermarks: nextTable });
      },
      fetchLiveSnapshot: async (nodeId, streamKey) => {
        if (customLiveSnapshotFetcher) {
          const snap = await customLiveSnapshotFetcher(nodeId, streamKey);
          return {
            envelope: snap.envelope,
            snapshotHighWaterSeq: snap.snapshotHighWaterSeq,
            projection: snap,
          };
        }
        const port = getChatBridgeClient();
        if (!port.isAvailable()) {
          throw new Error("host_runtime_unavailable");
        }
        if (typeof port.getLiveSnapshot === "function") {
          const liveWire = await port.getLiveSnapshot(streamKey);
          const normalizedState: ChatLiveSnapshotDTO["state"] =
            liveWire.state === "streaming" ||
            liveWire.state === "completed" ||
            liveWire.state === "failed" ||
            liveWire.state === "stopped" ||
            liveWire.state === "interrupted"
              ? liveWire.state
              : liveWire.active
                ? "streaming"
                : "completed";
          const liveSnap: ChatLiveSnapshotDTO = {
            envelope: {
              ...liveWire.watermark,
              nodeId: liveWire.watermark.nodeId || nodeId,
              streamKey: liveWire.watermark.streamKey || streamKey,
            },
            snapshotHighWaterSeq:
              liveWire.snapshotHighWaterSeq || liveWire.watermark.seq,
            conversationId: liveWire.conversationId,
            generationId: liveWire.operationId,
            messageId: liveWire.messageId,
            state: normalizedState,
            text: liveWire.text,
            reasoning: liveWire.reasoning,
            usage: liveWire.usage ?? { ...EMPTY_TOKEN_COUNTS },
            steps: liveWire.steps,
            lastInputTokens: liveWire.lastInputTokens,
            failure: liveWire.failure,
          };
          return {
            envelope: liveSnap.envelope,
            snapshotHighWaterSeq: liveSnap.snapshotHighWaterSeq,
            projection: liveSnap,
          };
        }
        const wireSnap = await port.getSnapshot();
        const parts = streamKey.split(":");
        const convId = parts[1] ?? "";
        const genId = parts[2] ?? wireSnap.operationId;
        const matched = (wireSnap.payload ?? []).find(
          (item) => item.conversationId === convId,
        );
        const barrier = workingWatermarks.nodeBarriers[nodeId];
        const liveSnap: ChatLiveSnapshotDTO = {
          envelope: {
            topologyEpoch: workingWatermarks.minTopologyEpochRaw,
            nodeId,
            streamKey,
            nodeEpoch: barrier?.nodeEpochRaw ?? wireSnap.epoch,
            credentialRevision: barrier?.credentialRevisionRaw ?? "0",
            seq: wireSnap.seq,
          },
          snapshotHighWaterSeq: wireSnap.seq,
          conversationId: convId,
          generationId: matched?.operationId ?? genId,
          messageId: matched?.messageId ?? "",
          state: matched ? "streaming" : "completed",
          text: matched?.text ?? "",
          reasoning: matched?.reasoning ?? "",
          usage: matched?.usage ?? { ...EMPTY_TOKEN_COUNTS },
          steps: matched?.steps,
          lastInputTokens: matched?.lastInputTokens,
        };
        return {
          envelope: liveSnap.envelope,
          snapshotHighWaterSeq: liveSnap.snapshotHighWaterSeq,
          projection: liveSnap,
        };
      },
      onApplySnapshot: ({ nodeId, streamKey, snapshot, evaluation }) => {
        dropPendingDeltaForPartition(nodeId, streamKey);
        workingWatermarks = evaluation.nextTable;
        const proj = snapshot.projection;
        set((s) => {
          const nodeSlice =
            s.chatSlicesByNode[nodeId] ?? createInitialChatNodeSlice(nodeId);
          const isActiveNode = nodeId === s.activeNodeId;
          const isForegroundConversation = Boolean(
            proj.conversationId &&
              (s.activeConversationId === proj.conversationId ||
                Boolean(s.activeReceiptsByConv[proj.conversationId]) ||
                Boolean(
                  s.activeArenaSession?.lanes.some(
                    (lane) => lane.conversationId === proj.conversationId,
                  ),
                )),
          );
          const shouldProjectToForeground =
            isActiveNode || isForegroundConversation;
          const baseMsg =
            (proj.messageId
              ? (nodeSlice.messagesById[proj.messageId] ??
                (shouldProjectToForeground
                  ? s.messagesById[proj.messageId]
                  : undefined))
              : undefined) ??
            (proj.messageId
              ? createSynthesizedStreamingMessage(proj.messageId)
              : null);

          const projectedSteps =
            proj.steps !== undefined
              ? proj.steps.map(projectLiveToolStep)
              : baseMsg?.toolSteps;

          const updatedMsg: ChatMessage | null = baseMsg
            ? {
                ...baseMsg,
                state: proj.state,
                text: proj.text,
                reasoning: proj.reasoning,
                usage: { ...proj.usage },
                failure: proj.failure ?? baseMsg.failure,
                ...(projectedSteps !== undefined
                  ? { toolSteps: projectedSteps }
                  : {}),
                ...(proj.lastInputTokens !== undefined
                  ? { lastInputTokens: proj.lastInputTokens }
                  : {}),
              }
            : null;

          const sliceLive = { ...nodeSlice.liveByConversationId };
          const sliceReceipts = { ...nodeSlice.activeReceiptsByConv };
          if (proj.state === "streaming" && proj.conversationId) {
            sliceLive[proj.conversationId] = {
              conversationId: proj.conversationId,
              messageId: proj.messageId,
              operationId: proj.generationId,
              epoch: proj.envelope.nodeEpoch,
              version: "1",
              text: proj.text,
              reasoning: proj.reasoning,
              usage: { ...proj.usage },
              steps: proj.steps ?? [],
              ...(proj.lastInputTokens !== undefined
                ? { lastInputTokens: proj.lastInputTokens }
                : {}),
            };
            sliceReceipts[proj.conversationId] = {
              epoch: proj.envelope.nodeEpoch,
              operationId: proj.generationId,
            };
          } else if (proj.conversationId) {
            delete sliceLive[proj.conversationId];
            delete sliceReceipts[proj.conversationId];
          }

          const nextNodeMessages =
            updatedMsg !== null
              ? {
                  ...nodeSlice.messagesById,
                  [updatedMsg.id]: updatedMsg,
                }
              : nodeSlice.messagesById;

          const nextSlices = {
            ...s.chatSlicesByNode,
            [nodeId]: {
              ...nodeSlice,
              liveByConversationId: sliceLive,
              activeReceiptsByConv: sliceReceipts,
              messagesById: nextNodeMessages,
            },
          };

          if (!shouldProjectToForeground) {
            return {
              streamWatermarks: workingWatermarks,
              chatSlicesByNode: nextSlices,
            };
          }

          const nextActiveLive = { ...s.liveByConversationId };
          const nextActiveReceipts = { ...s.activeReceiptsByConv };
          if (proj.state === "streaming" && proj.conversationId) {
            nextActiveLive[proj.conversationId] =
              sliceLive[proj.conversationId]!;
            nextActiveReceipts[proj.conversationId] =
              sliceReceipts[proj.conversationId]!;
          } else if (proj.conversationId) {
            delete nextActiveLive[proj.conversationId];
            delete nextActiveReceipts[proj.conversationId];
          }

          const nextActiveMessages =
            updatedMsg !== null
              ? {
                  ...s.messagesById,
                  [updatedMsg.id]: updatedMsg,
                }
              : s.messagesById;
          const nextActiveMessageIds =
            updatedMsg !== null &&
            ((isActiveNode &&
              s.activeConversationId === null &&
              s.activeArenaSession === null) ||
              s.activeConversationId === proj.conversationId) &&
            !s.messageIds.includes(updatedMsg.id)
              ? [...s.messageIds, updatedMsg.id]
              : s.messageIds;

          return {
            streamWatermarks: workingWatermarks,
            chatSlicesByNode: nextSlices,
            messagesById: nextActiveMessages,
            messageIds: nextActiveMessageIds,
            liveByConversationId: nextActiveLive,
            activeReceiptsByConv: nextActiveReceipts,
          };
        });
      },
    });

  return {
    chatHostAvailable: false,
    chatHostBanner: null,
    chatInitialized: false,

    activeNodeId: DEFAULT_LOCAL_NODE_ID,
    viewGeneration: workingWatermarks.viewGeneration,
    streamWatermarks: workingWatermarks,
    chatSlicesByNode: {},
    deltaBatchCommitCount: 0,

    minAcceptedEpochRaw: "0",
    lastSyncedConnectionEpoch: "0",
    lastSyncedCredentialRevision: "0",
    chatWatermark: createSnapshotWatermark(),

    summaries: [],
    folders: [],
    isMutatingFolder: false,
    searchQuery: "",
    matchedConversationIds: null,
    isSearchingConversations: false,

    activeConversationId: null,
    activeSummary: null,
    pendingNewWebSearch: false,
    webSearchMode: "quick",
    pendingNewSystemPrompt: "",
    knownSystemPrompts: {},
    isUpdatingSettings: false,
    messageIds: [],
    messagesById: {},
    replyVersionPreviews: {},
    isSelectingVersion: false,
    isLoadingConversation: false,

    liveByConversationId: {},
    activeReceiptsByConv: {},
    messageQueueByConv: {},
    pausedQueueByConv: {},

    inferenceState: { ...INITIAL_INFERENCE_STATE },
    isDiscoveringKeys: false,
    isSelectingKey: false,
    isRefreshingModels: false,
    isSelectingModel: false,

    library: cloneLibrary(INITIAL_CHAT_LIBRARY),
    libraryLoaded: false,
    isSavingLibrary: false,

    arenaModeEnabled: false,
    arenaLaneSpecs: [
      { nodeId: "", modelId: "", effort: "" },
      { nodeId: "", modelId: "", effort: "" },
    ],
    activeArenaSession: null,
    isStartingArena: false,
    forkNoticesByConv: {},
    isForkingTrace: false,

    pendingConfirmation: null,
    isConfirmingDecision: false,
    isSubmittingCommand: false,
    chatActionError: null,
    chatInfoNotice: null,

    clearChatNotice: () => {
      set({ chatActionError: null, chatInfoNotice: null });
    },

    setActiveChatNode: (nodeId, nextViewGeneration) => {
      deltaBatcher.flushNow();
      const state = get();
      const validNodeId = isValidStreamNodeId(nodeId)
        ? nodeId
        : state.activeNodeId;
      const nextGen =
        typeof nextViewGeneration === "number" &&
        Number.isInteger(nextViewGeneration) &&
        nextViewGeneration >= 1
          ? nextViewGeneration
          : validNodeId !== state.activeNodeId
            ? state.viewGeneration + 1
            : state.viewGeneration;
      workingWatermarks = setStreamViewGeneration(workingWatermarks, nextGen);
      const switchingNode = validNodeId !== state.activeNodeId;
      const targetSlice =
        state.chatSlicesByNode[validNodeId] ??
        createInitialChatNodeSlice(validNodeId);

      set({
        activeNodeId: validNodeId,
        viewGeneration: nextGen,
        streamWatermarks: workingWatermarks,
        ...(switchingNode
          ? {
              inferenceState: targetSlice.inferenceState,
              liveByConversationId: { ...targetSlice.liveByConversationId },
              activeReceiptsByConv: { ...targetSlice.activeReceiptsByConv },
              messagesById: { ...targetSlice.messagesById },
              pendingConfirmation: null,
              ...(!state.activeArenaSession
                ? {
                    arenaLaneSpecs: [
                      { ...state.arenaLaneSpecs[0], nodeId: "" },
                      { ...state.arenaLaneSpecs[1], nodeId: "" },
                    ] as const,
                  }
                : {}),
            }
          : {}),
      });
      return nextGen;
    },

    syncNodeChatBarrier: (nodeId, params) => {
      if (!isValidStreamNodeId(nodeId)) {
        return;
      }
      const prevBarrier = workingWatermarks.nodeBarriers[nodeId];
      const nextTable = establishNodeSessionBaseline(workingWatermarks, {
        nodeId,
        nodeEpoch: params.nodeEpoch,
        credentialRevision: params.credentialRevision,
      });
      workingWatermarks = nextTable;

      const sessionChanged =
        prevBarrier !== undefined &&
        prevBarrier.initialized &&
        (prevBarrier.nodeEpochRaw !== params.nodeEpoch ||
          prevBarrier.credentialRevisionRaw !== params.credentialRevision);

      if (!sessionChanged && params.connectionState !== "unconfigured") {
        set({ streamWatermarks: workingWatermarks });
        return;
      }

      dropPendingDeltaForNode(nodeId);
      set((s) => {
        const resetSlice: ChatNodeSlice = {
          nodeId,
          inferenceState: {
            ...INITIAL_INFERENCE_STATE,
            epoch: params.nodeEpoch,
            credentialRevision: params.credentialRevision,
            status:
              params.connectionState === "connected" ? "restoring" : "needsKey",
          },
          liveByConversationId: {},
          activeReceiptsByConv: {},
          messagesById: {},
        };
        return {
          streamWatermarks: workingWatermarks,
          chatSlicesByNode: {
            ...s.chatSlicesByNode,
            [nodeId]: resetSlice,
          },
          ...(nodeId === s.activeNodeId
            ? {
                inferenceState: resetSlice.inferenceState,
                liveByConversationId: {},
                activeReceiptsByConv: {},
                pendingConfirmation: null,
              }
            : {}),
        };
      });
    },

    seedChatStreamBaseline: (envelope) => {
      workingWatermarks = seedStrictDeltaPartition(workingWatermarks, envelope);
      set({ streamWatermarks: workingWatermarks });
    },

    subscribeChatDeltaStream: (streamKey, options) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable() || typeof port.watchDelta !== "function" || !streamKey) {
        return () => {};
      }
      const existingStop = activeDeltaStreamStops.get(streamKey);
      existingStop?.();

      if (options?.initialWatermark) {
        get().seedChatStreamBaseline(options.initialWatermark);
      }
      const resolvedNodeId =
        options?.initialWatermark?.nodeId ||
        options?.nodeId ||
        get().activeNodeId ||
        DEFAULT_LOCAL_NODE_ID;
      let observedNodeId = resolvedNodeId;
      const capturedViewGeneration = get().viewGeneration;
      let reachedTerminal = false;
      let unsubscribed = false;

      const stop = port.watchDelta(
        streamKey,
        (wireFrame) => {
          if (unsubscribed) {
            return;
          }
          if (wireFrame.watermark.nodeId) {
            observedNodeId = wireFrame.watermark.nodeId;
          }
          const kind = mapWireDeltaFrameKind(wireFrame);
          if (
            kind === "completed" ||
            kind === "failed" ||
            kind === "stopped"
          ) {
            reachedTerminal = true;
          }
          get().ingestChatDeltaFrame({
            envelope: {
              ...wireFrame.watermark,
              nodeId: wireFrame.watermark.nodeId || resolvedNodeId,
              streamKey: wireFrame.watermark.streamKey || streamKey,
            },
            conversationId: wireFrame.conversationId,
            generationId: wireFrame.operationId,
            messageId: wireFrame.messageId,
            kind,
            textDelta: wireFrame.textDelta,
            reasoningDelta: wireFrame.reasoningDelta,
            usage: wireFrame.usage,
            steps: wireFrame.steps,
            lastInputTokens: wireFrame.lastInputTokens,
            failure: wireFrame.failure,
            capturedViewGeneration,
          });
          if (reachedTerminal) {
            activeDeltaStreamStops.delete(streamKey);
            const convId = wireFrame.conversationId;
            const cur = get();
            const shouldSyncEnded =
              Boolean(convId) &&
              ((cur.activeConversationId === convId && !cur.activeArenaSession) ||
                (cur.messageQueueByConv[convId]?.length ?? 0) > 0);
            if (shouldSyncEnded && port.isAvailable()) {
              void (async () => {
                const shouldReadActive = get().activeConversationId === convId;
                const needsReadForQueue =
                  !shouldReadActive &&
                  (get().messageQueueByConv[convId]?.length ?? 0) > 0;
                const [sumRes, convRes] = await Promise.allSettled([
                  port.listSummaries(),
                  shouldReadActive || needsReadForQueue
                    ? port.readConversation(convId)
                    : Promise.resolve(null),
                ]);
                const latest = get();
                const termUpdates: Partial<ChatStoreState> = {};
                if (sumRes.status === "fulfilled") {
                  const list = normalizeSummaryList(sumRes.value);
                  termUpdates.summaries = list;
                  if (latest.activeSummary) {
                    const matched = list.find(
                      (item) => item.id === latest.activeSummary!.id,
                    );
                    if (matched) {
                      termUpdates.activeSummary = matched;
                    }
                  }
                }
                if (
                  convRes.status === "fulfilled" &&
                  convRes.value &&
                  latest.activeConversationId === convId
                ) {
                  const dbTail =
                    convRes.value.messages[convRes.value.messages.length - 1];
                  const localMsg = wireFrame.messageId
                    ? latest.messagesById[wireFrame.messageId]
                    : undefined;
                  const dbHasTerminal =
                    !localMsg ||
                    (dbTail?.id === localMsg.id &&
                      dbTail.state !== "streaming" &&
                      (dbTail.text.length >= localMsg.text.length ||
                        localMsg.text.length === 0));
                  if (dbHasTerminal) {
                    const merged = mergeConversationProjection(
                      latest.messageIds,
                      latest.messagesById,
                      convRes.value,
                      latest.liveByConversationId[convId],
                    );
                    termUpdates.activeSummary = merged.summary;
                    termUpdates.messageIds = merged.messageIds;
                    termUpdates.messagesById = merged.messagesById;
                    termUpdates.knownSystemPrompts = {
                      ...latest.knownSystemPrompts,
                      [convRes.value.summary.id]:
                        convRes.value.systemPrompt ?? "",
                    };
                  }
                }
                if (Object.keys(termUpdates).length > 0) {
                  set(termUpdates);
                }
                const queued = get().messageQueueByConv[convId];
                if (
                  queued &&
                  queued.length > 0 &&
                  convRes.status === "fulfilled" &&
                  convRes.value
                ) {
                  const terminalState = resolveConversationTerminalState(
                    convRes.value,
                  );
                  if (terminalState === "completed") {
                    if (
                      !get().pausedQueueByConv[convId] &&
                      !get().pendingConfirmation
                    ) {
                      void drainNextQueuedMessage(
                        convId,
                        convRes.value.summary.version,
                      );
                    }
                  } else if (
                    terminalState === "failed" ||
                    terminalState === "stopped" ||
                    terminalState === "interrupted"
                  ) {
                    set((s) => ({
                      pausedQueueByConv: {
                        ...s.pausedQueueByConv,
                        [convId]: true,
                      },
                    }));
                  }
                }
              })();
            } else {
              void get().loadSummaries();
            }
          }
        },
        () => {
          activeDeltaStreamStops.delete(streamKey);
          if (!unsubscribed && !reachedTerminal) {
            void get().onChatStreamChannelDrop(observedNodeId, streamKey);
          }
        },
      );

      const release = () => {
        if (unsubscribed) {
          return;
        }
        unsubscribed = true;
        activeDeltaStreamStops.delete(streamKey);
        stop();
      };
      activeDeltaStreamStops.set(streamKey, release);
      return release;
    },

    ingestChatDeltaFrame: (frame) => {
      const normalizedStreamKey =
        frame.envelope.streamKey ||
        `chat:${frame.conversationId}:${frame.generationId}`;
      const normalizedEnvelope: StreamWatermarkEnvelope = {
        ...frame.envelope,
        streamKey: normalizedStreamKey,
      };

      const evaluation = evaluateStreamEnvelope(
        workingWatermarks,
        normalizedEnvelope,
        {
          mode: "strict-delta",
          capturedViewGeneration: frame.capturedViewGeneration,
          resyncRequired: frame.kind === "resyncRequired",
        },
      );

      workingWatermarks = evaluation.nextTable;

      if (!evaluation.accepted) {
        if (evaluation.reason === "gap-resync-required") {
          // Flush any prior valid contiguous deltas before entering resync pause.
          deltaBatcher.flushNow();
        }
        set({ streamWatermarks: workingWatermarks });
        if (evaluation.triggersResync) {
          void resyncCoordinator.resync(
            normalizedEnvelope.nodeId,
            normalizedStreamKey,
          );
        }
        return evaluation.reason;
      }

      // Accepted contiguous delta (`seq === highWaterSeq + 1n`):
      // Enqueue into the 16ms frame batcher so rapid token bursts commit at most 1 store update per 16ms window!
      deltaBatcher.enqueue({
        ...frame,
        envelope: normalizedEnvelope,
      });

      if (
        frame.kind === "completed" ||
        frame.kind === "failed" ||
        frame.kind === "stopped"
      ) {
        deltaBatcher.flushNow();
      }

      return "applied";
    },

    flushChatDeltaBatch: () => deltaBatcher.flushNow(),

    resyncChatStream: (nodeId, streamKey) =>
      resyncCoordinator.resync(nodeId, streamKey),

    onChatStreamChannelDrop: (nodeId, streamKey) => {
      deltaBatcher.flushNow();
      workingWatermarks = markStreamPartitionResyncRequired(
        workingWatermarks,
        nodeId,
        streamKey,
      );
      set({ streamWatermarks: workingWatermarks });
      return resyncCoordinator.resync(nodeId, streamKey);
    },

    configureChatLiveSnapshotFetcher: (fetcher) => {
      customLiveSnapshotFetcher = fetcher;
    },

    configureChatDeltaBatcherClock: (clock) => {
      deltaBatcher.cancel();
      activeBatchMapRef = null;
      deltaBatcher = buildDeltaBatcher(clock ?? defaultFrameBatcherClock);
    },

    resyncChatWorkspace: async () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        return;
      }

      // Strictly read-only recovery: listSummaries + listFolders + readConversation + getSnapshot.
      // NEVER re-invokes send / editAndResend / regenerate / continue / confirm / discoverInferenceKeys!
      const activeIdBefore = get().activeConversationId;
      const [summariesRes, foldersRes, snapRes, convRes] = await Promise.allSettled([
        port.listSummaries(),
        port.listFolders(),
        port.getSnapshot(),
        activeIdBefore
          ? port.readConversation(activeIdBefore)
          : Promise.resolve(null),
      ]);

      const state = get();
      const updates: Partial<ChatStoreState> = {};

      let liveMap = state.liveByConversationId;
      if (snapRes.status === "fulfilled") {
        const snap = snapRes.value;
        const snapEpoch = parseUInt64Exact(snap.epoch);
        const snapSeq = parseUInt64Exact(snap.seq);
        const floorEpoch = parseUInt64Exact(state.minAcceptedEpochRaw) ?? 0n;
        const wmEpoch = parseUInt64Exact(state.chatWatermark.epochRaw) ?? 0n;
        const wmSeq = parseUInt64Exact(state.chatWatermark.seqRaw) ?? 0n;
        const isNotOlderThanWatermark =
          !state.chatWatermark.initialized ||
          (snapEpoch !== null &&
            snapSeq !== null &&
            (snapEpoch > wmEpoch ||
              (snapEpoch === wmEpoch && snapSeq >= wmSeq)));
        if (
          snapEpoch !== null &&
          snapSeq !== null &&
          snapEpoch >= floorEpoch &&
          isNotOlderThanWatermark
        ) {
          if (snap.inferenceVersion && snap.inferenceVersion !== state.inferenceState.stateVersion) {
            void get().refreshInferenceState();
          }
          const nextLive: Record<string, Live> = {};
          const nextReceipts: Record<string, ActiveGenerationReceipt> = {};
          for (const item of snap.payload ?? []) {
            if (parseUInt64Exact(item.epoch) === snapEpoch) {
              nextLive[item.conversationId] = item;
              nextReceipts[item.conversationId] = {
                epoch: item.epoch,
                operationId: item.operationId,
              };
            }
          }
          liveMap = nextLive;
          updates.liveByConversationId = nextLive;
          updates.activeReceiptsByConv = nextReceipts;
          updates.minAcceptedEpochRaw = maxUInt64Raw(
            state.minAcceptedEpochRaw,
            snap.epoch,
          );
          updates.chatWatermark = {
            initialized: true,
            epochRaw: snapEpoch.toString(),
            seqRaw: snapSeq.toString(),
            droppedCount: state.chatWatermark.droppedCount,
            lastDecision: "applied",
          };
        }
      }

      if (foldersRes.status === "fulfilled") {
        updates.folders = foldersRes.value ?? [];
      }

      if (summariesRes.status === "fulfilled") {
        const list = normalizeSummaryList(summariesRes.value);
        updates.summaries = list;
        if (
          state.activeConversationId &&
          !list.some((item) => item.id === state.activeConversationId)
        ) {
          updates.activeConversationId = null;
          updates.activeSummary = null;
          updates.messageIds = [];
          updates.messagesById = {};
          updates.replyVersionPreviews = {};
        }
      }

      if (
        convRes.status === "fulfilled" &&
        convRes.value &&
        state.activeConversationId === activeIdBefore &&
        updates.activeConversationId !== null
      ) {
        const merged = mergeConversationProjection(
          state.messageIds,
          state.messagesById,
          convRes.value,
          liveMap[activeIdBefore!],
        );
        updates.activeSummary = merged.summary;
        updates.messageIds = merged.messageIds;
        updates.messagesById = merged.messagesById;
        updates.knownSystemPrompts = {
          ...state.knownSystemPrompts,
          [convRes.value.summary.id]: convRes.value.systemPrompt ?? "",
        };
      }

      if (Object.keys(updates).length > 0) {
        set(updates);
      }

      if (typeof port.watchDelta === "function") {
        const nodeId = get().activeNodeId || DEFAULT_LOCAL_NODE_ID;
        for (const item of Object.values(liveMap)) {
          if (!item.conversationId || !item.operationId) {
            continue;
          }
          const streamKey = formatChatStreamKey(
            item.conversationId,
            item.operationId,
          );
          if (!activeDeltaStreamStops.has(streamKey)) {
            get().subscribeChatDeltaStream(streamKey, { nodeId });
          }
        }
      }
    },

    ingestChatEvent: (event) => {
      if (activeBatchMapRef && activeBatchMapRef.size > 0) {
        deltaBatcher.flushNow();
      }
      const state = get();

      if (event.kind === "resyncRequired") {
        set({
          chatWatermark: {
            ...state.chatWatermark,
            droppedCount: state.chatWatermark.droppedCount + 1,
            lastDecision: "gap-resync-required",
          },
        });
        void get().resyncChatWorkspace();
        return "gap-resync-required";
      }

      const evaluation = evaluateReplaceableSnapshot(
        state.chatWatermark,
        { epoch: event.epoch, seq: event.seq },
        state.minAcceptedEpochRaw,
      );
      if (!evaluation.accepted) {
        set({ chatWatermark: evaluation.nextWatermark });
        return evaluation.reason;
      }

      if (event.inferenceVersion && event.inferenceVersion !== state.inferenceState.stateVersion) {
        void get().refreshInferenceState();
      }
      const candEpoch = BigInt(evaluation.nextWatermark.epochRaw);
      const candSeq = BigInt(evaluation.nextWatermark.seqRaw);
      const hasSeqGap =
        state.chatWatermark.initialized &&
        candEpoch === BigInt(state.chatWatermark.epochRaw) &&
        candSeq > BigInt(state.chatWatermark.seqRaw) + 1n;

      const prevLiveByConv = state.liveByConversationId;
      const nextLiveByConv: Record<string, Live> = {};
      const nextReceipts: Record<string, ActiveGenerationReceipt> = {};

      for (const item of event.payload ?? []) {
        if (parseUInt64Exact(item.epoch) === candEpoch) {
          nextLiveByConv[item.conversationId] = item;
          nextReceipts[item.conversationId] = {
            epoch: item.epoch,
            operationId: item.operationId,
          };
        }
      }

      if (state.activeArenaSession) {
        for (const lane of state.activeArenaSession.lanes) {
          if (
            !nextLiveByConv[lane.conversationId] &&
            activeDeltaStreamStops.has(lane.streamKey) &&
            state.messagesById[lane.messageId]?.state === "streaming"
          ) {
            const prevLaneLive = prevLiveByConv[lane.conversationId];
            if (prevLaneLive) {
              nextLiveByConv[lane.conversationId] = prevLaneLive;
            }
            const prevLaneReceipt = state.activeReceiptsByConv[lane.conversationId];
            if (prevLaneReceipt) {
              nextReceipts[lane.conversationId] = prevLaneReceipt;
            }
          }
        }
      }

      const endedConvIds: string[] = [];
      for (const prevConvId of Object.keys(prevLiveByConv)) {
        if (!nextLiveByConv[prevConvId]) {
          endedConvIds.push(prevConvId);
        }
      }

      const updates: Partial<ChatStoreState> = {
        chatWatermark: evaluation.nextWatermark,
        minAcceptedEpochRaw: maxUInt64Raw(state.minAcceptedEpochRaw, event.epoch),
        liveByConversationId: nextLiveByConv,
        activeReceiptsByConv: nextReceipts,
      };

      let needsActiveConversationRead = false;
      const activeId = state.activeConversationId;

      if (activeId && nextLiveByConv[activeId]) {
        let live = nextLiveByConv[activeId]!;
        const prevLive = prevLiveByConv[activeId];
        const existingTarget = state.messagesById[live.messageId];

        if (existingTarget) {
          const liveStreamKey =
            live.conversationId && live.operationId
              ? formatChatStreamKey(live.conversationId, live.operationId)
              : "";
          const activeNodeId = state.activeNodeId || DEFAULT_LOCAL_NODE_ID;
          const part = liveStreamKey
            ? (workingWatermarks.partitions[
                makeStreamPartitionKey(activeNodeId, liveStreamKey)
              ] ??
              Object.values(workingWatermarks.partitions).find(
                (candidate) => candidate.streamKey === liveStreamKey,
              ))
            : undefined;
          const hasActiveDeltaProgress = Boolean(
            liveStreamKey &&
              activeDeltaStreamStops.has(liveStreamKey) &&
              part?.initialized &&
              BigInt(part.highWaterSeqRaw) > 0n,
          );
          if (
            hasActiveDeltaProgress &&
            (existingTarget.text.length > live.text.length ||
              existingTarget.reasoning.length > live.reasoning.length)
          ) {
            live = {
              ...live,
              text:
                existingTarget.text.length > live.text.length
                  ? existingTarget.text
                  : live.text,
              reasoning:
                existingTarget.reasoning.length > live.reasoning.length
                  ? existingTarget.reasoning
                  : live.reasoning,
            };
            nextLiveByConv[activeId] = live;
          }

          // Whole-snapshot replacement on the single streaming message slice ONLY.
          // Text, reasoning, steps, lastInputTokens, and all 6 decimal usage counters are replaced, NEVER concatenated!
          const nextMsg: ChatMessage = overlayLiveOntoMessage(existingTarget, live);
          if (!areMessagesEqual(existingTarget, nextMsg)) {
            updates.messagesById = {
              ...state.messagesById,
              [live.messageId]: nextMsg,
            };
          }
          if (state.activeSummary) {
            const curVer = parseUInt64Exact(state.activeSummary.version) ?? 0n;
            const liveVer = parseUInt64Exact(live.version) ?? 0n;
            if (liveVer > curVer || state.activeSummary.lastState !== "streaming") {
              updates.activeSummary = {
                ...state.activeSummary,
                version: liveVer > curVer ? live.version : state.activeSummary.version,
                lastState: "streaming",
              };
            }
          }
          // If backend updated conversation version before streaming text (e.g. searchStatus persisted
          // without live tool steps), read conversation once to project searchStatus/sources.
          // When live.steps is non-empty, step checkpoints bump version normally and MUST NOT re-read DB per step.
          const hasLiveSteps = Array.isArray(live.steps) && live.steps.length > 0;
          const hadPrevSteps = Array.isArray(prevLive?.steps) && prevLive.steps.length > 0;
          if (
            prevLive &&
            prevLive.version !== live.version &&
            live.text === "" &&
            prevLive.text === "" &&
            !hasLiveSteps &&
            !hadPrevSteps
          ) {
            needsActiveConversationRead = true;
          }
        } else {
          needsActiveConversationRead = true;
        }
      }

      set(updates);

      if (hasSeqGap) {
        void get().resyncChatWorkspace();
        return "gap-resync-required";
      }

      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        return evaluation.reason;
      }

      if (typeof port.watchDelta === "function") {
        const nodeId = get().activeNodeId || DEFAULT_LOCAL_NODE_ID;
        for (const item of Object.values(nextLiveByConv)) {
          if (!item.conversationId || !item.operationId) {
            continue;
          }
          const streamKey = formatChatStreamKey(
            item.conversationId,
            item.operationId,
          );
          if (!activeDeltaStreamStops.has(streamKey)) {
            get().subscribeChatDeltaStream(streamKey, { nodeId });
          }
        }
      }

      if (endedConvIds.length > 0 || needsActiveConversationRead) {
        void (async () => {
          const currentActiveId = get().activeConversationId;
          const shouldReadConv =
            currentActiveId !== null &&
            (needsActiveConversationRead || endedConvIds.includes(currentActiveId));
          const queuedEndedOtherIds = endedConvIds.filter(
            (id) =>
              id !== currentActiveId &&
              (get().messageQueueByConv[id]?.length ?? 0) > 0,
          );
          const [summariesRes, convRes, ...otherConvResults] = await Promise.allSettled([
            port.listSummaries(),
            shouldReadConv
              ? port.readConversation(currentActiveId!)
              : Promise.resolve(null),
            ...queuedEndedOtherIds.map((id) => port.readConversation(id)),
          ]);
          const latest = get();
          const asyncUpdates: Partial<ChatStoreState> = {};
          if (summariesRes.status === "fulfilled") {
            const list = normalizeSummaryList(summariesRes.value);
            asyncUpdates.summaries = list;
            if (latest.activeSummary) {
              const updatedSummary = list.find(
                (s) => s.id === latest.activeSummary!.id,
              );
              if (updatedSummary) {
                asyncUpdates.activeSummary = updatedSummary;
              }
            }
          }
          if (
            convRes.status === "fulfilled" &&
            convRes.value &&
            latest.activeConversationId === currentActiveId
          ) {
            const merged = mergeConversationProjection(
              latest.messageIds,
              latest.messagesById,
              convRes.value,
              latest.liveByConversationId[currentActiveId!],
            );
            asyncUpdates.activeSummary = merged.summary;
            asyncUpdates.messageIds = merged.messageIds;
            asyncUpdates.messagesById = merged.messagesById;
            asyncUpdates.knownSystemPrompts = {
              ...latest.knownSystemPrompts,
              [convRes.value.summary.id]: convRes.value.systemPrompt ?? "",
            };
          }
          if (Object.keys(asyncUpdates).length > 0) {
            set(asyncUpdates);
          }

          // Process per-conversation message queues strictly AFTER fresh conversation state sync.
          const freshById = new Map<string, ChatConversation>();
          if (
            convRes.status === "fulfilled" &&
            convRes.value &&
            currentActiveId !== null
          ) {
            freshById.set(currentActiveId, convRes.value);
          }
          queuedEndedOtherIds.forEach((id, idx) => {
            const res = otherConvResults[idx];
            if (res && res.status === "fulfilled" && res.value) {
              freshById.set(id, res.value);
            }
          });

          for (const endedId of endedConvIds) {
            const queued = get().messageQueueByConv[endedId];
            if (!queued || queued.length === 0) {
              continue;
            }
            const freshConv = freshById.get(endedId);
            if (!freshConv) {
              continue;
            }
            const terminalState = resolveConversationTerminalState(freshConv);
            if (terminalState === "completed") {
              if (!get().pausedQueueByConv[endedId] && !get().pendingConfirmation) {
                void drainNextQueuedMessage(endedId, freshConv.summary.version);
              }
            } else if (
              terminalState === "failed" ||
              terminalState === "stopped" ||
              terminalState === "interrupted"
            ) {
              set((s) => ({
                pausedQueueByConv: { ...s.pausedQueueByConv, [endedId]: true },
              }));
            }
          }
        })();
      } else if (
        Object.keys(prevLiveByConv).length === 0 &&
        Object.keys(nextLiveByConv).length === 0
      ) {
        // Idle signal (e.g. background auto-title CAS completion or folder/model/library update)
        void Promise.allSettled([port.listSummaries(), port.listFolders()]).then(
          ([sumRes, folderRes]) => {
            const latest = get();
            const idleUpdates: Partial<ChatStoreState> = {};
            if (sumRes.status === "fulfilled") {
              const nextList = normalizeSummaryList(sumRes.value);
              const activeMatch = latest.activeConversationId
                ? (nextList.find((s) => s.id === latest.activeConversationId) ?? null)
                : null;
              idleUpdates.summaries = nextList;
              idleUpdates.activeSummary = activeMatch ?? latest.activeSummary;
            }
            if (folderRes.status === "fulfilled") {
              idleUpdates.folders = folderRes.value ?? [];
            }
            if (Object.keys(idleUpdates).length > 0) {
              set(idleUpdates);
            }
          },
        );
      }

      return evaluation.reason;
    },

    syncConnectionState: (epochRaw, credentialRevision, connectionState) => {
      const parsedEpoch = parseUInt64Exact(epochRaw);
      if (parsedEpoch === null) {
        return;
      }
      const state = get();
      const nextFloor = maxUInt64Raw(state.minAcceptedEpochRaw, epochRaw);
      const changed =
        epochRaw !== state.lastSyncedConnectionEpoch ||
        credentialRevision !== state.lastSyncedCredentialRevision;

      if (!changed && nextFloor === state.minAcceptedEpochRaw) {
        return;
      }

      const updates: Partial<ChatStoreState> = {
        minAcceptedEpochRaw: nextFloor,
        lastSyncedConnectionEpoch: epochRaw,
        lastSyncedCredentialRevision: credentialRevision,
      };

      if (changed && parsedEpoch >= BigInt(state.inferenceState.epoch)) {
        inferenceAction++;
        Object.assign(updates, idleInference);
        if (epochRaw !== state.inferenceState.epoch) {
          updates.inferenceState = { ...INITIAL_INFERENCE_STATE, epoch: epochRaw, status: connectionState === "connected" ? "restoring" : "needsKey" };
        }
      }
      if (changed && state.pendingConfirmation) {
        updates.pendingConfirmation = null;
      }

      set(updates);

      const port = getChatBridgeClient();
      if (changed && state.chatHostAvailable && port.isAvailable()) {
        // Read-only inference state check; NEVER auto-discovers or auto-rebinds keys!
        void get().refreshInferenceState();
      }
    },

    startChatSync: () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({
          chatHostAvailable: false,
          chatHostBanner: UNCONNECTED_HOST_RUNTIME_LABEL,
          chatInitialized: true,
        });
        return () => {};
      }

      activeChatSubscriberCount += 1;
      let released = false;

      if (activeChatSubscriberCount === 1 || activeChatStopWatch === null) {
        clearActiveChatReconnectTimer();
        const sessionId = ++activeChatSyncSessionId;
        const isCurrentSession = () => sessionId === activeChatSyncSessionId;

        set({
          chatHostAvailable: true,
          chatHostBanner: null,
        });

        const bindWatch = () => {
          if (!isCurrentSession() || activeChatSubscriberCount <= 0) {
            return;
          }
          const prevStop = activeChatStopWatch;
          activeChatStopWatch = null;
          prevStop?.();

          const stopWatch = port.watch(
            (event) => {
              if (!isCurrentSession()) return;
              get().ingestChatEvent(event);
            },
            () => {
              if (!isCurrentSession() || activeChatSubscriberCount <= 0) return;
              activeChatStopWatch = null;
              // Channel closed unexpectedly: recover strictly via listSummaries + readConversation + getSnapshot!
              void get().resyncChatWorkspace();
              clearActiveChatReconnectTimer();
              activeChatReconnectTimer = globalThis.setTimeout(() => {
                activeChatReconnectTimer = null;
                if (!isCurrentSession() || activeChatSubscriberCount <= 0) {
                  return;
                }
                bindWatch();
              }, 500);
            },
          );
          activeChatStopWatch = stopWatch;
        };
        bindWatch();

        void (async () => {
          // Mount / remount reads getInferenceState + listSummaries + listFolders + getLibrary + getSnapshot
          // (plus read-only webSearch config mode when host webSearch bridge is available) ONLY.
          // Strictly zero discoverInferenceKeys / refreshModels / send calls!
          const webPort = getWebSearchBridgeClient();
          const [infRes, sumRes, folderRes, libRes, snapRes, webCfgRes] = await Promise.allSettled([
            port.getInferenceState(),
            port.listSummaries(),
            port.listFolders(),
            port.getLibrary(),
            port.getSnapshot(),
            webPort.isAvailable() ? webPort.getConfig() : Promise.resolve(null),
          ]);

          if (!isCurrentSession()) return;

          const updates: Partial<ChatStoreState> = {
            chatInitialized: true,
          };

          if (webCfgRes.status === "fulfilled" && webCfgRes.value) {
            updates.webSearchMode = normalizeWebSearchMode(webCfgRes.value.mode);
          }

          if (infRes.status === "rejected" && !get().inferenceState.stateVersion) {
            updates.inferenceState = { ...get().inferenceState, status: "unsynced" };
          } else if (infRes.status === "fulfilled" && acceptInference(infRes.value)) {
            updates.inferenceState = infRes.value;
            updates.minAcceptedEpochRaw = maxUInt64Raw(
              get().minAcceptedEpochRaw,
              infRes.value.epoch,
            );
          }

          if (folderRes.status === "fulfilled") {
            updates.folders = folderRes.value ?? [];
          }

          if (libRes.status === "fulfilled") {
            updates.library = cloneLibrary(libRes.value);
            updates.libraryLoaded = true;
          }

          let initialTargetId = get().activeConversationId;
          if (sumRes.status === "fulfilled") {
            const list = normalizeSummaryList(sumRes.value);
            updates.summaries = list;
            if (
              !initialTargetId ||
              !list.some((item) => item.id === initialTargetId)
            ) {
              initialTargetId = list[0]?.id ?? null;
            }
          }

          set(updates);

          if (!isCurrentSession()) return;

          if (snapRes.status === "fulfilled") {
            const snap = snapRes.value;
            const wm = get().chatWatermark;
            const snapEp = parseUInt64Exact(snap.epoch);
            const snapSq = parseUInt64Exact(snap.seq);
            const wmEp = parseUInt64Exact(wm.epochRaw) ?? 0n;
            const wmSq = parseUInt64Exact(wm.seqRaw) ?? 0n;
            if (
              !wm.initialized ||
              (snapEp !== null &&
                snapSq !== null &&
                (snapEp > wmEp || (snapEp === wmEp && snapSq > wmSq)))
            ) {
              get().ingestChatEvent(snap);
            }
          }

          if (initialTargetId && isCurrentSession()) {
            await get().selectConversation(initialTargetId);
          }
        })();
      }

      return () => {
        if (released) {
          return;
        }
        released = true;
        activeChatSubscriberCount = Math.max(0, activeChatSubscriberCount - 1);
        if (activeChatSubscriberCount === 0) {
          activeChatSyncSessionId += 1;
          clearActiveChatReconnectTimer();
          const stop = activeChatStopWatch;
          activeChatStopWatch = null;
          stop?.();
        }
      };
    },

    loadSummaries: async () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        return [];
      }
      try {
        const list = normalizeSummaryList(await port.listSummaries());
        set({ summaries: list });
        return list;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return get().summaries;
      }
    },

    loadFolders: async () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        return [];
      }
      try {
        const list = (await port.listFolders()) ?? [];
        set({ folders: list });
        return list;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return get().folders;
      }
    },

    selectConversation: async (conversationId) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable() || !conversationId) {
        return;
      }

      const switching = get().activeConversationId !== conversationId;
      if (switching) {
        closeOpenArtifactPreview();
      }
      set((s) => ({
        activeConversationId: conversationId,
        isLoadingConversation: true,
        chatActionError: null,
        arenaModeEnabled: false,
        activeArenaSession: null,
        replyVersionPreviews: switching ? {} : s.replyVersionPreviews,
        pendingConfirmation:
          switching ? null : s.pendingConfirmation,
      }));

      try {
        const conv = await port.readConversation(conversationId);
        const state = get();
        if (state.activeConversationId !== conversationId) {
          return;
        }
        const merged = mergeConversationProjection(
          switching ? [] : state.messageIds,
          switching ? {} : state.messagesById,
          conv,
          state.liveByConversationId[conversationId],
        );
        set((s) => ({
          activeSummary: merged.summary,
          messageIds: merged.messageIds,
          messagesById: merged.messagesById,
          knownSystemPrompts: {
            ...s.knownSystemPrompts,
            [conversationId]: conv.systemPrompt ?? "",
          },
          isLoadingConversation: false,
        }));
      } catch (err) {
        set({
          isLoadingConversation: false,
          chatActionError: describeChatError(err),
        });
      }
    },

    createConversation: async (webSearch, systemPrompt) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      set({ chatActionError: null, chatInfoNotice: null });
      try {
        const created = normalizeSummaryTitle(
          await port.createConversation(webSearch, systemPrompt.trim()),
        );
        const list = normalizeSummaryList(
          await port.listSummaries().catch(() => [
            created,
            ...get().summaries,
          ]),
        );
        set((s) => ({
          summaries: list.length > 0 ? list : [created],
          activeConversationId: created.id,
          activeSummary: created,
          knownSystemPrompts: {
            ...s.knownSystemPrompts,
            [created.id]: systemPrompt.trim(),
          },
          messageIds: [],
          messagesById: {},
          pendingConfirmation: null,
          matchedConversationIds: null,
          searchQuery: "",
        }));
        return created;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return null;
      }
    },

    renameConversation: async (conversationId, version, title) => {
      const port = getChatBridgeClient();
      const trimmed = title.trim();
      if (!trimmed) {
        set({ chatActionError: describeChatError("invalidChatInput") });
        return false;
      }
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({ chatActionError: null });
      try {
        const nextVersion = await port.rename(
          { conversationId, version },
          trimmed,
        );
        set((s) => ({
          summaries: s.summaries.map((item) =>
            item.id === conversationId
              ? {
                  ...item,
                  title: trimmed,
                  placeholder: false,
                  version: nextVersion || item.version,
                }
              : item,
          ),
          activeSummary:
            s.activeSummary?.id === conversationId
              ? {
                  ...s.activeSummary,
                  title: trimmed,
                  placeholder: false,
                  version: nextVersion || s.activeSummary.version,
                }
              : s.activeSummary,
          pendingConfirmation:
            s.pendingConfirmation?.conversationId === conversationId
              ? null
              : s.pendingConfirmation,
        }));
        return true;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return false;
      }
    },

    deleteConversation: async (conversationId, version) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({ chatActionError: null });
      try {
        await port.delete({ conversationId, version });
        closeArtifactPreviewForDeletedConversation(conversationId);
        const deletedPrefix = `chat:${conversationId}:`;
        for (const [key, stopDelta] of activeDeltaStreamStops.entries()) {
          if (key.startsWith(deletedPrefix)) {
            stopDelta();
          }
        }
        const remaining = get().summaries.filter((s) => s.id !== conversationId);
        const wasActive = get().activeConversationId === conversationId;
        const nextActiveId = wasActive ? (remaining[0]?.id ?? null) : get().activeConversationId;

        const queuedForDeleted = get().messageQueueByConv[conversationId] ?? [];
        const deletedAttachmentIds = queuedForDeleted.flatMap((item) =>
          item.attachments.map((h) => h.handleId),
        );
        if (deletedAttachmentIds.length > 0) {
          pinAttachmentLeasesBestEffort(deletedAttachmentIds, false, true);
        }

        set((s) => {
          const nextLive = { ...s.liveByConversationId };
          const nextReceipts = { ...s.activeReceiptsByConv };
          const nextQueues = { ...s.messageQueueByConv };
          const nextPaused = { ...s.pausedQueueByConv };
          delete nextLive[conversationId];
          delete nextReceipts[conversationId];
          delete nextQueues[conversationId];
          delete nextPaused[conversationId];
          return {
            summaries: remaining,
            matchedConversationIds: s.matchedConversationIds
              ? s.matchedConversationIds.filter((id) => id !== conversationId)
              : null,
            liveByConversationId: nextLive,
            activeReceiptsByConv: nextReceipts,
            messageQueueByConv: nextQueues,
            pausedQueueByConv: nextPaused,
            pendingConfirmation:
              s.pendingConfirmation?.conversationId === conversationId
                ? null
                : s.pendingConfirmation,
            activeConversationId: nextActiveId,
            activeSummary: wasActive ? null : s.activeSummary,
            messageIds: wasActive ? [] : s.messageIds,
            messagesById: wasActive ? {} : s.messagesById,
            replyVersionPreviews: wasActive ? {} : s.replyVersionPreviews,
          };
        });

        if (wasActive && nextActiveId) {
          await get().selectConversation(nextActiveId);
        }
        return true;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return false;
      }
    },

    setPinned: async (conversationId, version, pinned) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({ chatActionError: null });
      try {
        const nextVersion = await port.setPinned({ conversationId, version }, pinned);
        const refreshed = await port
          .listSummaries()
          .then((res) => normalizeSummaryList(res))
          .catch(() => null);
        set((s) => {
          const patch = (item: ChatSummary): ChatSummary => ({
            ...item,
            pinned,
            version: nextVersion || item.version,
          });
          const nextSummaries =
            refreshed ??
            s.summaries.map((item) => (item.id === conversationId ? patch(item) : item));
          const activeMatch =
            s.activeSummary?.id === conversationId
              ? (nextSummaries.find((item) => item.id === conversationId) ??
                patch(s.activeSummary))
              : s.activeSummary;
          return {
            summaries: nextSummaries,
            activeSummary: activeMatch,
          };
        });
        return true;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        const raw = err instanceof Error ? err.message : String(err ?? "");
        if (raw.includes("conflict")) {
          void get().resyncChatWorkspace();
        }
        return false;
      }
    },

    createFolder: async (name) => {
      const port = getChatBridgeClient();
      const trimmed = name.trim();
      if (!trimmed) {
        set({ chatActionError: describeChatError("invalidChatInput") });
        return null;
      }
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      set({ isMutatingFolder: true, chatActionError: null });
      try {
        const created = await port.createFolder(trimmed);
        const refreshed = await port.listFolders().catch(() => [...get().folders, created]);
        set({
          isMutatingFolder: false,
          folders: refreshed ?? [created],
        });
        return created;
      } catch (err) {
        set({
          isMutatingFolder: false,
          chatActionError: describeChatError(err),
        });
        return null;
      }
    },

    renameFolder: async (id, name) => {
      const port = getChatBridgeClient();
      const trimmed = name.trim();
      if (!trimmed) {
        set({ chatActionError: describeChatError("invalidChatInput") });
        return false;
      }
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({ isMutatingFolder: true, chatActionError: null });
      try {
        const updated = await port.renameFolder(id, trimmed);
        const refreshed = await port.listFolders().catch(() => null);
        set((s) => ({
          isMutatingFolder: false,
          folders:
            refreshed ??
            s.folders.map((folder) => (folder.id === id ? updated : folder)),
        }));
        return true;
      } catch (err) {
        set({
          isMutatingFolder: false,
          chatActionError: describeChatError(err),
        });
        return false;
      }
    },

    deleteFolder: async (id) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({ isMutatingFolder: true, chatActionError: null });
      try {
        await port.deleteFolder(id);
        const [foldersRes, summariesRes] = await Promise.allSettled([
          port.listFolders(),
          port.listSummaries(),
        ]);
        set((s) => {
          const nextFolders =
            foldersRes.status === "fulfilled"
              ? (foldersRes.value ?? [])
              : s.folders.filter((folder) => folder.id !== id);
          const nextSummaries =
            summariesRes.status === "fulfilled"
              ? normalizeSummaryList(summariesRes.value)
              : s.summaries.map((item) =>
                  item.folderId === id ? { ...item, folderId: "" } : item,
                );
          const nextActive = s.activeSummary
            ? (nextSummaries.find((item) => item.id === s.activeSummary!.id) ??
              (s.activeSummary.folderId === id
                ? { ...s.activeSummary, folderId: "" }
                : s.activeSummary))
            : null;
          return {
            isMutatingFolder: false,
            folders: nextFolders,
            summaries: nextSummaries,
            activeSummary: nextActive,
          };
        });
        return true;
      } catch (err) {
        set({
          isMutatingFolder: false,
          chatActionError: describeChatError(err),
        });
        return false;
      }
    },

    moveToFolder: async (conversationId, version, folderId) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({ chatActionError: null });
      try {
        const nextVersion = await port.moveToFolder(
          { conversationId, version },
          folderId,
        );
        const refreshed = await port
          .listSummaries()
          .then((res) => normalizeSummaryList(res))
          .catch(() => null);
        set((s) => {
          const patch = (item: ChatSummary): ChatSummary => ({
            ...item,
            folderId,
            version: nextVersion || item.version,
          });
          const nextSummaries =
            refreshed ??
            s.summaries.map((item) => (item.id === conversationId ? patch(item) : item));
          const nextActive =
            s.activeSummary?.id === conversationId
              ? (nextSummaries.find((item) => item.id === conversationId) ??
                patch(s.activeSummary))
              : s.activeSummary;
          return {
            summaries: nextSummaries,
            activeSummary: nextActive,
          };
        });
        return true;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        const raw = err instanceof Error ? err.message : String(err ?? "");
        if (raw.includes("conflict")) {
          void get().resyncChatWorkspace();
        }
        return false;
      }
    },

    updateConversationSettings: async (systemPrompt, webSearch) => {
      const port = getChatBridgeClient();
      const summary = get().activeSummary;
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      if (!summary) {
        set({ chatActionError: "请先选择或新建一个对话" });
        return false;
      }
      const conversationId = summary.id;
      const prompt = systemPrompt.trim();
      set({ isUpdatingSettings: true, chatActionError: null });
      try {
        const nextVersion = await port.updateConversationSettings(
          { conversationId, version: summary.version },
          prompt,
          webSearch,
        );
        const patch = (item: ChatSummary): ChatSummary => ({
          ...item,
          webSearch,
          version: nextVersion || item.version,
        });
        set((s) => ({
          isUpdatingSettings: false,
          summaries: s.summaries.map((item) =>
            item.id === conversationId ? patch(item) : item,
          ),
          activeSummary:
            s.activeSummary?.id === conversationId
              ? patch(s.activeSummary)
              : s.activeSummary,
          knownSystemPrompts: {
            ...s.knownSystemPrompts,
            [conversationId]: prompt,
          },
          pendingConfirmation:
            s.pendingConfirmation?.conversationId === conversationId
              ? null
              : s.pendingConfirmation,
        }));
        return true;
      } catch (err) {
        set({ isUpdatingSettings: false, chatActionError: describeChatError(err) });
        const raw = err instanceof Error ? err.message : String(err ?? "");
        if (raw.includes("conflict")) {
          void get().resyncChatWorkspace();
        }
        return false;
      }
    },

    setWebSearch: async (enabled) => {
      const port = getChatBridgeClient();
      const summary = get().activeSummary;
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      if (!summary) {
        set({ pendingNewWebSearch: enabled });
        return true;
      }
      const conversationId = summary.id;
      set({ isUpdatingSettings: true, chatActionError: null });
      try {
        const nextVersion = await port.setWebSearch(
          { conversationId, version: summary.version },
          enabled,
        );
        const patch = (item: ChatSummary): ChatSummary => ({
          ...item,
          webSearch: enabled,
          version: nextVersion || item.version,
        });
        set((s) => ({
          isUpdatingSettings: false,
          summaries: s.summaries.map((item) =>
            item.id === conversationId ? patch(item) : item,
          ),
          activeSummary:
            s.activeSummary?.id === conversationId
              ? patch(s.activeSummary)
              : s.activeSummary,
          pendingConfirmation:
            s.pendingConfirmation?.conversationId === conversationId
              ? null
              : s.pendingConfirmation,
        }));
        return true;
      } catch (err) {
        set({ isUpdatingSettings: false, chatActionError: describeChatError(err) });
        const raw = err instanceof Error ? err.message : String(err ?? "");
        if (raw.includes("conflict")) {
          void get().resyncChatWorkspace();
        }
        return false;
      }
    },

    selectReplyVersion: async (versionId) => {
      const port = getChatBridgeClient();
      const summary = get().activeSummary;
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      if (!summary || !versionId) {
        return false;
      }
      const conversationId = summary.id;
      set({ isSelectingVersion: true, chatActionError: null });
      try {
        await port.selectReplyVersion(
          { conversationId, version: summary.version },
          versionId,
        );
        const [convRes, summariesRes] = await Promise.allSettled([
          port.readConversation(conversationId),
          port.listSummaries(),
        ]);
        const latest = get();
        const updates: Partial<ChatStoreState> = {
          isSelectingVersion: false,
        };
        if (summariesRes.status === "fulfilled") {
          updates.summaries = normalizeSummaryList(summariesRes.value);
        }
        if (
          convRes.status === "fulfilled" &&
          latest.activeConversationId === conversationId
        ) {
          const merged = mergeConversationProjection(
            latest.messageIds,
            latest.messagesById,
            convRes.value,
            latest.liveByConversationId[conversationId],
          );
          updates.activeSummary = merged.summary;
          updates.messageIds = merged.messageIds;
          updates.messagesById = merged.messagesById;
          updates.knownSystemPrompts = {
            ...latest.knownSystemPrompts,
            [conversationId]: convRes.value.systemPrompt ?? "",
          };
          updates.replyVersionPreviews = {};
        }
        set(updates);
        if (convRes.status === "fulfilled" && updates.messagesById) {
          closeArtifactPreviewIfVersionMissing(conversationId, updates.messagesById);
        }
        return true;
      } catch (err) {
        set({
          isSelectingVersion: false,
          chatActionError: describeChatError(err),
        });
        const raw = err instanceof Error ? err.message : String(err ?? "");
        if (raw.includes("conflict")) {
          void get().resyncChatWorkspace();
        }
        return false;
      }
    },

    previewReplyVersion: async (messageId, versionId, index) => {
      const port = getChatBridgeClient();
      const conversationId = get().activeConversationId;
      if (!conversationId || !messageId || !versionId) {
        return false;
      }
      if (versionId === messageId) {
        get().clearReplyVersionPreview(messageId);
        return true;
      }
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({ chatActionError: null });
      try {
        const archived = await port.readReplyVersion(conversationId, versionId);
        if (get().activeConversationId !== conversationId) {
          return false;
        }
        set((s) => ({
          replyVersionPreviews: {
            ...s.replyVersionPreviews,
            [messageId]: {
              versionId,
              index,
              message: archived,
            },
          },
        }));
        return true;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return false;
      }
    },

    clearReplyVersionPreview: (messageId) => {
      if (!messageId) {
        set({ replyVersionPreviews: {} });
        return;
      }
      set((s) => {
        if (!(messageId in s.replyVersionPreviews)) {
          return s;
        }
        const next = { ...s.replyVersionPreviews };
        delete next[messageId];
        return { replyVersionPreviews: next };
      });
    },

    setPendingNewWebSearch: (webSearch) => {
      set({ pendingNewWebSearch: webSearch });
    },

    setWebSearchMode: (mode) => {
      set({ webSearchMode: normalizeWebSearchMode(mode) });
    },

    refreshWebSearchMode: async () => {
      const webPort = getWebSearchBridgeClient();
      if (!webPort.isAvailable()) {
        return get().webSearchMode;
      }
      try {
        const cfg = await webPort.getConfig();
        const mode = normalizeWebSearchMode(cfg.mode);
        set({ webSearchMode: mode });
        return mode;
      } catch {
        return get().webSearchMode;
      }
    },

    setPendingNewSystemPrompt: (systemPrompt) => {
      set({ pendingNewSystemPrompt: systemPrompt });
    },

    startNewConversationDraft: () => {
      closeOpenArtifactPreview();
      set({
        activeConversationId: null,
        activeSummary: null,
        messageIds: [],
        messagesById: {},
        replyVersionPreviews: {},
        isLoadingConversation: false,
        pendingConfirmation: null,
        arenaModeEnabled: false,
        activeArenaSession: null,
        chatActionError: null,
        chatInfoNotice: null,
      });
    },

    searchConversations: async (query) => {
      const port = getChatBridgeClient();
      set({ searchQuery: query });
      const trimmed = query.trim();
      if (!trimmed) {
        set({ matchedConversationIds: null, isSearchingConversations: false });
        return;
      }
      if (!port.isAvailable()) {
        return;
      }
      set({ isSearchingConversations: true, chatActionError: null });
      try {
        const ids = await port.searchConversations(trimmed);
        if (get().searchQuery === query) {
          set({
            matchedConversationIds: ids ?? [],
            isSearchingConversations: false,
          });
        }
      } catch (err) {
        set({
          isSearchingConversations: false,
          chatActionError: describeChatError(err),
        });
      }
    },

    queryConversationIdsOnly: async (query) => {
      const port = getChatBridgeClient();
      const trimmed = query.trim();
      if (!trimmed || !port.isAvailable()) {
        return [];
      }
      return (await port.searchConversations(trimmed)) ?? [];
    },

    refreshInferenceState: async () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        return null;
      }
      try {
        return await readInference(inferenceAction);
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return null;
      }
    },

    discoverInferenceKeys: async () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const action = ++inferenceAction;
      set({
        ...idleInference,
        isDiscoveringKeys: true,
        chatActionError: null,
        chatInfoNotice: null,
        pendingConfirmation: null,
      });
      try {
        const choices = await port.discoverInferenceKeys();
        if (!(await readInference(action)) || action !== inferenceAction) return null;
        const options = choices.options ?? [];
        let notice: string;
        if (choices.selected) {
          notice = "已绑定唯一可用对话调用密钥，正在同步模型目录";
        } else if (options.length > 0) {
          notice = `发现 ${options.length} 个可用对话调用密钥，请根据提示选择`;
        } else {
          notice = "当前服务未返回可用的对话调用密钥";
        }
        set({
          chatInfoNotice: notice,
        });
        return choices;
      } catch (err) {
        if (action !== inferenceAction) return null;
        set({
          chatActionError: describeChatError(err),
        });
        return null;
      } finally {
        if (action === inferenceAction) set({ isDiscoveringKeys: false });
      }
    },

    selectInferenceKey: async (optionId) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable() || !optionId) {
        return false;
      }
      const action = ++inferenceAction;
      set({
        ...idleInference,
        isSelectingKey: true,
        chatActionError: null,
        chatInfoNotice: null,
        pendingConfirmation: null,
      });
      try {
        await port.selectInferenceKey(optionId);
        if (!(await readInference(action)) || action !== inferenceAction) return false;
        set({ chatInfoNotice: "对话调用密钥已绑定，正在同步模型目录" });
        return true;
      } catch (err) {
        if (action !== inferenceAction) return false;
        set({
          chatActionError: describeChatError(err),
        });
        return false;
      } finally {
        if (action === inferenceAction) set({ isSelectingKey: false });
      }
    },

    refreshModels: async () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const action = ++inferenceAction;
      const binding = get().inferenceState;
      set({
        ...idleInference,
        isRefreshingModels: true,
        chatActionError: null,
        chatInfoNotice: null,
        pendingConfirmation: null,
      });
      try {
        await port.refreshModels();
        const inf = await readInference(action);
        if (!inf || action !== inferenceAction || inf.epoch !== binding.epoch || inf.credentialRevision !== binding.credentialRevision) return null;
        const models = inf.models;
        set({
          chatInfoNotice:
            models.length > 0
              ? `已同步 ${models.length} 个可用模型`
              : "模型目录为空",
        });
        return models;
      } catch (err) {
        if (action !== inferenceAction) return null;
        if (!(err instanceof Error && err.message === "inferenceUnsynced")) await readInference(action).catch(() => null);
        const current = get().inferenceState;
        if (action !== inferenceAction || current.epoch !== binding.epoch || current.credentialRevision !== binding.credentialRevision) return null;
        set({
          chatActionError: describeChatError(err),
        });
        return null;
      } finally {
        if (action === inferenceAction) set({ isRefreshingModels: false });
      }
    },

    selectModel: async (modelId, effort) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable() || !modelId) {
        return false;
      }
      const action = ++inferenceAction;
      set({
        ...idleInference,
        isSelectingModel: true,
        chatActionError: null,
        pendingConfirmation: null,
      });
      try {
        await port.selectModel(modelId, effort);
        return Boolean(await readInference(action));
      } catch (err) {
        if (action !== inferenceAction) return false;
        set({
          chatActionError: describeChatError(err),
        });
        return false;
      } finally {
        if (action === inferenceAction) set({ isSelectingModel: false });
      }
    },

    sendMessage: (text, attachments) => executeCommand("send", "", text, attachments),

    editAndResendMessage: (messageId, text, attachments) =>
      executeCommand("edit", messageId, text, attachments),

    regenerateMessage: (assistantMessageId) =>
      executeCommand("regenerate", assistantMessageId, ""),

    continueMessage: (assistantMessageId) =>
      executeCommand("continue", assistantMessageId, ""),

    enqueueMessage: (conversationId, text, attachments = []) => {
      if (!conversationId) {
        return false;
      }
      const trimmed = text.trim();
      if (!trimmed && attachments.length === 0) {
        return false;
      }
      const current = get().messageQueueByConv[conversationId] ?? [];
      if (current.length >= MESSAGE_QUEUE_MAX) {
        set({ chatActionError: `待发送队列已满（每个对话最多 ${MESSAGE_QUEUE_MAX} 条）` });
        return false;
      }
      const port = getChatBridgeClient();
      const canPinInHost =
        port.isAvailable() && typeof port.pinQueuedAttachments === "function";
      const attachmentIds = attachments.map((h) => h.handleId).filter(Boolean);
      if (attachmentIds.length > 0) {
        pinAttachmentLeasesBestEffort(attachmentIds, true);
      }
      queuedMessageCounter += 1;
      const item: QueuedMessage = {
        id: `queued-${queuedMessageCounter}`,
        text: trimmed,
        attachments: [...attachments],
        createdAt: Date.now(),
        pinnedInQueue: canPinInHost && attachmentIds.length > 0,
      };
      set((s) => ({
        messageQueueByConv: {
          ...s.messageQueueByConv,
          [conversationId]: [...(s.messageQueueByConv[conversationId] ?? []), item],
        },
        chatActionError: null,
      }));
      return true;
    },

    removeQueuedMessage: (conversationId, itemId, options) => {
      const existingList = get().messageQueueByConv[conversationId];
      const removedItem = existingList?.find((item) => item.id === itemId);
      if (removedItem && removedItem.attachments.length > 0) {
        const ids = removedItem.attachments.map((h) => h.handleId).filter(Boolean);
        pinAttachmentLeasesBestEffort(
          ids,
          false,
          !options?.keepAttachmentLease,
        );
      }
      set((s) => {
        const list = s.messageQueueByConv[conversationId];
        if (!list) {
          return s;
        }
        const remaining = list.filter((item) => item.id !== itemId);
        const nextQueues = { ...s.messageQueueByConv };
        const nextPaused = { ...s.pausedQueueByConv };
        if (remaining.length > 0) {
          nextQueues[conversationId] = remaining;
        } else {
          delete nextQueues[conversationId];
          delete nextPaused[conversationId];
        }
        return {
          messageQueueByConv: nextQueues,
          pausedQueueByConv: nextPaused,
        };
      });
    },

    clearMessageQueue: (conversationId) => {
      const existingList = get().messageQueueByConv[conversationId] ?? [];
      const allAttachmentIds = existingList.flatMap((item) =>
        item.attachments.map((h) => h.handleId).filter(Boolean),
      );
      if (allAttachmentIds.length > 0) {
        pinAttachmentLeasesBestEffort(allAttachmentIds, false, true);
      }
      set((s) => {
        if (
          !(conversationId in s.messageQueueByConv) &&
          !(conversationId in s.pausedQueueByConv)
        ) {
          return s;
        }
        const nextQueues = { ...s.messageQueueByConv };
        const nextPaused = { ...s.pausedQueueByConv };
        delete nextQueues[conversationId];
        delete nextPaused[conversationId];
        return {
          messageQueueByConv: nextQueues,
          pausedQueueByConv: nextPaused,
        };
      });
    },

    pauseMessageQueue: (conversationId) => {
      set((s) => {
        if ((s.messageQueueByConv[conversationId]?.length ?? 0) === 0) {
          return s;
        }
        return {
          pausedQueueByConv: { ...s.pausedQueueByConv, [conversationId]: true },
        };
      });
    },

    resumeMessageQueue: async (conversationId) => {
      if (!conversationId) {
        return;
      }
      set((s) => {
        if (!(conversationId in s.pausedQueueByConv)) {
          return s;
        }
        const nextPaused = { ...s.pausedQueueByConv };
        delete nextPaused[conversationId];
        return { pausedQueueByConv: nextPaused, chatActionError: null };
      });
      await drainNextQueuedMessage(conversationId);
    },

    confirmPendingDecision: async () => {
      const port = getChatBridgeClient();
      const pending = get().pendingConfirmation;
      if (!pending || !port.isAvailable()) {
        return null;
      }
      set({
        isConfirmingDecision: true,
        chatActionError: null,
      });
      try {
        // Strictly pass ONLY the original conversationId and opaque confirmationId!
        const decision = await port.confirm(
          pending.conversationId,
          pending.confirmationId,
        );
        return await applyDecisionResult(
          pending.conversationId,
          pending.mode,
          decision,
        );
      } catch (err) {
        set({
          pendingConfirmation: null,
          isConfirmingDecision: false,
          chatActionError: describeChatError(err),
        });
        void get().refreshInferenceState();
        return null;
      }
    },

    cancelPendingDecision: () => {
      if (pendingConfirmationAttachmentIds.length > 0) {
        const toUnpin = [...pendingConfirmationAttachmentIds];
        pendingConfirmationAttachmentIds = [];
        pinAttachmentLeasesBestEffort(toUnpin, false, true);
      }
      set({
        pendingConfirmation: null,
        isConfirmingDecision: false,
      });
    },

    stopActiveGeneration: async (conversationId) => {
      const port = getChatBridgeClient();
      const targetConvId = conversationId ?? get().activeConversationId;
      if (!targetConvId || !port.isAvailable()) {
        return;
      }
      const live = get().liveByConversationId[targetConvId];
      const arenaLane = get().activeArenaSession?.lanes.find(
        (item) => item.conversationId === targetConvId,
      );
      const receipt = live
        ? { epoch: live.epoch, operationId: live.operationId }
        : (get().activeReceiptsByConv[targetConvId] ??
          (arenaLane
            ? { epoch: arenaLane.epoch, operationId: arenaLane.operationId }
            : undefined));
      if (!receipt || !receipt.operationId) {
        return;
      }
      try {
        await port.stopGeneration(receipt.epoch, receipt.operationId);
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
      }
    },

    setArenaModeEnabled: (enabled, preferredSecondModelId) => {
      set((s) => {
        if (!enabled) {
          return {
            arenaModeEnabled: false,
            activeArenaSession: null,
          };
        }
        const models = s.inferenceState.models;
        const primaryModel =
          s.arenaLaneSpecs[0].modelId ||
          s.inferenceState.modelId ||
          models[0]?.id ||
          "";
        const fallbackSecond =
          preferredSecondModelId ||
          models.find((m) => m.id !== primaryModel)?.id ||
          primaryModel;
        const secondaryModel =
          s.arenaLaneSpecs[1].modelId &&
          (preferredSecondModelId === undefined ||
            s.arenaLaneSpecs[1].modelId === preferredSecondModelId)
            ? s.arenaLaneSpecs[1].modelId
            : fallbackSecond;
        const currentEffort = s.inferenceState.effort || "automatic";
        const enteringFresh = !s.arenaModeEnabled && !s.activeArenaSession;
        const defaultNodeId = resolveDefaultArenaNodeId();
        return {
          arenaModeEnabled: true,
          arenaLaneSpecs: [
            {
              ...s.arenaLaneSpecs[0],
              nodeId: s.arenaLaneSpecs[0].nodeId || defaultNodeId,
              modelId: primaryModel,
              effort:
                enteringFresh || s.arenaLaneSpecs[0].effort === ""
                  ? currentEffort
                  : s.arenaLaneSpecs[0].effort,
            },
            {
              ...s.arenaLaneSpecs[1],
              nodeId: s.arenaLaneSpecs[1].nodeId || defaultNodeId,
              modelId: secondaryModel,
              effort:
                enteringFresh || s.arenaLaneSpecs[1].effort === ""
                  ? currentEffort
                  : s.arenaLaneSpecs[1].effort,
            },
          ],
        };
      });
    },

    setArenaLaneSpec: (lane, patch) => {
      set((s) => {
        const nextSpecs: [ArenaLaneSpec, ArenaLaneSpec] = [
          { ...s.arenaLaneSpecs[0] },
          { ...s.arenaLaneSpecs[1] },
        ];
        nextSpecs[lane] = { ...nextSpecs[lane], ...patch };
        return { arenaLaneSpecs: nextSpecs };
      });
    },

    startArenaSession: async (prompt, attachments, draftScope) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable() || typeof port.startArena !== "function") {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const trimmedPrompt = prompt.trim();
      if (!trimmedPrompt && (!attachments || attachments.length === 0)) {
        return null;
      }
      const state = get();
      if (
        state.isStartingArena ||
        state.activeArenaSession?.lanes.some(
          (lane) =>
            state.messagesById[lane.messageId]?.state === "streaming" ||
            Boolean(state.liveByConversationId[lane.conversationId]) ||
            Boolean(state.activeReceiptsByConv[lane.conversationId]?.operationId),
        )
      ) {
        return null;
      }
      const models = state.inferenceState.models;
      const primaryModel =
        state.arenaLaneSpecs[0].modelId ||
        state.inferenceState.modelId ||
        models[0]?.id ||
        "";
      const secondaryModel =
        state.arenaLaneSpecs[1].modelId ||
        models.find((m) => m.id !== primaryModel)?.id ||
        primaryModel;
      if (!primaryModel || !secondaryModel) {
        set({ chatActionError: describeChatError("modelRequired") });
        return null;
      }
      const defaultNodeId = resolveDefaultArenaNodeId();
      const lane0Spec: ArenaLaneSpec = {
        nodeId: state.arenaLaneSpecs[0].nodeId || defaultNodeId,
        modelId: primaryModel,
        effort: state.arenaLaneSpecs[0].effort || state.inferenceState.effort || "automatic",
        systemPrompt: state.arenaLaneSpecs[0].systemPrompt,
      };
      const lane1Spec: ArenaLaneSpec = {
        nodeId: state.arenaLaneSpecs[1].nodeId || defaultNodeId,
        modelId: secondaryModel,
        effort: state.arenaLaneSpecs[1].effort || state.inferenceState.effort || "automatic",
        systemPrompt: state.arenaLaneSpecs[1].systemPrompt,
      };

      set({
        isStartingArena: true,
        isSubmittingCommand: true,
        chatActionError: null,
        chatInfoNotice: null,
      });

      try {
        const res = await port.startArena({
          prompt: trimmedPrompt,
          systemPrompt: state.activeSummary
            ? state.knownSystemPrompts[state.activeSummary.id]
            : state.pendingNewSystemPrompt,
          webSearch: state.activeSummary
            ? state.activeSummary.webSearch
            : state.pendingNewWebSearch,
          ...(attachments && attachments.length > 0
            ? { attachments: [...attachments] }
            : {}),
          ...(draftScope ? { draftScope } : {}),
          lanes: [lane0Spec, lane1Spec],
        });

        const h0 = res.lanes[0];
        const h1 = res.lanes[1];
        if (!h0 || !h1) {
          throw new Error("invalidResponse");
        }

        const mkLaneState = (
          laneIdx: 0 | 1,
          handle: typeof h0,
        ): ActiveArenaLaneState => ({
          lane: laneIdx,
          arenaGroupId: res.arenaGroupId,
          conversationId: handle.conversationId,
          version: handle.version,
          messageId: handle.messageId,
          operationId: handle.operationId,
          epoch: handle.epoch,
          nodeId: handle.nodeId || DEFAULT_LOCAL_NODE_ID,
          modelId: handle.modelId,
          effort: handle.effort,
          streamKey: handle.streamKey,
        });

        const lane0 = mkLaneState(0, h0);
        const lane1 = mkLaneState(1, h1);
        const arenaSession: ActiveArenaSession = {
          arenaGroupId: res.arenaGroupId,
          prompt: trimmedPrompt,
          lanes: [lane0, lane1],
        };

        set((s) => {
          const nextMessagesById = { ...s.messagesById };
          const nextLive = { ...s.liveByConversationId };
          const nextReceipts = { ...s.activeReceiptsByConv };
          const nextSlices = { ...s.chatSlicesByNode };

          for (const lane of [lane0, lane1] as const) {
            const initialAssistant: ChatMessage = {
              ...createSynthesizedStreamingMessage(lane.messageId),
              modelId: lane.modelId,
            };
            nextMessagesById[lane.messageId] = initialAssistant;
            nextLive[lane.conversationId] = {
              conversationId: lane.conversationId,
              messageId: lane.messageId,
              operationId: lane.operationId,
              epoch: lane.epoch,
              version: lane.version,
              text: "",
              reasoning: "",
              usage: { ...EMPTY_TOKEN_COUNTS },
              steps: [],
            };
            nextReceipts[lane.conversationId] = {
              epoch: lane.epoch,
              operationId: lane.operationId,
            };
            const slice =
              nextSlices[lane.nodeId] ?? createInitialChatNodeSlice(lane.nodeId);
            nextSlices[lane.nodeId] = {
              ...slice,
              messagesById: {
                ...slice.messagesById,
                [lane.messageId]: initialAssistant,
              },
              liveByConversationId: {
                ...slice.liveByConversationId,
                [lane.conversationId]: nextLive[lane.conversationId]!,
              },
              activeReceiptsByConv: {
                ...slice.activeReceiptsByConv,
                [lane.conversationId]: nextReceipts[lane.conversationId]!,
              },
            };
          }

          return {
            arenaModeEnabled: true,
            activeArenaSession: arenaSession,
            isStartingArena: false,
            isSubmittingCommand: false,
            messagesById: nextMessagesById,
            liveByConversationId: nextLive,
            activeReceiptsByConv: nextReceipts,
            chatSlicesByNode: nextSlices,
          };
        });

        for (const handle of [h0, h1]) {
          if (handle.watermark) {
            get().seedChatStreamBaseline(handle.watermark);
          }
          if (typeof port.watchDelta === "function" && handle.streamKey) {
            get().subscribeChatDeltaStream(handle.streamKey, {
              nodeId: handle.nodeId || DEFAULT_LOCAL_NODE_ID,
              initialWatermark: handle.watermark,
            });
          }
        }

        void get().loadSummaries();
        return res;
      } catch (err) {
        set({
          isStartingArena: false,
          isSubmittingCommand: false,
          chatActionError: describeChatError(err),
        });
        return null;
      }
    },

    stopArenaLane: async (lane) => {
      const arena = get().activeArenaSession;
      if (!arena) {
        return;
      }
      const targetLane = arena.lanes[lane];
      if (!targetLane) {
        return;
      }
      await get().stopActiveGeneration(targetLane.conversationId);
    },

    exitArenaSession: async (focusConversationId) => {
      set({
        arenaModeEnabled: false,
        activeArenaSession: null,
      });
      if (focusConversationId) {
        await get().selectConversation(focusConversationId);
      }
    },

    inspectForkEligibility: async (traceId, sourceNodeId) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable() || typeof port.inspectForkEligibility !== "function") {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      try {
        return await port.inspectForkEligibility(traceId, sourceNodeId || DEFAULT_LOCAL_NODE_ID);
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return null;
      }
    },

    forkFromTrace: async (req) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable() || typeof port.forkFromTrace !== "function") {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      set({
        isForkingTrace: true,
        chatActionError: null,
        chatInfoNotice: null,
      });
      try {
        const res = await port.forkFromTrace(req);
        const frozenTools = (res.frozenTools ?? []).map((ft) => ({
          ...ft,
          frozen: true,
          readOnly: true,
        }));
        set((s) => ({
          isForkingTrace: false,
          arenaModeEnabled: false,
          activeArenaSession: null,
          forkNoticesByConv: {
            ...s.forkNoticesByConv,
            [res.conversationId]: {
              mode: res.mode,
              removedFeatures: [...(res.removedFeatures ?? [])],
              forkedAtCleanUserTurnBoundary: Boolean(
                res.forkedAtCleanUserTurnBoundary,
              ),
              frozenTools,
            },
          },
          chatInfoNotice:
            res.mode === "NormalizedArena" && (res.removedFeatures?.length ?? 0) > 0
              ? "已创建新分支对话（自动忽略当前模型不支持的参数）"
              : res.mode === "BlankPrefill"
                ? "已带入模型与思考设置并新建空白对话"
                : "已从该回复创建分支对话",
        }));

        if (res.modelId && get().inferenceState.bound) {
          void get().selectModel(
            res.modelId,
            (res.effort || get().inferenceState.effort || "automatic") as ChatEffort,
          );
        }

        await get().loadSummaries();
        await get().selectConversation(res.conversationId);
        useNavigationStore.getState().setActiveLens("studio");
        return res;
      } catch (err) {
        set({
          isForkingTrace: false,
          chatActionError: describeChatError(err),
        });
        return null;
      }
    },

    loadLibrary: async () => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        return null;
      }
      try {
        const lib = await port.getLibrary();
        const cloned = cloneLibrary(lib);
        set({
          library: cloned,
          libraryLoaded: true,
        });
        return cloned;
      } catch (err) {
        set({ chatActionError: describeChatError(err) });
        return null;
      }
    },

    saveLibrary: async (nextLibrary) => {
      const port = getChatBridgeClient();
      if (!port.isAvailable()) {
        set({ chatActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      set({
        isSavingLibrary: true,
        chatActionError: null,
        chatInfoNotice: null,
      });
      try {
        const payload = cloneLibrary(nextLibrary);
        await port.updateLibrary(payload);
        const refreshed = await port.getLibrary().catch(() => payload);
        set({
          isSavingLibrary: false,
          library: cloneLibrary(refreshed),
          libraryLoaded: true,
          chatInfoNotice: "记忆、技能与全局设定已保存",
        });
        return true;
      } catch (err) {
        set({
          isSavingLibrary: false,
          chatActionError: describeChatError(err),
        });
        return false;
      }
    },

    resetChatForTest: () => {
      inferenceAction++;
      activeChatSyncSessionId += 1;
      activeChatSubscriberCount = 0;
      clearActiveChatReconnectTimer();
      queuedMessageCounter = 0;
      drainingQueueConvIds.clear();
      for (const stopDelta of activeDeltaStreamStops.values()) {
        stopDelta();
      }
      activeDeltaStreamStops.clear();
      pendingConfirmationAttachmentIds = [];
      deltaBatcher.cancel();
      activeBatchMapRef = null;
      deltaBatcher = buildDeltaBatcher(defaultFrameBatcherClock);
      resyncCoordinator.reset();
      customLiveSnapshotFetcher = null;
      const currentViewGen = useNavigationStore.getState().viewGeneration;
      workingWatermarks = createStreamWatermarkTable(currentViewGen);
      const stop = activeChatStopWatch;
      activeChatStopWatch = null;
      stop?.();
      resetChatDraftsForTest();
      set({
        chatHostAvailable: false,
        chatHostBanner: null,
        chatInitialized: false,
        activeNodeId: DEFAULT_LOCAL_NODE_ID,
        viewGeneration: currentViewGen,
        streamWatermarks: workingWatermarks,
        chatSlicesByNode: {},
        deltaBatchCommitCount: 0,
        minAcceptedEpochRaw: "0",
        lastSyncedConnectionEpoch: "0",
        lastSyncedCredentialRevision: "0",
        chatWatermark: createSnapshotWatermark(),
        summaries: [],
        folders: [],
        isMutatingFolder: false,
        searchQuery: "",
        matchedConversationIds: null,
        isSearchingConversations: false,
        activeConversationId: null,
        activeSummary: null,
        pendingNewWebSearch: false,
        webSearchMode: "quick",
        pendingNewSystemPrompt: "",
        knownSystemPrompts: {},
        isUpdatingSettings: false,
        messageIds: [],
        messagesById: {},
        replyVersionPreviews: {},
        isSelectingVersion: false,
        isLoadingConversation: false,
        liveByConversationId: {},
        activeReceiptsByConv: {},
        messageQueueByConv: {},
        pausedQueueByConv: {},
        inferenceState: { ...INITIAL_INFERENCE_STATE },
        isDiscoveringKeys: false,
        isSelectingKey: false,
        isRefreshingModels: false,
        isSelectingModel: false,
        library: cloneLibrary(INITIAL_CHAT_LIBRARY),
        libraryLoaded: false,
        isSavingLibrary: false,
        arenaModeEnabled: false,
        arenaLaneSpecs: [
          { nodeId: "", modelId: "", effort: "" },
          { nodeId: "", modelId: "", effort: "" },
        ],
        activeArenaSession: null,
        isStartingArena: false,
        forkNoticesByConv: {},
        isForkingTrace: false,
        pendingConfirmation: null,
        isConfirmingDecision: false,
        isSubmittingCommand: false,
        chatActionError: null,
        chatInfoNotice: null,
      });
    },
  };
});

subscribeWebSearchConfig((cfg) => {
  const nextMode = normalizeWebSearchMode(cfg.mode);
  if (useChatStore.getState().webSearchMode !== nextMode) {
    useChatStore.setState({ webSearchMode: nextMode });
  }
});

useNavigationStore.subscribe((navState, prevNavState) => {
  if (navState.viewGeneration !== prevNavState.viewGeneration) {
    const observedNodeId = navState.getObservedNodeId();
    const chat = useChatStore.getState();
    if (observedNodeId !== chat.activeNodeId) {
      chat.setActiveChatNode(observedNodeId, navState.viewGeneration);
    } else if (chat.viewGeneration !== navState.viewGeneration) {
      chat.setActiveChatNode(chat.activeNodeId, navState.viewGeneration);
    }
  }
});
