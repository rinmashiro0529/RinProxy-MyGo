//go:build windows

package proc

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unsafe"

	"cpa-quota-mygo/internal/core/ports"
	"golang.org/x/sys/windows"
)

const windowsStillActiveExitCode = 259

func (s *Supervisor) Start(ctx context.Context, spec ports.ManagedProcessSpec) (ports.ManagedProcess, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return nil, errors.New("proc: command is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("proc: CreateJobObject: %w", err)
	}

	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	// Enforce parent-death => full tree kill; explicitly omit BREAKAWAY_OK flags.
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)),
		uint32(unsafe.Sizeof(limits)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("proc: SetInformationJobObject: %w", err)
	}

	cmd := exec.CommandContext(ctx, spec.Command, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Stdin = spec.Stdin
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	if len(spec.Env) > 0 {
		cmd.Env = append([]string(nil), spec.Env...)
	}

	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	pid := cmd.Process.Pid
	procHandle, openErr := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false,
		uint32(pid),
	)
	if openErr == nil {
		assignErr := windows.AssignProcessToJobObject(job, procHandle)
		var exitCode uint32
		codeErr := windows.GetExitCodeProcess(procHandle, &exitCode)
		_ = windows.CloseHandle(procHandle)
		if assignErr != nil {
			// If the short-lived child already exited before assignment, allow Wait to return its result.
			if codeErr != nil || exitCode == windowsStillActiveExitCode {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
				_ = windows.CloseHandle(job)
				return nil, fmt.Errorf("proc: AssignProcessToJobObject(pid=%d): %w", pid, assignErr)
			}
		}
	} else {
		// If OpenProcess failed because the process already exited, do not fail Start.
		if isProcessAlive(pid) {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			_ = windows.CloseHandle(job)
			return nil, fmt.Errorf("proc: OpenProcess(pid=%d): %w", pid, openErr)
		}
	}

	mp := &windowsManagedProcess{
		cmd:    cmd,
		pid:    pid,
		job:    job,
		doneCh: make(chan struct{}),
	}
	go mp.reap()
	return mp, nil
}

type windowsManagedProcess struct {
	cmd     *exec.Cmd
	pid     int
	mu      sync.Mutex
	job     windows.Handle
	doneCh  chan struct{}
	waitErr error
}

func (p *windowsManagedProcess) reap() {
	p.waitErr = p.cmd.Wait()
	p.closeJob()
	close(p.doneCh)
}

func (p *windowsManagedProcess) closeJob() {
	p.mu.Lock()
	h := p.job
	p.job = 0
	p.mu.Unlock()
	if h != 0 && h != windows.InvalidHandle {
		_ = windows.CloseHandle(h)
	}
}

func (p *windowsManagedProcess) PID() int {
	return p.pid
}

func (p *windowsManagedProcess) Wait() error {
	<-p.doneCh
	return p.waitErr
}

func (p *windowsManagedProcess) Terminate(grace time.Duration) error {
	if grace <= 0 {
		return p.KillTree()
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.doneCh:
		return nil
	case <-timer.C:
		return p.KillTree()
	}
}

func (p *windowsManagedProcess) KillTree() error {
	p.mu.Lock()
	h := p.job
	p.job = 0
	p.mu.Unlock()

	var termErr error
	if h != 0 && h != windows.InvalidHandle {
		termErr = windows.TerminateJobObject(h, 1)
		_ = windows.CloseHandle(h)
	} else if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}

	select {
	case <-p.doneCh:
	case <-time.After(3 * time.Second):
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		<-p.doneCh
	}

	if errors.Is(termErr, windows.ERROR_ACCESS_DENIED) {
		return nil
	}
	return termErr
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// ACCESS_DENIED indicates the process exists under another security context.
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return true
	}
	return exitCode == windowsStillActiveExitCode
}
