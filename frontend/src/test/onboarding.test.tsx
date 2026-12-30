import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/app";
import type {
  ConnectionEvent,
  ConnectionReceipt,
  ConnectionSnapshot,
  ConnectRequest,
  InferenceState,
  KeyChoices,
  Model,
  SecretInputResult,
} from "@/bindings/system";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness } from "./helpers/shell-harness";

/** Must match the shell harness quota epoch so connection frames are never stale (INV-033). */
const EPOCH = "5";
const MODELS: Model[] = [{ id: "gpt-5-codex", owned_by: "openai", max_output_tokens: 32768, contextWindow: 0 }];

const UNCONFIGURED: ConnectionSnapshot = {
  state: "unconfigured",
  epoch: EPOCH,
  credentialRevision: "0",
  seq: "1",
  serverAddress: "",
  candidateAddress: "",
  intentId: "",
  isRememberedInVault: false,
  lastAttempt: "none",
  lastError: "",
  tainted: false,
};

function createOnboardingHarness() {
  const shell = createShellHarness();
  let conn = UNCONFIGURED;
  let seq = 1;
  const listeners = new Set<(ev: ConnectionEvent) => void>();
  const emit = (patch: Partial<ConnectionSnapshot>) => {
    seq += 1;
    conn = { ...conn, ...patch, seq: String(seq) };
    for (const fn of listeners) {
      fn({ version: 1, epoch: conn.epoch, operationId: conn.intentId, seq: conn.seq, kind: "snapshot", payload: conn });
    }
  };

  let inference: InferenceState = {
    epoch: EPOCH,
    credentialRevision: "0",
    bound: false,
    options: [],
    models: [],
    modelId: "",
    effort: "automatic",
  };

  const spies = {
    promptManagementKey: vi.fn(
      async (_serverAddress: string): Promise<SecretInputResult> => ({
        cancelled: false,
        handleId: "hdl-onboarding-sensitive-1",
        hint: "••••7c9a",
      }),
    ),
    connect: vi.fn(async (req: ConnectRequest): Promise<ConnectionReceipt> => {
      emit({ state: "connecting", candidateAddress: req.serverAddress, intentId: "intent-1", lastAttempt: "validating" });
      return { epoch: EPOCH, operationId: "intent-1", intentId: "intent-1" };
    }),
    cancelConnect: vi.fn(async (_intentId: string) => {}),
    discoverInferenceKeys: vi.fn(async (): Promise<KeyChoices> => {
      inference = { ...inference, options: [{ optionId: "opt-a", hint: "••••a1b2" }] };
      return { selected: false, options: inference.options };
    }),
    selectInferenceKey: vi.fn(async (_optionId: string) => {
      inference = { ...inference, bound: true };
    }),
    refreshModels: vi.fn(async () => {
      inference = { ...inference, models: MODELS, modelId: MODELS[0]!.id };
      return MODELS;
    }),
  };

  const client: WorkspaceBridgeClient = {
    ...shell.client,
    connection: {
      isAvailable: () => true,
      getSnapshot: async () => conn,
      restoreSaved: async () => conn,
      promptManagementKey: (addr) => spies.promptManagementKey(addr),
      connect: (req) => spies.connect(req),
      cancelConnect: (id) => spies.cancelConnect(id),
      forgetConnection: async () => {},
      watch(onEvent) {
        listeners.add(onEvent);
        queueMicrotask(() => {
          if (listeners.has(onEvent)) {
            onEvent({ version: 1, epoch: conn.epoch, operationId: "", seq: conn.seq, kind: "snapshot", payload: conn });
          }
        });
        return () => {
          listeners.delete(onEvent);
        };
      },
    },
    chat: {
      ...shell.client.chat!,
      getInferenceState: async () => ({ ...inference }),
      discoverInferenceKeys: () => spies.discoverInferenceKeys(),
      selectInferenceKey: (id) => spies.selectInferenceKey(id),
      refreshModels: () => spies.refreshModels(),
      selectModel: async (modelId, effort) => {
        inference = { ...inference, modelId, effort };
      },
    },
  };

  return { client, spies, emit };
}

const noPasswordInputs = () => {
  expect(document.querySelector('input[type="password"]')).toBeNull();
};

async function renderOnboarding(harness: ReturnType<typeof createOnboardingHarness>) {
  setWorkspaceBridgeClient(harness.client);
  const view = render(<App />);
  const flow = await screen.findByTestId("onboarding-flow");
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
  noPasswordInputs();
  return { ...view, flow };
}

async function completeSteps1And2(serverUrl: string) {
  fireEvent.change(screen.getByLabelText("CPA 服务器 HTTPS 地址"), { target: { value: serverUrl } });
  await waitFor(() => {
    expect(screen.getByTestId("onboarding-next-btn")).not.toBeDisabled();
  });
  fireEvent.click(screen.getByTestId("onboarding-next-btn"));
  await waitFor(() => {
    expect(screen.getByTestId("onboarding-flow")).toHaveAttribute("data-step", "2");
  });
  noPasswordInputs();
  fireEvent.click(screen.getByTestId("onboarding-prompt-key-btn"));
  // Native key entry automatically advances to step ③ and starts verification
  await waitFor(() => {
    expect(screen.getByTestId("onboarding-flow")).toHaveAttribute("data-step", "3");
    expect(screen.getByTestId("onboarding-connecting")).toBeInTheDocument();
  });
}

