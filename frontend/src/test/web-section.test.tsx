import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  ChatMessage,
  SaveWebSearchConfigRequest,
  SecretInputResult,
  WebSearchConfigDTO,
  WebSearchProviderDTO,
  WebSearchTestResultDTO,
} from "@/bindings/system";
import { AssistantMessage } from "@/features/chat/assistant-message";
import { MessageSources } from "@/features/chat/message-sources";
import { LibrarySection } from "@/features/settings/library-section";
import { SettingsPage } from "@/features/settings/settings-page";
import { WebSection } from "@/features/settings/web-section";
import {
  resetWebSearchBridgeClient,
  resetWorkspaceBridgeClient,
  setWebSearchBridgeClient,
  setWorkspaceBridgeClient,
  type WebSearchBridgePort,
} from "@/lib/bridge-client";
import { findForbiddenUserTerms } from "@/lib/copy";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useDesktopStore } from "@/stores/desktop-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useToastStore } from "@/stores/toast-store";
import { createShellHarness } from "./helpers/shell-harness";

function createRouteProvidersFixture(): WebSearchProviderDTO[] {
  return [
    {
      id: "tavily",
      displayName: "Tavily",
      capabilities: ["search"],
      needsKey: true,
      supportsRecency: false,
      legacyV1: true,
      status: "configured",
      hint: "••••9f2a",
      cooldownUntil: 0,
    },
    {
      id: "brave",
      displayName: "Brave Search",
      capabilities: ["search"],
      needsKey: true,
      supportsRecency: false,
      legacyV1: true,
      status: "notConfigured",
      hint: "",
      cooldownUntil: 0,
    },
    {
      id: "exa",
      displayName: "Exa",
      capabilities: ["search", "fetch"],
      needsKey: true,
      supportsRecency: true,
      legacyV1: true,
      status: "configured",
      hint: "••••3c10",
      cooldownUntil: 0,
    },
    {
      id: "serper",
      displayName: "Serper",
      capabilities: ["search"],
      needsKey: true,
      supportsRecency: false,
      legacyV1: true,
      status: "vaultUnavailable",
      hint: "",
      cooldownUntil: 0,
    },
    {
      id: "serpAPI",
      displayName: "SerpApi",
      capabilities: ["search"],
      needsKey: true,
      supportsRecency: false,
      legacyV1: true,
      status: "cooldown",
      hint: "••••8810",
      cooldownUntil: new Date("2026-12-01T14:35:00+08:00").getTime(),
    },
    {
      id: "corefetch",
      displayName: "Core Fetch",
      capabilities: ["fetch"],
      needsKey: false,
      supportsRecency: false,
      legacyV1: false,
      status: "configured",
      hint: "",
      cooldownUntil: 0,
    },
  ];
}

