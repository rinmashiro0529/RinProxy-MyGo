import { ChevronDown } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { SegmentedControl, type SegmentedOption } from "@/components/ui/segmented-control";
import { CAP_RANGE_OPTIONS } from "@/lib/formatters";
import { cn } from "@/lib/utils";

/** Every value comes from `CAP_RANGE_OPTIONS`; `86400` and `days:1` stay separate choices (INV-014). */
export const USAGE_PRIMARY_RANGES = ["hours:1", "hours:6", "86400", "604800", "months:1"] as const;
export const USAGE_MORE_RANGES = ["1800", "days:1", "months:3", "months:6", "months:12"] as const;

const LABEL_OVERRIDES: Readonly<Record<string, string>> = {
  "days:1": "1 天（整日）",
};

export function usageRangeLabel(value: string): string {
  return (
    LABEL_OVERRIDES[value] ??
    CAP_RANGE_OPTIONS.find((opt) => opt.value === value)?.shortLabel ??
    value
  );
}

const PRIMARY_OPTIONS: readonly SegmentedOption<string>[] = USAGE_PRIMARY_RANGES.map(
  (value) => ({ value, label: usageRangeLabel(value) }),
);

export function UsageRangeControl({
  value,
  onValueChange,
}: {
  value: string;
  onValueChange: (range: string) => void;
}) {
  const moreSelected = (USAGE_MORE_RANGES as readonly string[]).includes(value);
  return (
    <div data-testid="cap-range-control" className="flex items-center gap-1">
      <SegmentedControl
        ariaLabel="时间范围"
        layoutId="cap-range-pill"
        options={PRIMARY_OPTIONS}
        value={value}
        onValueChange={onValueChange}
      />
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            size="sm"
            data-testid="cap-range-more-btn"
            aria-label={moreSelected ? `更多时间范围（当前：${usageRangeLabel(value)}）` : "更多时间范围"}
            className={cn(moreSelected && "bg-subtle font-semibold text-ink")}
          >
            {moreSelected ? usageRangeLabel(value) : "更多"}
            <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuRadioGroup value={value} onValueChange={onValueChange}>
            {USAGE_MORE_RANGES.map((range) => (
              <DropdownMenuRadioItem
                key={range}
                value={range}
                data-range-value={range}
                data-testid={`cap-range-option-${range}`}
              >
                {usageRangeLabel(range)}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}
