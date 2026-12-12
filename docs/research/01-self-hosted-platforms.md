# 开源自部署代码托管平台与下一代 VCS/Forge 生态调研（2025–2026）

> **调研范围与方法说明**：本报告聚焦截至 **2025–2026 年底** 的开源自部署代码托管平台（Git Forge）、下一代分布式/新型 VCS 生态及自部署 AI 研发开源配套层。所有版本号、许可证变更、架构特性与安全动态均经公开官方资料、发行说明或权威安全通告核实并附原始来源 URL；针对官方未提供定量标定或存在边界争议的条目，均已显式标注为 **「待核实/不确定」**。

---

## 一、综合对比矩阵

### 1.1 主流开源自部署 Forge 综合对比

| 平台 | 技术栈与许可证 | Open-Core 付费墙情况 | 自部署资源开销与运维复杂度 | VCS 与协作模型（PR / Stacked / MQ / `jj`） | CI/CD 与沙箱化验证 | AI / Agent 就绪度（MCP / API / Review / 身份 / BYO-LLM） | 现代 AI 开发中的核心痛点 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **GitLab CE**（含 **极狐 GitLab**） | Ruby on Rails (Puma)、Sidekiq、Go (Gitaly/Workhorse)、PG、Redis；CE 核心 **MIT**，EE 含专有代码 | **强 Open-Core**：官方推荐装无 License 的 EE 包；Merge Trains、高级审计、Duo AI 属付费墙 | **重型多组件栈**；现行单节点基线 **8 vCPU / 16 GB RAM**（最低受限 **8 GB RAM**，旧版 500 用户快照曾列 4 vCPU / 4 GB）；运维极重 | MR 模型；Merge Trains 属 EE；`glab stack` 可拼装伪 Stacked MR；`jj` 仅 Git 协议兼容 | 内置 GitLab CI + Runner（Docker/K8s/VM）；无声明式轻量 microVM 原生沙箱 | **原生 MCP Server**（`/api/v4/mcp`，19.2 下放 Free、19.5 GA，OAuth DCR）；Service Accounts 已下放 Free（限 100）；**Duo / BYO-LLM 属付费**；极狐商业配套 **CodeRider 2.0** | 资源沉重难随 Agent 弹性部署；核心 AI 与 Merge Trains 受付费墙锁定；MR 仍以静态行级 Diff 为中心 |
| **Gitea** | **Go** 单二进制（SQLite3 / PG / MySQL）；**MIT** 核心 + 商业版 | **渐进 Open-Core**：CommitGo/Gitea Ltd. 主导，SAML SSO、组织审计日志、K8s 自动扩缩 Runner 等入 **Gitea Enterprise** | **轻量**；核心 **1–2 vCPU / 512 MB–1 GB RAM** 即可运行，数百并发建议 2–4 GB+；运维简单 | PR 模型；原生支持 **AGit-Flow**（`refs/for/...`）；**无原生 Merge Queue**（靠 `gitea-mq`）；`jj` 仅 Git 兼容 | 内置 **Gitea Actions** + **Gitea Runner 5.0.0**（Docker / K8s Pod）；无原生 microVM | 官方 **`gitea-mcp`**（Go/Docker，`stdio`/SSE，PAT 鉴权）+ `gt` CLI；无内置第一方 AI Review/BYO-LLM；免费版缺组织级审计日志 | 商业化信任争议；缺原生 Merge Queue 致多 Agent 并发易破主干；缺原生符号检索与细粒度 Agent 鉴权 |
| **Forgejo** | **Go** 单二进制（SQLite3 / PG / MySQL）；2024.08 v9.0 起 **GPLv3+** | **纯自由软件（零付费墙）**：Codeberg e.V. 非营利治理，承诺全功能永久开源（API Swagger 为 MIT） | **轻量**；核心 **2 vCPU / 1–2 GB RAM**（容器 < 200 MB）；同机跑 CI 建议 16 GB 或分离节点 | PR 模型 + 原生 **AGit-Flow** + 推进 ActivityPub 联邦化；无原生 MQ（可接 `gondolier`）；`jj` 靠 Git 或 `jjpr` 兼容 | 内置 **Forgejo Actions** + GPLv3+ Runner，支持 Docker / Podman / **LXC 系统容器隔离** | 社区 **`forgejo-mcp`**（Go/Python）；v16.0 引入 **Authorized Integrations** 与增强 OIDC；无内置 LLM/Review（保持中立） | 缺官方背书统一 MCP；无原生 Merge Queue 与 `jj` Change-ID 级 Stacked Diff；缺代码符号图谱与轨迹版本化 |
| **Gogs** | **Go** 单二进制（v0.14+ 纯 Go SQLite 免 CGO / PG / MySQL）；**MIT** | **纯开源**，无商业付费墙 | **极轻量**；**2 核 / 512 MB RAM** 即可运行，运维最简 | 基础分支 PR；无 AGit、无 Merge Queue、无 Stacked Diffs、`jj` 仅 Git 兼容 | **无内置 CI/CD**，仅 Webhook / Git Hooks | 无官方 MCP，无原生 AI Review，无 Service Account / 现代审计体系 | 迭代缓慢且 2025–2026 频爆高危 RCE/路径遍历/鉴权绕过 CVE；无 CI 与现代 Token 审计，不适合 Agent 接入 |
| **OneDev** | **Java / JVM** + Wicket（2026 配 MIT Rust 服务包装器）；核心 **MIT** + EE | **温和 Open-Core**：核心与 AI Teammates 属 **MIT**；HA 集群、合规审计、远程 Sandbox 节点属 **EE（$6/人/月）** | **中重型单一体化包**；最低 **2 GB RAM**（1 GB 需调 JVM），团队编译与代码索引建议 **4–8 GB+ RAM** | PR + **语言感知符号搜索与 Diff 内符号跳转**；无原生 `jj` Change-ID；MQ/原生 Stacked Diff 支撑**待核实** | **强内置可视化/代码化 CI/CD**；OneDev 17 提供容器及 **Docker Sandboxes**（独立内核 microVM 隔离，远程节点属 EE） | **自部署最激进**：v13.0+ 服务端内嵌 **MCP Server** + v15.1+ **`tod` CLI**（自带早期 MCP 并演进为 CLI + `SKILL.md`）；v16/17 原生 **AI Teammates** | JVM 内存门槛高于 Go 系；企业高可用与远程沙箱受 EE 付费限制；第三方 Action 生态小于 GitLab/Gitea；缺 `jj` 语义 |
| **Gerrit** | **Java + JGit + NoteDb**（可选 ES）；**Apache 2.0** | **纯开源**，无官方付费墙 | **重型 JVM 栈**；小团队最低 **8 GB RAM**（4 GB Heap），中大型 **16–32 GB+ RAM**；运维复杂 | **原生 Change/Patchset** 模型；原生 **Stacked Changes（关系链/Topic）** + Submit Req；外接 Zuul 做 MQ；**`jj gerrit upload` 原生极佳契合** | **无内置 CI 执行器**，通过事件流深度对接 Jenkins / **Zuul** 门禁投票 | 社区/官方组织提供 **`gerrit-mcp-server`** 与 **`ai-code-review` 插件**（支持 OpenAI/Ollama BYO-LLM）；支持 Non-Interactive User + OAuth Bearer | 心智与交互门坎极高（普通 LLM Agent 易在 `refs/for/*` 与单 Commit `Change-Id` 上出错）；无内置轻量沙箱 |
| **SourceHut (`sr.ht`)** | **Python (Flask) + Go + Lua** 多微服务 + PG；**AGPLv3** | **纯自由软件**，无 Open-Core 付费墙 | Web 端极轻（**1–4 GB RAM**），但自部署全套微服务与 KVM 构建节点运维极重 | **邮件列表 + `git send-email` 补丁系列**（天然栈式补丁序列）；无 Merge Queue；无原生 `jj` | **`builds.sr.ht` 基于 QEMU/KVM 临时 VM**（支持 Linux/BSD/Plan 9 与失败后 SSH 调试） | 提供 **GraphQL API**；**2026.08.27 更新 ToS 显式禁止生成式 AI / Vibe Coding**，无官方 MCP 且排斥 AI 爬虫 | **官方与文化级反 AI**：禁止 LLM 滥用 CI 算力；邮件工作流与现代 Agent Branch/PR/MCP 假设完全错位 |
| **Phorge** | **PHP 8.x (含 8.4) + MySQL/MariaDB + `phd` 守护进程**；**Apache 2.0** | **纯开源**（Phabricator 社区继承分叉） | **中重型 LAMP 栈**；社区推荐生产 **8 GB RAM + SSD**，守护进程配置繁琐 | **Differential** + `arc diff` 标杆级 **Stacked Diffs**（Revision 树 + Interdiff）+ Herald 规则引擎；无原生 MQ；无原生 `jj` | **Harbormaster** 仅负责构建调度与状态收集，无内置隔离沙箱，需外挂构建器 | 提供 **Conduit RPC/JSON API**；**无官方 MCP、无内置 AI Review/BYO-LLM、无 Agent 专用审计** | 传统 PHP 技术栈难以吸引现代 AI/MCP 生态贡献；无内置沙箱；缺乏符号检索与 Agent 轨迹管理 |
| **GitBucket** | **Scala / JVM**（Jetty + JGit + H2 v2/PG/MySQL）；**Apache 2.0** | **纯开源**，单 WAR/JAR 开箱即用 | **轻量级 JVM**；推荐 **4 GB+ RAM / 2–4 vCPU**；插件通过 JAR 安装，运维较简单 | 经典 GitHub 式分支 PR 模型；无 Stacked Diffs、无 Merge Queue、无原生 `jj` | 无原生内置，依赖 `gitbucket-ci-plugin` 或外部 Jenkins，无沙箱化验证 | 仅提供 GitHub 兼容 REST API；**无 MCP、无 AI Review、无 Agent 权限隔离** | 功能停留在传统基础 Git 托管阶段，缺少并发队列、代码智能与现代 Agent 协议生态 |

