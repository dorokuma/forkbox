<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/hero-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/hero-light.svg">
  <img src="assets/hero-light.svg" alt="forkbox：快速分叉，并行试错，只合回通过验证的改动。三个写时复制沙箱共享宿主数据，胜出方案经冲突检查后返回工作区。" width="100%">
</picture>

<p align="center"><strong>为 AI 编程助手准备的写时复制工作区。并行尝试多个方案，对比验证结果，再把选中的改动合回原项目。</strong></p>

[English](README.md) · **简体中文**

[核心功能](#核心功能) · [安装](#安装) · [快速开始](#快速开始) · [竞技场](#竞技场) · [常用命令](#常用命令) · [MCP](#mcp-接入) · [配置说明](#配置说明) · [安全](#安全与权限边界) · [本地开发](#本地开发)

</div>

从本地项目创建临时分支，在独立工作区里执行命令，再查看过滤构建噪声的统一 diff。通过 `forkbox` 的正常沙箱工作流，沙箱改动只有在你显式执行 `apply` 时才会合并回工作区（非 `bwrap` 隔离层下的命令仍可能直接写入宿主路径，详见[安全与权限边界](#安全与权限边界)）；不想保留的尝试用 `drop` 清理。

## 核心功能

| 特性 | 作用 |
| :--- | :--- |
| **共享数据，不重复复制**<br>每个文件优先尝试 Linux `FICLONE` reflink（例如 Btrfs 与 XFS），不支持时回退普通文件复制。 | **按宿主能力选择隔离方式**<br>隔离层回退顺序为 `bwrap` → Linux Landlock（内核支持时）→ guarded 受限子进程（`guarded` 无文件系统写边界）；Landlock 支持可选的内存与 CPU 限额。 |
| **凭据不进入克隆副本**<br>默认排除 `.env` 文件、私钥与 `.secrets/`，并清除敏感环境变量。`bwrap` 隔离层还会隐藏原项目与用户凭据目录。 | **先检查，再应用改动**<br>基准清单让 diff 忽略构建产物与 `.gitignore` 噪声。Apply 拒绝符号链接父目录，并拦截目标为绝对路径或逃逸工作区的新增、修改符号链接。宿主漂移会在写入前返回退出码 `3`；`--force` 只跳过宿主漂移检查，绝不跳过路径或符号链接安全检查。 |
| **让候选方案并行赛跑**<br>多个独立沙箱共用 `--verify` 验证命令。通过的方案按改动行数、耗时排序，可自动清理落选沙箱。 | **一个 MCP 工具覆盖全部操作**<br>提供 `forkbox(action=...)` 工具，以及 `forkbox://doctor`、`forkbox://sandboxes` 资源。用 `--allow-root` 限定工作区范围。 |

`diff` 与 `apply` 固定忽略 `.git`、`node_modules`、`target`、`.venv` 等常见目录，且只读取根目录 `.gitignore` 做简化匹配（不支持 `!` 反选与 `**`）；这些被忽略路径中的改动不会被带回原工作区。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/arena-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/arena-light.svg">
  <img src="assets/arena-light.svg" alt="竞技场流程：排除敏感文件后克隆基准，在 --verify 下并行运行候选方案，并报告排名后的胜出者 ID。用 forkbox diff 查看胜出者，再显式执行带三方冲突检查的 apply。图中成绩仅为示意。" width="100%">
</picture>

## 安装

### 通过 Go 安装

需要 Go 1.21 或更高版本。静态二进制不需要 C 编译器，也没有第三方 Go 依赖：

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

使用 Linux 命名空间隔离需安装 `bubblewrap`（`bwrap`）并启用用户命名空间。运行 `forkbox doctor` 查看可用驱动与隔离层；reflink 需要文件系统支持。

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

## 竞技场

用同一条验证命令，对比多个候选方案：

```bash
forkbox race \
  --cmd "minimal::echo good > file.txt" \
  --cmd "verbose::printf 'good\nline2\n' > file.txt" \
  --cmd "broken::echo wrong > file.txt" \
  --verify 'head -n 1 file.txt | grep -qx good' \
  --drop-losers
```

`minimal` 与 `verbose` 都能通过，但前者改动行数更少；`broken` 无法通过验证。Race 会报告胜出沙箱的 ID，不会自动应用。先用 `forkbox diff <winner-id>` 查看，再按需执行 `forkbox apply <winner-id>`。图中成绩仅说明排名方式，不是性能实测。

## 常用命令

| 用途分组 | 命令 | 说明 |
| :--- | :--- | :--- |
| 诊断 | `forkbox doctor` | 检测 reflink、`bwrap` 可用性与 Linux Landlock ABI |
| 创建 | `forkbox fork` | 创建工作区分支（`--cwd`、`--name`、`--driver`、`--net`、`--ttl`） |
| 运行 | `forkbox exec <id> -- <cmd...>` | 在沙箱内运行（`--tier`、`--net`、`--timeout`、`--allow-env`） |
| 对比 | `forkbox race` | 并行验证候选方案并排名 |
| 查看 | `forkbox list` | 列出活跃与过期的沙箱 |
| 查看 | `forkbox diff <id>` | 生成统一 diff（`--stat` 仅显示摘要） |
| 收尾 | `forkbox apply <id>` | 检查宿主改动，再应用（`--dry-run`、`--force`） |
| 收尾 | `forkbox drop <id>` | 清理沙箱（`--expired` 或 `--all` 批量清理） |
| 接入 | `forkbox mcp` | 启动 stdio MCP 服务（`--allow-root` 限定工作区范围） |
| 接入 | `forkbox mcp-config` | 输出 MCP 客户端配置 |

沙箱命令（`doctor`、`fork`、`exec`、`list`、`diff`、`apply`、`drop`、`race`）支持 `--json` 结构化输出。全局参数 `--state-dir <目录>` 须放在子命令之前，例如 `forkbox --state-dir /tmp/forkbox list`。MCP 使用协议输出，`mcp-config` 已默认输出 JSON。

## MCP 接入

生成限定在指定工作区目录下的 MCP 客户端配置：

```bash
forkbox mcp-config --allow-root /path/to/workspace
```

将生成的 `mcpServers` 条目加入客户端配置。服务提供一个 `forkbox(action=...)` 工具，以及 `forkbox://doctor`、`forkbox://sandboxes` 两个资源。

启用 `--allow-root` 后，`fork`、`race`、`list`、`exec`、`diff`、`apply`、`drop` 与 `forkbox://sandboxes` 只允许访问源目录位于该目录树内的沙箱。

## 配置说明

可在项目根目录放置 `.forkbox.toml`。各命令使用的文件配置可以被对应的命令行参数覆盖：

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

Fork 使用 `driver`、`net`、`ttl` 与 `mask_secrets`。Race 使用 `driver`、`net`、`allow_env`、资源限额与 `verify`，并始终排除敏感文件。运行 `exec` 时，环境变量例外与限额需明确传入 `--allow-env CI,GOFLAGS`、`--max-mem-mb` 和 `--max-cpu-sec`。

`.forkbox.toml` 中的 `tier` 和 `timeout` 目前不会生效：没有 CLI 子命令读取它们，`exec` 与 `race` 需通过命令行 `--tier` 和 `--timeout` 传入。`allow_env`、`max_mem_mb`、`max_cpu_sec` 虽写在 `[sandbox]` 段下，但仅 `race` 从配置文件读取；`exec` 需用对应命令行参数显式传入。

## 安全与权限边界

- **面向本地开发，不是多租户虚拟机。** 运行不可信的多租户代码应使用硬件虚拟化 MicroVM。测试通过不代表改动已经过安全审查。
- **凭据保护取决于隔离层。** 默认克隆排除敏感文件，命令会清除敏感环境变量，除非明确允许。`bwrap` 还会隐藏原项目与已知的用户凭据位置，包括 SSH、云服务、GitHub、Docker 和 Kubernetes 凭据，但宿主根目录仍以只读方式可见。Landlock 限制写入，却允许读取宿主文件；受限子进程不增加文件系统边界。任何隔离层都不能保证所有宿主凭据不可读。
- **检查路径与并发冲突。** Fork 拒绝 `/`，克隆时不解引用符号链接。Apply 拒绝符号链接父目录，并拦截目标为绝对路径或逃逸工作区的新增、修改符号链接；`--force` 只跳过宿主漂移检查，绝不跳过路径或符号链接安全检查。宿主文件冲突会返回退出码 `3`，不会因此写入部分改动。建议先用 `--dry-run` 查看。
- **各平台能力不同。** Linux 支持 `bwrap`、Landlock（`--tier=landlock`）、`FICLONE`，以及配合 `PR_SET_PDEATHSIG` 的进程组回收。macOS 与其他平台使用通用快照和受限子进程。网络隔离（`loopback` 或 `none`）仅由命名空间隔离层执行，回退方式不提供该保证。

## 本地开发

```bash
make check   # gofmt、go vet、CGO_ENABLED=0 编译、go test -race；安装后还会运行 staticcheck
make build   # 构建静态二进制 ./dist/forkbox
```

设计说明见 [架构文档](docs/ARCHITECTURE.md)，版本记录见 [更新日志](CHANGELOG.md)。

## 许可证

MIT，详见 [LICENSE](LICENSE)。
