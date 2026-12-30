import { AlertTriangle, KeyRound, MonitorOff, Sparkles, X } from "lucide-react";
import { type KeyboardEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { Decision, ImageHandle } from "@/bindings/system";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { AppFrame } from "@/layouts/page-templates";
import { cn } from "@/lib/utils";
import {
  chatDraftKey,
  migrateChatDraftAndAttachments,
  NEW_CONVERSATION_DRAFT_KEY,
  useChatEditRequestStore,
} from "@/stores/chat-draft-store";
import { describeChatError, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { usePreferencesStore } from "@/stores/preferences-store";
import { usePreviewStore } from "@/stores/preview-store";
import { ArenaStage } from "./arena-stage";
import { ArtifactDrawer, ArtifactStandaloneBanner } from "./artifact-drawer";
import { ChatConfirmationDialog } from "./chat-confirmation-dialog";
import { ChatConversationSidebar } from "./chat-conversation-sidebar";
import { ChatEmptyStateExtras, ChatEmptyStateHeader } from "./chat-empty-state";
import { ChatHeader } from "./chat-header";
import { ChatHostMessageRow } from "./chat-host-message-row";
import { ChatLayout, useAppSidebarMounted, useChatLayout } from "./chat-layout";
import { ChatComposer, type WorkspaceSendResult } from "./composer";
import { INFERENCE_SETUP_CARD_ID, InferenceSetupCard } from "./inference-setup-card";
import { MessageList } from "./message-list";

export {
  ChatComposer,
  type ChatComposerProps,
  type ChatSkillSuggestion,
  type WorkspaceSendResult,
} from "./composer";

function ChatNoticeBar() {
  const chatActionError = useChatStore((s) => s.chatActionError);
  const chatInfoNotice = useChatStore((s) => s.chatInfoNotice);
  const clearChatNotice = useChatStore((s) => s.clearChatNotice);

  if (!chatActionError && !chatInfoNotice) {
    return null;
  }

  return (
    <div
      data-testid={chatActionError ? "chat-action-error" : "chat-info-notice"}
      role={chatActionError ? "alert" : "status"}
      className={cn(
        "flex shrink-0 items-center justify-between gap-2 border-b px-4 py-1.5 text-meta",
        chatActionError
          ? "border-danger-line bg-danger-bg text-danger-ink"
          : "border-line bg-subtle text-ink-secondary",
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        {chatActionError ? (
          <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        ) : (
          <Sparkles className="h-3.5 w-3.5 shrink-0 text-accent" aria-hidden="true" />
        )}
        <span className="min-w-0">{chatActionError ?? chatInfoNotice}</span>
      </div>
      <button
        type="button"
        aria-label="关闭提示"
        onClick={clearChatNotice}
        className="rounded-full p-0.5 opacity-70 hover:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
      >
        <X className="h-3.5 w-3.5" aria-hidden="true" />
      </button>
    </div>
  );
}

export const REPLY_COMPLETED_ANNOUNCEMENT = "回复已完成";

/**
 * Announces a finished reply once the active conversation's live stream ends and the
 * re-read message is `completed`. Stopped, interrupted or failed replies stay silent (INV-020).
 */
function ChatCompletionAnnouncer() {
  const activeConversationId = useChatStore((s) => s.activeConversationId);
  const streamingId = useChatStore((s) =>
    s.activeConversationId
      ? s.liveByConversationId[s.activeConversationId]?.messageId
      : undefined,
  );
  const [endedId, setEndedId] = useState<string | null>(null);
  const endedState = useChatStore((s) => (endedId ? s.messagesById[endedId]?.state : undefined));
  const [announcement, setAnnouncement] = useState("");
  const lastStreamRef = useRef<{ conversationId: string | null; messageId: string } | null>(
    null,
  );

  useEffect(() => {
    const last = lastStreamRef.current;
    if (streamingId) {
      lastStreamRef.current = { conversationId: activeConversationId, messageId: streamingId };
      setEndedId(null);
      setAnnouncement("");
      return;
    }
    lastStreamRef.current = null;
    setEndedId(last && last.conversationId === activeConversationId ? last.messageId : null);
  }, [activeConversationId, streamingId]);

  useEffect(() => {
    if (!endedId || endedState === undefined || endedState === "streaming") {
      return;
    }
    if (endedState === "completed") {
      setAnnouncement(REPLY_COMPLETED_ANNOUNCEMENT);
    }
    setEndedId(null);
  }, [endedId, endedState]);

  return (
    <div
      role="status"
      aria-live="polite"
      aria-atomic="true"
      data-testid="chat-completion-announcer"
      className="sr-only"
    >
      {announcement}
    </div>
  );
}

/** Closes the narrow-mode drawer after picking or creating a conversation. */
function ChatSidebar() {
  const { narrow, closeDrawer } = useChatLayout();
  return <ChatConversationSidebar onSelectComplete={narrow ? closeDrawer : undefined} />;
}

function requestEditLastUserMessage(): boolean {
  const { messageIds, messagesById } = useChatStore.getState();
  for (let i = messageIds.length - 1; i >= 0; i -= 1) {
    const msg = messagesById[messageIds[i]!];
    if (msg?.role === "user") {
      useChatEditRequestStore.getState().requestEdit(msg.id);
      return true;
    }
  }
  return false;
}

/** Without an active conversation, create it with the empty-state settings, then send. */
async function sendFromWorkspace(
  text: string,
  attachments?: readonly ImageHandle[],
): Promise<WorkspaceSendResult> {
  const store = useChatStore.getState();
  const attachmentIds =
    attachments && attachments.length > 0 ? attachments.map((h) => h.handleId) : undefined;

  if (store.arenaModeEnabled || store.activeArenaSession) {
    const draftScope = chatDraftKey(store.activeConversationId);
    const arenaRunning = Boolean(
      store.isStartingArena ||
        store.activeArenaSession?.lanes.some(
          (lane) =>
            store.messagesById[lane.messageId]?.state === "streaming" ||
            Boolean(store.liveByConversationId[lane.conversationId]) ||
            Boolean(store.activeReceiptsByConv[lane.conversationId]?.operationId),
        ),
    );
    if (arenaRunning) {
      return {
        decision: null,
        targetDraftKey: draftScope,
      };
    }
    const arenaRes = await store.startArenaSession(text, attachmentIds, draftScope);
    const lane0 = arenaRes?.lanes[0];
    return {
      decision: arenaRes
        ? {
            epoch: lane0?.epoch ?? store.inferenceState.epoch ?? "1",
            operationId: lane0?.operationId ?? "op-arena",
            confirmationId: "",
            previousServer: "",
            currentServer: "",
            messages: 0,
            images: 0,
            truncate: 0,
          }
        : null,
      targetDraftKey: draftScope,
    };
  }

  if (!store.activeSummary) {
    if (!store.chatHostAvailable) {
      const decision: Decision | null = await store.sendMessage(text, attachmentIds);
      return {
        decision,
        targetDraftKey: chatDraftKey(useChatStore.getState().activeConversationId),
      };
    }
    if (!store.inferenceState.bound || !store.inferenceState.modelId) {
      const errCode = !store.inferenceState.bound ? "inferenceKeyRequired" : "modelRequired";
      useChatStore.setState({
        chatActionError: describeChatError(errCode),
        chatInfoNotice: null,
      });
      return {
        decision: null,
        targetDraftKey: chatDraftKey(store.activeConversationId),
      };
    }
    const created = await store.createConversation(
      store.pendingNewWebSearch,
      store.pendingNewSystemPrompt,
    );
    if (!created) {
      return {
        decision: null,
        targetDraftKey: chatDraftKey(useChatStore.getState().activeConversationId),
      };
    }
    migrateChatDraftAndAttachments(NEW_CONVERSATION_DRAFT_KEY, created.id);
    const decision = await useChatStore.getState().sendMessage(text, attachmentIds);
    if (decision) {
      useChatStore.getState().setPendingNewSystemPrompt("");
    }
    return { decision, targetDraftKey: created.id };
  }

  const targetDraftKey = store.activeSummary.id;
  const decision = await store.sendMessage(text, attachmentIds);
  return { decision, targetDraftKey };
}

function enqueueFromWorkspace(text: string, attachments: readonly ImageHandle[]): boolean {
  const { activeConversationId, enqueueMessage } = useChatStore.getState();
  if (!activeConversationId) {
    return false;
  }
  return enqueueMessage(activeConversationId, text, attachments);
}

function openLibrarySettings() {
  useNavigationStore.getState().openSettings("library");
}

function HostChatWorkspaceView() {
  const chatInitialized = useChatStore((s) => s.chatInitialized);
  const bound = useChatStore((s) => s.inferenceState.bound);
  const inferenceStatus = useChatStore((s) => s.inferenceState.status);
  const isDiscoveringKeys = useChatStore((s) => s.isDiscoveringKeys);
  const isRefreshingModels = useChatStore((s) => s.isRefreshingModels);
  const activeSummaryLastState = useChatStore((s) => s.activeSummary?.lastState ?? "");
  const activeConversationId = useChatStore((s) => s.activeConversationId);
  const isLoadingConversation = useChatStore((s) => s.isLoadingConversation);
  const messageIds = useChatStore((s) => s.messageIds);
  const activeLiveMessageId = useChatStore((s) =>
    s.activeConversationId
      ? (s.liveByConversationId[s.activeConversationId]?.messageId ?? null)
      : null,
  );
  const hasActiveLive = activeLiveMessageId !== null;
  const hasActiveReceipt = useChatStore((s) =>
    Boolean(
      s.activeConversationId &&
        s.activeReceiptsByConv[s.activeConversationId]?.operationId,
    ),
  );
  const arenaModeEnabled = useChatStore((s) => s.arenaModeEnabled);
  const activeArenaSession = useChatStore((s) => s.activeArenaSession);
  const anyArenaLaneStreaming = useChatStore((s) => {
    const arena = s.activeArenaSession;
    if (!arena) {
      return false;
    }
    return arena.lanes.some(
      (lane) =>
        s.messagesById[lane.messageId]?.state === "streaming" ||
        Boolean(s.liveByConversationId[lane.conversationId]) ||
        Boolean(s.activeReceiptsByConv[lane.conversationId]?.operationId),
    );
  });
  const stopActiveGeneration = useChatStore((s) => s.stopActiveGeneration);
  const isChatWorkspaceActive = useNavigationStore((s) => s.activeWorkspace === "chat");
  const messageFontSize = usePreferencesStore((s) => s.messageFontSize);
  const readingSerif = usePreferencesStore((s) => s.readingSerif);
  const messageStyle = usePreferencesStore((s) => s.messageStyle);
  const recomputeKey = `${messageFontSize}-${readingSerif}-${messageStyle}`;

  const isArenaActive = Boolean(arenaModeEnabled || activeArenaSession);
  const isGenerating = isArenaActive
    ? anyArenaLaneStreaming
    : Boolean(
        hasActiveLive || hasActiveReceipt || activeSummaryLastState === "streaming",
      );
  const showEmptyState =
    !isArenaActive &&
    chatInitialized &&
    bound &&
    !isGenerating &&
    messageIds.length === 0 &&
    !(activeConversationId && isLoadingConversation);
  const isInferenceTransientStatus =
    inferenceStatus === "restoring" ||
    inferenceStatus === "catalogFailed" ||
    inferenceStatus === "unsynced";
  const showCompactInferenceBanner =
    chatInitialized &&
    !bound &&
    messageIds.length > 0 &&
    !isInferenceTransientStatus;
  const showInlineEmptyInferenceCard =
    chatInitialized &&
    !bound &&
    !isArenaActive &&
    messageIds.length === 0 &&
    !isInferenceTransientStatus;
  const showTopInferenceStatus =
    chatInitialized &&
    (isInferenceTransientStatus || (!bound && isArenaActive));

  const handleStop = useCallback(() => {
    const state = useChatStore.getState();
    if (state.arenaModeEnabled || state.activeArenaSession) {
      void state.stopArenaLane(0);
      void state.stopArenaLane(1);
      return;
    }
    void stopActiveGeneration();
  }, [stopActiveGeneration]);
  const handleEditLast = useCallback(
    () => (isGenerating ? false : requestEditLastUserMessage()),
    [isGenerating],
  );
  const handleBannerDiscoverKeys = useCallback(async () => {
    const choices = await useChatStore.getState().discoverInferenceKeys();
    if (!choices) {
      return;
    }
    if (choices.selected) {
      await useChatStore.getState().refreshModels();
      return;
    }
    useNavigationStore.getState().openSettings("inference");
  }, []);

  const pinnedIds = useMemo(
    () => (activeLiveMessageId ? [activeLiveMessageId] : []),
    [activeLiveMessageId],
  );
  const renderItem = useCallback(
    (id: string, index: number) => (
      <ChatHostMessageRow
        conversationId={activeConversationId ?? undefined}
        messageId={id}
        isTailMessage={index === messageIds.length - 1}
        isConversationBusy={isGenerating}
      />
    ),
    [activeConversationId, isGenerating, messageIds.length],
  );

  const handleWorkspaceKeyDown = useCallback(
    (e: KeyboardEvent<HTMLDivElement>) => {
      if (e.defaultPrevented) {
        return;
      }
      const native = e.nativeEvent as globalThis.KeyboardEvent;
      if (native.isComposing || native.keyCode === 229) {
        return;
      }
      if (
        !e.altKey ||
        e.ctrlKey ||
        e.metaKey ||
        e.shiftKey ||
        (e.key !== "ArrowLeft" && e.key !== "ArrowRight")
      ) {
        return;
      }
      if (
        e.target instanceof Element &&
        e.target.closest('[data-reply-versions-readonly="true"]')
      ) {
        return;
      }
      const store = useChatStore.getState();
      if (isGenerating || store.isSelectingVersion || store.messageIds.length === 0) {
        return;
      }
      const tailId = store.messageIds[store.messageIds.length - 1]!;
      const tail = store.messagesById[tailId];
      const versions = tail?.versions;
      if (
        !tail ||
        tail.role !== "assistant" ||
        !versions ||
        versions.total <= 1 ||
        !versions.selectable
      ) {
        return;
      }
      const idx = versions.ids.indexOf(tail.id);
      const currentIndex =
        idx >= 0 ? idx : Math.max(0, Math.min(versions.ids.length - 1, versions.current - 1));
      const nextIndex = currentIndex + (e.key === "ArrowLeft" ? -1 : 1);
      if (nextIndex < 0 || nextIndex >= versions.ids.length) {
        return;
      }
      const targetId = versions.ids[nextIndex];
      if (!targetId) {
        return;
      }
      e.preventDefault();
      void store.selectReplyVersion(targetId);
    },
    [isGenerating],
  );

  const appSidebarMounted = useAppSidebarMounted();

  return (
    <div
      data-testid="chat-host-workspace"
      onKeyDown={handleWorkspaceKeyDown}
      className="flex h-full min-h-0"
    >
      <div className="h-full min-h-0 min-w-0 flex-1">
        <ChatLayout
          sidebar={<ChatSidebar />}
          rightPanel={!appSidebarMounted ? <ArtifactDrawer /> : undefined}
        >
          <ChatHeader isGenerating={isGenerating} onOpenLibrary={openLibrarySettings} />
          <ChatNoticeBar />
          <ArtifactStandaloneBanner />
          {showTopInferenceStatus ? (
            <div className="shrink-0 px-4 pt-4">
              <InferenceSetupCard />
            </div>
          ) : showCompactInferenceBanner ? (
            <div
              id={INFERENCE_SETUP_CARD_ID}
              data-testid="chat-inference-compact-banner"
              role="status"
              tabIndex={-1}
              className="flex h-10 shrink-0 items-center justify-between gap-2 border-b border-line bg-surface px-4 text-meta text-ink-secondary focus:outline-none"
            >
              <div className="flex min-w-0 items-center gap-2">
                <KeyRound className="h-3.5 w-3.5 shrink-0 text-warn-ink" aria-hidden="true" />
                <span className="truncate">
                  可继续浏览历史对话，设置对话调用密钥后即可发送新消息
                </span>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                <Button
                  size="xs"
                  variant="secondary"
                  disabled={isDiscoveringKeys || isRefreshingModels}
                  data-testid="chat-discover-keys-btn"
                  onClick={() => void handleBannerDiscoverKeys()}
                >
                  查找密钥
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  data-testid="chat-inference-banner-setup-btn"
                  onClick={() => useNavigationStore.getState().openSettings("inference")}
                >
                  打开对话设置
                </Button>
              </div>
            </div>
          ) : null}
          {/* The composer keeps its tree position so focus and IME state survive the first send. */}
          <div
            data-empty-state={showEmptyState ? "true" : undefined}
            className={cn("flex min-h-0 flex-1 flex-col", showEmptyState && "overflow-y-auto")}
          >
            {isArenaActive ? (
              <ArenaStage />
            ) : showEmptyState ? (
              <ChatEmptyStateHeader />
            ) : (
              <MessageList
                ids={messageIds}
                renderItem={renderItem}
                pinnedIds={pinnedIds}
                resetKey={activeConversationId}
                isActive={isChatWorkspaceActive}
                recomputeKey={recomputeKey}
                empty={
                  showInlineEmptyInferenceCard ? (
                    <div
                      data-testid="chat-empty-messages"
                      className="flex h-full items-center justify-center px-6 py-8"
                    >
                      <InferenceSetupCard />
                    </div>
                  ) : null
                }
              />
            )}
            <ChatComposer
              disabled={inferenceStatus === "unsynced" || inferenceStatus === "restoring"}
              variant={showEmptyState ? "hero" : "default"}
              onSend={sendFromWorkspace}
              onEnqueue={isArenaActive ? null : enqueueFromWorkspace}
              isGenerating={isGenerating}
              onStop={handleStop}
              onEditLast={handleEditLast}
            />
            {showEmptyState ? <ChatEmptyStateExtras /> : null}
          </div>
        </ChatLayout>
      </div>

      <ChatCompletionAnnouncer />

      {/* Cross-Server & Truncation Confirmation Modal */}
      <ChatConfirmationDialog />
    </div>
  );
}

export function ChatWorkspace() {
  const chatHostAvailable = useChatStore((s) => s.chatHostAvailable);
  const startChatSync = useChatStore((s) => s.startChatSync);
  const hydratePreviewCapabilities = usePreviewStore((s) => s.hydrateCapabilities);
  const startPreviewWatch = usePreviewStore((s) => s.startWatch);
  const previewOpen = usePreviewStore((s) => s.open);
  const setPreviewTheme = usePreviewStore((s) => s.setTheme);
  const appTheme = useNavigationStore((s) => s.theme);

  useEffect(() => {
    return startChatSync();
  }, [startChatSync]);

  useEffect(() => {
    void hydratePreviewCapabilities();
    return startPreviewWatch();
  }, [hydratePreviewCapabilities, startPreviewWatch]);

  useEffect(() => {
    if (previewOpen) {
      void setPreviewTheme(appTheme);
    }
  }, [previewOpen, appTheme, setPreviewTheme]);

  return (
    <AppFrame className="flex flex-col">
      {chatHostAvailable ? (
        <HostChatWorkspaceView />
      ) : (
        <EmptyState
          data-testid="chat-host-unavailable"
          className="h-full"
          icon={<MonitorOff className="h-5 w-5" />}
          title="未连接桌面核心 · 对话需要在桌面应用中使用"
          description="在桌面应用中打开后，即可新建对话、查看历史并使用技能。"
        />
      )}
    </AppFrame>
  );
}
