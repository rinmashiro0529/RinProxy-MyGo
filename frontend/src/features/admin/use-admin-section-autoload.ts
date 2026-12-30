import { useCallback, useEffect } from "react";
import { useAdminStore } from "@/stores/admin-store";
import type { AdminSection } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

export interface AdminSectionAutoloadResult {
  readonly isConnected: boolean;
  readonly isRefreshing: boolean;
  readonly mutating: boolean;
  readonly hostAvailable: boolean;
  readonly initialized: boolean;
  readonly refresh: () => void;
}

/**
 * Shared lazy hydration hook for CPA Admin sections embedded in Nexus cabins
 * or standalone `AdminWorkspace`. Hydrates at most once per connection epoch
 * per section to avoid repeated or infinite fetch loops.
 */
export function useAdminSectionAutoload(
  section: AdminSection,
  enabled = true,
): AdminSectionAutoloadResult {
  const connectionState = useWorkspaceStore((s) => s.connectionSnapshot.state);
  const connectionEpoch = useWorkspaceStore((s) => s.connectionSnapshot.epoch);

  const adminHostAvailable = useAdminStore((s) => s.adminHostAvailable);
  const adminInitialized = useAdminStore((s) => s.adminInitialized);
  const snapshot = useAdminStore((s) => s.snapshot);
  const isRefreshing = useAdminStore((s) => s.isRefreshing);
  const mutating = useAdminStore((s) => s.mutating);
  const logsLoadedOnce = useAdminStore((s) => s.logsState.loadedOnce);

  const refreshOverview = useAdminStore((s) => s.refreshOverview);
  const refreshSection = useAdminStore((s) => s.refreshSection);
  const loadLogs = useAdminStore((s) => s.loadLogs);
  const hasAutoLoadedSection = useAdminStore((s) => s.hasAutoLoadedSection);
  const markAutoLoadedSection = useAdminStore((s) => s.markAutoLoadedSection);

  useEffect(() => {
    if (
      !enabled ||
      connectionState !== "connected" ||
      !adminHostAvailable ||
      !adminInitialized ||
      isRefreshing
    ) {
      return;
    }

    const epochKey = snapshot.epoch || connectionEpoch || "0";
    if (hasAutoLoadedSection(epochKey, section)) {
      return;
    }

    if (section === "overview" && !snapshot.lastLoadedAt) {
      markAutoLoadedSection(epochKey, "overview");
      void refreshOverview();
      return;
    }
    if (
      section === "accounts" &&
      snapshot.authFiles.length === 0 &&
      !snapshot.lastLoadedAt
    ) {
      markAutoLoadedSection(epochKey, "accounts");
      void refreshSection("accounts");
      return;
    }
    if (
      section === "providers" &&
      Object.keys(snapshot.providers).length === 0
    ) {
      markAutoLoadedSection(epochKey, "providers");
      void refreshSection("providers");
      return;
    }
    if (section === "config" && snapshot.config === null) {
      markAutoLoadedSection(epochKey, "config");
      void refreshSection("config");
      return;
    }
    if (
      section === "plugins" &&
      snapshot.plugins.length === 0 &&
      snapshot.pluginStore.length === 0
    ) {
      markAutoLoadedSection(epochKey, "plugins");
      void refreshSection("plugins");
      return;
    }
    if (section === "logs") {
      markAutoLoadedSection(epochKey, "logs");
      if (snapshot.errorLogs.length === 0) {
        void refreshSection("logs");
      }
      if (!logsLoadedOnce) {
        void loadLogs({ reset: true });
      }
    }
  }, [
    adminHostAvailable,
    adminInitialized,
    connectionEpoch,
    connectionState,
    enabled,
    hasAutoLoadedSection,
    isRefreshing,
    loadLogs,
    logsLoadedOnce,
    markAutoLoadedSection,
    refreshOverview,
    refreshSection,
    section,
    snapshot.authFiles.length,
    snapshot.config,
    snapshot.epoch,
    snapshot.errorLogs.length,
    snapshot.lastLoadedAt,
    snapshot.pluginStore.length,
    snapshot.plugins.length,
    snapshot.providers,
  ]);

  const refresh = useCallback(() => {
    if (section === "overview") {
      void refreshOverview();
      return;
    }
    void refreshSection(section);
    if (section === "logs") {
      void loadLogs();
    }
  }, [loadLogs, refreshOverview, refreshSection, section]);

  return {
    isConnected: connectionState === "connected",
    isRefreshing,
    mutating,
    hostAvailable: adminHostAvailable,
    initialized: adminInitialized,
    refresh,
  };
}
