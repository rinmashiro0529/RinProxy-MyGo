import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  hasTrailingUnclosedFence,
  OfflineMarkdown,
} from "@/components/markdown/offline-markdown";
import {
  resetDesktopBridgeClient,
  setDesktopBridgeClient,
} from "@/lib/bridge-client";
import { useToastStore } from "@/stores/toast-store";

const SAMPLE_MARKDOWN = `
## 离线渲染测试标题

| 指标 | 读数 |
| :--- | ---: |
| Codex Primary | 125.0% |
| CAP Sequence | 18446744073709551615 |

行内公式 $E = mc^2$ 与块级公式：

$$
\\sum_{k=1}^{n} k = \\frac{n(n+1)}{2}
$$

![remote](https://example.com/tracker.png)

<script>window.__injected = 1;</script>

\`\`\`typescript
const epoch: number = 42;
\`\`\`
`;

describe("OfflineMarkdown (GFM + KaTeX + Shiki + unclosed fence + XSS/remote block)", () => {
  it("renders GFM table, KaTeX math nodes, Shiki tokens, and blocks raw HTML / remote images", async () => {
    const { container } = render(<OfflineMarkdown content={SAMPLE_MARKDOWN} />);

    // GFM Table
    expect(container.querySelector("table")).not.toBeNull();
    expect(screen.getByText("125.0%")).toBeInTheDocument();

    // KaTeX inline & display math nodes
    expect(container.querySelectorAll(".katex").length).toBeGreaterThanOrEqual(2);
    expect(container.querySelector(".katex-display")).not.toBeNull();

    // Remote image intercepted without <img src="https://...">
    expect(container.querySelector('img[src^="https://"]')).toBeNull();
    expect(
      screen.getByText(/已按离线安全策略拦截外链图片/),
    ).toBeInTheDocument();

    // Raw <script> is never mounted as an executable script tag
    expect(container.querySelector("script")).toBeNull();

    // Shiki pure-JS offline highlighting completes asynchronously
    await waitFor(() => {
      const codeEl = container.querySelector('code[data-highlighted="shiki"]');
      expect(codeEl).not.toBeNull();
      expect(codeEl?.querySelectorAll(".shiki-token").length).toBeGreaterThan(0);
    });
  });

  it("detects trailing unclosed streaming code fences with pulse indicator and renders stream caret only while streaming (INV-020 / INV-024)", () => {
    const unclosed = "说明段落\n\n```go\nfunc main() {\n  println(1)";
    expect(hasTrailingUnclosedFence(unclosed)).toBe(true);
    expect(hasTrailingUnclosedFence(`${unclosed}\n\`\`\``)).toBe(false);

    const { container, rerender } = render(
      <OfflineMarkdown content={unclosed} isStreaming={true} />,
    );
    expect(
      screen.getByText(/未闭合流式围栏 · 仅源码展示/),
    ).toBeInTheDocument();
    // Unclosed fence shows generating pulse indicator instead of misleading Lock icon.
    expect(screen.getByTestId("code-streaming-indicator")).toHaveTextContent("生成中");
    expect(screen.queryByTestId("code-safety-lock")).toBeNull();
    expect(screen.getAllByTestId("markdown-stream-caret")).toHaveLength(1);
    expect(
      container.querySelector('[data-testid="markdown-code-block"]'),
    ).toHaveAttribute("data-fence-state", "unclosed");
    expect(container.querySelector('code[data-highlighted="shiki"]')).toBeNull();

    // INV-020: Once streaming stops/interrupts (`isStreaming=false`), stream caret disappears immediately.
    rerender(<OfflineMarkdown content={unclosed} isStreaming={false} />);
    expect(screen.queryByTestId("markdown-stream-caret")).toBeNull();
    expect(screen.getByTestId("code-streaming-indicator")).toHaveTextContent("未闭合源码");

    // Plain streaming paragraph shows a single inline `.stream-caret`, and removes it when completed.
    rerender(<OfflineMarkdown content="正在流式输出正文" isStreaming={true} />);
    expect(screen.getAllByTestId("markdown-stream-caret")).toHaveLength(1);
    rerender(<OfflineMarkdown content="正在流式输出正文" isStreaming={false} />);
    expect(screen.queryByTestId("markdown-stream-caret")).toBeNull();
  });

  it("collapses code blocks longer than 30 lines behind 展开全部 N 行, and toggles wrapping", () => {
    const longCode = Array.from({ length: 40 }, (_, i) => `line_${i + 1} = ${i + 1}`).join("\n");
    const shortCode = Array.from({ length: 30 }, (_, i) => `short_${i + 1}`).join("\n");
    render(
      <OfflineMarkdown content={`\`\`\`text\n${longCode}\n\`\`\`\n\n\`\`\`text\n${shortCode}\n\`\`\``} />,
    );

    const [longBlock, shortBlock] = screen.getAllByTestId("markdown-code-block");
    expect(longBlock).toHaveAttribute("data-collapsed", "true");
    expect(longBlock).toHaveTextContent("line_12 = 12");
    expect(longBlock).not.toHaveTextContent("line_40 = 40");
    // Exactly 30 lines stays expanded with no collapse control.
    expect(shortBlock).toHaveAttribute("data-collapsed", "false");
    expect(shortBlock).toHaveTextContent("short_30");
    expect(within(shortBlock!).queryByTestId("code-collapse-button")).toBeNull();

    fireEvent.click(within(longBlock!).getByRole("button", { name: "展开全部 40 行" }));
    expect(longBlock).toHaveAttribute("data-collapsed", "false");
    expect(longBlock).toHaveTextContent("line_40 = 40");

    fireEvent.click(within(longBlock!).getByTestId("code-collapse-button"));
    expect(longBlock).toHaveAttribute("data-collapsed", "true");

    const wrapBtn = within(longBlock!).getByTestId("code-wrap-button");
    expect(wrapBtn).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(wrapBtn);
    expect(wrapBtn).toHaveAttribute("aria-pressed", "true");
    expect(longBlock!.querySelector("pre")).toHaveClass("whitespace-pre-wrap");
  });

  afterEach(() => {
    resetDesktopBridgeClient();
    useToastStore.getState().resetToastsForTest();
  });

  it("never renders external links as navigable anchors and routes clicks to DesktopBridgePort.openExternalLink without window.open", async () => {
    const openExternalLink = vi
      .fn()
      .mockResolvedValueOnce({ status: "opened" })
      .mockResolvedValueOnce({ status: "cancelled" })
      .mockResolvedValueOnce({ status: "rejected" })
      .mockResolvedValueOnce({ status: "unavailable" });
    setDesktopBridgeClient({
      isAvailable: () => true,
      getState: vi.fn(),
      setSharingEnabled: vi.fn(),
      handleDeepLink: vi.fn(),
      openExternalLink,
      sendTestNotification: vi.fn(),
      watch: () => () => {},
    });
    const windowOpenSpy = vi.spyOn(window, "open").mockImplementation(() => null);

    try {
      const { container } = render(
        <OfflineMarkdown content="参见 [官方文档](https://example.com/docs?a=1) 了解详情。" />,
      );
      expect(container.querySelector("a")).toBeNull();
      const linkBtn = screen.getByTestId("markdown-blocked-link");
      expect(linkBtn).toHaveTextContent("官方文档");

      // 1. opened -> invokes host openExternalLink, never window.open.
      fireEvent.click(linkBtn);
      await waitFor(() => {
        expect(openExternalLink).toHaveBeenCalledWith("https://example.com/docs?a=1");
      });
      expect(windowOpenSpy).not.toHaveBeenCalled();

      // 2. cancelled -> quiet (no toast).
      fireEvent.click(linkBtn);
      await waitFor(() => {
        expect(openExternalLink).toHaveBeenCalledTimes(2);
      });
      expect(useToastStore.getState().toasts).toHaveLength(0);

      // 3. rejected -> error toast explaining rejection.
      fireEvent.click(linkBtn);
      await waitFor(() => {
        expect(openExternalLink).toHaveBeenCalledTimes(3);
        expect(
          useToastStore.getState().toasts.some((t) => t.tone === "error"),
        ).toBe(true);
      });

      // 4. unavailable -> copy hint info toast.
      useToastStore.getState().resetToastsForTest();
      fireEvent.click(linkBtn);
      await waitFor(() => {
        expect(openExternalLink).toHaveBeenCalledTimes(4);
        expect(
          useToastStore.getState().toasts.some((t) => t.tone === "info" && t.message.includes("复制链接")),
        ).toBe(true);
      });
      expect(windowOpenSpy).not.toHaveBeenCalled();
    } finally {
      windowOpenSpy.mockRestore();
    }
  });
});
