# WP-11: local chat authority

2026-11-28. **Pass: Linux Core, race, three-target dependency gate,
Windows/amd64 CGO-free build and Windows NTFS process-crash tests.** Source
baseline `33691651160feefb4df4cd1cd00ac1f507b7f2ee`; target working tree based
on `f139e6bc85e9623793c2c26d95d6c8c7af3f0dba`. No package/lock changes,
staging, commits, host integration or changes to the parallel frontend.

## Decision and schema v1

**Unsent drafts, edit buffers, unsubmitted images and tentative continuation
text are memory-only.** There is no draft table, attachment staging API for
drafts, draft export, or recovery of unsent input. `Create`/`Append` mean a
deliberately saved conversation/turn; do not call them for composer edits.
This preserves source-extract 02 sections 3.1-3.3 without accidentally placing
unsent material in the WAL or a future exchange package. Forgetting a CPA
connection is *not* deleting conversations, settings, memories or skills.

The schema is `internal/core/storage/schema.sql`, not the M0 spike schema.
`OpenSpike` and its original database stay separate. Driver registration
belongs at composition (blank import `modernc.org/sqlite`, locked v1.63.0);
production Core uses `database/sql` and does not import the driver's native
dependencies. The private directory contains `chat.db`, SQLite-managed journal
files, and `attachments/`. No network drive or renderer-selected path should
be used. `paths.DataDir()` resolves, but does not create, the application path:
`LOCALAPPDATA`, `~/Library/Application Support` or `XDG_DATA_HOME` (fallback
`~/.local/share`), then `CPAQuotaMyGo/Chat`. The installed profile is the trust
boundary; SQLite/WAL and attachment content are **not encrypted**.

| Record | Stored / derived |
|---|---|
| `conversations`, `revision_clock` | Identity, title/placeholder, optional canonical server, model, effort, web search switch, system rules, UTC Unix millisecond timestamps and a database-wide monotonic CAS token. Summary is the first 160 SQLite characters of the highest-sequence display text, plus message count, last creation time and last state. Recreating a deleted ID gets a different revision. |
| `messages` | Stable ID, per-conversation sequence, role, display text separate from expanded prompt, reasoning, model, state, resolution and failure kind, search status/query/typed source JSON, same-conversation reply FK, four omission counters and timestamps. No pending continuation payload. |
| `attempts` | Stable ID, parent/ordered attempt index, model/protocol, requested/applied/omitted effort, state, sanitized failure kind/status, skipped event, creation/completion. Input/output/reasoning/total/cache read/cache write are separate decimal TEXT columns, scanned as `uint64`; `2^64-1` survives a real restart. They are snapshots, not additive deltas. |
| `attachments`, `message_attachments` | Canonical lowercase SHA-256, MIME type, byte count, creation time; ordered message/position references and an index by digest. The association rows are the reference count's source of truth, not a separately updated integer. No inline bytes. |
| `memories`, `skills` | ID, text or template/name, enabled, pinned for memories, timestamps. Skill commands use the WP-14 normalization (trim, remove leading slashes and whitespace, Unicode lowercase, reject empty/path/control) and a UNIQUE constraint. |
| `settings`, `server_model_preferences` | Typed singleton (global rules, memory switch, allowlisted search provider); separate canonical-server model and reasoning-effort preferences. No generic key/value, credential slot, raw request/response or vault serialization. User-written prose may itself contain private text; no claim of content redaction. |
| `title_fts`, `body_fts` | External-content FTS5 over title and displayed message body only. Insert/update/delete triggers share the owning transaction; title and body matches return distinct sorted conversation IDs (at most 100). Literal `unicode61` phrase semantics, not raw query syntax or arbitrary substring search. |

`Open` checks the version **before** selecting WAL or creating attachments. An
existing file is probed read-only first so rejecting even a newer hot WAL
doesn't checkpoint it into the main file. Only an empty v0 database initializes
v1, in one DDL transaction; foreign v0 and unsupported versions fail closed.
Existing attachment residue with no catalog does not authorize an empty
replacement DB or GC. No automatic downgrade, data reset or physical page
import. Rollback to an earlier application requires a compatible consistent
backup, not editing `user_version`.

### Commit and recovery

- One pinned SQLite connection, exclusive locking mode before WAL access,
  `foreign_keys=ON`, `synchronous=FULL`. FULL favors committed WAL durability
  over checkpoint throughput. One cancellable admission queue serializes SQL,
  file finalization, verified reads and GC; a second owner cannot run recovery
  against a live writer. This deliberately trades read concurrency for simple
  snapshot and reference lifetime guarantees.
- A new blob is streamed through SHA-256 into a same-directory private
  `.pending-*` file, synced and closed, optional expected digest checked,
  renamed to its digest, then referenced in SQL. On Unix the directory entry
  is synced as well. Duplicate content is verified, not blindly overwritten.
  Metadata and all message references commit or roll back together. A failed
  commit may leave an unreferenced file: `GC` or next `Open` can reclaim it.
