import {
  AlertTriangle,
  ArrowRight,
  BarChart3,
  KeyRound,
  RefreshCw,
  ShieldAlert,
  Sparkles,
  XCircle,
} from "lucide-react";
import { type ReactNode, useEffect, useMemo, useState } from "react";
import type { CAPSnapshotDTO } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { DocumentPage } from "@/layouts/page-templates";
import {
  type CapAccessMode,
  type CapRetryableResource,
  UNCONNECTED_HOST_RUNTIME_LABEL,
} from "@/lib/bridge-client";
import {
  formatCapCoverage,
  formatCapRangeLabel,
  formatLocalTimestamp,
  formatRelativeTime,
  isMonthlyCapRange,
} from "@/lib/formatters";
import { useCapStore } from "@/stores/cap-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { parseUInt64Exact } from "@/stores/operation-guard";
import { usePreferencesStore } from "@/stores/preferences-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { UsageCosts } from "./usage-costs";
import { UsageKpis } from "./usage-kpis";
import {
  type CapBlockState,
  describeCapBlock,
  hasLoadingRegion,
  MAX_TIMER_DELAY_MS,
  nextCooldownExpiryDelay,
  shouldAutoLoadOverview,
  shouldAutoLoadRequests,
} from "./usage-load-policy";
import { ModelUsageTable, UsageModelsTable } from "./usage-models-table";
import { UsageRangeControl } from "./usage-range-control";
import { UsageRegionState } from "./usage-region-state";
import { UsageRequests } from "./usage-requests";
import { EMPTY_HINT_CLASS, UsageSection } from "./usage-shared";
import { UsageTrend } from "./usage-trend";

type UsageTab = "overview" | "requests";

const NOTICE_CLASS =
  "flex flex-wrap items-center justify-between gap-2 rounded-md border px-4 py-2.5 text-meta";

const autoLoadAttempts = {
  overview: new Set<string>(),
  groups: new Set<string>(),
  requests: new Set<string>(),
};

useCapStore.subscribe((state) => {
  if (
    !state.capInitialized &&
    state.capSnapshot.epoch === "0" &&
    state.capSnapshot.seq === "0"
  ) {
    autoLoadAttempts.overview.clear();
    autoLoadAttempts.groups.clear();
    autoLoadAttempts.requests.clear();
  }
});

function UsageOfflineState({ workspaceHostAvailable }: { workspaceHostAvailable: boolean }) {
  const openSettings = useNavigationStore((s) => s.openSettings);
  const setConnectionSheetOpen = useNavigationStore((s) => s.setConnectionSheetOpen);
  return (
    <div className="space-y-4">
      <div
        data-testid="cap-host-unavailable"
        className="flex items-start gap-2.5 rounded-md border border-warn-line bg-warn-bg px-4 py-3 text-meta text-warn-ink"
      >
        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
        <div>
          <div className="font-semibold">{UNCONNECTED_HOST_RUNTIME_LABEL}</div>
          <p className="mt-0.5">
            {workspaceHostAvailable
              ? "当前环境没有提供用量统计服务，不显示任何用量数据。"
              : "当前为浏览器预览，不显示任何用量或费用数据。"}
          </p>
        </div>
      </div>
      <UsageConnectGuide
        icon={<BarChart3 className="h-5 w-5 text-accent-strong" />}
        title="等待连接桌面应用与 CPA 服务"
        onConnect={() => setConnectionSheetOpen(true)}
        onOpenSettings={() => openSettings("connection")}
      />
    </div>
  );
}

function UsageConnectGuide({
  icon,
  title,
  onConnect,
  onOpenSettings,
}: {
  icon: ReactNode;
  title: string;
  onConnect: () => void;
  onOpenSettings: () => void;
}) {
  return (
    <div
      data-testid="cap-unconnected-guide"
      className="rounded-md border border-line bg-surface shadow-raised"
    >
      <EmptyState
        icon={icon}
        title={title}
        description="连接 CPA 服务后，这里会按时间范围显示请求量、Token、费用与各模型排行。"
        action={
          <>
            <Button variant="primary" data-testid="cap-open-connect-sheet-btn" onClick={onConnect}>
              <KeyRound className="h-4 w-4" aria-hidden="true" />
              连接 CPA 服务
            </Button>
            <Button variant="secondary" data-testid="cap-goto-connection-btn" onClick={onOpenSettings}>
              前往连接设置
              <ArrowRight className="h-4 w-4" aria-hidden="true" />
            </Button>
          </>
        }
      />
    </div>
  );
}

