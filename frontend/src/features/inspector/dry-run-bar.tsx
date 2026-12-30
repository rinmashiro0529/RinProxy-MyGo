import { AlertTriangle, Play, ShieldCheck, Sparkles } from "lucide-react";
import { type FormEvent, useEffect, useMemo, useRef, useState } from "react";
import {
  type DryRunEvaluationDTO,
  type DryRunSpec,
  GatewayService,
  type VirtualKeyDTO,
} from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  type DryRunParseFailure,
  type DryRunWireProtocol,
  formatDryRunFailureSummary,
  normalizeDryRunProtocol,
  parseDryRunQuery,
} from "@/lib/dry-run-grammar";
import { cn } from "@/lib/utils";
import { useFleetStore } from "@/stores/fleet-store";
import type { RouteDryRunEvaluator } from "./inspector-types";

export function formatBillingTierLabel(tier: string | null | undefined): string {
  switch (tier) {
    case "tier0_subscription":
      return "订阅额度";
    case "tier1_metered":
      return "按量计费";
    default:
      return tier?.trim() || "默认计费方式";
  }
}

export function formatSpilloverPolicyLabel(
  policy: string | null | undefined,
): string {
  switch (policy) {
    case "fail_closed":
      return "禁止溢出";
    case "allow":
      return "允许溢出";
    default:
      return policy?.trim() || "默认策略";
  }
}

export function formatSpilloverDecisionLabel(
  decision: string | null | undefined,
): string {
  switch (decision) {
    case "primary_tier0_admitted":
      return "使用订阅额度放行";
    case "primary_tier0_admitted_fail_closed":
      return "使用订阅额度放行（用尽即停）";
    case "primary_tier0_admitted_spillover_allow":
      return "使用订阅额度放行（用尽后允许转按量）";
    case "primary_tier1_admitted":
      return "使用按量计费放行";
    case "spilled_over_to_tier1":
      return "订阅额度已用尽，已转为按量计费";
    case "blocked_fail_closed":
      return "订阅额度已用尽，按规则停止请求";
    case "blocked_tier1_budget_exceeded":
      return "按量费用已达上限";
    case "blocked_auth":
      return "代理密钥未授权或已停用";
    case "blocked_model_acl":
      return "模型不在该密钥允许列表中";
    case "blocked_target_node":
      return "目标服务已停用";
    case "blocked_ledger_unavailable":
      return "用量计数异常，已暂停放行";
    default:
      return decision?.trim() || "未知匹配结果";
  }
}

export function formatBlockedReasonLabel(
  reason: string | null | undefined,
): string {
  switch (reason) {
    case "virtual_key_not_found":
      return "代理密钥不存在";
    case "virtual_key_disabled":
      return "代理密钥已停用";
    case "model_not_allowed":
      return "模型不在允许列表中";
    case "target_node_disabled":
      return "目标服务已停用";
    case "ledger_unavailable":
      return "用量计数暂不可用";
    case "budget_exceeded":
      return "超出按量费用限额";
    case "tier_spillover_fail_closed":
      return "订阅额度用尽即停";
    default:
      return reason?.trim() || "已被规则拦截";
  }
}

export function formatWaterfallOutcomeLabel(
  outcome: string | null | undefined,
): string {
  switch (outcome) {
    case "selected_primary":
      return "命中此规则";
    case "selected_passthrough":
      return "默认直连转发";
    case "standby_fallback":
      return "备用回退渠道";
    case "shadowed_by_higher_priority":
      return "已被更高优先级规则命中";
    case "skipped_disabled":
      return "规则已停用";
    case "skipped_scope":
      return "适用范围不匹配";
    case "skipped_protocol":
      return "接口协议不匹配";
    case "skipped_model":
      return "模型名称不匹配";
    default:
      return outcome?.trim() || "未匹配";
  }
}

const BUILTIN_CLIENT_OPTION = "__builtin_chat__";

const PROTOCOL_OPTIONS: ReadonlyArray<{
  readonly value: DryRunWireProtocol;
  readonly label: string;
}> = [
  { value: "openai_chat", label: "OpenAI Chat" },
  { value: "openai_responses", label: "OpenAI Responses" },
  { value: "anthropic", label: "Anthropic Messages" },
  { value: "gemini", label: "Google Gemini" },
];

const MODEL_SUGGESTIONS: ReadonlyArray<{
  readonly id: string;
  readonly label: string;
  readonly model: string;
  readonly protocol: DryRunWireProtocol;
}> = [
  {
    id: "claude",
    label: "claude-sonnet-4-5",
    model: "claude-sonnet-4-5",
    protocol: "anthropic",
  },
  {
    id: "gpt5",
    label: "gpt-5",
    model: "gpt-5",
    protocol: "openai_responses",
  },
  {
    id: "gpt41",
    label: "gpt-4.1",
    model: "gpt-4.1",
    protocol: "openai_chat",
  },
  {
    id: "gemini",
    label: "gemini-2.5-pro",
    model: "gemini-2.5-pro",
    protocol: "gemini",
  },
];

