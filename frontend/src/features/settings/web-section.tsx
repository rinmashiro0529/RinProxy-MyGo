import {
  Activity,
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  CheckCircle2,
  KeyRound,
  Loader2,
  Minus,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  Trash2,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type {
  WebSearchConfigDTO,
  WebSearchProviderDTO,
  WebSearchTestResultDTO,
} from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import { SegmentedControl } from "@/components/ui/segmented-control";
import { Switch } from "@/components/ui/switch";
import {
  getWebSearchBridgeClient,
  UNCONNECTED_HOST_RUNTIME_LABEL,
} from "@/lib/bridge-client";
import { cn } from "@/lib/utils";
import { toast } from "@/stores/toast-store";
import { SettingRow, SettingsCard, StatusList } from "./settings-ui";

export type WebSearchMode = "quick" | "agent";

const MIN_MAX_ROUNDS = 1;
const MAX_MAX_ROUNDS = 10;
const DEFAULT_MAX_ROUNDS = 6;

const INITIAL_CONFIG: WebSearchConfigDTO = {
  revision: "0",
  mode: "quick",
  maxRounds: DEFAULT_MAX_ROUNDS,
  searchChain: [],
  fetchChain: [],
  configured: false,
};

interface ConfigDraft {
  readonly mode: WebSearchMode;
  readonly maxRounds: number;
  readonly searchChain: readonly string[];
  readonly fetchChain: readonly string[];
}

function clampMaxRounds(raw: number): number {
  if (!Number.isFinite(raw)) {
    return DEFAULT_MAX_ROUNDS;
  }
  return Math.min(MAX_MAX_ROUNDS, Math.max(MIN_MAX_ROUNDS, Math.round(raw)));
}

function normalizeMode(raw: string): WebSearchMode {
  return raw === "agent" ? "agent" : "quick";
}

function dedupeChain(chain: readonly string[] | undefined): string[] {
  if (!Array.isArray(chain)) {
    return [];
  }
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of chain) {
    const id = typeof raw === "string" ? raw.trim() : "";
    if (!id || seen.has(id)) {
      continue;
    }
    seen.add(id);
    out.push(id);
  }
  return out;
}

function normalizeConfigDTO(dto: WebSearchConfigDTO): WebSearchConfigDTO {
  return {
    revision: typeof dto.revision === "string" && dto.revision ? dto.revision : "0",
    mode: normalizeMode(dto.mode),
    maxRounds: clampMaxRounds(dto.maxRounds),
    searchChain: dedupeChain(dto.searchChain),
    fetchChain: dedupeChain(dto.fetchChain),
    configured: Boolean(dto.configured),
  };
}

function draftFromConfig(cfg: WebSearchConfigDTO): ConfigDraft {
  return {
    mode: normalizeMode(cfg.mode),
    maxRounds: clampMaxRounds(cfg.maxRounds),
    searchChain: [...cfg.searchChain],
    fetchChain: [...cfg.fetchChain],
  };
}

function areStringArraysEqual(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) {
    return false;
  }
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) {
      return false;
    }
  }
  return true;
}

export const WEB_SEARCH_TEST_REASON_LABELS: Readonly<Record<string, string>> = {
  notConfigured: "尚未配置密钥，请先录入后再测试",
  keyRejected: "密钥无效或被服务端拒绝，请核对后更新",
  outOfCredits: "搜索额度或账户余额已用尽",
  rateLimited: "请求过于频繁，触发限流，请稍后再试",
  unavailable: "搜索服务暂时不可达，请检查网络或稍后重试",
  blocked: "测试请求被安全策略或内容过滤拦截",
  invalidRequest: "测试请求参数未被服务接受",
  failed: "连通性测试未通过，请稍后重试",
};

function extractErrorText(err: unknown): string {
  if (err instanceof Error) {
    return err.message;
  }
  return typeof err === "string" ? err : "";
}

function isWebSearchConfigConflictError(err: unknown): boolean {
  return extractErrorText(err).includes("webSearchConfigConflict");
}

function describeWebSearchActionError(err: unknown): string {
  const raw = extractErrorText(err);
  if (raw.includes("invalidWebSearchKey")) {
    return "密钥格式无效，请检查内容后重新录入";
  }
  if (raw.includes("invalidWebSearchProvider")) {
    return "不支持的搜索服务标识";
  }
  if (raw.includes("invalidWebSearchConfig")) {
    return "联网搜索配置参数无效，请检查后重试";
  }
  if (raw.includes("webSearchUnavailable")) {
    return "联网搜索服务当前不可用，请检查系统凭据保险箱后重试";
  }
  return "联网搜索操作未完成，请稍后重试";
}

