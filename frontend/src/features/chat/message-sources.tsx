import { AlertCircle, Check, Copy, Globe } from "lucide-react";
import { useState } from "react";
import type { Source } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Notice } from "@/components/ui/notice";
import { cn, copyText } from "@/lib/utils";

const SOURCE_PROVIDER_LABELS: Readonly<Record<string, string>> = {
  tavily: "Tavily",
  brave: "Brave",
  exa: "Exa",
  serper: "Serper",
  serpAPI: "SerpApi",
  corefetch: "Core Fetch",
};

function formatSourceProviderLabel(provider?: string): string {
  const trimmed = provider?.trim() ?? "";
  if (!trimmed) {
    return "";
  }
  return SOURCE_PROVIDER_LABELS[trimmed] ?? trimmed;
}

function resolveSourceNumber(source: Source, idx: number): number {
  return typeof source.id === "number" && source.id > 0 ? source.id : idx + 1;
}

/**
 * Web search outcome under the answer body: fixed-template notices, or a compact row of
 * `[n] title` pills. Links are plain text + copy (never `<a href>`, CHAT-13 pending).
 */
export function MessageSources({
  messageId,
  searchStatus,
  searchQuery,
  sources,
  searchNote,
}: {
  messageId: string;
  searchStatus: string;
  searchQuery: string;
  sources: Source[];
  searchNote?: string;
}) {
  const [openIdx, setOpenIdx] = useState<number | null>(null);
  const [copiedIdx, setCopiedIdx] = useState<number | null>(null);

  const hasSources = sources.length > 0;
  const trimmedNote = searchNote?.trim() ?? "";

  if (
    !hasSources &&
    (searchStatus === "searchNotConfigured" || searchStatus === "searchFailed")
  ) {
    if (trimmedNote) {
      return (
        <div
          data-testid={`chat-search-status-${messageId}`}
          data-search-status={searchStatus}
          className="space-y-2"
        >
          <Notice tone="warn" data-testid={`chat-search-note-${messageId}`}>
            {trimmedNote}
          </Notice>
        </div>
      );
    }

    return (
      <div
        data-testid={`chat-search-status-${messageId}`}
        data-search-status={searchStatus}
        className="inline-flex items-center gap-1.5 text-meta text-warn-ink"
      >
        {searchStatus === "searchFailed" ? (
          <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        ) : (
          <Globe className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        )}
        <span>
          {searchStatus === "searchFailed"
            ? "联网搜索请求未成功，本次已退化为无联网搜索回答。"
            : "未配置搜索密钥或默认搜索服务，本次已退化为无联网搜索回答。"}
        </span>
      </div>
    );
  }

  if (!hasSources && searchStatus !== "searchCompleted" && !trimmedNote) {
    return null;
  }

  const effectiveStatus = searchStatus || "searchCompleted";
  const isDegradedWithSources =
    hasSources &&
    (searchStatus === "searchFailed" || searchStatus === "searchNotConfigured");
  const open = openIdx !== null ? sources[openIdx] : undefined;
  const openProviderLabel = open ? formatSourceProviderLabel(open.provider) : "";

  return (
    <div
      data-testid={`chat-search-status-${messageId}`}
      data-search-status={effectiveStatus}
      className="space-y-2"
    >
      {trimmedNote ? (
        <Notice
          tone={isDegradedWithSources ? "warn" : "info"}
          data-testid={`chat-search-note-${messageId}`}
        >
          {trimmedNote}
        </Notice>
      ) : isDegradedWithSources ? (
        <Notice tone="warn" data-testid={`chat-search-note-${messageId}`}>
          部分联网检索步骤未完成，已保留当前获取的参考来源。
        </Notice>
      ) : null}

      {hasSources || searchStatus === "searchCompleted" ? (
        <div className="flex flex-wrap items-center gap-1.5 text-meta">
          <span className="inline-flex items-center gap-1 text-ink-muted">
            <Globe className="h-3.5 w-3.5" aria-hidden="true" />
            {hasSources ? `来源 ${sources.length}` : "未返回可引用的网页"}
          </span>
          {hasSources ? (
            <div
              data-testid={`chat-search-sources-${messageId}`}
              className="contents"
            >
              {sources.map((src, idx) => {
                const citationNumber = resolveSourceNumber(src, idx);
                const providerLabel = formatSourceProviderLabel(src.provider);

                return (
                  <button
                    key={`${src.url}-${idx}`}
                    type="button"
                    data-testid={`chat-web-source-${messageId}-${idx}`}
                    aria-expanded={openIdx === idx}
                    title={src.title}
                    onClick={() => setOpenIdx((v) => (v === idx ? null : idx))}
                    className={cn(
                      "inline-flex max-w-72 items-center gap-1.5 rounded-full border px-2 py-0.5 text-caption transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring",
                      openIdx === idx
                        ? "border-line-strong bg-subtle text-ink"
                        : "border-line bg-surface text-ink-secondary hover:bg-subtle hover:text-ink",
                    )}
                  >
                    <span
                      data-testid={`chat-web-source-num-${messageId}-${idx}`}
                      className="metric-num font-medium text-accent-strong"
                    >
                      {citationNumber}
                    </span>
                    <span className="truncate">{src.title}</span>
                    {src.fetched ? (
                      <span
                        data-testid={`chat-web-source-fetched-${messageId}-${idx}`}
                        className="shrink-0 rounded-xs bg-active-bg px-1 py-px text-caption font-medium text-active-ink"
                      >
                        已阅读
                      </span>
                    ) : null}
                    {providerLabel ? (
                      <span
                        data-testid={`chat-web-source-provider-${messageId}-${idx}`}
                        className="shrink-0 text-caption text-ink-faint"
                      >
                        {providerLabel}
                      </span>
                    ) : null}
                  </button>
                );
              })}
            </div>
          ) : null}
        </div>
      ) : null}

      {searchQuery ? (
        <div className="text-caption text-ink-muted">检索词：{searchQuery}</div>
      ) : null}

      {open && openIdx !== null ? (
        <div
          data-testid={`chat-source-detail-${messageId}-${openIdx}`}
          className="space-y-1.5 rounded-sm border border-line bg-surface px-3 py-2 text-meta"
        >
          <div className="flex items-start justify-between gap-2">
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              <span className="metric-num font-semibold text-accent-strong">
                [{resolveSourceNumber(open, openIdx)}]
              </span>
              <span className="font-medium text-ink">{open.title}</span>
              {open.fetched ? <Badge tone="active">已阅读</Badge> : null}
              {openProviderLabel ? (
                <span className="text-caption text-ink-faint">{openProviderLabel}</span>
              ) : null}
              {open.published ? (
                <span className="metric-num text-caption text-ink-faint">
                  {open.published}
                </span>
              ) : null}
            </div>
            <button
              type="button"
              data-testid={`chat-copy-source-${messageId}-${openIdx}`}
              onClick={() => {
                const idx = openIdx;
                void copyText(open.url).then((ok) => {
                  if (ok) {
                    setCopiedIdx(idx);
                    window.setTimeout(() => setCopiedIdx(null), 1500);
                  }
                });
              }}
              className="inline-flex shrink-0 items-center gap-1 rounded-xs px-1.5 py-0.5 text-caption text-ink-secondary hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
            >
              {copiedIdx === openIdx ? (
                <Check className="h-3 w-3 text-ok-ink" aria-hidden="true" />
              ) : (
                <Copy className="h-3 w-3" aria-hidden="true" />
              )}
              {copiedIdx === openIdx ? "已复制链接" : "复制链接"}
            </button>
          </div>
          <div className="break-all text-caption text-ink-muted">{open.url}</div>
          {open.snippet ? (
            <p className="leading-relaxed text-ink-secondary">{open.snippet}</p>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
