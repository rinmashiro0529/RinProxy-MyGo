import { Activity, GitFork, Lock, ShieldOff } from "lucide-react";
import { useEffect, useState } from "react";
import type {
  ChatMessage,
  ForkEligibility,
  ForkFromTraceResult,
  ForkMode,
} from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import {
  type InspectorL0TraceData,
  type TraceGanttSpan,
  useInspectorStore,
} from "@/features/inspector";
import type { ChatEffort } from "@/lib/bridge-client";
import { inferModelProvider } from "@/lib/model-provider";
import { cn } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { useFleetStore } from "@/stores/fleet-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { DEFAULT_LOCAL_NODE_ID } from "@/stores/stream-watermark";
import {
  formatLatencyMs,
  hasAnyPerformance,
  hasAnyUsage,
} from "./message-details-card";

function parseSafeTokenInt(raw: string | undefined): number {
  if (!raw) {
    return 0;
  }
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) {
    return 0;
  }
  const num = Number(trimmed);
  return Number.isFinite(num) && num >= 0 ? Math.min(num, Number.MAX_SAFE_INTEGER) : 0;
}

export interface BuildInspectorTraceOptions {
  readonly messageId?: string;
  readonly nodeId?: string;
  readonly nodeName?: string;
  readonly metadataOnly?: boolean;
  readonly traceId?: string;
}

type MaybeGatewayTraceCarrier = { readonly traceId?: string };

/**
 * Extracts a genuine gateway trace ID from options / attempt / message.
 * In-process LocalRelay stamps X-Request-Id with the chat attempt ID;
 * never fabricates a gateway traceId out of message.id when attempts are empty.
 */
export function resolveMessageGatewayTraceId(
  message: ChatMessage,
  explicitTraceId?: string,
): string | null {
  const fromOption = explicitTraceId?.trim();
  if (fromOption) {
    return fromOption;
  }
  const lastAttempt = message.attempts[message.attempts.length - 1] as
    | (ChatMessage["attempts"][number] & MaybeGatewayTraceCarrier)
    | undefined;
  const fromAttempt =
    typeof lastAttempt?.traceId === "string" ? lastAttempt.traceId.trim() : "";
  if (fromAttempt) {
    return fromAttempt;
  }
  const msgWithTrace = message as ChatMessage & MaybeGatewayTraceCarrier;
  const fromMessage =
    typeof msgWithTrace.traceId === "string" ? msgWithTrace.traceId.trim() : "";
  if (fromMessage) {
    return fromMessage;
  }
  const fromAttemptId =
    typeof lastAttempt?.id === "string" ? lastAttempt.id.trim() : "";
  if (fromAttemptId) {
    return fromAttemptId;
  }
  return null;
}

const NO_GATEWAY_TRACE_REASON =
  "该回复未保存完整请求记录，仅支持沿用当前模型新建对话";

