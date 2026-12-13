# 01. 数据库 Schema、状态机与存储布局设计 (Phase 1 / v0.1)

> **文档状态**：Phase 1 (v0.1) 详细设计定稿  
> **上游依据**：[initial-proposal.md](../initial-proposal.md)（§5.3–5.5、§6）与已拍板架构决策 `ADR-001` ~ `ADR-006`  
> **所属 Go 模块与包**：`github.com/lska367/verset`（核心落库包：`internal/domain`、`internal/store/sqlite`；联动包：`internal/auth`、`internal/vcs/jjengine`、`internal/vcs/gitgw`、`internal/mcp`、`internal/hitl`、`internal/verify`）  
> **正式命名声明**：项目已正式定名为 **`Verset`**（Go 模块路径默认 `github.com/lska367/verset`，CLI 二进制名 `verset`，Agent 令牌前缀 `vsc_`，人类 PAT 前缀 `vsp_`，数据目录环境变量 `VERSET_DATA_DIR`，可在 v0.1 正式发布前按需调整组织名）。

---

## 1. 设计总览与跨文档规范契约对齐

### 1.1 设计定位与核心约束

遵循 `ADR-001`（轻量内核从零自研 + 上游 Git Mirror 桥接）、`ADR-002`（5–50 人 AI-Native 团队与自部署开发者）、`ADR-003`（Go 单一控制面静态二进制 + 受控 `git`/`jj` 工具链）及 `ADR-004`（Apache-2.0 纯 Permissive 依赖红线），v0.1 数据与存储层围绕以下五项工程目标设计：

1. **四元一体原生建模**：在关系型元数据层原生绑定 `Intent/Spec`（意图与 Plan Gate）、`ChangeStack/Change`（Jujutsu 恒定 `jj_change_id` 与不可变 Revision）、`AgentRun`（OTel GenAI / Agent Trace 轨迹索引）与 `VerificationBundle`（绑定 `(change_id, tree_sha)` 的可复现验证证据包），并维护 `ContextIndex`（`context_snapshots`）与不可篡改审计流（`audit_events`）。
2. **极简百 MB 单机起步 + 无方言锁死**：单节点默认使用纯 Go 嵌入式 SQLite WAL 模式（目标空载控制面常驻内存 `< 512 MB`，`1–2 GB RAM` 宿主可稳态运行），同时通过标准 SQL 约束与 `internal/domain` 仓储接口隔离，保证 Phase 3 向 PostgreSQL 平滑演进。
3. **人机联合身份与防死锁隔离**：在表结构与约束层面显式分离 `operator_id`（人类责任操作人）与 `agent_identity_id`（实际编写或审阅的代理实体），解决“个人调度 Agent 开 PR 无法自审”与“统一 Bot 账号丢失责任链”的双重悖论，同时从数据库约束、鉴权中间件与 Merge Gate SQL 三层阻断 Agent 越权自审与“致命三连（Lethal Trifecta）”污点扩散。
4. **Schema v2（28 张规范表 = 14 张核心表 + 14 张单节点扩展表）**：Migration `00001_init_schema.sql` 定义 14 张核心协作表，Migration `00002_comprehensive_features.sql`（`schema_version=2`）在此基础上增量新增 14 张表与 3 张表扩展列，覆盖 Web 会话、组织/团队/仓库 RBAC、不可变 Release 与资产、出站 Webhook、站内通知、持久化 `Idempotency-Key` 与结构化 `Repo Memory`（外加 `goose` 自动维护的 `goose_db_version`）。大体积轨迹流、验证日志、UI 截图、`in-toto` DSSE 证明与 Release 资产均外部存储于 `$VERSET_DATA_DIR/blobs/sha256/...` 内容寻址对象池，由带宽限期的定时/CLI Blob GC 统一回收。
5. **Best-of-N 与 Phase 2/3 前瞻演进**：`intents` 与 `change_stacks` 间 `1:N` 关联及 `is_selected`、`rank` 字段现已由 `SelectBestOfNStack` 与 Web 候选栈择优闭环驱动；`context_snapshots.index_kind` 仍保留 `scip_graph` / `zoekt_shard` 枚举供 Phase 2/3 扩展，同时不引入分布式多车道合并队列或跨节点调度表。

### 1.2 跨文档统一规范契约核对表

| 规范维度 | 强制约定值（跨 `00` ~ `04` 文档一字不差对齐） | 存储层落库实现方式 |
| :--- | :--- | :--- |
| **主键格式** | UUIDv7 字符串（`TEXT PRIMARY KEY`） | RFC 9562 标准 36 字符小写连字符格式（`xxxxxxxx-xxxx-7xxx-yxxx-xxxxxxxxxxxx`），由 Go 应用层单调生成器生成，天然具备时间序与 SQLite B-Tree 追加写友好性 |
| **Jujutsu Change ID** | `jj_change_id`（`TEXT`） | 32 字符小写 `k–z` 反向十六进制（Reverse-Hex，对应 16 字节熵），与 Git 40 位 `0–9a-f` SHA 完全正交不冲突 |
| **时间戳格式** | ISO-8601 UTC（`TEXT`，RFC3339） | 固定微秒精度 UTC 格式 `YYYY-MM-DDTHH:MM:SS.ssssssZ`（Go `time.Now().UTC().Format("2006-01-02T15:04:05.000000Z")`），保证字典序与时间序 100% 一致 |
| **28 张规范表（Schema v2）** | **Core (`00001`, 14 张)**：`users`, `agent_identities`, `capability_tokens`, `repositories`, `intents`, `change_stacks`, `changes`, `change_revisions`, `review_decisions`, `review_comments`, `agent_runs`, `verification_bundles`, `context_snapshots`, `audit_events`<br>**Extended (`00002`, 14 张)**：`user_sessions`, `organizations`, `organization_members`, `teams`, `team_members`, `repository_collaborators`, `repository_teams`, `releases`, `release_assets`, `outbound_webhooks`, `webhook_deliveries`, `notifications`, `idempotency_records`, `repo_memory_entries` | `00001` 见第 3 节，`00002` 见第 3.2 节（另仅允许 `goose` 自动创建 `goose_db_version`） |
| **`intents.status`** | `draft \| plan_pending \| plan_approved \| in_progress \| completed \| abandoned` | `CHECK (status IN (...))` 强制枚举 |
| **`change_stacks.status`** | `open \| merging \| merged \| closed` | `CHECK (status IN (...))` 强制枚举 |
| **`changes.conflict_state`** | `clean \| conflicted` | `CHECK (conflict_state IN (...))` 强制枚举 |
| **`changes.review_state`** | `pending \| changes_requested \| approved \| merged` | `CHECK (review_state IN (...))` 强制枚举 |
| **`verification_bundles.status`** | `pending \| passed \| failed \| flaky` | `CHECK (status IN (...))` 强制枚举 |
| **`verification_bundles.runner_kind`** | `rootless_container \| dagger \| external_webhook` | `CHECK (runner_kind IN (...))` 强制枚举 |
| **端点与鉴权头** | Git Smart HTTP: `/{owner}/{repo}.git/...`<br>REST API: `/api/v1/...`<br>MCP Server: `/mcp`<br>Header: `Authorization: Bearer vsc_<token>` | `repositories(owner_slug, name)` 支撑 O(1) 路由解析；`capability_tokens.token_hash` 存储 SHA-256 摘要，强制绑定 `operator_id × agent_identity_id × repo_id` 及可选 `intent_id` |

### 1.3 实体关系全景图 (ER Diagram)

```mermaid
erDiagram
    USERS ||--o{ AGENT_IDENTITIES : "owns"
    USERS ||--o{ CAPABILITY_TOKENS : "operates"
    AGENT_IDENTITIES ||--o{ CAPABILITY_TOKENS : "bound_to"
    REPOSITORIES ||--o{ CAPABILITY_TOKENS : "scoped_to"
    INTENTS ||--o{ CAPABILITY_TOKENS : "optional_intent"

    USERS ||--o{ REPOSITORIES : "owns"
    REPOSITORIES ||--o{ INTENTS : "contains"
    REPOSITORIES ||--o{ CHANGE_STACKS : "hosts"
    REPOSITORIES ||--o{ CONTEXT_SNAPSHOTS : "indexes"
    REPOSITORIES ||--o{ AUDIT_EVENTS : "audits"

    INTENTS ||--o{ CHANGE_STACKS : "1_to_N_candidates"
    CHANGE_STACKS ||--o{ CHANGES : "stacks"
    CHANGES ||--o{ CHANGE_REVISIONS : "immutable_revs"
    CHANGES ||--o{ REVIEW_DECISIONS : "reviewed_by"
    CHANGES ||--o{ REVIEW_COMMENTS : "discussed_on"
    CHANGES ||--o{ VERIFICATION_BUNDLES : "verified_by"
    CHANGES ||--o{ AGENT_RUNS : "executed_for"
    AGENT_RUNS ||--o{ CHANGE_REVISIONS : "produces"
```

### 1.4 14 张规范表职责总览

| 序号 | 表名 | 领域归属 | 核心职责与关键锚点 |
| :---: | :--- | :--- | :--- |
| 1 | `users` | 身份与权限 | 人类开发者与管理员账户、SSH 公钥指纹清单、角色 |
| 2 | `agent_identities` | 身份与权限 | 一等公民 Agent 注册实体（本地 CLI / IDE / Review Bot / 预留 A2A `Agent Card`） |
| 3 | `capability_tokens` | 身份与权限 | Scoped Capability Token（`vsc_`）与人类 Git PAT（`vsp_`），承载目录白名单、预算熔断与污点状态 `taint_state` |
| 4 | `repositories` | 仓库与策略 | Git Bare + `.jj` 托管路径、Trunk 分支、缓存 `AGENTS.md`、合并策略 JSON 与上游 Mirror 配置 |
| 5 | `intents` | 意图与规划 | Spec/需求规格、HITL-1 Plan Gate 提案与人类批复快照（`plan_digest_sha256`） |
| 6 | `change_stacks` | 变更栈 | 依附 `Intent`（`1:N`）的有序变更栈，含 `is_selected` / `rank` 预留 Best-of-N 比选 |
| 7 | `changes` | 变更单元 | 以 repo 内唯一的 `jj_change_id` 为稳定锚点，追踪位置、一等冲突状态、评审状态与 `operator_id × agent_identity_id` |
| 8 | `change_revisions` | 不可变版本 | 每次 Push / Amend / Rebase 产生的不可变 Git Commit/Tree 快照、`jj_op_id` 与 Agent Trace 行级归属 |
| 9 | `review_decisions` | 人机审阅 | 绑定 `change_revision_id` 与 `approved_tree_sha` 的审查裁决，含数据库级防 Agent 越权自审约束 |
| 10 | `review_comments` | 人机审阅 | 锚定 `change_id` + 行级范围 + `anchor_hunk_hash` 的线程化批注，支持 Rebase 后跨修订追踪 |
| 11 | `agent_runs` | 轨迹与遥测 | `OTel GenAI` (`gen_ai.*`) 与 `Agent Trace` 元数据、Token/成本统计及大体积轨迹 Blob 索引 |
| 12 | `verification_bundles` | 验证证据 | 绑定 `(change_id, tree_sha)` 的可复现检验包（环境 Digest、测试统计、Flaky 标记、日志与截图 Blob 索引） |
| 13 | `context_snapshots` | 代码智能 | 增量 `Tree-sitter` Repo Map（默认 1,500 tokens，硬上限 2,048 tokens）与 Repo Memory 快照，按 `(repo_id, tree_sha, index_kind)` 去重 |
| 14 | `audit_events` | 安全审计 | 追加写（Append-Only）安全事件、污点阻断、Capability 签发、Rebase/`jj op restore` 与合并溯源账本 |

---

## 2. SQLite WAL 运行时配置与并发控制策略

### 2.1 强制运行时 `PRAGMA` 基线

SQLite 仅在连接级或库级显式启用相应 `PRAGMA` 后才具备外键强制校验与并发读写能力。Go 控制面 `internal/store/sqlite` 必须通过连接 DSN 参数为**每一个物理连接**自动注入以下 `PRAGMA`（严禁仅依赖建表 SQL 文件头部执行一次）：

| PRAGMA 指令 | 规范配置值 | 作用域 | 工程目的与边界说明 |
| :--- | :--- | :--- | :--- |
| `PRAGMA journal_mode` | `WAL` | 数据库持久化 | 启用 Write-Ahead Logging，允许 HTTP/MCP 并发读事务与单个写事务并行不互斥 |
| `PRAGMA foreign_keys` | `ON` | **每连接（Per-Connection）** | 强制执行全部外键 `ON DELETE` 策略；SQLite 默认关闭，必须在 DSN 中固化 |
| `PRAGMA busy_timeout` | `5000` | **每连接（Per-Connection）** | 写锁争用时等待最多 `5000 ms` 而非立即抛出 `SQLITE_BUSY` |
| `PRAGMA synchronous` | `NORMAL` | **每连接（Per-Connection）** | 在 WAL 模式下兼顾崩溃安全性与高吞吐落盘性能（无需每次事务强制 `fsync` 主库文件） |
| `PRAGMA temp_store` | `MEMORY` | **每连接（Per-Connection）** | 复杂排序与临时索引驻留内存，降低磁盘临时文件 I/O |
| `PRAGMA cache_size` | `-16384` | **每连接（Per-Connection）** | 限制页缓存上限为 `16 MiB`（负值表示 KiB），契合控制面 `< 512 MB` 空载内存目标 |
| `PRAGMA wal_autocheckpoint` | `1000` | **每连接（Per-Connection）** | 每累积 `1000` 页（约 `4 MB`）自动触发一次轻量 Checkpoint，防止 `-wal` 文件无限膨胀 |

