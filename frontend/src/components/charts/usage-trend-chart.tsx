import { LineChart } from "echarts/charts";
import {
  GridComponent,
  LegendComponent,
  TooltipComponent,
} from "echarts/components";
import * as echarts from "echarts/core";
import { SVGRenderer } from "echarts/renderers";
import { useEffect, useMemo, useRef } from "react";
import type { CAPRowDTO, CAPSnapshotDTO } from "@/bindings/system";
import { type ThemeMode, useNavigationStore } from "@/stores/navigation-store";

echarts.use([LineChart, GridComponent, TooltipComponent, LegendComponent, SVGRenderer]);

export interface UsageTrendBucket {
  readonly bucketLabel: string;
  readonly claudeSonnetTokensK: number;
  readonly gptCodexTokensK: number;
  readonly geminiProTokensK: number;
  readonly requestsCount: number;
}

export const SYNTHETIC_CAP_TREND_SERIES: readonly UsageTrendBucket[] = [
  { bucketLabel: "00:00", claudeSonnetTokensK: 142, gptCodexTokensK: 96, geminiProTokensK: 54, requestsCount: 188 },
  { bucketLabel: "02:00", claudeSonnetTokensK: 118, gptCodexTokensK: 82, geminiProTokensK: 41, requestsCount: 154 },
  { bucketLabel: "04:00", claudeSonnetTokensK: 84, gptCodexTokensK: 64, geminiProTokensK: 29, requestsCount: 112 },
  { bucketLabel: "06:00", claudeSonnetTokensK: 126, gptCodexTokensK: 108, geminiProTokensK: 48, requestsCount: 196 },
  { bucketLabel: "08:00", claudeSonnetTokensK: 248, gptCodexTokensK: 192, geminiProTokensK: 95, requestsCount: 364 },
  { bucketLabel: "10:00", claudeSonnetTokensK: 386, gptCodexTokensK: 274, geminiProTokensK: 138, requestsCount: 542 },
  { bucketLabel: "12:00", claudeSonnetTokensK: 342, gptCodexTokensK: 251, geminiProTokensK: 122, requestsCount: 498 },
  { bucketLabel: "14:00", claudeSonnetTokensK: 428, gptCodexTokensK: 318, geminiProTokensK: 164, requestsCount: 628 },
  { bucketLabel: "16:00", claudeSonnetTokensK: 465, gptCodexTokensK: 356, geminiProTokensK: 182, requestsCount: 689 },
  { bucketLabel: "18:00", claudeSonnetTokensK: 390, gptCodexTokensK: 288, geminiProTokensK: 149, requestsCount: 571 },
  { bucketLabel: "20:00", claudeSonnetTokensK: 312, gptCodexTokensK: 244, geminiProTokensK: 115, requestsCount: 462 },
  { bucketLabel: "22:00", claudeSonnetTokensK: 264, gptCodexTokensK: 198, geminiProTokensK: 88, requestsCount: 381 },
];

export type UsageTrendMetric = "tokens" | "requests";

export interface UsageTrendChartProps {
  data?: readonly UsageTrendBucket[];
  trendsSnapshot?: CAPSnapshotDTO | null;
  theme: ThemeMode;
  metric?: UsageTrendMetric;
}

export interface TrendPlotSeries {
  readonly name: string;
  readonly tokens: readonly number[];
  readonly requests: readonly number[];
}

export interface NormalizedTrendPlot {
  readonly labels: readonly string[];
  readonly series: readonly TrendPlotSeries[];
  /** `true` when no per-model rows exist and a single aggregate area is drawn. */
  readonly aggregate: boolean;
  readonly isEmpty: boolean;
}

const EMPTY_PLOT: NormalizedTrendPlot = { labels: [], series: [], aggregate: false, isEmpty: true };
const MAX_SERIES = 8;
export const AGGREGATE_SERIES_NAME = "全部模型";
export const OTHER_SERIES_NAME = "其他模型";
export const UNATTRIBUTED_SERIES_NAME = "未细分";

