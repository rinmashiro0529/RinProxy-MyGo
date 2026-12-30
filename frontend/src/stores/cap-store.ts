import { create } from "zustand";
import {
  type CapAccessMode,
  type CapRetryableResource,
  getCapBridgeClient,
  UNCONNECTED_HOST_RUNTIME_LABEL,
} from "@/lib/bridge-client";
import {
  describeErrorCode,
  isMonthlyCapRange,
  isValidUInt64Decimal,
} from "@/lib/formatters";
import { useNavigationStore } from "@/stores/navigation-store";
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
import type {
  CAPRegionDTO,
  CAPWorkspaceSnapshot,
  OperationReceipt,
} from "../bindings/system";

export const EMPTY_CAP_REGION: CAPRegionDTO = {
  status: "idle",
  operationId: "",
  snapshot: null,
  requestedQuery: null,
  error: null,
};

export function createInitialCapSnapshot(epoch = "0"): CAPWorkspaceSnapshot {
  return {
    epoch,
    seq: "0",
    accessMode: "anonymous",
    selectedRange: "86400",
    monthlyOverview: false,
    initial: { ...EMPTY_CAP_REGION },
    trends: { ...EMPTY_CAP_REGION },
    groups: { ...EMPTY_CAP_REGION },
    costs: { ...EMPTY_CAP_REGION },
    requestsPage: { ...EMPTY_CAP_REGION },
    sampleSummary: { ...EMPTY_CAP_REGION },
  };
}

export const INITIAL_CAP_SNAPSHOT: CAPWorkspaceSnapshot =
  createInitialCapSnapshot("0");

function normalizeCapErrorCode(err: unknown): string {
  if (typeof err === "string" && err.trim()) {
    return err.trim();
  }
  if (err instanceof Error && err.message.trim()) {
    return err.message.trim();
  }
  return "unknown_error";
}

const CAP_ERROR_LABELS: Readonly<Record<string, string>> = {
  host_runtime_unavailable: UNCONNECTED_HOST_RUNTIME_LABEL,
  not_connected: "尚未连接服务，请先完成连接",
  pluginUnavailable: "服务端未启用用量统计扩展",
  invalid_query: "查询参数无效，请检查后重试",
  resource_not_failed: "该统计项未失败，无需重试",
  session_closed: "当前连接已关闭，请重新连接后再试",
  managementUnauthorized: "服务管理密钥无效或已过期",
  managementForbidden: "当前管理密钥权限不足",
  rateLimited: "请求过于频繁，请稍后再试",
  timeout: "统计查询超时，请稍后重试",
  network: "网络连接失败，请检查网络",
  busy: "正在加载统计数据，请稍候再试",
  cancelled: "操作已取消",
  unknown_error: "操作未能完成，请稍后重试",
};

function describeCapError(err: unknown): string {
  const code = normalizeCapErrorCode(err);
  if (code === UNCONNECTED_HOST_RUNTIME_LABEL) {
    return UNCONNECTED_HOST_RUNTIME_LABEL;
  }
  return CAP_ERROR_LABELS[code] ?? describeErrorCode(code);
}

export interface CapStoreState {
  capHostAvailable: boolean;
  capHostBanner: string | null;
  capInitialized: boolean;

  activeNodeId: string;
  viewGeneration: number;
  streamWatermarks: StreamWatermarkTableState;
  capSlicesByNode: Readonly<Record<string, CAPWorkspaceSnapshot>>;

  minAcceptedEpochRaw: string;
  capSnapshot: CAPWorkspaceSnapshot;
  capWatermark: SnapshotWatermarkState;

  selectedRangeDraft: string;
  includeSampleDraft: boolean;
  groupsLimitDraft: string;
  requestsLimitDraft: string;

  isSwitchingAccessMode: boolean;
  capActionError: string | null;

  startCapSync: () => () => void;
  setActiveCapNode: (nodeId: string, nextViewGeneration?: number) => number;
  ingestNodeCapFrame: (
    envelope: StreamWatermarkEnvelope,
    snapshot: CAPWorkspaceSnapshot,
    capturedViewGeneration?: number,
  ) => StreamWatermarkDecisionReason;
  syncNodeConnectionBarrier: (
    nodeId: string,
    nodeEpochRaw: string,
    credentialRevisionRaw: string,
    connectionState: string,
  ) => void;
  syncConnectionEpoch: (epochRaw: string, connectionState: string) => void;
  ingestCapSnapshot: (snapshot: CAPWorkspaceSnapshot) => FrameDecisionReason;

