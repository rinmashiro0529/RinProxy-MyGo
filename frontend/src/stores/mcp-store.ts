import { Channel, isMyGo } from "mygo-runtime";
import { create } from "zustand";
import { UNCONNECTED_HOST_RUNTIME_LABEL } from "@/lib/bridge-client";
import { describeErrorCode } from "@/lib/formatters";
import {
  type ConfirmPromptResult,
  type GrantSubKeyLeaseRequest,
  type MCPLeaseDTO,
  type MCPPendingApprovalDTO,
  type MCPRevokeLeasesResult,
  type MCPServerDTO,
  MCPService,
  type ResolveMCPApprovalRequest,
  type SecretInputResult,
  type UpsertHTTPServerRequest,
  type UpsertStdioServerRequest,
} from "../bindings/system";

export type MCPApprovalActionKind = "allow_once" | "lease_15m" | "deny";

export interface MCPBridgePort {
  isAvailable(): boolean;
  listServers(): Promise<MCPServerDTO[]>;
  promptConfirmStdioServer(
    req: UpsertStdioServerRequest,
  ): Promise<ConfirmPromptResult>;
  upsertStdioServer(req: UpsertStdioServerRequest): Promise<MCPServerDTO>;
  upsertHTTPServer(req: UpsertHTTPServerRequest): Promise<MCPServerDTO>;
  deleteServer(serverId: string): Promise<void>;
  promptMCPSecret(secretRef: string): Promise<SecretInputResult>;
  saveMCPSecret(secretRef: string, handleId: string): Promise<void>;
  deleteMCPSecret(secretRef: string): Promise<void>;
  listPendingApprovals(): Promise<MCPPendingApprovalDTO[]>;
  resolveApproval(
    req: ResolveMCPApprovalRequest,
  ): Promise<MCPPendingApprovalDTO>;
  watchPendingApprovals(
    onApprovals: (items: MCPPendingApprovalDTO[]) => void,
    onDone?: (error?: unknown) => void,
  ): () => void;
  listActiveLeases(): Promise<MCPLeaseDTO[]>;
  revokeAllLeases(): Promise<MCPRevokeLeasesResult>;
  promptAndGrantSubKeyLease(req: GrantSubKeyLeaseRequest): Promise<MCPLeaseDTO>;
}

const HOST_UNAVAILABLE_ERROR = "host_runtime_unavailable";

export const hostMCPAdapter: MCPBridgePort = {
  isAvailable: () => isMyGo(),
  listServers: () =>
    isMyGo()
      ? MCPService.listServers()
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  promptConfirmStdioServer: (req) =>
    isMyGo()
      ? MCPService.promptConfirmStdioServer(req)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  upsertStdioServer: (req) =>
    isMyGo()
      ? MCPService.upsertStdioServer(req)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  upsertHTTPServer: (req) =>
    isMyGo()
      ? MCPService.upsertHTTPServer(req)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  deleteServer: (serverId) =>
    isMyGo()
      ? MCPService.deleteServer(serverId)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  promptMCPSecret: (secretRef) =>
    isMyGo()
      ? MCPService.promptMCPSecret(secretRef)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  saveMCPSecret: (secretRef, handleId) =>
    isMyGo()
      ? MCPService.saveMCPSecret(secretRef, handleId)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  deleteMCPSecret: (secretRef) =>
    isMyGo()
      ? MCPService.deleteMCPSecret(secretRef)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  listPendingApprovals: () =>
    isMyGo()
      ? MCPService.listPendingApprovals()
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  resolveApproval: (req) =>
    isMyGo()
      ? MCPService.resolveApproval(req)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  watchPendingApprovals(onApprovals, onDone) {
    if (!isMyGo()) {
      return () => {};
    }
    let closed = false;
    const ch = new Channel<MCPPendingApprovalDTO[]>((items) => {
      if (!closed) {
        onApprovals(Array.isArray(items) ? items : []);
      }
    });
    void MCPService.watchPendingApprovals(ch).then(
      () => {
        if (!closed) {
          onDone?.();
        }
      },
      (err) => {
        if (!closed) {
          onDone?.(err);
        }
      },
    );
    return () => {
      closed = true;
      ch.close();
    };
  },
  listActiveLeases: () =>
    isMyGo()
      ? MCPService.listActiveLeases()
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  revokeAllLeases: () =>
    isMyGo()
      ? MCPService.revokeAllLeases()
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
  promptAndGrantSubKeyLease: (req) =>
    isMyGo()
      ? MCPService.promptAndGrantSubKeyLease(req)
      : Promise.reject(new Error(HOST_UNAVAILABLE_ERROR)),
};