/**
 * Approximates UInt64 decimal strings into `Number` ONLY inside the ephemeral
 * chart plotting copy (CONTRACTS.md §2, INV-015). Tables and KPIs keep exact strings.
 */
function approx(raw: string | undefined): number {
  if (!raw) {
    return 0;
  }
  const n = Number(raw);
  return Number.isFinite(n) && n >= 0 ? n : 0;
}

function rowTokens(row: CAPRowDTO): number {
  if (row.totalTokens !== undefined) {
    return approx(row.totalTokens);
  }
  return approx(row.inputTokens) + approx(row.outputTokens) + approx(row.reasoningTokens);
}

function bucketOf(row: CAPRowDTO): string {
  return row.hour || row.time || "未知时段";
}

export function formatBucketAxisLabel(raw: string, bucketSeconds?: number): string {
  const isoMatch = /^(\d{4})-(\d{2})-(\d{2})[T ](\d{2}):(\d{2})/.exec(raw);
  if (!isoMatch) {
    return raw;
  }
  const month = Number(isoMatch[2]);
  const day = Number(isoMatch[3]);
  const hh = isoMatch[4]!;
  const mm =
    bucketSeconds !== undefined && bucketSeconds >= 3600 && bucketSeconds % 3600 === 0
      ? "00"
      : isoMatch[5]!;
  return `${month} 月 ${day} 日 ${hh}:${mm}`;
}

export function formatCompactAxisTick(
  label: string,
  index: number,
  labels: readonly string[],
): string {
  const match = /^(\d+ 月 \d+ 日) (\d{2}:\d{2})$/.exec(label);
  if (!match) {
    return label;
  }
  const datePart = match[1]!;
  const timePart = match[2]!;
  if (index === 0) {
    return timePart === "00:00" ? datePart : `${datePart} ${timePart}`;
  }
  const prev = labels[index - 1] ?? "";
  if (!prev.startsWith(`${datePart} `)) {
    return timePart === "00:00" ? datePart : `${datePart} ${timePart}`;
  }
  return timePart;
}

type BucketTotals = Map<string, { tokens: number; requests: number }>;

function accumulate(target: BucketTotals, bucket: string, tokens: number, requests: number) {
  const current = target.get(bucket) ?? { tokens: 0, requests: 0 };
  target.set(bucket, { tokens: current.tokens + tokens, requests: current.requests + requests });
}

/**
 * Stacked-by-model plot copy. Per-model rows come from `modelSeries`; when only
 * aggregate `series` exists (or a bucket lacks model rows) the gap is drawn as an
 * aggregate / unattributed area so the stack total still matches the server total.
 */
