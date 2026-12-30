import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatMessage } from "@/bindings/system";
import {
  AssistantMessage,
  formatEffortDegradation,
} from "@/features/chat/assistant-message";
import { ReasoningBlock } from "@/features/chat/reasoning-block";
import { UserMessage } from "@/features/chat/user-message";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";

function makeAssistant(overrides: Partial<ChatMessage>): ChatMessage {
  return {
    id: "a-1",
    seq: "1",
    role: "assistant",
    state: "completed",
    text: "已有的部分回答",
    expandedPrompt: "",
    reasoning: "",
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
    modelId: "",
    createdAt: "1795800000000",
    updatedAt: "1795800000000",
    versionIndex: 1,
    ...overrides,
  };
}

function renderReply(message: ChatMessage, isTailMessage = true) {
  return render(
    <AssistantMessage
      message={message}
      isTailMessage={isTailMessage}
      isConversationBusy={false}
      typography={{ serif: false, fontSize: 15 }}
      renderCount={1}
    />,
  );
}

describe("assistant reply notices (C12)", () => {
  beforeEach(() => {
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    useChatStore.getState().resetChatForTest();
  });

  it("marks an interrupted reply with a trailing 回复被中断 · 继续生成 line, never as completed (INV-020)", () => {
    const continueMessage = vi.fn(async (_id: string) => null);
    useChatStore.setState({ continueMessage });

    renderReply(makeAssistant({ state: "interrupted" }));
    const notice = screen.getByTestId("chat-message-interrupted-a-1");
    expect(notice).toHaveTextContent("回复被中断");
    expect(screen.queryByTestId("chat-message-failure-a-1")).toBeNull();
    // Only one continue control: the trailing line owns it.
    expect(screen.queryByTestId("chat-continue-btn-a-1")).toBeNull();

    fireEvent.click(screen.getByTestId("chat-interrupted-continue-btn-a-1"));
    expect(continueMessage).toHaveBeenCalledWith("a-1");
  });

  it("shows the interrupted line without a continue action on non-tail replies", () => {
    renderReply(makeAssistant({ state: "interrupted" }), false);
    expect(screen.getByTestId("chat-message-interrupted-a-1")).toHaveTextContent("回复被中断");
    expect(screen.queryByTestId("chat-interrupted-continue-btn-a-1")).toBeNull();
  });

  it("renders a failed reply as a danger alert with describeMessageFailure copy and 重试", () => {
    const regenerateMessage = vi.fn(async (_id: string) => null);
    useChatStore.setState({ regenerateMessage });

    renderReply(makeAssistant({ state: "failed", failure: "continuationAddedNothing" }));
    const alert = screen.getByTestId("chat-message-failure-a-1");
    expect(alert).toHaveAttribute("data-failure-kind", "continuationAddedNothing");
    expect(alert).toHaveTextContent("续写未产生新增内容");
    expect(screen.queryByTestId("chat-message-interrupted-a-1")).toBeNull();

    fireEvent.click(screen.getByTestId("chat-retry-btn-a-1"));
    expect(regenerateMessage).toHaveBeenCalledWith("a-1");
    // Tail failed reply hides duplicate bottom 重新生成 button in MessageActions.
    expect(screen.queryByTestId("chat-regenerate-btn-a-1")).toBeNull();
  });

  it("formats effort auto-adjustment in natural Chinese, shows 3-line skeleton before first token, and routes failure recovery buttons (Step 9)", () => {
    expect(
      formatEffortDegradation(
        {
          id: "att-1",
          model: "claude-sonnet-4",
          protocol: "anthropicMessages",
          requested: "high",
          applied: "medium",
          omitted: false,
          state: "completed",
          failure: "",
          status: 200,
          skipped: false,
          usage: { ...EMPTY_TOKEN_COUNTS },
          createdAt: "0",
          completedAt: "0",
        },
        "medium",
      ),
    ).toBe("已自动切换为中等思考强度");

    // 1. Pre-first-token streaming renders 3 warm skeleton bars and zero stream caret.
    const { rerender } = renderReply(
      makeAssistant({ state: "streaming", text: "", reasoning: "", modelId: "claude-sonnet-4" }),
    );
    const skel = screen.getByTestId("chat-streaming-skeleton-a-1");
    expect(skel.querySelectorAll('[data-slot="skeleton"]')).toHaveLength(3);
    expect(screen.queryByTestId("markdown-stream-caret")).toBeNull();

    // 2. Auth failure -> [前往对话设置] navigates to Settings -> Inference.
    rerender(
      <AssistantMessage
        message={makeAssistant({
          state: "failed",
          failure: "unauthorized",
          modelId: "claude-sonnet-4",
        })}
        isTailMessage={true}
        isConversationBusy={false}
        typography={{ serif: false, fontSize: 15 }}
        renderCount={2}
      />,
    );
    const authRecoveryBtn = screen.getByTestId("chat-failure-recovery-btn-a-1");
    expect(authRecoveryBtn).toHaveTextContent("前往对话设置");
    fireEvent.click(authRecoveryBtn);
    expect(useNavigationStore.getState().activeWorkspace).toBe("settings");
    expect(useNavigationStore.getState().settingsSection).toBe("inference");

    // 3. Rate-limit failure -> [查看额度] jumps to Quotas filtered by inferred provider (`claude`).
    rerender(
      <AssistantMessage
        message={makeAssistant({
          state: "failed",
          failure: "rateLimited",
          modelId: "claude-sonnet-4",
        })}
        isTailMessage={true}
        isConversationBusy={false}
        typography={{ serif: false, fontSize: 15 }}
        renderCount={3}
      />,
    );
    const quotaBtn = screen.getByTestId("chat-failure-recovery-btn-a-1");
    expect(quotaBtn).toHaveTextContent("查看额度");
    fireEvent.click(quotaBtn);
    expect(useNavigationStore.getState().activeWorkspace).toBe("quotas");
    expect(useNavigationStore.getState().quotaPresetSearch).toBe("claude");
  });

  it("tracks live thinking duration (正在思考 · Ns -> 已思考 N 秒) and renders Markdown in ReasoningBlock", () => {
    vi.useFakeTimers();
    const { rerender } = render(
      <ReasoningBlock
        testId="reasoning-live"
        reasoning="先检查 **并发边界** 与 `锁顺序`。"
        isStreaming={true}
      />,
    );

    const root = screen.getByTestId("reasoning-live");
    expect(root).toHaveTextContent("正在思考 · 1s");
    expect(root.querySelector("strong")).toHaveTextContent("并发边界");

    act(() => {
      vi.advanceTimersByTime(3000);
    });
    expect(root).toHaveTextContent("正在思考 · 3s");

    // Completing thinking folds automatically and displays `已思考 3 秒`.
    rerender(
      <ReasoningBlock
        testId="reasoning-live"
        reasoning="先检查 **并发边界** 与 `锁顺序`。"
        isStreaming={false}
      />,
    );
    expect(root).toHaveTextContent("已思考 3 秒");
    expect(screen.getByRole("button", { name: /已思考 3 秒/ })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
  });

  it("supports UserMessage Ctrl+Enter inline save & resend (with IME guard) and ContextMenu on messages", async () => {
    const editAndResendMessage = vi.fn(async () => null);
    useChatStore.setState({ editAndResendMessage });

    render(
      <UserMessage
        message={{
          ...makeAssistant({ id: "u-edit", role: "user", text: "原始问题" }),
        }}
        conversationId="conv-1"
        isConversationBusy={false}
        messageStyle="bubbles"
        typography={{ serif: false, fontSize: 15 }}
        renderCount={1}
      />,
    );

    // Bubble uses warm `bg-user-bubble` token.
    expect(
      screen.getByTestId("chat-message-u-edit").querySelector(".bg-user-bubble"),
    ).not.toBeNull();

    // Right-click opens UserMessage context menu -> click 编辑
    fireEvent.contextMenu(screen.getByText("原始问题"));
    fireEvent.click(await screen.findByTestId("chat-user-ctx-edit-u-edit"));

    const editBox = screen.getByTestId("chat-edit-textarea-u-edit");
    fireEvent.change(editBox, { target: { value: "Ctrl+Enter 修改后的问题" } });

    // IME composition Ctrl+Enter must NOT submit!
    fireEvent.keyDown(editBox, { key: "Enter", ctrlKey: true, keyCode: 229 });
    expect(editAndResendMessage).not.toHaveBeenCalled();

    // Clean Ctrl+Enter submits editAndResendMessage.
    fireEvent.keyDown(editBox, { key: "Enter", ctrlKey: true });
    expect(editAndResendMessage).toHaveBeenCalledWith("u-edit", "Ctrl+Enter 修改后的问题");
  });

  it("never leaks raw terminal state strings (e.g. 'completed') into effort resolution badge", () => {
    expect(
      formatEffortDegradation(
        {
          id: "att-1",
          model: "gpt-5-codex",
          protocol: "openai_responses",
          requested: "high",
          applied: "high",
          omitted: false,
          state: "completed",
          failure: "",
          status: 200,
          skipped: false,
          usage: { ...EMPTY_TOKEN_COUNTS },
          createdAt: "1795800000000",
          completedAt: "1795800000500",
        },
        "completed",
      ),
    ).toBeNull();

    renderReply(
      makeAssistant({
        id: "a-no-leak",
        resolution: "completed",
        attempts: [
          {
            id: "att-1",
            model: "gpt-5-codex",
            protocol: "openai_responses",
            requested: "high",
            applied: "high",
            omitted: false,
            state: "completed",
            failure: "",
            status: 200,
            skipped: false,
            usage: { ...EMPTY_TOKEN_COUNTS },
            createdAt: "1795800000000",
            completedAt: "1795800000500",
          },
        ],
      }),
    );
    expect(
      screen.queryByTestId("chat-effort-resolution-a-no-leak"),
    ).not.toBeInTheDocument();
  });
});
