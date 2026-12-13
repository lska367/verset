# Phase 1 (v0.1) VCS 网关、`jj` 并发引擎与镜像桥接设计

> **文档状态**：Phase 1 (v0.1) 详细设计规格（Detailed Design Specification）  
> **基准输入**：[initial-proposal.md](../initial-proposal.md)（第 5.2–5.5 节）、[03-ai-workflow-gaps.md](../research/03-ai-workflow-gaps.md)、[00-adr-and-v0.1-scope.md](./00-adr-and-v0.1-scope.md)  
> **关联设计**：[01-database-schema.md](./01-database-schema.md)、[03-mcp-and-api-contracts.md](./03-mcp-and-api-contracts.md)、[04-repo-structure-and-dev-plan.md](./04-repo-structure-and-dev-plan.md)  
> **所属 Go 包范围**：`internal/vcs/gitgw`、`internal/vcs/jjengine`、`internal/vcs/mirror`（协同 `cmd/verset`、`internal/auth`、`internal/store/sqlite`、`internal/context/repomap`、`internal/hitl`、`internal/verify`）

> [!IMPORTANT]
> **正式命名声明**：本项目已正式定名为 **`Verset`**（Go 模块路径默认 `github.com/lska367/verset`，CLI 二进制名 `verset`，数据目录环境变量 `VERSET_DATA_DIR`，Agent 能力令牌前缀 `vsc_`，人类 PAT 前缀 `vsp_`，内部 Git 引用前缀 `refs/verset/`；组织名可在 v0.1 正式发布前按需调整）。

---

## 0. 跨文档统一规范契约与合规边界

### 0.1 已拍板架构决策约束映射（ADR-001 ~ ADR-006）

| 架构决策 | 对 VCS 网关与 `jj` 并发引擎的刚性约束 |
| :--- | :--- |
| **ADR-001**（轻量内核从零自研 + 上游 Git Mirror 桥接） | 服务端以标准化 Git Bare + `.jj` 引擎作为单一版本事实源；`internal/vcs/mirror` 将上游 GitHub/GitLab/Forgejo 提交拉取至隔离命名空间 `refs/mirrors/upstream/*`，绝不覆盖本地未合入的 `ChangeStack`。 |
| **ADR-002**（5–50 人高频 CLI/IDE Agent 团队） | 围绕多开发者与数十并行 Agent 的高频 Push / MCP Patch 并发设计仓库级串行写互斥锁，阻止 Worktree/分支碰撞与 `OpLog` 竞态，控制面空闲常驻内存保持 **< 512 MB**。 |
| **ADR-003**（Go 控制面静态二进制 + 受控 `jj` 引擎封装） | 控制面使用 Go（`CGO_ENABLED=0`）编译为单一静态二进制，发布包/容器镜像内置精简 `git` 与 `jj` 二进制；所有 VCS 状态变更必须经 `internal/vcs/jjengine` 写锁封装调用，严禁绕过锁直写磁盘 Git Refs 或 `.jj`。 |
| **ADR-004**（Apache-2.0 与严格 Permissive 依赖红线） | Go 控制面代码严禁静态/动态链接 GPL/AGPL/MPL/FSL 库（如禁用 GPL C 库直连）；`git`（GPLv2）与 `jj`（Apache-2.0）仅作为独立 OS 子进程通过 `os/exec` 与标准管道调用，保障 Go 主体纯 Apache-2.0 合规。 |
| **ADR-005**（Phase 2 Firecracker 优先 + Rootless 降级） | `internal/vcs/jjengine` 向 `internal/verify` 提供不可变 `tree_sha` 导出快照（或只读归档流），**严禁**将 `.git/`、`.jj/` 目录或 Git 推送凭证直接挂载进沙箱容器。 |
| **ADR-006**（对外 Git 直觉 + 对内 `Change Stack`） | 对外 100% 兼容标准 `git clone/fetch/push`（SSH & Smart HTTP `/{owner}/{repo}.git/...`）与 **AGit-Flow**（`refs/for/<target>/<topic>`）；内部与 Web/MCP 统一映射为拥有恒定 `jj_change_id` 的 `ChangeStack` 与 `Change`，Force Push 或 Rebase 不丢失历史修订与审阅锚点。 |

### 0.2 共享规范契约对齐（Shared Canonical Contract）

- **主键与时间格式**：平台实体主键统一为 UUIDv7 字符串（`TEXT PRIMARY KEY`）；`jj_change_id` 为 Jujutsu 原生 Change ID（`TEXT`，反向十六进制 `k–z` 编码）；所有时间戳统一为 ISO-8601 UTC（`TEXT`，RFC 3339，如 `2026-12-12T19:45:00Z`）。
- **规范数据库表（Schema v2：28 张表）**：
  - `00001` 核心 14 张表：`users`, `agent_identities`, `capability_tokens`, `repositories`, `intents`, `change_stacks`, `changes`, `change_revisions`, `review_decisions`, `review_comments`, `agent_runs`, `verification_bundles`, `context_snapshots`, `audit_events`
  - `00002` 扩展 14 张表：`user_sessions`, `organizations`, `organization_members`, `teams`, `team_members`, `repository_collaborators`, `repository_teams`, `releases`, `release_assets`, `outbound_webhooks`, `webhook_deliveries`, `notifications`, `idempotency_records`, `repo_memory_entries`
- **规范枚举值（严禁擅自增改）**：
  - `intents.status`: `draft | plan_pending | plan_approved | in_progress | completed | abandoned`
  - `change_stacks.status`: `open | merging | merged | closed`
  - `changes.conflict_state`: `clean | conflicted`
  - `changes.review_state`: `pending | changes_requested | approved | merged`
  - `verification_bundles.status`: `pending | passed | failed | flaky`
  - `verification_bundles.runner_kind`: `rootless_container | dagger | external_webhook`
- **规范端点与鉴权**：
  - Git Smart HTTP：`/{owner}/{repo}.git/...`（与 SSH 共用完整仓库 RBAC：`private` / `internal` / `public` + 协作者/团队/组织权限）
  - REST API：`/api/v1/...`（+ `/metrics`、`/api/v1/openapi.json`）
  - MCP Server：`/mcp`（Streamable HTTP）及 `verset mcp stdio`
  - Agent 鉴权请求头：`Authorization: Bearer vsc_<token>`（绑定 `operator_id × agent_identity_id × repo_id` 及可选 `intent_id`）
- **仍留待 Phase 2 / 3 的边界（Non-Goals）**：
  - **不做** 投机式多车道并发合并队列（Batching / Bisection / Scope-aware Lanes）与自动 `Conflict-Resolver Agent`（保持目标 `trunk` 写锁保护下的串行合并、显式 `RebaseStackOntoTrunk` 与一等冲突状态标注）；
  - **不做** `xet-core` 块级大资产去重与 Git LFS 服务端（Phase 2/3 演进）；
  - **不做** Difftastic AST 结构化语义 Diff（当前支持 Unified/Split 文本 Diff 与 Structural Outline）。
  - *(注：上游 Mirror 仍严格以**单向拉取 Pull-Only** 为默认行为；Opt-in 双向回写现已实现于 `internal/vcs/mirror/writeback.go`，默认关闭，详见第 5.2 节。)*

---

## 1. Jujutsu (`jj`) 针对 Bare Git 仓库的真实 CLI 语义核实与 Caveats

> **核实基线**：基于 2025–2026 年 `jj` 官方文档（`docs.jj-vcs.dev/latest/`）及 GitHub 发布说明核实：**最新参考基线为 `jj v0.48.0`**（2026-12-03 发布，Apache-2.0），其最低前置 Git 版本自 `v0.46.0` 起已提升至 **`git >= 2.42.0`**（发布镜像与宿主自检必须在启动时强校验 `jj --version >= 0.48` 与 `git --version >= 2.42`）。

`jj` 并非面向“无工作区服务端裸仓库”设计的传统服务器库，而是以**“工作区即提交（Working-copy-as-commit `@`）+ 操作日志（Operation Log）”**为核心的分布式 CLI。直接将桌面习惯套用到服务端 Bare 仓会导致工作树文件膨胀、并发 `op_heads` 分叉及 Git Ref 导出锁死。以下逐项固化已核实的 `jj` 真实 CLI 行为、限制与本平台对应的工程绕行/加固设计。

### 1.1 已核实核心 CLI 语义与参数矩阵

