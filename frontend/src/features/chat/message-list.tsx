import {
  defaultRangeExtractor,
  measureElement as defaultMeasureElement,
  observeElementRect,
  type Range,
  useVirtualizer,
} from "@tanstack/react-virtual";
import { ArrowDown } from "lucide-react";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Button } from "@/components/ui/button";

const NOOP_LAYOUT_NOTIFY = () => {};
const MessageLayoutChangeContext =
  createContext<() => void>(NOOP_LAYOUT_NOTIFY);

export function useNotifyMessageLayoutChange(): () => void {
  return useContext(MessageLayoutChangeContext);
}

const ESTIMATED_MESSAGE_HEIGHT = 140;
/** Used when the viewport reports 0 (hidden keep-alive panel, or no layout engine). */
const FALLBACK_VIEWPORT_HEIGHT = 800;
const NEAR_BOTTOM_PX = 48;
const ALWAYS_RENDER_TAIL = 2;
const WIDTH_REMEASURE_DELTA_PX = 4;

export interface ScrollAnchorSnapshot {
  readonly id: string;
  readonly offsetPx: number;
}

export interface MessageListProps {
  ids: readonly string[];
  renderItem: (id: string, index: number) => ReactNode;
  /** Ids that must stay mounted regardless of scroll position (e.g. the streaming reply). */
  pinnedIds?: readonly string[];
  /** Changing this (e.g. conversation id) re-anchors the list at the bottom. */
  resetKey?: string | null;
  /** Whether the enclosing keep-alive workspace is currently visible; defaults to `true`. */
  isActive?: boolean;
  /** Typography / layout fingerprint that invalidates cached row heights when changed. */
  recomputeKey?: string;
  /** Rendered instead of the list when `ids` is empty. */
  empty?: ReactNode;
}

/**
 * Sole scroll container of the chat page (S6). Dynamic-height virtual list inside
 * `w-full max-w-[720px] mx-auto px-6` reading anchor (`0px` line-wrap jump at `W >= 1120px`).
 * When user scrolls up (`distanceFromBottom > 48px`), sets `followTail = false` and anchors
 * the viewport by first visible message ID + pixel offset so incoming streaming deltas or
 * reasoning accordion collapse never yank the reading position.
 */
