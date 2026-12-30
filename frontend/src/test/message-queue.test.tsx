import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type {
  ChatConversation,
  ChatEvent,
  ChatMessage,
  Command,
} from "@/bindings/system";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import {
  EMPTY_TOKEN_COUNTS,
  MESSAGE_QUEUE_MAX,
  useChatStore,
} from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

function makeMessage(
  overrides: Partial<ChatMessage> & Pick<ChatMessage, "id" | "role">,
): ChatMessage {
  return {
    seq: "0",
    state: "completed",
    text: "",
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

function setupStreamingWorkspace(initialConvIds: string[] = ["conv-a"]) {
  const convMap = new Map<string, ChatConversation>();
  for (const id of initialConvIds) {
    convMap.set(id, {
      systemPrompt: "",
      summary: makeShellSummary({
        id,
        version: "2",
        title: `对话 ${id}`,
        lastState: id === "conv-a" ? "streaming" : "completed",
        messageCount: "2",
      }),
      messages: [
        makeMessage({ id: `${id}-u1`, seq: "0", role: "user", text: "初始问题" }),
        makeMessage({
          id: `${id}-a1`,
          seq: "1",
          role: "assistant",
          state: id === "conv-a" ? "streaming" : "completed",
          text: id === "conv-a" ? "正在生成…" : "已完成回复",
        }),
      ],
    });
  }

  let seq = 1;
  let emit: ((ev: ChatEvent) => void) | null = null;
  let currentFrame: ChatEvent = {
    version: "1",
    epoch: "5",
    operationId: "stream-q",
    seq: String(seq),
    kind: "snapshot",
    payload: [
      {
        conversationId: "conv-a",
        messageId: "conv-a-a1",
        operationId: "op-gen-1",
        epoch: "5",
        version: "2",
        text: "正在生成…",
        reasoning: "",
        usage: { ...EMPTY_TOKEN_COUNTS },
        steps: [],
      },
    ],
  };

  const harness = createShellHarness({
    summaries: [...convMap.values()].map((c) => c.summary),
    models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 128000 }],
  });
  harness.spies.readConversation.mockImplementation(async (id: string) => {
    const found = convMap.get(id);
    if (!found) throw new Error("notFound");
    return found;
  });

  setWorkspaceBridgeClient({
    ...harness.client,
    chat: {
      ...harness.client.chat!,
      listSummaries: async () => [...convMap.values()].map((c) => c.summary),
      getSnapshot: async () => currentFrame,
      watch(onEvent) {
        emit = onEvent;
        queueMicrotask(() => onEvent(currentFrame));
        return () => {
          emit = null;
        };
      },
    },
  });

  const finishConvA = (terminalState: string, nextVersion = "4") => {
    const prev = convMap.get("conv-a")!;
    convMap.set("conv-a", {
      ...prev,
      summary: { ...prev.summary, version: nextVersion, lastState: terminalState },
      messages: [
        prev.messages[0]!,
        makeMessage({
          id: "conv-a-a1",
          seq: "1",
          role: "assistant",
          state: terminalState,
          text: terminalState === "completed" ? "生成完毕" : "部分内容",
        }),
      ],
    });
    seq += 1;
    currentFrame = {
      ...currentFrame,
      seq: String(seq),
      payload: [],
    };
    act(() => {
      emit?.(currentFrame);
    });
  };

  return { harness, convMap, finishConvA };
}

