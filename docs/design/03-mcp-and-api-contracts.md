# Phase 1 (v0.1) MCP 协议、REST API、零信任策略与沙箱验证适配器契约设计

> **文档状态**：Phase 1 (v0.1) 详细设计规格（Detailed Design Contract）  
> **基准输入**：[initial-proposal.md](file:///home/lskam/work/new-Git/docs/initial-proposal.md)（第 5.2–5.5 节）、[03-ai-workflow-gaps.md](file:///home/lskam/work/new-Git/docs/research/03-ai-workflow-gaps.md) 及已拍板架构决策 `ADR-001 ~ ADR-006`  
> **所属 Go 包范围**：`internal/mcp`、`internal/context/repomap`、`internal/auth`、`internal/api`、`internal/hitl`、`internal/verify`  
> **正式命名声明**：本项目已正式定名为 **`Verset`**（Go module 默认 `github.com/verset-dev/verset`，CLI 二进制名 `verset`，数据目录环境变量 `VERSET_DATA_DIR`，Agent Token 前缀 `vsc_`，人类 PAT 前缀 `vsp_`，URI Scheme `verset://`，签名请求头前缀 `X-Verset-*`；组织名可在 v0.1 正式发布前按需调整）。

---

## 0. 跨文档统一规范契约与合规边界

### 0.1 已拍板架构约束映射（ADR-001 ~ ADR-006）

| 架构决策 | 对本文档设计的核心约束 |
| :--- | :--- |
| **ADR-001**（从零自研轻量内核 + 上游 Mirror） | 原生内置 `/mcp`、`/api/v1/...` 与外部 Mirror Webhook；支持将上游 GitHub/GitLab/Forgejo PR 与 Issue 拉入本地作为只读外部上下文（强制打标 `untrusted_external` 污点标签）。 |
| **ADR-002**（5–50 人高频 AI-Native 研发团队） | 默认支持开发者本机 CLI/IDE Agent（Claude Code / Codex CLI / Cursor [Grok Build] / OpenHands）以 `Operator × Agent` 联合身份高效并行协作，内置防死锁审批与 CI 防抖（Debounce）。 |
| **ADR-003**（Go 控制面静态二进制 + 受控 `jj` 封装） | 控制面 HTTP/MCP/Verify 全部编入单一静态 Go 二进制（发布容器内置 `git` 与 `jj` 工具链），默认空闲内存控制目标 **< 512 MB**；大体积轨迹/日志/产物外置 `$VERSET_DATA_DIR/blobs/`。 |
| **ADR-004**（Apache-2.0 严格 Permissive 红线） | 仅允许 **Apache-2.0 / MIT / BSD** 依赖，**严禁 GPL / AGPL / FSL 传染或防竞品依赖**（已核验关键依赖见下表）。 |
| **ADR-005**（Phase 2 Firecracker 优先 + Rootless 降级） | `internal/verify` 通过 `SandboxProvider`（及可选扩展接口 `SnapshotCapableProvider`）统一抽象：`v0.1` 交付 `rootless_container` / `dagger` / `external_webhook`，接口签名原生对齐 Phase 2 Firecracker MicroVM 快照 API。 |
| **ADR-006**（对外 Git 直觉 + 对内 `Change Stack`） | Git Smart HTTP 保留 `/{owner}/{repo}.git/...`；MCP 与 REST API 统一以 `ChangeStack` 与恒定 `jj_change_id` 为一等协作原语，使评论、轨迹与验证结果在 Rebase 后不丢失。 |

### 0.2 外部标准与 Permissive 依赖核验基线（截至 2026 年）

| 组件 / 规范 | 选用版本 / 规范基线 | 开源协议 | 合规与技术备注 |
| :--- | :--- | :--- | :--- |
| **MCP 规范** | `2025-03-26` / `2025-06-18` / `2025-11-25`（有状态 `Mcp-Session-Id`）与 **`2026-07-28`**（无状态核心）双模兼容 | 开放标准 (Linux Foundation / AAIF) | `/mcp` 端点同时兼容 2025 客户端握手模式与 2026-07-28 无状态单次请求模式（参考 [modelcontextprotocol.io](https://modelcontextprotocol.io/specification/2026-07-28)）。 |
| **官方 Go MCP SDK** | `github.com/modelcontextprotocol/go-sdk`（`v1.9.1` 基线） | Apache-2.0 / MIT | Google 与 MCP 官方共同维护；内置 `NewStreamableHTTPHandler`、`StreamableHTTPOptions`（含 `Stateless`）、`AddTool`（基于 `github.com/google/jsonschema-go/jsonschema`）与 RFC 6570 `AddResourceTemplate`。 |
| **HTTP 路由 & Glob** | `github.com/go-chi/chi/v5`（`v5.5.x`）/ `github.com/bmatcuk/doublestar/v4` | MIT | 轻量路由器承载 `/{owner}/{repo}.git/...`、`/api/v1/...` 与 `/mcp`；`doublestar` 提供 `**` 规范 Glob 白/黑名单匹配。 |
| **OpenTelemetry GenAI** | `open-telemetry/semantic-conventions-genai`（Development Tier） | Apache-2.0 | 标准化 `gen_ai.operation.name`（`invoke_agent`/`chat`/`execute_tool`）、`gen_ai.usage.*`（注意 `input_tokens` 含 `cache_read`）与 `mcp.method.name`。 |
| **Agent Trace RFC** | `agent-trace.dev` v0.1.0 RFC（JSON Schema draft 2020-12） | 开放规范 | 标准化文件与行级范围（`start_line`/`end_line`/`content_hash`）关联至 `conversations` 与 `contributor`（`human`/`ai`/`mixed`/`unknown`）。 |
| **RepoMap 语法解析引擎** | Go 标准库 `go/parser` + `go/ast` + 纯 Go `SymbolExtractor` | BSD-3-Clause（标准库）/ Apache-2.0（自研） | **纯 Go 无 CGO、零新增三方传染风险（ADR-003/ADR-004）**。经 M3 Wave 1 实测淘汰 `malivvan/tree-sitter@v0.0.1`（`ts.wasm` 仅编译 C/C++ 且缺 Go/TS/Python/Rust，伴随 nil panic 与 WASM 内存泄漏），并维持拒绝默认含 GPL-3.0/MPL-2.0 语法的 `gotreesitter`；保留 DB `context_snapshots.index_kind='tree_sitter_repomap'` 兼容后续演进。 |
| **Dagger** | `dagger` CLI（`v0.21.12`）/ `dagger.io/dagger` | Apache-2.0 | v0.1 控制面通过受控 CLI 子进程调用 `dagger` 与 BuildKit 内容寻址缓存，避免把重型客户端强绑入 <512 MB 控制面基础镜像；Phase 2 可选扩展 SDK Worker。 |
| **in-toto / UUIDv7** | `github.com/in-toto/in-toto-golang` / Go 1.26+ (`github.com/google/uuid` `v1.6.0`) | Apache-2.0 / BSD-3-Clause | `in-toto` 在 v0.1 仅预留 Bundle 结构挂载点，Phase 2 签发 DSSE/SLSA 证明；本地基线 `go1.26.0` 通过 `google/uuid` 提供 RFC 9562 `uuid.NewV7()`（兼容未来升级 Go 1.27+ 原生 `"uuid"`）。 |

### 0.3 规范实体、枚举与主键约定（Shared Canonical Contract）

- **主键与时间**：所有平台实体主键统一为 **UUIDv7 字符串**（`TEXT PRIMARY KEY`）；`jj_change_id` 为 Jujutsu 原生 Change ID（`TEXT`）；所有时间戳均为 **ISO-8601 UTC RFC3339** 字符串（例如 `2026-12-12T19:44:50Z`）。
- **14 张规范数据表**：
  `users`, `agent_identities`, `capability_tokens`, `repositories`, `intents`, `change_stacks`, `changes`, `change_revisions`, `review_decisions`, `review_comments`, `agent_runs`, `verification_bundles`, `context_snapshots`, `audit_events`
- **规范枚举值（严禁擅自增删或改名）**：
  - `intents.status`: `draft | plan_pending | plan_approved | in_progress | completed | abandoned`
  - `change_stacks.status`: `open | merging | merged | closed`
  - `changes.conflict_state`: `clean | conflicted`
  - `changes.review_state`: `pending | changes_requested | approved | merged`
  - `verification_bundles.status`: `pending | passed | failed | flaky`
  - `verification_bundles.runner_kind`: `rootless_container | dagger | external_webhook`
- **规范端点与鉴权头**：
  - Git Smart HTTP：`/{owner}/{repo}.git/...`
  - REST API：`/api/v1/...`
  - MCP Server：`/mcp`（Streamable HTTP）
  - Agent 鉴权请求头：`Authorization: Bearer vsc_<token>`（Scoped Capability Token，绑定 `operator_id × agent_identity_id × repo_id` 及可选 `intent_id`）
- **Phase 1 (v0.1) Explicit Non-Goals 防渗漏边界**：
  - 本文档**不设计** Best-of-N 多候选并排前端比选接口（仅在 `change_stacks` 响应中透传预留的 `is_selected` / `rank` 字段）、**不设计** Difftastic AST 结构化语义 Diff 端点（v0.1 diff 接口仅返回 Unified Line Diff + 语法文件元信息）、**不设计** SCIP/Zoekt 集群 RPC、**不设计** A2A v1.0 跨实例代理联邦调度（Phase 2）、**不实现** Firecracker 集群调度器（仅在 `internal/verify` 预留 `SnapshotCapableProvider` 接口契约）。

---

## 1. 原生受控 MCP Server v0.1 (`internal/mcp` & `internal/context/repomap`)

### 1.1 传输层与协议版本兼容（2025–2026 Streamable HTTP）

2025–2026 年间，MCP 协议经历了从“有状态双向会话（`2025-03-26` / `2025-06-18` / `2025-11-25`）”向“无状态请求/响应核心（`2026-07-28`）”的重大演进，而一线编码 Agent 客户端（Claude Code、Codex CLI、Cursor [Grok Build]、OpenHands 等）在 2026 年底仍处于两代协议并存过渡期。因此，`Verset` 控制面在单一端点 `/mcp` 上实施 **双模自适应协商（Dual-Mode Streamable HTTP）**：

```mermaid
flowchart TD
    REQ["HTTP 请求到达 /mcp (POST / GET / DELETE)"] --> AUTH["1. 鉴权中间件: 校验 Authorization: Bearer vsc_... 与 Origin"]
    AUTH -->|"无效或过期 Token"| R401["返回 HTTP 401 + audit_events(auth.denied)"]
    AUTH -->|"有效 Claims"| VER["2. 校验 MCP-Protocol-Version 与请求体 _meta"]
    VER -->|"不支持版本"| RERR["返回 JSON-RPC -32022 UnsupportedProtocolVersionError"]
    VER -->|"2025-03-26 / 2025-06-18 / 2025-11-25"| STATEFUL["有状态兼容分支 (Stateful Handler): 校验/签发 Mcp-Session-Id"]
    VER -->|"2026-07-28 无状态核心"| STATELESS["无状态核心分支 (Stateless Handler): 读取 Mcp-Method/Mcp-Name 与 _meta"]
    STATEFUL --> POLICY["3. 零信任策略与污点网关 (读取 SQLite 持久化 Token 污点状态)"]
    STATELESS --> POLICY
    POLICY -->|"阻断致命三连 / 越权路径"| RBLOCK["返回 -32003 / -32004 并写入 audit_events"]
    POLICY -->|"放行"| EXEC["4. 执行 MCP Resource / Tool Handler 并记录 OTel + audit_events"]
```

#### 传输层精确契约

| 维度 | `2025-03-26` / `2025-06-18` / `2025-11-25` 兼容模式 | `2026-07-28` 无状态核心模式 |
| :--- | :--- | :--- |
| **HTTP 端点与方法** | `POST /mcp`（JSON-RPC 请求）、`GET /mcp`（可选服务端推送 SSE 流）、`DELETE /mcp`（显式销毁会话） | `POST /mcp`（自包含单次 JSON-RPC 请求；无持久会话 `GET/DELETE` 依赖） |
| **HTTP 请求头** | `Authorization: Bearer vsc_<token>`<br>`Accept: application/json, text/event-stream`<br>`Content-Type: application/json`<br>`MCP-Protocol-Version: 2025-11-25`（或 `2025-06-18` / `2025-03-26`）<br>`Mcp-Session-Id: <uuidv7>`（`initialize` 后必带） | `Authorization: Bearer vsc_<token>`<br>`Accept: application/json, text/event-stream`<br>`Content-Type: application/json`<br>`MCP-Protocol-Version: 2026-07-28`<br>可选路由镜像头：`Mcp-Method`、`Mcp-Name` |
| **握手与会话** | 必须先执行 `initialize` -> 服务端返回 `Mcp-Session-Id` 头 -> 客户端发 `notifications/initialized` | 无需 `initialize` 握手与 `Mcp-Session-Id`；版本与能力声明随每次请求的 `_meta` 与头信息自描述 |
| **JSON-RPC 批处理** | 自 `2025-06-18` 起**禁止** JSON-RPC Batch 数组请求（返回 `-32600 Invalid Request`） | 禁止 Batch 数组请求 |
| **响应格式** | 短耗时直接返回 `application/json`；长耗时/流式进度（如 `verification_trigger` 实时状态）切换为请求级 `text/event-stream` | 同左；通过 `StreamableHTTPOptions.StreamKeepAlive = 25 * time.Second` 防止反代超时断流 |
| **官方 Go SDK 接入** | `mcp.NewStreamableHTTPHandler(serverFactory, &mcp.StreamableHTTPOptions{Stateless: false, StreamKeepAlive: 25 * time.Second, PropagateRequestCancellation: true})` | `mcp.NewStreamableHTTPHandler(serverFactory, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: false, StreamKeepAlive: 25 * time.Second, PropagateRequestCancellation: true})` |
| **安全防线（强制）** | 启用 `CrossOriginProtection` / 严格校验 `Origin`（防止本地监听时的 DNS Rebinding）；禁止把敏感信息写入 `Mcp-Session-Id`；**安全状态（污点与预算）持久化于 `capability_tokens` 表，不依赖内存会话** | 即使请求无会话、落在不同重启实例上，策略引擎仍直接从 SQLite `capability_tokens` 实时加载 `tainted` 与预算计数 |

> **关键设计决定**：为防止客户通过“放弃 `Mcp-Session-Id` 重新 `initialize`”或“切换为 `2026-07-28` 无状态模式”来清洗污点状态（Taint Laundering），**所有会话污点（`capability_tokens.taint_state`）与剩余调用预算均绑定在数据库持久化的 `capability_tokens.id`（即持有者 Token 本身）及关联 `intents.is_tainted` / `agent_runs.id` 上**，而非绑在易失的 HTTP `Mcp-Session-Id` 上。

### 1.2 鉴权与会话上下文模型 (`internal/auth` <-> `internal/mcp`)

1. **Token 格式与验证流程**：
   - Token 字符串格式：`vsc_<base64url_32bytes_random>`（Agent Capability Token，对应 `capability_tokens.token_kind='agent_capability'`、`token_prefix='vsc_'`；人类 CLI PAT 为 `vsp_`，严禁混用于 `/mcp`）。明文仅在签发时返回一次；控制面仅存储 `token_hint` 用于 UI 脱敏检索，并将 `SHA-256(token)` 写入 `capability_tokens.token_hash`。
   - 每个请求进入 `/mcp` 前由 `internal/auth` 中间件解析 `Authorization: Bearer vsc_<token>`，查验：
     1. Token 为 `agent_capability` 类型、未被吊销（`revoked_at IS NULL`）且未过期（`now < expires_at`）；
     2. 绑定主体存在且活跃：`operator_id`（`users.id`）× `agent_identity_id`（`agent_identities.id`）× `repo_id`（`repositories.id`）× 可选 `intent_id`（`intents.id`）；
     3. 若请求参数显式传入 `owner`/`repo` 或 `repo_id` 与 `claims.repo_id` 不一致，立即拒绝（`-32003 FORBIDDEN_CROSS_REPO`）并记录 `audit_events`。
2. **Go 运行时 Claims 结构（注入 `context.Context`）**：

```go
package auth

type TokenClaims struct {
    TokenID              string   `json:"token_id"`              // UUIDv7 -> capability_tokens.id
    OperatorID           string   `json:"operator_id"`           // UUIDv7 -> users.id
    AgentIdentityID      string   `json:"agent_identity_id"`     // UUIDv7 -> agent_identities.id
    RepoID               string   `json:"repo_id"`               // UUIDv7 -> repositories.id
    RepoSlug             string   `json:"repo_slug"`             // "{owner}/{repo}"
    IntentID             *string  `json:"intent_id,omitempty"`   // 可选 UUIDv7 -> intents.id
    Scopes               []string `json:"scopes"`                // 对应 capability_tokens.scopes_json
    PathGlobs            []string `json:"path_globs"`            // 对应 write_path_globs_json
    DenyPathGlobs        []string `json:"deny_path_globs"`       // 对应 deny_path_globs_json（叠加系统保护黑名单）
    MaxTokenBudget       int64    `json:"max_token_budget"`      // 对应 capability_tokens.max_tokens
    MaxVerificationRuns  int      `json:"max_verification_runs"` // 单 Token 验证次数配额（配合 max_concurrent_sandboxes）
    TaintState           string   `json:"taint_state"`           // "clean" | "tainted" | "quarantined"
    TaintReason          string   `json:"taint_reason,omitempty"`
    ExpiresAt            string   `json:"expires_at"`            // RFC3339 UTC
}
```

> **提示**：运行时策略判断辅助函数 `claims.IsTainted()` 在 `TaintState != "clean"`（即 `"tainted"` 或 `"quarantined"`）时返回 `true`。

3. **Capability Scopes 枚举表**：

| Scope 名称 | 允许操作范围 | 污点 (`taint_state != "clean"`) 时行为 |
| :--- | :--- | :--- |
| `read:repo` | 读取仓内 `AGENTS.md`、Repo Map、词法检索、`ChangeStack`、Diff | **仅限当前 `repo_id`**；若涉及敏感/凭证文件继续受默认黑名单拦截 |
| `read:external_context` | 读取外部镜像 PR/Issue 文本（`external-context` 资源） | **触发污点标记**：读取瞬间将 Token 置为 `taint_state = "tainted"` |
| `write:intent_plan` | 调用 `intent_propose_plan` 提交计划进入 HITL-1 审批 | 允许（必须经人类 HITL-1 审批后才能切换为 `plan_approved`） |
| `write:changes` | 调用 `change_apply_patch` / `change_submit` 修改允许的 `path_globs` | 若 `IsTainted()`：禁止修改受保护配置/CI 路径，且默认挂起或强制标记 `tainted_origin=true`（见 1.6 节） |
| `exec:verify` | 调用 `verification_trigger` 在受控本地沙箱内运行测试 | 若 `IsTainted()`：**严禁 `external_webhook` 外发、严禁自定义网络放行或注入机密环境变量** |
| `write:telemetry` | 调用 `agent_run_report` 上报 OTel GenAI 与 Agent Trace 轨迹 | 允许（写回自身绑定 `repo_id`/`jj_change_id` 元数据） |
| `write:review_feedback` | 供独立审阅 Agent 调用 `POST .../changes/{jj_change_id}/reviews`（仅限 `changes_requested` / `commented`）与 `POST .../comments` 提交非批准型评审反馈 | 严禁写入 `decision="approved"`（DB `CHECK` 物理拦截）；严禁审阅自身作为 `agent_identity_id` 参与编写的 Change；`taint_state != "clean"` 时阻断或禁止访问外部回调 |

4. **会话上下文返回机制**：
   - 在 `2025-*` 握手模式下，`initialize` 响应的 `serverInfo` 与 `_meta["io.verset/session_context"]` 携带精简只读会话摘要；
   - 在两种协议模式下，均同时暴露只读资源 **`verset://session/context`**（返回当前 Token 绑定的 `operator_id`、`agent_identity_id`、`repo_slug`、`intent_id`、`scopes`、`path_globs`、`taint_state`、`remaining_verification_runs` 与 `trunk_branch`），使无状态 `2026-07-28` 客户端在首轮调用即可自省权限边界而不依赖握手状态。

---

### 1.3 MCP Resources 规范（RFC 6570 URI Templates）

所有资源均通过 `mcp.Server.AddResourceTemplate`（基于 `uritemplate/v3`）注册，且任何带 `{owner}/{repo}` 变量的 URI 在执行前**必须校验其解析后的 `repo_id == claims.repo_id`**。

| 资源名称 | RFC 6570 URI Template | MIME Type | 信任分级 (`trust_tier`) | Token 预算与截断策略 |
| :--- | :--- | :--- | :--- | :--- |
| **`session-context`** | `verset://session/context` | `application/json` | `trusted_local` | 固定 < 512 tokens；返回当前 Token 身份三元组、绑定仓、Intent、权限 Globs、预算余额与污点状态。 |
| **`repo-agents-md`** | `verset://repo/{owner}/{repo}/agents-md{?subpath}` | `text/markdown` | `trusted_local`（若来自未审核外部镜像分支则降级为 `untrusted_external`） | 默认上限 `4,096` tokens；支持 `subpath` 读取 Monorepo 子目录就近 `AGENTS.md` 覆盖文件。 |
| **`repo-map`** | `verset://repo/{owner}/{repo}/repomap{?focus_paths,max_tokens,ref}` | `application/json` | `trusted_local` | **默认 `1,500` tokens（对齐 `VERSET_REPOMAP_MAX_TOKENS`），硬上限 `2,048` tokens**；由 Pure-Go `SymbolExtractor` + Personalized PageRank 压缩生成。 |
| **`intent-detail`** | `verset://repo/{owner}/{repo}/intent/{intent_id}` | `application/json` | 取决于创建来源（本地人工创建为 `trusted_local`；外部 Issue 同步且未人工核验为 `untrusted_external`） | 上限 `4,096` tokens；包含目标描述、验收标准、HITL-1 审批计划快照与允许 `path_globs`。 |
| **`stack-detail`** | `verset://repo/{owner}/{repo}/stack/{stack_id}` | `application/json` | `trusted_local` | 上限 `4,096` tokens；包含 `ChangeStack` 有序节点、`jj_change_id`、父子关系、`conflict_state`、`review_state` 与最近 `VerificationBundle` 摘要。 |
| **`change-diff`** | `verset://repo/{owner}/{repo}/change/{jj_change_id}/diff{?revision_id,max_tokens}` | `application/json` | `trusted_local`（外部未审 Fork 为 `untrusted_external`） | 默认 `4,096` tokens；超出时按文件变更行数摘要折叠并返回 `truncated: true` 与分文件拉取提示。 |
| **`external-context`** | `verset://repo/{owner}/{repo}/external/{source_kind}/{external_id}` | `application/json` | **`untrusted_external`（强制触发污点！）** | 上限 `3,072` tokens；用于受控读取上游镜像 PR 描述、评论或外部 Issue 原文。**一旦读取成功，立即将当前 `capability_tokens.taint_state` 置为 `'tainted'` 并写 `audit_events`。** |

> **v0.1 资源标注约定**：所有返回内容在 MCP `ResourceContents._meta` 中附带：
> ```json
> {
>   "io.verset/trust_tier": "trusted_local | untrusted_external",
>   "io.verset/tainted_session": false,
>   "io.verset/estimated_tokens": 1180,
>   "io.verset/truncated": false
> }
> ```

---

### 1.4 Pure-Go Repo Map 与轻量词法检索设计 (`internal/context/repomap`)

为了在 **< 512 MB 空闲内存、单控制面二进制、零 SCIP/Zoekt 常驻集群** 的 v0.1 约束下解决“缺陷 6（暴力 `grep`/`glob` 烧穿 Token）”，`internal/context/repomap` 实现两项互补原语：

1. **Pure-Go 增量 Repo Map（`repo_map_get`）**：
   - **解析引擎与 M3 实证取舍**：在 M3 Wave 1 供应链与编译实测中，证实 `github.com/malivvan/tree-sitter@v0.0.1` 的预编译 `lib/ts.wasm` 仅包含 `C/C++` 语法而完全缺失 `Go/TypeScript/Python/Rust`，且存在 `parser.go` nil panic、`NamedChildCount` 错调及 WASM 线性内存无 `Free()` 泄漏等缺陷；同时继续拒绝默认内置 `GPL-3.0`（`caddy`/`disassembly`/`jq`）与 `MPL-2.0`（`nim`）语法表的 `github.com/odvcencio/gotreesitter` 以严守 ADR-004。因此 v0.1 落地为**可插拔 `SymbolExtractor` 接口**：Go 语言采用标准库 **`go/parser` + `go/ast` + `go/token`**，而 `TS/JS`、`Python`、`Rust` 与通用语言（`SQL/Markdown/YAML/TOML/C/C++/Java`）采用**纯 Go 状态机结构化提取器**（剥离注释、字符串与模板字面量，避免伪代码误提取），实现零 CGO、零新增三方依赖与零许可证传染风险。
   - **签名拓扑与排序算法**：借鉴 Aider Repo Map 架构，提取文件级导出符号（`package`、`class`、`struct`、`interface`、`func`/`method` 签名与跨文件引用标识符），构造文件—符号二分依赖图；当调用方传入 `focus_paths` 或 `symbol_hints` 时，作为个性化向量运行 **Personalized PageRank**，按排名自顶向下贪心填充符号树，直到达到 `max_tokens`。
   - **Token 预算硬控制**：默认 `max_tokens = 1500`（对齐 `VERSET_REPOMAP_MAX_TOKENS=1500`，处于 **1,024–2,048 tokens** 目标区间，v0.1 MCP 硬上限 `2,048`；输入 `< 256` 自动钳位至 `256`，`> 2048` 自动钳位至 `2048`）。估算器按字节与词元混合启发式（`ceil(utf8_bytes / 3.5)` 或代码 token 近似计数）执行确定性截断，绝不溢出上下文窗口。
   - **快照缓存 (`context_snapshots`)**：**保留数据库既有的 `index_kind = 'tree_sitter_repomap'` 规范枚举（无需改表迁移，兼容后续演进接入 SCIP 或自研编译 WASM Tree-sitter）**，以 `(repo_id, tree_sha, index_kind='tree_sitter_repomap')` 为唯一键将全量符号拓扑快照存入 `context_snapshots`（短摘要 `summary_inline` 内联 `<= 16 KB`，完整拓扑落盘 `snapshot_blob_sha256`）；同一 `tree_sha` 下不同 `focus_paths` / `max_tokens` 请求直接在内存对该快照执行毫秒级 Personalized PageRank 切片，零重复解析。
2. **轻量词法检索（`code_search_lexical`）**：
   - **v0.1 实现机制**：不部署外部 Zoekt 集群；直接在受控只读树（`git grep --line-number -I` 针对目标 `tree_sha` 或临时导出工作区）与可选嵌入式 SQLite FTS5 Trigram 索引表之间协同执行，限定单次搜索壁钟超时 `2,000 ms`、单行截断 `240 chars`、最大命中行 `max_results <= 50`，并且严格对正则表达式启用 RE2 线性时间引擎（Go 标准库 `regexp`，天然免疫 ReDoS 回溯爆炸）。
   - **Token 预算控制**：默认 `max_output_tokens = 2048`（硬上限 `4096`），超出预算时按文件命中优先级截断并返回 `truncated: true` 与 `total_matches_estimate`。

---

### 1.5 MCP Tools 完整契约（v0.1 核心工具集）

所有 Tool 均使用 `mcp.AddTool` 注册，提供规范 JSON Schema 入参/出参、`mcp.ToolAnnotations`（`ReadOnlyHint`、`DestructiveHint`、`IdempotentHint`、`OpenWorldHint`），并在输出中同时满足 MCP `2025-06-18+` 的 `structuredContent` 与向后兼容 `content[0].text` JSON 文本回退。

#### 工具总览与权限/安全属性表

| Tool 名称 | 必需 Scope | `ReadOnlyHint` | `DestructiveHint` | `IdempotentHint` | `OpenWorldHint` | HITL / 污点门控 |
| :--- | :--- | :---: | :---: | :---: | :---: | :--- |
| `intent_get` | `read:repo` | `true` | `false` | `true` | `false` | 若读取来自未核验外部源的 Intent 正文，触发 `tainted=true` |
| `intent_propose_plan` | `write:intent_plan` | `false` | `false` | `false` | `false` | 写入计划并进入 `plan_pending`，等待 HITL-1 审批 |
| `repo_map_get` | `read:repo` | `true` | `false` | `true` | `false` | 受 `repo_id` 隔离，Token 上限 `1k–2k` |
| `code_search_lexical` | `read:repo` | `true` | `false` | `true` | `false` | RE2 防 ReDoS，Token 上限 `2k–4k` |
| `change_stack_get` | `read:repo` | `true` | `false` | `true` | `false` | 受 `repo_id` 隔离 |
| `change_apply_patch` | `write:changes` | `false` | `false` | `false` | `false` | 校验 `intent.status`、`path_globs`、单次补丁体积及污点策略；持仓库级写锁 |
| `change_submit` | `write:changes` | `false` | `false` | `true` | `false` | 仅可流转至待审状态，**严禁自审批准** |
| `agent_run_report` | `write:telemetry` | `false` | `false` | `true` | `false` | 校验 `max_token_budget` 并校验行归属合法性 |
| `verification_trigger` | `exec:verify` | `false` | `false` | `false` | `false` | 校验次数配额、Debounce 窗口；污点会话禁 `external_webhook` 与非无网策略 |
| `verification_get` | `read:repo` | `true` | `false` | `true` | `false` | 返回结构化结果与 Blob 日志切片（Token 预算内） |

---

#### Tool 1: `intent_get`
- **用途**：读取当前任务绑定的 `Intent/Spec`、验收标准、HITL-1 审批状态及写入权限范围。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "intent_id": {
      "type": "string",
      "format": "uuid",
      "description": "可选；省略时自动读取当前 Capability Token 绑定的 intent_id"
    },
    "include_plan": { "type": "boolean", "default": true }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["intent_id", "repo_id", "title", "status", "trust_tier", "allowed_path_globs", "updated_at"],
  "properties": {
    "intent_id": { "type": "string" },
    "repo_id": { "type": "string" },
    "title": { "type": "string" },
    "description": { "type": "string" },
    "status": {
      "type": "string",
      "enum": ["draft", "plan_pending", "plan_approved", "in_progress", "completed", "abandoned"]
    },
    "trust_tier": { "type": "string", "enum": ["trusted_local", "untrusted_external"] },
    "acceptance_criteria": { "type": "array", "items": { "type": "string" } },
    "approved_plan": {
      "type": ["object", "null"],
      "properties": {
        "plan_version": { "type": "integer" },
        "summary": { "type": "string" },
        "target_files": { "type": "array", "items": { "type": "string" } },
        "verification_commands": { "type": "array", "items": { "type": "string" } },
        "approved_by_user_id": { "type": ["string", "null"] },
        "approved_at": { "type": ["string", "null"], "format": "date-time" }
      }
    },
    "allowed_path_globs": { "type": "array", "items": { "type": "string" } },
    "updated_at": { "type": "string", "format": "date-time" }
  }
}
```
- **安全校验**：若该 `Intent` 来自外部同步 Issue/PR 且尚未经本地人类确认（`trust_tier == "untrusted_external"` 或 `intents.is_tainted == 1`），返回正文的同时立即将当前 Token 持久化标记为 `taint_state = "tainted"`。

---

#### Tool 2: `intent_propose_plan`
- **用途**：Agent 在只读探索（`repo_map_get` / `code_search_lexical`）后提交结构化变更计划，推进 `Intent` 至 `plan_pending` 等待人类 **HITL-1 Plan Gate** 审批。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["intent_id", "summary", "planned_changes", "target_path_globs", "test_strategy"],
  "additionalProperties": false,
  "properties": {
    "intent_id": { "type": "string", "format": "uuid" },
    "summary": { "type": "string", "minLength": 10, "maxLength": 4000 },
    "planned_changes": {
      "type": "array",
      "minItems": 1,
      "maxItems": 20,
      "items": {
        "type": "object",
        "required": ["order", "title", "rationale", "files"],
        "properties": {
          "order": { "type": "integer", "minimum": 1 },
          "title": { "type": "string", "maxLength": 200 },
          "rationale": { "type": "string", "maxLength": 2000 },
          "files": { "type": "array", "items": { "type": "string" }, "minItems": 1 },
          "depends_on_orders": { "type": "array", "items": { "type": "integer" } }
        }
      }
    },
    "target_path_globs": {
      "type": "array",
      "minItems": 1,
      "maxItems": 32,
      "items": { "type": "string" },
      "description": "请求人类审批解锁的最小文件写域 Glob"
    },
    "test_strategy": {
      "type": "object",
      "required": ["commands"],
      "properties": {
        "commands": { "type": "array", "items": { "type": "string" }, "minItems": 1 },
        "expected_risks": { "type": "array", "items": { "type": "string" } }
      }
    }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["intent_id", "status", "plan_version", "hitl_review_url", "next_action"],
  "properties": {
    "intent_id": { "type": "string" },
    "status": { "type": "string", "enum": ["plan_pending"] },
    "plan_version": { "type": "integer" },
    "hitl_review_url": { "type": "string", "format": "uri" },
    "next_action": { "type": "string", "const": "wait_for_human_plan_approval" }
  }
}
```
- **状态机前置校验**：仅当 `intents.status` 为 `draft` 或被退回后的 `draft`（或经显式 re-plan 许可的 `plan_pending`）时允许写入；若 Token 绑定了特定 `intent_id`，则 `input.intent_id` 必须匹配。

---

#### Tool 3: `repo_map_get`
- **用途**：获取经 Pure-Go `SymbolExtractor`（AST/结构化提取）+ Personalized PageRank 压缩后的仓库符号骨架图谱，严格控制在 `1k–2k` tokens 内。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "ref": {
      "type": "string",
      "default": "trunk",
      "description": "trunk | jj_change_id:<id> | commit:<sha>"
    },
    "focus_paths": {
      "type": "array",
      "maxItems": 20,
      "items": { "type": "string" },
      "description": "用于 PageRank 加权的优先路径前缀"
    },
    "symbol_hints": {
      "type": "array",
      "maxItems": 20,
      "items": { "type": "string" },
      "description": "当前任务相关的符号名称提示"
    },
    "max_tokens": {
      "type": "integer",
      "minimum": 256,
      "maximum": 2048,
      "default": 1500,
      "description": "Repo Map Token 预算上限，默认 1500（1k-2k 目标范围），硬上限 2048"
    }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["snapshot_id", "tree_sha", "estimated_tokens", "max_tokens", "truncated", "omitted_files", "repo_map_text", "entries"],
  "properties": {
    "snapshot_id": { "type": "string", "format": "uuid" },
    "tree_sha": { "type": "string" },
    "cache_hit": { "type": "boolean" },
    "estimated_tokens": { "type": "integer" },
    "max_tokens": { "type": "integer" },
    "truncated": { "type": "boolean" },
    "omitted_files": { "type": "integer" },
    "repo_map_text": { "type": "string", "description": "可直接拼入 Prompt 的紧凑树状符号签名文本" },
    "entries": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["path", "language", "rank_score", "symbols"],
        "properties": {
          "path": { "type": "string" },
          "language": { "type": "string" },
          "rank_score": { "type": "number" },
          "symbols": {
            "type": "array",
            "items": {
              "type": "object",
              "required": ["kind", "name", "signature", "line"],
              "properties": {
                "kind": { "type": "string" },
                "name": { "type": "string" },
                "signature": { "type": "string" },
                "line": { "type": "integer" }
              }
            }
          }
        }
      }
    }
  }
}
```

---

#### Tool 4: `code_search_lexical`
- **用途**：在指定代码快照内执行 RE2 安全词法/正则精确搜索（v0.1 基于受控 `git grep` + FTS5，不依赖外部 Zoekt 集群）。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["query"],
  "additionalProperties": false,
  "properties": {
    "query": { "type": "string", "minLength": 1, "maxLength": 256 },
    "is_regex": { "type": "boolean", "default": false },
    "case_sensitive": { "type": "boolean", "default": true },
    "ref": { "type": "string", "default": "trunk" },
    "path_globs": { "type": "array", "maxItems": 16, "items": { "type": "string" } },
    "max_results": { "type": "integer", "minimum": 1, "maximum": 50, "default": 25 },
    "max_tokens": { "type": "integer", "minimum": 256, "maximum": 4096, "default": 2048 }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["tree_sha", "matches", "estimated_tokens", "truncated", "total_matches_estimate"],
  "properties": {
    "tree_sha": { "type": "string" },
    "estimated_tokens": { "type": "integer" },
    "truncated": { "type": "boolean" },
    "total_matches_estimate": { "type": "integer" },
    "matches": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["path", "line", "snippet", "trust_tier"],
        "properties": {
          "path": { "type": "string" },
          "line": { "type": "integer" },
          "snippet": { "type": "string" },
          "trust_tier": { "type": "string", "enum": ["trusted_local", "untrusted_external"] }
        }
      }
    }
  }
}
```

