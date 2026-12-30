# WP-17: QuotaMonitor v1 desktop observer

**Result (2026-11-28): all five requested Core gates passed.** Windows
supports v1 discovery, authorized cache reads and reconciliation/control of
existing or uncertain session IDs. It cannot register a v1 Apple activity.
This is not a deployed service, an APNs/device receipt, a v2 implementation,
or a wired-up UI. No external monitoring service was contacted or changed.

## Reproducing the run

- Target worktree based on `5b5c8a084d77fb06da32d3913343c30cc26c0d1d`;
  no commit made. Contract source: `33691651160feefb4df4cd1cd00ac1f507b7f2ee`.
- Docker Cloud `<cloud-sandbox>`, `<sandbox-id>`,
  Linux x86_64, 8 vCPU / 16384 MiB, `go1.27.3 linux/amd64`, native
  `CGO_ENABLED=1` and `/usr/bin/gcc` for race. Created `/workspace/wp17`
  exclusively for this run. Final `sbx --cloud inspect` reported `running`;
  this task issued no stop, resize or extension command.
- Reviewed untracked additions with `git diff --no-index` before testing.
  Streamed an allowlisted archive: module files, current Core Go files
  (including concurrent WP-16 Core source), embedded schema, two gate
  scripts, and the five contract vectors plus manifest. No Git metadata,
  frontend, vault, production data, or external service checkout uploaded.
  `sha256sum --quiet -c final.sha256` verified all 89 final inputs; SHA-256
  of that manifest: `f2d80777842da31daa25ae5b135aea70e44b515feb1d3810672e03d122c26a0f`.
  `gofmt -l internal/core/monitor` produced no paths.
- Commands ran in `/workspace/wp17` using `bash`, `set -o pipefail`, and
  `tee` for logs. Go used `GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off`.
  Tests use injected responses and loopback `httptest` for the redirect;
  there are no live accounts or external monitoring requests.

