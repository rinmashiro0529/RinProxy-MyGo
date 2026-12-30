import * as DialogPrimitive from "@radix-ui/react-dialog";
import { ArrowLeft, ChevronRight, Layers, X } from "lucide-react";
import { type KeyboardEvent, type PointerEvent, useCallback, useEffect } from "react";
import { IconButton } from "@/components/ui/icon-button";
import { ArtifactDrawer } from "@/features/chat/artifact-drawer";
import { OmniInspector, useInspectorStore } from "@/features/inspector";
import {
  clampInspectorWidth,
  INSPECTOR_MAX_WIDTH_PX,
  INSPECTOR_MIN_WIDTH_PX,
  type LayoutGeometry,
} from "@/lib/layout-hysteresis";
import { cn } from "@/lib/utils";
import { useFleetStore } from "@/stores/fleet-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { usePreviewStore } from "@/stores/preview-store";

export interface OmniInspectorDockProps {
  readonly geometry: LayoutGeometry;
  readonly onResizeWidthPx?: (widthPx: number) => void;
}

function formatFallbackRouteTitle(kind: string, title?: string): string {
  if (title && title.trim().length > 0) {
    return title;
  }
  switch (kind) {
    case "trace":
      return "请求详情";
    case "account":
      return "账号详情";
    case "route-dry-run":
      return "路由测试";
    case "change-plan":
      return "变更确认";
    case "artifact":
      return "预览详情";
    default:
      return "详情";
  }
}

/**
 * Hysteresis-driven right-slot container for `<OmniInspector />`:
 * - `compact` (`< 1120px` / exit `< 1104px`): right overlay Sheet `clamp(380px, 42vw, 420px)`
 * - `split` (`[1120, 1600)`): inline docked right pane `400px` while `LeftRail` collapses to `48px`
 * - `tri_pane` (`>= 1600px`): inline resizable right pane `[380, 480]` (default `420px`)
 *
 * Uses `useInspectorStore` as primary source of truth while synchronizing open/close state
 * with `useNavigationStore` (`U06` / `U14` dual compatibility).
 */
