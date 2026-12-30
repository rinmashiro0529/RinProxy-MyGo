import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ProviderSpriteSheet } from "@/components/icons/provider-sprites";
import {
  formatProviderDisplayName,
  ProviderIcon,
  resolveProviderBrand,
} from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { CollapseGrid } from "@/components/ui/collapse-grid";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Disclosure } from "@/components/ui/disclosure";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { IconButton } from "@/components/ui/icon-button";
import { Input } from "@/components/ui/input";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { SegmentedControl } from "@/components/ui/segmented-control";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Toaster } from "@/components/ui/toast";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import * as motionTokens from "@/lib/motion-tokens";
import { SUPPORTED_PROVIDER_BRANDS } from "@/lib/provider-meta";
import {
  TOAST_ERROR_DURATION_MS,
  toast,
  useToastStore,
} from "@/stores/toast-store";

describe("UI primitives: Popover / DropdownMenu / IconButton", () => {
  it("closes Popover on Escape and restores focus to its trigger", async () => {
    const user = userEvent.setup();
    render(
      <Popover>
        <PopoverTrigger asChild>
          <Button>服务状态</Button>
        </PopoverTrigger>
        <PopoverContent aria-label="服务状态详情">
          <p>已连接</p>
          <Button>重新检测</Button>
        </PopoverContent>
      </Popover>,
    );

    const trigger = screen.getByRole("button", { name: "服务状态" });
    await user.click(trigger);
    const dialog = await screen.findByRole("dialog", { name: "服务状态详情" });
    expect(dialog).toBeInTheDocument();
    expect(dialog).toHaveClass("ui-pop-motion");

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "服务状态详情" })).toBeNull();
    expect(trigger).toHaveFocus();
  });

  it("moves DropdownMenu focus with arrow keys and activates items with Enter", async () => {
    const user = userEvent.setup();
    const onRename = vi.fn();
    const onDelete = vi.fn();
    render(
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button>更多操作</Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem onSelect={() => {}}>复制</DropdownMenuItem>
          <DropdownMenuItem onSelect={onRename}>重命名</DropdownMenuItem>
          <DropdownMenuItem destructive onSelect={onDelete}>
            删除
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    const trigger = screen.getByRole("button", { name: "更多操作" });
    trigger.focus();
    await user.keyboard("{Enter}");

    const items = await screen.findAllByRole("menuitem");
    expect(items.map((el) => el.textContent)).toEqual(["复制", "重命名", "删除"]);
    expect(items[0]).toHaveFocus();

    await user.keyboard("{ArrowDown}");
    expect(items[1]).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(items[2]).toHaveFocus();
    await user.keyboard("{ArrowUp}");
    expect(items[1]).toHaveFocus();

    await user.keyboard("{Enter}");
    expect(onRename).toHaveBeenCalledTimes(1);
    expect(onDelete).not.toHaveBeenCalled();
    expect(screen.queryByRole("menu")).toBeNull();
    expect(trigger).toHaveFocus();
  });

  it("requires a label on IconButton and exposes it as the accessible name", () => {
    render(<IconButton label="新建对话" icon={<span>+</span>} />);
    expect(screen.getByRole("button", { name: "新建对话" })).toHaveAttribute(
      "aria-label",
      "新建对话",
    );
  });
});

