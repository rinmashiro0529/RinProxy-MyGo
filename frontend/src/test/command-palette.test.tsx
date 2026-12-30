import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/app";
import {
  getRecentCommandIds,
  resetCommandPaletteHistoryForTest,
} from "@/features/command/command-palette";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { useAdminStore } from "@/stores/admin-store";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

function pressCtrlK() {
  fireEvent.keyDown(document.activeElement ?? document.body, {
    key: "k",
    code: "KeyK",
    ctrlKey: true,
  });
}

function paletteInput() {
  return screen.getByTestId("command-palette-input");
}

function optionLabels(groupName: string): string[] {
  const group = within(screen.getByRole("listbox")).getByRole("group", {
    name: groupName,
  });
  return within(group)
    .getAllByRole("option")
    .map((el) => el.textContent ?? "");
}

describe("command palette (B6 & LNK-02): Radix Dialog, isolated FTS, global navigation, recent commands", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    resetCommandPaletteHistoryForTest();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useAdminStore.getState().resetAdminStoreForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    resetCommandPaletteHistoryForTest();
    useChatStore.getState().resetChatForTest();
    vi.restoreAllMocks();
  });

  async function renderWithHost() {
    const harness = createShellHarness({
      summaries: [
        makeShellSummary({ id: "conv-go", title: "Go 并发协调器设计" }),
        makeShellSummary({
          id: "conv-fts",
          title: "SQLite 离线检索",
          summary: "验证 FTS5 搜索行为",
        }),
      ],
      models: [
        { id: "claude-sonnet-4", owned_by: "anthropic", max_output_tokens: 64000, contextWindow: 0 },
        { id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 },
      ],
    });
    setWorkspaceBridgeClient(harness.client);
    render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
      expect(useChatStore.getState().summaries).toHaveLength(2);
      expect(useChatStore.getState().inferenceState.models).toHaveLength(2);
    });
    return harness;
  }

  it("opens with Ctrl+K, prioritizes core actions & navigation over collapsed settings, lists 对话 / 模型, and expands settings inline", async () => {
    await renderWithHost();

    pressCtrlK();
    expect(await screen.findByTestId("command-palette")).toBeInTheDocument();
    expect(paletteInput()).toHaveFocus();
    expect(paletteInput()).toHaveAttribute("role", "combobox");

    const defaultActions = optionLabels("操作");
    expect(defaultActions).toEqual(
      expect.arrayContaining([
        "新建对话Ctrl+N",
        "同步额度",
        "前往对话",
        "前往额度与账号",
        "前往用量与日志",
        "前往本机代理",
        "前往服务管理",
      ]),
    );
    expect(defaultActions.some((label) => label.includes("切换编辑保护锁"))).toBe(true);
    expect(defaultActions.some((label) => label.includes("展开/收起侧栏"))).toBe(true);
    expect(defaultActions.some((label) => label.includes("打开控制台子页…"))).toBe(true);
    expect(defaultActions.some((label) => label.includes("打开设置…"))).toBe(true);
    // All 7 settings sub-sections stay collapsed on empty query until requested
    expect(defaultActions.some((label) => label.includes("打开设置：高级与诊断"))).toBe(false);

    expect(optionLabels("对话")).toEqual(["Go 并发协调器设计", "SQLite 离线检索"]);
    expect(optionLabels("模型")[0]).toContain("claude-sonnet-4");

    // Expanding settings inline reveals all 7 sub-sections without closing the palette
    fireEvent.click(screen.getByTestId("command-item-action:expand-settings"));
    expect(optionLabels("操作")).toEqual(
      expect.arrayContaining([
        "打开设置：服务连接Ctrl+,",
        "打开设置：高级与诊断",
      ]),
    );

    fireEvent.keyDown(paletteInput(), { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByTestId("command-palette")).toBeNull();
    });
    expect(useNavigationStore.getState().commandPaletteOpen).toBe(false);
  });

  it("typing 设置 lists every settings section and Enter runs the highlighted one", async () => {
    await renderWithHost();
    pressCtrlK();
    fireEvent.change(paletteInput(), { target: { value: "设置" } });

    expect(
      optionLabels("操作")
        .map((label) => label.replace(/Ctrl\+,$/, ""))
        .slice(0, 7),
    ).toEqual([
      "打开设置：服务连接",
      "打开设置：对话与模型",
      "打开设置：联网搜索",
      "打开设置：外观",
      "打开设置：记忆与技能",
      "打开设置：桌面与通知",
      "打开设置：高级与诊断",
    ]);

    fireEvent.keyDown(paletteInput(), { key: "ArrowDown" });
    fireEvent.keyDown(paletteInput(), { key: "ArrowDown" });
    fireEvent.keyDown(paletteInput(), { key: "ArrowDown" });
    fireEvent.keyDown(paletteInput(), { key: "ArrowDown" });
    fireEvent.keyDown(paletteInput(), { key: "ArrowDown" });
    const active = screen.getByRole("option", { selected: true });
    expect(active).toHaveTextContent("打开设置：桌面与通知");
    expect(paletteInput()).toHaveAttribute("aria-activedescendant", active.id);

    fireEvent.keyDown(paletteInput(), { key: "Enter" });
    await waitFor(() => {
      expect(screen.queryByTestId("command-palette")).toBeNull();
    });
    expect(useNavigationStore.getState().activeWorkspace).toBe("settings");
    expect(useNavigationStore.getState().settingsSection).toBe("desktop");
  });

  it("queries Core FTS purely without mutating sidebar searchQuery / matchedConversationIds (LNK-02)", async () => {
    const harness = await renderWithHost();
    // Pre-populate sidebar filter to prove palette typing never overwrites or clears it
    act(() => {
      useChatStore.setState({
        searchQuery: "Go",
        matchedConversationIds: ["conv-go"],
      });
      useNavigationStore.getState().setWorkspace("quotas");
    });

    pressCtrlK();
    fireEvent.change(paletteInput(), { target: { value: "FTS5" } });

    await waitFor(() => {
      expect(harness.spies.searchConversations).toHaveBeenCalledWith("FTS5");
      expect(optionLabels("对话")).toEqual(["SQLite 离线检索"]);
    });
    // Sidebar search state remains completely untouched while palette is open
    expect(useChatStore.getState().searchQuery).toBe("Go");
    expect(useChatStore.getState().matchedConversationIds).toEqual(["conv-go"]);
    expect(harness.spies.readConversation).not.toHaveBeenCalledWith("conv-fts");

    fireEvent.click(screen.getByTestId("command-item-conversation:conv-fts"));
    await waitFor(() => {
      expect(harness.spies.readConversation).toHaveBeenCalledWith("conv-fts");
      expect(useChatStore.getState().activeConversationId).toBe("conv-fts");
    });
    expect(useNavigationStore.getState().activeWorkspace).toBe("chat");
    expect(screen.queryByTestId("command-palette")).toBeNull();
    // Sidebar search state was never overwritten or re-triggered on close
    expect(useChatStore.getState().searchQuery).toBe("Go");
    expect(useChatStore.getState().matchedConversationIds).toEqual(["conv-go"]);
  });

  it("navigates workspaces, toggles sidebar, records session-only recent commands (zero localStorage), and guards IME Enter", async () => {
    const setItemSpy = vi.spyOn(Storage.prototype, "setItem");
    const harness = await renderWithHost();

    expect(useNavigationStore.getState().chatSidebarOpen).toBe(true);
    pressCtrlK();
    fireEvent.click(screen.getByTestId("command-item-action:toggle-sidebar"));
    expect(useNavigationStore.getState().chatSidebarOpen).toBe(false);
    expect(getRecentCommandIds()).toEqual(["action:toggle-sidebar"]);

    // Next empty-query open surfaces the recently executed command at the top
    pressCtrlK();
    expect(optionLabels("最近使用")[0]).toContain("展开/收起侧栏");
    fireEvent.click(screen.getByTestId("command-item-action:go-usage"));
    expect(useNavigationStore.getState().activeWorkspace).toBe("usage");
    expect(getRecentCommandIds().slice(0, 2)).toEqual([
      "action:go-usage",
      "action:toggle-sidebar",
    ]);
    expect(setItemSpy).not.toHaveBeenCalled();

    pressCtrlK();
    fireEvent.change(paletteInput(), { target: { value: "codex" } });
    expect(optionLabels("模型")[0]).toContain("gpt-5-codex");

    // IME composition: Enter is swallowed
    fireEvent.keyDown(paletteInput(), { key: "Enter", keyCode: 229 });
    expect(harness.spies.selectModel).not.toHaveBeenCalled();
    expect(screen.getByTestId("command-palette")).toBeInTheDocument();

    fireEvent.keyDown(paletteInput(), { key: "Enter" });
    await waitFor(() => {
      expect(harness.spies.selectModel).toHaveBeenCalledWith(
        "gpt-5-codex",
        "automatic",
      );
    });
    expect(screen.queryByTestId("command-palette")).toBeNull();

    pressCtrlK();
    fireEvent.change(paletteInput(), { target: { value: "主题" } });
    expect(optionLabels("操作")[0]).toContain("当前：跟随系统");
    fireEvent.keyDown(paletteInput(), { key: "Enter" });
    expect(useNavigationStore.getState().themeMode).toBe("light");

    pressCtrlK();
    fireEvent.change(paletteInput(), { target: { value: "zzzz不存在" } });
    expect(screen.getByTestId("command-palette-empty")).toHaveTextContent(
      "没有匹配的结果",
    );
  });
});
