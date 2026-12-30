# WP-17 Bridge / WP-19 desktop backend

**2026-11-28: all requested backend gates passed.** The generated client is
back in the Windows worktree. All 6 prior services and all 45 prior DTO
declarations are byte-identical. Windows v1 registration is unavailable;
no live monitoring service, Apple activity, system registration or signing
was used. This is not a Windows visual/notification-delivery acceptance test.

## Reproduction and results

- Worktree base: `5ca35c6a1a57356c98b2d7807903ea72d581cd52`; no staging,
  commit or push. Local controller: Windows, `sbx v0.50.1`.
- Docker Cloud `<cloud-sandbox>`, ID `<sandbox-id>`,
  Linux/amd64, 8 vCPU, 16384 MiB. Created a fresh `/workspace/wp19`.
  The upload allowlist contained Go sources, module files, embedded schema,
  repository test fixtures, the two gate scripts, MyGo config and original
  TS binding. No working vault, `.git`, app database or build outputs.
- Inspected the diff before the gates. `sha256sum -c -` in `/workspace/wp19`
  matched all 18 changed/new Go inputs to their Windows worktree bytes.
  `go1.27.3`, native `CGO_ENABLED=1` for race, `mygo 0.10.0`, Node `v22.22.1`.
  Used `set -euo pipefail` and the following environment:

```sh
cd /workspace/wp19
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PATH=/workspace/wp00.gkH8o4/tools/node_modules/node-linux-x64/bin:/workspace/wp00.gkH8o4/bin:$PATH
export XDG_DATA_HOME=/workspace/wp19/isolated-data XDG_CONFIG_HOME=/workspace/wp19/isolated-config
```

| Final command | Exit | Evidence (logs in `/workspace/wp19`) |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict` | 0 | Core dependency graph passed for Windows/amd64, Darwin/arm64 and Linux/amd64; `final-deps.log`. |
| `go test -v ./internal/core/app/... ./internal/bridge/... ./tests/bridge/... ./internal/platform/desktop/... ./internal/platform/input/...` | 0 | Bridge access, credential isolation, stop failures/restart, projections, navigation, notification denial and tray-window behavior passed; `final-unit.log`. Input has no in-package tests; the new registry is exercised through the workspace. Existing opt-in `TestPacedWorkload` skipped. |
| `go test -race -count=1 ./internal/core/... ./internal/bridge/... ./tests/bridge/... ./tests/migration/...` | 0 | All tested packages passed; `ports` has no tests; `final-race.log`. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./cmd/app/... ./internal/...` | 0 | Cross-compiled including Windows tray, notification, dialog and vault paths; `final-windows.log` empty. No distributable or signed installer requested. |
| `go test -count=1 -v ./cmd/app` | 0 | Private temp file round-trip of UInt64.max, unrelated preferences unchanged, corrupt file rejected without overwrite, valid and invalid cold-link launches do not trigger monitor recovery; `final-store.log`. |
| `mygo generate` twice, each with no output file; `cmp launch-first.ts frontend/src/bindings/system.ts` | 0 / 0 / 0 | Both wrote the client; 18,741 bytes. `final-generate1.log`, `final-generate2.log`, `final-hashes.log`. |
| Python comparison of generated declarations against `baseline.ts` | 0 | All 51 legacy declaration blocks byte-identical; 68 declarations now. Exactly `MonitorService` and `DesktopService` added to the service set; `final-legacy.log`. |
| `bash scripts/verify-fixtures.sh` | 0 | All 5 original contract sizes and hashes matched the manifest; `final-fixtures.log`. |

The final generate sequence moved this task's preliminary output aside
(`mv frontend/src/bindings/system.ts pre-launch-guard.ts`), checked
`test ! -e frontend/src/bindings/system.ts`, ran `mygo generate`, moved its
output to `launch-first.ts`, repeated the empty-target check and generation,
then ran `cmp`. The declaration check matched `export interface` and
`export const` blocks by kind/name and compared their original bytes,
including parameter names, serialization callbacks, nullability and fields.

Before download the local binding still had the verified baseline hash
`448de71524320188ce466d7a0e4d95f401e238fca3f584ea5fa97fe7a67007c0`.
`sbx --cloud cp <sandbox-id>:/workspace/wp19/frontend/src/bindings/system.ts`
to the existing local binding exited 0. Both cloud outputs (`sha256sum`)
and the downloaded file (`Get-FileHash`) have SHA-256
**`d4d4016b13698b0c4dae8ab1b158585fb035c10a18b322185eeb5dc93110e9b8`**.
Local binding diff: 144 insertions, zero deletions.