---

#### Tool 5: `change_stack_get`
- **用途**：检索某 `Intent` 或指定 `stack_id` 下的完整 `ChangeStack` 树状依赖、稳定 `jj_change_id`、冲突与审阅状态。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "stack_id": { "type": "string", "format": "uuid" },
    "intent_id": { "type": "string", "format": "uuid" },
    "include_file_stats": { "type": "boolean", "default": true }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["stacks"],
  "properties": {
    "stacks": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["stack_id", "intent_id", "status", "target_branch", "needs_rebase", "behind_trunk_count", "changes"],
        "properties": {
          "stack_id": { "type": "string" },
          "intent_id": { "type": ["string", "null"] },
          "title": { "type": "string" },
          "status": { "type": "string", "enum": ["open", "merging", "merged", "closed"] },
          "target_branch": { "type": "string" },
          "needs_rebase": { "type": "boolean", "description": "动态计算字段：base_commit_sha != trunk head_commit_sha 时为 true，绝不静默强变基" },
          "behind_trunk_count": { "type": "integer", "minimum": 0, "description": "动态计算字段：落后于目标 trunk 的提交数" },
          "is_selected": { "type": "boolean" },
          "rank": { "type": ["integer", "null"] },
          "changes": {
            "type": "array",
            "items": {
              "type": "object",
              "required": ["change_id", "jj_change_id", "position", "title", "conflict_state", "review_state", "latest_revision_id", "latest_tree_sha"],
              "properties": {
                "change_id": { "type": "string" },
                "jj_change_id": { "type": "string" },
                "parent_jj_change_ids": { "type": "array", "items": { "type": "string" } },
                "position": { "type": "integer" },
                "title": { "type": "string" },
                "conflict_state": { "type": "string", "enum": ["clean", "conflicted"] },
                "review_state": { "type": "string", "enum": ["pending", "changes_requested", "approved", "merged"] },
                "latest_revision_id": { "type": "string" },
                "latest_tree_sha": { "type": "string" },
                "latest_verification_status": {
                  "type": ["string", "null"],
                  "enum": ["pending", "passed", "failed", "flaky", null]
                },
                "touched_paths": { "type": "array", "items": { "type": "string" } }
              }
            }
          }
        }
      }
    }
  }
}
```

---

#### Tool 6: `change_apply_patch`
- **用途**：在仓库级串行写互斥锁下，通过受控 `jj` 引擎创建一个新 `Change` 或向已有 `jj_change_id` 应用统一补丁/文件编辑，并级联 Rebase 上层堆栈与执行 `jj git export`。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["intent_id", "patch_mode"],
  "additionalProperties": false,
  "properties": {
    "intent_id": { "type": "string", "format": "uuid" },
    "stack_id": { "type": "string", "format": "uuid", "description": "若新建 Stack 则省略" },
    "target_jj_change_id": { "type": "string", "description": "更新现有 Change 时传入；新建子节点时省略并改传 parent_jj_change_id" },
    "parent_jj_change_id": { "type": "string", "description": "在堆栈中追加子 Change 时的父 Change ID；省略则基于 trunk" },
    "expected_base_revision_id": { "type": "string", "description": "乐观并发锁：期望的当前 revision_id（可选防覆盖）" },
    "title": { "type": "string", "maxLength": 200 },
    "description": { "type": "string", "maxLength": 4000 },
    "patch_mode": { "type": "string", "enum": ["unified_diff", "file_ops"] },
    "unified_diff": { "type": "string", "maxLength": 1048576 },
    "file_ops": {
      "type": "array",
      "maxItems": 50,
      "items": {
        "type": "object",
        "required": ["op", "path"],
        "properties": {
          "op": { "type": "string", "enum": ["upsert", "delete", "rename"] },
          "path": { "type": "string" },
          "from_path": { "type": "string" },
          "content": { "type": "string" }
        }
      }
    }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["stack_id", "change_id", "jj_change_id", "revision_id", "revision_number", "commit_sha", "tree_sha", "conflict_state", "rebased_descendant_change_ids"],
  "properties": {
    "stack_id": { "type": "string" },
    "change_id": { "type": "string" },
    "jj_change_id": { "type": "string" },
    "revision_id": { "type": "string" },
    "revision_number": { "type": "integer" },
    "commit_sha": { "type": "string" },
    "tree_sha": { "type": "string" },
    "conflict_state": { "type": "string", "enum": ["clean", "conflicted"] },
    "rebased_descendant_change_ids": { "type": "array", "items": { "type": "string" } },
    "tainted_origin": { "type": "boolean" }
  }
}
```
- **`path_globs` 与零信任硬校验算法（在 `internal/mcp` 与 `internal/auth` 强制执行，失败不落盘 `jj`）**：
  1. **Plan Gate 校验**：查询 `intents` 表，若仓库策略要求 HITL-1 Plan Gate（默认开启），则 `intent.status` 必须为 `plan_approved` 或 `in_progress`；若仍为 `draft` / `plan_pending`，立即拒绝（`-32005 PLAN_APPROVAL_REQUIRED`）。
  2. **路径规范化防穿越**：对补丁解析出的所有文件路径 `p`（含 `rename` 的 `from_path` 与 `path`）执行 `path.Clean`，严格拒绝绝对路径、含 `..` 段、NUL 字节或试图创建指向仓库根之外的符号链接（`Symlink Escape`）。
  3. **系统不可变保护黑名单（Default Deny）**：与 `01`/`02` 对齐，默认保护黑名单固定包含 `[".git/**", ".jj/**", ".verset/**", ".forge/**", ".github/workflows/**", ".gitlab-ci.yml", "AGENTS.md"]`。其中常规控制/CI 配置路径默认禁止 Agent 修改；`AGENTS.md` 在非污点（`clean`）状态下仅当仓库策略显式授权且人类批准计划包含时方可放行，一旦处于污点态（`taint_state != "clean"`）则与构建脚本（`Makefile`、`Dockerfile` 等）一同**无条件封禁**。
  4. **白名单与黑名单求交**：每个触达路径 `p` 必须满足：
     `MatchAny(claims.PathGlobs, p) == true && !MatchAny(claims.DenyPathGlobs, p)`（采用支持 `**` 的 Apache-2.0/MIT Glob 匹配，如 `bmatcuk/doublestar/v4` MIT）。若任一文件不命中，整批原子拒绝（`-32006 PATH_SCOPE_DENIED`），写 `audit_events` 并返回具体越权路径列表。
  5. **作者/操作人双主体写入**：新建的 `change_revisions` 强制记录 `operator_id = claims.OperatorID`、`agent_identity_id = claims.AgentIdentityID`，并在 `changes` / `audit_events` 留存污点溯源标识（`taint_state = claims.TaintState`）。

