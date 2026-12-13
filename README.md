<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/verset-logo-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/verset-logo-light.svg" />
    <img alt="Verset — AI-Native Code Hosting &amp; Change Stack Forge" src="docs/assets/verset-logo-light.svg" width="468" />
  </picture>

  <p>
    <strong>Open-source, AI-native code hosting &amp; human-agent collaboration forge.</strong><br />
    Single static Go binary · Jujutsu (<code>jj</code>) Change Stacks · Zero-Trust MCP · Reproducible Verification Bundles
  </p>

  <p>
    <a href="https://github.com/lska367/verset/actions/workflows/ci.yml"><img src="https://github.com/lska367/verset/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-0969da.svg" alt="License: Apache-2.0" /></a>
    <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B_static-00ADD8.svg?logo=go&amp;logoColor=white" alt="Go 1.26+ Static Binary" /></a>
    <a href="docs/design/02-vcs-and-jj-engine.md"><img src="https://img.shields.io/badge/jj-%E2%89%A50.48.0-8250df.svg" alt="Jujutsu >= 0.48.0" /></a>
    <a href="docs/design/02-vcs-and-jj-engine.md"><img src="https://img.shields.io/badge/Git-%E2%89%A52.42.0-F05032.svg?logo=git&amp;logoColor=white" alt="Git >= 2.42.0" /></a>
  </p>
  <p>
    <a href="docs/design/03-mcp-and-api-contracts.md"><img src="https://img.shields.io/badge/MCP-2025--11--25_%7C_2026--07--28-1a7f37.svg" alt="MCP Dual-Mode Protocol" /></a>
    <a href="THIRD_PARTY_NOTICES"><img src="https://img.shields.io/badge/Supply_Chain-100%25_Permissive-1a7f37.svg" alt="100% Permissive Dependencies (ADR-004)" /></a>
    <a href="DESIGN.md"><img src="https://img.shields.io/badge/UI-DESIGN.md_Primer-1f2328.svg" alt="DESIGN.md GitHub Primer UI" /></a>
    <a href="https://github.com/lska367/verset/stargazers"><img src="https://img.shields.io/github/stars/lska367/verset?style=flat&amp;logo=github" alt="GitHub Stars" /></a>
    <a href="https://github.com/lska367/verset/issues"><img src="https://img.shields.io/github/issues/lska367/verset?style=flat&amp;logo=github" alt="GitHub Issues" /></a>
    <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-welcome-1a7f37.svg" alt="PRs Welcome" /></a>
  </p>

  <p>
    <a href="#embedded-web-workbench">Web Workbench</a> &middot;
    <a href="#quick-start-with-docker-compose">Quick Start</a> &middot;
    <a href="#connecting-git-clients">Git &amp; AGit-Flow</a> &middot;
    <a href="#connecting-mcp-clients">MCP Gateway</a> &middot;
    <a href="#contributing--pr-process">Contributing</a> &middot;
    <a href="#documentation">Docs</a>
  </p>
</div>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/diff-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshots/diff-light.png" />
    <img alt="Verset Embedded HITL Web Workbench — Change Stack Diff &amp; Review" src="docs/assets/screenshots/diff-light.png" width="100%" />
  </picture>
</p>

**Verset** is an open-source, AI-native code hosting and human-agent collaboration platform licensed under the **Apache-2.0** license.

Designed for 5–50 person AI-native engineering teams and self-hosted developers, Verset replaces loose Branch-PR workflows with four natively linked primitives:

1. **Intent / Spec (`Intent`)** — Task specifications, repository rules (`AGENTS.md`), and **HITL-1 Plan Gate** approval snapshots before write scopes are unlocked.
2. **Stable Change Stack (`ChangeStack` & `Change`)** — Jujutsu (`jj`) concurrency semantics anchored on immutable `jj_change_id` values, first-class conflicts, and operation-log recovery, while maintaining 100% standard `git` HTTP/SSH and AGit-Flow compatibility.
3. **Agent Run / Trajectory (`AgentRun`)** — Structured `OpenTelemetry GenAI` (`gen_ai.*`) and `Agent Trace` execution telemetry with content-addressed blob storage.
4. **Reproducible Verification (`VerificationBundle`)** — Evidence bundles bound to `(change_id, tree_sha)` with environment digests, test/SAST summaries, flaky tracking, and isolated sandbox adapters (`rootless_container`, `dagger`, `external_webhook`).

