import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  ConfirmPromptResult,
  GrantSubKeyLeaseRequest,
  MCPLeaseDTO,
  MCPPendingApprovalDTO,
  MCPRevokeLeasesResult,
  MCPServerDTO,
  ResolveMCPApprovalRequest,
  UpsertHTTPServerRequest,
  UpsertStdioServerRequest,
  VirtualKeyDTO,
} from "@/bindings/system";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ChatComposer } from "@/features/chat/composer";
import {
  MCPHubGovernanceSection,
  RoutingSubkeysCabin,
} from "@/features/nexus";
import { resetChatDraftsForTest } from "@/stores/chat-draft-store";
import { useChatStore } from "@/stores/chat-store";
import {
  type MCPBridgePort,
  resetMCPBridgeClient,
  setMCPBridgeClient,
  useMCPStore,
} from "@/stores/mcp-store";
import { useNavigationStore } from "@/stores/navigation-store";

function wrapWithTooltip(node: ReactNode) {
  return <TooltipProvider delayDuration={0}>{node}</TooltipProvider>;
}

function makePendingApproval(
  overrides: Partial<MCPPendingApprovalDTO> = {},
): MCPPendingApprovalDTO {
  const now = Date.now();
  return {
    approvalId: "appr-write-001",
    winGen: 1,
    conversationId: "conv-mcp-1",
    serverId: "local-git",
    toolName: "git_commit",
    argumentsPreview: '{"message":"chore: sync mcp policy","files":["a.ts"]}',
    canonicalArgsHash: "sha256:canon-hash-001",
    policyRev: 3,
    state: "pending",
    createdAtMs: now,
    expiresAtMs: now + 330_000,
    ...overrides,
  };
}

function makeServer(
  overrides: Partial<MCPServerDTO> &
    Pick<MCPServerDTO, "serverId" | "name" | "kind">,
): MCPServerDTO {
  return {
    enabled: true,
    connected: true,
    args: [],
    secretEnvMap: {},
    secretHeaderMap: {},
    toolSafety: {},
    tools: [],
    createdAt: 1_795_800_000,
    updatedAt: 1_795_800_000,
    ...overrides,
  };
}

function makeLease(overrides: Partial<MCPLeaseDTO> = {}): MCPLeaseDTO {
  const now = Date.now();
  return {
    leaseId: "lease-001",
    subjectKind: "sub_key",
    subjectId: "vk-cli-prod",
    allowedTools: ["git_commit", "fs_write"],
    policyRev: 4,
    issuedAtMs: now - 30_000,
    expiresAtMs: now + 870_000,
    maxCalls: 64,
    remainingCalls: 61,
    ...overrides,
  };
}

