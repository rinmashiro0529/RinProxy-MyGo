import { ArrowLeft, ArrowRight, Check, KeyRound, Loader2, RefreshCw, ShieldCheck } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { BrandMark } from "@/components/brand-mark";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Notice } from "@/components/ui/notice";
import { Switch } from "@/components/ui/switch";
import { ServerUrlField } from "@/features/connection/connection-form";
import { describeErrorCode } from "@/lib/formatters";
import { previewNormalizedServerUrl } from "@/lib/server-preview";
import { cn } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

type Step = 1 | 2 | 3 | 4;

const STEP_LABELS: Readonly<Record<Step, string>> = {
  1: "服务地址",
  2: "服务管理密钥",
  3: "验证连接",
  4: "对话调用密钥",
};

function StepIndicator({ step }: { step: Step }) {
  return (
    <ol
      aria-label="引导步骤"
      className="flex flex-wrap items-center gap-x-3.5 gap-y-1.5 border-y border-line-hairline py-3 text-meta"
    >
      {([1, 2, 3, 4] as const).map((n) => (
        <li
          key={n}
          aria-current={n === step ? "step" : undefined}
          className={cn(
            "flex items-center gap-1.5 transition-colors duration-[var(--dur-fast)]",
            n === step ? "font-semibold text-ink" : n < step ? "text-ok-ink" : "text-ink-muted",
          )}
        >
          <span
            aria-hidden="true"
            className={cn(
              "flex h-5 w-5 items-center justify-center rounded-full border text-caption metric-num transition-colors duration-[var(--dur-fast)]",
              n === step
                ? "border-ink bg-ink font-semibold text-canvas"
                : n < step
                  ? "border-ok-line bg-ok-bg"
                  : "border-line bg-sunken/60",
            )}
          >
            {n < step ? <Check className="h-3 w-3" /> : n}
          </span>
          {STEP_LABELS[n]}
        </li>
      ))}
    </ol>
  );
}

function describeInferenceStatusCopy(status: string | undefined): string {
  switch (status) {
    case "keyRejected":
      return "对话调用密钥被服务端拒绝，请重新查找或更换。";
    case "vaultCorrupt":
      return "已保存的对话调用密钥无法解密，请重新选择绑定。";
    case "vaultUnavailable":
      return "无法读取系统凭据保险箱，请检查系统访问权限后重试。";
    case "vaultWriteFailed":
      return "对话调用密钥保存未成功，请检查系统凭据保险箱后重新选择。";
    default:
      return "对话使用你在 CPA 中的客户端调用密钥。密钥仅在后台服务中使用，界面只显示脱敏提示。";
  }
}

/**
 * First-run guide: ① server address → ② service management key in native secure window
 * (auto-starts verification on entry) → ③ verify (cancellable) → ④ dialogue key (auto-discovers) → chat.
 * Zero password inputs (INV-002); a failed attempt keeps every previous state (INV-003).
 */
