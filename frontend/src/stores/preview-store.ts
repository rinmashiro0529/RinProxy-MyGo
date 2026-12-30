import { Channel, isMyGo } from "mygo-runtime";
import { create } from "zustand";
import {
  type Bounds,
  type PreviewCapabilities,
  type PreviewOpen,
  PreviewService,
  type State as PreviewWireState,
} from "@/bindings/system";
import type { ArtifactKind } from "@/components/markdown/fenced-blocks";
import { useNavigationStore } from "@/stores/navigation-store";

export type PreviewMode = "docked" | "standalone";
export type PreviewNetworkMode = "offline" | "public-cdn";
export type PreviewViewport = "fit" | "desktop" | "tablet" | "mobile";
export type PreviewTheme = "light" | "dark";
export type PreviewViewTab = "preview" | "source";

export const DEFAULT_DRAWER_WIDTH = 520;
export const MIN_DRAWER_WIDTH = 380;
export const MAX_DRAWER_WIDTH = 760;
export const MIN_DYNAMIC_DRAWER_WIDTH = 360;
export const MIN_CHAT_CONTENT_WIDTH = 420;
export const MIN_PREVIEW_ZOOM = 0.5;
export const MAX_PREVIEW_ZOOM = 2.0;
export const PREVIEW_ZOOM_STEP = 0.25;

