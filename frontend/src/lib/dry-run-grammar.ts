import type { DryRunSpec } from "@/bindings/system";

export type DryRunAllowedKey = "client" | "model" | "protocol" | "at";

export type DryRunWireProtocol =
  | "openai_chat"
  | "openai_responses"
  | "anthropic"
  | "gemini";

export type DryRunValidationReason =
  | "query_too_long"
  | "empty_query"
  | "control_character"
  | "forbidden_metacharacter"
  | "secret_token_forbidden"
  | "url_or_path_forbidden"
  | "malformed_token"
  | "unknown_key"
  | "duplicate_key"
  | "invalid_client"
  | "invalid_model"
  | "missing_model"
  | "invalid_protocol"
  | "invalid_rfc3339";

export interface DryRunParseFailure {
  readonly ok: false;
  readonly field: string;
  readonly reason: DryRunValidationReason;
  readonly offset: number;
  readonly message: string;
}

export interface DryRunParseSuccess {
  readonly ok: true;
  readonly spec: DryRunSpec;
}

export type DryRunParseResult = DryRunParseSuccess | DryRunParseFailure;

export interface ParseDryRunOptions {
  /** When true (pre-flight execution), rejects queries without `model=<glob>`. */
  readonly requireModel?: boolean;
}

export const DRY_RUN_MAX_QUERY_LENGTH = 512;

export const DRY_RUN_ALLOWED_KEYS: readonly DryRunAllowedKey[] = [
  "client",
  "model",
  "protocol",
  "at",
] as const;

const FORBIDDEN_SECRET_MARKERS: readonly string[] = [
  "bearer ",
  "basic ",
  "cpa_vk_",
  "sk-",
  "pk_live_",
  "rk_live_",
  "ghp_",
  "gho_",
  "ghu_",
  "ghs_",
  "ghr_",
  "github_pat_",
  "xoxb-",
  "xoxp-",
  "aiza",
  "ya29.",
  "eyj",
] as const;

const FORBIDDEN_METACHARS = new Set([
  "'",
  '"',
  "`",
  ";",
  "|",
  "&",
  "$",
  "(",
  ")",
  "<",
  ">",
  "{",
  "}",
  "[",
  "]",
  "!",
  "#",
  "%",
  "~",
]);

const FORBIDDEN_URL_PATH_MARKERS = ["://", "..", "//"] as const;

const FORMAT_CONTROL_RE = /\p{Cf}/u;

const RFC3339_RE =
  /^(\d{4})-(\d{2})-(\d{2})[Tt](\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(?:[Zz]|([+-])(\d{2}):(\d{2}))$/;

const REASON_MESSAGES: Readonly<Record<DryRunValidationReason, string>> = {
  query_too_long: "测试条件超出 512 字符上限，请精简后再试",
  empty_query: "请选择或输入要测试的模型名称（例如 model=claude-*）",
  control_character: "输入包含换行、制表符或其他不支持的控制字符",
  forbidden_metacharacter: "输入包含不支持的特殊字符或引号",
  secret_token_forbidden: "检测到疑似密钥内容，请勿在测试条件中输入密钥",
  url_or_path_forbidden: "请勿输入网址或文件路径",
  malformed_token: "参数格式无效，请使用 名称=值 的形式并用空格分隔",
  unknown_key: "仅支持 client、model、protocol、at 这四个条件项",
  duplicate_key: "同一个条件项不能重复填写",
  invalid_client: "客户端标识格式无效（仅支持字母、数字及 - _ . :）",
  invalid_model: "模型名称或匹配模式格式无效",
  missing_model: "请选择或输入要测试的模型名称",
  invalid_protocol:
    "协议类型仅支持 openai_chat、openai_responses、anthropic 或 gemini",
  invalid_rfc3339: "时间格式不正确，请填写完整的时间（精确到秒并带时区）",
};

function makeFailure(
  field: string,
  reason: DryRunValidationReason,
  offset: number,
): DryRunParseFailure {
  return {
    ok: false,
    field,
    reason,
    offset,
    message: REASON_MESSAGES[reason],
  };
}

function findSecretMarkerOffset(input: string): number {
  const lower = input.toLowerCase();
  let best = -1;
  for (const marker of FORBIDDEN_SECRET_MARKERS) {
    const idx = lower.indexOf(marker);
    if (idx >= 0 && (best < 0 || idx < best)) {
      best = idx;
    }
  }
  return best;
}

function isControlChar(ch: string, code: number): boolean {
  if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) {
    return true;
  }
  if (code === 0x2028 || code === 0x2029) {
    return true;
  }
  return FORMAT_CONTROL_RE.test(ch);
}

