import { isMyGo } from "mygo-runtime";
import { create } from "zustand";
import { UNCONNECTED_HOST_RUNTIME_LABEL } from "@/lib/bridge-client";
import { describeErrorCode } from "@/lib/formatters";
import { useNavigationStore } from "@/stores/navigation-store";
import { DEFAULT_LOCAL_NODE_ID } from "@/stores/stream-watermark";
import {
  type ConfirmPromptResult,
  type DesiredChangeDTO,
  type DistributeCredentialRefRequest,
  type DistributeCredentialResult,
  type DryRunEvaluationDTO,
  type DryRunSpec,
  type FleetNodeDTO,
  FleetService,
  type FlightRecorderStatusDTO,
  GatewayService,
  type GatewayStatusDTO,
  type RoutingRuleDTO,
  type UpsertRoutingRuleRequest,
  type UpsertVirtualKeyRequest,
  type UpsertVirtualKeyResult,
  type VirtualKeyDTO,
} from "../bindings/system";

export interface GatewayBridgePort {
  isAvailable(): boolean;
  getStatus(): Promise<GatewayStatusDTO>;
  setFlightRecorderEnabled(enabled: boolean): Promise<GatewayStatusDTO>;
  shredFlightRecorder(): Promise<GatewayStatusDTO>;
  listVirtualKeys(): Promise<VirtualKeyDTO[]>;
  upsertVirtualKey(req: UpsertVirtualKeyRequest): Promise<UpsertVirtualKeyResult>;
  listRoutingRules(): Promise<RoutingRuleDTO[]>;
  upsertRoutingRule(req: UpsertRoutingRuleRequest): Promise<RoutingRuleDTO>;
  deleteRoutingRule(ruleId: string): Promise<void>;
  evaluateRouteDryRun(spec: DryRunSpec): Promise<DryRunEvaluationDTO>;
}

export interface FleetBridgePort {
  isAvailable(): boolean;
  listNodes(): Promise<FleetNodeDTO[]>;
  listDesiredChanges(nodeId: string): Promise<DesiredChangeDTO[]>;
  promptConfirmDistribute(
    req: DistributeCredentialRefRequest,
  ): Promise<ConfirmPromptResult>;
  distributeCredentialByRef(
    req: DistributeCredentialRefRequest,
  ): Promise<DistributeCredentialResult>;
}

export const hostGatewayAdapter: GatewayBridgePort = {
  isAvailable: () => isMyGo(),
  getStatus: () =>
    isMyGo()
      ? GatewayService.getStatus()
      : Promise.reject(new Error("host_runtime_unavailable")),
  setFlightRecorderEnabled: (enabled) =>
    isMyGo()
      ? GatewayService.setFlightRecorderEnabled(enabled)
      : Promise.reject(new Error("host_runtime_unavailable")),
  shredFlightRecorder: () =>
    isMyGo()
      ? GatewayService.shredFlightRecorder()
      : Promise.reject(new Error("host_runtime_unavailable")),
  listVirtualKeys: () =>
    isMyGo()
      ? GatewayService.listVirtualKeys()
      : Promise.reject(new Error("host_runtime_unavailable")),
  upsertVirtualKey: (req) =>
    isMyGo()
      ? GatewayService.upsertVirtualKey(req)
      : Promise.reject(new Error("host_runtime_unavailable")),
  listRoutingRules: () =>
    isMyGo()
      ? GatewayService.listRoutingRules()
      : Promise.reject(new Error("host_runtime_unavailable")),
  upsertRoutingRule: (req) =>
    isMyGo()
      ? GatewayService.upsertRoutingRule(req)
      : Promise.reject(new Error("host_runtime_unavailable")),
  deleteRoutingRule: (ruleId) =>
    isMyGo()
      ? GatewayService.deleteRoutingRule(ruleId)
      : Promise.reject(new Error("host_runtime_unavailable")),
  evaluateRouteDryRun: (spec) =>
    isMyGo()
      ? GatewayService.evaluateRouteDryRun(spec)
      : Promise.reject(new Error("host_runtime_unavailable")),
};

