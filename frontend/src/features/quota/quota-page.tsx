import { AlertTriangle, XCircle } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import type { QuotaOperationDTO } from "@/bindings/system";
import { formatProviderDisplayName } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { hasOmniInspectorDock } from "@/features/admin/admin-shared";
import {
  registerInspectorEntityRenderer,
  useInspectorStore,
} from "@/features/inspector/inspector-store";
import { DocumentPage } from "@/layouts/page-templates";
import { describeErrorCode, formatReaderChannel, presentErrorNotice } from "@/lib/formatters";
import { matchesInferredProvider } from "@/lib/model-provider";
import { accountHasSnapshot, classifyAccount, sortAccountsForDisplay } from "@/lib/quota-sort";
import { useNavigationStore } from "@/stores/navigation-store";
import { toast } from "@/stores/toast-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { QuotaCard } from "./quota-card";
import {
  QuotaAccountInspectorPanel,
  QuotaDetailSheet,
} from "./quota-detail-sheet";
import {
  QuotaConnectingState,
  QuotaEmptyFiltered,
  QuotaEmptyInventory,
  QuotaUnconnectedState,
} from "./quota-empty-states";
import { QuotaListRow } from "./quota-list-row";
import {
  type AccountFilterCategory,
  matchesAccountCategory,
  QuotaSyncProgress,
  QuotaToolbar,
} from "./quota-toolbar";

function announceSyncResult(op: QuotaOperationDTO): void {
  const parts = [`已同步 ${op.succeeded} 个账号`];
  if (op.skipped > 0) parts.push(`跳过 ${op.skipped} 个`);
  if (op.failed > 0) parts.push(`${op.failed} 个失败`);
  const summary = parts.join("，");
  if (op.phase === "cancelled") {
    toast.info(`已取消同步 · ${summary}`);
  } else if (op.phase === "failed") {
    toast.error(`同步未完成 · ${summary}`);
  } else if (op.failed > 0) {
    toast.error(summary);
  } else {
    toast.success(summary);
  }
}

/** Fires one toast per busy → idle transition of the Go-owned refresh operation. */
function useSyncResultToast(operation: QuotaOperationDTO): void {
  const wasBusy = useRef(operation.busy);
  useEffect(() => {
    const previous = wasBusy.current;
    wasBusy.current = operation.busy;
    if (previous && !operation.busy) {
      announceSyncResult(operation);
    }
  }, [operation]);
}

export interface QuotaPageProps {
  readonly embedded?: boolean;
}