## Invariants and failure cases

| Contract | Evidence / limits |
|---|---|
| INV-002 | `TestMonitorDurableStop`, `TestMonitorRejectedCredentialNeverCommits`, `TestMonitorObserverProjection`: canonical native destination, wrong-address consumption and replay denied before any HTTP, management/monitor handles rejected in both directions, unavailable vault not reported saved. New credentials use a random binding generation and `ports.Monitoring` only. Bearer, native account/activity IDs and internal hashes absent from IPC. |
| INV-027 | `TestMonitorDurableStop`, `TestMonitorNeverPublishesUncommittedStopReceipt`, `TestMonitorObserverProjection`: `PrepareStop` durable before DELETE; failed first save sends zero requests; 507, failed receipt persistence and restart retain reconciliation. GET 404 is not confirmation. CPA forget neither removes the index nor calls the monitor. Confirmed 204 survives restart and late active GET. Core replay tests also ran under race. |
| INV-028 | `TestMonitorObserverProjection`: public health does not authorize a quota read, discovery includes the capacity estimate, 202 returns pending, 429 returns retry time, neither changes the lease. `TestMonitorDurableStop` covers an actual 507. |
| INV-029 | `TestMonitorObserverProjection` uses the capabilities/session/lifecycle fixtures; revision `9007199254740993` and sequence `18446744073709551615` reach IPC as distinct strings. 403 and a redacted lease response invalidate prior projections, even when the content axis cannot advance. Core golden lifecycle and independent-axis tests passed under race. |
| INV-030 | Only reported `deliveryState` is projected; `sent` is not proof of device receipt. Existing `TestDeliveryIsNotDeviceEvidence` and `TestPrivateProviderFailuresAreNotTokenCommands` ran under race. Desktop `submitted` means the local host accepted the request, not that a human saw it. No APNs provider or device verification. |
| INV-031 | `platformSupportsV1Registration` is always false. `TestEveryDesktopAndMonitorMethodRequiresMainCaller` checks all bound methods fail closed without the main page and no create/register method is exposed. Core `TestNoDesktopRegistrationAndStrictIntent` also ran. No v2, fabricated registration, push token rotation or create fallback. |
| INV-032 | `TestDesktopOnlyNavigatesAndPublishesCounts`: default off, explicit enable only publishes count/fixed masked label, disable publishes a newer sequence with a null slot, subsequent updates stay private. No disk sharing slot. Duplicate/unknown query, wrong scheme/host/path, bad opaque IDs and arbitrary notification text rejected. `TestColdLinkDoesNotStartMonitorRecovery` and `TestLoadingPendingMonitorJournalDoesNotChangeCredential` cover cold launch as well: navigation does not initiate GET or clean up a pending credential. Fixed notification copy + UUID only; denied/unsupported produce normal results. |
| INV-024/034/035 | Access checks reuse `mainAccess.caller`; no preview, script, shell or arbitrary URL execution was added. Strict dependency gate and Windows cross-build passed. No new proof of HTML isolation, real Explorer restart, visual receipt, OS denial or production compatibility is claimed. |

## Frozen frontend handoff

All signatures below return `Promise<T>`. Both `watch` methods send
replaceable full snapshots. On reconnect read current state; never
re-execute a command to reconstruct it.

```ts
// MonitorService                   result T
getSnapshot():                      MonitorWorkspaceSnapshot
promptBridgeToken(serverAddress: string): SecretInputResult
configure(req: MonitorConfigureRequest): MonitorWorkspaceSnapshot
clearLocalConfig():                 void
checkHealth():                      MonitorHealthDTO
refreshCapabilities():              MonitorWorkspaceSnapshot
readSourceQuota(sourceId: string):  MonitorSourceQuotaDTO
trackSession(sessionId: string):    MonitorWorkspaceSnapshot
reconcileSession(sessionId: string): MonitorWorkspaceSnapshot
stopSession(sessionId: string):     MonitorWorkspaceSnapshot
refreshSession(sessionId: string):  MonitorRefreshDTO
watch(ch: Channel<MonitorWorkspaceSnapshot>): void

// DesktopService
getState():                         DesktopStateDTO
setSharingEnabled(enabled: boolean): DesktopStateDTO
handleDeepLink(rawURL: string):     DeepLinkResultDTO
sendTestNotification(category: string, correlationUuid: string): NotificationResultDTO
watch(ch: Channel<DesktopStateDTO>): void
```

