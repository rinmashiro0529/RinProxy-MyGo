import { describe, expect, it, vi } from "vitest";
import {
  clampInspectorWidth,
  createHysteresisLayoutController,
  createRafResizeBatcher,
  evaluateLayoutTier,
  INSPECTOR_COMPACT_WIDTH_CSS,
  INSPECTOR_MAX_WIDTH_PX,
  INSPECTOR_MIN_WIDTH_PX,
  INSPECTOR_SPLIT_WIDTH_PX,
  INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX,
  LEFT_RAIL_COLLAPSED_WIDTH_PX,
  LEFT_RAIL_NEXUS_EXPANDED_WIDTH_PX,
  LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX,
  type LayoutTier,
  resolveLayoutGeometry,
} from "@/lib/layout-hysteresis";

describe("U03 · 3-Tier Hysteresis Breakpoint State Machine & rAF Single-Commit Coalescing", () => {
  it("sweeps 840 -> 1119 -> 1120 -> 1110 -> 1104 -> 1103 -> 1599 -> 1600 -> 1590 -> 1583 with zero deadband oscillation", () => {
    const sweep: ReadonlyArray<{ width: number; expected: LayoutTier }> = [
      { width: 840, expected: "compact" },
      { width: 1119, expected: "compact" },
      { width: 1120, expected: "split" },
      { width: 1110, expected: "split" },
      { width: 1104, expected: "split" },
      { width: 1103, expected: "compact" },
      { width: 1599, expected: "split" },
      { width: 1600, expected: "tri_pane" },
      { width: 1590, expected: "tri_pane" },
      { width: 1584, expected: "tri_pane" },
      { width: 1583, expected: "split" },
    ];

    let tier: LayoutTier | null = null;
    const observed: LayoutTier[] = [];
    for (const step of sweep) {
      tier = evaluateLayoutTier(tier, step.width);
      observed.push(tier);
      expect(tier, `width=${step.width}px`).toBe(step.expected);
    }

    expect(observed).toEqual(sweep.map((s) => s.expected));
  });

  it("holds tier steady without flicker during repeated resize jitter inside [1104, 1120) and [1584, 1600)", () => {
    // Coming from compact, jitter inside [1104, 1119] stays compact.
    let tier: LayoutTier = evaluateLayoutTier(null, 1000);
    expect(tier).toBe("compact");
    for (const w of [1104, 1112, 1119, 1108, 1119, 1104]) {
      tier = evaluateLayoutTier(tier, w);
      expect(tier).toBe("compact");
    }

    // Crossing 1120 enters split; subsequent jitter inside [1104, 1119] stays split.
    tier = evaluateLayoutTier(tier, 1120);
    expect(tier).toBe("split");
    for (const w of [1119, 1110, 1104, 1118, 1105, 1119, 1104]) {
      tier = evaluateLayoutTier(tier, w);
      expect(tier).toBe("split");
    }

    // Entering tri_pane at 1600; jitter inside [1584, 1599] stays tri_pane.
    tier = evaluateLayoutTier(tier, 1600);
    expect(tier).toBe("tri_pane");
    for (const w of [1599, 1590, 1584, 1598, 1585, 1599, 1584]) {
      tier = evaluateLayoutTier(tier, w);
      expect(tier).toBe("tri_pane");
    }

    // Stepping below 1584 drops cleanly to split.
    tier = evaluateLayoutTier(tier, 1583);
    expect(tier).toBe("split");
  });

  it("resolves exact rail widths, inline vs overlay inspector modes, and [380, 480] clamping", () => {
    // Compact tier: 48px icon rail + right overlay sheet clamp(380px, 42vw, 420px)
    const compactStudio = resolveLayoutGeometry({
      tier: "compact",
      lens: "studio",
      inspectorOpen: true,
    });
    expect(compactStudio.leftRailWidthPx).toBe(LEFT_RAIL_COLLAPSED_WIDTH_PX);
    expect(compactStudio.leftRailExpanded).toBe(false);
    expect(compactStudio.inspectorMode).toBe("overlay_sheet");
    expect(compactStudio.inspectorWidthCss).toBe(INSPECTOR_COMPACT_WIDTH_CSS);

    // Split tier: when inspector is open, rail collapses to 48px and inspector docks inline at 400px
    const splitOpen = resolveLayoutGeometry({
      tier: "split",
      lens: "studio",
      inspectorOpen: true,
    });
    expect(splitOpen.leftRailWidthPx).toBe(LEFT_RAIL_COLLAPSED_WIDTH_PX);
    expect(splitOpen.leftRailExpanded).toBe(false);
    expect(splitOpen.inspectorMode).toBe("inline_dock");
    expect(splitOpen.inspectorWidthPx).toBe(INSPECTOR_SPLIT_WIDTH_PX);
    expect(splitOpen.inspectorWidthCss).toBe("400px");

    // Split tier: when inspector is closed, rail can stay expanded (232px Studio / 184px Nexus)
    const splitClosedStudio = resolveLayoutGeometry({
      tier: "split",
      lens: "studio",
      inspectorOpen: false,
    });
    expect(splitClosedStudio.leftRailWidthPx).toBe(
      LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX,
    );
    expect(splitClosedStudio.leftRailExpanded).toBe(true);

    const splitClosedNexus = resolveLayoutGeometry({
      tier: "split",
      lens: "nexus",
      inspectorOpen: false,
    });
    expect(splitClosedNexus.leftRailWidthPx).toBe(
      LEFT_RAIL_NEXUS_EXPANDED_WIDTH_PX,
    );
    expect(splitClosedNexus.leftRailExpanded).toBe(true);

    // Tri-pane tier: rail stays permanently expanded even when inspector is open; inspector clamped [380, 480]
    const triStudio = resolveLayoutGeometry({
      tier: "tri_pane",
      lens: "studio",
      inspectorOpen: true,
    });
    expect(triStudio.leftRailWidthPx).toBe(LEFT_RAIL_STUDIO_EXPANDED_WIDTH_PX);
    expect(triStudio.leftRailExpanded).toBe(true);
    expect(triStudio.inspectorMode).toBe("inline_dock");
    expect(triStudio.inspectorWidthPx).toBe(INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX);

    const triNexusWide = resolveLayoutGeometry({
      tier: "tri_pane",
      lens: "nexus",
      inspectorOpen: true,
      preferredInspectorWidthPx: 620,
    });
    expect(triNexusWide.leftRailWidthPx).toBe(LEFT_RAIL_NEXUS_EXPANDED_WIDTH_PX);
    expect(triNexusWide.inspectorWidthPx).toBe(INSPECTOR_MAX_WIDTH_PX);

    expect(clampInspectorWidth(240)).toBe(INSPECTOR_MIN_WIDTH_PX);
    expect(clampInspectorWidth(720)).toBe(INSPECTOR_MAX_WIDTH_PX);
    expect(clampInspectorWidth(440)).toBe(440);
  });

  it("coalesces burst resize events into at most 1 commit per animation frame via createRafResizeBatcher", () => {
    let nextId = 1;
    const queued = new Map<number, FrameRequestCallback>();
    const requestFrame = vi.fn((cb: FrameRequestCallback) => {
      const id = nextId++;
      queued.set(id, cb);
      return id;
    });
    const cancelFrame = vi.fn((id: number) => {
      queued.delete(id);
    });

    const commits: number[] = [];
    const batcher = createRafResizeBatcher(
      (width) => commits.push(width),
      { requestFrame, cancelFrame },
    );

    // Fire 20 resize events inside a single frame
    for (let i = 0; i < 20; i += 1) {
      batcher.schedule(1100 + i * 3);
    }

    expect(requestFrame).toHaveBeenCalledTimes(1);
    expect(batcher.isPending()).toBe(true);
    expect(commits).toEqual([]);

    // Advance one animation frame -> strictly 1 commit with the latest width
    for (const [id, cb] of [...queued.entries()]) {
      queued.delete(id);
      cb(16.6);
    }
    expect(commits).toEqual([1157]);
    expect(batcher.getCommitCount()).toBe(1);
    expect(batcher.isPending()).toBe(false);

    // Scheduling the exact same width again emits 0 redundant commits
    batcher.schedule(1157);
    for (const [id, cb] of [...queued.entries()]) {
      queued.delete(id);
      cb(33.2);
    }
    expect(commits).toEqual([1157]);
    expect(batcher.getCommitCount()).toBe(1);

    // Cancel drops queued resize cleanly
    batcher.schedule(1650);
    expect(batcher.isPending()).toBe(true);
    batcher.cancel();
    expect(batcher.isPending()).toBe(false);
    expect(cancelFrame).toHaveBeenCalledTimes(1);
    expect(commits).toEqual([1157]);
  });

  it("wires hysteresis tier transitions cleanly through createHysteresisLayoutController", () => {
    const queued: FrameRequestCallback[] = [];
    const transitions: Array<{ tier: LayoutTier; width: number }> = [];
    const ctrl = createHysteresisLayoutController(
      1000,
      (tier, width) => transitions.push({ tier, width }),
      {
        requestFrame: (cb) => {
          queued.push(cb);
          return queued.length;
        },
        cancelFrame: () => {},
      },
    );

    expect(ctrl.getTier()).toBe("compact");

    // Burst crossing 1120 and settling at 1110 in the same frame -> stays compact (final width 1110 < 1120)
    ctrl.scheduleWidth(1125);
    ctrl.scheduleWidth(1110);
    queued.shift()?.(16);
    expect(ctrl.getTier()).toBe("compact");
    expect(transitions).toEqual([]);

    // Next frame settles at 1120 -> enters split once
    ctrl.scheduleWidth(1120);
    queued.shift()?.(32);
    expect(ctrl.getTier()).toBe("split");
    expect(transitions).toEqual([{ tier: "split", width: 1120 }]);

    // Next frame shrinks to 1104 (deadband) -> stays split, 0 transitions
    ctrl.scheduleWidth(1104);
    queued.shift()?.(48);
    expect(ctrl.getTier()).toBe("split");
    expect(transitions).toHaveLength(1);

    // Next frame shrinks to 1103 -> exits to compact
    ctrl.scheduleWidth(1103);
    queued.shift()?.(64);
    expect(ctrl.getTier()).toBe("compact");
    expect(transitions).toEqual([
      { tier: "split", width: 1120 },
      { tier: "compact", width: 1103 },
    ]);

    ctrl.dispose();
  });
});
