import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type {
  ChatAttempt,
  ChatConversation,
  ChatMessage,
  ChatSummary,
} from "@/bindings/system";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AssistantMessage } from "@/features/chat/assistant-message";
import {
  formatLatencyMs,
  formatTps,
  hasAnyPerformance,
  MessageDetailsCard,
} from "@/features/chat/message-details-card";
import { resetWorkspaceBridgeClient, setWorkspaceBridgeClient } from "@/lib/bridge-client";
import { findForbiddenUserTerms } from "@/lib/copy";
import {
  arePerformanceEqual,
  EMPTY_TOKEN_COUNTS,
  useChatStore,
} from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

function makeAttempt(
  overrides: Partial<ChatAttempt> & Pick<ChatAttempt, "id">,
): ChatAttempt {
  return {
    model: "claude-sonnet-4",
    protocol: "anthropicMessages",
    requested: "high",
    applied: "high",
    omitted: false,
    state: "completed",
    failure: "",
    status: 200,
    skipped: false,
    usage: { ...EMPTY_TOKEN_COUNTS },
    createdAt: "1795800000000",
    completedAt: "1795800002000",
    ...overrides,
  };
}

function makeMessage(
  overrides: Partial<ChatMessage> & Pick<ChatMessage, "id">,
): ChatMessage {
  return {
    seq: "1",
    role: "assistant",
    state: "completed",
    text: "性能指标核验回答。",
    expandedPrompt: "",
    reasoning: "",
    failure: "",
    resolution: "high",
    replyTo: "u-1",
    searchStatus: "",
    searchQuery: "",
    sources: [],
    omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
    imageCount: 0,
    attempts: [],
    usage: { ...EMPTY_TOKEN_COUNTS },
    modelId: "claude-sonnet-4",
    createdAt: "1795800000000",
    updatedAt: "1795800002000",
    versionIndex: 1,
    ...overrides,
  };
}

function renderWithFastTooltip(message: ChatMessage, conversationId?: string) {
  return render(
    <TooltipProvider delayDuration={0} skipDelayDuration={0}>
      <AssistantMessage
        message={message}
        conversationId={conversationId}
        isTailMessage={true}
        isConversationBusy={message.state === "streaming"}
        typography={{ serif: false, fontSize: 15 }}
        renderCount={1}
      />
    </TooltipProvider>,
  );
}

