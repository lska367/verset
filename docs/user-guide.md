# Verset User Guide

This guide contains the detailed product overview, deployment instructions, and CLI, Git, MCP, API, and operations reference. For a concise introduction and quick start, see the [project README](../README.md).

<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/verset-logo-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="../docs/assets/verset-logo-light.svg" />
    <img alt="Verset — AI-Native Code Hosting &amp; Change Stack Forge" src="../docs/assets/verset-logo-light.svg" width="468" />
  </picture>

  <p>
    <strong>Open-source, AI-native code hosting &amp; human-agent collaboration forge.</strong><br />
    Single static Go binary · Jujutsu (<code>jj</code>) Change Stacks · Zero-Trust MCP (HTTP &amp; stdio) · Reproducible DSSE Verification Bundles
  </p>

  <p>
    <a href="https://github.com/lska367/verset/actions/workflows/ci.yml"><img src="https://github.com/lska367/verset/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="../LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-0969da.svg" alt="License: Apache-2.0" /></a>
    <a href="../go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B_static-00ADD8.svg?logo=go&amp;logoColor=white" alt="Go 1.26+ Static Binary" /></a>
    <a href="../docs/design/02-vcs-and-jj-engine.md"><img src="https://img.shields.io/badge/jj-%E2%89%A50.48.0-8250df.svg" alt="Jujutsu >= 0.48.0" /></a>
    <a href="../docs/design/02-vcs-and-jj-engine.md"><img src="https://img.shields.io/badge/Git-%E2%89%A52.42.0-F05032.svg?logo=git&amp;logoColor=white" alt="Git >= 2.42.0" /></a>
  </p>
  <p>
    <a href="../docs/design/03-mcp-and-api-contracts.md"><img src="https://img.shields.io/badge/MCP-2025--11--25_%7C_2026--07--28_%7C_stdio-1a7f37.svg" alt="MCP Dual-Mode HTTP &amp; stdio Protocol" /></a>
    <a href="../THIRD_PARTY_NOTICES"><img src="https://img.shields.io/badge/Supply_Chain-100%25_Permissive-1a7f37.svg" alt="100% Permissive Dependencies (ADR-004)" /></a>
    <a href="../DESIGN.md"><img src="https://img.shields.io/badge/UI-DESIGN.md_Primer-1f2328.svg" alt="DESIGN.md GitHub Primer UI" /></a>
    <a href="https://github.com/lska367/verset/stargazers"><img src="https://img.shields.io/github/stars/lska367/verset?style=flat&amp;logo=github" alt="GitHub Stars" /></a>
    <a href="https://github.com/lska367/verset/issues"><img src="https://img.shields.io/github/issues/lska367/verset?style=flat&amp;logo=github" alt="GitHub Issues" /></a>
    <a href="../CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-welcome-1a7f37.svg" alt="PRs Welcome" /></a>
  </p>

  <p>
    <a href="#embedded-web-workbench">Web Workbench</a> &middot;
    <a href="#quick-start-with-docker-compose">Quick Start</a> &middot;
    <a href="#cli-reference">CLI</a> &middot;
    <a href="#connecting-git-clients">Git &amp; AGit-Flow</a> &middot;
    <a href="#connecting-mcp-clients">MCP Gateway</a> &middot;
    <a href="#rest-api-observability--events">REST &amp; Metrics</a> &middot;
    <a href="#configuration--systemd">Config</a> &middot;
    <a href="#documentation">Docs</a>
  </p>
</div>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/diff-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/diff-light.png" />
    <img alt="Verset GitHub-Grade Multi-Page Web UI — Change Stack Diff with Agent Trace, Inline SARIF Diagnostics &amp; Suggested Changes" src="../docs/assets/screenshots/diff-light.png" width="100%" />
  </picture>
</p>

**Verset** is an open-source, AI-native code hosting and human-agent collaboration platform licensed under the **Apache-2.0** license.

Designed for 5–50 person AI-native engineering teams and self-hosted developers, Verset replaces loose Branch-PR workflows with four natively linked primitives — backed by a complete single-node code forge:

1. **Intent / Spec (`Intent`)** — Task specifications, repository rules (`AGENTS.md`), structured multi-step implementation plans, and **HITL-1 Plan Gate** approval snapshots before write scopes are unlocked.
2. **Stable Change Stack (`ChangeStack` & `Change`)** — Jujutsu (`jj`) concurrency semantics anchored on immutable `jj_change_id` values, first-class conflicts, explicit rebase onto trunk, Best-of-N candidate selection, threaded inline suggested changes, and operation-log recovery — while maintaining 100% standard `git` HTTP/SSH, AGit-Flow, and read-only Code Browser/Blame/Compare/Archive compatibility.
3. **Agent Run / Trajectory (`AgentRun`)** — Structured `OpenTelemetry GenAI` (`gen_ai.*`), OTLP/HTTP JSON trace ingestion, and `Agent Trace` line-level provenance with content-addressed blob storage and persistent per-repo memory (`repo_memory_entries`).
4. **Reproducible Verification (`VerificationBundle`)** — Evidence bundles bound to `(change_id, tree_sha)` with environment digests, SARIF 2.1.0 inline diff annotations, Cobertura XML coverage reports & deltas, flaky tracking, Ed25519 **`in-toto` DSSE v1** cryptographic attestations, and isolated sandbox adapters (`rootless_container` with SSRF-hardened `allowlist_proxy`, `dagger`, `external_webhook`).

---

## Embedded Web Workbench

Verset bundles a zero-external-dependency, GitHub Primer-inspired multi-page SvelteKit SPA directly inside the static Go binary (`//go:embed all:build`), styled from [DESIGN.md](../DESIGN.md) with Light default and Light/Dark theme polarity, clean History API routing, a global **`⌘K` / `/` Command Palette**, slide-over **Global Navigation Drawer**, dual-mode **Cookie Session (`verset_session` + `X-CSRF-Token`) / Human PAT (`vsp_*`)** authentication, and a real-time **SSE Notifications inbox** (`/api/v1/events/stream`).

### Global Platform Surfaces

