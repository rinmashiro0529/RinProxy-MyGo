const MAX_SANITIZED_TITLE_CHARS = 30;

const CODE_FENCE_LINE_RE = /^(?:`{3,}|~{3,})/;
const PURE_SEPARATOR_LINE_RE = /^(?:[-*_=—–]\s*){3,}$/;
const LEADING_BLOCK_MARKER_RE =
  /^(?:#{1,6}(?:\s+|$)|#{2,6}|#(?=[\u4e00-\u9fff*`_"'“‘《])|>\s*|[-*+]\s+|\d{1,2}(?:[.)．]\s+|、\s*))/;
const TRAILING_ATX_RE = /\s+#{1,6}\s*$/;
const TRAILING_SEPARATOR_FRAGMENT_RE =
  /\s+(?:[-*_]\s*){3,}(?:[\s#].*)?$/;
const INLINE_EMPHASIS_OR_CODE_RE = /\*\*|__|`/g;
const META_COLON_PREFIX_RE =
  /^(?:对话标题|会话标题|标题概括|概括标题|文章标题|标题建议|建议标题|简短标题|总结标题|对话主题|会话主题|主题概括|标题|主题|概括|chat\s+title|conversation\s+title|summary\s+title|title|subject|topic)\s*(?:[:：]\s*|\s+[-—–]\s+)/i;
const META_SPACE_CN_PREFIX_RE =
  /^(?:对话标题|会话标题|标题概括|概括标题|文章标题|标题建议|建议标题|简短标题|总结标题|对话主题|会话主题|主题概括|标题|主题|概括)\s+/;
const ISOLATED_META_WORD_RE =
  /^(?:对话标题|会话标题|标题概括|概括标题|文章标题|标题建议|建议标题|简短标题|总结标题|对话主题|会话主题|主题概括|标题|主题|概括|总结|摘要|chat\s+title|conversation\s+title|summary\s+title|title|subject|topic|summary)$/i;
const MARKDOWN_SYNTAX_RE =
  /[#*_`>\r\n]|^\s*(?:[-*+]|\d{1,2}[.)．、])\s*|(?:^|\s)(?:[-*_]\s*){3,}(?:$|\s)/;

function stripWrappingQuotes(raw: string): string {
  let s = raw.trim();
  let prev = "";
  while (s && s !== prev) {
    prev = s;
    if (s.length >= 2 && s.startsWith('"') && s.endsWith('"') && !s.slice(1, -1).includes('"')) {
      s = s.slice(1, -1).trim();
    } else if (
      s.length >= 2 &&
      s.startsWith("'") &&
      s.endsWith("'") &&
      !s.slice(1, -1).includes("'")
    ) {
      s = s.slice(1, -1).trim();
    } else if (s.startsWith("“") && s.endsWith("”") && !/[“”]/.test(s.slice(1, -1))) {
      s = s.slice(1, -1).trim();
    } else if (s.startsWith("‘") && s.endsWith("’") && !/[‘’]/.test(s.slice(1, -1))) {
      s = s.slice(1, -1).trim();
    } else if (s.startsWith('"') && !s.slice(1).includes('"')) {
      s = s.slice(1).trim();
    } else if (s.endsWith('"') && !s.slice(0, -1).includes('"')) {
      s = s.slice(0, -1).trim();
    } else if (s.startsWith("“") && !/[“”]/.test(s.slice(1))) {
      s = s.slice(1).trim();
    } else if (s.endsWith("”") && !/[“”]/.test(s.slice(0, -1))) {
      s = s.slice(0, -1).trim();
    } else if (s.startsWith("‘") && !/[‘’]/.test(s.slice(1))) {
      s = s.slice(1).trim();
    } else if (s.endsWith("’") && !/[‘’]/.test(s.slice(0, -1))) {
      s = s.slice(0, -1).trim();
    } else if (s.startsWith("'") && !s.slice(1).includes("'")) {
      s = s.slice(1).trim();
    }
  }
  return s;
}

function cleanSingleTitleLine(rawLine: string): string {
  let line = rawLine.trim();
  if (
    !line ||
    CODE_FENCE_LINE_RE.test(line) ||
    PURE_SEPARATOR_LINE_RE.test(line)
  ) {
    return "";
  }

  let prev = "";
  for (let i = 0; i < 8 && line && line !== prev; i += 1) {
    prev = line;
    line = line.replace(/\s+/g, " ").trim();
    if (!line || PURE_SEPARATOR_LINE_RE.test(line)) {
      return "";
    }
    line = line.replace(LEADING_BLOCK_MARKER_RE, "").trim();
    line = line.replace(TRAILING_ATX_RE, "").trim();
    line = line.replace(TRAILING_SEPARATOR_FRAGMENT_RE, "").trim();
    line = line.replace(INLINE_EMPHASIS_OR_CODE_RE, "").trim();
    line = stripWrappingQuotes(line);
    line = line.replace(META_COLON_PREFIX_RE, "").trim();
    line = line.replace(META_SPACE_CN_PREFIX_RE, "").trim();
    line = line.replace(/\s+/g, " ").trim();
  }

  const normalizedMeta = line.replace(/[:：\-—–]+$/, "").trim();
  if (
    !line ||
    PURE_SEPARATOR_LINE_RE.test(line) ||
    ISOLATED_META_WORD_RE.test(normalizedMeta)
  ) {
    return "";
  }

  return line;
}

function truncateTitleChars(text: string, maxChars: number): string {
  const chars = Array.from(text);
  if (chars.length <= maxChars) {
    return text;
  }
  return chars.slice(0, maxChars).join("").trimEnd();
}

/**
 * Sanitizes historical or LLM-generated dirty Markdown conversation titles
 * for clean single-line UI display while preserving paired Chinese book-title
 * marks (`《...》`) and plain user titles.
 */
export function sanitizeConversationTitle(
  raw: string | null | undefined,
): string {
  if (typeof raw !== "string") {
    return "";
  }
  const trimmedRaw = raw.trim();
  if (!trimmedRaw) {
    return "";
  }

  const lines = trimmedRaw.split(/\r?\n/);
  for (const rawLine of lines) {
    const candidate = cleanSingleTitleLine(rawLine);
    if (candidate) {
      return truncateTitleChars(candidate, MAX_SANITIZED_TITLE_CHARS);
    }
  }

  if (!MARKDOWN_SYNTAX_RE.test(trimmedRaw)) {
    return trimmedRaw;
  }

  return "";
}