---

#### Tool 7: `change_submit`
- **用途**：Agent 声明目标 `Change` 或整条 `ChangeStack` 已完成局部验证、提交进入人类审查队列（流转至 `review_state = "pending"` / `intent.status = "in_progress"`）。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["stack_id", "jj_change_ids"],
  "additionalProperties": false,
  "properties": {
    "stack_id": { "type": "string", "format": "uuid" },
    "jj_change_ids": { "type": "array", "items": { "type": "string" }, "minItems": 1 },
    "summary_markdown": { "type": "string", "maxLength": 8000 },
    "trigger_verification": { "type": "boolean", "default": true }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["stack_id", "submitted_changes", "review_url"],
  "properties": {
    "stack_id": { "type": "string" },
    "submitted_changes": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["jj_change_id", "review_state", "conflict_state"],
        "properties": {
          "jj_change_id": { "type": "string" },
          "review_state": { "type": "string", "enum": ["pending"] },
          "conflict_state": { "type": "string", "enum": ["clean", "conflicted"] }
        }
      }
    },
    "verification_bundle_id": { "type": ["string", "null"] },
    "review_url": { "type": "string", "format": "uri" }
  }
}
```
- **合规约束**：Agent 绝对不可通过 `change_submit` 将 `review_state` 置为 `approved`；所有绑定变更的审阅状态重置或保持为 `pending`。

---

#### Tool 8: `agent_run_report`
- **用途**：上报一次 `AgentRun` 执行遥测，兼容 **OpenTelemetry GenAI (`gen_ai.*`)** 属性与 **Agent Trace RFC v0.1.0** 行级代码归属，绑定至具体 `jj_change_id` 与 `revision_id`。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["jj_change_id", "revision_id", "status", "gen_ai"],
  "additionalProperties": false,
  "properties": {
    "run_id": { "type": "string", "format": "uuid", "description": "幂等键；省略由服务端生成 UUIDv7" },
    "intent_id": { "type": "string", "format": "uuid" },
    "jj_change_id": { "type": "string" },
    "revision_id": { "type": "string", "format": "uuid" },
    "status": { "type": "string", "enum": ["planning", "running", "waiting_hitl", "completed", "failed", "aborted"] },
    "started_at": { "type": "string", "format": "date-time", "description": "可选；若调用方省略，服务端自动以当前 UTC RFC3339 时间填充入库以满足 agent_runs.started_at NOT NULL 约束" },
    "finished_at": { "type": "string", "format": "date-time" },
    "otel_trace_id": { "type": "string", "pattern": "^[a-f0-9]{32}$" },
    "otel_root_span_id": { "type": "string", "pattern": "^[a-f0-9]{16}$" },
    "gen_ai": {
      "type": "object",
      "required": ["operation_name", "provider_name", "request_model", "usage"],
      "properties": {
        "operation_name": { "type": "string", "enum": ["create_agent", "invoke_agent", "chat", "execute_tool"] },
        "provider_name": { "type": "string" },
        "request_model": { "type": "string" },
        "response_model": { "type": "string" },
        "conversation_id": { "type": "string" },
        "agent_version": { "type": "string" },
        "finish_reasons": { "type": "array", "items": { "type": "string" } },
        "usage": {
          "type": "object",
          "required": ["input_tokens", "output_tokens"],
          "properties": {
            "input_tokens": { "type": "integer", "minimum": 0 },
            "output_tokens": { "type": "integer", "minimum": 0 },
            "cache_read_input_tokens": { "type": "integer", "minimum": 0 }
          }
        },
        "cost_usd_micros": { "type": "integer", "minimum": 0 }
      }
    },
    "agent_trace": {
      "type": "object",
      "description": "兼容 agent-trace.dev v0.1.0 规范的行级归属结构",
      "required": ["version", "files"],
      "properties": {
        "version": { "type": "string", "const": "0.1.0" },
        "tool": {
          "type": "object",
          "properties": { "name": { "type": "string" }, "version": { "type": "string" } }
        },
        "files": {
          "type": "array",
          "items": {
            "type": "object",
            "required": ["path", "conversations"],
            "properties": {
              "path": { "type": "string" },
              "conversations": {
                "type": "array",
                "items": {
                  "type": "object",
                  "required": ["contributor", "ranges"],
                  "properties": {
                    "url": { "type": "string" },
                    "contributor": {
                      "type": "object",
                      "required": ["type"],
                      "properties": {
                        "type": { "type": "string", "enum": ["human", "ai", "mixed", "unknown"] },
                        "model_id": { "type": "string" }
                      }
                    },
                    "ranges": {
                      "type": "array",
                      "items": {
                        "type": "object",
                        "required": ["start_line", "end_line"],
                        "properties": {
                          "start_line": { "type": "integer", "minimum": 1 },
                          "end_line": { "type": "integer", "minimum": 1 },
                          "content_hash": { "type": "string" }
                        }
                      }
                    }
                  }
                }
              }
            }
          }
        }
      }
    },
    "transcript_summary": { "type": "string", "maxLength": 16384 },
    "otel_spans_json": { "type": "string", "maxLength": 2097152, "description": "可选完整 OTLP JSON Span，自动落盘至 Blob 存储" }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["agent_run_id", "jj_change_id", "revision_id", "token_budget_remaining", "trajectory_blob_sha256"],
  "properties": {
    "agent_run_id": { "type": "string" },
    "jj_change_id": { "type": "string" },
    "revision_id": { "type": "string" },
    "token_budget_remaining": { "type": "integer" },
    "trajectory_blob_sha256": { "type": ["string", "null"] }
  }
}
```

