# Frontend Redesign Verification Report (`feat/frontend-redesign`)

- **Base Branch / Commit**: `main` @ `7ad0887` (untouched; unmerged; unpushed)
- **Feature Branch**: `feat/frontend-redesign`
- **Plan**: Internal redesign specification (archived locally)
- **Design Audit**: `docs/design-audit/frontend-design-audit.md`
- **Execution Order**: `Z → A + F (parallel Go backend + cloud bindings) → B → C (Wave 1 & 2) → D (Wave 1 & 2) → E → G → H`
- **Date**: 2026-11-29

---

## 1. Baseline vs Final Metrics

| Metric | Baseline (`7ad0887`) | Final (`feat/frontend-redesign`) | Budget / Gate | Result |
|---|---:|---:|---|---|
| `pnpm --dir frontend typecheck` | exit `0` | exit `0` | exit `0` (S1) | **PASS** |
| `pnpm --dir frontend test` | 10 files / 35 tests | **26 files / 172 tests** (`0` todo / `0` skip) | exit `0` (S1, S8) | **PASS** |
| `pnpm --dir frontend build` | exit `0` | exit `0` | exit `0` (S1) | **PASS** |
| `frontend/dist/assets/*.js` total | 16 files / `2,884,374 B` | 16 files / **`2,988,786 B`** (`+104,412 B`, **`+3.62%`**) | `<= +15%` (`3,317,030 B`, S11) | **PASS** |
| S2 Security Redline Scan | `0` hits | **`0` hits** | `0` hits (S2) | **PASS** |
| S10 Dev Preview / Spike Leak (`dist`) | N/A | **`0` hits** | `0` hits (S10) | **PASS** |
| `lint:design` `text-[N]` | 186 (post-A7) / 194 (HEAD) | **`0`** | `0` (S3) | **PASS** |
| `lint:design` `rounded-[N]` | 88 (post-A7) / 93 (HEAD) | **`0`** | `0` (S3) | **PASS** |
| `lint:design` `shadow-[...]` | 5 (post-A7) / 14 (HEAD) | **`0`** | `0` (S3) | **PASS** |
| `lint:design` `font-mono` | 137 (post-A7) / 140 (HEAD) | **`3`** | `<= 40` (S3) | **PASS** |
| WCAG 2.1 Text Contrast (`design-tokens.test.ts`) | N/A | **46/46 PASS** (`>= 4.5:1` light & dark) | `>= 4.5:1` (S4) | **PASS** |
| Go Cloud Gates (`check-deps`, `verify-fixtures`, `go test -race ./...`) | PASS | **PASS** (all exit `0`) | exit `0` (S12) | **PASS** |
| Windows EXE (`CGO_ENABLED=0 mygo build`) | `21,656,064 B` (`7ad0887`) | **`21,772,800 B`** (`20.8 MB`) | build exit `0` | **PASS** |

---

## 2. Added Core Dependencies (Step A4, D1 Approved)

All selected versions were published more than 7 days before 2026-11-29 and pinned with exact versions (`-E`), verified with `pnpm --dir frontend install --frozen-lockfile` both locally and in the cloud sandbox:

| Package | Exact Version | Published (UTC) |
|---|---|---|
| `@radix-ui/react-popover` | `1.3.1` | `2026-10-12T21:03:17.606Z` |
| `@radix-ui/react-dropdown-menu` | `2.2.1` | `2026-10-12T21:02:48.671Z` |
| `@radix-ui/react-context-menu` | `2.4.1` | `2026-10-12T21:04:19.611Z` |
| `@radix-ui/react-hover-card` | `1.2.1` | `2026-10-12T21:03:14.055Z` |
| `@radix-ui/react-toast` | `1.3.1` | `2026-10-12T21:04:36.971Z` |

---

## 3. Phase Gate Records (Branch `feat/frontend-redesign`)

