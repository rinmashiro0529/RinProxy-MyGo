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
  CAPPageRequest,
  CAPQueryDTO,
  CAPQueryRequest,
  CAPRegionDTO,
  CAPSnapshotDTO,
  CAPWindowDTO,
  CAPWorkspaceSnapshot,
  ConnectionSnapshot,
  OperationReceipt,
} from "@/bindings/system";
import {
  USAGE_MORE_RANGES,
  USAGE_PRIMARY_RANGES,
} from "@/features/usage/usage-range-control";
import { UsageWorkspaceView } from "@/features/usage/usage-workspace";
import {
  type CAPBridgePort,
  type CapAccessMode,
  type CapRetryableResource,
  resetWorkspaceBridgeClient,
  setWorkspaceBridgeClient,
  type WorkspaceBridgeClient,
} from "@/lib/bridge-client";
import { findForbiddenUserTerms } from "@/lib/copy";
import { CAP_RANGE_OPTIONS, describeCapTruncatedReason } from "@/lib/formatters";
import { createInitialCapSnapshot, useCapStore } from "@/stores/cap-store";
import { useNavigationStore } from "@/stores/navigation-store";
import { useWorkspaceStore } from "@/stores/workspace-store";

function makeWindow(
  range: string,
  start = "2026-11-27T20:00:00Z",
  end = "2026-11-28T20:00:00Z",
): CAPWindowDTO {
  return { range, start, end };
}

function makeQuery(
  window: CAPWindowDTO,
  accessMode: CapAccessMode = "anonymous",
  offset: string | null = null,
  limit: string | null = null,
): CAPQueryDTO {
  return { window, accessMode, offset, limit };
}

function makeSnapshot(
  window: CAPWindowDTO,
  overrides: Partial<CAPSnapshotDTO> = {},
): CAPSnapshotDTO {
  const query = overrides.query ?? makeQuery(window, "anonymous");
  return {
    window,
    query,
    schemaVersion: "1",
    generatedAt: window.end,
    range: window.range,
    lastUsed: window.end,
    retainedSince: "2026-01-01T00:00:00Z",
    coverage: "covered",
    bucketSeconds: "3600",
    currency: "USD",
    estimateBasis: "price_book",
    priceBookRevision: "7",
    total: null,
    offset: null,
    limit: null,
    summary: null,
    models: [],
    monthlyModels: [],
    series: [],
    modelSeries: [],
    items: [],
    missingPrices: [],
    sources: ["[redacted]"],
    completeness: "",
    truncatedReason: "",
    ...overrides,
  };
}

function makeReadyRegion(snapshot: CAPSnapshotDTO): CAPRegionDTO {
  return {
    status: "ready",
    operationId: "",
    snapshot,
    requestedQuery: snapshot.query,
    error: null,
  };
}

interface MockCapHarness {
  client: WorkspaceBridgeClient;
  emitCap: (snapshot: CAPWorkspaceSnapshot) => void;
  closeCapStreamFromServer: () => void;
  capWatchCloseCount: () => number;
  spies: {
    getCapSnapshot: ReturnType<
      typeof vi.fn<() => Promise<CAPWorkspaceSnapshot>>
    >;
    setAccessMode: ReturnType<
      typeof vi.fn<(mode: CapAccessMode) => Promise<CAPWorkspaceSnapshot>>
    >;
    loadOverview: ReturnType<
      typeof vi.fn<(req: CAPQueryRequest) => Promise<OperationReceipt>>
    >;
    loadGroupsPage: ReturnType<
      typeof vi.fn<(req: CAPPageRequest) => Promise<OperationReceipt>>
    >;
    loadRequestsPage: ReturnType<
      typeof vi.fn<(req: CAPPageRequest) => Promise<OperationReceipt>>
    >;
    retryResource: ReturnType<
      typeof vi.fn<(resource: CapRetryableResource) => Promise<OperationReceipt>>
    >;
    cancelOperation: ReturnType<
      typeof vi.fn<(epoch: string, operationId: string) => Promise<void>>
    >;
  };
}

