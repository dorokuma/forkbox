//go:build linux

package storage

import "syscall"

const ioctlFICLONE = 0x40049409

func cloneFileFD(srcFd, dstFd uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, dstFd, ioctlFICLONE, srcFd)
	if errno != 0 {
		return errno
	}
	return nil
}