export function MessageList({
  ids,
  renderItem,
  pinnedIds,
  resetKey,
  isActive = true,
  recomputeKey,
  empty,
}: MessageListProps) {
  const viewportRef = useRef<HTMLDivElement | null>(null);
  const readingColumnRef = useRef<HTMLDivElement | null>(null);
  const contentRef = useRef<HTMLDivElement | null>(null);
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  const virtualizerRef = useRef<ReturnType<typeof useVirtualizer<HTMLDivElement, Element>> | null>(
    null,
  );
  const lastViewportHeightRef = useRef(FALLBACK_VIEWPORT_HEIGHT);
  const lastMeasuredWidthRef = useRef(0);
  const measuredHeightsRef = useRef<Map<string, number>>(new Map());
  const isActiveRef = useRef(isActive);
  isActiveRef.current = isActive;
  const wasActiveRef = useRef(isActive);
  const lastRecomputeKeyRef = useRef(recomputeKey);
  const idsRef = useRef(ids);
  idsRef.current = ids;

  const pinnedRef = useRef(true);
  const [followTail, setFollowTail] = useState(true);
  const anchorRef = useRef<ScrollAnchorSnapshot | null>(null);
  const [anchorSnapshot, setAnchorSnapshot] =
    useState<ScrollAnchorSnapshot | null>(null);
  const isCompensatingScrollRef = useRef(false);

  const hasItems = ids.length > 0;
  const setPinned = useCallback((next: boolean) => {
    pinnedRef.current = next;
    setFollowTail(next);
    if (next) {
      anchorRef.current = null;
      setAnchorSnapshot(null);
    }
  }, []);

  const readTopPaddingPx = useCallback((): number => {
    const col = readingColumnRef.current;
    if (!col || typeof window === "undefined") {
      return 0;
    }
    const parsed = Number.parseFloat(window.getComputedStyle(col).paddingTop);
    return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
  }, []);

  const computeCumulativeStartPx = useCallback((targetIndex: number): number => {
    const currentIds = idsRef.current;
    let acc = 0;
    const limit = Math.min(targetIndex, currentIds.length);
    for (let i = 0; i < limit; i += 1) {
      const key = String(currentIds[i] ?? i);
      acc += measuredHeightsRef.current.get(key) ?? ESTIMATED_MESSAGE_HEIGHT;
    }
    return acc;
  }, []);

  const captureScrollAnchor = useCallback(
    (scrollTop: number) => {
      const currentIds = idsRef.current;
      if (currentIds.length === 0) {
        return;
      }
      const contentScrollTop = Math.max(0, scrollTop - readTopPaddingPx());
      let chosenIdx = -1;
      let chosenStart = 0;

      const visibleItems = virtualizerRef.current?.getVirtualItems() ?? [];
      if (visibleItems.length > 0) {
        const first = visibleItems[0]!;
        const last = visibleItems[visibleItems.length - 1]!;
        if (contentScrollTop >= first.start && contentScrollTop < last.end) {
          for (const item of visibleItems) {
            if (item.end > contentScrollTop) {
              chosenIdx = item.index;
              chosenStart = item.start;
              break;
            }
          }
        }
      }

      if (chosenIdx < 0) {
        let cursor = 0;
        chosenIdx = 0;
        chosenStart = 0;
        for (let i = 0; i < currentIds.length; i += 1) {
          const key = String(currentIds[i] ?? i);
          const h = measuredHeightsRef.current.get(key) ?? ESTIMATED_MESSAGE_HEIGHT;
          chosenIdx = i;
          chosenStart = cursor;
          if (cursor + h > contentScrollTop) {
            break;
          }
          cursor += h;
        }
      }

      const anchorId = String(currentIds[chosenIdx] ?? "");
      if (!anchorId) {
        return;
      }
      const nextAnchor: ScrollAnchorSnapshot = {
        id: anchorId,
        offsetPx: contentScrollTop - chosenStart,
      };
      const prev = anchorRef.current;
      anchorRef.current = nextAnchor;
      if (
        !prev ||
        prev.id !== nextAnchor.id ||
        Math.abs(prev.offsetPx - nextAnchor.offsetPx) >= 0.5
      ) {
        setAnchorSnapshot(nextAnchor);
      }
    },
    [readTopPaddingPx],
  );

  const restoreScrollAnchor = useCallback(() => {
    if (pinnedRef.current) {
      return;
    }
    const anchor = anchorRef.current;
    const el = viewportRef.current;
    if (!anchor || !el) {
      return;
    }
    const anchorIdx = idsRef.current.indexOf(anchor.id);
    if (anchorIdx < 0) {
      return;
    }
    const anchorHeight =
      measuredHeightsRef.current.get(anchor.id) ?? ESTIMATED_MESSAGE_HEIGHT;
    const clampedOffset = Math.min(
      Math.max(0, anchor.offsetPx),
      Math.max(0, anchorHeight - 32),
    );
    if (clampedOffset !== anchor.offsetPx) {
      const clampedAnchor: ScrollAnchorSnapshot = {
        id: anchor.id,
        offsetPx: clampedOffset,
      };
      anchorRef.current = clampedAnchor;
      setAnchorSnapshot(clampedAnchor);
    }
    const anchorStart = computeCumulativeStartPx(anchorIdx);
    const desiredScrollTop = Math.max(
      0,
      readTopPaddingPx() + anchorStart + clampedOffset,
    );
    if (Math.abs(el.scrollTop - desiredScrollTop) >= 0.5) {
      const prevTop = el.scrollTop;
      isCompensatingScrollRef.current = true;
      el.scrollTop = desiredScrollTop;
      if (el.scrollTop === prevTop) {
        isCompensatingScrollRef.current = false;
      }
    }
    if (
      el.scrollHeight > 0 &&
      el.scrollHeight - el.scrollTop - el.clientHeight <= NEAR_BOTTOM_PX
    ) {
      setPinned(true);
    }
  }, [computeCumulativeStartPx, readTopPaddingPx, setPinned]);

  const alwaysIndexes = useMemo(() => {
    const out = new Set<number>();
    for (
      let i = Math.max(0, ids.length - ALWAYS_RENDER_TAIL);
      i < ids.length;
      i += 1
    ) {
      out.add(i);
    }
    if (pinnedIds && pinnedIds.length > 0) {
      ids.forEach((id, index) => {
        if (pinnedIds.includes(id)) {
          out.add(index);
        }
      });
    }
    return out;
  }, [ids, pinnedIds]);

  const rangeExtractor = useCallback(
    (range: Range) => {
      const merged = new Set(defaultRangeExtractor(range));
      for (const index of alwaysIndexes) {
        merged.add(index);
      }
      return [...merged].sort((a, b) => a - b);
    },
    [alwaysIndexes],
  );

  const estimateSize = useCallback(
    (index: number) => {
      const key = String(ids[index] ?? index);
      return measuredHeightsRef.current.get(key) ?? ESTIMATED_MESSAGE_HEIGHT;
    },
    [ids],
  );

  const getItemKey = useCallback(
    (index: number) => ids[index] ?? index,
    [ids],
  );

  const shouldAdjustScrollPositionOnItemSizeChange = useCallback(
    () => false,
    [],
  );

  const useRafResizeObserver =
    typeof ResizeObserver === "undefined" ||
    ResizeObserver.name !== "MockResizeObserver";

  const virtualizer = useVirtualizer({
    count: ids.length,
    getScrollElement: () => viewportRef.current,
    estimateSize,
    getItemKey,
    overscan: 6,
    rangeExtractor,
    useAnimationFrameWithResizeObserver: useRafResizeObserver,
    observeElementRect: (instance, cb) =>
      observeElementRect(instance, (rect) => {
        if (rect.height > 0) {
          lastViewportHeightRef.current = rect.height;
        }
        cb({
          width: rect.width,
          height: rect.height > 0 ? rect.height : lastViewportHeightRef.current,
        });
      }),
    // LNK-03: A hidden keep-alive panel measures 0 — preserve each item's last real > 0 height
    // instead of polluting the virtualizer cache with the generic 140px estimate.
    measureElement: (element, entry, instance) => {
      const itemKey = element.getAttribute("data-item-key");
      const htmlEl = element as HTMLElement;
      const size = entry
        ? defaultMeasureElement(element, entry, instance)
        : Math.round(element.getBoundingClientRect().height) ||
          htmlEl.offsetHeight;
      if (size > 0) {
        if (itemKey !== null) {
          const prevSize = measuredHeightsRef.current.get(itemKey);
          measuredHeightsRef.current.set(itemKey, size);
          if (
            !pinnedRef.current &&
            prevSize !== undefined &&
            prevSize !== size
          ) {
            restoreScrollAnchor();
          }
        }
        return size;
      }
      if (itemKey !== null) {
        const cached = measuredHeightsRef.current.get(itemKey);
        if (cached !== undefined && cached > 0) {
          return cached;
        }
      }
      return ESTIMATED_MESSAGE_HEIGHT;
    },
  });
  virtualizer.shouldAdjustScrollPositionOnItemSizeChange =
    shouldAdjustScrollPositionOnItemSizeChange;
  virtualizerRef.current = virtualizer;

  const scrollToBottom = useCallback(() => {
    const el = viewportRef.current;
    if (!el) {
      return;
    }
    el.scrollTop = el.scrollHeight;
    setPinned(true);
  }, [setPinned]);

  const remeasureMountedItems = useCallback(
    (resetFullCache: boolean) => {
      if (resetFullCache) {
        virtualizer.measure();
      }
      const nodes =
        contentRef.current?.querySelectorAll<HTMLElement>("[data-index]");
      nodes?.forEach((node) => {
        virtualizer.measureElement(node);
      });
      if (pinnedRef.current) {
        scrollToBottom();
      } else {
        restoreScrollAnchor();
      }
    },
    [restoreScrollAnchor, scrollToBottom, virtualizer],
  );

  const remeasureRef = useRef(remeasureMountedItems);
  remeasureRef.current = remeasureMountedItems;
  const layoutNotifyFrameRef = useRef<number | null>(null);

  const notifyMessageLayoutChange = useCallback(() => {
    if (typeof window === "undefined") {
      return;
    }
    if (layoutNotifyFrameRef.current !== null) {
      window.cancelAnimationFrame(layoutNotifyFrameRef.current);
    }
    layoutNotifyFrameRef.current = window.requestAnimationFrame(() => {
      layoutNotifyFrameRef.current = null;
      remeasureRef.current(false);
    });
  }, []);

  useEffect(() => {
    return () => {
      if (layoutNotifyFrameRef.current !== null) {
        window.cancelAnimationFrame(layoutNotifyFrameRef.current);
        layoutNotifyFrameRef.current = null;
      }
    };
  }, []);

  const handleScroll = () => {
    const el = viewportRef.current;
    if (!el) {
      return;
    }
    if (isCompensatingScrollRef.current) {
      isCompensatingScrollRef.current = false;
      return;
    }
    const distance = el.scrollHeight - el.scrollTop - el.clientHeight;
    const near = distance <= NEAR_BOTTOM_PX;
    if (!near) {
      if (pinnedRef.current) {
        setPinned(false);
      }
      captureScrollAnchor(el.scrollTop);
    } else if (!pinnedRef.current) {
      setPinned(true);
    }
  };

  // Bottom sentinel: visible => stick to bottom; scrolled away => stop following & anchor.
  useEffect(() => {
    const root = viewportRef.current;
    const sentinel = sentinelRef.current;
    if (!root || !sentinel || typeof IntersectionObserver === "undefined") {
      return;
    }
    const io = new IntersectionObserver(
      (entries) => {
        const entry = entries[entries.length - 1];
        if (entry && entry.isIntersecting !== pinnedRef.current) {
          setPinned(entry.isIntersecting);
          if (!entry.isIntersecting && anchorRef.current === null) {
            captureScrollAnchor(root.scrollTop);
          }
        }
      },
      { root, rootMargin: `0px 0px ${NEAR_BOTTOM_PX}px 0px` },
    );
    io.observe(sentinel);
    return () => io.disconnect();
  }, [captureScrollAnchor, setPinned, hasItems]);

  // Content growth or accordion collapse follows tail only while `followTail === true`,
  // and compensates anchor offset when `followTail === false`.
  useEffect(() => {
    const content = contentRef.current;
    if (!content || typeof ResizeObserver === "undefined") {
      return;
    }
    const ro = new ResizeObserver(() => {
      if (pinnedRef.current) {
        const el = viewportRef.current;
        if (el) {
          const prevTop = el.scrollTop;
          isCompensatingScrollRef.current = true;
          el.scrollTop = el.scrollHeight;
          if (el.scrollTop === prevTop) {
            isCompensatingScrollRef.current = false;
          }
        }
      } else {
        restoreScrollAnchor();
      }
    });
    ro.observe(content);
    return () => ro.disconnect();
  }, [hasItems, restoreScrollAnchor]);

  // New conversation: clear stale height cache, measure initial mounted rows, and anchor at bottom.
  useLayoutEffect(() => {
    measuredHeightsRef.current.clear();
    anchorRef.current = null;
    setAnchorSnapshot(null);
    pinnedRef.current = true;
    setFollowTail(true);
    const frame = window.requestAnimationFrame(() => {
      remeasureMountedItems(true);
    });
    return () => window.cancelAnimationFrame(frame);
  }, [remeasureMountedItems, resetKey]);

  // LNK-03: Re-measure virtual items on the next animation frame when returning from a hidden
  // keep-alive workspace or when typography/layout preferences (`recomputeKey`) change.
  useEffect(() => {
    const becameActive = !wasActiveRef.current && isActive;
    wasActiveRef.current = isActive;
    const recomputeChanged = lastRecomputeKeyRef.current !== recomputeKey;
    if (recomputeChanged) {
      lastRecomputeKeyRef.current = recomputeKey;
      measuredHeightsRef.current.clear();
    }
    if (!isActive || (!becameActive && !recomputeChanged)) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      remeasureMountedItems(true);
    });
    return () => window.cancelAnimationFrame(frame);
  }, [isActive, recomputeKey, remeasureMountedItems]);

  // LNK-03: Re-measure virtual items when the visible container width shifts by > 4px.
  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport || typeof ResizeObserver === "undefined") {
      return;
    }
    let pendingFrame: number | null = null;
    const ro = new ResizeObserver((entries) => {
      const width = entries[entries.length - 1]?.contentRect.width ?? 0;
      if (width <= 0) {
        return;
      }
      const prev = lastMeasuredWidthRef.current;
      if (prev === 0) {
        lastMeasuredWidthRef.current = width;
        return;
      }
      if (Math.abs(width - prev) <= WIDTH_REMEASURE_DELTA_PX) {
        return;
      }
      lastMeasuredWidthRef.current = width;
      if (!isActiveRef.current) {
        return;
      }
      if (pendingFrame !== null) {
        window.cancelAnimationFrame(pendingFrame);
      }
      pendingFrame = window.requestAnimationFrame(() => {
        pendingFrame = null;
        remeasureMountedItems(true);
      });
    });
    ro.observe(viewport);
    return () => {
      ro.disconnect();
      if (pendingFrame !== null) {
        window.cancelAnimationFrame(pendingFrame);
      }
    };
  }, [remeasureMountedItems]);

  // A new row while pinned (send, reply placeholder) lands in view.
  useEffect(() => {
    if (!hasItems) {
      return;
    }
    const frame = window.requestAnimationFrame(() => {
      if (pinnedRef.current) {
        scrollToBottom();
      } else {
        restoreScrollAnchor();
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [hasItems, ids.length, restoreScrollAnchor, scrollToBottom]);

  const items = virtualizer.getVirtualItems();

  return (
    <MessageLayoutChangeContext.Provider value={notifyMessageLayoutChange}>
      <div className="relative flex min-h-0 flex-1 flex-col">
      <div
        ref={viewportRef}
        onScroll={handleScroll}
        data-testid="chat-scroll-viewport"
        data-follow-tail={followTail ? "true" : "false"}
        data-anchor-id={anchorSnapshot?.id ?? ""}
        data-anchor-offset-px={
          anchorSnapshot ? String(Math.round(anchorSnapshot.offsetPx)) : ""
        }
        role="log"
        aria-live="polite"
        aria-relevant="additions"
        aria-label="对话消息"
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain [scrollbar-gutter:stable_both-edges]"
      >
        {!hasItems ? (
          empty
        ) : (
          <div
            ref={readingColumnRef}
            data-testid="chat-reading-column"
            className="w-full max-w-[720px] mx-auto px-6 pt-5"
          >
            <div
              ref={contentRef}
              className="relative w-full"
              style={{ height: virtualizer.getTotalSize() }}
            >
              {items.map((item) => {
                const id = ids[item.index];
                if (id === undefined) {
                  return null;
                }
                return (
                  <div
                    key={item.key}
                    data-index={item.index}
                    data-item-key={String(item.key)}
                    ref={virtualizer.measureElement}
                    className="absolute left-0 top-0 w-full pb-6"
                    style={{ transform: `translateY(${item.start}px)` }}
                  >
                    {renderItem(id, item.index)}
                  </div>
                );
              })}
            </div>
          </div>
        )}
        <div ref={sentinelRef} aria-hidden="true" className="h-px w-full" />
      </div>

      {!followTail ? (
        <div className="pointer-events-none absolute bottom-4 right-5 z-10">
          <Button
            data-testid="chat-jump-to-bottom"
            aria-label="回到底部"
            title="回到底部"
            variant="outline"
            size="icon"
            onClick={scrollToBottom}
            className="pointer-events-auto h-9 w-9 rounded-full border-line-strong bg-elevated text-ink shadow-overlay hover:bg-hover"
          >
            <ArrowDown className="h-4 w-4 text-accent-strong" aria-hidden="true" />
          </Button>
        </div>
      ) : null}
      </div>
    </MessageLayoutChangeContext.Provider>
  );
}
