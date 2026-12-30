import {
  ChevronDown,
  LayoutGrid,
  List,
  ListFilter,
  RefreshCw,
  Search,
  SlidersHorizontal,
  X,
} from "lucide-react";
import type { AccountDetailDTO, DiagnosticDTO, QuotaOperationDTO } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import { useMediaQuery } from "@/hooks/use-media-query";
import { ACTION_COPY } from "@/lib/copy";
import { cn } from "@/lib/utils";
import {
  type QuotaDisplayMode,
  type QuotaView,
  useNavigationStore,
} from "@/stores/navigation-store";

const COMPACT_TOOLBAR_QUERY = "(max-width: 639px)";

export type AccountFilterCategory =
  | "all"
  | "active"
  | "codex"
  | "plugin"
  | "attention";

export const ACCOUNT_FILTER_OPTIONS: readonly {
  readonly value: AccountFilterCategory;
  readonly label: string;
}[] = [
  { value: "all", label: "全部" },
  { value: "active", label: "启用中" },
  { value: "codex", label: "Codex" },
  { value: "plugin", label: "插件与其他" },
  { value: "attention", label: "异常或停用" },
];

const DISPLAY_MODE_OPTIONS: readonly SegmentedOption<QuotaDisplayMode>[] = [
  { value: "remaining", label: "剩余" },
  { value: "used", label: "已用" },
];

const VIEW_OPTIONS: readonly SegmentedOption<QuotaView>[] = [
  {
    value: "table",
    label: (
      <>
        <List className="h-3.5 w-3.5" aria-hidden="true" />
        列表
      </>
    ),
  },
  {
    value: "cards",
    label: (
      <>
        <LayoutGrid className="h-3.5 w-3.5" aria-hidden="true" />
        卡片
      </>
    ),
  },
];

interface CategorySubject {
  provider: string;
  disabled: boolean;
  unavailable: boolean;
  hasError: boolean;
}

function matchesCategory(subject: CategorySubject, category: AccountFilterCategory): boolean {
  const isCodex = subject.provider.trim().toLowerCase() === "codex";
  const needsAttention = subject.disabled || subject.unavailable || subject.hasError;
  switch (category) {
    case "all":
      return true;
    case "active":
      return !needsAttention;
    case "codex":
      return isCodex;
    case "plugin":
      return !isCodex;
    case "attention":
      return needsAttention;
  }
}

export function matchesAccountCategory(
  acc: AccountDetailDTO,
  category: AccountFilterCategory,
): boolean {
  return matchesCategory(
    {
      provider: acc.provider,
      disabled: acc.disabled,
      unavailable: acc.unavailable,
      hasError: acc.lastError !== null,
    },
    category,
  );
}

export function matchesDiagnosticCategory(
  row: DiagnosticDTO,
  category: AccountFilterCategory,
): boolean {
  return matchesCategory(
    {
      provider: row.provider,
      disabled: row.statusKind === "disabled",
      unavailable: row.statusKind === "unavailable",
      hasError: row.lastError !== null,
    },
    category,
  );
}

export interface QuotaToolbarProps {
  showAccountControls: boolean;
  searchQuery: string;
  onSearchChange: (query: string) => void;
  category: AccountFilterCategory;
  onCategoryChange: (category: AccountFilterCategory) => void;
  busy: boolean;
  onSync: (force: boolean) => void;
}

