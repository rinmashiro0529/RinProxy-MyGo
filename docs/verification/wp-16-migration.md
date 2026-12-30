# WP-16: logical exchange v1 (target-side Core)

**逻辑包 v1 格式与合成导入器就绪，真实 iOS 导出器 PR 与实样本对账待另行授权。**
This is a format for an explicit export, not a reader of an iOS sandbox,
SQLite/WAL, Keychain, or arbitrary saved chat JSON. No exporter was built,
no device or real sample was accessed. Frontend/host integration, including
user consent, is outside this backend work package (ADR-009, INV-035).

## Wire contract

The transport is an **uncompressed directory**. Its only entries are a
required regular UTF-8 `manifest.json` and an optional flat `attachments/`
directory. ZIP, implicit decompression, symbolic links, nested directories, unknown
files and unreferenced payloads are not supported. Never unpack a user
archive as a shortcut. Numeric bounds use binary MiB.

| Budget | Inclusive maximum, per package |
|---|---:|
| Manifest / one attachment payload | 8 MiB / 4 MiB |
| Manifest + external files / sum of decoded bytes over **references** | 32 MiB / 32 MiB |
| Conversations / messages / unique attachments | 512 / 4,096 / 256 |
| Ordered attachment references / attempts / search sources | 4,096 / 8,192 / 4,096 |
| Memories / skills / preferences | 2,048 / 512 / 512 |

Directory entry counts and regular-file sizes are checked before reading
payloads. Rooted directory handles, non-following stat, opened-file identity
checks and capped reads constrain source I/O. Manifest arrays are counted
across parents during a token pass **before** decoding the typed slices.
The importer never uses a source filename as the destination path.

Exactly one JSON object, with integer `formatVersion: 1`. Keys in the
following table are exact, case-sensitive allowlists; duplicates, null,
unknown keys (including deeply nested keys), malformed types and trailing
JSON are errors. Omitted collections are empty. Optional prose, flags and
counters default to `""`, `false` and `0`; missing `settings` means no
settings record, not reset. No byte-level text sanitization of user prose.

| Object | Wire fields |
|---|---|
| Root | `formatVersion`, `conversations[]`, `attachments[]`, `memories[]`, `skills[]`, `settings`, `preferences[]` |
| Conversation | `id`, `title`, `serverIdentifier`, `systemPrompt`, `modelID`, `reasoningEffort`, `isPlaceholderTitle`, `webSearchEnabled`, `createdAt`, `updatedAt`, `messages[]` |
| Message | `id`, `role`, `displayText`, `expandedPrompt`, `reasoning`, `modelID`, `state`, `resolution`, `failureKind`, `searchStatus`, `searchQuery`, `searchSources[]`, `replyToMessageID`, `omittedTurns`, `omittedMessages`, `omittedCharacters`, `omittedImages`, `createdAt`, `updatedAt`, `attempts[]`, `attachmentDigests[]` |
| Search source | `title`, `url`, `snippet` (inert user data; no fetch) |
| Attempt | `id`, `protocol`, `modelID`, `requestedEffort`, `appliedEffort`, `omittedEffort`, `state`, `failureKind`, `failureStatus`, `skippedEvent`, `usage`, `createdAt`, `completedAt` |
| Usage | `input`, `output`, `reasoning`, `total`, `cacheRead`, `cacheWrite`: exact UInt64 JSON integer tokens, not parsed through float64/JS Number |
| Attachment | `sha256`, `mimeType`, `sizeBytes`, exactly one of `inlineBase64` or `path` |
| Memory | `id`, `content`, `pinned`, `enabled`, `createdAt`, `updatedAt` |
| Skill | `id`, `command`, `name`, `template`, `enabled`, `createdAt`, `updatedAt` |
| Settings (singleton) | `globalRules`, `memoryEnabled`, `searchProvider` (empty, `tavily`, `brave`, `exa`, `serper`, `serpAPI`) |
| Model preference | `serverIdentifier` (required), `modelID`, `reasoningEffort` |

- Stable entity IDs are `[A-Za-z0-9_-]{1,128}`. IDs are unique across the
  entire input within each record type. No caller-supplied sequence, revision,
  index, computed summary or reference count. Messages and attempts are in
  source order. `createdAt` is positive Unix milliseconds, update/completion
  cannot precede creation. Messages cannot go backwards in creation time or
  precede the conversation; ties use array order. Replies must point to a
  strictly earlier array entry in the same conversation. Omission counts
  cannot be negative.