---

## Embedded Web Workbench

Verset bundles a zero-external-dependency, GitHub Primer-inspired SvelteKit SPA directly inside the static Go binary (`//go:embed all:build`), styled from [DESIGN.md](DESIGN.md) with automatic **Light / Dark** theme polarity (screenshots below automatically match your GitHub appearance).

### Change Stack Review & HITL-2 Merge Gate

Inspect stacked `jj` changes, verify conflict-free graph status and `tree_sha`-bound `VerificationBundle` evidence, enforce server-side `Author ≠ Approver` isolation, and execute atomic rebase & fast-forward serial merges.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/workbench-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshots/workbench-light.png" />
    <img alt="Verset Change Stack Review &amp; HITL-2 Merge Gate" src="docs/assets/screenshots/workbench-light.png" width="100%" />
  </picture>
</p>

### Intents & HITL-1 Plan Gate

Review an agent's structured implementation plan — ordered `planned_changes`, requested `target_path_globs`, and verification commands — and explicitly approve before unlocking scoped write permissions.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/intents-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshots/intents-light.png" />
    <img alt="Verset Intents &amp; HITL-1 Plan Gate" src="docs/assets/screenshots/intents-light.png" width="100%" />
  </picture>
</p>

### Zero-Trust Settings, Scoped Tokens & Immutable Audit Ledger

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Repository Mirror, HITL Policy &amp; <code>vsc_*</code> Tokens</strong><br />
      <sub>Upstream Git mirroring, <code>require_plan_gate</code> / <code>require_verification</code> policies, and scoped agent capability tokens.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/tokens-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshots/tokens-light.png" />
        <img alt="Verset Settings, Mirror, Security Policy &amp; Capability Tokens" src="docs/assets/screenshots/tokens-light.png" width="100%" />
      </picture>
    </td>
    <td width="50%" valign="top">
      <strong>Append-Only Immutable Audit Ledger</strong><br />
      <sub>SQLite trigger-protected security, taint, verification, review, and merge event trail with live filtering.</sub>
      <br /><br />
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/audit-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshots/audit-light.png" />
        <img alt="Verset Append-Only Immutable Audit Ledger" src="docs/assets/screenshots/audit-light.png" width="100%" />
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
        <strong>Light Mode (Default)</strong><br /><br />
        <img alt="Verset Workbench Light Mode" src="docs/assets/screenshots/diff-light.png" width="100%" />
      </td>
      <td width="50%" align="center">
        <strong>Dark Mode</strong><br /><br />
        <img alt="Verset Workbench Dark Mode" src="docs/assets/screenshots/diff-dark.png" width="100%" />
      </td>
    </tr>
  </table>
  <p align="center">
    <img alt="Verset Brand Mark" src="docs/assets/verset-mark.svg" width="64" /><br />
    <sub>Brand assets: <a href="docs/assets/verset-mark.svg">verset-mark.svg</a> · <a href="docs/assets/verset-logo-light.svg">verset-logo-light.svg</a> · <a href="docs/assets/verset-logo-dark.svg">verset-logo-dark.svg</a></sub>
  </p>
</details>

---

## Core Security & Identity Model

- **Dual-Subject Identity (`Operator × AgentIdentity`)**: Separates the accountable human operator (`operator_id`) from the autonomous coding/reviewing agent (`agent_identity_id`), eliminating `Author = Approver` deadlocks while strictly blocking self-approval by agents at both policy and database layers.
- **Scoped Capability Tokens (`vsc_*`) & Taint Isolation**: Short-lived tokens bound to `operator_id × agent_identity_id × repo_id` (and optional `intent_id`), path allowlists/denylists, token/cost budgets, and sticky taint tracking (`clean | tainted | quarantined`) to structurally break the Lethal Trifecta.
- **Human CLI PATs (`vsp_*`)**: Separate credential class for human CLI, REST HITL, and Git operations (strictly blocked on `/mcp`).

## Phase 1 (v0.1) Architecture

