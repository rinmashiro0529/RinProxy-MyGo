import {
  ArrowRight,
  Check,
  CheckCircle2,
  Clock,
  Copy,
  Loader2,
  Lock,
  LockOpen,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  WrapText,
  X,
} from "lucide-react";
import { type HTMLAttributes, type ReactNode, useState } from "react";
import type { Capability, RecentRequest } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Notice } from "@/components/ui/notice";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { formatLocalTimestamp } from "@/lib/formatters";
import { cn } from "@/lib/utils";
import {
  describeAdminError,
  describeWriteOutcome,
  type LastWriteOutcomeRecord,
  useAdminStore,
} from "@/stores/admin-store";

export function hasOmniInspectorDock(): boolean {
  return (
    typeof document !== "undefined" &&
    Boolean(
      document.querySelector(
        '[data-testid="omni-inspector-dock"], [data-testid="app-shell"]',
      ),
    )
  );
}

export interface AdminReadOnlyLockButtonProps {
  readonly compact?: boolean;
  readonly testId?: string;
  readonly className?: string;
}

export function AdminReadOnlyLockButton({
  compact = false,
  testId = "admin-readonly-lock-btn",
  className,
}: AdminReadOnlyLockButtonProps) {
  const readOnlyLock = useAdminStore((s) => s.snapshot.readOnlyLock);
  const isTogglingLock = useAdminStore((s) => s.isTogglingLock);
  const mutating = useAdminStore((s) => s.mutating);
  const setReadOnlyLock = useAdminStore((s) => s.setReadOnlyLock);

  const label = readOnlyLock
    ? compact
      ? "解锁编辑"
      : "只读保护中 · 解锁编辑"
    : compact
      ? "锁定保护"
      : "编辑已解锁 · 锁定保护";

  return (
    <button
      type="button"
      disabled={isTogglingLock || mutating}
      data-testid={testId}
      aria-pressed={readOnlyLock}
      onClick={() => void setReadOnlyLock(!readOnlyLock)}
      title={label}
      className={cn(
        "inline-flex select-none items-center gap-1.5 rounded-sm border font-medium transition-colors duration-[var(--dur-fast)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring disabled:opacity-60",
        compact ? "h-6 px-2 text-caption" : "h-7 px-2.5 text-meta",
        readOnlyLock
          ? "border-neutral-line bg-neutral-bg text-neutral-ink hover:bg-hover/70"
          : "border-warn-line bg-warn-bg text-warn-ink shadow-raised hover:opacity-90",
        className,
      )}
    >
      {readOnlyLock ? (
        <Lock className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      ) : (
        <LockOpen className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      )}
      <span>{label}</span>
    </button>
  );
}

export const PROVIDER_POOL_ORDER = [
  "claude",
  "openai-compatibility",
  "codex",
  "gemini",
  "vertex",
  "xai",
  "meta",
  "interactions",
] as const;

export type ProviderPoolId = (typeof PROVIDER_POOL_ORDER)[number];

export const PROVIDER_POOL_LABELS: Readonly<Record<string, string>> = {
  claude: "Claude",
  "openai-compatibility": "OpenAI-Compat",
  codex: "Codex",
  gemini: "Gemini",
  vertex: "Vertex",
  xai: "xAI",
  meta: "Meta",
  interactions: "Interactions",
};

export function formatPoolLabel(pool: string): string {
  return PROVIDER_POOL_LABELS[pool] ?? (pool || "未知池");
}

/**
 * Centralized inline monospace wrapper so `font-mono` stays strictly bounded
 * in one module (`check-design-tokens.mjs` cap <= 40).
 */
export function MonoText({
  className,
  children,
  ...props
}: HTMLAttributes<HTMLElement>) {
  return (
    <code className={cn("font-mono", className)} {...props}>
      {children}
    </code>
  );
}

