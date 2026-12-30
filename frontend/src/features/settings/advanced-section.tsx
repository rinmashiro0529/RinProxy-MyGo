import { Check, Copy } from "lucide-react";
import { type ComponentType, lazy, Suspense, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { formatExactUInt64Raw } from "@/lib/formatters";
import { copyText } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { useDesktopStore } from "@/stores/desktop-store";
import { usePreferencesStore } from "@/stores/preferences-store";
import { useSystemStore } from "@/stores/system-store";
import { toast } from "@/stores/toast-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { AdvancedDesktopTools } from "./advanced-desktop-tools";
import { SettingRow, SettingsCard, StatusItem, StatusList } from "./settings-ui";

/**
 * Dev-only streaming drill. `import.meta.env.DEV` is statically `false` in production,
 * so the dynamic import (and the whole workbench chunk) is dropped from `frontend/dist` (S10).
 */
const DevStreamingWorkbench: ComponentType | null = import.meta.env.DEV
  ? lazy(() => import("../../dev/chat-spike-workbench").then((m) => ({ default: m.ChatSpikeWorkbench })))
  : null;

export function formatDiagnosticConnectionState(state: string): string {
  switch (state) {
    case "connected":
      return "已连接";
    case "connecting":
      return "连接验证中";
    case "unconfigured":
      return "尚未配置";
    default:
      return state ? "未知状态" : "尚未配置";
  }
}

function formatDiagnosticHostMode(mode: string): string {
  switch (mode) {
    case "connected-host":
      return "后台服务运行中";
    case "offline-preview":
      return "浏览器离线预览";
    default:
      return "正在检测";
  }
}

function formatDiagnosticPermission(permission: string): string {
  switch (permission) {
    case "granted":
      return "已允许";
    case "denied":
      return "已拒绝";
    case "unknown":
      return "待确认";
    default:
      return "不可用";
  }
}

/**
 * Builds a strictly redacted runtime summary for troubleshooting.
 * Never includes server URLs, account IDs/emails, secret hints, opaque handles, or tokens.
 */
export function buildRedactedDiagnosticSummary(): string {
  const hostMode = useSystemStore.getState().mode;
  const conn = useWorkspaceStore.getState().connectionSnapshot;
  const inference = useChatStore.getState().inferenceState;
  const desktopStore = useDesktopStore.getState();
  const desktop = desktopStore.desktopState;

  const vaultStatus = conn.tainted
    ? "待确认"
    : conn.isRememberedInVault
      ? "系统保险箱已记住"
      : "仅本次会话";

  return [
    "CPA Quota 诊断摘要（已脱敏）",
    `运行环境: ${formatDiagnosticHostMode(hostMode)}`,
    `连接状态: ${formatDiagnosticConnectionState(conn.state)}`,
    `会话代次: ${formatExactUInt64Raw(conn.epoch).text}`,
    `凭据修订号: ${formatExactUInt64Raw(conn.credentialRevision).text}`,
    `快照序号: ${formatExactUInt64Raw(conn.seq).text}`,
    `凭据保存状态: ${vaultStatus}`,
    `最近连接错误码: ${conn.lastError || "无"}`,
    `对话调用密钥状态: ${inference.bound ? "已设置" : "未设置"} · 模型数 ${inference.models.length} · 思考强度 ${inference.effort || "自动"}`,
    `桌面集成状态: 快照序号 ${formatExactUInt64Raw(desktop.seq).text} · 托盘 ${desktop.trayAvailable ? "可用" : "不可用"} · 通知权限 ${formatDiagnosticPermission(desktop.notificationPermission)} · 小组件共享 ${desktop.sharingEnabled ? "已开启" : "已关闭"} · 已过滤重复帧 ${desktopStore.desktopWatermark.droppedCount}`,
  ].join("\n");
}

function DevWorkbenchCard({ Workbench }: { Workbench: ComponentType }) {
  const [open, setOpen] = useState(false);
  return (
    <SettingsCard title="开发者演练" description="仅开发构建可见：流式乱序帧、未闭合代码块等渲染演练。">
      <SettingRow
        label="显示流式演练工作台"
        control={<Switch aria-label="显示流式演练工作台" checked={open} onCheckedChange={setOpen} />}
      />
      {open ? (
        <Suspense fallback={<p className="text-meta text-ink-muted">正在加载…</p>}>
          <Workbench />
        </Suspense>
      ) : null}
    </SettingsCard>
  );
}

/** 设置 · 高级与诊断: redacted diagnostic snapshot & desktop verification tools. */
export function AdvancedSection() {
  const showDiagnosticFields = usePreferencesStore((s) => s.showDiagnosticFields);
  const updatePreferences = usePreferencesStore((s) => s.update);
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);

  const [copiedSummary, setCopiedSummary] = useState(false);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    },
    [],
  );

  const handleCopySummary = async () => {
    const ok = await copyText(buildRedactedDiagnosticSummary());
    if (!ok) {
      return;
    }
    setCopiedSummary(true);
    toast.success("已复制脱敏诊断摘要");
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      setCopiedSummary(false);
    }, 2000);
  };

  const vaultStatusLabel = connectionSnapshot.tainted
    ? "待确认"
    : connectionSnapshot.isRememberedInVault
      ? "系统保险箱已记住"
      : "仅本次会话";

  return (
    <div className="space-y-5" data-testid="settings-advanced-section">
      <SettingsCard
        title="诊断"
        description="导出运行摘要时自动剔除服务地址、账号标识与所有凭据信息。"
        action={
          <Button
            variant="outline"
            size="sm"
            data-testid="advanced-copy-diagnostics-btn"
            onClick={() => void handleCopySummary()}
          >
            {copiedSummary ? (
              <Check className="h-3.5 w-3.5 text-ok-ink" aria-hidden="true" />
            ) : (
              <Copy className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            {copiedSummary ? "已复制诊断摘要" : "复制诊断摘要（已脱敏）"}
          </Button>
        }
      >
        <SettingRow
          label="显示诊断字段"
          description="在额度详情中显示窗口标识、窗口时长和原始错误代码。"
          control={
            <Switch
              aria-label="显示诊断字段"
              data-testid="advanced-show-diagnostics-switch"
              checked={showDiagnosticFields}
              onCheckedChange={(checked) => updatePreferences({ showDiagnosticFields: checked })}
            />
          }
        />
      </SettingsCard>

      <SettingsCard title="连接会话" description="后台服务的会话代次、凭据修订号与连接状态对照。">
        <StatusList>
          <StatusItem label="会话代次" data-testid="advanced-connection-epoch">
            <span className="metric-num">{formatExactUInt64Raw(connectionSnapshot.epoch).text}</span>
          </StatusItem>
          <StatusItem label="凭据修订号" data-testid="advanced-connection-revision">
            <span className="metric-num">{formatExactUInt64Raw(connectionSnapshot.credentialRevision).text}</span>
          </StatusItem>
          <StatusItem label="快照序号" data-testid="advanced-connection-seq">
            <span className="metric-num">{formatExactUInt64Raw(connectionSnapshot.seq).text}</span>
          </StatusItem>
          <StatusItem label="连接状态" data-testid="advanced-connection-state">
            {formatDiagnosticConnectionState(connectionSnapshot.state)}
          </StatusItem>
          <StatusItem label="凭据存储状态">{vaultStatusLabel}</StatusItem>
        </StatusList>
      </SettingsCard>

      <AdvancedDesktopTools />

      {DevStreamingWorkbench ? <DevWorkbenchCard Workbench={DevStreamingWorkbench} /> : null}
    </div>
  );
}
