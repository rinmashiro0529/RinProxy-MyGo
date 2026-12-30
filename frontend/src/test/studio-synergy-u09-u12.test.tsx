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
import type {
  ChatConversation,
  ChatDeltaFrame,
  ChatMessage,
  ForkEligibility,
  ForkFromTraceRequest,
  ForkFromTraceResult,
  ImageHandle,
  LiveStreamSnapshot,
  PickImagesResult,
  StartArenaRequest,
  StartArenaResult,
} from "@/bindings/system";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { MessageList } from "@/features/chat/message-list";
import {
  isResponsesWireModel,
  resolveModelProphetHints,
} from "@/features/chat/model-picker";
import { ReasoningBlock } from "@/features/chat/reasoning-block";
import { useInspectorStore } from "@/features/inspector";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import {
  flushChatDraftSync,
  HOST_DRAFT_SYNC_DEBOUNCE_MS,
  resetChatDraftsForTest,
} from "@/stores/chat-draft-store";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { resetFleetBridgeClient, resetGatewayBridgeClient } from "@/stores/fleet-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { installObserverMocks } from "./helpers/observers";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

const SAMPLE_THUMB =
  "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAACf/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AVN//2Q==";

function makeImageHandle(id: string, ttlMs = 300_000): ImageHandle {
  return {
    handleId: id,
    thumbnailDataUrl: SAMPLE_THUMB,
    width: 800,
    height: 600,
    expiresAt: new Date(Date.now() + ttlMs).toISOString(),
  };
}

function makeChatMessage(
  overrides: Partial<ChatMessage> & Pick<ChatMessage, "id" | "role">,
): ChatMessage {
  return {
    seq: "1",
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
    modelId: "claude-sonnet-4-5",
    createdAt: "1795800000000",
    updatedAt: "1795800001000",
    versionIndex: 1,
    ...overrides,
  };
}

