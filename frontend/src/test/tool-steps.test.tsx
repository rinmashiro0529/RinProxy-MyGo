import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  ChatConversation,
  ChatMessage,
  ChatSummary,
  ChatToolStep,
  WebSearchConfigDTO,
} from "@/bindings/system";
import { AssistantMessage } from "@/features/chat/assistant-message";
import { ChatComposer } from "@/features/chat/composer";
import {
  formatToolStepsCostSummary,
  MessageDetailsCard,
} from "@/features/chat/message-details-card";
import {
  describeStepFailureReason,
  ToolSteps,
} from "@/features/chat/tool-steps";
import { WebSection } from "@/features/settings/web-section";
import {
  resetWebSearchBridgeClient,
  resetWorkspaceBridgeClient,
  setWebSearchBridgeClient,
  setWorkspaceBridgeClient,
  type WebSearchBridgePort,
} from "@/lib/bridge-client";
import { findForbiddenUserTerms } from "@/lib/copy";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

const JARGON_TERM_PATTERN = /\b(?:http|json|sse|api|provider|fallback)\b/i;

function makeStep(
  overrides: Partial<ChatToolStep> & Pick<ChatToolStep, "id" | "kind">,
): ChatToolStep {
  return {
    hostOrQuerySummary: "",
    provider: "exa",
    status: "done",
    reason: "completed",
    sourceCount: 0,
    chars: 0,
    elapsedMs: 320,
    costMicros: null,
    ...overrides,
  };
}

function makeAssistantMessage(overrides: Partial<ChatMessage> = {}): ChatMessage {
  return {
    id: "a-step-1",
    seq: "1",
    role: "assistant",
    state: "completed",
    text: "基于多步检索与网页阅读生成的回答。",
    expandedPrompt: "",
    reasoning: "",
    failure: "",
    resolution: "",
    replyTo: "u-1",
    searchStatus: "searchCompleted",
    searchQuery: "",
    sources: [],
    omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
    imageCount: 0,
    attempts: [],
    usage: { ...EMPTY_TOKEN_COUNTS, input: "1500", output: "240", total: "1740" },
    modelId: "claude-sonnet-4",
    createdAt: "1795800000000",
    updatedAt: "1795800001000",
    versionIndex: 1,
    ...overrides,
  };
}

