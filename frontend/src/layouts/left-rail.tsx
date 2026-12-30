import * as DialogPrimitive from "@radix-ui/react-dialog";
import {
  Activity,
  Gauge,
  GitBranch,
  type LucideIcon,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  Search,
  Server,
} from "lucide-react";
import { motion } from "motion/react";
import { useEffect, useRef, useState } from "react";
import { IconButton } from "@/components/ui/icon-button";
import { Kbd } from "@/components/ui/kbd";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { ChatConversationSidebar } from "@/features/chat/chat-conversation-sidebar";
import { useInspectorStore } from "@/features/inspector/inspector-store";
import {
  useAdminAlertSummary,
  useQuotaAlertSummary,
} from "@/layouts/connection-status";
import type { LayoutGeometry } from "@/lib/layout-hysteresis";
import { PILL_TRANSITION } from "@/lib/motion-tokens";
import { shortcutLabel } from "@/lib/shortcuts";
import { cn } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import {
  NEXUS_CABIN_LABELS,
  NEXUS_CABIN_ORDER,
  type NexusCabin,
  useNavigationStore,
} from "@/stores/navigation-store";
import { usePreviewStore } from "@/stores/preview-store";

interface NexusCabinNavItem {
  readonly id: NexusCabin;
  readonly label: string;
  readonly icon: LucideIcon;
}

const NEXUS_CABIN_ICONS: Readonly<Record<NexusCabin, LucideIcon>> = {
  pool: Gauge,
  traffic: Activity,
  routing: GitBranch,
  nodes: Server,
};

const NEXUS_CABIN_NAV_ITEMS: readonly NexusCabinNavItem[] =
  NEXUS_CABIN_ORDER.map((id) => ({
    id,
    label: NEXUS_CABIN_LABELS[id],
    icon: NEXUS_CABIN_ICONS[id],
  }));

export interface LeftRailProps {
  readonly geometry: LayoutGeometry;
}

/**
 * Single mutually-exclusive `LeftRail` (`5A-Refined`, ZERO double sidebars):
 * - Width driven strictly by `resolveLayoutGeometry`: `232px` Studio expanded,
 *   `184px` Nexus expanded, `48px` collapsed icon rail.
 * - `Studio`: renders `<ChatConversationSidebar />` when expanded, or compact
 *   quick-rail (`展开对话列表`, `新建对话`, `搜索`) at `48px`.
 * - `Nexus`: renders ONLY the 4 single-level control cabins with `aria-current="page"`.
 */
