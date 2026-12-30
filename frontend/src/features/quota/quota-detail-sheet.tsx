import { Power, RefreshCw, ServerCog } from "lucide-react";
import { type ReactNode, useRef } from "react";
import type { AccountDetailDTO } from "@/bindings/system";
import {
  formatProviderDisplayName,
  ProviderIcon,
} from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Disclosure } from "@/components/ui/disclosure";
import { ProgressMeter } from "@/components/ui/progress-meter";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { AdminReadOnlyLockButton } from "@/features/admin/admin-shared";
import {
  describeErrorCode,
  formatCreditsSummary,
  formatErrorDTO,
  formatFreshnessBadge,
  formatLocalTimestamp,
  formatMetricValue,
  formatReaderChannel,
  formatWindowResetLabel,
  localizeWindowTitle,
  windowDtoToReading,
} from "@/lib/formatters";
import { classifyAccount } from "@/lib/quota-sort";
import { useAdminStore } from "@/stores/admin-store";
import {
  type QuotaDisplayMode,
  useNavigationStore,
} from "@/stores/navigation-store";
import { usePreferencesStore } from "@/stores/preferences-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { describeAccountStatus, windowIsLimited } from "./quota-list-row";

const STATUS_TONES = {
  error: "danger",
  low: "warn",
  normal: "ok",
  disabled: "neutral",
} as const;

export interface QuotaDetailSheetProps {
  open?: boolean;
  detail: AccountDetailDTO | null;
  displayMode: QuotaDisplayMode;
  isLoading: boolean;
  detailError: string | null;
  busy: boolean;
  onRefresh: (accountId: string) => void;
  onClose: () => void;
}

function QuotaDetailActions({
  detail,
  busy,
  onRefresh,
  onManageAuth,
}: {
  detail: AccountDetailDTO;
  busy: boolean;
  onRefresh: (accountId: string) => void;
  onManageAuth: (target: string) => void;
}) {
  const readOnlyLock = useAdminStore((s) => s.snapshot.readOnlyLock);
  const adminMutating = useAdminStore((s) => s.mutating);
  const toggleAccountByTarget = useAdminStore((s) => s.toggleAccountByTarget);

  const handleToggleAccountStatus = async () => {
    const target = detail.displayName.trim() || detail.accountId;
    const outcome = await toggleAccountByTarget(target, !detail.disabled);
    if (outcome) {
      onRefresh(detail.accountId);
    }
  };

  return (
    <>
      {readOnlyLock ? (
        <>
          <AdminReadOnlyLockButton compact testId="detail-unlock-edit-btn" />
          <Tooltip>
            <TooltipTrigger asChild>
              <span className="inline-flex">
                <Button
                  variant="outline"
                  size="xs"
                  disabled
                  title="当前为只读保护，点击「解锁编辑」即可修改"
                  data-testid="detail-toggle-status-btn"
                >
                  <Power className="h-3 w-3" aria-hidden="true" />
                  {detail.disabled ? "启用账号" : "禁用账号"}
                </Button>
              </span>
            </TooltipTrigger>
            <TooltipContent>
              当前为只读保护，点击「解锁编辑」即可修改
            </TooltipContent>
          </Tooltip>
        </>
      ) : (
        <Button
          variant={detail.disabled ? "primary" : "danger-outline"}
          size="xs"
          disabled={busy || adminMutating}
          onClick={() => void handleToggleAccountStatus()}
          data-testid="detail-toggle-status-btn"
        >
          <Power className="h-3 w-3" aria-hidden="true" />
          {detail.disabled ? "启用账号" : "禁用账号"}
        </Button>
      )}
      <Button
        variant="ghost"
        size="xs"
        onClick={() => {
          const target = detail.displayName.trim() || detail.accountId;
          onManageAuth(target);
        }}
        data-testid="detail-inspect-admin-btn"
      >
        <ServerCog className="h-3 w-3" aria-hidden="true" />
        管理账号授权
      </Button>
      <Button
        variant="outline"
        size="xs"
        disabled={busy}
        onClick={() => onRefresh(detail.accountId)}
        data-testid="detail-refresh-btn"
      >
        <RefreshCw className="h-3 w-3" aria-hidden="true" />
        刷新此账号
      </Button>
    </>
  );
}