---

### 1.2 新兴 / 去中心化 / 下一代 VCS 生态项目对比（2024–2026）

| 项目 | 核心定位与技术栈 | 许可证 | 部署/运行模式与资源特征 | VCS 协作、Stacked Diffs 与 `jj` 支持 | CI/沙箱与 AI/MCP 就绪度 | 关键局限与适用边界 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Radicle** | P2P 本地优先 Git 协作协议栈（Heartwood）；**Rust** | **MIT / Apache 2.0** | 无中心服务器，本地节点 + Seed 节点（`radicle-node` / `radicle-httpd`）；单机极轻，大规模集群基线**待核实** | Git + **COBs**（签名协作对象存 Issue/Patch）+ 多委托人法定人数；无 MQ；非原生 Stacked/`jj` | **`radicle-ci-broker`** 对接本地或外部 CI；社区 **`radicle-mcp`**；天然具备独立公钥密码学身份溯源 | Gossip 最终一致性在高并发 Agent 场景有同步延迟；无统一 Merge Queue；企业 SSO/合规弱 |
| **Tangled** (`tangled.org`) | 基于 **ATProto** 的联邦化 Git Forge；**Go** + Nix | **核心 MIT**（品牌受独立条款约束） | 去中心化拆分：ATProto PDS 身份 + `knot`（无头 Git 节点）+ `spindle`（CI）+ `bobbin`（索引）；生产基线**待核实** | **原生支持 Stacked PRs 与 `jj` `change-id` 追踪及多轮 Interdiff**；企业级 MQ 能力**待核实/暂缺** | **`spindle` 使用 QEMU MicroVMs**（NixOS/Alpine 快速冷启与服务编排）；社区 **`tangled-mcp`** + 签名 XRPC JSON 记录 | 生态极早期（2025–2026 起步），依赖 ATProto 与 Nix 工具链，内网全栈私有化成熟度远低于 Gitea/Forgejo |
| **Soft Serve** | SSH TUI 优先的极简自部署 Git 服务器；**Go** | **MIT** | 单二进制 + Wish SSH TUI + SQLite；百 MB 级内存；**已于 2026.10.26 官方归档停止维护** | 仅仓储托管与权限/Webhook；**无 PR、无评审、无 MQ、无 Stacked Diffs** | 无内置 CI/CD，无 MCP，无 AI 支持 | **已 Sunset 归档**，无协作与安全补丁，不适用于现代 AI 研发主平台 |
| **Jujutsu (`jj`)** | Git 兼容的下一代本地 VCS；**Rust** | **Apache 2.0** | 本地 CLI（非 Forge 服务端），`.jj` 与 `.git` **Co-located 共存** | **无 Staging、全局 `op log` 撤销、稳定 `Change-Id`、一等公民冲突对象**、`jj workspace`；原生 `jj gerrit upload`，外接 `jjpr`/`jj-spr` | 与 Forge 交互靠 `jj git push` 或外部工具；本身非 CI 平台；极大降低多 Agent 本地并发变基冲突 | **主流 Forge（GitHub/GitLab/Gitea）不识 `Change-Id` 与 `op log`**，推送后降维成传统分支与 Force-Push |
| **GitButler** | 面向多分支/Agent 编排的本地 Git 客户端；**Rust + Tauri/Svelte** | **FSL-1.1-MIT**（2 年后转 MIT） | 本地桌面/CLI（`but`）+ 可选商业云（**非自部署 Forge 服务端**） | **Virtual Branches（同工作区并行虚拟分支）+ Stacked Branches + 行级 `absorb` + `oplog`** | 原生 **`but mcp`** + **`but agent setup`**（为 Claude Code/Cursor 配 Hooks/Skills 自动分拣 Agent 修改） | 仅解决本地工作区并发与历史整理，服务端评审、Merge Queue 与企业审计仍受制于下游 Forge |

---

### 1.3 自部署 AI 研发常用开源配套层对比（2025–2026）

| 类别 | 项目 | 技术栈与许可证 | 2025–2026 核心演进与自部署能力 | AI / Agent 生态整合度与核心价值 | 已知局限与风险 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **CI/沙箱** | **Woodpecker CI** | **Go**；**Apache 2.0**（Drone 分叉） | **v3.x（至 3.20/3.21+）**：默认 Rootless 容器、细粒度 PR 审批策略、Docker/K8s/本地后端、Forgejo/Gitea/GitLab 深度适配 | 社区 **`woodpecker-mcp`** 供 Agent 读日志、查状态与触发重跑；极佳的轻量级 Forgejo/Gitea 伴侣 CI | 容器隔离默认依赖 Docker/K8s，缺少像 Dagger/QEMU 的不可变本地沙箱工作流原语 |
| **CI/沙箱** | **Forgejo Actions** | **Go**；**GPLv3+** | 紧随 Forgejo 季度/LTS 演进（v15/v17 增强 OIDC、Job Summary 与 Runner 注册） | 兼容 GitHub Actions YAML，可通过工作流脚本直接编排 AI Review Bot | 与 Forgejo 强耦合；LXC/Docker 隔离仍属容器层，多租户强防逃逸需额外加固 |
| **CI/沙箱** | **Dagger** (+ `container-use`) | **Go + BuildKit**；**Apache 2.0** | **v0.19–0.21.x 至 Dagger 1.0 Beta**：可编程多语言管道 + DAG 层级缓存 | **原生 AI 沙箱基座**：`LLM` / `Env.withWorkspace` / `withMCPServer`；开源 **`dagger/container-use`** MCP Server 为每次 Agent 任务拉起隔离容器并绑定独立 `container-use/<env>` 分支 | 引入 BuildKit 守护进程与容器运行时开销；对裸金属非容器依赖需适配 |
| **代码上下文** | **Sourcegraph** *(非开源警示)* | 混合架构；**专有商业许可** | **2023 年放弃 Apache 2.0；2024.09.30 归档公开仓转私有 Monorepo**；Cody 停免费/Pro 并定于 **2027.01.31 EOL**，分拆出 **Amp** | 曾是自部署代码智能标杆，现商业版起价约 $16,000/年；已脱离纯开源自部署选型名单 | **彻底闭源与产品线动荡**，无法作为开源自主可控栈引入 |
| **代码上下文** | **Zoekt** | **Go**（Trigram 索引）；**Apache 2.0** | Sourcegraph 保留持续开源维护，支持 Compound Shard 合并控内存；独立单组件易部署 | 搭配社区 **`mcp-zoekt`** 为 Agent 提供全库毫秒级正则与符号精确检索，直接削减无效文件读取 Token | 索引全常驻/映射内存（小库 **2–4 GB**，大仓 **8–32 GB+** RAM）；偏词法/正则而非向量语义或跨库图谱 |
| **代码上下文** | **Bloop / Vibe Kanban** | **Rust** (Tree-sitter + 语义检索)；**Apache 2.0** | **Bloop 商业生态于 2026 年 4 月宣布关停**；旗下多 Agent 看板 **Vibe Kanban 转为 Apache 2.0 纯开源社区维护**（云端服务下线） | 原 Bloop 检索代码库归档可参考；**Vibe Kanban** 成为基于本地 Git Worktree 编排并行 Agent（Claude Code 等）的热门开源界面 | 原代码搜索服务端不再官方维护，不建议直接作为新项目核心检索引擎 |
| **代码上下文** | **Repomix** | **TypeScript**；**MIT** | 截至 **2026.11 达 v1.19.0**；集成 **Tree-sitter `--compress`** 提取函数签名骨架、Secret 脱敏扫描 | 原生支持 **`--mcp --sandbox`**（已升级 **MCP TypeScript SDK v2**，含进度通知与取消机制），Agent 可按需打包仓库上下文 | 面向单仓库上下文压缩与打包，不替代跨百仓库的持久化符号图谱索引 |
| **Forge MCP** | **GitLab / Gitea / Forgejo MCP** | GitLab 内置；Gitea Go 官方仓；Forgejo 社区 Go/Python | GitLab 19.5 GA（Free 可用）；Gitea 官方发布 `gitea-mcp`；Forgejo 为社区多实现（如 `forgejo-mcp`） | 打通 Issue/PR/Diff/CI 日志读写标准协议，大幅降低 Agent 调参脚本成本 | 2026 年安全审计显示 MCP 存在未鉴权暴露、Prompt 注入及 PAT 过宽权限风险，亟需细粒度 Scope 与沙箱护栏 |

