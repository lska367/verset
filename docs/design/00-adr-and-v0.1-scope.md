# Phase 1 (v0.1) 架构决策记录、规范契约与范围基线

> **文档角色**：Phase 1 (v0.1) 详细设计总纲与跨模块单一事实源（Canonical Baseline）  
> **前置依据**：[初期产品与技术架构方案](../initial-proposal.md)（6 项决策已全部拍板）  
> **关联设计文档**：
> - 数据库与存储布局：[01-database-schema.md](./01-database-schema.md)
> - VCS 网关与 `jj` 并发引擎：[02-vcs-and-jj-engine.md](./02-vcs-and-jj-engine.md)
> - MCP、REST API、策略与验证适配器：[03-mcp-and-api-contracts.md](./03-mcp-and-api-contracts.md)
> - 仓库结构、技术栈核验与开发路线：[04-repo-structure-and-dev-plan.md](./04-repo-structure-and-dev-plan.md)

> [!IMPORTANT]
> **正式命名声明**：本项目已正式定名为 **`Verset`**（模块路径默认 `github.com/lska367/verset`，CLI 二进制 `verset`，数据目录环境变量 `VERSET_DATA_DIR`，可在 v0.1 正式发布前按需调整组织名）。

---

## 1. 跨文档统一规范契约 (Shared Canonical Contract)

Phase 1 (v0.1) 的四份详细设计文档与后续全部源码实现必须**一字不差地遵守**以下规范契约，禁止任何模块私自发明同义词表名、枚举值或非标接口路径。

### 1.1 全局标识与格式约定
| 约定项 | 规范标准 | 说明 |
| :--- | :--- | :--- |
| **正式项目标识** | 品牌名 **`Verset`** · Go Module `github.com/lska367/verset` · 二进制 `verset` | 统一规范标识（组织名可在 v0.1 发布前按需调整） |
| **数据根目录变量** | `VERSET_DATA_DIR` | 持久化 SQLite DB、裸 Git/jj 仓与大体积 Blob 资产 |
| **实体主键** | UUIDv7 字符串（`TEXT PRIMARY KEY`） | 按时间单调递增，优化 SQLite/PG B-Tree 局部性 |
| **VCS 逻辑变更键** | `jj_change_id`（`TEXT`） | Jujutsu 原生稳定 Change ID，不随 Rebase/Amend 改变 |
| **时间戳格式** | ISO-8601 UTC 字符串（`TEXT`，RFC 3339，如 `2026-12-12T19:45:00Z`） | 跨数据库、REST、MCP 与前端统一以 UTC `Z` 结尾序列化 |

### 1.2 规范数据库表名（Schema v2：28 张表 = 14 张 Phase 1 核心表 + 14 张单节点扩展表）
- **Migration `00001_init_schema.sql`（14 张核心表）**：`users`, `agent_identities`, `capability_tokens`, `repositories`, `intents`, `change_stacks`, `changes`, `change_revisions`, `review_decisions`, `review_comments`, `agent_runs`, `verification_bundles`, `context_snapshots`, `audit_events`
- **Migration `00002_comprehensive_features.sql`（14 张扩展表，详见 [01-database-schema.md](./01-database-schema.md) 第 3.2 节）**：`user_sessions`, `organizations`, `organization_members`, `teams`, `team_members`, `repository_collaborators`, `repository_teams`, `releases`, `release_assets`, `outbound_webhooks`, `webhook_deliveries`, `notifications`, `idempotency_records`, `repo_memory_entries`

### 1.3 规范枚举值（Schema / API / UI 严格一致）
| 表.字段 | 允许枚举值（区分大小写） |
| :--- | :--- |
| `intents.status` | `draft` \| `plan_pending` \| `plan_approved` \| `in_progress` \| `completed` \| `abandoned` |
| `change_stacks.status` | `open` \| `merging` \| `merged` \| `closed` |
| `changes.conflict_state` | `clean` \| `conflicted` |
| `changes.review_state` | `pending` \| `changes_requested` \| `approved` \| `merged` |
| `verification_bundles.status` | `pending` \| `passed` \| `failed` \| `flaky` |
| `verification_bundles.runner_kind` | `rootless_container` \| `dagger` \| `external_webhook` |

