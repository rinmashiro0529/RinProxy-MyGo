import {
  act,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { App } from "@/app";
import type { AccountDetailDTO } from "@/bindings/system";
import { ProgressMeter } from "@/components/ui/progress-meter";
import { ChatComposer } from "@/features/chat/chat-workspace";
import { useInspectorStore } from "@/features/inspector";
import { resetWorkspaceBridgeClient } from "@/lib/bridge-client";
import {
  formatFreshnessBadge,
  localizeWindowTitle,
  presentErrorNotice,
  windowDtoToReading,
} from "@/lib/formatters";
import { previewNormalizedServerUrl } from "@/lib/server-preview";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

function createAccountFixture(
  overrides: Partial<AccountDetailDTO> &
    Pick<AccountDetailDTO, "accountId" | "displayName">,
): AccountDetailDTO {
  return {
    provider: "codex",
    reader: "codex",
    disabled: false,
    unavailable: false,
    plan: "Pro",
    source: "live",
    fetchedAt: "2026-11-28T20:00:00Z",
    observedAt: "2026-11-28T20:00:00Z",
    isStale: false,
    fiveHour: {
      id: "primary",
      title: "5-hour limit",
      durationSeconds: "18000",
      usedFraction: 0.35,
      remainingFraction: 0.65,
      resetAt: "2026-11-29T01:00:00Z",
      allowed: true,
      limitReached: false,
    },
    sevenDay: {
      id: "secondary",
      title: "7-day limit",
      durationSeconds: "604800",
      usedFraction: 0.2,
      remainingFraction: 0.8,
      resetAt: "2026-12-05T00:00:00Z",
      allowed: true,
      limitReached: false,
    },
    windows: [],
    metrics: [],
    credits: null,
    lastError: null,
    ...overrides,
  };
}

describe("Visual Design System, Liquid Glass Controls & Master-Detail Sheets", () => {
  const originalMatchMedia = window.matchMedia;

  beforeEach(() => {
    window.matchMedia = originalMatchMedia;
    resetWorkspaceBridgeClient();
    useInspectorStore.getState().resetInspectorForTest();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
    useInspectorStore.getState().resetInspectorForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  it("synchronizes 3-state theme (light / dark / system) and reacts to dynamic matchMedia changes", () => {
    let systemPrefersDark = true;
    const changeListeners = new Set<(ev: MediaQueryListEvent) => void>();

    window.matchMedia = ((query: string): MediaQueryList => ({
      matches: query.includes("prefers-color-scheme: dark")
        ? systemPrefersDark
        : false,
      media: query,
      onchange: null,
      addListener: (cb) => {
        if (cb) {
          changeListeners.add(cb as (ev: MediaQueryListEvent) => void);
        }
      },
      removeListener: (cb) => {
        if (cb) {
          changeListeners.delete(cb as (ev: MediaQueryListEvent) => void);
        }
      },
      addEventListener: (_type: string, cb: EventListenerOrEventListenerObject) => {
        if (typeof cb === "function") {
          changeListeners.add(cb as (ev: MediaQueryListEvent) => void);
        }
      },
      removeEventListener: (
        _type: string,
        cb: EventListenerOrEventListenerObject,
      ) => {
        if (typeof cb === "function") {
          changeListeners.delete(cb as (ev: MediaQueryListEvent) => void);
        }
      },
      dispatchEvent: () => true,
    })) as typeof window.matchMedia;

    // 1. Explicit Light Parchment
    act(() => {
      useNavigationStore.getState().setThemeMode("light");
    });
    expect(useNavigationStore.getState().themeMode).toBe("light");
    expect(useNavigationStore.getState().theme).toBe("light");
    expect(document.documentElement.classList.contains("dark")).toBe(false);

    // 2. Explicit Dark Obsidian
    act(() => {
      useNavigationStore.getState().setThemeMode("dark");
    });
    expect(useNavigationStore.getState().themeMode).toBe("dark");
    expect(useNavigationStore.getState().theme).toBe("dark");
    expect(document.documentElement.classList.contains("dark")).toBe(true);

    // 3. System mode follows OS media query dynamically
    act(() => {
      useNavigationStore.getState().setThemeMode("system");
    });
    expect(useNavigationStore.getState().theme).toBe("dark");
    expect(document.documentElement.classList.contains("dark")).toBe(true);

    // Simulate OS flipping from dark -> light
    act(() => {
      systemPrefersDark = false;
      for (const listener of changeListeners) {
        listener({ matches: false, media: "(prefers-color-scheme: dark)" } as MediaQueryListEvent);
      }
    });
    expect(useNavigationStore.getState().themeMode).toBe("system");
    expect(useNavigationStore.getState().theme).toBe("light");
    expect(document.documentElement.classList.contains("dark")).toBe(false);

    // Simulate OS flipping from light -> dark
    act(() => {
      systemPrefersDark = true;
      for (const listener of changeListeners) {
        listener({ matches: true, media: "(prefers-color-scheme: dark)" } as MediaQueryListEvent);
      }
    });
    expect(useNavigationStore.getState().theme).toBe("dark");
    expect(document.documentElement.classList.contains("dark")).toBe(true);
  });

  it("switches remaining % <-> used % accurately across finite, 125% over-quota, and null unknown (zero fill bars)", () => {
    expect(localizeWindowTitle("5-hour limit")).toBe("5 小时额度");
    expect(localizeWindowTitle("5h 主窗口")).toBe("5h 主窗口");

    const freshness = formatFreshnessBadge({
      source: "live",
      isStale: false,
      observedAt: "2026-11-28T20:00:00Z",
      now: new Date("2026-11-28T20:03:00Z"),
    });
    expect(freshness.label).toBe("最近查询 · 3 分钟前");

    const errPres = presentErrorNotice("managementUnauthorized", {
      hasPreservedSnapshot: true,
    });
    expect(errPres?.isManagementBlocking).toBe(true);
    expect(errPres?.recoveryAdvice).toContain("保留的是上次成功获取的快照");

    // 1. Known normal ratio (35% used / 65% remaining)
    const normalWin = {
      id: "primary",
      title: "5-hour limit",
      durationSeconds: "18000",
      usedFraction: 0.35,
      remainingFraction: 0.65,
      resetAt: "2026-11-29T01:00:00Z",
      allowed: true,
      limitReached: false,
    };

    const { container, rerender } = render(
      <ProgressMeter
        label={localizeWindowTitle(normalWin.title)}
        reading={windowDtoToReading(normalWin)}
        displayMode="remaining"
      />,
    );

    expect(screen.getByText("65% 剩余")).toBeInTheDocument();
    // Redundant 3rd-line visible breakdown is removed when no status/sublabel exists; exact breakdown stays in sr-only + Tooltip
    expect(container.querySelector("[data-progress-footer]")).toBeNull();
    expect(screen.getByText("已用 35% · 余 65%")).toHaveClass("sr-only");
    expect(screen.getByRole("progressbar")).toHaveAttribute(
      "aria-valuenow",
      "65",
    );
    expect(
      container.querySelector("[data-progress-fill]"),
    ).toHaveClass("bg-[var(--meter-normal)]");

    rerender(
      <ProgressMeter
        label={localizeWindowTitle(normalWin.title)}
        reading={windowDtoToReading(normalWin)}
        displayMode="used"
      />,
    );
    expect(screen.getByText("35% 已用")).toBeInTheDocument();
    expect(container.querySelector("[data-progress-footer]")).toBeNull();
    expect(screen.getByRole("progressbar")).toHaveAttribute(
      "aria-valuenow",
      "35",
    );

    // 1b. Low remaining (15% remaining) uses amber warn bar token
    rerender(
      <ProgressMeter
        label="5 小时额度"
        reading={{ kind: "finite", value: 0.85 }}
        displayMode="remaining"
      />,
    );
    expect(screen.getByText("15% 剩余")).toBeInTheDocument();
    expect(screen.getByText("剩余额度偏低")).toBeInTheDocument();
    expect(
      container.querySelector("[data-progress-fill]"),
    ).toHaveClass("bg-[var(--status-warn-bar)]");

    // 2. Over-quota 125% window: full-width (100%) diagonal striped danger bar in BOTH remaining & used modes
    rerender(
      <ProgressMeter
        label="5 小时额度"
        reading={{ kind: "finite", value: 1.25 }}
        displayMode="remaining"
      />,
    );
    // Design system v2: over-limit headline collapses to "已超限" (never "125% 已用" / "0% 剩余")
    expect(screen.getByText("已超限")).toBeInTheDocument();
    expect(screen.queryByText("0% 剩余")).toBeNull();
    expect(screen.getByText("已用 125% · 余 0%")).toHaveClass("sr-only");
    expect(screen.getByRole("progressbar")).toHaveAttribute(
      "aria-valuenow",
      "0",
    );
    expect(screen.getByRole("progressbar")).toHaveAttribute(
      "aria-valuetext",
      "已超限",
    );
    const remainingExceededFill = container.querySelector(
      "[data-progress-fill]",
    ) as HTMLElement;
    expect(remainingExceededFill?.style.width).toBe("100%");
    expect(remainingExceededFill).toHaveClass("meter-exceeded-stripes");

    rerender(
      <ProgressMeter
        label="5 小时额度"
        reading={{ kind: "finite", value: 1.25 }}
        displayMode="used"
      />,
    );
    expect(screen.getByText("已超限")).toBeInTheDocument();
    expect(screen.queryByText("125% 已用")).toBeNull();
    expect(screen.getByRole("progressbar")).toHaveAttribute(
      "aria-valuenow",
      "100",
    );
    const usedExceededFill = container.querySelector(
      "[data-progress-fill]",
    ) as HTMLElement;
    expect(usedExceededFill?.style.width).toBe("100%");
    expect(usedExceededFill).toHaveClass("meter-exceeded-stripes");

    // 3. Unknown null window -> strictly ZERO progressbar / fill bar nodes!
    rerender(
      <ProgressMeter
        label="未知窗口"
        reading={windowDtoToReading(null)}
        displayMode="remaining"
      />,
    );
    expect(screen.getByText("剩余比例未知")).toBeInTheDocument();
    expect(screen.getByText("—")).toBeInTheDocument();
    expect(container.querySelector("[data-progress-unknown]")).not.toBeNull();
    expect(screen.queryByRole("progressbar")).toBeNull();
    expect(container.querySelectorAll("[data-progress-fill]")).toHaveLength(0);

    rerender(
      <ProgressMeter
        label="未知窗口"
        reading={windowDtoToReading(null)}
        displayMode="used"
      />,
    );
    expect(screen.getByText("已用比例未知")).toBeInTheDocument();
    expect(screen.queryByRole("progressbar")).toBeNull();
    expect(container.querySelectorAll("[data-progress-fill]")).toHaveLength(0);
  });

  it("filters accounts across all 5 categories + search query and resets empty filter state", async () => {
    act(() => {
      useWorkspaceStore.getState().ingestConnectionSnapshot({
        state: "connected",
        epoch: "10",
        credentialRevision: "1",
        seq: "1",
        serverAddress: "https://cpa.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      });
      useWorkspaceStore.getState().ingestQuotaSnapshot({
        epoch: "10",
        seq: "1",
        loaded: true,
        accounts: [
          createAccountFixture({
            accountId: "acc-codex-active",
            displayName: "Codex 主力号",
            provider: "codex",
          }),
          createAccountFixture({
            accountId: "acc-plugin-active",
            displayName: "Claude 插件号",
            provider: "anthropic",
            reader: "plugin",
          }),
          createAccountFixture({
            accountId: "acc-codex-disabled",
            displayName: "Codex 停用备用号",
            provider: "codex",
            disabled: true,
          }),
          createAccountFixture({
            accountId: "acc-xai-error",
            displayName: "xAI 限流号",
            provider: "xai",
            lastError: {
              code: "rateLimited",
              scope: "upstream",
              status: 429,
              retryAt: "2026-11-28T20:10:00Z",
            },
          }),
        ],
        operation: {
          operationId: "op-10",
          phase: "completed",
          busy: false,
          planned: 4,
          processed: 3,
          succeeded: 2,
          failed: 1,
          skipped: 1,
        },
        capabilityWarning: null,
        lastError: null,
      });
    });

    render(<App />);
    // Chat is the default home in the 4-entry IA; open Quotas explicitly.
    act(() => {
      useNavigationStore.getState().setWorkspace("quotas");
    });

    const list = () => screen.getByTestId("quota-accounts-list");
    const rowIds = () =>
      Array.from(list().children).map((el) =>
        el.getAttribute("data-testid")?.replace("quota-account-row-", ""),
      );
    // Filter lives in a DropdownMenu (radio items for all 5 categories)
    const pickCategory = async (label: string) => {
      fireEvent.keyDown(screen.getByTestId("quota-filter-btn"), { key: "Enter" });
      const items = await screen.findAllByRole("menuitemradio");
      expect(items).toHaveLength(5);
      fireEvent.click(screen.getByRole("menuitemradio", { name: label }));
      expect(screen.queryByRole("menuitemradio")).toBeNull();
    };

    // All (4), sorted: error → normal → disabled, ties by name (D2)
    expect(rowIds()).toEqual([
      "acc-xai-error",
      "acc-plugin-active",
      "acc-codex-active",
      "acc-codex-disabled",
    ]);

    // Active (2: Codex 主力号 + Claude 插件号)
    await pickCategory("启用中");
    expect(list().children).toHaveLength(2);
    expect(screen.getByTestId("quota-filter-btn")).toHaveTextContent("启用中");

    // Codex (2: Codex 主力号 + Codex 停用备用号)
    await pickCategory("Codex");
    expect(list().children).toHaveLength(2);

    // Plugin & Other (2: Claude 插件号 + xAI 限流号)
    await pickCategory("插件与其他");
    expect(list().children).toHaveLength(2);

    // Attention / Disabled / Error (2: Codex 停用备用号 + xAI 限流号)
    await pickCategory("异常或停用");
    expect(list().children).toHaveLength(2);

    // Search with non-matching keyword -> shows empty filtered state + one-click reset
    const searchInput = screen.getByTestId("quota-search-input");
    fireEvent.change(searchInput, { target: { value: "不存在的关键词xyz" } });
    expect(screen.getByTestId("quota-empty-filtered")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("quota-reset-filters-btn"));
    expect(searchInput).toHaveValue("");
    expect(list().children).toHaveLength(4);

    // Search narrows by name; cards view honours the same filters
    fireEvent.change(searchInput, { target: { value: "codex" } });
    expect(list().children).toHaveLength(2);
    fireEvent.click(
      within(screen.getByRole("group", { name: "额度视图" })).getByRole("button", {
        name: "卡片",
      }),
    );
    expect(useNavigationStore.getState().quotaView).toBe("cards");
    expect(screen.getByTestId("quota-accounts-grid").children).toHaveLength(2);
    expect(screen.queryByTestId("quota-table-view")).toBeNull();
  });

  it("opens ConnectionSheet modal from unconnected state, previews normalized URLs, switches Master-Detail Inspector Sheet, and supports Chat / skills", () => {
    expect(
      previewNormalizedServerUrl("https://cpa.example.com/v0/management/"),
    ).toEqual({
      kind: "valid",
      normalizedUrl: "https://cpa.example.com",
      strippedManagementSuffix: true,
    });
    expect(previewNormalizedServerUrl("http://insecure.example.com").kind).toBe(
      "invalid",
    );

    render(<App />);
    // Chat is the default home in the 4-entry IA; open Quotas explicitly.
    act(() => {
      useNavigationStore.getState().setWorkspace("quotas");
    });

    // 1. ConnectionSheet is strictly unmounted while closed
    expect(screen.queryByTestId("connection-modal-sheet")).toBeNull();

    // Open ConnectionSheet from unconnected guide CTA
    fireEvent.click(screen.getByTestId("open-connection-sheet-btn"));
    const modal = screen.getByTestId("connection-modal-sheet");
    expect(modal).toBeInTheDocument();
    expect(document.querySelector('input[type="password"]')).toBeNull();

    const urlInput = within(modal).getByLabelText("CPA 服务器 HTTPS 地址");
    fireEvent.change(urlInput, {
      target: { value: "https://cpa.example.com/management.html" },
    });
    expect(
      within(modal).getByTestId("server-normalized-preview"),
    ).toHaveTextContent("https://cpa.example.com");

    // Close modal -> unmounts cleanly
    fireEvent.click(within(modal).getByRole("button", { name: "关闭对话框" }));
    expect(screen.queryByTestId("connection-modal-sheet")).toBeNull();

    // 2. Seed two connected accounts and verify Master–Detail right-side Inspector Sheet
    act(() => {
      useWorkspaceStore.getState().ingestConnectionSnapshot({
        state: "connected",
        epoch: "20",
        credentialRevision: "1",
        seq: "1",
        serverAddress: "https://cpa.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
        lastError: "",
        tainted: false,
      });
      useWorkspaceStore.getState().ingestQuotaSnapshot({
        epoch: "20",
        seq: "1",
        loaded: true,
        accounts: [
          createAccountFixture({
            accountId: "acc-1",
            displayName: "研发账号 Alpha",
          }),
          createAccountFixture({
            accountId: "acc-2",
            displayName: "研发账号 Beta",
          }),
        ],
        operation: {
          operationId: "op-20",
          phase: "completed",
          busy: false,
          planned: 2,
          processed: 2,
          succeeded: 2,
          failed: 0,
          skipped: 0,
        },
        capabilityWarning: null,
        lastError: null,
      });
    });

    // Open Inspector panel for Account 1 while keeping left list mounted
    fireEvent.click(screen.getByTestId("detail-account-acc-1"));
    expect(screen.getByTestId("quota-account-detail-panel")).toBeInTheDocument();
    expect(screen.getByTestId("quota-accounts-list")).toBeInTheDocument();

    // Directly click Account 2 in left list -> seamlessly switches Inspector panel to Account 2
    fireEvent.click(screen.getByTestId("detail-account-acc-2"));
    expect(useNavigationStore.getState().quotaDetailAccountId).toBe("acc-2");

    // Single click on inspector close button closes detail panel back to overview
    fireEvent.click(screen.getByTestId("omni-inspector-close-btn"));
    expect(screen.queryByTestId("quota-account-detail-panel")).toBeNull();

    // 3. Verify Chat `/` skill suggestion capsules
    const { unmount } = render(<ChatComposer onSend={() => {}} />);
    const textareas = screen.getAllByLabelText("对话消息输入框");
    const composerInput = textareas[textareas.length - 1]!;
    fireEvent.change(composerInput, { target: { value: "/tr" } });
    const suggestionStrip = screen.getByTestId("chat-skill-suggestions");
    expect(suggestionStrip).toHaveTextContent("/translate");
    fireEvent.click(within(suggestionStrip).getByRole("option"));
    expect(composerInput).toHaveValue("/translate ");
    unmount();
  });
});