/** Store-connected account detail panel rendered inside the unified right inspector dock. */
export function QuotaAccountInspectorPanel({
  accountId,
}: {
  readonly accountId: string;
}) {
  const accounts = useWorkspaceStore((s) => s.quotaSnapshot.accounts);
  const busy = useWorkspaceStore((s) => s.quotaSnapshot.operation.busy);
  const selectedAccountId = useWorkspaceStore((s) => s.selectedAccountId);
  const selectedAccountDetail = useWorkspaceStore(
    (s) => s.selectedAccountDetail,
  );
  const isLoading = useWorkspaceStore((s) => s.isLoadingAccountDetail);
  const detailError = useWorkspaceStore((s) => s.accountDetailError);
  const refreshSingleAccount = useWorkspaceStore((s) => s.refreshSingleAccount);
  const clearAccountDetail = useWorkspaceStore((s) => s.clearAccountDetail);

  const displayMode = useNavigationStore((s) => s.quotaDisplayMode);
  const closeQuotaDetail = useNavigationStore((s) => s.closeQuotaDetail);
  const openAdmin = useNavigationStore((s) => s.openAdmin);

  const detail =
    (selectedAccountId === accountId ? selectedAccountDetail : null) ??
    accounts.find((a) => a.accountId === accountId) ??
    null;

  if (!detail) {
    return (
      <div
        data-testid="quota-detail-empty"
        className="rounded-md border border-line bg-surface p-5 text-control text-ink-secondary"
      >
        {isLoading
          ? "正在读取账号详情…"
          : detailError
            ? `无法加载该账号详情：${describeErrorCode(detailError)}`
            : "该账号已不在当前列表中。"}
      </div>
    );
  }

  const subtitle = [
    formatProviderDisplayName(detail.provider, ""),
    detail.plan,
  ]
    .filter(Boolean)
    .join(" · ");

  return (
    <div className="space-y-4">
      <div className="space-y-2.5 border-b border-line pb-3">
        <div className="flex items-center gap-2.5">
          <ProviderIcon provider={detail.provider} size="md" />
          <div className="min-w-0">
            <div
              className="truncate text-ui font-semibold text-ink"
              title={detail.displayName}
            >
              {detail.displayName}
            </div>
            {subtitle ? (
              <div className="truncate text-caption text-ink-muted">
                {subtitle}
              </div>
            ) : null}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <QuotaDetailActions
            detail={detail}
            busy={busy}
            onRefresh={(id) => void refreshSingleAccount(id, true)}
            onManageAuth={(target) => {
              clearAccountDetail();
              closeQuotaDetail();
              openAdmin("accounts", target);
            }}
          />
        </div>
      </div>

      <QuotaDetailBody
        detail={detail}
        displayMode={displayMode}
        detailError={detailError}
      />
    </div>
  );
}