### 1.4 规范端点与鉴权协议
| 协议通道 | 规范路径 / 格式 | 鉴权与边界要求 |
| :--- | :--- | :--- |
| **Git Smart HTTP** | `/{owner}/{repo}.git/...` | 兼容标准 `git clone/fetch/push` 及 AGit-Flow（`refs/for/...`） |
| **REST API & Observability** | `/api/v1/...`、`/metrics`、`/api/v1/openapi.json` | 支持 Cookie 会话（`verset_session` + `X-CSRF-Token`）、人类 PAT（`vsp_`）与受限 `vsc_` 令牌；全链路仓库 RBAC 校验与 SQLite 持久化 `Idempotency-Key` |
| **MCP Server** | `/mcp`（Streamable HTTP）与 `verset mcp stdio` | 强制 `Authorization: Bearer vsc_<token>`（或 `stdio` `--token`/`VERSET_MCP_TOKEN`）；8 Resources · 14 Tools · 3 Prompts；`2026-07-28` 无状态模式要求 `Mcp-Name` 头 |
| **Agent Capability Token** | `Authorization: Bearer vsc_<token>` | 绑定 `operator_id × agent_identity_id × repo_id` 及可选 `intent_id`、写/读拒绝 `path_globs`、成本/并发沙箱配额与 `taint` 状态 |

### 1.5 规范 Go 包结构（15 个顶层路径）
`cmd/verset`, `internal/config`, `internal/domain`, `internal/store/sqlite`, `internal/auth`, `internal/events`, `internal/vcs/gitgw`, `internal/vcs/jjengine`, `internal/vcs/mirror`, `internal/context/repomap`, `internal/mcp`, `internal/api`, `internal/verify`, `internal/hitl`, `web/`

---

## 2. 已拍板架构决策记录 (ADR-001 ~ ADR-006)

### ADR-001：演进起点——轻量内核从零自研 + 上游 Git Mirror 桥接
* **状态**：`[已拍板 / Accepted]`
* **背景**：传统 Forge（Gitea/Forgejo）的底层数据模型围绕“Branch PR + 人类 User/PAT”深度耦合，且 Forgejo 受 GPLv3+ 限制、Gitea 面临 CommitGo Open-Core 治理风险；而纯伴生叠加层（Overlay）受限于宿主 API 与 `Author=Approver` 权限死锁，无法治本。
* **决策**：采用 Apache-2.0 从零构建轻量原生控制面内核，第一天即围绕 `Intent`、`ChangeStack`、`Operator × Agent` 与 `VerificationBundle` 建模；同时在 Phase 1 内置基于隔离命名空间（`refs/mirrors/upstream/*`）的上游 Git Mirror 拉取能力，支持与现有 GitHub/GitLab/Forgejo 仓库低摩擦并存试用。
* **结果与约束**：
  * 必须维持核心域模型的简洁独立，禁止反向退化为只代理 GitHub API 的薄插件；
  * 默认策略保持**单向拉取镜像（Pull-Only）**；现已按 Opt-in 模式补充双向回写能力（`VERSET_MIRROR_PUSH_ENABLED=false` 默认关闭，须同时开启仓库级 `mirror_bidirectional=true` 方可通过 `POST .../mirror/push` 推送主干或同步上游 PR/MR）。

### ADR-002：首发目标用户群——5–50 人 AI-Native 研发团队与自部署开发者
* **状态**：`[已拍板 / Accepted]`
* **背景**：不同用户群体在工程优先级上完全互斥——政企金融优先繁琐审批流与信创兼容，大型开源广场优先反垃圾注册与 DDoS 防护，而高频使用 Claude Code / Codex / Cursor 等工具的中小团队最痛恨多 Agent 并发冲突、Review 过载与 Token/CI 账单失控。
* **决策**：Phase 1–2 优先锚定 **5–50 人、高频调度 CLI/IDE Agent 且具备隐私/代码主权或自部署成本诉求的 AI-Native 团队**。
* **结果与约束**：
  * 优先投入 Plan Gate、Change Stack、Tree-sitter Repo Map、Scoped Token 与轻量单节点部署；
  * 延后复杂审批矩阵、多租户计费、公共广场注册风控与重型项目甘特图。

