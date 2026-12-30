import { create } from "zustand";
import {
  type HostBridgeMode,
  probeLocalCoreHealth,
} from "@/lib/bridge-client";
import type { HealthInfo } from "../bindings/system";

export interface SystemState {
  mode: HostBridgeMode;
  health: HealthInfo | null;
  detail: string;
  isProbing: boolean;
  refreshHealth: () => Promise<void>;
}

export const useSystemStore = create<SystemState>((set) => ({
  mode: "checking",
  health: null,
  detail: "正在检查后台服务…",
  isProbing: false,

  refreshHealth: async () => {
    set({ isProbing: true });
    const snapshot = await probeLocalCoreHealth();
    set({
      mode: snapshot.mode,
      health: snapshot.health,
      detail: snapshot.detail,
      isProbing: false,
    });
  },
}));
