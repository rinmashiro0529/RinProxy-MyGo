import type { ReactNode } from "react";
import type {
  DryRunEvaluationDTO,
  DryRunSpec,
  RoutingRuleDTO,
} from "@/bindings/system";

export type InspectorMode = "stack" | "artifact";
export type InspectorLevel = "L0" | "L1" | "L2" | "L3";
export type InspectorEntityKind =
  | "quota-account"
  | "admin-account"
  | "admin-provider"
  | "admin-plugin";
export type InspectorTransitionMode = "push" | "pop" | "instant";

export type QuietRuntimeStatus =
  | "healthy"
  | "streaming"
  | "cooldown"
  | "degraded"
  | "pending"
  | "circuit_open"
  | "fatal";

export interface TraceGanttSpan {
  readonly id: string;
  readonly label: string;
  readonly kind: "gateway" | "auth" | "ttft" | "generation" | "tool";
  readonly startMs: number;
  readonly durationMs: number;
}

export interface TraceTokenBreakdown {
  readonly coldInput: number;
  readonly cacheRead: number;
  readonly cacheWrite: number;
  readonly output: number;
  readonly reasoning?: number;
}

export interface LocalFlightPayloadSummary {
  readonly requestPreview: string;
  readonly responsePreview: string;
  readonly redactedCount: number;
  readonly recordedAt: string;
  readonly truncated?: boolean;
}

export interface InspectorL3ChangePlanData {
  readonly changeId: string;
  readonly nodeId: string;
  readonly nodeName?: string;
  readonly intentKind: string;
  readonly planHash: string;
  readonly status:
    | "runtime_verified"
    | "persisted_verified"
    | "persisted_unverified"
    | "persisted_drift"
    | (string & {});
  readonly runtimeEvidence:
    | "matched"
    | "mismatched"
    | "unverified"
    | "read_failed"
    | (string & {});
  readonly persistedEvidence:
    | "matched"
    | "mismatched"
    | "unverified"
    | "read_failed"
    | (string & {});
  readonly readBackSummary?: string;
  readonly affectedAreas?: readonly string[];
  readonly errorCode?: string;
  readonly updatedAt?: number;
  readonly justVerified?: boolean;
}

export interface InspectorL2RouteData {
  readonly query: string;
  readonly matchedRuleId?: string;
  readonly matchedRuleName?: string;
  readonly priority?: number;
  readonly evaluation?: DryRunEvaluationDTO | null;
  readonly rules?: readonly RoutingRuleDTO[];
  readonly changePlanRef?: InspectorL3ChangePlanData;
}

export interface InspectorL1TargetNode {
  readonly nodeId: string;
  readonly name: string;
  readonly readOnlyLock: boolean;
}

export interface InspectorL1AccountData {
  readonly accountId: string;
  readonly displayName: string;
  readonly provider: string;
  readonly nodeId: string;
  readonly plan?: string;
  readonly status: QuietRuntimeStatus;
  readonly usedFraction: number | null;
  readonly elapsedFraction: number | null;
  readonly paceDeltaFraction: number | null;
  readonly resetAt?: string | null;
  readonly cooldownUntil?: string | null;
  readonly authIndex?: string;
  readonly sourceNamespace?: string;
  readonly sourceRef?: string;
  readonly credentialName?: string;
  readonly targetNodes?: readonly InspectorL1TargetNode[];
  readonly routeRef?: InspectorL2RouteData;
  readonly changePlanRef?: InspectorL3ChangePlanData;
}

export interface InspectorL0TraceData {
  readonly traceId: string;
  readonly nodeId: string;
  readonly nodeName: string;
  readonly isRemote: boolean;
  readonly metadataOnly: boolean;
  readonly model: string;
  readonly provider?: string;
  readonly protocol?: string;
  readonly status: number;
  readonly ttftMs: number | null;
  readonly totalDurationMs: number | null;
  readonly spans: readonly TraceGanttSpan[];
  readonly tokens: TraceTokenBreakdown;
  readonly costUsd?: number | null;
  readonly flightRecorderEligible?: boolean;
  readonly unavailableReason?: string;
  readonly localPayloadSummary?: LocalFlightPayloadSummary | null;
  readonly accountRef?: InspectorL1AccountData;
  readonly routeRef?: InspectorL2RouteData;
}

export type InspectorStackEntry =
  | {
      readonly level: "L0";
      readonly id: string;
      readonly title: string;
      readonly data: InspectorL0TraceData;
    }
  | {
      readonly level: "L1";
      readonly id: string;
      readonly title: string;
      readonly data: InspectorL1AccountData;
    }
  | {
      readonly level: "L2";
      readonly id: string;
      readonly title: string;
      readonly data: InspectorL2RouteData;
    }
  | {
      readonly level: "L3";
      readonly id: string;
      readonly title: string;
      readonly data: InspectorL3ChangePlanData;
    }
  | {
      readonly level: "entity";
      readonly entityKind: InspectorEntityKind;
      readonly id: string;
      readonly title: string;
      readonly subtitle?: string;
    };

export type InspectorEntityRenderer = (id: string) => ReactNode;

export type TracePayloadLoader = (
  traceId: string,
  nodeId: string,
) => Promise<LocalFlightPayloadSummary | null>;

export type RouteDryRunEvaluator = (
  spec: DryRunSpec,
) => Promise<DryRunEvaluationDTO>;

export const INSPECTOR_LEVEL_LABELS: Readonly<Record<InspectorLevel, string>> = {
  L0: "请求详情",
  L1: "账号详情",
  L2: "路由规则",
  L3: "变更状态",
};
