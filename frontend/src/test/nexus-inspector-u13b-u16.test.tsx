import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactNode, useEffect, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  CPAAdminService,
  type DryRunEvaluationDTO,
  type RoutingRuleDTO,
  type UpsertVirtualKeyRequest,
  type UpsertVirtualKeyResult,
  type VirtualKeyDTO,
} from "@/bindings/system";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  type InspectorL0TraceData,
  type InspectorL1AccountData,
  type InspectorL2RouteData,
  type InspectorL3ChangePlanData,
  OmniInspector,
  resolveChangePlanMatrixOutcome,
  useInspectorStore,
} from "@/features/inspector";
import {
  FleetCompareGrid,
  type FleetCompareNodeMetric,
  type FleetTopologyNodeView,
  formatVirtualKeyBudgetSummary,
  NexusStage,
  NodesSystemCabin,
  RoutingSubkeysCabin,
  SupplyPoolCabin,
  TrafficCabin,
} from "@/features/nexus";
import { parseDryRunQuery } from "@/lib/dry-run-grammar";
import { useAdminStore } from "@/stores/admin-store";
import {
  INITIAL_GATEWAY_STATUS,
  resetFleetBridgeClient,
  resetGatewayBridgeClient,
  setGatewayBridgeClient,
  useFleetStore,
} from "@/stores/fleet-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

function wrapWithTooltip(node: ReactNode) {
  return <TooltipProvider delayDuration={0}>{node}</TooltipProvider>;
}

const SAMPLE_L3_DRIFT: InspectorL3ChangePlanData = {
  changeId: "chg-001",
  nodeId: "remote-eu",
  nodeName: "EU Edge (/v8)",
  intentKind: "update_runtime_setting",
  planHash: "sha256:9f86d081884c7d65",
  status: "persisted_drift",
  runtimeEvidence: "matched",
  persistedEvidence: "mismatched",
  readBackSummary: "persisted_drift",
  affectedAreas: ["config", "routing"],
};

const SAMPLE_L2_ROUTE: InspectorL2RouteData = {
  query: "client=vk-prod model=claude-* protocol=anthropic",
  matchedRuleId: "rule-claude-tier0",
  matchedRuleName: "Claude 订阅优先池",
  priority: 10,
  evaluation: {
    allowed: true,
    normalizedQuery:
      "client=vk-prod model=claude-* protocol=anthropic at=2026-12-29T18:00:00Z",
    client: "vk-prod",
    resolvedVirtualKeyId: "vk-prod",
    effectiveScope: "prod",
    requestedModel: "claude-*",
    effectiveProtocol: "anthropic",
    evaluatedAt: "2026-12-29T18:00:00Z",
    targetNodeId: "local",
    targetProvider: "claude",
    targetModel: "claude-sonnet-4-5",
    primaryTier: "tier0_subscription",
    effectiveTier: "tier0_subscription",
    spilloverPolicy: "fail_closed",
    spilloverDecision: "primary_tier0_admitted_fail_closed",
    spilloverTriggered: false,
    candidateWaterfall: [
      {
        stepIndex: 0,
        stepKind: "rule",
        ruleId: "rule-claude-tier0",
        ruleName: "Claude 订阅优先池",
        priority: 10,
        targetNodeId: "local",
        targetProvider: "claude",
        targetModel: "claude-sonnet-4-5",
        billingTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
        matched: true,
        selected: true,
        outcome: "selected_primary",
      },
    ],
  },
  changePlanRef: SAMPLE_L3_DRIFT,
};

const SAMPLE_L1_ACCOUNT: InspectorL1AccountData = {
  accountId: "acc-claude-01",
  displayName: "claude-pro-alpha",
  provider: "claude",
  nodeId: "local",
  plan: "Pro",
  status: "cooldown",
  usedFraction: 0.72,
  elapsedFraction: 0.55,
  paceDeltaFraction: 0.17,
  cooldownUntil: new Date(Date.now() + 95_000).toISOString(),
  sourceNamespace: "sub_auth",
  sourceRef: "acc-claude-01",
  credentialName: "claude-pro-alpha.json",
  targetNodes: [
    { nodeId: "remote-eu", name: "EU Edge", readOnlyLock: false },
    { nodeId: "remote-jp", name: "JP Edge", readOnlyLock: true },
  ],
  routeRef: SAMPLE_L2_ROUTE,
  changePlanRef: SAMPLE_L3_DRIFT,
};

