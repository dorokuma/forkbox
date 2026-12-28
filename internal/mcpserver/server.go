package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dorokuma/forkbox/internal/manifest"
	"github.com/dorokuma/forkbox/internal/race"
	"github.com/dorokuma/forkbox/internal/sandbox"
	"github.com/dorokuma/forkbox/internal/storage"
)

const (
	ProtocolVersion = "2024-11-05"
	ServerVersion   = "0.2.0"
)

// Config controls the forkbox stdio MCP server.
type Config struct {
	Manager   *sandbox.Manager
	AllowRoot string // Optional absolute root path confinement for fork/race source_dir.
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// RunStdio serves MCP JSON-RPC 2.0 over in/out until EOF or ctx cancellation.
func RunStdio(ctx context.Context, cfg Config, in io.Reader, out io.Writer) error {
	if cfg.Manager == nil {
		return errors.New("mcpserver: nil manager")
	}
	allowRoot := ""
	if strings.TrimSpace(cfg.AllowRoot) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(cfg.AllowRoot))
		if err != nil {
			return fmt.Errorf("resolve allow_root: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		allowRoot = filepath.Clean(abs)
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)

	lineCh := make(chan string)
	errCh := make(chan error, 1)
	go func() {
		defer close(lineCh)
		for sc.Scan() {
			lineCh <- sc.Text()
		}
		if err := sc.Err(); err != nil {
			errCh <- err
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errCh:
			return err
		case line, ok := <-lineCh:
			if !ok {
				return nil
			}
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var req rpcRequest
			if err := json.Unmarshal([]byte(line), &req); err != nil {
				_ = enc.Encode(rpcResponse{
					JSONRPC: "2.0",
					Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
				})
				continue
			}
			// Notifications have no ID and expect no response.
			if len(req.ID) == 0 || string(req.ID) == "null" {
				continue
			}
			resp := handleRequest(ctx, cfg.Manager, allowRoot, req)
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
}

func handleRequest(ctx context.Context, mgr *sandbox.Manager, allowRoot string, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "forkbox",
					"version": ServerVersion,
				},
			},
		}

	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": []map[string]any{toolDefinition()},
			},
		}

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}}
		}
		if params.Name != "forkbox" {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "unknown tool: " + params.Name}}
		}
		res, isErr := dispatchTool(ctx, mgr, allowRoot, params.Arguments)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": res},
				},
				"isError": isErr,
			},
		}

	case "resources/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resources": []map[string]any{
					{
						"uri":         "forkbox://doctor",
						"name":        "Forkbox Host Capabilities",
						"description": "Verified CoW storage driver, bwrap, and Landlock ABI status",
						"mimeType":    "application/json",
					},
					{
						"uri":         "forkbox://sandboxes",
						"name":        "Active Sandboxes",
						"description": "List of active and expired ephemeral workspace forks",
						"mimeType":    "application/json",
					},
				},
			},
		}

	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params"}}
		}
		switch params.URI {
		case "forkbox://doctor":
			b, _ := json.MarshalIndent(mgr.Doctor(), "", "  ")
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"contents": []map[string]any{
						{"uri": params.URI, "mimeType": "application/json", "text": string(b)},
					},
				},
			}
		case "forkbox://sandboxes":
			recs, err := listAllowedSandboxes(mgr, allowRoot)
			if err != nil {
				return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32603, Message: err.Error()}}
			}
			b, _ := json.MarshalIndent(recs, "", "  ")
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"contents": []map[string]any{
						{"uri": params.URI, "mimeType": "application/json", "text": string(b)},
					},
				},
			}
		default:
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "Resource not found: " + params.URI}}
		}

	default:
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found: " + req.Method}}
	}
}

