import {
  createHighlighterCore,
  type HighlighterCore,
  type ThemeRegistration,
} from "shiki/core";
import { createJavaScriptRegexEngine } from "shiki/engine/javascript";

export interface HighlightTokenSpan {
  readonly content: string;
  readonly lightColor?: string;
  readonly darkColor?: string;
}

/**
 * Calibrated syntax token palettes aligned with Design System 2.0 `L-1 --bg-well`
 * (warm parchment light `oklch(94.6% 0.006 75)` / warm graphite dark `oklch(15.2% 0.003 70)`).
 * Every foreground token satisfies >= 4.8:1 WCAG contrast on `--bg-well`.
 */
export const SHIKI_PALETTE_LIGHT = {
  plain: "#1c1a17",
  comment: "#5e584f",
  keyword: "#a13524",
  string: "#1f6848",
  func: "#5d3ea8",
  type: "#215a9c",
  number: "#8a4d0c",
  property: "#1b636b",
  operator: "#9a3b20",
  tag: "#25663e",
} as const;

export const SHIKI_PALETTE_DARK = {
  plain: "#ece8e0",
  comment: "#9c968d",
  keyword: "#f28a72",
  string: "#76d1a4",
  func: "#c2a8f5",
  type: "#82b9f5",
  number: "#ebb267",
  property: "#6cc9cf",
  operator: "#ee9878",
  tag: "#7fd19a",
} as const;

function buildWarmTheme(
  name: string,
  type: "light" | "dark",
  bg: string,
  palette: typeof SHIKI_PALETTE_LIGHT | typeof SHIKI_PALETTE_DARK,
): ThemeRegistration {
  return {
    name,
    type,
    colors: {
      "editor.background": bg,
      "editor.foreground": palette.plain,
    },
    tokenColors: [
      {
        scope: ["comment", "punctuation.definition.comment", "string.comment"],
        settings: { foreground: palette.comment, fontStyle: "italic" },
      },
      {
        scope: [
          "keyword",
          "storage",
          "storage.type",
          "storage.modifier",
          "keyword.control",
          "keyword.operator.new",
          "keyword.operator.expression",
        ],
        settings: { foreground: palette.keyword },
      },
      {
        scope: [
          "string",
          "string.quoted",
          "string.template",
          "punctuation.definition.string",
          "markup.inserted",
        ],
        settings: { foreground: palette.string },
      },
      {
        scope: [
          "entity.name.function",
          "support.function",
          "meta.function-call",
          "variable.function",
        ],
        settings: { foreground: palette.func },
      },
      {
        scope: [
          "entity.name.type",
          "entity.name.class",
          "entity.name.interface",
          "support.type",
          "support.class",
          "entity.other.inherited-class",
        ],
        settings: { foreground: palette.type },
      },
      {
        scope: [
          "constant",
          "constant.numeric",
          "constant.language",
          "constant.character.escape",
          "variable.other.constant",
          "support.constant",
        ],
        settings: { foreground: palette.number },
      },
      {
        scope: [
          "variable.other.property",
          "variable.other.object.property",
          "meta.object-literal.key",
          "support.type.property-name",
          "entity.other.attribute-name",
        ],
        settings: { foreground: palette.property },
      },
      {
        scope: ["keyword.operator", "punctuation.accessor"],
        settings: { foreground: palette.operator },
      },
      {
        scope: ["entity.name.tag", "support.class.component"],
        settings: { foreground: palette.tag },
      },
      {
        scope: ["variable", "variable.parameter", "meta.definition.variable"],
        settings: { foreground: palette.plain },
      },
    ],
  };
}

const CPA_PARCHMENT_LIGHT = buildWarmTheme(
  "cpa-parchment-light",
  "light",
  "#eeebe4",
  SHIKI_PALETTE_LIGHT,
);