function makeTrace(overrides: Partial<InspectorL0TraceData> = {}): InspectorL0TraceData {
  return {
    traceId: "trace-local-001",
    nodeId: "local",
    nodeName: "本机 :8317",
    isRemote: false,
    metadataOnly: false,
    model: "claude-sonnet-4-5",
    provider: "anthropic",
    protocol: "anthropic",
    status: 200,
    ttftMs: 310,
    totalDurationMs: 1420,
    spans: [
      { id: "gw", label: "Gateway", kind: "gateway", startMs: 0, durationMs: 40 },
      { id: "ttft", label: "TTFT", kind: "ttft", startMs: 40, durationMs: 270 },
      { id: "gen", label: "Generation", kind: "generation", startMs: 310, durationMs: 1110 },
    ],
    tokens: {
      coldInput: 800,
      cacheRead: 3200,
      cacheWrite: 200,
      output: 540,
    },
    costUsd: 0.042,
    accountRef: SAMPLE_L1_ACCOUNT,
    routeRef: SAMPLE_L2_ROUTE,
    ...overrides,
  };
}

beforeEach(() => {
  useInspectorStore.getState().resetInspectorForTest();
  useNavigationStore.getState().resetNavigationForTest();
  useFleetStore.getState().resetFleetStoreForTest();
  useAdminStore.getState().resetAdminStoreForTest();
  useWorkspaceStore.getState().resetWorkspaceForTest();
  resetGatewayBridgeClient();
  resetFleetBridgeClient();
  vi.restoreAllMocks();
});

afterEach(() => {
  resetGatewayBridgeClient();
  resetFleetBridgeClient();
});

describe("U13b · Fleet Compare Small Multiples & Strict Zero-Sum Guard", () => {
  it("renders per-node cards for mixed 24h + 6h partial + noOverlap nodes and NEVER renders a summed total dollar figure", () => {
    const nodes: FleetCompareNodeMetric[] = [
      {
        nodeId: "local",
        nodeName: "本机联邦入口",
        windowLabel: "近 24 小时 (24h)",
        coverage: "covered",
        requestsCount: "1240",
        totalTokens: "4820000",
        costUsd: 14.5,
        isRemote: false,
        metadataOnly: false,
      },
      {
        nodeId: "remote-eu",
        nodeName: "EU 远端节点",
        windowLabel: "近 6 小时 (6h partial)",
        coverage: "partial",
        requestsCount: "380",
        totalTokens: "1290000",
        costUsd: 6.25,
        isRemote: true,
        metadataOnly: true,
        readOnlyLock: true,
      },
      {
        nodeId: "remote-jp",
        nodeName: "JP 远端节点",
        windowLabel: "近 24 小时 (24h)",
        coverage: "noOverlap",
        requestsCount: null,
        totalTokens: null,
        costUsd: null,
        isRemote: true,
        metadataOnly: true,
        readOnlyLock: true,
      },
    ];

    const { container } = render(
      wrapWithTooltip(<FleetCompareGrid nodes={nodes} />),
    );

    expect(screen.getByTestId("fleet-compare-no-sum-notice")).toBeInTheDocument();
    expect(screen.getByTestId("fleet-compare-card-local")).toBeInTheDocument();
    expect(screen.getByTestId("fleet-compare-card-remote-eu")).toBeInTheDocument();
    expect(screen.getByTestId("fleet-compare-card-remote-jp")).toBeInTheDocument();

    expect(screen.getByTestId("fleet-coverage-badge-local")).toHaveTextContent("完整覆盖");
    expect(screen.getByTestId("fleet-coverage-badge-remote-eu")).toHaveTextContent("部分覆盖");
    expect(screen.getByTestId("fleet-coverage-badge-remote-jp")).toHaveTextContent("时间范围未覆盖");

    // Per-node independent costs exist for covered & partial nodes
    expect(screen.getByTestId("fleet-node-cost-local")).toHaveTextContent("$14.50");
    expect(screen.getByTestId("fleet-node-cost-remote-eu")).toHaveTextContent("$6.25");

    // noOverlap renders explicit non-overlapping notice and never substitutes $0.00
    expect(screen.getByTestId("fleet-no-overlap-remote-jp")).toBeInTheDocument();
    expect(screen.queryByTestId("fleet-node-cost-remote-jp")).not.toBeInTheDocument();

    // Critical U13b assertion: ZERO summed total dollar figure ($20.75) anywhere in DOM!
    const fullText = container.textContent ?? "";
    expect(fullText).not.toContain("$20.75");
    expect(fullText).not.toContain("20.75");
    expect(fullText).not.toContain("$0.00");

    // Exactly two dollar amounts exist in the entire DOM: the two independent per-node cards
    const dollarMatches = fullText.match(/\$\d+(?:\.\d+)?/g) ?? [];
    expect(dollarMatches).toEqual(["$14.50", "$6.25"]);
  });

  it("switches TrafficCabin cleanly across 用量与费用 | 请求明细 | 服务日志 while preserving CAP history slot", () => {
    render(
      wrapWithTooltip(
        <TrafficCabin
          defaultSubView="overview"
          capWorkspaceSlot={<div data-testid="mock-cap-10-windows">CAP 10-Window Trends</div>}
        />,
      ),
    );

    expect(screen.getByTestId("mock-cap-10-windows")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "请求明细" }));
    expect(screen.getByTestId("traffic-cap-history-slot")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "服务日志" }));
    expect(screen.getByTestId("traffic-logs-slot")).toBeInTheDocument();
    expect(screen.getByTestId("admin-logs-section")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "用量与费用" }));
    expect(screen.getByTestId("mock-cap-10-windows")).toBeInTheDocument();
  });
});

