import {
  Check,
  ChevronLeft,
  ChevronRight,
  Copy,
  FileText,
  History,
  MoreHorizontal,
  Play,
  RotateCcw,
  Sigma,
} from "lucide-react";
import { type ReactNode, useState } from "react";
import type { ChatMessage } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { IconButton } from "@/components/ui/icon-button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatExactUInt64 } from "@/lib/formatters";
import { cn, copyText } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import {
  formatLatencyMs,
  formatTps,
  hasAnyPerformance,
  hasAnyUsage,
  resolvePerformanceSampleNote,
} from "./message-details-card";

export interface MessageVersionControls {
  readonly current: number;
  readonly total: number;
  readonly selectable: boolean;
  readonly isPreviewing: boolean;
  readonly prevDisabled: boolean;
  readonly nextDisabled: boolean;
  readonly onPrev: () => void;
  readonly onNext: () => void;
  readonly onReturnToActive?: () => void;
}

/**
 * `‹ 2/3 › · 复制 · 重新生成 · 继续生成 · ⋯`. Always in the DOM (keyboard reachable);
 * revealed on hover / focus, and pinned visible on the tail reply or versioned replies.
 */
export function MessageActions({
  message,
  messageId,
  isTailMessage,
  hideRegenerate = false,
  canContinue,
  isConversationBusy,
  versionControls,
  traceSlot,
  getPlainText,
  onOpenDetails,
}: {
  message: ChatMessage;
  messageId?: string;
  isTailMessage: boolean;
  hideRegenerate?: boolean;
  canContinue: boolean;
  isConversationBusy: boolean;
  versionControls?: MessageVersionControls;
  traceSlot?: ReactNode;
  getPlainText: () => string;
  onOpenDetails: () => void;
}) {
  const [copied, setCopied] = useState(false);
  const stableId = messageId ?? message.id;
  const isStreaming = message.state === "streaming";
  const isPreviewing = Boolean(versionControls?.isPreviewing);
  const usagePresent = hasAnyUsage(message.usage);
  const perf = !isStreaming ? message.performance : undefined;
  const perfPresent = hasAnyPerformance(perf);
  const hasDetails =
    message.attempts.length > 0 ||
    usagePresent ||
    (message.toolSteps?.length ?? 0) > 0 ||
    hasAnyPerformance(message.performance) ||
    message.attempts.some((att) => hasAnyPerformance(att.performance));

  const flashCopied = (ok: boolean) => {
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    }
  };

  const formattedTotal = formatExactUInt64(message.usage.total).text;
  const formattedInput = formatExactUInt64(message.usage.input).text;
  const formattedOutput = formatExactUInt64(message.usage.output).text;
  const formattedReasoning =
    message.usage.reasoning !== "0" ? formatExactUInt64(message.usage.reasoning).text : null;
  const formattedCacheRead =
    message.usage.cacheRead !== "0" ? formatExactUInt64(message.usage.cacheRead).text : null;
  const formattedCacheWrite =
    message.usage.cacheWrite !== "0" ? formatExactUInt64(message.usage.cacheWrite).text : null;

  const e2eTpsText = formatTps(perf?.endToEndTps);
  const genTpsText = formatTps(perf?.generationTps);
  const ttftText = formatLatencyMs(perf?.ttftMs);
  const durationText = formatLatencyMs(perf?.durationMs);
  const sampleNote = perfPresent ? resolvePerformanceSampleNote(message) : null;

  const traceHandlesLatency = Boolean(traceSlot) && !isStreaming;
  const showTokenCountInPill = usagePresent;
  const pillPerfParts: string[] = [];
  if (perfPresent) {
    if (e2eTpsText !== null) {
      pillPerfParts.push(e2eTpsText);
    } else if (!showTokenCountInPill && genTpsText !== null) {
      pillPerfParts.push(genTpsText);
    }
    if (!traceHandlesLatency && ttftText !== null) {
      pillPerfParts.push(`首字 ${ttftText}`);
    }
    if (
      !traceHandlesLatency &&
      !showTokenCountInPill &&
      e2eTpsText === null &&
      genTpsText === null &&
      durationText !== null
    ) {
      pillPerfParts.push(`耗时 ${durationText}`);
    }
  }
  const showUsage = showTokenCountInPill || pillPerfParts.length > 0;

  return (
    <div
      data-testid={`chat-message-actions-${stableId}`}
      className={cn(
        "flex flex-wrap items-center justify-between gap-2 text-meta text-ink-muted transition-opacity duration-[var(--dur-fast)]",
        isTailMessage || versionControls
          ? "opacity-100"
          : "opacity-0 group-hover:opacity-100 group-focus-within:opacity-100",
      )}
    >
      <div className="flex flex-wrap items-center gap-1">
        {versionControls ? (
          <div className="inline-flex flex-wrap items-center gap-1.5">
            <div
              data-testid={`chat-reply-versions-${stableId}`}
              data-selectable={versionControls.selectable ? "true" : "false"}
              data-previewing={versionControls.isPreviewing ? "true" : "false"}
              className="inline-flex items-center gap-0.5 rounded-full border border-line bg-subtle px-1 py-0.5 text-ink-secondary"
            >
              <IconButton
                label="上一版本"
                size="icon-sm"
                shortcut={versionControls.selectable ? "Alt+←" : undefined}
                data-testid={`chat-reply-version-prev-${stableId}`}
                disabled={versionControls.prevDisabled}
                onClick={versionControls.onPrev}
                className="h-5 w-5"
                icon={<ChevronLeft className="h-3 w-3" aria-hidden="true" />}
              />
              <span
                data-testid={`chat-reply-version-indicator-${stableId}`}
                className="metric-num px-1 text-caption"
              >
                {versionControls.current}/{versionControls.total}
              </span>
              <IconButton
                label="下一版本"
                size="icon-sm"
                shortcut={versionControls.selectable ? "Alt+→" : undefined}
                data-testid={`chat-reply-version-next-${stableId}`}
                disabled={versionControls.nextDisabled}
                onClick={versionControls.onNext}
                className="h-5 w-5"
                icon={<ChevronRight className="h-3 w-3" aria-hidden="true" />}
              />
            </div>

            {!versionControls.selectable ? (
              <span
                data-testid={`chat-reply-version-readonly-hint-${stableId}`}
                className="text-caption text-ink-muted"
              >
                {versionControls.isPreviewing
                  ? "只读预览 · 只有最新回复可以切换版本"
                  : "只有最新回复可以切换版本"}
              </span>
            ) : null}

            {versionControls.isPreviewing && versionControls.onReturnToActive ? (
              <Button
                size="xs"
                variant="ghost"
                data-testid={`chat-reply-version-return-${stableId}`}
                onClick={versionControls.onReturnToActive}
                className="px-1.5 text-accent-strong"
              >
                返回当前版本
              </Button>
            ) : null}
          </div>
        ) : null}

        {!isStreaming && message.text ? (
          <Button
            size="xs"
            variant="ghost"
            onClick={() => void copyText(getPlainText() || message.text).then(flashCopied)}
          >
            {copied ? (
              <Check className="h-3 w-3 text-ok-ink" aria-hidden="true" />
            ) : (
              <Copy className="h-3 w-3" aria-hidden="true" />
            )}
            {copied ? "已复制" : "复制"}
          </Button>
        ) : null}

        {!isStreaming && !isPreviewing && !hideRegenerate ? (
          <Button
            size="xs"
            variant="ghost"
            disabled={isConversationBusy}
            data-testid={`chat-regenerate-btn-${stableId}`}
            onClick={() => void useChatStore.getState().regenerateMessage(stableId)}
          >
            <RotateCcw className="h-3 w-3" aria-hidden="true" />
            重新生成
          </Button>
        ) : null}

        {canContinue && !isPreviewing ? (
          <Button
            size="xs"
            variant="ghost"
            disabled={isConversationBusy}
            data-testid={`chat-continue-btn-${stableId}`}
            onClick={() => void useChatStore.getState().continueMessage(stableId)}
            className="text-accent-strong"
          >
            <Play className="h-3 w-3" aria-hidden="true" />
            继续生成
          </Button>
        ) : null}

        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="更多消息操作"
              data-testid={`chat-message-more-btn-${stableId}`}
              className="h-6 w-6"
            >
              <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            <DropdownMenuItem
              disabled={!hasDetails}
              data-testid={`chat-attempts-toggle-${stableId}`}
              onSelect={onOpenDetails}
            >
              <History className="h-3.5 w-3.5" aria-hidden="true" />
              尝试记录（{message.attempts.length}）
            </DropdownMenuItem>
            <DropdownMenuItem
              disabled={!hasDetails}
              data-testid={`chat-usage-details-${stableId}`}
              onSelect={onOpenDetails}
            >
              <Sigma className="h-3.5 w-3.5" aria-hidden="true" />
              Token 明细
            </DropdownMenuItem>
            <DropdownMenuItem
              disabled={!message.text}
              onSelect={() => void copyText(message.text).then(flashCopied)}
            >
              <FileText className="h-3.5 w-3.5" aria-hidden="true" />
              复制 Markdown
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      {showUsage || traceSlot ? (
        <div className="flex flex-wrap items-center gap-0.5">
          {traceSlot}
          {showUsage ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  type="button"
                  data-testid={`chat-usage-summary-${stableId}`}
                  onClick={onOpenDetails}
                  className="inline-flex h-6 items-center gap-1 rounded-full px-2 text-caption text-ink-muted transition-colors duration-[var(--dur-fast)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring metric-num"
                >
                  {showTokenCountInPill ? (
                    <>
                      <Sigma className="h-3 w-3 shrink-0" aria-hidden="true" />
                      <span>{[`${formattedTotal} tokens`, ...pillPerfParts].join(" · ")}</span>
                      <span className="sr-only">
                        （输入 {message.usage.input} · 输出 {message.usage.output}
                        {message.usage.reasoning !== "0" ? ` · 思考 ${message.usage.reasoning}` : ""} · 合计{" "}
                        {message.usage.total}）
                      </span>
                    </>
                  ) : (
                    <span>{pillPerfParts.join(" · ")}</span>
                  )}
                </button>
              </TooltipTrigger>
              <TooltipContent
                align="end"
                side="top"
                data-testid={`chat-usage-tooltip-${stableId}`}
                className="w-64 space-y-1.5 p-2.5"
              >
                {showTokenCountInPill ? (
                  <div className="space-y-1">
                    <div className="text-caption font-semibold text-ink">Token 用量明细</div>
                    <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-caption metric-num">
                      <dt className="text-ink-muted">输入</dt>
                      <dd className="text-right text-ink">{formattedInput}</dd>
                      <dt className="text-ink-muted">输出</dt>
                      <dd className="text-right text-ink">{formattedOutput}</dd>
                      {formattedReasoning ? (
                        <>
                          <dt className="text-ink-muted">思考</dt>
                          <dd className="text-right text-ink">{formattedReasoning}</dd>
                        </>
                      ) : null}
                      {formattedCacheRead ? (
                        <>
                          <dt className="text-ink-muted">缓存读</dt>
                          <dd className="text-right text-ink">{formattedCacheRead}</dd>
                        </>
                      ) : null}
                      {formattedCacheWrite ? (
                        <>
                          <dt className="text-ink-muted">缓存写</dt>
                          <dd className="text-right text-ink">{formattedCacheWrite}</dd>
                        </>
                      ) : null}
                      <dt className="border-t border-line pt-0.5 font-medium text-ink">合计</dt>
                      <dd className="border-t border-line pt-0.5 text-right font-medium text-ink">
                        {formattedTotal}
                      </dd>
                    </dl>
                  </div>
                ) : null}
                {isStreaming ? (
                  <div className="border-t border-line pt-1.5 text-caption text-ink-muted">
                    生成中，完成后统计
                  </div>
                ) : perfPresent ? (
                  <div
                    className={cn(
                      "space-y-1",
                      showTokenCountInPill && "border-t border-line pt-1.5",
                    )}
                  >
                    <div className="text-caption font-semibold text-ink">速度与耗时</div>
                    <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-caption metric-num">
                      {e2eTpsText !== null ? (
                        <>
                          <dt className="text-ink-muted">端到端速度</dt>
                          <dd className="text-right text-ink">{e2eTpsText}</dd>
                        </>
                      ) : null}
                      {genTpsText !== null ? (
                        <>
                          <dt className="text-ink-muted">纯生成速度</dt>
                          <dd className="text-right text-ink">{genTpsText}</dd>
                        </>
                      ) : null}
                      {ttftText !== null ? (
                        <>
                          <dt className="text-ink-muted">首字延迟</dt>
                          <dd className="text-right text-ink">{ttftText}</dd>
                        </>
                      ) : null}
                      {durationText !== null ? (
                        <>
                          <dt className="text-ink-muted">有效请求耗时</dt>
                          <dd className="text-right text-ink">{durationText}</dd>
                        </>
                      ) : null}
                    </dl>
                    {ttftText !== null || sampleNote !== null ? (
                      <div className="space-y-0.5 pt-0.5 text-caption text-ink-muted">
                        {ttftText !== null ? <div>首个成功请求的 TTFT</div> : null}
                        {sampleNote !== null ? <div>{sampleNote}</div> : null}
                      </div>
                    ) : null}
                  </div>
                ) : null}
              </TooltipContent>
            </Tooltip>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
