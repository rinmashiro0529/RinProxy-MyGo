import {
  AlertTriangle,
  Clock,
  ShieldAlert,
  ZapOff,
} from "lucide-react";
import { motion, useReducedMotion } from "motion/react";
import { type ReactNode, useEffect, useState } from "react";
import { EASE_IN_OUT, EASE_SNAPPY } from "@/lib/motion-tokens";
import { cn } from "@/lib/utils";
import type { QuietRuntimeStatus } from "./inspector-types";

export function formatCooldownCountdown(
  cooldownUntil: string | null | undefined,
  nowMs: number,
): string {
  if (!cooldownUntil) {
    return "等待恢复";
  }
  const targetMs = Date.parse(cooldownUntil);
  if (!Number.isFinite(targetMs)) {
    return "等待恢复";
  }
  const remainingSec = Math.max(0, Math.ceil((targetMs - nowMs) / 1000));
  if (remainingSec <= 0) {
    return "00:00";
  }
  const hours = Math.floor(remainingSec / 3600);
  const mins = Math.floor((remainingSec % 3600) / 60);
  const secs = remainingSec % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  return hours > 0
    ? `${pad(hours)}:${pad(mins)}:${pad(secs)}`
    : `${pad(mins)}:${pad(secs)}`;
}

/**
 * 1Hz `tabular-nums` cooldown countdown expression (Anti-Christmas-Tree discipline:
 * elapsed time is conveyed purely via calm 1Hz ticking digits, never spinning icons).
 */
export function CooldownCountdown({
  cooldownUntil,
  prefix = "限流恢复 ",
  className,
}: {
  cooldownUntil?: string | null;
  prefix?: string;
  className?: string;
}) {
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    if (!cooldownUntil) {
      return;
    }
    const targetMs = Date.parse(cooldownUntil);
    if (!Number.isFinite(targetMs) || targetMs <= Date.now()) {
      return;
    }
    const timer = window.setInterval(() => {
      const nextNow = Date.now();
      setNowMs(nextNow);
      if (nextNow >= targetMs) {
        window.clearInterval(timer);
      }
    }, 1000);
    return () => window.clearInterval(timer);
  }, [cooldownUntil]);

  return (
    <span
      data-countdown="true"
      className={cn("metric-num tabular-nums", className)}
    >
      {prefix}
      {formatCooldownCountdown(cooldownUntil, nowMs)}
    </span>
  );
}

const DEFAULT_STATUS_LABELS: Readonly<Record<QuietRuntimeStatus, string>> = {
  healthy: "正常",
  streaming: "处理中",
  cooldown: "限流等待",
  degraded: "部分受限",
  pending: "状态同步中",
  circuit_open: "暂停调用",
  fatal: "异常",
};

export interface QuietStatusIndicatorProps {
  readonly status: QuietRuntimeStatus;
  readonly label?: string;
  readonly cooldownUntil?: string | null;
  /** True only on initial transition into `circuit_open` (one-shot 260ms ±3px shake). */
  readonly justTripped?: boolean;
  readonly className?: string;
}

/**
 * Anti-Christmas-Tree quiet status badge obeying Design System 2.0 & R11:
 * - `healthy`: 100% static emerald dot (zero ping/pulse)
 * - `streaming`: gentle 1.2s opacity-only breathing blue dot
 * - `cooldown`: static indigo-violet clock icon + 1Hz tabular-nums countdown
 * - `circuit_open`: one-shot 260ms ±3px horizontal micro-shake on initial transition only
 */
