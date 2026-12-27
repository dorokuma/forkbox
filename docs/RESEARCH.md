# Forkbox Competitor & Mechanism Research (2025–2026)

Before writing core implementation code, we audited the leading open-source sandboxes, agent harnesses, and Linux/macOS Copy-on-Write (CoW) primitives to identify what works in production and which architectural traps to avoid.

## 1. Competitive Landscape Matrix

| Category / Project | Isolation Mechanism | Cold Start | Strengths | Critical Weaknesses / Traps |
|---|---|---|---|---|
| **Firecracker MicroVMs** (E2B OS, OpenSandbox, Microsandbox) | Hardware KVM + dedicated guest kernel | ~60–200 ms (warm snapshot) | Strongest multi-tenant boundary; full memory+disk pause/resume | Requires KVM + guest rootfs images; cannot reuse host toolchains (`go`, `cargo`, `node`) or live repo caches seamlessly |
| **Container Sandboxes** (Daytona [archived OSS], Kata, gVisor, Docker) | OCI container / userspace kernel / lightweight VM | ~300 ms–5 s | Familiar OCI images; good K8s integration | Heavy image sync; host-toolchain mismatch; Daytona OSS repo frozen/archived |
| **Claude Code (`sandbox-runtime` / `bwrap`)** | Linux `bubblewrap` (user/mount/PID/net ns) + macOS Seatbelt + domain proxy | <10 ms | Clear spatial filesystem fencing; native host toolchain speed | **Ubuntu 24.04+ AppArmor blocks unprivileged userns**; wraps shell commands only, not CoW workspace branching or clean diff/apply |
| **Codex CLI (`codex-linux-sandbox`)** | Linux **Landlock LSM + seccomp BPF** + macOS Seatbelt | <5 ms | Near-zero overhead; works without mount namespaces; enforces read-only `.git` directly | Requires Linux ≥ 5.13; mutates the live host workspace in-place (no parallel branching or rollback); cryptic syscall-denial debugging |
| **Git Worktrees** | Shared `.git` DB + separate working dirs | ~20–100 ms | Native Git workflow; zero history duplication | **Shared `.git` `index.lock` / ref races** under parallel agents; zero process/port/RAM isolation; drops untracked caches (`node_modules`, `.venv`, `target/`) |
| **Native Kernel OverlayFS (v5.11+)** | VFS union mount (`lowerdir` + `upperdir`) in userns | <10 ms | Near-native I/O; instant mount | **Torn-read / `ESTALE` corruption** if `lowerdir` is a live mutable host repo; complex whiteout (`char 0:0`) & opaque xattr (`user.overlay.opaque`) diff traps; historical kernel LPE surface (CVE-2023-0386) |
| **fuse-overlayfs** | Userspace FUSE union mount | ~20 ms | Works on older kernels (≥ 4.18) and rootless setups | Severe I/O slowdown under `npm`/`cargo`/grep workloads due to FUSE context switches |
| **Reflink CoW (`FICLONE` / `clonefile`)** | Filesystem extent sharing (Btrfs, XFS, APFS) | ~5–30 ms | **Bare-metal native I/O**; completely decoupled directories; zero whiteout/torn-read bugs; zero root/AppArmor mount friction | Requires reflink-capable FS (Btrfs/XFS/APFS); must never mutate shared caches in-place; needs graceful fallback on ext4 |

## 2. Five Production Pitfalls That Shape Forkbox

1. **Never mount OverlayFS over a live mutable host repo (`lowerdir=<repo>`)**: Linux OverlayFS requires immutable lower layers; host edits during a sandbox run cause torn reads, `ESTALE`, and silent `.git/index` corruption.
   - **Design decision**: Make **Reflink (`ioctl(FICLONE)` / APFS `clonefile`)** the **#1 primary CoW driver** (decoupled directory tree, zero torn-read risk, bare-metal speed — works natively on Btrfs/XFS/APFS). Reserve OverlayFS strictly for immutable-base snapshots or explicitly locked read-only fallback on ext4.
2. **Never rely on OverlayFS whiteouts for `diff`/`apply`**: Whiteout char devices (`0:0`) and opaque xattrs (`user.overlay.opaque="y"`) break across filesystems and lose directory-recreation semantics.
   - **Design decision**: Record a fast **Base Tree Manifest** (path, mode, size, mtime, content hash / symlink target) at `fork` time. Compute `forkbox diff` and 3-way conflict detection (`base` vs `sandbox` vs `live host`) directly against the manifest — 100% filesystem-agnostic and immune to whiteout leaks.
3. **Ubuntu 24.04+ AppArmor blocks unprivileged `bwrap`/userns**: Hard-requiring user namespaces breaks out-of-the-box on modern Ubuntu/Debian hosts.
   - **Design decision**: Implement **adaptive layered containment** (`namespace` via `bwrap`/native unshare -> `landlock` LSM + `PR_SET_PDEATHSIG` process-group reaper -> `basic` guarded subprocess), transparently reporting the active isolation tier in `forkbox doctor` and `forkbox exec --json`.
4. **Heavy dependency caches (`node_modules`, `.venv`, `target/`) vs symlink/cache pollution**: Blindly hardlinking or sharing writable caches lets one agent corrupt every sibling sandbox.
   - **Design decision**: On Reflink FS, clone caches with block-level CoW (`FICLONE`, completely safe against mutation); on non-reflink FS, mount heavy caches read-only (or copy-on-write per-file) and exclude `.gitignore` / build-artifact globs from `diff` & `apply`.
5. **Parallel agent port & stray-daemon collisions**: Worktrees collide on `:3000` / `:5432` and leak background servers.
   - **Design decision**: Default `forkbox exec` to PID + loopback network isolation (when namespaces are available) and always reap the entire process group (`-pgid` + `PR_SET_PDEATHSIG`) on command exit or timeout.

## 3. Forkbox Unique Positioning

Forkbox is **not** a cloud Firecracker replacement (use E2B/OpenSandbox for untrusted multi-tenant cloud code) and **not** a bare in-place command wrapper (like Claude Code `bwrap` or Codex `landlock`).

Forkbox owns the **local developer & coding-agent inner-loop workspace fork** niche:
- **Millisecond CoW Workspace Branching** (Reflink-first + Manifest Snapshot / immutable OverlayFS fallback) that preserves host toolchains & caches with zero `.git/index.lock` contention;
- **Layered Local Containment** (namespaces + secret masking + Landlock fallback + deterministic process-group reaping);
- **3-Way Verified Surgical `diff` & Atomic `apply`** (ignore-aware, detects host drift before touching a single host file);
- **Parallel Hypothesis Arena (`forkbox race`)** + **Single-Binary CLI & MCP Server** (zero CGO, zero Docker daemon).
