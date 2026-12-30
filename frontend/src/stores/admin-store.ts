import { create } from "zustand";
import {
  cpaAdminPort,
  UNCONNECTED_HOST_RUNTIME_LABEL,
} from "@/lib/bridge-client";
import { describeErrorCode } from "@/lib/formatters";
import {
  type AdminSection,
  useNavigationStore,
} from "@/stores/navigation-store";
import {
  createSnapshotWatermark,
  evaluateReplaceableSnapshot,
  type FrameDecisionReason,
  maxUInt64Raw,
  parseUInt64Exact,
  type SnapshotWatermarkState,
} from "@/stores/operation-guard";
import {
  createStreamWatermarkTable,
  DEFAULT_LOCAL_NODE_ID,
  establishNodeSessionBaseline,
  evaluateStreamEnvelope,
  isValidStreamNodeId,
  setStreamViewGeneration,
  type StreamWatermarkDecisionReason,
  type StreamWatermarkEnvelope,
  type StreamWatermarkTableState,
} from "@/stores/stream-watermark";
import { toast } from "@/stores/toast-store";
import type {
  AuthFileEntry,
  AuthFileFieldsPatch,
  AuthFileModels,
  ClearLogsResult,
  ConfirmRequest,
  CPAAdminSnapshot,
  ErrorLogDiagnosis,
  LogsPage,
  PluginConfigView,
  ProviderPatch,
  ProviderPatchRequest,
  RefreshAuthResult,
  ResourceRef,
  RuntimeSettingUpdateRequest,
  WriteOutcome,
} from "../bindings/system";

const MAX_BUFFERED_LOG_LINES = 10_000;
const DEFAULT_LOG_PAGE_LIMIT = 200;

export function createInitialAdminSnapshot(epoch = "0"): CPAAdminSnapshot {
  return {
    epoch,
    seq: "0",
    readOnlyLock: true,
    lastLoadedAt: "",
    meta: {
      version: "",
      commit: "",
      buildDate: "",
      latestVersion: "",
      capabilities: {},
    },
    config: null,
    authFiles: [],
    providers: {},
    modelRoutes: {},
    apiKeys: null,
    apiKeyUsage: [],
    oauthRules: null,
    plugins: [],
    pluginStore: [],
    errorLogs: [],
    sectionErrors: {},
    recentOps: [],
  };
}

export interface AsyncCacheEntry<T> {
  readonly loading: boolean;
  readonly data: T | null;
  readonly error: string | null;
}

export interface AdminLogsState {
  readonly lines: readonly string[];
  readonly nextCursor: string;
  readonly latestTimestamp: number;
  readonly lineCount: number;
  readonly cursorReset: boolean;
  readonly loading: boolean;
  readonly paused: boolean;
  readonly error: string | null;
  readonly loadedOnce: boolean;
}

export function createInitialLogsState(): AdminLogsState {
  return {
    lines: [],
    nextCursor: "",
    latestTimestamp: 0,
    lineCount: 0,
    cursorReset: false,
    loading: false,
    paused: false,
    error: null,
    loadedOnce: false,
  };
}

const ADMIN_ERROR_LABELS: Readonly<Record<string, string>> = {
  not_connected: "尚未连接 CPA 服务，请先完成连接",
  session_changed: "服务连接已切换，请刷新当前页面",
  busy: "正在刷新数据，请稍候再试",
  admin_write_busy: "当前有其他配置保存或刷新操作正在进行，请稍候再试",
  admin_read_only_locked: "当前为只读保护状态，请先解锁后再修改配置",
  native_input_unavailable: "无法打开系统确认窗口，已取消本次操作",
  invalid_confirm_handle: "操作确认已失效，请重新确认后再试",
  invalid_secret_handle: "输入的密钥已失效或为空，请重新输入",
  invalid_admin_write_argument: "填写的参数格式或范围无效，请检查后重试",
  invalid_argument: "请求参数格式无效，请检查后重试",
  managementForbidden: "当前管理密钥权限不足或服务拒绝修改，请检查权限后再试",
  managementUnauthorized: "服务管理密钥已失效，请重新验证连接",
  admin_request_failed: "请求管理服务失败，请检查网络连接或服务版本是否兼容",
  partial_failure: "部分数据加载失败，其余内容可正常查看",
  host_runtime_unavailable: UNCONNECTED_HOST_RUNTIME_LABEL,
};

export type WriteVerificationTier =
  | "runtime_verified"
  | "persisted_verified"
  | "persisted_unverified";

export interface WriteOutcomePresentation {
  readonly tier: WriteVerificationTier;
  readonly label: "已保存并生效" | "配置已保存" | "已提交，等待服务确认";
  readonly detail: string;
  readonly badgeTone: "ok" | "accent" | "warn";
  readonly toastTone: "success" | "info";
}

export function describeWriteOutcome(
  outcome: WriteOutcome,
): WriteOutcomePresentation {
  if (outcome.runtimeVerified || outcome.status === "runtime_verified") {
    return {
      tier: "runtime_verified",
      label: "已保存并生效",
      detail: "服务端已确认最新配置正在生效",
      badgeTone: "ok",
      toastTone: "success",
    };
  }
  if (outcome.persistedVerified || outcome.status === "persisted_verified") {
    return {
      tier: "persisted_verified",
      label: "配置已保存",
      detail: "服务端已保存该配置并确认内容一致",
      badgeTone: "accent",
      toastTone: "success",
    };
  }
  return {
    tier: "persisted_unverified",
    label: "已提交，等待服务确认",
    detail: "已向服务端提交更改，稍后刷新可查看最新状态",
    badgeTone: "warn",
    toastTone: "info",
  };
}

export interface LastWriteOutcomeRecord {
  readonly action: string;
  readonly target: string;
  readonly outcome: WriteOutcome;
  readonly at: number;
}

export function matchesAdminAccountTarget(
  entry: AuthFileEntry,
  target: string,
): boolean {
  const normTarget = target.trim().toLowerCase();
  if (!normTarget) return false;
  const stem = entry.name.replace(/\.json$/i, "").toLowerCase();
  const candidates = [
    entry.name,
    entry.id,
    entry.label,
    entry.authIndex,
    entry.email,
    entry.accountMasked,
    stem,
  ]
    .filter(Boolean)
    .map((s) => s.toLowerCase());
  return (
    candidates.some((c) => c === normTarget) ||
    (stem.length > 2 && normTarget.includes(stem))
  );
}

