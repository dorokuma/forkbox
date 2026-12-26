# Forkbox Architecture & Roadmap

## 1. Motivation

AI coding agents perform best when they can **experiment fearlessly and verify empirically**. Today's local workflows force an uncomfortable trade-off:
- **Bare Host Execution**: Fast, shares existing toolchains/caches, but risks dirtying the working tree, port collisions, stray background daemons, accidental deletions, or `.env` exfiltration.
- **Heavy Containerization**: Strong isolation, but slow cold starts, duplicated dependency downloads, and awkward host-toolchain mismatches.

Forkbox bridges the gap with **millisecond CoW workspace branching + lightweight namespace containment**.

## 2. System Architecture

### 2.1 Storage Driver Layer (`internal/storage`)
Negotiates capabilities per filesystem at `forkbox fork` time:
1. **OverlayFS Driver (Primary on Linux)**:
   - `lowerdir`: Host project workspace (strictly read-only to the sandbox).
   - `upperdir` & `workdir`: Ephemeral per-sandbox directory under `$XDG_STATE_HOME/forkbox/sandboxes/<id>/`.
   - Uses kernel `overlay` inside an unprivileged user+mount namespace (Linux 5.11+ `userxattr`) or `fuse-overlayfs` fallback.
2. **Reflink Driver (Btrfs / XFS / APFS)**:
   - Instant `FICLONE` / `clonefile` copy-on-write directory tree clone for filesystems supporting reflinks without mount overhead.
3. **Snapshot Fallback Driver**:
   - Hardlink-readonly / copy-on-write manifest fallback for constrained environments and CI tests.

### 2.2 Isolation & Policy Layer (`internal/runtime`)
- **Mount Namespace**: `MS_REC | MS_PRIVATE` propagation; masks configured sensitive globs (`.env*`, `*.pem`, `.secrets/`) with empty tmpfs/devnull bind mounts unless explicitly permitted.
- **PID & IPC Namespace**: Ensures background child processes spawned by an agent test run die cleanly and deterministically when `forkbox exec` completes.
- **Network Policy**: Configurable `--net=host|none|loopback` (`loopback` default for hermetic test execution; `host` opt-in when fetching packages).
- **Ignore-Aware Diff Filter**: Distinguishes genuine source edits from build noise (`__pycache__`, `target/`, `node_modules/`, `.pytest_cache`) when producing `forkbox diff` and `forkbox apply`.

### 2.3 Lifecycle & CLI / MCP Surface

```text
[Host Workspace]
       │
       ├── forkbox fork ──► [Sandbox sb-a1] ──► exec "patch + make check" ──► PASS ──► apply ──► [Host Workspace]
       │
       └── forkbox fork ──► [Sandbox sb-a2] ──► exec "alt patch"          ──► FAIL ──► drop (0ms cleanup)
```

Commands:
- `forkbox fork [--cwd <dir>] [--name <alias>] [--ttl 2h]`: Mint an instant sandbox ID.
- `forkbox exec <id> [--net=loopback] -- <cmd...>`: Run command inside isolated namespace rooted at the CoW view.
- `forkbox diff <id> [--stat]`: Emit clean git-compatible unified diff of mutated tracked/unignored files.
- `forkbox apply <id> [--check-clean]`: Verify base files haven't drifted (3-way conflict check) and apply patch atomically to host workspace.
- `forkbox drop <id> [--all-expired]`: Tear down processes, mounts, and upperdir storage.
- `forkbox race --count N --verify "make check" ...`: Parallel arena runner for multi-agent/multi-hypothesis verification.
- `forkbox mcp`: Stdio MCP server exposing `sandbox_fork`, `sandbox_exec`, `sandbox_diff`, `sandbox_apply`, `sandbox_drop`.

## 3. Phased Roadmap

- **Phase 1 (v0.1 — CoW Engine, Lifecycle CLI & Leak-Free Cleanup)**:
  - Storage driver abstraction (`overlay` userns + `reflink` + test snapshot), `fork/exec/diff/apply/drop`, secret-mask bind mounts, TTL garbage collector.
- **Phase 2 (v0.2 — Hermetic Process/Net Containment & MCP Server)**:
  - Full PID/Net loopback namespace isolation, resource limits (cgroups v2 / rlimits), stdio MCP server integration for coding agents.
- **Phase 3 (v0.3 — Parallel Arena & Ephemeral Service Companions)**:
  - `forkbox race` concurrent evaluator + lightweight SQLite/Postgres ephemeral data-dir CoW cloning for full-stack integration tests.
- **Phase 4 (v1.0 — Policy-as-Code & Cross-Platform Driver Maturity)**:
  - Declarative `.forkbox.toml` repo profiles, audit logs, macOS `clonefile` + sandbox-exec parity.
