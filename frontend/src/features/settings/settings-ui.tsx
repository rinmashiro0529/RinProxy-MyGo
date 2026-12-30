import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

export interface SettingsCardProps {
  title: ReactNode;
  description?: ReactNode;
  action?: ReactNode;
  children?: ReactNode;
  tone?: "default" | "danger";
  className?: string;
  "data-testid"?: string;
}

/** One titled group inside a settings section. */
export function SettingsCard({
  title,
  description,
  action,
  children,
  tone = "default",
  className,
  "data-testid": testId,
}: SettingsCardProps) {
  return (
    <section
      data-testid={testId}
      className={cn(
        "space-y-3.5 rounded-lg border bg-surface p-4 shadow-raised sm:p-5",
        tone === "danger" ? "border-danger-line" : "border-line",
        className,
      )}
    >
      <div className="flex flex-wrap items-start justify-between gap-2.5">
        <div className="min-w-0">
          <h2
            className={cn(
              "text-body font-semibold tracking-tight",
              tone === "danger" ? "text-danger-ink" : "text-ink",
            )}
          >
            {title}
          </h2>
          {description ? <p className="mt-0.5 text-meta text-ink-muted">{description}</p> : null}
        </div>
        {action ? <div className="flex shrink-0 items-center gap-2">{action}</div> : null}
      </div>
      {children}
    </section>
  );
}

/** Label + description on the left, a control (switch, segmented, button) on the right. */
export function SettingRow({
  label,
  description,
  control,
  className,
}: {
  label: ReactNode;
  description?: ReactNode;
  control: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex flex-wrap items-center justify-between gap-3 py-1.5", className)}>
      <div className="min-w-0 space-y-0.5">
        <div className="text-control font-medium text-ink">{label}</div>
        {description ? <div className="text-meta text-ink-muted">{description}</div> : null}
      </div>
      <div className="shrink-0">{control}</div>
    </div>
  );
}

/** Single-layer key / value rows inside `SettingsCard` (no nested card border). */
export function StatusList({ children }: { children: ReactNode }) {
  return (
    <dl className="divide-y divide-line border-t border-line-hairline text-control">
      {children}
    </dl>
  );
}

export function StatusItem({
  label,
  children,
  "data-testid": testId,
}: {
  label: ReactNode;
  children: ReactNode;
  "data-testid"?: string;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 py-2.5 last:pb-0.5">
      <dt className="text-ink-secondary">{label}</dt>
      <dd data-testid={testId} className="min-w-0 break-all text-right font-medium text-ink">
        {children}
      </dd>
    </div>
  );
}
