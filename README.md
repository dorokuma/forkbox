<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/hero-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/hero-light.svg">
  <img src="assets/hero-light.svg" alt="forkbox: fork fast, race ideas, merge what passes. Three copy-on-write trials share a host workspace; the winner returns through a checked apply." width="100%">
</picture>

<p align="center"><strong>Disposable copy-on-write workspaces for AI coding agents. Try edits in parallel, compare verified results, and bring the chosen patch back to your checkout.</strong></p>

**English** · [简体中文](README.zh-CN.md)

[Features](#features) · [Installation](#installation) · [Quick Start](#quick-start) · [Arena](#arena) · [Commands](#commands) · [MCP](#mcp-integration) · [Configuration](#configuration) · [Security](#security--trust-boundaries) · [Development](#development)

</div>

Fork a local project, run commands in a separate workspace, then inspect an ignore-aware unified diff. In the normal `forkbox` sandbox workflow, sandbox edits merge back into your checkout only when you explicitly run `apply` (commands under non-`bwrap` tiers can still write directly to host paths; see [Security](#security--trust-boundaries)). Discard a trial with `drop`.

## Features

| Capability | What you get |
| :--- | :--- |
| **Fork without copying unchanged blocks**<br>Each file tries a Linux `FICLONE` reflink first (for example on Btrfs and XFS), then falls back to a regular file copy when reflinks are unsupported. | **Isolation that adapts to your host**<br>The fallback order is `bwrap` → Linux Landlock when the kernel supports it → guarded subprocess (`guarded` has no filesystem write boundary). Landlock adds optional memory and CPU limits. |
| **Keep credentials out of the clone**<br>Default exclusions cover `.env` files, private keys, and `.secrets/`; sensitive environment variables are scrubbed. The `bwrap` tier also hides the live checkout and user credential directories. | **Check before applying**<br>A base manifest filters build artifacts and `.gitignore` noise from diffs. Apply rejects symlink parent directories and blocks new or updated symlinks whose targets are absolute or escape the workspace. Host drift exits `3` before any changes; `--force` skips only the host drift check, never path or symlink safety checks. |
| **Race candidate patches**<br>Run sibling sandboxes concurrently with a shared `--verify` command. Passing candidates rank by fewer changed lines, then shorter duration; optionally drop losers. | **One MCP tool, every sandbox action**<br>Use `forkbox(action=...)` plus `forkbox://doctor` and `forkbox://sandboxes` resources. Scope workspace access with `--allow-root`. |

`diff` and `apply` always ignore common directories such as `.git`, `node_modules`, `target`, and `.venv`, and read only the root `.gitignore` with simplified matching (no `!` negation or `**`). Changes in ignored paths are not carried back to your checkout.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/arena-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/arena-light.svg">
  <img src="assets/arena-light.svg" alt="Arena workflow: clone a base with secrets excluded, run candidates in parallel under --verify, and report a ranked winner ID. Inspect the winner with forkbox diff and run apply explicitly with a three-way conflict check. Scores are illustrative." width="100%">
</picture>

## Installation

### Go Install

Requires Go 1.21 or newer. The static binary needs no C compiler or third-party Go dependencies:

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

For Linux namespace isolation, install `bubblewrap` (`bwrap`) and enable user namespaces. Run `forkbox doctor` to see available storage and isolation tiers; reflinks require filesystem support.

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

## Arena

Run several candidate patches against the same verification command:

```bash
forkbox race \
  --cmd "minimal::echo good > file.txt" \
  --cmd "verbose::printf 'good\nline2\n' > file.txt" \
  --cmd "broken::echo wrong > file.txt" \
  --verify 'head -n 1 file.txt | grep -qx good' \
  --drop-losers
```

`minimal` passes with fewer changed lines than `verbose`; `broken` fails verification. Race reports the winning sandbox ID but does not apply it. Inspect it with `forkbox diff <winner-id>`, then run `forkbox apply <winner-id>` when you are ready. Diagram scores illustrate the ranking, not benchmark results.

## Commands

| Workflow | Command | Purpose |
| :--- | :--- | :--- |
| Diagnose | `forkbox doctor` | Probe reflinks, `bwrap` usability, and Linux Landlock ABI |
| Create | `forkbox fork` | Fork a workspace (`--cwd`, `--name`, `--driver`, `--net`, `--ttl`) |
| Run | `forkbox exec <id> -- <cmd...>` | Run inside a sandbox (`--tier`, `--net`, `--timeout`, `--allow-env`) |
| Compare | `forkbox race` | Verify and rank parallel candidates in sibling sandboxes |
| Inspect | `forkbox list` | List active and expired sandboxes |
| Inspect | `forkbox diff <id>` | Show an ignore-aware unified diff (`--stat` for summary) |
| Finish | `forkbox apply <id>` | Check host drift, then apply (`--dry-run`, `--force`) |
| Finish | `forkbox drop <id>` | Remove a sandbox (`--expired` or `--all` for batch cleanup) |
| Connect | `forkbox mcp` | Start the stdio MCP server (`--allow-root` to confine workspaces) |
| Connect | `forkbox mcp-config` | Print an MCP client configuration snippet |

Sandbox commands (`doctor`, `fork`, `exec`, `list`, `diff`, `apply`, `drop`, and `race`) support `--json` for machine-readable output. Use the global `--state-dir <dir>` before the command to override storage, for example `forkbox --state-dir /tmp/forkbox list`. MCP uses its protocol output; `mcp-config` already prints JSON.

## MCP Integration

Print an MCP client configuration scoped to your workspace root:

```bash
forkbox mcp-config --allow-root /path/to/workspace
```

Add the generated `mcpServers` entry to your client's configuration. The server exposes one `forkbox(action=...)` tool and two resources: `forkbox://doctor` and `forkbox://sandboxes`.

With `--allow-root`, `fork`, `race`, `list`, `exec`, `diff`, `apply`, `drop`, and `forkbox://sandboxes` are restricted to sandboxes whose source directories sit under that root.

## Configuration

Place an optional `.forkbox.toml` in the project root. CLI flags take precedence over the file values used by that command:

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

Fork uses `driver`, `net`, `ttl`, and `mask_secrets`. Race uses `driver`, `net`, `allow_env`, resource limits, and `verify`, and always excludes secrets. For `exec`, set environment exceptions and limits explicitly with `--allow-env CI,GOFLAGS`, `--max-mem-mb`, and `--max-cpu-sec`.

`tier` and `timeout` in `.forkbox.toml` currently have no effect: no CLI subcommand reads them, so `exec` and `race` need `--tier` and `--timeout` on the command line. Although listed under `[sandbox]`, `allow_env`, `max_mem_mb`, and `max_cpu_sec` are read from the file only by `race`; `exec` requires the corresponding command-line flags.

## Security & Trust Boundaries

- **Local containment, not a multi-tenant VM.** Use a hardware-virtualized MicroVM for untrusted multi-tenant execution. A successful test is not a security review of the patch.
- **Credentials depend on the isolation tier.** Default clones omit secret files and commands scrub sensitive environment variables unless explicitly allowed. `bwrap` additionally hides the live checkout and known user credential locations, including SSH, cloud, GitHub, Docker, and Kubernetes credentials, while still exposing the host root read-only. Landlock restricts writes but permits host reads; guarded execution adds no filesystem boundary. No tier guarantees that every host secret is unreachable.
- **Paths and conflicts are checked.** Fork refuses `/` and does not dereference symlinks during cloning. Apply rejects symlink parent directories and blocks new or updated symlinks whose targets are absolute or escape the workspace; `--force` skips only the host drift check, never path or symlink safety checks. Host drift returns exit `3` without partial writes from that conflict. Use `--dry-run` to inspect first.
- **Platform support differs.** Linux supports `bwrap`, Landlock (`--tier=landlock`), `FICLONE`, and process-group reaping with `PR_SET_PDEATHSIG`. macOS and other platforms use portable snapshots and guarded subprocesses. Network isolation (`loopback` or `none`) is enforced by the namespace tier, not the fallbacks.

## Development

```bash
make check   # gofmt, go vet, CGO_ENABLED=0 build, go test -race; staticcheck if installed
make build   # build static binary at ./dist/forkbox
```

See [Architecture](docs/ARCHITECTURE.md) for design details and [Changelog](CHANGELOG.md) for release notes.

## License

MIT. See [LICENSE](LICENSE).
