import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/app";
import type {
  ChatConversation,
  ChatEvent,
  ChatLibrary,
  ChatMessage,
  ChatSummary,
  Command,
  ConnectionSnapshot,
  Decision,
  InferenceState,
  KeyChoices,
  Model,
  Scope,
  TokenCounts,
} from "@/bindings/system";
import { OfflineMarkdown } from "@/components/markdown/offline-markdown";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import {
  type ChatBridgePort,
  type ChatEffort,
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { useCapStore } from "@/stores/cap-store";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

function makeCounts(overrides: Partial<TokenCounts> = {}): TokenCounts {
  return {
    ...EMPTY_TOKEN_COUNTS,
    ...overrides,
  };
}

function makeMessage(
  overrides: Partial<ChatMessage> & Pick<ChatMessage, "id" | "seq" | "role">,
): ChatMessage {
  return {
    state: "completed",
    text: "",
    expandedPrompt: "",
    reasoning: "",
    failure: "",
    resolution: "",
    replyTo: "",
    searchStatus: "",
    searchQuery: "",
    sources: [],
    omissions: { Turns: 0, Messages: 0, Characters: 0, Images: 0 },
    imageCount: 0,
    attempts: [],
    usage: makeCounts(),
    modelId: "",
    createdAt: "1795800000000",
    updatedAt: "1795800000000",
    versionIndex: 1,
    ...overrides,
  };
}

function makeSummary(
  overrides: Partial<ChatSummary> & Pick<ChatSummary, "id" | "title">,
): ChatSummary {
  return {
    version: "1",
    placeholder: false,
    server: "https://cpa-chat.example.internal",
    summary: "",
    messageCount: "0",
    lastState: "completed",
    webSearch: false,
    updatedAt: "1795800000000",
    lastMessageAt: "1795800000000",
    pinned: false,
    folderId: "",
    ...overrides,
  };
}

interface MockChatHarness {
  client: WorkspaceBridgeClient;
  emitChatEvent: (event: ChatEvent) => void;
  closeChatStreamFromServer: () => void;
  chatWatchCloseCount: () => number;
  setConversationData: (conv: ChatConversation) => void;
  setInferenceData: (inf: InferenceState) => void;
  setSnapshotData: (snap: ChatEvent) => void;
  spies: {
    createConversation: ReturnType<
      typeof vi.fn<(webSearch: boolean, systemPrompt: string) => Promise<ChatSummary>>
    >;
    listSummaries: ReturnType<typeof vi.fn<() => Promise<ChatSummary[]>>>;
    readConversation: ReturnType<
      typeof vi.fn<(conversationId: string) => Promise<ChatConversation>>
    >;
    rename: ReturnType<
      typeof vi.fn<(scope: Scope, title: string) => Promise<string>>
    >;
    delete: ReturnType<typeof vi.fn<(scope: Scope) => Promise<void>>>;
    searchConversations: ReturnType<
      typeof vi.fn<(query: string) => Promise<string[]>>
    >;
    getLibrary: ReturnType<typeof vi.fn<() => Promise<ChatLibrary>>>;
    updateLibrary: ReturnType<
      typeof vi.fn<(library: ChatLibrary) => Promise<void>>
    >;
    getInferenceState: ReturnType<typeof vi.fn<() => Promise<InferenceState>>>;
    discoverInferenceKeys: ReturnType<typeof vi.fn<() => Promise<KeyChoices>>>;
    selectInferenceKey: ReturnType<
      typeof vi.fn<(optionId: string) => Promise<void>>
    >;
    refreshModels: ReturnType<typeof vi.fn<() => Promise<Model[]>>>;
    selectModel: ReturnType<
      typeof vi.fn<(modelId: string, effort: ChatEffort) => Promise<void>>
    >;
    send: ReturnType<typeof vi.fn<(cmd: Command) => Promise<Decision>>>;
    editAndResend: ReturnType<typeof vi.fn<(cmd: Command) => Promise<Decision>>>;
    regenerate: ReturnType<typeof vi.fn<(cmd: Command) => Promise<Decision>>>;
    continue: ReturnType<typeof vi.fn<(cmd: Command) => Promise<Decision>>>;
    confirm: ReturnType<
      typeof vi.fn<
        (conversationId: string, confirmationId: string) => Promise<Decision>
      >
    >;
    stopGeneration: ReturnType<
      typeof vi.fn<(epoch: string, operationId: string) => Promise<void>>
    >;
    getSnapshot: ReturnType<typeof vi.fn<() => Promise<ChatEvent>>>;
  };
}

function createMockChatHarness(options?: {
  epoch?: string;
  initialConversations?: ChatConversation[];
  initialInference?: InferenceState;
  initialLibrary?: ChatLibrary;
}): MockChatHarness {
  const epoch = options?.epoch ?? "300";
  const connectedSnapshot: ConnectionSnapshot = {
    state: "connected",
    epoch,
    credentialRevision: "1",
    seq: "1",
    serverAddress: "https://new-cpa.example.internal",
    candidateAddress: "",
    intentId: "",
    isRememberedInVault: true,
    lastAttempt: "accepted",
    lastError: "",
    tainted: false,
  };

  const convMap = new Map<string, ChatConversation>();
  const summaryOrder: string[] = [];
  for (const conv of options?.initialConversations ?? []) {
    convMap.set(conv.summary.id, conv);
    summaryOrder.push(conv.summary.id);
  }

  let currentInference: InferenceState = options?.initialInference ?? {
    epoch,
    credentialRevision: "1",
    bound: false,
    options: [],
    models: [],
    modelId: "",
    effort: "automatic",
  };

  let currentLibrary: ChatLibrary = options?.initialLibrary ?? {
    globalRules: "始终使用清晰分步结构回答。",
    memoryEnabled: true,
    searchProvider: "tavily",
    memories: [
      {
        id: "mem-existing-1",
        content: "偏好使用 Go 1.27 与 TypeScript 严格模式",
        pinned: true,
        enabled: true,
        createdAt: "1732800000000",
      },
    ],
    skills: [
      {
        id: "sk-existing-1",
        command: "review",
        name: "架构走查",
        template: "请按边界与并发安全审查以下代码：",
        enabled: true,
      },
    ],
  };

  let currentSnap: ChatEvent = {
    version: "1",
    epoch,
    operationId: "stream-chat-1",
    seq: "1",
    kind: "snapshot",
    payload: [],
  };

  const chatListeners = new Set<{
    onEvent: (ev: ChatEvent) => void;
    onDone?: (err?: unknown) => void;
  }>();
  let chatWatchClosed = 0;
  let createdSeq = 1;

  const listCurrentSummaries = (): ChatSummary[] =>
    summaryOrder
      .map((id) => convMap.get(id)?.summary)
      .filter((s): s is ChatSummary => Boolean(s));

  const spies = {
    createConversation: vi.fn(
      async (webSearch: boolean, systemPrompt: string): Promise<ChatSummary> => {
        const id = `conv-created-${createdSeq++}`;
        const summary = makeSummary({
          id,
          version: "1",
          title: "新对话",
          placeholder: true,
          webSearch,
          summary: systemPrompt ? `设定：${systemPrompt}` : "",
          server: "",
        });
        convMap.set(id, { systemPrompt, summary, messages: [] });
        summaryOrder.unshift(id);
        return summary;
      },
    ),
    listSummaries: vi.fn(async () => listCurrentSummaries()),
    readConversation: vi.fn(async (conversationId: string): Promise<ChatConversation> => {
      const found = convMap.get(conversationId);
      if (!found) {
        throw new Error("notFound");
      }
      return {
        systemPrompt: found.systemPrompt,
        summary: { ...found.summary },
        messages: found.messages.map((m) => ({
          ...m,
          sources: [...m.sources],
          attempts: [...m.attempts],
          usage: { ...m.usage },
        })),
      };
    }),
    rename: vi.fn(async (scope: Scope, title: string): Promise<string> => {
      const found = convMap.get(scope.conversationId);
      if (!found) {
        throw new Error("notFound");
      }
      if (found.summary.version !== scope.version) {
        throw new Error("conflict");
      }
      const nextVersion = (BigInt(scope.version) + 1n).toString();
      found.summary = {
        ...found.summary,
        title,
        placeholder: false,
        version: nextVersion,
      };
      return nextVersion;
    }),
    delete: vi.fn(async (scope: Scope): Promise<void> => {
      const found = convMap.get(scope.conversationId);
      if (!found) {
        throw new Error("notFound");
      }
      if (found.summary.version !== scope.version) {
        throw new Error("conflict");
      }
      convMap.delete(scope.conversationId);
      const idx = summaryOrder.indexOf(scope.conversationId);
      if (idx >= 0) {
        summaryOrder.splice(idx, 1);
      }
    }),
    searchConversations: vi.fn(async (query: string): Promise<string[]> => {
      const q = query.trim().toLowerCase();
      const matched: string[] = [];
      for (const id of summaryOrder) {
        const conv = convMap.get(id);
        if (!conv) continue;
        const inTitle = conv.summary.title.toLowerCase().includes(q);
        const inMsgs = conv.messages.some((m) =>
          m.text.toLowerCase().includes(q),
        );
        if (inTitle || inMsgs) {
          matched.push(id);
        }
      }
      return matched;
    }),
    getLibrary: vi.fn(async () => ({
      ...currentLibrary,
      memories: currentLibrary.memories.map((m) => ({ ...m })),
      skills: currentLibrary.skills.map((s) => ({ ...s })),
    })),
    updateLibrary: vi.fn(async (library: ChatLibrary): Promise<void> => {
      currentLibrary = {
        ...library,
        memories: library.memories.map((m, idx) => ({
          ...m,
          id: m.id || `mem-gen-${idx + 1}`,
          createdAt: m.createdAt || "1732809999000",
        })),
        skills: library.skills.map((s, idx) => ({
          ...s,
          id: s.id || `sk-gen-${idx + 1}`,
        })),
      };
    }),
    getInferenceState: vi.fn(async () => ({
      ...currentInference,
      options: [...currentInference.options],
      models: [...currentInference.models],
    })),
    discoverInferenceKeys: vi.fn(async (): Promise<KeyChoices> => {
      const options = [
        { optionId: "opt-opaque-alpha", hint: "sk-proj-•••89a1" },
        { optionId: "opt-opaque-beta", hint: "sk-proj-•••44f2" },
      ];
      currentInference = {
        ...currentInference,
        bound: false,
        options,
        models: [],
        modelId: "",
      };
      return { selected: false, options };
    }),
    selectInferenceKey: vi.fn(async (optionId: string): Promise<void> => {
      const exists = currentInference.options.some(
        (o) => o.optionId === optionId,
      );
      if (!exists) {
        throw new Error("inferenceKeyRequired");
      }
      currentInference = {
        ...currentInference,
        credentialRevision: (
          BigInt(currentInference.credentialRevision) + 1n
        ).toString(),
        bound: true,
        models: [],
        modelId: "",
      };
    }),
    refreshModels: vi.fn(async (): Promise<Model[]> => {
      const models: Model[] = [
        {
          id: "claude-sonnet-4-20250514",
          owned_by: "anthropic",
          max_output_tokens: 64000,
          contextWindow: 0,
        },
        {
          id: "gpt-5-codex",
          owned_by: "openai",
          max_output_tokens: 32768,
          contextWindow: 0,
        },
      ];
      currentInference = {
        ...currentInference,
        models,
        modelId: models[0]!.id,
        effort: "automatic",
      };
      return models;
    }),
    selectModel: vi.fn(
      async (modelId: string, effort: ChatEffort): Promise<void> => {
        currentInference = {
          ...currentInference,
          modelId,
          effort,
        };
      },
    ),
    send: vi.fn(async (_cmd: Command): Promise<Decision> => ({
      epoch,
      operationId: "op-send-default",
      confirmationId: "",
      previousServer: "",
      currentServer: "",
      messages: 0,
      images: 0,
      truncate: 0,
    })),
    editAndResend: vi.fn(async (_cmd: Command): Promise<Decision> => ({
      epoch,
      operationId: "",
      confirmationId: "cf-edit-default",
      previousServer: "https://old-cpa.example.internal",
      currentServer: "https://new-cpa.example.internal",
      messages: 4,
      images: 2,
      truncate: 3,
    })),
    regenerate: vi.fn(async (_cmd: Command): Promise<Decision> => ({
      epoch,
      operationId: "",
      confirmationId: "cf-regen-default",
      previousServer: "",
      currentServer: "",
      messages: 0,
      images: 0,
      truncate: 1,
    })),
    continue: vi.fn(async (_cmd: Command): Promise<Decision> => ({
      epoch,
      operationId: "op-continue-default",
      confirmationId: "",
      previousServer: "",
      currentServer: "",
      messages: 0,
      images: 0,
      truncate: 0,
    })),
    confirm: vi.fn(
      async (
        _conversationId: string,
        _confirmationId: string,
      ): Promise<Decision> => ({
        epoch,
        operationId: "op-confirmed-1",
        confirmationId: "",
        previousServer: "",
        currentServer: "",
        messages: 0,
        images: 0,
        truncate: 0,
      }),
    ),
    stopGeneration: vi.fn(
      async (_epoch: string, _operationId: string): Promise<void> => {},
    ),
    getSnapshot: vi.fn(async () => currentSnap),
  };

  const emitChatEvent = (event: ChatEvent) => {
    if (event.kind === "snapshot") {
      currentSnap = event;
    }
    for (const entry of chatListeners) {
      entry.onEvent(event);
    }
  };

  const closeChatStreamFromServer = () => {
    for (const entry of chatListeners) {
      entry.onDone?.();
    }
  };

  const chatPort: ChatBridgePort = {
    isAvailable: () => true,
    createConversation: (ws, sp) => spies.createConversation(ws, sp),
    listSummaries: () => spies.listSummaries(),
    readConversation: (id) => spies.readConversation(id),
    rename: (sc, title) => spies.rename(sc, title),
    updateConversationSettings: async (sc, systemPrompt, webSearch) => {
      const found = convMap.get(sc.conversationId);
      if (!found) {
        throw new Error("notFound");
      }
      if (found.summary.version !== sc.version) {
        throw new Error("conflict");
      }
      const nextVersion = (BigInt(sc.version) + 1n).toString();
      found.systemPrompt = systemPrompt;
      found.summary = { ...found.summary, webSearch, version: nextVersion };
      return nextVersion;
    },
    setPinned: async (sc, pinned) => {
      const found = convMap.get(sc.conversationId);
      if (!found) throw new Error("notFound");
      const nextVersion = (BigInt(sc.version) + 1n).toString();
      found.summary = { ...found.summary, pinned, version: nextVersion };
      return nextVersion;
    },
    listFolders: async () => [],
    createFolder: async (name) => ({
      id: "folder-mock",
      name,
      sortOrder: "0",
      createdAt: "1795800000000",
      updatedAt: "1795800000000",
    }),
    renameFolder: async (id, name) => ({
      id,
      name,
      sortOrder: "0",
      createdAt: "1795800000000",
      updatedAt: "1795800000000",
    }),
    deleteFolder: async () => {},
    moveToFolder: async (sc, folderId) => {
      const found = convMap.get(sc.conversationId);
      if (!found) throw new Error("notFound");
      const nextVersion = (BigInt(sc.version) + 1n).toString();
      found.summary = { ...found.summary, folderId, version: nextVersion };
      return nextVersion;
    },
    setWebSearch: async (sc, webSearch) => {
      const found = convMap.get(sc.conversationId);
      if (!found) throw new Error("notFound");
      const nextVersion = (BigInt(sc.version) + 1n).toString();
      found.summary = { ...found.summary, webSearch, version: nextVersion };
      return nextVersion;
    },
    selectReplyVersion: async (sc) => sc.version,
    readReplyVersion: async () => {
      throw new Error("notFound");
    },
    pickImages: async () => ({ accepted: [], rejected: [] }),
    getMessageImageThumbnails: async () => [],
    exportConversation: async () => ({ status: "saved" }),
    delete: (sc) => spies.delete(sc),
    searchConversations: (q) => spies.searchConversations(q),
    getLibrary: () => spies.getLibrary(),
    updateLibrary: (lib) => spies.updateLibrary(lib),
    getInferenceState: () => spies.getInferenceState(),
    discoverInferenceKeys: () => spies.discoverInferenceKeys(),
    selectInferenceKey: (opt) => spies.selectInferenceKey(opt),
    refreshModels: () => spies.refreshModels(),
    selectModel: (m, e) => spies.selectModel(m, e),
    send: (cmd) => spies.send(cmd),
    editAndResend: (cmd) => spies.editAndResend(cmd),
    regenerate: (cmd) => spies.regenerate(cmd),
    continue: (cmd) => spies.continue(cmd),
    confirm: (cid, token) => spies.confirm(cid, token),
    stopGeneration: (ep, op) => spies.stopGeneration(ep, op),
    getSnapshot: () => spies.getSnapshot(),
    watch(onEvent, onDone) {
      const entry = { onEvent, onDone };
      chatListeners.add(entry);
      queueMicrotask(() => {
        if (chatListeners.has(entry)) {
          entry.onEvent(currentSnap);
        }
      });
      return () => {
        chatListeners.delete(entry);
        chatWatchClosed += 1;
      };
    },
  };

  const client: WorkspaceBridgeClient = {
    connection: {
      isAvailable: () => true,
      getSnapshot: async () => connectedSnapshot,
      promptManagementKey: async () => ({
        cancelled: true,
        handleId: "",
        hint: "",
      }),
      connect: async () => ({
        epoch,
        operationId: "op-conn",
        intentId: "op-conn",
      }),
      cancelConnect: async () => {},
      forgetConnection: async () => {},
      restoreSaved: async () => connectedSnapshot,
      watch(onEvent) {
        queueMicrotask(() =>
          onEvent({
            version: 1,
            epoch,
            operationId: "",
            seq: "1",
            kind: "snapshot",
            payload: connectedSnapshot,
          }),
        );
        return () => {};
      },
    },
    quota: {
      isAvailable: () => true,
      getSnapshot: async () => ({
        epoch,
        seq: "1",
        loaded: true,
        accounts: [],
        operation: {
          operationId: "",
          phase: "completed",
          busy: false,
          planned: 0,
          processed: 0,
          succeeded: 0,
          failed: 0,
          skipped: 0,
        },
        capabilityWarning: null,
        lastError: null,
      }),
      refreshAll: async () => ({ epoch, operationId: "op-q" }),
      refreshAccount: async () => ({ epoch, operationId: "op-q-1" }),
      cancelRefresh: async () => {},
      getAccountDetail: async () => {
        throw new Error("accountNotFound");
      },
      getDiagnostics: async () => ({ epoch, accounts: [] }),
      watch() {
        return () => {};
      },
    },
    chat: chatPort,
  };

  return {
    client,
    emitChatEvent,
    closeChatStreamFromServer,
    chatWatchCloseCount: () => chatWatchClosed,
    setConversationData: (conv) => {
      convMap.set(conv.summary.id, conv);
      if (!summaryOrder.includes(conv.summary.id)) {
        summaryOrder.unshift(conv.summary.id);
      }
    },
    setInferenceData: (inf) => {
      currentInference = inf;
    },
    setSnapshotData: (snap) => {
      currentSnap = snap;
    },
    spies,
  };
}

describe("WP-15 Desktop AI Chat Workspace: Real ChatService Bridge, Safety & Invariants (INV-019..025, INV-033..035)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useCapStore.getState().resetCapForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
  });

  it("mounts with read-only getInferenceState (zero auto-discovery), closes watch Channel on unmount, and manages conversation create / search / rename / secondary-confirm delete", async () => {
    const convA: ChatConversation = {
      systemPrompt: "",
      summary: makeSummary({
        id: "conv-alpha",
        version: "2",
        title: "Go 并发协调器设计",
        messageCount: "2",
      }),
      messages: [
        makeMessage({
          id: "m-u-1",
          seq: "0",
          role: "user",
          text: "分析三级信号量限流设计",
        }),
        makeMessage({
          id: "m-a-1",
          seq: "1",
          role: "assistant",
          modelId: "previous-model",
          text: "管理协调器上限固定为 3 个并发许可。",
        }),
      ],
    };
    const convB: ChatConversation = {
      systemPrompt: "",
      summary: makeSummary({
        id: "conv-beta",
        version: "1",
        title: "SQLite 离线全文检索",
        messageCount: "1",
      }),
      messages: [
        makeMessage({
          id: "m-u-b1",
          seq: "0",
          role: "user",
          text: "验证 FTS5 搜索行为",
        }),
      ],
    };

    const harness = createMockChatHarness({
      initialConversations: [convA, convB],
      initialInference: {
        epoch: "300",
        credentialRevision: "1",
        bound: true,
        options: [],
        models: [{ id: "claude-sonnet-4-20250514", owned_by: "anthropic", contextWindow: 0 }],
        modelId: "claude-sonnet-4-20250514",
        effort: "automatic",
      },
    });
    setWorkspaceBridgeClient(harness.client);

    const { unmount } = render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("chat");
    });

    await waitFor(() => {
      expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
      expect(
        screen.getByTestId("chat-summary-item-conv-alpha"),
      ).toBeInTheDocument();
    });

    // Mount called getInferenceState, NEVER discoverInferenceKeys or refreshModels!
    expect(harness.spies.getInferenceState).toHaveBeenCalled();
    expect(harness.spies.discoverInferenceKeys).toHaveBeenCalledTimes(0);
    expect(harness.spies.refreshModels).toHaveBeenCalledTimes(0);

    // 1. 新建 opens an unsaved draft (empty state, C9); Core is called only on the first send,
    //    with webSearch=true & the custom systemPrompt from the settings pills.
    await waitFor(() => {
      expect(screen.getByTestId("chat-message-m-a-1")).toBeInTheDocument();
    });
    fireEvent.click(screen.getByTestId("chat-create-conversation-btn"));
    await screen.findByTestId("chat-empty-state");
    expect(useChatStore.getState().inferenceState.modelId).toBe("claude-sonnet-4-20250514");
    expect(harness.spies.createConversation).toHaveBeenCalledTimes(0);

    fireEvent.click(screen.getByTestId("chat-new-websearch-switch"));
    fireEvent.click(screen.getByTestId("chat-new-system-prompt-btn"));
    fireEvent.change(await screen.findByTestId("chat-new-system-prompt-input"), {
      target: { value: "仅用严谨中文要点输出" },
    });
    fireEvent.click(screen.getByTestId("chat-new-system-prompt-done"));
    expect(harness.spies.createConversation).toHaveBeenCalledTimes(0);

    fireEvent.change(screen.getByLabelText("对话消息输入框"), {
      target: { value: "开始新的设计讨论" },
    });
    fireEvent.click(screen.getByTestId("chat-send-message-btn"));

    await waitFor(() => {
      expect(harness.spies.createConversation).toHaveBeenCalledWith(
        true,
        "仅用严谨中文要点输出",
      );
      expect(harness.spies.send).toHaveBeenCalledWith({
        scope: { conversationId: "conv-created-1", version: "1" },
        messageId: "",
        text: "开始新的设计讨论",
      });
      expect(
        screen.getByTestId("chat-active-websearch-badge"),
      ).toBeInTheDocument();
    });
    expect(
      harness.spies.createConversation.mock.invocationCallOrder[0]!,
    ).toBeLessThan(harness.spies.send.mock.invocationCallOrder[0]!);

    // 2. Search conversations via searchConversations(query) behind the 搜索 button
    fireEvent.click(screen.getByTestId("chat-search-toggle-btn"));
    const searchInput = screen.getByTestId("chat-conversation-search");
    fireEvent.change(searchInput, { target: { value: "FTS5" } });

    await waitFor(() => {
      expect(harness.spies.searchConversations).toHaveBeenCalledWith("FTS5");
      expect(
        screen.getByTestId("chat-summary-item-conv-beta"),
      ).toBeInTheDocument();
      expect(screen.queryByTestId("chat-summary-item-conv-alpha")).toBeNull();
    });

    // Clear search -> full list restored
    fireEvent.click(screen.getByTestId("chat-clear-search-btn"));
    await waitFor(() => {
      expect(
        screen.getByTestId("chat-summary-item-conv-alpha"),
      ).toBeInTheDocument();
    });
    await act(async () => { await useChatStore.getState().selectConversation("conv-alpha"); });
    expect(useChatStore.getState().messagesById["m-a-1"]?.modelId).toBe("previous-model");
    expect(useChatStore.getState().inferenceState.modelId).toBe("claude-sonnet-4-20250514");
    expect(harness.spies.selectModel).not.toHaveBeenCalled();

    // 3. Rename (row ⋯ menu, inline input) with exact Scope { conversationId, version }
    fireEvent.keyDown(screen.getByTestId("chat-row-more-btn-conv-alpha"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-rename-btn-conv-alpha"));
    const renameInput = await screen.findByTestId("chat-rename-input");
    fireEvent.change(renameInput, {
      target: { value: "三级限流与协调器定稿" },
    });
    fireEvent.click(screen.getByTestId("chat-rename-save-btn"));

    await waitFor(() => {
      expect(harness.spies.rename).toHaveBeenCalledWith(
        { conversationId: "conv-alpha", version: "2" },
        "三级限流与协调器定稿",
      );
      expect(screen.getByTestId("chat-summary-item-conv-alpha")).toHaveTextContent(
        "三级限流与协调器定稿",
      );
    });

    // 4. Delete requires secondary confirmation (choosing 删除 alone MUST NOT delete!)
    //    First via the right-click context menu …
    fireEvent.contextMenu(screen.getByTestId("chat-summary-item-conv-beta"));
    fireEvent.click(await screen.findByTestId("chat-ctx-delete-conv-beta"));
    const deleteDialog = await screen.findByTestId("chat-delete-confirm-dialog");
    expect(deleteDialog).toHaveTextContent("SQLite 离线全文检索");
    expect(harness.spies.delete).toHaveBeenCalledTimes(0);

    // Cancel first -> still zero delete calls
    fireEvent.click(screen.getByTestId("chat-delete-cancel-btn"));
    expect(harness.spies.delete).toHaveBeenCalledTimes(0);
    expect(
      screen.getByTestId("chat-summary-item-conv-beta"),
    ).toBeInTheDocument();

    // … then via the hover ⋯ menu, and confirm delete -> passes exact Scope
    fireEvent.keyDown(screen.getByTestId("chat-row-more-btn-conv-beta"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-delete-btn-conv-beta"));
    expect(harness.spies.delete).toHaveBeenCalledTimes(0);
    fireEvent.click(await screen.findByTestId("chat-delete-confirm-btn"));

    await waitFor(() => {
      expect(harness.spies.delete).toHaveBeenCalledWith({
        conversationId: "conv-beta",
        version: "1",
      });
      expect(screen.queryByTestId("chat-summary-item-conv-beta")).toBeNull();
    });

    // Unmounting closes ChatService.watch Channel cleanly
    unmount();
    expect(harness.chatWatchCloseCount()).toBeGreaterThanOrEqual(1);
  });

  it("shows restoration, then adopts the restored non-first model without renderer discovery or catalog requests", async () => {
    const recovering: InferenceState = { ...useChatStore.getState().inferenceState, epoch: "300", status: "restoring", stateVersion: "1" };
    const h = createMockChatHarness({ initialInference: recovering });
    setWorkspaceBridgeClient(h.client);
    render(<ChatWorkspace />);
    await screen.findByText(/正在恢复连接、对话调用密钥和模型目录/);
    expect(screen.queryByTestId("chat-inference-setup-card")).toBeNull();
    h.setInferenceData({ ...recovering, status: "ready", stateVersion: "3", credentialRevision: "1", bound: true,
      models: ["first", "second"].map((id) => ({ id, owned_by: "", contextWindow: 0 })), modelId: "second", effort: "high" });
    act(() => h.emitChatEvent({ version: "1", epoch: "300", operationId: "stream-chat-1", kind: "snapshot", seq: "10", payload: [], inferenceVersion: "3" }));
    await waitFor(() => expect(screen.getByTestId("chat-model-picker-trigger")).toHaveTextContent("second"));
    expect(h.spies.discoverInferenceKeys).not.toHaveBeenCalled();
    expect(h.spies.refreshModels).not.toHaveBeenCalled();
    expect(h.spies.selectModel).not.toHaveBeenCalled();
  });

  it("ignores late inference snapshots after a key or connection change and never fabricates a model", async () => {
    const h = createMockChatHarness();
    setWorkspaceBridgeClient(h.client);
    const store = useChatStore.getState();
    const old: InferenceState = { ...store.inferenceState, bound: true, epoch: "300", credentialRevision: "1", stateVersion: "4", modelId: "A" };
    h.setInferenceData(old);
    await store.refreshInferenceState();
    const newer = { ...old, credentialRevision: "2", stateVersion: "9", modelId: "B" };
    let finish!: (v: InferenceState) => void;
    h.spies.getInferenceState.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    const late = store.refreshInferenceState();
    h.setInferenceData(newer);
    await store.refreshInferenceState();
    finish(old);
    expect(await late).toBeNull();
    expect(useChatStore.getState().inferenceState.modelId).toBe("B");

    h.spies.refreshModels.mockResolvedValueOnce([{ id: "first", owned_by: "", contextWindow: 0 }]);
    h.spies.getInferenceState.mockRejectedValueOnce(new Error("unavailable"));
    expect(await store.refreshModels()).toBeNull();
    expect(useChatStore.getState().inferenceState).toMatchObject({ status: "unsynced", modelId: "" });
    expect(h.spies.selectModel).not.toHaveBeenCalled();

    let complete!: (models: Model[]) => void;
    h.spies.refreshModels.mockImplementationOnce(() => new Promise((resolve) => { complete = resolve; }));
    const oldCatalog = store.refreshModels();
    store.syncConnectionState("301", "3", "connected");
    h.setInferenceData({ ...newer, epoch: "301", modelId: "C" });
    await store.refreshInferenceState();
    complete([{ id: "first", owned_by: "", contextWindow: 0 }]);
    expect(await oldCatalog).toBeNull();
    expect(useChatStore.getState().inferenceState.modelId).toBe("C");
  });

  it("discovers multi-option inference keys showing ONLY redacted hints, submits ONLY opaque optionId, refreshes models, and switches model & all 7 reasoning effort tiers (INV-019/021)", async () => {
    const harness = createMockChatHarness();
    setWorkspaceBridgeClient(harness.client);

    render(<ChatWorkspace />);

    // Unbound: guided setup card in the message area; the model trigger points at it.
    const setupCard = await screen.findByTestId("chat-inference-setup-card");
    expect(screen.getByTestId("chat-model-picker-trigger")).toHaveTextContent(
      "选择对话调用密钥",
    );
    expect(document.querySelector('input[type="password"]')).toBeNull();
    // Step 1 runs only on explicit click (zero auto-discovery on mount).
    expect(harness.spies.discoverInferenceKeys).toHaveBeenCalledTimes(0);

    fireEvent.click(within(setupCard).getByTestId("chat-discover-keys-btn"));

    // Step 2: options render ONLY the redacted hints.
    const keyOptions = await screen.findByTestId("chat-key-options");
    expect(
      within(keyOptions)
        .getAllByRole("radio")
        .map((el) => el.closest("label")?.textContent),
    ).toEqual(["sk-proj-•••89a1", "sk-proj-•••44f2"]);
    expect(keyOptions).not.toHaveTextContent("opt-opaque");

    // Binding loads the catalog; Core owns the selection, not the setup card.
    fireEvent.click(screen.getByTestId("chat-key-option-opt-opaque-beta"));
    fireEvent.click(screen.getByTestId("chat-bind-key-btn"));

    await waitFor(() => {
      expect(harness.spies.selectInferenceKey).toHaveBeenCalledTimes(1);
      expect(harness.spies.selectInferenceKey).toHaveBeenCalledWith(
        "opt-opaque-beta",
      );
      expect(harness.spies.refreshModels).toHaveBeenCalledTimes(1);
      expect(harness.spies.selectModel).not.toHaveBeenCalled();
      expect(screen.queryByTestId("chat-inference-setup-card")).toBeNull();
      expect(screen.getByTestId("chat-model-picker-trigger")).toHaveTextContent(
        "claude-sonnet-4-20250514",
      );
    });

    // Model picker: grouped by owned_by, selecting calls selectModel(modelId, currentEffort).
    fireEvent.click(screen.getByTestId("chat-model-picker-trigger"));
    const anthropicGroup = await screen.findByRole("group", { name: "anthropic" });
    expect(
      within(anthropicGroup).getByTestId("chat-model-option-claude-sonnet-4-20250514"),
    ).toHaveTextContent("64000");
    expect(screen.getByRole("group", { name: "openai" })).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("chat-model-option-gpt-5-codex"));
    await waitFor(() => {
      expect(harness.spies.selectModel).toHaveBeenLastCalledWith(
        "gpt-5-codex",
        "automatic",
      );
      expect(screen.getByTestId("chat-model-picker-trigger")).toHaveTextContent(
        "gpt-5-codex",
      );
    });

    // Composer effort picker lists all 7 tiers and calls selectModel(modelId, effort).
    const effortTrigger = screen.getByTestId("chat-effort-picker-trigger");
    expect(effortTrigger).toHaveTextContent("思考：自动");
    fireEvent.keyDown(effortTrigger, { key: "Enter" });
    const effortValues = (await screen.findAllByRole("menuitemradio")).map((el) =>
      el.getAttribute("data-testid")?.replace("chat-effort-option-", ""),
    );
    expect(effortValues).toEqual([
      "automatic",
      "off",
      "low",
      "medium",
      "high",
      "xhigh",
      "max",
    ]);

    fireEvent.click(screen.getByTestId("chat-effort-option-xhigh"));
    await waitFor(() => {
      expect(harness.spies.selectModel).toHaveBeenLastCalledWith(
        "gpt-5-codex",
        "xhigh",
      );
      expect(screen.getByTestId("chat-effort-picker-trigger")).toHaveTextContent(
        "思考：超高",
      );
    });
  });

  it("enforces zero mutation before cross-server + edit truncation confirmation, displays origin/destination/counts/truncate, and submits ONLY original confirmationId (INV-019/022)", async () => {
    const initialConv: ChatConversation = {
      systemPrompt: "",
      summary: makeSummary({
        id: "conv-cross",
        version: "4",
        title: "跨服与截断确认测试",
        server: "https://old-cpa.example.internal",
        messageCount: "4",
      }),
      messages: [
        makeMessage({
          id: "msg-1",
          seq: "0",
          role: "user",
          text: "第一轮历史问题",
          imageCount: 1,
        }),
        makeMessage({
          id: "msg-2",
          seq: "1",
          role: "assistant",
          text: "第一轮历史回答",
        }),
        makeMessage({
          id: "msg-3",
          seq: "2",
          role: "user",
          text: "第二轮待编辑问题",
          imageCount: 1,
        }),
        makeMessage({
          id: "msg-4",
          seq: "3",
          role: "assistant",
          text: "第二轮将被截断的旧回答",
        }),
      ],
    };

    const harness = createMockChatHarness({
      epoch: "300",
      initialConversations: [initialConv],
      initialInference: {
        epoch: "300",
        credentialRevision: "2",
        bound: true,
        options: [],
        models: [{ id: "claude-sonnet-4-20250514", owned_by: "anthropic", contextWindow: 0 }],
        modelId: "claude-sonnet-4-20250514",
        effort: "high",
      },
    });

    harness.spies.editAndResend.mockResolvedValueOnce({
      epoch: "300",
      operationId: "",
      confirmationId: "cf-token-cross-8899",
      previousServer: "https://old-cpa.example.internal",
      currentServer: "https://new-cpa.example.internal",
      messages: 4,
      images: 2,
      truncate: 2,
    });

    harness.spies.confirm.mockImplementationOnce(
      async (conversationId, confirmationId) => {
        // Backend commits truncation & new streaming placeholder ONLY upon confirm()!
        harness.setConversationData({
          systemPrompt: "",
          summary: makeSummary({
            id: conversationId,
            version: "5",
            title: "跨服与截断确认测试",
            server: "https://new-cpa.example.internal",
            messageCount: "4",
            lastState: "streaming",
          }),
          messages: [
            initialConv.messages[0]!,
            initialConv.messages[1]!,
            makeMessage({
              id: "msg-3",
              seq: "2",
              role: "user",
              text: "第二轮修改后的新问题",
              imageCount: 1,
            }),
            makeMessage({
              id: "msg-5-stream",
              seq: "3",
              role: "assistant",
              state: "streaming",
              text: "",
            }),
          ],
        });
        return {
          epoch: "300",
          operationId: `op-after-${confirmationId}`,
          confirmationId: "",
          previousServer: "",
          currentServer: "",
          messages: 0,
          images: 0,
          truncate: 0,
        };
      },
    );

    setWorkspaceBridgeClient(harness.client);
    render(<ChatWorkspace />);

    await waitFor(() => {
      expect(screen.getByTestId("chat-message-msg-4")).toHaveTextContent(
        "第二轮将被截断的旧回答",
      );
    });

    // Trigger inline edit on msg-3
    fireEvent.click(screen.getByTestId("chat-edit-btn-msg-3"));
    const editBox = screen.getByTestId("chat-edit-textarea-msg-3");
    fireEvent.change(editBox, {
      target: { value: "第二轮修改后的新问题" },
    });
    fireEvent.click(screen.getByTestId("chat-edit-submit-msg-3"));

    // Confirmation dialog appears; ZERO local truncation or mutation has occurred yet!
    const confirmModal = await screen.findByTestId("chat-confirmation-dialog");
    expect(harness.spies.editAndResend).toHaveBeenCalledWith({
      scope: { conversationId: "conv-cross", version: "4" },
      messageId: "msg-3",
      text: "第二轮修改后的新问题",
    });
    expect(harness.spies.confirm).toHaveBeenCalledTimes(0);

    // Tail message msg-4 is STILL untouched in the DOM before confirmation!
    expect(screen.getByTestId("chat-message-msg-3")).toHaveTextContent(
      "第二轮待编辑问题",
    );
    expect(screen.getByTestId("chat-message-msg-4")).toHaveTextContent(
      "第二轮将被截断的旧回答",
    );

    // Verify cross-server & truncation details in modal
    expect(within(confirmModal).getByTestId("confirm-previous-server")).toHaveTextContent(
      "https://old-cpa.example.internal",
    );
    expect(within(confirmModal).getByTestId("confirm-current-server")).toHaveTextContent(
      "https://new-cpa.example.internal",
    );
    expect(within(confirmModal).getByTestId("confirm-message-count")).toHaveTextContent(
      "4 条消息",
    );
    expect(within(confirmModal).getByTestId("confirm-image-count")).toHaveTextContent(
      "2 张图片",
    );
    expect(within(confirmModal).getByTestId("confirm-truncate-count")).toHaveTextContent(
      "删除末尾 2 条消息",
    );

    // Click Confirm -> submits ONLY ("conv-cross", "cf-token-cross-8899"), never re-calls editAndResend!
    fireEvent.click(screen.getByTestId("chat-confirm-accept-btn"));

    await waitFor(() => {
      expect(harness.spies.confirm).toHaveBeenCalledTimes(1);
      expect(harness.spies.confirm).toHaveBeenCalledWith(
        "conv-cross",
        "cf-token-cross-8899",
      );
      expect(harness.spies.editAndResend).toHaveBeenCalledTimes(1);
      expect(screen.queryByTestId("chat-message-msg-4")).toBeNull();
      expect(screen.getByTestId("chat-message-msg-3")).toHaveTextContent(
        "第二轮修改后的新问题",
      );
    });
  });

  it("replaces streaming snapshots without accumulation, isolates static message slices, protects upward scroll, passes exact (epoch, operationId) to stopGeneration, surfaces continuationAddedNothing + attempts + web search states, and recovers from seq gap / disconnect with zero resend (INV-020..023, INV-033)", async () => {
    const convStream: ChatConversation = {
      systemPrompt: "",
      summary: makeSummary({
        id: "conv-stream",
        version: "3",
        title: "流式与续写验证",
        webSearch: true,
        messageCount: "3",
        lastState: "streaming",
      }),
      messages: [
        makeMessage({
          id: "hist-u-1",
          seq: "0",
          role: "user",
          text: "历史静态用户消息（流式期间不应重绘）",
        }),
        makeMessage({
          id: "hist-a-1",
          seq: "1",
          role: "assistant",
          text: "历史静态助手回复",
          searchStatus: "searchCompleted",
          searchQuery: "Go SQLite WAL",
          sources: [
            {
              title: "SQLite Write-Ahead Logging 官方文档",
              url: "https://sqlite.org/wal.html",
              snippet: "WAL provides more concurrency as readers do not block writers.",
            },
          ],
          resolution: "high",
          attempts: [
            {
              id: "att-hist-1",
              model: "claude-sonnet-4-20250514",
              protocol: "anthropicMessages",
              requested: "xhigh",
              applied: "",
              omitted: false,
              state: "failed",
              failure: "requestRejected",
              status: 422,
              skipped: false,
              usage: makeCounts(),
              createdAt: "1795800000000",
              completedAt: "1795800001000",
            },
            {
              id: "att-hist-2",
              model: "claude-sonnet-4-20250514",
              protocol: "anthropicMessages",
              requested: "xhigh",
              applied: "high",
              omitted: false,
              state: "completed",
              failure: "",
              status: 0,
              skipped: true,
              usage: makeCounts({
                input: "120",
                output: "80",
                reasoning: "40",
                total: "240",
                cacheRead: "60",
                cacheWrite: "10",
              }),
              createdAt: "1795800001000",
              completedAt: "1795800002000",
            },
          ],
          usage: makeCounts({
            input: "120",
            output: "80",
            reasoning: "40",
            total: "240",
            cacheRead: "60",
            cacheWrite: "10",
          }),
        }),
        makeMessage({
          id: "live-a-2",
          seq: "2",
          role: "assistant",
          state: "streaming",
          text: "",
          searchStatus: "searchFailed",
        }),
      ],
    };

    const harness = createMockChatHarness({
      epoch: "300",
      initialConversations: [convStream],
      initialInference: {
        epoch: "300",
        credentialRevision: "1",
        bound: true,
        options: [],
        models: [{ id: "claude-sonnet-4-20250514", owned_by: "anthropic", contextWindow: 0 }],
        modelId: "claude-sonnet-4-20250514",
        effort: "xhigh",
      },
    });
    harness.setSnapshotData({
      version: "1",
      epoch: "300",
      operationId: "stream-chat-1",
      seq: "1",
      kind: "snapshot",
      payload: [
        {
          conversationId: "conv-stream",
          messageId: "live-a-2",
          operationId: "op-gen-live-77",
          epoch: "300",
          version: "3",
          text: "第一帧快照正文 ALPHA",
          reasoning: "第一帧思考草稿 ONE",
          usage: makeCounts({
            input: "50",
            output: "10",
            reasoning: "5",
            total: "65",
          }),
          steps: [],
        },
      ],
    });

    setWorkspaceBridgeClient(harness.client);
    render(<ChatWorkspace />);

    const staticUserRow = await screen.findByTestId("chat-message-hist-u-1");
    const liveRow = await screen.findByTestId("chat-message-live-a-2");
    expect(staticUserRow.getAttribute("data-render-count")).toBe("1");
    expect(liveRow).toHaveTextContent("第一帧快照正文 ALPHA");

    // Verify searchCompleted safe citation card on hist-a-1 (no external <a href>, plain text + copy button)
    const completedSearch = screen.getByTestId("chat-search-status-hist-a-1");
    expect(completedSearch).toHaveAttribute(
      "data-search-status",
      "searchCompleted",
    );
    expect(completedSearch.querySelector("a[href]")).toBeNull();
    expect(
      screen.getByTestId("chat-web-source-hist-a-1-0"),
    ).toHaveTextContent("SQLite Write-Ahead Logging 官方文档");

    // Verify searchFailed degraded notice on live-a-2
    expect(screen.getByTestId("chat-search-status-live-a-2")).toHaveAttribute(
      "data-search-status",
      "searchFailed",
    );
    expect(screen.getByTestId("chat-search-status-live-a-2")).toHaveTextContent(
      "退化为无联网搜索回答",
    );

    // Verify effort fallback badge & collapsible historical attempts on hist-a-1
    expect(
      screen.getByTestId("chat-effort-resolution-hist-a-1"),
    ).toHaveTextContent(
      "已自动切换为高思考强度 · 档位已降级（请求 超高强度 → 实际 高强度）",
    );
    fireEvent.keyDown(screen.getByTestId("chat-message-more-btn-hist-a-1"), {
      key: "Enter",
    });
    fireEvent.click(await screen.findByTestId("chat-attempts-toggle-hist-a-1"));
    const attemptsPanel = await screen.findByTestId("chat-attempts-panel-hist-a-1");
    expect(attemptsPanel).toHaveTextContent("状态码 422");
    expect(attemptsPanel).toHaveTextContent("失败");
    expect(attemptsPanel).toHaveTextContent("成功");
    expect(attemptsPanel).not.toHaveTextContent("HTTP");
    expect(attemptsPanel).toHaveTextContent("部分超长数据块已省略");
    expect(screen.getByTestId("usage-cache-read-hist-a-1")).toHaveTextContent(
      "60",
    );

    // Simulate user scrolling UPWARD before next streaming frame
    const viewport = screen.getByTestId("chat-scroll-viewport");
    Object.defineProperty(viewport, "scrollHeight", {
      value: 1800,
      configurable: true,
    });
    Object.defineProperty(viewport, "clientHeight", {
      value: 420,
      configurable: true,
    });
    Object.defineProperty(viewport, "scrollTop", {
      value: 150,
      writable: true,
      configurable: true,
    });
    fireEvent.scroll(viewport);
    expect(screen.getByTestId("chat-jump-to-bottom")).toBeInTheDocument();

    // Emit frame seq=2 with REPLACED text, reasoning, and exact UInt64.max usage!
    // Also inject stale epoch (299) and duplicate seq (2) to verify BigInt guard!
    act(() => {
      harness.emitChatEvent({
        version: "1",
        epoch: "300",
        operationId: "stream-chat-1",
        seq: "2",
        kind: "snapshot",
        payload: [
          {
            conversationId: "conv-stream",
            messageId: "live-a-2",
            operationId: "op-gen-live-77",
            epoch: "300",
            version: "3",
            text: "第二帧全量替换正文 BETA",
            reasoning: "第二帧替换思考 TWO",
            usage: makeCounts({
              input: "50",
              output: "28",
              reasoning: "12",
              total: "18446744073709551615",
              cacheRead: "9",
              cacheWrite: "3",
            }),
            steps: [],
          },
        ],
      });

      // Stale epoch & duplicate seq must be dropped cleanly
      harness.emitChatEvent({
        version: "1",
        epoch: "299",
        operationId: "stream-chat-1",
        seq: "99",
        kind: "snapshot",
        payload: [],
      });
      harness.emitChatEvent({
        version: "1",
        epoch: "300",
        operationId: "stream-chat-1",
        seq: "2",
        kind: "snapshot",
        payload: [],
      });
    });

    // 1) Whole-snapshot replacement verified (ZERO "ALPHA第二帧..." concatenation!)
    expect(liveRow).toHaveTextContent("第二帧全量替换正文 BETA");
    expect(liveRow).not.toHaveTextContent("ALPHA");
    expect(screen.getByTestId("chat-usage-summary-live-a-2")).toHaveTextContent(
      "输入 50 · 输出 28 · 思考 12 · 合计 18446744073709551615",
    );

    // 2) Historical static message slice NEVER re-rendered!
    expect(staticUserRow.getAttribute("data-render-count")).toBe("1");

    // 3) Upward scroll position was preserved (NOT hijacked to 1800!)
    expect(viewport.scrollTop).toBe(150);

    // 4) Stop generation passes exact (epoch="300", operationId="op-gen-live-77")
    fireEvent.click(screen.getByTestId("chat-stop-generation-btn"));
    await waitFor(() => {
      expect(harness.spies.stopGeneration).toHaveBeenCalledTimes(1);
      expect(harness.spies.stopGeneration).toHaveBeenCalledWith(
        "300",
        "op-gen-live-77",
      );
    });

    // Simulate backend finishing generation as `stopped` (live payload becomes empty on seq=3)
    harness.setConversationData({
      systemPrompt: "",
      summary: { ...convStream.summary, version: "4", lastState: "stopped" },
      messages: [
        convStream.messages[0]!,
        convStream.messages[1]!,
        makeMessage({
          id: "live-a-2",
          seq: "2",
          role: "assistant",
          state: "stopped",
          text: "第二帧全量替换正文 BETA",
          searchStatus: "searchNotConfigured",
          usage: makeCounts({ input: "50", output: "28", total: "78" }),
        }),
      ],
    });
    act(() => {
      harness.emitChatEvent({
        version: "1",
        epoch: "300",
        operationId: "stream-chat-1",
        seq: "3",
        kind: "snapshot",
        payload: [],
      });
    });

    // Tail stopped message shows `searchNotConfigured` notice AND `继续生成` button (non-tail hist-a-1 does NOT)
    const continueBtn = await screen.findByTestId("chat-continue-btn-live-a-2");
    expect(screen.queryByTestId("chat-continue-btn-hist-a-1")).toBeNull();
    expect(screen.getByTestId("chat-search-status-live-a-2")).toHaveAttribute(
      "data-search-status",
      "searchNotConfigured",
    );

    // 5) Trigger Continue -> finishes with `continuationAddedNothing` failure
    harness.spies.continue.mockImplementationOnce(async () => {
      harness.setConversationData({
        systemPrompt: "",
        summary: { ...convStream.summary, version: "6", lastState: "failed" },
        messages: [
          convStream.messages[0]!,
          convStream.messages[1]!,
          makeMessage({
            id: "live-a-2",
            seq: "2",
            role: "assistant",
            state: "failed",
            failure: "continuationAddedNothing",
            resolution: "omitted",
            text: "第二帧全量替换正文 BETA",
            attempts: [
              {
                id: "att-cont-1",
                model: "claude-sonnet-4-20250514",
                protocol: "anthropicMessages",
                requested: "high",
                applied: "",
                omitted: true,
                state: "failed",
                failure: "continuationAddedNothing",
                status: 0,
                skipped: false,
                usage: makeCounts({ input: "90", output: "15", total: "105" }),
                createdAt: "1795800002000",
                completedAt: "1795800003000",
              },
            ],
            usage: makeCounts({ input: "140", output: "43", total: "183" }),
          }),
        ],
      });
      return {
        epoch: "300",
        operationId: "op-cont-99",
        confirmationId: "",
        previousServer: "",
        currentServer: "",
        messages: 0,
        images: 0,
        truncate: 0,
      };
    });

    fireEvent.click(continueBtn);

    await waitFor(() => {
      expect(harness.spies.continue).toHaveBeenCalledWith({
        scope: { conversationId: "conv-stream", version: "4" },
        messageId: "live-a-2",
        text: "",
      });
      const failureBanner = screen.getByTestId("chat-message-failure-live-a-2");
      expect(failureBanner).toHaveAttribute(
        "data-failure-kind",
        "continuationAddedNothing",
      );
      expect(failureBanner).toHaveTextContent("续写未产生新增内容");
      expect(
        screen.getByTestId("chat-effort-resolution-live-a-2"),
      ).toHaveTextContent("档位已省略");
    });

    // 6) Seq gap (seq 3 -> 10) and stream disconnect recover ONLY via listSummaries + readConversation + getSnapshot, ZERO model commands!
    const sendCallsBefore = harness.spies.send.mock.calls.length;
    const continueCallsBefore = harness.spies.continue.mock.calls.length;
    const regenCallsBefore = harness.spies.regenerate.mock.calls.length;
    const editCallsBefore = harness.spies.editAndResend.mock.calls.length;
    const confirmCallsBefore = harness.spies.confirm.mock.calls.length;
    const snapCallsBefore = harness.spies.getSnapshot.mock.calls.length;

    act(() => {
      harness.emitChatEvent({
        version: "1",
        epoch: "300",
        operationId: "stream-chat-1",
        seq: "10",
        kind: "snapshot",
        payload: [],
      });
    });

    await waitFor(() => {
      expect(harness.spies.getSnapshot.mock.calls.length).toBeGreaterThan(
        snapCallsBefore,
      );
    });

    act(() => {
      harness.closeChatStreamFromServer();
    });

    await waitFor(() => {
      expect(harness.spies.getSnapshot.mock.calls.length).toBeGreaterThan(
        snapCallsBefore + 1,
      );
    });

    expect(harness.spies.send).toHaveBeenCalledTimes(sendCallsBefore);
    expect(harness.spies.continue).toHaveBeenCalledTimes(continueCallsBefore);
    expect(harness.spies.regenerate).toHaveBeenCalledTimes(regenCallsBefore);
    expect(harness.spies.editAndResend).toHaveBeenCalledTimes(editCallsBefore);
    expect(harness.spies.confirm).toHaveBeenCalledTimes(confirmCallsBefore);
  });

  it("preserves unedited memories & skills on updateLibrary, exposes custom + 4 default / skills in composer, and enforces closed HTML source+copy safety boundary (ADR-006 / INV-024)", async () => {
    const harness = createMockChatHarness();
    setWorkspaceBridgeClient(harness.client);

    render(<App />);

    await waitFor(() => {
      expect(screen.getByTestId("chat-header-more-btn")).toBeInTheDocument();
    });

    // 1. ChatHeader ⋯ → 记忆与技能库 navigates to 设置 · 记忆与技能 (C15); edit globalRules +
    //    searchProvider + add 1 memory + add 1 skill while keeping existing items untouched
    fireEvent.keyDown(screen.getByTestId("chat-header-more-btn"), { key: "Enter" });
    fireEvent.click(await screen.findByTestId("chat-open-library-btn"));
    expect(useNavigationStore.getState().activeWorkspace).toBe("settings");
    expect(useNavigationStore.getState().settingsSection).toBe("library");
    const sheet = await screen.findByTestId("library-section");
    await waitFor(() => {
      expect(within(sheet).getByTestId("library-memory-content-0")).toHaveValue(
        "偏好使用 Go 1.27 与 TypeScript 严格模式",
      );
    });

    fireEvent.change(within(sheet).getByTestId("library-global-rules-input"), {
      target: { value: "更新后的全局规则：代码优先提供最小可复现示例。" },
    });
    fireEvent.change(
      within(sheet).getByTestId("library-search-provider-select"),
      {
        target: { value: "serpAPI" },
      },
    );

    fireEvent.change(within(sheet).getByTestId("library-new-memory-input"), {
      target: { value: "桌面窗口默认最小尺寸为 800x540" },
    });
    fireEvent.click(within(sheet).getByTestId("library-new-memory-pinned"));
    fireEvent.click(within(sheet).getByTestId("library-add-memory-btn"));

    fireEvent.change(within(sheet).getByTestId("library-new-skill-command"), {
      target: { value: "/Audit" },
    });
    fireEvent.change(within(sheet).getByTestId("library-new-skill-name"), {
      target: { value: "安全边界审计" },
    });
    fireEvent.change(within(sheet).getByTestId("library-new-skill-template"), {
      target: { value: "逐项核对凭据脱敏与外链拦截：" },
    });
    fireEvent.click(within(sheet).getByTestId("library-add-skill-btn"));

    fireEvent.click(within(sheet).getByTestId("library-save-btn"));

    await waitFor(() => {
      expect(harness.spies.updateLibrary).toHaveBeenCalledTimes(1);
    });

    const submittedLib = harness.spies.updateLibrary.mock.calls[0]![0];
    expect(submittedLib.globalRules).toBe(
      "更新后的全局规则：代码优先提供最小可复现示例。",
    );
    expect(submittedLib.searchProvider).toBe("serpAPI");
    expect(submittedLib.memoryEnabled).toBe(true);

    // Unedited memory item preserved byte-for-byte including id & createdAt!
    expect(submittedLib.memories).toHaveLength(2);
    expect(submittedLib.memories[0]).toEqual({
      id: "mem-existing-1",
      content: "偏好使用 Go 1.27 与 TypeScript 严格模式",
      pinned: true,
      enabled: true,
      createdAt: "1732800000000",
    });
    expect(submittedLib.memories[1]).toEqual({
      id: "",
      content: "桌面窗口默认最小尺寸为 800x540",
      pinned: true,
      enabled: true,
      createdAt: "",
    });

    // Unedited skill item preserved byte-for-byte + normalized new skill!
    expect(submittedLib.skills).toHaveLength(2);
    expect(submittedLib.skills[0]).toEqual({
      id: "sk-existing-1",
      command: "review",
      name: "架构走查",
      template: "请按边界与并发安全审查以下代码：",
      enabled: true,
    });
    expect(submittedLib.skills[1]).toEqual({
      id: "",
      command: "audit",
      name: "安全边界审计",
      template: "逐项核对凭据脱敏与外链拦截：",
      enabled: true,
    });

    // 2. Composer `/` suggestions include custom skills (/review, /audit) + 4 built-in defaults
    act(() => {
      useNavigationStore.getState().setWorkspace("chat");
    });
    const composerInput = screen.getByLabelText("对话消息输入框");
    fireEvent.change(composerInput, { target: { value: "/" } });
    const suggestionStrip = await screen.findByTestId("chat-skill-suggestions");
    expect(suggestionStrip).toHaveTextContent("/review");
    expect(suggestionStrip).toHaveTextContent("/audit");
    expect(suggestionStrip).toHaveTextContent("/translate");
    expect(suggestionStrip).toHaveTextContent("/summarize");
    expect(suggestionStrip).toHaveTextContent("/polish");
    expect(suggestionStrip).toHaveTextContent("/explain");

    // 3. Closed HTML code fence strictly renders source + copy ONLY (zero iframe / script / remote img)
    const writeTextSpy = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, {
      clipboard: { writeText: writeTextSpy },
    });

    const htmlPayload = [
      "下面是闭合的 HTML 片段与外链图测试：",
      "",
      "![tracker](https://evil.example.com/pixel.png)",
      "",
      "```html",
      '<div class="card"><script>window.__pwned = true;</script><iframe src="https://evil.example.com"></iframe></div>',
      "```",
    ].join("\n");

    const { container } = render(<OfflineMarkdown content={htmlPayload} />);
    expect(container.querySelector("iframe")).toBeNull();
    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector('img[src^="https://"]')).toBeNull();
    expect(screen.getByTestId("html-source-only-badge")).toHaveTextContent(
      "仅源码展示与复制",
    );
    expect(
      screen.getByTestId("html-preview-fallback-notice"),
    ).toHaveTextContent("不执行脚本或挂载网页预览");
    // The visible marker is a lock icon in the header (C10); still zero preview surface.
    expect(within(container).getByTestId("code-safety-lock")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("code-copy-button"));
    await waitFor(() => {
      expect(writeTextSpy).toHaveBeenCalledWith(
        '<div class="card"><script>window.__pwned = true;</script><iframe src="https://evil.example.com"></iframe></div>',
      );
    });
  });

  it("handles unique-key auto-bind, unknown-origin cross-server send, regenerate confirmation, and invalidates stale confirmations upon connection/key rotation (INV-019)", async () => {
    const unknownOriginConv: ChatConversation = {
      systemPrompt: "",
      summary: makeSummary({
        id: "conv-unknown-origin",
        version: "2",
        title: "未知来源导入对话",
        server: "",
        messageCount: "2",
      }),
      messages: [
        makeMessage({
          id: "u-0",
          seq: "0",
          role: "user",
          text: "导入的历史问题",
          imageCount: 1,
        }),
        makeMessage({
          id: "a-1",
          seq: "1",
          role: "assistant",
          text: "导入的历史回答",
        }),
      ],
    };

    const harness = createMockChatHarness({
      epoch: "300",
      initialConversations: [unknownOriginConv],
    });

    // Unique key auto-binds directly in discoverInferenceKeys()
    harness.spies.discoverInferenceKeys.mockImplementationOnce(async () => {
      harness.setInferenceData({
        epoch: "300",
        credentialRevision: "3",
        bound: true,
        options: [],
        models: [{ id: "gpt-5-codex", owned_by: "openai", contextWindow: 0 }],
        modelId: "gpt-5-codex",
        effort: "medium",
      });
      return { selected: true, options: [] };
    });

    // Send on unknown-origin conversation returns cross-server confirmation with empty previousServer
    harness.spies.send.mockResolvedValueOnce({
      epoch: "300",
      operationId: "",
      confirmationId: "cf-unknown-origin-1",
      previousServer: "",
      currentServer: "https://new-cpa.example.internal",
      messages: 2,
      images: 1,
      truncate: 0,
    });

    setWorkspaceBridgeClient(harness.client);
    render(<ChatWorkspace />);

    await waitFor(() => {
      expect(screen.getByTestId("chat-message-a-1")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTestId("chat-discover-keys-btn"));
    await waitFor(() => {
      expect(harness.spies.discoverInferenceKeys).toHaveBeenCalledTimes(1);
      expect(harness.spies.selectInferenceKey).toHaveBeenCalledTimes(0);
      // Auto-bound: the setup card closes after loading models and picking the first.
      expect(harness.spies.refreshModels).toHaveBeenCalledTimes(1);
      expect(screen.queryByTestId("chat-inference-setup-card")).toBeNull();
    });

    // Send new message -> triggers unknown-origin cross-server confirmation modal
    const input = screen.getByLabelText("对话消息输入框");
    fireEvent.change(input, { target: { value: "继续追问跨端导入上下文" } });
    fireEvent.click(screen.getByTestId("chat-send-message-btn"));

    const modal = await screen.findByTestId("chat-confirmation-dialog");
    expect(within(modal).getByTestId("confirm-previous-server")).toHaveTextContent(
      "未知来源服务",
    );
    expect(within(modal).getByTestId("confirm-current-server")).toHaveTextContent(
      "https://new-cpa.example.internal",
    );

    // Rotate connection epoch while modal is open -> stale confirmation is automatically cleared without calling confirm()!
    act(() => {
      useChatStore.getState().syncConnectionState("301", "1", "connected");
    });
    expect(screen.queryByTestId("chat-confirmation-dialog")).toBeNull();
    expect(harness.spies.confirm).toHaveBeenCalledTimes(0);

    // Regenerate on assistant message -> triggers truncate=1 confirmation, and if backend rejects stale confirmation, surfaces clean error
    harness.spies.regenerate.mockResolvedValueOnce({
      epoch: "301",
      operationId: "",
      confirmationId: "cf-regen-stale",
      previousServer: "",
      currentServer: "",
      messages: 0,
      images: 0,
      truncate: 1,
    });
    harness.spies.confirm.mockRejectedValueOnce(
      new Error("invalidConfirmation"),
    );

    fireEvent.click(screen.getByTestId("chat-regenerate-btn-a-1"));
    const regenModal = await screen.findByTestId("chat-confirmation-dialog");
    expect(
      within(regenModal).getByTestId("confirm-truncate-count"),
    ).toHaveTextContent("删除末尾 1 条消息");

    fireEvent.click(screen.getByTestId("chat-confirm-accept-btn"));
    await waitFor(() => {
      expect(screen.queryByTestId("chat-confirmation-dialog")).toBeNull();
      expect(screen.getByTestId("chat-action-error")).toHaveTextContent(
        "操作确认已失效",
      );
      // Original message a-1 was NEVER deleted because confirmation failed!
      expect(screen.getByTestId("chat-message-a-1")).toBeInTheDocument();
    });
  });
});
