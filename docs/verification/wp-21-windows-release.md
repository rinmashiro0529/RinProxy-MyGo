# WP-21 Windows 0.2.0 Release Verification Report (`main` / `v0.2.0`)

- **Release Candidate Version**: `0.2.0` (Windows `amd64`, `CGO_ENABLED=0`, unsigned)
- **Branch / Tag**: `main` (`v0.2.0` baseline, fast-forwarded from `feat/frontend-claude-desktop-polish` → `feat/completion` → `feat/frontend-redesign`)
- **Status**: **基线已合入（Baseline Merged; Pending Manual Release Sign-off）** — automated G/F gates, ADR-006 v2 previewmatrix (14/14), Claude Desktop frontend polish & zero-tolerance design lint, `build-release.ps1`, and rebuilt artifacts completed; however the current rebuilt installer/portable have **not** been retested for `/S` install/uninstall, post-install preview smoke, v1→v2 rollback drill, 30-minute soak, or R06/R09 live verification. Manual checklist (`docs/verification/wp-21-manual-checklist.md`), full soak, and OpenAI R06 (upstream HTTP 429) remain open.
- **Date**: 2026-11-29

---

## 1. Release Artifacts (`build/release/`)

Built locally on Windows (`go1.27.3`, `mygo 0.10.0`, `NSIS v3.12`, `Node v22.18.0`, `pnpm 12.5.1`) via `scripts/release/build-release.ps1`:

| Artifact | Size (Bytes) | SHA-256 |
|---|---:|---|
| `cpa-quota-setup-0.2.0-amd64.exe` | `8,778,512` | `CCBC19C4CF43E461173A332DD1DCA2A809CDA058BB72E6AE4B295287A11B0C22` |
| `CPA-Quota-0.2.0-portable-amd64.zip` | `11,073,001` | `2DE8E8098331BC9EC7ABD6CED8F7F2234EA82CEEDF35A1E94A463AA8177FB013` |
| `SHA256SUMS.txt` | `204` | Verified 2/2 exact match via `Get-FileHash` |

Current `build/windows-amd64/CPA Quota.exe`: `23,008,768` bytes. `.mygo-files` contains exactly `CPA Quota.exe`, `icon.png`, and `preview`; the private `preview/` payload is `WebView2Loader.dll` (`195,424` B, SHA-256 `37996d81f0f3a13e93549f74f722fce25d70b00e93e4a470c34b75d7231bfd1d`), `mermaid.min.js` (`5,756,654` B, SHA-256 `c0891e4c0413d0710ad193b431d8cbbe9d031636e51c467d11daa4721ba22094`), and `MANIFEST.json`. Portable zip exact entries: `CPA Quota.exe`, `PORTABLE.md`, `preview/MANIFEST.json`, `preview/WebView2Loader.dll`, `preview/mermaid.min.js`.

Brand icon applied (P3-10): **Scheme B (刻度星芒 · Dial Spark)** — `frontend/src/assets/brand-mark.svg`, `resources/icon.png` (`1024×1024`), `resources/icon-dev.png` (`1024×1024`), and `internal/platform/desktop/tray_icon.png` (`32×32`, embedded via `//go:embed`).

---

## 2. Completion Criteria Summary (S1–S14)

