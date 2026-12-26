# Forkbox

**Millisecond Copy-on-Write ephemeral workspace sandboxes & parallel trial arenas for AI coding agents.**

Letting autonomous agents run arbitrary shell commands, install packages, mutate databases, or try risky multi-file refactors directly in your live checkout is dangerous and messy—while spinning up full Docker images per attempt is too slow for tight inner-loop iteration.

`forkbox` gives agents instant, disposable **filesystem + process forks** of any local project directory: try bold changes (or race 3 strategies in parallel), verify tests in isolation, inspect the exact clean diff, and `apply` only what passes—or `drop` in milliseconds with zero residue.

## Core Capabilities (Planned)

- **Adaptive CoW Storage Backends**: Auto-negotiates the fastest zero-copy backend on the host (`OverlayFS` / `fuse-overlayfs` -> `Btrfs/XFS FICLONE reflink` -> fast Git-aware snapshot fallback) while reusing read-only heavy caches (`node_modules`, `.venv`, Cargo target) safely without mutating the source tree.
- **Lightweight Linux Process Isolation**: Runs commands inside unprivileged user/mount/PID/UTS/net namespaces (`MS_PRIVATE`, optional network off by default during tests, masked secret files).
- **Parallel Agent Arena (`forkbox race`)**: Clones N sibling sandboxes from the same base state, executes candidate patches/commands concurrently, runs a verification gate (`make check`), and ranks clean winners.
- **Surgical Diff & Atomic Apply**: Computes clean unified diffs excluding ephemeral build artifacts and applies verified file mutations back to the host workspace atomically.

## Documentation

- Architecture & Phased Roadmap: `docs/ARCHITECTURE.md`
- Agent Development Rules: `AGENTS.md`

## Development

```bash
make check
make build
```
