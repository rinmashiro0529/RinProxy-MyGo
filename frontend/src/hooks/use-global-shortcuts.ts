import { useEffect } from "react";
import {
  isChatGenerating,
  openSettingsSection,
  startNewConversation,
} from "@/features/command/app-actions";
import { matchShortcut, type ShortcutId } from "@/lib/shortcuts";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";

const OPEN_OVERLAY_SELECTOR =
  '[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"], [role="menu"][data-state="open"], [role="listbox"][data-state="open"]';

function isComposerFocused(): boolean {
  const active = document.activeElement;
  return active instanceof HTMLElement && Boolean(active.closest("[data-chat-composer]"));
}

/** Returns `true` when the shortcut was handled (the event is then `preventDefault`-ed). */
function runShortcut(id: ShortcutId): boolean {
  if (document.querySelector('[data-testid="onboarding-flow"]')) {
    return false;
  }
  const nav = useNavigationStore.getState();
  switch (id) {
    case "commandPalette":
      nav.setShortcutsHelpOpen(false);
      nav.setCommandPaletteOpen(!nav.commandPaletteOpen);
      return true;
    case "newConversation":
      startNewConversation();
      return true;
    case "modelPicker":
      nav.setCommandPaletteOpen(false);
      nav.requestModelPicker();
      return true;
    case "toggleChatSidebar":
      nav.toggleChatSidebar();
      return true;
    case "openSettings":
      if (nav.settingsModalOpen) {
        nav.setSettingsModalOpen(false);
      } else {
        openSettingsSection();
      }
      return true;
    case "shortcutsHelp":
      nav.setCommandPaletteOpen(false);
      nav.setShortcutsHelpOpen(!nav.shortcutsHelpOpen);
      return true;
    case "stopGeneration": {
      // Overlays own Esc first (Radix closes them in the capture phase).
      if (document.querySelector(OPEN_OVERLAY_SELECTOR)) {
        return false;
      }
      if (!isComposerFocused() || !isChatGenerating()) {
        return false;
      }
      void useChatStore.getState().stopActiveGeneration();
      return true;
    }
  }
}

/** Mount once (AppShell). Bubble-phase listener so focused overlays handle keys first. */
export function useGlobalShortcuts(): void {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented) {
        return;
      }
      const def = matchShortcut(event);
      if (def && runShortcut(def.id)) {
        event.preventDefault();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);
}
