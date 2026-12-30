package cli_launcher

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

type fakeManagedProcess struct {
	pid        int
	killedTree bool
	waited     bool
}

func (p *fakeManagedProcess) PID() int                        { return p.pid }
func (p *fakeManagedProcess) Wait() error                     { p.waited = true; return nil }
func (p *fakeManagedProcess) Terminate(time.Duration) error   { p.killedTree = true; return nil }
func (p *fakeManagedProcess) KillTree() error                 { p.killedTree = true; return nil }

type linkedPair struct {
	link   string
	target string
}

type fakeSupervisor struct {
	lastSpec   ports.ManagedProcessSpec
	lastProc   *fakeManagedProcess
	links      []linkedPair
	alivePIDs  map[int]bool
	nextPID    int
}

func newFakeSupervisor() *fakeSupervisor {
	return &fakeSupervisor{
		alivePIDs: map[int]bool{os.Getpid(): true},
		nextPID:   42000,
	}
}

func (f *fakeSupervisor) Start(_ context.Context, spec ports.ManagedProcessSpec) (ports.ManagedProcess, error) {
	f.lastSpec = spec
	f.nextPID++
	p := &fakeManagedProcess{pid: f.nextPID}
	f.lastProc = p
	return p, nil
}

func (f *fakeSupervisor) CreateDirLink(linkPath, targetPath string) error {
	f.links = append(f.links, linkedPair{link: linkPath, target: targetPath})
	// Record link stub file inside isolated temp dir so tests can assert Cleanup does not touch targetPath.
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o700); err != nil {
		return err
	}
	return os.WriteFile(linkPath, []byte("LINK->"+targetPath), 0o600)
}

func (f *fakeSupervisor) SweepOrphanWorkdirs(baseDir string) (int, error) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	swept := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(baseDir, e.Name())
		raw, err := os.ReadFile(filepath.Join(dir, OwnerPIDFileName))
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || pid <= 0 || f.alivePIDs[pid] {
			continue
		}
		if err := safeRemoveDir(dir); err == nil {
			swept++
		}
	}
	return swept, nil
}

func envToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			m[kv[:idx]] = kv[idx+1:]
		}
	}
	return m
}