---

#### Tool 9: `verification_trigger`
- **用途**：针对指定 `Change` 的最新或指定 `revision_id`/`tree_sha` 触发可复现沙箱验证，并执行防抖（Debounce）与次数限流。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["stack_id", "jj_change_id"],
  "additionalProperties": false,
  "properties": {
    "stack_id": { "type": "string", "format": "uuid" },
    "jj_change_id": { "type": "string" },
    "revision_id": { "type": "string", "format": "uuid" },
    "runner_kind": {
      "type": "string",
      "enum": ["rootless_container", "dagger", "external_webhook"],
      "default": "rootless_container"
    },
    "target_suite": { "type": "string", "default": "default", "maxLength": 128 },
    "affected_paths_only": { "type": "boolean", "default": true },
    "force_bypass_debounce": { "type": "boolean", "default": false }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：
```json
{
  "type": "object",
  "required": ["bundle_id", "status", "runner_kind", "tree_sha", "coalesced_by_debounce", "remaining_runs"],
  "properties": {
    "bundle_id": { "type": "string" },
    "status": { "type": "string", "enum": ["pending", "passed", "failed", "flaky"] },
    "runner_kind": { "type": "string", "enum": ["rootless_container", "dagger", "external_webhook"] },
    "tree_sha": { "type": "string" },
    "coalesced_by_debounce": { "type": "boolean" },
    "remaining_runs": { "type": "integer" }
  }
}
```
- **污点与配额护栏**：
  - 若 `claims.IsTainted()` 且 `runner_kind == "external_webhook"`，**立即拒绝（`-32004 POLICY_TAINT_BLOCKED`）**，防止通过外部 Webhook 携带代码上下文外泄（阻断“致命三连”的外发出口）。
  - 若同一 `(stack_id, jj_change_id, tree_sha, target_suite)` 已有处于 `pending`/`passed` 的验证，或处于 `debounce_window_sec` 窗口内，合并请求并返回 `coalesced_by_debounce: true`（不重复扣减预算）。

---

#### Tool 10: `verification_get`
- **用途**：读取指定 `bundle_id` 或某 `jj_change_id` 最近一次 `VerificationBundle` 结构化证据与截断安全日志片段。
- **入参 JSON Schema**：
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "bundle_id": { "type": "string", "format": "uuid" },
    "jj_change_id": { "type": "string" },
    "include_tail_log_lines": { "type": "integer", "minimum": 0, "maximum": 200, "default": 80 },
    "max_tokens": { "type": "integer", "minimum": 256, "maximum": 4096, "default": 2048 }
  }
}
```
- **出参 JSON Schema (`structuredContent`)**：返回标准 `VerificationBundle` 对象（见第 3.4 节）以及经 `max_tokens` 裁剪的 `tail_log_excerpt` 文本。

---

### 1.6 v0.1 零信任策略与污点隔离基线（阻断“致命三连”）

针对 Invariant Labs 披露的 GitHub MCP “致命三连（Lethal Trifecta：私仓读权限 + 不可信外部输入 + 外部写入/外发通道）”漏洞模型，v0.1 策略网关在 `internal/auth` 与 `internal/mcp` 实施**结构性默认拒绝（Default-Deny）**，不依赖 LLM 自律或提示词防注入：

#### 1.6.1 三重隔离结构

1. **边界 1 —— 消除“跨仓私库环境授权”（断绝第 1 连）**：
   - 每个 `vsc_` Scoped Capability Token **严格单仓绑定（`repo_id` 唯一）**。Agent 即使服务于有权访问 50 个私仓的同一 `operator_id`，该会话凭据在任何 MCP Resource 或 Tool 上也**绝无可能读取其他仓库**。跨仓请求直接触发 `-32003 FORBIDDEN_CROSS_REPO` 并写 `audit_events`。
2. **边界 2 —— 不可信输入自动污点传播（识别第 2 连）**：
   - 控制面为所有来源对象维护 `trust_tier`（`trusted_local` | `untrusted_external`）。以下数据源在 v0.1 强制标记为 `untrusted_external`：
     - 通过 `mirror` 从公共/外部 Forge 拉取的 Pull Request 正文、Review 评论、External Issue 描述（`verset://repo/{owner}/{repo}/external/...`）；
     - 来自未认证或外部 Fork 的 Commit Message 与分支名；
     - 未经本地人类 `user_id` 审核确认的外部 Webhook 创建的 `draft` Intent。
   - **不可逆单向污点状态机（Sticky Taint）**：在同一个 `capability_token_id` 生命周期内，只要任意一次 MCP Resource 读取或 Tool 返回触达了 `untrusted_external` 数据（含 `intents.is_tainted == 1`），网关**在同一数据库事务中持久化更新**：
     - `capability_tokens.taint_state = 'tainted'`（高危隔离时置 `'quarantined'`）、`taint_reason = "read_untrusted:<source_ref>"`、`tainted_at = <RFC3339>`；
     - 写入 `audit_events`（`event_type = "policy.session_tainted"`）并将后续关联 `agent_runs` / `change_revisions` 在审计元数据中标记污点来源。
   - 该标志在 SQLite 持久化，因此即使运行 `2026-07-28` 无状态 HTTP 模式或服务端重启，污点依然生效。