export function OmniInspectorDock({
  geometry,
  onResizeWidthPx,
}: OmniInspectorDockProps) {
  const inspectorStoreOpen = useInspectorStore((s) => s.open);
  const inspectorStoreMode = useInspectorStore((s) => s.mode);
  const inspectorTopEntry = useInspectorStore(
    (s) => s.stack[s.stack.length - 1] ?? null,
  );
  const closeInspectorStore = useInspectorStore((s) => s.closeInspector);

  const navInspectorOpen = useNavigationStore((s) => s.inspectorOpen);
  const navInspectorStack = useNavigationStore((s) => s.inspectorStack);
  const popNavInspector = useNavigationStore((s) => s.popInspector);
  const closeNavInspector = useNavigationStore((s) => s.closeInspector);
  const activeLens = useNavigationStore((s) => s.activeLens);
  const nexusCabin = useNavigationStore((s) => s.nexusCabin);

  const dockedArtifactOpen = usePreviewStore(
    (s) => s.open && s.mode === "docked",
  );

  const evaluateRouteDryRun = useFleetStore((s) => s.evaluateRouteDryRun);

  const entityHiddenOnInactiveCabin =
    inspectorStoreOpen &&
    inspectorStoreMode === "stack" &&
    inspectorTopEntry?.level === "entity" &&
    (activeLens !== "nexus" ||
      ((inspectorTopEntry.entityKind === "quota-account" ||
        inspectorTopEntry.entityKind === "admin-account") &&
        nexusCabin !== "pool") ||
      ((inspectorTopEntry.entityKind === "admin-provider" ||
        inspectorTopEntry.entityKind === "admin-plugin") &&
        nexusCabin !== "nodes"));

  const effectiveInspectorStoreOpen =
    inspectorStoreOpen && !entityHiddenOnInactiveCabin;

  const isOpen =
    effectiveInspectorStoreOpen || navInspectorOpen || dockedArtifactOpen;
  const isOverlay = geometry.inspectorMode === "overlay_sheet";

  const handleCloseAll = useCallback(() => {
    if (useInspectorStore.getState().open) {
      closeInspectorStore();
    }
    if (useNavigationStore.getState().inspectorOpen) {
      const triggerId = closeNavInspector();
      if (triggerId && typeof document !== "undefined") {
        const trigger = document.getElementById(triggerId);
        if (trigger && typeof trigger.focus === "function") {
          trigger.focus();
        }
      }
    }
    const preview = usePreviewStore.getState();
    if (preview.open && preview.mode === "docked") {
      void preview.closePreview();
    }
  }, [closeInspectorStore, closeNavInspector]);

  // Escape handling for navigation-store fallback stack when `useInspectorStore` is closed
  // (in overlay mode Radix DialogPrimitive owns Escape cleanly).
  useEffect(() => {
    if (isOverlay || dockedArtifactOpen || effectiveInspectorStoreOpen || !navInspectorOpen) {
      return;
    }
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing) {
        return;
      }
      if (event.key === "Escape") {
        event.preventDefault();
        const triggerId = popNavInspector();
        if (triggerId && typeof document !== "undefined") {
          const trigger = document.getElementById(triggerId);
          if (trigger && typeof trigger.focus === "function") {
            trigger.focus();
          }
        }
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [isOverlay, dockedArtifactOpen, inspectorStoreOpen, navInspectorOpen, popNavInspector]);

  if (!isOpen) {
    return null;
  }

  const isResizable = geometry.tier === "tri_pane" && Boolean(onResizeWidthPx);

  const handleResizePointerDown = (event: PointerEvent<HTMLDivElement>) => {
    if (!isResizable || !onResizeWidthPx) {
      return;
    }
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = geometry.inspectorWidthPx;

    const handleMove = (moveEvent: globalThis.PointerEvent) => {
      const delta = startX - moveEvent.clientX;
      onResizeWidthPx(clampInspectorWidth(startWidth + delta));
    };

    const handleUp = () => {
      window.removeEventListener("pointermove", handleMove);
      window.removeEventListener("pointerup", handleUp);
    };

    window.addEventListener("pointermove", handleMove);
    window.addEventListener("pointerup", handleUp);
  };

  const handleResizeKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (!isResizable || !onResizeWidthPx) {
      return;
    }
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      onResizeWidthPx(clampInspectorWidth(geometry.inspectorWidthPx + 16));
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      onResizeWidthPx(clampInspectorWidth(geometry.inspectorWidthPx - 16));
    }
  };

  const handleDryRun = async (spec: Parameters<typeof evaluateRouteDryRun>[0]) => {
    const result = await evaluateRouteDryRun(spec);
    if (!result) {
      throw new Error("dry_run_unavailable");
    }
    return result;
  };

  const fallbackTop = navInspectorStack[navInspectorStack.length - 1] ?? null;

  const content = dockedArtifactOpen ? (
    <div className="flex h-full min-h-0 w-full flex-col [&>aside]:!w-full [&>aside]:max-w-full [&>aside]:min-w-0">
      <ArtifactDrawer />
    </div>
  ) : effectiveInspectorStoreOpen ? (
    <OmniInspector
      tier={geometry.tier}
      widthPx={geometry.inspectorWidthPx}
      evaluateRouteDryRun={handleDryRun}
      className={
        isOverlay
          ? "static inset-auto h-full w-full border-l-0 shadow-none"
          : "w-full"
      }
    />
  ) : (
    <aside
      aria-label="详情面板"
      data-testid="omni-inspector"
      data-inspector-mode="stack"
      data-inspector-tier={geometry.tier}
      data-stack-depth={navInspectorStack.length}
      className="flex h-full min-h-0 w-full flex-col overflow-hidden border-l border-line bg-canvas"
    >
      <header className="flex shrink-0 items-center justify-between gap-2 border-b border-line bg-surface px-3 py-2">
        <div className="flex min-w-0 flex-1 items-center gap-1.5">
          {navInspectorStack.length > 1 ? (
            <IconButton
              label="返回上一层"
              size="icon-sm"
              data-testid="omni-inspector-back-btn"
              onClick={() => void popNavInspector()}
              icon={<ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />}
            />
          ) : (
            <span className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-xs bg-subtle text-ink-secondary">
              <Layers className="h-3.5 w-3.5" aria-hidden="true" />
            </span>
          )}
          <nav
            aria-label="详情层级面包屑"
            className="flex min-w-0 flex-1 items-center gap-0.5 overflow-hidden text-micro"
          >
            {navInspectorStack.map((route, idx) => (
              <span
                key={`${route.id}-${idx}`}
                className="inline-flex min-w-0 items-center gap-0.5"
              >
                {idx > 0 ? (
                  <ChevronRight
                    className="h-3 w-3 shrink-0 text-ink-faint"
                    aria-hidden="true"
                  />
                ) : null}
                <span className="truncate font-medium text-ink">
                  {formatFallbackRouteTitle(route.kind, route.title)}
                </span>
              </span>
            ))}
          </nav>
        </div>
        <IconButton
          label="关闭详情 (Esc)"
          size="icon-sm"
          data-testid="omni-inspector-close-btn"
          onClick={handleCloseAll}
          icon={<X className="h-3.5 w-3.5" aria-hidden="true" />}
        />
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto p-4 text-meta text-ink-secondary">
        {fallbackTop ? (
          <div className="space-y-1">
            <div className="font-semibold text-ink">
              {formatFallbackRouteTitle(fallbackTop.kind, fallbackTop.title)}
            </div>
            <div className="font-mono text-micro text-ink-muted">
              {fallbackTop.id}
            </div>
          </div>
        ) : null}
      </div>
    </aside>
  );

  if (isOverlay) {
    return (
      <DialogPrimitive.Root
        open={isOpen}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) {
            handleCloseAll();
          }
        }}
      >
        <DialogPrimitive.Portal>
          <DialogPrimitive.Overlay
            data-testid="omni-inspector-scrim"
            className="ui-overlay-motion fixed inset-x-0 bottom-0 top-10 z-30 bg-scrim"
          />
          <DialogPrimitive.Content
            data-testid="omni-inspector-dock"
            data-presentation="overlay_sheet"
            data-side="right"
            data-tier={geometry.tier}
            data-width-css={geometry.inspectorWidthCss}
            style={{ width: geometry.inspectorWidthCss }}
            onEscapeKeyDown={(event) => {
              const insp = useInspectorStore.getState();
              if (insp.open && insp.stack.length > 1) {
                event.preventDefault();
                insp.popEntry();
                return;
              }
              const nav = useNavigationStore.getState();
              if (!insp.open && nav.inspectorOpen && nav.inspectorStack.length > 1) {
                event.preventDefault();
                popNavInspector();
              }
            }}
            className="ui-sheet-motion fixed bottom-0 right-0 top-10 z-40 flex min-h-0 flex-col overflow-hidden border-l border-line-strong bg-sheet shadow-overlay focus:outline-none"
          >
            <DialogPrimitive.Title className="sr-only">
              {dockedArtifactOpen ? "交互预览面板" : "详情面板"}
            </DialogPrimitive.Title>
            <DialogPrimitive.Description className="sr-only">
              {dockedArtifactOpen
                ? "在右侧抽屉中预览或查看交互产物源码。"
                : "在右侧面板中查看请求、账号、路由或变更详情。"}
            </DialogPrimitive.Description>
            {content}
          </DialogPrimitive.Content>
        </DialogPrimitive.Portal>
      </DialogPrimitive.Root>
    );
  }

  return (
    <div
      data-testid="omni-inspector-dock"
      data-presentation="inline_dock"
      data-tier={geometry.tier}
      data-width-px={geometry.inspectorWidthPx}
      style={{ width: `${geometry.inspectorWidthPx}px` }}
      className="relative flex h-full min-h-0 shrink-0 flex-col overflow-hidden"
    >
      {isResizable ? (
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="调整详情面板宽度"
          aria-valuemin={INSPECTOR_MIN_WIDTH_PX}
          aria-valuemax={INSPECTOR_MAX_WIDTH_PX}
          aria-valuenow={geometry.inspectorWidthPx}
          tabIndex={0}
          data-testid="omni-inspector-resize-handle"
          onPointerDown={handleResizePointerDown}
          onKeyDown={handleResizeKeyDown}
          className={cn(
            "absolute inset-y-0 left-0 z-20 w-1.5 cursor-col-resize bg-transparent transition-colors duration-[var(--dur-instant)] hover:bg-focus-ring/40 focus-visible:bg-focus-ring/55 focus-visible:outline-none",
          )}
        />
      ) : null}
      {content}
    </div>
  );
}
