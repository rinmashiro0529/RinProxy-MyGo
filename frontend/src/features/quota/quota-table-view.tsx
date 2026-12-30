import { RefreshCw } from "lucide-react";
import { useEffect, useMemo } from "react";
import type { DiagnosticDTO } from "@/bindings/system";
import {
  formatProviderDisplayName,
  ProviderIcon,
} from "@/components/provider-icon";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  describeErrorCode,
  formatReaderChannel,
  formatRelativeTime,
} from "@/lib/formatters";
import { matchesInferredProvider } from "@/lib/model-provider";
import { cn } from "@/lib/utils";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { type AccountFilterCategory, matchesDiagnosticCategory } from "./quota-toolbar";

type StatusTone = NonNullable<BadgeProps["tone"]>;

/** Tone from Go `statusKind` (F4); the Chinese status text match is only a fallback when it is empty. */
export function diagnosticStatusTone(row: DiagnosticDTO): StatusTone {
  switch (row.statusKind) {
    case "enabled":
      return row.lastError ? "danger" : "ok";
    case "disabled":
      return "warn";
    case "unavailable":
      return "danger";
  }
  return row.status === "已启用" ? "ok" : row.status === "已停用" ? "warn" : "danger";
}

/** Renders one string as visual text, `aria-label` and `title` without any transformation (INV-032). */
function ParityText({
  testId,
  text,
  className,
}: {
  testId: string;
  text: string;
  className?: string;
}) {
  return (
    <span data-testid={testId} aria-label={text} title={text} className={className}>
      {text}
    </span>
  );
}

const HEAD_CELL = "px-3 py-2 text-left text-meta font-medium text-ink-muted";
const BODY_CELL = "px-3 py-2.5 align-middle";

