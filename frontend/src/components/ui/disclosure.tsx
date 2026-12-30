import { ChevronRight } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { CollapseGrid } from "@/components/ui/collapse-grid";
import { cn } from "@/lib/utils";

export interface DisclosureProps {
  title: ReactNode;
  subtitle?: ReactNode;
  badge?: ReactNode;
  defaultOpen?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  unmountOnExit?: boolean;
  onSettled?: (open: boolean) => void;
  children: ReactNode;
  className?: string;
  contentClassName?: string;
  "data-testid"?: string;
}

export function Disclosure({
  title,
  subtitle,
  badge,
  defaultOpen = false,
  open: controlledOpen,
  onOpenChange,
  unmountOnExit,
  onSettled,
  children,
  className,
  contentClassName,
  "data-testid": dataTestId,
}: DisclosureProps) {
  const [uncontrolledOpen, setUncontrolledOpen] = useState(defaultOpen);
  const contentId = useId();
  const isOpen = controlledOpen ?? uncontrolledOpen;

  const handleToggle = () => {
    const next = !isOpen;
    if (controlledOpen === undefined) {
      setUncontrolledOpen(next);
    }
    onOpenChange?.(next);
  };

  return (
    <div
      data-testid={dataTestId}
      className={cn(
        "rounded-md border border-line bg-subtle/65 transition-colors",
        className,
      )}
    >
      <button
        type="button"
        aria-expanded={isOpen}
        aria-controls={contentId}
        onClick={handleToggle}
        className="flex w-full items-center justify-between gap-3 rounded-md px-3.5 py-2.5 text-left text-control select-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
      >
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2 font-medium text-ink">
            <span>{title}</span>
            {badge}
          </div>
          {subtitle ? (
            <div className="mt-0.5 text-meta text-ink-muted">{subtitle}</div>
          ) : null}
        </div>
        <ChevronRight
          className={cn(
            "h-4 w-4 shrink-0 text-ink-muted transition-transform duration-[var(--dur-fast)] ease-[var(--ease-snappy)]",
            isOpen && "rotate-90 text-ink",
          )}
          aria-hidden="true"
        />
      </button>

      <CollapseGrid
        id={contentId}
        open={isOpen}
        unmountOnExit={unmountOnExit}
        onSettled={onSettled}
      >
        <div
          className={cn(
            "border-t border-line px-3.5 py-3 text-control text-ink-secondary",
            contentClassName,
          )}
        >
          {children}
        </div>
      </CollapseGrid>
    </div>
  );
}
