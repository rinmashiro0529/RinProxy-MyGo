//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func ensurePrivateControlDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("mcp_control: control path is not a real directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	fi, err = os.Lstat(dir)
	if err != nil || fi.Mode().Perm()&0o077 != 0 {
		return errors.New("mcp_control: control directory permissions too broad")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if int(st.Uid) != os.Getuid() {
			return errors.New("mcp_control: control directory UID mismatch")
		}
	}
	return nil
}

func verifyControlFileSafety(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("mcp_control: control endpoint file must be a regular non-symlink file")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return errors.New("mcp_control: control endpoint file permissions too broad")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if int(st.Uid) != os.Getuid() {
			return errors.New("mcp_control: control endpoint file UID mismatch")
		}
	}
	return nil
}

func verifyLocalPeerProcess(_, _ string) (pid int, exeBase string, verified bool) {
	return 0, "", false
}

func isSameUserLivePID(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	commPath := filepath.Join("/proc", strconv.Itoa(pid), "comm")
	if fi, err := os.Stat(commPath); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
			return false
		}
	}
	_ = strings.TrimSpace
	return true
}