export const hostFleetAdapter: FleetBridgePort = {
  isAvailable: () => isMyGo(),
  listNodes: () =>
    isMyGo()
      ? FleetService.listNodes()
      : Promise.reject(new Error("host_runtime_unavailable")),
  listDesiredChanges: (nodeId) =>
    isMyGo()
      ? FleetService.listDesiredChanges(nodeId)
      : Promise.reject(new Error("host_runtime_unavailable")),
  promptConfirmDistribute: (req) =>
    isMyGo()
      ? FleetService.promptConfirmDistribute(req)
      : Promise.reject(new Error("host_runtime_unavailable")),
  distributeCredentialByRef: (req) =>
    isMyGo()
      ? FleetService.distributeCredentialByRef(req)
      : Promise.reject(new Error("host_runtime_unavailable")),
};

let activeGatewayBridgeOverride: GatewayBridgePort | null = null;
let activeFleetBridgeOverride: FleetBridgePort | null = null;

export function getGatewayBridgeClient(): GatewayBridgePort {
  return activeGatewayBridgeOverride ?? hostGatewayAdapter;
}

export function setGatewayBridgeClient(port: GatewayBridgePort): void {
  activeGatewayBridgeOverride = port;
}

export function resetGatewayBridgeClient(): void {
  activeGatewayBridgeOverride = null;
}

export function getFleetBridgeClient(): FleetBridgePort {
  return activeFleetBridgeOverride ?? hostFleetAdapter;
}

export function setFleetBridgeClient(port: FleetBridgePort): void {
  activeFleetBridgeOverride = port;
}

export function resetFleetBridgeClient(): void {
  activeFleetBridgeOverride = null;
}

export const INITIAL_FLIGHT_RECORDER_STATUS: FlightRecorderStatusDTO = {
  enabled: false,
  shredding: false,
  disabledReason: "uninitialized",
  dekGeneration: 0,
  enqueued: 0,
  persisted: 0,
  droppedQueueFull: 0,
  sealFailures: 0,
};

export const INITIAL_GATEWAY_STATUS: GatewayStatusDTO = {
  ready: false,
  draining: false,
  inFlight: 0,
  telemetryDropped: 0,
  ledgerCorrupt: false,
  scannerReady: false,
  adapterReady: false,
  modelsCount: 0,
  listenAddr: "",
  mode: "local_federated",
  flightRecorder: { ...INITIAL_FLIGHT_RECORDER_STATUS },
};

const FLEET_ERROR_LABELS: Readonly<Record<string, string>> = {
  host_runtime_unavailable: UNCONNECTED_HOST_RUNTIME_LABEL,
  not_connected: "尚未连接服务，请先完成连接",
  busy: "当前有操作正在进行，请稍候再试",
  cancelled: "操作已取消",
  invalid_argument: "输入的参数格式无效，请检查后重试",
  invalid_confirm_handle: "操作确认已失效，请重新确认后再试",
  native_input_unavailable: "无法打开系统确认窗口，已取消本次操作",
  invalid_dry_run_query: "试算条件格式无效，请检查后重试",
  rule_not_found: "未找到对应的路由规则",
  virtual_key_not_found: "未找到对应的访问密钥",
  node_not_found: "未找到目标服务节点",
  gateway_not_ready: "本地网关尚未就绪，请稍后再试",
  gateway_draining: "本地网关正在停止接收新请求，请稍后再试",
  ledger_corrupt: "本地记录状态异常，请尝试重置或重新加载",
  flight_recorder_shredding: "正在清理记录，请稍候再试",
  distribute_failed: "凭据分发失败，请检查目标节点连接状态",
  unauthorized: "当前认证已失效，请重新验证连接",
  forbidden: "权限不足，无法执行此操作",
  timeout: "请求超时，请稍后重试",
  network: "网络连接失败，请检查网络",
  unknown_error: "操作未能完成，请稍后重试",
};

