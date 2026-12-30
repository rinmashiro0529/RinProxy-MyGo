import { vi } from "vitest";
import type {
  ChatConversation,
  ChatEvent,
  ChatFolder,
  ChatMessage,
  ChatSummary,
  Command,
  ConfirmPromptResult,
  ConnectionSnapshot,
  Decision,
  DesiredChangeDTO,
  DistributeCredentialRefRequest,
  DistributeCredentialResult,
  DryRunEvaluationDTO,
  DryRunSpec,
  ExportResult,
  FleetNodeDTO,
  GatewayStatusDTO,
  InferenceState,
  Model,
  PickImagesResult,
  QuotaWorkspaceSnapshot,
  RoutingRuleDTO,
  Scope,
  UpsertRoutingRuleRequest,
  UpsertVirtualKeyRequest,
  UpsertVirtualKeyResult,
  VirtualKeyDTO,
} from "@/bindings/system";
import {
  type ChatBridgePort,
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import {
  type ChatLiveSnapshotDTO,
  EMPTY_TOKEN_COUNTS,
  useChatStore,
} from "@/stores/chat-store";
import {
  type FleetBridgePort,
  type GatewayBridgePort,
  INITIAL_FLIGHT_RECORDER_STATUS,
  INITIAL_GATEWAY_STATUS,
  resetFleetBridgeClient,
  resetGatewayBridgeClient,
  setFleetBridgeClient,
  setGatewayBridgeClient,
} from "@/stores/fleet-store";
import {
  DEFAULT_LOCAL_NODE_ID,
  makeStreamPartitionKey,
  type StreamWatermarkEnvelope,
} from "@/stores/stream-watermark";

/** Minimal connected host + multi-node federation harness for shell & store tests. */

const EPOCH = "5";
const DEFAULT_TOPOLOGY_EPOCH = "1";

export function makeShellSummary(
  overrides: Partial<ChatSummary> & Pick<ChatSummary, "id" | "title">,
): ChatSummary {
  return {
    version: "1",
    placeholder: false,
    server: "https://cpa-chat.example.internal",
    summary: "",
    messageCount: "0",
    lastState: "completed",
    webSearch: false,
    updatedAt: "1795800000000",
    lastMessageAt: "1795800000000",
    pinned: false,
    folderId: "",
    ...overrides,
  };
}

export function makeFleetNode(
  overrides: Partial<FleetNodeDTO> & Pick<FleetNodeDTO, "nodeId" | "name">,
): FleetNodeDTO {
  const isLocal = overrides.nodeId === DEFAULT_LOCAL_NODE_ID;
  return {
    kind: isLocal ? "local" : "remote",
    baseUrl: isLocal
      ? "http://127.0.0.1:8317"
      : `https://${overrides.nodeId}.cpa.example.internal`,
    trustZone: isLocal ? "loopback" : "managed_remote",
    metadataOnly: !isLocal,
    hasManagementSecret: true,
    hasInferenceSecret: true,
    knownIps: isLocal ? ["127.0.0.1"] : ["203.0.113.10"],
    serverVersion: "v8.1.40",
    enabled: true,
    readOnlyLock: !isLocal,
    sortOrder: isLocal ? 0 : 1,
    createdAt: 1795800000,
    updatedAt: 1795800000,
    ...overrides,
  };
}

export function makeStreamEnvelope(
  overrides: Partial<StreamWatermarkEnvelope> = {},
): StreamWatermarkEnvelope {
  return {
    topologyEpoch: DEFAULT_TOPOLOGY_EPOCH,
    nodeId: DEFAULT_LOCAL_NODE_ID,
    streamKey: "quota",
    nodeEpoch: EPOCH,
    credentialRevision: "1",
    seq: "1",
    ...overrides,
  };
}

const CONNECTED: ConnectionSnapshot = {
  state: "connected",
  epoch: EPOCH,
  credentialRevision: "1",
  seq: "1",
  serverAddress: "https://cpa.example.internal",
  candidateAddress: "",
  intentId: "",
  isRememberedInVault: true,
  lastAttempt: "accepted",
  lastError: "",
  tainted: false,
};

const QUOTA: QuotaWorkspaceSnapshot = {
  epoch: EPOCH,
  seq: "1",
  loaded: true,
  accounts: [],
  operation: {
    operationId: "",
    phase: "completed",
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

const DECISION: Decision = {
  epoch: EPOCH,
  operationId: "op-send",
  confirmationId: "",
  previousServer: "",
  currentServer: "",
  messages: 0,
  images: 0,
  truncate: 0,
};

export interface ShellHarnessOptions {
  summaries?: ChatSummary[];
  folders?: ChatFolder[];
  models?: Model[];
  bound?: boolean;
  topologyEpoch?: string;
  nodeEpoch?: string;
  credentialRevision?: string;
  nodes?: FleetNodeDTO[];
  gatewayStatus?: Partial<GatewayStatusDTO>;
  virtualKeys?: VirtualKeyDTO[];
  routingRules?: RoutingRuleDTO[];
  desiredChangesByNode?: Record<string, DesiredChangeDTO[]>;
  liveSnapshotsByPartition?: Record<string, ChatLiveSnapshotDTO>;
}

export function createShellHarness(options: ShellHarnessOptions = {}) {
  const summaries = [...(options.summaries ?? [])];
  const folders = [...(options.folders ?? [])];
  const models = options.models ?? [];
  const topologyEpoch = options.topologyEpoch ?? DEFAULT_TOPOLOGY_EPOCH;
  const nodeEpoch = options.nodeEpoch ?? EPOCH;
  const credentialRevision = options.credentialRevision ?? "1";

  const fleetNodes: FleetNodeDTO[] = options.nodes
    ? [...options.nodes]
    : [
        makeFleetNode({
          nodeId: DEFAULT_LOCAL_NODE_ID,
          name: "本机联邦入口 :8317",
        }),
      ];
  let gatewayStatus: GatewayStatusDTO = {
    ...INITIAL_GATEWAY_STATUS,
    ready: true,
    scannerReady: true,
    adapterReady: true,
    listenAddr: "127.0.0.1:8317",
    flightRecorder: {
      ...INITIAL_FLIGHT_RECORDER_STATUS,
      enabled: true,
      disabledReason: "",
      dekGeneration: 1,
    },
    ...options.gatewayStatus,
  };
  const virtualKeys: VirtualKeyDTO[] = [...(options.virtualKeys ?? [])];
  const routingRules: RoutingRuleDTO[] = [...(options.routingRules ?? [])];
  const desiredChangesByNode: Record<string, DesiredChangeDTO[]> = {
    ...(options.desiredChangesByNode ?? {}),
  };
  const liveSnapshots = new Map<string, ChatLiveSnapshotDTO>(
    Object.entries(options.liveSnapshotsByPartition ?? {}),
  );

  let watchClosed = 0;
  let watchOpened = 0;
  let inference: InferenceState = {
    epoch: nodeEpoch,
    credentialRevision,
    bound: options.bound ?? models.length > 0,
    options: [],
    models,
    modelId: models[0]?.id ?? "",
    effort: "automatic",
  };
  const snapshot: ChatEvent = {
    version: "1",
    epoch: nodeEpoch,
    operationId: "stream-chat-1",
    seq: "1",
    kind: "snapshot",
    payload: [],
  };

  const spies = {
    createConversation: vi.fn(async (webSearch: boolean): Promise<ChatSummary> => {
      const summary = makeShellSummary({
        id: `conv-new-${summaries.length + 1}`,
        title: "新对话",
        placeholder: true,
        webSearch,
      });
      summaries.unshift(summary);
      return summary;
    }),
    searchConversations: vi.fn(async (query: string): Promise<string[]> =>
      summaries
        .filter((s) => s.summary.includes(query) || s.title.includes(query))
        .map((s) => s.id),
    ),
    readConversation: vi.fn(async (conversationId: string): Promise<ChatConversation> => {
      const summary = summaries.find((s) => s.id === conversationId);
      if (!summary) throw new Error("notFound");
      return { systemPrompt: "", summary, messages: [] };
    }),
    setPinned: vi.fn(async (scope: Scope, pinned: boolean): Promise<string> => {
      const idx = summaries.findIndex((s) => s.id === scope.conversationId);
      if (idx < 0) throw new Error("notFound");
      const nextVer = (BigInt(summaries[idx]!.version) + 1n).toString();
      summaries[idx] = { ...summaries[idx]!, pinned, version: nextVer };
      return nextVer;
    }),
    listFolders: vi.fn(async (): Promise<ChatFolder[]> => [...folders]),
    createFolder: vi.fn(async (name: string): Promise<ChatFolder> => {
      const folder: ChatFolder = {
        id: `folder-${folders.length + 1}`,
        name,
        sortOrder: String(folders.length),
        createdAt: "1795800000000",
        updatedAt: "1795800000000",
      };
      folders.push(folder);
      return folder;
    }),
    renameFolder: vi.fn(async (id: string, name: string): Promise<ChatFolder> => {
      const idx = folders.findIndex((f) => f.id === id);
      if (idx < 0) throw new Error("notFound");
      folders[idx] = { ...folders[idx]!, name };
      return folders[idx]!;
    }),
    deleteFolder: vi.fn(async (id: string): Promise<void> => {
      const idx = folders.findIndex((f) => f.id === id);
      if (idx >= 0) folders.splice(idx, 1);
      for (let i = 0; i < summaries.length; i += 1) {
        if (summaries[i]!.folderId === id) {
          summaries[i] = { ...summaries[i]!, folderId: "" };
        }
      }
    }),
    moveToFolder: vi.fn(async (scope: Scope, folderId: string): Promise<string> => {
      const idx = summaries.findIndex((s) => s.id === scope.conversationId);
      if (idx < 0) throw new Error("notFound");
      const nextVer = (BigInt(summaries[idx]!.version) + 1n).toString();
      summaries[idx] = { ...summaries[idx]!, folderId, version: nextVer };
      return nextVer;
    }),
    setWebSearch: vi.fn(async (scope: Scope, webSearch: boolean): Promise<string> => {
      const idx = summaries.findIndex((s) => s.id === scope.conversationId);
      if (idx < 0) throw new Error("notFound");
      const nextVer = (BigInt(summaries[idx]!.version) + 1n).toString();
      summaries[idx] = { ...summaries[idx]!, webSearch, version: nextVer };
      return nextVer;
    }),
    selectReplyVersion: vi.fn(async (scope: Scope, _versionId: string): Promise<string> => {
      const idx = summaries.findIndex((s) => s.id === scope.conversationId);
      if (idx < 0) throw new Error("notFound");
      const nextVer = (BigInt(summaries[idx]!.version) + 1n).toString();
      summaries[idx] = { ...summaries[idx]!, version: nextVer };
      return nextVer;
    }),
    readReplyVersion: vi.fn(async (_conversationId: string, _versionId: string): Promise<ChatMessage> => {
      throw new Error("notFound");
    }),
    pickImages: vi.fn(async (_conversationId: string): Promise<PickImagesResult> => ({
      accepted: [],
      rejected: [],
    })),
    getMessageImageThumbnails: vi.fn(
      async (_conversationId: string, _messageId: string): Promise<string[]> => [],
    ),
    exportConversation: vi.fn(async (_conversationId: string): Promise<ExportResult> => ({
      status: "saved",
    })),
    selectModel: vi.fn(async (modelId: string, effort: string) => {
      inference = { ...inference, modelId, effort };
    }),
    stopGeneration: vi.fn(async (_epoch: string, _operationId: string) => {}),
    send: vi.fn(async (_cmd?: Command) => ({ ...DECISION, epoch: nodeEpoch })),
    refreshAll: vi.fn(async (_force: boolean) => ({ epoch: nodeEpoch, operationId: "op-q" })),
  };

  const fleetSpies = {
    getStatus: vi.fn(async (): Promise<GatewayStatusDTO> => ({
      ...gatewayStatus,
      flightRecorder: { ...gatewayStatus.flightRecorder },
    })),
    setFlightRecorderEnabled: vi.fn(
      async (enabled: boolean): Promise<GatewayStatusDTO> => {
        gatewayStatus = {
          ...gatewayStatus,
          flightRecorder: {
            ...gatewayStatus.flightRecorder,
            enabled,
            disabledReason: enabled ? "" : "user_disabled",
          },
        };
        return gatewayStatus;
      },
    ),
    shredFlightRecorder: vi.fn(async (): Promise<GatewayStatusDTO> => {
      gatewayStatus = {
        ...gatewayStatus,
        flightRecorder: {
          ...gatewayStatus.flightRecorder,
          dekGeneration: gatewayStatus.flightRecorder.dekGeneration + 1,
          persisted: 0,
        },
      };
      return gatewayStatus;
    }),
    listVirtualKeys: vi.fn(
      async (): Promise<VirtualKeyDTO[]> => [...virtualKeys],
    ),
    upsertVirtualKey: vi.fn(
      async (req: UpsertVirtualKeyRequest): Promise<UpsertVirtualKeyResult> => {
        const vk: VirtualKeyDTO = {
          virtualKeyId: req.virtualKeyId || `vk-${virtualKeys.length + 1}`,
          name: req.name,
          scope: req.scope,
          keyHint: "cpa-vk-...1234",
          primaryTier: req.primaryTier,
          spilloverPolicy: req.spilloverPolicy,
          budgetLimitMicros: req.budgetLimitMicros,
          budgetWindow: req.budgetWindow,
          flightRecorderEnabled: req.flightRecorderEnabled,
          allowedModels: [...req.allowedModels],
          enabled: req.enabled,
          createdAt: 1795800000,
          updatedAt: 1795800000,
        };
        const idx = virtualKeys.findIndex(
          (item) => item.virtualKeyId === vk.virtualKeyId,
        );
        if (idx >= 0) {
          virtualKeys[idx] = vk;
        } else {
          virtualKeys.push(vk);
        }
        return { virtualKey: vk };
      },
    ),
    listRoutingRules: vi.fn(
      async (): Promise<RoutingRuleDTO[]> => [...routingRules],
    ),
    upsertRoutingRule: vi.fn(
      async (req: UpsertRoutingRuleRequest): Promise<RoutingRuleDTO> => {
        const rule: RoutingRuleDTO = {
          ...req,
          ruleId: req.ruleId || `rule-${routingRules.length + 1}`,
          fallbackChain: [...req.fallbackChain],
          createdAt: 1795800000,
          updatedAt: 1795800000,
        };
        const idx = routingRules.findIndex((r) => r.ruleId === rule.ruleId);
        if (idx >= 0) {
          routingRules[idx] = rule;
        } else {
          routingRules.push(rule);
        }
        return rule;
      },
    ),
    deleteRoutingRule: vi.fn(async (ruleId: string): Promise<void> => {
      const idx = routingRules.findIndex((r) => r.ruleId === ruleId);
      if (idx >= 0) {
        routingRules.splice(idx, 1);
      }
    }),
    evaluateRouteDryRun: vi.fn(
      async (spec: DryRunSpec): Promise<DryRunEvaluationDTO> => ({
        allowed: true,
        normalizedQuery:
          spec.query ??
          `client=${spec.client ?? "default"} model=${spec.model ?? "*"} protocol=${spec.protocol ?? "openai"}`,
        client: spec.client ?? "default",
        effectiveScope: "all",
        requestedModel: spec.model ?? "gpt-5",
        effectiveProtocol: spec.protocol ?? "openai",
        evaluatedAt: spec.at ?? "2026-12-29T18:00:00Z",
        targetNodeId: DEFAULT_LOCAL_NODE_ID,
        targetModel: spec.model ?? "gpt-5",
        primaryTier: "tier0",
        effectiveTier: "tier0",
        spilloverPolicy: "FAIL_CLOSED",
        spilloverDecision: "not_needed",
        spilloverTriggered: false,
        candidateWaterfall: [],
      }),
    ),
    listNodes: vi.fn(async (): Promise<FleetNodeDTO[]> => [...fleetNodes]),
    listDesiredChanges: vi.fn(
      async (nodeId: string): Promise<DesiredChangeDTO[]> => [
        ...(desiredChangesByNode[nodeId] ?? []),
      ],
    ),
    promptConfirmDistribute: vi.fn(
      async (
        _req: DistributeCredentialRefRequest,
      ): Promise<ConfirmPromptResult> => ({
        cancelled: false,
        handleId: "confirm-distribute-1",
        planHash: "sha256-plan-1",
      }),
    ),
    distributeCredentialByRef: vi.fn(
      async (
        req: DistributeCredentialRefRequest,
      ): Promise<DistributeCredentialResult> => ({
        status: "runtime_verified",
        persistedVerified: true,
        runtimeVerified: true,
        readBackSummary: "verified",
        affectedAreas: ["authFiles"],
        targetNodeId: req.targetNodeId ?? DEFAULT_LOCAL_NODE_ID,
        credentialName: req.credentialName,
        cooldownReset: true,
      }),
    ),
    getLiveSnapshot: vi.fn(
      async (
        nodeId: string,
        streamKey: string,
      ): Promise<ChatLiveSnapshotDTO> => {
        const key = makeStreamPartitionKey(nodeId, streamKey);
        const found = liveSnapshots.get(key);
        if (found) {
          return found;
        }
        const parts = streamKey.split(":");
        return {
          envelope: {
            topologyEpoch,
            nodeId,
            streamKey,
            nodeEpoch,
            credentialRevision,
            seq: "1",
          },
          snapshotHighWaterSeq: "1",
          conversationId: parts[1] ?? "conv-1",
          generationId: parts[2] ?? "gen-1",
          messageId: "msg-1",
          state: "streaming",
          text: "",
          reasoning: "",
          usage: { ...EMPTY_TOKEN_COUNTS },
        };
      },
    ),
  };

  const chat: ChatBridgePort = {
    isAvailable: () => true,
    createConversation: (ws) => spies.createConversation(ws),
    listSummaries: async () => [...summaries],
    readConversation: (id) => spies.readConversation(id),
    rename: async () => "2",
    updateConversationSettings: async () => "2",
    setPinned: (scope, pinned) => spies.setPinned(scope, pinned),
    listFolders: () => spies.listFolders(),
    createFolder: (name) => spies.createFolder(name),
    renameFolder: (id, name) => spies.renameFolder(id, name),
    deleteFolder: (id) => spies.deleteFolder(id),
    moveToFolder: (scope, folderId) => spies.moveToFolder(scope, folderId),
    setWebSearch: (scope, webSearch) => spies.setWebSearch(scope, webSearch),
    selectReplyVersion: (scope, versionId) => spies.selectReplyVersion(scope, versionId),
    readReplyVersion: (convId, versionId) => spies.readReplyVersion(convId, versionId),
    pickImages: (convId) => spies.pickImages(convId),
    getMessageImageThumbnails: (convId, msgId) =>
      spies.getMessageImageThumbnails(convId, msgId),
    exportConversation: (convId) => spies.exportConversation(convId),
    delete: async () => {},
    searchConversations: (q) => spies.searchConversations(q),
    getLibrary: async () => ({
      globalRules: "",
      memoryEnabled: false,
      searchProvider: "",
      memories: [],
      skills: [],
    }),
    updateLibrary: async () => {},
    getInferenceState: async () => ({ ...inference }),
    discoverInferenceKeys: async () => ({ selected: false, options: [] }),
    selectInferenceKey: async () => {},
    refreshModels: async () => models,
    selectModel: (m, e) => spies.selectModel(m, e),
    send: (cmd) => spies.send(cmd),
    editAndResend: async () => ({ ...DECISION, epoch: nodeEpoch }),
    regenerate: async () => ({ ...DECISION, epoch: nodeEpoch }),
    continue: async () => ({ ...DECISION, epoch: nodeEpoch }),
    confirm: async () => ({ ...DECISION, epoch: nodeEpoch }),
    stopGeneration: (ep, op) => spies.stopGeneration(ep, op),
    getSnapshot: async () => snapshot,
    watch(onEvent) {
      watchOpened += 1;
      let open = true;
      queueMicrotask(() => {
        if (open) onEvent(snapshot);
      });
      return () => {
        open = false;
        watchClosed += 1;
      };
    },
  };

  const connectedSnapshot: ConnectionSnapshot = {
    ...CONNECTED,
    epoch: nodeEpoch,
    credentialRevision,
  };
  const quotaSnapshot: QuotaWorkspaceSnapshot = {
    ...QUOTA,
    epoch: nodeEpoch,
  };

  const client: WorkspaceBridgeClient = {
    connection: {
      isAvailable: () => true,
      getSnapshot: async () => connectedSnapshot,
      promptManagementKey: async () => ({ cancelled: true, handleId: "", hint: "" }),
      connect: async () => ({ epoch: nodeEpoch, operationId: "op-conn", intentId: "op-conn" }),
      cancelConnect: async () => {},
      forgetConnection: async () => {},
      restoreSaved: async () => connectedSnapshot,
      watch(onEvent) {
        queueMicrotask(() =>
          onEvent({
            version: 1,
            epoch: nodeEpoch,
            operationId: "",
            seq: "1",
            kind: "snapshot",
            payload: connectedSnapshot,
          }),
        );
        return () => {};
      },
    },
    quota: {
      isAvailable: () => true,
      getSnapshot: async () => quotaSnapshot,
      refreshAll: (force) => spies.refreshAll(force),
      refreshAccount: async () => ({ epoch: nodeEpoch, operationId: "op-q-1" }),
      cancelRefresh: async () => {},
      getAccountDetail: async () => {
        throw new Error("accountNotFound");
      },
      getDiagnostics: async () => ({ epoch: nodeEpoch, accounts: [] }),
      watch(onSnapshot) {
        queueMicrotask(() => onSnapshot(quotaSnapshot));
        return () => {};
      },
    },
    chat,
  };

  const gateway: GatewayBridgePort = {
    isAvailable: () => true,
    getStatus: () => fleetSpies.getStatus(),
    setFlightRecorderEnabled: (enabled) =>
      fleetSpies.setFlightRecorderEnabled(enabled),
    shredFlightRecorder: () => fleetSpies.shredFlightRecorder(),
    listVirtualKeys: () => fleetSpies.listVirtualKeys(),
    upsertVirtualKey: (req) => fleetSpies.upsertVirtualKey(req),
    listRoutingRules: () => fleetSpies.listRoutingRules(),
    upsertRoutingRule: (req) => fleetSpies.upsertRoutingRule(req),
    deleteRoutingRule: (ruleId) => fleetSpies.deleteRoutingRule(ruleId),
    evaluateRouteDryRun: (spec) => fleetSpies.evaluateRouteDryRun(spec),
  };

  const fleet: FleetBridgePort = {
    isAvailable: () => true,
    listNodes: () => fleetSpies.listNodes(),
    listDesiredChanges: (nId) => fleetSpies.listDesiredChanges(nId),
    promptConfirmDistribute: (req) => fleetSpies.promptConfirmDistribute(req),
    distributeCredentialByRef: (req) =>
      fleetSpies.distributeCredentialByRef(req),
  };

  const setLiveSnapshot = (
    nodeId: string,
    streamKey: string,
    snap: ChatLiveSnapshotDTO,
  ): void => {
    liveSnapshots.set(makeStreamPartitionKey(nodeId, streamKey), snap);
  };

  const makeEnvelope = (
    nodeId: string,
    streamKey: string,
    seq: string,
    overrides: Partial<StreamWatermarkEnvelope> = {},
  ): StreamWatermarkEnvelope => ({
    topologyEpoch,
    nodeId,
    streamKey,
    nodeEpoch,
    credentialRevision,
    seq,
    ...overrides,
  });

  const installMultiNodeBridges = (): (() => void) => {
    setWorkspaceBridgeClient(client);
    setGatewayBridgeClient(gateway);
    setFleetBridgeClient(fleet);
    useChatStore
      .getState()
      .configureChatLiveSnapshotFetcher((nodeId, streamKey) =>
        fleetSpies.getLiveSnapshot(nodeId, streamKey),
      );
    return () => {
      useChatStore.getState().configureChatLiveSnapshotFetcher(null);
      resetGatewayBridgeClient();
      resetFleetBridgeClient();
      resetWorkspaceBridgeClient();
    };
  };

  return {
    client,
    gateway,
    fleet,
    spies,
    fleetSpies,
    setLiveSnapshot,
    makeEnvelope,
    installMultiNodeBridges,
    chatWatchOpenCount: () => watchOpened,
    chatWatchCloseCount: () => watchClosed,
  };
}
