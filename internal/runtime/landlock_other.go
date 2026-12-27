//go:build !linux

package runtime

import "errors"

// RunLandlockTrampoline is only supported on Linux kernels with Landlock LSM.
func RunLandlockTrampoline(_, _ string, _, _ uint64, _ []string) error {
	return errors.New("landlock containment is only supported on Linux")
}
