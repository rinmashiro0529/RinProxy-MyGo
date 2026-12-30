import { create } from "zustand";
import {
  getWorkspaceBridgeClient,
  UNCONNECTED_HOST_RUNTIME_LABEL,
} from "@/lib/bridge-client";
import { describeErrorCode } from "@/lib/formatters";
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
  evaluateStreamEnvelope,
  isValidStreamNodeId,
  setStreamViewGeneration,
  type StreamWatermarkDecisionReason,
  type StreamWatermarkEnvelope,
  type StreamWatermarkTableState,
} from "@/stores/stream-watermark";
import type {
  AccountDetailDTO,
  ConnectionEvent,
  ConnectionSnapshot,
  DiagnosticsSnapshotDTO,
  QuotaWorkspaceSnapshot,
} from "../bindings/system";

export interface PendingSecretHandle {
  readonly boundServerAddress: string;
  readonly handleId: string;
  readonly hint: string;
}

export interface RestoreFailureNotice {
  readonly code: string;
  readonly description: string;
}

export const INITIAL_CONNECTION_SNAPSHOT: ConnectionSnapshot = {
  state: "unconfigured",
  epoch: "0",
  credentialRevision: "0",
  seq: "0",
  serverAddress: "",
  candidateAddress: "",
  intentId: "",
  isRememberedInVault: false,
  lastAttempt: "",
  lastError: "",
  tainted: false,
};

export const INITIAL_QUOTA_SNAPSHOT: QuotaWorkspaceSnapshot = {
  epoch: "0",
  seq: "0",
  loaded: false,
  accounts: [],
  operation: {
    operationId: "",
    phase: "",
    busy: false,
    planned: 0,
    processed: 0,
    succeeded: 0,
    failed: 0,
    skipped: 0,
  },
  capabilityWarning: null,
  lastError: null,
};

export const INITIAL_DIAGNOSTICS_SNAPSHOT: DiagnosticsSnapshotDTO = {
  epoch: "0",
  accounts: [],
};

function normalizeErrorCode(err: unknown): string {
  if (typeof err === "string") {
    return normalizeRawErrorMessage(err);
  }
  if (err instanceof Error && err.message) {
    return normalizeRawErrorMessage(err.message);
  }
  return "unknown_error";
}

function normalizeRawErrorMessage(raw: string): string {
  const trimmed = raw.trim();
  const lower = trimmed.toLowerCase();
  if (lower.includes("decrypt_failed") || lower.includes("decrypt failure")) {
    return "decrypt_failed";
  }
  if (
    lower.includes("storage_unavailable") ||
    lower.includes("storage unavailable")
  ) {
    return "storage_unavailable";
  }
  if (
    lower.includes("credential_state_uncertain") ||
    lower === "pending" ||
    lower.includes("pending")
  ) {
    return "credential_state_uncertain";
  }
  if (lower.includes("credential_not_found") || lower.includes("secret not found")) {
    return "credential_not_found";
  }
  return trimmed;
}

function buildRestoreFailureNotice(code: string): RestoreFailureNotice {
  return {
    code,
    description: describeErrorCode(code),
  };
}

export interface WorkspaceNodeSlice {
  readonly nodeId: string;
  readonly connectionSnapshot: ConnectionSnapshot;
  readonly quotaSnapshot: QuotaWorkspaceSnapshot;
  readonly diagnosticsSnapshot: DiagnosticsSnapshotDTO;
}

export function createInitialWorkspaceNodeSlice(
  nodeId: string,
  epoch = "0",
): WorkspaceNodeSlice {
  return {
    nodeId,
    connectionSnapshot: {
      ...INITIAL_CONNECTION_SNAPSHOT,
      epoch,
    },
    quotaSnapshot: {
      ...INITIAL_QUOTA_SNAPSHOT,
      epoch,
      operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
    },
    diagnosticsSnapshot: {
      ...INITIAL_DIAGNOSTICS_SNAPSHOT,
      epoch,
    },
  };
}

export interface WorkspaceStoreState {
  hostRuntimeAvailable: boolean;
  hostStatusBanner: string | null;
  initializing: boolean;
  initialized: boolean;

  activeNodeId: string;
  viewGeneration: number;
  streamWatermarks: StreamWatermarkTableState;
  nodeSlices: Readonly<Record<string, WorkspaceNodeSlice>>;