1. **`4936199` — Phase A + Z3 (`feat(frontend): design system v2 foundation and dev preview fixtures`)**
   - `typecheck` / `test` (13 files, 95 passed, 4 todo) / `build` (`2,908,888 B`, `+0.85%`): exit `0`; S2 `0` hits; S10 `0` hits; initial `lint:design`: `186 / 88 / 5 / 137`.
2. **`26e140e` — Phase F (`feat(backend): add chat timestamps, settings update, diagnostic statusKind, preferences service, ADR-011 and window size`)**
   - Cloud sandbox `/workspace/redesign-f`: `check-deps.sh --all-targets --strict` (3 targets PASS), `verify-fixtures.sh` (5/5 PASS), `go test -race ./...` (ALL PASS), `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./cmd/app` (PASS), double clean `mygo generate` (`cmp -s` identical, SHA-256 `c235fb6cb8f09083c9e425e176e6eb88efb3496e49b85d4c035a2a00f2b1bb6e`).
   - `frontend/src/bindings/system.ts` diff strictly additive (`ChatSummary.{updatedAt,lastMessageAt}`, `DiagnosticDTO.statusKind`, `UIPreferences`, `ChatService.updateConversationSettings`, `PreferencesService.{get,save}`).
   - `mygo.WindowOptions` verified via `go doc` to support `MinWidth, MinHeight`; F6 sets `Width: 1200, Height: 800, MinWidth: 720, MinHeight: 520`.
   - Frontend gate after pulling bindings: `typecheck` / `test` (13 files, 95 passed, 4 todo) / `build` exit `0`.
3. **`ef07a5f` — Phase B (`feat(frontend): 4-entry nav rail, keepalive templates, preferences store, command palette and shortcuts`)**
   - `typecheck` / `test` (18 files, 126 passed, 4 todo) / `build`: exit `0`; S2 `0` hits; `lint:design`: `175 / 86 / 3 / 134`.
4. **`4eea56c` — Phase C Wave 1 (`feat(chat): full-height layout, model picker, inference setup, virtual message list, split rows and composer (C1-C7)`)**
   - `typecheck` / `test` (20 files, 136 passed, 3 todo) / `build`: exit `0`; S2 `0` hits; `lint:design`: `136 / 74 / 1 / 113`; deleted `chat-inference-bar.tsx` (D3).
5. **`324c3a7` — Phase C Wave 2 (`feat(chat): time-grouped sidebar, empty state, markdown/code-block redesign, spike move and library migration (C8-C15)`)**
   - `typecheck` / `test` (22 files, 145 passed, 3 todo) / `build`: exit `0`; S2 `0` hits; S10 `0` hits; `lint:design`: `106 / 69 / 1 / 102` (`0` in `features/chat/**`, `components/markdown/**`, `library-section.tsx`); deleted `chat-library-sheet.tsx`, moved `chat-spike-store.ts` to `dev/` (D3).
6. **`cbdc1d0` — Phase D Wave 1 (`feat(quota): modular quota page, priority sort, list/card/table views, diagnostics merge and detail sheet (D1-D4)`)**
   - `typecheck` / `test` (23 files, 151 passed, 2 todo) / `build`: exit `0`; S2 `0` hits; `lint:design`: `93 / 56 / 1 / 84` (`0` in `features/quota/**`); deleted `accounts-workspace.tsx` (D3).
7. **`1c2c483` — Phase D Wave 2 (`feat(usage): modular usage dashboard, cooldown auto-load, compact+exact KPIs, stacked area chart and access banner (D5-D9)`)**
   - `typecheck` / `test` (24 files, 159 passed, 1 todo) / `build`: exit `0`; S2 `0` hits; `lint:design`: `56 / 30 / 0 / 45` (`shadow-[` globally `0`; `0` in `features/usage/**`, `components/charts/**`, `components/virtual/**`).
