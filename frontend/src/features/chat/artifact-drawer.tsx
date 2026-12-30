import {
  AlertTriangle,
  AppWindow,
  Check,
  Code2,
  Copy,
  Download,
  Eye,
  GitBranch,
  Globe,
  Minus,
  Monitor,
  PictureInPicture2,
  Plus,
  RotateCw,
  Shapes,
  ShieldCheck,
  Smartphone,
  Tablet,
  TerminalSquare,
  Maximize2,
  X,
} from "lucide-react";
import {
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import type { ArtifactKind } from "@/components/markdown/fenced-blocks";
import {
  type HighlightTokenSpan,
  normalizeCodeLanguage,
  tokenizeCodeOffline,
} from "@/components/markdown/shiki-highlighter";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn, copyText } from "@/lib/utils";
import { useNavigationStore } from "@/stores/navigation-store";
import {
  clampPreviewDrawerWidth,
  MAX_PREVIEW_ZOOM,
  MIN_DRAWER_WIDTH,
  MIN_PREVIEW_ZOOM,
  PREVIEW_ZOOM_STEP,
  type PreviewViewport,
  resolvePreviewDrawerMaxWidth,
  usePreviewStore,
} from "@/stores/preview-store";

const BLOCKING_OVERLAY_SELECTOR =
  '[data-radix-popper-content-wrapper], [role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]';

const ARTIFACT_KIND_LABELS: Readonly<Record<ArtifactKind, string>> = {
  html: "HTML",
  svg: "SVG",
  mermaid: "Mermaid",
};

const VIEWPORT_OPTIONS: readonly {
  readonly value: PreviewViewport;
  readonly label: string;
  readonly icon: typeof Maximize2;
}[] = [
  { value: "fit", label: "自适应", icon: Maximize2 },
  { value: "desktop", label: "桌面", icon: Monitor },
  { value: "tablet", label: "平板", icon: Tablet },
  { value: "mobile", label: "手机", icon: Smartphone },
];

/**
 * Checks whether any visible Radix popper, dialog, alertdialog, menu, or listbox is
 * currently mounted in `root` so the native docked preview window can yield cleanly.
 */
export function hasOpenBlockingOverlay(
  root: ParentNode | null = typeof document !== "undefined" ? document.body : null,
): boolean {
  if (!root) {
    return false;
  }
  const nodes = root.querySelectorAll(BLOCKING_OVERLAY_SELECTOR);
  for (const node of nodes) {
    if (!(node instanceof HTMLElement)) {
      continue;
    }
    if (node.getAttribute("data-testid") === "omni-inspector-dock") {
      continue;
    }
    if (node.hidden || node.getAttribute("aria-hidden") === "true") {
      continue;
    }
    if (node.getAttribute("data-state") === "closed") {
      continue;
    }
    if (node.hasAttribute("data-radix-popper-content-wrapper")) {
      const inner = node.querySelector("[data-state]");
      if (inner && inner.getAttribute("data-state") === "closed") {
        continue;
      }
    }
    return true;
  }
  return false;
}

function ArtifactKindIcon({ kind, className }: { kind: ArtifactKind | ""; className?: string }) {
  switch (kind) {
    case "svg":
      return <Shapes className={className} aria-hidden="true" />;
    case "mermaid":
      return <GitBranch className={className} aria-hidden="true" />;
    default:
      return <AppWindow className={className} aria-hidden="true" />;
  }
}

function tokenStyle(span: HighlightTokenSpan): CSSProperties {
  const style: Record<string, string> = {};
  if (span.lightColor) {
    style["--shiki-light-color"] = span.lightColor;
  }
  if (span.darkColor) {
    style["--shiki-dark-color"] = span.darkColor;
  }
  return style as CSSProperties;
}

