# 线上云端代码托管平台及 AI-Native 开发 / 评审 / Agent 平台调研报告（2025–2026）

> **调研基准时间**：截至 2026 年 12 月（覆盖 2025–2026 年平台演进、定价重构与并购退场动态）  
> **范围说明**：本报告围绕「国际主流云端托管平台」「国内主流云端平台」以及「揭示传统 Forge 缺失能力的 AI-Native 工作流 / 评审 / 后台 Agent 平台」三大阵营展开，重点评估其核心 AI 工作流能力、高并发协作与评审闭环体验、定价与企业合规限制，并提炼出已验证成功的设计范式与仍未解决的结构性短板。文中所有事实均以公开官方页面与可核验报道为准；对未公开或存在版本/过渡期差异的细节已明确标注“未公开/待确认”。

---

## 执行摘要（Executive Summary）

2025–2026 年间，软件研发基础设施的重心发生了决定性转移：**AI 编码能力已从“编辑器内联补全”全面转向“云端异步后台 Agent（Issue-to-PR）+ 自动化 Code Review + 多 Agent 编排”**，研发瓶颈也随之从“写代码速度”转移到“Review 吞吐量、并发合入冲突、Agent 沙箱验证与算力成本控制”上。

这一演进在三大阵营呈现出截然不同的格局与张力：
1. **国际主流 Forge 加速平台化收编，但历史包袱限制了分支与评审范式**：GitHub 关停实验性的 Copilot Workspace，推出 **Copilot Coding Agent** 与多模型/多 Agent 编排层 **Agent HQ**，并用 **MCP Server** 取代 Copilot Extensions；GitLab 将 Duo 升级为 **Duo Agent Platform** 与 **GitLab Credits** 用量计费；Atlassian 将 **Rovo Dev** 独立产品退场并整合入 Jira/Teamwork Collection 的 **Code Reviewer** 与统一积分池；Codeberg 则反向竖起反“AI 垃圾项目（AI slop）”高墙，禁止生成式 AI 主导项目。
2. **国内主流平台主打“云端开发空间 + MCP 适配 + 本土合规”，但高并发协同原语明显滞后**：腾讯 **CNB (`cnb.cool`)** 凭借 `.cnb.yml` 声明式环境、秒级远程开发与 **CodeBuddy NPC** 最接近云原生 Agent 体验；**阿里云效 Codeup** 与 **Gitee** 依托官方 MCP Server 与 AI 代码评审补齐基础闭环；**AtomGit 与 GitCode** 于 2025 年 11 月宣布深度融合，打造“开源+AI”一体化基础设施。然而国内四大平台普遍**未原生提供 Merge Queue（合并队列）与 Stacked PRs（叠栈式变更）**，面对 AI 高并发产出 PR 时仍依赖传统保护分支卡点与人工/半自动合并。
3. **AI-Native 外围平台揭示了传统 Forge 的结构性短板，但也迎来剧烈洗牌与并购潮**：Graphite 以 **Stacked PRs + Stack-Aware Merge Queue + AI Review** 直击评审与主干队列痛点，并于 2025 年 12 月被 Cursor 收购；Cursor 自身在 2026 年底被 SpaceX/xAI 收购后更名为 **Grok Build** 并捆绑 **The X Subscription**；Google **Jules** 在 2026 年底关停并整合进 **Google Antigravity**；OpenAI Codex、Claude Code（Web/Cloud & Routines）、Devin、Factory 与 CodeRabbit/Greptile/Qodo 则全面转向隔离云沙箱、Token/Credit 计量与 MCP 双向互通。

---

## 一、三大阵营结构化横向对比

### 1.1 国际主流线上托管平台对比矩阵

| 平台 | 核心 AI 工作流与后台 Agent | AI Code Review 机制 | 并发协作（Stacked PR / Merge Queue） | 云端沙箱 / 算力底座 | MCP / API 与 BYO-LLM | 定价模式（2025–2026 最新） | 自托管 / 数据隐私与合规限制 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **GitHub** | **Copilot Coding Agent**（Issue 异步转 PR）；**Agent HQ**（统一调度 Copilot、Claude、Codex 等第三方 Agent） | **Copilot Code Review**：基于 Actions 沙箱与仓库上下文分析 Diff、多行修复建议、自审闭环 | 原生 **Merge Queue**（仅限组织公开仓与 GHEC 私有仓，不支持 Team 私有仓）；**Rulesets**；无原生 Stacked PR UI | **GitHub Actions** 临时 Runner；**Codespaces**（Dev Container 按核时计费，2 核 $0.18/h 起） | 官方 **GitHub MCP Server**（取代 2025-11 弃用的 App Extensions）；支持 **BYOK**（不消耗 Copilot 额度） | 转向 **AI Credits**（$0.01/credit）：Free $0 / Pro $10 / Pro+ $39 / Max $100 / Business $19/人 / Enterprise $39/人；Actions 托管机最高降价 39% | **GHEC + Data Residency**（`GHE.com` 欧盟/美/日/澳推理与存储驻留）；自托管 **GHES** 缺乏云端 Agent HQ 完整沙箱能力 |
| **GitLab.com** | **Duo Agent Platform**（19.x 周期强化，多角色自主 Agent 与 Foundational Flows）；外部 Agent 接入 | **Code Review Flow**：CI Runner（`gitlab--duo`）执行，可自动审 MR、基于 `AGENTS.md` 对话与授权合入 | 原生 **Merge Trains**（Premium/Ultimate，可强制防绕过）；`glab stack`（实验性）+ 原生栈式 MR 导航（最多 20 链） | CI/CD Runners（共享或自建），无独立面向开发者的 Codespaces 类重型云 IDE | **GitLab MCP Server**（OAuth 2.0、管理员可关 DCR 并做工具级白名单）；支持 **Duo Self-Hosted** 接入开源权重模型（Devstral/GLM/Kimi 等） | 取消固定价 Duo Pro/Enterprise；改为 **GitLab Credits**（$1/credit）：Premium $29/人/月含 12 推广积分（部分文档/过渡期为 8）、Ultimate 含 24 积分（过渡期为 16）；**Lite** Code Review Flow 固定 **0.25 credits/次**，**Standard** 按模型用量浮动 | 支持 **Self-Managed / Dedicated + Duo Self-Hosted** 私有化 AI Gateway 与气隙部署，数据驻留能力强 |
| **Bitbucket Cloud** | **Atlassian Rovo** 与 **Teamwork Graph** 联动 Jira 验收标准；Pipelines 自然语言生成/修复 YAML；Rovo Dev 独立产品已 EOL | **Code Reviewer**（原 Rovo Dev Code Review）：自动核对 Jira 验收条件与自定义规则，提供一键修复 | 原生 **Merge Queues** GA（Standard/Premium）+ `merge-queues` Pipeline；严格 **Merge Checks**（Premium 强制阻塞）；无原生 Stacked PR | **Bitbucket Pipelines** 容器 Runner，无独立云端编码沙箱 | 支持 Atlassian MCP 对接外部 Agent（Claude/Cursor/Codex）；暂不支持面向个人的通用 BYO-LLM | 2026-10 平台涨价 ~10%（取消 5 人起购）；2026-12-03 起 **Rovo Credits** 计量（Standard 25/人/月、Premium 70/人/月，超额 $0.01/credit） | **Bitbucket Data Center** 获得 Atlassian 2029 DC 停服大限的**特殊豁免**（推出 Hybrid License），但原生 Rovo/Teamwork Graph 仅限 Atlassian Cloud |
| **Azure DevOps** | **GitHub Copilot App / Coding Agent** 集成 Azure Repos（Public Preview）：自动开分支、提 PR、**Agent Merge** 响应评审并修复 CI | **Copilot Code Reviews for Azure Repos**（GA）：Lite/Balanced 两档深度、支持组织/仓库自定义指令 | 支持传统分支构建验证与 Auto-Complete；**原生缺失 Merge Queue 与 Stacked PRs** | 依赖外部或 GitHub Actions Runner；自身 **Azure Pipelines** 主打微软托管/自托管并发 Job | 支持远程 MCP Server 与 Copilot 扩展接入 Azure Repos；未提供独立的开源自托管 AI Gateway | Basic **$6/人/月**（前 5 人免费）；Pipelines 按并发计费（$40/并发 Job 不限时）；Copilot 评审按 **Azure AI Credits**（$0.01/credit；第三方估算约 $0.05–$1+/次）直接计入 Azure 账单 | 提供自部署 **Azure DevOps Server**，但 Copilot Coding Agent 与云端 AI 评审高度绑定 GitHub/Azure 云基础设施 |
| **Codeberg** | **主动拒绝 AI 工作流**：无内置 AI Agent；通过服务条款禁止生成式 AI 主导项目 | 无内置 AI Review；明确反对低质量 AI 批量 PR 消耗维护者精力 | 继承 **Forgejo** 标准 PR 工作流；无原生 Merge Queue 与 Stacked PRs | 共享 **Woodpecker CI** 与 **Forgejo Actions**（受公平使用配额与人工审批限制） | 兼容 Forgejo API（无官方 AI MCP 托管服务）；严格禁止数据用于 AI 模型训练 | **纯非营利捐赠驱动（$0）**：仅限开源 FOSS 项目，禁止托管商业/私有闭源项目（仅提供少量安全禁运私有空间） | 德国非营利组织 `Codeberg e.V.` 托管；商业或 AI 重度工作流需自行自托管 **Forgejo** |
| **Hugging Face Hub** | 面向 ML 资产的协作中心，非通用代码 Agent 编排平台；通过 **HF Jobs** 与 **Spaces** 运行训练/评估/Demo | 轻量级 **Pull Requests & Discussions**（无需 Fork 即可提交模型卡片/权重变更），非传统精细化代码行级 Review 定位 | 无 Merge Queue 或 Stacked PRs（针对模型权重/数据集原子提交优化） | **Spaces**（Gradio/Docker/ZeroGPU）与 **HF Jobs**（云端算力任务调度）；**Xet** 分块去重存储底座 | 官方 **Hugging Face MCP Server**（支持 Claude/Cursor/VS Code 检索模型、论文与 Spaces 工具） | Free $0 / PRO $9/月 / Team $20/人/月 / **Enterprise Hub $500/人/月**（由早年 $50 大幅上调）；Xet 存储公开 $12/TB/月、私有 $18/TB/月（含 CDN 与 Egress） | 公有云为主；支持企业级 Storage Regions（数据地域选择）、SCIM 与审计日志；`xet-core` 与生态工具开源但完整 Hub 平台闭源 |