- States: `completed`, `interrupted`, `stopped`, `failed`. User messages must
  be completed with no attempts. WP-16 rejects `streaming`; WP-11 recovery
  of *local* streaming state is not a source-import conversion. Optional
  `serverIdentifier` is a canonical CPA identifier, not a current connection.
  Revalidate with WP-11 `validServer` / `domain.NewCPAServer`. Omitted/empty
  remains unknown; no inference dispatch, key lookup or automatic rebinding.
- Every referenced attachment resolves to exactly one descriptor. Digest is
  64 lowercase hex SHA-256, MIME is nonempty, byte length is a required
  nonnegative integer. Both representations must supply actual bytes. Old
  inline uses strict padded standard base64 without whitespace; external
  uses `attachments/<leaf>`, where the leaf matches
  `[a-z0-9][a-z0-9._-]{0,95}`. No `..`, trailing dot or DOS device basename.
  External names are unique; share using digest references. No inline
  fallback on missing/bad external data. Physical arrival time of a blob
  is local metadata, not archival identity.
- Structured management/inference/search keys, bridge bearer, push tokens,
  credential records, raw auth responses, runtime bindings, drafts and
  pending continuations have **no slots**. Their presence rejects the whole
  package, even if empty. Prose, prompts and image bytes can still contain
  private information; this is not encryption or secret detection.

## Integration and commit boundary

`storage.PreflightImport(ctx, store, packageDir)` and
`storage.ExecuteImport(ctx, store, packageDir)` both return
`(storage.ImportSummary, error)`. `packageDir` is a **trusted native
selection**, never an arbitrary renderer-supplied path. The native caller
should retain a private immutable selection across the consent dialog.
Preflight is not a content pin or write authorization: executing a mutable
path rereads the package at that path, not the bytes displayed earlier.
Only pass counts, warning codes and safe conflict locations over IPC; no
attachment paths, database, URLs, prompts, credentials or manifests in
telemetry. Future frontend: show privacy warning for every selection,
infrastructure warning for server IDs, and the unknown-history confirmation
warning where appropriate. Require explicit user confirmation; no automatic
execute/retry. No UI or IPC binding is supplied by WP-16.

Both phases read/validate every source byte. A store-wide WP-11 writer
admission covers comparison through the end of the command; a private,
non-owning synchronous view reuses the same pinned connection and the
unchanged WP-11 reads and `InsertRecords`. Other edits/GC cannot interleave.
Preflight never stages a blob. Conflict returns `ErrConflict` **and** the
report; locations are `(Kind, Index, Parent)`, indexes zero-based, with
parent ID for nested records. Malformed inputs fail closed (`ErrInvalid`,
including `ErrImportBudget`/`ErrImportVersion`; mismatched bytes:
`ErrAttachmentCorrupt`). An I/O/cancellation error is not a success receipt.

The merge unit is a **whole ordered transcript**, not an append or replace-
tail. An existing conversation needs identical logical conversation fields,
message count/order, every message/attempt field, ordered digest references,
and matching verified bytes and metadata. Additional or missing messages
are conflicts. Memories/skills compare all persisted fields (skill command
uses WP-11 normalization); settings use singleton identity, preferences use
canonical server identity. A skill command owned by a different ID is a
conflict. Absent and empty ordered lists mean the same thing. `Skipped`
counts matching record identities (conversation, message, attempt, unique
blob, memory, skill, settings, preference), not link rows. Whole-package
replay does not allocate a new revision; mixed batches insert only new
records. All conflicts reject the batch before staging.

The sink assigns fresh revisions and derives summaries/FTS5 transactionally.
After a live SQL failure/cancellation, remove only candidate digest files
absent on entry and proven absent from the catalog after rollback. Never
sweep unrelated crash residue. Abrupt process death still uses WP-11
reopen/GC (INV-025); this is not cross-media ACID or a physical power test.
Source exporter PR must explicitly map both source attachment forms into v1,
preserve IDs/order and exact usage counts, omit draft/secret material, and
ask about infrastructure identifiers. Independently authorized real-sample
verification must compare counts, relations, digests and history before any
claim of iOS interoperability.

## Counterexamples

