package proc

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

func TestProcHelperProcess(t *testing.T) {
	mode := os.Getenv("CPA_PROC_TEST_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "exit0":
		os.Exit(0)
	case "sleep":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "tree":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "exe err: %v\n", err)
			os.Exit(2)
		}
		sup := NewSupervisor()
		// Start grandchild directly via standard os/exec semantics by reusing this binary
		// without creating a nested breakaway so it stays inside the parent's Job / PGID.
		gcAttr := &os.ProcAttr{
			Env:   append(os.Environ(), "CPA_PROC_TEST_HELPER=sleep"),
			Files: []*os.File{nil, nil, nil},
		}
		gc, err := os.StartProcess(exe, []string{exe, "-test.run=^TestProcHelperProcess$"}, gcAttr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "spawn grandchild err: %v\n", err)
			os.Exit(3)
		}
		_ = sup
		fmt.Printf("GRANDCHILD_PID=%d\n", gc.Pid)
		_ = os.Stdout.Sync()
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
}

func TestCreateDirLinkAndSafeRemovePreservesTarget(t *testing.T) {
	sup := NewSupervisor()
	root := t.TempDir()

	userSkills := filepath.Join(root, "user-home", ".codex", "skills")
	if err := os.MkdirAll(userSkills, 0o700); err != nil {
		t.Fatalf("mkdir skills: %v", err)
	}
	sentinelPath := filepath.Join(userSkills, "skill.md")
	const sentinelContent = "# Do not delete user skills\n"
	if err := os.WriteFile(sentinelPath, []byte(sentinelContent), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	sessionDir := filepath.Join(root, "session-01")
	linkPath := filepath.Join(sessionDir, "codex-home", "skills")
	if err := sup.CreateDirLink(linkPath, userSkills); err != nil {
		t.Fatalf("CreateDirLink failed: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(linkPath, "skill.md"))
	if err != nil {
		t.Fatalf("read via directory link failed: %v", err)
	}
	if string(got) != sentinelContent {
		t.Fatalf("read via link = %q, want %q", string(got), sentinelContent)
	}

	// SafeRemoveDir must remove ONLY the sessionDir & link, NEVER touching userSkills.
	if err := SafeRemoveDir(sessionDir); err != nil {
		t.Fatalf("SafeRemoveDir failed: %v", err)
	}
	if _, err := os.Lstat(sessionDir); !os.IsNotExist(err) {
		t.Fatalf("sessionDir should be removed, lstat err=%v", err)
	}
	stillThere, err := os.ReadFile(sentinelPath)
	if err != nil || string(stillThere) != sentinelContent {
		t.Fatalf("target user skill file was damaged: content=%q err=%v", string(stillThere), err)
	}

	// Validation: non-existent target and file target must fail.
	if err := sup.CreateDirLink(filepath.Join(root, "bad-missing"), filepath.Join(root, "no-such-dir")); err == nil {
		t.Fatalf("expected error for missing target directory")
	}
	if err := sup.CreateDirLink(filepath.Join(root, "bad-file"), sentinelPath); err == nil {
		t.Fatalf("expected error when target is a regular file")
	}
}

func TestSweepOrphanWorkdirsCleansDeadPIDAndPreservesLiveAndTargets(t *testing.T) {
	sup := NewSupervisor()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}

	// Obtain a genuinely dead PID by spawning a short-lived helper child and waiting for exit.
	shortChild, err := sup.Start(context.Background(), ports.ManagedProcessSpec{
		Command: exe,
		Args:    []string{"-test.run=^TestProcHelperProcess$"},
		Env:     append(os.Environ(), "CPA_PROC_TEST_HELPER=exit0"),
	})
	if err != nil {
		t.Fatalf("start exit0 helper: %v", err)
	}
	deadPID := shortChild.PID()
	if err := shortChild.Wait(); err != nil {
		t.Fatalf("exit0 helper wait failed: %v", err)
	}
	// Wait briefly for OS PID table to release handle if needed.
	deadline := time.Now().Add(2 * time.Second)
	for isProcessAlive(deadPID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if isProcessAlive(deadPID) {
		t.Fatalf("expected exited helper pid %d to be reported dead", deadPID)
	}

	root := t.TempDir()
	baseDir := filepath.Join(root, "sessions")
	userPlugins := filepath.Join(root, "real-user-plugins")
	if err := os.MkdirAll(userPlugins, 0o700); err != nil {
		t.Fatalf("mkdir userPlugins: %v", err)
	}
	pluginFile := filepath.Join(userPlugins, "plugin.json")
	if err := os.WriteFile(pluginFile, []byte(`{"keep":true}`), 0o600); err != nil {
		t.Fatalf("write pluginFile: %v", err)
	}

	orphanDir := filepath.Join(baseDir, "cpa-orphan-dead")
	liveDir := filepath.Join(baseDir, "cpa-live-self")
	unmarkedDir := filepath.Join(baseDir, "user-unmarked")
	for _, d := range []string{orphanDir, liveDir, unmarkedDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	if err := WriteOwnerPID(orphanDir, deadPID); err != nil {
		t.Fatalf("WriteOwnerPID orphan: %v", err)
	}
	if err := sup.CreateDirLink(filepath.Join(orphanDir, "plugins"), userPlugins); err != nil {
		t.Fatalf("CreateDirLink inside orphanDir: %v", err)
	}
	if err := WriteOwnerPID(liveDir, os.Getpid()); err != nil {
		t.Fatalf("WriteOwnerPID live: %v", err)
	}

	swept, err := sup.SweepOrphanWorkdirs(baseDir)
	if err != nil {
		t.Fatalf("SweepOrphanWorkdirs failed: %v", err)
	}
	if swept != 1 {
		t.Fatalf("swept = %d, want 1", swept)
	}
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("orphanDir should have been swept, stat err=%v", err)
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("liveDir must be preserved: %v", err)
	}
	if _, err := os.Stat(unmarkedDir); err != nil {
		t.Fatalf("unmarkedDir must be preserved: %v", err)
	}
	if _, err := os.Stat(pluginFile); err != nil {
		t.Fatalf("real user plugin file linked from orphanDir must remain untouched: %v", err)
	}
}

func TestStartAndKillTreeReapsChildAndGrandchild(t *testing.T) {
	sup := NewSupervisor()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	defer pr.Close()

	mp, err := sup.Start(context.Background(), ports.ManagedProcessSpec{
		Command: exe,
		Args:    []string{"-test.run=^TestProcHelperProcess$"},
		Env:     append(os.Environ(), "CPA_PROC_TEST_HELPER=tree"),
		Stdout:  pw,
	})
	_ = pw.Close()
	if err != nil {
		t.Fatalf("Start tree helper failed: %v", err)
	}

	childPID := mp.PID()
	var grandchildPID int
	scanner := bufio.NewScanner(pr)
	lineCh := make(chan string, 1)
	go func() {
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "GRANDCHILD_PID=") {
				lineCh <- line
				return
			}
		}
		close(lineCh)
	}()

	select {
	case line, ok := <-lineCh:
		if !ok {
			_ = mp.KillTree()
			t.Fatalf("helper exited before printing GRANDCHILD_PID")
		}
		gcStr := strings.TrimPrefix(line, "GRANDCHILD_PID=")
		grandchildPID, err = strconv.Atoi(strings.TrimSpace(gcStr))
		if err != nil || grandchildPID <= 0 {
			_ = mp.KillTree()
			t.Fatalf("invalid GRANDCHILD_PID line %q: %v", line, err)
		}
	case <-time.After(10 * time.Second):
		_ = mp.KillTree()
		t.Fatalf("timed out waiting for helper to print GRANDCHILD_PID")
	}

	if !isProcessAlive(childPID) {
		t.Fatalf("expected child pid %d alive before KillTree", childPID)
	}
	if !isProcessAlive(grandchildPID) {
		t.Fatalf("expected grandchild pid %d alive before KillTree", grandchildPID)
	}

	if err := mp.KillTree(); err != nil {
		t.Fatalf("KillTree failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for (isProcessAlive(childPID) || isProcessAlive(grandchildPID)) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if isProcessAlive(childPID) {
		t.Fatalf("child pid %d survived KillTree", childPID)
	}
	if isProcessAlive(grandchildPID) {
		t.Fatalf("grandchild pid %d survived KillTree", grandchildPID)
	}
}
