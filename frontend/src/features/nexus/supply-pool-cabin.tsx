import {
  ArrowLeft,
  ArrowRight,
  BarChart3,
  Gauge,
  RefreshCw,
  Users,
} from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { AdminAccountsSection } from "@/features/admin/admin-accounts-section";
import { AdminReadOnlyLockButton } from "@/features/admin/admin-shared";
import { useAdminSectionAutoload } from "@/features/admin/use-admin-section-autoload";
import { QuotaWorkspace } from "@/features/quota/quota-workspace";
import { formatUsdAmount } from "@/lib/formatters";
import { classifyAccount } from "@/lib/quota-sort";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import { useCapStore } from "@/stores/cap-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

export type SupplyPoolSubView = "quota" | "accounts";

export interface SupplyPoolCabinProps {
  readonly defaultSubView?: SupplyPoolSubView;
  readonly isActive?: boolean;
  /** Override live QuotaWorkspace slot for lightweight unit tests. */
  readonly quotaWorkspaceSlot?: ReactNode;
  /** Override live AdminAccountsSection slot for lightweight unit tests. */
  readonly accountsSlot?: ReactNode;
}

/**
 * Unified `额度与账号` workspace: combines account quota monitoring with
 * lightweight in-place authorization management and read-only lock control.
 */
