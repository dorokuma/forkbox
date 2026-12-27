package probe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// ContainmentTier describes the strongest working isolation layer on this host.
type ContainmentTier string

const (
	TierNamespace ContainmentTier = "namespace"
	TierLandlock  ContainmentTier = "landlock"
	TierGuarded   ContainmentTier = "guarded"
)

// Capabilities reports verified host storage and containment capabilities.
type Capabilities struct {
	OS                string          `json:"os"`
	Arch              string          `json:"arch"`
	StateDir          string          `json:"state_dir"`
	FSName            string          `json:"fs_name"`
	ReflinkSupported  bool            `json:"reflink_supported"`
	BwrapPath         string          `json:"bwrap_path,omitempty"`
	BwrapUsable       bool            `json:"bwrap_usable"`
	LandlockABI       int             `json:"landlock_abi"`
	RecommendedDriver string          `json:"recommended_driver"`
	RecommendedTier   ContainmentTier `json:"recommended_tier"`
	Notes             []string        `json:"notes"`
}

// Probe tests real host CoW and containment capabilities using stateDir.
func Probe(stateDir string) Capabilities {
	caps := Capabilities{
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		StateDir: stateDir,
		FSName:   "unknown",
		Notes:    []string{},
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		caps.Notes = append(caps.Notes, "failed to create state dir: "+err.Error())
	}

	caps.FSName = detectFSName(stateDir)
	caps.ReflinkSupported = probeReflink(stateDir)
	if caps.ReflinkSupported {
		caps.RecommendedDriver = "reflink"
	} else {
		caps.RecommendedDriver = "snapshot"
		caps.Notes = append(caps.Notes, "reflink (FICLONE) unavailable on state_dir filesystem; falling back to snapshot driver")
	}

	if bwrapPath, err := exec.LookPath("bwrap"); err == nil {
		caps.BwrapPath = bwrapPath
		if probeBwrap(bwrapPath) {
			caps.BwrapUsable = true
		} else {
			caps.Notes = append(caps.Notes, "bwrap found but unprivileged namespace probe failed (AppArmor/userns restriction)")
		}
	}

	caps.LandlockABI = probeLandlockABI()

	switch {
	case caps.BwrapUsable:
		caps.RecommendedTier = TierNamespace
	case caps.LandlockABI > 0:
		caps.RecommendedTier = TierLandlock
	default:
		caps.RecommendedTier = TierGuarded
	}
	return caps
}

func probeBwrap(bwrapPath string) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bwrapPath,
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--unshare-pid",
		"--die-with-parent",
		"--",
		"/bin/true",
	)
	if err := cmd.Run(); err == nil {
		return true
	}
	// Fallback check with /usr/bin/true for distros where /bin/true differs.
	cmd2 := exec.CommandContext(ctx, bwrapPath,
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--unshare-pid",
		"--die-with-parent",
		"--",
		"/usr/bin/true",
	)
	return cmd2.Run() == nil
}

func probeReflink(dir string) bool {
	probeDir, err := os.MkdirTemp(dir, ".forkbox-probe-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(probeDir)

	srcPath := filepath.Join(probeDir, "src")
	dstPath := filepath.Join(probeDir, "dst")
	if err := os.WriteFile(srcPath, []byte("forkbox-reflink-probe"), 0o600); err != nil {
		return false
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return false
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return false
	}
	defer dst.Close()

	return tryFICLONE(src.Fd(), dst.Fd()) == nil
}
