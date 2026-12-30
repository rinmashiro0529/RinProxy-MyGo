import brandMarkUrl from "@/assets/brand-mark.svg";
import { cn } from "@/lib/utils";

/** Placeholder monochrome monogram (bundled locally); the formal logo is supplied later. */
export function BrandMark({ className }: { className?: string }) {
  return (
    <img
      src={brandMarkUrl}
      alt=""
      aria-hidden="true"
      draggable={false}
      data-testid="brand-mark"
      className={cn("h-9 w-9 shrink-0 select-none", className)}
    />
  );
}
