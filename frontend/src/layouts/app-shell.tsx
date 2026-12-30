import { type ReactNode, useEffect, useRef, useState } from "react";
import { AppSidebarMountedProvider } from "@/features/chat/chat-layout";
import { useInspectorStore } from "@/features/inspector/inspector-store";
import { useGlobalShortcuts } from "@/hooks/use-global-shortcuts";
import { useDesktopCoreLabel } from "@/layouts/connection-status";
import { LeftRail } from "@/layouts/left-rail";
import { OmniInspectorDock } from "@/layouts/omni-inspector-dock";
import { TopBar } from "@/layouts/top-bar";
import { getChatBridgeClient } from "@/lib/bridge-client";
import {
  createRafResizeBatcher,
  evaluateLayoutTier,
  INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX,
  type LayoutTier,
  resolveLayoutGeometry,
} from "@/lib/layout-hysteresis";
import { useAdminStore } from "@/stores/admin-store";
import { useCapStore } from "@/stores/cap-store";
import {
  getChatDraft,
  NEW_CONVERSATION_DRAFT_KEY,
  setChatDraft,
} from "@/stores/chat-draft-store";
import { useChatStore } from "@/stores/chat-store";
import { useDesktopStore } from "@/stores/desktop-store";
import { useFleetStore } from "@/stores/fleet-store";
import {
  type SettingsSection,
  useNavigationStore,
  type WorkspaceId,
} from "@/stores/navigation-store";
import { parseUInt64Exact } from "@/stores/operation-guard";
import { usePreferencesStore } from "@/stores/preferences-store";
import { usePreviewStore } from "@/stores/preview-store";
import { useSystemStore } from "@/stores/system-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

const DEFAULT_DESKTOP_WIDTH_PX = 1280;

/**
 * Backend deep-link allowlist (`internal/core/app/desktop.go`): maps controlled
 * workspace targets onto the desktop IA without command side effects (INV-030).
 */
type DeepLinkRoute =
  | { workspace: WorkspaceId }
  | { cabin: "pool" }
  | { workspace: "settings"; section: SettingsSection };

export const DEEP_LINK_ROUTES: Readonly<Record<string, DeepLinkRoute>> = {
  quotas: { workspace: "quotas" },
  usage: { workspace: "usage" },
  chat: { workspace: "chat" },
  accounts: { cabin: "pool" },
  connection: { workspace: "settings", section: "connection" },
};

function navigateDeepLink(target: string): void {
  const route = DEEP_LINK_ROUTES[target];
  if (!route) {
    return;
  }
  const nav = useNavigationStore.getState();
  if ("section" in route) {
    nav.openSettings(route.section);
    return;
  }
  if ("cabin" in route) {
    nav.setNexusCabin(route.cabin);
    return;
  }
  nav.setWorkspace(route.workspace);
}

