# CPA Quota 0.2.0 Release & Packaging Guide

**English** | [简体中文](../RELEASE.md) · [Back to README](../../README.md)

This document covers the Windows `amd64` release artifacts for `0.2.0`, including reproducible packaging, SHA-256 checksum verification, installer vs. portable data layout, code-signing hooks, update policy, and safe database rollback procedures.

## 1. Release Artifacts & Verification

Run the release script from the repository root on Windows to build and verify all `windows/amd64` distribution artifacts:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\release\build-release.ps1
```

Upon successful completion, `build\release\` contains:

| File | Description |
| --- | --- |
| `cpa-quota-setup-0.2.0-amd64.exe` | Per-user NSIS installer (does not require Administrator privileges) |
| `CPA-Quota-0.2.0-portable-amd64.zip` | Portable `.zip` bundle containing `CPA Quota.exe`, preview sandbox assets, and `PORTABLE.md` |
| `SHA256SUMS.txt` | SHA-256 checksum manifest for both release archives |

`build-release.ps1` verifies the preview sandbox runtime assets up front, compiles with `CGO_ENABLED=0`, writes `SHA256SUMS.txt`, and immediately re-verifies every entry via `Get-FileHash`. Do not distribute partial outputs if the script exits non-zero.

### Checksum Verification Commands

From `build\release\` in Git Bash / WSL / MSYS:

```bash
sha256sum -c SHA256SUMS.txt
```

From Windows PowerShell:

```powershell
Get-Content .\SHA256SUMS.txt | ForEach-Object {
  $expected, $name = $_ -split '\s{2}', 2
  $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath ".\$name").Hash.ToLowerInvariant()
  if ($actual -ne $expected) { throw "$name SHA-256 mismatch" }
}
```

## 2. Installer vs. Portable Edition

### Per-User Installer

`cpa-quota-setup-0.2.0-amd64.exe` installs per user without UAC elevation into:

```text
%LOCALAPPDATA%\Programs\CPA Quota
```

It creates a Start Menu shortcut and registers an uninstaller under **Windows Settings › Apps**. Uninstalling removes only the application binaries and shortcuts—**it never deletes your user data or stored credentials**.

### Portable Archive

Extract `CPA-Quota-0.2.0-portable-amd64.zip` to any standard user-writable folder and run `CPA Quota.exe` directly. It registers no uninstaller entry or Start Menu shortcuts; deleting the extracted folder removes only the application binaries.

### Shared User Data Directory

The installer and portable editions are **not** isolated sandboxes. Under the same Windows user account, both editions share the exact same private configuration, vault, and database paths:

- `%APPDATA%\CPAQuota.ui.json`: UI theme and workbench layout preferences
- `%APPDATA%\CPAQuota.vault`: Windows DPAPI-encrypted credential vault (management keys, dialogue inference keys, and web search keys)
- `%APPDATA%\CPAQuota.connection.json`: Legacy single-node connection preferences (retained for compatibility after idempotent migration into `chat.db` `control_nodes`)
- `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\`: Dual SQLite WAL databases (`chat.db` Schema v5 for conversations/control plane and `telemetry.db` for usage/encrypted recordings), attachments, and loopback gateway state

Switching between the installer and portable editions therefore preserves all data automatically. **Before backing up, migrating, uninstalling, or rolling back databases, always right-click the system tray icon and select `退出 CPA Quota` to exit completely**: when the system tray is active, closing the main window only releases the WebView2 UI process into low-memory tray residency rather than terminating the background process.

## 3. Code Signing & Auto-Update Policy

### Code Signing Hook

Default open-source builds are **unsigned**. No certificates, private keys, passwords, or signing tokens are stored in this repository.

`mygo.config.ts` includes a commented `windows.signCommand` integration hook. To sign artifacts on a controlled release machine:

1. Prepare `signtool` and your local signing certificate / hardware token on the build host.
2. Set the `CPA_QUOTA_WINDOWS_SIGN_COMMAND` environment variable (`mygo` substitutes `%1` with the target file path):

   ```powershell
   $env:CPA_QUOTA_WINDOWS_SIGN_COMMAND = 'signtool sign /fd sha256 /tr http://timestamp.digicert.com /td sha256 /a %1'
   ```

3. Uncomment `signCommand` locally in `mygo.config.ts` and run `build-release.ps1`.

Never commit certificate paths, passwords, tokens, or hardware PINs to version control.

### Auto-Update Status

Network auto-update is **disabled**: `mygo.config.ts` configures no remote `updates` feed, and the application performs zero background update polling or silent binary downloads. Upgrades are installed manually by downloading a new release package.

## 4. Database Upgrade Backups & Safe Rollback

When upgrading `chat.db` from an earlier schema generation (such as v1), the application automatically creates a timestamped backup in `%LOCALAPPDATA%\CPAQuotaMyGo\Chat\` prior to running migrations:

```text
chat.db.v1-backup-<UTC-timestamp>.db
```

Because older binaries treat newer schema versions as unsupported future formats and refuse to open them, rolling back to a pre-upgrade binary requires restoring the matching backup database:

1. Right-click the system tray icon and choose `退出 CPA Quota`, then confirm in Task Manager that no `CPA Quota.exe` process remains running.
2. If using the installed edition, uninstall the newer version via **Windows Settings › Apps** (your user data remains intact).
3. Restore the previous application executable.
4. Open `%LOCALAPPDATA%\CPAQuotaMyGo\Chat`.
5. **Move** the current `chat.db` (along with `chat.db-wal`, `chat.db-shm`, and `chat.db-journal` if present) to a safe backup folder outside the data directory. Do **not** delete them—they hold any conversations or settings created after the upgrade.
6. **Copy** the desired `chat.db.v1-backup-*.db` file to `chat.db` in the same directory (keep the original `.v1-backup-*.db` file untouched).
7. Launch the older executable and verify that your historical conversations open normally.

Note: Conversations created after the schema upgrade exist only in the newer database files moved in Step 5 and will not appear in the rolled-back database unless you upgrade again and restore those files.

## 5. Scope & Platform Boundaries

In accordance with our honest verification policy (`INV-035`), the following boundaries apply to `0.2.0`:

- **Artifact Preview Sandbox Gate**: The isolated out-of-process HTML / SVG / Mermaid preview sandbox (`--cpa-preview-helper`) is enabled on physically verified platforms (`windows/amd64` and `linux/amd64`). On targets where the physical escape matrix has not yet been executed (such as `windows/arm64`), `Supported() == false` keeps live rendering disabled and degrades cleanly to source view.
- **Prebuilt Release Scope**: `scripts\release\build-release.ps1` packages installers and portable archives exclusively for `windows/amd64` (physically verified). Although `darwin/*`, `windows/arm64`, and `linux/arm64` pass `CGO_ENABLED=0` cross-compilation and static boundary checks, prebuilt installers for those targets are deferred until physical hardware QA is completed.
- **No Widgets, Push Notifications, or Silent Auto-Updates**: Desktop widgets and remote push services are out of scope; silent network auto-updates remain off, and default builds are unsigned.