let activeMCPBridgeOverride: MCPBridgePort | null = null;

export function getMCPBridgeClient(): MCPBridgePort {
  return activeMCPBridgeOverride ?? hostMCPAdapter;
}

export function setMCPBridgeClient(port: MCPBridgePort): void {
  activeMCPBridgeOverride = port;
}

export function resetMCPBridgeClient(): void {
  activeMCPBridgeOverride = null;
}

const MCP_ERROR_LABELS: Readonly<Record<string, string>> = {
  [HOST_UNAVAILABLE_ERROR]: UNCONNECTED_HOST_RUNTIME_LABEL,
  mcp_unavailable: "本地 MCP 工具服务当前不可用",
  mcp_subkey_not_found: "所选本机代理密钥不存在或已停用",
  mcp_no_write_tools_available: "当前没有可授权的写操作工具",
  mcp_grant_cancelled: "已取消授予临时写权限",
  mcp_approval_expired: "操作确认已超时，请重新发起",
  mcp_approval_denied: "已拒绝该工具的写入请求",
  mcp_approval_canceled: "确认请求已随对话取消",
  mcp_approval_not_found: "未找到对应的待确认请求",
  "public web destination denied":
    "安全策略限制：远程工具服务仅支持本机或内网地址，已拦截公网地址",
};

export function describeMCPError(err: unknown): string {
  const raw =
    typeof err === "string"
      ? err.trim()
      : err instanceof Error
        ? err.message.trim()
        : "";
  if (!raw) {
    return "MCP 操作未完成，请稍后重试";
  }
  const direct = MCP_ERROR_LABELS[raw];
  if (direct) {
    return direct;
  }
  const lower = raw.toLowerCase();
  if (lower.includes("public web destination denied")) {
    return MCP_ERROR_LABELS["public web destination denied"];
  }
  if (lower.includes("connection refused")) {
    return "无法连接到该工具服务，请检查服务是否已启动";
  }
  if (lower.includes("timeout") || lower.includes("deadline exceeded")) {
    return "工具服务连接超时，请稍后重试";
  }
  return describeErrorCode(raw);
}

function mergeServer(
  list: readonly MCPServerDTO[],
  saved: MCPServerDTO,
): MCPServerDTO[] {
  const exists = list.some((item) => item.serverId === saved.serverId);
  if (exists) {
    return list.map((item) => (item.serverId === saved.serverId ? saved : item));
  }
  return [...list, saved];
}

function mergeLease(
  list: readonly MCPLeaseDTO[],
  granted: MCPLeaseDTO,
): MCPLeaseDTO[] {
  const exists = list.some((item) => item.leaseId === granted.leaseId);
  if (exists) {
    return list.map((item) =>
      item.leaseId === granted.leaseId ? granted : item,
    );
  }
  return [...list, granted];
}

export interface MCPStoreState {
  hostAvailable: boolean;
  initialized: boolean;
  servers: readonly MCPServerDTO[];
  pendingApprovals: readonly MCPPendingApprovalDTO[];
  activeLeases: readonly MCPLeaseDTO[];
  loading: boolean;
  mutating: boolean;
  resolvingApprovalId: string | null;
  error: string | null;

  refreshMCPState: () => Promise<boolean>;
  startApprovalWatch: () => () => void;
  resolveApproval: (
    approvalId: string,
    action: MCPApprovalActionKind,
    conversationId?: string,
    canonicalArgsHash?: string,
  ) => Promise<MCPPendingApprovalDTO | null>;
  revokeAllLeases: () => Promise<MCPRevokeLeasesResult | null>;
  grantSubKeyLease: (
    req: GrantSubKeyLeaseRequest,
  ) => Promise<MCPLeaseDTO | null>;
  upsertHTTPServer: (
    req: UpsertHTTPServerRequest,
  ) => Promise<MCPServerDTO | null>;
  confirmAndUpsertStdioServer: (
    req: Omit<UpsertStdioServerRequest, "confirmHandleId">,
  ) => Promise<MCPServerDTO | null>;
  deleteServer: (serverId: string) => Promise<boolean>;
  promptAndSaveSecret: (secretRef: string) => Promise<boolean>;
  deleteSecret: (secretRef: string) => Promise<boolean>;
  clearError: () => void;
  resetMCPStoreForTest: () => void;
}

let activeApprovalWatchSessionId = 0;
let activeApprovalSubscriberCount = 0;
let activeApprovalStopWatch: (() => void) | null = null;
let approvalListGeneration = 0;

