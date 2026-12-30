import {
  AlertCircle,
  ArrowDown,
  ArrowRight,
  Check,
  Copy,
  History,
  Square,
  Swords,
  X,
} from "lucide-react";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { ChatAttempt } from "@/bindings/system";
import { OfflineMarkdown } from "@/components/markdown/offline-markdown";
import { ProviderIcon } from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { cn, copyText } from "@/lib/utils";
import {
  type ActiveArenaLaneState,
  describeMessageFailure,
  useChatStore,
} from "@/stores/chat-store";
import { usePreferencesStore } from "@/stores/preferences-store";
import { formatEffortDegradation } from "./assistant-message";
import { chatEffortShortLabel, EffortSelector } from "./composer";
import { MessageDetailsCard } from "./message-details-card";
import { MessageSources } from "./message-sources";
import { formatFriendlyModelName, ModelSelector } from "./model-picker";
import { ReasoningBlock } from "./reasoning-block";
import { ToolSteps } from "./tool-steps";
import { TraceMicroCapsule } from "./trace-micro-capsule";

const ARENA_NEAR_BOTTOM_PX = 40;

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

interface ArenaLanePaneProps {
  readonly laneIndex: 0 | 1;
  readonly prompt: string;
  readonly activeLane: ActiveArenaLaneState | null;
}

