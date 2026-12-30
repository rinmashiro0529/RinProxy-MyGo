import {
  Blocks,
  ChevronDown,
  ChevronRight,
  Clock,
  Flame,
  KeyRound,
  Link2,
  Lock,
  LockOpen,
  Plug,
  Plus,
  Radio,
  RefreshCw,
  Server,
  ShieldCheck,
  ShieldOff,
  SlidersHorizontal,
  Terminal,
  Trash2,
} from "lucide-react";
import {
  type ComponentType,
  type ReactNode,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type {
  GatewayStatusDTO,
  MCPLeaseDTO,
  MCPServerDTO,
  VirtualKeyDTO,
  WebSearchConfigDTO,
  WebSearchProviderDTO,
} from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CollapseGrid } from "@/components/ui/collapse-grid";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { AdminConfigSection } from "@/features/admin/admin-config-section";
import { AdminPluginsSection } from "@/features/admin/admin-plugins-section";
import { AdminProvidersSection } from "@/features/admin/admin-providers-section";
import { useAdminSectionAutoload } from "@/features/admin/use-admin-section-autoload";
import { QuietStatusIndicator } from "@/features/inspector";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import { useFleetStore } from "@/stores/fleet-store";
import { describeMCPError, useMCPStore } from "@/stores/mcp-store";
import {
  type ServerManageSubView,
  useNavigationStore,
} from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import {
  type FleetTopologyNodeView,
  resolveGatewayHealth,
} from "./nexus-types";

const ConfigSectionCompat = AdminConfigSection as ComponentType<{
  readonly isVisible?: boolean;
}>;

const SERVER_SUBVIEW_OPTIONS: readonly SegmentedOption<ServerManageSubView>[] =
  [
    { value: "overview", label: "连接与概览" },
    { value: "providers", label: "模型渠道" },
    { value: "client-keys", label: "客户端密钥" },
    { value: "config", label: "运行设置" },
  ];

const OVERVIEW_CORE_SWITCHES = [
  { key: "debug", label: "调试日志" },
  { key: "logging-to-file", label: "日志文件写入" },
  { key: "request-log", label: "请求明细记录" },
  { key: "usage-statistics-enabled", label: "用量统计" },
  { key: "ws-auth", label: "WebSocket 鉴权" },
  { key: "force-model-prefix", label: "强制模型前缀" },
] as const;

function formatBuildTimeDisplay(raw: string | null | undefined): string {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) {
    return "未提供";
  }
  const parsedMs = Date.parse(trimmed);
  if (Number.isFinite(parsedMs) && /\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/i.test(trimmed)) {
    const dt = new Date(parsedMs);
    const pad = (n: number) => String(n).padStart(2, "0");
    return `${dt.getFullYear()}-${pad(dt.getMonth() + 1)}-${pad(dt.getDate())} ${pad(dt.getHours())}:${pad(dt.getMinutes())}`;
  }
  return trimmed.replace(/(\d{4}-\d{2}-\d{2})[Tt](\d{2}:\d{2})(?::\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})?)?/, "$1 $2");
}

export interface NodesSystemCabinProps {
  readonly isActive?: boolean;
  readonly gatewayStatus?: GatewayStatusDTO | null;
  readonly nodes?: readonly FleetTopologyNodeView[];
  readonly webSearchConfig?: WebSearchConfigDTO | null;
  readonly webSearchProviders?: readonly WebSearchProviderDTO[];
  /** Override AdminConfigSection for lightweight tests. */
  readonly configSlot?: ReactNode;
  /** Override AdminPluginsSection for lightweight tests. */
  readonly pluginsSlot?: ReactNode;
  readonly onUnlockRemoteNode?: (nodeId: string) => void;
}

/**
 * Console Page ④ — `服务管理`
 * Single-level 4-subview surface (`连接与概览` | `模型渠道` | `客户端密钥` | `运行设置`)
 * with an always-visible inline edit-protection toggle pill.
 */
