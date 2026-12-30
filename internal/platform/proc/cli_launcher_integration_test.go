package proc_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/gateway/cli_launcher"
	"cpa-quota-mygo/internal/platform/proc"
)

// End-to-end integration between Core cli_launcher and OS-native proc.Supervisor:
// verifies real process launch, real NTFS junction / Unix symlink for user skills,
// zero argv secret leak, zero mutation of real user home files, and KillTree cleanup.
func TestCLILauncherWithRealProcessSupervisor(t *testing.T) {
	sup := proc.NewSupervisor()
	launcher, err := cli_launcher.New(sup)
	if err != nil {
		t.Fatalf("cli_launcher.New: %v", err)
	}

	root := t.TempDir()
	fakeHome := filepath.Join(root, "home")
	sessionBase := filepath.Join(root, "sessions")

	userSkills := filepath.Join(fakeHome, ".codex", "skills")
	if err := os.MkdirAll(userSkills, 0o700); err != nil {
		t.Fatalf("mkdir skills: %v", err)
	}
	skillFile := filepath.Join(userSkills, "check.md")
	if err := os.WriteFile(skillFile, []byte("keep-intact"), 0o600); err != nil {
		t.Fatalf("write skillFile: %v", err)
	}
	realConfig := filepath.Join(fakeHome, ".codex", "config.toml")
	if err := os.WriteFile(realConfig, []byte("unchanged = true\n"), 0o600); err != nil {
		t.Fatalf("write realConfig: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	var stdout bytes.Buffer
	const secret = "cpa_vk_e2e_secret_987654"
	sess, err := launcher.Launch(context.Background(), cli_launcher.LaunchRequest{
		Tool:           cli_launcher.ToolCodex,
		Command:        exe,
		Args:           []string{"-test.run=^TestProcHelperProcess$"},
		Scope:          "e2e",
		VirtualKey:     secret,
		UserHomeDir:    fakeHome,
		SessionBaseDir: sessionBase,
		ExtraEnv:       map[string]string{"CPA_PROC_TEST_HELPER": "sleep"},
		Stdout:         &stdout,
	})
	if err != nil {
		t.Fatalf("Launch failed: %v", err)
	}

	// Verify skill is visible through real OS junction/symlink inside isolated CODEX_HOME.
	linkedSkill := filepath.Join(sess.SessionDir, "codex-home", "skills", "check.md")
	gotSkill, err := os.ReadFile(linkedSkill)
	if err != nil || string(gotSkill) != "keep-intact" {
		_ = sess.KillTree()
		t.Fatalf("expected readable linked skill at %s, got (%q, %v)", linkedSkill, string(gotSkill), err)
	}

	// Verify zero secrets in argv.
	for _, a := range sess.Spec.Args {
		if strings.Contains(a, secret) {
			_ = sess.KillTree()
			t.Fatalf("secret leaked in argv: %v", sess.Spec.Args)
		}
	}

	// Kill process tree & clean up isolated session directory.
	if err := sess.KillTree(); err != nil {
		t.Fatalf("sess.KillTree failed: %v", err)
	}
	if _, err := os.Lstat(sess.SessionDir); !os.IsNotExist(err) {
		t.Fatalf("sessionDir should be cleaned up, lstat err=%v", err)
	}

	// Verify real user home files were 100% untouched after junction removal.
	if raw, err := os.ReadFile(skillFile); err != nil || string(raw) != "keep-intact" {
		t.Fatalf("real user skill file damaged: (%q, %v)", string(raw), err)
	}
	if raw, err := os.ReadFile(realConfig); err != nil || string(raw) != "unchanged = true\n" {
		t.Fatalf("real user config.toml damaged: (%q, %v)", string(raw), err)
	}
}
