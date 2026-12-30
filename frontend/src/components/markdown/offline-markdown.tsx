import { Check, Copy, ExternalLink as ExternalLinkIcon } from "lucide-react";
import {
  Children,
  type CSSProperties,
  isValidElement,
  memo,
  type ReactNode,
  useMemo,
  useRef,
  useState,
} from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import rehypeKatex from "rehype-katex";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import { Button } from "@/components/ui/button";
import { ExternalLink } from "@/components/ui/external-link";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/components/ui/hover-card";
import { getDesktopBridgeClient } from "@/lib/bridge-client";
import { cn, copyText } from "@/lib/utils";
import { toast } from "@/stores/toast-store";
import { CodeBlock } from "./code-block";
import { type ClosedFencedBlock, scanClosedFences } from "./fenced-blocks";

/**
 * Detects whether a Markdown document ends inside an unclosed fenced code block
 * (` ``` ` or ` ~~~ `), per CONTRACTS.md §3 / INV-024.
 */
export function hasTrailingUnclosedFence(markdown: string): boolean {
  const lines = markdown.split(/\r?\n/);
  let openMarker: "`" | "~" | null = null;
  let openLength = 0;

  for (const rawLine of lines) {
    const trimmed = rawLine.trimStart();
    if (!openMarker) {
      const match = /^(`{3,}|~{3,})/.exec(trimmed);
      if (match) {
        openMarker = match[1][0] as "`" | "~";
        openLength = match[1].length;
      }
    } else {
      const closeRegex =
        openMarker === "`"
          ? new RegExp(`^\`{${openLength},}\\s*$`)
          : new RegExp(`^~{${openLength},}\\s*$`);
      if (closeRegex.test(trimmed)) {
        openMarker = null;
        openLength = 0;
      }
    }
  }
  return openMarker !== null;
}

