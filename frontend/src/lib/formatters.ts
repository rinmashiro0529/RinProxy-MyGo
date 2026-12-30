import type {
  CreditsDTO,
  ErrorDTO,
  MetricDTO,
  WindowDTO,
} from "../bindings/system";

/**
 * Contract-compliant tri-state & exact integer formatting utilities.
 *
 * Per CONTRACTS.md §1 & §2:
 * - Readings strictly distinguish `unknown`, `zero` (known 0), `finite`, and `unlimited`.
 * - `UInt64` sequence numbers and exact counters are kept as decimal strings in TS,
 *   never parsed via `Number(...)` for display.
 */

export type TriStateReading =
  | { readonly kind: "unknown" }
  | { readonly kind: "unlimited" }
  | { readonly kind: "finite"; readonly value: number };

const DECIMAL_UINT64_PATTERN = /^(?:0|[1-9]\d{0,19})$/;
const MAX_UINT64 = 18446744073709551615n;

export function isValidUInt64Decimal(raw: string): boolean {
  if (!DECIMAL_UINT64_PATTERN.test(raw)) {
    return false;
  }
  try {
    const parsed = BigInt(raw);
    return parsed >= 0n && parsed <= MAX_UINT64;
  } catch {
    return false;
  }
}

/**
 * Formats a UInt64 decimal string with group separators purely by string slicing,
 * preserving full 64-bit precision above Number.MAX_SAFE_INTEGER (2^53 - 1).
 */
export function formatExactUInt64(raw: string | null | undefined): {
  text: string;
  isUnknown: boolean;
  isZero: boolean;
} {
  if (raw === null || raw === undefined || raw === "") {
    return { text: "未知", isUnknown: true, isZero: false };
  }
  if (!isValidUInt64Decimal(raw)) {
    return { text: "数值格式无效", isUnknown: true, isZero: false };
  }
  if (raw === "0") {
    return { text: "0", isUnknown: false, isZero: true };
  }
  const grouped = raw.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  return { text: grouped, isUnknown: false, isZero: false };
}

const COMPACT_DECIMAL_UNITS = [
  { digits: 12, label: "万亿" },
  { digits: 8, label: "亿" },
  { digits: 4, label: "万" },
] as const;