- `configure` takes `{ serverAddress, secretHandleId }`. It validates and
  saves locally, not a remote authorization claim. An existing binding
  must be cleared before replacement. Compare `epoch`, `seq`, `revision`,
  `sequence` as decimal integers, not JS `Number`. Timestamps on the monitor
  wire are Unix seconds; `retryAt` is a UTC timestamp string. `lastError`
  contains only finite code/scope, HTTP status and retry time.
- `capabilities` and lease `snapshot` may be null. A nonzero sequence does
  not imply displayable content. Only native safe readings and descriptors
  are projected. Generated `Capacity` and `Reading` retain their declared
  snake-case field names. Never enable Create from `capacity.can_create_session`.
- Label Clear as **local configuration removal, not remote stop**. It
  makes no DELETE. An unknown/active/stop-pending entry returns
  `reconcile_or_stop_before_clearing_local_config` and preserves credentials
  and the index. If the service remains unreachable this deliberately blocks
  replacement; no force-forget shortcut. Ordinary no-argument restart GETs
  unresolved IDs in their original binding; no automatic DELETE, refresh,
  registration or renewal. A link launch loads the native index without
  recovery I/O to the monitor or vault; reconciliation can be requested later.
- `refreshSession`: `{pending:true,retryAt:""}` for 202. A 429 resolves with
  `{pending:false,retryAt:<deadline>}` and sets `lastError.status=429`;
  no fabricated acquisition, delivery or retry. Other operation failures
  reject with a sanitized error.
- `pendingNavigation` holds a validated `workspace` plus possibly an
  `accountId` (32 lowercase hex, `quotas`/`accounts`) or a lowercase UUID
  `sessionId` (`monitor`). Other approved workspaces: `usage`, `chat`,
  `connection`. Apply the intent only as navigation. No OS protocol handler
  registration, registry writes, automatic startup or installer change.
- Merge desktop command results and watch frames using decimal `seq`;
  discard older frames after disable. Shared data is **process memory only**,
  `sharedProjection` is null while off, and the switch starts off each run.
  Notifications accept only `monitor` or `quota` plus a lowercase UUID.
  Results: `submitted`, `notificationDenied`, `unavailable`; permission is
  `unknown`, `denied` or `unavailable`, never inferred as granted. A click
  routes to a fixed workspace, not to an arbitrary URL or session command.

## Files and evidence limits

- Core additions: `internal/core/app/{monitor.go,monitor_projection.go,desktop.go}`.
- IPC additions: `internal/bridge/{monitor.go,desktop.go}`.
- Native: `internal/platform/input/{registry.go,dialog_windows.go,dialog_other.go}`;
  `internal/platform/desktop/{manager.go,manager_windows.go,manager_other.go,manager_test.go}`.
- Composition/persistence: `cmd/app/{main.go,monitor_store.go,monitor_store_test.go}`.
  Independent native file `CPAQuotaMyGo/monitor-v1.json`; the bearer stays
  in the existing protected vault, not the checkpoint file.
- Bridge tests: `tests/bridge/{monitor_test.go,desktop_test.go,desktop_access_test.go}`.
  Generated artifact: `frontend/src/bindings/system.ts`; this report.
- Red tests initially failed on the missing APIs; a later revoked-response
  regression failed because prior discovery was still visible. After clearing
  sibling projections on withholding, the same case and all final gates passed.
  One intermediate upload failed with `125 / unexpected EOF`; checked `running`
  and the missing remote files before resending. The final hash check passed.
- M0-4 previously verified the native shell mechanism. This integration
  uses a stable, non-temporary MyGo tray (`TaskbarCreated` restoration), checks
  the actual icon bounds before enabling close-to-tray, and retains normal
  close when unavailable. The current run tested the window lifecycle via a
  fake and compiled the native adapter, **not** a new Windows desktop run.
  No GUI/IME/Explorer, real permission prompt/click, frontend suite, service
  deployment, signing or push test. Final sandbox inspection: `running`,
  `on_timeout=stop`; no stop, resize or explicit extension issued.
