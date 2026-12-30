import {
  AlertTriangle,
  Check,
  Code2,
  Copy,
  FlaskConical,
  Loader2,
  Play,
  RotateCcw,
  ShieldAlert,
  Square,
} from "lucide-react";
import { motion } from "motion/react";
import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { OfflineMarkdown } from "@/components/markdown/offline-markdown";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { ChatComposer } from "@/features/chat/composer";
import { MessageList } from "@/features/chat/message-list";
import { ReasoningBlock } from "@/features/chat/reasoning-block";
import { UNCONNECTED_HOST_RUNTIME_LABEL } from "@/lib/bridge-client";
import { DURATION, EASE_OUT_QUINT } from "@/lib/motion-tokens";
import { copyText } from "@/lib/utils";
import { useChatSpikeStore } from "./chat-spike-store";

/**
 * Developer-only streaming drill (out-of-order frames, unclosed fences, slice isolation).
 * Never imported by production UI; Phase E1 mounts it in 高级与诊断 under `import.meta.env.DEV`.
 */

const STREAMING_CHUNKS: readonly string[] = [
  "### 流式增量输出\n\n",
  "正在按单调递增帧序号逐段生成富文本、数学公式与代码块：\n\n",
  "- **重绘隔离**：仅当前活跃回复订阅自身状态，历史消息保持零重绘。\n",
  "- **数学公式增量**：当 $\\lambda = 0.85$ 时，剩余预算上界为 $B_{\\text{rem}} = \\max(0, 1 - u)$。\n\n",
  "| 检验项 | 期望行为 | 状态 |\n| :--- | :--- | :--- |\n| 位于底部 | 平滑跟随最新行 | 已激活 |\n| 手动上滑 | 暂停抢底并显示回到底部胶囊 | 实时监听 |\n\n",
  "```typescript\nexport function guardSeq(lastSeq: number, incomingSeq: number): boolean {\n",
  "  if (incomingSeq <= lastSeq) {\n    return false;\n  }\n",
  "  return incomingSeq === lastSeq + 1;\n}\n```\n\n",
  "**生成完成**：本地语法高亮与排版已就绪。",
];