| Offline test | Observable assertion |
|---|---|
| `TestExchangePreflightAndReplay` | First preview leaves store empty; deterministic summary, reply, separate prompt, UInt64.max usage, external bytes, FTS, revision and unknown origin preserved. Inline/external replays and reopen skip. Canonical server and preference trigger disclosure warning. |
| `TestExchangeRejectsMalformedRecords` | Truncated/malformed JSON, missing/unknown version, case alias, duplicate field, null/unknown/type error/trailing value, all secret/draft categories at root/message/usage, malformed base64, hash/size, ambiguous/missing source, dangling/unused digest, duplicate ID, invalid URLs, nonterminal records, foreign/forward/self/missing reply, backwards time, overflow, omission, library violations. Preview and execute both reject; query and disk remain empty. |
| `TestExchangeExternalPathsAndBudgets` / `TestExchangeAggregateReferenceBudget` | Absolute/drive/traversal/backslash/empty/nested/device paths, symlinks at root/manifest/directory/leaf, missing/extra/truncated/substituted files, physical totals, declaration/manifest/file sizes, conversation/message/blob and directory counts, shared-reference byte amplification. Hard budget errors distinguished from late semantic failure. |
| `TestExchangeConflictsPreserveEntireStore` | Transcript, message, attempt, foreign IDs, blob metadata, memory, skill ID/command, settings and preference conflicts. Mixed new transcript/blob plus changed memory rejected. SQL counts and clock, full records/library/preferences, disk inventory and hashes, old/new FTS queries and FTS integrity compared to baseline. |
| `TestExchangeRollbackAfterFinalize` | Cancel after WP-11 file rename; no new logical rows, file, digest metadata, revision or FTS entry; unrelated pre-existing residue remains. |
| `TestExchangeRechecksSelectionAndLocalRecords` | Corrupt source after preview or save different local settings before execution: no stale authorization to import. |
| `TestExchangeConcurrentReplay` / `TestExchangeMixedReplayAndSharedBlob` | Eight simultaneous external imports: one insert, seven full skips. New transcript and existing replay can share one physical blob; both indexes remain queryable. |

## Executed gates (2026-11-28)

Linux x86_64 `<cloud-sandbox>`, `<sandbox-id>`,
8 vCPU / 16 GiB, Go 1.27.3, fresh `/workspace/wp16`. Source baseline
`5b5c8a084d77fb06da32d3913343c30cc26c0d1d` plus the new WP-16 files.
Transferred only the module files, Core, migration tests/vectors, two gate
scripts and the five frozen contracts + manifest. No frontend, credentials,
private data or iOS checkout. Final verification-input tar SHA-256 on both
ends: `b5a2b82ceecc1861fdd5fa4d6577b8b6b5cba94ad42242a70764ba28dbba0d35`.

Reviewed new-file diffs first; `gofmt -l` listed no files. In the sandbox
ran each command in `/workspace/wp16` with output captured using `tee` and
`set -o pipefail`; Go commands and the dependency gate additionally used
`export GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off`.

| Exact command | Final exit | Observed output / evidence in `/workspace/wp16` |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | `deps-final.log`: entire Core passed windows/amd64, darwin/arm64, linux/amd64. |
| `go test -v ./internal/core/storage/... ./tests/migration/...` | 0 | `tests-final.log`: storage cached (preceding full run 0.004 s); migration 0.344 s. 9 top-level exchange tests; 121 exchange PASS lines including subtests. Existing WP-11 recovery/integrity tests also passed. |
| `go test -race -count=1 ./internal/core/storage/... ./tests/migration/...` | 0 | `race-final.log`: 1.029 s / 5.021 s; no race report. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/core/storage/...` | 0 | `build-final.log` empty; library cross-build only, not a Windows runtime test. |
| `bash scripts/verify-fixtures.sh` | 0 | `fixtures-final.log`: all five sizes and SHA-256 digests match the frozen manifest. |

Local `git diff --exit-code HEAD -- go.mod go.sum internal/core/storage/schema.sql scripts testdata/contracts/v1`
returned 0. No schema change, staging, commit, push, local Go upgrade or
downloadable executable. Final sandbox inspect reported `running`; no stop
was requested or performed.

**Earlier observations, not final passes.** Initial tracer test failed to
compile (exit 1, the two new functions did not exist yet). Both shell gates
initially exited 2 at `set -euo pipefail`: the Windows `git archive` copy
had CRLF, unlike the LF working-tree scripts. Verified raw bytes then
transferred the exact working-tree inputs without changing any script or
fixture. One remote exec returned `unexpected EOF` after upload; read-only
inspect showed running, and remote hashes proved the new tar was present
but had not been extracted. After extraction the script hashes matched the
local LF copies, and all five commands above passed. CLI diagnose also
reported an available sbx update and an existing TLS trust-store override;
neither setting was changed.
