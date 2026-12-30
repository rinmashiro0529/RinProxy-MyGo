import {
  Check,
  ChevronDown,
  ChevronRight,
  Folder,
  FolderInput,
  FolderOutput,
  FolderPlus,
  Loader2,
  MoreHorizontal,
  Pencil,
  Pin,
  PinOff,
  Plus,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { motion } from "motion/react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import type { ChatFolder, ChatSummary } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { IconButton } from "@/components/ui/icon-button";
import { Input } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { ACTION_COPY } from "@/lib/copy";
import { DURATION, EASE_SNAPPY, LAYOUT_TRANSITION } from "@/lib/motion-tokens";
import { shortcutLabel } from "@/lib/shortcuts";
import { sanitizeConversationTitle } from "@/lib/title-sanitize";
import { cn } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";

export type ConversationGroupKey = "recent" | "today" | "yesterday" | "week" | "earlier";

export const CONVERSATION_GROUP_LABELS: Readonly<Record<ConversationGroupKey, string>> = {
  recent: "最近",
  today: "今天",
  yesterday: "昨天",
  week: "近 7 天",
  earlier: "更早",
};

const GROUP_ORDER: readonly ConversationGroupKey[] = [
  "recent",
  "today",
  "yesterday",
  "week",
  "earlier",
];

const ROW_MOTION_TRANSITION = {
  layout: LAYOUT_TRANSITION,
  opacity: { duration: DURATION.fast, ease: EASE_SNAPPY },
  y: { duration: DURATION.fast, ease: EASE_SNAPPY },
} as const;

export interface ConversationGroup {
  key: ConversationGroupKey;
  label: string;
  items: ChatSummary[];
}

/** `updatedAt` is a decimal millisecond string (F1); `"0"` or anything unparsable is unknown. */
function parseTimestampMs(raw: string | undefined): number | null {
  if (!raw || !/^\d+$/.test(raw)) {
    return null;
  }
  const ms = Number(raw);
  return ms > 0 && Number.isSafeInteger(ms) ? ms : null;
}

/**
 * Buckets conversations by local calendar day of `updatedAt`, keeping input order inside
 * each bucket. Unknown timestamps fall back to a single 最近 group.
 */
export function groupConversationsByTime(
  summaries: readonly ChatSummary[],
  now: number = Date.now(),
): ConversationGroup[] {
  const today = new Date(now);
  today.setHours(0, 0, 0, 0);
  const startOfDay = (daysAgo: number) => {
    const d = new Date(today);
    d.setDate(d.getDate() - daysAgo);
    return d.getTime();
  };
  const startToday = today.getTime();
  const startYesterday = startOfDay(1);
  const startWeek = startOfDay(6);

  const buckets: Record<ConversationGroupKey, ChatSummary[]> = {
    recent: [],
    today: [],
    yesterday: [],
    week: [],
    earlier: [],
  };
  for (const item of summaries) {
    const ts = parseTimestampMs(item.updatedAt);
    const key: ConversationGroupKey =
      ts === null
        ? "recent"
        : ts >= startToday
          ? "today"
          : ts >= startYesterday
            ? "yesterday"
            : ts >= startWeek
              ? "week"
              : "earlier";
    buckets[key].push(item);
  }
  return GROUP_ORDER.filter((key) => buckets[key].length > 0).map((key) => ({
    key,
    label: CONVERSATION_GROUP_LABELS[key],
    items: buckets[key],
  }));
}

function RenameInput({
  item,
  onDone,
}: {
  item: ChatSummary;
  onDone: () => void;
}) {
  const [draft, setDraft] = useState(
    () => sanitizeConversationTitle(item.title) || item.title,
  );
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    inputRef.current?.focus();
    inputRef.current?.select();
  }, []);

  const commit = async () => {
    const next = draft.trim();
    if (!next || next === item.title) {
      onDone();
      return;
    }
    const ok = await useChatStore.getState().renameConversation(item.id, item.version, next);
    if (ok) {
      onDone();
    }
  };

  return (
    <div className="flex items-center gap-1 px-1 py-1">
      <Input
        ref={inputRef}
        type="text"
        uiSize="sm"
        aria-label="重命名对话标题输入框"
        data-testid="chat-rename-input"
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing || e.keyCode === 229) {
            return;
          }
          if (e.key === "Enter") {
            e.preventDefault();
            void commit();
          } else if (e.key === "Escape") {
            e.preventDefault();
            onDone();
          }
        }}
        className="min-w-0 flex-1"
      />
      <IconButton
        label="保存标题"
        size="icon-sm"
        data-testid="chat-rename-save-btn"
        className="h-7 w-7"
        onClick={() => void commit()}
        icon={<Check className="h-3.5 w-3.5" aria-hidden="true" />}
      />
    </div>
  );
}

