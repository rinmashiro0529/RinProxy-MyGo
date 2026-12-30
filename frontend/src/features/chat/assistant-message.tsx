import {
  AlertCircle,
  Copy,
  FileText,
  Gauge,
  History,
  KeyRound,
  Play,
  RefreshCw,
  RotateCcw,
  Settings2,
} from "lucide-react";
import { type KeyboardEvent, useCallback, useMemo, useRef, useState } from "react";
import type { ChatAttempt, ChatMessage } from "@/bindings/system";
import { OfflineMarkdown } from "@/components/markdown/offline-markdown";
import { ProviderIcon } from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { ACTION_COPY } from "@/lib/copy";
import { inferModelProvider } from "@/lib/model-provider";
import { cn, copyText } from "@/lib/utils";
import {
  type ChatMessageFailureRecovery,
  describeMessageFailure,
  isMessageContinuable,
  resolveMessageFailureRecovery,
  useChatStore,
} from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { MessageActions, type MessageVersionControls } from "./message-actions";
import { hasAnyPerformance, hasAnyUsage, MessageDetailsCard } from "./message-details-card";
import { useNotifyMessageLayoutChange } from "./message-list";
import { MessageSources } from "./message-sources";
import { ReasoningBlock } from "./reasoning-block";
import { ToolSteps } from "./tool-steps";
import { TraceMicroCapsule } from "./trace-micro-capsule";

export interface MessageTypography {
  serif: boolean;
  fontSize: 14 | 15 | 16;
}

const EFFORT_NATURAL_LABELS: Readonly<Record<string, string>> = {
  automatic: "自动思考强度",
  off: "关闭思考强度",
  none: "关闭思考强度",
  minimal: "低思考强度",
  low: "低思考强度",
  medium: "中等思考强度",
  high: "高思考强度",
  xhigh: "超高思考强度",
  max: "最大思考强度",
};

const EFFORT_SHORT_LABELS: Readonly<Record<string, string>> = {
  automatic: "自动",
  off: "关闭",
  none: "关闭",
  minimal: "低强度",
  low: "低强度",
  medium: "中等强度",
  high: "高强度",
  xhigh: "超高强度",
  max: "最大强度",
};

function describeEffortResolution(
  lastAttempt: ChatAttempt | undefined,
  resolution: string,
): { label: string; detail: string } | null {
  const requested = lastAttempt?.requested || "";
  const applied = lastAttempt?.applied || "";
  const requestedLabel = EFFORT_SHORT_LABELS[requested] ?? (requested ? "指定档位" : "自动");
  if (lastAttempt?.omitted || resolution === "omitted") {
    return {
      label: "已自动关闭思考强度",
      detail: `档位已省略（请求 ${requestedLabel} → 已自动省略）`,
    };
  }
  const actual =
    applied && requested && applied !== requested
      ? applied
      : resolution && requested && resolution !== requested
        ? resolution
        : "";
  if (!actual || !(actual in EFFORT_NATURAL_LABELS)) {
    return null;
  }
  const actualLabel = EFFORT_SHORT_LABELS[actual] ?? EFFORT_NATURAL_LABELS[actual]!;
  const natural =
    actual === "off" || actual === "none"
      ? "已自动关闭思考强度"
      : `已自动切换为${EFFORT_NATURAL_LABELS[actual]}`;
  return {
    label: natural,
    detail: `档位已降级（请求 ${requestedLabel} → 实际 ${actualLabel}）`,
  };
}

/** Only a degraded / omitted effort is worth a badge; returns natural Chinese copy. */
export function formatEffortDegradation(
  lastAttempt: ChatAttempt | undefined,
  resolution: string,
): string | null {
  return describeEffortResolution(lastAttempt, resolution)?.label ?? null;
}

function estimateAttemptSeconds(attempt: ChatAttempt | undefined): number | null {
  if (!attempt?.createdAt || !attempt?.completedAt) {
    return null;
  }
  const start = Number(attempt.createdAt);
  const end = Number(attempt.completedAt);
  if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) {
    return null;
  }
  return Math.max(1, Math.round((end - start) / 1000));
}

