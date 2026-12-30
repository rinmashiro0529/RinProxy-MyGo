import { create } from "zustand";
import {
  type DesktopNotificationCategory,
  getDesktopBridgeClient,
  UNCONNECTED_HOST_RUNTIME_LABEL,
} from "@/lib/bridge-client";
import { describeErrorCode } from "@/lib/formatters";
import {
  createSnapshotWatermark,
  evaluateReplaceableSnapshot,
  type FrameDecisionReason,
  type SnapshotWatermarkState,
} from "@/stores/operation-guard";
import { useNavigationStore } from "@/stores/navigation-store";
import type {
  DeepLinkResultDTO,
  DesktopStateDTO,
  NotificationResultDTO,
} from "../bindings/system";

export interface PendingNavigationEvent {
  readonly nonce: number;
  readonly target: DeepLinkResultDTO;
}

export const INITIAL_DESKTOP_STATE: DesktopStateDTO = {
  seq: "0",
  trayAvailable: false,
  notificationsAvailable: false,
  notificationPermission: "unavailable",
  sharingEnabled: false,
  privacyShield: false,
  sharedProjection: null,
  pendingNavigation: null,
  lastNotice: null,
};

const LOWERCASE_UUID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

let fallbackUuidCounter = 0;

export function isValidLowercaseUuid(value: string): boolean {
  return LOWERCASE_UUID_PATTERN.test(value);
}

