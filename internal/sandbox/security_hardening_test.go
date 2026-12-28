package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dorokuma/forkbox/internal/manifest"
	"github.com/dorokuma/forkbox/internal/probe"
)

func TestBwrapMasksHostSourceDirAndSecrets(t *testing.T) {
	tmp := t.TempDir()
	hostDir := filepath.Join(tmp, "repo")
	stateDir := filepath.Join(tmp, "state")
	if err := os.MkdirAll(filepath.Join(hostDir, ".secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, ".env"), []byte("DEMO_CRED=do-not-read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, ".secrets", "prod.txt"), []byte("top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, err := NewManager(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	caps := mgr.Doctor()
	if !caps.BwrapUsable {
		t.Skip("bwrap unavailable on this host")
	}

	rec, err := mgr.Fork(ForkOptions{
		SourceDir:     hostDir,
		MaskSensitive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Drop(rec.ID) }()

	// Attempt to read host SourceDir/.env directly from inside bwrap sandbox!
	res, err := mgr.Exec(context.Background(), rec.ID, ExecInput{
		Command: []string{"/bin/sh", "-c", "cat '" + filepath.Join(hostDir, ".env") + "' 2>/dev/null"},
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.TierUsed != probe.TierNamespace {
		t.Fatalf("expected namespace tier, got %s", res.TierUsed)
	}
	if strings.Contains(res.Stdout, "do-not-read") {
		t.Fatalf("SECURITY FAILURE: bwrap sandbox read host SourceDir/.env: %q", res.Stdout)
	}

	// Attempt to create .secrets/prod.txt inside sandbox and apply -> must NOT overwrite host .secrets/prod.txt!
	_, err = mgr.Exec(context.Background(), rec.ID, ExecInput{
		Command: []string{"/bin/sh", "-c", "mkdir -p .secrets && echo pwned > .secrets/prod.txt"},
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Apply(rec.ID, manifest.ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(hostDir, ".secrets", "prod.txt"))
	if err != nil || string(got) != "top-secret\n" {
		t.Fatalf("host .secrets/prod.txt was overwritten: err=%v got=%q", err, string(got))
	}
}

func TestApplyRejectsSymlinkEscapeAndReadOnlyDirs(t *testing.T) {
	tmp := t.TempDir()
	hostDir := filepath.Join(tmp, "repo")
	outsideDir := filepath.Join(tmp, "outside")
	stateDir := filepath.Join(tmp, "state")

	if err := os.MkdirAll(filepath.Join(hostDir, "rodir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "rodir", "f.txt"), []byte("ro\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	// Make rodir read-only (0555) to verify CloneTree & Drop handle 0555 subdirs cleanly.
	if err := os.Chmod(filepath.Join(hostDir, "rodir"), 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(filepath.Join(hostDir, "rodir"), 0o755) }()

	mgr, err := NewManager(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := mgr.Fork(ForkOptions{SourceDir: hostDir, MaskSensitive: true})
	if err != nil {
		t.Fatalf("Fork with 0555 subdir failed: %v", err)
	}

	// Create an escaping relative symlink inside sandbox -> Apply MUST reject it!
	if err := os.Symlink("../outside", filepath.Join(rec.WorkDir, "escape-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Apply(rec.ID, manifest.ApplyOptions{}); err == nil {
		t.Fatal("expected Apply to reject symlink escaping host workspace")
	}
	_ = os.Remove(filepath.Join(rec.WorkDir, "escape-link"))

	// Create an absolute symlink inside sandbox -> Apply MUST reject it!
	if err := os.Symlink("/etc/passwd", filepath.Join(rec.WorkDir, "abs-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Apply(rec.ID, manifest.ApplyOptions{}); err == nil {
		t.Fatal("expected Apply to reject absolute symlink")
	}

	// Drop must succeed cleanly even when source had 0555 subdirs.
	if err := mgr.Drop(rec.ID); err != nil {
		t.Fatalf("Drop failed on 0555 subdir clone: %v", err)
	}
}