export function normalizePlotFromCapSnapshot(snapshot: CAPSnapshotDTO): NormalizedTrendPlot {
  const perModel = new Map<string, BucketTotals>();
  const modelTotals = new Map<string, number>();
  for (const row of snapshot.modelSeries) {
    const name = row.model || row.provider || "未知模型";
    const buckets = perModel.get(name) ?? new Map();
    accumulate(buckets, bucketOf(row), rowTokens(row), approx(row.requests));
    perModel.set(name, buckets);
    modelTotals.set(name, (modelTotals.get(name) ?? 0) + rowTokens(row));
  }

  const aggregate: BucketTotals = new Map();
  for (const row of snapshot.series) {
    accumulate(aggregate, bucketOf(row), rowTokens(row), approx(row.requests));
  }

  const bucketSet = new Set<string>(aggregate.keys());
  for (const buckets of perModel.values()) {
    for (const key of buckets.keys()) bucketSet.add(key);
  }
  if (bucketSet.size === 0) {
    return EMPTY_PLOT;
  }
  const bucketSecondsNum = snapshot.bucketSeconds
    ? Number.parseInt(snapshot.bucketSeconds, 10)
    : Number.NaN;
  const parsedBucketSeconds = Number.isFinite(bucketSecondsNum) && bucketSecondsNum > 0
    ? bucketSecondsNum
    : undefined;
  const buckets = Array.from(bucketSet).sort();
  const labels = buckets.map((b) => formatBucketAxisLabel(b, parsedBucketSeconds));

  if (perModel.size === 0) {
    return {
      labels,
      aggregate: true,
      isEmpty: false,
      series: [
        {
          name: AGGREGATE_SERIES_NAME,
          tokens: buckets.map((b) => aggregate.get(b)?.tokens ?? 0),
          requests: buckets.map((b) => aggregate.get(b)?.requests ?? 0),
        },
      ],
    };
  }

  const ranked = Array.from(modelTotals.entries())
    .sort((a, b) => b[1] - a[1])
    .map(([name]) => name);
  const overflow = ranked.length > MAX_SERIES - 1;
  const named = overflow ? ranked.slice(0, MAX_SERIES - 2) : ranked;
  const others = overflow ? ranked.slice(MAX_SERIES - 2) : [];

  const seriesFrom = (name: string, sources: readonly string[]): TrendPlotSeries => ({
    name,
    tokens: buckets.map((b) =>
      sources.reduce((acc, src) => acc + (perModel.get(src)?.get(b)?.tokens ?? 0), 0),
    ),
    requests: buckets.map((b) =>
      sources.reduce((acc, src) => acc + (perModel.get(src)?.get(b)?.requests ?? 0), 0),
    ),
  });

  const series: TrendPlotSeries[] = named.map((name) => seriesFrom(name, [name]));
  if (others.length > 0) {
    series.push(seriesFrom(OTHER_SERIES_NAME, others));
  }

  if (aggregate.size > 0) {
    const residual = (pick: "tokens" | "requests") =>
      buckets.map((b, idx) => {
        const attributed = series.reduce((acc, s) => acc + (s[pick][idx] ?? 0), 0);
        return Math.max(0, (aggregate.get(b)?.[pick] ?? 0) - attributed);
      });
    const restTokens = residual("tokens");
    const restRequests = residual("requests");
    if (restTokens.some((v) => v > 0) || restRequests.some((v) => v > 0)) {
      series.push({ name: UNATTRIBUTED_SERIES_NAME, tokens: restTokens, requests: restRequests });
    }
  }

  return { labels, series, aggregate: false, isEmpty: false };
}

function normalizePlotFromBuckets(buckets: readonly UsageTrendBucket[]): NormalizedTrendPlot {
  if (buckets.length === 0) {
    return EMPTY_PLOT;
  }
  const requests = buckets.map((d) => d.requestsCount);
  const third = (share: number) => requests.map((r) => Math.round(r * share));
  return {
    labels: buckets.map((d) => d.bucketLabel),
    aggregate: false,
    isEmpty: false,
    series: [
      { name: "Claude Sonnet 4", tokens: buckets.map((d) => d.claudeSonnetTokensK * 1000), requests: third(0.5) },
      { name: "GPT-5 Codex", tokens: buckets.map((d) => d.gptCodexTokensK * 1000), requests: third(0.3) },
      { name: "Gemini 2.5 Pro", tokens: buckets.map((d) => d.geminiProTokensK * 1000), requests: third(0.2) },
    ],
  };
}

function trimPointZero(formatted: string): string {
  return formatted.endsWith(".0") ? formatted.slice(0, -2) : formatted;
}

/** Approximate axis / tooltip label for the plotting copy only. */
export function formatApproxNumber(value: number): string {
  if (!Number.isFinite(value)) {
    return "—";
  }
  if (value >= 1e8) return `${trimPointZero((value / 1e8).toFixed(1))} 亿`;
  if (value >= 1e4) return `${trimPointZero((value / 1e4).toFixed(1))} 万`;
  return Math.round(value).toLocaleString("zh-CN");
}

