import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import {
  SHIKI_PALETTE_DARK,
  SHIKI_PALETTE_LIGHT,
} from "@/components/markdown/shiki-highlighter";

const css = readFileSync(
  resolve(dirname(fileURLToPath(import.meta.url)), "../styles/globals.css"),
  "utf8",
);

interface RgbaColor {
  readonly r: number;
  readonly g: number;
  readonly b: number;
  readonly a: number;
}

interface ParsedOklch {
  readonly l: number;
  readonly c: number;
  readonly h: number;
  readonly a: number;
}

function parseBlock(
  selector: ":root" | ".dark" | "@theme",
): Record<string, string> {
  const escaped = selector.replace(".", "\\.");
  const match = new RegExp(`(?:^|\\n)${escaped}\\s*\\{([^}]*)\\}`).exec(css);
  if (!match) {
    throw new Error(`missing ${selector} block in globals.css`);
  }
  const vars: Record<string, string> = {};
  for (const decl of match[1]!.matchAll(/--([\w-]+)\s*:\s*([^;]+);/g)) {
    vars[decl[1]!] = decl[2]!.trim();
  }
  return vars;
}

function resolveRawValue(vars: Record<string, string>, name: string): string {
  let value = vars[name];
  for (let depth = 0; value && depth < 6; depth++) {
    const ref = /^var\(--([\w-]+)\)$/.exec(value);
    if (!ref) break;
    value = vars[ref[1]!];
  }
  if (!value) {
    throw new Error(`missing CSS variable --${name}`);
  }
  return value.trim();
}

function parseOklch(raw: string): ParsedOklch | null {
  const match =
    /^oklch\(\s*([\d.]+)(%?)\s+([\d.]+)\s+([\d.]+)(?:\s*\/\s*([\d.]+)(%?))?\s*\)$/i.exec(
      raw.trim(),
    );
  if (!match) {
    return null;
  }
  const l = match[2] === "%" ? Number(match[1]) / 100 : Number(match[1]);
  const c = Number(match[3]);
  const h = Number(match[4]);
  const a =
    match[5] !== undefined
      ? match[6] === "%"
        ? Number(match[5]) / 100
        : Number(match[5])
      : 1;
  return { l, c, h, a };
}

function clamp01(value: number): number {
  return Math.min(1, Math.max(0, value));
}

function linearToSrgb(c: number): number {
  const clamped = clamp01(c);
  return clamped <= 0.0031308
    ? 12.92 * clamped
    : 1.055 * clamped ** (1 / 2.4) - 0.055;
}

function srgbToLinear(c: number): number {
  const clamped = clamp01(c);
  return clamped <= 0.04045 ? clamped / 12.92 : ((clamped + 0.055) / 1.055) ** 2.4;
}

function parseColorToRgba(raw: string): RgbaColor {
  const trimmed = raw.trim();

  const oklch = parseOklch(trimmed);
  if (oklch) {
    const hRad = (oklch.h * Math.PI) / 180;
    const aAxis = oklch.c * Math.cos(hRad);
    const bAxis = oklch.c * Math.sin(hRad);
    const l_ = oklch.l + 0.3963377774 * aAxis + 0.2158037573 * bAxis;
    const m_ = oklch.l - 0.1055613458 * aAxis - 0.0638541728 * bAxis;
    const s_ = oklch.l - 0.0894841775 * aAxis - 1.291485548 * bAxis;
    const l3 = l_ ** 3;
    const m3 = m_ ** 3;
    const s3 = s_ ** 3;
    const rLin = +4.0767416621 * l3 - 3.3077115913 * m3 + 0.2309699292 * s3;
    const gLin = -1.2684380046 * l3 + 2.6097574011 * m3 - 0.3413193965 * s3;
    const bLin = -0.0041960863 * l3 - 0.7034186147 * m3 + 1.707614701 * s3;
    return {
      r: linearToSrgb(rLin),
      g: linearToSrgb(gLin),
      b: linearToSrgb(bLin),
      a: oklch.a,
    };
  }

  if (/^#[0-9a-f]{6}$/i.test(trimmed)) {
    return {
      r: parseInt(trimmed.slice(1, 3), 16) / 255,
      g: parseInt(trimmed.slice(3, 5), 16) / 255,
      b: parseInt(trimmed.slice(5, 7), 16) / 255,
      a: 1,
    };
  }

  const rgbSpace =
    /^rgba?\(\s*([\d.]+)\s+([\d.]+)\s+([\d.]+)(?:\s*\/\s*([\d.]+)(%?))?\s*\)$/i.exec(
      trimmed,
    );
  if (rgbSpace) {
    const a =
      rgbSpace[4] !== undefined
        ? rgbSpace[5] === "%"
          ? Number(rgbSpace[4]) / 100
          : Number(rgbSpace[4])
        : 1;
    return {
      r: Number(rgbSpace[1]) / 255,
      g: Number(rgbSpace[2]) / 255,
      b: Number(rgbSpace[3]) / 255,
      a,
    };
  }

  const rgbComma =
    /^rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)(?:\s*,\s*([\d.]+))?\s*\)$/i.exec(
      trimmed,
    );
  if (rgbComma) {
    return {
      r: Number(rgbComma[1]) / 255,
      g: Number(rgbComma[2]) / 255,
      b: Number(rgbComma[3]) / 255,
      a: rgbComma[4] !== undefined ? Number(rgbComma[4]) : 1,
    };
  }

  throw new Error(`Unsupported color syntax in globals.css: ${raw}`);
}

