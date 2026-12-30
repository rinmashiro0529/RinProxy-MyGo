import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import { MotionConfig } from "motion/react";
import {
  type ComponentType,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type {
  FleetNodeDTO,
  GatewayStatusDTO,
  WebSearchConfigDTO,
  WebSearchProviderDTO,
} from "@/bindings/system";
import { Toaster } from "@/components/ui/toast";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { CommandPalette } from "@/features/command/command-palette";
import { ShortcutsHelp } from "@/features/command/shortcuts-help";
import { ConnectionSheet } from "@/features/connection/connection-sheet";
import {
  type FleetTopologyNodeView,
  NexusStage,
  type NexusStageProps,
} from "@/features/nexus";
import { OnboardingGate } from "@/features/onboarding/onboarding-flow";
import { SettingsPage } from "@/features/settings/settings-page";
import { AppShell } from "@/layouts/app-shell";
import {
  getWebSearchBridgeClient,
  subscribeWebSearchConfig,
} from "@/lib/bridge-client";
import { useFleetStore } from "@/stores/fleet-store";
import {
  normalizeNexusCabin,
  useNavigationStore,
} from "@/stores/navigation-store";

const EmbeddedSettingsPage = SettingsPage as ComponentType<{
  readonly embedded?: boolean;
}>;

const ActiveNexusStage = NexusStage as ComponentType<
  NexusStageProps & { readonly isActive?: boolean }
>;

function resolveNodeRuntimeHealth(
  node: FleetNodeDTO,
  gatewayStatus: GatewayStatusDTO | null | undefined,
  fleetInitialized: boolean,
): FleetTopologyNodeView["runtimeHealth"] {
  if (!node.enabled) {
    return "degraded";
  }
  const isLocal = node.kind === "local" || node.nodeId === "local";
  if (isLocal) {
    if (!fleetInitialized || !gatewayStatus) {
      return "degraded";
    }
    if (gatewayStatus.ledgerCorrupt) {
      return "fatal";
    }
    if (!gatewayStatus.ready || gatewayStatus.draining) {
      return "degraded";
    }
    if (gatewayStatus.inFlight > 0) {
      return "streaming";
    }
    return "healthy";
  }
  return fleetInitialized ? "healthy" : "degraded";
}

function SettingsModal() {
  const open = useNavigationStore((s) => s.settingsModalOpen);
  const setOpen = useNavigationStore((s) => s.setSettingsModalOpen);
  const requestCloseSettingsModal = useNavigationStore(
    (s) => s.requestCloseSettingsModal,
  );
  const contentRef = useRef<HTMLDivElement | null>(null);

  return (
    <DialogPrimitive.Root
      open={open}
      onOpenChange={(nextOpen) => {
        if (nextOpen) {
          setOpen(true);
        } else {
          requestCloseSettingsModal();
        }
      }}
    >
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ui-overlay-motion fixed inset-0 z-40 bg-scrim" />
        <DialogPrimitive.Content
          ref={contentRef}
          data-testid="settings-modal-dialog"
          data-workspace="settings"
          onOpenAutoFocus={(event) => {
            const activeNav = contentRef.current?.querySelector<HTMLElement>(
              '[data-testid^="settings-nav-"][aria-current="page"]',
            );
            if (activeNav) {
              event.preventDefault();
              activeNav.focus();
            }
          }}
          className="ui-dialog-motion fixed left-1/2 top-1/2 z-50 flex h-[min(86dvh,48rem)] w-[min(94vw,64rem)] -translate-x-1/2 -translate-y-1/2 flex-col overflow-hidden rounded-xl border border-line bg-surface text-ink shadow-modal focus:outline-none"
        >
          <div className="flex h-11 shrink-0 items-center justify-between gap-3 border-b border-line bg-surface px-4">
            <DialogPrimitive.Title className="text-ui font-semibold text-ink">
              设置与偏好
            </DialogPrimitive.Title>
            <DialogPrimitive.Description className="sr-only">
              管理服务连接、对话与模型、联网搜索、外观、记忆与技能、桌面与通知及高级诊断。
            </DialogPrimitive.Description>
            <button
              type="button"
              aria-label="关闭设置"
              data-testid="settings-modal-close-btn"
              onClick={() => {
                requestCloseSettingsModal();
              }}
              className="rounded-sm p-1.5 text-ink-muted transition-colors duration-[var(--dur-fast)] hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
            >
              <X className="h-4 w-4" aria-hidden="true" />
            </button>
          </div>
          <div className="min-h-0 flex-1 overflow-hidden">
            {open ? <EmbeddedSettingsPage embedded /> : null}
          </div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

export function App() {
  const activeLens = useNavigationStore((s) => s.activeLens);
  const nexusCabin = useNavigationStore((s) => s.nexusCabin);
  const setNexusCabin = useNavigationStore((s) => s.setNexusCabin);
  const topologyMode = useNavigationStore((s) => s.topologyMode);
  const visitedWorkspaces = useNavigationStore((s) => s.visitedWorkspaces);
  const settingsModalOpen = useNavigationStore((s) => s.settingsModalOpen);

  const fleetInitialized = useFleetStore((s) => s.initialized);
  const gatewayStatus = useFleetStore((s) => s.gatewayStatus);
  const routingRules = useFleetStore((s) => s.routingRules);
  const virtualKeys = useFleetStore((s) => s.virtualKeys);
  const fleetNodes = useFleetStore((s) => s.nodes);

  const [webSearchConfig, setWebSearchConfig] =
    useState<WebSearchConfigDTO | null>(null);
  const [webSearchProviders, setWebSearchProviders] = useState<
    readonly WebSearchProviderDTO[]
  >([]);
  const hasFetchedWebSearchRef = useRef(false);
  const prevSettingsModalOpenRef = useRef(settingsModalOpen);

  useEffect(() => {
    return subscribeWebSearchConfig((cfg) => {
      setWebSearchConfig(cfg);
    });
  }, []);

  useEffect(() => {
    const wasOpen = prevSettingsModalOpenRef.current;
    prevSettingsModalOpenRef.current = settingsModalOpen;
    const isInitial = !hasFetchedWebSearchRef.current;
    const justClosed = wasOpen && !settingsModalOpen;
    if (!isInitial && !justClosed) {
      return;
    }
    hasFetchedWebSearchRef.current = true;
    let cancelled = false;
    const port = getWebSearchBridgeClient();
    void Promise.allSettled([port.getConfig(), port.listProviders()]).then(
      ([cfgRes, provRes]) => {
        if (cancelled) {
          return;
        }
        if (cfgRes.status === "fulfilled" && cfgRes.value) {
          setWebSearchConfig(cfgRes.value);
        }
        if (provRes.status === "fulfilled" && Array.isArray(provRes.value)) {
          setWebSearchProviders(provRes.value);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [settingsModalOpen]);

  const isStudio = activeLens === "studio";
  const nexusVisited =
    !isStudio ||
    visitedWorkspaces.some(
      (id) => id === "quotas" || id === "usage" || id === "admin",
    );

  const fleetTopologyNodes = useMemo<readonly FleetTopologyNodeView[]>(
    () =>
      fleetNodes.map((node) => {
        const isLocal = node.kind === "local" || node.nodeId === "local";
        return {
          node,
          runtimeHealth: resolveNodeRuntimeHealth(
            node,
            gatewayStatus,
            fleetInitialized,
          ),
          ...(isLocal && gatewayStatus?.ready
            ? { inFlightCount: gatewayStatus.inFlight }
            : {}),
        };
      }),
    [fleetNodes, gatewayStatus, fleetInitialized],
  );

  return (
    <MotionConfig reducedMotion="user">
      <TooltipProvider delayDuration={400} skipDelayDuration={250}>
        <AppShell>
          {/* Strict Keep-Alive Studio Layer: never unmounts across Studio <-> Nexus switches */}
          <div
            data-workspace="chat"
            data-lens-panel="studio"
            data-active={isStudio ? "true" : "false"}
            aria-hidden={!isStudio}
            inert={!isStudio}
            className={isStudio ? "h-full min-h-0" : "stage-layer-inactive"}
          >
            <ChatWorkspace />
          </div>

          {/* Lazy-Mounted & Kept-Alive Nexus 4-Cabin Stage */}
          {nexusVisited ? (
            <div
              data-lens-panel="nexus"
              data-active={!isStudio ? "true" : "false"}
              aria-hidden={isStudio}
              inert={isStudio}
              className={!isStudio ? "h-full min-h-0" : "stage-layer-inactive"}
            >
              <ActiveNexusStage
                isActive={!isStudio}
                activeCabin={nexusCabin}
                showInlineCabinBar={false}
                onCabinChange={(cabin) =>
                  setNexusCabin(normalizeNexusCabin(cabin))
                }
                trafficViewKey={
                  topologyMode === "fleet_compare" ? "fleet" : "single"
                }
                trafficProps={{
                  gatewayStatus,
                  defaultSubView:
                    topologyMode === "fleet_compare"
                      ? "fleet-compare"
                      : "overview",
                }}
                routingProps={{
                  rules: routingRules,
                  virtualKeys,
                }}
                nodesProps={{
                  gatewayStatus,
                  nodes: fleetTopologyNodes,
                  webSearchConfig,
                  webSearchProviders,
                }}
              />
            </div>
          ) : null}
        </AppShell>
        <SettingsModal />
        <OnboardingGate />
        <ConnectionSheet />
        <CommandPalette />
        <ShortcutsHelp />
        <Toaster />
      </TooltipProvider>
    </MotionConfig>
  );
}
