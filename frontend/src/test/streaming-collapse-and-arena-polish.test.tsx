import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  AccountDetailDTO,
  ChatDeltaFrame,
  ChatMessage,
  Model,
  StartArenaRequest,
  StartArenaResult,
  WindowDTO,
} from "@/bindings/system";
import { OfflineMarkdown } from "@/components/markdown/offline-markdown";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { AssistantMessage } from "@/features/chat/assistant-message";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { QuotaCapsule } from "@/features/chat/quota-capsule";
import { ReasoningBlock } from "@/features/chat/reasoning-block";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { sanitizeConversationTitle } from "@/lib/title-sanitize";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness } from "./helpers/shell-harness";

function makeStreamingAssistant(overrides: Partial<ChatMessage> = {}): ChatMessage {
  return {
    id: "msg-stream-1",
    seq: "1",
    role: "assistant",
    state: "streaming",
    text: "",
    expandedPrompt: "",
    reasoning: "正在推导解构主义网格排版与流体着色器…",
    failure: "",
    resolution: "",
    replyTo: "",
    searchStatus: "",
    searchQuery: "",
    sources: [],
    omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
    imageCount: 0,
    attempts: [],
    usage: { ...EMPTY_TOKEN_COUNTS },
    modelId: "deepseek-r1",
    createdAt: "1795800000000",
    updatedAt: "1795800001000",
    versionIndex: 1,
    ...overrides,
  };
}

function makeQuotaWindow(id: string, remaining: number, resetAt: string): WindowDTO {
  return {
    id,
    title: id,
    durationSeconds: "18000",
    usedFraction: 1 - remaining,
    remainingFraction: remaining,
    resetAt,
    allowed: remaining > 0,
    limitReached: remaining <= 0,
  };
}

function makeQuotaAccount(
  accountId: string,
  displayName: string,
  overrides: Partial<AccountDetailDTO> = {},
): AccountDetailDTO {
  const future = new Date(Date.now() + 3600_000).toISOString();
  const win = makeQuotaWindow("primary", 0.8, future);
  return {
    accountId,
    displayName,
    provider: "gemini",
    reader: "plugin",
    disabled: false,
    unavailable: false,
    plan: "Pro",
    source: "live",
    fetchedAt: new Date().toISOString(),
    observedAt: new Date().toISOString(),
    isStale: false,
    fiveHour: win,
    sevenDay: null,
    windows: [win],
    metrics: [],
    credits: null,
    lastError: null,
    ...overrides,
  };
}