### 2.2 纯 Go 驱动选型与读写连接池隔离 (`modernc.org/sqlite`)

为严守 `ADR-003`（单一控制面静态二进制、`CGO_ENABLED=0` 零交叉编译障碍）与 `ADR-004`（Permissive 开源兼容），v0.1 采用纯 Go 驱动 `modernc.org/sqlite`（驱动注册名为 `"sqlite"`）。

* **写池与读池分离策略**：
  * **Writer Pool (`*sql.DB`)**：强制 `db.SetMaxOpenConns(1)`、`db.SetMaxIdleConns(1)`、`db.SetConnMaxLifetime(0)`。所有写事务在 Go 进程内通过单连接池排队，从根源消灭多物理连接并发写导致的 `SQLITE_BUSY`。
  * **Reader Pool (`*sql.DB`，可选高性能配置)**：DSN 额外追加 `&_pragma=query_only(ON)`，`SetMaxOpenConns(runtime.NumCPU())`（建议上限 `4`–`8`），支撑 Web UI、Git Smart HTTP 鉴权与 `/mcp` 高频只读查询零阻塞并行执行。
* **标准 DSN 示例**：
  ```text
  file:/var/lib/verset/db/verset.db?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16384)
  ```
* **`PRAGMA journal_mode = WAL` 与 `goose` 事务兼容性提示**：`PRAGMA journal_mode = WAL` 在 SQLite 中不能在显式事务（`BEGIN ... COMMIT`）内部切换，而 `goose` 默认将每份迁移包裹在事务中执行。因此，`journal_mode=WAL` 必须在 `goose.Up()` 之前由 `InitDB()` 的连接 DSN / 非事务初始化阶段完成；第 3 节提供的独立可执行 DDL 可直接用于 CLI 建库或作为 `goose` 首份迁移脚本的建表主体（若放入 `goose` 脚本，应将 `PRAGMA journal_mode = WAL;` 保留在连接初始化中而非事务内）。

### 2.3 `SQLite 写事务` 与 `jjengine` 仓库写锁协调边界

数据库写事务与磁盘 `Git Bare + .jj` 变更必须遵守**锁顺序不变量（Lock Ordering Invariant）**以杜绝死锁与状态撕裂：

1. **严格加锁顺序**：`Per-Repo Write Mutex (sync.Mutex + OS flock)` $\rightarrow$ 执行 `git` / `jj` 磁盘操作并获取目标 `commit_sha` / `tree_sha` / `jj_op_id` $\rightarrow$ 开启短暂 SQLite 写事务（`< 10 ms`）同步写入 `change_stacks` / `changes` / `change_revisions` / `audit_events` $\rightarrow$ 提交 DB 事务 $\rightarrow$ 释放仓库写锁。
2. **严禁反向持锁**：禁止在持有 SQLite 写事务期间执行耗时的外部子进程（`jj`、`git`、`docker`、`dagger`），否则整个控制面的单写池会被阻塞，触发请求超时。
3. **故障补偿机制**：若 `jj` 子进程已写入 `.jj/op_store` 但随后的 SQLite 写事务失败，`jjengine` 立即利用记录的前置 `jj_op_id` 执行 `jj op restore <prev_op_id>` 回滚仓库视图并同步 `jj git export`，确保磁盘 VCS 状态与 SQLite 元数据最终一致。

---

## 3. 完整可执行 SQLite WAL DDL（14 张规范表）

以下 SQL 脚本已在 **SQLite 3.51.2** 实测执行通过，可直接用于 `sqlite3 verset.db < schema.sql` 初始化或拆分为 `goose` 迁移基线。脚本严格覆盖全部 14 张规范表、全部规范枚举 `CHECK` 约束、精确外键 `ON DELETE` 策略、复合索引、唯一/部分唯一索引及 `audit_events` 追加写防篡改触发器。