3. **边界 3 —— 污点态外发与高敏写入阻断（切断第 3 连）**：

| 动作类别 | 非污点会话 (`taint_state = "clean"`) | 污点/隔离会话 (`taint_state = "tainted" \| "quarantined"`) | 错误码与审计记录 |
| :--- | :--- | :--- | :--- |
| 跨仓读取 / 跨仓查询 | **拒绝**（Token 单仓绑定） | **拒绝** | `-32003 FORBIDDEN_CROSS_REPO` -> `audit_events` |
| 外部外发调用（`external_webhook` 触发、外部镜像推回、外部 URL 回调） | 按策略允许 | **强制阻断** | `-32004 POLICY_TAINT_BLOCKED` -> `audit_events` |
| 沙箱出站网络 (`allowlist_proxy`) | 按 `repo` 白名单允许 | **强制降级为 `network_mode = "none"`（完全断网）** | 降级执行并记录 `audit_events(policy.taint_downgraded)` |
| 写入保护文件（`.git/**`、`.jj/**`、`.verset/**`、`.forge/**`、`.github/workflows/**`、`.gitlab-ci.yml`、`AGENTS.md` 及构建脚本如 `Makefile`/`Dockerfile` 等） | 受默认黑名单与 `deny_path_globs` 限制（`AGENTS.md` 仅人类策略显式放行时可改） | **无条件强制阻断**（即便在 `path_globs` 内亦拒绝） | `-32004 POLICY_TAINT_BLOCKED` -> `audit_events` |
| 常规源码目录写入（`change_apply_patch`） | 按 `path_globs` 放行 | **策略门控**：默认仅允许写入新建草稿 Change 且标记 `tainted_origin = true`（或按仓策略 `require_hitl_untaint_before_write=true` 挂起等待人工执行 `POST .../tokens/{id}/untaint`） | 写入时标脏或阻断 -> `audit_events` |

4. **人工解除污点（Human Untaint Gate）**：只有具备仓库写/审权限的**自然人用户**（Cookie/Session 鉴权，严禁 `vsc_` Token 自解污点）在 Web HITL 审查外部输入内容并确认无注入恶意指令后，方可调用 `POST /api/v1/repositories/{owner}/{repo}/tokens/{token_id}/untaint` 记录原因并解除污点，或直接吊销旧 Token 签发干净的新 Token。

---

## 2. REST API v1 & Webhook 契约 (`/api/v1/...`, `internal/api` & `internal/hitl`)

### 2.1 通用协议约定

- **Base Path**：`/api/v1`
- **双通道鉴权策略**：
  - **人类 Web/CLI 会话**：HttpOnly + SameSite=Lax Session Cookie（含 `X-CSRF-Token` 校验）或个人 PAT（`vsp_`，用于 `users.id` 认证）。标注 `[Human-Only]` 的关键审批/策略接口**严格拒绝 `Authorization: Bearer vsc_<token>`**（返回 `403 FORBIDDEN_HUMAN_ONLY`）。
  - **Agent / CI 自动化**：`Authorization: Bearer vsc_<token>`。
- **标准分页**：基于游标 `cursor`（UUIDv7 或时间序游标）与 `limit`（默认 `20`，最大 `100`），响应包含 `items` 与 `next_cursor`（无更多为 `null`）。
- **幂等性**：所有关键创建/触发类 `POST` 接口支持 `Idempotency-Key` 请求头（24 小时去重窗口）。
- **标准错误响应（RFC 9457 `application/problem+json` 兼容）**：

```json
{
  "type": "https://verset.dev/problems/author-approver-conflict",
  "title": "Agent identity cannot approve its own or any change in v0.1",
  "status": 403,
  "code": "FORBIDDEN_AGENT_CANNOT_APPROVE",
  "detail": "Scoped capability token vsc_... belongs to agent_identity claude-code-local, which is prohibited from issuing approval decisions.",
  "request_id": "01945c1a-8e34-7a12-9c10-4b23f8a91201",
  "audit_event_id": "01945c1a-8e34-7b02-8114-9a8d12c30044",
  "timestamp": "2026-12-12T19:45:00Z"
}
```

---

### 2.2 核心端点总览矩阵

