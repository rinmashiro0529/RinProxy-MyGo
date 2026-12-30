import { ChevronRight } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { OfflineMarkdown } from "@/components/markdown/offline-markdown";
import { CollapseGrid } from "@/components/ui/collapse-grid";
import { cn } from "@/lib/utils";
import { useNotifyMessageLayoutChange } from "./message-list";

const LONG_REASONING_CHARS = 800;
const INNER_SCROLL_NEAR_BOTTOM_PX = 24;

export type ReasoningAccordionStage =
  | "streaming"
  | "dwelling"
  | "collapsed"
  | "expanded";

export interface ReasoningBlockProps {
  reasoning: string;
  isStreaming: boolean;
  /**
   * Stage-2 dwell duration (ms) when transitioning from streaming reasoning
   * to first content token (`180ms` in AssistantMessage / ArenaStage; `0` default
   * for synchronous standalone callers).
   */
  dwellMs?: number;
  durationSeconds?: number | null;
  testId?: string;
}

/**
 * Claude 4-stage collapsible thinking trace:
 * 1. While streaming reasoning: lock `1fr` open + low-saturation directional header shimmer.
 * 2. Reasoning end -> first content token: dwell `180ms` while cross-fading header label
 *    (`正在思考 · Ns` -> `已思考 N 秒`) before auto-collapsing.
 * 3. `200ms var(--ease-snappy)` zero-reflow `<CollapseGrid>` collapse.
 */