8. **`485f4c5` — Phase E (`feat(frontend): 7-section settings center, copy rewrite, onboarding flow and ConnectionSheet polish (E1-E4)`)**
   - `typecheck` / `test` (25 files, 166 passed, `0` todo) / `build`: exit `0`; S2 `0` hits; S10 `0` hits; `lint:design`: **`0 / 0 / 0 / 3`** (exit `0`!); deleted `connection-workspace.tsx`, `monitor-subpage.tsx`, `desktop-integration-card.tsx` (D3).
9. **`625dba1` — Phase G (`chore(frontend): polish motion, a11y names, brand mark SVG and design lint (G1-G6)`)**
   - `typecheck` / `test` (**26 files, 172 passed, `0` todo**) / `build` (`2,988,786 B`, `+3.62%`): exit `0`; S2 `0` hits; S10 `0` hits; `lint:design`: **`0 / 0 / 0 / 3`** (exit `0`); `surface-floating` restricted strictly to floating layers (`composer`, `message-list` jump pill, `command-palette`); `brand-mark.svg` bundled locally; `a11y-names.test.tsx` (6 tests) covers all 4 workspaces + 9 dropdown menus + completion announcer.
10. **Phase H (Docs, Cloud EXE Build & Final Verification)**
    - H1 (`README.md`) & H2 (`docs/CONTRACTS.md` §6, `docs/verification/wp-04-fixtures.md`): verified `scripts/verify-fixtures.ps1` (exit `0`) and `bash scripts/verify-fixtures.sh` (exit `0` once non-Store Python is on `PATH`).
    - H3 Cloud Build (`/workspace/redesign-final` in `<cloud-sandbox>`, then sandbox stopped):
      - `pnpm --dir frontend install --frozen-lockfile`: exit `0`
      - `bash scripts/check-deps.sh --all-targets --strict`: exit `0` (3 targets)
      - `bash scripts/verify-fixtures.sh`: exit `0` (5/5)
      - `go test -race ./...`: exit `0` (all packages)
      - `CGO_ENABLED=0 mygo build -platform windows/amd64 -skip-installer`: exit `0`
      - Artifact downloaded to `build/windows-amd64-redesign/CPA Quota.exe` (keeping existing local build outputs untouched):
        - Size: **`21,772,800` bytes** (`20.8 MB`)
        - SHA-256: `168048086f1bd73b24a637621dbdeb338fa59b8b968e1c8b97228c13b6b34926`
      - Isolated cold-start smoke (temp `APPDATA`/`LOCALAPPDATA`): alive after 4s with main window created, `stdout=0 B`, `stderr=0 B`, cleanly terminated.

---

## 4. INV Assertion Migration Map

> Note: Historical verification reports (`docs/verification/wp-08-frontend.md`, `wp-10-cap-frontend.md`, `wp-15-chat-frontend.md`, `wp-19-frontend.md`, `frontend-visual-refactor.md`) are intentionally left unmodified; paths replaced in this redesign are tracked below.

