import { forwardRef, type ButtonHTMLAttributes } from "react";
import { cn } from "@/lib/utils";

/**
 * Controlled external-link trigger (R08 pointer cursor whitelist).
 * Routes clicks through the Go host `openExternalLink` gate rather than navigable `<a href>`.
 */
export const ExternalLink = forwardRef<
  HTMLButtonElement,
  ButtonHTMLAttributes<HTMLButtonElement>
>(function ExternalLink({ className, type = "button", ...props }, ref) {
  return (
    <button
      ref={ref}
      type={type}
      className={cn(
        "inline cursor-pointer rounded-xs p-0 text-left text-accent-strong underline decoration-accent-strong/40 underline-offset-2 transition-colors duration-[var(--dur-fast)] hover:decoration-accent-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
});
