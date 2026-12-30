import { KeyRound, Loader2, MessageSquareOff, RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { InferenceSetupCard } from "@/features/chat/inference-setup-card";
import { ModelSelector } from "@/features/chat/model-picker";
import { useChatStore } from "@/stores/chat-store";
import { SettingRow, SettingsCard } from "./settings-ui";

/** 设置 · 推理与模型: inference key binding (opaque `optionId` only), model catalog and default model. */
export function InferenceSection() {
  const chatHostAvailable = useChatStore((s) => s.chatHostAvailable);
  const inferenceState = useChatStore((s) => s.inferenceState);
  const isRefreshingModels = useChatStore((s) => s.isRefreshingModels);
  const isSelectingModel = useChatStore((s) => s.isSelectingModel);
  const chatActionError = useChatStore((s) => s.chatActionError);
  const startChatSync = useChatStore((s) => s.startChatSync);
  const [rebinding, setRebinding] = useState(false);

  // Read-only state sync (getInferenceState only; never auto-discovers keys).
  useEffect(() => startChatSync(), [startChatSync]);

  if (!chatHostAvailable) {
    return (
      <EmptyState
        data-testid="settings-inference-unavailable"
        icon={<MessageSquareOff className="h-5 w-5" />}
        title="需要在桌面应用中设置"
        description="对话调用密钥和模型目录由后台服务管理，浏览器预览中不可用。"
      />
    );
  }

  const { bound, models, modelId } = inferenceState;
  const effort = inferenceState.effort || "automatic";
  const showSetup = !bound || rebinding || inferenceState.status === "restoring";

  return (
    <div className="space-y-5" data-testid="settings-inference-section">
      <SettingsCard
        title="对话调用密钥"
        description="对话使用你在 CPA 中的对话调用密钥，界面只显示脱敏提示。"
        action={
          <Badge tone={bound ? "ok" : "warn"} data-testid="settings-inference-bound-badge">
            {inferenceState.status === "restoring" ? "恢复中" : inferenceState.status === "catalogFailed" ? "目录未同步" : bound ? "已设置" : "未设置"}
          </Badge>
        }
      >
        {bound ? (
          <SettingRow
            label="当前密钥已可用"
            description="需要换用其他密钥时，重新从 CPA 查找并选择。"
            control={
              <Button
                size="sm"
                variant="outline"
                onClick={() => setRebinding((v) => !v)}
                data-testid="settings-rebind-key-btn"
              >
                <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
                {rebinding ? "收起" : "重新选择"}
              </Button>
            }
          />
        ) : null}
        {showSetup ? <InferenceSetupCard idPrefix="settings" className="max-w-none bg-sunken/50 shadow-none" /> : null}
      </SettingsCard>

      <SettingsCard
        title="模型"
        description={bound ? `模型目录中共有 ${models.length} 个模型` : "设置对话调用密钥后可以加载模型目录。"}
        action={
          <Button
            size="sm"
            variant="outline"
            disabled={!bound || isRefreshingModels}
            onClick={() => void useChatStore.getState().refreshModels()}
            data-testid="settings-refresh-models-btn"
          >
            {isRefreshingModels ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            刷新模型目录
          </Button>
        }
      >
        <SettingRow
          label="默认模型"
          description="新对话默认使用这个模型，也可以在对话顶部随时切换。"
          control={
            <ModelSelector
              value={modelId}
              models={models}
              disabled={!bound || models.length === 0 || isSelectingModel}
              isRefreshing={isRefreshingModels}
              onRefresh={() => void useChatStore.getState().refreshModels()}
              onValueChange={(next) =>
                void useChatStore.getState().selectModel(next, effort)
              }
              allowArenaLaunch={false}
              triggerTestId="settings-default-model-trigger"
              testIdPrefix="settings-default-model"
              triggerVariant="surface"
              triggerClassName="h-8 min-w-56 max-w-72 px-3 text-control"
              ariaLabel="默认模型"
              placeholder={models.length === 0 ? "暂无模型" : "选择模型"}
              align="end"
            />
          }
        />
        {chatActionError ? (
          <p role="alert" className="text-caption text-danger-ink">
            {chatActionError}
          </p>
        ) : null}
      </SettingsCard>
    </div>
  );
}
