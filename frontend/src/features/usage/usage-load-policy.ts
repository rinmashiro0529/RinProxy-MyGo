import type { CAPRegionDTO, CAPWorkspaceSnapshot } from "@/bindings/system";
import { isMonthlyCapRange } from "@/lib/formatters";

/**
 * Auto-load policy for the Usage page (D6). Every decision is read-only over the
 * Core projection: cooldown (`retryAt`) and management circuit state come from
 * Go (INV-005/006) and are never bypassed by an automatic request.
 */

const ALL_REGION_KEYS = [
  "initial",
  "trends",
  "groups",
  "costs",
  "requestsPage",
  "sampleSummary",
] as const;

/** Upper bound accepted by `setTimeout`; larger delays would fire immediately. */
export const MAX_TIMER_DELAY_MS = 2_147_483_647;

function retryAtMs(region: CAPRegionDTO): number {
  const raw = region.error?.retryAt;
  return raw ? Date.parse(raw) : Number.NaN;
}

function isManagementCircuitOpen(region: CAPRegionDTO): boolean {
  const err = region.error;
  if (!err) {
    return false;
  }
  return (
    err.code === "managementUnauthorized" ||
    err.code === "managementForbidden" ||
    (err.scope === "management" && (err.status === 401 || err.status === 403))
  );
}

/** A failed region whose cooldown has not elapsed, or whose management circuit is open. */
export function isRegionCoolingDown(region: CAPRegionDTO, nowMs: number): boolean {
  if (region.status !== "failed" || !region.error) {
    return false;
  }
  if (isManagementCircuitOpen(region)) {
    return true;
  }
  const until = retryAtMs(region);
  if (Number.isFinite(until)) {
    return until > nowMs;
  }
  // Rate limited without a usable deadline: stay conservative (Core fills one in practice).
  return region.error.code === "rateLimited";
}

export type CapBlockKind = "cooldown" | "circuit";

export interface CapBlockState {
  readonly kind: CapBlockKind;
  /** Latest future `retryAt` among cooling regions (ISO string), empty for circuit / unknown. */
  readonly retryAt: string;
}

export function describeCapBlock(
  snapshot: CAPWorkspaceSnapshot,
  nowMs: number,
): CapBlockState | null {
  let block: CapBlockState | null = null;
  let latest = Number.NEGATIVE_INFINITY;
  for (const key of ALL_REGION_KEYS) {
    const region = snapshot[key];
    if (!isRegionCoolingDown(region, nowMs)) {
      continue;
    }
    if (isManagementCircuitOpen(region)) {
      return { kind: "circuit", retryAt: "" };
    }
    const until = retryAtMs(region);
    if (Number.isFinite(until) && until > latest) {
      latest = until;
      block = { kind: "cooldown", retryAt: region.error?.retryAt ?? "" };
    } else if (!block) {
      block = { kind: "cooldown", retryAt: "" };
    }
  }
  return block;
}

/** Milliseconds until the earliest future cooldown elapses, or `null` when nothing is pending. */
export function nextCooldownExpiryDelay(
  snapshot: CAPWorkspaceSnapshot,
  nowMs: number,
): number | null {
  let earliest = Number.POSITIVE_INFINITY;
  for (const key of ALL_REGION_KEYS) {
    const region = snapshot[key];
    if (region.status !== "failed" || isManagementCircuitOpen(region)) {
      continue;
    }
    const until = retryAtMs(region);
    if (Number.isFinite(until) && until > nowMs && until < earliest) {
      earliest = until;
    }
  }
  return Number.isFinite(earliest) ? earliest - nowMs : null;
}

export function hasLoadingRegion(snapshot: CAPWorkspaceSnapshot): boolean {
  return ALL_REGION_KEYS.some((key) => snapshot[key].status === "loading");
}

/** Window range the overview projection currently represents (snapshot first, then failed query). */
function overviewLoadedRange(snapshot: CAPWorkspaceSnapshot): string | null {
  const initial = snapshot.initial;
  return (
    initial.snapshot?.window.range ?? initial.requestedQuery?.window.range ?? null
  );
}

/**
 * Overview auto-load: only when the overview is idle or represents another range,
 * nothing is in flight, and no cooldown / circuit is active.
 */
export function shouldAutoLoadOverview(
  snapshot: CAPWorkspaceSnapshot,
  range: string,
  nowMs: number,
): boolean {
  if (hasLoadingRegion(snapshot) || describeCapBlock(snapshot, nowMs)) {
    return false;
  }
  const initial = snapshot.initial;
  if (initial.status === "idle" && !initial.snapshot) {
    return true;
  }
  return overviewLoadedRange(snapshot) !== range;
}

/**
 * Request details auto-load (only while the 请求明细 tab is open): never on monthly
 * ranges (INV-018), only once Core applied the selected range, never during cooldown.
 */
export function shouldAutoLoadRequests(
  snapshot: CAPWorkspaceSnapshot,
  range: string,
  nowMs: number,
): boolean {
  if (isMonthlyCapRange(range) || snapshot.selectedRange !== range) {
    return false;
  }
  if (hasLoadingRegion(snapshot) || describeCapBlock(snapshot, nowMs)) {
    return false;
  }
  const page = snapshot.requestsPage;
  if (page.status === "idle") {
    return !page.snapshot;
  }
  return page.status === "ready" && page.snapshot?.window.range !== range;
}