export interface MaskedJsonViewerProps {
  json: string;
  redactedCount?: number;
  redactionNote?: string;
  testId?: string;
  bannerTestId?: string;
  className?: string;
}

/**
 * Centralized masked JSON / diagnostic source viewer (2nd and final `font-mono`
 * site in the admin workspace).
 */
export function MaskedJsonViewer({
  json,
  redactedCount,
  redactionNote,
  testId,
  bannerTestId,
  className,
}: MaskedJsonViewerProps) {
  const [copied, setCopied] = useState(false);
  const [wrap, setWrap] = useState(true);

  const safeContent = json?.trim() ? json : "{}";
  const lineCount = safeContent.split("\n").length;

  const handleCopy = async () => {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(safeContent);
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1600);
      }
    } catch {
      setCopied(false);
    }
  };

  const headline =
    typeof redactedCount === "number"
      ? `已自动隐藏 ${redactedCount} 处敏感字段`
      : (redactionNote ?? "已自动隐藏敏感字段");

  return (
    <div className={cn("space-y-2.5", className)}>
      <div
        data-testid={bannerTestId}
        className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-ok-line bg-ok-bg px-3.5 py-2.5 text-meta text-ok-ink"
      >
        <div className="flex min-w-0 items-center gap-2">
          <ShieldCheck className="h-4 w-4 shrink-0" aria-hidden="true" />
          <span className="font-semibold">{headline}</span>
        </div>
        <span className="text-caption opacity-90">
          原始密钥与敏感内容已隐藏
        </span>
      </div>

      <div className="overflow-hidden rounded-md border border-line bg-sunken">
        <div className="flex items-center justify-between gap-2 border-b border-line bg-surface px-3 py-1.5">
          <span className="text-caption font-medium text-ink-muted metric-num">
            脱敏配置 · {lineCount} 行
          </span>
          <div className="flex items-center gap-1.5">
            <Button
              variant="ghost"
              size="xs"
              aria-pressed={wrap}
              onClick={() => setWrap((v) => !v)}
            >
              <WrapText className="h-3 w-3" aria-hidden="true" />
              {wrap ? "自动换行" : "横向滚动"}
            </Button>
            <Button
              variant="outline"
              size="xs"
              data-testid={testId ? `${testId}-copy-btn` : undefined}
              onClick={() => void handleCopy()}
            >
              {copied ? (
                <Check className="h-3 w-3 text-ok-ink" aria-hidden="true" />
              ) : (
                <Copy className="h-3 w-3" aria-hidden="true" />
              )}
              {copied ? "已复制" : "复制脱敏配置"}
            </Button>
          </div>
        </div>
        <pre
          data-testid={testId}
          className={cn(
            "m-0 max-h-96 overflow-auto p-3.5 font-mono text-caption leading-relaxed text-ink",
            wrap ? "whitespace-pre-wrap break-all" : "whitespace-pre",
          )}
        >
          {safeContent}
        </pre>
      </div>
    </div>
  );
}

export function describeCapabilityState(cap: Capability | undefined): {
  label: string;
  tone: "ok" | "warn" | "danger" | "neutral";
} {
  switch (cap) {
    case "supported":
      return { label: "支持", tone: "ok" };
    case "unsupported":
      return { label: "不支持", tone: "warn" };
    case "blocked":
      return { label: "已拦截", tone: "danger" };
    default:
      return { label: "未知", tone: "neutral" };
  }
}

export interface CooldownItem {
  readonly key: string;
  readonly model: string;
  readonly reason: string;
  readonly retryAt: string;
  readonly status: string;
  readonly scope: string;
}

function readStringField(
  obj: Record<string, unknown>,
  ...keys: string[]
): string {
  for (const key of keys) {
    const val = obj[key];
    if (typeof val === "string" && val.trim()) {
      return val.trim();
    }
    if (typeof val === "number" && Number.isFinite(val)) {
      return String(val);
    }
  }
  return "";
}

