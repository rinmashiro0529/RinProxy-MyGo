import { Inbox, Network, Shield, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
import type { RuntimeConfigSummary } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Disclosure } from "@/components/ui/disclosure";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Notice } from "@/components/ui/notice";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { useAdminStore } from "@/stores/admin-store";
import {
  AdminKvRow,
  AdminReadOnlyLockButton,
  type DiffPreviewItem,
  formatConfigValue,
  formatPoolLabel,
  MonoText,
  PROVIDER_POOL_ORDER,
  SectionErrorBanner,
  StickyDiffBar,
} from "./admin-shared";

const ROUTING_STRATEGIES = [
  { value: "round-robin", label: "round-robin（轮询调度）" },
  { value: "weighted-round-robin", label: "weighted-round-robin（加权轮询）" },
  { value: "fill-first", label: "fill-first（优先填满）" },
] as const;

const EDITABLE_BOOL_SETTINGS = [
  { key: "debug", label: "调试输出 (debug)", group: "logging" },
  {
    key: "logging-to-file",
    label: "写入日志文件 (logging-to-file)",
    group: "logging",
  },
  {
    key: "request-log",
    label: "请求级日志（开启需安全确认）",
    group: "logging",
  },
  {
    key: "usage-statistics-enabled",
    label: "用量统计队列 (usage-statistics-enabled)",
    group: "logging",
  },
  { key: "ws-auth", label: "WebSocket 鉴权 (ws-auth)", group: "protocol" },
  {
    key: "force-model-prefix",
    label: "强制模型前缀 (force-model-prefix)",
    group: "routing",
  },
] as const;

const EDITABLE_QUOTA_BOOLS = [
  {
    apiKey: "quota-exceeded/switch-project",
    field: "switch-project",
    label: "超额切换项目 (switch-project)",
  },
  {
    apiKey: "quota-exceeded/switch-preview-model",
    field: "switch-preview-model",
    label: "超额切换预览模型 (switch-preview-model)",
  },
] as const;

const EDITABLE_INT_SETTINGS = [
  {
    key: "request-retry",
    label: "请求重试上限 (request-retry)",
    group: "retry",
  },
  {
    key: "max-retry-credentials",
    label: "最大重试凭证数 (max-retry-credentials)",
    group: "retry",
  },
  {
    key: "max-retry-interval",
    label: "最大重试间隔秒数 (max-retry-interval)",
    group: "retry",
  },
  {
    key: "logs-max-total-size-mb",
    label: "日志总容量上限 MB (logs-max-total-size-mb)",
    group: "logging",
  },
  {
    key: "error-logs-max-files",
    label: "错误日志保留份数 (error-logs-max-files)",
    group: "logging",
  },
] as const;

const READONLY_RETRY_COOLING_KEYS = [
  "disable-cooling",
  "save-cooldown-status",
  "transient-error-cooldown-seconds",
  "auth-auto-refresh-workers",
  "credential-concurrency",
  "credential-in-flight",
  "kiro-rate-limit",
] as const;

const READONLY_LOGGING_DEBUG_KEYS = [
  "commercial-mode",
  "redis-usage-queue-retention-seconds",
  "pprof",
] as const;

const READONLY_PROTOCOL_ADVANCED_KEYS = [
  "passthrough-headers",
  "nonstream-keepalive-interval",
  "streaming",
  "tls",
  "discovery",
  "plugins",
  "codex",
  "claude",
  "claude-code",
  "xai",
  "antigravity",
  "antigravity-signature-cache-enabled",
  "antigravity-signature-bypass-strict",
  "disable-claude-cloak-mode",
  "incognito-browser",
  "disable-image-generation",
  "gpt-image-2-base-model",
  "enable-gemini-cli-endpoint",
  "video-result-auth-cache-ttl",
  "kiro-preferred-endpoint",
  "kiro-system-prompt-inject-enable",
  "kiro-truncation-detector-enable",
  "kiro-extract-thinking-tag-enable",
  "kiro-fingerprint",
  "qoder",
] as const;

