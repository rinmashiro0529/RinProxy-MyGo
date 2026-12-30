# WP-14: Prompt assembly and web search

2026-11-28. All four **G (synthetic Core)** gates passed. Source:
`33691651160feefb4df4cd1cd00ac1f507b7f2ee`, especially
`ChatPromptBuilder.swift`, `ChatSearch.swift` and `ChatWorkspaceModel+Library.swift`.
Target working tree based on `f139e6bc85e9623793c2c26d95d6c8c7af3f0dba`.
No WP-12 file or module manifest was changed, and no files were staged or committed.

## Gates

Used the existing `<cloud-sandbox>` (`<sandbox-id>`),
8 vCPU / 16 GiB, Linux x86_64, Go 1.27.3, GCC 15. CLI v0.50.1 `diagnose`
reported Cloud API unreachable, an update available, and an existing trust-store
override. `ls`, `inspect`, transfer and execution worked; no TLS, local Go or
sandbox lifetime settings were changed. Final `inspect` reported `running`.

Created `/workspace/wp14` and copied `internal`, `scripts`, `testdata` and the
two module files from the sandbox's WP-12 baseline. Compared all 58 baseline
files with local inputs: 24 byte-identical, 34 differing only by LF/CRLF.
Formatted only the five new Go files (`gofmt -l`: no paths), inspected their
new-file diffs and the JSON fixture diff, and verified all six uploaded files
against local SHA-256. No private workspace, credential store, frontend or
other agent's checkout was uploaded.

Each command ran in `/workspace/wp14` with
`export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local` and `set -o pipefail`:

| Command | Exit | Observed |
|---|---:|---|
| `bash scripts/check-deps.sh --all-targets --strict \|& tee deps.log` | 0 | Entire Core graph passed for windows/amd64, darwin/arm64 and linux/amd64. |
| `go test -v ./internal/core/chat/... \|& tee tests.log` | 0 | 31 top-level tests (20 WP-12 + 11 WP-14); 86 PASS records including subtests, package 0.077 s. |
| `go test -race -count=1 ./internal/core/chat/... \|& tee race.log` | 0 | Package 1.612 s; no race report. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/core/chat/... \|& tee windows.log` | 0 | No diagnostic output; package cross-build, not an executable or host run. |

## Invariant coverage

| INV | Evidence and counterexample |
|---|---|
| 002 | `TestSearchProviderVectors`, `TestSearchUnavailableNeverSends`: only the selected `ports.Search` binding is read; no writes or fallback to management/inference. Missing key and locked vault give different statuses and zero HTTP calls. `TestSerpAPIFailuresAndReflectionsArePrivate` checks JSON, formatted results and model prompt for raw/escaped canaries, the query-key label and request endpoint. Tests reflect them in successful metadata, titles, links and snippets as well as transport, HTTP, body-read and decode failures. No real vault or IPC tested here. |
| 004 | `TestSearchProviderVectors` checks each method, fixed HTTPS destination, exact headers/query/body, two uncached calls and no cookie replay after `Set-Cookie`. `TestSerpAPIFailuresAndReflectionsArePrivate` tries every status 300-399 with a cross-host Location: one hop, no sources. `TestSearchResponseBudget` checks declared oversize (zero bytes read), false-small and absent length (at most 1 MiB + one sentinel byte). `TestSearchCancellationClosesOnce` cancels a blocked read and also checks pre-cancel. |
| 023: instructions and skills | `TestInstructionOrderAndEmptySections` checks the injected date, fixed section order, memory switch, blank sections, stable pinned/oldest-first ordering and no mutation. `TestSkillLibraryAndDisplayText` checks all four defaults, a custom Unicode command, whitespace/case/slashes, atomic rejection of normalized duplicates, unknown commands, original display and exact search query. |
| 023: history | `TestHistoryKeepsOnlyWholeSuffix` checks 60,000 graphemes exactly, a combining sequence, a ZWJ emoji and one over budget. A user plus all subsequent replies is kept or omitted together; no skipping an oversized newest group to backfill older text. `TestProjectionPreservesOriginalConfirmationAndImages` confirms two *previous image-bearing user messages* retain all five of their images. The third message retains text, loses all three images; a dropped turn's image is counted too. Current images are separate. |
| 023: search | All five `TestSearchProviderVectors` subtests passed. `TestSearchValidResultLimit` rejects non-HTTP and hostless URLs before taking five valid links. `TestExternalSourcesNeverBecomeInstructions` includes an instruction to ignore rules plus forged closing/opening tags: fields are escaped inside numbered citations, only in the user prompt. Failed/disabled searches do not attach stale sources; a valid empty list invents no references. This verifies prompt structure, not how a particular model follows it. |
| 019 / 034 / 035 | The projection test counts all original messages/images with WP-12 `RequiredChange` and uses that proof to send the pruned request after a failed search. Existing WP-12 confirmation and retry tests ran unchanged. Dependency checks are synthetic; no real provider, model, Windows device, billing or WP-13 persistence tested. |

## WP-13 handoff

1. Construct the **full** `chat.Request` with prior `History` and current
   `Prompt` / `Images` once. Run `binding.RequiredChange(full)` **before**
   clipping, editing, search or network I/O. Preserve WP-12's confirmation
   gate and WP-13's version/operation checks. `AssembleRequest` is a pure
   projection, not an authorization decision.
2. Seed first-use skills with `chat.DefaultSkills()`. Pass the entire saved
   collection to `chat.NewSkills(items)`; check the error before replacing
   the library. Pass `append(chat.DefaultSkills(), custom...)` for a combined
   collection. `input := skills.Expand(full.Prompt)` preserves `input.Display`
   byte-for-byte; retain `input.Prompt` for replay, and use only
   `input.SearchQuery` for search. An unmatched slash is ordinary text.
3. When enabled and authorized, call
   `chat.Search(ctx, provider, input.SearchQuery, vault, wire)`. The vault
   binding is the case-sensitive provider ID (`serpAPI` for SerpAPI).
   Persist `result.Status` and safe sources on the reply, never the vault,
   raw HTTP request/response or transport error. A valid response with no
   citations is distinct from failure. `searchNotConfigured` and
   `searchFailed` do not abort an otherwise current answer. Disabled search
   uses `chat.SearchResult{}`. Actual cancellation/deletion/rebind must still
   stop dispatch; a search failure is not permission to resurrect a turn.
4. `r, omitted := chat.AssembleRequest(full, settings, clock.NowUTC, input, result)`
   builds `Instructions`, user `Prompt` and clipped `History`. The caller can
   instead inject a clock returning the user's local date. Omission fields
   are `Turns`, `Messages`, `Characters` (extended graphemes), and `Images`
   (whole-group drops plus stripped older attachments). Grapheme segmentation
   uses the existing locked `github.com/go-text/typesetting` v0.3.5; no module
   addition or upgrade. The previous transcript is not modified; the two
   requests share immutable retained image bytes. After checking the operation
   is still current, call `binding.Send(ctx, r, confirmation, publish)` once.

New files: `internal/core/chat/{prompt,skills,search,prompt_test,search_test}.go`,
`testdata/chat/search-providers-v1.json`, and this report.
