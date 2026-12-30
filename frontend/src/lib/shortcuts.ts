/**
 * Global keyboard shortcut registry (S7).
 *
 * Guards, in order:
 * 1. IME composition (`isComposing` or legacy `keyCode === 229`) never triggers anything.
 * 2. While focus is in an input / textarea / contentEditable, only `Ctrl`-modified
 *    shortcuts and `Esc` are considered, so plain typing is never hijacked.
 */

export type ShortcutId =
  | "commandPalette"
  | "newConversation"
  | "modelPicker"
  | "toggleChatSidebar"
  | "openSettings"
  | "stopGeneration"
  | "shortcutsHelp";

export interface ShortcutDefinition {
  readonly id: ShortcutId;
  /** Display keys, e.g. `["Ctrl", "K"]`. */
  readonly keys: readonly string[];
  readonly description: string;
  readonly ctrl: boolean;
  readonly shift: boolean;
  /** Lower-case `KeyboardEvent.key`. */
  readonly key: string;
  /** Layout-independent fallback (`KeyboardEvent.code`). */
  readonly code?: string;
}

export const SHORTCUTS: readonly ShortcutDefinition[] = [
  { id: "commandPalette", keys: ["Ctrl", "K"], description: "打开命令面板", ctrl: true, shift: false, key: "k", code: "KeyK" },
  { id: "newConversation", keys: ["Ctrl", "N"], description: "新建对话", ctrl: true, shift: false, key: "n", code: "KeyN" },
  { id: "modelPicker", keys: ["Ctrl", "Shift", "M"], description: "选择模型", ctrl: true, shift: true, key: "m", code: "KeyM" },
  { id: "toggleChatSidebar", keys: ["Ctrl", "["], description: "显示或隐藏会话列表", ctrl: true, shift: false, key: "[", code: "BracketLeft" },
  { id: "openSettings", keys: ["Ctrl", ","], description: "打开设置", ctrl: true, shift: false, key: ",", code: "Comma" },
  { id: "stopGeneration", keys: ["Esc"], description: "停止生成（输入框内）", ctrl: false, shift: false, key: "escape", code: "Escape" },
  { id: "shortcutsHelp", keys: ["Ctrl", "/"], description: "查看快捷键", ctrl: true, shift: false, key: "/", code: "Slash" },
];

export function shortcutLabel(id: ShortcutId): string {
  return SHORTCUTS.find((s) => s.id === id)?.keys.join("+") ?? "";
}

export function isImeComposing(event: KeyboardEvent): boolean {
  return event.isComposing || event.keyCode === 229;
}

export function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) {
    return false;
  }
  if (target.isContentEditable || target.closest("[contenteditable='true']")) {
    return true;
  }
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

export function matchShortcut(event: KeyboardEvent): ShortcutDefinition | null {
  if (isImeComposing(event) || event.altKey) {
    return null;
  }
  const ctrl = event.ctrlKey || event.metaKey;
  if (!ctrl && event.key !== "Escape" && isEditableTarget(event.target)) {
    return null;
  }
  const key = event.key.toLowerCase();
  return (
    SHORTCUTS.find(
      (def) =>
        def.ctrl === ctrl &&
        def.shift === event.shiftKey &&
        (def.key === key || (def.code !== undefined && def.code === event.code)),
    ) ?? null
  );
}