- **Home Dashboard (`/`)** — 3-column GitHub-style command center with Top Repositories & Organizations rail, KPI strip (repositories, pending HITL-1/2 gates, tainted tokens, 24h GenAI spend), unified Activity & Agent Run feed, Needs Your Review queue, Coding Agents & Taint radar, and Inbox preview.
- **Coding Agent Mission Control (`/agents`)** — Cross-repository operations hub featuring live KPIs, prioritized **HITL-1 Plan Gate & HITL-2 Stack Review Queue**, **Taint Radar & Capability Tokens** (with live token/USD quota meters and one-click operator untaint/revoke), **Agent Fleet** management, and a one-click **Connect Kit** (Claude Code, Cursor/VS Code, Codex/MCP `2026-07-28`, local `stdio`, and AGit push snippets).
- **Repositories Directory (`/repositories`) & Global Search (`/search`)** — Full directory with visibility/organization/archive/sort filters plus unified cross-repository search across **Code, Repositories, Change Stacks, Intents, Organizations, and People** (also reachable anywhere via `⌘K` / `/`).
- **Organizations & Nested Teams (`/orgs`, `/orgs/:org`)** — Multi-org directory and dedicated organization workspaces with Repositories, People, hierarchical **Nested Teams** tree (`parent_team_id`) with per-repo permission grants, and Organization Settings.
- **People Directory (`/people`, `/people/:username`), Notifications (`/notifications`), Account Settings (`/settings`) & Global Audit (`/audit`)** — Human operator directory, user profiles, filterable notifications inbox, self-service profile/password/SSH keys/`vsp_*` PAT management, and global admin immutable audit ledger.

### Repository Workspace (`/:owner/:repo` — 7 GitHub-Style Tabs)

1. **Code** — 2-column GitHub Code Browser with branch/tag ref switcher, `<> Code` Clone/SSH/AGit/MCP popover, syntax-highlighted file viewer & XSS-safe rendered `README.md`, **About & Coding Agent Context sidebar** (`AGENTS.md`, `CODEOWNERS`, Repo Memory, latest stable/immutable release), line-by-line `git blame`, commit history, `base..head` compare diff, `.tar.gz`/`.zip` archive downloads, lexical code search, and persistent `Repo Memory` editor.
2. **Intents** — Spec Markdown rendering, linked Best-of-N `ChangeStack` jumps with side-by-side comparison trigger, interactive **Multi-Step Plan Editor** (`order`, `title`, `rationale`, `files`, `depends_on_orders`), and **HITL-1 Plan Gate** unlocking scoped agent write globs.
3. **Change Stacks** — Visual **Stack Graph (`jj` spine)**, **Authorship & Agent Trace Attribution** bar (`AI` / `Mixed` / `Human`), sticky **Diff File Tree sidebar**, Unified/Split diff toggle, Structural Outline jump bar, persistent per-file Viewed checkboxes, inline **SARIF** diagnostics, threaded comments (`parent_comment_id`) with Reply/Resolve & one-click **Apply Suggestion**, Close/Reopen/Rebase onto Trunk actions, **Best-of-N Side-by-Side Comparison Modal** (`GET .../compare-stacks`), `CODEOWNERS` badges, Cobertura coverage, and Ed25519 DSSE signature verification before atomic HITL-2 merge.
4. **Agent Runs** — GitHub Actions-style execution ledger combining **OTel GenAI** agent runs (tokens, prompt cache hit rate, USD spend, trajectories) and **VerificationBundles** (tests, Cobertura coverage deltas, SARIF counts, DSSE v1 status).
5. **Releases** — Release management (Draft / Pre-release / Published / **Immutable DSSE-Signed**), Markdown release notes, content-addressed asset upload & download counters, one-way **Lock Immutable** workflow (protecting release tags in Git `pre-receive` even from admins), and Git Tags management.
6. **Security** — Repository **Security & Zero-Trust Hub** uniting scoped `vsc_*` capability tokens (with sticky taint & budget meters), `RepoPolicy` guardrails (`secret_scan_push_enabled`, `read_deny_path_globs`, `sensitive_path_globs`, `protected_branches`, `require_attestation_on_merge`, `require_codeowners`), and the append-only **Immutable Audit Ledger** (`/:owner/:repo/audit`) with date/severity filtering and CSV/JSON export.
7. **Settings** — General repository configuration, Collaborators & Teams access control, Upstream Git Mirror + opt-in bidirectional sync/push, Outbound Webhooks with delivery history & redelivery, Archive toggle, and Danger Zone deletion.

### Home Dashboard & Coding Agent Mission Control

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Home Dashboard (<code>/</code>)</strong><br />
      <sub>3-column GitHub-style command center with Top Repositories, Organizations, Pending HITL-1/2 queue, Tainted Token radar, and live Activity &amp; Agent Feed.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/home-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/home-light.png" />
        <img alt="Verset Home Dashboard — Top Repositories, HITL Review Queue, Taint Radar &amp; Live Activity Feed" src="../docs/assets/screenshots/home-light.png" width="100%" />
      </picture>
    </td>
    <td width="50%" valign="top">
      <strong>Coding Agent Mission Control (<code>/agents</code>)</strong><br />
      <sub>Cross-repo HITL-1/2 approval queue, sticky-taint radar with live token/USD budget meters, agent fleet registry, and one-click MCP <code>2026-07-28</code> Connect Kit.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/agents-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/agents-light.png" />
        <img alt="Verset Coding Agent Mission Control — HITL Approval Queue, Taint Radar &amp; GenAI Cost Telemetry" src="../docs/assets/screenshots/agents-light.png" width="100%" />
      </picture>
    </td>
  </tr>
</table>

### Organizations, Nested Teams & Global Platform Search

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Organizations &amp; Hierarchical Nested Teams (<code>/orgs/:org/teams</code>)</strong><br />
      <sub>Multi-org workspaces with nested parent/child team trees, role management, and granular team-to-repository permission grants.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/orgs-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/orgs-light.png" />
        <img alt="Verset Organizations &amp; Nested Teams Tree with Member &amp; Repository Permission Grants" src="../docs/assets/screenshots/orgs-light.png" width="100%" />
      </picture>
    </td>
    <td width="50%" valign="top">
      <strong>Global Cross-Repo Search (<code>/search</code> &amp; <code>⌘K</code> Palette)</strong><br />
      <sub>RBAC-aware search spanning Code, Repositories, Change Stacks, Intents, Organizations, and People while honoring <code>read_deny_path_globs</code>.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/search-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/search-light.png" />
        <img alt="Verset Global Search across Code, Repositories, Change Stacks, Intents, Organizations &amp; People" src="../docs/assets/screenshots/search-light.png" width="100%" />
      </picture>
    </td>
  </tr>
