# Changelog

## [Unreleased]

## [0.2.0] - 2026-12-27

### Added
- **Reflink-First CoW Storage (`internal/storage`, `internal/probe`)**: Auto-negotiates Linux `ioctl(FICLONE)` on Btrfs/XFS with portable snapshot fallback, plus `forkbox doctor` host capability probing.
- **Base Manifest & 3-Way Diff/Apply (`internal/manifest`)**: Ignore-aware unified diffing and 3-way host-drift conflict checks (exit `3` on conflict, atomic writes, masked `.env`/key preservation).
- **Adaptive Containment (`internal/runtime`)**: Layered Linux `bwrap` namespace isolation (`--unshare-pid --unshare-ipc --unshare-net`), native Linux **Landlock LSM** trampoline (`--tier=landlock`) with `rlimits` (`--max-mem-mb`, `--max-cpu-sec`), sensitive env scrubbing, and `-pgid` + `PR_SET_PDEATHSIG` process-group reaping.
- **Parallel Trial Arena (`internal/race`, `forkbox race`)**: Runs N candidate commands concurrently in sibling CoW sandboxes against a shared `--verify` gate, ranks winners deterministically, and optionally drops losers.
- **Zero-Dependency Single-Tool MCP Server (`internal/mcpserver`, `forkbox mcp`, `forkbox mcp-config`)**: Exposes `forkbox(action=...)`, native MCP Resources (`forkbox://doctor`, `forkbox://sandboxes`), and `--allow-root` directory confinement.
- **Declarative `.forkbox.toml` Policy (`internal/config`)**: Optional repo-level defaults for driver, network, TTL, secret masking, allowlisted env vars, resource limits, and race verification.