describe("In-memory message queue (P3-5 / CHAT-20)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useToastStore.getState().resetToastsForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
  });

  it("enqueues during streaming, enforces max 5 cap, blocks IME composition Enter, and auto-sends after completed with fresh version (and recovers from titleJob conflict)", async () => {
    const { harness, convMap, finishConvA } = setupStreamingWorkspace(["conv-a"]);

    // Simulate concurrent titleJob version bump on first send -> conflict -> retry with version 5.
    let firstSendAttempt = 0;
    harness.spies.send.mockImplementation(async (cmd?: Command) => {
      firstSendAttempt += 1;
      if (firstSendAttempt === 1) {
        const cur = convMap.get("conv-a")!;
        convMap.set("conv-a", {
          ...cur,
          summary: { ...cur.summary, version: "5", title: "自动生成标题" },
        });
        throw new Error("conflict");
      }
      return {
        epoch: "5",
        operationId: `op-queued-${firstSendAttempt}`,
        confirmationId: "",
        previousServer: "",
        currentServer: "",
        messages: 0,
        images: 0,
        truncate: 0,
      };
    });

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-stop-generation-btn");

    const input = screen.getByLabelText("对话消息输入框") as HTMLTextAreaElement;

    // IME composition Enter MUST NOT enqueue.
    fireEvent.change(input, { target: { value: "组字中" } });
    fireEvent.compositionStart(input);
    fireEvent.keyDown(input, { key: "Enter", keyCode: 229, isComposing: true });
    expect(useChatStore.getState().messageQueueByConv["conv-a"] ?? []).toHaveLength(0);
    expect(input.value).toBe("组字中");
    fireEvent.compositionEnd(input);

    // Enqueue 5 messages (max cap).
    for (let i = 1; i <= MESSAGE_QUEUE_MAX; i += 1) {
      fireEvent.change(input, { target: { value: `排队消息 ${i}` } });
      fireEvent.keyDown(input, { key: "Enter" });
    }
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(5);
    expect(screen.getByTestId("chat-queue-strip")).toHaveTextContent("待发送队列（5/5）");
    expect(harness.spies.send).not.toHaveBeenCalled();

    // 6th message rejected, draft kept in input.
    fireEvent.change(input, { target: { value: "第 6 条超限" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(5);
    expect(input.value).toBe("第 6 条超限");

    // Remove the 2nd item individually.
    const secondId = useChatStore.getState().messageQueueByConv["conv-a"]![1]!.id;
    fireEvent.click(screen.getByTestId(`chat-queue-remove-${secondId}`));
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(4);

    // Generation finishes with state === "completed" and bumped version "4".
    finishConvA("completed", "4");

    await waitFor(() => {
      // Attempt 1 sent with fresh version "4" (hit titleJob conflict), attempt 2 succeeded with version "5".
      expect(harness.spies.send).toHaveBeenCalledTimes(2);
      expect(harness.spies.send).toHaveBeenNthCalledWith(
        1,
        expect.objectContaining({
          scope: { conversationId: "conv-a", version: "4" },
          text: "排队消息 1",
        }),
      );
      expect(harness.spies.send).toHaveBeenNthCalledWith(
        2,
        expect.objectContaining({
          scope: { conversationId: "conv-a", version: "5" },
          text: "排队消息 1",
        }),
      );
    });
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(3);
  });

  it("pauses queue on failed / stopped / interrupted with 已暂停 N 条待发送 banner, and supports 继续发送 and 清空", async () => {
    for (const terminalState of ["failed", "stopped", "interrupted"] as const) {
      useChatStore.getState().resetChatForTest();
      const { harness, finishConvA } = setupStreamingWorkspace(["conv-a"]);

      const { unmount } = render(<ChatWorkspace />);
      await screen.findByTestId("chat-stop-generation-btn");

      const input = screen.getByLabelText("对话消息输入框");
      fireEvent.change(input, { target: { value: `待发-${terminalState}` } });
      fireEvent.keyDown(input, { key: "Enter" });
      expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(1);

      finishConvA(terminalState, "4");

      const banner = await screen.findByTestId("chat-queue-paused-banner");
      expect(banner).toHaveTextContent("已暂停 1 条待发送");
      expect(harness.spies.send).not.toHaveBeenCalled();

      if (terminalState === "stopped") {
        // Click 继续发送 -> resumes and sends with fresh version.
        fireEvent.click(screen.getByTestId("chat-queue-resume-btn"));
        await waitFor(() => {
          expect(harness.spies.send).toHaveBeenCalledWith(
            expect.objectContaining({
              scope: { conversationId: "conv-a", version: "4" },
              text: "待发-stopped",
            }),
          );
        });
        expect(useChatStore.getState().messageQueueByConv["conv-a"]).toBeUndefined();
      } else {
        // Click 清空 -> empties queue and dismisses banner.
        fireEvent.click(screen.getByTestId("chat-queue-clear-btn"));
        expect(screen.queryByTestId("chat-queue-paused-banner")).toBeNull();
        expect(useChatStore.getState().messageQueueByConv["conv-a"]).toBeUndefined();
      }

      unmount();
    }
  });

  it("pauses queue when a cross-server confirmation dialog opens and isolates queues per conversation", async () => {
    const { harness, finishConvA } = setupStreamingWorkspace(["conv-a", "conv-b"]);

    // First dequeued send returns a cross-server confirmation decision.
    harness.spies.send.mockResolvedValueOnce({
      epoch: "5",
      operationId: "",
      confirmationId: "cf-cross-server-1",
      previousServer: "https://old.example.internal",
      currentServer: "https://new.example.internal",
      messages: 2,
      images: 0,
      truncate: 0,
    });

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-stop-generation-btn");

    const input = screen.getByLabelText("对话消息输入框");
    fireEvent.change(input, { target: { value: "A 的第一条" } });
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.change(input, { target: { value: "A 的第二条" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(2);

    // Switch to conv-b: conv-a's queue stays preserved and does not bleed into conv-b.
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-b");
    });
    expect(screen.queryByTestId("chat-queue-strip")).toBeNull();
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(2);

    // Switch back to conv-a: queue is intact.
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-a");
    });
    expect(screen.getByTestId("chat-queue-strip")).toHaveTextContent("待发送队列（2/5）");

    // Finish conv-a -> dequeues 1st item -> confirmation opens -> remaining item paused!
    finishConvA("completed", "4");

    await waitFor(() => {
      expect(useChatStore.getState().pendingConfirmation?.confirmationId).toBe("cf-cross-server-1");
      expect(useChatStore.getState().pausedQueueByConv["conv-a"]).toBe(true);
      expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(1);
    });
  });

  it("supports 编辑 (return to composer) and 立即发送 (stop active generation then send) on queued items", async () => {
    const { harness, convMap } = setupStreamingWorkspace(["conv-a"]);
    harness.spies.stopGeneration.mockImplementationOnce(async () => {
      const prev = convMap.get("conv-a")!;
      convMap.set("conv-a", {
        ...prev,
        summary: { ...prev.summary, version: "7", lastState: "stopped" },
      });
    });
    harness.spies.send.mockResolvedValueOnce({
      epoch: "5",
      operationId: "op-send-now",
      confirmationId: "",
      previousServer: "",
      currentServer: "",
      messages: 0,
      images: 0,
      truncate: 0,
    });

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-stop-generation-btn");

    const input = screen.getByLabelText("对话消息输入框") as HTMLTextAreaElement;
    fireEvent.change(input, { target: { value: "待修改的排队草稿" } });
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.change(input, { target: { value: "立即插队发送的消息" } });
    fireEvent.keyDown(input, { key: "Enter" });

    const queue = useChatStore.getState().messageQueueByConv["conv-a"]!;
    expect(queue).toHaveLength(2);
    const firstId = queue[0]!.id;
    const secondId = queue[1]!.id;

    // 1. Click 编辑 -> removes first item from queue and puts its text back into composer input.
    fireEvent.click(screen.getByTestId(`chat-queue-edit-${firstId}`));
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toHaveLength(1);
    expect(input).toHaveValue("待修改的排队草稿");
    expect(input).toHaveFocus();

    // 2. Click 立即发送 on remaining item -> stops current generation first, resyncs version, then sends!
    fireEvent.click(screen.getByTestId(`chat-queue-send-now-${secondId}`));
    await waitFor(() => {
      expect(harness.spies.stopGeneration).toHaveBeenCalledWith("5", "op-gen-1");
      expect(harness.spies.send).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: { conversationId: "conv-a", version: "7" },
          text: "立即插队发送的消息",
        }),
      );
    });
    expect(harness.spies.stopGeneration.mock.invocationCallOrder[0]!).toBeLessThan(
      harness.spies.send.mock.invocationCallOrder[0]!,
    );
    expect(useChatStore.getState().messageQueueByConv["conv-a"]).toBeUndefined();
    // Unrelated edited draft in composer remains preserved!
    expect(input).toHaveValue("待修改的排队草稿");
  });
});
