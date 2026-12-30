import { ArrowLeft, ChevronRight, Layers, X } from "lucide-react";
import { motion, useReducedMotion } from "motion/react";
import { type ReactNode, useEffect, useRef } from "react";
import type {
  DistributeCredentialRefRequest,
  DistributeCredentialResult,
  WriteOutcome,
} from "@/bindings/system";
import { IconButton } from "@/components/ui/icon-button";
import { ArtifactDrawer } from "@/features/chat/artifact-drawer";
import {
  clampInspectorWidth,
  INSPECTOR_COMPACT_WIDTH_CSS,
  INSPECTOR_SPLIT_WIDTH_PX,
  INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX,
  type LayoutTier,
} from "@/lib/layout-hysteresis";
import { EASE_SNAPPY } from "@/lib/motion-tokens";
import { cn } from "@/lib/utils";
import { AccountL1View } from "./account-l1-view";
import { ChangePlanL3View } from "./change-plan-l3-view";
import {
  getInspectorEntityRenderer,
  useInspectorStore,
} from "./inspector-store";
import {
  INSPECTOR_LEVEL_LABELS,
  type InspectorL0TraceData,
  type InspectorL1AccountData,
  type InspectorL2RouteData,
  type InspectorL3ChangePlanData,
  type InspectorStackEntry,
  type RouteDryRunEvaluator,
  type TracePayloadLoader,
} from "./inspector-types";
import { RouteL2View } from "./route-l2-view";
import { TraceL0View } from "./trace-l0-view";

function isEditableEventTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) {
    return false;
  }
  const tag = target.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") {
    return true;
  }
  return target.isContentEditable;
}

function resolveBreadcrumbLabel(entry: InspectorStackEntry): string {
  if (entry.level === "entity") {
    if (entry.title && entry.subtitle && entry.title !== entry.subtitle) {
      return `${entry.title} · ${entry.subtitle}`;
    }
    return entry.title || entry.subtitle || "详情";
  }
  return INSPECTOR_LEVEL_LABELS[entry.level];
}

export interface OmniInspectorProps {
  readonly tier?: LayoutTier;
  readonly widthPx?: number;
  readonly artifactSlot?: ReactNode;
  readonly loadTracePayload?: TracePayloadLoader;
  readonly evaluateRouteDryRun?: RouteDryRunEvaluator;
  readonly onForkTrace?: (
    trace: InspectorL0TraceData,
    mode: "exact" | "blank",
  ) => void;
  readonly onDistributeCredential?: (
    req: DistributeCredentialRefRequest,
  ) => Promise<DistributeCredentialResult>;
  readonly onReconcileChangePlan?: (changeId: string) => Promise<WriteOutcome>;
  /** Triggered on ↑/↓ while detail panel is open for 0ms adjacent-row inspection. */
  readonly onStepAdjacentRow?: (direction: "prev" | "next") => void;
  readonly className?: string;
}

/**
 * Unified right-side detail panel supporting `Artifact` preview, registered
 * `entity` detail views, and directional detail navigation.
 */