describe("first-run onboarding (E3): server → native key window → verify → inference key", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest({ onboardingDismissed: false });
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  it("walks the full 4-step flow with zero password inputs and lands on chat", async () => {
    const harness = createOnboardingHarness();
    const { container } = await renderOnboarding(harness);
    expect(screen.getByTestId("onboarding-flow")).toHaveAttribute("data-step", "1");
    expect(screen.getByTestId("onboarding-next-btn")).toBeDisabled();

    // ① live normalized preview
    fireEvent.change(screen.getByLabelText("CPA 服务器 HTTPS 地址"), {
      target: { value: "https://cpa.example.com/v0/management/" },
    });
    expect(screen.getByTestId("onboarding-server-normalized-preview")).toHaveTextContent("https://cpa.example.com");

    // ② native secure window only -> auto-verifies on step ③; raw handle never reaches DOM
    await completeSteps1And2("https://cpa.example.com/v0/management/");
    expect(harness.spies.promptManagementKey).toHaveBeenCalledWith("https://cpa.example.com/v0/management/");
    expect(container.textContent).not.toContain("hdl-onboarding-sensitive-1");
    noPasswordInputs();

    // ③ verify: connecting is shown and cancellable without extra click
    await waitFor(() => {
      expect(harness.spies.connect).toHaveBeenCalledWith({
        serverAddress: "https://cpa.example.com/v0/management/",
        secretHandleId: "hdl-onboarding-sensitive-1",
        remember: true,
      });
      expect(screen.getByTestId("onboarding-connecting")).toBeInTheDocument();
      expect(screen.getByTestId("onboarding-cancel-connect-btn")).not.toBeDisabled();
    });
    noPasswordInputs();

    act(() => {
      harness.emit({
        state: "connected",
        credentialRevision: "1",
        serverAddress: "https://cpa.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
      });
    });

    // ④ inference key: auto-discovers on entering step 4; opaque optionId only
    const step4 = await screen.findByTestId("onboarding-step-inference");
    expect(step4).toHaveTextContent("已连接 https://cpa.example.com");
    await waitFor(() => {
      expect(harness.spies.discoverInferenceKeys).toHaveBeenCalledTimes(1);
    });
    expect(screen.getByTestId("onboarding-finish-btn")).toBeDisabled();
    fireEvent.click(await within(step4).findByTestId("onboarding-key-option-opt-a"));
    fireEvent.click(within(step4).getByTestId("onboarding-bind-key-btn"));
    await waitFor(() => {
      expect(harness.spies.selectInferenceKey).toHaveBeenCalledWith("opt-a");
      expect(harness.spies.refreshModels).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId("onboarding-finish-btn")).not.toBeDisabled();
    });
    expect(screen.getByTestId("onboarding-inference-ready")).toHaveTextContent("✓ 已就绪对话调用密钥");
    noPasswordInputs();

    fireEvent.click(screen.getByTestId("onboarding-finish-btn"));
    expect(screen.queryByTestId("onboarding-flow")).toBeNull();
    expect(useNavigationStore.getState().activeWorkspace).toBe("chat");
    expect(useNavigationStore.getState().onboardingDismissed).toBe(true);
  });

  it("step ④ auto-binds a single discovered dialogue key and enables finish immediately", async () => {
    const harness = createOnboardingHarness();
    harness.spies.discoverInferenceKeys.mockImplementationOnce(async () => {
      await harness.spies.selectInferenceKey("opt-single");
      return {
        selected: true,
        options: [{ optionId: "opt-single", hint: "••••99f0" }],
      };
    });

    await renderOnboarding(harness);
    await completeSteps1And2("https://cpa-single.example.com");
    act(() => {
      harness.emit({
        state: "connected",
        credentialRevision: "1",
        serverAddress: "https://cpa-single.example.com",
        candidateAddress: "",
        intentId: "",
        isRememberedInVault: true,
        lastAttempt: "accepted",
      });
    });

    await screen.findByTestId("onboarding-step-inference");
    await waitFor(() => {
      expect(harness.spies.discoverInferenceKeys).toHaveBeenCalledTimes(1);
      expect(harness.spies.refreshModels).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId("onboarding-inference-ready")).toHaveTextContent(
        "✓ 已自动就绪对话调用密钥",
      );
      expect(screen.getByTestId("onboarding-finish-btn")).not.toBeDisabled();
    });
    noPasswordInputs();
  });

  it("step ② cancel keeps the key unset and never connects", async () => {
    const harness = createOnboardingHarness();
    await renderOnboarding(harness);
    fireEvent.change(screen.getByLabelText("CPA 服务器 HTTPS 地址"), {
      target: { value: "https://cpa.example.com" },
    });
    fireEvent.click(screen.getByTestId("onboarding-next-btn"));

    harness.spies.promptManagementKey.mockResolvedValueOnce({ cancelled: true, handleId: "", hint: "" });
    fireEvent.click(screen.getByTestId("onboarding-prompt-key-btn"));
    await waitFor(() => {
      expect(screen.getByTestId("onboarding-prompt-notice")).toHaveTextContent("已取消输入服务管理密钥。");
    });
    expect(screen.getByTestId("onboarding-key-badge")).toHaveTextContent("尚未输入密钥");
    expect(screen.getByTestId("onboarding-submit-btn")).toBeDisabled();
    expect(screen.getByTestId("onboarding-flow")).toHaveAttribute("data-step", "2");
    expect(useWorkspaceStore.getState().pendingSecret).toBeNull();
    expect(harness.spies.connect).not.toHaveBeenCalled();
    noPasswordInputs();
  });

  it("step ③ cancel / failure retains the previous state and offers a retry (INV-003)", async () => {
    const harness = createOnboardingHarness();
    await renderOnboarding(harness);
    await completeSteps1And2("https://cpa-bad.example.com");
    await waitFor(() => {
      expect(screen.getByTestId("onboarding-cancel-connect-btn")).not.toBeDisabled();
    });

    // Cancel passes the exact intent id
    fireEvent.click(screen.getByTestId("onboarding-cancel-connect-btn"));
    await waitFor(() => {
      expect(harness.spies.cancelConnect).toHaveBeenCalledWith("intent-1");
    });

    // Core settles the attempt as failed: nothing is fabricated as connected
    act(() => {
      harness.emit({
        state: "unconfigured",
        candidateAddress: "",
        intentId: "",
        lastAttempt: "failed",
        lastError: "managementUnauthorized",
      });
    });
    const failure = await screen.findByTestId("onboarding-connect-failed");
    expect(failure).toHaveTextContent("服务管理密钥无效或已过期");
    expect(failure).toHaveTextContent("managementUnauthorized");
    expect(screen.getByTestId("onboarding-flow")).toHaveAttribute("data-step", "3");

    const ws = useWorkspaceStore.getState();
    expect(ws.connectionSnapshot.state).toBe("unconfigured");
    expect(ws.connectionSnapshot.serverAddress).toBe("");
    expect(ws.serverDraft).toBe("https://cpa-bad.example.com");
    expect(ws.pendingSecret).toBeNull();
    expect(useNavigationStore.getState().onboardingDismissed).toBe(false);

    // Retry path: back to the key step (fresh key required), then the address is still there
    fireEvent.click(screen.getByTestId("onboarding-retry-key-btn"));
    expect(screen.getByTestId("onboarding-flow")).toHaveAttribute("data-step", "2");
    expect(screen.getByTestId("onboarding-key-badge")).toHaveTextContent("尚未输入密钥");
    fireEvent.click(screen.getByRole("button", { name: "上一步" }));
    expect(screen.getByLabelText("CPA 服务器 HTTPS 地址")).toHaveValue("https://cpa-bad.example.com");
    noPasswordInputs();
  });

  it("暂不连接 dismisses for the session and reveals the workspace", async () => {
    const harness = createOnboardingHarness();
    await renderOnboarding(harness);
    const laterBtn = screen.getByTestId("onboarding-later-btn");
    expect(laterBtn).toHaveTextContent("暂不连接");
    fireEvent.click(laterBtn);
    expect(screen.queryByTestId("onboarding-flow")).toBeNull();
    expect(useNavigationStore.getState().onboardingDismissed).toBe(true);
    expect(screen.getByTestId("top-bar")).toBeInTheDocument();
    expect(screen.getByTestId("left-rail")).toBeInTheDocument();
    expect(useNavigationStore.getState().activeLens).toBe("studio");
  });

  it("is not shown for configured launches or outside the host, and real launches start undismissed", async () => {
    // Connected launch -> marked dismissed, never shown (forgetting later will not re-open it)
    const shell = createShellHarness();
    setWorkspaceBridgeClient(shell.client);
    const view = render(<App />);
    await waitFor(() => {
      expect(useNavigationStore.getState().onboardingDismissed).toBe(true);
    });
    expect(screen.queryByTestId("onboarding-flow")).toBeNull();
    view.unmount();

    // Offline preview (no host) -> never shown
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useNavigationStore.getState().resetNavigationForTest({ onboardingDismissed: false });
    render(<App />);
    await waitFor(() => {
      expect(useWorkspaceStore.getState().initialized).toBe(true);
    });
    expect(screen.queryByTestId("onboarding-flow")).toBeNull();

    // A fresh store (real app start) defaults to showing the guide
    vi.resetModules();
    const fresh = await import("@/stores/navigation-store");
    expect(fresh.useNavigationStore.getState().onboardingDismissed).toBe(false);
  });
});
