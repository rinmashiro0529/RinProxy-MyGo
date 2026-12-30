import {
  Activity,
  AlertTriangle,
  Eye,
  Lock,
  RefreshCw,
  ShieldOff,
} from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import type { GatewayStatusDTO } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import { AdminLogsSection } from "@/features/admin/admin-logs-section";
import { AdminReadOnlyLockButton } from "@/features/admin/admin-shared";
import { useAdminSectionAutoload } from "@/features/admin/use-admin-section-autoload";
import { useInspectorStore } from "@/features/inspector";
import { UsageWorkspace } from "@/features/usage/usage-workspace";
import { formatExactUInt64, formatUsdAmount } from "@/lib/formatters";
import { cn } from "@/lib/utils";
import { useFleetStore } from "@/stores/fleet-store";
import {
  type UsageLogsSubView,
  useNavigationStore,
} from "@/stores/navigation-store";
import {
  extractGatewayPort,
  type FleetCompareNodeMetric,
  type FleetCoverageState,
} from "./nexus-types";

export type TrafficCabinSubView = UsageLogsSubView;

const SUB_VIEW_OPTIONS: readonly SegmentedOption<TrafficCabinSubView>[] = [
  { value: "overview", label: "用量与费用" },
  { value: "requests", label: "请求明细" },
  { value: "logs", label: "服务日志" },
];

function coverageBadgePresentation(coverage: FleetCoverageState): {
  label: string;
  tone: "ok" | "warn" | "danger" | "neutral";
} {
  switch (coverage) {
    case "covered":
      return { label: "完整覆盖", tone: "ok" };
    case "partial":
      return { label: "部分覆盖", tone: "warn" };
    case "noOverlap":
      return { label: "时间范围未覆盖", tone: "danger" };
    default:
      return { label: "保留期未知", tone: "neutral" };
  }
}

export interface FleetCompareGridProps {
  readonly nodes: readonly FleetCompareNodeMetric[];
  readonly localListenAddr?: string | null;
  readonly onInspectNodeTrace?: (
    node: FleetCompareNodeMetric,
    triggerElementId: string,
  ) => void;
  readonly className?: string;
}

/**
 * Multi-service independent side-by-side comparison component.
 * Preserved as a named export for unit test compatibility; never merges
 * costs across services and never substitutes `$0.00` for missing windows.
 */
