import { AlertTriangle } from "lucide-react";
import type { CAPSnapshotDTO, CAPWorkspaceSnapshot } from "@/bindings/system";
import type { CapAccessMode, CapRetryableResource } from "@/lib/bridge-client";
import { formatExactUInt64, formatUsdAmount } from "@/lib/formatters";
import { UsageRegionState } from "./usage-region-state";
import {
  EMPTY_HINT_CLASS,
  ExactCount,
  TABLE_CLASS,
  TABLE_WRAP_CLASS,
  TD_CLASS,
  TH_CLASS,
  UnknownValue,
  UsageSection,
} from "./usage-shared";

const BREAKDOWN = [
  { key: "inputUsd", label: "输入", swatch: "bg-chart-1" },
  { key: "outputUsd", label: "输出", swatch: "bg-chart-5" },
  { key: "cacheReadUsd", label: "缓存读取", swatch: "bg-chart-3" },
  { key: "cacheCreationUsd", label: "缓存写入", swatch: "bg-chart-7" },
] as const;

function UsdText({ amount, testId }: { amount: number | undefined; testId?: string }) {
  const usd = formatUsdAmount(amount);
  return usd.isUnknown ? (
    <UnknownValue hint="服务没有返回这项费用" data-testid={testId} />
  ) : (
    <span data-testid={testId} className="metric-num">
      {usd.text}
    </span>
  );
}

