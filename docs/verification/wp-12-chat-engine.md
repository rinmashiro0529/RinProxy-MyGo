# WP-12: Inference engine and SSE completion

2026-11-28. All four required **G (synthetic Core)** gates passed. Source contract:
`33691651160feefb4df4cd1cd00ac1f507b7f2ee`; target working tree based on
`f139e6bc85e9623793c2c26d95d6c8c7af3f0dba`. No commit, dependency change,
real provider call, desktop run, or WP-13/14 integration is claimed.

## Evidence

Used the running `<cloud-sandbox>`, ID `<sandbox-id>`,
8 vCPU / 16 GiB, Linux x86_64, Go 1.27.3, GCC 15, CLI v0.50.1.
`--cloud diagnose` reached the service (CLI update and existing TLS trust-store
override warnings; neither was changed). Final `inspect`: `running`. No stop,
resume, extension, or change to the local Go installation.

In a new `/workspace/wp12`, copied the existing WP-09 Core, module files and
dependency guard from the same sandbox, without changing WP-09. Compared all
48 baseline files with the local inputs: 14 byte-identical, 34 differed only
in LF/CRLF encoding. During that comparison the CLI once returned `unexpected
EOF`; `inspect` confirmed `running` before retrying the read. Uploaded only the
seven chat Go files and three synthetic fixtures. All ten SHA-256 values
matched the local files; `sha256sum -c final-input.sha256` also passed.

The final commands ran from `/workspace/wp12` with
`export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local` and `set -o pipefail`:

| Command | Exit | Observation |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict \|& tee final-deps.log` | 0 | The complete Core dependency graph passed on `windows/amd64`, `darwin/arm64`, and `linux/amd64`. |
| `go test -v ./internal/core/chat/... \|& tee final-tests.log` | 0 | 20 top-level tests; 56 PASS records including named subtests; package time 0.034 s. |
| `go test -race -count=1 ./internal/core/chat/... \|& tee final-race.log` | 0 | Package passed in 1.180 s; no race report. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/core/chat/... \|& tee final-windows.log` | 0 | No diagnostic output. This builds a Go package, not a runnable Windows host. |

Local checks: formatted only `internal/core/chat/*.go`; `gofmt -l` returned no
paths. Inspected the new-file diffs without staging. The initial four gates
also passed; the final run includes extra negative cases for misleading error
fields, a false error-body length, cache-only usage, and pruned history.

## Invariants

| INV | Test evidence |
|---|---|
| 019 | `TestCrossServerConfirmation`, `TestConfirmationAfterHistoryPruning`: nonempty history of unknown or different origin requires destination confirmation. Wrong conversation/source/destination/revision, extra images and an old binding send **zero** requests. A full-history confirmation permits a subsequently pruned subset. `TestLateCatalogNeverPublished`: a superseding catalog request or key rotation rejects even a late successful response. |
| 019 / 034 | `TestProtocolAndWire`, `TestCatalogIsolation`: inference key only; exact fixed routes with HTTPS and preserved prefix, no `/v1/v1`; no cookie replay, redirect follow, management coordinator or Responses sender. Assert actual headers and payloads, including instruction placement and image segments in history and the new prompt. `TestFailuresDoNotEchoWire`: no reflected key, location, raw body, or underlying transport error in failure projections. |
| 020 | `TestStreamFixturesAndPartialEOF`: LF/CRLF, multiline data, undelimited final event, usage and reasoning. A literal `message_stop` in text, an SSE event name alone, a nested/case-mismatched JSON key, or missing `[DONE]` cannot complete. `TestOversizeCannotComplete`: exact and over-limit lines/events, discard the whole poisoned event; only an independent valid end can complete. `TestCancelClosesAndKeepsPartial`: a blocked body is closed once; stop, external cancel and rebind retain partial output and distinguish causes. |
| 021 / output | `TestRetryBarrier`: text alone, either reasoning field, input/output/total/reasoning/cache tokens, Anthropic thinking, and output and error in the same frame stop replay. Invalid or all-zero token counts do not publish usage. `TestMalformed200NeverProbes`: non-SSE 200, malformed data and ordinary EOF never switch endpoint. |
| 021 / plans | `TestCompatibilityVectors`, `TestAnthropicBudgetsAndDefault`, `TestAnthropicStyleDoesNotPingPong`: eight synthetic rejection vectors; distinct requested/applied/omitted values, both thinking styles, budget/headroom limits, declared and learned ceilings, and no repeated style cycle. `TestMaximumAttemptsIncludesFirst`: all-zero-output rejection paths have at most six actual requests **including** the first and default is reserved for the final slot. |
| 021 / errors | `TestNeverDowngradeNonReasoning`, `TestErrorReadBudget`: reject unrelated fields and non-reasoning error families, refuse unsupported HTTP statuses, read at most 16,384 B, and never classify a possibly truncated HTTP body. `TestEndpointProbeAndOriginal401`: 404/405/501 switch route; 401 caches endpoint unavailability only after completed OpenAI success. Two failures without output return the original 401 while recording the second failure; OpenAI partial data is not masked. |
| 021 / invalidation | `TestCacheIsolationOnRefreshAndRebind`, `TestLateRejectionDoesNotRepopulateCache`, `TestEndpointProbeAndOriginal401`: model, server and credential-generation isolation; successful catalog refresh invalidates restrictions, old streams cannot repopulate them. |
| 034 / 035 | Three-target dependency guard above. All test transports are in-memory; no production credentials, network compatibility, billing, host runtime, or device behavior verified. |

