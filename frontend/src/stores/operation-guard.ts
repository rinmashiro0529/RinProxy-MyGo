import type {
  OperationFrameDTO,
  OperationSnapshotDTO,
  UInt64Input,
} from "@/lib/bridge-client";

/**
 * Epoch + Monotonic Sequence Guard (ARCHITECTURE.md §4, CONTRACTS.md §5, INV-033).
 *
 * Supports both decimal `UInt64` strings (as generated in `src/bindings/system.ts` `Frame` / `Snapshot`)
 * and integer inputs via exact `BigInt` comparison, never losing 64-bit precision.
 */

export interface OperationCursorState {
  readonly acceptedEpoch: number;
  readonly acceptedEpochRaw: string;
  readonly operationId: string | null;
  readonly lastAppliedSeq: number;
  readonly lastAppliedSeqRaw: string;
  readonly terminal: boolean;
  readonly resyncRequired: boolean;
  readonly droppedFrames: number;
  readonly lastDropReason: FrameDecisionReason | null;
}

export type FrameDecisionReason =
  | "applied"
  | "invalid-uint64"
  | "stale-epoch"
  | "foreign-operation"
  | "after-terminal"
  | "resync-pending"
  | "duplicate-or-late-seq"
  | "gap-resync-required";

export interface FrameEvaluationResult {
  readonly accepted: boolean;
  readonly reason: FrameDecisionReason;
  readonly nextCursor: OperationCursorState;
}

const MAX_UINT64 = 18446744073709551615n;

export function parseUInt64Exact(input: UInt64Input): bigint | null {
  if (typeof input === "bigint") {
    return input >= 0n && input <= MAX_UINT64 ? input : null;
  }
  if (typeof input === "number") {
    if (!Number.isSafeInteger(input) || input < 0) {
      return null;
    }
    return BigInt(input);
  }
  if (typeof input === "string" && /^(?:0|[1-9]\d{0,19})$/.test(input)) {
    const v = BigInt(input);
    return v >= 0n && v <= MAX_UINT64 ? v : null;
  }
  return null;
}

function toSafePreviewNumber(value: bigint): number {
  return value <= BigInt(Number.MAX_SAFE_INTEGER)
    ? Number(value)
    : Number.MAX_SAFE_INTEGER;
}

export function createInitialCursor(
  acceptedEpoch: UInt64Input = 1,
): OperationCursorState {
  const epochBig = parseUInt64Exact(acceptedEpoch) ?? 1n;
  return {
    acceptedEpoch: toSafePreviewNumber(epochBig),
    acceptedEpochRaw: epochBig.toString(),
    operationId: null,
    lastAppliedSeq: 0,
    lastAppliedSeqRaw: "0",
    terminal: false,
    resyncRequired: false,
    droppedFrames: 0,
    lastDropReason: null,
  };
}

export function bindOperationReceipt(
  current: OperationCursorState,
  receipt: { epoch: UInt64Input; operationId: string },
): OperationCursorState {
  const receiptEpoch = parseUInt64Exact(receipt.epoch);
  const currentEpoch = BigInt(current.acceptedEpochRaw);
  if (receiptEpoch === null || receiptEpoch < currentEpoch) {
    return {
      ...current,
      droppedFrames: current.droppedFrames + 1,
      lastDropReason: receiptEpoch === null ? "invalid-uint64" : "stale-epoch",
    };
  }
  return {
    acceptedEpoch: toSafePreviewNumber(receiptEpoch),
    acceptedEpochRaw: receiptEpoch.toString(),
    operationId: receipt.operationId,
    lastAppliedSeq: 0,
    lastAppliedSeqRaw: "0",
    terminal: false,
    resyncRequired: false,
    droppedFrames: current.droppedFrames,
    lastDropReason: null,
  };
}

export function advanceAcceptedEpoch(
  current: OperationCursorState,
  nextEpoch: UInt64Input,
): OperationCursorState {
  const nextBig = parseUInt64Exact(nextEpoch);
  const currentBig = BigInt(current.acceptedEpochRaw);
  if (nextBig === null || nextBig <= currentBig) {
    return current;
  }
  return {
    acceptedEpoch: toSafePreviewNumber(nextBig),
    acceptedEpochRaw: nextBig.toString(),
    operationId: null,
    lastAppliedSeq: 0,
    lastAppliedSeqRaw: "0",
    terminal: false,
    resyncRequired: false,
    droppedFrames: current.droppedFrames,
    lastDropReason: null,
  };
}

