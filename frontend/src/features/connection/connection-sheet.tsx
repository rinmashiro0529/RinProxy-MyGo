import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Notice } from "@/components/ui/notice";
import { describeErrorCode } from "@/lib/formatters";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { ConnectionConfigForm } from "./connection-form";

/**
 * Quick-connect dialog opened from the sidebar status menu and the Quotas empty state.
 *
 * Strictly returns `null` when `connectionSheetOpen === false` so zero extra
 * `<input>` elements ever exist in the document while the modal is closed.
 */
export function ConnectionSheet() {
  const open = useNavigationStore((s) => s.connectionSheetOpen);
  // The kept-alive settings connection section may already own `#cpa-server-url-input` (even while hidden).
  const settingsConnectionMounted = useNavigationStore(
    (s) => s.visitedWorkspaces.includes("settings") && s.settingsSection === "connection",
  );
  const setConnectionSheetOpen = useNavigationStore((s) => s.setConnectionSheetOpen);

  const hostRuntimeAvailable = useWorkspaceStore((s) => s.hostRuntimeAvailable);
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);
  const connectionActionError = useWorkspaceStore((s) => s.connectionActionError);

  if (!open) {
    return null;
  }

  const effectiveErrorCode = connectionActionError || connectionSnapshot.lastError;

  return (
    <Dialog open={open} onOpenChange={setConnectionSheetOpen}>
      <DialogContent
        data-testid="connection-modal-sheet"
        title="连接 CPA 服务"
        description="连接后即可查看账号额度、用量统计并发起对话。"
        className="w-[min(94vw,34rem)]"
      >
        <div className="space-y-4">
          {!hostRuntimeAvailable ? (
            <Notice tone="warn" title="需要在桌面应用中连接">
              当前是浏览器预览，系统安全窗口只在桌面应用中可用。
            </Notice>
          ) : null}

          {effectiveErrorCode ? (
            <Notice tone="danger" role="alert" title={describeErrorCode(effectiveErrorCode)}>
              <span className="text-caption opacity-80">错误代码 {effectiveErrorCode}</span>
            </Notice>
          ) : null}

          <ConnectionConfigForm
            inputId={settingsConnectionMounted ? "cpa-sheet-server-url-input" : "cpa-server-url-input"}
            testIdPrefix={settingsConnectionMounted ? "sheet-" : ""}
            onSubmitted={() => setConnectionSheetOpen(false)}
          />
        </div>
      </DialogContent>
    </Dialog>
  );
}
