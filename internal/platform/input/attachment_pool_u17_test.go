package input

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/chat"
)

func createDirLinkOrJunction(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if err := os.Symlink(targetDir, linkPath); err == nil {
		return
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput()
		if err != nil {
			t.Fatalf("failed creating Windows NTFS junction %s -> %s: %v (%s)", linkPath, targetDir, err, string(out))
		}
		return
	}
	t.Fatalf("failed creating directory symlink %s -> %s", linkPath, targetDir)
}

func assertZeroPathLeakage(t *testing.T, err error, forbiddenTokens ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	msg := err.Error()
	if strings.ContainsAny(msg, `/\:`) {
		t.Fatalf("PATH LEAKAGE in error string: %q", msg)
	}
	lowerMsg := strings.ToLower(msg)
	for _, tok := range forbiddenTokens {
		if tok != "" && strings.Contains(lowerMsg, strings.ToLower(tok)) {
			t.Fatalf("PATH TOKEN LEAKAGE (%q) in error string: %q", tok, msg)
		}
	}
}

func TestU17PathGuardSymlinkJunctionEscapeAndZeroPathLeakage(t *testing.T) {
	base := t.TempDir()
	allowedDir := filepath.Join(base, "user-pictures")
	fakeDataDir := filepath.Join(base, "CPAQuotaMyGo", "Chat")
	fakeVaultDir := filepath.Join(base, "Config", "CPAQuota.vault")
	fakeHome := filepath.Join(base, "Home")
	fakeSSH := filepath.Join(fakeHome, ".ssh")
	fakeAWS := filepath.Join(fakeHome, ".aws")
	fakeGnuPG := filepath.Join(fakeHome, ".gnupg")

	for _, d := range []string{allowedDir, fakeDataDir, fakeVaultDir, fakeSSH, fakeAWS, fakeGnuPG} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}

	// Write realistic sensitive files & one valid image file.
	validFile := filepath.Join(allowedDir, "photo.png")
	chatDB := filepath.Join(fakeDataDir, "chat.db")
	vaultKey := filepath.Join(fakeVaultDir, "master.key")
	sshKey := filepath.Join(fakeSSH, "id_ed25519")
	awsCreds := filepath.Join(fakeAWS, "credentials")
	gpgRing := filepath.Join(fakeGnuPG, "secring.gpg")

	for p, content := range map[string]string{
		validFile: "PNG_BYTES_OK",
		chatDB:    "SQLITE_CHAT_SECRET",
		vaultKey:  "VAULT_MASTER_DEK",
		sshKey:    "PRIVATE_SSH_KEY",
		awsCreds:  "AWS_SECRET_ACCESS_KEY",
		gpgRing:   "GPG_SECRET_RING",
	} {
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	blacklisted := []string{fakeDataDir, fakeVaultDir, fakeSSH, fakeAWS, fakeGnuPG}
	forbiddenTokens := []string{
		filepath.Base(base), "CPAQuota.vault", "master.key", "chat.db",
		".ssh", "id_ed25519", ".aws", "credentials", ".gnupg", "secring.gpg",
	}

	// 1. Valid normal file passes both ValidateAttachmentSourcePath and OpenValidatedAttachmentFile.
	resolved, err := ValidateAttachmentSourcePath(validFile, blacklisted)
	if err != nil || resolved == "" {
		t.Fatalf("expected valid file accepted, got resolved=%q err=%v", resolved, err)
	}
	f, info, err := OpenValidatedAttachmentFile(validFile, blacklisted)
	if err != nil || info == nil || !info.Mode().IsRegular() {
		t.Fatalf("OpenValidatedAttachmentFile rejected valid file: %v", err)
	}
	_ = f.Close()

	// 2. Direct paths & relative-traversal paths into every sensitive blacklisted root MUST fail before reading bytes.
	for _, blockedTarget := range []string{
		chatDB,
		vaultKey,
		sshKey,
		awsCreds,
		gpgRing,
		filepath.Join(allowedDir, "..", "Config", "CPAQuota.vault", "master.key"),
		filepath.Join(allowedDir, "..", "CPAQuotaMyGo", "Chat", "chat.db"),
	} {
		if _, err := ValidateAttachmentSourcePath(blockedTarget, blacklisted); !errors.Is(err, ErrAttachmentPathBlocked) {
			t.Fatalf("expected ErrAttachmentPathBlocked for %s, got %v", blockedTarget, err)
		} else {
			assertZeroPathLeakage(t, err, forbiddenTokens...)
		}
		if f, _, err := OpenValidatedAttachmentFile(blockedTarget, blacklisted); !errors.Is(err, ErrAttachmentPathBlocked) || f != nil {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("OpenValidatedAttachmentFile failed to block %s: %v", blockedTarget, err)
		} else {
			assertZeroPathLeakage(t, err, forbiddenTokens...)
		}
	}

	// 3. Real directory junctions / symlinks inside allowedDir pointing to Vault, ~/.ssh, and DataDir (chat.db)!
	junctionTargets := map[string]struct {
		targetDir string
		leafFile  string
	}{
		"link-to-vault":   {fakeVaultDir, "master.key"},
		"link-to-ssh":     {fakeSSH, "id_ed25519"},
		"link-to-datadir": {fakeDataDir, "chat.db"},
		"link-to-aws":     {fakeAWS, "credentials"},
		"link-to-gnupg":   {fakeGnuPG, "secring.gpg"},
	}
	for name, spec := range junctionTargets {
		linkDir := filepath.Join(allowedDir, name)
		createDirLinkOrJunction(t, linkDir, spec.targetDir)
		t.Cleanup(func() { _ = os.Remove(linkDir) })

		escapedFile := filepath.Join(linkDir, spec.leafFile)
		if _, err := ValidateAttachmentSourcePath(escapedFile, blacklisted); !errors.Is(err, ErrAttachmentPathBlocked) {
			t.Fatalf("JUNCTION/SYMLINK ESCAPE NOT BLOCKED (%s): got err=%v", name, err)
		} else {
			assertZeroPathLeakage(t, err, append(forbiddenTokens, name)...)
		}
		if f, _, err := OpenValidatedAttachmentFile(escapedFile, blacklisted); !errors.Is(err, ErrAttachmentPathBlocked) || f != nil {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("OpenValidatedAttachmentFile permitted junction escape (%s): %v", name, err)
		}
	}

	// 4. Direct file symlinks (runs whenever OS/privilege permits os.Symlink on files).
	fileSymlink := filepath.Join(allowedDir, "innocent-avatar.png")
	if symErr := os.Symlink(vaultKey, fileSymlink); symErr == nil {
		if _, err := ValidateAttachmentSourcePath(fileSymlink, blacklisted); !errors.Is(err, ErrAttachmentPathBlocked) {
			t.Fatalf("FILE SYMLINK ESCAPE NOT BLOCKED: got %v", err)
		} else {
			assertZeroPathLeakage(t, err, append(forbiddenTokens, "innocent-avatar")...)
		}
	}

	// 5. Device nodes, named pipes, UNC shares, reserved device filenames, and ADS.
	devicePaths := []string{
		"",
		"relative/photo.png",
		validFile + "\x00.png",
		filepath.Join(allowedDir, "CON.png"),
		filepath.Join(allowedDir, "NUL.jpg"),
		filepath.Join(allowedDir, "COM1.webp"),
		filepath.Join(allowedDir, "LPT1"),
	}
	if runtime.GOOS == "windows" {
		devicePaths = append(devicePaths,
			`\\.\NUL`,
			`\\.\PhysicalDrive0`,
			`\\.\pipe\cpa-test-pipe`,
			`\\?\GLOBALROOT\Device\HarddiskVolume1`,
			`\\127.0.0.1\c$\secret.png`,
			validFile+":Zone.Identifier",
		)
	} else {
		devicePaths = append(devicePaths, "/dev/null", "/dev/zero")
	}
	for _, dp := range devicePaths {
		if _, err := ValidateAttachmentSourcePath(dp, blacklisted); !errors.Is(err, ErrAttachmentPathBlocked) {
			t.Fatalf("expected ErrAttachmentPathBlocked for device/special path %q, got %v", dp, err)
		} else {
			assertZeroPathLeakage(t, err, forbiddenTokens...)
		}
	}

	// Directory itself is not a regular file.
	if _, err := ValidateAttachmentSourcePath(allowedDir, blacklisted); err == nil {
		t.Fatal("directory wrongly accepted as regular file")
	} else {
		assertZeroPathLeakage(t, err, forbiddenTokens...)
	}
}