describe("U14 · Omni-Inspector 4-Level Stack, 0ms Instant Row Swap & Focus Restoration Without Unmounting Active Stream", () => {
  it("drills L0 -> L1 -> L2 -> L3, supports ↑/↓ 0ms instant swap, returns focus on Esc, and never unmounts sibling stream", () => {
    const streamLifecycle = { mounts: 0, unmounts: 0 };
    const traces = [
      makeTrace({ traceId: "trace-row-1", model: "claude-sonnet-4-5" }),
      makeTrace({ traceId: "trace-row-2", model: "gpt-5.2-codex" }),
    ];

    function ActiveStudioStreamSibling() {
      useEffect(() => {
        streamLifecycle.mounts += 1;
        return () => {
          streamLifecycle.unmounts += 1;
        };
      }, []);
      return (
        <div data-testid="active-studio-stream">
          Streaming delta tokens live...
        </div>
      );
    }

    function Harness() {
      const [rowIndex, setRowIndex] = useState(0);
      const openWithEntry = useInspectorStore((s) => s.openWithEntry);
      const replaceTopInstant = useInspectorStore((s) => s.replaceTopInstant);

      const handleStep = (direction: "prev" | "next") => {
        const nextIdx =
          direction === "next"
            ? Math.min(traces.length - 1, rowIndex + 1)
            : Math.max(0, rowIndex - 1);
        setRowIndex(nextIdx);
        const target = traces[nextIdx]!;
        replaceTopInstant({
          level: "L0",
          id: target.traceId,
          title: target.model,
          data: target,
        });
      };

      return (
        <div className="flex">
          <div>
            <ActiveStudioStreamSibling />
            <button
              id="trace-capsule-trigger"
              data-testid="trace-capsule-trigger"
              type="button"
              onClick={() =>
                openWithEntry(
                  {
                    level: "L0",
                    id: traces[0]!.traceId,
                    title: traces[0]!.model,
                    data: traces[0]!,
                  },
                  { triggerElementId: "trace-capsule-trigger" },
                )
              }
            >
              Inspect Trace Capsule
            </button>
          </div>
          <OmniInspector tier="split" onStepAdjacentRow={handleStep} />
        </div>
      );
    }

    render(wrapWithTooltip(<Harness />));

    const streamNodeBefore = screen.getByTestId("active-studio-stream");
    const triggerBtn = screen.getByTestId("trace-capsule-trigger");
    triggerBtn.focus();
    fireEvent.click(triggerBtn);

    // L0 open with push transition (160ms)
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-inspector-level",
      "L0",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-mode",
      "push",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-duration-ms",
      "160",
    );
    expect(screen.getByTestId("inspector-l0-model")).toHaveTextContent(
      "claude-sonnet-4-5",
    );

    // ArrowDown while Inspector is open -> 0ms instant swap to row 2!
    fireEvent.keyDown(window, { key: "ArrowDown" });
    expect(screen.getByTestId("inspector-l0-model")).toHaveTextContent(
      "gpt-5.2-codex",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-mode",
      "instant",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-duration-ms",
      "0",
    );

    // ArrowUp swaps back to row 1 in 0ms
    fireEvent.keyDown(window, { key: "ArrowUp" });
    expect(screen.getByTestId("inspector-l0-model")).toHaveTextContent(
      "claude-sonnet-4-5",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-duration-ms",
      "0",
    );

    // Drill L0 -> L1 -> L2 -> L3
    fireEvent.click(screen.getByTestId("inspector-drill-l1-btn"));
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-inspector-level",
      "L1",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-stack-depth",
      "2",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-mode",
      "push",
    );

    fireEvent.click(screen.getByTestId("inspector-drill-l2-btn"));
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-inspector-level",
      "L2",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-stack-depth",
      "3",
    );

    fireEvent.click(screen.getByTestId("inspector-drill-l3-btn"));
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-inspector-level",
      "L3",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-stack-depth",
      "4",
    );
    expect(screen.getByTestId("omni-inspector-breadcrumbs")).toHaveTextContent(
      "请求详情账号详情路由规则变更状态",
    );
    expect(screen.getByTestId("inspector-level-L3")).toHaveAttribute(
      "data-evidence-outcome",
      "persisted_drift",
    );
    expect(screen.getByTestId("l3-outcome-badge")).toHaveTextContent(
      "运行态与配置文件不一致",
    );

    // Pop L3 -> L2 via Alt+ArrowLeft, then L2 -> L1 -> L0 via Esc
    fireEvent.keyDown(window, { key: "ArrowLeft", altKey: true });
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-inspector-level",
      "L2",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-mode",
      "pop",
    );
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-transition-duration-ms",
      "160",
    );

    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-inspector-level",
      "L1",
    );

    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
      "data-inspector-level",
      "L0",
    );

    // Final Esc at L0 closes Inspector and restores keyboard focus to #trace-capsule-trigger!
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByTestId("omni-inspector")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(triggerBtn);

    // Sibling active Studio stream DOM node remained mounted with 0 unmounts!
    expect(screen.getByTestId("active-studio-stream")).toBe(streamNodeBefore);
    expect(streamLifecycle).toEqual({ mounts: 1, unmounts: 0 });
  });

  it("distinguishes all 4 L3 dual-evidence states and never mislabels read_failed as persisted_drift", () => {
    expect(
      resolveChangePlanMatrixOutcome({
        ...SAMPLE_L3_DRIFT,
        status: "runtime_verified",
        runtimeEvidence: "matched",
        persistedEvidence: "matched",
      }),
    ).toBe("runtime_verified");

    expect(
      resolveChangePlanMatrixOutcome({
        ...SAMPLE_L3_DRIFT,
        status: "persisted_unverified",
        runtimeEvidence: "mismatched",
        persistedEvidence: "mismatched",
      }),
    ).toBe("persisted_unverified");

    expect(
      resolveChangePlanMatrixOutcome({
        ...SAMPLE_L3_DRIFT,
        status: "persisted_drift",
        runtimeEvidence: "matched",
        persistedEvidence: "mismatched",
      }),
    ).toBe("persisted_drift");

    // Even if status string were stale, read_failed MUST never be classified as drift!
    expect(
      resolveChangePlanMatrixOutcome({
        ...SAMPLE_L3_DRIFT,
        status: "persisted_drift",
        runtimeEvidence: "matched",
        persistedEvidence: "read_failed",
      }),
    ).toBe("read_failed");
  });
});