export function colorWithAlpha(color: string, alpha: number): string {
  const trimmed = color.trim();
  const oklch = /^oklch\(\s*([^/)]+?)(?:\s*\/\s*[^)]+)?\s*\)$/i.exec(trimmed);
  if (oklch) {
    return `oklch(${oklch[1]!.trim()} / ${alpha})`;
  }
  const hex6 = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(trimmed);
  if (hex6) {
    const r = Number.parseInt(hex6[1]!, 16);
    const g = Number.parseInt(hex6[2]!, 16);
    const b = Number.parseInt(hex6[3]!, 16);
    return `rgba(${r}, ${g}, ${b}, ${alpha})`;
  }
  const hex3 = /^#([0-9a-f])([0-9a-f])([0-9a-f])$/i.exec(trimmed);
  if (hex3) {
    const r = Number.parseInt(hex3[1]! + hex3[1]!, 16);
    const g = Number.parseInt(hex3[2]! + hex3[2]!, 16);
    const b = Number.parseInt(hex3[3]! + hex3[3]!, 16);
    return `rgba(${r}, ${g}, ${b}, ${alpha})`;
  }
  const rgb = /^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/i.exec(trimmed);
  if (rgb) {
    return `rgba(${rgb[1]}, ${rgb[2]}, ${rgb[3]}, ${alpha})`;
  }
  return trimmed;
}

function prefersReducedMotion(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  try {
    return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  } catch {
    return false;
  }
}

function escapeHtml(text: string): string {
  return text
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
}

const FALLBACK_OKLCH_PALETTE: Readonly<Record<ThemeMode, readonly string[]>> = {
  light: [
    "oklch(58.5% 0.140 38)",
    "oklch(58.0% 0.120 152)",
    "oklch(56.0% 0.135 250)",
    "oklch(56.0% 0.135 285)",
    "oklch(62.0% 0.120 75)",
    "oklch(58.0% 0.095 198)",
    "oklch(57.0% 0.145 335)",
    "oklch(55.0% 0.150 22)",
  ],
  dark: [
    "oklch(72.0% 0.130 40)",
    "oklch(74.0% 0.125 152)",
    "oklch(74.0% 0.115 250)",
    "oklch(74.0% 0.120 285)",
    "oklch(78.0% 0.125 75)",
    "oklch(74.0% 0.105 198)",
    "oklch(74.0% 0.125 335)",
    "oklch(73.0% 0.125 22)",
  ],
};

const FALLBACK_OKLCH_TOKENS: Readonly<Record<ThemeMode, Readonly<Record<string, string>>>> = {
  light: {
    "--ink-muted": "oklch(48.5% 0.008 70)",
    "--ink-primary": "oklch(20.5% 0.006 70)",
    "--border-hairline": "oklch(20.5% 0.006 70 / 6%)",
    "--border-subtle": "oklch(20.5% 0.006 70 / 11%)",
    "--bg-popover": "oklch(100% 0 0)",
    "--chart-cold-input": "oklch(56.0% 0.090 230)",
  },
  dark: {
    "--ink-muted": "oklch(72.0% 0.007 75)",
    "--ink-primary": "oklch(94.8% 0.006 75)",
    "--border-hairline": "oklch(100% 0 0 / 6%)",
    "--border-subtle": "oklch(100% 0 0 / 10%)",
    "--bg-popover": "oklch(30.2% 0.005 70)",
    "--chart-cold-input": "oklch(72.0% 0.085 230)",
  },
};

function readCssVar(name: string, fallback: string): string {
  if (typeof document === "undefined") {
    return fallback;
  }
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return value || fallback;
}

/** Theme colors resolved live from OKLCH CSS variables (`--chart-1..8`, popover, border, ink). */
export function resolveChartTheme(theme: ThemeMode) {
  const tokens = FALLBACK_OKLCH_TOKENS[theme];
  return {
    palette: FALLBACK_OKLCH_PALETTE[theme].map((fallback, i) =>
      readCssVar(`--chart-${i + 1}`, fallback),
    ),
    coldInput: readCssVar("--chart-cold-input", tokens["--chart-cold-input"] ?? ""),
    axis: readCssVar("--ink-muted", tokens["--ink-muted"] ?? ""),
    text: readCssVar("--ink-primary", tokens["--ink-primary"] ?? ""),
    hairline: readCssVar("--border-hairline", tokens["--border-hairline"] ?? ""),
    border: readCssVar("--border-subtle", tokens["--border-subtle"] ?? ""),
    popover: readCssVar("--bg-popover", tokens["--bg-popover"] ?? ""),
  };
}