---

### 1.2 国内主流线上平台对比矩阵

| 平台 | 核心 AI 工作流与后台 Agent | AI Code Review 与知识库 | 并发协作（Stacked PR / Merge Queue） | 云端沙箱 / 开发环境 | MCP / API 与 BYO-LLM | 定价模式（2025–2026 最新） | 私有化部署与合规能力 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **CNB (`cnb.cool`)**（腾讯） | **CodeBuddy NPC**（云端智能体，在 Issue/PR 评论区 `@CodeBuddy`/`@npc/...` 多任务并行闭环） | 集成 NPC 自动评审与 **CodeWiki**（向量+ES+LLM 自动生成仓库知识库与文档同步） | 支持保护分支规则与 `git:auto-merge` 插件；**未公开支持原生 Merge Queue 与 Stacked PRs** | **云原生开发**（核心强项）：基于 `.cnb.yml` 与 Dockerfile，“分支即环境”，秒级拉起并支持 IDE 远程直连 | **CNB MCP Server**（STDIO/Streamable HTTP，可查日志、推文件与调度 NPC）；开源/私有化可接自有模型算力 | 社区版免费额度（100GiB 仓库/对象、160 核时构建、1600 核时开发、500 AI Credits）+ 超额按量（CPU ¥0.125/核时、GPU ¥0.5/核时、AI ¥0.05/credit）；企业版 ¥1,024/人/年（100 人起） | **企业版支持腾讯云 VPC 独立私有化部署**、打通企业 OA 与 OAuth 2.0，数据不出内网 |
| **Gitee（码云）** | 外部 Agent 通过 MCP 接入驱动 Issue-to-PR；平台内置“马建仓 AI 助手”辅助研发协同 | **PR 审查助手**（语义级逻辑漏洞与风险预审，结构化变更摘要，定位为人工合入前的第一道防线） | 保护分支**评审模式（Change Request）**支持 `git push` 自动转 PR + **Gitee Go** 门禁；**未原生提供 Merge Queue 与 Stacked PRs** | **Gitee Go** CI/CD 流水线构建环境；无大规模通用云端 Agent 沙箱池 | 官方开源 **`oschina/mcp-gitee`**（含远程端点 `https://api.gitee.com/mcp`）与企业版适配 **`mcp-gitee-ent`** | SaaS 企业版：**标准版 ¥299/人/年**（5 人起，含基础 AI 额度）、**尊享版 ¥499/人/年**；私有化定制报价 | **Gitee Premium 私有化专业版**支持物理隔离内网、混合云、全栈**信创适配**与企业级大模型私有化对接 |
| **阿里云效 Codeup** | **通义灵码 / Qoder CN**（IDE/智能体读工作项、改代码、提 MR）+ **流水线 Flow** 自动化验证闭环 | **Codeup AI 智能代码评审**：支持生成 MR 标题/摘要、行内评论追问与 `.aliyun/code/code_review.yaml` 自定义规约 | **AGit-Flow（`git pr`）/ 推送评审模式** + 保护分支 Check Runs 卡点；**未原生提供 Merge Queue 与 Stacked PRs** | **流水线 Flow** 云端构建/扫描执行器；无类似 Codespaces 的通用云端开发沙箱绑定 | 官方开源 **`alibabacloud-devops-mcp-server`**（支持远程 Streamable HTTP 与本地 npx，打通 Projex/Codeup/Flow/Packages） | 云效基础版 **¥0**（不限人头，含 3000 核分/月、20GiB 存储）；高级版 **¥618/人/年**（5 人起），超额构建约 ¥0.03/核分；灵码 Pro ¥59/月起 | **专有云 / 企业专属版 VPC** 部署（云效整套及通义灵码 VPC 50 席位起），数据不出企业专有网络 |
| **GitCode / AtomGit** | 2025-11 深度融合升级为新一代 **AtomGit**（“开源+AI”一体化协作平台），整合代码/模型/数据集/Agent/算力与华为云码道联动 | **AtomCode AI Review** 等原生插件，官方宣称 PR 提交后 2–3 分钟内自动输出行级审查、修复建议与安全提示 | 常规 PR/分支保护与 AI 流水线（支持大模型评估、vLLM 推理集成）；**未检索到原生 Merge Queue 或 Stacked PRs 文档** | 依托生态伙伴（如华为云等）提供云端算力、推理与构建沙箱底座 | 生态侧适配主流 AI IDE/Agent 与大模型服务（具体标准 MCP Server 文档公开度弱于前三者，待进一步核实） | 开放原子基金会公益定位，公开开源项目及社区活动免费普惠；企业版、私有化与大规模算力服务按华为云/生态方案商业化报价 | 支持面向政企、央国企与开源生态的联合云化及私有部署方案（具体细节需商务定制） |

---

### 1.3 AI-Native 工作流 / 评审 / 后台 Agent 平台对比矩阵