function formatWebSearchElapsed(elapsedMs: number): string {
  const safeMs = Number.isFinite(elapsedMs) ? Math.max(0, elapsedMs) : 0;
  if (safeMs >= 1000) {
    return `${(safeMs / 1000).toFixed(1)} s`;
  }
  return `${Math.round(safeMs)} ms`;
}

export function formatWebSearchCostMicros(costMicros: number): string {
  if (!Number.isFinite(costMicros) || costMicros < 0) {
    return "";
  }
  const fixed = (costMicros / 1_000_000).toFixed(6);
  return `$${fixed.replace(/(\.\d{2,}?)0+$/, "$1")}`;
}

function formatWebSearchTestSummary(result: WebSearchTestResultDTO): {
  readonly ok: boolean;
  readonly tone: "ok" | "warn" | "danger";
  readonly text: string;
} {
  if (result.reason === "completed") {
    const parts = [
      "连接正常",
      `${result.sourceCount} 条结果`,
      formatWebSearchElapsed(result.elapsedMs),
    ];
    if (result.costMicros !== undefined) {
      const costLabel = formatWebSearchCostMicros(result.costMicros);
      if (costLabel) {
        parts.push(costLabel);
      }
    }
    return { ok: true, tone: "ok", text: parts.join(" · ") };
  }

  const label =
    WEB_SEARCH_TEST_REASON_LABELS[result.reason] ??
    WEB_SEARCH_TEST_REASON_LABELS.failed;
  const tone =
    result.reason === "notConfigured" || result.reason === "rateLimited"
      ? "warn"
      : "danger";
  return { ok: false, tone, text: `测试未通过 · ${label}` };
}

function formatCooldownReleaseTime(cooldownUntil: number): string {
  if (!Number.isFinite(cooldownUntil) || cooldownUntil <= 0) {
    return "";
  }
  const date = new Date(cooldownUntil);
  if (Number.isNaN(date.getTime())) {
    return "";
  }
  const now = new Date();
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();
  return sameDay
    ? date.toLocaleTimeString("zh-CN", {
        hour12: false,
        hour: "2-digit",
        minute: "2-digit",
      })
    : date.toLocaleString("zh-CN", {
        hour12: false,
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      });
}

function renderChainProviderReadiness(provider: WebSearchProviderDTO) {
  if (!provider.needsKey) {
    return <Badge tone="ok">无需密钥</Badge>;
  }
  if (provider.status === "configured") {
    return <Badge tone="ok">已配置</Badge>;
  }
  if (provider.status === "cooldown") {
    return <Badge tone="warn">冷却中</Badge>;
  }
  if (provider.status === "vaultUnavailable") {
    return <Badge tone="danger">凭据库不可用</Badge>;
  }
  return <Badge tone="neutral">未配置密钥</Badge>;
}

interface ChainPriorityListProps {
  readonly kind: "search" | "fetch";
  readonly title: string;
  readonly subtitle: string;
  readonly eligibleProviders: readonly WebSearchProviderDTO[];
  readonly activeChain: readonly string[];
  readonly disabled: boolean;
  readonly onToggle: (providerId: string, enabled: boolean) => void;
  readonly onMove: (providerId: string, direction: -1 | 1) => void;
}

