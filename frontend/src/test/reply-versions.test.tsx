import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatConversation, ChatMessage, Scope } from "@/bindings/system";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { resetWorkspaceBridgeClient, setWorkspaceBridgeClient } from "@/lib/bridge-client";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { usePreviewStore } from "@/stores/preview-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

function makeMessage(
  overrides: Partial<ChatMessage> & Pick<ChatMessage, "id" | "seq" | "role" | "text">,
): ChatMessage {
  return {
    state: "completed",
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
    modelId: "gpt-5-codex",
    createdAt: "1795800000000",
    updatedAt: "1795800000000",
    versionIndex: 1,
    ...overrides,
  };
}

describe("Reply versions & universal web-search toggle (P2-5 / CHAT-09)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
  });

  it("switches selectable tail reply versions via ‹ 2/3 › buttons and Alt+ArrowLeft/Right (with IME guard)", async () => {
    const versionTexts: Record<string, string> = {
      "v-1": "第一版回答内容",
      "a-tail": "第二版当前回答内容",
      "v-3": "第三版备选回答内容",
    };
    const orderedIds = ["v-1", "a-tail", "v-3"];
    let activeVersionIdx = 1; // 0-based -> 2/3 ("a-tail")
    let convVersion = "4";

    const buildConversation = (): ChatConversation => {
      const activeId = orderedIds[activeVersionIdx]!;
      return {
        systemPrompt: "保持精炼",
        summary: makeShellSummary({
          id: "conv-ver",
          version: convVersion,
          title: "多版本回复",
          messageCount: "2",
        }),
        messages: [
          makeMessage({ id: "u-1", seq: "0", role: "user", text: "给出三种方案" }),
          makeMessage({
            id: activeId,
            seq: "1",
            role: "assistant",
            replyTo: "u-1",
            text: versionTexts[activeId]!,
            versionIndex: activeVersionIdx + 1,
            versions: {
              current: activeVersionIdx + 1,
              total: 3,
              ids: [...orderedIds],
              selectable: true,
            },
          }),
        ],
      };
    };

    const harness = createShellHarness({
      summaries: [buildConversation().summary],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    harness.spies.readConversation.mockImplementation(async () => buildConversation());
    harness.spies.selectReplyVersion.mockImplementation(
      async (_scope: Scope, versionId: string) => {
        const idx = orderedIds.indexOf(versionId);
        if (idx >= 0) {
          activeVersionIdx = idx;
          convVersion = String(Number(convVersion) + 1);
        }
        return convVersion;
      },
    );

    setWorkspaceBridgeClient(harness.client);
    render(<ChatWorkspace />);

    const switcher = await screen.findByTestId("chat-reply-versions-a-tail");
    expect(switcher).toHaveAttribute("data-selectable", "true");
    expect(screen.getByTestId("chat-reply-version-indicator-a-tail")).toHaveTextContent("2/3");
    expect(screen.getByTestId("chat-message-a-tail")).toHaveTextContent("第二版当前回答内容");

    // Artifact preview bound to the active version message must close once the version switches away.
    usePreviewStore.setState({
      open: true,
      conversationId: "conv-ver",
      messageId: "a-tail",
      blockIndex: 0,
    });

    // Click prev -> switches to v-1 (1/3).
    fireEvent.click(screen.getByTestId("chat-reply-version-prev-a-tail"));
    await waitFor(() => {
      expect(harness.spies.selectReplyVersion).toHaveBeenCalledWith(
        { conversationId: "conv-ver", version: "4" },
        "v-1",
      );
      expect(screen.getByTestId("chat-reply-version-indicator-v-1")).toHaveTextContent("1/3");
      expect(screen.getByTestId("chat-message-v-1")).toHaveTextContent("第一版回答内容");
    });
    expect(screen.getByTestId("chat-reply-version-prev-v-1")).toBeDisabled();

    // The switched-away version no longer exists in the projection -> preview closed automatically.
    await waitFor(() => {
      expect(usePreviewStore.getState().open).toBe(false);
      expect(usePreviewStore.getState().messageId).toBeNull();
    });

    // Alt+ArrowRight during IME composition must NOT trigger switch.
    const workspace = screen.getByTestId("chat-host-workspace");
    fireEvent.keyDown(workspace, { key: "ArrowRight", altKey: true, isComposing: true });
    expect(harness.spies.selectReplyVersion).toHaveBeenCalledTimes(1);

    // Clean Alt+ArrowRight switches to a-tail (2/3).
    fireEvent.keyDown(workspace, { key: "ArrowRight", altKey: true });
    await waitFor(() => {
      expect(harness.spies.selectReplyVersion).toHaveBeenLastCalledWith(
        { conversationId: "conv-ver", version: "5" },
        "a-tail",
      );
      expect(screen.getByTestId("chat-reply-version-indicator-a-tail")).toHaveTextContent("2/3");
    });

    // Clean Alt+ArrowRight again switches to v-3 (3/3), then Alt+ArrowLeft steps back.
    fireEvent.keyDown(screen.getByTestId("chat-message-a-tail"), {
      key: "ArrowRight",
      altKey: true,
    });
    await waitFor(() => {
      expect(harness.spies.selectReplyVersion).toHaveBeenLastCalledWith(
        { conversationId: "conv-ver", version: "6" },
        "v-3",
      );
      expect(screen.getByTestId("chat-reply-version-indicator-v-3")).toHaveTextContent("3/3");
    });

    fireEvent.keyDown(screen.getByTestId("chat-message-v-3"), {
      key: "ArrowLeft",
      altKey: true,
    });
    await waitFor(() => {
      expect(harness.spies.selectReplyVersion).toHaveBeenLastCalledWith(
        { conversationId: "conv-ver", version: "7" },
        "a-tail",
      );
    });
  });

  it("previews archived versions read-only on earlier turns via readReplyVersion with 只有最新回复可以切换版本 hint", async () => {
    const conv: ChatConversation = {
      systemPrompt: "",
      summary: makeShellSummary({
        id: "conv-hist",
        version: "5",
        title: "多轮历史版本",
        messageCount: "4",
      }),
      messages: [
        makeMessage({ id: "u-1", seq: "0", role: "user", text: "第一轮问题" }),
        makeMessage({
          id: "a-early",
          seq: "1",
          role: "assistant",
          replyTo: "u-1",
          text: "第一轮当前版本正文",
          versionIndex: 2,
          versions: {
            current: 2,
            total: 2,
            ids: ["v-early-1", "a-early"],
            selectable: false,
          },
        }),
        makeMessage({ id: "u-2", seq: "2", role: "user", text: "第二轮追问" }),
        makeMessage({
          id: "a-tail",
          seq: "3",
          role: "assistant",
          replyTo: "u-2",
          text: "第二轮最新回复",
        }),
      ],
    };

    const harness = createShellHarness({
      summaries: [conv.summary],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    harness.spies.readConversation.mockResolvedValue(conv);
    harness.spies.readReplyVersion.mockResolvedValue(
      makeMessage({
        id: "v-early-1",
        seq: "1",
        role: "assistant",
        replyTo: "u-1",
        text: "第一轮历史归档版本正文",
        versionIndex: 1,
      }),
    );

    setWorkspaceBridgeClient(harness.client);
    render(<ChatWorkspace />);

    const switcher = await screen.findByTestId("chat-reply-versions-a-early");
    expect(switcher).toHaveAttribute("data-selectable", "false");
    expect(screen.getByTestId("chat-reply-version-indicator-a-early")).toHaveTextContent("2/2");
    expect(screen.getByTestId("chat-reply-version-readonly-hint-a-early")).toHaveTextContent(
      "只有最新回复可以切换版本",
    );

    // Click prev -> calls readReplyVersion (NOT selectReplyVersion) and shows read-only preview.
    fireEvent.click(screen.getByTestId("chat-reply-version-prev-a-early"));
    await waitFor(() => {
      expect(harness.spies.readReplyVersion).toHaveBeenCalledWith("conv-hist", "v-early-1");
      expect(screen.getByTestId("chat-message-a-early")).toHaveTextContent("第一轮历史归档版本正文");
      expect(screen.getByTestId("chat-reply-version-indicator-a-early")).toHaveTextContent("1/2");
    });
    expect(harness.spies.selectReplyVersion).not.toHaveBeenCalled();
    expect(screen.getByTestId("chat-reply-version-readonly-hint-a-early")).toHaveTextContent(
      "只有最新回复可以切换版本",
    );
    // Persisted active message slice in store is NOT mutated by read-only preview.
    expect(useChatStore.getState().messagesById["a-early"]?.text).toBe("第一轮当前版本正文");

    // Step forward back to active version (2/2) cleanly without calling selectReplyVersion.
    fireEvent.click(screen.getByTestId("chat-reply-version-next-a-early"));
    await waitFor(() => {
      expect(screen.getByTestId("chat-message-a-early")).toHaveTextContent("第一轮当前版本正文");
      expect(screen.getByTestId("chat-reply-version-indicator-a-early")).toHaveTextContent("2/2");
    });
    expect(harness.spies.selectReplyVersion).not.toHaveBeenCalled();
    expect(harness.spies.readReplyVersion).toHaveBeenCalledTimes(1);
  });

  it("toggles web search on any historical conversation via setWebSearch without overwriting systemPrompt, and pre-populates 会话设置", async () => {
    let persistedPrompt = "仅用精炼中文回答，代码示例用 Go";
    let persistedWebSearch = false;
    let version = "3";

    const updateSettingsSpy = vi.fn(
      async (_scope: Scope, prompt: string, webSearch: boolean) => {
        persistedPrompt = prompt;
        persistedWebSearch = webSearch;
        version = String(Number(version) + 1);
        return version;
      },
    );

    const buildConv = (): ChatConversation => ({
      systemPrompt: persistedPrompt,
      summary: makeShellSummary({
        id: "conv-legacy",
        version,
        title: "历史会话",
        webSearch: persistedWebSearch,
        messageCount: "2",
      }),
      messages: [
        makeMessage({ id: "u-1", seq: "0", role: "user", text: "你好" }),
        makeMessage({ id: "a-1", seq: "1", role: "assistant", text: "你好！" }),
      ],
    });

    const harness = createShellHarness({
      summaries: [buildConv().summary],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    harness.spies.readConversation.mockImplementation(async () => buildConv());
    harness.spies.setWebSearch.mockImplementation(async (_scope: Scope, enabled: boolean) => {
      persistedWebSearch = enabled;
      version = String(Number(version) + 1);
      return version;
    });

    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...harness.client.chat!,
        updateConversationSettings: updateSettingsSpy,
      },
    });

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-message-a-1");

    const toggle = screen.getByTestId("chat-composer-websearch-toggle");
    expect(toggle).toBeEnabled();
    expect(toggle).toHaveAttribute("aria-pressed", "false");

    fireEvent.click(toggle);
    await waitFor(() => {
      expect(harness.spies.setWebSearch).toHaveBeenCalledWith(
        { conversationId: "conv-legacy", version: "3" },
        true,
      );
      expect(toggle).toHaveAttribute("aria-pressed", "true");
    });
    expect(updateSettingsSpy).not.toHaveBeenCalled();
    expect(persistedPrompt).toBe("仅用精炼中文回答，代码示例用 Go");

    // Open ⋯ → 会话设置: systemPrompt is pre-populated with no blind-overwrite warning.
    fireEvent.keyDown(screen.getByTestId("chat-header-more-btn"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-header-settings-item"));

    const dialog = await screen.findByTestId("chat-conversation-settings-dialog");
    expect(screen.getByTestId("chat-settings-system-prompt")).toHaveValue(
      "仅用精炼中文回答，代码示例用 Go",
    );
    expect(dialog).not.toHaveTextContent("此对话原有的专属设定无法在这里读取");
  });
});
