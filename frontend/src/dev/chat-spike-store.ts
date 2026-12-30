import { create } from "zustand";
import type { OperationFrameDTO, OperationSnapshotDTO } from "@/lib/bridge-client";
import {
  advanceAcceptedEpoch,
  applyOperationSnapshot,
  bindOperationReceipt,
  createInitialCursor,
  evaluateOperationFrame,
  type FrameDecisionReason,
  type OperationCursorState,
} from "@/stores/operation-guard";

export type MessageStatus =
  | "completed"
  | "streaming"
  | "interrupted"
  | "stopped"
  | "failed";

export interface ChatMessageRecord {
  readonly id: string;
  readonly role: "user" | "assistant";
  readonly authorLabel: string;
  readonly modelId?: string;
  readonly protocol?: "openai-chat-completions" | "anthropic-messages";
  readonly reasoning?: string;
  readonly content: string;
  readonly status: MessageStatus;
  readonly createdAt: string;
  readonly tokenSummary?: string;
}

export interface ChatDeltaPayload {
  readonly deltaText?: string;
  readonly reasoningDelta?: string;
  readonly tokenSummary?: string;
}

export interface ChatSnapshotPayload {
  readonly content: string;
  readonly reasoning?: string;
  readonly status: MessageStatus;
}

export const INITIAL_RICH_SHOWCASE_MARKDOWN = `### M0 离线富文本与协议对账摘要

> **安全边界提示（ADR-003 / ADR-006）**：本区使用本地打包的 \`react-markdown\` + \`remark-gfm\` + \`remark-math\` + \`rehype-katex\` + \`shiki\`（纯 JS 正则引擎）离线渲染；不加载远程字体或外链图片，不直接执行任意 HTML。

#### 1. GFM 表格与精确计数语义（中英文混排）

| 模块 / Scope | 计数器语义 | 示例读数 | 状态判定 |
| :--- | :--- | ---: | :--- |
| Codex Primary | \`used_percent / 100\`（允许 > 100%） | \`125.0%\` | 超限额 · 余量钳制为 \`0%\` |
| CAP Sequence | \`UInt64\` 十进制字符串 | \`18446744073709551608\` | 严禁 \`Number()\` 精度截断 |
| Plugin Bucket | 三态分离（未知 / 零 / 无限） | \`未知\` vs \`0\` | 禁止将 \`null\` 补成 \`0%\` |

#### 2. 行内与块级数学公式（本地 KaTeX 字体打包）

根据 [CONTRACTS §2] 的样本聚合定义，仅当 $\\text{failed} = \\text{false}$、$\\text{output}$ 已知且 $\\Delta t_{\\text{lat}} > 0$ 时计入有效吞吐；端到端 TPS 与生成期 TPS 分别满足：

$$
\\text{TPS}_{\\text{e2e}} = \\frac{\\sum_{i \\in S} N_{\\text{eff}, i} \\times 10^9}{\\sum_{i \\in S} L_i}, \\qquad \\text{TPS}_{\\text{gen}} = \\frac{\\sum_{i \\in G} N_{\\text{eff}, i} \\times 10^9}{\\sum_{i \\in G} (L_i - T_{\\text{ttft}, i})}
$$

其中加权聚合拒绝简单算术平均（例如 $100 / 2\\text{ s} + 900 / 30\\text{ s} \\Rightarrow 1000 / 32\\text{ s} = 31.25\\text{ tok/s}$）。

#### 3. 本地语法高亮与超长代码行验证

\`\`\`go
package transport

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

// ReadBoundedBody enforces declared and actual byte ceilings (maxBytes + 1 probe) without io.ReadAll.
func ReadBoundedBody(ctx context.Context, resp *http.Response, maxBytes int64) ([]byte, error) {
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("declared content-length %d exceeds ceiling %d (scope=transport, retryable=false)", resp.ContentLength, maxBytes)
	}
	reader := io.LimitReader(resp.Body, maxBytes+1)
	buf, err := io.ReadAll(reader)
	if int64(len(buf)) > maxBytes {
		return nil, fmt.Errorf("actual stream exceeded %d bytes ceiling before EOF", maxBytes)
	}
	return buf, err
}
\`\`\``;

export const UNCLOSED_FENCE_SAMPLE = `#### 未闭合流式代码围栏（Streaming Unclosed Fence）验证

流式传输中途收到半截代码块时，解析器保持稳定、不执行外部脚本，并标出未闭合状态：

\`\`\`typescript
export function verifyCandidateEpoch(expectedEpoch: number, currentEpoch: number): boolean {
  // 模拟 SSE 仍在逐块推送代码，尚未收到闭合反引号围栏...
  if (expectedEpoch !== currentEpoch) {
    return false;
  }`;

