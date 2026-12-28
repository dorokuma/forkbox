package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dorokuma/forkbox/internal/manifest"
	"github.com/dorokuma/forkbox/internal/probe"
	"github.com/dorokuma/forkbox/internal/runtime"
	"github.com/dorokuma/forkbox/internal/storage"
)

var ErrNotFound = errors.New("sandbox not found")

// Record stores persistent metadata for a single sandbox instance.
type Record struct {
	ID              string             `json:"id"`
	Name            string             `json:"name,omitempty"`
	SourceDir       string             `json:"source_dir"`
	WorkDir         string             `json:"work_dir"`
	TmpDir          string             `json:"tmp_dir"`
	DriverUsed      storage.DriverKind `json:"driver_used"`
	Net             NetMode            `json:"net"`
	MaskSensitive   bool               `json:"mask_secrets"`
	MaskedFiles     []string           `json:"masked_files"`
	FilesCloned     int                `json:"files_cloned"`
	ReflinkedFiles  int                `json:"reflinked_files"`
	CreatedAt       time.Time          `json:"created_at"`
	ExpiresAt       time.Time          `json:"expires_at,omitempty"`
	Expired         bool               `json:"expired"`
	CloneDurationNS int64              `json:"clone_duration_ns"`
}

// Manager orchestrates sandbox creation, execution, diffing, applying, and cleanup.
type Manager struct {
	stateDir string
}

// DefaultStateDir resolves the host state directory for forkbox sandboxes.
func DefaultStateDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("FORKBOX_STATE_DIR")); env != "" {
		return filepath.Abs(env)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "forkbox"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "forkbox"), nil
}

// NewManager creates a Manager rooted at stateDir (0700).
func NewManager(stateDir string) (*Manager, error) {
	if strings.TrimSpace(stateDir) == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return nil, err
		}
	}
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(abs, "sandboxes"), 0o700); err != nil {
		return nil, err
	}
	return &Manager{stateDir: abs}, nil
}

// StateDir returns the manager's root state directory.
func (m *Manager) StateDir() string { return m.stateDir }

// Doctor probes host storage and containment capabilities.
func (m *Manager) Doctor() probe.Capabilities {
	return probe.Probe(m.stateDir)
}

// ForkOptions controls creating a new CoW sandbox from a host directory.
type ForkOptions struct {
	SourceDir     string
	Name          string
	Driver        storage.DriverKind
	Net           NetMode
	MaskSensitive bool
	TTL           time.Duration
}

// Fork creates an isolated CoW workspace clone and records its immutable Base Manifest.
func (m *Manager) Fork(opts ForkOptions) (*Record, error) {
	if opts.Driver == "" {
		opts.Driver = storage.DriverAuto
	}
	if opts.Net == "" {
		opts.Net = NetLoopback
	}
	if opts.TTL == 0 {
		opts.TTL = 2 * time.Hour
	}

	absSrc, err := filepath.Abs(strings.TrimSpace(opts.SourceDir))
	if err != nil {
		return nil, fmt.Errorf("resolve source_dir: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(absSrc); err == nil {
		absSrc = resolved
	}

	id, err := newSandboxID()
	if err != nil {
		return nil, err
	}
	spec := Spec{
		ID:        id,
		SourceDir: absSrc,
		Net:       opts.Net,
		TTL:       opts.TTL,
	}
	spec.MaskSensitive = opts.MaskSensitive
	if err := spec.Validate(); err != nil {
		return nil, err
	}

	name := strings.TrimSpace(opts.Name)
	if name != "" {
		if strings.ContainsAny(name, "/\\ \t\n") {
			return nil, fmt.Errorf("invalid sandbox name: %q", name)
		}
		if existing, err := m.List(); err == nil {
			for _, rec := range existing {
				if rec.Name == name {
					return nil, fmt.Errorf("sandbox name %q already exists (id=%s)", name, rec.ID)
				}
			}
		}
	}

	sbDir := m.sandboxDir(id)
	workDir := filepath.Join(sbDir, "work")
	tmpDir := filepath.Join(sbDir, "tmp")

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(sbDir)
		}
	}()

	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return nil, err
	}

	baseManifest, err := manifest.Capture(absSrc, opts.MaskSensitive)
	if err != nil {
		return nil, fmt.Errorf("capture base manifest: %w", err)
	}
	if err := baseManifest.Save(filepath.Join(sbDir, "manifest.json")); err != nil {
		return nil, fmt.Errorf("save base manifest: %w", err)
	}

	cloneRes, err := storage.CloneTree(storage.CloneOptions{
		SourceDir:     absSrc,
		DestDir:       workDir,
		Driver:        opts.Driver,
		MaskSensitive: opts.MaskSensitive,
		ShouldMask:    manifest.IsSecretPath,
	})
	if err != nil {
		return nil, fmt.Errorf("clone workspace: %w", err)
	}

	now := time.Now().UTC()
	rec := &Record{
		ID:              id,
		Name:            name,
		SourceDir:       absSrc,
		WorkDir:         workDir,
		TmpDir:          tmpDir,
		DriverUsed:      cloneRes.DriverUsed,
		Net:             opts.Net,
		MaskSensitive:   opts.MaskSensitive,
		MaskedFiles:     cloneRes.MaskedFiles,
		FilesCloned:     cloneRes.FilesCloned,
		ReflinkedFiles:  cloneRes.ReflinkedFiles,
		CreatedAt:       now,
		CloneDurationNS: cloneRes.Duration.Nanoseconds(),
	}
	if opts.TTL > 0 {
		rec.ExpiresAt = now.Add(opts.TTL)
	}
	if err := m.saveRecord(rec); err != nil {
		return nil, err
	}
	cleanup = false
	return rec, nil
}