export function QuotaDetailSheet({
  open = true,
  detail,
  displayMode,
  isLoading,
  detailError,
  busy,
  onRefresh,
  onClose,
}: QuotaDetailSheetProps) {
  const lastOpenDetailRef = useRef<AccountDetailDTO | null>(detail);
  if (open && detail) {
    lastOpenDetailRef.current = detail;
  }
  const activeDetail = open ? detail : (detail ?? lastOpenDetailRef.current);

  const headerSubtitle = activeDetail
    ? [formatProviderDisplayName(activeDetail.provider, ""), activeDetail.plan]
        .filter(Boolean)
        .join(" · ")
    : "";

  return (
    <Sheet
      open={open}
      modal={false}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) {
          onClose();
        }
      }}
    >
      <SheetContent
        onInteractOutside={(event) => event.preventDefault()}
        title={
          activeDetail ? (
            <span className="inline-flex min-w-0 items-center gap-2.5">
              <ProviderIcon provider={activeDetail.provider} size="md" />
              <span
                className="truncate"
                aria-label={activeDetail.displayName}
                title={activeDetail.displayName}
              >
                {activeDetail.displayName}
              </span>
            </span>
          ) : (
            "账号详情"
          )
        }
        description={
          headerSubtitle ? (
            <span aria-label={headerSubtitle} title={headerSubtitle}>
              {headerSubtitle}
            </span>
          ) : undefined
        }
        closeLabel="返回列表"
        headerActions={
          activeDetail ? (
            <QuotaDetailActions
              detail={activeDetail}
              busy={busy}
              onRefresh={onRefresh}
              onManageAuth={(target) => {
                onClose();
                useNavigationStore.getState().openAdmin("accounts", target);
              }}
            />
          ) : undefined
        }
      >
        {activeDetail ? (
          <QuotaDetailBody
            detail={activeDetail}
            displayMode={displayMode}
            detailError={detailError}
          />
        ) : (
          <div
            data-testid="quota-detail-empty"
            className="rounded-md border border-line bg-surface p-5 text-control text-ink-secondary"
          >
            {isLoading
              ? "正在读取账号详情…"
              : detailError
                ? `无法加载该账号详情：${describeErrorCode(detailError)}`
                : "该账号已不在当前列表中。"}
          </div>
        )}
      </SheetContent>
    </Sheet>
  );
}

function Section({ title, children }: { title: ReactNode; children: ReactNode }) {
  return (
    <section className="space-y-2.5">
      <h3 className="text-meta font-medium text-ink-muted">{title}</h3>
      {children}
    </section>
  );
}

function DetailRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3 py-1.5">
      <span className="text-ink-muted">{label}</span>
      <span className="text-right text-ink">{children}</span>
    </div>
  );
}

function Timestamp({ iso, testId, empty }: { iso: string; testId: string; empty: string }) {
  return iso ? (
    <time data-testid={testId} dateTime={iso} className="metric-num">
      {formatLocalTimestamp(iso)}
    </time>
  ) : (
    <span data-testid={testId}>{empty}</span>
  );
}