describe("Wave 1-B primitives: ProviderIcon / Input / Textarea / Skeleton / Button / SegmentedControl / Overlays", () => {
  it("resolves all 16 official provider icons locally, exports 16 sprite symbols, and formats vendor display names", () => {
    const cases = [
      { provider: "anthropic", expectedBrand: "anthropic", expectedName: "Anthropic" },
      { provider: "claude", expectedBrand: "anthropic", expectedName: "Claude" },
      { provider: "openai", expectedBrand: "openai", expectedName: "OpenAI" },
      { provider: "codex", expectedBrand: "openai", expectedName: "Codex" },
      { provider: "google", expectedBrand: "google", expectedName: "Google" },
      { provider: "gemini", expectedBrand: "google", expectedName: "Gemini" },
      { provider: "xai", expectedBrand: "xai", expectedName: "xAI" },
      { provider: "deepseek", expectedBrand: "deepseek", expectedName: "DeepSeek" },
      { provider: "qwen", expectedBrand: "qwen", expectedName: "Qwen" },
      { provider: "kimi", expectedBrand: "kimi", expectedName: "Kimi" },
      { provider: "glm", expectedBrand: "glm", expectedName: "GLM" },
      { provider: "meta-llama", expectedBrand: "meta", expectedName: "Meta" },
      { provider: "mistralai", expectedBrand: "mistral", expectedName: "Mistral" },
      { provider: "github-copilot", expectedBrand: "copilot", expectedName: "Copilot" },
      { provider: "devin", expectedBrand: "devin", expectedName: "Devin" },
      { provider: "openrouter", expectedBrand: "openrouter", expectedName: "OpenRouter" },
      { provider: "cloudflare", expectedBrand: "cloudflare", expectedName: "Cloudflare" },
      { provider: "vertex", expectedBrand: "vertex", expectedName: "Vertex AI" },
      { provider: "bedrock", expectedBrand: "bedrock", expectedName: "Bedrock" },
      { provider: "unknown", expectedBrand: "unknown", expectedName: "其他" },
    ] as const;

    expect(SUPPORTED_PROVIDER_BRANDS).toHaveLength(16);

    for (const item of cases) {
      expect(resolveProviderBrand(item.provider)).toBe(item.expectedBrand);
      expect(formatProviderDisplayName(item.provider)).toBe(item.expectedName);
    }

    // Falls back to modelId when provider is openai-compatibility or empty
    expect(resolveProviderBrand("openai-compatibility", "claude-sonnet-4")).toBe(
      "anthropic",
    );

    const { container } = render(
      <div>
        <ProviderSpriteSheet />
        <ProviderIcon provider="anthropic" data-testid="icon-anthropic" />
        <ProviderIcon provider="custom-unknown" data-testid="icon-fallback" />
      </div>,
    );
    expect(
      container.querySelectorAll('[data-testid="provider-sprite-sheet"] symbol'),
    ).toHaveLength(16);
    expect(screen.getByTestId("icon-anthropic")).toHaveAttribute(
      "data-provider",
      "anthropic",
    );
    expect(screen.getByTestId("icon-anthropic")).toHaveAttribute(
      "aria-hidden",
      "true",
    );
    expect(screen.getByTestId("icon-fallback")).toHaveAttribute(
      "data-provider",
      "unknown",
    );
    expect(screen.getByTestId("icon-fallback").textContent).toBe("C");
    expect(container.querySelectorAll("svg")).toHaveLength(3);
  });

  it("renders Input as a single native <input>, and provides matching Textarea & Skeleton primitives", () => {
    const { container } = render(
      <div>
        <Input aria-label="服务器地址" placeholder="https://cpa.example.com" />
        <Textarea aria-label="系统提示词" rows={3} />
        <Skeleton data-testid="loading-skeleton" className="h-4 w-32" />
      </div>,
    );

    expect(container.querySelectorAll("input")).toHaveLength(1);
    expect(container.querySelector('input[type="password"]')).toBeNull();
    expect(container.querySelector('input[type="file"]')).toBeNull();

    const input = screen.getByLabelText("服务器地址");
    expect(input).toHaveClass("h-8", "rounded-sm", "bg-elevated", "border-line");
    expect(screen.getByLabelText("系统提示词")).toHaveClass(
      "rounded-sm",
      "bg-elevated",
    );
    expect(screen.getByTestId("loading-skeleton")).toHaveClass("skeleton-shimmer");
    expect(screen.getByTestId("loading-skeleton")).toHaveAttribute(
      "aria-hidden",
      "true",
    );
  });

  it("applies terracotta accent-fill and opaque disabled styling on Button, and inline-flex icon alignment on SegmentedControl", () => {
    const onChange = vi.fn();
    render(
      <div>
        <Button variant="primary" disabled>
          主操作
        </Button>
        <SegmentedControl
          ariaLabel="视图切换"
          layoutId="test-seg"
          value="table"
          onValueChange={onChange}
          options={[
            {
              value: "table",
              label: (
                <>
                  <svg data-testid="seg-icon" />
                  <span>列表</span>
                </>
              ),
            },
            { value: "cards", label: "卡片" },
          ]}
        />
      </div>,
    );

    const btn = screen.getByRole("button", { name: "主操作" });
    expect(btn).toBeDisabled();
    expect(btn).toHaveClass(
      "bg-accent-fill",
      "text-accent-fill-ink",
      "disabled:bg-subtle",
      "disabled:text-ink-faint",
      "disabled:opacity-100",
    );

    const iconParent = screen.getByTestId("seg-icon").parentElement;
    expect(iconParent).toHaveClass("inline-flex", "items-center", "gap-1.5");

    // String option carries hidden bold pseudo-element placeholder via data-label to prevent width jitter
    const cardsLabel = screen.getByText("卡片").parentElement;
    expect(cardsLabel).toHaveAttribute("data-label", "卡片");
    expect(cardsLabel?.className).toContain("after:font-semibold");
  });

  it("enforces zero-overshoot motion tokens, CollapseGrid disclosure transitions, and neutral high-contrast Switch", () => {
    expect(motionTokens.EASE_SNAPPY).toEqual([0.19, 1, 0.22, 1]);
    expect(motionTokens.EASE_EXIT).toEqual([0.4, 0, 1, 1]);
    expect(motionTokens.DURATION_MS).toEqual({
      instant: 80,
      fast: 140,
      base: 180,
      layout: 220,
      exit: 100,
    });
    expect(motionTokens.SPRING_DRAG).toEqual({
      type: "spring",
      stiffness: 520,
      damping: 46,
      mass: 0.8,
    });
    expect("SPRING_PILL" in motionTokens).toBe(false);
    expect("SPRING_PANEL" in motionTokens).toBe(false);

    const { rerender } = render(
      <div>
        <Switch aria-label="中性开关" checked={true} data-testid="neutral-switch" />
        <CollapseGrid open={false} data-testid="grid-collapse">
          <p>折叠内容</p>
        </CollapseGrid>
        <Disclosure title="展开详情" data-testid="smooth-disclosure">
          <span>内部详情</span>
        </Disclosure>
      </div>,
    );

    const sw = screen.getByTestId("neutral-switch");
    expect(sw.className).toContain("data-[state=checked]:bg-ink");
    expect(sw.className).not.toContain("bg-accent");

    const grid = screen.getByTestId("grid-collapse");
    expect(grid).toHaveAttribute("data-open", "false");
    expect(grid).toHaveAttribute("aria-hidden", "true");

    const disclosureBtn = screen.getByRole("button", { name: "展开详情" });
    const disclosureGrid = screen
      .getByText("内部详情")
      .closest("[data-collapse-grid]");
    expect(disclosureGrid).toHaveAttribute("data-open", "false");
    fireEvent.click(disclosureBtn);
    expect(disclosureGrid).toHaveAttribute("data-open", "true");

    rerender(
      <CollapseGrid open={true} data-testid="grid-collapse">
        <p>折叠内容</p>
      </CollapseGrid>,
    );
    expect(screen.getByTestId("grid-collapse")).toHaveAttribute("data-open", "true");
    expect(screen.getByTestId("grid-collapse")).toHaveAttribute("aria-hidden", "false");
  });

  it("wires exit/enter motion classes onto Dialog, Sheet and shared TooltipProvider", async () => {
    const user = userEvent.setup();
    render(
      <TooltipProvider delayDuration={0} skipDelayDuration={250}>
        <Tooltip>
          <TooltipTrigger asChild>
            <Button>悬停提示按钮</Button>
          </TooltipTrigger>
          <TooltipContent data-testid="shared-tooltip">提示详情</TooltipContent>
        </Tooltip>
        <Dialog open={true} modal={false}>
          <DialogContent title="测试弹窗" data-testid="motion-dialog">
            内容
          </DialogContent>
        </Dialog>
        <Sheet open={true} modal={false}>
          <SheetContent title="测试抽屉" side="left" data-testid="motion-sheet">
            侧栏
          </SheetContent>
        </Sheet>
      </TooltipProvider>,
    );

    expect(screen.getByTestId("motion-dialog")).toHaveClass("ui-dialog-motion");
    expect(screen.getByTestId("motion-sheet")).toHaveClass("ui-sheet-motion");
    expect(screen.getByTestId("motion-sheet")).toHaveAttribute("data-side", "left");

    await user.hover(screen.getByRole("button", { name: "悬停提示按钮" }));
    const tip = await screen.findByTestId("shared-tooltip");
    expect(tip).toHaveClass("ui-pop-motion");
  });
});

