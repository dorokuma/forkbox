//go:build !linux

package runtime

import (
	"os"
	"os/exec"
)

func configureProcAttr(_ *exec.Cmd) {}

func killProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
