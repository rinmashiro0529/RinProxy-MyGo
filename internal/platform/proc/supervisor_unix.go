//go:build !windows

package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

func (s *Supervisor) Start(ctx context.Context, spec ports.ManagedProcessSpec) (ports.ManagedProcess, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return nil, errors.New("proc: command is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	cmd := exec.CommandContext(ctx, spec.Command, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Stdin = spec.Stdin
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	if len(spec.Env) > 0 {
		cmd.Env = append([]string(nil), spec.Env...)
	}

	attr := &syscall.SysProcAttr{Setpgid: true}
	configurePlatformSysProcAttr(attr)
	cmd.SysProcAttr = attr

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	mp := &unixManagedProcess{
		cmd:    cmd,
		pid:    cmd.Process.Pid,
		pgid:   cmd.Process.Pid,
		doneCh: make(chan struct{}),
	}
	go mp.reap()
	return mp, nil
}

func (s *Supervisor) CreateDirLink(linkPath, targetPath string) error {
	if strings.TrimSpace(linkPath) == "" || strings.TrimSpace(targetPath) == "" {
		return errors.New("proc: linkPath and targetPath must be non-empty")
	}

	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return fmt.Errorf("proc: abs target: %w", err)
	}
	targetInfo, err := os.Stat(absTarget)
	if err != nil {
		return fmt.Errorf("proc: stat target directory %q: %w", absTarget, err)
	}
	if !targetInfo.IsDir() {
		return fmt.Errorf("proc: target %q is not a directory", absTarget)
	}

	absLink, err := filepath.Abs(linkPath)
	if err != nil {
		return fmt.Errorf("proc: abs link: %w", err)
	}
	if _, err := os.Lstat(absLink); err == nil {
		return fmt.Errorf("proc: link path %q already exists: %w", absLink, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(absLink), 0o700); err != nil {
		return fmt.Errorf("proc: mkdir parent: %w", err)
	}
	return os.Symlink(absTarget, absLink)
}

type unixManagedProcess struct {
	cmd     *exec.Cmd
	pid     int
	pgid    int
	doneCh  chan struct{}
	waitErr error
}

func (p *unixManagedProcess) reap() {
	p.waitErr = p.cmd.Wait()
	close(p.doneCh)
}

func (p *unixManagedProcess) PID() int {
	return p.pid
}

func (p *unixManagedProcess) Wait() error {
	<-p.doneCh
	return p.waitErr
}

func (p *unixManagedProcess) Terminate(grace time.Duration) error {
	if grace <= 0 {
		return p.KillTree()
	}
	_ = syscall.Kill(-p.pgid, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.doneCh:
		return nil
	case <-timer.C:
		return p.KillTree()
	}
}

func (p *unixManagedProcess) KillTree() error {
	err := syscall.Kill(-p.pgid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		err = nil
	}
	<-p.doneCh
	return err
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
