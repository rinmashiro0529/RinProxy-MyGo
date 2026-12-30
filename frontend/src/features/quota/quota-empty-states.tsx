import { AlertTriangle, ArrowRight, FilterX, Inbox, KeyRound, Loader2, Sparkles } from "lucide-react";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { UNCONNECTED_HOST_RUNTIME_LABEL } from "@/lib/bridge-client";
import { useNavigationStore } from "@/stores/navigation-store";

export function QuotaUnconnectedState({ hostRuntimeAvailable }: { hostRuntimeAvailable: boolean }) {
  const openSettings = useNavigationStore((s) => s.openSettings);
  const setConnectionSheetOpen = useNavigationStore((s) => s.setConnectionSheetOpen);
  return (
    <div className="space-y-4">
      {!hostRuntimeAvailable ? (
        <div
          data-testid="quota-host-unavailable"
          className="flex items-start gap-2.5 rounded-md border border-warn-line bg-warn-bg px-4 py-3 text-meta text-warn-ink"
        >
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          <div>
            <div className="font-semibold">{UNCONNECTED_HOST_RUNTIME_LABEL}</div>
            <p className="mt-0.5">当前为浏览器预览，不显示任何账号或额度数据。</p>
          </div>
        </div>
      ) : null}
      <div
        data-testid="quota-unconnected-guide"
        className="rounded-md border border-line bg-surface shadow-raised"
      >
        <EmptyState
          icon={<Sparkles className="h-5 w-5 text-accent-strong" />}
          title="尚未连接 CPA 服务"
          description="连接服务地址并验证管理密钥后，这里会显示各账号的额度窗口与余量提醒。"
          action={
            <>
              <Button
                variant="primary"
                onClick={() => setConnectionSheetOpen(true)}
                data-testid="open-connection-sheet-btn"
              >
                <KeyRound className="h-4 w-4" aria-hidden="true" />
                连接 CPA 服务
              </Button>
              <Button
                variant="secondary"
                onClick={() => openSettings("connection")}
                data-testid="goto-connection-btn"
              >
                前往连接设置
                <ArrowRight className="h-4 w-4" aria-hidden="true" />
              </Button>
            </>
          }
        />
      </div>
    </div>
  );
}

export function QuotaConnectingState({ candidateAddress }: { candidateAddress: string }) {
  const openSettings = useNavigationStore((s) => s.openSettings);
  return (
    <div
      data-testid="quota-connecting-card"
      className="flex flex-col justify-between gap-3 rounded-md border border-line bg-surface px-5 py-4 shadow-raised sm:flex-row sm:items-center"
    >
      <div className="flex items-center gap-3">
        <Loader2 className="h-5 w-5 shrink-0 animate-spin text-accent-strong" aria-hidden="true" />
        <div>
          <div className="text-control font-semibold text-ink">正在连接服务并读取账号列表…</div>
          <div className="mt-0.5 text-meta text-ink-secondary">
            {candidateAddress || "正在恢复已保存的连接"}
          </div>
        </div>
      </div>
      <Button variant="outline" size="sm" onClick={() => openSettings("connection")}>
        查看连接状态
      </Button>
    </div>
  );
}

export function QuotaEmptyInventory() {
  return (
    <div
      data-testid="quota-empty-inventory"
      className="rounded-md border border-line bg-surface"
    >
      <EmptyState
        icon={<Inbox className="h-5 w-5" />}
        title="暂无账号"
        description="请在 CPA 服务端添加账号后再同步。"
      />
    </div>
  );
}

export function QuotaEmptyFiltered({ onReset }: { onReset: () => void }) {
  return (
    <div data-testid="quota-empty-filtered" className="rounded-md border border-line bg-surface">
      <EmptyState
        icon={<FilterX className="h-5 w-5" />}
        title="没有匹配的账号"
        description="调整搜索词或筛选类别即可查看其他账号。"
        action={
          <Button
            variant="secondary"
            size="sm"
            onClick={onReset}
            data-testid="quota-reset-filters-btn"
          >
            显示全部账号
          </Button>
        }
      />
    </div>
  );
}