export function extractCooldownItems(cooldowns: unknown): CooldownItem[] {
  if (!cooldowns) {
    return [];
  }
  if (Array.isArray(cooldowns)) {
    return cooldowns.map((raw, idx) => {
      if (typeof raw === "string") {
        return {
          key: `cd-${idx}`,
          model: raw,
          reason: "",
          retryAt: "",
          status: "",
          scope: "",
        };
      }
      if (raw && typeof raw === "object") {
        const rec = raw as Record<string, unknown>;
        const remSec = rec.remaining_seconds ?? rec.remainingSeconds;
        const retryAt =
          readStringField(
            rec,
            "retry_at",
            "retryAt",
            "next_available_at",
            "nextAvailableAt",
            "expires_at",
            "expiresAt",
            "reset_at",
            "resetAt",
          ) ||
          (typeof remSec === "number" && remSec > 0 ? `${remSec}s` : "");
        return {
          key: `cd-${idx}`,
          model:
            readStringField(rec, "model", "model_id", "model_key", "modelId") ||
            "全局账号冷却",
          reason: readStringField(rec, "reason", "level"),
          retryAt,
          status: readStringField(rec, "http_status", "httpStatus", "status"),
          scope: readStringField(rec, "scope"),
        };
      }
      return {
        key: `cd-${idx}`,
        model: "冷却项",
        reason: "",
        retryAt: "",
        status: "",
        scope: "",
      };
    });
  }
  if (typeof cooldowns === "object") {
    return Object.entries(cooldowns as Record<string, unknown>).map(
      ([modelKey, raw], idx) => {
        if (raw && typeof raw === "object") {
          const rec = raw as Record<string, unknown>;
          const remSec = rec.remaining_seconds ?? rec.remainingSeconds;
          const retryAt =
            readStringField(
              rec,
              "retry_at",
              "retryAt",
              "next_available_at",
              "expires_at",
              "reset_at",
            ) ||
            (typeof remSec === "number" && remSec > 0 ? `${remSec}s` : "");
          return {
            key: `cd-${modelKey}-${idx}`,
            model:
              readStringField(rec, "model", "model_id", "model_key") ||
              modelKey,
            reason: readStringField(rec, "reason", "level"),
            retryAt,
            status: readStringField(rec, "http_status", "status"),
            scope: readStringField(rec, "scope"),
          };
        }
        return {
          key: `cd-${modelKey}-${idx}`,
          model: modelKey,
          reason: typeof raw === "string" ? raw : "",
          retryAt: "",
          status: "",
          scope: "",
        };
      },
    );
  }
  return [];
}

export function formatAdminCountdown(raw: string, nowMs = Date.now()): string {
  const trimmed = raw?.trim() ?? "";
  if (!trimmed) {
    return "—";
  }
  const parsed = Date.parse(trimmed);
  if (!Number.isFinite(parsed)) {
    return trimmed;
  }
  const diffSec = Math.ceil((parsed - nowMs) / 1000);
  if (diffSec <= 0) {
    return "即将恢复";
  }
  if (diffSec < 60) {
    return `${diffSec}s`;
  }
  if (diffSec < 3600) {
    const mins = Math.floor(diffSec / 60);
    const secs = diffSec % 60;
    return secs > 0 ? `${mins}m ${secs}s` : `${mins}m`;
  }
  const hours = Math.floor(diffSec / 3600);
  const mins = Math.floor((diffSec % 3600) / 60);
  return mins > 0 ? `${hours}h ${mins}m` : `${hours}h`;
}

export function formatAdminTimestamp(
  value: string | number | null | undefined,
): string {
  if (value === null || value === undefined || value === "") {
    return "—";
  }
  if (typeof value === "number") {
    if (!Number.isFinite(value) || value <= 0) {
      return "—";
    }
    const ms = value > 1e12 ? value : value * 1000;
    return formatLocalTimestamp(new Date(ms).toISOString());
  }
  const trimmed = value.trim();
  if (!trimmed) {
    return "—";
  }
  if (/^\d+$/.test(trimmed)) {
    const num = Number(trimmed);
    if (Number.isFinite(num) && num > 0) {
      const ms = num > 1e12 ? num : num * 1000;
      return formatLocalTimestamp(new Date(ms).toISOString());
    }
  }
  return formatLocalTimestamp(trimmed);
}