export interface PreviewBridgePort {
  isAvailable(): boolean;
  capabilities(): Promise<PreviewCapabilities>;
  getState(): Promise<PreviewWireState>;
  open(req: PreviewOpen): Promise<PreviewWireState>;
  close(): Promise<void>;
  setDockedBounds(bounds: Bounds): Promise<PreviewWireState>;
  setMode(mode: PreviewMode): Promise<PreviewWireState>;
  setNetworkMode(mode: PreviewNetworkMode): Promise<PreviewWireState>;
  setViewport(viewport: PreviewViewport): Promise<PreviewWireState>;
  setZoom(zoom: number): Promise<PreviewWireState>;
  setTheme(theme: PreviewTheme): Promise<PreviewWireState>;
  reload(): Promise<PreviewWireState>;
  openDevTools(): Promise<PreviewWireState>;
  export(): Promise<void>;
  watchState(
    onState: (state: PreviewWireState) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
}

export const hostPreviewAdapter: PreviewBridgePort = {
  isAvailable: () => isMyGo(),
  capabilities: () => PreviewService.capabilities(),
  getState: () => PreviewService.getState(),
  open: (req) => PreviewService.open(req),
  close: () => PreviewService.close(),
  setDockedBounds: (bounds) => PreviewService.setDockedBounds(bounds),
  setMode: (mode) => PreviewService.setMode(mode),
  setNetworkMode: (mode) => PreviewService.setNetworkMode(mode),
  setViewport: (viewport) => PreviewService.setViewport(viewport),
  setZoom: (zoom) => PreviewService.setZoom(zoom),
  setTheme: (theme) => PreviewService.setTheme(theme),
  reload: () => PreviewService.reload(),
  openDevTools: () => PreviewService.openDevTools(),
  export: () => PreviewService.export(),
  watchState(onState, onDone) {
    if (!isMyGo()) {
      queueMicrotask(() => onDone?.(new Error("host_runtime_unavailable")));
      return () => {};
    }
    let closed = false;
    const ch = new Channel<PreviewWireState>((state) => {
      if (!closed) {
        onState(state);
      }
    });
    void PreviewService.watchState(ch).then(
      () => {
        if (!closed) onDone?.();
      },
      (err) => {
        if (!closed) onDone?.(err);
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
};

let activePreviewBridgeOverride: PreviewBridgePort | null = null;

export function getPreviewBridgeClient(): PreviewBridgePort {
  return activePreviewBridgeOverride ?? hostPreviewAdapter;
}

export function setPreviewBridgeClient(port: PreviewBridgePort): void {
  activePreviewBridgeOverride = port;
}

export function resetPreviewBridgeClient(): void {
  activePreviewBridgeOverride = null;
}

export interface OpenArtifactInput {
  conversationId: string;
  messageId: string;
  blockIndex: number;
  kind: ArtifactKind;
  title: string;
  code: string;
  lineCount: number;
  hasScript: boolean;
  mode?: PreviewMode;
  theme?: PreviewTheme;
  bounds?: Bounds;
}

const EMPTY_BOUNDS: Bounds = {
  x: 0,
  y: 0,
  width: 0,
  height: 0,
  dpr: 1,
  visible: false,
};

function clampDpr(raw: number | undefined): number {
  if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) {
    return 1;
  }
  return Math.min(8, Math.round(raw * 100) / 100);
}

function getCurrentDpr(): number {
  if (typeof window === "undefined") {
    return 1;
  }
  return clampDpr(window.devicePixelRatio);
}

function sanitizeBounds(raw: Bounds): Bounds {
  const x = Number.isFinite(raw.x) ? Math.round(raw.x) : 0;
  const y = Number.isFinite(raw.y) ? Math.round(raw.y) : 0;
  const width = Number.isFinite(raw.width) ? Math.max(0, Math.round(raw.width)) : 0;
  const height = Number.isFinite(raw.height) ? Math.max(0, Math.round(raw.height)) : 0;
  const dpr = clampDpr(raw.dpr);
  const visible = Boolean(raw.visible) && width > 0 && height > 0;
  return { x, y, width, height, dpr, visible };
}

function boundsEqual(a: Bounds | null, b: Bounds): boolean {
  if (!a) {
    return false;
  }
  return (
    a.x === b.x &&
    a.y === b.y &&
    a.width === b.width &&
    a.height === b.height &&
    a.dpr === b.dpr &&
    a.visible === b.visible
  );
}

export function resolvePreviewDrawerMaxWidth(containerWidth?: number): number {
  if (
    typeof containerWidth !== "number" ||
    !Number.isFinite(containerWidth) ||
    containerWidth <= 0
  ) {
    return MAX_DRAWER_WIDTH;
  }
  const container = Math.floor(containerWidth);
  const proportionalMax = Math.max(
    MIN_DYNAMIC_DRAWER_WIDTH,
    Math.floor(container * 0.52),
  );
  const reservedMax = container - MIN_CHAT_CONTENT_WIDTH;
  const conversationAwareMax =
    reservedMax >= MIN_DYNAMIC_DRAWER_WIDTH
      ? Math.min(proportionalMax, reservedMax)
      : proportionalMax;
  return Math.max(
    1,
    Math.min(MAX_DRAWER_WIDTH, conversationAwareMax, container),
  );
}

export function clampPreviewDrawerWidth(
  width: number,
  containerWidth?: number,
): number {
  const maxWidth = resolvePreviewDrawerMaxWidth(containerWidth);
  const minWidth = Math.min(MIN_DRAWER_WIDTH, maxWidth);
  const requested = Number.isFinite(width) ? Math.round(width) : DEFAULT_DRAWER_WIDTH;
  return Math.max(minWidth, Math.min(maxWidth, requested));
}

export function clampDrawerWidth(width: number): number {
  return clampPreviewDrawerWidth(width);
}

export function clampPreviewZoom(zoom: number): number {
  if (!Number.isFinite(zoom)) {
    return 1;
  }
  const clamped = Math.max(MIN_PREVIEW_ZOOM, Math.min(MAX_PREVIEW_ZOOM, zoom));
  return Math.round(clamped * 100) / 100;
}

function normalizeMode(raw: string | undefined, fallback: PreviewMode): PreviewMode {
  return raw === "docked" || raw === "standalone" ? raw : fallback;
}

function normalizeNetworkMode(
  raw: string | undefined,
  fallback: PreviewNetworkMode,
): PreviewNetworkMode {
  return raw === "offline" || raw === "public-cdn" ? raw : fallback;
}

function normalizeViewport(
  raw: string | undefined,
  fallback: PreviewViewport,
): PreviewViewport {
  return raw === "fit" || raw === "desktop" || raw === "tablet" || raw === "mobile"
    ? raw
    : fallback;
}

function normalizeTheme(raw: string | undefined, fallback: PreviewTheme): PreviewTheme {
  return raw === "light" || raw === "dark" ? raw : fallback;
}

function normalizeKind(raw: string | undefined): ArtifactKind | "" {
  if (raw === "html" || raw === "svg" || raw === "mermaid") {
    return raw;
  }
  return "";
}

function describePreviewError(err: unknown, fallback: string): string {
  const msg = err instanceof Error ? err.message : typeof err === "string" ? err : "";
  if (msg.includes("artifactNotFound")) {
    return "未找到可预览的代码块，请确认内容已生成完成";
  }
  if (msg.includes("previewUnavailable")) {
    return "当前环境暂不支持交互式预览";
  }
  if (msg.includes("invalidPreviewOption")) {
    return "预览参数无效，请重试";
  }
  return fallback;
}

export interface PreviewStoreState {
  capabilities: PreviewCapabilities;
  capabilitiesLoaded: boolean;

  open: boolean;
  kind: ArtifactKind | "";
  title: string;
  mode: PreviewMode;
  theme: PreviewTheme;
  viewport: PreviewViewport;
  networkMode: PreviewNetworkMode;
  zoom: number;
  bounds: Bounds;

  conversationId: string | null;
  messageId: string | null;
  blockIndex: number | null;
  code: string;
  lineCount: number;
  hasScript: boolean;
  viewTab: PreviewViewTab;
  drawerWidth: number;
  busy: boolean;
  lastError: string | null;

  hydrateCapabilities: () => Promise<PreviewCapabilities>;
  startWatch: () => () => void;
  stopWatch: () => void;
  openArtifact: (input: OpenArtifactInput) => Promise<boolean>;
  closePreview: () => Promise<void>;
  setViewTab: (tab: PreviewViewTab) => void;
  setMode: (mode: PreviewMode) => Promise<void>;
  setNetworkMode: (mode: PreviewNetworkMode) => Promise<void>;
  setViewport: (viewport: PreviewViewport) => Promise<void>;
  setZoom: (zoom: number) => Promise<void>;
  setTheme: (theme: PreviewTheme) => Promise<void>;
  reload: () => Promise<void>;
  openDevTools: () => Promise<void>;
  exportArtifact: () => Promise<boolean>;
  syncBounds: (bounds: Bounds) => Promise<void>;
  setDrawerWidth: (width: number, containerWidth?: number) => void;
  clearError: () => void;
  resetPreviewForTest: () => void;
}

let activeStopWatch: (() => void) | null = null;
let watchSession = 0;
let lastSentBounds: Bounds | null = null;
let pendingTransitions = 0;

function initialPreviewFields() {
  return {
    capabilities: { supported: false } as PreviewCapabilities,
    capabilitiesLoaded: false,
    open: false,
    kind: "" as ArtifactKind | "",
    title: "",
    mode: "docked" as PreviewMode,
    theme: "light" as PreviewTheme,
    viewport: "fit" as PreviewViewport,
    networkMode: "offline" as PreviewNetworkMode,
    zoom: 1,
    bounds: { ...EMPTY_BOUNDS },
    conversationId: null as string | null,
    messageId: null as string | null,
    blockIndex: null as number | null,
    code: "",
    lineCount: 0,
    hasScript: false,
    viewTab: "preview" as PreviewViewTab,
    drawerWidth: DEFAULT_DRAWER_WIDTH,
    busy: false,
    lastError: null as string | null,
  };
}

export const usePreviewStore = create<PreviewStoreState>((set, get) => {
  const applyWireState = (remote: PreviewWireState, fromWatch: boolean) => {
    if (!remote.open) {
      if (fromWatch && pendingTransitions > 0) {
        return;
      }
      lastSentBounds = null;
      set({
        open: false,
        kind: "",
        title: "",
        viewport: "fit",
        networkMode: "offline",
        zoom: 1,
        bounds: { ...EMPTY_BOUNDS },
        conversationId: null,
        messageId: null,
        blockIndex: null,
        code: "",
        lineCount: 0,
        hasScript: false,
        viewTab: "preview",
      });
      return;
    }

    const current = get();
    set({
      open: true,
      kind: normalizeKind(remote.kind) || current.kind,
      title: remote.title || current.title,
      mode: normalizeMode(remote.mode, current.mode),
      theme: normalizeTheme(remote.theme, current.theme),
      viewport: normalizeViewport(remote.viewport, current.viewport),
      networkMode: normalizeNetworkMode(remote.networkMode, current.networkMode),
      zoom: clampPreviewZoom(remote.zoom || current.zoom),
      bounds: remote.bounds ? sanitizeBounds(remote.bounds) : current.bounds,
    });
  };

  const stopWatch = () => {
    watchSession += 1;
    if (activeStopWatch) {
      const stop = activeStopWatch;
      activeStopWatch = null;
      stop();
    }
  };

  return {
    ...initialPreviewFields(),

    hydrateCapabilities: async () => {
      const port = getPreviewBridgeClient();
      if (!port.isAvailable()) {
        const fallback: PreviewCapabilities = { supported: false };
        set({ capabilities: fallback, capabilitiesLoaded: true });
        return fallback;
      }
      try {
        const caps = await port.capabilities();
        const normalized: PreviewCapabilities = {
          supported: Boolean(caps?.supported),
          reason: caps?.reason,
        };
        set({ capabilities: normalized, capabilitiesLoaded: true });
        return normalized;
      } catch {
        const fallback: PreviewCapabilities = { supported: false };
        set({ capabilities: fallback, capabilitiesLoaded: true });
        return fallback;
      }
    },

    startWatch: () => {
      stopWatch();
      const port = getPreviewBridgeClient();
      if (!port.isAvailable()) {
        return () => {};
      }
      const session = ++watchSession;
      const stop = port.watchState((remote) => {
        if (session !== watchSession) {
          return;
        }
        applyWireState(remote, true);
      });
      activeStopWatch = stop;
      return () => {
        if (session === watchSession) {
          stopWatch();
        }
      };
    },

    stopWatch,

    openArtifact: async (input) => {
      const port = getPreviewBridgeClient();
      if (!port.isAvailable() || !get().capabilities.supported) {
        set({ lastError: "当前环境暂不支持交互式预览" });
        return false;
      }
      const mode: PreviewMode = input.mode ?? "docked";
      const theme: PreviewTheme =
        input.theme ?? normalizeTheme(useNavigationStore.getState().theme, "light");
      const initialBounds = input.bounds
        ? sanitizeBounds(input.bounds)
        : { ...EMPTY_BOUNDS, dpr: getCurrentDpr(), visible: false };

      pendingTransitions += 1;
      lastSentBounds = null;
      set({ busy: true, lastError: null });
      try {
        const state = await port.open({
          conversationId: input.conversationId,
          messageId: input.messageId,
          blockIndex: input.blockIndex,
          mode,
          theme,
          bounds: initialBounds,
        });
        set({
          conversationId: input.conversationId,
          messageId: input.messageId,
          blockIndex: input.blockIndex,
          code: input.code,
          lineCount: input.lineCount,
          hasScript: input.hasScript,
          viewTab: "preview",
          busy: false,
          lastError: null,
        });
        applyWireState(state, false);
        lastSentBounds = null;
        return true;
      } catch (err) {
        set({
          busy: false,
          lastError: describePreviewError(err, "打开预览失败，请稍后重试"),
        });
        return false;
      } finally {
        pendingTransitions = Math.max(0, pendingTransitions - 1);
      }
    },

    closePreview: async () => {
      const port = getPreviewBridgeClient();
      lastSentBounds = null;
      set({ busy: true, lastError: null });
      try {
        if (port.isAvailable()) {
          await port.close();
        }
      } catch (err) {
        set({
          lastError: describePreviewError(err, "关闭预览失败，请稍后重试"),
        });
      } finally {
        set({
          open: false,
          kind: "",
          title: "",
          viewport: "fit",
          networkMode: "offline",
          zoom: 1,
          bounds: { ...EMPTY_BOUNDS },
          conversationId: null,
          messageId: null,
          blockIndex: null,
          code: "",
          lineCount: 0,
          hasScript: false,
          viewTab: "preview",
          busy: false,
        });
      }
    },

    setViewTab: (tab) => {
      set({ viewTab: tab });
    },

    setMode: async (mode) => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable()) {
        return;
      }
      lastSentBounds = null;
      set({ busy: true, lastError: null });
      try {
        const state = await port.setMode(mode);
        applyWireState(state, false);
        set({
          busy: false,
          ...(mode === "docked" ? { viewTab: "preview" as PreviewViewTab } : {}),
        });
      } catch (err) {
        set({
          busy: false,
          lastError: describePreviewError(err, "切换预览窗口模式失败，请稍后重试"),
        });
      }
    },

    setNetworkMode: async (mode) => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable()) {
        return;
      }
      pendingTransitions += 1;
      lastSentBounds = null;
      set({ busy: true, lastError: null });
      try {
        const state = await port.setNetworkMode(mode);
        applyWireState(state, false);
        set({ busy: false });
      } catch (err) {
        set({
          busy: false,
          lastError: describePreviewError(err, "切换网络策略失败，请稍后重试"),
        });
      } finally {
        pendingTransitions = Math.max(0, pendingTransitions - 1);
      }
    },

    setViewport: async (viewport) => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable()) {
        return;
      }
      set({ busy: true, lastError: null });
      try {
        const state = await port.setViewport(viewport);
        applyWireState(state, false);
        set({ busy: false });
      } catch (err) {
        set({
          busy: false,
          lastError: describePreviewError(err, "切换视口预设失败，请稍后重试"),
        });
      }
    },

    setZoom: async (zoom) => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable()) {
        return;
      }
      const nextZoom = clampPreviewZoom(zoom);
      set({ busy: true, lastError: null });
      try {
        const state = await port.setZoom(nextZoom);
        applyWireState(state, false);
        set({ busy: false });
      } catch (err) {
        set({
          busy: false,
          lastError: describePreviewError(err, "调整缩放比例失败，请稍后重试"),
        });
      }
    },

    setTheme: async (theme) => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable() || get().theme === theme) {
        return;
      }
      pendingTransitions += 1;
      lastSentBounds = null;
      try {
        const state = await port.setTheme(theme);
        applyWireState(state, false);
      } catch {
        // Theme sync is best-effort while open; avoid surfacing noisy errors on background theme changes.
      } finally {
        pendingTransitions = Math.max(0, pendingTransitions - 1);
      }
    },

    reload: async () => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable()) {
        return;
      }
      pendingTransitions += 1;
      lastSentBounds = null;
      set({ busy: true, lastError: null });
      try {
        const state = await port.reload();
        applyWireState(state, false);
        set({ busy: false });
      } catch (err) {
        set({
          busy: false,
          lastError: describePreviewError(err, "刷新预览失败，请稍后重试"),
        });
      } finally {
        pendingTransitions = Math.max(0, pendingTransitions - 1);
      }
    },

    openDevTools: async () => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable()) {
        return;
      }
      set({ lastError: null });
      try {
        const state = await port.openDevTools();
        applyWireState(state, false);
      } catch (err) {
        set({
          lastError: describePreviewError(err, "打开调试面板失败，请稍后重试"),
        });
      }
    },

    exportArtifact: async () => {
      const port = getPreviewBridgeClient();
      if (!get().open || !port.isAvailable()) {
        return false;
      }
      set({ busy: true, lastError: null });
      try {
        await port.export();
        set({ busy: false });
        return true;
      } catch (err) {
        set({
          busy: false,
          lastError: describePreviewError(err, "导出文件失败，请稍后重试"),
        });
        return false;
      }
    },

    syncBounds: async (bounds) => {
      const state = get();
      const port = getPreviewBridgeClient();
      if (!state.open || state.mode !== "docked" || !port.isAvailable()) {
        return;
      }
      const next = sanitizeBounds(bounds);
      if (boundsEqual(lastSentBounds, next)) {
        return;
      }
      lastSentBounds = next;
      try {
        const remote = await port.setDockedBounds(next);
        set({ bounds: remote?.bounds ? sanitizeBounds(remote.bounds) : next });
      } catch {
        lastSentBounds = null;
      }
    },

    setDrawerWidth: (width, containerWidth) => {
      set({ drawerWidth: clampPreviewDrawerWidth(width, containerWidth) });
    },

    clearError: () => {
      set({ lastError: null });
    },

    resetPreviewForTest: () => {
      stopWatch();
      lastSentBounds = null;
      pendingTransitions = 0;
      set(initialPreviewFields());
    },
  };
});