  setSelectedRangeDraft: (range: string) => void;
  setIncludeSampleDraft: (includeSample: boolean) => void;
  setGroupsLimitDraft: (limit: string) => void;
  setRequestsLimitDraft: (limit: string) => void;

  setAccessMode: (mode: CapAccessMode) => Promise<boolean>;
  loadOverview: (options?: {
    range?: string;
    includeSample?: boolean;
  }) => Promise<OperationReceipt | null>;
  loadGroupsPage: (
    offset: string,
    limit?: string,
  ) => Promise<OperationReceipt | null>;
  loadRequestsPage: (
    offset: string,
    limit?: string,
  ) => Promise<OperationReceipt | null>;
  retryResource: (
    resource: CapRetryableResource,
  ) => Promise<OperationReceipt | null>;
  cancelOperation: (epoch: string, operationId: string) => Promise<void>;

  resetCapForTest: () => void;
}

let activeCapSyncSessionId = 0;
let activeCapSubscriberCount = 0;
let activeCapStopWatch: (() => void) | null = null;

export const useCapStore = create<CapStoreState>((set, get) => ({
  capHostAvailable: false,
  capHostBanner: null,
  capInitialized: false,

  activeNodeId: DEFAULT_LOCAL_NODE_ID,
  viewGeneration: useNavigationStore.getState().viewGeneration,
  streamWatermarks: createStreamWatermarkTable(
    useNavigationStore.getState().viewGeneration,
  ),
  capSlicesByNode: {},

  minAcceptedEpochRaw: "0",
  capSnapshot: createInitialCapSnapshot("0"),
  capWatermark: createSnapshotWatermark(),

  selectedRangeDraft: "86400",
  includeSampleDraft: false,
  groupsLimitDraft: "50",
  requestsLimitDraft: "50",

  isSwitchingAccessMode: false,
  capActionError: null,

  setActiveCapNode: (nodeId, nextViewGeneration) => {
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
      state.capSlicesByNode[validNodeId] ?? createInitialCapSnapshot("0");

    set({
      activeNodeId: validNodeId,
      viewGeneration: nextGen,
      streamWatermarks: setStreamViewGeneration(state.streamWatermarks, nextGen),
      ...(switchingNode
        ? {
            capSnapshot: nextSlice,
            selectedRangeDraft: nextSlice.selectedRange || "86400",
            capActionError: null,
          }
        : {}),
    });
    return nextGen;
  },

  ingestNodeCapFrame: (envelope, snapshot, capturedViewGeneration) => {
    const state = get();
    const normalizedEnvelope: StreamWatermarkEnvelope = {
      ...envelope,
      streamKey: envelope.streamKey || "cap",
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
      capSlicesByNode: {
        ...state.capSlicesByNode,
        [envelope.nodeId]: snapshot,
      },
      ...(envelope.nodeId === state.activeNodeId
        ? {
            capSnapshot: snapshot,
            selectedRangeDraft:
              snapshot.selectedRange || state.selectedRangeDraft,
            capActionError: null,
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

    const shouldResetSlice = sessionChanged || connectionState === "unconfigured";
    const resetSnap = createInitialCapSnapshot(nextEpochBig.toString());

    set({
      streamWatermarks: nextTable,
      ...(shouldResetSlice
        ? {
            capSlicesByNode: {
              ...state.capSlicesByNode,
              [nodeId]: resetSnap,
            },
            ...(nodeId === state.activeNodeId
              ? {
                  capSnapshot: resetSnap,
                  selectedRangeDraft: "86400",
                  capActionError: null,
                }
              : {}),
          }
        : {}),
    });
  },

  ingestCapSnapshot: (snapshot) => {
    const state = get();
    const evaluation = evaluateReplaceableSnapshot(
      state.capWatermark,
      { epoch: snapshot.epoch, seq: snapshot.seq },
      state.minAcceptedEpochRaw,
    );
    if (!evaluation.accepted) {
      set({ capWatermark: evaluation.nextWatermark });
      return evaluation.reason;
    }

    const nextMinEpoch = maxUInt64Raw(state.minAcceptedEpochRaw, snapshot.epoch);
    set({
      capSnapshot: snapshot,
      capWatermark: evaluation.nextWatermark,
      minAcceptedEpochRaw: nextMinEpoch,
      capSlicesByNode: {
        ...state.capSlicesByNode,
        [state.activeNodeId]: snapshot,
      },
      selectedRangeDraft: snapshot.selectedRange || state.selectedRangeDraft,
      capActionError: null,
    });
    return evaluation.reason;
  },

  syncConnectionEpoch: (epochRaw, connectionState) => {
    const nextEpochBig = parseUInt64Exact(epochRaw);
    if (nextEpochBig === null) {
      return;
    }

    const state = get();
    const currentSnapEpochBig = parseUInt64Exact(state.capSnapshot.epoch) ?? 0n;
    const currentWmEpochBig = parseUInt64Exact(state.capWatermark.epochRaw) ?? 0n;
    const nextFloor = maxUInt64Raw(state.minAcceptedEpochRaw, epochRaw);

    const epochAdvancedBeyondProjection =
      (state.capWatermark.initialized && nextEpochBig > currentWmEpochBig) ||
      (connectionState === "unconfigured" && nextEpochBig > currentSnapEpochBig);

    if (epochAdvancedBeyondProjection) {
      const resetSnap = createInitialCapSnapshot(nextEpochBig.toString());
      set({
        minAcceptedEpochRaw: nextFloor,
        capSnapshot: resetSnap,
        capSlicesByNode: {
          ...state.capSlicesByNode,
          [state.activeNodeId]: resetSnap,
        },
        capWatermark: {
          initialized: false,
          epochRaw: nextEpochBig.toString(),
          seqRaw: "0",
          droppedCount: state.capWatermark.droppedCount,
          lastDecision: state.capWatermark.lastDecision,
        },
        selectedRangeDraft: "86400",
        capActionError: null,
      });
      return;
    }

    if (nextFloor !== state.minAcceptedEpochRaw) {
      set({ minAcceptedEpochRaw: nextFloor });
    }
  },

  startCapSync: () => {
    const port = getCapBridgeClient();

    if (!port.isAvailable()) {
      set({
        capHostAvailable: false,
        capHostBanner: UNCONNECTED_HOST_RUNTIME_LABEL,
        capInitialized: true,
      });
      return () => {};
    }

    activeCapSubscriberCount += 1;
    let released = false;

    if (activeCapSubscriberCount === 1 || activeCapStopWatch === null) {
      const sessionId = ++activeCapSyncSessionId;
      const isCurrentSession = () => sessionId === activeCapSyncSessionId;

      set({
        capHostAvailable: true,
        capHostBanner: null,
      });

      // Re-mount / re-subscribe strictly reads getSnapshot() + watch() only (INV-033).
      // Never auto-fires loadOverview / loadGroupsPage / loadRequestsPage / retryResource!
      const stopWatch = port.watch(
        (snapshot) => {
          if (!isCurrentSession()) return;
          get().ingestCapSnapshot(snapshot);
        },
        () => {
          if (!isCurrentSession()) return;
          // On unexpected stream close (e.g. slow subscriber drop), resync baseline via getSnapshot() only.
          void port
            .getSnapshot()
            .then((snap) => {
              if (!isCurrentSession()) return;
              get().ingestCapSnapshot(snap);
            })
            .catch(() => {});
        },
      );
      activeCapStopWatch = stopWatch;

      void port
        .getSnapshot()
        .then((snap) => {
          if (!isCurrentSession()) return;
          get().ingestCapSnapshot(snap);
          set({ capInitialized: true });
        })
        .catch(() => {
          if (isCurrentSession()) {
            set({ capInitialized: true });
          }
        });
    }

    return () => {
      if (released) {
        return;
      }
      released = true;
      activeCapSubscriberCount = Math.max(0, activeCapSubscriberCount - 1);
      if (activeCapSubscriberCount === 0) {
        activeCapSyncSessionId++;
        const stop = activeCapStopWatch;
        activeCapStopWatch = null;
        stop?.();
      }
    };
  },

  setSelectedRangeDraft: (range) => {
    set({ selectedRangeDraft: range, capActionError: null });
  },

  setIncludeSampleDraft: (includeSample) => {
    set({ includeSampleDraft: includeSample, capActionError: null });
  },

  setGroupsLimitDraft: (limit) => {
    if (isValidUInt64Decimal(limit)) {
      set({ groupsLimitDraft: limit });
    }
  },

  setRequestsLimitDraft: (limit) => {
    if (isValidUInt64Decimal(limit)) {
      set({ requestsLimitDraft: limit });
    }
  },

  setAccessMode: async (mode) => {
    const port = getCapBridgeClient();
    if (!port.isAvailable()) {
      set({ capActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return false;
    }

    const watermarkBefore = get().capWatermark;
    set({ isSwitchingAccessMode: true, capActionError: null });

    try {
      const nextBaseline = await port.setAccessMode(mode);
      const stateAfter = get();
      const evaluation = evaluateReplaceableSnapshot(
        stateAfter.capWatermark,
        { epoch: nextBaseline.epoch, seq: nextBaseline.seq },
        stateAfter.minAcceptedEpochRaw,
      );

      if (evaluation.accepted) {
        set({
          capSnapshot: nextBaseline,
          capWatermark: evaluation.nextWatermark,
          minAcceptedEpochRaw: maxUInt64Raw(
            stateAfter.minAcceptedEpochRaw,
            nextBaseline.epoch,
          ),
          selectedRangeDraft:
            nextBaseline.selectedRange || stateAfter.selectedRangeDraft,
          isSwitchingAccessMode: false,
          capActionError: null,
        });
        return true;
      }

      // If no watch snapshot arrived during the await and the returned baseline has a valid current/newer epoch,
      // replace the projection cleanly while keeping monotonic protection against late watch frames.
      const candEpoch = parseUInt64Exact(nextBaseline.epoch);
      const candSeq = parseUInt64Exact(nextBaseline.seq);
      const floorEpoch = parseUInt64Exact(stateAfter.minAcceptedEpochRaw) ?? 0n;
      if (
        stateAfter.capWatermark === watermarkBefore &&
        candEpoch !== null &&
        candSeq !== null &&
        candEpoch >= floorEpoch
      ) {
        set({
          capSnapshot: nextBaseline,
          capWatermark: {
            initialized: true,
            epochRaw: candEpoch.toString(),
            seqRaw: candSeq.toString(),
            droppedCount: stateAfter.capWatermark.droppedCount,
            lastDecision: "applied",
          },
          minAcceptedEpochRaw: maxUInt64Raw(
            stateAfter.minAcceptedEpochRaw,
            nextBaseline.epoch,
          ),
          selectedRangeDraft:
            nextBaseline.selectedRange || stateAfter.selectedRangeDraft,
          isSwitchingAccessMode: false,
          capActionError: null,
        });
        return true;
      }

      set({ isSwitchingAccessMode: false });
      return evaluation.reason !== "stale-epoch";
    } catch (err) {
      set({
        isSwitchingAccessMode: false,
        capActionError: describeCapError(err),
      });
      return false;
    }
  },

  loadOverview: async (options) => {
    const port = getCapBridgeClient();
    if (!port.isAvailable()) {
      set({ capActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return null;
    }

    const range = options?.range ?? get().selectedRangeDraft;
    const monthly = isMonthlyCapRange(range);
    const includeSample = monthly
      ? false
      : (options?.includeSample ?? get().includeSampleDraft);

    set((s) => ({
      selectedRangeDraft: range,
      includeSampleDraft:
        !monthly && options?.includeSample !== undefined
          ? options.includeSample
          : s.includeSampleDraft,
      capActionError: null,
    }));

    try {
      const receipt = await port.loadOverview({ range, includeSample });
      set((s) => ({
        minAcceptedEpochRaw: maxUInt64Raw(s.minAcceptedEpochRaw, receipt.epoch),
      }));
      return receipt;
    } catch (err) {
      set({ capActionError: describeCapError(err) });
      return null;
    }
  },

  loadGroupsPage: async (offset, limit) => {
    const port = getCapBridgeClient();
    if (!port.isAvailable()) {
      set({ capActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return null;
    }

    const effectiveLimit = limit ?? get().groupsLimitDraft;
    if (
      !isValidUInt64Decimal(offset) ||
      !isValidUInt64Decimal(effectiveLimit)
    ) {
      set({ capActionError: describeCapError("invalid_query") });
      return null;
    }

    set({ groupsLimitDraft: effectiveLimit, capActionError: null });
    try {
      const receipt = await port.loadGroupsPage({
        offset,
        limit: effectiveLimit,
      });
      set((s) => ({
        minAcceptedEpochRaw: maxUInt64Raw(s.minAcceptedEpochRaw, receipt.epoch),
      }));
      return receipt;
    } catch (err) {
      set({ capActionError: describeCapError(err) });
      return null;
    }
  },

  loadRequestsPage: async (offset, limit) => {
    const port = getCapBridgeClient();
    if (!port.isAvailable()) {
      set({ capActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return null;
    }

    const effectiveLimit = limit ?? get().requestsLimitDraft;
    if (
      !isValidUInt64Decimal(offset) ||
      !isValidUInt64Decimal(effectiveLimit)
    ) {
      set({ capActionError: describeCapError("invalid_query") });
      return null;
    }

    set({ requestsLimitDraft: effectiveLimit, capActionError: null });
    try {
      const receipt = await port.loadRequestsPage({
        offset,
        limit: effectiveLimit,
      });
      set((s) => ({
        minAcceptedEpochRaw: maxUInt64Raw(s.minAcceptedEpochRaw, receipt.epoch),
      }));
      return receipt;
    } catch (err) {
      set({ capActionError: describeCapError(err) });
      return null;
    }
  },

  retryResource: async (resource) => {
    const port = getCapBridgeClient();
    if (!port.isAvailable()) {
      set({ capActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return null;
    }

    set({ capActionError: null });
    try {
      const receipt = await port.retryResource(resource);
      set((s) => ({
        minAcceptedEpochRaw: maxUInt64Raw(s.minAcceptedEpochRaw, receipt.epoch),
      }));
      return receipt;
    } catch (err) {
      set({ capActionError: describeCapError(err) });
      return null;
    }
  },

  cancelOperation: async (epoch, operationId) => {
    const port = getCapBridgeClient();
    if (!port.isAvailable() || !operationId) {
      return;
    }
    try {
      await port.cancelOperation(epoch, operationId);
    } catch (err) {
      set({ capActionError: describeCapError(err) });
    }
  },

  resetCapForTest: () => {
    activeCapSyncSessionId++;
    activeCapSubscriberCount = 0;
    const stop = activeCapStopWatch;
    activeCapStopWatch = null;
    stop?.();
    const currentViewGen = useNavigationStore.getState().viewGeneration;
    set({
      capHostAvailable: false,
      capHostBanner: null,
      capInitialized: false,
      activeNodeId: DEFAULT_LOCAL_NODE_ID,
      viewGeneration: currentViewGen,
      streamWatermarks: createStreamWatermarkTable(currentViewGen),
      capSlicesByNode: {},
      minAcceptedEpochRaw: "0",
      capSnapshot: createInitialCapSnapshot("0"),
      capWatermark: createSnapshotWatermark(),
      selectedRangeDraft: "86400",
      includeSampleDraft: false,
      groupsLimitDraft: "50",
      requestsLimitDraft: "50",
      isSwitchingAccessMode: false,
      capActionError: null,
    });
  },
}));

useNavigationStore.subscribe((navState, prevNavState) => {
  if (navState.viewGeneration !== prevNavState.viewGeneration) {
    const observedNodeId = navState.getObservedNodeId();
    const cap = useCapStore.getState();
    if (observedNodeId !== cap.activeNodeId) {
      cap.setActiveCapNode(observedNodeId, navState.viewGeneration);
    } else if (cap.viewGeneration !== navState.viewGeneration) {
      useCapStore.setState({
        viewGeneration: navState.viewGeneration,
        streamWatermarks: setStreamViewGeneration(
          cap.streamWatermarks,
          navState.viewGeneration,
        ),
      });
    }
  }
});