function resolveRecoveryActionConfig(
  recovery: ChatMessageFailureRecovery,
  modelId: string,
): { label: string; icon: typeof KeyRound; onClick: () => void } | null {
  switch (recovery) {
    case "auth":
      return {
        label: "前往对话设置",
        icon: KeyRound,
        onClick: () => useNavigationStore.getState().openSettings("inference"),
      };
    case "rateLimit":
      return {
        label: "查看额度",
        icon: Gauge,
        onClick: () => {
          const provider = inferModelProvider(
            modelId || useChatStore.getState().inferenceState.modelId,
          );
          useNavigationStore.getState().jumpToQuotaFilter(provider ?? "");
        },
      };
    case "model":
      return {
        label: "切换模型",
        icon: RefreshCw,
        onClick: () => useNavigationStore.getState().requestModelPicker(),
      };
    case "service":
      return {
        label: "检查连接",
        icon: Settings2,
        onClick: () => useNavigationStore.getState().openSettings("connection"),
      };
    default:
      return null;
  }
}

/** Only `stopped` keeps a header badge; interrupted and failed replies get trailing notices. */
const STATE_BADGES: Readonly<Record<string, { label: string; tone: "warn" | "neutral" }>> = {
  stopped: { label: "已停止", tone: "neutral" },
};

