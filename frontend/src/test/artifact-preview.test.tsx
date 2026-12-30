import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  Bounds,
  ChatConversation,
  ChatMessage,
  PreviewCapabilities,
  PreviewOpen,
  State as PreviewWireState,
} from "@/bindings/system";
import { scanClosedFences } from "@/components/markdown/fenced-blocks";
import { OfflineMarkdown } from "@/components/markdown/offline-markdown";
import { ChatWorkspace } from "@/features/chat/chat-workspace";
import { resetWorkspaceBridgeClient, setWorkspaceBridgeClient } from "@/lib/bridge-client";
import { findForbiddenUserTerms } from "@/lib/copy";
import { EMPTY_TOKEN_COUNTS, useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import {
  type PreviewBridgePort,
  type PreviewMode,
  type PreviewNetworkMode,
  type PreviewTheme,
  type PreviewViewport,
  clampPreviewDrawerWidth,
  resetPreviewBridgeClient,
  resolvePreviewDrawerMaxWidth,
  setPreviewBridgeClient,
  usePreviewStore,
} from "@/stores/preview-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

interface MockPreviewHarness {
  port: PreviewBridgePort;
  emitState: (state: PreviewWireState) => void;
  getWatchCloseCount: () => number;
  spies: {
    capabilities: ReturnType<typeof vi.fn<() => Promise<PreviewCapabilities>>>;
    getState: ReturnType<typeof vi.fn<() => Promise<PreviewWireState>>>;
    open: ReturnType<typeof vi.fn<(req: PreviewOpen) => Promise<PreviewWireState>>>;
    close: ReturnType<typeof vi.fn<() => Promise<void>>>;
    setDockedBounds: ReturnType<typeof vi.fn<(bounds: Bounds) => Promise<PreviewWireState>>>;
    setMode: ReturnType<typeof vi.fn<(mode: PreviewMode) => Promise<PreviewWireState>>>;
    setNetworkMode: ReturnType<
      typeof vi.fn<(mode: PreviewNetworkMode) => Promise<PreviewWireState>>
    >;
    setViewport: ReturnType<
      typeof vi.fn<(viewport: PreviewViewport) => Promise<PreviewWireState>>
    >;
    setZoom: ReturnType<typeof vi.fn<(zoom: number) => Promise<PreviewWireState>>>;
    setTheme: ReturnType<typeof vi.fn<(theme: PreviewTheme) => Promise<PreviewWireState>>>;
    reload: ReturnType<typeof vi.fn<() => Promise<PreviewWireState>>>;
    openDevTools: ReturnType<typeof vi.fn<() => Promise<PreviewWireState>>>;
    export: ReturnType<typeof vi.fn<() => Promise<void>>>;
  };
}

function makeClosedState(): PreviewWireState {
  return {
    open: false,
    kind: "",
    title: "",
    mode: "docked",
    theme: "light",
    viewport: "fit",
    networkMode: "offline",
    zoom: 1,
    bounds: { x: 0, y: 0, width: 0, height: 0, dpr: 1, visible: false },
  };
}

function createMockPreviewHarness(options?: {
  supported?: boolean;
  reason?: string;
  resolveMeta?: (req: PreviewOpen) => { kind: string; title: string };
}): MockPreviewHarness {
  const supported = options?.supported ?? true;
  let current: PreviewWireState = makeClosedState();
  const listeners = new Set<(state: PreviewWireState) => void>();
  let watchCloseCount = 0;

  const emitState = (state: PreviewWireState) => {
    current = { ...state, bounds: { ...state.bounds } };
    for (const listener of listeners) {
      listener(current);
    }
  };

  const spies = {
    capabilities: vi.fn(async (): Promise<PreviewCapabilities> => ({
      supported,
      reason: options?.reason,
    })),
    getState: vi.fn(async () => ({ ...current, bounds: { ...current.bounds } })),
    open: vi.fn(async (req: PreviewOpen): Promise<PreviewWireState> => {
      const meta = options?.resolveMeta?.(req) ?? { kind: "html", title: "交互式仪表盘" };
      current = {
        open: true,
        kind: meta.kind,
        title: meta.title,
        mode: req.mode,
        theme: req.theme,
        viewport: "fit",
        networkMode: "offline",
        zoom: 1,
        bounds: { ...req.bounds },
      };
      return { ...current, bounds: { ...current.bounds } };
    }),
    close: vi.fn(async () => {
      current = makeClosedState();
    }),
    setDockedBounds: vi.fn(async (bounds: Bounds): Promise<PreviewWireState> => {
      current = { ...current, bounds: { ...bounds } };
      return { ...current, bounds: { ...current.bounds } };
    }),
    setMode: vi.fn(async (mode: PreviewMode): Promise<PreviewWireState> => {
      current = { ...current, mode };
      return { ...current, bounds: { ...current.bounds } };
    }),
    setNetworkMode: vi.fn(async (networkMode: PreviewNetworkMode): Promise<PreviewWireState> => {
      current = { ...current, networkMode };
      return { ...current, bounds: { ...current.bounds } };
    }),
    setViewport: vi.fn(async (viewport: PreviewViewport): Promise<PreviewWireState> => {
      current = { ...current, viewport };
      return { ...current, bounds: { ...current.bounds } };
    }),
    setZoom: vi.fn(async (zoom: number): Promise<PreviewWireState> => {
      current = { ...current, zoom };
      return { ...current, bounds: { ...current.bounds } };
    }),
    setTheme: vi.fn(async (theme: PreviewTheme): Promise<PreviewWireState> => {
      current = { ...current, theme };
      return { ...current, bounds: { ...current.bounds } };
    }),
    reload: vi.fn(async (): Promise<PreviewWireState> => ({
      ...current,
      bounds: { ...current.bounds },
    })),
    openDevTools: vi.fn(async (): Promise<PreviewWireState> => ({
      ...current,
      bounds: { ...current.bounds },
    })),
    export: vi.fn(async () => {}),
  };

  const port: PreviewBridgePort = {
    isAvailable: () => true,
    capabilities: () => spies.capabilities(),
    getState: () => spies.getState(),
    open: (req) => spies.open(req),
    close: () => spies.close(),
    setDockedBounds: (bounds) => spies.setDockedBounds(bounds),
    setMode: (mode) => spies.setMode(mode),
    setNetworkMode: (mode) => spies.setNetworkMode(mode),
    setViewport: (viewport) => spies.setViewport(viewport),
    setZoom: (zoom) => spies.setZoom(zoom),
    setTheme: (theme) => spies.setTheme(theme),
    reload: () => spies.reload(),
    openDevTools: () => spies.openDevTools(),
    export: () => spies.export(),
    watchState(onState) {
      listeners.add(onState);
      return () => {
        listeners.delete(onState);
        watchCloseCount += 1;
      };
    },
  };

  return {
    port,
    emitState,
    getWatchCloseCount: () => watchCloseCount,
    spies,
  };
}

function makeAssistantMessage(id: string, text: string): ChatMessage {
  return {
    id,
    seq: "1",
    role: "assistant",
    state: "completed",
    text,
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
    usage: { ...EMPTY_TOKEN_COUNTS },
    modelId: "claude-sonnet-4",
    createdAt: "1795800000000",
    updatedAt: "1795800000000",
    versionIndex: 1,
  };
}

describe("Artifact preview: fenced-blocks scanner, CodeBlock cards, ArtifactDrawer & occlusion guard", () => {
  const originalGetBoundingClientRect = HTMLElement.prototype.getBoundingClientRect;

  beforeEach(() => {
    resetWorkspaceBridgeClient();
    resetPreviewBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    usePreviewStore.getState().resetPreviewForTest();

    // Give artifact-preview-slot deterministic non-zero geometry in jsdom.
    HTMLElement.prototype.getBoundingClientRect = function (this: HTMLElement) {
      if (this.getAttribute("data-testid") === "artifact-preview-slot") {
        return {
          x: 420,
          y: 96,
          left: 420,
          top: 96,
          right: 940,
          bottom: 696,
          width: 520,
          height: 600,
          toJSON: () => ({}),
        } as DOMRect;
      }
      return originalGetBoundingClientRect.call(this);
    };
  });

  afterEach(() => {
    HTMLElement.prototype.getBoundingClientRect = originalGetBoundingClientRect;
    resetPreviewBridgeClient();
    resetWorkspaceBridgeClient();
    usePreviewStore.getState().resetPreviewForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  it("aligns scanClosedFences 1:1 with Go artifactAt across multiple fences, tildes, CRLF, titles, script hints, and trailing unclosed fences (INV-024)", () => {
    const longTitle = "超长标题".repeat(25);
    const md = [
      "前面是一段缩进代码（不是围栏）：",
      "",
      "    const indented = true;",
      "",
      "```ts",
      "const first = 1;",
      "```",
      "",
      "~~~htm title=demo",
      `<html><head><title>  ${longTitle}  </title></head><body><h1>忽略的副标题</h1><script>console.log(1)</script></body></html>`,
      "~~~",
      "",
      "````html",
      "<body><h1>  交互式   仪表盘  </h1><button onclick=\"go()\">Run</button></body>",
      "```",
      "inner backticks stay inside 4-backtick fence",
      "````",
      "",
      "```svg",
      "<svg><title>系统架构拓扑</title><circle r=\"10\"/></svg>",
      "```",
      "",
      "```mermaid",
      "sequenceDiagram",
      "  Alice->>Bob: Hello",
      "```",
      "",
      "```html",
      "<div>未闭合流式尾部围栏，绝不可进入已闭合索引",
    ].join("\r\n");

    const blocks = scanClosedFences(md);
    expect(blocks).toHaveLength(5);

    // Block 0: ts (non-artifact, still occupies index 0!)
    expect(blocks[0]).toMatchObject({
      blockIndex: 0,
      language: "ts",
      kind: null,
      title: "",
      lineCount: 1,
      hasScript: false,
    });

    // Block 1: htm normalized to html, <title> wins over <h1> and truncated to 80 runes
    expect(blocks[1]).toMatchObject({
      blockIndex: 1,
      language: "htm",
      kind: "html",
      lineCount: 1,
      hasScript: true,
    });
    expect(Array.from(blocks[1]!.title)).toHaveLength(80);

    // Block 2: 4-backtick html fence with embedded ``` and <h1> fallback + inline handler script hint
    expect(blocks[2]).toMatchObject({
      blockIndex: 2,
      language: "html",
      kind: "html",
      title: "交互式 仪表盘",
      lineCount: 3,
      hasScript: true,
    });

    // Block 3: svg with <title>
    expect(blocks[3]).toMatchObject({
      blockIndex: 3,
      language: "svg",
      kind: "svg",
      title: "系统架构拓扑",
      lineCount: 1,
      hasScript: false,
    });

    // Block 4: mermaid with sequenceDiagram keyword
    expect(blocks[4]).toMatchObject({
      blockIndex: 4,
      language: "mermaid",
      kind: "mermaid",
      title: "sequenceDiagram",
      lineCount: 2,
      hasScript: false,
    });
  });

  it("renders Artifact cards when supported=true, degrades cleanly when supported=false, and never shows preview controls for unclosed fences (INV-024)", async () => {
    const md = [
      "```ts",
      "export const v = 1;",
      "```",
      "",
      "```html",
      "<html><head><title>看板原型</title></head><body><div>OK</div></body></html>",
      "```",
      "",
      "```svg",
      "<svg><title>状态图</title><rect width=\"10\" height=\"10\"/></svg>",
      "```",
      "",
      "```mermaid",
      "flowchart LR",
      "  A --> B",
      "```",
    ].join("\n");

    // 1. supported = false -> honest degradation, HTML preserves source-only lock & badges, zero preview buttons
    usePreviewStore.setState({ capabilities: { supported: false }, capabilitiesLoaded: true });
    const { rerender, unmount } = render(
      <OfflineMarkdown content={md} conversationId="conv-1" messageId="msg-1" />,
    );
    expect(screen.queryByTestId("artifact-preview-btn")).toBeNull();
    expect(screen.queryByTestId("artifact-standalone-btn")).toBeNull();
    expect(screen.getByTestId("html-source-only-badge")).toHaveTextContent("仅源码展示与复制");
    expect(screen.getByTestId("code-safety-lock")).toBeInTheDocument();

    // 2. supported = true -> Cherry Studio style Artifact headers for html (index 1), svg (index 2), mermaid (index 3)
    const previewHarness = createMockPreviewHarness({
      supported: true,
      resolveMeta: (req) =>
        req.blockIndex === 1
          ? { kind: "html", title: "看板原型" }
          : req.blockIndex === 2
            ? { kind: "svg", title: "状态图" }
            : { kind: "mermaid", title: "flowchart" },
    });
    setPreviewBridgeClient(previewHarness.port);
    await act(async () => {
      await usePreviewStore.getState().hydrateCapabilities();
    });

    rerender(<OfflineMarkdown content={md} conversationId="conv-1" messageId="msg-1" />);
    const headers = screen.getAllByTestId("artifact-card-header");
    expect(headers).toHaveLength(3);
    expect(within(headers[0]!).getByTestId("artifact-card-title")).toHaveTextContent("看板原型");
    expect(within(headers[0]!).getByTestId("artifact-kind-badge")).toHaveTextContent("HTML");
    expect(within(headers[1]!).getByTestId("artifact-card-title")).toHaveTextContent("状态图");
    expect(within(headers[1]!).getByTestId("artifact-kind-badge")).toHaveTextContent("SVG");
    expect(within(headers[2]!).getByTestId("artifact-card-title")).toHaveTextContent("flowchart");
    expect(within(headers[2]!).getByTestId("artifact-kind-badge")).toHaveTextContent("Mermaid");

    // Clicking "独立窗口" on mermaid (blockIndex=3, skipping ts at 0, html at 1, svg at 2)
    fireEvent.click(within(headers[2]!).getByTestId("artifact-standalone-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.open).toHaveBeenCalledWith(
        expect.objectContaining({
          conversationId: "conv-1",
          messageId: "msg-1",
          blockIndex: 3,
          mode: "standalone",
        }),
      );
    });
    unmount();

    // 3. Trailing unclosed streaming HTML fence NEVER exposes preview buttons even when supported=true
    const unclosedHtml = "```html\n<h1>生成中...";
    render(
      <OfflineMarkdown
        content={unclosedHtml}
        isStreaming={true}
        conversationId="conv-1"
        messageId="msg-stream"
      />,
    );
    expect(screen.queryByTestId("artifact-preview-btn")).toBeNull();
    expect(screen.queryByTestId("artifact-standalone-btn")).toBeNull();
    expect(screen.getByText(/未闭合流式围栏 · 仅源码展示/)).toBeInTheDocument();
  });

  it("drives full ArtifactDrawer lifecycle, toolbar controls, network sandbox confirm, overlay occlusion guard, standalone toggle, theme sync, and remote watchState close", async () => {
    const htmlCode = "<html><head><title>实时配额面板</title></head><body><h1>Dashboard</h1></body></html>";
    const assistantMarkdown = [
      "已为你生成交互原型：",
      "",
      "```json",
      '{"version": 1}',
      "```",
      "",
      "```html",
      htmlCode,
      "```",
    ].join("\n");

    const previewHarness = createMockPreviewHarness({
      supported: true,
      resolveMeta: () => ({ kind: "html", title: "实时配额面板" }),
    });
    setPreviewBridgeClient(previewHarness.port);

    const chatHarness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-art", title: "原型讨论" })],
      models: [{ id: "claude-sonnet-4", owned_by: "anthropic", contextWindow: 0 }],
    });
    chatHarness.spies.readConversation.mockResolvedValue({
      systemPrompt: "",
      summary: makeShellSummary({ id: "conv-art", title: "原型讨论" }),
      messages: [makeAssistantMessage("msg-art-1", assistantMarkdown)],
    } as ChatConversation);
    setWorkspaceBridgeClient(chatHarness.client);

    const writeTextSpy = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, { clipboard: { writeText: writeTextSpy } });

    const { unmount } = render(<ChatWorkspace />);

    // Wait for message + capability hydration -> Artifact card renders
    const previewBtn = await screen.findByTestId("artifact-preview-btn");
    expect(screen.getByTestId("artifact-card-title")).toHaveTextContent("实时配额面板");

    // 1. Open docked preview (blockIndex=1 because json occupies index 0)
    fireEvent.click(previewBtn);
    const drawer = await screen.findByTestId("artifact-drawer");
    expect(previewHarness.spies.open).toHaveBeenCalledWith(
      expect.objectContaining({
        conversationId: "conv-art",
        messageId: "msg-art-1",
        blockIndex: 1,
        mode: "docked",
        theme: "light",
      }),
    );

    // Drawer mounts slot and syncs visible=true bounds
    await waitFor(() => {
      expect(previewHarness.spies.setDockedBounds).toHaveBeenCalledWith(
        expect.objectContaining({
          x: 420,
          y: 96,
          width: 520,
          height: 600,
          visible: true,
        }),
      );
    });

    // Copy guard: zero forbidden or implementation terms in Artifact UI
    expect(findForbiddenUserTerms(drawer.textContent ?? "")).toEqual([]);
    expect(drawer.textContent ?? "").not.toMatch(/WebView2|HWND|IPC|COM|InPrivate|Bridge/);

    // 2. Drag left resizer to widen drawer (clamped to 380..760)
    const resizer = screen.getByTestId("artifact-drawer-resizer");
    fireEvent.mouseDown(resizer, { clientX: 500 });
    fireEvent.mouseMove(window, { clientX: 380 });
    fireEvent.mouseUp(window);
    expect(usePreviewStore.getState().drawerWidth).toBe(640);

    // 3. Switch to Source tab -> immediately hides native docked window (visible: false) & renders source view
    fireEvent.click(screen.getByTestId("artifact-tab-source"));
    expect(await screen.findByTestId("artifact-source-view")).toHaveTextContent("Dashboard");
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(false);
    });

    // Switch back to Preview tab -> restores visible: true
    fireEvent.click(screen.getByTestId("artifact-tab-preview"));
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(true);
    });

    // 4. Viewport presets
    fireEvent.click(screen.getByTestId("artifact-viewport-mobile"));
    await waitFor(() => {
      expect(previewHarness.spies.setViewport).toHaveBeenCalledWith("mobile");
    });
    fireEvent.click(screen.getByTestId("artifact-viewport-tablet"));
    await waitFor(() => {
      expect(previewHarness.spies.setViewport).toHaveBeenCalledWith("tablet");
    });

    // 5. Zoom (+25%, reset to 100%, -25%)
    fireEvent.click(screen.getByTestId("artifact-zoom-in-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.setZoom).toHaveBeenCalledWith(1.25);
      expect(screen.getByTestId("artifact-zoom-value")).toHaveTextContent("125%");
    });
    fireEvent.click(screen.getByTestId("artifact-zoom-out-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.setZoom).toHaveBeenCalledWith(1);
      expect(screen.getByTestId("artifact-zoom-value")).toHaveTextContent("100%");
    });

    // 6. Reload, DevTools, Export, Copy source
    fireEvent.click(screen.getByTestId("artifact-reload-btn"));
    await waitFor(() => expect(previewHarness.spies.reload).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByTestId("artifact-devtools-btn"));
    await waitFor(() => expect(previewHarness.spies.openDevTools).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByTestId("artifact-export-btn"));
    await waitFor(() => expect(previewHarness.spies.export).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByTestId("artifact-copy-source-btn"));
    await waitFor(() => expect(writeTextSpy).toHaveBeenCalledWith(htmlCode));

    // 7. Network sandbox toggle: default offline -> opens confirmation popover -> confirm public-cdn -> one-click back to offline
    expect(screen.getByTestId("artifact-network-toggle-btn")).toHaveTextContent("离线沙箱");
    fireEvent.click(screen.getByTestId("artifact-network-toggle-btn"));
    const popover = await screen.findByTestId("artifact-network-confirm-popover");
    expect(popover).toHaveTextContent("仅放行公网 HTTPS 静态资源，已硬禁本机、内网与当前服务地址");
    expect(previewHarness.spies.setNetworkMode).not.toHaveBeenCalled();

    // Popover itself is a Radix popper -> occlusion guard yields native window (visible: false)!
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(false);
    });

    fireEvent.click(screen.getByTestId("artifact-network-confirm-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.setNetworkMode).toHaveBeenCalledWith("public-cdn");
      expect(screen.getByTestId("artifact-network-toggle-btn")).toHaveTextContent("允许公网资源");
    });
    // Popover closed -> native window restored (visible: true)
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(true);
    });

    // One-click switch back to offline sandbox
    fireEvent.click(screen.getByTestId("artifact-network-toggle-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.setNetworkMode).toHaveBeenCalledWith("offline");
      expect(screen.getByTestId("artifact-network-toggle-btn")).toHaveTextContent("离线沙箱");
    });

    // 8. Occlusion guard: external dialog mounted under document.body hides native window and restores on removal
    const mockDialog = document.createElement("div");
    mockDialog.setAttribute("role", "dialog");
    mockDialog.textContent = "模拟模态框";
    document.body.appendChild(mockDialog);
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(false);
    });
    mockDialog.remove();
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(true);
    });

    // Switching active workspace away from chat also hides docked preview and restores on return
    act(() => {
      useNavigationStore.getState().setWorkspace("quotas");
    });
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(false);
    });
    act(() => {
      useNavigationStore.getState().setWorkspace("chat");
    });
    await waitFor(() => {
      const lastCall = previewHarness.spies.setDockedBounds.mock.calls.at(-1)?.[0];
      expect(lastCall?.visible).toBe(true);
    });

    // 9. App theme switch syncs preview theme automatically
    act(() => {
      useNavigationStore.getState().setThemeMode("dark");
    });
    await waitFor(() => {
      expect(previewHarness.spies.setTheme).toHaveBeenCalledWith("dark");
    });

    // 10. Pop out to standalone window -> drawer hides, compact banner appears; redock brings drawer back
    fireEvent.click(screen.getByTestId("artifact-popout-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.setMode).toHaveBeenCalledWith("standalone");
      expect(screen.queryByTestId("artifact-drawer")).toBeNull();
      expect(screen.getByTestId("artifact-standalone-banner")).toHaveTextContent(
        "正在独立窗口预览：实时配额面板",
      );
    });

    fireEvent.click(screen.getByTestId("artifact-redock-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.setMode).toHaveBeenCalledWith("docked");
      expect(screen.getByTestId("artifact-drawer")).toBeInTheDocument();
      expect(screen.queryByTestId("artifact-standalone-banner")).toBeNull();
    });

    // 11. Remote close via watchState (e.g., user closes native window X) synchronizes open=false
    act(() => {
      previewHarness.emitState(makeClosedState());
    });
    await waitFor(() => {
      expect(usePreviewStore.getState().open).toBe(false);
      expect(screen.queryByTestId("artifact-drawer")).toBeNull();
    });

    // Re-open and close explicitly via toolbar Close button
    fireEvent.click(screen.getByTestId("artifact-preview-btn"));
    await screen.findByTestId("artifact-drawer");
    fireEvent.click(screen.getByTestId("artifact-close-btn"));
    await waitFor(() => {
      expect(previewHarness.spies.close).toHaveBeenCalledTimes(1);
      expect(screen.queryByTestId("artifact-drawer")).toBeNull();
    });

    unmount();
    expect(previewHarness.getWatchCloseCount()).toBeGreaterThanOrEqual(1);
  });

  it("clamps drawer width dynamically against container width while preserving legacy behavior", () => {
    // No container width -> legacy static clamp 380..760
    expect(clampPreviewDrawerWidth(200)).toBe(380);
    expect(clampPreviewDrawerWidth(520)).toBe(520);
    expect(clampPreviewDrawerWidth(9999)).toBe(760);
    expect(clampPreviewDrawerWidth(Number.NaN)).toBe(520);

    // Wide container: 52% proportional rule applies within the hard cap
    expect(resolvePreviewDrawerMaxWidth(2000)).toBe(760);
    expect(clampPreviewDrawerWidth(9999, 2000)).toBe(760);

    // container 1200: proportional 624 vs reserved 780 -> max is 624
    expect(resolvePreviewDrawerMaxWidth(1200)).toBe(624);
    expect(clampPreviewDrawerWidth(9999, 1200)).toBe(624);
    expect(clampPreviewDrawerWidth(100, 1200)).toBe(380);

    // container 800: proportional 416 vs reserved 380 -> conversation keeps 420px
    expect(resolvePreviewDrawerMaxWidth(800)).toBe(380);
    expect(clampPreviewDrawerWidth(9999, 800)).toBe(380);

    // Extremely narrow container: min bound collapses to the max so widths stay valid
    expect(resolvePreviewDrawerMaxWidth(500)).toBe(360);
    expect(clampPreviewDrawerWidth(100, 500)).toBe(360);
    expect(clampPreviewDrawerWidth(9999, 500)).toBe(360);

    // Invalid / missing container input falls back to the static cap
    expect(resolvePreviewDrawerMaxWidth(undefined)).toBe(760);
    expect(resolvePreviewDrawerMaxWidth(0)).toBe(760);
    expect(resolvePreviewDrawerMaxWidth(-50)).toBe(760);
  });

  it("closes the artifact preview on conversation switch, new draft, and owning conversation deletion", async () => {
    const previewHarness = createMockPreviewHarness({ supported: true });
    setPreviewBridgeClient(previewHarness.port);

    const chatHarness = createShellHarness({
      summaries: [
        makeShellSummary({ id: "conv-a", title: "会话甲" }),
        makeShellSummary({ id: "conv-b", title: "会话乙" }),
      ],
    });
    chatHarness.spies.readConversation.mockImplementation(
      async (id: string) =>
        ({
          systemPrompt: "",
          summary: makeShellSummary({ id, title: `t-${id}` }),
          messages: [],
        }) as ChatConversation,
    );
    setWorkspaceBridgeClient(chatHarness.client);

    const seedPreview = (conversationId: string | null) => {
      usePreviewStore.setState({
        open: true,
        conversationId,
        messageId: "msg-x",
        blockIndex: 1,
        busy: false,
      });
    };

    // Baseline selection of conv-a (no preview open yet)
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-a");
    });
    expect(useChatStore.getState().activeConversationId).toBe("conv-a");

    // 1. Preview owned by conv-a stays open when re-selecting conv-a, closes on switch to conv-b
    seedPreview("conv-a");
    await act(async () => {
      await useChatStore.getState().selectConversation("conv-a");
    });
    expect(usePreviewStore.getState().open).toBe(true);

    await act(async () => {
      await useChatStore.getState().selectConversation("conv-b");
    });
    await waitFor(() => {
      expect(usePreviewStore.getState().open).toBe(false);
      expect(usePreviewStore.getState().conversationId).toBeNull();
    });

    // 2. Starting a new conversation draft closes an open preview
    seedPreview("conv-b");
    act(() => {
      useChatStore.getState().startNewConversationDraft();
    });
    await waitFor(() => {
      expect(usePreviewStore.getState().open).toBe(false);
    });

    // 3. Deleting the preview-owning conversation closes the preview
    seedPreview("conv-b");
    await act(async () => {
      await useChatStore.getState().deleteConversation("conv-b", "1");
    });
    await waitFor(() => {
      expect(usePreviewStore.getState().open).toBe(false);
    });

    // 4. Deleting an unrelated conversation keeps an owned preview open
    seedPreview("conv-a");
    const closeCallsBefore = previewHarness.spies.close.mock.calls.length;
    await act(async () => {
      await useChatStore.getState().deleteConversation("conv-b", "1");
    });
    expect(usePreviewStore.getState().open).toBe(true);
    expect(previewHarness.spies.close.mock.calls.length).toBe(closeCallsBefore);
  });

  it("converges ArtifactDrawer width dynamically when #workspace-main shrinks and syncs bounds via pushBounds (LNK-04)", async () => {
    const previewHarness = createMockPreviewHarness({ supported: true });
    setPreviewBridgeClient(previewHarness.port);

    const chatHarness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-dyn", title: "窄窗预览" })],
      models: [{ id: "claude-sonnet-4", owned_by: "anthropic", contextWindow: 0 }],
    });
    chatHarness.spies.readConversation.mockResolvedValue({
      systemPrompt: "",
      summary: makeShellSummary({ id: "conv-dyn", title: "窄窗预览" }),
      messages: [
        makeAssistantMessage(
          "msg-dyn",
          "```html\n<html><head><title>自适应面板</title></head><body>Hi</body></html>\n```",
        ),
      ],
    } as ChatConversation);
    setWorkspaceBridgeClient(chatHarness.client);

    let mainWidth = 1200;
    const prevRect = HTMLElement.prototype.getBoundingClientRect;
    HTMLElement.prototype.getBoundingClientRect = function (this: HTMLElement) {
      if (this.id === "workspace-main") {
        return {
          x: 0,
          y: 0,
          left: 0,
          top: 0,
          right: mainWidth,
          bottom: 720,
          width: mainWidth,
          height: 720,
          toJSON: () => ({}),
        } as DOMRect;
      }
      if (this.getAttribute("data-testid") === "artifact-preview-slot") {
        const currentDrawerWidth = usePreviewStore.getState().drawerWidth;
        return {
          x: mainWidth - currentDrawerWidth,
          y: 96,
          left: mainWidth - currentDrawerWidth,
          top: 96,
          right: mainWidth,
          bottom: 696,
          width: currentDrawerWidth,
          height: 600,
          toJSON: () => ({}),
        } as DOMRect;
      }
      return prevRect.call(this);
    };

    try {
      render(
        <main id="workspace-main">
          <ChatWorkspace />
        </main>,
      );

      fireEvent.click(await screen.findByTestId("artifact-preview-btn"));
      const drawer = await screen.findByTestId("artifact-drawer");
      expect(drawer.style.width).toBe("520px");

      // Shrink `#workspace-main` to 800px -> drawer converges to 380px (reserving 420px for chat)
      // and pushes updated native WebView2 bounds!
      mainWidth = 800;
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });

      await waitFor(() => {
        expect(usePreviewStore.getState().drawerWidth).toBe(380);
        expect(drawer.style.width).toBe("380px");
        expect(previewHarness.spies.setDockedBounds).toHaveBeenLastCalledWith(
          expect.objectContaining({
            x: 420,
            width: 380,
            visible: true,
          }),
        );
      });
    } finally {
      HTMLElement.prototype.getBoundingClientRect = prevRect;
    }
  });
});