function parseConfigInt(raw: string): {
  valid: boolean;
  empty: boolean;
  value: number | null;
} {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { valid: true, empty: true, value: null };
  }
  if (!/^\d+$/.test(trimmed)) {
    return { valid: false, empty: false, value: null };
  }
  const n = Number(trimmed);
  if (!Number.isSafeInteger(n)) {
    return { valid: false, empty: false, value: null };
  }
  return { valid: true, empty: false, value: n };
}

function ReadonlySettingsList({
  record,
  keys,
}: {
  record: Readonly<Record<string, unknown>>;
  keys: readonly string[];
}) {
  const presentKeys = keys.filter((k) => k in record);
  if (presentKeys.length === 0) {
    return null;
  }

  return (
    <dl className="divide-y divide-line border-t border-line pt-2">
      {presentKeys.map((key) => {
        const val = record[key];
        const isNestedObj =
          val !== null && typeof val === "object" && !Array.isArray(val);
        if (isNestedObj) {
          const nestedEntries = Object.entries(val as Record<string, unknown>);
          return (
            <div key={key} className="space-y-1.5 py-2.5">
              <dt className="text-control font-semibold text-ink">
                <MonoText className="text-caption">{key}</MonoText>
              </dt>
              {nestedEntries.length === 0 ? (
                <dd className="text-caption text-ink-faint">空配置段</dd>
              ) : (
                <dd className="grid gap-1.5 rounded-sm border border-line bg-subtle/35 p-2.5 sm:grid-cols-2">
                  {nestedEntries.map(([subK, subV]) => (
                    <div
                      key={subK}
                      className="flex items-center justify-between gap-2 text-caption"
                    >
                      <MonoText className="text-ink-secondary">{subK}</MonoText>
                      <span className="font-medium text-ink">
                        {formatConfigValue(subV)}
                      </span>
                    </div>
                  ))}
                </dd>
              )}
            </div>
          );
        }

        return (
          <AdminKvRow
            key={key}
            label={<MonoText className="text-caption">{key}</MonoText>}
          >
            {formatConfigValue(val)}
          </AdminKvRow>
        );
      })}
    </dl>
  );
}