describe("U15 · Remote Metadata-Only Boundary Makes 0 Payload Body RPC Calls", () => {
  it("renders honest Metadata-Only placeholder on remote node and makes 0 payload loader or admin log RPC calls", async () => {
    const loadTracePayload = vi.fn(async () => ({
      requestPreview: "should never be called",
      responsePreview: "should never be called",
      redactedCount: 0,
      recordedAt: "2026-12-29T18:00:00Z",
    }));
    const loadRequestLogSpy = vi.spyOn(CPAAdminService, "loadRequestLog");

    const remoteTrace = makeTrace({
      traceId: "trace-remote-eu-99",
      nodeId: "remote-eu",
      nodeName: "EU Remote (/v8)",
      isRemote: true,
      metadataOnly: true,
      localPayloadSummary: null,
    });

    useInspectorStore.getState().openWithEntry({
      level: "L0",
      id: remoteTrace.traceId,
      title: remoteTrace.model,
      data: remoteTrace,
    });

    render(
      wrapWithTooltip(
        <OmniInspector tier="split" loadTracePayload={loadTracePayload} />,
      ),
    );

    expect(
      screen.getByTestId("inspector-remote-metadata-only"),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("inspector-remote-metadata-only"),
    ).toHaveTextContent("远端服务 · 仅同步请求摘要");
    expect(loadTracePayload).toHaveBeenCalledTimes(0);
    expect(loadRequestLogSpy).toHaveBeenCalledTimes(0);

    // Contrast: inspecting a local non-metadata-only record invokes the local loader cleanly
    const localTrace = makeTrace({
      traceId: "trace-local-42",
      isRemote: false,
      metadataOnly: false,
      localPayloadSummary: null,
    });
    useInspectorStore.getState().replaceTopInstant({
      level: "L0",
      id: localTrace.traceId,
      title: localTrace.model,
      data: localTrace,
    });

    await waitFor(() => {
      expect(loadTracePayload).toHaveBeenCalledTimes(1);
    });
    expect(loadTracePayload).toHaveBeenCalledWith("trace-local-42", "local");
    expect(await screen.findByTestId("inspector-local-payload")).toBeInTheDocument();
  });
});

