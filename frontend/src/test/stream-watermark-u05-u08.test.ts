import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  AccountDetailDTO,
  CAPWorkspaceSnapshot,
  ConnectionSnapshot,
  CPAAdminSnapshot,
  DryRunEvaluationDTO,
  QuotaWorkspaceSnapshot,
} from "@/bindings/system";
import { resetWorkspaceBridgeClient } from "@/lib/bridge-client";
import {
  createInitialAdminSnapshot,
  useAdminStore,
} from "@/stores/admin-store";
import { createInitialCapSnapshot, useCapStore } from "@/stores/cap-store";
import {
  type ChatLiveSnapshotDTO,
  EMPTY_TOKEN_COUNTS,
  useChatStore,
} from "@/stores/chat-store";
import {
  resetFleetBridgeClient,
  resetGatewayBridgeClient,
  setFleetBridgeClient,
  setGatewayBridgeClient,
  useFleetStore,
} from "@/stores/fleet-store";
import {
  MAX_INSPECTOR_STACK_DEPTH,
  useNavigationStore,
} from "@/stores/navigation-store";
import {
  createControllableFrameClock,
  createFrameBatcher,
  createStreamWatermarkTable,
  evaluateStreamEnvelope,
  getStreamPartition,
} from "@/stores/stream-watermark";
import {
  INITIAL_CONNECTION_SNAPSHOT,
  INITIAL_QUOTA_SNAPSHOT,
  useWorkspaceStore,
} from "@/stores/workspace-store";
import {
  createShellHarness,
  makeFleetNode,
  makeStreamEnvelope,
} from "./helpers/shell-harness";

function makeDeferred<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function makeDummyAccount(accountId: string, displayName: string): AccountDetailDTO {
  return {
    accountId,
    displayName,
    provider: "codex",
    reader: "plugin",
    disabled: false,
    unavailable: false,
    plan: "Pro",
    source: "live",
    fetchedAt: "2026-12-29T18:00:00Z",
    observedAt: "2026-12-29T18:00:00Z",
    isStale: false,
    fiveHour: null,
    sevenDay: null,
    windows: [],
    metrics: [],
    credits: null,
    lastError: null,
  };
}