interface StructuredDryRunState {
  readonly clientChoice: string;
  readonly model: string;
  readonly protocol: DryRunWireProtocol;
}

function parseInitialStructuredState(raw: string | undefined): StructuredDryRunState {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) {
    return {
      clientChoice: BUILTIN_CLIENT_OPTION,
      model: "claude-sonnet-4-5",
      protocol: "anthropic",
    };
  }
  const parsed = parseDryRunQuery(trimmed);
  if (parsed.ok) {
    const rawClient = (parsed.spec.client ?? "").trim();
    const isBuiltin =
      !rawClient || rawClient === ["studio", "internal"].join("-");
    return {
      clientChoice: isBuiltin ? BUILTIN_CLIENT_OPTION : rawClient,
      model: parsed.spec.model?.trim() || "claude-sonnet-4-5",
      protocol:
        normalizeDryRunProtocol(parsed.spec.protocol ?? "") ?? "anthropic",
    };
  }
  if (!trimmed.includes("=") && !trimmed.includes(" ")) {
    return {
      clientChoice: BUILTIN_CLIENT_OPTION,
      model: trimmed,
      protocol: "anthropic",
    };
  }
  return {
    clientChoice: BUILTIN_CLIENT_OPTION,
    model: "claude-sonnet-4-5",
    protocol: "anthropic",
  };
}

function serializeStructuredSummary(state: StructuredDryRunState): string {
  const parts: string[] = [];
  if (state.clientChoice !== BUILTIN_CLIENT_OPTION) {
    parts.push(`client=${state.clientChoice}`);
  }
  if (state.model.trim()) {
    parts.push(`model=${state.model.trim()}`);
  }
  parts.push(`protocol=${state.protocol}`);
  return parts.join(" ");
}

export interface RouteDryRunBarProps {
  readonly value?: string;
  readonly defaultValue?: string;
  readonly onValueChange?: (next: string) => void;
  readonly virtualKeys?: readonly VirtualKeyDTO[];
  readonly evaluateRouteDryRun?: RouteDryRunEvaluator;
  readonly onEvaluated?: (result: DryRunEvaluationDTO, spec: DryRunSpec) => void;
  readonly onClearResult?: () => void;
  readonly placeholder?: string;
  readonly compact?: boolean;
  readonly className?: string;
}

/**
 * Structured route-matching test bar using Select dropdowns for calling key &
 * wire protocol plus a model input with quick suggestions. Invokes
 * `evaluateRouteDryRun({ client, model, protocol })` without requiring users
 * to type key=value DSL strings.
 */
