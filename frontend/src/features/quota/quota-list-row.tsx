import {
  AlertCircle,
  AlertTriangle,
  CheckCircle2,
  Clock,
  Info,
  MoreHorizontal,
  PauseCircle,
  RefreshCw,
} from "lucide-react";
import type { AccountDetailDTO, WindowDTO } from "@/bindings/system";
import {
  formatProviderDisplayName,
  ProviderIcon,
} from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ProgressMeter } from "@/components/ui/progress-meter";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  describeErrorCode,
  formatFreshnessBadge,
  formatLocalTimestamp,
  formatShortResetTime,
  localizeWindowTitle,
  windowDtoToReading,
} from "@/lib/formatters";
import { type AccountDisplayStatus, classifyAccount } from "@/lib/quota-sort";
import { cn } from "@/lib/utils";
import type { QuotaDisplayMode } from "@/stores/navigation-store";

export interface AccountItemProps {
  account: AccountDetailDTO;
  displayMode: QuotaDisplayMode;
  selected: boolean;
  busy: boolean;
  refreshing: boolean;
  onOpenDetail: (accountId: string) => void;
  onRefresh: (accountId: string) => void;
}

export const ACCOUNT_STATUS_LABELS: Readonly<Record<AccountDisplayStatus, string>> = {
  error: "异常",
  low: "偏低",
  normal: "正常",
  disabled: "已停用",
};

export function describeAccountStatus(account: AccountDetailDTO): string {
  const status = classifyAccount(account);
  if (status !== "error") {
    return ACCOUNT_STATUS_LABELS[status];
  }
  if (account.lastError) {
    return `${ACCOUNT_STATUS_LABELS.error}：${describeErrorCode(account.lastError.code)}`;
  }
  return "当前不可用";
}

export function windowIsLimited(win: WindowDTO | null | undefined): boolean {
  return win?.limitReached === true || win?.allowed === false;
}

export function usesFallbackDisplayWindows(
  account: Pick<AccountDetailDTO, "fiveHour" | "sevenDay" | "windows">,
): boolean {
  return (
    account.fiveHour === null &&
    account.sevenDay === null &&
    account.windows.length > 0
  );
}

/**
 * Resolves up to two summary windows for list/card display (LNK-09):
 * uses `fiveHour` / `sevenDay` when either is present, falling back to the
 * first two entries of `account.windows` for plugin/non-Codex accounts.
 */
export function resolveDisplayWindows(
  account: Pick<AccountDetailDTO, "fiveHour" | "sevenDay" | "windows">,
): [WindowDTO | null, WindowDTO | null] {
  if (usesFallbackDisplayWindows(account)) {
    return [account.windows[0] ?? null, account.windows[1] ?? null];
  }
  return [account.fiveHour, account.sevenDay];
}

/** Earliest upcoming reset across the account's windows, or `null` when none is known. */
export function nearestResetAt(account: AccountDetailDTO, now = Date.now()): string | null {
  let best: { iso: string; ms: number } | null = null;
  for (const win of [account.fiveHour, account.sevenDay, ...account.windows]) {
    const ms = win?.resetAt ? Date.parse(win.resetAt) : Number.NaN;
    if (Number.isFinite(ms) && ms > now && (!best || ms < best.ms)) {
      best = { iso: win!.resetAt, ms };
    }
  }
  return best?.iso ?? null;
}

const STATUS_ICON_STYLES: Readonly<Record<AccountDisplayStatus, string>> = {
  error: "text-danger-ink",
  low: "text-warn-ink",
  normal: "text-ok-ink",
  disabled: "text-ink-muted",
};

export function AccountStatusIcon({ account }: { account: AccountDetailDTO }) {
  const status = classifyAccount(account);
  const label = describeAccountStatus(account);
  const Icon =
    status === "error"
      ? AlertCircle
      : status === "low"
        ? AlertTriangle
        : status === "disabled"
          ? PauseCircle
          : CheckCircle2;
  return (
    <span
      role="img"
      aria-label={label}
      title={label}
      data-account-status={status}
      className={cn("inline-flex", STATUS_ICON_STYLES[status])}
    >
      <Icon className="h-4 w-4" aria-hidden="true" />
    </span>
  );
}

export function AccountActionsMenu({
  account,
  busy,
  onOpenDetail,
  onRefresh,
}: Pick<AccountItemProps, "account" | "busy" | "onOpenDetail" | "onRefresh">) {
  return (
    <span
      className="inline-flex"
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => e.stopPropagation()}
    >
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="更多操作"
            data-testid={`quota-row-menu-${account.accountId}`}
          >
            <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuItem
            disabled={busy}
            data-testid={`refresh-account-${account.accountId}`}
            onSelect={() => onRefresh(account.accountId)}
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            刷新此账号
          </DropdownMenuItem>
          <DropdownMenuItem
            data-testid={`quota-row-detail-${account.accountId}`}
            onSelect={() => onOpenDetail(account.accountId)}
          >
            <Info className="h-3.5 w-3.5" aria-hidden="true" />
            详情
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </span>
  );
}

