import type { UInt64Input } from "@/lib/bridge-client";
import { parseUInt64Exact } from "@/stores/operation-guard";

/**
 * Stream-Partitioned BigInt Watermark Table, Singleflight Live-Snapshot Resync,
 * and Controllable 16ms Frame Coalescing Batcher (Phase 3 / L1-04 §1.1).
 *
 * Key invariants:
 * - `nodeId` is ALWAYS validated as a non-empty trimmed string ("local" | "remote-..."),
 *   and NEVER parsed as `BigInt`.
 * - Numeric envelope fields (`topologyEpoch`, `nodeEpoch`, `credentialRevision`, `seq`)
 *   are parsed strictly via `parseUInt64Exact` (`BigInt`, full 64-bit > 2^53 precision).
 * - Watermarks are partitioned by `(nodeId, streamKey)` so `quota` `seq=10` on a node
 *   never suppresses `chat:c1:g1` `seq=1` on the same node.
 * - Advancing `nodeEpoch` or `credentialRevision` on Node A only resets Node A's stale
 *   partitions and NEVER clears or touches Node B's online slices.
 */

export const DEFAULT_LOCAL_NODE_ID = "local";
export const FRAME_COALESCE_WINDOW_MS = 16;

const MAX_UINT64 = 18446744073709551615n;

export interface StreamWatermarkEnvelope {
  readonly topologyEpoch: string;
  readonly nodeId: string;
  readonly streamKey: string;
  readonly nodeEpoch: string;
  readonly credentialRevision: string;
  readonly seq: string;
}

export type StreamWatermarkMode = "replaceable-snapshot" | "strict-delta";

export type StreamWatermarkDecisionReason =
  | "applied"
  | "invalid-node-id"
  | "invalid-stream-key"
  | "invalid-uint64"
  | "stale-view-generation"
  | "stale-topology-epoch"
  | "stale-node-epoch"
  | "stale-credential-revision"
  | "duplicate-or-late-seq"
  | "gap-resync-required"
  | "resync-pending"
  | "stale-snapshot-seq";

export interface StreamPartitionState {
  readonly nodeId: string;
  readonly streamKey: string;
  readonly mode: StreamWatermarkMode;
  readonly initialized: boolean;
  readonly topologyEpochRaw: string;
  readonly nodeEpochRaw: string;
  readonly credentialRevisionRaw: string;
  readonly highWaterSeqRaw: string;
  readonly pausedForResync: boolean;
  readonly gapFromSeqRaw: string | null;
  readonly gapToSeqRaw: string | null;
  readonly droppedCount: number;
  readonly resyncCount: number;
  readonly staleSnapshotRejections: number;
  readonly lastDecision: StreamWatermarkDecisionReason | null;
}

export interface NodeSessionBarrier {
  readonly nodeId: string;
  readonly nodeEpochRaw: string;
  readonly credentialRevisionRaw: string;
  readonly initialized: boolean;
}

export interface StreamWatermarkTableState {
  readonly viewGeneration: number;
  readonly minTopologyEpochRaw: string;
  readonly droppedStaleViewCount: number;
  readonly nodeBarriers: Readonly<Record<string, NodeSessionBarrier>>;
  readonly partitions: Readonly<Record<string, StreamPartitionState>>;
}

export interface EvaluateStreamEnvelopeOptions {
  readonly mode?: StreamWatermarkMode;
  readonly capturedViewGeneration?: number;
  /**
   * Set `true` ONLY on a fresh authoritative connection baseline snapshot
   * (`replaceable-snapshot`), allowing a restarted node process with a newly
   * generated random `nodeEpoch` to re-establish baseline without magnitude
   * comparison against the previous process's `nodeEpoch`.
   */
  readonly authoritativeBaseline?: boolean;
  /** Explicit `resyncRequired` signal or channel drop marker. */
  readonly resyncRequired?: boolean;
}

export interface StreamEnvelopeEvaluationResult {
  readonly accepted: boolean;
  readonly reason: StreamWatermarkDecisionReason;
  readonly triggersResync: boolean;
  readonly partition: StreamPartitionState | null;
  readonly nextTable: StreamWatermarkTableState;
}

export interface AuthoritativeLiveSnapshotInput {
  readonly envelope: StreamWatermarkEnvelope;
  readonly snapshotHighWaterSeq?: UInt64Input;
}

export interface LiveSnapshotEvaluationResult {
  readonly applied: boolean;
  readonly reason: StreamWatermarkDecisionReason;
  readonly nextExpectedSeqRaw: string | null;
  readonly partition: StreamPartitionState | null;
  readonly nextTable: StreamWatermarkTableState;
}

export function isValidStreamNodeId(nodeId: unknown): nodeId is string {
  return (
    typeof nodeId === "string" &&
    nodeId.trim().length > 0 &&
    nodeId === nodeId.trim()
  );
}

export function isValidStreamKey(streamKey: unknown): streamKey is string {
  return (
    typeof streamKey === "string" &&
    streamKey.trim().length > 0 &&
    streamKey === streamKey.trim()
  );
}

export function makeStreamPartitionKey(
  nodeId: string,
  streamKey: string,
): string {
  return `${nodeId}\u0000${streamKey}`;
}