| # | Criterion | Status | Observed Evidence |
|---|---|---|---|
| **S1** | Go tests, `-race`, strict 3-target `check-deps`, 5/5 fixtures | **PASS** | `CGO_ENABLED=0 go test -count=1 ./...` (`0`), `CGO_ENABLED=1 go test -race -count=1 ./...` (`0`, Windows `llvm-mingw`), `check-deps.ps1 -AllTargets -Strict` (`0`), `verify-fixtures.ps1` (`0`) |
| **S2** | Frontend `typecheck`, `test`, `build`, `lint:design` | **PASS** | All exit `0`; **33 test files / 246 tests passed / 0 todo**; `lint:design`: all 7 zero-tolerance style metrics `0 (max 0)` + `font-mono 3 (max 40)` |
| **S3** | Security redlines (incl. `type="file"`, `window.open`) | **PASS** | `git grep` on `frontend/src` (excl. `test/`, `bindings/`) = **`0` hits** |
| **S4** | Deterministic `mygo generate` | **PASS** | Double `mygo generate` → `up to date`, `git diff --exit-code frontend/src/bindings/system.ts` = `0`, SHA-256 `FF4DFB5FDC9C63DA689753F4FA27F3B868ECB46A3E77998E97DA733477C8B2DD` |
| **S5** | Schema v1 → v2 migration & rollback safety | **PASS (unit/current; drill pre-preview)** | Current unit tests (`TestMigrateV1ToV2`, `TestMigrateRollbackOnFailure`, `TestFutureVersionUntouched`) + P6-3 real-backup isolated rollback drill on the pre-preview candidate (`0.2.0` auto-created `chat.db.v1-backup-*.db`; `main@7ad0887` rejected v2 with exit `1` and unchanged SHA-256 `19defd64…b4c0f27`; restored v1 opened cleanly). Drill not rerun on the current preview-enabled binary |
| **S6** | Image attachments (ADR-011) | **PASS (unit/current; live evidence pre-preview)** | Current `images_test.go` + `chat_images_test.go` + `composer-attachments.test.tsx`; live R08 on the pre-preview candidate verified EXIF-free JPEG ≤1536px, thumbnail ≤256px, vision model recognized red, external bytes verified |
| **S7** | External link confirmation (ADR-012) | **PASS** | `links_test.go` + `desktop_links_test.go` + `offline-markdown.test.tsx` (0 `<a href>`, 0 `window.open`, 0 `OpenExternal` on reject/cancel) |
| **S8** | HTML/SVG/Mermaid isolated preview (ADR-006 v2) | **PASS (Windows amd64 gate)** | Product-owned `preview/` assets verified; `previewmatrix` exit `0`; `TestPreviewIsolationMatrix` **12/12** PASS (HTML canvas pixel readback, SVG width `37`, Mermaid `strict:2`, offline `403:403:403`, public-CDN anti-SSRF positive/negative controls, navigation/popup/download/permission denial, process exit + UDF cleanup); `TestNativeControllerReadback` confirms InPrivate, script only in isolated preview, zero WebMessage/host objects, `_22` ALL filter; boundary is user-mode multi-process + broker isolation, **not** kernel WFP (`docs/verification/adr-006-preview-matrix.md`) |
| **S9** | D-layer automated CDP suite (`tests/desktop/d-layer.mjs`) | **STALE / PARTIAL (8/9 PASS on pre-preview binary)** | On the pre-preview `0.2.0` (`build/d-layer-020/report.json`, 125% DPI, `CPA_TEST_DISABLE_GPU=1` avoiding host GPU overlay DXGI crash): `initial-window` (`1200×800`), `minimum-clamp` (`720×520`), `compact-layout` (`800×540`), `themes` (3 themes + screenshots), `deep-links` (6/6), `toast` (`3971ms`), `chat-scroll`, `single-instance` (2nd proc exited `0`) all **PASS**; `keyboard` (`SendInput`) blocked by Windows `Foreground denied` from background shell (`Ctrl+K` passed in earlier foreground P1-2 run). Not rerun against the current preview-enabled binary |
| **S10** | D-layer manual checklist | **PENDING USER** | `docs/verification/wp-21-manual-checklist.md` created with all result checkboxes left blank for user sign-off (Microsoft Pinyin IME, 125%/150% DPI drag, OS notification toast/click/denied, tray hide/restore/quit/Explorer restart, keyboard shortcuts) |
| **S11** | R-layer live remote CPA verification | **STALE / PARTIAL (7 PASS / 1 FAIL / 1 NOT_TESTED on pre-preview candidate)** | Full redacted record in `docs/verification/wp-21-r-layer-results.md`: R01 real v2 DB, R02 DPAPI connection, R03 quota/cancel/diagnostics, R04 CAP (`86400` + `months:1`), R05 52 models, R07 Anthropic Messages streaming, R08 real vision image input all **PASS**; R06 OpenAI text chain hit upstream **HTTP 429** (`FAIL`, subsequent stop/continue/regenerate/version-switch/export/pin/folder unexecuted); R09 search & QuotaMonitor unconfigured (`NOT_TESTED`). Not rerun on the current preview-enabled binary |
| **S12** | Installer & portable artifacts + local `/S` install test | **STALE / NOT CURRENT BINARY** | Current installer and portable zip were rebuilt successfully with preview assets and hash-verified `SHA256SUMS.txt`. However P5-3 `/S` install, Start Menu/HKCU checks, isolated launch smoke, and `/S` uninstall evidence (`exit 0`, user `Chat`/`vault`/`connection.json` preserved) was recorded on the pre-preview artifact set and has **not** been rerun against the current binaries |
| **S13** | Stability soak (`scripts/desktop/soak.ps1`) | **STALE / PARTIAL (1-min Smoke PASS on pre-preview binary / 30-min Pending)** | 1-minute smoke on the pre-preview `0.2.0` (`build/d-layer/soak-smoke/`, `CPA_TEST_DISABLE_GPU=1`): **PASS** (`samples=5`, `residual=0`, working set `+0.744%` ≤30%, handles `+9.154%` ≤20%, GDI `0.000%`, UI exercise 5/5). Full 30-minute isolated soak, 15-minute R-layer soak, and any preview-enabled-binary soak have not been run |
| **S14** | Docs, INV-036..040 & INV-035 privacy audit | **PASS** | `CONTRACTS.md` (INV-036..040), `ADR.md` (ADR-006/011/012), `README.md`, `adr-006-preview-matrix.md`, `wp-20-regression-matrix.md`, and this report updated; privacy regex scan across those six modified documents = **`0` hits** for emails, IPv4 literals, concrete `sk-`/Bearer/private-key/token patterns. Historical unmodified reports may contain loopback test addresses and are outside that six-file scan scope |

