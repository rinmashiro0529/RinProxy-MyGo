import {
  AlertCircle,
  BookOpen,
  CheckCircle2,
  ChevronRight,
  Globe,
  Loader2,
  Lock,
  RefreshCw,
  Search,
} from "lucide-react";
import { motion } from "motion/react";
import { type KeyboardEvent, useEffect, useId, useRef, useState } from "react";
import type { ChatToolStep } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { CollapseGrid } from "@/components/ui/collapse-grid";
import { DURATION, EASE_SNAPPY } from "@/lib/motion-tokens";
import { cn } from "@/lib/utils";
import { useNotifyMessageLayoutChange } from "./message-list";

const STEP_PROVIDER_LABELS: Readonly<Record<string, string>> = {
  tavily: "Tavily",
  brave: "Brave",
  exa: "Exa",
  serper: "Serper",
  serpAPI: "Serp 搜索",
  corefetch: "网页直读",
  replay_frozen: "历史工具记录",
};

export function formatStepProviderLabel(raw: string | null | undefined): string {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) {
    return "";
  }
  return STEP_PROVIDER_LABELS[trimmed] ?? "";
}

export function formatStepElapsed(elapsedMs: number): string {
  if (!Number.isFinite(elapsedMs) || elapsedMs <= 0) {
    return "";
  }
  if (elapsedMs >= 1000) {
    return `${(elapsedMs / 1000).toFixed(1)} s`;
  }
  return `${Math.round(elapsedMs)} ms`;
}

export function describeStepFailureReason(kind: string, reason: string): string {
  if (kind === "fallback" || reason === "toolsUnsupported") {
    return "当前模型不支持多步工具调用，已自动切换为快速联网";
  }
  switch (reason) {
    case "notConfigured":
      return "未配置可用服务或密钥";
    case "keyRejected":
      return "搜索密钥未被接受";
    case "outOfCredits":
      return "服务额度不足";
    case "rateLimited":
      return "请求触发限流";
    case "unavailable":
      return "服务暂时不可用";
    case "blocked":
      return "受安全策略限制已跳过";
    case "invalidRequest":
      return "检索参数无效，已跳过";
    case "timeout":
      return "步骤响应超时";
    case "failed":
      return "未能获取结果";
    default:
      return "未能完成该步骤";
  }
}

export function formatRunningStepTitle(step: ChatToolStep): string {
  const target = (step.hostOrQuerySummary ?? "").trim();
  if (step.kind === "fetch") {
    return `正在阅读：${target || "网页正文"}`;
  }
  if (step.kind === "search") {
    return `正在搜索：${target || "相关内容"}`;
  }
  return "正在执行检索步骤";
}

function hasStepOutput(step: ChatToolStep): boolean {
  return step.sourceCount > 0 || step.chars > 0;
}

function isStepEffectivelyFailed(step: ChatToolStep): boolean {
  if (step.kind === "frozen_tool") {
    return false;
  }
  return step.status === "failed" && !hasStepOutput(step);
}

export function formatStepItemTitle(step: ChatToolStep): string {
  const target = (step.hostOrQuerySummary ?? "").trim();
  if (step.kind === "frozen_tool") {
    return `历史工具记录：${target || "仅保留结果"}`;
  }
  if (step.status === "running") {
    return formatRunningStepTitle(step);
  }
  if (step.kind === "fallback" || step.reason === "toolsUnsupported") {
    return "当前模型不支持多步工具调用，已自动切换为快速联网";
  }
  if (isStepEffectivelyFailed(step)) {
    if (step.kind === "fetch") {
      return `阅读未完成${target ? `：${target}` : ""}`;
    }
    if (step.kind === "search") {
      return `搜索未完成${target ? `：${target}` : ""}`;
    }
    return "未执行的检索步骤";
  }
  if (step.kind === "fetch") {
    return `阅读：${target || "网页正文"}`;
  }
  if (step.kind === "search") {
    return `搜索：${target || "相关内容"}`;
  }
  return "检索步骤";
}