### ADR-003：控制面与 VCS 引擎——Go 控制面静态二进制 + 受控 `jj` 引擎封装
* **状态**：`[已拍板 / Accepted]`
* **背景**：`jj` 原生以 Rust (`jj-lib`) 实现，而 Dagger SDK、Zoekt 与轻量云原生部署生态在 Go 端更为成熟且更利于 3–4 人小团队在 Phase 1 快速交付。
* **决策**：控制面采用 **Go** 编译为单一静态二进制（内嵌静态前端与 SQLite 驱动），标准发布包/容器镜像内置精简 `git` 与 `jj` 工具链；服务端以 `jj git init --git-repo` 关联裸 Git 仓库，所有 VCS 写操作均置于**仓库级串行写互斥锁（进程内 `sync.Mutex` + OS `flock`）**下，确保 `git-receive-pack`（`post-receive -> jj git import`）与 MCP 端写入（`jj` 变更 + `jj git export`）强一致、零竞态。
* **结果与约束**：
  * 文档与交付口径必须诚实表述为“单一控制面静态二进制（容器/发行包内置 `git` 与 `jj`）”，禁止误称为无外部二进制依赖的纯单文件；
  * 严禁绕过 `internal/vcs/jjengine` 写锁直接修改磁盘 Git refs 或 `.jj` 状态。

### ADR-004：开源协议与严格 Permissive 依赖红线
* **状态**：`[已拍板 / Accepted]`
* **背景**：Forgejo（GPLv3+）、SourceHut / Daytona 归档版（AGPL-3.0）及 GitButler（FSL-1.1-MIT）构成了强传染或防竞品壁垒；而本项目核心生态底座（`jj`、Firecracker、E2B、Dagger、SCIP、Zoekt、OTel、in-toto、Tree-sitter）均为 Apache-2.0 / MIT。
* **决策**：项目整体采用 **Apache-2.0** 纯开源发布；确立不可动摇的**供应链许可证红线**：全栈直接链接或打包的 Go 模块、前端包与语法解析器仅限 **Apache-2.0 / MIT / BSD / ISC / Public Domain**。
* **不可逾越红线**：
  * **严禁**任何 GPL、LGPL、AGPL、MPL 或 FSL（如 `FSL-1.1-MIT`）依赖进入 Go `go.mod` 或前端 `package.json` 打包链路（例如选用 Pure-Go Tree-sitter 方案时，必须规避或编译剥离包含 GPL-3.0 / MPL-2.0 语法的默认解析器包，并在 CI 引入许可证门禁强制扫描）。

### ADR-005：Phase 2 生产沙箱路线——裸金属 KVM Firecracker 优先
* **状态**：`[已拍板 / Accepted]`
* **背景**：2026 年 6 月 Daytona 因“AI 自动化挖掘零日容器逃逸漏洞”宣布核心闭源，证明直接向不可信代码或高自治 Agent 暴露共享宿主机内核的容器存在结构性风险。
* **决策**：确立 Phase 2 生产环境以 **Firecracker（KVM 硬件虚拟化，Apache-2.0）** 为黄金隔离标准（保留 Kubernetes **Kata Containers** 作为企业集群备选）；而在 **Phase 1 (v0.1)**，通过统一 `SandboxProvider` 接口先行落地 **Rootless Container / Dagger CLI 适配器**与 **`external_webhook`**，降低本地开发与早期部署门槛。
* **结果与约束**：
  * 禁止依赖任何商业闭源沙箱内核；
  * 任何本地/远程 `SandboxProvider` 实现均须强制执行“外置凭证代理（密钥不进沙箱容器）+ 默认最小网络出站策略”。

### ADR-006：用户端 VCS 心智——标准 Git 直觉兼容 + 内部/Web `Change Stack` 统一呈现
* **状态**：`[已拍板 / Accepted]`
* **背景**：Gerrit 因强制用户理解 `refs/for/*` 与手写 `Change-Id` footer 而阻碍通用 Agent 与大众开发者采纳。
* **决策**：采用“双栈渐进兼容”——对外完全保留标准 Git URL（`/{owner}/{repo}.git`）、标准 `git clone/push` 及可选 AGit-Flow；在后台存储、Web HITL 工作台与 `/mcp` 协议中统一呈现与操作基于稳定 `jj_change_id` 的 `ChangeStack`，并通过 `jj` 客户端工作流向高阶用户与 Agent 释放更高并发红利。
* **结果与约束**：
  * 任何标准 Git 客户端（未安装 `jj` CLI）向特性分支推送代码时，服务端必须能自动导入并映射为可读的 `ChangeStack`；
  * 当上游强制覆盖推送（Force Push）发生时，服务端依靠 `jj` 操作日志保留演进修订（`change_revisions`），避免审阅记录孤立丢失。