const SEED_MESSAGES: ChatMessageRecord[] = [
  {
    id: "msg-user-seed-1",
    role: "user",
    authorLabel: "操作员",
    content:
      "请展示 M0 前端富文本离线渲染基准（GFM 表格、行内与块级 KaTeX 公式、Shiki 本地高亮、长代码行），并验证流式切片更新。",
    status: "completed",
    createdAt: "17:20:04 UTC",
  },
  {
    id: "msg-assistant-seed-1",
    role: "assistant",
    authorLabel: "Core 合成回复（M0 原型）",
    modelId: "claude-sonnet-4-20250514",
    protocol: "anthropic-messages",
    reasoning:
      "已核对当前会话绑定：epoch=1，credentialRevision=1。以下内容全部由前端本地 AST 管线离线生成，无远程 CDN 请求。",
    content: INITIAL_RICH_SHOWCASE_MARKDOWN,
    status: "completed",
    createdAt: "17:20:06 UTC",
    tokenSummary: "输入 412 · 输出 684 · 34.2 tok/s",
  },
];

export interface ChatSpikeState {
  messageIds: string[];
  messagesById: Record<string, ChatMessageRecord>;
  activeStreamMessageId: string | null;
  cursor: OperationCursorState;
  sentHistoryCount: number;
  startSyntheticStream: (promptText?: string, includeUnclosedFence?: boolean) => {
    messageId: string;
    operationId: string;
    epoch: number;
  };
  consumeStreamFrame: (
    frame: OperationFrameDTO<ChatDeltaPayload>,
  ) => FrameDecisionReason;
  resyncStreamFromSnapshot: (
    snapshot: OperationSnapshotDTO<ChatSnapshotPayload>,
  ) => boolean;
  stopActiveStream: () => void;
  rotateEpoch: () => number;
  submitUserPrompt: (rawPrompt: string) => ChatMessageRecord | null;
  appendUnclosedFenceSample: () => void;
  resetChatSpike: () => void;
}

function buildInitialMap(list: ChatMessageRecord[]): {
  ids: string[];
  byId: Record<string, ChatMessageRecord>;
} {
  const ids: string[] = [];
  const byId: Record<string, ChatMessageRecord> = {};
  for (const item of list) {
    ids.push(item.id);
    byId[item.id] = item;
  }
  return { ids, byId };
}

let syntheticSequenceCounter = 1;