function normalizeProviderWriteRef(ref: ResourceRef): ResourceRef {
  return {
    pool: ref.pool,
    index: ref.index,
    matchName: ref.pool === "openai-compatibility" ? ref.matchName : "",
    hasAuthIndex: false,
  };
}

export function describeAdminError(err: unknown): string {
  const raw =
    typeof err === "string"
      ? err.trim()
      : err instanceof Error
        ? err.message.trim()
        : "";
  if (!raw) {
    return "操作未完成，请稍后重试";
  }
  if (ADMIN_ERROR_LABELS[raw]) {
    return ADMIN_ERROR_LABELS[raw]!;
  }
  return describeErrorCode(raw);
}

export function toBackendAdminSection(
  section: AdminSection | "errorLogs",
): string {
  return section === "logs" ? "errorLogs" : section;
}

export interface AdminStoreState {
  adminHostAvailable: boolean;
  adminHostBanner: string | null;
  adminInitialized: boolean;

  activeNodeId: string;
  viewGeneration: number;
  streamWatermarks: StreamWatermarkTableState;
  adminSlicesByNode: Readonly<Record<string, CPAAdminSnapshot>>;

  minAcceptedEpochRaw: string;
  snapshot: CPAAdminSnapshot;
  adminWatermark: SnapshotWatermarkState;

  activeSection: AdminSection;
  isRefreshing: boolean;
  refreshingSection: string | null;
  isTogglingLock: boolean;
  mutating: boolean;
  mutatingAction: string | null;
  lastWriteOutcome: LastWriteOutcomeRecord | null;
  actionError: string | null;

  authFileModelsByName: Readonly<Record<string, AsyncCacheEntry<AuthFileModels>>>;
  pluginConfigById: Readonly<Record<string, AsyncCacheEntry<PluginConfigView>>>;
  logsState: AdminLogsState;
  errorLogDiagnosisByName: Readonly<
    Record<string, AsyncCacheEntry<ErrorLogDiagnosis>>
  >;
  requestLogDiagnosisById: Readonly<
    Record<string, AsyncCacheEntry<ErrorLogDiagnosis>>
  >;

  startAdminSync: () => () => void;
  setActiveAdminNode: (nodeId: string, nextViewGeneration?: number) => number;
  ingestNodeAdminFrame: (
    envelope: StreamWatermarkEnvelope,
    snapshot: CPAAdminSnapshot,
    capturedViewGeneration?: number,
  ) => StreamWatermarkDecisionReason;
  syncNodeConnectionBarrier: (
    nodeId: string,
    nodeEpochRaw: string,
    credentialRevisionRaw: string,
    connectionState: string,
  ) => void;
  syncConnectionEpoch: (epochRaw: string, connectionState: string) => void;
  ingestAdminSnapshot: (snapshot: CPAAdminSnapshot) => FrameDecisionReason;

  setActiveSection: (section: AdminSection) => void;
  setReadOnlyLock: (locked: boolean) => Promise<boolean>;
  clearLastWriteOutcome: () => void;
  refreshOverview: () => Promise<boolean>;
  refreshSection: (section: AdminSection | "errorLogs") => Promise<boolean>;

  setAuthFileStatus: (
    name: string,
    authIndex: string,
    disabled: boolean,
  ) => Promise<WriteOutcome | null>;
  toggleAccountByTarget: (
    target: string,
    disabled: boolean,
  ) => Promise<WriteOutcome | null>;
  patchAuthFileFields: (
    name: string,
    patch: AuthFileFieldsPatch,
  ) => Promise<WriteOutcome | null>;
  refreshAuthFile: (options: {
    name?: string;
    authIndex?: string;
    all?: boolean;
  }) => Promise<RefreshAuthResult | null>;
  resetQuota: (
    authIndex: string,
    pluginId?: string,
  ) => Promise<WriteOutcome | null>;
  updateRuntimeSetting: (
    key: string,
    value: unknown,
  ) => Promise<WriteOutcome | null>;
  batchUpdateRuntimeSettings: (
    updates: ReadonlyArray<{ key: string; value: unknown }>,
  ) => Promise<WriteOutcome | null>;
  updateRuntimeProxyViaNative: () => Promise<WriteOutcome | null>;
  clearRuntimeProxy: () => Promise<WriteOutcome | null>;
  patchProviderFields: (
    ref: ResourceRef,
    patch: ProviderPatch,
  ) => Promise<WriteOutcome | null>;
  replaceProviderApiKey: (ref: ResourceRef) => Promise<WriteOutcome | null>;
  replaceProviderProxyUrl: (ref: ResourceRef) => Promise<WriteOutcome | null>;
  deleteProvider: (ref: ResourceRef) => Promise<WriteOutcome | null>;
  addClientApiKey: () => Promise<WriteOutcome | null>;
  replaceClientApiKey: (index: number) => Promise<WriteOutcome | null>;
  deleteClientApiKey: (index: number) => Promise<WriteOutcome | null>;
  clearRemoteLogs: () => Promise<ClearLogsResult | null>;

  loadAuthFileModels: (
    name: string,
    force?: boolean,
  ) => Promise<AuthFileModels | null>;
  loadPluginConfig: (
    id: string,
    force?: boolean,
  ) => Promise<PluginConfigView | null>;
  loadLogs: (options?: {
    reset?: boolean;
    limit?: number;
    after?: number;
  }) => Promise<LogsPage | null>;
  setLogsPaused: (paused: boolean) => void;
  clearLogsView: () => void;
  loadErrorLog: (
    name: string,
    force?: boolean,
  ) => Promise<ErrorLogDiagnosis | null>;
  loadRequestLog: (
    id: string,
    force?: boolean,
  ) => Promise<ErrorLogDiagnosis | null>;

  hasAutoLoadedSection: (epochRaw: string, section: AdminSection) => boolean;
  markAutoLoadedSection: (epochRaw: string, section: AdminSection) => void;

  resetAdminStoreForTest: () => void;
}

let activeAdminSyncSessionId = 0;
let activeAdminSubscriberCount = 0;
let activeAdminStopWatch: (() => void) | null = null;
const autoLoadedSectionKeys = new Set<string>();