func TestU17AttachmentPool64MiBCapPinnedQueue10MinSurvivalAndImmediateZeroing(t *testing.T) {
	now := time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)
	var evictedCallbacks [][]string
	pool := NewAttachmentPool(AttachmentPoolOptions{
		Now:      func() time.Time { return now },
		MaxBytes: MaxAttachmentPoolBytes, // 64 MiB
		TTL:      2 * time.Minute,
		OnEvicted: func(ids []string) {
			evictedCallbacks = append(evictedCallbacks, ids)
		},
	})

	const owner uintptr = 0xCAFE
	const epoch = "epoch-1"

	makeNonZeroBuf := func(size int, fill byte) []byte {
		b := make([]byte, size)
		for i := range b {
			b[i] = fill
		}
		return b
	}
	assertAllZero := func(t *testing.T, label string, slice []byte) {
		t.Helper()
		for i, b := range slice {
			if b != 0 {
				t.Fatalf("%s buffer was NOT zeroed at byte %d (got 0x%02x)", label, i, b)
			}
		}
	}

	// 1. Stage a queued message attachment (8 MiB) and pin it as pinned_queued.
	queuedLease, _, err := pool.Stage(StageAttachmentRequest{
		Owner:          owner,
		WinGen:         1,
		DraftID:        "draft-q1",
		ConversationID: "conv-1",
		Epoch:          epoch,
		JPEG:           makeNonZeroBuf(8<<20, 0xAA),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.PinQueuedAttachments(owner, []string{queuedLease.HandleID}, true); err != nil {
		t.Fatal(err)
	}
	if !pool.IsPinned(queuedLease.HandleID) {
		t.Fatal("expected handle marked pinned_queued")
	}

	// Stage an unpinned draft attachment (24 MiB) and capture its internal backing slice.
	unpinned1, _, err := pool.Stage(StageAttachmentRequest{
		Owner:          owner,
		WinGen:         1,
		DraftID:        "draft-u1",
		ConversationID: "conv-1",
		Epoch:          epoch,
		JPEG:           makeNonZeroBuf(24<<20, 0xBB),
	})
	if err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	unpinned1Backing := pool.entries[unpinned1.HandleID].jpeg
	pool.mu.Unlock()

	// Stage a second unpinned draft (24 MiB -> total 56 MiB <= 64 MiB: no eviction yet).
	unpinned2, evicted, err := pool.Stage(StageAttachmentRequest{
		Owner:          owner,
		WinGen:         1,
		DraftID:        "draft-u2",
		ConversationID: "conv-1",
		Epoch:          epoch,
		JPEG:           makeNonZeroBuf(24<<20, 0xCC),
	})
	if err != nil || len(evicted) != 0 {
		t.Fatalf("unexpected eviction at 56 MiB: err=%v evicted=%v", err, evicted)
	}

	// Stage a third unpinned draft (20 MiB -> 56 + 20 = 76 MiB > 64 MiB):
	// MUST LRU-evict oldest unpinned draft (unpinned1), zero its bytes, notify OnEvicted,
	// and NEVER evict queuedLease!
	unpinned3, evicted, err := pool.Stage(StageAttachmentRequest{
		Owner:          owner,
		WinGen:         1,
		DraftID:        "draft-u3",
		ConversationID: "conv-1",
		Epoch:          epoch,
		JPEG:           makeNonZeroBuf(20<<20, 0xDD),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(evicted) != 1 || evicted[0] != unpinned1.HandleID || len(evictedCallbacks) != 1 {
		t.Fatalf("expected LRU eviction of unpinned1 (%s), got %v", unpinned1.HandleID, evicted)
	}
	assertAllZero(t, "LRU-evicted unpinned1", unpinned1Backing)
	if !pool.HasHandle(queuedLease.HandleID) || pool.TotalBytes() != (8+24+20)<<20 {
		t.Fatalf("unexpected pool state after LRU eviction: hasQueued=%v totalBytes=%d", pool.HasHandle(queuedLease.HandleID), pool.TotalBytes())
	}

	// 2. Advance virtual clock by 15 MINUTES (> 10m!) — unpinned2 & unpinned3 expire,
	// while pinned_queued handle MUST survive completely intact!
	now = now.Add(15 * time.Minute)

	// Attempting to Send an expired unpinned handle MUST fail explicitly (never silently dropping image!).
	commitCalled := false
	if err := pool.With(owner)("conv-1", epoch, []string{unpinned2.HandleID}, func([][]byte) error {
		commitCalled = true
		return nil
	}); !errors.Is(err, chat.ErrInput) || commitCalled {
		t.Fatalf("expired attachment handle did not explicitly block Send: err=%v commitCalled=%v", err, commitCalled)
	}
	if err := pool.With(owner)("conv-1", epoch, []string{"missing-handle-id"}, func([][]byte) error {
		commitCalled = true
		return nil
	}); !errors.Is(err, chat.ErrInput) || commitCalled {
		t.Fatalf("missing attachment handle did not explicitly block Send: err=%v", err)
	}
	_ = unpinned3

	// Meanwhile, queuedLease (pinned_queued) succeeds single-use consumption after 15 minutes
	// AND zeroes its internal pool backing slice immediately on commit!
	pool.mu.Lock()
	queuedBacking := pool.entries[queuedLease.HandleID].jpeg
	pool.mu.Unlock()

	var committedPayload []byte
	if err := pool.With(owner)("conv-1", epoch, []string{queuedLease.HandleID}, func(imgs [][]byte) error {
		if len(imgs) != 1 || len(imgs[0]) != 8<<20 || !bytes.Equal(imgs[0][:4], []byte{0xAA, 0xAA, 0xAA, 0xAA}) {
			t.Fatalf("corrupted image payload delivered to commit")
		}
		committedPayload = imgs[0]
		return nil
	}); err != nil {
		t.Fatalf("pinned_queued handle failed consumption after 15m virtual clock: %v", err)
	}
	// Pool backing slice MUST be 100% zeroed while committedPayload clone remains intact for in-flight wire encoding!
	assertAllZero(t, "consumed queuedBacking", queuedBacking)
	if committedPayload[0] != 0xAA {
		t.Fatal("zeroing pool buffer corrupted cloned commit payload")
	}
	// Replay of consumed handle MUST fail explicitly!
	if err := pool.With(owner)("conv-1", epoch, []string{queuedLease.HandleID}, func([][]byte) error { return nil }); !errors.Is(err, chat.ErrInput) {
		t.Fatalf("single-use handle permitted replay: %v", err)
	}

	// 3. Unpinning a queued attachment (pinned=false) and closing window (InvalidateOwner) immediately zeroize RAM!
	q2, _, err := pool.Stage(StageAttachmentRequest{
		Owner:          owner,
		ConversationID: "conv-1",
		Epoch:          epoch,
		JPEG:           makeNonZeroBuf(1024, 0xEE),
		PinnedQueued:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	q3, _, err := pool.Stage(StageAttachmentRequest{
		Owner:          owner,
		ConversationID: "conv-1",
		Epoch:          epoch,
		JPEG:           makeNonZeroBuf(1024, 0xFF),
		PinnedQueued:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	q2Backing := pool.entries[q2.HandleID].jpeg
	q3Backing := pool.entries[q3.HandleID].jpeg
	pool.mu.Unlock()

	if err := pool.PinQueuedAttachments(owner, []string{q2.HandleID}, false); err != nil {
		t.Fatal(err)
	}
	assertAllZero(t, "unpinned q2Backing", q2Backing)
	if pool.HasHandle(q2.HandleID) {
		t.Fatal("unpinned queued handle remained in pool")
	}

	pool.InvalidateOwner(owner)
	assertAllZero(t, "window-closed q3Backing", q3Backing)
	if pool.TotalBytes() != 0 {
		t.Fatalf("expected 0 total bytes after InvalidateOwner, got %d", pool.TotalBytes())
	}
}
