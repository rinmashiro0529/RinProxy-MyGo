import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { ChatMessage } from "@/bindings/system";
import { computeContextUsage, ContextMeter } from "@/features/chat/context-meter";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";

function makeAssistant(overrides: Partial<ChatMessage> = {}): ChatMessage {
  return {
    id: "a-1",
    seq: "1",
    role: "assistant",
    state: "completed",
    text: "回复正文",
    expandedPrompt: "",
    reasoning: "",
    failure: "",
    resolution: "",
    replyTo: "u-1",
    searchStatus: "",
    searchQuery: "",
    sources: [],
    omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
    imageCount: 0,
    attempts: [],
    usage: { ...EMPTY_TOKEN_COUNTS, input: "32000", output: "800", total: "32800" },
    modelId: "claude-sonnet-4",
    createdAt: "1795800000000",
    updatedAt: "1795800001000",
    versionIndex: 1,
    ...overrides,
  };
}

describe("ContextMeter (P3-6 / CHAT-21)", () => {
  beforeEach(() => {
    useChatStore.getState().resetChatForTest();
  });

  afterEach(() => {
    useChatStore.getState().resetChatForTest();
  });

  it("computes context percentage with exact BigInt arithmetic without overflowing UInt64", () => {
    const exact = computeContextUsage("50000", 200000);
    expect(exact.knownWindow).toBe(true);
    expect(exact.percentText).toBe("25%");
    expect(exact.clampedRingPercent).toBe(25);
    expect(exact.exceeded).toBe(false);

    // Huge UInt64 value > Number.MAX_SAFE_INTEGER does not overflow or throw.
    const huge = computeContextUsage("18446744073709551615", 1000000);
    expect(huge.knownWindow).toBe(true);
    expect(huge.exceeded).toBe(true);
    expect(huge.clampedRingPercent).toBe(100);
    expect(huge.percentText).toBe("1844674407370955%");

    const tiny = computeContextUsage("999", 100000);
    expect(tiny.percentText).toBe("<1%");
    expect(tiny.clampedRingPercent).toBeCloseTo(0.9);
    expect(computeContextUsage("1000", 100000).percentText).toBe("1%");

    // Unknown contextWindow === 0 yields null percent (INV-009).
    const unknown = computeContextUsage("12345", 0);
    expect(unknown.knownWindow).toBe(false);
    expect(unknown.percentText).toBeNull();
    expect(unknown.clampedRingPercent).toBeNull();
  });

  it("draws SVG ring + percentage when contextWindow > 0", () => {
    const msg = makeAssistant({
      usage: { ...EMPTY_TOKEN_COUNTS, input: "32000", output: "500", total: "32500" },
    });
    act(() => {
      useChatStore.setState({
        messageIds: ["a-1"],
        messagesById: { "a-1": msg },
        inferenceState: {
          epoch: "1",
          credentialRevision: "1",
          bound: true,
          options: [],
          models: [
            {
              id: "claude-sonnet-4",
              owned_by: "anthropic",
              max_output_tokens: 64000,
              contextWindow: 128000,
            },
          ],
          modelId: "claude-sonnet-4",
          effort: "automatic",
        },
      });
    });

    render(<ContextMeter />);
    const meter = screen.getByTestId("chat-context-meter");
    expect(meter).toHaveAttribute("data-context-window", "known");
    expect(meter).toHaveTextContent("25%");
    expect(screen.getByTestId("chat-context-meter-ring")).toBeInTheDocument();
  });

  it("renders non-zero usage below one percent as <1%", () => {
    const msg = makeAssistant({
      usage: { ...EMPTY_TOKEN_COUNTS, input: "999", output: "20", total: "1019" },
    });
    act(() => {
      useChatStore.setState({
        messageIds: ["a-1"],
        messagesById: { "a-1": msg },
        inferenceState: {
          epoch: "1",
          credentialRevision: "1",
          bound: true,
          options: [],
          models: [
            {
              id: "claude-sonnet-4",
              owned_by: "anthropic",
              contextWindow: 100000,
            },
          ],
          modelId: "claude-sonnet-4",
          effort: "automatic",
        },
      });
    });

    render(<ContextMeter />);
    const meter = screen.getByTestId("chat-context-meter");
    expect(meter).toHaveTextContent("<1%");
    expect(meter).not.toHaveTextContent("0%");
    expect(meter).toHaveAttribute("aria-label", "上下文用量 <1%");
  });

  it("never draws a percentage ring when contextWindow === 0 (INV-009) and surfaces input tokens + omissions", () => {
    const msg = makeAssistant({
      usage: { ...EMPTY_TOKEN_COUNTS, input: "18450", output: "300", total: "18750" },
      omissions: { Turns: 2, Messages: 0, Characters: 1500, Images: 1 },
    });
    act(() => {
      useChatStore.setState({
        messageIds: ["a-1"],
        messagesById: { "a-1": msg },
        inferenceState: {
          epoch: "1",
          credentialRevision: "1",
          bound: true,
          options: [],
          models: [
            {
              id: "custom-model",
              owned_by: "custom",
              contextWindow: 0,
            },
          ],
          modelId: "custom-model",
          effort: "automatic",
        },
      });
    });

    render(<ContextMeter />);
    const meter = screen.getByTestId("chat-context-meter");
    expect(meter).toHaveAttribute("data-context-window", "unknown");
    expect(screen.queryByTestId("chat-context-meter-ring")).toBeNull();
    expect(meter.textContent).not.toContain("%");
    expect(meter).toHaveTextContent("上次请求输入 18,450 tokens");
    expect(screen.getByTestId("chat-context-meter-omissions-inline")).toHaveTextContent(
      "2 轮对话、1500 字符、1 张图片",
    );
  });

  it("prefers lastInputTokens over cumulative usage.input across multi-round agent tool loops", () => {
    const multiRoundMsg = makeAssistant({
      usage: { ...EMPTY_TOKEN_COUNTS, input: "1500", output: "320", total: "1820" },
      lastInputTokens: "900",
    });
    act(() => {
      useChatStore.setState({
        messageIds: ["a-1"],
        messagesById: { "a-1": multiRoundMsg },
        inferenceState: {
          epoch: "1",
          credentialRevision: "1",
          bound: true,
          options: [],
          models: [
            {
              id: "claude-sonnet-4",
              owned_by: "anthropic",
              contextWindow: 10000,
            },
          ],
          modelId: "claude-sonnet-4",
          effort: "automatic",
        },
      });
    });

    const { rerender } = render(<ContextMeter />);
    const meter = screen.getByTestId("chat-context-meter");
    expect(meter).toHaveAttribute("data-context-window", "known");
    expect(meter).toHaveTextContent("9%");
    expect(meter).not.toHaveTextContent("15%");
    expect(meter).toHaveAttribute("aria-label", "上下文用量 9%");

    // Falls back to usage.input ("1500" -> 15%) when lastInputTokens is absent or zero
    act(() => {
      useChatStore.setState({
        messagesById: {
          "a-1": makeAssistant({
            usage: { ...EMPTY_TOKEN_COUNTS, input: "1500", output: "320", total: "1820" },
            lastInputTokens: "",
          }),
        },
      });
    });
    rerender(<ContextMeter />);
    expect(screen.getByTestId("chat-context-meter")).toHaveTextContent("15%");
  });
});