export function OmniInspector({
  tier = "split",
  widthPx,
  artifactSlot,
  loadTracePayload,
  evaluateRouteDryRun,
  onForkTrace,
  onDistributeCredential,
  onReconcileChangePlan,
  onStepAdjacentRow,
  className,
}: OmniInspectorProps) {
  const open = useInspectorStore((s) => s.open);
  const mode = useInspectorStore((s) => s.mode);
  const stack = useInspectorStore((s) => s.stack);
  const transitionMode = useInspectorStore((s) => s.transitionMode);
  const transitionRevision = useInspectorStore((s) => s.transitionRevision);
  const pushEntry = useInspectorStore((s) => s.pushEntry);
  const popEntry = useInspectorStore((s) => s.popEntry);
  const jumpToDepth = useInspectorStore((s) => s.jumpToDepth);
  const closeInspector = useInspectorStore((s) => s.closeInspector);

  const prefersReducedMotion = useReducedMotion();
  const containerRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (!open) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229) {
        return;
      }
      const container = containerRef.current;
      const targetNode = event.target instanceof Node ? event.target : null;
      const insideInspector = Boolean(
        container && targetNode && container.contains(targetNode),
      );
      if (typeof document !== "undefined" && !insideInspector) {
        const openDialogs = document.querySelectorAll(
          '[role="dialog"][data-state="open"], [data-testid="command-palette"], [data-testid="settings-modal-dialog"]',
        );
        const hasTopLevelModal = Array.from(openDialogs).some(
          (el) =>
            el !== container &&
            !container?.contains(el) &&
            !el.contains(container),
        );
        if (hasTopLevelModal) {
          return;
        }
      }
      if (event.key === "Escape") {
        event.preventDefault();
        popEntry();
        return;
      }
      if (event.altKey && event.key === "ArrowLeft") {
        if (useInspectorStore.getState().stack.length > 1) {
          event.preventDefault();
          popEntry();
        }
        return;
      }
      if (
        onStepAdjacentRow &&
        !event.altKey &&
        !event.ctrlKey &&
        !event.metaKey &&
        !isEditableEventTarget(event.target)
      ) {
        if (event.key === "ArrowDown") {
          event.preventDefault();
          onStepAdjacentRow("next");
        } else if (event.key === "ArrowUp") {
          event.preventDefault();
          onStepAdjacentRow("prev");
        }
      }
    };

    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [onStepAdjacentRow, open, popEntry]);

  if (!open) {
    return null;
  }

  const isOverlaySheet = tier === "compact";
  const resolvedWidthCss = isOverlaySheet
    ? INSPECTOR_COMPACT_WIDTH_CSS
    : tier === "split"
      ? `${widthPx ?? INSPECTOR_SPLIT_WIDTH_PX}px`
      : `${clampInspectorWidth(widthPx ?? INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX)}px`;

  if (mode === "artifact") {
    return (
      <div
        ref={(el) => {
          containerRef.current = el;
        }}
        data-testid="omni-inspector"
        data-inspector-mode="artifact"
        data-inspector-tier={tier}
        style={{ width: resolvedWidthCss }}
        className={cn(
          "flex h-full min-h-0 shrink-0 flex-col",
          isOverlaySheet
            ? "fixed bottom-0 right-0 top-10 z-40 border-l border-line-strong bg-sheet shadow-overlay"
            : "border-l border-line bg-canvas",
          className,
        )}
      >
        {artifactSlot ?? <ArtifactDrawer />}
      </div>
    );
  }

  const topEntry = stack[stack.length - 1] ?? null;
  if (!topEntry) {
    return null;
  }

  const canGoBack = stack.length > 1;
  const isInstant = transitionMode === "instant" || Boolean(prefersReducedMotion);
  const enterOffsetX = isInstant ? 0 : transitionMode === "pop" ? -16 : 16;
  const motionDurationSec = isInstant ? 0 : 0.16;
  const motionKey = `depth-${stack.length}-${topEntry.level}-${transitionRevision}`;

  const handleDrillL1 = (account: InspectorL1AccountData) => {
    pushEntry({
      level: "L1",
      id: account.accountId,
      title: account.displayName,
      data: account,
    });
  };

  const handleDrillL2 = (route: InspectorL2RouteData) => {
    pushEntry({
      level: "L2",
      id: route.matchedRuleId ?? route.query,
      title: route.matchedRuleName ?? "路由规则",
      data: route,
    });
  };

  const handleDrillL3 = (plan: InspectorL3ChangePlanData) => {
    pushEntry({
      level: "L3",
      id: plan.changeId,
      title: plan.intentKind,
      data: plan,
    });
  };

  return (
    <aside
      ref={containerRef}
      aria-label="详情面板"
      data-testid="omni-inspector"
      data-inspector-mode="stack"
      data-inspector-tier={tier}
      data-inspector-level={topEntry.level}
      data-stack-depth={stack.length}
      data-transition-mode={transitionMode}
      data-transition-duration-ms={transitionMode === "instant" ? "0" : "160"}
      style={{ width: resolvedWidthCss }}
      className={cn(
        "flex h-full min-h-0 shrink-0 flex-col overflow-hidden",
        isOverlaySheet
          ? "fixed bottom-0 right-0 top-10 z-40 border-l border-line-strong bg-sheet shadow-overlay"
          : "border-l border-line bg-canvas",
        className,
      )}
    >
      {/* Top Breadcrumb & Navigation Bar */}
      <header className="flex shrink-0 items-center justify-between gap-2 border-b border-line bg-surface px-3 py-2">
        <div className="flex min-w-0 flex-1 items-center gap-1.5">
          {canGoBack ? (
            <IconButton
              label="返回上一级 (Alt+←)"
              size="icon-sm"
              data-testid="omni-inspector-back-btn"
              onClick={popEntry}
              icon={<ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />}
            />
          ) : (
            <span className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-xs bg-subtle text-ink-secondary">
              <Layers className="h-3.5 w-3.5" aria-hidden="true" />
            </span>
          )}

          <nav
            aria-label="详情导航路径"
            data-testid="omni-inspector-breadcrumbs"
            className="flex min-w-0 flex-1 items-center gap-0.5 overflow-hidden text-micro"
          >
            {stack.map((entry, idx) => {
              const isCurrent = idx === stack.length - 1;
              const crumbLabel = resolveBreadcrumbLabel(entry);
              return (
                <span
                  key={`${entry.level}-${idx}`}
                  className="inline-flex min-w-0 items-center gap-0.5"
                >
                  {idx > 0 ? (
                    <ChevronRight
                      className="h-3 w-3 shrink-0 text-ink-faint"
                      aria-hidden="true"
                    />
                  ) : null}
                  {isCurrent ? (
                    <span
                      aria-current="page"
                      className="truncate font-semibold text-ink"
                    >
                      {crumbLabel}
                    </span>
                  ) : (
                    <button
                      type="button"
                      data-testid={`omni-breadcrumb-${entry.level}`}
                      onClick={() => jumpToDepth(idx)}
                      className="truncate rounded-xs px-1 py-0.5 text-ink-muted hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                    >
                      {crumbLabel}
                    </button>
                  )}
                </span>
              );
            })}
          </nav>
        </div>

        <IconButton
          label="关闭详情面板 (Esc)"
          size="icon-sm"
          data-testid="omni-inspector-close-btn"
          onClick={closeInspector}
          icon={<X className="h-3.5 w-3.5" aria-hidden="true" />}
        />
      </header>

      {/* Directional Push/Pop or 0ms Instant Content Slot */}
      <div className="relative min-h-0 flex-1 overflow-y-auto overflow-x-hidden p-4">
        <motion.div
          key={motionKey}
          data-testid="omni-inspector-motion-pane"
          data-transition-mode={transitionMode}
          data-transition-duration-ms={transitionMode === "instant" ? "0" : "160"}
          initial={isInstant ? false : { opacity: 0, x: enterOffsetX }}
          animate={{ opacity: 1, x: 0 }}
          transition={{ duration: motionDurationSec, ease: EASE_SNAPPY }}
        >
          {topEntry.level === "entity" ? (
            <div
              data-testid={`inspector-entity-${topEntry.entityKind}`}
              className="space-y-4"
            >
              {getInspectorEntityRenderer(topEntry.entityKind)?.(
                topEntry.id,
              ) ?? (
                <p className="text-meta text-ink-muted">
                  未找到该项目的详情视图。
                </p>
              )}
            </div>
          ) : topEntry.level === "L0" ? (
            <TraceL0View
              data={topEntry.data}
              loadTracePayload={loadTracePayload}
              onForkTrace={onForkTrace}
              onDrillToAccount={handleDrillL1}
              onDrillToRoute={handleDrillL2}
            />
          ) : topEntry.level === "L1" ? (
            <AccountL1View
              data={topEntry.data}
              onDistributeCredential={onDistributeCredential}
              onDrillToRoute={handleDrillL2}
              onDrillToChangePlan={handleDrillL3}
            />
          ) : topEntry.level === "L2" ? (
            <RouteL2View
              data={topEntry.data}
              evaluateRouteDryRun={evaluateRouteDryRun}
              onDrillToChangePlan={handleDrillL3}
            />
          ) : (
            <ChangePlanL3View
              data={topEntry.data}
              onReconcile={onReconcileChangePlan}
            />
          )}
        </motion.div>
      </div>
    </aside>
  );
}