| 命令 / 机制 | 已核实精确参数与行为（`jj v0.30` – `v0.48`） | 服务端 Caveats（限制与陷阱） | 本平台工程落地对策 |
| :--- | :--- | :--- | :--- |
| **`jj git init --git-repo`** | `jj git init --git-repo=<bare_path>` 创建一个**非 colocated** 的 `.jj/` 仓库目录，将其后端指向已存在的（普通或 Bare）Git 仓库；与 `--colocate` 互斥（默认 `--no-colocate` 行为，`.git` 不出现在 `.jj` 同级目录）。 | `jj` **没有真正的“无工作区裸仓模式”**。初始化时会生成 `default` 工作区并将 `@` 指向当前 `HEAD`（若 Bare 仓非空，会签出文件到 `jj/` 工作目录）；`v0.46+` 支持子工作区 `--[no-]colocate`，但服务端 `.jj/` 必须保持非 colocated。 | 1. 新建空仓时先 `git init --bare repo.git` 再初始化 `jj/`，此时 `@` 位于 `root()` 之上的空提交（零工作树文件）。<br>2. 接管非空 Bare 仓后立即执行 `jj new root()` 将 `default@` 隔离在 `root()` 上的永久空节点，确保 `jj/` 目录零源码文件检出。 |
| **全局防快照标志 `--ignore-working-copy` & `-R`** | `-R <dir>` / `--repository <dir>` 指定目标仓路径；`--ignore-working-copy` 禁止在命令前自动扫描工作目录快照、禁止在命令结束后更新工作目录文件。 | 若 `default@` 位于活跃开发分支或 `main` 上，使用 `--ignore-working-copy` 执行 `rebase`/`import` 会使工作区陷入 `stale`；**v0.47.0 起 `jj workspace add` 默认以最近不可变祖先为父节点**（而非旧版继承 `@` 父节点）。 | 1. 服务端所有图查询与图改写命令**全部强制携带 `-R <jj_dir> --ignore-working-copy --no-pager --color=never`**。<br>2. 因 `default@` 永久孤立在 `root()`，任何业务分支的 `import`/`rebase`/`squash`/`op restore` 永不触及 `default@`。<br>3. 创建瞬态工作区时**必须显式传 `-r <target_rev>`**，严禁依赖默认父节点行为。 |
| **`jj git import` & `jj git export`** | 在非 colocated 仓（`--git-repo`）中，`jj` 与底层 `repo.git` **不会自动同步**，必须显式调用 `jj git import`（Git Refs -> `.jj`）和 `jj git export`（`.jj` -> Git Refs）。 | 1. **v0.44.0 起** colocated 仓默认禁用手动 `import`/`export`，仅非 colocated 仓需要显式调用（不可误将服务端建成 colocated）。<br>2. **v0.45.0 起** 非 colocated `jj git import` 不再导入 Git detached HEAD。<br>3. **v0.47.0 起** 非 colocated 下 `jj git fetch`/`push` 与 `jj undo` 后不再自动联动 Git refs，必须显式 `jj git export`。<br>4. **路径前缀冲突**：Git 不允许同时存在 `foo` 与 `foo/bar` ref，否则 `export_refs` 报 `cannot lock ref`。 | 1. 严格采用非 colocated 双目录布局（`repo.git/` + `jj/`）。<br>2. 内部导出书签采用扁平正交命名（如 `verset/stack-<stack_id>`），且禁止与用户推送的 `refs/heads/*` 在同一路径前缀下发生 `dir/file` 碰撞。<br>3. 每次 `jj` 写入或 `op restore` 末尾强制执行 `jj git export`。 |
| **`change-id` Git Header 互操作** | 自 **`jj v0.30.0`（2025-06-04）** 起，`git.write-change-id-header = true` 默认启用，在生成的 Git Commit 对象中嵌入非标准 `change-id` commit header。 | 外部标准 `git rebase`、`git commit --amend` 或第三方 Forge 重写往往会**剥离自定义 Commit Header**；若仅靠 Git header 识别，传统 Git 用户的 Force Push 会意外分裂出新 `jj_change_id`。 | 配置仓库 `git.write-change-id-header = true`；同时在 `internal/vcs/jjengine` 中实现**三级 `jj_change_id` 识别回退链**：① Git `change-id` header -> ② Commit Trailer `Change-Id:` -> ③ SQLite 栈槽位/主题启发式绑定（见第 4.1 节）。 |
| **一等公民冲突与 Git 导出边界** | `jj` 将冲突作为树对象内的一等公民数据保存，允许 `jj rebase` 在有冲突时成功提交并标记 `conflict() == true`。 | Git 无法原生表示 `jj` 的多方逻辑冲突；`jj git push` 默认拒绝包含冲突的提交（除非 `--allow-conflicts`），且服务端向可供标准 `git pull` 消费的分支导出时不能直接下发未解冲突态。 | 1. **保护主干与导出策略分离**：发生冲突的 `ChangeStack` 在 `.jj` 内安全保留其真实 DAG 与冲突态，SQLite 写入 `changes.conflict_state = 'conflicted'`。<br>2. `refs/heads/<trunk>` 合并操作严格拒绝包含任何 `conflict() == true` 的修订；对于 `refs/verset/stacks/<stack_id>`，若含未解冲突则跳过可检出分支导出或仅导出最近 clean 前缀，并通过 `jj diff` / `jj show` 输出冲突详情供 Web/MCP 解决。 |
| **`jj log -T` 机器可读输出** | `jj log -r <revset> --no-graph -T <template>`；内置 `json(value)` 函数可将 `Commit` 对象（`json(self)`）或字段表达式序列化为 JSON。 | **关键陷阱**：若配置开启 `ui.log-word-wrap = true`，`jj` 在使用 `json()` 时会发出警告且自动折行可能截断破坏 JSON 格式！此外不同 `jj` 次版本对 `json(self)` 嵌套字段可能有微调。 | 1. 所有机器查询强制传入 **`--config ui.log-word-wrap=false`**。<br>2. 优先使用显式字段组合模板（对每个标量/列表调用 `json(...)`，见 1.2 节）输出 NDJSON，规避版本字段漂移并保证单行一条合法 JSON。 |
| **`jj rebase` / `jj squash` / `jj new` / `jj describe`** | • `jj rebase`: 使用 **`--onto` / `-o <dest>`**（推荐替代旧版 `-d`）、`-s <rev>`（含后代）、`-r <rev>`（单提交重排）、`-b <rev>`（整枝）、`-A`/`-B`（插入前后）。<br>• `jj squash`: `--from <src> --into <dest> -m <msg>`（或 `-u`）。<br>• `jj new`: `jj new --no-edit <parents>`。<br>• `jj describe`: `jj describe --stdin <rev>`。 | 1. 若目标提交命中 `immutable_heads()`（默认含 `trunk() | tags() | untracked_remote_bookmarks()`），`jj` 会拒绝修改并报错。<br>2. `jj describe -m` 在含复杂 Markdown/引号时有转义风险。<br>3. 未锁定并发直接运行多条 `jj` 命令可能引发 `op_heads` 分叉。 | 1. 在 `.jj/repo/config.toml` 显式锁定 `immutable_heads()` 为 `trunk() | tags()`（不把工作流分支锁死为不可变），并按策略在授权合并/管理修复时传 `--ignore-immutable`。<br>2. 所有描述文本均通过 **`--stdin`** 传入。<br>3. 全部 `jj` 写操作必须在 **Per-Repo Write Mutex** 内串行运行。 |
| **`jj bookmark` & `jj op log` / `jj op restore`** | • `jj bookmark set <name> -r <rev>`（`v0.47+` 已允许向后/跨分支移动，`--allow-backwards` 已弃用）。<br>• `jj op log -n <N> --no-graph -T ...`。<br>• `jj op restore <op_id> --what repo`（实验性 `--what` 可限定仅恢复 `repo` 而不重置 `remote-tracking`；省略则恢复 `repo` 与 `remote-tracking`）。 | 1. 服务端 `jj git import` 默认 `git.abandon-unreachable-commits = true`，Git 强制覆盖推送后旧提交在 `jj` 视图中会变成 abandoned（不可见）。<br>2. **v0.46+** `jj undo`/`redo` 会拦截跨工作区操作；服务端恢复应明确使用 `jj op restore <op_id>` 而非 `jj undo`。 | 1. 禁止使用交互式 `jj undo`，统一记录操作前快照 ID 并使用精确的 **`jj op restore <op_id> --what repo --ignore-working-copy`**，随后立即 `jj git export`。<br>2. 为防止历史 `change_revisions` Git 对象被 `git gc` 回收，底层 Bare 仓配置 `gc.pruneExpire=90.days.ago` 并挂载 `refs/verset/keep/*` 或保留可见引用。 |

### 1.2 服务端标准化 `jj` 配置与 NDJSON 解析契约

`jjengine` 初始化仓库后，在 `$VERSET_DATA_DIR/repos/<repo_id>/jj/.jj/repo/config.toml` 写入仓级受控配置（不依赖宿主机 `~/.config/jj/config.toml`，同时进程执行时设置 `JJ_CONFIG=/dev/null` 隔离宿主用户配置干扰）：

```toml
# $VERSET_DATA_DIR/repos/<repo_id>/jj/.jj/repo/config.toml (由 jjengine 自动生成维护)
[user]
name = "verset-engine"
email = "vcs@verset.local"

[ui]
paginate = "never"
color = "never"
log-word-wrap = false

[git]
write-change-id-header = true
abandon-unreachable-commits = true

[revset-aliases]
# 将当前仓库配置的默认主干分支（如 main）动态绑定为 trunk()
"trunk()" = "main"
# 仅保护主干与标签，允许 ChangeStack 分支/修订被受控重写
"immutable_heads()" = "trunk() | tags()"
```

> [!NOTE]
> **关于 `remotes.<name>.auto-track-bookmarks`**：`jj` 旧版 `git.auto-local-bookmark` 已自 `v0.42+` 移除并替换为 `[remotes.<name>] auto-track-bookmarks`。因为服务端采用 `git fetch` 至隔离的 `refs/mirrors/upstream/*` + `jj git import`，Mirror 引用不会被自动转为可写本地分支，从而天然隔离上游与本地栈。

**Go 侧强类型 NDJSON 查询模板**（每次调用注入 `--no-pager --color=never --config ui.log-word-wrap=false`）：

```bash
jj -R "$JJ_DIR" --ignore-working-copy --no-pager --color=never \
  --config ui.log-word-wrap=false \
  log -r "$REVSET" --no-graph \
  -T '{"commit_id":' ++ json(commit_id) ++ ',"change_id":' ++ json(change_id) ++ ',"parents":' ++ json(parents.map(|c| c.commit_id())) ++ ',"conflict":' ++ json(conflict) ++ ',"empty":' ++ json(empty) ++ ',"description":' ++ json(description) ++ ',"author":' ++ json(author) ++ ',"bookmarks":' ++ json(bookmarks.map(|b| b.name())) ++ '}' ++ "\n"
```