  highWaterEpochRaw: string;
  connectionSnapshot: ConnectionSnapshot;
  connectionWatermark: SnapshotWatermarkState;
  activeConnectIntentId: string;

  serverDraft: string;
  rememberDraft: boolean;
  pendingSecret: PendingSecretHandle | null;
  handleInvalidatedByAddressChange: boolean;
  promptNotice: string | null;
  isPromptingKey: boolean;
  isSubmittingConnect: boolean;
  isForgetting: boolean;
  connectionActionError: string | null;
  restoreFailure: RestoreFailureNotice | null;

  quotaSnapshot: QuotaWorkspaceSnapshot;
  quotaWatermark: SnapshotWatermarkState;
  quotaActionError: string | null;
  refreshingAccountId: string | null;

  selectedAccountId: string | null;
  selectedAccountDetail: AccountDetailDTO | null;
  isLoadingAccountDetail: boolean;
  accountDetailError: string | null;

  diagnosticsSnapshot: DiagnosticsSnapshotDTO;
  isLoadingDiagnostics: boolean;
  diagnosticsError: string | null;

  startWorkspaceSync: () => () => void;
  setActiveWorkspaceNode: (
    nodeId: string,
    nextViewGeneration?: number,
  ) => number;
  ingestNodeConnectionBaseline: (
    envelope: StreamWatermarkEnvelope,
    snapshot: ConnectionSnapshot,
    options?: {
      readonly capturedViewGeneration?: number;
      readonly authoritativeBaseline?: boolean;
    },
  ) => StreamWatermarkDecisionReason;
  ingestNodeQuotaFrame: (
    envelope: StreamWatermarkEnvelope,
    snapshot: QuotaWorkspaceSnapshot,
    capturedViewGeneration?: number,
  ) => StreamWatermarkDecisionReason;
  ingestConnectionEvent: (event: ConnectionEvent) => FrameDecisionReason;
  ingestConnectionSnapshot: (snapshot: ConnectionSnapshot) => FrameDecisionReason;
  ingestQuotaSnapshot: (snapshot: QuotaWorkspaceSnapshot) => FrameDecisionReason;

  setServerDraft: (nextAddress: string) => void;
  setRememberDraft: (remember: boolean) => void;
  promptManagementKey: () => Promise<boolean>;
  submitConnect: () => Promise<boolean>;
  cancelActiveConnect: () => Promise<void>;
  forgetConnection: () => Promise<boolean>;
  dismissRestoreFailure: () => void;

  refreshAllQuota: (force: boolean) => Promise<void>;
  refreshSingleAccount: (accountId: string, force?: boolean) => Promise<void>;
  cancelActiveRefresh: () => Promise<void>;
  loadAccountDetail: (accountId: string) => Promise<void>;
  clearAccountDetail: () => void;
  refreshDiagnostics: () => Promise<void>;

  resetWorkspaceForTest: () => void;
}

let activeSyncSessionId = 0;