function isTerminalKind(kind: OperationFrameDTO["kind"]): boolean {
  return (
    kind === "completed" ||
    kind === "failed" ||
    kind === "cancelled" ||
    kind === "canceled"
  );
}

export function evaluateOperationFrame(
  cursor: OperationCursorState,
  frame: OperationFrameDTO,
): FrameEvaluationResult {
  const frameEpoch = parseUInt64Exact(frame.epoch);
  const frameSeq = parseUInt64Exact(frame.seq);
  if (frameEpoch === null || frameSeq === null) {
    return {
      accepted: false,
      reason: "invalid-uint64",
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "invalid-uint64",
      },
    };
  }

  const expectedEpoch = BigInt(cursor.acceptedEpochRaw);
  if (frameEpoch !== expectedEpoch) {
    return {
      accepted: false,
      reason: "stale-epoch",
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "stale-epoch",
      },
    };
  }

  if (!cursor.operationId || frame.operationId !== cursor.operationId) {
    return {
      accepted: false,
      reason: "foreign-operation",
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "foreign-operation",
      },
    };
  }

  if (cursor.terminal) {
    return {
      accepted: false,
      reason: "after-terminal",
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "after-terminal",
      },
    };
  }

  if (cursor.resyncRequired) {
    return {
      accepted: false,
      reason: "resync-pending",
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "resync-pending",
      },
    };
  }

  if (frame.kind === "resyncRequired") {
    return {
      accepted: false,
      reason: "gap-resync-required",
      nextCursor: {
        ...cursor,
        resyncRequired: true,
        lastDropReason: "gap-resync-required",
      },
    };
  }

  const lastSeq = BigInt(cursor.lastAppliedSeqRaw);
  if (frameSeq <= lastSeq) {
    return {
      accepted: false,
      reason: "duplicate-or-late-seq",
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "duplicate-or-late-seq",
      },
    };
  }

  if (frameSeq > lastSeq + 1n) {
    return {
      accepted: false,
      reason: "gap-resync-required",
      nextCursor: {
        ...cursor,
        resyncRequired: true,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "gap-resync-required",
      },
    };
  }

  return {
    accepted: true,
    reason: "applied",
    nextCursor: {
      ...cursor,
      lastAppliedSeq: toSafePreviewNumber(frameSeq),
      lastAppliedSeqRaw: frameSeq.toString(),
      terminal: isTerminalKind(frame.kind),
      lastDropReason: "applied",
    },
  };
}

export function applyOperationSnapshot<TState>(
  cursor: OperationCursorState,
  snapshot: OperationSnapshotDTO<TState>,
): { applied: boolean; nextCursor: OperationCursorState } {
  const snapEpoch = parseUInt64Exact(snapshot.epoch);
  const snapSeq = parseUInt64Exact(snapshot.highWaterSeq);
  if (snapEpoch === null || snapSeq === null) {
    return {
      applied: false,
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "invalid-uint64",
      },
    };
  }
  if (snapEpoch !== BigInt(cursor.acceptedEpochRaw)) {
    return {
      applied: false,
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "stale-epoch",
      },
    };
  }
  if (cursor.operationId && snapshot.operationId !== cursor.operationId) {
    return {
      applied: false,
      nextCursor: {
        ...cursor,
        droppedFrames: cursor.droppedFrames + 1,
        lastDropReason: "foreign-operation",
      },
    };
  }
  return {
    applied: true,
    nextCursor: {
      ...cursor,
      operationId: snapshot.operationId,
      lastAppliedSeq: toSafePreviewNumber(snapSeq),
      lastAppliedSeqRaw: snapSeq.toString(),
      terminal: snapshot.terminal,
      resyncRequired: false,
      lastDropReason: "applied",
    },
  };
}

/**
 * Monotonic Epoch + Seq guard for replaceable workspace snapshots
 * (`ConnectionService.watch` / `QuotaService.watch`, INV-033).
 *
 * Rejects invalid UInt64 strings, stale epochs below `minAcceptedEpoch` or the
 * stream's own watermark epoch, and duplicate/out-of-order `seq` within the same epoch.
 */
