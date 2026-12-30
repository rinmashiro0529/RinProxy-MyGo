import { motion } from "motion/react";
import type { ReactNode } from "react";
import { PILL_TRANSITION } from "@/lib/motion-tokens";
import { cn } from "@/lib/utils";

export interface SegmentedOption<T extends string> {
  readonly value: T;
  readonly label: ReactNode;
  readonly count?: number;
  readonly disabled?: boolean;
}

export interface SegmentedControlProps<T extends string> {
  options: readonly SegmentedOption<T>[];
  value: T;
  onValueChange: (value: T) => void;
  layoutId: string;
  ariaLabel: string;
  size?: "sm" | "md";
  className?: string;
}

export function SegmentedControl<T extends string>({
  options,
  value,
  onValueChange,
  layoutId,
  ariaLabel,
  size = "sm",
  className,
}: SegmentedControlProps<T>) {
  return (
    <div
      role="group"
      aria-label={ariaLabel}
      className={cn(
        "inline-flex flex-wrap items-center gap-0.5 rounded-full border border-line bg-subtle p-0.5",
        className,
      )}
    >
      {options.map((opt) => {
        const active = opt.value === value;
        const stringLabel = typeof opt.label === "string" ? opt.label : undefined;
        return (
          <button
            key={opt.value}
            type="button"
            disabled={opt.disabled}
            aria-pressed={active}
            onClick={() => onValueChange(opt.value)}
            className={cn(
              "relative inline-flex items-center justify-center gap-1.5 rounded-full font-medium whitespace-nowrap transition-colors duration-[var(--dur-fast)] ease-[var(--ease-snappy)] select-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:pointer-events-none disabled:opacity-45",
              size === "sm"
                ? "px-2.5 py-1 text-meta"
                : "px-3.5 py-1.5 text-control",
              active ? "text-ink font-semibold" : "text-ink-secondary hover:text-ink",
            )}
          >
            {active ? (
              <motion.span
                layoutId={layoutId}
                transition={PILL_TRANSITION}
                className="pointer-events-none absolute inset-0 rounded-full border border-line-strong bg-elevated shadow-raised"
              />
            ) : null}
            <span className="relative z-10 inline-flex items-center gap-1.5">
              <span
                data-label={stringLabel}
                className={cn(
                  "inline-flex flex-col items-center justify-center",
                  stringLabel !== undefined &&
                    "after:invisible after:block after:h-0 after:overflow-hidden after:font-semibold after:content-[attr(data-label)]",
                )}
              >
                <span className="inline-flex items-center gap-1.5">{opt.label}</span>
              </span>
              {typeof opt.count === "number" ? (
                <span
                  className={cn(
                    "text-caption metric-num",
                    active ? "text-ink" : "text-ink-muted",
                  )}
                >
                  {opt.count}
                </span>
              ) : null}
            </span>
          </button>
        );
      })}
    </div>
  );
}
