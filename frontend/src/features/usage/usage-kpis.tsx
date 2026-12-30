import type { ReactNode } from "react";
import type { CAPRowDTO } from "@/bindings/system";
import {
  HoverCard,
  HoverCardContent,
  HoverCardTrigger,
} from "@/components/ui/hover-card";
import {
  formatCompactDecimal,
  formatExactUInt64,
  formatUsdAmount,
} from "@/lib/formatters";
import { parseUInt64Exact } from "@/stores/operation-guard";
import { ExactCount, UnknownValue } from "./usage-shared";

/** Failure rate with exact BigInt math (one decimal); `null` when either side is unknown or zero requests. */
export function computeFailureRate(
  failedRaw: string | null | undefined,
  requestsRaw: string | null | undefined,
): string | null {
  const failed = failedRaw ? parseUInt64Exact(failedRaw) : null;
  const requests = requestsRaw ? parseUInt64Exact(requestsRaw) : null;
  if (failed === null || requests === null || requests === 0n) {
    return null;
  }
  const permille = (failed * 1000n) / requests;
  return `${(permille / 10n).toString()}.${(permille % 10n).toString()}%`;
}

const KPI_UNIT_CLASS = "ml-0.5 text-body font-normal text-ink-secondary";

function compactOrDash(raw: string | null | undefined): string {
  return formatExactUInt64(raw).isUnknown ? "—" : formatCompactDecimal(raw);
}

function KpiTile({
  label,
  value,
  sub,
}: {
  label: string;
  value: ReactNode;
  sub?: ReactNode;
}) {
  return (
    <div className="min-w-0 rounded-md border border-line bg-surface p-4 shadow-raised">
      <div className="text-meta font-medium text-ink-secondary">{label}</div>
      <div className="mt-1.5 truncate text-kpi font-semibold tabular-nums text-ink metric-num">
        {value}
      </div>
      <div className="mt-1.5 min-h-4 truncate text-meta text-ink-muted tabular-nums metric-num">
        {sub}
      </div>
    </div>
  );
}

export interface UsageKpisProps {
  /** Window summary row, `null` when not loaded for the selected range. */
  summary: CAPRowDTO | null;
  /** Cost summary of the same window, `null` when unavailable. */
  costSummary: CAPRowDTO | null;
  /** Shown on every tile when the whole window is unavailable (not loaded / outside retention). */
  unavailableHint?: string;
  costHint?: string;
}