export const useWorkspaceStore = create<WorkspaceStoreState>((set, get) => ({
  hostRuntimeAvailable: false,
  hostStatusBanner: null,
  initializing: false,
  initialized: false,

  activeNodeId: DEFAULT_LOCAL_NODE_ID,
  viewGeneration: useNavigationStore.getState().viewGeneration,
  streamWatermarks: createStreamWatermarkTable(
    useNavigationStore.getState().viewGeneration,
  ),
  nodeSlices: {},

  highWaterEpochRaw: "0",
  connectionSnapshot: { ...INITIAL_CONNECTION_SNAPSHOT },
  connectionWatermark: createSnapshotWatermark(),
  activeConnectIntentId: "",

  serverDraft: "",
  rememberDraft: true,
  pendingSecret: null,
  handleInvalidatedByAddressChange: false,
  promptNotice: null,
  isPromptingKey: false,
  isSubmittingConnect: false,
  isForgetting: false,
  connectionActionError: null,
  restoreFailure: null,

  quotaSnapshot: {
    ...INITIAL_QUOTA_SNAPSHOT,
    operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
  },
  quotaWatermark: createSnapshotWatermark(),
  quotaActionError: null,
  refreshingAccountId: null,

  selectedAccountId: null,
  selectedAccountDetail: null,
  isLoadingAccountDetail: false,
  accountDetailError: null,

  diagnosticsSnapshot: { ...INITIAL_DIAGNOSTICS_SNAPSHOT },
  isLoadingDiagnostics: false,
  diagnosticsError: null,

  setActiveWorkspaceNode: (nodeId, nextViewGeneration) => {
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
    const slice =
      state.nodeSlices[validNodeId] ??
      createInitialWorkspaceNodeSlice(validNodeId);
    const switchingNode = validNodeId !== state.activeNodeId;

    set({
      activeNodeId: validNodeId,
      viewGeneration: nextGen,
      streamWatermarks: setStreamViewGeneration(state.streamWatermarks, nextGen),
      ...(switchingNode
        ? {
            connectionSnapshot: slice.connectionSnapshot,
            quotaSnapshot: slice.quotaSnapshot,
            diagnosticsSnapshot: slice.diagnosticsSnapshot,
            selectedAccountId: null,
            selectedAccountDetail: null,
            accountDetailError: null,
          }
        : {}),
    });
    return nextGen;
  },

  ingestNodeConnectionBaseline: (envelope, snapshot, options) => {
    const state = get();
    const prevBarrier = state.streamWatermarks.nodeBarriers[envelope.nodeId];
    const normalizedEnvelope: StreamWatermarkEnvelope = {
      ...envelope,
      streamKey: envelope.streamKey || "connection",
    };
    const evaluation = evaluateStreamEnvelope(
      state.streamWatermarks,
      normalizedEnvelope,
      {
        mode: "replaceable-snapshot",
        capturedViewGeneration: options?.capturedViewGeneration,
        authoritativeBaseline: options?.authoritativeBaseline ?? true,
      },
    );
    if (!evaluation.accepted) {
      set({ streamWatermarks: evaluation.nextTable });
      return evaluation.reason;
    }

    const sessionChanged =
      prevBarrier !== undefined &&
      prevBarrier.initialized &&
      (prevBarrier.nodeEpochRaw !== normalizedEnvelope.nodeEpoch ||
        prevBarrier.credentialRevisionRaw !==
          normalizedEnvelope.credentialRevision);

    const existingSlice =
      state.nodeSlices[envelope.nodeId] ??
      createInitialWorkspaceNodeSlice(
        envelope.nodeId,
        normalizedEnvelope.nodeEpoch,
      );

    const shouldResetNodeQuota =
      sessionChanged ||
      (snapshot.state === "unconfigured" && !snapshot.serverAddress);

    const updatedSlice: WorkspaceNodeSlice = {
      nodeId: envelope.nodeId,
      connectionSnapshot: snapshot,
      quotaSnapshot: shouldResetNodeQuota
        ? {
            ...INITIAL_QUOTA_SNAPSHOT,
            epoch: snapshot.epoch || normalizedEnvelope.nodeEpoch,
            operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
          }
        : existingSlice.quotaSnapshot,
      diagnosticsSnapshot: shouldResetNodeQuota
        ? {
            epoch: snapshot.epoch || normalizedEnvelope.nodeEpoch,
            accounts: [],
          }
        : existingSlice.diagnosticsSnapshot,
    };

    const updates: Partial<WorkspaceStoreState> = {
      streamWatermarks: evaluation.nextTable,
      nodeSlices: {
        ...state.nodeSlices,
        [envelope.nodeId]: updatedSlice,
      },
    };

    if (envelope.nodeId === state.activeNodeId) {
      updates.connectionSnapshot = updatedSlice.connectionSnapshot;
      if (shouldResetNodeQuota) {
        updates.quotaSnapshot = updatedSlice.quotaSnapshot;
        updates.diagnosticsSnapshot = updatedSlice.diagnosticsSnapshot;
      }
      if (sessionChanged || shouldResetNodeQuota) {
        updates.selectedAccountId = null;
        updates.selectedAccountDetail = null;
        updates.accountDetailError = null;
      }
    }

    set(updates);
    return evaluation.reason;
  },

  ingestNodeQuotaFrame: (envelope, snapshot, capturedViewGeneration) => {
    const state = get();
    const normalizedEnvelope: StreamWatermarkEnvelope = {
      ...envelope,
      streamKey: envelope.streamKey || "quota",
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

    const existingSlice =
      state.nodeSlices[envelope.nodeId] ??
      createInitialWorkspaceNodeSlice(
        envelope.nodeId,
        normalizedEnvelope.nodeEpoch,
      );
    const updatedSlice: WorkspaceNodeSlice = {
      ...existingSlice,
      quotaSnapshot: snapshot,
    };

    const updates: Partial<WorkspaceStoreState> = {
      streamWatermarks: evaluation.nextTable,
      nodeSlices: {
        ...state.nodeSlices,
        [envelope.nodeId]: updatedSlice,
      },
    };

    if (envelope.nodeId === state.activeNodeId) {
      updates.quotaSnapshot = snapshot;
      updates.refreshingAccountId = snapshot.operation.busy
        ? state.refreshingAccountId
        : null;
      if (state.selectedAccountId) {
        const updatedInList = snapshot.accounts.find(
          (acc) => acc.accountId === state.selectedAccountId,
        );
        if (updatedInList) {
          updates.selectedAccountDetail = updatedInList;
        }
      }
    }

    set(updates);
    return evaluation.reason;
  },

  ingestConnectionSnapshot: (snapshot) => {
    const state = get();
    const evaluation = evaluateReplaceableSnapshot(
      state.connectionWatermark,
      { epoch: snapshot.epoch, seq: snapshot.seq },
      state.highWaterEpochRaw,
    );
    if (!evaluation.accepted) {
      set({ connectionWatermark: evaluation.nextWatermark });
      return evaluation.reason;
    }

    const nextHighWater = maxUInt64Raw(state.highWaterEpochRaw, snapshot.epoch);
    const prevEpochBig = parseUInt64Exact(state.connectionWatermark.epochRaw) ?? 0n;
    const nextEpochBig = parseUInt64Exact(snapshot.epoch) ?? 0n;
    const epochAdvanced =
      state.connectionWatermark.initialized && nextEpochBig > prevEpochBig;

    const updates: Partial<WorkspaceStoreState> = {
      connectionSnapshot: snapshot,
      connectionWatermark: evaluation.nextWatermark,
      highWaterEpochRaw: nextHighWater,
      activeConnectIntentId:
        snapshot.state === "connecting" ? snapshot.intentId : "",
    };

    if (!state.serverDraft && (snapshot.serverAddress || snapshot.candidateAddress)) {
      updates.serverDraft = snapshot.serverAddress || snapshot.candidateAddress;
    }

    if (snapshot.state === "connected" && snapshot.lastError === "") {
      updates.restoreFailure = null;
      updates.connectionActionError = null;
    }

    if (snapshot.lastAttempt === "forgotten" && snapshot.lastError === "") {
      updates.restoreFailure = null;
      updates.connectionActionError = null;
    }

    // If epoch rotated to an unconfigured state (e.g., forgetConnection), purge old-epoch quota/detail/diagnostics immediately.
    if (epochAdvanced && snapshot.state === "unconfigured" && !snapshot.serverAddress) {
      const quotaEpochBig = parseUInt64Exact(state.quotaSnapshot.epoch) ?? 0n;
      if (quotaEpochBig < nextEpochBig) {
        updates.quotaSnapshot = {
          ...INITIAL_QUOTA_SNAPSHOT,
          epoch: snapshot.epoch,
          operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
        };
      }
      updates.selectedAccountId = null;
      updates.selectedAccountDetail = null;
      updates.accountDetailError = null;
      updates.diagnosticsSnapshot = {
        epoch: snapshot.epoch,
        accounts: [],
      };
    } else if (epochAdvanced && state.selectedAccountId) {
      // Account IDs are per-epoch SHA-256 aliases; clear stale alias selection when a new connection epoch is accepted.
      updates.selectedAccountId = null;
      updates.selectedAccountDetail = null;
      updates.accountDetailError = null;
    }

    const existingActiveSlice =
      state.nodeSlices[state.activeNodeId] ??
      createInitialWorkspaceNodeSlice(state.activeNodeId, snapshot.epoch);
    updates.nodeSlices = {
      ...state.nodeSlices,
      [state.activeNodeId]: {
        ...existingActiveSlice,
        connectionSnapshot: snapshot,
        quotaSnapshot: updates.quotaSnapshot ?? existingActiveSlice.quotaSnapshot,
        diagnosticsSnapshot:
          updates.diagnosticsSnapshot ?? existingActiveSlice.diagnosticsSnapshot,
      },
    };

    set(updates);
    return evaluation.reason;
  },

  ingestConnectionEvent: (event) => {
    if (event.kind === "resyncRequired") {
      const bridge = getWorkspaceBridgeClient();
      if (bridge.connection.isAvailable()) {
        void bridge.connection
          .getSnapshot()
          .then((snap) => {
            get().ingestConnectionSnapshot(snap);
          })
          .catch(() => {});
      }
      return "gap-resync-required";
    }

    const eventEpoch = parseUInt64Exact(event.epoch);
    const eventSeq = parseUInt64Exact(event.seq);
    if (eventEpoch === null || eventSeq === null) {
      const wm = get().connectionWatermark;
      set({
        connectionWatermark: {
          ...wm,
          droppedCount: wm.droppedCount + 1,
          lastDecision: "invalid-uint64",
        },
      });
      return "invalid-uint64";
    }

    const mergedSnapshot: ConnectionSnapshot = {
      ...event.payload,
      epoch: event.payload.epoch || event.epoch,
      seq: event.payload.seq || event.seq,
    };
    return get().ingestConnectionSnapshot(mergedSnapshot);
  },

  ingestQuotaSnapshot: (snapshot) => {
    const state = get();
    const evaluation = evaluateReplaceableSnapshot(
      state.quotaWatermark,
      { epoch: snapshot.epoch, seq: snapshot.seq },
      state.highWaterEpochRaw,
    );
    if (!evaluation.accepted) {
      set({ quotaWatermark: evaluation.nextWatermark });
      return evaluation.reason;
    }

    const nextHighWater = maxUInt64Raw(state.highWaterEpochRaw, snapshot.epoch);
    const updates: Partial<WorkspaceStoreState> = {
      quotaSnapshot: snapshot,
      quotaWatermark: evaluation.nextWatermark,
      highWaterEpochRaw: nextHighWater,
      refreshingAccountId: snapshot.operation.busy
        ? state.refreshingAccountId
        : null,
    };

    if (state.selectedAccountId) {
      const updatedInList = snapshot.accounts.find(
        (acc) => acc.accountId === state.selectedAccountId,
      );
      if (updatedInList) {
        updates.selectedAccountDetail = updatedInList;
      }
    }

    const existingActiveSlice =
      state.nodeSlices[state.activeNodeId] ??
      createInitialWorkspaceNodeSlice(state.activeNodeId, snapshot.epoch);
    updates.nodeSlices = {
      ...state.nodeSlices,
      [state.activeNodeId]: {
        ...existingActiveSlice,
        quotaSnapshot: snapshot,
      },
    };

    set(updates);

    const bridge = getWorkspaceBridgeClient();
    if (
      bridge.quota.isAvailable() &&
      (snapshot.loaded || get().connectionSnapshot.state === "connected")
    ) {
      void get().refreshDiagnostics();
    }

    return evaluation.reason;
  },

  startWorkspaceSync: () => {
    const bridge = getWorkspaceBridgeClient();
    const sessionId = ++activeSyncSessionId;
    const isCurrentSession = () => sessionId === activeSyncSessionId;

    const available =
      bridge.connection.isAvailable() && bridge.quota.isAvailable();
    if (!available) {
      set({
        hostRuntimeAvailable: false,
        hostStatusBanner: "当前未连接桌面后台服务（处于界面预览模式）",
        initializing: false,
        initialized: true,
      });
      return () => {
        if (sessionId === activeSyncSessionId) {
          activeSyncSessionId++;
        }
      };
    }

    set({
      hostRuntimeAvailable: true,
      hostStatusBanner: null,
      initializing: true,
    });

    const stopConnectionWatch = bridge.connection.watch(
      (event) => {
        if (!isCurrentSession()) return;
        get().ingestConnectionEvent(event);
      },
      () => {},
    );

    const stopQuotaWatch = bridge.quota.watch(
      (snapshot) => {
        if (!isCurrentSession()) return;
        get().ingestQuotaSnapshot(snapshot);
      },
      () => {},
    );

    void (async () => {
      try {
        const restored = await bridge.connection.restoreSaved();
        if (!isCurrentSession()) return;
        get().ingestConnectionSnapshot(restored);
        if (restored.state !== "connected" && restored.lastError) {
          set({
            restoreFailure: buildRestoreFailureNotice(
              normalizeRawErrorMessage(restored.lastError),
            ),
          });
        }
      } catch (err) {
        if (!isCurrentSession()) return;
        let fallbackCode = normalizeErrorCode(err);
        try {
          const snap = await bridge.connection.getSnapshot();
          if (!isCurrentSession()) return;
          get().ingestConnectionSnapshot(snap);
          if (snap.lastError) {
            fallbackCode = normalizeRawErrorMessage(snap.lastError);
          }
        } catch {
          // Keep fallbackCode extracted from restoreSaved() rejection
        }
        if (
          fallbackCode &&
          fallbackCode !== "busy" &&
          get().connectionSnapshot.state !== "connected"
        ) {
          set({ restoreFailure: buildRestoreFailureNotice(fallbackCode) });
        }
      }

      if (!isCurrentSession()) return;
      try {
        const initialQuota = await bridge.quota.getSnapshot();
        if (!isCurrentSession()) return;
        get().ingestQuotaSnapshot(initialQuota);
      } catch {
        // Quota watch or subsequent connect will populate snapshot
      }

      if (!isCurrentSession()) return;
      if (
        get().connectionSnapshot.state === "connected" ||
        get().quotaSnapshot.loaded
      ) {
        await get().refreshDiagnostics();
      }

      if (isCurrentSession()) {
        set({ initializing: false, initialized: true });
      }
    })();

    return () => {
      if (sessionId === activeSyncSessionId) {
        activeSyncSessionId++;
      }
      stopConnectionWatch();
      stopQuotaWatch();
    };
  },

  setServerDraft: (nextAddress) => {
    const state = get();
    const shouldInvalidateHandle =
      state.pendingSecret !== null &&
      state.pendingSecret.boundServerAddress !== nextAddress;

    set({
      serverDraft: nextAddress,
      pendingSecret: shouldInvalidateHandle ? null : state.pendingSecret,
      handleInvalidatedByAddressChange: shouldInvalidateHandle
        ? true
        : state.handleInvalidatedByAddressChange && state.pendingSecret === null,
      promptNotice: shouldInvalidateHandle ? null : state.promptNotice,
      connectionActionError: null,
    });
  },

  setRememberDraft: (remember) => {
    set({ rememberDraft: remember });
  },

  promptManagementKey: async () => {
    const bridge = getWorkspaceBridgeClient();
    const targetAddress = get().serverDraft.trim();
    if (!targetAddress) {
      set({
        connectionActionError: "invalidServer",
        promptNotice: null,
      });
      return false;
    }
    if (!bridge.connection.isAvailable()) {
      set({
        connectionActionError: UNCONNECTED_HOST_RUNTIME_LABEL,
        promptNotice: null,
      });
      return false;
    }

    set({
      isPromptingKey: true,
      connectionActionError: null,
      promptNotice: null,
    });

    try {
      const currentDraftBefore = get().serverDraft;
      const result = await bridge.connection.promptManagementKey(targetAddress);
      if (result.cancelled || !result.handleId) {
        set({
          isPromptingKey: false,
          pendingSecret: null,
          promptNotice: "已取消输入服务管理密钥。",
        });
        return false;
      }
      // Guard against serverDraft mutation while native dialog was open
      if (get().serverDraft !== currentDraftBefore) {
        set({
          isPromptingKey: false,
          pendingSecret: null,
          handleInvalidatedByAddressChange: true,
          promptNotice: null,
        });
        return false;
      }
      set({
        isPromptingKey: false,
        pendingSecret: {
          boundServerAddress: currentDraftBefore,
          handleId: result.handleId,
          hint: result.hint,
        },
        handleInvalidatedByAddressChange: false,
        promptNotice: `管理密钥已在系统安全窗口中录入（${result.hint || "已隐藏"}）`,
      });
      return true;
    } catch (err) {
      set({
        isPromptingKey: false,
        pendingSecret: null,
        connectionActionError: normalizeErrorCode(err),
      });
      return false;
    }
  },

  submitConnect: async () => {
    const bridge = getWorkspaceBridgeClient();
    const { serverDraft, pendingSecret, rememberDraft } = get();
    const trimmedServer = serverDraft.trim();

    if (!trimmedServer) {
      set({ connectionActionError: "invalidServer" });
      return false;
    }
    if (
      !pendingSecret ||
      !pendingSecret.handleId ||
      pendingSecret.boundServerAddress !== serverDraft
    ) {
      set({
        pendingSecret: null,
        handleInvalidatedByAddressChange: true,
        connectionActionError: "invalid_secret_handle",
      });
      return false;
    }
    if (!bridge.connection.isAvailable()) {
      set({ connectionActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return false;
    }

    // Single-use handle: consume and clear from frontend memory immediately upon submission (INV-002).
    const handleIdToConsume = pendingSecret.handleId;
    set({
      pendingSecret: null,
      handleInvalidatedByAddressChange: false,
      promptNotice: null,
      isSubmittingConnect: true,
      connectionActionError: null,
      restoreFailure: null,
    });

    try {
      const receipt = await bridge.connection.connect({
        serverAddress: trimmedServer,
        secretHandleId: handleIdToConsume,
        remember: rememberDraft,
      });
      set((s) => ({
        isSubmittingConnect: false,
        highWaterEpochRaw: maxUInt64Raw(s.highWaterEpochRaw, receipt.epoch),
        activeConnectIntentId: receipt.intentId || receipt.operationId,
      }));
      return true;
    } catch (err) {
      set({
        isSubmittingConnect: false,
        connectionActionError: normalizeErrorCode(err),
      });
      return false;
    }
  },

  cancelActiveConnect: async () => {
    const bridge = getWorkspaceBridgeClient();
    const intentId =
      get().connectionSnapshot.intentId || get().activeConnectIntentId;
    if (!intentId || !bridge.connection.isAvailable()) {
      return;
    }
    try {
      await bridge.connection.cancelConnect(intentId);
    } catch (err) {
      set({ connectionActionError: normalizeErrorCode(err) });
    }
  },

  forgetConnection: async () => {
    const bridge = getWorkspaceBridgeClient();
    if (!bridge.connection.isAvailable()) {
      set({ connectionActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return false;
    }
    set({
      isForgetting: true,
      pendingSecret: null,
      handleInvalidatedByAddressChange: false,
      promptNotice: null,
      connectionActionError: null,
      restoreFailure: null,
    });
    try {
      await bridge.connection.forgetConnection();
      const snap = await bridge.connection.getSnapshot().catch(() => null);
      if (snap) {
        get().ingestConnectionSnapshot(snap);
      }
      const quotaSnap = await bridge.quota.getSnapshot().catch(() => null);
      if (quotaSnap) {
        get().ingestQuotaSnapshot(quotaSnap);
      }
      set({
        isForgetting: false,
        selectedAccountId: null,
        selectedAccountDetail: null,
        diagnosticsSnapshot: {
          epoch: get().highWaterEpochRaw,
          accounts: [],
        },
      });
      return true;
    } catch (err) {
      const snap = await bridge.connection.getSnapshot().catch(() => null);
      if (snap) {
        get().ingestConnectionSnapshot(snap);
      }
      set({
        isForgetting: false,
        connectionActionError: normalizeErrorCode(err),
      });
      return false;
    }
  },

  dismissRestoreFailure: () => {
    set({ restoreFailure: null });
  },

  refreshAllQuota: async (force) => {
    const bridge = getWorkspaceBridgeClient();
    if (!bridge.quota.isAvailable()) {
      set({ quotaActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return;
    }
    set({ quotaActionError: null, refreshingAccountId: null });
    try {
      const receipt = await bridge.quota.refreshAll(force);
      set((s) => ({
        highWaterEpochRaw: maxUInt64Raw(s.highWaterEpochRaw, receipt.epoch),
      }));
    } catch (err) {
      set({ quotaActionError: normalizeErrorCode(err) });
    }
  },

  refreshSingleAccount: async (accountId, force = true) => {
    const bridge = getWorkspaceBridgeClient();
    if (!bridge.quota.isAvailable()) {
      set({ quotaActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return;
    }
    set({ quotaActionError: null, refreshingAccountId: accountId });
    try {
      const receipt = await bridge.quota.refreshAccount(accountId, force);
      set((s) => ({
        highWaterEpochRaw: maxUInt64Raw(s.highWaterEpochRaw, receipt.epoch),
      }));
    } catch (err) {
      set({
        refreshingAccountId: null,
        quotaActionError: normalizeErrorCode(err),
      });
    }
  },

  cancelActiveRefresh: async () => {
    const bridge = getWorkspaceBridgeClient();
    const { epoch, operation } = get().quotaSnapshot;
    if (!bridge.quota.isAvailable() || !operation.operationId) {
      return;
    }
    try {
      await bridge.quota.cancelRefresh(epoch, operation.operationId);
    } catch (err) {
      set({ quotaActionError: normalizeErrorCode(err) });
    }
  },

  loadAccountDetail: async (accountId) => {
    const bridge = getWorkspaceBridgeClient();
    const fallback =
      get().quotaSnapshot.accounts.find((a) => a.accountId === accountId) ??
      null;
    const expectedEpoch = get().highWaterEpochRaw;

    set({
      selectedAccountId: accountId,
      selectedAccountDetail: fallback,
      isLoadingAccountDetail: bridge.quota.isAvailable(),
      accountDetailError: null,
    });

    if (!bridge.quota.isAvailable()) {
      return;
    }

    try {
      const detail = await bridge.quota.getAccountDetail(accountId);
      const latest = get();
      if (
        latest.selectedAccountId !== accountId ||
        (parseUInt64Exact(latest.highWaterEpochRaw) ?? 0n) >
          (parseUInt64Exact(expectedEpoch) ?? 0n)
      ) {
        return;
      }
      set({
        selectedAccountDetail: detail,
        isLoadingAccountDetail: false,
        accountDetailError: null,
      });
    } catch (err) {
      if (get().selectedAccountId !== accountId) {
        return;
      }
      set({
        isLoadingAccountDetail: false,
        accountDetailError: normalizeErrorCode(err),
      });
    }
  },

  clearAccountDetail: () => {
    set({
      selectedAccountId: null,
      selectedAccountDetail: null,
      isLoadingAccountDetail: false,
      accountDetailError: null,
    });
  },

  refreshDiagnostics: async () => {
    const bridge = getWorkspaceBridgeClient();
    if (!bridge.quota.isAvailable()) {
      set({ diagnosticsError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return;
    }

    set({ isLoadingDiagnostics: true, diagnosticsError: null });
    try {
      const snapshot = await bridge.quota.getDiagnostics();
      const diagEpoch = parseUInt64Exact(snapshot.epoch);
      const minEpoch = parseUInt64Exact(get().highWaterEpochRaw) ?? 0n;
      if (diagEpoch === null || diagEpoch < minEpoch) {
        set({ isLoadingDiagnostics: false });
        return;
      }
      set((s) => ({
        diagnosticsSnapshot: snapshot,
        highWaterEpochRaw: maxUInt64Raw(s.highWaterEpochRaw, snapshot.epoch),
        isLoadingDiagnostics: false,
        diagnosticsError: null,
      }));
    } catch (err) {
      set({
        isLoadingDiagnostics: false,
        diagnosticsError: normalizeErrorCode(err),
      });
    }
  },

  resetWorkspaceForTest: () => {
    activeSyncSessionId++;
    const currentViewGen = useNavigationStore.getState().viewGeneration;
    set({
      hostRuntimeAvailable: false,
      hostStatusBanner: null,
      initializing: false,
      initialized: false,
      activeNodeId: DEFAULT_LOCAL_NODE_ID,
      viewGeneration: currentViewGen,
      streamWatermarks: createStreamWatermarkTable(currentViewGen),
      nodeSlices: {},
      highWaterEpochRaw: "0",
      connectionSnapshot: { ...INITIAL_CONNECTION_SNAPSHOT },
      connectionWatermark: createSnapshotWatermark(),
      activeConnectIntentId: "",
      serverDraft: "",
      rememberDraft: true,
      pendingSecret: null,
      handleInvalidatedByAddressChange: false,
      promptNotice: null,
      isPromptingKey: false,
      isSubmittingConnect: false,
      isForgetting: false,
      connectionActionError: null,
      restoreFailure: null,
      quotaSnapshot: {
        ...INITIAL_QUOTA_SNAPSHOT,
        operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
      },
      quotaWatermark: createSnapshotWatermark(),
      quotaActionError: null,
      refreshingAccountId: null,
      selectedAccountId: null,
      selectedAccountDetail: null,
      isLoadingAccountDetail: false,
      accountDetailError: null,
      diagnosticsSnapshot: { ...INITIAL_DIAGNOSTICS_SNAPSHOT },
      isLoadingDiagnostics: false,
      diagnosticsError: null,
    });
  },
}));

useNavigationStore.subscribe((navState, prevNavState) => {
  if (navState.viewGeneration !== prevNavState.viewGeneration) {
    const observedNodeId = navState.getObservedNodeId();
    const ws = useWorkspaceStore.getState();
    if (observedNodeId !== ws.activeNodeId) {
      ws.setActiveWorkspaceNode(observedNodeId, navState.viewGeneration);
    } else if (ws.viewGeneration !== navState.viewGeneration) {
      useWorkspaceStore.setState({
        viewGeneration: navState.viewGeneration,
        streamWatermarks: setStreamViewGeneration(
          ws.streamWatermarks,
          navState.viewGeneration,
        ),
      });
    }
  }
});