export const useMCPStore = create<MCPStoreState>((set) => ({
  hostAvailable: false,
  initialized: false,
  servers: [],
  pendingApprovals: [],
  activeLeases: [],
  loading: false,
  mutating: false,
  resolvingApprovalId: null,
  error: null,

  refreshMCPState: async () => {
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        initialized: true,
        loading: false,
      });
      return false;
    }

    set({
      hostAvailable: true,
      loading: true,
      error: null,
    });

    const capturedApprovalGen = approvalListGeneration;
    const [serversRes, approvalsRes, leasesRes] = await Promise.allSettled([
      port.listServers(),
      port.listPendingApprovals(),
      port.listActiveLeases(),
    ]);

    const firstRejected =
      serversRes.status === "rejected"
        ? serversRes.reason
        : approvalsRes.status === "rejected"
          ? approvalsRes.reason
          : leasesRes.status === "rejected"
            ? leasesRes.reason
            : null;

    set((s) => ({
      initialized: true,
      loading: false,
      servers:
        serversRes.status === "fulfilled" && Array.isArray(serversRes.value)
          ? serversRes.value
          : s.servers,
      pendingApprovals:
        approvalsRes.status === "fulfilled" &&
        Array.isArray(approvalsRes.value) &&
        approvalListGeneration === capturedApprovalGen
          ? approvalsRes.value
          : s.pendingApprovals,
      activeLeases:
        leasesRes.status === "fulfilled" && Array.isArray(leasesRes.value)
          ? leasesRes.value
          : s.activeLeases,
      error: firstRejected ? describeMCPError(firstRejected) : null,
    }));

    return firstRejected === null;
  },

  startApprovalWatch: () => {
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({ hostAvailable: false });
      return () => {};
    }

    activeApprovalSubscriberCount += 1;
    let released = false;

    if (
      activeApprovalSubscriberCount === 1 ||
      activeApprovalStopWatch === null
    ) {
      const sessionId = ++activeApprovalWatchSessionId;
      const isCurrentSession = () =>
        sessionId === activeApprovalWatchSessionId;

      set({ hostAvailable: true });
      const initialApprovalGen = approvalListGeneration;

      const stopWatch = port.watchPendingApprovals(
        (items) => {
          if (!isCurrentSession()) {
            return;
          }
          approvalListGeneration += 1;
          set({ pendingApprovals: Array.isArray(items) ? items : [] });
        },
        () => {
          if (!isCurrentSession()) {
            return;
          }
          const doneGen = approvalListGeneration;
          void port
            .listPendingApprovals()
            .then((items) => {
              if (!isCurrentSession() || approvalListGeneration !== doneGen) {
                return;
              }
              set({ pendingApprovals: Array.isArray(items) ? items : [] });
            })
            .catch(() => {});
        },
      );
      activeApprovalStopWatch = stopWatch;

      void port
        .listPendingApprovals()
        .then((items) => {
          if (
            !isCurrentSession() ||
            approvalListGeneration !== initialApprovalGen
          ) {
            return;
          }
          set({ pendingApprovals: Array.isArray(items) ? items : [] });
        })
        .catch(() => {});
    }

    return () => {
      if (released) {
        return;
      }
      released = true;
      activeApprovalSubscriberCount = Math.max(
        0,
        activeApprovalSubscriberCount - 1,
      );
      if (activeApprovalSubscriberCount === 0) {
        activeApprovalWatchSessionId += 1;
        const stop = activeApprovalStopWatch;
        activeApprovalStopWatch = null;
        stop?.();
      }
    };
  },

  resolveApproval: async (
    approvalId,
    action,
    conversationId,
    canonicalArgsHash,
  ) => {
    const trimmedId = approvalId.trim();
    if (!trimmedId) {
      return null;
    }
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return null;
    }

    const req: ResolveMCPApprovalRequest = {
      approvalId: trimmedId,
      action,
      ...(conversationId ? { conversationId } : {}),
      ...(canonicalArgsHash ? { canonicalArgsHash } : {}),
    };

    set({ resolvingApprovalId: trimmedId, error: null });
    try {
      const resolved = await port.resolveApproval(req);
      approvalListGeneration += 1;
      set((s) => ({
        resolvingApprovalId:
          s.resolvingApprovalId === trimmedId ? null : s.resolvingApprovalId,
        pendingApprovals: s.pendingApprovals.filter(
          (item) => item.approvalId !== trimmedId,
        ),
      }));

      if (action === "lease_15m") {
        void port
          .listActiveLeases()
          .then((leases) => {
            if (Array.isArray(leases)) {
              set({ activeLeases: leases });
            }
          })
          .catch(() => {});
      }

      return resolved;
    } catch (err) {
      set((s) => ({
        resolvingApprovalId:
          s.resolvingApprovalId === trimmedId ? null : s.resolvingApprovalId,
        error: describeMCPError(err),
      }));
      return null;
    }
  },

  revokeAllLeases: async () => {
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return null;
    }

    set({ mutating: true, error: null });
    try {
      const result = await port.revokeAllLeases();
      set({
        activeLeases: [],
        mutating: false,
      });
      return result;
    } catch (err) {
      set({
        mutating: false,
        error: describeMCPError(err),
      });
      return null;
    }
  },

  grantSubKeyLease: async (req) => {
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return null;
    }

    set({ mutating: true, error: null });
    try {
      const granted = await port.promptAndGrantSubKeyLease(req);
      set((s) => ({
        activeLeases: mergeLease(s.activeLeases, granted),
        mutating: false,
      }));
      return granted;
    } catch (err) {
      set({
        mutating: false,
        error: describeMCPError(err),
      });
      return null;
    }
  },

  upsertHTTPServer: async (req) => {
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return null;
    }

    set({ mutating: true, error: null });
    try {
      const saved = await port.upsertHTTPServer(req);
      set((s) => ({
        servers: mergeServer(s.servers, saved),
        mutating: false,
      }));
      return saved;
    } catch (err) {
      set({
        mutating: false,
        error: describeMCPError(err),
      });
      return null;
    }
  },

  confirmAndUpsertStdioServer: async (req) => {
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return null;
    }

    set({ mutating: true, error: null });
    try {
      const confirmResult = await port.promptConfirmStdioServer({ ...req });
      if (confirmResult.cancelled || !confirmResult.handleId) {
        set({ mutating: false });
        return null;
      }
      const saved = await port.upsertStdioServer({
        ...req,
        confirmHandleId: confirmResult.handleId,
      });
      set((s) => ({
        servers: mergeServer(s.servers, saved),
        mutating: false,
      }));
      return saved;
    } catch (err) {
      set({
        mutating: false,
        error: describeMCPError(err),
      });
      return null;
    }
  },

  deleteServer: async (serverId) => {
    const trimmedId = serverId.trim();
    if (!trimmedId) {
      return false;
    }
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return false;
    }

    set({ mutating: true, error: null });
    try {
      await port.deleteServer(trimmedId);
      set((s) => ({
        servers: s.servers.filter((item) => item.serverId !== trimmedId),
        mutating: false,
      }));
      return true;
    } catch (err) {
      set({
        mutating: false,
        error: describeMCPError(err),
      });
      return false;
    }
  },

  promptAndSaveSecret: async (secretRef) => {
    const trimmedRef = secretRef.trim();
    if (!trimmedRef) {
      return false;
    }
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return false;
    }

    set({ mutating: true, error: null });
    try {
      const prompted = await port.promptMCPSecret(trimmedRef);
      if (prompted.cancelled || !prompted.handleId) {
        set({ mutating: false });
        return false;
      }
      await port.saveMCPSecret(trimmedRef, prompted.handleId);
      set({ mutating: false });
      return true;
    } catch (err) {
      set({
        mutating: false,
        error: describeMCPError(err),
      });
      return false;
    }
  },

  deleteSecret: async (secretRef) => {
    const trimmedRef = secretRef.trim();
    if (!trimmedRef) {
      return false;
    }
    const port = getMCPBridgeClient();
    if (!port.isAvailable()) {
      set({
        hostAvailable: false,
        error: UNCONNECTED_HOST_RUNTIME_LABEL,
      });
      return false;
    }

    set({ mutating: true, error: null });
    try {
      await port.deleteMCPSecret(trimmedRef);
      set({ mutating: false });
      return true;
    } catch (err) {
      set({
        mutating: false,
        error: describeMCPError(err),
      });
      return false;
    }
  },

  clearError: () => {
    set({ error: null });
  },

  resetMCPStoreForTest: () => {
    activeApprovalWatchSessionId += 1;
    activeApprovalSubscriberCount = 0;
    approvalListGeneration = 0;
    const stop = activeApprovalStopWatch;
    activeApprovalStopWatch = null;
    stop?.();

    set({
      hostAvailable: false,
      initialized: false,
      servers: [],
      pendingApprovals: [],
      activeLeases: [],
      loading: false,
      mutating: false,
      resolvingApprovalId: null,
      error: null,
    });
  },
}));
