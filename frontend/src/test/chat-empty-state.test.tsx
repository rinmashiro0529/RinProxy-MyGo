import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatLibrary, ChatSummary, Command, Decision } from "@/bindings/system";
import { groupConversationsByTime } from "@/features/chat/chat-conversation-sidebar";
import { resolveSkillCards } from "@/features/chat/chat-empty-state";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import {
  type ChatBridgePort,
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

const DECISION: Decision = {
  epoch: "5",
  operationId: "op-send",
  confirmationId: "",
  previousServer: "",
  currentServer: "",
  messages: 0,
  images: 0,
  truncate: 0,
};

const LIBRARY: ChatLibrary = {
  globalRules: "",
  memoryEnabled: true,
  searchProvider: "",
  memories: [],
  skills: [
    {
      id: "sk-review",
      command: "review",
      name: "架构走查",
      template: "请按边界与并发安全审查以下代码：",
      enabled: true,
    },
    {
      id: "sk-translate-off",
      command: "translate",
      name: "翻译",
      template: "翻译以下内容",
      enabled: false,
    },
  ],
};

/** Bound inference key, zero conversations: the chat opens on the empty state. */
function setupHost() {
  const harness = createShellHarness({
    models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
  });
  const created: ChatSummary[] = [];
  const prompts = new Map<string, string>();
  const createConversation = vi.fn(async (webSearch: boolean, systemPrompt: string) => {
    const summary = makeShellSummary({
      id: `conv-new-${created.length + 1}`,
      title: "新对话",
      placeholder: true,
      webSearch,
    });
    created.unshift(summary);
    prompts.set(summary.id, systemPrompt);
    return summary;
  });
    const send = vi.fn(async (_cmd: Command) => DECISION);
  const pickImages = vi.fn(async () => ({
    accepted: [
      {
        handleId: "img-new-1",
        thumbnailDataUrl: "data:image/png;base64,iVBORw0KGgo=",
        width: 320,
        height: 240,
        expiresAt: new Date(Date.now() + 120_000).toISOString(),
      },
    ],
    rejected: [],
  }));
  const chat: ChatBridgePort = {
    ...harness.client.chat!,
    createConversation,
    send,
    pickImages,
    listSummaries: async () => [...created],
    readConversation: async (id: string) => ({
      systemPrompt: prompts.get(id) ?? "",
      summary: created.find((s) => s.id === id)!,
      messages: [],
    }),
    getLibrary: async () => JSON.parse(JSON.stringify(LIBRARY)) as ChatLibrary,
  };
  setWorkspaceBridgeClient({ ...harness.client, chat });
  return { createConversation, send, pickImages };
}

describe("chat empty state (C9) and conversation time groups (C8)", () => {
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

  it("creates the conversation with the pill settings on first send, then sends into it", async () => {
    const { createConversation, send } = setupHost();
    render(<ChatWorkspace />);

    const emptyHeader = await screen.findByTestId("chat-empty-state");
    expect(emptyHeader).toHaveTextContent("今天想聊点什么");
    expect(emptyHeader).not.toHaveTextContent("直接输入问题");
    expect(createConversation).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("chat-composer-websearch-toggle"));
    fireEvent.click(screen.getByTestId("chat-new-system-prompt-btn"));
    fireEvent.change(await screen.findByTestId("chat-new-system-prompt-input"), {
      target: { value: "仅用精炼中文回答" },
    });
    fireEvent.click(screen.getByTestId("chat-new-system-prompt-done"));

    fireEvent.change(screen.getByLabelText("对话消息输入框"), {
      target: { value: "帮我梳理限流设计" },
    });
    fireEvent.click(screen.getByTestId("chat-send-message-btn"));

    await waitFor(() => {
      expect(send).toHaveBeenCalledTimes(1);
    });
    expect(createConversation).toHaveBeenCalledTimes(1);
    expect(createConversation).toHaveBeenCalledWith(true, "仅用精炼中文回答");
    expect(send).toHaveBeenCalledWith({
      scope: { conversationId: "conv-new-1", version: "1" },
      messageId: "",
      text: "帮我梳理限流设计",
    });
    expect(createConversation.mock.invocationCallOrder[0]!).toBeLessThan(
      send.mock.invocationCallOrder[0]!,
    );
    // The pending prompt is consumed by the created conversation.
    expect(useChatStore.getState().pendingNewSystemPrompt).toBe("");
    expect(useChatStore.getState().knownSystemPrompts["conv-new-1"]).toBe("仅用精炼中文回答");
  });

  it("offers up to 4 skill cards and prepends/replaces /command without overwriting existing user draft (LNK-06)", async () => {
    setupHost();
    render(<ChatWorkspace />);

    const cards = await screen.findByTestId("chat-skill-cards");
    await waitFor(() => {
      expect(within(cards).getByTestId("chat-skill-card-review")).toBeInTheDocument();
    });
    expect(within(cards).getAllByRole("button")).toHaveLength(4);
    // Disabled in the library: never suggested, even though it is a built-in.
    expect(within(cards).queryByTestId("chat-skill-card-translate")).toBeNull();

    // 1. Empty draft -> fills `/review `
    fireEvent.click(within(cards).getByTestId("chat-skill-card-review"));
    const composer = screen.getByLabelText("对话消息输入框");
    expect(composer).toHaveValue("/review ");
    expect(composer).toHaveFocus();

    // 2. Non-empty plain draft -> prepends `/summarize ` without wiping user text!
    fireEvent.change(composer, { target: { value: "保留我刚写好的大段上下文" } });
    fireEvent.click(within(cards).getByTestId("chat-skill-card-summarize"));
    expect(composer).toHaveValue("/summarize 保留我刚写好的大段上下文");

    // 3. Switching to another skill card swaps the leading `/command` while preserving body text!
    fireEvent.click(within(cards).getByTestId("chat-skill-card-polish"));
    expect(composer).toHaveValue("/polish 保留我刚写好的大段上下文");
  });

  it("preserves draft, attachments, and systemPrompt on new-conversation send failure and avoids creating empty conversation when model is missing (LNK-01)", async () => {
    const { createConversation, send } = setupHost();
    render(<ChatWorkspace />);
    await screen.findByTestId("chat-empty-state");

    // Configure system prompt and attach an image in empty state ("new" key).
    fireEvent.click(screen.getByTestId("chat-new-system-prompt-btn"));
    fireEvent.change(await screen.findByTestId("chat-new-system-prompt-input"), {
      target: { value: "严格使用架构评审视角" },
    });
    fireEvent.click(screen.getByTestId("chat-new-system-prompt-done"));

    fireEvent.click(screen.getByTestId("chat-composer-image-btn"));
    await screen.findByTestId("chat-attachment-chip-img-new-1");

    const composer = screen.getByLabelText("对话消息输入框");
    fireEvent.change(composer, { target: { value: "请分析这张拓扑图" } });

    // 1. Model missing -> surfaces standard error without creating an empty conversation!
    useChatStore.setState((s) => ({
      inferenceState: { ...s.inferenceState, modelId: "" },
    }));
    fireEvent.click(screen.getByTestId("chat-send-message-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("chat-action-error")).toHaveTextContent("还没有选择模型");
    });
    expect(createConversation).not.toHaveBeenCalled();
    expect(composer).toHaveValue("请分析这张拓扑图");
    expect(screen.getByTestId("chat-attachment-chip-img-new-1")).toBeInTheDocument();
    expect(useChatStore.getState().pendingNewSystemPrompt).toBe("严格使用架构评审视角");

    // 2. Restore model, make `send` fail once after `createConversation` succeeds ->
    //    draft & attachments migrate/restore onto `conv-new-1`, and `pendingNewSystemPrompt` stays intact!
    useChatStore.setState((s) => ({
      inferenceState: { ...s.inferenceState, modelId: "gpt-5-codex" },
    }));
    send.mockRejectedValueOnce(new Error("network"));

    fireEvent.click(screen.getByTestId("chat-send-message-btn"));
    await waitFor(() => {
      expect(createConversation).toHaveBeenCalledTimes(1);
      expect(send).toHaveBeenCalledTimes(1);
      expect(useChatStore.getState().activeConversationId).toBe("conv-new-1");
      expect(composer).toHaveValue("请分析这张拓扑图");
      expect(screen.getByTestId("chat-attachment-chip-img-new-1")).toBeInTheDocument();
    });
    expect(useChatStore.getState().pendingNewSystemPrompt).toBe("严格使用架构评审视角");
    expect(useChatStore.getState().knownSystemPrompts["conv-new-1"]).toBe("严格使用架构评审视角");

    // 3. Retry send on the now-active conversation -> succeeds with both text and attachment!
    fireEvent.click(screen.getByTestId("chat-send-message-btn"));
    await waitFor(() => {
      expect(send).toHaveBeenCalledTimes(2);
      expect(send).toHaveBeenLastCalledWith({
        scope: { conversationId: "conv-new-1", version: "1" },
        messageId: "",
        text: "请分析这张拓扑图",
        attachments: ["img-new-1"],
      });
    });
    expect(composer).toHaveValue("");
    expect(screen.queryByTestId("chat-attachment-chip-img-new-1")).toBeNull();
  });

  it("resolveSkillCards orders enabled library skills before built-ins and caps the list", () => {
    expect(resolveSkillCards(LIBRARY).map((c) => c.command)).toEqual([
      "review",
      "summarize",
      "polish",
      "explain",
    ]);
    expect(resolveSkillCards(LIBRARY, 2)).toHaveLength(2);
  });

  it("groups conversations by local day of updatedAt, with invalid timestamps under 最近", () => {
    const now = new Date(2026, 10, 29, 15, 30).getTime();
    const at = (y: number, m: number, d: number, h = 12) => String(new Date(y, m, d, h).getTime());
    const summaries = [
      makeShellSummary({ id: "today", title: "今天的", updatedAt: at(2026, 10, 29, 0) }),
      makeShellSummary({ id: "yesterday", title: "昨天的", updatedAt: at(2026, 10, 28, 23) }),
      makeShellSummary({ id: "week", title: "上周内", updatedAt: at(2026, 10, 23, 0) }),
      makeShellSummary({ id: "earlier", title: "更早的", updatedAt: at(2026, 10, 22, 23) }),
      makeShellSummary({ id: "zero", title: "无时间", updatedAt: "0" }),
      makeShellSummary({ id: "bad", title: "坏时间", updatedAt: "not-a-number" }),
    ];

    const groups = groupConversationsByTime(summaries, now);
    expect(groups.map((g) => [g.label, g.items.map((s) => s.id)])).toEqual([
      ["最近", ["zero", "bad"]],
      ["今天", ["today"]],
      ["昨天", ["yesterday"]],
      ["近 7 天", ["week"]],
      ["更早", ["earlier"]],
    ]);

    // Before F1 timestamps exist, everything degrades to a single 最近 group.
    const legacy = groupConversationsByTime(
      summaries.map((s) => ({ ...s, updatedAt: "0" })),
      now,
    );
    expect(legacy.map((g) => g.label)).toEqual(["最近"]);
    expect(legacy[0]!.items).toHaveLength(6);
  });
});
