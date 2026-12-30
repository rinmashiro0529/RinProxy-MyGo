import { ArrowRight, ChevronRight, Gauge } from "lucide-react";
import { useMemo, useState } from "react";
import type { AccountDetailDTO, WindowDTO } from "@/bindings/system";
import { ProviderIcon } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { formatQuotaRatio, windowDtoToReading } from "@/lib/formatters";
import {
  inferredProviderLabel,
  inferModelProvider,
  matchesInferredProvider,
} from "@/lib/model-provider";
import { cn } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

interface AccountQuotaSummary {
  readonly account: AccountDetailDTO;
  readonly minRemainingPercent: number | null;
  readonly isHealthyRoutable: boolean;
}

const EXPLICIT_MODEL_ID_RE =
  /\b(?:gemini-(?:\d|pro|flash|ultra|exp)[a-z0-9._-]*|claude-(?:\d|opus|sonnet|haiku)[a-z0-9._-]*|gpt-\d[a-z0-9._-]*|o[134](?:-[a-z0-9._-]+)?)\b/gi;

const MODEL_SUBFAMILY_TOKENS = [
  "opus",
  "sonnet",
  "haiku",
  "flash",
  "mini",
  "nano",
] as const;

function normalizeModelSlug(raw: string): string {
  const trimmed = raw.trim().toLowerCase();
  if (!trimmed) {
    return "";
  }
  const leaf = trimmed.includes("/")
    ? trimmed.slice(trimmed.lastIndexOf("/") + 1)
    : trimmed;
  return leaf.replace(/-\d{8}$/, "").replace(/_+/g, "-");
}

function isWindowResetExpired(win: WindowDTO, nowMs: number): boolean {
  if (!win.resetAt) {
    return false;
  }
  const resetTs = Date.parse(win.resetAt);
  return Number.isFinite(resetTs) && resetTs <= nowMs;
}

function classifyWindowModelRelevance(
  win: WindowDTO,
  activeSlug: string,
  activeWordSet: ReadonlySet<string>,
): "generic" | "matched" | "unmatched" {
  if (!activeSlug) {
    return "generic";
  }
  const combined = `${win.id ?? ""} ${win.title ?? ""}`.trim();
  if (!combined) {
    return "generic";
  }

  const explicitMatches = combined.match(EXPLICIT_MODEL_ID_RE);
  if (explicitMatches && explicitMatches.length > 0) {
    const matched = explicitMatches.some((candidate) => {
      const slug = normalizeModelSlug(candidate);
      return (
        Boolean(slug) &&
        (activeSlug === slug ||
          activeSlug.startsWith(`${slug}-`) ||
          slug.startsWith(`${activeSlug}-`))
      );
    });
    return matched ? "matched" : "unmatched";
  }

  const winWords = new Set(
    combined
      .toLowerCase()
      .split(/[^a-z0-9]+/)
      .filter(Boolean),
  );
  const subfamilies = MODEL_SUBFAMILY_TOKENS.filter((tok) => winWords.has(tok));
  if (subfamilies.length > 0) {
    return subfamilies.every((tok) => activeWordSet.has(tok))
      ? "matched"
      : "unmatched";
  }

  return "generic";
}

function collectAccountWindows(account: AccountDetailDTO): WindowDTO[] {
  const list: WindowDTO[] = [];
  const seen = new Set<string>();
  const add = (win: WindowDTO | null | undefined) => {
    if (!win) return;
    const key = win.id || `${win.title}:${win.durationSeconds ?? ""}`;
    if (seen.has(key)) return;
    seen.add(key);
    list.push(win);
  };
  for (const win of account.windows ?? []) {
    add(win);
  }
  add(account.fiveHour);
  add(account.sevenDay);
  return list;
}

