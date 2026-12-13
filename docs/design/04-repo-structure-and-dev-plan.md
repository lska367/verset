# Phase 1 (v0.1) 仓库结构、技术栈核验与开发计划

> **文档角色**：Phase 1 (v0.1) 工程脚手架、依赖供应链选型与 M1–M5 研发交付计划  
> **前置基线**：[00-adr-and-v0.1-scope.md](./00-adr-and-v0.1-scope.md)（ADR-001 ~ ADR-006 与共享规范契约）  
> **依赖核验时间**：2026 年 12 月（所有版本号、CGO/纯 Go 特性及开源许可证均已核实，严守 ADR-004 Permissive 红线）

> [!IMPORTANT]
> **正式命名声明**：本项目已正式定名为 **`Verset`**（模块路径默认 `github.com/lska367/verset`，CLI 二进制 `verset`，数据目录环境变量 `VERSET_DATA_DIR`，可在 v0.1 正式发布前按需调整组织名）。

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

### 2.1 仓库目录树（对齐当前 15 个规范包路径）

```text
verset/                                     # Verset 仓库根目录
├── cmd/
│   └── verset/                             # [规范包] 主入口与全量 CLI 子命令（serve / migrate / repo / mirror / token / user / ssh-key / gc / mcp / stack / intent / verify / release / internal-hook）
│       └── main.go
├── internal/
│   ├── config/                             # [规范包] 22 个核心 VERSET_* 环境变量解析与校验（+ server.go 可选 VERSET_PPROF_ADDR）
│   ├── domain/                             # [规范包] Schema v2（28 张表）领域结构体、RBAC 权限枚举、16 个扩展仓储接口与状态机校验
│   ├── store/
│   │   └── sqlite/                         # [规范包] SQLite WAL 连接池、goose 迁移（00001 + 00002）、28 张表实现与 Blob 存储/GC
│   │       ├── migrations/                 # 内嵌 SQL 迁移脚本（00001_init_schema.sql, 00002_comprehensive_features.sql）
│   │       └── ...
│   ├── auth/                               # [规范包] bcrypt 密码与 Cookie 会话/CSRF、仓库 RBAC、vsc_/vsp_ 令牌、成本/并发沙箱配额、读路径守卫与密钥扫描器
│   ├── events/                             # [规范包] 实时 SSE Pub/Sub Broker、SSRF 加固出站 Webhook 投递/重试与站内通知服务
│   ├── vcs/
│   │   ├── gitgw/                          # [规范包] Git SSH + Smart HTTP、仓库级 RBAC 与隔离区 Hook（path_globs、密钥扫描、不可变标签保护）
│   │   ├── jjengine/                       # [规范包] 仓库级写互斥锁 (Mutex+flock)、jj 并发引擎、代码浏览/Blame/Compare/Archive、显式 Rebase 与 CODEOWNERS
│   │   └── mirror/                         # [规范包] 上游 Git Mirror 拉取 (refs/mirrors/upstream/*) 与 Opt-in 双向回写（GitHub/GitLab/Forgejo/Gitea）
│   ├── context/
│   │   └── repomap/                        # [规范包] Pure-Go SymbolExtractor、read_deny_path_globs 过滤、词法检索与 Repo Memory 服务
│   ├── mcp/                                # [规范包] Streamable HTTP /mcp + stdio 网关、8 Resources / 14 Tools / 3 Prompts、Mcp-Name 校验与污点/配额拦截
│   ├── api/                                # [规范包] chi v5 路由、全量 /api/v1/* REST 控制器、持久化 Idempotency-Key、Prometheus /metrics、OpenAPI 3.1 与 SSE
│   ├── verify/                             # [规范包] SandboxProvider、SSRF 加固 allowlist_proxy、Ed25519 in-toto DSSE v1 签章与 SARIF/Cobertura 解析
│   └── hitl/                               # [规范包] HITL-1 Plan Gate、Stack 生命周期/Rebase/Best-of-N、Suggested Changes、DSSE/CODEOWNERS 合并门禁与事件发射
├── web/                                    # [规范包] SvelteKit 2 (Svelte 5) + Tailwind 3 + Vite 7 GitHub 级多页 Web 控制台与 7 标签仓库工作台（//go:embed all:build）
│   ├── embed.go                            # //go:embed all:build 对外暴露 fs.FS 与 SPA Handler
│   ├── scripts/audit-npm-licenses.mjs      # ADR-004 NPM 全依赖树 Permissive 门禁脚本
│   ├── package.json
│   └── src/
├── deploy/
│   ├── compose.yaml                        # 单机一键启动（verset + 命名卷 + 资源配额）
│   ├── verset.env.example                  # 全部 23 个规范 VERSET_* 服务端环境变量样例
│   ├── verset.example.yaml                 # 结构化配置参考样例（逐项映射至 VERSET_* 环境变量）
│   └── systemd/verset.service              # 裸机部署加固版 Systemd 单元模板
├── docs/
│   ├── assets/
│   │   ├── verset-mark.svg                 # 独立品牌图标（64px/128px）
│   │   ├── verset-logo-{light,dark}.svg    # Light / Dark 双极性品牌 Wordmark
│   │   └── screenshots/                    # 22 张 2880×1800 Light/Dark 实景截图（home/agents/orgs/search/code/diff/workbench/intents/releases/tokens/audit）
│   └── design/                             # 00–04 架构决策、Schema、VCS、MCP/API 与研发计划规范文档
├── scripts/
│   ├── license-audit.sh                    # ADR-004 Go + NPM 双栈许可证红线检查脚本
│   ├── fetch-jj-binary.sh                  # 按目标架构拉取并校验 jj v0.48.0 SHA256
│   ├── generate-notices.sh                 # 确定性生成 Go + NPM + 外部 CLI THIRD_PARTY_NOTICES
│   └── e2e-container.sh                    # 受限容器 5 轮双黄金路径 E2E 与负载/RSS 验收脚本
├── .dockerignore                           # Docker 构建上下文排除清单
├── Dockerfile                              # 三阶段构建（Node 22 静态编译 -> Go 1.26 静态控制面 -> trixie 运行时）
├── Taskfile.yml                            # 统一 build / test / vet / license-check / notices / e2e-container 入口
├── THIRD_PARTY_NOTICES                     # Apache-2.0 第三方依赖与运行期 CLI 工具许可证声明清单
├── go.mod                                  # module github.com/lska367/verset (go 1.26)
└── LICENSE                                 # Apache-2.0
```

