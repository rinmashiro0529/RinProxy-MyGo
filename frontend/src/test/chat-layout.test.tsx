import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/app";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { resetWorkspaceBridgeClient, setWorkspaceBridgeClient } from "@/lib/bridge-client";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { installObserverMocks } from "./helpers/observers";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

const SCROLL_CLASS = /(^|\s)overflow(-y)?-(auto|scroll)(\s|$)/;

/** Scroll containers between `el` and `#workspace-main` (exclusive). */
function scrollAncestors(el: Element): Element[] {
  const out: Element[] = [];
  let node = el.parentElement;
  while (node && node.id !== "workspace-main") {
    if (SCROLL_CLASS.test(node.getAttribute("class") ?? "")) {
      out.push(node);
    }
    node = node.parentElement;
  }
  return out;
}

function setupChatHarness() {
  const harness = createShellHarness({
    summaries: [
      makeShellSummary({ id: "conv-go", title: "Go 并发协调器设计", messageCount: "1" }),
    ],
    models: [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }],
  });
  // A non-empty transcript: an empty conversation shows the centered empty state (C9) instead.
  harness.spies.readConversation.mockImplementation(async (conversationId: string) => ({
    systemPrompt: "",
    summary: makeShellSummary({ id: conversationId, title: "Go 并发协调器设计", messageCount: "1" }),
    messages: [
      {
        id: "u-1",
        seq: "0",
        role: "user",
        state: "completed",
        text: "分析三级信号量限流设计",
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
      },
    ],
  }));
  setWorkspaceBridgeClient(harness.client);
  return harness;
}

async function renderChat() {
  const harness = setupChatHarness();
  render(<App />);
  await waitFor(() => {
    expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
    expect(useChatStore.getState().activeConversationId).toBe("conv-go");
    expect(screen.getByTestId("chat-message-u-1")).toBeInTheDocument();
  });
  return harness;
}