function ArenaLanePane({
  laneIndex,
  prompt,
  activeLane,
}: ArenaLanePaneProps) {
  const models = useChatStore((s) => s.inferenceState.models);
  const isRefreshingModels = useChatStore((s) => s.isRefreshingModels);
  const isSelectingModel = useChatStore((s) => s.isSelectingModel);
  const spec = useChatStore((s) => s.arenaLaneSpecs[laneIndex]);
  const setArenaLaneSpec = useChatStore((s) => s.setArenaLaneSpec);
  const stopArenaLane = useChatStore((s) => s.stopArenaLane);
  const exitArenaSession = useChatStore((s) => s.exitArenaSession);

  const message = useChatStore((s) =>
    activeLane ? s.messagesById[activeLane.messageId] : undefined,
  );
  const hasLiveReceipt = useChatStore((s) =>
    activeLane
      ? Boolean(
          s.liveByConversationId[activeLane.conversationId] ||
            s.activeReceiptsByConv[activeLane.conversationId]?.operationId,
        )
      : false,
  );

  const serif = usePreferencesStore((s) => s.readingSerif);
  const fontSize = usePreferencesStore((s) => s.messageFontSize);

  const viewportRef = useRef<HTMLDivElement | null>(null);
  const contentRef = useRef<HTMLDivElement | null>(null);
  const pinnedRef = useRef(true);
  const copyTimerRef = useRef<number | null>(null);
  const [followTail, setFollowTail] = useState(true);
  const [copied, setCopied] = useState(false);
  const [detailsOpen, setDetailsOpen] = useState(false);

  const activeMessageKey = activeLane?.messageId ?? "";

  useEffect(() => {
    pinnedRef.current = true;
    setFollowTail(true);
    setCopied(false);
    setDetailsOpen(false);
    const el = viewportRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [activeMessageKey]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const scrollToBottom = useCallback(() => {
    const el = viewportRef.current;
    if (!el) {
      return;
    }
    el.scrollTop = el.scrollHeight;
    pinnedRef.current = true;
    setFollowTail(true);
  }, []);

  const handleViewportScroll = useCallback(() => {
    const el = viewportRef.current;
    if (!el) {
      return;
    }
    const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
    const near = distance <= ARENA_NEAR_BOTTOM_PX;
    if (near !== pinnedRef.current) {
      pinnedRef.current = near;
      setFollowTail(near);
    }
  }, []);

  const laneState = message?.state ?? (activeLane ? "streaming" : "idle");
  const isLaneStreaming =
    Boolean(activeLane) &&
    (message ? message.state === "streaming" : hasLiveReceipt);

  useEffect(() => {
    if (!pinnedRef.current) {
      return;
    }
    const el = viewportRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [
    isLaneStreaming,
    message?.reasoning,
    message?.text,
    message?.toolSteps?.length,
  ]);

  useEffect(() => {
    const content = contentRef.current;
    if (!content || typeof ResizeObserver === "undefined") {
      return;
    }
    const ro = new ResizeObserver(() => {
      if (pinnedRef.current && viewportRef.current) {
        viewportRef.current.scrollTop = viewportRef.current.scrollHeight;
      }
    });
    ro.observe(content);
    return () => ro.disconnect();
  }, [activeMessageKey]);

  const effectiveModelId = isLaneStreaming
    ? activeLane?.modelId || spec.modelId || models[0]?.id || ""
    : spec.modelId || activeLane?.modelId || models[0]?.id || "";
  const effectiveEffort = isLaneStreaming
    ? activeLane?.effort || spec.effort || "automatic"
    : spec.effort || activeLane?.effort || "automatic";
  const isStopped = message?.state === "stopped";
  const isInterrupted = message?.state === "interrupted";
  const isFailed =
    message?.state === "failed" || Boolean(message && message.failure);

  const lastAttempt = message?.attempts[message.attempts.length - 1];
  const effortDegradation = message
    ? formatEffortDegradation(lastAttempt, message.resolution)
    : null;
  const reasoningDurationSeconds = estimateAttemptSeconds(lastAttempt);

  const laneLabel = laneIndex === 0 ? "模型 A" : "模型 B";

  const handleCopy = () => {
    if (!message?.text) {
      return;
    }
    void copyText(message.text).then((ok) => {
      if (!ok) {
        return;
      }
      setCopied(true);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopied(false);
      }, 1500);
    });
  };

  return (
    <section
      aria-label={laneLabel}
      data-testid={`arena-lane-${laneIndex}`}
      data-lane-index={laneIndex}
      data-conversation-id={activeLane?.conversationId ?? ""}
      data-arena-group-id={activeLane?.arenaGroupId ?? ""}
      data-lane-state={laneState}
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-lg border border-line bg-surface shadow-raised"
    >
      {/* Lane Header: Model + Effort selectors & independent Stop control */}
      <header className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-line bg-subtle/55 px-3 py-2">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <Badge tone="neutral">{laneLabel}</Badge>

          {models.length > 0 && !isLaneStreaming ? (
            <ModelSelector
              value={effectiveModelId}
              onValueChange={(nextModel) =>
                setArenaLaneSpec(laneIndex, { modelId: nextModel })
              }
              models={models}
              optionDisabled={isSelectingModel}
              isRefreshing={isRefreshingModels}
              onRefresh={() => void useChatStore.getState().refreshModels()}
              allowArenaLaunch={false}
              triggerTestId={`arena-model-select-${laneIndex}`}
              testIdPrefix={`arena-lane-${laneIndex}-model`}
              triggerVariant="surface"
              triggerClassName="h-7 min-w-0 max-w-60 px-2.5 text-meta"
              ariaLabel={`选择${laneLabel}`}
            />
          ) : (
            <span className="flex min-w-0 items-center gap-1.5">
              <ProviderIcon
                modelId={effectiveModelId}
                size="xs"
                variant="bare"
              />
              <span
                data-testid={`arena-lane-model-${laneIndex}`}
                className="truncate text-meta font-semibold text-ink"
              >
                {formatFriendlyModelName(effectiveModelId) ||
                  effectiveModelId ||
                  "待选模型"}
              </span>
            </span>
          )}

          {!isLaneStreaming ? (
            <EffortSelector
              value={effectiveEffort}
              onValueChange={(nextEffort) =>
                setArenaLaneSpec(laneIndex, { effort: nextEffort })
              }
              triggerTestId={`arena-effort-select-${laneIndex}`}
              optionTestIdPrefix={`arena-lane-${laneIndex}-effort-option`}
              ariaLabel={`选择${laneLabel}思考档位`}
              side="bottom"
              align="start"
              className="border border-line bg-elevated text-meta hover:border-line-strong hover:bg-hover"
            />
          ) : (
            <span className="shrink-0 text-micro text-ink-muted">
              思考：{chatEffortShortLabel(effectiveEffort)}
            </span>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {effortDegradation ? (
            <Badge
              tone="warn"
              data-testid={`arena-effort-resolution-${laneIndex}`}
            >
              {effortDegradation}
            </Badge>
          ) : null}
          {isLaneStreaming ? (
            <Button
              size="xs"
              variant="outline"
              aria-label={`停止${laneLabel}生成`}
              data-testid={`arena-lane-stop-${laneIndex}`}
              onClick={() => void stopArenaLane(laneIndex)}
              className="h-6 gap-1 px-2 text-micro"
            >
              <Square className="h-2.5 w-2.5 fill-current" aria-hidden="true" />
              停止生成
            </Button>
          ) : isStopped ? (
            <Badge
              tone="neutral"
              data-testid={`arena-lane-stopped-${laneIndex}`}
            >
              已停止
            </Badge>
          ) : null}
        </div>
      </header>

      {/* Independent Scrollable Lane Transcript */}
      <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
        <div
          ref={viewportRef}
          onScroll={handleViewportScroll}
          data-testid={`arena-lane-viewport-${laneIndex}`}
          data-follow-tail={followTail ? "true" : "false"}
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-3.5"
        >
          {!activeLane ? (
            <div className="flex h-full items-center justify-center py-10 text-center text-meta text-ink-muted">
              选择要对比的模型后，在下方输入框发送问题即可同时对比两个模型的回答。
            </div>
          ) : (
            <div ref={contentRef} className="space-y-3">
              {prompt ? (
                <div className="whitespace-pre-wrap break-words rounded-md bg-user-bubble px-3 py-2 text-reading text-ink">
                  {prompt}
                </div>
              ) : null}

              {message?.reasoning ? (
                <ReasoningBlock
                  testId={`arena-reasoning-${laneIndex}`}
                  reasoning={message.reasoning}
                  isStreaming={isLaneStreaming && !message.text}
                  dwellMs={180}
                  durationSeconds={reasoningDurationSeconds}
                />
              ) : null}

              {!message?.text && isLaneStreaming ? (
                message?.reasoning ||
                (message?.toolSteps?.length ?? 0) > 0 ? null : (
                  <div
                    data-testid={`arena-skeleton-${laneIndex}`}
                    aria-label="正在生成对比回复"
                    className="space-y-2 py-1"
                  >
                    <Skeleton className="h-3.5 w-[80%]" />
                    <Skeleton className="h-3.5 w-[60%]" />
                  </div>
                )
              ) : message?.text ? (
                <div
                  data-testid={`arena-lane-text-${laneIndex}`}
                  className={cn("text-ink", serif && "font-serif")}
                >
                  <OfflineMarkdown
                    content={message.text}
                    isStreaming={isLaneStreaming}
                    conversationId={activeLane.conversationId}
                    messageId={activeLane.messageId}
                    readingSize={fontSize}
                  />
                </div>
              ) : null}

              {message?.toolSteps && message.toolSteps.length > 0 ? (
                <ToolSteps
                  messageId={`arena-${laneIndex}-${activeLane.messageId}`}
                  steps={message.toolSteps}
                  isStreaming={isLaneStreaming}
                />
              ) : null}

              {message ? (
                <MessageSources
                  messageId={`arena-${laneIndex}-${activeLane.messageId}`}
                  searchStatus={message.searchStatus}
                  searchQuery={message.searchQuery}
                  sources={message.sources ?? []}
                  searchNote={message.searchNote}
                />
              ) : null}

              {isInterrupted && !isFailed ? (
                <div
                  data-testid={`arena-lane-interrupted-${laneIndex}`}
                  className="flex items-start gap-2 rounded-sm border border-warn-line bg-warn-bg px-3 py-2 text-meta text-warn-ink"
                >
                  <AlertCircle
                    className="mt-0.5 h-3.5 w-3.5 shrink-0"
                    aria-hidden="true"
                  />
                  <span>回复被中断，已保留当前内容</span>
                </div>
              ) : null}

              {isFailed && message ? (
                <div
                  role="alert"
                  data-testid={`arena-lane-error-${laneIndex}`}
                  className="flex items-start gap-2 rounded-sm bg-danger-bg px-3 py-2 text-meta text-danger-ink"
                >
                  <AlertCircle
                    className="mt-0.5 h-3.5 w-3.5 shrink-0"
                    aria-hidden="true"
                  />
                  <span>{describeMessageFailure(message.failure)}</span>
                </div>
              ) : null}

              {detailsOpen && message ? (
                <MessageDetailsCard message={message} />
              ) : null}
            </div>
          )}
        </div>

        {activeLane && !followTail ? (
          <div className="pointer-events-none absolute bottom-3 right-3 z-10">
            <Button
              size="icon-sm"
              variant="outline"
              aria-label={`回到${laneLabel}底部`}
              title="回到底部"
              data-testid={`arena-lane-jump-bottom-${laneIndex}`}
              onClick={scrollToBottom}
              className="pointer-events-auto h-7 w-7 rounded-full border-line-strong bg-elevated text-ink shadow-overlay hover:bg-hover"
            >
              <ArrowDown
                className="h-3.5 w-3.5 text-accent-strong"
                aria-hidden="true"
              />
            </Button>
          </div>
        ) : null}
      </div>

      {/* Lane Footer: Independent TraceMicroCapsule + Copy + Details + Continue in Single Pane */}
      {activeLane && message && !isLaneStreaming ? (
        <footer className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-t border-line bg-subtle/35 px-3 py-1.5">
          <TraceMicroCapsule
            message={message}
            messageId={activeLane.messageId}
            conversationId={activeLane.conversationId}
            nodeId={activeLane.nodeId}
            triggerId={`arena-trace-capsule-${laneIndex}`}
            testId={`arena-trace-capsule-${laneIndex}`}
          />
          <div className="flex flex-wrap items-center gap-1">
            {message.text ? (
              <Button
                size="xs"
                variant="ghost"
                aria-label={copied ? "已复制回复" : `复制${laneLabel}回复`}
                data-testid={`arena-copy-${laneIndex}`}
                onClick={handleCopy}
                className="h-6 gap-1 px-2 text-micro text-ink-secondary hover:text-ink"
              >
                {copied ? (
                  <Check className="h-3 w-3 text-ok-ink" aria-hidden="true" />
                ) : (
                  <Copy className="h-3 w-3" aria-hidden="true" />
                )}
                {copied ? "已复制" : "复制"}
              </Button>
            ) : null}
            <Button
              size="xs"
              variant="ghost"
              aria-expanded={detailsOpen}
              aria-label={detailsOpen ? `收起${laneLabel}详情` : `查看${laneLabel}详情`}
              data-testid={`arena-details-toggle-${laneIndex}`}
              onClick={() => setDetailsOpen((v) => !v)}
              className={cn(
                "h-6 gap-1 px-2 text-micro text-ink-secondary hover:text-ink",
                detailsOpen && "bg-subtle text-ink",
              )}
            >
              <History className="h-3 w-3" aria-hidden="true" />
              详情
            </Button>
            <Button
              size="xs"
              variant="ghost"
              data-testid={`arena-continue-single-${laneIndex}`}
              onClick={() => void exitArenaSession(activeLane.conversationId)}
              className="h-6 px-2 text-micro text-ink-secondary hover:text-ink"
            >
              以此回答继续对话
              <ArrowRight className="h-3 w-3" aria-hidden="true" />
            </Button>
          </div>
        </footer>
      ) : null}
    </section>
  );
}

/**
 * 2-Pane Side-by-Side Concurrent Arena Stage (`U12`).
 * Renders two independent sibling conversations (`lane 0` and `lane 1`) sharing
 * `arenaGroupId`, each with isolated streaming delta state, cancel handle, error
 * state, and `TraceMicroCapsule`.
 */
export function ArenaStage() {
  const activeArenaSession = useChatStore((s) => s.activeArenaSession);
  const exitArenaSession = useChatStore((s) => s.exitArenaSession);
  const [hasOuterChatHeader, setHasOuterChatHeader] = useState(
    () =>
      typeof document !== "undefined" &&
      Boolean(document.querySelector('[data-testid="chat-header"]')),
  );

  useLayoutEffect(() => {
    if (typeof document === "undefined") {
      return;
    }
    setHasOuterChatHeader(
      Boolean(document.querySelector('[data-testid="chat-header"]')),
    );
  }, []);

  return (
    <div
      data-testid="arena-stage"
      data-arena-group-id={activeArenaSession?.arenaGroupId ?? ""}
      className="flex min-h-0 flex-1 flex-col overflow-hidden px-4 pt-3 pb-2"
    >
      {!hasOuterChatHeader ? (
        <div className="mb-2.5 flex shrink-0 flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <span className="inline-flex items-center gap-1.5 text-control font-semibold text-ink">
              <Swords
                className="h-4 w-4 text-accent-strong"
                aria-hidden="true"
              />
              双模型对比
            </span>
          </div>

          <Button
            size="xs"
            variant="ghost"
            data-testid="arena-exit-btn"
            onClick={() => void exitArenaSession()}
            className="h-7 gap-1 px-2.5 text-meta text-ink-secondary"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
            退出对比
          </Button>
        </div>
      ) : null}

      <div className="grid min-h-0 flex-1 grid-cols-1 gap-3 md:grid-cols-2">
        <ArenaLanePane
          laneIndex={0}
          prompt={activeArenaSession?.prompt ?? ""}
          activeLane={activeArenaSession?.lanes[0] ?? null}
        />
        <ArenaLanePane
          laneIndex={1}
          prompt={activeArenaSession?.prompt ?? ""}
          activeLane={activeArenaSession?.lanes[1] ?? null}
        />
      </div>
    </div>
  );
}