export function formatCompactDecimal(raw: string | null | undefined): string {
  if (raw === null || raw === undefined || raw === "") {
    return "未知";
  }
  if (!/^(?:0|[1-9]\d*)$/.test(raw)) {
    return "数值格式无效";
  }
  for (const unit of COMPACT_DECIMAL_UNITS) {
    if (raw.length > unit.digits) {
      const whole = raw.slice(0, raw.length - unit.digits);
      const tenth = raw.charAt(raw.length - unit.digits);
      const groupedWhole = whole.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
      return whole.length < 3 && tenth !== "0"
        ? `${groupedWhole}.${tenth} ${unit.label}`
        : `${groupedWhole} ${unit.label}`;
    }
  }
  return raw.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

export function formatQuotaRatio(reading: TriStateReading): {
  primary: string;
  clampedRemainingPercent: number | null;
  clampedUsedBarPercent: number | null;
  exceeded: boolean;
} {
  if (reading.kind === "unknown") {
    return {
      primary: "未知",
      clampedRemainingPercent: null,
      clampedUsedBarPercent: null,
      exceeded: false,
    };
  }
  if (reading.kind === "unlimited") {
    return {
      primary: "不限额",
      clampedRemainingPercent: 100,
      clampedUsedBarPercent: 0,
      exceeded: false,
    };
  }
  const usedPercent = reading.value * 100;
  const remainingFraction = Math.min(1, Math.max(0, 1 - reading.value));
  return {
    primary: `${usedPercent.toFixed(usedPercent % 1 === 0 ? 0 : 1)}%`,
    clampedRemainingPercent: Math.round(remainingFraction * 1000) / 10,
    clampedUsedBarPercent: Math.min(100, Math.max(0, usedPercent)),
    exceeded: reading.value > 1,
  };
}

export function formatUsdAmount(amount: number | null | undefined): {
  text: string;
  isUnknown: boolean;
  isZero: boolean;
} {
  if (amount === null || amount === undefined || !Number.isFinite(amount)) {
    return { text: "未知", isUnknown: true, isZero: false };
  }
  if (amount === 0) {
    return { text: "$0.00", isUnknown: false, isZero: true };
  }
  return {
    text: `$${amount.toFixed(amount < 1 ? 4 : 2)}`,
    isUnknown: false,
    isZero: false,
  };
}

export function formatLatencyNs(ns: string | null | undefined): {
  text: string;
  isUnknown: boolean;
} {
  if (ns === null || ns === undefined || !isValidUInt64Decimal(ns)) {
    return { text: "未知", isUnknown: true };
  }
  const value = BigInt(ns);
  if (value === 0n) {
    return { text: "0 ms", isUnknown: false };
  }
  const msWhole = value / 1_000_000n;
  if (msWhole >= 1000n) {
    const secWhole = msWhole / 1000n;
    const secRem = (msWhole % 1000n) / 10n;
    return {
      text: `${secWhole.toString()}.${secRem.toString().padStart(2, "0")} s`,
      isUnknown: false,
    };
  }
  return { text: `${msWhole.toString()} ms`, isUnknown: false };
}

// ---- Window Localization & Freshness Presentation (Aligned with iOS QuotaPresentation.swift) ----

const BUILTIN_WINDOW_TITLES: Readonly<Record<string, string>> = {
  "5-hour limit": "5 小时额度",
  "7-day limit": "7 天额度",
  "Monthly limit": "月度额度",
  "Code review · 5-hour limit": "代码审查 · 5 小时额度",
  "Code review · 7-day limit": "代码审查 · 7 天额度",
};

/**
 * Translates known built-in English window titles while keeping unknown or
 * test-custom labels (e.g. `"5h 主窗口"`) intact.
 */
export function localizeWindowTitle(
  raw: string | null | undefined,
  fallback = "额度窗口",
): string {
  if (!raw || !raw.trim()) {
    return fallback;
  }
  return BUILTIN_WINDOW_TITLES[raw] ?? raw;
}

export interface FreshnessBadgePresentation {
  readonly label: string;
  readonly isStale: boolean;
  readonly relativeAge: string | null;
}

function formatRelativeAgeFromTimestamp(
  iso: string,
  now: Date,
): string | null {
  const parsedMs = Date.parse(iso);
  if (!Number.isFinite(parsedMs)) {
    return null;
  }
  const deltaSeconds = Math.round((now.getTime() - parsedMs) / 1000);
  if (deltaSeconds < -60) {
    return "时间可能不准确";
  }
  if (deltaSeconds <= 5) {
    return "刚刚";
  }
  if (deltaSeconds < 60) {
    return `${deltaSeconds} 秒前`;
  }
  if (deltaSeconds < 3600) {
    return `${Math.floor(deltaSeconds / 60)} 分钟前`;
  }
  if (deltaSeconds < 86400) {
    return `${Math.floor(deltaSeconds / 3600)} 小时前`;
  }
  return `${Math.floor(deltaSeconds / 86400)} 天前`;
}

export function formatFreshnessBadge(options: {
  source?: string | null;
  isStale?: boolean;
  observedAt?: string | null;
  fetchedAt?: string | null;
  now?: Date;
}): FreshnessBadgePresentation {
  const now = options.now ?? new Date();
  const isPassive = options.source === "passive";
  const stale = Boolean(options.isStale);

  if (isPassive) {
    const ref = options.observedAt?.trim() || "";
    if (!ref) {
      return {
        label: "被动观察 · 时间未知",
        isStale: true,
        relativeAge: null,
      };
    }
    const age = formatRelativeAgeFromTimestamp(ref, now) ?? "时间未知";
    return {
      label: stale ? `被动观察 · 时效待确认 (${age})` : `被动观察 · ${age}`,
      isStale: stale,
      relativeAge: age,
    };
  }

  const ref = options.observedAt?.trim() || options.fetchedAt?.trim() || "";
  if (!ref) {
    return {
      label: stale ? "时效待确认" : "待采集",
      isStale: stale,
      relativeAge: null,
    };
  }
  const age = formatRelativeAgeFromTimestamp(ref, now) ?? ref;
  return {
    label: stale ? `最近查询 · 时效待确认 (${age})` : `最近查询 · ${age}`,
    isStale: stale,
    relativeAge: age,
  };
}

// ---- WP-08 Quota / Connection / Credits Formatters ----

export function windowDtoToReading(win: WindowDTO | null | undefined): TriStateReading {
  if (!win) {
    return { kind: "unknown" };
  }
  if (win.usedFraction !== null && Number.isFinite(win.usedFraction) && win.usedFraction >= 0) {
    return { kind: "finite", value: win.usedFraction };
  }
  if (
    win.remainingFraction !== null &&
    Number.isFinite(win.remainingFraction) &&
    win.remainingFraction >= 0
  ) {
    const clampedRemaining = Math.min(1, Math.max(0, win.remainingFraction));
    return { kind: "finite", value: Math.max(0, 1 - clampedRemaining) };
  }
  return { kind: "unknown" };
}

export function formatRelativeTime(
  iso: string | null | undefined,
  now: Date = new Date(),
): string {
  const parsedMs = iso ? Date.parse(iso) : Number.NaN;
  if (!Number.isFinite(parsedMs)) {
    return "时间未知";
  }
  const deltaSeconds = Math.round((parsedMs - now.getTime()) / 1000);
  const abs = Math.abs(deltaSeconds);
  if (abs <= 5) {
    return "刚刚";
  }
  const suffix = deltaSeconds > 0 ? "后" : "前";
  if (abs < 60) {
    return `${abs} 秒${suffix}`;
  }
  if (abs < 3600) {
    return `${Math.floor(abs / 60)} 分钟${suffix}`;
  }
  if (abs < 86400) {
    return `${Math.floor(abs / 3600)} 小时${suffix}`;
  }
  return `${Math.floor(abs / 86400)} 天${suffix}`;
}

const MS_PER_DAY = 86_400_000;

function padTwo(value: number): string {
  return value.toString().padStart(2, "0");
}

function startOfLocalDay(date: Date): number {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();
}

export function formatResetTime(
  iso: string | null | undefined,
  now: Date = new Date(),
): string {
  const parsedMs = iso ? Date.parse(iso) : Number.NaN;
  if (!Number.isFinite(parsedMs)) {
    return "重置时间未知";
  }
  const deltaMs = parsedMs - now.getTime();
  if (deltaMs <= 0) {
    return "已到重置时间";
  }
  const target = new Date(parsedMs);
  const clock = `${padTwo(target.getHours())}:${padTwo(target.getMinutes())}`;
  if (deltaMs < MS_PER_DAY) {
    const minutes = Math.ceil(deltaMs / 60_000);
    const relative =
      minutes < 60 ? `${minutes} 分钟后` : `${Math.floor(minutes / 60)} 小时后`;
    const dayOffset = Math.round(
      (startOfLocalDay(target) - startOfLocalDay(now)) / MS_PER_DAY,
    );
    return `${relative}重置 · ${dayOffset === 0 ? "今天" : "明天"} ${clock}`;
  }
  const yearPrefix =
    target.getFullYear() === now.getFullYear() ? "" : `${target.getFullYear()} 年 `;
  return `${yearPrefix}${target.getMonth() + 1} 月 ${target.getDate()} 日 ${clock} 重置`;
}

/**
 * Compact relative reset label (e.g. `35 分钟后重置` / `4 小时后重置` / `2 天后重置`)
 * for dense list/card columns; pair with `formatLocalTimestamp` in a Tooltip.
 */
export function formatShortResetTime(
  iso: string | null | undefined,
  now: Date = new Date(),
): string {
  const parsedMs = iso ? Date.parse(iso) : Number.NaN;
  if (!Number.isFinite(parsedMs)) {
    return "重置时间未知";
  }
  const deltaMs = parsedMs - now.getTime();
  if (deltaMs <= 0) {
    return "已到重置时间";
  }
  if (deltaMs < MS_PER_DAY) {
    const minutes = Math.ceil(deltaMs / 60_000);
    return minutes < 60
      ? `${minutes} 分钟后重置`
      : `${Math.floor(minutes / 60)} 小时后重置`;
  }
  const days = Math.max(1, Math.floor(deltaMs / MS_PER_DAY));
  if (days <= 99) {
    return `${days} 天后重置`;
  }
  const target = new Date(parsedMs);
  const yearPrefix =
    target.getFullYear() === now.getFullYear() ? "" : `${target.getFullYear()} 年 `;
  return `${yearPrefix}${target.getMonth() + 1} 月 ${target.getDate()} 日重置`;
}

/** Absolute local wall-clock time (`11 月 28 日 18:00`); never echoes the raw ISO string. */
export function formatLocalTimestamp(
  iso: string | null | undefined,
  now: Date = new Date(),
): string {
  const parsedMs = iso ? Date.parse(iso) : Number.NaN;
  if (!Number.isFinite(parsedMs)) {
    return "时间未知";
  }
  const target = new Date(parsedMs);
  const yearPrefix =
    target.getFullYear() === now.getFullYear() ? "" : `${target.getFullYear()} 年 `;
  return `${yearPrefix}${target.getMonth() + 1} 月 ${target.getDate()} 日 ${padTwo(target.getHours())}:${padTwo(target.getMinutes())}`;
}

const PLUGIN_READERS = new Set(["plugin", "账号声明支持插件", "扩展渠道", "插件读取"]);
const BUILTIN_READERS = new Set(["codex", "xai", "内置读取器（插件优先）", "内置读取"]);
const OAUTH_READERS = new Set(["oauth"]);
const NO_READERS = new Set(["", "无内置读取器", "不支持", "none", "无读取器"]);

/** User-facing reader channel; raw Go reader values (e.g. `plugin`) never reach visible copy (S9). */
export function formatReaderChannel(reader: string | null | undefined): string {
  const raw = (reader ?? "").trim();
  const key = raw.toLowerCase();
  if (PLUGIN_READERS.has(key)) {
    return "扩展渠道";
  }
  if (BUILTIN_READERS.has(key)) {
    return "内置读取";
  }
  if (OAUTH_READERS.has(key)) {
    return "OAuth 授权";
  }
  if (NO_READERS.has(raw) || NO_READERS.has(key)) {
    return "无读取器";
  }
  if (key === "unknown") {
    return "未知";
  }
  if (/[^\u0000-\u007f]/.test(raw)) {
    return raw;
  }
  return "标准读取";
}

export function formatWindowResetLabel(
  win: WindowDTO | null | undefined,
  now: Date = new Date(),
): string {
  if (!win) {
    return "无该窗口读数";
  }
  const parts: string[] = [];
  parts.push(formatResetTime(win.resetAt, now));
  if (win.limitReached === true) {
    parts.push("已达限额");
  }
  if (win.allowed === false) {
    parts.push("请求受限");
  }
  return parts.join(" · ");
}

export type CreditsDisplayKind =
  | "missing"
  | "unknown"
  | "none"
  | "unlimited"
  | "balance";

export interface CreditsFormattedSummary {
  readonly kind: CreditsDisplayKind;
  readonly headline: string;
  readonly hasCreditsLabel: string;
  readonly unlimitedLabel: string;
  readonly balanceLabel: string;
}

/**
 * Strictly distinguishes all 5 credits states (CONTRACTS.md §1, INV-009):
 * 1. `credits === null` -> missing (`缺失`)
 * 2. `unlimited === true` -> unlimited (`不限额`)
 * 3. `hasCredits === false` -> no credits (`无额度`)
 * 4. finite `balance` -> numeric balance (`余额 ...`, keeping 0 distinct from unknown)
 * 5. `hasCredits === null` (or unknown balance) -> unknown (`未知`)
 */
export function formatCreditsSummary(
  credits: CreditsDTO | null | undefined,
): CreditsFormattedSummary {
  if (credits === null || credits === undefined) {
    return {
      kind: "missing",
      headline: "无积分数据",
      hasCreditsLabel: "缺失",
      unlimitedLabel: "缺失",
      balanceLabel: "缺失",
    };
  }

  const hasCreditsLabel =
    credits.hasCredits === null
      ? "未知"
      : credits.hasCredits
        ? "有资格"
        : "无资格";
  const unlimitedLabel =
    credits.unlimited === null
      ? "未知"
      : credits.unlimited
        ? "不限额"
        : "有限额";
  const hasFiniteBalance =
    credits.balance !== null && Number.isFinite(credits.balance);
  const balanceLabel = hasFiniteBalance
    ? credits.balance === 0
      ? "0.00"
      : credits.balance!.toFixed(2)
    : "未知";

  if (credits.unlimited === true) {
    return {
      kind: "unlimited",
      headline: "不限额",
      hasCreditsLabel,
      unlimitedLabel,
      balanceLabel,
    };
  }
  if (credits.hasCredits === false) {
    return {
      kind: "none",
      headline: "无积分额度",
      hasCreditsLabel,
      unlimitedLabel,
      balanceLabel,
    };
  }
  if (hasFiniteBalance) {
    return {
      kind: "balance",
      headline: `余额 ${balanceLabel}`,
      hasCreditsLabel,
      unlimitedLabel,
      balanceLabel,
    };
  }
  if (credits.hasCredits === null) {
    return {
      kind: "unknown",
      headline: "积分状态未知",
      hasCreditsLabel,
      unlimitedLabel,
      balanceLabel,
    };
  }
  return {
    kind: "unknown",
    headline: "有积分资格 · 余额未知",
    hasCreditsLabel,
    unlimitedLabel,
    balanceLabel,
  };
}

export function formatMetricValue(metric: MetricDTO): string {
  if (metric.value === null || !Number.isFinite(metric.value)) {
    return "未知";
  }
  const upperCurrency = metric.currency.trim().toUpperCase();
  if (upperCurrency === "USD" || (metric.format === "currency" && !upperCurrency)) {
    return formatUsdAmount(metric.value).text;
  }
  if (upperCurrency) {
    return `${upperCurrency} ${metric.value.toFixed(2)}`;
  }
  if (metric.format === "percent" || metric.unit === "%") {
    return `${metric.value}%`;
  }
  return metric.unit ? `${metric.value} ${metric.unit}` : String(metric.value);
}

const ERROR_CODE_LABELS: Readonly<Record<string, string>> = {
  invalidServer: "服务地址格式无效，请检查后重试",
  invalidCredential: "服务管理密钥格式无效",
  invalid_secret_handle: "录入的密钥已失效，请重新输入",
  secret_handle_expired: "录入的密钥已过期，请重新输入",
  secret_handle_mismatch: "录入密钥时的服务地址与当前地址不一致",
  secureStorageFailure: "系统安全存储读写失败",
  secureStorageUnavailable: "系统安全存储不可用",
  storage_unavailable: "本地安全存储或配置不可用",
  decrypt_failed: "无法解密已保存的密钥，请重新输入并绑定",
  credential_not_found: "未找到已保存的服务连接凭据",
  credential_state_uncertain: "上次密钥更改尚未完成，请重新验证连接",
  pending: "上次密钥更改尚未完成，请重新验证连接",
  managementUnauthorized: "服务管理密钥无效或已过期",
  managementForbidden: "当前管理密钥权限不足",
  upstreamUnauthorized: "上游账号授权已失效",
  upstreamFailure: "上游服务返回异常，请稍后再试",
  rateLimited: "请求过于频繁，请稍后再试",
  redirectRefused: "已拦截不安全的跳转请求",
  endpointUnavailable: "服务端暂不支持该接口",
  requestRejected: "服务端拒绝了该请求",
  resourceRejected: "服务端拒绝了该资源请求",
  responseTooLarge: "服务端返回的数据量超出限制",
  invalidResponse: "服务端返回的数据格式无法识别",
  timeout: "请求超时，请稍后重试",
  network: "网络连接失败，请检查网络",
  cancelled: "操作已取消",
  accountNotFound: "未找到该账号，或连接已切换",
  unsupportedProvider: "该平台暂不支持自动查询额度",
  accountDisabled: "账号已禁用",
  busy: "已有同类操作正在进行中",
  not_connected: "当前尚未建立有效连接",
  pluginUnavailable: "服务端未启用用量统计扩展",
  invalid_query: "统计查询参数无效",
  resource_not_failed: "当前统计项未失败，无需重试",
  session_closed: "当前连接会话已关闭",
  host_runtime_unavailable: "当前为离线界面预览模式",
  unknown_error: "操作未能完成，请稍后重试",
};

const ERROR_SCOPE_LABELS: Readonly<Record<string, string>> = {
  management: "服务管理",
  upstream: "上游服务",
  account: "账号查询",
  cap: "用量统计",
};

function formatRetryAtForDisplay(raw: string | null | undefined): string | null {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) {
    return null;
  }
  const parsedMs = Date.parse(trimmed);
  if (!Number.isFinite(parsedMs)) {
    return null;
  }
  return new Date(parsedMs).toLocaleString("zh-CN", { hour12: false });
}