function endsWithBlockWithoutInlineCaret(markdown: string): boolean {
  const trimmed = markdown.trimEnd();
  if (!trimmed) {
    return false;
  }
  const lastLine = (trimmed.split(/\r?\n/).pop() ?? "").trim();
  if (/^(`{3,}|~{3,})$/.test(lastLine)) {
    return true;
  }
  if (/^\$\$\s*$/.test(lastLine)) {
    return true;
  }
  if (/^\|.*\|$/.test(lastLine)) {
    return true;
  }
  if (/^(?:[-*_]\s*){3,}$/.test(lastLine)) {
    return true;
  }
  return false;
}

function extractTextContent(node: ReactNode): string {
  let result = "";
  Children.forEach(node, (child) => {
    if (typeof child === "string" || typeof child === "number") {
      result += String(child);
    } else if (isValidElement<{ children?: ReactNode }>(child)) {
      result += extractTextContent(child.props.children);
    }
  });
  return result;
}

function StreamCaret() {
  return (
    <span
      data-testid="markdown-stream-caret"
      aria-hidden="true"
      className="stream-caret"
    />
  );
}

const REMARK_PLUGINS = [remarkGfm, remarkMath];
const REHYPE_PLUGINS: NonNullable<
  Parameters<typeof ReactMarkdown>[0]["rehypePlugins"]
> = [
  [
    rehypeKatex,
    {
      strict: "ignore",
      trust: false,
      output: "htmlAndMathml",
    },
  ],
];

function extractDisplayHost(rawUrl: string): string | null {
  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return parsed.hostname || null;
    }
    return null;
  } catch {
    return null;
  }
}

/**
 * External links never render `<a href>` and never open popups directly (ADR-012 / INV-039).
 * Clicking asks the desktop host to validate, prompt native confirmation, and open in
 * the system browser; the hover card previews the host/URL and offers copy or open.
 */
function BlockedLink({ href, children }: { href?: string; children?: ReactNode }) {
  const [copied, setCopied] = useState(false);
  const [opening, setOpening] = useState(false);

  if (!href) {
    return <span className="underline underline-offset-2">{children}</span>;
  }

  const host = extractDisplayHost(href);

  const handleOpenExternal = async () => {
    if (opening) {
      return;
    }
    const desktop = getDesktopBridgeClient();
    if (!desktop.isAvailable()) {
      toast.info("当前未连接桌面应用，请复制链接后在浏览器中打开");
      return;
    }
    setOpening(true);
    try {
      const result = await desktop.openExternalLink(href);
      switch (result.status) {
        case "opened":
        case "cancelled":
          break;
        case "rejected":
          toast.error("该链接不符合安全规则，已拦截打开");
          break;
        case "busy":
          toast.info("请先处理当前正在确认的外部链接");
          break;
        case "unavailable":
          toast.info("当前无法调用系统浏览器，请复制链接后手动打开");
          break;
        default:
          toast.error("打开外部链接失败，可尝试复制链接");
          break;
      }
    } catch {
      toast.error("打开外部链接失败，可尝试复制链接");
    } finally {
      setOpening(false);
    }
  };

  return (
    <HoverCard>
      <HoverCardTrigger asChild>
        <ExternalLink
          data-testid="markdown-blocked-link"
          disabled={opening}
          onClick={() => void handleOpenExternal()}
        >
          {children}
        </ExternalLink>
      </HoverCardTrigger>
      <HoverCardContent align="start" className="w-80 space-y-2">
        {host ? (
          <div data-testid="markdown-link-host" className="text-meta font-medium text-ink">
            {host}
          </div>
        ) : null}
        <div className="break-all text-caption text-ink-secondary">{href}</div>
        <div className="flex items-center justify-end gap-1.5 pt-0.5">
          <Button
            size="xs"
            variant="ghost"
            data-testid="markdown-copy-link-btn"
            onClick={() =>
              void copyText(href).then((ok) => {
                if (ok) {
                  setCopied(true);
                  window.setTimeout(() => setCopied(false), 1500);
                }
              })
            }
          >
            {copied ? (
              <Check className="h-3 w-3 text-ok-ink" aria-hidden="true" />
            ) : (
              <Copy className="h-3 w-3" aria-hidden="true" />
            )}
            {copied ? "已复制" : "复制链接"}
          </Button>
          <Button
            size="xs"
            variant="primary"
            disabled={opening}
            data-testid="markdown-open-external-btn"
            onClick={() => void handleOpenExternal()}
          >
            <ExternalLinkIcon className="h-3 w-3" aria-hidden="true" />
            在浏览器中打开
          </Button>
        </div>
      </HoverCardContent>
    </HoverCard>
  );
}

const STREAM_PREFIX_SPLIT_THRESHOLD = 2000;
const STREAM_ACTIVE_TAIL_MIN_CHARS = 800;
const STREAM_PREFIX_MILESTONE_STEP = 1000;

export interface StableMarkdownSplit {
  readonly stablePrefix: string;
  readonly activeTail: string;
  readonly fenceIndexOffset: number;
}

/**
 * Splits a long streaming Markdown document (`length > 2000`) at a safe top-level
 * blank-line boundary outside fenced code blocks, `$$` math blocks, and GFM tables,
 * keeping at least `800` trailing characters in `activeTail` and quantizing the cut
 * to 1,000-char milestones so the memoized prefix skips re-parsing on >99% of frames.
 */
export function splitStableMarkdownPrefix(
  content: string,
): StableMarkdownSplit | null {
  if (content.length <= STREAM_PREFIX_SPLIT_THRESHOLD) {
    return null;
  }
  const maxAllowedCut = content.length - STREAM_ACTIVE_TAIL_MIN_CHARS;
  if (maxAllowedCut <= 0) {
    return null;
  }

  const totalLen = content.length;
  const readLineEnd = (
    from: number,
  ): { lineEnd: number; nextStart: number } => {
    const idx = content.indexOf("\n", from);
    if (idx === -1) {
      return {
        lineEnd:
          totalLen > from && content[totalLen - 1] === "\r"
            ? totalLen - 1
            : totalLen,
        nextStart: totalLen,
      };
    }
    const lineEnd = idx > from && content[idx - 1] === "\r" ? idx - 1 : idx;
    return { lineEnd, nextStart: idx + 1 };
  };

  let openFenceChar: "`" | "~" | null = null;
  let openFenceLen = 0;
  let inMathBlock = false;
  let lastNonEmptyLine = "";
  const safeCuts: number[] = [];
  let lineStart = 0;

  while (lineStart < totalLen && lineStart <= maxAllowedCut + 2) {
    const { lineEnd, nextStart } = readLineEnd(lineStart);
    const rawLine = content.slice(lineStart, lineEnd);
    const trimmed = rawLine.trim();

    if (openFenceChar === null) {
      const trimmedStart = rawLine.trimStart();
      const fenceMatch = /^(`{3,}|~{3,})/.exec(trimmedStart);
      if (
        fenceMatch &&
        !(
          fenceMatch[1]![0] === "`" &&
          trimmedStart.slice(fenceMatch[1]!.length).includes("`")
        )
      ) {
        openFenceChar = fenceMatch[1]![0] as "`" | "~";
        openFenceLen = fenceMatch[1]!.length;
      } else {
        const strippedInline = rawLine.replace(/`+[^`]*`+/g, "");
        const mathHits = strippedInline.match(/\$\$/g);
        if (mathHits && mathHits.length % 2 === 1) {
          inMathBlock = !inMathBlock;
        }
      }
    } else {
      const closeRe =
        openFenceChar === "`"
          ? new RegExp(`^\`{${openFenceLen},}\\s*$`)
          : new RegExp(`^~{${openFenceLen},}\\s*$`);
      if (closeRe.test(trimmed)) {
        openFenceChar = null;
        openFenceLen = 0;
      }
    }

    if (
      openFenceChar === null &&
      !inMathBlock &&
      trimmed === "" &&
      nextStart > 0 &&
      nextStart <= maxAllowedCut &&
      nextStart < totalLen
    ) {
      const nextInfo = readLineEnd(nextStart);
      const nextRaw = content.slice(nextStart, nextInfo.lineEnd);
      const nextTrimmed = nextRaw.trim();
      const prevIsTable =
        lastNonEmptyLine.startsWith("|") || /\|.*\|/.test(lastNonEmptyLine);
      const nextIsTable =
        nextTrimmed.startsWith("|") || /\|.*\|/.test(nextTrimmed);
      if (
        nextTrimmed !== "" &&
        !/^[ \t]/.test(nextRaw) &&
        !(prevIsTable && nextIsTable) &&
        !/^\[[^\]]+\]:\s/.test(nextRaw)
      ) {
        safeCuts.push(nextStart);
      }
    }

    if (trimmed !== "") {
      lastNonEmptyLine = trimmed;
    }
    lineStart = nextStart;
  }

  if (safeCuts.length === 0) {
    return null;
  }

  const milestone =
    Math.floor(maxAllowedCut / STREAM_PREFIX_MILESTONE_STEP) *
    STREAM_PREFIX_MILESTONE_STEP;
  let chosenCut = -1;
  for (let i = safeCuts.length - 1; i >= 0; i -= 1) {
    if (safeCuts[i]! <= milestone) {
      chosenCut = safeCuts[i]!;
      break;
    }
  }
  if (
    chosenCut <= 0 ||
    maxAllowedCut - chosenCut > STREAM_PREFIX_MILESTONE_STEP + 600
  ) {
    chosenCut = safeCuts[safeCuts.length - 1]!;
  }

  const stablePrefix = content.slice(0, chosenCut);
  const activeTail = content.slice(chosenCut);
  if (
    !stablePrefix.trim() ||
    !activeTail ||
    hasTrailingUnclosedFence(stablePrefix)
  ) {
    return null;
  }

  return {
    stablePrefix,
    activeTail,
    fenceIndexOffset: scanClosedFences(stablePrefix).length,
  };
}

export interface OfflineMarkdownProps {
  content: string;
  isStreaming?: boolean;
  conversationId?: string;
  messageId?: string;
  className?: string;
  /** Semantic reading font-size tier driven by `[data-reading-size="14|15|16"]`. */
  readingSize?: 14 | 15 | 16;
  style?: CSSProperties;
}

interface MarkdownRenderState {
  isStreaming: boolean;
  trailingUnclosed: boolean;
  trimmedEndOffset: number;
  showInlineCaret: boolean;
  showBlockFallbackCaret: boolean;
  closedFencesByStartLine: Map<number, ClosedFencedBlock>;
  conversationId?: string;
  messageId?: string;
}

function MarkdownSegment({
  content,
  isStreaming,
  conversationId,
  messageId,
  fenceIndexOffset = 0,
}: {
  content: string;
  isStreaming: boolean;
  conversationId?: string;
  messageId?: string;
  fenceIndexOffset?: number;
}) {
  const trailingUnclosed = hasTrailingUnclosedFence(content);
  const trimmedEndOffset = content.trimEnd().length;
  // INV-020: Never render a streaming cursor unless `isStreaming` is actively true.
  const showInlineCaret =
    isStreaming && trimmedEndOffset > 0 && !trailingUnclosed;
  const showBlockFallbackCaret =
    showInlineCaret && endsWithBlockWithoutInlineCaret(content);

  const closedFencesByStartLine = useMemo(() => {
    const map = new Map<number, ClosedFencedBlock>();
    for (const block of scanClosedFences(content)) {
      map.set(
        block.startLine,
        fenceIndexOffset > 0
          ? { ...block, blockIndex: block.blockIndex + fenceIndexOffset }
          : block,
      );
    }
    return map;
  }, [content, fenceIndexOffset]);

  const renderStateRef = useRef<MarkdownRenderState>({
    isStreaming,
    trailingUnclosed,
    trimmedEndOffset,
    showInlineCaret,
    showBlockFallbackCaret,
    closedFencesByStartLine,
    conversationId,
    messageId,
  });
  renderStateRef.current = {
    isStreaming,
    trailingUnclosed,
    trimmedEndOffset,
    showInlineCaret,
    showBlockFallbackCaret,
    closedFencesByStartLine,
    conversationId,
    messageId,
  };

  const components = useMemo<Components>(() => {
    const isTailAstNode = (endOffset: number | undefined): boolean => {
      const st = renderStateRef.current;
      return (
        st.showInlineCaret &&
        !st.showBlockFallbackCaret &&
        typeof endOffset === "number" &&
        endOffset >= st.trimmedEndOffset
      );
    };

    return {
      h1: ({ children, node }) => (
        <h1 className="mb-2 mt-5 text-title font-semibold tracking-tight text-ink first:mt-0">
          {children}
          {isTailAstNode(node?.position?.end?.offset) ? <StreamCaret /> : null}
        </h1>
      ),
      h2: ({ children, node }) => (
        <h2 className="mb-2 mt-5 text-title-sm font-semibold tracking-tight text-ink first:mt-0">
          {children}
          {isTailAstNode(node?.position?.end?.offset) ? <StreamCaret /> : null}
        </h2>
      ),
      h3: ({ children, node }) => (
        <h3 className="mb-1.5 mt-4 text-reading font-semibold text-ink first:mt-0">
          {children}
          {isTailAstNode(node?.position?.end?.offset) ? <StreamCaret /> : null}
        </h3>
      ),
      h4: ({ children, node }) => (
        <h4 className="mb-1 mt-3 text-reading font-semibold text-ink-secondary first:mt-0">
          {children}
          {isTailAstNode(node?.position?.end?.offset) ? <StreamCaret /> : null}
        </h4>
      ),
      p: ({ children, node }) => (
        <p className="my-2.5 break-words">
          {children}
          {isTailAstNode(node?.position?.end?.offset) ? <StreamCaret /> : null}
        </p>
      ),
      li: ({ children, node }) => {
        const hasBlockChild = Boolean(
          node?.children?.some(
            (child) =>
              child.type === "element" &&
              (child.tagName === "p" ||
                child.tagName === "ul" ||
                child.tagName === "ol" ||
                child.tagName === "pre" ||
                child.tagName === "blockquote"),
          ),
        );
        return (
          <li>
            {children}
            {!hasBlockChild && isTailAstNode(node?.position?.end?.offset) ? (
              <StreamCaret />
            ) : null}
          </li>
        );
      },
      blockquote: ({ children }) => (
        <blockquote className="my-3 border-l-2 border-line-strong pl-4 text-ink-secondary">
          {children}
        </blockquote>
      ),
      ul: ({ children }) => (
        <ul className="my-2.5 list-disc space-y-[0.35em] pl-5">{children}</ul>
      ),
      ol: ({ children }) => (
        <ol className="my-2.5 list-decimal space-y-[0.35em] pl-5">{children}</ol>
      ),
      table: ({ children }) => (
        <div className="my-4 w-full overflow-x-auto">
          <table className="w-full border-collapse text-left text-control">
            {children}
          </table>
        </div>
      ),
      thead: ({ children }) => (
        <thead className="text-ink-secondary">{children}</thead>
      ),
      th: ({ children }) => (
        <th className="whitespace-nowrap border-b border-line-strong px-3 py-2 font-semibold">
          {children}
        </th>
      ),
      td: ({ children }) => (
        <td className="border-b border-line px-3 py-2 align-top metric-num">
          {children}
        </td>
      ),
      a: ({ href, children }) => <BlockedLink href={href}>{children}</BlockedLink>,
      img: ({ alt, src }) => {
        const isRemote =
          typeof src === "string" &&
          (src.startsWith("http://") ||
            src.startsWith("https://") ||
            src.startsWith("//"));
        if (isRemote || !src) {
          return (
            <span className="inline-flex items-center rounded-full border border-line bg-subtle px-2.5 py-0.5 text-caption text-ink-muted">
              [已按离线安全策略拦截外链图片{alt ? `：${alt}` : ""}]
            </span>
          );
        }
        return (
          <img
            src={src}
            alt={alt ?? ""}
            className="my-2.5 max-h-64 rounded-sm border border-line"
          />
        );
      },
      pre: ({ children, node }) => {
        const st = renderStateRef.current;
        const firstChild = Children.toArray(children)[0];
        let language: string | undefined;
        let rawCode = "";

        if (
          isValidElement<{ className?: string; children?: ReactNode }>(firstChild)
        ) {
          const cls = firstChild.props.className ?? "";
          const langMatch = /language-([\w+-]+)/.exec(cls);
          if (langMatch) {
            language = langMatch[1];
          }
          rawCode = extractTextContent(firstChild.props.children).replace(
            /\n$/,
            "",
          );
        } else {
          rawCode = extractTextContent(children).replace(/\n$/, "");
        }

        const endOffset = node?.position?.end?.offset;
        const isFinalNode =
          typeof endOffset === "number" && endOffset >= st.trimmedEndOffset;
        const isThisBlockUnclosed = st.trailingUnclosed && isFinalNode;
        const startLine = node?.position?.start?.line;
        const matchedFence =
          !isThisBlockUnclosed && typeof startLine === "number"
            ? st.closedFencesByStartLine.get(startLine)
            : undefined;

        return (
          <CodeBlock
            code={rawCode}
            language={language}
            unclosedFence={isThisBlockUnclosed}
            deferHighlight={st.isStreaming && isFinalNode}
            isStreamingFence={st.isStreaming && isThisBlockUnclosed}
            conversationId={st.conversationId}
            messageId={st.messageId}
            blockIndex={matchedFence?.blockIndex}
            artifactKind={matchedFence?.kind ?? undefined}
            artifactTitle={matchedFence?.title || undefined}
            artifactHasScript={matchedFence?.hasScript}
          />
        );
      },
      code: ({ className: codeClassName, children }) => (
        <code
          className={cn(
            "rounded-xs bg-sunken px-1.5 py-0.5 text-control text-ink",
            codeClassName,
          )}
        >
          {children}
        </code>
      ),
    };
  }, [conversationId, messageId]);

  return (
    <>
      <ReactMarkdown
        remarkPlugins={REMARK_PLUGINS}
        rehypePlugins={REHYPE_PLUGINS}
        components={components}
      >
        {content}
      </ReactMarkdown>
      {showBlockFallbackCaret ? <StreamCaret /> : null}
    </>
  );
}

const StableMarkdownPrefix = memo(function StableMarkdownPrefix({
  content,
  conversationId,
  messageId,
}: {
  content: string;
  conversationId?: string;
  messageId?: string;
}) {
  return (
    <MarkdownSegment
      content={content}
      isStreaming={false}
      conversationId={conversationId}
      messageId={messageId}
      fenceIndexOffset={0}
    />
  );
});

export const OfflineMarkdown = memo(function OfflineMarkdown({
  content,
  isStreaming = false,
  conversationId,
  messageId,
  className,
  readingSize,
  style,
}: OfflineMarkdownProps) {
  const streamSplit = useMemo(
    () => (isStreaming ? splitStableMarkdownPrefix(content) : null),
    [content, isStreaming],
  );

  return (
    <div
      data-reading-size={readingSize ? String(readingSize) : undefined}
      className={cn(
        "offline-markdown min-w-0 max-w-full text-reading text-ink",
        className,
      )}
      style={style}
    >
      {streamSplit ? (
        <>
          <StableMarkdownPrefix
            content={streamSplit.stablePrefix}
            conversationId={conversationId}
            messageId={messageId}
          />
          <MarkdownSegment
            content={streamSplit.activeTail}
            isStreaming={true}
            conversationId={conversationId}
            messageId={messageId}
            fenceIndexOffset={streamSplit.fenceIndexOffset}
          />
        </>
      ) : (
        <MarkdownSegment
          content={content}
          isStreaming={isStreaming}
          conversationId={conversationId}
          messageId={messageId}
          fenceIndexOffset={0}
        />
      )}
    </div>
  );
});
