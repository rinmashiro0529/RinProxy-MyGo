import { useVirtualizer } from "@tanstack/react-virtual";
import { ArrowUpToLine, Search, X } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import type { CAPRowDTO } from "@/bindings/system";
import {
  formatProviderDisplayName,
  ProviderIcon,
} from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import {
  formatExactUInt64Raw,
  formatLatencyNs,
  formatUsdAmount,
} from "@/lib/formatters";
import { cn } from "@/lib/utils";

export interface CapRequestRowDTO {
  readonly rowIndex: number;
  /** Exact UInt64 decimal string (`0`..`18446744073709551615`) or `null` when unknown (INV-015 / INV-016) */
  readonly sequence: string | null;
  readonly timestampUtc: string;
  readonly provider: string | null;
  readonly model: string | null;
  readonly stream: boolean | null;
  readonly failed: boolean | null;
  readonly inputTokens: string | null;
  readonly outputTokens: string | null;
  readonly reasoningTokens: string | null;
  readonly latencyNs: string | null;
  readonly estimatedUsd: number | null;
}

const PROVIDERS = [
  "anthropic",
  "openai",
  "gemini-vertex",
  "openai-compatible-deepseek",
  "xai",
  null,
] as const;

const MODELS = [
  "claude-sonnet-4-20250514",
  "gpt-5-codex",
  "gemini-2.5-pro",
  "deepseek-reasoner",
  "grok-3",
  null,
] as const;

/**
 * Generates 5,000 deterministic synthetic CAP request rows covering:
 * - Full 64-bit UInt64 strings above `Number.MAX_SAFE_INTEGER` (`18446744073709551615` downward)
 * - Missing (`null`) sequence numbers (`INV-016`: nil sequence is never deduplicated)
 * - Explicit zero (`"0"` / `$0.00`) vs unknown (`null`) token/cost counters (`INV-015`)
 */
export function buildSyntheticCapRequestRows(
  totalCount = 5000,
): readonly CapRequestRowDTO[] {
  const rows: CapRequestRowDTO[] = new Array(totalCount);
  const highAnchor = 18446744073709551615n;

  for (let i = 0; i < totalCount; i++) {
    const isNilSequence = i % 17 === 3;
    const sequence = isNilSequence ? null : (highAnchor - BigInt(i)).toString();

    const minuteOffset = i % 1440;
    const hh = String(23 - Math.floor(minuteOffset / 60)).padStart(2, "0");
    const mm = String(59 - (minuteOffset % 60)).padStart(2, "0");
    const ss = String(59 - (i % 60)).padStart(2, "0");

    const provider = PROVIDERS[i % PROVIDERS.length];
    const model = MODELS[(i * 3) % MODELS.length];
    const stream = i % 19 === 0 ? null : i % 4 !== 0;

    const failed: boolean | null =
      i % 23 === 0 ? null : i % 13 === 0 ? true : false;

    const inputTokens = i % 11 === 0 ? null : String(320 + ((i * 97) % 14800));
    const outputTokens =
      i % 13 === 0 ? "0" : i % 15 === 0 ? null : String(64 + ((i * 53) % 4200));

    // Explicitly exercise both known zero ("0") and unknown (null) reasoning tokens!
    const reasoningTokens =
      i % 5 === 0
        ? "0"
        : i % 5 === 1
          ? null
          : String(128 + ((i * 37) % 2048));

    const latencyNs =
      i % 29 === 0 ? null : String((420 + ((i * 173) % 9800)) * 1_000_000);

    const estimatedUsd =
      i % 9 === 0
        ? 0
        : i % 7 === 0
          ? null
          : Number((((i % 45) + 1) * 0.0034).toFixed(4));

    rows[i] = {
      rowIndex: i + 1,
      sequence,
      timestampUtc: `2026-11-28 ${hh}:${mm}:${ss}Z`,
      provider,
      model,
      stream,
      failed,
      inputTokens,
      outputTokens,
      reasoningTokens,
      latencyNs,
      estimatedUsd,
    };
  }

  return rows;
}

