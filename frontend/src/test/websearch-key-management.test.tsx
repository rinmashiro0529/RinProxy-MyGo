import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  SaveWebSearchConfigRequest,
  SecretInputResult,
  WebSearchConfigDTO,
  WebSearchProviderDTO,
  WebSearchTestResultDTO,
} from "@/bindings/system";
import {
  WEB_SEARCH_TEST_REASON_LABELS,
  WebSection,
} from "@/features/settings/web-section";
import {
  hostWebSearchAdapter,
  resetWebSearchBridgeClient,
  resetWorkspaceBridgeClient,
  setWebSearchBridgeClient,
  setWorkspaceBridgeClient,
  type WebSearchBridgePort,
} from "@/lib/bridge-client";
import { findForbiddenUserTerms } from "@/lib/copy";
import { useChatStore } from "@/stores/chat-store";
import { useToastStore } from "@/stores/toast-store";
import { createShellHarness } from "./helpers/shell-harness";

function makeProvider(
  overrides: Partial<WebSearchProviderDTO> & Pick<WebSearchProviderDTO, "id" | "displayName">,
): WebSearchProviderDTO {
  return {
    capabilities: ["search"],
    needsKey: true,
    supportsRecency: false,
    legacyV1: true,
    status: "notConfigured",
    hint: "",
    cooldownUntil: 0,
    ...overrides,
  };
}

function createFiveProvidersFixture(): WebSearchProviderDTO[] {
  return [
    makeProvider({
      id: "tavily",
      displayName: "Tavily",
      status: "configured",
      hint: "••••9f2a",
    }),
    makeProvider({
      id: "brave",
      displayName: "Brave Search",
      status: "configured",
      hint: "••••",
    }),
    makeProvider({
      id: "exa",
      displayName: "Exa",
      capabilities: ["search", "fetch"],
      supportsRecency: true,
      status: "notConfigured",
    }),
    makeProvider({
      id: "serper",
      displayName: "Serper",
      status: "vaultUnavailable",
    }),
    makeProvider({
      id: "serpAPI",
      displayName: "SerpApi",
      status: "cooldown",
      hint: "••••8810",
      cooldownUntil: new Date("2026-12-01T14:35:00+08:00").getTime(),
    }),
  ];
}

function createMockWebSearchBridge(
  initialProviders: WebSearchProviderDTO[] = createFiveProvidersFixture(),
) {
  let providers = initialProviders.map((p) => ({ ...p, capabilities: [...p.capabilities] }));
  let config: WebSearchConfigDTO = {
    revision: "1",
    mode: "quick",
    maxRounds: 6,
    searchChain: ["exa", "serper"],
    fetchChain: ["exa"],
    configured: true,
  };

  const spies = {
    getConfig: vi.fn(async (): Promise<WebSearchConfigDTO> => ({
      ...config,
      searchChain: [...config.searchChain],
      fetchChain: [...config.fetchChain],
    })),
    saveConfig: vi.fn(async (req: SaveWebSearchConfigRequest): Promise<WebSearchConfigDTO> => {
      config = {
        revision: (BigInt(req.expectedRevision || "0") + 1n).toString(),
        mode: req.mode,
        maxRounds: req.maxRounds,
        searchChain: [...req.searchChain],
        fetchChain: [...req.fetchChain],
        configured: true,
      };
      return {
        ...config,
        searchChain: [...config.searchChain],
        fetchChain: [...config.fetchChain],
      };
    }),
    listProviders: vi.fn(async (): Promise<WebSearchProviderDTO[]> =>
      providers.map((p) => ({ ...p, capabilities: [...p.capabilities] })),
    ),
    promptKey: vi.fn(
      async (_providerId: string): Promise<SecretInputResult> => ({
        cancelled: false,
        handleId: "hdl-sec-1",
        hint: "••••",
      }),
    ),
    saveKey: vi.fn(
      async (providerId: string, _handleId: string): Promise<WebSearchProviderDTO> => {
        const idx = providers.findIndex((p) => p.id === providerId);
        const current =
          idx >= 0
            ? providers[idx]!
            : makeProvider({ id: providerId, displayName: providerId });
        const updated: WebSearchProviderDTO = {
          ...current,
          status: "configured",
          hint: "••••4321",
          cooldownUntil: 0,
        };
        if (idx >= 0) {
          providers = providers.map((p, i) => (i === idx ? updated : p));
        }
        return { ...updated, capabilities: [...updated.capabilities] };
      },
    ),
    clearKey: vi.fn(async (providerId: string): Promise<WebSearchProviderDTO> => {
      const idx = providers.findIndex((p) => p.id === providerId);
      const current =
        idx >= 0
          ? providers[idx]!
          : makeProvider({ id: providerId, displayName: providerId });
      const updated: WebSearchProviderDTO = {
        ...current,
        status: "notConfigured",
        hint: "",
        cooldownUntil: 0,
      };
      if (idx >= 0) {
        providers = providers.map((p, i) => (i === idx ? updated : p));
      }
      return { ...updated, capabilities: [...updated.capabilities] };
    }),
    testProvider: vi.fn(
      async (providerId: string): Promise<WebSearchTestResultDTO> => ({
        provider: providerId,
        reason: "completed",
        sourceCount: 5,
        elapsedMs: 1000,
      }),
    ),
  };

  const port: WebSearchBridgePort = {
    isAvailable: () => true,
    getConfig: () => spies.getConfig(),
    saveConfig: (req) => spies.saveConfig(req),
    listProviders: () => spies.listProviders(),
    promptKey: (id) => spies.promptKey(id),
    saveKey: (id, handleId) => spies.saveKey(id, handleId),
    clearKey: (id) => spies.clearKey(id),
    testProvider: (id) => spies.testProvider(id),
  };

  return { port, spies };
}