该模板直接利用经 `docs.jj-vcs.dev/latest/templates` 核实的 `json(value)` 全局序列化函数、`parents.map(...)` 与 `bookmarks.map(...)`，规避不同版本间 `json(self)` 内部对象结构变动或模板 map 语法差异带来的反序列化风险。

---

## 2. `$VERSET_DATA_DIR` 存储布局与 Git Bare + `.jj` 物理架构

所有仓库、锁定文件、瞬态工作区与大对象均统一收口于环境变量 `VERSET_DATA_DIR`（默认 `/var/lib/verset`，与 `04-repo-structure-and-dev-plan.md` 保持一致）：

```text
$VERSET_DATA_DIR/
├── db/
│   ├── verset.db                        # SQLite WAL 主库（Schema v2：28 张规范表 + goose_db_version，含 -wal / -shm）
│   ├── verset.db-wal
│   └── verset.db-shm
├── keys/
│   └── attestation_ed25519.pem          # Ed25519 DSSE 签章私钥（0600，可由 VERSET_ATTESTATION_KEY_PATH 覆写）
├── ssh_host_ed25519_key                 # 控制面内置 SSH 服务端主机私钥（首次启动自动生成，0600）
├── control.sock                         # 本地 Unix Domain Socket（Hook 子进程 <-> 控制面 RPC 通道，0600）
├── blobs/
│   └── sha256/<ab>/<cd>/<full_sha256>   # 大体积 Agent Trajectory、VerificationBundle 日志与产物
├── tmp/
│   ├── uploads/                         # Blob 原子写入暂存区
│   └── workspaces/                      # 瞬态工作区根目录（仅在 MCP 写补丁/生成导出快照时短时创建）
│       └── ws-<uuidv7>/                 # 单次操作完成即 forget + RemoveAll
├── backups/                             # goose 迁移前热备份目录
└── repos/
    └── <repo_id>/                       # 对应 repositories.storage_rel_path = "repos/<repo_id>"（UUIDv7 命名）
        ├── .repo.lock                   # OS flock(LOCK_EX) 专用锁文件（绝不删除，供跨进程互斥）
        ├── tx_journal.json              # 写锁内在途 VCS 事务预写日志（原子写入/清理，用于崩溃对账）
        ├── repo.git/                    # 标准 Git Bare 仓库（对外 SSH / Smart HTTP 唯一后端）
        │   ├── HEAD                     # 指向 refs/heads/<default_branch>（如 refs/heads/main）
        │   ├── config                   # bare = true, receive.procReceiveRefs = refs/for/, gc.pruneExpire = 90.days.ago
        │   ├── objects/                 # Git 松散对象与 Packfiles
        │   ├── hooks/
        │   │   ├── pre-receive          # 调度 `verset internal-hook pre-receive`
        │   │   ├── proc-receive         # 调度 `verset internal-hook proc-receive`（处理 AGit refs/for/*）
        │   │   └── post-receive         # 调度 `verset internal-hook post-receive`
        │   └── refs/
        │       ├── heads/               # 标准分支（trunk 如 main、普通开发分支）
        │       ├── tags/                # 仓库标签
        │       ├── mirrors/upstream/    # 上游 Git Mirror 隔离命名空间（heads/*, tags/*）
        │       └── verset/
        │           ├── stacks/<stack_id>       # 当前 Stack 最近可导出 Tip 镜像（只读供拉取/外部 CI 验证）
        │           ├── changes/<jj_change_id>  # AGit/Change 独立锚定 Ref（可选）
        │           └── keep/<rev_id>           # 历史 ChangeRevision 防 git gc 回收锚点（按保留策略清理）
        └── jj/                          # 非 colocated jj 子目录（物理隔离 repo.git 与 .repo.lock，永远零源码检出）
            └── .jj/
                ├── repo/
                │   ├── config.toml      # 仓级受控配置（含 trunk() 映射与 write-change-id-header=true）
                │   ├── op_store/        # 不可变操作日志存储
                │   ├── op_heads/        # 当前操作头指针
                │   └── store/
                │       └── git_target   # 相对路径 ../../repo.git
                └── working_copy/        # 仅维护永久孤立在 root() 上的空 default@
```

### 关键物理隔离设计说明
1. **UUIDv7 目录寻址**：物理仓库路径绑定不可变的 `repositories.id`（UUIDv7），而非可变的 `{owner}/{repo}` 别名。当用户重命名仓库或转移所属组织时，仅更新 SQLite `repositories` 行，磁盘文件与正在持有的 `flock` 文件句柄零中断。
2. **绝不删除 `.repo.lock`**：Linux `flock` 绑定在打开的 inode 上；若删除并重建锁文件会导致双 inode 脑裂。`.repo.lock` 随仓库创建生成并在仓库硬删除之前永不移除。
3. **非 colocated 子目录隔离（`jj/.jj/`）与空工作树策略**：`repo.git` 负责 100% 标准 Git 协议传输与 Hook；将 `.jj/` 置于独立子目录 `jj/` 内（而非直接散落在 `repos/<repo_id>/.jj`），可确保即便人工排查时误执行不带 `--ignore-working-copy` 的 `jj` 命令，也绝不会误扫描或快照 `repo.git/`、`.repo.lock` 或 `tx_journal.json`。日常运行 `jj/` 零工作树检出，对 10 万+ 文件规模仓库同样保持 **< 512 MB** 控制面内存占用。

---

## 3. Git SSH & Smart HTTP 协议网关 (`internal/vcs/gitgw`)

### 3.1 协议选型与 License 合规策略

控制面不引入任何静态链接的 GPL Git C 库（严守 ADR-004）。`internal/vcs/gitgw` 通过 `os/exec` 封装调用容器/发布包内置的 **`git-upload-pack`** 与 **`git-receive-pack`** 系统二进制，同时完整支持 **Git Wire Protocol v2**（透传 `GIT_PROTOCOL` 环境变量，显著降低高并发 `git fetch` 的 Ref 广告带宽消耗）。

### 3.2 Smart HTTP 网关路由 (`/{owner}/{repo}.git/...`)

挂载于 `chi/v5` 路由器（见 `04-repo-structure-and-dev-plan.md`），兼容所有标准 `git` CLI、IDE Git 插件及 `jj git fetch/push`：

| HTTP 方法与路径 | 查询/请求头特征 | 鉴权与策略前置动作 | 后端执行与响应契约 |
| :--- | :--- | :--- | :--- |
| `GET /{owner}/{repo}.git/info/refs` | `?service=git-upload-pack` 或 `?service=git-receive-pack`；可选请求头 `Git-Protocol: version=2` | • 共用 `authorizeHumanAction` + `domain.RepoAccessStore`（`GetEffectiveRepoPermission`）：`public` 允许匿名/登录读；`internal` 要求登录读；`private` 严格要求 owner、全局 admin 或有效权限 `>= read`（无关 `member`/`viewer` 一律返回 403）。<br>• `git-receive-pack` **强制认证**（人类 PAT `vsp_` 或 `vsc_` 令牌）：人类须满足 owner/admin/`>= write`（禁止 `viewer` 与归档仓写），`vsc_` 令牌须满足 `repo_id` 匹配且未过期/吊销。 | • 注入 `GIT_PROTOCOL`（若客户端携带）。<br>• 输出 Git Smart HTTP 引导 pkt-line（`# service=<svc>\n` + `0000`）后流式拼接 `git <svc> --stateless-rpc --advertise-refs <repo.git>` 输出。<br>• 响应 `Content-Type: application/x-<svc>-advertisement`、`Cache-Control: no-cache`。 |
| `POST /{owner}/{repo}.git/git-upload-pack` | `Content-Type: application/x-git-upload-pack-request`；支持 `Content-Encoding: gzip` | • 读取权限校验。<br>• 若为 `vsc_` Token：强制校验 `claims.RepoID == repo.ID`（阻断跨仓读）。 | • 自动识别 `gzip` 请求体解压管道。<br>• 驱动 `git-upload-pack --stateless-rpc <repo.git>`（无需仓库写锁，高并发只读）。<br>• 响应 `Content-Type: application/x-git-upload-pack-result`。 |
| `POST /{owner}/{repo}.git/git-receive-pack` | `Content-Type: application/x-git-receive-pack-request`；支持 `Content-Encoding: gzip` | • 写权限校验。<br>• 若为 `vsc_` Token：核验 `write:changes` scope 与绑定的 `intent_id` 状态（若仓开启 Plan Gate，必须为 `plan_approved` 或 `in_progress`）。 | • 签发短时 `push_tx_id` 并通过环境变量传入 `git-receive-pack --stateless-rpc <repo.git>`。<br>• 实际写校验与落盘通过第 4 节的 `pre-receive` / `proc-receive` / `post-receive` 闭环执行；`defer` 兜底回收 Push 租约。 |

### 3.3 Git SSH 协议网关 (`golang.org/x/crypto/ssh`)

基于 `golang.org/x/crypto/ssh`（`v0.61.0`, BSD-3-Clause）在 `VERSET_SSH_ADDR`（默认 `:2222`）运行内嵌轻量 SSH 守护协程：

1. **连接与密钥认证 (`PublicKeyCallback`)**：
   - 加载 `$VERSET_DATA_DIR/ssh_host_ed25519_key`（不存在时生成 Ed25519 主机密钥并强制 `0600` 权限，拒绝弱 `ssh-dss`/RSA-1024 算法）。
   - 支持双主体公钥映射：
     - **人类用户公钥**：关联 `users.id`（默认绑定操作人身份）。
     - **Agent 专用部署/执行公钥（可选）**：绑定至具体的 `(operator_id, agent_identity_id, repo_id)` 及约束策略（若未配置专用 Agent SSH 密钥，Agent 客户端统一走带 `Authorization: Bearer vsc_<token>` 的 Smart HTTP，以获得最细粒度的 `intent_id` + `path_globs` + `taint` 运行时隔离）。
   - 通过 `ssh.Permissions.Extensions` 将 `actor_kind`、`user_id`、`agent_identity_id`、`token_id` 传递至会话处理器。