| 模块 | Method & Path | 鉴权要求 | 核心功能与关联表 |
| :--- | :--- | :--- | :--- |
| **System Health** | `GET /api/v1/healthz` | Public | 探活 SQLite WAL、`jj`/`git` 二进制可用性与版本状态（供容器 `HEALTHCHECK` 调用） |
| **Repo & Mirror** | `POST /api/v1/repositories` | Human | 创建仓库（初始化 Bare Git + `.jj` 与默认策略） -> `repositories` |
| | `GET /api/v1/repositories` | Human / `vsc_` (仅限绑定仓) | 列出可访问仓库 -> `repositories` |
| | `GET /api/v1/repositories/{owner}/{repo}` | Human / `vsc_` | 仓库详情、Mirror 状态与策略配置 -> `repositories` |
| | `PATCH /api/v1/repositories/{owner}/{repo}` | Human (Maintainer) | 更新保护策略（如 `allow_operator_approve_agent_change`、`debounce_window_sec`） |
| | `PUT /api/v1/repositories/{owner}/{repo}/mirror` | Human (Maintainer) | 配置上游 GitHub/GitLab/Forgejo Mirror 地址、凭证引用与同步分支 |
| | `POST /api/v1/repositories/{owner}/{repo}/mirror/sync` | Human / Cron | 手动触发从上游拉取至 `refs/mirrors/upstream/*` |
| | `POST /api/v1/webhooks/upstream/{provider}` | HMAC Webhook 验签 | 接收上游 Push/PR/Issue 事件，拉取镜像并将外部文本标为 `untrusted_external` |
| **Identity & Token** | `POST /api/v1/agents` / `GET /api/v1/agents` | Human | 注册/列举 `agent_identities`（如 `claude-code-local`、`codex-cli`） |
| | `POST /api/v1/repositories/{owner}/{repo}/tokens` | Human-Only | 签发 `vsc_<token>`（绑定 `operator × agent × repo` + `intent` + `path_globs` + 预算） -> `capability_tokens` |
| | `GET /api/v1/repositories/{owner}/{repo}/tokens` | Human-Only | 查询仓库下 Token 列表与污点/消费状态（不返回原文/Hash） |
| | `DELETE /api/v1/repositories/{owner}/{repo}/tokens/{token_id}` | Human-Only | 立即吊销 Token -> `capability_tokens` + `audit_events` |
| | `POST /api/v1/repositories/{owner}/{repo}/tokens/{token_id}/untaint` | Human-Only | 人工审校后显式解除会话污点 -> `capability_tokens` + `audit_events` |
| **Intent & HITL-1** | `POST /api/v1/repositories/{owner}/{repo}/intents` | Human / `vsc_` | 创建 Intent/Spec -> `intents` |
| | `GET /api/v1/repositories/{owner}/{repo}/intents` | Human / `vsc_` | 按状态筛选 Intent 列表（`draft | plan_pending | ...`） |
| | `GET /api/v1/repositories/{owner}/{repo}/intents/{intent_id}` | Human / `vsc_` | 获取 Intent 详情、Plan 快照与关联 `ChangeStack` 摘要 |
| | `POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan` | Human / `vsc_` | 提交或修订 Plan 进入 `plan_pending` |
| | `POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan/decision` | **Human-Only (HITL-1)** | 批准/退回/终止 Plan（`plan_approved` / `draft` / `abandoned`）并可选自动派生/解锁写域 Token |
| **Stack, Diff & Review** | `GET /api/v1/repositories/{owner}/{repo}/stacks` | Human / `vsc_` | 列举 `ChangeStack`（含 `is_selected`、`rank` 预留字段） |
| | `GET /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}` | Human / `vsc_` | 树状/有向栈详情：ordered `changes[]`、`jj_change_id`、冲突/审阅/验证态 |
| | `GET /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/diff` | Human / `vsc_` | 语法高亮行级 Diff + 版本历史 `change_revisions` + Agent Trace 行级归属叠加 |
| | `GET / POST /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/comments` | Human / `vsc_` | 基于 `jj_change_id` + `revision_id` + `file_path` + `line_range` 的锚定评论（Rebase 免疫） |
| | `POST /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/reviews` | **Human-Only (`approved`)** / `vsc_` (`write:review_feedback` 仅限 `changes_requested` \| `commented`) | 提交 Review 决策（`approved` / `changes_requested` / `commented`），执行 Author/Approver 隔离校验 -> `review_decisions` |
| | `POST /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}/merge` | **Human-Only** | 执行栈合入或前缀合入（校验 clean + approved + verification passed，写锁内 `jj` 变基导出） |
| **Trajectory & Verify** | `POST /api/v1/repositories/{owner}/{repo}/agent-runs` | Human / `vsc_` | 上报 OTel GenAI + Agent Trace 兼容轨迹 -> `agent_runs` + Blob |
| | `POST /api/v1/otel/v1/traces` | `vsc_` | 接收标准 OTLP/HTTP JSON `gen_ai.*` Span 子集（适配原生 OTel 客户端） |
| | `GET /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/agent-runs` | Human / `vsc_` | 查询挂接在该 Change 上的所有 `AgentRun` 轨迹与 Token/成本统计 |
| | `POST /api/v1/repositories/{owner}/{repo}/verifications/trigger` | Human / `vsc_` | 触发 `rootless_container` / `dagger` / `external_webhook` 验证（受 Debounce 保护） |
| | `POST /api/v1/repositories/{owner}/{repo}/verifications/bundles` | `vsc_` / 签名 Runner | 上报标准 `VerificationBundle` 证据及产物 Blob 引用 -> `verification_bundles` |
| | `GET /api/v1/repositories/{owner}/{repo}/verifications/{bundle_id}` | Human / `vsc_` | 读取完整 `VerificationBundle` 与日志 Blob 下载 URL |
| | `GET /api/v1/repositories/{owner}/{repo}/blobs/{sha256}` | Human / `vsc_` | 只读下载关联日志/产物 Blob（校验归属 `repo_id` 防越权读取） |
| **Audit** | `GET /api/v1/repositories/{owner}/{repo}/audit-events` | Human (Maintainer) | 检索不可变安全与决策审计流 -> `audit_events` |

---

### 2.3 重点接口详细契约

#### 2.3.0 上游 Mirror 配置 (`PUT /api/v1/repositories/{owner}/{repo}/mirror`) & 健康检查 (`GET /api/v1/healthz`)
- **`PUT .../mirror` 请求体**：
```json
{
  "enabled": true,
  "provider": "github",
  "upstream_url": "https://github.com/acme/core.git",
  "upstream_trunk_branch": "main",
  "sync_interval": "15m",
  "webhook_secret_ref": "env:VERSET_MIRROR_GITHUB_SECRET",
  "auth_credential_ref": "env:VERSET_MIRROR_GITHUB_PAT"
}
```
- **`GET /api/v1/healthz` 响应体 (`200 OK`)**：
```json
{
  "status": "ok",
  "sqlite_wal": "ok",
  "jj_version": "0.48.0",
  "git_version": "2.47.1",
  "timestamp": "2026-12-12T19:45:00Z"
}
```

#### 2.3.1 Scoped Capability Token 签发 (`POST /api/v1/repositories/{owner}/{repo}/tokens`) — `[Human-Only]`
- **请求体**：
```json
{
  "agent_identity_id": "01945c00-1111-7000-8000-000000000002",
  "intent_id": "01945c10-2222-7000-8000-000000000010",
  "label": "claude-code-auth-fix",
  "scopes": ["read:repo", "write:intent_plan", "write:changes", "exec:verify", "write:telemetry"],
  "path_globs": ["internal/auth/**", "internal/mcp/**_test.go"],
  "deny_path_globs": [".git/**", ".jj/**", ".verset/**", ".forge/**", ".github/workflows/**", ".gitlab-ci.yml", "AGENTS.md"],
  "ttl_seconds": 14400,
  "max_token_budget": 2000000,
  "max_verification_runs": 15
}
```
- **响应体 (`201 Created`)**：
```json
{
  "token_id": "01945c12-3333-7000-8000-000000000020",
  "plaintext_token": "vsc_9kL2xP8mQ7vR4nT1wZ6yB3cF5hJ8kN0pS2uV4xZ7aB9d",
  "token_hint": "vsc_9kL2...aB9d",
  "operator_id": "01945b00-0000-7000-8000-000000000001",
  "agent_identity_id": "01945c00-1111-7000-8000-000000000002",
  "repo_id": "01945b80-0000-7000-8000-000000000009",
  "intent_id": "01945c10-2222-7000-8000-000000000010",
  "taint_state": "clean",
  "expires_at": "2026-12-12T23:45:00Z",
  "created_at": "2026-12-12T19:45:00Z"
}
```

#### 2.3.2 HITL-1 Plan Gate 审批 (`POST /api/v1/repositories/{owner}/{repo}/intents/{intent_id}/plan/decision`) — `[Human-Only]`
- **业务规则**：
  - 仅允许已认证自然人调用；拒绝任何 `vsc_` Agent Token。
  - 状态机合法前提：`intents.status == "plan_pending"`。
  - `decision == "approve"`：将 `intents.status` 置为 `plan_approved`，锁定 `approved_plan_snapshot`，记录 `audit_events(hitl.plan_approved)`；若请求携带 `grant_token_unlock: true`，同步将绑定在该 `intent_id` 上的只读探索 Token 激活为写域 Token（写入批准后的 `approved_path_globs`）。
  - `decision == "request_revision"`：回退至 `draft`，附带人工批注 `comment` 供 Agent 经 `intent_get` 读取重规划。
  - `decision == "abandon"`：流转至 `abandoned`。
- **请求体**：
```json
{
  "decision": "approve",
  "plan_version": 1,
  "comment": "Approved. Keep path scope within internal/auth and add table-driven taint tests.",
  "approved_path_globs": ["internal/auth/**", "internal/mcp/*_test.go"],
  "grant_token_unlock": true,
  "token_id_to_unlock": "01945c12-3333-7000-8000-000000000020"
}
```

#### 2.3.3 Change Stack 树状详情、Diff 与行级评论 (`GET .../stacks/{stack_id}`、`GET .../changes/{jj_change_id}/diff` & `POST .../comments`)
- `GET /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}` 除返回规范状态（`open | merging | merged | closed`）、动态计算字段 `needs_rebase`（`boolean`）与 `behind_trunk_count`（`integer`）以及每个 `Change` 的 `jj_change_id`、`conflict_state`、`review_state` 外，显式包含为 v0.1.5 Best-of-N 预留的数据字段 `is_selected` 与 `rank`（v0.1 前端忽略比选 UI，仅按单栈视图渲染）。
- `GET /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/diff` 响应结构（聚焦 v0.1 语法高亮行级 Diff + Agent Trace 行归属高亮）：
```json
{
  "jj_change_id": "kzxqwmnpqrstuvwx",
  "revision_id": "01945c20-4444-7000-8000-000000000030",
  "revision_number": 3,
  "base_commit_sha": "a1b2c3d4...",
  "commit_sha": "e5f6a7b8...",
  "tree_sha": "9c8d7e6f...",
  "revisions": [
    { "revision_id": "01945c19-...", "revision_number": 1, "created_at": "2026-12-12T19:30:00Z" },
    { "revision_id": "01945c20-...", "revision_number": 3, "created_at": "2026-12-12T19:42:00Z" }
  ],
  "files": [
    {
      "path": "internal/auth/token.go",
      "change_type": "modified",
      "language": "go",
      "additions": 42,
      "deletions": 6,
      "unified_diff": "@@ -18,6 +18,42 @@ ...",
      "line_attributions": [
        {
          "start_line": 22,
          "end_line": 58,
          "contributor_type": "ai",
          "model_id": "anthropic/claude-sonnet-4-5",
          "agent_run_id": "01945c21-5555-7000-8000-000000000040",
          "content_hash": "sha256:4f8c..."
        }
      ]
    }
  ]
}
```

- **`POST /api/v1/repositories/{owner}/{repo}/changes/{jj_change_id}/comments` 请求体（锚定至 `jj_change_id` + `revision_id` + `anchor_hunk_hash`，Rebase 后自动跟随）**：
```json
{
  "change_revision_id": "01945c20-4444-7000-8000-000000000030",
  "file_path": "internal/auth/token.go",
  "line_start": 34,
  "line_end": 38,
  "side": "head",
  "severity": "blocking",
  "anchor_hunk_hash": "sha256:4f8c1e...",
  "body_markdown": "Please enforce constant-time comparison via crypto/subtle for token_hash."
}
```

#### 2.3.4 Review 决策、Author/Approver 隔离校验与 Merge 触发 (`POST .../reviews` & `POST .../stacks/{stack_id}/merge`)
为彻底解决传统 Forge 中“个人凭证开 PR 导致本人无法 Approve（GitHub Discussion #213014）”与“Bot 账号丢失问责”的死锁悖论，`internal/hitl` 在执行 `review_decisions` 落库前严格按以下判定树执行：

```mermaid
flowchart TD
    IN["POST .../changes/{jj_change_id}/reviews"] --> CHECK1{"调用方是否为 Agent vsc_ Token?"}
    CHECK1 -->|"是且 decision == approved"| DENY1["403 FORBIDDEN_AGENT_CANNOT_APPROVE + audit_events"]
    CHECK1 -->|"是且 decision == commented/changes_requested"| CHECK_RB{"具备 write:review_feedback 且 非自审自己创建的 Change?"}
    CHECK_RB -->|"是"| ALLOW_COMMENT["允许写入非批准型审阅记录 (reviewer_agent_id != NULL)"]
    CHECK_RB -->|"否"| DENY_RB["403 FORBIDDEN_AGENT_SELF_REVIEW + audit_events"]
    CHECK1 -->|"否 (自然人 UserSession)"| CHECK2{"decision == approved?"}
    CHECK2 -->|"否 (commented / changes_requested)"| ALLOW_HUMAN["允许写入并更新 review_state"]
    CHECK2 -->|"是"| CHECK_AGENT{"目标 Revision 是否由 Agent 编写 (agent_identity_id != NULL)?"}
    CHECK_AGENT -->|"否 (纯人类手写)"| CHECK_SELF{"reviewer_user_id == author_user_id?"}
    CHECK_SELF -->|"是且仓开启防自审"| DENY2["403 FORBIDDEN_SELF_APPROVAL + audit_events"]
    CHECK_SELF -->|"否"| ALLOW_APPROVE["允许批准 -> review_state = approved"]
    CHECK_AGENT -->|"是 (人机联合变更)"| CHECK_OP{"reviewer_user_id == operator_id?"}
    CHECK_OP -->|"否 (独立人类审阅者)"| ALLOW_APPROVE
    CHECK_OP -->|"是 (Operator 审批其授权的 Agent 产出)"| CHECK_POLICY{"仓允许 Operator 审批 且 非污点/已显式确认 且 Verification=passed?"}
    CHECK_POLICY -->|"满足门控"| ALLOW_DUAL["允许双主体批准: 记录 operator_id 与 agent_identity_id 区分，写入 review_decisions + audit_events"]
    CHECK_POLICY -->|"未通过验证或仓库要求独立第二人"| DENY3["403 FORBIDDEN_APPROVAL_GATE_UNMET (需先通过验证或第二人审阅)"]
```

