import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AccountDetailDTO, QuotaWorkspaceSnapshot, WindowDTO } from "@/bindings/system";
import { QuotaCapsule } from "@/features/chat/quota-capsule";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { inferModelProvider } from "@/lib/model-provider";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness } from "./helpers/shell-harness";

function makeWindow(id: string, usedFraction: number | null): WindowDTO {
  return {
    id,
    title: id === "primary" ? "5-hour limit" : "7-day limit",
    durationSeconds: id === "primary" ? "18000" : "604800",
    usedFraction,
    remainingFraction: usedFraction === null ? null : Math.max(0, 1 - usedFraction),
    resetAt: "2099-11-29T14:00:00Z",
    allowed: usedFraction === null ? null : usedFraction < 1,
    limitReached: usedFraction === null ? null : usedFraction >= 1,
  };
}

function makeAccount(
  accountId: string,
  displayName: string,
  provider: string,
  used5h: number | null,
  overrides: Partial<AccountDetailDTO> = {},
): AccountDetailDTO {
  const fiveHour = makeWindow("primary", used5h);
  return {
    accountId,
    displayName,
    provider,
    reader: "codex",
    disabled: false,
    unavailable: false,
    plan: "Pro",
    source: "live",
    fetchedAt: "2026-11-29T09:00:00Z",
    observedAt: "2026-11-29T09:00:00Z",
    isStale: false,
    fiveHour,
    sevenDay: null,
    windows: [fiveHour],
    metrics: [],
    credits: null,
    lastError: null,
    ...overrides,
  };
}

function seedQuota(accounts: AccountDetailDTO[]) {
  const snapshot: QuotaWorkspaceSnapshot = {
    epoch: "5",
    seq: "2",
    loaded: true,
    accounts,
    operation: {
      operationId: "",
      phase: "completed",
      busy: false,
      planned: accounts.length,
      processed: accounts.length,
      succeeded: accounts.length,
      failed: 0,
      skipped: 0,
    },
    capabilityWarning: null,
    lastError: null,
  };
  useWorkspaceStore.setState({ quotaSnapshot: snapshot });
}

function setModel(modelId: string) {
  useChatStore.setState((s) => ({
    inferenceState: { ...s.inferenceState, modelId },
  }));
}

describe("QuotaCapsule (P3-9 / QUOTA-09)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
  });

  it("infers codex / claude / gemini channels and returns null for unknown models", () => {
    expect(inferModelProvider("gpt-5-codex")).toBe("codex");
    expect(inferModelProvider("o3-mini")).toBe("codex");
    expect(inferModelProvider("o1")).toBe("codex");
    expect(inferModelProvider("o4-mini")).toBe("codex");
    expect(inferModelProvider("codex-mini-latest")).toBe("codex");
    expect(inferModelProvider("claude-sonnet-4-20250514")).toBe("claude");
    expect(inferModelProvider("anthropic/claude-opus-4")).toBe("claude");
    expect(inferModelProvider("gemini-2.5-pro")).toBe("gemini");
    expect(inferModelProvider("deepseek-r1")).toBeNull();
    expect(inferModelProvider("")).toBeNull();
  });

  it("shows minimum remaining percent for codex / claude / gemini models, opens Popover, jumps to Quotas, and makes zero backend quota calls", () => {
    const harness = createShellHarness();
    const getSnapshotSpy = vi.fn(harness.client.quota.getSnapshot);
    const refreshAccountSpy = vi.fn(harness.client.quota.refreshAccount);
    setWorkspaceBridgeClient({
      ...harness.client,
      quota: {
        ...harness.client.quota,
        getSnapshot: getSnapshotSpy,
        refreshAccount: refreshAccountSpy,
      },
    });

    act(() => {
      seedQuota([
        makeAccount("acc-codex-1", "Codex 主力", "codex", 0.4),
        makeAccount("acc-codex-2", "Codex 备用", "openai", 0.76),
        makeAccount("acc-claude-1", "Claude 团队", "anthropic", 0.55),
        makeAccount("acc-gemini-1", "Gemini 账号", "google", 0.85, { isStale: true }),
      ]);
      setModel("gpt-5-codex");
    });

    render(<QuotaCapsule />);

    const capsule = screen.getByTestId("chat-quota-capsule");
    expect(capsule).toHaveAttribute("data-provider", "codex");
    expect(capsule).toHaveTextContent("剩余 24%");
    expect(screen.queryByTestId("chat-quota-capsule-stale")).toBeNull();

    // Open Popover -> lists channel accounts and jumps to quotas workspace.
    fireEvent.click(capsule);
    const popover = screen.getByTestId("chat-quota-capsule-popover");
    expect(popover).toHaveTextContent("Codex 主力");
    expect(popover).toHaveTextContent("Codex 备用");
    expect(popover).not.toHaveTextContent("Claude 团队");

    fireEvent.click(screen.getByTestId("chat-quota-capsule-goto-btn"));
    expect(useNavigationStore.getState().activeWorkspace).toBe("quotas");
    expect(useNavigationStore.getState().quotaPresetSearch).toBe("codex");

    // Clicking an individual account row jumps directly to its QuotaDetailSheet (LNK-09).
    act(() => {
      useNavigationStore.getState().setWorkspace("chat");
      useNavigationStore.getState().clearQuotaPresetSearch();
    });
    fireEvent.click(screen.getByTestId("chat-quota-capsule"));
    fireEvent.click(screen.getByTestId("chat-quota-capsule-account-acc-codex-2"));
    expect(useNavigationStore.getState().activeWorkspace).toBe("quotas");
    expect(useNavigationStore.getState().quotaDetailAccountId).toBe("acc-codex-2");

    // Switch to claude model.
    act(() => {
      setModel("claude-sonnet-4");
    });
    expect(screen.getByTestId("chat-quota-capsule")).toHaveAttribute("data-provider", "claude");
    expect(screen.getByTestId("chat-quota-capsule")).toHaveTextContent("剩余 45%");

    // Switch to gemini model (stale account -> shows 数据较旧).
    act(() => {
      setModel("gemini-2.5-pro");
    });
    expect(screen.getByTestId("chat-quota-capsule")).toHaveAttribute("data-provider", "gemini");
    expect(screen.getByTestId("chat-quota-capsule")).toHaveTextContent("剩余 15%");
    expect(screen.getByTestId("chat-quota-capsule-stale")).toHaveTextContent("数据较旧");

    // Strictly zero quota bridge requests triggered by QuotaCapsule!
    expect(harness.spies.refreshAll).not.toHaveBeenCalled();
    expect(refreshAccountSpy).not.toHaveBeenCalled();
    expect(getSnapshotSpy).not.toHaveBeenCalled();
  });

  it("renders nothing for unknown models or when matching accounts have no known quota readings", () => {
    act(() => {
      seedQuota([
        makeAccount("acc-claude-unknown", "Claude 无读数", "anthropic", null),
        makeAccount("acc-codex-disabled", "停用 Codex", "codex", 0.5, { disabled: true }),
      ]);
      setModel("deepseek-r1");
    });

    const { container } = render(<QuotaCapsule />);
    expect(container.firstChild).toBeNull();

    // Known provider (claude), but only unknown readings -> still hidden.
    act(() => {
      setModel("claude-sonnet-4");
    });
    expect(container.firstChild).toBeNull();

    // Known provider (codex), but only disabled account -> still hidden.
    act(() => {
      setModel("gpt-5-codex");
    });
    expect(container.firstChild).toBeNull();
  });
});