export function formatByteSize(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes) || bytes < 0) {
    return "—";
  }
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  if (bytes < 1024 * 1024) {
    return `${(bytes / 1024).toFixed(1)} KB`;
  }
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export function maskEmailForDisplay(
  email: string,
  accountMasked: string,
  showFull: boolean,
): string {
  const cleanEmail = email?.trim() ?? "";
  const cleanMasked = accountMasked?.trim() ?? "";
  if (showFull) {
    return cleanEmail || cleanMasked || "—";
  }
  if (cleanEmail) {
    const atIdx = cleanEmail.indexOf("@");
    if (atIdx > 1) {
      const prefix = cleanEmail.slice(0, Math.min(2, atIdx));
      const domain = cleanEmail.slice(atIdx);
      return `${prefix}•••${domain}`;
    }
    if (atIdx === 1) {
      return `•••${cleanEmail.slice(atIdx)}`;
    }
    return "•••";
  }
  if (cleanMasked) {
    const atIdx = cleanMasked.indexOf("@");
    if (atIdx > 0) {
      return `${cleanMasked.slice(0, Math.min(2, atIdx))}•••${cleanMasked.slice(atIdx)}`;
    }
    return cleanMasked;
  }
  return "—";
}

export const SECTION_KEY_LABELS: Readonly<Record<string, string>> = {
  config: "运行设置",
  accounts: "账号列表",
  plugins: "服务端扩展",
  pluginStore: "扩展目录",
  latestVersion: "最新版本检查",
  apiKeys: "客户端调用密钥",
  apiKeyUsage: "密钥用量统计",
  oauthRules: "OAuth 规则",
  errorLogs: "错误日志列表",
  ...PROVIDER_POOL_LABELS,
};

export function SectionErrorBanner({
  sectionErrors,
  keys,
  testId = "admin-section-errors",
}: {
  sectionErrors: Readonly<Record<string, string>>;
  keys?: readonly string[];
  testId?: string;
}) {
  const entries = Object.entries(sectionErrors).filter(([key]) =>
    keys ? keys.includes(key) : true,
  );
  if (entries.length === 0) {
    return null;
  }

  return (
    <Notice
      tone="warn"
      data-testid={testId}
      title="部分管理分组读取受限（已加载数据不受影响）"
    >
      <div className="mt-1 flex flex-wrap gap-1.5">
        {entries.map(([key, code]) => (
          <Badge key={key} tone="warn">
            {SECTION_KEY_LABELS[key] ?? key}：{describeAdminError(code)}
          </Badge>
        ))}
      </div>
    </Notice>
  );
}

export function RecentRequestsMiniBars({
  items,
  maxBars = 14,
}: {
  items: readonly RecentRequest[];
  maxBars?: number;
}) {
  if (!items || items.length === 0) {
    return <span className="text-caption text-ink-faint">暂无近期请求桶</span>;
  }
  const sliced = items.slice(-maxBars);
  const maxTotal = Math.max(
    1,
    ...sliced.map((b) => Math.max(0, b.success) + Math.max(0, b.failed)),
  );

  return (
    <div className="inline-flex items-end gap-1" role="group" aria-label="近期请求趋势">
      {sliced.map((bucket, idx) => {
        const succ = Math.max(0, bucket.success);
        const fail = Math.max(0, bucket.failed);
        const total = succ + fail;
        const heightPct = total === 0 ? 18 : Math.max(24, Math.round((total / maxTotal) * 100));
        const hasFail = fail > 0;
        const label = `${bucket.time || `#${idx + 1}`} · 成功 ${succ} / 失败 ${fail}`;
        return (
          <Tooltip key={`${bucket.time}-${idx}`}>
            <TooltipTrigger asChild>
              <span
                tabIndex={0}
                aria-label={label}
                style={{ height: `${Math.round((heightPct / 100) * 20)}px` }}
                className={cn(
                  "inline-block w-2 rounded-xs transition-opacity duration-[var(--dur-instant)] hover:opacity-80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
                  total === 0
                    ? "bg-subtle"
                    : hasFail
                      ? "bg-danger-ink"
                      : "bg-ok-ink",
                )}
              />
            </TooltipTrigger>
            <TooltipContent className="metric-num">{label}</TooltipContent>
          </Tooltip>
        );
      })}
    </div>
  );
}