- **请求体**：
```json
{
  "decision": "approved",
  "change_revision_id": "01945c20-4444-7000-8000-000000000030",
  "body": "Verified taint guard and unit tests pass via Dagger bundle.",
  "acknowledge_tainted_origin": false
}
```
> 注：若审阅者为独立人类或非自审 `review_bot`（携带 `write:review_feedback` Scope），`decision` 仅限 `"changes_requested"` 或 `"commented"`（对 `review_bot` 提交 `"approved"` 直接拒绝）；字段 `body` 严格映射数据库 `review_decisions.body`。
- **核心不变量**：
  - `review_decisions` 必须绑定到具体的 `(jj_change_id, revision_id)` 与当前 `tree_sha`；若在批准后同一 `jj_change_id` 因非纯父节点 Rebase 而发生自身 `tree_sha` 内容变更，批准状态自动失效并回到 `pending`（纯父节点透明 Rebase 未改自身 `tree_sha` 且新基底通过合并前联合验证时，保留历史讨论上下文并由策略决定是否继承或复验）。
- **`POST /api/v1/repositories/{owner}/{repo}/stacks/{stack_id}/merge` 请求/响应契约 — `[Human-Only]`**：
  - **请求体**：
```json
{
  "strategy": "rebase_fast_forward",
  "upto_jj_change_id": "kzxqwmnpqrstuvwx",
  "expected_head_revision_ids": ["01945c20-4444-7000-8000-000000000030"]
}
```
  - **前置原子校验与写锁执行**：验证待合入栈前缀内全部 `Change` 均满足 `conflict_state == "clean"`、`review_state == "approved"` 与所需 `VerificationBundle.status == "passed"`（绑定当前 `tree_sha`）；随后将 `change_stacks.status` 置为 `merging`，在 `jjengine` 仓库级串行写互斥锁内执行基于最新 `trunk` 的线性变基与 `jj git export`，更新 `changes.review_state = "merged"`、`change_stacks.status = "merged"`（若全栈合入）及 `intents.status = "completed"`，并写入 `audit_events`。

#### 2.3.5 `AgentRun` 轨迹上报 (`POST /api/v1/repositories/{owner}/{repo}/agent-runs`)
请求载荷结构复用 Tool 8 (`agent_run_report`) 的 OTel GenAI + Agent Trace RFC v0.1.0 联合 Schema，并补充 `source: "mcp" | "cli_hook" | "otlp_bridge"`。
- **OTel GenAI 属性映射约束**：
  - `gen_ai.usage.input_tokens` 遵循 OTel GenAI 规范定义，作为**总输入 Token（已包含 `cache_read.input_tokens`）**入库至 `agent_runs.input_tokens`，计费统计严禁重复相加。
  - 若上传 `otel_spans_json` 或原始对话 Transcript 超过 `16 KB`，控制面自动计算 SHA-256 存入 `$VERSET_DATA_DIR/blobs/sha256/<ab>/<cd>/<hash>`，仅将 `trajectory_blob_sha256`、`trajectory_size_bytes` 与内联 `agent_trace_json` 摘要写入 SQLite `agent_runs` 表，防止数据库膨胀影响 `< 512 MB` 控制面内存目标。

#### 2.3.6 上下游 Webhook 契约
1. **入站（Upstream Mirror Webhook：`POST /api/v1/webhooks/upstream/{provider}`）**：
   - 支持 `provider`: `github`（校验 `X-Hub-Signature-256`）、`gitlab`（校验 `X-Gitlab-Token`）、`forgejo`（校验 `X-Forgejo-Signature` / `X-Gitea-Signature`）。
   - **安全规则**：入站 `push` 事件仅触发向 `refs/mirrors/upstream/*` 拉取同步；入站 `issues` / `pull_request` / `issue_comment` 事件若被映射为辅助 Intent 或外部上下文对象，**无例外强制置 `trust_tier = "untrusted_external"`**。
2. **出站（Platform Webhook：`external_webhook` 验证请求 & 状态事件）**：
   - 控制面向订阅端发送 JSON，附带标准头：
     - `X-Verset-Event`: `verification.requested` | `intent.plan_pending` | `stack.merged`
     - `X-Verset-Delivery`: `<uuidv7>`
     - `X-Verset-Signature-256`: `sha256=<HMAC_SHA256(secret, raw_body)>`
     - `X-Verset-Timestamp`: `<RFC3339>`（接收端应校验重放窗口 <= 300s）。

---

## 3. 验证平面抽象与 v0.1 适配器 (`internal/verify`)

### 3.1 Go `SandboxProvider` 统一接口与 Phase 2 前向兼容性

`internal/verify` 面向未来多运行时演进定义核心契约：**v0.1 实现本地轻量适配器，Phase 2 无需改写控制面编排与 `VerificationBundle` 存储逻辑即可热插拔挂载 Firecracker / Kata MicroVM**。

```go
package verify

import (
	"context"
	"time"
)

// RunnerKind 严格对齐数据库 verification_bundles.runner_kind 规范枚举 (v0.1)
// Phase 2 扩展时追加 "firecracker" | "kata"
type RunnerKind string

const (
	RunnerRootlessContainer RunnerKind = "rootless_container"
	RunnerDagger            RunnerKind = "dagger"
	RunnerExternalWebhook   RunnerKind = "external_webhook"
)

type NetworkMode string

const (
	NetworkNone           NetworkMode = "none"            // 默认严格断网
	NetworkAllowlistProxy NetworkMode = "allowlist_proxy" // 仅经受控出口代理访问白名单包源
)

type SandboxSpec struct {
	RunID             string            `json:"run_id"`       // UUIDv7 -> verification_bundles.id
	RepoID            string            `json:"repo_id"`
	StackID           string            `json:"stack_id"`
	JJChangeID        string            `json:"jj_change_id"`
	RevisionID        string            `json:"revision_id"`
	TreeSHA           string            `json:"tree_sha"`
	WorkspaceDir      string            `json:"workspace_dir"` // 只含目标 TreeSHA 的干净导出口，绝不挂载 .jj/ 或服务器密钥
	ImageOrModuleRef  string            `json:"image_or_module_ref"`
	Command           []string          `json:"command"`
	EnvVars           map[string]string `json:"env_vars"`      // 禁止直接注入长效私钥；Phase 2 由 CredentialProxy 托管
	NetworkMode       NetworkMode       `json:"network_mode"`
	EgressAllowlist   []string          `json:"egress_allowlist,omitempty"`
	CPUCores          float64           `json:"cpu_cores"`
	MemoryMB          int               `json:"memory_mb"`
	Timeout           time.Duration     `json:"timeout"`
	TaintedOrigin     bool              `json:"tainted_origin"` // 若为 true，强制降级为 NetworkNone 且禁传敏感 ENV
}

type ProviderCapabilities struct {
	SupportsSnapshots    bool `json:"supports_snapshots"`
	SupportsHardwareIsol bool `json:"supports_hardware_isolation"`
	SupportsDaggerCache  bool `json:"supports_dagger_cache"`
	IsAsyncWebhook       bool `json:"is_async_webhook"`
}

type SandboxLease struct {
	LeaseID     string     `json:"lease_id"`
	Kind        RunnerKind `json:"kind"`
	Environment string     `json:"environment_digest"`
	CreatedAt   time.Time  `json:"created_at"`
}

type ExecResult struct {
	ExitCode          int           `json:"exit_code"`
	Duration          time.Duration `json:"duration"`
	EnvironmentDigest string        `json:"environment_digest"`
	DaggerCacheHit    *float64      `json:"dagger_cache_hit,omitempty"`
	StdoutBlobSHA256  string        `json:"stdout_blob_sha256"`
	StderrBlobSHA256  string        `json:"stderr_blob_sha256"`
	TimedOut          bool          `json:"timed_out"`
}

type ArtifactBlob struct {
	Kind      string `json:"kind"` // stdout_log | junit_xml | coverage_lcov | screenshot | benchmark_json
	SHA256    string `json:"blob_sha256"`
	SizeBytes int64  `json:"size_bytes"`
	MimeType  string `json:"mime_type"`
}

// SandboxProvider 是 v0.1 与 Phase 2 共享的沙箱运行时核心接口
type SandboxProvider interface {
	Kind() RunnerKind
	Capabilities() ProviderCapabilities
	Prepare(ctx context.Context, spec SandboxSpec) (*SandboxLease, error)
	Execute(ctx context.Context, lease *SandboxLease, spec SandboxSpec) (*ExecResult, error)
	CollectArtifacts(ctx context.Context, lease *SandboxLease) ([]ArtifactBlob, error)
	Destroy(ctx context.Context, lease *SandboxLease) error
}

// SnapshotRef 预留给 Phase 2 Firecracker / E2B 内存快照恢复机制
type SnapshotRef struct {
	SnapshotID   string `json:"snapshot_id"`
	StatePath    string `json:"snapshot_path"` // 对应 Firecracker PUT /snapshot/create snapshot_path
	MemFilePath  string `json:"mem_file_path"` // 对应 Firecracker mem_file_path (支持 Huge Pages / UFFD)
	RootfsDigest string `json:"rootfs_digest"`
}

// SnapshotCapableProvider 为 Phase 2 Firecracker 适配器实现的可选扩展接口（v0.1 无需实现，仅契约预留）
// 控制面通过 type assertion: if sp, ok := provider.(SnapshotCapableProvider); ok { ... } 识别
type SnapshotCapableProvider interface {
	SandboxProvider
	Pause(ctx context.Context, lease *SandboxLease) error                     // 映射 PATCH /vm {"state":"Paused"}
	CreateSnapshot(ctx context.Context, lease *SandboxLease, diff bool) (*SnapshotRef, error) // PUT /snapshot/create
	LoadSnapshot(ctx context.Context, snap SnapshotRef, spec SandboxSpec) (*SandboxLease, error) // PUT /snapshot/load
	Resume(ctx context.Context, lease *SandboxLease) error                    // PATCH /vm {"state":"Resumed"}
}
```

### 3.2 v0.1 三种适配器执行契约

| 适配器 (`runner_kind`) | 底层运行机制 | 安全隔离与凭证边界 | 缓存与防抖机制 |
| :--- | :--- | :--- | :--- |
| **`rootless_container`** | 封装 Rootless Podman 或 Rootless Docker CLI 运行仓库定义镜像 | • `--network=none`（默认彻底断网）<br>• `--read-only` 根文件系统 + 限额 `--tmpfs /tmp:rw,noexec,nosuid,size=512m`<br>• `--cap-drop=ALL`、`--security-opt=no-new-privileges`<br>• `--pids-limit=256`、`--memory`、`--cpus`<br>• 挂载**只含目标 `tree_sha` 导出文件**的临时目录（绝不挂载 `.jj/`、`repo.git/` 或 `$VERSET_DATA_DIR`） | 若未配置 Dagger，通过只读挂载语言级只读缓存卷（如按锁文件 Hash 隔离的依赖缓存只读层）加速本地重复运行 |
| **`dagger`** | 封装受控 `dagger` CLI 子进程（`v0.21.12`，预留可选 `dagger.io/dagger` Worker）执行仓库 `.dagger` 或根目录 `dagger.json` 流水线 | • 继承宿主 Rootless BuildKit Daemon 隔离<br>• 若 `TaintedOrigin == true`，强制传参限制敏感 Secret 注入，阻断外发步骤<br>• 解析 Dagger OpenTelemetry/日志流提取 BuildKit 缓存命中率 | 利用 BuildKit **Content-Addressable DAG 缓存**，代码未触及模块在毫秒/秒级跳过重建（解决 8 分钟内环等待痛点），同时保持控制面基础镜像极简 |
| **`external_webhook`** | Control Plane 触发 `verification.requested` Webhook 推送至外部现有 CI（GitHub Actions / Woodpecker / Jenkins） | • 请求附带短期单次回调签名凭证（仅允许回传该 `bundle_id` 结果，有效期默认 30 分钟）<br>• **若当前关联会话 `taint_state != "clean"`，策略网关禁止触发 `external_webhook`** | 内置 **Debounce Window（默认 20 秒）**：当 Agent 高频连续 `change_apply_patch` 时，仅合并最新修订后触发外部 CI，防止账单雪崩 |