export function SupplyPoolCabin({
  defaultSubView,
  isActive = true,
  quotaWorkspaceSlot,
  accountsSlot,
}: SupplyPoolCabinProps) {
  const adminSection = useNavigationStore((s) => s.adminSection);
  const activeWorkspace = useNavigationStore((s) => s.activeWorkspace);
  const adminInspectAccountName = useNavigationStore(
    (s) => s.adminInspectAccountName,
  );
  const openUsageAndLogs = useNavigationStore((s) => s.openUsageAndLogs);

  const connectionState = useWorkspaceStore((s) => s.connectionSnapshot.state);
  const quotaAccounts = useWorkspaceStore((s) => s.quotaSnapshot.accounts);
  const authFilesCount = useAdminStore((s) => s.snapshot.authFiles.length);
  const hasAdminData = useAdminStore(
    (s) =>
      Boolean(s.snapshot.lastLoadedAt) ||
      s.snapshot.authFiles.length > 0 ||
      s.snapshot.config !== null,
  );
  const costsSnapshot = useCapStore((s) => s.capSnapshot.costs.snapshot);

  const [subView, setSubView] = useState<SupplyPoolSubView>(() => {
    if (adminInspectAccountName) {
      return "accounts";
    }
    if (
      defaultSubView === undefined &&
      activeWorkspace !== "quotas" &&
      adminSection === "accounts"
    ) {
      return "accounts";
    }
    if (activeWorkspace === "admin" && adminSection === "accounts") {
      return "accounts";
    }
    return defaultSubView ?? "quota";
  });

  const prevAdminSectionRef = useRef(adminSection);
  const prevWorkspaceRef = useRef(activeWorkspace);

  useEffect(() => {
    if (adminInspectAccountName) {
      setSubView("accounts");
    }
  }, [adminInspectAccountName]);

  useEffect(() => {
    const sectionChanged = prevAdminSectionRef.current !== adminSection;
    const workspaceBecameAdmin =
      prevWorkspaceRef.current !== "admin" && activeWorkspace === "admin";
    prevAdminSectionRef.current = adminSection;
    prevWorkspaceRef.current = activeWorkspace;

    if (!sectionChanged && !workspaceBecameAdmin) {
      return;
    }
    if (adminSection === "accounts") {
      setSubView("accounts");
    }
  }, [activeWorkspace, adminSection]);

  const accountsVisible = Boolean(isActive && subView === "accounts");
  const accountsAutoload = useAdminSectionAutoload("accounts", accountsVisible);

  const healthSummary = useMemo(() => {
    if (quotaAccounts.length === 0) {
      return "查看各账号配额余量、重置时间与授权状态";
    }
    let normal = 0;
    let low = 0;
    let errors = 0;
    let disabled = 0;
    for (const acc of quotaAccounts) {
      const status = classifyAccount(acc);
      if (status === "normal") normal += 1;
      else if (status === "low") low += 1;
      else if (status === "error") errors += 1;
      else disabled += 1;
    }
    return [
      `共 ${quotaAccounts.length} 个账号`,
      normal > 0 ? `${normal} 个正常` : null,
      low > 0 ? `${low} 个偏低` : null,
      errors > 0 ? `${errors} 个异常` : null,
      disabled > 0 ? `${disabled} 个已停用` : null,
    ]
      .filter(Boolean)
      .join(" · ");
  }, [quotaAccounts]);

  const currentSpendText = useMemo(() => {
    if (!costsSnapshot || costsSnapshot.coverage === "noOverlap") {
      return null;
    }
    const usd = formatUsdAmount(costsSnapshot.summary?.totalUsd);
    return usd.isUnknown ? null : usd.text;
  }, [costsSnapshot]);

  const showLockButton = connectionState === "connected" || hasAdminData;

  return (
    <div data-testid="nexus-cabin-supply" className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3 border-b border-line pb-3">
        <div className="min-w-0 space-y-0.5">
          <div className="flex items-center gap-2">
            <Gauge className="h-4 w-4 text-ink-secondary" aria-hidden="true" />
            <h2 className="text-section font-semibold text-ink">额度与账号</h2>
          </div>
          <p className="text-meta text-ink-muted">{healthSummary}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            data-testid="supply-usage-shortcut-btn"
            onClick={() => openUsageAndLogs("overview")}
          >
            <BarChart3 className="h-3.5 w-3.5" aria-hidden="true" />
            {currentSpendText
              ? `当前花费 ${currentSpendText}`
              : "查看用量与费用"}
            <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>

          {showLockButton ? <AdminReadOnlyLockButton /> : null}

          <Button
            variant={subView === "accounts" ? "secondary" : "outline"}
            size="sm"
            data-testid="supply-toggle-accounts-btn"
            onClick={() =>
              setSubView((prev) => (prev === "accounts" ? "quota" : "accounts"))
            }
          >
            {subView === "accounts" ? (
              <>
                <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
                返回额度列表
              </>
            ) : (
              <>
                <Users className="h-3.5 w-3.5" aria-hidden="true" />
                账号授权管理
                {authFilesCount > 0 ? (
                  <span className="text-caption text-ink-muted metric-num">
                    ({authFilesCount})
                  </span>
                ) : null}
              </>
            )}
          </Button>
        </div>
      </header>

      {subView === "quota" ? (
        <div data-testid="supply-quota-workspace-slot">
          {quotaWorkspaceSlot ?? <QuotaWorkspace embedded />}
        </div>
      ) : (
        <div data-testid="supply-accounts-slot" className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-meta text-ink-secondary">
              {accountsAutoload.isConnected
                ? "管理服务端授权文件、启停状态、优先级与 OAuth 凭证刷新"
                : "连接 CPA 服务后可管理服务端授权账号列表。"}
            </span>
            <Button
              variant="secondary"
              size="xs"
              disabled={
                !accountsAutoload.isConnected ||
                accountsAutoload.isRefreshing ||
                accountsAutoload.mutating
              }
              data-testid="supply-accounts-refresh-btn"
              onClick={accountsAutoload.refresh}
            >
              <RefreshCw
                className={cn(
                  "h-3 w-3",
                  accountsAutoload.isRefreshing && "animate-spin",
                )}
                aria-hidden="true"
              />
              刷新账号列表
            </Button>
          </div>
          {accountsSlot ?? <AdminAccountsSection isVisible={accountsVisible} />}
        </div>
      )}
    </div>
  );
}
