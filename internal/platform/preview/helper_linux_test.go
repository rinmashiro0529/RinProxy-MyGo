//go:build linux && (amd64 || arm64)

package preview

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxNetnsLoopbackBlackhole(t *testing.T) {
	if targetAddr := os.Getenv("CPA_TEST_LINUX_NETNS_TARGET"); targetAddr != "" {
		if err := enterLinuxHelperSandbox(); err != nil {
			t.Fatalf("enterLinuxHelperSandbox failed inside child: %v", err)
		}

		_, portStr, err := net.SplitHostPort(targetAddr)
		if err != nil {
			t.Fatalf("parse targetAddr %q: %v", targetAddr, err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			t.Fatalf("parse port %q: %v", portStr, err)
		}

		conn, dialErr := net.DialTimeout("tcp", targetAddr, 500*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			t.Fatalf("escaped netns: unexpectedly dialed host loopback %s", targetAddr)
		}
		if !errors.Is(dialErr, unix.ENETUNREACH) {
			t.Fatalf("expected ENETUNREACH from net.DialTimeout, got %v", dialErr)
		}

		fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatalf("unix.Socket: %v", err)
		}
		defer unix.Close(fd)
		rawErr := unix.Connect(fd, &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}})
		if !errors.Is(rawErr, unix.ENETUNREACH) {
			t.Fatalf("expected raw connect ENETUNREACH, got %v", rawErr)
		}
		return
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen host loopback: %v", err)
	}
	defer ln.Close()

	var accepted atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = c.Close()
		}
	}()

	// Positive control in host network namespace before spawning unshared child.
	ctrl, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("host positive control dial: %v", err)
	}
	_ = ctrl.Close()
	deadline := time.Now().Add(time.Second)
	for accepted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := accepted.Swap(0); got != 1 {
		t.Fatalf("host positive control accepted=%d, want 1", got)
	}

	// Check whether kernel / AppArmor / container seccomp permits unprivileged CLONE_NEWUSER|CLONE_NEWNET.
	if probeErr := runLinuxUserNetNamespaceProbe(); probeErr != nil {
		t.Logf("kernel/container blocks unprivileged CLONE_NEWUSER|CLONE_NEWNET (%v); verifying clean Fail-Closed degradation", probeErr)
		t.Setenv("DISPLAY", ":99")
		if availErr := Availability(); availErr == nil || Supported() {
			t.Fatalf("expected Supported()==false when unshare is restricted, got Availability()=%v", availErr)
		}
		return
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLinuxNetnsLoopbackBlackhole$", "-test.v")
	cmd.SysProcAttr = linuxNetnsSysProcAttr()
	cmd.Env = append(os.Environ(), "CPA_TEST_LINUX_NETNS_TARGET="+ln.Addr().String())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("unshared helper child failed: %v\n%s", err, out)
	}
	if got := accepted.Load(); got != 0 {
		t.Fatalf("host loopback listener accepted %d connections from unshared netns, want 0", got)
	}
	t.Logf("unshared CLONE_NEWUSER|CLONE_NEWNET verified: lo DOWN, ENETUNREACH observed, host accepted=%d", accepted.Load())
}

func TestLinuxAvailabilityHeadlessFallback(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	if err := Availability(); err == nil || Supported() {
		t.Fatalf("expected Supported()==false in headless session, got err=%v", err)
	}
}