interface AxisTooltipParam {
  readonly axisValueLabel?: string;
  readonly seriesName?: string;
  readonly marker?: string;
  readonly value?: unknown;
}

function renderAxisTooltip(params: unknown, metric: UsageTrendMetric): string {
  const list = (Array.isArray(params) ? params : [params]) as AxisTooltipParam[];
  const title = escapeHtml(list[0]?.axisValueLabel ?? "");
  let total = 0;
  const rows = list
    .map((p) => ({ p, value: typeof p.value === "number" ? p.value : 0 }))
    .filter(({ value }) => value > 0)
    .sort((a, b) => b.value - a.value)
    .map(({ p, value }) => {
      total += value;
      return `<div class="chart-tooltip-row"><span>${p.marker ?? ""}${escapeHtml(p.seriesName ?? "")}</span><span>${formatApproxNumber(value)}</span></div>`;
    });
  const unit = metric === "tokens" ? "Token" : "次请求";
  return `<div class="chart-tooltip-title">${title}</div>${rows.join("")}<div class="chart-tooltip-total"><span>合计</span><span>≈ ${formatApproxNumber(total)} ${unit}</span></div>`;
}

export function UsageTrendChart({
  data = SYNTHETIC_CAP_TREND_SERIES,
  trendsSnapshot,
  theme,
  metric = "tokens",
}: UsageTrendChartProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<echarts.ECharts | null>(null);
  const isUsageActive = useNavigationStore((s) => s.activeWorkspace === "usage");
  const prevActiveRef = useRef(isUsageActive);

  const plot = useMemo<NormalizedTrendPlot>(() => {
    if (trendsSnapshot !== undefined) {
      return trendsSnapshot === null ? EMPTY_PLOT : normalizePlotFromCapSnapshot(trendsSnapshot);
    }
    return normalizePlotFromBuckets(data);
  }, [data, trendsSnapshot]);

  useEffect(() => {
    if (plot.isEmpty) {
      chartRef.current?.dispose();
      chartRef.current = null;
      return;
    }
    const el = containerRef.current;
    if (!el) {
      return;
    }
    const instance = echarts.init(el, undefined, {
      renderer: "svg",
      width: el.clientWidth || 720,
      height: el.clientHeight || 260,
    });
    chartRef.current = instance;

    let rafId: number | null = null;
    let lastWidth = el.clientWidth;
    let lastHeight = el.clientHeight;

    const scheduleResize = (width: number, height: number) => {
      if (width <= 0 || height <= 0) {
        lastWidth = width;
        lastHeight = height;
        return;
      }
      const wasHidden = lastWidth <= 0 || lastHeight <= 0;
      const changed = width !== lastWidth || height !== lastHeight;
      lastWidth = width;
      lastHeight = height;
      if (!wasHidden && !changed) {
        return;
      }
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
      }
      rafId = window.requestAnimationFrame(() => {
        rafId = null;
        if (chartRef.current === instance) {
          instance.resize({ width, height });
        }
      });
    };

    const handleWindowResize = () => {
      scheduleResize(el.clientWidth, el.clientHeight);
    };
    let observer: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined") {
      observer = new ResizeObserver((entries) => {
        const rect = entries[0]?.contentRect;
        if (rect) {
          scheduleResize(rect.width, rect.height);
        }
      });
      observer.observe(el);
    }
    window.addEventListener("resize", handleWindowResize);

    return () => {
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
      }
      window.removeEventListener("resize", handleWindowResize);
      observer?.disconnect();
      instance.dispose();
      chartRef.current = null;
    };
  }, [plot.isEmpty]);

  // LNK-03: recalibrate ECharts viewport on keep-alive workspace reveal (`display: none` -> visible).
  useEffect(() => {
    const becameActive = isUsageActive && !prevActiveRef.current;
    prevActiveRef.current = isUsageActive;
    if (!becameActive || plot.isEmpty) {
      return;
    }
    const rafId = window.requestAnimationFrame(() => {
      const instance = chartRef.current;
      const el = containerRef.current;
      if (!instance || !el) {
        return;
      }
      if (el.clientWidth > 0 && el.clientHeight > 0) {
        instance.resize({ width: el.clientWidth, height: el.clientHeight });
      } else {
        instance.resize();
      }
    });
    return () => window.cancelAnimationFrame(rafId);
  }, [isUsageActive, plot.isEmpty]);

  useEffect(() => {
    const instance = chartRef.current;
    if (!instance || plot.isEmpty) {
      return;
    }
    const colors = resolveChartTheme(theme);
    const reducedMotion = prefersReducedMotion();
    instance.setOption(
      {
        animation: !reducedMotion,
        animationDuration: reducedMotion ? 0 : 200,
        animationDurationUpdate: reducedMotion ? 0 : 200,
        animationEasing: "cubicOut",
        animationEasingUpdate: "cubicOut",
        color: colors.palette,
        grid: { top: 32, right: 14, bottom: 26, left: 52 },
        tooltip: {
          trigger: "axis",
          confine: true,
          backgroundColor: colors.popover,
          borderColor: colors.border,
          borderWidth: 1,
          padding: [8, 12],
          extraCssText:
            "border-radius: var(--radius-md); box-shadow: var(--elevation-overlay); font-variant-numeric: tabular-nums;",
          textStyle: { color: colors.text },
          formatter: (params: unknown) => renderAxisTooltip(params, metric),
        },
        legend: {
          show: plot.series.length > 1,
          type: "scroll",
          top: 0,
          left: 0,
          itemWidth: 10,
          itemHeight: 6,
          textStyle: { color: colors.axis },
        },
        xAxis: {
          type: "category",
          boundaryGap: false,
          data: plot.labels,
          axisLine: { lineStyle: { color: colors.border } },
          axisTick: { show: false },
          axisLabel: {
            color: colors.axis,
            margin: 10,
            hideOverlap: true,
            formatter: (value: string, index: number) =>
              formatCompactAxisTick(value, index, plot.labels),
          },
        },
        yAxis: {
          type: "value",
          minInterval: 1,
          splitLine: { lineStyle: { color: colors.hairline } },
          axisLabel: {
            color: colors.axis,
            formatter: (value: number) => formatApproxNumber(value),
          },
        },
        series: plot.series.map((s, idx) => {
          const seriesColor = colors.palette[idx % colors.palette.length] ?? colors.coldInput;
          return {
            name: s.name,
            type: "line",
            stack: "usage",
            smooth: 0.25,
            showSymbol: false,
            lineStyle: { width: 1.75, color: seriesColor },
            areaStyle: {
              opacity: 1,
              color: new echarts.graphic.LinearGradient(0, 0, 0, 1, [
                { offset: 0, color: colorWithAlpha(seriesColor, 0.26) },
                { offset: 1, color: colorWithAlpha(seriesColor, 0) },
              ]),
            },
            emphasis: { focus: "series" },
            itemStyle: { color: seriesColor },
            data: metric === "tokens" ? s.tokens : s.requests,
          };
        }),
      },
      true,
    );
  }, [plot, theme, metric]);

  if (plot.isEmpty) {
    return (
      <div
        data-testid="cap-usage-trend-chart"
        role="img"
        aria-label="用量趋势空态"
        className="flex h-44 w-full items-center justify-center rounded-md border border-dashed border-line px-4 text-meta text-ink-muted"
      >
        {trendsSnapshot === null ? "还没有趋势数据" : "所选时间范围内没有趋势数据"}
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      data-testid="cap-usage-trend-chart"
      data-metric={metric}
      data-series-count={plot.series.length}
      role="img"
      aria-label={metric === "tokens" ? "按模型堆叠的 Token 趋势图" : "按模型堆叠的请求数趋势图"}
      className="h-64 w-full min-w-0"
    />
  );
}
