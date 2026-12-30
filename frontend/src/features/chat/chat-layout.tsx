import {
  createContext,
  type ReactNode,
  type RefObject,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { useNavigationStore } from "@/stores/navigation-store";

/** Below this standalone chat-container width the conversation list moves into a left drawer. */
export const CHAT_NARROW_BREAKPOINT_PX = 900;

/**
 * Set to `true` by `AppShell` where `AppSidebar` already hosts the unified
 * conversation list. Standalone `<ChatWorkspace />` / `<ChatLayout />` mounts
 * in unit tests default to `false` and automatically render a fallback sidebar.
 */
const AppSidebarMountedContext = createContext(false);

export function AppSidebarMountedProvider({
  mounted,
  children,
}: {
  mounted: boolean;
  children: ReactNode;
}) {
  return (
    <AppSidebarMountedContext.Provider value={mounted}>
      {children}
    </AppSidebarMountedContext.Provider>
  );
}

export function useAppSidebarMounted(): boolean {
  return useContext(AppSidebarMountedContext);
}

export interface ChatLayoutContextValue {
  /** Narrow/mobile mode: the sidebar lives in a left `Sheet` drawer instead of a column. */
  narrow: boolean;
  /** Whether `AppShell` currently mounts the unified desktop `AppSidebar`. */
  appSidebarMounted: boolean;
  sidebarVisible: boolean;
  toggleSidebar: () => void;
  closeDrawer: () => void;
}

const ChatLayoutContext = createContext<ChatLayoutContextValue>({
  narrow: false,
  appSidebarMounted: false,
  sidebarVisible: true,
  toggleSidebar: () => {},
  closeDrawer: () => {},
});

export function useChatLayout(): ChatLayoutContextValue {
  return useContext(ChatLayoutContext);
}

/** Observes the chat container (not the window) for standalone fallback responsive switching. */
function useContainerNarrow(ref: RefObject<HTMLElement | null>): boolean {
  // Unknown width (before the first observation) counts as wide.
  const [narrow, setNarrow] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") {
      return;
    }
    const ro = new ResizeObserver((entries) => {
      const width = entries[entries.length - 1]?.contentRect.width ?? 0;
      if (width > 0) {
        setNarrow(width < CHAT_NARROW_BREAKPOINT_PX);
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [ref]);
  return narrow;
}

/**
 * Full-height chat workspace frame:
 * - Inside desktop `AppShell` (`appSidebarMounted = true`), `AppSidebar` owns the
 *   unified left sidebar so no duplicate column is rendered here.
 * - On standalone `< 900px` containers, renders a zero-padding left `Sheet` drawer
 *   (`bodyClassName="p-0"`).
 * - In standalone `<ChatWorkspace />` unit tests at wide width, renders a fallback
 *   `260px` `bg-sidebar` column so conversation controls remain directly accessible.
 */
export function ChatLayout({
  sidebar,
  children,
  rightPanel,
}: {
  sidebar: ReactNode;
  children: ReactNode;
  rightPanel?: ReactNode;
}) {
  const rootRef = useRef<HTMLDivElement | null>(null);
  const appSidebarMounted = useContext(AppSidebarMountedContext);
  const containerNarrow = useContainerNarrow(rootRef);
  const narrow = !appSidebarMounted && containerNarrow;

  const sidebarOpen = useNavigationStore((s) => s.chatSidebarOpen);
  const toggleChatSidebar = useNavigationStore((s) => s.toggleChatSidebar);
  const [drawerOpen, setDrawerOpen] = useState(false);

  // In drawer mode `Ctrl+[` (which flips the persisted preference) toggles the drawer.
  const lastSidebarOpenRef = useRef(sidebarOpen);
  useEffect(() => {
    if (lastSidebarOpenRef.current === sidebarOpen) {
      return;
    }
    lastSidebarOpenRef.current = sidebarOpen;
    if (narrow) {
      setDrawerOpen((v) => !v);
    }
  }, [narrow, sidebarOpen]);

  useEffect(() => {
    if (!narrow) {
      setDrawerOpen(false);
    }
  }, [narrow]);

  const value: ChatLayoutContextValue = {
    narrow,
    appSidebarMounted,
    sidebarVisible: narrow ? drawerOpen : sidebarOpen,
    toggleSidebar: narrow ? () => setDrawerOpen((v) => !v) : toggleChatSidebar,
    closeDrawer: () => setDrawerOpen(false),
  };

  return (
    <ChatLayoutContext.Provider value={value}>
      <div
        ref={rootRef}
        data-testid="chat-layout"
        data-layout={narrow ? "narrow" : "wide"}
        className="@container flex h-full min-h-0 w-full overflow-hidden bg-canvas"
      >
        {!appSidebarMounted && !narrow && sidebarOpen ? (
          <aside
            aria-label="对话列表"
            data-testid="chat-sidebar-column"
            className="flex w-[260px] shrink-0 flex-col border-r border-line bg-sidebar"
          >
            {sidebar}
          </aside>
        ) : null}

        <div className="flex min-w-0 flex-1 flex-col">{children}</div>

        {rightPanel ? (
          <aside
            aria-label="详情面板"
            data-testid="chat-right-panel"
            className="hidden w-80 shrink-0 flex-col overflow-y-auto border-l border-line @[1100px]:flex"
          >
            {rightPanel}
          </aside>
        ) : null}

        {narrow ? (
          <Sheet open={drawerOpen} onOpenChange={setDrawerOpen}>
            <SheetContent
              side="left"
              title="对话列表"
              bodyClassName="p-0"
              data-testid="chat-sidebar-sheet"
              className="w-[min(88vw,300px)] bg-sidebar md:w-72"
            >
              {sidebar}
            </SheetContent>
          </Sheet>
        ) : null}
      </div>
    </ChatLayoutContext.Provider>
  );
}