export function computeAccountMinRemaining(
  account: AccountDetailDTO,
  activeModelId?: string | null,
  nowMs: number = Date.now(),
): number | null {
  const windows = collectAccountWindows(account);
  const activeSlug = normalizeModelSlug(activeModelId ?? "");
  const activeWordSet = new Set(activeSlug.split(/[^a-z0-9]+/).filter(Boolean));

  let relevantMinPct: number | null = null;
  for (const win of windows) {
    if (isWindowResetExpired(win, nowMs)) {
      continue;
    }
    const relevance = classifyWindowModelRelevance(
      win,
      activeSlug,
      activeWordSet,
    );
    if (relevance === "unmatched") {
      continue;
    }
    const reading = windowDtoToReading(win);
    const formatted = formatQuotaRatio(reading);
    if (formatted.clampedRemainingPercent === null) {
      continue;
    }
    if (
      relevantMinPct === null ||
      formatted.clampedRemainingPercent < relevantMinPct
    ) {
      relevantMinPct = formatted.clampedRemainingPercent;
    }
  }
  return relevantMinPct;
}

function formatPercentIntegerOrTenth(value: number): string {
  const rounded = Math.round(value * 10) / 10;
  return Number.isInteger(rounded) ? `${rounded}%` : `${rounded.toFixed(1)}%`;
}

/**
 * Passive quota projection capsule for the active chat model's inferred channel (QUOTA-09).
 * Reads ONLY `useWorkspaceStore.quotaSnapshot` — never triggers backend quota requests.
 */