/** Re-renders when the earliest pending cooldown elapses so gates re-evaluate (never early). */
function useCooldownTick(snapshot: Parameters<typeof nextCooldownExpiryDelay>[0]): number {
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const delay = nextCooldownExpiryDelay(snapshot, Date.now());
    if (delay === null) {
      return;
    }
    const id = window.setTimeout(
      () => setTick((t) => t + 1),
      Math.min(MAX_TIMER_DELAY_MS, delay + 50),
    );
    return () => window.clearTimeout(id);
  }, [snapshot, tick]);
  return tick;
}

function BlockNotice({ block, onOpenSettings }: { block: CapBlockState; onOpenSettings: () => void }) {
  return (
    <div
      role="status"
      data-testid="usage-cooldown-notice"
      data-block-kind={block.kind}
      className={`${NOTICE_CLASS} border-warn-line bg-warn-bg text-warn-ink`}
    >
      <span className="inline-flex items-center gap-2">
        <ShieldAlert className="h-4 w-4 shrink-0" aria-hidden="true" />
        {block.kind === "circuit"
          ? "管理密钥未通过验证，已暂停读取用量。"
          : `服务要求稍候再读取${block.retryAt ? `，${formatRelativeTime(block.retryAt)}可重试` : ""}；在此之前不会自动读取。`}
      </span>
      {block.kind === "circuit" ? (
        <Button variant="outline" size="xs" onClick={onOpenSettings}>
          前往设置
        </Button>
      ) : null}
    </div>
  );
}

function pickShort(snapshot: CAPSnapshotDTO | null): CAPSnapshotDTO | null {
  return snapshot && !isMonthlyCapRange(snapshot.window.range) ? snapshot : null;
}

function pickMonthly(snapshot: CAPSnapshotDTO | null): CAPSnapshotDTO | null {
  return snapshot && isMonthlyCapRange(snapshot.window.range) ? snapshot : null;
}

export interface UsagePageProps {
  readonly embedded?: boolean;
  /** Controlled sub-tab when embedded inside single-level `TrafficCabin` (hides inner duplicate Tabs). */
  readonly subTab?: "overview" | "requests";
}

