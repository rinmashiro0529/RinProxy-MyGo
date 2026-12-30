import { useAdminStore } from "@/stores/admin-store";
import { type ChatStoreState, useChatStore } from "@/stores/chat-store";
import {
  type AdminSection,
  type SettingsSection,
  type ThemePreference,
  useNavigationStore,
} from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

/**
 * App-level commands shared by the command palette and global shortcuts.
 * Each one only calls existing store actions; none bypasses store guards.
 */

export const THEME_MODE_LABELS: Readonly<Record<ThemePreference, string>> = {
  system: "跟随系统",
  light: "浅色",
  dark: "深色",
};

function closeOverlays(): void {
  const nav = useNavigationStore.getState();
  if (nav.commandPaletteOpen) nav.setCommandPaletteOpen(false);
  if (nav.shortcutsHelpOpen) nav.setShortcutsHelpOpen(false);
}

/** `Ctrl+N`: go to chat and create a conversation when the chat host is available. */
export function startNewConversation(): void {
  closeOverlays();
  useNavigationStore.getState().setWorkspace("chat");
  const chat = useChatStore.getState();
  if (chat.chatHostAvailable) {
    void chat.createConversation(false, "");
  }
}

/** Non-forced sync; skipped while a refresh is already running or no connection exists. */
export function syncAllQuotas(): void {
  closeOverlays();
  useNavigationStore.getState().setWorkspace("quotas");
  const ws = useWorkspaceStore.getState();
  if (ws.connectionSnapshot.state === "connected" && !ws.quotaSnapshot.operation.busy) {
    void ws.refreshAllQuota(false);
  }
}

export function cycleThemeMode(): void {
  useNavigationStore.getState().toggleTheme();
}

export function openSettingsSection(section?: SettingsSection): void {
  closeOverlays();
  useNavigationStore.getState().openSettings(section);
}

export function openAdminSection(section?: AdminSection): void {
  closeOverlays();
  useNavigationStore.getState().openAdmin(section);
}

export function toggleAdminReadOnlyLock(): void {
  closeOverlays();
  const admin = useAdminStore.getState();
  void admin.setReadOnlyLock(!admin.snapshot.readOnlyLock);
}

export function openChatConversation(conversationId: string): void {
  closeOverlays();
  useNavigationStore.getState().setWorkspace("chat");
  void useChatStore.getState().selectConversation(conversationId);
}

export function isChatGenerating(state: ChatStoreState = useChatStore.getState()): boolean {
  const id = state.activeConversationId;
  if (!id) {
    return false;
  }
  return Boolean(
    state.liveByConversationId[id] ||
      state.activeReceiptsByConv[id]?.operationId ||
      state.activeSummary?.lastState === "streaming",
  );
}
