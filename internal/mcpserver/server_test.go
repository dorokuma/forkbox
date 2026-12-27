package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dorokuma/forkbox/internal/sandbox"
)

func TestMCPStdioLifecycleAndAllowRootConfinement(t *testing.T) {
	tmp := t.TempDir()
	allowedRoot := filepath.Join(tmp, "allowed")
	repoDir := filepath.Join(allowedRoot, "myrepo")
	outsideDir := filepath.Join(tmp, "outside")
	stateDir := filepath.Join(tmp, "state")

	for _, d := range []string{repoDir, outsideDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, err := sandbox.NewManager(stateDir)
	if err != nil {
		t.Fatal(err)
	}

	reqs := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2024-11-05"}},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "forkbox", "arguments": map[string]any{"action": "fork", "source_dir": outsideDir}}},
		{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "forkbox", "arguments": map[string]any{"action": "fork", "source_dir": repoDir, "name": "mcp-sb"}}},
		{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "forkbox", "arguments": map[string]any{"action": "exec", "id": "mcp-sb", "command": []string{"/bin/sh", "-c", "echo edited > a.txt"}}}},
		{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "forkbox", "arguments": map[string]any{"action": "diff", "id": "mcp-sb"}}},
		{"jsonrpc": "2.0", "id": 7, "method": "resources/read", "params": map[string]any{"uri": "forkbox://doctor"}},
		{"jsonrpc": "2.0", "id": 8, "method": "resources/read", "params": map[string]any{"uri": "forkbox://missing"}},
		{"jsonrpc": "2.0", "id": 9, "method": "tools/call", "params": map[string]any{"name": "forkbox", "arguments": map[string]any{"action": "drop", "id": "mcp-sb"}}},
	}

	var inBuf bytes.Buffer
	for _, r := range reqs {
		b, _ := json.Marshal(r)
		inBuf.Write(b)
		inBuf.WriteByte('\n')
	}

	var outBuf bytes.Buffer
	if err := RunStdio(context.Background(), Config{Manager: mgr, AllowRoot: allowedRoot}, &inBuf, &outBuf); err != nil {
		t.Fatalf("RunStdio: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 9 {
		t.Fatalf("expected 9 JSON-RPC responses (notification omitted), got %d:\n%s", len(lines), outBuf.String())
	}

	// id=3: outsideDir must be blocked by AllowRoot confinement.
	var r3 map[string]any
	_ = json.Unmarshal([]byte(lines[2]), &r3)
	res3 := r3["result"].(map[string]any)
	if res3["isError"] != true {
		t.Fatalf("expected outsideDir fork to fail with isError=true, got %+v", r3)
	}

	// id=6: diff must show a.txt modified.
	if !strings.Contains(lines[5], "a.txt") {
		t.Fatalf("expected diff response to mention a.txt: %s", lines[5])
	}

	// id=8: unknown resource must return JSON-RPC error -32602.
	var r8 map[string]any
	_ = json.Unmarshal([]byte(lines[7]), &r8)
	if r8["error"] == nil {
		t.Fatalf("expected JSON-RPC error for unknown resource, got %+v", r8)
	}
}