export function createInitialStreamPartition(
  nodeId: string,
  streamKey: string,
  mode: StreamWatermarkMode = "replaceable-snapshot",
): StreamPartitionState {
  return {
    nodeId,
    streamKey,
    mode,
    initialized: false,
    topologyEpochRaw: "0",
    nodeEpochRaw: "0",
    credentialRevisionRaw: "0",
    highWaterSeqRaw: "0",
    pausedForResync: false,
    gapFromSeqRaw: null,
    gapToSeqRaw: null,
    droppedCount: 0,
    resyncCount: 0,
    staleSnapshotRejections: 0,
    lastDecision: null,
  };
}

export function createStreamWatermarkTable(
  initialViewGeneration = 1,
  minTopologyEpoch: UInt64Input = "0",
): StreamWatermarkTableState {
  const minTop = parseUInt64Exact(minTopologyEpoch) ?? 0n;
  const normalizedGen =
    Number.isInteger(initialViewGeneration) && initialViewGeneration >= 1
      ? initialViewGeneration
      : 1;
  return {
    viewGeneration: normalizedGen,
    minTopologyEpochRaw: minTop.toString(),
    droppedStaleViewCount: 0,
    nodeBarriers: {},
    partitions: {},
  };
}

export function getStreamPartition(
  table: StreamWatermarkTableState,
  nodeId: string,
  streamKey: string,
): StreamPartitionState | undefined {
  return table.partitions[makeStreamPartitionKey(nodeId, streamKey)];
}

export function advanceStreamViewGeneration(
  table: StreamWatermarkTableState,
): {
  readonly nextViewGeneration: number;
  readonly nextTable: StreamWatermarkTableState;
} {
  const nextViewGeneration = table.viewGeneration + 1;
  return {
    nextViewGeneration,
    nextTable: {
      ...table,
      viewGeneration: nextViewGeneration,
    },
  };
}

export function setStreamViewGeneration(
  table: StreamWatermarkTableState,
  viewGeneration: number,
): StreamWatermarkTableState {
  if (!Number.isInteger(viewGeneration) || viewGeneration < 1) {
    return table;
  }
  if (viewGeneration === table.viewGeneration) {
    return table;
  }
  return {
    ...table,
    viewGeneration,
  };
}

function removeNodePartitionsOnly(
  partitions: Readonly<Record<string, StreamPartitionState>>,
  targetNodeId: string,
): Readonly<Record<string, StreamPartitionState>> {
  let removedAny = false;
  const next: Record<string, StreamPartitionState> = {};
  for (const [key, part] of Object.entries(partitions)) {
    if (part.nodeId === targetNodeId) {
      removedAny = true;
    } else {
      next[key] = part;
    }
  }
  return removedAny ? next : partitions;
}

/**
 * Establishes or re-establishes the authoritative session baseline for a single `nodeId`
 * (e.g. from a fresh connection snapshot).
 *
 * Intentionally does NOT require `newNodeEpoch > prevNodeEpoch`: a restarted process
 * generates a random new `nodeEpoch` and establishes its baseline cleanly while
 * strictly preserving every other online `nodeId`'s partitions and barriers.
 */
export function establishNodeSessionBaseline(
  table: StreamWatermarkTableState,
  params: {
    readonly nodeId: string;
    readonly nodeEpoch: UInt64Input;
    readonly credentialRevision: UInt64Input;
    readonly topologyEpoch?: UInt64Input;
  },
): StreamWatermarkTableState {
  if (!isValidStreamNodeId(params.nodeId)) {
    return table;
  }
  const nodeEpochBig = parseUInt64Exact(params.nodeEpoch);
  const credRevBig = parseUInt64Exact(params.credentialRevision);
  if (nodeEpochBig === null || credRevBig === null) {
    return table;
  }

  let nextMinTopRaw = table.minTopologyEpochRaw;
  if (params.topologyEpoch !== undefined) {
    const topBig = parseUInt64Exact(params.topologyEpoch);
    const curMinTop = BigInt(table.minTopologyEpochRaw);
    if (topBig !== null && topBig > curMinTop) {
      nextMinTopRaw = topBig.toString();
    }
  }

  const nextNodeEpochRaw = nodeEpochBig.toString();
  const nextCredRevRaw = credRevBig.toString();
  const existingBarrier = table.nodeBarriers[params.nodeId];
  const sessionChanged =
    existingBarrier !== undefined &&
    existingBarrier.initialized &&
    (existingBarrier.nodeEpochRaw !== nextNodeEpochRaw ||
      existingBarrier.credentialRevisionRaw !== nextCredRevRaw);

  const nextPartitions = sessionChanged
    ? removeNodePartitionsOnly(table.partitions, params.nodeId)
    : table.partitions;

  return {
    ...table,
    minTopologyEpochRaw: nextMinTopRaw,
    nodeBarriers: {
      ...table.nodeBarriers,
      [params.nodeId]: {
        nodeId: params.nodeId,
        nodeEpochRaw: nextNodeEpochRaw,
        credentialRevisionRaw: nextCredRevRaw,
        initialized: true,
      },
    },
    partitions: nextPartitions,
  };
}

/**
 * Advances `credentialRevision` barrier monotonically within the same `nodeEpoch`
 * for a single `nodeId`, leaving all other `nodeId` slices untouched.
 */