---

## 3. Phase 1 (v0.1) 两条端到端黄金路径 (Golden Paths)

v0.1 所有模块的接口设计与测试验收必须能够完整跑通以下两条核心路径：

### 黄金路径 1：上游 Git Mirror 拉取 + 标准 `git push` 自动转为 `ChangeStack` 并审查合入
> **场景价值**：零迁移成本接入现有仓库，保留开发者的标准 `git` CLI 习惯，自动享受 `ChangeStack` + 证据卡片 + 防失控安全合入。

1. **建仓与上游镜像同步**：
   - 管理员通过 `/api/v1/repositories` 创建 `repositories` 记录并配置上游 Git URL；`internal/vcs/jjengine` 在 `$VERSET_DATA_DIR/repos/<repo_id>/` 初始化 `repo.git`（Bare）并执行 `jj git init --git-repo` 建立关联 `.jj` 引擎。
   - `internal/vcs/mirror` 触发镜像拉取，将上游分支同步至隔离命名空间 `refs/mirrors/upstream/*`，在仓库级写锁内通过 `jj git import` 更新 `trunk` 书签快照；同时异步刷新 `context_snapshots`（Tree-sitter Repo Map）。
2. **开发者标准 `git push`（或 AGit 推送）**：
   - 开发者在本地执行 `git clone http(s)://host/{owner}/{repo}.git`（或 SSH），并在特性分支提交 2 个逻辑相关 Commit 后运行 `git push origin feat/auth`（或 AGit `git push origin HEAD:refs/for/main/auth`）。
   - `internal/vcs/gitgw` 在 `pre-receive` 阶段校验当前操作者凭证（若携带 `vsc_` 令牌则校验其 `repo_id` 与 `path_globs` 写范围）。
3. **自动映射为 `ChangeStack`**：
   - `post-receive` 在仓库级串行写锁内调用 `jjengine` 执行 `jj git import`，识别分支相对 `trunk` 新增的提交序列，生成或更新 1 条 `change_stacks`（`status='open'`）、2 条对应 `changes`（各自绑定唯一不变的 `jj_change_id`、`conflict_state='clean'` 或 `'conflicted'`、`review_state='pending'`）以及初始 `change_revisions` 记录。
4. **外部/本地验证与证据入库**：
   - `internal/verify` 根据仓库配置触发本地 `rootless_container` / `dagger` 适配器或等待外部 CI 回调 `POST /api/v1/...`（`runner_kind='external_webhook'`），写入绑定 `(change_id, tree_sha)` 的 `verification_bundles`（`pending -> passed`）。
5. **Web HITL 审阅与安全合入**：
   - 审阅者在 `web/` 控制台逐个审阅 `ChangeStack` 内的 2 个 `Change`（语法高亮行级 Diff + `VerificationBundle` 证据卡），提交 `review_decisions` 标记 `approved`（并可附加 `review_comments`）。
   - 点击合并：`change_stacks.status` 进入 `merging`，`jjengine` 在写锁下校验目标 `trunk` 无未解冲突且 `VerificationBundle` 满足策略，执行线性变基/快进并 `jj git export` 更新 Git `refs/heads/main`，状态落定为 `changes.review_state='merged'`、`change_stacks.status='merged'`，并向 `audit_events` 追加不可篡改记录。

### 黄金路径 2：Intent + HITL-1 Plan Gate -> `vsc_` 窄权限令牌 -> Agent `/mcp` 协作与轨迹验证闭环
> **场景价值**：跑通 AI-Native 开发核心闭环——先批 Plan 再给最小写权限，阻断“致命三连”越权，记录轨迹与验证证据后由人类安全批准合入。

1. **创建 Intent 与 HITL-1 Plan Gate 审批**：
   - 人类操作者（`users`）通过 `/api/v1/...` 创建一条 `intents` 记录（`status='draft'`），加载仓内 `AGENTS.md`（通过 `verset://repo/{owner}/{repo}/agents-md`）并生成变更规划提案，状态流转为 `plan_pending`。
   - 人类在 Web HITL 工作台（`internal/hitl`）审阅影响模块列表、边界约束与验收策略后点击批准，状态转为 `plan_approved`。
