import { describe, expect, it } from "vitest";
import {
  auditGlobalsCss,
  auditSourceCode,
  RULE_IDS,
} from "../../scripts/taste-gate.mjs";

describe("U01 · TestTasteGate15RulesASTMatrix", () => {
  it("exports all 15 locked rule IDs R01..R15", () => {
    expect(RULE_IDS).toEqual([
      "R01",
      "R02",
      "R03",
      "R04",
      "R05",
      "R06",
      "R07",
      "R08",
      "R09",
      "R10",
      "R11",
      "R12",
      "R13",
      "R14",
      "R15",
    ]);
  });

  it("blocks broken TSX syntax fail-closed instead of silently passing", () => {
    const brokenTsx = [
      'import type { ReactNode } from "react";',
      "export function Broken(): ReactNode {",
      '  return <div className="p-4"><span>unclosed</div>;',
      "}",
    ].join("\n");
    const violations = auditSourceCode(brokenTsx, "src/features/broken.tsx");
    expect(violations.length).toBeGreaterThan(0);
    expect(violations[0].ruleId).toBe("SYNTAX_ERROR");
    expect(violations[0].line).toBe(3);
  });

  const MATRIX: ReadonlyArray<{
    ruleId: string;
    badFile?: string;
    badCode: string;
    expectedLine: number;
    goodFile?: string;
    goodCode: string;
  }> = [
    {
      ruleId: "R01",
      badCode: [
        "export function BadFont() {",
        '  return <p className="text-[13px]" style={{ fontSize: 15 }}>Hi</p>;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "// text-[13px] in comment and plain UI copy must never false-positive",
        "export function GoodFont() {",
        '  const copy = "Use text-[13px] nowhere";',
        '  return <p className="text-body" data-reading-size="15">{copy}</p>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R02",
      badCode: [
        "export function BadScale() {",
        '  return <span className="font-medium text-sm">Label</span>;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "// text-sm in comment is ignored",
        "export function GoodScale() {",
        '  return <span className="font-medium text-meta">Label</span>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R03",
      badCode: [
        "export function BadBox() {",
        '  return <div className="rounded-[7px] shadow-[0_4px_12px_black]" />;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "export function GoodBox() {",
        '  return <div className="rounded-md shadow-raised" />;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R04",
      badCode: [
        'import { motion } from "motion/react";',
        "export function BadMotion({ open }: { open: boolean }) {",
        "  return (",
        '    <div className="transition-opacity duration-200">',
        '      {open && <motion.div transition={{ type: "spring" }} />}',
        "    </div>",
        "  );",
        "}",
      ].join("\n"),
      expectedLine: 4,
      goodFile: "src/components/ui/resizable-handle.tsx",
      goodCode: [
        'import { AnimatePresence, motion } from "motion/react";',
        'import { SPRING_DRAG } from "@/lib/motion-tokens";',
        "export function GoodMotion({ open }: { open: boolean }) {",
        "  return (",
        '    <div className="transition-opacity duration-[var(--dur-fast)]">',
        "      <AnimatePresence>",
        "        {open && <motion.div drag transition={SPRING_DRAG} />}",
        "      </AnimatePresence>",
        "    </div>",
        "  );",
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R05",
      badCode: [
        "export function BadFocus() {",
        '  return <button className="focus:ring-2">Go</button>;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "export function GoodFocus() {",
        '  return <button className="focus-visible:ring-2">Go</button>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R06",
      badCode: [
        "export function BadSelect() {",
        "  return <select><option>v8</option></select>;",
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "// <select> in comment is ignored",
        "export function GoodSelect() {",
        '  return <div data-widget="select">v8</div>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R07",
      badCode: [
        "export function BadColor() {",
        '  return <div className="bg-[#2c2520]" style={{ color: "#ff5500" }} />;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "export function GoodColor() {",
        '  const doc = "Hex #2c2520 in prose is allowed";',
        '  return <div className="bg-surface text-ink">{doc}</div>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R08",
      badFile: "src/features/nexus/node-row.tsx",
      badCode: [
        "export function BadPointer() {",
        '  return <button className="px-2 cursor-pointer">Action</button>;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodFile: "src/components/ui/external-link.tsx",
      goodCode: [
        "export function ExternalLink() {",
        '  return <a className="underline cursor-pointer">Docs</a>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R09",
      badCode: [
        "export function TripleNestedBorders() {",
        "  return (",
        '    <div className="rounded-md border border-line p-4">',
        '      <section className="rounded-sm border border-line p-3">',
        '        <div className="rounded-xs border border-line p-2">Too deep</div>',
        "      </section>",
        "    </div>",
        "  );",
        "}",
      ].join("\n"),
      expectedLine: 5,
      goodCode: [
        "export function TwoBordersWithDivider() {",
        "  return (",
        '    <div className="rounded-md border border-line p-4">',
        '      <div className="border-b border-line pb-2">',
        '        <div className="rounded-sm border border-line p-2">Clean</div>',
        "      </div>",
        "    </div>",
        "  );",
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R10",
      badFile: "src/features/settings/general-panel.tsx",
      badCode: [
        "export function BadAccent() {",
        '  return <div className="bg-accent-fill text-canvas">Overuse</div>;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodFile: "src/components/ui/button.tsx",
      goodCode: [
        "export function PrimaryButton() {",
        '  return <button className="bg-accent-fill text-accent-fill-ink">Save</button>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R11",
      badCode: [
        "export function BareStatusDot() {",
        '  return <span className="h-2 w-2 rounded-full bg-ok-ink" />;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "function CheckIcon() { return <svg />; }",
        "export function AccessibleStatus() {",
        "  return (",
        '    <span data-status-badge="ok">',
        "      <CheckIcon />",
        "      Healthy",
        "    </span>",
        "  );",
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R12",
      badFile: "src/stores/fleet-compare.ts",
      badCode: [
        "export function formatNodeSpend(noOverlap: boolean, costUsd: number) {",
        "  return noOverlap ? 0 : costUsd;",
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodFile: "src/stores/fleet-compare.ts",
      goodCode: [
        "export function sumComparable(rows: Array<{ costUsd: number; noOverlap: boolean; currency: string }>) {",
        '  return rows.filter((r) => !r.noOverlap && r.currency === "USD").reduce((acc, r) => acc + r.costUsd, 0);',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R13",
      badFile: "src/stores/prefs.ts",
      badCode: [
        "export function readIllegalStorage() {",
        '  return window["localStorage"].getItem("token");',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodFile: "src/stores/prefs.ts",
      goodCode: [
        "// window['localStorage'] in comment does not trigger",
        "export function readSafeState(cache: Map<string, string>) {",
        '  return cache.get("theme") ?? "dark";',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R14",
      badCode: [
        "export function IllegalFileAndSecretLog(secretHandle: string, ev: DragEvent) {",
        "  console.log(secretHandle);",
        "  const files = ev.dataTransfer?.files;",
        '  return <input type="file" data-count={files?.length} />;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "// FileReader and <input type='file'> in comments do not trigger",
        "export function SafeAttachmentTrigger({ onPick }: { onPick: () => void }) {",
        '  return <button type="button" onClick={onPick}>Attach via Host</button>;',
        "}",
      ].join("\n"),
    },
    {
      ruleId: "R15",
      badCode: [
        "export function BadPretentiousCopy({ status }: { status: number }) {",
        '  return <button type="button" aria-label="开启直播隐私护盾">飞行记录仪 HTTP {status}</button>;',
        "}",
      ].join("\n"),
      expectedLine: 2,
      goodCode: [
        "const STATUS_LABELS = { completed: '已完成', connected: '已连接' } as const;",
        "export function formatConnectionLabel(state: string): string {",
        '  switch (state) { case "connected": return "已连接"; default: return "未连接"; }',
        "}",
        "export function CleanHumanCopy({ state }: { state: string }) {",
        '  const curlSnippet = "export ANTHROPIC_BASE_URL=http://127.0.0.1:18317";',
        '  return <div data-state="completed" aria-label="开启隐藏敏感信息">{state === "completed" ? STATUS_LABELS.completed : curlSnippet}</div>;',
        "}",
      ].join("\n"),
    },
  ];

  for (const entry of MATRIX) {
    it(`precisely catches ${entry.ruleId} violation with exact line and passes clean positive fixture`, () => {
      const badHits = auditSourceCode(
        entry.badCode,
        entry.badFile ?? "src/features/sample.tsx",
      ).filter((v) => v.ruleId === entry.ruleId);
      expect(badHits.length).toBeGreaterThan(0);
      expect(badHits[0].line).toBe(entry.expectedLine);

      const goodHits = auditSourceCode(
        entry.goodCode,
        entry.goodFile ?? "src/features/sample.tsx",
      ).filter((v) => v.ruleId === entry.ruleId);
      expect(goodHits).toEqual([]);
    });
  }

  it("enforces R07 on globals.css dark OKLCH chroma <= 0.006, monotonic L-1..L3, and bans .brand-canvas-glow", () => {
    const dirtyCss = [
      ".brand-canvas-glow { opacity: 0.4; }",
      ".dark {",
      "  --bg-well: oklch(15.2% 0.015 55);",
      "  --bg-rail: oklch(17.0% 0.003 70);",
      "  --bg-canvas: oklch(16.0% 0.003 70);",
      "  --bg-surface: oklch(21.0% 0.004 70);",
      "  --bg-raised: oklch(23.5% 0.004 70);",
      "  --bg-sheet: oklch(25.0% 0.004 70);",
      "  --bg-popover: oklch(27.0% 0.004 70);",
      "}",
    ].join("\n");
    const badCssHits = auditGlobalsCss(dirtyCss);
    expect(badCssHits.some((v) => v.message.includes("brand-canvas-glow"))).toBe(
      true,
    );
    expect(badCssHits.some((v) => v.message.includes("chroma"))).toBe(true);
    expect(
      badCssHits.some((v) => v.message.includes("strictly increase")),
    ).toBe(true);

    const cleanCss = [
      ".dark {",
      "  --bg-well: oklch(15.2% 0.003 70);",
      "  --bg-rail: oklch(16.8% 0.003 70);",
      "  --bg-canvas: oklch(18.4% 0.003 70);",
      "  --bg-surface: oklch(20.8% 0.004 70);",
      "  --bg-raised: oklch(23.2% 0.004 70);",
      "  --bg-sheet: oklch(25.0% 0.004 70);",
      "  --bg-popover: oklch(27.2% 0.004 70);",
      "}",
    ].join("\n");
    expect(auditGlobalsCss(cleanCss)).toEqual([]);
  });
});
