import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  buildSyntheticCapRequestRows,
  VirtualRequestsTable,
} from "@/components/virtual/virtual-requests-table";
import { findForbiddenUserTerms } from "@/lib/copy";
import {
  formatCompactDecimal,
  formatExactUInt64,
  formatQuotaRatio,
  formatRelativeTime,
  formatResetTime,
  formatUsdAmount,
} from "@/lib/formatters";

describe("5,000-row virtual CAP table & exact UInt64 / tri-state formatters", () => {
  it("preserves exact UInt64 strings above 2^53-1 and separates unknown vs zero vs unlimited", () => {
    // 2^64 - 1 exact string formatting
    const maxU64 = formatExactUInt64("18446744073709551615");
    expect(maxU64.text).toBe("18,446,744,073,709,551,615");
    expect(maxU64.isUnknown).toBe(false);
    expect(maxU64.isZero).toBe(false);

    // Zero vs Unknown
    expect(formatExactUInt64("0")).toEqual({
      text: "0",
      isUnknown: false,
      isZero: true,
    });
    expect(formatExactUInt64(null)).toEqual({
      text: "未知",
      isUnknown: true,
      isZero: false,
    });
    expect(formatUsdAmount(0)).toEqual({
      text: "$0.00",
      isUnknown: false,
      isZero: true,
    });
    expect(formatUsdAmount(null)).toEqual({
      text: "未知",
      isUnknown: true,
      isZero: false,
    });

    // Codex 125% finite used > 100% clamps remaining to 0%
    const overQuota = formatQuotaRatio({ kind: "finite", value: 1.25 });
    expect(overQuota.primary).toBe("125%");
    expect(overQuota.clampedRemainingPercent).toBe(0);
    expect(overQuota.exceeded).toBe(true);
  });

  it("mounts only a small virtualized subset of 5,000 rows while displaying exact UInt64 and unknown/zero cells", () => {
    const rows = buildSyntheticCapRequestRows(5000);
    expect(rows).toHaveLength(5000);

    const { container } = render(<VirtualRequestsTable rows={rows} />);

    // Production filter capsules + model filter input + back-to-top button; zero M0 drill controls
    expect(screen.getByRole("button", { name: "全部" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "仅失败" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "流式" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "单次" })).toBeInTheDocument();
    expect(screen.getByTestId("virtual-requests-search-input")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "回到顶部" })).toBeInTheDocument();
    expect(screen.queryByText("含精确零值 (0)")).toBeNull();
    expect(screen.queryByText("含未知占位 (null)")).toBeNull();
    expect(screen.queryByRole("button", { name: "中位" })).toBeNull();

    const mountedEl = screen.getByTestId("virtual-mounted-count");
    expect(mountedEl.closest(".sr-only")).not.toBeNull();
    const mountedCount = Number(mountedEl.textContent);
    expect(mountedCount).toBeGreaterThan(5);
    expect(mountedCount).toBeLessThan(40);

    // Row #1 has exact UInt64.max string "18446744073709551615" (no float rounding to ...1616 or ...2000!)
    const exactMaxCell = container.querySelector(
      '[data-exact-uint64="18446744073709551615"]',
    );
    expect(exactMaxCell).not.toBeNull();
    expect(exactMaxCell).toHaveTextContent("18446744073709551615");

    // Row #4 (i=3) has nil sequence -> rendered with clean Chinese copy, free of forbidden jargon
    expect(screen.getAllByText("无流水号").length).toBeGreaterThan(0);
    expect(findForbiddenUserTerms(container.textContent ?? "")).toEqual([]);

    // Both "0" / "$0.00" and "未知" appear distinctly in the visible viewport
    expect(screen.getAllByText("$0.00").length).toBeGreaterThan(0);
    expect(screen.getAllByText("未知").length).toBeGreaterThan(0);

    // Filter to failed / stream / non-stream + model keyword works and stays virtualized
    fireEvent.click(screen.getByRole("button", { name: "仅失败" }));
    const failedMounted = Number(
      screen.getByTestId("virtual-mounted-count").textContent,
    );
    expect(failedMounted).toBeGreaterThan(0);
    expect(failedMounted).toBeLessThan(40);

    fireEvent.click(screen.getByRole("button", { name: "流式" }));
    expect(
      Number(screen.getByTestId("virtual-mounted-count").textContent),
    ).toBeLessThan(40);

    fireEvent.click(screen.getByRole("button", { name: "单次" }));
    expect(
      Number(screen.getByTestId("virtual-mounted-count").textContent),
    ).toBeLessThan(40);

    fireEvent.click(screen.getByRole("button", { name: "全部" }));
    fireEvent.change(screen.getByTestId("virtual-requests-search-input"), {
      target: { value: "claude-sonnet-4" },
    });
    expect(
      Number(screen.getByTestId("virtual-mounted-count").textContent),
    ).toBeLessThan(40);
  });

  it("compacts UInt64 decimal strings for display without losing the exact value (INV-015/033)", () => {
    const maxU64 = "18446744073709551615";
    expect(formatCompactDecimal(maxU64)).toBe("18,446,744 万亿");
    expect(formatExactUInt64(maxU64).text).toBe("18,446,744,073,709,551,615");

    // 2^53 + 1 would round to ...992 through Number; string slicing keeps it exact
    expect(formatCompactDecimal("9007199254740993")).toBe("9,007 万亿");
    expect(formatExactUInt64("9007199254740993").text).toBe("9,007,199,254,740,993");

    expect(formatCompactDecimal("9053000")).toBe("905 万");
    expect(formatCompactDecimal("123456789")).toBe("1.2 亿");
    expect(formatCompactDecimal("100000000")).toBe("1 亿");
    expect(formatCompactDecimal("12000")).toBe("1.2 万");
    expect(formatCompactDecimal("9999")).toBe("9,999");
    expect(formatCompactDecimal("0")).toBe("0");
    expect(formatCompactDecimal(null)).toBe("未知");
    expect(formatCompactDecimal("-1")).toBe("数值格式无效");
    expect(formatCompactDecimal("1e9")).toBe("数值格式无效");
  });

  it("formats reset times relative to local now across 5 boundaries", () => {
    const now = new Date(2026, 10, 29, 18, 0, 0);
    const at = (y: number, mo: number, d: number, h: number, mi = 0) =>
      new Date(y, mo, d, h, mi, 0).toISOString();

    // 1. Past
    expect(formatResetTime(at(2026, 10, 29, 17, 30), now)).toBe("已到重置时间");
    // 2. Under one hour
    expect(formatResetTime(at(2026, 10, 29, 18, 35), now)).toBe(
      "35 分钟后重置 · 今天 18:35",
    );
    // 3. Later today
    expect(formatResetTime(at(2026, 10, 29, 22, 0), now)).toBe(
      "4 小时后重置 · 今天 22:00",
    );
    // 4. Tomorrow (within 24h)
    expect(formatResetTime(at(2026, 10, 30, 4, 0), now)).toBe(
      "10 小时后重置 · 明天 04:00",
    );
    // 5. Beyond 24h, same year vs. crossing the year
    expect(formatResetTime(at(2026, 11, 3, 8, 0), now)).toBe("12 月 3 日 08:00 重置");
    expect(formatResetTime(at(2027, 0, 2, 8, 0), now)).toBe(
      "2027 年 1 月 2 日 08:00 重置",
    );

    expect(formatResetTime("", now)).toBe("重置时间未知");
    expect(formatResetTime("not-a-date", now)).toBe("重置时间未知");
  });

  it("formats relative time in both directions", () => {
    const now = new Date("2026-11-29T10:00:00Z");
    expect(formatRelativeTime("2026-11-29T10:00:03Z", now)).toBe("刚刚");
    expect(formatRelativeTime("2026-11-29T09:57:00Z", now)).toBe("3 分钟前");
    expect(formatRelativeTime("2026-11-29T12:00:00Z", now)).toBe("2 小时后");
    expect(formatRelativeTime("2026-11-26T10:00:00Z", now)).toBe("3 天前");
    expect(formatRelativeTime(null, now)).toBe("时间未知");
  });
});