export function RouteDryRunBar({
  value: controlledValue,
  defaultValue,
  onValueChange,
  virtualKeys,
  evaluateRouteDryRun,
  onEvaluated,
  onClearResult,
  placeholder = "输入模型名或通配符，如 claude-sonnet-4-5",
  compact = false,
  className,
}: RouteDryRunBarProps) {
  const storeVirtualKeys = useFleetStore((s) => s.virtualKeys);
  const effectiveVirtualKeys = useMemo(
    () =>
      (virtualKeys ?? storeVirtualKeys).filter(
        (vk) => vk.virtualKeyId.trim().length > 0,
      ),
    [storeVirtualKeys, virtualKeys],
  );

  const initial = useMemo(
    () => parseInitialStructuredState(controlledValue ?? defaultValue),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );

  const [clientChoice, setClientChoice] = useState<string>(initial.clientChoice);
  const [modelInput, setModelInput] = useState<string>(initial.model);
  const [protocolChoice, setProtocolChoice] = useState<DryRunWireProtocol>(
    initial.protocol,
  );
  const [parseError, setParseError] = useState<DryRunParseFailure | null>(null);
  const [rpcError, setRpcError] = useState<string | null>(null);
  const [evaluating, setEvaluating] = useState(false);
  const [lastResult, setLastResult] = useState<DryRunEvaluationDTO | null>(null);

  const inputRef = useRef<HTMLInputElement | null>(null);
  const requestSeqRef = useRef(0);
  const lastEmittedSummaryRef = useRef<string>(
    controlledValue ?? serializeStructuredSummary(initial),
  );

  useEffect(() => {
    if (
      controlledValue !== undefined &&
      controlledValue !== lastEmittedSummaryRef.current
    ) {
      lastEmittedSummaryRef.current = controlledValue;
      const next = parseInitialStructuredState(controlledValue);
      setClientChoice(next.clientChoice);
      setModelInput(next.model);
      setProtocolChoice(next.protocol);
      requestSeqRef.current += 1;
      setEvaluating(false);
      setLastResult(null);
      setParseError(null);
      setRpcError(null);
      onClearResult?.();
    }
  }, [controlledValue, onClearResult]);

  const applyFieldUpdate = (next: StructuredDryRunState) => {
    requestSeqRef.current += 1;
    setClientChoice(next.clientChoice);
    setModelInput(next.model);
    setProtocolChoice(next.protocol);
    setEvaluating(false);
    setLastResult(null);
    setParseError(null);
    setRpcError(null);
    onClearResult?.();
    const summary = serializeStructuredSummary(next);
    lastEmittedSummaryRef.current = summary;
    onValueChange?.(summary);
  };

  const hasCustomSelectedClient =
    clientChoice !== BUILTIN_CLIENT_OPTION &&
    !effectiveVirtualKeys.some((vk) => vk.virtualKeyId === clientChoice);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmedModel = modelInput.trim();
    const validationQuery = serializeStructuredSummary({
      clientChoice,
      model: trimmedModel,
      protocol: protocolChoice,
    });
    const preflight = parseDryRunQuery(
      trimmedModel ? validationQuery : "",
      { requireModel: true },
    );
    if (!preflight.ok) {
      requestSeqRef.current += 1;
      setEvaluating(false);
      setLastResult(null);
      onClearResult?.();
      setParseError(preflight);
      setRpcError(null);
      return;
    }

    const reqSeq = ++requestSeqRef.current;
    const spec: DryRunSpec = {
      client: clientChoice === BUILTIN_CLIENT_OPTION ? "" : clientChoice,
      model: trimmedModel,
      protocol: protocolChoice,
    };

    setParseError(null);
    setRpcError(null);
    setLastResult(null);
    onClearResult?.();
    setEvaluating(true);
    try {
      const evaluator = evaluateRouteDryRun ?? GatewayService.evaluateRouteDryRun;
      const evaluation = await evaluator(spec);
      if (reqSeq !== requestSeqRef.current) {
        return;
      }
      setLastResult(evaluation);
      onEvaluated?.(evaluation, spec);
    } catch (err) {
      if (reqSeq !== requestSeqRef.current) {
        return;
      }
      setLastResult(null);
      onClearResult?.();
      setRpcError(
        err instanceof Error && err.message
          ? `测试匹配失败：${err.message}`
          : "测试匹配失败，请检查本机代理运行状态",
      );
    } finally {
      if (reqSeq === requestSeqRef.current) {
        setEvaluating(false);
      }
    }
  };

  return (
    <div
      data-testid="route-dry-run-bar"
      className={cn("space-y-2.5", className)}
    >
      <form
        onSubmit={(e) => void handleSubmit(e)}
        className={cn(
          "grid gap-2",
          compact
            ? "grid-cols-1"
            : "grid-cols-1 md:grid-cols-[minmax(11rem,1.1fr)_minmax(12rem,1.5fr)_minmax(10.5rem,1fr)_auto]",
        )}
        noValidate
      >
        <div className="space-y-1">
          <span className="block text-micro font-medium text-ink-secondary">
            调用密钥
          </span>
          <Select
            value={clientChoice}
            onValueChange={(nextClient) =>
              applyFieldUpdate({
                clientChoice: nextClient,
                model: modelInput,
                protocol: protocolChoice,
              })
            }
          >
            <SelectTrigger
              aria-label="调用密钥选择"
              data-testid="dry-run-client-select"
              className={cn("w-full", compact && "h-7 text-meta")}
            >
              <SelectValue placeholder="选择调用来源" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={BUILTIN_CLIENT_OPTION}>
                应用内置对话
              </SelectItem>
              {effectiveVirtualKeys.map((vk) => (
                <SelectItem key={vk.virtualKeyId} value={vk.virtualKeyId}>
                  {vk.name}
                  {vk.enabled ? "" : "（已停用）"}
                </SelectItem>
              ))}
              {hasCustomSelectedClient ? (
                <SelectItem value={clientChoice}>{clientChoice}</SelectItem>
              ) : null}
            </SelectContent>
          </Select>
        </div>

        <div className="space-y-1">
          <span className="block text-micro font-medium text-ink-secondary">
            测试模型
          </span>
          <Input
            ref={inputRef}
            uiSize={compact ? "sm" : "md"}
            aria-label="测试模型"
            aria-invalid={parseError !== null}
            data-testid="dry-run-model-input"
            value={modelInput}
            placeholder={placeholder}
            spellCheck={false}
            autoComplete="off"
            onChange={(e) =>
              applyFieldUpdate({
                clientChoice,
                model: e.target.value,
                protocol: protocolChoice,
              })
            }
            className={cn(
              "font-mono",
              parseError &&
                "border-danger-line focus-visible:border-danger-ink",
            )}
          />
        </div>

        <div className="space-y-1">
          <span className="block text-micro font-medium text-ink-secondary">
            接口协议
          </span>
          <Select
            value={protocolChoice}
            onValueChange={(nextProto) =>
              applyFieldUpdate({
                clientChoice,
                model: modelInput,
                protocol: nextProto as DryRunWireProtocol,
              })
            }
          >
            <SelectTrigger
              aria-label="接口协议选择"
              data-testid="dry-run-protocol-select"
              className={cn("w-full", compact && "h-7 text-meta")}
            >
              <SelectValue placeholder="选择接口协议" />
            </SelectTrigger>
            <SelectContent>
              {PROTOCOL_OPTIONS.map((opt) => (
                <SelectItem key={opt.value} value={opt.value}>
                  {opt.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <div className="flex items-end">
          <Button
            type="submit"
            variant="primary"
            size={compact ? "sm" : "md"}
            disabled={evaluating}
            data-testid="dry-run-submit-btn"
            className={cn(compact ? "w-full" : "w-full md:w-auto")}
          >
            <Play className="h-3.5 w-3.5" aria-hidden="true" />
            {evaluating ? "测试中…" : "测试匹配"}
          </Button>
        </div>
      </form>

      <div
        aria-label="常用模型建议"
        className="flex flex-wrap items-center gap-1.5 text-micro text-ink-muted"
      >
        <span className="inline-flex items-center gap-1">
          <Sparkles className="h-3 w-3 shrink-0" aria-hidden="true" />
          常用模型：
        </span>
        {MODEL_SUGGESTIONS.map((item) => (
          <Button
            key={item.id}
            type="button"
            variant="ghost"
            size="xs"
            data-testid={`dry-run-preset-${item.id}`}
            onClick={() => {
              applyFieldUpdate({
                clientChoice,
                model: item.model,
                protocol: item.protocol,
              });
              inputRef.current?.focus();
            }}
          >
            {item.label}
          </Button>
        ))}
      </div>

      {parseError ? (
        <div
          role="alert"
          data-testid="dry-run-inline-error"
          data-error-field={parseError.field}
          data-error-reason={parseError.reason}
          data-error-offset={parseError.offset}
          className="flex items-start gap-2 rounded-sm bg-danger-bg px-3 py-2 text-meta text-danger-ink"
        >
          <AlertTriangle
            className="mt-0.5 h-3.5 w-3.5 shrink-0"
            aria-hidden="true"
          />
          <span>{formatDryRunFailureSummary(parseError)}</span>
        </div>
      ) : null}

      {rpcError ? (
        <div
          role="alert"
          data-testid="dry-run-rpc-error"
          className="flex items-start gap-2 rounded-sm bg-warn-bg px-3 py-2 text-meta text-warn-ink"
        >
          <AlertTriangle
            className="mt-0.5 h-3.5 w-3.5 shrink-0"
            aria-hidden="true"
          />
          <span>{rpcError}</span>
        </div>
      ) : null}

      {lastResult ? (
        <div
          data-testid="dry-run-result-summary"
          className="space-y-1.5 rounded-sm bg-well px-3 py-2.5 text-meta"
        >
          <div className="flex flex-wrap items-center gap-2">
            <Badge
              tone={lastResult.allowed ? "ok" : "danger"}
              title={lastResult.blockedReason ?? undefined}
            >
              <ShieldCheck className="h-3 w-3" aria-hidden="true" />
              {lastResult.allowed
                ? "允许放行"
                : `已拦截（${formatBlockedReasonLabel(lastResult.blockedReason)}）`}
            </Badge>
            <span className="text-ink-secondary">
              转发目标：
              <strong className="font-medium text-ink">
                {lastResult.targetNodeId === "local"
                  ? "本机服务"
                  : lastResult.targetNodeId}
              </strong>
              {lastResult.targetProvider ? ` / ${lastResult.targetProvider}` : ""}
              {" · "}
              <span className="font-mono text-ink">{lastResult.targetModel}</span>
            </span>
            <Badge
              tone={
                lastResult.effectiveTier === "tier1_metered" ? "warn" : "neutral"
              }
              title={lastResult.effectiveTier}
            >
              {formatBillingTierLabel(lastResult.effectiveTier)}
            </Badge>
            <Badge
              tone={
                lastResult.spilloverPolicy === "fail_closed"
                  ? "cooldown"
                  : "outline"
              }
              title={lastResult.spilloverPolicy}
            >
              {formatSpilloverPolicyLabel(lastResult.spilloverPolicy)}
            </Badge>
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-caption text-ink-muted">
            <span>
              匹配结果：{formatSpilloverDecisionLabel(lastResult.spilloverDecision)}
            </span>
            {lastResult.matchedRule?.name ? (
              <span>命中规则：{lastResult.matchedRule.name}</span>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  );
}
