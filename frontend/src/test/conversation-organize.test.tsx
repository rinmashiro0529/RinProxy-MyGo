import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { ChatFolder, ChatSummary } from "@/bindings/system";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { resetWorkspaceBridgeClient, setWorkspaceBridgeClient } from "@/lib/bridge-client";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

function setupOrganizeHost(options?: {
  summaries?: ChatSummary[];
  folders?: ChatFolder[];
}) {
  const summaries = [...(options?.summaries ?? [])];
  const folders = [...(options?.folders ?? [])];

  const harness = createShellHarness({
    summaries,
    folders,
    models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
  });

  // Ensure listSummaries respects backend pinned ordering (pinned first, then unpinned).
  const sortSummaries = (list: ChatSummary[]) => [
    ...list.filter((s) => s.pinned),
    ...list.filter((s) => !s.pinned),
  ];

  const originalList = harness.client.chat!.listSummaries;
  setWorkspaceBridgeClient({
    ...harness.client,
    chat: {
      ...harness.client.chat!,
      listSummaries: async () => sortSummaries(await originalList()),
    },
  });

  return harness;
}

describe("Conversation organization: pinned section & folders (P2-5 / CHAT-24)", () => {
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

  it("renders 已置顶 section above ungrouped conversations in backend order and supports pin / unpin", async () => {
    const now = String(Date.now());
    const harness = setupOrganizeHost({
      summaries: [
        makeShellSummary({
          id: "conv-pin-1",
          title: "置顶一",
          pinned: true,
          updatedAt: now,
        }),
        makeShellSummary({
          id: "conv-pin-2",
          title: "置顶二",
          pinned: true,
          updatedAt: now,
        }),
        makeShellSummary({
          id: "conv-normal",
          title: "普通对话",
          pinned: false,
          updatedAt: now,
        }),
      ],
    });

    render(<ChatWorkspace />);

    const pinnedSection = await screen.findByTestId("chat-pinned-section");
    expect(pinnedSection).toHaveTextContent("已置顶");
    const pinnedButtons = within(pinnedSection).getAllByTestId(/^chat-select-conv-/);
    expect(pinnedButtons.map((el) => el.textContent)).toEqual(["置顶一", "置顶二"]);

    // Verify 已置顶 appears before ungrouped time section in DOM order.
    const list = screen.getByTestId("chat-summaries-list");
    const sections = Array.from(list.querySelectorAll("section[data-group]"));
    expect(sections[0]).toHaveAttribute("data-group", "pinned");
    expect(sections[1]).toHaveAttribute("data-group", "today");

    // Unpin conv-pin-1 via row ⋯ menu.
    fireEvent.keyDown(screen.getByTestId("chat-row-more-btn-conv-pin-1"), { key: "Enter" });
    const unpinItem = await screen.findByTestId("chat-pin-btn-conv-pin-1");
    expect(unpinItem).toHaveTextContent("取消置顶");
    fireEvent.click(unpinItem);

    await waitFor(() => {
      expect(harness.spies.setPinned).toHaveBeenCalledWith(
        { conversationId: "conv-pin-1", version: "1" },
        false,
      );
      expect(within(screen.getByTestId("chat-pinned-section")).queryByTestId("chat-select-conv-conv-pin-1")).toBeNull();
    });
    expect(screen.getByTestId("chat-select-conv-conv-pin-1")).toBeInTheDocument();

    // Pin conv-normal via row ⋯ menu.
    fireEvent.keyDown(screen.getByTestId("chat-row-more-btn-conv-normal"), { key: "Enter" });
    const pinItem = await screen.findByTestId("chat-pin-btn-conv-normal");
    expect(pinItem).toHaveTextContent("置顶");
    fireEvent.click(pinItem);

    await waitFor(() => {
      expect(harness.spies.setPinned).toHaveBeenCalledWith(
        { conversationId: "conv-normal", version: "1" },
        true,
      );
      expect(
        within(screen.getByTestId("chat-pinned-section")).getByTestId("chat-select-conv-conv-normal"),
      ).toBeInTheDocument();
    });
  });

  it("creates, collapses, renames, moves conversations in/out, and deletes folders with secondary confirmation returning conversations to ungrouped", async () => {
    const now = String(Date.now());
    const harness = setupOrganizeHost({
      summaries: [
        makeShellSummary({
          id: "conv-a",
          title: "限流器讨论",
          pinned: false,
          folderId: "",
          updatedAt: now,
        }),
      ],
    });

    render(<ChatWorkspace />);
    await screen.findByTestId("chat-select-conv-conv-a");

    // 1. Create folder via sidebar header button (with IME Enter guard check).
    fireEvent.click(screen.getByTestId("chat-create-folder-btn"));
    const input = await screen.findByTestId("chat-create-folder-input");
    fireEvent.change(input, { target: { value: "架构设计" } });
    fireEvent.keyDown(input, { key: "Enter", isComposing: true });
    expect(harness.spies.createFolder).not.toHaveBeenCalled();

    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => {
      expect(harness.spies.createFolder).toHaveBeenCalledWith("架构设计");
      expect(screen.getByTestId("chat-folder-section-folder-1")).toBeInTheDocument();
    });
    expect(screen.getByTestId("chat-folder-count-folder-1")).toHaveTextContent("0");

    // 2. Move conv-a into folder-1 via row ⋯ menu → 移动到文件夹… submenu.
    fireEvent.keyDown(screen.getByTestId("chat-row-more-btn-conv-a"), { key: "Enter" });
    const moveTrigger = await screen.findByTestId("chat-move-folder-trigger-conv-a");
    fireEvent.click(moveTrigger);
    const folderOption = await screen.findByTestId("chat-move-folder-conv-a-folder-1");
    fireEvent.click(folderOption);

    await waitFor(() => {
      expect(harness.spies.moveToFolder).toHaveBeenCalledWith(
        { conversationId: "conv-a", version: "1" },
        "folder-1",
      );
      expect(
        within(screen.getByTestId("chat-folder-items-folder-1")).getByTestId("chat-select-conv-conv-a"),
      ).toBeInTheDocument();
    });
    expect(screen.getByTestId("chat-folder-count-folder-1")).toHaveTextContent("1");

    // 3. Collapse and expand folder group.
    const toggleBtn = screen.getByTestId("chat-folder-toggle-folder-1");
    expect(toggleBtn).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("chat-folder-items-folder-1")).toBeNull();
    fireEvent.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("chat-folder-items-folder-1")).toBeInTheDocument();

    // 4. Rename folder via folder ⋯ menu.
    fireEvent.keyDown(screen.getByTestId("chat-folder-more-btn-folder-1"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-folder-rename-btn-folder-1"));
    const renameInput = await screen.findByTestId("chat-folder-rename-input");
    fireEvent.change(renameInput, { target: { value: "核心架构" } });
    fireEvent.keyDown(renameInput, { key: "Enter" });

    await waitFor(() => {
      expect(harness.spies.renameFolder).toHaveBeenCalledWith("folder-1", "核心架构");
      expect(screen.getByTestId("chat-folder-toggle-folder-1")).toHaveTextContent("核心架构");
    });

    // 5. Move conv-a out of folder, then move back in to verify delete-folder ungroups it.
    fireEvent.keyDown(screen.getByTestId("chat-row-more-btn-conv-a"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-move-folder-trigger-conv-a"));
    fireEvent.click(await screen.findByTestId("chat-move-folder-none-conv-a"));

    await waitFor(() => {
      expect(harness.spies.moveToFolder).toHaveBeenLastCalledWith(
        { conversationId: "conv-a", version: "2" },
        "",
      );
      expect(screen.getByTestId("chat-folder-count-folder-1")).toHaveTextContent("0");
    });

    // Move back into folder-1.
    fireEvent.keyDown(screen.getByTestId("chat-row-more-btn-conv-a"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-move-folder-trigger-conv-a"));
    fireEvent.click(await screen.findByTestId("chat-move-folder-conv-a-folder-1"));
    await waitFor(() => {
      expect(screen.getByTestId("chat-folder-count-folder-1")).toHaveTextContent("1");
    });

    // 6. Delete folder -> secondary confirmation dialog explicitly states conversations are preserved.
    fireEvent.keyDown(screen.getByTestId("chat-folder-more-btn-folder-1"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-folder-delete-btn-folder-1"));

    const dialog = await screen.findByTestId("chat-folder-delete-dialog");
    expect(dialog).toHaveTextContent("删除文件夹不会删除其中的对话，对话将移回未分组");
    expect(harness.spies.deleteFolder).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("chat-folder-delete-confirm-btn"));
    await waitFor(() => {
      expect(harness.spies.deleteFolder).toHaveBeenCalledWith("folder-1");
      expect(screen.queryByTestId("chat-folder-section-folder-1")).toBeNull();
    });
    // Conversation conv-a still exists in ungrouped time section.
    expect(screen.getByTestId("chat-select-conv-conv-a")).toBeInTheDocument();
  });
});