2. **会话请求安全解析（严禁 Shell 注入）**：
   - 拒绝 PTY 请求、端口转发（`tcpip-forward`）及交互式 Shell 请求。
   - 接收 `env` 请求时仅允许透传白名单变量 `GIT_PROTOCOL`（正则校验 `^version=[12]$`）。
   - 解析 `exec` 请求载荷：仅精确匹配 `^(git-upload-pack|git-receive-pack)\s+'?/?([a-zA-Z0-9._-]+)/([a-zA-Z0-9._-]+?)(?:\.git)?'?$`，绝不调用 `/bin/sh -c`；与 Smart HTTP 共用同一 `authorizeHumanAction` 仓库 RBAC 校验矩阵（严格拦截无权 `private` 仓克隆/推送及 `viewer`/归档仓写入）。
   - 将 `ssh.Channel` 的标准输入/输出/Stderr 直接管道连接至对应 `git-upload-pack` 或 `git-receive-pack <repo.git>` 子进程，退出时发送标准 `exit-status` SSH 频道请求并执行 `defer` 租约释放。

### 3.4 AGit-Flow 协议支持 (`refs/for/<target>/<topic>` 与 Push Options)

为同时兼容习惯 Gitea / Forgejo / 云效 Codeup 的客户端及基于 `jj` 的提交桥接工具，`gitgw` 通过 Git 原生 **`proc-receive` 钩子机制**（Git 2.29+）一等支持 AGit-Flow：

1. **仓库配置**：建仓时自动写入 `git config receive.procReceiveRefs refs/for/`，并在 `git-receive-pack` 启用 `receive.advertisePushOptions = true`。
2. **客户端触发方式（两种均等价支持）**：
   - 路径式：`git push origin HEAD:refs/for/main/fix-auth-token`
   - Push Options 式：`git push origin HEAD:refs/for/main -o topic=fix-auth-token -o title="Fix token glob check" -o intent=<intent_uuid>`
3. **`proc-receive` Pkt-Line 握手与内部转换流程**：
   - 当客户端推送目标匹配 `refs/for/<target>[/<topic>]` 时，`git-receive-pack` 将待更新的 Ref 命令（含 `old-oid`、`new-oid`、推送选项 `push-options`）经 `stdin/stdout` `pkt-line` 协议交由 `verset internal-hook proc-receive` 处理。
   - `proc-receive` 与常规 `pre-receive` 共享同一套控制面校验通道（获取 `RepoWriteLock` 租约、校验 `GIT_QUARANTINE_PATH` 内的 `path_globs` 与保护路径、核验 `<target>` 分支合法存在）。
   - **虚拟化 Ref 重写**：若未配置 `topic` 且省略第四段，控制面从提交首行或生成短标识作为默认 `topic`；**不创建**污染仓库分支列表的物理 `refs/for/...` 分支，而是由控制面在写锁内将对象导入 `jj` 并创建/更新对应 `ChangeStack`，同时把最终栈顶 Commit 写入内部锚定引用 `refs/verset/changes/<jj_change_id>`（或 `refs/verset/stacks/<stack_id>`）。
   - `proc-receive` 依据 `report-status-v2` 能力向 `git-receive-pack` 返回：
     ```text
     PKT-LINE("ok refs/for/main/fix-auth-token")
     PKT-LINE("option refname refs/verset/stacks/<stack_id>")
     PKT-LINE("option old-oid <prev_oid>")
     PKT-LINE("option new-oid <new_oid>")
     PKT-LINE("0000")
     ```
   - 同时经 stderr/sideband 向开发者终端打印直达 Web HITL 工作台的审阅 URL（`https://<host>/{owner}/{repo}/stacks/<stack_id>`）。

---

## 4. 服务端 `Git Bare + jj` 并发事务引擎 (`internal/vcs/jjengine`)

### 4.1 核心痛点与两级串行写锁设计 (Per-Repo Write Mutex)

在多 Agent 并发场景下，VCS 层面存在三类致命竞态：
1. **跨层失步竞态**：`git push` 修改了 `repo.git/refs/`，而同时 MCP `change_apply_patch` 在 `.jj` 内 Rebase 并执行 `jj git export`，二者互相覆盖 Ref 或写入陈旧快照；
2. **`jj` `op_heads` 分叉**：多个无锁 `jj` 子进程并行写入 `.jj/repo/op_heads/` 会产生并发操作头分叉，虽未丢数据但会导致后续引用定位歧义；
3. **慢速网络客户端锁饥饿**：如果从 HTTP `POST /git-receive-pack` 请求一进来就持写锁，公网慢速上传包体将阻塞整个仓库的所有 Agent 与人类合入操作。

为此，`jjengine` 设计**两级互斥 + Push 跨钩子租约（Two-Level Per-Repo Lock + Hook Lease）**：

- **进程内分片写锁**：`RepoLockManager` 为每个 `repo_id` 维护一个带上下文取消能力的互斥锁（基于 `chan struct{}` size 1，支持 `Acquire(ctx, repoID)` 超时返回 `503 REPO_WRITE_BUSY` 而非无限死等；长期空闲可安全回收未持有槽位）。
- **跨进程 OS `flock`**：在获取进程内槽位后，立即对 `$VERSET_DATA_DIR/repos/<repo_id>/.repo.lock` 执行非阻塞重试/超时 `unix.Flock(fd, unix.LOCK_EX)`，确保 CLI 工具（如 `verset mirror sync`）或 Hook 独立进程与主控制面严格串行。
- **锁顺序不变量（对齐 [01-database-schema.md](./01-database-schema.md) 第 2.3 节）**：严格遵循 **`Per-Repo Write Mutex` -> `tx_journal.json` 落盘 -> `git`/`jj` 磁盘操作 -> 短暂 SQLite 写事务（`< 10 ms`）更新元数据与 `repositories.jj_last_op_id` -> 清除 `tx_journal.json` -> 释放写锁**。**严禁**在持有 SQLite 写事务期间执行外部 `git` / `jj` 子进程，避免阻塞整个控制面的单写连接池。
- **零网络阻塞的 Push 租约流转（核心巧思）**：
  - `git-receive-pack` 先在**无写锁**状态下完成网络解包并把对象落入隔离的 `GIT_QUARANTINE_PATH`；
  - 仅当解包完毕、`git-receive-pack` 触发 `pre-receive`（或 `proc-receive`）时，Hook 进程通过本地 `control.sock` 向控制面请求 **`BeginPushLease(push_tx_id, repo_id)`**，此时控制面获取 `RepoWriteLock` 并赋予一个安全看门狗租约（默认 30 秒 TTL）；
  - 控制面持锁完成 `pre-receive` 检查；若**拒绝**，立即释放锁并退出非 0，`GIT_QUARANTINE_PATH` 被 Git 自动销毁；
  - 若**放行**，`pre-receive` 退出 0，控制面**继续持有该锁**直至 `git-receive-pack` 完成原子 Ref 切换并触发 `post-receive`（调用 `CommitPushLease(push_tx_id)` 在同把锁内执行 `jj git import` 与 SQLite 落库后释放锁）；
  - 若 `git-receive-pack` 在两钩子间意外崩溃，`gitgw` 进程调用链上的 `defer AbortPushLease(push_tx_id)` 或看门狗超时会自动回滚清理并释放锁。

### 4.2 完整事务链路时序图

```mermaid
sequenceDiagram
    autonumber
    participant Client as "Git CLI / Agent (SSH or Smart HTTP)"
    participant GW as "internal/vcs/gitgw"
    participant Hook as "pre-receive / post-receive"
    participant Lock as "jjengine RepoWriteLock (chan + flock)"
    participant Auth as "internal/auth (vsc_ & path_globs)"
    participant JJ as "jj CLI (non-colocated --ignore-working-copy)"
    participant DB as "SQLite WAL (14 Tables)"

    Client->>GW: "git push (Bearer vsc_token or User PAT/SSH)"
    GW->>Auth: "Verify Repo Access & Mint push_tx_id"
    GW->>Client: "Spawn git-receive-pack (objects -> GIT_QUARANTINE_PATH)"
    Note over Client,GW: "Pack transfer completes WITHOUT holding RepoWriteLock"

    GW->>Hook: "Trigger pre-receive (GIT_OBJECT_DIRECTORY = quarantine)"
    Hook->>Lock: "RPC BeginPushLease(push_tx_id, repo_id)"
    Lock-->>Hook: "Lock Acquired (Lease active)"

    Hook->>Auth: "Inspect old..new commits in quarantine: verify branch & path_globs & symlinks"
    alt "Unauthorized path / protected branch / tainted violation"
        Auth-->>Hook: "DENY + write audit_events"
        Hook->>Lock: "AbortPushLease (Release Lock)"
        Hook-->>GW: "exit 1 -> Git discards GIT_QUARANTINE_PATH"
        GW-->>Client: "Push Rejected (remote: PATH_SCOPE_DENIED)"
    else "All commits pass policy checks"
        Hook-->>GW: "exit 0 (Keep Lock Leased!)"
        Note over GW: "git-receive-pack migrates objects & atomically updates repo.git/refs"
        GW->>Hook: "Trigger post-receive (old-oid new-oid refname)"
        Hook->>JJ: "Record pre_op_id; run `jj -R jj --ignore-working-copy git import`"
        JJ-->>Hook: "Updated .jj op_store & Change graph"
        Hook->>JJ: "Run `jj log -T <NDJSON>` for trunk..new_oid"
        Hook->>DB: "Tx: upsert change_stacks, changes (jj_change_id), change_revisions, audit_events"
        alt "DB Tx or jj import fails"
            Hook->>JJ: "Compensate: `jj op restore <pre_op_id> --what repo` & `jj git export` + reset git ref"
        end
        Hook->>Lock: "CommitPushLease (Release Lock)"
        Hook-->>GW: "exit 0 + print Stack Review URL"
        GW-->>Client: "Push Succeeded"
    end
```