</table>

### Verification Evidence, Ed25519 DSSE Attestations & OTel AgentRun Timeline

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/workbench-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/workbench-light.png" />
    <img alt="Verset VerificationBundle Checks, Ed25519 in-toto DSSE Verification, Cobertura Coverage &amp; OTel AgentRun Timeline" src="../docs/assets/screenshots/workbench-light.png" width="100%" />
  </picture>
</p>

### Intents, Multi-Step Plans & HITL-1 Plan Gate

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/intents-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/intents-light.png" />
    <img alt="Verset Intents, Linked Best-of-N ChangeStacks, Multi-Step PlanSpec &amp; HITL-1 Plan Gate" src="../docs/assets/screenshots/intents-light.png" width="100%" />
  </picture>
</p>

### Code Browser & Immutable DSSE-Signed Releases

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Code Browser, Blame, Search, <code>AGENTS.md</code> &amp; Repo Memory</strong><br />
      <sub>Branch/tag ref switcher, syntax-highlighted file &amp; blame views, commit log, compare diffs, archive downloads, and persistent repo memory.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/code-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/code-light.png" />
        <img alt="Verset Code Browser, Branch Switcher, Syntax-Highlighted File Viewer &amp; Repo Memory" src="../docs/assets/screenshots/code-light.png" width="100%" />
      </picture>
    </td>
    <td width="50%" valign="top">
      <strong>Immutable DSSE-Signed Releases &amp; Git Tags</strong><br />
      <sub>Ed25519 <code>in-toto</code> DSSE v1 immutable release locks, content-addressed binary assets with download counters, pre-releases, and Git tags.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/releases-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/releases-light.png" />
        <img alt="Verset Immutable DSSE-Signed Releases, Binary Assets &amp; Git Tags" src="../docs/assets/screenshots/releases-light.png" width="100%" />
      </picture>
    </td>
  </tr>
</table>

### Zero-Trust Settings, Scoped Tokens & Immutable Audit Ledger

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Settings, Governance, Mirror &amp; <code>vsc_*</code> / <code>vsp_*</code> Tokens</strong><br />
      <sub>Sticky taint enforcement (<code>CLEAN</code> / <code>TAINTED</code>) with HITL untaint, path globs, Human PATs, registered agents, RBAC, Orgs/Teams, and webhooks.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/tokens-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/tokens-light.png" />
        <img alt="Verset Settings, Zero-Trust Capability Tokens (Clean &amp; Tainted), Human PATs &amp; Agent Identities" src="../docs/assets/screenshots/tokens-light.png" width="100%" />
      </picture>
    </td>
    <td width="50%" valign="top">
      <strong>Append-Only Immutable Audit Ledger</strong><br />
      <sub>SQLite trigger-protected security, taint block, release lock, review, and merge ledger with date filtering, global admin mode, and CSV/JSON export.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/screenshots/audit-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="../docs/assets/screenshots/audit-light.png" />
        <img alt="Verset Append-Only Immutable Audit Ledger with CSV and JSON Export" src="../docs/assets/screenshots/audit-light.png" width="100%" />
      </picture>
    </td>
  </tr>
</table>

<details>
  <summary>Preview both Light &amp; Dark polarities + standalone brand mark</summary>
  <br />
  <table>
    <tr>
      <td width="50%" align="center">
        <strong>Light Mode (Default) — Change Stack Diff</strong><br /><br />
        <img alt="Verset Workbench Light Mode — Change Stack Diff" src="../docs/assets/screenshots/diff-light.png" width="100%" />
      </td>
      <td width="50%" align="center">
        <strong>Dark Mode — Change Stack Diff</strong><br /><br />
        <img alt="Verset Workbench Dark Mode — Change Stack Diff" src="../docs/assets/screenshots/diff-dark.png" width="100%" />
      </td>
    </tr>
    <tr>
      <td width="50%" align="center">
        <strong>Light Mode — Home Dashboard</strong><br /><br />
        <img alt="Verset Home Dashboard Light Mode" src="../docs/assets/screenshots/home-light.png" width="100%" />
      </td>
      <td width="50%" align="center">
        <strong>Dark Mode — Coding Agent Mission Control</strong><br /><br />
        <img alt="Verset Coding Agent Mission Control Dark Mode" src="../docs/assets/screenshots/agents-dark.png" width="100%" />
      </td>
    </tr>
    <tr>
      <td width="50%" align="center">
        <strong>Light Mode — Code Browser</strong><br /><br />
        <img alt="Verset Code Browser Light Mode" src="../docs/assets/screenshots/code-light.png" width="100%" />
      </td>
      <td width="50%" align="center">
        <strong>Dark Mode — Immutable DSSE Releases</strong><br /><br />
        <img alt="Verset Immutable DSSE Releases Dark Mode" src="../docs/assets/screenshots/releases-dark.png" width="100%" />
      </td>
    </tr>
  </table>
  <p align="center">
    <img alt="Verset Brand Mark" src="../docs/assets/verset-mark.svg" width="64" /><br />
    <sub>Brand assets: <a href="../docs/assets/verset-mark.svg">verset-mark.svg</a> · <a href="../docs/assets/verset-logo-light.svg">verset-logo-light.svg</a> · <a href="../docs/assets/verset-logo-dark.svg">verset-logo-dark.svg</a></sub>
  </p>
</details>

---

## Security, Identity & Governance Architecture

