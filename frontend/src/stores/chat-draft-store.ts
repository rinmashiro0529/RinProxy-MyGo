import { create } from "zustand";
import type { ImageHandle } from "@/bindings/system";
import { getChatBridgeClient } from "@/lib/bridge-client";

/**
 * Composer drafts keyed by conversation (`"new"` before one exists).
 * Memory-only in renderer + synchronized to Go host in-memory `DraftStore`
 * (`ChatService.loadDraft` / `saveDraft` / `clearDraft`) so closing and
 * reopening the main window (which destroys WebView2 for <35 MB residency)
 * restores unsent plain-text drafts with zero disk or Web Storage persistence.
 */
const drafts = new Map<string, string>();
const locallyTouchedKeys = new Set<string>();
const hydratedKeys = new Set<string>();
const pendingHostSyncTimers = new Map<string, ReturnType<typeof setTimeout>>();
const pendingHostSyncPayloads = new Map<string, string>();
const draftSubscribers = new Map<string, Set<(text: string) => void>>();

export const NEW_CONVERSATION_DRAFT_KEY = "new";
export const HOST_DRAFT_SYNC_DEBOUNCE_MS = 180;

export interface SetChatDraftOptions {
  readonly skipHostSync?: boolean;
  readonly fromHostHydration?: boolean;
}

function notifyDraftSubscribers(key: string, text: string): void {
  const subs = draftSubscribers.get(key);
  if (!subs || subs.size === 0) {
    return;
  }
  for (const listener of subs) {
    listener(text);
  }
}

function cancelPendingHostTimer(key: string): void {
  const existing = pendingHostSyncTimers.get(key);
  if (existing !== undefined) {
    clearTimeout(existing);
    pendingHostSyncTimers.delete(key);
  }
  pendingHostSyncPayloads.delete(key);
}

async function dispatchHostDraftWrite(key: string, text: string): Promise<void> {
  const port = getChatBridgeClient();
  if (!port.isAvailable()) {
    return;
  }
  try {
    if (text) {
      if (typeof port.saveDraft === "function") {
        await port.saveDraft(key, text);
      }
    } else if (typeof port.clearDraft === "function") {
      await port.clearDraft(key);
    }
  } catch {
    // Non-fatal best-effort host memory draft sync.
  }
}

function scheduleHostDraftSync(key: string, text: string): void {
  cancelPendingHostTimer(key);
  const port = getChatBridgeClient();
  if (!port.isAvailable()) {
    return;
  }
  if (text && typeof port.saveDraft !== "function") {
    return;
  }
  if (!text && typeof port.clearDraft !== "function") {
    return;
  }
  pendingHostSyncPayloads.set(key, text);
  const timer = setTimeout(() => {
    pendingHostSyncTimers.delete(key);
    const latest = pendingHostSyncPayloads.get(key);
    pendingHostSyncPayloads.delete(key);
    if (latest !== undefined) {
      void dispatchHostDraftWrite(key, latest);
    }
  }, HOST_DRAFT_SYNC_DEBOUNCE_MS);
  pendingHostSyncTimers.set(key, timer);
}

export function chatDraftKey(conversationId: string | null | undefined): string {
  return conversationId || NEW_CONVERSATION_DRAFT_KEY;
}

export function getChatDraft(key: string): string {
  return drafts.get(key) ?? "";
}

export function subscribeChatDraft(
  key: string,
  listener: (text: string) => void,
): () => void {
  let set = draftSubscribers.get(key);
  if (!set) {
    set = new Set();
    draftSubscribers.set(key, set);
  }
  set.add(listener);
  return () => {
    const cur = draftSubscribers.get(key);
    if (!cur) {
      return;
    }
    cur.delete(listener);
    if (cur.size === 0) {
      draftSubscribers.delete(key);
    }
  };
}

export function setChatDraft(
  key: string,
  text: string,
  options?: SetChatDraftOptions,
): void {
  if (!key) {
    return;
  }
  if (!options?.fromHostHydration) {
    locallyTouchedKeys.add(key);
  }
  const prev = drafts.get(key) ?? "";
  if (text) {
    drafts.set(key, text);
  } else {
    drafts.delete(key);
  }
  if (prev !== text) {
    notifyDraftSubscribers(key, text);
  }
  if (!options?.skipHostSync) {
    scheduleHostDraftSync(key, text);
  }
}

