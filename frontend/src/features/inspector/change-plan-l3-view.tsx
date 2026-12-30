import {
  AlertTriangle,
  CheckCircle2,
  RefreshCw,
  ShieldAlert,
  WifiOff,
} from "lucide-react";
import { useEffect, useState } from "react";
import { CPAAdminService, type WriteOutcome } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import type { InspectorL3ChangePlanData } from "./inspector-types";
import { VerifiedFlashContainer } from "./status-discipline";

type ProjectedMatrixOutcome =
  | "runtime_verified"
  | "persisted_verified"
  | "persisted_drift"
  | "read_failed"
  | "persisted_unverified";

/**
 * Projects runtime & persisted verification status:
 * - `read_failed` on either side remains `read_failed` and is never misclassified as `persisted_drift`.
 * - Unconfirmed writes project to `persisted_unverified`.
 */
export function resolveChangePlanMatrixOutcome(
  data: InspectorL3ChangePlanData,
): ProjectedMatrixOutcome {
  if (
    data.runtimeEvidence === "read_failed" ||
    data.persistedEvidence === "read_failed"
  ) {
    return "read_failed";
  }
  if (
    data.status === "runtime_verified" ||
    (data.runtimeEvidence === "matched" && data.persistedEvidence === "matched")
  ) {
    return "runtime_verified";
  }
  if (
    data.status === "persisted_drift" ||
    (data.runtimeEvidence === "matched" &&
      data.persistedEvidence === "mismatched")
  ) {
    return "persisted_drift";
  }
  if (
    data.status === "persisted_verified" ||
    (data.runtimeEvidence === "unverified" &&
      data.persistedEvidence === "matched")
  ) {
    return "persisted_verified";
  }
  return "persisted_unverified";
}

function evidenceBadgeTone(
  state: string,
): "ok" | "danger" | "warn" | "neutral" {
  switch (state) {
    case "matched":
      return "ok";
    case "mismatched":
      return "danger";
    case "read_failed":
      return "warn";
    default:
      return "neutral";
  }
}

function evidenceLabel(state: string): string {
  switch (state) {
    case "matched":
      return "已确认一致";
    case "mismatched":
      return "内容不一致";
    case "read_failed":
      return "读取失败";
    default:
      return "等待确认";
  }
}

function outcomeLabel(outcome: ProjectedMatrixOutcome): string {
  switch (outcome) {
    case "runtime_verified":
      return "已生效并保存";
    case "persisted_verified":
      return "配置已保存";
    case "persisted_drift":
      return "运行态与配置文件不一致";
    case "read_failed":
      return "核验读取失败";
    case "persisted_unverified":
      return "已提交待确认";
  }
}

export interface ChangePlanL3ViewProps {
  readonly data: InspectorL3ChangePlanData;
  readonly onReconcile?: (changeId: string) => Promise<WriteOutcome>;
}