- **Airtight Repository RBAC**: Enforces `private`, `internal`, and `public` visibility across REST API, Git Smart HTTP, Git SSH, OTLP traces, and SSE streams via `read`, `triage`, `write`, `maintain`, and `admin` permissions resolved across repository ownership, direct collaborators, hierarchical organization teams, and org roles (with uniform `403` anti-probing semantics).
- **Dual-Subject Identity (`Operator × AgentIdentity`)**: Separates the accountable human operator (`operator_id`) from the autonomous coding/reviewing agent (`agent_identity_id`), eliminating `Author = Approver` deadlocks while physically blocking agent self-approval at both policy and SQLite `CHECK` layers.
- **Browser Sessions + Human PATs + Scoped Agent Tokens**:
  - **Web Sessions**: bcrypt (cost 10) passwords, `HttpOnly` + `SameSite=Lax` `verset_session` cookie (SHA-256 stored hash), and constant-time `X-CSRF-Token` (`verset_csrf`) verification on unsafe HTTP methods.
  - **Human CLI PATs (`vsp_*`)**: Human CLI, REST HITL, and Git credentials (strictly rejected on `/mcp`).
  - **Scoped Agent Capability Tokens (`vsc_*`)**: Short-lived single-repo tokens bound to `operator_id × agent_identity_id × repo_id` (and optional `intent_id`), write/deny path globs, `read_deny_path_globs` enforcement across RepoMap/search/compare/file reads, runtime `max_cost_usd` & `max_concurrent_sandboxes` quota enforcement, and persistent sticky taint tracking (`clean | tainted | quarantined`) that breaks the Lethal Trifecta.
- **SSRF-Hardened Sandbox Egress (`allowlist_proxy`) & Webhooks**: `rootless_container` runs with `--network=none` by default and fails closed whenever tainted or the allowlist is empty; when `allowlist_proxy` is enabled on a clean session, Verset spawns an ephemeral host HTTP/HTTPS `CONNECT` proxy that enforces exact/wildcard host rules and blocks loopback, RFC1918, link-local/cloud metadata, ULA, CGNAT, and reserved IPs with single-resolve direct-IP dialing. The same SSRF IP/dial protection guards outbound webhooks and external context fetches.
- **Quarantine Push Secret Scanning & Release Supply-Chain Security**:
  - Scans newly introduced Git blobs in `GIT_QUARANTINE_PATH` before acquiring the repo write lock (AWS, GitHub, Verset `vsc_`/`vsp_`, Anthropic, OpenAI, PEM private keys, Slack, Stripe, Google keys; strictly redacted previews; audited as `vcs.push_secret_detected`).
  - Automatically signs completed `VerificationBundle`s and locked immutable `Release`s with a persistent Ed25519 key (`$VERSET_DATA_DIR/keys/attestation_ed25519.pem`) using **`in-toto` DSSE v1** (`in-toto-dsse-v1`). Locked release tags are rejected on update/delete in Git `pre-receive` even for admins.
  - Enforces optional `require_attestation_on_merge` and `require_codeowners` (`CODEOWNERS` last-match-wins across `@user`, email, and `@org/team`) merge gates.

## Single-Node Architecture & Verified Footprint

- **Control Plane**: Single static Go binary (`cmd/verset`, Go `1.26+`, `CGO_ENABLED=0`) bundling embedded SQLite WAL (**schema v2, 28 tables** via `modernc.org/sqlite` + `goose/v3`), `chi/v5` HTTP router, SSH Git gateway (`golang.org/x/crypto/ssh`), write-locked `git` + `jj` engine (`jj >= 0.48.0`, `git >= 2.42.0`), dual-mode `/mcp` + `stdio` server, SSE/webhook event dispatcher, Prometheus `/metrics` + OpenAPI 3.1, and embedded multi-page SvelteKit SPA (`web/build/`, global platform views + 7-tab repository workspace).
- **Permissive-Only Supply Chain (ADR-004)**: 100% Apache-2.0 / MIT / BSD / ISC / Unlicense / 0BSD across all Go modules and NPM packages (verified via `./scripts/license-audit.sh`).
- **Unified Runtime Storage**: All state lives under `$VERSET_DATA_DIR` (default `/var/lib/verset`): `db/verset.db`, `repos/`, `blobs/sha256/` (with scheduled & CLI GC), `keys/attestation_ed25519.pem`, `tmp/`, and `backups/`.
- **Verified Container Footprint** (`./scripts/e2e-container.sh` on `debian:trixie-slim`, `--memory=1536m --cpus=2`, `schema_version=2`, `git 2.47.3`, `jj 0.48.0`):
  - **Idle RSS**: `23 MiB` (`< 128 MiB` target) · **Peak RSS under mixed load**: `36 MiB` (`< 512 MiB` ceiling) · **Goroutines**: `13–17`.
  - **E2E Regression**: 5/5 dual Golden Path + Lethal Trifecta rounds PASS; 45s concurrent load pulse (`7,535` HTTP/MCP requests + `79` Git pushes) with `0` errors and zero `SQLITE_BUSY`.

---

## Quick Start with Docker Compose

Build and start the single-container control plane using [deploy/compose.yaml](../deploy/compose.yaml) (exposes HTTP/Web/MCP/Metrics on `:8080` and Git SSH on `:2222`, backed by named volume `verset_data:/var/lib/verset` under `1536m` RAM / `2.0` CPU limits):

```bash
docker compose -f deploy/compose.yaml up -d --build
curl -fsS http://localhost:8080/api/v1/healthz
```

Or build and run the container image directly with `docker`:

```bash
docker build \
  --build-arg VERSET_VERSION=v0.1.0-rc1 \
  --build-arg VERSET_COMMIT="$(git rev-parse --short HEAD)" \
  -t verset:v0.1-rc .

docker volume create verset_data
docker run -d \
  --name verset \
  -p 8080:8080 \
  -p 2222:2222 \
  -v verset_data:/var/lib/verset \
  --memory=1536m \
  --cpus=2 \
  verset:v0.1-rc

curl -fsS http://localhost:8080/api/v1/healthz
```

Once healthy, open `http://localhost:8080/` in a browser to access the embedded Verset HITL workbench.