export function clearChatDraft(
  key: string,
  options?: { readonly skipHostSync?: boolean },
): void {
  if (!key) {
    return;
  }
  cancelPendingHostTimer(key);
  locallyTouchedKeys.add(key);
  const hadPrev = drafts.has(key);
  drafts.delete(key);
  if (hadPrev) {
    notifyDraftSubscribers(key, "");
  }
  if (!options?.skipHostSync) {
    void dispatchHostDraftWrite(key, "");
  }
}

export async function flushChatDraftSync(targetKey?: string): Promise<void> {
  const keys =
    targetKey !== undefined
      ? pendingHostSyncPayloads.has(targetKey)
        ? [targetKey]
        : []
      : [...pendingHostSyncPayloads.keys()];
  const tasks: Promise<void>[] = [];
  for (const key of keys) {
    const payload = pendingHostSyncPayloads.get(key);
    cancelPendingHostTimer(key);
    if (payload !== undefined) {
      tasks.push(dispatchHostDraftWrite(key, payload));
    }
  }
  if (tasks.length > 0) {
    await Promise.all(tasks);
  }
}

export async function hydrateChatDraftFromHost(
  key: string,
  options?: { readonly force?: boolean },
): Promise<string> {
  if (!key) {
    return "";
  }
  if (!options?.force) {
    const existing = drafts.get(key);
    if (existing || locallyTouchedKeys.has(key) || hydratedKeys.has(key)) {
      return existing ?? "";
    }
  }
  const port = getChatBridgeClient();
  if (!port.isAvailable() || typeof port.loadDraft !== "function") {
    return drafts.get(key) ?? "";
  }
  hydratedKeys.add(key);
  try {
    const loaded = await port.loadDraft(key);
    const remoteText = typeof loaded === "string" ? loaded : "";
    if (
      remoteText &&
      (options?.force || (!locallyTouchedKeys.has(key) && !drafts.get(key)))
    ) {
      setChatDraft(key, remoteText, {
        skipHostSync: true,
        fromHostHydration: true,
      });
    }
    return drafts.get(key) ?? "";
  } catch {
    return drafts.get(key) ?? "";
  }
}

/**
 * Pending image attachments keyed by conversation draft key (`"new"` before one exists).
 * Strictly memory-only (ADR-011 / S3).
 */
interface ChatAttachmentsState {
  byKey: Record<string, ImageHandle[]>;
  setForKey: (key: string, handles: ImageHandle[]) => void;
  addForKey: (
    key: string,
    handles: readonly ImageHandle[],
    max?: number,
  ) => ImageHandle[];
  removeForKey: (key: string, targetId: string) => void;
  evictHandles: (evictedIds: readonly string[]) => void;
  clearForKey: (key: string) => void;
}

const EMPTY_HANDLES: ImageHandle[] = [];

export const useChatAttachmentsStore = create<ChatAttachmentsState>(
  (set, get) => ({
    byKey: {},
    setForKey: (key, handles) =>
      set((s) => {
        if (handles.length === 0) {
          if (!(key in s.byKey)) return s;
          const next = { ...s.byKey };
          delete next[key];
          return { byKey: next };
        }
        return { byKey: { ...s.byKey, [key]: [...handles] } };
      }),
    addForKey: (key, handles, max = 4) => {
      const existing = get().byKey[key] ?? EMPTY_HANDLES;
      const seen = new Set(existing.map((h) => h.handleId));
      const uniqueIncoming = handles.filter((h) => !seen.has(h.handleId));
      const slots = Math.max(0, max - existing.length);
      const toAdd = uniqueIncoming.slice(0, slots);
      const overflow = uniqueIncoming.slice(slots);
      if (toAdd.length > 0) {
        set((s) => ({
          byKey: {
            ...s.byKey,
            [key]: [...(s.byKey[key] ?? EMPTY_HANDLES), ...toAdd],
          },
        }));
      }
      return overflow;
    },
    removeForKey: (key, targetId) =>
      set((s) => {
        const list = s.byKey[key];
        if (!list) return s;
        const filtered = list.filter((h) => h.handleId !== targetId);
        if (filtered.length === 0) {
          const next = { ...s.byKey };
          delete next[key];
          return { byKey: next };
        }
        return { byKey: { ...s.byKey, [key]: filtered } };
      }),
    evictHandles: (evictedIds) => {
      if (evictedIds.length === 0) {
        return;
      }
      const evictedSet = new Set(evictedIds);
      set((s) => {
        let mutated = false;
        const next: Record<string, ImageHandle[]> = {};
        for (const [k, list] of Object.entries(s.byKey)) {
          const filtered = list.filter((h) => !evictedSet.has(h.handleId));
          if (filtered.length !== list.length) {
            mutated = true;
          }
          if (filtered.length > 0) {
            next[k] = filtered;
          }
        }
        return mutated ? { byKey: next } : s;
      });
    },
    clearForKey: (key) =>
      set((s) => {
        if (!(key in s.byKey)) return s;
        const next = { ...s.byKey };
        delete next[key];
        return { byKey: next };
      }),
  }),
);

