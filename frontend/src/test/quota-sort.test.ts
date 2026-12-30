import { describe, expect, it } from "vitest";
import type { AccountDetailDTO, WindowDTO } from "@/bindings/system";
import {
  resolveDisplayWindows,
  usesFallbackDisplayWindows,
} from "@/features/quota/quota-list-row";
import { formatShortResetTime } from "@/lib/formatters";
import { classifyAccount, sortAccountsForDisplay } from "@/lib/quota-sort";

function win(overrides: Partial<WindowDTO> = {}): WindowDTO {
  return {
    id: "primary",
    title: "5-hour limit",
    durationSeconds: "18000",
    usedFraction: 0.3,
    remainingFraction: 0.7,
    resetAt: "2026-11-29T14:00:00Z",
    allowed: true,
    limitReached: false,
    ...overrides,
  };
}

function account(
  accountId: string,
  displayName: string,
  overrides: Partial<AccountDetailDTO> = {},
): AccountDetailDTO {
  return {
    accountId,
    displayName,
    provider: "codex",
    reader: "codex",
    disabled: false,
    unavailable: false,
    plan: "Pro",
    source: "live",
    fetchedAt: "",
    observedAt: "",
    isStale: false,
    fiveHour: win(),
    sevenDay: win({ id: "secondary", title: "7-day limit" }),
    windows: [],
    metrics: [],
    credits: null,
    lastError: null,
    ...overrides,
  };
}

const RATE_LIMITED = { code: "rateLimited", scope: "upstream", status: 429, retryAt: "" };
const unknownWindow = win({ usedFraction: null, remainingFraction: null, allowed: null, limitReached: null });

describe("sortAccountsForDisplay", () => {
  it("orders error → low (≤ 20% remaining) → normal → disabled", () => {
    const sorted = sortAccountsForDisplay([
      account("disabled", "A 停用", { disabled: true }),
      account("normal", "A 正常"),
      account("low", "A 偏低", { sevenDay: win({ usedFraction: 0.85, remainingFraction: 0.15 }) }),
      account("error", "A 异常", { lastError: RATE_LIMITED }),
      account("unavailable", "B 不可用", { unavailable: true }),
    ]);
    expect(sorted.map((a) => a.accountId)).toEqual([
      "error",
      "unavailable",
      "low",
      "normal",
      "disabled",
    ]);
  });

  it("treats exactly 20% remaining, over-limit and blocked windows as low", () => {
    expect(classifyAccount(account("edge", "x", { fiveHour: win({ usedFraction: null, remainingFraction: 0.2 }) }))).toBe("low");
    expect(classifyAccount(account("over", "x", { fiveHour: win({ usedFraction: 1.25, remainingFraction: 0, limitReached: true }) }))).toBe("low");
    expect(classifyAccount(account("blocked", "x", { fiveHour: win({ allowed: false }) }))).toBe("low");
    expect(classifyAccount(account("extra", "x", { windows: [win({ id: "review", usedFraction: 0.9, remainingFraction: 0.1 })] }))).toBe("low");
    expect(classifyAccount(account("fine", "x", { fiveHour: win({ usedFraction: 0.79, remainingFraction: 0.21 }) }))).toBe("normal");
  });

  it("never counts unknown or missing windows as low (INV-009)", () => {
    expect(classifyAccount(account("unknown", "x", { fiveHour: unknownWindow, sevenDay: unknownWindow }))).toBe("normal");
    expect(classifyAccount(account("missing", "x", { fiveHour: null, sevenDay: null, windows: [] }))).toBe("normal");
  });

  it("keeps disabled last even when it also has an error or low quota", () => {
    const sorted = sortAccountsForDisplay([
      account("disabled-error", "A", { disabled: true, lastError: RATE_LIMITED }),
      account("normal", "Z"),
    ]);
    expect(sorted.map((a) => a.accountId)).toEqual(["normal", "disabled-error"]);
    expect(classifyAccount(sorted[1]!)).toBe("disabled");
  });

  it("breaks ties by display name, then account id, without mutating the input", () => {
    const input = [
      account("c", "Gamma"),
      account("b2", "beta"),
      account("a", "Alpha"),
      account("b1", "Beta"),
      account("n10", "Pool 10"),
      account("n2", "Pool 2"),
    ];
    const snapshot = input.map((a) => a.accountId);
    expect(sortAccountsForDisplay(input).map((a) => a.accountId)).toEqual([
      "a",
      "b1",
      "b2",
      "c",
      "n2",
      "n10",
    ]);
    expect(input.map((a) => a.accountId)).toEqual(snapshot);
  });
});

describe("resolveDisplayWindows & formatShortResetTime (LNK-09 / Step 10.2)", () => {
  it("falls back to the first two entries of account.windows when fiveHour and sevenDay are both null", () => {
    const monthly = win({ id: "monthly", title: "Monthly limit" });
    const bucket2 = win({ id: "sonnet", title: "Sonnet bucket" });
    const bucket3 = win({ id: "opus", title: "Opus bucket" });

    const pluginMulti = account("p-multi", "Plugin Multi", {
      fiveHour: null,
      sevenDay: null,
      windows: [monthly, bucket2, bucket3],
    });
    expect(usesFallbackDisplayWindows(pluginMulti)).toBe(true);
    expect(resolveDisplayWindows(pluginMulti)).toEqual([monthly, bucket2]);

    const pluginSingle = account("p-single", "Plugin Single", {
      fiveHour: null,
      sevenDay: null,
      windows: [monthly],
    });
    expect(usesFallbackDisplayWindows(pluginSingle)).toBe(true);
    expect(resolveDisplayWindows(pluginSingle)).toEqual([monthly, null]);

    // When fiveHour or sevenDay is present, keeps standard primary/secondary slots
    const codexPrimaryOnly = account("c-primary", "Codex Primary", {
      fiveHour: win({ id: "primary" }),
      sevenDay: null,
      windows: [monthly, bucket2],
    });
    expect(usesFallbackDisplayWindows(codexPrimaryOnly)).toBe(false);
    expect(resolveDisplayWindows(codexPrimaryOnly)).toEqual([
      codexPrimaryOnly.fiveHour,
      null,
    ]);

    const emptyAll = account("empty", "Empty", {
      fiveHour: null,
      sevenDay: null,
      windows: [],
    });
    expect(usesFallbackDisplayWindows(emptyAll)).toBe(false);
    expect(resolveDisplayWindows(emptyAll)).toEqual([null, null]);
  });

  it("formats compact short reset labels without clock suffixes to prevent truncation", () => {
    const now = new Date(2026, 10, 29, 18, 0, 0);
    const at = (y: number, mo: number, d: number, h: number, mi = 0) =>
      new Date(y, mo, d, h, mi, 0).toISOString();

    expect(formatShortResetTime(at(2026, 10, 29, 17, 30), now)).toBe("已到重置时间");
    expect(formatShortResetTime(at(2026, 10, 29, 18, 35), now)).toBe("35 分钟后重置");
    expect(formatShortResetTime(at(2026, 10, 29, 22, 0), now)).toBe("4 小时后重置");
    expect(formatShortResetTime(at(2026, 11, 1, 20, 0), now)).toBe("2 天后重置");
    expect(formatShortResetTime(at(2027, 5, 15, 8, 0), now)).toBe("2027 年 6 月 15 日重置");
    expect(formatShortResetTime("", now)).toBe("重置时间未知");
  });
});