| 平台 | 核心定位 | Issue-to-PR / 后台 Agent | AI Code Review 机制 | 并发 / Stacked Diffs / Merge Queue | 隔离沙箱与安全机制 | MCP / API / BYO-LLM | 定价模式 | 企业私有化与最新状态（2025–2026） |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Graphite** | Stacked PR 工作流 + 合并队列 + AI Review | 与 **Cursor Cloud Agents** 打通，可在网页端 PR 页面直接召唤 Agent 生成/修改 Stack | 原 **Diamond AI** 已演进为 **Graphite AI Reviews / Graphite Chat**，聚焦深层逻辑与自动修复 | **行业标杆**：`gt stack` CLI + 栈感知 **Stack-Aware Merge Queue**（并行/推测性 CI 执行、自动级联 Rebase） | 依托 GitHub/CI 与接入的外部云 Agent 沙箱 | 深度绑定 GitHub（及部分 GitLab 协同能力）；自身非纯托管源码库 | Hobby $0 / Starter ~$20–$25/人/月 / Team ~$40–$50/人/月（含无限 AI Review 与高级队列）/ Enterprise 定制 | SaaS 为主，企业版支持 SSO/审计/AI 隐私控制；**2025-12-19 被 Cursor 收购**，独立运营并深度整合 |
| **CodeRabbit** | 跨平台专业 AI Code Reviewer | **Fix Comments / Fix CI Failures**：可针对未解决评审评论自动拉起编码 Agent 修复 | 跨仓上下文审 Diff + SAST 静态扫描融合 + PR 摘要与对话；支持 `.coderabbit.yaml` 与多语言规约 | 支持 **Stacked PRs 自动修复**（直接提交或输出为叠栈 PR）；不提供 Merge Queue | 临时隔离审查/构建验证环境 | **双向 MCP**：可作为 Client 连外部 Wiki/Jira，也可作为 **MCP Server (`coderabbitai-mcp`)** 供本地 Agent 调用 | Essentials ~$24/人/月 / Team ~$48/人/月 / Advanced ~$72/人/月（年付）+ 用量叠加 | **Enterprise 才提供自托管与 BYO-LLM**，且有较高门槛（通常 **500+ 席位**起） |
| **Greptile** | 全仓图谱级高精度 AI Review | 聚焦高精度低误报评审与问题定位，而非通用全生命周期开发 Agent | 构建全仓库代码依赖图谱（Codebase Graph），识别跨文件调用链破坏 | 关注单 PR 及跨仓影响分析；无独立 Merge Queue | 容器化运行（支持云端及自托管内部隔离环境） | 企业自托管原生支持 **BYO-LLM**（OpenAI 兼容接口、Bedrock、本地模型 + pgvector/Redis） | **无席位费**，纯 Credit 预付计量（$1/credit；Base 1 / Plus 3 / Apex 10 credits） | **支持 Enterprise Docker/K8s 全气隙（Air-gapped）自托管**，合规弹性远高于一般 SaaS 评审工具 |
| **Qodo / PR-Agent** | 企业代码质量治理、测试生成与 PR 评审 | 侧重 IDE 与 PR 阶段测试生成、规范校验与修复建议（非通用长时间后台运维 Agent） | 基于组织规则（Jira 需求合规、契约检查）的深度 Review 与自动化测试补全 | 无原生 Merge Queue；支持精细化 Commit/PR 范围审查 | 云端服务或客户自建 Runner/容器 | 支持 **MCP Server 模式**；开源核心 **PR-Agent** 原生基于 **LiteLLM / Ollama 支持 BYO-LLM** | 托管版无席位费，按 **Workspace 共享额度池**（Pro Team $30/月起，已取消永久免费托管版）；**PR-Agent 完全免费开源**（Apache 2.0/MIT） | 托管版 Enterprise 支持单租户/VPC/BYOK（30+ 人起）；开源 **PR-Agent 可零门槛完全自托管与本地推理** |
| **OpenAI Codex Cloud** | 多端融合 Agent 生态（CLI/IDE/Web/云沙箱） | 原生云端异步任务委托：克隆 GitHub 仓、编写代码、跑测并提交 PR | `@Codex` / `@codex security review` 自动与交互式 PR 审查，结合 **`AGENTS.md`** 只抓高优 P0/P1 缺陷 | 支持多任务异步执行；无原生 Merge Queue，依赖 GitHub PR 合入流 | **隔离云 VM 沙箱**：严格限制写路径；默认**禁用公网出站**，可通过 `config.toml` 配白名单代理 | 开源 CLI（`openai/codex`）；支持 API Key 直连（但 API 模式不含 GitHub 云端 PR 自动审查） | 捆绑 ChatGPT 订阅：Free $0 / Go $8 / Plus $20 / Pro $100–$500 / Business $20–$25+/人 / Enterprise 定制；或 API 按 Token 计费 | 企业版承诺不用业务数据训练、支持 SCIM/EKM/数据驻留与可控沙箱网络白名单；**不可完全私有化离线部署模型推理** |
| **Claude Code (Web / Cloud)** | 跨端持续运行的自主工程 Agent + Routines | `claude.ai/code`、`claude --cloud`、移动端异步接力；**Routines** 支持 Cron/Webhook/API 自动触发任务与修 PR | 可在云沙箱自动监控并修复 PR Check 失败或评审意见，形成端到端修复闭环 | 支持本地与云端会话双向接力（Teleport）；无原生 Merge Queue，依赖 GitHub | **隔离云容器/VM**：通过安全代理隔离 Git 凭证与签名密钥，防止沙箱内脚本窃取 Token | 原生支持 MCP 生态；支持接入企业自托管环境池与云厂商网关 | 订阅共享池（Pro $20 / Max $100 / Ultra $200 / Team / Enterprise $20/人+API 实算），`Claude Code on the Web / Routines` **免收云 VM 算力费**；另有服务端 API 产品 **Claude Managed Agents** 按 Token 另加 **$0.08/活跃会话小时** | 可运行在 **AWS Bedrock / Google Vertex AI / Microsoft Foundry** 及企业自有执行池内，满足高合规代码不出云边界要求 |
| **Google Jules** | （**已进入关停退场**）GitHub 异步 VM Agent | 曾支持 GitHub Issue 打标 `"jules"`、CLI 与 API 异步生成方案、跑测并提 PR | 展示规划 Plan 与代码 Diff 供人类审阅合入 | 按滚动 24 小时任务配额并发（Free 3 / Pro 15 / Ultra 60 并发）；无 Merge Queue | 每任务拉起短生命周期隔离 Ubuntu 云 VM，任务结束即销毁 | 曾提供 `jules` CLI 与 API，绑定个人 `@gmail.com` 账号 | 曾捆绑 Google AI 订阅：Free（15 任务/天）/ Pro $19.99（100 任务/天）/ Ultra $99.99–$199.99（300 任务/天） | **重大退场动态**：2026-10-29 公告停服，2026-11-11 转为只读，**2026-12-31 彻底下线**并整合至 **Google Antigravity** |
| **Devin (Cognition)** | 端到端云端自治“数字工程师” | **Devin Cloud / Desktop / CLI** 接收 Slack/Linear/Issue 任务，在独立 VM 编写、测试并提交 PR | **Devin Review 2.0**：大幅优化单次成本（降至约 **$0.25–$0.75/PR**），联动 **DeepWiki** 仓库架构索引 | Max 版支持最高 10 个云会话并发；主要对接 GitHub/GitLab PR 流程，无原生 Merge Queue | 每个任务配备独立 VM（含 Shell、编辑器、浏览器与 Git 工具链） | 官方 **MCP Server (`mcp.devin.ai`)**（基于 `cog_` Token 管理会话与知识库） | 取消早年 $500 起步门槛：Free $0 / Pro $20 / Max $200 / Teams $80 起 / Enterprise 定制（ACU 计量） | “大脑（Brain）”推理层驻留 Cognition 云端，企业版支持 **VPC 部署“Devbox”执行沙箱**与 SAML/OIDC，暂不支持纯离线全栈私有化 |
| **Factory (Droids)** | 企业级自治软件工程 Agent 矩阵 | **Droids** 横跨 CLI、桌面端、IDE、Web、CI/CD、Slack/Teams/Jira/Linear 执行端到端 Issue-to-PR | 原生支持 PR Review、基于 Markdown 定义 **Custom Droids** 执行特定审查与测试准则 | 支持长时自治 **Missions** 任务流；无自有 Forge 层 Merge Queue | 云端托管 **Droid Computers** 或内部隔离容器 | 原生支持 **MCP**；支持多模型路由与 **BYOK**（Free 层即可自备 OpenAI/Anthropic/OpenRouter Key） | Free (BYOK) / Pro $20 / Plus $100 / Max $200 / Teams（底费+约 $40–$60/人）/ Enterprise 定制；含 *Droid Core* 开源权重降级兜底 | **Factory Private** 支持**气隙（Air-gapped）部署**、零数据留存、SOC 2/ISO 27001 合规，企业私有化与 BYOK 友好度极高 |
| **Cursor (现 Grok Build)** | AI 原生编辑器 + 云端 Agent + PR BugBot | **Cloud Agents**（原 Background Agents）：隔离 VM 内自主编辑、跑测、录屏/截图验证并开草稿 PR | **Bugbot**：跨全库上下文审 PR、支持 `.cursor/BUGBOT.md` 规则与 **Bugbot Autofix** 召唤云 Agent 自动推送修复 | 2025-12 **收购 Graphite**，可在 Graphite 网页端直接呼出 Cloud Agents 迭代 Stacked PRs | 隔离云 VM（Firecracker 微虚机/Tensorlake/Modal）；支持企业 **Self-Hosted Cloud Agents / Team Pools** | 兼容 MCP 生态；支持在客户端或企业池配置第三方模型（按 API 原价预付计费） | 2026-10-12 并入 **The X Subscription**：Free $0 / Plus $8 / **Premium $30**（解锁 Cloud Agents、Bugbot 与 Origin）/ Super $100 / Ultra $200；Bugbot 约 **$1.00–$1.50/次** | **重大变更**：2026 年被 SpaceX/xAI 以 600 亿美元收购，**2026-11-30 正式更名为 Grok Build** 并推出 **Grok Origin** 仓库体验；企业支持自托管执行池 |

---

## 二、阵营一：国际主流线上托管平台深度分析

### 2.1 GitHub：以 Agent HQ 收编多智能体生态，但高并发原语仍锁在企业云高价位