export function QuotaToolbar({
  showAccountControls,
  searchQuery,
  onSearchChange,
  category,
  onCategoryChange,
  busy,
  onSync,
}: QuotaToolbarProps) {
  const isCompactToolbar = useMediaQuery(COMPACT_TOOLBAR_QUERY);
  const quotaDisplayMode = useNavigationStore((s) => s.quotaDisplayMode);
  const setQuotaDisplayMode = useNavigationStore((s) => s.setQuotaDisplayMode);
  const quotaView = useNavigationStore((s) => s.quotaView);
  const setQuotaView = useNavigationStore((s) => s.setQuotaView);
  const categoryLabel =
    ACCOUNT_FILTER_OPTIONS.find((opt) => opt.value === category)?.label ?? "全部";

  return (
    <>
      {showAccountControls ? (
        <>
          <div className="relative min-w-[8.5rem] flex-1 sm:w-44 sm:flex-none lg:w-52">
            <Search
              className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted"
              aria-hidden="true"
            />
            <Input
              type="search"
              uiSize="md"
              aria-label="搜索账号、平台或套餐"
              data-testid="quota-search-input"
              value={searchQuery}
              onChange={(e) => onSearchChange(e.target.value)}
              placeholder="搜索账号…"
              className={cn(
                "pl-8 [&::-webkit-search-cancel-button]:hidden",
                searchQuery ? "pr-7" : "pr-2.5",
              )}
            />
            {searchQuery ? (
              <button
                type="button"
                aria-label="清空搜索词"
                onClick={() => onSearchChange("")}
                className="absolute top-1/2 right-1.5 inline-flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-xs text-ink-muted transition-colors duration-[var(--dur-fast)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            ) : null}
          </div>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant={category === "all" ? "outline" : "secondary"}
                size="md"
                aria-label={`账号类别筛选：${categoryLabel}`}
                data-testid="quota-filter-btn"
              >
                <ListFilter className="h-3.5 w-3.5" aria-hidden="true" />
                {categoryLabel}
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuLabel>账号类别</DropdownMenuLabel>
              <DropdownMenuRadioGroup
                value={category}
                onValueChange={(value) => onCategoryChange(value as AccountFilterCategory)}
              >
                {ACCOUNT_FILTER_OPTIONS.map((opt) => (
                  <DropdownMenuRadioItem key={opt.value} value={opt.value}>
                    {opt.label}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>

          {isCompactToolbar ? (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="outline"
                  size="icon"
                  aria-label="显示与视图选项"
                  data-testid="quota-view-options-btn"
                >
                  <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuLabel>额度比例</DropdownMenuLabel>
                <DropdownMenuRadioGroup
                  value={quotaDisplayMode}
                  onValueChange={(value) => setQuotaDisplayMode(value as QuotaDisplayMode)}
                >
                  <DropdownMenuRadioItem value="remaining">剩余</DropdownMenuRadioItem>
                  <DropdownMenuRadioItem value="used">已用</DropdownMenuRadioItem>
                </DropdownMenuRadioGroup>
                <DropdownMenuSeparator />
                <DropdownMenuLabel>额度视图</DropdownMenuLabel>
                <DropdownMenuRadioGroup
                  value={quotaView}
                  onValueChange={(value) => setQuotaView(value as QuotaView)}
                >
                  <DropdownMenuRadioItem value="table">列表</DropdownMenuRadioItem>
                  <DropdownMenuRadioItem value="cards">卡片</DropdownMenuRadioItem>
                </DropdownMenuRadioGroup>
              </DropdownMenuContent>
            </DropdownMenu>
          ) : (
            <>
              <SegmentedControl
                ariaLabel="额度比例切换"
                layoutId="quota-display-mode-pill"
                options={DISPLAY_MODE_OPTIONS}
                value={quotaDisplayMode}
                onValueChange={setQuotaDisplayMode}
                className="h-8 flex-nowrap [&_button]:h-full [&_button]:py-0"
              />

              <SegmentedControl
                ariaLabel="额度视图"
                layoutId="quota-view-pill"
                options={VIEW_OPTIONS}
                value={quotaView}
                onValueChange={setQuotaView}
                className="h-8 flex-nowrap [&_button]:h-full [&_button]:py-0"
              />
            </>
          )}
        </>
      ) : null}

      <div className="inline-flex shrink-0 items-stretch">
        <Button
          variant="primary"
          size="md"
          className="rounded-r-none"
          disabled={busy}
          onClick={() => onSync(false)}
          data-testid="quota-refresh-all-btn"
        >
          <RefreshCw className={cn("h-3.5 w-3.5", busy && "animate-spin")} aria-hidden="true" />
          {ACTION_COPY.sync}
        </Button>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="primary"
              size="md"
              className="rounded-l-none border-l border-accent-fill-ink/25 px-2"
              disabled={busy}
              aria-label="更多同步选项"
              data-testid="quota-sync-menu-btn"
            >
              <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem
              data-testid="quota-force-refresh-all-btn"
              onSelect={() => onSync(true)}
            >
              <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
              {ACTION_COPY.forceSync}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </>
  );
}

/**
 * Progressive sync strip (INV-012): exact `processed / planned` plus the
 * succeeded / failed / skipped partition, straight from the Go operation.
 */
export function QuotaSyncProgress({
  operation,
  onCancel,
}: {
  operation: QuotaOperationDTO;
  onCancel: () => void;
}) {
  const ratio =
    operation.planned > 0
      ? Math.min(100, Math.round((operation.processed / operation.planned) * 100))
      : 0;
  return (
    <div
      className="mb-4 space-y-1.5"
      data-testid="quota-operation-counters"
      data-phase={operation.phase || "idle"}
    >
      <div
        role="progressbar"
        aria-label="同步进度"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={ratio}
        className="h-0.5 w-full overflow-hidden rounded-full bg-subtle"
      >
        <div
          className="h-full rounded-full bg-active-ink transition-[width] duration-[var(--dur-slow)] ease-[var(--ease-out)]"
          style={{ width: `${ratio}%` }}
        />
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2 text-meta text-ink-secondary metric-num">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5">
          <span className="font-medium text-ink">
            {operation.planned > 0
              ? `正在同步 ${operation.processed}/${operation.planned}`
              : "正在读取账号清单…"}
          </span>
          <span className="text-ok-ink">成功 {operation.succeeded}</span>
          <span className="text-danger-ink">失败 {operation.failed}</span>
          <span className="text-warn-ink">跳过 {operation.skipped}</span>
        </div>
        {operation.operationId ? (
          <Button
            variant="ghost"
            size="xs"
            onClick={onCancel}
            data-testid="quota-cancel-refresh-btn"
          >
            取消
          </Button>
        ) : null}
      </div>
    </div>
  );
}