export function formatToolStepsSummary(steps: readonly ChatToolStep[]): string {
  let searchCount = 0;
  let fetchCount = 0;
  let frozenCount = 0;
  let hasDegradedSwitch = false;
  let totalElapsedMs = 0;

  for (const step of steps) {
    if (step.kind === "search") {
      searchCount += 1;
    } else if (step.kind === "fetch") {
      fetchCount += 1;
    } else if (step.kind === "frozen_tool") {
      frozenCount += 1;
    } else if (step.kind === "fallback") {
      hasDegradedSwitch = true;
    }
    if (Number.isFinite(step.elapsedMs) && step.elapsedMs > 0) {
      totalElapsedMs += step.elapsedMs;
    }
  }

  const parts: string[] = [];
  if (searchCount > 0) {
    parts.push(`搜索 ${searchCount} 次`);
  }
  if (fetchCount > 0) {
    parts.push(`阅读 ${fetchCount} 个网页`);
  }
  if (frozenCount > 0) {
    parts.push(`历史工具记录 ${frozenCount} 项`);
  }
  if (hasDegradedSwitch) {
    parts.push("已切换快速联网");
  }
  if (parts.length === 0) {
    parts.push(`检索步骤 ${steps.length} 项`);
  }

  const elapsed = formatStepElapsed(totalElapsedMs);
  if (elapsed) {
    parts.push(elapsed);
  }
  return parts.join(" · ");
}

function renderStepIcon(step: ChatToolStep) {
  if (step.kind === "frozen_tool") {
    return <Lock className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />;
  }
  if (step.status === "running") {
    return (
      <Loader2
        className="h-3.5 w-3.5 shrink-0 animate-spin text-accent-strong"
        aria-hidden="true"
      />
    );
  }
  if (step.kind === "fallback" || step.reason === "toolsUnsupported") {
    return (
      <RefreshCw className="h-3.5 w-3.5 shrink-0 text-warn-ink" aria-hidden="true" />
    );
  }
  if (isStepEffectivelyFailed(step)) {
    return (
      <AlertCircle className="h-3.5 w-3.5 shrink-0 text-warn-ink" aria-hidden="true" />
    );
  }
  if (step.kind === "fetch") {
    return (
      <BookOpen className="h-3.5 w-3.5 shrink-0 text-accent-strong" aria-hidden="true" />
    );
  }
  if (step.kind === "search") {
    return <Search className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />;
  }
  return <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-ok-ink" aria-hidden="true" />;
}

export interface ToolStepsProps {
  readonly steps?: readonly ChatToolStep[];
  readonly isStreaming: boolean;
  readonly messageId?: string;
  readonly dwellMs?: number;
}

