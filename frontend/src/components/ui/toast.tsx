import * as ToastPrimitive from "@radix-ui/react-toast";
import { AlertCircle, CheckCircle2, Info, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { DURATION_MS } from "@/lib/motion-tokens";
import { cn } from "@/lib/utils";
import { type ToastItem, type ToastTone, useToastStore } from "@/stores/toast-store";

const TONE_ICON: Record<ToastTone, typeof Info> = {
  success: CheckCircle2,
  error: AlertCircle,
  info: Info,
};

const TONE_ICON_CLASS: Record<ToastTone, string> = {
  success: "text-ok-ink",
  error: "text-danger-ink",
  info: "text-ink-muted",
};

function hasActiveCssAnimation(element: HTMLElement | null): boolean {
  if (!element || typeof window === "undefined") {
    return false;
  }
  const name = window.getComputedStyle(element).animationName;
  return Boolean(name && name !== "none");
}

function ToastEntry({ item }: { item: ToastItem }) {
  const dismiss = useToastStore((s) => s.dismiss);
  const [open, setOpen] = useState(true);
  const rootRef = useRef<HTMLLIElement | null>(null);
  const exitTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const Icon = TONE_ICON[item.tone];

  useEffect(() => {
    return () => {
      if (exitTimerRef.current !== null) {
        clearTimeout(exitTimerRef.current);
      }
    };
  }, []);

  return (
    <ToastPrimitive.Root
      ref={rootRef}
      open={open}
      duration={item.duration}
      type={item.tone === "error" ? "foreground" : "background"}
      onOpenChange={(nextOpen) => {
        setOpen(nextOpen);
        if (!nextOpen) {
          if (!hasActiveCssAnimation(rootRef.current)) {
            dismiss(item.id);
            return;
          }
          exitTimerRef.current = setTimeout(() => {
            dismiss(item.id);
          }, DURATION_MS.exit + 30);
        }
      }}
      onAnimationEnd={(event) => {
        if (!open && event.target === rootRef.current) {
          if (exitTimerRef.current !== null) {
            clearTimeout(exitTimerRef.current);
            exitTimerRef.current = null;
          }
          dismiss(item.id);
        }
      }}
      data-testid={`toast-${item.tone}`}
      className="ui-toast-motion pointer-events-auto flex w-full items-start gap-2.5 rounded-md border border-line bg-elevated px-3.5 py-2.5 text-control text-ink shadow-overlay"
    >
      <Icon
        className={cn("mt-0.5 h-4 w-4 shrink-0", TONE_ICON_CLASS[item.tone])}
        aria-hidden="true"
      />
      <ToastPrimitive.Title className="min-w-0 flex-1 break-words">
        {item.message}
      </ToastPrimitive.Title>
      {item.action ? (
        <ToastPrimitive.Action
          altText={item.action.label}
          onClick={item.action.onClick}
          className="shrink-0 rounded-xs px-1.5 py-0.5 text-control font-semibold text-accent-strong transition-colors duration-[var(--dur-instant)] hover:bg-subtle focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
        >
          {item.action.label}
        </ToastPrimitive.Action>
      ) : null}
      <ToastPrimitive.Close
        aria-label="关闭通知"
        className="shrink-0 rounded-xs p-0.5 text-ink-muted transition-colors duration-[var(--dur-instant)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
      >
        <X className="h-3.5 w-3.5" aria-hidden="true" />
      </ToastPrimitive.Close>
    </ToastPrimitive.Root>
  );
}

export function Toaster() {
  const toasts = useToastStore((s) => s.toasts);

  return (
    <ToastPrimitive.Provider swipeDirection="right" label="通知">
      {toasts.map((item) => (
        <ToastEntry key={item.id} item={item} />
      ))}
      <ToastPrimitive.Viewport
        label="通知（{hotkey}）"
        className="fixed bottom-4 right-4 z-[60] flex w-[min(92vw,360px)] flex-col gap-2 outline-none"
      />
    </ToastPrimitive.Provider>
  );
}
