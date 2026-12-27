//go:build !linux

package probe

import "errors"

func tryFICLONE(_, _ uintptr) error {
	return errors.New("ficlone unsupported on this OS")
}

func probeLandlockABI() int {
	return 0
}

func detectFSName(_ string) string {
	return "unknown"
}
