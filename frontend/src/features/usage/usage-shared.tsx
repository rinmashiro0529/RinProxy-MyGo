import { ChevronLeft, ChevronRight } from "lucide-react";
import type { ReactNode } from "react";
import type { CAPSnapshotDTO } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import {
  HoverCard,
  HoverCardContent,
  HoverCardTrigger,
} from "@/components/ui/hover-card";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { formatCompactDecimal, formatExactUInt64 } from "@/lib/formatters";
import { cn } from "@/lib/utils";
import { parseUInt64Exact } from "@/stores/operation-guard";

export const UNKNOWN_VALUE_HINT = "服务没有返回这项数据，未按 0 计算";

export const TABLE_WRAP_CLASS = "overflow-x-auto rounded-sm border border-line";
export const TABLE_CLASS = "w-full border-collapse text-left text-meta";
export const TH_CLASS = "px-3 py-2 text-caption font-medium text-ink-muted";
export const TD_CLASS = "px-3 py-2";
export const EMPTY_HINT_CLASS =
  "rounded-sm border border-dashed border-line px-4 py-6 text-center text-meta text-ink-muted";

interface ValueProps {
  className?: string;
  /** Adds a tab stop so keyboard users can open the explanation card. */
  focusable?: boolean;
  "data-testid"?: string;
}

/** Unknown is never zero (INV-015): an em dash with an explanation card and an `未知` label for AT. */
export function UnknownValue({
  hint = UNKNOWN_VALUE_HINT,
  className,
  focusable = false,
  "data-testid": testId,
}: ValueProps & { hint?: string }) {
  return (
    <HoverCard>
      <HoverCardTrigger asChild>
        <span
          data-testid={testId}
          data-unknown="true"
          tabIndex={focusable ? 0 : undefined}
          className={cn("cursor-help text-ink-muted", className)}
        >
          <span aria-hidden="true">—</span>
          <span className="sr-only">未知</span>
        </span>
      </HoverCardTrigger>
      <HoverCardContent className="w-56">{hint}</HoverCardContent>
    </HoverCard>
  );
}

/**
 * Exact UInt64 counter: compact display via pure string math, exact decimal
 * in the hover card and for assistive tech. Never passes through `Number`.
 */
export function ExactCount({
  raw,
  compact = true,
  unknownHint,
  className,
  unitClassName,
  focusable = false,
  "data-testid": testId,
}: ValueProps & {
  raw: string | null | undefined;
  compact?: boolean;
  unknownHint?: string;
  unitClassName?: string;
}) {
  const exact = formatExactUInt64(raw);
  if (exact.isUnknown || raw === null || raw === undefined) {
    return (
      <UnknownValue
        hint={unknownHint}
        className={className}
        focusable={focusable}
        data-testid={testId}
      />
    );
  }
  const display = compact ? formatCompactDecimal(raw) : exact.text;
  const unitBreakIndex = compact && unitClassName ? display.indexOf(" ") : -1;
  return (
    <HoverCard>
      <HoverCardTrigger asChild>
        <span
          data-testid={testId}
          data-exact-uint64={raw}
          tabIndex={focusable ? 0 : undefined}
          className={cn("cursor-default metric-num", className)}
        >
          {unitBreakIndex > 0 ? (
            <span aria-hidden="true">
              <span>{display.slice(0, unitBreakIndex)}</span>
              <span className={unitClassName}>{display.slice(unitBreakIndex)}</span>
            </span>
          ) : (
            <span aria-hidden="true">{display}</span>
          )}
          <span className="sr-only">{raw}</span>
        </span>
      </HoverCardTrigger>
      <HoverCardContent className="w-auto max-w-xs">
        <div className="text-caption text-ink-muted">精确值</div>
        <div className="break-all text-control font-semibold text-ink metric-num">
          {exact.text}
        </div>
      </HoverCardContent>
    </HoverCard>
  );
}