export function NodesSystemCabin({
  isActive = true,
  gatewayStatus,
  nodes = [],
  configSlot,
  pluginsSlot,
}: NodesSystemCabinProps) {
  const subView = useNavigationStore((s) => s.serverSubView);
  const openServerManage = useNavigationStore((s) => s.openServerManage);
  const adminSection = useNavigationStore((s) => s.adminSection);

  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);

  const fleetInitialized = useFleetStore((s) => s.initialized);
  const storeGatewayStatus = useFleetStore((s) => s.gatewayStatus);
  const gatewayHostAvailable = useFleetStore((s) => s.gatewayHostAvailable);
  const isTogglingFlightRecorder = useFleetStore(
    (s) => s.isTogglingFlightRecorder,
  );
  const isShreddingFlightRecorder = useFleetStore(
    (s) => s.isShreddingFlightRecorder,
  );

  const adminHostAvailable = useAdminStore((s) => s.adminHostAvailable);
  const adminSnapshot = useAdminStore((s) => s.snapshot);
  const readOnlyLock = adminSnapshot.readOnlyLock;
  const isTogglingLock = useAdminStore((s) => s.isTogglingLock);
  const adminMutating = useAdminStore((s) => s.mutating);
  const setReadOnlyLock = useAdminStore((s) => s.setReadOnlyLock);

  const [pluginsExpanded, setPluginsExpanded] = useState(
    () => adminSection === "plugins",
  );
  const [recorderDetailsOpen, setRecorderDetailsOpen] = useState(false);
  const [shredDialogOpen, setShredDialogOpen] = useState(false);

  useEffect(() => {
    if (adminSection === "plugins") {
      setPluginsExpanded(true);
    }
  }, [adminSection]);

  const overviewAutoload = useAdminSectionAutoload(
    "overview",
    Boolean(isActive && subView === "overview"),
  );
  useAdminSectionAutoload(
    "providers",
    Boolean(
      isActive && (subView === "providers" || subView === "client-keys"),
    ),
  );
  const configAutoload = useAdminSectionAutoload(
    "config",
    Boolean(isActive && subView === "config"),
  );
  const pluginsAutoload = useAdminSectionAutoload(
    "plugins",
    Boolean(isActive && subView === "config" && pluginsExpanded),
  );

  const effectiveGatewayStatus =
    gatewayStatus === undefined
      ? fleetInitialized
        ? storeGatewayStatus
        : null
      : gatewayStatus === storeGatewayStatus && !fleetInitialized
        ? null
        : gatewayStatus;

  const gatewayHealth = resolveGatewayHealth(effectiveGatewayStatus);
  const flightRecorder = effectiveGatewayStatus?.flightRecorder ?? null;

  // Authoritatively prefer live gatewayStatus.listenAddr over static node.baseUrl
  const localNode = useMemo(
    () =>
      nodes.find(
        (item) => item.node.kind === "local" || item.node.nodeId === "local",
      ) ?? null,
    [nodes],
  );
  const liveListenAddr = (effectiveGatewayStatus?.listenAddr ?? "").trim();
  const fallbackLocalUrl = (localNode?.node.baseUrl ?? "").trim();
  const localProxyAddr =
    liveListenAddr || fallbackLocalUrl || "端口检测中";

  const providerChannelCount = useMemo(
    () =>
      Object.values(adminSnapshot.providers).reduce(
        (sum, entries) => sum + entries.length,
        0,
      ),
    [adminSnapshot.providers],
  );
  const clientKeyCount =
    adminSnapshot.apiKeys?.count ??
    adminSnapshot.config?.clientKeyCount ??
    0;

  const cpaConnectionStatus = useMemo(() => {
    if (connectionSnapshot.state === "connected") {
      return { status: "healthy" as const, label: "已连接" };
    }
    if (connectionSnapshot.state === "connecting") {
      return { status: "pending" as const, label: "连接中…" };
    }
    if (connectionSnapshot.lastError) {
      return { status: "degraded" as const, label: "连接异常" };
    }
    return { status: "pending" as const, label: "未连接" };
  }, [connectionSnapshot.lastError, connectionSnapshot.state]);

  const cpaServerAddress =
    connectionSnapshot.serverAddress.trim() ||
    connectionSnapshot.candidateAddress.trim();

  const handleToggleFlightRecorder = async (nextEnabled: boolean) => {
    const res = await useFleetStore
      .getState()
      .setFlightRecorderEnabled(nextEnabled);
    if (!res) {
      const msg =
        useFleetStore.getState().actionError ?? "切换本地请求录制失败";
      useToastStore.getState().push("error", msg);
    }
  };

  const handleConfirmShred = async () => {
    const res = await useFleetStore.getState().shredFlightRecorder();
    setShredDialogOpen(false);
    if (res) {
      useToastStore
        .getState()
        .push("success", "已清空本地录制记录并重新生成加密密钥");
    } else {
      const msg =
        useFleetStore.getState().actionError ?? "清空本地录制记录失败";
      useToastStore.getState().push("error", msg);
    }
  };

  return (
    <div data-testid="nexus-cabin-nodes" className="space-y-5">
      {/* Page Header: Title + 4-Segment Subview Switcher + Inline Edit Lock Capsule */}
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line pb-3">
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex items-center gap-2">
            <Server
              className="h-4 w-4 text-ink-secondary"
              aria-hidden="true"
            />
            <h2 className="text-section font-semibold text-ink">服务管理</h2>
          </div>

          <SegmentedControl
            ariaLabel="服务管理视图切换"
            layoutId="server-manage-subview-pill"
            options={SERVER_SUBVIEW_OPTIONS}
            value={subView}
            onValueChange={(next) => openServerManage(next)}
          />
        </div>

        <button
          type="button"
          disabled={!adminHostAvailable || isTogglingLock || adminMutating}
          data-testid="admin-readonly-lock-btn"
          aria-pressed={readOnlyLock}
          onClick={() => void setReadOnlyLock(!readOnlyLock)}
          title={
            readOnlyLock
              ? "只读保护中 · 解锁编辑"
              : "编辑已解锁 · 锁定保护"
          }
          className={cn(
            "inline-flex h-7 select-none items-center gap-1.5 rounded-full border px-3 text-meta font-medium transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:opacity-60",
            readOnlyLock
              ? "border-neutral-line bg-neutral-bg text-neutral-ink hover:bg-hover/70"
              : "border-warn-line bg-warn-bg text-warn-ink shadow-raised hover:opacity-90",
          )}
        >
          {readOnlyLock ? (
            <Lock className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          ) : (
            <LockOpen className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          )}
          <span>
            {readOnlyLock
              ? "只读保护中 · 解锁编辑"
              : "编辑已解锁 · 锁定保护"}
          </span>
        </button>
      </div>

      {subView === "overview" ? (
        <div className="space-y-4">
          {/* CPA Service Connection & Local Proxy Status Cards */}
          <section
            aria-label="服务连接与本机代理状态"
            data-testid="nodes-topology-grid"
            className="grid gap-3 md:grid-cols-2"
          >
            <article
              data-testid="nodes-cpa-connection-card"
              className="flex flex-col justify-between gap-3 rounded-md border border-line bg-surface p-4 shadow-raised"
            >
              <div className="space-y-2">
                <div className="flex items-start justify-between gap-2">
                  <div className="space-y-0.5">
                    <h3 className="text-ui font-semibold text-ink">
                      CPA 服务连接
                    </h3>
                    <p className="text-micro text-ink-muted">
                      管理模型渠道、授权账号与运行设置的目标服务端
                    </p>
                  </div>
                  <QuietStatusIndicator
                    status={cpaConnectionStatus.status}
                    label={cpaConnectionStatus.label}
                  />
                </div>

                <div className="rounded-sm bg-well px-3 py-2 font-mono text-meta text-ink">
                  {cpaServerAddress ? (
                    <span data-privacy-mask="true">{cpaServerAddress}</span>
                  ) : (
                    <span className="font-sans text-ink-muted">
                      尚未连接 CPA 服务
                    </span>
                  )}
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2.5">
                <span className="text-micro text-ink-muted">
                  {connectionSnapshot.isRememberedInVault
                    ? "系统凭据库已记住连接密钥"
                    : "连接密钥仅保存在本地安全凭据库"}
                </span>
                <Button
                  size="sm"
                  variant={
                    connectionSnapshot.state === "connected"
                      ? "secondary"
                      : "primary"
                  }
                  data-testid="nodes-open-connection-sheet-btn"
                  onClick={() =>
                    useNavigationStore.getState().setConnectionSheetOpen(true)
                  }
                >
                  <Link2 className="h-3.5 w-3.5" aria-hidden="true" />
                  连接 / 切换服务
                </Button>
              </div>
            </article>

            <article
              data-testid="node-card-local"
              className="flex flex-col justify-between gap-3 rounded-md border border-line bg-surface p-4 shadow-raised"
            >
              <div className="space-y-2">
                <div className="flex items-start justify-between gap-2">
                  <div className="space-y-0.5">
                    <h3 className="text-ui font-semibold text-ink">
                      本机代理服务
                    </h3>
                    <p className="text-micro text-ink-muted">
                      供本机开发工具统一接入的本地转发入口
                    </p>
                  </div>
                  <QuietStatusIndicator
                    status={gatewayHealth.status}
                    label={gatewayHealth.label}
                  />
                </div>

                <div className="rounded-sm bg-well px-3 py-2 font-mono text-meta text-ink">
                  <span data-privacy-mask="true">{localProxyAddr}</span>
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2.5">
                <span className="text-micro text-ink-muted metric-num">
                  可用模型：{effectiveGatewayStatus?.modelsCount ?? 0} 个
                </span>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() =>
                    useNavigationStore.getState().openLocalProxy("quickstart")
                  }
                >
                  前往本机代理
                </Button>
              </div>
            </article>
          </section>

          {/* Server Version & Core Capabilities Summary Card */}
          <section
            aria-label="服务端版本与核心能力概览"
            data-testid="nodes-server-overview-card"
            className="rounded-md border border-line bg-surface p-4 shadow-raised space-y-3.5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-3">
              <div className="flex items-center gap-2">
                <SlidersHorizontal
                  className="h-4 w-4 text-ink-secondary"
                  aria-hidden="true"
                />
                <h3 className="text-ui font-semibold text-ink">
                  服务端版本与功能概览
                </h3>
                {adminSnapshot.meta.latestVersion &&
                adminSnapshot.meta.version &&
                adminSnapshot.meta.latestVersion !==
                  adminSnapshot.meta.version ? (
                  <Badge tone="warn">
                    可更新至 {adminSnapshot.meta.latestVersion}
                  </Badge>
                ) : null}
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                <Button
                  size="xs"
                  variant="ghost"
                  disabled={
                    !overviewAutoload.isConnected ||
                    overviewAutoload.isRefreshing ||
                    overviewAutoload.mutating
                  }
                  data-testid="nodes-overview-refresh-btn"
                  onClick={overviewAutoload.refresh}
                >
                  <RefreshCw
                    className={cn(
                      "h-3 w-3",
                      overviewAutoload.isRefreshing && "animate-spin",
                    )}
                    aria-hidden="true"
                  />
                  刷新状态
                </Button>
                <Button
                  size="xs"
                  variant="outline"
                  onClick={() => openServerManage("config")}
                >
                  修改运行设置
                </Button>
              </div>
            </div>

            <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
              <div className="rounded-sm bg-subtle px-3 py-2 space-y-0.5">
                <div className="text-micro text-ink-muted">服务版本</div>
                <div className="font-mono text-ui font-semibold text-ink">
                  {adminSnapshot.meta.version || "未获取"}
                </div>
              </div>
              <div className="rounded-sm bg-subtle px-3 py-2 space-y-0.5">
                <div className="text-micro text-ink-muted">构建时间</div>
                <div className="font-mono text-meta font-medium text-ink">
                  {formatBuildTimeDisplay(adminSnapshot.meta.buildDate)}
                </div>
              </div>
              <div className="rounded-sm bg-subtle px-3 py-2 space-y-0.5">
                <div className="text-micro text-ink-muted">已配置模型渠道</div>
                <div className="text-ui font-semibold text-ink metric-num">
                  {providerChannelCount} 个
                </div>
              </div>
              <div className="rounded-sm bg-subtle px-3 py-2 space-y-0.5">
                <div className="text-micro text-ink-muted">客户端调用密钥</div>
                <div className="text-ui font-semibold text-ink metric-num">
                  {clientKeyCount} 个
                </div>
              </div>
            </div>

            <div className="space-y-1.5">
              <div className="text-micro font-medium text-ink-secondary">
                核心功能开关状态
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {OVERVIEW_CORE_SWITCHES.map((item) => {
                  const rawVal = adminSnapshot.config?.settings?.[item.key];
                  const isKnownBool = typeof rawVal === "boolean";
                  return (
                    <Badge
                      key={item.key}
                      tone={
                        !isKnownBool ? "outline" : rawVal ? "ok" : "neutral"
                      }
                    >
                      {item.label}：
                      {!isKnownBool ? "未同步" : rawVal ? "已开启" : "已关闭"}
                    </Badge>
                  );
                })}
              </div>
            </div>
          </section>

          {/* Local Request Recording Card */}
          <section
            aria-label="本地请求录制"
            data-testid="nodes-flight-recorder-section"
            className="rounded-md border border-line bg-surface p-4 shadow-raised space-y-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <Radio
                    className="h-4 w-4 text-ink-secondary"
                    aria-hidden="true"
                  />
                  <h3 className="text-ui font-semibold text-ink">
                    本地请求录制
                  </h3>
                  <Badge
                    tone={
                      !flightRecorder
                        ? "neutral"
                        : flightRecorder.shredding
                          ? "danger"
                          : flightRecorder.enabled
                            ? "active"
                            : "neutral"
                    }
                  >
                    {!flightRecorder
                      ? "状态同步中"
                      : flightRecorder.shredding
                        ? "正在清空…"
                        : flightRecorder.enabled
                          ? "录制已开启"
                          : "录制已关闭"}
                  </Badge>
                </div>
                <p className="text-meta text-ink-secondary">
                  开启后将在本机加密保存经由本机代理转发的请求与响应报文，方便排查报错或重放对话；关闭后不再记录新请求。
                </p>
              </div>

              <div className="flex flex-wrap items-center gap-3">
                <label className="inline-flex select-none items-center gap-2 text-meta text-ink-secondary">
                  <span>启用录制</span>
                  <Switch
                    aria-label="切换本地请求录制"
                    data-testid="nodes-flight-recorder-switch"
                    checked={Boolean(flightRecorder?.enabled)}
                    disabled={
                      !gatewayHostAvailable ||
                      isTogglingFlightRecorder ||
                      isShreddingFlightRecorder
                    }
                    onCheckedChange={(checked) =>
                      void handleToggleFlightRecorder(checked)
                    }
                  />
                </label>

                <Button
                  size="xs"
                  variant="danger-outline"
                  disabled={!gatewayHostAvailable || isShreddingFlightRecorder}
                  data-testid="nodes-shred-flight-recorder-btn"
                  onClick={() => setShredDialogOpen(true)}
                >
                  <Flame className="h-3 w-3" aria-hidden="true" />
                  清空录制记录…
                </Button>
              </div>
            </div>

            <div className="border-t border-line pt-2.5">
              <button
                type="button"
                aria-expanded={recorderDetailsOpen}
                onClick={() => setRecorderDetailsOpen((v) => !v)}
                className="inline-flex items-center gap-1 rounded-xs py-0.5 text-micro font-medium text-ink-secondary transition-colors duration-[var(--dur-instant)] hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                {recorderDetailsOpen ? (
                  <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
                ) : (
                  <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
                )}
                <span>录制存储详情</span>
              </button>

              <CollapseGrid open={recorderDetailsOpen}>
                <div className="mt-2 flex flex-wrap items-center gap-x-5 gap-y-1 rounded-sm bg-well px-3 py-2 text-micro text-ink-secondary metric-num">
                  <span>
                    已保存条数：{flightRecorder ? flightRecorder.persisted : "—"} 条
                  </span>
                  <span>
                    待写入队列：{flightRecorder ? flightRecorder.enqueued : "—"} 条
                  </span>
                  <span>
                    繁忙跳过：{flightRecorder ? flightRecorder.droppedQueueFull : "—"} 条
                  </span>
                  <span>
                    加密密钥版本：第 {flightRecorder ? flightRecorder.dekGeneration : "—"} 版
                  </span>
                </div>
              </CollapseGrid>
            </div>
          </section>
        </div>
      ) : subView === "providers" ? (
        <section aria-label="模型渠道" data-testid="nodes-providers-subview">
          <AdminProvidersSection
            isVisible={Boolean(isActive && subView === "providers")}
            {...({ viewMode: "channels" } as Record<string, unknown>)}
          />
        </section>
      ) : subView === "client-keys" ? (
        <section aria-label="客户端密钥" data-testid="nodes-client-keys-subview">
          <AdminProvidersSection
            isVisible={Boolean(isActive && subView === "client-keys")}
            {...({ viewMode: "client-keys" } as Record<string, unknown>)}
          />
        </section>
      ) : (
        <div className="space-y-4" data-testid="nodes-config-subview">
          <section
            aria-label="运行设置"
            data-testid="nodes-config-section"
            className="space-y-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <SlidersHorizontal
                  className="h-4 w-4 text-ink-secondary"
                  aria-hidden="true"
                />
                <h3 className="text-ui font-semibold text-ink">
                  服务端运行设置
                </h3>
                <Badge tone={readOnlyLock ? "neutral" : "warn"}>
                  {readOnlyLock ? "只读保护" : "可编辑"}
                </Badge>
              </div>
              <Button
                size="xs"
                variant="ghost"
                disabled={
                  !configAutoload.isConnected ||
                  configAutoload.isRefreshing ||
                  configAutoload.mutating
                }
                data-testid="nodes-config-refresh-btn"
                onClick={configAutoload.refresh}
              >
                <RefreshCw
                  className={cn(
                    "h-3 w-3",
                    configAutoload.isRefreshing && "animate-spin",
                  )}
                  aria-hidden="true"
                />
                刷新设置
              </Button>
            </div>

            {configSlot ?? (
              <ConfigSectionCompat
                isVisible={Boolean(isActive && subView === "config")}
              />
            )}
          </section>

          {/* Collapsible Loaded Server Extensions Section */}
          <section
            aria-label="已加载的服务端扩展"
            className="rounded-md border border-line bg-surface p-4 shadow-raised"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Blocks
                  className="h-4 w-4 text-ink-secondary"
                  aria-hidden="true"
                />
                <h3 className="text-ui font-semibold text-ink">
                  已加载的服务端扩展
                </h3>
                <Badge tone="neutral">
                  {adminSnapshot.plugins.length} 项
                </Badge>
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                {pluginsExpanded ? (
                  <Button
                    size="xs"
                    variant="ghost"
                    disabled={
                      !pluginsAutoload.isConnected ||
                      pluginsAutoload.isRefreshing ||
                      pluginsAutoload.mutating
                    }
                    data-testid="nodes-plugins-refresh-btn"
                    onClick={pluginsAutoload.refresh}
                  >
                    <RefreshCw
                      className={cn(
                        "h-3 w-3",
                        pluginsAutoload.isRefreshing && "animate-spin",
                      )}
                      aria-hidden="true"
                    />
                    刷新扩展
                  </Button>
                ) : null}
                <Button
                  size="xs"
                  variant="outline"
                  aria-expanded={pluginsExpanded}
                  data-testid="nodes-plugins-toggle-btn"
                  onClick={() => setPluginsExpanded((v) => !v)}
                >
                  {pluginsExpanded ? (
                    <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
                  ) : (
                    <ChevronRight className="h-3.5 w-3.5" aria-hidden="true" />
                  )}
                  {pluginsExpanded ? "收起服务端扩展" : "查看服务端扩展"}
                </Button>
              </div>
            </div>

            <CollapseGrid
              open={pluginsExpanded}
              unmountOnExit
              data-testid="nodes-plugins-collapse"
            >
              <div className="mt-3 border-t border-line pt-3">
                {pluginsSlot ?? (
                  <AdminPluginsSection
                    isVisible={Boolean(
                      isActive && subView === "config" && pluginsExpanded,
                    )}
                  />
                )}
              </div>
            </CollapseGrid>
          </section>
        </div>
      )}

      {/* 2-Step Confirmation Dialog for Clearing Local Request Recordings */}
      <Dialog open={shredDialogOpen} onOpenChange={setShredDialogOpen}>
        <DialogContent
          data-testid="nodes-shred-confirm-dialog"
          title="确认清空本地录制记录？"
          description="此操作不可恢复：将立即销毁当前本地加密密钥并生成新密钥，此前保存在本机的历史请求与响应录制报文将永久无法读取。"
        >
          <div className="space-y-4 text-control">
            <div className="rounded-sm bg-danger-bg px-3 py-2 text-meta text-danger-ink">
              清空本地录制记录不会影响已连接的 CPA 服务、账号额度或对话历史。
            </div>
            <div className="flex items-center justify-end gap-2">
              <Button
                variant="outline"
                size="sm"
                autoFocus
                data-testid="nodes-shred-cancel-btn"
                onClick={() => setShredDialogOpen(false)}
              >
                取消
              </Button>
              <Button
                variant="danger"
                size="sm"
                disabled={isShreddingFlightRecorder}
                data-testid="nodes-shred-confirm-btn"
                onClick={() => void handleConfirmShred()}
              >
                <Flame className="h-3.5 w-3.5" aria-hidden="true" />
                {isShreddingFlightRecorder ? "正在清空…" : "确认清空记录"}
              </Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function formatLeaseRemaining(expiresAtMs: number, nowMs: number): string {
  const remainingSec = Math.max(0, Math.ceil((expiresAtMs - nowMs) / 1000));
  if (remainingSec >= 60) {
    const mins = Math.floor(remainingSec / 60);
    const secs = remainingSec % 60;
    return `${mins}分 ${secs}秒`;
  }
  return `${remainingSec}秒`;
}