export function advanceNodeCredentialBarrier(
  table: StreamWatermarkTableState,
  params: {
    readonly nodeId: string;
    readonly nodeEpoch: UInt64Input;
    readonly credentialRevision: UInt64Input;
  },
): StreamWatermarkTableState {
  if (!isValidStreamNodeId(params.nodeId)) {
    return table;
  }
  const nodeEpochBig = parseUInt64Exact(params.nodeEpoch);
  const credRevBig = parseUInt64Exact(params.credentialRevision);
  if (nodeEpochBig === null || credRevBig === null) {
    return table;
  }

  const existing = table.nodeBarriers[params.nodeId];
  if (existing?.initialized) {
    if (BigInt(existing.nodeEpochRaw) !== nodeEpochBig) {
      return table;
    }
    if (credRevBig <= BigInt(existing.credentialRevisionRaw)) {
      return table;
    }
  }

  return establishNodeSessionBaseline(table, params);
}

/**
 * Seeds a `strict-delta` partition at a known baseline `highWaterSeq`
 * (e.g. `highWaterSeq = "0"` or an initial snapshot `seq`), so the next
 * accepted delta must be `highWaterSeq + 1n`.
 */
export function seedStrictDeltaPartition(
  table: StreamWatermarkTableState,
  envelope: StreamWatermarkEnvelope,
): StreamWatermarkTableState {
  if (
    !isValidStreamNodeId(envelope.nodeId) ||
    !isValidStreamKey(envelope.streamKey)
  ) {
    return table;
  }
  const topBig = parseUInt64Exact(envelope.topologyEpoch);
  const nodeEpochBig = parseUInt64Exact(envelope.nodeEpoch);
  const credRevBig = parseUInt64Exact(envelope.credentialRevision);
  const seqBig = parseUInt64Exact(envelope.seq);
  if (
    topBig === null ||
    nodeEpochBig === null ||
    credRevBig === null ||
    seqBig === null
  ) {
    return table;
  }

  const curMinTop = BigInt(table.minTopologyEpochRaw);
  if (topBig < curMinTop) {
    return table;
  }

  const existingBarrier = table.nodeBarriers[envelope.nodeId];
  if (existingBarrier?.initialized) {
    if (BigInt(existingBarrier.nodeEpochRaw) !== nodeEpochBig) {
      return table;
    }
    if (credRevBig < BigInt(existingBarrier.credentialRevisionRaw)) {
      return table;
    }
  }

  const key = makeStreamPartitionKey(envelope.nodeId, envelope.streamKey);
  const prev = table.partitions[key];
  const nextPartition: StreamPartitionState = {
    nodeId: envelope.nodeId,
    streamKey: envelope.streamKey,
    mode: "strict-delta",
    initialized: true,
    topologyEpochRaw: topBig.toString(),
    nodeEpochRaw: nodeEpochBig.toString(),
    credentialRevisionRaw: credRevBig.toString(),
    highWaterSeqRaw: seqBig.toString(),
    pausedForResync: false,
    gapFromSeqRaw: null,
    gapToSeqRaw: null,
    droppedCount: prev?.droppedCount ?? 0,
    resyncCount: prev?.resyncCount ?? 0,
    staleSnapshotRejections: prev?.staleSnapshotRejections ?? 0,
    lastDecision: "applied",
  };

  return {
    ...table,
    minTopologyEpochRaw: (topBig > curMinTop ? topBig : curMinTop).toString(),
    nodeBarriers: {
      ...table.nodeBarriers,
      [envelope.nodeId]: {
        nodeId: envelope.nodeId,
        nodeEpochRaw: nodeEpochBig.toString(),
        credentialRevisionRaw: credRevBig.toString(),
        initialized: true,
      },
    },
    partitions: {
      ...table.partitions,
      [key]: nextPartition,
    },
  };
}

/**
 * Marks a `strict-delta` partition as paused for singleflight `GetLiveSnapshot` resync
 * (e.g. on channel drop or out-of-band `resyncRequired` signal).
 */
export function markStreamPartitionResyncRequired(
  table: StreamWatermarkTableState,
  nodeId: string,
  streamKey: string,
  observedGapToSeq?: UInt64Input,
): StreamWatermarkTableState {
  if (!isValidStreamNodeId(nodeId) || !isValidStreamKey(streamKey)) {
    return table;
  }
  const key = makeStreamPartitionKey(nodeId, streamKey);
  const existing =
    table.partitions[key] ??
    createInitialStreamPartition(nodeId, streamKey, "strict-delta");
  const highWater = BigInt(existing.highWaterSeqRaw);
  const prevGapTo =
    existing.gapToSeqRaw !== null ? BigInt(existing.gapToSeqRaw) : highWater;
  const observedBig =
    observedGapToSeq !== undefined
      ? (parseUInt64Exact(observedGapToSeq) ?? prevGapTo)
      : prevGapTo;
  const effectiveGapTo = observedBig > prevGapTo ? observedBig : prevGapTo;

  const updated: StreamPartitionState = {
    ...existing,
    pausedForResync: true,
    gapFromSeqRaw: existing.gapFromSeqRaw ?? highWater.toString(),
    gapToSeqRaw: effectiveGapTo.toString(),
    resyncCount: existing.pausedForResync
      ? existing.resyncCount
      : existing.resyncCount + 1,
    lastDecision: "gap-resync-required",
  };

  return {
    ...table,
    partitions: {
      ...table.partitions,
      [key]: updated,
    },
  };
}