export function buildInspectorTraceFromMessage(
  message: ChatMessage,
  options?: BuildInspectorTraceOptions,
): InspectorL0TraceData {
  const lastAttempt = message.attempts[message.attempts.length - 1];
  const perf = message.performance ?? lastAttempt?.performance;
  const resolvedNodeId =
    options?.nodeId ||
    useChatStore.getState().activeNodeId ||
    DEFAULT_LOCAL_NODE_ID;
  const fleetNode = useFleetStore.getState().nodesById[resolvedNodeId];
  const isRemote = resolvedNodeId !== DEFAULT_LOCAL_NODE_ID;
  const metadataOnly =
    options?.metadataOnly ?? Boolean(fleetNode?.metadataOnly ?? isRemote);
  const resolvedNodeName =
    options?.nodeName ??
    fleetNode?.name ??
    (isRemote ? resolvedNodeId : "本机 :8317");
  const modelId = lastAttempt?.model || message.modelId || "unknown";
  const gatewayTraceId = resolveMessageGatewayTraceId(message, options?.traceId);
  const traceId = gatewayTraceId ?? "";
  const spanPrefix = gatewayTraceId || options?.messageId || message.id;

  const ttftMs =
    perf?.ttftMs !== undefined && Number.isFinite(perf.ttftMs) && perf.ttftMs >= 0
      ? Math.round(perf.ttftMs)
      : null;
  let totalDurationMs =
    perf?.durationMs !== undefined &&
    Number.isFinite(perf.durationMs) &&
    perf.durationMs >= 0
      ? Math.round(perf.durationMs)
      : null;
  if (
    totalDurationMs === null &&
    lastAttempt?.createdAt &&
    lastAttempt?.completedAt
  ) {
    const start = Number(lastAttempt.createdAt);
    const end = Number(lastAttempt.completedAt);
    if (Number.isFinite(start) && Number.isFinite(end) && end > start) {
      totalDurationMs = Math.round(end - start);
    }
  }

  const spans: TraceGanttSpan[] = [];
  let cursorMs = 0;
  if (ttftMs !== null && ttftMs > 0) {
    spans.push({
      id: `${spanPrefix}-ttft`,
      label: "首字响应",
      kind: "ttft",
      startMs: 0,
      durationMs: ttftMs,
    });
    cursorMs = ttftMs;
  }
  for (const step of message.toolSteps ?? []) {
    if (step.elapsedMs > 0) {
      const dur = Math.round(step.elapsedMs);
      spans.push({
        id: `${spanPrefix}-tool-${step.id}`,
        label: step.hostOrQuerySummary || "检索工具",
        kind: "tool",
        startMs: cursorMs,
        durationMs: dur,
      });
      cursorMs += dur;
    }
  }
  if (totalDurationMs !== null && totalDurationMs > cursorMs) {
    spans.push({
      id: `${spanPrefix}-gen`,
      label: "流式输出",
      kind: "generation",
      startMs: cursorMs,
      durationMs: totalDurationMs - cursorMs,
    });
  }

  const rawInput = parseSafeTokenInt(message.usage.input);
  const cacheRead = parseSafeTokenInt(message.usage.cacheRead);
  const cacheWrite = parseSafeTokenInt(message.usage.cacheWrite);
  const output = parseSafeTokenInt(message.usage.output);
  const reasoning = parseSafeTokenInt(message.usage.reasoning);
  const coldInput = Math.max(0, rawInput - cacheRead);

  const status =
    lastAttempt?.status && lastAttempt.status > 0
      ? lastAttempt.status
      : message.state === "failed"
        ? 500
        : 200;

  return {
    traceId,
    nodeId: resolvedNodeId,
    nodeName: resolvedNodeName,
    isRemote,
    metadataOnly,
    flightRecorderEligible: gatewayTraceId ? undefined : false,
    unavailableReason: gatewayTraceId ? undefined : NO_GATEWAY_TRACE_REASON,
    model: modelId,
    provider: inferModelProvider(modelId) ?? undefined,
    protocol: lastAttempt?.protocol || undefined,
    status,
    ttftMs,
    totalDurationMs,
    spans,
    tokens: {
      coldInput,
      cacheRead,
      cacheWrite,
      output,
      ...(reasoning > 0 ? { reasoning } : {}),
    },
  };
}

export interface ForkFromTraceControlsProps {
  readonly traceId: string;
  readonly sourceNodeId: string;
  readonly isMetadataOnly?: boolean;
  readonly defaultModel?: string;
  readonly unavailableReasonHint?: string;
  readonly onForked?: (result: ForkFromTraceResult) => void;
}