const CPA_GRAPHITE_DARK = buildWarmTheme(
  "cpa-graphite-dark",
  "dark",
  "#0c0b0a",
  SHIKI_PALETTE_DARK,
);

type SupportedLanguage =
  | "typescript"
  | "tsx"
  | "javascript"
  | "go"
  | "json"
  | "bash"
  | "python"
  | "sql"
  | "markdown"
  | "html"
  | "yaml";

const LANGUAGE_ALIASES: Readonly<Record<string, SupportedLanguage>> = {
  ts: "typescript",
  typescript: "typescript",
  tsx: "tsx",
  js: "javascript",
  javascript: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  go: "go",
  golang: "go",
  json: "json",
  jsonc: "json",
  sh: "bash",
  bash: "bash",
  shell: "bash",
  zsh: "bash",
  py: "python",
  python: "python",
  sql: "sql",
  sqlite: "sql",
  md: "markdown",
  markdown: "markdown",
  html: "html",
  xml: "html",
  yml: "yaml",
  yaml: "yaml",
};

const LANGUAGE_LOADERS: Readonly<
  Record<SupportedLanguage, () => Promise<Parameters<HighlighterCore["loadLanguage"]>[0]>>
> = {
  typescript: () => import("shiki/langs/typescript.mjs").then((m) => m.default),
  tsx: () => import("shiki/langs/tsx.mjs").then((m) => m.default),
  javascript: () => import("shiki/langs/javascript.mjs").then((m) => m.default),
  go: () => import("shiki/langs/go.mjs").then((m) => m.default),
  json: () => import("shiki/langs/json.mjs").then((m) => m.default),
  bash: () => import("shiki/langs/bash.mjs").then((m) => m.default),
  python: () => import("shiki/langs/python.mjs").then((m) => m.default),
  sql: () => import("shiki/langs/sql.mjs").then((m) => m.default),
  markdown: () => import("shiki/langs/markdown.mjs").then((m) => m.default),
  html: () => import("shiki/langs/html.mjs").then((m) => m.default),
  yaml: () => import("shiki/langs/yaml.mjs").then((m) => m.default),
};

let highlighterPromise: Promise<HighlighterCore> | null = null;
const loadedLangs = new Set<SupportedLanguage>();

function getHighlighterInstance(): Promise<HighlighterCore> {
  if (!highlighterPromise) {
    highlighterPromise = createHighlighterCore({
      themes: [CPA_PARCHMENT_LIGHT, CPA_GRAPHITE_DARK],
      langs: [],
      engine: createJavaScriptRegexEngine(),
    });
  }
  return highlighterPromise;
}

export function normalizeCodeLanguage(rawLang?: string): SupportedLanguage | null {
  if (!rawLang) {
    return null;
  }
  const key = rawLang.trim().toLowerCase();
  return LANGUAGE_ALIASES[key] ?? null;
}

/**
 * Tokenizes code locally using Shiki's pure-JS regex engine (zero WASM / zero remote assets)
 * and returns structured React-renderable token spans (zero raw HTML injection).
 */
export async function tokenizeCodeOffline(
  code: string,
  rawLang?: string,
): Promise<HighlightTokenSpan[][] | null> {
  const normalized = normalizeCodeLanguage(rawLang);
  if (!normalized) {
    return null;
  }

  const highlighter = await getHighlighterInstance();
  if (!loadedLangs.has(normalized)) {
    const grammar = await LANGUAGE_LOADERS[normalized]();
    await highlighter.loadLanguage(grammar);
    loadedLangs.add(normalized);
  }

  const result = highlighter.codeToTokens(code, {
    lang: normalized,
    themes: {
      light: "cpa-parchment-light",
      dark: "cpa-graphite-dark",
    },
  });

  return result.tokens.map((line) =>
    line.map((token) => ({
      content: token.content,
      lightColor: token.htmlStyle?.color,
      darkColor: token.htmlStyle?.["--shiki-dark"],
    })),
  );
}