## Frozen Core interface for WP-13

Package `cpa-quota-mygo/internal/core/chat`. These are trusted, in-process Go
interfaces, **not** bridge methods. Do not expose a binding, key, RoundTripper,
raw HTTP request, or arbitrary destination to the renderer.

```go
func NewEngine(wire http.RoundTripper) *Engine
func (*Engine) Bind(server domain.CPAServer, key domain.CPAClientAPIKey, revision uint64) (*Binding, error)
func (*Engine) Unbind()
func (*Binding) Models(ctx context.Context) ([]Model, error)
func (*Binding) RequiredChange(r Request) *ServerChange
func (*Binding) Send(ctx context.Context, r Request, confirmation *ServerChange, publish func(Snapshot)) Result
```

- Keep one `Engine` per workspace. Bind after connection/key acceptance, even
  on same-server rebind; call `Unbind` on retirement without replacement.
  Never pass a management key. Use the **captured** binding for the operation,
  not a freshly looked-up binding when background work resumes. Catalog reads
  return sorted, deduplicated models; publish under the originating workspace
  operation/epoch only. Do not reinterpret inference 401 as a management block.
- Run `RequiredChange` against the **full, unpruned** conversation before
  edits, truncation, search, or sending. Show the old/new destinations and
  message/image counts; keep the original proof in Core, scoped to that
  operation. Only supply it after affirmative confirmation. Do not construct
  it from untrusted submitted fields. Recheck the conversation version before
  dispatch; counts are not a content hash. An old proof remains invalid after
  a key change even if WP-14 pruned the entire history.
- Call `Send` once. Each synchronous callback carries **cumulative** `Text`,
  `Reasoning` and `Usage`; replace, do not append or sum successive snapshots.
  Usage has separate `Input`, `Output`, `Reasoning`, `Total`, `CacheRead` and
  `CacheWrite` counters. Do not add cached/reasoning counters to provider
  totals. No user content or snapshots belong in diagnostics.
- The return is authoritative: `Result{Snapshot, State, Failure, Attempts}`.
  Each attempt records `Plan`, sanitized `Failure{Kind,Status}` if any, and
  `SkippedEvent`. Comparing the final plan with the requested effort
  distinguishes a downgrade from omission. Empty `Applied` + `Omitted=false`
  is automatic; `Omitted=true` means an explicit choice was stripped.
  A new attempt is not a new assistant turn. Never send again solely because
  a subscription ended or the terminal result was `interrupted`.
- Use `context.WithCancelCause` and `cancel(chat.ErrUserStop)` **only** for
  explicit stop. Other context cancellation is `interrupted/externalCancellation`;
  retiring the binding yields `interrupted/connectionChanged`. Missing end
  marker or read failure yields `interrupted/streamInterrupted`. A provider
  rejection normally yields `failed`. Keep partial data and all attempts.
  For a single-result background title, pass `publish=nil` and consume text
  only on `completed`; this still uses the checked SSE path. Conversation
  ownership, deletion, checkpointing, and title compare-and-set remain WP-13.

## Input boundary for WP-14

Construct `Request{ConversationID, PreviousServer, Model, Effort, Instructions,
History, Prompt, Images}`. Use the catalog `Model{ID, Owner, MaxTokens}`; zero
`MaxTokens` means no declared output ceiling. Empty effort defaults to
`Automatic`; the other choices are `Off`, `Low`, `Medium`, `High`, `XHigh`, `Max`.
`History []Turn` contains only prior `user` / `assistant` turns. Put the
current user input in `Prompt` / `Images` **once**. Images are `Image{MIME,Data}`
from validated local bytes; only user turns may have images. Treat request
slices/bytes as immutable until `Send` returns.

WP-14 owns prompt construction, source labeling, trimming whole turns and
selecting recent image-bearing turns; WP-12 only encodes those values for the
chosen protocol. No URL fetching, attachment decoding, skill expansion,
search-provider setup, or persistence is performed by this engine.

## New files

- `internal/core/chat/{binding,engine,policy,sse}.go`
- `internal/core/chat/{engine,policy,sse}_test.go`
- `testdata/chat/{openai.sse,anthropic.sse,compatibility.json}`
- `docs/verification/wp-12-chat-engine.md`
