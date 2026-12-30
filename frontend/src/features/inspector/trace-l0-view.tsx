import {
  ArrowRight,
  GitFork,
  Lock,
  ShieldCheck,
  ShieldOff,
  Timer,
} from "lucide-react";
import { useEffect, useState } from "react";
import { ProviderIcon } from "@/components/provider-icon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ForkFromTraceControls } from "@/features/chat/trace-micro-capsule";
import { formatUsdAmount } from "@/lib/formatters";
import { cn } from "@/lib/utils";
import { useInspectorStore } from "./inspector-store";
import type {
  InspectorL0TraceData,
  InspectorL1AccountData,
  InspectorL2RouteData,
  LocalFlightPayloadSummary,
  TraceGanttSpan,
  TracePayloadLoader,
} from "./inspector-types";

const SPAN_BAR_TONE: Readonly<Record<TraceGanttSpan["kind"], string>> = {
  gateway: "bg-chart-1",
  auth: "bg-chart-4",
  ttft: "bg-chart-5",
  generation: "bg-chart-3",
  tool: "bg-chart-2",
};

const RING_RADIUS = 30;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;

function TokenCacheRing({
  tokens,
}: {
  tokens: InspectorL0TraceData["tokens"];
}) {
  const cold = Math.max(0, tokens.coldInput);
  const cacheRead = Math.max(0, tokens.cacheRead);
  const cacheWrite = Math.max(0, tokens.cacheWrite);
  const output = Math.max(0, tokens.output);
  const total = cold + cacheRead + cacheWrite + output;

  const segments = [
    {
      id: "coldInput",
      label: "常规输入",
      value: cold,
      strokeClass: "stroke-chart-cold-input",
      swatchClass: "bg-chart-cold-input",
    },
    {
      id: "cacheRead",
      label: "缓存命中",
      value: cacheRead,
      strokeClass: "stroke-chart-2",
      swatchClass: "bg-chart-2",
    },
    {
      id: "cacheWrite",
      label: "缓存写入",
      value: cacheWrite,
      strokeClass: "stroke-chart-5",
      swatchClass: "bg-chart-5",
    },
    {
      id: "output",
      label: "输出生成",
      value: output,
      strokeClass: "stroke-chart-3",
      swatchClass: "bg-chart-3",
    },
  ] as const;

  let cumulativeFraction = 0;
  const cacheInputTotal = cold + cacheRead + cacheWrite;
  const cacheHitPct =
    cacheInputTotal > 0 ? Math.round((cacheRead / cacheInputTotal) * 100) : 0;

  return (
    <div
      data-testid="inspector-token-cache-ring"
      className="flex items-center gap-4 border-b border-line pb-3.5"
    >
      <div className="relative flex h-20 w-20 shrink-0 items-center justify-center">
        <svg
          viewBox="0 0 80 80"
          className="h-20 w-20 -rotate-90"
          role="img"
          aria-label={`Token 构成分布，总计 ${total} tokens，缓存命中率 ${cacheHitPct}%`}
        >
          <circle
            cx="40"
            cy="40"
            r={RING_RADIUS}
            fill="none"
            strokeWidth="8"
            className="stroke-subtle"
          />
          {total > 0
            ? segments.map((seg) => {
                if (seg.value <= 0) {
                  return null;
                }
                const fraction = seg.value / total;
                const dashLen = fraction * RING_CIRCUMFERENCE;
                const dashOffset = -cumulativeFraction * RING_CIRCUMFERENCE;
                cumulativeFraction += fraction;
                return (
                  <circle
                    key={seg.id}
                    cx="40"
                    cy="40"
                    r={RING_RADIUS}
                    fill="none"
                    strokeWidth="8"
                    strokeDasharray={`${dashLen} ${RING_CIRCUMFERENCE}`}
                    strokeDashoffset={dashOffset}
                    className={seg.strokeClass}
                  />
                );
              })
            : null}
        </svg>
        <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center text-center metric-num">
          <span className="text-meta font-semibold text-ink">{cacheHitPct}%</span>
          <span className="text-micro text-ink-muted">命中</span>
        </div>
      </div>

      <dl className="grid min-w-0 flex-1 grid-cols-2 gap-x-3 gap-y-1.5 text-meta">
        {segments.map((seg) => (
          <div key={seg.id} className="flex items-center justify-between gap-2">
            <dt className="inline-flex min-w-0 items-center gap-1.5 text-ink-secondary">
              <span
                className={cn("h-2 w-2 shrink-0 rounded-xs", seg.swatchClass)}
                aria-hidden="true"
              />
              <span className="truncate">{seg.label}</span>
            </dt>
            <dd className="font-medium text-ink metric-num">
              {seg.value.toLocaleString("en-US")}
            </dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

export interface TraceL0ViewProps {
  readonly data: InspectorL0TraceData;
  readonly loadTracePayload?: TracePayloadLoader;
  readonly onForkTrace?: (trace: InspectorL0TraceData, mode: "exact" | "blank") => void;
  readonly onDrillToAccount?: (account: InspectorL1AccountData) => void;
  readonly onDrillToRoute?: (route: InspectorL2RouteData) => void;
}

export function TraceL0View({
  data,
  loadTracePayload,
  onForkTrace,
  onDrillToAccount,
  onDrillToRoute,
}: TraceL0ViewProps) {
  const isSummaryOnlyBoundary = data.isRemote || data.metadataOnly;
  const [loadedPayload, setLoadedPayload] =
    useState<LocalFlightPayloadSummary | null>(data.localPayloadSummary ?? null);
  const [payloadLoading, setPayloadLoading] = useState(false);
  const [inlineForkOpen, setInlineForkOpen] = useState(false);

  useEffect(() => {
    setInlineForkOpen(false);
  }, [data.nodeId, data.traceId]);

  // Remote summary-only records never fetch request/response payload bodies.
  useEffect(() => {
    if (isSummaryOnlyBoundary) {
      setLoadedPayload(null);
      setPayloadLoading(false);
      return;
    }
    if (data.localPayloadSummary) {
      setLoadedPayload(data.localPayloadSummary);
      setPayloadLoading(false);
      return;
    }
    if (!loadTracePayload) {
      setLoadedPayload(null);
      setPayloadLoading(false);
      return;
    }

    let cancelled = false;
    setPayloadLoading(true);
    void loadTracePayload(data.traceId, data.nodeId).then(
      (res) => {
        if (!cancelled) {
          setLoadedPayload(res);
          setPayloadLoading(false);
        }
      },
      () => {
        if (!cancelled) {
          setLoadedPayload(null);
          setPayloadLoading(false);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [
    data.localPayloadSummary,
    data.nodeId,
    data.traceId,
    isSummaryOnlyBoundary,
    loadTracePayload,
  ]);

  const maxSpanEnd = data.spans.reduce(
    (max, span) => Math.max(max, span.startMs + span.durationMs),
    data.totalDurationMs ?? 0,
  );
  const timelineTotalMs = Math.max(1, maxSpanEnd);
  const costDisplay =
    data.costUsd !== undefined && data.costUsd !== null
      ? formatUsdAmount(data.costUsd).text
      : null;

  const canExactFork =
    !isSummaryOnlyBoundary &&
    data.flightRecorderEligible !== false &&
    !loadedPayload?.truncated &&
    !data.unavailableReason;

  return (
    <div data-testid="inspector-level-L0" className="space-y-4">
      {/* Header summary */}
      <div className="space-y-2 border-b border-line pb-3.5">
        <div className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <ProviderIcon
              provider={data.provider}
              modelId={data.model}
              size="sm"
            />
            <div className="min-w-0">
              <div
                data-testid="inspector-l0-model"
                className="truncate text-ui font-semibold text-ink"
              >
                {data.model}
              </div>
              <div className="truncate text-micro text-ink-muted font-mono">
                {data.traceId} · {data.nodeName}
              </div>
            </div>
          </div>
          <Badge tone={data.status >= 400 ? "danger" : "ok"}>
            状态码 {data.status}
          </Badge>
        </div>

        <div className="flex flex-wrap items-center gap-1.5 text-meta metric-num">
          {data.protocol ? <Badge tone="outline">{data.protocol}</Badge> : null}
          <Badge tone={isSummaryOnlyBoundary ? "warn" : "neutral"}>
            {isSummaryOnlyBoundary ? (
              <>
                <Lock className="h-3 w-3" aria-hidden="true" />
                仅摘要记录
              </>
            ) : (
              <>
                <ShieldCheck className="h-3 w-3" aria-hidden="true" />
                本机录制
              </>
            )}
          </Badge>
          {data.ttftMs !== null ? (
            <span className="text-ink-secondary">首字耗时 {data.ttftMs} ms</span>
          ) : null}
          {data.totalDurationMs !== null ? (
            <span className="text-ink-secondary">总耗时 {data.totalDurationMs} ms</span>
          ) : null}
          {costDisplay ? (
            <span className="font-medium text-ink">{costDisplay}</span>
          ) : null}
        </div>
      </div>

      {/* Request Stage Timing */}
      <section aria-label="请求阶段耗时" className="space-y-2 border-b border-line pb-3.5">
        <div className="flex items-center justify-between gap-2">
          <h4 className="inline-flex items-center gap-1.5 text-meta font-semibold text-ink">
            <Timer className="h-3.5 w-3.5 text-ink-muted" aria-hidden="true" />
            请求阶段耗时
          </h4>
          <span className="text-micro text-ink-muted metric-num">
            0 → {timelineTotalMs} ms
          </span>
        </div>

        {data.spans.length === 0 ? (
          <p className="text-meta text-ink-muted">暂无各阶段耗时记录。</p>
        ) : (
          <div data-testid="inspector-gantt-waterfall" className="space-y-1.5">
            {data.spans.map((span) => {
              const leftPct = Math.min(
                100,
                Math.max(0, (span.startMs / timelineTotalMs) * 100),
              );
              const widthPct = Math.max(
                2,
                Math.min(100 - leftPct, (span.durationMs / timelineTotalMs) * 100),
              );
              return (
                <div key={span.id} className="space-y-0.5">
                  <div className="flex items-center justify-between gap-2 text-micro">
                    <span className="truncate text-ink-secondary">{span.label}</span>
                    <span className="shrink-0 text-ink metric-num">
                      {span.durationMs} ms
                    </span>
                  </div>
                  <div className="relative h-2 w-full rounded-full bg-subtle">
                    <div
                      className={cn(
                        "absolute top-0 bottom-0 rounded-full",
                        SPAN_BAR_TONE[span.kind],
                      )}
                      style={{ left: `${leftPct}%`, width: `${widthPct}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* 4-Color Token Breakdown Ring */}
      <TokenCacheRing tokens={data.tokens} />

      {/* Payload Inspection & Remote Summary Boundary */}
      <section aria-label="请求内容与对话重放" className="space-y-2.5">
        <div className="flex items-center justify-between gap-2">
          <h4 className="text-meta font-semibold text-ink">请求内容与对话重放</h4>
          <Button
            size="xs"
            variant={canExactFork ? "primary" : "outline"}
            data-testid="inspector-fork-replay-btn"
            onClick={() => {
              if (onForkTrace) {
                onForkTrace(data, canExactFork ? "exact" : "blank");
                return;
              }
              setInlineForkOpen((prev) => !prev);
            }}
          >
            <GitFork className="h-3 w-3" aria-hidden="true" />
            {canExactFork ? "基于此请求新建对话" : "用相同模型新建对话"}
          </Button>
        </div>

        {inlineForkOpen && !onForkTrace ? (
          <div className="rounded-md bg-subtle p-3">
            <ForkFromTraceControls
              traceId={data.traceId}
              sourceNodeId={data.nodeId}
              isMetadataOnly={isSummaryOnlyBoundary}
              defaultModel={data.model}
              unavailableReasonHint={
                loadedPayload?.truncated
                  ? "单条请求内容超过 2 MiB 录制上限已截断，无法完整重放"
                  : data.unavailableReason
              }
              onForked={() => {
                setInlineForkOpen(false);
                useInspectorStore.getState().closeInspector();
              }}
            />
          </div>
        ) : null}

        {isSummaryOnlyBoundary ? (
          <div
            data-testid="inspector-remote-metadata-only"
            role="status"
            className="flex items-start gap-2.5 rounded-md bg-warn-bg px-3 py-2.5 text-meta text-warn-ink"
          >
            <ShieldOff className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <div className="space-y-1">
              <div className="font-semibold">远端服务 · 仅同步请求摘要</div>
              <p className="leading-relaxed">
                {data.unavailableReason ??
                  "远端服务仅同步请求耗时与用量摘要，不传输也不拉取原始请求与响应正文。你仍可使用相同模型参数新建对话。"}
              </p>
            </div>
          </div>
        ) : payloadLoading ? (
          <div
            data-testid="inspector-local-payload-loading"
            className="rounded-md bg-well px-3 py-2.5 text-meta text-ink-muted"
          >
            正在读取本机加密录制的请求摘要…
          </div>
        ) : loadedPayload ? (
          <div
            data-testid="inspector-local-payload"
            className="space-y-2 rounded-md bg-well p-3 text-meta shadow-well"
          >
            <div className="flex flex-wrap items-center justify-between gap-1 text-micro text-ink-muted">
              <span>本机录制摘要</span>
              <span className="metric-num">
                已脱敏 {loadedPayload.redactedCount} 处敏感字段
              </span>
            </div>
            {loadedPayload.truncated ? (
              <p className="text-warn-ink">
                单条内容超过 2 MiB 录制上限已截断，无法按原始报文完整重放。
              </p>
            ) : null}
            <div className="space-y-1">
              <div className="text-micro font-medium text-ink-secondary">请求摘录</div>
              <pre className="max-h-24 overflow-auto whitespace-pre-wrap break-words font-mono text-micro text-ink">
                {loadedPayload.requestPreview}
              </pre>
            </div>
            <div className="space-y-1 border-t border-line pt-2">
              <div className="text-micro font-medium text-ink-secondary">响应摘录</div>
              <pre className="max-h-24 overflow-auto whitespace-pre-wrap break-words font-mono text-micro text-ink">
                {loadedPayload.responsePreview}
              </pre>
            </div>
          </div>
        ) : (
          <div
            data-testid="inspector-local-payload-unavailable"
            className="rounded-md bg-subtle px-3 py-2.5 text-meta text-ink-secondary"
          >
            {data.unavailableReason ??
              "本机未录制该请求正文（录制开关关闭、超出本地保留上限或已清空历史记录）。"}
          </div>
        )}
      </section>

      {/* Related Detail Navigation */}
      {data.accountRef || data.routeRef ? (
        <div className="flex flex-wrap items-center gap-2 border-t border-line pt-3">
          {data.accountRef && onDrillToAccount ? (
            <Button
              size="sm"
              variant="secondary"
              data-testid="inspector-drill-l1-btn"
              onClick={() => onDrillToAccount(data.accountRef!)}
            >
              查看关联账号详情
              <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          ) : null}
          {data.routeRef && onDrillToRoute ? (
            <Button
              size="sm"
              variant="outline"
              data-testid="inspector-drill-l2-btn"
              onClick={() => onDrillToRoute(data.routeRef!)}
            >
              查看匹配路由规则
              <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </Button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