- **Control Plane**: Single static Go binary (`cmd/verset`, Go `1.26+`, `CGO_ENABLED=0`) bundling embedded SQLite WAL (`modernc.org/sqlite` + `goose/v3`), `chi/v5` HTTP router, SSH Git gateway (`golang.org/x/crypto/ssh`), controlled `git` + `jj` engine (`jj v0.48.0`, `git >= 2.42.0`), `/mcp` Streamable HTTP gateway, and embedded static HITL web console (`web/build/`).
- **Permissive-Only Supply Chain**: Strict **Apache-2.0** compliance across all Go and NPM dependencies (`Apache-2.0`, `MIT`, `BSD-2-Clause`, `BSD-3-Clause`, `ISC`, `Unlicense`, `0BSD` only — verified via `scripts/license-audit.sh`).
- **Unified Runtime Storage**: All persistent state resides under `$VERSET_DATA_DIR` (default `/var/lib/verset`): `db/verset.db`, `repos/`, `blobs/sha256/`, `tmp/`, and `backups/`.

---

## Quick Start with Docker Compose

Build and start the single-container control plane using [deploy/compose.yaml](deploy/compose.yaml) (exposes HTTP/Web/MCP on `:8080` and Git SSH on `:2222`, backed by named volume `verset_data:/var/lib/verset` under `1536m` RAM / `2.0` CPU limits):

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

