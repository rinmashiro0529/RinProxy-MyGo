import {
  ArrowRight,
  Copy,
  Edit3,
  GitBranch,
  KeyRound,
  Layers,
  Plus,
  Radio,
  RotateCw,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  X,
} from "lucide-react";
import { useMemo, useState } from "react";
import type {
  DryRunEvaluationDTO,
  DryRunSpec,
  RoutingRuleDTO,
  VirtualKeyDTO,
} from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import {
  formatBillingTierLabel,
  formatSpilloverPolicyLabel,
  formatWaterfallOutcomeLabel,
  QuietStatusIndicator,
  RouteDryRunBar,
  type RouteDryRunEvaluator,
  useInspectorStore,
} from "@/features/inspector";
import { formatUsdAmount } from "@/lib/formatters";
import { cn } from "@/lib/utils";
import { useFleetStore } from "@/stores/fleet-store";
import {
  type LocalProxySubView,
  useNavigationStore,
} from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { resolveGatewayHealth } from "./nexus-types";
import { MCPHubGovernanceSection } from "./nodes-system-cabin";

const PROXY_SUBVIEW_OPTIONS: readonly SegmentedOption<LocalProxySubView>[] = [
  { value: "quickstart", label: "快速接入与密钥" },
  { value: "routing", label: "路由规则" },
  { value: "mcp", label: "MCP 工具" },
];

type QuickstartClientTab = "claude-code" | "cursor" | "codex-cli" | "openai-mcp";
type ShellKind = "powershell" | "bash";
type BillingModeChoice = "sub_only" | "sub_spillover" | "metered_only";

const QUICKSTART_CLIENT_OPTIONS: readonly SegmentedOption<QuickstartClientTab>[] =
  [
    { value: "claude-code", label: "Claude Code" },
    { value: "cursor", label: "Cursor" },
    { value: "codex-cli", label: "Codex CLI" },
    { value: "openai-mcp", label: "通用 OpenAI & MCP" },
  ];

const SHELL_OPTIONS: readonly SegmentedOption<ShellKind>[] = [
  { value: "powershell", label: "PowerShell" },
  { value: "bash", label: "Bash / Zsh" },
];

const QUICK_KEY_NAME_PRESETS = ["Claude Code", "Cursor", "Codex CLI"] as const;

const RULE_PROTOCOL_OPTIONS = [
  { value: "*", label: "全部协议 (*)" },
  { value: "openai_chat", label: "OpenAI Chat" },
  { value: "openai_responses", label: "OpenAI Responses" },
  { value: "anthropic", label: "Anthropic Messages" },
  { value: "gemini", label: "Google Gemini" },
] as const;

function compareRulesDeterministic(
  a: RoutingRuleDTO,
  b: RoutingRuleDTO,
): number {
  if (a.priority !== b.priority) {
    return a.priority - b.priority;
  }
  return a.ruleId.localeCompare(b.ruleId);
}

function formatBudgetWindow(window: string): string {
  switch (window) {
    case "daily":
      return "当前日周期";
    case "weekly":
      return "当前周周期";
    case "monthly":
      return "当前月周期";
    case "total":
      return "当前运行周期";
    default:
      return "当前运行周期";
  }
}

export function formatVirtualKeyBudgetSummary(vk: VirtualKeyDTO): string {
  if (
    vk.primaryTier === "tier0_subscription" &&
    vk.spilloverPolicy !== "allow"
  ) {
    return "仅使用订阅额度";
  }
  if (vk.budgetLimitMicros <= 0) {
    return "按量限额 $0.00（不消耗按量）";
  }
  return `按量限额 ${formatUsdAmount(vk.budgetLimitMicros / 1_000_000).text}（${formatBudgetWindow(vk.budgetWindow)}）`;
}

function toBillingModeChoice(
  primaryTier: string,
  spilloverPolicy: string,
): BillingModeChoice {
  if (primaryTier === "tier1_metered") {
    return "metered_only";
  }
  if (spilloverPolicy === "allow") {
    return "sub_spillover";
  }
  return "sub_only";
}

function fromBillingModeChoice(choice: BillingModeChoice): {
  readonly primaryTier: string;
  readonly spilloverPolicy: string;
} {
  switch (choice) {
    case "metered_only":
      return { primaryTier: "tier1_metered", spilloverPolicy: "allow" };
    case "sub_spillover":
      return { primaryTier: "tier0_subscription", spilloverPolicy: "allow" };
    case "sub_only":
      return {
        primaryTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
      };
  }
}

function parseListTokens(raw: string): string[] {
  return raw
    .split(/[\s,，]+/)
    .map((item) => item.trim())
    .filter(Boolean);
}

async function copyToClipboard(text: string, toastMessage: string) {
  try {
    if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      useToastStore.getState().push("success", toastMessage);
      return;
    }
  } catch {
    // Fall through to error notice
  }
  useToastStore.getState().push("error", "复制失败，请手动选中复制");
}

export interface RoutingSubkeysCabinProps {
  readonly rules?: readonly RoutingRuleDTO[];
  readonly virtualKeys?: readonly VirtualKeyDTO[];
  readonly initialDryRunQuery?: string;
  readonly evaluateRouteDryRun?: RouteDryRunEvaluator;
  readonly onToggleFlightRecorder?: (
    key: VirtualKeyDTO,
    nextEnabled: boolean,
  ) => Promise<void> | void;
}

/**
 * Console Page ③ — `本机代理`
 * Single-level 3-subview hub:
 * 1. `快速接入与密钥` (`quickstart`): Client integration snippets + proxy key CRUD & one-time reveal
 * 2. `路由规则` (`routing`): Structured Select-based route match tester + custom routing rules CRUD
 * 3. `MCP 工具` (`mcp`): Local MCP services, secret management, and 15-minute write authorizations
 */