| Final command | Exit | Observed result / sandbox log |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | `windows/amd64`, `darwin/arm64`, `linux/amd64` all passed for `./internal/core/...`; `final-deps.log`. |
| `go test -v ./internal/core/monitor/...` | 0 | 17 top-level tests passed, including all lifecycle subtests; package `0.041s`; `final-test.log`. |
| `go test -race -count=1 ./internal/core/monitor/...` | 0 | `ok`, `1.214s`; `final-race.log`. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/core/monitor/...` | 0 | Pure Go library build, no executable requested or produced for download; `final-windows.log`. |
| `bash scripts/verify-fixtures.sh` | 0 | All 5 sizes and SHA-256 values matched `MANIFEST.json`; `final-fixtures.log`. |

The control CLI warned about a Docker Hub refresh lock on some concurrent
invocations; the commands themselves exited as recorded. `sbx diagnose`
also reported an available CLI update and an existing TLS trust-store
override. No tool or trust configuration was changed. No binary download,
Windows host launch, frontend suite, device/APNs test, or real deployment
was part of these gates.

## Frozen fixtures

All tests load the checked-in files, not examples copied into Go. The HTTP
client decodes their actual wire fields. Each lifecycle case runs against a
fresh client and compares state after each of its three ordered responses.

| Unmodified fixture | Bytes | Test and assertions |
|---|---:|---|
| `monitoring-capabilities-v1.json` | 579 | `TestGoldenCapabilities`: version, data clock, complete source/account descriptor, upstream ID vs safe ID, all seven capacity fields, denied foreign/duplicate choices, independent projection copy, and actual 507 after optimistic preflight. |
| `monitoring-v1-session.json` | 795 | `TestGoldenSession`: fixed UUID and immutable source/accounts/activity/duration, lease clocks and next refresh, status/delivery, revision vs sequence, snapshot clocks/phase, localized labels, fraction and observation time. No upstream ID, activity ID or push token in `View`. |
| `monitoring-lifecycle-v1.json` | 14324 | `TestGoldenLifecycle`: asserts the exact five case names and three responses per case (15 steps). Each also gets a higher-revision late `active` response and a conflicting immutable identity after terminal. |

| Lifecycle case | First response | Second response | Third response |
|---|---|---|---|
| `expiry` | active, rev/seq 1/1 | expired 2/2, no next refresh | identical expired view |
| `explicit_stop` | active 1/1 | stopped 2/2, stopped content | identical stopped view |
| `configuration_changed` | active 1/1 | stopped 2/2, old content withheld after explicit native config invalidation, even with the same aliases | still withheld |
| `grant_revoked` | active 1/1 | wire `stopped` plus exact redacted placeholder -> `revoked` 2/2, no old reading, label or observation | identical redacted view |
| `expiry_before_first_snapshot` | active rev 1, no snapshot | expired rev 2, no snapshot, no invented sequence | still no snapshot |

## Invariants and negative evidence

| Invariant | Tests / client boundary |
|---|---|
| INV-002 / INV-004 | `TestSecureBridge`, `TestHealthAndWireFailuresDoNotAuthorize`, `TestBoundedAndCancelled`, `TestGrantAndBindingChanges`: bridge namespace only; public health never grants authorization; non-loopback plaintext, credentials in URLs, path pollution and redirects rejected; foreign redirect target gets zero requests. No cookie replay, unbounded reads, raw error bodies, echoed bearer or fallback to another key. Replacing the credential under a live binding fails closed. |
| INV-027 | `TestRestartReplayForgetAndTombstone`, `TestControlledOperations`, `TestGoldenLifecycle`: restore an uncertain intent and GET the original UUID; same canonical intent does not renew; changed intent or stale restore conflicts. Failed stop retains a separately restorable index and stop request. Unknown/repeated DELETE 204 remains a tombstone across restart; late registration/active does not reopen it. |
| INV-028 | `TestGoldenCapabilities`, `TestControlledOperations`, `TestPayloadAndCapacityBounds`: capacity flags are hints, not reservations; synthetic DELETE 507 is distinct from 404/409. Exhaustion does not disable reads/stops. Refresh 202 yields pending only, 429 carries a retry deadline and preserves the checkpoint. No create POST was used to simulate a 507. |
| INV-029 | `TestIndependentAxesFailClosed`, `TestTerminalWithNoRepresentableNewContent`, `TestGrantAndBindingChanges`, `TestSourceCacheAndAuthorization`, `TestConcurrentReconciliation`: precise integers past 2^53 and through UInt64.max, independent control/content updates, reject malformed/overflowing versions, block equal-sequence conflicts, no terminal resurrection, no stale data after grant/config changes. Scope/date/sequence ordering, 403 vs 404 and no stale fallback. `TestPayloadAndCapacityBounds` checks 0/1/5/6 entries and 3584 vs 3585 bytes. |
| INV-030 (observer) | `TestDeliveryIsNotDeviceEvidence`, `TestPrivateProviderFailuresAreNotTokenCommands`: retain only reported delivery state; `sent`/`ended` do not prove device receipt or display. A private diagnostic (410, BadDeviceToken, ExpiredProviderToken) cannot trigger registration, rotation, a local token decision, or disclosure. Durable invalid-token handling, provider JWT retry and real APNs results belong to the service and are **not verified here**. |
| INV-031 | `TestNoDesktopRegistrationAndStrictIntent`: valid-looking synthetic Apple input and empty intent both return `ErrAppleActivityRequired` with zero wire calls. Reject invalid UUID, duplicate/count/duration/activity/hex token violations. No token PUT, fake registration, v2 create or fallback. Binding-free v2 subscription is deferred, not tested as a v1 feature. |
| INV-034 / INV-035 | Three-target strict dependency gate and Windows no-CGO build above; no renderer/host dependency, real-service, UI, signing, push or device claim. |

## Go boundary for MonitorService

These are **native Core interfaces**, not generated bindings. Wire/API clocks
are Unix seconds. Keep `Checkpoint`, native account IDs, candidate provenance,
the vault and intent validation out of JS. Use safe aliases/labels for display;
project `Revision` (controlRevision) and `Sequence` as decimal strings across
IPC. `Sequence == 0` means no content observation. A nonzero high-water mark
does not imply there is still an authorized snapshot to show.

| Entry points (`internal/core/monitor`) | Calling contract |
|---|---|
| `BindingKey(base, bindingID)`, `NewClient(base, bindingID, ports.SecretStore)` | Native code assigns one opaque binding per endpoint/principal/credential generation. Store the key only under `ports.Monitoring` and the returned binding key. Allocate a new binding when identity changes. Never expose raw address entry, headers, secrets or the client as a generic IPC proxy. |
| `Health(ctx)`, `Capabilities(ctx)`, `Capabilities.Preflight(source, accounts)` | Health is public liveness only. Only successful authenticated discovery installs scope; a failure clears it. `Preflight` accepts upstream selection IDs from this inventory, not arbitrary safe IDs. It checks the server estimate, **not** desktop platform support. Never enable a Windows create button from it. |
| `SourceQuota(ctx, source)`, `(*Client).SelectQuota(source, configHash, ...Candidate)` | GET reads only the authorized service cache. `403` -> forbidden; `404` -> `ErrNoCache` with HTTP status. Filter by granted safe IDs; do not fall back to old HTTP data. Optional native merging uses this client's own grants and `Scope{Principal: bindingKey, Source, ConfigHash}`: choose greatest `GeneratedAt`, then greatest `Sequence`, then re-filter and validate. No eligible latest record -> no fallback. |
| `InvalidateSource(source)` | On trusted config change, withhold all previous lease content for that source and require discovery again. The v1 wire does **not** expose the real server config hash/principal. Never synthesize provenance from a URL, alias, receipt time, or caller-provided JS data. With no trusted config hash, use `SourceQuota` alone. |
| `ValidateRegistration(id, source, accounts, duration, activity, pushToken)`, `TrackIntent(intent)`, `RegisterIntent(ctx, intent)` | Validation and idempotency are native/offline. The canonical hash covers ordered account IDs and lowercase token hex; no token in the checkpoint. `TrackIntent` records a known prior intent; it never reserves capacity or submits it. Desktop `RegisterIntent` unconditionally returns `ErrAppleActivityRequired` (`unsupported_on_platform`). |
| `Index() []Checkpoint`, `Restore(Checkpoint)`, `Reconcile(ctx, id)` | Store checkpoints in trusted native storage independent of the CPA connection, with the native binding locator. Restore once into the same binding; the first operation on an uncertain creation is GET of its original ID, **never** mint/repost. A foreign/unknown GET 404 is not a stop receipt. Restore does not renew or fetch. This package supplies checkpoint values; it does not modify the storage schema. |
| `PrepareStop(id)`, `Stop(ctx, id)` | Persist the stop intent **before** DELETE and the new checkpoint after the result. `200` must carry a valid terminal session; `204` is a cancellation/tombstone receipt, not a fabricated session. `404`, `409`, `507` and transport uncertainty do not confirm stop. Retain the independent reconciliation entry. Forgetting CPA must not delete it, automatically issue DELETE, or change the remote status. Keep v1 tombstones; no TTL. |
| `Refresh(ctx, id) (RefreshReceipt, error)` | `Pending=true` only for 202. For 429 use `RetryAt`; no lease renewal, snapshot sequence bump or delivery transition. Bindings expose finite error kinds/status/deadline only (`errors.As` for `*HTTPError`, `errors.Is` for sentinel errors). Do not display a remote error string. |

No changes to `internal/bridge`, frontend, persistent schemas, module files,
fixture bytes or service repositories. Host persistence, UI wiring, APNs
provider handling, v2 approval and live acceptance remain separate work.