describe("Chat TPS / TTFT performance formatting, UI rendering & store sync (Step 4A)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  it("formats latency, TPS, and fail-closed performance presence without fabricating zeros", () => {
    expect(formatLatencyMs(undefined)).toBeNull();
    expect(formatLatencyMs(-1)).toBeNull();
    expect(formatLatencyMs(-0.001)).toBeNull();
    expect(formatLatencyMs(Number.NaN)).toBeNull();
    expect(formatLatencyMs(Number.POSITIVE_INFINITY)).toBeNull();
    expect(formatLatencyMs(0)).toBe("0 ms");
    expect(formatLatencyMs(0.001)).toBe("<1 ms");
    expect(formatLatencyMs(0.99)).toBe("<1 ms");
    expect(formatLatencyMs(1)).toBe("1 ms");
    expect(formatLatencyMs(350.4)).toBe("350 ms");
    expect(formatLatencyMs(1000)).toBe("1.0 s");
    expect(formatLatencyMs(1240)).toBe("1.2 s");
    expect(formatLatencyMs(37900)).toBe("37.9 s");

    expect(formatTps(undefined)).toBeNull();
    expect(formatTps(0)).toBeNull();
    expect(formatTps(-12.5)).toBeNull();
    expect(formatTps(Number.NaN)).toBeNull();
    expect(formatTps(Number.POSITIVE_INFINITY)).toBeNull();
    expect(formatTps(51.84)).toBe("51.8 tok/s");
    expect(formatTps(100)).toBe("100.0 tok/s");

    expect(hasAnyPerformance(undefined)).toBe(false);
    expect(hasAnyPerformance({})).toBe(false);
    expect(hasAnyPerformance({ endToEndSamples: 2, generationSamples: 1 })).toBe(false);
    expect(
      hasAnyPerformance({
        durationMs: -1,
        ttftMs: Number.NaN,
        endToEndTps: 0,
        generationTps: -3,
      }),
    ).toBe(false);
    expect(hasAnyPerformance({ durationMs: 0 })).toBe(true);
    expect(hasAnyPerformance({ ttftMs: 0 })).toBe(true);
    expect(hasAnyPerformance({ ttftMs: 0.4 })).toBe(true);
    expect(hasAnyPerformance({ endToEndTps: 48.2 })).toBe(true);
    expect(hasAnyPerformance({ generationTps: 52.1 })).toBe(true);
  });

  it("renders footer pill & tooltip across full metrics, end-to-end-only, timing-only (no 0 tokens), streaming, and huge uint64 tokens", async () => {
    const user = userEvent.setup();

    // 1) Full TPS + TTFT + huge UInt64 token counts preserved without JS Number rounding
    const fullMsg = makeMessage({
      id: "m-full",
      usage: {
        ...EMPTY_TOKEN_COUNTS,
        input: "1200",
        output: "9007199254740993",
        total: "18446744073709551615",
      },
      attempts: [makeAttempt({ id: "att-1", state: "completed" })],
      performance: {
        durationMs: 37900,
        ttftMs: 1200,
        endToEndTps: 48.2,
        generationTps: 52.1,
        endToEndSamples: 1,
        generationSamples: 1,
      },
    });

    const { unmount } = renderWithFastTooltip(fullMsg);
    const fullPill = screen.getByTestId("chat-usage-summary-m-full");
    expect(fullPill).toHaveTextContent(
      "18,446,744,073,709,551,615 tokens · 48.2 tok/s",
    );
    expect(fullPill).not.toHaveTextContent("首字 1.2 s");
    expect(screen.getByTestId("chat-trace-capsule-m-full")).toHaveTextContent(
      "首字 1.2 s",
    );

    await user.hover(fullPill);
    const fullTip = await screen.findByTestId("chat-usage-tooltip-m-full");
    expect(fullTip).toHaveTextContent("Token 用量明细");
    expect(fullTip).toHaveTextContent("9,007,199,254,740,993");
    expect(fullTip).toHaveTextContent("18,446,744,073,709,551,615");
    expect(fullTip).toHaveTextContent("速度与耗时");
    expect(fullTip).toHaveTextContent("端到端速度");
    expect(fullTip).toHaveTextContent("48.2 tok/s");
    expect(fullTip).toHaveTextContent("纯生成速度");
    expect(fullTip).toHaveTextContent("52.1 tok/s");
    expect(fullTip).toHaveTextContent("首字延迟");
    expect(fullTip).toHaveTextContent("1.2 s");
    expect(fullTip).toHaveTextContent("首个成功请求的 TTFT");
    expect(fullTip).toHaveTextContent("有效请求耗时");
    expect(fullTip).toHaveTextContent("37.9 s");
    expect(fullTip).not.toHaveTextContent("基于 1 次有效请求");
    expect(findForbiddenUserTerms(fullTip.textContent ?? "")).toEqual([]);
    unmount();

    // 2) End-to-end only (no TTFT / no generationTps) + partial history sample note
    const e2eOnlyMsg = makeMessage({
      id: "m-e2e",
      state: "stopped",
      usage: { ...EMPTY_TOKEN_COUNTS, input: "3000", output: "2179", total: "5179" },
      attempts: [
        makeAttempt({ id: "att-ok", state: "completed" }),
        makeAttempt({ id: "att-stop", state: "stopped" }),
      ],
      performance: {
        durationMs: 12400,
        endToEndTps: 41.8,
        endToEndSamples: 1,
      },
    });

    const { unmount: unmountE2e } = renderWithFastTooltip(e2eOnlyMsg);
    const e2ePill = screen.getByTestId("chat-usage-summary-m-e2e");
    expect(e2ePill).toHaveTextContent("5,179 tokens · 41.8 tok/s");
    expect(e2ePill).not.toHaveTextContent("首字");

    await user.hover(e2ePill);
    const e2eTip = await screen.findByTestId("chat-usage-tooltip-m-e2e");
    expect(e2eTip).toHaveTextContent("41.8 tok/s");
    expect(e2eTip).toHaveTextContent("12.4 s");
    expect(e2eTip).not.toHaveTextContent("纯生成速度");
    expect(e2eTip).not.toHaveTextContent("首字延迟");
    expect(e2eTip).toHaveTextContent("基于 1 次有效请求");
    unmountE2e();

    // 3) Timing-only without usage: NEVER fabricates "0 tokens", and still opens details card
    const timingOnlyMsg = makeMessage({
      id: "m-timing-only",
      usage: { ...EMPTY_TOKEN_COUNTS },
      attempts: [],
      performance: {
        ttftMs: 350,
        durationMs: 920,
      },
    });

    const { unmount: unmountTiming } = renderWithFastTooltip(timingOnlyMsg);
    expect(
      screen.queryByTestId("chat-usage-summary-m-timing-only"),
    ).not.toBeInTheDocument();
    const timingCapsule = screen.getByTestId("chat-trace-capsule-m-timing-only");
    expect(timingCapsule).toHaveTextContent("首字 350 ms · 920 ms");
    expect(timingCapsule.textContent).not.toContain("0 tokens");
    await user.click(screen.getByTestId("chat-message-more-btn-m-timing-only"));
    await user.click(await screen.findByTestId("chat-attempts-toggle-m-timing-only"));
    expect(screen.getByTestId("chat-attempts-panel-m-timing-only")).toBeInTheDocument();
    expect(screen.getByTestId("chat-details-performance-m-timing-only")).toHaveTextContent(
      "首字 350 ms · 有效耗时 920 ms",
    );
    unmountTiming();

    // 4) Streaming: hides TPS numbers in pill and shows "生成中，完成后统计" inside tooltip
    const streamingMsg = makeMessage({
      id: "m-stream",
      state: "streaming",
      text: "正在流式输出中……",
      usage: { ...EMPTY_TOKEN_COUNTS, input: "500", output: "80", total: "580" },
      performance: {
        durationMs: 2000,
        ttftMs: 300,
        endToEndTps: 99.9,
        generationTps: 120.0,
        endToEndSamples: 1,
      },
    });

    const { unmount: unmountStream } = renderWithFastTooltip(streamingMsg);
    const streamPill = screen.getByTestId("chat-usage-summary-m-stream");
    expect(streamPill).toHaveTextContent("580 tokens");
    expect(streamPill).not.toHaveTextContent("tok/s");
    expect(streamPill).not.toHaveTextContent("首字");

    await user.hover(streamPill);
    const streamTip = await screen.findByTestId("chat-usage-tooltip-m-stream");
    expect(streamTip).toHaveTextContent("生成中，完成后统计");
    expect(streamTip).not.toHaveTextContent("99.9 tok/s");
    expect(streamTip).not.toHaveTextContent("速度与耗时");
    unmountStream();
  });

  it("renders MessageDetailsCard top 生成速度 row and per-attempt rows (failed retry duration-only, multi-round completed, and legacy attempt)", () => {
    const msg = makeMessage({
      id: "m-details",
      usage: { ...EMPTY_TOKEN_COUNTS, input: "2400", output: "1000", total: "3400" },
      performance: {
        durationMs: 32000,
        ttftMs: 400,
        endToEndTps: 31.3,
        generationTps: 31.6,
        endToEndSamples: 2,
        generationSamples: 2,
      },
      attempts: [
        makeAttempt({
          id: "att-fail",
          state: "failed",
          failure: "rateLimited",
          status: 429,
          usage: { ...EMPTY_TOKEN_COUNTS },
          performance: { durationMs: 350 },
        }),
        makeAttempt({
          id: "att-round-1",
          state: "completed",
          usage: { ...EMPTY_TOKEN_COUNTS, input: "800", output: "100", total: "900" },
          performance: {
            durationMs: 2000,
            ttftMs: 400,
            endToEndTps: 50.0,
            generationTps: 62.5,
            endToEndSamples: 1,
            generationSamples: 1,
          },
        }),
        makeAttempt({
          id: "att-round-2",
          state: "completed",
          usage: { ...EMPTY_TOKEN_COUNTS, input: "1600", output: "900", total: "2500" },
          performance: {
            durationMs: 30000,
            ttftMs: 0.5,
            endToEndTps: 30.0,
            generationTps: 30.0,
            endToEndSamples: 1,
            generationSamples: 1,
          },
        }),
        makeAttempt({
          id: "att-legacy",
          state: "completed",
          usage: { ...EMPTY_TOKEN_COUNTS, input: "10", output: "5", total: "15" },
          performance: undefined,
        }),
      ],
    });

    const { rerender } = render(<MessageDetailsCard message={msg} />);

    expect(screen.getByTestId("chat-details-performance-m-details")).toHaveTextContent(
      "纯生成 31.6 tok/s · 端到端 31.3 tok/s · 首字 400 ms · 有效耗时 32.0 s（基于 2 次有效请求）",
    );

    // Attempt 0: failed retry -> duration only, zero fake TPS
    const perf0 = screen.getByTestId("chat-attempt-perf-m-details-0");
    expect(perf0).toHaveTextContent("350 ms");
    expect(perf0).not.toHaveTextContent("tok/s");
    expect(perf0).not.toHaveTextContent("首字");

    // Attempt 1: completed round 1 -> duration + TTFT + generation & end-to-end TPS
    expect(screen.getByTestId("chat-attempt-perf-m-details-1")).toHaveTextContent(
      "2.0 s · 首字 400 ms · 纯生成 62.5 tok/s · 端到端 50.0 tok/s",
    );

    // Attempt 2: completed round 2 -> sub-millisecond TTFT (<1 ms)
    expect(screen.getByTestId("chat-attempt-perf-m-details-2")).toHaveTextContent(
      "30.0 s · 首字 <1 ms · 纯生成 30.0 tok/s · 端到端 30.0 tok/s",
    );

    // Attempt 3: legacy attempt without performance -> no perf span, original usage preserved
    expect(screen.queryByTestId("chat-attempt-perf-m-details-3")).toBeNull();
    expect(screen.getByTestId("chat-attempt-item-m-details-3")).toHaveTextContent(
      "输入 10 · 输出 5 · 合计 15",
    );
    expect(findForbiddenUserTerms(screen.getByTestId("chat-attempts-panel-m-details").textContent ?? "")).toEqual([]);

    // Legacy message without message.performance omits top 生成速度 row cleanly
    rerender(
      <MessageDetailsCard
        message={makeMessage({
          id: "m-legacy-only",
          attempts: [makeAttempt({ id: "att-leg", performance: undefined })],
        })}
      />,
    );
    expect(screen.queryByTestId("chat-details-performance-m-legacy-only")).toBeNull();
  });

  it("displays archived version's performance rather than active message's during readReplyVersion preview", async () => {
    const archivedV1 = makeMessage({
      id: "v-arch-1",
      text: "历史第一版回复正文",
      versionIndex: 1,
      usage: { ...EMPTY_TOKEN_COUNTS, input: "400", output: "300", total: "700" },
      performance: {
        durationMs: 10200,
        ttftMs: 2100,
        endToEndTps: 29.4,
        generationTps: 37.0,
        endToEndSamples: 1,
        generationSamples: 1,
      },
      attempts: [
        makeAttempt({
          id: "att-v1",
          usage: { ...EMPTY_TOKEN_COUNTS, input: "400", output: "300", total: "700" },
          performance: {
            durationMs: 10200,
            ttftMs: 2100,
            endToEndTps: 29.4,
            generationTps: 37.0,
            endToEndSamples: 1,
            generationSamples: 1,
          },
        }),
      ],
    });

    const activeV2 = makeMessage({
      id: "a-active-2",
      text: "当前第二版回复正文",
      versionIndex: 2,
      usage: { ...EMPTY_TOKEN_COUNTS, input: "500", output: "645", total: "1145" },
      performance: {
        durationMs: 10000,
        ttftMs: 800,
        endToEndTps: 64.5,
        generationTps: 70.1,
        endToEndSamples: 1,
        generationSamples: 1,
      },
      attempts: [
        makeAttempt({
          id: "att-v2",
          usage: { ...EMPTY_TOKEN_COUNTS, input: "500", output: "645", total: "1145" },
          performance: {
            durationMs: 10000,
            ttftMs: 800,
            endToEndTps: 64.5,
            generationTps: 70.1,
            endToEndSamples: 1,
            generationSamples: 1,
          },
        }),
      ],
      versions: {
        current: 2,
        total: 2,
        ids: ["v-arch-1", "a-active-2"],
        selectable: false,
      },
    });

    const summary = makeShellSummary({ id: "conv-perf-ver", title: "历史版本性能预览" });
    const harness = createShellHarness({ summaries: [summary] });
    harness.spies.readReplyVersion.mockResolvedValue(archivedV1);
    setWorkspaceBridgeClient(harness.client);

    act(() => {
      useChatStore.setState({
        chatHostAvailable: true,
        activeConversationId: "conv-perf-ver",
        activeSummary: summary,
        messageIds: ["a-active-2"],
        messagesById: { "a-active-2": activeV2 },
      });
    });

    renderWithFastTooltip(activeV2, "conv-perf-ver");

    // Initially shows active v2 metrics; open details panel
    const pill = screen.getByTestId("chat-usage-summary-a-active-2");
    expect(pill).toHaveTextContent("1,145 tokens · 64.5 tok/s");
    expect(
      screen.getByTestId("chat-trace-capsule-a-active-2"),
    ).toHaveTextContent("首字 800 ms");
    fireEvent.click(pill);
    expect(screen.getByTestId("chat-details-performance-a-active-2")).toHaveTextContent(
      "纯生成 70.1 tok/s · 端到端 64.5 tok/s · 首字 800 ms · 有效耗时 10.0 s",
    );

    // Step back to archived v1 -> both pill and details card display v1's performance
    fireEvent.click(screen.getByTestId("chat-reply-version-prev-a-active-2"));
    await waitFor(() => {
      expect(harness.spies.readReplyVersion).toHaveBeenCalledWith("conv-perf-ver", "v-arch-1");
      expect(screen.getByTestId("chat-usage-summary-a-active-2")).toHaveTextContent(
        "700 tokens · 29.4 tok/s",
      );
    });
    expect(screen.getByTestId("chat-usage-summary-a-active-2")).not.toHaveTextContent("64.5 tok/s");
    expect(screen.getByTestId("chat-details-performance-v-arch-1")).toHaveTextContent(
      "纯生成 37.0 tok/s · 端到端 29.4 tok/s · 首字 2.1 s · 有效耗时 10.2 s",
    );
    expect(screen.getByTestId("chat-attempt-perf-v-arch-1-0")).toHaveTextContent(
      "10.2 s · 首字 2.1 s · 纯生成 37.0 tok/s · 端到端 29.4 tok/s",
    );

    // Return to active v2 -> restores v2's performance
    fireEvent.click(screen.getByTestId("chat-reply-version-return-a-active-2"));
    await waitFor(() => {
      expect(screen.getByTestId("chat-usage-summary-a-active-2")).toHaveTextContent(
        "1,145 tokens · 64.5 tok/s",
      );
    });
  });

  it("clears stale terminal performance on continue live overlay and detects performance-only updates in areMessagesEqual / areAttemptsEqual", async () => {
    expect(
      arePerformanceEqual(
        { durationMs: 1200, ttftMs: 300, endToEndTps: 40, generationTps: 50, endToEndSamples: 1, generationSamples: 1 },
        { durationMs: 1200, ttftMs: 300, endToEndTps: 40, generationTps: 50, endToEndSamples: 1, generationSamples: 1 },
      ),
    ).toBe(true);
    expect(arePerformanceEqual(undefined, null)).toBe(true);
    expect(
      arePerformanceEqual(
        { durationMs: 1200, endToEndSamples: 1 },
        { durationMs: 1200, endToEndSamples: 2 },
      ),
    ).toBe(false);

    const summary: ChatSummary = makeShellSummary({
      id: "conv-store-perf",
      version: "2",
      title: "续写流式覆盖与性能对比",
      lastState: "stopped",
    });

    const stoppedMsg = makeMessage({
      id: "a-cont",
      state: "stopped",
      text: "第一段被停止的回复",
      usage: { ...EMPTY_TOKEN_COUNTS, input: "200", output: "110", total: "310" },
      performance: {
        durationMs: 2500,
        ttftMs: 450,
        endToEndTps: 44.0,
        generationTps: 53.7,
        endToEndSamples: 1,
        generationSamples: 1,
      },
      attempts: [
        makeAttempt({
          id: "att-1",
          state: "completed",
          usage: { ...EMPTY_TOKEN_COUNTS, input: "200", output: "110", total: "310" },
          performance: { durationMs: 2500, ttftMs: 450, endToEndTps: 44.0, generationTps: 53.7 },
        }),
      ],
    });

    let currentConv: ChatConversation = {
      systemPrompt: "",
      summary,
      messages: [stoppedMsg],
    };

    const harness = createShellHarness({ summaries: [summary] });
    harness.spies.readConversation.mockImplementation(async () => ({
      systemPrompt: currentConv.systemPrompt,
      summary: { ...currentConv.summary },
      messages: currentConv.messages.map((m) => ({
        ...m,
        usage: { ...m.usage },
        performance: m.performance ? { ...m.performance } : undefined,
        attempts: m.attempts.map((a) => ({
          ...a,
          usage: { ...a.usage },
          performance: a.performance ? { ...a.performance } : undefined,
        })),
      })),
    }));
    setWorkspaceBridgeClient(harness.client);

    act(() => {
      useChatStore.setState({
        chatHostAvailable: true,
        minAcceptedEpochRaw: "5",
        activeConversationId: "conv-store-perf",
        activeSummary: summary,
        messageIds: ["a-cont"],
        messagesById: { "a-cont": stoppedMsg },
      });
    });

    // 1) Re-selecting with identical values (fresh objects) keeps exact same message reference
    const beforeSameSelect = useChatStore.getState().messagesById["a-cont"];
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-store-perf");
    });
    expect(useChatStore.getState().messagesById["a-cont"]).toBe(beforeSameSelect);

    // 2) Message-level performance-only change is detected by areMessagesEqual
    currentConv = {
      ...currentConv,
      messages: [
        {
          ...stoppedMsg,
          performance: {
            ...stoppedMsg.performance,
            endToEndTps: 46.8,
          },
        },
      ],
    };
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-store-perf");
    });
    expect(useChatStore.getState().messagesById["a-cont"]).not.toBe(beforeSameSelect);
    expect(useChatStore.getState().messagesById["a-cont"]?.performance?.endToEndTps).toBe(46.8);

    // 3) Attempt-level performance-only change is detected by areAttemptsEqual
    const beforeAttemptPerfSelect = useChatStore.getState().messagesById["a-cont"];
    currentConv = {
      ...currentConv,
      messages: [
        {
          ...currentConv.messages[0]!,
          attempts: [
            {
              ...stoppedMsg.attempts[0]!,
              performance: {
                ...stoppedMsg.attempts[0]!.performance,
                durationMs: 2650,
              },
            },
          ],
        },
      ],
    };
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-store-perf");
    });
    expect(useChatStore.getState().messagesById["a-cont"]).not.toBe(beforeAttemptPerfSelect);
    expect(
      useChatStore.getState().messagesById["a-cont"]?.attempts[0]?.performance?.durationMs,
    ).toBe(2650);

    // 4) Live `continue` frame clears stale terminal `performance` immediately
    act(() => {
      useChatStore.getState().ingestChatEvent({
        version: "1",
        epoch: "5",
        operationId: "stream-perf-1",
        seq: "1",
        kind: "snapshot",
        payload: [
          {
            conversationId: "conv-store-perf",
            messageId: "a-cont",
            operationId: "op-continue-1",
            epoch: "5",
            version: "3",
            text: "第一段被停止的回复，正在续写第二段……",
            reasoning: "",
            usage: { ...EMPTY_TOKEN_COUNTS, input: "450", output: "130", total: "580" },
            steps: [],
          },
        ],
      });
    });

    const liveProjected = useChatStore.getState().messagesById["a-cont"]!;
    expect(liveProjected.state).toBe("streaming");
    expect(liveProjected.performance).toBeUndefined();

    // Also cleared when mergeConversationProjection overlays active live onto DB message
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-store-perf");
    });
    expect(useChatStore.getState().messagesById["a-cont"]?.performance).toBeUndefined();
  });
});