export function ReasoningBlock({
  reasoning,
  isStreaming,
  dwellMs = 0,
  durationSeconds,
  testId,
}: ReasoningBlockProps) {
  const notifyLayoutChange = useNotifyMessageLayoutChange();
  const [expanded, setExpanded] = useState(isStreaming);
  const [userToggled, setUserToggled] = useState(false);
  const [dwelling, setDwelling] = useState(false);
  const [fullHeight, setFullHeight] = useState(false);
  const [elapsedSec, setElapsedSec] = useState<number | null>(() =>
    isStreaming ? 1 : null,
  );
  const startMsRef = useRef<number | null>(isStreaming ? Date.now() : null);
  const wasStreamingRef = useRef(isStreaming);
  const dwellTimerRef = useRef<number | null>(null);
  const thinkScrollRef = useRef<HTMLDivElement | null>(null);
  const followThinkTailRef = useRef(true);
  const isCompensatingThinkScrollRef = useRef(false);

  const clearDwellTimer = () => {
    if (dwellTimerRef.current !== null) {
      window.clearTimeout(dwellTimerRef.current);
      dwellTimerRef.current = null;
    }
  };

  useEffect(() => {
    if (isStreaming) {
      if (!wasStreamingRef.current) {
        followThinkTailRef.current = true;
      }
      wasStreamingRef.current = true;
      clearDwellTimer();
      setDwelling(false);
      if (!userToggled) {
        setExpanded(true);
      }
      return;
    }

    const transitionedFromStream = wasStreamingRef.current;
    wasStreamingRef.current = false;

    if (userToggled) {
      clearDwellTimer();
      setDwelling(false);
      return;
    }

    if (transitionedFromStream && dwellMs > 0) {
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
  }, [dwellMs, isStreaming, userToggled]);

  useEffect(() => {
    return () => {
      clearDwellTimer();
    };
  }, []);

  useEffect(() => {
    if (isStreaming) {
      if (startMsRef.current === null) {
        startMsRef.current = Date.now();
      }
      const updateElapsed = () => {
        if (startMsRef.current === null) {
          return;
        }
        const sec = Math.max(
          1,
          Math.floor((Date.now() - startMsRef.current) / 1000),
        );
        setElapsedSec(sec);
      };
      updateElapsed();
      const timer = window.setInterval(updateElapsed, 1000);
      return () => {
        window.clearInterval(timer);
      };
    }

    if (startMsRef.current !== null) {
      const finalSec = Math.max(
        1,
        Math.round((Date.now() - startMsRef.current) / 1000),
      );
      startMsRef.current = null;
      setElapsedSec(finalSec);
    }
  }, [isStreaming]);

  useEffect(() => {
    if (
      !isStreaming ||
      !expanded ||
      fullHeight ||
      !followThinkTailRef.current
    ) {
      return;
    }
    const el = thinkScrollRef.current;
    if (!el) {
      return;
    }
    const prevTop = el.scrollTop;
    isCompensatingThinkScrollRef.current = true;
    el.scrollTop = el.scrollHeight;
    if (el.scrollTop === prevTop) {
      isCompensatingThinkScrollRef.current = false;
    }
  }, [expanded, fullHeight, isStreaming, reasoning]);

  const handleThinkScroll = () => {
    const el = thinkScrollRef.current;
    if (!el) {
      return;
    }
    if (isCompensatingThinkScrollRef.current) {
      isCompensatingThinkScrollRef.current = false;
      return;
    }
    const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
    followThinkTailRef.current = distance <= INNER_SCROLL_NEAR_BOTTOM_PX;
  };

  const resolvedDoneSec =
    elapsedSec !== null && elapsedSec > 0
      ? elapsedSec
      : typeof durationSeconds === "number" && durationSeconds > 0
        ? durationSeconds
        : null;

  const summaryLabel = isStreaming
    ? `正在思考 · ${Math.max(1, elapsedSec ?? 1)}s`
    : resolvedDoneSec !== null
      ? `已思考 ${resolvedDoneSec} 秒`
      : "思考过程";

  const stage: ReasoningAccordionStage = isStreaming
    ? "streaming"
    : dwelling
      ? "dwelling"
      : expanded
        ? "expanded"
        : "collapsed";

  return (
    <div
      data-testid={testId}
      data-reasoning-stage={stage}
      className="text-meta"
    >
      <div className="flex items-center justify-between gap-2">
        <button
          type="button"
          aria-expanded={expanded}
          onClick={() => {
            clearDwellTimer();
            setDwelling(false);
            setUserToggled(true);
            setExpanded((v) => !v);
          }}
          className="inline-flex items-center gap-1 rounded-xs py-0.5 text-ink-muted select-none transition-colors duration-[var(--dur-fast)] hover:text-ink-secondary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
        >
          <ChevronRight
            aria-hidden="true"
            className={cn(
              "h-3.5 w-3.5 shrink-0 transition-transform duration-[var(--dur-fast)] ease-[var(--ease-snappy)]",
              expanded && "rotate-90",
            )}
          />
          <span
            key={isStreaming ? "streaming" : "done"}
            className={cn(
              "metric-num transition-opacity duration-[var(--dur-fast)] ease-[var(--ease-snappy)]",
              isStreaming
                ? "text-shimmer"
                : "animate-[ui-fade-in_var(--dur-fast)_var(--ease-snappy)]",
            )}
          >
            {summaryLabel}
          </span>
        </button>

        {expanded && reasoning.length > LONG_REASONING_CHARS ? (
          <button
            type="button"
            data-testid={
              testId ? `${testId}-height-toggle` : "reasoning-height-toggle"
            }
            onClick={() => {
              setFullHeight((prev) => !prev);
              notifyLayoutChange();
            }}
            className="rounded-xs px-1.5 py-0.5 text-caption text-ink-muted select-none transition-colors duration-[var(--dur-fast)] hover:bg-subtle hover:text-ink-secondary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
          >
            {fullHeight ? "限高滚动" : "展开全高"}
          </button>
        ) : null}
      </div>

      <CollapseGrid
        open={expanded}
        unmountOnExit
        onSettled={() => notifyLayoutChange()}
      >
        <div
          ref={thinkScrollRef}
          onScroll={handleThinkScroll}
          data-testid={testId ? `${testId}-viewport` : undefined}
          className={cn(
            "mt-1.5 border-l-2 border-line pl-3 leading-relaxed text-ink-secondary",
            !fullHeight && "max-h-72 overflow-y-auto overscroll-contain pr-1.5",
          )}
        >
          <OfflineMarkdown
            content={reasoning}
            isStreaming={isStreaming}
            className="text-meta leading-relaxed text-ink-secondary [&_p]:my-1.5"
          />
        </div>
      </CollapseGrid>
    </div>
  );
}
