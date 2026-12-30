import { create } from "zustand";
import type { UIPreferences } from "@/bindings/system";
import { getPreferencesBridgeClient } from "@/lib/bridge-client";

/**
 * Cosmetic UI preferences persisted by Core (`PreferencesService`, ADR-011).
 *
 * - Mirrors Go `app.DefaultUIPreferences()` / `Normalize()` allowlists exactly.
 * - Outside the host runtime everything stays in memory: never browser Web Storage.
 * - Only these 9 renderer choices exist; secrets and server addresses never enter.
 */

export type ThemeModePreference = "system" | "light" | "dark";
export type QuotaDisplayModePreference = "remaining" | "used";
export type QuotaViewPreference = "cards" | "table";
export type MessageStylePreference = "bubbles" | "flow";
export type MessageFontSizePreference = 14 | 15 | 16;

export interface NormalizedUIPreferences {
  themeMode: ThemeModePreference;
  quotaDisplayMode: QuotaDisplayModePreference;
  quotaView: QuotaViewPreference;
  chatSidebarOpen: boolean;
  messageStyle: MessageStylePreference;
  readingSerif: boolean;
  messageFontSize: MessageFontSizePreference;
  usageSamplingEnabled: boolean;
  showDiagnosticFields: boolean;
}

export type PreferenceKey = keyof NormalizedUIPreferences;

export const DEFAULT_UI_PREFERENCES: Readonly<NormalizedUIPreferences> = {
  themeMode: "system",
  quotaDisplayMode: "remaining",
  quotaView: "table",
  chatSidebarOpen: true,
  messageStyle: "bubbles",
  readingSerif: false,
  messageFontSize: 15,
  usageSamplingEnabled: true,
  showDiagnosticFields: false,
};

const PREFERENCE_KEYS = Object.keys(DEFAULT_UI_PREFERENCES) as PreferenceKey[];

function oneOf<T extends string | number>(
  value: unknown,
  allowed: readonly T[],
  fallback: T,
): T {
  return allowed.includes(value as T) ? (value as T) : fallback;
}

function bool(value: unknown, fallback: boolean): boolean {
  return typeof value === "boolean" ? value : fallback;
}

/** Each value outside its allowlist (or of the wrong type) falls back to that field's default. */
export function normalizeUIPreferences(
  raw: Partial<Record<PreferenceKey, unknown>> | null | undefined,
): NormalizedUIPreferences {
  const d = DEFAULT_UI_PREFERENCES;
  const r = raw ?? {};
  return {
    themeMode: oneOf(r.themeMode, ["system", "light", "dark"], d.themeMode),
    quotaDisplayMode: oneOf(
      r.quotaDisplayMode,
      ["remaining", "used"],
      d.quotaDisplayMode,
    ),
    quotaView: oneOf(r.quotaView, ["cards", "table"], d.quotaView),
    chatSidebarOpen: bool(r.chatSidebarOpen, d.chatSidebarOpen),
    messageStyle: oneOf(r.messageStyle, ["bubbles", "flow"], d.messageStyle),
    readingSerif: bool(r.readingSerif, d.readingSerif),
    messageFontSize: oneOf(r.messageFontSize, [14, 15, 16], d.messageFontSize),
    usageSamplingEnabled: bool(r.usageSamplingEnabled, d.usageSamplingEnabled),
    showDiagnosticFields: bool(r.showDiagnosticFields, d.showDiagnosticFields),
  };
}

function pickPreferences(source: NormalizedUIPreferences): UIPreferences {
  const out = {} as Record<PreferenceKey, unknown>;
  for (const key of PREFERENCE_KEYS) {
    out[key] = source[key];
  }
  return out as unknown as UIPreferences;
}

/** `pending` until hydrate settles; `host` persists via Core; `memory` never leaves the renderer. */
export type PreferencesPersistence = "pending" | "host" | "memory";

export interface PreferencesState extends NormalizedUIPreferences {
  persistence: PreferencesPersistence;
  hydrated: boolean;
  lastError: string | null;
  hydrate: () => Promise<NormalizedUIPreferences | null>;
  update: (patch: Partial<NormalizedUIPreferences>) => void;
  resetPreferencesForTest: () => void;
}

let touchedBeforeHydrate = new Set<PreferenceKey>();
let hydrateSession = 0;
let saveChain: Promise<void> = Promise.resolve();

export const usePreferencesStore = create<PreferencesState>((set, get) => {
  const snapshot = (): NormalizedUIPreferences =>
    normalizeUIPreferences(get() as Partial<Record<PreferenceKey, unknown>>);

  const persist = () => {
    const port = getPreferencesBridgeClient();
    if (get().persistence !== "host" || !port.isAvailable()) {
      return;
    }
    const payload = pickPreferences(snapshot());
    // Serialize writes so an older payload can never land after a newer one.
    saveChain = saveChain.then(async () => {
      try {
        await port.save(payload);
        set({ lastError: null });
      } catch {
        set({ lastError: "preferencesUnavailable" });
      }
    });
  };

  return {
    ...DEFAULT_UI_PREFERENCES,
    persistence: "pending",
    hydrated: false,
    lastError: null,

    hydrate: async () => {
      const port = getPreferencesBridgeClient();
      const session = ++hydrateSession;
      if (!port.isAvailable()) {
        set({ persistence: "memory", hydrated: true });
        return null;
      }
      let loaded: NormalizedUIPreferences;
      try {
        loaded = normalizeUIPreferences(
          (await port.get()) as unknown as Partial<Record<PreferenceKey, unknown>>,
        );
      } catch {
        if (session === hydrateSession) {
          set({
            persistence: "memory",
            hydrated: true,
            lastError: "preferencesUnavailable",
          });
        }
        return null;
      }
      if (session !== hydrateSession) {
        return null;
      }
      // Choices made while the read was in flight win over the stored file.
      const local = snapshot();
      const merged = { ...loaded };
      for (const key of touchedBeforeHydrate) {
        (merged as Record<PreferenceKey, unknown>)[key] = local[key];
      }
      const hadLocalChanges = touchedBeforeHydrate.size > 0;
      touchedBeforeHydrate = new Set();
      set({ ...merged, persistence: "host", hydrated: true, lastError: null });
      if (hadLocalChanges) {
        persist();
      }
      return merged;
    },

    update: (patch) => {
      const next = normalizeUIPreferences({ ...snapshot(), ...patch });
      const changed = PREFERENCE_KEYS.filter((key) => next[key] !== get()[key]);
      if (changed.length === 0) {
        return;
      }
      if (!get().hydrated) {
        for (const key of changed) touchedBeforeHydrate.add(key);
      }
      set(next);
      persist();
    },

    resetPreferencesForTest: () => {
      hydrateSession += 1;
      touchedBeforeHydrate = new Set();
      saveChain = Promise.resolve();
      set({
        ...DEFAULT_UI_PREFERENCES,
        persistence: "pending",
        hydrated: false,
        lastError: null,
      });
    },
  };
});

/** Resolves once all queued `PreferencesService.save` calls have settled (tests / shutdown). */
export function flushPreferenceSaves(): Promise<void> {
  return saveChain;
}