### 4.3 `pre-receive` 零信任强校验细节（`GIT_QUARANTINE_PATH` 隔离审查）

`pre-receive` 在不污染正式对象库 `repo.git/objects` 的前提下，直接读取 `git-receive-pack` 注入的 `GIT_OBJECT_DIRECTORY` 与 `GIT_ALTERNATE_OBJECT_DIRECTORIES`：

1. **禁止篡改保护分支**：
   - 若操作者持有 `vsc_` Agent 令牌，**一律禁止**直接推送更新受保护分支（如 `refs/heads/<default_branch>`）或标签（`refs/tags/*`），必须推送至个人/主题特性分支或 `refs/for/<default_branch>/<topic>`（经由人类 HITL 审批合并）。
2. **全提交链 `path_globs` 与符号链接逃逸检查（Anti-Smuggling）**：
   - 不仅检查分支最终树与 `trunk` 的 net diff，而是执行 `git rev-list <old_oid_or_trunk>..<new_oid>` 遍历本次推送包含的**每一个新提交**，对每个提交提取变动路径清单（`git diff-tree --no-commit-id --name-only -r -m --root <commit>`）：
     - 拒绝任何绝对路径、包含 `..`、NUL 字节或控制字符的路径；
     - 使用 `bmatcuk/doublestar/v4`（MIT）校验每个路径是否同时满足 `MatchAny(PathGlobs, p) && !MatchAny(DenyPathGlobs, p)`；
     - **默认系统黑名单（Default Deny）**：与 `01`/`03` 对齐，默认保护黑名单固定为 **`[".git/**", ".jj/**", ".verset/**", ".forge/**", ".github/workflows/**", ".gitlab-ci.yml", "AGENTS.md"]`**。其中控制/CI 配置路径默认禁止 Agent 修改；`AGENTS.md` 默认禁止修改（仅当人类策略显式授权、批准计划包含且令牌 `taint_state == 'clean'` 时方可放行）；一旦令牌 `taint_state != 'clean'`（`'tainted'` 或 `'quarantined'`），则无条件封禁 `AGENTS.md` 并叠加拒绝修改构建脚本（`Makefile`、`Dockerfile`、`Taskfile.yml`）及仓库策略文件。
     - **Symlink Escape 检查**：通过 `git diff-tree -r --raw <commit>` 捕获所有新增/修改的 mode `120000` 符号链接条目，读取目标路径内容，若为绝对路径或规范化后逃逸出仓库根目录，直接拒绝！
3. **文件大小与数量防爆护栏**：单次推送若包含超出仓策略上限（如默认单文件 `> 50 MB`）的二进制大文件且未放行，在进主库前拦截提示。
4. **不可变 Release 标签保护（Immutable Release Tag Guard）**：对所有针对 `refs/tags/<tag_name>` 的更新或删除，在 `pre-receive` 中通过 `domain.ReleaseStore.IsTagLockedImmutable(ctx, repoID, tagName)` 校验；一旦该标签所属 Release 已被锁定为不可变（`is_immutable = 1`），**即便是人类管理员也被硬性拒绝**（返回 `domain.ErrReleaseImmutable`，审计事件 `vcs.push_immutable_tag_denied`）。
5. **隔离区推送密钥扫描（Quarantine Push Secret Scanning）**：当 `repo.Policy().EffectiveSecretScanPush(cfg.SecretScanEnabled)` 开启时（全局默认 `VERSET_SECRET_SCAN_ENABLED=true`，支持单仓 `policy_json.secret_scan_push_enabled` 覆写），`HookServer` 在**获取仓库写锁之前**并发扫描 `GIT_QUARANTINE_PATH` 内新增提交引入的 Blob（`git log --raw --no-abbrev -z ... --not --all` + `git cat-file --batch`），调用 `auth.ScanFirstSecret` 检测 AWS、GitHub（Classic & Fine-grained）、Verset (`vsc_`/`vsp_`)、Anthropic (`sk-ant-`)、OpenAI (`sk-proj-`/`sk-svcacct-`)、PEM 私钥头、Slack、Stripe 与 Google API 密钥（自动跳过二进制文件、`.git/` 与 `EXAMPLE`/`DUMMY`/`REDACTED`/`xxxx` 占位符）。一旦命中，立即拒绝推送并返回脱敏摘要（仅含规则 ID、文件路径、行号与掩码前缀如 `AKIA****...`，绝不回显明文密钥；错误 `domain.ErrSecretDetected`，审计事件 `vcs.push_secret_detected`）。

### 4.4 MCP / UI 端变更事务（`change_apply_patch` 与 `stacks/{id}/merge`）

来自 `/mcp` 工具（`03-mcp-and-api-contracts.md` 定义的 `change_apply_patch`）与 REST 接口（`POST /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}/merge`）的写入，同样在 `RepoWriteLock` 内严格按以下两套确定性事务流执行：

#### 4.4.1 `change_apply_patch` 事务流（Ephemeral Workspace + 级联 Rebase + Export）

1. **前置门控校验（未拿锁或拿锁前可快速拒绝）**：
   - 校验 `intents.status` 必须处于 `plan_approved` 或 `in_progress`；
   - 解析 `unified_diff` / `file_ops`，执行路径清洗、`path_globs` 与 `deny_path_globs` 全路径校验（`03-mcp-and-api-contracts.md` 第 1.5 节），任意越权直接拒绝并写 `audit_events`。
2. **加锁与乐观并发锁检查**：
   - 获取 `RepoWriteLock`；若传入 `expected_base_revision_id`，比对数据库当前最新 `revision_id`，不一致则返回 `-32009 REVISION_CONFLICT`。
   - 执行 `jj -R <jj_dir> --ignore-working-copy op log -n 1 --no-graph -T 'json(id)'` 记录 `pre_op_id`。
3. **瞬态工作区（Ephemeral Workspace）应用补丁（严格区分“更新已有节点”与“新建子节点”）**：
   *(关键 CLI 语义注意：`jj workspace add --name ws-<uuid> -r <rev> <tmp_ws_dir>` 会以 `<rev>` 为**父节点**创建一条新的子 working-copy 提交 `ws-<uuid>@`，而非直接将 `@` 落到 `<rev>` 上；且自 `jj v0.47+` 起省略 `-r` 会默认挂到最近不可变祖先，因此**必须显式传入 `-r`** 并按如下两条路径执行！)*
   - **路径 A（更新已有 `target_jj_change_id`）**：
     1. 创建临时工作区目录 `$VERSET_DATA_DIR/tmp/workspaces/ws-<uuidv7>` 并执行：
        `jj -R <jj_dir> --ignore-working-copy workspace add --name ws-<uuid> -r <target_jj_change_id> <tmp_ws_dir>`
     2. 立即将临时工作区 `@` 切换附着至目标节点本体（使 `jj` 自动弃置刚生成的空子提交）：
        `jj -R <tmp_ws_dir> edit <target_jj_change_id>`（若命中自定义不可变集合且经策略放行则附带 `--ignore-immutable`）。
        *(等价无交互备选方案：亦可先在临时子提交写入文件并 `status`，再执行 `jj -R <tmp_ws_dir> squash --use-destination-message --into <target_jj_change_id>`；首选 `edit` 可少一次提交对象生成且对中间层节点更直观。)*
     3. 在 `<tmp_ws_dir>` 内以安全受限方式应用 `file_ops` 或 `unified_diff`（严禁执行任何仓库内钩子或 git filter；创建新文件前校验父目录非指向仓外 symlink）。
     4. 执行 `jj -R <tmp_ws_dir> status`（触发 `jj` 仅对该瞬态工作区目录执行快照，直接更新 `<target_jj_change_id>` 的树对象并自动级联重演其全部后代节点）。
     5. 若需修改标题/描述，将 `"<title>\n\n<description>"` 通过标准输入传给 `jj -R <tmp_ws_dir> describe --stdin <target_jj_change_id>`。
   - **路径 B（在 `<parent_rev>` 上新建子 `Change`）**：
     - **栈尾追加（无现成后代重接）**：直接执行 `jj -R <jj_dir> --ignore-working-copy workspace add --name ws-<uuid> -r <parent_rev> <tmp_ws_dir>`（**禁止**前置额外 `jj new`，避免多出一层空父提交！），此时生成的 `ws-<uuid>@` 本身即为目标新子 `Change`；在 `<tmp_ws_dir>` 落盘修改后运行 `jj -R <tmp_ws_dir> status` 与 `jj -R <tmp_ws_dir> describe --stdin` 写入描述，并通过 `jj -R <tmp_ws_dir> log -r @ --no-graph -T <NDJSON>` 读出新分配的 `target_jj_change_id`（因已包含文件改动或描述，后续 `workspace forget` 会永久保留该提交）。
     - **栈中插层（需重接现有后代）**：先执行 `jj -R <jj_dir> --ignore-working-copy new --no-edit -A <after_rev>`（或 `-B <before_rev>`）产生并重接插层节点 `target_jj_change_id`，随后按**路径 A** 完成文件填充与描述写入。
   - **清理瞬态工作区**：无论路径 A 或 B，末尾均执行 `jj -R <jj_dir> --ignore-working-copy workspace forget ws-<uuid>` 并 `os.RemoveAll(<tmp_ws_dir>)`（挂载 `defer` 保证异常必删）。