describe("Phase 3 Track 3B: Stream-Partitioned BigInt Watermarks, 16ms Batcher & Singleflight Resync (U05~U08)", () => {
  beforeEach(() => {
    resetWorkspaceBridgeClient();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
    useNavigationStore.getState().resetNavigationForTest();
    useWorkspaceStore.getState().resetWorkspaceForTest();
    useCapStore.getState().resetCapForTest();
    useAdminStore.getState().resetAdminStoreForTest();
    useChatStore.getState().resetChatForTest();
    useFleetStore.getState().resetFleetStoreForTest();
  });

  afterEach(() => {
    resetWorkspaceBridgeClient();
    resetGatewayBridgeClient();
    resetFleetBridgeClient();
    useChatStore.getState().resetChatForTest();
  });

  describe("U05: > 2^53 BigInt 5-tuple out-of-order / duplicate / cross-stream isolation", () => {
    it("enforces exact > 2^53 BigInt comparisons across (topologyEpoch, nodeId, streamKey, nodeEpoch, credentialRevision, seq) while validating nodeId strictly as string", () => {
      let table = createStreamWatermarkTable(1);

      const topEpoch = "9007199254740993"; // 2^53 + 1 (collides with 9007199254740992 in IEEE-754 float!)
      const staleTopEpoch = "9007199254740992";
      const nodeEpoch = "9007199254740995";
      const staleNodeEpoch = "9007199254740994";
      const credRev = "9007199254740997";
      const staleCredRev = "9007199254740996";

      // 1. Rejects empty or untrimmed nodeId / streamKey without parsing nodeId as BigInt
      const badNode = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: "   ",
        streamKey: "quota",
        nodeEpoch,
        credentialRevision: credRev,
        seq: "1",
      });
      expect(badNode.accepted).toBe(false);
      expect(badNode.reason).toBe("invalid-node-id");

      const untrimmedNode = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: " local ",
        streamKey: "quota",
        nodeEpoch,
        credentialRevision: credRev,
        seq: "1",
      });
      expect(untrimmedNode.accepted).toBe(false);
      expect(untrimmedNode.reason).toBe("invalid-node-id");

      // 2. Accepts non-numeric string nodeIds ("local" and "remote-abc") and > 2^53 seq
      const quotaLocal10 = evaluateStreamEnvelope(
        table,
        {
          topologyEpoch: topEpoch,
          nodeId: "local",
          streamKey: "quota",
          nodeEpoch,
          credentialRevision: credRev,
          seq: "10",
        },
        { mode: "replaceable-snapshot" },
      );
      expect(quotaLocal10.accepted).toBe(true);
      expect(quotaLocal10.reason).toBe("applied");
      table = quotaLocal10.nextTable;

      // 3. Cross-stream isolation on the SAME node:
      // Quota seq=10 on "local" MUST NEVER drop or suppress Chat `chat:c1:g1` seq=1 on "local"!
      const chatLocal1 = evaluateStreamEnvelope(
        table,
        {
          topologyEpoch: topEpoch,
          nodeId: "local",
          streamKey: "chat:c1:g1",
          nodeEpoch,
          credentialRevision: credRev,
          seq: "1",
        },
        { mode: "strict-delta" },
      );
      expect(chatLocal1.accepted).toBe(true);
      expect(chatLocal1.reason).toBe("applied");
      table = chatLocal1.nextTable;

      // String nodeId "remote-abc" maintains its own independent > 2^53 partition
      const remoteHugeSeq = "18446744073709551614"; // MAX_UINT64 - 1
      const remoteQuota = evaluateStreamEnvelope(
        table,
        {
          topologyEpoch: topEpoch,
          nodeId: "remote-abc",
          streamKey: "quota",
          nodeEpoch,
          credentialRevision: credRev,
          seq: remoteHugeSeq,
        },
        { mode: "replaceable-snapshot" },
      );
      expect(remoteQuota.accepted).toBe(true);
      table = remoteQuota.nextTable;

      // 4. Rejects IEEE-754 float-neighboring stale topologyEpoch (9007199254740992 < 9007199254740993)
      const wrongTop = evaluateStreamEnvelope(table, {
        topologyEpoch: staleTopEpoch,
        nodeId: "local",
        streamKey: "quota",
        nodeEpoch,
        credentialRevision: credRev,
        seq: "11",
      });
      expect(wrongTop.accepted).toBe(false);
      expect(wrongTop.reason).toBe("stale-topology-epoch");

      // 5. Rejects IEEE-754 float-neighboring foreign/stale nodeEpoch (9007199254740994 !== 9007199254740995)
      const wrongNodeEpoch = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: "local",
        streamKey: "quota",
        nodeEpoch: staleNodeEpoch,
        credentialRevision: credRev,
        seq: "11",
      });
      expect(wrongNodeEpoch.accepted).toBe(false);
      expect(wrongNodeEpoch.reason).toBe("stale-node-epoch");

      // 6. Rejects IEEE-754 float-neighboring stale credentialRevision (9007199254740996 < 9007199254740997)
      const wrongCred = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: "local",
        streamKey: "quota",
        nodeEpoch,
        credentialRevision: staleCredRev,
        seq: "11",
      });
      expect(wrongCred.accepted).toBe(false);
      expect(wrongCred.reason).toBe("stale-credential-revision");

      // 7. Rejects duplicate and out-of-order seq on both replaceable-snapshot and strict-delta
      const dupRemote = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: "remote-abc",
        streamKey: "quota",
        nodeEpoch,
        credentialRevision: credRev,
        seq: "18446744073709551614",
      });
      expect(dupRemote.accepted).toBe(false);
      expect(dupRemote.reason).toBe("duplicate-or-late-seq");

      const lateRemote = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: "remote-abc",
        streamKey: "quota",
        nodeEpoch,
        credentialRevision: credRev,
        seq: "18446744073709551613",
      });
      expect(lateRemote.accepted).toBe(false);
      expect(lateRemote.reason).toBe("duplicate-or-late-seq");

      // Next exact UInt64 MAX_UINT64 (18446744073709551615) is accepted cleanly
      const maxRemote = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: "remote-abc",
        streamKey: "quota",
        nodeEpoch,
        credentialRevision: credRev,
        seq: "18446744073709551615",
      });
      expect(maxRemote.accepted).toBe(true);
      expect(
        getStreamPartition(maxRemote.nextTable, "remote-abc", "quota")
          ?.highWaterSeqRaw,
      ).toBe("18446744073709551615");

      // 8. Process restart with random smaller nodeEpoch re-establishes baseline cleanly on authoritative snapshot
      table = maxRemote.nextTable;
      const restartedRandomLowerEpoch = "42"; // < 9007199254740995, simulating random epoch after restart
      const reestablished = evaluateStreamEnvelope(
        table,
        {
          topologyEpoch: topEpoch,
          nodeId: "remote-abc",
          streamKey: "connection",
          nodeEpoch: restartedRandomLowerEpoch,
          credentialRevision: "1",
          seq: "1",
        },
        { mode: "replaceable-snapshot", authoritativeBaseline: true },
      );
      expect(reestablished.accepted).toBe(true);
      table = reestablished.nextTable;

      // Fresh quota seq=1 under the new restarted nodeEpoch="42" is accepted, while old "9007199254740995" is rejected
      const freshAfterRestart = evaluateStreamEnvelope(table, {
        topologyEpoch: topEpoch,
        nodeId: "remote-abc",
        streamKey: "quota",
        nodeEpoch: restartedRandomLowerEpoch,
        credentialRevision: "1",
        seq: "1",
      });
      expect(freshAfterRestart.accepted).toBe(true);

      const stragglerFromOldProcess = evaluateStreamEnvelope(
        freshAfterRestart.nextTable,
        {
          topologyEpoch: topEpoch,
          nodeId: "remote-abc",
          streamKey: "quota",
          nodeEpoch,
          credentialRevision: credRev,
          seq: "18446744073709551615",
        },
      );
      expect(stragglerFromOldProcess.accepted).toBe(false);
      expect(stragglerFromOldProcess.reason).toBe("stale-node-epoch");

      // Meanwhile "local" partitions (quota=10, chat:c1:g1=1) remained 100% intact!
      expect(
        getStreamPartition(freshAfterRestart.nextTable, "local", "quota")
          ?.highWaterSeqRaw,
      ).toBe("10");
      expect(
        getStreamPartition(freshAfterRestart.nextTable, "local", "chat:c1:g1")
          ?.highWaterSeqRaw,
      ).toBe("1");
    });
  });

  describe("U06: Rapid topology/node viewGeneration isolation & per-node session barrier isolation", () => {
    it("drops late responses from viewGeneration 1 & 2 with zero flashback when switching 1 -> 2 -> 3", async () => {
      const dryRunGen1 = makeDeferred<DryRunEvaluationDTO>();
      const dryRunGen2 = makeDeferred<DryRunEvaluationDTO>();
      const dryRunGen3 = makeDeferred<DryRunEvaluationDTO>();
      const calls: string[] = [];

      const harness = createShellHarness({
        nodes: [
          makeFleetNode({ nodeId: "local", name: "本机 :8317" }),
          makeFleetNode({ nodeId: "remote-a", name: "东京节点 A" }),
          makeFleetNode({ nodeId: "remote-b", name: "美东节点 B" }),
        ],
      });
      setGatewayBridgeClient({
        ...harness.gateway,
        evaluateRouteDryRun: vi.fn((spec) => {
          const client = spec.client ?? "gen1";
          calls.push(client);
          if (client === "gen1") return dryRunGen1.promise;
          if (client === "gen2") return dryRunGen2.promise;
          return dryRunGen3.promise;
        }),
      });
      setFleetBridgeClient(harness.fleet);

      // Generation 1: local_federated
      const gen1 = useNavigationStore.getState().viewGeneration;
      expect(gen1).toBe(1);
      const req1 = useFleetStore
        .getState()
        .evaluateRouteDryRun({ client: "gen1", model: "gpt-5" });

      // Rapid switch -> Generation 2: single_remote (remote-a)
      const gen2 = useNavigationStore
        .getState()
        .setTopologyMode("single_remote", "remote-a");
      expect(gen2).toBe(2);
      const req2 = useFleetStore
        .getState()
        .evaluateRouteDryRun({ client: "gen2", model: "claude-sonnet-4-5" });

      // Rapid switch -> Generation 3: single_remote (remote-b)
      const gen3 = useNavigationStore
        .getState()
        .setSelectedRemoteNodeId("remote-b");
      expect(gen3).toBe(3);
      expect(useWorkspaceStore.getState().viewGeneration).toBe(3);
      expect(useWorkspaceStore.getState().activeNodeId).toBe("remote-b");

      // Active gen 3 settles first
      const req3 = useFleetStore
        .getState()
        .evaluateRouteDryRun({ client: "gen3", model: "o4-mini" });

      const baseEval: DryRunEvaluationDTO = {
        allowed: true,
        normalizedQuery: "",
        client: "gen3",
        effectiveScope: "all",
        requestedModel: "o4-mini",
        effectiveProtocol: "openai",
        evaluatedAt: "2026-12-29T18:00:00Z",
        targetNodeId: "remote-b",
        targetModel: "o4-mini",
        primaryTier: "tier0",
        effectiveTier: "tier0",
        spilloverPolicy: "FAIL_CLOSED",
        spilloverDecision: "not_needed",
        spilloverTriggered: false,
        candidateWaterfall: [],
      };

      dryRunGen3.resolve({ ...baseEval, client: "gen3", targetNodeId: "remote-b" });
      await expect(req3).resolves.toMatchObject({
        client: "gen3",
        targetNodeId: "remote-b",
      });

      // Now late responses from generation 1 & generation 2 arrive out-of-order:
      dryRunGen1.resolve({ ...baseEval, client: "gen1", targetNodeId: "local" });
      dryRunGen2.resolve({ ...baseEval, client: "gen2", targetNodeId: "remote-a" });
      await expect(req1).resolves.toBeNull();
      await expect(req2).resolves.toBeNull();

      // Zero flashback: active lastDryRunResult stays strictly on gen3!
      expect(useFleetStore.getState().lastDryRunResult?.client).toBe("gen3");
      expect(useFleetStore.getState().droppedStaleResponses).toBe(2);

      // Late stream frames captured under viewGeneration 1 or 2 are also dropped with zero flashback!
      const activeQuotaSnap: QuotaWorkspaceSnapshot = {
        ...INITIAL_QUOTA_SNAPSHOT,
        epoch: "10",
        seq: "1",
        loaded: true,
        accounts: [makeDummyAccount("acc-b", "Node B Active Account")],
        operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
      };
      expect(
        useWorkspaceStore.getState().ingestNodeQuotaFrame(
          makeStreamEnvelope({
            nodeId: "remote-b",
            streamKey: "quota",
            nodeEpoch: "10",
            seq: "1",
          }),
          activeQuotaSnap,
          gen3,
        ),
      ).toBe("applied");

      const lateGen1Quota: QuotaWorkspaceSnapshot = {
        ...INITIAL_QUOTA_SNAPSHOT,
        epoch: "10",
        seq: "99",
        loaded: true,
        accounts: [makeDummyAccount("acc-stale", "Stale Flashback Account")],
        operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
      };
      expect(
        useWorkspaceStore.getState().ingestNodeQuotaFrame(
          makeStreamEnvelope({
            nodeId: "remote-b",
            streamKey: "quota",
            nodeEpoch: "10",
            seq: "99",
          }),
          lateGen1Quota,
          gen1,
        ),
      ).toBe("stale-view-generation");
      expect(
        useWorkspaceStore.getState().quotaSnapshot.accounts.map((a) => a.accountId),
      ).toEqual(["acc-b"]);
    });

    it("advances nodeEpoch / credentialRevision on Node A without clearing or resetting Node B's online slices across all 4 resource stores", () => {
      // Seed online slices for both Node A ("remote-a") and Node B ("remote-b") across Workspace, CAP, Admin, and Chat stores
      const quotaA: QuotaWorkspaceSnapshot = {
        ...INITIAL_QUOTA_SNAPSHOT,
        epoch: "100",
        seq: "3",
        loaded: true,
        accounts: [makeDummyAccount("acc-node-a", "Node A Codex")],
        operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
      };
      const quotaB: QuotaWorkspaceSnapshot = {
        ...INITIAL_QUOTA_SNAPSHOT,
        epoch: "200",
        seq: "8",
        loaded: true,
        accounts: [makeDummyAccount("acc-node-b", "Node B Claude")],
        operation: { ...INITIAL_QUOTA_SNAPSHOT.operation },
      };

      useWorkspaceStore.getState().ingestNodeQuotaFrame(
        makeStreamEnvelope({
          nodeId: "remote-a",
          streamKey: "quota",
          nodeEpoch: "100",
          credentialRevision: "1",
          seq: "3",
        }),
        quotaA,
      );
      useWorkspaceStore.getState().ingestNodeQuotaFrame(
        makeStreamEnvelope({
          nodeId: "remote-b",
          streamKey: "quota",
          nodeEpoch: "200",
          credentialRevision: "4",
          seq: "8",
        }),
        quotaB,
      );

      const capA: CAPWorkspaceSnapshot = {
        ...createInitialCapSnapshot("100"),
        seq: "2",
        selectedRange: "3600",
      };
      const capB: CAPWorkspaceSnapshot = {
        ...createInitialCapSnapshot("200"),
        seq: "9",
        selectedRange: "604800",
      };
      useCapStore.getState().ingestNodeCapFrame(
        makeStreamEnvelope({
          nodeId: "remote-a",
          streamKey: "cap",
          nodeEpoch: "100",
          credentialRevision: "1",
          seq: "2",
        }),
        capA,
      );
      useCapStore.getState().ingestNodeCapFrame(
        makeStreamEnvelope({
          nodeId: "remote-b",
          streamKey: "cap",
          nodeEpoch: "200",
          credentialRevision: "4",
          seq: "9",
        }),
        capB,
      );

      const adminA: CPAAdminSnapshot = {
        ...createInitialAdminSnapshot("100"),
        seq: "5",
        lastLoadedAt: "node-a-t1",
      };
      const adminB: CPAAdminSnapshot = {
        ...createInitialAdminSnapshot("200"),
        seq: "12",
        lastLoadedAt: "node-b-online",
      };
      useAdminStore.getState().ingestNodeAdminFrame(
        makeStreamEnvelope({
          nodeId: "remote-a",
          streamKey: "admin",
          nodeEpoch: "100",
          credentialRevision: "1",
          seq: "5",
        }),
        adminA,
      );
      useAdminStore.getState().ingestNodeAdminFrame(
        makeStreamEnvelope({
          nodeId: "remote-b",
          streamKey: "admin",
          nodeEpoch: "200",
          credentialRevision: "4",
          seq: "12",
        }),
        adminB,
      );

      useChatStore.getState().ingestChatDeltaFrame({
        envelope: makeStreamEnvelope({
          nodeId: "remote-a",
          streamKey: "chat:conv-a:gen-a",
          nodeEpoch: "100",
          credentialRevision: "1",
          seq: "1",
        }),
        conversationId: "conv-a",
        generationId: "gen-a",
        messageId: "msg-a",
        kind: "delta",
        textDelta: "Node A streaming",
      });
      useChatStore.getState().ingestChatDeltaFrame({
        envelope: makeStreamEnvelope({
          nodeId: "remote-b",
          streamKey: "chat:conv-b:gen-b",
          nodeEpoch: "200",
          credentialRevision: "4",
          seq: "1",
        }),
        conversationId: "conv-b",
        generationId: "gen-b",
        messageId: "msg-b",
        kind: "delta",
        textDelta: "Node B uninterrupted stream",
      });
      useChatStore.getState().flushChatDeltaBatch();

      const nodeBWorkspaceBefore =
        useWorkspaceStore.getState().nodeSlices["remote-b"];
      const nodeBCapBefore = useCapStore.getState().capSlicesByNode["remote-b"];
      const nodeBAdminBefore =
        useAdminStore.getState().adminSlicesByNode["remote-b"];
      const nodeBChatBefore =
        useChatStore.getState().chatSlicesByNode["remote-b"];

      // Now Node A rotates BOTH nodeEpoch (100 -> 101) AND credentialRevision (1 -> 2)!
      const rotatedConnA: ConnectionSnapshot = {
        ...INITIAL_CONNECTION_SNAPSHOT,
        state: "connected",
        epoch: "101",
        credentialRevision: "2",
        seq: "1",
        serverAddress: "https://remote-a.cpa.example.internal",
      };
      useWorkspaceStore.getState().ingestNodeConnectionBaseline(
        makeStreamEnvelope({
          nodeId: "remote-a",
          streamKey: "connection",
          nodeEpoch: "101",
          credentialRevision: "2",
          seq: "1",
        }),
        rotatedConnA,
      );
      useCapStore
        .getState()
        .syncNodeConnectionBarrier("remote-a", "101", "2", "connected");
      useAdminStore
        .getState()
        .syncNodeConnectionBarrier("remote-a", "101", "2", "connected");
      useChatStore.getState().syncNodeChatBarrier("remote-a", {
        nodeEpoch: "101",
        credentialRevision: "2",
        connectionState: "connected",
      });

      // Node A slices were reset cleanly to epoch 101:
      expect(
        useWorkspaceStore.getState().nodeSlices["remote-a"]?.quotaSnapshot
          .accounts,
      ).toEqual([]);
      expect(
        useCapStore.getState().capSlicesByNode["remote-a"]?.selectedRange,
      ).toBe("86400");
      expect(
        useAdminStore.getState().adminSlicesByNode["remote-a"]?.lastLoadedAt,
      ).toBe("");
      expect(
        useChatStore.getState().chatSlicesByNode["remote-a"]
          ?.liveByConversationId,
      ).toEqual({});

      // Node B slices & watermarks remain 100% untouched (referentially identical!)
      expect(useWorkspaceStore.getState().nodeSlices["remote-b"]).toBe(
        nodeBWorkspaceBefore,
      );
      expect(useCapStore.getState().capSlicesByNode["remote-b"]).toBe(
        nodeBCapBefore,
      );
      expect(useAdminStore.getState().adminSlicesByNode["remote-b"]).toBe(
        nodeBAdminBefore,
      );
      expect(useChatStore.getState().chatSlicesByNode["remote-b"]).toBe(
        nodeBChatBefore,
      );
      expect(
        useChatStore.getState().chatSlicesByNode["remote-b"]?.messagesById[
          "msg-b"
        ]?.text,
      ).toBe("Node B uninterrupted stream");

      // Node B continues accepting seq=2 seamlessly on its active stream!
      expect(
        useChatStore.getState().ingestChatDeltaFrame({
          envelope: makeStreamEnvelope({
            nodeId: "remote-b",
            streamKey: "chat:conv-b:gen-b",
            nodeEpoch: "200",
            credentialRevision: "4",
            seq: "2",
          }),
          conversationId: "conv-b",
          generationId: "gen-b",
          messageId: "msg-b",
          kind: "delta",
          textDelta: " + chunk 2",
        }),
      ).toBe("applied");
      useChatStore.getState().flushChatDeltaBatch();
      expect(
        useChatStore.getState().chatSlicesByNode["remote-b"]?.messagesById[
          "msg-b"
        ]?.text,
      ).toBe("Node B uninterrupted stream + chunk 2");
    });

    it("synchronizes 5A-Refined lens/cabin state and caps Omni-Inspector stack at depth 4 with 0ms instant row replacement and trigger focus return", () => {
      const nav = useNavigationStore.getState;

      expect(nav().activeLens).toBe("studio");
      expect(nav().activeWorkspace).toBe("chat");

      nav().setNexusCabin("routing");
      expect(nav().activeLens).toBe("nexus");
      expect(nav().nexusCabin).toBe("routing");
      expect(nav().activeWorkspace).toBe("admin");

      nav().setActiveLens("studio");
      expect(nav().activeWorkspace).toBe("chat");
      nav().setActiveLens("nexus");
      expect(nav().nexusCabin).toBe("routing");
      expect(nav().activeWorkspace).toBe("admin");

      // Omni-Inspector max depth 4 + directional transitions + trigger focus restoration
      nav().pushInspector(
        { id: "l0-trace", kind: "trace", level: "L0" },
        "trace-capsule-msg-42",
      );
      expect(nav().inspectorOpen).toBe(true);
      expect(nav().inspectorTransitionDir).toBe("push");
      expect(nav().inspectorTriggerId).toBe("trace-capsule-msg-42");

      nav().pushInspector({ id: "l1-acc", kind: "account", level: "L1" });
      nav().pushInspector({ id: "l2-route", kind: "route-dry-run", level: "L2" });
      nav().pushInspector({ id: "l3-plan-a", kind: "change-plan", level: "L3" });
      nav().pushInspector({ id: "l3-plan-b", kind: "change-plan", level: "L3" });

      expect(nav().inspectorStack).toHaveLength(MAX_INSPECTOR_STACK_DEPTH);
      expect(nav().inspectorStack.map((r) => r.id)).toEqual([
        "l0-trace",
        "l1-acc",
        "l2-route",
        "l3-plan-b",
      ]);

      // Up/Down keyboard row inspection replaces top item with "instant" (0ms, no slide replay)
      nav().replaceInspectorInstant({
        id: "l3-plan-c",
        kind: "change-plan",
        level: "L3",
      });
      expect(nav().inspectorTransitionDir).toBe("instant");
      expect(nav().inspectorStack.map((r) => r.id)).toEqual([
        "l0-trace",
        "l1-acc",
        "l2-route",
        "l3-plan-c",
      ]);

      expect(nav().popInspector()).toBeNull();
      expect(nav().inspectorTransitionDir).toBe("pop");
      expect(nav().inspectorStack).toHaveLength(3);

      // Closing inspector returns original micro-capsule trigger ID for focus restoration
      expect(nav().closeInspector()).toBe("trace-capsule-msg-42");
      expect(nav().inspectorOpen).toBe(false);
      expect(nav().inspectorStack).toHaveLength(0);
      expect(nav().inspectorTriggerId).toBeNull();
    });
  });

  describe("U07: Controllable fake-clock 16ms frame batcher coalescing", () => {
    it("commits at most 1 store update per 16ms window across 500 rapid delta tokens", () => {
      const clock = createControllableFrameClock(0);
      useChatStore.getState().configureChatDeltaBatcherClock(clock);

      let zustandCommitNotifications = 0;
      const unsubscribe = useChatStore.subscribe(() => {
        zustandCommitNotifications += 1;
      });

      try {
        // Burst A: 250 tokens arriving within a single [0ms, 16ms) window (0.05ms apart -> 12.5ms elapsed)
        for (let i = 1; i <= 250; i += 1) {
          const decision = useChatStore.getState().ingestChatDeltaFrame({
            envelope: {
              topologyEpoch: "1",
              nodeId: "local",
              streamKey: "chat:conv-u07:gen-u07",
              nodeEpoch: "5",
              credentialRevision: "1",
              seq: String(i),
            },
            conversationId: "conv-u07",
            generationId: "gen-u07",
            messageId: "msg-u07",
            kind: "delta",
            textDelta: `t${i} `,
          });
          expect(decision).toBe("applied");
          if (i <= 200) {
            clock.advanceBy(0.0625); // 200 * (1/16)ms = exact 12.5ms
          }
        }

        // At t = 12.5ms (< 16ms), zero store commits have fired!
        expect(zustandCommitNotifications).toBe(0);
        expect(useChatStore.getState().deltaBatchCommitCount).toBe(0);

        // Advance past the 16ms frame boundary (12.5 + 3.5 = 16.0ms) -> EXACTLY 1 store commit!
        clock.advanceBy(3.5);
        expect(zustandCommitNotifications).toBe(1);
        expect(useChatStore.getState().deltaBatchCommitCount).toBe(1);

        // Burst B: Next 250 tokens spread across 5 consecutive 16ms windows (50 tokens per 16ms window)
        for (let win = 0; win < 5; win += 1) {
          const commitsBeforeWindow = zustandCommitNotifications;
          for (let j = 1; j <= 50; j += 1) {
            const seqNum = 250 + win * 50 + j;
            const decision = useChatStore.getState().ingestChatDeltaFrame({
              envelope: {
                topologyEpoch: "1",
                nodeId: "local",
                streamKey: "chat:conv-u07:gen-u07",
                nodeEpoch: "5",
                credentialRevision: "1",
                seq: String(seqNum),
              },
              conversationId: "conv-u07",
              generationId: "gen-u07",
              messageId: "msg-u07",
              kind: "delta",
              textDelta: `t${seqNum} `,
            });
            expect(decision).toBe("applied");
            if (j <= 40) {
              clock.advanceBy(0.25); // 40 * 0.25ms = exact 10.0ms in IEEE-754 binary float
            }
          }
          // Still 0 commits mid-window!
          expect(zustandCommitNotifications).toBe(commitsBeforeWindow);

          // Complete the remaining 6ms of the 16ms window -> at most 1 commit for this 16ms burst!
          clock.advanceBy(6);
          expect(zustandCommitNotifications - commitsBeforeWindow).toBeLessThanOrEqual(
            1,
          );
          expect(zustandCommitNotifications).toBe(commitsBeforeWindow + 1);
        }

        // Total across all 500 tokens: 6 windows -> strictly 6 commits (1 per 16ms burst, never 500!)
        expect(zustandCommitNotifications).toBe(6);
        const expectedFullText = Array.from(
          { length: 500 },
          (_, idx) => `t${idx + 1} `,
        ).join("");
        expect(useChatStore.getState().messagesById["msg-u07"]?.text).toBe(
          expectedFullText,
        );
      } finally {
        unsubscribe();
      }

      // Standalone createFrameBatcher verification: 500 tokens in one 16ms burst -> commitCount === 1
      const standaloneClock = createControllableFrameClock(100);
      const flushedPayloads: string[] = [];
      const batcher = createFrameBatcher<string, string[]>({
        windowMs: 16,
        clock: standaloneClock,
        createEmptyBatch: () => [],
        accumulate: (batch, chunk) => {
          batch.push(chunk);
        },
        onFlush: (batch) => {
          flushedPayloads.push(batch.join(""));
        },
      });
      for (let k = 0; k < 500; k += 1) {
        batcher.enqueue("x");
      }
      standaloneClock.advanceBy(15);
      expect(batcher.getStats().commitCount).toBe(0);
      standaloneClock.advanceBy(1);
      expect(batcher.getStats()).toEqual({ enqueuedCount: 500, commitCount: 1 });
      expect(flushedPayloads).toEqual(["x".repeat(500)]);
    });
  });

  describe("U08: strict-delta gap singleflight GetLiveSnapshot resync (stale rejection + authoritative resume + 0 duplicate writes)", () => {
    it("pauses on seq gap (4 -> 7), fires 1 singleflight GetLiveSnapshot across 10 concurrent gap frames, rejects stale snapshot (5 < 7), accepts authoritative snapshot (8 >= 7), and resumes at seq = 9 with 0 send retries", async () => {
      const clock = createControllableFrameClock(0);
      const harness = createShellHarness();
      const teardownBridges = harness.installMultiNodeBridges();
      useChatStore.getState().configureChatDeltaBatcherClock(clock);

      const streamKey = "chat:conv-u08:gen-u08";
      const firstLiveSnapDeferred = makeDeferred<ChatLiveSnapshotDTO>();
      const secondLiveSnapDeferred = makeDeferred<ChatLiveSnapshotDTO>();

      let liveSnapCalls = 0;
      const getLiveSnapshotSpy = vi.fn(
        async (
          nodeId: string,
          requestedStreamKey: string,
        ): Promise<ChatLiveSnapshotDTO> => {
          liveSnapCalls += 1;
          expect(nodeId).toBe("local");
          expect(requestedStreamKey).toBe(streamKey);
          if (liveSnapCalls === 1) {
            return firstLiveSnapDeferred.promise;
          }
          return secondLiveSnapDeferred.promise;
        },
      );
      useChatStore
        .getState()
        .configureChatLiveSnapshotFetcher(getLiveSnapshotSpy);

      try {
        // 1. Apply contiguous frames seq = 1, 2, 3, 4
        for (let seq = 1; seq <= 4; seq += 1) {
          expect(
            useChatStore.getState().ingestChatDeltaFrame({
              envelope: harness.makeEnvelope("local", streamKey, String(seq)),
              conversationId: "conv-u08",
              generationId: "gen-u08",
              messageId: "msg-u08",
              kind: "delta",
              textDelta: `[${seq}]`,
            }),
          ).toBe("applied");
        }
        clock.advanceBy(16);
        expect(useChatStore.getState().messagesById["msg-u08"]?.text).toBe(
          "[1][2][3][4]",
        );

        // 2. Gap detected: seq jumps 4 -> 7, followed by 9 concurrent gap frames while GetLiveSnapshot is in-flight!
        const gapDecision = useChatStore.getState().ingestChatDeltaFrame({
          envelope: harness.makeEnvelope("local", streamKey, "7"),
          conversationId: "conv-u08",
          generationId: "gen-u08",
          messageId: "msg-u08",
          kind: "delta",
          textDelta: "[CORRUPT-GAP-7]",
        });
        expect(gapDecision).toBe("gap-resync-required");

        for (let extra = 0; extra < 9; extra += 1) {
          const concurrentSeq = extra % 2 === 0 ? "7" : "8";
          const pendingDecision = useChatStore.getState().ingestChatDeltaFrame({
            envelope: harness.makeEnvelope("local", streamKey, concurrentSeq),
            conversationId: "conv-u08",
            generationId: "gen-u08",
            messageId: "msg-u08",
            kind: "delta",
            textDelta: `[CONCURRENT-${extra}]`,
          });
          expect(pendingDecision).toBe("resync-pending");
        }

        // Singleflight: strictly 1 GetLiveSnapshot call despite 10 concurrent gap frames!
        expect(getLiveSnapshotSpy).toHaveBeenCalledTimes(1);
        clock.advanceBy(16);
        // Delta application is paused: message text remains strictly at valid [1][2][3][4]
        expect(useChatStore.getState().messagesById["msg-u08"]?.text).toBe(
          "[1][2][3][4]",
        );
        expect(
          getStreamPartition(
            useChatStore.getState().streamWatermarks,
            "local",
            streamKey,
          )?.pausedForResync,
        ).toBe(true);

        // Attaching via resyncChatStream while in-flight shares the SAME singleflight promise (still 1 call!)
        const firstInFlightPromise = useChatStore
          .getState()
          .resyncChatStream("local", streamKey);
        expect(getLiveSnapshotSpy).toHaveBeenCalledTimes(1);

        // 3. First flight resolves with a STALE disk snapshot (snapshotHighWaterSeq = 5 < gapToSeq) -> MUST REJECT!
        firstLiveSnapDeferred.resolve({
          envelope: harness.makeEnvelope("local", streamKey, "5"),
          snapshotHighWaterSeq: "5",
          conversationId: "conv-u08",
          generationId: "gen-u08",
          messageId: "msg-u08",
          state: "streaming",
          text: "[STALE-DISK-SNAPSHOT-AT-5]",
          reasoning: "",
          usage: { ...EMPTY_TOKEN_COUNTS },
        });
        const firstEval = await firstInFlightPromise;
        expect(firstEval?.applied).toBe(false);
        expect(firstEval?.reason).toBe("stale-snapshot-seq");

        const partAfterStale = getStreamPartition(
          useChatStore.getState().streamWatermarks,
          "local",
          streamKey,
        );
        expect(partAfterStale?.staleSnapshotRejections).toBe(1);
        expect(partAfterStale?.lastDecision).toBe("stale-snapshot-seq");
        expect(partAfterStale?.pausedForResync).toBe(true);
        // Projection was NEVER overwritten by stale snapshot!
        expect(useChatStore.getState().messagesById["msg-u08"]?.text).toBe(
          "[1][2][3][4]",
        );
        // Still only 1 call was made during the first singleflight window!
        expect(getLiveSnapshotSpy).toHaveBeenCalledTimes(1);

        // 4. Trigger authoritative live-snapshot resync -> snapshotHighWaterSeq = 8 >= gapToSeq!
        const secondResyncPromise = useChatStore
          .getState()
          .resyncChatStream("local", streamKey);
        expect(getLiveSnapshotSpy).toHaveBeenCalledTimes(2);

        secondLiveSnapDeferred.resolve({
          envelope: harness.makeEnvelope("local", streamKey, "8"),
          snapshotHighWaterSeq: "8",
          conversationId: "conv-u08",
          generationId: "gen-u08",
          messageId: "msg-u08",
          state: "streaming",
          text: "[1][2][3][4][5][6][7][8]",
          reasoning: "authoritative-in-memory",
          usage: { ...EMPTY_TOKEN_COUNTS, output: "8" },
        });

        const secondEval = await secondResyncPromise;
        expect(secondEval?.applied).toBe(true);
        expect(secondEval?.nextExpectedSeqRaw).toBe("9");

        const partAfterAuth = getStreamPartition(
          useChatStore.getState().streamWatermarks,
          "local",
          streamKey,
        );
        expect(partAfterAuth?.pausedForResync).toBe(false);
        expect(partAfterAuth?.highWaterSeqRaw).toBe("8");
        expect(useChatStore.getState().messagesById["msg-u08"]?.text).toBe(
          "[1][2][3][4][5][6][7][8]",
        );

        // 5. Duplicate seq=8 is rejected; contiguous seq=9 resumes seamlessly!
        expect(
          useChatStore.getState().ingestChatDeltaFrame({
            envelope: harness.makeEnvelope("local", streamKey, "8"),
            conversationId: "conv-u08",
            generationId: "gen-u08",
            messageId: "msg-u08",
            kind: "delta",
            textDelta: "[DUP-8]",
          }),
        ).toBe("duplicate-or-late-seq");

        expect(
          useChatStore.getState().ingestChatDeltaFrame({
            envelope: harness.makeEnvelope("local", streamKey, "9"),
            conversationId: "conv-u08",
            generationId: "gen-u08",
            messageId: "msg-u08",
            kind: "completed",
            textDelta: "[9]",
          }),
        ).toBe("applied");

        expect(useChatStore.getState().messagesById["msg-u08"]?.text).toBe(
          "[1][2][3][4][5][6][7][8][9]",
        );
        expect(useChatStore.getState().messagesById["msg-u08"]?.state).toBe(
          "completed",
        );

        // 6. Strictly ZERO duplicate business writes or generation retries!
        expect(harness.spies.send).toHaveBeenCalledTimes(0);
      } finally {
        teardownBridges();
      }
    });
  });
});