export interface SnapshotWatermarkState {
  readonly initialized: boolean;
  readonly epochRaw: string;
  readonly seqRaw: string;
  readonly droppedCount: number;
  readonly lastDecision: FrameDecisionReason | null;
}

export interface SnapshotEvaluationResult {
  readonly accepted: boolean;
  readonly reason: FrameDecisionReason;
  readonly nextWatermark: SnapshotWatermarkState;
}

export function createSnapshotWatermark(): SnapshotWatermarkState {
  return {
    initialized: false,
    epochRaw: "0",
    seqRaw: "0",
    droppedCount: 0,
    lastDecision: null,
  };
}

export function maxUInt64Raw(a: UInt64Input, b: UInt64Input): string {
  const bigA = parseUInt64Exact(a) ?? 0n;
  const bigB = parseUInt64Exact(b) ?? 0n;
  return (bigA >= bigB ? bigA : bigB).toString();
}

export function evaluateReplaceableSnapshot(
  watermark: SnapshotWatermarkState,
  candidate: { readonly epoch: UInt64Input; readonly seq: UInt64Input },
  minAcceptedEpoch: UInt64Input = "0",
): SnapshotEvaluationResult {
  const candEpoch = parseUInt64Exact(candidate.epoch);
  const candSeq = parseUInt64Exact(candidate.seq);
  const floorEpoch = parseUInt64Exact(minAcceptedEpoch) ?? 0n;

  if (candEpoch === null || candSeq === null) {
    return {
      accepted: false,
      reason: "invalid-uint64",
      nextWatermark: {
        ...watermark,
        droppedCount: watermark.droppedCount + 1,
        lastDecision: "invalid-uint64",
      },
    };
  }

  const currentEpoch = BigInt(watermark.epochRaw);
  const effectiveMinEpoch =
    watermark.initialized && currentEpoch > floorEpoch
      ? currentEpoch
      : floorEpoch;

  if (candEpoch < effectiveMinEpoch) {
    return {
      accepted: false,
      reason: "stale-epoch",
      nextWatermark: {
        ...watermark,
        droppedCount: watermark.droppedCount + 1,
        lastDecision: "stale-epoch",
      },
    };
  }

  if (watermark.initialized && candEpoch === currentEpoch) {
    const currentSeq = BigInt(watermark.seqRaw);
    if (candSeq <= currentSeq) {
      return {
        accepted: false,
        reason: "duplicate-or-late-seq",
        nextWatermark: {
          ...watermark,
          droppedCount: watermark.droppedCount + 1,
          lastDecision: "duplicate-or-late-seq",
        },
      };
    }
  }

  return {
    accepted: true,
    reason: "applied",
    nextWatermark: {
      initialized: true,
      epochRaw: candEpoch.toString(),
      seqRaw: candSeq.toString(),
      droppedCount: watermark.droppedCount,
      lastDecision: "applied",
    },
  };
}

export {
  type AuthoritativeLiveSnapshotInput,
  advanceNodeCredentialBarrier,
  advanceStreamViewGeneration,
  applyAuthoritativeLiveSnapshot,
  type ControllableFrameClock,
  createControllableFrameClock,
  createFrameBatcher,
  createSingleflightResyncCoordinator,
  createStreamWatermarkTable,
  DEFAULT_LOCAL_NODE_ID,
  type EvaluateStreamEnvelopeOptions,
  establishNodeSessionBaseline,
  evaluateStreamEnvelope,
  FRAME_COALESCE_WINDOW_MS,
  type FrameBatcher,
  type FrameBatcherClock,
  type FrameBatcherStats,
  getStreamPartition,
  isValidStreamKey,
  isValidStreamNodeId,
  type LiveSnapshotEnvelopePayload,
  type LiveSnapshotEvaluationResult,
  makeStreamPartitionKey,
  markStreamPartitionResyncRequired,
  type NodeSessionBarrier,
  type SingleflightResyncCoordinator,
  type StreamEnvelopeEvaluationResult,
  type StreamPartitionState,
  type StreamWatermarkDecisionReason,
  type StreamWatermarkEnvelope,
  type StreamWatermarkMode,
  type StreamWatermarkTableState,
  seedStrictDeltaPartition,
  setStreamViewGeneration,
} from "@/stores/stream-watermark";


