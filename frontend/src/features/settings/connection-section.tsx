import { CheckCircle2, KeyRound, Loader2, Trash2 } from "lucide-react";
import { useRef, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Notice } from "@/components/ui/notice";
import { SegmentedControl, type SegmentedOption } from "@/components/ui/segmented-control";
import { ConnectionConfigForm } from "@/features/connection/connection-form";
import type { CapAccessMode } from "@/lib/bridge-client";
import { STATUS_COPY } from "@/lib/copy";
import { describeErrorCode } from "@/lib/formatters";
import { useCapStore } from "@/stores/cap-store";
import { usePreferencesStore } from "@/stores/preferences-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { SettingRow, SettingsCard, StatusItem, StatusList } from "./settings-ui";

const CAP_ACCESS_MODE_LABELS: Readonly<Record<CapAccessMode, string>> = {
  anonymous: "匿名访问",
  managementKey: "服务管理密钥",
};

/** Plain-Chinese connection phase (never the raw enum). */
export function connectionStateLabel(state: string): string {
  if (state === "connected") return STATUS_COPY.connected;
  if (state === "connecting") return STATUS_COPY.connecting;
  return STATUS_COPY.disconnected;
}

function ErrorCode({ code }: { code: string }) {
  const showDiagnosticFields = usePreferencesStore((s) => s.showDiagnosticFields);
  if (!code) {
    return null;
  }
  if (!showDiagnosticFields) {
    return <span className="sr-only">错误代码 {code}</span>;
  }
  return <span className="block text-caption opacity-80">错误代码 {code}</span>;
}

/**
 * Usage data access mode (D9). Switching clears every projection read under the
 * previous mode (INV-013); an anonymous 401/403 never silently upgrades to the management key.
 */
function CapAccessModeCard() {
  const capHostAvailable = useCapStore((s) => s.capHostAvailable);
  const rawMode = useCapStore((s) => s.capSnapshot.accessMode);
  const isSwitching = useCapStore((s) => s.isSwitchingAccessMode);
  const setAccessMode = useCapStore((s) => s.setAccessMode);
  const [switchError, setSwitchError] = useState<string | null>(null);
  const mode: CapAccessMode = rawMode === "managementKey" ? "managementKey" : "anonymous";

  const options: readonly SegmentedOption<CapAccessMode>[] = (["anonymous", "managementKey"] as const).map(
    (value) => ({ value, label: CAP_ACCESS_MODE_LABELS[value], disabled: !capHostAvailable || isSwitching }),
  );

  const handleChange = async (next: CapAccessMode) => {
    if (next === mode || isSwitching) {
      return;
    }
    setSwitchError(null);
    if (!(await setAccessMode(next))) {
      setSwitchError(useCapStore.getState().capActionError ?? "切换未完成，请稍后重试");
    }
  };

  return (
    <SettingsCard
      data-testid="cap-access-mode-card"
      title="用量数据访问方式"
      description="匿名访问只能读取公开统计；使用服务管理密钥可读取完整用量与费用。"
      action={
        <Badge tone={mode === "managementKey" ? "active" : "outline"} data-testid="cap-access-mode-badge">
          {mode === "managementKey" ? "服务管理密钥访问" : "匿名访问"}
        </Badge>
      }
    >
      <SegmentedControl
        ariaLabel="用量统计访问方式"
        layoutId="settings-cap-access-mode-pill"
        options={options}
        value={mode}
        onValueChange={(next) => void handleChange(next)}
      />
      <p className="text-caption text-ink-muted">
        切换后会清空已读取的用量数据；匿名读取被拒绝时不会自动改用服务管理密钥。
      </p>
      {switchError ? (
        <p role="alert" data-testid="cap-access-mode-error" className="text-caption text-danger-ink">
          {switchError}
        </p>
      ) : null}
    </SettingsCard>
  );
}