function FolderRenameInput({
  folder,
  onDone,
}: {
  folder: ChatFolder;
  onDone: () => void;
}) {
  const [draft, setDraft] = useState(folder.name);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    inputRef.current?.focus();
    inputRef.current?.select();
  }, []);

  const commit = async () => {
    const next = draft.trim();
    if (!next || next === folder.name) {
      onDone();
      return;
    }
    const ok = await useChatStore.getState().renameFolder(folder.id, next);
    if (ok) {
      onDone();
    }
  };

  return (
    <div className="flex items-center gap-1 px-1 py-1">
      <Input
        ref={inputRef}
        type="text"
        uiSize="sm"
        aria-label="重命名文件夹名称输入框"
        data-testid="chat-folder-rename-input"
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing || e.keyCode === 229) {
            return;
          }
          if (e.key === "Enter") {
            e.preventDefault();
            void commit();
          } else if (e.key === "Escape") {
            e.preventDefault();
            onDone();
          }
        }}
        className="min-w-0 flex-1"
      />
      <IconButton
        label="保存文件夹名称"
        size="icon-sm"
        data-testid="chat-folder-rename-save-btn"
        className="h-7 w-7"
        onClick={() => void commit()}
        icon={<Check className="h-3.5 w-3.5" aria-hidden="true" />}
      />
    </div>
  );
}

