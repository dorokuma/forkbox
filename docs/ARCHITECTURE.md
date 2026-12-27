# Forkbox Architecture & Roadmap

## 1. Motivation

AI coding agents perform best when they can **experiment fearlessly and verify empirically**. Existing local workflows force a poor trade-off (see `docs/RESEARCH.md` for full competitive analysis):
- **Bare Host / `git worktree` Execution**: Fast, but risks dirtying the live tree, `.git/index.lock` races across parallel agents, port collisions, stray background daemons, `.env` exfiltration, and re-installing `node_modules`/`.venv` per worktree.
- **Heavy Containers / MicroVMs**: Strong multi-tenant isolation, but slow image builds, duplicated dependencies, and host-toolchain mismatches.
- **In-Place Sandboxes (`bwrap` / `landlock`)**: Fence commands well, but mutate the live checkout directly — no instant rollback, no parallel A/B racing, no 3-way conflict-checked apply.

Forkbox fills this exact gap: **Reflink-first millisecond CoW workspace forks + adaptive Linux containment + 3-way surgical `diff`/`apply` + parallel `race` arena**, delivered as a zero-CGO single Go binary.

## 2. System Architecture

### 2.1 CoW Storage Driver Layer (`internal/storage`)
Auto-negotiates the safest, fastest zero-copy backend per host filesystem at `forkbox fork` time:
1. **Reflink Driver (Primary — Btrfs / XFS `ioctl(FICLONE)`, macOS APFS `clonefile`)**:
   - Instant extent-sharing directory clone into `$XDG_STATE_HOME/forkbox/sandboxes/<id>/work/`.
   - **Why primary**: Completely decoupled directory tree — bare-metal native I/O, zero OverlayFS `ESTALE`/torn-read corruption when the host edits files, zero whiteout/opaque-dir diff bugs, zero root/AppArmor userns mount friction, and safe CoW cloning of `node_modules`/`.venv`/`target/`.
2. **Manifest Snapshot Driver (Universal Portable Fallback — ext4 / tmpfs / CI)**:
   - Fast parallel copy with `.git/objects` read-only hardlink/skip optimization and configurable heavy-cache read-only bind or copy-on-write, ensuring 100% deterministic behavior on every Linux/macOS filesystem.
3. **Immutable-Base OverlayFS Driver (Optional Linux Acceleration on ext4)**:
   - Used *only* against an immutable read-only base snapshot (never a live mutable host directory) when kernel ≥ 6.2 unprivileged `userxattr` OverlayFS is verified healthy by `forkbox doctor`.

### 2.2 Base Tree Manifest & 3-Way Diff/Apply Engine (`internal/diff`)
- At `forkbox fork` time, Forkbox records a compact **Base Manifest** (`manifest.json`: relative path, mode, size, mtime, SHA-256 / symlink target) excluding configured noise globs (`.git/`, `node_modules/`, `target/`, `.venv/`, `__pycache__/`, plus `.gitignore` rules).
- **`forkbox diff <id>`**: Compares `sandbox/work` against the Base Manifest (never relies on raw OverlayFS whiteouts) to emit clean git-compatible unified diffs covering creations, edits, deletions, renames, executable-bit changes, and symlinks.
- **`forkbox apply <id>`**: Performs a **3-way drift check** (`base manifest` vs `live host` vs `sandbox`). If any target host file changed since `fork`, `apply` aborts cleanly without partial writes (unless `--force` is specified); otherwise writes temp files + `fsync` + atomic rename.

### 2.3 Adaptive Containment & Policy Layer (`internal/runtime`)
Gracefully adapts to host kernel/AppArmor capabilities and always reports the active containment tier:
1. **Tier 1 — Namespace Containment (Linux `bwrap` / native `CLONE_NEWUSER|NEWNS|NEWPID|NEWNET`)**:
   - Private mount namespace (`MS_REC | MS_PRIVATE`) exposing only the sandbox workdir as writable, host toolchains read-only, and masking sensitive globs (`.env*`, `*.pem`, `*.key`, `.secrets/`) with `/dev/null` or empty tmpfs unless explicitly allowed (`--allow-secret`).
   - PID namespace + `PR_SET_PDEATHSIG` ensures zero leaked background daemons.
   - Network policy: `--net=none|loopback|host` (`loopback` default so parallel tests never collide on ports or exfiltrate data; `host` opt-in for package installs).
