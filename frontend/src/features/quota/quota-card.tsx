import { Clock, ShieldAlert } from "lucide-react";
import { ProgressMeter } from "@/components/ui/progress-meter";
import {
  describeErrorCode,
  formatFreshnessBadge,
  formatShortResetTime,
  localizeWindowTitle,
  windowDtoToReading,
} from "@/lib/formatters";
import { accountHasSnapshot } from "@/lib/quota-sort";
import { cn } from "@/lib/utils";
import {
  AccountActionsMenu,
  AccountIdentityButton,
  type AccountItemProps,
  AccountStatusIcon,
  resolveDisplayWindows,
  usesFallbackDisplayWindows,
  windowIsLimited,
} from "./quota-list-row";

export function QuotaCard({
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
  const freshness = formatFreshnessBadge({
    source: account.source,
    isStale: account.isStale,
    observedAt: account.observedAt,
    fetchedAt: account.fetchedAt,
  });

  return (
    <div
      data-testid={`quota-account-card-${account.accountId}`}
      onClick={() => onOpenDetail(account.accountId)}
      className={cn(
        "flex flex-col gap-4 rounded-md border border-line bg-surface p-4 shadow-raised transition-[background-color,border-color,box-shadow] duration-[var(--dur-fast)] hover:border-line-strong hover:bg-hover/35",
        selected && "border-accent/45 ring-1 ring-accent/25",
        account.disabled && "opacity-75",
      )}
    >
      <div className="flex items-start justify-between gap-2">
        <AccountIdentityButton
          account={account}
          onOpenDetail={onOpenDetail}
          refreshing={refreshing}
        />
        <div className="flex shrink-0 items-center gap-1">
          <AccountStatusIcon account={account} />
          <AccountActionsMenu
            account={account}
            busy={busy}
            onOpenDetail={onOpenDetail}
            onRefresh={onRefresh}
          />
        </div>
      </div>

      <div className="space-y-3.5">
        <ProgressMeter
          label={localizeWindowTitle(
            firstWin?.title,
            fallbackWindows ? "额度窗口" : "5 小时额度",
          )}
          reading={windowDtoToReading(firstWin)}
          displayMode={displayMode}
          explicitLimited={windowIsLimited(firstWin)}
          sublabel={firstWin ? formatShortResetTime(firstWin.resetAt) : "无该窗口读数"}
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
            sublabel={secondWin ? formatShortResetTime(secondWin.resetAt) : "无该窗口读数"}
          />
        ) : null}
      </div>

      <div className="mt-auto space-y-2">
        {account.lastError ? (
          <div className="flex items-start gap-2 rounded-sm border border-danger-line bg-danger-bg px-2.5 py-1.5 text-meta text-danger-ink">
            <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>
              {describeErrorCode(account.lastError.code)}
              {accountHasSnapshot(account) ? " · 显示上次成功的数据" : ""}
            </span>
          </div>
        ) : null}
        <div
          className={cn(
            "flex items-center gap-1 text-meta metric-num",
            freshness.isStale ? "text-warn-ink" : "text-ink-muted",
          )}
        >
          <Clock className="h-3 w-3 shrink-0" aria-hidden="true" />
          {freshness.label}
        </div>
      </div>
    </div>
  );
}
