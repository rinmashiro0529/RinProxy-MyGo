import { beforeEach, describe, expect, it } from "vitest";
import { mapWireSnapshotToCursorSnapshot } from "@/lib/bridge-client";
import { useChatSpikeStore } from "@/dev/chat-spike-store";
import {
  applyAuthoritativeLiveSnapshot,
  applyOperationSnapshot,
  bindOperationReceipt,
  createInitialCursor,
  createStreamWatermarkTable,
  evaluateOperationFrame,
  evaluateStreamEnvelope,
} from "@/stores/operation-guard";

describe("Zustand OperationCursor & epoch/seq guard (INV-033)", () => {
  beforeEach(() => {
    useChatSpikeStore.getState().resetChatSpike();
  });

  it("handles wire-format decimal UInt64 strings for epoch and seq above 2^53-1 without precision loss", () => {
    const hugeEpoch = "9007199254740993"; // 2^53 + 1
    let cursor = createInitialCursor(hugeEpoch);
    cursor = bindOperationReceipt(cursor, {
      epoch: hugeEpoch,
      operationId: "op-wire-1",
    });

    const f1 = evaluateOperationFrame(cursor, {
      version: 1,
      epoch: hugeEpoch,
      operationId: "op-wire-1",
      seq: "1",
      kind: "delta",
      payload: "chunk",
    });
    expect(f1.accepted).toBe(true);
    expect(f1.nextCursor.lastAppliedSeqRaw).toBe("1");

    // Neighboring UInt64 string 9007199254740992 (which equals 9007199254740993 in IEEE-754 float!) MUST be rejected!
    const fWrongEpoch = evaluateOperationFrame(f1.nextCursor, {
      version: 1,
      epoch: "9007199254740992",
      operationId: "op-wire-1",
      seq: "2",
      kind: "delta",
      payload: "wrong",
    });
    expect(fWrongEpoch.accepted).toBe(false);
    expect(fWrongEpoch.reason).toBe("stale-epoch");

    const mapped = mapWireSnapshotToCursorSnapshot({
      epoch: hugeEpoch,
      operationId: "op-wire-1",
      seq: "18446744073709551615",
      text: "authoritative",
      state: "completed",
    });
    const snapRes = applyOperationSnapshot(f1.nextCursor, mapped);
    expect(snapRes.applied).toBe(true);
    expect(snapRes.nextCursor.lastAppliedSeqRaw).toBe("18446744073709551615");
    expect(snapRes.nextCursor.terminal).toBe(true);
  });

  it("applies sequential frames and drops duplicate, late, and stale-epoch frames", () => {
    const store = useChatSpikeStore.getState();
    const { messageId, operationId, epoch } = store.startSyntheticStream(
      "测试流",
      false,
    );

    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq: 1,
        kind: "delta",
        payload: { deltaText: "第一段 · " },
      }),
    ).toBe("applied");

    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq: 2,
        kind: "delta",
        payload: { deltaText: "第二段" },
      }),
    ).toBe("applied");

    // Duplicate seq=2 must be dropped without duplicating text
    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq: 2,
        kind: "delta",
        payload: { deltaText: "【重复污染】" },
      }),
    ).toBe("duplicate-or-late-seq");

    // Out-of-order late seq=1 must be dropped
    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq: 1,
        kind: "delta",
        payload: { deltaText: "【乱序污染】" },
      }),
    ).toBe("duplicate-or-late-seq");

    // Stale/foreign epoch frame must be dropped
    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch: epoch + 99,
        operationId,
        seq: 3,
        kind: "delta",
        payload: { deltaText: "【跨 Epoch 污染】" },
      }),
    ).toBe("stale-epoch");

    const updated = useChatSpikeStore.getState().messagesById[messageId];
    expect(updated?.content).toBe("第一段 · 第二段");
    expect(useChatSpikeStore.getState().cursor.lastAppliedSeq).toBe(2);
    expect(useChatSpikeStore.getState().cursor.droppedFrames).toBe(3);
  });

  it("flags resyncRequired on seq gap and aligns cleanly from authoritative snapshot", () => {
    const { messageId, operationId, epoch } = useChatSpikeStore
      .getState()
      .startSyntheticStream("测试缺帧恢复", false);

    useChatSpikeStore.getState().consumeStreamFrame({
      version: 1,
      epoch,
      operationId,
      seq: 1,
      kind: "delta",
      payload: { deltaText: "A" },
    });

    // Jump straight to seq=4 -> gap detected!
    const gapDecision = useChatSpikeStore.getState().consumeStreamFrame({
      version: 1,
      epoch,
      operationId,
      seq: 4,
      kind: "delta",
      payload: { deltaText: "D" },
    });

    expect(gapDecision).toBe("gap-resync-required");
    expect(useChatSpikeStore.getState().cursor.resyncRequired).toBe(true);
    expect(useChatSpikeStore.getState().messagesById[messageId]?.content).toBe("A");

    // Align from snapshot at highWaterSeq=4 without re-running original command
    const synced = useChatSpikeStore.getState().resyncStreamFromSnapshot({
      epoch,
      operationId,
      highWaterSeq: 4,
      terminal: false,
      state: {
        content: "ABCD",
        status: "streaming",
      },
    });
    expect(synced).toBe(true);
    expect(useChatSpikeStore.getState().cursor.resyncRequired).toBe(false);
    expect(useChatSpikeStore.getState().cursor.lastAppliedSeq).toBe(4);

    // Next frame seq=5 resumes cleanly
    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq: 5,
        kind: "completed",
        payload: { deltaText: "!" },
      }),
    ).toBe("applied");

    expect(useChatSpikeStore.getState().messagesById[messageId]?.content).toBe(
      "ABCD!",
    );
    expect(useChatSpikeStore.getState().messagesById[messageId]?.status).toBe(
      "completed",
    );

    // Late frame after terminal state is rejected
    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq: 6,
        kind: "delta",
        payload: { deltaText: "复活污染" },
      }),
    ).toBe("after-terminal");
  });

  it("invalidates in-flight stream when accepted connection epoch rotates", () => {
    const { messageId, operationId, epoch } = useChatSpikeStore
      .getState()
      .startSyntheticStream("测试换绑中断", false);

    const newEpoch = useChatSpikeStore.getState().rotateEpoch();
    expect(newEpoch).toBe(epoch + 1);
    expect(useChatSpikeStore.getState().messagesById[messageId]?.status).toBe(
      "interrupted",
    );

    // Old epoch frame arriving late is rejected as stale-epoch
    expect(
      useChatSpikeStore.getState().consumeStreamFrame({
        version: 1,
        epoch,
        operationId,
        seq: 1,
        kind: "delta",
        payload: { deltaText: "旧连接残余" },
      }),
    ).toBe("stale-epoch");
  });

  it("allows sequence jumps on replaceable-snapshot while requiring exact +1n or >= gapToSeq live snapshot on strict-delta", () => {
    let table = createStreamWatermarkTable(1);

    const snapJump = evaluateStreamEnvelope(
      table,
      {
        topologyEpoch: "1",
        nodeId: "local",
        streamKey: "quota",
        nodeEpoch: "9",
        credentialRevision: "1",
        seq: "15",
      },
      { mode: "replaceable-snapshot" },
    );
    expect(snapJump.accepted).toBe(true);
    table = snapJump.nextTable;

    const delta1 = evaluateStreamEnvelope(
      table,
      {
        topologyEpoch: "1",
        nodeId: "local",
        streamKey: "chat:c-guard:g-1",
        nodeEpoch: "9",
        credentialRevision: "1",
        seq: "1",
      },
      { mode: "strict-delta" },
    );
    expect(delta1.accepted).toBe(true);
    table = delta1.nextTable;

    const deltaGap = evaluateStreamEnvelope(
      table,
      {
        topologyEpoch: "1",
        nodeId: "local",
        streamKey: "chat:c-guard:g-1",
        nodeEpoch: "9",
        credentialRevision: "1",
        seq: "4",
      },
      { mode: "strict-delta" },
    );
    expect(deltaGap.accepted).toBe(false);
    expect(deltaGap.reason).toBe("gap-resync-required");
    table = deltaGap.nextTable;

    const staleSnap = applyAuthoritativeLiveSnapshot(table, {
      envelope: {
        topologyEpoch: "1",
        nodeId: "local",
        streamKey: "chat:c-guard:g-1",
        nodeEpoch: "9",
        credentialRevision: "1",
        seq: "3",
      },
      snapshotHighWaterSeq: "3",
    });
    expect(staleSnap.applied).toBe(false);
    expect(staleSnap.reason).toBe("stale-snapshot-seq");

    const validSnap = applyAuthoritativeLiveSnapshot(staleSnap.nextTable, {
      envelope: {
        topologyEpoch: "1",
        nodeId: "local",
        streamKey: "chat:c-guard:g-1",
        nodeEpoch: "9",
        credentialRevision: "1",
        seq: "5",
      },
      snapshotHighWaterSeq: "5",
    });
    expect(validSnap.applied).toBe(true);
    expect(validSnap.nextExpectedSeqRaw).toBe("6");
  });
});