4. **重演图采集与 Git 导出**：
   - 执行 `jj -R <jj_dir> --ignore-working-copy log -r '<target_jj_change_id>::' --no-graph -T <NDJSON>` 收集目标 Change 及其所有被级联 Rebase 的后代节点新 `commit_id`、`tree_sha`、`conflict`。
   - **冲突与导出处理**：
     - 如果所有节点均为 `conflict == false`（或前缀节点 clean）：更新内部导出书签 `jj -R <jj_dir> --ignore-working-copy bookmark set verset/stack-<stack_id> -r <clean_tip_id>` 并执行 `jj -R <jj_dir> --ignore-working-copy git export`。
     - 若部分级联后代变为 `conflict == true`：`.jj` 内部与 SQLite 如实保存该后代的 `conflict_state = 'conflicted'` 与 `conflict_paths_json`，仅导出截至最后一个 `clean` 前驱的 `verset/stack-<stack_id>`（避免 Git 导出受阻），并将冲突文件路径反馈给调用方 MCP `structuredContent`。
5. **SQLite 落库与精准状态重置**：
   - 在同一数据库事务内写入 `change_revisions`（使用规范列名 `revision_no`、`change_source = 'mcp'`、`jj_op_id`、`parent_commit_shas_json`、`touched_paths_json`，并双主体标注 `operator_id`、`agent_identity_id`、`tainted_origin`）并更新 `changes.current_revision_id` / `current_revision_no` / `current_commit_sha` / `current_tree_sha` / `conflict_state`；
   - **Rebase 不丢失审阅上下文的关键规则**：对于被级联 Rebase 的后代 Change，若其自身 `tree_sha` 未发生变化（纯基底平移），追加 `change_source = 'server_rebase'` 的新修订但保持既有 `review_decisions` 语义关联与全部行级 `review_comments`（锚定在 `jj_change_id` 上）；仅在自身 `tree_sha` 内容变化时，将 `review_state` 重置为 `'pending'`。

#### 4.4.2 `stacks/{stack_id}/merge` 串行合入事务流（v0.1 Trunk-Locked Serial Merge）

v0.1 不做投机并行队列（Non-Goal），采用写锁内确定性变基合并：
1. **人类权限与前置门控校验**：必须为人类认证会话（拒绝 `vsc_` Token）；校验待合入范围（支持整栈合入或从栈底起算的洁净前缀合入）内每个 `Change` 满足：`conflict_state == 'clean'`、`review_state == 'approved'`（已通过 `internal/hitl` Author/Approver 隔离校验），且当前 `current_tree_sha` 对应的 `verification_bundles.status == 'passed'`。
2. **进入 `merging` 状态与快照记录**：获取 `RepoWriteLock`，将 `change_stacks.status` 置为 `'merging'`，记录 `pre_op_id`。
3. **变基至最新 `default_branch` (`trunk`)**：执行 `jj -R <jj_dir> --ignore-working-copy rebase -s <stack_bottom_jj_change_id> --onto <default_branch>`。
4. **冲突即刻原子回滚（不污染主干）**：
   - 查询 `jj log -r '<stack_bottom_jj_change_id>::<stack_top_jj_change_id> & conflict()' --no-graph -T <NDJSON>`。
   - 若返回非空（存在冲突）：立即执行 `jj -R <jj_dir> --ignore-working-copy op restore <pre_op_id> --what repo`，将 `change_stacks.status` 恢复为 `'open'`，并返回 `409 Conflict (MERGE_CONFLICT)`（附带冲突文件清单，提示开发者/Agent 执行显式 `Rebase & Resolve` 后重新验证）。
5. **可选策略检查（Strict Rebase Re-verify）**：若仓策略要求“主干推进导致变基后 `tree_sha` 发生变化时必须重新验证”，且本次 `rebase` 后 `stack_top` 的 `tree_sha` 发生了变化，回滚 `pre_op_id` 并提示刷新 `VerificationBundle`；若仓库开启“允许洁净快进合并”，则继续执行：
   - `jj -R <jj_dir> --ignore-working-copy bookmark set <default_branch> -r <stack_top_jj_change_id>`
   - `jj -R <jj_dir> --ignore-working-copy git export`
6. **状态落定与索引触发**：
   - 短暂 SQLite 事务内更新 `change_stacks.status = 'merged'`（记录 `merge_commit_sha`、`merged_by_user_id`、`merged_at`）、`changes.review_state = 'merged'`、`repositories.head_commit_sha`、`repositories.jj_last_op_id`、关联 `intents.status = 'completed'`（若全部绑定栈已合入），追加 `audit_events`；
   - 释放写锁后异步触发 `internal/context/repomap` 增量更新 `trunk` 快照。

### 4.5 崩溃恢复与事务补偿机制 (`OpLog` + `tx_journal.json` + SQLite 对账)

控制面进程可能在 `jj` 已写盘、SQLite 未提交（或 `git-receive-pack` 已改写 `repo.git/refs/`、`jj git import` 未执行）的任意瞬间被 `SIGKILL` 终止。为同时严格遵守 **14 张规范表契约** 与 **禁止持 SQLite 锁执行子进程** 不变量，自愈体系依赖三个机制：

1. **磁盘在途事务预写日志（`tx_journal.json`）+ DB 检查点（`repositories.jj_last_op_id`）**：
   - 在获得 `RepoWriteLock` 并执行任何 `jj` 或 `git` 改写之前，控制面先在 `$VERSET_DATA_DIR/repos/<repo_id>/tx_journal.json` 通过“写临时文件 -> `fsync` -> POSIX 原子 `os.Rename`”记录当前在途事务（含 `tx_id`、`tx_kind`: `git_push | mcp_patch | stack_merge | mirror_sync`、`pre_jj_op_id`、`pre_git_refs_json`、`started_at`）。
   - 子进程全部完成、短暂 SQLite 写事务成功提交并更新 `repositories.jj_last_op_id` 后，立即原子删除 `tx_journal.json`。
2. **同步失败即时补偿（In-Process Defer Rollback）**：
   - 只要在锁内发生 `jj` 报错、模板解析失败或 SQLite 事务提交失败，控制面立即执行确定性补偿：
     - 若为 MCP/Merge 类内部 `jj` 变更：`jj -R <jj_dir> --ignore-working-copy op restore <pre_jj_op_id> --what repo` -> `jj -R <jj_dir> --ignore-working-copy git export` -> 清除 `tx_journal.json` -> 写 `audit_events(vcs.tx_compensated)`。
     - 若为 `post-receive` 失败：同上回滚 `.jj` 并按 `pre_git_refs_json` 用 `git update-ref` 恢复已移动的分支指针。
3. **启动对账与僵尸锁清理（Startup Reconciler）**：
   - 服务启动开放 HTTP/SSH 流量**之前**，遍历 `$VERSET_DATA_DIR/repos/*` 扫描存在残留 `tx_journal.json` 的仓库：
     - 首先在取得 `.repo.lock` `flock` 之后安全清理 `repo.git/` 内遗留的过期 Git `*.lock` 僵尸锁文件（如 `refs/heads/*.lock`、`packed-refs.lock`）；
     - 比对当前 `jj op log -n 1` 与 SQLite `repositories.jj_last_op_id`：
       - 若 `tx_kind == 'git_push'` 且 `repo.git` 新引用已生效但 `.jj`/SQLite 未落库，幂等重放 `jj git import` + `ChangeStack` 状态同步（保证客户端已收到 `Push ok` 的提交不丢失）；
       - 若 `tx_kind` 为 `mcp_patch` / `stack_merge`（SQLite 未提交，客户端未收到成功响应），直接执行 `jj op restore <pre_jj_op_id> --what repo` + `jj git export` 恢复一致性，清除 `tx_journal.json` 并写入 `audit_events(vcs.crash_recovered)`。
4. **历史修订对象防 GC 丢失**：每次创建新的 `change_revisions` 时，在 `repo.git` 写入轻量引用 `refs/verset/keep/<revision_id>`（或设置 `gc.pruneExpire = 90.days.ago` 配合按 Stack 生命周期清理归档），确保审阅者查看已被 Force-Push 覆盖的旧 Revision Diff 时永远不会遇到 `git object missing`。

### 4.6 只读代码浏览、显式栈 Rebase 与 `CODEOWNERS` 引擎 (`jjengine`)

除核心写事务外，`internal/vcs/jjengine` 提供三类完整的一等仓库原语（所有路径与引用参数均严格防护 `..` 目录穿越与 `-` 参数注入）：

1. **只读代码浏览、Refs、Blame、Compare 与 Archive（`internal/vcs/jjengine/browse.go`）**：
   - `ListTree(ctx, repoPath, ref, dirPath)` / `ReadFile(ctx, repoPath, ref, filePath, maxBytes)`：按指定 Branch/Tag/Commit 列出目录树与读取带大小上限的文件 Blob（含二进制探测）。
   - `ListBranches` / `CreateBranch` / `DeleteBranch` 与 `ListTags` / `CreateTag` / `DeleteTag`：完整分支与标签生命周期管理（删除分支遵守 `protected_branches`，删除标签遵守 `IsTagLockedImmutable`）。
   - `ListCommits(ctx, repoPath, ref, pathFilter, limit, offset)`、`BlameFile(ctx, repoPath, ref, filePath)`、`CompareRefs(ctx, repoPath, baseRef, headRef)`（返回提交列表、变动文件与 Unified Diff）及 `ArchiveRef(ctx, repoPath, ref, format, w)`（流式输出 `tar.gz`/`tgz`、`zip`、`tar` 归档）。
