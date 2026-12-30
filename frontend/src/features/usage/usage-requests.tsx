import { AlertTriangle, RefreshCw } from "lucide-react";
import { useMemo } from "react";
import type { CAPSnapshotDTO, CAPWorkspaceSnapshot } from "@/bindings/system";
import { ProviderIcon } from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  mapCapItemsToRequestRows,
  VirtualRequestsTable,
} from "@/components/virtual/virtual-requests-table";
import type { CapAccessMode, CapRetryableResource } from "@/lib/bridge-client";
import { formatCapCompleteness, formatCapTps, isMonthlyCapRange } from "@/lib/formatters";
import { UsageRegionState } from "./usage-region-state";
import {
  EMPTY_HINT_CLASS,
  ExactCount,
  TABLE_CLASS,
  TABLE_WRAP_CLASS,
  TD_CLASS,
  TH_CLASS,
  UnknownValue,
  UsagePagination,
  UsageSection,
} from "./usage-shared";

export const REQUESTS_LIMIT_OPTIONS = ["50", "100", "200", "500"] as const;

function TpsText({
  tps,
  testId,
  splitUnit = false,
}: {
  tps: number | undefined;
  testId?: string;
  splitUnit?: boolean;
}) {
  const fmt = formatCapTps(tps);
  if (fmt.isUnknown) {
    return <UnknownValue hint="没有可用于计算速度的样本" data-testid={testId} />;
  }
  const spaceIdx = splitUnit ? fmt.text.indexOf(" ") : -1;
  return (
    <span data-testid={testId} className="tabular-nums metric-num">
      {spaceIdx > 0 ? (
        <>
          <span>{fmt.text.slice(0, spaceIdx)}</span>
          <span className="ml-0.5 text-body font-normal text-ink-secondary">
            {fmt.text.slice(spaceIdx)}
          </span>
        </>
      ) : (
        fmt.text
      )}
    </span>
  );
}