describe("Stage C3: ToolSteps timeline, live step projection, details cost & composer mode", () => {
  beforeEach(() => {
    resetWebSearchBridgeClient();
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useToastStore.getState().resetToastsForTest();
  });

  afterEach(() => {
    resetWebSearchBridgeClient();
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useToastStore.getState().resetToastsForTest();
  });

  it("expands by default while streaming, shows running + finished step metadata, and announces only newly started steps via aria-live=polite", () => {
    const step1Running = makeStep({
      id: "tool-1-1",
      kind: "search",
      hostOrQuerySummary: "Go 1.27 调度器改进",
      provider: "exa",
      status: "running",
      reason: "",
      elapsedMs: 0,
    });

    const { rerender } = render(
      <ToolSteps messageId="m-live" steps={[step1Running]} isStreaming={true} />,
    );

    const container = screen.getByTestId("chat-tool-steps-m-live");
    const triggerBtn = container.querySelector("button[aria-expanded]") as HTMLButtonElement;
    expect(triggerBtn).toHaveAttribute("aria-expanded", "true");
    expect(container).toHaveTextContent("正在搜索：Go 1.27 调度器改进");
    expect(container).toHaveTextContent("进行中");

    const announcer = screen.getByTestId("chat-tool-steps-m-live-announcer");
    expect(announcer).toHaveAttribute("aria-live", "polite");
    expect(announcer).toHaveTextContent("正在搜索：Go 1.27 调度器改进");

    // Re-rendering with the same running step (e.g. reasoning/usage tick) does NOT re-spam or alter announcement
    rerender(
      <ToolSteps
        messageId="m-live"
        steps={[{ ...step1Running }]}
        isStreaming={true}
      />,
    );
    expect(announcer).toHaveTextContent("正在搜索：Go 1.27 调度器改进");

    // Step 1 finishes and Step 2 (fetch) begins -> announces ONLY the newly started fetch step
    const step1Done = makeStep({
      id: "tool-1-1",
      kind: "search",
      hostOrQuerySummary: "Go 1.27 调度器改进",
      provider: "exa",
      status: "done",
      reason: "completed",
      sourceCount: 5,
      elapsedMs: 640,
    });
    const step2Running = makeStep({
      id: "tool-2-1",
      kind: "fetch",
      hostOrQuerySummary: "docs.example.com",
      provider: "corefetch",
      status: "running",
      reason: "",
      elapsedMs: 0,
    });

    rerender(
      <ToolSteps
        messageId="m-live"
        steps={[step1Done, step2Running]}
        isStreaming={true}
      />,
    );

    expect(announcer).toHaveTextContent("正在阅读：docs.example.com");
    expect(screen.getByTestId("chat-tool-steps-m-live-item-tool-1-1")).toHaveTextContent(
      "搜索：Go 1.27 调度器改进",
    );
    expect(screen.getByTestId("chat-tool-steps-m-live-item-tool-1-1")).toHaveTextContent(
      "5 条来源",
    );
    expect(screen.getByTestId("chat-tool-steps-m-live-item-tool-1-1")).toHaveTextContent(
      "640 ms",
    );
    expect(screen.getByTestId("chat-tool-steps-m-live-item-tool-2-1")).toHaveTextContent(
      "正在阅读：docs.example.com",
    );

    // Stream completes -> automatically collapses into concise 1-line summary and clears live announcer
    const step2Done = makeStep({
      id: "tool-2-1",
      kind: "fetch",
      hostOrQuerySummary: "docs.example.com",
      provider: "corefetch",
      status: "done",
      reason: "completed",
      sourceCount: 1,
      chars: 2480,
      elapsedMs: 1160,
    });

    rerender(
      <ToolSteps
        messageId="m-live"
        steps={[step1Done, step2Done]}
        isStreaming={false}
      />,
    );

    expect(triggerBtn).toHaveAttribute("aria-expanded", "false");
    expect(announcer).toHaveTextContent("");
    expect(triggerBtn).toHaveTextContent("搜索 1 次 · 阅读 1 个网页 · 1.8 s");
    const liveCollapse = screen
      .getByTestId("chat-tool-steps-m-live-list")
      .closest("[data-collapse-grid]");
    expect(liveCollapse).toHaveAttribute("data-open", "false");
    expect(liveCollapse).toHaveAttribute("aria-hidden", "true");
  });

  it("collapses by default when completed, omits non-occurring step types in summary, and toggles via keyboard Enter and Space", async () => {
    const user = userEvent.setup();
    const steps: ChatToolStep[] = [
      makeStep({
        id: "s-1",
        kind: "search",
        hostOrQuerySummary: "SQLite WAL 并发读",
        sourceCount: 4,
        elapsedMs: 1200,
      }),
      makeStep({
        id: "s-2",
        kind: "search",
        hostOrQuerySummary: "SQLite busy_timeout",
        sourceCount: 3,
        elapsedMs: 1100,
      }),
      makeStep({
        id: "f-1",
        kind: "fetch",
        hostOrQuerySummary: "sqlite.org",
        provider: "corefetch",
        sourceCount: 1,
        chars: 3200,
        elapsedMs: 1500,
      }),
    ];

    const { rerender } = render(
      <ToolSteps messageId="m-done" steps={steps} isStreaming={false} />,
    );

    const root = screen.getByTestId("chat-tool-steps-m-done");
    const triggerBtn = root.querySelector("button[aria-expanded]") as HTMLButtonElement;
    expect(triggerBtn).toHaveAttribute("aria-expanded", "false");
    expect(triggerBtn).toHaveTextContent("搜索 2 次 · 阅读 1 个网页 · 3.8 s");

    // Focus and press Enter via userEvent -> expands details once
    triggerBtn.focus();
    await user.keyboard("{Enter}");
    expect(triggerBtn).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("chat-tool-steps-m-done-list")).toBeInTheDocument();
    expect(screen.getByTestId("chat-tool-steps-m-done-item-f-1")).toHaveTextContent(
      "3,200 字符",
    );

    // Press Space via userEvent -> collapses details once
    await user.keyboard(" ");
    expect(triggerBtn).toHaveAttribute("aria-expanded", "false");
    const doneCollapse = screen
      .getByTestId("chat-tool-steps-m-done-list")
      .closest("[data-collapse-grid]");
    expect(doneCollapse).toHaveAttribute("data-open", "false");
    expect(doneCollapse).toHaveAttribute("aria-hidden", "true");

    // Direct fireEvent.keyDown Enter & Space also work cleanly
    fireEvent.keyDown(triggerBtn, { key: "Enter" });
    expect(triggerBtn).toHaveAttribute("aria-expanded", "true");
    fireEvent.keyDown(triggerBtn, { key: " " });
    expect(triggerBtn).toHaveAttribute("aria-expanded", "false");

    // Search-only timeline omits "阅读" completely
    rerender(
      <ToolSteps
        messageId="m-done"
        steps={[steps[0]!]}
        isStreaming={false}
      />,
    );
    expect(triggerBtn).toHaveTextContent("搜索 1 次 · 1.2 s");
    expect(triggerBtn.textContent).not.toContain("阅读");
  });

  it("renders failed and degraded steps with friendly Chinese copy and zero forbidden/implementation terms", () => {
    const allReasons = [
      "notConfigured",
      "keyRejected",
      "outOfCredits",
      "rateLimited",
      "unavailable",
      "blocked",
      "invalidRequest",
      "timeout",
      "failed",
      "unknownFutureReason",
    ];
    for (const reason of allReasons) {
      const copy = describeStepFailureReason("search", reason);
      expect(findForbiddenUserTerms(copy), `reason=${reason}`).toEqual([]);
      expect(copy).not.toMatch(JARGON_TERM_PATTERN);
    }

    const mixedSteps: ChatToolStep[] = [
      makeStep({
        id: "fallback-1",
        kind: "fallback",
        provider: "",
        status: "done",
        reason: "toolsUnsupported",
        elapsedMs: 0,
      }),
      makeStep({
        id: "search-0",
        kind: "search",
        hostOrQuerySummary: "Rust async trait",
        provider: "serpAPI",
        status: "failed",
        reason: "rateLimited",
        elapsedMs: 210,
      }),
      makeStep({
        id: "fetch-0",
        kind: "fetch",
        hostOrQuerySummary: "blog.rust-lang.org",
        provider: "corefetch",
        status: "failed",
        reason: "blocked",
        elapsedMs: 90,
      }),
    ];

    const { container } = render(
      <ToolSteps messageId="m-deg" steps={mixedSteps} isStreaming={false} />,
    );

    const triggerBtn = container.querySelector("button[aria-expanded]") as HTMLButtonElement;
    fireEvent.click(triggerBtn);

    const fullText = container.textContent ?? "";
    expect(fullText).toContain("当前模型不支持多步工具调用，已自动切换为快速联网");
    expect(fullText).toContain("请求触发限流");
    expect(fullText).toContain("受安全策略限制已跳过");
    expect(findForbiddenUserTerms(fullText)).toEqual([]);
    expect(fullText).not.toMatch(JARGON_TERM_PATTERN);
  });

  it("places ToolSteps above MessageSources in AssistantMessage and switches steps with reply versions", async () => {
    const v1Message = makeAssistantMessage({
      id: "v-1",
      text: "第一版回复",
      sources: [{ id: 1, title: "Go Blog", url: "https://go.dev/blog", snippet: "v1" }],
      toolSteps: [
        makeStep({
          id: "v1-s1",
          kind: "search",
          hostOrQuerySummary: "Go 第一版检索",
          sourceCount: 2,
          elapsedMs: 500,
        }),
        makeStep({
          id: "v1-f1",
          kind: "fetch",
          hostOrQuerySummary: "go.dev",
          chars: 1800,
          elapsedMs: 900,
        }),
      ],
    });

    const activeMessage = makeAssistantMessage({
      id: "a-ver",
      text: "第二版当前回复",
      versionIndex: 2,
      sources: [{ id: 1, title: "SQLite Docs", url: "https://sqlite.org", snippet: "v2" }],
      toolSteps: [
        makeStep({
          id: "v2-s1",
          kind: "search",
          hostOrQuerySummary: "SQLite 第二版检索",
          sourceCount: 3,
          elapsedMs: 420,
        }),
      ],
      versions: {
        current: 2,
        total: 2,
        ids: ["v-1", "a-ver"],
        selectable: false,
      },
    });

    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-v", title: "版本切换测试" })],
    });
    harness.spies.readReplyVersion.mockResolvedValue(v1Message);
    setWorkspaceBridgeClient(harness.client);

    act(() => {
      useChatStore.setState({
        chatHostAvailable: true,
        activeConversationId: "conv-v",
        activeSummary: makeShellSummary({ id: "conv-v", title: "版本切换测试" }),
        messageIds: ["a-ver"],
        messagesById: { "a-ver": activeMessage },
      });
    });

    render(
      <AssistantMessage
        message={activeMessage}
        conversationId="conv-v"
        isTailMessage={false}
        isConversationBusy={false}
        typography={{ serif: false, fontSize: 15 }}
        renderCount={1}
      />,
    );

    const stepsEl = screen.getByTestId("chat-tool-steps-a-ver");
    const sourcesEl = screen.getByTestId("chat-search-status-a-ver");
    // ToolSteps must appear BEFORE MessageSources in DOM order
    expect(
      Boolean(stepsEl.compareDocumentPosition(sourcesEl) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
    expect(stepsEl).toHaveTextContent("搜索 1 次 · 420 ms");

    // Preview version 1 (1/2) -> ToolSteps switches to v1's 2 steps immediately
    fireEvent.click(screen.getByTestId("chat-reply-version-prev-a-ver"));
    await waitFor(() => {
      expect(harness.spies.readReplyVersion).toHaveBeenCalledWith("conv-v", "v-1");
      expect(screen.getByTestId("chat-tool-steps-a-ver")).toHaveTextContent(
        "搜索 1 次 · 阅读 1 个网页 · 1.4 s",
      );
    });

    const v1Trigger = screen
      .getByTestId("chat-tool-steps-a-ver")
      .querySelector("button[aria-expanded]") as HTMLButtonElement;
    fireEvent.click(v1Trigger);
    expect(screen.getByTestId("chat-tool-steps-a-ver-item-v1-s1")).toHaveTextContent(
      "搜索：Go 第一版检索",
    );

    // Return to active version -> ToolSteps switches back to v2's steps
    fireEvent.click(screen.getByTestId("chat-reply-version-return-a-ver"));
    await waitFor(() => {
      expect(screen.getByTestId("chat-tool-steps-a-ver")).toHaveTextContent(
        "搜索 1 次 · 420 ms",
      );
    });
  });

  it("re-renders on pure live.steps frames while text is empty without triggering spurious readConversation DB reads", async () => {
    const summary: ChatSummary = makeShellSummary({
      id: "conv-live-steps",
      version: "2",
      title: "纯步骤流式帧",
      lastState: "streaming",
      webSearch: true,
    });
    const initialMsg = makeAssistantMessage({
      id: "a-live",
      state: "streaming",
      text: "",
      reasoning: "",
      searchStatus: "",
      usage: { ...EMPTY_TOKEN_COUNTS },
      toolSteps: undefined,
    });

    const harness = createShellHarness({ summaries: [summary] });
    const convData: ChatConversation = {
      systemPrompt: "",
      summary,
      messages: [initialMsg],
    };
    harness.spies.readConversation.mockResolvedValue(convData);
    setWorkspaceBridgeClient(harness.client);

    act(() => {
      useChatStore.setState({
        chatHostAvailable: true,
        minAcceptedEpochRaw: "5",
        activeConversationId: "conv-live-steps",
        activeSummary: summary,
        messageIds: ["a-live"],
        messagesById: { "a-live": initialMsg },
      });
    });

    function LiveAssistantHarness() {
      const msg = useChatStore((s) => s.messagesById["a-live"]);
      if (!msg) {
        return null;
      }
      return (
        <AssistantMessage
          message={msg}
          conversationId="conv-live-steps"
          isTailMessage={true}
          isConversationBusy={true}
          typography={{ serif: false, fontSize: 15 }}
          renderCount={1}
        />
      );
    }

    render(<LiveAssistantHarness />);
    expect(screen.queryByTestId("chat-tool-steps-a-live")).toBeNull();
    harness.spies.readConversation.mockClear();

    // Frame 1: empty text + empty usage, ONLY a running search step
    act(() => {
      useChatStore.getState().ingestChatEvent({
        version: "1",
        epoch: "5",
        operationId: "stream-1",
        seq: "1",
        kind: "snapshot",
        payload: [
          {
            conversationId: "conv-live-steps",
            messageId: "a-live",
            operationId: "op-live-1",
            epoch: "5",
            version: "2",
            text: "",
            reasoning: "",
            usage: { ...EMPTY_TOKEN_COUNTS },
            steps: [
              {
                id: "tool-1-1",
                kind: "search",
                hostOrQuerySummary: "CPA Agent 模式设计",
                provider: "exa",
                status: "running",
                reason: "",
                sourceCount: 0,
                chars: 0,
                elapsedMs: 0,
                costMicros: null,
              },
            ],
          },
        ],
      });
    });

    expect(screen.getByTestId("chat-tool-steps-a-live")).toHaveTextContent(
      "正在搜索：CPA Agent 模式设计",
    );
    expect(harness.spies.readConversation).not.toHaveBeenCalled();

    // Frame 2: version bumps ("2" -> "3") on tool checkpoint while text is STILL empty, step finishes & lastInputTokens updates
    act(() => {
      useChatStore.getState().ingestChatEvent({
        version: "1",
        epoch: "5",
        operationId: "stream-1",
        seq: "2",
        kind: "snapshot",
        payload: [
          {
            conversationId: "conv-live-steps",
            messageId: "a-live",
            operationId: "op-live-1",
            epoch: "5",
            version: "3",
            text: "",
            reasoning: "",
            usage: { ...EMPTY_TOKEN_COUNTS, input: "600", output: "30", total: "630" },
            lastInputTokens: "600",
            steps: [
              {
                id: "tool-1-1",
                kind: "search",
                hostOrQuerySummary: "CPA Agent 模式设计",
                provider: "exa",
                status: "done",
                reason: "completed",
                sourceCount: 6,
                chars: 980,
                elapsedMs: 450,
                costMicros: 5000,
              },
            ],
          },
        ],
      });
    });

    expect(screen.getByTestId("chat-tool-steps-a-live-item-tool-1-1")).toHaveTextContent(
      "6 条来源",
    );
    expect(screen.getByTestId("chat-tool-steps-a-live-item-tool-1-1")).toHaveTextContent(
      "450 ms",
    );
    expect(useChatStore.getState().messagesById["a-live"]?.lastInputTokens).toBe("600");
    // Empty text + non-empty live.steps MUST NOT trigger whole-conversation DB re-read!
    expect(harness.spies.readConversation).not.toHaveBeenCalled();

    // Secondary overlay: selectConversation merges live.steps + live.lastInputTokens over DB message
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-live-steps");
    });
    const projected = useChatStore.getState().messagesById["a-live"]!;
    expect(projected.toolSteps).toHaveLength(1);
    expect(projected.toolSteps![0]!.sourceCount).toBe(6);
    expect(projected.lastInputTokens).toBe("600");
  });

  it("formats nullable tool step costs in MessageDetailsCard (all unknown never shows $0, partial known, all known)", () => {
    const unknownSteps: ChatToolStep[] = [
      makeStep({ id: "u-1", kind: "search", elapsedMs: 400, costMicros: null }),
      makeStep({ id: "u-2", kind: "fetch", elapsedMs: 800, costMicros: null }),
    ];
    expect(formatToolStepsCostSummary(unknownSteps)).toBe("费用未知");

    const partialSteps: ChatToolStep[] = [
      makeStep({ id: "p-1", kind: "search", elapsedMs: 500, costMicros: 7000 }),
      makeStep({ id: "p-2", kind: "fetch", elapsedMs: 700, costMicros: null }),
    ];
    expect(formatToolStepsCostSummary(partialSteps)).toBe("已记录 $0.007（含未知项）");

    const knownSteps: ChatToolStep[] = [
      makeStep({ id: "k-1", kind: "search", elapsedMs: 450, costMicros: 5000 }),
      makeStep({ id: "k-2", kind: "fetch", elapsedMs: 550, costMicros: 3000 }),
    ];
    expect(formatToolStepsCostSummary(knownSteps)).toBe("$0.008");

    const { rerender } = render(
      <MessageDetailsCard
        message={makeAssistantMessage({ id: "m-cost", toolSteps: unknownSteps })}
      />,
    );
    const row = screen.getByTestId("chat-details-websearch-m-cost");
    expect(row).toHaveTextContent("2 步 · 1.2 s · 费用未知");
    expect(row.textContent).not.toContain("$0");

    rerender(
      <MessageDetailsCard
        message={makeAssistantMessage({ id: "m-cost", toolSteps: partialSteps })}
      />,
    );
    expect(screen.getByTestId("chat-details-websearch-m-cost")).toHaveTextContent(
      "2 步 · 1.2 s · 已记录 $0.007（含未知项）",
    );

    rerender(
      <MessageDetailsCard
        message={makeAssistantMessage({ id: "m-cost", toolSteps: knownSteps })}
      />,
    );
    expect(screen.getByTestId("chat-details-websearch-m-cost")).toHaveTextContent(
      "2 步 · 1.0 s · $0.008",
    );
  });

  it("reflects global quick/agent webSearchMode on Composer web search toggle and syncs when WebSection saves config", async () => {
    let savedCfg: WebSearchConfigDTO = {
      revision: "1",
      mode: "quick",
      maxRounds: 6,
      searchChain: ["exa"],
      fetchChain: ["corefetch"],
      configured: true,
    };
    const webPort: WebSearchBridgePort = {
      isAvailable: () => true,
      getConfig: vi.fn(async () => ({ ...savedCfg })),
      saveConfig: vi.fn(async (req) => {
        savedCfg = {
          revision: "2",
          mode: req.mode,
          maxRounds: req.maxRounds,
          searchChain: [...req.searchChain],
          fetchChain: [...req.fetchChain],
          configured: true,
        };
        return { ...savedCfg };
      }),
      listProviders: vi.fn(async () => [
        {
          id: "exa",
          displayName: "Exa",
          capabilities: ["search", "fetch"],
          needsKey: true,
          supportsRecency: true,
          legacyV1: true,
          status: "configured",
          hint: "••••1234",
          cooldownUntil: 0,
        },
        {
          id: "corefetch",
          displayName: "Core Fetch",
          capabilities: ["fetch"],
          needsKey: false,
          supportsRecency: false,
          legacyV1: false,
          status: "configured",
          hint: "",
          cooldownUntil: 0,
        },
      ]),
      promptKey: vi.fn(async () => ({ cancelled: true, handleId: "", hint: "" })),
      saveKey: vi.fn(),
      clearKey: vi.fn(),
      testProvider: vi.fn(),
    };
    setWebSearchBridgeClient(webPort);

    act(() => {
      useChatStore.setState({ chatHostAvailable: true });
    });

    render(
      <div>
        <ChatComposer onSend={() => {}} />
        <WebSection />
      </div>,
    );

    const toggle = screen.getByTestId("chat-composer-websearch-toggle");
    // 1. Disabled pending state
    expect(toggle).toHaveAttribute("aria-label", "开启联网搜索");

    // 2. Enable pendingNewWebSearch -> reflects quick mode
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-label", "联网搜索已开启（快速模式）");

    // 3. Switch mode to agent in WebSection and save -> Composer reflects 智能模式 immediately
    await screen.findByTestId("websearch-provider-row-corefetch");
    fireEvent.click(screen.getByTestId("websearch-mode-agent"));
    fireEvent.click(screen.getByTestId("websearch-save-config-btn"));

    await waitFor(() => {
      expect(useChatStore.getState().webSearchMode).toBe("agent");
      expect(toggle).toHaveAttribute("aria-label", "联网搜索已开启（智能模式）");
    });

    // 4. Active conversation CAS state also reflects 智能模式 / 开启联网搜索
    act(() => {
      useChatStore.setState({
        activeConversationId: "conv-cas",
        activeSummary: makeShellSummary({ id: "conv-cas", title: "CAS 会话", webSearch: true }),
      });
    });
    expect(toggle).toHaveAttribute("aria-label", "联网搜索已开启（智能模式）");

    act(() => {
      useChatStore.setState({
        activeSummary: makeShellSummary({ id: "conv-cas", title: "CAS 会话", webSearch: false }),
      });
    });
    expect(toggle).toHaveAttribute("aria-label", "开启联网搜索");
    expect(toggle).toHaveAttribute("title", "开启联网搜索（智能模式）");
  });
});