> **Runtime base image note**: The multi-stage [Dockerfile](Dockerfile) builds the static UI in `node:22-bookworm-slim`, compiles the `CGO_ENABLED=0` Go binary in `golang:1.26-bookworm`, and runs on `debian:trixie-slim` (providing `git >= 2.47` to satisfy `jjengine`'s `git >= 2.42.0` requirement) as non-root UID/GID `10001` (`verset`) under `tini`.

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

> Note: Pass `--legacy-peer-deps` to `npm ci` (matching [Dockerfile](Dockerfile)) to bypass npm 10's optional `peerDependency` conflict on `fdir`/`picomatch` in `web/package-lock.json`.

```bash
(cd web && npm ci --legacy-peer-deps && npm run build)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/verset ./cmd/verset
./bin/verset version
```

If you use [Task](https://taskfile.dev/) with [Taskfile.yml](Taskfile.yml):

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

## Initializing a Repo & Minting Tokens

> When running inside Docker Compose, prefix CLI invocations with `docker compose -f deploy/compose.yaml exec verset verset ...` (all subcommands share the `$VERSET_DATA_DIR` SQLite DB).

### 1. Initialize a Repository (`verset repo init`)

```bash
verset repo init \
  --owner alice \
  --name demo \
  --default-branch main \
  --visibility private
```

Optional upstream mirror flags supported by `verset repo init`:
- `--mirror-url <url>` (automatically enables mirroring)
- `--mirror-interval-sec <seconds>` (polling interval; `0` uses server default or disables polling)
- `--mirror-auth-kind <none|https_token_env|ssh_key_path>`
- `--mirror-auth-ref <env_var_name_or_ssh_key_path>`
- `--bootstrap=true|false` (default `true`; auto-creates missing owner user)
- `--json` (emit structured JSON)

Trigger an on-demand mirror sync from the CLI:

```bash
verset mirror sync --repo alice/demo
```

### 2. Mint a Human CLI / Web UI PAT (`vsp_*`)

```bash
verset token mint \
  --kind human_cli_pat \
  --operator alice \
  --ttl 24h \
  --json
```

- Omit `--repo` for operator-wide PAT access across owned repositories, or pass `--repo alice/demo` to pin the PAT to one repository.
- Paste the returned `plaintext_token` (`vsp_...`) into the Web UI TopBar or pass it to Git/REST clients.

### 3. Mint a Scoped Agent Capability Token (`vsc_*`)

```bash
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
```

Notes:
- `--bootstrap` defaults to `true` (auto-creates missing operator, agent identity, or repository records).
- `--scopes` defaults to `read:repo,write:changes` when omitted; `--write-globs` defaults to `**`.
- `--deny-globs` always protects `.git/**`, `.jj/**`, `.verset/**`, `.forge/**`, `.github/workflows/**`, `.gitlab-ci.yml`, and `AGENTS.md` unless explicitly overridden, and tainted sessions add build manifests (`Makefile`, `Dockerfile`, `Taskfile.yml`, `**/AGENTS.md`).
- For HITL-1 workflows, start agents with `read:repo,write:intent_plan,read:external_context`; approving a plan via REST/UI with `grant_token_unlock: true` unlocks `write:changes` and `approved_path_globs`.

Revoke any token by its UUIDv7 ID:

```bash
verset token revoke --id <token_uuidv7> [--actor alice]
```

---

## Connecting Git Clients

### Smart HTTP (`:8080`)

Repository URL format: `http://localhost:8080/<owner>/<repo>.git`

Smart HTTP accepts either `Authorization: Bearer <vsp_...|vsc_...>` or HTTP Basic auth carrying a `vsp_` / `vsc_` token as password (or username):

```bash
export VSP_TOKEN="vsp_..."

git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  clone http://localhost:8080/alice/demo.git
```

Push standard branches or open/update an **AGit-Flow Change Stack** without creating physical `refs/for/*` branches in bare Git storage:

```bash
# Standard branch push
git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  push origin main

# AGit path syntax -> creates/updates ChangeStack + Change with jj_change_id
git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  push origin HEAD:refs/for/main/fix-auth-token -o title="Fix auth token"

# AGit push-options syntax
git -c "http.extraHeader=Authorization: Bearer ${VSP_TOKEN}" \
  push origin HEAD:refs/for/main -o topic=fix-auth-token -o title="Fix auth token" -o intent=<intent_uuidv7>
```

### Git SSH (`:2222`)

Repository URL format: `ssh://git@localhost:2222/<owner>/<repo>.git`

- The SSH server auto-generates and enforces `0600` permissions on `$VERSET_DATA_DIR/ssh_host_ed25519_key`.
- Client public keys (`ssh-ed25519`, RSA, ECDSA; weak `ssh-dss` keys are rejected) are authenticated by SHA-256 key fingerprint against active `users.ssh_public_keys_json` records:

```bash
git clone ssh://git@localhost:2222/alice/demo.git
git push origin HEAD:refs/for/main/ssh-topic -o title="SSH AGit change"
```

---

## Connecting MCP Clients

Verset serves a dual-mode **Streamable HTTP** MCP endpoint at `http://localhost:8080/mcp`:

- **Authentication**: Requires `Authorization: Bearer vsc_<token>`. Human PATs (`vsp_...`) are strictly rejected with HTTP `403 FORBIDDEN_AGENT_ONLY`.
- **Protocol Versions**: Supports `2026-07-28` (including stateless per-request tool/resource calls), `2025-11-25`, `2025-06-18`, and `2025-03-26` via the `MCP-Protocol-Version` header. JSON-RPC batch arrays (`[...]`) are rejected with `-32600` per `2025-06-18+` & `2026-07-28`.
- **Origin Guard**: Requests carrying an `Origin` header are checked against `VERSET_BASE_URL` to mitigate DNS rebinding.

Example MCP Streamable HTTP client configuration:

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

- **Resources (`7`)**:
  - `verset://session/context`
  - `verset://repo/{owner}/{repo}/agents-md{?subpath}`
  - `verset://repo/{owner}/{repo}/repomap{?focus_paths,max_tokens,ref}`
  - `verset://repo/{owner}/{repo}/intent/{intent_id}`
  - `verset://repo/{owner}/{repo}/stack/{stack_id}`
  - `verset://repo/{owner}/{repo}/change/{jj_change_id}/diff{?revision_id,max_tokens}`
  - `verset://repo/{owner}/{repo}/external/{source_kind}/{external_id}` (reading untrusted external context transitions the session/token to `tainted`, locking downstream writes & external egress)
- **Tools (`10`)**: `intent_get`, `intent_propose_plan`, `repo_map_get`, `code_search_lexical`, `change_stack_get`, `change_apply_patch`, `change_submit`, `agent_run_report`, `verification_trigger`, `verification_get`.

---

## Configuration & Systemd

In v0.1, runtime configuration is loaded from the 12 canonical `VERSET_*` environment variables (`internal/config`):

- Annotated environment file template: [deploy/verset.env.example](deploy/verset.env.example)
- Structured YAML reference (mapping each key to its `VERSET_*` variable & default): [deploy/verset.example.yaml](deploy/verset.example.yaml)
- Hardened bare-metal systemd service unit: [deploy/systemd/verset.service](deploy/systemd/verset.service)

Key defaults:
- `VERSET_DATA_DIR=/var/lib/verset`
- `VERSET_HTTP_ADDR=:8080`, `VERSET_SSH_ADDR=:2222`, `VERSET_BASE_URL=http://localhost:8080`
- `VERSET_JJ_BIN=jj` (`>= 0.48.0`), `VERSET_GIT_BIN=git` (`>= 2.42.0`)
- `VERSET_SQLITE_BUSY_TIMEOUT_MS=5000`, `VERSET_REPOMAP_MAX_TOKENS=1500` (`[256, 2048]`)
- `VERSET_VERIFY_RUNNER=external_webhook` (`rootless_container | dagger | external_webhook`), `VERSET_VERIFY_EGRESS_POLICY=deny_all`
- `VERSET_MIRROR_DEFAULT_INTERVAL=15m`, `VERSET_LOG_LEVEL=info`
- Optional `VERSET_PPROF_ADDR` (default empty = disabled; `cmd/verset` restricts enabled listeners strictly to loopback hosts such as `127.0.0.1:6060` or `[::1]:6060`)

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

- **License & Third-Party Attribution**: Verset is licensed under **Apache-2.0** ([LICENSE](LICENSE)). Full third-party notices covering Go modules, NPM dependencies, and subprocess-isolated external CLI tools (`jj v0.48.0` Apache-2.0, `git >= 2.42` GPL-2.0-only via `os/exec`) live in [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) and can be deterministically regenerated:
  ```bash
  ./scripts/generate-notices.sh
  ```
- **Dual-Stack License Audit**: Enforce ADR-004 permissive-only dependencies across Go (`go.mod` + compiled dependency graph) and frontend (`web/package-lock.json` via `web/scripts/audit-npm-licenses.mjs`):
  ```bash
  ./scripts/license-audit.sh
  ```
- **Containerized Black-Box E2E Suite**: Run multi-round end-to-end verification (health/UI/RSS baseline, Golden Path 1 Git+Mirror+AGit+Merge, Golden Path 2 MCP+HITL-1+VerificationBundle+Taint Isolation, concurrent load, and goroutine leak checks) against a `--memory=1536m --cpus=2` constrained container (defaults: `VERSET_IMAGE=verset:v0.1-rc`, `E2E_ROUNDS=5`, `E2E_LOAD_SEC=45`, `KEEP_CONTAINER=0`, optional `HOST_PORT`/`SSH_PORT`):
  ```bash
  ./scripts/e2e-container.sh
  # Example: extended 2-hour load run against a custom tag
  # VERSET_IMAGE=verset:v0.1-rc E2E_ROUNDS=5 E2E_LOAD_SEC=7200 ./scripts/e2e-container.sh
  ```

---

## Contributing & PR Process

Contributions are welcome! Before opening a pull request, please review:

- [CONTRIBUTING.md](CONTRIBUTING.md) — Go/SvelteKit coding standards, ADR-004 supply-chain license redline, Conventional Commits, AI-assisted contribution disclosure, and PR review/merge rules
- [AGENTS.md](AGENTS.md) — Repository engineering guardrails for human and coding-agent contributors
- [DESIGN.md](DESIGN.md) — GitHub Primer-inspired visual design system and WCAG-verified tokens for `web/`
- [.github/PULL_REQUEST_TEMPLATE.md](.github/PULL_REQUEST_TEMPLATE.md) — Required pre-merge PR checklist

---

## Documentation

- [Initial Product & Technical Blueprint](docs/initial-proposal.md)
- [00. Phase 1 (v0.1) ADR & Canonical Scope](docs/design/00-adr-and-v0.1-scope.md)
- [01. Database Schema, State Machines & Storage Layout](docs/design/01-database-schema.md)
- [02. VCS Gateway & Jujutsu (`jj`) Concurrency Engine](docs/design/02-vcs-and-jj-engine.md)
- [03. MCP Protocol, REST API, Zero-Trust Policy & Verification Contracts](docs/design/03-mcp-and-api-contracts.md)
- [04. Repository Structure, Tech Stack & Development Plan](docs/design/04-repo-structure-and-dev-plan.md)

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
