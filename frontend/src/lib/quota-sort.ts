import type { AccountDetailDTO, WindowDTO } from "@/bindings/system";

/** Display bucket, in list priority order: needs attention first, paused accounts last. */
export type AccountDisplayStatus = "error" | "low" | "normal" | "disabled";

const STATUS_PRIORITY: Readonly<Record<AccountDisplayStatus, number>> = {
  error: 0,
  low: 1,
  normal: 2,
  disabled: 3,
};

/** Over-limit, blocked, or ≤ 20% remaining. Unknown fractions never count as low (INV-009). */
export function isWindowLowOrOver(win: WindowDTO | null | undefined): boolean {
  if (!win) {
    return false;
  }
  if (win.limitReached === true || win.allowed === false) {
    return true;
  }
  if (win.usedFraction !== null && Number.isFinite(win.usedFraction) && win.usedFraction >= 0.8) {
    return true;
  }
  return (
    win.remainingFraction !== null &&
    Number.isFinite(win.remainingFraction) &&
    win.remainingFraction <= 0.2
  );
}

export function accountHasLowQuota(acc: AccountDetailDTO): boolean {
  return (
    isWindowLowOrOver(acc.fiveHour) ||
    isWindowLowOrOver(acc.sevenDay) ||
    acc.windows.some((w) => isWindowLowOrOver(w))
  );
}

export function accountHasSnapshot(acc: AccountDetailDTO): boolean {
  return Boolean(
    acc.fetchedAt ||
      acc.observedAt ||
      acc.fiveHour ||
      acc.sevenDay ||
      acc.windows.length > 0 ||
      acc.metrics.length > 0 ||
      acc.credits !== null,
  );
}

export function classifyAccount(acc: AccountDetailDTO): AccountDisplayStatus {
  if (acc.disabled) {
    return "disabled";
  }
  if (acc.unavailable || acc.lastError !== null) {
    return "error";
  }
  return accountHasLowQuota(acc) ? "low" : "normal";
}

const nameCollator = new Intl.Collator("zh-Hans-CN", { numeric: true, sensitivity: "base" });

/** Error → low (≤ 20% remaining) → normal → disabled; ties by display name. Never mutates input. */
export function sortAccountsForDisplay(
  accounts: readonly AccountDetailDTO[],
): AccountDetailDTO[] {
  return accounts
    .map((acc) => ({ acc, rank: STATUS_PRIORITY[classifyAccount(acc)] }))
    .sort(
      (a, b) =>
        a.rank - b.rank ||
        nameCollator.compare(a.acc.displayName, b.acc.displayName) ||
        nameCollator.compare(a.acc.accountId, b.acc.accountId),
    )
    .map(({ acc }) => acc);
}
