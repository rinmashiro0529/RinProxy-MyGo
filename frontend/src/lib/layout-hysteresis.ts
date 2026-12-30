export type LayoutTier = "compact" | "split" | "tri_pane";
export type WorkspaceLens = "studio" | "nexus";
export type InspectorPresentationMode = "overlay_sheet" | "inline_dock";

export const MIN_APP_WIDTH_PX = 840;
export const SPLIT_ENTER_WIDTH_PX = 1120;
export const SPLIT_EXIT_WIDTH_PX = 1104;
export const TRI_PANE_ENTER_WIDTH_PX = 1600;
export const TRI_PANE_EXIT_WIDTH_PX = 1584;
export const HYSTERESIS_DEADBAND_PX = 16;

export const LEFT_RAIL_COLLAPSED_WIDTH_PX = 48;
export const LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX = 232;
export const LEFT_RAIL_NEXUS_EXPANDED_WIDTH_PX = 184;

export const INSPECTOR_SPLIT_WIDTH_PX = 400;
export const INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX = 420;
export const INSPECTOR_MIN_WIDTH_PX = 380;
export const INSPECTOR_MAX_WIDTH_PX = 480;
export const INSPECTOR_COMPACT_WIDTH_CSS = "clamp(380px, 42vw, 420px)";

export interface LayoutGeometryInput {
  readonly tier: LayoutTier;
  readonly lens: WorkspaceLens;
  readonly inspectorOpen: boolean;
  readonly preferredInspectorWidthPx?: number;
  readonly leftRailUserCollapsed?: boolean;
}

export interface LayoutGeometry {
  readonly tier: LayoutTier;
  readonly leftRailWidthPx: number;
  readonly leftRailExpanded: boolean;
  readonly inspectorMode: InspectorPresentationMode;
  readonly inspectorWidthPx: number;
  readonly inspectorWidthCss: string;
}

/**
 * Evaluates the 3-tier responsive layout state machine with symmetric 16px
 * hysteresis deadbands (`[1104, 1120)` and `[1584, 1600)`) to eliminate resize
 * boundary flicker while dragging desktop windows.
 */
export function evaluateLayoutTier(
  prevTier: LayoutTier | null | undefined,
  widthPx: number,
): LayoutTier {
  if (!Number.isFinite(widthPx) || widthPx < MIN_APP_WIDTH_PX) {
    return "compact";
  }

  if (prevTier === "tri_pane") {
    if (widthPx < SPLIT_EXIT_WIDTH_PX) {
      return "compact";
    }
    if (widthPx < TRI_PANE_EXIT_WIDTH_PX) {
      return "split";
    }
    return "tri_pane";
  }

  if (prevTier === "split") {
    if (widthPx >= TRI_PANE_ENTER_WIDTH_PX) {
      return "tri_pane";
    }
    if (widthPx < SPLIT_EXIT_WIDTH_PX) {
      return "compact";
    }
    return "split";
  }

  // Initial evaluation (`null` / `undefined`) or coming from `"compact"`.
  if (widthPx >= TRI_PANE_ENTER_WIDTH_PX) {
    return "tri_pane";
  }
  if (widthPx >= SPLIT_ENTER_WIDTH_PX) {
    return "split";
  }
  return "compact";
}

export function clampInspectorWidth(widthPx: number): number {
  if (!Number.isFinite(widthPx)) {
    return INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX;
  }
  return Math.min(
    INSPECTOR_MAX_WIDTH_PX,
    Math.max(INSPECTOR_MIN_WIDTH_PX, Math.round(widthPx)),
  );
}

export function expandedLeftRailWidthForLens(lens: WorkspaceLens): number {
  return lens === "studio"
    ? LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX
    : LEFT_RAIL_NEXUS_EXPANDED_WIDTH_PX;
}

/**
 * Resolves exact left-rail & right-slot geometry for the active tier and lens:
 * - `compact`: 48px icon rail + right overlay Sheet `clamp(380px, 42vw, 420px)`
 * - `split`: inspector open -> 48px rail + 400px inline dock;
 *            inspector closed -> expanded rail (232px Studio / 184px Nexus) unless user collapsed
 * - `tri_pane`: permanently expanded rail (232px Studio / 184px Nexus) + inline dock `[380, 480]` (default 420px)
 */
