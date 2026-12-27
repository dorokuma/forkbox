//go:build !linux

package storage

import "errors"

func cloneFileFD(_, _ uintptr) error {
	return errors.New("reflink unsupported on this OS")
}