2. **显式 ChangeStack 变基（`internal/vcs/jjengine/patch.go`: `RebaseStackOntoTrunk`）**：
   - 在仓库级写锁内先执行 `jj git import`，再执行 `jj rebase -s <bottom_jj_change_id> --onto <trunkSHA>`（遇意外错误立即 `jj op restore` 回滚），并通过 `jj resolve --list` 逐层返回 `{JJChangeID, NewCommitSHA, NewTreeSHA, ParentSHAs, HasConflicts, ConflictFiles, ChangedFiles}`。
   - 联动 `hitl.RebaseStack`：当某层 `Change` 的 `tree_sha` 未改变时自动保留既有 `approved` 审阅裁决与评论锚点；若文件改动或发生冲突，自动标记受影响文件上的未解决评论为 `outdated`。
3. **`CODEOWNERS` 解析与路径匹配（`internal/vcs/jjengine/codeowners.go`）**：
   - 按 GitHub 标准优先级加载 `.github/CODEOWNERS` -> `CODEOWNERS` -> `docs/CODEOWNERS`（`LoadCodeOwners`），采用 `doublestar/v4` 实现标准 **last-match-wins** 规则匹配（`MatchOwnersForPaths`），直接满足 `hitl.CodeOwnersMatcher`（支撑 `require_codeowners` 合并门禁，校验 `@user`、邮箱或 `@org/team` 审批人）与 MCP `codeowners_get` 工具。

---

## 5. 标准 Git <-> Change Stack 映射与上游 Mirror Bridge (`internal/vcs/mirror`)

### 5.1 多客户端入站工作流的统一 `ChangeStack` 映射矩阵

无论团队成员或外部编码 Agent 使用标准 Git、AGit 还是原生 `jj` CLI，入站推送全部收敛为统一的数据模型（遵循 ADR-006）：

| 客户端入站模式 | 识别依据 | `ChangeStack` 归属与 `jj_change_id` 稳定映射算法 | Force Push / 修订演进处理 |
| :--- | :--- | :--- | :--- |
| **1. 标准单提交分支推送**<br>(`git push origin feat/login`) | 推送 Ref 为 `refs/heads/<branch>`（非 `default_branch`），`trunk..branch` 仅含 1 个新 Commit | 若 `(repo_id, source_ref='refs/heads/feat/login', status='open')` 无活跃栈，新建 1 条 `change_stacks`（`source_kind='git_push'`）+ 1 条 `changes`（`jj_change_id` 取自 `jj git import` 解析出的唯一 Change ID）。 | 覆盖重推时保留原 `ChangeStack`；匹配同一 `jj_change_id`（见下方三级绑定算法）并追加 `change_revisions(revision_no + 1)`。 |
| **2. 标准多提交分支推送**<br>(`git push origin feat/auth-stack`) | `trunk..branch` 包含拓扑有序提交列表 $[C_1, C_2, \dots, C_k]$ | 自动创建或更新 **1 条含 $k$ 个有序节点（`position = 1..k`）的 `ChangeStack`**（`source_kind='git_push'`）。每个提交映射为独立 `Change`，记录 `parent_change_id` 依赖；若其中某提交存在重复空消息或临时 `wip:`，依然完整保留为栈层（鼓励后续在 Web/CLI `squash`）。 | 重写分支产生新 SHA 列表 $[C'_1, \dots, C'_m]$ 时，依次执行 **三级 `jj_change_id` 稳定匹配**：① Git `change-id` Commit Header -> ② Commit Message 中的 `Change-Id: I...` Trailer -> ③ 同栈内相同 `position` 与 Normalized Subject 启发式匹配；保留评论与轨迹关联，新增 `change_revisions`。 |
| **3. AGit-Flow 推送**<br>(`git push origin HEAD:refs/for/main/topic` 或 `-o topic=...`) | `receive.procReceiveRefs = refs/for/` 命中 `proc-receive` 钩子 | 以 `(repo_id, target_branch, source_ref='refs/for/...')` 唯一索引活跃 `ChangeStack`（`source_kind='agit'`，支持推送选项 `-o intent=<uuid>` 直接绑定已批准的 `Intent`）；不生成物理 `refs/heads/*` 污染分支树，将新栈记录映射至 `refs/verset/stacks/<stack_id>`。 | 同一 `topic` 再次推送即视作该栈的增量修订更新（追加 `change_revisions` 并自动重置变化层的 `review_state = 'pending'`）。 |
| **4. 原生 `jj` 客户端推送**<br>(`jj git push -b ...`) | Git Commit 对象自带 `jj v0.30.0+` 原生写入的 `change-id` Commit Header | **`jj git import` 原生无损识别**（`source_kind='jj_sync'`）。即便客户端在本地进行了复杂 `jj split`、`jj squash`、`jj rebase` 导致所有 Commit SHA 全部重算，服务端收包后仍自动继承完全相同的 `jj_change_id`，审阅讨论、测试证据与轨迹零丢失！ | 天生幂等；新旧修订自然串联在同一 `changes.jj_change_id` 下。 |

> [!TIP]
> **渐进引导策略（ADR-006）**：当仓库启用 `mirror` 或开发者首次使用标准 Git 推送多提交分支时，服务端在 `post-receive` 回显中除提供 Web Stack URL 外，会附带一行可选提示（可关闭），引导其体验 `jj` 客户端以获得跨 Rebase 100% 不变的 `change-id` header 体验，但全程绝不强制安装 `jj`。

### 5.2 上游 Git Mirror Bridge (`internal/vcs/mirror`)

面向希望在不迁移既有 GitHub/GitLab/Forgejo 主仓的前提下试用 `Verset` AI 工作台的团队（ADR-001）：

```mermaid
flowchart LR
    UP["外部上游仓 (GitHub / GitLab / Forgejo)"] -->|"git fetch --prune (受控 HTTPS/SSH 凭证)"| MIR["隔离命名空间 refs/mirrors/upstream/*"]
    MIR -->|"检查本地 trunk 快进安全性"| CHK{"本地 trunk 与上游是否可 Fast-Forward?"}
    CHK -->|"是 (可安全快进)"| FF["更新 refs/heads/trunk 并执行 jj git import"]
    CHK -->|"否 (双方分叉 Diverged)"| DIV["保持本地 trunk 不变 + mirror_last_status=failed + audit_events"]
    FF --> SCAN["更新 repositories.head_commit_sha 并扫描 open ChangeStack"]
    SCAN -->|"base_commit_sha != new_head_sha"| FLAG["动态标为 needs_rebase=true 与 behind_trunk_count; 绝不静默强变基!"]
    UP -.->|"Webhook PR / Issue 正文入库"| TAINT["强制打标 trust_tier = untrusted_external"]
```

#### Mirror Bridge 关键运行机制与安全边界
1. **隔离 Ref 命名空间（零毁坏前提）**：
   - Mirror 同步永远执行：
     `git -C <repo.git> fetch --prune <upstream_remote> +refs/heads/*:refs/mirrors/upstream/heads/* +refs/tags/*:refs/mirrors/upstream/tags/*`
   - 绝不使用 `+refs/heads/*:refs/heads/*` 裸镜像覆盖本地分支，从根本上杜绝上游强制推回覆盖本地正在进行的 `ChangeStack` 或审查中分支。
   - **重要**：执行 `jj git import` 时，只让 `jj` 导入 `refs/heads/*`、`refs/tags/*` 与托管的 `refs/verset/*`，配置或过滤忽略 `refs/mirrors/upstream/*` 自动变成可写本地分支（仅在 `default_branch` 安全快进后更新 `refs/heads/<default_branch>` 并导入）。
2. **三通道触发与防重入**：
   - **手动触发**：`POST /api/v1/repositories/{owner}/{repo}/mirror/sync` 或 CLI `verset mirror sync`。
   - **定时调度器**：后台 Scheduler 按 `VERSET_MIRROR_DEFAULT_INTERVAL`（默认 `15m`，支持单仓 `repositories.mirror_interval_sec` 覆写或设为 `0` 关闭）并叠加 `±10%` 随机抖动拉取。
   - **上游 Webhook 触发**：`POST /api/v1/webhooks/upstream/{provider}`（校验 `X-Hub-Signature-256` / `X-Gitlab-Token` / `X-Forgejo-Signature` 后投递异步防抖同步任务，连续多次推送合并为单次 `fetch`）。
   - **网络耗时隔离（无锁拉取 + 持锁快进）**：远端 `git fetch --no-write-fetch-head` 先在**无 `RepoWriteLock`** 状态下载入新 Packfile 并写入松散隔离命名空间 `refs/mirrors/upstream/*`（避免公网拉取限速阻塞本地 Agent 写操作）；随后再进入 `RepoWriteLock` 完成“快进判定 -> `git update-ref refs/heads/<default_branch>` -> `jj git import` -> 更新 `repositories.head_commit_sha` / `mirror_last_status = 'ok'`”。若发生分叉，保持本地 `default_branch` 不动，将 `repositories.mirror_last_status` 设为 `'failed'` 并写入 `mirror_last_error = 'MIRROR_TRUNK_DIVERGED: ...'` 及 `audit_events`。