function ArtifactSourcePane({ code, kind }: { code: string; kind: ArtifactKind | "" }) {
  const [tokenLines, setTokenLines] = useState<HighlightTokenSpan[][] | null>(null);
  const lang = normalizeCodeLanguage(kind === "svg" ? "xml" : kind || "text");

  useEffect(() => {
    if (!lang) {
      setTokenLines(null);
      return;
    }
    let cancelled = false;
    void tokenizeCodeOffline(code, lang).then(
      (result) => {
        if (!cancelled) {
          setTokenLines(result);
        }
      },
      () => {
        if (!cancelled) {
          setTokenLines(null);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [code, lang]);

  return (
    <div
      data-testid="artifact-source-view"
      className="offline-markdown min-h-0 flex-1 overflow-auto bg-sunken"
    >
      <pre className="m-0 p-4 text-control leading-relaxed text-ink">
        {tokenLines ? (
          <code
            data-highlighted="shiki"
            className="animate-[ui-fade-in_var(--dur-fast)_var(--ease-out)] transition-opacity duration-[var(--dur-fast)]"
          >
            {tokenLines.map((line, lineIdx) => (
              <span key={lineIdx} className="block min-h-5">
                {line.map((span, spanIdx) => (
                  <span key={spanIdx} className="shiki-token" style={tokenStyle(span)}>
                    {span.content}
                  </span>
                ))}
              </span>
            ))}
          </code>
        ) : (
          <code data-highlighted="plain">{code}</code>
        )}
      </pre>
    </div>
  );
}

/**
 * Compact banner shown inside the chat workspace when an artifact is currently
 * previewing in a standalone window.
 */
export function ArtifactStandaloneBanner() {
  const open = usePreviewStore((s) => s.open);
  const mode = usePreviewStore((s) => s.mode);
  const title = usePreviewStore((s) => s.title);
  const kind = usePreviewStore((s) => s.kind);
  const busy = usePreviewStore((s) => s.busy);
  const setMode = usePreviewStore((s) => s.setMode);
  const closePreview = usePreviewStore((s) => s.closePreview);

  if (!open || mode !== "standalone") {
    return null;
  }

  return (
    <div
      data-testid="artifact-standalone-banner"
      role="status"
      className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-line bg-surface px-4 py-1.5 text-meta"
    >
      <div className="flex min-w-0 items-center gap-2 text-ink">
        <ArtifactKindIcon kind={kind} className="h-3.5 w-3.5 shrink-0 text-accent-strong" />
        <span className="truncate">
          正在独立窗口预览：<span className="font-medium">{title || "交互预览"}</span>
        </span>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        <Button
          size="xs"
          variant="outline"
          disabled={busy}
          data-testid="artifact-redock-btn"
          onClick={() => void setMode("docked")}
        >
          停靠回右侧
        </Button>
        <Button
          size="xs"
          variant="ghost"
          disabled={busy}
          data-testid="artifact-standalone-close-btn"
          onClick={() => void closePreview()}
        >
          关闭预览
        </Button>
      </div>
    </div>
  );
}

/**
 * Resizable right-side docked Artifact preview panel with pure React Design System v2
 * toolbar and overlay-aware native window bounds synchronization.
 */
export function ArtifactDrawer() {
  const open = usePreviewStore((s) => s.open);
  const mode = usePreviewStore((s) => s.mode);
  const kind = usePreviewStore((s) => s.kind);
  const title = usePreviewStore((s) => s.title);
  const viewport = usePreviewStore((s) => s.viewport);
  const networkMode = usePreviewStore((s) => s.networkMode);
  const zoom = usePreviewStore((s) => s.zoom);
  const code = usePreviewStore((s) => s.code);
  const viewTab = usePreviewStore((s) => s.viewTab);
  const drawerWidth = usePreviewStore((s) => s.drawerWidth);
  const busy = usePreviewStore((s) => s.busy);
  const lastError = usePreviewStore((s) => s.lastError);

  const setViewTab = usePreviewStore((s) => s.setViewTab);
  const setMode = usePreviewStore((s) => s.setMode);
  const setNetworkMode = usePreviewStore((s) => s.setNetworkMode);
  const setViewport = usePreviewStore((s) => s.setViewport);
  const setZoom = usePreviewStore((s) => s.setZoom);
  const reload = usePreviewStore((s) => s.reload);
  const openDevTools = usePreviewStore((s) => s.openDevTools);
  const exportArtifact = usePreviewStore((s) => s.exportArtifact);
  const closePreview = usePreviewStore((s) => s.closePreview);
  const syncBounds = usePreviewStore((s) => s.syncBounds);
  const setDrawerWidth = usePreviewStore((s) => s.setDrawerWidth);
  const clearError = usePreviewStore((s) => s.clearError);

  const activeWorkspace = useNavigationStore((s) => s.activeWorkspace);
  const chatSidebarOpen = useNavigationStore((s) => s.chatSidebarOpen);

  const drawerRef = useRef<HTMLElement | null>(null);
  const slotRef = useRef<HTMLDivElement | null>(null);
  const lastRectRef = useRef({ x: 0, y: 0, width: 0, height: 0 });
  const dragCleanupRef = useRef<(() => void) | null>(null);

  const [copied, setCopied] = useState(false);
  const [networkPopoverOpen, setNetworkPopoverOpen] = useState(false);
  const [overlayBlocked, setOverlayBlocked] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [containerWidth, setContainerWidth] = useState<number | undefined>(undefined);

  const isDockedOpen = open && mode === "docked";
  const maxDrawerWidth = resolvePreviewDrawerMaxWidth(containerWidth);
  const minDrawerWidth = Math.min(MIN_DRAWER_WIDTH, maxDrawerWidth);
  const effectiveDrawerWidth = clampPreviewDrawerWidth(drawerWidth, containerWidth);

  const pushBounds = useCallback(() => {
    const state = usePreviewStore.getState();
    if (!state.open || state.mode !== "docked") {
      return;
    }

    const dpr =
      typeof window !== "undefined" &&
      Number.isFinite(window.devicePixelRatio) &&
      window.devicePixelRatio > 0
        ? Math.min(8, window.devicePixelRatio)
        : 1;

    const slot = slotRef.current;
    if (slot) {
      const rect = slot.getBoundingClientRect();
      lastRectRef.current = {
        x: rect.left,
        y: rect.top,
        width: rect.width,
        height: rect.height,
      };
    }

    const rect = lastRectRef.current;
    const docVisible =
      typeof document === "undefined" || document.visibilityState === "visible";
    const blockingOverlay = hasOpenBlockingOverlay();
    setOverlayBlocked(blockingOverlay);

    const visible =
      state.viewTab === "preview" &&
      useNavigationStore.getState().activeWorkspace === "chat" &&
      docVisible &&
      !blockingOverlay &&
      rect.width > 0 &&
      rect.height > 0;

    void syncBounds({
      x: rect.x,
      y: rect.y,
      width: rect.width,
      height: rect.height,
      dpr,
      visible,
    });
  }, [syncBounds]);

  // LNK-04: Track `#workspace-main` (or standalone chat host container) width so the docked
  // drawer dynamically caps its width, reserves >= 420px for chat when feasible, and re-syncs
  // native WebView2 docked preview bounds whenever width converges.
  useEffect(() => {
    if (!isDockedOpen || typeof document === "undefined") {
      return;
    }
    const target =
      document.getElementById("workspace-main") ??
      drawerRef.current?.closest<HTMLElement>('[data-testid="chat-host-workspace"]') ??
      drawerRef.current?.parentElement ??
      null;
    if (!target) {
      return;
    }

    const readTargetWidth = (overrideWidth?: number) => {
      const raw =
        typeof overrideWidth === "number" && overrideWidth > 0
          ? overrideWidth
          : target.getBoundingClientRect().width || target.clientWidth || 0;
      const nextContainerWidth = raw > 0 ? Math.floor(raw) : undefined;
      setContainerWidth((prev) => (prev === nextContainerWidth ? prev : nextContainerWidth));
      if (nextContainerWidth !== undefined) {
        const currentStoreWidth = usePreviewStore.getState().drawerWidth;
        const clamped = clampPreviewDrawerWidth(currentStoreWidth, nextContainerWidth);
        if (clamped !== currentStoreWidth) {
          setDrawerWidth(clamped, nextContainerWidth);
        }
      }
      pushBounds();
    };

    readTargetWidth();

    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver((entries) => {
        const width = entries[entries.length - 1]?.contentRect.width;
        readTargetWidth(width);
      });
      ro.observe(target);
    }

    const onWindowResize = () => readTargetWidth();
    window.addEventListener("resize", onWindowResize);

    return () => {
      ro?.disconnect();
      window.removeEventListener("resize", onWindowResize);
    };
  }, [isDockedOpen, pushBounds, setDrawerWidth]);

  // Synchronize docked bounds whenever geometry, visibility, tab, workspace, or overlays change.
  useEffect(() => {
    if (!isDockedOpen) {
      setNetworkPopoverOpen(false);
      setOverlayBlocked(false);
      return;
    }

    pushBounds();

    const handleResize = () => pushBounds();
    const handleVisibility = () => pushBounds();

    window.addEventListener("resize", handleResize);
    document.addEventListener("visibilitychange", handleVisibility);

    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver(() => {
        pushBounds();
      });
      if (slotRef.current) {
        ro.observe(slotRef.current);
      }
      if (drawerRef.current) {
        ro.observe(drawerRef.current);
      }
    }

    let mo: MutationObserver | null = null;
    if (typeof MutationObserver !== "undefined" && document.body) {
      mo = new MutationObserver(() => {
        pushBounds();
      });
      mo.observe(document.body, {
        childList: true,
        subtree: true,
        attributes: true,
        attributeFilter: ["data-state", "hidden", "aria-hidden", "role"],
      });
    }

    return () => {
      window.removeEventListener("resize", handleResize);
      document.removeEventListener("visibilitychange", handleVisibility);
      ro?.disconnect();
      mo?.disconnect();
    };
  }, [
    isDockedOpen,
    viewTab,
    activeWorkspace,
    effectiveDrawerWidth,
    containerWidth,
    chatSidebarOpen,
    lastError,
    pushBounds,
  ]);

  // Clean up any in-progress drag listener on unmount.
  useEffect(() => {
    return () => {
      dragCleanupRef.current?.();
      dragCleanupRef.current = null;
    };
  }, []);

  const handleResizeMouseDown = (event: ReactMouseEvent<HTMLDivElement>) => {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = effectiveDrawerWidth;
    setDragging(true);
    const prevUserSelect = document.body.style.userSelect;
    document.body.style.userSelect = "none";

    const handleMove = (moveEvent: MouseEvent) => {
      const delta = startX - moveEvent.clientX;
      setDrawerWidth(startWidth + delta, containerWidth);
    };
    const cleanup = () => {
      window.removeEventListener("mousemove", handleMove);
      window.removeEventListener("mouseup", cleanup);
      document.body.style.userSelect = prevUserSelect;
      setDragging(false);
      dragCleanupRef.current = null;
    };
    dragCleanupRef.current?.();
    dragCleanupRef.current = cleanup;
    window.addEventListener("mousemove", handleMove);
    window.addEventListener("mouseup", cleanup);
  };

  const handleResizeKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      setDrawerWidth(effectiveDrawerWidth + 24, containerWidth);
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      setDrawerWidth(effectiveDrawerWidth - 24, containerWidth);
    }
  };

  const handleCopySource = () => {
    if (!code) {
      return;
    }
    void copyText(code).then((ok) => {
      if (ok) {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1600);
      }
    });
  };

  if (!isDockedOpen) {
    return null;
  }

  const zoomPercent = Math.round(zoom * 100);
  const canZoomOut = zoom > MIN_PREVIEW_ZOOM + 0.001;
  const canZoomIn = zoom < MAX_PREVIEW_ZOOM - 0.001;
  const isPublicCdn = networkMode === "public-cdn";

  return (
    <aside
      ref={drawerRef}
      aria-label="交互预览面板"
      data-testid="artifact-drawer"
      data-view-tab={viewTab}
      data-network-mode={networkMode}
      style={{ width: `${effectiveDrawerWidth}px` }}
      className="relative flex h-full min-h-0 shrink-0 flex-col border-l border-line bg-canvas"
    >
      {/* Left-edge drag handle for dynamic resizing */}
      <div
        role="separator"
        tabIndex={0}
        aria-orientation="vertical"
        aria-label="调整预览面板宽度"
        aria-valuemin={minDrawerWidth}
        aria-valuemax={maxDrawerWidth}
        aria-valuenow={effectiveDrawerWidth}
        data-testid="artifact-drawer-resizer"
        onMouseDown={handleResizeMouseDown}
        onKeyDown={handleResizeKeyDown}
        className={cn(
          "absolute inset-y-0 -left-1 z-20 w-2 cursor-col-resize transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
          dragging ? "bg-drop-target/60" : "hover:bg-line-strong",
        )}
      />

      {/* Row 1: Title, view mode switch, popout, close */}
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-line bg-surface px-3 py-2">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-sm border border-line bg-subtle text-ink">
            <ArtifactKindIcon kind={kind} className="h-3.5 w-3.5" />
          </span>
          <div className="flex min-w-0 items-center gap-1.5">
            <span
              data-testid="artifact-drawer-title"
              className="truncate text-control font-semibold text-ink"
              title={title || "交互预览"}
            >
              {title || "交互预览"}
            </span>
            {kind ? (
              <Badge tone="neutral" data-testid="artifact-drawer-kind">
                {ARTIFACT_KIND_LABELS[kind]}
              </Badge>
            ) : null}
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <div
            role="group"
            aria-label="视图切换"
            data-testid="artifact-view-tabs"
            className="inline-flex items-center gap-0.5 rounded-full border border-line bg-subtle p-0.5"
          >
            <button
              type="button"
              aria-pressed={viewTab === "preview"}
              data-testid="artifact-tab-preview"
              onClick={() => setViewTab("preview")}
              className={cn(
                "inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-meta font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
                viewTab === "preview"
                  ? "border border-line-strong bg-elevated text-ink shadow-raised"
                  : "border border-transparent text-ink-secondary hover:text-ink",
              )}
            >
              <Eye className="h-3 w-3" aria-hidden="true" />
              预览
            </button>
            <button
              type="button"
              aria-pressed={viewTab === "source"}
              data-testid="artifact-tab-source"
              onClick={() => setViewTab("source")}
              className={cn(
                "inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-meta font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
                viewTab === "source"
                  ? "border border-line-strong bg-elevated text-ink shadow-raised"
                  : "border border-transparent text-ink-secondary hover:text-ink",
              )}
            >
              <Code2 className="h-3 w-3" aria-hidden="true" />
              源码
            </button>
          </div>

          <IconButton
            label="弹出独立窗口"
            size="icon-sm"
            tooltipSide="top"
            disabled={busy}
            data-testid="artifact-popout-btn"
            onClick={() => void setMode("standalone")}
            icon={<PictureInPicture2 className="h-3.5 w-3.5" aria-hidden="true" />}
          />
          <IconButton
            label="关闭预览"
            size="icon-sm"
            tooltipSide="top"
            disabled={busy}
            data-testid="artifact-close-btn"
            onClick={() => void closePreview()}
            icon={<X className="h-3.5 w-3.5" aria-hidden="true" />}
          />
        </div>
      </div>

      {/* Row 2: Viewport presets, zoom, reload, network sandbox toggle, devtools, export, copy */}
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-1.5 border-b border-line bg-canvas px-3 py-1.5">
        <div className="flex flex-wrap items-center gap-1.5">
          {/* Viewport presets */}
          <div
            role="group"
            aria-label="视口预设"
            className="inline-flex items-center gap-0.5 rounded-sm border border-line bg-subtle p-0.5"
          >
            {VIEWPORT_OPTIONS.map((opt) => {
              const Icon = opt.icon;
              const active = viewport === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  disabled={busy}
                  aria-pressed={active}
                  data-testid={`artifact-viewport-${opt.value}`}
                  onClick={() => void setViewport(opt.value)}
                  className={cn(
                    "inline-flex items-center gap-1 rounded-xs px-2 py-0.5 text-caption font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:opacity-45",
                    active
                      ? "bg-elevated text-ink shadow-raised"
                      : "text-ink-secondary hover:text-ink",
                  )}
                >
                  <Icon className="h-3 w-3" aria-hidden="true" />
                  {opt.label}
                </button>
              );
            })}
          </div>

          {/* Zoom controls */}
          <div
            role="group"
            aria-label="缩放比例"
            className="inline-flex items-center rounded-sm border border-line bg-surface"
          >
            <button
              type="button"
              aria-label="缩小"
              disabled={busy || !canZoomOut}
              data-testid="artifact-zoom-out-btn"
              onClick={() => void setZoom(zoom - PREVIEW_ZOOM_STEP)}
              className="inline-flex h-6 w-6 items-center justify-center rounded-l-sm text-ink-secondary hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:pointer-events-none disabled:opacity-40"
            >
              <Minus className="h-3 w-3" aria-hidden="true" />
            </button>
            <button
              type="button"
              aria-label="重置缩放为 100%"
              disabled={busy}
              data-testid="artifact-zoom-value"
              onClick={() => void setZoom(1)}
              className="h-6 px-1.5 text-caption font-medium text-ink metric-num hover:bg-subtle focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
            >
              {zoomPercent}%
            </button>
            <button
              type="button"
              aria-label="放大"
              disabled={busy || !canZoomIn}
              data-testid="artifact-zoom-in-btn"
              onClick={() => void setZoom(zoom + PREVIEW_ZOOM_STEP)}
              className="inline-flex h-6 w-6 items-center justify-center rounded-r-sm text-ink-secondary hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:pointer-events-none disabled:opacity-40"
            >
              <Plus className="h-3 w-3" aria-hidden="true" />
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-1">
          {/* Network sandbox switch */}
          {isPublicCdn ? (
            <Button
              size="xs"
              variant="outline"
              disabled={busy}
              data-testid="artifact-network-toggle-btn"
              onClick={() => void setNetworkMode("offline")}
              title="点击一键切回离线沙箱"
              className="border-warn-line bg-warn-bg text-warn-ink hover:bg-warn-bg"
            >
              <Globe className="h-3 w-3" aria-hidden="true" />
              允许公网资源
            </Button>
          ) : (
            <Popover open={networkPopoverOpen} onOpenChange={setNetworkPopoverOpen}>
              <PopoverTrigger asChild>
                <Button
                  size="xs"
                  variant="outline"
                  disabled={busy}
                  data-testid="artifact-network-toggle-btn"
                >
                  <ShieldCheck className="h-3 w-3 text-ok-ink" aria-hidden="true" />
                  离线沙箱
                </Button>
              </PopoverTrigger>
              <PopoverContent
                align="end"
                data-testid="artifact-network-confirm-popover"
                className="w-80 space-y-2.5"
              >
                <div className="flex items-start gap-2">
                  <Globe className="mt-0.5 h-4 w-4 shrink-0 text-warn-ink" aria-hidden="true" />
                  <div className="space-y-1">
                    <div className="text-control font-semibold text-ink">允许加载公网资源？</div>
                    <p className="text-meta leading-relaxed text-ink-secondary">
                      仅放行公网 HTTPS 静态资源，已硬禁本机、内网与当前服务地址。本次切换仅对当前预览生效，可随时一键切回离线沙箱。
                    </p>
                  </div>
                </div>
                <div className="flex items-center justify-end gap-1.5 pt-1">
                  <Button
                    size="xs"
                    variant="ghost"
                    data-testid="artifact-network-cancel-btn"
                    onClick={() => setNetworkPopoverOpen(false)}
                  >
                    保持离线
                  </Button>
                  <Button
                    size="xs"
                    variant="primary"
                    disabled={busy}
                    data-testid="artifact-network-confirm-btn"
                    onClick={() => {
                      setNetworkPopoverOpen(false);
                      void setNetworkMode("public-cdn");
                    }}
                  >
                    允许公网资源
                  </Button>
                </div>
              </PopoverContent>
            </Popover>
          )}

          <IconButton
            label="刷新预览"
            size="icon-sm"
            tooltipSide="top"
            disabled={busy}
            data-testid="artifact-reload-btn"
            onClick={() => void reload()}
            icon={<RotateCw className="h-3.5 w-3.5" aria-hidden="true" />}
          />
          <IconButton
            label="调试面板"
            size="icon-sm"
            tooltipSide="top"
            disabled={busy}
            data-testid="artifact-devtools-btn"
            onClick={() => void openDevTools()}
            icon={<TerminalSquare className="h-3.5 w-3.5" aria-hidden="true" />}
          />
          <IconButton
            label="导出文件"
            size="icon-sm"
            tooltipSide="top"
            disabled={busy}
            data-testid="artifact-export-btn"
            onClick={() => void exportArtifact()}
            icon={<Download className="h-3.5 w-3.5" aria-hidden="true" />}
          />
          <IconButton
            label={copied ? "已复制" : "复制源码"}
            size="icon-sm"
            tooltipSide="top"
            data-testid="artifact-copy-source-btn"
            onClick={handleCopySource}
            icon={
              copied ? (
                <Check className="h-3.5 w-3.5 text-ok-ink" aria-hidden="true" />
              ) : (
                <Copy className="h-3.5 w-3.5" aria-hidden="true" />
              )
            }
          />
        </div>
      </div>

      {lastError ? (
        <div
          role="alert"
          data-testid="artifact-drawer-error"
          className="flex shrink-0 items-center justify-between gap-2 border-b border-danger-line bg-danger-bg px-3 py-1.5 text-meta text-danger-ink"
        >
          <div className="flex min-w-0 items-center gap-1.5">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">{lastError}</span>
          </div>
          <button
            type="button"
            aria-label="关闭错误提示"
            onClick={clearError}
            className="rounded-full p-0.5 opacity-75 hover:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      ) : null}

      {/* Main viewport slot (preview) or syntax-highlighted source pane */}
      {viewTab === "preview" ? (
        <div
          ref={slotRef}
          data-testid="artifact-preview-slot"
          className="relative flex min-h-0 flex-1 items-center justify-center overflow-hidden bg-canvas"
        >
          <div className="pointer-events-none px-6 text-center text-meta text-ink-muted select-none">
            {overlayBlocked
              ? "预览已临时避让当前弹窗，关闭弹窗后自动恢复"
              : "隔离预览区域已就绪"}
          </div>
        </div>
      ) : (
        <ArtifactSourcePane code={code} kind={kind} />
      )}
    </aside>
  );
}
