import {
  BookOpen,
  Download,
  Globe,
  Loader2,
  MoreHorizontal,
  PanelLeftClose,
  PanelLeftOpen,
  Settings2,
  Swords,
  Trash2,
  X,
} from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { IconButton } from "@/components/ui/icon-button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { getChatBridgeClient } from "@/lib/bridge-client";
import { copyText } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { toast } from "@/stores/toast-store";
import { useChatLayout } from "./chat-layout";
import { ModelPicker } from "./model-picker";
import { QuotaCapsule } from "./quota-capsule";

export function conversationToMarkdown(): string {
  const { activeSummary, messageIds, messagesById } = useChatStore.getState();
  const parts = [`# ${activeSummary?.title || "对话"}`];
  for (const id of messageIds) {
    const msg = messagesById[id];
    if (!msg || !msg.text) {
      continue;
    }
    const model = msg.attempts[msg.attempts.length - 1]?.model;
    const who = msg.role === "user" ? "用户" : model ? `助手（${model}）` : "助手";
    parts.push(`**${who}**\n\n${msg.text}`);
  }
  return `${parts.join("\n\n")}\n`;
}

function ConversationSettingsDialog({ onClose }: { onClose: () => void }) {
  const activeSummary = useChatStore((s) => s.activeSummary);
  const knownPrompt = useChatStore((s) =>
    s.activeSummary ? s.knownSystemPrompts[s.activeSummary.id] : undefined,
  );
  const isUpdating = useChatStore((s) => s.isUpdatingSettings);
  const [prompt, setPrompt] = useState(knownPrompt ?? "");
  const [promptDirty, setPromptDirty] = useState(false);
  const [webSearch, setWebSearch] = useState(activeSummary?.webSearch ?? false);

  const activeId = activeSummary?.id ?? null;
  const prevActiveIdRef = useRef(activeId);

  // Sync hydrated `knownPrompt` if it arrives asynchronously while open before user edits.
  useEffect(() => {
    if (prevActiveIdRef.current !== activeId) {
      prevActiveIdRef.current = activeId;
      setPromptDirty(false);
      setPrompt(knownPrompt ?? "");
      setWebSearch(activeSummary?.webSearch ?? false);
      return;
    }
    if (!promptDirty && knownPrompt !== undefined) {
      setPrompt(knownPrompt);
    }
  }, [activeId, activeSummary?.webSearch, knownPrompt, promptDirty]);

  return (
    <Dialog open onOpenChange={(open) => !open && !isUpdating && onClose()}>
      <DialogContent
        title="对话设置"
        description="修改只影响此对话之后的回复；正在生成的回复保持原设置。"
        data-testid="chat-conversation-settings-dialog"
      >
        <div className="space-y-4 text-control">
          <div className="space-y-1.5">
            <label htmlFor="chat-settings-system-prompt" className="font-medium text-ink">
              对话专属设定
            </label>
            <Textarea
              id="chat-settings-system-prompt"
              data-testid="chat-settings-system-prompt"
              rows={4}
              value={prompt}
              onChange={(e) => {
                setPromptDirty(true);
                setPrompt(e.target.value);
              }}
              placeholder="例如：仅用精炼中文回答，代码示例使用 Go…"
            />
          </div>
          <label className="flex items-center justify-between gap-3">
            <span className="inline-flex items-center gap-1.5 font-medium text-ink">
              <Globe className="h-3.5 w-3.5" aria-hidden="true" />
              联网搜索
            </span>
            <Switch
              aria-label="联网搜索"
              data-testid="chat-settings-websearch-switch"
              checked={webSearch}
              onCheckedChange={setWebSearch}
            />
          </label>
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="outline" disabled={isUpdating} onClick={onClose}>
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={isUpdating}
              data-testid="chat-settings-save-btn"
              onClick={() => {
                void useChatStore
                  .getState()
                  .updateConversationSettings(prompt, webSearch)
                  .then((ok) => ok && onClose());
              }}
            >
              保存
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function DeleteConversationDialog({ onClose }: { onClose: () => void }) {
  const activeSummary = useChatStore((s) => s.activeSummary);
  const [isDeleting, setIsDeleting] = useState(false);
  if (!activeSummary) {
    return null;
  }
  return (
    <Dialog open onOpenChange={(open) => !open && !isDeleting && onClose()}>
      <DialogContent
        title="删除本地对话"
        description="删除后该对话的全部消息、尝试记录与无其他引用的本地图片将被移除，无法恢复。"
        data-testid="chat-header-delete-dialog"
      >
        <div className="space-y-4 text-control">
          <div className="rounded-sm border border-line bg-subtle px-3 py-2">
            <div className="font-medium text-ink">{activeSummary.title}</div>
            <div className="mt-0.5 text-meta text-ink-muted metric-num">
              共 {activeSummary.messageCount} 条消息
            </div>
          </div>
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="outline" disabled={isDeleting} onClick={onClose}>
              取消
            </Button>
            <Button
              size="sm"
              variant="danger"
              disabled={isDeleting}
              data-testid="chat-header-delete-confirm-btn"
              onClick={() => {
                setIsDeleting(true);
                void useChatStore
                  .getState()
                  .deleteConversation(activeSummary.id, activeSummary.version)
                  .finally(() => {
                    setIsDeleting(false);
                    onClose();
                  });
              }}
            >
              确认删除
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function sanitizeDisplayConversationTitle(rawTitle: string): string {
  const compact = rawTitle.replace(/\s+/g, " ").trim();
  if (!compact) {
    return "新对话";
  }
  const cleaned = compact
    .replace(/^#{1,6}\s*/, "")
    .replace(/\*\*/g, "")
    .replace(/^(?:对话)?标题\s*[：:]\s*/, "")
    .replace(/^#{1,6}\s*/, "")
    .trim();
  return cleaned || compact;
}

function ConversationTitle() {
  const activeSummary = useChatStore((s) => s.activeSummary);
  const [renaming, setRenaming] = useState(false);
  const [draft, setDraft] = useState("");
  const inputRef = useRef<HTMLInputElement | null>(null);
  const committingRef = useRef(false);
  const renameHintId = useId();

  useEffect(() => {
    if (renaming) {
      inputRef.current?.focus();
      inputRef.current?.select();
    }
  }, [renaming]);

  useEffect(() => {
    setRenaming(false);
  }, [activeSummary?.id]);

  if (!activeSummary) {
    return (
      <span data-testid="chat-active-title" className="truncate text-control text-ink-muted">
        新对话
      </span>
    );
  }

  const startRename = () => {
    setDraft(activeSummary.title);
    setRenaming(true);
  };

  const commit = async () => {
    if (committingRef.current) {
      return;
    }
    const next = draft.trim();
    if (!next || next === activeSummary.title) {
      setRenaming(false);
      return;
    }
    committingRef.current = true;
    const ok = await useChatStore
      .getState()
      .renameConversation(activeSummary.id, activeSummary.version, next);
    committingRef.current = false;
    if (ok) {
      setRenaming(false);
    }
  };

  if (renaming) {
    return (
      <Input
        ref={inputRef}
        uiSize="sm"
        aria-label="重命名对话"
        data-testid="chat-header-rename-input"
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={() => void commit()}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing || e.keyCode === 229) {
            return;
          }
          if (e.key === "Enter") {
            e.preventDefault();
            void commit();
          } else if (e.key === "Escape") {
            e.preventDefault();
            setRenaming(false);
          }
        }}
        className="min-w-0 max-w-80 flex-1"
      />
    );
  }

  return (
    <>
      <h1
        data-testid="chat-active-title"
        tabIndex={0}
        aria-describedby={renameHintId}
        title="双击或按 F2 重命名对话"
        onDoubleClick={startRename}
        onKeyDown={(e) => {
          if (e.key === "F2") {
            e.preventDefault();
            startRename();
          }
        }}
        className="min-w-0 cursor-text truncate rounded-xs px-1 text-control font-semibold text-ink transition-colors duration-[var(--dur-fast)] hover:bg-subtle/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
      >
        {sanitizeDisplayConversationTitle(activeSummary.title)}
      </h1>
      <span id={renameHintId} className="sr-only">
        双击或按 F2 重命名对话
      </span>
    </>
  );
}

/** Single 48px bar: conditional sidebar toggle · title · quota capsule · model · ⋯ */
export function ChatHeader({
  isGenerating,
  onOpenLibrary,
}: {
  isGenerating: boolean;
  onOpenLibrary: () => void;
}) {
  const activeSummary = useChatStore((s) => s.activeSummary);
  const isArenaActive = useChatStore(
    (s) => s.arenaModeEnabled || Boolean(s.activeArenaSession),
  );
  const { narrow, appSidebarMounted, sidebarVisible, toggleSidebar } = useChatLayout();
  const [dialog, setDialog] = useState<"settings" | "delete" | null>(null);

  // Hide duplicate toggle icon when the desktop `AppSidebar` is already expanded beside us.
  const showSidebarToggle = narrow || !appSidebarMounted || !sidebarVisible;

  if (isArenaActive) {
    return (
      <header
        data-testid="chat-header"
        className="flex h-12 shrink-0 items-center gap-1.5 border-b border-line px-2 sm:px-3"
      >
        {showSidebarToggle ? (
          <IconButton
            label={sidebarVisible ? "收起对话列表" : "展开对话列表"}
            shortcut="Ctrl+["
            size="icon-sm"
            data-testid="chat-toggle-sidebar-btn"
            onClick={toggleSidebar}
            icon={
              sidebarVisible ? (
                <PanelLeftClose className="h-4 w-4" aria-hidden="true" />
              ) : (
                <PanelLeftOpen className="h-4 w-4" aria-hidden="true" />
              )
            }
          />
        ) : null}

        <div className="flex min-w-0 flex-1 items-center gap-2">
          <span className="inline-flex shrink-0 items-center gap-1.5 text-control font-semibold text-ink">
            <Swords className="h-4 w-4 text-accent-strong" aria-hidden="true" />
            <span>双模型对比</span>
          </span>
          <span className="hidden truncate text-meta text-ink-muted sm:inline">
            并排比较两个模型的回复，可随时采纳任一回答继续单聊
          </span>
          {isGenerating ? (
            <span
              data-testid="chat-generating-badge"
              className="inline-flex shrink-0 items-center text-accent"
            >
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
              <span className="sr-only">生成中</span>
            </span>
          ) : null}
        </div>

        <Button
          size="xs"
          variant="outline"
          data-testid="arena-exit-btn"
          onClick={() => void useChatStore.getState().exitArenaSession()}
        >
          <X className="h-3.5 w-3.5" aria-hidden="true" />
          退出对比
        </Button>
      </header>
    );
  }

  const exportMarkdown = async () => {
    const port = getChatBridgeClient();
    if (port.isAvailable() && activeSummary) {
      try {
        const result = await port.exportConversation(activeSummary.id);
        if (result.status === "saved") {
          toast.success("已导出 Markdown 文件");
        } else if (result.status === "cancelled") {
          return;
        } else {
          toast.error("导出 Markdown 失败");
        }
      } catch {
        toast.error("导出 Markdown 失败");
      }
      return;
    }

    const ok = await copyText(conversationToMarkdown());
    if (ok) {
      toast.success("已将对话 Markdown 复制到剪贴板");
    } else {
      toast.error("无法写入剪贴板");
    }
  };

  return (
    <header
      data-testid="chat-header"
      className="flex h-12 shrink-0 items-center gap-1.5 border-b border-line px-2 sm:px-3"
    >
      {showSidebarToggle ? (
        <IconButton
          label={sidebarVisible ? "收起对话列表" : "展开对话列表"}
          shortcut="Ctrl+["
          size="icon-sm"
          data-testid="chat-toggle-sidebar-btn"
          onClick={toggleSidebar}
          icon={
            sidebarVisible ? (
              <PanelLeftClose className="h-4 w-4" aria-hidden="true" />
            ) : (
              <PanelLeftOpen className="h-4 w-4" aria-hidden="true" />
            )
          }
        />
      ) : null}

      <div className="flex min-w-0 flex-1 items-center gap-1.5">
        <ConversationTitle />
        {isGenerating ? (
          <span
            data-testid="chat-generating-badge"
            className="inline-flex shrink-0 items-center text-accent"
          >
            <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            <span className="sr-only">生成中</span>
          </span>
        ) : null}
      </div>

      <QuotaCapsule />

      <ModelPicker />

      {activeSummary?.webSearch ? (
        <span data-testid="chat-active-websearch-badge" className="sr-only">
          联网搜索已开启
        </span>
      ) : null}

      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label="对话操作"
            data-testid="chat-header-more-btn"
          >
            <MoreHorizontal className="h-4 w-4" aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuItem
            disabled={!activeSummary}
            data-testid="chat-header-settings-item"
            onSelect={() => setDialog("settings")}
          >
            <Settings2 className="h-3.5 w-3.5" aria-hidden="true" />
            对话设置
          </DropdownMenuItem>
          <DropdownMenuItem data-testid="chat-open-library-btn" onSelect={onOpenLibrary}>
            <BookOpen className="h-3.5 w-3.5" aria-hidden="true" />
            记忆与技能库
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={!activeSummary}
            data-testid="chat-header-export-item"
            onSelect={() => void exportMarkdown()}
          >
            <Download className="h-3.5 w-3.5" aria-hidden="true" />
            导出 Markdown
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            destructive
            disabled={!activeSummary}
            data-testid="chat-header-delete-item"
            onSelect={() => setDialog("delete")}
          >
            <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
            删除对话
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      {dialog === "settings" ? (
        <ConversationSettingsDialog onClose={() => setDialog(null)} />
      ) : null}
      {dialog === "delete" ? <DeleteConversationDialog onClose={() => setDialog(null)} /> : null}
    </header>
  );
}