function compositeOver(fg: RgbaColor, bg: RgbaColor): RgbaColor {
  const a = clamp01(fg.a);
  return {
    r: fg.r * a + bg.r * (1 - a),
    g: fg.g * a + bg.g * (1 - a),
    b: fg.b * a + bg.b * (1 - a),
    a: 1,
  };
}

function relativeLuminance(color: RgbaColor): number {
  const r = srgbToLinear(color.r);
  const g = srgbToLinear(color.g);
  const b = srgbToLinear(color.b);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrastRatio(a: RgbaColor, b: RgbaColor): number {
  const la = relativeLuminance(a);
  const lb = relativeLuminance(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

const ELEVATION_LADDER = [
  "bg-well",
  "bg-rail",
  "bg-canvas",
  "bg-surface",
  "bg-raised",
  "bg-sheet",
  "bg-popover",
] as const;

const TEXT_TOKENS = {
  ink: "ink-primary",
  "ink-secondary": "ink-secondary",
  "ink-muted": "ink-muted",
  "accent-strong": "accent-strong",
  "ok-ink": "status-ok-ink",
  "active-ink": "status-active-ink",
  "cooldown-ink": "status-cooldown-ink",
  "warn-ink": "status-warn-ink",
  "danger-ink": "status-danger-ink",
  "neutral-ink": "status-neutral-ink",
} as const;

const STATUS_TINT_PAIRS = [
  { fg: "status-ok-ink", bg: "status-ok-bg" },
  { fg: "status-active-ink", bg: "status-active-bg" },
  { fg: "status-cooldown-ink", bg: "status-cooldown-bg" },
  { fg: "status-warn-ink", bg: "status-warn-bg" },
  { fg: "status-danger-ink", bg: "status-danger-bg" },
  { fg: "status-neutral-ink", bg: "status-neutral-bg" },
] as const;

const light = parseBlock(":root");
const darkRaw = parseBlock(".dark");
const dark = { ...light, ...darkRaw };
const theme = parseBlock("@theme");

describe("Design System 2.0 tokens: OKLCH elevation ladder, 5-state semantics, typography, motion & U02 WCAG AA Alpha gate", () => {
  it("computes exact WCAG ratios and catches intentionally low-contrast negative fixtures (U02 sensitivity)", () => {
    expect(
      contrastRatio(parseColorToRgba("#000000"), parseColorToRgba("#ffffff")),
    ).toBeCloseTo(21, 5);
    expect(
      contrastRatio(parseColorToRgba("#ffffff"), parseColorToRgba("#ffffff")),
    ).toBeCloseTo(1, 5);

    // Deliberate low-contrast negative fixture verifies the math gate rejects violations.
    const lowContrastFg = parseColorToRgba("oklch(62% 0.01 70)");
    const lowContrastBg = parseColorToRgba("oklch(70% 0.01 70)");
    expect(contrastRatio(lowContrastFg, lowContrastBg)).toBeLessThan(2.0);
  });

  it("removes deprecated .brand-canvas-glow and .safe-pb rules and defines native shell, reading tiers, and reduced-motion pulse", () => {
    expect(css).not.toContain(".brand-canvas-glow");
    expect(css).not.toContain(".safe-pb");

    expect(css).toContain(".native-top-shell");
    expect(css).toContain("height: 40px;");
    expect(css).toContain("--app-region: drag;");
    expect(css).toContain("view-transition-name: none;");

    expect(css).toContain('[data-reading-size="14"]');
    expect(css).toContain('[data-reading-size="15"]');
    expect(css).toContain('[data-reading-size="16"]');
    expect(css).toContain("text-autospace: normal");
    expect(css).toContain("text-wrap: balance");
    expect(css).toContain("tabular-nums");

    expect(css).toContain("reduced-motion-pulse");
    expect(css).toMatch(/\.animate-spin,\s*\[data-loading-indicator="true"\]/);
    expect(css).toContain("opacity: 0.32;");
  });

  it("enforces strictly monotonic 7-level OKLCH elevation ladder in both themes and C <= 0.005 on all dark --bg-* surfaces", () => {
    expect(resolveRawValue(light, "bg-well")).toBe("oklch(94.6% 0.006 75)");
    expect(resolveRawValue(dark, "bg-well")).toBe("oklch(15.2% 0.003 70)");
    expect(resolveRawValue(light, "elevation-well")).toBe(
      "inset 0 1px 2px rgb(0 0 0 / 18%)",
    );
    expect(resolveRawValue(dark, "elevation-well")).toBe(
      "inset 0 1px 2px rgb(0 0 0 / 18%)",
    );

    // Dark cards use micro top inner highlight instead of dark outer drop shadow.
    expect(resolveRawValue(dark, "elevation-raised")).toContain(
      "inset 0 1px 0 rgb(255 255 255 / 5%)",
    );
    expect(resolveRawValue(dark, "elevation-raised")).not.toContain(
      "rgba(0, 0, 0",
    );

    for (const [mode, vars] of [
      ["light", light],
      ["dark", dark],
    ] as const) {
      const lightnesses = ELEVATION_LADDER.map((token) => {
        const parsed = parseOklch(resolveRawValue(vars, token));
        expect(parsed, `${mode} --${token} must be OKLCH`).not.toBeNull();
        return parsed!.l;
      });
      for (let i = 1; i < lightnesses.length; i++) {
        expect(
          lightnesses[i]!,
          `${mode}: ${ELEVATION_LADDER[i]} must be lighter than ${ELEVATION_LADDER[i - 1]}`,
        ).toBeGreaterThan(lightnesses[i - 1]!);
      }
    }

    // Hard dark-mode chroma budget: every neutral --bg-* variable in .dark must have C <= 0.005
    for (const [key, value] of Object.entries(darkRaw)) {
      if (!key.startsWith("bg-")) continue;
      const resolved = resolveRawValue(dark, key);
      const parsed = parseOklch(resolved);
      expect(parsed, `.dark --${key} must be OKLCH (got ${resolved})`).not.toBeNull();
      expect(
        parsed!.c,
        `.dark --${key} chroma ${parsed!.c} exceeds 0.005`,
      ).toBeLessThanOrEqual(0.005);
    }
  });

  it("defines 7-level Design System 2.0 type scale, snappy motion tokens, and isolated chart/drop-target tokens", () => {
    expect(theme["text-micro"]).toBe("11px");
    expect(theme["text-meta"]).toBe("12px");
    expect(theme["text-ui"]).toBe("13.5px");
    expect(theme["text-reading"]).toBe("15px");
    expect(theme["text-section"]).toBe("16px");
    expect(theme["text-page"]).toBe("20px");
    expect(theme["text-kpi"]).toBe("28px");

    expect(light["dur-instant"]).toBe("80ms");
    expect(light["dur-fast"]).toBe("140ms");
    expect(light["dur-base"]).toBe("180ms");
    expect(light["dur-layout"]).toBe("220ms");
    expect(light["dur-exit"]).toBe("100ms");
    expect(light["ease-snappy"]).toBe("cubic-bezier(0.19, 1, 0.22, 1)");
    expect(light["ease-exit"]).toBe("cubic-bezier(0.4, 0, 1, 1)");

    for (const vars of [light, dark]) {
      const palette = Array.from({ length: 8 }, (_, i) =>
        resolveRawValue(vars, `chart-${i + 1}`),
      );
      expect(new Set(palette).size).toBe(8);
      expect(parseOklch(resolveRawValue(vars, "chart-cold-input"))).not.toBeNull();
      expect(parseOklch(resolveRawValue(vars, "border-drop-target"))).not.toBeNull();
    }
  });

  it("passes U02 dual-theme WCAG AA contrast across all solid surfaces, alpha-composited status pills, primary buttons, and focus rings", () => {
    for (const [mode, vars] of [
      ["light", light],
      ["dark", dark],
    ] as const) {
      // 1. All 10 foreground semantic inks across all 7 elevation levels + --bg-subtle
      const surfaces = [...ELEVATION_LADDER, "bg-subtle"] as const;
      for (const [fgLabel, fgVar] of Object.entries(TEXT_TOKENS)) {
        const fg = parseColorToRgba(resolveRawValue(vars, fgVar));
        for (const bgVar of surfaces) {
          const bg = parseColorToRgba(resolveRawValue(vars, bgVar));
          const ratio = contrastRatio(fg, bg);
          expect(
            ratio,
            `${mode}: ${fgLabel} on ${bgVar} = ${ratio.toFixed(2)}`,
          ).toBeGreaterThanOrEqual(4.5);
        }
      }

      // 2. Alpha-composited five-state status pills over canvas, surface, raised, and popover
      for (const { fg: fgVar, bg: tintVar } of STATUS_TINT_PAIRS) {
        const fg = parseColorToRgba(resolveRawValue(vars, fgVar));
        const tint = parseColorToRgba(resolveRawValue(vars, tintVar));
        for (const baseVar of [
          "bg-canvas",
          "bg-surface",
          "bg-raised",
          "bg-popover",
        ] as const) {
          const base = parseColorToRgba(resolveRawValue(vars, baseVar));
          const composited = compositeOver(tint, base);
          const ratio = contrastRatio(fg, composited);
          expect(
            ratio,
            `${mode}: ${fgVar} on alpha(${tintVar} over ${baseVar}) = ${ratio.toFixed(2)}`,
          ).toBeGreaterThanOrEqual(4.5);
        }
      }

      // 3. Primary terracotta CTA contrast >= 4.5:1 and focus ring >= 3.0:1
      const btnFg = parseColorToRgba(resolveRawValue(vars, "accent-fill-ink"));
      const btnBg = parseColorToRgba(resolveRawValue(vars, "accent-fill"));
      expect(contrastRatio(btnFg, btnBg)).toBeGreaterThanOrEqual(4.5);

      const focusRing = parseColorToRgba(resolveRawValue(vars, "focus-ring"));
      const canvasBg = parseColorToRgba(resolveRawValue(vars, "bg-canvas"));
      const surfaceBg = parseColorToRgba(resolveRawValue(vars, "bg-surface"));
      expect(contrastRatio(focusRing, canvasBg)).toBeGreaterThanOrEqual(3.0);
      expect(contrastRatio(focusRing, surfaceBg)).toBeGreaterThanOrEqual(3.0);
    }
  });

  it("ensures every Shiki syntax highlight color reaches >= 4.8:1 on L-1 --bg-well in both themes", () => {
    const lightWell = parseColorToRgba(resolveRawValue(light, "bg-well"));
    for (const [token, hex] of Object.entries(SHIKI_PALETTE_LIGHT)) {
      const ratio = contrastRatio(parseColorToRgba(hex), lightWell);
      expect(
        ratio,
        `light Shiki ${token} (${hex}) on --bg-well = ${ratio.toFixed(2)}`,
      ).toBeGreaterThanOrEqual(4.8);
    }

    const darkWell = parseColorToRgba(resolveRawValue(dark, "bg-well"));
    for (const [token, hex] of Object.entries(SHIKI_PALETTE_DARK)) {
      const ratio = contrastRatio(parseColorToRgba(hex), darkWell);
      expect(
        ratio,
        `dark Shiki ${token} (${hex}) on --bg-well = ${ratio.toFixed(2)}`,
      ).toBeGreaterThanOrEqual(4.8);
    }
  });

  it("reserves MyGo native window caption insets (--mygo-titlebar-*) in .native-top-shell and slide-over sheets so Windows/macOS controls never overlap TopBar buttons", () => {
    const topBarTsx = readFileSync(
      resolve(dirname(fileURLToPath(import.meta.url)), "../layouts/top-bar.tsx"),
      "utf8",
    );
    expect(css).toContain("--mygo-titlebar-inset-left");
    expect(css).toContain("--mygo-titlebar-inset-right");
    expect(css).toContain("--mygo-titlebar-controls-bottom");
    expect(css).toContain(".native-sheet-offset");
    expect(topBarTsx).toContain("native-top-shell");
    const headerMatch = /<header[\s\S]*?>/.exec(topBarTsx);
    expect(headerMatch?.[0] ?? "").not.toMatch(/\b(?:px|pl|pr)-\d/);
  });
});