export function resolveLayoutGeometry({
  tier,
  lens,
  inspectorOpen,
  preferredInspectorWidthPx,
  leftRailUserCollapsed = false,
}: LayoutGeometryInput): LayoutGeometry {
  const expandedWidth = expandedLeftRailWidthForLens(lens);

  if (tier === "compact") {
    return {
      tier,
      leftRailWidthPx: LEFT_RAIL_COLLAPSED_WIDTH_PX,
      leftRailExpanded: false,
      inspectorMode: "overlay_sheet",
      inspectorWidthPx: INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX,
      inspectorWidthCss: INSPECTOR_COMPACT_WIDTH_CSS,
    };
  }

  if (tier === "split") {
    const leftExpanded = !inspectorOpen && !leftRailUserCollapsed;
    return {
      tier,
      leftRailWidthPx: leftExpanded
        ? expandedWidth
        : LEFT_RAIL_COLLAPSED_WIDTH_PX,
      leftRailExpanded: leftExpanded,
      inspectorMode: "inline_dock",
      inspectorWidthPx: INSPECTOR_SPLIT_WIDTH_PX,
      inspectorWidthCss: `${INSPECTOR_SPLIT_WIDTH_PX}px`,
    };
  }

  const triPaneInspectorWidth = clampInspectorWidth(
    preferredInspectorWidthPx ?? INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX,
  );
  return {
    tier,
    leftRailWidthPx: expandedWidth,
    leftRailExpanded: true,
    inspectorMode: "inline_dock",
    inspectorWidthPx: triPaneInspectorWidth,
    inspectorWidthCss: `${triPaneInspectorWidth}px`,
  };
}

export interface RafResizeBatcherOptions {
  readonly requestFrame?: (cb: FrameRequestCallback) => number;
  readonly cancelFrame?: (handle: number) => void;
}

export interface RafResizeBatcher {
  schedule(widthPx: number): void;
  flush(): void;
  cancel(): void;
  isPending(): boolean;
  getCommitCount(): number;
}

/**
 * Coalesces high-frequency `ResizeObserver` / `window.resize` updates so at most
 * one layout width commit is emitted per animation frame.
 */
export function createRafResizeBatcher(
  onCommit: (widthPx: number) => void,
  options?: RafResizeBatcherOptions,
): RafResizeBatcher {
  const reqFrame: (cb: FrameRequestCallback) => number =
    options?.requestFrame ??
    ((cb) => {
      if (typeof globalThis.requestAnimationFrame === "function") {
        return globalThis.requestAnimationFrame(cb);
      }
      return Number(globalThis.setTimeout(() => cb(Date.now()), 16));
    });

  const cancelFrame: (handle: number) => void =
    options?.cancelFrame ??
    ((handle) => {
      if (typeof globalThis.cancelAnimationFrame === "function") {
        globalThis.cancelAnimationFrame(handle);
        return;
      }
      globalThis.clearTimeout(handle);
    });

  let frameHandle: number | null = null;
  let pendingWidth: number | null = null;
  let lastCommittedWidth: number | null = null;
  let commitCount = 0;

  const commitPending = () => {
    frameHandle = null;
    if (pendingWidth === null) {
      return;
    }
    const nextWidth = pendingWidth;
    pendingWidth = null;
    if (lastCommittedWidth === nextWidth) {
      return;
    }
    lastCommittedWidth = nextWidth;
    commitCount += 1;
    onCommit(nextWidth);
  };

  return {
    schedule(widthPx: number) {
      if (!Number.isFinite(widthPx)) {
        return;
      }
      const normalized = Math.floor(widthPx);
      pendingWidth = normalized;
      if (frameHandle !== null) {
        return;
      }
      frameHandle = reqFrame(() => {
        commitPending();
      });
    },

    flush() {
      if (frameHandle !== null) {
        cancelFrame(frameHandle);
      }
      commitPending();
    },

    cancel() {
      if (frameHandle !== null) {
        cancelFrame(frameHandle);
        frameHandle = null;
      }
      pendingWidth = null;
    },

    isPending() {
      return frameHandle !== null;
    },

    getCommitCount() {
      return commitCount;
    },
  };
}

export interface HysteresisLayoutController {
  readonly getTier: () => LayoutTier;
  readonly getLastWidth: () => number;
  readonly scheduleWidth: (widthPx: number) => void;
  readonly flush: () => void;
  readonly dispose: () => void;
}

/**
 * Convenience controller wiring `evaluateLayoutTier` onto `createRafResizeBatcher`
 * so resize observers emit at most one tier transition per animation frame.
 */
export function createHysteresisLayoutController(
  initialWidthPx: number,
  onTierChange: (tier: LayoutTier, widthPx: number) => void,
  options?: RafResizeBatcherOptions,
): HysteresisLayoutController {
  let currentWidth = Number.isFinite(initialWidthPx)
    ? Math.floor(initialWidthPx)
    : MIN_APP_WIDTH_PX;
  let currentTier = evaluateLayoutTier(null, currentWidth);

  const batcher = createRafResizeBatcher((nextWidth) => {
    currentWidth = nextWidth;
    const nextTier = evaluateLayoutTier(currentTier, nextWidth);
    if (nextTier !== currentTier) {
      currentTier = nextTier;
      onTierChange(nextTier, nextWidth);
    }
  }, options);

  return {
    getTier: () => currentTier,
    getLastWidth: () => currentWidth,
    scheduleWidth: (widthPx) => batcher.schedule(widthPx),
    flush: () => batcher.flush(),
    dispose: () => batcher.cancel(),
  };
}