function describeFleetError(err: unknown): string {
  const raw =
    typeof err === "string"
      ? err.trim()
      : err instanceof Error
        ? err.message.trim()
        : "";
  if (!raw) {
    return "操作未能完成，请稍后重试";
  }
  if (raw === UNCONNECTED_HOST_RUNTIME_LABEL) {
    return UNCONNECTED_HOST_RUNTIME_LABEL;
  }
  return FLEET_ERROR_LABELS[raw] ?? describeErrorCode(raw);
}

function indexNodesById(
  nodes: readonly FleetNodeDTO[],
): Readonly<Record<string, FleetNodeDTO>> {
  const map: Record<string, FleetNodeDTO> = {};
  for (const node of nodes) {
    if (node.nodeId) {
      map[node.nodeId] = node;
    }
  }
  return map;
}

export interface FleetStoreState {
  gatewayHostAvailable: boolean;
  fleetHostAvailable: boolean;
  hostBanner: string | null;
  initialized: boolean;

  viewGeneration: number;
  droppedStaleResponses: number;

  gatewayStatus: GatewayStatusDTO;
  virtualKeys: readonly VirtualKeyDTO[];
  routingRules: readonly RoutingRuleDTO[];
  nodes: readonly FleetNodeDTO[];
  nodesById: Readonly<Record<string, FleetNodeDTO>>;
  desiredChanges: readonly DesiredChangeDTO[];
  desiredChangesByNode: Readonly<Record<string, readonly DesiredChangeDTO[]>>;
  lastDryRunResult: DryRunEvaluationDTO | null;
  lastDistributeOutcome: DistributeCredentialResult | null;

  isLoadingStatus: boolean;
  isTogglingFlightRecorder: boolean;
  isShreddingFlightRecorder: boolean;
  isLoadingVirtualKeys: boolean;
  isMutatingVirtualKey: boolean;
  isLoadingRoutingRules: boolean;
  isMutatingRoutingRule: boolean;
  isEvaluatingDryRun: boolean;
  isLoadingNodes: boolean;
  isLoadingDesiredChanges: boolean;
  isDistributingCredential: boolean;

  actionError: string | null;
  dryRunError: string | null;

  syncViewGeneration: (nextGeneration?: number) => number;
  refreshFleetOverview: (nodeId?: string) => Promise<boolean>;

  getStatus: () => Promise<GatewayStatusDTO | null>;
  setFlightRecorderEnabled: (
    enabled: boolean,
  ) => Promise<GatewayStatusDTO | null>;
  shredFlightRecorder: () => Promise<GatewayStatusDTO | null>;
  listVirtualKeys: () => Promise<readonly VirtualKeyDTO[] | null>;
  upsertVirtualKey: (
    req: UpsertVirtualKeyRequest,
  ) => Promise<UpsertVirtualKeyResult | null>;
  listRoutingRules: () => Promise<readonly RoutingRuleDTO[] | null>;
  upsertRoutingRule: (
    req: UpsertRoutingRuleRequest,
  ) => Promise<RoutingRuleDTO | null>;
  deleteRoutingRule: (ruleId: string) => Promise<boolean>;
  evaluateRouteDryRun: (spec: DryRunSpec) => Promise<DryRunEvaluationDTO | null>;
  clearDryRunResult: () => void;

  listNodes: () => Promise<readonly FleetNodeDTO[] | null>;
  listDesiredChanges: (
    nodeId?: string,
  ) => Promise<readonly DesiredChangeDTO[] | null>;
  promptConfirmDistribute: (
    req: DistributeCredentialRefRequest,
  ) => Promise<ConfirmPromptResult | null>;
  distributeCredentialByRef: (
    req: DistributeCredentialRefRequest,
  ) => Promise<DistributeCredentialResult | null>;
  confirmAndDistributeCredential: (
    req: Omit<DistributeCredentialRefRequest, "confirmHandleId">,
  ) => Promise<DistributeCredentialResult | null>;

