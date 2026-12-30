import { ArrowRightLeft, Info, Scissors } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { useChatStore } from "@/stores/chat-store";

export function ChatConfirmationDialog() {
  const pending = useChatStore((s) => s.pendingConfirmation);
  const isConfirming = useChatStore((s) => s.isConfirmingDecision);
  const confirmPendingDecision = useChatStore((s) => s.confirmPendingDecision);
  const cancelPendingDecision = useChatStore((s) => s.cancelPendingDecision);

  if (!pending) {
    return null;
  }

  const hasCrossServer = Boolean(
    pending.currentServer || pending.previousServer || pending.messages > 0,
  );
  const hasTruncation = pending.truncate > 0;

  const title =
    hasCrossServer && hasTruncation
      ? "确认切换推理服务并截断后续消息"
      : hasCrossServer
        ? "确认将历史上下文发送至当前服务"
        : "确认截断后续消息并重新生成";

  const description =
    "在您确认之前，当前对话未发生任何修改，也未向远端推理服务发送任何内容。";

  return (
    <Dialog
      open={true}
      onOpenChange={(open) => {
        if (!open && !isConfirming) {
          cancelPendingDecision();
        }
      }}
    >
      <DialogContent
        data-testid="chat-confirmation-dialog"
        title={title}
        description={description}
      >
        <div className="space-y-3 text-control">
          {hasCrossServer ? (
            <div
              data-testid="confirm-cross-server-section"
              className="space-y-2 rounded-md border border-warn-line bg-warn-bg p-3"
            >
              <div className="inline-flex items-center gap-1.5 font-semibold text-warn-ink">
                <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" />
                <span>切换服务继续对话确认</span>
              </div>
              <dl className="grid gap-1.5 text-meta text-ink">
                <div className="flex items-start justify-between gap-3">
                  <dt className="shrink-0 text-ink-secondary">原记录服务</dt>
                  <dd
                    data-testid="confirm-previous-server"
                    className="break-all text-right metric-num"
                  >
                    {pending.previousServer || "未知来源服务（历史未记录）"}
                  </dd>
                </div>
                <div className="flex items-start justify-between gap-3">
                  <dt className="shrink-0 text-ink-secondary">目标新服务</dt>
                  <dd
                    data-testid="confirm-current-server"
                    className="break-all text-right font-medium metric-num"
                  >
                    {pending.currentServer || "当前已连接服务"}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-3 border-t border-warn-line pt-1.5">
                  <dt className="text-ink-secondary">涉及历史范围</dt>
                  <dd className="metric-num">
                    <span data-testid="confirm-message-count">
                      {pending.messages} 条消息
                    </span>
                    {" · "}
                    <span data-testid="confirm-image-count">
                      {pending.images} 张图片
                    </span>
                  </dd>
                </div>
              </dl>
            </div>
          ) : null}

          {hasTruncation ? (
            <div
              data-testid="confirm-truncation-section"
              className="space-y-1.5 rounded-md border border-line bg-subtle p-3"
            >
              <div className="inline-flex items-center gap-1.5 font-semibold text-ink">
                <Scissors className="h-3.5 w-3.5 text-accent-strong" aria-hidden="true" />
                <span>对话尾部截断范围</span>
              </div>
              <p
                data-testid="confirm-truncate-count"
                className="text-meta text-ink-secondary metric-num"
              >
                确认后将删除末尾 {pending.truncate} 条消息，并基于更新后的内容重新生成回复。
              </p>
            </div>
          ) : null}

          <div className="flex items-start gap-2 px-0.5 text-meta text-ink-muted">
            <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>
              若确认期间连接服务、对话调用密钥、模型或对话版本发生变化，本次确认将自动失效以保护对话内容。
            </span>
          </div>

          <div className="flex items-center justify-end gap-2 pt-1">
            <Button
              size="sm"
              variant="ghost"
              disabled={isConfirming}
              data-testid="chat-confirm-cancel-btn"
              onClick={cancelPendingDecision}
            >
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={isConfirming}
              data-testid="chat-confirm-accept-btn"
              onClick={() => void confirmPendingDecision()}
            >
              确认继续
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