| Legacy Test / Area | New / Migrated Coverage | Invariants Preserved |
|---|---|---|
| `navigation-shell.test.tsx` (1 test, 5 tabs) | Rewritten to 4 tests: 4-entry NavRail (`对话` default, `额度`, `用量`, `设置`), keyboard status menu, offline empty states, narrow-screen bottom tab bar (intentional IA change) | S5 |
| `wp08-vertical-slice.test.tsx` #1 (Connection) | Routed via `设置 › 连接`; preserves zero `<input type="password">`, single input, native prompt cancel/accept, `handleId` invalidation on URL edit, in-flight connect cancel; mirrored in `onboarding.test.tsx` | INV-002 |
| `wp08-vertical-slice.test.tsx` #2 (Quota Refresh) | Updated to `quota-account-row-*`, `quota-operation-counters[data-phase]`, split Sync dropdown & `⋯` per-account refresh, completion toast; exact `cancelRefresh("101", "op-auto-refresh-901")` & `data-epoch` preserved | INV-012, INV-033 |
| `wp08-vertical-slice.test.tsx` #3 (Switch Fail / Forget) | Updated navigation to `设置`/`额度`; retains previous server & quota list on switch failure, credential warnings, confirmed forget cleanup; mirrored in `onboarding.test.tsx` step ③ | INV-003 |
| `wp08-vertical-slice.test.tsx` #4 (Detail & Diagnostics) | Merged into `额度` `table` view (`QuotaTableView` + `QuotaDetailSheet`); raw window duration / error code hidden unless `showDiagnosticFields` enabled; Go-masked visual/`aria-label`/`title` exact identity preserved | INV-009, INV-010, INV-011, INV-032 |
| `wp10-cap-workspace.test.tsx` #1–#6 (CAP Usage) | Range SegmentedControl + "更多" (`86400` vs `days:1` independent), cooldown-safe auto-load (new #6), monthly `includeSample=false` & zero `loadRequestsPage` & `noOverlap` `"—"`, exact `UInt64.max` HoverCard + virtual table, `setAccessMode` via `设置 › 连接` banner clearing old projections, exact `cancelOperation(epoch, opId)`, stale-epoch/seq drop, remount zero-load | INV-005, INV-006, INV-013–018, INV-033 |
| `wp15-chat-workspace.test.tsx` #1–#6 (AI Chat) | #1 create via empty-state pills → FTS search → rename → secondary-confirm delete; #2 `InferenceSetupCard` redacted hints + opaque `optionId` + `ModelPicker` + 7 effort tiers + zero auto-discovery; #3 snapshot replacement, static slice isolation, upward scroll protection, exact `stopGeneration`, attempts & `continuationAddedNothing`; #4 lossless library edit via `设置 › 记忆与技能` + ADR-006 lock/sr-only; #5 auto-bind + cross-server/key-rotation confirmations | INV-002, INV-019–025, INV-033 |
| `wp19-monitor-desktop.test.tsx` #1–#5 (Monitor & Desktop) | Split cleanly across `设置 › 监控`, `设置 › 桌面集成`, and `设置 › 高级与诊断`; added #5 covering all 6 backend deep-link targets + account-alias zero side effects (`monitor` + `sessionId` routes to Advanced) | INV-002, INV-027–033 |
| `chat-ime-and-slice.test.tsx` | IME guard asserted via `data-ime-composing` (`true`/`false`, zero visible `"IME："` text) + 4 composition branches intact; slice isolation tested via `dev/chat-spike-workbench.tsx`; 500-row virtualization (`<= 40` DOM nodes) added | INV-033, S6 |
| `offline-markdown.test.tsx` | Preserved GFM/KaTeX/Shiki/XSS/remote-image/unclosed-fence assertions; added `> 30` line collapse, word-wrap, and zero `<a>` external-link HoverCard checks | INV-024, ADR-006 |
| `visual-design-system.test.tsx` | Updated for 5-category DropdownMenu filter, `quotaDetailAccountId`, `ConnectionSheet`, skill `option` role, and card/table view parity | INV-009, INV-010 |

---

## 5. S1–S12 Completion Criteria Checklist

