import { create } from "zustand";
import {
  type NormalizedUIPreferences,
  usePreferencesStore,
} from "@/stores/preferences-store";
import { DEFAULT_LOCAL_NODE_ID } from "@/stores/stream-watermark";

export type WorkspaceId = "chat" | "quotas" | "usage" | "admin" | "settings";

export type ActiveLens = "studio" | "nexus";
export type NexusCabin = "traffic" | "pool" | "routing" | "nodes";
export type TopologyMode =
  | "local_federated"
  | "single_remote"
  | "fleet_compare";

export function normalizeNexusCabin(cabin: NexusCabin | "supply"): NexusCabin {
  return cabin === "supply" ? "pool" : cabin;
}
export type InspectorTransitionDir = "push" | "pop" | "instant";
export type InspectorLevel = "L0" | "L1" | "L2" | "L3" | "artifact";
export type InspectorKind =
  | "trace"
  | "account"
  | "route-dry-run"
  | "change-plan"
  | "artifact"
  | (string & {});

export interface InspectorRoute {
  readonly id: string;
  readonly kind: InspectorKind;
  readonly level?: InspectorLevel;
  readonly title?: string;
  readonly nodeId?: string;
  readonly targetId?: string;
  readonly triggerId?: string | null;
  readonly params?: Readonly<Record<string, unknown>>;
}

export const MAX_INSPECTOR_STACK_DEPTH = 4;

export const NEXUS_CABIN_ORDER: readonly NexusCabin[] = [
  "pool",
  "traffic",
  "routing",
  "nodes",
];

export const NEXUS_CABIN_LABELS: Readonly<Record<NexusCabin, string>> = {
  pool: "额度与账号",
  traffic: "用量与日志",
  routing: "本机代理",
  nodes: "服务管理",
};

export type UsageLogsSubView = "overview" | "requests" | "logs";
export type LocalProxySubView = "quickstart" | "routing" | "mcp";
export type ServerManageSubView =
  | "overview"
  | "providers"
  | "client-keys"
  | "config";

export type AdminSection =
  | "overview"
  | "accounts"
  | "providers"
  | "config"
  | "plugins"
  | "logs";

export const ADMIN_SECTION_LABELS: Readonly<Record<AdminSection, string>> = {
  overview: "连接与概览",
  accounts: "账号与授权",
  providers: "模型渠道",
  config: "运行设置",
  plugins: "服务端扩展",
  logs: "服务日志",
};

export type SettingsSection =
  | "connection"
  | "inference"
  | "web"
  | "appearance"
  | "library"
  | "desktop"
  | "advanced";

export const SETTINGS_SECTION_LABELS: Readonly<
  Record<SettingsSection, string>
> = {
  connection: "服务连接",
  inference: "对话与模型",
  web: "联网搜索",
  appearance: "外观",
  library: "记忆与技能",
  desktop: "桌面与通知",
  advanced: "高级与诊断",
};

export type ResolvedTheme = "light" | "dark";
export type ThemePreference = "system" | "light" | "dark";
/** Kept exported for chart/component consumers; resolved theme is always `"light" | "dark"`. */
export type ThemeMode = ResolvedTheme;

export type QuotaDisplayMode = "remaining" | "used";
export type QuotaView = "cards" | "table";

const THEME_CYCLE: Readonly<Record<ThemePreference, ThemePreference>> = {
  system: "light",
  light: "dark",
  dark: "system",
};

export function nexusCabinToWorkspace(cabin: NexusCabin): WorkspaceId {
  switch (cabin) {
    case "traffic":
      return "usage";
    case "pool":
      return "quotas";
    case "routing":
      return "admin";
    case "nodes":
      return "settings";
  }
}

export function adminSectionToNexusCabin(section: AdminSection): NexusCabin {
  switch (section) {
    case "accounts":
      return "pool";
    case "logs":
      return "traffic";
    case "overview":
    case "providers":
    case "config":
    case "plugins":
      return "nodes";
  }
}