function isAsciiAlpha(code: number): boolean {
  return (code >= 65 && code <= 90) || (code >= 97 && code <= 122);
}

function isAsciiAlnum(code: number): boolean {
  return isAsciiAlpha(code) || (code >= 48 && code <= 57);
}

function hasWindowsDrivePrefix(val: string): boolean {
  return val.length >= 2 && isAsciiAlpha(val.charCodeAt(0)) && val.charCodeAt(1) === 58;
}

export function normalizeDryRunProtocol(raw: string): DryRunWireProtocol | null {
  switch (raw.trim().toLowerCase()) {
    case "openai_chat":
    case "openai":
      return "openai_chat";
    case "openai_responses":
    case "responses":
      return "openai_responses";
    case "anthropic":
      return "anthropic";
    case "gemini":
      return "gemini";
    default:
      return null;
  }
}

function daysInMonth(year: number, month: number): number {
  switch (month) {
    case 2: {
      const leap = (year % 4 === 0 && year % 100 !== 0) || year % 400 === 0;
      return leap ? 29 : 28;
    }
    case 4:
    case 6:
    case 9:
    case 11:
      return 30;
    default:
      return 31;
  }
}

/**
 * Strict RFC3339 / RFC3339Nano timestamp validator matching Go `time.Parse(time.RFC3339Nano, val)`.
 */
