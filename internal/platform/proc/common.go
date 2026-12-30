package proc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cpa-quota-mygo/internal/core/ports"
)

// OwnerPIDFileName marks an isolated session workdir owned by a supervisor PID.
const OwnerPIDFileName = ".cpa-owner-pid"

var _ ports.ProcessSupervisor = (*Supervisor)(nil)

// Supervisor implements ports.ProcessSupervisor with OS-native process tree
// isolation (Windows Job Object / Unix process group) and unprivileged
// directory links.
type Supervisor struct{}

// NewSupervisor returns a cross-platform ProcessSupervisor.
func NewSupervisor() *Supervisor {
	return &Supervisor{}
}

// WriteOwnerPID writes pid to <dir>/.cpa-owner-pid with 0600 permissions.
func WriteOwnerPID(dir string, pid int) error {
	if strings.TrimSpace(dir) == "" || pid <= 0 {
		return fmt.Errorf("proc: invalid owner pid arguments (dir=%q, pid=%d)", dir, pid)
	}
	marker := filepath.Join(dir, OwnerPIDFileName)
	return os.WriteFile(marker, []byte(strconv.Itoa(pid)+"\n"), 0o600)
}

// SweepOrphanWorkdirs scans baseDir for direct child directories containing a
// .cpa-owner-pid marker. Directories whose recorded PID no longer exists are
// removed safely (unlinking directory junctions/symlinks without deleting their
// targets). Directories owned by live PIDs or lacking the marker are preserved.
func (s *Supervisor) SweepOrphanWorkdirs(baseDir string) (int, error) {
	if strings.TrimSpace(baseDir) == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}

	selfPID := os.Getpid()
	swept := 0
	var firstErr error

	for _, entry := range entries {
		candidate := filepath.Join(baseDir, entry.Name())
		fi, err := os.Lstat(candidate)
		if err != nil {
			continue
		}
		// Never follow a symlink or junction at top level.
		if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}

		markerPath := filepath.Join(candidate, OwnerPIDFileName)
		rawPID, err := os.ReadFile(markerPath)
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
		if err != nil || pid <= 0 {
			continue
		}
		if pid == selfPID || isProcessAlive(pid) {
			continue
		}

		if err := SafeRemoveDir(candidate); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		swept++
	}

	return swept, firstErr
}

// SafeRemoveDir recursively removes dir while explicitly unlinking any symlinks
// or NTFS directory junctions (ModeSymlink / reparse points) WITHOUT recursing
// into their target directories.
func SafeRemoveDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return os.Remove(dir)
	}

	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		cfi, lerr := os.Lstat(child)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				continue
			}
			return lerr
		}
		if cfi.Mode()&os.ModeSymlink != 0 || !cfi.IsDir() {
			if rerr := os.Remove(child); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return rerr
			}
			continue
		}
		if rerr := SafeRemoveDir(child); rerr != nil {
			return rerr
		}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
