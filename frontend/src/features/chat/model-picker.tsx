import {
  Check,
  ChevronDown,
  Clock,
  KeyRound,
  RefreshCw,
  Search,
  Swords,
} from "lucide-react";
import {
  type KeyboardEvent,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import type {
  AccountDetailDTO,
  AuthFileEntry,
  Model,
  RoutingRuleDTO,
} from "@/bindings/system";
import {
  formatProviderDisplayName,
  ProviderIcon,
} from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { useMediaQuery } from "@/hooks/use-media-query";
import {
  inferModelProvider,
  matchesInferredProvider,
} from "@/lib/model-provider";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import { useChatStore } from "@/stores/chat-store";
import { useFleetStore } from "@/stores/fleet-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { INFERENCE_SETUP_CARD_ID } from "./inference-setup-card";

const OTHER_GROUP = "其他";
const COMPACT_MODEL_PICKER_QUERY = "(max-width: 639px)";

const MODEL_WORD_OVERRIDES: Readonly<Record<string, string>> = {
  claude: "Claude",
  gpt: "GPT",
  codex: "Codex",
  gemini: "Gemini",
  grok: "Grok",
  deepseek: "DeepSeek",
  qwen: "Qwen",
  qwq: "QwQ",
  llama: "Llama",
  mistral: "Mistral",
  ministral: "Ministral",
  codestral: "Codestral",
  pixtral: "Pixtral",
  sonnet: "Sonnet",
  opus: "Opus",
  haiku: "Haiku",
  pro: "Pro",
  flash: "Flash",
  mini: "Mini",
  nano: "Nano",
  preview: "Preview",
  latest: "Latest",
};

export function isResponsesWireModel(rawId: string): boolean {
  const trimmed = rawId.trim();
  if (!trimmed) {
    return false;
  }
  const leaf = trimmed.includes("/")
    ? trimmed.slice(trimmed.lastIndexOf("/") + 1)
    : trimmed;
  return /^(?:gpt-5|o3|o4|codex)(?:$|[-._\d])/i.test(leaf);
}

function matchesSimpleModelGlob(pattern: string, modelId: string): boolean {
  const trimmed = pattern.trim().toLowerCase();
  const target = modelId.trim().toLowerCase();
  if (!trimmed || !target) {
    return false;
  }
  if (trimmed === "*") {
    return true;
  }
  if (!trimmed.includes("*")) {
    return trimmed === target;
  }
  const prefix = trimmed.slice(0, trimmed.indexOf("*"));
  return target.startsWith(prefix);
}

function isAccountCooling(acc: AccountDetailDTO, nowMs: number): boolean {
  if (acc.unavailable) {
    return true;
  }
  if (
    acc.lastError?.status === 429 ||
    acc.lastError?.code === "rateLimited"
  ) {
    return true;
  }
  if (
    acc.fiveHour?.limitReached === true ||
    acc.sevenDay?.limitReached === true
  ) {
    return true;
  }
  if (acc.lastError?.retryAt) {
    const ts = Date.parse(acc.lastError.retryAt);
    if (Number.isFinite(ts) && ts > nowMs) {
      return true;
    }
  }
  return false;
}

function isAuthFileCooling(af: AuthFileEntry, nowMs: number): boolean {
  if (af.unavailable || af.status.toLowerCase().includes("cool")) {
    return true;
  }
  if (af.nextRetryAfter) {
    const ts = Date.parse(af.nextRetryAfter);
    if (Number.isFinite(ts) && ts > nowMs) {
      return true;
    }
  }
  return false;
}

export interface ModelProphetHints {
  readonly tierLabel: "订阅" | "按量" | null;
  readonly tierKind: "tier0" | "tier1" | null;
  readonly supportsResponsesWire: boolean;
  readonly isPoolCooling: boolean;
}

export function resolveModelProphetHints(
  model: Model,
  context: {
    readonly accounts?: readonly AccountDetailDTO[];
    readonly authFiles?: readonly AuthFileEntry[];
    readonly routingRules?: readonly RoutingRuleDTO[];
    readonly nowMs?: number;
  } = {},
): ModelProphetHints {
  const nowMs = context.nowMs ?? Date.now();
  const supportsResponsesWire = isResponsesWireModel(model.id);
  const inferred = inferModelProvider(model.id || model.owned_by);
  const ownerLower = (model.owned_by || "").trim().toLowerCase();

  let tierKind: "tier0" | "tier1" | null = null;
  for (const rule of context.routingRules ?? []) {
    if (!rule.enabled) {
      continue;
    }
    if (matchesSimpleModelGlob(rule.matchModelGlob, model.id)) {
      const bt = (rule.billingTier || "").toLowerCase();
      if (bt.includes("tier1") || bt.includes("payg") || bt.includes("meter")) {
        tierKind = "tier1";
      } else if (bt.includes("tier0") || bt.includes("sub")) {
        tierKind = "tier0";
      }
      break;
    }
  }

  const matchingAccounts = (context.accounts ?? []).filter(
    (acc) =>
      !acc.disabled &&
      (inferred
        ? matchesInferredProvider(acc.provider, inferred)
        : Boolean(ownerLower) && acc.provider.toLowerCase() === ownerLower),
  );
  const matchingAuthFiles = (context.authFiles ?? []).filter(
    (af) =>
      !af.disabled &&
      (inferred
        ? matchesInferredProvider(af.provider || af.type, inferred)
        : Boolean(ownerLower) &&
          (af.provider || af.type).toLowerCase() === ownerLower),
  );

  // Only mark provider-wide rate limiting when there is at least one enabled account
  // and EVERY enabled account for that provider is currently cooling/unavailable.
  const enabledCoolingStates = new Map<string, boolean>();
  matchingAuthFiles.forEach((af, idx) => {
    const key =
      (af.id || af.name || af.authIndex || "").trim() || `__af_${idx}`;
    enabledCoolingStates.set(key, isAuthFileCooling(af, nowMs));
  });
  matchingAccounts.forEach((acc, idx) => {
    const key = (acc.accountId || "").trim() || `__acc_${idx}`;
    const cooling = isAccountCooling(acc, nowMs);
    const prev = enabledCoolingStates.get(key);
    enabledCoolingStates.set(key, prev === undefined ? cooling : prev || cooling);
  });

  const isPoolCooling =
    enabledCoolingStates.size > 0 &&
    Array.from(enabledCoolingStates.values()).every(Boolean);

  return {
    tierKind,
    tierLabel:
      tierKind === "tier0" ? "订阅" : tierKind === "tier1" ? "按量" : null,
    supportsResponsesWire,
    isPoolCooling,
  };
}

export function formatFriendlyModelName(rawId: string): string {
  const trimmed = rawId.trim();
  if (!trimmed) {
    return "";
  }
  const leaf = trimmed.includes("/")
    ? trimmed.slice(trimmed.lastIndexOf("/") + 1)
    : trimmed;
  const withoutDate = leaf.replace(/-\d{8}$/, "");
  if (/^o\d(?:$|[-._])/i.test(withoutDate)) {
    return withoutDate;
  }
  if (!withoutDate.includes("-") && !withoutDate.includes("_")) {
    return MODEL_WORD_OVERRIDES[withoutDate.toLowerCase()] ?? trimmed;
  }
  const tokens = withoutDate.split(/[-_]+/).filter(Boolean);
  const recognized = tokens.some(
    (tok) => tok.toLowerCase() in MODEL_WORD_OVERRIDES,
  );
  if (!recognized) {
    return withoutDate;
  }

  const out: string[] = [];
  for (let i = 0; i < tokens.length; i += 1) {
    const tok = tokens[i]!;
    const lower = tok.toLowerCase();
    if (
      /^\d+$/.test(tok) &&
      i + 1 < tokens.length &&
      /^\d+$/.test(tokens[i + 1]!) &&
      tokens[i + 1]!.length === 1
    ) {
      out.push(`${tok}.${tokens[i + 1]!}`);
      i += 1;
      continue;
    }
    if (
      lower === "gpt" &&
      i + 1 < tokens.length &&
      /^\d/.test(tokens[i + 1]!)
    ) {
      out.push(`GPT-${tokens[i + 1]!}`);
      i += 1;
      continue;
    }
    out.push(MODEL_WORD_OVERRIDES[lower] ?? tok);
  }
  return out.join(" ");
}

export function formatModelTokenLimit(tokens?: number | null): string | null {
  if (typeof tokens !== "number" || !Number.isFinite(tokens) || tokens <= 0) {
    return null;
  }
  if (tokens === 1_048_576) {
    return "1M";
  }
  if (tokens >= 1_000_000) {
    const m = Math.round((tokens / 1_000_000) * 10) / 10;
    return Number.isInteger(m) ? `${m}M` : `${m.toFixed(1)}M`;
  }
  if (tokens >= 1024 && tokens % 1024 === 0) {
    return `${tokens / 1024}K`;
  }
  if (tokens >= 1000) {
    const k = Math.round((tokens / 1000) * 10) / 10;
    return Number.isInteger(k) ? `${k}K` : `${k.toFixed(1)}K`;
  }
  return String(Math.round(tokens));
}

function groupModels(
  models: readonly Model[],
  query: string,
): [string, Model[]][] {
  const q = query.trim().toLowerCase();
  const groups = new Map<string, Model[]>();
  for (const model of models) {
    const owner = model.owned_by.trim() || OTHER_GROUP;
    const ownerDisplay = formatProviderDisplayName(owner, OTHER_GROUP);
    const friendly = formatFriendlyModelName(model.id);
    if (
      q &&
      !model.id.toLowerCase().includes(q) &&
      !friendly.toLowerCase().includes(q) &&
      !owner.toLowerCase().includes(q) &&
      !ownerDisplay.toLowerCase().includes(q)
    ) {
      continue;
    }
    const list = groups.get(owner) ?? [];
    list.push(model);
    groups.set(owner, list);
  }
  return [...groups.entries()];
}

function focusInferenceSetup(): void {
  const card = document.getElementById(INFERENCE_SETUP_CARD_ID);
  card?.scrollIntoView?.({ block: "nearest" });
  const action = card?.querySelector<HTMLElement>("button:not([disabled])");
  (action ?? card)?.focus();
}

function modelOptionDomId(baseId: string, index: number): string {
  return `${baseId}-model-opt-${index}`;
}

export interface ModelSelectorProps {
  readonly value: string;
  readonly onValueChange: (modelId: string) => void;
  readonly models: readonly Model[];
  readonly disabled?: boolean;
  readonly optionDisabled?: boolean;
  readonly isRefreshing?: boolean;
  readonly onRefresh?: () => void;
  readonly allowArenaLaunch?: boolean;
  readonly onLaunchArena?: (preferredSecondModelId?: string) => void;
  readonly triggerTestId?: string;
  readonly testIdPrefix?: string;
  readonly triggerVariant?: "ghost" | "outline" | "surface";
  readonly triggerClassName?: string;
  readonly ariaLabel?: string;
  readonly placeholder?: string;
  readonly align?: "start" | "end";
  readonly open?: boolean;
  readonly onOpenChange?: (open: boolean) => void;
}

export function ModelSelector({
  value,
  onValueChange,
  models,
  disabled = false,
  optionDisabled = false,
  isRefreshing = false,
  onRefresh,
  allowArenaLaunch = false,
  onLaunchArena,
  triggerTestId,
  testIdPrefix = "chat-model",
  triggerVariant = "ghost",
  triggerClassName,
  ariaLabel,
  placeholder = "选择模型",
  align = "start",
  open: controlledOpen,
  onOpenChange,
}: ModelSelectorProps) {
  const quotaAccounts = useWorkspaceStore((s) => s.quotaSnapshot.accounts);
  const adminAuthFiles = useAdminStore((s) => s.snapshot.authFiles);
  const routingRules = useFleetStore((s) => s.routingRules);
  const isCompact = useMediaQuery(COMPACT_MODEL_PICKER_QUERY);

  const [uncontrolledOpen, setUncontrolledOpen] = useState(false);
  const open = controlledOpen ?? uncontrolledOpen;
  const [query, setQuery] = useState("");
  const [highlightedIndex, setHighlightedIndex] = useState(0);
  const searchRef = useRef<HTMLInputElement | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);
  const composingRef = useRef(false);
  const wasOpenRef = useRef(false);
  const listBaseId = useId();

  const resolvedTriggerTestId = triggerTestId ?? `${testIdPrefix}-picker-trigger`;
  const isSelectionDisabled = disabled || optionDisabled;

  const setOpenState = (next: boolean) => {
    if (controlledOpen === undefined) {
      setUncontrolledOpen(next);
    }
    onOpenChange?.(next);
  };

  useEffect(() => {
    if (open && !wasOpenRef.current) {
      const idx = models.findIndex((m) => m.id === value);
      setHighlightedIndex(idx >= 0 ? idx : 0);
    } else if (!open && wasOpenRef.current) {
      setQuery("");
      composingRef.current = false;
    }
    wasOpenRef.current = open;
  }, [models, open, value]);

  const groups = useMemo(() => groupModels(models, query), [models, query]);
  const flatModels = useMemo(
    () => groups.flatMap(([, list]) => list),
    [groups],
  );
  const flatIndexByModelId = useMemo(() => {
    const map = new Map<string, number>();
    flatModels.forEach((m, idx) => {
      map.set(m.id, idx);
    });
    return map;
  }, [flatModels]);

  const activeIndex =
    flatModels.length === 0
      ? -1
      : Math.min(Math.max(0, highlightedIndex), flatModels.length - 1);

  useEffect(() => {
    if (!open || activeIndex < 0) {
      return;
    }
    const domId = modelOptionDomId(listBaseId, activeIndex);
    const el = listRef.current?.querySelector<HTMLElement>(
      `#${CSS.escape(domId)}`,
    );
    el?.scrollIntoView?.({ block: "nearest" });
  }, [activeIndex, listBaseId, open]);

  const selectedModel = models.find((m) => m.id === value);
  const friendlyCurrent = value ? formatFriendlyModelName(value) : "";

  const handleOpenChange = (next: boolean) => {
    if (next && disabled) {
      return;
    }
    setOpenState(next);
  };

  const commitModelSelection = (modelId: string) => {
    setOpenState(false);
    setQuery("");
    onValueChange(modelId);
  };

  const handleLaunchArena = () => {
    const highlightedModel =
      activeIndex >= 0 ? flatModels[activeIndex]?.id : undefined;
    const preferredSecond =
      highlightedModel && highlightedModel !== value
        ? highlightedModel
        : undefined;
    setOpenState(false);
    setQuery("");
    onLaunchArena?.(preferredSecond);
  };

  const handleSearchKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    const native = e.nativeEvent as globalThis.KeyboardEvent;
    if (
      native.isComposing ||
      composingRef.current ||
      e.keyCode === 229 ||
      native.keyCode === 229
    ) {
      return;
    }
    if (flatModels.length === 0) {
      return;
    }
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        setHighlightedIndex((activeIndex + 1) % flatModels.length);
        break;
      case "ArrowUp":
        e.preventDefault();
        setHighlightedIndex(
          (activeIndex - 1 + flatModels.length) % flatModels.length,
        );
        break;
      case "Home":
        e.preventDefault();
        setHighlightedIndex(0);
        break;
      case "End":
        e.preventDefault();
        setHighlightedIndex(flatModels.length - 1);
        break;
      case "Enter": {
        const target = flatModels[activeIndex];
        if (target && !isSelectionDisabled) {
          e.preventDefault();
          commitModelSelection(target.id);
        }
        break;
      }
      default:
        break;
    }
  };

  const resolvedButtonVariant =
    triggerVariant === "ghost" ? "ghost" : "outline";

  const triggerButton = (
    <Button
      size="sm"
      variant={resolvedButtonVariant}
      disabled={disabled}
      aria-label={
        ariaLabel ?? (value ? `当前模型 ${value}，切换模型` : placeholder)
      }
      data-testid={resolvedTriggerTestId}
      onClick={isCompact ? () => handleOpenChange(true) : undefined}
      className={cn(
        "min-w-0 max-w-64 gap-1.5",
        triggerVariant !== "ghost" && "justify-between",
        triggerVariant === "surface" &&
          "bg-elevated hover:border-line-strong hover:bg-hover",
        triggerClassName,
      )}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        {value ? (
          <ProviderIcon
            provider={selectedModel?.owned_by}
            modelId={value}
            size="xs"
            variant="bare"
          />
        ) : null}
        <span
          className={cn(
            "truncate font-medium",
            value ? "text-ink" : "text-ink-muted",
          )}
        >
          {friendlyCurrent || placeholder}
          {value && friendlyCurrent !== value ? (
            <span className="sr-only"> ({value})</span>
          ) : null}
        </span>
      </span>
      <ChevronDown
        className="h-3.5 w-3.5 shrink-0 text-ink-muted"
        aria-hidden="true"
      />
    </Button>
  );

  const pickerBody = (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <div className="shrink-0 border-b border-line p-2">
        <div className="relative flex items-center">
          <Search
            className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-ink-muted"
            aria-hidden="true"
          />
          <Input
            ref={searchRef}
            uiSize="sm"
            type="search"
            aria-label="搜索模型"
            aria-activedescendant={
              activeIndex >= 0
                ? modelOptionDomId(listBaseId, activeIndex)
                : undefined
            }
            data-testid={`${testIdPrefix}-picker-search`}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setHighlightedIndex(0);
            }}
            onCompositionStart={() => {
              composingRef.current = true;
            }}
            onCompositionEnd={() => {
              composingRef.current = false;
            }}
            onKeyDown={handleSearchKeyDown}
            placeholder="搜索模型或厂商…"
            className="pl-8"
          />
        </div>
      </div>

      <div
        ref={listRef}
        className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5"
      >
        {models.length === 0 ? (
          <div className="flex flex-col items-center gap-2.5 px-3 py-5 text-center">
            <p className="text-meta text-ink-muted">当前模型目录为空</p>
            {onRefresh ? (
              <Button
                size="xs"
                variant="secondary"
                disabled={isRefreshing}
                data-testid={`${testIdPrefix}-picker-refresh-btn`}
                onClick={onRefresh}
              >
                <RefreshCw
                  className={cn("h-3.5 w-3.5", isRefreshing && "animate-spin")}
                  aria-hidden="true"
                />
                刷新模型目录
              </Button>
            ) : null}
          </div>
        ) : groups.length === 0 ? (
          <p className="px-2.5 py-4 text-center text-meta text-ink-muted">
            没有匹配的模型
          </p>
        ) : (
          groups.map(([owner, groupModelList]) => {
            const groupLabel = formatProviderDisplayName(owner, OTHER_GROUP);
            return (
              <div key={owner} role="group" aria-label={owner} className="py-1">
                <div className="flex items-center gap-1.5 px-2 py-1 text-caption font-semibold tracking-wide text-ink-muted">
                  <ProviderIcon provider={owner} size="xs" variant="bare" />
                  <span>{groupLabel}</span>
                </div>
                {groupModelList.map((model) => {
                  const selected = model.id === value;
                  const flatIdx = flatIndexByModelId.get(model.id) ?? -1;
                  const highlighted = flatIdx === activeIndex;
                  const friendlyName = formatFriendlyModelName(model.id);
                  const ctxLabel = formatModelTokenLimit(model.contextWindow);
                  const outLabel = formatModelTokenLimit(
                    model.max_output_tokens,
                  );
                  const hints = resolveModelProphetHints(model, {
                    accounts: quotaAccounts,
                    authFiles: adminAuthFiles,
                    routingRules,
                  });

                  return (
                    <button
                      key={model.id}
                      id={
                        flatIdx >= 0
                          ? modelOptionDomId(listBaseId, flatIdx)
                          : undefined
                      }
                      type="button"
                      aria-pressed={selected}
                      data-highlighted={highlighted ? "true" : "false"}
                      disabled={isSelectionDisabled}
                      data-testid={`${testIdPrefix}-option-${model.id}`}
                      onMouseEnter={() => {
                        if (flatIdx >= 0) {
                          setHighlightedIndex(flatIdx);
                        }
                      }}
                      onClick={() => commitModelSelection(model.id)}
                      title={model.id}
                      className={cn(
                        "flex w-full items-center gap-2 rounded-sm px-2.5 py-1.5 text-left text-control transition-colors duration-[var(--dur-instant)] hover:bg-hover focus-visible:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus-ring disabled:opacity-50",
                        highlighted && "bg-hover text-ink",
                        selected ? "font-medium text-ink" : "text-ink-secondary",
                      )}
                    >
                      <ProviderIcon
                        provider={model.owned_by}
                        modelId={model.id}
                        size="xs"
                        variant="bare"
                      />

                      <div className="min-w-0 flex-1">
                        <div className="truncate">
                          {friendlyName}
                          {friendlyName !== model.id ? (
                            <span className="sr-only"> ({model.id})</span>
                          ) : null}
                        </div>
                        {hints.tierLabel || hints.isPoolCooling ? (
                          <div className="mt-0.5 flex flex-wrap items-center gap-1 text-micro">
                            {hints.tierLabel ? (
                              <span
                                data-testid={`${testIdPrefix}-tier-${model.id}`}
                                className={cn(
                                  "rounded-xs px-1 py-0.5 font-medium",
                                  hints.tierKind === "tier0"
                                    ? "bg-ok-bg text-ok-ink"
                                    : "bg-subtle text-ink-muted",
                                )}
                              >
                                {hints.tierLabel}
                              </span>
                            ) : null}
                            {hints.isPoolCooling ? (
                              <span
                                data-testid={`${testIdPrefix}-cooldown-${model.id}`}
                                className="inline-flex items-center gap-0.5 rounded-xs bg-cooldown-bg px-1 py-0.5 font-medium text-cooldown-ink"
                              >
                                <Clock className="h-2.5 w-2.5" aria-hidden="true" />
                                限流中
                              </span>
                            ) : null}
                          </div>
                        ) : null}
                      </div>

                      <span className="flex shrink-0 items-center gap-1.5 metric-num">
                        {ctxLabel ? (
                          <span
                            data-testid={`${testIdPrefix}-ctx-${model.id}`}
                            className="rounded-xs bg-subtle px-1.5 py-0.5 text-caption text-ink-muted"
                          >
                            {ctxLabel}
                          </span>
                        ) : null}
                        {outLabel ? (
                          <span
                            data-testid={`${testIdPrefix}-out-${model.id}`}
                            className="text-caption text-ink-muted"
                          >
                            输出 {outLabel}
                            <span className="sr-only">
                              {" "}
                              ({model.max_output_tokens})
                            </span>
                          </span>
                        ) : null}
                      </span>

                      {selected ? (
                        <Check
                          className="h-3.5 w-3.5 shrink-0 text-accent-strong"
                          aria-hidden="true"
                        />
                      ) : (
                        <span
                          className="h-3.5 w-3.5 shrink-0"
                          aria-hidden="true"
                        />
                      )}
                    </button>
                  );
                })}
              </div>
            );
          })
        )}
      </div>

      {allowArenaLaunch && models.length > 0 ? (
        <div className="shrink-0 border-t border-line bg-surface p-1.5">
          <Button
            size="xs"
            variant="ghost"
            data-testid={`${testIdPrefix}-picker-arena-btn`}
            onClick={handleLaunchArena}
            className="w-full justify-center gap-1.5 text-meta font-medium text-ink-secondary hover:text-ink"
          >
            <Swords className="h-3.5 w-3.5 text-accent-strong" aria-hidden="true" />
            <span>双模型对比</span>
          </Button>
        </div>
      ) : null}
    </div>
  );

  if (isCompact) {
    return (
      <>
        {triggerButton}
        <Sheet open={open} onOpenChange={handleOpenChange}>
          <SheetContent
            side="bottom"
            title="选择模型"
            bodyClassName="flex min-h-0 flex-1 flex-col overflow-hidden p-0"
            data-testid={`${testIdPrefix}-picker-sheet`}
            onOpenAutoFocus={(e) => {
              e.preventDefault();
              searchRef.current?.focus();
            }}
          >
            {pickerBody}
          </SheetContent>
        </Sheet>
      </>
    );
  }

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>{triggerButton}</PopoverTrigger>
      <PopoverContent
        align={align}
        aria-label="选择模型"
        className="flex max-h-[min(28rem,var(--radix-popover-content-available-height,28rem))] w-96 max-w-[calc(100vw-1.5rem)] flex-col overflow-hidden p-0"
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          searchRef.current?.focus();
        }}
      >
        {pickerBody}
      </PopoverContent>
    </Popover>
  );
}