export function describeErrorCode(code: string): string {
  const normalized = code.trim();
  if (!normalized) {
    return "未知错误";
  }
  return ERROR_CODE_LABELS[normalized] ?? "操作未能完成，请稍后重试";
}

export function formatErrorDTO(err: ErrorDTO | null | undefined): string {
  if (!err) {
    return "无异常";
  }
  const parts: string[] = [describeErrorCode(err.code)];
  const scopeLabel = err.scope ? ERROR_SCOPE_LABELS[err.scope] : undefined;
  if (scopeLabel) {
    parts.push(`范围: ${scopeLabel}`);
  }
  if (err.status > 0) {
    parts.push(`状态码 ${err.status}`);
  }
  const retryText = formatRetryAtForDisplay(err.retryAt);
  if (retryText) {
    parts.push(`预计恢复时间: ${retryText}`);
  }
  return parts.join(" · ");
}

// ---- Structured Error Presentation (Aligned with iOS ErrorPresentation.swift) ----

export type ErrorNoticeSeverity = "neutral" | "warning" | "critical";

export interface ErrorNoticePresentation {
  readonly code: string;
  readonly title: string;
  readonly summary: string;
  readonly recoveryAdvice: string;
  readonly severity: ErrorNoticeSeverity;
  readonly isManagementBlocking: boolean;
  readonly rawDetail: string;
}