2. **签发人机联合 Scoped Capability Token**：
   - `internal/auth` 为指定 `agent_identities`（如 `claude-code-local`）签发以 `vsc_` 开头的短时能力令牌（写入 `capability_tokens`），强绑定 `operator_id × agent_identity_id × repo_id × intent_id`、允许写入的 `path_globs`（例如仅 `internal/auth/**`，禁止 `.verset/`、`.forge/`、`AGENTS.md`）及预算上限，通过 `Authorization: Bearer vsc_<token>` 交付给本地/后台 Agent。
3. **受控 `/mcp` 上下文获取与污点隔离边界**：
   - Agent 连接 `/mcp`（Streamable HTTP，`internal/mcp`），调用 `repo_map_get`（从 `context_snapshots` 获取压缩在 `<= 2048` tokens 内的 Tree-sitter 签名骨架）与 `intent_get`，并将 `intents.status` 推进至 `in_progress`。
   - **安全防线（污点隔离）**：若该会话在同周期内读取了标记为外部不可信源的输入（如公共上游镜像 Issue/PR 描述），网关将该上下文标记为 `tainted` 并立即写入 `audit_events`；若随后会话尝试读取其他未授权私仓或调用外发写接口，策略引擎**直接拒绝**并返回结构化越权错误，阻断“致命三连”。
4. **提交 `ChangeStack` 与上报 `AgentRun` 轨迹**：
   - Agent 编写修改后，经 `/mcp` 调用 `change_apply_patch` / `change_submit`（或以 `vsc_` 令牌走受限 `git push`）。`internal/auth` 严格核验所有变动路径均命中 `path_globs`；`jjengine` 在仓库写锁下生成/更新 `change_stacks` 与 `changes`（`operator_id` 记为授权人类，`agent_identity_id` 记为该 Agent，`change_revisions` 记录新修订）。
   - Agent 同时通过 `/mcp`（`agent_run_report`）或 REST `/api/v1/...` 上报本次执行的结构化轨迹（兼容 `OpenTelemetry GenAI` `gen_ai.*` 属性与 `Agent Trace` RFC 行级归属），写入 `agent_runs` 表并将大体积对话/工具调用 JSON 落盘至 `$VERSET_DATA_DIR` Blob 存储。
5. **触发验证与防自审隔离合入**：
   - Agent 调用 `verification_trigger`（或由策略自动触发）拉起 `internal/verify` 适配器（`runner_kind='rootless_container'` 或 `'dagger'`，密钥隔离于外部），产出 `verification_bundles`（`status='passed'`，附环境 Digest、测试摘要、退出码与产物引用）。
   - 人类审阅者登录 Web 工作台检查 Plan 对齐度、轨迹概要（Token 消耗/工具调用清单）与 `VerificationBundle` 证据卡。数据库与业务规则校验证明：**批准者 `users.id` 不得是自审中的 `agent_identity_id` 实体本身**，且作为授权人类的 `operator_id` 在满足策略前提下可作为自然人 Reviewer 批准其名下 Agent 产出的 Change，彻底消除 GitHub `Author=Approver` 死锁；批准合并后，更新 `intents.status='completed'`、`change_stacks.status='merged'`，并写入 `audit_events`。

---

## 4. 演进边界与仍属 Phase 2 / 3 的非目标项 (Remaining Explicit Non-Goals)

> [!NOTE]
> **当前单节点全功能交付增量（Waves 1–5）**：在严格遵守 `ADR-001 ~ ADR-006` 与单节点百 MB 内存红线的前提下，当前实现已补齐完整的单节点协作与治理闭环——包括 Schema v2（28 张表）、私有/内部/公开仓库 RBAC 与组织/团队层级、Web Cookie 会话与 CSRF、代码浏览器/Blame/Compare/Archive/CODEOWNERS/推送密钥扫描、不可变 Release 与 Ed25519 `in-toto` DSSE v1 签章、SARIF 2.1.0/Cobertura 解析、SSRF 加固的 `allowlist_proxy` 沙箱出口代理、Best-of-N 候选栈择优与行内 Suggested Changes、SSE/出站 Webhook/站内通知、MCP `stdio` 与 8 Resources / 14 Tools / 3 Prompts、Prometheus `/metrics` 与 OpenAPI 3.1、全量客户端 CLI 及 6 标签 Web 工作台。