export function ChangePlanL3View({
  data: initialData,
  onReconcile,
}: ChangePlanL3ViewProps) {
  const [reconciledPlan, setReconciledPlan] =
    useState<InspectorL3ChangePlanData | null>(null);
  const [reconciling, setReconciling] = useState(false);
  const [reconcileErr, setReconcileErr] = useState<string | null>(null);

  useEffect(() => {
    setReconciledPlan(null);
    setReconcileErr(null);
  }, [initialData]);

  const activePlan = reconciledPlan ?? initialData;
  const outcome = resolveChangePlanMatrixOutcome(activePlan);

  const handleReconcile = async () => {
    setReconciling(true);
    setReconcileErr(null);
    try {
      const fn =
        onReconcile ?? CPAAdminService.reconcileRuntimeSettingChange;
      const result = await fn(activePlan.changeId);
      setReconciledPlan({
        ...activePlan,
        status: result.status,
        runtimeEvidence:
          result.runtimeEvidence ??
          (result.runtimeVerified ? "matched" : "unverified"),
        persistedEvidence:
          result.persistedEvidence ??
          (result.persistedVerified ? "matched" : "unverified"),
        readBackSummary: result.readBackSummary,
        justVerified: result.status === "runtime_verified",
      });
    } catch (err) {
      setReconcileErr(
        err instanceof Error && err.message
          ? `重新核验失败：${err.message}`
          : "重新核验失败，未改变已记录的核验状态。",
      );
    } finally {
      setReconciling(false);
    }
  };

  return (
    <div
      data-testid="inspector-level-L3"
      data-evidence-outcome={outcome}
      className="space-y-4"
    >
      {/* Verification Verdict Header */}
      <VerifiedFlashContainer
        justVerified={outcome === "runtime_verified" && Boolean(activePlan.justVerified)}
      >
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0 space-y-1">
            <div className="text-ui font-semibold text-ink">
              配置变更核验 · {activePlan.intentKind}
            </div>
            <div className="truncate text-micro text-ink-muted font-mono">
              {activePlan.changeId} · {activePlan.nodeName ?? activePlan.nodeId}
            </div>
          </div>

          {outcome === "runtime_verified" ? (
            <Badge tone="ok" data-testid="l3-outcome-badge">
              <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
              {outcomeLabel(outcome)}
            </Badge>
          ) : outcome === "persisted_drift" ? (
            <Badge tone="danger" data-testid="l3-outcome-badge">
              <ShieldAlert className="h-3 w-3" aria-hidden="true" />
              {outcomeLabel(outcome)}
            </Badge>
          ) : outcome === "read_failed" ? (
            <Badge tone="warn" data-testid="l3-outcome-badge">
              <WifiOff className="h-3 w-3" aria-hidden="true" />
              {outcomeLabel(outcome)}
            </Badge>
          ) : (
            <Badge tone="warn" data-testid="l3-outcome-badge">
              <AlertTriangle className="h-3 w-3" aria-hidden="true" />
              {outcomeLabel(outcome)}
            </Badge>
          )}
        </div>

        <p className="mt-2 text-meta leading-relaxed text-ink-secondary">
          {outcome === "runtime_verified"
            ? "服务端当前运行状态与配置文件内容均已核对一致，本次变更已生效。"
            : outcome === "read_failed"
              ? "重新读取服务端状态失败（如网络超时或服务繁忙），请在连接恢复后重新核验。"
              : outcome === "persisted_drift"
                ? "当前运行状态已更新，但配置文件读回结果不一致，可能尚未写入磁盘或被外部修改。"
                : "服务端已接收变更请求，但重新读取时暂未确认写入配置文件，请稍后刷新核验。"}
        </p>
      </VerifiedFlashContainer>

      {/* Runtime & Persisted Verification Matrix */}
      <section aria-label="运行生效与配置保存核验" className="space-y-2">
        <h4 className="text-meta font-semibold text-ink">
          变更生效核验详情
        </h4>
        <div
          data-testid="l3-evidence-matrix"
          className="grid grid-cols-2 divide-x divide-line overflow-hidden rounded-md border border-line bg-surface"
        >
          <div className="space-y-1.5 p-3">
            <div className="text-micro font-medium text-ink-muted">
              当前运行状态
            </div>
            <Badge
              tone={evidenceBadgeTone(activePlan.runtimeEvidence)}
              data-testid="l3-runtime-evidence"
            >
              {evidenceLabel(activePlan.runtimeEvidence)}
            </Badge>
          </div>
          <div className="space-y-1.5 p-3">
            <div className="text-micro font-medium text-ink-muted">
              配置文件保存状态
            </div>
            <Badge
              tone={evidenceBadgeTone(activePlan.persistedEvidence)}
              data-testid="l3-persisted-evidence"
            >
              {evidenceLabel(activePlan.persistedEvidence)}
            </Badge>
          </div>
        </div>
      </section>

      {/* Change Metadata */}
      <dl className="divide-y divide-line border-t border-b border-line text-meta">
        <div className="flex items-center justify-between gap-2 py-2">
          <dt className="text-ink-muted">变更校验摘要</dt>
          <dd className="truncate font-mono text-micro text-ink">
            {activePlan.planHash}
          </dd>
        </div>
        {activePlan.readBackSummary ? (
          <div className="flex items-center justify-between gap-2 py-2">
            <dt className="text-ink-muted">核验结果说明</dt>
            <dd className="font-mono text-micro text-ink">
              {activePlan.readBackSummary}
            </dd>
          </div>
        ) : null}
        {activePlan.affectedAreas && activePlan.affectedAreas.length > 0 ? (
          <div className="flex items-center justify-between gap-2 py-2">
            <dt className="text-ink-muted">影响范围</dt>
            <dd className="flex flex-wrap justify-end gap-1">
              {activePlan.affectedAreas.map((area) => (
                <Badge key={area} tone="outline">
                  {area}
                </Badge>
              ))}
            </dd>
          </div>
        ) : null}
      </dl>

      {reconcileErr ? (
        <div
          role="alert"
          className="rounded-sm bg-danger-bg px-3 py-2 text-meta text-danger-ink"
        >
          {reconcileErr}
        </div>
      ) : null}

      {outcome !== "runtime_verified" ? (
        <Button
          size="sm"
          variant="secondary"
          disabled={reconciling}
          data-testid="l3-reconcile-btn"
          onClick={() => void handleReconcile()}
        >
          <RefreshCw
            className={cn("h-3.5 w-3.5", reconciling && "animate-spin")}
            aria-hidden="true"
          />
          {reconciling ? "正在重新核验…" : "重新核验生效状态"}
        </Button>
      ) : null}
    </div>
  );
}
