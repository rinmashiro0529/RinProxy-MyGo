import type {
  ChatAttempt,
  ChatMessage,
  ChatPerformance,
  ChatToolStep,
  TokenCounts,
} from "@/bindings/system";
import { Badge } from "@/components/ui/badge";

export function formatTps(tps?: number): string | null {
  if (tps === undefined || !Number.isFinite(tps) || tps <= 0) {
    return null;
  }
  return `${tps.toFixed(1)} tok/s`;
}

export function formatLatencyMs(ms?: number): string | null {
  if (ms === undefined || !Number.isFinite(ms) || ms < 0) {
    return null;
  }
  if (ms === 0) {
    return "0 ms";
  }
  if (ms < 1) {
    return "<1 ms";
  }
  if (ms < 1000) {
    return `${Math.round(ms)} ms`;
  }
  return `${(ms / 1000).toFixed(1)} s`;
}

export function hasAnyPerformance(p?: ChatPerformance): boolean {
  if (!p) {
    return false;
  }
  return (
    formatLatencyMs(p.durationMs) !== null ||
    formatLatencyMs(p.ttftMs) !== null ||
    formatTps(p.endToEndTps) !== null ||
    formatTps(p.generationTps) !== null
  );
}

export function resolvePerformanceSampleNote(message: ChatMessage): string | null {
  const samples = message.performance?.endToEndSamples;
  if (!samples || !Number.isFinite(samples) || samples <= 0) {
    return null;
  }
  const completedCount = message.attempts.filter((a) => a.state === "completed").length;
  const isMultiOrPartial =
    samples > 1 ||
    completedCount > samples ||
    message.attempts.length > samples ||
    message.state !== "completed";
  return isMultiOrPartial ? `基于 ${samples} 次有效请求` : null;
}

function formatMessagePerformanceSummary(message: ChatMessage): string | null {
  const p = message.performance;
  if (!hasAnyPerformance(p)) {
    return null;
  }
  const parts: string[] = [];
  const genTps = formatTps(p?.generationTps);
  const e2eTps = formatTps(p?.endToEndTps);
  const ttft = formatLatencyMs(p?.ttftMs);
  const duration = formatLatencyMs(p?.durationMs);
  if (genTps !== null) {
    parts.push(`纯生成 ${genTps}`);
  }
  if (e2eTps !== null) {
    parts.push(`端到端 ${e2eTps}`);
  }
  if (ttft !== null) {
    parts.push(`首字 ${ttft}`);
  }
  if (duration !== null) {
    parts.push(`有效耗时 ${duration}`);
  }
  if (parts.length === 0) {
    return null;
  }
  const sampleNote = resolvePerformanceSampleNote(message);
  return sampleNote ? `${parts.join(" · ")}（${sampleNote}）` : parts.join(" · ");
}

function formatAttemptPerformanceSummary(p?: ChatPerformance): string | null {
  if (!hasAnyPerformance(p)) {
    return null;
  }
  const parts: string[] = [];
  const duration = formatLatencyMs(p?.durationMs);
  const ttft = formatLatencyMs(p?.ttftMs);
  const genTps = formatTps(p?.generationTps);
  const e2eTps = formatTps(p?.endToEndTps);
  if (duration !== null) {
    parts.push(duration);
  }
  if (ttft !== null) {
    parts.push(`首字 ${ttft}`);
  }
  if (genTps !== null && e2eTps !== null) {
    parts.push(`纯生成 ${genTps}`, `端到端 ${e2eTps}`);
  } else if (e2eTps !== null) {
    parts.push(`端到端 ${e2eTps}`);
  } else if (genTps !== null) {
    parts.push(`纯生成 ${genTps}`);
  }
  return parts.length > 0 ? parts.join(" · ") : null;
}

export function formatToolStepCostMicros(costMicros: number): string {
  if (!Number.isFinite(costMicros) || costMicros < 0) {
    return "";
  }
  const fixed = (costMicros / 1_000_000).toFixed(6);
  return `$${fixed.replace(/(\.\d{2,}?)0+$/, "$1")}`;
}

export function formatToolStepsCostSummary(steps: readonly ChatToolStep[]): string {
  let knownCount = 0;
  let unknownCount = 0;
  let totalMicros = 0;
  for (const step of steps) {
    if (
      step.costMicros !== null &&
      step.costMicros !== undefined &&
      Number.isFinite(step.costMicros) &&
      step.costMicros >= 0
    ) {
      knownCount += 1;
      totalMicros += step.costMicros;
    } else {
      unknownCount += 1;
    }
  }
  if (knownCount === 0) {
    return "费用未知";
  }
  const formatted = formatToolStepCostMicros(totalMicros);
  if (unknownCount > 0) {
    return `已记录 ${formatted}（含未知项）`;
  }
  return formatted;
}

function formatTotalStepsElapsed(steps: readonly ChatToolStep[]): string {
  let totalMs = 0;
  for (const step of steps) {
    if (Number.isFinite(step.elapsedMs) && step.elapsedMs > 0) {
      totalMs += step.elapsedMs;
    }
  }
  if (totalMs >= 1000) {
    return `${(totalMs / 1000).toFixed(1)} s`;
  }
  return `${Math.round(totalMs)} ms`;
}

export function formatProtocolLabel(protocol: string): string {
  if (protocol === "anthropicMessages") {
    return "Anthropic Messages";
  }
  if (protocol === "openAIChatCompletions") {
    return "OpenAI Chat";
  }
  return protocol;
}

const ATTEMPT_STATE_LABELS: Readonly<Record<string, string>> = {
  completed: "成功",
  failed: "失败",
  stopped: "已停止",
  interrupted: "已中断",
  streaming: "进行中",
};