func TestZeroSecretInArgsAndZeroPollutionOfUserHomeConfigs(t *testing.T) {
	root := t.TempDir()
	fakeHome := filepath.Join(root, "home")
	sessionBase := filepath.Join(root, "sessions")

	// Seed realistic user dotfiles and skills/plugins directories.
	codexConfig := filepath.Join(fakeHome, ".codex", "config.toml")
	codexSkill := filepath.Join(fakeHome, ".codex", "skills", "refactor.md")
	claudeSettings := filepath.Join(fakeHome, ".claude", "settings.json")
	claudePlugin := filepath.Join(fakeHome, ".claude", "plugins", "myplugin.json")
	for path, content := range map[string]string{
		codexConfig:    "model = \"o3\"\n[auth]\ntoken = \"real-user-untouched\"\n",
		codexSkill:     "# user codex skill\n",
		claudeSettings: `{"theme":"dark","apiBase":"https://api.anthropic.com"}`,
		claudePlugin:   `{"name":"demo-plugin"}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	hashFile := func(p string) [32]byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		return sha256.Sum256(b)
	}
	origHashes := map[string][32]byte{
		codexConfig:    hashFile(codexConfig),
		codexSkill:     hashFile(codexSkill),
		claudeSettings: hashFile(claudeSettings),
		claudePlugin:   hashFile(claudePlugin),
	}

	const secretKey = "cpa_vk_live_TOPSECRET_99887766"
	sup := newFakeSupervisor()
	launcher, err := New(sup)
	if err != nil {
		t.Fatalf("New launcher failed: %v", err)
	}

	cases := []struct {
		tool       ToolKind
		args       []string
		wantEnvKey string
		wantURLKey string
		wantCmd    string
		wantArgs   []string
	}{
		{
			tool:       ToolCodex,
			args:       []string{"--model", "gpt-5", "fix tests"},
			wantEnvKey: "OPENAI_API_KEY",
			wantURLKey: "OPENAI_BASE_URL",
			wantCmd:    "codex",
			wantArgs:   []string{"--model", "gpt-5", "fix tests"},
		},
		{
			tool:       ToolClaude,
			args:       []string{"-p", "summarize"},
			wantEnvKey: "ANTHROPIC_AUTH_TOKEN",
			wantURLKey: "ANTHROPIC_BASE_URL",
			wantCmd:    "claude",
			wantArgs:   []string{"-p", "summarize"},
		},
		{
			tool:       ToolGemini,
			args:       []string{"-p", "hello"},
			wantEnvKey: "GEMINI_API_KEY",
			wantURLKey: "GEMINI_API_BASE_URL",
			wantCmd:    "gemini",
			wantArgs:   []string{"-p", "hello"},
		},
		{
			tool:       ToolOpenCode,
			args:       []string{"run"},
			wantEnvKey: "OPENAI_API_KEY",
			wantURLKey: "OPENAI_BASE_URL",
			wantCmd:    "opencode",
			wantArgs:   []string{"run"},
		},
		{
			tool:       ToolRun,
			args:       []string{"--", "my-agent", "--flag", "val"},
			wantEnvKey: "OPENAI_API_KEY",
			wantURLKey: "OPENAI_BASE_URL",
			wantCmd:    "my-agent",
			wantArgs:   []string{"--flag", "val"},
		},
	}

	for _, tc := range cases {
		t.Run(string(tc.tool), func(t *testing.T) {
			sess, err := launcher.Launch(context.Background(), LaunchRequest{
				Tool:           tc.tool,
				Args:           tc.args,
				Scope:          "team-alpha",
				VirtualKey:     secretKey,
				UserHomeDir:    fakeHome,
				SessionBaseDir: sessionBase,
				BaseEnv:        []string{"PATH=/usr/bin", "ANTHROPIC_API_KEY=stale-inherited"},
			})
			if err != nil {
				t.Fatalf("Launch(%s) failed: %v", tc.tool, err)
			}

			// 1. Assert 0 secrets in Command or Args (argv).
			if strings.Contains(sup.lastSpec.Command, secretKey) {
				t.Fatalf("secret leaked into Command: %q", sup.lastSpec.Command)
			}
			for _, a := range sup.lastSpec.Args {
				if strings.Contains(a, secretKey) {
					t.Fatalf("secret leaked into Args: %v", sup.lastSpec.Args)
				}
			}
			if sup.lastSpec.Command != tc.wantCmd {
				t.Fatalf("Command=%q, want %q", sup.lastSpec.Command, tc.wantCmd)
			}
			if len(sup.lastSpec.Args) != len(tc.wantArgs) {
				t.Fatalf("Args=%v, want %v", sup.lastSpec.Args, tc.wantArgs)
			}

			// 2. Assert secret and scoped gateway URL are injected via in-memory Env.
			env := envToMap(sup.lastSpec.Env)
			if env[tc.wantEnvKey] != secretKey {
				t.Fatalf("env[%s]=%q, want virtual key", tc.wantEnvKey, env[tc.wantEnvKey])
			}
			wantURL := "http://127.0.0.1:8317/s/team-alpha/v1"
			if env[tc.wantURLKey] != wantURL {
				t.Fatalf("env[%s]=%q, want %q", tc.wantURLKey, env[tc.wantURLKey], wantURL)
			}
			if tc.tool == ToolClaude {
				if _, leaked := env["ANTHROPIC_API_KEY"]; leaked {
					t.Fatalf("stale inherited ANTHROPIC_API_KEY should be stripped for claude")
				}
			}

			// 3. Assert .cpa-owner-pid marker exists in isolated temp dir.
			pidRaw, err := os.ReadFile(filepath.Join(sess.SessionDir, OwnerPIDFileName))
			if err != nil || strings.TrimSpace(string(pidRaw)) != strconv.Itoa(os.Getpid()) {
				t.Fatalf("owner pid marker invalid: raw=%q err=%v", string(pidRaw), err)
			}

			// 4. KillTree + cleanup removes temp session dir.
			if err := sess.KillTree(); err != nil {
				t.Fatalf("KillTree failed: %v", err)
			}
			if !sup.lastProc.killedTree {
				t.Fatalf("expected underlying process KillTree() to be called")
			}
			if _, err := os.Stat(sess.SessionDir); !os.IsNotExist(err) {
				t.Fatalf("SessionDir %s should be cleaned up on exit", sess.SessionDir)
			}
		})
	}

	// Verify read-only skills/plugins links were requested for codex & claude.
	foundCodexSkillsLink := false
	foundClaudePluginsLink := false
	for _, lp := range sup.links {
		if lp.target == filepath.Join(fakeHome, ".codex", "skills") {
			foundCodexSkillsLink = true
		}
		if lp.target == filepath.Join(fakeHome, ".claude", "plugins") {
			foundClaudePluginsLink = true
		}
	}
	if !foundCodexSkillsLink || !foundClaudePluginsLink {
		t.Fatalf("expected skills/plugins links to be created, got links=%+v", sup.links)
	}

	// Verify user's real home config files were 100% untouched.
	for path, origHash := range origHashes {
		if gotHash := hashFile(path); gotHash != origHash {
			t.Fatalf("real user file %s was modified!", path)
		}
	}

	// Reject explicit attempt to pass virtual key in argv.
	_, err = launcher.Launch(context.Background(), LaunchRequest{
		Tool:           ToolRun,
		Args:           []string{"--", "curl", "-H", "Authorization: Bearer " + secretKey},
		VirtualKey:     secretKey,
		SessionBaseDir: sessionBase,
	})
	if !errors.Is(err, ErrSecretInArgs) {
		t.Fatalf("expected ErrSecretInArgs when secret is in argv, got %v", err)
	}
}

func TestLauncherOrphanSweepDeadRemovedLivePreserved(t *testing.T) {
	sessionBase := t.TempDir()
	deadDir := filepath.Join(sessionBase, "cpa-codex-dead")
	liveDir := filepath.Join(sessionBase, "cpa-claude-live")
	if err := os.MkdirAll(deadDir, 0o700); err != nil {
		t.Fatalf("mkdir deadDir: %v", err)
	}
	if err := os.MkdirAll(liveDir, 0o700); err != nil {
		t.Fatalf("mkdir liveDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(deadDir, OwnerPIDFileName), []byte("999991\n"), 0o600); err != nil {
		t.Fatalf("write dead pid: %v", err)
	}
	if err := os.WriteFile(filepath.Join(liveDir, OwnerPIDFileName), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatalf("write live pid: %v", err)
	}

	sup := newFakeSupervisor()
	launcher, err := New(sup)
	if err != nil {
		t.Fatalf("New launcher: %v", err)
	}
	swept, err := launcher.SweepOrphans(sessionBase)
	if err != nil {
		t.Fatalf("SweepOrphans: %v", err)
	}
	if swept != 1 {
		t.Fatalf("swept=%d, want 1", swept)
	}
	if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
		t.Fatalf("deadDir should be swept")
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("liveDir must remain intact: %v", err)
	}
}