- Delete or replace-tail commits reference removal and zero-reference metadata
  pruning *before* physical unlink. `CleanupError` means the logical mutation
  **committed**: do not replay it; retry GC. Under the same writer ownership,
  GC only unlinks unreferenced canonical regular files and recognized staging
  files. A referenced wrong-size/wrong-hash file yields `ErrAttachmentCorrupt`;
  a missing referenced file yields `ErrAttachmentMissing`; neither returns
  partial bytes. `Read`/`List` and search do not read image bytes.
- `Open` atomically finalizes remaining streaming messages and their unfinished
  attempts to `interrupted` / `generationInterrupted`, preserves finished
  attempt history, refreshes projections and invalidates old CAS tokens. Only
  then does it collect disk residue. SQL cannot be atomic with unlink; a crash
  in this second phase leaves idempotent work for the next start. Nothing is
  dispatched to a model. A clean second reopen does not advance revisions.

## Frozen Go interface

Methods below take `context.Context` first unless noted. Use the typed logical
records in `internal/core/storage`, not raw SQL or the physical SQLite layout.

| Consumer operation | Contract |
|---|---|
| Bootstrap / teardown | Composition registers the driver, resolves the trusted `paths.DataDir()`, calls `storage.Open(ctx, root, storage.Options{}) (*storage.ChatStore, error)`, and calls `Close() error` at shutdown. Do not share a root between simultaneously active store owners. `Options.Fault` is for crash tests only. |
| First send / next send | `Create(ctx, Conversation, ...Entry)` and `Append(ctx, id, expectedVersion, ...Entry)` return `(newVersion int64, err error)`. Supply the user turn and streaming reply in the same call. Insertion does not upsert. `Entry{Message, Files}` is ordered; the store assigns seq/index starting at zero. Supply caller-owned stable message/attempt IDs, and attempt timestamps (milliseconds; zero completion for streaming). Preserve credential confirmation and server binding in WP-13, before dispatch. |
| Checkpoint / terminal | `Checkpoint(ctx, id, expectedVersion, messageID, Progress)` and `Finish(...)` return the next version. `Progress` is cumulative text/reasoning, state, resolution, safe failure kind, **complete ordered attempt history**. Completed prior attempts must remain identical. Only a currently streaming message can be checkpointed/finished. WP-13 owns the 2 s timer, operation identity, deduplication of continuations and serial handoff of each returned revision. Do not persist speculative continuation text. |
| Titles / confirmed edit / delete | `Rename` / `AutoTitle(ctx,id,expectedVersion,title)` return the next version; auto-title also requires the placeholder flag. `ReplaceTail(ctx,id,expectedVersion,fromSeq,...Entry)` removes the suffix starting at `fromSeq` and optionally inserts the confirmed replacement atomically. `Delete(ctx,id,expectedVersion) error` removes only this conversation. `ErrConflict` or `ErrNotFound` means discard the stale operation, **not** fetch a new version and replay it. |
| Query / repair | `List(ctx) ([]Conversation,error)` returns summaries by recency. `Read(ctx,id) (Conversation,[]Message,error)` returns one snapshot, including ordered attempts and attachment metadata. `ReadAttachment(ctx,sha256) ([]byte,error)` verifies actual bytes. `SearchConversations(ctx,text) ([]string,error)`, `CheckSearch(ctx,rebuild bool) error` (external-content `integrity-check`, rank 1), `GC(ctx) error`. These are Core operations, not arbitrary-file IPC. |
| Library | `ReadLibrary(ctx) (Library,error)`; `SaveLibrary(ctx,Library) error` atomically replaces an explicit local library and settings. Nil settings on read means never configured, **not** a saved empty skill set. `Preferences(ctx) ([]ModelPreference,error)` and `SavePreference(ctx,ModelPreference) error` isolate each server. WP-14 supplies validated search sources and normalized skill semantics; no secret-store objects are accepted. |
| WP-16 transactional sink | `InsertRecords(ctx, Records{Transcripts,Library,Preferences}) error` is insert-only for **preflighted** logical data. Sort each transcript in source order (reply targets must exist), include an expected digest on every imported `Blob`, and supply only finalized messages. With `Data != nil`, bytes are verified against the digest; with `Data == nil` a matching existing blob must verify. ID/normalized-command collisions reject the transaction, including earlier records. Fresh revisions, summaries and indexes are derived locally; an archival revision is not an authority token. |

WP-16 still owns package version/size/count validation, rejecting secret or
unknown manifest fields, inline/external source decoding, user consent, and
same-ID identical replay comparison *before* this insert-only sink. Reading
an existing blob by digest does not accept an archive path. No source exporter,
real iOS sample, or end-to-end migration compatibility is claimed.

## Gates and evidence

