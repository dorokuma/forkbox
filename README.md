<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/logo-light.svg">
  <img alt="forkbox logo" src="assets/logo-dark.svg" width="64" height="64">
</picture>

# forkbox

**Local copy-on-write workspace sandbox and parallel trial runner that lets AI coding agents test risky edits without touching your live checkout.**

[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?style=flat-square&labelColor=18181b&logo=go)](go.mod)
[![Zero Dependencies](https://img.shields.io/badge/Binary-Single%20Static%20(CGO%3D0)-22c55e?style=flat-square&labelColor=18181b)](#installation)
[![MCP Server](https://img.shields.io/badge/MCP-Single%20Tool%20%2B%20Resources-38bdf8?style=flat-square&labelColor=18181b)](#mcp-integration)
[![License: MIT](https://img.shields.io/badge/License-MIT-34d399?style=flat-square&labelColor=18181b)](LICENSE)

[Features](#features) · [Installation](#installation) · [Quick Start](#quick-start) · [Commands](#commands) · [MCP Integration](#mcp-integration) · [Configuration](#configuration) · [Development](#development)

**English** · [简体中文](README.zh-CN.md)

</div>

`forkbox` creates disposable workspace forks of a local project directory, runs agent commands or tests in isolation, computes a clean unified diff, and applies verified changes back to the host directory atomically. Failed trials drop cleanly with zero residue on your working tree.

## Features

- **Fast copy-on-write cloning**: Uses Linux `FICLONE` reflinks on Btrfs and XFS to clone workspaces without duplicating unchanged data blocks, and falls back automatically to a portable snapshot driver on other filesystems.
- **Adaptive Linux containment**: Runs commands inside `bubblewrap` (`bwrap`) namespaces (read-only root, private `/tmp`, isolated PID, IPC, and network namespaces) when available, falls back to Linux Landlock LSM with optional memory and CPU limits on AppArmor-restricted hosts, and uses a guarded subprocess with process-group reaping on other platforms.
- **Secret and credential isolation**: Omits `.env*`, private keys, and `.secrets/` directories from cloned sandboxes by default, scrubs sensitive environment variables, and masks the live host repository and user credential directories (`~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.config/gh`, `~/.docker`, `~/.kube`) inside `bwrap`.
- **Three-way conflict-checked apply**: Captures a base manifest at fork time so `forkbox diff` ignores build artifacts and `.gitignore` noise, while `forkbox apply` aborts with exit code `3` if host files changed since the fork.
- **Parallel trial arena**: `forkbox race` runs multiple candidate commands concurrently in sibling sandboxes, evaluates a shared `--verify` command, ranks passing candidates by minimal diff size and duration, and optionally drops losing sandboxes.
- **Single-tool MCP server**: Exposes all sandbox actions through one `forkbox(action=...)` MCP tool and two native MCP resources (`forkbox://doctor`, `forkbox://sandboxes`), with `--allow-root` directory confinement.

## Installation

### Go Install

Requires Go 1.21 or newer (no C compiler or third-party dependencies):

```bash
CGO_ENABLED=0 go install github.com/dorokuma/forkbox/cmd/forkbox@latest
```

### Build from Source

```bash
git clone https://github.com/dorokuma/forkbox.git
cd forkbox
make build
# Output: ./dist/forkbox
```

## Quick Start

```bash
# 1. Check host filesystem reflink, bwrap, and Landlock capabilities
forkbox doctor

# 2. Fork the current workspace into an isolated sandbox
forkbox fork --name trial-1

# 3. Run edits and tests inside the sandbox
forkbox exec trial-1 -- /bin/sh -c 'go test ./...'

# 4. Inspect the clean unified diff
forkbox diff trial-1 --stat

# 5. Apply verified changes atomically back to the host, or discard the fork
forkbox apply trial-1
forkbox drop trial-1
```

### Parallel Trial Arena (`forkbox race`)

Run several candidate patches concurrently against one verification gate:

```bash
forkbox race \
  --cmd "minimal::echo good > file.txt" \
  --cmd "verbose::printf 'good\nline2\n' > file.txt" \
  --cmd "broken::echo wrong > file.txt" \
  --verify 'head -n 1 file.txt | grep -qx good' \
  --drop-losers
```

## Commands

| Command | Purpose |
| :--- | :--- |
| `forkbox doctor` | Probe host reflink support, `bwrap` usability, and Linux Landlock ABI |
| `forkbox fork` | Create a workspace fork (`--cwd`, `--name`, `--driver`, `--net`, `--ttl`) |
| `forkbox exec <id> -- <cmd...>` | Execute a command inside the sandbox (`--tier`, `--net`, `--timeout`, `--allow-env`) |
| `forkbox list` | List active and expired sandboxes |
| `forkbox diff <id>` | Emit an ignore-aware unified diff (`--stat` for summary) |
| `forkbox apply <id>` | Run a three-way host drift check and apply changes atomically (`--dry-run`, `--force`) |
| `forkbox drop <id>` | Remove a sandbox (`--expired` or `--all` for batch cleanup) |
| `forkbox race` | Run candidate commands concurrently in sibling sandboxes and rank winners |
| `forkbox mcp` | Start the stdio MCP server (`--allow-root` to restrict allowed workspace roots) |
| `forkbox mcp-config` | Print an MCP client configuration snippet |

All commands accept `--json` for machine-readable output and `--state-dir <dir>` to override the sandbox storage location.

## MCP Integration

Print an MCP client configuration scoped to your workspace root:

```bash
forkbox mcp-config --allow-root /path/to/workspace
```

When `--allow-root` is set, the MCP server restricts `fork`, `race`, `list`, `exec`, `diff`, `apply`, `drop`, and `forkbox://sandboxes` strictly to sandboxes rooted under that directory.

## Configuration

Place an optional `.forkbox.toml` file in a repository root to set project defaults (CLI flags override file values):

```toml
[sandbox]
driver = "auto"        # auto | reflink | snapshot
net = "loopback"       # loopback | none | host
ttl = "2h"
mask_secrets = true
allow_env = ["CI", "GOFLAGS"]
max_mem_mb = 2048      # applied in landlock tier
max_cpu_sec = 300      # applied in landlock tier

[race]
verify = "make check"
```

## Security & Trust Boundaries

- **Local developer containment, not a multi-tenant VM**: `forkbox` protects your live checkout and host credentials during local agent iteration. For untrusted multi-tenant code execution, use a hardware-virtualized MicroVM runtime.
- **Symlink and path checks**: `forkbox fork` refuses `/` and never dereferences symlinks when cloning; `forkbox apply` rejects intermediate symlink parents, absolute symlinks, and relative symlinks escaping the host workspace.
- **Platform parity**: Linux supports `bwrap` namespaces, Landlock LSM (`--tier=landlock`), `FICLONE` reflinks, and process-group `PR_SET_PDEATHSIG` reaping. macOS and other platforms use the portable snapshot driver and guarded subprocess execution.

## Development

```bash
make check   # gofmt, go vet, CGO_ENABLED=0 build, go test -race, staticcheck
make build   # build static binary at ./dist/forkbox
```

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for architecture details and [CHANGELOG.md](CHANGELOG.md) for release notes.

## License

MIT. See [LICENSE](LICENSE).