  resetFleetStoreForTest: () => void;
}

export const useFleetStore = create<FleetStoreState>((set, get) => {
  const isViewCurrent = (capturedGeneration: number): boolean => {
    if (get().viewGeneration !== capturedGeneration) {
      set((s) => ({ droppedStaleResponses: s.droppedStaleResponses + 1 }));
      return false;
    }
    return true;
  };

  const resolveObservedNodeId = (explicitNodeId?: string): string => {
    if (typeof explicitNodeId === "string" && explicitNodeId.trim().length > 0) {
      return explicitNodeId.trim();
    }
    return useNavigationStore.getState().getObservedNodeId();
  };

  return {
    gatewayHostAvailable: false,
    fleetHostAvailable: false,
    hostBanner: null,
    initialized: false,

    viewGeneration: useNavigationStore.getState().viewGeneration,
    droppedStaleResponses: 0,

    gatewayStatus: {
      ...INITIAL_GATEWAY_STATUS,
      flightRecorder: { ...INITIAL_FLIGHT_RECORDER_STATUS },
    },
    virtualKeys: [],
    routingRules: [],
    nodes: [],
    nodesById: {},
    desiredChanges: [],
    desiredChangesByNode: {},
    lastDryRunResult: null,
    lastDistributeOutcome: null,

    isLoadingStatus: false,
    isTogglingFlightRecorder: false,
    isShreddingFlightRecorder: false,
    isLoadingVirtualKeys: false,
    isMutatingVirtualKey: false,
    isLoadingRoutingRules: false,
    isMutatingRoutingRule: false,
    isEvaluatingDryRun: false,
    isLoadingNodes: false,
    isLoadingDesiredChanges: false,
    isDistributingCredential: false,

    actionError: null,
    dryRunError: null,

    syncViewGeneration: (nextGeneration) => {
      const target =
        typeof nextGeneration === "number" &&
        Number.isInteger(nextGeneration) &&
        nextGeneration >= 1
          ? nextGeneration
          : get().viewGeneration + 1;
      const observedNodeId = resolveObservedNodeId();
      set((s) => ({
        viewGeneration: target,
        desiredChanges: s.desiredChangesByNode[observedNodeId] ?? [],
        isEvaluatingDryRun: false,
        dryRunError: null,
        actionError: null,
      }));
      return target;
    },

    refreshFleetOverview: async (nodeId) => {
      const gw = getGatewayBridgeClient();
      const fl = getFleetBridgeClient();
      const gwAvail = gw.isAvailable();
      const flAvail = fl.isAvailable();
      if (!gwAvail && !flAvail) {
        set({
          gatewayHostAvailable: false,
          fleetHostAvailable: false,
          hostBanner: UNCONNECTED_HOST_RUNTIME_LABEL,
          initialized: true,
        });
        return false;
      }

      const capturedGen = get().viewGeneration;
      const targetNodeId = resolveObservedNodeId(nodeId);
      set({
        gatewayHostAvailable: gwAvail,
        fleetHostAvailable: flAvail,
        hostBanner: null,
        actionError: null,
      });

      const [statusRes, keysRes, rulesRes, nodesRes, changesRes] =
        await Promise.allSettled([
          gwAvail ? gw.getStatus() : Promise.resolve(null),
          gwAvail ? gw.listVirtualKeys() : Promise.resolve(null),
          gwAvail ? gw.listRoutingRules() : Promise.resolve(null),
          flAvail ? fl.listNodes() : Promise.resolve(null),
          flAvail
            ? fl.listDesiredChanges(targetNodeId)
            : Promise.resolve(null),
        ]);

      if (!isViewCurrent(capturedGen)) {
        return false;
      }

      set((s) => {
        const nextNodes =
          nodesRes.status === "fulfilled" && nodesRes.value !== null
            ? nodesRes.value
            : s.nodes;
        const nextChangesForNode =
          changesRes.status === "fulfilled" && changesRes.value !== null
            ? changesRes.value
            : (s.desiredChangesByNode[targetNodeId] ?? []);
        return {
          initialized: true,
          gatewayStatus:
            statusRes.status === "fulfilled" && statusRes.value !== null
              ? statusRes.value
              : s.gatewayStatus,
          virtualKeys:
            keysRes.status === "fulfilled" && keysRes.value !== null
              ? keysRes.value
              : s.virtualKeys,
          routingRules:
            rulesRes.status === "fulfilled" && rulesRes.value !== null
              ? rulesRes.value
              : s.routingRules,
          nodes: nextNodes,
          nodesById: indexNodesById(nextNodes),
          desiredChanges: nextChangesForNode,
          desiredChangesByNode: {
            ...s.desiredChangesByNode,
            [targetNodeId]: nextChangesForNode,
          },
        };
      });
      return true;
    },

    getStatus: async () => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({
          gatewayHostAvailable: false,
          hostBanner: UNCONNECTED_HOST_RUNTIME_LABEL,
        });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({
        gatewayHostAvailable: true,
        isLoadingStatus: true,
        actionError: null,
      });
      try {
        const status = await gw.getStatus();
        if (!isViewCurrent(capturedGen)) {
          return null;
        }
        set({ gatewayStatus: status, isLoadingStatus: false });
        return status;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          return null;
        }
        set({
          isLoadingStatus: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    setFlightRecorderEnabled: async (enabled) => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({ isTogglingFlightRecorder: true, actionError: null });
      try {
        const nextStatus = await gw.setFlightRecorderEnabled(Boolean(enabled));
        if (!isViewCurrent(capturedGen)) {
          set({ isTogglingFlightRecorder: false });
          return null;
        }
        set({
          gatewayStatus: nextStatus,
          isTogglingFlightRecorder: false,
        });
        return nextStatus;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isTogglingFlightRecorder: false });
          return null;
        }
        set({
          isTogglingFlightRecorder: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    shredFlightRecorder: async () => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({ isShreddingFlightRecorder: true, actionError: null });
      try {
        const nextStatus = await gw.shredFlightRecorder();
        if (!isViewCurrent(capturedGen)) {
          set({ isShreddingFlightRecorder: false });
          return null;
        }
        set({
          gatewayStatus: nextStatus,
          isShreddingFlightRecorder: false,
        });
        return nextStatus;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isShreddingFlightRecorder: false });
          return null;
        }
        set({
          isShreddingFlightRecorder: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    listVirtualKeys: async () => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({ isLoadingVirtualKeys: true, actionError: null });
      try {
        const list = (await gw.listVirtualKeys()) ?? [];
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingVirtualKeys: false });
          return null;
        }
        set({ virtualKeys: list, isLoadingVirtualKeys: false });
        return list;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingVirtualKeys: false });
          return null;
        }
        set({
          isLoadingVirtualKeys: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    upsertVirtualKey: async (req) => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({ isMutatingVirtualKey: true, actionError: null });
      try {
        const res = await gw.upsertVirtualKey(req);
        const refreshed = await gw.listVirtualKeys().catch(() => null);
        if (!isViewCurrent(capturedGen)) {
          set({ isMutatingVirtualKey: false });
          return null;
        }
        set((s) => {
          const nextKeys =
            refreshed ??
            (s.virtualKeys.some(
              (item) => item.virtualKeyId === res.virtualKey.virtualKeyId,
            )
              ? s.virtualKeys.map((item) =>
                  item.virtualKeyId === res.virtualKey.virtualKeyId
                    ? res.virtualKey
                    : item,
                )
              : [...s.virtualKeys, res.virtualKey]);
          return {
            virtualKeys: nextKeys,
            isMutatingVirtualKey: false,
          };
        });
        return res;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isMutatingVirtualKey: false });
          return null;
        }
        set({
          isMutatingVirtualKey: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    listRoutingRules: async () => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({ isLoadingRoutingRules: true, actionError: null });
      try {
        const rules = (await gw.listRoutingRules()) ?? [];
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingRoutingRules: false });
          return null;
        }
        set({ routingRules: rules, isLoadingRoutingRules: false });
        return rules;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingRoutingRules: false });
          return null;
        }
        set({
          isLoadingRoutingRules: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    upsertRoutingRule: async (req) => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({ isMutatingRoutingRule: true, actionError: null });
      try {
        const saved = await gw.upsertRoutingRule(req);
        const refreshed = await gw.listRoutingRules().catch(() => null);
        if (!isViewCurrent(capturedGen)) {
          set({ isMutatingRoutingRule: false });
          return null;
        }
        set((s) => {
          const nextRules =
            refreshed ??
            (s.routingRules.some((r) => r.ruleId === saved.ruleId)
              ? s.routingRules.map((r) =>
                  r.ruleId === saved.ruleId ? saved : r,
                )
              : [...s.routingRules, saved]);
          return {
            routingRules: nextRules,
            isMutatingRoutingRule: false,
          };
        });
        return saved;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isMutatingRoutingRule: false });
          return null;
        }
        set({
          isMutatingRoutingRule: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    deleteRoutingRule: async (ruleId) => {
      const trimmed = ruleId.trim();
      if (!trimmed) {
        return false;
      }
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return false;
      }
      const capturedGen = get().viewGeneration;
      set({ isMutatingRoutingRule: true, actionError: null });
      try {
        await gw.deleteRoutingRule(trimmed);
        const refreshed = await gw.listRoutingRules().catch(() => null);
        if (!isViewCurrent(capturedGen)) {
          set({ isMutatingRoutingRule: false });
          return false;
        }
        set((s) => ({
          routingRules:
            refreshed ?? s.routingRules.filter((r) => r.ruleId !== trimmed),
          isMutatingRoutingRule: false,
        }));
        return true;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isMutatingRoutingRule: false });
          return false;
        }
        set({
          isMutatingRoutingRule: false,
          actionError: describeFleetError(err),
        });
        return false;
      }
    },

    evaluateRouteDryRun: async (spec) => {
      const gw = getGatewayBridgeClient();
      if (!gw.isAvailable()) {
        set({ dryRunError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({ isEvaluatingDryRun: true, dryRunError: null });
      try {
        const result = await gw.evaluateRouteDryRun(spec);
        if (!isViewCurrent(capturedGen)) {
          return null;
        }
        set({
          lastDryRunResult: result,
          isEvaluatingDryRun: false,
          dryRunError: null,
        });
        return result;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          return null;
        }
        set({
          isEvaluatingDryRun: false,
          dryRunError: describeFleetError(err),
        });
        return null;
      }
    },

    clearDryRunResult: () => {
      set({
        lastDryRunResult: null,
        dryRunError: null,
        isEvaluatingDryRun: false,
      });
    },

    listNodes: async () => {
      const fl = getFleetBridgeClient();
      if (!fl.isAvailable()) {
        set({
          fleetHostAvailable: false,
          actionError: UNCONNECTED_HOST_RUNTIME_LABEL,
        });
        return null;
      }
      const capturedGen = get().viewGeneration;
      set({
        fleetHostAvailable: true,
        isLoadingNodes: true,
        actionError: null,
      });
      try {
        const nodes = (await fl.listNodes()) ?? [];
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingNodes: false });
          return null;
        }
        set({
          nodes,
          nodesById: indexNodesById(nodes),
          isLoadingNodes: false,
        });
        return nodes;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingNodes: false });
          return null;
        }
        set({
          isLoadingNodes: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    listDesiredChanges: async (nodeId) => {
      const fl = getFleetBridgeClient();
      if (!fl.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const targetNodeId = resolveObservedNodeId(nodeId);
      const capturedGen = get().viewGeneration;
      set({ isLoadingDesiredChanges: true, actionError: null });
      try {
        const changes = (await fl.listDesiredChanges(targetNodeId)) ?? [];
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingDesiredChanges: false });
          return null;
        }
        set((s) => ({
          desiredChanges:
            resolveObservedNodeId() === targetNodeId
              ? changes
              : s.desiredChanges,
          desiredChangesByNode: {
            ...s.desiredChangesByNode,
            [targetNodeId]: changes,
          },
          isLoadingDesiredChanges: false,
        }));
        return changes;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isLoadingDesiredChanges: false });
          return null;
        }
        set({
          isLoadingDesiredChanges: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    promptConfirmDistribute: async (req) => {
      const fl = getFleetBridgeClient();
      if (!fl.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      try {
        return await fl.promptConfirmDistribute(req);
      } catch (err) {
        set({ actionError: describeFleetError(err) });
        return null;
      }
    },

    distributeCredentialByRef: async (req) => {
      const fl = getFleetBridgeClient();
      if (!fl.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const capturedGen = get().viewGeneration;
      const targetNodeId = req.targetNodeId?.trim() || DEFAULT_LOCAL_NODE_ID;
      set({ isDistributingCredential: true, actionError: null });
      try {
        const outcome = await fl.distributeCredentialByRef(req);
        const refreshedChanges = await fl
          .listDesiredChanges(targetNodeId)
          .catch(() => null);
        if (!isViewCurrent(capturedGen)) {
          set({ isDistributingCredential: false });
          return outcome;
        }
        set((s) => ({
          isDistributingCredential: false,
          lastDistributeOutcome: outcome,
          ...(refreshedChanges !== null
            ? {
                desiredChanges:
                  resolveObservedNodeId() === targetNodeId
                    ? refreshedChanges
                    : s.desiredChanges,
                desiredChangesByNode: {
                  ...s.desiredChangesByNode,
                  [targetNodeId]: refreshedChanges,
                },
              }
            : {}),
        }));
        return outcome;
      } catch (err) {
        if (!isViewCurrent(capturedGen)) {
          set({ isDistributingCredential: false });
          return null;
        }
        set({
          isDistributingCredential: false,
          actionError: describeFleetError(err),
        });
        return null;
      }
    },

    confirmAndDistributeCredential: async (req) => {
      const fl = getFleetBridgeClient();
      if (!fl.isAvailable()) {
        set({ actionError: UNCONNECTED_HOST_RUNTIME_LABEL });
        return null;
      }
      const confirmed = await get().promptConfirmDistribute(req);
      if (!confirmed || confirmed.cancelled || !confirmed.handleId) {
        return null;
      }
      return get().distributeCredentialByRef({
        ...req,
        confirmHandleId: confirmed.handleId,
      });
    },

    resetFleetStoreForTest: () => {
      set({
        gatewayHostAvailable: false,
        fleetHostAvailable: false,
        hostBanner: null,
        initialized: false,
        viewGeneration: useNavigationStore.getState().viewGeneration,
        droppedStaleResponses: 0,
        gatewayStatus: {
          ...INITIAL_GATEWAY_STATUS,
          flightRecorder: { ...INITIAL_FLIGHT_RECORDER_STATUS },
        },
        virtualKeys: [],
        routingRules: [],
        nodes: [],
        nodesById: {},
        desiredChanges: [],
        desiredChangesByNode: {},
        lastDryRunResult: null,
        lastDistributeOutcome: null,
        isLoadingStatus: false,
        isTogglingFlightRecorder: false,
        isShreddingFlightRecorder: false,
        isLoadingVirtualKeys: false,
        isMutatingVirtualKey: false,
        isLoadingRoutingRules: false,
        isMutatingRoutingRule: false,
        isEvaluatingDryRun: false,
        isLoadingNodes: false,
        isLoadingDesiredChanges: false,
        isDistributingCredential: false,
        actionError: null,
        dryRunError: null,
      });
    },
  };
});

useNavigationStore.subscribe((state, prevState) => {
  if (state.viewGeneration !== prevState.viewGeneration) {
    useFleetStore.getState().syncViewGeneration(state.viewGeneration);
  }
});