export function evaluateStreamEnvelope(
  table: StreamWatermarkTableState,
  envelope: StreamWatermarkEnvelope,
  options: EvaluateStreamEnvelopeOptions = {},
): StreamEnvelopeEvaluationResult {
  if (
    options.capturedViewGeneration !== undefined &&
    options.capturedViewGeneration !== table.viewGeneration
  ) {
    return {
      accepted: false,
      reason: "stale-view-generation",
      triggersResync: false,
      partition: null,
      nextTable: {
        ...table,
        droppedStaleViewCount: table.droppedStaleViewCount + 1,
      },
    };
  }

  if (!isValidStreamNodeId(envelope.nodeId)) {
    return {
      accepted: false,
      reason: "invalid-node-id",
      triggersResync: false,
      partition: null,
      nextTable: table,
    };
  }

  if (!isValidStreamKey(envelope.streamKey)) {
    return {
      accepted: false,
      reason: "invalid-stream-key",
      triggersResync: false,
      partition: null,
      nextTable: table,
    };
  }

  const key = makeStreamPartitionKey(envelope.nodeId, envelope.streamKey);
  const existingPartition = table.partitions[key];
  const mode: StreamWatermarkMode =
    options.mode ?? existingPartition?.mode ?? "replaceable-snapshot";

  const rejectOnPartition = (
    baseTable: StreamWatermarkTableState,
    reason: StreamWatermarkDecisionReason,
    triggersResync = false,
  ): StreamEnvelopeEvaluationResult => {
    const cur = baseTable.partitions[key];
    if (!cur) {
      return {
        accepted: false,
        reason,
        triggersResync,
        partition: null,
        nextTable: baseTable,
      };
    }
    const nextPart: StreamPartitionState = {
      ...cur,
      droppedCount: cur.droppedCount + 1,
      lastDecision: reason,
    };
    return {
      accepted: false,
      reason,
      triggersResync,
      partition: nextPart,
      nextTable: {
        ...baseTable,
        partitions: {
          ...baseTable.partitions,
          [key]: nextPart,
        },
      },
    };
  };

  const topEpoch = parseUInt64Exact(envelope.topologyEpoch);
  const nodeEpoch = parseUInt64Exact(envelope.nodeEpoch);
  const credRev = parseUInt64Exact(envelope.credentialRevision);
  const seq = parseUInt64Exact(envelope.seq);

  if (
    topEpoch === null ||
    nodeEpoch === null ||
    credRev === null ||
    seq === null
  ) {
    return rejectOnPartition(table, "invalid-uint64");
  }

  const minTop = BigInt(table.minTopologyEpochRaw);
  if (topEpoch < minTop) {
    return rejectOnPartition(table, "stale-topology-epoch");
  }

  let workingTable: StreamWatermarkTableState =
    topEpoch > minTop
      ? { ...table, minTopologyEpochRaw: topEpoch.toString() }
      : table;

  const existingBarrier = workingTable.nodeBarriers[envelope.nodeId];
  if (options.authoritativeBaseline && mode === "replaceable-snapshot") {
    workingTable = establishNodeSessionBaseline(workingTable, {
      nodeId: envelope.nodeId,
      nodeEpoch,
      credentialRevision: credRev,
      topologyEpoch: topEpoch,
    });
  } else if (existingBarrier?.initialized) {
    const boundNodeEpoch = BigInt(existingBarrier.nodeEpochRaw);
    if (nodeEpoch !== boundNodeEpoch) {
      return rejectOnPartition(workingTable, "stale-node-epoch");
    }
    const boundCredRev = BigInt(existingBarrier.credentialRevisionRaw);
    if (credRev < boundCredRev) {
      return rejectOnPartition(workingTable, "stale-credential-revision");
    }
    if (credRev > boundCredRev) {
      workingTable = establishNodeSessionBaseline(workingTable, {
        nodeId: envelope.nodeId,
        nodeEpoch,
        credentialRevision: credRev,
        topologyEpoch: topEpoch,
      });
    }
  } else {
    workingTable = {
      ...workingTable,
      nodeBarriers: {
        ...workingTable.nodeBarriers,
        [envelope.nodeId]: {
          nodeId: envelope.nodeId,
          nodeEpochRaw: nodeEpoch.toString(),
          credentialRevisionRaw: credRev.toString(),
          initialized: true,
        },
      },
    };
  }

  const partition =
    workingTable.partitions[key] ??
    createInitialStreamPartition(envelope.nodeId, envelope.streamKey, mode);

  if (mode === "replaceable-snapshot") {
    if (options.resyncRequired) {
      const pausedPart: StreamPartitionState = {
        ...partition,
        mode,
        resyncCount: partition.resyncCount + 1,
        lastDecision: "gap-resync-required",
      };
      return {
        accepted: false,
        reason: "gap-resync-required",
        triggersResync: true,
        partition: pausedPart,
        nextTable: {
          ...workingTable,
          partitions: {
            ...workingTable.partitions,
            [key]: pausedPart,
          },
        },
      };
    }

    if (partition.initialized) {
      const highWater = BigInt(partition.highWaterSeqRaw);
      if (seq <= highWater) {
        const droppedPart: StreamPartitionState = {
          ...partition,
          droppedCount: partition.droppedCount + 1,
          lastDecision: "duplicate-or-late-seq",
        };
        return {
          accepted: false,
          reason: "duplicate-or-late-seq",
          triggersResync: false,
          partition: droppedPart,
          nextTable: {
            ...workingTable,
            partitions: {
              ...workingTable.partitions,
              [key]: droppedPart,
            },
          },
        };
      }
    }

    const acceptedPart: StreamPartitionState = {
      ...partition,
      mode: "replaceable-snapshot",
      initialized: true,
      topologyEpochRaw: topEpoch.toString(),
      nodeEpochRaw: nodeEpoch.toString(),
      credentialRevisionRaw: credRev.toString(),
      highWaterSeqRaw: seq.toString(),
      pausedForResync: false,
      gapFromSeqRaw: null,
      gapToSeqRaw: null,
      lastDecision: "applied",
    };

    return {
      accepted: true,
      reason: "applied",
      triggersResync: false,
      partition: acceptedPart,
      nextTable: {
        ...workingTable,
        partitions: {
          ...workingTable.partitions,
          [key]: acceptedPart,
        },
      },
    };
  }

  // ---- Mode: "strict-delta" ----
  const highWater = partition.initialized
    ? BigInt(partition.highWaterSeqRaw)
    : 0n;

  if (partition.pausedForResync) {
    const prevGapTo =
      partition.gapToSeqRaw !== null
        ? BigInt(partition.gapToSeqRaw)
        : highWater;
    const nextGapTo = seq > prevGapTo ? seq : prevGapTo;
    const pendingPart: StreamPartitionState = {
      ...partition,
      mode: "strict-delta",
      gapToSeqRaw: nextGapTo.toString(),
      droppedCount: partition.droppedCount + 1,
      lastDecision: "resync-pending",
    };
    return {
      accepted: false,
      reason: "resync-pending",
      triggersResync: true,
      partition: pendingPart,
      nextTable: {
        ...workingTable,
        partitions: {
          ...workingTable.partitions,
          [key]: pendingPart,
        },
      },
    };
  }

  if (options.resyncRequired) {
    const gapTo = seq > highWater ? seq : highWater;
    const resyncPart: StreamPartitionState = {
      ...partition,
      mode: "strict-delta",
      topologyEpochRaw: topEpoch.toString(),
      nodeEpochRaw: nodeEpoch.toString(),
      credentialRevisionRaw: credRev.toString(),
      pausedForResync: true,
      gapFromSeqRaw: highWater.toString(),
      gapToSeqRaw: gapTo.toString(),
      resyncCount: partition.resyncCount + 1,
      lastDecision: "gap-resync-required",
    };
    return {
      accepted: false,
      reason: "gap-resync-required",
      triggersResync: true,
      partition: resyncPart,
      nextTable: {
        ...workingTable,
        partitions: {
          ...workingTable.partitions,
          [key]: resyncPart,
        },
      },
    };
  }

  if (seq <= highWater) {
    const dupPart: StreamPartitionState = {
      ...partition,
      mode: "strict-delta",
      droppedCount: partition.droppedCount + 1,
      lastDecision: "duplicate-or-late-seq",
    };
    return {
      accepted: false,
      reason: "duplicate-or-late-seq",
      triggersResync: false,
      partition: dupPart,
      nextTable: {
        ...workingTable,
        partitions: {
          ...workingTable.partitions,
          [key]: dupPart,
        },
      },
    };
  }

  if (seq > highWater + 1n) {
    const gapPart: StreamPartitionState = {
      ...partition,
      mode: "strict-delta",
      topologyEpochRaw: topEpoch.toString(),
      nodeEpochRaw: nodeEpoch.toString(),
      credentialRevisionRaw: credRev.toString(),
      pausedForResync: true,
      gapFromSeqRaw: highWater.toString(),
      gapToSeqRaw: seq.toString(),
      droppedCount: partition.droppedCount + 1,
      resyncCount: partition.resyncCount + 1,
      lastDecision: "gap-resync-required",
    };
    return {
      accepted: false,
      reason: "gap-resync-required",
      triggersResync: true,
      partition: gapPart,
      nextTable: {
        ...workingTable,
        partitions: {
          ...workingTable.partitions,
          [key]: gapPart,
        },
      },
    };
  }

  // Contiguous next delta: seq === highWater + 1n
  const appliedPart: StreamPartitionState = {
    ...partition,
    mode: "strict-delta",
    initialized: true,
    topologyEpochRaw: topEpoch.toString(),
    nodeEpochRaw: nodeEpoch.toString(),
    credentialRevisionRaw: credRev.toString(),
    highWaterSeqRaw: seq.toString(),
    pausedForResync: false,
    gapFromSeqRaw: null,
    gapToSeqRaw: null,
    lastDecision: "applied",
  };

  return {
    accepted: true,
    reason: "applied",
    triggersResync: false,
    partition: appliedPart,
    nextTable: {
      ...workingTable,
      partitions: {
        ...workingTable.partitions,
        [key]: appliedPart,
      },
    },
  };
}