```sql
-- ============================================================================
-- Verset Phase 1 (v0.1) 核心数据库 Schema (SQLite WAL)
-- 兼容标准：SQLite >= 3.35 (建议 >= 3.45 / modernc.org/sqlite)
-- 注意：若纳入 goose 事务迁移，连接级 PRAGMA 由 internal/store/sqlite DSN 注入
-- ============================================================================

PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
PRAGMA synchronous = NORMAL;
PRAGMA temp_store = MEMORY;
PRAGMA cache_size = -16384;

-- ----------------------------------------------------------------------------
-- 1. users: 人类用户与责任操作人 (Human Operators / Reviewers)
-- ----------------------------------------------------------------------------
CREATE TABLE users (
    id                   TEXT PRIMARY KEY, -- UUIDv7
    username             TEXT NOT NULL UNIQUE,
    email                TEXT NOT NULL UNIQUE,
    display_name         TEXT NOT NULL,
    password_hash        TEXT,             -- bcrypt (cost 10, golang.org/x/crypto/bcrypt)；纯 SSH/PAT 用户可为空
    role                 TEXT NOT NULL DEFAULT 'member'
                         CHECK (role IN ('admin', 'member', 'viewer')),
    is_active            INTEGER NOT NULL DEFAULT 1
                         CHECK (is_active IN (0, 1)),
    ssh_public_keys_json TEXT NOT NULL DEFAULT '[]', -- JSON 数组: [{id, title, fingerprint_sha256, public_key, created_at}]
    created_at           TEXT NOT NULL,    -- ISO-8601 UTC RFC3339
    updated_at           TEXT NOT NULL
);

CREATE INDEX idx_users_active_role
    ON users (is_active, role);

-- ----------------------------------------------------------------------------
-- 2. agent_identities: 一等公民 Agent 身份定义
-- ----------------------------------------------------------------------------
CREATE TABLE agent_identities (
    id              TEXT PRIMARY KEY, -- UUIDv7
    owner_user_id   TEXT REFERENCES users(id) ON DELETE SET NULL,
    slug            TEXT NOT NULL UNIQUE, -- 如 claude-code-local, codex-cli, ci-healer-v1
    display_name    TEXT NOT NULL,
    agent_kind      TEXT NOT NULL
                    CHECK (agent_kind IN ('local_cli', 'ide_agent', 'cloud_runner', 'review_bot', 'healer', 'external_a2a')),
    runtime_family  TEXT NOT NULL DEFAULT 'unknown', -- claude-code / codex / cursor / openhands / aider / custom
    default_model   TEXT,
    agent_card_json TEXT NOT NULL DEFAULT '{}', -- 预留 A2A v1.0 Agent Card 声明
    public_key_pem  TEXT,                       -- 可选 Ed25519 公钥（验签与未来 A2A JWS）
    is_active       INTEGER NOT NULL DEFAULT 1
                    CHECK (is_active IN (0, 1)),
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

CREATE INDEX idx_agent_identities_owner
    ON agent_identities (owner_user_id, is_active);

CREATE INDEX idx_agent_identities_kind
    ON agent_identities (agent_kind, is_active);

-- ----------------------------------------------------------------------------
-- 3. repositories: 代码仓库元数据、策略配置与上游 Mirror 状态
-- ----------------------------------------------------------------------------
CREATE TABLE repositories (
    id                    TEXT PRIMARY KEY, -- UUIDv7
    owner_id              TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    owner_slug            TEXT NOT NULL,    -- 与 users.username 对齐，支撑 /{owner}/{repo}.git 路由
    name                  TEXT NOT NULL,    -- 仓库短名
    description           TEXT NOT NULL DEFAULT '',
    visibility            TEXT NOT NULL DEFAULT 'private'
                          CHECK (visibility IN ('public', 'internal', 'private')),
    default_branch        TEXT NOT NULL DEFAULT 'main', -- trunk 分支名
    storage_rel_path      TEXT NOT NULL UNIQUE,         -- 相对 $VERSET_DATA_DIR，如 repos/<repo_id>
    agents_md_sha256      TEXT,
    agents_md_cached      TEXT NOT NULL DEFAULT '',
    policy_json           TEXT NOT NULL DEFAULT '{}',   -- 合并门禁/审批/防抖/受保护路径配置
    mirror_enabled        INTEGER NOT NULL DEFAULT 0
                          CHECK (mirror_enabled IN (0, 1)),
    mirror_upstream_url   TEXT,
    mirror_auth_kind      TEXT NOT NULL DEFAULT 'none'
                          CHECK (mirror_auth_kind IN ('none', 'https_token_env', 'ssh_key_path')),
    mirror_auth_ref       TEXT,             -- 环境变量名或密钥路径引用（禁止明文密钥落库）
    mirror_interval_sec   INTEGER NOT NULL DEFAULT 0
                          CHECK (mirror_interval_sec >= 0),
    mirror_last_synced_at TEXT,
    mirror_last_status    TEXT NOT NULL DEFAULT 'never'
                          CHECK (mirror_last_status IN ('never', 'syncing', 'ok', 'failed')),
    mirror_last_error     TEXT,
    head_commit_sha       TEXT,
    jj_last_op_id         TEXT,
    is_archived           INTEGER NOT NULL DEFAULT 0
                          CHECK (is_archived IN (0, 1)),
    created_at            TEXT NOT NULL,
    updated_at            TEXT NOT NULL,
    UNIQUE (owner_id, name),
    UNIQUE (owner_slug, name)
);

CREATE INDEX idx_repositories_mirror_sync
    ON repositories (mirror_enabled, mirror_last_status, mirror_last_synced_at)
    WHERE mirror_enabled = 1;

-- ----------------------------------------------------------------------------
-- 4. intents: 开发意图、需求规格与 HITL-1 Plan Gate 审批状态
-- ----------------------------------------------------------------------------
CREATE TABLE intents (
    id                        TEXT PRIMARY KEY, -- UUIDv7
    repo_id                   TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    sequence_no               INTEGER NOT NULL CHECK (sequence_no >= 1), -- 仓内人类可读编号 #1, #2
    title                     TEXT NOT NULL,
    spec_markdown             TEXT NOT NULL DEFAULT '',
    origin_kind               TEXT NOT NULL DEFAULT 'web_ui'
                              CHECK (origin_kind IN ('web_ui', 'mcp', 'external_issue', 'spec_file', 'implicit_git_push')),
    external_ref              TEXT,             -- 外部 Issue URL 或仓内 spec 文件路径
    status                    TEXT NOT NULL DEFAULT 'draft'
                              CHECK (status IN ('draft', 'plan_pending', 'plan_approved', 'in_progress', 'completed', 'abandoned')),
    plan_markdown             TEXT NOT NULL DEFAULT '',
    plan_structured_json      TEXT NOT NULL DEFAULT '{}', -- 影响符号、目标 path_globs、测试策略
    plan_digest_sha256        TEXT,             -- 批复快照摘要，防止批复后静默篡改计划
    plan_version              INTEGER NOT NULL DEFAULT 0 CHECK (plan_version >= 0), -- 每次提交/修订 Plan 递增 +1，支撑 HITL-1 乐观并发锁
    created_by_user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    assigned_agent_id         TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    plan_proposed_by_agent_id TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    plan_proposed_at          TEXT,
    plan_approved_by_user_id  TEXT REFERENCES users(id) ON DELETE RESTRICT,
    plan_approved_at          TEXT,
    acceptance_criteria_json  TEXT NOT NULL DEFAULT '[]',
    is_tainted                INTEGER NOT NULL DEFAULT 0
                              CHECK (is_tainted IN (0, 1)), -- 源自不可信外部输入时标记为 1
    completed_at              TEXT,
    created_at                TEXT NOT NULL,
    updated_at                TEXT NOT NULL,
    UNIQUE (repo_id, sequence_no),
    CHECK (
        status != 'plan_approved'
        OR (plan_approved_by_user_id IS NOT NULL AND plan_approved_at IS NOT NULL)
    )
);

CREATE INDEX idx_intents_repo_status
    ON intents (repo_id, status, updated_at DESC);

CREATE INDEX idx_intents_assigned_agent
    ON intents (assigned_agent_id, status)
    WHERE assigned_agent_id IS NOT NULL;

-- ----------------------------------------------------------------------------
-- 5. capability_tokens: 作用域能力令牌 (vsc_*) 与人类 Git PAT (vsp_*)
--    严格绑定 operator_id x agent_identity_id x repo_id 及可选 intent_id
-- ----------------------------------------------------------------------------
CREATE TABLE capability_tokens (
    id                       TEXT PRIMARY KEY, -- UUIDv7
    token_kind               TEXT NOT NULL DEFAULT 'agent_capability'
                             CHECK (token_kind IN ('agent_capability', 'human_cli_pat')),
    token_prefix             TEXT NOT NULL
                             CHECK (token_prefix IN ('vsc_', 'vsp_')),
    token_hint               TEXT NOT NULL,    -- 脱敏展示片段，如 vsc_9f2a...c31b
    token_hash               TEXT NOT NULL UNIQUE, -- 原始 Bearer Token 的 SHA-256 hex
    operator_id              TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_identity_id        TEXT REFERENCES agent_identities(id) ON DELETE CASCADE,
    repo_id                  TEXT REFERENCES repositories(id) ON DELETE CASCADE,
    intent_id                TEXT REFERENCES intents(id) ON DELETE SET NULL,
    scopes_json              TEXT NOT NULL DEFAULT '["read:repo","write:changes"]',
    write_path_globs_json    TEXT NOT NULL DEFAULT '["**"]',
    deny_path_globs_json     TEXT NOT NULL DEFAULT '[".git/**",".jj/**",".verset/**",".forge/**",".github/workflows/**",".gitlab-ci.yml","AGENTS.md"]',
    allowed_branches_json    TEXT NOT NULL DEFAULT '[]',
    egress_policy_json       TEXT NOT NULL DEFAULT '{"mode":"deny_all","allowlist":[]}',
    max_cost_usd             REAL CHECK (max_cost_usd IS NULL OR max_cost_usd >= 0),
    max_tokens               INTEGER CHECK (max_tokens IS NULL OR max_tokens >= 0),
    max_verification_runs    INTEGER CHECK (max_verification_runs IS NULL OR max_verification_runs >= 0),
    max_concurrent_sandboxes INTEGER NOT NULL DEFAULT 1
                             CHECK (max_concurrent_sandboxes >= 0),
    taint_state              TEXT NOT NULL DEFAULT 'clean'
                             CHECK (taint_state IN ('clean', 'tainted', 'quarantined')),
    tainted_at               TEXT,
    taint_reason             TEXT,
    expires_at               TEXT NOT NULL,
    revoked_at               TEXT,
    last_used_at             TEXT,
    created_at               TEXT NOT NULL,
    CHECK (
        (token_kind = 'agent_capability' AND token_prefix = 'vsc_' AND agent_identity_id IS NOT NULL AND repo_id IS NOT NULL)
        OR
        (token_kind = 'human_cli_pat' AND token_prefix = 'vsp_' AND agent_identity_id IS NULL)
    )
);

CREATE INDEX idx_capability_tokens_binding
    ON capability_tokens (operator_id, agent_identity_id, repo_id)
    WHERE revoked_at IS NULL;

CREATE INDEX idx_capability_tokens_repo_intent
    ON capability_tokens (repo_id, intent_id, taint_state)
    WHERE revoked_at IS NULL;

CREATE INDEX idx_capability_tokens_expires
    ON capability_tokens (expires_at)
    WHERE revoked_at IS NULL;

-- ----------------------------------------------------------------------------
-- 6. change_stacks: 变更栈 (与 intents 呈 N:1，预留 v0.1.5 Best-of-N 字段)
-- ----------------------------------------------------------------------------
CREATE TABLE change_stacks (
    id                TEXT PRIMARY KEY, -- UUIDv7
    repo_id           TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    intent_id         TEXT REFERENCES intents(id) ON DELETE SET NULL, -- 允许 1 个 Intent 下派生 N 个 Stack
    sequence_no       INTEGER NOT NULL CHECK (sequence_no >= 1), -- 仓内人类可读编号 !1, !2
    title             TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    target_branch     TEXT NOT NULL DEFAULT 'main',
    base_commit_sha   TEXT NOT NULL,    -- 栈底所基于的 trunk commit SHA
    status            TEXT NOT NULL DEFAULT 'open'
                      CHECK (status IN ('open', 'merging', 'merged', 'closed')),
    source_kind       TEXT NOT NULL DEFAULT 'git_push'
                      CHECK (source_kind IN ('git_push', 'agit', 'jj_sync', 'mcp', 'mirror')),
    source_ref        TEXT,             -- 如 refs/heads/feat/auth 或 refs/for/main/topic-1
    operator_id       TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id TEXT REFERENCES agent_identities(id) ON DELETE SET NULL, -- 人类直推时为 NULL
    is_selected       INTEGER NOT NULL DEFAULT 1
                      CHECK (is_selected IN (0, 1)), -- v0.1 默认 1；v0.1.5 Best-of-N 标示中选候选栈
    rank              INTEGER CHECK (rank IS NULL OR rank >= 1), -- v0.1.5 预留 Eval 排名
    head_jj_change_id TEXT,
    merge_commit_sha  TEXT,
    merged_by_user_id TEXT REFERENCES users(id) ON DELETE RESTRICT,
    merged_at         TEXT,
    closed_at         TEXT,
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL,
    UNIQUE (repo_id, sequence_no)
);

CREATE INDEX idx_change_stacks_repo_status
    ON change_stacks (repo_id, status, updated_at DESC);

CREATE INDEX idx_change_stacks_intent_rank
    ON change_stacks (intent_id, is_selected DESC, rank ASC, created_at ASC)
    WHERE intent_id IS NOT NULL;

CREATE INDEX idx_change_stacks_repo_source_ref
    ON change_stacks (repo_id, source_ref, status)
    WHERE source_ref IS NOT NULL;

-- ----------------------------------------------------------------------------
-- 7. changes: 最小协作原子变更单元 (以仓库内 jj_change_id 为恒定锚点)
-- ----------------------------------------------------------------------------
CREATE TABLE changes (
    id                         TEXT PRIMARY KEY, -- UUIDv7
    repo_id                    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    stack_id                   TEXT NOT NULL REFERENCES change_stacks(id) ON DELETE CASCADE,
    jj_change_id               TEXT NOT NULL,    -- 32 字符 reverse-hex (k-z)
    parent_change_id           TEXT REFERENCES changes(id) ON DELETE SET NULL, -- 栈内前驱 Change
    position                   INTEGER NOT NULL CHECK (position >= 1), -- 1-based 拓扑序（刻意不用 UNIQUE 避免级联重排中间态冲突）
    title                      TEXT NOT NULL,
    description                TEXT NOT NULL DEFAULT '',
    current_revision_id        TEXT REFERENCES change_revisions(id) ON DELETE SET NULL, -- 2-step 事务插入后回填
    current_revision_no        INTEGER NOT NULL DEFAULT 0 CHECK (current_revision_no >= 0),
    current_commit_sha         TEXT NOT NULL DEFAULT '',
    current_tree_sha           TEXT NOT NULL DEFAULT '',
    conflict_state             TEXT NOT NULL DEFAULT 'clean'
                               CHECK (conflict_state IN ('clean', 'conflicted')),
    conflict_paths_json        TEXT NOT NULL DEFAULT '[]',
    review_state               TEXT NOT NULL DEFAULT 'pending'
                               CHECK (review_state IN ('pending', 'changes_requested', 'approved', 'merged')),
    latest_verification_status TEXT NOT NULL DEFAULT 'pending'
                               CHECK (latest_verification_status IN ('pending', 'passed', 'failed', 'flaky')),
    operator_id                TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id          TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    tainted_origin             INTEGER NOT NULL DEFAULT 0 CHECK (tainted_origin IN (0, 1)), -- 源自 tainted 会话时强标记
    additions                  INTEGER NOT NULL DEFAULT 0 CHECK (additions >= 0),
    deletions                  INTEGER NOT NULL DEFAULT 0 CHECK (deletions >= 0),
    files_changed              INTEGER NOT NULL DEFAULT 0 CHECK (files_changed >= 0),
    merged_at                  TEXT,
    created_at                 TEXT NOT NULL,
    updated_at                 TEXT NOT NULL,
    UNIQUE (repo_id, jj_change_id)
);

CREATE INDEX idx_changes_stack_position
    ON changes (stack_id, position ASC);

CREATE INDEX idx_changes_parent
    ON changes (parent_change_id)
    WHERE parent_change_id IS NOT NULL;

CREATE INDEX idx_changes_repo_review_state
    ON changes (repo_id, review_state, conflict_state);

CREATE INDEX idx_changes_operator_agent
    ON changes (operator_id, agent_identity_id);

-- ----------------------------------------------------------------------------
-- 8. agent_runs: Agent 执行会话与 OTel GenAI / Agent Trace 轨迹索引
-- ----------------------------------------------------------------------------
CREATE TABLE agent_runs (
    id                     TEXT PRIMARY KEY, -- UUIDv7
    repo_id                TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    intent_id              TEXT REFERENCES intents(id) ON DELETE SET NULL,
    stack_id               TEXT REFERENCES change_stacks(id) ON DELETE SET NULL,
    change_id              TEXT REFERENCES changes(id) ON DELETE SET NULL,
    operator_id            TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id      TEXT NOT NULL REFERENCES agent_identities(id) ON DELETE RESTRICT,
    capability_token_id    TEXT REFERENCES capability_tokens(id) ON DELETE SET NULL,
    otel_trace_id          TEXT,             -- 32-hex W3C Trace ID
    otel_root_span_id      TEXT,             -- 16-hex Span ID
    gen_ai_provider        TEXT NOT NULL DEFAULT 'unknown',     -- gen_ai.provider.name
    gen_ai_request_model   TEXT NOT NULL DEFAULT 'unknown',     -- gen_ai.request.model
    gen_ai_response_model  TEXT,                                -- gen_ai.response.model
    status                 TEXT NOT NULL DEFAULT 'running'
                           CHECK (status IN ('planning', 'running', 'waiting_hitl', 'completed', 'failed', 'aborted')),
    input_tokens           INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens          INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens      INTEGER NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cost_usd               REAL NOT NULL DEFAULT 0.0 CHECK (cost_usd >= 0.0),
    duration_ms            INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    prompt_digest_sha256   TEXT,
    trajectory_format      TEXT NOT NULL DEFAULT 'otel_genai_jsonl'
                           CHECK (trajectory_format IN ('otel_genai_jsonl', 'agent_trace_json', 'raw_text')),
    trajectory_blob_sha256 TEXT,             -- 指向 $VERSET_DATA_DIR/blobs/sha256/...
    trajectory_size_bytes  INTEGER NOT NULL DEFAULT 0 CHECK (trajectory_size_bytes >= 0),
    agent_trace_json       TEXT NOT NULL DEFAULT '{}', -- Agent Trace RFC 文件与行范围归属摘要
    summary_text           TEXT NOT NULL DEFAULT '',
    error_message          TEXT,
    started_at             TEXT NOT NULL,
    ended_at               TEXT,
    created_at             TEXT NOT NULL,
    updated_at             TEXT NOT NULL
);

CREATE INDEX idx_agent_runs_repo_status
    ON agent_runs (repo_id, status, started_at DESC);

CREATE INDEX idx_agent_runs_change
    ON agent_runs (change_id, started_at DESC)
    WHERE change_id IS NOT NULL;

CREATE INDEX idx_agent_runs_intent_stack
    ON agent_runs (intent_id, stack_id);

CREATE INDEX idx_agent_runs_otel_trace
    ON agent_runs (otel_trace_id)
    WHERE otel_trace_id IS NOT NULL;

CREATE INDEX idx_agent_runs_trajectory_blob
    ON agent_runs (trajectory_blob_sha256)
    WHERE trajectory_blob_sha256 IS NOT NULL;

-- ----------------------------------------------------------------------------
-- 9. change_revisions: Change 历次修订不可变快照 (Patchset / Rebase 记录)
-- ----------------------------------------------------------------------------
CREATE TABLE change_revisions (
    id                      TEXT PRIMARY KEY, -- UUIDv7
    repo_id                 TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    change_id               TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    revision_no             INTEGER NOT NULL CHECK (revision_no >= 1),
    commit_sha              TEXT NOT NULL,
    tree_sha                TEXT NOT NULL,    -- 内容树哈希：纯 rebase 不改代码时保持不变，用于保留校验与审批
    parent_commit_shas_json TEXT NOT NULL DEFAULT '[]',
    jj_op_id                TEXT,             -- 产出本修订的 .jj Operation Log ID
    operator_id             TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id       TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    agent_run_id            TEXT REFERENCES agent_runs(id) ON DELETE SET NULL,
    change_source           TEXT NOT NULL DEFAULT 'git_push'
                            CHECK (change_source IN ('git_push', 'agit', 'jj_sync', 'mcp', 'server_rebase', 'mirror_sync')),
    conflict_state          TEXT NOT NULL DEFAULT 'clean'
                            CHECK (conflict_state IN ('clean', 'conflicted')),
    is_divergent            INTEGER NOT NULL DEFAULT 0 CHECK (is_divergent IN (0, 1)),
    tainted_origin          INTEGER NOT NULL DEFAULT 0 CHECK (tainted_origin IN (0, 1)),
    commit_message          TEXT NOT NULL DEFAULT '',
    touched_paths_json      TEXT NOT NULL DEFAULT '[]',
    provenance_json         TEXT NOT NULL DEFAULT '{}', -- 兼容 git-ai refs/notes/ai 与 Agent Trace 归属
    created_at              TEXT NOT NULL,
    UNIQUE (change_id, revision_no)
);

CREATE INDEX idx_change_revisions_repo_commit
    ON change_revisions (repo_id, commit_sha);

CREATE INDEX idx_change_revisions_change_tree
    ON change_revisions (change_id, tree_sha);

CREATE INDEX idx_change_revisions_agent_run
    ON change_revisions (agent_run_id)
    WHERE agent_run_id IS NOT NULL;

CREATE INDEX idx_change_revisions_jj_op
    ON change_revisions (repo_id, jj_op_id)
    WHERE jj_op_id IS NOT NULL;

-- ----------------------------------------------------------------------------
-- 10. review_decisions: 审查裁决与数据库层 Author/Approver 硬隔离约束
-- ----------------------------------------------------------------------------
CREATE TABLE review_decisions (
    id                 TEXT PRIMARY KEY, -- UUIDv7
    repo_id            TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    change_id          TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    change_revision_id TEXT NOT NULL REFERENCES change_revisions(id) ON DELETE CASCADE,
    reviewer_user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reviewer_agent_id  TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    decision                 TEXT NOT NULL
                             CHECK (decision IN ('approved', 'changes_requested', 'commented')),
    approved_tree_sha        TEXT NOT NULL,    -- 裁决对应的 tree_sha；Rebase 不改源码树时可延续有效
    acknowledge_tainted_origin INTEGER NOT NULL DEFAULT 0 CHECK (acknowledge_tainted_origin IN (0, 1)), -- 若 Change 含污点来源，须人类显式确认
    body                     TEXT NOT NULL DEFAULT '',
    is_superseded      INTEGER NOT NULL DEFAULT 0 CHECK (is_superseded IN (0, 1)),
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL,
    -- 物理阻断任何 Agent 实体写入 'approved' 权威裁决
    CHECK (reviewer_agent_id IS NULL OR decision != 'approved')
);

CREATE INDEX idx_review_decisions_change_active
    ON review_decisions (change_id, is_superseded, decision, approved_tree_sha);

CREATE INDEX idx_review_decisions_reviewer
    ON review_decisions (reviewer_user_id, created_at DESC);

CREATE UNIQUE INDEX uq_review_decisions_active_human
    ON review_decisions (change_id, reviewer_user_id)
    WHERE reviewer_agent_id IS NULL AND is_superseded = 0;

CREATE UNIQUE INDEX uq_review_decisions_active_agent
    ON review_decisions (change_id, reviewer_agent_id)
    WHERE reviewer_agent_id IS NOT NULL AND is_superseded = 0;

-- ----------------------------------------------------------------------------
-- 11. review_comments: 锚定 jj_change_id 的行级线程批注
-- ----------------------------------------------------------------------------
CREATE TABLE review_comments (
    id                  TEXT PRIMARY KEY, -- UUIDv7
    repo_id             TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    change_id           TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    change_revision_id  TEXT NOT NULL REFERENCES change_revisions(id) ON DELETE CASCADE,
    parent_comment_id   TEXT REFERENCES review_comments(id) ON DELETE CASCADE,
    author_user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    author_agent_id     TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    file_path           TEXT,
    line_start          INTEGER CHECK (line_start IS NULL OR line_start >= 1),
    line_end            INTEGER CHECK (line_end IS NULL OR (line_start IS NOT NULL AND line_end >= line_start)),
    side                TEXT CHECK (side IS NULL OR side IN ('base', 'head')),
    anchor_hunk_hash    TEXT,             -- 上下文切片哈希，辅助 Rebase 后重新锚定行号
    body_markdown       TEXT NOT NULL,
    severity            TEXT NOT NULL DEFAULT 'info'
                        CHECK (severity IN ('info', 'suggestion', 'blocking')),
    status              TEXT NOT NULL DEFAULT 'open'
                        CHECK (status IN ('open', 'resolved', 'outdated')),
    resolved_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
    resolved_at         TEXT,
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL
);

CREATE INDEX idx_review_comments_change_status
    ON review_comments (change_id, status, created_at ASC);

CREATE INDEX idx_review_comments_revision
    ON review_comments (change_revision_id);

CREATE INDEX idx_review_comments_parent
    ON review_comments (parent_comment_id)
    WHERE parent_comment_id IS NOT NULL;

-- ----------------------------------------------------------------------------
-- 12. verification_bundles: 绑定 (change_id, tree_sha) 的可复现验证证据包
-- ----------------------------------------------------------------------------
CREATE TABLE verification_bundles (
    id                      TEXT PRIMARY KEY, -- UUIDv7
    repo_id                 TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    stack_id                TEXT NOT NULL REFERENCES change_stacks(id) ON DELETE CASCADE,
    change_id               TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    change_revision_id      TEXT NOT NULL REFERENCES change_revisions(id) ON DELETE CASCADE,
    intent_id               TEXT REFERENCES intents(id) ON DELETE SET NULL,
    agent_run_id            TEXT REFERENCES agent_runs(id) ON DELETE SET NULL,
    commit_sha              TEXT NOT NULL,
    tree_sha                TEXT NOT NULL,
    runner_kind             TEXT NOT NULL
                            CHECK (runner_kind IN ('rootless_container', 'dagger', 'external_webhook')),
    status                  TEXT NOT NULL DEFAULT 'pending'
                            CHECK (status IN ('pending', 'passed', 'failed', 'flaky')),
    triggered_by_user_id    TEXT REFERENCES users(id) ON DELETE SET NULL,
    triggered_by_agent_id   TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    environment_digest      TEXT NOT NULL DEFAULT '', -- OCI Image / Dagger / 未来 Firecracker Rootfs Digest
    network_policy          TEXT NOT NULL DEFAULT 'none'
                            CHECK (network_policy IN ('none', 'allowlist_proxy')),
    command_json            TEXT NOT NULL DEFAULT '[]',
    dagger_cache_hit        INTEGER NOT NULL DEFAULT 0 CHECK (dagger_cache_hit IN (0, 1)),
    exit_code               INTEGER,
    duration_ms             INTEGER CHECK (duration_ms IS NULL OR duration_ms >= 0),
    tests_total             INTEGER NOT NULL DEFAULT 0 CHECK (tests_total >= 0),
    tests_passed            INTEGER NOT NULL DEFAULT 0 CHECK (tests_passed >= 0),
    tests_failed            INTEGER NOT NULL DEFAULT 0 CHECK (tests_failed >= 0),
    tests_skipped           INTEGER NOT NULL DEFAULT 0 CHECK (tests_skipped >= 0),
    coverage_delta_pct      REAL,
    flaky_tests_json        TEXT NOT NULL DEFAULT '[]',
    sast_summary_json       TEXT NOT NULL DEFAULT '{}',
    stdout_blob_sha256      TEXT,             -- 标准输出日志 Blob SHA-256
    stdout_size_bytes       INTEGER NOT NULL DEFAULT 0 CHECK (stdout_size_bytes >= 0),
    stderr_blob_sha256      TEXT,             -- 标准错误日志 Blob SHA-256
    stderr_size_bytes       INTEGER NOT NULL DEFAULT 0 CHECK (stderr_size_bytes >= 0),
    artifacts_json          TEXT NOT NULL DEFAULT '[]', -- [{kind, blob_sha256, size_bytes, mime_type, uri}]
    attestation_format      TEXT NOT NULL DEFAULT 'none'
                            CHECK (attestation_format IN ('none', 'in-toto-dsse-v1')),
    attestation_blob_sha256 TEXT,             -- Phase 2+ SLSA / in-toto DSSE 信封 Blob SHA-256
    external_run_url        TEXT,
    started_at              TEXT,
    finished_at             TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL
);

CREATE INDEX idx_verification_bundles_change_tree
    ON verification_bundles (change_id, tree_sha, created_at DESC, id DESC);

CREATE INDEX idx_verification_bundles_stack_status
    ON verification_bundles (stack_id, status, created_at DESC);

CREATE INDEX idx_verification_bundles_stdout_blob
    ON verification_bundles (stdout_blob_sha256)
    WHERE stdout_blob_sha256 IS NOT NULL;

CREATE INDEX idx_verification_bundles_stderr_blob
    ON verification_bundles (stderr_blob_sha256)
    WHERE stderr_blob_sha256 IS NOT NULL;

CREATE INDEX idx_verification_bundles_attest_blob
    ON verification_bundles (attestation_blob_sha256)
    WHERE attestation_blob_sha256 IS NOT NULL;

-- ----------------------------------------------------------------------------
-- 13. context_snapshots: 增量代码智能索引 (v0.1 Repo Map & Repo Memory)
-- ----------------------------------------------------------------------------
CREATE TABLE context_snapshots (
    id                   TEXT PRIMARY KEY, -- UUIDv7
    repo_id              TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    branch_name          TEXT NOT NULL DEFAULT 'main',
    commit_sha           TEXT NOT NULL,
    tree_sha             TEXT NOT NULL,
    index_kind           TEXT NOT NULL
                         CHECK (index_kind IN ('tree_sitter_repomap', 'repo_memory', 'scip_graph', 'zoekt_shard')),
    status               TEXT NOT NULL DEFAULT 'ready'
                         CHECK (status IN ('building', 'ready', 'failed', 'stale')),
    token_budget         INTEGER NOT NULL DEFAULT 1500 CHECK (token_budget >= 0), -- Repo Map 默认 1500 (VERSET_REPOMAP_MAX_TOKENS 合法范围 256–2048)
    token_count          INTEGER NOT NULL DEFAULT 0 CHECK (token_count >= 0),
    file_count           INTEGER NOT NULL DEFAULT 0 CHECK (file_count >= 0),
    symbol_count         INTEGER NOT NULL DEFAULT 0 CHECK (symbol_count >= 0),
    summary_inline       TEXT NOT NULL DEFAULT '', -- <= ~16 KB 压缩骨架直接内联，供 MCP 亚毫秒返回
    snapshot_blob_sha256 TEXT,             -- 全量 AST/符号拓扑 Blob SHA-256
    snapshot_size_bytes  INTEGER NOT NULL DEFAULT 0 CHECK (snapshot_size_bytes >= 0),
    build_duration_ms    INTEGER NOT NULL DEFAULT 0 CHECK (build_duration_ms >= 0),
    error_message        TEXT,
    created_at           TEXT NOT NULL,
    UNIQUE (repo_id, tree_sha, index_kind)
);

CREATE INDEX idx_context_snapshots_repo_latest
    ON context_snapshots (repo_id, branch_name, index_kind, created_at DESC);

CREATE INDEX idx_context_snapshots_blob
    ON context_snapshots (snapshot_blob_sha256)
    WHERE snapshot_blob_sha256 IS NOT NULL;

-- ----------------------------------------------------------------------------
-- 14. audit_events: 不可篡改追加写安全与协作审计账本
-- ----------------------------------------------------------------------------
CREATE TABLE audit_events (
    id                  TEXT PRIMARY KEY, -- UUIDv7
    repo_id             TEXT REFERENCES repositories(id) ON DELETE SET NULL,
    actor_user_id       TEXT REFERENCES users(id) ON DELETE SET NULL,
    actor_agent_id      TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    capability_token_id TEXT REFERENCES capability_tokens(id) ON DELETE SET NULL,
    event_type          TEXT NOT NULL,
    severity            TEXT NOT NULL DEFAULT 'info'
                        CHECK (severity IN ('info', 'warning', 'security_block', 'critical')),
    resource_type       TEXT NOT NULL,
    resource_id         TEXT,
    outcome             TEXT NOT NULL
                        CHECK (outcome IN ('allowed', 'denied', 'succeeded', 'failed')),
    client_ip           TEXT,
    request_id          TEXT,
    metadata_json       TEXT NOT NULL DEFAULT '{}',
    created_at          TEXT NOT NULL
);

CREATE INDEX idx_audit_events_repo_time
    ON audit_events (repo_id, created_at DESC);

CREATE INDEX idx_audit_events_actor_time
    ON audit_events (actor_user_id, actor_agent_id, created_at DESC);

CREATE INDEX idx_audit_events_type_sev_time
    ON audit_events (event_type, severity, created_at DESC);

CREATE INDEX idx_audit_events_resource
    ON audit_events (resource_type, resource_id, created_at DESC);

-- Append-Only 保护：禁止删除审计记录；禁止修改核心审计载荷，同时允许父表删除触发 ON DELETE SET NULL
CREATE TRIGGER trg_audit_events_no_delete
BEFORE DELETE ON audit_events
BEGIN
    SELECT RAISE(ABORT, 'audit_events is append-only: DELETE is forbidden');
END;

CREATE TRIGGER trg_audit_events_no_content_update
BEFORE UPDATE ON audit_events
WHEN OLD.id IS NOT NEW.id
  OR OLD.event_type IS NOT NEW.event_type
  OR OLD.severity IS NOT NEW.severity
  OR OLD.resource_type IS NOT NEW.resource_type
  OR OLD.resource_id IS NOT NEW.resource_id
  OR OLD.outcome IS NOT NEW.outcome
  OR OLD.metadata_json IS NOT NEW.metadata_json
  OR OLD.created_at IS NOT NEW.created_at
BEGIN
    SELECT RAISE(ABORT, 'audit_events is append-only: content UPDATE is forbidden');
END;
```

