import { describe, expect, it } from "vitest";
import { fuzzyFilter, fuzzyMatch, fuzzyScore } from "@/lib/fuzzy";

describe("lib/fuzzy subsequence matcher (B6)", () => {
  it("matches Chinese subsequences and rejects missing characters", () => {
    expect(fuzzyMatch("设置", "打开设置：连接")?.indices).toEqual([2, 3]);
    expect(fuzzyMatch("开连", "打开设置：连接")?.indices).toEqual([1, 5]);
    expect(fuzzyMatch("设置额度", "打开设置：连接")).toBeNull();
    expect(fuzzyMatch("", "任何文本")).toEqual({ score: 0, indices: [] });
  });

  it("matches English case-insensitively, ignoring query whitespace", () => {
    expect(fuzzyMatch("GPT codex", "gpt-5-codex")).not.toBeNull();
    expect(fuzzyMatch("g5c", "gpt-5-codex")?.indices).toEqual([0, 4, 6]);
    expect(fuzzyMatch("xyz", "gpt-5-codex")).toBeNull();
  });

  it("scores prefix > contiguous substring > scattered subsequence", () => {
    const prefix = fuzzyMatch("同步", "同步额度")!.score;
    const contiguous = fuzzyMatch("同步", "强制同步额度")!.score;
    const scattered = fuzzyMatch("同步", "同时打开步骤")!.score;
    expect(prefix).toBeGreaterThan(contiguous);
    expect(contiguous).toBeGreaterThan(scattered);
  });

  it("rewards word-start (leading) matches over mid-word matches", () => {
    const leading = fuzzyMatch("gc", "gpt-codex")!.score;
    const midWord = fuzzyMatch("gc", "bigpicture")!.score;
    expect(leading).toBeGreaterThan(midWord);
  });

  it("takes the best score across fields and filters/sorts items stably", () => {
    expect(fuzzyScore("model", ["gpt-5", "model 模型"])).not.toBeNull();
    expect(fuzzyScore("qq", ["gpt-5", "claude"])).toBeNull();

    const items = ["打开设置：外观", "新建对话", "打开设置：连接", "同步额度"];
    expect(fuzzyFilter(items, "设置", (s) => [s])).toEqual([
      "打开设置：外观",
      "打开设置：连接",
    ]);
    expect(fuzzyFilter(items, "", (s) => [s])).toEqual(items);
    expect(fuzzyFilter(items, "对话", (s) => [s])).toEqual(["新建对话"]);
  });
});
