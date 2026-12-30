import {
  ChevronDown,
  Copy,
  Eye,
  EyeOff,
  GitBranch,
  KeyRound,
  Link2,
  Radio,
  RefreshCw,
  Search,
  Server,
  Settings,
} from "lucide-react";
import { isMyGo } from "mygo-runtime";
import { flushSync } from "react-dom";
import { DesktopService } from "@/bindings/system";
import { BrandMark } from "@/components/brand-mark";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { IconButton } from "@/components/ui/icon-button";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import {
  useConnectionStatus,
  useDesktopCoreLabel,
} from "@/layouts/connection-status";
import { getDesktopBridgeClient } from "@/lib/bridge-client";
import { shortcutLabel } from "@/lib/shortcuts";
import { cn, copyText } from "@/lib/utils";
import { useDesktopStore } from "@/stores/desktop-store";
import { useFleetStore } from "@/stores/fleet-store";
import {
  type ActiveLens,
  useNavigationStore,
} from "@/stores/navigation-store";
import { useSystemStore } from "@/stores/system-store";
import { toast } from "@/stores/toast-store";

const LENS_OPTIONS: readonly SegmentedOption<ActiveLens>[] = [
  { value: "studio", label: "对话" },
  { value: "nexus", label: "控制台" },
];

type DocumentWithViewTransition = Document & {
  startViewTransition?: (callback: () => void) => { finished?: Promise<void> };
};

function prefersReducedMotion(): boolean {
  if (
    typeof window === "undefined" ||
    typeof window.matchMedia !== "function"
  ) {
    return false;
  }
  try {
    return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  } catch {
    return false;
  }
}

/**
 * Executes a `对话 <-> 控制台` mode transition through Chromium's native
 * `document.startViewTransition` (`140ms var(--ease-snappy)` cross-dissolve on
 * `.stage-view-transition` while `.native-top-shell` & `.native-left-rail` stay
 * pinned via `view-transition-name: none`). Degrades cleanly to zero-delay
 * synchronous update when `startViewTransition` is absent or reduced motion is on.
 */
export function runStageViewTransition(update: () => void): void {
  if (
    typeof document === "undefined" ||
    prefersReducedMotion() ||
    typeof (document as DocumentWithViewTransition).startViewTransition !==
      "function"
  ) {
    update();
    return;
  }
  try {
    (document as DocumentWithViewTransition).startViewTransition!(() => {
      flushSync(update);
    });
  } catch {
    update();
  }
}

function invokePrivacyShieldBridge(enabled: boolean): void {
  const desktopPort = getDesktopBridgeClient();
  if (desktopPort.isAvailable() && typeof desktopPort.setPrivacyShield === "function") {
    void useDesktopStore.getState().setPrivacyShield(enabled);
    return;
  }
  if (!isMyGo()) {
    return;
  }
  try {
    void Promise.resolve(DesktopService.setPrivacyShield(enabled)).catch(() => {});
  } catch {
    // Offline preview / older desktop runtime: DOM masking still applies cleanly.
  }
}

function formatLocalProxyLabel(listenAddr: string): string {
  const colonIdx = listenAddr.lastIndexOf(":");
  if (colonIdx >= 0 && colonIdx < listenAddr.length - 1) {
    const port = listenAddr.slice(colonIdx + 1).trim();
    if (port) {
      return `本机代理 :${port}`;
    }
  }
  return `本机代理 ${listenAddr}`;
}

function buildLocalProxyUrl(listenAddr: string): string {
  if (/^https?:\/\//i.test(listenAddr)) {
    return listenAddr;
  }
  if (listenAddr.startsWith(":")) {
    return `http://127.0.0.1${listenAddr}`;
  }
  return `http://${listenAddr}`;
}