function ConversationRow({
  item,
  folders,
  active,
  isLive,
  isRenaming,
  onSelect,
  onTogglePin,
  onMoveToFolder,
  onCreateFolder,
  onRename,
  onRenameDone,
  onDelete,
}: {
  item: ChatSummary;
  folders: readonly ChatFolder[];
  active: boolean;
  isLive: boolean;
  isRenaming: boolean;
  onSelect: () => void;
  onTogglePin: () => void;
  onMoveToFolder: (folderId: string) => void;
  onCreateFolder: () => void;
  onRename: () => void;
  onRenameDone: () => void;
  onDelete: () => void;
}) {
  // Entering rename from a menu must not hand focus back to the menu trigger.
  const keepFocusRef = useRef(false);
  const title = sanitizeConversationTitle(item.title) || "新对话";
  const preventFocusRestore = (e: Event) => {
    if (keepFocusRef.current) {
      keepFocusRef.current = false;
      e.preventDefault();
    }
  };
  const startRename = () => {
    keepFocusRef.current = true;
    onRename();
  };

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-testid={`chat-summary-item-${item.id}`}
          data-active={active ? "true" : undefined}
          data-pinned={item.pinned ? "true" : undefined}
          data-folder-id={item.folderId || undefined}
          className={cn(
            "group relative rounded-sm transition-colors duration-[var(--dur-fast)]",
            active ? "bg-hover/85" : "hover:bg-hover/55",
          )}
        >
          {isRenaming ? (
            <RenameInput item={item} onDone={onRenameDone} />
          ) : (
            <>
              <button
                type="button"
                data-testid={`chat-select-conv-${item.id}`}
                aria-current={active ? "true" : undefined}
                title={title}
                onClick={onSelect}
                className="flex w-full min-w-0 items-center rounded-sm py-1.5 pl-2.5 pr-8 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                <span className="flex w-full min-w-0 items-center gap-1.5">
                  {isLive ? (
                    <span
                      data-testid={`chat-live-indicator-${item.id}`}
                      className="inline-flex shrink-0 items-center text-accent"
                    >
                      <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                      <span className="sr-only">生成中</span>
                    </span>
                  ) : item.pinned ? (
                    <Pin className="h-3 w-3 shrink-0 text-ink-muted" aria-hidden="true" />
                  ) : null}
                  <span
                    className={cn(
                      "truncate text-control",
                      active ? "font-medium text-ink" : "text-ink-secondary group-hover:text-ink",
                    )}
                  >
                    {title}
                  </span>
                </span>
              </button>

              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label={`对话操作：${title}`}
                    data-testid={`chat-row-more-btn-${item.id}`}
                    className="absolute right-1 top-1 h-6 w-6 opacity-0 hover:bg-hover group-hover:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
                  >
                    <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" onCloseAutoFocus={preventFocusRestore}>
                  <DropdownMenuItem
                    data-testid={`chat-pin-btn-${item.id}`}
                    onSelect={onTogglePin}
                  >
                    {item.pinned ? (
                      <PinOff className="h-3.5 w-3.5" aria-hidden="true" />
                    ) : (
                      <Pin className="h-3.5 w-3.5" aria-hidden="true" />
                    )}
                    {item.pinned ? "取消置顶" : "置顶"}
                  </DropdownMenuItem>
                  <DropdownMenuSub>
                    <DropdownMenuSubTrigger
                      data-testid={`chat-move-folder-trigger-${item.id}`}
                    >
                      <FolderInput className="h-3.5 w-3.5" aria-hidden="true" />
                      移动到文件夹…
                    </DropdownMenuSubTrigger>
                    <DropdownMenuSubContent>
                      {item.folderId ? (
                        <>
                          <DropdownMenuItem
                            data-testid={`chat-move-folder-none-${item.id}`}
                            onSelect={() => onMoveToFolder("")}
                          >
                            <FolderOutput className="h-3.5 w-3.5" aria-hidden="true" />
                            移出文件夹
                          </DropdownMenuItem>
                          {folders.length > 0 ? <DropdownMenuSeparator /> : null}
                        </>
                      ) : null}
                      {folders.length === 0 ? (
                        <DropdownMenuItem disabled>暂无文件夹</DropdownMenuItem>
                      ) : (
                        folders.map((folder) => {
                          const isCurrent = item.folderId === folder.id;
                          return (
                            <DropdownMenuItem
                              key={folder.id}
                              disabled={isCurrent}
                              data-testid={`chat-move-folder-${item.id}-${folder.id}`}
                              onSelect={() => onMoveToFolder(folder.id)}
                            >
                              <Folder className="h-3.5 w-3.5" aria-hidden="true" />
                              <span className="truncate">{folder.name}</span>
                              {isCurrent ? (
                                <Check
                                  className="ml-auto h-3.5 w-3.5 text-accent-strong"
                                  aria-hidden="true"
                                />
                              ) : null}
                            </DropdownMenuItem>
                          );
                        })
                      )}
                    </DropdownMenuSubContent>
                  </DropdownMenuSub>
                  <DropdownMenuItem
                    data-testid={`chat-new-folder-btn-${item.id}`}
                    onSelect={onCreateFolder}
                  >
                    <FolderPlus className="h-3.5 w-3.5" aria-hidden="true" />
                    新建文件夹
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem
                    disabled={isLive}
                    data-testid={`chat-rename-btn-${item.id}`}
                    onSelect={startRename}
                  >
                    <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                    {ACTION_COPY.rename}
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem
                    destructive
                    data-testid={`chat-delete-btn-${item.id}`}
                    onSelect={onDelete}
                  >
                    <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                    {ACTION_COPY.delete}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </>
          )}
        </div>
      </ContextMenuTrigger>
      <ContextMenuContent onCloseAutoFocus={preventFocusRestore}>
        <ContextMenuItem
          data-testid={`chat-ctx-pin-${item.id}`}
          onSelect={onTogglePin}
        >
          {item.pinned ? (
            <PinOff className="h-3.5 w-3.5" aria-hidden="true" />
          ) : (
            <Pin className="h-3.5 w-3.5" aria-hidden="true" />
          )}
          {item.pinned ? "取消置顶" : "置顶"}
        </ContextMenuItem>
        <ContextMenuSub>
          <ContextMenuSubTrigger data-testid={`chat-ctx-move-folder-trigger-${item.id}`}>
            <FolderInput className="h-3.5 w-3.5" aria-hidden="true" />
            移动到文件夹…
          </ContextMenuSubTrigger>
          <ContextMenuSubContent>
            {item.folderId ? (
              <>
                <ContextMenuItem
                  data-testid={`chat-ctx-move-folder-none-${item.id}`}
                  onSelect={() => onMoveToFolder("")}
                >
                  <FolderOutput className="h-3.5 w-3.5" aria-hidden="true" />
                  移出文件夹
                </ContextMenuItem>
                {folders.length > 0 ? <ContextMenuSeparator /> : null}
              </>
            ) : null}
            {folders.length === 0 ? (
              <ContextMenuItem disabled>暂无文件夹</ContextMenuItem>
            ) : (
              folders.map((folder) => {
                const isCurrent = item.folderId === folder.id;
                return (
                  <ContextMenuItem
                    key={folder.id}
                    disabled={isCurrent}
                    data-testid={`chat-ctx-move-folder-${item.id}-${folder.id}`}
                    onSelect={() => onMoveToFolder(folder.id)}
                  >
                    <Folder className="h-3.5 w-3.5" aria-hidden="true" />
                    <span className="truncate">{folder.name}</span>
                    {isCurrent ? (
                      <Check
                        className="ml-auto h-3.5 w-3.5 text-accent-strong"
                        aria-hidden="true"
                      />
                    ) : null}
                  </ContextMenuItem>
                );
              })
            )}
          </ContextMenuSubContent>
        </ContextMenuSub>
        <ContextMenuItem
          data-testid={`chat-ctx-new-folder-${item.id}`}
          onSelect={onCreateFolder}
        >
          <FolderPlus className="h-3.5 w-3.5" aria-hidden="true" />
          新建文件夹
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem
          disabled={isLive}
          data-testid={`chat-ctx-rename-${item.id}`}
          onSelect={startRename}
        >
          <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
          {ACTION_COPY.rename}
        </ContextMenuItem>
        <ContextMenuSeparator />
        <ContextMenuItem
          destructive
          data-testid={`chat-ctx-delete-${item.id}`}
          onSelect={onDelete}
        >
          <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
          {ACTION_COPY.delete}
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
}