const ATTEMPT_STATE_TONES: Readonly<Record<string, "ok" | "danger" | "neutral">> = {
  completed: "ok",
  failed: "danger",
};

export function formatAttemptState(state: string): string {
  return ATTEMPT_STATE_LABELS[state] ?? (state || "未知");
}

export function hasAnyUsage(u: TokenCounts): boolean {
  return (
    u.input !== "0" ||
    u.output !== "0" ||
    u.reasoning !== "0" ||
    u.total !== "0" ||
    u.cacheRead !== "0" ||
    u.cacheWrite !== "0"
  );
}

/** Exact decimal strings straight from Core (INV-033): never parsed into a JS number. */
const USAGE_CELLS: readonly { key: keyof TokenCounts; label: string; testId: string }[] = [
  { key: "input", label: "输入", testId: "usage-input" },
  { key: "output", label: "输出", testId: "usage-output" },
  { key: "reasoning", label: "思考", testId: "usage-reasoning" },
  { key: "total", label: "合计", testId: "usage-total" },
  { key: "cacheRead", label: "缓存读", testId: "usage-cache-read" },
  { key: "cacheWrite", label: "缓存写", testId: "usage-cache-write" },
];

function effortPair(attempt: ChatAttempt | undefined, resolution: string): string {
  const requested = attempt?.requested || "automatic";
  const applied =
    attempt?.omitted || resolution === "omitted"
      ? "已省略"
      : attempt?.applied || resolution || "automatic";
  return `请求 ${requested} → 实际 ${applied}`;
}

export function MessageDetailsCard({ message }: { message: ChatMessage }) {
  const lastAttempt = message.attempts[message.attempts.length - 1];
  const { omissions } = message;
  const toolSteps = message.toolSteps ?? [];
  const perfSummary = formatMessagePerformanceSummary(message);
  const hasOmissions =
    omissions.Turns > 0 ||
    omissions.Messages > 0 ||
    omissions.Characters > 0 ||
    omissions.Images > 0;

  return (
    <div
      data-testid={`chat-attempts-panel-${message.id}`}
      className="space-y-3 rounded-md border border-line bg-surface p-3 text-meta metric-num"
    >
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
        <dt className="text-ink-muted">协议</dt>
        <dd className="text-ink">
          {lastAttempt?.protocol ? formatProtocolLabel(lastAttempt.protocol) : "—"}
        </dd>
        <dt className="text-ink-muted">思考档位</dt>
        <dd className="text-ink">{effortPair(lastAttempt, message.resolution)}</dd>
        {hasOmissions ? (
          <>
            <dt className="text-ink-muted">上下文裁剪</dt>
            <dd className="text-ink">
              {omissions.Turns} 轮 · {omissions.Messages} 条消息
              {omissions.Images > 0 ? ` · ${omissions.Images} 张旧图` : ""}
            </dd>
          </>
        ) : null}
        {toolSteps.length > 0 ? (
          <>
            <dt className="text-ink-muted">联网检索</dt>
            <dd
              data-testid={`chat-details-websearch-${message.id}`}
              className="text-ink"
            >
              {toolSteps.length} 步 · {formatTotalStepsElapsed(toolSteps)} ·{" "}
              {formatToolStepsCostSummary(toolSteps)}
            </dd>
          </>
        ) : null}
        {perfSummary ? (
          <>
            <dt className="text-ink-muted">生成速度</dt>
            <dd
              data-testid={`chat-details-performance-${message.id}`}
              className="text-ink"
            >
              {perfSummary}
            </dd>
          </>
        ) : null}
      </dl>

      <div className="grid grid-cols-3 gap-2 sm:grid-cols-6">
        {USAGE_CELLS.map((cell) => (
          <div key={cell.key} className="rounded-xs bg-subtle px-2 py-1.5">
            <div className="text-caption text-ink-muted">{cell.label}</div>
            <div
              data-testid={`${cell.testId}-${message.id}`}
              className="break-all text-ink"
            >
              {message.usage[cell.key]}
            </div>
          </div>
        ))}
      </div>

      {message.attempts.length > 0 ? (
        <ol className="space-y-1.5">
          {message.attempts.map((att, index) => {
            const attPerf = formatAttemptPerformanceSummary(att.performance);
            return (
              <li
                key={att.id || index}
                data-testid={`chat-attempt-item-${message.id}-${index}`}
                className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-1.5"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-ink">第 {index + 1} 次</span>
                  <span className="text-ink-secondary">{att.model}</span>
                  <span className="text-ink-muted">{effortPair(att, "")}</span>
                  {att.skipped ? <Badge tone="warn">部分超长数据块已省略</Badge> : null}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Badge tone={ATTEMPT_STATE_TONES[att.state] ?? "neutral"}>
                    {formatAttemptState(att.state)}
                    {att.status > 0 ? ` · 状态码 ${att.status}` : ""}
                  </Badge>
                  {att.failure ? (
                    <span className="text-caption text-ink-muted">{att.failure}</span>
                  ) : null}
                  <span className="text-ink-muted">
                    输入 {att.usage.input} · 输出 {att.usage.output} · 合计 {att.usage.total}
                  </span>
                  {attPerf ? (
                    <>
                      <span aria-hidden="true" className="text-ink-muted">
                        {" · "}
                      </span>
                      <span
                        data-testid={`chat-attempt-perf-${message.id}-${index}`}
                        className="text-ink-secondary"
                      >
                        {attPerf}
                      </span>
                    </>
                  ) : null}
                </div>
              </li>
            );
          })}
        </ol>
      ) : null}
    </div>
  );
}