/** Opens the inspector; INV-032: visual text, `aria-label` and `title` share one Go-masked string. */
export function AccountIdentityButton({
  account,
  onOpenDetail,
  refreshing,
}: Pick<AccountItemProps, "account" | "onOpenDetail" | "refreshing">) {
  const displayName = account.displayName;
  const providerLabel = formatProviderDisplayName(account.provider, "");
  const subtitle = [providerLabel, account.plan].filter(Boolean).join(" · ");
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation();
        onOpenDetail(account.accountId);
      }}
      data-testid={`detail-account-${account.accountId}`}
      className="flex min-w-0 items-center gap-3 rounded-sm text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
    >
      <ProviderIcon provider={account.provider} size="lg" />
      <span className="min-w-0">
        <span className="flex items-center gap-1.5">
          <span
            className="truncate text-control font-semibold text-ink"
            aria-label={displayName}
            title={displayName}
          >
            {displayName}
          </span>
          {refreshing ? (
            <RefreshCw className="h-3 w-3 shrink-0 animate-spin text-ink-muted" aria-hidden="true" />
          ) : null}
        </span>
        {subtitle ? (
          <span
            className="block truncate text-meta text-ink-muted"
            aria-label={subtitle}
            title={subtitle}
          >
            {subtitle}
          </span>
        ) : null}
      </span>
    </button>
  );
}

export function QuotaListRow({
  account,
  displayMode,
  selected,
  busy,
  refreshing,
  onOpenDetail,
  onRefresh,
}: AccountItemProps) {
  const [firstWin, secondWin] = resolveDisplayWindows(account);
  const fallbackWindows = usesFallbackDisplayWindows(account);
  const resetAt = nearestResetAt(account);
  const shortResetText = resetAt ? formatShortResetTime(resetAt) : "—";
  const fullResetTooltip = resetAt ? `${formatLocalTimestamp(resetAt)} 重置` : null;
  const freshness = formatFreshnessBadge({
    source: account.source,
    isStale: account.isStale,
    observedAt: account.observedAt,
    fetchedAt: account.fetchedAt,
  });
  const statusNote = account.lastError
    ? describeErrorCode(account.lastError.code)
    : freshness.label;

  return (
    <div
      data-testid={`quota-account-row-${account.accountId}`}
      onClick={() => onOpenDetail(account.accountId)}
      className={cn(
        "grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-3 px-4 py-3.5 transition-colors duration-[var(--dur-fast)] hover:bg-hover/55 lg:grid-cols-12 lg:gap-3.5",
        selected && "bg-subtle",
        account.disabled && "opacity-70",
      )}
    >
      <div className="min-w-0 lg:order-1 lg:col-span-3">
        <AccountIdentityButton
          account={account}
          onOpenDetail={onOpenDetail}
          refreshing={refreshing}
        />
      </div>

      <div className="flex items-center justify-end gap-1 lg:order-4 lg:col-span-1">
        <AccountStatusIcon account={account} />
        <AccountActionsMenu
          account={account}
          busy={busy}
          onOpenDetail={onOpenDetail}
          onRefresh={onRefresh}
        />
      </div>

      <div className="col-span-2 grid gap-3 sm:grid-cols-2 lg:order-2 lg:col-span-5 lg:gap-3.5">
        <ProgressMeter
          label={localizeWindowTitle(
            firstWin?.title,
            fallbackWindows ? "额度窗口" : "5 小时额度",
          )}
          reading={windowDtoToReading(firstWin)}
          displayMode={displayMode}
          explicitLimited={windowIsLimited(firstWin)}
        />
        {!fallbackWindows || secondWin !== null ? (
          <ProgressMeter
            label={localizeWindowTitle(
              secondWin?.title,
              fallbackWindows ? "额度窗口" : "7 天额度",
            )}
            reading={windowDtoToReading(secondWin)}
            displayMode={displayMode}
            explicitLimited={windowIsLimited(secondWin)}
          />
        ) : (
          <div className="hidden sm:block" aria-hidden="true" />
        )}
      </div>

      <div className="col-span-2 flex min-w-0 flex-col gap-0.5 text-meta text-ink-secondary metric-num lg:order-3 lg:col-span-3">
        <div className="flex min-w-0 items-center gap-1.5">
          <Clock className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
          {fullResetTooltip ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <span
                  className="truncate"
                  onClick={(e) => e.stopPropagation()}
                >
                  {shortResetText}
                </span>
              </TooltipTrigger>
              <TooltipContent side="top" className="metric-num">
                {fullResetTooltip}
              </TooltipContent>
            </Tooltip>
          ) : (
            <span className="truncate">{shortResetText}</span>
          )}
        </div>
        <span
          className={cn(
            "truncate pl-5 text-caption",
            account.lastError
              ? "text-danger-ink"
              : freshness.isStale
                ? "text-warn-ink"
                : "text-ink-muted",
          )}
          title={statusNote}
        >
          {statusNote}
        </span>
      </div>
    </div>
  );
}
