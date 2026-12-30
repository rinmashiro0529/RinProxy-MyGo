import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * Full-height application frame: never scrolls itself; children own their
 * scroll containers (chat transcript, conversation list, composer).
 */
export function AppFrame({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-page-template="app-frame"
      className={cn("h-full min-h-0 overflow-hidden", className)}
      {...props}
    />
  );
}

export interface DocumentPageProps {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  contentClassName?: string;
  "data-testid"?: string;
}

/**
 * Scrollable document page: sticky `min-h-12` (`48px` on desktop single row,
 * flush with `AppSidebar` top bar; wraps actions onto row 2 below `md`) +
 * `max-w-5xl` content with `[scrollbar-gutter:stable]` to prevent 6px layout shift.
 */
export function DocumentPage({
  title,
  description,
  actions,
  children,
  className,
  contentClassName,
  "data-testid": testId,
}: DocumentPageProps) {
  return (
    <div
      data-page-template="document"
      data-testid={testId}
      className={cn(
        "h-full min-h-0 overflow-y-auto overflow-x-hidden [scrollbar-gutter:stable]",
        className,
      )}
    >
      <header className="sticky top-0 z-10 flex min-h-12 items-center border-b border-line bg-canvas/95 backdrop-blur-sm">
        <div
          className={cn(
            "mx-auto flex w-full max-w-5xl flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-1.5 md:px-6",
            contentClassName,
          )}
        >
          <div className="flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
            <h1 className="truncate text-title-sm font-semibold tracking-tight text-ink">
              {title}
            </h1>
            {description ? (
              <p className="text-meta text-ink-secondary">{description}</p>
            ) : null}
          </div>
          {actions ? (
            <div className="flex w-full min-w-0 flex-wrap items-center gap-2 md:w-auto md:justify-end">
              {actions}
            </div>
          ) : null}
        </div>
      </header>
      <div
        className={cn(
          "mx-auto w-full max-w-5xl px-4 pb-6 pt-4 md:px-6 md:pb-8 md:pt-5",
          contentClassName,
        )}
      >
        {children}
      </div>
    </div>
  );
}
