import type { ChatMessage, Omissions } from "@/bindings/system";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/components/ui/hover-card";
import { formatExactUInt64 } from "@/lib/formatters";
import { cn } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { parseUInt64Exact } from "@/stores/operation-guard";

export function resolveContextInputRaw(
  msg: Pick<ChatMessage, "lastInputTokens" | "usage">,
): string | undefined {
  const lastRaw = (msg.lastInputTokens ?? "").trim();
  if (lastRaw !== "") {
    const parsed = parseUInt64Exact(lastRaw);
    if (parsed !== null && parsed > 0n) {
      return lastRaw;
    }
  }
  return msg.usage?.input;
}

export interface ContextUsageSummary {
  readonly inputRaw: string;
  readonly inputTokens: bigint | null;
  readonly contextWindow: number;
  readonly knownWindow: boolean;
  readonly percentText: string | null;
  readonly clampedRingPercent: number | null;
  readonly exceeded: boolean;
}

/**
 * Computes context window usage using exact BigInt arithmetic so 64-bit token
 * counters never lose precision or overflow JS `Number`.
 * When `contextWindow <= 0`, returns `knownWindow: false` and `percentText: null` (INV-009).
 */
export function computeContextUsage(
  inputRaw: string | null | undefined,
  contextWindow: number,
): ContextUsageSummary {
  const raw = (inputRaw ?? "").trim();
  const inputTokens = parseUInt64Exact(raw);
  const knownWindow =
    Number.isFinite(contextWindow) &&
    Number.isSafeInteger(contextWindow) &&
    contextWindow > 0;

  if (inputTokens === null || !knownWindow) {
    return {
      inputRaw: raw,
      inputTokens,
      contextWindow: knownWindow ? contextWindow : 0,
      knownWindow,
      percentText: null,
      clampedRingPercent: null,
      exceeded: false,
    };
  }

  const windowBig = BigInt(contextWindow);
  const scaledTenths = (inputTokens * 1000n) / windowBig;
  const whole = scaledTenths / 10n;
  const tenth = scaledTenths % 10n;
  const exceeded = inputTokens > windowBig;
  const clampedRingPercent = exceeded ? 100 : Number(scaledTenths) / 10;
  const percentText =
    inputTokens > 0n && inputTokens * 100n < windowBig
      ? "<1%"
      : whole >= 100n || tenth === 0n
        ? `${whole.toString()}%`
        : `${whole.toString()}.${tenth.toString()}%`;

  return {
    inputRaw: raw,
    inputTokens,
    contextWindow,
    knownWindow: true,
    percentText,
    clampedRingPercent,
    exceeded,
  };
}

export function formatOmissionsItems(
  omissions: Omissions | null | undefined,
): string[] {
  if (!omissions) {
    return [];
  }
  const items: string[] = [];
  if (omissions.Turns > 0) {
    items.push(`${omissions.Turns} 轮对话`);
  }
  if (omissions.Messages > 0) {
    items.push(`${omissions.Messages} 条消息`);
  }
  if (omissions.Characters > 0) {
    items.push(`${omissions.Characters} 字符`);
  }
  if (omissions.Images > 0) {
    items.push(`${omissions.Images} 张图片`);
  }
  return items;
}

const RING_RADIUS = 6.5;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;

function parseOmissionsKey(raw: string): Omissions | null {
  if (!raw) {
    return null;
  }
  const [turns, messages, characters, images] = raw.split(":");
  return {
    Turns: Number(turns) || 0,
    Messages: Number(messages) || 0,
    Characters: Number(characters) || 0,
    Images: Number(images) || 0,
  };
}

