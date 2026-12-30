import { Loader2, RefreshCw, XCircle } from "lucide-react";
import { useState } from "react";
import {
  type UsageTrendBucket,
  UsageTrendChart,
} from "@/components/charts/usage-trend-chart";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  type CapRequestRowDTO,
  VirtualRequestsTable,
} from "@/components/virtual/virtual-requests-table";
import type { CapAccessMode } from "@/lib/bridge-client";
import { formatCapRangeLabel } from "@/lib/formatters";
import { useNavigationStore } from "@/stores/navigation-store";
import { UsagePage, type UsagePageProps } from "./usage-page";
import { UsageRangeControl } from "./usage-range-control";
import { UsageSection } from "./usage-shared";

export type CapResourceAccessMode = CapAccessMode;

export interface CapRegionStateItem {
  readonly region: "initial" | "trends" | "groups" | "costs";
  readonly title: string;
  readonly windowLabel: string;
  readonly status: "ready" | "previous-retained" | "loading" | "error";
  readonly headline: string;
  readonly subtext: string;
  readonly onRetry?: () => void;
}

export const DEFAULT_SYNTHETIC_CAP_REGIONS: readonly CapRegionStateItem[] = [
  {
    region: "initial",
    title: "总 Token",
    windowLabel: "近 24 小时",
    status: "ready",
    headline: "541.3 万",
    subtext: "生成速度 36.8 tok/s",
  },
  {
    region: "trends",
    title: "趋势",
    windowLabel: "近 24 小时 · 每 2 小时",
    status: "ready",
    headline: "12 个时段",
    subtext: "按模型堆叠",
  },
  {
    region: "groups",
    title: "按模型排行",
    windowLabel: "近 24 小时",
    status: "ready",
    headline: "18 个模型",
    subtext: "按平台与流式模式分别统计",
  },
  {
    region: "costs",
    title: "费用",
    windowLabel: "近 7 天",
    status: "previous-retained",
    headline: "$48.62",
    subtext: "正在冷却，显示上次结果",
  },
];

const REGION_STATUS_LABEL: Readonly<Record<CapRegionStateItem["status"], string>> = {
  ready: "已更新",
  "previous-retained": "上次结果",
  loading: "读取中",
  error: "读取失败",
};

export interface UsageWorkspaceViewProps {
  selectedRange?: string;
  onRangeChange?: (range: string) => void;
  accessMode?: CapResourceAccessMode;
  onAccessModeChange?: (mode: CapResourceAccessMode) => void;
  isBusy?: boolean;
  onRefresh?: () => void;
  onCancel?: () => void;
  regions?: readonly CapRegionStateItem[];
  trendData?: readonly UsageTrendBucket[];
  requestRows?: readonly CapRequestRowDTO[];
  completenessBadge?: string;
}

/**
 * Pure-props Usage view preserved for standalone visual / synthetic testing.
 * It never reads the CAP store and never issues bridge commands.
 */
export function UsageWorkspaceView({
  selectedRange: controlledRange,
  onRangeChange,
  accessMode = "anonymous",
  onAccessModeChange,
  isBusy = false,
  onRefresh,
  onCancel,
  regions = DEFAULT_SYNTHETIC_CAP_REGIONS,
  trendData,
  requestRows,
  completenessBadge = "已达采样上限 · 显示前 5,000 条",
}: UsageWorkspaceViewProps) {
  const theme = useNavigationStore((s) => s.theme);
  const [internalRange, setInternalRange] = useState("24h");
  const selectedRange = controlledRange ?? internalRange;
  const handleRangeChange = (next: string) => {
    if (controlledRange === undefined) {
      setInternalRange(next);
    }
    onRangeChange?.(next);
  };

  return (
    <div className="space-y-4" data-testid="cap-usage-workspace">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone="neutral">{formatCapRangeLabel(selectedRange)}</Badge>
          <UsageRangeControl value={selectedRange} onValueChange={handleRangeChange} />
        </div>
        {isBusy && onCancel ? (
          <Button variant="danger-outline" size="sm" onClick={onCancel}>
            <XCircle className="h-3.5 w-3.5" aria-hidden="true" />
            取消
          </Button>
        ) : onRefresh ? (
          <Button variant="secondary" size="sm" onClick={onRefresh}>
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            刷新
          </Button>
        ) : null}
      </div>

      {accessMode === "anonymous" ? (
        <div className="flex flex-wrap items-center gap-1 rounded-md border border-line bg-subtle px-4 py-2.5 text-meta text-ink-secondary">
          当前为匿名访问，部分数据不可见
          {onAccessModeChange ? (
            <>
              {" "}·{" "}
              <button
                type="button"
                onClick={() => onAccessModeChange("managementKey")}
                className="rounded-xs font-medium text-accent-strong hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                切换
              </button>
            </>
          ) : null}
        </div>
      ) : null}

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {regions.map((item) => (
          <div
            key={item.region}
            className="min-w-0 rounded-md border border-line bg-surface px-4 py-3 shadow-raised"
          >
            <div className="flex items-center justify-between gap-2 text-meta text-ink-secondary">
              <span className="truncate">{item.title}</span>
              <span className="inline-flex items-center gap-1 text-caption text-ink-muted">
                {item.status === "loading" ? (
                  <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                ) : null}
                {REGION_STATUS_LABEL[item.status]}
              </span>
            </div>
            <div className="mt-1 truncate text-title font-semibold text-ink metric-num">
              {item.headline}
            </div>
            <div className="mt-0.5 truncate text-caption text-ink-muted">
              {item.windowLabel} · {item.subtext}
            </div>
            {item.onRetry ? (
              <Button variant="outline" size="xs" className="mt-2" onClick={item.onRetry}>
                重试
              </Button>
            ) : null}
          </div>
        ))}
      </div>

      <UsageSection title="趋势">
        <UsageTrendChart data={trendData} theme={theme} />
      </UsageSection>

      <UsageSection title="请求明细" actions={<Badge tone="outline">{completenessBadge}</Badge>}>
        <VirtualRequestsTable rows={requestRows} />
      </UsageSection>
    </div>
  );
}

export type UsageWorkspaceProps = UsagePageProps;

/** Live Usage page bound to `useCapStore` / `CAPService` (see `usage-page.tsx`). */
export function UsageWorkspace({
  embedded = false,
  subTab,
}: UsageWorkspaceProps = {}) {
  return <UsagePage embedded={embedded} subTab={subTab} />;
}
