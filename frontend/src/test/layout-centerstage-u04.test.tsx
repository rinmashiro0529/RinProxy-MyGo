import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/app";
import {
  type InspectorL0TraceData,
  useInspectorStore,
} from "@/features/inspector";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import {
  INSPECTOR_COMPACT_WIDTH_CSS,
  INSPECTOR_MAX_WIDTH_PX,
  INSPECTOR_MIN_WIDTH_PX,
  INSPECTOR_SPLIT_WIDTH_PX,
  INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX,
  LEFT_RAIL_COLLAPSED_WIDTH_PX,
  LEFT_RAIL_NEXUS_EXPANDED_WIDTH_PX,
  LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX,
} from "@/lib/layout-hysteresis";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { installObserverMocks } from "./helpers/observers";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

const SAMPLE_TRACE: InspectorL0TraceData = {
  traceId: "trace-u04-001",
  nodeId: "local",
  nodeName: "本机 :8317",
  isRemote: false,
  metadataOnly: false,
  model: "claude-sonnet-4-5",
  provider: "anthropic",
  protocol: "anthropic",
  status: 200,
  ttftMs: 310,
  totalDurationMs: 1280,
  spans: [
    { id: "gw", label: "Gateway 入站", kind: "gateway", startMs: 0, durationMs: 35 },
    { id: "ttft", label: "TTFT", kind: "ttft", startMs: 35, durationMs: 275 },
    { id: "gen", label: "流式生成", kind: "generation", startMs: 310, durationMs: 970 },
  ],
  tokens: {
    coldInput: 1024,
    cacheRead: 4096,
    cacheWrite: 256,
    output: 512,
  },
  costUsd: 0.014,
};

/**
 * Deterministic 68ch reading-column pixel width calculation:
 * `max-w-[68ch]` at 15px UI reading font (~8px `ch` advance) inside `px-6` (48px total horizontal padding)
 * yields `min(centerStageWidth - 48, 544)`. When `centerStageWidth >= 672px`,
 * `centerStageWidth - 48 >= 624px > 544px`, so the inner 68ch column width is strictly constant (`0px` jump!).
 */
function computeReadingColumnWidthPx(centerStageWidthPx: number): number {
  const MAX_68CH_PX = 68 * 8; // 544px
  const HORIZONTAL_PADDING_PX = 48; // px-6 = 24px * 2
  return Math.min(Math.max(0, centerStageWidthPx - HORIZONTAL_PADDING_PX), MAX_68CH_PX);
}

