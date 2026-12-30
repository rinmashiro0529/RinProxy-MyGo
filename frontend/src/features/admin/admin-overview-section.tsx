import {
  Activity,
  Blocks,
  KeyRound,
  Network,
  ShieldCheck,
  SlidersHorizontal,
  Users,
} from "lucide-react";
import { type ReactNode, useMemo } from "react";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import { useNavigationStore } from "@/stores/navigation-store";
import {
  AdminReadOnlyLockButton,
  describeCapabilityState,
  extractCooldownItems,
  MonoText,
  PROVIDER_POOL_ORDER,
  SectionErrorBanner,
} from "./admin-shared";

const CORE_RUNTIME_SWITCHES = [
  { key: "debug", label: "调试输出" },
  { key: "logging-to-file", label: "写入日志文件" },
  { key: "request-log", label: "请求级日志" },
  { key: "usage-statistics-enabled", label: "用量统计队列" },
  { key: "ws-auth", label: "WebSocket 鉴权" },
  { key: "force-model-prefix", label: "强制模型前缀" },
] as const;

interface CapabilityGroupDef {
  readonly id: string;
  readonly title: string;
  readonly description: string;
  readonly match: (opKey: string) => boolean;
}

const CAPABILITY_GROUPS: readonly CapabilityGroupDef[] = [
  {
    id: "core-l0",
    title: "核心配置与版本",
    description: "连接后默认获取的服务运行配置与版本信息",
    match: (k) => k === "GET /config" || k === "GET /latest-version",
  },
  {
    id: "auth-oauth-l1",
    title: "账号、调用密钥与 OAuth 查询",
    description: "授权文件、可用模型、调用密钥尾号与 OAuth 路由规则查询",
    match: (k) =>
      k.startsWith("GET /auth-files") ||
      k.startsWith("GET /api-key") ||
      k.startsWith("GET /oauth-"),
  },
  {
    id: "provider-pools-l1",
    title: "上游模型渠道读取",
    description: "Claude / OpenAI-Compat / Codex / Gemini / Vertex / xAI / Meta / Interactions",
    match: (k) =>
      k.startsWith("GET /") &&
      (k.endsWith("-api-key") || k === "GET /openai-compatibility"),
  },
  {
    id: "plugins-logs-l1",
    title: "服务端扩展与日志查询",
    description: "已加载扩展、脱敏配置与服务主日志 / 错误日志查询",
    match: (k) =>
      k.startsWith("GET /plugin") ||
      k === "GET /logs" ||
      k.startsWith("GET /request-"),
  },
  {
    id: "mutations-blocked",
    title: "配置写入与安全保护边界",
    description: "敏感修改受只读保护锁与系统确认保护，高风险接口已自动拦截",
    match: () => true,
  },
];

function KpiCard({
  icon,
  title,
  value,
  subtitle,
  onClick,
  testId,
}: {
  icon: ReactNode;
  title: string;
  value: ReactNode;
  subtitle: ReactNode;
  onClick?: () => void;
  testId: string;
}) {
  return (
    <div
      data-testid={testId}
      className="flex flex-col justify-between rounded-md border border-line bg-surface p-4 shadow-raised"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="text-meta font-medium text-ink-secondary">{title}</span>
        <span
          aria-hidden="true"
          className="flex h-7 w-7 items-center justify-center rounded-sm bg-subtle text-ink-muted"
        >
          {icon}
        </span>
      </div>
      <div className="mt-2 truncate text-kpi font-semibold text-ink metric-num">
        {value}
      </div>
      <div className="mt-2 flex flex-wrap items-center justify-between gap-1.5 text-meta text-ink-muted">
        <span className="min-w-0 truncate">{subtitle}</span>
        {onClick ? (
          <button
            type="button"
            onClick={onClick}
            className="shrink-0 rounded-xs px-1.5 py-0.5 text-caption font-medium text-accent-strong transition-colors duration-[var(--dur-instant)] hover:bg-subtle focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
          >
            查看
          </button>
        ) : null}
      </div>
    </div>
  );
}

