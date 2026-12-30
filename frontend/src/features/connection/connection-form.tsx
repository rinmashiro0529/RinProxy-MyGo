import { AlertTriangle, CheckCircle2, KeyRound, Loader2, Server, ShieldCheck } from "lucide-react";
import type { RefObject } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { previewNormalizedServerUrl } from "@/lib/server-preview";
import { useWorkspaceStore } from "@/stores/workspace-store";

export interface ServerUrlFieldProps {
  inputId: string;
  inputRef?: RefObject<HTMLInputElement | null>;
  /** Prefix for the preview test ids (`server-normalized-preview` / `-invalid`). */
  testIdPrefix?: string;
}

/** HTTPS server address input bound to `serverDraft`, with a live normalized preview. */
export function ServerUrlField({ inputId, inputRef, testIdPrefix = "" }: ServerUrlFieldProps) {
  const serverDraft = useWorkspaceStore((s) => s.serverDraft);
  const setServerDraft = useWorkspaceStore((s) => s.setServerDraft);
  const preview = previewNormalizedServerUrl(serverDraft);

  return (
    <div className="space-y-2">
      <label htmlFor={inputId} className="block text-meta font-medium text-ink-secondary">
        CPA 服务器 HTTPS 地址
      </label>
      <div className="relative flex items-center">
        <Server
          className="pointer-events-none absolute left-3 h-4 w-4 text-ink-muted"
          aria-hidden="true"
        />
        <Input
          ref={inputRef}
          id={inputId}
          type="url"
          autoComplete="off"
          spellCheck={false}
          placeholder="https://cpa.example.com"
          value={serverDraft}
          onChange={(e) => setServerDraft(e.target.value)}
          className="h-9 pl-9"
        />
      </div>

      {preview.kind === "valid" ? (
        <div
          data-testid={`${testIdPrefix}server-normalized-preview`}
          className="flex flex-wrap items-center gap-x-2 gap-y-1 text-caption text-ink-secondary"
        >
          <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-ok-ink" aria-hidden="true" />
          <span>将连接至</span>
          <span className="break-all font-medium text-ink">{preview.normalizedUrl}</span>
          {preview.strippedManagementSuffix ? (
            <span className="w-full text-ink-muted">已识别管理页面地址，连接时使用根地址。</span>
          ) : null}
        </div>
      ) : preview.kind === "invalid" ? (
        <div
          data-testid={`${testIdPrefix}server-normalized-invalid`}
          className="flex items-start gap-1.5 text-caption text-warn-ink"
        >
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>{preview.reason}</span>
        </div>
      ) : (
        <p className="text-caption text-ink-muted">支持根地址、反向代理前缀，也可以直接粘贴管理页面地址。</p>
      )}
    </div>
  );
}

export interface ConnectionConfigFormProps {
  inputId?: string;
  inputRef?: RefObject<HTMLInputElement | null>;
  testIdPrefix?: "" | "sheet-";
  onSubmitted?: () => void;
}

/**
 * Shared connection controls for the settings connection section and `ConnectionSheet`.
 *
 * Security & Contract Invariants:
 * - Never renders any password or plaintext secret input element in WebView DOM.
 * - Never wraps Radix `<Switch>` inside a `<form>` element so DOM `<input>` count remains strictly 1.
 */