export function AdminKvRow({
  label,
  children,
  mono = false,
}: {
  label: ReactNode;
  children: ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="flex flex-wrap items-baseline justify-between gap-3 py-2 text-control">
      <dt className="text-ink-secondary">{label}</dt>
      <dd className="min-w-0 break-all text-right font-medium text-ink metric-num">
        {mono ? <MonoText className="text-caption">{children}</MonoText> : children}
      </dd>
    </div>
  );
}

export function formatConfigValue(value: unknown): ReactNode {
  if (value === undefined) {
    return <span className="text-ink-faint">未声明</span>;
  }
  if (value === null) {
    return <span className="text-ink-faint">null</span>;
  }
  if (typeof value === "boolean") {
    return (
      <Badge tone={value ? "ok" : "neutral"}>
        {value ? "已开启" : "已关闭"}
      </Badge>
    );
  }
  if (typeof value === "number") {
    return <span className="metric-num">{value}</span>;
  }
  if (typeof value === "string") {
    return value.trim() ? (
      <MonoText className="text-caption">{value}</MonoText>
    ) : (
      <span className="text-ink-faint">空字符串</span>
    );
  }
  if (Array.isArray(value)) {
    if (value.length === 0) {
      return <span className="text-ink-faint">空列表 (0)</span>;
    }
    return (
      <span className="inline-flex flex-wrap justify-end gap-1">
        {value.map((item, idx) => (
          <Badge key={idx} tone="outline">
            {typeof item === "string" || typeof item === "number"
              ? String(item)
              : JSON.stringify(item)}
          </Badge>
        ))}
      </span>
    );
  }
  if (typeof value === "object") {
    const entries = Object.entries(value as Record<string, unknown>);
    if (entries.length === 0) {
      return <span className="text-ink-faint">默认空对象</span>;
    }
    return (
      <MonoText className="text-caption">
        {JSON.stringify(value)}
      </MonoText>
    );
  }
  return String(value);
}

export interface WriteOutcomeBadgeProps {
  record: LastWriteOutcomeRecord | null;
  testId?: string;
  onDismiss?: () => void;
  className?: string;
}