#### Flaky 检测基线算法（v0.1 轻量实现）
- 控制面基于历史 `verification_bundles`（同仓 + 同 `target_suite` + 同 `test_name`）统计最近 20 次运行记录：
  - 若某次失败测试在同一 `tree_sha` 自动重试（最多 1 次）后通过，状态标为 `flaky` 并置 `flaky.is_flaky = true`；
  - 或在仓库近 20 次主干通过运行中，该失败用例在无源码变更情况下出现过非零失败率，则在返回卡片中标注 `flaky_confidence` 与 `historical_pass_rate`，防止 Agent 陷入死循环盲目重写业务代码。

### 3.3 Phase 2 Firecracker / Kata 与 `in-toto` 平滑演进路径

1. **Firecracker 接入零重构**：在 Phase 2 引入 `internal/verify/firecracker` 实现 `SnapshotCapableProvider`：
   - 预热黄金基线环境后调用 `Pause`（`PATCH /vm` `Paused`）+ `CreateSnapshot`（`PUT /snapshot/create`）；
   - 每个 `Change` 验证仅需 `LoadSnapshot`（`PUT /snapshot/load` 映射 `mem_backend` 与只读基线驱动器）+ `Resume`（`PATCH /vm` `Resumed`）实现 ~50–150 ms 级硬件虚拟化启动，并在主机侧挂接外部 **Credential Isolation Proxy**。
   - **数据库字段复用**：`verification_bundles.runner_kind` 在 Phase 2 迁移脚本放宽 `CHECK` 约束追加 `firecracker` 与 `kata`，上游接口结构 `SandboxSpec` 与 `VerificationBundle` 字段完全无需破坏性变更。
2. **`in-toto` 密码学证明挂接**：v0.1 `VerificationBundle` 已预留 `attestation_format`（默认 `"none"`）与 `attestation_blob_sha256`（`null`）；Phase 2 控制面使用 `github.com/in-toto/in-toto-golang`（Apache-2.0）对 `VerificationBundle` 核心摘要（`tree_sha + environment_digest + test_summary + status`）签发 **SLSA / in-toto DSSE Envelope** 并落盘 Blob，Merge Gate 将校验签名合法性。

---

### 3.4 `VerificationBundle` 标准 JSON Payload 与 Schema

#### 3.4.1 JSON Schema (Draft 2020-12)
```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "VerificationBundle",
  "type": "object",
  "required": [
    "id", "repo_id", "stack_id", "jj_change_id", "revision_id", "tree_sha",
    "runner_kind", "status", "environment_digest", "command", "network_policy",
    "exit_code", "duration_ms", "started_at", "finished_at",
    "test_summary", "coverage_delta", "flaky", "artifacts", "attestation_format"
  ],
  "properties": {
    "id": { "type": "string", "format": "uuid" },
    "repo_id": { "type": "string", "format": "uuid" },
    "stack_id": { "type": "string", "format": "uuid" },
    "jj_change_id": { "type": "string" },
    "revision_id": { "type": "string", "format": "uuid" },
    "tree_sha": { "type": "string" },
    "intent_id": { "type": ["string", "null"], "format": "uuid" },
    "agent_run_id": { "type": ["string", "null"], "format": "uuid" },
    "runner_kind": { "type": "string", "enum": ["rootless_container", "dagger", "external_webhook"] },
    "status": { "type": "string", "enum": ["pending", "passed", "failed", "flaky"] },
    "environment_digest": { "type": "string", "description": "OCI Image sha256 / Dagger Module Digest / Runner Env Hash" },
    "dagger_cache_hit_ratio": { "type": ["number", "null"], "minimum": 0, "maximum": 1 },
    "network_policy": { "type": "string", "enum": ["none", "allowlist_proxy"] },
    "command": { "type": "array", "items": { "type": "string" } },
    "exit_code": { "type": ["integer", "null"], "description": "pending 态为 null；执行结束后填入整数退出码" },
    "duration_ms": { "type": ["integer", "null"], "minimum": 0, "description": "pending 态为 null" },
    "started_at": { "type": ["string", "null"], "format": "date-time", "description": "排队等待中（pending）为 null" },
    "finished_at": { "type": ["string", "null"], "format": "date-time", "description": "未完成（pending）为 null" },
    "test_summary": {
      "type": "object",
      "required": ["total", "passed", "failed", "skipped", "affected_subset_only"],
      "properties": {
        "total": { "type": "integer", "minimum": 0 },
        "passed": { "type": "integer", "minimum": 0 },
        "failed": { "type": "integer", "minimum": 0 },
        "skipped": { "type": "integer", "minimum": 0 },
        "affected_subset_only": { "type": "boolean" },
        "failed_tests": {
          "type": "array",
          "items": {
            "type": "object",
            "required": ["name", "message"],
            "properties": {
              "name": { "type": "string" },
              "file": { "type": "string" },
              "line": { "type": "integer" },
              "message": { "type": "string", "maxLength": 2000 }
            }
          }
        }
      }
    },
    "coverage_delta": {
      "type": "object",
      "required": ["available"],
      "properties": {
        "available": { "type": "boolean" },
        "line_pct_before": { "type": ["number", "null"] },
        "line_pct_after": { "type": ["number", "null"] },
        "delta_pct": { "type": ["number", "null"] }
      }
    },
    "static_checks": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["tool", "status", "findings_count"],
        "properties": {
          "tool": { "type": "string" },
          "status": { "type": "string", "enum": ["passed", "failed", "skipped"] },
          "findings_count": { "type": "integer", "minimum": 0 }
        }
      }
    },
    "flaky": {
      "type": "object",
      "required": ["is_flaky", "flaky_confidence", "retried_count"],
      "properties": {
        "is_flaky": { "type": "boolean" },
        "flaky_confidence": { "type": "number", "minimum": 0, "maximum": 1 },
        "retried_count": { "type": "integer", "minimum": 0 },
        "flaky_test_names": { "type": "array", "items": { "type": "string" } },
        "historical_pass_rate": { "type": ["number", "null"], "minimum": 0, "maximum": 1 }
      }
    },
    "artifacts": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["kind", "blob_sha256", "size_bytes", "mime_type", "uri"],
        "properties": {
          "kind": { "type": "string", "enum": ["stdout_log", "stderr_log", "junit_xml", "coverage_lcov", "screenshot", "benchmark_json"] },
          "blob_sha256": { "type": "string", "pattern": "^[a-f0-9]{64}$" },
          "size_bytes": { "type": "integer", "minimum": 0 },
          "mime_type": { "type": "string" },
          "uri": { "type": "string" }
        }
      }
    },
    "attestation_format": { "type": "string", "enum": ["none", "in-toto-dsse-v1"] },
    "attestation_blob_sha256": { "type": ["string", "null"] }
  }
}
```

#### 3.4.2 典型运行示例（Dagger 适配器产出）
```json
{
  "id": "01945c30-6666-7000-8000-000000000050",
  "repo_id": "01945b80-0000-7000-8000-000000000009",
  "stack_id": "01945c18-7777-7000-8000-000000000025",
  "jj_change_id": "kzxqwmnpqrstuvwx",
  "revision_id": "01945c20-4444-7000-8000-000000000030",
  "tree_sha": "9c8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a2b1c0d",
  "intent_id": "01945c10-2222-7000-8000-000000000010",
  "agent_run_id": "01945c21-5555-7000-8000-000000000040",
  "runner_kind": "dagger",
  "status": "passed",
  "environment_digest": "oci://ghcr.io/verset-dev/dev-go126@sha256:3b1f7c8e901234567890abcdef1234567890abcdef1234567890abcdef123456",
  "dagger_cache_hit_ratio": 0.84,
  "network_policy": "none",
  "command": ["dagger", "call", "test", "--source=."],
  "exit_code": 0,
  "duration_ms": 18420,
  "started_at": "2026-12-12T19:42:10Z",
  "finished_at": "2026-12-12T19:42:28Z",
  "test_summary": {
    "total": 148,
    "passed": 148,
    "failed": 0,
    "skipped": 0,
    "affected_subset_only": false,
    "failed_tests": []
  },
  "coverage_delta": {
    "available": true,
    "line_pct_before": 78.4,
    "line_pct_after": 81.2,
    "delta_pct": 2.8
  },
  "static_checks": [
    { "tool": "golangci-lint", "status": "passed", "findings_count": 0 }
  ],
  "flaky": {
    "is_flaky": false,
    "flaky_confidence": 0.0,
    "retried_count": 0,
    "flaky_test_names": [],
    "historical_pass_rate": 1.0
  },
  "artifacts": [
    {
      "kind": "stdout_log",
      "blob_sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
      "size_bytes": 12480,
      "mime_type": "text/plain; charset=utf-8",
      "uri": "/api/v1/repositories/acme/core/blobs/e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    },
    {
      "kind": "coverage_lcov",
      "blob_sha256": "8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4",
      "size_bytes": 46210,
      "mime_type": "text/plain",
      "uri": "/api/v1/repositories/acme/core/blobs/8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4"
    }
  ],
  "attestation_format": "none",
  "attestation_blob_sha256": null
}
```

---

## 4. 跨模块契约对齐矩阵 (Cross-Module Contract Alignment)

| 对接模块 / 设计文档 | 精确契约绑定点 |
| :--- | :--- |
| **`internal/domain` & `internal/store/sqlite`**（`01-database-schema.md`） | 1. 共享领域枚举与结构定型于 `internal/domain`，接口主键使用 UUIDv7，时间使用 ISO-8601 UTC RFC3339。<br>2. `capability_tokens` 存储 `token_hash`、`token_kind`（`vsc_`/`vsp_`）、`operator_id`、`agent_identity_id`、`repo_id`、`intent_id`、`write_path_globs_json`、`deny_path_globs_json`、`taint_state` 及预算计数。<br>3. `context_snapshots`（保持规范枚举 `index_kind='tree_sitter_repomap'` 无需改表，由 v0.1 Pure-Go `SymbolExtractor` 生成）缓存 Repo Map 拓扑；`agent_runs`（`trajectory_blob_sha256` / `agent_trace_json`）、`verification_bundles`（`stdout_blob_sha256` / `artifacts_json` / `attestation_blob_sha256`）仅存结构化摘要并引用 `$VERSET_DATA_DIR/blobs/sha256/...`。<br>4. 全部策略拦截、污点触发、HITL-1 审批与 Review 批准均原子写入 `audit_events`，且 `review_decisions` 物理约束阻止 `reviewer_agent_id IS NOT NULL` 写入 `approved`。 |
| **`internal/vcs/jjengine` & `gitgw` & `mirror`**（`02-vcs-and-jj-engine.md`） | 1. MCP `change_apply_patch` 与 REST `merge` 必须经仓库级串行写互斥锁调用 `jjengine` 执行变更、级联 Rebase 与 `jj git export`。<br>2. 外部 Git Push `pre-receive` 复用 `internal/auth` 的 `vsc_` Token 校验与 `path_globs` 检查。<br>3. `mirror` 拉取的外部 PR/Issue 上下文通过 `trust_tier = "untrusted_external"` 接入零信任污点网关。 |
| **`cmd/verset` & `internal/config` & `web/`**（`00-adr-and-v0.1-scope.md` & `04-repo-structure-and-dev-plan.md`） | 1. `chi/v5` 单一 HTTP 路由器统一承载 `web/`（`//go:embed`）、`/mcp`、`/api/v1/...`（含 `/api/v1/healthz`）与 `/{owner}/{repo}.git/...`。<br>2. `VERSET_REPOMAP_MAX_TOKENS`（默认 `1500`）、`VERSET_VERIFY_RUNNER`、`VERSET_VERIFY_EGRESS_POLICY` 由 `internal/config` 注入 `repomap` 与 `verify`。<br>3. 全栈依赖严格遵守 Apache-2.0 / MIT / BSD 合规白名单（`go-sdk v1.9.1`、`chi/v5`、Go 标准库 `go/parser`+`go/ast`、`doublestar`、`google/uuid`、`dagger` CLI、`in-toto-golang`）。 |
