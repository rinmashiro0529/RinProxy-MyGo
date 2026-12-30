import { useMemo } from "react";
import { classifyAccount } from "@/lib/quota-sort";
import { useAdminStore } from "@/stores/admin-store";
import { useSystemStore } from "@/stores/system-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

/** Connection state presented in plain Chinese (no protocol enums in visible copy). */
export function useConnectionStatus() {
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);
  const quotaBusy = useWorkspaceStore((s) => s.quotaSnapshot.operation.busy);
  const isConnected = connectionSnapshot.state === "connected";
  const isConnecting = connectionSnapshot.state === "connecting";

  const label = isConnected ? "已连接" : isConnecting ? "连接中" : "未连接";
  const summary = isConnected
    ? `已连接 · ${connectionSnapshot.serverAddress}`
    : isConnecting
      ? `连接中 · ${connectionSnapshot.candidateAddress || "正在验证"}`
      : "未连接";
  const hostHint = isConnected
    ? connectionSnapshot.serverAddress.replace(/^https?:\/\//i, "")
    : isConnecting
      ? (connectionSnapshot.candidateAddress || "正在验证").replace(
          /^https?:\/\//i,
          "",
        )
      : "点击配置服务";
  const dotClass = connectionSnapshot.tainted
    ? "bg-danger-ink"
    : isConnected
      ? "bg-ok-ink"
      : isConnecting
        ? "bg-active-ink"
        : "bg-ink-faint";

  return {
    connectionSnapshot,
    isConnected,
    isConnecting,
    isSyncing: isConnecting || quotaBusy,
    label,
    summary,
    hostHint,
    dotClass,
  };
}

export function useDesktopCoreLabel(): string {
  const hostMode = useSystemStore((s) => s.mode);
  return hostMode === "connected-host"
    ? "运行中"
    : hostMode === "offline-preview"
      ? "未连接桌面宿主运行时"
      : "正在检测";
}

export function useQuotaAlertSummary() {
  const accounts = useWorkspaceStore((s) => s.quotaSnapshot.accounts);
  return useMemo(() => {
    let errorCount = 0;
    let lowCount = 0;
    for (const acc of accounts) {
      const status = classifyAccount(acc);
      if (status === "error") {
        errorCount += 1;
      } else if (status === "low") {
        lowCount += 1;
      }
    }
    return {
      total: errorCount + lowCount,
      hasError: errorCount > 0,
    };
  }, [accounts]);
}

function hasCooldownSignal(cooldowns: unknown): boolean {
  if (Array.isArray(cooldowns)) {
    return cooldowns.length > 0;
  }
  if (cooldowns !== null && typeof cooldowns === "object") {
    return Object.keys(cooldowns as Record<string, unknown>).length > 0;
  }
  return false;
}

export function useAdminAlertSummary() {
  const authFiles = useAdminStore((s) => s.snapshot.authFiles);
  const sectionErrors = useAdminStore((s) => s.snapshot.sectionErrors);
  return useMemo(() => {
    let errorCount = Object.keys(sectionErrors).length;
    let coolingCount = 0;
    for (const entry of authFiles) {
      const lowerStatus = entry.status.toLowerCase();
      if (
        entry.unavailable ||
        lowerStatus === "error" ||
        lowerStatus === "failed"
      ) {
        errorCount += 1;
      } else if (
        !entry.disabled &&
        (Boolean(entry.nextRetryAfter) ||
          lowerStatus === "cooling" ||
          hasCooldownSignal(entry.cooldowns))
      ) {
        coolingCount += 1;
      }
    }
    return {
      total: errorCount + coolingCount,
      hasError: errorCount > 0,
    };
  }, [authFiles, sectionErrors]);
}