function createStageB2MockBridge(options?: {
  initialConfig?: WebSearchConfigDTO;
  initialProviders?: WebSearchProviderDTO[];
}) {
  let config: WebSearchConfigDTO = options?.initialConfig ?? {
    revision: "1",
    mode: "quick",
    maxRounds: 6,
    searchChain: ["exa", "tavily"],
    fetchChain: ["exa", "corefetch"],
    configured: true,
  };
  let providers = (options?.initialProviders ?? createRouteProvidersFixture()).map((p) => ({
    ...p,
    capabilities: [...p.capabilities],
  }));

  const spies = {
    getConfig: vi.fn(async (): Promise<WebSearchConfigDTO> => ({
      ...config,
      searchChain: [...config.searchChain],
      fetchChain: [...config.fetchChain],
    })),
    saveConfig: vi.fn(async (req: SaveWebSearchConfigRequest): Promise<WebSearchConfigDTO> => {
      if (req.expectedRevision !== config.revision) {
        throw new Error("webSearchConfigConflict");
      }
      config = {
        revision: (BigInt(config.revision) + 1n).toString(),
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
        handleId: "hdl-b2-1",
        hint: "••••7711",
      }),
    ),
    saveKey: vi.fn(
      async (providerId: string, _handleId: string): Promise<WebSearchProviderDTO> => {
        const idx = providers.findIndex((p) => p.id === providerId);
        const target = providers[idx]!;
        const updated: WebSearchProviderDTO = {
          ...target,
          status: "configured",
          hint: "••••7711",
          cooldownUntil: 0,
        };
        providers = providers.map((p, i) => (i === idx ? updated : p));
        return { ...updated, capabilities: [...updated.capabilities] };
      },
    ),
    clearKey: vi.fn(async (providerId: string): Promise<WebSearchProviderDTO> => {
      const idx = providers.findIndex((p) => p.id === providerId);
      const target = providers[idx]!;
      const updated: WebSearchProviderDTO = {
        ...target,
        status: "notConfigured",
        hint: "",
        cooldownUntil: 0,
      };
      providers = providers.map((p, i) => (i === idx ? updated : p));
      return { ...updated, capabilities: [...updated.capabilities] };
    }),
    testProvider: vi.fn(
      async (providerId: string): Promise<WebSearchTestResultDTO> => ({
        provider: providerId,
        reason: "completed",
        sourceCount: 4,
        elapsedMs: 650,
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

  return {
    port,
    spies,
    setServerConfig: (next: WebSearchConfigDTO) => {
      config = {
        ...next,
        searchChain: [...next.searchChain],
        fetchChain: [...next.fetchChain],
      };
    },
  };
}

function makeAssistantMessage(overrides: Partial<ChatMessage> = {}): ChatMessage {
  return {
    id: "msg-web-1",
    seq: "1",
    role: "assistant",
    state: "completed",
    text: "这是结合最新网页证据生成的回答。",
    expandedPrompt: "",
    reasoning: "",
    failure: "",
    resolution: "",
    replyTo: "",
    searchStatus: "searchCompleted",
    searchQuery: "Go 1.27 release notes",
    sources: [],
    omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
    imageCount: 0,
    attempts: [],
    usage: { ...EMPTY_TOKEN_COUNTS },
    modelId: "claude-sonnet-4",
    createdAt: "1795800000000",
    updatedAt: "1795800000000",
    versionIndex: 1,
    ...overrides,
  };
}

describe("Stage B2 WebSection, Settings navigation & MessageSources upgrades", () => {
  beforeEach(() => {
    resetWebSearchBridgeClient();
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useDesktopStore.getState().resetDesktopForTest();
    useToastStore.getState().resetToastsForTest();

    const shell = createShellHarness();
    setWorkspaceBridgeClient(shell.client);
  });

  afterEach(() => {
    resetWebSearchBridgeClient();
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    useDesktopStore.getState().resetDesktopForTest();
    useToastStore.getState().resetToastsForTest();
  });

  it("places 联网搜索 right after 推理与模型 in SettingsPage and navigates from LibrarySection without coupling SaveLibrary", async () => {
    const mock = createStageB2MockBridge();
    setWebSearchBridgeClient(mock.port);

    render(<SettingsPage />);
    const nav = screen.getByRole("navigation", { name: "设置分区" });
    const navIds = Array.from(nav.querySelectorAll('[data-testid^="settings-nav-"]')).map((el) =>
      el.getAttribute("data-testid"),
    );
    expect(navIds).toEqual([
      "settings-nav-connection",
      "settings-nav-inference",
      "settings-nav-web",
      "settings-nav-appearance",
      "settings-nav-library",
      "settings-nav-desktop",
      "settings-nav-advanced",
    ]);
    expect(screen.getByTestId("settings-nav-web")).toHaveTextContent("联网搜索");

    // LibrarySection no longer embeds WebSearchProvidersCard, and its button jumps straight to "web"
    fireEvent.click(screen.getByTestId("settings-nav-library"));
    const libSection = await screen.findByTestId("library-section");
    expect(within(libSection).queryByTestId("websearch-providers-card")).toBeNull();

    fireEvent.click(within(libSection).getByTestId("library-open-web-settings-btn"));
    expect(useNavigationStore.getState().settingsSection).toBe("web");
    expect(await screen.findByTestId("settings-web-section")).toBeInTheDocument();
  });

  it("switches quick/agent mode, clamps maxRounds (1..10), filters & reorders search/fetch chains, and saves via saveConfig", async () => {
    const mock = createStageB2MockBridge();
    setWebSearchBridgeClient(mock.port);

    const { container } = render(<WebSection />);
    await screen.findByTestId("websearch-provider-row-corefetch");

    // Security & design gates on rendered DOM
    expect(container.querySelectorAll('input[type="password"]')).toHaveLength(0);
    expect(container.querySelectorAll("select")).toHaveLength(0);

    // 1. Mode switch: quick -> agent
    expect(screen.getByTestId("websearch-mode-description")).toHaveTextContent("单次预搜索");
    fireEvent.click(screen.getByTestId("websearch-mode-agent"));
    expect(screen.getByTestId("websearch-mode-description")).toHaveTextContent("自动退回快速联网");

    // 2. Max rounds stepper & numeric bounds (1..10, default 6)
    const roundsInput = screen.getByTestId("websearch-rounds-input") as HTMLInputElement;
    expect(roundsInput.value).toBe("6");
    fireEvent.click(screen.getByTestId("websearch-rounds-inc-btn"));
    expect(roundsInput.value).toBe("7");
    fireEvent.change(roundsInput, { target: { value: "99" } });
    expect(roundsInput.value).toBe("10");
    expect(screen.getByTestId("websearch-rounds-inc-btn")).toBeDisabled();
    fireEvent.change(roundsInput, { target: { value: "0" } });
    expect(roundsInput.value).toBe("1");
    expect(screen.getByTestId("websearch-rounds-dec-btn")).toBeDisabled();
    fireEvent.change(roundsInput, { target: { value: "8" } });
    expect(roundsInput.value).toBe("8");

    // 3. Capability filtering:
    // Search chain lists ONLY the 5 search-capable providers (never corefetch)
    const searchChainBox = screen.getByTestId("websearch-search-chain");
    const searchRowIds = Array.from(
      searchChainBox.querySelectorAll('[data-testid^="websearch-search-chain-row-"]'),
    ).map((el) => el.getAttribute("data-testid"));
    expect(searchRowIds).toEqual([
      "websearch-search-chain-row-exa",
      "websearch-search-chain-row-tavily",
      "websearch-search-chain-row-brave",
      "websearch-search-chain-row-serper",
      "websearch-search-chain-row-serpAPI",
    ]);

    // Fetch chain lists ONLY fetch-capable providers: exa & corefetch
    const fetchChainBox = screen.getByTestId("websearch-fetch-chain");
    const fetchRowIds = Array.from(
      fetchChainBox.querySelectorAll('[data-testid^="websearch-fetch-chain-row-"]'),
    ).map((el) => el.getAttribute("data-testid"));
    expect(fetchRowIds).toEqual([
      "websearch-fetch-chain-row-exa",
      "websearch-fetch-chain-row-corefetch",
    ]);

    // 4. Enable/disable & move up/down ordering:
    // Enable Brave in search chain -> becomes #3; move Tavily up -> ["tavily", "exa", "brave"]
    fireEvent.click(screen.getByTestId("websearch-search-toggle-brave"));
    fireEvent.click(screen.getByTestId("websearch-search-up-tavily"));
    // Move corefetch up above exa -> ["corefetch", "exa"], then disable exa -> ["corefetch"]
    fireEvent.click(screen.getByTestId("websearch-fetch-up-corefetch"));
    fireEvent.click(screen.getByTestId("websearch-fetch-toggle-exa"));

    expect(screen.getByTestId("websearch-config-dirty")).toBeInTheDocument();

    // 5. Save config sends exact SaveWebSearchConfigRequest and updates revision
    fireEvent.click(screen.getByTestId("websearch-save-config-btn"));
    await waitFor(() => {
      expect(mock.spies.saveConfig).toHaveBeenCalledWith({
        expectedRevision: "1",
        mode: "agent",
        maxRounds: 8,
        searchChain: ["tavily", "exa", "brave"],
        fetchChain: ["corefetch"],
      });
    });
    await waitFor(() => {
      expect(screen.queryByTestId("websearch-config-dirty")).toBeNull();
    });
    expect(findForbiddenUserTerms(container.textContent ?? "")).toEqual([]);
  });

  it("handles webSearchConfigConflict by showing conflict Notice and reloading the latest configuration", async () => {
    const mock = createStageB2MockBridge();
    setWebSearchBridgeClient(mock.port);

    render(<WebSection />);
    await screen.findByTestId("websearch-provider-row-exa");

    // Concurrent external modification bumps server revision to "4"
    mock.setServerConfig({
      revision: "4",
      mode: "agent",
      maxRounds: 5,
      searchChain: ["serper", "exa"],
      fetchChain: ["corefetch"],
      configured: true,
    });

    // Local stale draft (expectedRevision: "1") attempts save -> triggers webSearchConfigConflict
    fireEvent.click(screen.getByTestId("websearch-rounds-inc-btn"));
    fireEvent.click(screen.getByTestId("websearch-save-config-btn"));

    const conflictAlert = await screen.findByTestId("websearch-config-conflict");
    expect(conflictAlert).toHaveTextContent("重新加载");
    await waitFor(() => {
      expect(mock.spies.getConfig).toHaveBeenCalledTimes(2);
      expect((screen.getByTestId("websearch-rounds-input") as HTMLInputElement).value).toBe("5");
    });

    // Subsequent save uses reloaded revision "4" and succeeds cleanly
    fireEvent.click(screen.getByTestId("websearch-save-config-btn"));
    await waitFor(() => {
      expect(mock.spies.saveConfig).toHaveBeenLastCalledWith({
        expectedRevision: "4",
        mode: "agent",
        maxRounds: 5,
        searchChain: ["serper", "exa"],
        fetchChain: ["corefetch"],
      });
    });
    await waitFor(() => {
      expect(screen.queryByTestId("websearch-config-conflict")).toBeNull();
    });
  });

  it("renders corefetch as 无需密钥 · 就绪 without key/clear/test buttons while preserving 4-state providers & test flow", async () => {
    const mock = createStageB2MockBridge();
    setWebSearchBridgeClient(mock.port);

    render(<WebSection />);
    const coreRow = await screen.findByTestId("websearch-provider-row-corefetch");

    expect(within(coreRow).getByTestId("websearch-status-badge-corefetch")).toHaveTextContent(
      "无需密钥 · 就绪",
    );
    expect(within(coreRow).queryByTestId("websearch-key-btn-corefetch")).toBeNull();
    expect(within(coreRow).queryByTestId("websearch-clear-btn-corefetch")).toBeNull();
    expect(within(coreRow).queryByTestId("websearch-test-btn-corefetch")).toBeNull();

    // Verify all 4 key-based states coexist in the same list + testProvider works
    expect(screen.getByTestId("websearch-status-badge-tavily")).toHaveTextContent("已配置");
    expect(screen.getByTestId("websearch-status-badge-brave")).toHaveTextContent("未配置");
    expect(screen.getByTestId("websearch-status-badge-serper")).toHaveTextContent("凭据库不可用");
    expect(screen.getByTestId("websearch-status-badge-serpAPI")).toHaveTextContent("冷却中");

    fireEvent.click(screen.getByTestId("websearch-test-btn-exa"));
    expect(await screen.findByTestId("websearch-test-result-exa")).toHaveTextContent(
      "连接正常 · 4 条结果 · 650 ms",
    );
  });

  it("enforces zero password inputs in LibrarySection/WebSection and zero browser fetch( calls in source files", async () => {
    const mock = createStageB2MockBridge();
    setWebSearchBridgeClient(mock.port);

    const { container } = render(
      <div>
        <WebSection />
        <LibrarySection />
      </div>,
    );
    await screen.findByTestId("websearch-provider-row-corefetch");

    expect(container.querySelectorAll('input[type="password"]')).toHaveLength(0);
    expect(container.querySelectorAll("select")).toHaveLength(0);

    // Every button/switch/input in WebSection & LibrarySection exposes a non-empty accessible name
    const unnamedButtons = Array.from(container.querySelectorAll("button, input")).filter((el) => {
      const aria = el.getAttribute("aria-label")?.trim();
      const text = el.textContent?.trim();
      return !aria && !text;
    });
    expect(unnamedButtons).toHaveLength(0);

    const webSectionPath = resolve(__dirname, "../features/settings/web-section.tsx");
    const librarySectionPath = resolve(__dirname, "../features/settings/library-section.tsx");
    const messageSourcesPath = resolve(__dirname, "../features/chat/message-sources.tsx");

    for (const filePath of [webSectionPath, librarySectionPath, messageSourcesPath]) {
      const src = readFileSync(filePath, "utf8");
      expect(src).not.toMatch(/\bfetch\s*\(/);
      expect(src).not.toContain('type="password"');
    }
  });

  it("keeps rendering obtained sources even when searchStatus='searchFailed', honors source.id, fetched badge, provider tag, and forwards searchNote Notice from AssistantMessage", () => {
    const partialFailedSources = [
      {
        id: 3,
        title: "Go 1.27 Runtime Scheduler Design",
        url: "https://go.dev/doc/go1.27",
        snippet: "Detailed scheduler latency improvements.",
        provider: "exa",
        fetched: true,
        published: "2026-10-12",
      },
      {
        id: 7,
        title: "SQLite Concurrent Readers Benchmark",
        url: "https://sqlite.org/bench",
        snippet: "Benchmark results under WAL mode.",
        provider: "serper",
        fetched: false,
      },
    ];

    // 1. Direct MessageSources: searchStatus="searchFailed" WITH sources.length > 0 still shows all sources!
    const { unmount } = render(
      <MessageSources
        messageId="m-partial"
        searchStatus="searchFailed"
        searchQuery="go 1.27 sqlite"
        sources={partialFailedSources}
        searchNote="搜索服务限流中，请稍后重试"
      />,
    );

    const statusBox = screen.getByTestId("chat-search-status-m-partial");
    expect(statusBox).toHaveAttribute("data-search-status", "searchFailed");
    expect(statusBox.querySelector("a[href]")).toBeNull();
    expect(screen.getByTestId("chat-search-note-m-partial")).toHaveTextContent(
      "搜索服务限流中，请稍后重试",
    );
    expect(screen.getByTestId("chat-search-sources-m-partial")).toBeInTheDocument();

    // Stable source.id numbering (3 and 7 instead of 1 and 2)
    expect(screen.getByTestId("chat-web-source-num-m-partial-0")).toHaveTextContent("3");
    expect(screen.getByTestId("chat-web-source-num-m-partial-1")).toHaveTextContent("7");

    // Fetched badge only on fetched=true item + soft provider labels
    expect(screen.getByTestId("chat-web-source-fetched-m-partial-0")).toHaveTextContent("已阅读");
    expect(screen.queryByTestId("chat-web-source-fetched-m-partial-1")).toBeNull();
    expect(screen.getByTestId("chat-web-source-provider-m-partial-0")).toHaveTextContent("Exa");
    expect(screen.getByTestId("chat-web-source-provider-m-partial-1")).toHaveTextContent("Serper");

    // Expand source 0 detail card
    act(() => {
      fireEvent.click(screen.getByTestId("chat-web-source-m-partial-0"));
    });
    const detail = screen.getByTestId("chat-source-detail-m-partial-0");
    expect(detail).toHaveTextContent("[3]");
    expect(detail).toHaveTextContent("已阅读");
    expect(detail).toHaveTextContent("https://go.dev/doc/go1.27");
    unmount();

    // 2. AssistantMessage forwards displayed.searchNote (e.g. fallback template) to MessageSources Notice
    render(
      <AssistantMessage
        message={makeAssistantMessage({
          id: "m-fallback",
          searchStatus: "searchCompleted",
          searchNote: "Exa 额度不足，已自动改用 Serper (Google)",
          sources: [
            {
              title: "Fallback Result Page",
              url: "https://example.com/fallback",
              snippet: "Fallback snippet.",
              provider: "serper",
            },
          ],
        })}
        isTailMessage={true}
        isConversationBusy={false}
        typography={{ serif: false, fontSize: 15 }}
        renderCount={1}
      />,
    );

    expect(screen.getByTestId("chat-search-note-m-fallback")).toHaveTextContent(
      "Exa 额度不足，已自动改用 Serper (Google)",
    );
    // Omitted source.id falls back to idx + 1 -> "1"
    expect(screen.getByTestId("chat-web-source-num-m-fallback-0")).toHaveTextContent("1");
  });
});