2. **Tier 2 — Landlock LSM + Process-Group Reaper Fallback (Ubuntu 24.04+ AppArmor-restricted hosts)**:
   - Enforces kernel-level path write restrictions (write limited to sandbox workdir + sandbox tmpdir) and scrubs sensitive env vars, plus `setpgid` + process-group `SIGKILL` on exit/timeout.
3. **Tier 3 — Guarded Subprocess Fallback**:
   - Isolated `cwd`, private `TMPDIR`/`HOME` overlay, secret-env scrubbing, wall-clock timeout, and strict process-group reaping (clearly surfaced in `doctor` and `exec` metadata).

### 2.4 Lifecycle, Arena & CLI / MCP Surface

```text
[Host Workspace] (untouched; Base Manifest captured)
       │
       ├── forkbox fork ──► [Sandbox sb-a1 (Reflink CoW)] ──► exec "patch + make check" ──► PASS ──► 3-way apply ──► [Host]
       │
       └── forkbox fork ──► [Sandbox sb-a2 (Reflink CoW)] ──► exec "alt patch"          ──► FAIL ──► drop (ms cleanup)
```

Commands:
- `forkbox doctor [--json]`: Probes host FS (`FICLONE` support), kernel/AppArmor userns, `bwrap`, Landlock, and prints active storage + containment tiers.
- `forkbox fork [--cwd <dir>] [--name <alias>] [--ttl 2h] [--driver auto|reflink|snapshot]`: Mints an instant CoW sandbox + Base Manifest.
- `forkbox exec <id> [--net=loopback|none|host] [--timeout 5m] [--allow-secret <glob>] -- <cmd...>`: Runs command inside adaptive containment rooted at the sandbox.
- `forkbox diff <id> [--stat] [--json]`: Emits ignore-aware unified diff against Base Manifest.
- `forkbox apply <id> [--dry-run] [--force]`: 3-way drift-checked atomic apply back to host workspace.
- `forkbox drop <id> | --expired | --all`: Reaps any live process groups and removes sandbox state cleanly.
- `forkbox race --count N --verify "<cmd>" --cmd "<c1>" --cmd "<c2>" ...`: Spawns N sibling sandboxes from one base, runs candidates in parallel with isolated loopback nets, evaluates verification gates, and ranks clean winners.
- `forkbox mcp`: Single-tool multiplexed stdio MCP server (`forkbox` action router: `fork`, `exec`, `diff`, `apply`, `drop`, `race`, `list`, `doctor`).

## 3. Phased Roadmap

- **Phase 1 (v0.1 — Reflink/Snapshot CoW Engine, Manifest Diff/Apply & Lifecycle CLI)**:
  - `doctor` capability prober, Reflink (`FICLONE`) + Snapshot storage drivers, Base Manifest + ignore-aware 3-way `diff`/`apply`, secret-masking & process-group reaping, `fork/exec/list/diff/apply/drop`, TTL GC.
- **Phase 2 (v0.2 — Adaptive Linux Containment & Single-Tool MCP Server)**:
  - `bwrap`/userns mount+PID+loopback-net driver + Landlock LSM fallback + `rlimits`, stdio MCP server with structured JSON/text responses and path confinement.
- **Phase 3 (v0.3 — Parallel Agent Arena `forkbox race` & Ephemeral DB Cloning)**:
  - Concurrent N-way `race` runner with verification scoring, diff comparison, and CoW SQLite/data-dir cloning for full-stack tests.
- **Phase 4 (v1.0 — Policy-as-Code & Cross-Platform Parity)**:
  - Declarative `.forkbox.toml` repo profiles, audit logs, macOS APFS `clonefile` + Seatbelt parity.
