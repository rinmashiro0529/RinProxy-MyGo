export type ProviderBrand =
  | "openai"
  | "anthropic"
  | "google"
  | "xai"
  | "deepseek"
  | "qwen"
  | "kimi"
  | "glm"
  | "mistral"
  | "meta"
  | "copilot"
  | "devin"
  | "openrouter"
  | "cloudflare"
  | "vertex"
  | "bedrock"
  | "unknown";

export type KnownProviderBrand = Exclude<ProviderBrand, "unknown">;

export interface ProviderBrandMeta {
  readonly id: KnownProviderBrand;
  readonly displayName: string;
  readonly spriteId: `provider-sprite-${KnownProviderBrand}`;
}

export const SUPPORTED_PROVIDER_BRANDS: readonly KnownProviderBrand[] = [
  "openai",
  "anthropic",
  "google",
  "xai",
  "deepseek",
  "qwen",
  "kimi",
  "glm",
  "mistral",
  "meta",
  "copilot",
  "devin",
  "openrouter",
  "cloudflare",
  "vertex",
  "bedrock",
] as const;

export const PROVIDER_BRAND_META: Readonly<Record<KnownProviderBrand, ProviderBrandMeta>> = {
  openai: { id: "openai", displayName: "OpenAI", spriteId: "provider-sprite-openai" },
  anthropic: { id: "anthropic", displayName: "Anthropic", spriteId: "provider-sprite-anthropic" },
  google: { id: "google", displayName: "Google", spriteId: "provider-sprite-google" },
  xai: { id: "xai", displayName: "xAI", spriteId: "provider-sprite-xai" },
  deepseek: { id: "deepseek", displayName: "DeepSeek", spriteId: "provider-sprite-deepseek" },
  qwen: { id: "qwen", displayName: "Qwen", spriteId: "provider-sprite-qwen" },
  kimi: { id: "kimi", displayName: "Kimi", spriteId: "provider-sprite-kimi" },
  glm: { id: "glm", displayName: "GLM", spriteId: "provider-sprite-glm" },
  mistral: { id: "mistral", displayName: "Mistral", spriteId: "provider-sprite-mistral" },
  meta: { id: "meta", displayName: "Meta", spriteId: "provider-sprite-meta" },
  copilot: { id: "copilot", displayName: "Copilot", spriteId: "provider-sprite-copilot" },
  devin: { id: "devin", displayName: "Devin", spriteId: "provider-sprite-devin" },
  openrouter: { id: "openrouter", displayName: "OpenRouter", spriteId: "provider-sprite-openrouter" },
  cloudflare: { id: "cloudflare", displayName: "Cloudflare", spriteId: "provider-sprite-cloudflare" },
  vertex: { id: "vertex", displayName: "Vertex AI", spriteId: "provider-sprite-vertex" },
  bedrock: { id: "bedrock", displayName: "Bedrock", spriteId: "provider-sprite-bedrock" },
};

function normalizeSegment(raw: string | null | undefined): string {
  return (raw ?? "").trim().toLowerCase();
}

function matchBrandToken(token: string): ProviderBrand | null {
  if (!token || token === "unknown" || token === "plugin" || token.startsWith("openai-compat")) {
    return null;
  }
  const leaf = token.includes("/") ? token.slice(token.lastIndexOf("/") + 1) : token;
  const candidates = leaf === token ? [token] : [token, leaf];

  for (const item of candidates) {
    if (
      item === "vertex" ||
      item === "vertex_ai" ||
      item === "vertex-ai" ||
      item === "vertexai" ||
      item === "google-vertex" ||
      item === "gemini-vertex"
    ) {
      return "vertex";
    }
    if (
      item === "bedrock" ||
      item === "aws-bedrock" ||
      item === "amazon-bedrock" ||
      item.startsWith("bedrock-") ||
      item.startsWith("bedrock_")
    ) {
      return "bedrock";
    }
    if (
      item === "openrouter" ||
      item === "open-router" ||
      item.startsWith("openrouter-")
    ) {
      return "openrouter";
    }
    if (
      item === "cloudflare" ||
      item === "cloudflare-workers-ai" ||
      item === "workers-ai" ||
      item === "cf-ai" ||
      item.startsWith("@cf/")
    ) {
      return "cloudflare";
    }
    if (
      item === "copilot" ||
      item === "github-copilot" ||
      item === "gh-copilot" ||
      item.startsWith("copilot-")
    ) {
      return "copilot";
    }
    if (
      item === "devin" ||
      item === "cognition" ||
      item === "cognition-ai" ||
      item.startsWith("devin-")
    ) {
      return "devin";
    }
    if (
      item === "kimi" ||
      item === "moonshot" ||
      item === "moonshot-ai" ||
      item.startsWith("kimi-") ||
      item.startsWith("moonshot-")
    ) {
      return "kimi";
    }
    if (
      item === "glm" ||
      item === "zhipu" ||
      item === "zhipuai" ||
      item === "bigmodel" ||
      item === "chatglm" ||
      item.startsWith("glm-") ||
      item.startsWith("glm4") ||
      item.startsWith("chatglm")
    ) {
      return "glm";
    }
    if (
      item === "anthropic" ||
      item === "claude" ||
      item.startsWith("claude-") ||
      item.startsWith("claude_")
    ) {
      return "anthropic";
    }
    if (
      item === "openai" ||
      item === "codex" ||
      item === "chatgpt" ||
      /^(?:gpt-|o1(?:$|[-._])|o3(?:$|[-._])|o4(?:$|[-._])|codex(?:$|[-._]))/.test(item)
    ) {
      return "openai";
    }
    if (
      item === "google" ||
      item === "gemini" ||
      item === "aistudio" ||
      item === "google-ai-studio" ||
      item.startsWith("gemini-") ||
      item.startsWith("gemma-")
    ) {
      return "google";
    }
    if (item === "xai" || item === "x-ai" || item === "grok" || item.startsWith("grok-")) {
      return "xai";
    }
    if (item === "deepseek" || item === "deepseek-ai" || item.startsWith("deepseek-")) {
      return "deepseek";
    }
    if (
      item === "qwen" ||
      item === "tongyi" ||
      item === "dashscope" ||
      item === "alibaba" ||
      item === "aliyun" ||
      item.startsWith("qwen") ||
      item.startsWith("qwq")
    ) {
      return "qwen";
    }
    if (
      item === "meta" ||
      item === "meta-llama" ||
      item === "llama" ||
      item.startsWith("llama-") ||
      item.startsWith("llama3") ||
      item.startsWith("llama4")
    ) {
      return "meta";
    }
    if (
      item === "mistral" ||
      item === "mistralai" ||
      item.startsWith("mistral-") ||
      item.startsWith("ministral-") ||
      item.startsWith("codestral") ||
      item.startsWith("pixtral")
    ) {
      return "mistral";
    }
  }
  return null;
}