func toolDefinition() map[string]any {
	return map[string]any{
		"name":        "forkbox",
		"description": "Manage millisecond CoW ephemeral workspace sandboxes and parallel trial arenas. Actions: doctor, fork, exec, list, diff, apply, drop, race.",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{"doctor", "fork", "exec", "list", "diff", "apply", "drop", "race"},
				},
				"id":          map[string]any{"type": "string", "description": "Sandbox ID or alias name"},
				"name":        map[string]any{"type": "string", "description": "Optional alias for fork"},
				"source_dir":  map[string]any{"type": "string", "description": "Absolute host workspace path to fork or race"},
				"driver":      map[string]any{"type": "string", "enum": []string{"auto", "reflink", "snapshot"}},
				"net":         map[string]any{"type": "string", "enum": []string{"loopback", "none", "host"}},
				"tier":        map[string]any{"type": "string", "enum": []string{"auto", "namespace", "landlock", "guarded"}},
				"command":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Command argv for exec"},
				"candidates":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Shell commands for parallel race"},
				"verify":      map[string]any{"type": "string", "description": "Verification shell command for race"},
				"timeout_sec": map[string]any{"type": "integer", "description": "Execution timeout in seconds"},
				"dry_run":     map[string]any{"type": "boolean", "description": "Dry-run 3-way conflict check on apply"},
				"force":       map[string]any{"type": "boolean", "description": "Override 3-way drift conflict on apply"},
				"drop_losers": map[string]any{"type": "boolean", "description": "Drop non-winning sandboxes after race"},
				"expired":     map[string]any{"type": "boolean", "description": "Drop all expired sandboxes"},
				"all":         map[string]any{"type": "boolean", "description": "Drop all sandboxes"},
			},
		},
	}
}

func dispatchTool(ctx context.Context, mgr *sandbox.Manager, allowRoot string, args map[string]any) (string, bool) {
	action := strArg(args, "action")
	switch action {
	case "doctor":
		return marshalResult(mgr.Doctor()), false

	case "list":
		recs, err := listAllowedSandboxes(mgr, allowRoot)
		if err != nil {
			return "error: " + err.Error(), true
		}
		return marshalResult(recs), false

	case "fork":
		src := strArg(args, "source_dir")
		if err := validateAllowedSource(src, allowRoot); err != nil {
			return "error: " + err.Error(), true
		}
		rec, err := mgr.Fork(sandbox.ForkOptions{
			SourceDir:     src,
			Name:          strArg(args, "name"),
			Driver:        storage.DriverKind(strArg(args, "driver")),
			Net:           sandbox.NetMode(strArg(args, "net")),
			MaskSensitive: true,
		})
		if err != nil {
			return "error: " + err.Error(), true
		}
		return marshalResult(rec), false

	case "exec":
		id := strArg(args, "id")
		cmd := strSliceArg(args, "command")
		if id == "" || len(cmd) == 0 {
			return "error: exec requires id and command", true
		}
		if err := validateAllowedSandboxID(mgr, id, allowRoot); err != nil {
			return "error: " + err.Error(), true
		}
		timeout := 5 * time.Minute
		if s := intArg(args, "timeout_sec"); s > 0 {
			timeout = time.Duration(s) * time.Second
		}
		res, err := mgr.Exec(ctx, id, sandbox.ExecInput{
			Command: cmd,
			Net:     sandbox.NetMode(strArg(args, "net")),
			Tier:    strArg(args, "tier"),
			Timeout: timeout,
		})
		if err != nil {
			return "error: " + err.Error(), true
		}
		return marshalResult(res), false

	case "diff":
		id := strArg(args, "id")
		if id == "" {
			return "error: diff requires id", true
		}
		if err := validateAllowedSandboxID(mgr, id, allowRoot); err != nil {
			return "error: " + err.Error(), true
		}
		rep, err := mgr.Diff(id)
		if err != nil {
			return "error: " + err.Error(), true
		}
		return marshalResult(rep), false

	case "apply":
		id := strArg(args, "id")
		if id == "" {
			return "error: apply requires id", true
		}
		if err := validateAllowedSandboxID(mgr, id, allowRoot); err != nil {
			return "error: " + err.Error(), true
		}
		res, err := mgr.Apply(id, manifest.ApplyOptions{
			DryRun: boolArg(args, "dry_run"),
			Force:  boolArg(args, "force"),
		})
		if err != nil {
			if res != nil {
				return marshalResult(map[string]any{"error": err.Error(), "result": res}), true
			}
			return "error: " + err.Error(), true
		}
		return marshalResult(res), false

	case "drop":
		switch {
		case boolArg(args, "all"):
			recs, err := listAllowedSandboxes(mgr, allowRoot)
			if err != nil {
				return "error: " + err.Error(), true
			}
			dropped := []string{}
			for _, rec := range recs {
				if err := mgr.Drop(rec.ID); err != nil {
					return "error: " + err.Error(), true
				}
				dropped = append(dropped, rec.ID)
			}
			return marshalResult(map[string]any{"dropped": dropped}), false
		case boolArg(args, "expired"):
			recs, err := listAllowedSandboxes(mgr, allowRoot)
			if err != nil {
				return "error: " + err.Error(), true
			}
			dropped := []string{}
			for _, rec := range recs {
				if rec.Expired {
					if err := mgr.Drop(rec.ID); err != nil {
						return "error: " + err.Error(), true
					}
					dropped = append(dropped, rec.ID)
				}
			}
			return marshalResult(map[string]any{"dropped": dropped}), false
		default:
			id := strArg(args, "id")
			if id == "" {
				return "error: drop requires id, expired=true, or all=true", true
			}
			if err := validateAllowedSandboxID(mgr, id, allowRoot); err != nil {
				return "error: " + err.Error(), true
			}
			if err := mgr.Drop(id); err != nil {
				return "error: " + err.Error(), true
			}
			return marshalResult(map[string]any{"dropped": []string{id}}), false
		}

	case "race":
		src := strArg(args, "source_dir")
		if err := validateAllowedSource(src, allowRoot); err != nil {
			return "error: " + err.Error(), true
		}
		rawCands := strSliceArg(args, "candidates")
		if len(rawCands) == 0 {
			return "error: race requires non-empty candidates", true
		}
		cands := make([]race.Candidate, 0, len(rawCands))
		for i, c := range rawCands {
			cands = append(cands, race.Candidate{Label: fmt.Sprintf("cand-%d", i+1), Command: c})
		}
		timeout := 5 * time.Minute
		if s := intArg(args, "timeout_sec"); s > 0 {
			timeout = time.Duration(s) * time.Second
		}
		rep, err := race.Run(ctx, mgr, race.Options{
			SourceDir:     src,
			Candidates:    cands,
			VerifyCmd:     strArg(args, "verify"),
			Driver:        storage.DriverKind(strArg(args, "driver")),
			Net:           sandbox.NetMode(strArg(args, "net")),
			Tier:          strArg(args, "tier"),
			MaskSensitive: true,
			Timeout:       timeout,
			DropLosers:    boolArg(args, "drop_losers"),
		})
		if err != nil {
			return "error: " + err.Error(), true
		}
		return marshalResult(rep), false

	default:
		return "error: unknown action: " + action, true
	}
}