// Get resolves a sandbox by exact ID or alias name.
func (m *Manager) Get(idOrName string) (*Record, error) {
	key := strings.TrimSpace(idOrName)
	if key == "" {
		return nil, ErrNotFound
	}
	if !strings.ContainsAny(key, "/\\") {
		if rec, err := m.loadRecord(filepath.Join(m.sandboxDir(key), "meta.json")); err == nil {
			return rec, nil
		}
	}
	all, err := m.List()
	if err != nil {
		return nil, err
	}
	for _, rec := range all {
		if rec.Name == key || rec.ID == key {
			return rec, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrNotFound, key)
}

// List returns all sandboxes sorted newest-first.
func (m *Manager) List() ([]*Record, error) {
	root := filepath.Join(m.stateDir, "sandboxes")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return []*Record{}, nil
		}
		return nil, err
	}
	out := make([]*Record, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		rec, err := m.loadRecord(filepath.Join(root, e.Name(), "meta.json"))
		if err != nil {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// ExecInput configures a command invocation inside an existing sandbox.
type ExecInput struct {
	Command      []string
	Net          NetMode
	Tier         string
	AllowEnv     []string
	Timeout      time.Duration
	MaxMemMB     uint64
	MaxCPUSec    uint64
	ForceGuarded bool
	SelfBinary   string
}

// Exec runs a command inside the sandbox under adaptive containment.
func (m *Manager) Exec(ctx context.Context, idOrName string, in ExecInput) (*runtime.ExecResult, error) {
	rec, err := m.Get(idOrName)
	if err != nil {
		return nil, err
	}
	netMode := in.Net
	if netMode == "" {
		netMode = rec.Net
	}
	if !netMode.Valid() {
		return nil, fmt.Errorf("invalid network mode: %q", netMode)
	}
	caps := m.Doctor()
	return runtime.Run(ctx, caps, runtime.ExecOptions{
		SourceDir:     rec.SourceDir,
		WorkDir:       rec.WorkDir,
		TmpDir:        rec.TmpDir,
		NetMode:       string(netMode),
		Tier:          in.Tier,
		MaskSensitive: rec.MaskSensitive,
		AllowEnv:      in.AllowEnv,
		Timeout:       in.Timeout,
		MaxMemMB:      in.MaxMemMB,
		MaxCPUSec:     in.MaxCPUSec,
		Command:       in.Command,
		ForceGuarded:  in.ForceGuarded,
		SelfBinary:    in.SelfBinary,
	})
}

// Diff computes clean unified diffs between the sandbox and its Base Manifest.
func (m *Manager) Diff(idOrName string) (*manifest.DiffReport, error) {
	rec, err := m.Get(idOrName)
	if err != nil {
		return nil, err
	}
	base, err := manifest.Load(filepath.Join(m.sandboxDir(rec.ID), "manifest.json"))
	if err != nil {
		return nil, err
	}
	return manifest.ComputeDiffWithHost(base, rec.WorkDir, rec.SourceDir)
}

// Apply performs a 3-way drift-checked atomic apply from the sandbox back to SourceDir.
func (m *Manager) Apply(idOrName string, opts manifest.ApplyOptions) (*manifest.ApplyResult, error) {
	rec, err := m.Get(idOrName)
	if err != nil {
		return nil, err
	}
	base, err := manifest.Load(filepath.Join(m.sandboxDir(rec.ID), "manifest.json"))
	if err != nil {
		return nil, err
	}
	return manifest.Apply(base, rec.WorkDir, rec.SourceDir, opts)
}

// Drop deletes a sandbox directory completely.
func (m *Manager) Drop(idOrName string) error {
	rec, err := m.Get(idOrName)
	if err != nil {
		return err
	}
	return os.RemoveAll(m.sandboxDir(rec.ID))
}

// DropExpired removes all sandboxes past their TTL.
func (m *Manager) DropExpired() ([]string, error) {
	all, err := m.List()
	if err != nil {
		return nil, err
	}
	dropped := []string{}
	for _, rec := range all {
		if rec.Expired {
			if err := os.RemoveAll(m.sandboxDir(rec.ID)); err != nil {
				return dropped, err
			}
			dropped = append(dropped, rec.ID)
		}
	}
	return dropped, nil
}

// DropAll removes every sandbox managed by this Manager.
func (m *Manager) DropAll() ([]string, error) {
	all, err := m.List()
	if err != nil {
		return nil, err
	}
	dropped := []string{}
	for _, rec := range all {
		if err := os.RemoveAll(m.sandboxDir(rec.ID)); err != nil {
			return dropped, err
		}
		dropped = append(dropped, rec.ID)
	}
	return dropped, nil
}

func (m *Manager) sandboxDir(id string) string {
	return filepath.Join(m.stateDir, "sandboxes", id)
}

func (m *Manager) saveRecord(rec *Record) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	metaPath := filepath.Join(m.sandboxDir(rec.ID), "meta.json")
	tmp, err := os.CreateTemp(filepath.Dir(metaPath), ".meta-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, metaPath)
}

func (m *Manager) loadRecord(metaPath string) (*Record, error) {
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, err
	}
	if rec.MaskedFiles == nil {
		rec.MaskedFiles = []string{}
	}
	if !rec.ExpiresAt.IsZero() && time.Now().UTC().After(rec.ExpiresAt) {
		rec.Expired = true
	}
	return &rec, nil
}

func newSandboxID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "sb-" + hex.EncodeToString(b[:]), nil
}