export function presentErrorNotice(
  input: ErrorDTO | string | null | undefined,
  options?: { hasPreservedSnapshot?: boolean },
): ErrorNoticePresentation | null {
  if (!input) {
    return null;
  }

  const errDto: ErrorDTO | null = typeof input === "string" ? null : input;
  const code = (typeof input === "string" ? input : input.code).trim();
  if (!code) {
    return null;
  }

  const statusSuffix =
    errDto && errDto.status > 0 ? `（状态码 ${errDto.status}）` : "";
  const preservedNote = options?.hasPreservedSnapshot
    ? "当前界面保留的是上次成功获取的快照。"
    : "";
  const rawDetail = errDto ? formatErrorDTO(errDto) : describeErrorCode(code);

  switch (code) {
    case "invalidServer":
      return {
        code,
        title: "服务地址格式无效",
        summary:
          "请输入有效的 CPA 服务地址（远端服务请使用 https://，本机服务支持 http://127.0.0.1），请勿包含账号密码或查询参数。",
        recoveryAdvice:
          "请检查并修正服务地址后重新连接；系统支持自动识别管理页路径后缀。",
        severity: "warning",
        isManagementBlocking: false,
        rawDetail,
      };
    case "invalidCredential":
    case "invalid_secret_handle":
    case "secret_handle_expired":
    case "secret_handle_mismatch":
      return {
        code,
        title: "管理密钥待重新输入",
        summary: describeErrorCode(code),
        recoveryAdvice:
          "请确认服务地址无误后，重新通过系统安全窗口输入有效的 CPA 管理密钥。",
        severity: "warning",
        isManagementBlocking: false,
        rawDetail,
      };
    case "managementUnauthorized":
      return {
        code,
        title: "服务管理密钥无效或已过期",
        summary: `服务器拒绝了当前管理密钥${statusSuffix}，已暂停后续查询以免触发保护限制。`,
        recoveryAdvice: `请更新有效的管理密钥并重新验证连接；已有账号数据不会被删除。${preservedNote}`,
        severity: "critical",
        isManagementBlocking: true,
        rawDetail,
      };
    case "managementForbidden":
      return {
        code,
        title: "当前管理密钥权限不足",
        summary: `管理服务拒绝访问或处于临时保护期${statusSuffix}。`,
        recoveryAdvice: `请稍后再试，并检查服务管理权限配置后重新连接。${preservedNote}`,
        severity: "critical",
        isManagementBlocking: true,
        rawDetail,
      };
    case "rateLimited": {
      const isMgmt = errDto?.scope === "management";
      const retryText = formatRetryAtForDisplay(errDto?.retryAt);
      return {
        code,
        title: isMgmt ? "管理请求过于频繁" : "上游请求过于频繁",
        summary: `请求过于频繁${statusSuffix}，服务端要求稍作等待${retryText ? `（预计 ${retryText} 后恢复）` : ""}。`,
        recoveryAdvice: `请稍候再试，客户端将在冷却期结束后恢复请求。${preservedNote}`,
        severity: "warning",
        isManagementBlocking: isMgmt,
        rawDetail,
      };
    }
    case "upstreamUnauthorized":
      return {
        code,
        title: "上游账号授权已失效",
        summary: `该上游账号授权已过期或权限不足${statusSuffix}，不影响其他正常账号。`,
        recoveryAdvice: `请在 CPA 服务端更新该账号授权；当前管理密钥依然有效。${preservedNote}`,
        severity: "warning",
        isManagementBlocking: false,
        rawDetail,
      };
    case "upstreamFailure":
      return {
        code,
        title: "上游服务返回异常",
        summary: `上游额度或状态接口返回异常${statusSuffix}。`,
        recoveryAdvice: `其他账号仍可正常查看，可稍后单独重试。${preservedNote}`,
        severity: "warning",
        isManagementBlocking: false,
        rawDetail,
      };
    case "accountDisabled":
      return {
        code,
        title: "账号已停用",
        summary: "该账号在 CPA 服务中处于停用状态，未发起主动查询。",
        recoveryAdvice: "本客户端仅执行只读查询；如需启用请在 CPA 服务端操作。",
        severity: "neutral",
        isManagementBlocking: false,
        rawDetail,
      };
    case "unsupportedProvider":
      return {
        code,
        title: "暂不支持自动查询额度",
        summary: "当前平台暂不支持自动查询额度数据。",
        recoveryAdvice: "可继续查看账号基础状态。",
        severity: "neutral",
        isManagementBlocking: false,
        rawDetail,
      };
    case "decrypt_failed":
    case "storage_unavailable":
    case "secureStorageFailure":
    case "secureStorageUnavailable":
    case "credential_state_uncertain":
    case "pending":
      return {
        code,
        title: "已保存的密钥状态需重新确认",
        summary: describeErrorCode(code),
        recoveryAdvice: "请重新输入管理密钥覆盖修复，或执行「忘记连接」。",
        severity: "warning",
        isManagementBlocking: false,
        rawDetail,
      };
    case "redirectRefused":
      return {
        code,
        title: "已拦截不安全的跳转",
        summary: "目标服务尝试跳转至其他地址，已被安全策略拦截以防凭据泄露。",
        recoveryAdvice: "请直接填写最终生效的服务根地址。",
        severity: "critical",
        isManagementBlocking: false,
        rawDetail,
      };
    case "pluginUnavailable":
      return {
        code,
        title: "用量统计功能未开启",
        summary: "当前连接的 CPA 服务未开启用量统计功能，请联系服务管理员开启后再试。",
        recoveryAdvice: `开启后可刷新重新加载统计数据。${preservedNote}`,
        severity: "warning",
        isManagementBlocking: false,
        rawDetail,
      };
    default:
      return {
        code,
        title: describeErrorCode(code),
        summary: rawDetail,
        recoveryAdvice: `请检查网络连接与服务状态后重试。${preservedNote}`,
        severity: code === "cancelled" ? "neutral" : "warning",
        isManagementBlocking: false,
        rawDetail,
      };
  }
}

