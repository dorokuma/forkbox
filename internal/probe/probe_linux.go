//go:build linux

package probe

import (
	"syscall"
)

const (
	ioctlFICLONE                = 0x40049409 // _IOW(0x94, 9, int)
	sysLandlockCreateRuleset    = 444        // linux x86_64 & arm64
	landlockCreateRulesetVerFlg = 1 << 0
)

func tryFICLONE(srcFd, dstFd uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, dstFd, ioctlFICLONE, srcFd)
	if errno != 0 {
		return errno
	}
	return nil
}

func probeLandlockABI() int {
	r1, _, errno := syscall.Syscall(sysLandlockCreateRuleset, 0, 0, landlockCreateRulesetVerFlg)
	if errno != 0 {
		return 0
	}
	return int(r1)
}

func detectFSName(path string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return "unknown"
	}
	switch uint64(st.Type) {
	case 0x9123683e:
		return "btrfs"
	case 0x58465342:
		return "xfs"
	case 0xef53:
		return "ext4"
	case 0x01021994:
		return "tmpfs"
	case 0x794c7630:
		return "overlayfs"
	case 0x2fc12fc1:
		return "zfs"
	default:
		return "linux-fs"
	}
}
