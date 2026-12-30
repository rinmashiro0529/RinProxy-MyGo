import { Badge } from "@/components/ui/badge";
import { Notice } from "@/components/ui/notice";
import { Switch } from "@/components/ui/switch";
import { UNCONNECTED_HOST_RUNTIME_LABEL } from "@/lib/bridge-client";
import { describeDesktopError, useDesktopStore } from "@/stores/desktop-store";
import { SettingRow, SettingsCard, StatusItem, StatusList } from "./settings-ui";

export function describeNotificationPermission(permission: string): {
  label: string;
  tone: "ok" | "neutral" | "warn" | "danger";
} {
  switch (permission) {
    case "granted":
      return { label: "已允许", tone: "ok" };
    case "denied":
      return { label: "已拒绝", tone: "danger" };
    case "unknown":
      return { label: "待确认", tone: "neutral" };
    default:
      return { label: "不可用", tone: "warn" };
  }
}

/**
 * 设置 · 桌面集成: tray / notification status and the widget sharing switch (CONN-05).
 * Turning sharing off clears the shared projection immediately (INV-029).
 */
export function DesktopSection() {
  const desktopHostAvailable = useDesktopStore((s) => s.desktopHostAvailable);
  const desktopState = useDesktopStore((s) => s.desktopState);
  const isUpdatingSharing = useDesktopStore((s) => s.isUpdatingSharing);
  const desktopActionError = useDesktopStore((s) => s.desktopActionError);
  const setSharingEnabled = useDesktopStore((s) => s.setSharingEnabled);

  const permission = describeNotificationPermission(desktopState.notificationPermission);
  const projection = desktopState.sharingEnabled ? desktopState.sharedProjection : null;

  return (
    <div className="space-y-5" data-testid="desktop-integration-card">
      {!desktopHostAvailable ? (
        <Notice tone="warn" data-testid="desktop-host-unavailable" title={UNCONNECTED_HOST_RUNTIME_LABEL}>
          当前是浏览器预览，托盘、系统通知和小组件只在桌面应用中可用。
        </Notice>
      ) : null}

      {desktopActionError ? (
        <Notice
          tone="danger"
          role="alert"
          data-testid="desktop-action-error"
          title={describeDesktopError(desktopActionError)}
        >
          <span className="text-caption opacity-80">错误代码 {desktopActionError}</span>
        </Notice>
      ) : null}

      <SettingsCard title="托盘与通知" description="由系统提供的能力，可在系统设置中调整。">
        <StatusList>
          <StatusItem label="托盘常驻" data-testid="desktop-tray-status">
            {desktopState.trayAvailable ? "可用，关闭窗口后保留在托盘" : "不可用"}
          </StatusItem>
          <StatusItem label="系统通知" data-testid="desktop-notifications-available">
            {desktopState.notificationsAvailable ? "可用" : "不可用"}
          </StatusItem>
          <StatusItem label="通知权限">
            <Badge tone={permission.tone} data-testid="desktop-notification-permission">
              {permission.label}
            </Badge>
          </StatusItem>
        </StatusList>
      </SettingsCard>

      <SettingsCard title="小组件">
        <SettingRow
          label="共享到小组件"
          description="仅共享账号数量，不含邮箱、服务地址或凭据。默认关闭，只保存在内存中。"
          control={
            <Switch
              aria-label="共享到小组件"
              data-testid="desktop-sharing-switch"
              disabled={!desktopHostAvailable || isUpdatingSharing}
              checked={desktopState.sharingEnabled}
              onCheckedChange={(enabled) => void setSharingEnabled(enabled)}
            />
          }
        />
        <div className="rounded-md border border-line bg-sunken/70 px-3.5 py-2.5 text-control">
          {projection ? (
            <div data-testid="desktop-shared-projection" className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-medium text-ok-ink">{projection.label}</span>
              <span data-testid="desktop-shared-account-count" className="metric-num font-medium text-ink">
                账号数：{projection.accountCount}
              </span>
            </div>
          ) : (
            <div data-testid="desktop-shared-cleared" className="text-ink-muted">
              未共享
            </div>
          )}
        </div>
      </SettingsCard>
    </div>
  );
}