function SampleBody({ snapshot }: { snapshot: CAPSnapshotDTO }) {
  const completeness = formatCapCompleteness(snapshot.completeness, snapshot.truncatedReason);
  const summary = snapshot.summary;
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={completeness.tone} data-testid="cap-sample-completeness">
          {completeness.label}
        </Badge>
        <span className="text-caption text-ink-muted metric-num">
          已采样 <ExactCount raw={summary?.requests} /> 次 · 服务端共{" "}
          <ExactCount raw={snapshot.total} /> 次
        </span>
      </div>

      {completeness.reasonLabel ? (
        <div
          data-testid="cap-sample-truncated-reason"
          className="flex items-start gap-1.5 rounded-sm border border-warn-line bg-warn-bg px-3 py-1.5 text-meta text-warn-ink"
        >
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>采样提前停止：{completeness.reasonLabel}</span>
        </div>
      ) : null}

      <div data-testid="cap-sample-tps-summary" className="grid gap-3 sm:grid-cols-2">
        {(
          [
            ["端到端速度", summary?.endToEndTps, summary?.endToEndSampleCount, "cap-sample-e2e-tps", "cap-e2e-sample-count"],
            ["生成速度", summary?.generationTps, summary?.generationSampleCount, "cap-sample-gen-tps", "cap-gen-sample-count"],
          ] as const
        ).map(([label, tps, count, tpsId, countId]) => (
          <div key={label} className="rounded-md border border-line bg-sunken/45 p-3.5">
            <div className="text-meta font-medium text-ink-secondary">{label}</div>
            <div className="mt-1 text-kpi font-semibold tabular-nums text-ink">
              <TpsText tps={tps} testId={tpsId} splitUnit />
            </div>
            <div className="mt-1 text-caption text-ink-muted tabular-nums metric-num">
              有效样本 <ExactCount raw={count} data-testid={countId} /> 个
            </div>
          </div>
        ))}
      </div>

      {snapshot.models.length > 0 ? (
        <div className={TABLE_WRAP_CLASS}>
          <table data-testid="cap-sample-models-table" className={TABLE_CLASS}>
            <thead>
              <tr className="border-b border-line bg-subtle">
                <th className={TH_CLASS}>模型</th>
                <th className={`${TH_CLASS} text-right`}>采样</th>
                <th className={`${TH_CLASS} text-right`}>端到端速度</th>
                <th className={`${TH_CLASS} text-right`}>生成速度</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {snapshot.models.map((row, idx) => (
                <tr
                  key={`${row.provider ?? "nil"}-${row.model ?? "nil"}-${String(row.stream)}-${idx}`}
                  className="transition-colors duration-[var(--dur-instant)] hover:bg-hover"
                >
                  <td className={`${TD_CLASS} font-medium text-ink`}>
                    <span className="inline-flex items-center gap-1.5">
                      <ProviderIcon
                        provider={row.provider}
                        modelId={row.model}
                        size="xs"
                        variant="bare"
                      />
                      <span>{row.model ?? "未知模型"}</span>
                      {row.stream !== undefined ? (
                        <span className="text-caption font-normal text-ink-muted">
                          · {row.stream ? "流式" : "单次"}
                        </span>
                      ) : null}
                    </span>
                  </td>
                  <td className={`${TD_CLASS} text-right tabular-nums`}>
                    <ExactCount raw={row.requests} />
                  </td>
                  <td className={`${TD_CLASS} text-right tabular-nums`}>
                    <TpsText tps={row.endToEndTps} />
                    <span className="text-caption text-ink-muted">
                      {" "}(<ExactCount raw={row.endToEndSampleCount} />)
                    </span>
                  </td>
                  <td className={`${TD_CLASS} text-right tabular-nums`}>
                    <TpsText tps={row.generationTps} />
                    <span className="text-caption text-ink-muted">
                      {" "}(<ExactCount raw={row.generationSampleCount} />)
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </div>
  );
}

export function UsageRequests({
  capSnapshot,
  effectiveRange,
  accessMode,
  limitDraft,
  blocked,
  modelFilter,
  onLoadPage,
  onResample,
  onRetry,
  onCancel,
}: {
  capSnapshot: CAPWorkspaceSnapshot;
  effectiveRange: string;
  accessMode: CapAccessMode;
  limitDraft: string;
  blocked: boolean;
  modelFilter?: string;
  onLoadPage: (offset: string, limit: string) => void;
  onResample: () => void;
  onRetry: (resource: CapRetryableResource) => void;
  onCancel: (epoch: string, operationId: string) => void;
}) {
  const sampleRegion = capSnapshot.sampleSummary;
  const requestsRegion = capSnapshot.requestsPage;
  // Sampling only exists for short windows; a monthly snapshot is never reused here (INV-016/018).
  const sampleSnapshot =
    sampleRegion.snapshot && !isMonthlyCapRange(sampleRegion.snapshot.window.range)
      ? sampleRegion.snapshot
      : null;
  const reqSnap = requestsRegion.snapshot;
  const rows = useMemo(() => {
    if (!reqSnap) return null;
    const mapped = mapCapItemsToRequestRows(reqSnap.items);
    const q = modelFilter?.trim().toLowerCase() ?? "";
    if (!q) return mapped;
    return mapped.filter(
      (row) =>
        (row.model ?? "").toLowerCase().includes(q) ||
        (row.provider ?? "").toLowerCase().includes(q),
    );
  }, [modelFilter, reqSnap]);

  return (
    <div className="space-y-4">
      <UsageSection
        title="生成速度"
        data-testid="cap-sample-section"
        actions={
          <Button
            variant="outline"
            size="xs"
            data-testid="cap-load-sample-btn"
            disabled={blocked}
            onClick={onResample}
          >
            <RefreshCw className="h-3 w-3" aria-hidden="true" />
            重新采样
          </Button>
        }
      >
        <UsageRegionState
          resource="sample"
          region={sampleRegion}
          epoch={capSnapshot.epoch}
          effectiveRange={effectiveRange}
          currentAccessMode={accessMode}
          onRetry={onRetry}
          onCancel={onCancel}
          displayed={sampleSnapshot}
        />
        {sampleSnapshot ? (
          <SampleBody snapshot={sampleSnapshot} />
        ) : sampleRegion.status === "loading" ? null : (
          <p className={EMPTY_HINT_CLASS}>
            还没有速度数据。开启顶部的「速度采样」后刷新，或点击「重新采样」。
          </p>
        )}
      </UsageSection>

      <UsageSection title="请求明细" data-testid="cap-requests-section">
        <UsageRegionState
          resource="requests"
          region={requestsRegion}
          epoch={capSnapshot.epoch}
          effectiveRange={effectiveRange}
          currentAccessMode={accessMode}
          onRetry={onRetry}
          onCancel={onCancel}
        />
        {rows !== null ? (
          <>
            <UsagePagination
              testIdPrefix="cap-requests"
              snapshot={reqSnap}
              loading={requestsRegion.status === "loading"}
              limitDraft={limitDraft}
              limitOptions={REQUESTS_LIMIT_OPTIONS}
              limitLabel="请求明细每页条数"
              onLoad={onLoadPage}
            />
            <VirtualRequestsTable rows={rows} />
          </>
        ) : requestsRegion.status === "loading" ? null : (
          <div data-testid="cap-requests-idle" className={EMPTY_HINT_CLASS}>
            <p>还没有读取请求明细</p>
            <Button
              variant="outline"
              size="xs"
              className="mt-2"
              data-testid="cap-requests-load-btn"
              disabled={blocked}
              onClick={() => onLoadPage("0", limitDraft)}
            >
              读取第一页
            </Button>
          </div>
        )}
      </UsageSection>
    </div>
  );
}
