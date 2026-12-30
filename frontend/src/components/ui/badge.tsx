import { cva, type VariantProps } from "class-variance-authority";
import type { HTMLAttributes } from "react";
import { cn } from "@/lib/utils";

const badgeVariants = cva(
  "inline-flex items-center gap-1 rounded-xs border px-1.5 py-px text-meta font-medium whitespace-nowrap metric-num",
  {
    variants: {
      tone: {
        neutral: "bg-neutral-bg text-neutral-ink border-neutral-line",
        accent: "bg-raised text-ink border-line-strong",
        ok: "bg-ok-bg text-ok-ink border-ok-line",
        active: "bg-active-bg text-active-ink border-active-line",
        cooldown: "bg-cooldown-bg text-cooldown-ink border-cooldown-line",
        warn: "bg-warn-bg text-warn-ink border-warn-line",
        danger: "bg-danger-bg text-danger-ink border-danger-line",
        outline: "bg-transparent text-ink-secondary border-line",
      },
    },
    defaultVariants: {
      tone: "neutral",
    },
  },
);

export interface BadgeProps
  extends HTMLAttributes<HTMLSpanElement>,
    VariantProps<typeof badgeVariants> {}

export function Badge({ className, tone, ...props }: BadgeProps) {
  return <span className={cn(badgeVariants({ tone, className }))} {...props} />;
}