export function ConnectionConfigForm({
  inputId = "cpa-server-url-input",
  inputRef,
  testIdPrefix = "",
  onSubmitted,
}: ConnectionConfigFormProps) {
  const connectionSnapshot = useWorkspaceStore((s) => s.connectionSnapshot);
  const serverDraft = useWorkspaceStore((s) => s.serverDraft);
  const rememberDraft = useWorkspaceStore((s) => s.rememberDraft);
  const pendingSecret = useWorkspaceStore((s) => s.pendingSecret);
  const handleInvalidatedByAddressChange = useWorkspaceStore(
    (s) => s.handleInvalidatedByAddressChange,
  );
  const promptNotice = useWorkspaceStore((s) => s.promptNotice);
  const isPromptingKey = useWorkspaceStore((s) => s.isPromptingKey);
  const isSubmittingConnect = useWorkspaceStore((s) => s.isSubmittingConnect);
  const activeConnectIntentId = useWorkspaceStore((s) => s.activeConnectIntentId);

  const setRememberDraft = useWorkspaceStore((s) => s.setRememberDraft);
  const promptManagementKey = useWorkspaceStore((s) => s.promptManagementKey);
  const submitConnect = useWorkspaceStore((s) => s.submitConnect);
  const cancelActiveConnect = useWorkspaceStore((s) => s.cancelActiveConnect);

  const canCancelConnect =
    connectionSnapshot.state === "connecting" &&
    Boolean(connectionSnapshot.intentId || activeConnectIntentId);

  const tid = (name: string) => `${testIdPrefix}${name}`;

  const handleConnectClick = async () => {
    if (await submitConnect()) {
      onSubmitted?.();
    }
  };

  return (
    <div className="space-y-4 text-control">
      <ServerUrlField inputId={inputId} inputRef={inputRef} testIdPrefix={testIdPrefix} />

      {/* Management key: one line, captured only by the native secure window */}
      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line bg-sunken/70 px-3.5 py-2.5">
          <div className="flex min-w-0 items-center gap-2">
            <KeyRound className="h-3.5 w-3.5 shrink-0 text-accent-strong" aria-hidden="true" />
            <span className="font-medium text-ink">服务管理密钥</span>
            <Badge tone={pendingSecret ? "ok" : "outline"} data-testid={tid("secret-handle-badge")}>
              {pendingSecret ? `已就绪 · ${pendingSecret.hint || "已隐藏"}` : "尚未输入密钥"}
            </Badge>
          </div>
          <Button
            variant="outline"
            size="sm"
            disabled={!serverDraft.trim() || isPromptingKey}
            onClick={() => void promptManagementKey()}
            data-testid={tid("prompt-management-key-btn")}
          >
            {isPromptingKey ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : null}
            {isPromptingKey ? "等待安全窗口…" : pendingSecret ? "更换" : "输入密钥"}
          </Button>
        </div>
        <p className="text-caption text-ink-muted">
          密钥在系统安全窗口中输入，不经过此页面。请使用 CPA 服务管理密钥，对话调用密钥不适用。
        </p>

        {handleInvalidatedByAddressChange ? (
          <p role="alert" data-testid={tid("handle-invalidated-warning")} className="text-caption text-warn-ink">
            地址已修改，请重新输入密钥。
          </p>
        ) : null}

        {promptNotice ? (
          <p data-testid={tid("prompt-secret-notice")} className="text-caption text-ink-secondary">
            {promptNotice}
          </p>
        ) : null}
      </div>

      <div className="flex items-center justify-between gap-3">
        <div className="space-y-0.5">
          <div className="font-medium text-ink">记住此连接</div>
          <div className="text-caption text-ink-muted">在系统凭据保险箱中记住服务管理密钥和选中的对话调用密钥，下次连接时自动恢复。</div>
        </div>
        <Switch
          aria-label="记住连接凭据到系统保险箱"
          checked={rememberDraft}
          onCheckedChange={setRememberDraft}
        />
      </div>

      <div className="flex flex-wrap items-center gap-2 pt-1">
        <Button
          variant="primary"
          size="md"
          disabled={!pendingSecret?.handleId || !serverDraft.trim() || isSubmittingConnect}
          onClick={() => void handleConnectClick()}
          data-testid={tid("submit-connect-btn")}
        >
          {isSubmittingConnect ? (
            <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
          ) : (
            <ShieldCheck className="h-4 w-4" aria-hidden="true" />
          )}
          {isSubmittingConnect
            ? "正在验证…"
            : connectionSnapshot.state === "connected"
              ? "验证并切换"
              : "验证并连接"}
        </Button>

        {canCancelConnect ? (
          <Button
            variant="outline"
            size="md"
            onClick={() => void cancelActiveConnect()}
            data-testid={tid("cancel-connect-btn")}
          >
            取消验证
          </Button>
        ) : null}
      </div>
    </div>
  );
}