function createMockCapHarness(options?: {
  epoch?: string;
  initialCap?: CAPWorkspaceSnapshot;
}): MockCapHarness {
  const epoch = options?.epoch ?? "500";
  const connectedSnapshot: ConnectionSnapshot = {
    state: "connected",
    epoch,
    credentialRevision: "1",
    seq: "1",
    serverAddress: "https://cpa-cap.example.internal",
    candidateAddress: "",
    intentId: "",
    isRememberedInVault: true,
    lastAttempt: "accepted",
    lastError: "",
    tainted: false,
  };

  let currentCap: CAPWorkspaceSnapshot =
    options?.initialCap ?? createInitialCapSnapshot(epoch);

  const capListeners = new Set<{
    onSnapshot: (s: CAPWorkspaceSnapshot) => void;
    onDone?: (err?: unknown) => void;
  }>();
  let capWatchClosed = 0;

  const spies = {
    getCapSnapshot: vi.fn(async () => currentCap),
    setAccessMode: vi.fn(
      async (mode: CapAccessMode): Promise<CAPWorkspaceSnapshot> => {
        const nextSeq = (BigInt(currentCap.seq) + 1n).toString();
        currentCap = {
          ...createInitialCapSnapshot(currentCap.epoch),
          seq: nextSeq,
          accessMode: mode,
          selectedRange: currentCap.selectedRange,
          monthlyOverview: currentCap.monthlyOverview,
        };
        return currentCap;
      },
    ),
    loadOverview: vi.fn(
      async (_req: CAPQueryRequest): Promise<OperationReceipt> => ({
        epoch: currentCap.epoch,
        operationId: "op-cap-overview-1",
      }),
    ),
    loadGroupsPage: vi.fn(
      async (_req: CAPPageRequest): Promise<OperationReceipt> => ({
        epoch: currentCap.epoch,
        operationId: "op-cap-groups-page-1",
      }),
    ),
    loadRequestsPage: vi.fn(
      async (_req: CAPPageRequest): Promise<OperationReceipt> => ({
        epoch: currentCap.epoch,
        operationId: "op-cap-requests-page-1",
      }),
    ),
    retryResource: vi.fn(
      async (_resource: CapRetryableResource): Promise<OperationReceipt> => ({
        epoch: currentCap.epoch,
        operationId: "op-cap-retry-1",
      }),
    ),
    cancelOperation: vi.fn(
      async (_epoch: string, _operationId: string): Promise<void> => {},
    ),
  };

  const emitCap = (snapshot: CAPWorkspaceSnapshot) => {
    currentCap = snapshot;
    for (const entry of capListeners) {
      entry.onSnapshot(snapshot);
    }
  };

  const closeCapStreamFromServer = () => {
    for (const entry of capListeners) {
      entry.onDone?.();
    }
  };

  const capPort: CAPBridgePort = {
    isAvailable: () => true,
    getSnapshot: () => spies.getCapSnapshot(),
    setAccessMode: (mode) => spies.setAccessMode(mode),
    loadOverview: (req) => spies.loadOverview(req),
    loadGroupsPage: (req) => spies.loadGroupsPage(req),
    loadRequestsPage: (req) => spies.loadRequestsPage(req),
    retryResource: (res) => spies.retryResource(res),
    cancelOperation: (ep, id) => spies.cancelOperation(ep, id),
    watch(onSnapshot, onDone) {
      const entry = { onSnapshot, onDone };
      capListeners.add(entry);
      queueMicrotask(() => {
        if (capListeners.has(entry)) {
          entry.onSnapshot(currentCap);
        }
      });
      return () => {
        capListeners.delete(entry);
        capWatchClosed += 1;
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
    cap: capPort,
  };

  return {
    client,
    emitCap,
    closeCapStreamFromServer,
    capWatchCloseCount: () => capWatchClosed,
    spies,
  };
}

describe("WP-10 CAP Analytics Workspace: Real CAPService Bridge & Invariants (INV-013..018, INV-033..035)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useCapStore.getState().resetCapForTest();
    useNavigationStore.getState().resetNavigationForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    useCapStore.getState().resetCapForTest();
  });

  it("shows honest offline host notice outside MyGo runtime while keeping pure-props UsageWorkspaceView usable", async () => {
    // 1. Outside MyGo host runtime -> explicit honest banner, zero fabricated connected CAP numbers
    const { unmount } = render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });

    await waitFor(() => {
      expect(screen.getByTestId("cap-host-unavailable")).toHaveTextContent(
        "当前为离线界面预览模式",
      );
    });
    expect(screen.getByTestId("cap-unconnected-guide")).toBeInTheDocument();
    unmount();

    // 2. Pure-props UsageWorkspaceView remains independently renderable for showcase/visual tests
    render(<UsageWorkspaceView selectedRange="24h" />);
    expect(screen.getByTestId("cap-usage-workspace")).toHaveTextContent("近 24 小时");
  });

  it("loads monthly overview (months:1) with includeSample=false, zero loadRequestsPage calls, prevents zero-usage display on noOverlap, and never reuses monthly snapshot after switching back to short range (INV-014/018)", async () => {
    const harness = createMockCapHarness();
    setWorkspaceBridgeClient(harness.client);

    render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });

    await screen.findByTestId("cap-range-control");
    // All 10 canonical ranges stay reachable (5 segmented + 5 in 更多), 86400 and days:1 distinct (INV-014)
    expect(
      [...USAGE_PRIMARY_RANGES, ...USAGE_MORE_RANGES].sort(),
    ).toEqual(CAP_RANGE_OPTIONS.map((o) => o.value).sort());
    const rangeGroup = screen.getByRole("group", { name: "时间范围" });
    expect(
      within(rangeGroup).getAllByRole("button").map((b) => b.textContent),
    ).toEqual(["1 小时", "6 小时", "24 小时", "7 天", "1 个月"]);

    // D6: entering the page with an idle overview auto-loads once; sampling defaults on (preferences)
    const samplingSwitch = screen.getByTestId("cap-include-sample-switch");
    expect(samplingSwitch).toHaveAttribute("aria-checked", "true");
    await waitFor(() => {
      expect(harness.spies.loadOverview).toHaveBeenCalledTimes(1);
      expect(harness.spies.loadOverview).toHaveBeenCalledWith({
        range: "86400",
        includeSample: true,
      });
    });
    harness.spies.loadOverview.mockClear();

    // Sampling is on, yet `months:1` MUST still pass includeSample: false!
    fireEvent.click(within(rangeGroup).getByRole("button", { name: "1 个月" }));

    await waitFor(() => {
      expect(harness.spies.loadOverview).toHaveBeenCalledTimes(1);
      expect(harness.spies.loadOverview).toHaveBeenCalledWith({
        range: "months:1",
        includeSample: false,
      });
    });
    expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(0);
    expect(harness.spies.loadGroupsPage).toHaveBeenCalledTimes(0);
    // Monthly ranges have no 请求明细 tab at all (INV-018)
    expect(screen.queryByRole("tab", { name: "请求明细" })).toBeNull();

    expect(screen.getByTestId("cap-monthly-banner")).toHaveTextContent(
      "月度汇总 · 不含请求明细与速度",
    );

    // 1. Emit `noOverlap` monthly snapshot (even with synthetic zero fields) -> must prompt out-of-retention and NEVER show zero usage!
    const monthWin = makeWindow(
      "months:1",
      "2026-10-28T20:00:00Z",
      "2026-11-28T20:00:00Z",
    );
    act(() => {
      harness.emitCap({
        ...createInitialCapSnapshot("500"),
        seq: "2",
        selectedRange: "months:1",
        monthlyOverview: true,
        initial: makeReadyRegion(
          makeSnapshot(monthWin, {
            retainedSince: "2026-12-01T00:00:00Z",
            coverage: "noOverlap",
            summary: {
              requests: "0",
              totalTokens: "0",
            },
            monthlyModels: [],
          }),
        ),
      });
    });

    expect(screen.getByTestId("cap-monthly-no-overlap")).toHaveTextContent(
      "所选时间超出服务保留期，没有可显示的历史数据",
    );
    // KPIs render "—" (unknown), never zero usage
    expect(screen.getByTestId("usage-kpi-requests")).toHaveAttribute("data-unknown", "true");
    expect(screen.getByTestId("usage-kpi-tokens")).toHaveAttribute("data-unknown", "true");
    expect(screen.getByTestId("cap-coverage-badge")).toHaveAttribute(
      "data-coverage",
      "noOverlap",
    );
    expect(screen.queryByTestId("cap-monthly-summary-grid")).toBeNull();
    expect(screen.queryByTestId("cap-monthly-models-table")).toBeNull();
    expect(
      screen.getByTestId("cap-monthly-view").querySelector("[data-exact-uint64]"),
    ).toBeNull();

    // 2. Emit `partial` monthly snapshot with exact UInt64.max and null unknown fields
    act(() => {
      harness.emitCap({
        ...createInitialCapSnapshot("500"),
        seq: "3",
        selectedRange: "months:1",
        monthlyOverview: true,
        initial: makeReadyRegion(
          makeSnapshot(monthWin, {
            retainedSince: "2026-11-10T00:00:00Z",
            coverage: "partial",
            summary: {
              requests: "1200",
              failedRequests: undefined,
              inputTokens: "18446744073709551615",
              outputTokens: "0",
              reasoningTokens: undefined,
              totalTokens: "18446744073709551615",
            },
            monthlyModels: [
              {
                model: "claude-sonnet-4-monthly",
                requests: "1200",
                failedRequests: undefined,
                inputTokens: "18446744073709551615",
                outputTokens: "0",
                reasoningTokens: undefined,
                totalTokens: "18446744073709551615",
              },
            ],
          }),
        ),
      });
    });

    expect(screen.getByTestId("cap-coverage-badge")).toHaveTextContent(
      "保留期部分覆盖",
    );
    expect(screen.getByTestId("cap-coverage-badge")).toHaveAttribute(
      "data-coverage",
      "partial",
    );
    const monthlyTable = screen.getByTestId("cap-monthly-models-table");
    expect(monthlyTable).toHaveTextContent("claude-sonnet-4-monthly");
    expect(
      monthlyTable.querySelector('[data-exact-uint64="18446744073709551615"]'),
    ).toHaveTextContent("18446744073709551615");
    // Compact KPI keeps the exact decimal string (pure string math, no Number rounding)
    expect(screen.getByTestId("usage-kpi-tokens")).toHaveAttribute(
      "data-exact-uint64",
      "18446744073709551615",
    );
    expect(screen.getByTestId("usage-kpi-tokens")).toHaveTextContent("18,446,744 万亿");

    // 3. Switch back to short range `days:1` (inside 更多) -> never reuses monthly model rows in short-range view!
    fireEvent.keyDown(screen.getByTestId("cap-range-more-btn"), { key: "Enter" });
    const moreItems = await screen.findAllByRole("menuitemradio");
    expect(moreItems.map((item) => item.getAttribute("data-range-value"))).toEqual([
      "1800",
      "days:1",
      "months:3",
      "months:6",
      "months:12",
    ]);
    expect(moreItems.map((item) => item.textContent)).toEqual([
      "30 分钟",
      "1 天（整日）",
      "3 个月",
      "6 个月",
      "12 个月",
    ]);
    fireEvent.click(screen.getByTestId("cap-range-option-days:1"));

    await waitFor(() => {
      expect(harness.spies.loadOverview).toHaveBeenLastCalledWith({
        range: "days:1",
        includeSample: true,
      });
    });
    expect(screen.getByTestId("cap-short-range-view")).toBeInTheDocument();
    expect(screen.queryByText("claude-sonnet-4-monthly")).toBeNull();
    expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(0);
  });

  it("isolates failed region (`costs`) while keeping other 3 regions live, preserves previous `snapshot.window` cost data + missingPrices, surfaces failed `requestedQuery` & anonymous 401 notice, and calls exact retryResource('costs') (INV-013/018)", async () => {
    const win24h = makeWindow(
      "86400",
      "2026-11-27T20:00:00Z",
      "2026-11-28T20:00:00Z",
    );
    const win7d = makeWindow(
      "604800",
      "2026-11-21T20:00:00Z",
      "2026-11-28T20:00:00Z",
    );

    // Initial state: all 4 regions succeeded on 24h (`86400`), then user switched to 7d (`604800`):
    // initial, trends, groups succeeded on 7d, while costs FAILED with 401 on 7d!
    const preserved24hCostsSnap = makeSnapshot(win24h, {
      currency: "USD",
      priceBookRevision: "19",
      summary: {
        totalUsd: 42.5,
        inputUsd: 12.25,
        outputUsd: 30.25,
        cacheReadUsd: 0,
        cacheCreationUsd: undefined,
        pricedRequests: "980",
        unpricedRequests: "25",
      },
      models: [
        {
          provider: "anthropic",
          model: "claude-sonnet-4",
          pricedRequests: "980",
          unpricedRequests: "0",
          inputUsd: 12.25,
          outputUsd: 30.25,
          totalUsd: 42.5,
        },
      ],
      missingPrices: [
        {
          provider: "openai-compatible-custom",
          model: "deepseek-r2-preview",
          requests: "18446744073709551615",
        },
      ],
    });

    const partialFailedSnapshot: CAPWorkspaceSnapshot = {
      epoch: "500",
      seq: "4",
      accessMode: "anonymous",
      selectedRange: "604800",
      monthlyOverview: false,
      initial: makeReadyRegion(
        makeSnapshot(win7d, {
          coverage: "covered",
          summary: {
            requests: "8900",
            failedRequests: "0",
            inputTokens: "4500000",
            outputTokens: "1200000",
            totalTokens: "5700000",
          },
        }),
      ),
      trends: makeReadyRegion(
        makeSnapshot(win7d, {
          bucketSeconds: "7200",
          modelSeries: [
            {
              hour: "2026-11-28T16:00:00Z",
              provider: "anthropic",
              model: "claude-sonnet-4",
              requests: "150",
              totalTokens: "240000",
            },
          ],
        }),
      ),
      groups: makeReadyRegion(
        makeSnapshot(win7d, {
          total: "120",
          offset: "0",
          limit: "50",
          items: [
            {
              provider: "anthropic",
              model: "claude-sonnet-4",
              stream: true,
              requests: "8900",
              failedRequests: undefined,
              inputTokens: "4500000",
              outputTokens: "1200000",
              reasoningTokens: "0",
              totalTokens: "5700000",
              averageLatencyNs: "1250000000",
            },
          ],
        }),
      ),
      costs: {
        status: "failed",
        operationId: "",
        snapshot: preserved24hCostsSnap,
        requestedQuery: makeQuery(win7d, "anonymous"),
        error: {
          code: "resourceRejected",
          scope: "capResource",
          status: 401,
          retryAt: "",
        },
      },
      requestsPage: {
        status: "idle",
        operationId: "",
        snapshot: null,
        requestedQuery: null,
        error: null,
      },
      sampleSummary: {
        status: "idle",
        operationId: "",
        snapshot: null,
        requestedQuery: null,
        error: null,
      },
    };

    const harness = createMockCapHarness({ initialCap: partialFailedSnapshot });
    setWorkspaceBridgeClient(harness.client);

    render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });

    // Wait for CAP workspace snapshot to render (7d KPIs from the `initial` region)
    await waitFor(() => {
      expect(screen.getByTestId("usage-kpi-requests")).toHaveAttribute(
        "data-exact-uint64",
        "8900",
      );
    });

    // Other 3 regions are ready on the 7d window and NOT blocked by costs failure
    for (const resource of ["initial", "trends", "groups"]) {
      expect(screen.queryByTestId(`cap-error-${resource}`)).toBeNull();
      expect(screen.queryByTestId(`cap-preserved-window-${resource}`)).toBeNull();
    }
    expect(screen.getByTestId("cap-groups-table")).toHaveTextContent(
      "claude-sonnet-4",
    );
    // A cost snapshot from another window is never mixed into the 7d KPI row
    expect(screen.getByTestId("usage-kpi-cost")).toHaveAttribute("data-unknown", "true");
    // D6: matching overview snapshot on mount -> no auto-load
    expect(harness.spies.loadOverview).toHaveBeenCalledTimes(0);

    // Costs region shows isolated failure + failed 7d requestedQuery + anonymous 401 notice + preserved 24h old window data!
    expect(screen.getByTestId("cap-error-costs")).toHaveAttribute(
      "data-error-code",
      "resourceRejected",
    );
    expect(screen.getByTestId("cap-failed-query-costs")).toHaveTextContent(
      "近 7 天",
    );
    expect(screen.getByTestId("cap-preserved-window-costs")).toHaveTextContent(
      "显示上次结果（近 24 小时",
    );
    expect(screen.getByTestId("cap-anon-restricted-costs")).toHaveTextContent(
      "匿名访问无权读取这部分数据，不会自动改用管理密钥",
    );
    // Failure copy keeps raw ISO timestamps and HTTP codes out of the page
    const usagePanel = document.querySelector('[data-workspace="usage"]');
    expect(findForbiddenUserTerms(usagePanel?.textContent ?? "")).toEqual([]);
    // Access mode was NEVER automatically switched to managementKey
    expect(screen.getByTestId("usage-access-banner")).toHaveTextContent(
      "当前为匿名访问，部分数据不可见",
    );
    expect(useCapStore.getState().capSnapshot.accessMode).toBe("anonymous");

    // Old 24h cost numbers & missingPrices table (with exact UInt64.max) remain visible!
    expect(screen.getByTestId("cap-costs-total-usd")).toHaveTextContent(
      "$42.50",
    );
    const missingTable = screen.getByTestId("cap-missing-prices-table");
    expect(missingTable).toHaveTextContent("deepseek-r2-preview");
    expect(
      missingTable.querySelector('[data-exact-uint64="18446744073709551615"]'),
    ).toHaveTextContent("18446744073709551615");

    // Clicking Retry inside costs calls retryResource("costs") exclusively
    fireEvent.click(screen.getByTestId("cap-retry-costs"));
    await waitFor(() => {
      expect(harness.spies.retryResource).toHaveBeenCalledTimes(1);
      expect(harness.spies.retryResource).toHaveBeenCalledWith("costs");
    });
  });

  it("paginates groups & requests with exact decimal strings, renders UInt64.max losslessly vs null unknown in 5,000-row virtual table, and presents truncated sampleSummary + dual TPS sample counts (INV-015/016/017)", async () => {
    // Unit check all 6 truncatedReason plain-Chinese translations (zero raw enum leakage)
    expect(describeCapTruncatedReason("duplicateSequence")).toBe(
      "存在重复的请求记录",
    );
    expect(describeCapTruncatedReason("totalDrift")).toBe(
      "翻页期间总条数发生变化",
    );
    expect(describeCapTruncatedReason("exceedsTotal")).toBe(
      "返回条数超出预期总量",
    );
    expect(describeCapTruncatedReason("shortPage")).toBe(
      "提前返回了不足一页的数据",
    );
    expect(describeCapTruncatedReason("pageLimit")).toBe(
      "已达到单次采样页数上限",
    );
    expect(describeCapTruncatedReason("byteReserve")).toBe(
      "已达到单次采样数据量上限",
    );

    const win = makeWindow("86400");
    // Build 5,000 real CAPRowDTO items for requestsPage with UInt64.max on item #0 and null/unknown vs "0"
    const fiveThousandItems = Array.from({ length: 5000 }, (_, i) => ({
      sequence:
        i === 0
          ? "18446744073709551615"
          : i === 1
            ? undefined
            : (18446744073709551615n - BigInt(i)).toString(),
      time: "2026-11-28T19:59:00Z",
      provider: i === 1 ? undefined : "openai",
      model: i === 1 ? undefined : "gpt-5-codex",
      stream: i === 1 ? undefined : true,
      failed: i === 2,
      inputTokens:
        i === 0 ? "18446744073709551615" : i === 1 ? undefined : "512",
      outputTokens: i === 0 ? "0" : i === 1 ? undefined : "256",
      reasoningTokens: i === 0 ? undefined : "0",
      latencyNs: i === 1 ? undefined : "850000000",
      totalUsd: i === 0 ? 0 : i === 1 ? undefined : 0.0125,
    }));

    const initialCap: CAPWorkspaceSnapshot = {
      ...createInitialCapSnapshot("500"),
      seq: "5",
      selectedRange: "86400",
      groups: makeReadyRegion(
        makeSnapshot(win, {
          query: makeQuery(win, "anonymous", "0", "50"),
          total: "18446744073709551615",
          offset: "0",
          limit: "50",
          items: [
            {
              provider: "openai",
              model: "gpt-5-codex",
              stream: undefined,
              requests: "18446744073709551615",
              failedRequests: undefined,
              inputTokens: "18446744073709551615",
              outputTokens: "0",
              reasoningTokens: undefined,
              totalTokens: undefined,
            },
          ],
        }),
      ),
      sampleSummary: makeReadyRegion(
        makeSnapshot(win, {
          total: "9200",
          completeness: "truncated",
          truncatedReason: "duplicateSequence",
          summary: {
            requests: "1000",
            failedRequests: undefined,
            outputTokens: "1000",
            endToEndTps: 31.25,
            endToEndSampleCount: "2",
            generationTps: undefined,
            generationSampleCount: "0",
          },
          models: [
            {
              provider: "openai",
              model: "gemini-2.5-pro",
              stream: true,
              requests: "2",
              failedRequests: "0",
              outputTokens: "1000",
              reasoningTokens: "200",
              endToEndTps: 31.25,
              endToEndSampleCount: "2",
              generationTps: undefined,
              generationSampleCount: "0",
            },
          ],
        }),
      ),
      requestsPage: makeReadyRegion(
        makeSnapshot(win, {
          query: makeQuery(win, "anonymous", "0", "50"),
          total: "18446744073709551615",
          offset: "0",
          limit: "50",
          items: fiveThousandItems,
        }),
      ),
    };

    const harness = createMockCapHarness({ initialCap });
    setWorkspaceBridgeClient(harness.client);

    const { container } = render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });

    await waitFor(() => {
      expect(screen.getByTestId("cap-groups-table")).toBeInTheDocument();
    });

    // 1. Exact UInt64.max in groups table & requests virtual table without float rounding; null -> "未知" (not "0")
    const groupsTable = screen.getByTestId("cap-groups-table");
    expect(
      groupsTable.querySelector('[data-exact-uint64="18446744073709551615"]'),
    ).toHaveTextContent("18446744073709551615");
    expect(within(groupsTable).getAllByText("未知").length).toBeGreaterThan(0);
    expect(
      groupsTable.querySelector('[data-exact-uint64="0"]'),
    ).toHaveTextContent("0");
    // Unknown cells render "—" (data-unknown), never a fabricated 0
    expect(groupsTable.querySelectorAll('[data-unknown="true"]').length).toBeGreaterThan(0);

    // 3a. Groups pagination passes exact decimal strings
    fireEvent.click(screen.getByTestId("cap-groups-next-btn"));
    await waitFor(() => {
      expect(harness.spies.loadGroupsPage).toHaveBeenCalledWith({
        offset: "50",
        limit: "50",
      });
    });

    // Request details + sampling live in the 请求明细 view; an already-loaded page is not re-fetched
    fireEvent.click(
      within(
        screen.getByRole("group", { name: "用量与日志视图切换" }),
      ).getByRole("button", { name: "请求明细" }),
    );
    await screen.findByTestId("cap-virtual-requests-section");
    expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(0);

    // 5,000-row virtualized requests table mounts < 40 rows while preserving UInt64.max
    const mountedRows = Number(
      screen.getByTestId("virtual-mounted-count").textContent,
    );
    expect(mountedRows).toBeGreaterThan(5);
    expect(mountedRows).toBeLessThan(40);

    const virtualSection = screen.getByTestId("cap-virtual-requests-section");
    const exactMaxCells = virtualSection.querySelectorAll(
      '[data-exact-uint64="18446744073709551615"]',
    );
    expect(exactMaxCells.length).toBeGreaterThanOrEqual(2);
    for (const cell of exactMaxCells) {
      expect(cell).toHaveTextContent("18446744073709551615");
    }
    expect(container.textContent).not.toContain("18446744073709552000");

    // 2. Bounded sampleSummary displays plain-Chinese truncated status + duplicateSequence reason and separate dual TPS sample counts
    expect(screen.getByTestId("cap-sample-completeness")).toHaveTextContent(
      "仅展示部分采样数据",
    );
    expect(screen.getByTestId("cap-sample-truncated-reason")).toHaveTextContent(
      "采样提前停止：存在重复的请求记录",
    );
    expect(screen.getByTestId("cap-sample-e2e-tps")).toHaveTextContent(
      "31.25 tok/s",
    );
    expect(screen.getByTestId("cap-e2e-sample-count")).toHaveAttribute(
      "data-exact-uint64",
      "2",
    );
    // Missing generationTps displays "未知" (NOT 0.00 tok/s) alongside known sample count "0"
    expect(screen.getByTestId("cap-sample-gen-tps")).toHaveTextContent("未知");
    expect(screen.getByTestId("cap-gen-sample-count")).toHaveAttribute(
      "data-exact-uint64",
      "0",
    );

    // 3b. Requests pagination passes exact decimal strings
    fireEvent.click(screen.getByTestId("cap-requests-next-btn"));
    await waitFor(() => {
      expect(harness.spies.loadRequestsPage).toHaveBeenCalledWith({
        offset: "50",
        limit: "50",
      });
    });

    // 4. Verify `singlePage` and `offsetUnverified` sample completeness badges + retryResource("groups" / "requests" / "sample")
    act(() => {
      harness.emitCap({
        ...initialCap,
        seq: "6",
        sampleSummary: makeReadyRegion(
          makeSnapshot(win, {
            total: "120",
            completeness: "singlePage",
            truncatedReason: "",
            summary: {
              requests: "120",
              endToEndTps: 45.2,
              endToEndSampleCount: "120",
              generationTps: 60.5,
              generationSampleCount: "118",
            },
          }),
        ),
      });
    });
    expect(screen.getByTestId("cap-sample-completeness")).toHaveTextContent(
      "已加载全部记录",
    );
    expect(screen.queryByTestId("cap-sample-truncated-reason")).toBeNull();

    act(() => {
      harness.emitCap({
        ...initialCap,
        seq: "7",
        groups: {
          status: "failed",
          operationId: "",
          snapshot: initialCap.groups.snapshot,
          requestedQuery: makeQuery(win, "anonymous", "50", "50"),
          error: {
            code: "rateLimited",
            scope: "capResource",
            status: 429,
            retryAt: "2026-11-28T20:01:00Z",
          },
        },
        requestsPage: {
          status: "failed",
          operationId: "",
          snapshot: initialCap.requestsPage.snapshot,
          requestedQuery: makeQuery(win, "anonymous", "50", "50"),
          error: {
            code: "timeout",
            scope: "capResource",
            status: 0,
            retryAt: "",
          },
        },
        sampleSummary: {
          status: "failed",
          operationId: "",
          snapshot: makeSnapshot(win, {
            total: "1200",
            completeness: "offsetUnverified",
            truncatedReason: "",
            summary: {
              requests: "1200",
              endToEndTps: 40,
              endToEndSampleCount: "1200",
              generationTps: 50,
              generationSampleCount: "1100",
            },
          }),
          requestedQuery: makeQuery(win, "anonymous", "0", "500"),
          error: {
            code: "network",
            scope: "capResource",
            status: 0,
            retryAt: "",
          },
        },
      });
    });

    expect(screen.getByTestId("cap-sample-completeness")).toHaveTextContent(
      "已达预期总量（分页期间数据可能有变动）",
    );
    fireEvent.click(screen.getByTestId("cap-retry-requests"));
    fireEvent.click(screen.getByTestId("cap-retry-sample"));

    fireEvent.click(
      within(
        screen.getByRole("group", { name: "用量与日志视图切换" }),
      ).getByRole("button", { name: "用量与费用" }),
    );
    expect(await screen.findByTestId("cap-failed-query-groups")).toHaveTextContent(
      "偏移 50 · 每页 50",
    );
    fireEvent.click(screen.getByTestId("cap-retry-groups"));

    await waitFor(() => {
      expect(harness.spies.retryResource).toHaveBeenCalledWith("groups");
      expect(harness.spies.retryResource).toHaveBeenCalledWith("requests");
      expect(harness.spies.retryResource).toHaveBeenCalledWith("sample");
    });
  });

  it("clears old projections on setAccessMode, passes exact (epoch, operationId) to cancelOperation, drops stale-epoch / out-of-order seq snapshots, and never re-fires load commands on remount (INV-013/033)", async () => {
    // Use epoch > Number.MAX_SAFE_INTEGER (2^53 + 1 = 9007199254740993) to prove exact BigInt guard
    const highEpoch = "9007199254740993";
    const staleAdjacentEpoch = "9007199254740992";
    const win = makeWindow("86400");

    const initialAnonReady: CAPWorkspaceSnapshot = {
      ...createInitialCapSnapshot(highEpoch),
      seq: "10",
      accessMode: "anonymous",
      selectedRange: "86400",
      initial: makeReadyRegion(
        makeSnapshot(win, {
          summary: {
            requests: "777",
            totalTokens: "99999",
          },
        }),
      ),
    };

    const harness = createMockCapHarness({
      epoch: highEpoch,
      initialCap: initialAnonReady,
    });
    setWorkspaceBridgeClient(harness.client);

    const { unmount } = render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });

    await waitFor(() => {
      expect(screen.getByTestId("usage-kpi-tokens")).toHaveAttribute(
        "data-exact-uint64",
        "99999",
      );
    });
    // The Usage page carries no segmented access-mode radio group, only the inline one-click upgrade banner
    expect(
      within(screen.getByTestId("cap-usage-workspace")).queryByRole("group", {
        name: "CAP 资源访问权限",
      }),
    ).toBeNull();
    // Entering short-range overview with `initial` ready and `groups` idle auto-loads first groups page once (LNK-07)
    await waitFor(() => {
      expect(harness.spies.loadGroupsPage).toHaveBeenCalledTimes(1);
      expect(harness.spies.loadGroupsPage).toHaveBeenCalledWith({
        offset: "0",
        limit: "50",
      });
    });

    // 1. Banner 「管理密钥访问」 switches accessMode anonymous -> managementKey inline without leaving Usage, clearing old projection completely
    fireEvent.click(screen.getByTestId("usage-access-banner-switch"));

    await waitFor(() => {
      expect(harness.spies.setAccessMode).toHaveBeenCalledWith("managementKey");
      expect(screen.queryByTestId("usage-access-banner")).toBeNull();
    });
    expect(useNavigationStore.getState().activeWorkspace).toBe("usage");
    expect(useCapStore.getState().capSnapshot.initial.snapshot).toBeNull();
    expect(screen.getByTestId("usage-kpi-tokens")).toHaveAttribute("data-unknown", "true");
    expect(screen.getByTestId("usage-kpi-tokens")).not.toHaveAttribute("data-exact-uint64");

    // 2. Late anonymous frame with duplicate/lower seq ("10" <= "11") or stale adjacent epoch (2^53 vs 2^53+1) is rejected!
    act(() => {
      harness.emitCap({
        ...initialAnonReady,
        epoch: highEpoch,
        seq: "10",
      });
      harness.emitCap({
        ...initialAnonReady,
        epoch: staleAdjacentEpoch,
        seq: "999",
      });
    });

    expect(useCapStore.getState().capSnapshot.accessMode).toBe("managementKey");
    expect(screen.queryByTestId("usage-access-banner")).toBeNull();
    expect(screen.getByTestId("usage-kpi-tokens")).toHaveAttribute("data-unknown", "true");
    expect(useCapStore.getState().capWatermark.droppedCount).toBeGreaterThanOrEqual(
      2,
    );

    // 3. Emit an in-flight loading state at seq "12" and verify cancelOperation(epoch, operationId) exact arguments
    act(() => {
      harness.emitCap({
        ...createInitialCapSnapshot(highEpoch),
        seq: "12",
        accessMode: "managementKey",
        selectedRange: "86400",
        trends: {
          status: "loading",
          operationId: "op-trends-inflight-42",
          snapshot: null,
          requestedQuery: makeQuery(win, "managementKey"),
          error: null,
        },
      });
    });

    fireEvent.click(screen.getByTestId("cap-cancel-trends"));
    await waitFor(() => {
      expect(harness.spies.cancelOperation).toHaveBeenCalledWith(
        highEpoch,
        "op-trends-inflight-42",
      );
    });

    // 4. Unmount & Re-mount: closes watch channel cleanly, re-subscribes via getSnapshot + watch ONLY, zero load commands!
    harness.spies.loadOverview.mockClear();
    harness.spies.loadGroupsPage.mockClear();
    harness.spies.loadRequestsPage.mockClear();
    harness.spies.retryResource.mockClear();

    unmount();
    expect(harness.capWatchCloseCount()).toBe(1);

    const remounted = render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });

    await waitFor(() => {
      expect(harness.spies.getCapSnapshot).toHaveBeenCalled();
    });
    // Also simulate unexpected server-side watch close -> resyncs via getSnapshot only, zero load commands
    act(() => {
      harness.closeCapStreamFromServer();
    });

    expect(harness.spies.loadOverview).toHaveBeenCalledTimes(0);
    expect(harness.spies.loadGroupsPage).toHaveBeenCalledTimes(0);
    expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(0);
    expect(harness.spies.retryResource).toHaveBeenCalledTimes(0);

    remounted.unmount();
  });

  it("never auto-loads while a cooldown or management circuit is active, resumes only after the cooldown elapses, and loads request details only from the 请求明细 tab (INV-005/006/018, D6)", async () => {
    const win24h = makeWindow("86400");
    const coolingTrends: CAPRegionDTO = {
      status: "failed",
      operationId: "",
      snapshot: makeSnapshot(win24h),
      requestedQuery: makeQuery(win24h, "anonymous"),
      error: {
        code: "rateLimited",
        scope: "capResource",
        status: 429,
        retryAt: "2099-01-01T00:00:00Z",
      },
    };
    const readyInitial = makeReadyRegion(
      makeSnapshot(win24h, { summary: { requests: "12", totalTokens: "3400" } }),
    );
    const cooling: CAPWorkspaceSnapshot = {
      ...createInitialCapSnapshot("500"),
      seq: "3",
      selectedRange: "86400",
      initial: readyInitial,
      trends: coolingTrends,
    };

    const harness = createMockCapHarness({ initialCap: cooling });
    setWorkspaceBridgeClient(harness.client);
    render(<App />);
    act(() => {
      useNavigationStore.getState().setWorkspace("usage");
    });

    await waitFor(() => {
      expect(screen.getByTestId("usage-cooldown-notice")).toHaveAttribute(
        "data-block-kind",
        "cooldown",
      );
    });
    expect(screen.getByTestId("cap-load-overview-btn")).toBeDisabled();

    // 1. Switching range or toggling sampling during a 429 cooldown (retryAt in the future) issues zero bridge calls
    const rangeGroup = screen.getByRole("group", { name: "时间范围" });
    fireEvent.click(within(rangeGroup).getByRole("button", { name: "7 天" }));
    expect(useCapStore.getState().selectedRangeDraft).toBe("604800");
    fireEvent.click(screen.getByTestId("cap-include-sample-switch"));
    expect(screen.getByTestId("cap-include-sample-switch")).toHaveAttribute(
      "aria-checked",
      "false",
    );
    fireEvent.click(within(rangeGroup).getByRole("button", { name: "1 个月" }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(harness.spies.loadOverview).toHaveBeenCalledTimes(0);
    expect(harness.spies.loadGroupsPage).toHaveBeenCalledTimes(0);
    expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(0);

    // 2. Management circuit (401 under 管理密钥) never auto-unblocks, even without a retryAt
    act(() => {
      harness.emitCap({
        ...cooling,
        seq: "4",
        accessMode: "managementKey",
        trends: makeReadyRegion(makeSnapshot(win24h)),
        costs: {
          status: "failed",
          operationId: "",
          snapshot: null,
          requestedQuery: makeQuery(win24h, "managementKey"),
          error: {
            code: "managementUnauthorized",
            scope: "management",
            status: 401,
            retryAt: "",
          },
        },
      });
    });
    expect(screen.getByTestId("usage-cooldown-notice")).toHaveAttribute(
      "data-block-kind",
      "circuit",
    );
    fireEvent.click(within(rangeGroup).getByRole("button", { name: "6 小时" }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(harness.spies.loadOverview).toHaveBeenCalledTimes(0);

    // 3. Cooldown already elapsed (retryAt in the past) -> the range change auto-loads exactly once
    act(() => {
      harness.emitCap({
        ...cooling,
        seq: "5",
        selectedRange: "86400",
        trends: { ...coolingTrends, error: { ...coolingTrends.error!, retryAt: "2000-01-01T00:00:00Z" } },
      });
    });
    expect(screen.queryByTestId("usage-cooldown-notice")).toBeNull();
    // Sampling was toggled off during cooldown above; switching to 1h passes includeSample: false
    fireEvent.click(within(rangeGroup).getByRole("button", { name: "1 小时" }));
    await waitFor(() => {
      expect(harness.spies.loadOverview).toHaveBeenCalledTimes(1);
      expect(harness.spies.loadOverview).toHaveBeenCalledWith({
        range: "hours:1",
        includeSample: false,
      });
    });
    // LNK-07: toggling sampling switch while unblocked immediately triggers loadOverview with new includeSample
    fireEvent.click(screen.getByTestId("cap-include-sample-switch"));
    await waitFor(() => {
      expect(harness.spies.loadOverview).toHaveBeenCalledTimes(2);
      expect(harness.spies.loadOverview).toHaveBeenLastCalledWith({
        range: "hours:1",
        includeSample: true,
      });
    });
    expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(0);

    // 4. Request details load only once the 请求明细 tab opens (after Core applied the range)
    const win1h = makeWindow("hours:1");
    act(() => {
      harness.emitCap({
        ...createInitialCapSnapshot("500"),
        seq: "6",
        selectedRange: "hours:1",
        initial: makeReadyRegion(makeSnapshot(win1h)),
      });
    });
    expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(0);
    fireEvent.click(
      within(
        screen.getByRole("group", { name: "用量与日志视图切换" }),
      ).getByRole("button", { name: "请求明细" }),
    );
    await waitFor(() => {
      expect(harness.spies.loadRequestsPage).toHaveBeenCalledTimes(1);
      expect(harness.spies.loadRequestsPage).toHaveBeenCalledWith({
        offset: "0",
        limit: "50",
      });
    });
    expect(harness.spies.loadOverview).toHaveBeenCalledTimes(2);
  });
});
