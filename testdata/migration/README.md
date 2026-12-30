# Logical exchange v1: synthetic offline vectors

Each child directory is one package; this README is not a package entry.
Read the wire contract and evidence in `docs/verification/wp-16-migration.md`.
All content and identities are invented; the image is a 68-byte test payload.
There are no exported accounts, real credentials or user conversations.

| Directory | Expected result |
|---|---|
| `valid/` | Canonical synthetic server/prefix and per-server preference; warn about infrastructure disclosure. |
| `inline/` | Unknown-source history, reply, attempt with UInt64.max, source, inline base64, singleton settings, memory and skill. Eight independently identifiable records. |
| `external/` | Same logical records and same bytes as `inline/`, but `attachments/pixel.png` replaces base64. Either ordering must replay without a fresh revision. |
| `truncated/` | Incomplete JSON; reject before writing. Intentionally not parseable. |
| `bad-hash/` | Well-formed base64, wrong declared SHA-256; reject. |
| `traversal/` | Unsafe relative path; do not resolve it. |
| `excluded-field/` | A nested forbidden field, even with a null value, is not ignored. |
| `duplicate-id/` | Duplicate memory ID in the input is invalid, not a replay. |
| `conflict/` | After `inline/`, a changed memory conflicts. No new conversation, FTS hits, revision, attachment reference or file may appear. |

The integration suite derives additional negative cases in `t.TempDir()`:
symlinks, size/count bombs, byte substitution, forbidden fields, invalid
relations, global ID collisions, concurrent replay and cancellation after
file finalization. No ZIP extraction, network or source checkout is needed.
