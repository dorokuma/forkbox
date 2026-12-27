package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dorokuma/forkbox/internal/manifest"
	"github.com/dorokuma/forkbox/internal/storage"
)

func TestFullLifecycleIsolationAndThreeWayApply(t *testing.T) {
	tmp := t.TempDir()
	hostDir := filepath.Join(tmp, "repo")
	stateDir := filepath.Join(tmp, "state")

	if err := os.MkdirAll(filepath.Join(hostDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "src", "app.txt"), []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "keep.txt"), []byte("untouched\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Secret file on host that must be masked from sandbox and never deleted on apply.
	if err := os.WriteFile(filepath.Join(hostDir, ".env"), []byte("DEMO_VAR=demo-placeholder-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr, err := NewManager(stateDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	rec, err := mgr.Fork(ForkOptions{
		SourceDir:     hostDir,
		Name:          "trial-1",
		Driver:        storage.DriverAuto,
		Net:           NetLoopback,
		MaskSensitive: true,
		TTL:           time.Hour,
	})
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	if rec.FilesCloned < 2 {
		t.Fatalf("expected >=2 cloned files, got %d", rec.FilesCloned)
	}
	if len(rec.MaskedFiles) != 1 || rec.MaskedFiles[0] != ".env" {
		t.Fatalf("expected .env to be masked, got %v", rec.MaskedFiles)
	}
	// Confirm .env does not exist inside sandbox workdir.
	if _, err := os.Stat(filepath.Join(rec.WorkDir, ".env")); !os.IsNotExist(err) {
		t.Fatalf("expected .env to be absent from sandbox workdir, got err=%v", err)
	}

	// Set a sensitive env var in host process and verify sandbox scrubs it.
	t.Setenv("OPENAI_"+"API_KEY", "demo-env-"+"placeholder")

	execRes, err := mgr.Exec(context.Background(), "trial-1", ExecInput{
		Command: []string{"/bin/sh", "-c", `
			set -e
			if [ -n "$OPENAI_API_KEY" ]; then echo "LEAKED_ENV"; exit 9; fi
			if [ -f .env ]; then echo "LEAKED_DOTENV"; exit 10; fi
			printf "line1\nline2-edited\nline3\n" > src/app.txt
			printf "brand-new\n" > src/new.txt
			rm keep.txt
		`},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if execRes.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d (stdout=%q stderr=%q)", execRes.ExitCode, execRes.Stdout, execRes.Stderr)
	}

	// Verify host workspace is 100% untouched before apply!
	hostApp, _ := os.ReadFile(filepath.Join(hostDir, "src", "app.txt"))
	if string(hostApp) != "line1\nline2\nline3\n" {
		t.Fatalf("host app.txt mutated before apply: %q", string(hostApp))
	}
	if _, err := os.Stat(filepath.Join(hostDir, "src", "new.txt")); !os.IsNotExist(err) {
		t.Fatal("host should not have src/new.txt before apply")
	}
	if _, err := os.Stat(filepath.Join(hostDir, "keep.txt")); err != nil {
		t.Fatal("host keep.txt should still exist before apply")
	}

	// Verify clean diff (does not include masked .env!).
	diffRep, err := mgr.Diff("trial-1")
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if len(diffRep.Changes) != 3 {
		t.Fatalf("expected 3 changes (keep.txt deleted, app.txt modified, new.txt added), got %d: %+v", len(diffRep.Changes), diffRep.Changes)
	}
	for _, c := range diffRep.Changes {
		if c.Path == ".env" {
			t.Fatal("masked .env must never appear in diff")
		}
	}

	// Test 3-way conflict detection: mutate host src/app.txt after fork!
	if err := os.WriteFile(filepath.Join(hostDir, "src", "app.txt"), []byte("host-concurrent-edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = mgr.Apply("trial-1", manifest.ApplyOptions{})
	var conflictErr *manifest.ConflictError
	if !errors.As(err, &conflictErr) {
		t.Fatalf("expected ConflictError on host drift, got %v", err)
	}
	// Ensure zero partial writes happened on conflict.
	if _, err := os.Stat(filepath.Join(hostDir, "src", "new.txt")); !os.IsNotExist(err) {
		t.Fatal("host must remain untouched when apply aborts on conflict")
	}

	// Restore host src/app.txt to base state and verify clean atomic apply.
	if err := os.WriteFile(filepath.Join(hostDir, "src", "app.txt"), []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	applyRes, err := mgr.Apply("trial-1", manifest.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply clean: %v", err)
	}
	if len(applyRes.Applied) != 3 {
		t.Fatalf("expected 3 applied changes, got %d", len(applyRes.Applied))
	}

	// Verify applied host state AND that host .env is completely intact!
	hostApp, _ = os.ReadFile(filepath.Join(hostDir, "src", "app.txt"))
	if string(hostApp) != "line1\nline2-edited\nline3\n" {
		t.Fatalf("unexpected applied app.txt: %q", string(hostApp))
	}
	hostNew, _ := os.ReadFile(filepath.Join(hostDir, "src", "new.txt"))
	if string(hostNew) != "brand-new\n" {
		t.Fatalf("unexpected applied new.txt: %q", string(hostNew))
	}
	if _, err := os.Stat(filepath.Join(hostDir, "keep.txt")); !os.IsNotExist(err) {
		t.Fatal("expected keep.txt to be deleted on apply")
	}
	hostEnv, err := os.ReadFile(filepath.Join(hostDir, ".env"))
	if err != nil || !strings.Contains(string(hostEnv), "demo-placeholder-value") {
		t.Fatalf("host .env was damaged or deleted by apply: err=%v content=%q", err, string(hostEnv))
	}

	// Drop sandbox and confirm cleanup.
	if err := mgr.Drop("trial-1"); err != nil {
		t.Fatalf("Drop: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(rec.WorkDir)); !os.IsNotExist(err) {
		t.Fatal("sandbox directory still exists after Drop")
	}
}

func TestExecTimeoutAndProcessGroupReaping(t *testing.T) {
	tmp := t.TempDir()
	hostDir := filepath.Join(tmp, "repo")
	stateDir := filepath.Join(tmp, "state")
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := mgr.Fork(ForkOptions{SourceDir: hostDir, MaskSensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Drop(rec.ID) }()

	res, err := mgr.Exec(context.Background(), rec.ID, ExecInput{
		Command: []string{"/bin/sh", "-c", "sleep 30"},
		Timeout: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Exec timeout returned error: %v", err)
	}
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("expected timed_out=true exit=124, got timed_out=%v exit=%d", res.TimedOut, res.ExitCode)
	}
}