### 2.2 多阶段容器打包方案（`Dockerfile` 设计要点）
由于 Go 控制面需要调用 `git` 与 `jj v0.48.0` 二进制完成服务端仓操作，容器采用清晰的三阶段构建：
1. **Stage 1（`frontend-builder`，`node:22-bookworm-slim`）**：在 `web/` 中执行 `npm ci --no-audit --no-fund --legacy-peer-deps && npm run build`（`@sveltejs/adapter-static`；`--legacy-peer-deps` 用于规避 npm 10 对 `web/package-lock.json` 中 `fdir`/`picomatch` 可选 `peerDependency` 的严格校验冲突），产出纯静态文件至 `web/build/`。
2. **Stage 2（`go-builder`，`golang:1.26-bookworm`）**：挂载 Stage 1 产出的 `web/build/`，执行 **`CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/verset ./cmd/verset`**，产出零 CGO 静态控制面二进制。
3. **Stage 3（`runtime`，`debian:trixie-slim`）**：
   * **基础镜像选用 `debian:trixie-slim` 而非 `debian:bookworm-slim` 或 Alpine 的工程原因**：`internal/vcs/jjengine`（`ResolveBinaries`）启动时**强制校验系统 `git >= 2.42.0`**；而 `debian:bookworm-slim` 官方源仅内置 **`git 2.39.5`**，会导致启动校验直接失败。`debian:trixie-slim` 原生提供 **`git >= 2.47`**，同时保持 glibc 环境稳定性（兼容常规外部工具及经 `scripts/fetch-jj-binary.sh` SHA-256 校验安装的静态 `jj v0.48.0`），内置 `ca-certificates`、`curl`、`git`、`openssh-client` 与 `tini` 后镜像仍保持精简。
   * **必须在 `VOLUME ["/var/lib/verset"]` 之前**创建非 Root 用户与组 `verset`（UID/GID `10001`）并授权 `/var/lib/verset`，设置 `ENV VERSET_DATA_DIR=/var/lib/verset`，通过 `tini` 启动 `verset serve`，并配置 `HEALTHCHECK` 探活 `http://127.0.0.1:8080/api/v1/healthz`。