describe("U16 · Restricted Route Dry-Run Grammar Fuzz & Homologous RPC Delegation", () => {
  const INVALID_FUZZ_CASES: ReadonlyArray<{
    readonly label: string;
    readonly query: string;
    readonly expectedReason: string;
    readonly leakedNeedle?: string;
  }> = [
    {
      label: "unknown key",
      query: "foo=bar model=gpt-5",
      expectedReason: "unknown_key",
    },
    {
      label: "duplicate key",
      query: "model=gpt-5 model=claude-4",
      expectedReason: "duplicate_key",
    },
    {
      label: "path traversal ..",
      query: "model=../etc/passwd",
      expectedReason: "url_or_path_forbidden",
    },
    {
      label: "absolute unix path /etc/",
      query: "model=/etc/passwd",
      expectedReason: "url_or_path_forbidden",
    },
    {
      label: "windows backslash path",
      query: "model=C:\\Windows\\win.ini",
      expectedReason: "url_or_path_forbidden",
    },
    {
      label: "URL injection",
      query: "client=https://evil.example model=gpt-5",
      expectedReason: "url_or_path_forbidden",
    },
    {
      label: "quotes and shell metacharacters",
      query: 'model="gpt-5";whoami',
      expectedReason: "forbidden_metacharacter",
    },
    {
      label: "control character newline",
      query: "model=gpt-5\nclient=ok",
      expectedReason: "control_character",
    },
    {
      label: "invalid RFC3339 calendar date",
      query: "model=gpt-5 at=2026-02-30T10:00:00Z",
      expectedReason: "invalid_rfc3339",
    },
    {
      label: "sk- secret token",
      query: "client=sk-proj-supersecret999 model=gpt-5",
      expectedReason: "secret_token_forbidden",
      leakedNeedle: "sk-proj-supersecret999",
    },
    {
      label: "cpa_vk_ virtual key secret",
      query: "client=cpa_vk_deadbeef01234567 model=gpt-5",
      expectedReason: "secret_token_forbidden",
      leakedNeedle: "cpa_vk_deadbeef01234567",
    },
    {
      label: "Bearer header secret",
      query: "client=Bearer mytoken123 model=gpt-5",
      expectedReason: "secret_token_forbidden",
      leakedNeedle: "mytoken123",
    },
  ];

  it("unit-rejects every malformed, traversal, metacharacter, RFC3339, and secret fuzz vector with exact reason", () => {
    for (const tc of INVALID_FUZZ_CASES) {
      const res = parseDryRunQuery(tc.query, { requireModel: true });
      expect(res.ok, tc.label).toBe(false);
      if (!res.ok) {
        expect(res.reason, tc.label).toBe(tc.expectedReason);
        expect(res.offset).toBeGreaterThanOrEqual(0);
        if (tc.leakedNeedle) {
          expect(res.message).not.toContain(tc.leakedNeedle);
        }
      }
    }
  });

  it("intercepts malformed structured RouteDryRunBar model inputs inline with 0 backend RPCs, preserves input & cursor, and submits { client, model, protocol } without query", async () => {
    const sampleRules: RoutingRuleDTO[] = [
      {
        ruleId: "rule-10",
        name: "Anthropic 订阅主池",
        priority: 10,
        matchScope: "prod",
        matchProtocol: "anthropic",
        matchModelGlob: "claude-*",
        targetNodeId: "local",
        targetProvider: "claude",
        targetModel: "claude-sonnet-4-5",
        billingTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
        fallbackChain: ["remote-eu:claude/claude-sonnet-4-5"],
        enabled: true,
        createdAt: 1,
        updatedAt: 1,
      },
    ];
    const sampleKeys: VirtualKeyDTO[] = [
      {
        virtualKeyId: "vk-prod",
        name: "生产研发组",
        scope: "prod",
        keyHint: "cpa_vk_••••9a1f",
        primaryTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
        budgetLimitMicros: 25_000_000,
        budgetWindow: "daily",
        flightRecorderEnabled: true,
        allowedModels: ["claude-*"],
        enabled: true,
        createdAt: 1,
        updatedAt: 1,
      },
    ];

    const evalMock = vi.fn(async (spec): Promise<DryRunEvaluationDTO> => ({
      allowed: true,
      normalizedQuery: `client=${spec.client} model=${spec.model} protocol=${spec.protocol}`,
      client: spec.client || "studio-internal",
      resolvedVirtualKeyId: spec.client || "",
      effectiveScope: "prod",
      requestedModel: spec.model ?? "",
      effectiveProtocol: spec.protocol ?? "openai_chat",
      evaluatedAt: "2026-12-29T18:00:00Z",
      targetNodeId: "local",
      targetProvider: "claude",
      targetModel: "claude-sonnet-4-5",
      primaryTier: "tier0_subscription",
      effectiveTier: "tier0_subscription",
      spilloverPolicy: "fail_closed",
      spilloverDecision: "primary_tier0_admitted_fail_closed",
      spilloverTriggered: false,
      candidateWaterfall: [
        {
          stepIndex: 0,
          stepKind: "rule",
          ruleId: "rule-10",
          ruleName: "Anthropic 订阅主池",
          priority: 10,
          targetNodeId: "local",
          targetProvider: "claude",
          targetModel: "claude-sonnet-4-5",
          billingTier: "tier0_subscription",
          spilloverPolicy: "fail_closed",
          matched: true,
          selected: true,
          outcome: "selected_primary",
        },
      ],
    }));

    act(() => {
      useNavigationStore.getState().openLocalProxy("routing");
    });

    render(
      wrapWithTooltip(
        <RoutingSubkeysCabin
          rules={sampleRules}
          virtualKeys={sampleKeys}
          evaluateRouteDryRun={evalMock}
        />,
      ),
    );

    const modelInput = screen.getByTestId("dry-run-model-input") as HTMLInputElement;
    const submitBtn = screen.getByTestId("dry-run-submit-btn");

    const invalidModelVectors: ReadonlyArray<{
      readonly value: string;
      readonly expectedReason: string;
      readonly leakedNeedle?: string;
    }> = [
      { value: "", expectedReason: "empty_query" },
      { value: "../etc/passwd", expectedReason: "url_or_path_forbidden" },
      { value: "/etc/passwd", expectedReason: "url_or_path_forbidden" },
      { value: '"gpt-5";whoami', expectedReason: "forbidden_metacharacter" },
      {
        value: "sk-proj-supersecret999",
        expectedReason: "secret_token_forbidden",
        leakedNeedle: "sk-proj-supersecret999",
      },
    ];

    // Malformed model inputs are blocked inline with 0 backend RPCs while preserving input & cursor
    for (const tc of invalidModelVectors) {
      fireEvent.change(modelInput, { target: { value: tc.value } });
      const cursorPos = Math.min(4, tc.value.length);
      modelInput.setSelectionRange(cursorPos, cursorPos);
      fireEvent.click(submitBtn);

      const errBanner = screen.getByTestId("dry-run-inline-error");
      expect(errBanner).toHaveAttribute("data-error-reason", tc.expectedReason);
      expect(modelInput.value).toBe(tc.value);
      expect(modelInput.selectionStart).toBe(cursorPos);
      if (tc.leakedNeedle) {
        expect(errBanner.textContent).not.toContain(tc.leakedNeedle);
      }
      expect(evalMock).toHaveBeenCalledTimes(0);
    }

    // Select calling proxy key + enter valid model + select wire protocol -> invokes evaluateRouteDryRun({ client, model, protocol }) WITHOUT query
    fireEvent.keyDown(screen.getByTestId("dry-run-client-select"), {
      key: "Enter",
    });
    fireEvent.click(await screen.findByRole("option", { name: "生产研发组" }));

    fireEvent.change(modelInput, { target: { value: "claude-*" } });

    fireEvent.keyDown(screen.getByTestId("dry-run-protocol-select"), {
      key: "Enter",
    });
    fireEvent.click(
      await screen.findByRole("option", { name: "OpenAI Responses" }),
    );
    fireEvent.keyDown(screen.getByTestId("dry-run-protocol-select"), {
      key: "Enter",
    });
    fireEvent.click(
      await screen.findByRole("option", { name: "Anthropic Messages" }),
    );

    fireEvent.click(submitBtn);

    await waitFor(() => {
      expect(evalMock).toHaveBeenCalledTimes(1);
    });

    const submittedSpec = evalMock.mock.calls[0]![0];
    expect(submittedSpec).toEqual({
      client: "vk-prod",
      model: "claude-*",
      protocol: "anthropic",
    });
    expect("query" in submittedSpec).toBe(false);

    expect(screen.queryByTestId("dry-run-inline-error")).not.toBeInTheDocument();
    expect(screen.getByTestId("dry-run-result-summary")).toHaveTextContent(
      "允许放行",
    );
    expect(screen.getByTestId("routing-swimlane-rule-10")).toHaveAttribute(
      "data-dry-run-outcome",
      "selected_primary",
    );

    // Editing the model input immediately clears the stale "允许放行" evaluation summary
    fireEvent.change(modelInput, { target: { value: "gpt-*" } });
    expect(
      screen.queryByTestId("dry-run-result-summary"),
    ).not.toBeInTheDocument();
  });
});

