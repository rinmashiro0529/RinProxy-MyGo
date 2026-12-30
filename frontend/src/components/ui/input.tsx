import type { ComponentPropsWithRef, HTMLInputTypeAttribute } from "react";
import { cn } from "@/lib/utils";

/**
 * Security invariant (CONTRACTS.md §1 & INV-038):
 * Main renderer strictly forbids password and file inputs; secrets and images
 * enter exclusively through host-native OS dialogs.
 */
export type SafeInputType = Exclude<HTMLInputTypeAttribute, "password" | "file">;

export interface InputProps
  extends Omit<ComponentPropsWithRef<"input">, "type" | "size"> {
  type?: SafeInputType;
  uiSize?: "sm" | "md" | "lg";
}

const INPUT_SIZE_CLASS = {
  sm: "h-7 px-2.5 text-meta",
  md: "h-8 px-3 text-control",
  lg: "h-10 px-3.5 text-body",
} as const;

/**
 * Standard single-element native `<input>` primitive.
 * Renders zero wrapper or hidden `<input>` nodes to preserve `ConnectionConfigForm` DOM contracts.
 */
export function Input({
  className,
  type = "text",
  uiSize = "md",
  ...props
}: InputProps) {
  return (
    <input
      type={type}
      className={cn(
        "w-full rounded-sm border border-line bg-elevated text-ink placeholder:text-ink-faint transition-[border-color,box-shadow,background-color] duration-[var(--dur-fast)] hover:border-line-strong focus-visible:border-accent focus-visible:ring-3 focus-visible:ring-accent-soft focus-visible:outline-none disabled:cursor-not-allowed disabled:border-line disabled:bg-subtle disabled:text-ink-faint",
        INPUT_SIZE_CLASS[uiSize],
        className,
      )}
      {...props}
    />
  );
}
