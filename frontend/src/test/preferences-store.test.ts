import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { UIPreferences } from "@/bindings/system";
import {
  type PreferencesBridgePort,
  resetPreferencesBridgeClient,
  resetWorkspaceBridgeClient,
  setPreferencesBridgeClient,
} from "@/lib/bridge-client";
import { useNavigationStore } from "@/stores/navigation-store";
import {
  DEFAULT_UI_PREFERENCES,
  flushPreferenceSaves,
  normalizeUIPreferences,
  usePreferencesStore,
} from "@/stores/preferences-store";

const ALLOWLISTED_KEYS = [
  "chatSidebarOpen",
  "messageFontSize",
  "messageStyle",
  "quotaDisplayMode",
  "quotaView",
  "readingSerif",
  "showDiagnosticFields",
  "themeMode",
  "usageSamplingEnabled",
];

function createPort(options: {
  available: boolean;
  stored?: Partial<Record<keyof UIPreferences, unknown>>;
}) {
  let resolveGet: ((value: UIPreferences) => void) | null = null;
  const port = {
    isAvailable: vi.fn(() => options.available),
    get: vi.fn(
      () =>
        new Promise<UIPreferences>((resolve) => {
          resolveGet = resolve;
        }),
    ),
    save: vi.fn(async (_prefs: UIPreferences) => {}),
  } satisfies PreferencesBridgePort;
  return {
    port,
    resolveGet: () =>
      resolveGet?.({
        ...DEFAULT_UI_PREFERENCES,
        ...options.stored,
      } as unknown as UIPreferences),
  };
}

