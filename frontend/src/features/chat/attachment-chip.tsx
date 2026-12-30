import { AlertCircle, X } from "lucide-react";
import { useEffect, useState } from "react";
import type { ImageHandle, RejectedImage } from "@/bindings/system";
import { IconButton } from "@/components/ui/icon-button";
import { cn } from "@/lib/utils";

export const MAX_IMAGE_ATTACHMENTS = 4;

const IMAGE_REJECTION_LABELS: Readonly<Record<string, string>> = {
  tooMany: "最多添加 4 张图片",
  unsupportedType: "不支持的图片格式",
  decodeFailed: "无法解析图片",
  tooLarge: "单张图片超过 20 MB",
  dimensionsTooLarge: "图片像素尺寸过大",
  expired: "附件已过期，请重新添加",
};

export function describeImageRejection(reason: string): string {
  const key = reason.trim();
  return IMAGE_REJECTION_LABELS[key] ?? "无法添加图片";
}

export function formatRejectedImagesNotice(
  rejected: readonly RejectedImage[],
): string | null {
  if (rejected.length === 0) {
    return null;
  }
  const parts = rejected.slice(0, 3).map((item) => {
    const label = describeImageRejection(item.reason);
    const name = item.name.trim();
    return name ? `${name}：${label}` : label;
  });
  if (rejected.length > 3) {
    parts.push(`另有 ${rejected.length - 3} 项未添加`);
  }
  return parts.join("；");
}

export function isAttachmentExpired(
  handle: Pick<ImageHandle, "expiresAt">,
  nowMs: number = Date.now(),
): boolean {
  if (!handle.expiresAt) {
    return false;
  }
  const parsed = Date.parse(handle.expiresAt);
  if (!Number.isFinite(parsed)) {
    return false;
  }
  return parsed <= nowMs;
}

/**
 * Tracks live expiry clock for a list of image handles by scheduling a single
 * timer for the next upcoming expiration deadline.
 */
export function useAttachmentExpiryNow(
  handles: readonly ImageHandle[],
): number {
  const [tick, setTick] = useState(0);

  useEffect(() => {
    if (handles.length === 0) {
      return;
    }
    const current = Date.now();
    let nextDeadline = Number.POSITIVE_INFINITY;
    for (const handle of handles) {
      const ts = Date.parse(handle.expiresAt);
      if (Number.isFinite(ts) && ts > current && ts < nextDeadline) {
        nextDeadline = ts;
      }
    }
    if (!Number.isFinite(nextDeadline)) {
      return;
    }
    const delayMs = Math.max(50, nextDeadline - current + 25);
    const timer = window.setTimeout(() => {
      setTick((t) => t + 1);
    }, delayMs);
    return () => {
      window.clearTimeout(timer);
    };
  }, [handles, tick]);

  return Date.now();
}

export interface AttachmentChipProps {
  handle: ImageHandle;
  expired: boolean;
  onRemove: (handleId: string) => void;
}

export function AttachmentChip({
  handle,
  expired,
  onRemove,
}: AttachmentChipProps) {
  return (
    <div
      data-testid={`chat-attachment-chip-${handle.handleId}`}
      data-expired={expired ? "true" : "false"}
      className={cn(
        "relative flex items-center gap-2 rounded-md border p-1.5 pr-7 shadow-raised transition-colors duration-[var(--dur-fast)]",
        expired
          ? "border-danger-line bg-danger-bg text-danger-ink"
          : "border-line bg-surface text-ink",
      )}
    >
      <img
        src={handle.thumbnailDataUrl}
        alt="待发送图片"
        className={cn(
          "h-11 w-11 shrink-0 rounded-xs border border-line object-cover",
          expired && "opacity-50",
        )}
      />
      {expired ? (
        <div
          data-testid={`chat-attachment-expired-${handle.handleId}`}
          className="flex min-w-0 items-center gap-1 text-caption font-medium text-danger-ink"
        >
          <AlertCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>已过期，请重新添加</span>
        </div>
      ) : (
        <div className="min-w-0 text-caption text-ink-muted metric-num">
          {handle.width > 0 && handle.height > 0
            ? `${handle.width}×${handle.height}`
            : "图片"}
        </div>
      )}
      <IconButton
        label="移除图片"
        size="icon-sm"
        variant="ghost"
        data-testid={`chat-attachment-remove-${handle.handleId}`}
        onClick={() => onRemove(handle.handleId)}
        icon={<X className="h-3.5 w-3.5" aria-hidden="true" />}
        className="absolute right-0.5 top-0.5 h-6 w-6 rounded-full"
      />
    </div>
  );
}

export function AttachmentChipList({
  handles,
  nowMs,
  onRemove,
}: {
  handles: readonly ImageHandle[];
  nowMs: number;
  onRemove: (handleId: string) => void;
}) {
  if (handles.length === 0) {
    return null;
  }
  return (
    <div
      data-testid="chat-attachment-list"
      className="mb-2 flex flex-wrap items-center gap-2"
    >
      {handles.map((handle) => (
        <AttachmentChip
          key={handle.handleId}
          handle={handle}
          expired={isAttachmentExpired(handle, nowMs)}
          onRemove={onRemove}
        />
      ))}
    </div>
  );
}