export function ContextMeter() {
  const latestInputRaw = useChatStore((s) => {
    for (let i = s.messageIds.length - 1; i >= 0; i -= 1) {
      const msg = s.messagesById[s.messageIds[i]!];
      if (msg?.role === "assistant") {
        return resolveContextInputRaw(msg) ?? "";
      }
    }
    return null;
  });
  const omissionsKey = useChatStore((s) => {
    for (let i = s.messageIds.length - 1; i >= 0; i -= 1) {
      const msg = s.messagesById[s.messageIds[i]!];
      if (msg?.role === "assistant") {
        const o = msg.omissions;
        return o
          ? `${o.Turns}:${o.Messages}:${o.Characters}:${o.Images}`
          : "0:0:0:0";
      }
    }
    return "";
  });
  const contextWindow = useChatStore((s) => {
    const id = s.inferenceState.modelId;
    return s.inferenceState.models.find((m) => m.id === id)?.contextWindow ?? 0;
  });

  if (latestInputRaw === null) {
    return null;
  }

  const usage = computeContextUsage(latestInputRaw, contextWindow);
  const omissionItems = formatOmissionsItems(parseOmissionsKey(omissionsKey));
  const hasInput = usage.inputTokens !== null && usage.inputTokens > 0n;

  if (!hasInput && omissionItems.length === 0) {
    return null;
  }

  const formattedInput = hasInput
    ? formatExactUInt64(usage.inputRaw).text
    : "0";

  if (usage.knownWindow && hasInput && usage.clampedRingPercent !== null && usage.percentText) {
    const formattedWindow = formatExactUInt64(String(usage.contextWindow)).text;
    const strokeOffset =
      RING_CIRCUMFERENCE * (1 - Math.min(100, Math.max(0, usage.clampedRingPercent)) / 100);
    const toneClass =
      usage.exceeded || usage.clampedRingPercent >= 90
        ? "text-danger-ink"
        : usage.clampedRingPercent >= 75
          ? "text-warn-ink"
          : "text-ink-secondary";

    return (
      <HoverCard>
        <HoverCardTrigger asChild>
          <button
            type="button"
            data-testid="chat-context-meter"
            data-context-window="known"
            aria-label={`上下文用量 ${usage.percentText}`}
            className={cn(
              "inline-flex h-7 cursor-default items-center gap-1.5 rounded-full px-2 text-meta transition-colors hover:bg-subtle focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring metric-num",
              toneClass,
            )}
          >
            <svg
              width="16"
              height="16"
              viewBox="0 0 18 18"
              aria-hidden="true"
              data-testid="chat-context-meter-ring"
              className="-rotate-90"
            >
              <circle
                cx="9"
                cy="9"
                r={RING_RADIUS}
                fill="none"
                stroke="currentColor"
                strokeOpacity="0.2"
                strokeWidth="2"
              />
              <circle
                cx="9"
                cy="9"
                r={RING_RADIUS}
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeDasharray={RING_CIRCUMFERENCE}
                strokeDashoffset={strokeOffset}
              />
            </svg>
            <span>{usage.percentText}</span>
          </button>
        </HoverCardTrigger>
        <HoverCardContent align="end" side="top" className="w-72 space-y-1.5">
          <div className="text-meta font-medium text-ink">上下文用量</div>
          <div className="text-meta text-ink-secondary metric-num">
            上次请求输入 {formattedInput} / {formattedWindow} tokens（{usage.percentText}）
          </div>
          {omissionItems.length > 0 ? (
            <div
              data-testid="chat-context-meter-omissions"
              className="border-t border-line pt-1.5 text-caption text-warn-ink"
            >
              已省略：{omissionItems.join("、")}
            </div>
          ) : null}
        </HoverCardContent>
      </HoverCard>
    );
  }

  // Unknown contextWindow (=== 0): NEVER draw a percentage ring or percentage text (INV-009).
  const inlineSummary = hasInput
    ? `上次请求输入 ${formattedInput} tokens`
    : `已省略 ${omissionItems.join("、")}`;

  return (
    <HoverCard>
      <HoverCardTrigger asChild>
        <button
          type="button"
          data-testid="chat-context-meter"
          data-context-window="unknown"
          aria-label={inlineSummary}
          className="inline-flex h-7 max-w-60 cursor-default items-center gap-1 truncate rounded-full px-2 text-caption text-ink-muted transition-colors hover:bg-subtle hover:text-ink-secondary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring metric-num"
        >
          <span className="truncate">{inlineSummary}</span>
          {hasInput && omissionItems.length > 0 ? (
            <span
              data-testid="chat-context-meter-omissions-inline"
              className="shrink-0 text-warn-ink"
            >
              · 已省略 {omissionItems.join("、")}
            </span>
          ) : null}
        </button>
      </HoverCardTrigger>
      <HoverCardContent align="end" side="top" className="w-72 space-y-1.5">
        <div className="text-meta font-medium text-ink">上次请求输入统计</div>
        {hasInput ? (
          <div className="text-meta text-ink-secondary metric-num">
            上次请求输入 {formattedInput} tokens（当前模型未报告上下文上限）
          </div>
        ) : null}
        {omissionItems.length > 0 ? (
          <div
            data-testid="chat-context-meter-omissions"
            className="border-t border-line pt-1.5 text-caption text-warn-ink"
          >
            已省略：{omissionItems.join("、")}
          </div>
        ) : null}
      </HoverCardContent>
    </HoverCard>
  );
}