function resolveLeaseExpiresAtMs(lease: MCPLeaseDTO): number {
  const rawExpiresAt = (lease as unknown as { expiresAt?: unknown }).expiresAt;
  if (typeof rawExpiresAt === "string" && rawExpiresAt.trim().length > 0) {
    const parsed = Date.parse(rawExpiresAt);
    if (Number.isFinite(parsed)) {
      return parsed;
    }
  }
  return typeof lease.expiresAtMs === "number" &&
    Number.isFinite(lease.expiresAtMs)
    ? lease.expiresAtMs
    : 0;
}

function isBuiltinWebSearchServer(server: MCPServerDTO): boolean {
  return (
    server.kind === "builtin" || server.serverId === "@builtin/websearch"
  );
}

function extractServerSecretRefs(server: MCPServerDTO): string[] {
  const refs = new Set<string>();
  for (const val of Object.values(server.secretEnvMap ?? {})) {
    const trimmed = val.trim();
    if (trimmed) {
      refs.add(trimmed);
    }
  }
  for (const val of Object.values(server.secretHeaderMap ?? {})) {
    const trimmed = val.trim();
    if (trimmed) {
      refs.add(trimmed);
    }
  }
  const directRef = (server as unknown as { secretRef?: unknown }).secretRef;
  if (typeof directRef === "string" && directRef.trim()) {
    refs.add(directRef.trim());
  }
  return [...refs];
}

