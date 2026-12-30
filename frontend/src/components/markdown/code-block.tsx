import {
  AppWindow,
  Check,
  ChevronDown,
  ChevronUp,
  Code2,
  Copy,
  GitBranch,
  PictureInPicture2,
  Play,
  Shapes,
  WrapText,
} from "lucide-react";
import { type CSSProperties, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/components/ui/hover-card";
import { IconButton } from "@/components/ui/icon-button";
import { cn } from "@/lib/utils";
import { type PreviewMode, usePreviewStore } from "@/stores/preview-store";
import {
  type ArtifactKind,
  extractArtifactTitle,
  hasScriptHint,
  normalizeArtifactKind,
} from "./fenced-blocks";
import {
  type HighlightTokenSpan,
  normalizeCodeLanguage,
  tokenizeCodeOffline,
} from "./shiki-highlighter";

/** Blocks longer than this start collapsed. */
export const CODE_COLLAPSE_THRESHOLD_LINES = 30;
const COLLAPSED_PREVIEW_LINES = 12;

const UNCLOSED_FENCE_LABEL = "未闭合流式围栏 · 仅源码展示";
const HTML_SOURCE_ONLY_LABEL = "仅源码展示与复制";
const HTML_SOURCE_ONLY_NOTICE =
  "静态安全视图：已闭合 HTML 代码块仅提供源码浏览与一键复制，不执行脚本或挂载网页预览。";

const ARTIFACT_KIND_LABEL: Readonly<Record<ArtifactKind, string>> = {
  html: "HTML",
  svg: "SVG",
  mermaid: "Mermaid",
};

function ArtifactKindIcon({ kind, className }: { kind: ArtifactKind; className?: string }) {
  switch (kind) {
    case "svg":
      return <Shapes className={className} aria-hidden="true" />;
    case "mermaid":
      return <GitBranch className={className} aria-hidden="true" />;
    default:
      return <AppWindow className={className} aria-hidden="true" />;
  }
}

export interface CodeBlockProps {
  code: string;
  language?: string;
  unclosedFence?: boolean;
  deferHighlight?: boolean;
  isStreamingFence?: boolean;
  conversationId?: string;
  messageId?: string;
  blockIndex?: number;
  artifactKind?: ArtifactKind;
  artifactTitle?: string;
  artifactHasScript?: boolean;
}

function tokenStyle(span: HighlightTokenSpan): CSSProperties {
  const style: Record<string, string> = {};
  if (span.lightColor) {
    style["--shiki-light-color"] = span.lightColor;
  }
  if (span.darkColor) {
    style["--shiki-dark-color"] = span.darkColor;
  }
  return style as CSSProperties;
}

/**
 * Code block with isolated Artifact preview trigger when desktop preview capability
 * is available; otherwise degrades cleanly to source-only view (ADR-006 v2 / INV-024).
 */
export function CodeBlock({
  code,
  language,
  unclosedFence = false,
  deferHighlight = false,
  isStreamingFence = false,
  conversationId,
  messageId,
  blockIndex,
  artifactKind,
  artifactTitle,
  artifactHasScript,
}: CodeBlockProps) {
  const [copied, setCopied] = useState(false);
  const [wrap, setWrap] = useState(false);
  const [tokenLines, setTokenLines] = useState<HighlightTokenSpan[][] | null>(null);

  const lines = code.split("\n");
  const lineCount = lines.length;
  const collapsible = lineCount > CODE_COLLAPSE_THRESHOLD_LINES;
  const [collapsed, setCollapsed] = useState(
    () => collapsible && !unclosedFence && !isStreamingFence,
  );
  const isCollapsed = collapsible && collapsed;

  const normalizedLang = normalizeCodeLanguage(language);
  const displayLang = language?.trim() || "text";
  const lowerLang = displayLang.toLowerCase();

  const resolvedKind = !unclosedFence
    ? (artifactKind ?? normalizeArtifactKind(language))
    : null;
  const hasArtifactLocator = Boolean(
    conversationId && messageId && typeof blockIndex === "number" && blockIndex >= 0,
  );
  const previewSupported = usePreviewStore((s) => s.capabilities.supported);
  const canPreview = Boolean(
    !unclosedFence && resolvedKind && hasArtifactLocator && previewSupported,
  );
  const isActivePreview = usePreviewStore((s) =>
    Boolean(
      canPreview &&
        s.open &&
        s.conversationId === conversationId &&
        s.messageId === messageId &&
        s.blockIndex === blockIndex,
    ),
  );

  const resolvedTitle = resolvedKind
    ? artifactTitle || extractArtifactTitle(resolvedKind, code)
    : "";
  const resolvedHasScript =
    typeof artifactHasScript === "boolean" ? artifactHasScript : hasScriptHint(code);

  const isHtmlFallback =
    !canPreview && !unclosedFence && (lowerLang === "html" || lowerLang === "htm");

  useEffect(() => {
    if (unclosedFence || deferHighlight || !normalizedLang) {
      setTokenLines(null);
      return;
    }
    let cancelled = false;
    void tokenizeCodeOffline(code, normalizedLang).then(
      (result) => {
        if (!cancelled) {
          setTokenLines(result);
        }
      },
      () => {
        if (!cancelled) {
          setTokenLines(null);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [code, normalizedLang, unclosedFence, deferHighlight]);

  const handleCopy = async () => {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(code);
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1600);
      }
    } catch {
      setCopied(false);
    }
  };

  const handleOpenPreview = (mode: PreviewMode) => {
    if (!canPreview || !resolvedKind || !conversationId || !messageId || blockIndex === undefined) {
      return;
    }
    void usePreviewStore.getState().openArtifact({
      conversationId,
      messageId,
      blockIndex,
      kind: resolvedKind,
      title: resolvedTitle,
      code,
      lineCount,
      hasScript: resolvedHasScript,
      mode,
    });
  };

  const visibleTokenLines =
    tokenLines && isCollapsed ? tokenLines.slice(0, COLLAPSED_PREVIEW_LINES) : tokenLines;
  const visiblePlain = isCollapsed ? lines.slice(0, COLLAPSED_PREVIEW_LINES).join("\n") : code;

  const utilityButtons = (
    <>
      <IconButton
        label={wrap ? "取消自动换行" : "自动换行"}
        size="icon-sm"
        aria-pressed={wrap}
        data-testid="code-wrap-button"
        className="h-6 w-6"
        onClick={() => setWrap((v) => !v)}
        icon={<WrapText className="h-3.5 w-3.5" aria-hidden="true" />}
      />
      {collapsible ? (
        <IconButton
          label={isCollapsed ? "展开" : "折叠"}
          size="icon-sm"
          aria-expanded={!isCollapsed}
          data-testid="code-collapse-button"
          className="h-6 w-6"
          onClick={() => setCollapsed((v) => !v)}
          icon={
            isCollapsed ? (
              <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
            ) : (
              <ChevronUp className="h-3.5 w-3.5" aria-hidden="true" />
            )
          }
        />
      ) : null}
      <IconButton
        label={copied ? "已复制" : "复制代码"}
        size="icon-sm"
        data-testid="code-copy-button"
        className="h-6 w-6"
        onClick={() => void handleCopy()}
        icon={
          copied ? (
            <Check
              key="check"
              className="ui-icon-snap h-3.5 w-3.5 text-ok-ink"
              aria-hidden="true"
            />
          ) : (
            <Copy
              key="copy"
              className="ui-icon-snap h-3.5 w-3.5"
              aria-hidden="true"
            />
          )
        }
      />
    </>
  );

  return (
    <div
      data-testid="markdown-code-block"
      data-code-lang={lowerLang}
      data-fence-state={unclosedFence ? "unclosed" : "closed"}
      data-collapsed={isCollapsed ? "true" : "false"}
      data-artifact-kind={resolvedKind ?? undefined}
      data-artifact-previewable={canPreview ? "true" : "false"}
      data-artifact-active={isActivePreview ? "true" : "false"}
      className={cn(
        "surface-well my-3.5 overflow-hidden rounded-md border transition-colors duration-[var(--dur-fast)] ease-[var(--ease-snappy)]",
        isActivePreview ? "border-line-strong" : "border-line",
      )}
    >
      {canPreview && resolvedKind ? (
        <div
          data-testid="artifact-card-header"
          className="flex flex-wrap items-center justify-between gap-2.5 border-b border-line bg-surface px-3.5 py-2.5"
        >
          <div className="flex min-w-0 flex-1 items-center gap-2.5">
            <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-sm border border-line bg-subtle text-ink">
              <ArtifactKindIcon kind={resolvedKind} className="h-4 w-4" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <span
                  data-testid="artifact-card-title"
                  className="truncate text-control font-semibold text-ink"
                  title={resolvedTitle}
                >
                  {resolvedTitle}
                </span>
              </div>
              <div className="mt-0.5 flex flex-wrap items-center gap-1.5">
                <Badge
                  tone={isActivePreview ? "active" : "neutral"}
                  data-testid="artifact-kind-badge"
                >
                  {ARTIFACT_KIND_LABEL[resolvedKind]}
                </Badge>
                <span
                  data-testid="artifact-line-count"
                  className="text-caption text-ink-muted metric-num"
                >
                  {lineCount} 行
                </span>
                {isActivePreview ? (
                  <span
                    data-testid="artifact-active-indicator"
                    className="inline-flex items-center gap-1 text-caption font-medium text-active-ink"
                  >
                    <span className="h-1.5 w-1.5 rounded-full bg-active-ink" aria-hidden="true" />
                    预览中
                  </span>
                ) : null}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-1">
            <Button
              size="xs"
              variant="secondary"
              data-testid="artifact-preview-btn"
              onClick={() => handleOpenPreview("docked")}
            >
              <Play className="h-3 w-3" aria-hidden="true" />
              预览
            </Button>
            <Button
              size="xs"
              variant="outline"
              data-testid="artifact-standalone-btn"
              onClick={() => handleOpenPreview("standalone")}
            >
              <PictureInPicture2 className="h-3 w-3" aria-hidden="true" />
              独立窗口
            </Button>
            <span className="mx-0.5 h-4 w-px bg-line" aria-hidden="true" />
            {utilityButtons}
          </div>
        </div>
      ) : (
        <div className="flex items-center justify-between gap-2 border-b border-line py-1 pl-3.5 pr-1.5">
          <span className="min-w-0 truncate text-caption font-medium uppercase tracking-wider text-ink-muted">
            {displayLang}
          </span>

          <div className="flex shrink-0 items-center gap-0.5">
            {unclosedFence ? (
              <HoverCard>
                <HoverCardTrigger asChild>
                  <span
                    tabIndex={0}
                    data-testid="code-streaming-indicator"
                    className="inline-flex h-6 items-center gap-1.5 rounded-full px-2 text-caption text-ink-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                  >
                    <span
                      className={cn(
                        "h-1.5 w-1.5 rounded-full",
                        isStreamingFence ? "bg-active-ink animate-pulse" : "bg-ink-faint",
                      )}
                      aria-hidden="true"
                    />
                    <span>{isStreamingFence ? "生成中" : "未闭合源码"}</span>
                  </span>
                </HoverCardTrigger>
                <HoverCardContent align="end">
                  代码围栏尚未闭合，这里只展示纯文本源码，闭合后自动完成着色。
                </HoverCardContent>
              </HoverCard>
            ) : null}

            {isHtmlFallback ? (
              <HoverCard>
                <HoverCardTrigger asChild>
                  <span
                    tabIndex={0}
                    data-testid="code-safety-lock"
                    className="inline-flex h-6 w-6 items-center justify-center rounded-xs text-ink-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                  >
                    <Code2 className="h-3.5 w-3.5" aria-hidden="true" />
                  </span>
                </HoverCardTrigger>
                <HoverCardContent align="end">{HTML_SOURCE_ONLY_NOTICE}</HoverCardContent>
              </HoverCard>
            ) : null}

            {unclosedFence ? <span className="sr-only">{UNCLOSED_FENCE_LABEL}</span> : null}
            {isHtmlFallback ? (
              <>
                <span data-testid="html-source-only-badge" className="sr-only">
                  {HTML_SOURCE_ONLY_LABEL}
                </span>
                <span data-testid="html-preview-fallback-notice" className="sr-only">
                  {HTML_SOURCE_ONLY_NOTICE}
                </span>
              </>
            ) : null}

            {utilityButtons}
          </div>
        </div>
      )}

      <pre
        className={cn(
          "m-0 p-3.5 text-control leading-5 text-ink",
          wrap ? "whitespace-pre-wrap break-words" : "overflow-x-auto",
        )}
      >
        {visibleTokenLines ? (
          <code
            data-highlighted="shiki"
            className="block leading-5 animate-[ui-fade-in_var(--dur-fast)_var(--ease-out)] transition-opacity duration-[var(--dur-fast)]"
          >
            {visibleTokenLines.map((line, lineIdx) => (
              <span key={lineIdx} className="block min-h-5 leading-5">
                {line.map((span, spanIdx) => (
                  <span key={spanIdx} className="shiki-token" style={tokenStyle(span)}>
                    {span.content}
                  </span>
                ))}
              </span>
            ))}
          </code>
        ) : (
          <code data-highlighted="plain" className="block leading-5">
            {visiblePlain}
            {unclosedFence && isStreamingFence ? (
              <span
                data-testid="markdown-stream-caret"
                aria-hidden="true"
                className="stream-caret"
              />
            ) : null}
          </code>
        )}
      </pre>

      {unclosedFence && isStreamingFence ? (
        <div
          data-testid="code-unclosed-fence-pulse"
          aria-hidden="true"
          className="flex items-center gap-1 border-t border-line px-3.5 py-1.5"
        >
          <span
            aria-hidden="true"
            className="h-1.5 w-1.5 rounded-full bg-ink-muted animate-pulse"
          />
          <span
            aria-hidden="true"
            className="h-1.5 w-1.5 rounded-full bg-ink-muted/70 animate-pulse"
          />
          <span
            aria-hidden="true"
            className="h-1.5 w-1.5 rounded-full bg-ink-muted/45 animate-pulse"
          />
        </div>
      ) : null}

      {isCollapsed ? (
        <button
          type="button"
          data-testid="code-expand-all-button"
          onClick={() => setCollapsed(false)}
          className="flex w-full items-center justify-center gap-1 border-t border-line py-1.5 text-meta text-ink-secondary transition-colors duration-[var(--dur-fast)] ease-[var(--ease-snappy)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus-ring"
        >
          <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
          展开全部 {lineCount} 行
        </button>
      ) : null}
    </div>
  );
}
