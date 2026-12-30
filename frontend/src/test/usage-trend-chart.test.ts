import { act, render } from "@testing-library/react";
import * as echarts from "echarts/core";
import { createElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { CAPRowDTO, CAPSnapshotDTO } from "@/bindings/system";
import {
  AGGREGATE_SERIES_NAME,
  colorWithAlpha,
  formatApproxNumber,
  formatBucketAxisLabel,
  formatCompactAxisTick,
  normalizePlotFromCapSnapshot,
  OTHER_SERIES_NAME,
  resolveChartTheme,
  UNATTRIBUTED_SERIES_NAME,
  UsageTrendChart,
} from "@/components/charts/usage-trend-chart";
import {
  describeCapBlock,
  shouldAutoLoadOverview,
  shouldAutoLoadRequests,
} from "@/features/usage/usage-load-policy";
import { computeFailureRate } from "@/features/usage/usage-kpis";
import { createInitialCapSnapshot } from "@/stores/cap-store";
import { useNavigationStore } from "@/stores/navigation-store";

function trends(modelSeries: CAPRowDTO[], series: CAPRowDTO[] = []): CAPSnapshotDTO {
  const win = { range: "86400", start: "2026-11-28T10:00:00Z", end: "2026-11-29T10:00:00Z" };
  return {
    window: win,
    query: { window: win, accessMode: "anonymous", offset: null, limit: null },
    schemaVersion: "1",
    generatedAt: null,
    range: "86400",
    lastUsed: null,
    retainedSince: null,
    coverage: "covered",
    bucketSeconds: "3600",
    currency: null,
    estimateBasis: null,
    priceBookRevision: null,
    total: null,
    offset: null,
    limit: null,
    summary: null,
    models: [],
    monthlyModels: [],
    series,
    modelSeries,
    items: [],
    missingPrices: [],
    sources: [],
    completeness: "",
    truncatedReason: "",
  };
}

describe("usage trend plot copy (D8)", () => {
  it("stacks per-model series by bucket and keeps ranking by token volume", () => {
    const plot = normalizePlotFromCapSnapshot(
      trends([
        { hour: "2026-11-29T08:00:00Z", model: "b", totalTokens: "100", requests: "1" },
        { hour: "2026-11-29T08:00:00Z", model: "a", totalTokens: "500", requests: "5" },
        { hour: "2026-11-29T09:00:00Z", model: "a", totalTokens: "300", requests: "3" },
      ]),
    );
    expect(plot.aggregate).toBe(false);
    expect(plot.labels).toEqual(["11 月 29 日 08:00", "11 月 29 日 09:00"]);
    expect(plot.series.map((s) => s.name)).toEqual(["a", "b"]);
    expect(plot.series[0]?.tokens).toEqual([500, 300]);
    expect(plot.series[1]?.tokens).toEqual([100, 0]);
    expect(plot.series[0]?.requests).toEqual([5, 3]);
  });

  it("falls back to a single aggregate area when no per-model rows exist", () => {
    const plot = normalizePlotFromCapSnapshot(
      trends([], [{ hour: "2026-11-29T08:00:00Z", totalTokens: "900", requests: "9" }]),
    );
    expect(plot.aggregate).toBe(true);
    expect(plot.series).toEqual([{ name: AGGREGATE_SERIES_NAME, tokens: [900], requests: [9] }]);
  });

  it("draws buckets missing from per-model rows as an unattributed area so totals match", () => {
    const plot = normalizePlotFromCapSnapshot(
      trends(
        [{ hour: "2026-11-29T08:00:00Z", model: "a", totalTokens: "400", requests: "4" }],
        [
          { hour: "2026-11-29T08:00:00Z", totalTokens: "400", requests: "4" },
          { hour: "2026-11-29T09:00:00Z", totalTokens: "250", requests: "2" },
        ],
      ),
    );
    expect(plot.series.map((s) => s.name)).toEqual(["a", UNATTRIBUTED_SERIES_NAME]);
    expect(plot.series[1]?.tokens).toEqual([0, 250]);
    expect(plot.series[1]?.requests).toEqual([0, 2]);
  });

  it("caps the palette at 8 series by folding the tail into 其他模型", () => {
    const rows = Array.from({ length: 10 }, (_, i) => ({
      hour: "2026-11-29T08:00:00Z",
      model: `m${i}`,
      totalTokens: String(1000 - i),
      requests: "1",
    }));
    const plot = normalizePlotFromCapSnapshot(trends(rows));
    expect(plot.series).toHaveLength(7);
    expect(plot.series.at(-1)?.name).toBe(OTHER_SERIES_NAME);
    expect(plot.series.at(-1)?.requests).toEqual([4]);
    expect(formatApproxNumber(123456)).toBe("12.3 万");
    expect(formatApproxNumber(10000)).toBe("1 万");
    expect(formatApproxNumber(200000000)).toBe("2 亿");
  });

  it("formats Chinese bucket timestamps, compact ticks, gradient alpha, and resizes on workspace reveal (LNK-03)", () => {
    expect(formatBucketAxisLabel("2026-11-28T11:21:43Z", 3600)).toBe("11 月 28 日 11:00");
    expect(formatBucketAxisLabel("2026-11-28T11:21:43Z", 300)).toBe("11 月 28 日 11:21");

    const labels = [
      "11 月 28 日 22:00",
      "11 月 28 日 23:00",
      "11 月 29 日 00:00",
      "11 月 29 日 01:00",
    ];
    expect(labels.map((l, idx) => formatCompactAxisTick(l, idx, labels))).toEqual([
      "11 月 28 日 22:00",
      "23:00",
      "11 月 29 日",
      "01:00",
    ]);

    expect(colorWithAlpha("#c96442", 0.26)).toBe("rgba(201, 100, 66, 0.26)");
    expect(colorWithAlpha("#c96442", 0)).toBe("rgba(201, 100, 66, 0)");
    expect(colorWithAlpha("oklch(58.5% 0.140 38)", 0.26)).toBe(
      "oklch(58.5% 0.140 38 / 0.26)",
    );
    expect(colorWithAlpha("oklch(58.5% 0.140 38 / 80%)", 0)).toBe(
      "oklch(58.5% 0.140 38 / 0)",
    );

    // Live OKLCH CSS variables are read via getComputedStyle when present
    document.documentElement.style.setProperty("--chart-1", "oklch(60% 0.14 40)");
    document.documentElement.style.setProperty("--bg-popover", "oklch(30.2% 0.005 70)");
    document.documentElement.style.setProperty("--border-subtle", "rgb(255 255 255 / 10%)");
    try {
      const resolved = resolveChartTheme("dark");
      expect(resolved.palette[0]).toBe("oklch(60% 0.14 40)");
      expect(resolved.popover).toBe("oklch(30.2% 0.005 70)");
      expect(resolved.border).toBe("rgb(255 255 255 / 10%)");
    } finally {
      document.documentElement.style.removeProperty("--chart-1");
      document.documentElement.style.removeProperty("--bg-popover");
      document.documentElement.style.removeProperty("--border-subtle");
    }

    useNavigationStore.getState().resetNavigationForTest();
    expect(useNavigationStore.getState().activeWorkspace).toBe("chat");

    const rafQueue: FrameRequestCallback[] = [];
    const rafSpy = vi
      .spyOn(window, "requestAnimationFrame")
      .mockImplementation((cb: FrameRequestCallback) => {
        rafQueue.push(cb);
        return rafQueue.length;
      });
    try {
      const { getByTestId, unmount } = render(
        createElement(UsageTrendChart, { theme: "dark" }),
      );
      const instance = echarts.getInstanceByDom(getByTestId("cap-usage-trend-chart"));
      expect(instance).toBeDefined();
      const resizeSpy = vi.spyOn(instance!, "resize");
      expect(resizeSpy).toHaveBeenCalledTimes(0);

      act(() => {
        useNavigationStore.getState().setWorkspace("usage");
      });
      expect(rafQueue.length).toBeGreaterThan(0);
      act(() => {
        while (rafQueue.length > 0) {
          rafQueue.shift()?.(16);
        }
      });
      expect(resizeSpy).toHaveBeenCalledTimes(1);
      unmount();
    } finally {
      rafSpy.mockRestore();
      useNavigationStore.getState().resetNavigationForTest();
    }
  });
});

describe("usage auto-load policy & failure rate (D6/D7)", () => {
  const now = Date.parse("2026-11-29T10:00:00Z");

  it("auto-loads an idle overview, but never while cooling down or in flight", () => {
    const idle = createInitialCapSnapshot("5");
    expect(shouldAutoLoadOverview(idle, "86400", now)).toBe(true);
    const cooling = {
      ...idle,
      trends: {
        ...idle.trends,
        status: "failed",
        error: { code: "rateLimited", scope: "capResource", status: 429, retryAt: "2026-11-29T10:01:00Z" },
      },
    };
    expect(describeCapBlock(cooling, now)?.kind).toBe("cooldown");
    expect(shouldAutoLoadOverview(cooling, "86400", now)).toBe(false);
    expect(shouldAutoLoadOverview(cooling, "86400", Date.parse("2026-11-29T10:02:00Z"))).toBe(true);
    const loading = { ...idle, groups: { ...idle.groups, status: "loading", operationId: "op" } };
    expect(shouldAutoLoadOverview(loading, "86400", now)).toBe(false);
    expect(shouldAutoLoadRequests({ ...idle, selectedRange: "months:1" }, "months:1", now)).toBe(false);
  });

  it("computes failure rate with exact BigInt math and returns null for unknown / zero requests", () => {
    expect(computeFailureRate("12", "1000")).toBe("1.2%");
    expect(computeFailureRate("1", "18446744073709551615")).toBe("0.0%");
    expect(computeFailureRate(undefined, "10")).toBeNull();
    expect(computeFailureRate("0", "0")).toBeNull();
  });
});