export function QuietStatusIndicator({
  status,
  label,
  cooldownUntil,
  justTripped = false,
  className,
}: QuietStatusIndicatorProps) {
  const prefersReducedMotion = useReducedMotion();
  const displayLabel = label ?? DEFAULT_STATUS_LABELS[status];

  if (status === "healthy") {
    return (
      <span
        data-status-state="healthy"
        data-status-motion="static"
        className={cn(
          "inline-flex items-center gap-1.5 rounded-xs border border-ok-line bg-ok-bg px-1.5 py-px text-meta font-medium text-ok-ink whitespace-nowrap",
          className,
        )}
      >
        <span
          className="h-2 w-2 shrink-0 rounded-full bg-ok-ink"
          aria-hidden="true"
        />
        <span>{displayLabel}</span>
      </span>
    );
  }

  if (status === "streaming") {
    return (
      <span
        data-status-state="streaming"
        data-status-motion="streaming-breathe"
        className={cn(
          "inline-flex items-center gap-1.5 rounded-xs border border-active-line bg-active-bg px-1.5 py-px text-meta font-medium text-active-ink whitespace-nowrap",
          className,
        )}
      >
        <motion.span
          aria-hidden="true"
          animate={prefersReducedMotion ? undefined : { opacity: [1, 0.4, 1] }}
          transition={{ duration: 1.2, repeat: Infinity, ease: EASE_IN_OUT }}
          className="h-2 w-2 shrink-0 rounded-full bg-active-ink"
        />
        <span>{displayLabel}</span>
      </span>
    );
  }

  if (status === "cooldown") {
    return (
      <span
        data-status-state="cooldown"
        data-status-motion="static-countdown"
        className={cn(
          "inline-flex items-center gap-1.5 rounded-xs border border-cooldown-line bg-cooldown-bg px-1.5 py-px text-meta font-medium text-cooldown-ink whitespace-nowrap",
          className,
        )}
      >
        <Clock className="h-3 w-3 shrink-0" aria-hidden="true" />
        {cooldownUntil ? (
          <CooldownCountdown
            cooldownUntil={cooldownUntil}
            prefix={label ? `${label} ` : "限流恢复 "}
          />
        ) : (
          <span>{displayLabel}</span>
        )}
      </span>
    );
  }

  if (status === "pending") {
    return (
      <span
        data-status-state="pending"
        data-status-motion="static"
        className={cn(
          "inline-flex items-center gap-1.5 rounded-xs border border-neutral-line bg-neutral-bg px-1.5 py-px text-meta font-medium text-neutral-ink whitespace-nowrap",
          className,
        )}
      >
        <span
          className="h-2 w-2 shrink-0 rounded-full bg-neutral-ink"
          aria-hidden="true"
        />
        <span>{displayLabel}</span>
      </span>
    );
  }

  if (status === "degraded") {
    return (
      <span
        data-status-state="degraded"
        data-status-motion="static"
        className={cn(
          "inline-flex items-center gap-1.5 rounded-xs border border-warn-line bg-warn-bg px-1.5 py-px text-meta font-medium text-warn-ink whitespace-nowrap",
          className,
        )}
      >
        <AlertTriangle className="h-3 w-3 shrink-0" aria-hidden="true" />
        <span>{displayLabel}</span>
      </span>
    );
  }

  const shouldShake = status === "circuit_open" && justTripped && !prefersReducedMotion;
  const Icon = status === "circuit_open" ? ZapOff : ShieldAlert;

  return (
    <motion.span
      data-status-state={status}
      data-status-motion={shouldShake ? "circuit-open-shake" : "static"}
      initial={false}
      animate={shouldShake ? { x: [0, -3, 3, -2, 2, 0] } : { x: 0 }}
      transition={{ duration: 0.26, ease: EASE_SNAPPY }}
      className={cn(
        "inline-flex items-center gap-1.5 rounded-xs border border-danger-line bg-danger-bg px-1.5 py-px text-meta font-medium text-danger-ink whitespace-nowrap",
        className,
      )}
    >
      <Icon className="h-3 w-3 shrink-0" aria-hidden="true" />
      <span>{displayLabel}</span>
    </motion.span>
  );
}

/**
 * One-shot 1.8s subtle emerald highlight wrapper for `Change Plan` `runtime_verified`,
 * settling cleanly to static neutral surface without looping.
 */