export function AppShell({ children }: { children: ReactNode }) {
  const desktopCoreLabel = useDesktopCoreLabel();
  const shellRef = useRef<HTMLDivElement | null>(null);

  const [viewportWidthPx, setViewportWidthPx] = useState<number>(
    DEFAULT_DESKTOP_WIDTH_PX,
  );
  const [layoutTier, setLayoutTier] = useState<LayoutTier>(() =>
    evaluateLayoutTier(null, DEFAULT_DESKTOP_WIDTH_PX),
  );
  const [preferredInspectorWidthPx, setPreferredInspectorWidthPx] =
    useState<number>(INSPECTOR_TRI_PANE_DEFAULT_WIDTH_PX);

  const tierRef = useRef<LayoutTier>(layoutTier);
  tierRef.current = layoutTier;
  const hasMeasuredRef = useRef(false);

  const activeLens = useNavigationStore((s) => s.activeLens);
  const chatSidebarOpen = useNavigationStore((s) => s.chatSidebarOpen);
  const navInspectorOpen = useNavigationStore((s) => s.inspectorOpen);
  const viewGeneration = useNavigationStore((s) => s.viewGeneration);
  const inspectorStoreOpen = useInspectorStore((s) => s.open);
  const dockedArtifactOpen = usePreviewStore(
    (s) => s.open && s.mode === "docked",
  );

  const refreshHealth = useSystemStore((s) => s.refreshHealth);
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);
  const startWorkspaceSync = useWorkspaceStore((s) => s.startWorkspaceSync);

  const startCapSync = useCapStore((s) => s.startCapSync);
  const syncConnectionEpoch = useCapStore((s) => s.syncConnectionEpoch);
  const startAdminSync = useAdminStore((s) => s.startAdminSync);
  const syncAdminConnectionEpoch = useAdminStore((s) => s.syncConnectionEpoch);
  const syncChatConnectionState = useChatStore((s) => s.syncConnectionState);
  const startDesktopSync = useDesktopStore((s) => s.startDesktopSync);
  const pendingNavigationEvent = useDesktopStore(
    (s) => s.pendingNavigationEvent,
  );
  const consumePendingNavigation = useDesktopStore(
    (s) => s.consumePendingNavigation,
  );

  useGlobalShortcuts();

  useEffect(() => {
    const el = shellRef.current;
    if (!el) {
      return;
    }

    const commitWidth = (rawWidth: number) => {
      if (!Number.isFinite(rawWidth) || rawWidth <= 0) {
        return;
      }
      const nextWidth = Math.floor(rawWidth);
      const prevTier = hasMeasuredRef.current ? tierRef.current : null;
      hasMeasuredRef.current = true;
      const nextTier = evaluateLayoutTier(prevTier, nextWidth);
      tierRef.current = nextTier;
      setViewportWidthPx(nextWidth);
      setLayoutTier(nextTier);
    };

    const initialMeasured = Math.floor(
      el.getBoundingClientRect().width || el.clientWidth,
    );
    if (initialMeasured > 0) {
      commitWidth(initialMeasured);
    }

    const batcher = createRafResizeBatcher(commitWidth);

    let observer: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined") {
      observer = new ResizeObserver((entries) => {
        const latest = entries[entries.length - 1];
        const width = latest?.contentRect.width ?? 0;
        if (width > 0) {
          batcher.schedule(width);
        }
      });
      observer.observe(el);
    }

    const onWindowResize = () => {
      const width =
        el.getBoundingClientRect().width || el.clientWidth || window.innerWidth;
      if (width > 0) {
        batcher.schedule(width);
      }
    };
    window.addEventListener("resize", onWindowResize);

    return () => {
      batcher.cancel();
      observer?.disconnect();
      window.removeEventListener("resize", onWindowResize);
    };
  }, []);

  useEffect(() => {
    void refreshHealth();
  }, [refreshHealth]);

  useEffect(() => {
    let cancelled = false;
    void usePreferencesStore
      .getState()
      .hydrate()
      .then((prefs) => {
        if (prefs && !cancelled) {
          useNavigationStore.getState().applyPreferences(prefs);
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    return startWorkspaceSync();
  }, [startWorkspaceSync]);

  useEffect(() => {
    return startCapSync();
  }, [startCapSync]);

  useEffect(() => {
    return startAdminSync();
  }, [startAdminSync]);

  useEffect(() => {
    return startDesktopSync();
  }, [startDesktopSync]);

  useEffect(() => {
    const fleet = useFleetStore.getState();
    if (fleet.viewGeneration !== viewGeneration) {
      fleet.syncViewGeneration(viewGeneration);
    }
    void fleet.refreshFleetOverview();
  }, [viewGeneration, connectionSnapshot.epoch]);

  useEffect(() => {
    if (!pendingNavigationEvent) {
      return;
    }
    const { nonce, target } = pendingNavigationEvent;
    consumePendingNavigation(nonce);
    navigateDeepLink(target.workspace);

    if (target.workspace === "chat") {
      const chatPort = getChatBridgeClient();
      if (chatPort.isAvailable() && typeof chatPort.loadDraft === "function") {
        void chatPort
          .loadDraft(NEW_CONVERSATION_DRAFT_KEY)
          .then((loaded) => {
            const hostDraft = typeof loaded === "string" ? loaded : "";
            if (!hostDraft) {
              return;
            }
            const currentLocal = getChatDraft(NEW_CONVERSATION_DRAFT_KEY);
            if (
              !currentLocal ||
              (hostDraft !== currentLocal &&
                (hostDraft.length > currentLocal.length ||
                  hostDraft.includes(currentLocal)))
            ) {
              setChatDraft(NEW_CONVERSATION_DRAFT_KEY, hostDraft, {
                skipHostSync: true,
                fromHostHydration: true,
              });
            }
          })
          .catch(() => {});
      }
    }
  }, [pendingNavigationEvent, consumePendingNavigation]);

  useEffect(() => {
    syncConnectionEpoch(connectionSnapshot.epoch, connectionSnapshot.state);
  }, [connectionSnapshot.epoch, connectionSnapshot.state, syncConnectionEpoch]);

  useEffect(() => {
    syncAdminConnectionEpoch(connectionSnapshot.epoch, connectionSnapshot.state);
  }, [
    connectionSnapshot.epoch,
    connectionSnapshot.state,
    syncAdminConnectionEpoch,
  ]);

  useEffect(() => {
    syncChatConnectionState(
      connectionSnapshot.epoch,
      connectionSnapshot.credentialRevision,
      connectionSnapshot.state,
    );
  }, [
    connectionSnapshot.epoch,
    connectionSnapshot.credentialRevision,
    connectionSnapshot.state,
    syncChatConnectionState,
  ]);

  // LNK-05: Synchronously clear stale quota/admin inspector targets when connection epoch advances
  // or resets to unconfigured, before kept-alive child workspaces render or run effects.
  useEffect(() => {
    if (
      useWorkspaceStore.getState().connectionSnapshot.state === "unconfigured" &&
      useNavigationStore.getState().quotaDetailAccountId !== null
    ) {
      useNavigationStore.getState().closeQuotaDetail();
    }
    return useWorkspaceStore.subscribe((state, prevState) => {
      const next = state.connectionSnapshot;
      const prev = prevState.connectionSnapshot;
      if (next === prev) {
        return;
      }
      if (next.state === "unconfigured") {
        if (useNavigationStore.getState().quotaDetailAccountId !== null) {
          useNavigationStore.getState().closeQuotaDetail();
        }
        if (useNavigationStore.getState().adminInspectAccountName !== null) {
          useNavigationStore.getState().clearAdminInspectAccount();
        }
        return;
      }
      if (next.epoch !== prev.epoch) {
        const prevBig = parseUInt64Exact(prev.epoch);
        const nextBig = parseUInt64Exact(next.epoch);
        const advanced =
          prevBig !== null && nextBig !== null
            ? nextBig > prevBig
            : next.epoch !== prev.epoch;
        if (advanced) {
          if (useNavigationStore.getState().quotaDetailAccountId !== null) {
            useNavigationStore.getState().closeQuotaDetail();
          }
          if (useNavigationStore.getState().adminInspectAccountName !== null) {
            useNavigationStore.getState().clearAdminInspectAccount();
          }
        }
      }
    });
  }, []);

  const inspectorOpen = inspectorStoreOpen || navInspectorOpen;
  const prevDockedArtifactOpenRef = useRef(dockedArtifactOpen);
  const prevInspectorOpenRef = useRef(inspectorOpen);

  useEffect(() => {
    const prevDocked = prevDockedArtifactOpenRef.current;
    const prevInspector = prevInspectorOpenRef.current;
    prevDockedArtifactOpenRef.current = dockedArtifactOpen;
    prevInspectorOpenRef.current = inspectorOpen;

    if (dockedArtifactOpen && !prevDocked && inspectorOpen) {
      if (useInspectorStore.getState().open) {
        useInspectorStore.getState().closeInspector();
      }
      if (useNavigationStore.getState().inspectorOpen) {
        useNavigationStore.getState().closeInspector();
      }
      return;
    }

    if (inspectorOpen && !prevInspector && dockedArtifactOpen) {
      void usePreviewStore.getState().closePreview();
    }
  }, [dockedArtifactOpen, inspectorOpen]);

  const effectiveInspectorOpen = inspectorOpen || dockedArtifactOpen;
  const geometry = resolveLayoutGeometry({
    tier: layoutTier,
    lens: activeLens,
    inspectorOpen: effectiveInspectorOpen,
    preferredInspectorWidthPx,
    leftRailUserCollapsed: !chatSidebarOpen,
  });

  const inlineInspectorWidthPx =
    effectiveInspectorOpen && geometry.inspectorMode === "inline_dock"
      ? geometry.inspectorWidthPx
      : 0;
  const centerStageNetWidthPx = Math.max(
    0,
    viewportWidthPx - geometry.leftRailWidthPx - inlineInspectorWidthPx,
  );

  return (
    <div
      ref={shellRef}
      data-testid="app-shell"
      data-layout-tier={geometry.tier}
      data-viewport-width={viewportWidthPx}
      className="flex h-dvh w-full flex-col overflow-hidden bg-canvas text-ink"
    >
      <TopBar />

      <div className="relative flex min-h-0 flex-1 overflow-hidden">
        <LeftRail geometry={geometry} />

        <AppSidebarMountedProvider mounted={true}>
          <main
            id="workspace-main"
            data-testid="center-stage"
            data-layout-tier={geometry.tier}
            data-viewport-width={viewportWidthPx}
            data-center-stage-width={centerStageNetWidthPx}
            className="stage-view-transition relative min-h-0 min-w-0 flex-1 overflow-hidden"
          >
            {children}
          </main>
        </AppSidebarMountedProvider>

        <OmniInspectorDock
          geometry={geometry}
          onResizeWidthPx={setPreferredInspectorWidthPx}
        />
      </div>

      <div role="status" aria-live="polite" className="sr-only">
        {`后台服务：${desktopCoreLabel}`}
      </div>
    </div>
  );
}
