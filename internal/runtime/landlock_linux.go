//go:build linux

package runtime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Linux Landlock ABI v1 constants (kernel >= 5.13, x86_64 & arm64).
const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	landlockRulePathBeneath = 1

	llAccessFSExecute    uint64 = 1 << 0
	llAccessFSWriteFile  uint64 = 1 << 1
	llAccessFSReadFile   uint64 = 1 << 2
	llAccessFSReadDir    uint64 = 1 << 3
	llAccessFSRemoveDir  uint64 = 1 << 4
	llAccessFSRemoveFile uint64 = 1 << 5
	llAccessFSMakeChar   uint64 = 1 << 6
	llAccessFSMakeDir    uint64 = 1 << 7
	llAccessFSMakeReg    uint64 = 1 << 8
	llAccessFSMakeSock   uint64 = 1 << 9
	llAccessFSMakeFIFO   uint64 = 1 << 10
	llAccessFSMakeBlock  uint64 = 1 << 11
	llAccessFSMakeSym    uint64 = 1 << 12

	llAccessReadOnly  = llAccessFSExecute | llAccessFSReadFile | llAccessFSReadDir
	llAccessReadWrite = llAccessReadOnly |
		llAccessFSWriteFile | llAccessFSRemoveDir | llAccessFSRemoveFile |
		llAccessFSMakeDir | llAccessFSMakeReg | llAccessFSMakeSym |
		llAccessFSMakeFIFO | llAccessFSMakeSock

	prSetNoNewPrivs = 38
)

type landlockRulesetAttr struct {
	HandledAccessFS uint64
}

type landlockPathBeneathAttr struct {
	AllowedAccess uint64
	ParentFD      int32
}

// RunLandlockTrampoline enforces kernel Landlock filesystem restrictions + optional rlimits
// on the current process, then replaces the process image with command via syscall.Exec.
// Intended to be invoked via the internal "__landlock-exec" entrypoint.
func RunLandlockTrampoline(workDir, tmpDir string, maxMemMB, maxCPUSec uint64, command []string) error {
	if len(command) == 0 {
		return errors.New("landlock trampoline: empty command")
	}
	if err := applyRlimits(maxMemMB, maxCPUSec); err != nil {
		return fmt.Errorf("apply rlimits: %w", err)
	}
	if err := enforceLandlock(workDir, tmpDir); err != nil {
		return fmt.Errorf("enforce landlock: %w", err)
	}
	if err := os.Chdir(workDir); err != nil {
		return fmt.Errorf("chdir workdir: %w", err)
	}
	binPath, err := exec.LookPath(command[0])
	if err != nil {
		return fmt.Errorf("lookup %q: %w", command[0], err)
	}
	return syscall.Exec(binPath, command, os.Environ())
}

func enforceLandlock(workDir, tmpDir string) error {
	// PR_SET_NO_NEW_PRIVS is mandatory before landlock_restrict_self.
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", errno)
	}

	attr := landlockRulesetAttr{
		HandledAccessFS: llAccessReadWrite | llAccessFSMakeChar | llAccessFSMakeBlock,
	}
	r1, _, errno := syscall.Syscall(
		sysLandlockCreateRuleset,
		uintptr(unsafe.Pointer(&attr)),
		unsafe.Sizeof(attr),
		0,
	)
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	rulesetFD := int(r1)
	defer syscall.Close(rulesetFD)

	// Allow read-only access to "/" so host binaries, libraries, and toolchains work.
	if err := addLandlockPathRule(rulesetFD, "/", llAccessReadOnly); err != nil {
		return err
	}
	// Allow full read-write inside sandbox workDir and tmpDir.
	if err := addLandlockPathRule(rulesetFD, filepath.Clean(workDir), llAccessReadWrite); err != nil {
		return err
	}
	if err := addLandlockPathRule(rulesetFD, filepath.Clean(tmpDir), llAccessReadWrite); err != nil {
		return err
	}
	// Allow writing to /dev/null and /dev/tty if present.
	for _, dev := range []string{"/dev/null", "/dev/zero", "/dev/tty"} {
		if _, err := os.Stat(dev); err == nil {
			_ = addLandlockPathRule(rulesetFD, dev, llAccessFSReadFile|llAccessFSWriteFile)
		}
	}

	if _, _, errno := syscall.Syscall(sysLandlockRestrictSelf, uintptr(rulesetFD), 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}

func addLandlockPathRule(rulesetFD int, targetPath string, access uint64) error {
	fd, err := syscall.Open(targetPath, 0x200000|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %q for landlock: %w", targetPath, err)
	}
	defer syscall.Close(fd)

	rule := landlockPathBeneathAttr{
		AllowedAccess: access,
		ParentFD:      int32(fd),
	}
	if _, _, errno := syscall.Syscall6(
		sysLandlockAddRule,
		uintptr(rulesetFD),
		landlockRulePathBeneath,
		uintptr(unsafe.Pointer(&rule)),
		0, 0, 0,
	); errno != 0 {
		return fmt.Errorf("landlock_add_rule(%q): %w", targetPath, errno)
	}
	return nil
}

func applyRlimits(maxMemMB, maxCPUSec uint64) error {
	if maxMemMB > 0 {
		bytesLimit := maxMemMB * 1024 * 1024
		lim := syscall.Rlimit{Cur: bytesLimit, Max: bytesLimit}
		if err := syscall.Setrlimit(syscall.RLIMIT_AS, &lim); err != nil {
			return err
		}
	}
	if maxCPUSec > 0 {
		lim := syscall.Rlimit{Cur: maxCPUSec, Max: maxCPUSec}
		if err := syscall.Setrlimit(syscall.RLIMIT_CPU, &lim); err != nil {
			return err
		}
	}
	return nil
}