export function RoutingSubkeysCabin({
  rules,
  virtualKeys,
  initialDryRunQuery = "model=claude-sonnet-4-5 protocol=anthropic",
  evaluateRouteDryRun,
  onToggleFlightRecorder,
}: RoutingSubkeysCabinProps) {
  const subView = useNavigationStore((s) => s.proxySubView);
  const openLocalProxy = useNavigationStore((s) => s.openLocalProxy);

  const fleetInitialized = useFleetStore((s) => s.initialized);
  const gatewayStatus = useFleetStore((s) => s.gatewayStatus);
  const storeRules = useFleetStore((s) => s.routingRules);
  const storeVirtualKeys = useFleetStore((s) => s.virtualKeys);
  const fleetNodes = useFleetStore((s) => s.nodes);
  const isMutatingVirtualKey = useFleetStore((s) => s.isMutatingVirtualKey);
  const isMutatingRoutingRule = useFleetStore((s) => s.isMutatingRoutingRule);

  const effectiveRules = rules ?? storeRules;
  const effectiveVirtualKeys = virtualKeys ?? storeVirtualKeys;

  const [clientTab, setClientTab] =
    useState<QuickstartClientTab>("claude-code");
  const [shellKind, setShellKind] = useState<ShellKind>("powershell");

  const [revealedSecret, setRevealedSecret] = useState<{
    readonly keyName: string;
    readonly secret: string;
  } | null>(null);

  // Virtual key create/edit modal state
  const [vkDialogOpen, setVkDialogOpen] = useState(false);
  const [editingVk, setEditingVk] = useState<VirtualKeyDTO | null>(null);
  const [vkName, setVkName] = useState("");
  const [vkBillingMode, setVkBillingMode] =
    useState<BillingModeChoice>("sub_only");
  const [vkBudgetUsdText, setVkBudgetUsdText] = useState("0");
  const [vkAllowedModelsText, setVkAllowedModelsText] = useState("");
  const [vkRecorderEnabled, setVkRecorderEnabled] = useState(false);

  // Routing rule create/edit/delete modal state
  const [ruleDialogOpen, setRuleDialogOpen] = useState(false);
  const [editingRule, setEditingRule] = useState<RoutingRuleDTO | null>(null);
  const [pendingDeleteRule, setPendingDeleteRule] =
    useState<RoutingRuleDTO | null>(null);
  const [ruleName, setRuleName] = useState("");
  const [rulePriorityText, setRulePriorityText] = useState("100");
  const [ruleMatchScope, setRuleMatchScope] = useState("*");
  const [ruleMatchProtocol, setRuleMatchProtocol] = useState("*");
  const [ruleMatchModelGlob, setRuleMatchModelGlob] = useState("*");
  const [ruleTargetNodeId, setRuleTargetNodeId] = useState("local");
  const [ruleTargetProvider, setRuleTargetProvider] = useState("");
  const [ruleTargetModel, setRuleTargetModel] = useState("");
  const [ruleBillingMode, setRuleBillingMode] =
    useState<BillingModeChoice>("sub_only");
  const [ruleFallbackText, setRuleFallbackText] = useState("");
  const [ruleEnabled, setRuleEnabled] = useState(true);

  const [dryRunQuery, setDryRunQuery] = useState(initialDryRunQuery);
  const [evaluation, setEvaluation] = useState<DryRunEvaluationDTO | null>(
    null,
  );
  const [optimisticRecorder, setOptimisticRecorder] = useState<
    Record<string, boolean>
  >({});

  const openWithEntry = useInspectorStore((s) => s.openWithEntry);

  const rawListenAddr = gatewayStatus.listenAddr
    .trim()
    .replace(/^https?:\/\//i, "")
    .replace(/\/+$/, "");
  const hasListenAddr = rawListenAddr.length > 0;
  const hostAddrForSnippet = hasListenAddr ? rawListenAddr : "127.0.0.1:8317";
  const httpOrigin = `http://${hostAddrForSnippet}`;
  const openAiBaseUrl = `${httpOrigin}/v1`;
  const mcpEndpointUrl = `${httpOrigin}/mcp`;
  const gatewayHealth = resolveGatewayHealth(
    fleetInitialized || hasListenAddr ? gatewayStatus : null,
  );

  const activeSnippetKey =
    revealedSecret?.secret || "<请替换为你创建的本机代理密钥>";

  const claudeCodeSnippet =
    shellKind === "powershell"
      ? `$env:ANTHROPIC_BASE_URL = "${httpOrigin}"\n$env:ANTHROPIC_AUTH_TOKEN = "${activeSnippetKey}"\nclaude`
      : `export ANTHROPIC_BASE_URL="${httpOrigin}"\nexport ANTHROPIC_AUTH_TOKEN="${activeSnippetKey}"\nclaude`;

  const codexCliSnippet =
    shellKind === "powershell"
      ? `$env:OPENAI_BASE_URL = "${openAiBaseUrl}"\n$env:OPENAI_API_KEY = "${activeSnippetKey}"\ncodex`
      : `export OPENAI_BASE_URL="${openAiBaseUrl}"\nexport OPENAI_API_KEY="${activeSnippetKey}"\ncodex`;

  const sortedRules = useMemo(
    () => [...effectiveRules].sort(compareRulesDeterministic),
    [effectiveRules],
  );

  const targetNodeOptions = useMemo(() => {
    const map = new Map<string, string>();
    map.set("local", "本机服务 (local)");
    for (const node of fleetNodes) {
      if (node.nodeId.trim()) {
        map.set(
          node.nodeId,
          node.nodeId === "local"
            ? `本机服务 (${node.name})`
            : `${node.name} (${node.nodeId})`,
        );
      }
    }
    if (ruleTargetNodeId && !map.has(ruleTargetNodeId)) {
      map.set(ruleTargetNodeId, ruleTargetNodeId);
    }
    return [...map.entries()].map(([value, label]) => ({ value, label }));
  }, [fleetNodes, ruleTargetNodeId]);

  const waterfallByRuleId = useMemo(() => {
    const map = new Map<
      string,
      DryRunEvaluationDTO["candidateWaterfall"][number]
    >();
    if (!evaluation) {
      return map;
    }
    for (const step of evaluation.candidateWaterfall) {
      if (step.ruleId && step.stepKind === "rule") {
        map.set(step.ruleId, step);
      }
    }
    return map;
  }, [evaluation]);

  const handleEvaluated = (res: DryRunEvaluationDTO, _spec: DryRunSpec) => {
    setEvaluation(res);
  };

  const handleClearEvaluation = () => {
    setEvaluation(null);
  };

  const handleInspectRule = (rule: RoutingRuleDTO) => {
    const triggerElementId = `routing-swimlane-${rule.ruleId}`;
    openWithEntry(
      {
        level: "L2",
        id: rule.ruleId,
        title: rule.name,
        data: {
          query: dryRunQuery,
          matchedRuleId: rule.ruleId,
          matchedRuleName: rule.name,
          priority: rule.priority,
          evaluation,
          rules: sortedRules,
        },
      },
      { triggerElementId },
    );
  };

  const openCreateVkDialog = () => {
    setEditingVk(null);
    setVkName("");
    setVkBillingMode("sub_only");
    setVkBudgetUsdText("0");
    setVkAllowedModelsText("");
    setVkRecorderEnabled(false);
    setVkDialogOpen(true);
  };

  const openEditVkDialog = (vk: VirtualKeyDTO) => {
    setEditingVk(vk);
    setVkName(vk.name);
    setVkBillingMode(toBillingModeChoice(vk.primaryTier, vk.spilloverPolicy));
    setVkBudgetUsdText(
      vk.budgetLimitMicros > 0
        ? String(Number((vk.budgetLimitMicros / 1_000_000).toFixed(4)))
        : "0",
    );
    setVkAllowedModelsText(vk.allowedModels.join(", "));
    setVkRecorderEnabled(vk.flightRecorderEnabled);
    setVkDialogOpen(true);
  };

  const handleSubmitVkForm = async () => {
    const trimmedName = vkName.trim();
    if (!trimmedName) {
      useToastStore.getState().push("error", "请填写代理密钥名称");
      return;
    }
    const parsedUsd = Number.parseFloat(vkBudgetUsdText);
    if (
      vkBillingMode !== "sub_only" &&
      (!Number.isFinite(parsedUsd) || parsedUsd < 0)
    ) {
      useToastStore.getState().push("error", "请输入有效的非负美元限额");
      return;
    }
    const { primaryTier, spilloverPolicy } = fromBillingModeChoice(vkBillingMode);
    const budgetLimitMicros =
      vkBillingMode === "sub_only"
        ? 0
        : Math.max(0, Math.round((parsedUsd || 0) * 1_000_000));
    const allowedModels = parseListTokens(vkAllowedModelsText);

    const res = await useFleetStore.getState().upsertVirtualKey({
      virtualKeyId: editingVk?.virtualKeyId ?? "",
      name: trimmedName,
      scope: editingVk?.scope || "default",
      primaryTier,
      spilloverPolicy,
      budgetLimitMicros,
      budgetWindow: editingVk?.budgetWindow || "daily",
      flightRecorderEnabled: vkRecorderEnabled,
      allowedModels,
      enabled: editingVk ? editingVk.enabled : true,
      rotateSecret: false,
    });

    if (!res) {
      const errMessage =
        useFleetStore.getState().actionError ?? "保存本机代理密钥失败";
      useToastStore.getState().push("error", errMessage);
      return;
    }

    setVkDialogOpen(false);
    if (res.generatedSecret) {
      setRevealedSecret({
        keyName: res.virtualKey.name,
        secret: res.generatedSecret,
      });
      useToastStore
        .getState()
        .push("success", `已创建代理密钥「${res.virtualKey.name}」`);
    } else {
      useToastStore
        .getState()
        .push("success", `已更新代理密钥「${res.virtualKey.name}」`);
    }
  };

  const handleRotateVkSecret = async (vk: VirtualKeyDTO) => {
    const res = await useFleetStore.getState().upsertVirtualKey({
      virtualKeyId: vk.virtualKeyId,
      name: vk.name,
      scope: vk.scope,
      primaryTier: vk.primaryTier,
      spilloverPolicy: vk.spilloverPolicy,
      budgetLimitMicros: vk.budgetLimitMicros,
      budgetWindow: vk.budgetWindow,
      flightRecorderEnabled: vk.flightRecorderEnabled,
      allowedModels: [...vk.allowedModels],
      enabled: vk.enabled,
      rotateSecret: true,
    });
    if (!res) {
      const errMessage =
        useFleetStore.getState().actionError ?? "重新生成代理密钥失败";
      useToastStore.getState().push("error", errMessage);
      return;
    }
    if (res.generatedSecret) {
      setRevealedSecret({
        keyName: res.virtualKey.name,
        secret: res.generatedSecret,
      });
    }
    useToastStore
      .getState()
      .push("success", `已重新生成「${res.virtualKey.name}」的密钥`);
  };

  const handleToggleVkEnabled = async (vk: VirtualKeyDTO, next: boolean) => {
    const res = await useFleetStore.getState().upsertVirtualKey({
      virtualKeyId: vk.virtualKeyId,
      name: vk.name,
      scope: vk.scope,
      primaryTier: vk.primaryTier,
      spilloverPolicy: vk.spilloverPolicy,
      budgetLimitMicros: vk.budgetLimitMicros,
      budgetWindow: vk.budgetWindow,
      flightRecorderEnabled: vk.flightRecorderEnabled,
      allowedModels: [...vk.allowedModels],
      enabled: next,
      rotateSecret: false,
    });
    if (!res) {
      const errMessage =
        useFleetStore.getState().actionError ?? "切换代理密钥启用状态失败";
      useToastStore.getState().push("error", errMessage);
    }
  };

  const clearOptimisticKey = (virtualKeyId: string) => {
    setOptimisticRecorder((prev) => {
      if (!(virtualKeyId in prev)) {
        return prev;
      }
      const next = { ...prev };
      delete next[virtualKeyId];
      return next;
    });
  };

  const handleToggleKeyRecorder = async (vk: VirtualKeyDTO, next: boolean) => {
    setOptimisticRecorder((prev) => ({ ...prev, [vk.virtualKeyId]: next }));
    try {
      if (onToggleFlightRecorder) {
        await onToggleFlightRecorder(vk, next);
        clearOptimisticKey(vk.virtualKeyId);
        return;
      }

      const result = await useFleetStore.getState().upsertVirtualKey({
        virtualKeyId: vk.virtualKeyId,
        name: vk.name,
        scope: vk.scope,
        primaryTier: vk.primaryTier,
        spilloverPolicy: vk.spilloverPolicy,
        budgetLimitMicros: vk.budgetLimitMicros,
        budgetWindow: vk.budgetWindow,
        flightRecorderEnabled: next,
        allowedModels: [...vk.allowedModels],
        enabled: vk.enabled,
        rotateSecret: false,
      });
      clearOptimisticKey(vk.virtualKeyId);
      if (!result) {
        const errMessage =
          useFleetStore.getState().actionError ?? "更新代理密钥请求录制开关失败";
        useToastStore.getState().push("error", errMessage);
      }
    } catch (err) {
      clearOptimisticKey(vk.virtualKeyId);
      const errMessage =
        err instanceof Error && err.message
          ? `更新请求录制开关失败：${err.message}`
          : "更新请求录制开关失败，请稍后重试";
      useToastStore.getState().push("error", errMessage);
    }
  };

  const openCreateRuleDialog = () => {
    setEditingRule(null);
    setRuleName("");
    setRulePriorityText("100");
    setRuleMatchScope("*");
    setRuleMatchProtocol("*");
    setRuleMatchModelGlob("*");
    setRuleTargetNodeId("local");
    setRuleTargetProvider("");
    setRuleTargetModel("");
    setRuleBillingMode("sub_only");
    setRuleFallbackText("");
    setRuleEnabled(true);
    setRuleDialogOpen(true);
  };

  const openEditRuleDialog = (rule: RoutingRuleDTO) => {
    setEditingRule(rule);
    setRuleName(rule.name);
    setRulePriorityText(String(rule.priority));
    setRuleMatchScope(rule.matchScope || "*");
    setRuleMatchProtocol(rule.matchProtocol || "*");
    setRuleMatchModelGlob(rule.matchModelGlob || "*");
    setRuleTargetNodeId(rule.targetNodeId || "local");
    setRuleTargetProvider(rule.targetProvider || "");
    setRuleTargetModel(rule.targetModel || "");
    setRuleBillingMode(
      toBillingModeChoice(rule.billingTier, rule.spilloverPolicy),
    );
    setRuleFallbackText(rule.fallbackChain.join(", "));
    setRuleEnabled(rule.enabled);
    setRuleDialogOpen(true);
  };

  const handleSubmitRuleForm = async () => {
    const trimmedName = ruleName.trim();
    if (!trimmedName) {
      useToastStore.getState().push("error", "请填写路由规则名称");
      return;
    }
    const parsedPriority = Number.parseInt(rulePriorityText.trim(), 10);
    if (!Number.isSafeInteger(parsedPriority)) {
      useToastStore.getState().push("error", "请输入有效的整数优先级");
      return;
    }
    const { primaryTier: billingTier, spilloverPolicy } =
      fromBillingModeChoice(ruleBillingMode);
    const fallbackChain = ruleFallbackText
      .split(/[,，\n]+/)
      .map((s) => s.trim())
      .filter(Boolean);

    const saved = await useFleetStore.getState().upsertRoutingRule({
      ruleId: editingRule?.ruleId ?? "",
      name: trimmedName,
      priority: parsedPriority,
      matchScope: ruleMatchScope.trim() || "*",
      matchProtocol: ruleMatchProtocol || "*",
      matchModelGlob: ruleMatchModelGlob.trim() || "*",
      targetNodeId: ruleTargetNodeId.trim() || "local",
      targetProvider: ruleTargetProvider.trim(),
      targetModel: ruleTargetModel.trim(),
      billingTier,
      spilloverPolicy,
      fallbackChain,
      enabled: ruleEnabled,
    });

    if (!saved) {
      const errMessage =
        useFleetStore.getState().actionError ?? "保存路由规则失败";
      useToastStore.getState().push("error", errMessage);
      return;
    }
    setRuleDialogOpen(false);
    useToastStore.getState().push("success", `路由规则「${saved.name}」已保存`);
  };

  const handleConfirmDeleteRule = async () => {
    if (!pendingDeleteRule) {
      return;
    }
    const target = pendingDeleteRule;
    setPendingDeleteRule(null);
    const ok = await useFleetStore.getState().deleteRoutingRule(target.ruleId);
    if (ok) {
      useToastStore.getState().push("success", `已删除路由规则「${target.name}」`);
    } else {
      const errMessage =
        useFleetStore.getState().actionError ?? "删除路由规则失败";
      useToastStore.getState().push("error", errMessage);
    }
  };

  return (
    <div data-testid="nexus-cabin-routing" className="space-y-5">
      {/* Page Header + Single-Level 3-Segment Switcher */}
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line pb-3">
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex items-center gap-2">
            <GitBranch
              className="h-4 w-4 text-ink-secondary"
              aria-hidden="true"
            />
            <h2 className="text-section font-semibold text-ink">本机代理</h2>
          </div>

          <SegmentedControl
            ariaLabel="本机代理功能切换"
            layoutId="local-proxy-subview-pill"
            options={PROXY_SUBVIEW_OPTIONS}
            value={subView}
            onValueChange={(next) => openLocalProxy(next)}
          />
        </div>

        <QuietStatusIndicator
          status={gatewayHealth.status}
          label={`代理服务 · ${gatewayHealth.label}`}
        />
      </div>

      {subView === "quickstart" ? (
        <div className="space-y-5">
          {/* Client Quickstart Card */}
          <section
            aria-label="客户端快速接入"
            data-testid="proxy-quickstart-card"
            className="rounded-md border border-line bg-surface p-4 shadow-raised space-y-3.5"
          >
            <div className="flex flex-wrap items-start justify-between gap-3 border-b border-line pb-3">
              <div className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="text-ui font-semibold text-ink">
                    客户端快速接入
                  </h3>
                  <QuietStatusIndicator
                    status={gatewayHealth.status}
                    label={gatewayHealth.label}
                  />
                </div>
                <p className="text-meta text-ink-secondary">
                  将外部开发工具指向本机代理地址，并使用下方创建的本机代理密钥即可统一共享额度与路由。
                </p>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <span
                  data-privacy-mask="true"
                  data-testid="proxy-listen-addr-badge"
                  className="rounded-sm bg-well px-2.5 py-1 font-mono text-meta text-ink"
                >
                  {hasListenAddr ? openAiBaseUrl : "端口检测中"}
                </span>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!hasListenAddr}
                  data-testid="proxy-copy-api-url-btn"
                  onClick={() =>
                    void copyToClipboard(
                      openAiBaseUrl,
                      "已复制本机代理 API 地址",
                    )
                  }
                >
                  <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                  复制 API 地址
                </Button>
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2">
              <SegmentedControl
                ariaLabel="选择接入的开发工具"
                layoutId="quickstart-client-tab-pill"
                options={QUICKSTART_CLIENT_OPTIONS}
                value={clientTab}
                onValueChange={setClientTab}
              />

              {clientTab === "claude-code" || clientTab === "codex-cli" ? (
                <SegmentedControl
                  ariaLabel="选择终端环境"
                  layoutId="quickstart-shell-kind-pill"
                  options={SHELL_OPTIONS}
                  value={shellKind}
                  onValueChange={setShellKind}
                />
              ) : null}
            </div>

            {clientTab === "claude-code" ? (
              <div className="space-y-2 rounded-sm bg-well p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-micro text-ink-secondary">
                    在终端粘贴运行即可将 Claude Code 接入本机代理：
                  </span>
                  <Button
                    size="xs"
                    variant="secondary"
                    data-testid="copy-claude-code-snippet-btn"
                    onClick={() =>
                      void copyToClipboard(
                        claudeCodeSnippet,
                        "已复制 Claude Code 接入命令",
                      )
                    }
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    复制配置命令
                  </Button>
                </div>
                <pre
                  data-privacy-mask={revealedSecret ? "true" : undefined}
                  className="overflow-x-auto whitespace-pre-wrap break-all font-mono text-meta text-ink"
                >
                  {claudeCodeSnippet}
                </pre>
              </div>
            ) : clientTab === "cursor" ? (
              <div className="divide-y divide-line rounded-sm bg-well">
                <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
                  <div className="min-w-0 space-y-0.5">
                    <div className="text-micro text-ink-muted">
                      OpenAI Base URL（在 Cursor 模型设置中开启 Override OpenAI Base URL）
                    </div>
                    <div
                      data-privacy-mask="true"
                      className="truncate font-mono text-meta text-ink"
                    >
                      {openAiBaseUrl}
                    </div>
                  </div>
                  <Button
                    size="xs"
                    variant="secondary"
                    data-testid="copy-cursor-baseurl-btn"
                    onClick={() =>
                      void copyToClipboard(
                        openAiBaseUrl,
                        "已复制 Cursor OpenAI Base URL",
                      )
                    }
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    复制 Base URL
                  </Button>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
                  <div className="min-w-0 space-y-0.5">
                    <div className="text-micro text-ink-muted">
                      OpenAI API Key
                    </div>
                    <div
                      data-privacy-mask={revealedSecret ? "true" : undefined}
                      className="truncate font-mono text-meta text-ink"
                    >
                      {activeSnippetKey}
                    </div>
                  </div>
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={!revealedSecret}
                    title={
                      revealedSecret
                        ? "复制刚生成的本机代理密钥"
                        : "请先在下方创建或重新生成代理密钥"
                    }
                    data-testid="copy-cursor-apikey-btn"
                    onClick={() =>
                      revealedSecret &&
                      void copyToClipboard(
                        revealedSecret.secret,
                        "已复制本机代理密钥",
                      )
                    }
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    复制 API Key
                  </Button>
                </div>
              </div>
            ) : clientTab === "codex-cli" ? (
              <div className="space-y-2 rounded-sm bg-well p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-micro text-ink-secondary">
                    在终端粘贴运行即可将 Codex CLI 接入本机代理：
                  </span>
                  <Button
                    size="xs"
                    variant="secondary"
                    data-testid="copy-codex-cli-snippet-btn"
                    onClick={() =>
                      void copyToClipboard(
                        codexCliSnippet,
                        "已复制 Codex CLI 接入命令",
                      )
                    }
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    复制配置命令
                  </Button>
                </div>
                <pre
                  data-privacy-mask={revealedSecret ? "true" : undefined}
                  className="overflow-x-auto whitespace-pre-wrap break-all font-mono text-meta text-ink"
                >
                  {codexCliSnippet}
                </pre>
              </div>
            ) : (
              <div className="divide-y divide-line rounded-sm bg-well">
                <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
                  <div className="min-w-0 space-y-0.5">
                    <div className="text-micro text-ink-muted">
                      OpenAI 兼容接口地址 (Base URL)
                    </div>
                    <div
                      data-privacy-mask="true"
                      className="truncate font-mono text-meta text-ink"
                    >
                      {openAiBaseUrl}
                    </div>
                  </div>
                  <Button
                    size="xs"
                    variant="secondary"
                    onClick={() =>
                      void copyToClipboard(openAiBaseUrl, "已复制 OpenAI 接口地址")
                    }
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    复制
                  </Button>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
                  <div className="min-w-0 space-y-0.5">
                    <div className="text-micro text-ink-muted">
                      本机 MCP 工具接入地址（携带 Bearer 代理密钥访问）
                    </div>
                    <div
                      data-privacy-mask="true"
                      className="truncate font-mono text-meta text-ink"
                    >
                      {mcpEndpointUrl}
                    </div>
                  </div>
                  <Button
                    size="xs"
                    variant="secondary"
                    data-testid="copy-mcp-endpoint-btn"
                    onClick={() =>
                      void copyToClipboard(
                        mcpEndpointUrl,
                        "已复制本机 MCP 工具接入地址",
                      )
                    }
                  >
                    <Copy className="h-3 w-3" aria-hidden="true" />
                    复制
                  </Button>
                </div>
              </div>
            )}
          </section>

          {/* One-Time Generated Full Secret Banner */}
          {revealedSecret ? (
            <section
              role="status"
              aria-label="新生成的代理密钥"
              data-testid="virtual-key-secret-banner"
              className="rounded-md border border-ok-line bg-ok-bg p-4 space-y-2.5"
            >
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="space-y-0.5">
                  <div className="text-ui font-semibold text-ok-ink">
                    代理密钥「{revealedSecret.keyName}」已生成
                  </div>
                  <p className="text-meta text-ok-ink">
                    完整密钥仅在生成时显示一次，请妥善保存（已自动带入上方客户端快速接入示例）。
                  </p>
                </div>
                <Button
                  size="xs"
                  variant="ghost"
                  data-testid="dismiss-generated-secret-btn"
                  onClick={() => setRevealedSecret(null)}
                >
                  <X className="h-3.5 w-3.5" aria-hidden="true" />
                  关闭
                </Button>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 rounded-sm bg-surface px-3 py-2">
                <code
                  data-privacy-mask="true"
                  data-testid="virtual-key-generated-secret"
                  className="break-all font-mono text-meta text-ink"
                >
                  {revealedSecret.secret}
                </code>
                <Button
                  size="sm"
                  variant="primary"
                  data-testid="copy-generated-secret-btn"
                  onClick={() =>
                    void copyToClipboard(
                      revealedSecret.secret,
                      "已复制完整代理密钥",
                    )
                  }
                >
                  <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                  复制完整密钥
                </Button>
              </div>
            </section>
          ) : null}

          {/* Local Proxy Keys Management */}
          <section
            aria-label="本机代理密钥"
            data-testid="routing-virtual-keys-ledger"
            className="space-y-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="space-y-0.5">
                <h3 className="inline-flex items-center gap-1.5 text-ui font-semibold text-ink">
                  <KeyRound
                    className="h-4 w-4 text-ink-secondary"
                    aria-hidden="true"
                  />
                  本机代理密钥 ({effectiveVirtualKeys.length})
                </h3>
                <p className="text-micro text-ink-muted">
                  为每个外部工具分配独立密钥，分别设置订阅/按量扣费策略、按量费用上限与请求录制开关。
                </p>
              </div>

              <Button
                size="sm"
                variant="primary"
                data-testid="create-virtual-key-btn"
                onClick={openCreateVkDialog}
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                + 创建代理密钥
              </Button>
            </div>

            {effectiveVirtualKeys.length === 0 ? (
              <div className="rounded-md border border-line bg-surface px-4 py-8 text-center space-y-2.5">
                <p className="text-meta text-ink-muted">
                  尚未创建本机代理密钥。创建一个密钥即可让 Claude Code、Cursor 或 Codex CLI 安全接入本机代理。
                </p>
                <Button
                  size="sm"
                  variant="primary"
                  onClick={openCreateVkDialog}
                >
                  <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                  创建第一个代理密钥
                </Button>
              </div>
            ) : (
              <div className="grid gap-3 md:grid-cols-2">
                {effectiveVirtualKeys.map((vk) => {
                  const isMetered = vk.primaryTier === "tier1_metered";
                  const isFailClosed = vk.spilloverPolicy === "fail_closed";
                  const recorderOn =
                    optimisticRecorder[vk.virtualKeyId] ??
                    vk.flightRecorderEnabled;
                  const budgetSummary = formatVirtualKeyBudgetSummary(vk);

                  return (
                    <article
                      key={vk.virtualKeyId}
                      data-testid={`virtual-key-card-${vk.virtualKeyId}`}
                      data-primary-tier={vk.primaryTier}
                      data-spillover-policy={vk.spilloverPolicy}
                      className="flex flex-col justify-between gap-3 rounded-md border border-line bg-surface p-4 shadow-raised"
                    >
                      <div className="space-y-2.5">
                        <div className="flex items-start justify-between gap-2">
                          <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <h4 className="truncate text-ui font-semibold text-ink">
                                {vk.name}
                              </h4>
                              <Badge tone={vk.enabled ? "ok" : "neutral"}>
                                {vk.enabled ? "已启用" : "已停用"}
                              </Badge>
                            </div>
                            <div className="mt-0.5 font-mono text-micro text-ink-muted">
                              <span data-privacy-mask="true">
                                {vk.keyHint || vk.virtualKeyId}
                              </span>
                              {vk.scope && vk.scope !== "default"
                                ? ` · 范围 ${vk.scope}`
                                : ""}
                            </div>
                          </div>

                          <div className="flex shrink-0 flex-wrap items-center gap-1">
                            <Badge
                              tone={isMetered ? "warn" : "active"}
                              title={vk.primaryTier}
                            >
                              {formatBillingTierLabel(vk.primaryTier)}
                            </Badge>
                            <Badge
                              tone={isFailClosed ? "cooldown" : "outline"}
                              title={vk.spilloverPolicy}
                              data-testid={`vk-spillover-badge-${vk.virtualKeyId}`}
                            >
                              {isFailClosed ? (
                                <>
                                  <ShieldAlert
                                    className="h-3 w-3"
                                    aria-hidden="true"
                                  />
                                  {formatSpilloverPolicyLabel(
                                    vk.spilloverPolicy,
                                  )}
                                </>
                              ) : (
                                <>
                                  <ShieldCheck
                                    className="h-3 w-3"
                                    aria-hidden="true"
                                  />
                                  {formatSpilloverPolicyLabel(
                                    vk.spilloverPolicy,
                                  )}
                                </>
                              )}
                            </Badge>
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2 text-meta metric-num">
                          <span className="text-ink-secondary">费用与额度限制</span>
                          <span
                            data-testid={`vk-budget-summary-${vk.virtualKeyId}`}
                            className="font-semibold text-ink"
                          >
                            {budgetSummary}
                          </span>
                        </div>

                        {vk.allowedModels.length > 0 ? (
                          <div className="flex flex-wrap items-center gap-1">
                            {vk.allowedModels.slice(0, 6).map((modelGlob) => (
                              <Badge key={modelGlob} tone="outline">
                                {modelGlob}
                              </Badge>
                            ))}
                          </div>
                        ) : (
                          <div className="text-micro text-ink-muted">
                            允许模型：全部模型
                          </div>
                        )}
                      </div>

                      <div className="space-y-2.5 border-t border-line pt-2.5">
                        <div className="flex flex-wrap items-center justify-between gap-3 text-meta">
                          <label className="inline-flex select-none items-center gap-2 text-ink-secondary">
                            <span>启用密钥</span>
                            <Switch
                              aria-label={`${vk.name} 启用开关`}
                              data-testid={`vk-enabled-switch-${vk.virtualKeyId}`}
                              disabled={isMutatingVirtualKey}
                              checked={vk.enabled}
                              onCheckedChange={(checked) =>
                                void handleToggleVkEnabled(vk, checked)
                              }
                            />
                          </label>

                          <label className="inline-flex select-none items-center gap-2 text-ink-secondary">
                            <Radio
                              className="h-3.5 w-3.5 text-ink-muted"
                              aria-hidden="true"
                            />
                            <span>录制请求</span>
                            <Switch
                              aria-label={`${vk.name} 请求录制开关`}
                              data-testid={`vk-recorder-switch-${vk.virtualKeyId}`}
                              disabled={isMutatingVirtualKey}
                              checked={recorderOn}
                              onCheckedChange={(checked) =>
                                void handleToggleKeyRecorder(vk, checked)
                              }
                            />
                          </label>
                        </div>

                        <div className="flex flex-wrap items-center justify-end gap-1.5">
                          <Button
                            size="xs"
                            variant="outline"
                            disabled={isMutatingVirtualKey}
                            data-testid={`vk-edit-btn-${vk.virtualKeyId}`}
                            onClick={() => openEditVkDialog(vk)}
                          >
                            <Edit3 className="h-3 w-3" aria-hidden="true" />
                            编辑
                          </Button>
                          <Button
                            size="xs"
                            variant="secondary"
                            disabled={isMutatingVirtualKey}
                            data-testid={`vk-rotate-btn-${vk.virtualKeyId}`}
                            onClick={() => void handleRotateVkSecret(vk)}
                          >
                            <RotateCw className="h-3 w-3" aria-hidden="true" />
                            重新生成密钥
                          </Button>
                        </div>
                      </div>
                    </article>
                  );
                })}
              </div>
            )}
          </section>
        </div>
      ) : subView === "routing" ? (
        <div className="space-y-5">
          {/* Structured Route Match Test Card */}
          <section
            aria-label="路由匹配测试"
            className="rounded-md border border-line bg-surface p-4 shadow-raised space-y-2.5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-ui font-semibold text-ink">路由匹配测试</h3>
              <span className="text-micro text-ink-muted">
                只读测试：不会实际发出模型调用，也不会消耗额度
              </span>
            </div>
            <RouteDryRunBar
              virtualKeys={effectiveVirtualKeys}
              value={dryRunQuery}
              onValueChange={setDryRunQuery}
              evaluateRouteDryRun={evaluateRouteDryRun}
              onEvaluated={handleEvaluated}
              onClearResult={handleClearEvaluation}
            />
          </section>

          {/* Custom Routing Rules List & CRUD */}
          <section
            aria-label="自定义路由规则"
            data-testid="routing-waterfall-swimlanes"
            className="space-y-2.5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="space-y-0.5">
                <h3 className="inline-flex items-center gap-1.5 text-ui font-semibold text-ink">
                  <Layers
                    className="h-4 w-4 text-ink-secondary"
                    aria-hidden="true"
                  />
                  自定义路由规则 ({sortedRules.length})
                </h3>
                <p className="text-micro text-ink-muted">
                  按优先级数字从小到大依次匹配；点击规则可查看右侧详情面板。
                </p>
              </div>

              <Button
                size="sm"
                variant="primary"
                data-testid="create-routing-rule-btn"
                onClick={openCreateRuleDialog}
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                + 新建路由规则
              </Button>
            </div>

            {sortedRules.length === 0 ? (
              <div className="rounded-md border border-line bg-surface px-4 py-6 text-center text-meta text-ink-muted">
                当前暂无自定义路由规则，请求将默认转发至已连接服务的默认渠道。
              </div>
            ) : (
              <div className="divide-y divide-line overflow-hidden rounded-md border border-line bg-surface shadow-raised">
                {sortedRules.map((rule) => {
                  const hitStep = waterfallByRuleId.get(rule.ruleId);
                  const isSelectedPrimary = hitStep?.selected === true;
                  const isShadowed =
                    hitStep?.outcome === "shadowed_by_higher_priority";
                  const swimlaneId = `routing-swimlane-${rule.ruleId}`;

                  return (
                    <div
                      key={rule.ruleId}
                      data-testid={swimlaneId}
                      data-rule-priority={rule.priority}
                      data-dry-run-outcome={hitStep?.outcome ?? "idle"}
                      className={cn(
                        "flex flex-col gap-2.5 px-4 py-3 sm:flex-row sm:items-center sm:justify-between",
                        isSelectedPrimary && "bg-ok-bg/45",
                        isShadowed && "bg-warn-bg/35",
                        !rule.enabled && "opacity-60",
                      )}
                    >
                      <button
                        id={swimlaneId}
                        type="button"
                        onClick={() => handleInspectRule(rule)}
                        className="min-w-0 flex-1 space-y-1 rounded-xs text-left transition-colors duration-[var(--dur-instant)] hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                      >
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge tone="neutral">优先级 {rule.priority}</Badge>
                          <span className="font-semibold text-ui text-ink">
                            {rule.name}
                          </span>
                          {!rule.enabled ? (
                            <Badge tone="outline">已停用</Badge>
                          ) : null}
                          {hitStep ? (
                            <Badge
                              tone={
                                isSelectedPrimary
                                  ? "ok"
                                  : isShadowed
                                    ? "warn"
                                    : "outline"
                              }
                              title={hitStep.outcome}
                            >
                              {formatWaterfallOutcomeLabel(hitStep.outcome)}
                            </Badge>
                          ) : null}
                        </div>

                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-micro text-ink-secondary">
                          <span>范围={rule.matchScope || "*"}</span>
                          <span>协议={rule.matchProtocol || "*"}</span>
                          <span>模型={rule.matchModelGlob || "*"}</span>
                          <span className="inline-flex items-center gap-1 text-ink">
                            <ArrowRight
                              className="h-3 w-3 text-ink-muted"
                              aria-hidden="true"
                            />
                            {rule.targetNodeId || "local"}
                            {rule.targetProvider
                              ? `/${rule.targetProvider}`
                              : ""}
                            {rule.targetModel ? `:${rule.targetModel}` : ""}
                          </span>
                        </div>

                        {rule.fallbackChain.length > 0 ? (
                          <div className="flex flex-wrap items-center gap-1 text-micro text-ink-muted">
                            <span>备用渠道：</span>
                            {rule.fallbackChain.map((fb) => (
                              <Badge key={fb} tone="outline">
                                {fb}
                              </Badge>
                            ))}
                          </div>
                        ) : null}
                      </button>

                      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                        <Badge
                          tone={
                            rule.billingTier === "tier1_metered"
                              ? "warn"
                              : "neutral"
                          }
                          title={rule.billingTier}
                        >
                          {formatBillingTierLabel(rule.billingTier)}
                        </Badge>
                        <Badge
                          tone={
                            rule.spilloverPolicy === "fail_closed"
                              ? "cooldown"
                              : "outline"
                          }
                          title={rule.spilloverPolicy}
                        >
                          {formatSpilloverPolicyLabel(rule.spilloverPolicy)}
                        </Badge>
                        <Button
                          size="xs"
                          variant="outline"
                          disabled={isMutatingRoutingRule}
                          data-testid={`routing-rule-edit-${rule.ruleId}`}
                          onClick={() => openEditRuleDialog(rule)}
                        >
                          <Edit3 className="h-3 w-3" aria-hidden="true" />
                          编辑
                        </Button>
                        <Button
                          size="xs"
                          variant="danger-outline"
                          disabled={isMutatingRoutingRule}
                          data-testid={`routing-rule-delete-${rule.ruleId}`}
                          onClick={() => setPendingDeleteRule(rule)}
                        >
                          <Trash2 className="h-3 w-3" aria-hidden="true" />
                          删除
                        </Button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        </div>
      ) : (
        <MCPHubGovernanceSection virtualKeys={effectiveVirtualKeys} />
      )}

      {/* Create / Edit Proxy Key Dialog */}
      <Dialog open={vkDialogOpen} onOpenChange={setVkDialogOpen}>
        <DialogContent
          data-testid="virtual-key-dialog"
          title={editingVk ? "编辑本机代理密钥" : "创建本机代理密钥"}
          description="为外部开发工具配置独立的扣费方式、按量限额与模型访问范围。"
        >
          <div className="space-y-3.5 text-control">
            <div className="space-y-1.5">
              <label
                htmlFor="vk-form-name"
                className="block text-meta font-medium text-ink"
              >
                密钥名称
              </label>
              <Input
                id="vk-form-name"
                data-testid="vk-form-name-input"
                placeholder="例如：Claude Code 日常开发"
                value={vkName}
                onChange={(e) => setVkName(e.target.value)}
              />
              <div className="flex flex-wrap items-center gap-1.5 text-micro text-ink-muted">
                <span>快捷填入：</span>
                {QUICK_KEY_NAME_PRESETS.map((presetName) => (
                  <Button
                    key={presetName}
                    size="xs"
                    variant="ghost"
                    onClick={() => setVkName(presetName)}
                  >
                    {presetName}
                  </Button>
                ))}
              </div>
            </div>

            <div className="space-y-1.5">
              <span className="block text-meta font-medium text-ink">
                扣费方式
              </span>
              <Select
                value={vkBillingMode}
                onValueChange={(v) => setVkBillingMode(v as BillingModeChoice)}
              >
                <SelectTrigger
                  aria-label="扣费方式"
                  data-testid="vk-form-billing-select"
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="sub_only">
                    仅使用订阅额度（用尽即停）
                  </SelectItem>
                  <SelectItem value="sub_spillover">
                    订阅用尽后允许按量计费
                  </SelectItem>
                  <SelectItem value="metered_only">仅按量计费</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <div className="space-y-1.5">
              <label
                htmlFor="vk-form-budget"
                className="block text-meta font-medium text-ink"
              >
                按量费用限额（美元）
              </label>
              <Input
                id="vk-form-budget"
                type="number"
                min="0"
                step="0.01"
                disabled={vkBillingMode === "sub_only"}
                data-testid="vk-form-budget-input"
                value={vkBillingMode === "sub_only" ? "0" : vkBudgetUsdText}
                onChange={(e) => setVkBudgetUsdText(e.target.value)}
              />
              <p className="text-micro text-ink-muted">
                {vkBillingMode === "sub_only"
                  ? "当前为「仅使用订阅额度」，不会产生任何按量计费消耗。"
                  : "当前运行周期的按量计费上限（美元）；填写 0 表示不消耗按量费用。"}
              </p>
            </div>

            <div className="space-y-1.5">
              <label
                htmlFor="vk-form-models"
                className="block text-meta font-medium text-ink"
              >
                允许调用的模型（选填）
              </label>
              <Input
                id="vk-form-models"
                data-testid="vk-form-models-input"
                placeholder="留空表示全部模型；多个用逗号分隔，如 claude-*, gpt-5"
                value={vkAllowedModelsText}
                onChange={(e) => setVkAllowedModelsText(e.target.value)}
                className="font-mono"
              />
            </div>

            <div className="flex items-center justify-between gap-3 rounded-sm bg-subtle px-3 py-2.5">
              <div className="space-y-0.5">
                <div className="text-meta font-medium text-ink">
                  录制该密钥的请求报文
                </div>
                <div className="text-micro text-ink-muted">
                  开启后可在本地加密保存该密钥的请求与响应摘要，方便排查报错
                </div>
              </div>
              <Switch
                aria-label="是否录制请求"
                data-testid="vk-form-recorder-switch"
                checked={vkRecorderEnabled}
                onCheckedChange={setVkRecorderEnabled}
              />
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-line pt-3">
              <Button
                variant="outline"
                size="sm"
                onClick={() => setVkDialogOpen(false)}
              >
                取消
              </Button>
              <Button
                variant="primary"
                size="sm"
                disabled={isMutatingVirtualKey || !vkName.trim()}
                data-testid="vk-form-submit-btn"
                onClick={() => void handleSubmitVkForm()}
              >
                {isMutatingVirtualKey
                  ? "保存中…"
                  : editingVk
                    ? "保存修改"
                    : "创建密钥"}
              </Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>

      {/* Create / Edit Routing Rule Dialog */}
      <Dialog open={ruleDialogOpen} onOpenChange={setRuleDialogOpen}>
        <DialogContent
          data-testid="routing-rule-dialog"
          title={editingRule ? "编辑路由规则" : "新建路由规则"}
          description="按条件将匹配的模型请求定向到指定目标服务、渠道与扣费策略。"
        >
          <div className="space-y-3 text-control">
            <div className="grid gap-2.5 sm:grid-cols-[1fr_7rem]">
              <div className="space-y-1">
                <label
                  htmlFor="rule-form-name"
                  className="block text-meta font-medium text-ink"
                >
                  规则名称
                </label>
                <Input
                  id="rule-form-name"
                  uiSize="sm"
                  data-testid="rule-form-name-input"
                  placeholder="如：Claude 优先走订阅渠道"
                  value={ruleName}
                  onChange={(e) => setRuleName(e.target.value)}
                />
              </div>

              <div className="space-y-1">
                <label
                  htmlFor="rule-form-priority"
                  className="block text-meta font-medium text-ink"
                >
                  优先级
                </label>
                <Input
                  id="rule-form-priority"
                  type="number"
                  uiSize="sm"
                  data-testid="rule-form-priority-input"
                  value={rulePriorityText}
                  onChange={(e) => setRulePriorityText(e.target.value)}
                />
              </div>
            </div>

            <div className="grid gap-2.5 sm:grid-cols-3">
              <div className="space-y-1">
                <span className="block text-meta font-medium text-ink">
                  接口协议
                </span>
                <Select
                  value={ruleMatchProtocol}
                  onValueChange={setRuleMatchProtocol}
                >
                  <SelectTrigger
                    aria-label="匹配接口协议"
                    data-testid="rule-form-protocol-select"
                    className="h-7 w-full text-meta"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {RULE_PROTOCOL_OPTIONS.map((opt) => (
                      <SelectItem key={opt.value} value={opt.value}>
                        {opt.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1">
                <label
                  htmlFor="rule-form-model-glob"
                  className="block text-meta font-medium text-ink"
                >
                  匹配模型
                </label>
                <Input
                  id="rule-form-model-glob"
                  uiSize="sm"
                  data-testid="rule-form-model-glob-input"
                  placeholder="如 claude-* 或 *"
                  value={ruleMatchModelGlob}
                  onChange={(e) => setRuleMatchModelGlob(e.target.value)}
                  className="font-mono"
                />
              </div>

              <div className="space-y-1">
                <label
                  htmlFor="rule-form-scope"
                  className="block text-meta font-medium text-ink"
                >
                  适用范围
                </label>
                <Input
                  id="rule-form-scope"
                  uiSize="sm"
                  data-testid="rule-form-scope-input"
                  placeholder="* 表示全部"
                  value={ruleMatchScope}
                  onChange={(e) => setRuleMatchScope(e.target.value)}
                  className="font-mono"
                />
              </div>
            </div>

            <div className="grid gap-2.5 sm:grid-cols-3">
              <div className="space-y-1">
                <span className="block text-meta font-medium text-ink">
                  目标服务
                </span>
                <Select
                  value={ruleTargetNodeId}
                  onValueChange={setRuleTargetNodeId}
                >
                  <SelectTrigger
                    aria-label="目标服务"
                    data-testid="rule-form-target-node-select"
                    className="h-7 w-full text-meta"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {targetNodeOptions.map((opt) => (
                      <SelectItem key={opt.value} value={opt.value}>
                        {opt.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1">
                <label
                  htmlFor="rule-form-provider"
                  className="block text-meta font-medium text-ink"
                >
                  指定渠道（选填）
                </label>
                <Input
                  id="rule-form-provider"
                  uiSize="sm"
                  data-testid="rule-form-target-provider-input"
                  placeholder="如 claude / codex"
                  value={ruleTargetProvider}
                  onChange={(e) => setRuleTargetProvider(e.target.value)}
                  className="font-mono"
                />
              </div>

              <div className="space-y-1">
                <label
                  htmlFor="rule-form-target-model"
                  className="block text-meta font-medium text-ink"
                >
                  改写模型（选填）
                </label>
                <Input
                  id="rule-form-target-model"
                  uiSize="sm"
                  data-testid="rule-form-target-model-input"
                  placeholder="留空保持原模型"
                  value={ruleTargetModel}
                  onChange={(e) => setRuleTargetModel(e.target.value)}
                  className="font-mono"
                />
              </div>
            </div>

            <div className="space-y-1">
              <span className="block text-meta font-medium text-ink">
                扣费策略
              </span>
              <Select
                value={ruleBillingMode}
                onValueChange={(v) =>
                  setRuleBillingMode(v as BillingModeChoice)
                }
              >
                <SelectTrigger
                  aria-label="规则扣费策略"
                  data-testid="rule-form-billing-select"
                  className="h-8 w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="sub_only">
                    仅使用订阅额度（用尽即停）
                  </SelectItem>
                  <SelectItem value="sub_spillover">
                    订阅用尽后允许按量计费
                  </SelectItem>
                  <SelectItem value="metered_only">仅按量计费</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <div className="space-y-1">
              <label
                htmlFor="rule-form-fallback"
                className="block text-meta font-medium text-ink"
              >
                备用回退渠道（选填）
              </label>
              <Input
                id="rule-form-fallback"
                uiSize="sm"
                data-testid="rule-form-fallback-input"
                placeholder="多个用逗号分隔，如 claude/claude-sonnet-4-5"
                value={ruleFallbackText}
                onChange={(e) => setRuleFallbackText(e.target.value)}
                className="font-mono"
              />
            </div>

            <div className="flex items-center justify-between gap-2 rounded-sm bg-subtle px-3 py-2">
              <span className="text-meta font-medium text-ink">启用此规则</span>
              <Switch
                aria-label="启用路由规则"
                data-testid="rule-form-enabled-switch"
                checked={ruleEnabled}
                onCheckedChange={setRuleEnabled}
              />
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-line pt-3">
              <Button
                variant="outline"
                size="sm"
                onClick={() => setRuleDialogOpen(false)}
              >
                取消
              </Button>
              <Button
                variant="primary"
                size="sm"
                disabled={isMutatingRoutingRule || !ruleName.trim()}
                data-testid="rule-form-submit-btn"
                onClick={() => void handleSubmitRuleForm()}
              >
                {isMutatingRoutingRule
                  ? "保存中…"
                  : editingRule
                    ? "保存修改"
                    : "创建规则"}
              </Button>
            </div>
          </div>
        </DialogContent>
      </Dialog>

      {/* Delete Routing Rule Confirmation Dialog */}
      <Dialog
        open={pendingDeleteRule !== null}
        onOpenChange={(open) => {
          if (!open) {
            setPendingDeleteRule(null);
          }
        }}
      >
        <DialogContent
          data-testid="routing-rule-delete-dialog"
          title="确认删除路由规则？"
          description={
            pendingDeleteRule
              ? `即将删除路由规则「${pendingDeleteRule.name}」（优先级 ${pendingDeleteRule.priority}）。删除后立即生效，后续请求将按剩余规则匹配。`
              : undefined
          }
        >
          <div className="flex items-center justify-end gap-2">
            <Button
              variant="outline"
              size="sm"
              autoFocus
              onClick={() => setPendingDeleteRule(null)}
            >
              取消
            </Button>
            <Button
              variant="danger"
              size="sm"
              disabled={isMutatingRoutingRule}
              data-testid="routing-rule-delete-confirm-btn"
              onClick={() => void handleConfirmDeleteRule()}
            >
              <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
              确认删除
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
