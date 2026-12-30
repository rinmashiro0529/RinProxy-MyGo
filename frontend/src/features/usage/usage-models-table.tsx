import type { CAPRowDTO, CAPWorkspaceSnapshot } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import type { CapAccessMode, CapRetryableResource } from "@/lib/bridge-client";
import { UsageRegionState } from "./usage-region-state";
import {
  EMPTY_HINT_CLASS,
  ExactCount,
  TABLE_CLASS,
  TABLE_WRAP_CLASS,
  TD_CLASS,
  TH_CLASS,
  UsagePagination,
  UsageSection,
} from "./usage-shared";

export const GROUPS_LIMIT_OPTIONS = ["20", "50", "100", "200", "500"] as const;

function modelMeta(row: CAPRowDTO): string | null {
  const parts: string[] = [];
  if (row.provider) parts.push(row.provider);
  if (row.stream !== undefined) parts.push(row.stream ? "流式" : "单次");
  return parts.length > 0 ? parts.join(" · ") : null;
}

/** Per-model counters (compact display, exact on hover; unknown is "—", never 0). */
export function ModelUsageTable({
  rows,
  emptyText,
  modelFilter,
  "data-testid": testId,
}: {
  rows: readonly CAPRowDTO[];
  emptyText: string;
  modelFilter?: string;
  "data-testid"?: string;
}) {
  const normalizedFilter = modelFilter?.trim().toLowerCase() ?? "";
  const visibleRows = normalizedFilter
    ? rows.filter(
        (row) =>
          (row.model ?? "").toLowerCase().includes(normalizedFilter) ||
          (row.provider ?? "").toLowerCase().includes(normalizedFilter),
      )
    : rows;
  const resolvedEmptyText =
    normalizedFilter && rows.length > 0
      ? `没有匹配「${modelFilter?.trim()}」的模型记录`
      : emptyText;

  return (
    <div className={TABLE_WRAP_CLASS}>
      <table data-testid={testId} className={TABLE_CLASS}>
        <thead>
          <tr className="border-b border-line bg-subtle">
            <th className={TH_CLASS}>模型</th>
            <th className={`${TH_CLASS} text-right`}>请求</th>
            <th className={`${TH_CLASS} text-right`}>输入</th>
            <th className={`${TH_CLASS} text-right`}>输出</th>
            <th className={`${TH_CLASS} text-right`}>总 Token</th>
            <th className={`${TH_CLASS} text-right`}>失败</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-line">
          {visibleRows.length === 0 ? (
            <tr>
              <td colSpan={6} className={`${TD_CLASS} py-6 text-center text-ink-muted`}>
                {resolvedEmptyText}
              </td>
            </tr>
          ) : (
            visibleRows.map((row, idx) => {
              const meta = modelMeta(row);
              return (
                <tr
                  key={`${row.provider ?? "nil"}-${row.model ?? "nil"}-${String(row.stream)}-${idx}`}
                  className="hover:bg-hover"
                >
                  <td className={`${TD_CLASS} max-w-48`}>
                    <div className="truncate font-medium text-ink">{row.model ?? "未知模型"}</div>
                    {meta ? (
                      <div className="truncate text-caption text-ink-muted">{meta}</div>
                    ) : null}
                  </td>
                  <td className={`${TD_CLASS} text-right`}>
                    <ExactCount raw={row.requests} />
                  </td>
                  <td className={`${TD_CLASS} text-right`}>
                    <ExactCount raw={row.inputTokens} />
                  </td>
                  <td className={`${TD_CLASS} text-right`}>
                    <ExactCount raw={row.outputTokens} />
                  </td>
                  <td className={`${TD_CLASS} text-right font-semibold`}>
                    <ExactCount raw={row.totalTokens} />
                  </td>
                  <td className={`${TD_CLASS} text-right`}>
                    <ExactCount raw={row.failedRequests} />
                  </td>
                </tr>
              );
            })
          )}
        </tbody>
      </table>
    </div>
  );
}

export function UsageModelsTable({
  capSnapshot,
  effectiveRange,
  accessMode,
  limitDraft,
  modelFilter,
  onLoadPage,
  onRetry,
  onCancel,
}: {
  capSnapshot: CAPWorkspaceSnapshot;
  effectiveRange: string;
  accessMode: CapAccessMode;
  limitDraft: string;
  modelFilter?: string;
  onLoadPage: (offset: string, limit: string) => void;
  onRetry: (resource: CapRetryableResource) => void;
  onCancel: (epoch: string, operationId: string) => void;
}) {
  const region = capSnapshot.groups;
  const snap = region.snapshot;
  return (
    <UsageSection title="按模型排行" data-testid="cap-groups-section">
      <UsageRegionState
        resource="groups"
        region={region}
        epoch={capSnapshot.epoch}
        effectiveRange={effectiveRange}
        currentAccessMode={accessMode}
        onRetry={onRetry}
        onCancel={onCancel}
      />
      {snap ? (
        <>
          <ModelUsageTable
            rows={snap.items}
            emptyText="这一页没有模型记录"
            modelFilter={modelFilter}
            data-testid="cap-groups-table"
          />
          <UsagePagination
            testIdPrefix="cap-groups"
            snapshot={snap}
            loading={region.status === "loading"}
            limitDraft={limitDraft}
            limitOptions={GROUPS_LIMIT_OPTIONS}
            limitLabel="模型排行每页条数"
            onLoad={onLoadPage}
          />
        </>
      ) : region.status === "loading" ? null : (
        <div className={EMPTY_HINT_CLASS}>
          <p>还没有模型排行数据</p>
          <Button
            variant="outline"
            size="xs"
            className="mt-2"
            data-testid="cap-groups-load-btn"
            onClick={() => onLoadPage("0", limitDraft)}
          >
            读取排行
          </Button>
        </div>
      )}
    </UsageSection>
  );
}