function extractShortHost(rawAddress: string): string {
  const trimmed = rawAddress.trim();
  if (!trimmed) {
    return "";
  }
  try {
    return new URL(trimmed).host;
  } catch {
    return trimmed.replace(/^https?:\/\//i, "").split("/")[0] ?? "";
  }
}

function LocalProxyCapsule() {
  const gatewayStatus = useFleetStore((s) => s.gatewayStatus);
  const listenAddr = (gatewayStatus?.listenAddr ?? "").trim();
  if (!listenAddr) {
    return null;
  }

  const ready = Boolean(gatewayStatus?.ready);
  const pillLabel = formatLocalProxyLabel(listenAddr);
  const proxyUrl = buildLocalProxyUrl(listenAddr);

  const handleCopyAddress = () => {
    void copyText(proxyUrl).then((ok) => {
      if (ok) {
        toast.success("已复制本机代理地址");
      }
    });
  };

  const handleManageLocalProxy = () => {
    const nav = useNavigationStore.getState();
    if (nav.activeLens === "studio") {
      runStageViewTransition(() => {
        nav.openLocalProxy("quickstart");
      });
      return;
    }
    nav.openLocalProxy("quickstart");
  };

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          data-no-drag="true"
          data-testid="topbar-local-proxy-pill"
          aria-label={pillLabel}
          title={`${pillLabel} · ${ready ? "运行中" : "未就绪"}`}
          className="inline-flex h-7 max-w-[13rem] select-none items-center gap-1.5 rounded-full border border-line bg-surface px-2.5 text-meta font-medium text-ink transition-colors duration-[var(--dur-fast)] hover:bg-hover/75 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
        >
          <span
            className={cn(
              "h-2 w-2 shrink-0 rounded-full",
              ready ? "bg-ok-ink" : "bg-ink-faint",
            )}
            aria-hidden="true"
          />
          <span className="truncate metric-num">{pillLabel}</span>
          <ChevronDown
            className="h-3 w-3 shrink-0 opacity-70"
            aria-hidden="true"
          />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-72">
        <DropdownMenuItem
          data-testid="local-proxy-menu-copy"
          onSelect={handleCopyAddress}
        >
          <Copy className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span className="truncate">{`复制代理地址 (${proxyUrl})`}</span>
        </DropdownMenuItem>
        <DropdownMenuItem
          data-testid="local-proxy-menu-manage"
          onSelect={handleManageLocalProxy}
        >
          <GitBranch className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>管理本机代理与密钥</span>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function ServiceConnectionCapsule() {
  const openSettings = useNavigationStore((s) => s.openSettings);
  const setConnectionSheetOpen = useNavigationStore(
    (s) => s.setConnectionSheetOpen,
  );
  const privacyShieldEnabled = useNavigationStore((s) => s.privacyShieldEnabled);

  const isProbing = useSystemStore((s) => s.isProbing);
  const refreshHealth = useSystemStore((s) => s.refreshHealth);

  const desktopCoreLabel = useDesktopCoreLabel();
  const {
    connectionSnapshot,
    isConnected,
    isConnecting,
    isSyncing,
    label,
    summary,
    dotClass: connectionDotClass,
  } = useConnectionStatus();

  const shortHost = isConnected
    ? extractShortHost(connectionSnapshot.serverAddress)
    : "";

  const capsuleVisibleText = isConnected
    ? privacyShieldEnabled || !shortHost
      ? "CPA 服务 · 已连接"
      : `CPA 服务 · ${shortHost}`
    : isConnecting
      ? "连接中…"
      : "未连接服务";

  const safeSummary = privacyShieldEnabled ? label : summary;

  const maskedServerAddress = privacyShieldEnabled
    ? "••••@••••"
    : connectionSnapshot.serverAddress ||
      connectionSnapshot.candidateAddress ||
      "尚未配置";

  const handleOpenServerManage = () => {
    const nav = useNavigationStore.getState();
    if (nav.activeLens === "studio") {
      runStageViewTransition(() => {
        nav.openServerManage("overview");
      });
      return;
    }
    nav.openServerManage("overview");
  };

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          data-no-drag="true"
          data-testid="shell-connection-badge"
          data-epoch={connectionSnapshot.epoch}
          aria-label={`服务状态：${label}`}
          title={safeSummary}
          className="inline-flex h-7 max-w-[15rem] select-none items-center gap-1.5 rounded-full border border-line bg-surface px-2.5 text-meta font-medium text-ink transition-colors duration-[var(--dur-fast)] hover:bg-hover/75 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
        >
          <span
            className={cn(
              "h-2 w-2 shrink-0 rounded-full",
              connectionDotClass,
              isSyncing && "animate-pulse",
            )}
            aria-hidden="true"
          />
          <Server className="h-3 w-3 shrink-0 text-ink-muted" aria-hidden="true" />
          <span className="truncate">{capsuleVisibleText}</span>
          <ChevronDown
            className="h-3 w-3 shrink-0 opacity-70"
            aria-hidden="true"
          />
          <span className="sr-only">{safeSummary}</span>
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-76">
        <DropdownMenuLabel>服务地址</DropdownMenuLabel>
        <div
          data-testid="status-menu-server"
          data-privacy-mask="true"
          className="break-all px-2 pb-1.5 text-control text-ink"
        >
          {maskedServerAddress}
        </div>
        <div className="grid grid-cols-2 gap-x-2 gap-y-1 px-2 pb-1.5 text-meta">
          <span className="text-ink-muted">连接状态</span>
          <span data-testid="status-menu-connection" className="text-ink">
            {connectionSnapshot.tainted ? `${label} · 凭据状态待确认` : label}
          </span>
          <span className="text-ink-muted">后台服务</span>
          <span data-testid="status-menu-desktop-core" className="text-ink">
            {desktopCoreLabel}
          </span>
        </div>

        <DropdownMenuSeparator />
        {!isConnected ? (
          <DropdownMenuItem
            data-testid="status-menu-quick-connect"
            onSelect={() => setConnectionSheetOpen(true)}
          >
            <Link2 className="h-3.5 w-3.5" aria-hidden="true" />
            快速连接
          </DropdownMenuItem>
        ) : null}
        <DropdownMenuItem
          data-testid="status-menu-open-connection"
          onSelect={() => openSettings("connection")}
        >
          <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
          更换服务或密钥
        </DropdownMenuItem>
        <DropdownMenuItem
          data-testid="status-menu-open-server-manage"
          onSelect={handleOpenServerManage}
        >
          <Server className="h-3.5 w-3.5" aria-hidden="true" />
          前往服务管理
        </DropdownMenuItem>
        <DropdownMenuItem
          data-testid="status-menu-reprobe"
          disabled={isProbing}
          onSelect={() => void refreshHealth()}
        >
          <RefreshCw
            className={cn("h-3.5 w-3.5", isProbing && "animate-spin")}
            aria-hidden="true"
          />
          重新检测
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * 40px TitleBarHiddenInset unified top shell:
 * - `对话 ⇄ 控制台` anti-jitter SegmentedControl with Chromium ViewTransition
 * - Separate `LocalProxyCapsule` (`本机代理 :端口`) and `ServiceConnectionCapsule` (CPA 服务连接状态)
 * - Compact active local request recording indicator (only visible when recording; opens 服务管理)
 * - Compact sensitive-info masking toggle (`data-privacy-shield` masking + host content protection)
 * - Quick triggers for Command Palette (`Ctrl+K`) and Settings Modal (`Ctrl+,`)
 */
export function TopBar() {
  const activeLens = useNavigationStore((s) => s.activeLens);
  const setActiveLens = useNavigationStore((s) => s.setActiveLens);
  const openServerManage = useNavigationStore((s) => s.openServerManage);
  const privacyShieldEnabled = useNavigationStore(
    (s) => s.privacyShieldEnabled,
  );
  const setPrivacyShieldEnabled = useNavigationStore(
    (s) => s.setPrivacyShieldEnabled,
  );
  const openSettings = useNavigationStore((s) => s.openSettings);
  const setCommandPaletteOpen = useNavigationStore(
    (s) => s.setCommandPaletteOpen,
  );
  const setShortcutsHelpOpen = useNavigationStore((s) => s.setShortcutsHelpOpen);

  const flightRecorderEnabled = useFleetStore(
    (s) => Boolean(s.gatewayStatus?.flightRecorder?.enabled),
  );

  const handleSwitchLens = (nextLens: ActiveLens) => {
    if (nextLens === activeLens) {
      return;
    }
    runStageViewTransition(() => {
      setActiveLens(nextLens);
    });
  };

  const handleTogglePrivacyShield = () => {
    const next = !privacyShieldEnabled;
    setPrivacyShieldEnabled(next);
    invokePrivacyShieldBridge(next);
  };

  const handleOpenCommandPalette = () => {
    setShortcutsHelpOpen(false);
    setCommandPaletteOpen(true);
  };

  const handleOpenFlightRecorderSettings = () => {
    if (activeLens === "studio") {
      runStageViewTransition(() => {
        openServerManage("overview");
      });
      return;
    }
    openServerManage("overview");
  };

  return (
    <header
      data-testid="top-bar"
      className="native-top-shell z-30 flex h-10 shrink-0 items-center justify-between gap-2 border-b border-line bg-rail select-none"
    >
      {/* Left: Safe Inset Brand + 对话 <-> 控制台 Switcher */}
      <div className="flex min-w-0 items-center gap-2.5" data-no-drag="true">
        <div className="flex shrink-0 items-center gap-1.5">
          <BrandMark className="h-5 w-5 rounded-xs" />
          <span className="hidden font-serif text-ui font-semibold tracking-tight text-ink sm:inline">
            CPA Quota
          </span>
        </div>

        <div data-testid="lens-switcher">
          <SegmentedControl
            ariaLabel="模式切换"
            layoutId="top-bar-lens-pill"
            options={LENS_OPTIONS}
            value={activeLens}
            onValueChange={handleSwitchLens}
          />
        </div>
      </div>

      {/* Right: Local Proxy Pill, CPA Service Pill, Active Recording Indicator, Masking Toggle, Quick Triggers */}
      <div
        className="flex min-w-0 items-center gap-1.5"
        data-no-drag="true"
      >
        <LocalProxyCapsule />
        <ServiceConnectionCapsule />

        {flightRecorderEnabled ? (
          <IconButton
            label="本地请求录制中（前往服务管理）"
            size="icon-sm"
            tooltipSide="bottom"
            data-testid="topbar-flight-recorder-indicator"
            onClick={handleOpenFlightRecorderSettings}
            className="border border-active-line bg-active-bg text-active-ink hover:bg-active-bg/85"
            icon={
              <Radio
                className="h-3.5 w-3.5 animate-pulse"
                aria-hidden="true"
              />
            }
          />
        ) : null}

        {/* Hide Sensitive Information */}
        <IconButton
          label={privacyShieldEnabled ? "关闭隐藏敏感信息" : "开启隐藏敏感信息"}
          size="icon-sm"
          tooltipSide="bottom"
          data-testid="topbar-privacy-shield-btn"
          data-privacy-active={privacyShieldEnabled ? "true" : "false"}
          aria-pressed={privacyShieldEnabled}
          onClick={handleTogglePrivacyShield}
          className={cn(
            privacyShieldEnabled
              ? "border border-cooldown-line bg-cooldown-bg text-cooldown-ink hover:bg-cooldown-bg/85"
              : "text-ink-muted hover:bg-hover/75 hover:text-ink",
          )}
          icon={
            privacyShieldEnabled ? (
              <EyeOff className="h-3.5 w-3.5" aria-hidden="true" />
            ) : (
              <Eye className="h-3.5 w-3.5" aria-hidden="true" />
            )
          }
        />

        {/* Quick Command Palette & Settings Modal Triggers */}
        <IconButton
          label="搜索与命令面板"
          shortcut={shortcutLabel("commandPalette")}
          size="icon-sm"
          tooltipSide="bottom"
          data-testid="topbar-command-palette-btn"
          onClick={handleOpenCommandPalette}
          className="text-ink-muted hover:bg-hover/75 hover:text-ink"
          icon={<Search className="h-3.5 w-3.5" aria-hidden="true" />}
        />

        <IconButton
          label="打开设置"
          shortcut={shortcutLabel("openSettings")}
          size="icon-sm"
          tooltipSide="bottom"
          data-testid="topbar-settings-btn"
          onClick={() => openSettings()}
          className="text-ink-muted hover:bg-hover/75 hover:text-ink"
          icon={<Settings className="h-3.5 w-3.5" aria-hidden="true" />}
        />
      </div>
    </header>
  );
}