export interface MCPHubGovernanceSectionProps {
  readonly virtualKeys?: readonly VirtualKeyDTO[];
}

export function MCPHubGovernanceSection({
  virtualKeys,
}: MCPHubGovernanceSectionProps = {}) {
  const servers = useMCPStore((s) => s.servers);
  const activeLeases = useMCPStore((s) => s.activeLeases);
  const loading = useMCPStore((s) => s.loading);
  const mutating = useMCPStore((s) => s.mutating);
  const error = useMCPStore((s) => s.error);
  const hostAvailable = useMCPStore((s) => s.hostAvailable);

  const storeVirtualKeys = useFleetStore((s) => s.virtualKeys);
  const effectiveVirtualKeys = virtualKeys ?? storeVirtualKeys;
  const enabledVirtualKeys = useMemo(
    () =>
      effectiveVirtualKeys.filter(
        (vk) => vk.enabled && vk.virtualKeyId.trim().length > 0,
      ),
    [effectiveVirtualKeys],
  );

  const [addStdioOpen, setAddStdioOpen] = useState(false);
  const [addHttpOpen, setAddHttpOpen] = useState(false);
  const [pendingDeleteServer, setPendingDeleteServer] =
    useState<MCPServerDTO | null>(null);

  const [stdioServerId, setStdioServerId] = useState("");
  const [stdioName, setStdioName] = useState("");
  const [stdioCommand, setStdioCommand] = useState("");
  const [stdioArgsText, setStdioArgsText] = useState("");
  const [stdioSecretEnvKey, setStdioSecretEnvKey] = useState("");
  const [stdioSecretRef, setStdioSecretRef] = useState("");

  const [httpServerId, setHttpServerId] = useState("");
  const [httpName, setHttpName] = useState("");
  const [httpUrl, setHttpUrl] = useState("");
  const [httpSecretHeader, setHttpSecretHeader] = useState("");
  const [httpSecretRef, setHttpSecretRef] = useState("");

  const [grantSubKeyId, setGrantSubKeyId] = useState("");
  const [nowMs, setNowMs] = useState(() => Date.now());
  const expiredRefreshedIdsRef = useRef<Set<string>>(new Set());

  useEffect(() => {
    void useMCPStore.getState().refreshMCPState();
  }, []);

  const hasStoredLeases = activeLeases.length > 0;
  useEffect(() => {
    if (!hasStoredLeases) {
      expiredRefreshedIdsRef.current.clear();
      return;
    }
    setNowMs(Date.now());
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 1000);
    return () => {
      window.clearInterval(timer);
    };
  }, [hasStoredLeases]);

  const visibleLeases = useMemo(
    () =>
      activeLeases.filter(
        (lease) => resolveLeaseExpiresAtMs(lease) > nowMs,
      ),
    [activeLeases, nowMs],
  );

  // Auto-refresh MCP state when any active authorization's countdown reaches 0
  useEffect(() => {
    const activeIds = new Set(activeLeases.map((l) => l.leaseId));
    for (const seenId of expiredRefreshedIdsRef.current) {
      if (!activeIds.has(seenId)) {
        expiredRefreshedIdsRef.current.delete(seenId);
      }
    }
    let newlyExpired = false;
    for (const lease of activeLeases) {
      if (
        resolveLeaseExpiresAtMs(lease) <= nowMs &&
        !expiredRefreshedIdsRef.current.has(lease.leaseId)
      ) {
        expiredRefreshedIdsRef.current.add(lease.leaseId);
        newlyExpired = true;
      }
    }
    if (newlyExpired) {
      void useMCPStore.getState().refreshMCPState();
    }
  }, [activeLeases, nowMs]);

  const effectiveGrantSubKeyId = useMemo(
    () =>
      enabledVirtualKeys.some((vk) => vk.virtualKeyId === grantSubKeyId)
        ? grantSubKeyId
        : "",
    [enabledVirtualKeys, grantSubKeyId],
  );

  const virtualKeyNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const vk of effectiveVirtualKeys) {
      map.set(vk.virtualKeyId, vk.name);
    }
    return map;
  }, [effectiveVirtualKeys]);

  const handleCreateStdio = async () => {
    const serverId = stdioServerId.trim();
    const command = stdioCommand.trim();
    if (!serverId || !command) {
      return;
    }
    const name = stdioName.trim() || serverId;
    const args = stdioArgsText
      .trim()
      .split(/\s+/)
      .filter(Boolean);
    const envKey = stdioSecretEnvKey.trim();
    const refId = stdioSecretRef.trim();
    const secretEnvMap =
      envKey && refId ? { [envKey]: refId } : undefined;

    const saved = await useMCPStore.getState().confirmAndUpsertStdioServer({
      serverId,
      name,
      enabled: true,
      command,
      args,
      ...(secretEnvMap ? { secretEnvMap } : {}),
    });
    if (saved) {
      setStdioServerId("");
      setStdioName("");
      setStdioCommand("");
      setStdioArgsText("");
      setStdioSecretEnvKey("");
      setStdioSecretRef("");
      setAddStdioOpen(false);
    }
  };

  const handleCreateHttp = async () => {
    const url = httpUrl.trim();
    if (!url) {
      return;
    }
    const serverId = httpServerId.trim();
    const name = httpName.trim() || serverId || "远程 MCP 服务";
    const refId = httpSecretRef.trim();
    const headerName = httpSecretHeader.trim() || "Authorization";
    const secretHeaderMap = refId ? { [headerName]: refId } : undefined;

    const saved = await useMCPStore.getState().upsertHTTPServer({
      serverId,
      name,
      enabled: true,
      url,
      ...(secretHeaderMap ? { secretHeaderMap } : {}),
    });
    if (saved) {
      setHttpServerId("");
      setHttpName("");
      setHttpUrl("");
      setHttpSecretHeader("");
      setHttpSecretRef("");
      setAddHttpOpen(false);
    }
  };

  const handleConfirmDeleteServer = async () => {
    if (!pendingDeleteServer) {
      return;
    }
    const targetId = pendingDeleteServer.serverId;
    setPendingDeleteServer(null);
    await useMCPStore.getState().deleteServer(targetId);
  };

  const handleSetServerSecret = async (secretRef: string) => {
    if (!secretRef) {
      return;
    }
    const ok = await useMCPStore.getState().promptAndSaveSecret(secretRef);
    if (ok) {
      useToastStore.getState().push("success", "已保存 MCP 服务密钥");
    }
  };

  const handleClearServerSecret = async (secretRef: string) => {
    if (!secretRef) {
      return;
    }
    const ok = await useMCPStore.getState().deleteSecret(secretRef);
    if (ok) {
      useToastStore.getState().push("success", "已清除 MCP 服务密钥");
    }
  };

  const handleGrantLease = async () => {
    if (!effectiveGrantSubKeyId) {
      return;
    }
    await useMCPStore.getState().grantSubKeyLease({
      subKeyId: effectiveGrantSubKeyId,
      ttlSeconds: 900,
    });
  };

  const hasOpenAddForm = addStdioOpen || addHttpOpen;

  return (
    <section
      aria-label="MCP 工具服务管理"
      data-testid="nexus-mcp-hub-section"
      className="rounded-md border border-line bg-surface p-4 shadow-raised"
    >
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-3">
        <div className="flex flex-wrap items-center gap-2">
          <Plug className="h-4 w-4 text-ink-secondary" aria-hidden="true" />
          <h3 className="text-ui font-semibold text-ink">
            本地 MCP 工具服务
          </h3>
          <Badge tone="outline" className="font-mono">
            /mcp
          </Badge>
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <Button
            size="xs"
            variant="ghost"
            disabled={loading}
            data-testid="mcp-refresh-btn"
            onClick={() => void useMCPStore.getState().refreshMCPState()}
          >
            <RefreshCw className="h-3 w-3" aria-hidden="true" />
            刷新
          </Button>
          <Button
            size="xs"
            variant="outline"
            aria-expanded={addStdioOpen}
            data-testid="mcp-add-stdio-toggle-btn"
            onClick={() => {
              setAddStdioOpen((v) => !v);
              setAddHttpOpen(false);
            }}
          >
            <Terminal className="h-3 w-3" aria-hidden="true" />
            新增命令行服务 (stdio)
          </Button>
          <Button
            size="xs"
            variant="outline"
            aria-expanded={addHttpOpen}
            data-testid="mcp-add-http-toggle-btn"
            onClick={() => {
              setAddHttpOpen((v) => !v);
              setAddStdioOpen(false);
            }}
          >
            <Plus className="h-3 w-3" aria-hidden="true" />
            新增远程服务（HTTP）
          </Button>
        </div>
      </div>

      {error ? (
        <div
          role="alert"
          data-testid="mcp-hub-error"
          className="mt-4 rounded-sm bg-danger-bg px-3 py-2 text-meta text-danger-ink"
        >
          {error}
        </div>
      ) : null}

      <div className={cn(hasOpenAddForm && "mt-4")}>
        {/* Stdio Server Creation Form */}
        <CollapseGrid open={addStdioOpen} data-testid="mcp-stdio-form-collapse">
          <div className="rounded-sm bg-well p-3 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-meta font-semibold text-ink">
                添加本地命令行 MCP 服务（stdio）
              </span>
              <Badge tone="warn">保存时需在系统弹窗确认启动命令</Badge>
            </div>
            <div className="grid gap-2 md:grid-cols-2">
              <Input
                uiSize="sm"
                aria-label="stdio 服务 ID"
                data-testid="mcp-stdio-server-id"
                placeholder="服务 ID（如 local-fs）"
                value={stdioServerId}
                onChange={(e) => setStdioServerId(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="stdio 服务名称"
                data-testid="mcp-stdio-name"
                placeholder="显示名称（如 本地文件系统）"
                value={stdioName}
                onChange={(e) => setStdioName(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="stdio 启动命令"
                data-testid="mcp-stdio-command"
                placeholder="启动命令（如 npx）"
                value={stdioCommand}
                onChange={(e) => setStdioCommand(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="stdio 命令参数"
                data-testid="mcp-stdio-args"
                placeholder="参数（空格分隔，如 -y @mcp/server）"
                value={stdioArgsText}
                onChange={(e) => setStdioArgsText(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="密钥环境变量名（选填）"
                data-testid="mcp-stdio-secret-env"
                placeholder="密钥环境变量名（选填，如 GITHUB_TOKEN）"
                value={stdioSecretEnvKey}
                onChange={(e) => setStdioSecretEnvKey(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="密钥标识（选填）"
                data-testid="mcp-stdio-secret-ref"
                placeholder="密钥存储标识（选填，如 github-token）"
                value={stdioSecretRef}
                onChange={(e) => setStdioSecretRef(e.target.value)}
              />
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
              <span className="text-micro text-ink-muted">
                由桌面后台托管本地进程，密钥保存在系统凭据库并在启动时按需注入环境变量。
              </span>
              <div className="flex items-center gap-1.5">
                <Button
                  size="xs"
                  variant="ghost"
                  onClick={() => setAddStdioOpen(false)}
                >
                  取消
                </Button>
                <Button
                  size="xs"
                  variant="primary"
                  disabled={
                    mutating || !stdioServerId.trim() || !stdioCommand.trim()
                  }
                  data-testid="mcp-stdio-submit-btn"
                  onClick={() => void handleCreateStdio()}
                >
                  <ShieldCheck className="h-3 w-3" aria-hidden="true" />
                  确认并保存
                </Button>
              </div>
            </div>
          </div>
        </CollapseGrid>

        {/* Remote HTTP MCP Server Creation Form */}
        <CollapseGrid open={addHttpOpen} data-testid="mcp-http-form-collapse">
          <div className="rounded-sm bg-well p-3 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-meta font-semibold text-ink">
                添加远程 MCP 服务（HTTP）
              </span>
              <Badge tone="active">
                <ShieldCheck className="h-3 w-3" aria-hidden="true" />
                自动校验目标地址安全性
              </Badge>
            </div>
            <div className="grid gap-2 md:grid-cols-3">
              <Input
                uiSize="sm"
                aria-label="远程服务 ID"
                data-testid="mcp-http-server-id"
                placeholder="服务 ID（留空自动生成）"
                value={httpServerId}
                onChange={(e) => setHttpServerId(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="远程服务名称"
                data-testid="mcp-http-name"
                placeholder="显示名称"
                value={httpName}
                onChange={(e) => setHttpName(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="远程服务地址"
                data-testid="mcp-http-url"
                placeholder="https://mcp.example.com/mcp"
                value={httpUrl}
                onChange={(e) => setHttpUrl(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="认证请求头名称（选填）"
                data-testid="mcp-http-secret-header"
                placeholder="认证请求头（默认 Authorization）"
                value={httpSecretHeader}
                onChange={(e) => setHttpSecretHeader(e.target.value)}
              />
              <Input
                uiSize="sm"
                aria-label="远程服务密钥标识（选填）"
                data-testid="mcp-http-secret-ref"
                placeholder="密钥存储标识（选填，如 docs-token）"
                value={httpSecretRef}
                onChange={(e) => setHttpSecretRef(e.target.value)}
                className="md:col-span-2"
              />
            </div>
            <div className="flex items-center justify-end gap-1.5 pt-1">
              <Button
                size="xs"
                variant="ghost"
                onClick={() => setAddHttpOpen(false)}
              >
                取消
              </Button>
              <Button
                size="xs"
                variant="primary"
                disabled={mutating || !httpUrl.trim()}
                data-testid="mcp-http-submit-btn"
                onClick={() => void handleCreateHttp()}
              >
                保存远程服务
              </Button>
            </div>
          </div>
        </CollapseGrid>
      </div>

      {/* Registered MCP Servers */}
      <div className="mt-4 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <h4 className="text-meta font-semibold text-ink-secondary">
            已添加的 MCP 服务
          </h4>
          <Badge tone="neutral" data-testid="mcp-server-count-badge">
            <span className="tabular-nums metric-num">{servers.length}</span> 个
          </Badge>
        </div>

        {servers.length === 0 ? (
          <div
            data-testid="mcp-servers-empty"
            className="rounded-sm bg-well px-3 py-2.5 text-meta text-ink-muted"
          >
            {hostAvailable
              ? "当前尚未添加任何 MCP 工具服务。"
              : "当前未连接桌面后台服务，连接后可查看并管理内置联网搜索、本地命令行与远程 MCP 服务。"}
          </div>
        ) : (
          <ul
            data-testid="mcp-servers-list"
            className="divide-y divide-line rounded-sm bg-well"
          >
            {servers.map((server) => {
              const isBuiltin = isBuiltinWebSearchServer(server);
              const isStdio = server.kind === "stdio";
              const secretRefs = extractServerSecretRefs(server);
              const primarySecretRef = secretRefs[0] ?? "";

              return (
                <li
                  key={server.serverId}
                  data-testid={`mcp-server-row-${server.serverId}`}
                  data-server-kind={server.kind}
                  className="flex flex-wrap items-start justify-between gap-3 px-3 py-2.5"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-semibold text-ui text-ink">
                        {server.name}
                      </span>
                      <span className="font-mono text-micro text-ink-muted">
                        {server.serverId}
                      </span>

                      {isBuiltin ? (
                        <Badge
                          tone="ok"
                          data-testid={`mcp-server-badge-${server.serverId}`}
                        >
                          <ShieldCheck
                            className="h-3 w-3"
                            aria-hidden="true"
                          />
                          内置只读工具
                        </Badge>
                      ) : isStdio ? (
                        <Badge
                          tone="neutral"
                          data-testid={`mcp-server-badge-${server.serverId}`}
                        >
                          <Terminal
                            className="h-3 w-3"
                            aria-hidden="true"
                          />
                          本地命令行 (stdio)
                        </Badge>
                      ) : (
                        <Badge
                          tone="active"
                          data-testid={`mcp-server-badge-${server.serverId}`}
                        >
                          <ShieldCheck
                            className="h-3 w-3"
                            aria-hidden="true"
                          />
                          远程服务（HTTP）
                        </Badge>
                      )}

                      <Badge tone={server.connected ? "ok" : "neutral"}>
                        {server.connected ? "已连接" : "未连接"}
                      </Badge>

                      {primarySecretRef ? (
                        <Badge tone="outline" className="font-mono">
                          密钥：{primarySecretRef}
                        </Badge>
                      ) : null}
                    </div>

                    <div className="truncate font-mono text-micro text-ink-muted">
                      {isBuiltin ? (
                        `内置联网工具 · 提供 ${server.tools.map((t) => t.name).join(", ") || "web_search, web_fetch"}`
                      ) : isStdio ? (
                        [server.command, ...(server.args ?? [])]
                          .filter(Boolean)
                          .join(" ") || "未配置启动命令"
                      ) : (
                        <span data-privacy-mask="true">
                          {server.url || "未配置地址"}
                        </span>
                      )}
                    </div>

                    {server.tools.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-1 pt-0.5">
                        {server.tools.map((tool) => (
                          <Badge
                            key={`${server.serverId}:${tool.name}`}
                            tone={
                              tool.safety === "write_exec" ? "warn" : "neutral"
                            }
                            className="font-mono"
                          >
                            {tool.name}
                          </Badge>
                        ))}
                      </div>
                    ) : null}

                    {server.lastError ? (
                      <div className="text-micro text-danger-ink">
                        {describeMCPError(server.lastError)}
                      </div>
                    ) : null}
                  </div>

                  {!isBuiltin ? (
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Button
                        size="xs"
                        variant="outline"
                        disabled={mutating || !primarySecretRef}
                        title={
                          primarySecretRef
                            ? `为密钥标识 ${primarySecretRef} 设置密钥`
                            : "添加服务时绑定密钥存储标识后即可设置密钥"
                        }
                        data-testid={`mcp-set-secret-${server.serverId}`}
                        onClick={() =>
                          void handleSetServerSecret(primarySecretRef)
                        }
                      >
                        <KeyRound className="h-3 w-3" aria-hidden="true" />
                        设置密钥
                      </Button>
                      <Button
                        size="xs"
                        variant="ghost"
                        disabled={mutating || !primarySecretRef}
                        title={
                          primarySecretRef
                            ? `清除密钥标识 ${primarySecretRef} 中保存的密钥`
                            : "该服务未绑定密钥存储标识"
                        }
                        data-testid={`mcp-clear-secret-${server.serverId}`}
                        onClick={() =>
                          void handleClearServerSecret(primarySecretRef)
                        }
                      >
                        清除密钥
                      </Button>
                      <Button
                        size="xs"
                        variant="danger-outline"
                        disabled={mutating}
                        data-testid={`mcp-delete-server-${server.serverId}`}
                        onClick={() => setPendingDeleteServer(server)}
                      >
                        <Trash2 className="h-3 w-3" aria-hidden="true" />
                        移除
                      </Button>
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
        )}
      </div>

      {/* External Tool 15-Minute Temporary Write Permissions */}
      <div
        data-testid="mcp-leases-section"
        className="mt-4 border-t border-line pt-4 space-y-2.5"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <KeyRound
              className="h-4 w-4 text-ink-secondary"
              aria-hidden="true"
            />
            <h4 className="text-meta font-semibold text-ink">
              外部工具 15 分钟临时写权限授权
            </h4>
            <Badge
              tone={visibleLeases.length > 0 ? "warn" : "neutral"}
              data-testid="mcp-lease-count-badge"
            >
              <span className="tabular-nums metric-num">
                {visibleLeases.length}
              </span>
            </Badge>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <div className="w-52">
              <Select
                value={effectiveGrantSubKeyId}
                onValueChange={setGrantSubKeyId}
                disabled={mutating || enabledVirtualKeys.length === 0}
              >
                <SelectTrigger
                  aria-label="选择本机代理密钥"
                  data-testid="mcp-grant-subkey-select"
                  className="h-7 w-full text-meta"
                >
                  <SelectValue
                    placeholder={
                      enabledVirtualKeys.length === 0
                        ? "暂无已启用的代理密钥"
                        : "选择本机代理密钥…"
                    }
                  />
                </SelectTrigger>
                <SelectContent>
                  {enabledVirtualKeys.map((vk) => (
                    <SelectItem key={vk.virtualKeyId} value={vk.virtualKeyId}>
                      {vk.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <Button
              size="xs"
              variant="secondary"
              disabled={mutating || !effectiveGrantSubKeyId}
              data-testid="mcp-grant-lease-btn"
              onClick={() => void handleGrantLease()}
            >
              <KeyRound className="h-3 w-3" aria-hidden="true" />
              授予 15 分钟写权限
            </Button>
            <Button
              size="xs"
              variant="danger-outline"
              disabled={mutating || visibleLeases.length === 0}
              data-testid="mcp-revoke-all-leases-btn"
              onClick={() => void useMCPStore.getState().revokeAllLeases()}
            >
              <ShieldOff className="h-3 w-3" aria-hidden="true" />
              收回全部写权限
            </Button>
          </div>
        </div>

        {visibleLeases.length === 0 ? (
          <div
            data-testid="mcp-leases-empty"
            className="rounded-sm bg-well px-3 py-2.5 text-meta text-ink-muted"
          >
            当前没有生效中的临时写权限授权。外部开发工具默认仅可调用只读工具。
          </div>
        ) : (
          <ul
            data-testid="mcp-leases-list"
            className="divide-y divide-line rounded-sm bg-well"
          >
            {visibleLeases.map((lease) => {
              const friendlyKeyName = virtualKeyNameById.get(lease.subjectId);
              const expiresAtMs = resolveLeaseExpiresAtMs(lease);
              return (
                <li
                  key={lease.leaseId}
                  data-testid={`mcp-lease-row-${lease.leaseId}`}
                  className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5"
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-ui font-medium text-ink">
                        {friendlyKeyName
                          ? `${friendlyKeyName} (${lease.subjectId})`
                          : lease.subjectId}
                      </span>
                      <Badge tone="outline">
                        {lease.subjectKind === "studio_session"
                          ? "内置对话会话"
                          : "本机代理密钥"}
                      </Badge>
                    </div>
                    <div className="truncate font-mono text-micro text-ink-muted">
                      允许写工具：
                      {lease.allowedTools.length > 0
                        ? lease.allowedTools.join(", ")
                        : "无"}
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center gap-2 text-meta text-ink-secondary">
                    <Badge tone="outline" className="tabular-nums metric-num">
                      剩余次数 {lease.remainingCalls}/{lease.maxCalls}
                    </Badge>
                    <Badge tone="warn">
                      <Clock className="h-3 w-3" aria-hidden="true" />
                      <span className="tabular-nums metric-num">
                        {formatLeaseRemaining(expiresAtMs, nowMs)}
                      </span>
                    </Badge>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </div>

      {/* 2-Step Confirmation Dialog for Removing MCP Server */}
      <Dialog
        open={pendingDeleteServer !== null}
        onOpenChange={(open) => {
          if (!open) {
            setPendingDeleteServer(null);
          }
        }}
      >
        <DialogContent
          data-testid="mcp-delete-confirm-dialog"
          title="确认移除 MCP 工具服务？"
          description={
            pendingDeleteServer
              ? `即将移除「${pendingDeleteServer.name}」（${pendingDeleteServer.serverId}）。移除后将断开连接并删除该服务的本地配置，如需再次使用请重新添加。`
              : undefined
          }
        >
          <div className="flex items-center justify-end gap-2">
            <Button
              variant="outline"
              size="sm"
              autoFocus
              data-testid="mcp-delete-cancel-btn"
              onClick={() => setPendingDeleteServer(null)}
            >
              取消
            </Button>
            <Button
              variant="danger"
              size="sm"
              disabled={mutating}
              data-testid="mcp-delete-confirm-btn"
              onClick={() => void handleConfirmDeleteServer()}
            >
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
              确认移除
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </section>
  );
}