function emptyDetailCaches() {
  return {
    lastWriteOutcome: null,
    authFileModelsByName: {},
    pluginConfigById: {},
    logsState: createInitialLogsState(),
    errorLogDiagnosisByName: {},
    requestLogDiagnosisById: {},
  };
}

export const useAdminStore = create<AdminStoreState>((set, get) => {
  const applyReturnedSnapshot = (
    nextSnap: CPAAdminSnapshot,
    watermarkBefore: SnapshotWatermarkState,
  ): boolean => {
    const stateAfter = get();
    const prevEpochBig = parseUInt64Exact(stateAfter.snapshot.epoch) ?? 0n;
    const candEpoch = parseUInt64Exact(nextSnap.epoch);
    const candSeq = parseUInt64Exact(nextSnap.seq);
    const floorEpoch = parseUInt64Exact(stateAfter.minAcceptedEpochRaw) ?? 0n;

    const evaluation = evaluateReplaceableSnapshot(
      stateAfter.adminWatermark,
      { epoch: nextSnap.epoch, seq: nextSnap.seq },
      stateAfter.minAcceptedEpochRaw,
    );

    const epochChanged = candEpoch !== null && candEpoch > prevEpochBig;

    if (evaluation.accepted) {
      if (epochChanged) {
        autoLoadedSectionKeys.clear();
      }
      set({
        snapshot: nextSnap,
        adminSlicesByNode: {
          ...stateAfter.adminSlicesByNode,
          [stateAfter.activeNodeId]: nextSnap,
        },
        adminWatermark: evaluation.nextWatermark,
        minAcceptedEpochRaw: maxUInt64Raw(
          stateAfter.minAcceptedEpochRaw,
          nextSnap.epoch,
        ),
        actionError: null,
        ...(epochChanged ? emptyDetailCaches() : {}),
      });
      return true;
    }

    if (
      stateAfter.adminWatermark === watermarkBefore &&
      candEpoch !== null &&
      candSeq !== null &&
      candEpoch >= floorEpoch
    ) {
      if (epochChanged) {
        autoLoadedSectionKeys.clear();
      }
      set({
        snapshot: nextSnap,
        adminSlicesByNode: {
          ...stateAfter.adminSlicesByNode,
          [stateAfter.activeNodeId]: nextSnap,
        },
        adminWatermark: {
          initialized: true,
          epochRaw: candEpoch.toString(),
          seqRaw: candSeq.toString(),
          droppedCount: stateAfter.adminWatermark.droppedCount,
          lastDecision: "applied",
        },
        minAcceptedEpochRaw: maxUInt64Raw(
          stateAfter.minAcceptedEpochRaw,
          nextSnap.epoch,
        ),
        actionError: null,
        ...(epochChanged ? emptyDetailCaches() : {}),
      });
      return true;
    }

    return evaluation.reason !== "stale-epoch";
  };

  return {
    adminHostAvailable: false,
    adminHostBanner: null,
    adminInitialized: false,

    activeNodeId: DEFAULT_LOCAL_NODE_ID,
    viewGeneration: useNavigationStore.getState().viewGeneration,
    streamWatermarks: createStreamWatermarkTable(
      useNavigationStore.getState().viewGeneration,
    ),
    adminSlicesByNode: {},

    minAcceptedEpochRaw: "0",
    snapshot: createInitialAdminSnapshot("0"),
    adminWatermark: createSnapshotWatermark(),

    activeSection: "overview",
    isRefreshing: false,
    refreshingSection: null,
    isTogglingLock: false,
    mutating: false,
    mutatingAction: null,
    actionError: null,

    ...emptyDetailCaches(),

    setActiveAdminNode: (nodeId, nextViewGeneration) => {
      const state = get();
      const validNodeId = isValidStreamNodeId(nodeId)
        ? nodeId
        : state.activeNodeId;
      const nextGen =
        typeof nextViewGeneration === "number" &&
        Number.isInteger(nextViewGeneration) &&
        nextViewGeneration >= 1
          ? nextViewGeneration
          : validNodeId !== state.activeNodeId
            ? state.viewGeneration + 1
            : state.viewGeneration;
      const switchingNode = validNodeId !== state.activeNodeId;
      const nextSlice =
        state.adminSlicesByNode[validNodeId] ?? createInitialAdminSnapshot("0");

      set({
        activeNodeId: validNodeId,
        viewGeneration: nextGen,
        streamWatermarks: setStreamViewGeneration(
          state.streamWatermarks,
          nextGen,
        ),
        ...(switchingNode
          ? {
              snapshot: nextSlice,
              actionError: null,
              ...emptyDetailCaches(),
            }
          : {}),
      });
      return nextGen;
    },

    ingestNodeAdminFrame: (envelope, snapshot, capturedViewGeneration) => {
      const state = get();
      const normalizedEnvelope: StreamWatermarkEnvelope = {
        ...envelope,
        streamKey: envelope.streamKey || "admin",
      };
      const evaluation = evaluateStreamEnvelope(
        state.streamWatermarks,
        normalizedEnvelope,
        {
          mode: "replaceable-snapshot",
          capturedViewGeneration,
        },
      );
      if (!evaluation.accepted) {
        set({ streamWatermarks: evaluation.nextTable });
        return evaluation.reason;
      }

      set({
        streamWatermarks: evaluation.nextTable,
        adminSlicesByNode: {
          ...state.adminSlicesByNode,
          [envelope.nodeId]: snapshot,
        },
        ...(envelope.nodeId === state.activeNodeId
          ? {
              snapshot,
              actionError: null,
            }
          : {}),
      });
      return evaluation.reason;
    },

    syncNodeConnectionBarrier: (
      nodeId,
      nodeEpochRaw,
      credentialRevisionRaw,
      connectionState,
    ) => {
      if (!isValidStreamNodeId(nodeId)) {
        return;
      }
      const nextEpochBig = parseUInt64Exact(nodeEpochRaw);
      const nextCredBig = parseUInt64Exact(credentialRevisionRaw);
      if (nextEpochBig === null || nextCredBig === null) {
        return;
      }

      const state = get();
      const prevBarrier = state.streamWatermarks.nodeBarriers[nodeId];
      const nextTable = establishNodeSessionBaseline(state.streamWatermarks, {
        nodeId,
        nodeEpoch: nextEpochBig,
        credentialRevision: nextCredBig,
      });
      const sessionChanged =
        prevBarrier !== undefined &&
        prevBarrier.initialized &&
        (prevBarrier.nodeEpochRaw !== nextEpochBig.toString() ||
          prevBarrier.credentialRevisionRaw !== nextCredBig.toString());

      const shouldResetSlice =
        sessionChanged || connectionState === "unconfigured";
      const resetSnap = createInitialAdminSnapshot(nextEpochBig.toString());

      set({
        streamWatermarks: nextTable,
        ...(shouldResetSlice
          ? {
              adminSlicesByNode: {
                ...state.adminSlicesByNode,
                [nodeId]: resetSnap,
              },
              ...(nodeId === state.activeNodeId
                ? {
                    snapshot: resetSnap,
                    isRefreshing: false,
                    refreshingSection: null,
                    isTogglingLock: false,
                    mutating: false,
                    mutatingAction: null,
                    actionError: null,
                    ...emptyDetailCaches(),
                  }
                : {}),
            }
          : {}),
      });
    },

    ingestAdminSnapshot: (snapshot) => {
      const state = get();
      const prevEpochBig = parseUInt64Exact(state.snapshot.epoch) ?? 0n;
      const candEpochBig = parseUInt64Exact(snapshot.epoch) ?? 0n;
      const evaluation = evaluateReplaceableSnapshot(
        state.adminWatermark,
        { epoch: snapshot.epoch, seq: snapshot.seq },
        state.minAcceptedEpochRaw,
      );
      if (!evaluation.accepted) {
        set({ adminWatermark: evaluation.nextWatermark });
        return evaluation.reason;
      }

      const epochChanged =
        state.adminWatermark.initialized && candEpochBig > prevEpochBig;
      if (epochChanged) {
        autoLoadedSectionKeys.clear();
      }

      set({
        snapshot,
        adminSlicesByNode: {
          ...state.adminSlicesByNode,
          [state.activeNodeId]: snapshot,
        },
        adminWatermark: evaluation.nextWatermark,
        minAcceptedEpochRaw: maxUInt64Raw(
          state.minAcceptedEpochRaw,
          snapshot.epoch,
        ),
        actionError: null,
        ...(epochChanged ? emptyDetailCaches() : {}),
      });
      return evaluation.reason;
    },

    syncConnectionEpoch: (epochRaw, connectionState) => {
      const nextEpochBig = parseUInt64Exact(epochRaw);
      if (nextEpochBig === null) {
        return;
      }

      const state = get();
      const currentSnapEpochBig = parseUInt64Exact(state.snapshot.epoch) ?? 0n;
      const currentWmEpochBig =
        parseUInt64Exact(state.adminWatermark.epochRaw) ?? 0n;
      const nextFloor = maxUInt64Raw(state.minAcceptedEpochRaw, epochRaw);

      const epochAdvancedBeyondProjection =
        (state.adminWatermark.initialized && nextEpochBig > currentWmEpochBig) ||
        (connectionState === "unconfigured" &&
          nextEpochBig > currentSnapEpochBig);

      if (epochAdvancedBeyondProjection) {
        autoLoadedSectionKeys.clear();
        const resetSnap = createInitialAdminSnapshot(nextEpochBig.toString());
        set({
          minAcceptedEpochRaw: nextFloor,
          snapshot: resetSnap,
          adminSlicesByNode: {
            ...state.adminSlicesByNode,
            [state.activeNodeId]: resetSnap,
          },
          adminWatermark: {
            initialized: false,
            epochRaw: nextEpochBig.toString(),
            seqRaw: "0",
            droppedCount: state.adminWatermark.droppedCount,
            lastDecision: state.adminWatermark.lastDecision,
          },
          isRefreshing: false,
          refreshingSection: null,
          isTogglingLock: false,
          mutating: false,
          mutatingAction: null,
          actionError: null,
          ...emptyDetailCaches(),
        });
        return;
      }

      if (nextFloor !== state.minAcceptedEpochRaw) {
        set({ minAcceptedEpochRaw: nextFloor });
      }
    },

    startAdminSync: () => {
      if (!cpaAdminPort.isAvailable()) {
        set({
          adminHostAvailable: false,
          adminHostBanner: UNCONNECTED_HOST_RUNTIME_LABEL,
          adminInitialized: true,
        });
        return () => {};
      }

      activeAdminSubscriberCount += 1;
      let released = false;

      if (activeAdminSubscriberCount === 1 || activeAdminStopWatch === null) {
        const sessionId = ++activeAdminSyncSessionId;
        const isCurrentSession = () => sessionId === activeAdminSyncSessionId;

        set({
          adminHostAvailable: true,
          adminHostBanner: null,
        });

        const stopWatch = cpaAdminPort.watch(
          (event) => {
            if (!isCurrentSession()) return;
            const payload = event.payload;
            if (!payload) return;
            get().ingestAdminSnapshot({
              ...payload,
              epoch: event.epoch || payload.epoch,
              seq: event.seq || payload.seq,
            });
          },
          () => {
            if (!isCurrentSession()) return;
            void cpaAdminPort
              .getSnapshot()
              .then((snap) => {
                if (!isCurrentSession()) return;
                get().ingestAdminSnapshot(snap);
              })
              .catch(() => {});
          },
        );
        activeAdminStopWatch = stopWatch;

        void cpaAdminPort
          .getSnapshot()
          .then((snap) => {
            if (!isCurrentSession()) return;
            get().ingestAdminSnapshot(snap);
            set({ adminInitialized: true });
          })
          .catch(() => {
            if (isCurrentSession()) {
              set({ adminInitialized: true });
            }
          });
      }

      return () => {
        if (released) {
          return;
        }
        released = true;
        activeAdminSubscriberCount = Math.max(0, activeAdminSubscriberCount - 1);
        if (activeAdminSubscriberCount === 0) {
          activeAdminSyncSessionId++;
          const stop = activeAdminStopWatch;
          activeAdminStopWatch = null;
          stop?.();
        }
      };
    },

    setActiveSection: (section) => {
      set({ activeSection: section, actionError: null });
      const nav = useNavigationStore.getState();
      if (nav.adminSection !== section) {
        useNavigationStore.setState({ adminSection: section });
      }
    },

    setReadOnlyLock: async (locked) => {
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      const wmBefore = get().adminWatermark;
      set({ isTogglingLock: true, actionError: null });
      try {
        const nextSnap = await cpaAdminPort.setReadOnlyLock(locked);
        const applied = applyReturnedSnapshot(nextSnap, wmBefore);
        set({ isTogglingLock: false });
        return applied;
      } catch (err) {
        set({
          isTogglingLock: false,
          actionError: describeAdminError(err),
        });
        return false;
      }
    },

    clearLastWriteOutcome: () => {
      set({ lastWriteOutcome: null });
    },

    setAuthFileStatus: async (name, authIndex, disabled) => {
      const cleanName = name.trim();
      const cleanIndex = authIndex.trim();
      const actionLabel = disabled ? "停用账号" : "启用账号";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const outcome = await cpaAdminPort.setAuthFileStatus(
          cleanName,
          cleanIndex,
          disabled,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream or subsequent refresh reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: cleanName,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${cleanName}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    toggleAccountByTarget: async (target, disabled) => {
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().snapshot.authFiles.length === 0) {
        await get().refreshSection("accounts");
      }
      const matched = get().snapshot.authFiles.find((entry) =>
        matchesAdminAccountTarget(entry, target),
      );
      if (!matched || !matched.name) {
        const msg = "未找到对应的账号，请刷新列表后重试";
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      return get().setAuthFileStatus(
        matched.name,
        matched.authIndex,
        disabled,
      );
    },

    patchAuthFileFields: async (name, patch) => {
      const cleanName = name.trim();
      const actionLabel = "更新账号设置";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const outcome = await cpaAdminPort.patchAuthFileFields(cleanName, patch);
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: cleanName,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${cleanName}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    refreshAuthFile: async (options) => {
      const all = Boolean(options.all);
      const cleanName = all ? "" : (options.name?.trim() ?? "");
      const cleanIndex = all ? "" : (options.authIndex?.trim() ?? "");
      const actionLabel = all ? "刷新全部账号授权" : "刷新账号授权";
      const targetLabel = all ? "全部账号" : cleanName || cleanIndex;

      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const confirmReq: ConfirmRequest = all
          ? { action: "refreshAuthFile", all: true }
          : {
              action: "refreshAuthFile",
              name: cleanName,
              ...(cleanIndex ? { authIndex: cleanIndex } : {}),
            };
        const confirmRes = await cpaAdminPort.promptConfirm(confirmReq);
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const result = await cpaAdminPort.refreshAuthFile(
          cleanName,
          cleanIndex,
          all,
          confirmRes.handleId,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const outcome: WriteOutcome = {
          status: result.status,
          persistedVerified: result.persistedVerified,
          runtimeVerified: result.runtimeVerified,
          readBackSummary: result.readBackSummary,
          affectedAreas: result.affectedAreas,
        };
        const pres = describeWriteOutcome(outcome);
        const detail = all
          ? `成功 ${result.succeeded} / 失败 ${result.failed}`
          : targetLabel;
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${detail}） · ${pres.label}`);
        return result;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    resetQuota: async (authIndex, pluginId) => {
      const cleanIndex = authIndex.trim();
      const cleanPlugin = pluginId?.trim() ?? "";
      const actionLabel = cleanPlugin ? "重置扩展配额" : "重置账号配额";
      const targetLabel = cleanPlugin
        ? `#${cleanIndex} · ${cleanPlugin}`
        : `#${cleanIndex}`;

      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const confirmReq: ConfirmRequest = {
          action: "resetQuota",
          authIndex: cleanIndex,
          ...(cleanPlugin ? { pluginId: cleanPlugin } : {}),
        };
        const confirmRes = await cpaAdminPort.promptConfirm(confirmReq);
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.resetQuota(
          cleanIndex,
          cleanPlugin,
          confirmRes.handleId,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    updateRuntimeSetting: async (key, value) => {
      const cleanKey = key.trim();
      const actionLabel = "更新运行设置";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      const needsConfirm = cleanKey === "request-log" && value === true;
      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const reqBase: RuntimeSettingUpdateRequest = {
          key: cleanKey,
          value,
        };
        let confirmHandleId: string | undefined;
        if (needsConfirm) {
          const confirmRes = await cpaAdminPort.promptConfirm({
            action: "updateRuntimeSetting",
            runtimeSetting: reqBase,
          });
          if (confirmRes.cancelled || !confirmRes.handleId) {
            set({ mutating: false, mutatingAction: null });
            return null;
          }
          confirmHandleId = confirmRes.handleId;
        }
        const outcome = await cpaAdminPort.updateRuntimeSetting(
          confirmHandleId ? { ...reqBase, confirmHandleId } : reqBase,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        const targetLabel = cleanKey === "proxy-url" ? "全局出站代理" : cleanKey;
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    batchUpdateRuntimeSettings: async (updates) => {
      if (updates.length === 0) {
        return null;
      }
      if (updates.length === 1) {
        const single = updates[0]!;
        return get().updateRuntimeSetting(single.key, single.value);
      }

      const actionLabel = "批量更新运行设置";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        let requestLogConfirmHandle: string | undefined;
        const requestLogEnable = updates.find(
          (u) => u.key.trim() === "request-log" && u.value === true,
        );
        if (requestLogEnable) {
          const confirmRes = await cpaAdminPort.promptConfirm({
            action: "updateRuntimeSetting",
            runtimeSetting: { key: "request-log", value: true },
          });
          if (confirmRes.cancelled || !confirmRes.handleId) {
            set({ mutating: false, mutatingAction: null });
            return null;
          }
          requestLogConfirmHandle = confirmRes.handleId;
        }

        const outcomes: WriteOutcome[] = [];
        for (const item of updates) {
          const cleanKey = item.key.trim();
          const req: RuntimeSettingUpdateRequest =
            cleanKey === "request-log" &&
            item.value === true &&
            requestLogConfirmHandle
              ? {
                  key: cleanKey,
                  value: item.value,
                  confirmHandleId: requestLogConfirmHandle,
                }
              : { key: cleanKey, value: item.value };
          outcomes.push(await cpaAdminPort.updateRuntimeSetting(req));
        }

        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }

        const allPersisted = outcomes.every(
          (o) =>
            o.persistedVerified ||
            o.runtimeVerified ||
            o.status === "persisted_verified" ||
            o.status === "runtime_verified",
        );
        const allRuntime = outcomes.every(
          (o) => o.runtimeVerified || o.status === "runtime_verified",
        );
        const aggregated: WriteOutcome = {
          status: allRuntime
            ? "runtime_verified"
            : allPersisted
              ? "persisted_verified"
              : "persisted_unverified",
          persistedVerified: allPersisted,
          runtimeVerified: allRuntime,
          readBackSummary: allPersisted
            ? "readback_matched"
            : "readback_unverified",
          affectedAreas: ["config"],
        };
        const targetLabel = `${updates.length} 项配置`;
        const pres = describeWriteOutcome(aggregated);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome: aggregated,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return aggregated;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    updateRuntimeProxyViaNative: async () => {
      const actionLabel = "设置全局出站代理";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const secretRes = await cpaAdminPort.promptAdminSecret("proxy-url");
        if (secretRes.cancelled || !secretRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const reqBase: RuntimeSettingUpdateRequest = {
          key: "proxy-url",
          secretHandleId: secretRes.handleId,
        };
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "updateRuntimeSetting",
          runtimeSetting: reqBase,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.updateRuntimeSetting({
          ...reqBase,
          confirmHandleId: confirmRes.handleId,
        });
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: "全局出站代理",
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel} · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    clearRuntimeProxy: async () => {
      const actionLabel = "清除全局出站代理";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const reqBase: RuntimeSettingUpdateRequest = {
          key: "proxy-url",
          clearProxy: true,
        };
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "updateRuntimeSetting",
          runtimeSetting: reqBase,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.updateRuntimeSetting({
          ...reqBase,
          confirmHandleId: confirmRes.handleId,
        });
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: "全局出站代理",
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel} · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    patchProviderFields: async (ref, patch) => {
      const cleanRef = normalizeProviderWriteRef(ref);
      const targetLabel = `${cleanRef.pool} #${cleanRef.index}`;
      const actionLabel = "修改渠道配置";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      const needsConfirm = patch["base-url"] !== undefined;
      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const reqBase: ProviderPatchRequest = {
          ref: cleanRef,
          patch,
        };
        let confirmHandleId: string | undefined;
        if (needsConfirm) {
          const confirmRes = await cpaAdminPort.promptConfirm({
            action: "patchProvider",
            providerPatch: reqBase,
          });
          if (confirmRes.cancelled || !confirmRes.handleId) {
            set({ mutating: false, mutatingAction: null });
            return null;
          }
          confirmHandleId = confirmRes.handleId;
        }
        const outcome = await cpaAdminPort.patchProvider(
          confirmHandleId ? { ...reqBase, confirmHandleId } : reqBase,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    replaceProviderApiKey: async (ref) => {
      const cleanRef = normalizeProviderWriteRef(ref);
      const targetLabel = `${cleanRef.pool} #${cleanRef.index}`;
      const actionLabel = "更换渠道 API 密钥";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const secretRes =
          await cpaAdminPort.promptAdminSecret("provider-api-key");
        if (secretRes.cancelled || !secretRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const reqBase: ProviderPatchRequest = {
          ref: cleanRef,
          patch: {},
          newApiKeyHandleId: secretRes.handleId,
        };
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "patchProvider",
          providerPatch: reqBase,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.patchProvider({
          ...reqBase,
          confirmHandleId: confirmRes.handleId,
        });
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    replaceProviderProxyUrl: async (ref) => {
      const cleanRef = normalizeProviderWriteRef(ref);
      const targetLabel = `${cleanRef.pool} #${cleanRef.index}`;
      const actionLabel = "更换渠道代理地址";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const secretRes =
          await cpaAdminPort.promptAdminSecret("provider-proxy-url");
        if (secretRes.cancelled || !secretRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const reqBase: ProviderPatchRequest = {
          ref: cleanRef,
          patch: {},
          newProxyUrlHandleId: secretRes.handleId,
        };
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "patchProvider",
          providerPatch: reqBase,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.patchProvider({
          ...reqBase,
          confirmHandleId: confirmRes.handleId,
        });
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    deleteProvider: async (ref) => {
      const cleanRef = normalizeProviderWriteRef(ref);
      const targetLabel = `${cleanRef.pool} #${cleanRef.index}`;
      const actionLabel = "删除渠道";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "deleteProvider",
          providerRef: cleanRef,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.deleteProvider(
          cleanRef,
          confirmRes.handleId,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    addClientApiKey: async () => {
      const actionLabel = "新增访问密钥";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const secretRes =
          await cpaAdminPort.promptAdminSecret("client-api-key");
        if (secretRes.cancelled || !secretRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "addClientAPIKey",
          secretHandleId: secretRes.handleId,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.addClientAPIKey(
          secretRes.handleId,
          confirmRes.handleId,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: secretRes.hint || "••••",
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel} · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    replaceClientApiKey: async (index) => {
      const actionLabel = "更换访问密钥";
      const targetLabel = `#${index}`;
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const secretRes =
          await cpaAdminPort.promptAdminSecret("client-api-key");
        if (secretRes.cancelled || !secretRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "replaceClientAPIKey",
          index,
          secretHandleId: secretRes.handleId,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.replaceClientAPIKey(
          index,
          secretRes.handleId,
          confirmRes.handleId,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    deleteClientApiKey: async (index) => {
      const actionLabel = "删除访问密钥";
      const targetLabel = `#${index}`;
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "deleteClientAPIKey",
          index,
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const outcome = await cpaAdminPort.deleteClientAPIKey(
          index,
          confirmRes.handleId,
        );
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const pres = describeWriteOutcome(outcome);
        set({
          mutating: false,
          mutatingAction: null,
          lastWriteOutcome: {
            action: actionLabel,
            target: targetLabel,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        });
        toast[pres.toastTone](`${actionLabel}（${targetLabel}） · ${pres.label}`);
        return outcome;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    clearRemoteLogs: async () => {
      const actionLabel = "清空服务端日志";
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        toast.error(UNCONNECTED_HOST_RUNTIME_LABEL);
        return null;
      }
      if (get().snapshot.readOnlyLock) {
        const msg = describeAdminError("admin_read_only_locked");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }
      if (get().mutating) {
        const msg = describeAdminError("admin_write_busy");
        set({ actionError: msg });
        toast.error(msg);
        return null;
      }

      set({ mutating: true, mutatingAction: actionLabel, actionError: null });
      try {
        const confirmRes = await cpaAdminPort.promptConfirm({
          action: "clearLogs",
        });
        if (confirmRes.cancelled || !confirmRes.handleId) {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const result = await cpaAdminPort.clearLogs(confirmRes.handleId);
        try {
          const snap = await cpaAdminPort.getSnapshot();
          get().ingestAdminSnapshot(snap);
        } catch {
          // Watch stream reconciles snapshot.
        }
        const outcome: WriteOutcome = {
          status: result.status,
          persistedVerified: result.persistedVerified,
          runtimeVerified: result.runtimeVerified,
          readBackSummary: result.readBackSummary,
          affectedAreas: result.affectedAreas,
        };
        const pres = describeWriteOutcome(outcome);
        set((s) => ({
          mutating: false,
          mutatingAction: null,
          logsState: {
            ...s.logsState,
            lines: [],
            nextCursor: "",
            lineCount: 0,
            cursorReset: false,
            error: null,
          },
          lastWriteOutcome: {
            action: actionLabel,
            target: `已清理 ${result.removed} 份日志文件`,
            outcome,
            at: Date.now(),
          },
          actionError: null,
        }));
        toast[pres.toastTone](
          `${actionLabel}（已清理 ${result.removed} 份日志文件） · ${pres.label}`,
        );
        return result;
      } catch (err) {
        const raw =
          typeof err === "string"
            ? err.trim()
            : err instanceof Error
              ? err.message.trim()
              : "";
        if (raw === "cancelled") {
          set({ mutating: false, mutatingAction: null });
          return null;
        }
        const msg = describeAdminError(err);
        set({ mutating: false, mutatingAction: null, actionError: msg });
        toast.error(msg);
        return null;
      }
    },

    refreshOverview: async () => {
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      const wmBefore = get().adminWatermark;
      set({
        isRefreshing: true,
        refreshingSection: "overview",
        actionError: null,
      });
      try {
        const nextSnap = await cpaAdminPort.refreshOverview();
        const applied = applyReturnedSnapshot(nextSnap, wmBefore);
        set({ isRefreshing: false, refreshingSection: null });
        return applied;
      } catch (err) {
        set({
          isRefreshing: false,
          refreshingSection: null,
          actionError: describeAdminError(err),
        });
        return false;
      }
    },

    refreshSection: async (section) => {
      if (!cpaAdminPort.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      const backendSection = toBackendAdminSection(section);
      const wmBefore = get().adminWatermark;
      set({
        isRefreshing: true,
        refreshingSection: section,
        actionError: null,
      });
      try {
        const nextSnap = await cpaAdminPort.refreshSection(backendSection);
        const applied = applyReturnedSnapshot(nextSnap, wmBefore);
        set({ isRefreshing: false, refreshingSection: null });
        return applied;
      } catch (err) {
        set({
          isRefreshing: false,
          refreshingSection: null,
          actionError: describeAdminError(err),
        });
        return false;
      }
    },

    loadAuthFileModels: async (name, force = false) => {
      const trimmed = name.trim();
      if (!trimmed) {
        return null;
      }
      const existing = get().authFileModelsByName[trimmed];
      if (!force && existing?.data && !existing.loading) {
        return existing.data;
      }
      if (!cpaAdminPort.isAvailable()) {
        set((s) => ({
          authFileModelsByName: {
            ...s.authFileModelsByName,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: UNCONNECTED_HOST_RUNTIME_LABEL,
            },
          },
        }));
        return null;
      }

      const epochAtStart = get().snapshot.epoch;
      set((s) => ({
        authFileModelsByName: {
          ...s.authFileModelsByName,
          [trimmed]: {
            loading: true,
            data: existing?.data ?? null,
            error: null,
          },
        },
      }));

      try {
        const result = await cpaAdminPort.loadAuthFileModels(trimmed);
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          authFileModelsByName: {
            ...s.authFileModelsByName,
            [trimmed]: {
              loading: false,
              data: result,
              error: null,
            },
          },
        }));
        return result;
      } catch (err) {
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          authFileModelsByName: {
            ...s.authFileModelsByName,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: describeAdminError(err),
            },
          },
        }));
        return null;
      }
    },

    loadPluginConfig: async (id, force = false) => {
      const trimmed = id.trim();
      if (!trimmed) {
        return null;
      }
      const existing = get().pluginConfigById[trimmed];
      if (!force && existing?.data && !existing.loading) {
        return existing.data;
      }
      if (!cpaAdminPort.isAvailable()) {
        set((s) => ({
          pluginConfigById: {
            ...s.pluginConfigById,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: UNCONNECTED_HOST_RUNTIME_LABEL,
            },
          },
        }));
        return null;
      }

      const epochAtStart = get().snapshot.epoch;
      set((s) => ({
        pluginConfigById: {
          ...s.pluginConfigById,
          [trimmed]: {
            loading: true,
            data: existing?.data ?? null,
            error: null,
          },
        },
      }));

      try {
        const result = await cpaAdminPort.loadPluginConfig(trimmed);
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          pluginConfigById: {
            ...s.pluginConfigById,
            [trimmed]: {
              loading: false,
              data: result,
              error: null,
            },
          },
        }));
        return result;
      } catch (err) {
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          pluginConfigById: {
            ...s.pluginConfigById,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: describeAdminError(err),
            },
          },
        }));
        return null;
      }
    },

    loadLogs: async (options) => {
      if (!cpaAdminPort.isAvailable()) {
        set((s) => ({
          logsState: {
            ...s.logsState,
            loading: false,
            error: UNCONNECTED_HOST_RUNTIME_LABEL,
          },
        }));
        return null;
      }
      const current = get().logsState;
      if (current.loading) {
        return null;
      }

      const reset = Boolean(options?.reset);
      const cursor = reset ? "" : current.nextCursor;
      const after = options?.after ?? 0;
      const limit = Math.min(
        2000,
        Math.max(1, options?.limit ?? DEFAULT_LOG_PAGE_LIMIT),
      );
      const epochAtStart = get().snapshot.epoch;

      set((s) => ({
        logsState: {
          ...s.logsState,
          loading: true,
          error: null,
        },
      }));

      try {
        const page = await cpaAdminPort.loadLogs(cursor, after, limit);
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => {
          const prev = s.logsState;
          const replaceStream = reset || page.cursorReset;
          const combined = replaceStream
            ? [...page.lines]
            : [...prev.lines, ...page.lines];
          const bounded =
            combined.length > MAX_BUFFERED_LOG_LINES
              ? combined.slice(combined.length - MAX_BUFFERED_LOG_LINES)
              : combined;

          return {
            logsState: {
              ...prev,
              lines: bounded,
              nextCursor: page.nextCursor || prev.nextCursor,
              latestTimestamp:
                page.latestTimestamp > 0
                  ? page.latestTimestamp
                  : prev.latestTimestamp,
              lineCount: page.lineCount,
              cursorReset: page.cursorReset,
              loading: false,
              error: null,
              loadedOnce: true,
            },
          };
        });
        return page;
      } catch (err) {
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          logsState: {
            ...s.logsState,
            loading: false,
            error: describeAdminError(err),
          },
        }));
        return null;
      }
    },

    setLogsPaused: (paused) => {
      set((s) => ({
        logsState: {
          ...s.logsState,
          paused,
        },
      }));
    },

    clearLogsView: () => {
      set((s) => ({
        logsState: {
          ...s.logsState,
          lines: [],
          cursorReset: false,
          error: null,
        },
      }));
    },

    loadErrorLog: async (name, force = false) => {
      const trimmed = name.trim();
      if (!trimmed) {
        return null;
      }
      const existing = get().errorLogDiagnosisByName[trimmed];
      if (!force && existing?.data && !existing.loading) {
        return existing.data;
      }
      if (!cpaAdminPort.isAvailable()) {
        set((s) => ({
          errorLogDiagnosisByName: {
            ...s.errorLogDiagnosisByName,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: UNCONNECTED_HOST_RUNTIME_LABEL,
            },
          },
        }));
        return null;
      }

      const epochAtStart = get().snapshot.epoch;
      set((s) => ({
        errorLogDiagnosisByName: {
          ...s.errorLogDiagnosisByName,
          [trimmed]: {
            loading: true,
            data: existing?.data ?? null,
            error: null,
          },
        },
      }));

      try {
        const diagnosis = await cpaAdminPort.loadErrorLog(trimmed);
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          errorLogDiagnosisByName: {
            ...s.errorLogDiagnosisByName,
            [trimmed]: {
              loading: false,
              data: diagnosis,
              error: null,
            },
          },
        }));
        return diagnosis;
      } catch (err) {
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          errorLogDiagnosisByName: {
            ...s.errorLogDiagnosisByName,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: describeAdminError(err),
            },
          },
        }));
        return null;
      }
    },

    loadRequestLog: async (id, force = false) => {
      const trimmed = id.trim();
      if (!trimmed) {
        return null;
      }
      const existing = get().requestLogDiagnosisById[trimmed];
      if (!force && existing?.data && !existing.loading) {
        return existing.data;
      }
      if (!cpaAdminPort.isAvailable()) {
        set((s) => ({
          requestLogDiagnosisById: {
            ...s.requestLogDiagnosisById,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: UNCONNECTED_HOST_RUNTIME_LABEL,
            },
          },
        }));
        return null;
      }

      const epochAtStart = get().snapshot.epoch;
      set((s) => ({
        requestLogDiagnosisById: {
          ...s.requestLogDiagnosisById,
          [trimmed]: {
            loading: true,
            data: existing?.data ?? null,
            error: null,
          },
        },
      }));

      try {
        const diagnosis = await cpaAdminPort.loadRequestLog(trimmed);
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          requestLogDiagnosisById: {
            ...s.requestLogDiagnosisById,
            [trimmed]: {
              loading: false,
              data: diagnosis,
              error: null,
            },
          },
        }));
        return diagnosis;
      } catch (err) {
        if (get().snapshot.epoch !== epochAtStart) {
          return null;
        }
        set((s) => ({
          requestLogDiagnosisById: {
            ...s.requestLogDiagnosisById,
            [trimmed]: {
              loading: false,
              data: existing?.data ?? null,
              error: describeAdminError(err),
            },
          },
        }));
        return null;
      }
    },

    hasAutoLoadedSection: (epochRaw, section) =>
      autoLoadedSectionKeys.has(`${epochRaw}:${section}`),

    markAutoLoadedSection: (epochRaw, section) => {
      autoLoadedSectionKeys.add(`${epochRaw}:${section}`);
    },

    resetAdminStoreForTest: () => {
      activeAdminSyncSessionId++;
      activeAdminSubscriberCount = 0;
      autoLoadedSectionKeys.clear();
      const stop = activeAdminStopWatch;
      activeAdminStopWatch = null;
      stop?.();
      const currentViewGen = useNavigationStore.getState().viewGeneration;
      set({
        adminHostAvailable: false,
        adminHostBanner: null,
        adminInitialized: false,
        activeNodeId: DEFAULT_LOCAL_NODE_ID,
        viewGeneration: currentViewGen,
        streamWatermarks: createStreamWatermarkTable(currentViewGen),
        adminSlicesByNode: {},
        minAcceptedEpochRaw: "0",
        snapshot: createInitialAdminSnapshot("0"),
        adminWatermark: createSnapshotWatermark(),
        activeSection: "overview",
        isRefreshing: false,
        refreshingSection: null,
        isTogglingLock: false,
        mutating: false,
        mutatingAction: null,
        actionError: null,
        ...emptyDetailCaches(),
      });
    },
  };
});

// Keep adminStore.activeSection & viewGeneration synchronized with navigationStore.
useNavigationStore.subscribe((state, prevState) => {
  if (state.adminSection !== prevState.adminSection) {
    if (useAdminStore.getState().activeSection !== state.adminSection) {
      useAdminStore.setState({ activeSection: state.adminSection });
    }
  }
  if (state.viewGeneration !== prevState.viewGeneration) {
    const observedNodeId = state.getObservedNodeId();
    const adm = useAdminStore.getState();
    if (observedNodeId !== adm.activeNodeId) {
      adm.setActiveAdminNode(observedNodeId, state.viewGeneration);
    } else if (adm.viewGeneration !== state.viewGeneration) {
      useAdminStore.setState({
        viewGeneration: state.viewGeneration,
        streamWatermarks: setStreamViewGeneration(
          adm.streamWatermarks,
          state.viewGeneration,
        ),
      });
    }
  }
});
