import { create } from "zustand";

export type ToastTone = "success" | "error" | "info";

export interface ToastAction {
  readonly label: string;
  readonly onClick: () => void;
}

export interface ToastOptions {
  readonly action?: ToastAction;
  readonly duration?: number;
}

export interface ToastItem {
  readonly id: string;
  readonly tone: ToastTone;
  readonly message: string;
  readonly action?: ToastAction;
  readonly duration: number;
}

export const TOAST_MAX_VISIBLE = 3;
export const TOAST_DEFAULT_DURATION_MS = 4000;
export const TOAST_ERROR_DURATION_MS = 8000;

interface ToastStoreState {
  toasts: ToastItem[];
  push: (tone: ToastTone, message: string, options?: ToastOptions) => string;
  dismiss: (id: string) => void;
  resetToastsForTest: () => void;
}

let toastCounter = 0;

export const useToastStore = create<ToastStoreState>((set) => ({
  toasts: [],
  push: (tone, message, options) => {
    toastCounter += 1;
    const id = `toast-${toastCounter}`;
    const item: ToastItem = {
      id,
      tone,
      message,
      action: options?.action,
      duration:
        options?.duration ??
        (tone === "error" ? TOAST_ERROR_DURATION_MS : TOAST_DEFAULT_DURATION_MS),
    };
    set((state) => ({
      toasts: [...state.toasts, item].slice(-TOAST_MAX_VISIBLE),
    }));
    return id;
  },
  dismiss: (id) =>
    set((state) => ({ toasts: state.toasts.filter((t) => t.id !== id) })),
  resetToastsForTest: () => {
    toastCounter = 0;
    set({ toasts: [] });
  },
}));

export const toast = {
  success: (message: string, options?: ToastOptions) =>
    useToastStore.getState().push("success", message, options),
  error: (message: string, options?: ToastOptions) =>
    useToastStore.getState().push("error", message, options),
  info: (message: string, options?: ToastOptions) =>
    useToastStore.getState().push("info", message, options),
  dismiss: (id: string) => useToastStore.getState().dismiss(id),
};