/**
 * Verifies and aligns an authoritative in-memory live snapshot against a
 * `strict-delta` (or snapshot) partition.
 *
 * Enforces `snapshotHighWaterSeq >= gapToSeq` (and `>= highWaterSeq`),
 * rejecting stale lower-watermark disk snapshots (`"stale-snapshot-seq"`)
 * without rolling back state or prematurely unpausing the delta stream.
 */
export function applyAuthoritativeLiveSnapshot(
  table: StreamWatermarkTableState,
  snapshot: AuthoritativeLiveSnapshotInput,
  capturedViewGeneration?: number,
): LiveSnapshotEvaluationResult {
  if (
    capturedViewGeneration !== undefined &&
    capturedViewGeneration !== table.viewGeneration
  ) {
    return {
      applied: false,
      reason: "stale-view-generation",
      nextExpectedSeqRaw: null,
      partition: null,
      nextTable: {
        ...table,
        droppedStaleViewCount: table.droppedStaleViewCount + 1,
      },
    };
  }

  const { envelope } = snapshot;
  if (!isValidStreamNodeId(envelope.nodeId)) {
    return {
      applied: false,
      reason: "invalid-node-id",
      nextExpectedSeqRaw: null,
      partition: null,
      nextTable: table,
    };
  }
  if (!isValidStreamKey(envelope.streamKey)) {
    return {
      applied: false,
      reason: "invalid-stream-key",
      nextExpectedSeqRaw: null,
      partition: null,
      nextTable: table,
    };
  }

  const topEpoch = parseUInt64Exact(envelope.topologyEpoch);
  const nodeEpoch = parseUInt64Exact(envelope.nodeEpoch);
  const credRev = parseUInt64Exact(envelope.credentialRevision);
  const snapSeq = parseUInt64Exact(
    snapshot.snapshotHighWaterSeq ?? envelope.seq,
  );

  if (
    topEpoch === null ||
    nodeEpoch === null ||
    credRev === null ||
    snapSeq === null
  ) {
    return {
      applied: false,
      reason: "invalid-uint64",
      nextExpectedSeqRaw: null,
      partition: null,
      nextTable: table,
    };
  }

  const minTop = BigInt(table.minTopologyEpochRaw);
  if (topEpoch < minTop) {
    return {
      applied: false,
      reason: "stale-topology-epoch",
      nextExpectedSeqRaw: null,
      partition: null,
      nextTable: table,
    };
  }

  const existingBarrier = table.nodeBarriers[envelope.nodeId];
  if (existingBarrier?.initialized) {
    if (nodeEpoch !== BigInt(existingBarrier.nodeEpochRaw)) {
      return {
        applied: false,
        reason: "stale-node-epoch",
        nextExpectedSeqRaw: null,
        partition: null,
        nextTable: table,
      };
    }
    if (credRev < BigInt(existingBarrier.credentialRevisionRaw)) {
      return {
        applied: false,
        reason: "stale-credential-revision",
        nextExpectedSeqRaw: null,
        partition: null,
        nextTable: table,
      };
    }
  }

  const key = makeStreamPartitionKey(envelope.nodeId, envelope.streamKey);
  const existingPart =
    table.partitions[key] ??
    createInitialStreamPartition(
      envelope.nodeId,
      envelope.streamKey,
      "strict-delta",
    );

  const highWater = existingPart.initialized
    ? BigInt(existingPart.highWaterSeqRaw)
    : 0n;
  const gapTo =
    existingPart.gapToSeqRaw !== null
      ? BigInt(existingPart.gapToSeqRaw)
      : highWater;
  const requiredMinSeq = gapTo >= highWater ? gapTo : highWater;

  if (snapSeq < requiredMinSeq) {
    const rejectedPart: StreamPartitionState = {
      ...existingPart,
      droppedCount: existingPart.droppedCount + 1,
      staleSnapshotRejections: existingPart.staleSnapshotRejections + 1,
      lastDecision: "stale-snapshot-seq",
    };
    return {
      applied: false,
      reason: "stale-snapshot-seq",
      nextExpectedSeqRaw: null,
      partition: rejectedPart,
      nextTable: {
        ...table,
        partitions: {
          ...table.partitions,
          [key]: rejectedPart,
        },
      },
    };
  }

  const alignedPart: StreamPartitionState = {
    ...existingPart,
    initialized: true,
    topologyEpochRaw: topEpoch.toString(),
    nodeEpochRaw: nodeEpoch.toString(),
    credentialRevisionRaw: credRev.toString(),
    highWaterSeqRaw: snapSeq.toString(),
    pausedForResync: false,
    gapFromSeqRaw: null,
    gapToSeqRaw: null,
    lastDecision: "applied",
  };

  const nextMinTopRaw = (topEpoch > minTop ? topEpoch : minTop).toString();
  const nextExpectedSeqRaw =
    snapSeq < MAX_UINT64 ? (snapSeq + 1n).toString() : null;

  return {
    applied: true,
    reason: "applied",
    nextExpectedSeqRaw,
    partition: alignedPart,
    nextTable: {
      ...table,
      minTopologyEpochRaw: nextMinTopRaw,
      nodeBarriers: {
        ...table.nodeBarriers,
        [envelope.nodeId]: {
          nodeId: envelope.nodeId,
          nodeEpochRaw: nodeEpoch.toString(),
          credentialRevisionRaw: credRev.toString(),
          initialized: true,
        },
      },
      partitions: {
        ...table.partitions,
        [key]: alignedPart,
      },
    },
  };
}

