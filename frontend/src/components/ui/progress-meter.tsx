import { AlertCircle, AlertTriangle } from "lucide-react";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { formatQuotaRatio, type TriStateReading } from "@/lib/formatters";
import { cn } from "@/lib/utils";
import {
  type QuotaDisplayMode,
  useNavigationStore,
} from "@/stores/navigation-store";

export interface ProgressMeterProps {
  label: string;
  reading: TriStateReading;
  sublabel?: string;
  displayMode?: QuotaDisplayMode;
  explicitLimited?: boolean;
  className?: string;
}

export function ProgressMeter({
  label,
  reading,
  sublabel,
  displayMode,
  explicitLimited = false,
  className,
}: ProgressMeterProps) {
  const storeDisplayMode = useNavigationStore((s) => s.quotaDisplayMode);
  const mode = displayMode ?? storeDisplayMode;
  const formatted = formatQuotaRatio(reading);

  const isExceeded = formatted.exceeded;
  const isExhausted = reading.kind === "finite" && reading.value >= 1;
  const isOverQuota = isExceeded || isExhausted || explicitLimited;
  const isLowRemaining =
    !isOverQuota &&
    formatted.clampedRemainingPercent !== null &&
    formatted.clampedRemainingPercent <= 20;

  const remainingText =
    formatted.clampedRemainingPercent !== null
      ? `${formatted.clampedRemainingPercent.toFixed(formatted.clampedRemainingPercent % 1 === 0 ? 0 : 1)}%`
      : null;

  const primaryHeadline =
    reading.kind === "unknown"
      ? "—"
      : reading.kind === "unlimited"
        ? "不限额"
        : isExceeded
          ? "已超限"
          : mode === "remaining"
            ? `${remainingText} 剩余`
            : `${formatted.primary} 已用`;

  const barValuePercent: number | null =
    reading.kind === "unknown"
      ? null
      : reading.kind === "unlimited"
        ? mode === "remaining"
          ? 100
          : 0
        : mode === "remaining"
          ? formatted.clampedRemainingPercent
          : formatted.clampedUsedBarPercent;

  const fillWidthPercent: number | null =
    barValuePercent === null ? null : isOverQuota ? 100 : barValuePercent;

  const barColor = isOverQuota
    ? "bg-danger-ink meter-exceeded-stripes"
    : isLowRemaining
      ? "bg-[var(--status-warn-bar)]"
      : reading.kind === "unlimited"
        ? "bg-ok-ink"
        : "bg-[var(--meter-normal)]";

  const statusText = explicitLimited
    ? "上游已限制使用"
    : isExceeded
      ? null
      : isExhausted
        ? "已用完"
        : isLowRemaining
          ? "剩余额度偏低"
          : null;

  const tooltipBreakdown =
    reading.kind === "finite" && remainingText !== null
      ? `已用 ${formatted.primary} · 余 ${remainingText}`
      : null;

  const headlineClass = cn(
    "inline-flex shrink-0 items-center gap-1 font-semibold metric-num",
    isOverQuota
      ? "text-danger-ink"
      : isLowRemaining
        ? "text-warn-ink"
        : reading.kind === "unknown"
          ? "text-ink-muted font-normal"
          : "text-ink",
  );

  const unknownText =
    reading.kind === "unknown"
      ? mode === "remaining"
        ? "剩余比例未知"
        : "已用比例未知"
      : null;

  const effectiveSublabel =
    sublabel && !(reading.kind === "unknown" && sublabel === "无该窗口读数")
      ? sublabel
      : null;

  const hasFooterRow = Boolean(unknownText || effectiveSublabel || statusText);

  return (
    <div className={cn("space-y-1.5", className)}>
      <div className="flex items-baseline justify-between gap-2 text-control">
        <span className="truncate font-medium text-ink">{label}</span>
        {tooltipBreakdown ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <span data-progress-headline="" className={cn(headlineClass, "cursor-default")}>
                {isExceeded ? (
                  <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                ) : null}
                {primaryHeadline}
              </span>
            </TooltipTrigger>
            <TooltipContent side="top" className="metric-num">
              {tooltipBreakdown}
            </TooltipContent>
          </Tooltip>
        ) : (
          <span data-progress-headline="" className={headlineClass}>
            {primaryHeadline}
          </span>
        )}
      </div>

      {tooltipBreakdown ? (
        <span className="sr-only">{tooltipBreakdown}</span>
      ) : null}

      {/* Determinate progress bar renders ONLY when percentage is known; unknown never draws a zero-filled bar */}
      {barValuePercent !== null && fillWidthPercent !== null ? (
        <div
          role="progressbar"
          aria-label={`${label} 额度进度`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(barValuePercent)}
          aria-valuetext={primaryHeadline}
          className="h-1.5 w-full overflow-hidden rounded-full bg-subtle"
        >
          <div
            data-progress-fill=""
            className={cn(
              "h-full rounded-full transition-[width] duration-[var(--dur-slow)] ease-[var(--ease-out)]",
              barColor,
            )}
            style={{ width: `${fillWidthPercent}%` }}
          />
        </div>
      ) : (
        <div
          aria-hidden="true"
          data-progress-unknown=""
          className="h-1.5 w-full rounded-full border border-dashed border-line-strong"
        />
      )}

      {hasFooterRow ? (
        <div
          data-progress-footer=""
          className="flex flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-meta metric-num"
        >
          {unknownText ? (
            <span className="text-ink-muted">
              {unknownText}
              {effectiveSublabel ? ` · ${effectiveSublabel}` : ""}
            </span>
          ) : effectiveSublabel ? (
            <span className="text-ink-muted">{effectiveSublabel}</span>
          ) : null}

          {statusText ? (
            <span
              className={cn(
                "inline-flex items-center gap-1 font-medium",
                isOverQuota ? "text-danger-ink" : "text-warn-ink",
              )}
            >
              {isOverQuota ? (
                <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              ) : (
                <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              )}
              {statusText}
            </span>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
