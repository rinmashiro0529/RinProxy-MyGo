//go:build linux

package proc

import "syscall"

func configurePlatformSysProcAttr(attr *syscall.SysProcAttr) {
	if attr != nil {
		attr.Pdeathsig = syscall.SIGKILL
	}
}
