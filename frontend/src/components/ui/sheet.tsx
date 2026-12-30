import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import type { ComponentPropsWithoutRef, ReactNode } from "react";
import { cn } from "@/lib/utils";

export const Sheet = DialogPrimitive.Root;
export const SheetTrigger = DialogPrimitive.Trigger;
export const SheetClose = DialogPrimitive.Close;

export interface SheetContentProps
  extends Omit<
    ComponentPropsWithoutRef<typeof DialogPrimitive.Content>,
    "title"
  > {
  title: ReactNode;
  description?: ReactNode;
  headerActions?: ReactNode;
  closeLabel?: string;
  hideDefaultClose?: boolean;
  side?: "left" | "right" | "bottom";
  bodyClassName?: string;
}

export function SheetContent({
  className,
  bodyClassName,
  children,
  title,
  description,
  headerActions,
  closeLabel = "关闭抽屉",
  hideDefaultClose = false,
  side = "right",
  ...props
}: SheetContentProps) {
  const isBottom = side === "bottom";
  const isLeft = side === "left";
  return (
    <DialogPrimitive.Portal>
      <DialogPrimitive.Overlay className="ui-overlay-motion native-sheet-scrim fixed z-40 bg-scrim" />
      <DialogPrimitive.Content
        data-side={side}
        className={cn(
          "ui-sheet-motion fixed z-50 flex flex-col overflow-hidden border-line bg-canvas text-ink shadow-modal focus:outline-none",
          isBottom
            ? "inset-x-0 bottom-0 top-auto max-h-[82dvh] w-full rounded-t-xl border-t"
            : cn(
                "native-sheet-offset w-full md:w-[min(92vw,480px)]",
                isLeft
                  ? "left-0 border-r md:rounded-r-lg"
                  : "right-0 border-l md:rounded-l-lg",
              ),
          className,
        )}
        {...props}
      >
        <div className="flex shrink-0 items-start justify-between gap-3 border-b border-line bg-surface px-5 py-4">
          <div className="min-w-0 flex-1">
            <DialogPrimitive.Title className="text-title-sm font-semibold tracking-tight text-ink">
              {title}
            </DialogPrimitive.Title>
            {description ? (
              <DialogPrimitive.Description className="mt-0.5 text-meta text-ink-secondary">
                {description}
              </DialogPrimitive.Description>
            ) : (
              <DialogPrimitive.Description className="sr-only">
                详情侧栏面板
              </DialogPrimitive.Description>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {headerActions}
            {!hideDefaultClose ? (
              <DialogPrimitive.Close
                aria-label={closeLabel}
                className="rounded-sm p-1.5 text-ink-muted transition-colors duration-[var(--dur-fast)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
              >
                <X className="h-4 w-4" />
              </DialogPrimitive.Close>
            ) : null}
          </div>
        </div>

        <div
          className={cn(
            "min-h-0 flex-1 overflow-y-auto overscroll-contain p-4 sm:p-5",
            bodyClassName,
          )}
        >
          {children}
        </div>
      </DialogPrimitive.Content>
    </DialogPrimitive.Portal>
  );
}
