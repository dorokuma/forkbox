package sandbox

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// NetMode controls network namespace connectivity for sandboxed commands.
type NetMode string

const (
	NetLoopback NetMode = "loopback"
	NetNone     NetMode = "none"
	NetHost     NetMode = "host"
)

// Valid reports whether m is a supported network isolation mode.
func (m NetMode) Valid() bool {
	switch m {
	case NetLoopback, NetNone, NetHost:
		return true
	default:
		return false
	}
}

// Spec defines the immutable creation parameters of an ephemeral workspace fork.
type Spec struct {
	ID            string        `json:"id"`
	SourceDir     string        `json:"source_dir"`
	Net           NetMode       `json:"net"`
	MaskSensitive bool          `json:"mask_secrets"`
	TTL           time.Duration `json:"ttl"`
}

// Validate enforces safety redlines on sandbox creation requests.
func (s Spec) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return errors.New("sandbox id must not be empty")
	}
	src := strings.TrimSpace(s.SourceDir)
	if src == "" || !filepath.IsAbs(src) {
		return errors.New("source_dir must be an absolute path")
	}
	cleaned := filepath.Clean(src)
	if cleaned == "/" {
		return errors.New("refusing to fork root filesystem /")
	}
	if !s.Net.Valid() {
		return errors.New("invalid network mode")
	}
	if s.TTL < 0 {
		return errors.New("ttl must not be negative")
	}
	return nil
}