// ---- Singleflight Live-Snapshot Resync Coordinator ----

export interface LiveSnapshotEnvelopePayload<TProjection> {
  readonly envelope: StreamWatermarkEnvelope;
  readonly snapshotHighWaterSeq: string;
  readonly projection: TProjection;
}

export interface SingleflightResyncCoordinatorOptions<TProjection> {
  readonly getTable: () => StreamWatermarkTableState;
  readonly setTable: (nextTable: StreamWatermarkTableState) => void;
  readonly fetchLiveSnapshot: (
    nodeId: string,
    streamKey: string,
  ) => Promise<LiveSnapshotEnvelopePayload<TProjection>>;
  readonly onApplySnapshot: (params: {
    readonly nodeId: string;
    readonly streamKey: string;
    readonly snapshot: LiveSnapshotEnvelopePayload<TProjection>;
    readonly evaluation: LiveSnapshotEvaluationResult;
  }) => void;
  readonly onSnapshotError?: (
    nodeId: string,
    streamKey: string,
    error: unknown,
  ) => void;
}

export interface SingleflightResyncCoordinator<TProjection> {
  resync: (
    nodeId: string,
    streamKey: string,
  ) => Promise<LiveSnapshotEvaluationResult | null>;
  isInFlight: (nodeId: string, streamKey: string) => boolean;
  inFlightCount: () => number;
  reset: () => void;
}

