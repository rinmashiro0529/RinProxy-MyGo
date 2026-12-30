import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { App } from "@/app";
import type { ConnectionSnapshot, ImageHandle } from "@/bindings/system";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { matchShortcut, SHORTCUTS } from "@/lib/shortcuts";
import {
  applySkillCommandToDraft,
  getChatAttachments,
  getChatDraft,
  migrateChatDraftAndAttachments,
  requestFillSkillCommand,
  setChatDraft,
  useChatAttachmentsStore,
  useComposerSkillCommandStore,
} from "@/stores/chat-draft-store";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

const nav = () => useNavigationStore.getState();

function press(
  init: KeyboardEventInit & { key: string },
  target: Element = document.activeElement ?? document.body,
) {
  fireEvent.keyDown(target, init);
}

function composer(): HTMLTextAreaElement {
  const el = document.querySelector<HTMLTextAreaElement>(
    '[data-workspace="chat"] [data-chat-composer]',
  );
  if (!el) throw new Error("composer not mounted");
  return el;
}

describe("global shortcuts (B7 / S7)", () => {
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

  async function renderWithHost() {
    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-go", title: "Go 并发协调器设计" })],
      models: ["gpt-5-codex", "second"].map((id) => ({ id, owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 })),
    });
    setWorkspaceBridgeClient(harness.client);
    render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
      expect(useChatStore.getState().inferenceState.bound).toBe(true);
    });
    return harness;
  }

  function startGenerating() {
    act(() => {
      useChatStore.setState({
        activeConversationId: "conv-go",
        activeReceiptsByConv: {
          "conv-go": { epoch: "5", operationId: "op-live-9" },
        },
      });
    });
  }

  it("registers exactly the 7 required shortcuts", () => {
    expect(SHORTCUTS.map((s) => s.keys.join("+"))).toEqual([
      "Ctrl+K",
      "Ctrl+N",
      "Ctrl+Shift+M",
      "Ctrl+[",
      "Ctrl+,",
      "Esc",
      "Ctrl+/",
    ]);
  });

  it("Ctrl+K toggles the command palette, but never during IME composition (isComposing / keyCode 229)", async () => {
    await renderWithHost();
    composer().focus();

    press({ key: "k", ctrlKey: true, isComposing: true });
    press({ key: "k", ctrlKey: true, keyCode: 229 });
    expect(nav().commandPaletteOpen).toBe(false);
    expect(screen.queryByTestId("command-palette")).toBeNull();

    // Plain typing inside an input never triggers shortcuts
    press({ key: "k" }, composer());
    expect(nav().commandPaletteOpen).toBe(false);

    press({ key: "k", ctrlKey: true }, composer());
    expect(await screen.findByTestId("command-palette")).toBeInTheDocument();
    press({ key: "k", ctrlKey: true });
    await waitFor(() => {
      expect(screen.queryByTestId("command-palette")).toBeNull();
    });
  });

  it("Ctrl+N switches to chat and creates a conversation", async () => {
    const harness = await renderWithHost();
    await act(async () => { await useChatStore.getState().selectModel("second", "high"); });
    act(() => nav().setWorkspace("quotas"));

    press({ key: "n", ctrlKey: true });
    expect(nav().activeWorkspace).toBe("chat");
    await waitFor(() => {
      expect(harness.spies.createConversation).toHaveBeenCalledWith(false);
      expect(useChatStore.getState().inferenceState).toMatchObject({ modelId: "second", effort: "high" });
    });
  });

  it("Ctrl+Shift+M jumps to chat and opens the model picker with its search focused", async () => {
    await renderWithHost();
    act(() => nav().setWorkspace("usage"));

    press({ key: "M", ctrlKey: true, shiftKey: true });
    expect(nav().activeWorkspace).toBe("chat");
    expect(nav().modelPickerRequestTick).toBe(1);
    await waitFor(() => {
      expect(screen.getByTestId("chat-model-picker-search")).toHaveFocus();
    });
    expect(screen.getByTestId("chat-model-option-gpt-5-codex")).toBeInTheDocument();
  });

  it("Ctrl+[ toggles the conversation sidebar (works from inside the composer)", async () => {
    await renderWithHost();
    expect(screen.getByTestId("chat-conversation-sidebar")).toBeInTheDocument();

    press({ key: "[", code: "BracketLeft", ctrlKey: true }, composer());
    expect(nav().chatSidebarOpen).toBe(false);
    expect(screen.queryByTestId("chat-conversation-sidebar")).toBeNull();

    press({ key: "[", code: "BracketLeft", ctrlKey: true });
    expect(nav().chatSidebarOpen).toBe(true);
  });

  it("Ctrl+, opens settings", async () => {
    await renderWithHost();
    press({ key: ",", code: "Comma", ctrlKey: true });
    expect(nav().activeWorkspace).toBe("settings");
    expect(screen.getByTestId("connection-state-card")).toBeInTheDocument();
  });

  it("Ctrl+/ toggles the shortcuts help listing all 7 shortcuts", async () => {
    await renderWithHost();
    press({ key: "/", code: "Slash", ctrlKey: true });
    const help = await screen.findByTestId("shortcuts-help");
    expect(within(help).getAllByRole("listitem")).toHaveLength(7);
    press({ key: "/", code: "Slash", ctrlKey: true });
    await waitFor(() => {
      expect(screen.queryByTestId("shortcuts-help")).toBeNull();
    });
  });

  it("Esc stops the active generation only when focus is in the composer", async () => {
    const harness = await renderWithHost();
    startGenerating();

    // Focus elsewhere: Esc is not ours
    press({ key: "Escape" }, document.body);
    expect(harness.spies.stopGeneration).not.toHaveBeenCalled();

    composer().focus();
    press({ key: "Escape" }, composer());
    await waitFor(() => {
      expect(harness.spies.stopGeneration).toHaveBeenCalledWith("5", "op-live-9");
    });
  });

  it("Esc closes an open overlay first and does not stop generation", async () => {
    const harness = await renderWithHost();
    startGenerating();
    composer().focus();

    press({ key: "k", ctrlKey: true }, composer());
    const input = await screen.findByTestId("command-palette-input");
    press({ key: "Escape" }, input);

    await waitFor(() => {
      expect(screen.queryByTestId("command-palette")).toBeNull();
    });
    expect(harness.spies.stopGeneration).not.toHaveBeenCalled();
  });

  it("matchShortcut ignores Alt chords and requires exact Shift state", () => {
    const ev = (init: KeyboardEventInit) => new KeyboardEvent("keydown", init);
    expect(matchShortcut(ev({ key: "k", ctrlKey: true, altKey: true }))).toBeNull();
    expect(matchShortcut(ev({ key: "K", ctrlKey: true, shiftKey: true }))).toBeNull();
    expect(matchShortcut(ev({ key: "m", ctrlKey: true }))).toBeNull();
    expect(matchShortcut(ev({ key: "k", metaKey: true }))?.id).toBe("commandPalette");
  });

  it("blocks every global shortcut while the onboarding flow is present", async () => {
    const unconfigured: ConnectionSnapshot = {
      state: "unconfigured",
      epoch: "5",
      credentialRevision: "0",
      seq: "1",
      serverAddress: "",
      candidateAddress: "",
      intentId: "",
      isRememberedInVault: false,
      lastAttempt: "none",
      lastError: "",
      tainted: false,
    };
    const harness = createShellHarness();
    setWorkspaceBridgeClient({
      ...harness.client,
      connection: {
        ...harness.client.connection,
        getSnapshot: async () => unconfigured,
        restoreSaved: async () => unconfigured,
        watch(onEvent) {
          queueMicrotask(() =>
            onEvent({ version: 1, epoch: "5", operationId: "", seq: "1", kind: "snapshot", payload: unconfigured }),
          );
          return () => {};
        },
      },
    });
    useNavigationStore.getState().resetNavigationForTest({ onboardingDismissed: false });
    render(<App />);
    await screen.findByTestId("onboarding-flow");

    const modelPickerTick = nav().modelPickerRequestTick;
    press({ key: "k", ctrlKey: true });
    press({ key: "n", ctrlKey: true });
    press({ key: "M", ctrlKey: true, shiftKey: true });
    press({ key: "[", code: "BracketLeft", ctrlKey: true });
    press({ key: ",", code: "Comma", ctrlKey: true });
    press({ key: "/", code: "Slash", ctrlKey: true });

    expect(nav().commandPaletteOpen).toBe(false);
    expect(nav().shortcutsHelpOpen).toBe(false);
    expect(nav().activeWorkspace).toBe("chat");
    expect(nav().chatSidebarOpen).toBe(true);
    expect(nav().modelPickerRequestTick).toBe(modelPickerTick);
    expect(screen.queryByTestId("command-palette")).toBeNull();
  });

  it("queries conversation ids without mutating the sidebar search state", async () => {
    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-go", title: "Go 并发协调器设计" })],
    });
    setWorkspaceBridgeClient(harness.client);
    useChatStore.setState({
      searchQuery: "侧栏保留词",
      matchedConversationIds: ["keep-me"],
      isSearchingConversations: false,
    });

    await expect(useChatStore.getState().queryConversationIdsOnly("  Go 并发 ")).resolves.toEqual(["conv-go"]);
    expect(harness.spies.searchConversations).toHaveBeenCalledWith("Go 并发");
    expect(useChatStore.getState().searchQuery).toBe("侧栏保留词");
    expect(useChatStore.getState().matchedConversationIds).toEqual(["keep-me"]);
    expect(useChatStore.getState().isSearchingConversations).toBe(false);
  });

  it("migrates drafts and attachment handles exactly once into a created conversation", () => {
    const handle: ImageHandle = {
      handleId: "img-1",
      thumbnailDataUrl: "data:image/png;base64,x",
      width: 10,
      height: 10,
      expiresAt: "",
    };
    setChatDraft("new", "保留这段草稿");
    useChatAttachmentsStore.getState().setForKey("new", [handle]);

    migrateChatDraftAndAttachments("new", "conv-created");
    expect(getChatDraft("conv-created")).toBe("保留这段草稿");
    expect(getChatDraft("new")).toBe("");
    expect(getChatAttachments("conv-created").map((h) => h.handleId)).toEqual(["img-1"]);
    expect(getChatAttachments("new")).toEqual([]);

    migrateChatDraftAndAttachments("new", "conv-created");
    expect(getChatDraft("conv-created")).toBe("保留这段草稿");
    expect(getChatAttachments("conv-created")).toHaveLength(1);
  });

  it("computes skill command fills without discarding existing text", () => {
    expect(applySkillCommandToDraft("translate", "")).toBe("/translate ");
    expect(applySkillCommandToDraft(" summarize ", "帮我整理这段文字")).toBe("/summarize 帮我整理这段文字");
    expect(applySkillCommandToDraft("explain", "/polish 保留这段正文")).toBe("/explain 保留这段正文");
    expect(applySkillCommandToDraft("explain", "/polish")).toBe("/explain ");
  });

  it("publishes normalized skill command fill requests for the composer", () => {
    const before = useComposerSkillCommandStore.getState().tick;
    requestFillSkillCommand("/Translate");
    expect(useComposerSkillCommandStore.getState()).toMatchObject({
      command: "translate",
      tick: before + 1,
    });
    requestFillSkillCommand("   ");
    expect(useComposerSkillCommandStore.getState().tick).toBe(before + 1);
  });

  it("jumpToQuotaFilter enters the quota workspace with a transient preset query", () => {
    nav().jumpToQuotaFilter("  codex  ");
    expect(nav().activeWorkspace).toBe("quotas");
    expect(nav().visitedWorkspaces).toContain("quotas");
    expect(nav().quotaPresetSearch).toBe("codex");
    nav().clearQuotaPresetSearch();
    expect(nav().quotaPresetSearch).toBe("");
  });
});