export function AdminOverviewSection() {
  const snapshot = useAdminStore((s) => s.snapshot);
  const mutating = useAdminStore((s) => s.mutating);
  const updateRuntimeSetting = useAdminStore((s) => s.updateRuntimeSetting);
  const openAdmin = useNavigationStore((s) => s.openAdmin);
  const readOnlyLock = snapshot.readOnlyLock;

  const accountStats = useMemo(() => {
    let active = 0;
    let cooling = 0;
    let disabled = 0;
    let unavailable = 0;
    for (const entry of snapshot.authFiles) {
      if (entry.disabled) {
        disabled += 1;
      } else if (entry.unavailable) {
        unavailable += 1;
      } else if (
        entry.nextRetryAfter ||
        entry.status.toLowerCase() === "cooling" ||
        extractCooldownItems(entry.cooldowns).length > 0
      ) {
        cooling += 1;
      } else {
        active += 1;
      }
    }
    return {
      total: snapshot.authFiles.length,
      active,
      cooling,
      disabled,
      unavailable,
    };
  }, [snapshot.authFiles]);

  const providerStats = useMemo(() => {
    let totalEntries = 0;
    let nonEmptyPools = 0;
    const poolCounts = snapshot.config?.poolCounts ?? {};
    const hasLoadedPools = Object.keys(snapshot.providers).length > 0;

    for (const pool of PROVIDER_POOL_ORDER) {
      const count = hasLoadedPools
        ? (snapshot.providers[pool]?.length ?? poolCounts[pool] ?? 0)
        : (poolCounts[pool] ?? 0);
      totalEntries += count;
      if (count > 0) {
        nonEmptyPools += 1;
      }
    }
    const clientKeys =
      snapshot.apiKeys?.count ?? snapshot.config?.clientKeyCount ?? 0;
    return { totalEntries, nonEmptyPools, clientKeys };
  }, [snapshot.apiKeys, snapshot.config, snapshot.providers]);

  const pluginStats = useMemo(() => {
    const total = snapshot.plugins.length;
    let enabled = 0;
    let quotaCapable = 0;
    for (const p of snapshot.plugins) {
      if (p.effectiveEnabled || p.enabled) enabled += 1;
      if (p.supportsQuota) quotaCapable += 1;
    }
    const updates = snapshot.pluginStore.filter((p) => p.updateAvailable).length;
    return { total, enabled, quotaCapable, updates };
  }, [snapshot.pluginStore, snapshot.plugins]);

  const routingSummary = useMemo(() => {
    const rawStrategy = snapshot.config?.routing?.strategy;
    const strategy =
      typeof rawStrategy === "string" && rawStrategy.trim()
        ? rawStrategy.trim()
        : "默认调度";
    const proxyHost = snapshot.config?.proxyHostMasked?.trim() || "直连（无全局代理）";
    const affinity = snapshot.config?.routing?.["session-affinity"];
    return {
      strategy,
      proxyHost,
      affinityEnabled: affinity === true,
    };
  }, [snapshot.config]);

  const capabilityMatrix = useMemo(() => {
    const entries = Object.entries(snapshot.meta.capabilities).sort(([a], [b]) =>
      a.localeCompare(b),
    );
    const counts = { supported: 0, unsupported: 0, unknown: 0, blocked: 0 };
    for (const [, state] of entries) {
      if (state === "supported") counts.supported += 1;
      else if (state === "unsupported") counts.unsupported += 1;
      else if (state === "blocked") counts.blocked += 1;
      else counts.unknown += 1;
    }

    const assigned = new Set<string>();
    const groups = CAPABILITY_GROUPS.map((group) => {
      const items = entries.filter(([key]) => {
        if (assigned.has(key)) return false;
        if (group.match(key)) {
          assigned.add(key);
          return true;
        }
        return false;
      });
      return { ...group, items };
    }).filter((g) => g.items.length > 0);

    return { total: entries.length, counts, groups };
  }, [snapshot.meta.capabilities]);

  return (
    <div className="space-y-5" data-testid="admin-overview-section">
      <SectionErrorBanner sectionErrors={snapshot.sectionErrors} />

      {/* 4 KPI Summary Cards */}
      <div
        data-testid="admin-overview-kpis"
        className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4"
      >
        <KpiCard
          testId="admin-kpi-accounts"
          title="授权账号池"
          icon={<Users className="h-4 w-4" />}
          value={
            <span>
              {accountStats.active}
              <span className="ml-1 text-body font-normal text-ink-muted">
                / {accountStats.total} 活跃
              </span>
            </span>
          }
          subtitle={`冷却 ${accountStats.cooling} · 禁用 ${accountStats.disabled}${
            accountStats.unavailable > 0 ? ` · 不可用 ${accountStats.unavailable}` : ""
          }`}
          onClick={() => openAdmin("accounts")}
        />

        <KpiCard
          testId="admin-kpi-providers"
          title="模型渠道与调用密钥"
          icon={<KeyRound className="h-4 w-4" />}
          value={
            <span>
              {providerStats.totalEntries}
              <span className="ml-1 text-body font-normal text-ink-muted">
                条渠道
              </span>
            </span>
          }
          subtitle={`启用 ${providerStats.nonEmptyPools}/8 厂商 · 客户端密钥 ${providerStats.clientKeys} 个`}
          onClick={() => openAdmin("providers")}
        />

        <KpiCard
          testId="admin-kpi-plugins"
          title="服务端扩展"
          icon={<Blocks className="h-4 w-4" />}
          value={
            <span>
              {pluginStats.enabled}
              <span className="ml-1 text-body font-normal text-ink-muted">
                / {pluginStats.total} 启用
              </span>
            </span>
          }
          subtitle={`支持额度查询 ${pluginStats.quotaCapable} 个`}
          onClick={() => openAdmin("plugins")}
        />

        <KpiCard
          testId="admin-kpi-routing"
          title="路由策略与全局代理"
          icon={<Network className="h-4 w-4" />}
          value={
            <span className="text-title font-semibold">{routingSummary.strategy}</span>
          }
          subtitle={`代理：${routingSummary.proxyHost}${
            routingSummary.affinityEnabled ? " · 会话亲和" : ""
          }`}
          onClick={() => openAdmin("config")}
        />
      </div>

      {/* Core Runtime Switches Strip */}
      <Card data-testid="admin-runtime-switches">
        <CardHeader className="py-3">
          <div className="flex items-center gap-2">
            <SlidersHorizontal className="h-4 w-4 text-accent-strong" aria-hidden="true" />
            <div>
              <CardTitle className="text-body">核心运行开关</CardTitle>
              <CardDescription>
                {readOnlyLock
                  ? "当前为只读保护状态，点击右侧按钮解锁后即可切换"
                  : "编辑已解锁 · 可直接切换运行开关（开启请求级日志将弹出安全确认）"}
              </CardDescription>
            </div>
          </div>
          <AdminReadOnlyLockButton compact />
        </CardHeader>
        <CardContent className="py-3.5">
          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
            {CORE_RUNTIME_SWITCHES.map(({ key, label }) => {
              const raw = snapshot.config?.settings?.[key];
              const isTrue = raw === true;
              const isFalse = raw === false;
              const switchDisabled =
                readOnlyLock || mutating || snapshot.config === null;
              const control = (
                <Switch
                  aria-label={`切换${label}（${key}）`}
                  data-testid={`admin-overview-toggle-${key}`}
                  checked={isTrue}
                  disabled={switchDisabled}
                  onCheckedChange={(next) => {
                    void updateRuntimeSetting(key, next);
                  }}
                />
              );

              return (
                <div
                  key={key}
                  data-testid={`admin-switch-${key}`}
                  className={cn(
                    "flex items-center justify-between gap-2 rounded-sm border border-line bg-subtle/40 px-3 py-2",
                    readOnlyLock && "opacity-80",
                  )}
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate text-control font-medium text-ink">
                        {label}
                      </span>
                      {key === "request-log" ? (
                        <Badge tone="outline">需确认</Badge>
                      ) : null}
                    </div>
                    <MonoText className="text-caption text-ink-muted">{key}</MonoText>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    {isTrue ? (
                      <Badge tone="ok">开启</Badge>
                    ) : isFalse ? (
                      <Badge tone="neutral">关闭</Badge>
                    ) : (
                      <Badge tone="outline">未声明</Badge>
                    )}
                    {readOnlyLock ? (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <span className="inline-flex">{control}</span>
                        </TooltipTrigger>
                        <TooltipContent>
                          只读保护中，请先点击「解锁编辑」
                        </TooltipContent>
                      </Tooltip>
                    ) : (
                      control
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        </CardContent>
      </Card>

      {/* Version & Capability Matrix */}
      <Card data-testid="admin-capability-matrix">
        <CardHeader className="py-3.5">
          <div className="flex items-start gap-2.5">
            <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0 text-accent-strong" aria-hidden="true" />
            <div>
              <CardTitle className="text-body">服务接口能力检测</CardTitle>
              <CardDescription>
                展示当前服务版本支持的查询接口与安全保护边界
              </CardDescription>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge tone="ok">支持 {capabilityMatrix.counts.supported}</Badge>
            <Badge tone="warn">不支持 {capabilityMatrix.counts.unsupported}</Badge>
            <Badge tone="neutral">未知 {capabilityMatrix.counts.unknown}</Badge>
            <Badge tone="danger">已拦截 {capabilityMatrix.counts.blocked}</Badge>
          </div>
        </CardHeader>
        <CardContent className="space-y-4 py-4">
          {capabilityMatrix.total === 0 ? (
            <div className="flex items-center gap-2 rounded-sm border border-line bg-subtle/40 px-3.5 py-3 text-meta text-ink-secondary">
              <Activity className="h-4 w-4 text-ink-muted" aria-hidden="true" />
              尚未获取服务能力信息，刷新后可自动检测。
            </div>
          ) : (
            capabilityMatrix.groups.map((group) => (
              <div key={group.id} className="space-y-2">
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <h4 className="text-control font-semibold text-ink">
                    {group.title}
                  </h4>
                  <span className="text-caption text-ink-muted">
                    {group.description}
                  </span>
                </div>
                <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                  {group.items.map(([opKey, capState]) => {
                    const badge = describeCapabilityState(capState);
                    return (
                      <div
                        key={opKey}
                        data-testid={`admin-cap-${opKey}`}
                        className="flex items-center justify-between gap-2 rounded-sm border border-line bg-canvas px-3 py-2"
                      >
                        <MonoText
                          className="min-w-0 truncate text-caption text-ink"
                          title={opKey}
                        >
                          {opKey}
                        </MonoText>
                        <Badge tone={badge.tone}>{badge.label}</Badge>
                      </div>
                    );
                  })}
                </div>
              </div>
            ))
          )}
        </CardContent>
      </Card>
    </div>
  );
}