// ---- WP-10 CAP Exact UInt64, Window, Coverage, Completeness & Weighted TPS Formatters ----

export function formatExactUInt64Raw(raw: string | null | undefined): {
  raw: string | null;
  text: string;
  isUnknown: boolean;
  isZero: boolean;
} {
  if (raw === null || raw === undefined || raw === "") {
    return { raw: null, text: "未知", isUnknown: true, isZero: false };
  }
  if (!isValidUInt64Decimal(raw)) {
    return { raw: null, text: "数值格式无效", isUnknown: true, isZero: false };
  }
  return {
    raw,
    text: raw,
    isUnknown: false,
    isZero: raw === "0",
  };
}

export interface CapRangeOption {
  readonly value: string;
  readonly label: string;
  readonly shortLabel: string;
  readonly isMonthly: boolean;
}

export const CAP_RANGE_OPTIONS: readonly CapRangeOption[] = [
  { value: "1800", label: "近 30 分钟", shortLabel: "30 分钟", isMonthly: false },
  { value: "hours:1", label: "近 1 小时", shortLabel: "1 小时", isMonthly: false },
  { value: "hours:6", label: "近 6 小时", shortLabel: "6 小时", isMonthly: false },
  { value: "86400", label: "近 24 小时", shortLabel: "24 小时", isMonthly: false },
  { value: "days:1", label: "近 1 天（整日窗口）", shortLabel: "1 天", isMonthly: false },
  { value: "604800", label: "近 7 天", shortLabel: "7 天", isMonthly: false },
  { value: "months:1", label: "近 1 个月（月度汇总）", shortLabel: "1 个月", isMonthly: true },
  { value: "months:3", label: "近 3 个月（月度汇总）", shortLabel: "3 个月", isMonthly: true },
  { value: "months:6", label: "近 6 个月（月度汇总）", shortLabel: "6 个月", isMonthly: true },
  { value: "months:12", label: "近 12 个月（月度汇总）", shortLabel: "12 个月", isMonthly: true },
] as const;