function createMockMCPBridge(initial?: {
  servers?: MCPServerDTO[];
  approvals?: MCPPendingApprovalDTO[];
  leases?: MCPLeaseDTO[];
}) {
  let watchListener: ((items: MCPPendingApprovalDTO[]) => void) | null = null;
  const listServers = vi.fn(async () => initial?.servers ?? []);
  const listPendingApprovals = vi.fn(async () => initial?.approvals ?? []);
  const listActiveLeases = vi.fn(async () => initial?.leases ?? []);
  const resolveApproval = vi.fn(
    async (req: ResolveMCPApprovalRequest): Promise<MCPPendingApprovalDTO> => ({
      ...makePendingApproval({
        approvalId: req.approvalId,
        conversationId: req.conversationId ?? "conv-mcp-1",
        canonicalArgsHash: req.canonicalArgsHash ?? "sha256:canon-hash-001",
      }),
      state:
        req.action === "allow_once"
          ? "approved_allow_once"
          : req.action === "lease_15m"
            ? "approved_lease_15m"
            : "denied",
    }),
  );
  const revokeAllLeases = vi.fn(
    async (): Promise<MCPRevokeLeasesResult> => ({
      policyRev: 5,
      revokedCount: initial?.leases?.length ?? 1,
    }),
  );
  const promptAndGrantSubKeyLease = vi.fn(
    async (req: GrantSubKeyLeaseRequest): Promise<MCPLeaseDTO> =>
      makeLease({
        leaseId: `lease-granted-${req.subKeyId}`,
        subjectId: req.subKeyId,
        remainingCalls: 64,
        maxCalls: 64,
      }),
  );
  const promptConfirmStdioServer = vi.fn(
    async (_req: UpsertStdioServerRequest): Promise<ConfirmPromptResult> => ({
      cancelled: false,
      handleId: "l3-stdio-confirm-handle-1",
      planHash: "sha256:stdio-plan-hash",
    }),
  );
  const upsertStdioServer = vi.fn(
    async (req: UpsertStdioServerRequest): Promise<MCPServerDTO> =>
      makeServer({
        serverId: req.serverId,
        name: req.name,
        kind: "stdio",
        command: req.command,
        args: req.args,
      }),
  );
  const upsertHTTPServer = vi.fn(
    async (req: UpsertHTTPServerRequest): Promise<MCPServerDTO> =>
      makeServer({
        serverId: req.serverId || "http-generated",
        name: req.name,
        kind: "streamable_http",
        url: req.url,
      }),
  );
  const deleteServer = vi.fn(async (_serverId: string) => {});
  const promptMCPSecret = vi.fn(async () => ({
    cancelled: false,
    handleId: "secret-handle-1",
    hint: "••••",
  }));
  const saveMCPSecret = vi.fn(async () => {});
  const deleteMCPSecret = vi.fn(async () => {});
  const watchPendingApprovals = vi.fn(
    (onApprovals: (items: MCPPendingApprovalDTO[]) => void) => {
      watchListener = onApprovals;
      return () => {
        if (watchListener === onApprovals) {
          watchListener = null;
        }
      };
    },
  );

  const port: MCPBridgePort = {
    isAvailable: () => true,
    listServers,
    promptConfirmStdioServer,
    upsertStdioServer,
    upsertHTTPServer,
    deleteServer,
    promptMCPSecret,
    saveMCPSecret,
    deleteMCPSecret,
    listPendingApprovals,
    resolveApproval,
    watchPendingApprovals,
    listActiveLeases,
    revokeAllLeases,
    promptAndGrantSubKeyLease,
  };

  return {
    port,
    spies: {
      listServers,
      listPendingApprovals,
      listActiveLeases,
      resolveApproval,
      revokeAllLeases,
      promptAndGrantSubKeyLease,
      promptConfirmStdioServer,
      upsertStdioServer,
      upsertHTTPServer,
      deleteServer,
      watchPendingApprovals,
    },
    pushApprovals(items: MCPPendingApprovalDTO[]) {
      act(() => {
        watchListener?.(items);
      });
    },
  };
}