export function ToolSteps({
  steps,
  isStreaming,
  messageId,
  dwellMs = 0,
}: ToolStepsProps) {
  const notifyLayoutChange = useNotifyMessageLayoutChange();
  const [expanded, setExpanded] = useState(isStreaming);
  const [userToggled, setUserToggled] = useState(false);
  const [dwelling, setDwelling] = useState(false);
  const prevStreamingRef = useRef(isStreaming);
  const dwellTimerRef = useRef<number | null>(null);
  const contentId = useId();

  const announcedStepIdsRef = useRef<Set<string>>(new Set());
  const [announcement, setAnnouncement] = useState("");

  const clearDwellTimer = () => {
    if (dwellTimerRef.current !== null) {
      window.clearTimeout(dwellTimerRef.current);
      dwellTimerRef.current = null;
    }
  };

  useEffect(() => {
    if (prevStreamingRef.current !== isStreaming) {
      const wasStreaming = prevStreamingRef.current;
      prevStreamingRef.current = isStreaming;
      setUserToggled(false);
      if (isStreaming) {
        clearDwellTimer();
        setDwelling(false);
        setExpanded(true);
        return;
      }
      setAnnouncement("");
      if (wasStreaming && dwellMs > 0) {
        clearDwellTimer();
        setDwelling(true);
        setExpanded(true);
        dwellTimerRef.current = window.setTimeout(() => {
          dwellTimerRef.current = null;
          setDwelling(false);
          setExpanded(false);
        }, dwellMs);
        return () => {
          clearDwellTimer();
        };
      }
      clearDwellTimer();
      setDwelling(false);
      setExpanded(false);
      return;
    }
    if (!userToggled && !dwelling) {
      setExpanded(isStreaming);
    }
  }, [dwellMs, dwelling, isStreaming, userToggled]);

  useEffect(() => {
    return () => {
      clearDwellTimer();
    };
  }, []);

  useEffect(() => {
    if (!isStreaming || !steps || steps.length === 0) {
      if (!isStreaming) {
        setAnnouncement("");
      }
      return;
    }
    const freshTitles: string[] = [];
    for (const step of steps) {
      if (
        step.kind !== "frozen_tool" &&
        step.status === "running" &&
        !announcedStepIdsRef.current.has(step.id)
      ) {
        announcedStepIdsRef.current.add(step.id);
        freshTitles.push(formatRunningStepTitle(step));
      }
    }
    if (freshTitles.length > 0) {
      setAnnouncement(freshTitles.join("；"));
    }
  }, [isStreaming, steps]);

  if (!steps || steps.length === 0) {
    return null;
  }

  const testIdBase = messageId ? `chat-tool-steps-${messageId}` : "chat-tool-steps";
  const runningSteps = steps.filter(
    (s) => s.status === "running" && s.kind !== "frozen_tool",
  );
  const failedSteps = steps.filter((s) => isStepEffectivelyFailed(s));
  const frozenSteps = steps.filter((s) => s.kind === "frozen_tool");
  const donePrimarySteps = steps.filter(
    (s) =>
      s.kind !== "fallback" &&
      s.kind !== "frozen_tool" &&
      (s.status === "done" || hasStepOutput(s)),
  );

  const activeRunning = isStreaming ? runningSteps[0] : undefined;
  const summaryLabel = formatToolStepsSummary(steps);

  const handleOpenChange = (nextOpen: boolean) => {
    clearDwellTimer();
    setDwelling(false);
    setUserToggled(true);
    setExpanded(nextOpen);
  };

  const handleWrapperKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const target = e.target as HTMLElement | null;
    if (
      !target ||
      target.tagName !== "BUTTON" ||
      target.getAttribute("aria-expanded") === null ||
      e.altKey ||
      e.ctrlKey ||
      e.metaKey
    ) {
      return;
    }
    const native = e.nativeEvent as globalThis.KeyboardEvent;
    if (native.isComposing || native.keyCode === 229) {
      return;
    }
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      handleOpenChange(!expanded);
    }
  };

  const headerTitle = activeRunning ? (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <Loader2
        className="h-3.5 w-3.5 shrink-0 animate-spin text-accent-strong"
        aria-hidden="true"
      />
      <span className="truncate text-shimmer">
        {formatRunningStepTitle(activeRunning)}
      </span>
    </span>
  ) : (
    <span className="inline-flex min-w-0 items-center gap-1.5 text-ink-secondary">
      {frozenSteps.length === steps.length ? (
        <Lock className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
      ) : (
        <Globe className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
      )}
      <span className="truncate metric-num">{summaryLabel}</span>
    </span>
  );

  const headerBadge = activeRunning ? (
    runningSteps.length > 1 ? (
      <Badge tone="active">并行 {runningSteps.length} 项</Badge>
    ) : (
      <Badge tone="active">进行中</Badge>
    )
  ) : frozenSteps.length > 0 && frozenSteps.length === steps.length ? (
    <Badge tone="neutral">仅保留结果</Badge>
  ) : !isStreaming && failedSteps.length > 0 && donePrimarySteps.length === 0 ? (
    <Badge tone="warn">未完成</Badge>
  ) : !isStreaming && failedSteps.length > 0 ? (
    <Badge tone="neutral">含跳过项</Badge>
  ) : undefined;

  return (
    <div onKeyDown={handleWrapperKeyDown}>
      <span
        data-testid={`${testIdBase}-announcer`}
        role="status"
        aria-live="polite"
        aria-atomic="true"
        className="sr-only"
      >
        {announcement}
      </span>

      <div
        data-testid={testIdBase}
        data-tool-stage={
          isStreaming
            ? "streaming"
            : dwelling
              ? "dwelling"
              : expanded
                ? "expanded"
                : "collapsed"
        }
        className="rounded-sm border border-line bg-subtle/45 transition-colors"
      >
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={contentId}
          onClick={() => handleOpenChange(!expanded)}
          className="flex w-full items-center justify-between gap-3 rounded-sm px-3 py-1.5 text-left text-meta select-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
        >
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2 font-medium text-ink">
              <span>{headerTitle}</span>
              {headerBadge}
            </div>
          </div>
          <ChevronRight
            className={cn(
              "h-4 w-4 shrink-0 text-ink-muted transition-transform duration-[var(--dur-fast)] ease-[var(--ease-snappy)]",
              expanded && "rotate-90 text-ink",
            )}
            aria-hidden="true"
          />
        </button>

        <CollapseGrid
          id={contentId}
          open={expanded}
          unmountOnExit
          onSettled={() => notifyLayoutChange()}
        >
          <div className="border-t border-line px-3 py-2 text-meta text-ink-secondary">
            <ol data-testid={`${testIdBase}-list`} className="space-y-1.5">
              {steps.map((step) => {
                const isFrozen = step.kind === "frozen_tool";
                const isRunning = !isFrozen && step.status === "running";
                const isFailed = isStepEffectivelyFailed(step);
                const isDegradedSwitch =
                  step.kind === "fallback" || step.reason === "toolsUnsupported";
                const providerLabel = formatStepProviderLabel(step.provider);
                const elapsedLabel =
                  !isRunning && !isFrozen ? formatStepElapsed(step.elapsedMs) : "";

                return (
                  <motion.li
                    key={step.id}
                    data-testid={`${testIdBase}-item-${step.id}`}
                    data-step-kind={
                      step.kind === "fallback" ? "degraded" : step.kind
                    }
                    data-step-state={
                      isFrozen
                        ? "frozen"
                        : isRunning
                          ? "running"
                          : isFailed
                            ? "failed"
                            : "done"
                    }
                    data-frozen-readonly={isFrozen ? "true" : undefined}
                    initial={{ opacity: 0, y: -2 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: DURATION.fast, ease: EASE_SNAPPY }}
                    className="flex flex-wrap items-center justify-between gap-2 text-meta"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-1.5">
                      {renderStepIcon(step)}
                      <span
                        className={cn(
                          "truncate",
                          isRunning
                            ? "font-medium text-ink text-shimmer"
                            : isFailed || isDegradedSwitch || isFrozen
                              ? "text-ink-secondary"
                              : "text-ink",
                        )}
                      >
                        {formatStepItemTitle(step)}
                      </span>
                      {isFailed ? (
                        <span className="shrink-0 text-caption text-warn-ink">
                          · {describeStepFailureReason(step.kind, step.reason)}
                        </span>
                      ) : null}
                    </div>

                    <div className="flex shrink-0 flex-wrap items-center gap-1.5 text-caption text-ink-muted metric-num">
                      {providerLabel ? <span>{providerLabel}</span> : null}
                      {isFrozen ? (
                        <Badge tone="neutral">仅保留结果</Badge>
                      ) : isRunning ? (
                        <Badge tone="active">进行中</Badge>
                      ) : isDegradedSwitch ? (
                        <Badge tone="warn">快速模式</Badge>
                      ) : isFailed ? (
                        <Badge tone="warn">未完成</Badge>
                      ) : (
                        <>
                          {step.kind === "search" ? (
                            <span>{step.sourceCount} 条来源</span>
                          ) : step.chars > 0 ? (
                            <span>{step.chars.toLocaleString("en-US")} 字符</span>
                          ) : null}
                        </>
                      )}
                      {elapsedLabel ? <span>{elapsedLabel}</span> : null}
                    </div>
                  </motion.li>
                );
              })}
            </ol>
          </div>
        </CollapseGrid>
      </div>
    </div>
  );
}