const LEGACY_PREVIEW_RANGE_LABELS: Readonly<Record<string, string>> = {
  "24h": "近 24 小时",
  "1d": "近 1 天",
  "7d": "近 7 天",
  "1m": "按自然月汇总",
};

export function isMonthlyCapRange(range: string | null | undefined): boolean {
  if (!range) {
    return false;
  }
  return range.startsWith("months:") || range === "1m";
}

export function formatCapRangeLabel(range: string | null | undefined): string {
  if (!range) {
    return "未知范围";
  }
  const matched = CAP_RANGE_OPTIONS.find((opt) => opt.value === range);
  if (matched) {
    return matched.label;
  }
  if (LEGACY_PREVIEW_RANGE_LABELS[range]) {
    return LEGACY_PREVIEW_RANGE_LABELS[range];
  }
  if (range.startsWith("hours:")) {
    return `近 ${range.slice("hours:".length)} 小时`;
  }
  if (range.startsWith("days:")) {
    return `近 ${range.slice("days:".length)} 天`;
  }
  if (range.startsWith("months:")) {
    return `近 ${range.slice("months:".length)} 个月（月度汇总）`;
  }
  return range;
}

function sanitizeCapBoundText(raw: string): string {
  return /\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/.test(raw)
    ? formatLocalTimestamp(raw)
    : raw;
}