export function UsageKpis({
  summary,
  costSummary,
  unavailableHint,
  costHint = "所选时间范围的费用尚未读取",
}: UsageKpisProps) {
  const blank = unavailableHint !== undefined || summary === null;
  const hint = unavailableHint ?? "所选时间范围的数据尚未读取";

  if (blank) {
    return (
      <div data-testid="usage-kpis" className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {(
          [
            ["请求数", "usage-kpi-requests"],
            ["总 Token", "usage-kpi-tokens"],
            ["费用", "usage-kpi-cost"],
            ["失败率", "usage-kpi-failure-rate"],
          ] as const
        ).map(([label, testId]) => (
          <KpiTile
            key={testId}
            label={label}
            value={<UnknownValue hint={hint} focusable data-testid={testId} />}
          />
        ))}
      </div>
    );
  }

  const usd = formatUsdAmount(costSummary?.totalUsd);
  const failureRate = computeFailureRate(summary.failedRequests, summary.requests);
  const requestsBig = summary.requests ? parseUInt64Exact(summary.requests) : null;
  const failedBig = summary.failedRequests ? parseUInt64Exact(summary.failedRequests) : null;
  const unpriced = costSummary?.unpricedRequests;
  const hasUnpriced =
    unpriced !== undefined && (parseUInt64Exact(unpriced) ?? 0n) > 0n;
  const hasTokenBreakdown =
    !formatExactUInt64(summary.inputTokens).isUnknown ||
    !formatExactUInt64(summary.outputTokens).isUnknown;

  const requestsSub: ReactNode =
    requestsBig === 0n
      ? "暂无请求记录"
      : requestsBig !== null && failedBig !== null
        ? failedBig === 0n
          ? "全部请求成功"
          : `成功 ${compactOrDash((requestsBig >= failedBig ? requestsBig - failedBig : 0n).toString())} 次`
        : "所选时段累计请求";

  const costSub: ReactNode = !costSummary ? (
    <span className="text-ink-faint">{costHint}</span>
  ) : usd.isUnknown ? (
    "暂未返回费用估算"
  ) : hasUnpriced ? (
    <span className="text-warn-ink">{compactOrDash(unpriced)} 次请求缺少价格</span>
  ) : !formatExactUInt64(costSummary.pricedRequests).isUnknown ? (
    `已计价 ${compactOrDash(costSummary.pricedRequests)} 次`
  ) : (
    "按当前价格表估算"
  );

  const failureSub: ReactNode =
    failureRate === null ? (
      summary.requests === "0" ? (
        "暂无请求记录"
      ) : (
        "缺少失败次数统计"
      )
    ) : failedBig === 0n ? (
      <span className="text-ok-ink">无失败请求</span>
    ) : (
      `失败 ${compactOrDash(summary.failedRequests)} 次`
    );

  return (
    <div data-testid="usage-kpis" className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      <KpiTile
        label="请求数"
        value={
          <ExactCount
            raw={summary.requests}
            unitClassName={KPI_UNIT_CLASS}
            focusable
            data-testid="usage-kpi-requests"
          />
        }
        sub={requestsSub}
      />
      <KpiTile
        label="总 Token"
        value={
          <ExactCount
            raw={summary.totalTokens}
            unitClassName={KPI_UNIT_CLASS}
            focusable
            data-testid="usage-kpi-tokens"
          />
        }
        sub={
          hasTokenBreakdown
            ? `输入 ${compactOrDash(summary.inputTokens)} · 输出 ${compactOrDash(summary.outputTokens)}`
            : "细分项暂未返回"
        }
      />
      <KpiTile
        label="费用"
        value={
          !costSummary || usd.isUnknown ? (
            <UnknownValue
              hint={costSummary ? "服务没有返回费用估算" : costHint}
              focusable
              data-testid="usage-kpi-cost"
            />
          ) : (
            <HoverCard>
              <HoverCardTrigger asChild>
                <span data-testid="usage-kpi-cost" tabIndex={0} className="cursor-default">
                  {usd.text}
                </span>
              </HoverCardTrigger>
              <HoverCardContent className="w-56">
                {!formatExactUInt64(costSummary.pricedRequests).isUnknown ||
                !formatExactUInt64(costSummary.unpricedRequests).isUnknown ? (
                  <>
                    已计价 {formatExactUInt64(costSummary.pricedRequests).text} 次 · 未计价{" "}
                    {formatExactUInt64(costSummary.unpricedRequests).text} 次
                  </>
                ) : (
                  "服务未返回计价与未计价请求次数"
                )}
              </HoverCardContent>
            </HoverCard>
          )
        }
        sub={costSub}
      />
      <KpiTile
        label="失败率"
        value={
          failureRate === null ? (
            <UnknownValue
              hint={
                summary.requests === "0"
                  ? "所选时间范围内没有请求"
                  : "服务没有返回失败次数或请求数"
              }
              focusable
              data-testid="usage-kpi-failure-rate"
            />
          ) : (
            <HoverCard>
              <HoverCardTrigger asChild>
                <span data-testid="usage-kpi-failure-rate" tabIndex={0} className="cursor-default">
                  {failureRate}
                </span>
              </HoverCardTrigger>
              <HoverCardContent className="w-56">
                失败 {formatExactUInt64(summary.failedRequests).text} 次 / 共{" "}
                {formatExactUInt64(summary.requests).text} 次
              </HoverCardContent>
            </HoverCard>
          )
        }
        sub={failureSub}
      />
    </div>
  );
}