Linux `<cloud-sandbox>`, `<sandbox-id>`, 8 vCPU /
16 GiB, x86_64, Go 1.27.3. `sbx v0.50.1 diagnose` reported the Cloud API
unreachable, an available update and an existing trust-store override; `ls`,
`inspect`, command execution and transfers worked. First baseline upload
returned `unexpected EOF`; retry and SHA-256 verification succeeded. First
red test build failed on the not-yet-implemented `Open`/types. Neither was
counted as a passing gate. No TLS, TTL or local Go toolchain settings changed.

Used a new `/workspace/wp11`; transferred only module files, Core Go source,
the existing dependency checker and the storage/path/migration sources. No
frontend, vault, personal application data or production database. Reviewed
tracked and new-file diffs, including `schema.sql`, before the final gates.
Final `inspect` reported `running`; the sandbox was not stopped.

Commands ran in `/workspace/wp11` with
`export GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off` and `set -eo pipefail`;
logs `deps.log`, `tests.log`, `race.log`, `build.log`, `cross.log` are there.

| Command | Exit | Observed |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | windows/amd64, darwin/arm64, linux/amd64 passed for the entire Core graph. |
| `go test -v ./internal/core/storage/... ./internal/platform/paths/... ./tests/migration/...` | 0 | All three packages passed (0.002 s, 0.002 s, 0.156 s). |
| `go test -race -count=1 ./internal/core/storage/... ./internal/platform/paths/... ./tests/migration/...` | 0 | All three passed (1.010 s, 1.010 s, 2.635 s), no race report. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/core/storage/... ./internal/platform/paths/...` | 0 | Production package cross-build; no diagnostic output. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -c -o /workspace/wp11/wp11-migration.test.exe ./tests/migration` | 0 | Test executable includes locked modernc driver; 13,064,192 bytes. |
| Windows PowerShell: `& $exe '-test.v' '-test.timeout=90s'` | 0 | All 10 top-level migration tests, including all four abrupt exits and three corruption variants, passed on Windows x64 build 26100.9711, temp volume `C:` NTFS. |

Download/check/run was performed with `sbx --cloud cp
"${id}:/workspace/wp11/wp11-migration.test.exe" $exe` to a unique `%TEMP%`
path, then `Get-FileHash $exe` checked against the cloud `sha256sum`:
`573eea3a78d2b08a1c80679462340c4331bbc565bdcb4188178c1a21dcce0306`.
After execution `Remove-Item -LiteralPath $exe` ran in `finally` and
`Test-Path -LiteralPath $exe` returned **False**. Test databases/files were
under `t.TempDir()` or the child process's inherited test-only temp root.

| Invariant | Counterexample and assertion |
|---|---|
| INV-022 | `TestVersionsRefuseLateWrites`: stale checkpoint, terminal and title lose after rename; even the *current* revision cannot auto-title a manual title. Repeated late operations after deletion get not-found; explicit same-ID recreation rejects the old token. `TestSingleWriterAndActiveBlob`: 32 concurrent appends with the same version produce exactly one winner; GC/second opener cannot steal a staged file. |
| INV-025 | `TestDeathAtMediaBoundaries`: child exits **23 without Close** after temp sync, rename before DB commit, delete commit before GC, or first GC unlink. Parent verifies live WAL and intermediate disk state, reopens twice, checks shared bytes and references, orphan deletion, committed partial text, prior/last attempt, summary and FTS. `TestRecoveryRollbackAndFTSRepair`: abort the final projection update; independent SQL sees *all* old states and revision. Deliberately empty both FTS indexes: check fails, rebuild/check and both searches succeed. |
| INV-025 / 026 | `TestBadBlobIsIsolated`: missing/truncated/same-size substitution return typed errors, no bytes, preserve damaged reference and unaffected conversation. `TestMissingCatalogDoesNotCollectBlobs`: no authority means no cleanup. `TestTailReplacementAndRecordFidelity`: invalid reply rolls back removed text/refs; replacing one of two shared references preserves bytes; last-reference removal reclaims only its own blob. |
| INV-026 (WP-11 portion) | `TestInsertRecordsRollbackAndLibrary`: late preference collision rolls back earlier transcript and FTS; only orphan bytes remain for GC. Traversal, noncanonical and wrong hashes rejected. Normalized duplicate skills or unknown provider roll back old library; server preferences remain isolated. `TestFutureVersionUntouched` / `TestFutureWALNotCheckpointed` (child exit **24**): rejecting higher versions leaves original DB and, for hot WAL, WAL bytes unchanged. Schema assertion checks v1 and no draft table. |
| INV-034 / 035 | Three-target strict dependency gate above. NTFS evidence is an actual Windows process run, not cross-build evidence. Abrupt process exit is not a physical power cut, controller/fsync guarantee, installed-app ACL audit or performance benchmark. No macOS/Android device, live inference, or iOS exchange package was tested. |