export function resolveProviderBrand(
  provider?: string | null,
  modelId?: string | null,
): ProviderBrand {
  return (
    matchBrandToken(normalizeSegment(provider)) ??
    matchBrandToken(normalizeSegment(modelId)) ??
    "unknown"
  );
}

const DISPLAY_NAME_OVERRIDES: Readonly<Record<string, string>> = {
  anthropic: "Anthropic",
  claude: "Claude",
  openai: "OpenAI",
  codex: "Codex",
  chatgpt: "ChatGPT",
  google: "Google",
  aistudio: "Google",
  "google-ai-studio": "Google",
  gemini: "Gemini",
  vertex: "Vertex AI",
  vertex_ai: "Vertex AI",
  "vertex-ai": "Vertex AI",
  vertexai: "Vertex AI",
  "google-vertex": "Vertex AI",
  "gemini-vertex": "Vertex AI",
  bedrock: "Bedrock",
  "aws-bedrock": "Bedrock",
  "amazon-bedrock": "Bedrock",
  xai: "xAI",
  "x-ai": "xAI",
  grok: "Grok",
  deepseek: "DeepSeek",
  "deepseek-ai": "DeepSeek",
  qwen: "Qwen",
  tongyi: "Qwen",
  dashscope: "Qwen",
  alibaba: "Qwen",
  aliyun: "Qwen",
  kimi: "Kimi",
  moonshot: "Kimi",
  "moonshot-ai": "Kimi",
  glm: "GLM",
  zhipu: "GLM",
  zhipuai: "GLM",
  bigmodel: "GLM",
  chatglm: "GLM",
  meta: "Meta",
  "meta-llama": "Meta",
  llama: "Meta",
  mistral: "Mistral",
  mistralai: "Mistral",
  copilot: "Copilot",
  "github-copilot": "Copilot",
  "gh-copilot": "Copilot",
  devin: "Devin",
  cognition: "Devin",
  "cognition-ai": "Devin",
  openrouter: "OpenRouter",
  "open-router": "OpenRouter",
  cloudflare: "Cloudflare",
  "cloudflare-workers-ai": "Cloudflare",
  "workers-ai": "Cloudflare",
  "cf-ai": "Cloudflare",
  "openai-compatibility": "OpenAI 兼容",
  "openai-compatible": "OpenAI 兼容",
  plugin: "扩展渠道",
};

export function formatProviderDisplayName(
  provider?: string | null,
  fallback = "其他",
): string {
  const trimmed = (provider ?? "").trim();
  const lower = trimmed.toLowerCase();
  if (!lower || lower === "unknown") {
    return fallback;
  }
  const direct = DISPLAY_NAME_OVERRIDES[lower];
  if (direct) {
    return direct;
  }
  if (lower.startsWith("openai-compatible-")) {
    const suffix = trimmed.slice("openai-compatible-".length).trim();
    return suffix ? `兼容 · ${suffix}` : "OpenAI 兼容";
  }
  const brand = matchBrandToken(lower);
  if (brand && brand !== "unknown") {
    return DISPLAY_NAME_OVERRIDES[brand] ?? PROVIDER_BRAND_META[brand].displayName;
  }
  if (/^[a-z][a-z0-9-]*$/.test(trimmed)) {
    return trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
  }
  return trimmed;
}

/** Extracts a clean single-character fallback monogram for unrecognized custom providers. */
export function getProviderFallbackMonogram(
  provider?: string | null,
  modelId?: string | null,
): string | null {
  const raw = (provider ?? "").trim() || (modelId ?? "").trim();
  if (!raw || raw.toLowerCase() === "unknown") {
    return null;
  }
  const cleaned = raw.replace(/^[^a-zA-Z0-9\u4e00-\u9fff]+/, "");
  const first = cleaned.charAt(0);
  return first ? first.toUpperCase() : null;
}