---

## 3. Known Environment Findings & Mitigations

1. **Host GPU Overlay Hook Conflict**: On a test host with a third-party graphics overlay injector active, isolated `msedgewebview2.exe` crashed twice with `0xC0000005` during GPU init. Setting `CPA_TEST_DISABLE_GPU=1` (honored exclusively in `scripts/desktop/launch.ps1 -Profile isolated`, never in production or `-Profile real`) cleanly avoided the crash for automated CDP and soak testing without modifying host software.
2. **Host TCP Excluded Port `9333`**: Windows Hyper-V excluded port range `9289–9388` includes `9333`. `launch.ps1` preserves default `9333` with explicit bindability pre-check, while `d-layer.mjs` and `soak.ps1` dynamically allocate a free loopback port.
3. **Real Chat Backup**: Pre-P6 backup of `%LOCALAPPDATA%\CPAQuotaMyGo\Chat` is preserved locally in a gitignored backup directory (`<local-backup-dir>`).

---

## 4. Explicitly Unsupported / Deferred Items (INV-035)

- HTML/SVG/Mermaid preview on macOS/Android or any environment where ADR-006 v2 asset/runtime gates fail (Windows `amd64` gate passed; user-mode isolation only, not kernel WFP).
- External iOS exporter PR and real iOS export reconciliation (WP-16 remains synthetic-importer-only).
- QuotaMonitor v2 protocol & push-free remote subscriptions (WP-18).
- macOS (`WP-22`), Android (`WP-23`), native widgets & remote push (`WP-24`).
- Code signing (hook documented in `mygo.config.ts` / `docs/RELEASE.md`) and auto-update (disabled).
- R09 web search providers & QuotaMonitor live verification (unconfigured on test profile).