> **Runtime base image note**: The multi-stage [Dockerfile](../Dockerfile) builds the static UI in `node:22-bookworm-slim`, compiles the `CGO_ENABLED=0` Go binary in `golang:1.26-bookworm`, and runs on `debian:trixie-slim` (providing `git >= 2.47` to satisfy `jjengine`'s `git >= 2.42.0` requirement) as non-root UID/GID `10001` (`verset`) under `tini`.

---

## Building from Source

### Prerequisites

- **Go**: `1.26+`
- **Node.js / npm**: Node `22+` (for building the static SvelteKit SPA into `web/build/`)
- **Git**: `>= 2.42.0`
- **Jujutsu (`jj`)**: `>= 0.48.0`

Install the pinned, SHA-256-verified static `jj v0.48.0` binary (defaults to `$HOME/.local/bin`; override with `INSTALL_DIR`):

```bash
./scripts/fetch-jj-binary.sh
```

### Compile Frontend & Static Control-Plane Binary

> Note: Pass `--legacy-peer-deps` to `npm ci` (matching [Dockerfile](../Dockerfile)) to bypass npm 10's optional `peerDependency` conflict on `fdir`/`picomatch` in `web/package-lock.json`.

```bash
(cd web && npm ci --legacy-peer-deps && npm run build)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/verset ./cmd/verset
./bin/verset version
```

If you use [Task](https://taskfile.dev/) with [Taskfile.yml](../Taskfile.yml):

| Task | Description |
| :--- | :--- |
| `task fetch-jj` | Download and SHA-256-verify static `jj v0.48.0` |
| `task web-build` | Compile static SvelteKit assets into `web/build/` |
| `task build` | Build `CGO_ENABLED=0` `bin/verset` with embedded UI |
| `task test` | Run full workspace race tests (`go test -count=1 -race ./...`) |
| `task vet` | Run `go vet ./...` |
| `task license-check` | Run Go + NPM ADR-004 permissive license audit |
| `task notices` | Regenerate `THIRD_PARTY_NOTICES` |
| `task vulncheck` | Run `govulncheck ./...` |
| `task docker-build` | Build multi-stage `verset:v0.1-rc` image |
| `task e2e-container` | Run full containerized black-box E2E suite |
| `task check` | Run `vet`, `test`, `license-check`, and `build` |

Start a local control plane against an explicit data directory:

```bash
export VERSET_DATA_DIR="$PWD/.verset-data"
./bin/verset migrate
./bin/verset serve
```

---

## CLI Reference

> When running inside Docker Compose, prefix local DB/storage commands with `docker compose -f deploy/compose.yaml exec verset verset ...`. Developer API client commands (`stack`, `intent`, `verify`, `release`) talk to any Verset server over HTTP using `--api-url` (`$VERSET_API_URL`, default `http://127.0.0.1:8080`) and `--token` (`$VERSET_TOKEN`).

| Command | Subcommands | Scope | Purpose |
| :--- | :--- | :--- | :--- |
| `verset serve` | — | Local Server | Start HTTP/Web/REST/MCP/Metrics, Git Smart HTTP/SSH, mirror scheduler, and background blob GC |
| `verset migrate` | — | Local DB | Apply embedded `goose` SQLite migrations (`schema_version=2`) and print schema version |
| `verset repo` | `init` | Local DB/Disk | Initialize bare `repo.git` + non-colocated `jj/.jj` with optional upstream mirror flags |
| `verset mirror` | `sync` | Local DB/Disk | Trigger on-demand upstream mirror fetch into `refs/mirrors/upstream/*` |
| `verset token` | `mint`, `revoke` | Local DB | Mint or revoke scoped agent capability tokens (`vsc_*`) and human CLI PATs (`vsp_*`) |
| `verset user` | `create`, `list`, `set-password`, `delete` | Local DB | Manage local human accounts and bcrypt passwords (`--password` / `--password-env`) |
| `verset ssh-key` | `add`, `list`, `remove` | Local DB | Manage user SSH public keys (Ed25519/RSA/ECDSA; rejects `ssh-dss`) |
| `verset gc` | `blobs` | Local Storage | Garbage-collect unreferenced SHA-256 blobs (`--grace-sec 3600`, `--dry-run`, `--json`) |
| `verset mcp` | `stdio` | Local Agent | Serve the zero-trust MCP server over `stdio` (`--token` / `--token-env VERSET_MCP_TOKEN`) |
| `verset stack` | `list`, `get`, `close`, `reopen`, `rebase`, `merge`, `select` | REST Client | Inspect and operate on `ChangeStack`s (including Best-of-N selection & explicit rebase) |
| `verset intent` | `list`, `get`, `create`, `decide` | REST Client | Create `Intent`s and approve/revise/abandon HITL-1 plans |
| `verset verify` | `trigger`, `get`, `attestation` | REST Client | Trigger verification runs, inspect bundles, and fetch or verify Ed25519 DSSE attestations |
| `verset release` | `list`, `create`, `lock` | REST Client | List/create releases and lock immutable Ed25519-attested releases |
| `verset version` | — | Local | Print Verset version, commit, Go version, and OS/arch |

### Common Workflows

```bash
# 1. Create a human admin with a Web UI password and register an SSH key
verset user create --username alice --email alice@example.com --role admin --password-env VERSET_ADMIN_PW
verset ssh-key add --user alice --title laptop --key-file ~/.ssh/id_ed25519.pub

# 2. Initialize a repository (creates bare repo.git + non-colocated jj/.jj)
verset repo init --owner alice --name demo --default-branch main --visibility private

# 3. Mint a Human PAT (vsp_*) for Git/REST/CLI and a Scoped Agent Capability Token (vsc_*)
verset token mint --kind human_cli_pat --operator alice --ttl 24h --json
verset token mint \
  --kind agent_capability \
  --operator alice \
  --agent codex-cli \
  --repo alice/demo \
  --scopes read:repo,write:intent_plan,read:external_context \
  --write-globs "src/**,tests/**" \
  --ttl 4h \
  --max-tokens 200000 \
  --max-verification-runs 10 \
  --json

# 4. Run developer API client subcommands
export VERSET_API_URL=http://127.0.0.1:8080
export VERSET_TOKEN="vsp_..."
verset stack list --repo alice/demo
verset verify attestation --repo alice/demo --bundle-id <bundle_uuidv7> --verify
verset release create --repo alice/demo --tag v1.0.0 --name "v1.0.0"
verset release lock --repo alice/demo --release-id <release_uuidv7>

# 5. Reclaim unreferenced storage blobs (supports --dry-run and --json)
verset gc blobs --grace-sec 3600 --dry-run --json
```

Notes on `verset token mint`:
- `--bootstrap` defaults to `true` (auto-creates missing operator, agent identity, or repository records **including** on-disk `repo.git` + `jj/.jj` initialization).
- `--deny-globs` always protects `.git/**`, `.jj/**`, `.verset/**`, `.forge/**`, `.github/workflows/**`, `.gitlab-ci.yml`, and `AGENTS.md` unless explicitly overridden; tainted sessions additionally lock build manifests (`Makefile`, `Dockerfile`, `Taskfile.yml`, `**/AGENTS.md`).
- For HITL-1 workflows, start agents with `read:repo,write:intent_plan,read:external_context`; approving a plan via Web UI, REST, or `verset intent decide` with `grant_token_unlock: true` unlocks `write:changes` and `approved_path_globs`.

---

## Connecting Git Clients

### Smart HTTP (`:8080`)

Repository URL format: `http://localhost:8080/<owner>/<repo>.git`

Smart HTTP accepts `Authorization: Bearer <vsp_...|vsc_...>` or HTTP Basic auth carrying a `vsp_` / `vsc_` token as password (or username), enforcing full repository RBAC (`private` / `internal` / `public`), quarantine secret scanning, and immutable release tag protection:

```bash
export VSP_TOKEN="vsp_..."

git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  clone http://localhost:8080/alice/demo.git

# Standard branch push -> automatically mapped to a ChangeStack
git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  push origin feat/auth

# AGit-Flow path syntax -> virtualized ChangeStack without physical refs/for/* branches
git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  push origin HEAD:refs/for/main/fix-auth-token -o title="Fix auth token"

# AGit-Flow push-options syntax
git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  push origin HEAD:refs/for/main -o topic=fix-auth-token -o title="Fix auth token" -o intent=<intent_uuidv7>
```

### Git SSH (`:2222`)

Repository URL format: `ssh://git@localhost:2222/<owner>/<repo>.git`

- Auto-generates and enforces `0600` permissions on `$VERSET_DATA_DIR/ssh_host_ed25519_key`.
- Authenticates client public keys (`ssh-ed25519`, RSA, ECDSA; weak `ssh-dss` rejected) by SHA-256 fingerprint against active `users.ssh_public_keys_json` records managed via `verset ssh-key` or Web UI / REST `/api/v1/me/ssh-keys`.

```bash
git clone ssh://git@localhost:2222/alice/demo.git
git push origin HEAD:refs/for/main/ssh-topic -o title="SSH AGit change"
```

---

## Connecting MCP Clients

Verset exposes a zero-trust MCP server over both **Streamable HTTP** (`http://localhost:8080/mcp`) and **local `stdio`** (`verset mcp stdio`):

- **Authentication**: Requires a scoped `vsc_<token>`. Human PATs (`vsp_...`) are strictly rejected (`403 FORBIDDEN_AGENT_ONLY` on HTTP; immediate refusal on `stdio`). Token revocation, taint state, and quotas are re-validated live on every RPC call.
- **HTTP Protocol Versions**: Supports `2026-07-28` (stateless per-request calls — clients **must** send the `Mcp-Name` header on `tools/call`, `resources/read`, and `prompts/get`, returning `-32020` on mismatch), plus stateful `2025-11-25`, `2025-06-18`, and `2025-03-26` via `MCP-Protocol-Version`. JSON-RPC batch arrays (`[...]`) are rejected with `-32600`.
- **Origin Guard**: HTTP requests carrying an `Origin` header are checked against `VERSET_BASE_URL` to mitigate DNS rebinding.

### Streamable HTTP Client Config

```json
{
  "mcpServers": {
    "verset": {
      "type": "http",
      "url": "http://localhost:8080/mcp",
      "headers": {
        "Authorization": "Bearer vsc_...",
        "MCP-Protocol-Version": "2026-07-28"
      }
    }
  }
}
```

### Local `stdio` Client Config

```json
{
  "mcpServers": {
    "verset-local": {
      "command": "verset",
      "args": ["mcp", "stdio", "--token-env", "VERSET_MCP_TOKEN"],
      "env": {
        "VERSET_DATA_DIR": "/var/lib/verset",
        "VERSET_MCP_TOKEN": "vsc_..."
      }
    }
  }
}
```

### MCP Surface (`8` Resources · `14` Tools · `3` Prompts)

- **Resources (`8`)**:
  - `verset://session/context` (`session-context`, `application/json`)
  - `verset://repo/{owner}/{repo}/agents-md{?subpath}` (`repo-agents-md`, `text/markdown`, enforces `read_deny_path_globs`)
  - `verset://repo/{owner}/{repo}/repomap{?focus_paths,max_tokens,ref}` (`repo-map`, `application/json`, enforces `read_deny_path_globs`)
  - `verset://repo/{owner}/{repo}/intent/{intent_id}` (`intent-detail`, `application/json`)
  - `verset://repo/{owner}/{repo}/stack/{stack_id}` (`stack-detail`, `application/json`)
  - `verset://repo/{owner}/{repo}/change/{jj_change_id}/diff{?revision_id,max_tokens}` (`change-diff`, `application/json`)
  - `verset://repo/{owner}/{repo}/external/{source_kind}/{external_id}` (`external-context`, `application/json`; always `untrusted_external` and transitions token to `tainted`)
  - `verset://repo/{owner}/{repo}/memory{?max_tokens,category}` (`repo-memory`, `text/markdown`)
- **Tools (`14`)**:
  - Read & Context (`7`): `intent_get`, `repo_map_get`, `code_search_lexical`, `change_stack_get`, `file_read`, `codeowners_get`, `repo_memory_get`
  - Plan, Patch & Memory (`4`): `intent_propose_plan`, `change_apply_patch` (supports `insert_after` / `insert_before` and auto-marks outdated comments), `change_submit`, `repo_memory_put`
  - Telemetry & Verification (`3`): `agent_run_report`, `verification_trigger` (enforces `max_cost_usd` & `max_concurrent_sandboxes` -> `-32018`), `verification_get`
- **Prompts (`3`)**:
  - `plan-intent` (`intent_id`) — HITL-1 planning protocol over `AGENTS.md`, RepoMap, and repo memory
  - `review-stack` (`stack_id`) — Zero-trust evidence & diff review enforcing agent-cannot-approve rules
  - `triage-verification` (`bundle_id`) — Structured diagnosis over test failures, SARIF diagnostics, flaky runs, and bounded log tails

---

## REST API, Observability & Events

- **Full REST API v1 (`/api/v1/*`)**: Covers browser session auth (`/auth/login`, `/auth/logout`, `/auth/session`), users/profiles/passwords/SSH keys/PATs (`/users`, `/users/{id}/profile`, `/me/ssh-keys`, `/tokens/pat`), organizations/nested teams/repo collaborators (`/orgs`, `/orgs/{org}/repositories`, `/teams`, `/collaborators`), repositories & upstream/bidirectional mirrors (`/repositories`, `/mirror`, `/mirror/sync`, `/mirror/push`), global cross-repo search (`/search`), Coding Agent Mission Control (`/mission-control`), intents, HITL-1 plans & Best-of-N side-by-side comparison (`/intents/{id}/compare-stacks`), stacks/diffs/reviews/comments/suggested-changes/Best-of-N selection, OTLP traces & agent runs (`/otel/v1/traces`, `/agent-runs`, `/runs`), verifications & Ed25519 DSSE attestations (`/verifications`, `/verification-bundles/{bundle_id}/ingest`), code browser/blame/commits/branches/tags/compare/archive/codeowners/agents-md/search (`/tree`, `/blob`, `/blame`, `/commits`, `/branches`, `/tags`, `/compare`, `/archive/*`, `/codeowners`, `/agents-md`, `/search`), persistent repo memory (`/memory`), immutable releases & assets (`/releases`), outbound webhooks & deliveries (`/webhooks`), notifications (`/notifications`), real-time SSE (`/events/stream`), and repo/global audit export (`/audit-events?since=&until=&format=csv|json`).
- **Persistent Idempotency**: `POST` mutations honor the `Idempotency-Key` header backed by SQLite (`idempotency_records`, 24h TTL) + in-memory cache, returning `409 IDEMPOTENCY_CONFLICT` on request body hash mismatch across server restarts.
- **OpenAPI 3.1 Spec**: Served live at `GET /api/v1/openapi.json`.
- **Prometheus Metrics**: Pure-Go `sync/atomic` exposition v0.0.4 served at `GET /metrics` and `GET /api/v1/metrics` (`verset_http_requests_total`, `verset_http_request_duration_seconds_{sum,count}`, `verset_sse_active_connections`, `verset_sse_connections_total`, `go_goroutines`, `go_memstats_*`, `go_gc_cycles_total`, and control-plane gauges `verset_repositories_total`, `verset_stacks_total`, `verset_stacks_open_total`, `verset_verifications_total`, `verset_audit_events_total`).
- **Real-Time SSE & Outbound Webhooks**: 17 repository domain event types (`intent.plan_*`, `stack.*`, `review.submitted`, `comment.*`, `verification.completed`, `taint.triggered`, `release.published`) plus per-user `notification.created` SSE fan-out. Outbound repository webhooks sign `<unix_ts>.<raw_body>` with HMAC-SHA256 (`X-Verset-Signature-256: sha256=<hex>`, `X-Verset-Event`, `X-Verset-Delivery`, `X-Verset-Timestamp` RFC3339, `X-Verset-Timestamp-Unix`) with SSRF protection and up to 3 retry attempts.

---

## Configuration & Systemd

Runtime configuration is loaded from **23 canonical `VERSET_*` server environment variables** (`internal/config/config.go` + optional loopback-only `VERSET_PPROF_ADDR` in `cmd/verset/server.go`):

- Annotated environment file template: [deploy/verset.env.example](../deploy/verset.env.example)
- Structured YAML reference: [deploy/verset.example.yaml](../deploy/verset.example.yaml)
- Hardened bare-metal systemd service unit: [deploy/systemd/verset.service](../deploy/systemd/verset.service)

| Variable | Default | Description |
| :--- | :--- | :--- |
| `VERSET_DATA_DIR` | `/var/lib/verset` | Root directory for `db/`, `repos/`, `blobs/sha256/`, `keys/`, `tmp/`, and `backups/` |
| `VERSET_HTTP_ADDR` | `:8080` | HTTP listen address (Web UI, `/api/v1/*`, `/mcp`, `/metrics`, Git Smart HTTP) |
| `VERSET_SSH_ADDR` | `:2222` | Git SSH server listen address |
| `VERSET_BASE_URL` | `http://localhost:8080` | Public base URL for HITL links, verification callbacks, and Origin anti-rebinding checks |
| `VERSET_JJ_BIN` | `jj` | Jujutsu executable name or path (`>= 0.48.0`) |
| `VERSET_GIT_BIN` | `git` | Git executable name or path (`>= 2.42.0`) |
| `VERSET_SQLITE_BUSY_TIMEOUT_MS` | `5000` | SQLite WAL `busy_timeout` in milliseconds (`>= 100`) |
| `VERSET_REPOMAP_MAX_TOKENS` | `1500` | Default RepoMap token budget (`[256, 2048]`) |
| `VERSET_VERIFY_RUNNER` | `external_webhook` | Default verification adapter (`rootless_container \| dagger \| external_webhook`) |
| `VERSET_VERIFY_EGRESS_POLICY` | `deny_all` | Default sandbox egress policy (`deny_all \| allowlist`) |
| `VERSET_VERIFY_EGRESS_ALLOWLIST` | *(empty)* | Comma-separated host/port allowlist when `VERSET_VERIFY_EGRESS_POLICY=allowlist` |
| `VERSET_VERIFY_WEBHOOK_URL` | *(empty)* | External verification runner webhook URL (`http://` or `https://`) |
| `VERSET_VERIFY_WEBHOOK_SECRET` | *(empty)* | Shared HMAC-SHA256 signing secret for external verification webhooks & callbacks |
| `VERSET_MIRROR_DEFAULT_INTERVAL` | `15m` | Default upstream mirror poll interval (`0` disables background polling) |
| `VERSET_MIRROR_PUSH_ENABLED` | `false` | Opt-in gate for bidirectional mirror writeback (`PushTrunk` / upstream PR sync) |
| `VERSET_SECRET_SCAN_ENABLED` | `true` | Global default for quarantine push secret scanning (`true \| false`) |
| `VERSET_SESSION_SECRET` | *(ephemeral)* | Browser cookie/session signing secret (random secret generated at boot if unset) |
| `VERSET_SESSION_TTL_SEC` | `86400` | Browser session lifetime in seconds (`> 0`; default 24h) |
| `VERSET_ATTESTATION_KEY_PATH` | `$VERSET_DATA_DIR/keys/attestation_ed25519.pem` | Ed25519 PKCS8 PEM key path for `in-toto` DSSE v1 attestations (auto-created `0600` if absent) |
| `VERSET_BLOB_GC_INTERVAL_SEC` | `3600` | Background unreferenced blob GC interval in seconds (`0` disables periodic GC) |
| `VERSET_BLOB_GC_GRACE_SEC` | `3600` | Minimum blob age in seconds before GC deletion (`>= 0`) |
| `VERSET_LOG_LEVEL` | `info` | Structured JSON log level (`debug \| info \| warn \| error`) |
| `VERSET_PPROF_ADDR` | *(disabled)* | Optional loopback-only `pprof` listener (`127.0.0.1:6060` or `[::1]:6060`; non-loopback rejected) |

> Client CLI commands additionally recognize `VERSET_API_URL` (default `http://127.0.0.1:8080`), `VERSET_TOKEN` (`vsp_*` / `vsc_*`), and `VERSET_MCP_TOKEN` (`vsc_*` for `verset mcp stdio`).

To deploy via systemd on Linux:

```bash
sudo install -d -m 0750 /etc/verset /var/lib/verset
sudo cp deploy/verset.env.example /etc/verset/verset.env
sudo cp deploy/systemd/verset.service /etc/systemd/system/verset.service
sudo systemctl daemon-reload
sudo systemctl enable --now verset
```

---

## Supply Chain Compliance & E2E

- **License & Third-Party Attribution**: Verset is licensed under **Apache-2.0** ([LICENSE](../LICENSE)). Full third-party notices covering Go modules, NPM dependencies, and subprocess-isolated external CLI tools (`jj v0.48.0` Apache-2.0, `git >= 2.42` GPL-2.0-only via `os/exec`) live in [THIRD_PARTY_NOTICES](../THIRD_PARTY_NOTICES) and can be deterministically regenerated:
  ```bash
  ./scripts/generate-notices.sh
  ```
- **Dual-Stack License Audit**: Enforce ADR-004 permissive-only dependencies across Go (`go.mod` + compiled dependency graph) and frontend (`web/package-lock.json` via `web/scripts/audit-npm-licenses.mjs`):
  ```bash
  ./scripts/license-audit.sh
  ```
- **Containerized Black-Box E2E Suite**: Run multi-round end-to-end verification (health/UI/RSS baseline, Golden Path 1 Git+Mirror+AGit+Merge, Golden Path 2 MCP+HITL-1+VerificationBundle+Taint Isolation, concurrent load, and goroutine leak checks) against a `--memory=1536m --cpus=2` constrained container:
  ```bash
  ./scripts/e2e-container.sh
  # Example: extended 2-hour load run against a custom tag
  # VERSET_IMAGE=verset:v0.1-rc E2E_ROUNDS=5 E2E_LOAD_SEC=7200 ./scripts/e2e-container.sh
  ```

---

## Roadmap (Remaining Phase 2 / 3 Work)

Verset's single-node platform (schema v2, RBAC, sessions, multi-page GitHub-grade Web UI with Coding Agent Mission Control, Global Search, Organizations/Nested Teams, People Directory, 7-tab Repository Workspace, immutable DSSE releases, SSRF-hardened `allowlist_proxy`, SARIF/Cobertura, MCP HTTP/stdio with 8 resources / 14 tools / 3 prompts, SSE/webhooks/notifications, Prometheus `/metrics`, and OpenAPI) is implemented and verified. Larger multi-node and hardware-isolation items intentionally remain for Phase 2 / Phase 3:

- **Hardware-Virtualized Sandboxes**: Bare-metal KVM **Firecracker MicroVMs** (`SnapshotCapableProvider` interface is already defined in `internal/verify`) and Kubernetes **Kata Containers**.
- **Scale-Out Storage & Database**: **PostgreSQL** HA backend (schema already avoids SQLite-only dialect lock-in) and **S3 / MinIO** object storage for blobs and release assets.
- **Enterprise Identity & Large-Repo Extensions**: **SSO / OIDC / SAML / SCIM** federation, **Git LFS** / block-level large asset storage, distributed **SCIP** + **Zoekt** indexing, speculative multi-lane merge queues, Difftastic AST structural diff, and **A2A v1.0** cross-instance agent federation.

---

## Contributing & PR Process

Contributions are welcome! Before opening a pull request, please review:

- [CONTRIBUTING.md](../CONTRIBUTING.md) — Go/SvelteKit coding standards, ADR-004 supply-chain license redline, Conventional Commits, AI-assisted contribution disclosure, and PR review/merge rules
- [AGENTS.md](../AGENTS.md) — Repository engineering guardrails for human and coding-agent contributors
- [DESIGN.md](../DESIGN.md) — GitHub Primer-inspired visual design system and WCAG-verified tokens for `web/`
- [.github/PULL_REQUEST_TEMPLATE.md](../.github/PULL_REQUEST_TEMPLATE.md) — Required pre-merge PR checklist

---

## Documentation

- [Initial Product & Technical Blueprint](../docs/initial-proposal.md) *(historical baseline)*
- [00. ADR, Canonical Contract & Implementation Scope](../docs/design/00-adr-and-v0.1-scope.md)
- [01. Database Schema (v2 / 28 Tables), State Machines & Storage Layout](../docs/design/01-database-schema.md)
- [02. VCS Gateway, Jujutsu (`jj`) Concurrency Engine & Mirror Bridge](../docs/design/02-vcs-and-jj-engine.md)
- [03. MCP Protocol, REST API, Zero-Trust Policy, Events & Verification Contracts](../docs/design/03-mcp-and-api-contracts.md)
- [04. Repository Structure, Tech Stack, Configuration & Delivery Plan](../docs/design/04-repo-structure-and-dev-plan.md)

## License

Licensed under the [Apache License, Version 2.0](../LICENSE).