function resetAll() {
  resetWebSearchBridgeClient();
  resetWorkspaceBridgeClient();
  useChatStore.getState().resetChatForTest();
  useToastStore.getState().resetToastsForTest();
}

describe("WebSearch key management & connectivity in WebSection (migrated from Stage A2)", () => {
  beforeEach(() => {
    resetAll();
    const shell = createShellHarness();
    setWorkspaceBridgeClient(shell.client);
  });

  afterEach(() => {
    resetAll();
  });

  it("renders all 5 search providers in backend order across all 4 states without password inputs or forbidden copy", async () => {
    const mock = createMockWebSearchBridge();
    setWebSearchBridgeClient(mock.port);

    const { container } = render(<WebSection />);

    const list = await screen.findByTestId("websearch-providers-list");
    await waitFor(() => {
      expect(screen.getByTestId("websearch-provider-row-tavily")).toBeInTheDocument();
    });

    // Security red line: strictly zero password inputs in DOM
    expect(container.querySelectorAll('input[type="password"]')).toHaveLength(0);

    // Exact backend provider ordering: tavily -> brave -> exa -> serper -> serpAPI
    const rowTestIds = Array.from(
      list.querySelectorAll('[data-testid^="websearch-provider-row-"]'),
    ).map((el) => el.getAttribute("data-testid"));
    expect(rowTestIds).toEqual([
      "websearch-provider-row-tavily",
      "websearch-provider-row-brave",
      "websearch-provider-row-exa",
      "websearch-provider-row-serper",
      "websearch-provider-row-serpAPI",
    ]);

    // 1. Long key configured -> 已配置 + last 4 chars hint + 更新密钥 + enabled 清除
    const tavilyRow = screen.getByTestId("websearch-provider-row-tavily");
    expect(within(tavilyRow).getByTestId("websearch-status-badge-tavily")).toHaveTextContent(
      "已配置",
    );
    expect(within(tavilyRow).getByTestId("websearch-hint-tavily")).toHaveTextContent("••••9f2a");
    expect(within(tavilyRow).getByTestId("websearch-key-btn-tavily")).toHaveTextContent(
      "更新密钥",
    );
    expect(within(tavilyRow).getByTestId("websearch-clear-btn-tavily")).not.toBeDisabled();

    // 2. Short key configured -> 已配置 + strictly •••• mask only
    const braveRow = screen.getByTestId("websearch-provider-row-brave");
    expect(within(braveRow).getByTestId("websearch-status-badge-brave")).toHaveTextContent(
      "已配置",
    );
    expect(within(braveRow).getByTestId("websearch-hint-brave")).toHaveTextContent(/^••••$/);

    // 3. notConfigured -> 未配置 + 录入密钥 + disabled 清除
    const exaRow = screen.getByTestId("websearch-provider-row-exa");
    expect(within(exaRow).getByTestId("websearch-status-badge-exa")).toHaveTextContent("未配置");
    expect(within(exaRow).queryByTestId("websearch-hint-exa")).toBeNull();
    expect(within(exaRow).getByTestId("websearch-key-btn-exa")).toHaveTextContent("录入密钥");
    expect(within(exaRow).getByTestId("websearch-clear-btn-exa")).toBeDisabled();

    // 4. vaultUnavailable -> explicit warning 凭据库不可用, NEVER disguised as 未配置
    const serperRow = screen.getByTestId("websearch-provider-row-serper");
    expect(within(serperRow).getByTestId("websearch-status-badge-serper")).toHaveTextContent(
      "凭据库不可用",
    );
    expect(serperRow.textContent).not.toContain("未配置");
    expect(within(serperRow).getByTestId("websearch-clear-btn-serper")).toBeDisabled();

    // 5. cooldown -> 冷却中 + hint + release time + enabled 清除 & 更新密钥
    const serpApiRow = screen.getByTestId("websearch-provider-row-serpAPI");
    expect(within(serpApiRow).getByTestId("websearch-status-badge-serpAPI")).toHaveTextContent(
      "冷却中",
    );
    expect(within(serpApiRow).getByTestId("websearch-hint-serpAPI")).toHaveTextContent("••••8810");
    expect(within(serpApiRow).getByTestId("websearch-cooldown-serpAPI")).toHaveTextContent("解除");
    expect(within(serpApiRow).getByTestId("websearch-key-btn-serpAPI")).toHaveTextContent(
      "更新密钥",
    );
    expect(within(serpApiRow).getByTestId("websearch-clear-btn-serpAPI")).not.toBeDisabled();

    // Copy guard: zero forbidden technical terms
    expect(findForbiddenUserTerms(container.textContent ?? "")).toEqual([]);
  });

  it("completes promptKey -> saveKey in-place update with toast, skips saveKey on cancel, clears key, and never marks config dirty", async () => {
    const mock = createMockWebSearchBridge();
    setWebSearchBridgeClient(mock.port);

    const { container } = render(<WebSection />);
    await screen.findByTestId("websearch-provider-row-exa");

    // 1. User cancels native secret prompt -> silent cancel, saveKey NOT called, no error toast
    mock.spies.promptKey.mockResolvedValueOnce({
      cancelled: true,
      handleId: "",
      hint: "",
    });
    fireEvent.click(screen.getByTestId("websearch-key-btn-exa"));
    await waitFor(() => {
      expect(mock.spies.promptKey).toHaveBeenCalledWith("exa");
    });
    expect(mock.spies.saveKey).not.toHaveBeenCalled();
    expect(screen.getByTestId("websearch-status-badge-exa")).toHaveTextContent("未配置");
    expect(useToastStore.getState().toasts).toHaveLength(0);

    // Also empty handleId without cancelled flag -> silent cancel, saveKey NOT called
    mock.spies.promptKey.mockResolvedValueOnce({
      cancelled: false,
      handleId: "",
      hint: "",
    });
    fireEvent.click(screen.getByTestId("websearch-key-btn-exa"));
    await waitFor(() => {
      expect(mock.spies.promptKey).toHaveBeenCalledTimes(2);
    });
    expect(mock.spies.saveKey).not.toHaveBeenCalled();

    // 2. User completes native secret prompt -> promptKey("exa") -> saveKey("exa", handleId)
    mock.spies.promptKey.mockResolvedValueOnce({
      cancelled: false,
      handleId: "hdl-exa-99",
      hint: "••••4321",
    });
    fireEvent.click(screen.getByTestId("websearch-key-btn-exa"));
    await waitFor(() => {
      expect(mock.spies.saveKey).toHaveBeenCalledWith("exa", "hdl-exa-99");
    });
    await waitFor(() => {
      expect(screen.getByTestId("websearch-status-badge-exa")).toHaveTextContent("已配置");
    });
    expect(screen.getByTestId("websearch-hint-exa")).toHaveTextContent("••••4321");
    expect(screen.getByTestId("websearch-key-btn-exa")).toHaveTextContent("更新密钥");
    expect(screen.getByTestId("websearch-clear-btn-exa")).not.toBeDisabled();
    expect(
      useToastStore.getState().toasts.some((t) => t.tone === "success" && t.message.includes("Exa")),
    ).toBe(true);

    // 3. Clear key on configured & cooldown rows -> clearKey(id), updates row in-place + toast
    useToastStore.getState().resetToastsForTest();
    fireEvent.click(screen.getByTestId("websearch-clear-btn-serpAPI"));
    await waitFor(() => {
      expect(mock.spies.clearKey).toHaveBeenCalledWith("serpAPI");
    });
    await waitFor(() => {
      expect(screen.getByTestId("websearch-status-badge-serpAPI")).toHaveTextContent("未配置");
    });
    expect(screen.queryByTestId("websearch-hint-serpAPI")).toBeNull();
    expect(screen.getByTestId("websearch-clear-btn-serpAPI")).toBeDisabled();
    expect(
      useToastStore
        .getState()
        .toasts.some((t) => t.tone === "success" && t.message.includes("SerpApi")),
    ).toBe(true);

    // 4. Test connectivity also keeps config draft untouched
    fireEvent.click(screen.getByTestId("websearch-test-btn-tavily"));
    await waitFor(() => {
      expect(screen.getByTestId("websearch-test-result-tavily")).toBeInTheDocument();
    });

    expect(screen.queryByTestId("websearch-config-dirty")).toBeNull();
    expect(mock.spies.saveConfig).not.toHaveBeenCalled();
    expect(container.querySelectorAll('input[type="password"]')).toHaveLength(0);
  });

  it("formats testProvider success with known costMicros vs undefined cost (never $0) and maps all 8 failure reasons to Chinese", async () => {
    const mock = createMockWebSearchBridge();
    setWebSearchBridgeClient(mock.port);

    const { container } = render(<WebSection />);
    await screen.findByTestId("websearch-provider-row-tavily");

    // 1. Success WITHOUT costMicros (costMicros === undefined) -> never displays $0 or $
    mock.spies.testProvider.mockResolvedValueOnce({
      provider: "tavily",
      reason: "completed",
      sourceCount: 5,
      elapsedMs: 1000,
    });
    fireEvent.click(screen.getByTestId("websearch-test-btn-tavily"));
    const tavilyResult = await screen.findByTestId("websearch-test-result-tavily");
    expect(tavilyResult).toHaveTextContent("连接正常 · 5 条结果 · 1.0 s");
    expect(tavilyResult.textContent).not.toContain("$");
    expect(tavilyResult.textContent).not.toContain("$0");

    // 2. Success WITH known costMicros (7000 micros = $0.007) -> displays $0.007
    mock.spies.testProvider.mockResolvedValueOnce({
      provider: "exa",
      reason: "completed",
      sourceCount: 3,
      elapsedMs: 1240,
      costMicros: 7000,
    });
    fireEvent.click(screen.getByTestId("websearch-test-btn-exa"));
    const exaResult = await screen.findByTestId("websearch-test-result-exa");
    expect(exaResult).toHaveTextContent("连接正常 · 3 条结果 · 1.2 s · $0.007");

    // 3. All 8 failure reasons map to clear Chinese and never leak raw enum identifiers or forbidden terms
    const failureReasons = [
      "notConfigured",
      "keyRejected",
      "outOfCredits",
      "rateLimited",
      "unavailable",
      "blocked",
      "invalidRequest",
      "failed",
    ] as const;

    for (const reason of failureReasons) {
      mock.spies.testProvider.mockResolvedValueOnce({
        provider: "brave",
        reason,
        sourceCount: 0,
        elapsedMs: 180,
      });
      fireEvent.click(screen.getByTestId("websearch-test-btn-brave"));
      const expectedLabel = WEB_SEARCH_TEST_REASON_LABELS[reason]!;
      await waitFor(() => {
        expect(screen.getByTestId("websearch-test-result-brave")).toHaveTextContent(expectedLabel);
      });
      const text = screen.getByTestId("websearch-test-result-brave").textContent ?? "";
      expect(text).not.toContain(reason);
      expect(findForbiddenUserTerms(text)).toEqual([]);
    }

    expect(container.querySelectorAll('input[type="password"]')).toHaveLength(0);
  });

  it("prevents re-entrant clicks on a busy provider row while keeping other rows interactive", async () => {
    const mock = createMockWebSearchBridge();
    let resolveTavilyTest!: (value: WebSearchTestResultDTO) => void;
    mock.spies.testProvider.mockImplementation((providerId: string) => {
      if (providerId === "tavily") {
        return new Promise<WebSearchTestResultDTO>((resolve) => {
          resolveTavilyTest = resolve;
        });
      }
      return Promise.resolve({
        provider: providerId,
        reason: "completed",
        sourceCount: 2,
        elapsedMs: 420,
      });
    });
    setWebSearchBridgeClient(mock.port);

    render(<WebSection />);
    const tavilyTestBtn = await screen.findByTestId("websearch-test-btn-tavily");

    // Rapid double-click on Tavily test button only invokes testProvider("tavily") once
    fireEvent.click(tavilyTestBtn);
    fireEvent.click(tavilyTestBtn);
    expect(mock.spies.testProvider).toHaveBeenCalledTimes(1);
    expect(tavilyTestBtn).toBeDisabled();
    expect(screen.getByTestId("websearch-key-btn-tavily")).toBeDisabled();
    expect(screen.getByTestId("websearch-clear-btn-tavily")).toBeDisabled();

    // Meanwhile Brave row remains independent and clickable
    fireEvent.click(screen.getByTestId("websearch-test-btn-brave"));
    const braveResult = await screen.findByTestId("websearch-test-result-brave");
    expect(braveResult).toHaveTextContent("连接正常 · 2 条结果 · 420 ms");

    // Resolve Tavily test -> button re-enabled
    await act(async () => {
      resolveTavilyTest({
        provider: "tavily",
        reason: "completed",
        sourceCount: 4,
        elapsedMs: 1000,
      });
    });
    await waitFor(() => {
      expect(screen.getByTestId("websearch-test-btn-tavily")).not.toBeDisabled();
    });
    expect(screen.getByTestId("websearch-test-result-tavily")).toHaveTextContent(
      "连接正常 · 4 条结果 · 1.0 s",
    );
  });

  it("degrades gracefully outside MyGo host runtime without throwing, including getConfig and saveConfig preview mocks", async () => {
    expect(hostWebSearchAdapter.isAvailable()).toBe(false);
    const list = await hostWebSearchAdapter.listProviders();
    expect(list.map((p) => p.id)).toEqual([
      "tavily",
      "brave",
      "exa",
      "serper",
      "serpAPI",
      "corefetch",
    ]);
    expect(list.filter((p) => p.needsKey).every((p) => p.status === "vaultUnavailable")).toBe(true);
    expect(list.find((p) => p.id === "corefetch")?.status).toBe("configured");

    const defaultCfg = await hostWebSearchAdapter.getConfig();
    expect(defaultCfg).toEqual({
      revision: "0",
      mode: "quick",
      maxRounds: 6,
      searchChain: ["exa", "serper"],
      fetchChain: ["exa", "corefetch"],
      configured: false,
    });

    const savedCfg = await hostWebSearchAdapter.saveConfig({
      expectedRevision: "0",
      mode: "agent",
      maxRounds: 8,
      searchChain: ["serper", "exa"],
      fetchChain: ["corefetch"],
    });
    expect(savedCfg).toEqual({
      revision: "1",
      mode: "agent",
      maxRounds: 8,
      searchChain: ["serper", "exa"],
      fetchChain: ["corefetch"],
      configured: true,
    });

    const promptRes = await hostWebSearchAdapter.promptKey("tavily");
    expect(promptRes.cancelled).toBe(true);

    const saved = await hostWebSearchAdapter.saveKey("tavily", "hdl-none");
    expect(saved.status).toBe("vaultUnavailable");

    const cleared = await hostWebSearchAdapter.clearKey("tavily");
    expect(cleared.status).toBe("vaultUnavailable");

    const testRes = await hostWebSearchAdapter.testProvider("tavily");
    expect(testRes.reason).toBe("unavailable");
  });
});