describe("L1-05 Track 4D-Web · MCPApprovalBar, Composer U10 Zero-Remount & Nexus Cabin ④ MCP Hub Governance", () => {
  beforeEach(() => {
    resetMCPBridgeClient();
    useMCPStore.getState().resetMCPStoreForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    resetChatDraftsForTest();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    resetMCPBridgeClient();
    useMCPStore.getState().resetMCPStoreForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
    resetChatDraftsForTest();
  });

  it("gracefully falls back to offline-preview without throwing when desktop bridge is absent", async () => {
    const ok = await useMCPStore.getState().refreshMCPState();
    expect(ok).toBe(false);
    expect(useMCPStore.getState().hostAvailable).toBe(false);
    expect(useMCPStore.getState().error).toBeNull();

    render(wrapWithTooltip(<ChatComposer onSend={() => {}} />));
    expect(screen.getByTestId("mcp-approval-collapse-grid")).toHaveAttribute(
      "data-open",
      "false",
    );
  });

  it("reveals <MCPApprovalBar /> smoothly via <CollapseGrid>, ticks live tabular-nums 330s countdown, dispatches allow_once / lease_15m / deny with approvalId + canonicalArgsHash, and NEVER remounts <textarea> (U10)", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime(new Date("2026-12-29T20:00:00.000Z"));

    const mock = createMockMCPBridge({ approvals: [] });
    setMCPBridgeClient(mock.port);

    act(() => {
      useChatStore.setState({ activeConversationId: "conv-mcp-1" });
    });

    render(wrapWithTooltip(<ChatComposer onSend={() => {}} />));

    const textareaBefore = screen.getByLabelText(
      "对话消息输入框",
    ) as HTMLTextAreaElement;
    textareaBefore.focus();
    fireEvent.change(textareaBefore, {
      target: { value: "正在编辑的草稿内容不可丢失" },
    });
    textareaBefore.setSelectionRange(4, 9);

    const collapseGrid = screen.getByTestId("mcp-approval-collapse-grid");
    expect(collapseGrid).toHaveAttribute("data-open", "false");
    expect(screen.queryByTestId("mcp-approval-bar")).not.toBeInTheDocument();

    // Other-conversation approval must stay hidden while active conversation approval opens the bar.
    const otherConvApproval = makePendingApproval({
      approvalId: "appr-other-conv",
      conversationId: "conv-other",
      toolName: "shell_exec",
      canonicalArgsHash: "sha256:other-hash",
    });
    mock.pushApprovals([otherConvApproval]);
    expect(collapseGrid).toHaveAttribute("data-open", "false");

    // 1. Push SafetyWriteExec approval for active conversation -> smooth CollapseGrid reveal + 330s countdown
    const now = Date.now();
    const appr1 = makePendingApproval({
      approvalId: "appr-allow-once",
      conversationId: "conv-mcp-1",
      serverId: "local-git",
      toolName: "git_commit",
      argumentsPreview: '{"message":"feat: mcp approval bar"}',
      canonicalArgsHash: "sha256:hash-allow-once",
      createdAtMs: now,
      expiresAtMs: now + 330_000,
    });
    const appr2 = makePendingApproval({
      approvalId: "appr-lease-15m",
      conversationId: "conv-mcp-1",
      serverId: "local-fs",
      toolName: "fs_write",
      argumentsPreview: '{"path":"notes.md"}',
      canonicalArgsHash: "sha256:hash-lease-15m",
      createdAtMs: now + 100,
      expiresAtMs: now + 330_000,
    });
    const appr3 = makePendingApproval({
      approvalId: "appr-deny-global",
      conversationId: "",
      serverId: "local-shell",
      toolName: "run_script",
      argumentsPreview: '{"cmd":"rm -rf tmp"}',
      canonicalArgsHash: "sha256:hash-deny",
      createdAtMs: now + 200,
      expiresAtMs: now + 330_000,
    });

    mock.pushApprovals([otherConvApproval, appr1, appr2, appr3]);

    expect(collapseGrid).toHaveAttribute("data-open", "true");
    expect(screen.getByTestId("mcp-approval-bar")).toHaveAttribute(
      "data-approval-id",
      "appr-allow-once",
    );
    expect(screen.getByTestId("mcp-approval-tool-name")).toHaveTextContent(
      "git_commit",
    );
    expect(screen.getByTestId("mcp-approval-server-id")).toHaveTextContent(
      "local-git",
    );
    expect(screen.getByTestId("mcp-approval-args-preview")).toHaveTextContent(
      '{"message":"feat: mcp approval bar"}',
    );

    const countdown = screen.getByTestId("mcp-approval-countdown");
    expect(countdown).toHaveClass("tabular-nums");
    expect(countdown).toHaveTextContent("5:30");

    act(() => {
      vi.advanceTimersByTime(5_000);
    });
    expect(screen.getByTestId("mcp-approval-countdown")).toHaveTextContent(
      "5:25",
    );

    // U10 invariant: <textarea> DOM node identity, draft & selection remain 100% identical while open!
    const textareaDuring = screen.getByLabelText(
      "对话消息输入框",
    ) as HTMLTextAreaElement;
    expect(textareaDuring).toBe(textareaBefore);
    expect(textareaDuring.value).toBe("正在编辑的草稿内容不可丢失");
    expect(textareaDuring.selectionStart).toBe(4);
    expect(textareaDuring.selectionEnd).toBe(9);

    // Click [允许一次] -> exact resolveApproval call with approvalId + canonicalArgsHash
    await act(async () => {
      fireEvent.click(screen.getByTestId("mcp-approval-allow-once"));
    });
    expect(mock.spies.resolveApproval).toHaveBeenNthCalledWith(1, {
      approvalId: "appr-allow-once",
      action: "allow_once",
      conversationId: "conv-mcp-1",
      canonicalArgsHash: "sha256:hash-allow-once",
    });

    // Next pending approval advances automatically -> Click [本会话 15m]
    await waitFor(() => {
      expect(screen.getByTestId("mcp-approval-bar")).toHaveAttribute(
        "data-approval-id",
        "appr-lease-15m",
      );
    });
    await act(async () => {
      fireEvent.click(screen.getByTestId("mcp-approval-lease-15m"));
    });
    expect(mock.spies.resolveApproval).toHaveBeenNthCalledWith(2, {
      approvalId: "appr-lease-15m",
      action: "lease_15m",
      conversationId: "conv-mcp-1",
      canonicalArgsHash: "sha256:hash-lease-15m",
    });

    // Global Studio approval advances -> Click [拒绝]
    await waitFor(() => {
      expect(screen.getByTestId("mcp-approval-bar")).toHaveAttribute(
        "data-approval-id",
        "appr-deny-global",
      );
    });
    await act(async () => {
      fireEvent.click(screen.getByTestId("mcp-approval-deny"));
    });
    expect(mock.spies.resolveApproval).toHaveBeenNthCalledWith(3, {
      approvalId: "appr-deny-global",
      action: "deny",
      conversationId: "conv-mcp-1",
      canonicalArgsHash: "sha256:hash-deny",
    });

    // All matching approvals resolved -> CollapseGrid closes smoothly and <textarea> is still the EXACT same DOM node!
    await waitFor(() => {
      expect(screen.getByTestId("mcp-approval-collapse-grid")).toHaveAttribute(
        "data-open",
        "false",
      );
    });
    const textareaAfter = screen.getByLabelText(
      "对话消息输入框",
    ) as HTMLTextAreaElement;
    expect(textareaAfter).toBe(textareaBefore);
    expect(textareaAfter.value).toBe("正在编辑的草稿内容不可丢失");
    expect(textareaAfter.selectionStart).toBe(4);
    expect(textareaAfter.selectionEnd).toBe(9);
  });

  it("renders RoutingSubkeysCabin MCP 工具 governance: @builtin/websearch + stdio + HTTP servers, active write leases (filtering expired), [收回全部写权限], [授予 15 分钟写权限] via enabled VirtualKey Select, and stdio native confirm flow", async () => {
    const initialServers: MCPServerDTO[] = [
      makeServer({
        serverId: "@builtin/websearch",
        name: "内置联网搜索",
        kind: "builtin",
        tools: [
          {
            serverId: "@builtin/websearch",
            name: "web_search",
            description: "Search web",
            safety: "read_safe",
          },
          {
            serverId: "@builtin/websearch",
            name: "web_fetch",
            description: "Fetch page",
            safety: "read_safe",
          },
        ],
      }),
      makeServer({
        serverId: "local-git",
        name: "本地 Git 仓库",
        kind: "stdio",
        command: "npx",
        args: ["-y", "@mcp/git"],
        tools: [
          {
            serverId: "local-git",
            name: "git_commit",
            description: "Commit changes",
            safety: "write_exec",
          },
        ],
      }),
      makeServer({
        serverId: "remote-docs",
        name: "远端文档服务",
        kind: "streamable_http",
        url: "https://mcp.docs.example.com/mcp",
        tools: [
          {
            serverId: "remote-docs",
            name: "search_docs",
            description: "Search docs",
            safety: "read_safe",
          },
        ],
      }),
    ];

    const virtualKeys: VirtualKeyDTO[] = [
      {
        virtualKeyId: "vk-cli-prod",
        name: "CLI 生产密钥",
        scope: "prod",
        keyHint: "cpa_vk_••••1001",
        primaryTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
        budgetLimitMicros: 0,
        budgetWindow: "daily",
        flightRecorderEnabled: false,
        allowedModels: [],
        enabled: true,
        createdAt: 1,
        updatedAt: 1,
      },
      {
        virtualKeyId: "vk-agent-dev",
        name: "Agent 开发密钥",
        scope: "dev",
        keyHint: "cpa_vk_••••2002",
        primaryTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
        budgetLimitMicros: 0,
        budgetWindow: "daily",
        flightRecorderEnabled: false,
        allowedModels: [],
        enabled: true,
        createdAt: 1,
        updatedAt: 1,
      },
      {
        virtualKeyId: "vk-disabled",
        name: "已停用密钥",
        scope: "dev",
        keyHint: "cpa_vk_••••3003",
        primaryTier: "tier0_subscription",
        spilloverPolicy: "fail_closed",
        budgetLimitMicros: 0,
        budgetWindow: "daily",
        flightRecorderEnabled: false,
        allowedModels: [],
        enabled: false,
        createdAt: 1,
        updatedAt: 1,
      },
    ];

    const initialLeases: MCPLeaseDTO[] = [
      makeLease({
        leaseId: "lease-cli-1",
        subjectKind: "sub_key",
        subjectId: "vk-cli-prod",
        allowedTools: ["git_commit"],
        policyRev: 7,
        maxCalls: 64,
        remainingCalls: 58,
      }),
      makeLease({
        leaseId: "lease-expired",
        subjectKind: "sub_key",
        subjectId: "vk-agent-dev",
        allowedTools: ["fs_write"],
        policyRev: 7,
        issuedAtMs: Date.now() - 1_000_000,
        expiresAtMs: Date.now() - 10_000,
        maxCalls: 64,
        remainingCalls: 64,
      }),
    ];

    const mock = createMockMCPBridge({
      servers: initialServers,
      leases: initialLeases,
    });
    setMCPBridgeClient(mock.port);

    act(() => {
      useNavigationStore.getState().openLocalProxy("mcp");
    });

    const { container } = render(
      wrapWithTooltip(<RoutingSubkeysCabin virtualKeys={virtualKeys} />),
    );
    expect(MCPHubGovernanceSection).toBeDefined();

    // Wait for initial refreshMCPState to populate servers & leases
    await waitFor(() => {
      expect(
        screen.getByTestId("mcp-server-row-@builtin/websearch"),
      ).toBeInTheDocument();
    });

    // Built-in @builtin/websearch badge + no delete button
    expect(
      screen.getByTestId("mcp-server-badge-@builtin/websearch"),
    ).toHaveTextContent("内置只读工具");
    expect(
      screen.queryByTestId("mcp-delete-server-@builtin/websearch"),
    ).not.toBeInTheDocument();

    // Stdio badge (no "L3 高危" jargon) + command preview
    expect(screen.getByTestId("mcp-server-badge-local-git")).toHaveTextContent(
      "本地命令行 (stdio)",
    );
    expect(container.textContent).not.toContain("L3 高危");
    expect(screen.getByTestId("mcp-server-row-local-git")).toHaveTextContent(
      "npx -y @mcp/git",
    );

    // Remote HTTP badge + URL
    expect(
      screen.getByTestId("mcp-server-badge-remote-docs"),
    ).toHaveTextContent("远程服务（HTTP）");
    expect(screen.getByTestId("mcp-server-row-remote-docs")).toHaveTextContent(
      "https://mcp.docs.example.com/mcp",
    );

    // Active 15m write capability lease details; expired lease is filtered out in real time
    const leaseRow = screen.getByTestId("mcp-lease-row-lease-cli-1");
    expect(leaseRow).toHaveTextContent("CLI 生产密钥");
    expect(leaseRow).toHaveTextContent("git_commit");
    expect(leaseRow).toHaveTextContent("58/64");
    expect(
      screen.queryByTestId("mcp-lease-row-lease-expired"),
    ).not.toBeInTheDocument();

    // 1-click [收回全部写权限] invokes revokeAllLeases and clears leases list
    await act(async () => {
      fireEvent.click(screen.getByTestId("mcp-revoke-all-leases-btn"));
    });
    expect(mock.spies.revokeAllLeases).toHaveBeenCalledTimes(1);
    await waitFor(() => {
      expect(screen.getByTestId("mcp-leases-empty")).toBeInTheDocument();
    });

    // [授予 15 分钟写权限] requires selecting an enabled proxy key from the Radix Select
    expect(screen.getByTestId("mcp-grant-lease-btn")).toBeDisabled();
    const keySelectTrigger = screen.getByTestId("mcp-grant-subkey-select");
    fireEvent.keyDown(keySelectTrigger, { key: "Enter" });
    const options = await screen.findAllByRole("option");
    expect(options.map((el) => el.textContent)).toEqual([
      "CLI 生产密钥",
      "Agent 开发密钥",
    ]);
    fireEvent.click(screen.getByRole("option", { name: "Agent 开发密钥" }));

    expect(screen.getByTestId("mcp-grant-lease-btn")).not.toBeDisabled();
    await act(async () => {
      fireEvent.click(screen.getByTestId("mcp-grant-lease-btn"));
    });
    expect(mock.spies.promptAndGrantSubKeyLease).toHaveBeenCalledWith({
      subKeyId: "vk-agent-dev",
      ttlSeconds: 900,
    });
    await waitFor(() => {
      expect(
        screen.getByTestId("mcp-lease-row-lease-granted-vk-agent-dev"),
      ).toHaveTextContent("Agent 开发密钥");
    });

    // Stdio native confirmation creation flow:
    // Step A: User cancels native dialog -> upsertStdioServer MUST NOT be called!
    mock.spies.promptConfirmStdioServer.mockResolvedValueOnce({
      cancelled: true,
      handleId: "",
      planHash: "",
    });
    fireEvent.click(screen.getByTestId("mcp-add-stdio-toggle-btn"));
    expect(screen.getByTestId("mcp-stdio-form-collapse")).toHaveAttribute(
      "data-open",
      "true",
    );
    fireEvent.change(screen.getByTestId("mcp-stdio-server-id"), {
      target: { value: "local-fs" },
    });
    fireEvent.change(screen.getByTestId("mcp-stdio-name"), {
      target: { value: "本地文件系统" },
    });
    fireEvent.change(screen.getByTestId("mcp-stdio-command"), {
      target: { value: "npx" },
    });
    fireEvent.change(screen.getByTestId("mcp-stdio-args"), {
      target: { value: "-y @mcp/fs /workspace" },
    });
    await act(async () => {
      fireEvent.click(screen.getByTestId("mcp-stdio-submit-btn"));
    });
    expect(mock.spies.promptConfirmStdioServer).toHaveBeenCalledTimes(1);
    expect(mock.spies.upsertStdioServer).toHaveBeenCalledTimes(0);

    // Step B: User confirms native dialog -> consumes handleId via upsertStdioServer and adds server row!
    await act(async () => {
      fireEvent.click(screen.getByTestId("mcp-stdio-submit-btn"));
    });
    expect(mock.spies.promptConfirmStdioServer).toHaveBeenCalledTimes(2);
    expect(mock.spies.upsertStdioServer).toHaveBeenCalledWith({
      serverId: "local-fs",
      name: "本地文件系统",
      enabled: true,
      command: "npx",
      args: ["-y", "@mcp/fs", "/workspace"],
      confirmHandleId: "l3-stdio-confirm-handle-1",
    });
    await waitFor(() => {
      expect(screen.getByTestId("mcp-server-row-local-fs")).toBeInTheDocument();
    });
  });
});
