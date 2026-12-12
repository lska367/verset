# 面向现代 AI 开发流程的开源代码托管平台初期方案

> **正式定名声明**：本项目已正式定名为 **`Verset`**（Apache-2.0 开源协议，Go 模块路径默认 `github.com/verset-dev/verset`）。  
> **文档性质**：初期产品与系统架构方案（Initial Architectural Blueprint）  
> **基准依据**：三份已完成交叉核验的 2025–2026 一手调研基线（[开源自部署平台调研](file:///home/lskam/work/new-Git/docs/research/01-self-hosted-platforms.md)、[线上云端与 AI 平台调研](file:///home/lskam/work/new-Git/docs/research/02-hosted-platforms.md)、[AI 开发流程痛点与开源技术基座分析](file:///home/lskam/work/new-Git/docs/research/03-ai-workflow-gaps.md)）及 `#14` 审计约束  
> **核心约束**：严格区分已核验事实与“待核实”边界；严守 Permissive（Apache-2.0 / MIT）与强传染/Fair Source 协议（GPLv3+ / AGPL-3.0 / FSL-1.1-MIT）的隔离红线；Phase 1 MVP 坚持小团队可交付的克制闭环。

---

## 1. 执行摘要 (Executive Summary)

2025–2026 年，AI 软件工程的决定性拐点已经越过“编辑器内联补全”，全面进入**“多 Agent 并发 + 云端/本地异步代理闭环（Issue/Spec -> Sandbox -> Change）”**阶段。代码生成的边际成本趋近于零，工程系统真正的瓶颈已彻底转移至**变更意图理解、高吞吐审查、多路并发合并、沙箱快验证成本以及 Agent 权限与来源审计**。

然而，无论是轻量自部署 Forge（Gitea/Forgejo）、重型企业套件（GitLab CE/EE），还是国际/国内云端平台与外围 AI 工具，均未能原生解决上述矛盾：自部署生态陷入“16 GB 重型付费墙 vs 百 MB 功能真空”的两极撕裂；主流平台围绕“人类手写代码 + 单分支静态行级 Diff + Push 后慢速 CI”设计，在 10x–100x 的 AI 提交并发下频繁出现审查崩塌、Merge Queue 重试震荡、CI 账单反超 AI 订阅以及 MCP 越权泄密；而外围 AI 平台（Copilot Workspace、Google Jules、Graphite、Cursor/Grok Build 等）则在 2025–2026 年爆发剧烈并购、停服与闭源/涨价潮，证明“依附于传统 Git 模型的外挂补丁”无法根治底层原语缺失。

**一句话差异化定位**：
> 本项目不是“又一个在传统 PR 旁挂接聊天框或 AI 按钮的 Gitea/GitLab”，而是一个**以「意图规格（Intent/Spec）— 稳定变更栈（Change Stack）— 代理轨迹（Trajectory）— 可复现验证证据（Verification Bundle）」四元一体为原生核心原语，在轻量化单一控制面自部署底座上内建 Jujutsu (`jj`) 兼容并发模型、增量代码图谱上下文（MCP）与快启动硬件隔离沙箱闭环的 Apache-2.0 开源 AI-Native 软件工程协作平台**。

为避免“从零重写一切导致交付失控”，本方案建议采用**「克制的轻量内核从零自研 + 上游 Forge 双向镜像桥接」**路线：Phase 1（v0.1）以设计目标 <512 MB 冷启的轻量控制面（单一控制面静态二进制 + 内置 `git`/`jj` 工具链镜像）优先交付 `Change Stack + Intent/Plan 审批 + Trajectory 关联 + 受控 MCP + 适配器式验证证据卡` 的最小闭环（数据层预留多候选关联，并在 v0.1.5/Phase 2 补齐 Best-of-N 比选 UI 与 AST 语义 Diff），同时通过标准 Git 协议与镜像桥接零成本共存于现有 GitHub/GitLab/Forgejo 仓库，再于 Phase 2–3 演进出硬件级 MicroVM 沙箱、SCIP/Zoekt 全仓图谱、栈感知并行合并引擎与企业级多租户治理能力。

---

## 2. 现有方案全景对比与汇总 (Comprehensive Landscape Comparison)

### 2.1 全景横向对比矩阵

> 注：表格基于截至 2026 年底核验的一手数据整理；凡公开文档缺少第一方定量标定或版本边界尚不明确之处，均显式标注 **「待核实」**，不作外推假设。

| 阵营 | 平台 / 工具 | 部署成本与资源开销 / 定价 | 开源协议 / 付费墙情况 | 分支 / 堆叠 / 队列与 `jj` 模型 | AI / Agent / MCP 原生度与身份审计 | 沙箱验证与隔离机制 | 代码上下文能力 | 适用场景与核心短板 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **自部署** | **GitLab CE / EE**（含极狐） | 重型多组件栈；现行单节点基线 **8 vCPU / 16 GB RAM**（最低 **8 GB RAM**，旧 4 GB 仅历史参考）；EE 含商业订阅 | CE 核心 **MIT**，EE 含专有模块；**强 Open-Core**（Merge Trains、Duo、BYO-LLM 锁在付费层） | MR 模型；Merge Trains 属 EE；`glab stack` + 栈式 MR 导航（上限 20）；`jj` 仅 Git 兼容 | 原生 `/api/v4/mcp`（19.2 下放 Free，19.5 GA，`gitlab-ce` 纯源码包差异**待核实**）；Service Accounts 下放 Free（限 100）；极狐商业配套 CodeRider 2.0（同步滞后**待核实**） | GitLab CI Runner（Docker/K8s/VM）；无原生毫秒级 microVM 沙箱 | 高阶上下文/Review 依赖 Duo 或 CodeRider 付费层 | **适用**：预算充足的中大型企业全套 DevSecOps。<br>**短板**：运维极重难弹性扩缩，高并发与核心 AI 锁在付费墙。 |
| **自部署** | **Gitea** | Go 单二进制；**1–2 vCPU / 512 MB–1 GB RAM**（数百并发 2–4 GB+） | **MIT** 核心 + **Gitea Enterprise** 商业闭源（SAML、组织审计日志、K8s 自动扩缩 Runner 等） | PR + 原生 AGit-Flow；**无原生 Merge Queue**（靠 `gitea-mq`）；无原生 Stacked Diffs | 官方 `gitea-mcp`（Go/Docker，`stdio`/SSE，PAT 鉴权）+ `gt` CLI；无第一方 AI Review/BYO-LLM；缺组织审计日志 | Gitea Actions + Runner 5.0.0（Docker/K8s Pod）；无 microVM | 无内置代码符号图谱或 Repo Map | **适用**：中小团队轻量自建标准 Git 托管。<br>**短板**：Open-Core 治理争议；缺原生 MQ 与语义索引。 |
| **自部署** | **Forgejo** | Go 单二进制（镜像 <200 MB）；**2 vCPU / 1–2 GB RAM**（同机跑 CI 建议 16 GB 或分离） | **GPLv3+**（v9.0 起；Swagger 保留 MIT）；**纯自由软件零付费墙**（Codeberg e.V. 治理） | PR + AGit-Flow + ActivityPub 联邦；**无原生 MQ**（外部 `gondolier.dev`）；`jj` 靠 `jjpr`/AGit 探索 | 社区 `forgejo-mcp`（多实现未收口）；v16.0 新增无长期密钥 **Authorized Integrations** + OIDC；不内置 LLM | Forgejo Actions + Runner（Docker / Podman / **LXC 系统容器**） | 无内置代码符号图谱或语义上下文 | **适用**：强调纯自由软件与低成本自部署团队。<br>**短板**：GPLv3+ 限制宽松生态直连；缺 MQ、Stacked Diffs 与沙箱。 |
| **自部署** | **OneDev** | JVM 一体化（+ MIT Rust 包装器）；最低 **2 GB RAM**，团队推荐 **4–8 GB+ RAM** | **MIT** 核心 + EE（**$6/人/月**：HA、合规审计、远程 Sandbox 执行节点） | PR + 符号跳转；原生 MQ、大型仓 Stacked Diffs 与 `jj` 基准**待核实** | **自部署最激进**：v13.0+ 服务端内嵌 MCP + v15.1+ `tod` CLI（演进为 CLI+`SKILL.md`）；v16/17 **AI Teammates**（MIT） | 内置 CI + **v17 Docker Sandboxes**（独立内核 microVM；远程主机属 EE） | **内置跨语言语义符号搜索**与 Diff 内联跳转（Lucene） | **适用**：单机一体化自部署兼 AI Teammate 尝鲜。<br>**短板**：JVM 内存门槛高于 Go；HA/远程沙箱受限于 EE；生态较小。 |
| **自部署** | **Gerrit** | Java + JGit；最低 **8 GB RAM**（4 GB Heap），中大型 **16–32 GB+ RAM** | **Apache-2.0** 纯开源（无官方付费墙） | **Change/Patchset 标杆**；原生 Stacked Changes + Zuul MQ；**`jj gerrit upload` 原生最佳契合** | `gerrit-mcp-server` + `ai-code-review` 插件（支持 OpenAI/Ollama BYO-LLM）；Non-Interactive User + OAuth Bearer | 无内置 CI/沙箱，流式事件外接 Jenkins / Zuul | 无内置代码图谱索引 | **适用**：AOSP/大型车载嵌入式强门禁团队。<br>**短板**：`refs/for/*` 对人类与通用 LLM Agent 门槛极高；JVM 沉重。 |
| **自部署** | **SourceHut (`sr.ht`)** | Python/Go/Lua 多微服务 + PG；Web 轻（1–4 GB RAM），KVM 构建农场运维极重 | **AGPLv3** 纯自由软件 | 邮件列表 + `git send-email` 栈式补丁序列；无 MQ/原生 `jj` | 提供 GraphQL API；**2026-08-27 ToS 显式禁止生成式 AI / Vibe Coding**，无 MCP | **`builds.sr.ht` QEMU/KVM 临时 VM**（支持多 OS 与失败后 SSH 调试） | 无（纯文本极简设计） | **适用**：极简自由软件与内核/系统开发。<br>**短板**：官方战略反 AI 且邮件工作流与现代 Agent 错位。 |
| **自部署** | **Phorge** | PHP 8.x + MySQL/MariaDB + `phd`；推荐 **8 GB RAM + SSD** | **Apache-2.0** 纯开源 | **Differential + `arc diff` 标杆 Stacked Diffs** + Herald；无原生 MQ | Conduit RPC API；无官方 MCP、无 AI Review 与 Agent 审计 | Harbormaster 仅调度外部 CI，无内置隔离沙箱 | 仅基础代码浏览/搜索 | **适用**：Phabricator 存量重度叠栈团队。<br>**短板**：PHP 栈边缘化，全面缺席 MCP/沙箱/Agent 生态。 |
| **自部署** | **Radicle** | Rust P2P 节点（`radicle-node`）；单机极轻，大规模 Seed 基线**待核实** | **MIT / Apache-2.0** 双许可 | Git + 签名 COBs（Issue/Patch）+ 多委托人法定人数；无 MQ/原生 Stacked | 社区 `radicle-mcp`；**Ed25519/DID 密码学署名**天然具备不可伪造溯源 | `radicle-ci-broker` 路由本地或外部 CI | 无内置符号图谱 | **适用**：抗审查、去中心化 P2P 协作。<br>**短板**：Gossip 同步延迟不适合高并发 Agent 争抢；缺企管 SSO/MQ。 |
| **自部署** | **Tangled** | Go + Nix + ATProto 拆解架构（`knot`/`spindle`/`bobbin`）；集群基线**待核实** | **MIT 核心**（品牌条款独立） | **原生 Stacked PRs + `jj` `change-id` 追踪 + Interdiff**；企业 MQ 能力**待核实/暂缺** | 社区 `tangled-mcp`；ATProto DID 跨站身份 + 签名 XRPC JSON 记录 | **`spindle` 使用 QEMU MicroVMs**（NixOS/Alpine 快启） | `bobbin` 提供全网索引（偏检索接口，非本地 SCIP） | **适用**：社交联邦化与 `jj` 先锋验证。<br>**短板**：早期生态（2025–2026 起步），重度依赖 ATProto 与 Nix，离线企业化弱。 |
| **海外云** | **GitHub** | AI Credits（$0.01/credit）：Free $0 / Pro $10 / Pro+ $39 / Max $100 / Ent $39/人；Actions 最高降价 39% | 闭源 SaaS（GHEC Data Residency / 滞后 GHES） | 原生 **Merge Queue**（私有仓仅限 GHEC）；Rulesets；**无原生 Stacked PR UI** | **Copilot Coding Agent** + **Agent HQ**（调度 Copilot/Claude/Codex）+ 官方 **MCP Server**；支持 BYOK | Actions 临时 Runner + Codespaces（$0.18/h 起） | Copilot Review 仓库检索；高级多仓理解闭源 | **适用**：国际主流公有云与混合开源协作。<br>**短板**：私有仓 MQ 锁在最高阶 GHEC；无原生 Stacked PR 与轨迹版本化。 |
| **海外云** | **GitLab.com** | GitLab Credits（$1/credit）：Premium $29/人/月（含 12 推广积分）、Ultimate（24 积分）；**Lite** Review $0.25/次（Standard 浮动） | 闭源 SaaS + **Self-Managed / Dedicated + Duo Self-Hosted** | 原生 **Merge Trains** + `glab stack` / 栈式 MR（上限 20） | **Duo Agent Platform** + **MCP Server**（OAuth2 工具级白名单）+ **Duo Self-Hosted**（接 GLM/Kimi/Bedrock） | CI/CD Runners（共享或自建） | 语义检索集成于 Duo 商业组件 | **适用**：需要完整 DevSecOps 与私有化 AI Gateway 的企业。<br>**短板**：Credits 用量浮动风险；自托管硬件/运维极重。 |
| **海外云** | **Bitbucket / Azure DevOps** | Bitbucket 涨价 ~10% + Rovo Credits；Azure Basic $6/人/月 + Azure AI Credits（$0.01/credit） | 闭源 SaaS（Bitbucket DC 获 2029 豁免但无 Rovo；Azure Server 无云 Agent） | Bitbucket **Merge Queues GA**；Azure **缺 MQ 与 Stacked PRs** | Bitbucket 用 Rovo Code Reviewer（联动 Jira）；Azure 接入 Copilot Coding Agent/Review；均支持 MCP | Pipelines 容器 Runner，无独立轻量云端编码沙箱 | Teamwork Graph（BB） / 跨仓检索（Copilot） | **适用**：深度绑定 Jira 或 Microsoft/Azure 存量体系。<br>**短板**：私有化缺失云端 AI 能力；均缺乏 Stacked PRs。 |
| **海外云** | **Codeberg / HF Hub** | Codeberg $0（仅 FOSS）；HF Enterprise **$500/人/月**，Xet $12–$18/TB/月 | Codeberg 纯开源运营；HF Hub 闭源（`xet-core` 开源） | 无 MQ 与 Stacked PRs；HF 针对模型/数据集免 Fork PR 优化 | Codeberg **ToS 禁止 AI 主导项目**；HF 提供官方 MCP Server | Codeberg 配额受限 Woodpecker/Actions；HF Spaces / HF Jobs | HF 侧重模型/论文/数据集检索 | **适用**：Codeberg 面向纯人工 FOSS；HF 面向 ML 资产与 **Xet 块去重存储**。<br>**短板**：均非通用高并发 AI 工程平台。 |
| **国内云** | **腾讯 CNB (`cnb.cool`)** | 社区免费额度高 + 按量（CPU **¥0.125/核时**、GPU **¥0.5/核时**、AI **¥0.05/credit**）；企业 VPC **¥1,024/人/年**（100 人起） | 闭源云服务（支持腾讯云专有 VPC 部署） | 保护分支 + `git:auto-merge`；**未公开原生 MQ 与 Stacked PRs** | **CodeBuddy NPC**（评论区并行闭环）+ **CNB MCP Server**；可接自有模型 | **“.cnb.yml 分支即环境”云原生开发**（秒级拉起隔离空间） | **CodeWiki**（向量 + ES + LLM 自动仓库知识库） | **适用**：国内需要秒级云开发空间与 VPC 私有化的团队。<br>**短板**：缺乏原生 Merge Queue 与 Stacked Diffs。 |
| **国内云** | **Gitee / 云效 Codeup / AtomGit** | Gitee SaaS ¥299–¥499/人/年；Codeup 基础 ¥0 / 高级 **¥618/人/年**（5 人起；通义灵码 Pro ¥59/月起、VPC **50 席起**）；AtomGit 开源免费 | 闭源 SaaS + 政企/信创私有化（Gitee Premium / 阿里云效专有云） | 均支持保护分支评审（Change Request / AGit-Flow）；**均缺原生 MQ 与 Stacked PRs** | `oschina/mcp-gitee`（远程端点）/ `alibabacloud-devops-mcp-server` + AI Review；AtomGit 标准 MCP 开放度**待核实** | Gitee Go / 流水线 Flow / 伙伴算力；缺独立轻量 microVM 池 | 各自 AI Review 内建上下文分析，不暴露通用 SCIP MCP | **适用**：国内信创合规、政企内网与阿里云/华为云生态。<br>**短板**：高并发队列与下一代 VCS 语义全面缺位。 |
| **AI 工具链** | **Graphite**（已被 Cursor/Grok Build 收购） | Hobby $0 / Starter ~$20–$25 / Team ~$40–$50/人/月 | 闭源 SaaS（2025-12 被 Cursor 收购，2026-11 Cursor 更名 **Grok Build**） | **行业标杆**：`gt stack` + **Stack-Aware Merge Queue**（推测执行 + 级联 Rebase） | 打通 Cursor Cloud Agents；AI Reviews 聚焦深层逻辑修复 | 依赖外部 GitHub Actions / Cloud Agents 沙箱 | 仅叠加层，依赖宿主与外部索引 | **适用**：GitHub 重度团队解决叠栈与队列拥堵。<br>**短板**：纯外挂 SaaS 无自托管，受收购方生态绑定。 |
| **AI 工具链** | **Greptile / CodeRabbit / Qodo (PR-Agent)** | Greptile 纯 Credit（$1/credit）；CodeRabbit $24–$72/人/月（自托管 **500+ 席位**）；PR-Agent 开源免费 | Greptile/CodeRabbit 闭源商业；**PR-Agent Apache-2.0/MIT 开源** | CodeRabbit 支持自动生成修复 Stacked PR；均无原生 MQ | CodeRabbit **双向 MCP**；Greptile 与 PR-Agent 原生支持 **BYO-LLM（Ollama/Bedrock）** | 临时隔离审查沙箱（Greptile 支持 **Air-gapped K8s/Docker**） | **Greptile 全仓代码图谱**（跨文件调用链分析标杆） | **适用**：补齐传统 Forge 跨仓深度 AI Review 短板。<br>**短板**：仅聚焦 Review 环节，不治理 VCS 并发与轨迹版本化。 |
| **AI 工具链** | **Codex Cloud / Claude Code / Devin / Factory** | 主力订阅 $20–$200/月（Codex Pro 至 $500；Claude Managed Agents 另加 **$0.08/活跃会话时**）；Factory Free 即 BYOK | Codex CLI（Apache-2.0）开源，云端多闭源；Factory Private 支持气隙 | 均依托 GitHub/GitLab PR；Max 级并发 10+ 云任务，无宿主 Forge 层 MQ | 原生消费 `AGENTS.md` / MCP；缺乏跨工具统一的 Forge 轨迹表 | **Codex 默认断网+白名单代理**；**Claude 凭证隔离代理**；Devin VPC Devbox；Factory 气隙 | 内建局部检索或 DeepWiki（Devin），缺少宿主统一索引 | **适用**：Issue-to-PR 后台编码与并行任务。<br>**短板**：Jules 2026-12-31 停服印证孤立云 Bot 难独立存活；易打爆宿主 CI 账单。 |
| **AI 工具链（开源底座）** | **`jj` / GitButler**（本地并发 VCS） | 本地 CLI/桌面端 $0（GitButler 可选云） | `jj` **Apache-2.0**；GitButler **FSL-1.1-MIT**（2 年后转 MIT） | **`jj` 稳定 `Change-Id` + 一等冲突 + `op log`**；GitButler 虚拟分支 + 叠栈 | GitButler 原生 `but mcp` + Agent Hooks；`jj` 仅原生契合 Gerrit/Tangled | 本地运行，依赖本地目录隔离或 `jj workspace` | 无（聚焦版本图与工作区隔离） | **适用**：本地多 Agent 并行防踩踏。<br>**短板**：非服务端 Forge，推向传统平台后即丧失核心语义。 |
| **AI 工具链（开源配套）** | **Dagger (`container-use`) / Zoekt / Repomix / Woodpecker** | 纯开源按宿主算力计费；Zoekt 常驻内存（小仓 2–4 GB、大仓 8–32 GB+） | Dagger / Zoekt / Woodpecker **Apache-2.0**；Repomix **MIT** | `container-use` 绑定独立隔离分支；Woodpecker v3 适配 Forgejo/Gitea | 原生提供 MCP Server（`container-use`、`mcp-zoekt`、Repomix `--mcp --sandbox`、Woodpecker MCP） | **Dagger** BuildKit DAG 隔离容器；Woodpecker Rootless 容器 | **Zoekt** Trigram 毫秒全文检索；**Repomix** Tree-sitter 上下文压缩 | **适用**：为自部署 Forge 拼装开源沙箱与上下文外挂。<br>**短板**：松散拼装缺乏统一身份策略、Stack 队列与四元版本化。 |

*(注：自部署阵营中，**Gogs** 因 2025–2026 频爆高危漏洞如 `CVE-2025-8110`、`CVE-2026-25921`、`CVE-2026-52806` CVSS 9.9 RCE 等且无 CI/MCP，**Soft Serve** 已于 2026-10-26 归档停维，**GitBucket** 停留在早期 GitHub 克隆阶段，三者均已退出现代 AI-Native 主选型序列。)*

### 2.2 分阵营关键洞察

1. **开源自部署阵营：「能力与轻量不可兼得」的许可证与架构两极化**
   - **体量与付费墙剪刀差**：Go 系平台（Forgejo/Gitea）凭借单二进制实现了 1–2 GB RAM 的极佳轻量化，但在微虚机沙箱、代码语义图谱、原生 Merge Queue 与 Agent 审计上几乎留白；GitLab CE 虽具备相对最全的 DevOps 表面积（且于 18.10–19.5 下放了 Service Accounts 与 `/api/v4/mcp` 至 Free 层），但单节点生产基线高达 8 vCPU / 16 GB RAM（最低 8 GB），且高并发所必需的 Merge Trains 与核心 AI（Duo / Self-Hosted BYO-LLM）全部锁死在 EE 付费墙内。
   - **路线探索者的各自边界**：**OneDev** 率先在 MIT 核心内走通了内嵌 MCP Server、`tod` CLI 与 AI Teammates，**Tangled** 在 Go + ATProto 上率先原生支持 `jj` `change-id` 栈式 Interdiff 与 `spindle` QEMU MicroVMs，**Gerrit** 与 `jj gerrit upload` 天作之合；但 OneDev 受限于 JVM 资源与生态，Tangled 尚处早期且绑定 Nix/ATProto，Gerrit 则因反直觉工作流难以接入通用编码 Agent。此外，**Forgejo 的 GPLv3+** 与 **SourceHut 的 AGPLv3 + 反 AI 条款**、**GitButler 的 FSL-1.1-MIT** 均构成了不可忽视的合规与许可边界。
2. **海外云端阵营：转向多 Agent 编排与用量货币，但高并发仍锁在昂贵企业层**
   - 平台从“卖单一 Copilot”全面转向“平台化收编 + 用量积分制（GitHub AI Credits $0.01/credit、GitLab Credits $1/credit、Atlassian Rovo Credits）”。GitHub 用 **Agent HQ + MCP Server** 收编 Claude/Codex，GitLab 用 **Duo Self-Hosted** 主打高合规私有模型，Hugging Face 用 **Xet 块级去重存储**彻底取代了大资产低效的 Git LFS。
   - 但根本痛点未消：GitHub 私有仓 Merge Queue 仍卡在最贵的 Enterprise Cloud；全云端平台上，数据主权/离线气隙与完整云端沙箱编排难以兼得（如 Hugging Face Enterprise Hub 涨价至 $500/人/月，Bitbucket Data Center 虽获 2029 停服豁免但无法使用原生 Rovo AI）。
3. **国内云端阵营：云原生开发空间与 MCP 普及极快，高并发队列原语集体缺席**
   - 腾讯 **CNB (`cnb.cool`)** 借助 `.cnb.yml`“分支即环境”与 **CodeBuddy NPC / CodeWiki** 在云端沙箱底座上领先；**Gitee**（`oschina/mcp-gitee` + 信创私有化）与**阿里云效 Codeup**（`alibabacloud-devops-mcp-server` + `.aliyun/code/code_review.yaml` 规约防幻觉）在 MCP 标准化与推送评审模式上落地扎实；**AtomGit 与 GitCode** 于 2025-11 融合切入“开源+AI”一体化。
   - 然而，国内四大平台在公开能力中**普遍缺失原生 Merge Queue（多 PR 联合快照队列验证）与 Stacked PRs**，面对多 Agent 并发提 PR 的合入拥堵，仍只能依赖保护分支卡点与人工协调。
4. **AI-Native 工具链阵营：精准暴露 Forge 盲区，但“纯外挂商业 SaaS”风险剧增**
   - **已验证有效的技术方向**：Graphite 的 `Stacked PRs + Stack-Aware Merge Queue`、Greptile 的全仓代码图谱、Claude Code 的外部 Git 凭证隔离代理、OpenAI Codex 的默认断网+白名单代理沙箱，以及开源侧的 **`jj` (`jj-vcs/jj`)**、**Dagger (`container-use`)**、**Zoekt**、**Repomix**、**PR-Agent**，共同勾勒出了下一代基础设施的清晰轮廓。
   - **剧烈动荡的警示**：2025–2026 年间，Copilot Workspace 日落、Rovo Dev 独立退场、Google Jules 关停并入 Antigravity（2026-12-31 下线）、Graphite 被 Cursor 收购而 Cursor 又被 SpaceX/xAI 收购并更名 Grok Build（推出 Grok Origin），加之 **Sourcegraph** 与 **Daytona** 接连闭源——充分表明：仅在传统 Forge 上做薄外挂或深度依赖闭源商业 SaaS，将面临极高的断供、涨价与生态迁移风险；行业急需一个**内核可控、Permissive 开源、原生统一上述能力的新一代代码托管底座**。

---

## 3. 现有平台在 AI 开发流程中的核心缺陷清单 (Confirmed Structural Defects)

以下按结构性破坏严重程度（`P0` 阻断主干协作与安全基线，`P1` 制约长期资产沉淀与自部署普及）梳理八大已实证核心缺陷：

### 缺陷 1（P0）：纯行级 Diff 导致的意图（Intent）与架构推理上下文丢失
* **现有平台现状**：主流 Forge（GitHub、GitLab、Gitea、Forgejo 及国内四大平台）仍将 Pull Request / Merge Request 定义为两个 Git Commit SHA 之间的纯文本行级增删差集（Unified Diff），附加一段非结构化的 Markdown 描述文本。
* **根本原因**：传统版本模型假定代码由人类慢速手写，作者与审阅者共享架构心智且单次改动聚焦；当 Agent 在几分钟内跨数十个文件生成大段“语法正确、局部测试可过、但全局耦合重复”的代码时，平台既没有基于语法树的语义降噪视图，也无法将每组变更与上游设计 Spec、约束条件及 Agent 决策理由建立结构化锚定。
* **实证依据**：
  * **GitClear（2025，统计 2020–2024 年 2.11 亿行代码变更）**：表征模块化整理的重构移动行（Moved lines）占比从 **24.1% 暴跌至 9.5%**，复制粘贴代码占比升至 **12.3%** 并史上首次超越重构，短期代码流失率（Churn）升至 **5.7%–7.9%**。
  * **DORA 报告（2024 & 2025）**：2024 年观察到 AI 采纳度每升 25% 伴随交付稳定性下降 **7.2%**；2025 年近 5,000 人调研显示吞吐转正，但**AI 采纳度与交付稳定性仍呈负相关**，印证缺乏意图与架构护栏时 AI 只会放大下游故障。

### 缺陷 2（P0）：高吞吐 PR 审查崩塌与 HITL 交互机制错配
* **现有平台现状**：人机协作入口依然围绕“Agent 写完全部代码 -> 提巨型单分支 PR -> 人类在网页第 42 行留评 -> Agent 推新 Commit 返工”的事后单轮批注流构建；缺乏原生的“先审 Plan 后编码（HITL-1）”与“同任务多候选方案并排比选（HITL-2）”界面。
* **根本原因**：当生成代码成本趋零时，传统事后逐行 Review 模式直接把压力转嫁到稀缺的人类认知带宽上——若审阅者在实现完成后才否定架构方案，整轮高昂的 Agent 推理 Token 与沙箱算力即刻作废；在开源界，零成本 PR 更直接酿成“AI Slop（低质注水 PR）”洪水。
* **实证依据**：
  * **Faros AI（2025，覆盖 1,255 个团队、10,000+ 开发者）**：高 AI 采纳团队合并 PR 数增长 **98%**，但**平均 PR 体积膨胀 154%**，**PR 审查耗时中位数激增 91%**，人均 Bug 上升 **9%**，组织整体交付速度却未见显著提升。
  * **开源信任崩塌潮**：`tldraw`（2026-01）因零成本 AI 垃圾 PR 宣布自动关闭所有外部 PR；`curl`（2025-07 披露有效漏洞报告率从 >15% 跌破 5%，2026-01 正式关停累计发放超 10 万美元的 Bug Bounty 计划）；`Ghostty` 实施严格的 `AI_POLICY.md` 否则永久封禁；`Godot` 与 `Codeberg` 均公开遭遇 AI Slop 过载危机。
  * **行业交互转向**：Anthropic 官方最佳实践与 `github/spec-kit`、AWS Kiro 均已将高价值门控前移至只读探索后的 **Plan 审批**，但传统 Forge 的 Issue 与 PR 模型完全割裂，无法承接“Plan 批复后流转为可执行变更栈”或“Best-of-N 候选 Patch 同屏打分裁决”。

### 缺陷 3（P0）：多 Agent 并发冲突、Worktree 踩踏与单通道 Merge Queue 震荡
* **现有平台现状**：多 Agent 本地并行依靠 `git worktree` 勉强隔离目录，云端后台 Agent 则向宿主 Forge 狂开大量分支与 PR；但除 GitHub Enterprise Cloud、GitLab EE Merge Trains、Bitbucket Cloud 及外挂 Graphite 外，绝大多数自部署与国内平台连基础 Merge Queue 都缺失，且普遍不识别 `jj` 稳定 `Change-Id`。
* **根本原因**：① 本地 `git worktree` 无法隔离 `.env`、`node_modules`/`venv`、本机端口与本地数据库，且相互“致盲”易引发 Git 返回 `exit code 0` 的隐性语义冲突；② 传统 Git 与 Forge 强绑定**易变的 Commit SHA** 而非稳定的逻辑变更 ID——高并发下主干一旦推进，排队的 PR 必须反复 Rebase 生成新 SHA，从而作废既有 CI 状态与 Review 批准，将异步 Agent 拖入无休止的“冲突-重跑-再冲突”死循环。
* **实证依据**：
  * `incident.io` 工程实践与社区专门防冲突工具 `clash` 暴露了多 Claude Code Worktree 并发的环境缺失与语义踩踏痛点。
  * Mergify 工程分析与 Mitchell Hashimoto 的公开预警指出：面向人类节奏的单通道 FIFO Merge Queue 在 Agent 带来 **10x–1,000x** 提交并发时必将陷入 *CI Thrashing*（“每次拉取都在变，每次推送都被拒，本质已是发布队列问题而非编码问题”）。

### 缺陷 4（P0）：Agent 一等身份缺失引发的权限越权、审计断层与算力成本失控
* **现有平台现状**：除 GitLab（限额 Service Accounts）、OneDev（AI Teammates）及 Radicle/Tangled（密码学公钥/DID）局部突破外，传统平台仅区分“人类 User”与“静态粗粒度 PAT / Bot App”，既无会话级最小权限与数据污点边界，也无防刷算力的变更防抖机制。
* **根本原因**：① 环境授权（Ambient Authority）使 Agent 携带宿主静态 Token 同时接触不可信外部输入（公共 Issue/PR）与高敏私有库/写入通道；② 缺乏“操作人（Human Operator）× 代理实体（Agent/Model）”联合身份模型，导致权限归属与合规审批流自相矛盾；③ 缺乏行级加密溯源，社区只能依赖易被 Rebase 抹平的 `Co-authored-by:` 文本或外挂守护进程。
* **实证依据**：
  * **Invariant Labs GitHub MCP 越权漏洞（2025-05-26）**：揭示了由“私有数据读取 + 不可信公共输入 + 外部写通道”构成的 **“致命三连（Lethal Trifecta）”**——恶意 Issue 中的隐藏指令即可诱使官方 MCP Server 窃取用户私有仓库源码并通过公开 PR 外泄，且无法靠传统 CVE 补丁消除。
  * **Author/Approver 权限悖论（GitHub Discussion #213014）**：个人凭证驱动 Agent 开 PR 会触发“PR 作者不得自己 Approve”的死锁；而改用统一 Bot 账号又切断了背后的个人授权与额度问责链。
  * **`git-ai`（Apache-2.0）外挂存在本身**：不得不通过 `git trace2` 与 `refs/notes/ai` 补救 Rebase 后行级 AI 归属丢失问题。
  * **算力失控**：按次计费的外部 Review（如 Bugbot ~$1–$1.5/次）与未防抖的云 CI 在多轮自动修复下账单剧增（见缺陷 5 InflectAI 案例）。

### 缺陷 5（P0）：Push 后慢速传统 CI 与快启动验证沙箱、可复现 Evidence 闭环割裂
* **现有平台现状**：远程权威验证绑定在 `git push` 之后的传统 Actions/CI Runner 上，与 Agent 本地/云端编码内环使用的临时环境相互割裂，且 PR 检查栏只交付二值“绿勾/红叉”及纯文本滚动日志。
* **根本原因**：① Amdahl 定律反转下，编码时长从数小时缩至几分钟，传统 8–10 分钟的 Push-CI 周期立刻支配端到端交付时间，且同步等待的 Agent 会因 Flaky 测试盲目重试；② Agent 自建沙箱（如 `.cursor/environment.json`）与 Forge 远端 CI 镜像易产生环境漂移；③ **Daytona 闭源警示**（2026-06-11 闭源、2026-10-03 归档 `v0.190.0` AGPL-3.0）表明 AI 已能自动挖掘开源共享内核容器逃逸漏洞，传统容器沙箱安全性不足。
* **实证依据**：
  * **Jared Palmer（2026-01）**：5 分钟编码 + 10 分钟 CI 意味着 **67%** 时间浪费在等待 CI；遇到 Flaky 测试重试 3 轮即消耗 30 分钟。
  * **InflectAI（2026-11 生产账单）**：25 个 Agent（月付 3 个 Claude Ultra 合计 **$600**）因草稿 PR、高频修正与 Merge Queue 触发 30,000 个测试，单月 GitHub Actions 账单飙升至 **~$1,600（超过 AI 编码订阅费的 2.5 倍）**，Merge Queue 中位等待达 **12–14 分钟**。
  * **Codecentric（2026-09）**：8 分钟本地构建测试环直接卡死 Agent 会话吞吐上限。

### 缺陷 6（P1）：代码库语义索引缺失导致 Agent 巨量 Token 浪费与上下文污染
* **现有平台现状**：绝大多数自部署与云端托管底座仅提供 Git 对象快照与面向人类的简单全文检索，缺少随每次代码变更增量维护并经标准 MCP 暴露的语法/符号图谱与仓级持久化记忆。
* **根本原因**：平台将代码视为静态文本文件而非结构化抽象语法图谱，迫使每个新启动的 Agent 会话在无索引情况下重复执行多轮 `ls/glob/grep -> 读大文件 -> 试错重搜` 的暴力探索，导致海量冗余 Input Token 消耗与上下文窗口污染（Context Pollution）。
* **实证依据**：
  * **Aider Repo Map 实证**：借助 Tree-sitter（100+ 语言）+ Personalized PageRank 将跨文件签名拓扑压缩至默认仅 **1,024 tokens**，即显著提升 SWE-bench Lite 表现（26.3% unhinted pass@1）。
  * **外部补丁现状**：Greptile 靠自建全仓代码图谱实现高精准低误报 Review 脱颖而出，Zoekt（Apache-2.0）+ `mcp-zoekt` 与 Repomix（v1.19.0）则被迫作为外置旁路层挂接在 Forge 外部；而曾经的自部署代码智能标杆 **Sourcegraph** 已放弃 Apache-2.0 并转为年费 ~$16,000 起的闭源商业软件（Cody 定于 2027-01-31 EOL），造成开源自部署生态的严重索引真空。

### 缺陷 7（P1）：Spec、Prompt、Trajectory、Eval 与多候选 Patch 无法原生版本化关联
* **现有平台现状**：传统 Git Forge 只持久化和版本化最终被合并的 Code Commit，上游驱动代码生成的 Specs、Prompts、Agent 完整思维与工具调用轨迹（Trajectory）、Eval 基准回归结果以及淘汰的 Best-of-N 候选补丁均散落在聊天记录、第三方 SaaS 后台或临时注释里。
* **根本原因**：传统架构将“源码快照”视为唯一需要版本控制的工程事实，而 AI 时代的软件实质上是 `Spec + Context + Model/Harness -> Code` 的可审计编译产物；同时“1 分支 = 1 PR”模型在结构上无法将同一次任务生成的 3 个候选 Patch 及其评测指标挂接在同一逻辑任务下进行对比与历史溯源。
* **实证依据**：
  * **Entire 影子分支妥协**：前 GitHub CEO Thomas Dohmke 创立 `entire.io` 并开源 `entireio/cli`（MIT），不得不通过本地 Git Hook 拦截 Agent 会话，将 Trajectory 写入独立的影子分支 **`entire/checkpoints/v1`** 以避免污染主分支——这从反面证明传统 Forge 数据模型原生容不下推理轨迹。
  * **Agent Trace RFC（2026-02）**：Cursor、Cognition、Cloudflare、Vercel、Google Jules 等联合推出中立规范，旨在把代码行归属回溯到推理轨迹，但主流 Forge 仍无法原生存储、检索和展示这类四元绑定关系。

### 缺陷 8（P1）：自部署光谱撕裂——轻量运维与全栈 AI 工程能力不可兼得
* **现有平台现状**：开源自部署生态存在明显的“哑铃型空心结构”——一端是 100–200 MB 内存即可运行的 Go 系极简 Forge（Forgejo/Gitea），另一端是 8–16 GB RAM 起步且核心 AI/队列锁死在商业层的多组件重型巨兽（GitLab CE/EE），中间缺乏“单二进制/模块化低门槛 + 全栈 AI-Native 能力”的中间选项。
* **根本原因**：传统轻量 Forge 复刻的是十年前“轻量版 GitHub”的产品边界，后续外挂 Actions、MCP、Zoekt 与沙箱属于各自为战的松散拼装；而企业级平台则因历史 Ruby/Java 单体债务与 Open-Core 商业变现需求，将高价值并发治理与模型网关刻意与社区基础版切割。
* **实证依据**：
  * GitLab 现行单节点要求 **8 vCPU / 16 GB RAM**（最低 8 GB，低于此即易 OOM），Forgejo 核心容器 <200 MB（1–2 GB RAM 即可跑核心托管）却全无原生沙箱、SCIP/Zoekt 与 Merge Queue；国内及海外商业云平台虽尝试一体化（CNB、Gitee Premium、GitLab Duo Self-Hosted），但要么闭源专有、要么强绑定特定云厂商 VPC 或高昂席位门槛（CodeRabbit 自托管需 500+ 席位）。

---

## 4. 开发优化与破局方向 (Optimization & Innovation Directions)

针对上述八大缺陷，新一代平台应确立 **7 条可落地的架构与产品破局原则**（各原则与缺陷的对应关系如下表所示）：

| 破局方向 | 精准回应的缺陷 | 核心架构机制 |
| :--- | :--- | :--- |
| **D1. `Intent + Change Stack + Evidence` 取代裸 PR** | 缺陷 1、缺陷 2 | 结构化语义 Diff + Plan 先行门控（HITL-1）+ 叠栈逐层与 Best-of-N 比选（HITL-2） |
| **D2. Git 协议全兼容 + `jj` 并发模型与栈感知队列** | 缺陷 3 | 对外标准 Git/AGit，对内稳定 `Change-Id`/一等冲突/`OpLog` + 批量二分与作用域并行队列 |
| **D3. 人机联合身份与基于 Capability 的零信任引擎** | 缺陷 4 | `Operator × Agent` 双主体身份 + 会话窄域 Token + MCP 污点隔离（阻断致命三连）+ 预算防抖 |
| **D4. 双环统一快启动沙箱与密码学 Evidence Bundle** | 缺陷 4、缺陷 5 | Firecracker/Kata + 凭证隔离代理 + Dagger BuildKit DAG 缓存 + `in-toto` 签名验证证据 |
| **D5. 内建增量三级代码图谱与 Repo Memory** | 缺陷 6 | Tree-sitter 骨架 + SCIP 符号图 + Zoekt 正则 + 仓级记忆，经受控 MCP 与 A2A v1.0 暴露 |
| **D6. 四元联合版本化数据图谱** | 缺陷 1、缺陷 2、缺陷 7 | Spec、Change Stack、Trajectory（OTel GenAI/Agent Trace）、Eval 与多候选 Patch 原生绑定 |
| **D7. 单核心二进制 + 热插拔扩展 + BYO-LLM 优先** | 缺陷 8 | Apache-2.0 核心低至百 MB 起步；重索引/微虚机热插拔扩缩；原生支持 Ollama/vLLM 气隙部署 |

### D1. 以 `Intent + Change Stack + Evidence` 替代裸 PR 与纯行级 Diff
* **产品机制**：废弃“1,500 行混合大分支 = 1 个 PR”的传统模型。任何非微小任务默认以 **Intent/Spec** 为起点（支持与仓库 `AGENTS.md` / `spec.md` 同步），生成按逻辑依赖拆分的 **Change Stack**（如 `C1: Schema -> C2: API -> C3: Tests`）。
* **两阶段 HITL 工作台**：
  * **HITL-1（Plan Gate）**：Agent 只读探索后提交结构化变更计划（影响符号、文件范围、测试策略、预期风险），人类批准后才解锁对应写域与沙箱配额。
  * **HITL-2（Stack & Best-of-N Arbiter）**：审查界面内置 Tree-sitter 语法级语义 Diff（过滤缩进/排版噪声），支持按 Change Stack 层级逐层合入，并在高难度任务下同屏并排对比多组候选 Patch 的结构差异、复杂度指标与沙箱实测结果，一键择优采纳。

### D2. Git 协议 100% 兼容 + Jujutsu (`jj`) 并发语义与栈感知并行合并引擎
* **内外分层 VCS**：对外完整支持标准 `git clone/fetch/push`（SSH/HTTP）及 `AGit-Flow`，确保现有 IDE、Git CLI、GitButler 及传统 CI 工具无痛接入；对内采用 `jj` 共存存储语义——以**恒定 `Change-Id`** 取代易变的 Commit SHA 作为评审、评论、轨迹与验证证据的锚点，彻底根除 Rebase 后历史评审与状态丢失。
* **一等冲突与现代合并引擎**：利用 `jj` 的**一等公民冲突对象（First-Class Conflicts）**和不可变 **`Operation Log`**，允许多个并行 Agent 在无阻塞状态下将冲突状态安全保留在中间 Change 中，再由专门的冲突解决流或人类集中清算（任何误操作均可原子 `op restore`）。服务端合入引擎（Phase 2 完整形态）原生提供 **Stack-Aware Batching + 二分定位（Bisection）+ 目录作用域并行队列（Scope-aware Lanes）** 以及 **CI 触发防抖窗口（Debounce）**，避免高并发下的重试震荡与账单雪崩。

### D3. 一等公民“人机联合身份（Operator × Agent）”与 Capability 零信任策略引擎
* **终结 Author/Approver 悖论**：平台在数据层原生记录 `(HumanOperatorID, AgentIdentityID, ModelRuntime)` 三元组。若由个人调度 Agent 生成代码，系统显式区分“Operator（任务授权与责任人）”与“Author（具体 Agent 会话）”，允许在可配置的双签/高证据等级门控下由人类审阅批准，同时保留完整的组织配额与责任追踪。
* **阻断“致命三连”的策略护栏**：
  * **Scoped Capability Token**：每次 Agent 任务仅获得与当前 `Intent` 绑定的短期最小权限令牌（例如只允许写入 `src/auth/**`、禁止修改 `.github/`/`.forge/`/策略文件、限制最大并发沙箱数与 Token/Runner 预算上限）。
  * **数据污点追踪与隔离（Taint Tracking）**：若某次 Agent 会话读取了外部不可信公共 Issue/PR 正文，MCP 网关自动将该会话标记为 *Tainted*，在未获人类显式确认前**强制降级/阻断**对高密私有仓库的读权限或外发写通道。

### D4. 双环统一快启动沙箱（Firecracker/Kata + Dagger DAG）与可复现 VerificationBundle
* **统一内环与外环**：Agent 开发调试与平台合并验证共享同一套声明式/可编程 **Dagger BuildKit DAG** 定义，彻底消除“本地/Agent 沙箱绿灯、远端 CI 红灯”的环境漂移，并借助内容寻址层缓存削减重复依赖编译耗时。
* **强隔离与凭证外置**：遵守 Daytona 闭源事件的教训，生产级不可信执行层默认拒绝裸露共享内核容器，选用 **Firecracker（Apache-2.0，借鉴 E2B 2 MiB Huge Pages 内存快照恢复机制）** 或 K8s 环境的 **Kata Containers（Apache-2.0）**；所有 Git 凭证与私有 Registry 密钥仅驻留于沙箱外部的 **Credential Isolation Proxy**，默认禁止公网出站（仅通白名单包源）。每次运行输出密码学签名的 **`VerificationBundle`**（环境 Digest、受影响测试子集覆盖、静态扫描、Flaky 识别标记、UI 截图/性能基准）。

### D5. 内建增量三级代码智能引擎与受控 MCP/A2A 协议层
* **分级上下文引擎**：服务端在每次 Push/Change 时异步增量刷新三层结构化索引——**Tree-sitter（MIT）** 生成毫秒级语法骨架与低 Token Repo Map；**SCIP（Apache-2.0）** 维护精确跨文件定义/引用/实现调用图（Phase 2）；**Zoekt（Apache-2.0）** 提供亚毫秒级 Trigram 文本搜索（按仓库规模按需启用）。辅以版本化的 **Repo Memory**（架构不变量、踩坑记录、Flaky 清单）。
* **协议正交分工**：通过内置受控 **MCP Server**（南北向：向外部 Claude Code / Codex / Cursor 等提供“符号子图切片”“影响面查询”“Change 创建”工具，而非裸文件全量读取）与 **A2A v1.0**（东西向：通过签名 `Agent Card` 实现编码、安全审查、CI 自愈 Agent 的安全发现与协同，Phase 2/3 落地），从源头压降无效搜索 Token。

### D6. Spec、Change Stack、Trajectory、Eval 与多候选 Patch 四元原生版本化
* **不污染 Git 主线的富资产挂载**：在 Git 对象库之外（结构化元数据 + 轻量内容寻址对象池/兼容 `refs/notes/ai`），将 `Intent/Spec`（含 `AGENTS.md`）、`Change Stack`、标准化 **`OpenTelemetry GenAI` / `Agent Trace` RFC** 轨迹数据、Eval 回归得分以及 Best-of-N 淘汰候选方案建立双向外键索引。既保证传统 `git log` 的洁净与高速，又让审阅者随时在任意 Change 行旁回溯“为什么这么改、尝试过哪些替代方案、消耗了多少算力”。

### D7. 单一控制面核心静态二进制低门槛起步 + 模块化热插拔 + BYO-LLM / 本地模型优先
* **打破 16 GB 与 Open-Core 诅咒**：控制面编译为单一静态二进制（发布容器内置精简 `git` 与 `jj` 工具链，无 JVM/Ruby/Node.js 运行时），配合嵌入式 SQLite（WAL 模式）/可选 PostgreSQL，目标实现与 Forgejo 同量级的**百 MB 级空闲内存占用（1–2 GB RAM 宿主即可启动核心托管与审查闭环）**；重度任务（SCIP 索引器、Zoekt 分片服务、Firecracker/Kata 沙箱池）均作为无状态或独立节点通过 gRPC/HTTP 热插拔挂载。原生内置模型无关 LLM 网关（支持 OpenAI/Anthropic API、Amazon Bedrock、本地 Ollama/vLLM 气隙模型），承诺核心并发队列、安全审计与 BYO-LLM 永久留存 **Apache-2.0 纯开源**，绝不做“关键安全与并发能力锁进企业付费墙”的假开源。

---

## 5. 初期产品与技术架构方案 (Initial Blueprint)

### 5.1 路线抉择对比（核心决策）

在进入架构设计前，必须对三条可能的工程演进路线作出客观权衡：

| 评估维度 | 路线 A：克制的从零自研（Apache-2.0 轻量原生内核 + Git 镜像桥接） | 路线 B：Fork Forgejo / Gitea 改造 | 路线 C：纯伴生叠加层（Overlay）起步，后期演进为独立托管平台 |
| :--- | :--- | :--- | :--- |
| **核心原语契合度** | **极高**。第一天即围绕 `Change-Id`、Stack、Intent/Trajectory 四元绑定与 `Operator × Agent` 零信任模型建模，无结构妥协。 | **极低（历史包袱重）**。Gogs 遗留的 Branch PR、XORM 模型、人类中心 User/PAT 与传统 Actions runner 深度耦合，改造量堪比重写。 | **受制于宿主**。仍需将栈拆分为宿主上的多个分支/PR 或影子分支（类似 `entire/checkpoints/v1`、`jjpr`），无法消除宿主权限悖论。 |
| **开源许可证与生态兼容性** | **极佳**。核心选用 **Apache-2.0**，可与 `jj`、`Firecracker`、`Dagger`、`SCIP`、`Zoekt`（均 Apache-2.0）及 `Tree-sitter`（MIT）无缝兼容，无传染壁垒。 | **高风险与撕裂**。**Forgejo 为 GPLv3+**，强传染性限制宽松生态集成且将混入 Apache-2.0 组件的衍生版整体推向 GPLv3+；**Gitea (MIT)** 存在 CommitGo 商业化与后续维护分叉压力。 | **中等**。Overlay 本身可 Apache-2.0，但长期商业/产品稳定性绑定宿主（如 GitHub API 调整、定价变更或类似 Copilot Workspace/Jules 竞品收编风险）。 |
| **MVP 交付周期与起步摩擦** | **中等偏稳**（若严格裁剪非核心 Wiki/看板/包仓库）。通过内建 **Git Mirror 桥接**，用户无需“一刀切”迁仓即可挂载试用。 | **看似快、实则后期极慢**。前期自带 UI 壳，但每改一处并发队列或双主体权限都要与数十万行历史测试/迁移冲突。 | **初期最快**。但无法解决“轻量自部署无可用宿主（缺陷 8）”与“内网气隙独立托管”刚需；二次迁移到独立 Forge 时面临推倒重来成本。 |
| **推荐结论** | **【首选推荐】路线 A（吸收路线 C 镜像桥接优势）** | **不推荐** | **备选**（仅当用户明确放弃独立托管、只做 GitHub/GitLab 增强插件时考虑） |

**推荐方案与理由**：
明确推荐采用 **路线 A——「克制的从零自研 Permissive（Apache-2.0）轻量原生内核 + 上游 Forge 双向镜像桥接」**。
1. **解决“核心不可外挂改造”的问题**：`jj` 稳定 `Change-Id`、Author/Approver 双主体解除悖论、MCP 污点能力策略、四元资产版本化这四项能力属于 Forge 内核数据面，无法在 Gitea/Forgejo 遗留架构上低成本缝合，也无法通过纯 GitHub Overlay 绕开宿主限制；
2. **严守许可证安全区**：坚决规避 Forgejo GPLv3+ 传染限制与 Gitea Open-Core 信任争议，全栈核心基于 Apache-2.0 / MIT 开源拼图构建；
3. **以 Mirror Bridge 破解冷启动摩擦**：在 Phase 1 即提供与 GitHub/GitLab/Forgejo 的标准 Git 镜像同步（Phase 2 扩展至 PR/Check 双向桥接），使研发团队第一天即可把本平台作为“连接现有主仓的轻量 AI 研发工作台（Shadow Workbench）”上线，平滑过渡为独立主托管平台。

---

### 5.2 系统总体架构

```mermaid
flowchart TD
    subgraph L1["1. 客户端与外部生态接入层"]
        CLI["本地 CLI 与 IDE Agents (Claude Code / Codex / Aider / jj)"]
        WEB["人类审阅者 (Web HITL 审查工作台)"]
        EXT["外部 Git Forges (GitHub / GitLab / Forgejo 镜像源)"]
    end

    subgraph L2["2. 协议网关与零信任边界层"]
        GITGW["Git 协议网关 (SSH / Smart HTTP / AGit-Flow)"]
        MCPGW["原生 MCP 网关 (Streamable HTTP / Scoped Token / 污点隔离)"]
        A2AGW["A2A v1.0 与 Webhook 网关 (Signed Agent Card / REST)"]
    end

    subgraph L3["3. 核心控制面 (单一控制面静态二进制)"]
        AUTH["人机联合身份与策略引擎 (Operator x Agent Capability)"]
        MERGE["Change Stack 与合并引擎 (栈级联 / 队列 / 冲突协调)"]
        HITL["HITL 编排器 (Plan Gate 先行审批与 Best-of-N 裁决)"]
        MODELGW["模型无关 LLM 路由 (BYO-LLM / OpenAI / Anthropic / Ollama / vLLM)"]
    end

    subgraph L4["4. 状态存储与代码智能层"]
        VCS["VCS 存储底座 (Git Bare + 关联 jj 引擎与 OpLog)"]
        META["关系元数据与资产库 (SQLite WAL / PostgreSQL + 对象存储)"]
        CTX["三级代码智能引擎 (Tree-sitter + SCIP + Zoekt + Repo Memory)"]
    end

    subgraph L5["5. 瞬态隔离执行与溯源验证层"]
        SBX["沙箱运行时 (Rootless Container / Firecracker / Kata MicroVM)"]
        DAG["确定性执行引擎 (Dagger BuildKit DAG + Egress 代理隔离)"]
        EVID["可观测与溯源引擎 (OTel GenAI + SLSA in-toto VerificationBundle)"]
    end

    CLI --> GITGW
    CLI --> MCPGW
    WEB --> HITL
    EXT <-->|"Git 镜像与状态同步"| GITGW

    GITGW --> AUTH
    MCPGW --> AUTH
    A2AGW --> AUTH

    AUTH --> MERGE
    AUTH --> HITL
    AUTH --> CTX
    HITL --> MERGE
    HITL --> MODELGW
    MERGE --> VCS
    MERGE --> META
    HITL --> META

    VCS -->|"增量变更事件"| CTX
    MERGE -->|"触发验证任务"| SBX
    MCPGW -->|"受控按需沙箱/检索"| SBX
    MCPGW --> CTX

    SBX --> DAG
    DAG --> EVID
    EVID --> META
    EVID -->|"签名证据回写"| MERGE
```

---

### 5.3 核心领域模型与数据原语

平台内部废弃“Branch + Loose Text PR”的单一维表，构建以下七个强关联的一等公民原语：

1. **`Repository`（代码仓库）**
   * **职责**：管理源码存储根（Git Bare + 关联 `.jj` 后端）、默认目标分支（`trunk`）、仓库级战略约束（自动解析与索引根目录 `AGENTS.md` 及策略配置文件）以及上下游 Forge Mirror 同步配置。
   * **关键关联**：拥有多个 `Intent/Spec`、`ChangeStack`、一套增量维护的 `ContextIndex` 以及绑定的 `Policy` 基线。
2. **`Intent / Spec`（意图与规格契约）**
   * **职责**：结构化承载开发任务目标、验收标准（Acceptance Criteria）、受影响模块约束与人类批复的 **Plan（HITL-1 审批快照）**；支持从外部 Issue/Webhook 或仓库内 Markdown Spec 同步生成。
   * **关键关联**：`1 : N` 关联多个 `ChangeStack`（支持同一 `Intent` 下派生出 Best-of-N 多个并行候选变更栈进行锦标赛评估）。
3. **`Change / ChangeStack`（稳定变更与变更栈）**
   * **职责**：系统的最小协作与评审原语。每个 `Change` 拥有全局不变的 **`Change-Id`**（兼容 `jj` 语义）、当前关联的 Git Tree/Commit SHA、一等冲突状态标记（Clean / Conflicted）、Tree-sitter 结构化语义摘要；多个前后依赖的 `Change` 组成有序单链或 DAG 形式的 `ChangeStack`，支持局部修改后自动级联 Rebase。
   * **关键关联**：`N : 1` 归属 `Intent`（允许无 Spec 的轻量直接提交自动生成隐式 Intent）；`1 : N` 挂载 `AgentRun` 与 `VerificationBundle`。
4. **`AgentIdentity & Policy`（人机联合身份与能力策略）**
   * **职责**：显式分离并绑定 `HumanOperator`（自然人主体、配额归属与责任人）与 `AgentIdentity`（如 `claude-code-local`、`ci-healer-v1` 等代理实体及签名 `Agent Card`）。`Policy` 引擎为每次 `AgentRun` 动态签发短期 **Scoped Capability Token**，严格限定读写目录 Glob、允许操作的 `ChangeStack` 作用域、网络 Egress 白名单、MCP 污点隔离等级以及 Token/算力熔断预算。
   * **关键关联**：每次写操作、MCP Tool 调用与人工 Approve 动作均强关联至 `(Operator, AgentIdentity, PolicySnapshot)`，彻底消除 Author/Approver 自审死锁与权限越权。
5. **`AgentRun / Trajectory`（执行会话与推理轨迹）**
   * **职责**：以标准化的 **`OpenTelemetry GenAI` (`gen_ai.*`) + `Agent Trace` RFC** 兼容 Schema 记录每一次人机或自治代理执行：模型名称与参数、输入 Context/Prompt Digest、工具调用链路、Token 消耗与成本、状态流转（Planning -> Running -> Waiting-HITL -> Completed / Aborted）。大体积日志与原始对话流归档于对象存储，元数据索引关联至具体 `Change-Id` 与源码行范围（兼容导出/导入 `git-ai` `refs/notes/ai`）。
   * **关键关联**：`N : 1` 关联特定 `Change`（及版本迭代 Revision），`1 : 1` 绑定其运行时的 `AgentIdentity`。
6. **`VerificationBundle`（可复现验证证据包）**
   * **职责**：取代传统二值“绿勾/红叉”的不可篡改证明对象。包含执行环境容器/MicroVM Digest、Dagger 缓存命中状态、实际运行的测试子集与覆盖率增量、SAST/Lint 报告、Flaky 置信标记、前端/UI 验证截图或性能基准指标，以及在 Phase 2+ 签发的 **SLSA / `in-toto` Attestation** 签名（证明“何种代码快照在何种隔离环境中真实通过了何种测试”）。
   * **关键关联**：强绑定至 `(Change-Id, TreeSHA)` 组合；Merge Engine 仅依据满足 Policy 要求的有效 `VerificationBundle` 执行放行。
7. **`ContextIndex`（代码智能与仓级记忆层）**
   * **职责**：维护随仓内提交增量更新的结构化代码视图，包含三层索引与一层记忆：**AST/Repo Map**（Tree-sitter 函数签名与模块拓扑）、**Symbol Graph**（SCIP 精确定义/引用/接口实现边，Phase 2）、**Lexical Index**（Zoekt Trigram 倒排，Phase 2 按需开启）及 **Repo Memory**（版本化的架构决策 ADR、历史修复模式与 Flaky 测试黑名单）。
   * **关键关联**：`1 : 1` 绑定 `Repository` 并按快照版本做增量切片，通过受控 MCP 端点低延迟对外提供上下文子图。

```text
[Repository]
   ├── 1:1 ──> [ContextIndex (Tree-sitter + SCIP + Zoekt + RepoMemory)]
   ├── 1:N ──> [Intent / Spec (含 HITL-1 Approved Plan)]
   │               └── 1:N (支持 Best-of-N 多候选方案) ──> [ChangeStack]
   │                                                          └── 1:N (有序依赖) ──> [Change (恒定 Change-Id)]
   │                                                                                     ├── N:1 ──> [AgentRun / Trajectory]
   │                                                                                     │              └── N:1 ──> [AgentIdentity x HumanOperator + Policy]
   │                                                                                     └── 1:N ──> [VerificationBundle (Tests / Digest / in-toto)]
```

---

### 5.4 推荐技术栈与选型理由（严格 Permissive 开源优先级）

| 架构层级 | 推荐选型与开源协议 | 核心选型理由与替代考量 |
| :--- | :--- | :--- |
| **控制面后端语言** | **Go**（主控制面、协议网关、并发队列与调度） | 编译极快、高并发 Goroutine 模型成熟、控制面交付为**单一静态二进制**（标准发布包/容器镜像内置 `git` 与 `jj` 工具链，按子进程/本地服务协调，以区别于 Rust 进程内直接链接 `jj-lib`）；同时原生拥抱 **Dagger Go SDK** 与 **Zoekt Go 引擎**，大幅降低小团队交付门槛。（*注：Rust 全栈因可直接链接 `jj-lib` 同为强有力备选，详见第 6 节待决策项*）。 |
| **Git / VCS 存储层** | **Standard Git Bare + Jujutsu (`jj`, Apache-2.0)** 关联引擎 | 底层物理对象完全标准 Git Bare 化，对外保留 100% `git` CLI / IDE 协议兼容；通过 `jj git init --git-repo <bare_repo>` 挂载 `.jj` 引擎获得稳定 `Change-Id`、无暂存区原子快照、`Operation Log` 与一等冲突。**并发事务同步机制**：控制面为每个仓库维护**串行写互斥锁（Per-Repo Write Mutex / 咨询锁）**——外部 `git-receive-pack` 推送在锁保护下通过 `post-receive` 同步触发 `jj git import`，而来自 MCP/UI 的 `Change Stack` 重写亦在同把锁内执行 `jj` 变更并立即 `jj git export`，确保 Git Refs 与 `.jj` OpLog 零竞态强一致。大体积资产在 Phase 2/3 可引入内容定义分块去重（借鉴 `xet-core`）。 |
| **数据库与索引/图谱引擎** | **SQLite (WAL) / PostgreSQL (+ `pgvector`) + Tree-sitter (MIT) + SCIP / Zoekt (Apache-2.0)** | **单机默认 SQLite WAL**（零配置依赖，支撑单核/1–2 GB RAM 起步），团队规模扩展平滑切至 **PostgreSQL**；大体积 Trajectory/Verification 日志落盘或 S3 兼容对象存储。**Tree-sitter**（通过 Go 绑定或 `wazero` WASM 无 CGO 嵌入）在 v0.1 负责 Repo Map 骨架与语法高亮，并于 v0.1.5/Phase 2 升级 AST 结构化语义 Diff；Phase 2 增量引入 **SCIP**（写入 SQLite/PG 符号邻接表或嵌入式 KV，避免引入重型图数据库）与可选 **Zoekt**。 |
| **沙箱执行层** | **统一 `SandboxProvider` 抽象：Rootless Container (Dev/MVP) $\rightarrow$ Firecracker / Kata + Dagger (Apache-2.0)** | MVP 阶段采用 Rootless Podman/Docker + 默认断网 Egress 限制 + **Dagger** BuildKit DAG 快速验证；Phase 2 生产环境坚持采用 **Firecracker**（KVM 硬件虚拟化，借鉴 **E2B** Huge Pages 快照恢复思路）或 K8s **Kata Containers**，辅以沙箱外置凭证代理，从根本上防御 Daytona 闭源警示所揭示的 AI 自动化逃逸挖掘风险。 |
| **前端审查 UI** | **TypeScript + SvelteKit / React + Tailwind（静态构建内嵌于 Go 控制面二进制）** | 通过 `go:embed` 将前端静态资源打入控制面静态二进制，零 Node.js 运维成本。v0.1 聚焦 **Plan 审批卡 -> Stack 树形栈导航 -> 语法高亮行级 Diff -> VerificationBundle 卡片 -> Trajectory 时间线**；v0.1.5/Phase 2 补齐 **AST 语义 Diff 与 Best-of-N 横向比选面板**。 |
| **核心协议栈** | **Git SSH/HTTP/AGit + MCP (AAIF 2026) + A2A v1.0 + REST/Webhooks + OTel GenAI + SLSA/in-toto** | Git/AGit 保障工具兼容；**MCP**（Streamable HTTP + OAuth 2.1 + 污点策略）作为 Agent 南北向入口；**A2A v1.0**（Signed Agent Card）支撑 Phase 2/3 多专业 Agent 东西向编排；**OTel GenAI + Agent Trace + SLSA/in-toto** 统一轨迹与可信验证证据标准。 |

---

### 5.5 克制的分阶段路线图 (Restrained Phased Roadmap)

本路线图严格遵循“先跑通最小核心价值闭环，再逐层叠加高并发队列、硬件微虚机与企业治理”，防止团队在基础设施深水区陷入长期无产出状态。

#### Phase 1 (MVP, v0.1)：单节点轻量可用内核与 HITL 极简闭环（目标：3–4 人小团队可实际交付）
* **明确做什么 (In-Scope)**：
  1. **轻量核心交付**：单一 Go 控制面静态二进制（内置 `git`/`jj` 工具链容器镜像）+ 嵌入式 SQLite WAL + 本地文件存储，**设计目标控制面空闲内存 < 512 MB，1–2 GB RAM 宿主即可稳态运行**。
  2. **双协议 VCS 内核与串行同步**：完整支持 Git SSH/HTTP Push & Pull，底层通过 `jj git init --git-repo` 关联 Git Bare 仓库管理 `Change-Id`、多 Change Stack 依赖链及 `OpLog` 安全回滚；以仓库级串行写锁协同 `post-receive -> jj git import` 与 MCP `jj git export`，保证无竞态一致；支持从现有 GitHub/GitLab/Forgejo 手动/定时 **Git Mirror 拉取**。
  3. **最小四元领域闭环**：实现 `Repository`、`Intent/Spec`（解析 `AGENTS.md` + 轻量 Plan 审批卡，数据库预留 `Intent 1:N ChangeStack` 外键关系）、`ChangeStack`、双主体 `Operator × Agent` 令牌（写目录白名单校验）以及接收外部 CLI（Claude Code / Codex / OpenHands）上报的 `OTel GenAI` / `Agent Trace` 轨迹并挂接至对应 `Change`。
  4. **核心 MCP Server v0.1**：提供受控 MCP 端点，支持 Agent 读取 Plan/Repo Map（Tree-sitter 函数签名骨架）、检索代码、提交或更新 `Change Stack`，并在访问外部/跨库数据时实施基础边界隔离。
  5. **Web HITL 审查工作台 v0.1**：聚焦**最小可行审阅流**——**HITL-1（Plan 批复）**、**Change Stack 层级浏览**、**标准语法高亮行级 Diff** 以及 **`Trajectory` + `VerificationBundle` 证据卡片**。
  6. **适配器式验证闭环**：提供标准 REST/Webhook 事件对接及 `VerificationBundle` 上报接口，配套轻量 **Local Rootless Container / Dagger CLI 适配器**（在合并前记录实测结果与环境 Digest，生成可视化证据卡）。
* **明确不做什么 (Explicit Non-Goals —— 严防过度设计)**：
  * **不做** 前端 **Best-of-N 多候选并排比选 UI** 与 **Difftastic 级 AST 结构化语义 Diff 引擎**（v0.1 仅保留 `Intent 1:N ChangeStack` 底层数据模型与语法高亮 Diff，比选界面与语义 Diff 延后至 v0.1.5 / Phase 2）；
  * **不做** 分布式多节点集群、HA 主从切换或 S3 分片网关；
  * **不做** 裸金属 **Firecracker MicroVM 调度器**、快照内存池与跨主机沙箱集群（v0.1 仅靠轻量本地 Rootless 容器适配器与外部 Runner 上报）；
  * **不做** 全语言 **SCIP** 分布式编译索引集群、**Zoekt** 常驻内存检索集群与向量数据库强制依赖；
  * **不做** 多车道投机式 **Merge Queue**（v0.1 仅实现基础串行保护合入与 Stack 级联更新）；
  * **不做** **A2A v1.0** 跨网络 Agent 联邦调度、ActivityPub 跨实例联邦、多租户计费结算、复杂 Jira 甘特图看板、Wiki、Package Registry（NPM/Docker）或自研大模型托管推理引擎。

#### Phase 2 (v0.2，含 v0.1.5 审查增强)：多 Agent 并发护栏、快启动硬件沙箱与代码图谱增强
1. **HITL 审查体验升级（v0.1.5 优先落地）**：上线 **Tree-sitter AST 结构化语义 Diff**（过滤纯排版噪声）与 **Best-of-N 多候选并排比选裁决面板**（基于 v0.1 预留的 `Intent 1:N ChangeStack` 模型）。
2. **Stack-Aware Merge Engine**：上线批量预合入（Batching）、失败二分定位（Bisection）、目录作用域并行轨道（Scope-aware Lanes）、提交防抖（Debounce）与利用 `jj` 一等冲突触发的 **Conflict-Resolver Agent** 工作流。
3. **强隔离微虚机验证平面**：落地 **Firecracker（借鉴 E2B 快照恢复）** 与 K8s **Kata Containers** 运行时，配置外部凭证隔离代理、默认断网+白名单 Egress、共享 **Dagger BuildKit 远程缓存**，并正式签发 **SLSA / `in-toto` Verification Attestation**。
4. **代码智能与高级安全网关**：引入增量 **SCIP 符号调用图**、可选 **Zoekt** 引擎与版本化 **Repo Memory**；MCP 网关升级为完整的**动态污点追踪引擎（Taint Isolation）**，结构化免疫“致命三连”提示词注入。
5. **多协议互通与 A2A 协同**：上线 **A2A v1.0**（Signed Agent Card）实现内部编码/审查/自愈代理自动协作；完善与 GitHub/GitLab/Forgejo 的 **PR 与校验状态双向桥接（Bidirectional Bridge）**。

#### Phase 3 (v1.0)：企业级治理、大资产存储扩展与生态插件化
1. **企业高可用与合规套件**：PostgreSQL HA、S3/MinIO 对象存储、分布式沙箱 Worker 集群、SSO/OIDC/SCIM、不可篡改组织合规审计日志以及精细化的 Token/Runner 预算硬配额与告警（Cost Caps）。
2. **大资产块去重扩展**：针对长周期沉淀的巨型 Trajectory、Eval 数据集与模型权重产物，可选启用基于内容定义分块去重（Content-Defined Chunking，借鉴 `xet-core`）的存储后端。
3. **联邦互联与开放插件市场**：支持跨组织/跨实例的轻量 **A2A 联邦委派**与仓库镜像同步；提供可编程 Eval Scorer 插件 SDK、行业 SDD 模板与自定义合规策略包。

---

## 6. 已拍板的关键架构决策 (Confirmed Decisions)

> **状态更新**：以下 6 项关键路线选择题已由项目发起人全部正式拍板为 **`[已拍板]`**（保留原备选方案对比供历史溯源）。正式决策记录（ADR-001 ~ ADR-006）、统一规范契约与 Phase 1 (v0.1) 详细边界请参阅：[ADR 与 v0.1 范围基线](file:///home/lskam/work/new-Git/docs/design/00-adr-and-v0.1-scope.md)。

### 决策 1：演进起点与产品切入路径（核心路线） `[已拍板 -> ADR-001]`
* **备选方案 A（已采纳）**：**克制的从零自研轻量原生平台 + 上游 Git Mirror 桥接**。从零构建 Apache-2.0 轻量内核，解决底层原语缺失，同时允许用户把现有 GitHub/GitLab/Forgejo 仓镜像进来作为 AI 工作台试用。
* **备选方案 B**：**纯伴生叠加层（Overlay-first）起步**。不自建 Git 服务端与账户体系，先作为挂载于 GitHub/Forgejo 之上的 Web/CLI/MCP 协同层（类似 Graphite + Entire），待生态做大后再自建 Forge。
* **备选方案 C**：**基于 Gitea (MIT) 裁剪魔改**。复用其 Web 壳与用户权限骨架，在其上强行接入 `jj` 与沙箱。
* **拍板结论（ADR-001）**：**采纳方案 A**（理由：既能彻底贯彻四元原语与双主体零信任，避免 Gitea 历史债务与 Forgejo GPLv3+ 传染束缚，又可依托 Mirror 降低 Day-1 迁移阻力）。

### 决策 2：首发目标用户群与核心切入场景（Initial Target Persona） `[已拍板 -> ADR-002]`
* **备选方案 A（已采纳）**：**5–50 人高频使用 CLI/IDE Agent（Claude Code / Codex / Cursor [Grok Build]）的 AI-Native 工程团队与自部署开发者**——痛点集中在多 Agent 并发冲突、Review 过载、Tokens/CI 费用失控与隐私自托管诉求。
* **备选方案 B**：**中大型政企/金融合规部门**——优先信创、气隙部署、SSO/SCIM、繁琐审批流与跨团队度量。
* **备选方案 C**：**大型公共开源社区托管平台**——类似 GitHub/Codeberg 公共托管运营，需首先重投反垃圾注册、抗 DDoS 与防 AI Slop 过滤体系。
* **拍板结论（ADR-002）**：**采纳方案 A**（理由：需求痛点最锋利、试错容忍度高、与 MVP 极简资源定位高度吻合，适合先通过轻量控制面工具链建立开源口碑再向 B/C 演进）。

### 决策 3：控制面语言与 `jj` 引擎耦合方式 `[已拍板 -> ADR-003]`
* **备选方案 A（已采纳）**：**Go 控制面静态二进制 + 关联 `jj` CLI/Daemon 封装**（容器/发布包内置 `git` 与 `jj` 工具链）。Go 负责 HTTP/SSH/MCP/队列/UI 嵌入与 Dagger/Zoekt 生态直连，VCS 原子变基与冲突解析在仓库级串行写锁下通过受控本地 `jj` 引擎进程调用。
* **备选方案 B**：**Rust 全栈（`axum` + `jj-lib` + `tree-sitter`）**。进程内直接操作 `jj-lib` 内部数据结构与事务锁，真正的纯单二进制、极致的内存安全与零进程切换开销，但 Dagger/Zoekt 等 Go 生态工具需跨进程 RPC，且团队构建与开发迭代速度相对较慢。
* **拍板结论（ADR-003）**：**采纳方案 A**（理由：对于 3–4 人小团队在 Phase 1 快速交付可用产品，Go 在网络服务、容器编排、跨平台发布与招聘协作上综合效率最优）。

### 决策 4：项目开源许可证选择 `[已拍板 -> ADR-004]`
* **备选方案 A（已采纳）**：**Apache-2.0**（与 `jj`、`Firecracker`、`Dagger`、`SCIP`、`Zoekt`、`git-ai` 完全对齐）。具备明确的专利授权与防诉讼条款，对企业内部改写与生态插件最友好，彻底与 Forgejo/GitLab 形成差异化信任。
* **备选方案 B**：**MIT**。极简宽松，但缺少显式专利授权保护条款。
* **备选方案 C**：**AGPL-3.0 / GPLv3+**。能强制要求第三方修改并对外提供 SaaS 时回馈源码（防止云巨头白嫖），但会阻断大量对 AGPL 敏感的企业客户采纳，并与 Permissive 下游集成产生合规顾虑（参考 Daytona 闭源前亦曾采用 AGPL-3.0）。
* **拍板结论（ADR-004）**：**采纳方案 A（Apache-2.0）**，并确立严格 Permissive 依赖红线：全栈仅限 Apache-2.0 / MIT / BSD，严禁任何 GPL / AGPL / FSL 传染或防竞品依赖。

### 决策 5：Phase 2 生产级沙箱隔离优先底座 `[已拍板 -> ADR-005]`
* **备选方案 A（已采纳）**：**裸金属 KVM Firecracker（借鉴 E2B 快照机制）为默认黄金标准 + Rootless Container 作本地降级选项 + K8s Kata 为企业集群备选**。
* **备选方案 B**：**Kubernetes Kata Containers 优先**。放弃独立裸金属宿主机优化，全面绑定现有 K8s `RuntimeClass` 调度。
* **备选方案 C**：**仅使用标准 Docker/Podman Rootless 容器**。放弃硬件级隔离换取极低架构复杂度。
* **拍板结论（ADR-005）**：**采纳方案 A**（理由：2026 年 Daytona 闭源事件已证实，面向 AI 自动挖掘零日逃逸漏洞的威胁模型下，多租户或不可信外部 PR 必须具备硬件级虚拟化边界，同时在 v0.1 先以统一 `SandboxProvider` 接口落地 Rootless Container / Dagger 适配器，确保开发机与无 KVM 环境可运行）。

### 决策 6：用户端 VCS 心智暴露策略 `[已拍板 -> ADR-006]`
* **备选方案 A（已采纳）**：**“双栈渐进兼容”——对外完全保留标准 Git CLI / GitHub 式基础操作直觉，Web 端与内部引擎统一呈现 `Change / Stack`，同时向高阶用户与 Agent 优先推荐原生 `jj` 交互**。
* **备选方案 B**：**“纯 `jj` 激进原教旨”——强制所有人工开发者与 Agent 客户端安装并切换至 `jj` CLI 才能完整协作**。
* **拍板结论（ADR-006）**：**采纳方案 A**（理由：强制切换 VCS CLI 会把 90% 习惯 Git / IDE 内置 Git 插件的团队挡在门外，参照 Gerrit 的历史教训，必须以“标准 Git 零门槛进门、内部与 UI 释放 `Change Stack` 红利”完成平滑过渡）。

---

> **后续阶段文档入口**：基于上述 6 项已拍板决策的 Phase 1 (v0.1) 详细架构决策记录、共享规范契约与范围基线，详见 [`docs/design/00-adr-and-v0.1-scope.md`](file:///home/lskam/work/new-Git/docs/design/00-adr-and-v0.1-scope.md)。