describe("RoutingSubkeysCabin (本机代理) · Quickstart Copy, VirtualKey One-Time Secret & Budget Summary", () => {
  it("displays live gatewayStatus.listenAddr for quick copy, shows one-time generatedSecret banner on key creation, and formats $0 metered budget accurately", async () => {
    const writeTextSpy = vi.fn(async (_text: string) => {});
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: writeTextSpy },
    });

    const createdKey: VirtualKeyDTO = {
      virtualKeyId: "vk-new-001",
      name: "Claude Code 日常",
      scope: "default",
      keyHint: "cpa_vk_••••_123",
      primaryTier: "tier0_subscription",
      spilloverPolicy: "fail_closed",
      budgetLimitMicros: 0,
      budgetWindow: "daily",
      flightRecorderEnabled: false,
      allowedModels: [],
      enabled: true,
      createdAt: 1,
      updatedAt: 1,
    };
    const upsertVirtualKeySpy = vi.fn(
      async (req: UpsertVirtualKeyRequest): Promise<UpsertVirtualKeyResult> => ({
        virtualKey: {
          ...createdKey,
          name: req.name,
          primaryTier: req.primaryTier,
          spilloverPolicy: req.spilloverPolicy,
          budgetLimitMicros: req.budgetLimitMicros,
          allowedModels: [...req.allowedModels],
          flightRecorderEnabled: req.flightRecorderEnabled,
        },
        generatedSecret: "cpa_vk_test_secret_123",
      }),
    );

    setGatewayBridgeClient({
      isAvailable: () => true,
      getStatus: async () => ({
        ...INITIAL_GATEWAY_STATUS,
        ready: true,
        listenAddr: "127.0.0.1:19876",
      }),
      setFlightRecorderEnabled: async () => INITIAL_GATEWAY_STATUS,
      shredFlightRecorder: async () => INITIAL_GATEWAY_STATUS,
      listVirtualKeys: async () => [createdKey],
      upsertVirtualKey: upsertVirtualKeySpy,
      listRoutingRules: async () => [],
      upsertRoutingRule: async () => {
        throw new Error("unused");
      },
      deleteRoutingRule: async () => {},
      evaluateRouteDryRun: async () => {
        throw new Error("unused");
      },
    });

    act(() => {
      useFleetStore.setState({
        initialized: true,
        gatewayHostAvailable: true,
        gatewayStatus: {
          ...INITIAL_GATEWAY_STATUS,
          ready: true,
          listenAddr: "127.0.0.1:19876",
        },
      });
      useNavigationStore.getState().openLocalProxy("quickstart");
    });

    render(wrapWithTooltip(<RoutingSubkeysCabin />));

    // 1. Live gateway listenAddr is shown and one-click copyable
    expect(screen.getByTestId("proxy-quickstart-card")).toBeInTheDocument();
    expect(screen.getByTestId("proxy-listen-addr-badge")).toHaveTextContent(
      "http://127.0.0.1:19876/v1",
    );
    fireEvent.click(screen.getByTestId("proxy-copy-api-url-btn"));
    await waitFor(() => {
      expect(writeTextSpy).toHaveBeenCalledWith("http://127.0.0.1:19876/v1");
    });

    // 2. [+ 创建代理密钥] submits upsertVirtualKey and reveals the one-time full secret banner
    fireEvent.click(screen.getByTestId("create-virtual-key-btn"));
    expect(await screen.findByTestId("virtual-key-dialog")).toBeInTheDocument();
    fireEvent.change(screen.getByTestId("vk-form-name-input"), {
      target: { value: "Claude Code 日常" },
    });
    fireEvent.click(screen.getByTestId("vk-form-submit-btn"));

    await waitFor(() => {
      expect(upsertVirtualKeySpy).toHaveBeenCalledTimes(1);
      expect(
        screen.getByTestId("virtual-key-secret-banner"),
      ).toBeInTheDocument();
    });
    expect(upsertVirtualKeySpy).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "Claude Code 日常",
        primaryTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
        budgetLimitMicros: 0,
        enabled: true,
        rotateSecret: false,
      }),
    );
    expect(
      screen.getByTestId("virtual-key-generated-secret"),
    ).toHaveTextContent("cpa_vk_test_secret_123");

    fireEvent.click(screen.getByTestId("copy-generated-secret-btn"));
    await waitFor(() => {
      expect(writeTextSpy).toHaveBeenCalledWith("cpa_vk_test_secret_123");
    });

    // 3. formatVirtualKeyBudgetSummary never labels $0 metered budget as "未设限"
    const meteredZeroKey: VirtualKeyDTO = {
      ...createdKey,
      virtualKeyId: "vk-metered-zero",
      primaryTier: "tier1_metered",
      spilloverPolicy: "allow",
      budgetLimitMicros: 0,
    };
    const spilloverZeroKey: VirtualKeyDTO = {
      ...createdKey,
      virtualKeyId: "vk-spillover-zero",
      primaryTier: "tier0_subscription",
      spilloverPolicy: "allow",
      budgetLimitMicros: 0,
    };
    expect(formatVirtualKeyBudgetSummary(meteredZeroKey)).toBe(
      "按量限额 $0.00（不消耗按量）",
    );
    expect(formatVirtualKeyBudgetSummary(meteredZeroKey)).not.toContain("未设限");
    expect(formatVirtualKeyBudgetSummary(spilloverZeroKey)).toBe(
      "按量限额 $0.00（不消耗按量）",
    );
    expect(formatVirtualKeyBudgetSummary(createdKey)).toBe("仅使用订阅额度");
  });
});