### 3.1 外键 `ON DELETE` 策略与孤儿数据防呆矩阵

| 外键关系模式 | 采用策略 | 架构理由 |
| :--- | :--- | :--- |
| 历史责任人与创建者引用（`repositories.owner_id`、`intents.created_by_user_id`、`intents.plan_approved_by_user_id`、`change_stacks.operator_id`、`changes.operator_id`、`change_revisions.operator_id`、`review_decisions.reviewer_user_id`、`review_comments.author_user_id`、`agent_runs.operator_id`） | `ON DELETE RESTRICT` | **禁止物理硬删产生业务记录的自然人账户**（离职或停用应置 `users.is_active = 0`），避免操作责任链与审批记录静默丢失或外键崩塌 |
| 活跃代理注册引用（`agent_runs.agent_identity_id`） | `ON DELETE RESTRICT` | 凡产生过执行轨迹的 `agent_identities` 只能通过 `is_active = 0` 停用，不可抹除运行溯源 |
| 仓库容器归属子树（`intents.repo_id`、`change_stacks.repo_id`、`changes.repo_id`、`change_revisions.repo_id`、`review_*`、`verification_bundles`、`context_snapshots`、`capability_tokens`） | `ON DELETE CASCADE` | 删除仓库时级联清理其附属工作对象；随之同步清理物理路径 `$VERSET_DATA_DIR/repos/<repo_id>` 并由 Blob GC 回收无引用对象 |
| 堆栈内上下级（`changes.stack_id`、`change_revisions.change_id`、`review_comments.parent_comment_id`） | `ON DELETE CASCADE` | 子记录脱离父级后无独立存在意义 |
| 审计日志与可选解绑关联（`audit_events.*`、`capability_tokens.intent_id`、`change_stacks.intent_id`、`changes.current_revision_id`、`changes.parent_change_id`、`agent_identities.owner_user_id`） | `ON DELETE SET NULL` | 删除仓库或撤销 Intent 后，`audit_events` 历史依然完整保留；注意 `trg_audit_events_no_content_update` 触发器显式豁免外键置空更新，避免阻断正常级联 |