export function FleetCompareGrid({
  nodes,
  localListenAddr,
  onInspectNodeTrace,
  className,
}: FleetCompareGridProps) {
  const openWithEntry = useInspectorStore((s) => s.openWithEntry);
  const storeListenAddr = useFleetStore((s) => s.gatewayStatus.listenAddr);
  const localPort = extractGatewayPort(localListenAddr ?? storeListenAddr);

  const hasNonComparableWindows =
    nodes.some(
      (n) =>
        n.coverage === "partial" ||
        n.coverage === "noOverlap" ||
        n.coverage === "retentionUnknown",
    ) || new Set(nodes.map((n) => n.windowLabel)).size > 1;

  const handleInspect = (
    node: FleetCompareNodeMetric,
    triggerElementId: string,
  ) => {
    if (!node.sampleTrace) {
      return;
    }
    if (onInspectNodeTrace) {
      onInspectNodeTrace(node, triggerElementId);
      return;
    }
    const trace = node.sampleTrace;
    openWithEntry(
      {
        level: "L0",
        id: trace.traceId,
        title: `${node.nodeName} · ${trace.model}`,
        data: trace,
      },
      { triggerElementId },
    );
  };

  return (
    <section
      aria-label="多服务独立对照"
      data-testid="fleet-compare-grid"
      className={cn("space-y-3", className)}
    >
      <div
        role="status"
        data-testid="fleet-compare-no-sum-notice"
        className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-warn-line bg-warn-bg px-3.5 py-2.5 text-meta text-warn-ink"
      >
        <span className="inline-flex items-center gap-2">
          <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
          {hasNonComparableWindows
            ? "部分服务的时间范围不一致或未覆盖：各服务账单独立展示，不跨服务合并计算。"
            : "多服务独立对照：各服务账单独立展示，不跨服务合并计算。"}
        </span>
        <Badge tone="outline">独立对照 · 不合并计算</Badge>
      </div>

      {nodes.length === 0 ? (
        <div className="rounded-md border border-line bg-surface px-4 py-6 text-center text-meta text-ink-muted">
          暂无可对照的服务记录。
        </div>
      ) : (
        <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
          {nodes.map((node) => {
            const cov = coverageBadgePresentation(node.coverage);
            const isMissingWindow =
              node.coverage === "noOverlap" ||
              node.coverage === "retentionUnknown";
            const triggerId = `fleet-compare-inspect-${node.nodeId}`;
            const hasSampleTrace = Boolean(node.sampleTrace);
            const reqText = isMissingWindow
              ? "—"
              : formatExactUInt64(node.requestsCount).text;
            const tokText = isMissingWindow
              ? "—"
              : formatExactUInt64(node.totalTokens).text;
            const perNodeCost =
              !isMissingWindow && node.costUsd !== null
                ? formatUsdAmount(node.costUsd).text
                : null;

            return (
              <article
                key={node.nodeId}
                data-testid={`fleet-compare-card-${node.nodeId}`}
                data-coverage={node.coverage}
                className="flex flex-col justify-between gap-3 rounded-md border border-line bg-surface p-4 shadow-raised"
              >
                <div className="space-y-2">
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <h3 className="truncate text-ui font-semibold text-ink">
                        {node.nodeName}
                      </h3>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-micro text-ink-muted">
                        <span>{node.windowLabel}</span>
                        {node.isRemote ? (
                          <Badge tone="warn">
                            <Lock className="h-2.5 w-2.5" aria-hidden="true" />
                            远端服务
                          </Badge>
                        ) : (
                          <Badge tone="neutral">
                            {localPort ? `本机 ${localPort}` : "本机服务"}
                          </Badge>
                        )}
                      </div>
                    </div>
                    <Badge
                      tone={cov.tone}
                      data-testid={`fleet-coverage-badge-${node.nodeId}`}
                    >
                      {cov.label}
                    </Badge>
                  </div>

                  {node.metadataOnly ? (
                    <div className="inline-flex items-center gap-1 text-micro text-ink-muted">
                      <ShieldOff className="h-3 w-3 shrink-0" aria-hidden="true" />
                      仅摘要（不含请求正文）
                    </div>
                  ) : null}

                  {isMissingWindow ? (
                    <div
                      data-testid={`fleet-no-overlap-${node.nodeId}`}
                      className="rounded-sm bg-danger-bg px-3 py-2 text-meta text-danger-ink"
                    >
                      {node.coverage === "noOverlap"
                        ? "所选时间范围超出该服务的保留期，暂无数据，未按 0 统计。"
                        : "该服务的数据保留范围未知，暂不展示费用统计。"}
                    </div>
                  ) : (
                    <dl className="grid grid-cols-3 gap-2 border-t border-line pt-2.5 text-meta metric-num">
                      <div>
                        <dt className="text-micro text-ink-muted">请求数</dt>
                        <dd className="font-semibold text-ink">{reqText}</dd>
                      </div>
                      <div>
                        <dt className="text-micro text-ink-muted">Token</dt>
                        <dd className="font-semibold text-ink">{tokText}</dd>
                      </div>
                      <div>
                        <dt className="text-micro text-ink-muted">服务费用</dt>
                        <dd
                          data-testid={`fleet-node-cost-${node.nodeId}`}
                          className="font-semibold text-ink"
                        >
                          {perNodeCost ?? "未知"}
                        </dd>
                      </div>
                    </dl>
                  )}
                </div>

                <div className="flex items-center justify-between gap-2 border-t border-line pt-2.5 text-micro text-ink-muted">
                  <span>
                    {node.retainedSince
                      ? `保留自 ${node.retainedSince}`
                      : "独立服务账单"}
                  </span>
                  <Button
                    id={triggerId}
                    size="xs"
                    variant="outline"
                    disabled={!hasSampleTrace}
                    data-testid={`fleet-inspect-btn-${node.nodeId}`}
                    onClick={() => handleInspect(node, triggerId)}
                  >
                    <Eye className="h-3 w-3" aria-hidden="true" />
                    {hasSampleTrace ? "查看请求详情" : "暂无采样记录"}
                  </Button>
                </div>
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}

export interface TrafficCabinProps {
  readonly defaultSubView?: TrafficCabinSubView | "fleet-compare";
  readonly isActive?: boolean;
  readonly gatewayStatus?: GatewayStatusDTO | null;
  /** Override CAP workspace slot for lightweight unit tests; defaults to full `<UsageWorkspace embedded />`. */
  readonly capWorkspaceSlot?: ReactNode;
}

function normalizeTrafficSubView(
  raw: TrafficCabinSubView | "fleet-compare" | undefined,
): TrafficCabinSubView | null {
  if (raw === "overview" || raw === "requests" || raw === "logs") {
    return raw;
  }
  return null;
}

/**
 * Single-level `用量与日志` workspace:
 * `用量与费用` (overview) | `请求明细` (requests) | `服务日志` (logs).
 */
export function TrafficCabin({
  defaultSubView,
  isActive = true,
  capWorkspaceSlot,
}: TrafficCabinProps) {
  const storeUsageSubView = useNavigationStore((s) => s.usageSubView);
  const openUsageAndLogs = useNavigationStore((s) => s.openUsageAndLogs);
  const adminSection = useNavigationStore((s) => s.adminSection);
  const activeWorkspace = useNavigationStore((s) => s.activeWorkspace);

  const [subView, setSubView] = useState<TrafficCabinSubView>(() => {
    const normalizedDefault = normalizeTrafficSubView(defaultSubView);
    if (normalizedDefault && normalizedDefault !== "overview") {
      return normalizedDefault;
    }
    if (activeWorkspace === "admin" && adminSection === "logs") {
      return "logs";
    }
    return storeUsageSubView;
  });

  const prevStoreSubViewRef = useRef(storeUsageSubView);
  useEffect(() => {
    if (prevStoreSubViewRef.current !== storeUsageSubView) {
      prevStoreSubViewRef.current = storeUsageSubView;
      setSubView(storeUsageSubView);
    }
  }, [storeUsageSubView]);

  const prevAdminSectionRef = useRef(adminSection);
  useEffect(() => {
    const changed = prevAdminSectionRef.current !== adminSection;
    prevAdminSectionRef.current = adminSection;
    if (changed && adminSection === "logs") {
      setSubView("logs");
    }
  }, [adminSection]);

  const handleSubViewChange = (next: TrafficCabinSubView) => {
    setSubView(next);
    prevStoreSubViewRef.current = next;
    openUsageAndLogs(next);
  };

  const logsVisible = Boolean(isActive && subView === "logs");
  const logsAutoload = useAdminSectionAutoload("logs", logsVisible);

  return (
    <div data-testid="nexus-cabin-traffic" className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-3">
        <div className="flex items-center gap-2">
          <Activity className="h-4 w-4 text-ink-secondary" aria-hidden="true" />
          <h2 className="text-section font-semibold text-ink">用量与日志</h2>
        </div>
        <SegmentedControl
          ariaLabel="用量与日志视图切换"
          layoutId="nexus-traffic-subview"
          options={SUB_VIEW_OPTIONS}
          value={subView}
          onValueChange={handleSubViewChange}
        />
      </header>

      {subView === "logs" ? (
        <div className="space-y-3" data-testid="traffic-logs-slot">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-meta text-ink-secondary">
              {logsAutoload.isConnected
                ? "查看服务端实时日志与错误请求记录（切离本页自动停止轮询）"
                : "连接 CPA 服务后可查看服务端主日志与错误请求记录。"}
            </span>
            <div className="flex flex-wrap items-center gap-2">
              {logsAutoload.isConnected ? <AdminReadOnlyLockButton /> : null}
              <Button
                variant="secondary"
                size="xs"
                disabled={!logsAutoload.isConnected || logsAutoload.isRefreshing}
                data-testid="traffic-logs-refresh-btn"
                onClick={logsAutoload.refresh}
              >
                <RefreshCw
                  className={cn(
                    "h-3 w-3",
                    logsAutoload.isRefreshing && "animate-spin",
                  )}
                  aria-hidden="true"
                />
                刷新日志
              </Button>
            </div>
          </div>
          <AdminLogsSection isVisible={logsVisible} />
        </div>
      ) : (
        <div data-testid="traffic-cap-history-slot">
          {capWorkspaceSlot ?? <UsageWorkspace embedded subTab={subView} />}
        </div>
      )}
    </div>
  );
}