export function UsagePage({
  embedded = false,
  subTab,
}: UsagePageProps = {}) {
  const openSettings = useNavigationStore((s) => s.openSettings);
  const setConnectionSheetOpen = useNavigationStore((s) => s.setConnectionSheetOpen);
  const usageModelFilter = useNavigationStore((s) => s.usageModelFilter);
  const clearUsageModelFilter = useNavigationStore((s) => s.clearUsageModelFilter);
  const isActive = useNavigationStore(
    (s) =>
      s.activeWorkspace === "usage" ||
      (s.activeLens === "nexus" && s.nexusCabin === "traffic"),
  );

  const workspaceHostAvailable = useWorkspaceStore((s) => s.hostRuntimeAvailable);
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);

  const samplingEnabled = usePreferencesStore((s) => s.usageSamplingEnabled);
  const preferencesHydrated = usePreferencesStore((s) => s.hydrated);
  const updatePreferences = usePreferencesStore((s) => s.update);

  const capHostAvailable = useCapStore((s) => s.capHostAvailable);
  const capInitialized = useCapStore((s) => s.capInitialized);
  const capSnapshot = useCapStore((s) => s.capSnapshot);
  const selectedRangeDraft = useCapStore((s) => s.selectedRangeDraft);
  const groupsLimitDraft = useCapStore((s) => s.groupsLimitDraft);
  const requestsLimitDraft = useCapStore((s) => s.requestsLimitDraft);
  const capActionError = useCapStore((s) => s.capActionError);
  const isSwitchingAccessMode = useCapStore((s) => s.isSwitchingAccessMode);

  const startCapSync = useCapStore((s) => s.startCapSync);
  const setSelectedRangeDraft = useCapStore((s) => s.setSelectedRangeDraft);
  const setIncludeSampleDraft = useCapStore((s) => s.setIncludeSampleDraft);
  const setAccessMode = useCapStore((s) => s.setAccessMode);
  const loadOverview = useCapStore((s) => s.loadOverview);
  const loadGroupsPage = useCapStore((s) => s.loadGroupsPage);
  const loadRequestsPage = useCapStore((s) => s.loadRequestsPage);
  const retryResource = useCapStore((s) => s.retryResource);
  const cancelOperation = useCapStore((s) => s.cancelOperation);

  const [tab, setTab] = useState<UsageTab>("overview");
  const activeTab: UsageTab = subTab ?? tab;

  useEffect(() => startCapSync(), [startCapSync]);

  const effectiveRange = selectedRangeDraft || capSnapshot.selectedRange || "86400";
  const isMonthly = isMonthlyCapRange(effectiveRange);
  const accessMode: CapAccessMode =
    capSnapshot.accessMode === "managementKey" ? "managementKey" : "anonymous";
  const hasCapSession =
    connectionSnapshot.state === "connected" ||
    (parseUInt64Exact(capSnapshot.epoch) ?? 0n) > 0n;
  const ready = capHostAvailable && capInitialized && hasCapSession && preferencesHydrated;

  const cooldownTick = useCooldownTick(capSnapshot);
  const block = describeCapBlock(capSnapshot, Date.now());

  // D6: cooldown-safe overview auto-load on page entry / range change (INV-005/006/018/033).
  useEffect(() => {
    if (!ready || !isActive) {
      return;
    }
    const snap = useCapStore.getState().capSnapshot;
    if (!shouldAutoLoadOverview(snap, effectiveRange, Date.now())) {
      return;
    }
    const key = `${snap.epoch}|${snap.accessMode}|${effectiveRange}|${snap.seq}`;
    if (autoLoadAttempts.overview.has(key)) {
      return;
    }
    autoLoadAttempts.overview.add(key);
    void loadOverview({
      range: effectiveRange,
      includeSample: isMonthlyCapRange(effectiveRange)
        ? false
        : usePreferencesStore.getState().usageSamplingEnabled,
    });
  }, [ready, isActive, effectiveRange, accessMode, capSnapshot.seq, cooldownTick, loadOverview]);

  // LNK-07: auto-load first groups page on short-range overview when idle & unblocked (INV-005/006/018/033).
  useEffect(() => {
    if (!ready || !isActive || activeTab !== "overview") {
      return;
    }
    const state = useCapStore.getState();
    const snap = state.capSnapshot;
    const now = Date.now();
    if (
      isMonthlyCapRange(effectiveRange) ||
      snap.selectedRange !== effectiveRange ||
      hasLoadingRegion(snap) ||
      describeCapBlock(snap, now) ||
      shouldAutoLoadOverview(snap, effectiveRange, now) ||
      snap.groups.status !== "idle" ||
      snap.groups.snapshot !== null
    ) {
      return;
    }
    const key = `${snap.epoch}|${snap.accessMode}|${effectiveRange}|${snap.seq}`;
    if (autoLoadAttempts.groups.has(key)) {
      return;
    }
    autoLoadAttempts.groups.add(key);
    void loadGroupsPage("0", state.groupsLimitDraft);
  }, [ready, isActive, activeTab, effectiveRange, capSnapshot.seq, cooldownTick, loadGroupsPage]);

  // Request details load only while the 请求明细 tab is open, never on monthly ranges.
  useEffect(() => {
    if (!ready || !isActive || activeTab !== "requests") {
      return;
    }
    const state = useCapStore.getState();
    const snap = state.capSnapshot;
    if (!shouldAutoLoadRequests(snap, effectiveRange, Date.now())) {
      return;
    }
    const key = `${snap.epoch}|${snap.accessMode}|${effectiveRange}|${snap.seq}`;
    if (autoLoadAttempts.requests.has(key)) {
      return;
    }
    autoLoadAttempts.requests.add(key);
    void loadRequestsPage("0", state.requestsLimitDraft);
  }, [ready, isActive, activeTab, effectiveRange, capSnapshot.seq, cooldownTick, loadRequestsPage]);

  const activeLoadingRegion = useMemo(
    () =>
      [
        capSnapshot.initial,
        capSnapshot.trends,
        capSnapshot.groups,
        capSnapshot.costs,
        capSnapshot.sampleSummary,
        capSnapshot.requestsPage,
      ].find((r) => r.status === "loading" && r.operationId !== "") ?? null,
    [capSnapshot],
  );

  if (!capHostAvailable) {
    if (embedded) {
      return (
        <div data-testid="cap-usage-workspace" data-embedded="true">
          <UsageOfflineState workspaceHostAvailable={workspaceHostAvailable} />
        </div>
      );
    }
    return (
      <DocumentPage title="用量" data-testid="cap-usage-workspace">
        <UsageOfflineState workspaceHostAvailable={workspaceHostAvailable} />
      </DocumentPage>
    );
  }

  if (!hasCapSession) {
    const guide = (
      <UsageConnectGuide
        icon={<Sparkles className="h-5 w-5 text-accent-strong" />}
        title="尚未连接 CPA 服务"
        onConnect={() => setConnectionSheetOpen(true)}
        onOpenSettings={() => openSettings("connection")}
      />
    );
    if (embedded) {
      return (
        <div data-testid="cap-usage-workspace" data-embedded="true">
          {guide}
        </div>
      );
    }
    return (
      <DocumentPage title="用量" data-testid="cap-usage-workspace">
        {guide}
      </DocumentPage>
    );
  }

  const handleRetry = (resource: CapRetryableResource) => void retryResource(resource);
  // Exact `(epoch, operationId)` pair from the accepted projection (INV-033).
  const handleCancel = (epoch: string, operationId: string) =>
    void cancelOperation(epoch, operationId);
  const handleRefresh = () =>
    void loadOverview({
      range: effectiveRange,
      includeSample: isMonthly ? false : samplingEnabled,
    });
  const handleSamplingChange = (next: boolean) => {
    updatePreferences({ usageSamplingEnabled: next });
    setIncludeSampleDraft(next);
    if (
      ready &&
      !isMonthly &&
      !describeCapBlock(useCapStore.getState().capSnapshot, Date.now())
    ) {
      void loadOverview({ range: effectiveRange, includeSample: next });
    }
  };

  // Short vs monthly isolation: a monthly snapshot is never reused on a short range (INV-014).
  const initialSnap = capSnapshot.initial.snapshot;
  const shortInitial = isMonthly ? null : pickShort(initialSnap);
  const monthlyInitial = isMonthly ? pickMonthly(initialSnap) : null;
  const windowSnap = isMonthly ? monthlyInitial : shortInitial;
  const noOverlap = windowSnap?.coverage === "noOverlap";
  const costsSnap = capSnapshot.costs.snapshot;
  const costsMatchWindow =
    windowSnap !== null && costsSnap !== null && costsSnap.window.range === windowSnap.window.range;
  const kpiProps = {
    summary: windowSnap && !noOverlap ? (windowSnap.summary ?? null) : null,
    costSummary: costsMatchWindow ? (costsSnap?.summary ?? null) : null,
    unavailableHint: noOverlap
      ? "所选时间超出服务保留期，没有可显示的数据"
      : windowSnap && !windowSnap.summary
        ? "服务没有返回汇总数据"
        : undefined,
    costHint:
      costsSnap && !costsMatchWindow
        ? "当前费用数据属于其他时间范围，未混入显示"
        : undefined,
  };
  const coverage = windowSnap ? formatCapCoverage(windowSnap.coverage) : null;

  const regionProps = {
    epoch: capSnapshot.epoch,
    effectiveRange,
    currentAccessMode: accessMode,
    onRetry: handleRetry,
    onCancel: handleCancel,
  };
  const sectionProps = {
    capSnapshot,
    effectiveRange,
    accessMode,
    onRetry: handleRetry,
    onCancel: handleCancel,
  };

  const actions = (
    <>
      <UsageRangeControl value={effectiveRange} onValueChange={setSelectedRangeDraft} />
      <label className="inline-flex select-none items-center gap-2 text-meta text-ink-secondary">
        <Switch
          aria-label="速度采样"
          data-testid="cap-include-sample-switch"
          checked={samplingEnabled}
          disabled={isMonthly}
          onCheckedChange={handleSamplingChange}
        />
        速度采样
      </label>
      {activeLoadingRegion ? (
        <Button
          variant="danger-outline"
          size="sm"
          data-testid="cap-cancel-active-btn"
          onClick={() => handleCancel(capSnapshot.epoch, activeLoadingRegion.operationId)}
        >
          <XCircle className="h-3.5 w-3.5" aria-hidden="true" />
          取消
        </Button>
      ) : (
        <Button
          variant="secondary"
          size="sm"
          data-testid="cap-load-overview-btn"
          disabled={block !== null}
          onClick={handleRefresh}
        >
          <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
          {block ? "冷却中" : "刷新"}
        </Button>
      )}
    </>
  );

  const shortOverviewContent = (
    <div className="space-y-4">
      <UsageRegionState
        resource="initial"
        region={capSnapshot.initial}
        displayed={shortInitial}
        {...regionProps}
      />
      {coverage && shortInitial && shortInitial.coverage !== "covered" ? (
        <div className="flex items-center gap-2">
          <Badge
            tone={coverage.tone}
            data-testid="cap-coverage-badge"
            data-coverage={shortInitial.coverage}
          >
            {coverage.label}
          </Badge>
          {noOverlap ? (
            <span data-testid="cap-short-no-overlap" className="text-meta text-danger-ink">
              所选时间超出服务保留期，不按 0 用量显示
            </span>
          ) : null}
        </div>
      ) : null}
      <UsageKpis {...kpiProps} />
      <UsageTrend {...sectionProps} />
      <div className="grid gap-4 lg:grid-cols-5">
        <div className="min-w-0 lg:col-span-3">
          <UsageModelsTable
            {...sectionProps}
            limitDraft={groupsLimitDraft}
            modelFilter={usageModelFilter}
            onLoadPage={(offset, limit) => void loadGroupsPage(offset, limit)}
          />
        </div>
        <div className="min-w-0 lg:col-span-2">
          <UsageCosts {...sectionProps} />
        </div>
      </div>
    </div>
  );

  const requestsContent = (
    <UsageRequests
      {...sectionProps}
      limitDraft={requestsLimitDraft}
      blocked={block !== null}
      modelFilter={usageModelFilter}
      onLoadPage={(offset, limit) => void loadRequestsPage(offset, limit)}
      onResample={() =>
        void loadOverview({ range: effectiveRange, includeSample: true })
      }
    />
  );

  const monthlyContent = (
    <div className="space-y-4" data-testid="cap-monthly-view">
      <UsageRegionState
        resource="initial"
        region={capSnapshot.initial}
        displayed={monthlyInitial}
        {...regionProps}
      />
      <UsageKpis {...kpiProps} />
      <UsageSection
        title="月度汇总"
        data-testid="cap-monthly-banner"
        actions={
          coverage && monthlyInitial ? (
            <Badge
              tone={coverage.tone}
              data-testid="cap-coverage-badge"
              data-coverage={monthlyInitial.coverage}
            >
              {coverage.label}
            </Badge>
          ) : (
            <Badge tone="outline" data-testid="cap-coverage-badge">
              待读取
            </Badge>
          )
        }
      >
        <p className="text-caption text-ink-muted">
          月度汇总 · 不含请求明细与速度
          {monthlyInitial?.retainedSince
            ? ` · 数据保留自 ${formatLocalTimestamp(monthlyInitial.retainedSince)}`
            : ""}
        </p>
        {!monthlyInitial ? (
          capSnapshot.initial.status === "loading" ? null : (
            <div data-testid="cap-monthly-idle" className={EMPTY_HINT_CLASS}>
              <p>还没有读取所选月份的汇总</p>
              <Button
                variant="outline"
                size="xs"
                className="mt-2"
                disabled={block !== null}
                onClick={handleRefresh}
              >
                读取月度汇总
              </Button>
            </div>
          )
        ) : noOverlap ? (
          <div
            data-testid="cap-monthly-no-overlap"
            className="rounded-sm border border-danger-line bg-danger-bg px-4 py-3 text-meta text-danger-ink"
          >
            所选时间超出服务保留期，没有可显示的历史数据（不按 0 用量显示）。
          </div>
        ) : (
          <ModelUsageTable
            rows={monthlyInitial.monthlyModels}
            emptyText="所选月份没有按模型的汇总记录"
            modelFilter={usageModelFilter}
            data-testid="cap-monthly-models-table"
          />
        )}
      </UsageSection>
    </div>
  );

  const body = (
    <div className="space-y-4">
      {accessMode === "anonymous" ? (
        <div
          data-testid="usage-access-banner"
          className={`${NOTICE_CLASS} border-line bg-subtle text-ink-secondary`}
        >
          <span>
            当前为匿名访问，部分数据不可见 · 切换为管理密钥可查看完整用量与费用
          </span>
          <Button
            variant="outline"
            size="xs"
            data-testid="usage-access-banner-switch"
            disabled={isSwitchingAccessMode}
            onClick={() => void setAccessMode("managementKey")}
          >
            <KeyRound className="h-3 w-3" aria-hidden="true" />
            {isSwitchingAccessMode ? "切换中…" : "管理密钥访问"}
          </Button>
        </div>
      ) : null}

      {usageModelFilter ? (
        <div
          data-testid="usage-model-filter-banner"
          className={`${NOTICE_CLASS} border-line bg-subtle text-ink-secondary`}
        >
          <span>
            已按模型筛选：
            <strong className="font-semibold text-ink">
              {usageModelFilter}
            </strong>
          </span>
          <Button
            variant="outline"
            size="xs"
            data-testid="usage-clear-model-filter-btn"
            onClick={clearUsageModelFilter}
          >
            清除筛选
          </Button>
        </div>
      ) : null}

      {block ? (
        <BlockNotice block={block} onOpenSettings={() => openSettings("connection")} />
      ) : null}

      {capActionError ? (
        <div
          role="alert"
          data-testid="cap-action-error"
          className={`${NOTICE_CLASS} border-danger-line bg-danger-bg text-danger-ink`}
        >
          {capActionError}
        </div>
      ) : null}

      {subTab !== undefined ? (
        activeTab === "requests" ? (
          isMonthly ? (
            <div
              data-testid="cap-requests-monthly-notice"
              className="rounded-md border border-line bg-surface p-5 text-center space-y-2.5"
            >
              <p className="text-control font-medium text-ink">
                月度时间范围仅提供按月汇总，不含逐条请求明细
              </p>
              <p className="text-meta text-ink-muted">
                切换为 1 小时、6 小时、24 小时或 7 天即可查看请求明细与生成速度。
              </p>
              <div>
                <Button
                  variant="secondary"
                  size="sm"
                  data-testid="cap-requests-switch-24h-btn"
                  onClick={() => setSelectedRangeDraft("86400")}
                >
                  切换为近 24 小时
                </Button>
              </div>
            </div>
          ) : (
            <div data-testid="cap-short-range-view">{requestsContent}</div>
          )
        ) : isMonthly ? (
          monthlyContent
        ) : (
          <div data-testid="cap-short-range-view">{shortOverviewContent}</div>
        )
      ) : isMonthly ? (
        monthlyContent
      ) : (
        <div data-testid="cap-short-range-view">
          <Tabs value={tab} onValueChange={(next) => setTab(next as UsageTab)}>
            <TabsList aria-label="用量视图">
              <TabsTrigger value="overview">概览</TabsTrigger>
              <TabsTrigger value="requests">请求明细</TabsTrigger>
            </TabsList>
            <TabsContent value="overview" className="space-y-4">
              {shortOverviewContent}
            </TabsContent>
            <TabsContent value="requests">{requestsContent}</TabsContent>
          </Tabs>
        </div>
      )}
    </div>
  );

  if (embedded) {
    return (
      <div
        data-testid="cap-usage-workspace"
        data-embedded="true"
        className="space-y-4"
      >
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <p className="text-meta font-medium text-ink-secondary">
            {formatCapRangeLabel(effectiveRange)}
          </p>
          <div className="flex flex-wrap items-center gap-2">{actions}</div>
        </div>
        {body}
      </div>
    );
  }

  return (
    <DocumentPage
      title="用量"
      description={formatCapRangeLabel(effectiveRange)}
      actions={actions}
      data-testid="cap-usage-workspace"
    >
      {body}
    </DocumentPage>
  );
}