/** Isolated spike row subscribing ONLY to `s.messagesById[messageId]`. */
const SpikeChatMessageRow = memo(function SpikeChatMessageRow({
  messageId,
}: {
  messageId: string;
}) {
  const message = useChatSpikeStore((s) => s.messagesById[messageId]);
  const [copied, setCopied] = useState(false);
  const renderCountRef = useRef(0);
  renderCountRef.current += 1;

  if (!message) {
    return null;
  }

  const counter = (
    <span data-testid={`render-counter-${message.id}`} className="sr-only">
      渲染 #{renderCountRef.current}
    </span>
  );

  if (message.role === "user") {
    return (
      <article
        data-testid={`chat-message-${message.id}`}
        data-render-count={renderCountRef.current}
        className="flex flex-col items-end gap-1"
      >
        <div className="max-w-[85%] rounded-lg bg-subtle px-4 py-2.5 text-body leading-relaxed text-ink">
          <div className="whitespace-pre-wrap break-words">{message.content}</div>
        </div>
        {counter}
      </article>
    );
  }

  const isStreaming = message.status === "streaming";
  const stateLabel =
    message.status === "stopped"
      ? "已停止"
      : message.status === "interrupted"
        ? "已中断"
        : message.status === "failed"
          ? "生成未完成"
          : null;

  return (
    <article
      data-testid={`chat-message-${message.id}`}
      data-render-count={renderCountRef.current}
      className="group space-y-2"
    >
      <header className="flex flex-wrap items-center gap-1.5 text-meta">
        <span className="text-ink-muted">{message.modelId ?? message.authorLabel}</span>
        {stateLabel ? <Badge tone="warn">{stateLabel}</Badge> : null}
        {counter}
      </header>

      {message.reasoning ? (
        <ReasoningBlock
          reasoning={message.reasoning}
          isStreaming={isStreaming && !message.content}
        />
      ) : null}

      {!message.content && isStreaming ? (
        message.reasoning ? null : (
          <div className="inline-flex items-center gap-2 py-1 text-meta text-ink-secondary">
            <Loader2 className="h-3.5 w-3.5 animate-spin text-accent" aria-hidden="true" />
            <span>正在生成…</span>
          </div>
        )
      ) : (
        <div className="text-ink">
          <OfflineMarkdown content={message.content} isStreaming={isStreaming} />
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 text-meta text-ink-muted opacity-0 transition-opacity group-hover:opacity-100 group-focus-within:opacity-100">
        {!isStreaming && message.content ? (
          <Button
            size="xs"
            variant="ghost"
            onClick={() =>
              void copyText(message.content).then((ok) => {
                if (ok) {
                  setCopied(true);
                  window.setTimeout(() => setCopied(false), 1500);
                }
              })
            }
          >
            {copied ? (
              <Check className="h-3 w-3 text-ok-ink" aria-hidden="true" />
            ) : (
              <Copy className="h-3 w-3" aria-hidden="true" />
            )}
            {copied ? "已复制" : "复制"}
          </Button>
        ) : (
          <span />
        )}
        {message.tokenSummary ? (
          <span className="metric-num text-caption">{message.tokenSummary}</span>
        ) : null}
      </div>
    </article>
  );
});

export function ChatSpikeWorkbench() {
  const messageIds = useChatSpikeStore((s) => s.messageIds);
  const activeStreamMessageId = useChatSpikeStore((s) => s.activeStreamMessageId);
  const cursor = useChatSpikeStore((s) => s.cursor);
  const startSyntheticStream = useChatSpikeStore((s) => s.startSyntheticStream);
  const consumeStreamFrame = useChatSpikeStore((s) => s.consumeStreamFrame);
  const stopActiveStream = useChatSpikeStore((s) => s.stopActiveStream);
  const appendUnclosedFenceSample = useChatSpikeStore((s) => s.appendUnclosedFenceSample);
  const submitUserPrompt = useChatSpikeStore((s) => s.submitUserPrompt);
  const resetChatSpike = useChatSpikeStore((s) => s.resetChatSpike);

  const [autoStreamEnabled, setAutoStreamEnabled] = useState(false);
  const [debugPanelOpen, setDebugPanelOpen] = useState(false);

  useEffect(() => {
    if (!autoStreamEnabled) {
      return;
    }

    const { operationId, epoch } = startSyntheticStream(
      "启动本地流式对话演练，验证增量渲染与底部平滑跟随。",
      false,
    );

    let seq = 0;
    let chunkIndex = 0;

    const timer = window.setInterval(() => {
      if (chunkIndex >= STREAMING_CHUNKS.length) {
        seq += 1;
        consumeStreamFrame({
          version: 1,
          epoch,
          operationId,
          seq,
          kind: "completed",
          payload: {
            tokenSummary: "输入 128 · 输出 312 · 41.6 tok/s",
          },
        });
        setAutoStreamEnabled(false);
        window.clearInterval(timer);
        return;
      }

      seq += 1;
      consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq,
        kind: "delta",
        payload: {
          deltaText: STREAMING_CHUNKS[chunkIndex],
        },
      });
      chunkIndex += 1;
    }, 95);

    return () => {
      window.clearInterval(timer);
    };
  }, [autoStreamEnabled, consumeStreamFrame, startSyntheticStream]);

  const handleInjectDuplicateAndStaleFrames = () => {
    const currentOp = cursor.operationId ?? "op-none";
    consumeStreamFrame({
      version: 1,
      epoch: Math.max(0, cursor.acceptedEpoch - 1),
      operationId: currentOp,
      seq: cursor.lastAppliedSeq + 1,
      kind: "delta",
      payload: { deltaText: "【不应出现的旧 Epoch 污染文本】" },
    });
    consumeStreamFrame({
      version: 1,
      epoch: cursor.acceptedEpoch,
      operationId: currentOp,
      seq: cursor.lastAppliedSeq,
      kind: "delta",
      payload: { deltaText: "【不应出现的重复 Seq 污染文本】" },
    });
  };

  const handleUserSend = useCallback(
    (text: string) => {
      submitUserPrompt(text);
    },
    [submitUserPrompt],
  );

  const handleStopStream = useCallback(() => {
    stopActiveStream();
    setAutoStreamEnabled(false);
  }, [stopActiveStream]);

  const pinnedIds = useMemo(
    () => (activeStreamMessageId ? [activeStreamMessageId] : []),
    [activeStreamMessageId],
  );
  const renderItem = useCallback(
    (id: string) => <SpikeChatMessageRow messageId={id} />,
    [],
  );

  return (
    <div data-testid="chat-spike-workbench" className="flex h-full min-h-0 flex-col bg-canvas">
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-warn-line bg-warn-bg px-4 py-2 text-meta text-warn-ink">
        <div className="flex items-center gap-2">
          <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>{UNCONNECTED_HOST_RUNTIME_LABEL} · 当前为离线演练，不会保存对话或请求推理服务</span>
        </div>
        <Badge tone="warn">离线演练</Badge>
      </div>

      <div className="shrink-0 border-b border-line px-3 py-2">
        <div className="flex h-8 items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="text-control font-semibold text-ink">示例对话</span>
            {activeStreamMessageId ? <Badge tone="accent">生成中</Badge> : null}
          </div>
          <div className="flex items-center gap-1.5">
            <Button size="xs" variant="ghost" onClick={resetChatSpike} title="重置当前示例对话">
              <RotateCcw className="h-3 w-3" aria-hidden="true" />
              重置对话
            </Button>
            <Button
              size="xs"
              variant={debugPanelOpen ? "primary" : "secondary"}
              aria-expanded={debugPanelOpen}
              onClick={() => setDebugPanelOpen((v) => !v)}
              data-testid="toggle-chat-debug-drawer"
            >
              <FlaskConical className="h-3 w-3" aria-hidden="true" />
              流式演练
            </Button>
          </div>
        </div>

        {debugPanelOpen ? (
          <motion.div
            initial={{ opacity: 0, y: -4 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: DURATION.base, ease: EASE_OUT_QUINT }}
            className="mt-2 flex flex-wrap items-center justify-between gap-2.5 rounded-md border border-line bg-subtle px-3.5 py-2.5 text-meta"
          >
            <div className="flex flex-wrap items-center gap-2.5">
              <label className="inline-flex items-center gap-2 font-medium text-ink cursor-pointer">
                <Switch
                  aria-label="合成流式演示开关"
                  checked={autoStreamEnabled}
                  onCheckedChange={(checked) => {
                    if (!checked && activeStreamMessageId) {
                      stopActiveStream();
                    }
                    setAutoStreamEnabled(checked);
                  }}
                />
                <span>流式演示</span>
              </label>

              {!autoStreamEnabled ? (
                <Button size="xs" variant="primary" onClick={() => setAutoStreamEnabled(true)}>
                  <Play className="h-3 w-3" aria-hidden="true" />
                  单次流式演练
                </Button>
              ) : (
                <Button size="xs" variant="danger" onClick={handleStopStream}>
                  <Square className="h-3 w-3" aria-hidden="true" />
                  停止生成
                </Button>
              )}

              <Button size="xs" variant="outline" onClick={appendUnclosedFenceSample}>
                <Code2 className="h-3 w-3" aria-hidden="true" />
                未闭合代码围栏
              </Button>

              <Button size="xs" variant="outline" onClick={handleInjectDuplicateAndStaleFrames}>
                <ShieldAlert className="h-3 w-3" aria-hidden="true" />
                乱序帧校验
              </Button>
            </div>

            <div className="flex flex-wrap items-center gap-1.5 metric-num">
              <Badge tone="outline">epoch {cursor.acceptedEpoch}</Badge>
              <Badge tone="outline">seq {cursor.lastAppliedSeq}</Badge>
              <Badge tone={cursor.droppedFrames > 0 ? "warn" : "neutral"}>
                拦截 {cursor.droppedFrames}
              </Badge>
            </div>
          </motion.div>
        ) : null}
      </div>

      <MessageList ids={messageIds} renderItem={renderItem} pinnedIds={pinnedIds} />

      <ChatComposer
        onSend={handleUserSend}
        isGenerating={Boolean(activeStreamMessageId)}
        onStop={handleStopStream}
      />
    </div>
  );
}