export function workspaceToLensAndCabin(
  workspace: WorkspaceId,
  currentCabin: NexusCabin,
): { readonly activeLens: ActiveLens; readonly nexusCabin: NexusCabin } {
  switch (workspace) {
    case "chat":
      return { activeLens: "studio", nexusCabin: currentCabin };
    case "usage":
      return { activeLens: "nexus", nexusCabin: "traffic" };
    case "quotas":
      return { activeLens: "nexus", nexusCabin: "pool" };
    case "admin":
      return { activeLens: "nexus", nexusCabin: "routing" };
    case "settings":
      return { activeLens: "nexus", nexusCabin: "nodes" };
  }
}

export interface PushInspectorOptions {
  readonly triggerId?: string | null;
}

export interface NavigationState {
  activeWorkspace: WorkspaceId;
  /** Workspaces mounted at least once; kept alive (hidden) after first visit. */
  visitedWorkspaces: readonly WorkspaceId[];
  /** 5A-Refined primary lens (`"studio"` <-> `"chat"`, `"nexus"` <-> 4 control cabins). */
  activeLens: ActiveLens;
  nexusCabin: NexusCabin;
  topologyMode: TopologyMode;
  selectedRemoteNodeId: string | null;
  /** Monotonic local observation counter bumped on topology / remote-node switch. */
  viewGeneration: number;
  privacyShieldEnabled: boolean;
  settingsModalOpen: boolean;
  /** Optional guard returning `false` when unsaved edits block closing SettingsModal. */
  settingsCloseGuard: (() => boolean) | null;

  usageSubView: UsageLogsSubView;
  usageModelFilter: string;
  proxySubView: LocalProxySubView;
  serverSubView: ServerManageSubView;

  /** Right-dock `Omni-Inspector` directional stack (max depth 4). */
  inspectorStack: readonly InspectorRoute[];
  inspectorOpen: boolean;
  inspectorTransitionDir: InspectorTransitionDir;
  inspectorTriggerId: string | null;

  adminSection: AdminSection;
  /** Transient target account name/id when jumping into Admin -> Accounts inspector. */
  adminInspectAccountName: string | null;
  settingsSection: SettingsSection;
  /** Quota detail inspector target; survives workspace switches. */
  quotaDetailAccountId: string | null;
  quotaPresetSearch: string;
  themeMode: ThemePreference;
  theme: ResolvedTheme;
  quotaDisplayMode: QuotaDisplayMode;
  quotaView: QuotaView;
  chatSidebarOpen: boolean;
  connectionSheetOpen: boolean;
  commandPaletteOpen: boolean;
  shortcutsHelpOpen: boolean;
  /** Monotonic trigger for `Ctrl+Shift+M`; the chat model picker reacts to changes. */
  modelPickerRequestTick: number;
  /** First-run guide closed (completed or "稍后配置"); session memory only. */
  onboardingDismissed: boolean;

  dismissOnboarding: () => void;
  setWorkspace: (workspace: WorkspaceId) => void;
  setActiveLens: (lens: ActiveLens) => void;
  setNexusCabin: (cabin: NexusCabin) => void;
  setTopologyMode: (
    mode: TopologyMode,
    remoteNodeId?: string | null,
  ) => number;
  setSelectedRemoteNodeId: (nodeId: string | null) => number;
  advanceViewGeneration: () => number;
  getObservedNodeId: () => string;
  setPrivacyShieldEnabled: (enabled: boolean) => void;
  setSettingsModalOpen: (open: boolean) => void;
  setSettingsCloseGuard: (guard: (() => boolean) | null) => void;
  requestCloseSettingsModal: () => boolean;
  openUsageAndLogs: (subView?: UsageLogsSubView, modelFilter?: string) => void;
  clearUsageModelFilter: () => void;
  openLocalProxy: (subView?: LocalProxySubView) => void;
  openServerManage: (subView?: ServerManageSubView) => void;