### 3.2 Migration `00002_comprehensive_features.sql`（Schema v2：新增 14 张表与扩展列）

实际迁移脚本位于 `internal/store/sqlite/migrations/00002_comprehensive_features.sql`（`goose` `schema_version = 2`），在保持 `00001` 全部 14 张核心表完全向后兼容的前提下，增量扩展单节点完整能力：

#### 1) 新增 14 张扩展表（Tables 15–28）

| 序号 | 表名 | 主键 / 唯一约束 | 核心列与外键/检查约束 | 业务职责 |
| :---: | :--- | :--- | :--- | :--- |
| 15 | `user_sessions` | `session_id` (`TEXT PK`), `UNIQUE(token_hash)` | `user_id -> users(id) CASCADE`, `csrf_token`, `user_agent`, `ip_addr`, `expires_at`, `revoked_at` | Web 浏览器 `HttpOnly` Cookie 登录会话与 `X-CSRF-Token` 绑定 |
| 16 | `organizations` | `org_id` (`TEXT PK`), `UNIQUE(slug)` | `display_name`, `description`, `policy_json`, `created_by_user_id -> users(id)` | 多人协作组织命名空间与组织级默认策略 |
| 17 | `organization_members` | `PK(org_id, user_id)` | `org_id CASCADE`, `user_id CASCADE`, `role IN ('owner','maintainer','member')` | 组织成员角色关系 |
| 18 | `teams` | `team_id` (`TEXT PK`), `UNIQUE(org_id, slug)` | `org_id CASCADE`, `name`, `parent_team_id -> teams(team_id) SET NULL` | 支持父子层级继承的组织团队 |
| 19 | `team_members` | `PK(team_id, user_id)` | `team_id CASCADE`, `user_id CASCADE`, `role IN ('maintainer','member')` | 团队成员与维护者归属 |
| 20 | `repository_collaborators` | `PK(repo_id, user_id)` | `repo_id CASCADE`, `user_id CASCADE`, `permission IN ('read','triage','write','maintain','admin')` | 仓库直接协作者权限授予 |
| 21 | `repository_teams` | `PK(repo_id, team_id)` | `repo_id CASCADE`, `team_id CASCADE`, `permission IN ('read','triage','write','maintain','admin')` | 仓库按团队（含祖先团队继承）授予的 RBAC 权限 |
| 22 | `releases` | `release_id` (`TEXT PK`), `UNIQUE(repo_id, tag_name)` | `repo_id CASCADE`, `target_commitish`, `name`, `body_markdown`, `is_draft`, `is_prerelease`, `is_immutable`, `attestation_blob_sha256`, `created_by_user_id -> users(id)`, `published_at` | 仓库版本发布与单向不可变锁定（关联 Ed25519 DSSE 签章 Blob） |
| 23 | `release_assets` | `asset_id` (`TEXT PK`), `UNIQUE(release_id, name)` | `release_id CASCADE`, `repo_id CASCADE`, `content_type`, `size_bytes >= 0`, `blob_sha256`, `download_count >= 0` | 内容寻址 Release 二进制附件与下载计数 |
| 24 | `outbound_webhooks` | `webhook_id` (`TEXT PK`) | `repo_id CASCADE`, `url`, `secret`, `events_json`, `is_active`, `created_by_user_id -> users(id)` | 仓库级出站事件 Webhook 订阅配置 |
| 25 | `webhook_deliveries` | `delivery_id` (`TEXT PK`) | `webhook_id CASCADE`, `repo_id CASCADE`, `event_type`, `payload_json`, `status_code`, `response_body`, `attempt_count >= 1`, `delivered_at`, `error_message` | 出站 Webhook 投递流水、重试计数与重投来源 |
| 26 | `notifications` | `notification_id` (`TEXT PK`) | `user_id CASCADE`, `repo_id CASCADE`, `kind`, `title`, `body`, `target_type`, `target_id`, `is_read`, `read_at` | 人类站内通知收件箱（联动 SSE `notification.created`） |
| 27 | `idempotency_records` | `cache_key` (`TEXT PK`) | `method`, `path`, `request_hash`, `status_code`, `content_type`, `response_body` (`BLOB`), `expires_at` | 跨进程重启持久化的 24h HTTP `Idempotency-Key` 响应缓存 |
| 28 | `repo_memory_entries` | `memory_id` (`TEXT PK`), `UNIQUE(repo_id, key)` | `repo_id CASCADE`, `category` (默认 `'general'`), `content`, `source_run_id`, `updated_by` | 仓库级结构化持久知识条目（供 MCP `repo-memory` 与 REST `/memory` 读写） |

#### 2) 对 `00001` 既有表的增量扩展列（`ALTER TABLE ADD COLUMN`）与索引

- **`repositories`**（+6 列 + 索引 `idx_repositories_org_id`）：
  - `org_id TEXT REFERENCES organizations(org_id) ON DELETE SET NULL`
  - `mirror_provider TEXT NOT NULL DEFAULT ''`
  - `mirror_upstream_trunk_branch TEXT NOT NULL DEFAULT ''`
  - `mirror_webhook_secret_ref TEXT NOT NULL DEFAULT ''`
  - `mirror_bidirectional INTEGER NOT NULL DEFAULT 0 CHECK (mirror_bidirectional IN (0, 1))`
  - `mirror_remote_api_base TEXT NOT NULL DEFAULT ''`
- **`review_comments`**（+2 列）：
  - `suggested_patch TEXT NOT NULL DEFAULT ''`（行内建议补丁统一 Diff）
  - `suggestion_applied_rev_id TEXT NOT NULL DEFAULT ''`（一键应用建议后关联的 `change_revisions.id`）
- **`verification_bundles`**（+3 列 + 索引 `idx_verification_bundles_token_status`、`idx_verification_bundles_repo_status`）：
  - `triggered_by_token_id TEXT REFERENCES capability_tokens(id) ON DELETE SET NULL`（支撑 `max_concurrent_sandboxes` 与单 Token 配额实时统计）
  - `diagnostics_json TEXT NOT NULL DEFAULT '[]'`（SARIF 2.1.0 解析后的结构化诊断注释数组）
  - `coverage_report_json TEXT NOT NULL DEFAULT '{}'`（Cobertura XML 解析后的逐文件/汇总覆盖率报告）

---

## 4. PostgreSQL 平滑迁移兼容说明与无方言锁死约定

当团队从单机 SQLite（Phase 1）向高并发或多节点 PostgreSQL（Phase 3，>= PostgreSQL 16/18）演进时，通过下述类型映射与编码约束实现低成本平滑迁移，无需重写核心领域逻辑。

### 4.1 SQLite $\leftrightarrow$ PostgreSQL 类型与特性映射表

| 概念用途 | SQLite (v0.1) 定义 | PostgreSQL (Phase 3) 映射 | 迁移与零摩擦要点 |
| :--- | :--- | :--- | :--- |
| 实体主键与外键 | `TEXT` (UUIDv7 36 字符) | `UUID` | Go 层始终传递标准 RFC 9562 字符串，`pgx` 与 `sqlite` 驱动双向原生解析，无需 `AUTOINCREMENT`/`SERIAL` |
| 时间戳 | `TEXT` (RFC3339 UTC 微秒) | `TIMESTAMPTZ` | 固定 `YYYY-MM-DDTHH:MM:SS.ssssssZ` 字符串可直接 `::timestamptz` 无损导入 PostgreSQL |
| 布尔标量 | `INTEGER CHECK (col IN (0, 1))` | `BOOLEAN` | 领域模型 `struct` 字段用 Go `bool`；由各自 `store` 实现或 `sqlc` 类型扫描层完成映射 |
| 浮点金额/指标 | `REAL` | `DOUBLE PRECISION` (成本账本可选 `NUMERIC(12,6)`) | `cost_usd`、`coverage_delta_pct` 在 Go 侧以 `float64` 映射 |
| 结构化 JSON 载荷 | `TEXT NOT NULL DEFAULT '{}'` | `JSONB NOT NULL DEFAULT '{}'::jsonb` | Phase 3 可在 PG 侧为 `artifacts_json`、`agent_trace_json`、`policy_json` 增设 GIN 索引 |
| 循环引用外键 (`changes.current_revision_id`) | 建表直接声明前向 `REFERENCES` | 建表声明列为 `UUID NULL`，在 `change_revisions` 创建后执行 `ALTER TABLE changes ADD CONSTRAINT fk_changes_current_revision FOREIGN KEY (...) DEFERRABLE INITIALLY DEFERRED` | PostgreSQL 不允许在 `CREATE TABLE` 阶段引用尚未创建的表；在 PG 迁移脚本中用 `ALTER TABLE` 后置绑定 |
| 不可变审计保护 | `BEFORE DELETE` / `BEFORE UPDATE` SQLite Triggers | PostgreSQL `BEFORE DELETE OR UPDATE` PL/pgSQL Trigger（豁免 FK `SET NULL`）+ `REVOKE UPDATE, DELETE` | 角色权限与触发器双保险 |
| Phase 3 向量扩展预留 | 不依赖（v0.1 禁用向量库） | 在 `context_snapshots` 增加可选 `embedding vector(1536)`（`pgvector`） | 通过增量 `goose` 迁移追加，不影响 v0.1 列契约 |

### 4.2 严禁方言锁死的编码约定（No Dialect Lock-In Rules）

1. **接口抽象边界**：所有 SQL 语句必须封装于 `internal/store/sqlite`（及未来 `internal/store/postgres`），向 `internal/domain`、`internal/mcp`、`internal/hitl`、`internal/vcs/jjengine` 仅暴露强类型 Go 接口与领域结构体，禁止上游业务包拼接任何 SQL。
2. **禁止自增主键与数据库侧时间戳生成**：严禁使用 `AUTOINCREMENT`、`SERIAL`、`last_insert_rowid()` 或 SQLite 私有格式 `datetime('now')`（后者输出不含 `T` 和 `Z`，违反 RFC3339）；主键 UUIDv7 与 UTC RFC3339 时间戳一律由 Go 控制面统一生成并显式传入 `INSERT`/`UPDATE`。
3. **统一 UPSERT 语法**：禁止使用 SQLite 独有的 `INSERT OR REPLACE`（会导致隐式删除重建从而破坏外键及触发器）；统一使用标准 SQL `INSERT INTO ... VALUES (...) ON CONFLICT (...) DO UPDATE SET ...`（SQLite 3.24+ 与 PostgreSQL 9.5+ 完全通用）。
4. **避免方言专用谓词侵入核心逻辑**：DDL 中的 `CHECK` 仅使用标准 `IN (...)`、`>=`、`IS NOT NULL`；不使用 SQLite `GLOB`、`REGEXP`、`WITHOUT ROWID`；`jj_change_id` 32 位 `k–z` 字符集校验在 Go 领域层完成。
5. **JSON 过滤参数化下推**：业务逻辑若依赖仓库 `policy_json` 开关，应在 Go 层反序列化为强类型 `RepoPolicy` 结构体后以标准布尔/整数参数传入 SQL（如第 6.3 节所示），避免在跨方言查询中混用 SQLite `json_extract(col, '$.x')` 与 PG `col->>'x'`。
6. **标准部分索引语法**：`CREATE [UNIQUE] INDEX ... WHERE ...` 为 SQLite 与 PostgreSQL 共同原生支持，可原样跨库复用。

