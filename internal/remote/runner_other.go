//go:build !linux && !windows

package remote

import "syscall"

func endWithParent(*syscall.SysProcAttr) {}
