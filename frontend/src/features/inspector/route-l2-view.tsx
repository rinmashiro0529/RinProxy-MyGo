import { ArrowRight, GitBranch, Layers } from "lucide-react";
import { useEffect, useState } from "react";
import type { DryRunEvaluationDTO } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useFleetStore } from "@/stores/fleet-store";
import {
  formatWaterfallOutcomeLabel,
  RouteDryRunBar,
} from "./dry-run-bar";
import type {
  InspectorL2RouteData,
  InspectorL3ChangePlanData,
  RouteDryRunEvaluator,
} from "./inspector-types";

function outcomeTone(
  outcome: string,
): "ok" | "active" | "warn" | "neutral" | "outline" {
  switch (outcome) {
    case "selected_primary":
    case "selected_passthrough":
      return "ok";
    case "standby_fallback":
      return "active";
    case "shadowed_by_higher_priority":
      return "warn";
    default:
      return "outline";
  }
}

export interface RouteL2ViewProps {
  readonly data: InspectorL2RouteData;
  readonly evaluateRouteDryRun?: RouteDryRunEvaluator;
  readonly onDrillToChangePlan?: (plan: InspectorL3ChangePlanData) => void;
}

export function RouteL2View({
  data,
  evaluateRouteDryRun,
  onDrillToChangePlan,
}: RouteL2ViewProps) {
  const [queryText, setQueryText] = useState(data.query);
  const [liveEvaluation, setLiveEvaluation] =
    useState<DryRunEvaluationDTO | null>(data.evaluation ?? null);
  const listenAddr = useFleetStore((s) => s.gatewayStatus.listenAddr);

  useEffect(() => {
    setQueryText(data.query);
    setLiveEvaluation(data.evaluation ?? null);
  }, [data.evaluation, data.matchedRuleId, data.query]);

  const activeEval = liveEvaluation;
  const portMatch = listenAddr.trim().match(/:(\d{1,5})(?:\/|$)/);
  const gatewayEdgeLabel = portMatch
    ? `本机代理 (:${portMatch[1]})`
    : "本机代理";

  return (
    <div data-testid="inspector-level-L2" className="space-y-4">
      <div className="space-y-2 border-b border-line pb-3.5">
        <div className="flex items-center justify-between gap-2">
          <h4 className="inline-flex items-center gap-1.5 text-ui font-semibold text-ink">
            <GitBranch className="h-4 w-4 text-ink-muted" aria-hidden="true" />
            {data.matchedRuleName ?? "路由规则匹配详情"}
          </h4>
          {typeof data.priority === "number" ? (
            <Badge tone="neutral">优先级 {data.priority}</Badge>
          ) : null}
        </div>
        <p className="text-micro text-ink-muted">
          与{gatewayEdgeLabel}实际转发使用完全一致的规则优先级顺序与扣费限制策略。
        </p>
      </div>

      {/* Inline Route Match Test */}
      <section aria-label="路由匹配测试" className="space-y-2">
        <h4 className="text-meta font-semibold text-ink">路由匹配测试</h4>
        <RouteDryRunBar
          compact
          value={queryText}
          onValueChange={setQueryText}
          evaluateRouteDryRun={evaluateRouteDryRun}
          onEvaluated={(res) => setLiveEvaluation(res)}
          onClearResult={() => setLiveEvaluation(null)}
        />
      </section>

      {/* Rule Evaluation Steps */}
      <section aria-label="规则匹配顺序" className="space-y-2">
        <h4 className="inline-flex items-center gap-1.5 text-meta font-semibold text-ink">
          <Layers className="h-3.5 w-3.5 text-ink-muted" aria-hidden="true" />
          规则匹配结果
        </h4>
        {activeEval && activeEval.candidateWaterfall.length > 0 ? (
          <ol
            data-testid="inspector-l2-waterfall"
            className="divide-y divide-line overflow-hidden rounded-md border border-line bg-surface"
          >
            {activeEval.candidateWaterfall.map((step) => (
              <li
                key={`${step.stepIndex}-${step.ruleId ?? step.stepKind}`}
                className={cn(
                  "flex items-center justify-between gap-2 px-3 py-2 text-meta",
                  step.selected && "bg-ok-bg/45",
                )}
              >
                <div className="min-w-0 space-y-0.5">
                  <div className="flex items-center gap-1.5">
                    <span className="text-micro text-ink-muted metric-num">
                      #{step.stepIndex + 1}
                    </span>
                    <span className="truncate font-medium text-ink">
                      {step.ruleName ||
                        (step.stepKind === "passthrough"
                          ? "默认直连转发"
                          : step.stepKind)}
                    </span>
                    {typeof step.priority === "number" ? (
                      <Badge tone="outline">P{step.priority}</Badge>
                    ) : null}
                  </div>
                  <div className="truncate text-micro text-ink-muted font-mono">
                    {step.targetNodeId || "local"}
                    {step.targetProvider ? ` / ${step.targetProvider}` : ""}
                    {step.targetModel ? ` → ${step.targetModel}` : ""}
                  </div>
                </div>
                <Badge tone={outcomeTone(step.outcome)} title={step.outcome}>
                  {formatWaterfallOutcomeLabel(step.outcome)}
                </Badge>
              </li>
            ))}
          </ol>
        ) : (
          <p className="text-meta text-ink-muted">
            执行上方匹配测试后，将按优先级顺序展示每条规则的匹配结果与跳过原因。
          </p>
        )}
      </section>

      {data.changePlanRef && onDrillToChangePlan ? (
        <div className="border-t border-line pt-3">
          <Button
            size="sm"
            variant="secondary"
            data-testid="inspector-drill-l3-btn"
            onClick={() => onDrillToChangePlan(data.changePlanRef!)}
          >
            查看变更核验状态
            <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        </div>
      ) : null}
    </div>
  );
}