/** 设置 · 连接: server address, management key, remember, access mode and the danger zone. */
export function ConnectionSection() {
  const hostRuntimeAvailable = useWorkspaceStore((s) => s.hostRuntimeAvailable);
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);
  const serverDraft = useWorkspaceStore((s) => s.serverDraft);
  const isForgetting = useWorkspaceStore((s) => s.isForgetting);
  const connectionActionError = useWorkspaceStore((s) => s.connectionActionError);
  const restoreFailure = useWorkspaceStore((s) => s.restoreFailure);
  const promptManagementKey = useWorkspaceStore((s) => s.promptManagementKey);
  const forgetConnection = useWorkspaceStore((s) => s.forgetConnection);

  const [forgetConfirmOpen, setForgetConfirmOpen] = useState(false);
  const serverInputRef = useRef<HTMLInputElement>(null);

  const { state } = connectionSnapshot;
  const effectiveErrorCode = connectionActionError || connectionSnapshot.lastError;
  const isSwitchFailureWhileConnected = state === "connected" && Boolean(effectiveErrorCode);
  const canForget =
    state !== "unconfigured" ||
    connectionSnapshot.isRememberedInVault ||
    connectionSnapshot.tainted ||
    Boolean(restoreFailure) ||
    Boolean(connectionSnapshot.lastError);

  const storageStatusLabel = connectionSnapshot.tainted
    ? "上次保存未完成，状态待确认"
    : state === "connected" || connectionSnapshot.serverAddress
      ? connectionSnapshot.isRememberedInVault
        ? "已保存在系统凭据保险箱"
        : "仅本次使用，未保存"
      : state === "connecting"
        ? "验证完成后确认"
        : "尚未保存";

  const handleRestoreReprompt = async () => {
    serverInputRef.current?.focus();
    if (serverDraft.trim()) {
      await promptManagementKey();
    }
  };

  const handleConfirmForget = async () => {
    setForgetConfirmOpen(false);
    await forgetConnection();
  };

  return (
    <div className="space-y-5" data-testid="settings-connection-section">
      {!hostRuntimeAvailable ? (
        <Notice tone="warn" data-testid="connection-host-unavailable" title="需要在桌面应用中连接">
          当前是浏览器预览，系统安全窗口和凭据保险箱不可用，界面不会显示虚构的连接状态。
        </Notice>
      ) : null}

      {connectionSnapshot.tainted ? (
        <Notice tone="danger" shield role="alert" data-testid="connection-tainted-alert" title="本机保存的凭据需要确认">
          上次保存或回滚没有确认完成。请重新输入服务管理密钥覆盖，或在下方危险区忘记此连接。
        </Notice>
      ) : null}

      {restoreFailure ? (
        <Notice
          tone="warn"
          role="alert"
          data-testid="restore-error-banner"
          title="未能恢复已保存的连接"
          action={
            <Button
              variant="outline"
              size="sm"
              onClick={() => void handleRestoreReprompt()}
              data-testid="restore-reprompt-btn"
            >
              <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
              重新输入服务管理密钥
            </Button>
          }
        >
          {restoreFailure.description}。请确认服务地址后重新输入服务管理密钥。
          <ErrorCode code={restoreFailure.code} />
        </Notice>
      ) : null}

      {isSwitchFailureWhileConnected ? (
        <Notice
          tone="danger"
          role="alert"
          data-testid="switch-server-failed-alert"
          title={`切换未完成：${describeErrorCode(effectiveErrorCode)}`}
        >
          新地址或密钥没有通过验证。已保留旧连接（{connectionSnapshot.serverAddress}）和旧额度数据，当前连接不受影响。
          <ErrorCode code={effectiveErrorCode} />
        </Notice>
      ) : effectiveErrorCode && !restoreFailure ? (
        <Notice
          tone="danger"
          role="alert"
          data-testid="connection-error-alert"
          title={`连接未完成：${describeErrorCode(effectiveErrorCode)}`}
        >
          <ErrorCode code={effectiveErrorCode} />
        </Notice>
      ) : null}

      <SettingsCard
        data-testid="connection-state-card"
        title="当前连接"
        description="新地址验证通过后才会切换，失败不会覆盖现有的账号和额度。"
        action={
          <Badge
            tone={state === "connected" ? "ok" : state === "connecting" ? "active" : "neutral"}
            data-testid="connection-state-badge"
          >
            {connectionStateLabel(state)}
          </Badge>
        }
      >
        <StatusList>
          <StatusItem
            label="服务地址"
            data-testid={state === "connected" ? "connected-server-address" : undefined}
          >
            {connectionSnapshot.serverAddress || "尚未配置"}
          </StatusItem>
          <StatusItem label="凭据">
            <span className="inline-flex items-center gap-1.5">
              {state === "connected" && connectionSnapshot.isRememberedInVault ? (
                <CheckCircle2 className="h-3.5 w-3.5 text-ok-ink" aria-hidden="true" />
              ) : null}
              {storageStatusLabel}
            </span>
          </StatusItem>
        </StatusList>
        {state === "connecting" ? (
          <p className="flex items-center gap-2 text-meta text-ink-secondary">
            <Loader2 className="h-3.5 w-3.5 animate-spin text-accent-strong" aria-hidden="true" />
            正在验证 {connectionSnapshot.candidateAddress || serverDraft || "新地址"}
          </p>
        ) : null}
      </SettingsCard>

      <SettingsCard title="服务地址与密钥">
        <ConnectionConfigForm inputId="cpa-server-url-input" inputRef={serverInputRef} />
      </SettingsCard>

      <CapAccessModeCard />

      <SettingsCard tone="danger" title="危险区" data-testid="connection-danger-zone">
        <SettingRow
          label="忘记此连接"
          description="移除本机保存的服务管理密钥，并清空本次的账号与额度数据。对话记录不受影响。"
          control={
            <Button
              variant="danger-outline"
              size="sm"
              disabled={!canForget || isForgetting}
              onClick={() => setForgetConfirmOpen(true)}
              data-testid="forget-connection-btn"
            >
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
              忘记连接
            </Button>
          }
        />
      </SettingsCard>

      <Dialog open={forgetConfirmOpen} onOpenChange={setForgetConfirmOpen}>
        <DialogContent
          title="确认忘记此连接？"
          description="将忘记此连接的服务管理密钥和对话调用密钥，并清空当前账号与额度视图；不会删除聊天记录或搜索密钥。"
        >
          <div className="space-y-4 text-control">
            <p className="text-ink-secondary">
              本地对话记录不会被删除；远端监控服务中仍在运行的会话也不会被关闭。
            </p>
            <div className="flex items-center justify-end gap-2">
              <Button variant="outline" size="sm" onClick={() => setForgetConfirmOpen(false)}>
                取消
              </Button>
              <Button
                variant="danger"
                size="sm"
                onClick={() => void handleConfirmForget()}
                data-testid="confirm-forget-connection-btn"
              >
                确认忘记
              </Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
