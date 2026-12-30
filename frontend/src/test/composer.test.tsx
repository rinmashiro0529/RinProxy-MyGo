import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import type { ChatSummary } from "@/bindings/system";
import { ChatComposer } from "@/features/chat/composer";
import {
  formatFriendlyModelName,
  formatModelTokenLimit,
  ModelPicker,
} from "@/features/chat/model-picker";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";

const SKILLS = [
  { command: "translate", title: "双语精准互译" },
  { command: "summarize", title: "提炼核心要点" },
  { command: "polish", title: "润色文字表达" },
];

function textarea(): HTMLTextAreaElement {
  return screen.getByLabelText("对话消息输入框") as HTMLTextAreaElement;
}

function summary(id: string): ChatSummary {
  return {
    id,
    version: "3",
    title: id,
    placeholder: false,
    server: "",
    summary: "",
    messageCount: "0",
    lastState: "completed",
    webSearch: false,
    updatedAt: "1795800000000",
    lastMessageAt: "1795800000000",
    pinned: false,
    folderId: "",
  };
}

function switchConversation(id: string | null) {
  act(() => {
    useChatStore.setState({ activeConversationId: id });
  });
}

describe("ChatComposer (C6 / C7)", () => {
  beforeEach(() => {
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    useChatStore.getState().resetChatForTest();
  });

  it("auto-resizes between 1 and 10 rows from scrollHeight and offers the expand dialog past 2 lines", () => {
    render(<ChatComposer onSend={() => {}} />);
    const el = textarea();
    let contentHeight = 22;
    Object.defineProperty(el, "scrollHeight", {
      configurable: true,
      get: () => contentHeight,
    });

    fireEvent.change(el, { target: { value: "一行" } });
    expect(el).toHaveAttribute("data-rows", "1");
    expect(el.style.height).toBe("22px");
    expect(screen.queryByTestId("chat-composer-expand-btn")).toBeNull();

    contentHeight = 88;
    fireEvent.change(el, { target: { value: "1\n2\n3\n4" } });
    expect(el).toHaveAttribute("data-rows", "4");
    expect(el.style.height).toBe("88px");
    expect(el.style.overflowY).toBe("hidden");

    contentHeight = 600;
    fireEvent.change(el, { target: { value: "很长\n".repeat(30) } });
    expect(el).toHaveAttribute("data-rows", "10");
    expect(el.style.height).toBe("220px");
    expect(el.style.overflowY).toBe("auto");

    fireEvent.click(screen.getByTestId("chat-composer-expand-btn"));
    const dialog = screen.getByTestId("chat-composer-expand-dialog");
    const big = within(dialog).getByLabelText("展开编辑消息");
    expect(big).toHaveValue("很长\n".repeat(30));
    fireEvent.change(big, { target: { value: "在大编辑器里改写" } });
    expect(el).toHaveValue("在大编辑器里改写");
  });

  it("opens the / skill listbox and drives it with ArrowUp/ArrowDown, Enter/Tab and Esc via aria-activedescendant", () => {
    const onSend = vi.fn();
    render(<ChatComposer onSend={onSend} skills={SKILLS} />);
    const el = textarea();

    fireEvent.change(el, { target: { value: "/" } });
    const listbox = screen.getByRole("listbox", { name: "技能" });
    const options = within(listbox).getAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual([
      "/translate双语精准互译",
      "/summarize提炼核心要点",
      "/polish润色文字表达",
    ]);
    expect(el).toHaveAttribute("aria-controls", listbox.id);
    expect(el).toHaveAttribute("aria-activedescendant", options[0]!.id);
    expect(options[0]).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(el, { key: "ArrowDown" });
    expect(el).toHaveAttribute("aria-activedescendant", options[1]!.id);
    fireEvent.keyDown(el, { key: "ArrowDown" });
    fireEvent.keyDown(el, { key: "ArrowDown" });
    // Wraps around to the first option.
    expect(el).toHaveAttribute("aria-activedescendant", options[0]!.id);
    fireEvent.keyDown(el, { key: "ArrowUp" });
    expect(el).toHaveAttribute(
      "aria-activedescendant",
      within(screen.getByRole("listbox")).getAllByRole("option")[2]!.id,
    );

    // Enter confirms the active skill instead of sending.
    fireEvent.keyDown(el, { key: "Enter" });
    expect(el).toHaveValue("/polish ");
    expect(onSend).not.toHaveBeenCalled();
    expect(screen.queryByRole("listbox")).toBeNull();

    // Tab also confirms; filtering narrows by prefix.
    fireEvent.change(el, { target: { value: "/su" } });
    expect(within(screen.getByRole("listbox")).getAllByRole("option")).toHaveLength(1);
    fireEvent.keyDown(el, { key: "Tab" });
    expect(el).toHaveValue("/summarize ");

    // Esc closes without changing the draft and without sending.
    fireEvent.change(el, { target: { value: "/" } });
    expect(screen.getByRole("listbox")).toBeInTheDocument();
    fireEvent.keyDown(el, { key: "Escape" });
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(el).toHaveValue("/");
    expect(el).not.toHaveAttribute("aria-activedescendant");

    // Navigation keys during IME composition belong to the IME.
    fireEvent.change(el, { target: { value: "/t" } });
    fireEvent.compositionStart(el);
    fireEvent.keyDown(el, { key: "Enter" });
    expect(el).toHaveValue("/t");
    fireEvent.compositionEnd(el);
    expect(onSend).not.toHaveBeenCalled();
  });

  it("uses one Send/Stop slot: shows Stop while generating and Send otherwise", () => {
    const onStop = vi.fn();
    const onSend = vi.fn();
    const { rerender } = render(
      <ChatComposer onSend={onSend} isGenerating onStop={onStop} />,
    );
    expect(screen.queryByTestId("chat-send-message-btn")).toBeNull();
    fireEvent.click(screen.getByTestId("chat-stop-generation-btn"));
    expect(onStop).toHaveBeenCalledTimes(1);

    rerender(<ChatComposer onSend={onSend} isGenerating={false} onStop={onStop} />);
    expect(screen.queryByTestId("chat-stop-generation-btn")).toBeNull();
    const send = screen.getByTestId("chat-send-message-btn");
    expect(send).toBeDisabled();
    fireEvent.change(textarea(), { target: { value: "你好" } });
    fireEvent.click(send);
    expect(onSend).toHaveBeenCalledWith("你好");
  });

  it("keeps a draft per conversation in memory (A → B → A), clears it on a successful send and restores it on failure", async () => {
    let result: unknown = { operationId: "op-1" };
    const onSend = vi.fn(() => Promise.resolve(result));
    switchConversation("conv-a");
    render(<ChatComposer onSend={onSend} />);

    fireEvent.change(textarea(), { target: { value: "草稿 A" } });
    switchConversation("conv-b");
    expect(textarea()).toHaveValue("");
    fireEvent.change(textarea(), { target: { value: "草稿 B" } });
    switchConversation("conv-a");
    expect(textarea()).toHaveValue("草稿 A");
    switchConversation(null);
    expect(textarea()).toHaveValue("");
    switchConversation("conv-b");
    expect(textarea()).toHaveValue("草稿 B");

    // Successful send clears the draft for good.
    await act(async () => {
      fireEvent.keyDown(textarea(), { key: "Enter" });
    });
    expect(onSend).toHaveBeenLastCalledWith("草稿 B");
    expect(textarea()).toHaveValue("");
    switchConversation("conv-a");
    switchConversation("conv-b");
    expect(textarea()).toHaveValue("");

    // A failed send (store returns null) puts the text back.
    result = null;
    fireEvent.change(textarea(), { target: { value: "会失败的消息" } });
    await act(async () => {
      fireEvent.keyDown(textarea(), { key: "Enter" });
    });
    expect(textarea()).toHaveValue("会失败的消息");
  });

  it("toggles web search for the next new conversation and for any active conversation via setWebSearch", () => {
    const setWebSearch = vi.fn(async () => true);
    const update = vi.fn(async () => true);
    const originalSet = useChatStore.getState().setWebSearch;
    const originalUpdate = useChatStore.getState().updateConversationSettings;
    onTestFinished(() =>
      useChatStore.setState({
        setWebSearch: originalSet,
        updateConversationSettings: originalUpdate,
      }),
    );
    act(() => {
      useChatStore.setState({
        chatHostAvailable: true,
        setWebSearch,
        updateConversationSettings: update,
      });
    });
    render(<ChatComposer onSend={() => {}} />);
    const toggle = screen.getByTestId("chat-composer-websearch-toggle");

    expect(toggle).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(toggle);
    expect(useChatStore.getState().pendingNewWebSearch).toBe(true);
    expect(toggle).toHaveAttribute("aria-pressed", "true");
    expect(setWebSearch).not.toHaveBeenCalled();

    // Active historical conversation without knownSystemPrompts entry: still enabled and calls setWebSearch directly.
    act(() => {
      useChatStore.setState({ activeConversationId: "conv-x", activeSummary: summary("conv-x") });
    });
    expect(toggle).toBeEnabled();
    fireEvent.click(toggle);
    expect(setWebSearch).toHaveBeenCalledWith(true);
    expect(update).not.toHaveBeenCalled();
  });

  it("ArrowUp in an empty composer asks to edit the last user message", () => {
    const onEditLast = vi.fn(() => true);
    render(<ChatComposer onSend={() => {}} onEditLast={onEditLast} />);
    fireEvent.change(textarea(), { target: { value: "有内容" } });
    fireEvent.keyDown(textarea(), { key: "ArrowUp" });
    expect(onEditLast).not.toHaveBeenCalled();
    fireEvent.change(textarea(), { target: { value: "" } });
    fireEvent.keyDown(textarea(), { key: "ArrowUp" });
    expect(onEditLast).toHaveBeenCalledTimes(1);
  });

  it("renders hero floating composer with 2 initial rows, concise placeholder, and permanent websearch toggle", () => {
    render(<ChatComposer onSend={() => {}} variant="hero" />);
    const el = textarea();
    expect(el).toHaveAttribute("data-rows", "2");
    expect(el).toHaveAttribute("placeholder", "输入消息，按 / 使用技能");
    expect(screen.getByTestId("chat-composer-websearch-toggle")).toBeInTheDocument();
    expect(screen.getByTestId("chat-composer-image-btn")).toBeInTheDocument();
  });

  it("upgrades ModelPicker with ProviderIcon, compact token caps, full keyboard nav + IME guard, empty refresh, and <640px Sheet (LNK-10)", async () => {
    expect(formatFriendlyModelName("claude-sonnet-4-20250514")).toBe("Claude Sonnet 4");
    expect(formatFriendlyModelName("gpt-5-codex")).toBe("GPT-5 Codex");
    expect(formatModelTokenLimit(200000)).toBe("200K");
    expect(formatModelTokenLimit(64000)).toBe("64K");
    expect(formatModelTokenLimit(32768)).toBe("32K");

    const selectModel = vi.fn(async () => true);
    const refreshModels = vi.fn(async () => []);
    const originalMatchMedia = window.matchMedia;
    onTestFinished(() => {
      window.matchMedia = originalMatchMedia;
    });

    // 1. Empty catalog -> offers one-click [刷新模型目录] button.
    act(() => {
      useChatStore.setState({
        selectModel,
        refreshModels,
        inferenceState: {
          epoch: "1",
          credentialRevision: "1",
          bound: true,
          options: [],
          models: [],
          modelId: "",
          effort: "medium",
        },
      });
    });

    const { rerender } = render(<ModelPicker />);
    fireEvent.click(screen.getByTestId("chat-model-picker-trigger"));
    const refreshBtn = await screen.findByTestId("chat-model-picker-refresh-btn");
    fireEvent.click(refreshBtn);
    expect(refreshModels).toHaveBeenCalledTimes(1);

    // 2. Populated catalog -> keyboard navigation (`ArrowDown` / `End` / `Home` / `Enter`) + IME 229 guard.
    act(() => {
      useChatStore.setState((s) => ({
        inferenceState: {
          ...s.inferenceState,
          models: [
            {
              id: "claude-sonnet-4-20250514",
              owned_by: "anthropic",
              contextWindow: 200000,
              max_output_tokens: 64000,
            },
            {
              id: "gpt-5-codex",
              owned_by: "openai",
              contextWindow: 128000,
              max_output_tokens: 32768,
            },
            {
              id: "gemini-2.5-pro",
              owned_by: "google",
              contextWindow: 1000000,
              max_output_tokens: 65536,
            },
          ],
          modelId: "claude-sonnet-4-20250514",
          effort: "high",
        },
      }));
    });

    const search = screen.getByTestId("chat-model-picker-search");
    expect(screen.getByTestId("chat-model-ctx-claude-sonnet-4-20250514")).toHaveTextContent("200K");
    expect(screen.getByTestId("chat-model-out-claude-sonnet-4-20250514")).toHaveTextContent("输出 64K");
    expect(screen.getByTestId("chat-model-ctx-gemini-2.5-pro")).toHaveTextContent("1M");

    // IME composition Enter (`keyCode: 229` or `isComposing: true`) MUST NOT select model!
    fireEvent.keyDown(search, { key: "Enter", keyCode: 229 });
    fireEvent.keyDown(search, { key: "Enter", isComposing: true });
    expect(selectModel).not.toHaveBeenCalled();

    // Navigate down -> End -> Home -> ArrowDown -> Enter selects `gpt-5-codex`
    fireEvent.keyDown(search, { key: "End" });
    expect(screen.getByTestId("chat-model-option-gemini-2.5-pro")).toHaveAttribute(
      "data-highlighted",
      "true",
    );
    fireEvent.keyDown(search, { key: "Home" });
    expect(screen.getByTestId("chat-model-option-claude-sonnet-4-20250514")).toHaveAttribute(
      "data-highlighted",
      "true",
    );
    fireEvent.keyDown(search, { key: "ArrowDown" });
    expect(screen.getByTestId("chat-model-option-gpt-5-codex")).toHaveAttribute(
      "data-highlighted",
      "true",
    );
    fireEvent.keyDown(search, { key: "Enter" });
    expect(selectModel).toHaveBeenCalledWith("gpt-5-codex", "high");

    // 3. Narrow viewport (<640px) automatically renders a Sheet selector.
    window.matchMedia = ((query: string): MediaQueryList => ({
      matches: query === "(max-width: 639px)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    })) as typeof window.matchMedia;

    rerender(<ModelPicker />);
    fireEvent.click(screen.getByTestId("chat-model-picker-trigger"));
    const sheet = await screen.findByTestId("chat-model-picker-sheet");
    expect(within(sheet).getByTestId("chat-model-picker-search")).toBeInTheDocument();
    await waitFor(() => {
      expect(within(sheet).getByTestId("chat-model-option-gemini-2.5-pro")).toBeInTheDocument();
    });
  });
});
