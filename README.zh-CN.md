<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/logo-light.svg">
  <img alt="forkbox logo" src="assets/logo-dark.svg" width="64" height="64">
</picture>

# forkbox

**本地写时复制工作区沙箱与多方案并行测试工具，让 AI 编程助手在不污染原工作区的前提下安全试错。**

[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?style=flat-square&labelColor=18181b&logo=go)](go.mod)
[![零外部依赖](https://img.shields.io/badge/%E4%BA%8C%E8%BF%9B%E5%88%B6-%E5%8D%95%E6%96%87%E4%BB%B6%E9%9D%99%E6%80%81%20(CGO%3D0)-22c55e?style=flat-square&labelColor=18181b)](#安装)
[![MCP 服务](https://img.shields.io/badge/MCP-%E5%8D%95%E5%B7%A5%E5%85%B7%20%2B%20Resources-38bdf8?style=flat-square&labelColor=18181b)](#mcp-接入)
[![License: MIT](https://img.shields.io/badge/License-MIT-34d399?style=flat-square&labelColor=18181b)](LICENSE)

[核心功能](#核心功能) · [安装](#安装) · [快速开始](#快速开始) · [常用命令](#常用命令) · [MCP 接入](#mcp-接入) · [配置说明](#配置说明) · [本地开发](#本地开发)

[English](README.md) · **简体中文**

</div>

`forkbox` 为本地项目目录创建可随时销毁的隔离分支工作区，在隔离环境中执行命令或测试，生成过滤构建噪声的统一 diff，并在验证通过后将改动原子应用回宿主机；未通过的尝试可直接销毁，不在原工作区留下任何残留。

## 核心功能

- **毫秒级写时复制克隆**：在 Linux Btrfs 与 XFS 上优先调用 `FICLONE` reflink 共享未修改的数据块，在其他文件系统上自动回退至通用快照驱动。
- **自适应 Linux 隔离**：优先使用 `bubblewrap`（`bwrap`）命名空间隔离（只读根目录、独立 `/tmp`、独立 PID / IPC / 网络命名空间）；在禁用非特权命名空间的主机（如 Ubuntu 24.04 AppArmor）上自动降级为 Linux Landlock LSM（支持内存与 CPU 限额）；在其他平台上使用受限子进程与进程组回收。
- **敏感文件与凭据隔离**：默认不将 `.env*`、私钥与 `.secrets/` 目录复制进沙箱，自动清洗敏感环境变量，并在 `bwrap` 中遮罩宿主机原工作区以及 `~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.config/gh`、`~/.docker`、`~/.kube` 等凭据目录。
- **三方冲突检查与原子应用**：在 `fork` 时记录基准文件清单，`forkbox diff` 自动过滤构建产物与 `.gitignore` 条目；`forkbox apply` 会先检查宿主机文件是否发生并发改动，若存在冲突则以退出码 `3` 中止且不写入任何文件。
- **多方案并行竞技场**：`forkbox race` 在多个独立兄弟沙箱中并发运行候选命令，统一执行 `--verify` 验证门禁，按验证通过、改动行数更少与耗时更短排序，并支持自动清理落选沙箱。
- **单工具 MCP 服务**：通过单一 `forkbox(action=...)` 工具提供全部沙箱操作，并提供 `forkbox://doctor` 与 `forkbox://sandboxes` 两个原生 MCP Resources，支持 `--allow-root` 目录越界防护。

## 安装

### 通过 Go 安装

需要 Go 1.21 或更高版本，不依赖 C 编译器与任何第三方依赖：

```bash
CGO_ENABLED=0 go install github.com/dorokuma/forkbox/cmd/forkbox@latest
```

### 从源码编译

```bash
git clone https://github.com/dorokuma/forkbox.git
cd forkbox
make build
# 生成的静态二进制位于 ./dist/forkbox
```

## 快速开始

```bash
# 1. 检测宿主机 reflink、bwrap 与 Landlock 支持情况
forkbox doctor

# 2. 为当前目录创建一个隔离工作区分支
forkbox fork --name trial-1

# 3. 在沙箱内执行改动与测试
forkbox exec trial-1 -- /bin/sh -c 'go test ./...'

# 4. 查看过滤构建噪声后的变更摘要
forkbox diff trial-1 --stat

# 5. 将通过验证的改动原子应用回宿主机，随后清理沙箱
forkbox apply trial-1
forkbox drop trial-1
```

### 多方案并行对比（`forkbox race`）

在同一验证门禁下并发测试多个候选方案：

```bash
forkbox race \
  --cmd "minimal::echo good > file.txt" \
  --cmd "verbose::printf 'good\nline2\n' > file.txt" \
  --cmd "broken::echo wrong > file.txt" \
  --verify 'head -n 1 file.txt | grep -qx good' \
  --drop-losers
```

## 常用命令

| 命令 | 用途 |
| :--- | :--- |
| `forkbox doctor` | 检测宿主机 reflink、`bwrap` 与 Linux Landlock ABI 能力 |
| `forkbox fork` | 创建隔离工作区分支（`--cwd`、`--name`、`--driver`、`--net`、`--ttl`） |
| `forkbox exec <id> -- <cmd...>` | 在沙箱内运行命令（`--tier`、`--net`、`--timeout`、`--allow-env`） |
| `forkbox list` | 列出所有活跃与过期的沙箱 |
| `forkbox diff <id>` | 生成统一 diff（传 `--stat` 仅输出变更统计） |
| `forkbox apply <id>` | 执行三方冲突检查并原子应用改动（`--dry-run`、`--force`） |
| `forkbox drop <id>` | 清理指定沙箱（支持 `--expired` 与 `--all` 批量清理） |
| `forkbox race` | 并发运行多个候选方案并按验证门禁排名 |
| `forkbox mcp` | 启动 stdio MCP 服务（支持 `--allow-root` 限制允许的工作区根目录） |
| `forkbox mcp-config` | 输出 MCP 客户端配置 JSON |

所有子命令均支持 `--json` 结构化输出，并可通过全局参数 `--state-dir <目录>` 指定沙箱存储位置。

## MCP 接入

生成限定在指定工作区目录下的 MCP 客户端配置：

```bash
forkbox mcp-config --allow-root /path/to/workspace
```

启用 `--allow-root` 后，MCP 服务会将 `fork`、`race`、`list`、`exec`、`diff`、`apply`、`drop` 以及 `forkbox://sandboxes` 严格限定在该目录树之内。

## 配置说明

可在仓库根目录放置可选的 `.forkbox.toml` 文件指定项目默认策略（命令行参数优先级高于配置文件）：

```toml
[sandbox]
driver = "auto"        # auto | reflink | snapshot
net = "loopback"       # loopback | none | host
ttl = "2h"
mask_secrets = true
allow_env = ["CI", "GOFLAGS"]
max_mem_mb = 2048      # 在 landlock 隔离层生效
max_cpu_sec = 300      # 在 landlock 隔离层生效

[race]
verify = "make check"
```

## 安全与权限边界

- **本地开发隔离，非多租户虚拟机**：`forkbox` 面向本地编码与 Agent 试错场景，保护原工作区与宿主机凭据；若需运行完全不可信的多租户代码，请使用硬件虚拟化 MicroVM 方案。
- **符号链接与路径校验**：`forkbox fork` 拒绝根目录 `/` 且克隆时不解引用符号链接；`forkbox apply` 拒绝经过符号链接父目录、绝对路径符号链接以及逃逸工作区的相对符号链接。
- **跨平台说明**：Linux 支持 `bwrap` 命名空间、Landlock LSM（`--tier=landlock`）、`FICLONE` reflink 及 `PR_SET_PDEATHSIG` 进程组回收；macOS 与其他平台自动使用通用快照驱动与受限子进程执行。

## 本地开发

```bash
make check   # 运行 gofmt、go vet、CGO_ENABLED=0 编译、go test -race 和 staticcheck
make build   # 构建静态二进制 ./dist/forkbox
```

架构设计见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)，版本变更记录见 [CHANGELOG.md](CHANGELOG.md)。

## 许可证

MIT，详见 [LICENSE](LICENSE)。
