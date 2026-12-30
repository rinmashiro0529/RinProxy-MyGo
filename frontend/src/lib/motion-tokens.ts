import type { Transition } from "motion/react";

/**
 * Design System 2.0 five-layer desktop motion physics:
 * - Zero-overshoot primary easing (`EASE_SNAPPY`) for all regular state & layout transitions.
 * - Fast exit easing (`EASE_EXIT`) at 65%-70% of enter duration.
 * - Critically damped `SPRING_DRAG` strictly reserved for direct pointer drag gestures.
 */
export const EASE_SNAPPY = [0.19, 1, 0.22, 1] as const;
export const EASE_EXIT = [0.4, 0, 1, 1] as const;
export const EASE_IN_OUT = [0.65, 0, 0.35, 1] as const;

/** Compatibility aliases mapped onto the zero-overshoot snappy/exit curves. */
export const EASE_OUT_QUINT = EASE_SNAPPY;
export const EASE_IN = EASE_EXIT;

export const DURATION_MS = {
  instant: 80,
  fast: 140,
  base: 180,
  layout: 220,
  exit: 100,
} as const;

export const DURATION = {
  instant: DURATION_MS.instant / 1000,
  fast: DURATION_MS.fast / 1000,
  base: DURATION_MS.base / 1000,
  layout: DURATION_MS.layout / 1000,
  slow: DURATION_MS.layout / 1000,
  exit: DURATION_MS.exit / 1000,
} as const;

/** Critically damped zero-overshoot spring, strictly reserved for pointer drag gestures. */
export const SPRING_DRAG = {
  type: "spring",
  stiffness: 520,
  damping: 46,
  mass: 0.8,
} as const satisfies Transition;

export const PILL_TRANSITION: Transition = {
  duration: DURATION.fast,
  ease: EASE_SNAPPY,
};

export const LAYOUT_TRANSITION: Transition = {
  duration: DURATION.layout,
  ease: EASE_SNAPPY,
};

export const WORKSPACE_ENTER_TRANSITION: Transition = {
  duration: DURATION.fast,
  ease: EASE_SNAPPY,
};

export const PANEL_EXIT_TRANSITION: Transition = {
  duration: DURATION.exit,
  ease: EASE_EXIT,
};