describe("Toast store + Toaster", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useToastStore.getState().resetToastsForTest();
  });

  afterEach(() => {
    act(() => {
      useToastStore.getState().resetToastsForTest();
    });
    vi.useRealTimers();
  });

  it("auto-dismisses a default toast after 4 seconds", () => {
    render(<Toaster />);
    act(() => {
      toast.success("已复制");
    });
    expect(screen.getByText("已复制")).toBeInTheDocument();
    expect(screen.getByTestId("toast-success")).toHaveClass("ui-toast-motion");

    act(() => {
      vi.advanceTimersByTime(3990);
    });
    expect(screen.getByText("已复制")).toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(screen.queryByText("已复制")).toBeNull();
    expect(useToastStore.getState().toasts).toHaveLength(0);
  });

  it("keeps error toasts for 8 seconds", () => {
    render(<Toaster />);
    act(() => {
      toast.error("同步失败");
    });
    expect(useToastStore.getState().toasts[0]?.duration).toBe(TOAST_ERROR_DURATION_MS);

    act(() => {
      vi.advanceTimersByTime(4100);
    });
    expect(screen.getByText("同步失败")).toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(4000);
    });
    expect(screen.queryByText("同步失败")).toBeNull();
  });

  it("invokes the action callback and dismisses the toast", () => {
    const onUndo = vi.fn();
    render(<Toaster />);
    act(() => {
      toast.info("已删除会话", { action: { label: "撤销", onClick: onUndo } });
    });

    fireEvent.click(screen.getByRole("button", { name: "撤销" }));
    expect(onUndo).toHaveBeenCalledTimes(1);

    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(screen.queryByText("已删除会话")).toBeNull();
  });

  it("shows at most 3 toasts at once, dropping the oldest", () => {
    render(<Toaster />);
    act(() => {
      toast.info("第一条");
      toast.info("第二条");
      toast.info("第三条");
      toast.info("第四条");
    });
    expect(screen.queryByText("第一条")).toBeNull();
    expect(screen.getByText("第二条")).toBeInTheDocument();
    expect(screen.getByText("第三条")).toBeInTheDocument();
    expect(screen.getByText("第四条")).toBeInTheDocument();
  });
});