export function isValidRFC3339Timestamp(val: string): boolean {
  const match = RFC3339_RE.exec(val);
  if (!match) {
    return false;
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const hour = Number(match[4]);
  const minute = Number(match[5]);
  const second = Number(match[6]);

  if (month < 1 || month > 12) return false;
  if (day < 1 || day > daysInMonth(year, month)) return false;
  if (hour < 0 || hour > 23) return false;
  if (minute < 0 || minute > 59) return false;
  if (second < 0 || second > 59) return false;

  if (match[8] !== undefined) {
    const tzHour = Number(match[9]);
    const tzMin = Number(match[10]);
    if (tzHour < 0 || tzHour > 23 || tzMin < 0 || tzMin > 59) {
      return false;
    }
  }

  return Number.isFinite(Date.parse(val));
}

function validateClientToken(val: string): DryRunValidationReason | null {
  if (!val || val.length > 128) {
    return "invalid_client";
  }
  if (findSecretMarkerOffset(val) >= 0) {
    return "secret_token_forbidden";
  }
  if (
    val.includes("://") ||
    val.includes("..") ||
    val.includes("/") ||
    val.includes("\\")
  ) {
    return "url_or_path_forbidden";
  }
  for (let i = 0; i < val.length; i += 1) {
    const c = val.charCodeAt(i);
    const ch = val[i];
    if (
      isAsciiAlnum(c) ||
      ch === "-" ||
      ch === "_" ||
      ch === "." ||
      ch === ":"
    ) {
      continue;
    }
    return "invalid_client";
  }
  return null;
}

function validateModelToken(val: string): DryRunValidationReason | null {
  if (!val || val.length > 128) {
    return "invalid_model";
  }
  if (findSecretMarkerOffset(val) >= 0) {
    return "secret_token_forbidden";
  }
  const slashCount = val.split("/").length - 1;
  if (
    val.includes("://") ||
    val.includes("..") ||
    val.includes("\\") ||
    val.includes("//") ||
    val.startsWith("/") ||
    val.endsWith("/") ||
    slashCount > 1 ||
    hasWindowsDrivePrefix(val)
  ) {
    return "url_or_path_forbidden";
  }
  for (let i = 0; i < val.length; i += 1) {
    const c = val.charCodeAt(i);
    const ch = val[i];
    if (
      isAsciiAlnum(c) ||
      ch === "-" ||
      ch === "_" ||
      ch === "." ||
      ch === ":" ||
      ch === "*" ||
      ch === "+" ||
      ch === "/"
    ) {
      continue;
    }
    return "invalid_model";
  }
  return null;
}

function scanRawSafety(raw: string): DryRunParseFailure | null {
  for (let i = 0; i < raw.length; i += 1) {
    const ch = raw[i]!;
    const code = raw.charCodeAt(i);
    if (isControlChar(ch, code)) {
      return makeFailure("query", "control_character", i);
    }
    if (FORBIDDEN_METACHARS.has(ch)) {
      return makeFailure("query", "forbidden_metacharacter", i);
    }
    if (ch === "\\") {
      return makeFailure("query", "url_or_path_forbidden", i);
    }
  }

  const secretIdx = findSecretMarkerOffset(raw);
  if (secretIdx >= 0) {
    return makeFailure("query", "secret_token_forbidden", secretIdx);
  }

  for (const marker of FORBIDDEN_URL_PATH_MARKERS) {
    const idx = raw.indexOf(marker);
    if (idx >= 0) {
      return makeFailure("query", "url_or_path_forbidden", idx);
    }
  }

  return null;
}

/**
 * Client-side pre-flight parser matching Go's `ParseDryRunQuery`:
 * `client=<id> model=<glob> protocol=<proto> at=<RFC3339>`
 *
 * Rejects malformed tokens, unknown/duplicate keys, URLs/path traversals,
 * shell metacharacters, control characters, invalid RFC3339 timestamps, and
 * secret-shaped tokens strictly before any backend RPC is invoked.
 */
export function parseDryRunQuery(
  raw: string,
  options?: ParseDryRunOptions,
): DryRunParseResult {
  if (raw.length > DRY_RUN_MAX_QUERY_LENGTH) {
    return makeFailure("query", "query_too_long", DRY_RUN_MAX_QUERY_LENGTH);
  }

  const safetyErr = scanRawSafety(raw);
  if (safetyErr) {
    return safetyErr;
  }

  if (raw.trim().length === 0) {
    return makeFailure("query", "empty_query", 0);
  }

  const spec: DryRunSpec = { query: raw };
  const seen = new Set<string>();

  let i = 0;
  while (i < raw.length) {
    while (i < raw.length && raw[i] === " ") {
      i += 1;
    }
    if (i >= raw.length) {
      break;
    }
    const tokStart = i;
    while (i < raw.length && raw[i] !== " ") {
      i += 1;
    }
    const tok = raw.slice(tokStart, i);
    const eq = tok.indexOf("=");
    if (eq <= 0 || eq === tok.length - 1) {
      const field = eq > 0 ? tok.slice(0, eq) : "query";
      return makeFailure(field, "malformed_token", tokStart);
    }

    const key = tok.slice(0, eq);
    const val = tok.slice(eq + 1);
    const valOffset = tokStart + eq + 1;

    if (val.includes("=")) {
      return makeFailure(key, "malformed_token", valOffset);
    }

    if (
      key !== "client" &&
      key !== "model" &&
      key !== "protocol" &&
      key !== "at"
    ) {
      return makeFailure(key, "unknown_key", tokStart);
    }

    if (seen.has(key)) {
      return makeFailure(key, "duplicate_key", tokStart);
    }
    seen.add(key);

    switch (key) {
      case "client": {
        const reason = validateClientToken(val);
        if (reason) {
          return makeFailure("client", reason, valOffset);
        }
        spec.client = val;
        break;
      }
      case "model": {
        const reason = validateModelToken(val);
        if (reason) {
          return makeFailure("model", reason, valOffset);
        }
        spec.model = val;
        break;
      }
      case "protocol": {
        const normalized = normalizeDryRunProtocol(val);
        if (!normalized) {
          return makeFailure("protocol", "invalid_protocol", valOffset);
        }
        spec.protocol = normalized;
        break;
      }
      case "at": {
        if (!isValidRFC3339Timestamp(val)) {
          return makeFailure("at", "invalid_rfc3339", valOffset);
        }
        spec.at = val;
        break;
      }
    }
  }

  if (options?.requireModel && !spec.model) {
    return makeFailure("model", "missing_model", raw.length);
  }

  return { ok: true, spec };
}

export function formatDryRunFailureSummary(err: DryRunParseFailure): string {
  return err.message;
}
