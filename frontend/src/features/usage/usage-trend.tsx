import { useState } from "react";
import type { CAPWorkspaceSnapshot } from "@/bindings/system";
import {
  type UsageTrendMetric,
  UsageTrendChart,
} from "@/components/charts/usage-trend-chart";
import { SegmentedControl, type SegmentedOption } from "@/components/ui/segmented-control";
import type { CapAccessMode, CapRetryableResource } from "@/lib/bridge-client";
import { useNavigationStore } from "@/stores/navigation-store";
import { UsageRegionState } from "./usage-region-state";
import { UsageSection } from "./usage-shared";

const METRIC_OPTIONS: readonly SegmentedOption<UsageTrendMetric>[] = [
  { value: "tokens", label: "Token" },
  { value: "requests", label: "请求数" },
];

export function UsageTrend({
  capSnapshot,
  effectiveRange,
  accessMode,
  onRetry,
  onCancel,
}: {
  capSnapshot: CAPWorkspaceSnapshot;
  effectiveRange: string;
  accessMode: CapAccessMode;
  onRetry: (resource: CapRetryableResource) => void;
  onCancel: (epoch: string, operationId: string) => void;
}) {
  const theme = useNavigationStore((s) => s.theme);
  const [metric, setMetric] = useState<UsageTrendMetric>("tokens");
  return (
    <UsageSection
      title="趋势"
      data-testid="cap-trends-section"
      actions={
        <SegmentedControl
          ariaLabel="趋势指标"
          layoutId="cap-trend-metric-pill"
          options={METRIC_OPTIONS}
          value={metric}
          onValueChange={setMetric}
        />
      }
    >
      <UsageRegionState
        resource="trends"
        region={capSnapshot.trends}
        epoch={capSnapshot.epoch}
        effectiveRange={effectiveRange}
        currentAccessMode={accessMode}
        onRetry={onRetry}
        onCancel={onCancel}
      />
      <UsageTrendChart
        trendsSnapshot={capSnapshot.trends.snapshot}
        theme={theme}
        metric={metric}
      />
    </UsageSection>
  );
}