describe("preferences store (F5): Core-backed cosmetic prefs with in-memory degrade", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetPreferencesBridgeClient();
    vi.restoreAllMocks();
  });

  it("mirrors Go defaults and allowlists, rejecting wrong types and unknown keys", () => {
    expect(normalizeUIPreferences(null)).toEqual({
      themeMode: "system",
      quotaDisplayMode: "remaining",
      quotaView: "table",
      chatSidebarOpen: true,
      messageStyle: "bubbles",
      readingSerif: false,
      messageFontSize: 15,
      usageSamplingEnabled: true,
      showDiagnosticFields: false,
    });

    const normalized = normalizeUIPreferences({
      themeMode: "neon",
      quotaDisplayMode: "used",
      quotaView: "grid",
      chatSidebarOpen: "yes",
      messageStyle: "flow",
      readingSerif: true,
      messageFontSize: 18,
      usageSamplingEnabled: 0,
      showDiagnosticFields: true,
      serverAddress: "https://cpa.example.internal",
      managementKey: "sk-secret",
    } as Record<string, unknown>);
    expect(normalized).toEqual({
      themeMode: "system",
      quotaDisplayMode: "used",
      quotaView: "table",
      chatSidebarOpen: true,
      messageStyle: "flow",
      readingSerif: true,
      messageFontSize: 15,
      usageSamplingEnabled: true,
      showDiagnosticFields: true,
    });
    expect(Object.keys(normalized).sort()).toEqual(ALLOWLISTED_KEYS);
    expect(normalizeUIPreferences({ messageFontSize: 14 }).messageFontSize).toBe(14);
    expect(normalizeUIPreferences({ messageFontSize: 16 }).messageFontSize).toBe(16);
  });

  it("degrades to memory outside the host: no Core calls and never Web Storage", async () => {
    const setItem = vi.spyOn(Storage.prototype, "setItem");
    const { port } = createPort({ available: false });
    setPreferencesBridgeClient(port);

    await expect(usePreferencesStore.getState().hydrate()).resolves.toBeNull();
    expect(usePreferencesStore.getState().persistence).toBe("memory");
    expect(port.get).not.toHaveBeenCalled();

    useNavigationStore.getState().setQuotaView("cards");
    useNavigationStore.getState().toggleTheme();
    expect(usePreferencesStore.getState().quotaView).toBe("cards");
    expect(usePreferencesStore.getState().themeMode).toBe("light");
    await flushPreferenceSaves();
    expect(port.save).not.toHaveBeenCalled();
    expect(setItem).not.toHaveBeenCalled();
  });

  it("hydrates from PreferencesService.get, normalizes, applies to navigation and persists every change", async () => {
    const { port, resolveGet } = createPort({
      available: true,
      stored: { themeMode: "dark", quotaView: "cards", chatSidebarOpen: false, messageFontSize: 99 },
    });
    setPreferencesBridgeClient(port);

    const pending = usePreferencesStore.getState().hydrate();
    resolveGet();
    const prefs = await pending;
    expect(prefs).toMatchObject({
      themeMode: "dark",
      quotaView: "cards",
      chatSidebarOpen: false,
      messageFontSize: 15,
    });
    expect(usePreferencesStore.getState().persistence).toBe("host");

    useNavigationStore.getState().applyPreferences(prefs!);
    const nav = useNavigationStore.getState();
    expect(nav.themeMode).toBe("dark");
    expect(nav.theme).toBe("dark");
    expect(nav.quotaView).toBe("cards");
    expect(nav.chatSidebarOpen).toBe(false);
    // Applying hydrated values never writes them back.
    expect(port.save).not.toHaveBeenCalled();

    useNavigationStore.getState().toggleChatSidebar();
    useNavigationStore.getState().setQuotaDisplayMode("used");
    await flushPreferenceSaves();
    expect(port.save).toHaveBeenCalledTimes(2);
    const lastPayload = port.save.mock.calls.at(-1)![0];
    expect(lastPayload).toEqual({
      ...DEFAULT_UI_PREFERENCES,
      themeMode: "dark",
      quotaView: "cards",
      chatSidebarOpen: true,
      quotaDisplayMode: "used",
    });
    expect(Object.keys(lastPayload).sort()).toEqual(ALLOWLISTED_KEYS);
  });

  it("keeps choices made before hydrate completes and only saves after the stored file was read", async () => {
    const { port, resolveGet } = createPort({
      available: true,
      stored: { themeMode: "dark", readingSerif: true },
    });
    setPreferencesBridgeClient(port);

    const pending = usePreferencesStore.getState().hydrate();
    usePreferencesStore.getState().update({ quotaView: "cards" });
    await flushPreferenceSaves();
    expect(port.save).not.toHaveBeenCalled();

    resolveGet();
    const prefs = await pending;
    expect(prefs).toMatchObject({ themeMode: "dark", readingSerif: true, quotaView: "cards" });
    await flushPreferenceSaves();
    expect(port.save).toHaveBeenCalledTimes(1);
    expect(port.save.mock.calls[0]![0]).toMatchObject({
      themeMode: "dark",
      readingSerif: true,
      quotaView: "cards",
    });
  });

  it("surfaces save failures without losing the in-memory value", async () => {
    const { port, resolveGet } = createPort({ available: true });
    port.save.mockRejectedValueOnce(new Error("preferencesUnavailable"));
    setPreferencesBridgeClient(port);

    const pending = usePreferencesStore.getState().hydrate();
    resolveGet();
    await pending;

    usePreferencesStore.getState().update({ showDiagnosticFields: true });
    await flushPreferenceSaves();
    expect(usePreferencesStore.getState().lastError).toBe("preferencesUnavailable");
    expect(usePreferencesStore.getState().showDiagnosticFields).toBe(true);
  });

  it("falls back to memory when PreferencesService.get rejects", async () => {
    const port: PreferencesBridgePort = {
      isAvailable: () => true,
      get: vi.fn(async () => {
        throw new Error("preferencesUnavailable");
      }),
      save: vi.fn(async () => {}),
    };
    setPreferencesBridgeClient(port);

    await expect(usePreferencesStore.getState().hydrate()).resolves.toBeNull();
    expect(usePreferencesStore.getState().persistence).toBe("memory");
    usePreferencesStore.getState().update({ readingSerif: true });
    await flushPreferenceSaves();
    expect(port.save).not.toHaveBeenCalled();
  });
});
