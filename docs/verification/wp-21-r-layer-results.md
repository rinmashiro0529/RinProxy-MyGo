# WP-21 / P6-2: Windows live R-layer verification

2026-11-29, `feat/completion`. **7 PASS, 1 FAIL, 1 NOT_TESTED.** The live command exited **1** because R06 failed. This is not a release sign-off.

| Check | Result | Observed evidence |
| --- | --- | --- |
| R01 - Real chat schema | PASS (post-upgrade state) | Production `storage.Open`: schema 2 before and after, 2 conversations before and after. The automatic migration backup is schema 1 with 2 conversations. The separate P6-1 backup already contains a schema 2 main DB. This run did not perform or replay a 1-to-2 upgrade. Counts do not establish byte-for-byte transcript equality. |
| R02 - Connection restore | PASS | The production preferences loader and DPAPI-backed session restored a remembered connection. State `connected`; management inventory HTTP load succeeded. |
| R03 - Quota, diagnostics, cancel | PASS | Restore-triggered refresh: 4 planned, 4 processed, 2 succeeded, **2 failed**, 0 skipped. Diagnostics: 4, with `enabled=2`, `disabled=0`, `unavailable=2`; no capability warning. A second refresh was cancelled: 4 planned, 0 processed, 0 succeeded, 0 failed, 4 skipped, phase `cancelled`. Both INV-012 partition equalities held for both operations. This does not mean every account refreshed successfully. |
| R04 - CAP overview | PASS | Both `86400` and `months:1` returned `ready` with a snapshot for the requested window. This checks the initial overview, not every subsidiary page. |
| R05 - Inference binding and catalog | PASS | Bound session; refreshed catalog contained 52 models. OpenAI-family present: yes. Anthropic-family present: yes. |
| R06 - OpenAI text lifecycle | FAIL | The first short text send returned **HTTP 429**, not a completed reply with usage. List/stop, continuation, regeneration, version switching, Markdown export, pin and folder operations were **not reached**. No rate-limit retry was issued by the runner. |
| R07 - Anthropic text streaming | PASS | The persisted terminal attempt used the Anthropic messages protocol, with `completed`, nonempty text and nonzero usage. |
| R08 - Image input | PASS | Synthetic 64-by-64 red PNG passed through `chat.SanitizeImage` and the native image registry. Main JPEG and thumbnail both decoded at 64 by 64; neither contained an EXIF signature. Live reply completed with nonzero usage and identified red. The stored user message had one attachment; its external bytes matched the sanitized JPEG. |
| R09 - Search and QuotaMonitor | NOT_TESTED | Presence check succeeded: `search_configured=false`, `monitor_configured=false`. Neither integration was exercised. |

## Profile isolation and cleanup

- Only the schema check opened the real chat DB. Connection preferences, monitoring metadata and credentials went through production loaders; the runner did not dump, copy or directly parse the private configuration or vault.
- Inference used the live session and a fresh temporary production chat store. This prevents model selection from changing the user's preferences and prevents global rules or memories in the real DB from entering prompts.
- **3 temporary conversations created, 3 deleted and verified absent**, including the failed text probe. **0 folders created**: the failure preceded folder creation. No conversation or folder was created in the real chat list.
- Output contains only test labels, fixed states, aggregate counts, HTTP status, and booleans. No raw server errors, endpoints, account identifiers, credential material, model catalog entries or chat text are included.

## Commands and limits

- `CGO_ENABLED=0 go test -v -tags rlayer -timeout 5m ./tests/live/...`: exit 1, package time 7.199 s, all nine outcomes observed. `CPA_RLAYER_BACKUP_DIR` selected the verified P6-1 backup; `GOFLAGS=-count=1` disabled result caching and `GOPROXY=off` disabled dependency downloads. A test-only Go overlay uses the actual loaders private to `cmd/app` without modifying that package.
- `CGO_ENABLED=0 go test -count=1 ./...`: exit 0 with `GOPROXY=off`; 17 packages passed and 7 had no tests. The `tests/live` package was excluded. Existing untagged monitor tests use loopback HTTP servers, so a literal claim of **zero network calls** would be false. No system-wide outbound network trace was recorded.