function ChainPriorityList({
  kind,
  title,
  subtitle,
  eligibleProviders,
  activeChain,
  disabled,
  onToggle,
  onMove,
}: ChainPriorityListProps) {
  const byId = useMemo(() => {
    const map = new Map<string, WebSearchProviderDTO>();
    for (const p of eligibleProviders) {
      map.set(p.id, p);
    }
    return map;
  }, [eligibleProviders]);

  const orderedRows = useMemo(() => {
    const enabledSet = new Set<string>();
    const rows: {
      readonly provider: WebSearchProviderDTO;
      readonly enabled: boolean;
      readonly activeIndex: number;
    }[] = [];

    activeChain.forEach((id, idx) => {
      const provider = byId.get(id);
      if (provider && !enabledSet.has(id)) {
        enabledSet.add(id);
        rows.push({ provider, enabled: true, activeIndex: idx });
      }
    });

    for (const provider of eligibleProviders) {
      if (!enabledSet.has(provider.id)) {
        rows.push({ provider, enabled: false, activeIndex: -1 });
      }
    }

    return rows;
  }, [activeChain, byId, eligibleProviders]);

  const kindLabel = kind === "search" ? "搜索服务" : "抓取服务";

  return (
    <div data-testid={`websearch-${kind}-chain`} className="space-y-2">
      <div className="space-y-0.5">
        <h3 className="text-control font-medium text-ink">{title}</h3>
        <p className="text-meta text-ink-muted">{subtitle}</p>
      </div>

      {orderedRows.length === 0 ? (
        <div
          data-testid={`websearch-${kind}-chain-empty`}
          className="rounded-sm border border-dashed border-line px-3 py-3 text-center text-meta text-ink-muted"
        >
          暂无具备该能力的服务
        </div>
      ) : (
        <div className="divide-y divide-line rounded-md border border-line bg-sunken/50">
          {orderedRows.map(({ provider, enabled, activeIndex }) => {
            const canMoveUp = enabled && activeIndex > 0 && !disabled;
            const canMoveDown =
              enabled && activeIndex >= 0 && activeIndex < activeChain.length - 1 && !disabled;

            return (
              <div
                key={provider.id}
                data-testid={`websearch-${kind}-chain-row-${provider.id}`}
                data-chain-enabled={enabled ? "true" : "false"}
                className={cn(
                  "flex flex-wrap items-center justify-between gap-2 px-3 py-2.5 transition-colors duration-[var(--dur-fast)]",
                  !enabled && "opacity-70",
                )}
              >
                <div className="flex min-w-0 items-center gap-2.5">
                  <span
                    data-testid={`websearch-${kind}-rank-${provider.id}`}
                    className={cn(
                      "inline-flex h-5 min-w-6 shrink-0 items-center justify-center rounded-xs px-1 text-caption font-semibold metric-num",
                      enabled
                        ? "bg-ink text-canvas"
                        : "bg-subtle text-ink-faint",
                    )}
                  >
                    {enabled ? `#${activeIndex + 1}` : "—"}
                  </span>
                  <span className="truncate font-medium text-ink">{provider.displayName}</span>
                  {renderChainProviderReadiness(provider)}
                </div>

                <div className="flex shrink-0 items-center gap-1.5">
                  <IconButton
                    size="icon-sm"
                    label={`上移${kindLabel} ${provider.displayName}`}
                    disabled={!canMoveUp}
                    data-testid={`websearch-${kind}-up-${provider.id}`}
                    onClick={() => onMove(provider.id, -1)}
                    icon={<ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />}
                  />
                  <IconButton
                    size="icon-sm"
                    label={`下移${kindLabel} ${provider.displayName}`}
                    disabled={!canMoveDown}
                    data-testid={`websearch-${kind}-down-${provider.id}`}
                    onClick={() => onMove(provider.id, 1)}
                    icon={<ArrowDown className="h-3.5 w-3.5" aria-hidden="true" />}
                  />
                  <label className="ml-1 inline-flex items-center gap-1.5 text-meta text-ink-secondary">
                    <Switch
                      aria-label={`启用${kindLabel} ${provider.displayName}`}
                      data-testid={`websearch-${kind}-toggle-${provider.id}`}
                      checked={enabled}
                      disabled={disabled}
                      onCheckedChange={(checked) => onToggle(provider.id, checked)}
                    />
                    <span>{enabled ? "已启用" : "已停用"}</span>
                  </label>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

type ProviderBusyAction = "save" | "test" | "clear";

const MODE_OPTIONS = [
  {
    value: "quick" as const,
    label: <span data-testid="websearch-mode-quick">快速联网</span>,
  },
  {
    value: "agent" as const,
    label: <span data-testid="websearch-mode-agent">智能联网</span>,
  },
] as const;

/**
 * 设置 · 联网搜索 (Stage B2):
 * 1. Mode (`quick` / `agent`) & tool rounds budget (`1–10`)
 * 2. Search fallback chain & page-reading chain ordering with optimistic revision save
 * 3. Immediate OS vault key management & per-provider connectivity probe
 */
export function WebSection() {
  const [hostAvailable, setHostAvailable] = useState<boolean>(() =>
    getWebSearchBridgeClient().isAvailable(),
  );

  const [baseConfig, setBaseConfig] = useState<WebSearchConfigDTO>(INITIAL_CONFIG);
  const [draft, setDraft] = useState<ConfigDraft>(() => draftFromConfig(INITIAL_CONFIG));
  const [isLoadingConfig, setIsLoadingConfig] = useState(true);
  const [isSavingConfig, setIsSavingConfig] = useState(false);
  const [configError, setConfigError] = useState<string | null>(null);
  const [conflictNotice, setConflictNotice] = useState<string | null>(null);

  const [providers, setProviders] = useState<WebSearchProviderDTO[]>([]);
  const [isLoadingList, setIsLoadingList] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busyById, setBusyById] = useState<
    Readonly<Record<string, ProviderBusyAction | undefined>>
  >({});
  const [testResultById, setTestResultById] = useState<
    Readonly<Record<string, WebSearchTestResultDTO | undefined>>
  >({});
  const [rowErrorById, setRowErrorById] = useState<
    Readonly<Record<string, string | undefined>>
  >({});

  const busyRef = useRef<Record<string, boolean>>({});
  const savingConfigRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadConfig = useCallback(async (preserveConflictNotice = false) => {
    const bridge = getWebSearchBridgeClient();
    const available = bridge.isAvailable();
    if (mountedRef.current) {
      setHostAvailable(available);
      setIsLoadingConfig(true);
      setConfigError(null);
      if (!preserveConflictNotice) {
        setConflictNotice(null);
      }
    }
    try {
      const raw = await bridge.getConfig();
      const normalized = normalizeConfigDTO(raw);
      if (mountedRef.current) {
        setBaseConfig(normalized);
        setDraft(draftFromConfig(normalized));
      }
    } catch (err) {
      if (mountedRef.current) {
        setConfigError(describeWebSearchActionError(err));
      }
    } finally {
      if (mountedRef.current) {
        setIsLoadingConfig(false);
      }
    }
  }, []);

  const refreshProviders = useCallback(async () => {
    const bridge = getWebSearchBridgeClient();
    const available = bridge.isAvailable();
    if (mountedRef.current) {
      setHostAvailable(available);
      setIsLoadingList(true);
      setLoadError(null);
    }
    try {
      const next = await bridge.listProviders();
      if (mountedRef.current) {
        setProviders(Array.isArray(next) ? next : []);
      }
    } catch (err) {
      if (mountedRef.current) {
        setLoadError(describeWebSearchActionError(err));
      }
    } finally {
      if (mountedRef.current) {
        setIsLoadingList(false);
      }
    }
  }, []);

  useEffect(() => {
    void loadConfig();
    void refreshProviders();
  }, [loadConfig, refreshProviders]);

  const searchCapableProviders = useMemo(
    () => providers.filter((p) => p.capabilities.includes("search")),
    [providers],
  );
  const fetchCapableProviders = useMemo(
    () => providers.filter((p) => p.capabilities.includes("fetch")),
    [providers],
  );

  const activeSearchChain = useMemo(() => {
    if (providers.length === 0) {
      return [...draft.searchChain];
    }
    const allowed = new Set(searchCapableProviders.map((p) => p.id));
    return draft.searchChain.filter((id) => allowed.has(id));
  }, [draft.searchChain, providers.length, searchCapableProviders]);

  const activeFetchChain = useMemo(() => {
    if (providers.length === 0) {
      return [...draft.fetchChain];
    }
    const allowed = new Set(fetchCapableProviders.map((p) => p.id));
    return draft.fetchChain.filter((id) => allowed.has(id));
  }, [draft.fetchChain, fetchCapableProviders, providers.length]);

  const baseSearchChain = useMemo(() => {
    if (providers.length === 0) {
      return baseConfig.searchChain;
    }
    const allowed = new Set(searchCapableProviders.map((p) => p.id));
    return baseConfig.searchChain.filter((id) => allowed.has(id));
  }, [baseConfig.searchChain, providers.length, searchCapableProviders]);

  const baseFetchChain = useMemo(() => {
    if (providers.length === 0) {
      return baseConfig.fetchChain;
    }
    const allowed = new Set(fetchCapableProviders.map((p) => p.id));
    return baseConfig.fetchChain.filter((id) => allowed.has(id));
  }, [baseConfig.fetchChain, fetchCapableProviders, providers.length]);

  const isConfigDirty =
    draft.mode !== baseConfig.mode ||
    draft.maxRounds !== baseConfig.maxRounds ||
    !areStringArraysEqual(activeSearchChain, baseSearchChain) ||
    !areStringArraysEqual(activeFetchChain, baseFetchChain);

  const updateConfigDraft = (updater: (prev: ConfigDraft) => ConfigDraft) => {
    setConfigError(null);
    setConflictNotice(null);
    setDraft(updater);
  };

  const handleToggleSearchChain = (providerId: string, enabled: boolean) => {
    updateConfigDraft((prev) => {
      const current = activeSearchChain;
      const next = enabled
        ? current.includes(providerId)
          ? current
          : [...current, providerId]
        : current.filter((id) => id !== providerId);
      return { ...prev, searchChain: next };
    });
  };

  const handleMoveSearchChain = (providerId: string, direction: -1 | 1) => {
    updateConfigDraft((prev) => {
      const next = [...activeSearchChain];
      const idx = next.indexOf(providerId);
      const target = idx + direction;
      if (idx < 0 || target < 0 || target >= next.length) {
        return prev;
      }
      const swapped = next[target]!;
      next[target] = next[idx]!;
      next[idx] = swapped;
      return { ...prev, searchChain: next };
    });
  };

  const handleToggleFetchChain = (providerId: string, enabled: boolean) => {
    updateConfigDraft((prev) => {
      const current = activeFetchChain;
      const next = enabled
        ? current.includes(providerId)
          ? current
          : [...current, providerId]
        : current.filter((id) => id !== providerId);
      return { ...prev, fetchChain: next };
    });
  };

  const handleMoveFetchChain = (providerId: string, direction: -1 | 1) => {
    updateConfigDraft((prev) => {
      const next = [...activeFetchChain];
      const idx = next.indexOf(providerId);
      const target = idx + direction;
      if (idx < 0 || target < 0 || target >= next.length) {
        return prev;
      }
      const swapped = next[target]!;
      next[target] = next[idx]!;
      next[idx] = swapped;
      return { ...prev, fetchChain: next };
    });
  };

  const handleResetConfigDraft = () => {
    setConfigError(null);
    setConflictNotice(null);
    setDraft(draftFromConfig(baseConfig));
  };

  const handleSaveConfig = async () => {
    if (!hostAvailable || isLoadingConfig || savingConfigRef.current) {
      return;
    }
    savingConfigRef.current = true;
    setIsSavingConfig(true);
    setConfigError(null);
    setConflictNotice(null);

    try {
      const bridge = getWebSearchBridgeClient();
      const saved = await bridge.saveConfig({
        expectedRevision: baseConfig.revision,
        mode: draft.mode,
        maxRounds: clampMaxRounds(draft.maxRounds),
        searchChain: [...activeSearchChain],
        fetchChain: [...activeFetchChain],
      });
      const normalized = normalizeConfigDTO(saved);
      if (mountedRef.current) {
        setBaseConfig(normalized);
        setDraft(draftFromConfig(normalized));
      }
      toast.success("联网搜索配置已保存");
    } catch (err) {
      if (isWebSearchConfigConflictError(err)) {
        const conflictMsg = "联网搜索配置已在其他位置更新，已为你重新加载最新配置，请确认后再次保存。";
        if (mountedRef.current) {
          setConflictNotice(conflictMsg);
        }
        toast.info("配置已更新，已重新加载最新内容");
        await loadConfig(true);
      } else {
        const msg = describeWebSearchActionError(err);
        if (mountedRef.current) {
          setConfigError(msg);
        }
        toast.error(msg);
      }
    } finally {
      savingConfigRef.current = false;
      if (mountedRef.current) {
        setIsSavingConfig(false);
      }
    }
  };

  const runRowAction = async (
    providerId: string,
    action: ProviderBusyAction,
    fn: () => Promise<void>,
  ) => {
    if (busyRef.current[providerId]) {
      return;
    }
    busyRef.current[providerId] = true;
    setBusyById((prev) => ({ ...prev, [providerId]: action }));
    setRowErrorById((prev) => ({ ...prev, [providerId]: undefined }));
    try {
      await fn();
    } catch (err) {
      const msg = describeWebSearchActionError(err);
      if (mountedRef.current) {
        setRowErrorById((prev) => ({ ...prev, [providerId]: msg }));
      }
      toast.error(msg);
    } finally {
      busyRef.current[providerId] = false;
      if (mountedRef.current) {
        setBusyById((prev) => ({ ...prev, [providerId]: undefined }));
      }
    }
  };

  const handleSaveKey = (provider: WebSearchProviderDTO) =>
    runRowAction(provider.id, "save", async () => {
      const bridge = getWebSearchBridgeClient();
      const res = await bridge.promptKey(provider.id);
      if (res.cancelled || !res.handleId) {
        return;
      }
      const updated = await bridge.saveKey(provider.id, res.handleId);
      if (mountedRef.current) {
        setProviders((prev) =>
          prev.map((item) => (item.id === provider.id ? updated : item)),
        );
        setTestResultById((prev) => ({ ...prev, [provider.id]: undefined }));
      }
      toast.success(`${updated.displayName || provider.displayName} 密钥已保存`);
    });

  const handleTestProvider = (provider: WebSearchProviderDTO) =>
    runRowAction(provider.id, "test", async () => {
      const bridge = getWebSearchBridgeClient();
      const result = await bridge.testProvider(provider.id);
      if (mountedRef.current) {
        setTestResultById((prev) => ({ ...prev, [provider.id]: result }));
      }
    });

  const handleClearKey = (provider: WebSearchProviderDTO) =>
    runRowAction(provider.id, "clear", async () => {
      const bridge = getWebSearchBridgeClient();
      const updated = await bridge.clearKey(provider.id);
      if (mountedRef.current) {
        setProviders((prev) =>
          prev.map((item) => (item.id === provider.id ? updated : item)),
        );
        setTestResultById((prev) => ({ ...prev, [provider.id]: undefined }));
      }
      toast.success(`${updated.displayName || provider.displayName} 密钥已清除`);
    });

  return (
    <div data-testid="settings-web-section" className="space-y-4 text-control">
      {!hostAvailable ? (
        <Notice
          tone="warn"
          data-testid="websearch-host-unavailable"
          title={UNCONNECTED_HOST_RUNTIME_LABEL}
        >
          当前是浏览器预览，联网配置与搜索密钥需要在桌面应用中保存与测试。
        </Notice>
      ) : null}

      <SettingsCard
        data-testid="websearch-mode-card"
        title="联网模式与轮次预算"
        description="独立管理对话开启联网后的执行策略，不与记忆和技能草稿耦合。"
      >
        <div className="divide-y divide-line">
          <SettingRow
            className="pt-0 pb-3"
            label="联网执行模式"
            description={
              <span data-testid="websearch-mode-description">
                {draft.mode === "agent"
                  ? "模型按需多步检索与阅读网页正文；不支持工具的模型自动退回快速联网。"
                  : "发送前单次预搜索，将精选结果摘要注入上下文，适合低延迟常规问答。"}
              </span>
            }
            control={
              <SegmentedControl<WebSearchMode>
                ariaLabel="联网模式"
                layoutId="websearch-mode-pill"
                options={MODE_OPTIONS}
                value={draft.mode}
                onValueChange={(mode) =>
                  updateConfigDraft((prev) => ({ ...prev, mode }))
                }
              />
            }
          />

          <SettingRow
            className="pt-3 pb-0"
            label="工具轮次上限"
            description="单次回复在智能联网下最多执行的检索与阅读轮数（1–10 轮，默认 6 轮）。"
            control={
              <div className="inline-flex items-center gap-1.5">
                <IconButton
                  size="icon-sm"
                  variant="outline"
                  label="减少工具轮次上限"
                  disabled={draft.maxRounds <= MIN_MAX_ROUNDS || isSavingConfig}
                  data-testid="websearch-rounds-dec-btn"
                  onClick={() =>
                    updateConfigDraft((prev) => ({
                      ...prev,
                      maxRounds: clampMaxRounds(prev.maxRounds - 1),
                    }))
                  }
                  icon={<Minus className="h-3.5 w-3.5" aria-hidden="true" />}
                />
                <Input
                  type="number"
                  uiSize="sm"
                  min={MIN_MAX_ROUNDS}
                  max={MAX_MAX_ROUNDS}
                  aria-label="工具轮次上限"
                  data-testid="websearch-rounds-input"
                  disabled={isSavingConfig}
                  value={String(draft.maxRounds)}
                  onChange={(e) => {
                    const parsed = Number.parseInt(e.target.value, 10);
                    if (Number.isFinite(parsed)) {
                      updateConfigDraft((prev) => ({
                        ...prev,
                        maxRounds: clampMaxRounds(parsed),
                      }));
                    }
                  }}
                  className="w-14 text-center metric-num"
                />
                <IconButton
                  size="icon-sm"
                  variant="outline"
                  label="增加工具轮次上限"
                  disabled={draft.maxRounds >= MAX_MAX_ROUNDS || isSavingConfig}
                  data-testid="websearch-rounds-inc-btn"
                  onClick={() =>
                    updateConfigDraft((prev) => ({
                      ...prev,
                      maxRounds: clampMaxRounds(prev.maxRounds + 1),
                    }))
                  }
                  icon={<Plus className="h-3.5 w-3.5" aria-hidden="true" />}
                />
                <span className="text-meta text-ink-muted">轮</span>
              </div>
            }
          />
        </div>
      </SettingsCard>

      <SettingsCard
        data-testid="websearch-chains-card"
        title="搜索链与抓取链顺序"
        description="分别设置网页检索与正文阅读的优先顺序，前序服务不可用时自动向后兜底。"
      >
        {conflictNotice ? (
          <Notice tone="warn" role="alert" data-testid="websearch-config-conflict">
            {conflictNotice}
          </Notice>
        ) : null}

        {configError ? (
          <Notice tone="danger" role="alert" data-testid="websearch-config-error">
            {configError}
          </Notice>
        ) : null}

        <div className="space-y-4">
          <ChainPriorityList
            kind="search"
            title="搜索链（按优先级顺序兜底）"
            subtitle="按顺序调用已启用的搜索服务；前序未配密钥、额度不足或触发限流时自动改用下一家。"
            eligibleProviders={searchCapableProviders}
            activeChain={activeSearchChain}
            disabled={isSavingConfig || isLoadingConfig}
            onToggle={handleToggleSearchChain}
            onMove={handleMoveSearchChain}
          />

          <ChainPriorityList
            kind="fetch"
            title="抓取链（网页阅读优先级）"
            subtitle="智能联网阅读网页正文时的优先级顺序；Core Fetch 无需密钥即可兜底阅读。"
            eligibleProviders={fetchCapableProviders}
            activeChain={activeFetchChain}
            disabled={isSavingConfig || isLoadingConfig}
            onToggle={handleToggleFetchChain}
            onMove={handleMoveFetchChain}
          />
        </div>

        <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line-hairline pt-3">
          {isConfigDirty ? (
            <span
              data-testid="websearch-config-dirty"
              className="mr-auto text-meta text-ink-muted"
            >
              有未保存的配置修改
            </span>
          ) : null}
          <Button
            size="sm"
            variant="ghost"
            disabled={!isConfigDirty || isSavingConfig}
            data-testid="websearch-reset-config-btn"
            onClick={handleResetConfigDraft}
          >
            <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
            还原
          </Button>
          <Button
            size="sm"
            variant="primary"
            disabled={!hostAvailable || isLoadingConfig || isSavingConfig}
            data-testid="websearch-save-config-btn"
            onClick={() => void handleSaveConfig()}
          >
            {isSavingConfig ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <Save className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            保存配置
          </Button>
        </div>
      </SettingsCard>

      <SettingsCard
        data-testid="websearch-providers-card"
        title="搜索服务密钥与连通性"
        description="密钥在系统安全窗口中录入并立即写入本机凭据保险箱，从不经过前端输入框。"
        action={
          <Button
            size="xs"
            variant="outline"
            disabled={isLoadingList}
            data-testid="websearch-refresh-providers-btn"
            onClick={() => void refreshProviders()}
          >
            {isLoadingList ? (
              <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
            ) : (
              <RefreshCw className="h-3 w-3" aria-hidden="true" />
            )}
            刷新状态
          </Button>
        }
      >
        {loadError ? (
          <Notice tone="danger" role="alert" data-testid="websearch-load-error">
            {loadError}
          </Notice>
        ) : null}

        {providers.length === 0 && !isLoadingList && !loadError ? (
          <div
            data-testid="websearch-providers-empty"
            className="rounded-sm border border-dashed border-line px-3 py-3 text-center text-meta text-ink-muted"
          >
            暂无可用搜索服务
          </div>
        ) : null}

        {providers.length > 0 ? (
          <div data-testid="websearch-providers-list">
            <StatusList>
              {providers.map((provider) => {
                const busyAction = busyById[provider.id];
                const isRowBusy = Boolean(busyAction);
                const isConfiguredOrCooldown =
                  provider.status === "configured" || provider.status === "cooldown";
                const canClear =
                  provider.needsKey && hostAvailable && !isRowBusy && isConfiguredOrCooldown;
                const canAct = hostAvailable && !isRowBusy;
                const canTest = provider.capabilities.includes("search");
                const releaseTime =
                  provider.status === "cooldown"
                    ? formatCooldownReleaseTime(provider.cooldownUntil)
                    : "";
                const testResult = testResultById[provider.id];
                const testSummary = testResult
                  ? formatWebSearchTestSummary(testResult)
                  : null;
                const rowError = rowErrorById[provider.id];

                return (
                  <div
                    key={provider.id}
                    data-testid={`websearch-provider-row-${provider.id}`}
                    className="grid grid-cols-1 gap-2 py-3 first:pt-2.5 last:pb-0.5 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center"
                  >
                    <dt className="flex min-w-0 flex-wrap items-center gap-2">
                      <span className="font-medium text-ink">{provider.displayName}</span>

                      {!provider.needsKey ? (
                        <Badge
                          tone="ok"
                          data-testid={`websearch-status-badge-${provider.id}`}
                        >
                          无需密钥 · 就绪
                        </Badge>
                      ) : provider.status === "configured" ? (
                        <>
                          <Badge
                            tone="ok"
                            data-testid={`websearch-status-badge-${provider.id}`}
                          >
                            已配置
                          </Badge>
                          <span
                            data-testid={`websearch-hint-${provider.id}`}
                            className="metric-num text-meta text-ink-muted"
                          >
                            {provider.hint || "••••"}
                          </span>
                        </>
                      ) : provider.status === "cooldown" ? (
                        <>
                          <Badge
                            tone="warn"
                            data-testid={`websearch-status-badge-${provider.id}`}
                          >
                            冷却中
                          </Badge>
                          {provider.hint ? (
                            <span
                              data-testid={`websearch-hint-${provider.id}`}
                              className="metric-num text-meta text-ink-muted"
                            >
                              {provider.hint}
                            </span>
                          ) : null}
                          {releaseTime ? (
                            <span
                              data-testid={`websearch-cooldown-${provider.id}`}
                              className="metric-num text-caption text-warn-ink"
                            >
                              预计 {releaseTime} 解除
                            </span>
                          ) : null}
                        </>
                      ) : provider.status === "vaultUnavailable" ? (
                        <>
                          <Badge
                            tone="danger"
                            data-testid={`websearch-status-badge-${provider.id}`}
                          >
                            凭据库不可用
                          </Badge>
                          <span
                            data-testid={`websearch-vault-warning-${provider.id}`}
                            className="inline-flex items-center gap-1 text-caption text-danger-ink"
                          >
                            <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
                            系统凭据保险箱当前无法访问
                          </span>
                        </>
                      ) : (
                        <Badge
                          tone="neutral"
                          data-testid={`websearch-status-badge-${provider.id}`}
                        >
                          未配置
                        </Badge>
                      )}

                      {provider.supportsRecency ? (
                        <span className="text-caption text-ink-faint">支持时间范围</span>
                      ) : null}
                    </dt>

                    <dd className="flex shrink-0 flex-wrap items-center gap-1.5">
                      {provider.needsKey ? (
                        <Button
                          size="xs"
                          variant="outline"
                          disabled={!canAct}
                          data-testid={`websearch-key-btn-${provider.id}`}
                          onClick={() => void handleSaveKey(provider)}
                        >
                          {busyAction === "save" ? (
                            <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                          ) : (
                            <KeyRound className="h-3 w-3" aria-hidden="true" />
                          )}
                          {isConfiguredOrCooldown ? "更新密钥" : "录入密钥"}
                        </Button>
                      ) : null}

                      {canTest ? (
                        <Button
                          size="xs"
                          variant="outline"
                          disabled={!canAct}
                          data-testid={`websearch-test-btn-${provider.id}`}
                          onClick={() => void handleTestProvider(provider)}
                        >
                          {busyAction === "test" ? (
                            <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                          ) : (
                            <Activity className="h-3 w-3" aria-hidden="true" />
                          )}
                          测试
                        </Button>
                      ) : !provider.needsKey ? (
                        <span className="text-caption text-ink-muted">内置网页阅读</span>
                      ) : null}

                      {provider.needsKey ? (
                        <Button
                          size="xs"
                          variant="ghost"
                          disabled={!canClear}
                          data-testid={`websearch-clear-btn-${provider.id}`}
                          className="enabled:hover:bg-danger-bg enabled:hover:text-danger-ink"
                          onClick={() => void handleClearKey(provider)}
                        >
                          {busyAction === "clear" ? (
                            <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                          ) : (
                            <Trash2 className="h-3 w-3" aria-hidden="true" />
                          )}
                          清除
                        </Button>
                      ) : null}
                    </dd>

                    {testSummary ? (
                      <dd
                        data-testid={`websearch-test-result-${provider.id}`}
                        className={cn(
                          "flex items-center gap-1.5 rounded-xs border px-2.5 py-1.5 text-meta metric-num sm:col-span-2",
                          testSummary.tone === "ok"
                            ? "border-ok-line bg-ok-bg text-ok-ink"
                            : testSummary.tone === "warn"
                              ? "border-warn-line bg-warn-bg text-warn-ink"
                              : "border-danger-line bg-danger-bg text-danger-ink",
                        )}
                      >
                        {testSummary.ok ? (
                          <CheckCircle2 className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                        ) : (
                          <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                        )}
                        <span>{testSummary.text}</span>
                      </dd>
                    ) : null}

                    {rowError ? (
                      <dd
                        role="alert"
                        data-testid={`websearch-row-error-${provider.id}`}
                        className="text-caption text-danger-ink sm:col-span-2"
                      >
                        {rowError}
                      </dd>
                    ) : null}
                  </div>
                );
              })}
            </StatusList>
          </div>
        ) : null}
      </SettingsCard>
    </div>
  );
}