---

## 5. 核心状态机流转矩阵

以下定义全部四个核心实体的合法状态迁移。任何未列入矩阵的跳转（如 `abandoned -> in_progress`、`merged -> open`）均视为非法状态跃迁，控制面仓储层应在事务检查后返回 `ErrInvalidStateTransition`。

### 5.1 `intents.status` 状态机

**合法状态集合**：`draft | plan_pending | plan_approved | in_progress | completed | abandoned`

```mermaid
stateDiagram-v2
    [*] --> draft : "Web / MCP / Spec 创建"
    [*] --> in_progress : "Golden Path 1 隐式 git push"
    draft --> plan_pending : "提交 Plan (Web 或 intent_propose_plan)"
    draft --> in_progress : "策略免 Plan Gate 直接开工"
    draft --> abandoned : "人工取消"
    plan_pending --> plan_approved : "HITL-1 人工批复 Plan"
    plan_pending --> draft : "退回修改 Plan"
    plan_pending --> abandoned : "人工驳回关闭"
    plan_approved --> in_progress : "首个 ChangeStack / AgentRun 启动"
    plan_approved --> plan_pending : "变更计划重新提交审批"
    plan_approved --> abandoned : "人工取消"
    in_progress --> completed : "选中 ChangeStack 合入且验收达标"
    in_progress --> plan_pending : "需求变更重审 Plan"
    in_progress --> abandoned : "人工终止"
    completed --> [*]
    abandoned --> [*]
```

| 当前状态 | 目标状态 | 触发动作 / 接口或工具 | 执行主体 | 前置条件与数据库守卫 | 持久化与联动副作用 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| *(新建)* | `draft` | `POST /api/v1/repositories/{owner}/{repo}/intents` 或 `AGENTS.md` / Spec 解析 | 人类 / MCP | 具备仓库读写权限；若源自公共外部 Issue 则置 `is_tainted = 1` | 分配仓内递增 `sequence_no`、`plan_version = 0`；写 `audit_events` |
| *(新建)* | `in_progress` | `git push` 无关联 Intent 自动生成（Golden Path 1） | 人类 Git / `gitgw` | 仅当 `origin_kind = 'implicit_git_push'` | 同步创建 `change_stacks` 并绑定 `intent_id` |
| `draft` | `plan_pending` | MCP `intent_propose_plan` 或 `POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan` | Agent (`vsc_`) 或 人类 | `plan_markdown` 非空；计算 `plan_digest_sha256` | 递增 `plan_version = plan_version + 1`，记录 `plan_proposed_by_agent_id`、`plan_proposed_at` |
| `draft` | `in_progress` | 绑定首个 `ChangeStack` | 人类 / Agent | **仅限**仓库 `policy_json.require_plan_gate = false` 时合法 | 解锁写域；关联新 `change_stacks` |
| `plan_pending` | `plan_approved` | Web HITL-1 审批 `POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan/decision` (`decision='approve'`) | **仅限人类** | **禁止 `vsc_` Agent Token 调用**；校验请求 `plan_version == intents.plan_version`（乐观锁防并发错审）；`plan_approved_by_user_id IS NOT NULL`；若 `is_tainted = 1` 需人工明确解除污点确认 | 锁定 `plan_digest_sha256`；可选自动签发/激活对应 `intent_id` 的 `capability_tokens` |
| `plan_pending` | `draft` | 人工退回修改 `POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan/decision` (`decision='request_revision'`) | 人类 | 校验请求 `plan_version == intents.plan_version` 并附带修订意见 | 清空 `plan_approved_*`；通知 Agent 重拟（保留当前 `plan_version` 待下次提交递增） |
| `plan_approved` | `in_progress` | 创建关联 `change_stacks` 或启动 `agent_runs` | Agent (`vsc_`) / 人类 | Token 绑定的 `intent_id` 匹配且未过期、未吊销、非 `quarantined` | 首条 `change_stacks` 落库 |
| `plan_approved` / `in_progress` | `plan_pending` | 计划大幅改写需重审 `POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan` | Agent / 人类 | 清空既有 `plan_approved_by_user_id`、`plan_approved_at` 并更新 `plan_digest_sha256` | 递增 `plan_version = plan_version + 1`，暂停新 `capability_tokens` 写操作直至重新批复 |
| `in_progress` | `completed` | 关联的选中 `change_stacks` 流转为 `merged`（或人工手动完结） | 系统合入引擎 / 人类 | 不存在仍处于 `open` 或 `merging` 且 `is_selected = 1` 的未合入主栈 | 写入 `completed_at`；可自动吊销仅绑定该 `intent_id` 的临时 `vsc_` Token |
| `draft` / `plan_pending` / `plan_approved` / `in_progress` | `abandoned` | `POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan/decision` (`decision='abandon'`) | 人类 | 无正在 `merging` 的关联栈 | 立即吊销所有绑定该 `intent_id` 的活跃 `capability_tokens`（设 `revoked_at`） |

### 5.2 `change_stacks.status` 状态机

**合法状态集合**：`open | merging | merged | closed`

```mermaid
stateDiagram-v2
    [*] --> open : "git push / AGit / jj / MCP 创建栈"
    open --> merging : "人工触发合入 (通过 Merge Gate)"
    open --> closed : "人工关闭或 Best-of-N 未中选归档"
    merging --> merged : "jj rebase + jj git export 成功"
    merging --> open : "合入遇冲突或校验失败回滚"
    closed --> open : "重新打开未合入栈"
    merged --> [*]
```

| 当前状态 | 目标状态 | 触发动作 / 接口 | 执行主体 | 前置条件与数据库守卫 | 持久化与 VCS 副作用 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| *(新建)* | `open` | `gitgw` `post-receive -> jj git import` 或 MCP `change_submit` | 人类 / Agent (`vsc_`) | 携带有效认证；若为 `vsc_` 令牌需在 `pre-receive` 校验 `write_path_globs_json` 与 `deny_path_globs_json` | 创建 `change_stacks` + 有序 `changes` + `change_revisions` |
| `open` | `merging` | `POST /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}/merge` | **仅限人类** | 1. 获取 Per-Repo Write Mutex；<br>2. 执行第 6.3 节 **Merge Gate SQL** 全部通过（栈内所有 `changes` 为 `clean`、有合法人类 `approved`、无未解决 `blocking` 批注与 `changes_requested`、最新 `tree_sha` 对应的 `VerificationBundle` 为 `passed`）；<br>3. 若绑定非隐式 `Intent` 且开启 Plan Gate，要求 `plan_approved_at IS NOT NULL` | 置栈状态为 `merging`，防止并发重复触发合入 |
| `merging` | `merged` | `jjengine` 完成无冲突变基并推进 `trunk` | 控制面合入引擎 | `jj rebase` 到最新 `target_branch` 无新增冲突；`jj git export` 成功推送 `refs/heads/<target_branch>` | 更新 `merge_commit_sha`、`merged_by_user_id`、`merged_at`；栈内全部 `changes.review_state` 置 `merged`；更新 `repositories.head_commit_sha`；触发级联检测其它 `open` 栈是否需提示 Rebase |
| `merging` | `open` | 变基冲突或出口前再验失败 | 控制面合入引擎 | 若 `jj rebase` 产生一等冲突，`jj op restore` 回滚 `trunk` 指针或保留冲突标记 | 状态退回 `open`；若更新了工作修订则置对应 `changes.conflict_state = 'conflicted'` 并写 `audit_events` |
| `open` | `closed` | `POST /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}/close`（或 v0.1.5 淘汰未中选候选栈） | 人类 | 当前非 `merging` | 记录 `closed_at`；可选保留分支引用归档 |
| `closed` | `open` | `POST /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}/reopen` | 人类 | 目标 `jj_change_id` 尚未在其它栈中合入；同步刷新 `base_commit_sha` | 清空 `closed_at` |

### 5.3 `changes.review_state` 状态机（含 `conflict_state` 与 `tree_sha` 联动规则）

**合法状态集合**：`pending | changes_requested | approved | merged`（并发正交字段 `conflict_state`: `clean | conflicted`）

```mermaid
stateDiagram-v2
    [*] --> pending : "创建 Change / 新代码修订改变 tree_sha"
    pending --> approved : "合法人类批准 (tree_sha 一致)"
    pending --> changes_requested : "人类或独立 Review Bot 要求修改"
    changes_requested --> approved : "问题解决且合法人类批准"
    changes_requested --> pending : "推送新 tree_sha 修订重置待审"
    approved --> changes_requested : "审阅者或 Review Bot 撤回要求修改"
    approved --> pending : "新修订改变 tree_sha 导致审批失效"
    approved --> merged : "所属 ChangeStack 原子合入成功"
    merged --> [*]
```

| 当前状态 | 目标状态 | 触发动作 | 执行主体 | 前置条件与 `tree_sha` / `conflict_state` 规则 | 副作用 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| *(新建)* | `pending` | 新 `jj_change_id` 首次入库 | 人类 / Agent | — | `current_revision_no = 1` |
| `pending` / `changes_requested` | `approved` | `POST /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/reviews` (`decision='approved'`) | **仅限人类** | 通过第 6.3 节 Author/Approver 隔离校验；**硬性门禁**：`changes.conflict_state = 'clean'`（存在一等冲突的 Change 禁止标为 `approved`）；`approved_tree_sha = current_tree_sha`；无未决 `changes_requested` | 旧裁决置 `is_superseded = 1`；插入新 `review_decisions`；更新 `changes.review_state = 'approved'` |
| `pending` / `approved` | `changes_requested` | 提交 `decision='changes_requested'` | 人类 或 独立 `review_bot` | 禁止自审自己编写的 Change；附带说明或关联 `blocking` 批注 | 旧裁决置 `is_superseded = 1`；插入新 `review_decisions`；若所属 `stack` 曾试图合入则阻断 |
| `approved` / `changes_requested` | `pending` | 推送新 `change_revisions` 且 **`new.tree_sha != old.tree_sha`** | 人类 / Agent | 源码树发生变化 | 将历史 `approved` 与 `changes_requested` 的 `review_decisions` 置 `is_superseded = 1`，重算评审状态为 `pending` |
| `approved` *(保持)* | `approved` *(保持)* | `jj` 级联 Rebase（`change_source = 'server_rebase'`）且 **`new.tree_sha == old.tree_sha`** | `jjengine` | 纯父提交重放未改本 Change 的源码树内容，且 `conflict_state = 'clean'` | **保留原 `review_decisions` 有效性与 `approved` 状态**，彻底根除传统 Forge Rebase 丢审批痛点 |
| `approved` | `merged` | 所属 `ChangeStack` 完成 `merging -> merged` | 合入引擎 | `conflict_state = 'clean'` 且满足全部 Merge Gate 条件 | 写入 `merged_at`；记录 `audit_events` |

### 5.4 `verification_bundles.status` 状态机

**合法状态集合**：`pending | passed | failed | flaky`（执行器类型 `runner_kind`: `rootless_container | dagger | external_webhook`）

```mermaid
stateDiagram-v2
    [*] --> pending : "触发验证任务 (UI / MCP / Push Hook)"
    pending --> passed : "退出码 0 且全量通过"
    pending --> failed : "非 0 退出码或 SAST 阻断"
    pending --> flaky : "重试或历史抖动特征命中"
    failed --> flaky : "同 tree_sha 重试通过并重分类"
    passed --> [*]
    flaky --> [*]
```

| 当前状态 | 目标状态 | 触发动作 | 执行主体 | 前置条件与不可变规则 | 副作用 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| *(新建)* | `pending` | MCP `verification_trigger` / REST `POST /api/v1/repositories/{owner}/{repo}/verifications/trigger` / Push 异步回调注册 | 人类 / Agent / Webhook | 绑定具体 `(change_id, change_revision_id, commit_sha, tree_sha)` 与 `runner_kind` | `changes.latest_verification_status = 'pending'` |
| `pending` | `passed` | `internal/verify` 上报结果或 Webhook 回调 | Runner 适配器 | `exit_code = 0` 且 `tests_failed = 0`；上传完整 stdout 日志至 Blob 存储 | 若该记录为当前 `(change_id, current_tree_sha)` 最新束，更新 `changes.latest_verification_status = 'passed'` |
| `pending` | `failed` | 执行超时、测试失败或静态扫描阻断 | Runner 适配器 | 记录 `exit_code`、`tests_failed` 与日志 Blob SHA-256 | 更新 `changes.latest_verification_status = 'failed'`；通知关联 Agent 检索日志自愈 |
| `pending` | `flaky` | 执行器内部重试后出现非确定性通过/失败 | Runner 适配器 | `flaky_tests_json` 非空 | 更新 `changes.latest_verification_status = 'flaky'`；同步刷新 Repo Memory Flaky 记录 |
| `failed` | `flaky` | 同一 `tree_sha` 自动/人工触发新校验通过或人类复核标记抖动 | 系统 / 人类 | 禁止直接覆写原始失败日志 Blob；仅允许更新 `status` 分类并写 `audit_events` | 若新产生一条 `passed` Bundle，最新状态随最新 Bundle 更新为 `passed` |