  pushInspector: (
    route: InspectorRoute,
    triggerOrOptions?: string | null | PushInspectorOptions,
  ) => void;
  popInspector: () => string | null;
  replaceInspectorInstant: (
    route: InspectorRoute,
    triggerId?: string | null,
  ) => void;
  closeInspector: () => string | null;

  openAdmin: (section?: AdminSection, accountName?: string | null) => void;
  clearAdminInspectAccount: () => void;
  openSettings: (section?: SettingsSection) => void;
  openQuotaDetail: (accountId: string) => void;
  closeQuotaDetail: () => void;
  jumpToQuotaFilter: (query: string) => void;
  clearQuotaPresetSearch: () => void;
  setThemeMode: (mode: ThemePreference) => void;
  setTheme: (mode: ThemePreference) => void;
  toggleTheme: () => void;
  setQuotaDisplayMode: (mode: QuotaDisplayMode) => void;
  setQuotaView: (view: QuotaView) => void;
  toggleChatSidebar: () => void;
  setChatSidebarOpen: (open: boolean) => void;
  setConnectionSheetOpen: (open: boolean) => void;
  setCommandPaletteOpen: (open: boolean) => void;
  setShortcutsHelpOpen: (open: boolean) => void;
  requestModelPicker: () => void;
  /** Applies hydrated preferences without writing them back. */
  applyPreferences: (prefs: NormalizedUIPreferences) => void;
  /**
   * Tests mount an established workspace by default (`onboardingDismissed: true`);
   * pass `{ onboardingDismissed: false }` to exercise the real first-run state.
   */
  resetNavigationForTest: (options?: { onboardingDismissed?: boolean }) => void;
}

const DEFAULT_WORKSPACE: WorkspaceId = "chat";

const DARK_MEDIA_QUERY = "(prefers-color-scheme: dark)";

function resolveSystemTheme(): ResolvedTheme {
  if (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function"
  ) {
    try {
      return window.matchMedia(DARK_MEDIA_QUERY).matches ? "dark" : "light";
    } catch {
      return "light";
    }
  }
  return "light";
}

function syncDocumentTheme(theme: ResolvedTheme): void {
  if (typeof document === "undefined") {
    return;
  }
  document.documentElement.classList.toggle("dark", theme === "dark");
}

function syncDocumentPrivacyShield(enabled: boolean): void {
  if (typeof document === "undefined") {
    return;
  }
  if (enabled) {
    document.documentElement.dataset.privacyShield = "true";
  } else {
    delete document.documentElement.dataset.privacyShield;
  }
}

let detachSystemMediaListener: (() => void) | null = null;

function clearSystemMediaListener(): void {
  if (detachSystemMediaListener) {
    detachSystemMediaListener();
    detachSystemMediaListener = null;
  }
}

function persistPreferences(patch: Partial<NormalizedUIPreferences>): void {
  usePreferencesStore.getState().update(patch);
}

function withVisited(
  visited: readonly WorkspaceId[],
  workspace: WorkspaceId,
): readonly WorkspaceId[] {
  return visited.includes(workspace) ? visited : [...visited, workspace];
}