export function mapCapItemsToRequestRows(
  items: readonly CAPRowDTO[],
): readonly CapRequestRowDTO[] {
  return items.map((item, idx) => ({
    rowIndex: idx + 1,
    sequence: item.sequence ?? null,
    timestampUtc: item.time ?? item.hour ?? "未知时间",
    provider: item.provider ?? null,
    model: item.model ?? null,
    stream: item.stream ?? null,
    failed: item.failed ?? null,
    inputTokens: item.inputTokens ?? null,
    outputTokens: item.outputTokens ?? null,
    reasoningTokens: item.reasoningTokens ?? null,
    latencyNs: item.latencyNs ?? null,
    estimatedUsd: item.totalUsd ?? null,
  }));
}

type RowFilterMode = "all" | "failed" | "stream" | "non-stream";

const FILTER_OPTIONS: readonly SegmentedOption<RowFilterMode>[] = [
  { value: "all", label: "全部" },
  { value: "failed", label: "仅失败" },
  { value: "stream", label: "流式" },
  { value: "non-stream", label: "单次" },
];

const ROW_GRID_CLASS =
  "grid grid-cols-[4rem_14rem_9.5rem_11.5rem_6.5rem_5.5rem_5.5rem_5.5rem_5rem_5.5rem] items-center gap-2";

function formatRequestTimestamp(raw: string): string {
  const iso = /^(\d{4})-(\d{2})-(\d{2})[T ](\d{2}:\d{2}(?::\d{2})?)/.exec(raw);
  if (!iso) {
    return raw;
  }
  return `${Number(iso[2])} 月 ${Number(iso[3])} 日 ${iso[4]}`;
}

export interface VirtualRequestsTableProps {
  rows?: readonly CapRequestRowDTO[];
}