export function createSingleflightResyncCoordinator<TProjection>(
  options: SingleflightResyncCoordinatorOptions<TProjection>,
): SingleflightResyncCoordinator<TProjection> {
  const inFlight = new Map<
    string,
    Promise<LiveSnapshotEvaluationResult | null>
  >();
  let generation = 0;

  return {
    resync(nodeId, streamKey) {
      if (!isValidStreamNodeId(nodeId) || !isValidStreamKey(streamKey)) {
        return Promise.resolve(null);
      }
      const key = makeStreamPartitionKey(nodeId, streamKey);
      const existingFlight = inFlight.get(key);
      if (existingFlight) {
        return existingFlight;
      }

      const coordinatorGen = generation;
      const capturedViewGen = options.getTable().viewGeneration;

      let fetchPromise: Promise<LiveSnapshotEnvelopePayload<TProjection>>;
      try {
        fetchPromise = options.fetchLiveSnapshot(nodeId, streamKey);
      } catch (syncErr) {
        fetchPromise = Promise.reject(syncErr);
      }

      let task: Promise<LiveSnapshotEvaluationResult | null> | null = null;
      const startedTask = (async (): Promise<LiveSnapshotEvaluationResult | null> => {
        try {
          const snapshot = await fetchPromise;
          if (coordinatorGen !== generation) {
            return null;
          }
          const evaluation = applyAuthoritativeLiveSnapshot(
            options.getTable(),
            {
              envelope: snapshot.envelope,
              snapshotHighWaterSeq: snapshot.snapshotHighWaterSeq,
            },
            capturedViewGen,
          );
          if (evaluation.applied) {
            options.onApplySnapshot({
              nodeId,
              streamKey,
              snapshot,
              evaluation,
            });
          } else {
            options.setTable(evaluation.nextTable);
          }
          return evaluation;
        } catch (err) {
          if (coordinatorGen === generation) {
            options.onSnapshotError?.(nodeId, streamKey, err);
          }
          return null;
        } finally {
          if (task !== null && inFlight.get(key) === task) {
            inFlight.delete(key);
          }
        }
      })();

      task = startedTask;
      inFlight.set(key, startedTask);
      return startedTask;
    },

    isInFlight(nodeId, streamKey) {
      return inFlight.has(makeStreamPartitionKey(nodeId, streamKey));
    },

    inFlightCount() {
      return inFlight.size;
    },

    reset() {
      generation += 1;
      inFlight.clear();
    },
  };
}

// ---- Controllable 16ms / rAF Coalescing Frame Batcher ----

export interface FrameBatcherClock {
  now: () => number;
  schedule: (callback: () => void, delayMs: number) => unknown;
  cancel: (handle: unknown) => void;
}

export interface ControllableFrameClock extends FrameBatcherClock {
  advanceBy: (deltaMs: number) => void;
  pendingTimersCount: () => number;
  reset: (initialNowMs?: number) => void;
}

interface ScheduledFakeTimer {
  readonly id: number;
  readonly dueAt: number;
  readonly callback: () => void;
}

/**
 * Deterministic fake clock for `U07` / `U08` frame-batcher unit tests.
 * Fires scheduled callbacks in exact `dueAt` chronological order across multi-frame advances.
 */