| # | Criterion | Status | Evidence |
|---|---|---|---|
| **S1** | `typecheck`, `test`, `build` exit `0` | **PASS** | All exit `0` (`26` test files / `172` tests passed) |
| **S2** | Security redlines zero hits | **PASS** | `git grep` on `frontend/src` (excl. `test/`, `bindings/`) = `0` hits |
| **S3** | `lint:design` (`0 / 0 / 0 / <= 40`) | **PASS** | `0 / 0 / 0 / 3`, exit `0` |
| **S4** | Text contrast `>= 4.5:1` light & dark | **PASS** | `src/test/design-tokens.test.ts` 46/46 PASS |
| **S5** | 4-entry navigation (`对话` default / `额度` / `用量` / `设置`) | **PASS** | `src/test/navigation-shell.test.tsx` 4/4 PASS |
| **S6** | Chat full-height frame (`#workspace-main` `overflow-hidden`, sole scroller) | **PARTIAL (Auto PASS / Manual Pending)** | `src/test/chat-layout.test.tsx` 2/2 PASS; manual WebView2 visual screenshots pending user GUI check |
| **S7** | 7 IME-safe global shortcuts | **PASS (Synthetic)** | `src/test/shortcuts.test.tsx` 10/10 PASS; WebView2 OS-level shortcut & Microsoft Pinyin IME check pending manual GUI pass |
| **S8** | All INV-002/003/009–033 assertions preserved | **PASS** | Migrated and passing in `pnpm --dir frontend test`; mapped in §4 |
| **S9** | Copy guard zero implementation jargon in default UI | **PASS** | `src/test/copy-guard.test.tsx` 9/9 PASS (`0` todo) |
| **S10** | Production `dist` contains zero preview/spike fixtures | **PASS** | `0` hits in `frontend/dist/assets/*.js` |
| **S11** | JS bundle delta `<= +15%` | **PASS** | `2,988,786 B` vs `2,884,374 B` (`+3.62%`) |
| **S12** | Approved backend additive APIs Go gates pass | **PASS** | Cloud `check-deps` (3 targets), `verify-fixtures` (5/5), `go test -race ./...` all exit `0` |

---

## 6. Audit Issue IDs & Deliberate Non-Goals

- **Completed**: `IA-01..06`, `COPY-01..03`, `VIS-01..09/11` (+ `VIS-10` monochrome placeholder brand mark), `LAYOUT-01..04`, `INT-01..06`, `MOTION-01..04`, `A11Y-01..04`, `PERF-01..03`, `CHAT-01..08/10..12/14..15/17..19/22..23/25..28` (+ `CHAT-16` ADR-011 & disabled hint), `SHELL-01..05`, `QUOTA-01..08`, `USAGE-01..08`, `ACC-01..03`, `CONN-01..06`, and documentation updates (H1/H2).
- **Explicit Non-Goals (Not Implemented per Plan)**: `CHAT-09` (reply version switcher), `CHAT-13` (external link host open), `CHAT-20` (message queue), `CHAT-21` (context usage ring), `CHAT-24` (pin/folder schema), `QUOTA-09` (quota capsule), image attachment backend (ADR-011 drafted only), HTML render preview (ADR-006 remains deferred), official logo, macOS/Android hosts, code signing/installer.

---

## 7. Unverified / Pending Manual Checks (INV-035 Honesty Statement)

1. **Manual Windows WebView2 GUI Inspection (H3)**: Automated isolated cold-start smoke confirmed `build/windows-amd64-redesign/CPA Quota.exe` launches cleanly with `stderr=0 B` and creates a main window handle, but **interactive GUI checks have NOT been run** and require user verification:
   - Window default size `1200×800`, resize to `800×540`, minimum size clamp at `720×520`;
   - `125%` and `150%` DPI scaling;
   - Light / Dark / System theme rendering, BrandMark SVG appearance, ECharts stacked area chart colors;
   - Microsoft Pinyin IME composition (`Enter` during composition must not send) and WebView2 shortcut interception (`Ctrl+K`, `Ctrl+N`, `Ctrl+Shift+M`, `Ctrl+[`, `Ctrl+,`, `Ctrl+/`, `Esc`);
   - Smooth real-WebView2 transcript stick-to-bottom scrolling and Toast presentation.
2. **R-Layer Live Server Verification**: No real CPA, CAP, OpenAI/Anthropic inference, web search, or QuotaMonitor v1 servers were exercised during this redesign verification.
3. **Phase B–E Dev-Preview Visual Screenshots**: Automated tests verified all layout and token invariants; manual multi-width browser screenshots (`docs/design-audit/screenshots/phase-*`) were not captured in this headless run.
