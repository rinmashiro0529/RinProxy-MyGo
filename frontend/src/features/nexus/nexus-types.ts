import type {
  FleetNodeDTO,
  GatewayStatusDTO,
  RoutingRuleDTO,
  VirtualKeyDTO,
  WebSearchConfigDTO,
  WebSearchProviderDTO,
} from "@/bindings/system";
import type {
  InspectorL0TraceData,
  InspectorL1AccountData,
  InspectorL3ChangePlanData,
  QuietRuntimeStatus,
} from "@/features/inspector/inspector-types";

export type NexusCabinId = "traffic" | "supply" | "routing" | "nodes";
export type NexusCabinInput = NexusCabinId | "pool";

export function normalizeNexusCabinId(cabin: NexusCabinInput): NexusCabinId {
  return cabin === "pool" ? "supply" : cabin;
}

export interface NexusCabinDescriptor {
  readonly id: NexusCabinId;
  readonly title: string;
  readonly shortTitle: string;
  readonly description: string;
}

export const NEXUS_CABINS: readonly NexusCabinDescriptor[] = [
  {
    id: "supply",
    title: "额度与账号",
    shortTitle: "额度账号",
    description: "查看各平台账号剩余额度、重置时间与账号启用状态",
  },
  {
    id: "traffic",
    title: "用量与日志",
    shortTitle: "用量日志",
    description: "查看各时间段 Token 用量、预估花费、请求明细与服务日志",
  },
  {
    id: "routing",
    title: "本机代理",
    shortTitle: "本机代理",
    description: "一键接入外部开发工具、管理本机代理密钥、路由规则与 MCP 工具",
  },
  {
    id: "nodes",
    title: "服务管理",
    shortTitle: "服务管理",
    description: "管理 CPA 服务连接、模型渠道、客户端调用密钥与运行设置",
  },
] as const;

export function extractGatewayPort(listenAddr?: string | null): string | null {
  const trimmed = (listenAddr ?? "").trim();
  if (!trimmed) {
    return null;
  }
  const match = trimmed.match(/:(\d{1,5})(?:\/|$)/);
  if (!match || !match[1]) {
    return null;
  }
  return `:${match[1]}`;
}

export function formatGatewayPortLabel(listenAddr?: string | null): string {
  return extractGatewayPort(listenAddr) ?? "端口检测中";
}

export function formatGatewayAddressDisplay(
  listenAddr?: string | null,
): string {
  const trimmed = (listenAddr ?? "").trim();
  return trimmed || "端口检测中";
}

export interface ResolvedGatewayHealth {
  readonly status: QuietRuntimeStatus;
  readonly label: string;
  readonly tone: "ok" | "active" | "warn" | "danger" | "neutral";
}

export function resolveGatewayHealth(
  gatewayStatus?: GatewayStatusDTO | null,
): ResolvedGatewayHealth {
  if (!gatewayStatus) {
    return { status: "pending", label: "状态同步中", tone: "neutral" };
  }
  if (gatewayStatus.ledgerCorrupt) {
    return { status: "fatal", label: "计数异常", tone: "danger" };
  }
  if (gatewayStatus.draining) {
    return { status: "degraded", label: "正在停止…", tone: "warn" };
  }
  if (!gatewayStatus.ready) {
    return { status: "degraded", label: "未就绪（请先连接服务）", tone: "warn" };
  }
  if (gatewayStatus.inFlight > 0) {
    return {
      status: "streaming",
      label: `处理中 (${gatewayStatus.inFlight})`,
      tone: "active",
    };
  }
  return { status: "healthy", label: "运行中", tone: "ok" };
}

export type FleetCoverageState =
  | "covered"
  | "partial"
  | "noOverlap"
  | "retentionUnknown";

export interface FleetCompareNodeMetric {
  readonly nodeId: string;
  readonly nodeName: string;
  readonly windowLabel: string;
  readonly coverage: FleetCoverageState;
  readonly requestsCount: string | null;
  readonly totalTokens: string | null;
  /** Independent per-node USD cost; strictly null on `noOverlap` / `retentionUnknown`. */
  readonly costUsd: number | null;
  readonly currency?: string;
  readonly retainedSince?: string | null;
  readonly isRemote: boolean;
  readonly metadataOnly: boolean;
  readonly readOnlyLock?: boolean;
  readonly sampleTrace?: InspectorL0TraceData;
}

export interface SupplyHeatmapBucket {
  readonly bucketLabel: string;
  /** 0 = idle, 1 = low, 2 = moderate, 3 = high/hot */
  readonly intensity: 0 | 1 | 2 | 3;
  readonly requestsCount: number;
}

export interface SupplyAccountPaceView extends InspectorL1AccountData {
  readonly buckets: readonly SupplyHeatmapBucket[];
}

export interface SubscriptionCatalogItem {
  readonly id: string;
  readonly provider: string;
  readonly displayName: string;
  readonly meterChannel: "direct_official" | "plugin_adapter";
  readonly status: "connected" | "not_configured" | "cooldown";
  readonly activeAccounts: number;
  readonly cooldownUntil?: string | null;
}

export const DEFAULT_SUBSCRIPTION_CATALOG: readonly SubscriptionCatalogItem[] = [
  { id: "codex", provider: "codex", displayName: "OpenAI Codex / ChatGPT", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "claude", provider: "claude", displayName: "Anthropic Claude", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "gemini", provider: "gemini", displayName: "Google Gemini", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "grok", provider: "grok", displayName: "xAI Grok", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "kimi", provider: "kimi", displayName: "Moonshot Kimi", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "devin", provider: "devin", displayName: "Cognition Devin", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "copilot", provider: "copilot", displayName: "GitHub Copilot", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "meta", provider: "meta", displayName: "Meta AI", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "opencode-go", provider: "openai", displayName: "OpenCode Go", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "commandcode", provider: "anthropic", displayName: "CommandCode", meterChannel: "direct_official", status: "not_configured", activeAccounts: 0 },
  { id: "deepseek", provider: "deepseek", displayName: "DeepSeek", meterChannel: "plugin_adapter", status: "not_configured", activeAccounts: 0 },
  { id: "qwen", provider: "qwen", displayName: "Alibaba Qwen", meterChannel: "plugin_adapter", status: "not_configured", activeAccounts: 0 },
] as const;

export interface FleetTopologyNodeView {
  readonly node: FleetNodeDTO;
  readonly runtimeHealth: QuietRuntimeStatus | "legacy_v0";
  readonly inFlightCount?: number;
  readonly cooldownUntil?: string | null;
  readonly legacyUpgradeRequired?: boolean;
  readonly legacyVersionDetected?: string;
  readonly circuitJustOpened?: boolean;
  readonly sampleTrace?: InspectorL0TraceData;
  readonly latestChangePlan?: InspectorL3ChangePlanData;
}

export interface NexusGatewaySnapshotView {
  readonly status?: GatewayStatusDTO | null;
  readonly rules?: readonly RoutingRuleDTO[];
  readonly virtualKeys?: readonly VirtualKeyDTO[];
  readonly webSearchConfig?: WebSearchConfigDTO | null;
  readonly webSearchProviders?: readonly WebSearchProviderDTO[];
}