export function ModelPicker() {
  const inferenceState = useChatStore((s) => s.inferenceState);
  const isSelectingModel = useChatStore((s) => s.isSelectingModel);
  const isRefreshingModels = useChatStore((s) => s.isRefreshingModels);
  const [open, setOpen] = useState(false);

  const bound = inferenceState.bound;
  const currentId = inferenceState.modelId;
  const effort = inferenceState.effort || "automatic";

  // `Ctrl+Shift+M` (navigation-store tick): open the picker, or jump to key setup.
  const modelPickerRequestTick = useNavigationStore(
    (s) => s.modelPickerRequestTick,
  );
  const handledTickRef = useRef(modelPickerRequestTick);
  useEffect(() => {
    if (modelPickerRequestTick === handledTickRef.current) {
      return;
    }
    handledTickRef.current = modelPickerRequestTick;
    if (useChatStore.getState().inferenceState.bound) {
      setOpen(true);
    } else {
      focusInferenceSetup();
    }
  }, [modelPickerRequestTick]);

  if (!bound) {
    return (
      <Button
        size="sm"
        variant="ghost"
        data-testid="chat-model-picker-trigger"
        onClick={focusInferenceSetup}
        className="max-w-60 text-warn-ink"
      >
        <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
        选择对话调用密钥
      </Button>
    );
  }

  return (
    <ModelSelector
      value={currentId}
      onValueChange={(modelId) => {
        void useChatStore.getState().selectModel(modelId, effort);
      }}
      models={inferenceState.models}
      optionDisabled={isSelectingModel}
      isRefreshing={isRefreshingModels}
      onRefresh={() => void useChatStore.getState().refreshModels()}
      allowArenaLaunch
      onLaunchArena={(preferredSecond) => {
        useChatStore.getState().setArenaModeEnabled(true, preferredSecond);
      }}
      open={open}
      onOpenChange={setOpen}
    />
  );
}