export function QuotaTableView({
  searchQuery,
  category,
  selectedAccountId,
  onOpenDetail,
}: {
  searchQuery: string;
  category: AccountFilterCategory;
  selectedAccountId?: string | null;
  onOpenDetail?: (accountId: string) => void;
}) {
  const hostRuntimeAvailable = useWorkspaceStore((s) => s.hostRuntimeAvailable);
  const connectionState = useWorkspaceStore((s) => s.connectionSnapshot.state);
  const connectionEpoch = useWorkspaceStore((s) => s.connectionSnapshot.epoch);
  const quotaLoaded = useWorkspaceStore((s) => s.quotaSnapshot.loaded);
  const quotaSeq = useWorkspaceStore((s) => s.quotaSnapshot.seq);
  const diagnostics = useWorkspaceStore((s) => s.diagnosticsSnapshot.accounts);
  const isLoading = useWorkspaceStore((s) => s.isLoadingDiagnostics);
  const diagnosticsError = useWorkspaceStore((s) => s.diagnosticsError);
  const refreshDiagnostics = useWorkspaceStore((s) => s.refreshDiagnostics);

  useEffect(() => {
    if (hostRuntimeAvailable && (connectionState === "connected" || quotaLoaded)) {
      void refreshDiagnostics();
    }
  }, [
    hostRuntimeAvailable,
    connectionState,
    connectionEpoch,
    quotaLoaded,
    quotaSeq,
    refreshDiagnostics,
  ]);

  const rows = useMemo(() => {
    const query = searchQuery.trim().toLowerCase();
    const inferredChannel =
      query === "codex" || query === "claude" || query === "gemini" ? query : null;
    return diagnostics.filter(
      (row) =>
        matchesDiagnosticCategory(row, category) &&
        (!query ||
          (inferredChannel !== null &&
            matchesInferredProvider(row.provider, inferredChannel)) ||
          [
            row.displayName,
            row.email,
            row.provider,
            formatProviderDisplayName(row.provider, ""),
            formatReaderChannel(row.reader),
            row.status,
          ].some((field) => field.toLowerCase().includes(query))),
    );
  }, [diagnostics, searchQuery, category]);

  const isEmpty = rows.length === 0;

  return (
    <section data-testid="quota-table-view" className={isEmpty ? "mt-4" : "mt-6"}>
      {diagnosticsError && hostRuntimeAvailable ? (
        <div
          role="alert"
          className="mb-2 rounded-sm border border-danger-line bg-danger-bg px-3 py-2 text-meta text-danger-ink"
        >
          账号诊断读取失败：{describeErrorCode(diagnosticsError)}
        </div>
      ) : null}

      {isEmpty ? (
        <div className="flex items-center justify-between gap-3 px-1 py-1.5 text-meta text-ink-muted">
          <span>
            {diagnostics.length === 0
              ? "暂无账号诊断记录"
              : "当前筛选下没有匹配的诊断记录"}
          </span>
          <Button
            variant="ghost"
            size="xs"
            disabled={!hostRuntimeAvailable || isLoading}
            onClick={() => void refreshDiagnostics()}
            data-testid="refresh-diagnostics-btn"
          >
            <RefreshCw className={cn("h-3 w-3", isLoading && "animate-spin")} aria-hidden="true" />
            刷新诊断
          </Button>
        </div>
      ) : (
        <>
          <div className="mb-2 flex items-center justify-between gap-3">
            <h2 className="text-body font-semibold text-ink">账号诊断</h2>
            <Button
              variant="ghost"
              size="xs"
              disabled={!hostRuntimeAvailable || isLoading}
              onClick={() => void refreshDiagnostics()}
              data-testid="refresh-diagnostics-btn"
            >
              <RefreshCw className={cn("h-3 w-3", isLoading && "animate-spin")} aria-hidden="true" />
              刷新诊断
            </Button>
          </div>

          <div className="overflow-hidden rounded-md border border-line bg-surface">
            <div className="overflow-x-auto">
              <table className="w-full border-collapse text-control" data-testid="diagnostics-table">
                <thead className="border-b border-line bg-subtle/60">
                  <tr>
                    <th className={cn(HEAD_CELL, "pl-4")}>账号</th>
                    <th className={HEAD_CELL}>平台</th>
                    <th className={HEAD_CELL}>读取方式</th>
                    <th className={HEAD_CELL}>状态</th>
                    <th className={HEAD_CELL}>最近说明</th>
                    <th className={cn(HEAD_CELL, "pr-4 text-right")}>最近成功</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {rows.map((row) => {
                    const readerLabel = formatReaderChannel(row.reader);
                    const isSelected = selectedAccountId === row.accountId;
                    return (
                      <tr
                        key={row.accountId}
                        data-testid={`diagnostic-row-${row.accountId}`}
                        tabIndex={onOpenDetail ? 0 : undefined}
                        onClick={
                          onOpenDetail ? () => onOpenDetail(row.accountId) : undefined
                        }
                        onKeyDown={
                          onOpenDetail
                            ? (e) => {
                                if (e.key === "Enter" || e.key === " ") {
                                  e.preventDefault();
                                  onOpenDetail(row.accountId);
                                }
                              }
                            : undefined
                        }
                        className={cn(
                          "transition-colors duration-[var(--dur-fast)]",
                          onOpenDetail &&
                            "hover:bg-hover/55 focus-visible:bg-subtle focus-visible:outline-none",
                          isSelected && "bg-subtle",
                        )}
                      >
                        <td className={cn(BODY_CELL, "pl-4")}>
                          <div className="flex min-w-0 flex-col">
                            <ParityText
                              testId={`diag-display-name-${row.accountId}`}
                              text={row.displayName}
                              className="truncate font-medium text-ink"
                            />
                            <ParityText
                              testId={`diag-email-${row.accountId}`}
                              text={row.email}
                              className="truncate text-meta text-ink-muted"
                            />
                          </div>
                        </td>
                        <td className={BODY_CELL}>
                          <span className="inline-flex items-center gap-1.5">
                            <ProviderIcon provider={row.provider} size="xs" variant="bare" />
                            <ParityText
                              testId={`diag-provider-${row.accountId}`}
                              text={row.provider}
                              className="text-ink-secondary"
                            />
                          </span>
                        </td>
                        <td className={BODY_CELL}>
                          <ParityText
                            testId={`diag-reader-${row.accountId}`}
                            text={readerLabel}
                            className="text-ink-secondary"
                          />
                        </td>
                        <td className={BODY_CELL}>
                          <div className="flex flex-wrap items-center gap-1">
                            <Badge
                              tone={diagnosticStatusTone(row)}
                              data-testid={`diag-status-${row.accountId}`}
                              data-status-kind={row.statusKind || undefined}
                              aria-label={row.status}
                              title={row.status}
                            >
                              {row.status}
                            </Badge>
                            {row.isStale ? <Badge tone="warn">待刷新</Badge> : null}
                          </div>
                        </td>
                        <td className={cn(BODY_CELL, "text-meta text-ink-secondary")}>
                          {row.lastError ? describeErrorCode(row.lastError.code) : "—"}
                        </td>
                        <td
                          className={cn(
                            BODY_CELL,
                            "pr-4 text-right text-meta text-ink-secondary metric-num",
                          )}
                        >
                          {row.lastSuccess ? (
                            <time dateTime={row.lastSuccess}>
                              {formatRelativeTime(row.lastSuccess)}
                            </time>
                          ) : (
                            "无记录"
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}
    </section>
  );
}