export function AssistantMessage({
  message,
  conversationId,
  isTailMessage,
  isConversationBusy,
  typography,
  renderCount,
}: {
  message: ChatMessage;
  conversationId?: string;
  isTailMessage: boolean;
  isConversationBusy: boolean;
  typography: MessageTypography;
  renderCount: number;
}) {
  const notifyLayoutChange = useNotifyMessageLayoutChange();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const bodyRef = useRef<HTMLDivElement | null>(null);

  const toggleDetails = useCallback(() => {
    setDetailsOpen((v) => !v);
    notifyLayoutChange();
  }, [notifyLayoutChange]);

  const preview = useChatStore((s) => s.replyVersionPreviews[message.id]);
  const isSelectingVersion = useChatStore((s) => s.isSelectingVersion);

  const displayed = preview ? preview.message : message;
  const versions = message.versions;
  const hasMultipleVersions = Boolean(versions && versions.total > 1 && versions.ids.length > 1);

  const activeVersionIndex = useMemo(() => {
    if (!versions || versions.ids.length === 0) {
      return 0;
    }
    const idx = versions.ids.indexOf(message.id);
    if (idx >= 0) {
      return idx;
    }
    return Math.max(0, Math.min(versions.ids.length - 1, versions.current - 1));
  }, [message.id, versions]);

  const displayedVersionIndex = preview ? preview.index : activeVersionIndex;
  const totalVersions = versions ? Math.max(versions.total, versions.ids.length) : 1;

  const stepVersion = useCallback(
    (delta: -1 | 1) => {
      if (!versions || !hasMultipleVersions) {
        return;
      }
      const nextIndex = displayedVersionIndex + delta;
      if (nextIndex < 0 || nextIndex >= versions.ids.length) {
        return;
      }
      const targetId = versions.ids[nextIndex];
      if (!targetId) {
        return;
      }
      const store = useChatStore.getState();
      if (versions.selectable) {
        if (isConversationBusy || store.isSelectingVersion) {
          return;
        }
        void store.selectReplyVersion(targetId);
      } else {
        void store.previewReplyVersion(message.id, targetId, nextIndex);
      }
    },
    [displayedVersionIndex, hasMultipleVersions, isConversationBusy, message.id, versions],
  );

  const handleKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    const native = e.nativeEvent as globalThis.KeyboardEvent;
    if (native.isComposing || native.keyCode === 229) {
      return;
    }
    if (
      e.altKey &&
      !e.ctrlKey &&
      !e.metaKey &&
      !e.shiftKey &&
      (e.key === "ArrowLeft" || e.key === "ArrowRight")
    ) {
      if (hasMultipleVersions && versions?.selectable && !isConversationBusy) {
        e.preventDefault();
        e.stopPropagation();
        stepVersion(e.key === "ArrowLeft" ? -1 : 1);
      }
    }
  };

  const versionControls: MessageVersionControls | undefined =
    hasMultipleVersions && versions
      ? {
          current: displayedVersionIndex + 1,
          total: totalVersions,
          selectable: versions.selectable,
          isPreviewing: Boolean(preview),
          prevDisabled:
            displayedVersionIndex <= 0 ||
            (versions.selectable && (isConversationBusy || isSelectingVersion)),
          nextDisabled:
            displayedVersionIndex >= versions.ids.length - 1 ||
            (versions.selectable && (isConversationBusy || isSelectingVersion)),
          onPrev: () => stepVersion(-1),
          onNext: () => stepVersion(1),
          onReturnToActive: preview
            ? () => useChatStore.getState().clearReplyVersionPreview(message.id)
            : undefined,
        }
      : undefined;

  const lastAttempt = displayed.attempts[displayed.attempts.length - 1];
  const resolvedModelId = lastAttempt?.model || displayed.modelId || "";
  const effortResolution = describeEffortResolution(lastAttempt, displayed.resolution);
  const stateBadge = STATE_BADGES[displayed.state];
  const isStreaming = displayed.state === "streaming" && !preview;
  const isInterrupted = displayed.state === "interrupted";
  const hasFailure = displayed.state === "failed" || Boolean(displayed.failure);
  const canContinue = !preview && isMessageContinuable(message, isTailMessage);
  const hasToolSteps = (displayed.toolSteps?.length ?? 0) > 0;
  const hasDetails =
    displayed.attempts.length > 0 ||
    hasAnyUsage(displayed.usage) ||
    hasToolSteps ||
    hasAnyPerformance(displayed.performance) ||
    displayed.attempts.some((att) => hasAnyPerformance(att.performance));

  const recoveryCategory = hasFailure
    ? resolveMessageFailureRecovery(displayed.failure)
    : "none";
  const recoveryAction =
    isTailMessage && !preview && hasFailure
      ? resolveRecoveryActionConfig(recoveryCategory, resolvedModelId)
      : null;

  const getPlainText = () =>
    bodyRef.current?.innerText || bodyRef.current?.textContent || "";

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <article
          data-testid={`chat-message-${message.id}`}
          data-render-count={renderCount}
          data-role="assistant"
          data-reply-versions-readonly={
            hasMultipleVersions && !versions?.selectable ? "true" : undefined
          }
          onKeyDown={handleKeyDown}
          className="group space-y-2"
        >
          <header className="flex flex-wrap items-center gap-1.5 text-meta">
            <ProviderIcon modelId={resolvedModelId} size="xs" variant="bare" />
            <span className="font-medium text-ink-secondary">
              {resolvedModelId || "助手"}
            </span>
            {preview ? (
              <Badge tone="neutral" data-testid={`chat-message-preview-badge-${message.id}`}>
                历史版本 {displayedVersionIndex + 1}/{totalVersions}
              </Badge>
            ) : null}
            {stateBadge ? (
              <Badge tone={stateBadge.tone} data-testid={`chat-message-state-${message.id}`}>
                {stateBadge.label}
              </Badge>
            ) : null}
            {effortResolution ? (
              <Tooltip>
                <TooltipTrigger asChild>
                  <span className="inline-flex">
                    <Badge tone="warn" data-testid={`chat-effort-resolution-${message.id}`}>
                      {effortResolution.label}
                      <span className="sr-only"> · {effortResolution.detail}</span>
                    </Badge>
                  </span>
                </TooltipTrigger>
                <TooltipContent side="top">{effortResolution.detail}</TooltipContent>
              </Tooltip>
            ) : null}
            <span data-testid={`render-counter-${message.id}`} className="sr-only">
              渲染 #{renderCount}
            </span>
          </header>

          {displayed.reasoning ? (
            <ReasoningBlock
              testId={`chat-reasoning-${message.id}`}
              reasoning={displayed.reasoning}
              isStreaming={isStreaming && !displayed.text}
              dwellMs={180}
              durationSeconds={estimateAttemptSeconds(lastAttempt)}
            />
          ) : null}

          {!displayed.text && isStreaming ? (
            displayed.reasoning || hasToolSteps ? null : (
              <div
                data-testid={`chat-streaming-skeleton-${message.id}`}
                aria-label="正在生成回复"
                className="max-w-lg space-y-2 py-1.5"
              >
                <Skeleton className="h-3.5 w-[82%]" />
                <Skeleton className="h-3.5 w-[64%]" />
                <Skeleton className="h-3.5 w-[46%]" />
              </div>
            )
          ) : displayed.text ? (
            <div ref={bodyRef} className={cn("text-ink", typography.serif && "font-serif")}>
              <OfflineMarkdown
                content={displayed.text}
                isStreaming={isStreaming}
                conversationId={conversationId}
                messageId={displayed.id}
                readingSize={typography.fontSize}
              />
            </div>
          ) : null}

          <ToolSteps
            key={displayed.id}
            messageId={message.id}
            steps={displayed.toolSteps}
            isStreaming={displayed.state === "streaming"}
          />

          <MessageSources
            messageId={message.id}
            searchStatus={displayed.searchStatus}
            searchQuery={displayed.searchQuery}
            sources={displayed.sources ?? []}
            searchNote={displayed.searchNote}
          />

          {/* INV-020: an interrupted reply is never presented as completed. */}
          {isInterrupted && !hasFailure ? (
            canContinue ? (
              <div
                data-testid={`chat-message-interrupted-${message.id}`}
                className="flex flex-wrap items-center justify-between gap-2.5 rounded-md border border-warn-line bg-warn-bg px-3.5 py-2.5 text-meta text-warn-ink"
              >
                <div className="flex min-w-0 flex-1 items-start gap-2">
                  <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  <div className="min-w-0 flex-1 leading-relaxed">
                    回复被中断，已保留当前生成内容
                  </div>
                </div>
                <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                  <Button
                    size="xs"
                    variant="primary"
                    disabled={isConversationBusy}
                    data-testid={`chat-interrupted-continue-btn-${message.id}`}
                    onClick={() => void useChatStore.getState().continueMessage(message.id)}
                  >
                    <Play className="h-3 w-3" aria-hidden="true" />
                    {ACTION_COPY.continueGeneration}
                  </Button>
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={isConversationBusy}
                    data-testid={`chat-retry-btn-${message.id}`}
                    onClick={() => void useChatStore.getState().regenerateMessage(message.id)}
                  >
                    <RotateCcw className="h-3 w-3" aria-hidden="true" />
                    {ACTION_COPY.retry}
                  </Button>
                </div>
              </div>
            ) : (
              <div
                data-testid={`chat-message-interrupted-${message.id}`}
                className="flex flex-wrap items-center gap-1 text-meta text-ink-muted"
              >
                <span>回复被中断</span>
              </div>
            )
          ) : null}

          {hasFailure ? (
            <div
              data-testid={`chat-message-failure-${message.id}`}
              data-failure-kind={displayed.failure}
              data-recovery-kind={recoveryCategory}
              className={cn(
                "flex flex-wrap items-center justify-between gap-2.5 rounded-md border px-3.5 py-2.5 text-meta",
                canContinue
                  ? "border-warn-line bg-warn-bg text-warn-ink"
                  : "border-danger-line bg-danger-bg text-danger-ink",
              )}
            >
              <div className="flex min-w-0 flex-1 items-start gap-2">
                <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <div className="min-w-0 flex-1 leading-relaxed">
                  {describeMessageFailure(displayed.failure)}
                </div>
              </div>
              {isTailMessage && !preview ? (
                <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                  {recoveryAction ? (
                    <Button
                      size="xs"
                      variant="secondary"
                      data-testid={`chat-failure-recovery-btn-${message.id}`}
                      onClick={recoveryAction.onClick}
                    >
                      <recoveryAction.icon className="h-3 w-3" aria-hidden="true" />
                      {recoveryAction.label}
                    </Button>
                  ) : null}
                  {canContinue ? (
                    <Button
                      size="xs"
                      variant="primary"
                      disabled={isConversationBusy}
                      data-testid={`chat-continue-btn-${message.id}`}
                      onClick={() => void useChatStore.getState().continueMessage(message.id)}
                    >
                      <Play className="h-3 w-3" aria-hidden="true" />
                      {ACTION_COPY.continueGeneration}
                    </Button>
                  ) : null}
                  <Button
                    size="xs"
                    variant={canContinue ? "secondary" : "danger-outline"}
                    disabled={isConversationBusy}
                    data-testid={`chat-retry-btn-${message.id}`}
                    onClick={() => void useChatStore.getState().regenerateMessage(message.id)}
                    className={canContinue ? undefined : "bg-surface/60"}
                  >
                    <RotateCcw className="h-3 w-3" aria-hidden="true" />
                    {ACTION_COPY.retry}
                  </Button>
                </div>
              ) : null}
            </div>
          ) : null}

          <MessageActions
            message={displayed}
            messageId={message.id}
            isTailMessage={isTailMessage}
            hideRegenerate={isTailMessage && (hasFailure || (isInterrupted && canContinue))}
            canContinue={canContinue && !hasFailure && !isInterrupted}
            isConversationBusy={isConversationBusy}
            versionControls={versionControls}
            traceSlot={
              !preview ? (
                <TraceMicroCapsule
                  message={displayed}
                  messageId={message.id}
                  conversationId={conversationId}
                  hideTokenSummary={hasAnyUsage(displayed.usage)}
                />
              ) : undefined
            }
            getPlainText={getPlainText}
            onOpenDetails={toggleDetails}
          />

          {detailsOpen ? <MessageDetailsCard message={displayed} /> : null}
        </article>
      </ContextMenuTrigger>

      <ContextMenuContent>
        <ContextMenuItem
          disabled={!displayed.text}
          data-testid={`chat-ctx-copy-text-${message.id}`}
          onSelect={() => void copyText(getPlainText() || displayed.text)}
        >
          <Copy className="h-3.5 w-3.5" aria-hidden="true" />
          复制全文
        </ContextMenuItem>
        <ContextMenuItem
          disabled={!displayed.text}
          data-testid={`chat-ctx-copy-md-${message.id}`}
          onSelect={() => void copyText(displayed.text)}
        >
          <FileText className="h-3.5 w-3.5" aria-hidden="true" />
          复制 Markdown
        </ContextMenuItem>
        {!isStreaming && !preview ? (
          <ContextMenuItem
            disabled={isConversationBusy}
            data-testid={`chat-ctx-regenerate-${message.id}`}
            onSelect={() => void useChatStore.getState().regenerateMessage(message.id)}
          >
            <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
            重新生成
          </ContextMenuItem>
        ) : null}
        {canContinue ? (
          <ContextMenuItem
            disabled={isConversationBusy}
            data-testid={`chat-ctx-continue-${message.id}`}
            onSelect={() => void useChatStore.getState().continueMessage(message.id)}
          >
            <Play className="h-3.5 w-3.5" aria-hidden="true" />
            继续生成
          </ContextMenuItem>
        ) : null}
        <ContextMenuSeparator />
        <ContextMenuItem
          disabled={!hasDetails}
          data-testid={`chat-ctx-details-${message.id}`}
          onSelect={toggleDetails}
        >
          <History className="h-3.5 w-3.5" aria-hidden="true" />
          查看详情
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
}