以下重型分布式、硬件虚拟化与企业联邦能力仍明确留在 **Phase 2 / Phase 3**，当前单节点版本**不引入**：

1. **不做 AST 结构化语义 Diff 渲染引擎**：
   - 当前提供 Unified / Split 文本 Diff、Structural Outline 大纲导航、行级 Agent Trace 归属与 SARIF 诊断标注；Difftastic 级 AST 语义 Diff 留待后续阶段。
2. **不做裸金属微虚机集群调度**：
   - **不做** 裸金属 **Firecracker MicroVM 调度器**、Huge Pages 内存快照热池、跨节点分布式 Worker 编排或 Kubernetes **Kata Containers** 控制器（Phase 2 基于现有 `SandboxProvider` / `SnapshotCapableProvider` 接口热插拔实现）。
3. **不做分布式编译级图谱、常驻大内存搜索与多节点存储**：
   - **不做** 多语言 **SCIP** 分布式编译索引器、**Zoekt** 内存映射 Trigram 服务、**PostgreSQL HA 集群**、**S3 / MinIO** 对象存储后端、**Git LFS** 服务端与 **`pgvector`** 向量库集群（Schema 与接口已预留平滑演进）。
4. **不做投机式多车道并发合并队列**：
   - **不做** Stack-Aware Batching、失败二分定位（Bisection）、目录作用域并行轨道（Scope-aware Lanes）及自动 Conflict-Resolver Agent（当前保持目标分支写锁下的确定性串行合并、显式 Rebase 与 `jj` 一等冲突标注）。
5. **不做联邦网络、企业 SSO/SCIM 与周边 DevOps 膨胀功能**：
   - **不做** **SSO / OIDC / SAML / SCIM** 身份联邦、**A2A v1.0** 跨实例 Agent 发现委派、ActivityPub / ATProto 跨实例联邦、多租户 SaaS 计费结算（Credits/Stripe）、复杂 Jira 甘特图看板、Wiki、Package Registry（Docker/NPM/Maven）及自托管大模型推理引擎。

---

## 5. 全系统非功能性需求 (System-Wide NFRs)

| 类别 | 量化指标 / 强制约束 | 验证与落地保障机制 |
| :--- | :--- | :--- |
| **资源占用与体量** | 核心控制面服务空闲常驻内存 **< 512 MB**；标准单节点宿主 **1–2 GB RAM / 2 vCPU** 即可稳态运行核心托管、MCP 与审查流程（不含用户自定义重型测试容器负载） | Go 静态控制面二进制 + 嵌入式 SQLite WAL；禁引 JVM/Ruby/Node.js 服务端运行时 |
| **部署与交付形态** | 控制面编译为单一静态二进制，Docker 镜像 / 发行包内置精简 `git` 与 `jj` 工具链，支持单命令启动 | 多阶段 Dockerfile；所有静态前端资源通过 `go:embed` 内嵌，数据全部收口于 `$VERSET_DATA_DIR` |
| **许可证供应链安全** | 核心产物遵循 **Apache-2.0**；全依赖树 **100% Permissive**（Apache-2.0 / MIT / BSD / ISC / Public Domain），**零 GPL / LGPL / AGPL / MPL / FSL** | CI 阶段强制运行许可证审计检查，阻断违规 Go module（含违禁 Tree-sitter 语法包）或 npm 包合入 |
| **并发数据一致性** | 高并发 `git push` 与 MCP `ChangeStack` 修改下 **零 Refs/OpLog 竞态损坏**；SQLite 无 `SQLITE_BUSY` 崩溃 | 每仓库串行写互斥锁（`sync.Mutex` + OS `flock`）+ SQLite `WAL` 模式与 `busy_timeout >= 5000ms` |
| **安全与最小权限** | 所有写入均经 `vsc_` 令牌校验；`pre-receive` 与 MCP 网关双重校验 `path_globs`；默认隔离不可信输入污点；全操作可审计 | 令牌只存单向哈希；`audit_events` 追加写不可删除；外部凭证绝不注入沙箱内部 |
| **可迁移与可演化性** | 数据库表与字段命名兼容未来向 PostgreSQL 平滑迁移（UUIDv7 文本/UUID 对应、RFC3339 时间戳、标准 SQL 约束） | 由 `goose` 管理前向 SQL 迁移脚本，禁止绑定 SQLite 专有不可迁移语法技巧 |