export function createControllableFrameClock(
  initialNowMs = 0,
): ControllableFrameClock {
  let currentNow = initialNowMs;
  let nextId = 1;
  const timers = new Map<number, ScheduledFakeTimer>();

  return {
    now: () => currentNow,
    schedule(callback, delayMs) {
      const id = nextId++;
      const clampedDelay = Math.max(0, delayMs);
      timers.set(id, {
        id,
        dueAt: currentNow + clampedDelay,
        callback,
      });
      return id;
    },
    cancel(handle) {
      if (typeof handle === "number") {
        timers.delete(handle);
      }
    },
    advanceBy(deltaMs) {
      if (!(deltaMs >= 0)) {
        return;
      }
      const targetNow = currentNow + deltaMs;
      while (true) {
        let earliest: ScheduledFakeTimer | null = null;
        for (const item of timers.values()) {
          if (item.dueAt <= targetNow) {
            if (
              earliest === null ||
              item.dueAt < earliest.dueAt ||
              (item.dueAt === earliest.dueAt && item.id < earliest.id)
            ) {
              earliest = item;
            }
          }
        }
        if (!earliest) {
          break;
        }
        timers.delete(earliest.id);
        currentNow = earliest.dueAt;
        earliest.callback();
      }
      currentNow = targetNow;
    },
    pendingTimersCount: () => timers.size,
    reset(nextInitialNow = 0) {
      currentNow = nextInitialNow;
      timers.clear();
    },
  };
}

interface NativeFrameHandle {
  readonly kind: "raf" | "timeout";
  readonly id: number;
}

export const defaultFrameBatcherClock: FrameBatcherClock = {
  now: () =>
    typeof performance !== "undefined" && typeof performance.now === "function"
      ? performance.now()
      : Date.now(),
  schedule(callback, delayMs) {
    if (
      delayMs <= FRAME_COALESCE_WINDOW_MS &&
      typeof globalThis.requestAnimationFrame === "function" &&
      delayMs === 0
    ) {
      const id = globalThis.requestAnimationFrame(() => callback());
      return { kind: "raf", id } satisfies NativeFrameHandle;
    }
    const id = globalThis.setTimeout(
      callback,
      Math.max(0, delayMs),
    ) as unknown as number;
    return { kind: "timeout", id } satisfies NativeFrameHandle;
  },
  cancel(handle) {
    if (!handle || typeof handle !== "object") {
      return;
    }
    const typed = handle as NativeFrameHandle;
    if (
      typed.kind === "raf" &&
      typeof globalThis.cancelAnimationFrame === "function"
    ) {
      globalThis.cancelAnimationFrame(typed.id);
    } else if (typed.kind === "timeout") {
      globalThis.clearTimeout(typed.id);
    }
  },
};

export interface CreateFrameBatcherOptions<TItem, TBatch> {
  readonly windowMs?: number;
  readonly clock?: FrameBatcherClock;
  readonly createEmptyBatch: () => TBatch;
  readonly accumulate: (batch: TBatch, item: TItem) => void;
  readonly onFlush: (batch: TBatch) => void;
}

export interface FrameBatcherStats {
  readonly enqueuedCount: number;
  readonly commitCount: number;
}

export interface FrameBatcher<TItem> {
  enqueue: (item: TItem) => void;
  flushNow: () => boolean;
  cancel: () => void;
  hasPending: () => boolean;
  getStats: () => FrameBatcherStats;
  resetStats: () => void;
}

/**
 * Coalesces rapid incoming delta frames into at most 1 store commit per `16ms` window.
 * Accumulates incoming tokens in-place in $O(1)$ without intermediate Zustand `set()` calls.
 */
export function createFrameBatcher<TItem, TBatch = TItem[]>(
  options: CreateFrameBatcherOptions<TItem, TBatch>,
): FrameBatcher<TItem> {
  const windowMs = Math.max(1, options.windowMs ?? FRAME_COALESCE_WINDOW_MS);
  const clock = options.clock ?? defaultFrameBatcherClock;

  let pendingBatch: TBatch | null = null;
  let scheduledHandle: unknown = null;
  let windowOpenedAtMs = 0;
  let enqueuedCount = 0;
  let commitCount = 0;

  const commitPending = (): boolean => {
    if (scheduledHandle !== null) {
      clock.cancel(scheduledHandle);
      scheduledHandle = null;
    }
    if (pendingBatch === null) {
      return false;
    }
    const readyBatch = pendingBatch;
    pendingBatch = null;
    commitCount += 1;
    options.onFlush(readyBatch);
    return true;
  };

  const onTimerWake = (): void => {
    scheduledHandle = null;
    if (pendingBatch === null) {
      return;
    }
    const elapsed = clock.now() - windowOpenedAtMs;
    if (elapsed + 0.0001 < windowMs) {
      scheduledHandle = clock.schedule(onTimerWake, windowMs - elapsed);
      return;
    }
    commitPending();
  };

  return {
    enqueue(item) {
      enqueuedCount += 1;
      if (pendingBatch === null) {
        pendingBatch = options.createEmptyBatch();
        windowOpenedAtMs = clock.now();
      }
      options.accumulate(pendingBatch, item);
      if (scheduledHandle === null) {
        scheduledHandle = clock.schedule(onTimerWake, windowMs);
      }
    },

    flushNow() {
      return commitPending();
    },

    cancel() {
      if (scheduledHandle !== null) {
        clock.cancel(scheduledHandle);
        scheduledHandle = null;
      }
      pendingBatch = null;
    },

    hasPending() {
      return pendingBatch !== null;
    },

    getStats() {
      return {
        enqueuedCount,
        commitCount,
      };
    },

    resetStats() {
      enqueuedCount = 0;
      commitCount = 0;
    },
  };
}