export function QuotaCapsule() {
  const modelId = useChatStore((s) => s.inferenceState.modelId);
  const accounts = useWorkspaceStore((s) => s.quotaSnapshot.accounts);
  const [open, setOpen] = useState(false);

  const summary = useMemo(() => {
    const provider = inferModelProvider(modelId);
    if (!provider) {
      return null;
    }
    const matching = accounts.filter(
      (acc) => !acc.disabled && matchesInferredProvider(acc.provider, provider),
    );
    if (matching.length === 0) {
      return null;
    }
    const nowMs = Date.now();
    const entries: AccountQuotaSummary[] = matching.map((account) => {
      const minRemainingPercent = computeAccountMinRemaining(
        account,
        modelId,
        nowMs,
      );
      const isHealthyRoutable =
        !account.unavailable &&
        !account.lastError &&
        minRemainingPercent !== null &&
        minRemainingPercent > 0;
      return {
        account,
        minRemainingPercent,
        isHealthyRoutable,
      };
    });

    const knownEntries = entries.filter(
      (entry) => entry.minRemainingPercent !== null,
    );
    if (knownEntries.length === 0) {
      return null;
    }

    const healthyEntries = entries.filter((entry) => entry.isHealthyRoutable);

    let representativeRemaining: number;
    let isDangerTone: boolean;

    if (matching.length === 1) {
      representativeRemaining = knownEntries[0]!.minRemainingPercent!;
      isDangerTone =
        !entries[0]!.isHealthyRoutable || representativeRemaining <= 10;
    } else if (healthyEntries.length > 0) {
      let minHealthy = healthyEntries[0]!.minRemainingPercent!;
      let maxHealthy = healthyEntries[0]!.minRemainingPercent!;
      for (const entry of healthyEntries) {
        const pct = entry.minRemainingPercent!;
        if (pct < minHealthy) {
          minHealthy = pct;
        }
        if (pct > maxHealthy) {
          maxHealthy = pct;
        }
      }
      representativeRemaining = minHealthy;
      isDangerTone = maxHealthy <= 10;
    } else {
      let minKnown = knownEntries[0]!.minRemainingPercent!;
      for (const entry of knownEntries) {
        const pct = entry.minRemainingPercent!;
        if (pct < minKnown) {
          minKnown = pct;
        }
      }
      representativeRemaining = minKnown;
      isDangerTone = true;
    }

    const anyStale = matching.some((acc) => acc.isStale);
    return {
      provider,
      providerLabel: inferredProviderLabel(provider),
      representativeRemaining,
      isDangerTone,
      anyStale,
      entries,
    };
  }, [accounts, modelId]);

  if (!summary) {
    return null;
  }

  const minLabel = formatPercentIntegerOrTenth(summary.representativeRemaining);
  const toneClass = summary.isDangerTone
    ? "border-danger-line bg-danger-bg text-danger-ink"
    : summary.representativeRemaining <= 25
      ? "border-warn-line bg-warn-bg text-warn-ink"
      : "border-line bg-surface text-ink-secondary hover:bg-subtle";

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="chat-quota-capsule"
          data-provider={summary.provider}
          aria-label={`${summary.providerLabel} 渠道剩余 ${minLabel}${summary.anyStale ? "，数据较旧" : ""}`}
          className={cn(
            "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-caption transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring metric-num",
            toneClass,
          )}
        >
          <Gauge className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>剩余 {minLabel}</span>
          {summary.anyStale ? (
            <span
              data-testid="chat-quota-capsule-stale"
              className="rounded-full bg-warn-bg px-1.5 py-0.5 text-caption text-warn-ink"
            >
              数据较旧
            </span>
          ) : null}
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        data-testid="chat-quota-capsule-popover"
        className="w-76 space-y-2.5"
      >
        <div className="flex items-start gap-2">
          <ProviderIcon provider={summary.provider} size="sm" className="mt-0.5" />
          <div className="min-w-0 space-y-0.5">
            <div className="text-control font-medium text-ink">
              {summary.providerLabel} 渠道额度
            </div>
            <div className="text-caption text-ink-muted">
              按当前模型匹配渠道估算 · 点击账号查看详情
            </div>
          </div>
        </div>
        <ul className="max-h-56 space-y-1.5 overflow-y-auto overscroll-contain">
          {summary.entries.map(({ account, minRemainingPercent }) => {
            const pctLabel =
              minRemainingPercent === null
                ? "未知"
                : formatPercentIntegerOrTenth(minRemainingPercent);
            const isDepleted = minRemainingPercent !== null && minRemainingPercent <= 0;
            return (
              <li key={account.accountId}>
                <button
                  type="button"
                  data-testid={`chat-quota-capsule-account-${account.accountId}`}
                  onClick={() => {
                    setOpen(false);
                    const nav = useNavigationStore.getState();
                    nav.openQuotaDetail(account.accountId);
                    nav.setWorkspace("quotas");
                  }}
                  className="group flex w-full items-center justify-between gap-2 rounded-sm border border-line bg-subtle px-2.5 py-1.5 text-left text-meta transition-colors duration-[var(--dur-fast)] hover:border-line-strong hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                >
                  <div className="min-w-0 truncate text-ink">
                    {account.displayName}
                    {account.unavailable ? (
                      <span className="ml-1.5 text-caption text-danger-ink">不可用</span>
                    ) : account.lastError ? (
                      <span className="ml-1.5 text-caption text-warn-ink">受限</span>
                    ) : null}
                    {account.isStale ? (
                      <span className="ml-1.5 text-caption text-warn-ink">数据较旧</span>
                    ) : null}
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <span
                      className={cn(
                        "font-medium metric-num",
                        isDepleted || account.unavailable
                          ? "text-danger-ink"
                          : "text-ink-secondary",
                      )}
                    >
                      {pctLabel}
                    </span>
                    <ChevronRight
                      className="h-3.5 w-3.5 text-ink-muted transition-transform duration-[var(--dur-fast)] group-hover:translate-x-0.5 group-hover:text-ink"
                      aria-hidden="true"
                    />
                  </div>
                </button>
              </li>
            );
          })}
        </ul>
        <div className="flex justify-end border-t border-line pt-2">
          <Button
            size="xs"
            variant="ghost"
            data-testid="chat-quota-capsule-goto-btn"
            onClick={() => {
              setOpen(false);
              useNavigationStore.getState().jumpToQuotaFilter(summary.provider);
            }}
          >
            查看全部账号额度
            <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