export function ForkFromTraceControls({
  traceId,
  sourceNodeId,
  isMetadataOnly = false,
  defaultModel = "",
  unavailableReasonHint,
  onForked,
}: ForkFromTraceControlsProps) {
  const isForkingTrace = useChatStore((s) => s.isForkingTrace);
  const trimmedTraceId = traceId.trim();
  const hasRealTraceId = Boolean(trimmedTraceId);
  const skipGatewayInspect = isMetadataOnly || !hasRealTraceId;

  const buildLocalBlankEligibility = (): ForkEligibility => ({
    traceId: trimmedTraceId,
    sourceNodeId,
    model: defaultModel,
    effort: "automatic",
    allowedModes: ["BlankPrefill"],
    exactWireAvailable: false,
    normalizedArenaAvailable: false,
    blankPrefillAvailable: true,
    unavailableCode: isMetadataOnly ? "remote_metadata_only" : "no_gateway_trace",
    unavailableReason:
      unavailableReasonHint ??
      (isMetadataOnly
        ? "远端服务器不保存请求正文，仅支持沿用当前模型新建对话"
        : NO_GATEWAY_TRACE_REASON),
    removedFeatures: [],
    requiresCleanUserTurnBoundary: false,
    cleanForkTurnIndex: -1,
    historicalTools: [],
  });

  const [loading, setLoading] = useState(!skipGatewayInspect);
  const [eligibility, setEligibility] = useState<ForkEligibility | null>(() =>
    skipGatewayInspect ? buildLocalBlankEligibility() : null,
  );
  const [selectedMode, setSelectedMode] = useState<ForkMode>(
    skipGatewayInspect ? "BlankPrefill" : "ExactWire",
  );

  useEffect(() => {
    if (skipGatewayInspect) {
      setEligibility({
        traceId: trimmedTraceId,
        sourceNodeId,
        model: defaultModel,
        effort: "automatic",
        allowedModes: ["BlankPrefill"],
        exactWireAvailable: false,
        normalizedArenaAvailable: false,
        blankPrefillAvailable: true,
        unavailableCode: isMetadataOnly ? "remote_metadata_only" : "no_gateway_trace",
        unavailableReason:
          unavailableReasonHint ??
          (isMetadataOnly
            ? "远端服务器不保存请求正文，仅支持沿用当前模型新建对话"
            : NO_GATEWAY_TRACE_REASON),
        removedFeatures: [],
        requiresCleanUserTurnBoundary: false,
        cleanForkTurnIndex: -1,
        historicalTools: [],
      });
      setSelectedMode("BlankPrefill");
      setLoading(false);
      return;
    }

    let cancelled = false;
    setLoading(true);
    void useChatStore
      .getState()
      .inspectForkEligibility(trimmedTraceId, sourceNodeId)
      .then((res) => {
        if (cancelled) {
          return;
        }
        const fallback: ForkEligibility = res ?? {
          traceId: trimmedTraceId,
          sourceNodeId,
          model: defaultModel,
          effort: "automatic",
          allowedModes: ["BlankPrefill"],
          exactWireAvailable: false,
          normalizedArenaAvailable: false,
          blankPrefillAvailable: true,
          unavailableCode: "unavailable",
          unavailableReason:
            unavailableReasonHint ??
            "未找到该回复的完整请求记录，仅支持沿用当前模型新建对话",
          removedFeatures: [],
          requiresCleanUserTurnBoundary: false,
          cleanForkTurnIndex: -1,
          historicalTools: [],
        };
        setEligibility(fallback);
        if (fallback.exactWireAvailable) {
          setSelectedMode("ExactWire");
        } else if (fallback.normalizedArenaAvailable) {
          setSelectedMode("NormalizedArena");
        } else {
          setSelectedMode("BlankPrefill");
        }
        setLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [
    defaultModel,
    isMetadataOnly,
    skipGatewayInspect,
    sourceNodeId,
    trimmedTraceId,
    unavailableReasonHint,
  ]);

  if (loading) {
    return (
      <div
        data-testid="fork-eligibility-loading"
        className="rounded-sm bg-subtle px-3 py-2 text-meta text-ink-muted"
      >
        正在检查可继续的对话上下文…
      </div>
    );
  }

  if (!eligibility) {
    return null;
  }

  const handleConfirmFork = async () => {
    if (!hasRealTraceId) {
      const store = useChatStore.getState();
      const targetModel = eligibility.model || defaultModel || "";
      const targetEffort = (eligibility.effort ||
        store.inferenceState.effort ||
        "automatic") as ChatEffort;
      store.startNewConversationDraft();
      if (targetModel && store.inferenceState.bound) {
        void store.selectModel(targetModel, targetEffort);
      }
      useChatStore.setState({
        chatInfoNotice: "已沿用当前模型开启新对话",
      });
      useNavigationStore.getState().setActiveLens("studio");
      onForked?.({
        conversationId: "",
        version: "0",
        mode: "BlankPrefill",
        modelId: targetModel,
        effort: targetEffort,
        removedFeatures: [],
        forkedAtCleanUserTurnBoundary: false,
        frozenTools: [],
        autoExecutedToolCount: 0,
      });
      return;
    }

    const result = await useChatStore.getState().forkFromTrace({
      traceId: trimmedTraceId,
      sourceNodeId,
      mode: selectedMode,
      targetModel: eligibility.model || defaultModel || undefined,
      targetEffort: eligibility.effort || undefined,
      useCleanUserTurnBoundary:
        selectedMode === "NormalizedArena" &&
        eligibility.requiresCleanUserTurnBoundary,
    });
    if (result) {
      onForked?.(result);
    }
  };

  const modes: ReadonlyArray<{
    readonly mode: ForkMode;
    readonly label: string;
    readonly desc: string;
    readonly available: boolean;
  }> = [
    {
      mode: "ExactWire",
      label: "带完整上下文继续",
      desc: "保留当前对话上下文与参数继续生成",
      available: eligibility.exactWireAvailable,
    },
    {
      mode: "NormalizedArena",
      label: "换其他模型对比",
      desc: "切换到其他模型重新回答，自动忽略不兼容参数",
      available: eligibility.normalizedArenaAvailable,
    },
    {
      mode: "BlankPrefill",
      label: "仅沿用当前模型新建对话",
      desc: "使用相同模型与系统设定开启新对话",
      available: eligibility.blankPrefillAvailable !== false,
    },
  ];

  return (
    <div data-testid="fork-from-trace-panel" className="space-y-3 text-meta">
      {eligibility.unavailableReason ? (
        <div
          data-testid="fork-unavailable-reason"
          role="status"
          className="flex items-start gap-2 rounded-sm border border-warn-line bg-warn-bg px-2.5 py-2 text-warn-ink"
        >
          <ShieldOff className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>{eligibility.unavailableReason}</span>
        </div>
      ) : null}

      <div role="radiogroup" aria-label="创建分支对话方式" className="space-y-1.5">
        {modes.map((item) => {
          const checked = selectedMode === item.mode;
          return (
            <button
              key={item.mode}
              type="button"
              role="radio"
              aria-checked={checked}
              disabled={!item.available || isForkingTrace}
              data-testid={`fork-mode-option-${item.mode}`}
              onClick={() => setSelectedMode(item.mode)}
              className={cn(
                "flex w-full flex-col items-start gap-0.5 rounded-sm border px-2.5 py-2 text-left transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:opacity-45",
                checked
                  ? "border-active-line bg-active-bg text-ink"
                  : "border-line bg-surface text-ink-secondary hover:bg-subtle",
              )}
            >
              <span className="font-medium text-ink">{item.label}</span>
              <span className="text-micro text-ink-muted">{item.desc}</span>
            </button>
          );
        })}
      </div>

      {selectedMode === "NormalizedArena" &&
      eligibility.removedFeatures.length > 0 ? (
        <div
          data-testid="fork-removed-features-notice"
          className="rounded-sm bg-subtle px-2.5 py-2 text-micro text-ink-secondary"
        >
          将自动忽略以下不兼容参数：{eligibility.removedFeatures.join("、")}
          {eligibility.requiresCleanUserTurnBoundary
            ? `（并从第 ${eligibility.cleanForkTurnIndex + 1} 轮用户消息处继续）`
            : ""}
        </div>
      ) : null}

      {eligibility.historicalTools.length > 0 ? (
        <div
          data-testid="fork-frozen-tools-preview"
          className="space-y-1 rounded-sm bg-subtle px-2.5 py-2"
        >
          <div className="flex items-center justify-between gap-2 text-micro font-medium text-ink">
            <span className="inline-flex items-center gap-1">
              <Lock className="h-3 w-3 shrink-0 text-ink-muted" aria-hidden="true" />
              历史搜索与工具记录将作为只读参考保留，不会重复执行
            </span>
            <Badge tone="neutral">{eligibility.historicalTools.length} 项</Badge>
          </div>
          <ul className="space-y-0.5 text-micro text-ink-muted font-mono">
            {eligibility.historicalTools.map((tool, idx) => (
              <li
                key={`${tool.callId}-${idx}`}
                data-testid={`fork-frozen-tool-${idx}`}
                className="truncate"
              >
                {tool.name || "tool"} ({tool.callId || `#${idx + 1}`})
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      <div className="flex justify-end">
        <Button
          size="xs"
          variant="primary"
          disabled={isForkingTrace}
          data-testid="fork-confirm-submit-btn"
          onClick={() => void handleConfirmFork()}
        >
          <GitFork className="h-3 w-3" aria-hidden="true" />
          创建分支对话
        </Button>
      </div>
    </div>
  );
}

export interface TraceMicroCapsuleProps {
  readonly message: ChatMessage;
  readonly messageId?: string;
  readonly conversationId?: string;
  readonly nodeId?: string;
  readonly triggerId?: string;
  readonly testId?: string;
  /** Suppress duplicate token fallback when a sibling usage pill already shows total tokens. */
  readonly hideTokenSummary?: boolean;
}

/**
 * Compact tabular-nums telemetry micro-capsule mounted on assistant replies.
 * Clicking opens the request detail panel while recording `triggerElementId`
 * so `Esc` inside the panel restores focus straight back to this capsule.
 */
export function TraceMicroCapsule({
  message,
  messageId,
  nodeId,
  triggerId,
  testId,
  hideTokenSummary = false,
}: TraceMicroCapsuleProps) {
  const [forkDialogOpen, setForkDialogOpen] = useState(false);

  const stableId = messageId ?? message.id;
  const isStreaming = message.state === "streaming";
  const lastAttempt = message.attempts[message.attempts.length - 1];
  const perf = message.performance ?? lastAttempt?.performance;
  const hasPerf = hasAnyPerformance(perf);
  const hasUsage = hasAnyUsage(message.usage);

  if (isStreaming || (!hasPerf && !hasUsage && message.attempts.length === 0)) {
    return null;
  }

  const ttftLabel = formatLatencyMs(perf?.ttftMs);
  const durationLabel = formatLatencyMs(perf?.durationMs);
  const rawInput = parseSafeTokenInt(message.usage.input);
  const cacheRead = parseSafeTokenInt(message.usage.cacheRead);
  const cacheWrite = parseSafeTokenInt(message.usage.cacheWrite);
  const totalTokens = parseSafeTokenInt(message.usage.total);
  const cacheDenom = Math.max(rawInput, cacheRead + cacheWrite);
  const cachePct =
    cacheRead > 0 && cacheDenom > 0
      ? Math.min(100, Math.round((cacheRead / cacheDenom) * 100))
      : null;

  const segments: string[] = [];
  if (ttftLabel) {
    segments.push(`首字 ${ttftLabel}`);
  }
  if (durationLabel) {
    segments.push(durationLabel);
  }
  if (cachePct !== null) {
    segments.push(`缓存 ${cachePct}%`);
  } else if (segments.length === 0 && !hideTokenSummary && totalTokens > 0) {
    segments.push(`${totalTokens.toLocaleString("en-US")} tokens`);
  } else if (segments.length === 0) {
    segments.push("请求详情");
  }

  const summaryText = segments.join(" · ");
  const domId = triggerId ?? `chat-trace-capsule-${stableId}`;
  const resolvedTestId = testId ?? `chat-trace-capsule-${stableId}`;

  const handleOpenInspector = () => {
    const traceData = buildInspectorTraceFromMessage(message, {
      messageId: stableId,
      nodeId,
    });
    useInspectorStore.getState().openWithEntry(
      {
        level: "L0",
        id: traceData.traceId || stableId,
        title: "请求详情",
        data: traceData,
      },
      { triggerElementId: domId },
    );
  };

  const tracePreview = forkDialogOpen
    ? buildInspectorTraceFromMessage(message, {
        messageId: stableId,
        nodeId,
      })
    : null;

  return (
    <span className="inline-flex items-center gap-0.5">
      <button
        id={domId}
        type="button"
        data-testid={resolvedTestId}
        aria-label={
          summaryText === "请求详情"
            ? "查看请求详情"
            : `查看请求详情：${summaryText}`
        }
        title="查看请求详情"
        onClick={handleOpenInspector}
        className="inline-flex min-h-6 h-6 items-center gap-1 rounded-full px-2 text-caption text-ink-muted transition-colors duration-[var(--dur-fast)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring metric-num"
      >
        <Activity className="h-3 w-3 shrink-0" aria-hidden="true" />
        <span>{summaryText}</span>
      </button>

      <button
        type="button"
        data-testid={`chat-trace-fork-btn-${stableId}`}
        aria-label="创建分支对话"
        title="创建分支对话"
        onClick={() => setForkDialogOpen(true)}
        className="inline-flex min-h-6 min-w-6 h-6 w-6 items-center justify-center rounded-full text-ink-muted transition-colors duration-[var(--dur-fast)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
      >
        <GitFork className="h-3 w-3" aria-hidden="true" />
      </button>

      {forkDialogOpen && tracePreview ? (
        <Dialog open onOpenChange={setForkDialogOpen}>
          <DialogContent
            title="创建分支对话"
            description="选择继续对话的方式，原对话内容将保持不变。"
            data-testid={`chat-trace-fork-dialog-${stableId}`}
          >
            <ForkFromTraceControls
              traceId={tracePreview.traceId}
              sourceNodeId={tracePreview.nodeId}
              isMetadataOnly={tracePreview.isRemote || tracePreview.metadataOnly}
              defaultModel={tracePreview.model}
              unavailableReasonHint={tracePreview.unavailableReason}
              onForked={() => setForkDialogOpen(false)}
            />
          </DialogContent>
        </Dialog>
      ) : null}
    </span>
  );
}