export function WriteOutcomeBadge({
  record,
  testId = "admin-write-outcome-badge",
  onDismiss,
  className,
}: WriteOutcomeBadgeProps) {
  if (!record) {
    return null;
  }
  const pres = describeWriteOutcome(record.outcome);
  const surfaceClass =
    pres.tier === "runtime_verified"
      ? "border-ok-line bg-ok-bg text-ok-ink"
      : pres.tier === "persisted_verified"
        ? "border-active-line bg-active-bg text-active-ink"
        : "border-warn-line bg-warn-bg text-warn-ink";
  const resolvedBadgeTone =
    pres.badgeTone === "accent" ? "active" : pres.badgeTone;

  return (
    <div
      role="status"
      aria-live="polite"
      data-testid={testId}
      data-verification-tier={pres.tier}
      className={cn(
        "flex flex-wrap items-center justify-between gap-2.5 rounded-md border px-3.5 py-2.5 text-meta",
        surfaceClass,
        className,
      )}
    >
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {pres.tier === "persisted_unverified" ? (
          <Clock className="h-4 w-4 shrink-0" aria-hidden="true" />
        ) : (
          <CheckCircle2 className="h-4 w-4 shrink-0" aria-hidden="true" />
        )}
        <Badge tone={resolvedBadgeTone}>{pres.label}</Badge>
        <span className="font-semibold">{record.action}</span>
        {record.target ? (
          <MonoText className="truncate text-caption opacity-90">
            {record.target}
          </MonoText>
        ) : null}
        <span className="text-caption opacity-85">· {pres.detail}</span>
      </div>
      {onDismiss ? (
        <button
          type="button"
          aria-label="关闭核验反馈提示"
          onClick={onDismiss}
          className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-xs opacity-75 transition-opacity duration-[var(--dur-instant)] hover:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
        >
          <X className="h-3.5 w-3.5" aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}

export interface DiffPreviewItem {
  readonly field: string;
  readonly label?: string;
  readonly before: string;
  readonly after: string;
}

export interface StickyDiffBarProps {
  diffs: readonly DiffPreviewItem[];
  riskLevel?: "L2" | "L3";
  disabled?: boolean;
  busy?: boolean;
  onReset: () => void;
  onSubmit: () => void;
  submitLabel?: string;
  testId?: string;
  className?: string;
}

export function StickyDiffBar({
  diffs,
  riskLevel = "L2",
  disabled = false,
  busy = false,
  onReset,
  onSubmit,
  submitLabel,
  testId = "admin-sticky-diff-bar",
  className,
}: StickyDiffBarProps) {
  if (diffs.length === 0) {
    return null;
  }

  const isL3 = riskLevel === "L3";
  const resolvedSubmitLabel =
    submitLabel ?? (isL3 ? "确认并提交" : "提交变更");

  return (
    <div
      data-testid={testId}
      data-risk-level={riskLevel}
      className={cn(
        "sticky bottom-0 z-20 mt-4 space-y-2.5 rounded-md border border-line-strong bg-elevated/95 p-3.5 shadow-overlay backdrop-blur-sm",
        className,
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone={isL3 ? "warn" : "active"}>
            {isL3 ? (
              <ShieldAlert className="h-3 w-3" aria-hidden="true" />
            ) : (
              <ShieldCheck className="h-3 w-3" aria-hidden="true" />
            )}
            {isL3 ? "需安全确认" : "常规保存"}
          </Badge>
          <span className="text-meta font-semibold text-ink metric-num">
            待提交 {diffs.length} 项变更
          </span>
        </div>

        <div className="flex items-center gap-2">
          <Button
            variant="ghost"
            size="sm"
            disabled={busy}
            data-testid={`${testId}-reset`}
            onClick={onReset}
          >
            <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
            撤销更改
          </Button>
          <Button
            variant="primary"
            size="sm"
            disabled={disabled || busy}
            data-testid={`${testId}-submit`}
            onClick={onSubmit}
          >
            {busy ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : null}
            {resolvedSubmitLabel}
          </Button>
        </div>
      </div>

      <div className="flex max-h-28 flex-wrap gap-1.5 overflow-y-auto pt-0.5">
        {diffs.map((item) => (
          <span
            key={item.field}
            data-testid={`${testId}-item-${item.field}`}
            className="inline-flex max-w-full items-center gap-1.5 rounded-xs border border-line bg-canvas px-2 py-1 text-caption"
          >
            <MonoText className="font-semibold text-ink">
              {item.label ?? item.field}
            </MonoText>
            <span className="max-w-36 truncate text-ink-muted line-through">
              {item.before}
            </span>
            <ArrowRight
              className="h-3 w-3 shrink-0 text-ink-faint"
              aria-hidden="true"
            />
            <span className="max-w-44 truncate font-semibold text-accent-strong">
              {item.after}
            </span>
          </span>
        ))}
      </div>
    </div>
  );
}
