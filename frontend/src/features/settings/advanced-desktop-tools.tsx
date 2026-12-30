import { Bell, Compass, Loader2, RefreshCw } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { DesktopNotificationCategory } from "@/lib/bridge-client";
import { formatExactUInt64Raw } from "@/lib/formatters";
import { describeDesktopError, useDesktopStore } from "@/stores/desktop-store";
import { SettingsCard } from "./settings-ui";

function describeNoticeStatus(status: string): {
  headline: string;
  badgeText: string;
  detail: string;
  tone: "ok" | "warn" | "danger";
} {
  switch (status) {
    case "submitted":
      return {
        headline: "已提交到系统通知",
        badgeText: "额度摘要更新 · 已提交",
        detail: "仅表示本机已把固定文案提交给系统通知通道，不代表系统已弹出或已被阅读。",
        tone: "ok",
      };
    case "notificationDenied":
    case "denied":
      return {
        headline: "系统拒绝了通知",
        badgeText: "额度摘要更新 · 已拒绝",
        detail: "可以在系统通知设置中调整权限。",
        tone: "danger",
      };
    default:
      return {
        headline: "通知通道不可用",
        badgeText: "额度摘要更新 · 不可用",
        detail: "当前环境不支持或尚未启用系统通知。",
        tone: "warn",
      };
  }
}

/**
 * 高级与诊断 · 桌面: fixed-category notification test (category + generated correlation ID only,
 * zero free-text input; INV-030) and controlled page-navigation address verification.
 */
export function AdvancedDesktopTools() {
  const desktopHostAvailable = useDesktopStore((s) => s.desktopHostAvailable);
  const desktopState = useDesktopStore((s) => s.desktopState);
  const watermark = useDesktopStore((s) => s.desktopWatermark);
  const lastAppliedNavigation = useDesktopStore((s) => s.lastAppliedNavigation);
  const categoryDraft = useDesktopStore((s) => s.noticeCategoryDraft);
  const correlationUuid = useDesktopStore((s) => s.noticeCorrelationUuid);
  const isSendingNotice = useDesktopStore((s) => s.isSendingNotice);
  const deepLinkDraft = useDesktopStore((s) => s.deepLinkDraft);
  const isHandlingDeepLink = useDesktopStore((s) => s.isHandlingDeepLink);
  const deepLinkError = useDesktopStore((s) => s.deepLinkError);
  const { setNoticeCategoryDraft, regenerateNoticeUuid, sendTestNotification, setDeepLinkDraft, submitDeepLink } =
    useDesktopStore.getState();

  const lastNotice = desktopState.lastNotice;
  const lastNoticeView = lastNotice ? describeNoticeStatus(lastNotice.status) : null;

  return (
    <SettingsCard
      data-testid="advanced-desktop-tools"
      title="桌面与通知诊断"
      description={<span className="metric-num">快照序号 {formatExactUInt64Raw(desktopState.seq).text}</span>}
    >
      <div data-testid="desktop-notification-section" className="space-y-2.5">
        <div className="flex items-center gap-1.5 text-control font-medium text-ink">
          <Bell className="h-3.5 w-3.5 text-accent-strong" aria-hidden="true" />
          通知测试
        </div>
        <p className="text-caption text-ink-muted">只能选择预设分类并附带关联标识，标题和正文由后台服务固定生成。</p>
        <div className="flex flex-wrap items-center gap-2">
          <Select
            value={categoryDraft}
            onValueChange={(value) => setNoticeCategoryDraft(value as DesktopNotificationCategory)}
          >
            <SelectTrigger
              aria-label="本地通知固定分类"
              data-testid="desktop-notice-category-select"
              className="w-60"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="quota">额度摘要更新</SelectItem>
            </SelectContent>
          </Select>
          <span className="inline-flex h-8 items-center gap-1.5 rounded-sm border border-line bg-sunken/70 px-2.5 text-caption text-ink-secondary">
            关联标识
            <span data-testid="desktop-notice-uuid" className="font-mono">
              {correlationUuid}
            </span>
            <button
              type="button"
              onClick={() => regenerateNoticeUuid()}
              data-testid="desktop-regenerate-uuid-btn"
              title="重新生成关联标识"
              aria-label="重新生成关联标识"
              className="inline-flex items-center rounded-xs text-accent-strong transition-colors duration-[var(--dur-fast)] hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
            >
              <RefreshCw className="h-3 w-3" aria-hidden="true" />
            </button>
          </span>
          <Button
            variant="outline"
            size="sm"
            disabled={!desktopHostAvailable || isSendingNotice}
            onClick={() => void sendTestNotification()}
            data-testid="desktop-send-notice-btn"
          >
            {isSendingNotice ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <Bell className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            发送测试通知
          </Button>
        </div>
        {lastNotice && lastNoticeView ? (
          <div data-testid="desktop-notice-result" className="space-y-1 rounded-md border border-line bg-sunken/60 px-3 py-2.5 text-caption">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-semibold text-ink">{lastNoticeView.headline}</span>
              <Badge tone={lastNoticeView.tone}>{lastNoticeView.badgeText}</Badge>
            </div>
            <p className="text-ink-secondary">{lastNoticeView.detail}</p>
            <div className="text-ink-muted metric-num">关联标识：{lastNotice.correlationUuid}</div>
          </div>
        ) : null}
      </div>

      <div className="space-y-2.5 border-t border-line pt-3.5">
        <div className="flex items-center gap-1.5 text-control font-medium text-ink">
          <Compass className="h-3.5 w-3.5 text-accent-strong" aria-hidden="true" />
          页面跳转验证
        </div>
        <p className="text-caption text-ink-muted">仅用于切换应用内页面，不会自动连接、刷新额度或执行任何远端操作。</p>
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <Input
            type="text"
            aria-label="页面跳转地址"
            autoComplete="off"
            spellCheck={false}
            placeholder="cpaquota://open?workspace=quotas"
            value={deepLinkDraft}
            onChange={(e) => setDeepLinkDraft(e.target.value)}
            data-testid="desktop-deeplink-input"
            className="flex-1"
          />
          <Button
            variant="secondary"
            size="sm"
            disabled={!desktopHostAvailable || !deepLinkDraft.trim() || isHandlingDeepLink}
            onClick={() => void submitDeepLink()}
            data-testid="desktop-deeplink-submit-btn"
          >
            {isHandlingDeepLink ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <Compass className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            校验并跳转
          </Button>
        </div>
        {deepLinkError ? (
          <p role="alert" data-testid="desktop-deeplink-error" className="text-caption text-danger-ink">
            地址未通过校验：{describeDesktopError(deepLinkError)}
          </p>
        ) : null}
        {lastAppliedNavigation ? (
          <p data-testid="desktop-last-navigation" className="text-caption text-ink-secondary metric-num">
            最近跳转：目标页面 {lastAppliedNavigation.workspace}
            {lastAppliedNavigation.accountId ? ` · 账号 ${lastAppliedNavigation.accountId}` : ""}
            {lastAppliedNavigation.sessionId ? ` · 会话 ${lastAppliedNavigation.sessionId}` : ""}
          </p>
        ) : null}
      </div>

      {watermark.droppedCount > 0 ? (
        <p data-testid="desktop-dropped-frames" className="text-caption text-ink-muted metric-num">
          已过滤重复帧：{watermark.droppedCount}
        </p>
      ) : null}
    </SettingsCard>
  );
}