### 2.3 核心环境变量与配置规范（全部 23 个服务端 `VERSET_*` 环境变量）

完整模板见 [deploy/verset.env.example](../../deploy/verset.env.example)，与 `internal/config/config.go`（22 项）及 `cmd/verset/server.go`（可选 `VERSET_PPROF_ADDR`）严格一致：

| 环境变量 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `VERSET_DATA_DIR` | `/var/lib/verset` | **规范根目录**：存放 `db/verset.db`（SQLite WAL）、`repos/<repo_id>/`、`blobs/sha256/`、`keys/`、`tmp/` 与 `backups/` |
| `VERSET_HTTP_ADDR` | `:8080` | HTTP 服务监听地址（承载 Web UI、`/api/v1/...`、`/{owner}/{repo}.git/...`、`/mcp` 与 `/metrics`） |
| `VERSET_SSH_ADDR` | `:2222` | Git SSH 监听地址 |
| `VERSET_BASE_URL` | `http://localhost:8080` | 外部可访问基地址（生成 Clone URL、验证回调 URL、HITL 链接与 Origin 防重绑定校验） |
| `VERSET_JJ_BIN` | `jj` | `jj` 可执行文件路径（启动时强制检查版本 `>= 0.48.0`） |
| `VERSET_GIT_BIN` | `git` | `git` 可执行文件路径（启动时强制检查版本 `>= 2.42.0`） |
| `VERSET_SQLITE_BUSY_TIMEOUT_MS` | `5000` | SQLite WAL 写锁忙等待超时（毫秒，`>= 100`） |
| `VERSET_REPOMAP_MAX_TOKENS` | `1500` | Repo Map 默认压缩 Token 上限（合法范围 `256–2048`，硬上限 `2048`） |
| `VERSET_VERIFY_RUNNER` | `external_webhook` | 默认验证器适配器：`rootless_container \| dagger \| external_webhook` |
| `VERSET_VERIFY_EGRESS_POLICY` | `deny_all` | 本地适配器默认网络出站策略（`deny_all \| allowlist`） |
| `VERSET_VERIFY_EGRESS_ALLOWLIST` | *(空)* | 逗号分隔的出口白名单主机/端口（仅在 `VERSET_VERIFY_EGRESS_POLICY=allowlist` 且会话非污点时经 `allowlist_proxy` 放行） |
| `VERSET_VERIFY_WEBHOOK_URL` | *(空)* | 外部验证 Webhook 目标 URL（非空时强制校验 `http`/`https`） |
| `VERSET_VERIFY_WEBHOOK_SECRET` | *(空)* | 外部验证 Webhook 出站签章与回调 HMAC-SHA256 共享密钥 |
| `VERSET_MIRROR_DEFAULT_INTERVAL` | `15m` | 上游 Mirror 默认同步轮询周期（`0` 关闭定时轮询，仅手动/Webhook 触发） |
| `VERSET_MIRROR_PUSH_ENABLED` | `false` | Opt-in 双向镜像回写总开关（默认关闭；需与仓库 `mirror_bidirectional=true` 同时开启） |
| `VERSET_SECRET_SCAN_ENABLED` | `true` | 全局推送隔离区密钥扫描默认开关（`true \| false`，可按仓策略覆写） |
| `VERSET_SESSION_SECRET` | *(随机生成)* | Web 会话/Cookie 签名密钥（未设置时在启动阶段生成临时随机密钥） |
| `VERSET_SESSION_TTL_SEC` | `86400` | Web 登录会话生存周期（秒，`> 0`，默认 24 小时） |
| `VERSET_ATTESTATION_KEY_PATH` | `$VERSET_DATA_DIR/keys/attestation_ed25519.pem` | Ed25519 PKCS8 PEM 签章私钥路径（用于 `in-toto` DSSE v1 验证包与不可变 Release 证明，缺失时自动生成 `0600` 文件） |
| `VERSET_BLOB_GC_INTERVAL_SEC` | `3600` | 后台无引用 Blob 垃圾回收周期（秒，`>= 0`，`0` 禁用定时回收） |
| `VERSET_BLOB_GC_GRACE_SEC` | `3600` | Blob 回收前最小宽限保留时间（秒，`>= 0`） |
| `VERSET_LOG_LEVEL` | `info` | 结构化 JSON 日志级别（`debug \| info \| warn \| error`） |
| `VERSET_PPROF_ADDR` | *(空 / 禁用)* | 可选只读 `net/http/pprof` 诊断监听地址；强制仅允许环回地址（`127.0.0.1:<port>`、`[::1]:<port>`、`localhost:<port>`），非环回地址启动即拒绝 |

