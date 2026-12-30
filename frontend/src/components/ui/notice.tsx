import { AlertTriangle, Info, ShieldAlert, XCircle } from "lucide-react";
import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "@/lib/utils";

const TONE_CLASS = {
  info: "border-line bg-subtle text-ink-secondary",
  warn: "border-warn-line bg-warn-bg text-warn-ink",
  danger: "border-danger-line bg-danger-bg text-danger-ink",
} as const;

const TONE_ICON = {
  info: Info,
  warn: AlertTriangle,
  danger: XCircle,
} as const;

export type NoticeTone = keyof typeof TONE_CLASS;

export interface NoticeProps extends Omit<HTMLAttributes<HTMLDivElement>, "title"> {
  tone?: NoticeTone;
  title?: ReactNode;
  action?: ReactNode;
  /** Use the shield glyph for credential / storage integrity notices. */
  shield?: boolean;
}

/** Inline status banner (host offline, errors, retained-state notices). */
export function Notice({
  tone = "info",
  title,
  action,
  shield = false,
  className,
  children,
  ...props
}: NoticeProps) {
  const Icon = shield ? ShieldAlert : TONE_ICON[tone];
  return (
    <div
      className={cn(
        "flex flex-col gap-2 rounded-md border px-3.5 py-2.5 text-meta sm:flex-row sm:items-center sm:justify-between",
        TONE_CLASS[tone],
        className,
      )}
      {...props}
    >
      <div className="flex min-w-0 items-start gap-2">
        <Icon className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <div className="min-w-0 space-y-0.5">
          {title ? <div className="font-semibold">{title}</div> : null}
          {children ? <div className="leading-relaxed">{children}</div> : null}
        </div>
      </div>
      {action ? <div className="shrink-0">{action}</div> : null}
    </div>
  );
}