export const useChatSpikeStore = create<ChatSpikeState>((set, get) => {
  const initial = buildInitialMap(SEED_MESSAGES);

  return {
    messageIds: initial.ids,
    messagesById: initial.byId,
    activeStreamMessageId: null,
    cursor: createInitialCursor(1),
    sentHistoryCount: 0,

    startSyntheticStream: (promptText, includeUnclosedFence = false) => {
      const state = get();
      const epoch = state.cursor.acceptedEpoch;
      const index = syntheticSequenceCounter++;
      const operationId = `op-chat-stream-${epoch}-${index}`;
      const assistantId = `msg-assistant-stream-${epoch}-${index}`;

      const nextIds = [...state.messageIds];
      const nextById = { ...state.messagesById };

      if (promptText && promptText.trim().length > 0) {
        const userId = `msg-user-${epoch}-${index}`;
        nextIds.push(userId);
        nextById[userId] = {
          id: userId,
          role: "user",
          authorLabel: "操作员",
          content: promptText.trim(),
          status: "completed",
          createdAt: "刚刚 · 合成会话",
        };
      }

      nextIds.push(assistantId);
      nextById[assistantId] = {
        id: assistantId,
        role: "assistant",
        authorLabel: "合成流式引擎（本地演练）",
        modelId: "gpt-5-codex-preview",
        protocol: "openai-chat-completions",
        reasoning: "正在校验 OperationCursor(epoch=" + epoch + ") 连续帧编号…",
        content: includeUnclosedFence ? UNCLOSED_FENCE_SAMPLE : "",
        status: "streaming",
        createdAt: "流式生成中",
      };

      const nextCursor = bindOperationReceipt(state.cursor, {
        epoch,
        operationId,
      });

      set({
        messageIds: nextIds,
        messagesById: nextById,
        activeStreamMessageId: assistantId,
        cursor: nextCursor,
      });

      return { messageId: assistantId, operationId, epoch };
    },

    consumeStreamFrame: (frame) => {
      const state = get();
      const decision = evaluateOperationFrame(state.cursor, frame);
      if (!decision.accepted) {
        set({ cursor: decision.nextCursor });
        return decision.reason;
      }

      const targetId = state.activeStreamMessageId;
      if (!targetId || !state.messagesById[targetId]) {
        set({ cursor: decision.nextCursor });
        return decision.reason;
      }

      const currentMsg = state.messagesById[targetId];
      const payload = frame.payload ?? {};
      const nextContent = payload.deltaText
        ? currentMsg.content + payload.deltaText
        : currentMsg.content;
      const nextReasoning = payload.reasoningDelta
        ? (currentMsg.reasoning ?? "") + payload.reasoningDelta
        : currentMsg.reasoning;

      let nextStatus: MessageStatus = currentMsg.status;
      if (frame.kind === "completed") {
        nextStatus = "completed";
      } else if (frame.kind === "failed") {
        nextStatus = "failed";
      } else if (frame.kind === "cancelled") {
        nextStatus = "stopped";
      }

      const updatedMsg: ChatMessageRecord = {
        ...currentMsg,
        content: nextContent,
        reasoning: nextReasoning,
        status: nextStatus,
        createdAt:
          nextStatus === "completed" ? "已完成 · 本地合成流" : currentMsg.createdAt,
        tokenSummary: payload.tokenSummary ?? currentMsg.tokenSummary,
      };

      set({
        cursor: decision.nextCursor,
        activeStreamMessageId: decision.nextCursor.terminal ? null : targetId,
        messagesById: {
          ...state.messagesById,
          [targetId]: updatedMsg,
        },
      });

      return decision.reason;
    },

    resyncStreamFromSnapshot: (snapshot) => {
      const state = get();
      const result = applyOperationSnapshot(state.cursor, snapshot);
      if (!result.applied) {
        set({ cursor: result.nextCursor });
        return false;
      }
      const targetId = state.activeStreamMessageId;
      if (!targetId || !state.messagesById[targetId]) {
        set({ cursor: result.nextCursor });
        return true;
      }
      const currentMsg = state.messagesById[targetId];
      set({
        cursor: result.nextCursor,
        activeStreamMessageId: snapshot.terminal ? null : targetId,
        messagesById: {
          ...state.messagesById,
          [targetId]: {
            ...currentMsg,
            content: snapshot.state.content,
            reasoning: snapshot.state.reasoning ?? currentMsg.reasoning,
            status: snapshot.state.status,
          },
        },
      });
      return true;
    },

    stopActiveStream: () => {
      const state = get();
      const targetId = state.activeStreamMessageId;
      if (!targetId || !state.messagesById[targetId]) {
        return;
      }
      const currentMsg = state.messagesById[targetId];
      set({
        activeStreamMessageId: null,
        cursor: {
          ...state.cursor,
          terminal: true,
        },
        messagesById: {
          ...state.messagesById,
          [targetId]: {
            ...currentMsg,
            status: "stopped",
            createdAt: "用户已停止（stopped ≠ interrupted）",
          },
        },
      });
    },

    rotateEpoch: () => {
      const state = get();
      const nextEpoch = state.cursor.acceptedEpoch + 1;
      const nextCursor = advanceAcceptedEpoch(state.cursor, nextEpoch);
      const targetId = state.activeStreamMessageId;
      const nextById = { ...state.messagesById };
      if (targetId && nextById[targetId]?.status === "streaming") {
        nextById[targetId] = {
          ...nextById[targetId],
          status: "interrupted",
          createdAt: `因连接切换（epoch→${nextEpoch}）中断`,
        };
      }
      set({
        cursor: nextCursor,
        activeStreamMessageId: null,
        messagesById: nextById,
      });
      return nextEpoch;
    },

    submitUserPrompt: (rawPrompt) => {
      const trimmed = rawPrompt.trim();
      if (!trimmed) {
        return null;
      }
      const state = get();
      const index = syntheticSequenceCounter++;
      const userId = `msg-user-manual-${index}`;
      const assistantId = `msg-assistant-manual-${index}`;

      const userRecord: ChatMessageRecord = {
        id: userId,
        role: "user",
        authorLabel: "操作员",
        content: trimmed,
        status: "completed",
        createdAt: "刚刚 · 本地输入验证",
      };

      const replyRecord: ChatMessageRecord = {
        id: assistantId,
        role: "assistant",
        authorLabel: "本地原型回显（未连接真实推理端）",
        modelId: "mock-local-echo",
        protocol: "openai-chat-completions",
        content: `已接收本地输入（共 \`${trimmed.length}\` 字符，IME 合成态守卫通过）：\n\n> ${trimmed.replace(/\n/g, "\n> ")}\n\n当前处于 **M0 前端能力验证原型**，未向任何远端 \`/v1/chat/completions\` 或 \`/v1/messages\` 发送网络请求。`,
        status: "completed",
        createdAt: "刚刚 · 零外连回显",
      };

      set({
        sentHistoryCount: state.sentHistoryCount + 1,
        messageIds: [...state.messageIds, userId, assistantId],
        messagesById: {
          ...state.messagesById,
          [userId]: userRecord,
          [assistantId]: replyRecord,
        },
      });
      return userRecord;
    },

    appendUnclosedFenceSample: () => {
      const state = get();
      const index = syntheticSequenceCounter++;
      const msgId = `msg-unclosed-${index}`;
      set({
        messageIds: [...state.messageIds, msgId],
        messagesById: {
          ...state.messagesById,
          [msgId]: {
            id: msgId,
            role: "assistant",
            authorLabel: "流式中断样本（INV-020 / INV-024）",
            modelId: "claude-sonnet-4-20250514",
            protocol: "anthropic-messages",
            content: UNCLOSED_FENCE_SAMPLE,
            status: "interrupted",
            createdAt: "EOF 无终止事件 · 已标 interrupted",
          },
        },
      });
    },

    resetChatSpike: () => {
      syntheticSequenceCounter = 1;
      const reset = buildInitialMap(SEED_MESSAGES);
      set({
        messageIds: reset.ids,
        messagesById: reset.byId,
        activeStreamMessageId: null,
        cursor: createInitialCursor(1),
        sentHistoryCount: 0,
      });
    },
  };
});