---

## 二、主流开源自部署 Forge 分平台简明评估

### 2.1 GitLab CE（含极狐 GitLab / JiHu 上下文）

* **技术栈与许可证**：后端以 Ruby on Rails（Puma）、Sidekiq 异步队列为主，结合 Go 编写的 GitLab Workhorse、Gitaly（Git RPC 引擎）与 GitLab Shell，持久化依赖 PostgreSQL 与 Redis。**GitLab CE** 源码严格遵循 **MIT** 许可证（[About GitLab CE](https://about.gitlab.com/gitlab-community-edition/)），而 **GitLab EE** 则将专有商业模块合入同一代码库，通过 License Key 解锁 Premium/Ultimate 能力；官方强烈建议自托管用户即使免费使用也直接部署无 License 的 EE 安装包（默认等价于 Free 层级功能），以免日后升级需经历迁移阵痛（[About GitLab CE](https://about.gitlab.com/gitlab-community-edition/)）。**极狐 GitLab（JiHu GitLab）** 作为 GitLab 在中国的合资独立运营实体，基于上游开源轨道同步并面向中国《数据安全法》与《个人信息保护法》提供本土化合规版本（同样划分 MIT 开源社区基础版与商业专业/旗舰版），并在 2025–2026 年推出商业化的 **驭码 CodeRider 2.0** 私有化与一体机 AI 研发平台（[极狐 CodeRider 介绍](https://gitlab.cn/docs/coderider/overview/introduction/)）。
* **资源开销**：典型重型分布式组件栈。现行官方文档对单节点安装的标准生产基线要求为 **8 vCPU / 16 GB RAM**（支撑约 1,000 用户或 ~20 RPS），内存受限环境的最低配置门槛为 **8 GB RAM**（即便仅 ~5 人的极小团队，低于 8 GB 仍易在重负载下引发 Puma/PostgreSQL OOM 或 502 错误，必须关闭 Puma 集群模式并下调 Sidekiq 并发度）（[GitLab Install Requirements](https://docs.gitlab.com/install/requirements/)；早期版本文档快照曾列出 500 用户最低 4 vCPU / 4 GB RAM + 2 GB Swap，详见[历史快照](https://gitlab.com/gitlab-org/gitlab/-/blob/5555bb77d5c5fa4069df36f1e47403afe9b45190/doc/install/requirements.md)，现已不建议用于现代工作负载）。
* **VCS 与协作模型**：标准的 Merge Request（MR）模型。高并发场景至关重要的 **Merge Trains（合并列车 / 原生 Merge Queue）属于 EE Premium/Ultimate 付费墙特性**（[GitLab Merge Trains](https://docs.gitlab.com/ci/pipelines/merge_trains/)），免费版仅能做单 MR 流水线通过后合并。在 Stacked Diffs 方面，GitLab 提供了客户端 CLI **`glab stack`**（`create` / `save` / `amend` / `sync`）在本地拆分修改并向服务器批量推送串行依赖 MR（[GitLab Stacked Diffs](https://docs.gitlab.com/user/project/merge_requests/stacked_diffs/)），但服务端本质仍是多个分散分支与 MR，非原生 Change-ID 一等公民模型；对 `jj` 仅通过标准 Git 远程协议兼容。
* **CI/CD 与沙箱**：内置成熟度极高的 GitLab CI/CD 与 GitLab Runner（支持 Docker、Kubernetes Pod、Shell、VM 等多种 Executor），但自身不以毫秒级 microVM 沙箱作为默认 AI 运行时。
* **AI / Agent 就绪度**：
  * **MCP 与身份进展**：GitLab 原生内置了官方 **MCP Server**（服务端点 `/api/v4/mcp`），支持 OAuth 2.0 Dynamic Client Registration（`mcp` 独立 Scope）及 CI 失败诊断工作流；该能力在 **GitLab 19.2** 下放至 **Free 层级**，并于 **GitLab 19.5 达到 GA**（[GitLab MCP Server Docs](https://docs.gitlab.com/user/model_context_protocol/mcp_server/)）。同时，非人类 **Service Accounts** 也于 **GitLab 18.10/18.11** 下放至 **Free 层级**（自托管 Free 上限 100 个，付费版不限）（[GitLab Service Accounts](https://docs.gitlab.com/user/profile/service_accounts/)）。*注：上述能力在纯开源 `gitlab-ce` 源码构建与无 License `gitlab-ee` 包之间的细微功能差异，以及具体安全工具集的 Tier 门限需结合对应发行版核验。*
  * **付费墙边界**：**GitLab Duo**（Agentic Workflows、Duo Code Review、Duo Agent Platform、AI Gateway）以及企业私有模型接入（**BYO-LLM / Self-Hosted Models**，支持 AWS Bedrock、Azure OpenAI 等）均深度绑定 EE 商业授权与 **GitLab Credits** 消耗计费（[GitLab Duo](https://docs.gitlab.com/user/gitlab_duo/)；[GitLab Duo Self-Hosted](https://docs.gitlab.com/administration/gitlab_duo_self_hosted/supported_models_and_hardware_requirements/)）。极狐 **CodeRider 2.0** 虽原生支持私有代码库 RAG、国内主流大模型（Qwen/GLM/MiniMax）与 MCP 管控，同样属商业化企业产品（[极狐 CodeRider 介绍](https://gitlab.cn/docs/coderider/overview/introduction/)）。
* **痛点总结**：过重的运维/内存体量难以像轻量组件一样由 Agent 编排随用随起；高并发所必需的 Merge Trains、无限 Service Accounts 与核心 BYO-LLM/Duo 能力高度受制于 Open-Core 付费墙。

### 2.2 Gitea

* **技术栈与许可证**：**Go** 单一可执行文件，内嵌 SQLite3，大型部署可对接 PostgreSQL/MySQL。2025–2026 年主线发布涵盖 **v1.25**（流式仓库归档降低内存峰值、3D/CAD 文件预览）（[Linuxiac Gitea 1.25](https://linuxiac.com/gitea-1-25-released-with-3d-file-previews-faster-archives/)）与 **v1.26**（2026 年 4 月发布，引入 Terraform State Registry 与 Gitea Actions 并发组，并经历了如 `CVE-2026-20896` 反向代理鉴权绕过等快速安全修复）（[CSA Alert AL-2026-083](https://www.csa.gov.sg/alerts-and-advisories/alerts/al-2026-083/)；[Gitea Releases](https://github.com/go-gitea/gitea/releases)）。核心开源部分保持 **MIT** 许可证，但背后已由营利实体 **Gitea Ltd. / CommitGo** 运营 **Gitea Enterprise** 商业闭源版本（付费墙包括 SAML SSO、组织级审计日志 Audit Logs、组织分支保护继承、依赖漏洞扫描、IP 白名单及 K8s 自动扩缩容 Runner 等）（[Gitea Enterprise](https://about.gitea.com/products/gitea-enterprise/)）。
* **资源开销**：极低。**1–2 vCPU / 512 MB–1 GB RAM** 即可服务中小团队；数百并发推荐 2–4 GB+ RAM。
* **VCS 与协作模型**：GitHub 风格 PR 模型；原生支持 **AGit-Flow**（直接 `git push` 至 `refs/for/...` 创建 PR 而无需频繁建源分支，并在近期版本修复了 `proc-receive` 越权校验）。**无原生 Merge Queue**（官方仅提供“检查通过后自动合并”，复杂序列化队列依赖如 [`Mic92/gitea-mq`](https://github.com/Mic92/gitea-mq) 等社区外挂）。无原生 Stacked Diffs，`jj` 仅通过 Git 远程兼容。
* **CI/CD 与沙箱**：内置兼容 GitHub Actions 语法的 **Gitea Actions**，配套演进至 **Gitea Runner 5.0.0**（支持 Kubernetes Pod 执行、稀疏检出、LFS/SSH 及 OpenTelemetry），隔离层停留在容器/Pod 级别。
* **AI / Agent 就绪度**：官方发布并维护了 Go 编写的 **`gitea-mcp`**（提供官方容器镜像，支持 `stdio`/SSE 与 PAT 鉴权，涵盖仓储、分支、文件、Issue、PR Diff 读写）（[Gitea MCP Server Tutorial](https://about.gitea.com/resources/tutorials/gitea-mcp-server/)；[gitea-mcp Releases](https://gitea.com/gitea/gitea-mcp/releases)），以及官方 Gitea CLI（`gt` 1.0.0）。但服务端无第一方 AI Review 或原生 BYO-LLM（需借助 Actions 调外部 Agent），且关键的审计日志在 Enterprise 付费墙内。
* **痛点总结**：Open-Core 路线与版权转让协议存在生态治理风险；缺乏原生 Merge Queue 导致多 Agent 并行提交 PR 极易引发语义合并冲突；无内置代码符号检索层，Agent 仍需外部补齐上下文与安全审计能力。

### 2.3 Forgejo（重点：分叉背景、许可证与治理差异）

* **分叉背景、许可证与治理差异**：
  * **分叉起因（2022–2024）**：2022 年 10 月，Gitea 核心创始团队在未充分取得社区共识的情况下设立营利实体 **Gitea Ltd. / CommitGo** 接管商标域名并推进商业化及贡献者版权转让，社区主力维护者担忧项目重演“Open-Core 闭源化”剧本，遂在德国非营利协会 **Codeberg e.V.** 主导下发起分叉 **Forgejo**（[Forgejo vs Gitea](https://forgejo.org/compare-to-gitea/)）。
  * **从软分叉到硬分叉**：首年 Forgejo 维持“软分叉”策略以保持与 Gitea 的无缝替换；自 2024 年初正式演变为**硬分叉**，架构、内部数据迁移与版本节奏全面独立——**Forgejo v10.0**（2025 年 1 月）已明确成为最后支持从 Gitea `<= 1.22` 原地直接升级的版本，后续跨迁需经仓库导出迁移。
  * **许可证演进（MIT → GPLv3+）**：**2024 年 8 月**（自 **v9.0** 起），Forgejo 宣布 **“Forgejo is now copyleft, just like Git”**，将核心项目从 MIT 正式重许可为 **GNU GPLv3+**（强传染性 Copyleft，OpenAPI Swagger 定义保留 MIT 以利生态集成），从法律机制上彻底封堵任何个人或公司未来将其私有化为 Open-Core 产品的可能（[Forgejo GPLv3+ 公告](https://forgejo.org/2024-08-gpl/)；[Forgejo v9.0](https://forgejo.org/2024-10-release-v9-0/)）。
  * **治理与发布节奏（2025–2026）**：严格践行 *Exclusively Free Software*（零企业版付费墙），采用每季度常规发布 + 长周期 LTS（v11.0 LTS / v15.0 LTS）的双轨制，2025–2026 关键节点包括：**v13.0**（2025.10，奠基联邦化内容举报审核）（[Forgejo v13.0](https://forgejo.org/2025-10-release-v13-0/)）、**v15.0 LTS**（2026.04，第 100 个发行版，增强 OIDC 与 Runner 注册）（[Forgejo v15.0](https://forgejo.org/2026-04-release-v15-0/)）、**v16.0**（2026.07，新增无长期密钥的 Authorized Integrations 与多行 PR 评论）（[Forgejo v16.0](https://forgejo.org/2026-07-release-v16-0/)）、**v17.0**（2026.10，LFS 重构与 Actions Job Summary 渲染）（[Forgejo v17.0](https://forgejo.org/2026-10-release-v17-0/)）。
* **资源开销**：Go 单二进制 + SQLite3/PG，核心容器镜像不足 200 MB，**1 GB RAM 起步、2 GB RAM 推荐用于 ~20 人团队**；若同机部署重度 CI 需额外扩容或外置 Runner 节点。
* **VCS 与协作模型**：PR 模型 + 原生 **AGit-Flow**（[Forgejo AGit Support](https://forgejo.org/docs/v17.0/user/git-cli/agit-support/)）+ 持续演进的基于 ActivityPub / ForgeFed 协议的跨实例**联邦化（Federation）**。尚**无原生 Merge Queue**（常外接 [`gondolier.dev`](https://gondolier.dev/) 或 `gitea-mq` 实现防破主干队列）。对 **`jj`** 通过 Git 后端互操作，社区在积极探索基于 AGit-Flow 的 `jj-agit-upload` 与第三方 Stacked PR 工具 `jjpr`（[jj AGit Discussion](https://github.com/jj-vcs/jj/discussions/9344)；[jjpr](https://github.com/michaeldhopkins/jjpr)）。
* **CI/CD 与沙箱**：内置 **Forgejo Actions** 与独立 GPLv3+ 的 **Forgejo Runner**，官方支持 Docker、Podman 以及 **LXC** 隔离运行（[Forgejo Actions Reference](https://forgejo.org/docs/v15.0/user/actions/reference/)；[Forgejo Monthly 2025-09](https://forgejo.org/2025-09-monthly-report/)）；LXC 提供了优于直接挂载 Docker Socket 的系统容器隔离，但安全性仍弱于硬件虚拟化 microVM。
* **AI / Agent 就绪度**：生态以社区驱动的 **`forgejo-mcp`** 为主（如 [`raohwork/forgejo-mcp`](https://github.com/raohwork/forgejo-mcp) 等 Go/Python 实现，通过 PAT 操作仓/Issue/PR/Actions）；v16.0 落地的 **Authorized Integrations** 与完备的 OIDC 为 Agent 受控无密认证提供了良好基础，但自身不内置 LLM 网关或第一方 AI Review。
* **痛点总结**：GPLv3+ 要求二次分发修改版必须开源（纯企业内部自部署通常不受分发触发，但需法务评估）；社区 MCP 尚未由 Forgejo 主仓库统一维护；缺少原生 Merge Queue、Change-ID 级别 Stacked Diffs 及原生代码符号上下文索引。

### 2.4 Gogs

* **技术栈与许可证**：**Go** 单二进制，**MIT** 许可证（[Gogs Docs](https://gogs.io/getting-started/introduction)），支持纯 Go SQLite 免 CGO（v0.14+）、PostgreSQL、MySQL。2025–2026 维持低频安全维护（最新至 **v0.14.4** 线）。
* **资源开销**：极低（**2 核 / 512 MB RAM**），运维极简。
* **VCS / CI / AI 就绪度**：仅提供基础分支与简单 PR，**无内置 CI/CD**、无 AGit、无 Merge Queue、无原生 MCP 或现代 Agent 身份/审计机制。
* **痛点总结**：除了功能高度简陋外，2025–2026 年安全形势严峻——先后曝出被列入 CISA KEV 的路径遍历 `CVE-2025-8110`，以及 2026 年初至年底涵盖多类风险的高危漏洞：Git LFS 跨仓库对象覆盖与供应链完整性缺失 **`CVE-2026-25921`**（Critical，CVSS ~9.3，0.14.2 修复，[NVD CVE-2026-25921](https://nvd.nist.gov/vuln/detail/CVE-2026-25921)）、Release Tag 删除时的 Git 选项注入 **`CVE-2026-26194`**（High，CVSS ~7.3，0.14.2 修复，[NVD CVE-2026-26194](https://nvd.nist.gov/vuln/detail/CVE-2026-26194)）、`git rebase --exec` 参数注入 **RCE `CVE-2026-52806`**（Critical，CVSS 9.9，0.14.3 修复，[Gogs GHSA-cj4v-437j-jq4c](https://github.com/gogs/gogs/security/advisories/GHSA-cj4v-437j-jq4c) / [Rapid7 分析](https://www.rapid7.com/blog/post/ve-authenticated-rce-via-argument-injection-gogs-unfixed/)）、反向代理鉴权绕过 **`CVE-2026-25119`**（High，0.14.3 修复），以及导致 `RevParse` 错误日志泄露服务端内部路径的中危漏洞 **`CVE-2026-84362`**（Medium，CVSS 4.3，0.14.4-rc.1 修复，[OpenCVE CVE-2026-84362](https://app.opencve.io/cve/CVE-2026-84362) / [Tenable 401606](https://www.tenable.com/plugins/cloud-security/401606)）。不推荐作为现代 AI 研发基础设施底座。

### 2.5 OneDev

* **技术栈与许可证**：一体化 **Java / JVM**（Apache Wicket 前端 + Lucene 代码索引），2026 年改用 MIT 协议的 Rust 原生服务包装器。采用温和 **Open-Core**：社区版遵循 **MIT**（除 EE 模块代码外全开源）（[OneDev License](https://onedev.io/license-agreement)），企业版（EE）定价 **$6/人/月**（[OneDev Pricing](https://onedev.io/pricing)）。2025–2026 演进极为活跃，已迭代至 **v17.x**（[OneDev Releases](https://github.com/theonedev/onedev/releases)）。
* **资源开销**：虽属单体一站式安装（运维远简于 GitLab），但 JVM 底座加上内置代码索引与并发构建，小规模实例推荐 **至少 2 GB RAM**（1 GB 极限需手动调整 `wrapper.conf`），团队生产环境推荐 **4–8 GB+ RAM**，支持在服务端配置 Executor 内存配额与排队防 OOM。
* **VCS 与协作模型**：内置标准 Git PR、看板与跨语言**语义符号检索及 Diff 内联符号跳转/大纲视图**。未原生提供 Gerrit 式 `Change-Id` 或 `jj` 原生适配，大型企业级 Merge Queue 与原生 Stacked Diffs 支持情况**待核实**。
* **CI/CD 与沙箱**：原生内建可编程/可视化 CI/CD 引擎，内置覆盖率与漏洞注释；**OneDev 17** 正式引入容器及 **Docker Sandboxes**（为工作区与 CI/CD 提供具备独立内核、独立 Docker Daemon 与存储边界的专用 microVM 隔离，支持运行完整 Docker Compose 栈；在远程 Agent 主机分布运行沙箱、高可用与合规审计属 EE 付费能力）（[OneDev 17 Sandboxes](https://onedev.io/blogs/onedev-17-sandboxes)）。
* **AI / Agent 就绪度**：**开源自部署 Forge 中 AI 原生程度最高**：
  * **服务端与 CLI 双轨演进**：OneDev **v13.0+** 在服务端原生内嵌 **MCP Server**；配套专为编码智能体设计的 **`tod` CLI**（[`theonedev/tod`](https://github.com/theonedev/tod)，自 OneDev **v15.1+** 原生支持）早期亦曾包含 MCP Server 结构，后续在工作流实践中转向更精简高效的 CLI 命令 + `SKILL.md` 伴生 Agent 技能模式（[OneDev AI Docs](https://docs.onedev.io/category/ai)；[Working with TOD and Skills](https://docs.onedev.io/tutorials/ai/working-with-tod-and-skills)）；
  * **v16/v17** 引入 **AI Teammates（AI 团队成员）**：将 AI 视为平台一等公民，支持直接把 Issue 指派给 AI 用户，由其拉起隔离工作区、开分支写代码、提 PR、自动修复 CI 报错、处理 Review 评论乃至自动解决合并冲突（[OneDev Pricing](https://onedev.io/pricing)）；核心 MCP 与 AI Teammates 能力已开放于 MIT 社区版中。
* **痛点总结**：JVM 内存起步线显著高于 Go Forge；高可用（HA）、企业级审计及远程 Sandbox 执行节点受制于 EE 付费；社区插件与周边生态体量不及 GitLab/Gitea；缺乏围绕 `jj` 或 Stacked Diffs 的深度 VCS 革新。

### 2.6 Gerrit Code Review

* **技术栈与许可证**：Java Servlet + JGit + NoteDb（可选 Elasticsearch），**Apache 2.0** 纯开源。2024–2026 持续发布 **v3.11 / v3.12 / v3.13**（支持 Java 21、优化 JGit 并行位图检索、新增 OAuth Bearer 鉴权并废弃明文 HTTP 密码）（[Gerrit Releases](https://www.gerritcodereview.com/releases-readme.html)）。
* **资源开销**：因 Git 传输与 Pack 缓存全在 JVM 内处理，内存要求高：小团队（~10 万次 fetch/日）最低 **8 GB RAM（4 GB Heap）**，中等团队 **16 GB RAM**，大型企业（AOSP 量级）需 **32 GB+ RAM**。
* **VCS 与协作模型**：**Change-based（基于单 Commit / Patchset）的行业标杆**：天然支持通过父子提交关系与 Topic 构建 **Stacked Changes**，每轮 Amend 自动形成 Patchset 供精确 Interdiff；配合 **Submit Requirements** 与外部 **Zuul** 可构建严格串行测试验证合并队列。**对 Jujutsu (`jj`) 兼容度最优**：`jj` 内置 **`jj gerrit upload`**，与 Gerrit 的 `Change-Id` 模型无缝对应（[jj Gerrit Docs](https://docs.jj-vcs.dev/latest/gerrit/)）。
* **CI/CD 与沙箱**：无内置执行器，通过流式事件对接 Jenkins 或 Zuul 进行投票验证。
* **AI / Agent 就绪度**：官方仓库生态提供 **`ai-code-review` 插件**（原 `chatgpt-code-review-gerrit-plugin`，支持 OpenAI 与 Ollama 本地模型 BYO-LLM 进行 Patchset 评审及 `/review` 对话）（[Gerrit AI Code Review Plugin](https://gerrit.googlesource.com/plugins/ai-code-review/+/3c578d660f5da15bba0308869d562f41d12684d9/README.md)），以及官方组织仓库下的 **`GerritCodeReview/gerrit-mcp-server`**（Python 实现）（[gerrit-mcp-server](https://github.com/GerritCodeReview/gerrit-mcp-server/blob/master/requirements.txt)）。支持 Non-Interactive User + Token 鉴权。
* **痛点总结**：基于 `refs/for/*`、`Change-Id` trailer 与“一提交一评审”的机制对传统 GitHub 习惯开发者及通用 LLM Agent 均极其反直觉（Agent 若未配置专用 Skill 或 `jj`，极易破坏 Change-Id 或误开多分支）；无原生容器沙箱；JVM 内存重。

### 2.7 SourceHut (`sr.ht`)

* **技术栈与许可证**：高度解耦的微服务体系（`git.sr.ht`、`lists.sr.ht`、`builds.sr.ht`、`todo.sr.ht`、`meta.sr.ht` 等），采用 **Python (Flask) + Go + Lua + PostgreSQL**；严格遵循 **AGPLv3**（部分辅库为 BSD/MIT）（[SourceHut](https://sourcehut.org/)）。
* **资源开销**：Web 应用端极省内存（零重型客户端 JS，**1–4 GB RAM** 可承接常规服务），但自部署全套微服务与 KVM 构建农场需维护硬件虚拟化（`/dev/kvm`）、tap 网络与 qcow2 镜像，运维复杂度偏高。
* **VCS 与协作模型**：完全放弃 Web PR，采用传统邮件列表 + `git send-email` 补丁系列，天然具备严谨的 `[PATCH 1/N]` 栈式补丁与版本迭代语义，但无 Merge Queue 与原生 `jj` 集成。
* **CI/CD 与沙箱**：**`builds.sr.ht` 堪称强沙箱典范**——每次构建任务（`.build.yml`）均动态拉起独立 **QEMU/KVM 临时虚拟机**，支持多 Linux 发行版、BSD 乃至 Plan 9，并允许构建失败后通过 SSH 直连故障 VM 进行现场调试（[SourceHut](https://sourcehut.org/)）。
* **AI / Agent 就绪度**：虽具备清晰 GraphQL API 与无 JS 纯文本结构，但平台于 **2026 年 8 月 27 日正式更新服务条款（ToS），明确禁止生成式 AI 与自动化“Vibe Coding”工作流**（抵制算力消耗与 AI 爬虫，不提供官方 MCP 或 LLM 集成）（[SourceHut ToS Changes and LLMs](https://sourcehut.org/blog/2026-08-27-tos-changes-and-llms/)）。
* **痛点总结**：与现代 AI 开发范式形成路线与价值观的根本对立；邮件补丁协作模型难以直接融入当前主流 AI Agent 工具链；全栈自部署构建服务运维负担重。

### 2.8 Phorge（Phabricator 社区继承分叉）

* **技术栈与许可证**：传统 LAMP 单体（**PHP 8.x，已支持 PHP 8.4** + MySQL/MariaDB + `phd` 后台 Daemon），**Apache 2.0** 纯开源（[Phorge](https://www.phorge.it/)）。2021 年 Phabricator 停止开发后由社区在 [`we.phorge.it`](https://we.phorge.it/) 持续维护并保持周/月级迭代（[Phorge Changelog](https://we.phorge.it/w/changelog/)）。
* **资源开销**：中重型传统 PHP 单体，社区建议生产环境 **至少 8 GB RAM + SSD** 以稳定运行 Web 池、MySQL 与仓库解析 Daemon。
* **VCS / CI / AI 就绪度**：拥有业界典范级的 **Differential + `arc diff` Stacked Diffs** 工作流、**Herald** 规则自动化引擎与 **Conduit** RPC/JSON API；**Harbormaster** 仅负责触发与汇总外部 CI，无内置沙箱。无原生 Merge Queue、`jj` 支持度依赖外部实验脚本，**无官方 MCP、无原生 AI Review 与 Agent 审计体系**。
* **痛点总结**：PHP + MySQL 架构在现代云原生与 AI 工具生态中较边缘，缺乏社区 MCP Server 建设与容器/microVM 沙箱原语。

### 2.9 GitBucket

* **技术栈与许可证**：**Scala / JVM**（Jetty + JGit + H2 v2/PG/MySQL），**Apache 2.0** 纯开源，单 WAR/JAR 文件极易部署，支持插件热插拔（[GitBucket](https://github.com/gitbucket/gitbucket)）。2025–2026 更新至 **v4.43–v4.48**（H2 v2 升级、增强分支保护与 PR Revert）（[GitBucket Changelog](https://github.com/gitbucket/gitbucket/blob/master/CHANGELOG.md)）。
* **资源开销**：建议 **4 GB+ RAM / 2–4 vCPU**。
* **VCS / CI / AI 就绪度**：高度仿照 GitHub 的传统分支 PR 界面与基础 REST API；无 Stacked Diffs、无 Merge Queue、无原生 `jj` 适配；CI 依赖 `gitbucket-ci-plugin` 或 Jenkins Webhook；无官方 MCP 或 AI 能力。
* **痛点总结**：停留在经典轻量“GitHub 克隆”阶段，在并发控制、强沙箱、代码语义与 Agent 协议层全面缺失。

---

## 三、新兴 / 下一代 / 去中心化 / VCS 生态项目（2024–2026）

### 3.1 Radicle（Heartwood P2P 代码协作网络）

* **架构、许可与版本动态**：基于 **Rust** 构建的去中心化点对点（P2P）协作栈（Heartwood 协议），**MIT / Apache 2.0 双许可**（[Radicle Heartwood](https://github.com/radicle-dev/heartwood)）。2025–2026 持续发布 **v1.4.0 ("Lily")、v1.5.0 ("Hibiscus")、v1.6.0 至 v1.10.x**，补齐了 Windows 节点、Canonical Refs 与工作树兼容等能力（[Radworks Q3 2025 Update](https://community.radworks.org/t/radicle-org-q3-2025-update/3686)；[Radicle Latest Releases](https://files.radicle.dev/releases/latest/)；[FOSDEM 2026 Radicle](https://archive.fosdem.org/2026/schedule/event/TMQZTP-radicle/)）。无需中心数据库或单点服务器，所有 Issue、Patch（等价 PR）与评论均作为 **COBs（Collaborative Objects）** 写入密码学签名的 Git 对象通过 Gossip 同步，可搭配 `radicle-httpd` 提供 Web 浏览。
* **资源与协作模型**：Rust 本地节点极为轻量（大规模公共 Seed 节点内存基线因仓库量差异较大，官方定量数据**待核实**）。采用多委托人阈值法定人数机制合并 Patch，天然无中心化 Merge Queue 与原生 Stacked Diffs；与 `jj` 仅存在底层 Git 仓库互操作潜力，尚非原生 Change-ID 协议。
* **CI 与 AI 就绪度**：通过 **`radicle-ci-broker`** 监听节点事件并由适配器路由至本地或外部 CI，配套 `rad-ci` 支持本地预验证。社区已构建 **`radicle-mcp`**（如 [`fovi-llc/radicle-mcp`](https://github.com/fovi-llc/radicle-mcp)），支持 Agent 执行 `rad_init`/`rad_push`/Issue/Patch 管理及 GitHub 双向同步。尤其值得关注的是，Radicle 原生基于 Ed25519/DID 密钥的密码学署名模型天生适合为每个 Agent 建立不可伪造的提交与审查溯源。
* **痛点总结**：Gossip 最终一致性模型在高并发多 Agent 争抢更新时存在同步延迟；缺乏统一 Merge Queue、Web 级企业 SSO/合规审计与开箱即用沙箱。

### 3.2 Tangled（基于 ATProto 的联邦化 Git Forge）

* **架构、许可与版本动态**：2025 年初起步、2025–2026 快速崛起（如 Gleam 等开源项目迁入）的新一代去中心化社交型 Git Forge（[Tangled](https://tangled.org/)）。核心仓库 [`tangled.org/tangled.org/core`](https://tangled.org/tangled.org/core) 主要采用 **MIT** 许可证（品牌/Logo 受独立条款约束），主语言为 **Go**。其核心创新在于彻底拆解单体 Forge：
  * **身份与社交状态**：依托 **AT Protocol (ATProto)** PDS，开发者与 Agent 拥有可跨站携带的 DID 身份，Issue、PR、Star 与评论均为链式可验证 JSON 记录；
  * **仓储层 (`knot`)**：轻量无头 Git 服务端，可随意自部署于个人主机或树莓派；
  * **索引层 (`bobbin`)**：提供全网只读与检索接口（`api.tangled.org`）。
  * *注：官方暂未公布高并发生产集群定量 RAM/CPU 标定表，相关资源开销基线标注为 **「待核实」**。*
* **VCS、Stacked PRs 与 `jj` 原生探索**：**Tangled 是当前新兴 Forge 中最契合下一代 VCS 工作流的先驱之一**。平台明确以 **Stacked PRs** 为一等公民，并原生识别 **Jujutsu (`jj`) `change-id`**，从而支持在多轮代码变更（`split`、`squash`、重排）后依然精准渲染每次迭代间的 **Interdiff**（[Tangled Stacking Blog](https://tangled.org/blog/stacking/)）。企业级 Merge Queue 尚无成熟落地报道（**待核实/暂缺**）。
* **CI/CD 与沙箱**：内置 **`spindle`** CI Runner，直接利用 **QEMU MicroVMs**（移除传统 BIOS/PCI 硬件模拟以实现极速启动，跑 NixOS/Alpine 镜像并支持容器服务编排与缓存）执行高度隔离且可复现的验证（[Tangled Spindle MicroVM](https://tangled.org/blog/spindle-microvm/)）。
* **AI / Agent 就绪度**：社区已推出 [`tangled-mcp`](https://github.com/zzstoatzz/tangled-mcp)，结合 ATProto XRPC 结构化 JSON 数据模型，Agent 可用独立 DID 账号以原生方式提交与评审。
* **痛点总结**：项目仍处高速演化早期，重度依赖 ATProto 生态与 Nix 工具链，内网完全离线私有化全栈（PDS + AppView + Knot + Spindle）的文档与企业合规能力尚不成熟。

### 3.3 Soft Serve（Charmbracelet）

* **核心事实与最新状态**：由 Charmbracelet 以 **Go** 编写的 **MIT** 开源 SSH TUI Git 服务器，以终端内精致的 Bubble Tea 交互界面与单二进制 + SQLite 架构闻名，版本演进至 `v0.12` 线。**关键变更：Charmbracelet 已于 2026 年 10 月 26 日正式宣布将 [`charmbracelet/soft-serve`](https://github.com/charmbracelet/soft-serve) 归档（Read-only Archived）并停止官方维护与安全补丁。**
* **评估结论**：本身不包含 PR 评审、CI/CD、Merge Queue、Stacked Diffs 或 MCP 能力，加之官方已停止维护，仅适合作为历史参考或极简纯 Git 只读仓库备用。

### 3.4 Jujutsu (`jj`) 相关的 Forge 互操作与工作流探索

* **核心机制（2025–2026）**：由前 Google 工程师 Martin von Zweigbergk 发起的 **Rust** 编写、**Apache 2.0** 开源 VCS（[`jj-vcs/jj`](https://github.com/jj-vcs/jj)），截至 2026 年底已推进至 **v0.45+ / 0.48** 线。其核心范式重构在于：**Co-located Git 存储**（`.jj` 与 `.git` 共存，可无感混用 Git 工具）、**消灭 Staging Area**、**全操作不可变审计与任意回滚（`jj op log`）**、**以稳定的 `Change-Id` 替代易变的 Commit SHA 并支持匿名分支**，以及革命性的 **一等公民冲突对象（First-Class Conflicts）**（允许冲突暂时保存在 Commit 内而不中断 rebase、merge 或并发作业，待后续或下游集中解决）（[jj Conflicts Docs](https://docs.jj-vcs.dev/latest/conflicts/)）。
* **Forge 兼容现状与摩擦**：
  * **第一梯队契合**：**Gerrit**（`jj` 官方内置 `jj gerrit upload`，稳定 `Change-Id` 与 Patchset 完美映射）（[jj Gerrit Docs](https://docs.jj-vcs.dev/latest/gerrit/)）与 **Tangled**（服务端原生支持 `jj` `change-id` 与 Stacked PR Interdiff）。
  * **主流 Forge 适配桥接**：面对 GitHub/GitLab/Forgejo/Gitea，官方路线图规划了通用 `jj <forge> submit` 抽象（[jj Roadmap](https://docs.jj-vcs.dev/v0.21.0/roadmap/)），目前主要靠 `jj git push` 自动同步书签（Bookmarks）为远程分支，或借助社区 Stacked PR 编排工具（如支持 GitHub/GitLab/Forgejo 的 [`jjpr`](https://github.com/michaeldhopkins/jjpr) 与 `jj-spr`）及针对 Forgejo 的 **AGit-Flow** 探索（`jj-agit-upload` 讨论，见 [jj Discussion #9344](https://github.com/jj-vcs/jj/discussions/9344)）。此外，部分 Forge 的 SHA-256 仓库支持等边缘特性仍在兼容补齐中。
* **AI 工作流启示**：在多 Agent 本地并行修改同一代码库时，`jj workspace add` 配合“一等公民冲突不中断执行”特性，比原生 `git worktree` + 频繁变基报错中断对 Agent 鲁棒得多；但一旦推送至传统 Git Forge，服务端普遍丢弃 `Change-Id` 与 `op log`，迫使栈式工作流退化为“多分支 + Force-Push 丢失历史 Interdiff”的割裂体验。

### 3.5 GitButler

* **定位、技术栈与许可证**：**Rust + Tauri/Svelte** 构建的现代 Git 客户端与多 Agent 本地工作区编排工具（**定位是本地客户端与 CLI + 可选商业云，而非自部署服务端 Forge**）。客户端采用 **Functional Source License (`FSL-1.1-MIT`)**（禁止用于商业竞品托管，**每个版本发布满 2 年后自动转为 MIT**）（[GitButler Fair Source](https://blog.gitbutler.com/gitbutler-is-now-fair-source)）。
* **VCS 与 AI Agent 编排核心能力（2025–2026）**：引入 **Virtual Branches（虚拟分支）** 与 **Stacked Branches**，允许在同一个工作目录下无须 `git checkout` 或 `stash` 同时并发维护多条独立逻辑分支，配合行级 `absorb` 与安全网 `oplog`。在 AI 方面推出：
  * **`but` CLI 与原生 `but mcp` Server**（支持如 `claude mcp add gitbutler but mcp` 一键挂载到 Claude Code / VS Code）（[GitButler MCP](https://blog.gitbutler.com/using-gb-mcp)）；
  * **`but agent setup` 与生命周期 Hooks / Skills**：为 Claude Code、Cursor 等配置钩子，令多个并行的 Coding Agent 会话直接向 GitButler 注册状态并自动将各自的编辑精确分拣提交到对应虚拟分支，避免 Agent 互相污染工作区或搞乱 Git 历史（[GitButler AI Agents Docs](https://docs.gitbutler.com/ai-agents/getting-started)）。
* **痛点与边界**：GitButler 极好地修补了本地多 Agent 并发的“最后一公里”，但它**不能替代企业级自部署服务端**——代码推送上云或内网 Forge 后，仍面临远程 Review、Merge Queue、沙箱CI 与合规审计缺失的瓶颈。

---

## 四、自部署 AI 研发常用开源配套层评估（2025–2026）

### 4.1 CI/CD 与可编程隔离沙箱层

1. **Woodpecker CI（Go，Apache 2.0）**：起源于 Drone 的纯开源轻量化 CI，至 2026 年底已演进至 **v3.x（3.20/3.21+）**（[Woodpecker Blog](https://woodpecker-ci.org/blog)；[Woodpecker 3.20 Docs](https://woodpecker-ci.org/docs/3.20/administration/general)）。v3 重点强化了默认 Rootless 容器运行、PR 细粒度审批策略、用户自主注册 Agent 与服务端强制 Agent 标签，并有社区 **`woodpecker-mcp`**（[`j04n-f/woodpecker-mcp`](https://github.com/j04n-f/woodpecker-mcp)）让 LLM Agent 读取构建失败日志与重跑任务，是 Forgejo/Gitea 最成熟的开源独立 CI 伴侣。
2. **Forgejo Actions（Go，GPLv3+）**：提供与 GitHub Actions 高度兼容的声明式 YAML 生态，配合 Docker/Podman/LXC 执行器（[Forgejo Actions Reference](https://forgejo.org/docs/v15.0/user/actions/reference/)）。优点是零额外控制面部署成本，局限在于缺少面向 Agent 试错的强隔离微虚拟化与跨步增量 DAG 缓存编程模型。
3. **Dagger 与 `container-use`（Go + BuildKit，Apache 2.0）**：截至 2026 年底演进至 **v0.21.x 及 Dagger 1.0 Beta**（[Dagger Changelog](https://dagger.io/changelog/)）。Dagger 将 CI 从静态 YAML 升级为 Go/Python/TypeScript 可编程容器管道与 BuildKit DAG 缓存。2025–2026 年其战略切入 AI Agent 沙箱：自 **v0.19** 起原生引入 `LLM`、`Env.withWorkspace` 与 `LLM.withMCPServer` 原语（[Dagger 0.19](https://dagger.io/blog/dagger-0-19/)），并开源 **`dagger/container-use`**（[container-use](https://github.com/dagger/container-use)）——作为标准 MCP Server 运行，使 Agent 每次任务都获得一个完全隔离的容器沙箱并映射为独立 `container-use/<env>` Git 分支，操作全程可观测、可随时接入终端接管、且对人类主分支零污染，堪称当前开源自部署“Agent 验证沙箱层”的标杆参考实现。

### 4.2 代码上下文与检索索引层

1. **Sourcegraph（警示案例：闭源与产品收缩）**：曾是自部署代码搜索与符号导航的核心开源选择，但已于 **2023 年中放弃 Apache 2.0 许可**，并于 **2024 年 9 月 30 日正式归档公开主仓库、全面迁入私有 Monorepo**（仅保留历史归档 [`sourcegraph/sourcegraph-public-snapshot`](https://github.com/sourcegraph/sourcegraph-public-snapshot)）。其 AI 助手 **Cody** 亦停止了 Free/Pro 订阅并宣布将于 **2027 年 1 月 31 日到达 EOL**（相关 Agent 业务分拆为独立的 Amp）（[Sourcegraph Cody Review](https://www.promptquorum.com/power-local-llm/sourcegraph-cody-review)）。结论：Sourcegraph 整套平台已属纯商业闭源产品（年费约 $16,000 起），不再纳入开源自主可控栈。
2. **Zoekt（Go，Apache 2.0）**：原本独立诞生、现由 Sourcegraph 托管维护的 Trigram 倒排索引引擎仍**完整保持 Apache 2.0 开源**（[Zoekt](https://github.com/sourcegraph/zoekt)）。由于将索引分片直接内存映射，内存随代码总文本量线性扩张（小型库约 **2–4 GB RAM**，大型企业仓约 **8–32 GB+ RAM**，支持 Compound Shard 合并优化）。借助社区 **`mcp-zoekt`**（[`radiovisual/zoekt-mcp`](https://github.com/radiovisual/zoekt-mcp)），Agent 可毫秒级完成跨仓精确正则与符号定位，大幅缓解暴力读文件造成的 Context Bloat。
3. **Bloop 与 Vibe Kanban（Rust，Apache 2.0）**：曾经结合 Tree-sitter、正则与语义向量索引的开源代码搜索项目 **Bloop** 未能实现商业化自洽，其团队于 **2026 年 4 月正式宣布关闭公司与云端托管服务**；但旗下的多 Agent 并发任务看板 **Vibe Kanban** 随之以 **Apache 2.0 完全开源交由社区维护**（[Vibe Kanban Shutdown Blog](https://www.vibekanban.com/blog/shutdown)），继续在本地利用隔离 Git Worktree 编排并行 AI Coding Agents。原 Bloop 代码搜索本身已归档不再活跃演进。
4. **Repomix（TypeScript，MIT）**：截至 **2026 年 11 月更新至 v1.19.0**（[Repomix Releases](https://github.com/yamadashy/repomix/releases)）。利用 **Tree-sitter (`--compress`)** 剥离函数实现体仅保留声明骨架以大幅压缩 Token，并内置敏感凭据检测。现已内置升级至 MCP TypeScript SDK v2 的 **`--mcp --sandbox`** 服务模式（支持进度通知与中断取消）（[Repomix MCP Guide](https://repomix.com/guide/mcp-server)），是轻量级自部署工程中最易落地的单仓上下文打包 MCP 工具。

### 4.3 Forge MCP Server 矩阵与安全现状

* **主流 Forge MCP 对比**：
  * **GitLab 原生 MCP Server**（内置 `/api/v4/mcp`，Free 可用、19.5 GA）：架构最完备，采用浏览器 OAuth 2.0 Dynamic Client Registration + `mcp` 窄作用域与 Sessions 审计视图，能直接联动流水线排错，但高阶能力依赖 Duo（[GitLab MCP Server](https://docs.gitlab.com/user/model_context_protocol/mcp_server/)）。
  * **Gitea 官方 `gitea-mcp`**：官方组织维护（Go + 官方容器镜像），基于 PAT 与 `stdio`/SSE 通信，接口稳定且极易挂载（[gitea-mcp Releases](https://gitea.com/gitea/gitea-mcp/releases)）。
  * **Forgejo 社区 `forgejo-mcp`**：虽已可用并覆盖 Forgejo Actions，但属多个社区离散仓库实现（如 [`raohwork/forgejo-mcp`](https://github.com/raohwork/forgejo-mcp)），长期一致性与认证体系（如对接 v16 Authorized Integrations）仍待官方收口。
  * **长尾阵营**：OneDev（v13.0+ 服务端内嵌 MCP + v15.1+ `tod` CLI / `SKILL.md`）、Gerrit（`GerritCodeReview/gerrit-mcp-server`）、Radicle（`radicle-mcp`）、Tangled（`tangled-mcp`）均已有对应生态桥接。
* **安全与权限隐患**：2026 年行业安全追踪与云安全联盟（CSA）等评估指出，大量基于简单 PAT + `stdio`/SSE 运行的自建 MCP Server 与 AI 网关普遍暴露出**未鉴权本地端点、过宽用户级 Token 权限（缺少独立操作作用域与爆炸半径隔离）及间接 Prompt Injection 引发越权执行**的高发风险，亟须将身份鉴权与沙箱化验证从外挂 MCP 收口至平台内核。

---

## 五、在现代 AI 开发流程中的共性结构性缺陷与研判

综合上述 14 个平台/VCS 项目与配套生态的 2025–2026 实证调研，当前开源自部署代码托管体系在应对 AI-Native 软件工程时呈现出四大结构性断层：

1. **「开源光谱撕裂」与全栈自包含缺失**：
   * 轻量纯开源派（Forgejo、Woodpecker、Gitea 开源核）部署成本低，但缺乏语义代码图谱（需外拼 Zoekt/Repomix）、缺乏原生强沙箱（需外拼 Dagger/QEMU）且缺失 Merge Queue；
   * 能力全栈派（GitLab EE、OneDev EE、曾经的 Sourcegraph）却普遍走向 **Open-Core 付费墙或彻底闭源**，导致团队在最关键的并发队列（Merge Trains）、独立安全审计、远程沙箱隔离与 BYO-LLM 网关处遭遇商业锁定；
   * **极少数理念先锋**如 SourceHut 虽有顶级的 `builds.sr.ht` QEMU VM 强沙箱，却在政策上明令封杀生成式 AI。
2. **「人机身份同权」与爆炸半径失控**：除 GitLab 18.10+ 下放 Free 的有限 Service Accounts、OneDev v16/17 的 AI Teammates 以及 Radicle/Tangled 基于 DID/公钥的密码学身份外，绝大多数传统自部署 Forge 仍迫使 AI Agent 借用人类开发者的高权限 PAT。平台无法原生地对 Agent 区分“只读推理 / 提交候选 Patch / 触发可信构建 / 合并主干”的能力边界，也无法原生关联“Spec → Prompt → Agent 轨迹（Trajectory）→ 验证证据”。
3. **「传统分支 PR 模型」与多 Agent 高并发及下一代 VCS 严重错配**：多 Agent 并发写代码天然催生大量高频率微小更改、反复试错重排与依赖栈。`jj` 的稳定 `Change-Id` 与一等公民冲突、GitButler 的虚拟分支与 `oplog` 已在本地侧证明了有效性，但服务端仅 **Gerrit**（偏重难用）与早期先锋 **Tangled** 能理解此类语义；主流自部署 Forge（Gitea/Forgejo/GitLab CE）在缺乏原生 Merge Queue 与 Change-ID Interdiff 的状态下，正迅速演变为多 Agent 吞吐量的审查与合并冲突瓶颈。
4. **「重构建轻验证」的 CI 范式落后于 Agent 瞬态沙箱需求**：传统 Forge 仍围绕“Push 后触发缓慢流水线”设计，缺乏类似 **Dagger `container-use`** 或 **Tangled `spindle` QEMU MicroVM** 那样在秒级拉起、绑定独立分支/工作区、内置数据库与测试服务的**Agent 专用验证沙箱**；若无沙箱内不可篡改的验证证据（Test/Lint/Trace Attestation），人类评审面对海量 AI PR 将彻底失去审核抓手。

---

## 六、待核实事项与不确定性清单

为保证技术决策严谨性，以下调研点在当前公开文档中缺乏第一方精确数据或存在版本边界不明确，特标注如下：
1. **GitLab 纯开源 `gitlab-ce` 源码包 vs 无 License `gitlab-ee` 包在 19.x MCP/Service Accounts 的细微差异**：官方文档（`docs.gitlab.com`）已明确 Free 层级包含 MCP Server（19.2+）与 Service Accounts（18.10+），但官方默认推荐下载 EE 包运行 Free 层；纯 `gitlab-ce` 独立编译包是否在所有小版本中同步包含 `/api/v4/mcp` 全套工具路由，**待核实**。
2. **OneDev 原生对企业级 Merge Queue 与大型仓库 Stacked Diffs 的原生程度**：已确认 OneDev 具备 AI Teammates、符号跳转、MCP Server 与 EE 远程 Sandbox，但其在高并发多 PR 合并队列序列化（Merge Queue）与 `jj` 栈式互操作方面尚无公开对标基准，**待核实**。
3. **Tangled (`knot` / `spindle` / `bobbin`) 与 Radicle 大规模私有化资源开销**：两者官方目前均未发布类似 GitLab 500/1000 用户规模的量化 RAM/CPU 压力测试基线，特别是 Tangled `spindle` 并发运行多个 QEMU MicroVM 及自建完整 ATProto PDS+AppView 私有化集群的资源开销与高并发 Merge Queue 路线图，**待核实**。
4. **极狐 GitLab（JiHu）与上游 GitLab 19.x 的精确同步滞后窗口及 CodeRider 2.0 授权细则**：公开资料证实其涵盖社区基础版与商业版及 CodeRider 2.0 私有化 MCP 能力，但具体内部版本对齐延迟与独立许可条款明细需向极狐商务/技术手册进一步核对，**待核实**。