export function OnboardingFlow({ onClose }: { onClose: () => void }) {
  const [step, setStep] = useState<Step>(1);
  const [attemptSeq, setAttemptSeq] = useState<string | null>(null);
  const [autoBoundKey, setAutoBoundKey] = useState(false);
  const [discoveredKeys, setDiscoveredKeys] = useState(false);
  const [chosenOptionId, setChosenOptionId] = useState("");
  const [rebindingKey, setRebindingKey] = useState(false);
  const autoDiscoveredStep4Ref = useRef(false);

  const serverDraft = useWorkspaceStore((s) => s.serverDraft);
  const rememberDraft = useWorkspaceStore((s) => s.rememberDraft);
  const pendingSecret = useWorkspaceStore((s) => s.pendingSecret);
  const promptNotice = useWorkspaceStore((s) => s.promptNotice);
  const handleInvalidated = useWorkspaceStore((s) => s.handleInvalidatedByAddressChange);
  const isPromptingKey = useWorkspaceStore((s) => s.isPromptingKey);
  const isSubmittingConnect = useWorkspaceStore((s) => s.isSubmittingConnect);
  const connectionActionError = useWorkspaceStore((s) => s.connectionActionError);
  const snapshot = useWorkspaceStore((s) => s.connectionSnapshot);
  const activeConnectIntentId = useWorkspaceStore((s) => s.activeConnectIntentId);

  const inferenceState = useChatStore((s) => s.inferenceState);
  const isDiscoveringKeys = useChatStore((s) => s.isDiscoveringKeys);
  const isSelectingKey = useChatStore((s) => s.isSelectingKey);
  const isRefreshingModels = useChatStore((s) => s.isRefreshingModels);
  const chatActionError = useChatStore((s) => s.chatActionError);

  const setWorkspace = useNavigationStore((s) => s.setWorkspace);

  const inferenceBound = inferenceState.bound;
  const inferenceOptions = inferenceState.options;
  const inferenceBusy = isDiscoveringKeys || isSelectingKey || isRefreshingModels;

  const preview = previewNormalizedServerUrl(serverDraft);
  const connected = snapshot.state === "connected";
  const settledAfterAttempt =
    attemptSeq !== null && snapshot.seq !== attemptSeq && snapshot.state !== "connecting";
  const failureCode =
    connectionActionError || (settledAfterAttempt && !connected ? snapshot.lastError || "connectFailed" : "");
  const failed = step === 3 && !isSubmittingConnect && Boolean(failureCode);

  useEffect(() => {
    if (step === 3 && connected && !connectionActionError) {
      setStep(4);
    }
  }, [step, connected, connectionActionError]);

  // Step 4: automatically discover dialogue invocation keys once upon entering.
  useEffect(() => {
    if (step !== 4) {
      autoDiscoveredStep4Ref.current = false;
      return;
    }
    if (autoDiscoveredStep4Ref.current) {
      return;
    }
    autoDiscoveredStep4Ref.current = true;

    let cancelled = false;
    void (async () => {
      const initialChat = useChatStore.getState();
      if (initialChat.inferenceState.bound) {
        if (!cancelled) {
          setAutoBoundKey(true);
        }
        if (initialChat.inferenceState.models.length === 0) {
          await initialChat.refreshModels();
        }
        return;
      }

      const choices = await initialChat.discoverInferenceKeys();
      if (cancelled || !choices) {
        return;
      }
      setDiscoveredKeys(true);
      setChosenOptionId("");

      if (choices.selected || useChatStore.getState().inferenceState.bound) {
        setAutoBoundKey(true);
        await useChatStore.getState().refreshModels();
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [step]);

  const startVerify = async () => {
    const ws = useWorkspaceStore.getState();
    setAttemptSeq(ws.connectionSnapshot.seq);
    setStep(3);
    await ws.submitConnect();
  };

  const handlePromptManagementKey = async () => {
    const ws = useWorkspaceStore.getState();
    await ws.promptManagementKey();
    if (useWorkspaceStore.getState().pendingSecret?.handleId) {
      await startVerify();
    }
  };

  const handleDiscoverDialogueKeys = async () => {
    const choices = await useChatStore.getState().discoverInferenceKeys();
    if (!choices) {
      return;
    }
    setDiscoveredKeys(true);
    setChosenOptionId("");
    if (choices.selected || useChatStore.getState().inferenceState.bound) {
      setAutoBoundKey(true);
      setRebindingKey(false);
      await useChatStore.getState().refreshModels();
    }
  };

  const handleBindDialogueKey = async () => {
    if (!chosenOptionId) {
      return;
    }
    const ok = await useChatStore.getState().selectInferenceKey(chosenOptionId);
    if (ok) {
      setAutoBoundKey(false);
      setRebindingKey(false);
      await useChatStore.getState().refreshModels();
    }
  };

  const finish = () => {
    setWorkspace("chat");
    onClose();
  };

  const canCancel = snapshot.state === "connecting" && Boolean(snapshot.intentId || activeConnectIntentId);
  const showManualKeyCard = !inferenceBound || rebindingKey;

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby="onboarding-title"
      data-testid="onboarding-flow"
      data-step={step}
      className="fixed inset-0 z-40 flex flex-col overflow-y-auto bg-canvas text-ink"
    >
      <div
        aria-hidden="true"
        data-testid="onboarding-titlebar-drag-strip"
        className="native-titlebar-drag-strip sticky top-0 z-10 w-full shrink-0"
      />
      <div className="mx-auto flex flex-1 w-full max-w-xl flex-col justify-center px-4 pb-10 pt-2">
        <div className="space-y-5 rounded-xl border border-line bg-surface p-6 shadow-overlay sm:p-8">
          <div className="flex items-start justify-between gap-3.5">
            <BrandMark className="h-10 w-10 shrink-0 rounded-sm" />
            <div className="min-w-0 flex-1 space-y-1">
              <h2
                id="onboarding-title"
                className="font-serif text-display font-semibold tracking-tight text-ink"
              >
                欢迎使用 CPA Quota
              </h2>
              <p className="text-body text-ink-secondary">
                连接你的 CPA 服务以同步账号额度、费用与对话模型；也可暂不连接先进入主界面。
              </p>
            </div>
            <Button size="sm" variant="ghost" onClick={onClose} data-testid="onboarding-later-btn">
              暂不连接
            </Button>
          </div>

          <StepIndicator step={step} />

          {step === 1 ? (
            <div className="space-y-4" data-testid="onboarding-step-server">
              <ServerUrlField inputId="onboarding-server-url-input" testIdPrefix="onboarding-" />
              <div className="flex justify-end pt-1">
                <Button
                  variant="primary"
                  disabled={preview.kind !== "valid"}
                  onClick={() => setStep(2)}
                  data-testid="onboarding-next-btn"
                >
                  下一步
                  <ArrowRight className="h-4 w-4" aria-hidden="true" />
                </Button>
              </div>
            </div>
          ) : null}

          {step === 2 ? (
            <div className="space-y-4" data-testid="onboarding-step-key">
              <div className="space-y-1">
                <h3 className="text-title-sm font-semibold text-ink">输入服务管理密钥</h3>
                <p className="text-meta text-ink-secondary">
                  密钥由系统安全窗口采集，不经过此页面；录入完成后将自动开始验证并连接。请使用 CPA 服务管理密钥，对话调用密钥不适用。
                </p>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line bg-sunken/70 px-3.5 py-2.5 text-control">
                <span className="min-w-0 break-all text-ink-secondary">
                  {preview.kind === "valid" ? preview.normalizedUrl : serverDraft}
                </span>
                <Badge tone={pendingSecret ? "ok" : "outline"} data-testid="onboarding-key-badge">
                  {pendingSecret ? `已就绪 · ${pendingSecret.hint || "已隐藏"}` : "尚未输入密钥"}
                </Badge>
              </div>
              {handleInvalidated ? (
                <p role="alert" className="text-caption text-warn-ink">
                  地址已修改，请重新输入服务管理密钥。
                </p>
              ) : null}
              {promptNotice ? (
                <p data-testid="onboarding-prompt-notice" className="text-caption text-ink-secondary">
                  {promptNotice}
                </p>
              ) : null}
              <div className="flex items-center justify-between gap-3 rounded-md border border-line-hairline bg-sunken/40 px-3.5 py-3 text-control">
                <div className="space-y-0.5">
                  <div className="font-medium text-ink">记住此连接</div>
                  <div className="text-caption text-ink-muted">
                    服务管理密钥和之后选中的对话调用密钥将保存在系统凭据保险箱，下次启动时自动恢复。
                  </div>
                </div>
                <Switch
                  aria-label="记住此连接"
                  checked={rememberDraft}
                  onCheckedChange={(checked) => useWorkspaceStore.getState().setRememberDraft(checked)}
                />
              </div>
              <Button
                variant={pendingSecret ? "outline" : "primary"}
                disabled={isPromptingKey || isSubmittingConnect}
                onClick={() => void handlePromptManagementKey()}
                data-testid="onboarding-prompt-key-btn"
              >
                {isPromptingKey ? (
                  <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
                ) : (
                  <KeyRound className="h-4 w-4" aria-hidden="true" />
                )}
                {isPromptingKey
                  ? "等待安全窗口…"
                  : pendingSecret
                    ? "重新输入服务管理密钥"
                    : "输入服务管理密钥"}
              </Button>
              <div className="flex items-center justify-between gap-2 pt-1">
                <Button variant="ghost" onClick={() => setStep(1)}>
                  <ArrowLeft className="h-4 w-4" aria-hidden="true" />
                  上一步
                </Button>
                <Button
                  variant="primary"
                  disabled={!pendingSecret?.handleId || isSubmittingConnect}
                  onClick={() => void startVerify()}
                  data-testid="onboarding-submit-btn"
                >
                  <ShieldCheck className="h-4 w-4" aria-hidden="true" />
                  验证并连接
                </Button>
              </div>
            </div>
          ) : null}

          {step === 3 ? (
            <div className="space-y-4" data-testid="onboarding-step-verify">
              {failed ? (
                <>
                  <Notice
                    tone="danger"
                    role="alert"
                    data-testid="onboarding-connect-failed"
                    title={`连接未完成：${describeErrorCode(failureCode)}`}
                  >
                    地址和之前的状态都已保留，可以修改后重试。
                    <span className="block text-caption opacity-80">错误代码 {failureCode}</span>
                  </Notice>
                  <div className="flex flex-wrap justify-end gap-2">
                    <Button variant="outline" onClick={() => setStep(1)} data-testid="onboarding-edit-server-btn">
                      修改地址
                    </Button>
                    <Button variant="primary" onClick={() => setStep(2)} data-testid="onboarding-retry-key-btn">
                      重新输入服务管理密钥
                    </Button>
                  </div>
                </>
              ) : (
                <>
                  <div className="rounded-md border border-line bg-sunken/60 px-4 py-3.5">
                    <p data-testid="onboarding-connecting" className="flex items-center gap-2.5 text-control text-ink-secondary">
                      <Loader2 className="h-4 w-4 animate-spin text-accent-strong" aria-hidden="true" />
                      正在验证 {snapshot.candidateAddress || serverDraft}…
                    </p>
                  </div>
                  <div className="flex justify-end">
                    <Button
                      variant="outline"
                      disabled={!canCancel}
                      onClick={() => void useWorkspaceStore.getState().cancelActiveConnect()}
                      data-testid="onboarding-cancel-connect-btn"
                    >
                      取消验证
                    </Button>
                  </div>
                </>
              )}
            </div>
          ) : null}

          {step === 4 ? (
            <div className="space-y-4" data-testid="onboarding-step-inference">
              <div className="flex items-center gap-2 rounded-md border border-ok-line bg-ok-bg px-3.5 py-2.5 text-control font-medium text-ok-ink">
                <Check className="h-4 w-4 shrink-0" aria-hidden="true" />
                <span className="break-all">已连接 {snapshot.serverAddress}</span>
              </div>

              {inferenceBound && !rebindingKey ? (
                <div
                  data-testid="onboarding-inference-ready"
                  className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-line bg-sunken/40 px-4 py-3 text-control"
                >
                  <div className="space-y-0.5">
                    <div className="font-medium text-ok-ink">
                      {autoBoundKey ? "✓ 已自动就绪对话调用密钥" : "✓ 已就绪对话调用密钥"}
                    </div>
                    <div className="text-meta text-ink-secondary">
                      {isRefreshingModels
                        ? "正在同步对话模型目录…"
                        : inferenceState.models.length > 0
                          ? `已同步 ${inferenceState.models.length} 个可用对话模型，点击下方按钮即可开始对话。`
                          : "对话调用密钥已绑定，进入主界面后即可开始对话。"}
                    </div>
                  </div>
                  <Button
                    size="xs"
                    variant="outline"
                    disabled={inferenceBusy}
                    onClick={() => setRebindingKey(true)}
                    data-testid="onboarding-rebind-key-btn"
                  >
                    更换密钥
                  </Button>
                </div>
              ) : null}

              {showManualKeyCard ? (
                <section
                  id="onboarding-inference-setup-card"
                  data-testid="onboarding-inference-setup-card"
                  aria-labelledby="onboarding-inference-setup-title"
                  className="space-y-3.5 rounded-lg border border-line bg-sunken/40 p-4 text-control"
                >
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="space-y-1">
                      <h3
                        id="onboarding-inference-setup-title"
                        className="text-title-sm font-semibold text-ink"
                      >
                        设置对话调用密钥
                      </h3>
                      <p className="text-meta text-ink-secondary">
                        {describeInferenceStatusCopy(inferenceState.status)}
                      </p>
                    </div>
                    <Button
                      size="xs"
                      variant={discoveredKeys || inferenceOptions.length > 0 ? "outline" : "primary"}
                      disabled={inferenceBusy}
                      onClick={() => void handleDiscoverDialogueKeys()}
                      data-testid="onboarding-discover-keys-btn"
                    >
                      {isDiscoveringKeys ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                      ) : (
                        <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                      )}
                      {isDiscoveringKeys
                        ? "正在查找…"
                        : discoveredKeys || inferenceOptions.length > 0
                          ? "重新查找密钥"
                          : "从 CPA 查找对话调用密钥"}
                    </Button>
                  </div>

                  {inferenceOptions.length > 0 ? (
                    <div className="space-y-2.5">
                      <div
                        role="radiogroup"
                        aria-label="对话调用密钥候选"
                        data-testid="onboarding-key-options"
                        className="space-y-1.5"
                      >
                        {inferenceOptions.map((opt) => (
                          <label
                            key={opt.optionId}
                            className={cn(
                              "flex items-center gap-2 rounded-sm border px-3 py-2",
                              chosenOptionId === opt.optionId
                                ? "border-line-strong bg-subtle"
                                : "border-line bg-surface hover:bg-subtle",
                            )}
                          >
                            <input
                              type="radio"
                              name="onboarding-inference-key"
                              value={opt.optionId}
                              checked={chosenOptionId === opt.optionId}
                              disabled={inferenceBusy}
                              onChange={() => setChosenOptionId(opt.optionId)}
                              data-testid={`onboarding-key-option-${opt.optionId}`}
                              className="accent-accent"
                            />
                            <span className="metric-num text-ink">{opt.hint}</span>
                          </label>
                        ))}
                      </div>
                      <div className="flex flex-wrap items-center justify-end gap-2">
                        {rebindingKey ? (
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={inferenceBusy}
                            onClick={() => setRebindingKey(false)}
                          >
                            取消更换
                          </Button>
                        ) : null}
                        <Button
                          size="sm"
                          variant="primary"
                          disabled={!chosenOptionId || inferenceBusy}
                          onClick={() => void handleBindDialogueKey()}
                          data-testid="onboarding-bind-key-btn"
                        >
                          {isSelectingKey || isRefreshingModels ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                          ) : null}
                          使用此密钥
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <p className="text-meta text-ink-muted">
                      {isDiscoveringKeys
                        ? "正在从已连接的服务查找可用的对话调用密钥…"
                        : discoveredKeys
                          ? "当前服务未返回可用的对话调用密钥，可先跳过，稍后在服务管理或设置中添加。"
                          : "点击上方按钮查找可用的对话调用密钥。"}
                    </p>
                  )}

                  {chatActionError ? (
                    <p role="alert" className="text-caption text-danger-ink">
                      {chatActionError}
                    </p>
                  ) : null}
                </section>
              ) : null}

              <div className="flex justify-end gap-2 pt-1">
                {inferenceBound ? null : (
                  <Button variant="ghost" onClick={finish} data-testid="onboarding-skip-btn">
                    跳过
                  </Button>
                )}
                <Button variant="primary" disabled={!inferenceBound} onClick={finish} data-testid="onboarding-finish-btn">
                  开始对话
                  <ArrowRight className="h-4 w-4" aria-hidden="true" />
                </Button>
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}

/**
 * Shows the guide once per session when a real host launch resolves to `unconfigured`
 * (no saved connection, no restore failure). A launch that resolves to a configured
 * connection marks it dismissed, so forgetting a connection later never re-opens it.
 */
export function OnboardingGate() {
  const dismissed = useNavigationStore((s) => s.onboardingDismissed);
  const dismissOnboarding = useNavigationStore((s) => s.dismissOnboarding);
  const hostRuntimeAvailable = useWorkspaceStore((s) => s.hostRuntimeAvailable);
  const initialized = useWorkspaceStore((s) => s.initialized);
  const state = useWorkspaceStore((s) => s.connectionSnapshot.state);
  const tainted = useWorkspaceStore((s) => s.connectionSnapshot.tainted);
  const restoreFailure = useWorkspaceStore((s) => s.restoreFailure);
  const [engaged, setEngaged] = useState(false);

  const firstRun = state === "unconfigured" && !tainted && !restoreFailure;

  useEffect(() => {
    if (dismissed || engaged || !hostRuntimeAvailable || !initialized) {
      return;
    }
    if (firstRun) {
      setEngaged(true);
    } else {
      dismissOnboarding();
    }
  }, [dismissed, engaged, hostRuntimeAvailable, initialized, firstRun, dismissOnboarding]);

  if (dismissed || !engaged) {
    return null;
  }
  return <OnboardingFlow onClose={dismissOnboarding} />;
}