describe("chat full-height layout & Claude Desktop single sidebar (C1 / S6)", () => {
  const originalMatchMedia = window.matchMedia;
  let observers: ReturnType<typeof installObserverMocks>;

  beforeEach(() => {
    window.matchMedia = originalMatchMedia;
    observers = installObserverMocks();
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
    vi.unstubAllGlobals();
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
  });

  it("never scrolls the outer page: #workspace-main and the frame clip, the message list is the only transcript scroller", async () => {
    await renderChat();

    const main = document.getElementById("workspace-main")!;
    expect(useNavigationStore.getState().activeWorkspace).toBe("chat");
    expect(main).toHaveClass("overflow-hidden");

    const chatPanel = document.querySelector('[data-workspace="chat"]')!;
    const frame = chatPanel.querySelector('[data-page-template="app-frame"]')!;
    expect(frame).toHaveClass("h-full", "overflow-hidden");
    expect(chatPanel.querySelector('[data-page-template="document"]')).toBeNull();

    const viewport = screen.getByTestId("chat-scroll-viewport");
    expect(viewport).toHaveClass("overflow-y-auto", "min-h-0", "flex-1");
    // The transcript scroller is not nested in another scroller …
    expect(scrollAncestors(viewport)).toEqual([]);
    // … and the composer and header sit outside every scroller, so both stay visible.
    expect(scrollAncestors(screen.getByLabelText("对话消息输入框"))).toEqual([]);
    expect(scrollAncestors(screen.getByTestId("chat-header"))).toEqual([]);

    // Fixed-height hacks are gone.
    const html = chatPanel.innerHTML;
    for (const hack of ["min-h-[36rem]", "h-[29rem]", "h-[31rem]"]) {
      expect(html).not.toContain(hack);
    }
  });

  it("hosts the conversation list in 232px mutually-exclusive LeftRail on Studio without duplicate column, collapses to 48px via Ctrl+[, and switches to 184px Nexus cabins", async () => {
    await renderChat();

    const leftRail = screen.getByTestId("left-rail");
    expect(leftRail).toHaveAttribute("data-lens", "studio");
    expect(leftRail).toHaveAttribute("data-width-px", "232");
    expect(leftRail).toHaveStyle({ width: "232px" });
    expect(within(leftRail).getByTestId("chat-conversation-sidebar")).toBeInTheDocument();
    // No duplicate inner chat sidebar column or redundant header toggle when desktop sidebar is expanded.
    expect(screen.queryByTestId("chat-sidebar-column")).toBeNull();
    expect(screen.queryByTestId("chat-toggle-sidebar-btn")).toBeNull();

    // Title exposes aria-describedby rename hint.
    const titleHeading = screen.getByTestId("chat-active-title");
    const describedById = titleHeading.getAttribute("aria-describedby");
    expect(describedById).toBeTruthy();
    expect(document.getElementById(describedById!)).toHaveTextContent("双击或按 F2 重命名对话");

    // Collapse to 48px icon rail via Ctrl+[ -> ChatHeader exposes expand button.
    fireEvent.keyDown(document.body, { key: "[", code: "BracketLeft", ctrlKey: true });
    expect(leftRail).toHaveAttribute("data-width-px", "48");
    expect(leftRail).toHaveStyle({ width: "48px" });
    expect(leftRail).toHaveAttribute("data-collapsed", "true");
    expect(screen.queryByTestId("chat-conversation-sidebar")).toBeNull();
    const expandBtn = screen.getByTestId("chat-toggle-sidebar-btn");
    expect(expandBtn).toHaveAccessibleName("展开对话列表");

    // Re-expand from ChatHeader toggle button.
    fireEvent.click(expandBtn);
    expect(leftRail).toHaveAttribute("data-width-px", "232");
    expect(leftRail).toHaveStyle({ width: "232px" });
    expect(within(leftRail).getByTestId("chat-conversation-sidebar")).toBeInTheDocument();

    // Switching to Nexus swaps LeftRail exclusively to 184px 4-cabin rail (zero chat list).
    act(() => {
      useNavigationStore.getState().setWorkspace("quotas");
    });
    expect(useNavigationStore.getState().activeLens).toBe("nexus");
    expect(leftRail).toHaveAttribute("data-lens", "nexus");
    expect(leftRail).toHaveAttribute("data-width-px", "184");
    expect(within(leftRail).queryByTestId("chat-conversation-sidebar")).toBeNull();

    // Switching back to Studio restores the 232px conversation sidebar cleanly.
    fireEvent.click(
      within(screen.getByTestId("lens-switcher")).getByRole("button", {
        name: "对话",
      }),
    );
    expect(useNavigationStore.getState().activeWorkspace).toBe("chat");
    expect(leftRail).toHaveAttribute("data-width-px", "232");
    expect(within(leftRail).getByTestId("chat-conversation-sidebar")).toBeInTheDocument();
  });

  it("moves conversation list into a zero-padding left Sheet drawer on standalone <900px mounts while desktop AppShell keeps LeftRail", async () => {
    setupChatHarness();
    const { unmount } = render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
    });

    const layout = screen.getByTestId("chat-layout");
    expect(layout).toHaveAttribute("data-layout", "wide");
    expect(screen.getByTestId("left-rail")).toBeInTheDocument();
    expect(screen.queryByTestId("chat-sidebar-column")).toBeNull();
    unmount();

    // Standalone `<ChatWorkspace />` fallback: renders column at 1280px and Sheet below 900px.
    useNavigationStore.getState().resetNavigationForTest();
    render(<ChatWorkspace />);
    await waitFor(() => {
      expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
    });
    const standaloneLayout = screen.getByTestId("chat-layout");
    act(() => observers.resize(standaloneLayout, 1280));
    expect(standaloneLayout).toHaveAttribute("data-layout", "wide");
    expect(screen.getByTestId("chat-sidebar-column")).toHaveClass("w-[260px]");

    act(() => observers.resize(standaloneLayout, 720));
    expect(standaloneLayout).toHaveAttribute("data-layout", "narrow");
    expect(screen.queryByTestId("chat-sidebar-column")).toBeNull();

    fireEvent.click(screen.getByTestId("chat-toggle-sidebar-btn"));
    const sheet = await screen.findByTestId("chat-sidebar-sheet");
    expect(sheet).toHaveAttribute("role", "dialog");
    expect(within(sheet).getByTestId("chat-conversation-sidebar")).toBeInTheDocument();

    // Picking a conversation closes the drawer.
    fireEvent.click(within(sheet).getByTestId("chat-select-conv-conv-go"));
    await waitFor(() => {
      expect(screen.queryByTestId("chat-sidebar-sheet")).toBeNull();
    });

    // Toggling navigation store chatSidebarOpen (as Ctrl+[ does via AppShell) drives the drawer in narrow mode.
    act(() => {
      useNavigationStore.getState().toggleChatSidebar();
    });
    expect(await screen.findByTestId("chat-sidebar-sheet")).toBeInTheDocument();
  });

  it("hydrates ConversationSettingsDialog prompt when knownSystemPrompts arrives asynchronously before user edits", async () => {
    await renderChat();
    act(() => {
      useChatStore.setState((s) => {
        const next = { ...s.knownSystemPrompts };
        delete next["conv-go"];
        return { knownSystemPrompts: next };
      });
    });

    fireEvent.keyDown(screen.getByTestId("chat-header-more-btn"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-header-settings-item"));

    const dialog = await screen.findByTestId("chat-conversation-settings-dialog");
    expect(dialog).toHaveTextContent("对话设置");
    const textarea = screen.getByTestId("chat-settings-system-prompt");
    expect(textarea).toHaveValue("");

    // Async hydration arrives before user edits -> updates textarea value automatically.
    act(() => {
      useChatStore.setState((s) => ({
        knownSystemPrompts: {
          ...s.knownSystemPrompts,
          "conv-go": "使用严谨简洁的架构术语回答",
        },
      }));
    });
    expect(textarea).toHaveValue("使用严谨简洁的架构术语回答");

    // Once user edits manually, subsequent store syncs do not overwrite user input.
    fireEvent.change(textarea, { target: { value: "用户手动修改后的设定" } });
    act(() => {
      useChatStore.setState((s) => ({
        knownSystemPrompts: {
          ...s.knownSystemPrompts,
          "conv-go": "滞后的旧推送设定",
        },
      }));
    });
    expect(textarea).toHaveValue("用户手动修改后的设定");
  });
});