export function generateCorrelationUuid(): string {
  if (
    typeof globalThis.crypto !== "undefined" &&
    typeof globalThis.crypto.randomUUID === "function"
  ) {
    const candidate = globalThis.crypto.randomUUID().toLowerCase();
    if (isValidLowercaseUuid(candidate)) {
      return candidate;
    }
  }
  if (
    typeof globalThis.crypto !== "undefined" &&
    typeof globalThis.crypto.getRandomValues === "function"
  ) {
    const bytes = new Uint8Array(16);
    globalThis.crypto.getRandomValues(bytes);
    bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x40;
    bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join(
      "",
    );
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20, 32)}`;
  }
  fallbackUuidCounter += 1;
  const tail = fallbackUuidCounter.toString(16).padStart(12, "0").slice(-12);
  return `00000000-0000-4000-8000-${tail}`;
}

const DESKTOP_ERROR_LABELS: Readonly<Record<string, string>> = {
  host_runtime_unavailable: UNCONNECTED_HOST_RUNTIME_LABEL,
  native_input_unavailable: "无法打开系统输入窗口，请稍后重试",
  invalid_deep_link: "跳转链接格式无效，仅支持打开应用内指定页面",
  invalid_notification: "通知参数无效，无法发送测试通知",
  notificationDenied: "系统通知权限未开启",
  notifications_unavailable: "当前环境不支持桌面通知",
  unavailable: "该功能在当前环境下不可用",
  cancelled: "操作已取消",
  unknown_error: "操作未能完成，请稍后重试",
};

export function describeDesktopError(code: string): string {
  const normalized = code.trim();
  if (!normalized) {
    return "操作未能完成，请稍后重试";
  }
  if (normalized === UNCONNECTED_HOST_RUNTIME_LABEL) {
    return UNCONNECTED_HOST_RUNTIME_LABEL;
  }
  return DESKTOP_ERROR_LABELS[normalized] ?? describeErrorCode(normalized);
}

function extractErrorCode(err: unknown): string {
  if (typeof err === "string" && err.trim()) {
    return err.trim();
  }
  if (err instanceof Error && err.message.trim()) {
    return err.message.trim();
  }
  return "unknown_error";
}

function sameNavigationTarget(
  a: DeepLinkResultDTO | null,
  b: DeepLinkResultDTO | null,
): boolean {
  if (!a || !b) {
    return false;
  }
  return (
    a.workspace === b.workspace &&
    a.accountId === b.accountId &&
    a.sessionId === b.sessionId
  );
}

function nonNavigationDesktopFieldsChanged(
  prev: DesktopStateDTO,
  next: DesktopStateDTO,
): boolean {
  return (
    prev.trayAvailable !== next.trayAvailable ||
    prev.notificationsAvailable !== next.notificationsAvailable ||
    prev.notificationPermission !== next.notificationPermission ||
    prev.sharingEnabled !== next.sharingEnabled ||
    prev.privacyShield !== next.privacyShield ||
    prev.sharedProjection?.accountCount !==
      next.sharedProjection?.accountCount ||
    prev.sharedProjection?.label !== next.sharedProjection?.label ||
    prev.lastNotice?.category !== next.lastNotice?.category ||
    prev.lastNotice?.correlationUuid !== next.lastNotice?.correlationUuid ||
    prev.lastNotice?.status !== next.lastNotice?.status
  );
}

export interface DesktopStoreState {
  desktopHostAvailable: boolean;
  desktopHostBanner: string | null;
  desktopInitialized: boolean;
  desktopState: DesktopStateDTO;
  desktopWatermark: SnapshotWatermarkState;
  pendingNavigationEvent: PendingNavigationEvent | null;
  lastAppliedNavigation: DeepLinkResultDTO | null;

  isUpdatingSharing: boolean;
  noticeCategoryDraft: DesktopNotificationCategory;
  noticeCorrelationUuid: string;
  isSendingNotice: boolean;
  deepLinkDraft: string;
  isHandlingDeepLink: boolean;
  desktopActionError: string | null;
  deepLinkError: string | null;

  startDesktopSync: () => () => void;
  ingestDesktopState: (stateDto: DesktopStateDTO) => FrameDecisionReason;
  consumePendingNavigation: (nonce: number) => void;

  setSharingEnabled: (enabled: boolean) => Promise<boolean>;
  setPrivacyShield: (enabled: boolean) => Promise<boolean>;
  setNoticeCategoryDraft: (category: DesktopNotificationCategory) => void;
  regenerateNoticeUuid: () => string;
  sendTestNotification: (
    category?: DesktopNotificationCategory,
    correlationUuid?: string,
  ) => Promise<NotificationResultDTO | null>;
  setDeepLinkDraft: (rawURL: string) => void;
  submitDeepLink: (rawURL?: string) => Promise<DeepLinkResultDTO | null>;

  resetDesktopForTest: () => void;
}

let activeDesktopSyncSessionId = 0;
let activeDesktopSubscriberCount = 0;
let activeDesktopStopWatch: (() => void) | null = null;

let nextNavigationNonce = 0;

export const useDesktopStore = create<DesktopStoreState>((set, get) => ({
  desktopHostAvailable: false,
  desktopHostBanner: null,
  desktopInitialized: false,
  desktopState: { ...INITIAL_DESKTOP_STATE },
  desktopWatermark: createSnapshotWatermark(),
  pendingNavigationEvent: null,
  lastAppliedNavigation: null,

  isUpdatingSharing: false,
  noticeCategoryDraft: "quota",
  noticeCorrelationUuid: generateCorrelationUuid(),
  isSendingNotice: false,
  deepLinkDraft: "cpaquota://open?workspace=quotas",
  isHandlingDeepLink: false,
  desktopActionError: null,
  deepLinkError: null,

  ingestDesktopState: (stateDto) => {
    const state = get();
    const evaluation = evaluateReplaceableSnapshot(
      state.desktopWatermark,
      { epoch: "1", seq: stateDto.seq },
      "1",
    );
    if (!evaluation.accepted) {
      set({ desktopWatermark: evaluation.nextWatermark });
      return evaluation.reason;
    }

    const sanitized: DesktopStateDTO = stateDto.sharingEnabled
      ? stateDto
      : { ...stateDto, sharedProjection: null };

    const wasInitialized = state.desktopWatermark.initialized;
    const prev = state.desktopState;
    const nextNav = sanitized.pendingNavigation;

    const shouldEmitNavigation =
      nextNav !== null &&
      (!wasInitialized ||
        !sameNavigationTarget(prev.pendingNavigation, nextNav) ||
        !nonNavigationDesktopFieldsChanged(prev, sanitized));

    const updates: Partial<DesktopStoreState> = {
      desktopState: sanitized,
      desktopWatermark: evaluation.nextWatermark,
    };

    if (shouldEmitNavigation && nextNav) {
      const nonce = ++nextNavigationNonce;
      updates.pendingNavigationEvent = { nonce, target: nextNav };
      updates.lastAppliedNavigation = nextNav;
    }

    set(updates);
    if (
      useNavigationStore.getState().privacyShieldEnabled !==
      Boolean(sanitized.privacyShield)
    ) {
      useNavigationStore
        .getState()
        .setPrivacyShieldEnabled(Boolean(sanitized.privacyShield));
    }
    return evaluation.reason;
  },

  consumePendingNavigation: (nonce) => {
    set((state) => {
      if (state.pendingNavigationEvent?.nonce !== nonce) {
        return state;
      }
      return { pendingNavigationEvent: null };
    });
  },

  startDesktopSync: () => {
    const port = getDesktopBridgeClient();
    if (!port.isAvailable()) {
      set({
        desktopHostAvailable: false,
        desktopHostBanner: UNCONNECTED_HOST_RUNTIME_LABEL,
        desktopInitialized: true,
      });
      return () => {};
    }

    activeDesktopSubscriberCount += 1;
    let released = false;

    if (activeDesktopSubscriberCount === 1 || activeDesktopStopWatch === null) {
      const sessionId = ++activeDesktopSyncSessionId;
      const isCurrentSession = () => sessionId === activeDesktopSyncSessionId;

      set({
        desktopHostAvailable: true,
        desktopHostBanner: null,
      });

      // Read-only state & watch subscription; never re-executes commands on reconnect.
      const stopWatch = port.watch(
        (stateDto) => {
          if (!isCurrentSession()) return;
          get().ingestDesktopState(stateDto);
        },
        () => {
          if (!isCurrentSession()) return;
          void port
            .getState()
            .then((stateDto) => {
              if (!isCurrentSession()) return;
              get().ingestDesktopState(stateDto);
            })
            .catch(() => {});
        },
      );
      activeDesktopStopWatch = stopWatch;

      void port
        .getState()
        .then((stateDto) => {
          if (!isCurrentSession()) return;
          get().ingestDesktopState(stateDto);
          set({ desktopInitialized: true });
        })
        .catch(() => {
          if (isCurrentSession()) {
            set({ desktopInitialized: true });
          }
        });
    }

    return () => {
      if (released) return;
      released = true;
      activeDesktopSubscriberCount = Math.max(
        0,
        activeDesktopSubscriberCount - 1,
      );
      if (activeDesktopSubscriberCount === 0) {
        activeDesktopSyncSessionId++;
        const stop = activeDesktopStopWatch;
        activeDesktopStopWatch = null;
        stop?.();
      }
    };
  },

  setSharingEnabled: async (enabled) => {
    const port = getDesktopBridgeClient();
    if (!port.isAvailable()) {
      set({ desktopActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return false;
    }

    set({ isUpdatingSharing: true, desktopActionError: null });
    try {
      const nextState = await port.setSharingEnabled(enabled);
      get().ingestDesktopState(nextState);
      set({ isUpdatingSharing: false });
      return true;
    } catch (err) {
      set({
        isUpdatingSharing: false,
        desktopActionError: extractErrorCode(err),
      });
      return false;
    }
  },

  setPrivacyShield: async (enabled) => {
    const port = getDesktopBridgeClient();
    if (!port.isAvailable() || typeof port.setPrivacyShield !== "function") {
      return false;
    }
    try {
      const nextState = await port.setPrivacyShield(Boolean(enabled));
      get().ingestDesktopState(nextState);
      return true;
    } catch (err) {
      set({ desktopActionError: extractErrorCode(err) });
      return false;
    }
  },

  setNoticeCategoryDraft: (category) => {
    set({ noticeCategoryDraft: category, desktopActionError: null });
  },

  regenerateNoticeUuid: () => {
    const nextUuid = generateCorrelationUuid();
    set({ noticeCorrelationUuid: nextUuid, desktopActionError: null });
    return nextUuid;
  },

  sendTestNotification: async (category, correlationUuid) => {
    const port = getDesktopBridgeClient();
    const selectedCategory = category ?? get().noticeCategoryDraft;
    const targetUuid = (
      correlationUuid ?? get().noticeCorrelationUuid
    ).trim();

    if (selectedCategory !== "quota") {
      set({ desktopActionError: "invalid_notification" });
      return null;
    }
    if (!isValidLowercaseUuid(targetUuid)) {
      set({ desktopActionError: "invalid_notification" });
      return null;
    }
    if (!port.isAvailable()) {
      set({ desktopActionError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return null;
    }

    const watermarkBefore = get().desktopWatermark;
    set({ isSendingNotice: true, desktopActionError: null });
    try {
      const result = await port.sendTestNotification(
        selectedCategory,
        targetUuid,
      );
      const freshUuid = generateCorrelationUuid();
      set((s) => {
        if (s.desktopWatermark !== watermarkBefore) {
          return {
            isSendingNotice: false,
            noticeCorrelationUuid: freshUuid,
          };
        }
        const nextPermission =
          s.desktopState.notificationsAvailable &&
          result.status === "notificationDenied"
            ? "denied"
            : s.desktopState.notificationPermission;
        return {
          isSendingNotice: false,
          noticeCorrelationUuid: freshUuid,
          desktopState: {
            ...s.desktopState,
            notificationPermission: nextPermission,
            lastNotice: result,
          },
        };
      });
      return result;
    } catch (err) {
      set({
        isSendingNotice: false,
        desktopActionError: extractErrorCode(err),
      });
      return null;
    }
  },

  setDeepLinkDraft: (rawURL) => {
    set({ deepLinkDraft: rawURL, deepLinkError: null });
  },

  submitDeepLink: async (rawURL) => {
    const port = getDesktopBridgeClient();
    const targetUrl = (rawURL ?? get().deepLinkDraft).trim();
    if (!targetUrl) {
      set({ deepLinkError: "invalid_deep_link" });
      return null;
    }
    if (!port.isAvailable()) {
      set({ deepLinkError: UNCONNECTED_HOST_RUNTIME_LABEL });
      return null;
    }

    const nonceBefore = nextNavigationNonce;
    set({ isHandlingDeepLink: true, deepLinkError: null });
    try {
      const result = await port.handleDeepLink(targetUrl);
      if (nextNavigationNonce === nonceBefore) {
        const nonce = ++nextNavigationNonce;
        set((s) => ({
          isHandlingDeepLink: false,
          pendingNavigationEvent: { nonce, target: result },
          lastAppliedNavigation: result,
          desktopState: {
            ...s.desktopState,
            pendingNavigation: result,
          },
        }));
      } else {
        set({ isHandlingDeepLink: false });
      }
      return result;
    } catch (err) {
      set({
        isHandlingDeepLink: false,
        deepLinkError: extractErrorCode(err),
      });
      return null;
    }
  },

  resetDesktopForTest: () => {
    activeDesktopSyncSessionId++;
    activeDesktopSubscriberCount = 0;
    const stopDesktop = activeDesktopStopWatch;
    activeDesktopStopWatch = null;
    stopDesktop?.();

    set({
      desktopHostAvailable: false,
      desktopHostBanner: null,
      desktopInitialized: false,
      desktopState: { ...INITIAL_DESKTOP_STATE },
      desktopWatermark: createSnapshotWatermark(),
      pendingNavigationEvent: null,
      lastAppliedNavigation: null,
      isUpdatingSharing: false,
      noticeCategoryDraft: "quota",
      noticeCorrelationUuid: generateCorrelationUuid(),
      isSendingNotice: false,
      deepLinkDraft: "cpaquota://open?workspace=quotas",
      isHandlingDeepLink: false,
      desktopActionError: null,
      deepLinkError: null,
    });
  },
}));