function FolderGroupSection({
  folder,
  items,
  collapsed,
  isRenaming,
  onToggleCollapsed,
  onStartRename,
  onRenameDone,
  onRequestDelete,
  renderRow,
}: {
  folder: ChatFolder;
  items: readonly ChatSummary[];
  collapsed: boolean;
  isRenaming: boolean;
  onToggleCollapsed: () => void;
  onStartRename: () => void;
  onRenameDone: () => void;
  onRequestDelete: () => void;
  renderRow: (item: ChatSummary) => ReactNode;
}) {
  const keepFocusRef = useRef(false);
  const preventFocusRestore = (e: Event) => {
    if (keepFocusRef.current) {
      keepFocusRef.current = false;
      e.preventDefault();
    }
  };
  const startRename = () => {
    keepFocusRef.current = true;
    onStartRename();
  };

  return (
    <section
      aria-label={folder.name}
      data-testid={`chat-folder-section-${folder.id}`}
      data-folder-id={folder.id}
      className="pt-2"
    >
      {isRenaming ? (
        <FolderRenameInput folder={folder} onDone={onRenameDone} />
      ) : (
        <div className="group/folder relative flex items-center">
          <button
            type="button"
            aria-expanded={!collapsed}
            data-testid={`chat-folder-toggle-${folder.id}`}
            onClick={onToggleCollapsed}
            className="flex min-w-0 flex-1 items-center gap-1.5 rounded-sm py-1 pl-1.5 pr-8 text-left text-meta font-medium text-ink-secondary transition-colors duration-[var(--dur-fast)] hover:bg-hover/55 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
          >
            {collapsed ? (
              <ChevronRight className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
            ) : (
              <ChevronDown className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
            )}
            <Folder className="h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
            <span className="truncate">{folder.name}</span>
            <span
              data-testid={`chat-folder-count-${folder.id}`}
              className="ml-auto metric-num text-caption text-ink-muted"
            >
              {items.length}
            </span>
          </button>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                size="icon-sm"
                variant="ghost"
                aria-label={`文件夹操作：${folder.name}`}
                data-testid={`chat-folder-more-btn-${folder.id}`}
                className="absolute right-1 top-0.5 h-6 w-6 opacity-0 hover:bg-hover group-hover/folder:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
              >
                <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" onCloseAutoFocus={preventFocusRestore}>
              <DropdownMenuItem
                data-testid={`chat-folder-rename-btn-${folder.id}`}
                onSelect={startRename}
              >
                <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                重命名文件夹
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                destructive
                data-testid={`chat-folder-delete-btn-${folder.id}`}
                onSelect={onRequestDelete}
              >
                <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                删除文件夹
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      )}

      {!collapsed ? (
        items.length > 0 ? (
          <ul
            data-testid={`chat-folder-items-${folder.id}`}
            className="mt-0.5 space-y-px pl-2"
          >
            {items.map((item) => (
              <motion.li
                key={item.id}
                layout="position"
                initial={{ opacity: 0, y: -4 }}
                animate={{ opacity: 1, y: 0 }}
                transition={ROW_MOTION_TRANSITION}
              >
                {renderRow(item)}
              </motion.li>
            ))}
          </ul>
        ) : (
          <div className="px-4 py-1 text-caption text-ink-muted">文件夹为空</div>
        )
      ) : null}
    </section>
  );
}