function CostsBody({ snapshot }: { snapshot: CAPSnapshotDTO }) {
  const summary = snapshot.summary;
  const parts = BREAKDOWN.map((part) => ({
    ...part,
    amount: summary?.[part.key],
  }));
  const coverageComparable = snapshot.coverage !== "noOverlap";
  const knownParts = parts.filter((part) => !formatUsdAmount(part.amount).isUnknown);
  const knownSum = knownParts.reduce(
    (acc, part) =>
      coverageComparable ? acc + Math.max(0, part.amount ?? 0) : acc,
    0,
  );
  const pricedKnown = !formatExactUInt64(summary?.pricedRequests).isUnknown;
  const unpricedKnown = !formatExactUInt64(summary?.unpricedRequests).isUnknown;
  const hasCountMeta = pricedKnown || unpricedKnown;
  const anyModelUnpricedKnown = snapshot.models.some(
    (row) => !formatExactUInt64(row.unpricedRequests).isUnknown,
  );
  const totalUnknown = formatUsdAmount(summary?.totalUsd).isUnknown;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <div className="text-kpi font-semibold tabular-nums text-ink metric-num">
          <UsdText amount={summary?.totalUsd} testId="cap-costs-total-usd" />
        </div>
        {hasCountMeta ? (
          <div className="text-caption text-ink-muted metric-num">
            {pricedKnown ? (
              <>
                已计价 <ExactCount raw={summary?.pricedRequests} /> 次
              </>
            ) : null}
            {pricedKnown && unpricedKnown ? " · " : null}
            {unpricedKnown ? (
              <>
                未计价 <ExactCount raw={summary?.unpricedRequests} /> 次
              </>
            ) : null}
          </div>
        ) : null}
      </div>

      {knownSum > 0 ? (
        <div className="flex h-2 w-full overflow-hidden rounded-full bg-subtle" aria-hidden="true">
          {knownParts.map((part) =>
            part.amount && part.amount > 0 ? (
              <div
                key={part.key}
                className={part.swatch}
                style={{ width: `${(part.amount / knownSum) * 100}%` }}
              />
            ) : null,
          )}
        </div>
      ) : null}

      {knownParts.length > 0 ? (
        <div className="space-y-1.5">
          <dl data-testid="cap-costs-summary" className="grid grid-cols-2 gap-x-4 gap-y-1.5 text-meta">
            {knownParts.map((part) => (
              <div key={part.key} className="flex items-center justify-between gap-2">
                <dt className="inline-flex items-center gap-1.5 text-ink-secondary">
                  <span className={`h-2 w-2 rounded-full ${part.swatch}`} aria-hidden="true" />
                  {part.label}
                </dt>
                <dd className="text-ink tabular-nums">
                  <UsdText amount={part.amount} />
                </dd>
              </div>
            ))}
          </dl>
          {knownParts.length < parts.length || !hasCountMeta ? (
            <p className="text-caption text-ink-muted">
              {knownParts.length < parts.length && !hasCountMeta
                ? "未返回的费用分项与计价次数已自动收起"
                : knownParts.length < parts.length
                  ? "未返回的费用分项已收起，未按 $0 计算"
                  : "服务未返回计价与未计价请求次数"}
            </p>
          ) : null}
        </div>
      ) : (
        <p
          data-testid="cap-costs-summary"
          className="rounded-sm bg-sunken/70 px-3 py-2 text-meta text-ink-muted"
        >
          {totalUnknown
            ? "服务暂未返回费用分项与计价次数明细"
            : hasCountMeta
              ? "服务未返回输入、输出与缓存的分项费用明细"
              : "服务仅返回总费用，未提供分项构成与计价次数明细"}
        </p>
      )}

      {snapshot.models.length > 0 ? (
        <div className={TABLE_WRAP_CLASS}>
          <table data-testid="cap-costs-models-table" className={TABLE_CLASS}>
            <thead>
              <tr className="border-b border-line bg-subtle">
                <th className={TH_CLASS}>模型</th>
                <th className={`${TH_CLASS} text-right`}>费用</th>
                {anyModelUnpricedKnown ? (
                  <th className={`${TH_CLASS} text-right`}>未计价</th>
                ) : null}
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {snapshot.models.map((row, idx) => (
                <tr
                  key={`${row.provider ?? "nil"}-${row.model ?? "nil"}-${idx}`}
                  className="transition-colors duration-[var(--dur-instant)] hover:bg-hover"
                >
                  <td className={`${TD_CLASS} max-w-40 truncate font-medium text-ink`}>
                    {row.model ?? "未知模型"}
                  </td>
                  <td className={`${TD_CLASS} text-right font-semibold tabular-nums`}>
                    <UsdText amount={row.totalUsd} />
                  </td>
                  {anyModelUnpricedKnown ? (
                    <td className={`${TD_CLASS} text-right tabular-nums`}>
                      <ExactCount raw={row.unpricedRequests} />
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}

      {snapshot.missingPrices.length > 0 ? (
        <div
          data-testid="cap-missing-prices-box"
          className="space-y-2 rounded-sm border border-warn-line bg-warn-bg p-3"
        >
          <div className="flex items-center gap-1.5 text-meta font-semibold text-warn-ink">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            以下模型缺少价格，未计入费用
          </div>
          <table data-testid="cap-missing-prices-table" className={TABLE_CLASS}>
            <tbody className="divide-y divide-warn-line">
              {snapshot.missingPrices.map((row, idx) => (
                <tr key={`${row.provider ?? ""}-${row.model ?? ""}-${idx}`}>
                  <td className="py-1 text-ink">
                    {row.model ?? "未知模型"}
                    {row.provider ? (
                      <span className="text-caption text-ink-muted"> · {row.provider}</span>
                    ) : null}
                  </td>
                  <td className="py-1 text-right text-ink">
                    <ExactCount raw={row.requests} /> 次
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

export function UsageCosts({
  capSnapshot,
  effectiveRange,
  accessMode,
  onRetry,
  onCancel,
}: {
  capSnapshot: CAPWorkspaceSnapshot;
  effectiveRange: string;
  accessMode: CapAccessMode;
  onRetry: (resource: CapRetryableResource) => void;
  onCancel: (epoch: string, operationId: string) => void;
}) {
  const region = capSnapshot.costs;
  return (
    <UsageSection title="费用构成" data-testid="cap-costs-section">
      <UsageRegionState
        resource="costs"
        region={region}
        epoch={capSnapshot.epoch}
        effectiveRange={effectiveRange}
        currentAccessMode={accessMode}
        onRetry={onRetry}
        onCancel={onCancel}
      />
      {region.snapshot ? (
        <CostsBody snapshot={region.snapshot} />
      ) : region.status === "loading" ? null : (
        <p className={EMPTY_HINT_CLASS}>还没有费用数据</p>
      )}
    </UsageSection>
  );
}
