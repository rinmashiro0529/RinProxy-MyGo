import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { App } from "@/app";
import {
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { useChatStore } from "@/stores/chat-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";
import { createShellHarness, makeShellSummary } from "./helpers/shell-harness";

function gotoStudio() {
  fireEvent.click(
    within(screen.getByTestId("lens-switcher")).getByRole("button", {
      name: "对话",
    }),
  );
}

function gotoNexusCabin(
  label: "额度与账号" | "用量与日志" | "本机代理" | "服务管理",
) {
  fireEvent.click(
    within(screen.getByTestId("lens-switcher")).getByRole("button", {
      name: "控制台",
    }),
  );
  fireEvent.click(
    within(screen.getByRole("navigation", { name: "主工作区导航" })).getByRole(
      "button",
      { name: label },
    ),
  );
}

describe("workspace keep-alive (5A-Refined Studio <-> Nexus)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useChatStore.getState().resetChatForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useChatStore.getState().resetChatForTest();
  });

  it("preserves the chat composer DOM identity, draft, and single chat watch Channel across Studio -> Nexus -> Studio without display:none hidden attribute", async () => {
    const harness = createShellHarness({
      summaries: [makeShellSummary({ id: "conv-go", title: "Go 并发协调器设计" })],
    });
    setWorkspaceBridgeClient(harness.client);

    const { unmount } = render(<App />);
    await waitFor(() => {
      expect(screen.getByTestId("chat-host-workspace")).toBeInTheDocument();
    });
    expect(harness.chatWatchOpenCount()).toBe(1);

    const textarea = screen.getByLabelText("对话消息输入框");
    fireEvent.change(textarea, { target: { value: "草稿：分析限流设计" } });

    gotoNexusCabin("额度与账号");
    const studioPanel = document.querySelector('[data-lens-panel="studio"]');
    const nexusPanel = document.querySelector('[data-lens-panel="nexus"]');
    expect(studioPanel).toHaveAttribute("data-active", "false");
    expect(studioPanel).toHaveAttribute("aria-hidden", "true");
    // No broken display:none hidden={!active} fake transition hack:
    expect(studioPanel).not.toHaveAttribute("hidden");
    expect(studioPanel).toHaveClass("stage-layer-inactive");
    expect(nexusPanel).toHaveAttribute("data-active", "true");

    gotoNexusCabin("用量与日志");
    gotoStudio();
    expect(studioPanel).toHaveAttribute("data-active", "true");
    expect(studioPanel).toHaveAttribute("aria-hidden", "false");
    expect(nexusPanel).toHaveAttribute("data-active", "false");

    // Same DOM node, same draft: ChatWorkspace was never unmounted.
    expect(screen.getByLabelText("对话消息输入框")).toBe(textarea);
    expect(textarea).toHaveValue("草稿：分析限流设计");

    // Keep-alive keeps the single chat watch open (no re-subscribe, no close) while inactive.
    expect(harness.chatWatchOpenCount()).toBe(1);
    expect(harness.chatWatchCloseCount()).toBe(0);

    unmount();
    expect(harness.chatWatchCloseCount()).toBeGreaterThanOrEqual(1);
  });

  it("mounts Nexus stage and Settings modal lazily on first visit only", () => {
    render(<App />);
    expect(document.querySelector('[data-lens-panel="studio"]')).not.toBeNull();
    expect(document.querySelector('[data-lens-panel="nexus"]')).toBeNull();
    expect(screen.queryByTestId("settings-modal-dialog")).toBeNull();

    // Opening Settings modal does not unnecessarily mount Nexus stage
    fireEvent.click(screen.getByTestId("topbar-settings-btn"));
    expect(screen.getByTestId("settings-modal-dialog")).toBeInTheDocument();
    expect(document.querySelector('[data-lens-panel="nexus"]')).toBeNull();

    // Closing modal and visiting Nexus mounts Nexus lazily
    fireEvent.click(screen.getByTestId("settings-modal-close-btn"));
    gotoNexusCabin("服务管理");
    expect(document.querySelector('[data-lens-panel="nexus"]')).not.toBeNull();
    expect(screen.getByTestId("nexus-cabin-nodes")).toBeInTheDocument();
  });
});
