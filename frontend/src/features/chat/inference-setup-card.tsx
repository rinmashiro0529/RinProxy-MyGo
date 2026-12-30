import { KeyRound, Loader2 } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useChatStore } from "@/stores/chat-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

export const INFERENCE_SETUP_CARD_ID = "chat-inference-setup-card";

/**
 * Guided 3-step inference key setup, shown while no key is bound.
 * Discovery only runs on explicit click (zero auto-discovery on mount); options show
 * the redacted `hint` only and submit the opaque `optionId` only (INV-002).
 */
export function InferenceSetupCard({
  idPrefix = "chat",
  className,
}: {
  /** Distinct DOM ids / test ids when the card is also mounted in settings or onboarding. */
  idPrefix?: string;
  className?: string;
} = {}) {
  const tid = (name: string) => `${idPrefix}-${name}`;
  const bound = useChatStore((s) => s.inferenceState.bound);
  const options = useChatStore((s) => s.inferenceState.options);
  const status = useChatStore((s) => s.inferenceState.status);
  const restoringConnection = useWorkspaceStore((s) => s.initializing && s.connectionSnapshot.state !== "connected");
  const isDiscoveringKeys = useChatStore((s) => s.isDiscoveringKeys);
  const isSelectingKey = useChatStore((s) => s.isSelectingKey);
  const isRefreshingModels = useChatStore((s) => s.isRefreshingModels);
  const [discovered, setDiscovered] = useState(false);
  const [autoBound, setAutoBound] = useState(false);
  const [chosenOptionId, setChosenOptionId] = useState("");

  const handleDiscover = async () => {
    const choices = await useChatStore.getState().discoverInferenceKeys();
    if (!choices) {
      return;
    }
    setDiscovered(true);
    setChosenOptionId("");
    if (choices.selected) {
      setAutoBound(true);
      await useChatStore.getState().refreshModels();
    } else {
      setAutoBound(false);
    }
  };

  const handleBind = async () => {
    if (!chosenOptionId) {
      return;
    }
    const ok = await useChatStore.getState().selectInferenceKey(chosenOptionId);
    if (ok) {
      setChosenOptionId("");
      await useChatStore.getState().refreshModels();
    }
  };

  const busy = isDiscoveringKeys || isSelectingKey || isRefreshingModels;

  if (restoringConnection || status === "restoring") {
    return <p role="status" className="p-4 text-meta text-ink-secondary">正在恢复连接、对话调用密钥和模型目录…</p>;
  }
  if (status === "unsynced") {
    return <div role="status" className="flex items-center gap-2 p-4 text-meta">
      推理状态未同步。
      <Button variant="outline" size="sm" onClick={() => void useChatStore.getState().refreshInferenceState()}>重新读取状态</Button>
    </div>;
  }
  if (status === "catalogFailed" && idPrefix === "chat") {
    return <div role="status" className="flex items-center gap-2 p-4 text-meta">
      模型目录加载失败，密钥未被删除。
      <Button variant="outline" size="sm" disabled={busy} onClick={() => void useChatStore.getState().refreshModels()}>重试模型列表</Button>
    </div>;
  }
  return (
    <section
      id={tid("inference-setup-card")}
      data-testid={tid("inference-setup-card")}
      aria-labelledby={tid("inference-setup-title")}
      tabIndex={-1}
      className={cn(
        "mx-auto w-full max-w-xl space-y-4 rounded-lg border border-line bg-surface p-5 focus:outline-none",
        className,
      )}
    >
      <div className="space-y-1">
        <h2 id={tid("inference-setup-title")} className="text-title-sm font-semibold text-ink">
          选择对话调用密钥
        </h2>
        <p className="text-meta text-ink-secondary">
          {status === "keyRejected" ? "调用密钥被拒绝，请重新查找或更换。"
            : status === "vaultCorrupt" ? "保存的调用密钥无法解密，请重新绑定。"
            : status === "vaultUnavailable" ? "无法读取系统凭据保险箱，请检查访问权限后重试。"
            : status === "vaultWriteFailed" ? "调用密钥保存失败，请检查系统凭据保险箱后重新绑定。"
            : "对话使用你在 CPA 中的客户端调用密钥。密钥只保存在本机，界面仅显示脱敏提示。"}
        </p>
      </div>

      <ol className="space-y-4 text-control">
        <li className="space-y-2">
          <div className="font-medium text-ink">1. 查找可用密钥</div>
          <Button
            size="sm"
            variant={discovered ? "outline" : "primary"}
            disabled={busy}
            onClick={() => void handleDiscover()}
            data-testid={tid("discover-keys-btn")}
          >
            {isDiscoveringKeys ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            查找可用调用密钥
          </Button>
        </li>

        <li className="space-y-2">
          <div className={cn("font-medium", options.length === 0 ? "text-ink-muted" : "text-ink")}>
            2. 选择密钥
          </div>
          {options.length > 0 ? (
            <div
              role="radiogroup"
              aria-label="对话调用密钥候选"
              data-testid={tid("key-options")}
              className="space-y-1"
            >
              {options.map((opt) => (
                <label
                  key={opt.optionId}
                  className={cn(
                    "flex items-center gap-2 rounded-sm border px-3 py-2",
                    chosenOptionId === opt.optionId
                      ? "border-line-strong bg-subtle"
                      : "border-line hover:bg-subtle",
                  )}
                >
                  <input
                    type="radio"
                    name={tid("inference-key")}
                    value={opt.optionId}
                    checked={chosenOptionId === opt.optionId}
                    disabled={busy}
                    onChange={() => setChosenOptionId(opt.optionId)}
                    data-testid={tid(`key-option-${opt.optionId}`)}
                    className="accent-accent"
                  />
                  <span className="metric-num text-ink">{opt.hint}</span>
                </label>
              ))}
            </div>
          ) : autoBound || bound ? (
            <p
              role="status"
              data-testid={tid("key-auto-bound-notice")}
              className="text-meta font-medium text-ok-ink"
            >
              ✓ 已自动绑定对话调用密钥
            </p>
          ) : (
            <p className="text-meta text-ink-muted">
              {discovered ? "当前服务没有返回候选密钥。" : "完成第 1 步后在这里选择。"}
            </p>
          )}
        </li>

        <li className="space-y-2">
          <div className={cn("font-medium", !chosenOptionId ? "text-ink-muted" : "text-ink")}>
            3. 绑定并加载模型
          </div>
          <Button
            size="sm"
            variant="primary"
            disabled={!chosenOptionId || busy}
            onClick={() => void handleBind()}
            data-testid={tid("bind-key-btn")}
          >
            {isSelectingKey || isRefreshingModels ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : null}
            使用此密钥
          </Button>
        </li>
      </ol>
    </section>
  );
}
