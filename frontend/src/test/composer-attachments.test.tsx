import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatConversation, ChatMessage, ImageHandle } from "@/bindings/system";
import {
  describeImageRejection,
  formatRejectedImagesNotice,
} from "@/features/chat/attachment-chip";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { UserMessage } from "@/features/chat/user-message";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

const SAMPLE_THUMB =
  "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAACf/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AVN//2Q==";

function makeHandle(
  handleId: string,
  offsetMs = 120_000,
): ImageHandle {
  return {
    handleId,
    thumbnailDataUrl: SAMPLE_THUMB,
    width: 640,
    height: 480,
    expiresAt: new Date(Date.now() + offsetMs).toISOString(),
  };
}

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

function createDragEvent(
  type: "dragenter" | "dragover" | "dragleave" | "drop",
  types: readonly string[],
): Event {
  const evt = new Event(type, { bubbles: true, cancelable: true });
  Object.defineProperty(evt, "dataTransfer", {
    value: { types: [...types] },
    configurable: true,
  });
  return evt;
}

describe("Composer attachments (P3-4) and Markdown export (P3-7)", () => {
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
    useToastStore.getState().resetToastsForTest();
  });

  it("maps every ADR-011 image rejection code to friendly Chinese copy", () => {
    expect(describeImageRejection("tooMany")).toBe("最多添加 4 张图片");
    expect(describeImageRejection("unsupportedType")).toBe("不支持的图片格式");
    expect(describeImageRejection("decodeFailed")).toBe("无法解析图片");
    expect(describeImageRejection("tooLarge")).toBe("单张图片超过 20 MB");
    expect(describeImageRejection("dimensionsTooLarge")).toBe("图片像素尺寸过大");
    expect(describeImageRejection("expired")).toBe("附件已过期，请重新添加");
    expect(
      formatRejectedImagesNotice([
        { name: "big.png", reason: "tooLarge" },
        { name: "bad.svg", reason: "unsupportedType" },
      ]),
    ).toBe("big.png：单张图片超过 20 MB；bad.svg：不支持的图片格式");
  });

  it("picks images via standalone image button, renders chips, removes, sends attachment handles, blocks file drop, and has zero input[type=file]", async () => {
    const conv: ChatConversation = {
      systemPrompt: "",
      summary: makeShellSummary({ id: "conv-att", version: "2", title: "图片测试", messageCount: "1" }),
      messages: [makeMessage({ id: "u-0", role: "user", text: "第一条" })],
    };
    const harness = createShellHarness({
      summaries: [conv.summary],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 128000 }],
    });
    harness.spies.readConversation.mockResolvedValue(conv);
    harness.spies.pickImages.mockResolvedValueOnce({
      accepted: [makeHandle("img-1"), makeHandle("img-2")],
      rejected: [{ name: "huge.png", reason: "tooLarge" }],
    });
    setWorkspaceBridgeClient(harness.client);

    const { container } = render(<ChatWorkspace />);
    await screen.findByTestId("chat-message-u-0");

    // S3 redline: zero <input type="file"> anywhere in DOM.
    expect(container.querySelector('input[type="file"]')).toBeNull();

    // Skill menu no longer contains a duplicate attachment entry; images are added via toolbar button.
    fireEvent.keyDown(screen.getByTestId("chat-composer-plus-btn"), { key: "Enter" });
    await screen.findByTestId("chat-composer-skills-item");
    expect(screen.queryByTestId("chat-composer-attach-item")).toBeNull();
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });

    // Pick images via standalone [ImagePlus] toolbar button.
    const imageBtn = screen.getByTestId("chat-composer-image-btn");
    expect(imageBtn).toBeEnabled();
    fireEvent.click(imageBtn);

    await waitFor(() => {
      expect(harness.spies.pickImages).toHaveBeenCalledWith("conv-att");
      expect(screen.getByTestId("chat-attachment-chip-img-1")).toBeInTheDocument();
      expect(screen.getByTestId("chat-attachment-chip-img-2")).toBeInTheDocument();
    });

    // Rejection surfaced via toast with Chinese reason.
    expect(
      useToastStore.getState().toasts.some((t) => t.message.includes("单张图片超过 20 MB")),
    ).toBe(true);

    // File drag-and-drop shows dashed drop hint, blocks drop, and offers a [选择图片] toast action (INV-038).
    const composer = screen.getByTestId("chat-composer");
    const dragEnterEvt = createDragEvent("dragenter", ["Files"]);
    act(() => {
      composer.dispatchEvent(dragEnterEvt);
    });
    expect(dragEnterEvt.defaultPrevented).toBe(true);
    expect(screen.getByTestId("chat-composer-drop-hint")).toBeInTheDocument();

    const dragOverEvt = createDragEvent("dragover", ["Files"]);
    act(() => {
      composer.dispatchEvent(dragOverEvt);
    });
    expect(dragOverEvt.defaultPrevented).toBe(true);

    const dropEvt = createDragEvent("drop", ["Files"]);
    act(() => {
      composer.dispatchEvent(dropEvt);
    });
    expect(dropEvt.defaultPrevented).toBe(true);
    expect(screen.queryByTestId("chat-composer-drop-hint")).toBeNull();
    const dropToast = useToastStore
      .getState()
      .toasts.find((t) => t.message.includes("请用附件按钮添加"));
    expect(dropToast).toBeDefined();
    expect(dropToast?.action?.label).toBe("选择图片");

    // Clicking standalone [ImagePlus] toolbar button again appends additional image handles.
    harness.spies.pickImages.mockResolvedValueOnce({
      accepted: [makeHandle("img-3")],
      rejected: [],
    });
    fireEvent.click(screen.getByTestId("chat-composer-image-btn"));
    await waitFor(() => {
      expect(harness.spies.pickImages).toHaveBeenCalledTimes(2);
      expect(screen.getByTestId("chat-attachment-chip-img-3")).toBeInTheDocument();
    });
    fireEvent.click(screen.getByTestId("chat-attachment-remove-img-3"));

    // Remove one chip, keep img-1, send message -> Command includes attachments: ["img-1"].
    fireEvent.click(screen.getByTestId("chat-attachment-remove-img-2"));
    expect(screen.queryByTestId("chat-attachment-chip-img-2")).toBeNull();
    expect(screen.getByTestId("chat-attachment-chip-img-1")).toBeInTheDocument();

    const input = screen.getByLabelText("对话消息输入框");
    fireEvent.change(input, { target: { value: "帮我看这张图" } });
    fireEvent.click(screen.getByTestId("chat-send-message-btn"));

    await waitFor(() => {
      expect(harness.spies.send).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: { conversationId: "conv-att", version: "2" },
          text: "帮我看这张图",
          attachments: ["img-1"],
        }),
      );
    });
    // Pending attachments cleared after successful send.
    expect(screen.queryByTestId("chat-attachment-list")).toBeNull();
    expect(container.querySelector('input[type="file"]')).toBeNull();
  });

  it("marks expired attachment chips as 已过期，请重新添加 and blocks sending until removed", async () => {
    const conv: ChatConversation = {
      systemPrompt: "",
      summary: makeShellSummary({ id: "conv-exp", version: "1", title: "过期测试", messageCount: "1" }),
      messages: [makeMessage({ id: "u-0", role: "user", text: "你好" })],
    };
    const harness = createShellHarness({
      summaries: [conv.summary],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    harness.spies.readConversation.mockResolvedValue(conv);
    harness.spies.pickImages.mockResolvedValueOnce({
      accepted: [makeHandle("img-expired", -5_000)],
      rejected: [],
    });
    setWorkspaceBridgeClient(harness.client);

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-message-u-0");

    fireEvent.click(screen.getByTestId("chat-composer-image-btn"));

    const chip = await screen.findByTestId("chat-attachment-chip-img-expired");
    expect(chip).toHaveAttribute("data-expired", "true");
    expect(screen.getByTestId("chat-attachment-expired-img-expired")).toHaveTextContent(
      "已过期，请重新添加",
    );

    const input = screen.getByLabelText("对话消息输入框");
    fireEvent.change(input, { target: { value: "附带过期图" } });
    expect(screen.getByTestId("chat-send-message-btn")).toBeDisabled();

    // Pressing Enter while expired chip is attached must not call send.
    fireEvent.keyDown(input, { key: "Enter" });
    expect(harness.spies.send).not.toHaveBeenCalled();

    // Removing the expired chip re-enables sending.
    fireEvent.click(screen.getByTestId("chat-attachment-remove-img-expired"));
    expect(screen.getByTestId("chat-send-message-btn")).toBeEnabled();
  });

  it("lazily fetches thumbnails for user messages with imageCount > 0 and falls back to count pill when empty", async () => {
    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-thumb", title: "缩略图", messageCount: "1" })],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    harness.spies.getMessageImageThumbnails.mockResolvedValueOnce([SAMPLE_THUMB, SAMPLE_THUMB]);
    setWorkspaceBridgeClient(harness.client);

    const msgWithImgs = makeMessage({
      id: "u-img",
      role: "user",
      text: "请分析截图",
      imageCount: 2,
    });

    const { rerender } = render(
      <UserMessage
        message={msgWithImgs}
        conversationId="conv-thumb"
        isConversationBusy={false}
        messageStyle="bubbles"
        typography={{ serif: false, fontSize: 15 }}
        renderCount={1}
      />,
    );

    const grid = await screen.findByTestId("user-message-thumbnails-u-img");
    expect(harness.spies.getMessageImageThumbnails).toHaveBeenCalledWith("conv-thumb", "u-img");
    const imgs = within(grid).getAllByRole("img");
    expect(imgs).toHaveLength(2);
    expect(imgs[0]).toHaveAttribute("src", SAMPLE_THUMB);

    // Fallback count pill when host returns empty array.
    harness.spies.getMessageImageThumbnails.mockResolvedValueOnce([]);
    rerender(
      <UserMessage
        message={{ ...msgWithImgs, id: "u-img-empty" }}
        conversationId="conv-thumb"
        isConversationBusy={false}
        messageStyle="bubbles"
        typography={{ serif: false, fontSize: 15 }}
        renderCount={2}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId("user-message-image-pill-u-img-empty")).toHaveTextContent(
        "包含 2 张图片",
      );
    });
  });

  it("exports conversation Markdown via ChatBridgePort.exportConversation (saved / cancelled / failed)", async () => {
    const conv: ChatConversation = {
      systemPrompt: "",
      summary: makeShellSummary({ id: "conv-exp-md", title: "导出测试", messageCount: "1" }),
      messages: [makeMessage({ id: "u-1", role: "user", text: "测试导出" })],
    };
    const harness = createShellHarness({
      summaries: [conv.summary],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
    });
    harness.spies.readConversation.mockResolvedValue(conv);
    harness.spies.exportConversation
      .mockResolvedValueOnce({ status: "saved" })
      .mockResolvedValueOnce({ status: "cancelled" })
      .mockResolvedValueOnce({ status: "failed", errorCode: "exportFailed" });
    setWorkspaceBridgeClient(harness.client);

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-message-u-1");

    const triggerExport = async () => {
      fireEvent.keyDown(screen.getByTestId("chat-header-more-btn"), { key: "Enter" });
      fireEvent.click(await screen.findByTestId("chat-header-export-item"));
    };

    // 1. saved -> success toast
    await triggerExport();
    await waitFor(() => {
      expect(harness.spies.exportConversation).toHaveBeenCalledWith("conv-exp-md");
      expect(
        useToastStore.getState().toasts.some((t) => t.tone === "success" && t.message === "已导出 Markdown 文件"),
      ).toBe(true);
    });

    // 2. cancelled -> quiet (no toast)
    act(() => {
      useToastStore.getState().resetToastsForTest();
    });
    await triggerExport();
    await waitFor(() => {
      expect(harness.spies.exportConversation).toHaveBeenCalledTimes(2);
    });
    expect(useToastStore.getState().toasts).toHaveLength(0);

    // 3. failed -> error toast
    await triggerExport();
    await waitFor(() => {
      expect(harness.spies.exportConversation).toHaveBeenCalledTimes(3);
      expect(
        useToastStore.getState().toasts.some((t) => t.tone === "error" && t.message === "导出 Markdown 失败"),
      ).toBe(true);
    });
  });

  it("ignores plain-text drags without calling preventDefault or showing drop overlay, while intercepting Files drags cleanly", async () => {
    const conv: ChatConversation = {
      systemPrompt: "",
      summary: makeShellSummary({ id: "conv-drag", version: "1", title: "拖拽边界测试", messageCount: "1" }),
      messages: [makeMessage({ id: "u-drag", role: "user", text: "测试拖拽" })],
    };
    const harness = createShellHarness({
      summaries: [conv.summary],
      models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 128000 }],
    });
    harness.spies.readConversation.mockResolvedValue(conv);
    setWorkspaceBridgeClient(harness.client);

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-message-u-drag");

    const composer = screen.getByTestId("chat-composer");

    // 1. Plain-text drag (types: ["text/plain"]) must NOT be intercepted or show file drop overlay.
    const textDragEnter = createDragEvent("dragenter", ["text/plain"]);
    act(() => {
      composer.dispatchEvent(textDragEnter);
    });
    expect(textDragEnter.defaultPrevented).toBe(false);
    expect(composer).toHaveAttribute("data-drag-over", "false");
    expect(screen.queryByTestId("chat-composer-drop-hint")).toBeNull();

    const textDragOver = createDragEvent("dragover", ["text/plain"]);
    act(() => {
      composer.dispatchEvent(textDragOver);
    });
    expect(textDragOver.defaultPrevented).toBe(false);
    expect(screen.queryByTestId("chat-composer-drop-hint")).toBeNull();

    const textDragLeave = createDragEvent("dragleave", ["text/plain"]);
    act(() => {
      composer.dispatchEvent(textDragLeave);
    });
    expect(textDragLeave.defaultPrevented).toBe(false);

    const textDrop = createDragEvent("drop", ["text/plain"]);
    act(() => {
      composer.dispatchEvent(textDrop);
    });
    expect(textDrop.defaultPrevented).toBe(false);
    expect(screen.queryByTestId("chat-composer-drop-hint")).toBeNull();
    expect(useToastStore.getState().toasts).toHaveLength(0);

    // 2. File drag (types: ["Files"]) shows drop overlay and prevents browser navigation.
    const filesDragEnter = createDragEvent("dragenter", ["Files"]);
    act(() => {
      composer.dispatchEvent(filesDragEnter);
    });
    expect(filesDragEnter.defaultPrevented).toBe(true);
    expect(composer).toHaveAttribute("data-drag-over", "true");
    expect(screen.getByTestId("chat-composer-drop-hint")).toBeInTheDocument();

    const filesDragOver = createDragEvent("dragover", ["Files"]);
    act(() => {
      composer.dispatchEvent(filesDragOver);
    });
    expect(filesDragOver.defaultPrevented).toBe(true);

    const filesDrop = createDragEvent("drop", ["Files"]);
    act(() => {
      composer.dispatchEvent(filesDrop);
    });
    expect(filesDrop.defaultPrevented).toBe(true);
    expect(composer).toHaveAttribute("data-drag-over", "false");
    expect(screen.queryByTestId("chat-composer-drop-hint")).toBeNull();
    expect(
      useToastStore
        .getState()
        .toasts.some((t) => t.message.includes("请用附件按钮添加")),
    ).toBe(true);
  });
});