export function getChatAttachments(key: string): ImageHandle[] {
  return useChatAttachmentsStore.getState().byKey[key] ?? EMPTY_HANDLES;
}

export function migrateChatDraftAndAttachments(
  fromKey: string,
  toKey: string,
): void {
  if (!fromKey || !toKey || fromKey === toKey) {
    return;
  }

  const sourceDraft = getChatDraft(fromKey);
  if (sourceDraft) {
    const targetDraft = getChatDraft(toKey);
    setChatDraft(
      toKey,
      targetDraft ? `${sourceDraft}\n${targetDraft}` : sourceDraft,
    );
  }
  clearChatDraft(fromKey);

  const attachmentsStore = useChatAttachmentsStore.getState();
  const sourceAttachments = attachmentsStore.byKey[fromKey] ?? EMPTY_HANDLES;
  if (sourceAttachments.length > 0) {
    const targetAttachments = attachmentsStore.byKey[toKey] ?? EMPTY_HANDLES;
    const seen = new Set<string>();
    const merged: ImageHandle[] = [];
    for (const handle of [...sourceAttachments, ...targetAttachments]) {
      if (seen.has(handle.handleId)) {
        continue;
      }
      seen.add(handle.handleId);
      merged.push(handle);
    }
    attachmentsStore.setForKey(toKey, merged);
  }
  attachmentsStore.clearForKey(fromKey);
}

function normalizeCommandForFill(command: string): string {
  return command.trim().replace(/^\/+/, "").toLowerCase().replace(/\s+/g, "");
}

export function applySkillCommandToDraft(
  command: string,
  draft: string,
): string {
  const normalized = normalizeCommandForFill(command);
  if (!normalized) {
    return draft;
  }
  const prefix = `/${normalized} `;
  if (!draft.trim()) {
    return prefix;
  }
  const leadingCommand = /^\/([^\s/\\]+)/.exec(draft);
  if (leadingCommand) {
    const rest = draft.slice(leadingCommand[0].length).replace(/^\s+/, "");
    return rest ? `${prefix}${rest}` : prefix;
  }
  return `${prefix}${draft}`;
}

export interface ComposerSkillCommandState {
  command: string;
  tick: number;
  requestFillSkillCommand: (command: string) => void;
}

export const useComposerSkillCommandStore = create<ComposerSkillCommandState>(
  (set) => ({
    command: "",
    tick: 0,
    requestFillSkillCommand: (command) => {
      const normalized = normalizeCommandForFill(command);
      if (!normalized) {
        return;
      }
      set((s) => ({ command: normalized, tick: s.tick + 1 }));
    },
  }),
);

export function requestFillSkillCommand(command: string): void {
  useComposerSkillCommandStore.getState().requestFillSkillCommand(command);
}

/** `ArrowUp` in an empty composer asks the last user message to enter edit mode. */
interface ChatEditRequestState {
  targetMessageId: string | null;
  tick: number;
  requestEdit: (messageId: string) => void;
}

export const useChatEditRequestStore = create<ChatEditRequestState>((set) => ({
  targetMessageId: null,
  tick: 0,
  requestEdit: (messageId) =>
    set((s) => ({ targetMessageId: messageId, tick: s.tick + 1 })),
}));

/** Replaces the composer text from outside (e.g. empty-state skill cards). */
interface ComposerFillState {
  text: string;
  tick: number;
  requestFill: (text: string) => void;
}

export const useComposerFillStore = create<ComposerFillState>((set) => ({
  text: "",
  tick: 0,
  requestFill: (text) => set((s) => ({ text, tick: s.tick + 1 })),
}));

export function resetChatDraftsForTest(): void {
  for (const timer of pendingHostSyncTimers.values()) {
    clearTimeout(timer);
  }
  pendingHostSyncTimers.clear();
  pendingHostSyncPayloads.clear();
  locallyTouchedKeys.clear();
  hydratedKeys.clear();
  drafts.clear();
  useChatAttachmentsStore.setState({ byKey: {} });
  useComposerSkillCommandStore.setState({ command: "", tick: 0 });
  useChatEditRequestStore.setState({ targetMessageId: null, tick: 0 });
  useComposerFillStore.setState({ text: "", tick: 0 });
}