describe("Nexus Cabins Smoke · Supply Pool, Nodes Server Management & Single-Level Stage", () => {
  it("renders SupplyPoolCabin with quota slot, usage shortcut, and in-place auth accounts toggle", () => {
    render(
      wrapWithTooltip(
        <SupplyPoolCabin
          quotaWorkspaceSlot={<div data-testid="mock-quota-ws">Quota</div>}
          accountsSlot={<div data-testid="mock-accounts-slot">Auth Accounts</div>}
        />,
      ),
    );

    expect(screen.getByTestId("supply-quota-workspace-slot")).toBeInTheDocument();
    expect(screen.getByTestId("mock-quota-ws")).toBeInTheDocument();
    expect(screen.getByTestId("supply-usage-shortcut-btn")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("supply-toggle-accounts-btn"));
    expect(screen.getByTestId("supply-accounts-slot")).toBeInTheDocument();
    expect(screen.getByTestId("mock-accounts-slot")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("supply-toggle-accounts-btn"));
    expect(screen.getByTestId("supply-quota-workspace-slot")).toBeInTheDocument();
  });

  it("renders NodesSystemCabin with 4-subview switcher, read-only lock pill, live local proxy static healthy dot, and collapsible server extensions", () => {
    const nodes: FleetTopologyNodeView[] = [
      {
        node: {
          nodeId: "local",
          name: "本机入口",
          kind: "local",
          baseUrl: "http://127.0.0.1:8317",
          trustZone: "loopback",
          metadataOnly: false,
          hasManagementSecret: true,
          hasInferenceSecret: true,
          knownIps: ["127.0.0.1"],
          serverVersion: "v8.1.0",
          enabled: true,
          readOnlyLock: false,
          sortOrder: 0,
          createdAt: 1,
          updatedAt: 1,
        },
        runtimeHealth: "healthy",
        inFlightCount: 0,
      },
    ];

    const { container } = render(
      wrapWithTooltip(
        <NodesSystemCabin
          gatewayStatus={{
            ...INITIAL_GATEWAY_STATUS,
            ready: true,
            listenAddr: "127.0.0.1:8317",
            modelsCount: 12,
          }}
          nodes={nodes}
          configSlot={<div data-testid="mock-config-slot">Config</div>}
          pluginsSlot={<div data-testid="mock-plugins">Plugins</div>}
        />,
      ),
    );

    expect(screen.getByTestId("nodes-cpa-connection-card")).toBeInTheDocument();
    const localCard = screen.getByTestId("node-card-local");
    expect(localCard).toHaveTextContent("127.0.0.1:8317");
    expect(
      localCard.querySelector('[data-status-state="healthy"]'),
    ).toHaveAttribute("data-status-motion", "static");
    expect(screen.getByTestId("admin-readonly-lock-btn")).toHaveTextContent(
      "只读保护中 · 解锁编辑",
    );
    expect(container.textContent).not.toContain("LegacyV0UpgradeRequired");
    expect(container.textContent).not.toContain("Metadata-Only");

    fireEvent.click(screen.getByRole("button", { name: "模型渠道" }));
    expect(screen.getByTestId("nodes-providers-subview")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "客户端密钥" }));
    expect(screen.getByTestId("nodes-client-keys-subview")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "运行设置" }));
    expect(screen.getByTestId("nodes-config-subview")).toBeInTheDocument();
    expect(screen.getByTestId("mock-config-slot")).toBeInTheDocument();
    expect(screen.getByTestId("nodes-plugins-collapse")).toHaveAttribute(
      "data-open",
      "false",
    );
    fireEvent.click(screen.getByTestId("nodes-plugins-toggle-btn"));
    expect(screen.getByTestId("nodes-plugins-collapse")).toHaveAttribute(
      "data-open",
      "true",
    );
  });

  it("switches all 4 single-level Nexus cabins cleanly via NexusStage", () => {
    render(
      wrapWithTooltip(
        <NexusStage
          trafficProps={{ capWorkspaceSlot: <div>CAP</div> }}
          supplyProps={{ quotaWorkspaceSlot: <div>Quota</div> }}
          nodesProps={{
            configSlot: <div>Config</div>,
            pluginsSlot: <div>Plugins</div>,
          }}
        />,
      ),
    );

    expect(screen.getByTestId("nexus-cabin-supply")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "用量日志" }));
    expect(screen.getByTestId("nexus-cabin-traffic")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "本机代理" }));
    expect(screen.getByTestId("nexus-cabin-routing")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "服务管理" }));
    expect(screen.getByTestId("nexus-cabin-nodes")).toBeInTheDocument();
  });
});