export function formatCapWindowSpan(
  win: { readonly range: string; readonly start: string; readonly end: string } | null | undefined,
): string {
  if (!win) {
    return "窗口待定";
  }
  const rangeText = formatCapRangeLabel(win.range);
  if (win.start && win.end) {
    return `${rangeText} · ${sanitizeCapBoundText(win.start)} → ${sanitizeCapBoundText(win.end)}`;
  }
  return rangeText;
}

export function formatCapQuerySummary(
  query:
    | {
        readonly window: {
          readonly range: string;
          readonly start: string;
          readonly end: string;
        };
        readonly accessMode: string;
        readonly offset: string | null;
        readonly limit: string | null;
      }
    | null
    | undefined,
): string {
  if (!query) {
    return "未知查询参数";
  }
  const parts: string[] = [formatCapWindowSpan(query.window)];
  parts.push(
    query.accessMode === "managementKey" ? "权限: 管理密钥" : "权限: 匿名访问",
  );
  if (query.offset !== null || query.limit !== null) {
    parts.push(
      `分页: 偏移 ${query.offset ?? "0"}，每页 ${query.limit ?? "未知"} 条`,
    );
  }
  return parts.join(" · ");
}

export function formatCapCoverage(coverage: string | null | undefined): {
  readonly label: string;
  readonly tone: "ok" | "warn" | "danger" | "neutral";
  readonly isNoOverlap: boolean;
} {
  switch (coverage) {
    case "covered":
      return { label: "保留期完整覆盖", tone: "ok", isNoOverlap: false };
    case "partial":
      return { label: "保留期部分覆盖", tone: "warn", isNoOverlap: false };
    case "noOverlap":
      return { label: "超出服务保留期", tone: "danger", isNoOverlap: true };
    default:
      return { label: "保留期未知", tone: "neutral", isNoOverlap: false };
  }
}

