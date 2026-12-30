import type { ComponentPropsWithRef } from "react";
import { cn } from "@/lib/utils";

export interface TextareaProps extends ComponentPropsWithRef<"textarea"> {}

export function Textarea({ className, ...props }: TextareaProps) {
  return (
    <textarea
      className={cn(
        "flex min-h-20 w-full rounded-sm border border-line bg-elevated px-3 py-2 text-body text-ink placeholder:text-ink-faint transition-[border-color,box-shadow,background-color] duration-[var(--dur-fast)] hover:border-line-strong focus-visible:border-accent focus-visible:ring-3 focus-visible:ring-accent-soft focus-visible:outline-none disabled:cursor-not-allowed disabled:border-line disabled:bg-subtle disabled:text-ink-faint",
        className,
      )}
      {...props}
    />
  );
}