3. **本地未合入 `ChangeStack` 的安全隔离与变基提醒**：
   - 当上游 `trunk`（如 `main`）推进并成功快进本地 `refs/heads/main` 后，控制面检查所有 `status = 'open'` 的本地 `ChangeStack`：
     - 若栈的 `base_commit_sha != new_head_sha`，**禁止静默自动 `jj rebase`**（避免在人类审阅或沙箱测试中途改变代码基底、或无声引入冲突）。
     - 改为在 API/MCP 响应 DTO 中动态计算 `needs_rebase = true` 与 `behind_trunk_count`（`git rev-list --count <base_commit_sha>..<new_head_sha>`，与 `03` 契约完全一致）；
     - 维护者或受权 Agent 可在 Web UI 或 via MCP 显式触发 `Rebase onto latest trunk`（在写锁内执行 `jj rebase` 并同步刷新 `VerificationBundle`）。
4. **外部凭证与“致命三连”污点防线**：
   - 上游私有仓拉取所需的 PAT / SSH Key 仅以环境变量名或密钥路径引用存于 `repositories.mirror_auth_kind` / `mirror_auth_ref`（禁止明文落库），且仅 `mirror` 后台进程可读取，**绝不注入 MCP、Agent 令牌或验证沙箱**。
   - 若用户同时启用了上游 PR/Issue 元数据只读同步（供 Agent 通过 `verset://repo/{owner}/{repo}/external/...` 读取上下文），`mirror` 写入数据时**无例外打标 `trust_tier = 'untrusted_external'`**，配合 `internal/mcp` 的单向不可逆 Sticky Taint 策略直接阻断“致命三连”攻击（详见 `03-mcp-and-api-contracts.md` 第 1.6 节）。
5. **Opt-In 双向镜像回写桥接（`internal/vcs/mirror/writeback.go`，默认关闭）**：
   - 为严守 ADR-001 的默认安全原则，服务端默认维持 **Pull-Only（`VERSET_MIRROR_PUSH_ENABLED=false`）**。仅当运维显式开启全局环境变量 `VERSET_MIRROR_PUSH_ENABLED=true` **且**仓库管理员将 `repositories.mirror_bidirectional = 1` 时，才允许通过人类专用接口 `POST /api/v1/repositories/{owner}/{repo}/mirror/push` 触发以下双向操作（否则返回 `ErrMirrorPushDisabled`）：
     - **`PushTrunk`**：使用隔离的镜像凭证将本地已合入主干推送至上游 `mirror_upstream_trunk_branch`（或 `default_branch`），所有错误消息与审计日志强制执行凭证脱敏；
     - **`SyncStackToUpstream`**：将指定 `ChangeStack` 推送至上游 `verset/stack/<stack_id>` 分支，并经标准库 `net/http` 调用上游 API（支持 `github`、`gitlab`、`forgejo`、`gitea`，可选自定义 `mirror_remote_api_base`）创建或更新 PR/MR 及可选 Commit Status。

---

## 6. Go 模块接口契约与非功能性验证基线

### 6.1 `internal/vcs` 核心 Go 接口定义（供 M2 研发直接对齐）

```go
package jjengine

import "context"

// Engine 封装所有受控 jj 与 Bare Git 写事务；外部包严禁绕过 Engine 直写磁盘 repos/<repo_id>/
type Engine interface {
    // InitRepo 初始化 repo.git (Bare) + 非 colocated jj/ 目录，并锚定空 default@ 于 root()
    InitRepo(ctx context.Context, repoID string, trunkBranch string) error

    // BeginPushLease 在 pre-receive/proc-receive 阶段获取仓库级写锁并建立看门狗租约
    BeginPushLease(ctx context.Context, req PushLeaseRequest) (*PushLease, error)
    // ValidatePushObjects 在 GIT_QUARANTINE_PATH 隔离区内校验分支保护、path_globs 与符号链接
    ValidatePushObjects(ctx context.Context, lease *PushLease, updates []RefUpdate) error
    // CommitPushLease 在 post-receive 阶段完成 jj git import、ChangeStack 映射并释放锁
    CommitPushLease(ctx context.Context, lease *PushLease, updates []RefUpdate) (*ImportResult, error)
    // AbortPushLease 兜底回滚与释放租约（可幂等重复调用）
    AbortPushLease(ctx context.Context, pushTxID string) error

    // ApplyPatch 供 MCP change_apply_patch 调用：写锁内创建瞬态工作区 -> 快照 -> 级联 rebase -> git export
    ApplyPatch(ctx context.Context, req ApplyPatchRequest) (*ApplyPatchResult, error)
    // MergeStack 供 HITL stacks/{id}/merge 调用：写锁内 rebase --onto trunk -> 冲突校验 -> 快进导出
    MergeStack(ctx context.Context, req MergeStackRequest) (*MergeStackResult, error)

    // Read-only queries (允许传 --ignore-working-copy 并发读取或读取特定 Tree 对象)
    GetDiff(ctx context.Context, repoID, baseCommitSHA, headCommitSHA string) (*UnifiedDiffResult, error)
    ExportTreeSnapshot(ctx context.Context, repoID, treeSHA, destDir string) error
    ReconcileOnStartup(ctx context.Context) error
}
```

### 6.2 跨包依赖流向（无循环依赖约束）

- `internal/vcs/jjengine` -> 依赖 `internal/config`、`internal/domain`、`internal/store/sqlite`、`internal/auth`（`path_globs` 校验）。
- `internal/vcs/gitgw` -> 依赖 `internal/auth`、`internal/vcs/jjengine`、`internal/config`（通过 `control.sock` 协调 Hook 租约，与 `cmd/verset internal-hook` 共用编解码结构体）。
- `internal/vcs/mirror` -> 依赖 `internal/vcs/jjengine`（通过专属回调在写锁内执行 `trunk` 快进与 `jj git import`）、`internal/store/sqlite`、`internal/config`。
- `internal/mcp` & `internal/hitl` & `internal/api` -> 仅通过 `jjengine.Engine` 与 `mirror.Syncer` 接口调用 VCS 能力，不直接调用 `os/exec("jj")` 或 `os/exec("git")`。
- **异步事件下游**：`jjengine` 在完成 `CommitPushLease`、`ApplyPatch`、`MergeStack` 并释放写锁后，向异步工作队列投递事件通知 `internal/context/repomap`（刷新 Tree-sitter Repo Map）与 `internal/verify`（按防抖窗口决定是否调度验证）。

### 6.3 性能、内存与并发验证门槛（对齐 NFR & M2 Exit Criteria）

1. **控制面内存控制（< 512 MB 目标）**：
   - `gitgw` 与 `jjengine` 禁止将大仓库 Diff 或大 Packfile 整体读入内存 `[]byte`；`git-upload-pack` / `git-receive-pack` 采用流式 `io.Copy`（固定 `32 KiB` 缓冲），`GetDiff` 针对单个超大变更设置输出字节上限（如单文件 Diff 超过 `512 KB` 截断并标记 `truncated = true`）。
   - 子进程调用统一强制 `cmd.Context` 超时控制与输出行数/字节护栏，防止僵尸 `git`/`jj` 进程堆积。
2. **并发回归与自愈测试标准（M2 必测项）**：
   - **20 协程混合并发压测**：同一仓库同时运行标准 `git push`（SSH + Smart HTTP）、AGit `refs/for/main/*` 推送、MCP `ApplyPatch` 与 `MergeStack`，连续 100 轮验证 **0 次 `OpLog` 分叉损坏、0 次 `cannot lock ref` 失败、0 次幽灵丢失提交**。
   - **故障注入测试**：在 `post-receive` 中途模拟 `SIGKILL` / DB 错误，验证 `jj op restore` 与启动 `ReconcileOnStartup` 100% 自动恢复一致态。
   - **`path_globs` 与恶意构造对抗测试**：验证利用历史中间提交夹带修改 `.verset/policy.yaml` 并在 Tip 回退的“历史走私（History Smuggling）”攻击、以及利用 `120000` 符号链接越权读取宿主 `/etc/passwd` 的路径逃逸攻击在 `pre-receive` `GIT_QUARANTINE_PATH` 阶段 **100% 拦截**。

---

## 7. 已核验参考依据清单 (Verified References)

- Jujutsu (`jj-vcs/jj`, Apache-2.0) Releases & `v0.46.0`–`v0.48.0` Changelogs — https://github.com/jj-vcs/jj/releases
- Jujutsu Docs: Git Compatibility (`--git-repo`, `--no-colocate`, `jj git import`/`export`, `git.write-change-id-header`) — https://docs.jj-vcs.dev/latest/git-compatibility/
- Jujutsu Docs: Working Copy, Workspaces (`jj workspace add` / `forget`) & `--ignore-working-copy` — https://docs.jj-vcs.dev/latest/working-copy/
- Jujutsu Docs: First-Class Conflicts & Pushing Boundaries — https://docs.jj-vcs.dev/latest/conflicts/
- Jujutsu Docs: Templates (`json()`, `Commit` / `Operation` / `CommitRef` 序列化与 `ui.log-word-wrap`) — https://docs.jj-vcs.dev/latest/templates/
- Jujutsu Docs: CLI Reference (`jj rebase --onto`, `jj squash`, `jj bookmark set`, `jj op restore --what`) — https://docs.jj-vcs.dev/latest/cli-reference/
- Git Official Docs: `githooks(5)` (`pre-receive`, `post-receive`, `proc-receive`, `receive.procReceiveRefs`, `GIT_QUARANTINE_PATH`) — https://git-scm.com/docs/githooks
- Git Official Docs: `git-receive-pack(1)` & `git-upload-pack(1)` (`--stateless-rpc`, `--advertise-refs`, Wire Protocol v2) — https://git-scm.com/docs/git-receive-pack
- Forgejo Docs: AGit-Flow (`refs/for/<target>/<topic>` & Push Options) — https://forgejo.org/docs/latest/user/agit-support/
- Go Official Package `golang.org/x/crypto/ssh` (BSD-3-Clause) — https://pkg.go.dev/golang.org/x/crypto/ssh