function normalizeOptionalNodeId(raw: string | null | undefined): string | null {
  if (typeof raw !== "string") {
    return null;
  }
  const trimmed = raw.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function extractTriggerId(
  triggerOrOptions: string | null | PushInspectorOptions | undefined,
): string | null | undefined {
  if (triggerOrOptions === undefined) {
    return undefined;
  }
  if (typeof triggerOrOptions === "string" || triggerOrOptions === null) {
    return triggerOrOptions;
  }
  return triggerOrOptions.triggerId;
}

export const useNavigationStore = create<NavigationState>((set, get) => {
  const attachSystemMediaListener = () => {
    clearSystemMediaListener();
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return;
    }
    const mql = window.matchMedia(DARK_MEDIA_QUERY);
    const handleChange = (ev?: MediaQueryListEvent) => {
      if (get().themeMode !== "system") {
        return;
      }
      const matches =
        typeof ev?.matches === "boolean" ? ev.matches : mql.matches;
      const nextResolved: ResolvedTheme = matches ? "dark" : "light";
      syncDocumentTheme(nextResolved);
      set({ theme: nextResolved });
    };

    if (typeof mql.addEventListener === "function") {
      mql.addEventListener("change", handleChange);
      detachSystemMediaListener = () => {
        mql.removeEventListener("change", handleChange);
      };
    } else if (typeof mql.addListener === "function") {
      mql.addListener(handleChange);
      detachSystemMediaListener = () => {
        mql.removeListener(handleChange);
      };
    }
  };

  const applyThemePreference = (mode: ThemePreference) => {
    if (mode === "system") {
      const resolved = resolveSystemTheme();
      attachSystemMediaListener();
      syncDocumentTheme(resolved);
      set({ themeMode: "system", theme: resolved });
      return;
    }
    clearSystemMediaListener();
    syncDocumentTheme(mode);
    set({ themeMode: mode, theme: mode });
  };

  const setThemeAndPersist = (mode: ThemePreference) => {
    applyThemePreference(mode);
    persistPreferences({ themeMode: mode });
  };

  const openSettings = (section: SettingsSection = get().settingsSection) => {
    set((state) => ({
      activeWorkspace: "settings",
      settingsSection: section,
      settingsModalOpen: true,
      visitedWorkspaces: withVisited(state.visitedWorkspaces, "settings"),
    }));
  };

  const initialResolved = resolveSystemTheme();
  syncDocumentTheme(initialResolved);

  const initialState = () => ({
    activeWorkspace: DEFAULT_WORKSPACE,
    visitedWorkspaces: [DEFAULT_WORKSPACE] as readonly WorkspaceId[],
    activeLens: "studio" as ActiveLens,
    nexusCabin: "pool" as NexusCabin,
    topologyMode: "local_federated" as TopologyMode,
    selectedRemoteNodeId: null as string | null,
    viewGeneration: 1,
    privacyShieldEnabled: false,
    settingsModalOpen: false,
    settingsCloseGuard: null as (() => boolean) | null,
    usageSubView: "overview" as UsageLogsSubView,
    usageModelFilter: "",
    proxySubView: "quickstart" as LocalProxySubView,
    serverSubView: "overview" as ServerManageSubView,
    inspectorStack: [] as readonly InspectorRoute[],
    inspectorOpen: false,
    inspectorTransitionDir: "push" as InspectorTransitionDir,
    inspectorTriggerId: null as string | null,
    adminSection: "overview" as AdminSection,
    adminInspectAccountName: null as string | null,
    settingsSection: "connection" as SettingsSection,
    quotaDetailAccountId: null,
    quotaPresetSearch: "",
    quotaDisplayMode: "remaining" as QuotaDisplayMode,
    quotaView: "table" as QuotaView,
    chatSidebarOpen: true,
    connectionSheetOpen: false,
    commandPaletteOpen: false,
    shortcutsHelpOpen: false,
    modelPickerRequestTick: 0,
  });

  return {
    ...initialState(),
    onboardingDismissed: false,
    themeMode: "system",
    theme: initialResolved,

    dismissOnboarding: () => {
      set({ onboardingDismissed: true });
    },

    setWorkspace: (workspace) => {
      set((state) => {
        if (workspace === "settings") {
          return {
            activeWorkspace: "settings",
            settingsModalOpen: true,
            visitedWorkspaces: withVisited(state.visitedWorkspaces, "settings"),
          };
        }
        const synced = workspaceToLensAndCabin(workspace, state.nexusCabin);
        return {
          activeWorkspace: workspace,
          activeLens: synced.activeLens,
          nexusCabin: synced.nexusCabin,
          settingsModalOpen: false,
          ...(workspace === "usage" ? { usageSubView: "overview" as const } : {}),
          ...(workspace === "admin" ? { proxySubView: "quickstart" as const } : {}),
          visitedWorkspaces: withVisited(state.visitedWorkspaces, workspace),
        };
      });
    },

    setActiveLens: (lens) => {
      set((state) => {
        if (lens === "studio") {
          return {
            activeLens: "studio",
            activeWorkspace: "chat",
            settingsModalOpen: false,
            visitedWorkspaces: withVisited(state.visitedWorkspaces, "chat"),
          };
        }
        const targetWorkspace = nexusCabinToWorkspace(state.nexusCabin);
        return {
          activeLens: "nexus",
          activeWorkspace: targetWorkspace,
          settingsModalOpen: false,
          visitedWorkspaces: withVisited(
            state.visitedWorkspaces,
            targetWorkspace,
          ),
        };
      });
    },

    setNexusCabin: (cabin) => {
      const normalized = normalizeNexusCabin(cabin);
      set((state) => {
        const targetWorkspace = nexusCabinToWorkspace(normalized);
        return {
          activeLens: "nexus",
          nexusCabin: normalized,
          activeWorkspace: targetWorkspace,
          settingsModalOpen: false,
          visitedWorkspaces: withVisited(
            state.visitedWorkspaces,
            targetWorkspace,
          ),
        };
      });
    },

    setTopologyMode: (mode, remoteNodeId) => {
      const state = get();
      const nextRemoteId =
        remoteNodeId !== undefined
          ? normalizeOptionalNodeId(remoteNodeId)
          : state.selectedRemoteNodeId;
      if (
        mode === state.topologyMode &&
        nextRemoteId === state.selectedRemoteNodeId
      ) {
        return state.viewGeneration;
      }
      const nextGen = state.viewGeneration + 1;
      set({
        topologyMode: mode,
        selectedRemoteNodeId: nextRemoteId,
        viewGeneration: nextGen,
      });
      return nextGen;
    },

    setSelectedRemoteNodeId: (nodeId) => {
      const state = get();
      const normalized = normalizeOptionalNodeId(nodeId);
      if (normalized === state.selectedRemoteNodeId) {
        return state.viewGeneration;
      }
      const nextGen = state.viewGeneration + 1;
      set({
        selectedRemoteNodeId: normalized,
        viewGeneration: nextGen,
      });
      return nextGen;
    },

    advanceViewGeneration: () => {
      const nextGen = get().viewGeneration + 1;
      set({ viewGeneration: nextGen });
      return nextGen;
    },

    getObservedNodeId: () => {
      const { topologyMode, selectedRemoteNodeId } = get();
      if (topologyMode === "single_remote" && selectedRemoteNodeId) {
        return selectedRemoteNodeId;
      }
      return DEFAULT_LOCAL_NODE_ID;
    },

    setPrivacyShieldEnabled: (enabled) => {
      const next = Boolean(enabled);
      syncDocumentPrivacyShield(next);
      set({ privacyShieldEnabled: next });
    },

    setSettingsCloseGuard: (guard) => {
      set({ settingsCloseGuard: guard });
    },

    requestCloseSettingsModal: () => {
      const guard = get().settingsCloseGuard;
      if (guard && guard() === false) {
        return false;
      }
      get().setSettingsModalOpen(false);
      return true;
    },

    openUsageAndLogs: (subView = "overview", modelFilter) => {
      set((state) => ({
        activeWorkspace: "usage",
        activeLens: "nexus",
        nexusCabin: "traffic",
        usageSubView: subView,
        ...(modelFilter !== undefined
          ? { usageModelFilter: modelFilter.trim() }
          : {}),
        ...(subView === "logs" ? { adminSection: "logs" as const } : {}),
        settingsModalOpen: false,
        visitedWorkspaces: withVisited(state.visitedWorkspaces, "usage"),
      }));
    },

    clearUsageModelFilter: () => {
      set({ usageModelFilter: "" });
    },

    openLocalProxy: (subView = "quickstart") => {
      set((state) => ({
        activeWorkspace: "admin",
        activeLens: "nexus",
        nexusCabin: "routing",
        proxySubView: subView,
        settingsModalOpen: false,
        visitedWorkspaces: withVisited(state.visitedWorkspaces, "admin"),
      }));
    },

    openServerManage: (subView = "overview") => {
      const mappedAdminSection: AdminSection =
        subView === "providers" || subView === "client-keys"
          ? "providers"
          : subView === "config"
            ? "config"
            : "overview";
      set((state) => ({
        activeWorkspace: "admin",
        activeLens: "nexus",
        nexusCabin: "nodes",
        serverSubView: subView,
        adminSection: mappedAdminSection,
        settingsModalOpen: false,
        visitedWorkspaces: withVisited(state.visitedWorkspaces, "admin"),
      }));
    },

    setSettingsModalOpen: (open) => {
      const next = Boolean(open);
      set((state) => {
        if (next) {
          return {
            settingsModalOpen: true,
            activeWorkspace: "settings",
            visitedWorkspaces: withVisited(state.visitedWorkspaces, "settings"),
          };
        }
        const fallbackWorkspace =
          state.activeLens === "studio"
            ? "chat"
            : nexusCabinToWorkspace(state.nexusCabin);
        return {
          settingsModalOpen: false,
          activeWorkspace:
            state.activeWorkspace === "settings"
              ? fallbackWorkspace
              : state.activeWorkspace,
        };
      });
    },

    pushInspector: (route, triggerOrOptions) => {
      const explicitTrigger = extractTriggerId(triggerOrOptions);
      set((state) => {
        const wasEmpty = state.inspectorStack.length === 0;
        const nextStack =
          state.inspectorStack.length >= MAX_INSPECTOR_STACK_DEPTH
            ? [
                ...state.inspectorStack.slice(0, MAX_INSPECTOR_STACK_DEPTH - 1),
                route,
              ]
            : [...state.inspectorStack, route];
        const nextTriggerId = wasEmpty
          ? explicitTrigger !== undefined
            ? explicitTrigger
            : (route.triggerId ?? null)
          : (state.inspectorTriggerId ??
            explicitTrigger ??
            route.triggerId ??
            null);
        return {
          inspectorStack: nextStack,
          inspectorOpen: true,
          inspectorTransitionDir: "push",
          inspectorTriggerId: nextTriggerId,
        };
      });
    },

    popInspector: () => {
      const state = get();
      if (state.inspectorStack.length <= 1) {
        return get().closeInspector();
      }
      set({
        inspectorStack: state.inspectorStack.slice(0, -1),
        inspectorOpen: true,
        inspectorTransitionDir: "pop",
      });
      return null;
    },

    replaceInspectorInstant: (route, triggerId) => {
      set((state) => {
        const nextStack =
          state.inspectorStack.length === 0
            ? [route]
            : [...state.inspectorStack.slice(0, -1), route];
        const nextTriggerId =
          state.inspectorStack.length === 0
            ? triggerId !== undefined
              ? triggerId
              : (route.triggerId ?? null)
            : (state.inspectorTriggerId ?? triggerId ?? route.triggerId ?? null);
        return {
          inspectorStack: nextStack,
          inspectorOpen: true,
          inspectorTransitionDir: "instant",
          inspectorTriggerId: nextTriggerId,
        };
      });
    },

    closeInspector: () => {
      const previousTriggerId = get().inspectorTriggerId;
      set({
        inspectorStack: [],
        inspectorOpen: false,
        inspectorTransitionDir: "pop",
        inspectorTriggerId: null,
      });
      return previousTriggerId;
    },

    openAdmin: (section, accountName) => {
      const trimmedAccount =
        typeof accountName === "string" && accountName.trim().length > 0
          ? accountName.trim()
          : null;
      const targetSection =
        section ?? (trimmedAccount ? "accounts" : get().adminSection);
      const targetCabin = adminSectionToNexusCabin(targetSection);
      const nextServerSubView: ServerManageSubView | undefined =
        targetSection === "overview"
          ? "overview"
          : targetSection === "providers"
            ? "providers"
            : targetSection === "config" || targetSection === "plugins"
              ? "config"
              : undefined;
      set((state) => ({
        activeWorkspace: "admin",
        activeLens: "nexus",
        nexusCabin: targetCabin,
        settingsModalOpen: false,
        adminSection: targetSection,
        adminInspectAccountName: trimmedAccount,
        ...(targetSection === "logs" ? { usageSubView: "logs" as const } : {}),
        ...(nextServerSubView ? { serverSubView: nextServerSubView } : {}),
        visitedWorkspaces: withVisited(state.visitedWorkspaces, "admin"),
      }));
    },

    clearAdminInspectAccount: () => {
      set({ adminInspectAccountName: null });
    },

    openSettings,

    openQuotaDetail: (accountId) => {
      set({ quotaDetailAccountId: accountId });
    },

    closeQuotaDetail: () => {
      set({ quotaDetailAccountId: null });
    },

    jumpToQuotaFilter: (query) => {
      set((state) => ({
        activeWorkspace: "quotas",
        activeLens: "nexus",
        nexusCabin: "pool",
        settingsModalOpen: false,
        visitedWorkspaces: withVisited(state.visitedWorkspaces, "quotas"),
        quotaPresetSearch: query.trim(),
      }));
    },

    clearQuotaPresetSearch: () => {
      set({ quotaPresetSearch: "" });
    },

    setThemeMode: setThemeAndPersist,

    setTheme: setThemeAndPersist,

    toggleTheme: () => {
      setThemeAndPersist(THEME_CYCLE[get().themeMode]);
    },

    setQuotaDisplayMode: (mode) => {
      set({ quotaDisplayMode: mode });
      persistPreferences({ quotaDisplayMode: mode });
    },

    setQuotaView: (view) => {
      set({ quotaView: view });
      persistPreferences({ quotaView: view });
    },

    toggleChatSidebar: () => {
      get().setChatSidebarOpen(!get().chatSidebarOpen);
    },

    setChatSidebarOpen: (open) => {
      set({ chatSidebarOpen: open });
      persistPreferences({ chatSidebarOpen: open });
    },

    setConnectionSheetOpen: (open) => {
      set({ connectionSheetOpen: open });
    },

    setCommandPaletteOpen: (open) => {
      set({ commandPaletteOpen: open });
    },

    setShortcutsHelpOpen: (open) => {
      set({ shortcutsHelpOpen: open });
    },

    requestModelPicker: () => {
      set((state) => ({
        activeWorkspace: "chat",
        activeLens: "studio",
        settingsModalOpen: false,
        visitedWorkspaces: withVisited(state.visitedWorkspaces, "chat"),
        modelPickerRequestTick: state.modelPickerRequestTick + 1,
      }));
    },

    applyPreferences: (prefs) => {
      if (prefs.themeMode !== get().themeMode) {
        applyThemePreference(prefs.themeMode);
      }
      set({
        quotaDisplayMode: prefs.quotaDisplayMode,
        quotaView: prefs.quotaView,
        chatSidebarOpen: prefs.chatSidebarOpen,
      });
    },

    resetNavigationForTest: ({ onboardingDismissed = true } = {}) => {
      clearSystemMediaListener();
      usePreferencesStore.getState().resetPreferencesForTest();
      const resolved = resolveSystemTheme();
      attachSystemMediaListener();
      syncDocumentTheme(resolved);
      syncDocumentPrivacyShield(false);
      set({
        ...initialState(),
        onboardingDismissed,
        themeMode: "system",
        theme: resolved,
      });
    },
  };
});