export function ChatConversationSidebar({
  embedded = false,
  onSelectComplete,
}: {
  embedded?: boolean;
  onSelectComplete?: () => void;
}) {
  const summaries = useChatStore((s) => s.summaries);
  const folders = useChatStore((s) => s.folders);
  const isMutatingFolder = useChatStore((s) => s.isMutatingFolder);
  const searchQuery = useChatStore((s) => s.searchQuery);
  const matchedConversationIds = useChatStore((s) => s.matchedConversationIds);
  const activeConversationId = useChatStore((s) => s.activeConversationId);
  const liveConvKey = useChatStore((s) =>
    Object.keys(s.liveByConversationId).sort().join("\0"),
  );
  const liveConvIds = useMemo(
    () => new Set(liveConvKey ? liveConvKey.split("\0") : []),
    [liveConvKey],
  );

  const selectConversation = useChatStore((s) => s.selectConversation);
  const startNewConversationDraft = useChatStore((s) => s.startNewConversationDraft);
  const deleteConversation = useChatStore((s) => s.deleteConversation);
  const setPinned = useChatStore((s) => s.setPinned);
  const createFolder = useChatStore((s) => s.createFolder);
  const deleteFolder = useChatStore((s) => s.deleteFolder);
  const moveToFolder = useChatStore((s) => s.moveToFolder);
  const searchConversations = useChatStore((s) => s.searchConversations);

  const [searchOpen, setSearchOpen] = useState(false);
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renamingFolderId, setRenamingFolderId] = useState<string | null>(null);
  const [collapsedFolders, setCollapsedFolders] = useState<Record<string, boolean>>({});
  const [deleteTarget, setDeleteTarget] = useState<ChatSummary | null>(null);
  const [isDeleting, setIsDeleting] = useState(false);
  const [createFolderOpen, setCreateFolderOpen] = useState(false);
  const [newFolderName, setNewFolderName] = useState("");
  const [deleteFolderTarget, setDeleteFolderTarget] = useState<ChatFolder | null>(null);

  const searchVisible = searchOpen || searchQuery.length > 0;
  const isFiltering = matchedConversationIds !== null;

  const { pinnedItems, folderGroups, ungroupedGroups } = useMemo(() => {
    const visible =
      matchedConversationIds === null
        ? summaries
        : summaries.filter((s) => matchedConversationIds.includes(s.id));

    const pinned = visible.filter((s) => s.pinned);
    const unpinned = visible.filter((s) => !s.pinned);

    const folderIdSet = new Set(folders.map((f) => f.id));
    const groupedByFolder = folders
      .map((folder) => ({
        folder,
        items: unpinned.filter((s) => s.folderId === folder.id),
      }))
      .filter((entry) => !isFiltering || entry.items.length > 0);

    const ungrouped = unpinned.filter(
      (s) => !s.folderId || !folderIdSet.has(s.folderId),
    );

    return {
      pinnedItems: pinned,
      folderGroups: groupedByFolder,
      ungroupedGroups: groupConversationsByTime(ungrouped),
    };
  }, [folders, isFiltering, matchedConversationIds, summaries]);

  const hasAnyContent =
    pinnedItems.length > 0 || folderGroups.length > 0 || ungroupedGroups.length > 0;

  const closeSearch = () => {
    setSearchOpen(false);
    if (searchQuery) {
      void searchConversations("");
    }
  };

  const ensureChatWorkspaceActive = () => {
    const nav = useNavigationStore.getState();
    if (nav.activeWorkspace !== "chat") {
      nav.setWorkspace("chat");
    }
  };

  const handleNew = () => {
    ensureChatWorkspaceActive();
    startNewConversationDraft();
    onSelectComplete?.();
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) {
      return;
    }
    setIsDeleting(true);
    await deleteConversation(deleteTarget.id, deleteTarget.version);
    setIsDeleting(false);
    setDeleteTarget(null);
  };

  const handleOpenCreateFolder = () => {
    setNewFolderName("");
    setCreateFolderOpen(true);
  };

  const handleCreateFolderSubmit = async () => {
    const trimmed = newFolderName.trim();
    if (!trimmed) {
      return;
    }
    const created = await createFolder(trimmed);
    if (created) {
      setCreateFolderOpen(false);
      setNewFolderName("");
    }
  };

  const handleConfirmDeleteFolder = async () => {
    if (!deleteFolderTarget) {
      return;
    }
    const ok = await deleteFolder(deleteFolderTarget.id);
    if (ok) {
      setDeleteFolderTarget(null);
    }
  };

  const renderRow = (item: ChatSummary) => (
    <ConversationRow
      item={item}
      folders={folders}
      active={item.id === activeConversationId}
      isLive={liveConvIds.has(item.id)}
      isRenaming={renamingId === item.id}
      onSelect={() => {
        ensureChatWorkspaceActive();
        void selectConversation(item.id);
        onSelectComplete?.();
      }}
      onTogglePin={() => {
        void setPinned(item.id, item.version, !item.pinned);
      }}
      onMoveToFolder={(folderId) => {
        void moveToFolder(item.id, item.version, folderId);
      }}
      onCreateFolder={handleOpenCreateFolder}
      onRename={() => setRenamingId(item.id)}
      onRenameDone={() => setRenamingId(null)}
      onDelete={() => setDeleteTarget(item)}
    />
  );

  return (
    <div
      data-testid="chat-conversation-sidebar"
      className={cn(
        "flex h-full min-h-0 flex-col text-control",
        embedded ? "bg-transparent" : "bg-sidebar",
      )}
    >
      {embedded ? (
        <div className="flex shrink-0 items-center justify-between gap-1 px-3 pb-1 pt-1.5">
          <span className="select-none text-caption font-medium text-ink-muted">
            历史对话
          </span>
          <div className="flex items-center gap-0.5">
            <IconButton
              label="新建文件夹"
              size="icon-sm"
              tooltipSide="bottom"
              data-testid="chat-create-folder-btn"
              onClick={handleOpenCreateFolder}
              className="h-7 w-7 text-ink-muted hover:bg-hover/70 hover:text-ink"
              icon={<FolderPlus className="h-3.5 w-3.5" aria-hidden="true" />}
            />
            <IconButton
              label="搜索对话"
              size="icon-sm"
              tooltipSide="bottom"
              aria-pressed={searchVisible}
              data-testid="chat-search-toggle-btn"
              onClick={() => (searchVisible ? closeSearch() : setSearchOpen(true))}
              className={cn(
                "h-7 w-7 text-ink-muted hover:bg-hover/70 hover:text-ink",
                searchVisible && "bg-hover/85 text-ink",
              )}
              icon={<Search className="h-3.5 w-3.5" aria-hidden="true" />}
            />
          </div>
        </div>
      ) : (
        <div className="flex shrink-0 items-center gap-1 px-2.5 pb-1.5 pt-2.5">
          <button
            type="button"
            onClick={handleNew}
            data-testid="chat-create-conversation-btn"
            className="group/new flex h-8 min-w-0 flex-1 select-none items-center gap-2 rounded-sm px-2 text-control font-medium text-ink transition-colors duration-[var(--dur-fast)] hover:bg-hover/75 active:scale-[0.99] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
          >
            <span
              aria-hidden="true"
              className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-ink text-canvas shadow-raised"
            >
              <Plus className="h-3.5 w-3.5 stroke-[2.25]" />
            </span>
            <span className="truncate">新建对话</span>
            <Kbd aria-hidden="true" className="ml-auto opacity-75">
              {shortcutLabel("newConversation")}
            </Kbd>
          </button>
          <IconButton
            label="新建文件夹"
            size="icon-sm"
            data-testid="chat-create-folder-btn"
            onClick={handleOpenCreateFolder}
            className="text-ink-muted hover:bg-hover/70 hover:text-ink"
            icon={<FolderPlus className="h-4 w-4" aria-hidden="true" />}
          />
          <IconButton
            label="搜索对话"
            size="icon-sm"
            aria-pressed={searchVisible}
            data-testid="chat-search-toggle-btn"
            onClick={() => (searchVisible ? closeSearch() : setSearchOpen(true))}
            className={cn(
              "text-ink-muted hover:bg-hover/70 hover:text-ink",
              searchVisible && "bg-hover/85 text-ink",
            )}
            icon={<Search className="h-4 w-4" aria-hidden="true" />}
          />
        </div>
      )}

      {searchVisible ? (
        <div className="relative shrink-0 px-2.5 pb-1.5">
          <Search
            className="pointer-events-none absolute left-5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted"
            aria-hidden="true"
          />
          <Input
            type="search"
            autoFocus
            uiSize="md"
            value={searchQuery}
            onChange={(e) => void searchConversations(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                closeSearch();
              }
            }}
            aria-label="搜索对话"
            data-testid="chat-conversation-search"
            placeholder="搜索对话标题或正文…"
            className="pl-8 pr-8"
          />
          {searchQuery ? (
            <button
              type="button"
              aria-label="清空对话搜索"
              data-testid="chat-clear-search-btn"
              onClick={closeSearch}
              className="absolute right-4 top-1/2 -translate-y-1/2 rounded-xs p-0.5 text-ink-muted transition-colors duration-[var(--dur-fast)] hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          ) : null}
        </div>
      ) : null}

      <div data-testid="chat-summaries-list" className="min-h-0 flex-1 overflow-y-auto px-2.5 pb-2">
        {!hasAnyContent ? (
          <div
            data-testid="chat-summaries-empty"
            className="px-3 py-6 text-center text-meta text-ink-muted"
          >
            {matchedConversationIds !== null
              ? "未找到匹配的对话"
              : "还没有对话，点击「新建对话」开始"}
          </div>
        ) : (
          <>
            {pinnedItems.length > 0 ? (
              <section
                aria-label="已置顶"
                data-group="pinned"
                data-testid="chat-pinned-section"
              >
                <h3 className="px-2 pb-1 pt-2.5 text-caption font-medium text-ink-muted">
                  已置顶
                </h3>
                <ul className="space-y-px">
                  {pinnedItems.map((item) => (
                    <motion.li
                      key={item.id}
                      layout="position"
                      initial={{ opacity: 0, y: -4 }}
                      animate={{ opacity: 1, y: 0 }}
                      transition={ROW_MOTION_TRANSITION}
                    >
                      {renderRow(item)}
                    </motion.li>
                  ))}
                </ul>
              </section>
            ) : null}

            {folderGroups.length > 0 ? (
              <div data-testid="chat-folders-section">
                {folderGroups.map(({ folder, items }) => (
                  <FolderGroupSection
                    key={folder.id}
                    folder={folder}
                    items={items}
                    collapsed={Boolean(collapsedFolders[folder.id])}
                    isRenaming={renamingFolderId === folder.id}
                    onToggleCollapsed={() =>
                      setCollapsedFolders((prev) => ({
                        ...prev,
                        [folder.id]: !prev[folder.id],
                      }))
                    }
                    onStartRename={() => setRenamingFolderId(folder.id)}
                    onRenameDone={() => setRenamingFolderId(null)}
                    onRequestDelete={() => setDeleteFolderTarget(folder)}
                    renderRow={renderRow}
                  />
                ))}
              </div>
            ) : null}

            {ungroupedGroups.map((group) => (
              <section key={group.key} aria-label={group.label} data-group={group.key}>
                <h3 className="px-2 pb-1 pt-2.5 text-caption font-medium text-ink-muted">
                  {group.label}
                </h3>
                <ul className="space-y-px">
                  {group.items.map((item) => (
                    <motion.li
                      key={item.id}
                      layout="position"
                      initial={{ opacity: 0, y: -4 }}
                      animate={{ opacity: 1, y: 0 }}
                      transition={ROW_MOTION_TRANSITION}
                    >
                      {renderRow(item)}
                    </motion.li>
                  ))}
                </ul>
              </section>
            ))}
          </>
        )}
      </div>

      {/* Create folder dialog */}
      {createFolderOpen ? (
        <Dialog
          open={true}
          onOpenChange={(open) => {
            if (!open && !isMutatingFolder) {
              setCreateFolderOpen(false);
            }
          }}
        >
          <DialogContent
            data-testid="chat-create-folder-dialog"
            title="新建文件夹"
            description="输入文件夹名称以归类整理对话。"
          >
            <div className="space-y-4 text-control">
              <Input
                type="text"
                autoFocus
                uiSize="lg"
                aria-label="文件夹名称"
                data-testid="chat-create-folder-input"
                value={newFolderName}
                onChange={(e) => setNewFolderName(e.target.value)}
                onKeyDown={(e) => {
                  if (e.nativeEvent.isComposing || e.keyCode === 229) {
                    return;
                  }
                  if (e.key === "Enter") {
                    e.preventDefault();
                    void handleCreateFolderSubmit();
                  }
                }}
                placeholder="例如：架构设计、日常问答…"
              />
              <div className="flex items-center justify-end gap-2">
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={isMutatingFolder}
                  data-testid="chat-create-folder-cancel-btn"
                  onClick={() => setCreateFolderOpen(false)}
                >
                  取消
                </Button>
                <Button
                  size="sm"
                  variant="primary"
                  disabled={isMutatingFolder || !newFolderName.trim()}
                  data-testid="chat-create-folder-submit-btn"
                  onClick={() => void handleCreateFolderSubmit()}
                >
                  创建
                </Button>
              </div>
            </div>
          </DialogContent>
        </Dialog>
      ) : null}

      {/* Secondary confirmation: deleting a folder never deletes conversations inside it. */}
      {deleteFolderTarget ? (
        <Dialog
          open={true}
          onOpenChange={(open) => {
            if (!open && !isMutatingFolder) {
              setDeleteFolderTarget(null);
            }
          }}
        >
          <DialogContent
            data-testid="chat-folder-delete-dialog"
            title="删除文件夹"
            description="删除文件夹不会删除其中的对话，对话将移回未分组。"
          >
            <div className="space-y-4 text-control">
              <div className="rounded-sm border border-line bg-subtle px-3 py-2">
                <div className="font-medium text-ink">{deleteFolderTarget.name}</div>
                <div className="mt-0.5 text-meta text-ink-muted metric-num">
                  共 {summaries.filter((s) => s.folderId === deleteFolderTarget.id).length} 个对话
                </div>
              </div>

              <div className="flex items-center justify-end gap-2">
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={isMutatingFolder}
                  data-testid="chat-folder-delete-cancel-btn"
                  onClick={() => setDeleteFolderTarget(null)}
                >
                  取消
                </Button>
                <Button
                  size="sm"
                  variant="danger"
                  disabled={isMutatingFolder}
                  data-testid="chat-folder-delete-confirm-btn"
                  onClick={() => void handleConfirmDeleteFolder()}
                >
                  确认删除
                </Button>
              </div>
            </div>
          </DialogContent>
        </Dialog>
      ) : null}

      {/* Secondary confirmation: Core deletion is irreversible, so there is no undo. */}
      {deleteTarget ? (
        <Dialog
          open={true}
          onOpenChange={(open) => {
            if (!open && !isDeleting) {
              setDeleteTarget(null);
            }
          }}
        >
          <DialogContent
            data-testid="chat-delete-confirm-dialog"
            title="删除本地对话"
            description="删除后该对话的全部消息、尝试记录与无其他引用的本地图片将被移除，无法恢复。"
          >
            <div className="space-y-4 text-control">
              <div className="rounded-sm border border-line bg-subtle px-3 py-2">
                <div className="font-medium text-ink">
                  {sanitizeConversationTitle(deleteTarget.title) || "新对话"}
                </div>
                <div className="mt-0.5 text-meta text-ink-muted metric-num">
                  共 {deleteTarget.messageCount} 条消息
                </div>
              </div>

              <div className="flex items-center justify-end gap-2">
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={isDeleting}
                  data-testid="chat-delete-cancel-btn"
                  onClick={() => setDeleteTarget(null)}
                >
                  取消
                </Button>
                <Button
                  size="sm"
                  variant="danger"
                  disabled={isDeleting}
                  data-testid="chat-delete-confirm-btn"
                  onClick={() => void handleConfirmDelete()}
                >
                  确认删除
                </Button>
              </div>
            </div>
          </DialogContent>
        </Dialog>
      ) : null}
    </div>
  );
}
