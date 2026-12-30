import { ArrowRight, KeyRound, Lock, Send } from "lucide-react";
import { useEffect, useState } from "react";
import {
  type DistributeCredentialRefRequest,
  type DistributeCredentialResult,
  FleetService,
} from "@/bindings/system";
import { ProviderIcon } from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { formatResetTime } from "@/lib/formatters";
import type {
  InspectorL1AccountData,
  InspectorL2RouteData,
  InspectorL3ChangePlanData,
} from "./inspector-types";
import { PaceCursorBar, QuietStatusIndicator } from "./status-discipline";

function formatSyncStatusLabel(status: string): string {
  switch (status) {
    case "runtime_verified":
      return "已生效";
    case "persisted_verified":
      return "已保存";
    default:
      return "已提交";
  }
}

export interface AccountL1ViewProps {
  readonly data: InspectorL1AccountData;
  readonly onDistributeCredential?: (
    req: DistributeCredentialRefRequest,
  ) => Promise<DistributeCredentialResult>;
  readonly onDrillToRoute?: (route: InspectorL2RouteData) => void;
  readonly onDrillToChangePlan?: (plan: InspectorL3ChangePlanData) => void;
}

export function AccountL1View({
  data,
  onDistributeCredential,
  onDrillToRoute,
  onDrillToChangePlan,
}: AccountL1ViewProps) {
  const [selectedTargetNodeId, setSelectedTargetNodeId] = useState(
    data.targetNodes?.[0]?.nodeId ?? "",
  );
  const [distributing, setDistributing] = useState(false);
  const [distributeFeedback, setDistributeFeedback] = useState<string | null>(
    null,
  );
  const [lastDistributePlan, setLastDistributePlan] =
    useState<InspectorL3ChangePlanData | null>(null);

  useEffect(() => {
    setSelectedTargetNodeId(data.targetNodes?.[0]?.nodeId ?? "");
    setDistributeFeedback(null);
    setLastDistributePlan(null);
  }, [data.accountId, data.targetNodes]);

  const selectedTarget = data.targetNodes?.find(
    (node) => node.nodeId === selectedTargetNodeId,
  );

  const canDistribute =
    Boolean(selectedTarget) &&
    !selectedTarget?.readOnlyLock &&
    Boolean(data.sourceNamespace && data.sourceRef && data.credentialName);

  const handleSyncCredential = async () => {
    if (!canDistribute || !selectedTarget) {
      return;
    }
    setDistributing(true);
    setDistributeFeedback(null);
    try {
      const baseReq: DistributeCredentialRefRequest = {
        targetNodeId: selectedTarget.nodeId,
        sourceNamespace: data.sourceNamespace ?? "sub_auth",
        sourceRef: data.sourceRef ?? data.accountId,
        credentialName: data.credentialName ?? data.displayName,
        provider: data.provider,
        authIndex: data.authIndex,
      };

      let result: DistributeCredentialResult;
      if (onDistributeCredential) {
        result = await onDistributeCredential(baseReq);
      } else {
        const confirm = await FleetService.promptConfirmDistribute(baseReq);
        if (confirm.cancelled) {
          setDistributeFeedback("已取消账号凭据同步确认。");
          return;
        }
        result = await FleetService.distributeCredentialByRef({
          ...baseReq,
          confirmHandleId: confirm.handleId,
        });
      }

      const nextPlan: InspectorL3ChangePlanData = {
        changeId: result.changeId ?? `dist-${data.accountId}`,
        nodeId: result.targetNodeId || selectedTarget.nodeId,
        nodeName: selectedTarget.name,
        intentKind: "distribute_credential_by_ref",
        planHash: result.planHash ?? "verified-ref",
        status: result.status,
        runtimeEvidence:
          result.runtimeEvidence ??
          (result.runtimeVerified ? "matched" : "unverified"),
        persistedEvidence:
          result.persistedEvidence ??
          (result.persistedVerified ? "matched" : "unverified"),
        readBackSummary: result.readBackSummary,
        affectedAreas: result.affectedAreas,
        justVerified: result.status === "runtime_verified",
      };
      setLastDistributePlan(nextPlan);
      setDistributeFeedback(
        `已完成凭据同步至 ${selectedTarget.name}（${formatSyncStatusLabel(result.status)}）`,
      );
    } catch (err) {
      setDistributeFeedback(
        err instanceof Error && err.message
          ? `凭据同步失败：${err.message}`
          : "凭据同步失败，请检查目标服务只读保护状态与管理密钥。",
      );
    } finally {
      setDistributing(false);
    }
  };

  return (
    <div data-testid="inspector-level-L1" className="space-y-4">
      {/* Account Identity & Status */}
      <div className="space-y-2.5 border-b border-line pb-3.5">
        <div className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <ProviderIcon provider={data.provider} size="md" />
            <div className="min-w-0">
              <div className="truncate text-ui font-semibold text-ink">
                {data.displayName}
              </div>
              <div className="truncate text-micro text-ink-muted">
                {data.nodeId}
                {data.plan ? ` · ${data.plan}` : ""}
              </div>
            </div>
          </div>
          <QuietStatusIndicator
            status={data.status}
            cooldownUntil={data.cooldownUntil}
          />
        </div>

        <PaceCursorBar
          usedFraction={data.usedFraction}
          elapsedFraction={data.elapsedFraction}
          paceDeltaFraction={data.paceDeltaFraction}
        />

        {data.resetAt ? (
          <div className="text-micro text-ink-muted metric-num">
            额度重置：{formatResetTime(data.resetAt)}
          </div>
        ) : null}
      </div>

      {/* Encrypted Credential Sync */}
      <section
        aria-label="同步账号凭据至目标服务"
        className="space-y-2.5 border-b border-line pb-3.5"
      >
        <div className="flex items-center justify-between gap-2">
          <h4 className="inline-flex items-center gap-1.5 text-meta font-semibold text-ink">
            <KeyRound className="h-3.5 w-3.5 text-ink-muted" aria-hidden="true" />
            同步凭据至其他服务
          </h4>
          <Badge tone="outline">本机加密直传</Badge>
        </div>

        <p className="text-micro text-ink-secondary leading-relaxed">
          账号密钥全程保存在系统凭据库中（标识：{data.sourceNamespace ?? "sub_auth"}/
          {data.sourceRef ?? data.accountId}），确认后将由后台直接加密同步至所选服务。
        </p>

        {data.targetNodes && data.targetNodes.length > 0 ? (
          <div className="space-y-2">
            <div className="flex flex-wrap gap-1.5">
              {data.targetNodes.map((node) => {
                const selected = node.nodeId === selectedTargetNodeId;
                return (
                  <button
                    key={node.nodeId}
                    type="button"
                    aria-pressed={selected}
                    onClick={() => setSelectedTargetNodeId(node.nodeId)}
                    className={
                      selected
                        ? "inline-flex items-center gap-1 rounded-xs border border-line-strong bg-raised px-2 py-1 text-micro font-medium text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                        : "inline-flex items-center gap-1 rounded-xs border border-line bg-surface px-2 py-1 text-micro text-ink-secondary hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                    }
                  >
                    {node.readOnlyLock ? (
                      <Lock className="h-3 w-3 text-warn-ink" aria-hidden="true" />
                    ) : null}
                    {node.name}
                  </button>
                );
              })}
            </div>

            {selectedTarget?.readOnlyLock ? (
              <p className="text-micro text-warn-ink">
                目标服务 {selectedTarget.name} 当前开启了只读保护，请先解锁编辑后再同步。
              </p>
            ) : null}

            <div className="flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                variant="primary"
                disabled={!canDistribute || distributing}
                data-testid="inspector-l1-distribute-btn"
                onClick={() => void handleSyncCredential()}
              >
                <Send className="h-3.5 w-3.5" aria-hidden="true" />
                {distributing ? "正在同步…" : "同步凭据至该服务"}
              </Button>

              {lastDistributePlan && onDrillToChangePlan ? (
                <Button
                  size="sm"
                  variant="outline"
                  data-testid="inspector-l1-open-dist-plan-btn"
                  onClick={() => onDrillToChangePlan(lastDistributePlan)}
                >
                  查看本次变更核验状态
                  <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
                </Button>
              ) : null}
            </div>
          </div>
        ) : (
          <p className="text-micro text-ink-muted">
            当前暂无可同步的其他目标服务。
          </p>
        )}

        {distributeFeedback ? (
          <div
            role="status"
            data-testid="inspector-l1-distribute-feedback"
            className="rounded-sm bg-subtle px-2.5 py-1.5 text-micro text-ink-secondary"
          >
            {distributeFeedback}
          </div>
        ) : null}
      </section>

      {/* Related Detail Navigation */}
      {data.routeRef || data.changePlanRef ? (
        <div className="flex flex-wrap items-center gap-2">
          {data.routeRef && onDrillToRoute ? (
            <Button
              size="sm"
              variant="secondary"
              data-testid="inspector-drill-l2-btn"
              onClick={() => onDrillToRoute(data.routeRef!)}
            >
              查看匹配路由规则
              <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          ) : null}
          {data.changePlanRef && onDrillToChangePlan ? (
            <Button
              size="sm"
              variant="outline"
              data-testid="inspector-drill-l3-btn"
              onClick={() => onDrillToChangePlan(data.changePlanRef!)}
            >
              查看变更核验状态
              <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