function QuotaDetailBody({
  detail,
  displayMode,
  detailError,
}: {
  detail: AccountDetailDTO;
  displayMode: QuotaDisplayMode;
  detailError: string | null;
}) {
  const showDiagnosticFields = usePreferencesStore((s) => s.showDiagnosticFields);
  const credits = formatCreditsSummary(detail.credits);
  const hasMetrics = detail.metrics.length > 0;
  const hasCreditsData = detail.credits !== null;
  const freshness = formatFreshnessBadge({
    source: detail.source,
    isStale: detail.isStale,
    observedAt: detail.observedAt,
    fetchedAt: detail.fetchedAt,
  });
  const readerLabel = formatReaderChannel(detail.reader);

  return (
    <div className="space-y-6 text-control" data-testid="quota-account-detail-panel">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={STATUS_TONES[classifyAccount(detail)]}>{describeAccountStatus(detail)}</Badge>
        <Badge tone={freshness.isStale ? "warn" : "outline"}>{freshness.label}</Badge>
      </div>

      {detailError ? (
        <div
          role="alert"
          className="rounded-sm border border-danger-line bg-danger-bg px-3 py-2 text-meta text-danger-ink"
        >
          详情读取提示：{describeErrorCode(detailError)}
        </div>
      ) : null}

      <Section title={`额度窗口 · ${detail.windows.length}`}>
        {detail.windows.length === 0 ? (
          <p className="text-ink-muted">暂无额度窗口数据。</p>
        ) : (
          <div className="space-y-4" data-testid="detail-windows-list">
            {detail.windows.map((win) => (
              <div key={win.id} className="space-y-1">
                <ProgressMeter
                  label={localizeWindowTitle(win.title, "额度窗口")}
                  reading={windowDtoToReading(win)}
                  displayMode={displayMode}
                  explicitLimited={windowIsLimited(win)}
                  sublabel={formatWindowResetLabel(win)}
                />
                {showDiagnosticFields ? (
                  <div
                    className="flex flex-wrap gap-x-3 text-caption text-ink-muted metric-num"
                    data-testid="detail-window-diagnostics"
                  >
                    <span>窗口标识：{win.id}</span>
                    <span>
                      窗口时长：{win.durationSeconds !== null ? `${win.durationSeconds}s` : "未知"}
                    </span>
                  </div>
                ) : null}
              </div>
            ))}
          </div>
        )}
        {detail.windows.length > 0 ? (
          <p className="text-meta text-ink-muted">各窗口独立计算，不能相加。</p>
        ) : null}
      </Section>

      {hasMetrics || showDiagnosticFields ? (
        <Section title={`指标 · ${detail.metrics.length}`}>
          {!hasMetrics ? (
            <p className="text-ink-muted">暂无附加指标。</p>
          ) : (
            <div className="grid gap-2 sm:grid-cols-2" data-testid="detail-metrics-list">
              {detail.metrics.map((metric) => (
                <div key={metric.id} className="rounded-sm border border-line bg-subtle/50 px-3 py-2">
                  <div
                    className="truncate text-meta text-ink-secondary"
                    aria-label={metric.label}
                    title={metric.label}
                  >
                    {metric.label || metric.id}
                  </div>
                  <div className="mt-0.5 text-body font-semibold text-ink metric-num">
                    {formatMetricValue(metric)}
                  </div>
                </div>
              ))}
            </div>
          )}
        </Section>
      ) : null}

      {hasCreditsData || showDiagnosticFields ? (
        <Section title="积分">
          <div data-testid="detail-credits-panel" className="space-y-1.5">
            <Badge
              tone={
                credits.kind === "unlimited" || credits.kind === "balance"
                  ? "ok"
                  : credits.kind === "none"
                    ? "warn"
                    : "neutral"
              }
              data-testid="detail-credits-headline"
            >
              {credits.headline}
            </Badge>
            {hasCreditsData ? (
              <p className="text-meta text-ink-muted">积分独立于订阅窗口，按原单位显示。</p>
            ) : null}
            {showDiagnosticFields ? (
              <div className="grid grid-cols-3 gap-2 text-caption text-ink-muted metric-num">
                <span>资格：{credits.hasCreditsLabel}</span>
                <span>限额：{credits.unlimitedLabel}</span>
                <span>余额：{credits.balanceLabel}</span>
              </div>
            ) : null}
          </div>
        </Section>
      ) : null}

      <div data-testid="detail-last-error" className="text-meta">
        <span className="text-ink-muted">最近查询：</span>
        <span className="text-ink-secondary">
          {detail.lastError ? describeErrorCode(detail.lastError.code) : "正常"}
        </span>
        {showDiagnosticFields && detail.lastError ? (
          <div className="mt-0.5 text-caption text-ink-muted">{formatErrorDTO(detail.lastError)}</div>
        ) : null}
      </div>

      <Disclosure title="详情" data-testid="detail-meta-disclosure">
        <div className="divide-y divide-line">
          <DetailRow label="数据来源">
            {detail.source === "passive" ? "被动观察" : "主动查询"}
          </DetailRow>
          <DetailRow label="本机获取时间">
            <Timestamp iso={detail.fetchedAt} testId="detail-fetched-at" empty="无记录" />
          </DetailRow>
          <DetailRow label="上游观察时间">
            <Timestamp iso={detail.observedAt} testId="detail-observed-at" empty="无记录" />
          </DetailRow>
          <DetailRow label="读取方式">
            <span aria-label={readerLabel} title={readerLabel}>
              {readerLabel}
            </span>
          </DetailRow>
          {showDiagnosticFields ? (
            <DetailRow label="读取器标识">
              <span aria-label={detail.reader} title={detail.reader}>
                {detail.reader || "—"}
              </span>
            </DetailRow>
          ) : null}
        </div>
      </Disclosure>
    </div>
  );
}