func validateAllowedSource(src, allowRoot string) error {
	src = strings.TrimSpace(src)
	if src == "" || !filepath.IsAbs(src) {
		return errors.New("source_dir must be an absolute path")
	}
	clean := filepath.Clean(src)
	if clean == "/" {
		return errors.New("refusing to fork root filesystem /")
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = filepath.Clean(resolved)
	}
	if allowRoot != "" {
		if clean != allowRoot && !strings.HasPrefix(clean, allowRoot+string(os.PathSeparator)) {
			return fmt.Errorf("source_dir %q is outside allowed root %q", clean, allowRoot)
		}
	}
	return nil
}

func marshalResult(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

func strArg(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[k].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func boolArg(m map[string]any, k string) bool {
	if m == nil {
		return false
	}
	if v, ok := m[k].(bool); ok {
		return v
	}
	return false
}

func intArg(m map[string]any, k string) int {
	if m == nil {
		return 0
	}
	if v, ok := m[k].(float64); ok {
		return int(v)
	}
	return 0
}

func strSliceArg(m map[string]any, k string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[k].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func listAllowedSandboxes(mgr *sandbox.Manager, allowRoot string) ([]*sandbox.Record, error) {
	all, err := mgr.List()
	if err != nil {
		return nil, err
	}
	if allowRoot == "" {
		return all, nil
	}
	out := make([]*sandbox.Record, 0, len(all))
	for _, rec := range all {
		if validateAllowedSource(rec.SourceDir, allowRoot) == nil {
			out = append(out, rec)
		}
	}
	return out, nil
}

func validateAllowedSandboxID(mgr *sandbox.Manager, id, allowRoot string) error {
	if allowRoot == "" {
		return nil
	}
	rec, err := mgr.Get(id)
	if err != nil {
		return err
	}
	return validateAllowedSource(rec.SourceDir, allowRoot)
}
