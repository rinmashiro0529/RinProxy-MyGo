import forbiddenTermsData from "./forbidden-terms.json";

export const ACTION_COPY = {
  sync: "同步",
  forceSync: "强制同步",
  retry: "重试",
  stop: "停止",
  continueGeneration: "继续生成",
  regenerate: "重新生成",
  copy: "复制",
  rename: "重命名",
  delete: "删除",
  changeKey: "更换密钥",
  forgetConnection: "忘记连接",
} as const;

export const STATUS_COPY = {
  connected: "已连接",
  connecting: "连接中",
  disconnected: "未连接",
  low: "偏低",
  overLimit: "已超限",
  unlimited: "不限额",
  unknown: "未知",
} as const;

export const ADVANCED_SECTION_LABEL = "高级与诊断";

export const FORBIDDEN_USER_TERMS: readonly string[] = forbiddenTermsData.terms;

export const FORBIDDEN_USER_PATTERNS: readonly RegExp[] =
  forbiddenTermsData.patterns.map((p) => new RegExp(p, "i"));

export function findForbiddenUserTerms(text: string): string[] {
  const lower = text.toLowerCase();
  const hits = FORBIDDEN_USER_TERMS.filter((term) =>
    lower.includes(term.toLowerCase()),
  );
  for (const pattern of FORBIDDEN_USER_PATTERNS) {
    const match = pattern.exec(text);
    if (match) {
      hits.push(match[0]);
    }
  }
  return hits;
}
