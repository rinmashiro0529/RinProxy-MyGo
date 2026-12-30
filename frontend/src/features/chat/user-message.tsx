import { Check, Copy, Image as ImageIcon, Pencil } from "lucide-react";
import { type KeyboardEvent, useEffect, useRef, useState } from "react";
import type { ChatMessage } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { Textarea } from "@/components/ui/textarea";
import { getChatBridgeClient } from "@/lib/bridge-client";
import { cn, copyText } from "@/lib/utils";
import { useChatEditRequestStore } from "@/stores/chat-draft-store";
import { useChatStore } from "@/stores/chat-store";
import type { MessageStylePreference } from "@/stores/preferences-store";
import type { MessageTypography } from "./assistant-message";

export function UserMessage({
  message,
  conversationId,
  isConversationBusy,
  messageStyle,
  typography,
  renderCount,
}: {
  message: ChatMessage;
  conversationId?: string;
  isConversationBusy: boolean;
  messageStyle: MessageStylePreference;
  typography: MessageTypography;
  renderCount: number;
}) {
  const [editing, setEditing] = useState(false);
  const [editDraft, setEditDraft] = useState("");
  const [copied, setCopied] = useState(false);
  const editRef = useRef<HTMLTextAreaElement | null>(null);
  const activeConversationId = useChatStore((s) => s.activeConversationId);
  const effectiveConversationId = conversationId ?? activeConversationId ?? "";
  const [thumbnails, setThumbnails] = useState<string[]>([]);

  useEffect(() => {
    if (message.imageCount <= 0 || !effectiveConversationId) {
      setThumbnails([]);
      return;
    }
    const port = getChatBridgeClient();
    if (!port.isAvailable()) {
      setThumbnails([]);
      return;
    }
    let cancelled = false;
    void port
      .getMessageImageThumbnails(effectiveConversationId, message.id)
      .then((urls) => {
        if (!cancelled) {
          setThumbnails(Array.isArray(urls) ? urls.filter(Boolean) : []);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setThumbnails([]);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [effectiveConversationId, message.id, message.imageCount]);

  // Per-message selector: other rows see a constant 0 and never re-render.
  const editTick = useChatEditRequestStore((s) =>
    s.targetMessageId === message.id ? s.tick : 0,
  );
  const handledTickRef = useRef(editTick);
  useEffect(() => {
    if (editTick === 0 || editTick === handledTickRef.current) {
      return;
    }
    handledTickRef.current = editTick;
    if (!isConversationBusy) {
      setEditDraft(message.text);
      setEditing(true);
    }
  }, [editTick, isConversationBusy, message.text]);

  useEffect(() => {
    if (editing) {
      editRef.current?.focus();
    }
  }, [editing]);

  const canSubmit = editDraft.trim().length > 0 || message.imageCount > 0;

  const startEditing = () => {
    if (isConversationBusy) {
      return;
    }
    setEditDraft(message.text);
    setEditing(true);
  };

  const flashCopied = (ok: boolean) => {
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    }
  };

  const handleCopy = () => {
    if (!message.text) {
      return;
    }
    void copyText(message.text).then(flashCopied);
  };

  const handleSubmitEdit = async () => {
    if (!canSubmit) {
      return;
    }
    setEditing(false);
    await useChatStore.getState().editAndResendMessage(message.id, editDraft.trim());
  };

  const handleEditKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    const native = e.nativeEvent as globalThis.KeyboardEvent;
    if (native.isComposing || native.keyCode === 229) {
      return;
    }
    if (e.key === "Escape") {
      e.preventDefault();
      setEditing(false);
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
      e.preventDefault();
      void handleSubmitEdit();
    }
  };

  const bubbles = messageStyle === "bubbles";

  return (
    <article
      data-testid={`chat-message-${message.id}`}
      data-render-count={renderCount}
      data-role="user"
      className={cn("group flex flex-col gap-1", bubbles ? "items-end" : "items-stretch")}
    >
      {editing ? (
        <div className="w-full max-w-2xl space-y-2.5 self-end rounded-xl border border-line-strong bg-elevated p-3 shadow-raised transition-[border-color,box-shadow] duration-[var(--dur-fast)] focus-within:border-accent/55 focus-within:shadow-focus">
          <Textarea
            ref={editRef}
            aria-label="编辑用户消息"
            data-testid={`chat-edit-textarea-${message.id}`}
            rows={3}
            value={editDraft}
            onChange={(e) => setEditDraft(e.target.value)}
            onKeyDown={handleEditKeyDown}
            className="min-h-16 resize-y border-0 bg-transparent px-1 py-0.5 shadow-none hover:border-transparent focus-visible:border-transparent focus-visible:ring-0"
          />
          <div className="flex items-center justify-between gap-2 pt-0.5">
            <span className="text-caption text-ink-muted">Ctrl+Enter 保存并重发 · Esc 取消</span>
            <div className="flex items-center gap-1.5">
              <Button
                size="xs"
                variant="outline"
                data-testid={`chat-edit-cancel-${message.id}`}
                onClick={() => setEditing(false)}
              >
                取消
              </Button>
              <Button
                size="xs"
                variant="primary"
                disabled={!canSubmit}
                data-testid={`chat-edit-submit-${message.id}`}
                onClick={() => void handleSubmitEdit()}
              >
                保存并重发
              </Button>
            </div>
          </div>
        </div>
      ) : (
        <ContextMenu>
          <ContextMenuTrigger asChild>
            <div
              className={cn(
                "flex flex-col gap-1",
                bubbles ? "max-w-[85%] items-end" : "w-full items-start",
              )}
            >
              <div
                data-reading-size={String(typography.fontSize)}
                className={cn(
                  "min-w-0 space-y-1.5 leading-relaxed text-ink",
                  typography.serif && "font-serif",
                  bubbles
                    ? "rounded-lg bg-user-bubble px-4 py-2.5"
                    : "w-full border-l-2 border-line pl-3",
                )}
              >
                {message.text ? (
                  <div className="whitespace-pre-wrap break-words">{message.text}</div>
                ) : null}
                {message.imageCount > 0 ? (
                  thumbnails.length > 0 ? (
                    <div
                      data-testid={`user-message-thumbnails-${message.id}`}
                      className="grid max-w-xs grid-cols-2 gap-1.5 pt-0.5"
                    >
                      {thumbnails.map((src, idx) => (
                        <img
                          key={`${message.id}-thumb-${idx}`}
                          src={src}
                          alt={`图片 ${idx + 1}`}
                          className="h-24 w-full rounded-sm border border-line object-cover"
                        />
                      ))}
                    </div>
                  ) : (
                    <div
                      data-testid={`user-message-image-pill-${message.id}`}
                      className="inline-flex items-center gap-1 text-meta text-ink-secondary"
                    >
                      <ImageIcon className="h-3 w-3" aria-hidden="true" />
                      <span>包含 {message.imageCount} 张图片</span>
                    </div>
                  )
                ) : null}
              </div>

              <div className="flex items-center gap-1 opacity-0 transition-opacity duration-[var(--dur-fast)] group-hover:opacity-100 group-focus-within:opacity-100">
                {message.text ? (
                  <Button
                    size="xs"
                    variant="ghost"
                    aria-label={copied ? "已复制消息" : "复制消息"}
                    data-testid={`chat-user-copy-btn-${message.id}`}
                    onClick={handleCopy}
                    className="h-6 px-2 text-caption text-ink-muted hover:text-ink"
                  >
                    {copied ? (
                      <Check className="h-3 w-3 text-ok-ink" aria-hidden="true" />
                    ) : (
                      <Copy className="h-3 w-3" aria-hidden="true" />
                    )}
                    {copied ? "已复制" : "复制"}
                  </Button>
                ) : null}
                <Button
                  size="xs"
                  variant="ghost"
                  aria-label="编辑并重新发送"
                  title="编辑并重新发送"
                  disabled={isConversationBusy}
                  data-testid={`chat-edit-btn-${message.id}`}
                  onClick={startEditing}
                  className="h-6 px-2 text-caption text-ink-muted hover:text-ink"
                >
                  <Pencil className="h-3 w-3" aria-hidden="true" />
                  编辑
                </Button>
              </div>
            </div>
          </ContextMenuTrigger>

          <ContextMenuContent>
            <ContextMenuItem
              disabled={!message.text}
              data-testid={`chat-user-ctx-copy-${message.id}`}
              onSelect={handleCopy}
            >
              <Copy className="h-3.5 w-3.5" aria-hidden="true" />
              复制全文
            </ContextMenuItem>
            <ContextMenuItem
              disabled={isConversationBusy}
              data-testid={`chat-user-ctx-edit-${message.id}`}
              onSelect={startEditing}
            >
              <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
              编辑
            </ContextMenuItem>
          </ContextMenuContent>
        </ContextMenu>
      )}
      <span data-testid={`render-counter-${message.id}`} className="sr-only">
        渲染 #{renderCount}
      </span>
    </article>
  );
}