* **核心 AI 工作流演进（从 Copilot Workspace 到 Coding Agent 与 Agent HQ）**：
  * **Copilot Workspace 退场与内化**：GitHub Next 于 2024 年推出的浏览器端规范驱动开发实验产品 **Copilot Workspace** 已于 **2025 年 5 月 30 日正式日落**（[GitHub Next](https://githubnext.com/projects/copilot-workspace/)），其 Issue-to-Plan-to-PR 的核心架构被全面吸收为生产级的 **GitHub Copilot Coding Agent**（[GitHub Blog](https://github.blog/ai-and-ml/github-copilot/whats-new-with-github-copilot-coding-agent/)）。开发者将 Issue 指派给 Copilot 后，系统会在隔离的 GitHub Actions 沙箱中拉起环境、规划并编写代码、运行构建与测试，甚至在提 PR 前先自我运行一次 Copilot Code Review 进行质量清理。
  * **Agent HQ 多智能体编排中心**：在 GitHub Universe 2025 推出并在 2026 年持续落地的 **Agent HQ**（[Welcome Home, Agents](https://github.blog/news-insights/company-news/welcome-home-agents/)），标志着 GitHub 放弃“单一 Copilot 模型独占”战略，转而提供跨 GitHub.com、VS Code、CLI 与 Mobile 的统一“Mission Control”。截至 2026 年，Copilot Pro+ 与 Enterprise 用户可在同一工作流中直接选用 **Anthropic Claude**、**OpenAI Codex** 等第三方 Agent，按任务复杂度动态切换模型（[Pick Your Agent on Agent HQ](https://github.blog/news-insights/company-news/pick-your-agent-use-claude-and-codex-on-agent-hq/)）。
  * **MCP 全面替代 Copilot Extensions**：GitHub 于 **2025 年 11 月 10 日正式弃用**基于 GitHub App 的服务端 Copilot Extensions（[Changelog](https://blog.github.com/changelog/2025-09-24-deprecate-github-copilot-extensions-github-apps/)），全面转向官方维护的 **GitHub MCP Server**（[GitHub Docs](https://docs.github.com/en/copilot/how-tos/copilot-in-your-ide/copilot-for-common-tasks/use-the-github-mcp-server)），使各类本地/云端 Agent 都能以标准化协议读写仓库、Issue、PR 与 Actions 日志。
* **Diff/Review 与高并发协作**：
  * **Copilot Code Review** 在 2026 年 9 月迭代中增强了结构化摘要（区分已解决、未解决与新遗漏问题）、自动随后续提交关闭评论，以及直接移交给 Coding Agent 自动修复的能力（[Changelog](https://blog.github.com/changelog/2026-09-18-copilot-code-review-an-improved-review-experience/)）。
  * **Rulesets 与 Merge Queue 的层级锁**：GitHub 通过 **Rulesets** 替代了早期静态分支保护，并通过 **Merge Queue** 利用 `merge_group` 事件在临时分支（`gh-readonly-queue/`）上串行或批量预合入测试以保障主干绿色（[Merge Queue Docs](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue)）。**关键短板在于：Merge Queue 对私有仓库仅向最高阶的 GitHub Enterprise Cloud 开放，普通 Team 套餐私有仓无法使用**；同时 GitHub 原生 UI 依然缺乏一等公民的 **Stacked PRs** 支持，重度叠栈团队仍需依赖 Graphite 等外部工具。
* **定价、计算基础设施与企业合规**：
  * **计费体系转向 AI Credits**：GitHub 将静态的“Premium Requests”倍率计费重构为按 Token 折算的 **GitHub AI Credits（$0.01/credit）**，内联补全维持不限量，而对话、Agent、Code Review 等按实际消耗扣减月度额度（Pro $10/月含 1,500 credits；Pro+ $39/月含 7,000 credits；Max $100/月含 20,000 credits；Business $19/人/月含 1,900 credits；Enterprise $39/人/月含 3,900 credits）（[Copilot Plans](https://github.com/features/copilot/plans)、[AI Credits Docs](https://docs.github.com/copilot/concepts/billing/usage-based-billing-for-organizations-and-enterprises)）。
  * **Actions 与 Codespaces**：GitHub Actions 在 2025 年底宣布对托管 Runner 最高降价 **39%** 并无限期搁置对私有自托管 Runner 加收平台控制费的计划（[Actions Pricing Changelog](https://blog.github.com/changelog/2025-12-16-coming-soon-simpler-pricing-and-a-better-experience-for-github-actions/)）；Codespaces 按核时计费（2 核 $0.18/h 起，存储 $0.07/GB-月，组织账户无免费小时额度）（[Codespaces Billing](https://docs.github.com/en/billing/concepts/product-billing/github-codespaces)）。
  * **BYOK 与数据驻留**：支持在客户端接入自有 OpenAI/Anthropic/Ollama 等模型密钥且**不扣减 GitHub AI Credits**（[BYOK Docs](https://docs.github.com/en/copilot/concepts/models/bring-your-own-key)）；对于强合规客户，GitHub 主推基于 `GHE.com` 独立子域的 **GitHub Enterprise Cloud with Data Residency**（欧盟、美、日、澳区域内存储与 AI 推理隔离）（[Data Residency Docs](https://docs.github.com/enterprise-cloud@latest/admin/data-residency/about-github-enterprise-cloud-with-data-residency)），而传统纯本地 **GHES（GitHub Enterprise Server）** 在云端 Agent HQ 与沙箱编排方面明显滞后于 GHEC。

### 2.2 GitLab.com：最完整的私有化与叠栈追赶者，全面转向用量积分计费

* **核心 AI 工作流（Duo Agent Platform 与 MCP Server）**：
  * GitLab 将早期辅助问答与实验性 Duo Workflow 整合升级为 **GitLab Duo Agent Platform**（[GA Blog](https://about.gitlab.com/blog/gitlab-duo-agent-platform-is-generally-available/)、[Docs](https://docs.gitlab.com/user/duo_agent_platform/)），内置 Planner、Security Analyst、CI/CD Expert 与 **Code Review Flow** 等 Foundational Flows（[Code Review Flow Docs](https://docs.gitlab.com/user/duo_agent_platform/flows/foundational_flows/code_review/)），以带有 `gitlab--duo` 标签的 CI Runner 执行深度跨文件扫描，并可按授权自动批准或打回 MR。
  * **GitLab MCP Server**（随 GitLab 19.x 周期成熟并正式 GA）为 Claude Code、Cursor 等外部 Agent 提供标准化的 Issue、MR Diff、流水线日志与 Merge Train 调度接口，并内置严格的 OAuth 2.0 治理与工具级（Always Allow/Ask/Deny）审计能力（[MCP Server Docs](https://docs.gitlab.com/user/model_context_protocol/mcp_server/)）。
* **Diff/Review 与高并发协作**：
  * 在传统三大 Forge 中，GitLab 的并发合并与叠栈原语最接近现代要求：**Merge Trains**（Premium/Ultimate 专属）提供带强制防绕过开关的串联预验证队列（[Compare](https://about.gitlab.com/compare/gitlab-vs-github/)）；同时 GitLab 已提供实验性 CLI 工具 **`glab stack`** 与原生的 **Stacked Merge Requests** 链式导航界面（支持最多 20 个级联 MR）（[Stacked MR Docs](https://docs.gitlab.com/user/project/merge_requests/reviews/stacked_merge_requests/)）。
* **定价、数据隐私与企业合规**：
  * **取消固定席位附加费，转向 GitLab Credits**：GitLab 已停止销售按固定席位计费的 Duo Pro（$19/月）和 Duo Enterprise（$39/月），全面改为基于 **GitLab Credits（$1/credit）** 的用量计量模式（[Introducing GitLab Credits](https://about.gitlab.com/blog/introducing-gitlab-credits/)、[GitLab Credits Docs](https://docs.gitlab.com/subscriptions/gitlab_credits/)）：现行公开推广配额为 Premium（$29/人/月）含 **12 credits/人/月**、Ultimate 含 **24 credits/人/月**（部分企业过渡/降额方案对应 8 与 16 credits）。需特别区分评审模式的定价差异：**0.25 GitLab Credits（$0.25/次）固定单价仅适用于 Lite 模式（Lite Reviews）**——在评审前收集限定范围上下文；而支持动态深层检索的 **Standard 模式（Standard Reviews，Beta）** 则按实际模型与用量倍率浮动计费，高并发场景需防范成本上浮。
  * **私有化最大亮点——Duo Self-Hosted**：GitLab 19.0 起进一步强化 **GitLab Duo Self-Hosted**，允许在 Self-Managed 或 GitLab Dedicated 实例旁独立部署 AI Gateway，并直接支持接入 Devstral、GLM、Kimi 等开源权重模型或 Amazon Bedrock（[GitLab 19.0 Release](https://docs.gitlab.com/releases/19/gitlab-19-0-released/)），成为少数能在**完全可控基础设施上跑通完整 AI DevSecOps 闭环**的主流平台（代价是极重的组件栈运维复杂度）。

### 2.3 Bitbucket Cloud：Rovo Dev 独立退场，融入 Atlassian Teamwork Graph 生态

* **核心 AI 工作流**：Atlassian 宣布将独立的 **Rovo Dev** 订阅产品终止生命周期（EOL），把核心代码评审与开发能力合并进 **Jira / Teamwork Collection** 订阅体系（[Rovo Dev Pricing/EOL](https://www.atlassian.com/software/rovo-dev/pricing)）。原 Rovo Dev 代码评审更名为 **Code Reviewer**，最大差异化优势是利用 **Teamwork Graph** 自动将 PR Diff 与关联的 Jira Issue 验收标准（Acceptance Criteria）和 Confluence 设计文档比对；Bitbucket Pipelines 则提供自然语言生成 `bitbucket-pipelines.yml` 及一键纠错功能。
* **并发协作体验**：Bitbucket Cloud 已正式推出 **Merge Queues（GA）**（面向 Standard 与 Premium 工作区），配合 `merge-queues` 专用流水线分支实现有序队列验证（[Atlassian Blog](https://www.atlassian.com/blog/bitbucket/unlocking-efficiency-with-merge-queues-in-bitbucket-cloud-now-ga)）；同时通过 **Merge Checks**（Premium 强制阻塞）管控合入质量。但仍**缺乏原生 Stacked PRs 支持**，也缺少自托管轻量化云端开发沙箱。
* **定价与 Data Center 退场博弈**：2026 年 10 月 Atlassian 上调云端全线产品目录价约 10%（同时取消 Bitbucket Cloud 5 人最低起购限制），并于 **2026 年 12 月 3 日正式执行 Rovo 用量计费**（Standard 含 25 Rovo credits/人/月、Premium 含 70 credits/人/月，超额 $0.01/credit，Code Reviewer 属高消耗交互，按 PR 大小、仓库体量与触发频率浮动扣减）（[Code Reviewer Credits Docs](https://support.atlassian.com/rovo/docs/how-code-reviewer-uses-rovo-credits/)）。值得关注的是，尽管 Atlassian 官宣 Jira/Confluence **Data Center 将于 2029 年 3 月 28 日彻底 EOL**，但因大量企业强烈抵触将核心源码迁移上云，**Bitbucket Data Center 获得了特殊豁免并推出 Hybrid License**，只是原生 Rovo AI 与 Teamwork Graph 依然锁死在 Atlassian Cloud（[Data Center EOL](https://www.atlassian.com/licensing/data-center-end-of-life)）。

### 2.4 Azure DevOps：借助 Copilot 延续生命力，但演进重心彻底让位 GitHub

* **AI 工作流与定价模式**：微软并未在 Azure Repos 内部自研平行 AI 引擎，而是将 **GitHub Copilot Code Review for Azure Repos** 全面 GA，并推出 **GitHub Copilot App / Coding Agent** 对接 Azure Repos 的公开预览（支持自动开分支、提 PR 及通过 **Agent Merge** 自动响应评审意见与修复 CI）（[Copilot Code Review GA](https://devblogs.microsoft.com/devops/copilot-code-reviews-for-azure-repos-is-generally-available/)、[Copilot App Preview](https://devblogs.microsoft.com/devops/azure-devops-integration-with-the-github-copilot-app-public-preview/)）。该能力按 **Azure AI Credits（$0.01/credit）** 直接计入组织的 Azure 订阅账单（第三方估算单次评审约 $0.05–$1.00+，私有仓另消耗 Actions 分钟数）（[Microsoft Learn](https://learn.microsoft.com/en-us/azure/devops/repos/git/copilot-code-reviews?view=azure-devops)）。Azure DevOps 基础席位维持低价（Basic **$6/人/月**、前 5 人免费），Pipelines 按并发 Job（$40/并发 Job 不限时）计费。
* **结构性短板**：Azure Repos 至今**缺乏类似 GitHub 的原生 Merge Queue 策略与原生 Stacked PRs**，高并发主干合入仍依赖传统构建过期策略与 Auto-Complete，容易引发频繁重新排队与竞态失败。其定位本质上是微软为存量 Azure/企业客户提供“不迁仓即可用 Copilot”的过渡桥梁，新能力优先供给 GitHub。

### 2.5 Codeberg：非营利开源阵营的“反 AI 过载”样本

* **平台定位与 AI 政策**：由德国非营利协会 `Codeberg e.V.` 运营、基于开源 **Forgejo** 构建的 **Codeberg**（[Wikipedia](https://en.wikipedia.org/wiki/Codeberg)），代表了开源社区对 AI 代码洪流的最强硬反制。面对大量低质量“vibe-coded”项目与自动化垃圾 PR 挤占志愿维护者精力与公益算力，Codeberg 修改服务条款，**明文禁止分享主要由生成式 AI 工具（如 Claude、OpenAI Codex）编写的项目**，同时严正承诺**平台代码与元数据永不用于训练 AI 模型**（[It's FOSS](https://itsfoss.com/news/codeberg-bans-ai-contributions/)、[Values Statement](https://ooo-yay.com/blog/codebergs-ai-ban-is-a-values-statement/)）。
* **工程能力与局限**：完全免费且仅限 FOSS 开源项目（禁止托管商业私有代码），CI 依托共享 **Woodpecker CI** 与 **Forgejo Actions**（受严格公平使用配额与人工审批限制）。虽然 Codeberg 的道德与反滥用立场极具启示意义，但它在工程功能上没有任何原生 AI Agent、MCP 托管服务、Merge Queue 或 Stacked Diffs 支持，无法满足现代商业团队的高并发 AI 研发需求。

### 2.6 Hugging Face Hub：AI 资产时代的新形态 Forge（Git + Xet 底座）

* **存储与版本范式革命（Xet 取代 Git LFS）**：Hugging Face 在 2024 年收购 XetHub 后，于 2025–2026 年将 **Xet** 设为 Hub 的默认大文件存储底座，全面解决传统 Git LFS 按整文件重传导致数十 GB 模型权重（`.safetensors`/Parquet）微调推送极慢的痛点（[Xet Docs](https://huggingface.co/docs/hub/en/xet/index)）。Xet 通过**内容定义分块去重（Chunk-level deduplication）**实现仅上传变更字节块，并推出了无 Commit 同步的 **`hf://buckets/` 存储桶**与轻量 `hf_xet` Python 客户端（[HF Storage](https://huggingface.co/storage)）。
* **协作模型与定价边界**：Hub 内置面向模型/数据集/Spaces 的免 Fork **Pull Requests & Discussions**、交互式沙箱 **Spaces**、计算调度 **HF Jobs**（[HF Hub Docs](https://huggingface.co/docs/hub/en/index)）以及官方 **Hugging Face MCP Server**（让本地 Agent 搜索模型、论文与 Gradio 工具）（[HF MCP Docs](https://huggingface.co/docs/hub/en/agents-mcp)）。但请注意，它并非通用软件工程代码托管平台（缺乏行级复杂代码重构 Review、Merge Queue 与 Stacked Diffs）。值得关注的是其企业定价跃迁：**Team 为 $20/人/月**，而 **Enterprise Hub 已从早年 $50 大幅上调至 $500/人/月**（含 SCIM、审计日志、Storage Regions），叠加公开 $12/TB/月、私有 $18/TB/月（含 CDN 与出网流量）的透明存储计价（[HF Pricing](https://huggingface.co/pricing)）。

---

## 三、阵营二：国内主流线上平台深度分析

### 3.1 腾讯 CNB（云原生构建 `cnb.cool`）：国内最具“云端开发 + Agent 沙箱”基因的平台

* **核心 AI 工作流与云原生环境**：CNB 是国内线上平台中在云端执行底座与 AI 原生工作流方面推进最激进的产品。其以仓库根目录 `.cnb.yml` 和 `Dockerfile` 驱动**“分支即环境”的云原生开发（Cloud Native Development）**，可实现超大仓库数秒级拉起隔离开发空间并支持 VS Code / Cursor 等远程直连（[云原生开发文档](https://docs.cnb.cool/zh/workspaces/intro.html)）。在此底座之上，CNB 推出了内置异步智能体 **CodeBuddy NPC**——开发者在 Issue 或 PR 评论区通过 `@CodeBuddy` 或 `@npc/...` 召唤，即可多任务并行完成从上下文拉取、改代码、更新 **CodeWiki**（基于 LLM + 向量 + ES 的代码知识库）到提交 PR 的闭环（[CNB AI 介绍](https://docs.cnb.cool/zh/ai/intro.html)）。同时生态已配备官方 CLI 工具（[CNB CLI 文档](https://docs.cnb.cool/en/develops/cnb-cli.html)）及支持 STDIO 与 Streamable HTTP 的 CNB MCP Server（如 `cnb-mcp-server` / 社区 `cnb-remote-mcp`）。
* **协同与短板**：CNB 提供保护分支规则与流水线插件 `git:auto-merge`，但**公开文档未体现原生的 Merge Queue（多 PR 联合快照队列验证）与 Stacked PRs（叠栈）支持**。
* **定价与私有化**：社区版采用“**高免费额度 + 透明按量计费**”（每月免费 100 GiB 仓库与对象存储、160 核时构建、1,600 核时云原生开发、500 AI Credits；超额 CPU ¥0.125/核时、GPU ¥0.5/核时、AI Credits ¥0.05/credit）（[CNB 定价](https://docs.cnb.cool/zh/pricing.html)）。企业版支持在**腾讯云专有 VPC 内独立私有化部署**，100 用户起售，参考授权费为 **¥1,024/人/年**（底层云算力与推理资源另计）（[CNB 企业版](https://docs.cnb.cool/zh/enterprise.html)）。

### 3.2 Gitee（码云）：深耕企业私有化/信创与标准化 MCP 生态

* **核心 AI 工作流**：开源中国官方推出了 **`oschina/mcp-gitee`**（官方仓库：[oschina/mcp-gitee](https://gitee.com/oschina/mcp-gitee)，同时提供官方远程 MCP 端点 `https://api.gitee.com/mcp` 及面向企业版的 `mcp-gitee-ent`），使 Cursor、Claude 等工具可直接管理 Gitee 仓库、Issue 与 PR；平台侧提供 **PR 审查助手**（马建仓 AI 助手团队成员），将静态规则与大模型语义理解结合进行变更意图解析与风险预审（[PR 审查助手文档](https://help.gitee.com/enterprise/ai/ai_teamates/pr-review-bot)）。但平台自身**尚未形成类似 GitHub Copilot Coding Agent 的全自动云端 Issue-to-PR 沙箱集群**。
* **协同与短板**：除标准保护分支外，Gitee 沿用并优化了在国内大厂广受欢迎的**保护分支评审模式（Change Request）**——无直推权限的成员向保护分支 `git push` 时自动创建/更新 PR（[评审模式文档](https://help.gitee.com/enterprise/code-manage/%E4%BB%A3%E7%A0%81%E8%AF%84%E5%AE%A1/Change%20Request/%E4%BF%9D%E6%8A%A4%E5%88%86%E6%94%AF-%E8%AF%84%E5%AE%A1%E6%A8%A1%E5%BC%8F%E4%BB%8B%E7%BB%8D)），配合 **Gitee Go** 实现质量门禁；然而同样**缺少原生 Merge Queue 与 Stacked PRs**。
* **定价与私有化**：SaaS 企业版维持亲民席位定价（标准版 **¥299/人/年**、尊享版 **¥499/人/年**，5 人起购，含基础 AI 额度）（[Gitee 资费](https://help.gitee.com/enterprise/billing/service-package)）；其最强壁垒在于 **Gitee Premium 私有化专业版**，成熟适配物理隔离内网、全栈信创环境及政企金融安全合规，并支持与企业私有大模型对接。

### 3.3 阿里云效 Codeup：全链路 DevOps MCP + 通义灵码 / Qoder 协同闭环

* **核心 AI 工作流**：阿里云采取“**端内智能体（通义灵码 / Qoder CN）+ 官方开源 DevOps MCP Server + Codeup 云端 AI 评审 + Flow 流水线**”的四段式组合拳。阿里云官方开源并托管的 **`alibabacloud-devops-mcp-server`** 支持免本地安装的远程 Streamable HTTP 与本地 `npx` 两种接入方式，完整打通 Projex 需求、Codeup 代码库与 Flow 流水线（[云效 MCP 说明](https://help.aliyun.com/en/yunxiao/developer-reference/cloud-effect-mcp-tool-instructions)）。在合并阶段，**Codeup AI 智能代码评审**可自动生成 MR 标题/摘要、支持评论区多轮追问，并允许通过仓库根目录 `.aliyun/code/code_review.yaml` 注入团队规约以抑制大模型幻觉（[AI 代码评审文档](https://www.alibabacloud.com/help/zh/yunxiao/user-guide/ai-intelligent-code-review)）。
* **协同与短板**：Codeup 同样支持高效的 **AGit-Flow（`git pr`）与推送评审模式**，以及关联 Flow 流水线与三方 Check Runs 的状态卡点，但在公开主文档中**未推出原生的 Merge Queue 与 Stacked PRs 模块**。
* **定价与私有化**：云效基础版免费且不限成员数（含 3,000 核分/月构建、20 GiB 存储），高级版 **¥618/人/年**（5 人起，超额流水线约 ¥0.03/核分）（[云效计费说明](https://www.alibabacloud.com/help/zh/yunxiao/product-overview/billing-description/)）；通义灵码个人专业版 ¥59/月起，并针对大型政企提供 **Enterprise VPC 企业专属版**（50 席位起）与云效整套专有云私有部署（[灵码计费](https://help.aliyun.com/zh/lingma/billing-description)、[灵码文档](https://help.aliyun.com/zh/lingma/)）。

### 3.4 GitCode / AtomGit：国家级开源底座与“开源+AI”一体化整合

* **融合升级与定位**：在开放原子开源基金会主导及 CSDN、华为云等伙伴支撑下，**GitCode 与 AtomGit 于 2025 年 11 月开放原子开发者大会正式完成深度融合并上线新一代 AtomGit 平台**，实现账号体系与开源项目数据全面互通（[OpenAtom 报道](https://www.openatom.org/journalism/detail/Q5U5ZPm9veBs)、[GitCode 文档](https://docs.gitcode.com/docs/help/home/aboutus/)）。
* **AI 与工程能力**：新一代 AtomGit 定位不再只是 Git 代码托管，而是打通“**代码托管 + 大模型 + 数据集 + Agent + 算力服务**”的“开源+AI”一体化平台，集成 **AtomCode AI Review**（官方资料显示可在提交 PR 后 2–3 分钟完成行级检视与风险提示）以及华为云码道等生态智能体，支持在流水线对接 AI 评估与 vLLM 等推理技术（[GitCode 项目文档](https://docs.gitcode.com/docs/help/home/org_project/)）。
* **短板与不确定性标注**：依托开放原子基金会公益属性，基础开源托管与社区活动普惠免费，企业级能力与大规模算力主要依托华为云等伙伴商业化交付；但在 **公开 MCP Server 标准协议支持、原生 Merge Queue 与 Stacked PRs** 等现代 AI 研发细粒度工程接口上，公开技术文档仍较粗略（需进一步核实具体开放进度）。

---

## 四、阵营三：AI-Native 工作流 / 评审 / 后台 Agent 平台深度分析

这一阵营的崛起与激烈分化，恰恰像一面镜子，精准暴露出 GitHub/GitLab/国内传统 Forge 在 AI 时代的结构性缺失。

### 4.1 Graphite：直击“PR 审查拥堵 + 主干并发队列”痛点，并被 Cursor 收入囊中

* **解决的核心缺失**：AI 让单人日产代码量暴增后，传统 Forge 的“单分支巨型 PR + 线性阻塞 Merge Queue”彻底失效。Graphite 通过 **`gt` CLI 推动 Stacked PRs（叠栈式 PR）**——将大功能拆解为层层依赖的小型可审单元，并配合自动化级联 Rebase 与业内最成熟的**栈感知合并队列（Stack-Aware Merge Queue）**（支持并行与推测性 CI 测试，前序未完即可同步测后续栈，极大压降主干阻塞与 CI 算力浪费）（[Graphite Merge Queue](https://graphite.com/docs/graphite-merge-queue)）。
* **AI Review 演进与 Cursor 并购**：原独立 AI 评审品牌 Diamond AI 已升级并入 **Graphite AI Reviews / Graphite Chat**（[AI Reviews](https://graphite.com/features/ai-reviews)）。**2025 年 12 月 19 日，Cursor 正式宣布收购 Graphite**（[Cursor Blog](https://cursor.com/blog/graphite)），随后双方在 Graphite 网页端直接打通了 **Cursor Cloud Agents**——审查者或开发者直接在栈内任意 PR 上下达自然语言指令即可触发后台 Agent 修改整条 Stack（[Graphite Agents Docs](https://graphite.com/docs/agents)）。
* **局限**：定位于叠加在 GitHub/GitLab 之上的工作流增强层，Team 档位约 **$40–$50/人/月**（Hobby 免费、Starter ~$20–$25），无纯自托管方案。

### 4.2 CodeRabbit / Greptile / Qodo：填补“跨仓深度上下文 Review + 治理 + BYO-LLM 自托管”

传统 Forge 自带的 AI Review 早期往往只看孤立 Diff、缺乏仓库符号/调用图谱且与自家商业模型强绑定，催生了三类专业化独立层：
* **CodeRabbit**：主打跨平台（GitHub/GitLab/Bitbucket/Azure DevOps）与全功能开箱即用，将大模型分析与 SAST 静态扫描结合，提供 **Fix Comments / Fix CI Failures**（直接提交或生成 Stacked PR 修复），并率先提供**双向 MCP**（既连外部 Wiki/Jira，又提供 `coderabbitai-mcp` Server 给本地 Agent 查询）（[Autofix Docs](https://docs.coderabbit.ai/finishing-touches/autofix)、[MCP Client](https://docs.coderabbit.ai/connections/mcp-servers)、[MCP Server](https://docs.coderabbit.ai/api/mcp)）。但商业化收费较高（Essentials ~$24 / Team ~$48 / Advanced ~$72 每人每月），且**自托管与 BYO-LLM 仅对 500+ 席位的 Enterprise 客户开放**（[CodeRabbit Pricing](https://www.coderabbit.ai/pricing)、[Self-Hosted Overview](https://docs.coderabbit.ai/self-hosted/overview)）。
* **Greptile**：选择“**全仓库图谱（Codebase Graph）+ 低噪精准度 + 极度灵活的自托管**”路线（[Greptile vs CodeRabbit](https://www.greptile.com/greptile-vs-coderabbit)）。其商业模式彻底抛弃按人头席位收费，改为纯 Credit 计费（$1/credit，按 Base/Plus/Apex 深度分别耗费 1/3/10 credits），且企业版提供完整的 Docker Compose / Kubernetes **气隙（Air-gapped）自托管包，原生接入 OpenAI 兼容接口、AWS Bedrock 与本地开源模型**（[Self-Hosted Greptile](https://www.greptile.com/docs/self-hosting/self-hosted-greptile)）。
* **Qodo（原 CodiumAI）与开源 PR-Agent**：Qodo 专注企业级规则治理、契约合规检查与自动化测试补全，取消永久免费托管版，改为无席位费的 **Workspace 共享额度池**（Pro Team $30/月起，Enterprise 支持单租户/BYOK）（[Qodo Usage](https://docs.qodo.ai/pricing-and-usage)、[Qodo Pricing](https://www.qodo.ai/pricing/)）。同时其开源项目 **PR-Agent**（Apache 2.0/MIT）成为当前自部署团队实现“零供应商锁定 + LiteLLM/Ollama 本地 BYO-LLM AI 评审”的事实开源基座（[PR-Agent vs Qodo](https://theaiagentindex.com/compare/codiumai-pr-agent-vs-qodo)）。

### 4.3 OpenAI Codex Cloud vs. Claude Code (Web/Cloud) vs. Google Jules

这三款大模型原厂的后台 Agent 直接绕开传统 Forge 的浏览器编辑界面，把“Issue/Spec $\rightarrow$ 隔离云沙箱 $\rightarrow$ 跑测验证 $\rightarrow$ 提交/自修 PR”做成了模型厂商自有的云端工作台：

1. **OpenAI Codex Cloud**：
   * 将开源本地 CLI（`openai/codex`）、IDE 插件、桌面端与 **Codex Cloud 沙箱**打通，并通过公开标准 **`AGENTS.md`** 在不同仓库层级定义编译测试指令与审查边界（[Codex Sandbox](https://openai.com/index/inside-the-codex-sandbox/)、[Codex Pricing](https://developers.openai.com/api/docs/pricing)）。
   * **安全沙箱创新与限制**：云端沙箱严格限制文件写权限，默认**完全关闭公网出站（Network Disabled）**以防止提示词注入导致密钥外泄，仅允许管理员通过 `config.toml` 配置域名白名单代理；支持在 GitHub 上通过 `@Codex` 与 `@codex security review` 只拦截 P0/P1 高优问题（[ChatGPT GitHub Docs](https://learn.chatgpt.com/docs/third-party/github)）。定价绑定 ChatGPT 订阅（Plus $20 / Pro $100–$500 / Business $20–$25+ / Enterprise）（[ChatGPT Pricing](https://learn.chatgpt.com/docs/pricing)），但纯 API Key 模式无法使用云端自动 PR Review。
2. **Claude Code（Web / Cloud & Routines）**：
   * 通过 `claude.ai/code`、移动端、桌面端及 `claude --cloud` 实现本地终端与云端 VM 会话的无缝双向切换（合上笔记本后云端继续跑）（[Claude Code on the web](https://code.claude.com/docs/en/claude-code-on-the-web)）。
   * **安全架构与 Routine 自动化**：Anthropic 在云端沙箱采用**凭证隔离代理**设计——真实 Git 令牌与签名密钥绝不进入 Agent 运行的沙箱容器内部，一切 Git 交互通过外部安全边界代理鉴权（[Claude Code Sandboxing](https://www.anthropic.com/research/claude-code-sandboxing)）；2026 年推出的 **Routines** 更进一步支持由 Cron 定时任务、Webhook（如 PR 失败或告警）或 API 自动唤醒云沙箱执行跨库同步与修复（[InfoQ on Routines](https://www.infoq.com/news/2026/05/anthropic-routines-claude/)）。
   * **定价与企业边界**：**Claude Code on the Web / Routines** 在订阅体系下（Pro $20 / Max $100 / Ultra $200）**免收云 VM 算力加价**，与本地 CLI/网页对话共享额度池（[Claude Pricing](https://claude.com/pricing)）；企业版（$20/人/月底座 + API 实算）及通过 **AWS Bedrock / Google Vertex AI / Microsoft Foundry** 或自建执行池落地时可确保代码不出合规边界。需注意区分 Anthropic 另一项面向开发者的服务端 API 产品 **Claude Managed Agents**（托管沙箱与持久会话运行时）——该 API 平台除按标准模型 Token 计费外，另加收 **$0.08/活跃会话小时**（空闲时段不计费），这并非 `Claude Code on the Web` 个人订阅本身的额外收费（[Claude Platform Pricing](https://platform.claude.com/docs/en/about-claude/pricing)）。
3. **Google Jules（已正式进入退场关闭周期）**：
   * 曾作为异步 GitHub VM Agent 的代表，每次任务拉起短生命周期隔离 Ubuntu VM 克隆仓库、运行脚本并生成 Plan 与 PR，按滚动 24 小时配额（Free 15 任务/3 并发、Pro 100/15、Ultra 300/60）计量。
   * **重要状态变更**：Google 于 **2026 年 10 月 29 日正式发布 Jules 退场公告**，于 **11 月 11 日转为只读状态**，并将于 **2026 年 12 月 31 日彻底下线**，全部能力整合归入 **Google Antigravity** 平台统一配额体系（[Jules Turndown Changelog](https://jules.google/docs/changelog/2026-10-29/)、[Google Dev Forum](https://discuss.ai.google.dev/t/jules-discontinuation/197011)）。Jules 的退场也证明了**“脱离开发者主工作台（IDE/CLI）且按独立任务池计费的纯孤立网页 Bot”难以维持高粘性**。

### 4.4 Devin vs. Factory (Droids) vs. Cursor (Cloud Agents & BugBot / Grok Build)

* **Devin（Cognition）**：在 2025–2026 年彻底摆脱了早年 $500/月起步的昂贵门槛，重塑为 **Free $0 / Pro $20 / Max $200（最高 10 并发）/ Teams $80 起 / Enterprise VPC** 的分层体系（[Devin Billing](https://docs.devin.ai/admin/billing/self-serve)）。产品矩阵扩充出 **Devin Review 2.0**（单次 PR 评审成本大幅压缩至 **$0.25–$0.75**）（[Devin Review 2.0](https://devin.ai/blog/devin-review-2)）、代码库自动理解索引 **DeepWiki** 与官方 MCP Server `mcp.devin.ai`（[Devin MCP](https://docs.devin.ai/work-with-devin/devin-mcp)）。但企业自托管受限于其混合架构——“大脑”推理编排层留在 Cognition 云端，仅“Devbox”工作区沙箱支持部署在客户 VPC 内。
* **Factory（Droids）**：目前对大型传统企业最友好的 AI-Native Agent 平台之一。支持基于 Markdown 声明 **Custom Droids**、跨 Slack/Teams/Jira/Linear/CLI/CI 协同及原生 MCP；定价极具开放性——**Free 层即允许 BYOK** 自带 API Key（Pro $20 / Plus $100 / Max $200，超限时用开源权重 *Droid Core* 兜底）（[Factory Pricing](https://docs.factory.com/pricing/individuals)、[Factory](https://factory.com/pricing)）；其 **Factory Private** 支持**全气隙部署、零数据留存与合规审计**，解决了多数纯云端 Agent 无法进军金融/国防级内网的痛点。
* **Cursor（Cloud Agents & BugBot $\rightarrow$ Grok Build & Origin）**：
  * **技术标杆闭环**：Cursor **Cloud Agents** 在隔离云 VM（Firecracker/Modal 等）中不仅能改代码、跑测，还配备浏览器与桌面控制以生成验证视频/截图；**Bugbot**（按量计费约 **$1.00–$1.50/次**）结合 `.cursor/BUGBOT.md` 规则进行全库逻辑检查，并支持 **Bugbot Autofix** 直接召唤云 Agent 自动修复（[Cursor Cloud](https://cursor.com/cloud)、[Cursor Bugbot](https://cursor.com/bugbot)），企业也可部署 **Self-Hosted Cloud Agents** 将计算留在内网（[Self-Hosted Cloud Agents](https://cursor.com/blog/self-hosted-cloud-agents)）。
  * **2026 年底剧烈商业重构**：继 2025 年 12 月收购 Graphite 补齐外环（Outer-loop）协作后，Cursor（Anysphere）于 2026 年被 SpaceX/xAI 以 600 亿美元收购；**2026 年 10 月 12 日并入 The X Subscription**（Free $0 / Plus $8 / Premium $30 才解锁 Cloud Agents 与 Bugbot / Super $100 / Ultra $200，第三方模型需另行预付按 API 原价计费，既有 $20 Pro / 旧 Teams 订户可保留存量方案）（[Introducing The X Subscription](https://forum.cursor.com/t/introducing-the-x-subscription/174450)）；**2026 年 11 月 30 日正式更名为 Grok Build**，并开始推出自有代码托管体验 **Grok Origin**（[Dealroom News](https://dealroom.co/news/177300-spacex-folds-cursor-into-grok-build-after-60b-deal/)）。这一动向清晰预示：**头部 AI 编码工具不再甘于只做 GitHub 的外挂插件，正在反向重构属于 AI 时代的代码仓库本身。**

---

## 五、跨阵营综合洞察：做对了什么 vs. 仍然存在的明显短板

### 5.1 这些云端与 AI 平台已经做对了什么？

1. **确立了“隔离云端微沙箱（MicroVM / Container）+ 非同步后台闭环”标准范式**：从 GitHub Actions Runner、Claude Code 凭证代理隔离 VM、OpenAI Codex 默认断网沙箱到腾讯 CNB `.cnb.yml` 秒级环境，行业已形成共识——**AI Agent 绝不应在开发者裸机宿主机上无约束跑命令**，而应在“带 Git 凭证代理边界 + 可复现构建测试 + 用完即毁”的云沙箱内完成 Issue-to-PR 验证。
2. **用 MCP（Model Context Protocol）与 `AGENTS.md` 打通跨平台互操作协议**：GitHub 弃用专有 Extensions 转向 MCP、GitLab/Atlassian/Gitee/CNB/云效/CodeRabbit/Devin 集体提供官方 MCP Server，以及 `AGENTS.md` 成为事实上的“面向 AI 的仓库 README”，极大降低了外围 Agent 读写 Issue、Diff、CI 日志与自定义规约的集成摩擦。
3. **验证了“Stacked PRs + 栈感知 Merge Queue”是化解 AI 并发拥堵的唯一解**：Graphite（及其被 Cursor 收购后的整合）与 GitLab（`glab stack` + Merge Trains）证明，面对 AI 生成的大体积代码，只有强制拆分为层层依赖的小型可审单元，并借助并行推测式队列，才能同时保住代码审阅质量与主干集成吞吐量。
4. **以“全仓图谱（Codebase Graph）+ 自动化闭环修复”取代了低价值的“行级聊天点评”**：Greptile、Bugbot、CodeRabbit 与 Code Review Flow 均放弃了早期泛泛而谈的风格挑刺，转向结合调用链图谱、SAST、Jira 验收标准，并将评审意见直接一键转化为可跑 CI 的 Fix Commit 或 Stacked PR，把“发现问题”延伸到了“自动闭环修复”。
5. **计费机制正从盲目包月转向精细化资源核算（Credits + 防超支护栏）**：面对 Agent 长链推理巨大的 Token 波动，GitHub（AI Credits）、GitLab（GitLab Credits）、Atlassian（Rovo Credits）、Greptile 与腾讯 CNB（核时 + Credits）几乎全部转向透明的用量货币，并开始提供按次锚点或预算上限告警（如 GitLab Lite Review 固定 0.25 Credits 锚点与预算 Cap）。
6. **Xet 证明了大资产版本控制必须走向“内容分块去重”**：Hugging Face Hub 用 Xet 替代传统 Git LFS，解决了多 GB 模型权重、向量索引、Agent 轨迹产物在频繁迭代下“推拉即灾难”的底层存储瓶颈。

### 5.2 它们仍然存在哪些明显短板？

尽管 2025–2026 年进展迅猛，现存云端与 AI 平台依然暴露出七大深层次缺陷——这些恰恰是下一代开源 / 自托管 AI-Native 代码托管平台的核心切入点：

1. **“写代码—审代码—合并”三环割裂与高阶协作原语的付费墙撕裂**：
   * 在国内四大平台（CNB/Gitee/Codeup/AtomGit）、Azure DevOps 与 Codeberg 上，**原生 Merge Queue 与 Stacked PRs 普遍缺席**；而在 GitHub 上，Merge Queue 对私有仓被锁死在最昂贵的 Enterprise Cloud 套餐；即便是强如 Graphite，也只是依附于 GitHub 生态的外挂工具。**目前仍没有一个原生统一“Stack / 变更意图 / 并发队列 / 沙箱验证”的轻量开源自托管 Forge。**
2. **代码托管与“AI 生产上下文/轨迹”尚未原生版本化统一**：
   * 几乎所有传统 Forge 的最小一等公民仍然是“文本文件的行级 Diff”。Prompt、设计 Spec、Agent 多轮思考与工具调用轨迹（Trajectory）、沙箱验证录像/日志、Eval 评测集以及多个并发候选 Patch 的横向对比，目前全都被丢弃在 PR 评论区文本或第三方 SaaS 后台里，**无法与 Git/VCS Commit 形成原生绑定的可追溯资产**。
3. **“强数据主权/完全离线自托管”与“完整云端 AI Agent 能力”不可兼得**：
   * GitHub Agent HQ/GHEC Data Residency、OpenAI Codex Cloud、Devin Brain、Atlassian Rovo 与 Hugging Face Enterprise Hub（涨至 $500/人/月）全部要求核心编排、模型推理或控制面留在供应商公有云；CodeRabbit 自托管卡在 500 席位高门槛；国内与 GitLab 虽有 VPC/Self-Hosted 方案（如 GitLab Duo Self-Hosted、CNB VPC、云效专有云、Gitee Premium），但普遍**架构极其笨重、昂贵或缺乏前沿多 Agent 沙箱灵活性**。中小企业与隐私敏感团队在开源轻量自托管领域仍缺乏真正开箱即用的选择（目前仅 Greptile 企业版、Factory Private 与开源 PR-Agent 在局部环节突破了这一限制）。
4. **Git 底层并发原语（分支/Worktree 爆炸）未从协议层解决**：
   * 后台 Agent（如多任务并行 NPC、Cloud Agents、Codex 并行会话）动辄拉起数十个并发实验分支，依然直接撞上传统 Git 分支命名污染、Worktree 磁盘占用翻倍、冲突到合并阶段才集中爆发等老问题；目前除 GitLab 的 `glab stack` 外，云端平台几乎**尚未原生拥抱 Jujutsu (`jj`) 等具备“一等公民冲突表示与自动变基/工作区快照”的新一代 VCS 模型**。
5. **Agent 身份体系、细粒度授权与审计颗粒度粗糙**：
   * 多数平台中，后台 Agent 仍通过个人 PAT、OAuth App 或粗粒度机器人账号代跑，**缺乏细粒度的“任务级最小权限（Capability-based）+ 爆炸半径护栏 + 人类/Agent 混合贡献的可验证加密溯源（Provenance）”**；例如在 Azure DevOps 或部分接入 MCP 的平台上，如何精确限制某次会话的写域、网络出站与敏感命令审批仍高度依赖外围胶水配置。
6. **高并发 AI 审查与无限自动修复引发严重的“算力账单焦虑”与“噪声疲劳”**：
   * 按每次触发计费的 Bugbot（~$1–$1.5/次）、Rovo Code Reviewer 或按 Token 扣费的 GitHub/GitLab Credits，在 Agent 高频 Push 或自动修修补补的多轮循环下极易触发费用雪崩（尤其当缺乏“批量防抖/合并评估”策略时）。同时多套 AI Review（Forge 自带 + 外部审查工具）叠加容易产生相互矛盾的评论风暴。
7. **生态剧烈动荡带来的平台迁移与绑定风险**：
   * 2025–2026 年短短两年内，Copilot Workspace 日落、Rovo Dev 独立退场、Google Jules 关停并入 Antigravity、Cursor 收购 Graphite 后又被 SpaceX/xAI 收购更名为 Grok Build 并与 The X Subscription 深度绑定、Hugging Face Enterprise Hub 暴涨十倍——**依赖闭源商业 SaaS 构建核心研发工作流的企业正面临极高的定价突变、产品停服与供应商路线漂移风险**。

---

## 六、核验来源索引（Verified References）

### 国际主流托管平台
* GitHub Copilot Workspace Sunset: https://githubnext.com/projects/copilot-workspace/
* GitHub Agent HQ Launch: https://github.blog/news-insights/company-news/welcome-home-agents/
* GitHub Agent HQ Multi-Agent (Claude & Codex): https://github.blog/news-insights/company-news/pick-your-agent-use-claude-and-codex-on-agent-hq/
* GitHub Copilot Coding Agent Updates: https://github.blog/ai-and-ml/github-copilot/whats-new-with-github-copilot-coding-agent/
* GitHub Copilot Code Review Changelog: https://blog.github.com/changelog/2026-09-18-copilot-code-review-an-improved-review-experience/
* GitHub Copilot Extensions Deprecation (Nov 2025): https://blog.github.com/changelog/2025-09-24-deprecate-github-copilot-extensions-github-apps/
* GitHub MCP Server Docs: https://docs.github.com/en/copilot/how-tos/copilot-in-your-ide/copilot-for-common-tasks/use-the-github-mcp-server
* GitHub Copilot Plans & Pricing: https://github.com/features/copilot/plans
* GitHub AI Credits Usage-Based Billing Docs: https://docs.github.com/copilot/concepts/billing/usage-based-billing-for-organizations-and-enterprises
* GitHub Copilot BYOK Docs: https://docs.github.com/en/copilot/concepts/models/bring-your-own-key
* GitHub Actions Pricing Reduction Changelog: https://blog.github.com/changelog/2025-12-16-coming-soon-simpler-pricing-and-a-better-experience-for-github-actions/
* GitHub Codespaces Billing: https://docs.github.com/en/billing/concepts/product-billing/github-codespaces
* GitHub Merge Queue Docs: https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue
* GitHub Enterprise Cloud Data Residency: https://docs.github.com/enterprise-cloud@latest/admin/data-residency/about-github-enterprise-cloud-with-data-residency
* GitLab Duo Agent Platform GA: https://about.gitlab.com/blog/gitlab-duo-agent-platform-is-generally-available/
* GitLab Duo Agent Platform Docs: https://docs.gitlab.com/user/duo_agent_platform/
* GitLab Code Review Flow Docs: https://docs.gitlab.com/user/duo_agent_platform/flows/foundational_flows/code_review/
* GitLab 19.0 Release (Duo Self-Hosted Models): https://docs.gitlab.com/releases/19/gitlab-19-0-released/
* GitLab MCP Server Docs: https://docs.gitlab.com/user/model_context_protocol/mcp_server/
* GitLab Stacked Merge Requests Docs: https://docs.gitlab.com/user/project/merge_requests/reviews/stacked_merge_requests/
* Introducing GitLab Credits: https://about.gitlab.com/blog/introducing-gitlab-credits/
* GitLab Credits & Code Review Flow Billing Docs: https://docs.gitlab.com/subscriptions/gitlab_credits/
* GitLab vs GitHub (Merge Trains): https://about.gitlab.com/compare/gitlab-vs-github/
* Atlassian Rovo Dev EOL & Transition: https://www.atlassian.com/software/rovo-dev/pricing
* Atlassian Code Reviewer & Rovo Credits: https://support.atlassian.com/rovo/docs/how-code-reviewer-uses-rovo-credits/
* Bitbucket Cloud Merge Queues GA: https://www.atlassian.com/blog/bitbucket/unlocking-efficiency-with-merge-queues-in-bitbucket-cloud-now-ga
* Atlassian Data Center End of Life & Bitbucket Exception: https://www.atlassian.com/licensing/data-center-end-of-life
* Azure DevOps Copilot Code Reviews GA: https://devblogs.microsoft.com/devops/copilot-code-reviews-for-azure-repos-is-generally-available/
* Azure Repos Copilot Code Reviews & AI Credits Docs: https://learn.microsoft.com/en-us/azure/devops/repos/git/copilot-code-reviews?view=azure-devops
* Azure DevOps + GitHub Copilot App Preview: https://devblogs.microsoft.com/devops/azure-devops-integration-with-the-github-copilot-app-public-preview/
* Codeberg Overview: https://en.wikipedia.org/wiki/Codeberg
* Codeberg Bans AI Contributions: https://itsfoss.com/news/codeberg-bans-ai-contributions/
* Codeberg AI Ban Analysis: https://ooo-yay.com/blog/codebergs-ai-ban-is-a-values-statement/
* Hugging Face Xet Storage Docs: https://huggingface.co/docs/hub/en/xet/index
* Hugging Face Storage & Buckets: https://huggingface.co/storage
* Hugging Face Pricing: https://huggingface.co/pricing
* Hugging Face MCP Server Docs: https://huggingface.co/docs/hub/en/agents-mcp
* Hugging Face Hub Docs: https://huggingface.co/docs/hub/en/index

### 国内主流托管平台
* 腾讯 CNB（云原生构建）文档首页: https://docs.cnb.cool/zh/
* CNB 云原生开发文档: https://docs.cnb.cool/zh/workspaces/intro.html
* CNB AI / CodeBuddy NPC & CodeWiki 文档: https://docs.cnb.cool/zh/ai/intro.html
* CNB CLI 文档: https://docs.cnb.cool/en/develops/cnb-cli.html
* CNB 定价文档: https://docs.cnb.cool/zh/pricing.html
* CNB 企业版私有化文档: https://docs.cnb.cool/zh/enterprise.html
* Gitee 企业版资费与套餐: https://help.gitee.com/enterprise/billing/service-package
* Gitee PR 审查助手文档: https://help.gitee.com/enterprise/ai/ai_teamates/pr-review-bot
* Gitee 保护分支评审模式（Change Request）: https://help.gitee.com/enterprise/code-manage/%E4%BB%A3%E7%A0%81%E8%AF%84%E5%AE%A1/Change%20Request/%E4%BF%9D%E6%8A%A4%E5%88%86%E6%94%AF-%E8%AF%84%E5%AE%A1%E6%A8%A1%E5%BC%8F%E4%BB%8B%E7%BB%8D
* Gitee 官方 MCP Server (`oschina/mcp-gitee`, 远程端点 `https://api.gitee.com/mcp`): https://gitee.com/oschina/mcp-gitee
* 阿里云效计费说明: https://www.alibabacloud.com/help/zh/yunxiao/product-overview/billing-description/
* 阿里云效 Codeup AI 智能代码评审: https://www.alibabacloud.com/help/zh/yunxiao/user-guide/ai-intelligent-code-review
* 阿里云效 DevOps MCP Server 文档: https://help.aliyun.com/en/yunxiao/developer-reference/cloud-effect-mcp-tool-instructions
* 通义灵码文档与计费说明: https://help.aliyun.com/zh/lingma/billing-description
* 开放原子 AtomGit 与 GitCode 融合新闻: https://www.openatom.org/journalism/detail/Q5U5ZPm9veBs
* GitCode 平台文档: https://docs.gitcode.com/docs/help/home/aboutus/

### AI-Native 工作流 / 评审 / 后台 Agent 平台
* Cursor Acquires Graphite: https://cursor.com/blog/graphite
* Graphite Stack-Aware Merge Queue: https://graphite.com/docs/graphite-merge-queue
* Graphite AI Reviews: https://graphite.com/features/ai-reviews
* Graphite Agents Integration: https://graphite.com/docs/agents
* CodeRabbit Pricing: https://www.coderabbit.ai/pricing
* CodeRabbit Self-Hosted Overview: https://docs.coderabbit.ai/self-hosted/overview
* CodeRabbit Autofix & Stacked PRs: https://docs.coderabbit.ai/finishing-touches/autofix
* CodeRabbit MCP Connections & Server: https://docs.coderabbit.ai/connections/mcp-servers | https://docs.coderabbit.ai/api/mcp
* Greptile Self-Hosted Docs: https://www.greptile.com/docs/self-hosting/self-hosted-greptile
* Greptile vs CodeRabbit Comparison: https://www.greptile.com/greptile-vs-coderabbit
* Qodo Pricing & Usage: https://docs.qodo.ai/pricing-and-usage | https://www.qodo.ai/pricing/
* Qodo vs Open-Source PR-Agent: https://theaiagentindex.com/compare/codiumai-pr-agent-vs-qodo
* OpenAI Codex Sandbox Architecture: https://openai.com/index/inside-the-codex-sandbox/
* OpenAI API & Codex Pricing: https://developers.openai.com/api/docs/pricing | https://learn.chatgpt.com/docs/pricing
* OpenAI Codex GitHub PR Review Docs: https://learn.chatgpt.com/docs/third-party/github
* Anthropic Claude Code on the Web: https://code.claude.com/docs/en/claude-code-on-the-web
* Anthropic Claude Code Sandboxing: https://www.anthropic.com/research/claude-code-sandboxing
* Anthropic Claude Code Routines: https://www.infoq.com/news/2026/05/anthropic-routines-claude/
* Anthropic Claude Pricing: https://claude.com/pricing
* Anthropic Claude Platform & Managed Agents Pricing: https://platform.claude.com/docs/en/about-claude/pricing
* Google Jules Turndown Changelog (Oct 2026): https://jules.google/docs/changelog/2026-10-29/
* Google Antigravity Migration & Jules Discontinuation: https://discuss.ai.google.dev/t/jules-discontinuation/197011
* Cognition Devin Self-Serve Billing: https://docs.devin.ai/admin/billing/self-serve
* Cognition Devin Review 2.0: https://devin.ai/blog/devin-review-2
* Cognition Devin MCP Server: https://docs.devin.ai/work-with-devin/devin-mcp
* Factory Droids Pricing: https://docs.factory.com/pricing/individuals | https://factory.com/pricing
* Cursor Bugbot & Cloud Agents: https://cursor.com/bugbot | https://cursor.com/cloud
* Cursor Self-Hosted Cloud Agents: https://cursor.com/blog/self-hosted-cloud-agents
* Cursor / SpaceX The X Subscription: https://forum.cursor.com/t/introducing-the-x-subscription/174450
* Cursor Rebrand to Grok Build: https://dealroom.co/news/177300-spacex-folds-cursor-into-grok-build-after-60b-deal/