> **CLI 客户端环境变量**：`verset stack|intent|verify|release` 使用 `VERSET_API_URL`（默认 `http://127.0.0.1:8080`）与 `VERSET_TOKEN`（`vsp_*` / `vsc_*`）；`verset mcp stdio` 默认读取 `VERSET_MCP_TOKEN`（`vsc_*`）。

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

---

## 4. Waves 1–5 单节点全功能交付与实测验收基线

在 M1–M5 基础交付之上，Waves 1–5 已将 Verset 单节点控制面升级至完整的零信任代码托管与人机协作平台，并通过全量自动化验证：

- **测试与构建全绿**：全仓 **15 个 Go 包 / 152 项顶层测试套件**在 `go test -count=1 -race ./...` 下零竞态通过；`go vet ./...`、`CGO_ENABLED=0 go build ./cmd/verset`、`(cd web && npm run check && npm run build)`、`npx --yes @google/design.md lint DESIGN.md` 与 `./scripts/license-audit.sh`（25 个 Go 模块 + 169 个 NPM 包，0 违禁许可证）全部通过。
- **6 标签嵌入式 Web 工作台**：`Code`、`Change Stacks`、`Intents & Plan Gate`、`Releases & Tags`、`Settings & Access`、`Audit Ledger`，集成 Cookie 会话/CSRF + PAT 双鉴权、SSE 实时事件流与通知抽屉、Unified/Split Diff 与 Structural Outline、Suggested Changes、SARIF/Cobertura 证据卡片、DSSE 验签与 CSV/JSON 审计导出。
- **容器实测基线（`./scripts/e2e-container.sh`，`debian:trixie-slim`，`--memory=1536m --cpus=2`）**：
  - 健康检查：`status=ok`、`schema_version=2`、`sqlite_wal=wal`、`git_version=2.47.3`、`jj_version=0.48.0`；
  - 端到端回归：5/5 轮双黄金路径 + Lethal Trifecta 污点阻断通过；45s 并发混合负载（`7,535` 次 HTTP/MCP 请求 + `79` 次 Git Push）`0` 错误、无 `SQLITE_BUSY`；
  - 资源水位：空闲常驻内存 **`23 MiB`**（`< 128 MiB` 目标），混合负载峰值 **`36 MiB`**（`< 512 MiB` 上限），Goroutine 稳定在 `13–17`。
- **明确延后至 Phase 2 / 3 的演进项**：裸金属 Firecracker / Kata MicroVM 调度、PostgreSQL HA、S3/MinIO 对象存储、SSO/OIDC/SAML/SCIM、Git LFS、SCIP/Zoekt 分布式索引、投机式多车道合并队列、Difftastic AST 语义 Diff 与 A2A v1.0 联邦。

<details>
  <summary>6 标签嵌入式 Web 工作台实景截图预览（2880×1800 Retina）</summary>
  <br />
  <table>
    <tr>
      <td width="50%" align="center">
        <strong>Change Stacks — Diff · Agent Trace · SARIF · Suggested Change</strong><br /><br />
        <img alt="Change Stack Diff Light" src="../assets/screenshots/diff-light.png" width="100%" />
      </td>
      <td width="50%" align="center">
        <strong>Checks &amp; Review — Ed25519 DSSE · Cobertura · OTel AgentRun</strong><br /><br />
        <img alt="Verification Evidence &amp; HITL-2 Light" src="../assets/screenshots/workbench-light.png" width="100%" />
      </td>
    </tr>
    <tr>
      <td width="50%" align="center">
        <strong>Code Browser — Refs · Syntax Viewer · Blame · Repo Memory</strong><br /><br />
        <img alt="Code Browser Light" src="../assets/screenshots/code-light.png" width="100%" />
      </td>
      <td width="50%" align="center">
        <strong>Releases &amp; Tags — Immutable Ed25519 DSSE Releases</strong><br /><br />
        <img alt="Immutable DSSE Releases Light" src="../assets/screenshots/releases-light.png" width="100%" />
      </td>
    </tr>
  </table>
</details>
