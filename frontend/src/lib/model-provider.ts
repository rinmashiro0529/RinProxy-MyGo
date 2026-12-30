export type InferredModelProvider = "codex" | "claude" | "gemini";

/**
 * Infers the upstream quota channel from a model identifier (Q1 / QUOTA-09).
 * Returns `null` when the model family cannot be attributed cleanly.
 */
export function inferModelProvider(
  modelId: string | null | undefined,
): InferredModelProvider | null {
  const raw = (modelId ?? "").trim().toLowerCase();
  if (!raw) {
    return null;
  }
  const base = raw.includes("/") ? raw.slice(raw.lastIndexOf("/") + 1) : raw;
  if (/^(gpt-|o1($|[-._])|o3($|[-._])|o4($|[-._])|codex)/.test(base)) {
    return "codex";
  }
  if (base === "claude" || base.startsWith("claude-")) {
    return "claude";
  }
  if (base === "gemini" || base.startsWith("gemini-")) {
    return "gemini";
  }
  return null;
}

export function matchesInferredProvider(
  accountProvider: string | null | undefined,
  inferred: InferredModelProvider,
): boolean {
  const normalized = (accountProvider ?? "").trim().toLowerCase();
  if (!normalized) {
    return false;
  }
  switch (inferred) {
    case "codex":
      return normalized === "codex" || normalized === "openai";
    case "claude":
      return normalized === "claude" || normalized === "anthropic";
    case "gemini":
      return (
        normalized === "gemini" ||
        normalized === "google" ||
        normalized.startsWith("gemini-")
      );
  }
}

export function inferredProviderLabel(provider: InferredModelProvider): string {
  switch (provider) {
    case "codex":
      return "Codex";
    case "claude":
      return "Claude";
    case "gemini":
      return "Gemini";
  }
}
