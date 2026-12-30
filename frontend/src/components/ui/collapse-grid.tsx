import {
  type ReactNode,
  type TransitionEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { cn } from "@/lib/utils";

const COLLAPSE_SETTLE_FALLBACK_MS = 220;

export interface CollapseGridProps {
  open: boolean;
  id?: string;
  className?: string;
  innerClassName?: string;
  unmountOnExit?: boolean;
  onSettled?: (open: boolean) => void;
  "data-testid"?: string;
  children: ReactNode;
}

/**
 * Zero-jitter CSS grid height collapse primitive (`grid-template-rows: 1fr <-> 0fr`,
 * `200ms var(--ease-snappy)` + inner `min-h-0 overflow-hidden` + opacity fade).
 * Replaces abrupt `{open && <motion.div />}` unmounts in disclosures and expandable rows.
 */
export function CollapseGrid({
  open,
  id,
  className,
  innerClassName,
  unmountOnExit = false,
  onSettled,
  "data-testid": dataTestId,
  children,
}: CollapseGridProps) {
  const [mounted, setMounted] = useState(() => (unmountOnExit ? open : true));
  const prevOpenRef = useRef(open);
  const pendingOpenRef = useRef<boolean | null>(null);
  const timerRef = useRef<number | null>(null);
  const onSettledRef = useRef(onSettled);
  const unmountOnExitRef = useRef(unmountOnExit);

  useEffect(() => {
    onSettledRef.current = onSettled;
    unmountOnExitRef.current = unmountOnExit;
  }, [onSettled, unmountOnExit]);

  const settle = useCallback(() => {
    const targetOpen = pendingOpenRef.current;
    if (targetOpen === null) {
      return;
    }
    pendingOpenRef.current = null;
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    if (!targetOpen && unmountOnExitRef.current) {
      setMounted(false);
    }
    onSettledRef.current?.(targetOpen);
  }, []);

  useEffect(() => {
    if (prevOpenRef.current === open) {
      return;
    }
    prevOpenRef.current = open;
    if (open) {
      setMounted(true);
    }
    pendingOpenRef.current = open;
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
    }
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      settle();
    }, COLLAPSE_SETTLE_FALLBACK_MS);

    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      pendingOpenRef.current = null;
    };
  }, [open, settle]);

  useEffect(() => {
    if (!unmountOnExit) {
      setMounted(true);
    } else if (!prevOpenRef.current && pendingOpenRef.current === null) {
      setMounted(false);
    }
  }, [unmountOnExit]);

  const handleTransitionEnd = (event: TransitionEvent<HTMLDivElement>) => {
    if (
      event.target !== event.currentTarget ||
      event.propertyName !== "grid-template-rows"
    ) {
      return;
    }
    settle();
  };

  const shouldRender = !unmountOnExit || open || mounted;

  return (
    <div
      id={id}
      data-collapse-grid=""
      data-open={open ? "true" : "false"}
      data-testid={dataTestId}
      aria-hidden={!open}
      inert={!open ? true : undefined}
      onTransitionEnd={handleTransitionEnd}
      className={cn("ui-collapse-grid", className)}
    >
      <div className={cn("min-h-0 overflow-hidden", innerClassName)}>
        {shouldRender ? children : null}
      </div>
    </div>
  );
}
