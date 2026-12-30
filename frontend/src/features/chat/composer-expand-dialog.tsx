import { useEffect, useRef } from "react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";

/** Full-height editor for long drafts; edits the same draft as the inline composer. */
export function ComposerExpandDialog({
  open,
  onOpenChange,
  value,
  onChange,
  onSend,
  canSend,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  value: string;
  onChange: (value: string) => void;
  onSend: () => void;
  canSend: boolean;
}) {
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  useEffect(() => {
    if (open) {
      const el = textareaRef.current;
      el?.focus();
      el?.setSelectionRange(el.value.length, el.value.length);
    }
  }, [open]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title="编辑消息"
        description="Ctrl+Enter 发送；关闭后内容保留在输入框中。"
        data-testid="chat-composer-expand-dialog"
        className="w-[min(96vw,56rem)]"
      >
        <textarea
          ref={textareaRef}
          aria-label="展开编辑消息"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            const native = e.nativeEvent as globalThis.KeyboardEvent;
            if (
              e.key === "Enter" &&
              (e.ctrlKey || e.metaKey) &&
              !native.isComposing &&
              native.keyCode !== 229 &&
              canSend
            ) {
              e.preventDefault();
              onSend();
            }
          }}
          className="h-[60vh] w-full resize-none rounded-sm border border-line bg-canvas p-3 text-body leading-relaxed text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
        />
        <div className="mt-3 flex justify-end gap-2">
          <Button size="sm" variant="outline" onClick={() => onOpenChange(false)}>
            完成
          </Button>
          <Button size="sm" variant="primary" disabled={!canSend} onClick={onSend}>
            发送
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