> **关键不变量**：一次 `verification_bundles` 达到终态后，其 `environment_digest`、`stdout_blob_sha256`、`artifacts_json`、`tests_*` 不可原地覆盖；任何重跑（Re-run）均插入一条新的 `verification_bundles` 行（附带新 UUIDv7），保留完整的历史对比与 Flaky 统计证据。当发生纯元数据 `jj rebase` 且 `new.tree_sha == old.tree_sha` 时，Merge Gate 允许直接复用该 `tree_sha` 最近一条有效 `passed` 证据，避免 InflectAI 案例式的重复 CI 账单黑洞。

---

## 6. 人机联合身份、Capability 落库与 Author/Approver 防死锁规则

### 6.1 `users × agent_identities × capability_tokens` 三元持久化模型

传统 Forge 仅有“人类账号”与“静态粗粒度 PAT / Bot”，导致个人凭证驱动 Agent 触发自审死锁，或通用 Bot 账号切断责任归属。本平台在数据层强制建立三元正交映射：

1. **`users`（自然人责任主体）**：代表团队中的真实开发者或管理员。无论是 Web 登录操作、人工 `git push`（经 SSH Key 或 `vsp_` 个人 CLI PAT），还是人类在 Web 端批复 Plan 与 Approve Change，主责任人均指向 `users.id`。
2. **`agent_identities`（自治代理实体）**：代表一类逻辑代理（如 `claude-code-local`、`codex-cli`、`security-reviewer`、`ci-healer-v1`）。它不是 `users` 表里的伪造人类用户，而是独立实体，拥有专属 `agent_kind`、`runtime_family` 及预留的 A2A `agent_card_json`。
3. **`capability_tokens`（受限能力连接器）**：
   * 每次 Agent 通过 `Authorization: Bearer vsc_<token>` 访问 `/mcp`、`/api/v1/...` 或执行 Git Smart HTTP Push 时，网关对 Bearer 明文计算 SHA-256 检索 `capability_tokens.token_hash`。
   * 数据库 `CHECK` 约束硬性保证所有 `token_kind = 'agent_capability'`（前缀 `vsc_`）的令牌**必须同时非空绑定**：
     * `operator_id -> users(id)`（谁授权、消耗谁的配额、谁承担最终工程责任）；
     * `agent_identity_id -> agent_identities(id)`（实际执行推理与代码编写的代理）；
     * `repo_id -> repositories(id)`（物理锁定单仓边界，彻底阻断“跨私仓读取”的环境变量泄密）；
     * `intent_id -> intents(id)`（可选绑定单任务边界，任务完结或 `abandoned` 即自动失效）。
   * **“致命三连（Lethal Trifecta）”污点持久化**：`capability_tokens.taint_state` 默认 `'clean'`；一旦该令牌会话读取了外部不可信资源（如 `intents.is_tainted = 1` 的公共同步 Issue、或外部不可信网页/PR 描述），MCP 策略网关在事务中立即将 `taint_state` 升级为 `'tainted'`（并写 `tainted_at`、`taint_reason` 与 `audit_events`）。在人类显式清理或降权前，策略引擎拒绝一切外发写通道（外部 Webhook、跨仓库操作、非白名单出站沙箱），并在令牌到期/超预算（`max_cost_usd` / `max_tokens`）时直接熔断或转 `'quarantined'`。

### 6.2 `changes` 与 `change_revisions` 的双主体归属记录规则

| 操作场景 | `changes.operator_id` / `change_revisions.operator_id` | `changes.agent_identity_id` / `change_revisions.agent_identity_id` | `change_revisions.agent_run_id` | 语义含义 |
| :--- | :--- | :--- | :--- | :--- |
| 人类开发者直接 `git push`（SSH 或 `vsp_`） | `alice` | **`NULL`** | `NULL` | 人类亲自编写并提交，Alice 既是操作人也是实际作者 |
| Alice 调度本地 `claude-code` 通过 `vsc_` Push 或 MCP 提交 | `alice` | **`claude-code-local`** | 关联 `agent_runs.id`（若已上报） | **责任分离**：Alice 是授权操作人，实际编写者是 `claude-code-local` |
| 人类 Bob 手工 Amend 修改了 Agent 原先生成的 Change | 最新 `rev2.operator_id = bob`（`changes.operator_id` 保留或按最新责任人更新，历史修订不可变保留 `rev1` 的 Agent 归属） | `rev2.agent_identity_id = NULL`（`changes.agent_identity_id` 反映当前修订实际编写者；若由人类重写则清为 `NULL`） | `NULL` | 精确追踪每次修订究竟是人类改写还是 Agent 改写，杜绝行级/修订级归属失真 |
| 服务端自动级联 Rebase（`server_rebase`） | 继承原 Change 的 `operator_id`（或触发合入的管理员记录于 `audit_events`） | 继承原修订 `agent_identity_id` | 继承或 `NULL` | 防止因系统自动级联 Rebase 而把作者洗白为系统管理员 |

### 6.3 `review_decisions` 的 Author/Approver 隔离校验 SQL 与三层纵深防线

针对传统平台面临的“**个人凭证驱动 Agent 开 PR $\rightarrow$ 本人无法 Approve 导致流程死锁**”与“**放开自审导致 Agent 越权自己批准自己代码**”的矛盾，本系统设立三层纵深防御：

* **第一道防线（鉴权网关层）**：`POST /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/reviews` 中若 `decision = 'approved'`，Auth 中间件**硬性拒绝** `vsc_` 类型令牌，仅放行经过人类登录态（Web Session / 人类专属审批会话）的请求。
* **第二道防线（数据库表约束层）**：`review_decisions` 物理约束 `CHECK (reviewer_agent_id IS NULL OR decision != 'approved')`，任何携带 Agent 身份的记录在数据库引擎层绝无可能写入 `'approved'`。
* **第三道防线（隔离校验 SQL 与 Merge Gate 门禁查询）**：以下两段参数化 SQL **100% 脱离数据库方言函数**（策略开关由 Go 侧解析 `repositories.policy_json` 后作为布尔/整型参数绑定传入，SQLite 与 PostgreSQL 可无缝运行）。

#### 1) 审批写入前 Author/Approver 隔离校验 SQL（`internal/hitl` 事务预检）

```sql
-- 参数输入：
--   :change_id                    (TEXT UUIDv7)
--   :reviewer_user_id             (TEXT UUIDv7)
--   :reviewer_agent_id            (TEXT UUIDv7 或 NULL；人类审阅为 NULL)
--   :decision                     ('approved' | 'changes_requested' | 'commented')
--   :allow_operator_approve_agent (INTEGER 0/1；仓库默认 1，允许自然人批准自己授权的 Agent 代码)
--   :allow_human_self_approve     (INTEGER 0/1；团队仓库默认 0，禁止人类自审手写代码)
--   :requires_independent_human   (INTEGER 0/1；若 Change 触及高敏路径如 auth/** 或 migrations/** 则 Go 置为 1)
--   :acknowledge_tainted_origin   (INTEGER 0/1；审阅者是否显式确认已知悉 tainted_origin 来源)

SELECT
    c.id AS change_id,
    CASE
        -- 规则 1：严禁任何 Agent 实体执行权威批准
        WHEN :reviewer_agent_id IS NOT NULL AND :decision = 'approved'
            THEN 'DENY_AGENT_APPROVAL_FORBIDDEN'
        -- 规则 2：严禁同一 Agent 自审自己编写的 Change（即便是评论/打回也应由独立 Review Agent 承担）
        WHEN :reviewer_agent_id IS NOT NULL AND c.agent_identity_id = :reviewer_agent_id
            THEN 'DENY_SAME_AGENT_SELF_REVIEW'
        -- 规则 3：人类手写代码 (agent_identity_id IS NULL) 默认禁止自己批准自己
        WHEN :decision = 'approved'
             AND :reviewer_agent_id IS NULL
             AND c.agent_identity_id IS NULL
             AND c.operator_id = :reviewer_user_id
             AND :allow_human_self_approve = 0
            THEN 'DENY_HUMAN_SELF_APPROVAL'
        -- 规则 4：含污点来源的 Change 必须由人类显式勾选 acknowledge_tainted_origin = 1 方可批准
        WHEN :decision = 'approved'
             AND :reviewer_agent_id IS NULL
             AND c.tainted_origin = 1
             AND :acknowledge_tainted_origin = 0
            THEN 'DENY_TAINTED_ORIGIN_ACK_REQUIRED'
        -- 规则 5：操作人批准自己授权 Agent 所写 Change——默认放行；若策略关闭或命中高敏路径则要求第二自然人
        WHEN :decision = 'approved'
             AND :reviewer_agent_id IS NULL
             AND c.agent_identity_id IS NOT NULL
             AND c.operator_id = :reviewer_user_id
             AND (:allow_operator_approve_agent = 0 OR :requires_independent_human = 1)
            THEN 'DENY_REQUIRES_INDEPENDENT_HUMAN_APPROVER'
        ELSE 'ALLOW'
    END AS eligibility_verdict
FROM changes c
WHERE c.id = :change_id;
```

#### 2) 裁决有效性判定矩阵（一目了然行为对照）

| 编码主体 (`changes`) | 审阅主体 (`review_decisions`) | 提交动作 | 默认团队策略结果 | 命中高敏路径策略结果 |
| :--- | :--- | :--- | :--- | :--- |
| 人类 Alice (`agent_identity_id = NULL`) | 人类 Alice (`reviewer_agent_id = NULL`) | `approved` | **拒绝** (`DENY_HUMAN_SELF_APPROVAL`) | **拒绝** |
| 人类 Alice (`agent_identity_id = NULL`) | 人类 Bob (`reviewer_agent_id = NULL`) | `approved` | **允许** | **允许** |
| Alice 授权的 `claude-code` (`operator_id=alice, agent_identity_id=claude`) | **人类 Alice** (`reviewer_agent_id = NULL`) | `approved` | **允许（解除死锁核心）** | **拒绝**（强制需第二自然人 Bob） |
| Alice 授权的 `claude-code` | `claude-code` (`reviewer_agent_id = claude`) | `approved` / `commented` | **拒绝**（Agent 禁批 + 禁同代理自审） | **拒绝** |
| Alice 授权的 `claude-code` | 独立 `security-reviewer` (`reviewer_agent_id = secbot`) | `changes_requested` / `commented` | **允许**（仅限阻断或建议，不可代替人类 `approved`） | **允许** |

#### 3) 权威 Merge Gate 栈级准入校验 SQL（`open -> merging` 前置原子核查）

```sql
-- 校验指定 ChangeStack 内的每一层 Change 是否全部满足合并门禁：
-- 全部返回行均需满足：
--   conflict_state = 'clean'
--   AND has_valid_human_approval = 1
--   AND no_blocking_changes_requested = 1
--   AND no_open_blocking_comments = 1
--   AND has_latest_passed_verification = 1
--   AND intent_gate_satisfied = 1

SELECT
    c.id AS change_id,
    c.position,
    c.jj_change_id,
    c.conflict_state,
    CASE WHEN c.conflict_state = 'clean' THEN 1 ELSE 0 END AS is_conflict_clean,
    EXISTS (
        SELECT 1
        FROM review_decisions rd
        WHERE rd.change_id = c.id
          AND rd.is_superseded = 0
          AND rd.reviewer_agent_id IS NULL
          AND rd.decision = 'approved'
          AND rd.approved_tree_sha = c.current_tree_sha
          AND (c.tainted_origin = 0 OR rd.acknowledge_tainted_origin = 1)
          AND (
              (c.agent_identity_id IS NOT NULL AND :allow_operator_approve_agent = 1 AND :requires_independent_human = 0)
              OR rd.reviewer_user_id != c.operator_id
              OR (:allow_human_self_approve = 1 AND c.agent_identity_id IS NULL)
          )
    ) AS has_valid_human_approval,
    NOT EXISTS (
        SELECT 1
        FROM review_decisions rd
        WHERE rd.change_id = c.id
          AND rd.is_superseded = 0
          AND rd.decision = 'changes_requested'
    ) AS no_blocking_changes_requested,
    NOT EXISTS (
        SELECT 1
        FROM review_comments rc
        WHERE rc.change_id = c.id
          AND rc.severity = 'blocking'
          AND rc.status = 'open'
    ) AS no_open_blocking_comments,
    CASE
        WHEN :require_verification = 0 THEN 1
        ELSE EXISTS (
            SELECT 1
            FROM verification_bundles vb
            WHERE vb.id = (
                SELECT vb2.id
                FROM verification_bundles vb2
                WHERE vb2.change_id = c.id
                  AND vb2.tree_sha = c.current_tree_sha
                ORDER BY vb2.created_at DESC, vb2.id DESC
                LIMIT 1
            )
              AND vb.status = 'passed'
        )
    END AS has_latest_passed_verification,
    CASE
        WHEN cs.intent_id IS NULL THEN 1
        WHEN i.status = 'abandoned' THEN 0
        WHEN :require_plan_gate = 1 AND i.origin_kind != 'implicit_git_push' AND i.plan_approved_at IS NULL THEN 0
        ELSE 1
    END AS intent_gate_satisfied
FROM changes c
JOIN change_stacks cs ON cs.id = c.stack_id
LEFT JOIN intents i ON i.id = cs.intent_id
WHERE c.stack_id = :stack_id
  AND cs.status = 'open'
ORDER BY c.position ASC;
```