export function VirtualRequestsTable({ rows }: VirtualRequestsTableProps) {
  const baseRows = useMemo(
    () => rows ?? buildSyntheticCapRequestRows(5000),
    [rows],
  );
  const [filterMode, setFilterMode] = useState<RowFilterMode>("all");
  const [modelQuery, setModelQuery] = useState("");
  const scrollContainerRef = useRef<HTMLDivElement | null>(null);

  const normalizedQuery = modelQuery.trim().toLowerCase();
  const isFiltered = filterMode !== "all" || normalizedQuery.length > 0;

  const filteredRows = useMemo(() => {
    return baseRows.filter((row) => {
      if (filterMode === "failed" && row.failed !== true) {
        return false;
      }
      if (filterMode === "stream" && row.stream !== true) {
        return false;
      }
      if (filterMode === "non-stream" && row.stream !== false) {
        return false;
      }
      if (!normalizedQuery) {
        return true;
      }
      const modelMatch = (row.model ?? "").toLowerCase().includes(normalizedQuery);
      const providerMatch = (row.provider ?? "").toLowerCase().includes(normalizedQuery);
      const displayProviderMatch = formatProviderDisplayName(row.provider, "")
        .toLowerCase()
        .includes(normalizedQuery);
      return modelMatch || providerMatch || displayProviderMatch;
    });
  }, [baseRows, filterMode, normalizedQuery]);

  const rowVirtualizer = useVirtualizer({
    count: filteredRows.length,
    getScrollElement: () => scrollContainerRef.current,
    estimateSize: () => 40,
    overscan: 8,
    initialRect: { width: 960, height: 420 },
  });

  const virtualItems = rowVirtualizer.getVirtualItems();

  return (
    <div className="space-y-3" data-testid="cap-virtual-requests-section">
      {/* Production toolbar: status/mode capsules + model search + back-to-top */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <SegmentedControl
            ariaLabel="请求筛选"
            layoutId="cap-virtual-row-filter"
            options={FILTER_OPTIONS}
            value={filterMode}
            onValueChange={(next) => {
              setFilterMode(next);
              rowVirtualizer.scrollToIndex(0);
            }}
          />
          <div className="relative w-48 sm:w-56">
            <Search
              className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted"
              aria-hidden="true"
            />
            <Input
              uiSize="sm"
              type="search"
              aria-label="按模型或平台筛选"
              placeholder="筛选模型或平台…"
              data-testid="virtual-requests-search-input"
              value={modelQuery}
              onChange={(e) => {
                setModelQuery(e.target.value);
                rowVirtualizer.scrollToIndex(0);
              }}
              className="pl-7 pr-7"
            />
            {modelQuery ? (
              <button
                type="button"
                aria-label="清空模型筛选"
                onClick={() => {
                  setModelQuery("");
                  rowVirtualizer.scrollToIndex(0);
                }}
                className="absolute top-1/2 right-1.5 inline-flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-xs text-ink-muted transition-colors duration-[var(--dur-instant)] hover:bg-subtle hover:text-ink focus-visible:ring-3 focus-visible:ring-accent-soft focus-visible:outline-none"
              >
                <X className="h-3 w-3" aria-hidden="true" />
              </button>
            ) : null}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2 text-meta tabular-nums metric-num">
          <span className="text-ink-muted">
            {isFiltered ? (
              <>
                匹配{" "}
                <strong className="font-semibold text-ink">
                  {filteredRows.length.toLocaleString("zh-CN")}
                </strong>{" "}
                / {baseRows.length.toLocaleString("zh-CN")} 条
              </>
            ) : (
              <>
                共{" "}
                <strong className="font-semibold text-ink">
                  {baseRows.length.toLocaleString("zh-CN")}
                </strong>{" "}
                条
              </>
            )}
          </span>
          <span className="sr-only">
            虚拟挂载{" "}
            <span data-testid="virtual-mounted-count">{virtualItems.length}</span>{" "}
            行
          </span>
          <Button
            size="xs"
            variant="outline"
            data-testid="virtual-scroll-top-btn"
            onClick={() => rowVirtualizer.scrollToIndex(0)}
          >
            <ArrowUpToLine className="h-3 w-3" aria-hidden="true" />
            回到顶部
          </Button>
        </div>
      </div>

      {/* Horizontal-safe warm table shell + Virtualized scroll viewport */}
      <div className="overflow-x-auto rounded-md border border-line bg-surface">
        <div className="min-w-[56rem]">
          {/* Opaque Sticky Header */}
          <div
            role="row"
            className={cn(
              ROW_GRID_CLASS,
              "bg-sunken sticky top-0 z-10 border-b border-line px-3.5 py-2.5 text-caption font-semibold text-ink-secondary",
            )}
          >
            <div>序号</div>
            <div>请求流水号</div>
            <div>记录时间</div>
            <div>模型与平台</div>
            <div>模式</div>
            <div className="text-right">输入</div>
            <div className="text-right">输出</div>
            <div className="text-right">推理</div>
            <div className="text-right">延迟</div>
            <div className="text-right">估算费用</div>
          </div>

          {/* Virtualized Body */}
          <div
            ref={scrollContainerRef}
            data-testid="virtual-scroll-viewport"
            className="relative h-[26rem] overflow-y-auto"
          >
            {filteredRows.length === 0 ? (
              <div className="flex h-full items-center justify-center px-4 text-meta text-ink-muted">
                当前页或筛选条件下暂无请求记录
              </div>
            ) : (
              <div
                style={{
                  height: `${rowVirtualizer.getTotalSize()}px`,
                  width: "100%",
                  position: "relative",
                }}
              >
                {virtualItems.map((virtualRow) => {
                  const row = filteredRows[virtualRow.index];
                  if (!row) {
                    return null;
                  }
                  const inFmt = formatExactUInt64Raw(row.inputTokens);
                  const outFmt = formatExactUInt64Raw(row.outputTokens);
                  const reasonFmt = formatExactUInt64Raw(row.reasoningTokens);
                  const latFmt = formatLatencyNs(row.latencyNs);
                  const costFmt = formatUsdAmount(row.estimatedUsd);
                  const isOdd = virtualRow.index % 2 === 1;

                  return (
                    <div
                      key={row.rowIndex}
                      role="row"
                      data-row-index={row.rowIndex}
                      style={{
                        position: "absolute",
                        top: 0,
                        left: 0,
                        width: "100%",
                        height: `${virtualRow.size}px`,
                        transform: `translateY(${virtualRow.start}px)`,
                      }}
                      className={cn(
                        ROW_GRID_CLASS,
                        "border-b border-line/65 px-3.5 text-caption transition-colors duration-[var(--dur-instant)] tabular-nums metric-num hover:bg-hover/55",
                        row.failed === true
                          ? "bg-danger-bg/45"
                          : isOdd
                            ? "bg-subtle/25"
                            : "bg-transparent",
                      )}
                    >
                      <div className="text-caption text-ink-muted">
                        #{row.rowIndex}
                      </div>

                      <div className="truncate text-caption">
                        {row.sequence === null ? (
                          <Badge tone="outline">无流水号</Badge>
                        ) : (
                          <span
                            title={`原始十进制串：${row.sequence}`}
                            data-exact-uint64={row.sequence}
                            className="text-ink"
                          >
                            {row.sequence}
                          </span>
                        )}
                      </div>

                      <div
                        title={row.timestampUtc}
                        className="truncate text-caption text-ink-secondary"
                      >
                        {formatRequestTimestamp(row.timestampUtc)}
                      </div>

                      <div className="flex min-w-0 items-center gap-1.5 text-caption">
                        <ProviderIcon
                          provider={row.provider}
                          modelId={row.model}
                          size="xs"
                          variant="bare"
                        />
                        <span className="truncate font-medium text-ink">
                          {row.model ?? "未知模型"}
                        </span>
                        <span className="shrink-0 text-ink-muted">
                          · {formatProviderDisplayName(row.provider, "未知平台")}
                        </span>
                      </div>

                      <div className="flex items-center gap-1">
                        {row.stream === null ? (
                          <span className="text-caption text-ink-muted">未知</span>
                        ) : row.stream ? (
                          <Badge tone="active">流式</Badge>
                        ) : (
                          <Badge tone="neutral">单次</Badge>
                        )}
                        {row.failed === true ? (
                          <Badge tone="danger">失败</Badge>
                        ) : null}
                      </div>

                      <div
                        data-exact-uint64={inFmt.raw ?? undefined}
                        className={cn(
                          "truncate text-right text-caption",
                          inFmt.isUnknown ? "text-ink-muted italic" : "text-ink",
                        )}
                      >
                        {inFmt.text}
                      </div>

                      <div
                        data-exact-uint64={outFmt.raw ?? undefined}
                        className={cn(
                          "truncate text-right text-caption",
                          outFmt.isUnknown
                            ? "text-ink-muted italic"
                            : outFmt.isZero
                              ? "font-semibold text-ink"
                              : "text-ink",
                        )}
                      >
                        {outFmt.text}
                      </div>

                      <div
                        data-exact-uint64={reasonFmt.raw ?? undefined}
                        className={cn(
                          "truncate text-right text-caption",
                          reasonFmt.isUnknown
                            ? "text-ink-muted italic"
                            : reasonFmt.isZero
                              ? "font-semibold text-ink"
                              : "text-ink",
                        )}
                      >
                        {reasonFmt.text}
                      </div>

                      <div
                        className={cn(
                          "text-right text-caption",
                          latFmt.isUnknown
                            ? "text-ink-muted italic"
                            : "text-ink-secondary",
                        )}
                      >
                        {latFmt.text}
                      </div>

                      <div
                        className={cn(
                          "text-right text-caption",
                          costFmt.isUnknown
                            ? "text-ink-muted italic"
                            : costFmt.isZero
                              ? "font-semibold text-ink"
                              : "text-ink",
                        )}
                      >
                        {costFmt.text}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