describe("Streaming jitter, collapse unmount, floating scroll & Arena UX regressions", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  it("1. keeps <p> DOM identity stable across streaming deltas and unmounts ReasoningBlock Markdown after collapse", async () => {
    const { container, rerender } = render(
      <OfflineMarkdown content="第一段稳定分析内容。" isStreaming />,
    );
    const firstParagraphBefore = container.querySelector("p");
    expect(firstParagraphBefore).not.toBeNull();

    rerender(
      <OfflineMarkdown
        content="第一段稳定分析内容。继续追加新的流式字符而不销毁节点。"
        isStreaming
      />,
    );
    const firstParagraphAfter = container.querySelector("p");
    // Component reference memoization ensures React updates text in-place without unmounting <p>
    expect(firstParagraphAfter).toBe(firstParagraphBefore);

    const longThinking = Array.from(
      { length: 30 },
      (_, idx) => `第 ${idx + 1} 步推理：验证虚拟列表折叠高度回收与子树卸载。`,
    ).join("\n\n");

    const view = render(
      <ReasoningBlock
        testId="reg-reasoning"
        reasoning={longThinking}
        isStreaming
      />,
    );
    const root = screen.getByTestId("reg-reasoning");
    expect(root.querySelector(".offline-markdown")).not.toBeNull();
    // Bounded internal scroll viewport + full-height toggle for >800 char reasoning
    expect(screen.getByTestId("reg-reasoning-height-toggle")).toHaveTextContent(
      "展开全高",
    );

    const toggleBtn = root.querySelector("button[aria-expanded]")!;
    expect(toggleBtn).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute("aria-expanded", "false");

    // Fallback timer (220ms) deterministically unmounts heavy OfflineMarkdown even in jsdom
    await waitFor(
      () => {
        expect(root.querySelector(".offline-markdown")).toBeNull();
      },
      { timeout: 800 },
    );
    view.unmount();
  });

  it("2. never fabricates '0 tokens' pill while streaming before real token usage arrives (INV-009)", () => {
    const { container, rerender } = render(
      <AssistantMessage
        message={makeStreamingAssistant()}
        isTailMessage
        isConversationBusy
        typography={{ serif: false, fontSize: 15 }}
        renderCount={1}
      />,
    );
    expect(container.textContent).not.toContain("0 tokens");

    rerender(
      <AssistantMessage
        message={makeStreamingAssistant({
          usage: {
            ...EMPTY_TOKEN_COUNTS,
            input: "120",
            output: "45",
            total: "165",
          },
        })}
        isTailMessage
        isConversationBusy
        typography={{ serif: false, fontSize: 15 }}
        renderCount={2}
      />,
    );
    expect(container.textContent).toContain("165 tokens");
  });

  it("3. enforces dynamic viewport max-height & overflow-y-auto overscroll-contain on Select, Dialog, and bottom Sheet", () => {
    render(
      <>
        <Select open value="m-1" onValueChange={() => {}}>
          <SelectTrigger aria-label="测试下拉">
            <SelectValue />
          </SelectTrigger>
          <SelectContent data-testid="reg-select-content">
            {Array.from({ length: 40 }, (_, i) => (
              <SelectItem key={`m-${i}`} value={`m-${i}`}>
                模型选项 {i}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Dialog open onOpenChange={() => {}}>
          <DialogContent title="长表单弹窗" data-testid="reg-dialog-content">
            <div>长表单内容</div>
          </DialogContent>
        </Dialog>

        <Sheet open onOpenChange={() => {}}>
          <SheetContent
            side="bottom"
            title="底部抽屉"
            data-testid="reg-bottom-sheet"
          >
            <div>底部内容</div>
          </SheetContent>
        </Sheet>
      </>,
    );

    const selectContent = screen.getByTestId("reg-select-content");
    expect(selectContent.className).toContain(
      "var(--radix-select-content-available-height",
    );
    const viewport = selectContent.querySelector("[data-radix-select-viewport]");
    expect(viewport).not.toBeNull();
    expect(viewport!.className).toContain("ui-select-viewport");
    expect(viewport!.className).toContain("overflow-y-auto");
    expect(viewport!.className).toContain("overscroll-contain");

    const dialogContent = screen.getByTestId("reg-dialog-content");
    expect(dialogContent.className).toContain("max-h-[calc(100dvh-2rem)]");
    expect(dialogContent.innerHTML).toContain("overflow-y-auto");
    expect(dialogContent.innerHTML).toContain("overscroll-contain");

    const bottomSheet = screen.getByTestId("reg-bottom-sheet");
    expect(bottomSheet).toHaveAttribute("data-side", "bottom");
    expect(bottomSheet.className).toContain("bottom-0");
  });

  it("4. inherits single-chat effort into Arena lanes, hides ghost single-chat controls, and provides searchable ModelSelector in lanes", async () => {
    const models: Model[] = Array.from({ length: 35 }, (_, idx) => ({
      id: idx === 0 ? "gemini-4-neon" : idx === 1 ? "qwen4-max" : `claude-sonnet-4-${idx}`,
      owned_by: idx === 0 ? "google" : idx === 1 ? "alibaba" : "anthropic",
      contextWindow: 200_000,
      max_output_tokens: 16_384,
    }));

    act(() => {
      useChatStore.setState({
        chatHostAvailable: true,
        chatInitialized: true,
        inferenceState: {
          ...useChatStore.getState().inferenceState,
          bound: true,
          models,
          modelId: "gemini-4-neon",
          effort: "xhigh",
        },
      });
      useChatStore.getState().setArenaModeEnabled(true, "qwen4-max");
    });

    // Both Arena lanes inherit "xhigh" instead of being short-circuited to "automatic"!
    expect(useChatStore.getState().arenaLaneSpecs[0].effort).toBe("xhigh");
    expect(useChatStore.getState().arenaLaneSpecs[1].effort).toBe("xhigh");

    const harness = createShellHarness({ models });
    setWorkspaceBridgeClient(harness.client);

    render(<ChatWorkspace />);

    await waitFor(() => {
      expect(screen.getAllByTestId("arena-exit-btn")).toHaveLength(1);
    });
    act(() => {
      useChatStore.setState({
        inferenceState: {
          ...useChatStore.getState().inferenceState,
          bound: true,
          models,
          modelId: "gemini-4-neon",
          effort: "xhigh",
        },
        arenaModeEnabled: false,
        arenaLaneSpecs: [
          { nodeId: "local", modelId: "", effort: "" },
          { nodeId: "local", modelId: "", effort: "" },
        ],
      });
      useChatStore.getState().setArenaModeEnabled(true, "qwen4-max");
    });

    // Both Arena lanes inherit "xhigh" instead of being short-circuited to "automatic"!
    expect(useChatStore.getState().arenaLaneSpecs[0].effort).toBe("xhigh");
    expect(useChatStore.getState().arenaLaneSpecs[1].effort).toBe("xhigh");

    // Unified single header in ChatHeader; zero duplicate arena-exit-btn; zero ghost single-chat selectors
    expect(screen.getAllByTestId("arena-exit-btn")).toHaveLength(1);
    expect(screen.queryByTestId("chat-model-picker-trigger")).toBeNull();
    expect(screen.queryByTestId("chat-effort-picker-trigger")).toBeNull();
    expect(screen.queryByTestId("chat-quota-capsule")).toBeNull();

    // Per-lane EffortSelector clearly displays "思考：超高"
    expect(screen.getByTestId("arena-effort-select-0")).toHaveTextContent(
      "思考：超高",
    );
    expect(screen.getByTestId("arena-effort-select-1")).toHaveTextContent(
      "思考：超高",
    );

    // Per-lane ModelSelector opens searchable grouped popover and switches model cleanly
    fireEvent.click(screen.getByTestId("arena-model-select-0"));
    const searchInput = await screen.findByTestId(
      "arena-lane-0-model-picker-search",
    );
    fireEvent.change(searchInput, { target: { value: "claude-sonnet-4-28" } });
    const targetOption = await screen.findByTestId(
      "arena-lane-0-model-option-claude-sonnet-4-28",
    );
    fireEvent.click(targetOption);
    expect(useChatStore.getState().arenaLaneSpecs[0].modelId).toBe(
      "claude-sonnet-4-28",
    );
  });

  it("5. avoids false red '剩余 0%' alarm in QuotaCapsule when pool has healthy available accounts or expired resetAt windows", () => {
    const future = new Date(Date.now() + 7200_000).toISOString();
    const past = new Date(Date.now() - 3600_000).toISOString();

    act(() => {
      useChatStore.setState({
        inferenceState: {
          ...useChatStore.getState().inferenceState,
          bound: true,
          modelId: "gemini-4-neon",
        },
      });
      useWorkspaceStore.setState({
        quotaSnapshot: {
          ...useWorkspaceStore.getState().quotaSnapshot,
          loaded: true,
          accounts: [
            // Backup account depleted & cooling
            makeQuotaAccount("gem-cooling", "备用号 A", {
              unavailable: true,
              fiveHour: makeQuotaWindow("primary", 0, future),
              windows: [makeQuotaWindow("primary", 0, future)],
            }),
            // Active healthy account with expired old 0% window + fresh 78% window
            makeQuotaAccount("gem-healthy", "主力号 B", {
              unavailable: false,
              fiveHour: makeQuotaWindow("primary", 0.78, future),
              windows: [
                makeQuotaWindow("stale-expired", 0, past),
                makeQuotaWindow("primary", 0.78, future),
              ],
            }),
          ],
        },
      });
    });

    render(<QuotaCapsule />);
    const capsule = screen.getByTestId("chat-quota-capsule");
    expect(capsule).toHaveTextContent("剩余 78%");
    expect(capsule.className).not.toContain("text-danger-ink");
  });

  it("6. sanitizes raw Markdown headings, bold markers, horizontal rules, and meta prefixes from conversation titles", () => {
    expect(
      sanitizeConversationTitle("## 标题概括\n**HTML自我介绍网页**"),
    ).toBe("HTML自我介绍网页");
    expect(
      sanitizeConversationTitle("**对话标题：Claude精美自我介绍**"),
    ).toBe("Claude精美自我介绍");
    expect(
      sanitizeConversationTitle("# 标题 **并发限流设计** --- # 正文"),
    ).toBe("并发限流设计");
    expect(
      sanitizeConversationTitle("**《并发编程实战》**"),
    ).toBe("《并发编程实战》");
  });

  it("7. synchronizes active remote CPA inference binding in local_federated Arena mode and projects cross-node delta frames live", async () => {
    const models: Model[] = [
      { id: "subq-savant-1.4", owned_by: "subq", contextWindow: 200_000 },
      { id: "glm-5.4", owned_by: "zhipu", contextWindow: 200_000 },
    ];
    const harness = createShellHarness({ models });
    const deltaSubs = new Map<string, (frame: ChatDeltaFrame) => void>();
    const startArenaSpy = vi.fn(
      async (req: StartArenaRequest): Promise<StartArenaResult> => ({
        arenaGroupId: "arena-remote-sync",
        lanes: [
          {
            lane: 0,
            arenaGroupId: "arena-remote-sync",
            conversationId: "conv-remote-lane-0",
            version: "1",
            messageId: "msg-remote-lane-0",
            operationId: "op-remote-lane-0",
            epoch: "7",
            nodeId: "remote-cpa-active",
            modelId: req.lanes[0]?.modelId ?? "subq-savant-1.4",
            effort: req.lanes[0]?.effort ?? "xhigh",
            streamKey: "chat:conv-remote-lane-0:op-remote-lane-0",
            watermark: {
              topologyEpoch: "1",
              nodeId: "remote-cpa-active",
              streamKey: "chat:conv-remote-lane-0:op-remote-lane-0",
              nodeEpoch: "7",
              credentialRevision: "1",
              seq: "0",
            },
          },
          {
            lane: 1,
            arenaGroupId: "arena-remote-sync",
            conversationId: "conv-remote-lane-1",
            version: "1",
            messageId: "msg-remote-lane-1",
            operationId: "op-remote-lane-1",
            epoch: "7",
            nodeId: "remote-cpa-active",
            modelId: req.lanes[1]?.modelId ?? "glm-5.4",
            effort: req.lanes[1]?.effort ?? "xhigh",
            streamKey: "chat:conv-remote-lane-1:op-remote-lane-1",
            watermark: {
              topologyEpoch: "1",
              nodeId: "remote-cpa-active",
              streamKey: "chat:conv-remote-lane-1:op-remote-lane-1",
              nodeEpoch: "7",
              credentialRevision: "1",
              seq: "0",
            },
          },
        ],
      }),
    );

    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...harness.client.chat!,
        startArena: startArenaSpy,
        watchDelta(streamKey, onFrame) {
          deltaSubs.set(streamKey, onFrame);
          return () => {
            deltaSubs.delete(streamKey);
          };
        },
      },
    });

    act(() => {
      useNavigationStore.setState({
        topologyMode: "local_federated",
        selectedRemoteNodeId: null,
      });
      useChatStore.setState({
        activeNodeId: "local",
        inferenceState: {
          ...useChatStore.getState().inferenceState,
          bound: true,
          models,
          modelId: "subq-savant-1.4",
          effort: "xhigh",
        },
      });
      useChatStore.getState().setArenaModeEnabled(true, "glm-5.4");
    });

    // Lane specs inherit active Chat connection ("") rather than hardcoding "local"
    expect(useChatStore.getState().arenaLaneSpecs[0].nodeId).toBe("");
    expect(useChatStore.getState().arenaLaneSpecs[1].nodeId).toBe("");

    render(<ChatWorkspace />);
    const input = await screen.findByLabelText("对话消息输入框");
    fireEvent.change(input, { target: { value: "你好" } });
    fireEvent.keyDown(input, { key: "Enter" });

    await waitFor(() => {
      expect(startArenaSpy).toHaveBeenCalledTimes(1);
    });
    expect(startArenaSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        prompt: "你好",
        lanes: [
          expect.objectContaining({ nodeId: "", modelId: "subq-savant-1.4" }),
          expect.objectContaining({ nodeId: "", modelId: "glm-5.4" }),
        ],
      }),
    );

    // Stream deltas stamped with remote-cpa-active (while activeNodeId is "local") MUST project live into both Arena panes!
    act(() => {
      deltaSubs.get("chat:conv-remote-lane-0:op-remote-lane-0")?.({
        watermark: {
          topologyEpoch: "1",
          nodeId: "remote-cpa-active",
          streamKey: "chat:conv-remote-lane-0:op-remote-lane-0",
          nodeEpoch: "7",
          credentialRevision: "1",
          seq: "1",
        },
        conversationId: "conv-remote-lane-0",
        messageId: "msg-remote-lane-0",
        operationId: "op-remote-lane-0",
        version: "1",
        kind: "completed",
        state: "completed",
        textDelta: "来自模型 A 的回复",
        reasoningDelta: "",
        usage: { ...EMPTY_TOKEN_COUNTS },
      });
      deltaSubs.get("chat:conv-remote-lane-1:op-remote-lane-1")?.({
        watermark: {
          topologyEpoch: "1",
          nodeId: "remote-cpa-active",
          streamKey: "chat:conv-remote-lane-1:op-remote-lane-1",
          nodeEpoch: "7",
          credentialRevision: "1",
          seq: "1",
        },
        conversationId: "conv-remote-lane-1",
        messageId: "msg-remote-lane-1",
        operationId: "op-remote-lane-1",
        version: "1",
        kind: "completed",
        state: "completed",
        textDelta: "来自模型 B 的回复",
        reasoningDelta: "",
        usage: { ...EMPTY_TOKEN_COUNTS },
      });
      useChatStore.getState().flushChatDeltaBatch();
    });

    expect(await screen.findByText("来自模型 A 的回复")).toBeInTheDocument();
    expect(await screen.findByText("来自模型 B 的回复")).toBeInTheDocument();
  });
});
