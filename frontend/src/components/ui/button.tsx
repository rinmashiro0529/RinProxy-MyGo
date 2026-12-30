import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import type { ButtonHTMLAttributes } from "react";
import { cn } from "@/lib/utils";

export const buttonVariants = cva(
  "inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-sm text-control font-medium select-none transition-[transform,background-color,border-color,color,box-shadow] duration-[var(--dur-fast)] active:scale-[0.98] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring focus-visible:ring-offset-1 focus-visible:ring-offset-canvas disabled:pointer-events-none disabled:bg-subtle disabled:text-ink-faint disabled:border-transparent disabled:shadow-none disabled:opacity-100",
  {
    variants: {
      variant: {
        primary:
          "bg-accent-fill text-accent-fill-ink font-semibold shadow-raised hover:bg-accent-fill-hover",
        secondary:
          "bg-surface text-ink border border-line shadow-raised hover:bg-hover hover:border-line-strong",
        outline:
          "bg-transparent text-ink border border-line hover:bg-subtle hover:border-line-strong",
        ghost: "text-ink-secondary hover:bg-subtle hover:text-ink",
        danger:
          "bg-danger-ink text-canvas font-semibold shadow-raised hover:opacity-90",
        "danger-outline":
          "bg-transparent text-danger-ink border border-danger-line hover:bg-danger-bg",
      },
      size: {
        xs: "h-6 rounded-xs px-2 text-meta",
        sm: "h-7 px-2.5 text-meta",
        md: "h-8 px-3",
        lg: "h-10 px-4 text-body",
        "icon-sm": "h-7 w-7 p-0",
        icon: "h-8 w-8 p-0",
      },
    },
    defaultVariants: {
      variant: "secondary",
      size: "md",
    },
  },
);

export interface ButtonProps
  extends ButtonHTMLAttributes<HTMLButtonElement>,
    VariantProps<typeof buttonVariants> {
  asChild?: boolean;
}

export function Button({
  className,
  variant,
  size,
  asChild = false,
  type = "button",
  ...props
}: ButtonProps) {
  const Comp = asChild ? Slot : "button";
  return (
    <Comp
      type={asChild ? undefined : type}
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    />
  );
}
