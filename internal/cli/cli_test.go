package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIEndToEndJSONAndValidation(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Empty list emits [] (never null).
	var out, errBuf bytes.Buffer
	rc := Run(context.Background(), []string{"--state-dir", stateDir, "list", "--json"}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("list rc=%d stderr=%s", rc, errBuf.String())
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("expected empty JSON array [], got %q", out.String())
	}

	// 2. Extra positional on doctor returns exit 2.
	out.Reset()
	errBuf.Reset()
	rc = Run(context.Background(), []string{"--state-dir", stateDir, "doctor", "extra"}, &out, &errBuf)
	if rc != 2 {
		t.Fatalf("expected rc=2 for extra positional on doctor, got %d", rc)
	}

	// 3. Fork + exec with "--" separator + diff + apply + drop.
	out.Reset()
	errBuf.Reset()
	rc = Run(context.Background(), []string{"--state-dir", stateDir, "fork", "--cwd", repoDir, "--name", "c1", "--json"}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("fork rc=%d stderr=%s", rc, errBuf.String())
	}
	var rec map[string]any
	if err := json.Unmarshal(out.Bytes(), &rec); err != nil {
		t.Fatalf("parse fork json: %v", err)
	}

	out.Reset()
	errBuf.Reset()
	rc = Run(context.Background(), []string{"--state-dir", stateDir, "exec", "c1", "--", "/bin/sh", "-c", "echo updated > hello.txt"}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("exec rc=%d stderr=%s", rc, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	rc = Run(context.Background(), []string{"--state-dir", stateDir, "diff", "c1", "--stat"}, &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "hello.txt") {
		t.Fatalf("diff rc=%d out=%q stderr=%q", rc, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	rc = Run(context.Background(), []string{"--state-dir", stateDir, "apply", "c1"}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("apply rc=%d stderr=%s", rc, errBuf.String())
	}
	got, _ := os.ReadFile(filepath.Join(repoDir, "hello.txt"))
	if string(got) != "updated\n" {
		t.Fatalf("expected updated host file, got %q", string(got))
	}

	out.Reset()
	errBuf.Reset()
	rc = Run(context.Background(), []string{"--state-dir", stateDir, "drop", "c1"}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("drop rc=%d stderr=%s", rc, errBuf.String())
	}
}