export function LeftRail({ geometry }: LeftRailProps) {
  const activeLens = useNavigationStore((s) => s.activeLens);
  const nexusCabin = useNavigationStore((s) => s.nexusCabin);
  const setNexusCabin = useNavigationStore((s) => s.setNexusCabin);
  const chatSidebarOpen = useNavigationStore((s) => s.chatSidebarOpen);
  const toggleChatSidebar = useNavigationStore((s) => s.toggleChatSidebar);
  const setChatSidebarOpen = useNavigationStore((s) => s.setChatSidebarOpen);
  const setCommandPaletteOpen = useNavigationStore(
    (s) => s.setCommandPaletteOpen,
  );
  const setShortcutsHelpOpen = useNavigationStore((s) => s.setShortcutsHelpOpen);
  const quotaAlert = useQuotaAlertSummary();
  const adminAlert = useAdminAlertSummary();

  const expanded = geometry.leftRailExpanded;
  const isCompact = geometry.tier === "compact";
  const canCollapseRail = geometry.tier !== "tri_pane";

  const [compactDrawerOpen, setCompactDrawerOpen] = useState(false);
  const lastChatSidebarOpenRef = useRef(chatSidebarOpen);

  // In compact tier, `Ctrl+[` (which toggles `chatSidebarOpen`) opens/closes the controlled left Sheet.
  useEffect(() => {
    if (lastChatSidebarOpenRef.current === chatSidebarOpen) {
      return;
    }
    lastChatSidebarOpenRef.current = chatSidebarOpen;
    if (isCompact) {
      setCompactDrawerOpen((open) => !open);
    }
  }, [chatSidebarOpen, isCompact]);

  useEffect(() => {
    if (!isCompact) {
      setCompactDrawerOpen(false);
    }
  }, [isCompact]);

  const handleToggleRail = () => {
    if (isCompact) {
      setCompactDrawerOpen((open) => !open);
      return;
    }
    if (!canCollapseRail) {
      return;
    }
    if (!expanded && geometry.tier === "split") {
      // In split tier, expanding left rail cleanly closes any inline right pane blocking it.
      if (useInspectorStore.getState().open) {
        useInspectorStore.getState().closeInspector();
      }
      if (useNavigationStore.getState().inspectorOpen) {
        useNavigationStore.getState().closeInspector();
      }
      const preview = usePreviewStore.getState();
      if (preview.open && preview.mode === "docked") {
        void preview.closePreview();
      }
      setChatSidebarOpen(true);
      return;
    }
    toggleChatSidebar();
  };

  const handleNewConversation = (closeCompactAfter = false) => {
    const nav = useNavigationStore.getState();
    if (nav.activeLens !== "studio") {
      nav.setActiveLens("studio");
    }
    useChatStore.getState().startNewConversationDraft();
    if (closeCompactAfter) {
      setCompactDrawerOpen(false);
    }
  };

  const handleOpenSearch = () => {
    setShortcutsHelpOpen(false);
    setCommandPaletteOpen(true);
  };

  const resolveCabinBadge = (cabin: NexusCabin) => {
    if (cabin === "pool") {
      return {
        count: quotaAlert.total,
        hasError: quotaAlert.hasError,
        testId: "nav-quota-alert-badge",
      };
    }
    if (cabin === "routing") {
      return {
        count: adminAlert.total,
        hasError: adminAlert.hasError,
        testId: "nav-admin-alert-badge",
      };
    }
    return { count: 0, hasError: false, testId: `nav-${cabin}-badge` };
  };

  return (
    <>
      <aside
        aria-label={activeLens === "studio" ? "对话侧栏" : "控制台导航栏"}
        data-testid="left-rail"
        data-lens={activeLens}
        data-tier={geometry.tier}
        data-collapsed={expanded ? "false" : "true"}
        data-width-px={geometry.leftRailWidthPx}
        style={{ width: `${geometry.leftRailWidthPx}px` }}
        className="native-left-rail z-20 flex h-full shrink-0 flex-col overflow-hidden border-r border-line bg-rail transition-[width] duration-[var(--dur-layout)] ease-[var(--ease-snappy)]"
      >
        {activeLens === "studio" ? (
          expanded ? (
            <>
              <div className="flex h-12 shrink-0 items-center gap-1.5 border-b border-line px-2.5">
                <button
                  type="button"
                  data-testid="chat-create-conversation-btn"
                  onClick={() => handleNewConversation()}
                  className="group/new flex h-8 min-w-0 flex-1 select-none items-center gap-2 rounded-sm px-2 text-control font-medium text-ink transition-colors duration-[var(--dur-fast)] hover:bg-hover/75 active:scale-[0.99] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                >
                  <span
                    aria-hidden="true"
                    className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-ink text-canvas shadow-raised transition-transform duration-[var(--dur-fast)] group-hover/new:scale-105"
                  >
                    <Plus className="h-3.5 w-3.5 stroke-[2.25]" />
                  </span>
                  <span className="truncate">新建对话</span>
                  <Kbd
                    aria-hidden="true"
                    className="ml-auto opacity-75 transition-opacity duration-[var(--dur-fast)] group-hover/new:opacity-100"
                  >
                    {shortcutLabel("newConversation")}
                  </Kbd>
                </button>
                {canCollapseRail ? (
                  <IconButton
                    label="收起侧栏"
                    shortcut={shortcutLabel("toggleChatSidebar")}
                    size="icon-sm"
                    tooltipSide="right"
                    data-testid="left-rail-toggle-btn"
                    onClick={handleToggleRail}
                    className="shrink-0 text-ink-muted hover:bg-hover/70 hover:text-ink"
                    icon={<PanelLeftClose className="h-4 w-4" aria-hidden="true" />}
                  />
                ) : null}
              </div>

              <div className="min-h-0 flex-1 overflow-hidden">
                <ChatConversationSidebar embedded />
              </div>
            </>
          ) : (
            <>
              <div className="flex h-12 shrink-0 items-center justify-center border-b border-line">
                <IconButton
                  label="展开对话列表"
                  shortcut={shortcutLabel("toggleChatSidebar")}
                  size="icon"
                  tooltipSide="right"
                  aria-expanded={isCompact ? compactDrawerOpen : false}
                  data-testid="left-rail-toggle-btn"
                  onClick={handleToggleRail}
                  className="text-ink-muted hover:bg-hover/70 hover:text-ink"
                  icon={<PanelLeftOpen className="h-4 w-4" aria-hidden="true" />}
                />
              </div>

              <div className="flex flex-1 flex-col items-center gap-1.5 py-2">
                <IconButton
                  label="新建对话"
                  shortcut={shortcutLabel("newConversation")}
                  size="icon"
                  tooltipSide="right"
                  data-testid="chat-create-conversation-btn"
                  onClick={() => handleNewConversation()}
                  className="hover:bg-hover/70"
                  icon={
                    <span
                      aria-hidden="true"
                      className="flex h-6 w-6 items-center justify-center rounded-full bg-ink text-canvas shadow-raised"
                    >
                      <Plus className="h-3.5 w-3.5 stroke-[2.25]" />
                    </span>
                  }
                />
                <IconButton
                  label="搜索"
                  shortcut={shortcutLabel("commandPalette")}
                  size="icon"
                  tooltipSide="right"
                  data-testid="left-rail-search-btn"
                  onClick={handleOpenSearch}
                  className="text-ink-muted hover:bg-hover/70 hover:text-ink"
                  icon={<Search className="h-4 w-4" aria-hidden="true" />}
                />
              </div>
            </>
          )
        ) : expanded ? (
          <>
            <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-line px-3">
              <span className="truncate text-meta font-medium text-ink-secondary">
                控制台
              </span>
              {canCollapseRail ? (
                <IconButton
                  label="收起侧栏"
                  shortcut={shortcutLabel("toggleChatSidebar")}
                  size="icon-sm"
                  tooltipSide="right"
                  data-testid="left-rail-toggle-btn"
                  onClick={handleToggleRail}
                  className="text-ink-muted hover:bg-hover/70 hover:text-ink"
                  icon={<PanelLeftClose className="h-4 w-4" aria-hidden="true" />}
                />
              ) : null}
            </div>

            <nav
              aria-label="主工作区导航"
              data-testid="nexus-cabin-nav"
              className="flex flex-1 flex-col gap-1 px-2 py-2.5"
            >
              {NEXUS_CABIN_NAV_ITEMS.map((item) => {
                const Icon = item.icon;
                const active = nexusCabin === item.id;
                const badge = resolveCabinBadge(item.id);
                return (
                  <button
                    key={item.id}
                    type="button"
                    data-testid={`nexus-cabin-btn-${item.id}`}
                    aria-current={active ? "page" : undefined}
                    onClick={() => setNexusCabin(item.id)}
                    className={cn(
                      "group/nav relative flex h-8 w-full select-none items-center rounded-sm px-2 text-control transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
                      active
                        ? "font-medium text-ink"
                        : "text-ink-secondary hover:bg-hover/60 hover:text-ink",
                    )}
                  >
                    {active ? (
                      <motion.span
                        layoutId="left-rail-nexus-cabin-pill"
                        transition={PILL_TRANSITION}
                        aria-hidden="true"
                        className="pointer-events-none absolute inset-0 rounded-sm bg-surface shadow-raised dark:bg-elevated"
                      />
                    ) : null}
                    <span className="relative z-10 flex w-full min-w-0 items-center gap-2">
                      <Icon
                        className={cn(
                          "h-4 w-4 shrink-0 transition-colors duration-[var(--dur-fast)]",
                          active
                            ? "text-accent-strong"
                            : "text-ink-muted group-hover/nav:text-ink",
                        )}
                        aria-hidden="true"
                      />
                      <span className="truncate">{item.label}</span>
                      {badge.count > 0 ? (
                        <span
                          aria-hidden="true"
                          data-testid={badge.testId}
                          className={cn(
                            "ml-auto inline-flex h-4 min-w-4 shrink-0 items-center justify-center rounded-full px-1.5 text-caption font-medium metric-num",
                            badge.hasError
                              ? "bg-danger-bg text-danger-ink"
                              : "bg-warn-bg text-warn-ink",
                          )}
                        >
                          {badge.count}
                        </span>
                      ) : null}
                    </span>
                  </button>
                );
              })}
            </nav>
          </>
        ) : (
          <>
            <div className="flex h-12 shrink-0 items-center justify-center border-b border-line">
              <IconButton
                label="展开侧栏"
                shortcut={shortcutLabel("toggleChatSidebar")}
                size="icon"
                tooltipSide="right"
                aria-expanded={isCompact ? compactDrawerOpen : false}
                data-testid="left-rail-toggle-btn"
                onClick={handleToggleRail}
                className="text-ink-muted hover:bg-hover/70 hover:text-ink"
                icon={<PanelLeftOpen className="h-4 w-4" aria-hidden="true" />}
              />
            </div>

            <nav
              aria-label="主工作区导航"
              data-testid="nexus-cabin-nav"
              className="flex flex-1 flex-col items-center gap-1.5 py-2"
            >
              {NEXUS_CABIN_NAV_ITEMS.map((item) => {
                const Icon = item.icon;
                const active = nexusCabin === item.id;
                const badge = resolveCabinBadge(item.id);
                return (
                  <Tooltip key={item.id}>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        data-testid={`nexus-cabin-btn-${item.id}`}
                        aria-label={item.label}
                        aria-current={active ? "page" : undefined}
                        onClick={() => setNexusCabin(item.id)}
                        className={cn(
                          "group/nav relative flex h-8 w-8 select-none items-center justify-center rounded-sm transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
                          active
                            ? "text-ink"
                            : "text-ink-muted hover:bg-hover/70 hover:text-ink",
                        )}
                      >
                        {active ? (
                          <motion.span
                            layoutId="left-rail-nexus-cabin-pill"
                            transition={PILL_TRANSITION}
                            aria-hidden="true"
                            className="pointer-events-none absolute inset-0 rounded-sm bg-surface shadow-raised dark:bg-elevated"
                          />
                        ) : null}
                        <Icon
                          className={cn(
                            "relative z-10 h-4 w-4 shrink-0 transition-colors duration-[var(--dur-fast)]",
                            active
                              ? "text-accent-strong"
                              : "text-ink-muted group-hover/nav:text-ink",
                          )}
                          aria-hidden="true"
                        />
                        {badge.count > 0 ? (
                          <span
                            aria-hidden="true"
                            data-testid={badge.testId}
                            className={cn(
                              "pointer-events-none absolute right-1 top-1 z-10 h-1.5 w-1.5 rounded-full",
                              badge.hasError ? "bg-danger-ink" : "bg-warn-bar",
                            )}
                          />
                        ) : null}
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="right" className="flex items-center gap-1.5">
                      <span>{item.label}</span>
                      {badge.count > 0 ? (
                        <span
                          className={cn(
                            "rounded-full px-1.5 text-caption font-medium metric-num",
                            badge.hasError
                              ? "bg-danger-bg text-danger-ink"
                              : "bg-warn-bg text-warn-ink",
                          )}
                        >
                          {badge.count}
                        </span>
                      ) : null}
                    </TooltipContent>
                  </Tooltip>
                );
              })}
            </nav>
          </>
        )}
      </aside>

      {isCompact ? (
        <DialogPrimitive.Root
          open={compactDrawerOpen}
          onOpenChange={setCompactDrawerOpen}
        >
          <DialogPrimitive.Portal>
            <DialogPrimitive.Overlay
              data-testid="left-rail-compact-scrim"
              className="ui-overlay-motion fixed inset-x-0 bottom-0 top-10 z-30 bg-scrim"
            />
            <DialogPrimitive.Content
              data-testid="left-rail-compact-drawer"
              data-side="left"
              className="ui-sheet-motion fixed bottom-0 left-0 top-10 z-40 flex w-[248px] flex-col overflow-hidden border-r border-line bg-rail text-ink shadow-overlay focus:outline-none"
            >
              <DialogPrimitive.Title className="sr-only">
                {activeLens === "studio" ? "对话列表" : "控制台"}
              </DialogPrimitive.Title>
              <DialogPrimitive.Description className="sr-only">
                {activeLens === "studio"
                  ? "浏览、搜索、新建并切换历史对话。"
                  : "切换控制台工作区。"}
              </DialogPrimitive.Description>

              {activeLens === "studio" ? (
                <>
                  <div className="flex h-12 shrink-0 items-center gap-1.5 border-b border-line px-2.5">
                    <button
                      type="button"
                      data-testid="left-rail-compact-new-conversation-btn"
                      onClick={() => handleNewConversation(true)}
                      className="group/new flex h-8 min-w-0 flex-1 select-none items-center gap-2 rounded-sm px-2 text-control font-medium text-ink transition-colors duration-[var(--dur-fast)] hover:bg-hover/75 active:scale-[0.99] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                    >
                      <span
                        aria-hidden="true"
                        className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-ink text-canvas shadow-raised transition-transform duration-[var(--dur-fast)] group-hover/new:scale-105"
                      >
                        <Plus className="h-3.5 w-3.5 stroke-[2.25]" />
                      </span>
                      <span className="truncate">新建对话</span>
                      <Kbd
                        aria-hidden="true"
                        className="ml-auto opacity-75 transition-opacity duration-[var(--dur-fast)] group-hover/new:opacity-100"
                      >
                        {shortcutLabel("newConversation")}
                      </Kbd>
                    </button>
                    <IconButton
                      label="收起侧栏"
                      shortcut={shortcutLabel("toggleChatSidebar")}
                      size="icon-sm"
                      tooltipSide="right"
                      data-testid="left-rail-compact-close-btn"
                      onClick={() => setCompactDrawerOpen(false)}
                      className="shrink-0 text-ink-muted hover:bg-hover/70 hover:text-ink"
                      icon={<PanelLeftClose className="h-4 w-4" aria-hidden="true" />}
                    />
                  </div>
                  <div className="min-h-0 flex-1 overflow-hidden">
                    <ChatConversationSidebar
                      embedded
                      onSelectComplete={() => setCompactDrawerOpen(false)}
                    />
                  </div>
                </>
              ) : (
                <>
                  <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-line px-3">
                    <span className="truncate text-meta font-medium text-ink-secondary">
                      控制台
                    </span>
                    <IconButton
                      label="收起侧栏"
                      shortcut={shortcutLabel("toggleChatSidebar")}
                      size="icon-sm"
                      tooltipSide="right"
                      data-testid="left-rail-compact-close-btn"
                      onClick={() => setCompactDrawerOpen(false)}
                      className="text-ink-muted hover:bg-hover/70 hover:text-ink"
                      icon={<PanelLeftClose className="h-4 w-4" aria-hidden="true" />}
                    />
                  </div>
                  <nav
                    aria-label="控制台抽屉导航"
                    className="flex flex-1 flex-col gap-1 px-2 py-2.5"
                  >
                    {NEXUS_CABIN_NAV_ITEMS.map((item) => {
                      const Icon = item.icon;
                      const active = nexusCabin === item.id;
                      const badge = resolveCabinBadge(item.id);
                      return (
                        <button
                          key={item.id}
                          type="button"
                          aria-current={active ? "page" : undefined}
                          onClick={() => {
                            setNexusCabin(item.id);
                            setCompactDrawerOpen(false);
                          }}
                          className={cn(
                            "group/nav relative flex h-8 w-full select-none items-center rounded-sm px-2 text-control transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
                            active
                              ? "font-medium text-ink"
                              : "text-ink-secondary hover:bg-hover/60 hover:text-ink",
                          )}
                        >
                          {active ? (
                            <motion.span
                              layoutId="left-rail-compact-nexus-cabin-pill"
                              transition={PILL_TRANSITION}
                              aria-hidden="true"
                              className="pointer-events-none absolute inset-0 rounded-sm bg-surface shadow-raised dark:bg-elevated"
                            />
                          ) : null}
                          <span className="relative z-10 flex w-full min-w-0 items-center gap-2">
                            <Icon
                              className={cn(
                                "h-4 w-4 shrink-0 transition-colors duration-[var(--dur-fast)]",
                                active
                                  ? "text-accent-strong"
                                  : "text-ink-muted group-hover/nav:text-ink",
                              )}
                              aria-hidden="true"
                            />
                            <span className="truncate">{item.label}</span>
                            {badge.count > 0 ? (
                              <span
                                aria-hidden="true"
                                className={cn(
                                  "ml-auto inline-flex h-4 min-w-4 shrink-0 items-center justify-center rounded-full px-1.5 text-caption font-medium metric-num",
                                  badge.hasError
                                    ? "bg-danger-bg text-danger-ink"
                                    : "bg-warn-bg text-warn-ink",
                                )}
                              >
                                {badge.count}
                              </span>
                            ) : null}
                          </span>
                        </button>
                      );
                    })}
                  </nav>
                </>
              )}
            </DialogPrimitive.Content>
          </DialogPrimitive.Portal>
        </DialogPrimitive.Root>
      ) : null}
    </>
  );
}
