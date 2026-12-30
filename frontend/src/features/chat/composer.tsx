import {
  ArrowUp,
  BookOpen,
  ChevronDown,
  Globe,
  Image as ImageIcon,
  ImagePlus,
  ListEnd,
  Maximize2,
  Pencil,
  Play,
  Send,
  Slash,
  Square,
  X,
} from "lucide-react";
import {
  type ClipboardEvent,
  type DragEvent,
  type KeyboardEvent,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type {
  Decision,
  ImageHandle,
  PickImagesResult,
  RejectedImage,
} from "@/bindings/system";
import { Button } from "@/components/ui/button";
import { CollapseGrid } from "@/components/ui/collapse-grid";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { IconButton } from "@/components/ui/icon-button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { type ChatEffort, getChatBridgeClient } from "@/lib/bridge-client";
import { cn } from "@/lib/utils";
import {
  applySkillCommandToDraft,
  chatDraftKey,
  clearChatDraft,
  getChatDraft,
  hydrateChatDraftFromHost,
  setChatDraft,
  subscribeChatDraft,
  useChatAttachmentsStore,
  useComposerFillStore,
  useComposerSkillCommandStore,
} from "@/stores/chat-draft-store";
import {
  CHAT_EFFORT_OPTIONS,
  MESSAGE_QUEUE_MAX,
  type QueuedMessage,
  resolveSkillSuggestions,
  useChatStore,
} from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { toast } from "@/stores/toast-store";
import {
  AttachmentChipList,
  formatRejectedImagesNotice,
  isAttachmentExpired,
  MAX_IMAGE_ATTACHMENTS,
  useAttachmentExpiryNow,
} from "./attachment-chip";
import { ComposerExpandDialog } from "./composer-expand-dialog";
import {
  type ComposerSkill,
  ComposerSkillMenu,
  skillOptionDomId,
} from "./composer-skill-menu";
import { ContextMeter } from "./context-meter";
import { MCPApprovalBar } from "./mcp-approval-bar";

export type ChatSkillSuggestion = ComposerSkill;

export interface WorkspaceSendResult {
  readonly decision: Decision | null;
  readonly targetDraftKey: string;
}

const MIN_ROWS = 1;
const HERO_MIN_ROWS = 2;
const MAX_ROWS = 10;
const FALLBACK_LINE_HEIGHT = 22;

const EFFORT_TIER_DESCRIPTIONS: Readonly<Record<ChatEffort, string>> = {
  automatic: "按问题复杂度自动调节",
  off: "直接输出回复，响应最快",
  low: "轻量快速推演",
  medium: "均衡速度与推理深度",
  high: "深入多步逻辑分析",
  xhigh: "复杂架构与疑难推演",
  max: "全力深度思考",
};

export function chatEffortShortLabel(effort: string): string {
  const option = CHAT_EFFORT_OPTIONS.find((o) => o.value === effort);
  return option ? (option.label.split(" (")[0] ?? option.label) : "自动";
}

function readLineHeight(el: HTMLElement): number {
  const value = Number.parseFloat(window.getComputedStyle(el).lineHeight);
  return Number.isFinite(value) && value > 0 ? value : FALLBACK_LINE_HEIGHT;
}

function isThenable(value: unknown): value is PromiseLike<unknown> {
  return (
    typeof value === "object" &&
    value !== null &&
    typeof (value as PromiseLike<unknown>).then === "function"
  );
}

function isWorkspaceSendResult(value: unknown): value is WorkspaceSendResult {
  return (
    typeof value === "object" &&
    value !== null &&
    "targetDraftKey" in value &&
    "decision" in value
  );
}

function clipboardHasImageOrFileItems(
  cd: DataTransfer | null | undefined,
): boolean {
  if (!cd) {
    return false;
  }
  const types = Array.from(cd.types ?? []);
  if (
    types.some((t) => t === "Files" || t.toLowerCase().startsWith("image/"))
  ) {
    return true;
  }
  const items = Array.from(cd.items ?? []);
  return items.some(
    (item) =>
      item.kind === "file" ||
      (typeof item.type === "string" &&
        item.type.toLowerCase().startsWith("image/")),
  );
}

export interface ChatComposerProps {
  /** A returned promise resolving to `null` / `false` / `{ decision: null, targetDraftKey }` restores the draft. */
  onSend: (text: string, attachments?: readonly ImageHandle[]) => unknown;
  /** Invoked when submitting while `isGenerating` is true; `null` explicitly disables enqueueing, return `false` to keep draft. */
  onEnqueue?: ((text: string, attachments: readonly ImageHandle[]) => boolean) | null;
  isGenerating?: boolean;
  onStop?: () => void;
  skills?: readonly ChatSkillSuggestion[];
  disabled?: boolean;
  /** `ArrowUp` in an empty composer: return `true` when an edit was started. */
  onEditLast?: () => boolean;
  /** `hero`: centered empty-state floating composer (`max-w-[44rem]`, 2 initial rows). */
  variant?: "default" | "hero";
}

const EMPTY_ATTACHMENTS: ImageHandle[] = [];
const EMPTY_QUEUE: QueuedMessage[] = [];

function QueuedMessagesBar({
  conversationId,
  items,
  paused,
  onEditItem,
  onSendNow,
}: {
  conversationId: string;
  items: readonly QueuedMessage[];
  paused: boolean;
  onEditItem: (item: QueuedMessage) => void;
  onSendNow: (item: QueuedMessage) => void;
}) {
  if (items.length === 0) {
    return null;
  }

  return (
    <div
      data-testid={paused ? "chat-queue-paused-banner" : "chat-queue-strip"}
      className={cn(
        "mb-2 rounded-md border px-3 py-2 text-meta shadow-raised",
        paused
          ? "border-warn-line bg-warn-bg text-warn-ink"
          : "border-line bg-surface text-ink-secondary",
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-medium metric-num">
          {paused
            ? `已暂停 ${items.length} 条待发送`
            : `待发送队列（${items.length}/${MESSAGE_QUEUE_MAX}）`}
        </span>
        <div className="flex items-center gap-1">
          {paused ? (
            <Button
              size="xs"
              variant="ghost"
              data-testid="chat-queue-resume-btn"
              onClick={() =>
                void useChatStore.getState().resumeMessageQueue(conversationId)
              }
              className="h-6 px-2 text-caption"
            >
              <Play className="h-3 w-3" aria-hidden="true" />
              继续发送
            </Button>
          ) : null}
          <Button
            size="xs"
            variant="ghost"
            data-testid="chat-queue-clear-btn"
            onClick={() =>
              useChatStore.getState().clearMessageQueue(conversationId)
            }
            className="h-6 px-2 text-caption"
          >
            清空
          </Button>
        </div>
      </div>

      <ul className="mt-1.5 space-y-1">
        {items.map((item) => (
          <li
            key={item.id}
            data-testid={`chat-queue-item-${item.id}`}
            className="flex items-center justify-between gap-2 rounded-sm bg-subtle px-2.5 py-1 text-caption text-ink"
          >
            <div className="flex min-w-0 flex-1 items-center gap-1.5">
              <span className="truncate">
                {item.text || `图片消息（${item.attachments.length} 张）`}
              </span>
              {item.text && item.attachments.length > 0 ? (
                <span className="inline-flex shrink-0 items-center gap-0.5 text-ink-muted metric-num">
                  <ImageIcon className="h-3 w-3" aria-hidden="true" />
                  {item.attachments.length}
                </span>
              ) : null}
            </div>
            <div className="flex shrink-0 items-center gap-1">
              <Button
                size="xs"
                variant="ghost"
                aria-label="编辑待发送消息"
                data-testid={`chat-queue-edit-${item.id}`}
                onClick={() => onEditItem(item)}
                className="h-5 px-1.5 text-caption"
              >
                <Pencil className="h-3 w-3" aria-hidden="true" />
                编辑
              </Button>
              <Button
                size="xs"
                variant="ghost"
                aria-label="立即发送"
                data-testid={`chat-queue-send-now-${item.id}`}
                onClick={() => onSendNow(item)}
                className="h-5 px-1.5 text-caption text-accent-strong hover:bg-subtle"
              >
                <Send className="h-3 w-3" aria-hidden="true" />
                立即发送
              </Button>
              <IconButton
                label="移除待发送消息"
                size="icon-sm"
                variant="ghost"
                data-testid={`chat-queue-remove-${item.id}`}
                onClick={() =>
                  useChatStore
                    .getState()
                    .removeQueuedMessage(conversationId, item.id)
                }
                icon={<X className="h-3 w-3" aria-hidden="true" />}
                className="h-5 w-5 shrink-0 rounded-full"
              />
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}

function WebSearchToggle() {
  const chatHostAvailable = useChatStore((s) => s.chatHostAvailable);
  const activeSummary = useChatStore((s) => s.activeSummary);
  const pendingNewWebSearch = useChatStore((s) => s.pendingNewWebSearch);
  const webSearchMode = useChatStore((s) => s.webSearchMode);
  const isUpdating = useChatStore((s) => s.isUpdatingSettings);

  const enabled = activeSummary ? activeSummary.webSearch : pendingNewWebSearch;
  const modeLabel = webSearchMode === "agent" ? "智能模式" : "快速模式";
  const ariaLabel = enabled ? `联网搜索已开启（${modeLabel}）` : "开启联网搜索";
  const tooltipLabel = enabled
    ? `联网搜索已开启（${modeLabel}）`
    : `开启联网搜索（${modeLabel}）`;

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          size="xs"
          variant="ghost"
          aria-pressed={enabled}
          aria-label={ariaLabel}
          title={tooltipLabel}
          data-testid="chat-composer-websearch-toggle"
          data-websearch-mode={webSearchMode}
          disabled={!chatHostAvailable || isUpdating}
          onClick={() => {
            const store = useChatStore.getState();
            if (!store.activeSummary) {
              store.setPendingNewWebSearch(!enabled);
              return;
            }
            void store.setWebSearch(!enabled);
          }}
          className={cn(
            "h-7 rounded-full px-2.5",
            enabled && "bg-active-bg text-active-ink hover:bg-active-bg",
          )}
        >
          <Globe className="h-3.5 w-3.5" aria-hidden="true" />
          联网
        </Button>
      </TooltipTrigger>
      <TooltipContent side="top">{tooltipLabel}</TooltipContent>
    </Tooltip>
  );
}

export interface EffortSelectorProps {
  readonly value: ChatEffort | string;
  readonly onValueChange: (effort: ChatEffort) => void;
  readonly disabled?: boolean;
  readonly triggerTestId?: string;
  readonly optionTestIdPrefix?: string;
  readonly side?: "top" | "bottom" | "left" | "right";
  readonly align?: "start" | "center" | "end";
  readonly ariaLabel?: string;
  readonly className?: string;
}

export function EffortSelector({
  value,
  onValueChange,
  disabled = false,
  triggerTestId = "chat-effort-picker-trigger",
  optionTestIdPrefix = "chat-effort-option",
  side = "top",
  align = "end",
  ariaLabel,
  className,
}: EffortSelectorProps) {
  const normalizedEffort = (value || "automatic") as ChatEffort;
  const shortLabel = chatEffortShortLabel(normalizedEffort);

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          size="xs"
          variant="ghost"
          disabled={disabled}
          aria-label={ariaLabel ?? `思考档位：${shortLabel}`}
          data-testid={triggerTestId}
          className={cn("h-7 rounded-full px-2.5", className)}
        >
          思考：{shortLabel}
          <ChevronDown className="h-3 w-3" aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align={align} side={side} className="w-56">
        <DropdownMenuLabel>思考档位</DropdownMenuLabel>
        <DropdownMenuRadioGroup
          value={normalizedEffort}
          onValueChange={(next) => onValueChange(next as ChatEffort)}
        >
          {CHAT_EFFORT_OPTIONS.map((opt) => (
            <DropdownMenuRadioItem
              key={opt.value}
              value={opt.value}
              data-testid={`${optionTestIdPrefix}-${opt.value}`}
              className="items-start py-1.5"
            >
              <div className="flex min-w-0 flex-col gap-0.5">
                <span className="text-control font-medium text-ink">
                  {chatEffortShortLabel(opt.value)}
                </span>
                <span className="text-caption text-ink-muted">
                  {EFFORT_TIER_DESCRIPTIONS[opt.value]}
                </span>
              </div>
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function EffortPicker() {
  const inferenceState = useChatStore((s) => s.inferenceState);
  const isSelectingModel = useChatStore((s) => s.isSelectingModel);
  const effort = (inferenceState.effort || "automatic") as ChatEffort;
  const disabled =
    !inferenceState.bound || !inferenceState.modelId || isSelectingModel;

  return (
    <EffortSelector
      value={effort}
      disabled={disabled}
      onValueChange={(next) => {
        const { inferenceState: inf, selectModel } = useChatStore.getState();
        if (inf.modelId) {
          void selectModel(inf.modelId, next);
        }
      }}
    />
  );
}

export function ChatComposer({
  onSend,
  onEnqueue,
  isGenerating = false,
  onStop,
  skills,
  disabled = false,
  onEditLast,
  variant = "default",
}: ChatComposerProps) {
  const minRows = variant === "hero" ? HERO_MIN_ROWS : MIN_ROWS;
  const storeLibrary = useChatStore((s) => s.library);
  const chatHostAvailable = useChatStore((s) => s.chatHostAvailable);
  const activeConversationId = useChatStore((s) => s.activeConversationId);
  const isArenaActive = useChatStore(
    (s) => s.arenaModeEnabled || Boolean(s.activeArenaSession),
  );
  const queuedItems = useChatStore((s) =>
    s.activeConversationId
      ? (s.messageQueueByConv[s.activeConversationId] ?? EMPTY_QUEUE)
      : EMPTY_QUEUE,
  );
  const isQueuePaused = useChatStore((s) =>
    s.activeConversationId
      ? Boolean(s.pausedQueueByConv[s.activeConversationId])
      : false,
  );
  const effectiveSkills = useMemo(
    () => skills ?? resolveSkillSuggestions(storeLibrary),
    [skills, storeLibrary],
  );

  const draftKey = chatDraftKey(activeConversationId);
  const pendingAttachments = useChatAttachmentsStore(
    (s) => s.byKey[draftKey] ?? EMPTY_ATTACHMENTS,
  );
  const expiryNowMs = useAttachmentExpiryNow(pendingAttachments);
  const hasExpiredAttachments = useMemo(
    () => pendingAttachments.some((h) => isAttachmentExpired(h, expiryNowMs)),
    [pendingAttachments, expiryNowMs],
  );
  const [isPickingImages, setIsPickingImages] = useState(false);
  const [isDragOver, setIsDragOver] = useState(false);
  const dragDepthRef = useRef(0);

  const [draftState, setDraftState] = useState(() => ({
    key: draftKey,
    text: getChatDraft(draftKey),
  }));
  let draft = draftState.text;
  if (draftState.key !== draftKey) {
    draft = getChatDraft(draftKey);
    setDraftState({ key: draftKey, text: draft });
  }
  const setDraft = useCallback(
    (text: string) => {
      setChatDraft(draftKey, text);
      setDraftState({ key: draftKey, text });
    },
    [draftKey],
  );

  const [imeComposing, setImeComposing] = useState(false);
  const composingRef = useRef(false);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const focusComposerOnMenuCloseRef = useRef(false);
  const [rows, setRows] = useState(minRows);
  const [expandOpen, setExpandOpen] = useState(false);

  // Hydrate plain-text draft from host memory across window close/reopen without remounting textarea.
  useEffect(() => {
    const unsubscribe = subscribeChatDraft(draftKey, (nextText) => {
      if (composingRef.current) {
        return;
      }
      setDraftState((prev) =>
        prev.key === draftKey && prev.text === nextText
          ? prev
          : { key: draftKey, text: nextText },
      );
    });
    if (chatHostAvailable) {
      void hydrateChatDraftFromHost(draftKey);
    }
    return unsubscribe;
  }, [chatHostAvailable, draftKey]);

  const ingestHostAttachmentResult = useCallback(
    (result: PickImagesResult, targetDraftKey?: string) => {
      const evicted = result.evictedHandleIds ?? [];
      if (evicted.length > 0) {
        useChatAttachmentsStore.getState().evictHandles(evicted);
      }
      const accepted = result.accepted ?? [];
      const rejected: RejectedImage[] = [...(result.rejected ?? [])];
      if (accepted.length > 0) {
        const resolvedKey =
          targetDraftKey ??
          chatDraftKey(useChatStore.getState().activeConversationId);
        const overflow = useChatAttachmentsStore
          .getState()
          .addForKey(resolvedKey, accepted, MAX_IMAGE_ATTACHMENTS);
        for (let i = 0; i < overflow.length; i += 1) {
          rejected.push({ name: "", reason: "tooMany" });
        }
      }
      const notice = formatRejectedImagesNotice(rejected);
      if (notice) {
        toast.error(notice);
      }
      return accepted.length > 0 || rejected.length > 0;
    },
    [],
  );

  // Subscribe to Go host w.OnFileDrop (`DisablePageFileDrop: true`) zero-path drop stream.
  useEffect(() => {
    if (!chatHostAvailable) {
      return;
    }
    const port = getChatBridgeClient();
    if (!port.isAvailable()) {
      return;
    }
    let cancelled = false;
    const convId = useChatStore.getState().activeConversationId ?? "";
    const targetDraftKey = chatDraftKey(convId || null);
    if (typeof port.drainDroppedAttachments === "function") {
      void port
        .drainDroppedAttachments(convId)
        .then((res) => {
          if (!cancelled && res) {
            ingestHostAttachmentResult(res, targetDraftKey);
          }
        })
        .catch(() => {});
    }
    const stopWatch =
      typeof port.watchDroppedAttachments === "function"
        ? port.watchDroppedAttachments((res) => {
            if (!cancelled && res) {
              setIsDragOver(false);
              dragDepthRef.current = 0;
              ingestHostAttachmentResult(res);
            }
          })
        : undefined;
    return () => {
      cancelled = true;
      stopWatch?.();
    };
  }, [chatHostAvailable, ingestHostAttachmentResult]);

  const menuId = useId();
  const [activeSkillIndex, setActiveSkillIndex] = useState(0);
  const [dismissedDraft, setDismissedDraft] = useState<string | null>(null);

  const matchingSkills = useMemo(() => {
    if (!draft.startsWith("/") || draft.includes(" ")) {
      return [];
    }
    const prefix = draft.slice(1).toLowerCase();
    return effectiveSkills.filter((skill) =>
      skill.command.toLowerCase().startsWith(prefix),
    );
  }, [draft, effectiveSkills]);
  const skillMenuOpen = matchingSkills.length > 0 && dismissedDraft !== draft;
  const activeIndex = Math.min(
    activeSkillIndex,
    Math.max(0, matchingSkills.length - 1),
  );
  const activeSkill = skillMenuOpen ? matchingSkills[activeIndex] : undefined;

  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el) {
      return;
    }
    const lineHeight = readLineHeight(el);
    el.style.height = "auto";
    const contentHeight = el.scrollHeight;
    const nextRows = Math.min(
      MAX_ROWS,
      Math.max(minRows, Math.ceil(contentHeight / lineHeight) || minRows),
    );
    el.style.height = `${nextRows * lineHeight}px`;
    el.style.overflowY =
      contentHeight > MAX_ROWS * lineHeight ? "auto" : "hidden";
    setRows(nextRows);
  }, [draft, minRows]);

  const focusTextarea = () => {
    textareaRef.current?.focus();
  };

  // LNK-06: Apply `/command ` prefix without wiping user's existing draft text.
  const skillCommandTick = useComposerSkillCommandStore((s) => s.tick);
  const seenSkillCommandTickRef = useRef(skillCommandTick);
  useEffect(() => {
    if (skillCommandTick === seenSkillCommandTickRef.current) {
      return;
    }
    seenSkillCommandTickRef.current = skillCommandTick;
    const { command } = useComposerSkillCommandStore.getState();
    const nextText = applySkillCommandToDraft(command, getChatDraft(draftKey));
    setDraft(nextText);
    setDismissedDraft(null);
    setActiveSkillIndex(0);
    textareaRef.current?.focus();
  }, [draftKey, setDraft, skillCommandTick]);

  const fillTick = useComposerFillStore((s) => s.tick);
  const seenFillTickRef = useRef(fillTick);
  useEffect(() => {
    if (fillTick === seenFillTickRef.current) {
      return;
    }
    seenFillTickRef.current = fillTick;
    setDraft(useComposerFillStore.getState().text);
    setActiveSkillIndex(0);
    textareaRef.current?.focus();
  }, [fillTick, setDraft]);

  const pickSkill = (skill: ComposerSkill) => {
    setDraft(`/${skill.command} `);
    setActiveSkillIndex(0);
    focusTextarea();
  };

  const canSend =
    !disabled &&
    !hasExpiredAttachments &&
    (draft.trim().length > 0 || pendingAttachments.length > 0);

  const canAddMoreImages =
    chatHostAvailable &&
    !isPickingImages &&
    pendingAttachments.length < MAX_IMAGE_ATTACHMENTS;

  const handlePickImages = useCallback(async () => {
    const port = getChatBridgeClient();
    if (!port.isAvailable()) {
      toast.info("未连接桌面宿主运行时，无法添加图片附件");
      return;
    }
    const activeConvId = useChatStore.getState().activeConversationId;
    const targetDraftKey = chatDraftKey(activeConvId);
    const existingCount =
      useChatAttachmentsStore.getState().byKey[targetDraftKey]?.length ?? 0;
    if (existingCount >= MAX_IMAGE_ATTACHMENTS) {
      toast.info("最多添加 4 张图片");
      return;
    }
    const convId = activeConvId ?? "";
    setIsPickingImages(true);
    try {
      const result = await port.pickImages(convId);
      ingestHostAttachmentResult(result, targetDraftKey);
    } catch {
      toast.error("打开图片选择器失败");
    } finally {
      setIsPickingImages(false);
    }
  }, [ingestHostAttachmentResult]);

  // Zero-path Ctrl+V clipboard image/file capture: passes ONLY conversationId (0 paths, 0 bytes).
  const handlePaste = useCallback(
    (e: ClipboardEvent<HTMLTextAreaElement>) => {
      if (!clipboardHasImageOrFileItems(e.clipboardData)) {
        return;
      }
      const port = getChatBridgeClient();
      if (
        !chatHostAvailable ||
        !port.isAvailable() ||
        typeof port.captureClipboardAttachment !== "function"
      ) {
        return;
      }
      const activeConvId = useChatStore.getState().activeConversationId;
      const targetDraftKey = chatDraftKey(activeConvId);
      const existingCount =
        useChatAttachmentsStore.getState().byKey[targetDraftKey]?.length ?? 0;
      if (existingCount >= MAX_IMAGE_ATTACHMENTS) {
        e.preventDefault();
        toast.info("最多添加 4 张图片");
        return;
      }
      e.preventDefault();
      const convId = activeConvId ?? "";
      setIsPickingImages(true);
      void port
        .captureClipboardAttachment(convId)
        .then((result) => {
          ingestHostAttachmentResult(result, targetDraftKey);
        })
        .catch(() => {
          toast.error("读取剪贴板图片失败");
        })
        .finally(() => {
          setIsPickingImages(false);
        });
    },
    [chatHostAvailable, ingestHostAttachmentResult],
  );

  const handleRemoveAttachment = useCallback(
    (targetId: string) => {
      useChatAttachmentsStore.getState().removeForKey(draftKey, targetId);
      const port = getChatBridgeClient();
      if (port.isAvailable() && typeof port.releaseAttachments === "function") {
        void port.releaseAttachments([targetId]).catch(() => {});
      }
    },
    [draftKey],
  );

  const handleDragEnter = useCallback((e: DragEvent<HTMLDivElement>) => {
    const types = e.dataTransfer?.types ? Array.from(e.dataTransfer.types) : [];
    if (!types.includes("Files")) {
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current += 1;
    setIsDragOver(true);
  }, []);

  const handleDragOver = useCallback((e: DragEvent<HTMLDivElement>) => {
    const types = e.dataTransfer?.types ? Array.from(e.dataTransfer.types) : [];
    if (!types.includes("Files")) {
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    setIsDragOver(true);
  }, []);

  const handleDragLeave = useCallback((e: DragEvent<HTMLDivElement>) => {
    const types = e.dataTransfer?.types ? Array.from(e.dataTransfer.types) : [];
    if (!types.includes("Files")) {
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) {
      setIsDragOver(false);
    }
  }, []);

  // ADR-011 v2: Never read dropped file bytes/paths in JS; drain Go host queue if staged,
  // otherwise surface native host picker guidance.
  const handleDrop = useCallback(
    (e: DragEvent<HTMLDivElement>) => {
      const types = e.dataTransfer?.types ? Array.from(e.dataTransfer.types) : [];
      if (!types.includes("Files")) {
        return;
      }
      e.preventDefault();
      e.stopPropagation();
      dragDepthRef.current = 0;
      setIsDragOver(false);
      const port = getChatBridgeClient();
      const activeConvId = useChatStore.getState().activeConversationId;
      const targetDraftKey = chatDraftKey(activeConvId);
      const convId = activeConvId ?? "";
      if (
        port.isAvailable() &&
        typeof port.drainDroppedAttachments === "function"
      ) {
        void port
          .drainDroppedAttachments(convId)
          .then((res) => {
            const handled = res
              ? ingestHostAttachmentResult(res, targetDraftKey)
              : false;
            if (!handled) {
              toast.info("为保护本地文件安全，请用附件按钮添加图片", {
                action: {
                  label: "选择图片",
                  onClick: () => {
                    void handlePickImages();
                  },
                },
              });
            }
          })
          .catch(() => {});
        return;
      }
      toast.info("为保护本地文件安全，请用附件按钮添加图片", {
        action: {
          label: "选择图片",
          onClick: () => {
            void handlePickImages();
          },
        },
      });
    },
    [handlePickImages, ingestHostAttachmentResult],
  );

  const restoreDraftAndAttachments = useCallback(
    (
      restoreKey: string,
      textToRestore: string,
      attachmentsToRestore: readonly ImageHandle[],
    ) => {
      if (textToRestore) {
        const existing = getChatDraft(restoreKey);
        const mergedText = existing
          ? `${textToRestore}\n${existing}`
          : textToRestore;
        setChatDraft(restoreKey, mergedText);
        setDraftState((s) =>
          s.key === restoreKey ? { key: restoreKey, text: mergedText } : s,
        );
      }
      if (attachmentsToRestore.length > 0) {
        const store = useChatAttachmentsStore.getState();
        const existingAtts = store.byKey[restoreKey] ?? EMPTY_ATTACHMENTS;
        if (existingAtts.length === 0) {
          store.setForKey(restoreKey, [...attachmentsToRestore]);
        } else {
          store.addForKey(
            restoreKey,
            attachmentsToRestore,
            MAX_IMAGE_ATTACHMENTS,
          );
        }
      }
    },
    [],
  );

  const handleEditQueuedItem = useCallback(
    (item: QueuedMessage) => {
      if (!activeConversationId) {
        return;
      }
      useChatStore
        .getState()
        .removeQueuedMessage(activeConversationId, item.id, {
          keepAttachmentLease: true,
        });
      const targetKey = chatDraftKey(activeConversationId);
      const existing = getChatDraft(targetKey);
      const nextText = item.text
        ? existing
          ? `${item.text}\n${existing}`
          : item.text
        : existing;
      setChatDraft(targetKey, nextText);
      setDraftState({ key: targetKey, text: nextText });
      if (item.attachments.length > 0) {
        useChatAttachmentsStore
          .getState()
          .addForKey(targetKey, item.attachments, MAX_IMAGE_ATTACHMENTS);
      }
      textareaRef.current?.focus();
    },
    [activeConversationId],
  );

  const handleSendQueuedNow = useCallback(
    async (item: QueuedMessage) => {
      if (!activeConversationId) {
        return;
      }
      if (
        !item.pinnedInQueue &&
        item.attachments.some((h) => isAttachmentExpired(h))
      ) {
        toast.error("待发送消息中的图片附件已过期，请移除后重新添加");
        return;
      }
      const store = useChatStore.getState();
      store.removeQueuedMessage(activeConversationId, item.id, {
        keepAttachmentLease: true,
      });
      if (isGenerating) {
        await store.stopActiveGeneration(activeConversationId);
        await useChatStore.getState().resyncChatWorkspace();
      }
      const attachmentIds =
        item.attachments.length > 0
          ? item.attachments.map((h) => h.handleId)
          : undefined;
      const decision = await useChatStore
        .getState()
        .sendMessage(item.text, attachmentIds);
      if (!decision) {
        restoreDraftAndAttachments(
          chatDraftKey(activeConversationId),
          item.text,
          item.attachments,
        );
      }
    },
    [activeConversationId, isGenerating, restoreDraftAndAttachments],
  );

  const triggerSend = useCallback(() => {
    if (disabled) {
      return;
    }
    const domText = composingRef.current
      ? (textareaRef.current?.value ?? draft)
      : draft;
    const trimmed = domText.trim();
    const currentAttachments = [...pendingAttachments];
    if (!trimmed && currentAttachments.length === 0) {
      return;
    }
    if (currentAttachments.some((h) => isAttachmentExpired(h))) {
      toast.error("附件已过期，请重新添加");
      return;
    }

    const sentKey = draftKey;
    if (isGenerating) {
      if (onEnqueue === null) {
        return;
      }
      const enqueueFn =
        onEnqueue ??
        (activeConversationId
          ? (t: string, atts: readonly ImageHandle[]) =>
              useChatStore
                .getState()
                .enqueueMessage(activeConversationId, t, atts)
          : null);
      if (enqueueFn) {
        const queuedOk = enqueueFn(trimmed, currentAttachments);
        if (queuedOk) {
          clearChatDraft(sentKey);
          setDraftState({ key: sentKey, text: "" });
          useChatAttachmentsStore.getState().clearForKey(sentKey);
          setExpandOpen(false);
        }
        return;
      }
    }

    const result =
      currentAttachments.length > 0
        ? onSend(trimmed, currentAttachments)
        : onSend(trimmed);
    clearChatDraft(sentKey);
    setDraftState({ key: sentKey, text: "" });
    useChatAttachmentsStore.getState().clearForKey(sentKey);
    setExpandOpen(false);
    if (isThenable(result)) {
      void Promise.resolve(result).then(
        (value) => {
          const failed =
            value === null ||
            value === false ||
            (isWorkspaceSendResult(value) && value.decision === null);
          if (failed) {
            const restoreKey =
              isWorkspaceSendResult(value) && value.targetDraftKey
                ? value.targetDraftKey
                : chatDraftKey(
                    useChatStore.getState().activeConversationId || sentKey,
                  );
            restoreDraftAndAttachments(restoreKey, domText, currentAttachments);
          }
        },
        () => {
          const restoreKey = chatDraftKey(
            useChatStore.getState().activeConversationId || sentKey,
          );
          restoreDraftAndAttachments(restoreKey, domText, currentAttachments);
        },
      );
    }
  }, [
    activeConversationId,
    disabled,
    draft,
    draftKey,
    isGenerating,
    onEnqueue,
    onSend,
    pendingAttachments,
    restoreDraftAndAttachments,
  ]);

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    const nativeEvent = e.nativeEvent as globalThis.KeyboardEvent;
    const composingNow =
      nativeEvent.isComposing ||
      e.keyCode === 229 ||
      nativeEvent.keyCode === 229 ||
      composingRef.current ||
      imeComposing;

    if (skillMenuOpen && !composingNow) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        const delta = e.key === "ArrowDown" ? 1 : -1;
        setActiveSkillIndex(
          (activeIndex + delta + matchingSkills.length) % matchingSkills.length,
        );
        return;
      }
      if ((e.key === "Enter" && !e.shiftKey) || e.key === "Tab") {
        e.preventDefault();
        if (activeSkill) {
          pickSkill(activeSkill);
        }
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        setDismissedDraft(draft);
        return;
      }
    }

    if (e.key === "ArrowUp" && !composingNow && draft === "" && onEditLast) {
      if (onEditLast()) {
        e.preventDefault();
      }
      return;
    }

    if (e.key !== "Enter" || e.shiftKey) {
      return;
    }
    // Critical CJK / Windows WebView2 / IME guard (U09):
    // Only allow Enter submission when `!e.nativeEvent.isComposing && e.keyCode !== 229 && !composingRef.current`.
    if (
      nativeEvent.isComposing ||
      e.keyCode === 229 ||
      nativeEvent.keyCode === 229 ||
      composingRef.current ||
      imeComposing
    ) {
      return;
    }
    e.preventDefault();
    triggerSend();
  };

  const hasQueuedBar = Boolean(activeConversationId && queuedItems.length > 0);

  return (
    <div
      data-testid="chat-composer"
      data-ime-composing={imeComposing ? "true" : "false"}
      data-drag-over={isDragOver ? "true" : "false"}
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      className="shrink-0 pb-3 pt-1"
    >
      <div
        className={cn(
          "relative mx-auto w-full",
          variant === "hero" ? "max-w-[44rem] px-4" : "max-w-[720px] px-6",
        )}
      >
        <MCPApprovalBar conversationId={activeConversationId} />

        <CollapseGrid
          open={hasQueuedBar}
          data-testid="chat-queue-collapse-grid"
          className="[transition:grid-template-rows_160ms_var(--ease-snappy),opacity_var(--dur-fast)_var(--ease-snappy)]"
        >
          {activeConversationId ? (
            <QueuedMessagesBar
              conversationId={activeConversationId}
              items={queuedItems}
              paused={isQueuePaused}
              onEditItem={handleEditQueuedItem}
              onSendNow={(item) => void handleSendQueuedNow(item)}
            />
          ) : null}
        </CollapseGrid>

        {skillMenuOpen ? (
          <ComposerSkillMenu
            id={menuId}
            skills={matchingSkills}
            activeIndex={activeIndex}
            onActiveIndexChange={setActiveSkillIndex}
            onPick={pickSkill}
          />
        ) : null}

        <div
          className={cn(
            "surface-floating relative rounded-xl border border-line px-3.5 pb-2.5 pt-3 transition-[border-color,box-shadow,background-color] duration-[var(--dur-fast)] focus-within:border-accent/55 focus-within:shadow-focus",
            isDragOver && "border-dashed border-drop-target bg-active-bg",
          )}
        >
          {isDragOver ? (
            <div
              data-testid="chat-composer-drop-hint"
              className="pointer-events-none mb-2 flex items-center justify-center gap-1.5 rounded-sm border border-dashed border-drop-target bg-active-bg px-3 py-1.5 text-caption font-medium text-active-ink"
            >
              <ImagePlus className="h-3.5 w-3.5" aria-hidden="true" />
              <span>松开以添加图片（最多 4 张）</span>
            </div>
          ) : null}

          <AttachmentChipList
            handles={pendingAttachments}
            nowMs={expiryNowMs}
            onRemove={handleRemoveAttachment}
          />

          {rows > Math.max(2, minRows) ? (
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="展开编辑"
              title="展开编辑"
              data-testid="chat-composer-expand-btn"
              onClick={() => setExpandOpen(true)}
              className="absolute right-2.5 top-2.5 h-6 w-6 rounded-full"
            >
              <Maximize2 className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          ) : null}

          <textarea
            ref={textareaRef}
            data-chat-composer=""
            data-rows={rows}
            aria-label="对话消息输入框"
            aria-controls={skillMenuOpen ? menuId : undefined}
            aria-expanded={skillMenuOpen}
            aria-autocomplete="list"
            aria-activedescendant={
              activeSkill
                ? skillOptionDomId(menuId, activeSkill.command)
                : undefined
            }
            value={draft}
            disabled={disabled}
            onPaste={handlePaste}
            onChange={(e) => {
              setDraft(e.target.value);
              setActiveSkillIndex(0);
            }}
            onCompositionStart={() => {
              composingRef.current = true;
              setImeComposing(true);
            }}
            onCompositionEnd={(e) => {
              composingRef.current = false;
              setImeComposing(false);
              if (e.currentTarget.value !== draft) {
                setDraft(e.currentTarget.value);
              }
            }}
            onKeyDown={handleKeyDown}
            rows={minRows}
            placeholder="输入消息，按 / 使用技能"
            className="block w-full resize-none bg-transparent pr-7 text-body text-ink placeholder:text-ink-muted focus:outline-none disabled:opacity-55"
          />

          <div className="mt-2.5 flex items-center justify-between gap-2">
            <div className="flex items-center gap-1">
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label="技能"
                    title="技能"
                    data-testid="chat-composer-plus-btn"
                    className="h-7 w-7 rounded-full"
                  >
                    <Slash className="h-4 w-4" aria-hidden="true" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  side="top"
                  onCloseAutoFocus={(e) => {
                    if (focusComposerOnMenuCloseRef.current) {
                      focusComposerOnMenuCloseRef.current = false;
                      e.preventDefault();
                      focusTextarea();
                    }
                  }}
                >
                  <DropdownMenuItem
                    data-testid="chat-composer-skills-item"
                    onSelect={() => {
                      focusComposerOnMenuCloseRef.current = true;
                      setDismissedDraft(null);
                      setDraft(draft.startsWith("/") ? draft : `/${draft}`);
                    }}
                  >
                    <Slash className="h-3.5 w-3.5" aria-hidden="true" />
                    技能…
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    data-testid="chat-composer-manage-skills-item"
                    onSelect={() =>
                      useNavigationStore.getState().openSettings("library")
                    }
                  >
                    <BookOpen className="h-3.5 w-3.5" aria-hidden="true" />
                    管理技能
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>

              <IconButton
                label={
                  pendingAttachments.length > 0
                    ? `添加图片（${pendingAttachments.length}/${MAX_IMAGE_ATTACHMENTS}）`
                    : "添加图片"
                }
                size="icon-sm"
                variant="ghost"
                disabled={!canAddMoreImages}
                data-testid="chat-composer-image-btn"
                onClick={() => {
                  void handlePickImages();
                }}
                icon={<ImagePlus className="h-4 w-4" aria-hidden="true" />}
                className="h-7 w-7 rounded-full"
              />

              <WebSearchToggle />
            </div>

            <div className="flex items-center gap-1.5">
              {!isArenaActive ? (
                <>
                  <ContextMeter />
                  <EffortPicker />
                </>
              ) : null}
              {isGenerating && onStop ? (
                <>
                  {canSend && onEnqueue !== null && (onEnqueue || activeConversationId) ? (
                    <Button
                      size="icon"
                      variant="primary"
                      onClick={triggerSend}
                      aria-label="加入发送队列"
                      title="加入发送队列"
                      data-testid="chat-enqueue-message-btn"
                      className="h-8 w-8 rounded-full"
                    >
                      <ListEnd className="h-4 w-4" aria-hidden="true" />
                    </Button>
                  ) : null}
                  <Button
                    size="icon"
                    variant="primary"
                    onClick={onStop}
                    aria-label="停止生成"
                    data-testid="chat-stop-generation-btn"
                    className="relative h-8 w-8 rounded-full"
                  >
                    <span
                      aria-hidden="true"
                      className="pointer-events-none absolute -inset-1 rounded-full border border-accent/55 animate-pulse"
                    />
                    <Square
                      className="h-3 w-3 fill-current"
                      aria-hidden="true"
                    />
                  </Button>
                </>
              ) : (
                <Button
                  size="icon"
                  variant="primary"
                  onClick={triggerSend}
                  disabled={!canSend}
                  aria-label="发送消息"
                  data-testid="chat-send-message-btn"
                  className="h-8 w-8 rounded-full"
                >
                  <ArrowUp className="h-4 w-4" aria-hidden="true" />
                </Button>
              )}
            </div>
          </div>
        </div>
      </div>

      <ComposerExpandDialog
        open={expandOpen}
        onOpenChange={setExpandOpen}
        value={draft}
        onChange={setDraft}
        onSend={triggerSend}
        canSend={canSend}
      />
    </div>
  );
}