describe("U04 · CenterStage 68ch Zero-Reflow, Hysteresis Shell & OmniInspectorDock Geometry", () => {
  let observers: ReturnType<typeof installObserverMocks>;
  let queuedFrames: Map<number, FrameRequestCallback>;
  let nextFrameId = 1;

  function flushAnimationFrames() {
    act(() => {
      const pending = [...queuedFrames.entries()];
      queuedFrames.clear();
      for (const [, cb] of pending) {
        cb(16.6);
      }
    });
  }

  function resizeShellTo(widthPx: number) {
    const shell = screen.getByTestId("app-shell");
    act(() => {
      observers.resize(shell, widthPx, 900);
    });
    flushAnimationFrames();
  }

  beforeEach(() => {
    observers = installObserverMocks();
    queuedFrames = new Map();
    nextFrameId = 1;
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
      const id = nextFrameId++;
      queuedFrames.set(id, cb);
      return id;
    });
    vi.stubGlobal("cancelAnimationFrame", (id: number) => {
      queuedFrames.delete(id);
    });

    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useInspectorStore.getState().resetInspectorForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useInspectorStore.getState().resetInspectorForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  it("maintains >= 672px CenterStage net width at W >= 1120px with 0px 68ch reading-column jump and zero Composer remounts across 840 / 1120 / 1104 / 1600 / 1584 sweeps and repeated OmniInspector open/close cycles", async () => {
    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-u04", title: "U04 零折行验证" })],
    });
    setWorkspaceBridgeClient(harness.client);

    render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
    });

    const shell = screen.getByTestId("app-shell");
    const leftRail = screen.getByTestId("left-rail");
    const centerStage = screen.getByTestId("center-stage");
    const composerTextarea = screen.getByLabelText("对话消息输入框");
    fireEvent.change(composerTextarea, {
      target: { value: "持续输入中的草稿，右舱开合不可卸载" },
    });

    // Zero horizontal overflow guards on outer shell and center stage
    expect(shell).toHaveClass("overflow-hidden");
    expect(centerStage).toHaveClass("min-w-0", "flex-1", "overflow-hidden");

    const openInspector = () => {
      act(() => {
        useInspectorStore.getState().openWithEntry({
          level: "L0",
          id: SAMPLE_TRACE.traceId,
          title: SAMPLE_TRACE.model,
          data: SAMPLE_TRACE,
        });
      });
    };

    const closeInspector = () => {
      act(() => {
        useInspectorStore.getState().closeInspector();
      });
    };

    // 1. Compact tier (840px): 48px icon rail + right overlay sheet `clamp(380px, 42vw, 420px)`
    resizeShellTo(840);
    expect(shell).toHaveAttribute("data-layout-tier", "compact");
    expect(leftRail).toHaveAttribute(
      "data-width-px",
      String(LEFT_RAIL_COLLAPSED_WIDTH_PX),
    );
    expect(Number(centerStage.dataset.centerStageWidth)).toBe(
      840 - LEFT_RAIL_COLLAPSED_WIDTH_PX,
    );

    openInspector();
    const compactDock = screen.getByTestId("omni-inspector-dock");
    expect(compactDock).toHaveAttribute("data-presentation", "overlay_sheet");
    expect(compactDock).toHaveAttribute(
      "data-width-css",
      INSPECTOR_COMPACT_WIDTH_CSS,
    );
    // Overlay sheet never shrinks CenterStage width
    expect(Number(centerStage.dataset.centerStageWidth)).toBe(
      840 - LEFT_RAIL_COLLAPSED_WIDTH_PX,
    );

    // 2. Enter split tier at 1120px: Inspector inline 400px + LeftRail auto-collapses to 48px -> CenterStage = exact 672px!
    resizeShellTo(1120);
    expect(shell).toHaveAttribute("data-layout-tier", "split");
    expect(leftRail).toHaveAttribute(
      "data-width-px",
      String(LEFT_RAIL_COLLAPSED_WIDTH_PX),
    );
    const splitDock = screen.getByTestId("omni-inspector-dock");
    expect(splitDock).toHaveAttribute("data-presentation", "inline_dock");
    expect(splitDock).toHaveAttribute(
      "data-width-px",
      String(INSPECTOR_SPLIT_WIDTH_PX),
    );
    const splitOpenCenterWidth = Number(centerStage.dataset.centerStageWidth);
    expect(splitOpenCenterWidth).toBe(672);
    expect(splitOpenCenterWidth).toBeGreaterThanOrEqual(672);
    const baseline68chWidth = computeReadingColumnWidthPx(splitOpenCenterWidth);

    // Repeated open/close cycles at 1120px: >= 672px always, 0px 68ch width jump!
    for (let cycle = 0; cycle < 4; cycle += 1) {
      closeInspector();
      expect(screen.queryByTestId("omni-inspector-dock")).toBeNull();
      expect(leftRail).toHaveAttribute(
        "data-width-px",
        String(LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX),
      );
      const closedCenterWidth = Number(centerStage.dataset.centerStageWidth);
      expect(closedCenterWidth).toBe(1120 - LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX);
      expect(closedCenterWidth).toBeGreaterThanOrEqual(672);
      expect(computeReadingColumnWidthPx(closedCenterWidth)).toBe(
        baseline68chWidth,
      );

      openInspector();
      expect(leftRail).toHaveAttribute(
        "data-width-px",
        String(LEFT_RAIL_COLLAPSED_WIDTH_PX),
      );
      const reopenedCenterWidth = Number(centerStage.dataset.centerStageWidth);
      expect(reopenedCenterWidth).toBe(672);
      expect(computeReadingColumnWidthPx(reopenedCenterWidth)).toBe(
        baseline68chWidth,
      );
    }

    // 3. Hysteresis deadband at 1104px: stays in split tier (zero oscillation!)
    resizeShellTo(1104);
    expect(shell).toHaveAttribute("data-layout-tier", "split");
    expect(screen.getByTestId("omni-inspector-dock")).toHaveAttribute(
      "data-presentation",
      "inline_dock",
    );

    // Stepping below 1104 -> 1103 exits cleanly to compact overlay_sheet
    resizeShellTo(1103);
    expect(shell).toHaveAttribute("data-layout-tier", "compact");
    expect(screen.getByTestId("omni-inspector-dock")).toHaveAttribute(
      "data-presentation",
      "overlay_sheet",
    );

    // 4. Enter tri_pane tier at 1600px: expanded LeftRail (232px Studio) + CenterStage + inline resizable 420px dock
    resizeShellTo(1600);
    expect(shell).toHaveAttribute("data-layout-tier", "tri_pane");
    expect(leftRail).toHaveAttribute(
      "data-width-px",
      String(LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX),
    );
    const triDock = screen.getByTestId("omni-inspector-dock");
    expect(triDock).toHaveAttribute("data-presentation", "inline_dock");
    expect(triDock).toHaveAttribute(
      "data-width-px",
      String(INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX),
    );
    const triCenterWidth = Number(centerStage.dataset.centerStageWidth);
    expect(triCenterWidth).toBe(
      1600 -
        LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX -
        INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX,
    );
    expect(triCenterWidth).toBeGreaterThanOrEqual(672);
    expect(computeReadingColumnWidthPx(triCenterWidth)).toBe(baseline68chWidth);

    // Tri-pane resize handle clamps strictly to [380, 480] and preserves >= 672px CenterStage
    const resizeHandle = screen.getByTestId("omni-inspector-resize-handle");
    for (let i = 0; i < 8; i += 1) {
      fireEvent.keyDown(resizeHandle, { key: "ArrowLeft" });
    }
    expect(triDock).toHaveAttribute(
      "data-width-px",
      String(INSPECTOR_MAX_WIDTH_PX),
    );
    expect(Number(centerStage.dataset.centerStageWidth)).toBe(
      1600 - LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX - INSPECTOR_MAX_WIDTH_PX,
    );
    expect(Number(centerStage.dataset.centerStageWidth)).toBeGreaterThanOrEqual(
      672,
    );
    expect(
      computeReadingColumnWidthPx(Number(centerStage.dataset.centerStageWidth)),
    ).toBe(baseline68chWidth);

    for (let i = 0; i < 10; i += 1) {
      fireEvent.keyDown(resizeHandle, { key: "ArrowRight" });
    }
    expect(triDock).toHaveAttribute(
      "data-width-px",
      String(INSPECTOR_MIN_WIDTH_PX),
    );
    expect(Number(centerStage.dataset.centerStageWidth)).toBeGreaterThanOrEqual(
      672,
    );

    // 5. Hysteresis deadband at 1584px: holds tri_pane without flicker!
    resizeShellTo(1584);
    expect(shell).toHaveAttribute("data-layout-tier", "tri_pane");
    expect(leftRail).toHaveAttribute(
      "data-width-px",
      String(LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX),
    );
    expect(Number(centerStage.dataset.centerStageWidth)).toBeGreaterThanOrEqual(
      672,
    );

    // Switch lens to Nexus in tri_pane -> LeftRail switches smoothly to 184px
    fireEvent.click(
      within(screen.getByTestId("lens-switcher")).getByRole("button", {
        name: "控制台",
      }),
    );
    expect(leftRail).toHaveAttribute(
      "data-width-px",
      String(LEFT_RAIL_NEXUS_EXPANDED_WIDTH_PX),
    );
    expect(Number(centerStage.dataset.centerStageWidth)).toBeGreaterThanOrEqual(
      672,
    );

    // Return to Studio -> exact same Composer DOM node and draft preserved (0 remounts!)
    fireEvent.click(
      within(screen.getByTestId("lens-switcher")).getByRole("button", {
        name: "对话",
      }),
    );
    expect(screen.getByLabelText("对话消息输入框")).toBe(composerTextarea);
    expect(composerTextarea).toHaveValue(
      "持续输入中的草稿，右舱开合不可卸载",
    );

    // 6. Dual-store synchronization: navigation-store pushInspector opens dock & Esc closes cleanly
    closeInspector();
    act(() => {
      useNavigationStore.getState().pushInspector(
        { id: "route-u04", kind: "trace", level: "L0", title: "Trace 导航栈" },
        "topbar-settings-btn",
      );
    });
    expect(screen.getByTestId("omni-inspector-dock")).toBeInTheDocument();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByTestId("omni-inspector-dock")).toBeNull();
    expect(useNavigationStore.getState().inspectorOpen).toBe(false);
    expect(useInspectorStore.getState().open).toBe(false);
  });
});
