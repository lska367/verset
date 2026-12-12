# Phase 1 (v0.1) 仓库结构、技术栈核验与开发计划

> **文档角色**：Phase 1 (v0.1) 工程脚手架、依赖供应链选型与 M1–M5 研发交付计划  
> **前置基线**：[00-adr-and-v0.1-scope.md](file:///home/lskam/work/new-Git/docs/design/00-adr-and-v0.1-scope.md)（ADR-001 ~ ADR-006 与共享规范契约）  
> **依赖核验时间**：2026 年 12 月（所有版本号、CGO/纯 Go 特性及开源许可证均已核实，严守 ADR-004 Permissive 红线）

> [!IMPORTANT]
> **正式命名声明**：本项目已正式定名为 **`Verset`**（模块路径默认 `github.com/verset-dev/verset`，CLI 二进制 `verset`，数据目录环境变量 `VERSET_DATA_DIR`，可在 v0.1 正式发布前按需调整组织名）。

---

## 1. 2025–2026 关键技术栈核验与选型决策

为同时满足 **ADR-003（Go 控制面静态二进制 + 内置 `git`/`jj` 工具链）**、**ADR-004（Apache-2.0 纯 Permissive 依赖红线，零 GPL/AGPL/MPL/FSL）** 以及 **NFR（控制面空闲内存 < 512 MB、小团队 3–4 人高效率交付）**，以下对所有核心依赖完成逐项核验与取舍：

### 1.1 核心依赖选型与许可证审计矩阵

| 领域 | 选定 / 对比组件 | 核实最新版本（截至 2026-12） | 开源许可证 | CGO 依赖 | 选型结论与工程权衡 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Go 工具链 & UUIDv7** | Go Compiler & `github.com/google/uuid` | **`Go 1.26+`**（本地实测基线 `go1.26.0`）+ `uuid v1.6.0` | **BSD-3-Clause** | 可控 `CGO_ENABLED=0` | 选用 **`Go 1.26+`（本地基线 `go1.26.0`）+ `github.com/google/uuid v1.6.0`（BSD-3-Clause）** 提供 RFC 9562 `uuid.NewV7()` 及 `database/sql` 支持；未来平滑升级至 Go 1.27+ 后可按需兼容或评估切换原生标准库 `"uuid"`。 |
| **VCS 核心引擎** | `jj-vcs/jj` + 系统 `git` | **`jj v0.48.0`**（2026-12-03 发布） | **Apache-2.0**（`jj`）；GPLv2（独立 `git` CLI 进程调用不传染 Go 代码） | N/A（外部进程隔离） | 容器/发行包内置 `jj` 与 `git` 命令行二进制；控制面通过受控进程调用 `jj`（关联 `git init --git-repo`），严禁在 Go 内静态链接任何 GPL 代码。 |
| **SQLite 驱动** | **`modernc.org/sqlite`** vs `mattn/go-sqlite3` | **`v1.64.0`** (`modernc`) / `v1.14.53` (`mattn`) | **BSD-3-Clause** (`modernc`) / **MIT** + Public Domain C (`mattn`) | `modernc` **纯 Go 无 CGO**；`mattn` 需 CGO | **默认选用 `modernc.org/sqlite v1.64.0`**：彻底消除 CGO 与 `gcc` 跨架构编译痛点，实现真正的控制面 `CGO_ENABLED=0` 静态二进制；全部通过 `database/sql` 接口隔离，未来重负载场景可通过 build tag（`//go:build cgo_sqlite`）零痛切换至 `mattn/go-sqlite3`。 |
| **数据库迁移** | **`github.com/pressly/goose/v3`** | **`v3.30.x`**（如 `v3.30.2`） | **MIT** | 无 | 支持 `//go:embed migrations/*.sql` 前向迁移、版本表校验与 Go/SQL 双模式，兼容未来向 PostgreSQL 平滑演进。 |
| **官方 MCP SDK** | **`github.com/modelcontextprotocol/go-sdk`** | **`v1.9.1`**（2026-12 发布） | **Apache-2.0**（新代码）/ **MIT**（历史过渡部分） | 无 | 原生实现 **`mcp.StreamableHTTPHandler`**（含面向 `2026-07-28` 规范的 `Stateless` 会话模式），完美支撑 `/mcp` 端点与 `vsc_` 鉴权中间件包装。 |
| **HTTP 路由** | **`github.com/go-chi/chi/v5`** vs 标准库 `ServeMux` | **`v5.5.x`** (`chi/v5`) | **MIT** | 无 | **选用 `chi/v5`**：100% 兼容标准 `net/http`，轻量且零反射开销；在同时承载 `/{owner}/{repo}.git/...`（Smart HTTP）、`/api/v1/...`（REST）与 `/mcp`（Streamable HTTP）三条异构路径时，其子路由独立中间件栈（限流、审计、鉴权）比裸 `ServeMux` 更清晰易维护。 |
| **SSH 协议服务** | **`golang.org/x/crypto`** (`ssh`) | **`v0.61.0`** | **BSD-3-Clause** | 无 | 直接基于官方 `x/crypto/ssh` 承载 Git SSH 握手与 `git-upload-pack`/`git-receive-pack` 管道，避免引入 TUI 框架或多余重型包依赖。 |
| **RepoMap 语法解析** | **Go 标准库 + 纯 Go `SymbolExtractor`** vs `malivvan/tree-sitter` / `gotreesitter` / `go-tree-sitter` | Go `1.26` 标准库（实测淘汰 `malivvan/tree-sitter v0.0.1`；参考 `go-tree-sitter v0.25.0`） | **BSD-3-Clause**（Go 标准库）+ **Apache-2.0**（自研）；`gotreesitter` 默认含 **GPL-3.0/MPL-2.0** | **纯 Go 无 CGO**（零新增三方依赖） | **M3 Wave 1 实测决策**：① 维持拒绝 `odvcencio/gotreesitter`（默认语法表包含 GPL-3.0 `caddy`/`disassembly`/`jq` 与 MPL-2.0 `nim`，违反 ADR-004）；② 实测拒绝 `github.com/malivvan/tree-sitter@v0.0.1`（其 `lib/ts.wasm` 仅编译 C/C++ 而完全缺失 Go/TS/Python/Rust，且含 `parser.go` nil panic、`NamedChildCount` bug 及 WASM 内存无释放泄漏）；③ **v0.1 最终选用**：Go 标准库 **`go/parser` + `go/ast`** 配合自研纯 Go 状态机结构化提取器（TS/JS、Python、Rust、SQL/MD/YAML/TOML/C/C++/Java），统一封装于可插拔 **`SymbolExtractor`** 接口之后；数据库仍保留规范枚举 `context_snapshots.index_kind = 'tree_sitter_repomap'`（无需迁移表结构，兼容后续演进接入 SCIP 或自研编译 WASM Tree-sitter）。 |
| **验证适配与 Dagger** | **`dagger.io/dagger`** / CLI 适配 | **`v0.21.12`**（2026-11，Dagger 1.0 时代） | **Apache-2.0** | 无 | 在 v0.1 `internal/verify` 中，`SandboxProvider` 优先通过标准**受控子进程调用 `docker` / `podman` 或 `dagger` CLI**（不将重型 Dagger GraphQL/Engine 客户端强绑入轻量控制面基础镜像），保持无 Docker/Dagger 宿主仅用 `external_webhook` 时控制面依然极小；`dagger.io/dagger` SDK 保留为可选 `verify-worker` 或 Phase 2 扩展包。 |
| **前端静态工作台** | **`@sveltejs/kit`** + **`svelte`** + **`vite`** + **`tailwindcss`** + **`highlight.js`** + **`diff`** | `@sveltejs/kit` **`v2`**（`^2.70.4`）；`svelte` **`v5`**（`^5.57.1`）；`vite` **`v7`**（`^7.3.8`）；`tailwindcss` **`v3`**（`^3.4.19`）；`highlight.js` **`v11`**（`^11.11.1`）；`diff` **`v9`**（`^9.0.0`） | SvelteKit / Adapter-Static / Svelte / Vite / Tailwind 均 **MIT**；`highlight.js` / `diff` 均 **BSD-3-Clause**（100% Permissive，零 MPL/CC-BY） | 编译期 Node 构建，运行时零 Node | 规避引入 `MPL-2.0` 的 `vite@8` / `@tailwindcss/vite` / `lightningcss` 及引入 `CC-BY-4.0` 的 `autoprefixer`（`caniuse-lite`），锁定纯 Permissive 工具链（`web/package-lock.json` 169 个包零违禁依赖）；使用 `@sveltejs/adapter-static` 输出纯静态 SPA 资产至 `web/build/`，经 Go `//go:embed all:build` 编译打包进 `verset` 控制面静态二进制，运行时零 Node.js 内存与端口开销。 |

### 1.2 供应链许可证自动门禁（ADR-004 刚性执行）
* **Go 端**：CI 流水线强制执行 `go-licenses check ./... --disallowed_types=forbidden,restricted,reciprocal`（白名单仅允许 `Apache-2.0`, `MIT`, `BSD-2-Clause`, `BSD-3-Clause`, `ISC`, `Unlicense`）。
* **前端端**：CI 对 `web/package-lock.json`（或 `pnpm-lock.yaml`）运行许可证扫描，**拒绝任何 GPL / LGPL / AGPL / MPL / FSL 依赖进入构建产物**。

---

## 2. 规范代码仓库目录布局与容器打包

### 2.1 仓库目录树（严格对齐 14 个规范包路径）

```text
verset/                                     # Verset 仓库根目录
├── cmd/
│   └── verset/                             # [规范包] 主入口、CLI 子命令（serve / migrate / token / mirror）
│       └── main.go
├── internal/
│   ├── config/                             # [规范包] 环境变量、YAML/TOML 配置加载与校验
│   ├── domain/                             # [规范包] 14 张表对应的纯领域结构体、规范枚举值与状态机校验
│   ├── store/
│   │   └── sqlite/                         # [规范包] SQLite WAL 连接池、goose 迁移、14 张表 Repository 实现
│   │       ├── migrations/                 # 内嵌 SQL 迁移脚本（00001_init_schema.sql ...）
│   │       └── ...
│   ├── auth/                               # [规范包] 用户会话、agent_identities、vsc_/vsp_ 令牌签发/校验/path_globs/taint
│   ├── vcs/
│   │   ├── gitgw/                          # [规范包] Git SSH (x/crypto/ssh) + Smart HTTP (/{owner}/{repo}.git) + pre/post-receive
│   │   ├── jjengine/                       # [规范包] 仓库级写互斥锁 (Mutex+flock) + jj git init --git-repo / import / export
│   │   └── mirror/                         # [规范包] 上游 GitHub/GitLab/Forgejo Mirror 拉取 (refs/mirrors/upstream/*)
│   ├── context/
│   │   └── repomap/                        # [规范包] Pure-Go SymbolExtractor (go/ast+状态机)、Token 压缩 (1k-2k) 与 context_snapshots
│   ├── mcp/                                # [规范包] Streamable HTTP /mcp 网关、Resources/Tools 注册与污点拦截器
│   ├── api/                                # [规范包] chi v5 路由、/api/v1/* REST 控制器、Audit 中间件
│   ├── verify/                             # [规范包] SandboxProvider 抽象 + rootless_container / dagger / external_webhook 适配
│   └── hitl/                               # [规范包] Intent Plan Gate 流转、Review Decision 防自审逻辑、安全合入编排
├── web/                                    # [规范包] SvelteKit 2 (Svelte 5) + Tailwind 3 + Vite 7 前端工程与 Go embed 包装
│   ├── embed.go                            # //go:embed all:build 对外暴露 fs.FS 与 SPA Handler
│   ├── scripts/audit-npm-licenses.mjs      # ADR-004 NPM 全依赖树 Permissive 门禁脚本
│   ├── package.json
│   └── src/
├── deploy/
│   ├── compose.yaml                        # 单机一键启动（verset + 命名卷 + 可选沙箱配置说明）
│   ├── verset.env.example                  # 12 个规范 VERSET_* 环境变量与可选 VERSET_PPROF_ADDR 样例
│   ├── verset.example.yaml                 # 结构化配置参考样例（逐项映射至 VERSET_* 环境变量）
│   └── systemd/verset.service              # 裸机部署加固版 Systemd 单元模板
├── scripts/
│   ├── license-audit.sh                    # ADR-004 Go + NPM 双栈许可证红线检查脚本
│   ├── fetch-jj-binary.sh                  # 按目标架构拉取并校验 jj v0.48.0 SHA256
│   ├── generate-notices.sh                 # 确定性生成 Go + NPM + 外部 CLI THIRD_PARTY_NOTICES
│   └── e2e-container.sh                    # 受限容器 5 轮双黄金路径 E2E 与负载/RSS 验收脚本
├── .dockerignore                           # Docker 构建上下文排除清单
├── Dockerfile                              # 三阶段构建（Node 22 静态编译 -> Go 1.26 静态控制面 -> trixie 运行时）
├── Taskfile.yml                            # 统一 build / test / vet / license-check / notices / e2e-container 入口
├── THIRD_PARTY_NOTICES                     # Apache-2.0 第三方依赖与运行期 CLI 工具许可证声明清单
├── go.mod                                  # module github.com/verset-dev/verset (go 1.26)
└── LICENSE                                 # Apache-2.0
```

### 2.2 多阶段容器打包方案（`Dockerfile` 设计要点）
由于 Go 控制面需要调用 `git` 与 `jj v0.48.0` 二进制完成服务端仓操作，容器采用清晰的三阶段构建：
1. **Stage 1（`frontend-builder`，`node:22-bookworm-slim`）**：在 `web/` 中执行 `npm ci --no-audit --no-fund --legacy-peer-deps && npm run build`（`@sveltejs/adapter-static`；`--legacy-peer-deps` 用于规避 npm 10 对 `web/package-lock.json` 中 `fdir`/`picomatch` 可选 `peerDependency` 的严格校验冲突），产出纯静态文件至 `web/build/`。
2. **Stage 2（`go-builder`，`golang:1.26-bookworm`）**：挂载 Stage 1 产出的 `web/build/`，执行 **`CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/verset ./cmd/verset`**，产出零 CGO 静态控制面二进制。
3. **Stage 3（`runtime`，`debian:trixie-slim`）**：
   * **基础镜像选用 `debian:trixie-slim` 而非 `debian:bookworm-slim` 或 Alpine 的工程原因**：`internal/vcs/jjengine`（`ResolveBinaries`）启动时**强制校验系统 `git >= 2.42.0`**；而 `debian:bookworm-slim` 官方源仅内置 **`git 2.39.5`**，会导致启动校验直接失败。`debian:trixie-slim` 原生提供 **`git >= 2.47`**，同时保持 glibc 环境稳定性（兼容常规外部工具及经 `scripts/fetch-jj-binary.sh` SHA-256 校验安装的静态 `jj v0.48.0`），内置 `ca-certificates`、`curl`、`git`、`openssh-client` 与 `tini` 后镜像仍保持精简。
   * **必须在 `VOLUME ["/var/lib/verset"]` 之前**创建非 Root 用户与组 `verset`（UID/GID `10001`）并授权 `/var/lib/verset`，设置 `ENV VERSET_DATA_DIR=/var/lib/verset`，通过 `tini` 启动 `verset serve`，并配置 `HEALTHCHECK` 探活 `http://127.0.0.1:8080/api/v1/healthz`。

### 2.3 核心环境变量与配置规范（`internal/config`）

| 环境变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `VERSET_DATA_DIR` | `/var/lib/verset` | **规范根目录**：存放 `db/verset.db`（SQLite WAL）、`repos/<repo_id>/`、`blobs/`、`tmp/` 与 `backups/` |
| `VERSET_HTTP_ADDR` | `:8080` | HTTP 服务监听地址（承载 Web UI、`/api/v1/...`、`/{owner}/{repo}.git/...` 与 `/mcp`） |
| `VERSET_SSH_ADDR` | `:2222` | Git SSH 监听地址 |
| `VERSET_BASE_URL` | `http://localhost:8080` | 外部可访问基地址（生成 Clone URL 与 MCP 资源 URI） |
| `VERSET_JJ_BIN` | `jj` | `jj` 可执行文件路径（启动时强制检查版本 `>= 0.48`） |
| `VERSET_GIT_BIN` | `git` | `git` 可执行文件路径 |
| `VERSET_SQLITE_BUSY_TIMEOUT_MS` | `5000` | SQLite WAL 写锁忙等待超时（毫秒） |
| `VERSET_REPOMAP_MAX_TOKENS` | `1500` | Repo Map 默认压缩 Token 上限（合法范围 `256–2048`，硬上限 `2048`） |
| `VERSET_VERIFY_RUNNER` | `external_webhook` | 默认验证器适配器：`rootless_container \| dagger \| external_webhook` |
| `VERSET_VERIFY_EGRESS_POLICY` | `deny_all` | 本地适配器默认网络出站策略（`deny_all \| allowlist`） |
| `VERSET_MIRROR_DEFAULT_INTERVAL` | `15m` | 上游 Mirror 默认同步轮询周期（支持 `0` 关闭定时仅手动/Webhook 触发） |
| `VERSET_LOG_LEVEL` | `info` | 结构化 JSON 日志级别（`debug \| info \| warn \| error`） |

> **可选诊断变量（`cmd/verset`）**：`VERSET_PPROF_ADDR`（默认空 = 完全关闭）支持按需开启只读 `net/http/pprof` 诊断端口；启用时服务端强制校验仅可绑定环回地址（`127.0.0.1:<port>`、`[::1]:<port>` 或 `localhost:<port>`），非环回地址（如 `0.0.0.0:6060`）将在启动阶段被直接拒绝。

---

## 3. 克制的 M1–M5 开发里程碑计划 (Phase 1 Execution Plan)

本计划面向 **3–4 人小团队**（1 名 VCS/基础设施工程师、1 名后端/MCP/安全工程师、1 名全栈/HITL UI 工程师 + 兼顾测试与打包），按依赖链路划分为 **5 个可独立验收的里程碑（M1–M5）**，严禁跨期引入 Phase 2 特性。

### M1：工程骨架、SQLite WAL 存储与零信任鉴权地基
* **涵盖范围**：`cmd/verset`、`internal/config`、`internal/domain`、`internal/store/sqlite`、`internal/auth`、`scripts/license-audit.sh`。
* **前置依赖**：无（基于 `01-database-schema.md` DDL 与 `00-adr` 规范契约）。
* **自动化测试策略**：
  * **单元测试**：UUIDv7 单调性与 RFC 3339 时间格式校验；14 张表全部枚举值非法输入拦截测试；`vsc_` / `vsp_` 令牌生成、常量时间哈希对比与 `path_globs` 边界匹配（验证 `../` 路径穿越拦截与保护路径如 `.verset/`、`.forge/` 拒绝）。
  * **集成测试**：`goose` 前向迁移幂等性测试；SQLite WAL 多协程并发读写与 `busy_timeout` 验证；`review_decisions` **Author/Approver 隔离规则 SQL 测试**（验证 Agent 不得自审且授权人类操作人可合法审批）。
* **量化验收门槛（Exit Criteria）**：
  1. `go test -race ./...` 在 M1 包内 **100% 通过**；
  2. 空载启动 `verset serve` 后，控制面常驻内存目标 **RSS < 128 MB**（严守 `< 512 MB` 总控上限）；
  3. `scripts/license-audit.sh` 扫描通过（零 GPL/AGPL/MPL/FSL 依赖）。

### M2：Git SSH/Smart HTTP 网关、`jj` 并发写锁引擎与 Mirror Bridge
* **涵盖范围**：`internal/vcs/gitgw`、`internal/vcs/jjengine`、`internal/vcs/mirror`。
* **前置依赖**：M1（完成 `repositories`、`change_stacks`、`changes`、`change_revisions` 与 `vsc_` 校验接口）。
* **自动化测试策略**：
  * **真实 CLI 集成测试**：拉起测试服务并用真实 `git` CLI 通过 SSH 与 Smart HTTP（`/{owner}/{repo}.git`）执行 Clone、普通分支 Push 与 AGit（`refs/for/main/topic`）Push，验证服务端自动生成 `change_stacks` 与 `changes` 且每条记录均带非空 `jj_change_id`。
  * **Token 越权阻断测试**：模拟携带只允许改 `src/**` 的 `vsc_` 令牌通过 `git push` 修改 `.forge/policy.yaml` 或 `AGENTS.md`，断言 `pre-receive` 阶段直接拒绝推送并落库 `audit_events`。
  * **`jj` 并发回归压测（关键）**：使用 20 个并发 Goroutine 在同一仓库上同时混合执行真实 `git push` 与 `jjengine` 变更/Rebase 操作，验证在仓库级写互斥锁保护下 **0 次 `OpLog` 损坏、0 次 ref 丢失、0 次未捕获 `jj` 错误**，并测试异常中断后的 `jj op restore` 恢复测试。
  * **Mirror 隔离测试**：验证上游仓库新增提交同步至 `refs/mirrors/upstream/*` 且不破坏本地未合入 `ChangeStack` 状态。
* **量化验收门槛（Exit Criteria）**：
  1. 黄金路径 1（无 AI 介入路径）从 Mirror 拉取、标准 `git push` 到 `ChangeStack` 映射全部由集成测试自动跑通；
  2. 20 并发混合写回归测试连续运行 100 轮 **零数据不一致**。

### M3：Pure-Go RepoMap 上下文引擎与受控 `/mcp` 零信任网关
* **涵盖范围**：`internal/context/repomap`、`internal/mcp`（接入 `modelcontextprotocol/go-sdk v1.9.1`）。
* **前置依赖**：M1、M2。
* **自动化测试策略**：
  * **上下文预算与多语言提取测试**：使用 Go、TypeScript、Python、Rust、SQL 与含注释/字符串伪代码干扰项的示例仓库夹具运行 `repomap`（`go/parser` + 纯 Go `SymbolExtractor` 状态机），验证各语言精确提取且不误提取注释/字符串内容、输出严格控制在 `VERSET_REPOMAP_MAX_TOKENS`（如 `1500` tokens，区间 `256–2048`）以内，且无任何 CGO 与三方解析器依赖即可跨架构编译通过；验证命中 `context_snapshots`（`index_kind='tree_sitter_repomap'`）后零重复解析。
  * **MCP 协议契约测试**：使用 `go-sdk` 的 `mcp.StreamableClientTransport` 连接 `/mcp`，完整测试规范 Resources（`agents-md`、`repomap`、`intent/{id}`、`stack/{id}`）与 Tools（`intent_get`、`intent_propose_plan`、`repo_map_get`、`code_search_lexical`、`change_stack_get`、`change_apply_patch`/`change_submit`、`agent_run_report`、`verification_trigger`、`verification_get`）的 JSON Schema 校验与错误码。
  * **“致命三连”污点隔离对抗测试（安全红线）**：构造测试用例——Agent 会话先读取标有不可信外部来源的 Mirror PR 描述使会话转为 `tainted`，随后尝试调用工具跨库读取另一私有仓库或执行写操作，断言策略网关 **100% 拦截**并写入不可篡改 `audit_events`。
* **量化验收门槛（Exit Criteria）**：
  1. 所有 `/mcp` 工具调用均可通过官方 MCP Go SDK 客户端自动化测试；
  2. 污点隔离与 `path_globs` 越权对抗测试 100% 拦截生效；
  3. `internal/context/repomap` 仅依赖 Go 标准库与本仓内部包完成无 CGO 静态编译，数据库沿用 `context_snapshots.index_kind = 'tree_sitter_repomap'` 无需改表迁移，`scripts/license-audit.sh` 零违禁/零新增传染依赖告警。

### M4：REST API、HITL-1 Plan Gate、验证适配器与 SvelteKit 工作台
* **涵盖范围**：`internal/api`、`internal/hitl`、`internal/verify`、`web/`。
* **前置依赖**：M1–M3。
* **自动化测试策略**：
  * **状态机与 API 契约测试**：覆盖全部 `/api/v1/...` 路由；严格测试非法状态迁移（例如 `intents.status='draft'` 尚未通过 `plan_approved` 时越级签发写令牌，或持未批复 `Intent` 令牌调用 `change_submit` 必须返回 `403/409`）。
  * **验证适配器与 `VerificationBundle` 测试**：针对 `SandboxProvider` 分别运行 Mock 单元测试、本地 `rootless_container`/`dagger`（环境可用时触发）以及 `external_webhook` 回调签名验证测试，校验产物摘要与 Blob 日志存储索引完整。
  * **前端交互与 `go:embed` E2E 测试**：使用 Playwright 驱动内嵌于 Go 二进制的 `web/` 静态界面，完成“创建 Intent -> 批准 Plan（HITL-1）-> 查看 Change Stack 语法高亮 Diff -> 查看 Trajectory 与 VerificationBundle 证据卡 -> 人类审阅 Approve 并执行合并”全流程冒烟测试。
* **量化验收门槛（Exit Criteria）**：
  1. 黄金路径 1 与黄金路径 2 核心 UI/API 闭环 100% 通过 Playwright E2E 冒烟；
  2. 确认界面未越界引入任何非目标特性（无 Best-of-N 比选 UI、无 AST 结构语义 Diff、无复杂看板）。

### M5：全链路端到端验收、容器化打包与 v0.1 性能/安全加固
* **涵盖范围**：`Dockerfile`、`deploy/`、全链路 E2E 套件、压测与安全自检。
* **前置依赖**：M1–M4。
* **自动化测试策略**：
  * **端到端黑盒容器测试**：基于 `Dockerfile` 构建真实运行镜像，在受限容器（限制 **1–2 GB RAM / 2 vCPU**）内启动 `verset`，同时并发运行：上游 Mirror 同步 + 真实 `git` 客户端推送 + 真实 MCP 客户端完成 Golden Path 2 全闭环。
  * **资源与稳定性压测**：持续模拟多会话 `/mcp` 请求、RepoMap 刷新与并发推送 2 小时，采集控制面 Go `pprof` 与 RSS 峰值，验证**空闲态 < 512 MB**、稳态并发不越出 1–2 GB 宿主红线且无 SQLite 锁超时或 Goroutine 泄漏。
  * **发布门禁审计**：全仓库重新跑通 `go test -race ./...`、`go vet`、静态漏洞扫描（如 `govulncheck`）与 ADR-004 许可证全量清单导出（生成 `THIRD_PARTY_NOTICES`）。
* **量化验收门槛（Exit Criteria）**：
  1. 两条黄金路径在最终生产容器镜像中 **连续 5 次全自动 E2E 零故障通过**；
  2. 内存基线达标（空闲 RSS < 512 MB，受限 1–2 GB RAM 容器稳定通过全部负载测试）；
  3. 生成带 `Apache-2.0` `LICENSE` 与完整第三方许可证声明的 v0.1 候选发行产物。
