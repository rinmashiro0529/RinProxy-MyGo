import type { HTMLAttributes } from "react";
import { renderProviderSprite } from "@/components/icons/provider-sprites";
import {
  formatProviderDisplayName,
  getProviderFallbackMonogram,
  type ProviderBrand,
  resolveProviderBrand,
} from "@/lib/provider-meta";
import { cn } from "@/lib/utils";

export {
  formatProviderDisplayName,
  type ProviderBrand,
  resolveProviderBrand,
};

export interface ProviderIconProps extends HTMLAttributes<HTMLSpanElement> {
  provider?: string | null;
  modelId?: string | null;
  size?: "xs" | "sm" | "md" | "lg";
  variant?: "badge" | "bare";
}

const BADGE_SIZE_CLASS = {
  xs: "h-4 w-4 rounded-xs",
  sm: "h-5 w-5 rounded-xs",
  md: "h-7 w-7 rounded-sm",
  lg: "h-8 w-8 rounded-sm",
} as const;

const BADGE_GLYPH_CLASS = {
  xs: "h-2.5 w-2.5",
  sm: "h-3.5 w-3.5",
  md: "h-4 w-4",
  lg: "h-4.5 w-4.5",
} as const;

const BARE_GLYPH_CLASS = {
  xs: "h-3.5 w-3.5",
  sm: "h-4 w-4",
  md: "h-4.5 w-4.5",
  lg: "h-5 w-5",
} as const;

export function ProviderIcon({
  provider,
  modelId,
  size = "md",
  variant = "badge",
  className,
  ...props
}: ProviderIconProps) {
  const brand = resolveProviderBrand(provider, modelId);
  const fallbackMonogram =
    brand === "unknown" ? getProviderFallbackMonogram(provider, modelId) : null;
  const ariaLabel = props["aria-label"];

  if (variant === "bare") {
    return (
      <span
        data-provider={brand}
        role={ariaLabel ? "img" : undefined}
        aria-hidden={ariaLabel ? undefined : true}
        className={cn(
          "inline-flex shrink-0 items-center justify-center text-ink-secondary select-none",
          className,
        )}
        {...props}
      >
        {renderProviderSprite(brand, BARE_GLYPH_CLASS[size], fallbackMonogram)}
      </span>
    );
  }

  return (
    <span
      data-provider={brand}
      role={ariaLabel ? "img" : undefined}
      aria-hidden={ariaLabel ? undefined : true}
      className={cn(
        "inline-flex shrink-0 items-center justify-center border border-line bg-subtle text-ink select-none",
        brand === "unknown" && "text-ink-secondary",
        BADGE_SIZE_CLASS[size],
        className,
      )}
      {...props}
    >
      {renderProviderSprite(brand, BADGE_GLYPH_CLASS[size], fallbackMonogram)}
    </span>
  );
}