export function QuotaPage({ embedded = false }: QuotaPageProps = {}) {
  const detailAccountId = useNavigationStore((s) => s.quotaDetailAccountId);
  const openQuotaDetail = useNavigationStore((s) => s.openQuotaDetail);
  const closeQuotaDetail = useNavigationStore((s) => s.closeQuotaDetail);
  const quotaPresetSearch = useNavigationStore((s) => s.quotaPresetSearch);
  const clearQuotaPresetSearch = useNavigationStore((s) => s.clearQuotaPresetSearch);
  // Kept-alive while hidden: the portal-rendered inspector and detail requests run only on this page.
  const isActiveWorkspace = useNavigationStore(
    (s) =>
      s.activeWorkspace === "quotas" ||
      (s.activeLens === "nexus" && s.nexusCabin === "pool"),
  );
  const setConnectionSheetOpen = useNavigationStore((s) => s.setConnectionSheetOpen);
  const quotaDisplayMode = useNavigationStore((s) => s.quotaDisplayMode);
  const quotaView = useNavigationStore((s) => s.quotaView);

  const hostRuntimeAvailable = useWorkspaceStore((s) => s.hostRuntimeAvailable);
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);
  const quotaSnapshot = useWorkspaceStore((s) => s.quotaSnapshot);
  const quotaActionError = useWorkspaceStore((s) => s.quotaActionError);
  const refreshingAccountId = useWorkspaceStore((s) => s.refreshingAccountId);
  const selectedAccountId = useWorkspaceStore((s) => s.selectedAccountId);
  const selectedAccountDetail = useWorkspaceStore((s) => s.selectedAccountDetail);
  const isLoadingAccountDetail = useWorkspaceStore((s) => s.isLoadingAccountDetail);
  const accountDetailError = useWorkspaceStore((s) => s.accountDetailError);
  const refreshAllQuota = useWorkspaceStore((s) => s.refreshAllQuota);
  const refreshSingleAccount = useWorkspaceStore((s) => s.refreshSingleAccount);
  const cancelActiveRefresh = useWorkspaceStore((s) => s.cancelActiveRefresh);
  const loadAccountDetail = useWorkspaceStore((s) => s.loadAccountDetail);
  const clearAccountDetail = useWorkspaceStore((s) => s.clearAccountDetail);

  const [searchQuery, setSearchQuery] = useState("");
  const [category, setCategory] = useState<AccountFilterCategory>("all");
  const [dockMounted, setDockMounted] = useState(() => hasOmniInspectorDock());

  const inspectorOpen = useInspectorStore((s) => s.open);
  const inspectorTop = useInspectorStore(
    (s) => s.stack[s.stack.length - 1] ?? null,
  );
  const openedDockIdRef = useRef<string | null>(null);

  const { accounts, operation } = quotaSnapshot;
  useSyncResultToast(operation);

  useEffect(() => {
    setDockMounted(hasOmniInspectorDock());
    return registerInspectorEntityRenderer("quota-account", (id) => (
      <QuotaAccountInspectorPanel accountId={id} />
    ));
  }, []);

  useEffect(() => {
    if (isActiveWorkspace && quotaPresetSearch) {
      setSearchQuery(quotaPresetSearch);
      setCategory("all");
      clearQuotaPresetSearch();
    }
  }, [isActiveWorkspace, quotaPresetSearch, clearQuotaPresetSearch]);

  const detailExistsInSnapshot = useMemo(
    () =>
      detailAccountId !== null &&
      accounts.some((acc) => acc.accountId === detailAccountId),
    [accounts, detailAccountId],
  );

  useEffect(() => {
    if (
      isActiveWorkspace &&
      detailAccountId &&
      detailExistsInSnapshot &&
      selectedAccountId !== detailAccountId
    ) {
      void loadAccountDetail(detailAccountId);
    }
  }, [
    isActiveWorkspace,
    detailAccountId,
    detailExistsInSnapshot,
    selectedAccountId,
    loadAccountDetail,
  ]);

  const stats = useMemo(() => {
    let low = 0;
    let errors = 0;
    let snapshots = 0;
    for (const acc of accounts) {
      const status = classifyAccount(acc);
      if (status === "low") low += 1;
      if (status === "error") errors += 1;
      if (accountHasSnapshot(acc)) snapshots += 1;
    }
    return { low, errors, snapshots };
  }, [accounts]);

  const visibleAccounts = useMemo(() => {
    const query = searchQuery.trim().toLowerCase();
    const inferredChannel =
      query === "codex" || query === "claude" || query === "gemini" ? query : null;
    return sortAccountsForDisplay(
      accounts.filter(
        (acc) =>
          matchesAccountCategory(acc, category) &&
          (!query ||
            (inferredChannel !== null &&
              matchesInferredProvider(acc.provider, inferredChannel)) ||
            [
              acc.displayName,
              acc.provider,
              formatProviderDisplayName(acc.provider, ""),
              acc.plan,
              formatReaderChannel(acc.reader),
            ].some((field) => field.toLowerCase().includes(query))),
      ),
    );
  }, [accounts, category, searchQuery]);

  const handleOpenDetail = (accountId: string) => {
    const targetAccount = accounts.find((acc) => acc.accountId === accountId);
    if (isActiveWorkspace && targetAccount) {
      void loadAccountDetail(accountId);
    } else if (!targetAccount) {
      clearAccountDetail();
    }
    openQuotaDetail(accountId);
    if (hasOmniInspectorDock()) {
      setDockMounted(true);
      openedDockIdRef.current = accountId;
      const subtitle = targetAccount
        ? [formatProviderDisplayName(targetAccount.provider, ""), targetAccount.plan]
            .filter(Boolean)
            .join(" · ")
        : undefined;
      useInspectorStore.getState().openWithEntry({
        level: "entity",
        entityKind: "quota-account",
        id: accountId,
        title: targetAccount?.displayName || "账号详情",
        subtitle,
      });
    }
  };
  const handleCloseDetail = () => {
    openedDockIdRef.current = null;
    clearAccountDetail();
    closeQuotaDetail();
  };

  useEffect(() => {
    if (!isActiveWorkspace || !hasOmniInspectorDock()) {
      return;
    }
    if (!detailAccountId) {
      openedDockIdRef.current = null;
      return;
    }
    if (openedDockIdRef.current !== detailAccountId) {
      setDockMounted(true);
      openedDockIdRef.current = detailAccountId;
      const targetAccount = accounts.find((a) => a.accountId === detailAccountId);
      const subtitle = targetAccount
        ? [formatProviderDisplayName(targetAccount.provider, ""), targetAccount.plan]
            .filter(Boolean)
            .join(" · ")
        : undefined;
      useInspectorStore.getState().openWithEntry({
        level: "entity",
        entityKind: "quota-account",
        id: detailAccountId,
        title: targetAccount?.displayName || "账号详情",
        subtitle,
      });
    }
  }, [accounts, detailAccountId, isActiveWorkspace]);

  useEffect(() => {
    if (!openedDockIdRef.current) {
      return;
    }
    const live = useInspectorStore.getState();
    const liveTop = live.stack[live.stack.length - 1] ?? null;
    const stillShowingQuota =
      live.open &&
      liveTop?.level === "entity" &&
      liveTop.entityKind === "quota-account" &&
      liveTop.id === openedDockIdRef.current;
    if (!stillShowingQuota) {
      openedDockIdRef.current = null;
      clearAccountDetail();
      closeQuotaDetail();
    }
  }, [clearAccountDetail, closeQuotaDetail, inspectorOpen, inspectorTop]);
  const handleRefreshAccount = (accountId: string) => {
    void refreshSingleAccount(accountId, true);
  };
  const resetFilters = () => {
    setSearchQuery("");
    setCategory("all");
  };

  const isUnconnected = connectionSnapshot.state === "unconfigured" && !quotaSnapshot.loaded;
  const isConnecting =
    connectionSnapshot.state === "connecting" &&
    !quotaSnapshot.loaded &&
    !connectionSnapshot.serverAddress;
  const showContent = !isUnconnected && !isConnecting;

  const summary =
    showContent && accounts.length > 0
      ? [
          `${accounts.length} 个账号`,
          stats.low > 0 ? `${stats.low} 个偏低` : null,
          stats.errors > 0 ? `${stats.errors} 个异常` : null,
        ]
          .filter(Boolean)
          .join(" · ")
      : undefined;

  const errorNotice = presentErrorNotice(quotaSnapshot.lastError ?? quotaActionError, {
    hasPreservedSnapshot: stats.snapshots > 0,
  });

  const activeDetail = detailAccountId
    ? ((selectedAccountId === detailAccountId ? selectedAccountDetail : null) ??
      accounts.find((a) => a.accountId === detailAccountId) ??
      null)
    : null;

  const itemProps = (accountId: string) => ({
    displayMode: quotaDisplayMode,
    selected: detailAccountId === accountId,
    busy: operation.busy,
    refreshing: refreshingAccountId === accountId,
    onOpenDetail: handleOpenDetail,
    onRefresh: handleRefreshAccount,
  });

  const toolbar = showContent ? (
    <QuotaToolbar
      showAccountControls={accounts.length > 0}
      searchQuery={searchQuery}
      onSearchChange={setSearchQuery}
      category={category}
      onCategoryChange={setCategory}
      busy={operation.busy}
      onSync={(force) => void refreshAllQuota(force)}
    />
  ) : undefined;

  const content = (
    <div
      data-testid="quota-page"
      data-quota-view={quotaView}
      data-embedded={embedded ? "true" : undefined}
    >
      {isUnconnected ? (
        <QuotaUnconnectedState hostRuntimeAvailable={hostRuntimeAvailable} />
      ) : isConnecting ? (
        <QuotaConnectingState candidateAddress={connectionSnapshot.candidateAddress} />
      ) : (
        <>
          {operation.busy ? (
            <QuotaSyncProgress
              operation={operation}
              onCancel={() => void cancelActiveRefresh()}
            />
          ) : null}

          {quotaSnapshot.capabilityWarning ? (
            <div
              data-testid="quota-capability-warning"
              className="mb-4 flex items-start gap-2.5 rounded-md border border-warn-line bg-warn-bg px-4 py-2.5 text-meta text-warn-ink"
            >
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
              <div>
                <div className="font-semibold">部分插件读取受限，其他账号不受影响</div>
                <div className="mt-0.5">
                  {describeErrorCode(quotaSnapshot.capabilityWarning.code)}
                </div>
              </div>
            </div>
          ) : null}

          {errorNotice ? (
            <div
              role="alert"
              data-testid="quota-last-error"
              className="mb-4 flex items-start justify-between gap-3 rounded-md border border-danger-line bg-danger-bg px-4 py-2.5 text-meta text-danger-ink"
            >
              <div className="flex items-start gap-2.5">
                <XCircle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                <div className="space-y-0.5">
                  <div className="font-semibold">{errorNotice.title}</div>
                  <div>{errorNotice.summary}</div>
                  <div>{errorNotice.recoveryAdvice}</div>
                  <span className="sr-only">{errorNotice.rawDetail}</span>
                </div>
              </div>
              {errorNotice.isManagementBlocking ? (
                <Button
                  variant="outline"
                  size="xs"
                  onClick={() => setConnectionSheetOpen(true)}
                  className="shrink-0"
                >
                  更新密钥
                </Button>
              ) : null}
            </div>
          ) : null}

          {accounts.length === 0 ? (
            <QuotaEmptyInventory />
          ) : visibleAccounts.length === 0 ? (
            <QuotaEmptyFiltered onReset={resetFilters} />
          ) : quotaView === "cards" ? (
            <div
              className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3"
              data-testid="quota-accounts-grid"
            >
              {visibleAccounts.map((account) => (
                <QuotaCard
                  key={account.accountId}
                  account={account}
                  {...itemProps(account.accountId)}
                />
              ))}
            </div>
          ) : (
            <div
              className="divide-y divide-line overflow-hidden rounded-md border border-line bg-surface"
              data-testid="quota-accounts-list"
            >
              {visibleAccounts.map((account) => (
                <QuotaListRow
                  key={account.accountId}
                  account={account}
                  {...itemProps(account.accountId)}
                />
              ))}
            </div>
          )}
        </>
      )}
    </div>
  );

  const detailSheet = (
    <QuotaDetailSheet
      open={Boolean(detailAccountId && isActiveWorkspace && !dockMounted)}
      detail={activeDetail}
      displayMode={quotaDisplayMode}
      isLoading={isLoadingAccountDetail}
      detailError={accountDetailError}
      busy={operation.busy}
      onRefresh={handleRefreshAccount}
      onClose={handleCloseDetail}
    />
  );

  if (embedded) {
    return (
      <div className="space-y-4">
        {toolbar ? (
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
            {summary ? (
              <p className="text-meta font-medium text-ink-secondary">
                {summary}
              </p>
            ) : (
              <span />
            )}
            <div className="flex w-full min-w-0 flex-wrap items-center gap-2 md:w-auto md:justify-end">
              {toolbar}
            </div>
          </div>
        ) : null}
        {content}
        {detailSheet}
      </div>
    );
  }

  return (
    <DocumentPage title="额度" description={summary} actions={toolbar}>
      {content}
      {detailSheet}
    </DocumentPage>
  );
}