export function UsageSection({
  title,
  actions,
  children,
  className,
  "data-testid": testId,
}: {
  title: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  "data-testid"?: string;
}) {
  return (
    <section
      data-testid={testId}
      className={cn(
        "min-w-0 rounded-md border border-line bg-surface shadow-raised",
        className,
      )}
    >
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-3">
        <h2 className="text-control font-semibold text-ink">{title}</h2>
        {actions ? (
          <div className="flex flex-wrap items-center gap-2">{actions}</div>
        ) : null}
      </header>
      <div className="space-y-3 p-4">{children}</div>
    </section>
  );
}

export interface PaginationState {
  readonly offsetRaw: string;
  readonly limitRaw: string;
  readonly prevOffset: string;
  readonly nextOffset: string;
  readonly canPrev: boolean;
  readonly canNext: boolean;
  readonly firstRaw: string | null;
  readonly lastRaw: string | null;
}

/** Offset / limit arithmetic on exact decimal strings via BigInt (INV-015). */
export function computePagination(
  snapshot: CAPSnapshotDTO | null,
  limitDraft: string,
  loading: boolean,
): PaginationState {
  const offsetRaw = snapshot?.offset ?? "0";
  const limitRaw = snapshot?.limit ?? limitDraft;
  const offset = parseUInt64Exact(offsetRaw) ?? 0n;
  const limit = parseUInt64Exact(limitRaw) ?? 50n;
  const total = snapshot?.total ? parseUInt64Exact(snapshot.total) : null;
  const count = BigInt(snapshot?.items.length ?? 0);
  return {
    offsetRaw,
    limitRaw,
    prevOffset: (offset >= limit ? offset - limit : 0n).toString(),
    nextOffset: (offset + limit).toString(),
    canPrev: !loading && offset > 0n,
    canNext: !loading && (total === null || offset + limit < total),
    firstRaw: count > 0n ? (offset + 1n).toString() : null,
    lastRaw: count > 0n ? (offset + count).toString() : null,
  };
}

export function UsagePagination({
  testIdPrefix,
  snapshot,
  loading,
  limitDraft,
  limitOptions,
  limitLabel,
  onLoad,
}: {
  testIdPrefix: string;
  snapshot: CAPSnapshotDTO | null;
  loading: boolean;
  limitDraft: string;
  limitOptions: readonly string[];
  limitLabel: string;
  onLoad: (offset: string, limit: string) => void;
}) {
  const page = computePagination(snapshot, limitDraft, loading);
  return (
    <div
      data-testid={`${testIdPrefix}-pagination`}
      className="flex flex-wrap items-center justify-between gap-2 text-meta text-ink-secondary"
    >
      <span className="metric-num">
        {page.firstRaw && page.lastRaw ? (
          <>
            第 <ExactCount raw={page.firstRaw} compact={false} />–
            <ExactCount raw={page.lastRaw} compact={false} /> 条
          </>
        ) : (
          "本页没有记录"
        )}
        {snapshot?.total ? (
          <>
            {" "}· 共 <ExactCount raw={snapshot.total} /> 条
          </>
        ) : null}
      </span>
      <div className="flex flex-wrap items-center gap-1.5">
        <Select value={limitDraft} onValueChange={(next) => onLoad("0", next)}>
          <SelectTrigger
            aria-label={limitLabel}
            data-testid={`${testIdPrefix}-limit-select`}
            className="h-6 w-auto rounded-xs px-2 text-meta tabular-nums"
          >
            <SelectValue placeholder={`每页 ${limitDraft} 条`} />
          </SelectTrigger>
          <SelectContent align="end">
            {limitOptions.map((lim) => (
              <SelectItem key={lim} value={lim} className="text-meta tabular-nums">
                每页 {lim} 条
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          variant="outline"
          size="xs"
          data-testid={`${testIdPrefix}-prev-btn`}
          disabled={!page.canPrev}
          onClick={() => onLoad(page.prevOffset, page.limitRaw)}
        >
          <ChevronLeft className="h-3 w-3" aria-hidden="true" />
          上一页
        </Button>
        <Button
          variant="outline"
          size="xs"
          data-testid={`${testIdPrefix}-next-btn`}
          disabled={!page.canNext}
          onClick={() => onLoad(page.nextOffset, page.limitRaw)}
        >
          下一页
          <ChevronRight className="h-3 w-3" aria-hidden="true" />
        </Button>
      </div>
    </div>
  );
}
