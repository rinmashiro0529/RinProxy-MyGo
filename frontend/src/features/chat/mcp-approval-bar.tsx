import { Check, Clock, ShieldAlert, Timer, X } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import type { MCPPendingApprovalDTO } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CollapseGrid } from "@/components/ui/collapse-grid";
import {
  type MCPApprovalActionKind,
  useMCPStore,
} from "@/stores/mcp-store";

export interface MCPApprovalBarProps {
  readonly conversationId: string | null;
}

function formatApprovalCountdown(seconds: number): string {
  const clamped = Math.max(0, Math.floor(seconds));
  const mins = Math.floor(clamped / 60);
  const secs = clamped % 60;
  return `${mins}:${String(secs).padStart(2, "0")}`;
}

function isMatchingPendingApproval(
  item: MCPPendingApprovalDTO,
  conversationId: string | null,
): boolean {
  if (item.state && item.state !== "pending") {
    return false;
  }
  const targetConv = item.conversationId?.trim() ?? "";
  if (!targetConv) {
    return true;
  }
  return Boolean(conversationId && targetConv === conversationId);
}

/**
 * Above-composer non-modal 3-state MCP write-tool approval bar (`Studio` Clock ②: 330s).
 * Always stays mounted inside a stable `<CollapseGrid>` sibling above `<textarea>`
 * so opening/resolving an approval never remounts the composer textarea (U10 invariant).
 */
export function MCPApprovalBar({ conversationId }: MCPApprovalBarProps) {
  const pendingApprovals = useMCPStore((s) => s.pendingApprovals);
  const resolvingApprovalId = useMCPStore((s) => s.resolvingApprovalId);

  useEffect(() => useMCPStore.getState().startApprovalWatch(), []);

  const matchingApprovals = useMemo(
    () =>
      pendingApprovals
        .filter((item) => isMatchingPendingApproval(item, conversationId))
        .slice()
        .sort((a, b) => a.createdAtMs - b.createdAtMs),
    [pendingApprovals, conversationId],
  );

  const activeApproval = matchingApprovals[0] ?? null;
  const activeId = activeApproval?.approvalId ?? null;
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    if (!activeId) {
      return;
    }
    setNowMs(Date.now());
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 1000);
    return () => {
      window.clearInterval(timer);
    };
  }, [activeId]);

  const remainingSec = activeApproval
    ? Math.max(0, Math.ceil((activeApproval.expiresAtMs - nowMs) / 1000))
    : 0;
  const isResolving = Boolean(
    activeApproval && resolvingApprovalId === activeApproval.approvalId,
  );

  const handleResolve = (action: MCPApprovalActionKind) => {
    if (!activeApproval || isResolving) {
      return;
    }
    const targetConv =
      activeApproval.conversationId?.trim() || conversationId || undefined;
    const argsHash = activeApproval.canonicalArgsHash?.trim() || undefined;
    void useMCPStore
      .getState()
      .resolveApproval(activeApproval.approvalId, action, targetConv, argsHash);
  };

  return (
    <CollapseGrid
      open={activeApproval !== null}
      data-testid="mcp-approval-collapse-grid"
      className="[transition:grid-template-rows_160ms_var(--ease-snappy),opacity_var(--dur-fast)_var(--ease-snappy)]"
    >
      {activeApproval ? (
        <div
          role="region"
          aria-label="工具写入操作确认"
          data-testid="mcp-approval-bar"
          data-approval-id={activeApproval.approvalId}
          className="mb-2 rounded-md border border-warn-line bg-surface px-3 py-2.5 text-meta shadow-raised"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              <ShieldAlert
                className="h-4 w-4 shrink-0 text-warn-ink"
                aria-hidden="true"
              />
              <span className="font-semibold text-ui text-ink">
                工具写入操作确认
              </span>
              <span
                data-testid="mcp-approval-tool-name"
                className="truncate font-mono text-ui font-semibold text-ink"
              >
                {activeApproval.toolName}
              </span>
              <Badge
                tone="outline"
                data-testid="mcp-approval-server-id"
                className="font-mono"
              >
                {activeApproval.serverId}
              </Badge>
              {matchingApprovals.length > 1 ? (
                <Badge tone="neutral">1 / {matchingApprovals.length}</Badge>
              ) : null}
            </div>

            <Badge tone={remainingSec <= 30 ? "danger" : "warn"}>
              <Clock className="h-3 w-3" aria-hidden="true" />
              <span
                data-testid="mcp-approval-countdown"
                className="tabular-nums metric-num"
              >
                {formatApprovalCountdown(remainingSec)}
              </span>
            </Badge>
          </div>

          <pre
            data-testid="mcp-approval-args-preview"
            className="mt-2 max-h-24 overflow-auto whitespace-pre-wrap break-all rounded-sm bg-well px-2.5 py-1.5 font-mono text-micro text-ink-secondary shadow-well"
          >
            {activeApproval.argumentsPreview || "{}"}
          </pre>

          <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2">
            <span className="text-micro text-ink-muted">
              批准前不会执行，超时将自动拒绝
            </span>
            <div className="flex flex-wrap items-center gap-1.5">
              <Button
                size="xs"
                variant="primary"
                disabled={isResolving}
                data-testid="mcp-approval-allow-once"
                onClick={() => handleResolve("allow_once")}
              >
                <Check className="h-3 w-3" aria-hidden="true" />
                允许一次
              </Button>
              <Button
                size="xs"
                variant="secondary"
                disabled={isResolving}
                data-testid="mcp-approval-lease-15m"
                onClick={() => handleResolve("lease_15m")}
              >
                <Timer className="h-3 w-3" aria-hidden="true" />
                15 分钟内允许
              </Button>
              <Button
                size="xs"
                variant="danger-outline"
                disabled={isResolving}
                data-testid="mcp-approval-deny"
                onClick={() => handleResolve("deny")}
              >
                <X className="h-3 w-3" aria-hidden="true" />
                拒绝
              </Button>
            </div>
          </div>
        </div>
      ) : null}
    </CollapseGrid>
  );
}