---

## 7. 前瞻预留、`$VERSET_DATA_DIR` 存储布局与 `goose` 迁移策略

### 7.1 Best-of-N 多候选栈择优模型（已落地）

* **关系结构**：`intents (1) <---> (N) change_stacks`（`change_stacks.intent_id` 为非唯一外键）。
* **核心字段与操作闭环**：
  * `change_stacks.is_selected`（`INTEGER NOT NULL DEFAULT 1 CHECK (is_selected IN (0, 1))`）与 `change_stacks.rank`（`INTEGER NULL CHECK (rank IS NULL OR rank >= 1)`）现已通过 `sqlite.Store.SelectBestOfNStack`、`hitl.Service.SelectBestOfNStack`、`POST /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}/select`、CLI `verset stack select` 及 Web UI **Change Stacks / Intents** 面板的候选横幅与胜出者选择器完整闭环；选中胜出栈时记录 `audit_events(stack.best_of_n_selected)` 并发射 `stack.best_of_n_selected` 实时事件。
* **零改表聚合查询示例**：利用索引 `idx_change_stacks_intent_rank` 即可单次查询拉取某 `Intent` 下全部候选栈的最新验证聚合指标：
  ```sql
  SELECT cs.id, cs.sequence_no, cs.title, cs.is_selected, cs.rank,
         COUNT(c.id) AS change_count,
         SUM(CASE WHEN c.latest_verification_status = 'passed' THEN 1 ELSE 0 END) AS passed_changes
  FROM change_stacks cs
  LEFT JOIN changes c ON c.stack_id = cs.id
  WHERE cs.intent_id = :intent_id
  GROUP BY cs.id
  ORDER BY cs.is_selected DESC, cs.rank ASC, cs.created_at ASC;
  ```

### 7.2 `$VERSET_DATA_DIR` 文件系统物理布局

全部运行时持久化资产集中存放于单一根目录 `$VERSET_DATA_DIR`（容器默认 `/var/lib/verset`，本地开发默认 `~/.local/share/verset`），便于单目录卷挂载与冷备份：

```text
$VERSET_DATA_DIR/
├── db/
│   ├── verset.db                   # SQLite 主库（Schema v2：28 张规范表 + goose_db_version）
│   ├── verset.db-wal               # WAL 预写日志（由 SQLite 引擎自动管理）
│   └── verset.db-shm               # WAL 共享内存索引
├── keys/
│   └── attestation_ed25519.pem     # Ed25519 PKCS8 签章私钥（0600，供 in-toto DSSE v1 证明使用，可由 VERSET_ATTESTATION_KEY_PATH 覆写）
├── repos/
│   └── <repo_id>/                  # 对应 repositories.storage_rel_path = "repos/<repo_id>"
│       ├── repo.git/               # 标准 Git Bare 仓库（objects/, refs/, HEAD, hooks/）
│       ├── jj/.jj/                 # 非 colocated Jujutsu 引擎目录（通过 jj git init --git-repo 关联 repo.git）
│       └── .repo.lock              # OS advisory flock 文件，与进程内 sync.Mutex 协同保障零竞态
├── blobs/
│   └── sha256/
│       └── <ab>/                   # 摘要前 2 位十六进制分片目录 (00..ff)，防止单目录 inode 过载
│           └── <cd>/               # 摘要第 3–4 位十六进制分片目录 (00..ff)
│               └── <full_64_hex>   # 不可变内容寻址原始字节（轨迹/日志/产物/DSSE 证明/Release 资产）
├── tmp/
│   ├── uploads/                    # Blob 流式写入暂存文件（写完校验 SHA-256 后原子 rename 入 blobs/）
│   └── workspaces/                 # 临时只读检出 / 沙箱挂载工作区（任务结束即销毁）
└── backups/
    └── verset-pre-migrate-<ver>.db # goose 升级前 VACUUM INTO 生成的一致性热备份快照
```

### 7.3 大体积资产内容寻址 Blob 存储与索引方案

为防止数百 KB ~ 数十 MB 的 `AgentRun` 对话轨迹（OTel GenAI JSONL）、测试全量输出日志（`stdout`）、前端验收截图（PNG/WebP）与性能基准报告撑爆 SQLite 主库并拖慢 `VACUUM`/页面缓存，执行严格的**冷热分层与内容寻址去重策略**：

1. **内联 vs 外部 Blob 阈值策略**：
   * `context_snapshots.summary_inline`：Tree-sitter Repo Map 默认压缩至 `1,500 tokens`（合法范围 `256–2,048` tokens，最大内联上限 `16 KiB`）直接内联存库，保证 MCP 工具 `repo_map_get` 单次查询零额外磁盘 I/O；若仓库超大导致完整符号快照超限，溢出至 `snapshot_blob_sha256`。
   * `agent_runs.trajectory_blob_sha256`：OTel GenAI JSONL / Agent Trace 原始对话或 Span 负载超过 `16 KiB` 时一律落入 Blob 池；数据库仅保留核心元数据指标（`input_tokens`、`output_tokens`、`cost_usd`、`agent_trace_json` 摘要）。
   * `verification_bundles`：`stdout_blob_sha256` / `stderr_blob_sha256` 存全量编译测试输出；`attestation_blob_sha256` 存 Phase 2+ `in-toto` DSSE JSON 信封；UI 截图、覆盖率 LCOV/JSON、JUnit XML 与性能基准均按结构化清单写入 `artifacts_json`：
     ```json
     [
       {
         "kind": "screenshot",
         "blob_sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
         "size_bytes": 184320,
         "mime_type": "image/png",
         "uri": "/api/v1/repositories/{owner}/{repo}/blobs/e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
       }
     ]
     ```
2. **原子写入协议（Crash-Safe Put）**：
   * 流式写入 `$VERSET_DATA_DIR/tmp/uploads/<uuidv7>.part` 并同步计算 `sha256`；
   * 执行 `file.Sync()` 刷盘；
   * 若目标路径 `$VERSET_DATA_DIR/blobs/sha256/<aa>/<bb>/<sha256>` 已存在（内容去重命中），删除临时文件直接返回既有摘要；否则创建分片目录并执行 POSIX 原子 `os.Rename` 落位（不可变对象永不覆写）。
3. **活跃 Blob 引用集合与垃圾回收（定时后台 GC + CLI `verset gc blobs`）**：
   * `sqlite.Store.ReferencedBlobDigests` 覆盖全部引用来源（`agent_runs.trajectory_blob_sha256`、`verification_bundles.{stdout,stderr,attestation}_blob_sha256`、`verification_bundles.artifacts_json[*].blob_sha256`、`context_snapshots.snapshot_blob_sha256`，以及 Schema v2 新增的 **`release_assets.blob_sha256`** 与 **`releases.attestation_blob_sha256`**），确保活跃 Release 附件与 DSSE 证明永不被误删。
   * **两种触发方式**：
     - **服务端后台定时 GC**：`verset serve` 按 `VERSET_BLOB_GC_INTERVAL_SEC`（默认 `3600` 秒，`0` 禁用）周期调用 `BlobStore.GCUnreferencedBlobs`，仅回收 `mtime` 早于 `VERSET_BLOB_GC_GRACE_SEC`（默认 `3600` 秒）的未引用文件，并在优雅停机时干净退出。
     - **运维 CLI 手动回收**：`verset gc blobs [--grace-sec 3600] [--dry-run] [--json]`，支持空跑预览并输出 `scanned`、`unreferenced`、`eligible`、`deleted`、`bytes_reclaimed`。

```sql
-- SQLite 版活跃 Blob SHA-256 索引查询（用于与磁盘 blobs/sha256/* 比对差集）
SELECT DISTINCT sha256 FROM (
    SELECT trajectory_blob_sha256 AS sha256
    FROM agent_runs
    WHERE trajectory_blob_sha256 IS NOT NULL

    UNION ALL

    SELECT stdout_blob_sha256 AS sha256
    FROM verification_bundles
    WHERE stdout_blob_sha256 IS NOT NULL

    UNION ALL

    SELECT stderr_blob_sha256 AS sha256
    FROM verification_bundles
    WHERE stderr_blob_sha256 IS NOT NULL

    UNION ALL

    SELECT attestation_blob_sha256 AS sha256
    FROM verification_bundles
    WHERE attestation_blob_sha256 IS NOT NULL

    UNION ALL

    SELECT json_extract(j.value, '$.blob_sha256') AS sha256
    FROM verification_bundles vb, json_each(vb.artifacts_json) j
    WHERE json_extract(j.value, '$.blob_sha256') IS NOT NULL

    UNION ALL

    SELECT snapshot_blob_sha256 AS sha256
    FROM context_snapshots
    WHERE snapshot_blob_sha256 IS NOT NULL

    UNION ALL

    SELECT blob_sha256 AS sha256
    FROM release_assets
    WHERE blob_sha256 IS NOT NULL AND blob_sha256 != ''

    UNION ALL

    SELECT attestation_blob_sha256 AS sha256
    FROM releases
    WHERE attestation_blob_sha256 IS NOT NULL AND attestation_blob_sha256 != ''
);
```
*(PostgreSQL 迁移兼容注：第 5 分支替换为 `SELECT elem->>'blob_sha256' AS sha256 FROM verification_bundles vb, jsonb_array_elements(vb.artifacts_json) elem WHERE elem->>'blob_sha256' IS NOT NULL`。)*

### 7.4 基于 `goose` 的前向迁移策略

数据库演进使用 **MIT 协议** 的 `github.com/pressly/goose/v3` 嵌入控制面静态二进制（零外部迁移 CLI 依赖）：

1. **目录与嵌入方式**：
   * 迁移文件位于 `internal/store/sqlite/migrations/`，按递增序号命名：`00001_init_schema.sql`、`00002_...sql`；
   * 通过 Go `//go:embed migrations/*.sql` 编译进控制面二进制，`goose.SetBaseFS(embedFS)`、`goose.SetDialect("sqlite3")` 执行自动升级。
2. **启动安全门控流程**：
   ```text
   打开 Writer DB (启用 WAL / FK / busy_timeout)
     ├── 查询 goose_db_version 当前版本 vs 二进制内嵌最新版本
     ├── 若存在待执行前向迁移：
     │     1. 先执行 VACUUM INTO '$VERSET_DATA_DIR/backups/verset-pre-migrate-<ts>.db' 生成一致性热备
     │     2. 执行 goose.Up(db, "migrations")（严格按序前向推进）
     │     3. 写入 audit_events ('system.db_migrated', from_ver -> to_ver)
     └── 校验 PRAGMA foreign_key_check 无违例后对外开放 HTTP / SSH / MCP 端口
   ```
3. **前向不可变与 SQLite 重建纪律**：
   * **禁止篡改已发布迁移文件**：任何已合入主干并发布过的 `0000N_*.sql` 不可原地修改，Schema 修订一律新增 `0000(N+1)_*.sql`。
   * **生产前向为主，回滚依赖热备恢复**：虽然本地测试脚本同时提供 `-- +goose Down` 以验证可逆性，但生产环境严禁直接运行破坏性 `Down` 丢弃列数据；若升级失败，依托自动生成的 `VACUUM INTO` 热备快照原子回退数据库文件。
   * **SQLite `ALTER TABLE` 约束变更规范**：当后期需修改既有表的 `CHECK` 枚举（如 Phase 2 新增 `context_snapshots.index_kind` 或策略字段）或变更外键时，严禁直接修改旧迁移，须在新迁移中严格遵守 SQLite 官方 12 步安全重构协议（创建新表 `*_new` $\rightarrow$ 拷贝数据 $\rightarrow$ `DROP TABLE` 旧表 $\rightarrow$ `ALTER TABLE *_new RENAME TO ...` $\rightarrow$ 重建索引与触发器），并在高敏感迁移中配合 `PRAGMA legacy_alter_table = OFF` 验证引用完整性。