const TRUNCATED_REASON_LABELS: Readonly<Record<string, string>> = {
  duplicateSequence: "存在重复的请求记录",
  totalDrift: "翻页期间总条数发生变化",
  exceedsTotal: "返回条数超出预期总量",
  shortPage: "提前返回了不足一页的数据",
  pageLimit: "已达到单次采样页数上限",
  byteReserve: "已达到单次采样数据量上限",
};

export function describeCapTruncatedReason(
  reason: string | null | undefined,
): string | null {
  if (!reason || !reason.trim()) {
    return null;
  }
  const key = reason.trim();
  return TRUNCATED_REASON_LABELS[key] ?? "采样已提前结束";
}

export function formatCapCompleteness(
  completeness: string | null | undefined,
  truncatedReason?: string | null,
): {
  readonly label: string;
  readonly reasonLabel: string | null;
  readonly tone: "ok" | "warn" | "neutral";
} {
  switch (completeness) {
    case "singlePage":
      return {
        label: "已加载全部记录",
        reasonLabel: null,
        tone: "ok",
      };
    case "offsetUnverified":
      return {
        label: "已达预期总量（分页期间数据可能有变动）",
        reasonLabel: null,
        tone: "neutral",
      };
    case "truncated": {
      const reasonLabel = describeCapTruncatedReason(truncatedReason);
      return {
        label: "仅展示部分采样数据",
        reasonLabel,
        tone: "warn",
      };
    }
    default:
      return {
        label: completeness ? "统计状态未知" : "等待统计",
        reasonLabel: null,
        tone: "neutral",
      };
  }
}

export function formatCapTps(tps: number | null | undefined): {
  readonly text: string;
  readonly isUnknown: boolean;
  readonly isZero: boolean;
} {
  if (tps === null || tps === undefined || !Number.isFinite(tps)) {
    return { text: "未知", isUnknown: true, isZero: false };
  }
  if (tps === 0) {
    return { text: "0.00 tok/s", isUnknown: false, isZero: true };
  }
  return {
    text: `${tps.toFixed(2)} tok/s`,
    isUnknown: false,
    isZero: false,
  };
}
