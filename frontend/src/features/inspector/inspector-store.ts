import { create } from "zustand";
import { useNavigationStore } from "@/stores/navigation-store";
import type {
  InspectorEntityKind,
  InspectorEntityRenderer,
  InspectorMode,
  InspectorStackEntry,
  InspectorTransitionMode,
} from "./inspector-types";

const entityRenderers = new Map<InspectorEntityKind, InspectorEntityRenderer>();

export function registerInspectorEntityRenderer(
  kind: InspectorEntityKind,
  renderer: InspectorEntityRenderer,
): () => void {
  entityRenderers.set(kind, renderer);
  return () => {
    if (entityRenderers.get(kind) === renderer) {
      entityRenderers.delete(kind);
    }
  };
}

export function getInspectorEntityRenderer(
  kind: InspectorEntityKind,
): InspectorEntityRenderer | undefined {
  return entityRenderers.get(kind);
}

export interface OpenInspectorOptions {
  readonly triggerElementId?: string | null;
  readonly onRestoreFocus?: (() => void) | null;
}

export interface InspectorStoreState {
  readonly open: boolean;
  readonly mode: InspectorMode;
  readonly stack: readonly InspectorStackEntry[];
  readonly transitionMode: InspectorTransitionMode;
  readonly transitionRevision: number;
  readonly triggerElementId: string | null;
  readonly onRestoreFocus: (() => void) | null;

  openWithEntry: (
    entry: InspectorStackEntry,
    options?: OpenInspectorOptions,
  ) => void;
  openArtifact: (options?: OpenInspectorOptions) => void;
  setMode: (mode: InspectorMode) => void;
  pushEntry: (entry: InspectorStackEntry) => void;
  replaceTopInstant: (entry: InspectorStackEntry) => void;
  popEntry: () => void;
  jumpToDepth: (depthIndex: number) => void;
  closeInspector: () => void;
  resetInspectorForTest: () => void;
}

function restoreTriggerFocus(
  triggerElementId: string | null,
  onRestoreFocus: (() => void) | null,
): void {
  if (onRestoreFocus) {
    onRestoreFocus();
    return;
  }
  if (!triggerElementId || typeof document === "undefined") {
    return;
  }
  const el = document.getElementById(triggerElementId);
  if (el && typeof el.focus === "function") {
    el.focus();
  }
}

export const useInspectorStore = create<InspectorStoreState>((set, get) => ({
  open: false,
  mode: "stack",
  stack: [],
  transitionMode: "push",
  transitionRevision: 0,
  triggerElementId: null,
  onRestoreFocus: null,

  openWithEntry: (entry, options) => {
    set((state) => ({
      open: true,
      mode: "stack",
      stack: [entry],
      transitionMode: "push",
      transitionRevision: state.transitionRevision + 1,
      triggerElementId:
        options?.triggerElementId !== undefined
          ? options.triggerElementId
          : state.triggerElementId,
      onRestoreFocus:
        options?.onRestoreFocus !== undefined
          ? options.onRestoreFocus
          : state.onRestoreFocus,
    }));
  },

  openArtifact: (options) => {
    set((state) => ({
      open: true,
      mode: "artifact",
      transitionMode: "push",
      transitionRevision: state.transitionRevision + 1,
      triggerElementId:
        options?.triggerElementId !== undefined
          ? options.triggerElementId
          : state.triggerElementId,
      onRestoreFocus:
        options?.onRestoreFocus !== undefined
          ? options.onRestoreFocus
          : state.onRestoreFocus,
    }));
  },

  setMode: (mode) => {
    set((state) => ({
      mode,
      transitionMode: "instant",
      transitionRevision: state.transitionRevision,
    }));
  },

  pushEntry: (entry) => {
    set((state) => {
      const nextStack =
        state.stack.length >= 4
          ? [...state.stack.slice(0, 3), entry]
          : [...state.stack, entry];
      return {
        open: true,
        mode: "stack",
        stack: nextStack,
        transitionMode: "push",
        transitionRevision: state.transitionRevision + 1,
      };
    });
  },

  replaceTopInstant: (entry) => {
    set((state) => {
      const nextStack =
        state.stack.length === 0
          ? [entry]
          : [...state.stack.slice(0, state.stack.length - 1), entry];
      return {
        open: true,
        mode: "stack",
        stack: nextStack,
        transitionMode: "instant",
        transitionRevision: state.transitionRevision,
      };
    });
  },

  popEntry: () => {
    const state = get();
    if (!state.open) {
      return;
    }
    if (state.mode === "artifact" || state.stack.length <= 1) {
      state.closeInspector();
      return;
    }
    set({
      stack: state.stack.slice(0, state.stack.length - 1),
      transitionMode: "pop",
      transitionRevision: state.transitionRevision + 1,
    });
  },

  jumpToDepth: (depthIndex) => {
    const state = get();
    if (depthIndex < 0 || depthIndex >= state.stack.length - 1) {
      return;
    }
    set({
      stack: state.stack.slice(0, depthIndex + 1),
      transitionMode: "pop",
      transitionRevision: state.transitionRevision + 1,
    });
  },

  closeInspector: () => {
    const { triggerElementId, onRestoreFocus } = get();
    set({
      open: false,
      triggerElementId: null,
      onRestoreFocus: null,
    });
    if (useNavigationStore.getState().inspectorOpen) {
      useNavigationStore.getState().closeInspector();
    }
    restoreTriggerFocus(triggerElementId, onRestoreFocus);
  },

  resetInspectorForTest: () => {
    set({
      open: false,
      mode: "stack",
      stack: [],
      transitionMode: "push",
      transitionRevision: 0,
      triggerElementId: null,
      onRestoreFocus: null,
    });
  },
}));
