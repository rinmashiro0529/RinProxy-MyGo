//go:build !windows && !linux

package proc

import "syscall"

func configurePlatformSysProcAttr(_ *syscall.SysProcAttr) {}
