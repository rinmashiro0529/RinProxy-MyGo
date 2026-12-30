import { useState } from "react";
import {
  SegmentedControl,
  type SegmentedOption,
} from "@/components/ui/segmented-control";
import { cn } from "@/lib/utils";
import {
  NEXUS_CABINS,
  type NexusCabinId,
  type NexusCabinInput,
  normalizeNexusCabinId,
} from "./nexus-types";
import {
  NodesSystemCabin,
  type NodesSystemCabinProps,
} from "./nodes-system-cabin";
import {
  RoutingSubkeysCabin,
  type RoutingSubkeysCabinProps,
} from "./routing-subkeys-cabin";
import {
  SupplyPoolCabin,
  type SupplyPoolCabinProps,
} from "./supply-pool-cabin";
import { TrafficCabin, type TrafficCabinProps } from "./traffic-cabin";

const CABIN_OPTIONS: readonly SegmentedOption<NexusCabinId>[] = NEXUS_CABINS.map(
  (c) => ({
    value: c.id,
    label: c.shortTitle,
  }),
);

export interface NexusStageProps {
  /** Controlled active cabin driven by the single left rail (`app-shell.tsx` Wave 2). */
  readonly activeCabin?: NexusCabinInput;
  readonly defaultCabin?: NexusCabinInput;
  readonly onCabinChange?: (cabin: NexusCabinId) => void;
  /** Whether the Nexus lens is currently active/visible (used to pause background polling in keep-alive). */
  readonly isActive?: boolean;
  /** Hide the inline cabin switcher when the outer left rail already renders the 4 cabins. */
  readonly showInlineCabinBar?: boolean;
  /** Optional key to remount TrafficCabin when topology switches into fleet_compare mode. */
  readonly trafficViewKey?: string;
  readonly trafficProps?: TrafficCabinProps;
  readonly supplyProps?: SupplyPoolCabinProps;
  readonly routingProps?: RoutingSubkeysCabinProps;
  readonly nodesProps?: NodesSystemCabinProps;
  readonly className?: string;
}

/**
 * Single-level 4-page console stage (zero secondary sub-sidebars).
 */
export function NexusStage({
  activeCabin: controlledCabin,
  defaultCabin = "supply",
  onCabinChange,
  isActive = true,
  showInlineCabinBar = true,
  trafficViewKey,
  trafficProps,
  supplyProps,
  routingProps,
  nodesProps,
  className,
}: NexusStageProps) {
  const [internalCabin, setInternalCabin] = useState<NexusCabinId>(() =>
    normalizeNexusCabinId(defaultCabin),
  );
  const activeCabin: NexusCabinId =
    controlledCabin !== undefined
      ? normalizeNexusCabinId(controlledCabin)
      : internalCabin;

  const handleCabinChange = (next: NexusCabinId) => {
    if (controlledCabin === undefined) {
      setInternalCabin(next);
    }
    onCabinChange?.(next);
  };

  const workspaceAttr =
    activeCabin === "supply"
      ? "quotas"
      : activeCabin === "traffic"
        ? "usage"
        : activeCabin === "routing"
          ? "admin"
          : "nodes";

  return (
    <div
      data-testid="nexus-stage"
      data-active-cabin={activeCabin}
      data-workspace={workspaceAttr}
      className={cn(
        "h-full min-h-0 overflow-y-auto overflow-x-hidden bg-canvas [scrollbar-gutter:stable]",
        className,
      )}
    >
      <div className="mx-auto w-full max-w-6xl space-y-4 px-4 py-4 md:px-6 md:py-5">
        {showInlineCabinBar ? (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <SegmentedControl
              ariaLabel="控制台页面导航"
              layoutId="nexus-stage-cabin-pill"
              options={CABIN_OPTIONS}
              value={activeCabin}
              onValueChange={handleCabinChange}
            />
          </div>
        ) : null}

        {activeCabin === "traffic" ? (
          <TrafficCabin
            key={trafficViewKey}
            {...trafficProps}
            isActive={Boolean(isActive && (trafficProps?.isActive ?? true))}
          />
        ) : activeCabin === "supply" ? (
          <SupplyPoolCabin
            {...supplyProps}
            isActive={Boolean(isActive && (supplyProps?.isActive ?? true))}
          />
        ) : activeCabin === "routing" ? (
          <RoutingSubkeysCabin {...routingProps} />
        ) : (
          <NodesSystemCabin
            {...nodesProps}
            isActive={Boolean(isActive && (nodesProps?.isActive ?? true))}
          />
        )}
      </div>
    </div>
  );
}
