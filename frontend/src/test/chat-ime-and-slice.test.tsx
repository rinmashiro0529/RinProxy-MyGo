import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatMessage } from "@/bindings/system";
import { useChatSpikeStore } from "@/dev/chat-spike-store";
import { ChatSpikeWorkbench } from "@/dev/chat-spike-workbench";
import { ChatHostMessageRow } from "@/features/chat/chat-host-message-row";
import { ChatComposer } from "@/features/chat/chat-workspace";
import { MessageList } from "@/features/chat/message-list";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { installObserverMocks } from "./helpers/observers";

function makeHostMessage(index: number): ChatMessage {
  return {
    id: `m-${index}`,
    seq: String(index),
    role: index % 2 === 0 ? "user" : "assistant",
    state: "completed",
    text: `第 ${index} 条消息`,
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
  };
}

describe("Chat IME composition guard & slice-isolated streaming", () => {
  let observers: ReturnType<typeof installObserverMocks>;

  beforeEach(() => {
    observers = installObserverMocks();
    useChatSpikeStore.getState().resetChatSpike();
    useChatStore.getState().resetChatForTest();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    useChatStore.getState().resetChatForTest();
  });

  it("does NOT trigger send when Enter is pressed during CJK IME composition", () => {
    const onSend = vi.fn();
    render(<ChatComposer onSend={onSend} />);

    const textarea = screen.getByLabelText("对话消息输入框");
    fireEvent.change(textarea, { target: { value: "ceshi中文输入" } });

    // 1. Native `isComposing: true`
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
      isComposing: true,
    });
    expect(onSend).not.toHaveBeenCalled();

    // 2. Composition lifecycle (`compositionStart` -> `Enter` -> `compositionEnd`)
    const composerRoot = screen.getByTestId("chat-composer");
    expect(composerRoot).toHaveAttribute("data-ime-composing", "false");
    fireEvent.compositionStart(textarea);
    expect(composerRoot).toHaveAttribute("data-ime-composing", "true");
    fireEvent.keyDown(textarea, { key: "Enter", code: "Enter" });
    expect(onSend).not.toHaveBeenCalled();

    // 3. Classic WebView2 / Chromium IME keyCode 229
    fireEvent.compositionEnd(textarea);
    expect(composerRoot).toHaveAttribute("data-ime-composing", "false");
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
      keyCode: 229,
    });
    expect(onSend).not.toHaveBeenCalled();

    // 4. Shift+Enter newline must not submit
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
      shiftKey: true,
    });
    expect(onSend).not.toHaveBeenCalled();

    // 5. Clean Enter after compositionEnd submits once and clears textarea
    fireEvent.keyDown(textarea, { key: "Enter", code: "Enter" });
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(onSend).toHaveBeenCalledWith("ceshi中文输入");
    expect(textarea).toHaveValue("");
    // The guard is an attribute now, never visible implementation copy.
    expect(document.body.textContent).not.toContain("IME：");
  });

  it("re-renders only the active streaming message and shows jump-to-bottom when scrolled up", () => {
    // The streaming drill is a dev-only workbench (D3 / C13), mounted directly here.
    render(<ChatSpikeWorkbench />);

    const seedMsgEl = screen.getByTestId("chat-message-msg-user-seed-1");
    expect(seedMsgEl.getAttribute("data-render-count")).toBe("1");

    let streamInfo!: ReturnType<
      ReturnType<typeof useChatSpikeStore.getState>["startSyntheticStream"]
    >;

    act(() => {
      streamInfo = useChatSpikeStore
        .getState()
        .startSyntheticStream(undefined, false);
    });

    const activeEl = screen.getByTestId(
      `chat-message-${streamInfo.messageId}`,
    );
    const initialActiveRenders = Number(
      activeEl.getAttribute("data-render-count"),
    );

    act(() => {
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch: streamInfo.epoch,
        operationId: streamInfo.operationId,
        seq: 1,
        kind: "delta",
        payload: { deltaText: "增量块 1 " },
      });
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch: streamInfo.epoch,
        operationId: streamInfo.operationId,
        seq: 2,
        kind: "delta",
        payload: { deltaText: "增量块 2" },
      });
    });

    // Historical message did NOT re-render!
    expect(seedMsgEl.getAttribute("data-render-count")).toBe("1");
    // Active streaming message DID re-render with updated content
    expect(Number(activeEl.getAttribute("data-render-count"))).toBeGreaterThan(
      initialActiveRenders,
    );
    expect(activeEl).toHaveTextContent("增量块 1 增量块 2");

    // Simulate user scrolling upward away from bottom
    const viewport = screen.getByTestId("chat-scroll-viewport");
    Object.defineProperty(viewport, "scrollHeight", {
      value: 1400,
      configurable: true,
    });
    Object.defineProperty(viewport, "clientHeight", {
      value: 400,
      configurable: true,
    });
    Object.defineProperty(viewport, "scrollTop", {
      value: 120,
      writable: true,
      configurable: true,
    });

    fireEvent.scroll(viewport);

    const jumpBtn = screen.getByTestId("chat-jump-to-bottom");
    expect(jumpBtn).toBeInTheDocument();

    fireEvent.click(jumpBtn);
    expect(viewport.scrollTop).toBe(1400);
    expect(
      screen.queryByTestId("chat-jump-to-bottom"),
    ).not.toBeInTheDocument();

    // The viewport is the polite live log, and the bottom sentinel is watched by IntersectionObserver.
    expect(viewport).toHaveAttribute("role", "log");
    expect(viewport).toHaveAttribute("aria-live", "polite");
    const [sentinel] = observers.observedIntersectionTargets();
    expect(sentinel).toBeDefined();
    expect(viewport.contains(sentinel!)).toBe(true);

    // Sentinel leaving the viewport stops following; returning re-pins.
    act(() => observers.intersect(sentinel!, false));
    expect(screen.getByTestId("chat-jump-to-bottom")).toBeInTheDocument();
    act(() => observers.intersect(sentinel!, true));
    expect(screen.queryByTestId("chat-jump-to-bottom")).toBeNull();
  });

  it("virtualizes long transcripts: 500 messages keep at most 40 message nodes in the DOM, including the tail", () => {
    const messages = Array.from({ length: 500 }, (_, i) => makeHostMessage(i));
    act(() => {
      useChatStore.setState({
        messageIds: messages.map((m) => m.id),
        messagesById: Object.fromEntries(messages.map((m) => [m.id, m])),
      });
    });
    const ids = useChatStore.getState().messageIds;

    render(
      <div style={{ height: 800 }}>
        <MessageList
          ids={ids}
          renderItem={(id, index) => (
            <ChatHostMessageRow
              messageId={id}
              isTailMessage={index === ids.length - 1}
              isConversationBusy={false}
            />
          )}
        />
      </div>,
    );

    const rendered = document.querySelectorAll('article[data-testid^="chat-message-"]');
    expect(rendered.length).toBeGreaterThan(0);
    expect(rendered.length).toBeLessThanOrEqual(40);
    // Last 2 messages are always mounted regardless of scroll position.
    expect(screen.getByTestId("chat-message-m-499")).toBeInTheDocument();
    expect(screen.getByTestId("chat-message-m-498")).toBeInTheDocument();
    expect(screen.getByTestId("chat-message-m-0")).toBeInTheDocument();
  });

  it("preserves cached > 0 item heights while hidden and re-measures via rAF on return, recomputeKey change, or >4px width resize (LNK-03)", () => {
    const originalOffsetHeight = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      "offsetHeight",
    );
    let simulatedRowHeight = 460;
    const rafCallbacks: FrameRequestCallback[] = [];
    vi.spyOn(window, "requestAnimationFrame").mockImplementation((cb) => {
      rafCallbacks.push(cb);
      return rafCallbacks.length;
    });
    const flushRaf = () => {
      while (rafCallbacks.length > 0) {
        const next = rafCallbacks.shift();
        next?.(16);
      }
    };

    Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
      configurable: true,
      get(this: HTMLElement) {
        if (this.hasAttribute("data-item-key")) {
          return simulatedRowHeight;
        }
        return originalOffsetHeight?.get ? originalOffsetHeight.get.call(this) : 0;
      },
    });

    try {
      const ids = ["row-1", "row-2"];
      const { rerender } = render(
        <div style={{ height: 800 }}>
          <MessageList
            ids={ids}
            isActive={true}
            recomputeKey="15-false-bubbles"
            renderItem={(id) => <div data-testid={`item-${id}`}>{id}</div>}
          />
        </div>,
      );
      act(() => flushRaf());

      const firstWrapper = document.querySelector<HTMLElement>('[data-item-key="row-1"]')!;
      const secondWrapper = document.querySelector<HTMLElement>('[data-item-key="row-2"]')!;
      // Visible pass measured 460px -> second item starts at 460px (not 140px).
      expect(secondWrapper.style.transform).toBe("translateY(460px)");

      // Hide workspace (`display: none` -> offsetHeight & ResizeObserver report 0):
      // cached 460px MUST be preserved rather than collapsing to 140px!
      simulatedRowHeight = 0;
      act(() => {
        observers.resize(firstWrapper, 0, 0);
      });
      rerender(
        <div style={{ height: 800 }}>
          <MessageList
            ids={[...ids]}
            isActive={false}
            recomputeKey="15-false-bubbles"
            renderItem={(id) => <div data-testid={`item-${id}`}>{id}</div>}
          />
        </div>,
      );
      act(() => flushRaf());
      expect(
        document.querySelector<HTMLElement>('[data-item-key="row-2"]')!.style.transform,
      ).toBe("translateY(460px)");

      // Return to active workspace with new typography height (540px) -> re-measures on rAF!
      simulatedRowHeight = 540;
      rerender(
        <div style={{ height: 800 }}>
          <MessageList
            ids={ids}
            isActive={true}
            recomputeKey="16-true-bubbles"
            renderItem={(id) => <div data-testid={`item-${id}`}>{id}</div>}
          />
        </div>,
      );
      act(() => flushRaf());
      expect(
        document.querySelector<HTMLElement>('[data-item-key="row-2"]')!.style.transform,
      ).toBe("translateY(540px)");

      // Width resize > 4px triggers rAF re-measure to updated height (610px).
      const viewport = screen.getByTestId("chat-scroll-viewport");
      act(() => observers.resize(viewport, 720, 800));
      simulatedRowHeight = 610;
      act(() => {
        observers.resize(viewport, 680, 800);
        flushRaf();
      });
      expect(
        document.querySelector<HTMLElement>('[data-item-key="row-2"]')!.style.transform,
      ).toBe("translateY(610px)");
    } finally {
      if (originalOffsetHeight) {
        Object.defineProperty(HTMLElement.prototype, "offsetHeight", originalOffsetHeight);
      }
    }
  });
});
