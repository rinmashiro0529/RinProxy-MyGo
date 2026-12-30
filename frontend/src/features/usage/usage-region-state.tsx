import { AlertCircle, History, Loader2, RefreshCw, XCircle } from "lucide-react";
import type { CAPQueryDTO, CAPRegionDTO, CAPWindowDTO, ErrorDTO } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import type { CapAccessMode, CapRetryableResource } from "@/lib/bridge-client";
import {
  formatCapRangeLabel,
  formatLocalTimestamp,
  formatRelativeTime,
} from "@/lib/formatters";

/** Friendly window label (`近 24 小时 · 11 月 28 日 04:00 – 11 月 29 日 04:00`); never raw ISO. */
export function formatUsageWindow(win: CAPWindowDTO | null | undefined): string {
  if (!win) {
    return "时间范围待定";
  }
  const label = formatCapRangeLabel(win.range);
  if (!win.start || !win.end) {
    return label;
  }
  return `${label} · ${formatLocalTimestamp(win.start)} – ${formatLocalTimestamp(win.end)}`;
}

export function formatUsageQuery(query: CAPQueryDTO | null | undefined): string {
  if (!query) {
    return "查询参数未知";
  }
  const parts = [
    formatUsageWindow(query.window),
    query.accessMode === "managementKey" ? "管理密钥" : "匿名访问",
  ];
  if (query.offset !== null || query.limit !== null) {
    parts.push(`偏移 ${query.offset ?? "0"} · 每页 ${query.limit ?? "未知"}`);
  }
  return parts.join(" · ");
}

export function describeRegionFailure(err: ErrorDTO | null): string {
  switch (err?.code) {
    case "rateLimited":
      return "请求过于频繁，正在冷却";
    case "managementUnauthorized":
      return "管理密钥未通过验证";
    case "managementForbidden":
      return "管理访问受限";
    case "resourceRejected":
      return "服务拒绝读取这部分数据";
    case "pluginUnavailable":
    case "endpointUnavailable":
      return "服务未启用用量统计";
    case "timeout":
      return "读取超时";
    case "network":
      return "网络连接失败";
    case "cancelled":
      return "已取消读取";
    default:
      return "这部分数据读取失败";
  }
}

/** The shown snapshot belongs to another window, or is kept while a newer read failed / runs. */
export function isPreservedPreviousWindow(
  region: CAPRegionDTO,
  effectiveRange: string,
): boolean {
  if (!region.snapshot) {
    return false;
  }
  return (
    region.status === "failed" ||
    region.status === "loading" ||
    region.snapshot.window.range !== effectiveRange
  );
}

export interface UsageRegionStateProps {
  resource: CapRetryableResource;
  region: CAPRegionDTO;
  epoch: string;
  effectiveRange: string;
  currentAccessMode: CapAccessMode;
  onRetry: (resource: CapRetryableResource) => void;
  onCancel: (epoch: string, operationId: string) => void;
  /** Snapshot actually rendered by the section (may be `null` when filtered out, e.g. monthly vs short). */
  displayed?: CAPRegionDTO["snapshot"];
}

/** Compact inline per-section state: loading + cancel, failure + retry, or "showing previous result". */
export function UsageRegionState({
  resource,
  region,
  epoch,
  effectiveRange,
  currentAccessMode,
  onRetry,
  onCancel,
  displayed = region.snapshot,
}: UsageRegionStateProps) {
  const preservedNote =
    displayed && isPreservedPreviousWindow(region, effectiveRange) ? (
      <span data-testid={`cap-preserved-window-${resource}`} className="text-ink-muted">
        显示上次结果（{formatUsageWindow(displayed.window)}）
      </span>
    ) : null;

  if (region.status === "loading") {
    return (
      <div
        data-testid={`cap-loading-${resource}`}
        className="flex flex-wrap items-center justify-between gap-2 rounded-sm bg-active-bg px-3 py-1.5 text-meta text-ink"
      >
        <span className="inline-flex flex-wrap items-center gap-2">
          <Loader2 className="h-3.5 w-3.5 animate-spin text-active-ink" aria-hidden="true" />
          正在读取…
          {preservedNote}
        </span>
        {region.operationId ? (
          <Button
            variant="ghost"
            size="xs"
            data-testid={`cap-cancel-${resource}`}
            onClick={() => onCancel(epoch, region.operationId)}
          >
            <XCircle className="h-3 w-3" aria-hidden="true" />
            取消
          </Button>
        ) : null}
      </div>
    );
  }

  if (region.status !== "failed") {
    return preservedNote ? (
      <div className="flex items-center gap-1.5 text-caption">
        <History className="h-3 w-3 text-ink-muted" aria-hidden="true" />
        {preservedNote}
      </div>
    ) : null;
  }

  const err = region.error;
  const queryMode = region.requestedQuery?.accessMode ?? currentAccessMode;
  const anonymousRestricted =
    queryMode === "anonymous" && (err?.status === 401 || err?.status === 403);
  const retryAtMs = err?.retryAt ? Date.parse(err.retryAt) : Number.NaN;
  const retryHint =
    Number.isFinite(retryAtMs) && retryAtMs > Date.now()
      ? `${formatRelativeTime(err?.retryAt)}可重试`
      : null;

  return (
    <div
      data-testid={`cap-error-${resource}`}
      data-error-code={err?.code ?? ""}
      className="flex flex-wrap items-start justify-between gap-2 rounded-sm border border-warn-line bg-warn-bg px-3 py-2 text-meta text-warn-ink"
    >
      <div className="min-w-0 space-y-0.5">
        <div className="flex flex-wrap items-center gap-1.5 font-semibold">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          {describeRegionFailure(err)}
          {retryHint ? <span className="font-normal">· {retryHint}</span> : null}
        </div>
        {anonymousRestricted ? (
          <p data-testid={`cap-anon-restricted-${resource}`}>
            匿名访问无权读取这部分数据，不会自动改用管理密钥；可在设置中切换访问方式。
          </p>
        ) : null}
        {region.requestedQuery ? (
          <p data-testid={`cap-failed-query-${resource}`} className="text-caption">
            本次查询：{formatUsageQuery(region.requestedQuery)}
          </p>
        ) : null}
        {preservedNote ? <p className="text-caption">{preservedNote}</p> : null}
      </div>
      <Button
        variant="outline"
        size="xs"
        data-testid={`cap-retry-${resource}`}
        onClick={() => onRetry(resource)}
      >
        <RefreshCw className="h-3 w-3" aria-hidden="true" />
        重试
      </Button>
    </div>
  );
}