function StructuredConfigEditor({
  config,
  readOnlyLock,
  mutating,
}: {
  config: RuntimeConfigSummary;
  readOnlyLock: boolean;
  mutating: boolean;
}) {
  const batchUpdateRuntimeSettings = useAdminStore(
    (s) => s.batchUpdateRuntimeSettings,
  );
  const updateRuntimeProxyViaNative = useAdminStore(
    (s) => s.updateRuntimeProxyViaNative,
  );
  const clearRuntimeProxy = useAdminStore((s) => s.clearRuntimeProxy);

  const initialStrategy =
    typeof config.routing?.strategy === "string"
      ? config.routing.strategy.trim()
      : "";

  const buildInitialBools = (): Record<string, boolean | null> => {
    const out: Record<string, boolean | null> = {};
    for (const item of EDITABLE_BOOL_SETTINGS) {
      const raw = config.settings?.[item.key];
      out[item.key] = typeof raw === "boolean" ? raw : null;
    }
    for (const qItem of EDITABLE_QUOTA_BOOLS) {
      const raw = config.quotaExceeded?.[qItem.field];
      out[qItem.apiKey] = typeof raw === "boolean" ? raw : null;
    }
    return out;
  };

  const buildInitialInts = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const item of EDITABLE_INT_SETTINGS) {
      const raw = config.settings?.[item.key];
      out[item.key] = typeof raw === "number" ? String(raw) : "";
    }
    return out;
  };

  const [strategyDraft, setStrategyDraft] = useState(initialStrategy);
  const [boolDrafts, setBoolDrafts] =
    useState<Record<string, boolean | null>>(buildInitialBools);
  const [intDrafts, setIntDrafts] =
    useState<Record<string, string>>(buildInitialInts);

  const resetDraft = () => {
    setStrategyDraft(initialStrategy);
    setBoolDrafts(buildInitialBools());
    setIntDrafts(buildInitialInts());
  };

  const extraDynamicKeys = useMemo(() => {
    if (!config.settings) return [];
    const known = new Set<string>([
      ...EDITABLE_BOOL_SETTINGS.map((x) => x.key),
      ...EDITABLE_INT_SETTINGS.map((x) => x.key),
      ...READONLY_RETRY_COOLING_KEYS,
      ...READONLY_LOGGING_DEBUG_KEYS,
      ...READONLY_PROTOCOL_ADVANCED_KEYS,
    ]);
    return Object.keys(config.settings)
      .filter((k) => !known.has(k))
      .sort();
  }, [config.settings]);

  const { updates, diffs, validationError, needsL3 } = useMemo(() => {
    const nextUpdates: Array<{ key: string; value: unknown }> = [];
    const nextDiffs: DiffPreviewItem[] = [];
    let err: string | null = null;

    if (strategyDraft && strategyDraft !== initialStrategy) {
      nextUpdates.push({ key: "routing/strategy", value: strategyDraft });
      nextDiffs.push({
        field: "routing/strategy",
        before: initialStrategy || "默认",
        after: strategyDraft,
      });
    }

    for (const item of EDITABLE_BOOL_SETTINGS) {
      const origRaw = config.settings?.[item.key];
      const orig = typeof origRaw === "boolean" ? origRaw : null;
      const cur = boolDrafts[item.key] ?? null;
      if (cur !== null && cur !== orig) {
        nextUpdates.push({ key: item.key, value: cur });
        nextDiffs.push({
          field: item.key,
          before: orig === null ? "未声明" : orig ? "已开启" : "已关闭",
          after: cur ? "已开启" : "已关闭",
        });
      }
    }

    for (const qItem of EDITABLE_QUOTA_BOOLS) {
      const origRaw = config.quotaExceeded?.[qItem.field];
      const orig = typeof origRaw === "boolean" ? origRaw : null;
      const cur = boolDrafts[qItem.apiKey] ?? null;
      if (cur !== null && cur !== orig) {
        nextUpdates.push({ key: qItem.apiKey, value: cur });
        nextDiffs.push({
          field: qItem.apiKey,
          before: orig === null ? "未声明" : orig ? "已开启" : "已关闭",
          after: cur ? "已开启" : "已关闭",
        });
      }
    }

    for (const intItem of EDITABLE_INT_SETTINGS) {
      const origRaw = config.settings?.[intItem.key];
      const orig = typeof origRaw === "number" ? origRaw : null;
      const parsed = parseConfigInt(intDrafts[intItem.key] ?? "");
      if (!parsed.valid) {
        err = err ?? `${intItem.key} 须为非负整数`;
      } else if (!parsed.empty && parsed.value !== orig) {
        nextUpdates.push({ key: intItem.key, value: parsed.value });
        nextDiffs.push({
          field: intItem.key,
          before: orig !== null ? String(orig) : "默认",
          after: String(parsed.value),
        });
      }
    }

    const requiresL3 = nextUpdates.some(
      (u) => u.key === "request-log" && u.value === true,
    );

    return {
      updates: nextUpdates,
      diffs: nextDiffs,
      validationError: err,
      needsL3: requiresL3,
    };
  }, [
    boolDrafts,
    config.quotaExceeded,
    config.settings,
    initialStrategy,
    intDrafts,
    strategyDraft,
  ]);

  const controlsDisabled = readOnlyLock || mutating;

  const renderBoolRow = (apiKey: string, label: string) => {
    const val = boolDrafts[apiKey];
    return (
      <div
        key={apiKey}
        className="flex items-center justify-between gap-3 py-2 text-control"
      >
        <div className="min-w-0">
          <div className="text-ink">{label}</div>
          <MonoText className="text-caption text-ink-muted">{apiKey}</MonoText>
        </div>
        <Switch
          aria-label={`切换配置项 ${apiKey}`}
          data-testid={`admin-config-switch-${apiKey}`}
          disabled={controlsDisabled}
          checked={val === true}
          onCheckedChange={(next) =>
            setBoolDrafts((prev) => ({ ...prev, [apiKey]: next }))
          }
        />
      </div>
    );
  };

  const renderIntRow = (key: string, label: string) => (
    <div
      key={key}
      className="flex flex-wrap items-center justify-between gap-3 py-2 text-control"
    >
      <div className="min-w-0">
        <div className="text-ink">{label}</div>
        <MonoText className="text-caption text-ink-muted">{key}</MonoText>
      </div>
      <div className="w-32">
        <Input
          uiSize="sm"
          type="number"
          aria-label={`编辑配置数值 ${key}`}
          data-testid={`admin-config-int-${key}`}
          disabled={controlsDisabled}
          placeholder="默认"
          value={intDrafts[key] ?? ""}
          onChange={(e) =>
            setIntDrafts((prev) => ({ ...prev, [key]: e.target.value }))
          }
        />
      </div>
    </div>
  );

  return (
    <div className="space-y-4">
      <div className="grid gap-4 lg:grid-cols-2">
        {/* 1. Routing & Quota Exceeded Fallback */}
        <Card data-testid="admin-config-routing-card">
          <CardHeader className="py-3.5">
            <div>
              <CardTitle className="text-body">路由与配额回退</CardTitle>
              <CardDescription>
                请求调度策略、强制模型前缀与超额自动切换行为
              </CardDescription>
            </div>
            <Badge tone="outline">routing / quota-exceeded</Badge>
          </CardHeader>
          <CardContent className="space-y-2 py-3">
            <div className="flex flex-wrap items-center justify-between gap-3 py-1.5 text-control">
              <div>
                <div className="font-medium text-ink">调度策略</div>
                <MonoText className="text-caption text-ink-muted">
                  routing/strategy
                </MonoText>
              </div>
              <div className="w-60">
                <Select
                  disabled={controlsDisabled}
                  value={strategyDraft || undefined}
                  onValueChange={setStrategyDraft}
                >
                  <SelectTrigger
                    aria-label="路由调度策略 routing/strategy"
                    data-testid="admin-config-routing-strategy-trigger"
                  >
                    <SelectValue placeholder="默认（未显式指定）" />
                  </SelectTrigger>
                  <SelectContent>
                    {ROUTING_STRATEGIES.map((opt) => (
                      <SelectItem key={opt.value} value={opt.value}>
                        {opt.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            <div className="divide-y divide-line border-t border-line">
              {renderBoolRow(
                "force-model-prefix",
                "强制模型前缀 (force-model-prefix)",
              )}
              {EDITABLE_QUOTA_BOOLS.map((q) => renderBoolRow(q.apiKey, q.label))}
            </div>

            <dl className="divide-y divide-line border-t border-line pt-1">
              <AdminKvRow label="会话亲和 (session-affinity)">
                {formatConfigValue(config.routing?.["session-affinity"])}
              </AdminKvRow>
              <AdminKvRow label="亲和 TTL (session-affinity-ttl)">
                {formatConfigValue(config.routing?.["session-affinity-ttl"])}
              </AdminKvRow>
              <AdminKvRow label="子代理亲和 (session-affinity-subagents)">
                {formatConfigValue(
                  config.routing?.["session-affinity-subagents"],
                )}
              </AdminKvRow>
              <AdminKvRow label="Antigravity 积分策略 (antigravity-credits)">
                {formatConfigValue(
                  config.quotaExceeded?.["antigravity-credits"],
                )}
              </AdminKvRow>
            </dl>
          </CardContent>
        </Card>

        {/* 2. Global Proxy & Client Overview */}
        <Card data-testid="admin-config-proxy-card">
          <CardHeader className="py-3.5">
            <div>
              <CardTitle className="text-body">全局代理与渠道概览</CardTitle>
              <CardDescription>
                全局出站代理设置与各厂商渠道配置数量
              </CardDescription>
            </div>
            <Shield className="h-4 w-4 text-ok-ink" aria-hidden="true" />
          </CardHeader>
          <CardContent className="space-y-3 py-3">
            <dl className="divide-y divide-line">
              <AdminKvRow label="全局代理主机 (已隐藏凭据)">
                {config.proxyHostMasked ? (
                  <MonoText className="text-caption">
                    {config.proxyHostMasked}
                  </MonoText>
                ) : (
                  <span className="text-ink-faint">
                    直连（未配置 proxy-url）
                  </span>
                )}
              </AdminKvRow>
              <AdminKvRow label="客户端调用密钥数量">
                {config.clientKeyCount} 把
              </AdminKvRow>
            </dl>

            <div className="flex flex-wrap items-center gap-2 rounded-sm border border-line bg-subtle/35 p-2.5">
              <Button
                variant="secondary"
                size="sm"
                disabled={controlsDisabled}
                data-testid="admin-config-set-proxy-btn"
                onClick={() => void updateRuntimeProxyViaNative()}
              >
                <Network className="h-3.5 w-3.5" aria-hidden="true" />
                设置全局代理地址
              </Button>

              <Button
                variant="danger-outline"
                size="sm"
                disabled={controlsDisabled || !config.proxyHostMasked}
                data-testid="admin-config-clear-proxy-btn"
                onClick={() => void clearRuntimeProxy()}
              >
                <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                清空全局代理
              </Button>
            </div>

            <div className="space-y-1.5 border-t border-line-hairline pt-2.5">
              <div className="text-caption font-medium text-ink-muted">
                各厂商渠道配置数量
              </div>
              <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-4">
                {PROVIDER_POOL_ORDER.map((pool) => {
                  const count = config.poolCounts?.[pool] ?? 0;
                  return (
                    <div
                      key={pool}
                      className="flex items-center justify-between rounded-sm border border-line bg-subtle/40 px-2.5 py-1.5 text-caption metric-num"
                    >
                      <span className="truncate text-ink-secondary">
                        {formatPoolLabel(pool)}
                      </span>
                      <span className="font-semibold text-ink">{count}</span>
                    </div>
                  );
                })}
              </div>
            </div>
          </CardContent>
        </Card>

        {/* 3. Retry & Cooling */}
        <Card data-testid="admin-config-retry-card">
          <CardHeader className="py-3.5">
            <div>
              <CardTitle className="text-body">重试与冷却</CardTitle>
              <CardDescription>
                上游重试上限、最大凭证轮换数与重试间隔
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-2 py-3">
            <div className="divide-y divide-line">
              {EDITABLE_INT_SETTINGS.filter((x) => x.group === "retry").map(
                (item) => renderIntRow(item.key, item.label),
              )}
            </div>
          </CardContent>
        </Card>

        {/* 4. Logging & Debug */}
        <Card data-testid="admin-config-logging-card">
          <CardHeader className="py-3.5">
            <div>
              <CardTitle className="text-body">日志与调试</CardTitle>
              <CardDescription>
                调试输出、文件日志容量上限、请求级日志与用量队列
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-2 py-3">
            <div className="divide-y divide-line">
              {EDITABLE_BOOL_SETTINGS.filter((x) => x.group === "logging").map(
                (item) => renderBoolRow(item.key, item.label),
              )}
              {EDITABLE_INT_SETTINGS.filter((x) => x.group === "logging").map(
                (item) => renderIntRow(item.key, item.label),
              )}
            </div>
          </CardContent>
        </Card>

        {/* 5. Protocol Switch */}
        <Card
          data-testid="admin-config-protocol-card"
          className="lg:col-span-2"
        >
          <CardHeader className="py-3.5">
            <div>
              <CardTitle className="text-body">协议开关</CardTitle>
              <CardDescription>
                WebSocket 鉴权等服务端协议设置
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-2 py-3">
            <div className="divide-y divide-line">
              {EDITABLE_BOOL_SETTINGS.filter((x) => x.group === "protocol").map(
                (item) => renderBoolRow(item.key, item.label),
              )}
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Collapsible Read-Only Low-Level Runtime Parameters */}
      <Disclosure
        title="查看只读运行参数"
        subtitle="服务端底层冷却、调试及协议兼容参数（仅展示，不可在此修改）"
        data-testid="admin-config-readonly-disclosure"
      >
        <div className="space-y-4">
          <div className="space-y-1">
            <h4 className="text-caption font-semibold text-ink">重试与冷却参数</h4>
            <ReadonlySettingsList
              record={config.settings ?? {}}
              keys={READONLY_RETRY_COOLING_KEYS}
            />
          </div>
          <div className="space-y-1">
            <h4 className="text-caption font-semibold text-ink">日志与队列参数</h4>
            <ReadonlySettingsList
              record={config.settings ?? {}}
              keys={READONLY_LOGGING_DEBUG_KEYS}
            />
          </div>
          <div className="space-y-1">
            <h4 className="text-caption font-semibold text-ink">协议与扩展参数</h4>
            <ReadonlySettingsList
              record={config.settings ?? {}}
              keys={[...READONLY_PROTOCOL_ADVANCED_KEYS, ...extraDynamicKeys]}
            />
          </div>
        </div>
      </Disclosure>

      {validationError ? (
        <Notice tone="danger">{validationError}</Notice>
      ) : null}

      <StickyDiffBar
        riskLevel={needsL3 ? "L3" : "L2"}
        diffs={diffs}
        disabled={controlsDisabled || Boolean(validationError)}
        busy={mutating}
        onReset={resetDraft}
        onSubmit={() => {
          void batchUpdateRuntimeSettings(updates);
        }}
        testId="admin-config-diff-bar"
      />
    </div>
  );
}

export function AdminConfigSection() {
  const snapshot = useAdminStore((s) => s.snapshot);
  const mutating = useAdminStore((s) => s.mutating);
  const config = snapshot.config;
  const readOnlyLock = snapshot.readOnlyLock;

  return (
    <div className="space-y-4" data-testid="admin-config-section">
      <div
        role="status"
        data-testid="admin-config-readonly-notice"
        className={
          readOnlyLock
            ? "flex flex-wrap items-center justify-between gap-3 rounded-md border border-line bg-subtle px-4 py-3 text-meta text-ink-secondary"
            : "flex flex-wrap items-center justify-between gap-3 rounded-md border border-warn-line bg-warn-bg px-4 py-3 text-meta text-warn-ink"
        }
      >
        <div className="min-w-0 space-y-0.5">
          <div className="font-semibold text-ink">
            {readOnlyLock ? "当前处于只读保护状态" : "运行设置编辑已解锁"}
          </div>
          <p className="text-caption">
            {readOnlyLock
              ? "如需调整调度策略、重试参数或全局代理，点击右侧「解锁编辑」即可修改。"
              : "修改参数后请在底部核对变更并提交；开启请求级日志或修改全局代理时将弹出安全确认。"}
          </p>
        </div>
        <AdminReadOnlyLockButton />
      </div>

      <SectionErrorBanner
        sectionErrors={snapshot.sectionErrors}
        keys={["config"]}
      />

      {!config ? (
        <div className="rounded-md border border-line bg-surface">
          <EmptyState
            icon={<Inbox className="h-5 w-5" />}
            title="尚未加载运行设置"
            description="点击刷新后即可读取服务端运行配置。"
          />
        </div>
      ) : (
        <StructuredConfigEditor
          key={`${snapshot.epoch}-${snapshot.seq}`}
          config={config}
          readOnlyLock={readOnlyLock}
          mutating={mutating}
        />
      )}
    </div>
  );
}
