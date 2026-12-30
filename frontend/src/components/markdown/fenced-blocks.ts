/**
 * Pure closed fenced code block scanner aligned 1:1 with Go `internal/core/chat/artifacts.go`.
 *
 * Indexing invariant:
 * - Counts EVERY closed fenced block (` ``` ` or ` ~~~ `, 3+ markers) in document order (0, 1, 2...),
 *   regardless of language.
 * - Ignores trailing unclosed streaming fences (INV-024).
 * - Never executes or parses HTML through the DOM (zero `DOMParser` / `innerHTML`).
 */

export type ArtifactKind = "html" | "svg" | "mermaid";

export interface ClosedFencedBlock {
  /** 0-based index across all closed fenced blocks (matches Go `artifactAt`). */
  blockIndex: number;
  /** 1-based line number of the opening fence line. */
  startLine: number;
  /** 1-based line number of the closing fence line. */
  endLine: number;
  /** Lowercased first info-string token (empty when omitted). */
  language: string;
  /** Previewable artifact kind, or null for non-previewable languages. */
  kind: ArtifactKind | null;
  /** Display title extracted from markup/diagram (empty when not an artifact). */
  title: string;
  /** Raw fenced body between opening and closing lines. */
  code: string;
  /** Number of body lines (`n - start`, matching Go `artifactAt`). */
  lineCount: number;
  /** Display-only hint indicating script or inline event handler presence. */
  hasScript: boolean;
}

const SCRIPT_HINT_RE = /<script|\bon[a-z]+\s*=/i;
const MERMAID_DIAGRAM_RE =
  /^\s*(graph|flowchart|sequenceDiagram|classDiagram|stateDiagram(?:-v2)?|erDiagram|gantt|pie|mindmap|timeline|journey|gitGraph|quadrantChart|requirementDiagram|C4Context|sankey-beta|xychart-beta)\b/m;

const MAX_TITLE_RUNES = 80;

export function normalizeArtifactKind(language?: string): ArtifactKind | null {
  const lower = (language ?? "").trim().toLowerCase();
  if (lower === "html" || lower === "htm") {
    return "html";
  }
  if (lower === "svg") {
    return "svg";
  }
  if (lower === "mermaid") {
    return "mermaid";
  }
  return null;
}

export function hasScriptHint(code: string): boolean {
  return SCRIPT_HINT_RE.test(code);
}

function decodeBasicEntities(raw: string): string {
  return raw.replace(
    /&(#x[0-9a-f]+|#\d+|amp|lt|gt|quot|apos|nbsp);/gi,
    (full, entity: string) => {
      const lower = entity.toLowerCase();
      switch (lower) {
        case "amp":
          return "&";
        case "lt":
          return "<";
        case "gt":
          return ">";
        case "quot":
          return '"';
        case "apos":
          return "'";
        case "nbsp":
          return " ";
        default:
          if (lower.startsWith("#x")) {
            const cp = Number.parseInt(lower.slice(2), 16);
            return Number.isFinite(cp) && cp > 0 && cp <= 0x10ffff
              ? String.fromCodePoint(cp)
              : full;
          }
          if (lower.startsWith("#")) {
            const cp = Number.parseInt(lower.slice(1), 10);
            return Number.isFinite(cp) && cp > 0 && cp <= 0x10ffff
              ? String.fromCodePoint(cp)
              : full;
          }
          return full;
      }
    },
  );
}

function normalizeTitleText(raw: string): string {
  const stripped = decodeBasicEntities(raw.replace(/<[^>]*>/g, ""));
  const collapsed = stripped.trim().replace(/\s+/g, " ");
  if (!collapsed) {
    return "";
  }
  const runes = Array.from(collapsed);
  if (runes.length > MAX_TITLE_RUNES) {
    return runes.slice(0, MAX_TITLE_RUNES).join("");
  }
  return collapsed;
}

export function extractArtifactTitle(kind: ArtifactKind, code: string): string {
  if (kind === "mermaid") {
    const match = MERMAID_DIAGRAM_RE.exec(code);
    return match ? match[1]! : "Mermaid 图表";
  }

  const titleRe = /<title\b[^>]*>([\s\S]*?)<\/title>/gi;
  let titleMatch: RegExpExecArray | null;
  while ((titleMatch = titleRe.exec(code)) !== null) {
    const normalized = normalizeTitleText(titleMatch[1] ?? "");
    if (normalized) {
      return normalized;
    }
  }

  if (kind === "html") {
    const h1Re = /<h1\b[^>]*>([\s\S]*?)<\/h1>/gi;
    let h1Match: RegExpExecArray | null;
    while ((h1Match = h1Re.exec(code)) !== null) {
      const normalized = normalizeTitleText(h1Match[1] ?? "");
      if (normalized) {
        return normalized;
      }
    }
    return "HTML 预览";
  }

  return "SVG 矢量图";
}

/**
 * Scans all closed fenced code blocks in `markdown` following Go `artifactAt` line rules.
 */
export function scanClosedFences(markdown: string): ClosedFencedBlock[] {
  const lines = markdown.replace(/\r\n/g, "\n").split("\n");
  const blocks: ClosedFencedBlock[] = [];

  let marker = "";
  let lang = "";
  let start = 0;
  let openLine = 0;

  for (let n = 0; n < lines.length; n += 1) {
    const line = lines[n]!.trim();
    if (line.length < 3 || (line[0] !== "`" && line[0] !== "~")) {
      continue;
    }
    let k = 1;
    while (k < line.length && line[k] === line[0]) {
      k += 1;
    }
    if (k < 3) {
      continue;
    }

    if (marker === "") {
      marker = line.slice(0, k);
      const rest = line.slice(k).trim();
      lang = rest ? rest.split(/\s+/)[0]!.toLowerCase() : "";
      start = n + 1;
      openLine = n + 1;
      continue;
    }

    if (line[0] !== marker[0] || k < marker.length || k !== line.length) {
      continue;
    }

    marker = "";
    const blockIndex = blocks.length;
    const code = lines.slice(start, n).join("\n");
    const kind = normalizeArtifactKind(lang);
    blocks.push({
      blockIndex,
      startLine: openLine,
      endLine: n + 1,
      language: lang,
      kind,
      title: kind ? extractArtifactTitle(kind, code) : "",
      code,
      lineCount: n - start,
      hasScript: hasScriptHint(code),
    });
  }

  return blocks;
}
