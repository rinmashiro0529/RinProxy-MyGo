import * as TooltipPrimitive from "@radix-ui/react-tooltip";
import {
  type ComponentPropsWithoutRef,
  createContext,
  useContext,
} from "react";
import { cn } from "@/lib/utils";

const TooltipProviderPresenceContext = createContext(false);

export function TooltipProvider({
  delayDuration = 400,
  skipDelayDuration = 250,
  children,
  ...props
}: ComponentPropsWithoutRef<typeof TooltipPrimitive.Provider>) {
  return (
    <TooltipProviderPresenceContext.Provider value={true}>
      <TooltipPrimitive.Provider
        delayDuration={delayDuration}
        skipDelayDuration={skipDelayDuration}
        {...props}
      >
        {children}
      </TooltipPrimitive.Provider>
    </TooltipProviderPresenceContext.Provider>
  );
}

export const TooltipTrigger = TooltipPrimitive.Trigger;

export function Tooltip({
  delayDuration,
  ...props
}: ComponentPropsWithoutRef<typeof TooltipPrimitive.Root>) {
  const hasAncestorProvider = useContext(TooltipProviderPresenceContext);
  if (hasAncestorProvider) {
    return <TooltipPrimitive.Root delayDuration={delayDuration} {...props} />;
  }
  return (
    <TooltipProvider delayDuration={delayDuration ?? 400}>
      <TooltipPrimitive.Root delayDuration={delayDuration} {...props} />
    </TooltipProvider>
  );
}

export function TooltipContent({
  className,
  sideOffset = 6,
  ...props
}: ComponentPropsWithoutRef<typeof TooltipPrimitive.Content>) {
  return (
    <TooltipPrimitive.Portal>
      <TooltipPrimitive.Content
        sideOffset={sideOffset}
        className={cn(
          "ui-pop-motion z-50 max-w-xs rounded-xs border border-line bg-elevated px-2.5 py-1 text-meta text-ink shadow-overlay",
          className,
        )}
        {...props}
      />
    </TooltipPrimitive.Portal>
  );
}