export function VerifiedFlashContainer({
  justVerified = false,
  className,
  children,
}: {
  justVerified?: boolean;
  className?: string;
  children: ReactNode;
}) {
  const prefersReducedMotion = useReducedMotion();
  return (
    <motion.div
      data-verified-flash={justVerified ? "active" : "static"}
      initial={
        justVerified && !prefersReducedMotion
          ? { opacity: 0.88 }
          : false
      }
      animate={{ opacity: 1 }}
      transition={{ duration: 1.8, ease: EASE_SNAPPY }}
      className={cn(
        "rounded-md border px-3.5 py-3",
        justVerified
          ? "border-ok-line bg-ok-bg"
          : "border-line bg-surface",
        className,
      )}
    >
      {children}
    </motion.div>
  );
}

export interface PaceCursorBarProps {
  readonly label?: string;
  readonly usedFraction: number | null;
  readonly elapsedFraction: number | null;
  readonly paceDeltaFraction: number | null;
  readonly className?: string;
}

/**
 * Quota utilization bar overlaid with a crisp `2px` time-cursor tick representing
 * linear window elapsed progress (`elapsedFraction`) and exact `PaceDeltaFraction`.
 * Never fabricates `0` when telemetry is null.
 */
export function PaceCursorBar({
  label,
  usedFraction,
  elapsedFraction,
  paceDeltaFraction,
  className,
}: PaceCursorBarProps) {
  const hasUsed =
    usedFraction !== null && Number.isFinite(usedFraction) && usedFraction >= 0;
  const usedPct = hasUsed ? Math.min(100, Math.max(0, usedFraction * 100)) : null;

  const hasElapsed =
    elapsedFraction !== null &&
    Number.isFinite(elapsedFraction) &&
    elapsedFraction >= 0;
  const elapsedPct = hasElapsed
    ? Math.min(100, Math.max(0, elapsedFraction * 100))
    : null;

  const hasDelta =
    paceDeltaFraction !== null && Number.isFinite(paceDeltaFraction);
  const deltaPct = hasDelta ? paceDeltaFraction * 100 : null;
  const deltaTone =
    deltaPct === null
      ? "text-ink-muted"
      : deltaPct > 10
        ? "text-danger-ink"
        : deltaPct > 0
          ? "text-warn-ink"
          : "text-ok-ink";

  const deltaLabel =
    deltaPct === null
      ? "速率未知"
      : `${deltaPct > 0 ? "+" : ""}${deltaPct.toFixed(1)}% ${deltaPct > 10 ? "过快" : deltaPct > 0 ? "偏快" : "充裕"}`;

  const fillTone =
    usedPct !== null && usedPct >= 100
      ? "bg-danger-ink"
      : usedPct !== null && usedPct >= 80
        ? "bg-warn-bar"
        : "bg-meter-normal";

  return (
    <div data-pace-cursor-bar="true" className={cn("space-y-1", className)}>
      <div className="flex items-center justify-between gap-2 text-meta metric-num">
        <span className="truncate text-ink-secondary">
          {label ?? "用量进度与时间对比"}
        </span>
        <span className={cn("shrink-0 font-medium", deltaTone)}>
          {usedPct !== null ? `${usedPct.toFixed(0)}% 已用 · ` : "用量未知 · "}
          {deltaLabel}
        </span>
      </div>

      <div className="relative h-2 w-full rounded-full bg-subtle">
        {usedPct !== null ? (
          <div
            className={cn(
              "h-full rounded-full transition-[width] duration-[var(--dur-base)] ease-[var(--ease-snappy)]",
              fillTone,
            )}
            style={{ width: `${usedPct}%` }}
          />
        ) : (
          <div
            aria-hidden="true"
            className="h-full w-full rounded-full border border-dashed border-line-strong"
          />
        )}

        {elapsedPct !== null ? (
          <div
            data-testid="pace-time-cursor"
            title={`时间进度 ${elapsedPct.toFixed(0)}%`}
            aria-hidden="true"
            style={{ left: `calc(${elapsedPct}% - 1px)` }}
            className="pointer-events-none absolute -top-0.5 -bottom-0.5 w-0.5 rounded-full bg-ink"
          />
        ) : null}
      </div>
    </div>
  );
}