describe("Studio Synergy Gate · U09 ~ U12, Prophet ModelPicker, TraceMicroCapsule, ForkFromTrace & ADR-011 v2", () => {
  let observers: ReturnType<typeof installObserverMocks>;

  beforeEach(() => {
    observers = installObserverMocks();
    resetWorkspaceBridgeClient();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useInspectorStore.getState().resetInspectorForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useToastStore.getState().resetToastsForTest();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    resetWorkspaceBridgeClient();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
    useChatStore.getState().resetChatForTest();
    useInspectorStore.getState().resetInspectorForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useToastStore.getState().resetToastsForTest();
  });

  it("U09: Chinese IME composition (isComposing / keyCode 229 / active composition lifecycle) triggers 0 Send calls, loses 0 characters, and submits cleanly after compositionend", async () => {
    const convSummary = makeShellSummary({
      id: "conv-u09",
      version: "2",
      title: "U09 中文输入法保护",
      messageCount: "1",
    });
    const harness = createShellHarness({
      summaries: [convSummary],
      models: [
        {
          id: "claude-sonnet-4-5",
          owned_by: "anthropic",
          contextWindow: 200000,
          max_output_tokens: 64000,
        },
      ],
    });
    harness.spies.readConversation.mockResolvedValue({
      systemPrompt: "",
      summary: convSummary,
      messages: [
        makeChatMessage({ id: "u-0", seq: "0", role: "user", text: "你好" }),
      ],
    });
    setWorkspaceBridgeClient(harness.client);

    render(<App />);
    await screen.findByTestId("chat-message-u-0");

    const textarea = screen.getByLabelText(
      "对话消息输入框",
    ) as HTMLTextAreaElement;
    textarea.focus();

    // Begin Chinese pinyin composition
    fireEvent.compositionStart(textarea);
    fireEvent.change(textarea, { target: { value: "zhongwen shuru" } });
    textarea.setSelectionRange(8, 14);

    // 1. Enter with native `isComposing: true` -> 0 Send calls, text & cursor untouched
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
      isComposing: true,
    });
    expect(harness.spies.send).toHaveBeenCalledTimes(0);
    expect(textarea.value).toBe("zhongwen shuru");
    expect(textarea.selectionStart).toBe(8);
    expect(textarea.selectionEnd).toBe(14);

    // 2. Enter with WebView2 / Chromium `keyCode: 229` -> 0 Send calls
    fireEvent.change(textarea, { target: { value: "中文输入ce'shi" } });
    textarea.setSelectionRange(4, 10);
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
      keyCode: 229,
    });
    expect(harness.spies.send).toHaveBeenCalledTimes(0);
    expect(textarea.value).toBe("中文输入ce'shi");
    expect(textarea.selectionStart).toBe(4);
    expect(textarea.selectionEnd).toBe(10);

    // 3. Enter while composition is still active (`composingRef === true`) -> 0 Send calls
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
    });
    expect(harness.spies.send).toHaveBeenCalledTimes(0);

    // 4. Finish composition (`compositionEnd`) -> commits full Chinese phrase without auto-submitting
    fireEvent.change(textarea, { target: { value: "中文输入测试零丢字" } });
    fireEvent.compositionEnd(textarea);
    expect(harness.spies.send).toHaveBeenCalledTimes(0);
    expect(textarea.value).toBe("中文输入测试零丢字");

    // 5. Post-compositionEnd keyCode 229 residual keydown still guarded -> 0 Send calls
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
      keyCode: 229,
    });
    expect(harness.spies.send).toHaveBeenCalledTimes(0);

    // 6. Clean Enter after compositionEnd submits full text once!
    fireEvent.keyDown(textarea, {
      key: "Enter",
      code: "Enter",
    });
    await waitFor(() => {
      expect(harness.spies.send).toHaveBeenCalledTimes(1);
    });
    expect(harness.spies.send).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: { conversationId: "conv-u09", version: "2" },
        text: "中文输入测试零丢字",
      }),
    );
  });

  it("U10: across 1,000 streaming delta frames + Omni-Inspector L0 -> L1 -> pop -> close + singleflight getLiveSnapshot resync, <textarea> never remounts and preserves draft + cursor 100%", async () => {
    const convSummary = makeShellSummary({
      id: "conv-u10",
      version: "2",
      title: "U10 千帧流式零重挂",
      lastState: "streaming",
      messageCount: "2",
    });
    const harness = createShellHarness({
      summaries: [convSummary],
      models: [
        {
          id: "claude-sonnet-4-5",
          owned_by: "anthropic",
          contextWindow: 200000,
          max_output_tokens: 64000,
        },
      ],
    });
    harness.spies.readConversation.mockResolvedValue({
      systemPrompt: "",
      summary: convSummary,
      messages: [
        makeChatMessage({
          id: "u10-user",
          seq: "0",
          role: "user",
          text: "请连续输出 1000 帧流式增量",
        }),
        makeChatMessage({
          id: "u10-assistant",
          seq: "1",
          role: "assistant",
          state: "streaming",
          text: "",
        }),
      ],
    });

    const streamKey = "chat:conv-u10:gen-u10";
    const getLiveSnapshotSpy = vi.fn(
      async (requestedKey: string): Promise<LiveStreamSnapshot> => ({
        watermark: harness.makeEnvelope("local", requestedKey, "755"),
        snapshotHighWaterSeq: "755",
        conversationId: "conv-u10",
        messageId: "u10-assistant",
        operationId: "gen-u10",
        version: "2",
        source: "memory",
        active: true,
        state: "streaming",
        text: "权威内存快照对齐至755帧|",
        reasoning: "",
        usage: { ...EMPTY_TOKEN_COUNTS, input: "100", output: "755", total: "855" },
        steps: [],
      }),
    );

    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...harness.client.chat!,
        getLiveSnapshot: getLiveSnapshotSpy,
      },
    });

    // Controlled 16ms frame batcher clock for deterministic 1,000-frame ingestion
    let fakeNowMs = 1_000;
    const timerHolder: { flush: (() => void) | null } = { flush: null };
    useChatStore.getState().configureChatDeltaBatcherClock({
      now: () => fakeNowMs,
      schedule: (flush) => {
        timerHolder.flush = flush;
        return 1;
      },
      cancel: () => {
        timerHolder.flush = null;
      },
    });

    render(<App />);
    await screen.findByTestId("chat-message-u10-assistant");

    // Verify 720px prose reading anchor on CenterStage Studio message column
    const readingCol = screen.getByTestId("chat-reading-column");
    expect(readingCol).toHaveClass("w-full", "max-w-[720px]", "mx-auto", "px-6");

    const textareaBefore = screen.getByLabelText(
      "对话消息输入框",
    ) as HTMLTextAreaElement;
    textareaBefore.focus();
    fireEvent.change(textareaBefore, {
      target: { value: "持续编辑中的未发草稿 [光标锚点] 结尾" },
    });
    textareaBefore.setSelectionRange(11, 17);

    // Seed stream baseline at seq = 0
    act(() => {
      useChatStore
        .getState()
        .seedChatStreamBaseline(harness.makeEnvelope("local", streamKey, "0"));
    });

    for (let seq = 1; seq <= 1000; seq += 1) {
      // Simulate gap at 751..754 -> jump straight to 755 to trigger singleflight getLiveSnapshot resync!
      if (seq >= 751 && seq <= 754) {
        continue;
      }

      act(() => {
        useChatStore.getState().ingestChatDeltaFrame({
          envelope: harness.makeEnvelope("local", streamKey, String(seq)),
          conversationId: "conv-u10",
          generationId: "gen-u10",
          messageId: "u10-assistant",
          kind: seq === 1000 ? "completed" : "delta",
          textDelta: `t${seq} `,
        });
      });

      if (seq % 10 === 0 && timerHolder.flush) {
        fakeNowMs += 16;
        const flush = timerHolder.flush;
        timerHolder.flush = null;
        act(() => {
          flush();
        });
      }

      if (seq === 755) {
        // Let singleflight getLiveSnapshot resolve cleanly before frames 756..1000
        await waitFor(() => {
          expect(getLiveSnapshotSpy).toHaveBeenCalledTimes(1);
          expect(getLiveSnapshotSpy).toHaveBeenCalledWith(streamKey);
        });
      }

      if (seq === 200) {
        // Open Omni-Inspector at L0
        act(() => {
          useInspectorStore.getState().openWithEntry({
            level: "L0",
            id: "trace-u10",
            title: "claude-sonnet-4-5",
            data: {
              traceId: "trace-u10",
              nodeId: "local",
              nodeName: "本机 :8317",
              isRemote: false,
              metadataOnly: false,
              model: "claude-sonnet-4-5",
              status: 200,
              ttftMs: 180,
              totalDurationMs: 920,
              spans: [],
              tokens: { coldInput: 100, cacheRead: 400, cacheWrite: 0, output: 200 },
            },
          });
        });
        expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
          "data-inspector-level",
          "L0",
        );
      } else if (seq === 400) {
        // Push L0 -> L1
        act(() => {
          useInspectorStore.getState().pushEntry({
            level: "L1",
            id: "acc-u10",
            title: "claude-pro-01",
            data: {
              accountId: "acc-u10",
              displayName: "claude-pro-01",
              provider: "claude",
              nodeId: "local",
              status: "healthy",
              usedFraction: 0.35,
              elapsedFraction: 0.4,
              paceDeltaFraction: -0.05,
            },
          });
        });
        expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
          "data-inspector-level",
          "L1",
        );
      } else if (seq === 600) {
        // Pop L1 -> L0
        act(() => {
          useInspectorStore.getState().popEntry();
        });
        expect(screen.getByTestId("omni-inspector")).toHaveAttribute(
          "data-inspector-level",
          "L0",
        );
      } else if (seq === 900) {
        // Close Omni-Inspector completely
        act(() => {
          useInspectorStore.getState().closeInspector();
        });
        expect(screen.queryByTestId("omni-inspector")).toBeNull();
      }
    }

    // Strict DOM identity, draft value, and cursor selection preservation
    const textareaAfter = screen.getByLabelText(
      "对话消息输入框",
    ) as HTMLTextAreaElement;
    expect(textareaAfter).toBe(textareaBefore);
    expect(textareaAfter.value).toBe("持续编辑中的未发草稿 [光标锚点] 结尾");
    expect(textareaAfter.selectionStart).toBe(11);
    expect(textareaAfter.selectionEnd).toBe(17);

    // Authoritative snapshot at 755 + subsequent contiguous frames 756..1000 applied with 0 business resend
    const finalMsg = useChatStore.getState().messagesById["u10-assistant"]!;
    expect(finalMsg.state).toBe("completed");
    expect(finalMsg.text).toContain("权威内存快照对齐至755帧|");
    expect(finalMsg.text).toContain("t756 ");
    expect(finalMsg.text).toContain("t1000 ");
    expect(harness.spies.send).toHaveBeenCalledTimes(0);
  });

  it("U11: scrolling up (> 48px from bottom) sets followTail=false and compensates scrollTop across incoming streaming deltas and ReasoningBlock 180ms dwell -> collapse", () => {
    vi.useFakeTimers();

    const originalOffsetHeight = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      "offsetHeight",
    );
    const heightsByKey = new Map<string, number>([
      ["m-0", 380], // Message 0 starts with expanded reasoning (380px)
      ["m-1", 180],
      ["m-2", 180], // User's anchored reading message!
      ["m-3", 180],
      ["m-4", 220], // Active streaming tail message
    ]);

    Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
      configurable: true,
      get(this: HTMLElement) {
        const key = this.getAttribute("data-item-key");
        if (key && heightsByKey.has(key)) {
          return heightsByKey.get(key)!;
        }
        return originalOffsetHeight?.get ? originalOffsetHeight.get.call(this) : 0;
      },
    });

    try {
      const ids = ["m-0", "m-1", "m-2", "m-3", "m-4"];
      function ScrollAnchorHarness({
        m0ReasoningStreaming,
        tailText,
      }: {
        m0ReasoningStreaming: boolean;
        tailText: string;
      }) {
        return (
          <div style={{ height: 500 }}>
            <MessageList
              ids={ids}
              pinnedIds={["m-4"]}
              renderItem={(id) =>
                id === "m-0" ? (
                  <div>
                    <ReasoningBlock
                      testId="u11-reasoning-m0"
                      reasoning="第一阶段深度架构推演……"
                      isStreaming={m0ReasoningStreaming}
                      dwellMs={180}
                    />
                    <p>m-0 正文</p>
                  </div>
                ) : id === "m-4" ? (
                  <div data-testid="u11-tail">{tailText}</div>
                ) : (
                  <div data-testid={`u11-row-${id}`}>{id}</div>
                )
              }
            />
          </div>
        );
      }

      const { rerender } = render(
        <ScrollAnchorHarness
          m0ReasoningStreaming={true}
          tailText="流式片段 1"
        />,
      );

      const viewport = screen.getByTestId("chat-scroll-viewport");
      expect(viewport).toHaveAttribute("data-follow-tail", "true");

      // Total initial height = 380 + 180 + 180 + 180 + 220 = 1140; m-2 starts at 380 + 180 = 560.
      let mockScrollHeight = 1140;
      Object.defineProperty(viewport, "scrollHeight", {
        configurable: true,
        get: () => mockScrollHeight,
      });
      Object.defineProperty(viewport, "clientHeight", {
        configurable: true,
        value: 500,
      });
      Object.defineProperty(viewport, "scrollTop", {
        configurable: true,
        writable: true,
        value: 590, // 30px inside m-2; distanceFromBottom = 1140 - 590 - 500 = 50px > 48px!
      });

      // User scrolls up to read m-2 (distanceFromBottom = 50px > 48px)
      fireEvent.scroll(viewport);
      expect(viewport).toHaveAttribute("data-follow-tail", "false");
      expect(viewport).toHaveAttribute("data-anchor-id", "m-2");
      expect(viewport).toHaveAttribute("data-anchor-offset-px", "30");
      expect(screen.getByTestId("chat-jump-to-bottom")).toBeInTheDocument();

      // 1. Incoming streaming deltas grow tail m-4 from 220px -> 620px (scrollHeight 1140 -> 1540)
      heightsByKey.set("m-4", 620);
      mockScrollHeight = 1540;
      rerender(
        <ScrollAnchorHarness
          m0ReasoningStreaming={true}
          tailText={"流式片段增长 ".repeat(30)}
        />,
      );
      const m4Wrapper = document.querySelector<HTMLElement>('[data-item-key="m-4"]')!;
      act(() => {
        observers.resize(m4Wrapper, 600, 620);
      });
      // Reading viewport MUST NOT be yanked to bottom!
      expect(viewport.scrollTop).toBe(590);
      expect(viewport).toHaveAttribute("data-follow-tail", "false");

      // 2. ReasoningBlock on m-0 transitions from streaming -> first content token:
      //    Stage 2 dwells open (`1fr`, `data-reasoning-stage="dwelling"`) for 180ms while header cross-fades to `已思考`!
      const reasoningRoot = screen.getByTestId("u11-reasoning-m0");
      expect(reasoningRoot).toHaveAttribute("data-reasoning-stage", "streaming");

      rerender(
        <ScrollAnchorHarness
          m0ReasoningStreaming={false}
          tailText={"流式片段增长 ".repeat(30)}
        />,
      );

      // Immediately at +0ms: header already cross-faded to `已思考`, stage is `dwelling`, grid STILL open (`data-open="true"`)!
      expect(reasoningRoot).toHaveAttribute("data-reasoning-stage", "dwelling");
      expect(reasoningRoot).toHaveTextContent(/已思考 \d+ 秒/);
      expect(
        reasoningRoot.querySelector("[data-collapse-grid]"),
      ).toHaveAttribute("data-open", "true");

      // At +120ms (< 180ms): still dwelling open!
      act(() => {
        vi.advanceTimersByTime(120);
      });
      expect(reasoningRoot).toHaveAttribute("data-reasoning-stage", "dwelling");
      expect(
        reasoningRoot.querySelector("[data-collapse-grid]"),
      ).toHaveAttribute("data-open", "true");

      // At +180ms: dwell completes -> auto-collapses (`data-open="false"`) and m-0 shrinks 380px -> 140px (-240px)
      act(() => {
        vi.advanceTimersByTime(65);
      });
      expect(reasoningRoot).toHaveAttribute("data-reasoning-stage", "collapsed");
      expect(
        reasoningRoot.querySelector("[data-collapse-grid]"),
      ).toHaveAttribute("data-open", "false");

      heightsByKey.set("m-0", 140);
      mockScrollHeight = 1300;
      const m0Wrapper = document.querySelector<HTMLElement>('[data-item-key="m-0"]')!;
      act(() => {
        observers.resize(m0Wrapper, 600, 140);
      });

      // m-2 start shifted from 560px -> 320px (-240px); anchor compensation shifts scrollTop 590 -> 350
      // so m-2 stays at exact +30px visual offset (`350 - 320 = 30px`, 0px jump)!
      expect(viewport.scrollTop).toBe(350);
    } finally {
      if (originalOffsetHeight) {
        Object.defineProperty(
          HTMLElement.prototype,
          "offsetHeight",
          originalOffsetHeight,
        );
      }
    }
  });

  it("U12: Prophet ModelPicker launches 2-pane Arena sharing arenaGroupId without remounting Composer; canceling lane 0 stops ONLY lane 0 while lane 1 streams to completion", async () => {
    // Pure Prophet hint unit checks
    expect(isResponsesWireModel("gpt-5-codex")).toBe(true);
    expect(isResponsesWireModel("o3-pro")).toBe(true);
    expect(isResponsesWireModel("o4-mini")).toBe(true);
    expect(isResponsesWireModel("codex-mini-latest")).toBe(true);
    expect(isResponsesWireModel("claude-sonnet-4-5")).toBe(false);

    const coolingHints = resolveModelProphetHints(
      {
        id: "gpt-5-codex",
        owned_by: "openai",
        contextWindow: 272000,
        max_output_tokens: 128000,
      },
      {
        accounts: [
          {
            accountId: "acc-codex-cool",
            displayName: "codex-team-1",
            provider: "codex",
            reader: "oauth",
            disabled: false,
            unavailable: false,
            plan: "Pro",
            source: "live",
            fetchedAt: "",
            observedAt: "",
            isStale: false,
            fiveHour: null,
            sevenDay: null,
            windows: [],
            metrics: [],
            credits: null,
            lastError: {
              code: "rateLimited",
              scope: "upstream",
              status: 429,
              retryAt: new Date(Date.now() + 60_000).toISOString(),
            },
          },
        ],
      },
    );
    expect(coolingHints).toEqual({
      tierKind: null,
      tierLabel: null,
      supportsResponsesWire: true,
      isPoolCooling: true,
    });

    const meteredHints = resolveModelProphetHints(
      {
        id: "deepseek-reasoner",
        owned_by: "deepseek",
        contextWindow: 65536,
      },
      {
        routingRules: [
          {
            ruleId: "rule-payg",
            name: "DeepSeek 按量",
            priority: 1,
            matchScope: "*",
            matchProtocol: "*",
            matchModelGlob: "deepseek-*",
            targetNodeId: "local",
            targetProvider: "deepseek",
            targetModel: "",
            billingTier: "tier1_payg",
            spilloverPolicy: "deny",
            fallbackChain: [],
            enabled: true,
            createdAt: 0,
            updatedAt: 0,
          },
        ],
      },
    );
    expect(meteredHints.tierLabel).toBe("按量");
    expect(
      resolveModelProphetHints({
        id: "deepseek-reasoner",
        owned_by: "deepseek",
        contextWindow: 65536,
      }).tierLabel,
    ).toBeNull();

    const harness = createShellHarness({
      models: [
        {
          id: "claude-sonnet-4-5",
          owned_by: "anthropic",
          contextWindow: 200000,
          max_output_tokens: 64000,
        },
        {
          id: "gpt-5-codex",
          owned_by: "openai",
          contextWindow: 272000,
          max_output_tokens: 128000,
        },
      ],
    });

    const deltaSubscribers = new Map<
      string,
      {
        onFrame: (frame: ChatDeltaFrame) => void;
        onDone?: (err?: unknown) => void;
      }
    >();

    const startArenaSpy = vi.fn(
      async (req: StartArenaRequest): Promise<StartArenaResult> => ({
        arenaGroupId: "arena-grp-u12",
        lanes: [
          {
            lane: 0,
            arenaGroupId: "arena-grp-u12",
            conversationId: "conv-arena-0",
            version: "1",
            messageId: "msg-arena-0",
            operationId: "op-arena-0",
            epoch: "5",
            nodeId: "local",
            modelId: req.lanes[0]?.modelId ?? "claude-sonnet-4-5",
            effort: req.lanes[0]?.effort ?? "automatic",
            streamKey: "chat:conv-arena-0:op-arena-0",
            watermark: harness.makeEnvelope(
              "local",
              "chat:conv-arena-0:op-arena-0",
              "0",
            ),
          },
          {
            lane: 1,
            arenaGroupId: "arena-grp-u12",
            conversationId: "conv-arena-1",
            version: "1",
            messageId: "msg-arena-1",
            operationId: "op-arena-1",
            epoch: "5",
            nodeId: "local",
            modelId: req.lanes[1]?.modelId ?? "gpt-5-codex",
            effort: req.lanes[1]?.effort ?? "automatic",
            streamKey: "chat:conv-arena-1:op-arena-1",
            watermark: harness.makeEnvelope(
              "local",
              "chat:conv-arena-1:op-arena-1",
              "0",
            ),
          },
        ],
      }),
    );

    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...harness.client.chat!,
        startArena: startArenaSpy,
        watchDelta(streamKey, onFrame, onDone) {
          deltaSubscribers.set(streamKey, { onFrame, onDone });
          return () => {
            deltaSubscribers.delete(streamKey);
          };
        },
      },
    });

    render(<App />);
    await screen.findByTestId("chat-host-workspace");

    const textareaBefore = screen.getByLabelText("对话消息输入框");

    // Open ModelPicker -> no speculative Tier 0 / /v1/responses badges, click [双模型对比]
    fireEvent.click(screen.getByTestId("chat-model-picker-trigger"));
    expect(
      await screen.findByTestId("chat-model-option-claude-sonnet-4-5"),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("chat-model-option-gpt-5-codex"),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("chat-model-tier-claude-sonnet-4-5")).toBeNull();
    expect(screen.queryByTestId("chat-model-responses-gpt-5-codex")).toBeNull();

    const arenaBtn = screen.getByTestId("chat-model-picker-arena-btn");
    expect(arenaBtn).toHaveTextContent("双模型对比");
    fireEvent.click(arenaBtn);

    // ArenaStage mounts while keeping exact same <textarea> DOM node!
    expect(screen.getByTestId("arena-stage")).toBeInTheDocument();
    expect(screen.getByLabelText("对话消息输入框")).toBe(textareaBefore);

    // Submit prompt into 2-pane Arena
    fireEvent.change(textareaBefore, {
      target: { value: "写一段 Go 并发限流示例" },
    });
    fireEvent.keyDown(textareaBefore, { key: "Enter" });

    await waitFor(() => {
      expect(startArenaSpy).toHaveBeenCalledTimes(1);
    });
    expect(startArenaSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        prompt: "写一段 Go 并发限流示例",
        lanes: [
          expect.objectContaining({ modelId: "claude-sonnet-4-5" }),
          expect.objectContaining({ modelId: "gpt-5-codex" }),
        ],
      }),
    );

    expect(screen.getByTestId("arena-stage")).toHaveAttribute(
      "data-arena-group-id",
      "arena-grp-u12",
    );
    expect(screen.getByTestId("arena-lane-0")).toHaveAttribute(
      "data-arena-group-id",
      "arena-grp-u12",
    );
    expect(screen.getByTestId("arena-lane-1")).toHaveAttribute(
      "data-arena-group-id",
      "arena-grp-u12",
    );

    const stream0 = "chat:conv-arena-0:op-arena-0";
    const stream1 = "chat:conv-arena-1:op-arena-1";
    expect(deltaSubscribers.has(stream0)).toBe(true);
    expect(deltaSubscribers.has(stream1)).toBe(true);

    // Emit concurrent deltas to BOTH lanes (lane 1 opens an unclosed code fence -> 3-dot pulse!)
    act(() => {
      deltaSubscribers.get(stream0)!.onFrame({
        watermark: harness.makeEnvelope("local", stream0, "1"),
        conversationId: "conv-arena-0",
        messageId: "msg-arena-0",
        operationId: "op-arena-0",
        version: "1",
        kind: "delta",
        textDelta: "左栏正在输出第一段分析…",
        usage: { ...EMPTY_TOKEN_COUNTS, input: "20", output: "12", total: "32" },
      });
      deltaSubscribers.get(stream1)!.onFrame({
        watermark: harness.makeEnvelope("local", stream1, "1"),
        conversationId: "conv-arena-1",
        messageId: "msg-arena-1",
        operationId: "op-arena-1",
        version: "1",
        kind: "delta",
        textDelta: "右栏输出代码：\n```go\nfunc limit() {",
        usage: { ...EMPTY_TOKEN_COUNTS, input: "20", output: "15", total: "35" },
      });
      useChatStore.getState().flushChatDeltaBatch();
    });

    expect(screen.getByTestId("arena-lane-text-0")).toHaveTextContent(
      "左栏正在输出第一段分析…",
    );
    expect(
      within(screen.getByTestId("arena-lane-1")).getByTestId(
        "code-unclosed-fence-pulse",
      ),
    ).toBeInTheDocument();

    // Cancel ONLY left lane (lane 0)
    fireEvent.click(screen.getByTestId("arena-lane-stop-0"));
    await waitFor(() => {
      expect(harness.spies.stopGeneration).toHaveBeenCalledTimes(1);
    });
    expect(harness.spies.stopGeneration).toHaveBeenCalledWith(
      "5",
      "op-arena-0",
    );

    // Backend seals lane 0 as terminal stopped
    act(() => {
      deltaSubscribers.get(stream0)!.onFrame({
        watermark: harness.makeEnvelope("local", stream0, "2"),
        conversationId: "conv-arena-0",
        messageId: "msg-arena-0",
        operationId: "op-arena-0",
        version: "2",
        kind: "terminal",
        state: "stopped",
        usage: { ...EMPTY_TOKEN_COUNTS, input: "20", output: "12", total: "32" },
      });
    });

    expect(screen.getByTestId("arena-lane-0")).toHaveAttribute(
      "data-lane-state",
      "stopped",
    );
    expect(screen.getByTestId("arena-lane-stopped-0")).toHaveTextContent(
      "已停止",
    );
    // Right lane (lane 1) is STILL streaming independently!
    expect(screen.getByTestId("arena-lane-1")).toHaveAttribute(
      "data-lane-state",
      "streaming",
    );
    expect(screen.getByTestId("arena-lane-stop-1")).toBeInTheDocument();

    // Right lane continues receiving deltas and completes cleanly
    act(() => {
      deltaSubscribers.get(stream1)!.onFrame({
        watermark: harness.makeEnvelope("local", stream1, "2"),
        conversationId: "conv-arena-1",
        messageId: "msg-arena-1",
        operationId: "op-arena-1",
        version: "1",
        kind: "delta",
        textDelta: "\n  return\n}\n```\n完整收尾！",
        usage: { ...EMPTY_TOKEN_COUNTS, input: "20", output: "40", total: "60" },
      });
      deltaSubscribers.get(stream1)!.onFrame({
        watermark: harness.makeEnvelope("local", stream1, "3"),
        conversationId: "conv-arena-1",
        messageId: "msg-arena-1",
        operationId: "op-arena-1",
        version: "2",
        kind: "terminal",
        state: "completed",
        usage: {
          ...EMPTY_TOKEN_COUNTS,
          input: "100",
          output: "40",
          cacheRead: "80",
          total: "140",
        },
      });
    });

    expect(screen.getByTestId("arena-lane-1")).toHaveAttribute(
      "data-lane-state",
      "completed",
    );
    expect(screen.getByTestId("arena-lane-text-1")).toHaveTextContent(
      "完整收尾！",
    );
    // Closed code fence + completed stream -> 3-dot unclosed fence pulse is gone
    expect(
      within(screen.getByTestId("arena-lane-1")).queryByTestId(
        "code-unclosed-fence-pulse",
      ),
    ).toBeNull();
    // Both lanes render independent TraceMicroCapsules
    expect(screen.getByTestId("arena-trace-capsule-0")).toBeInTheDocument();
    expect(screen.getByTestId("arena-trace-capsule-1")).toHaveTextContent(
      "缓存 80%",
    );
    // Composer <textarea> STILL never remounted!
    expect(screen.getByLabelText("对话消息输入框")).toBe(textareaBefore);
  });

  it("connects TraceMicroCapsule -> Omni-Inspector L0 -> Esc focus return, and ForkFromTrace (NormalizedArena removedFeatures + read-only frozen_tool with 0 auto-execution)", async () => {
    const initialSummary = makeShellSummary({
      id: "conv-trace",
      version: "2",
      title: "追踪透视与分叉",
      messageCount: "2",
    });
    const forkedSummary = makeShellSummary({
      id: "conv-forked-1",
      version: "1",
      title: "Fork · att-trace-01",
      messageCount: "2",
    });

    const initialConv: ChatConversation = {
      systemPrompt: "",
      summary: initialSummary,
      messages: [
        makeChatMessage({
          id: "u-tr",
          seq: "0",
          role: "user",
          text: "分析缓存命中率",
        }),
        makeChatMessage({
          id: "a-tr",
          seq: "1",
          role: "assistant",
          text: "缓存命中率达到 80%。",
          modelId: "gpt-5-codex",
          performance: { ttftMs: 240, durationMs: 960 },
          usage: {
            input: "1000",
            output: "200",
            reasoning: "0",
            total: "1200",
            cacheRead: "800",
            cacheWrite: "0",
          },
          attempts: [
            {
              id: "att-trace-01",
              model: "gpt-5-codex",
              protocol: "openai_responses",
              requested: "high",
              applied: "high",
              omitted: false,
              state: "completed",
              failure: "",
              status: 200,
              skipped: false,
              usage: {
                input: "1000",
                output: "200",
                reasoning: "0",
                total: "1200",
                cacheRead: "800",
                cacheWrite: "0",
              },
              createdAt: "1795800000000",
              completedAt: "1795800000960",
              performance: { ttftMs: 240, durationMs: 960 },
            },
          ],
        }),
      ],
    };

    const forkedConv: ChatConversation = {
      systemPrompt: "",
      summary: forkedSummary,
      messages: [
        makeChatMessage({
          id: "u-fk",
          seq: "0",
          role: "user",
          text: "分析缓存命中率",
        }),
        makeChatMessage({
          id: "a-fk",
          seq: "1",
          role: "assistant",
          text: "缓存命中率达到 80%。",
          modelId: "claude-sonnet-4-5",
          toolSteps: [
            {
              id: "frozen-0-call_99",
              kind: "frozen_tool",
              hostOrQuerySummary: "query_metrics",
              provider: "replay_frozen",
              status: "done",
              reason: "completed",
              sourceCount: 0,
              chars: 128,
              elapsedMs: 0,
              costMicros: null,
            },
          ],
        }),
      ],
    };

    const summariesList = [initialSummary];
    const harness = createShellHarness({
      summaries: summariesList,
      models: [
        {
          id: "gpt-5-codex",
          owned_by: "openai",
          contextWindow: 272000,
          max_output_tokens: 128000,
        },
        {
          id: "claude-sonnet-4-5",
          owned_by: "anthropic",
          contextWindow: 200000,
          max_output_tokens: 64000,
        },
      ],
    });
    harness.spies.readConversation.mockImplementation(async (id: string) => {
      if (id === "conv-forked-1") return forkedConv;
      return initialConv;
    });

    const inspectForkSpy = vi.fn(
      async (traceId: string, sourceNodeId: string): Promise<ForkEligibility> => ({
        traceId,
        sourceNodeId,
        protocol: "openai_responses",
        model: "gpt-5-codex",
        effort: "high",
        allowedModes: ["ExactWire", "NormalizedArena", "BlankPrefill"],
        exactWireAvailable: true,
        normalizedArenaAvailable: true,
        blankPrefillAvailable: true,
        removedFeatures: ["previous_response_id", "encrypted_reasoning"],
        requiresCleanUserTurnBoundary: true,
        cleanForkTurnIndex: 1,
        historicalTools: [
          {
            callId: "call_99",
            name: "query_metrics",
            arguments: '{"window":"24h"}',
            output: '{"hit":0.8}',
            frozen: true,
            readOnly: true,
          },
        ],
      }),
    );

    const forkFromTraceSpy = vi.fn(
      async (req: ForkFromTraceRequest): Promise<ForkFromTraceResult> => {
        summariesList.unshift(forkedSummary);
        return {
          conversationId: "conv-forked-1",
          version: "1",
          mode: req.mode,
          modelId: "claude-sonnet-4-5",
          effort: "high",
          removedFeatures: ["previous_response_id", "encrypted_reasoning"],
          forkedAtCleanUserTurnBoundary: Boolean(req.useCleanUserTurnBoundary),
          frozenTools: [
            {
              callId: "call_99",
              name: "query_metrics",
              arguments: '{"window":"24h"}',
              output: '{"hit":0.8}',
              frozen: true,
              readOnly: true,
            },
          ],
          autoExecutedToolCount: 0,
        };
      },
    );

    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...harness.client.chat!,
        listSummaries: async () => [...summariesList],
        inspectForkEligibility: inspectForkSpy,
        forkFromTrace: forkFromTraceSpy,
      },
    });

    render(<App />);
    const capsule = await screen.findByTestId("chat-trace-capsule-a-tr");
    expect(capsule).toHaveTextContent("首字 240 ms · 960 ms · 缓存 80%");

    // 1. Click TraceMicroCapsule -> opens Omni-Inspector at L0 -> Esc returns focus straight back to capsule!
    capsule.focus();
    fireEvent.click(capsule);

    const inspector = await screen.findByTestId("omni-inspector");
    expect(inspector).toHaveAttribute("aria-label", "详情面板");
    expect(inspector).toHaveAttribute("data-inspector-level", "L0");
    expect(screen.getByTestId("inspector-l0-model")).toHaveTextContent(
      "gpt-5-codex",
    );

    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByTestId("omni-inspector")).toBeNull();
    expect(document.activeElement).toBe(capsule);

    // 2. Reopen Omni-Inspector L0 -> click fork button -> verify plain Chinese fork options & NormalizedArena with 0 auto-execution!
    fireEvent.click(capsule);
    fireEvent.click(await screen.findByTestId("inspector-fork-replay-btn"));

    await waitFor(() => {
      expect(inspectForkSpy).toHaveBeenCalledWith("att-trace-01", "local");
    });

    expect(screen.getByTestId("fork-mode-option-ExactWire")).toHaveTextContent(
      "带完整上下文继续",
    );
    expect(
      screen.getByTestId("fork-mode-option-NormalizedArena"),
    ).toHaveTextContent("换其他模型对比");
    expect(
      screen.getByTestId("fork-mode-option-BlankPrefill"),
    ).toHaveTextContent("仅沿用当前模型新建对话");
    expect(
      await screen.findByTestId("fork-frozen-tools-preview"),
    ).toHaveTextContent("不会重复执行");

    fireEvent.click(screen.getByTestId("fork-mode-option-NormalizedArena"));
    expect(
      screen.getByTestId("fork-removed-features-notice"),
    ).toHaveTextContent("previous_response_id、encrypted_reasoning");

    fireEvent.click(screen.getByTestId("fork-confirm-submit-btn"));

    await waitFor(() => {
      expect(forkFromTraceSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          traceId: "att-trace-01",
          sourceNodeId: "local",
          mode: "NormalizedArena",
          useCleanUserTurnBoundary: true,
        }),
      );
      expect(useChatStore.getState().activeConversationId).toBe(
        "conv-forked-1",
      );
    });

    // Frozen historical tool step renders strictly read-only
    const frozenStepContainer = await screen.findByTestId(
      "chat-tool-steps-a-fk",
    );
    expect(frozenStepContainer).toHaveTextContent("历史工具记录 1 项");
    expect(frozenStepContainer).toHaveTextContent("仅保留结果");

    // 3. Remote Metadata-Only trace disables ExactWire/NormalizedArena with honest unavailableReason and 0 inspectForkEligibility RPCs
    inspectForkSpy.mockClear();
    act(() => {
      useInspectorStore.getState().openWithEntry({
        level: "L0",
        id: "trace-remote-meta-1",
        title: "claude-sonnet-4-5",
        data: {
          traceId: "trace-remote-meta-1",
          nodeId: "remote-eu",
          nodeName: "EU Remote",
          isRemote: true,
          metadataOnly: true,
          model: "claude-sonnet-4-5",
          status: 200,
          ttftMs: 210,
          totalDurationMs: 880,
          spans: [],
          tokens: { coldInput: 50, cacheRead: 100, cacheWrite: 0, output: 80 },
        },
      });
    });

    fireEvent.click(await screen.findByTestId("inspector-fork-replay-btn"));
    expect(inspectForkSpy).toHaveBeenCalledTimes(0);
    expect(screen.getByTestId("fork-unavailable-reason")).toHaveTextContent(
      "远端服务器不保存请求正文，仅支持沿用当前模型新建对话",
    );
    expect(screen.getByTestId("fork-mode-option-ExactWire")).toBeDisabled();
    expect(screen.getByTestId("fork-mode-option-NormalizedArena")).toBeDisabled();
    expect(screen.getByTestId("fork-mode-option-BlankPrefill")).toHaveAttribute(
      "aria-checked",
      "true",
    );
  });

  it("wires zero-path Ctrl+V paste, host drop subscription, queued attachment lease pinning, and host saveDraft/loadDraft round-trip across WebView close/reopen", async () => {
    let dropListener: ((res: PickImagesResult) => void) | null = null;
    const hostDraftMemory = new Map<string, string>();

    const streamingSummary = makeShellSummary({
      id: "conv-draft-pin",
      version: "2",
      title: "草稿与租约测试",
      lastState: "streaming",
      messageCount: "2",
    });
    const harness = createShellHarness({
      summaries: [streamingSummary],
      models: [
        {
          id: "claude-sonnet-4-5",
          owned_by: "anthropic",
          contextWindow: 200000,
        },
      ],
    });
    harness.spies.readConversation.mockResolvedValue({
      systemPrompt: "",
      summary: streamingSummary,
      messages: [
        makeChatMessage({ id: "u-dp", seq: "0", role: "user", text: "测试" }),
        makeChatMessage({
          id: "a-dp",
          seq: "1",
          role: "assistant",
          state: "streaming",
          text: "生成中…",
        }),
      ],
    });

    const captureClipboardSpy = vi.fn(
      async (_convId: string): Promise<PickImagesResult> => ({
        accepted: [makeImageHandle("img-clipboard-1")],
        rejected: [],
      }),
    );
    const pinQueuedSpy = vi.fn(
      async (_ids: string[], _pinned: boolean): Promise<void> => {},
    );
    const releaseAttachmentsSpy = vi.fn(
      async (_ids: string[]): Promise<void> => {},
    );
    const saveDraftSpy = vi.fn(async (key: string, text: string) => {
      hostDraftMemory.set(key, text);
    });
    const loadDraftSpy = vi.fn(
      async (key: string) => hostDraftMemory.get(key) ?? "",
    );
    const clearDraftSpy = vi.fn(async (key: string) => {
      hostDraftMemory.delete(key);
    });

    setWorkspaceBridgeClient({
      ...harness.client,
      chat: {
        ...harness.client.chat!,
        captureClipboardAttachment: captureClipboardSpy,
        drainDroppedAttachments: async () => ({ accepted: [], rejected: [] }),
        watchDroppedAttachments(onDrop) {
          dropListener = onDrop;
          return () => {
            dropListener = null;
          };
        },
        pinQueuedAttachments: pinQueuedSpy,
        releaseAttachments: releaseAttachmentsSpy,
        saveDraft: saveDraftSpy,
        loadDraft: loadDraftSpy,
        clearDraft: clearDraftSpy,
      },
    });

    const { unmount } = render(<ChatWorkspace />);
    await screen.findByTestId("chat-stop-generation-btn");

    const textarea = screen.getByLabelText(
      "对话消息输入框",
    ) as HTMLTextAreaElement;

    // 1. Ctrl+V paste with image MIME -> calls captureClipboardAttachment(conversationId) with ZERO file paths / bytes
    fireEvent.paste(textarea, {
      clipboardData: {
        types: ["image/png"],
        items: [{ kind: "file", type: "image/png" }],
      },
    });
    await waitFor(() => {
      expect(captureClipboardSpy).toHaveBeenCalledTimes(1);
      expect(captureClipboardSpy).toHaveBeenCalledWith("conv-draft-pin");
      expect(
        screen.getByTestId("chat-attachment-chip-img-clipboard-1"),
      ).toBeInTheDocument();
    });

    // 2. Host w.OnFileDrop stream delivers second opaque handle -> renders chip immediately
    act(() => {
      dropListener?.({
        accepted: [makeImageHandle("img-hostdrop-2")],
        rejected: [],
      });
    });
    expect(
      await screen.findByTestId("chat-attachment-chip-img-hostdrop-2"),
    ).toBeInTheDocument();

    // 3. Submit while generating -> enqueues message and pins BOTH attachment leases (`pinQueuedAttachments(..., true)`)
    fireEvent.change(textarea, { target: { value: "排队附图消息" } });
    fireEvent.keyDown(textarea, { key: "Enter" });

    await waitFor(() => {
      expect(pinQueuedSpy).toHaveBeenCalledWith(
        ["img-clipboard-1", "img-hostdrop-2"],
        true,
      );
      expect(clearDraftSpy).toHaveBeenCalledWith("conv-draft-pin");
    });

    // Clearing the queue unpins and releases those attachment handles
    fireEvent.click(screen.getByTestId("chat-queue-clear-btn"));
    await waitFor(() => {
      expect(pinQueuedSpy).toHaveBeenCalledWith(
        ["img-clipboard-1", "img-hostdrop-2"],
        false,
      );
      expect(releaseAttachmentsSpy).toHaveBeenCalledWith([
        "img-clipboard-1",
        "img-hostdrop-2",
      ]);
    });

    // 4. Host in-memory plain-text draft sync across simulated window close (WebView destruction) & reopen
    fireEvent.change(textarea, {
      target: { value: "关窗销毁 WebView 前尚未发送的纯文本草稿" },
    });
    await act(async () => {
      await new Promise((r) => setTimeout(r, HOST_DRAFT_SYNC_DEBOUNCE_MS + 40));
      await flushChatDraftSync();
    });
    expect(saveDraftSpy).toHaveBeenCalledWith(
      "conv-draft-pin",
      "关窗销毁 WebView 前尚未发送的纯文本草稿",
    );

    // Destroy WebView (unmount + wipe renderer memory)
    unmount();
    resetChatDraftsForTest();

    // Reopen window (fresh mount) -> hydrates draft seamlessly from host memory!
    render(<ChatWorkspace />);
    await waitFor(() => {
      expect(loadDraftSpy).toHaveBeenCalledWith("conv-draft-pin");
      expect(screen.getByLabelText("对话消息输入框")).toHaveValue(
        "关窗销毁 WebView 前尚未发送的纯文本草稿",
      );
    });
  });
});
