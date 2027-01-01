<div align="center">
  <img src="docs/assets/verset-logo-light.svg" alt="Verset" width="360" />

  <p><strong>AI-native code hosting and human-agent collaboration.</strong></p>

  <p>
    <a href="https://github.com/lska367/verset/actions/workflows/ci.yml"><img src="https://github.com/lska367/verset/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-0969da.svg" alt="Apache-2.0" /></a>
    <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8.svg?logo=go&amp;logoColor=white" alt="Go 1.26+" /></a>
  </p>
</div>

Verset is a self-hosted code forge designed for teams building with coding agents. It connects task plans, Jujutsu-backed change stacks, agent runs, and reproducible verification in one platform, while supporting standard Git clients.

## What it includes

- **Human-in-the-loop workflows** for approving agent plans and reviewing changes.
- **Git and Jujutsu change stacks** with repository browsing, diffs, and merge controls.
- **Agent integrations** through a zero-trust MCP gateway, scoped tokens, and run telemetry.
- **Verification evidence** with test results, diagnostics, coverage, and signed attestations.
- **A single-node deployment** built around a static Go server and embedded web workbench.

<p align="center">
  <img src="docs/assets/screenshots/diff-light.png" alt="Verset change stack review workbench" width="100%" />
</p>

## Quick start

Requirements: Docker with Compose.

```bash
docker compose -f deploy/compose.yaml up -d --build
curl -fsS http://localhost:8080/api/v1/healthz
```

When the health check succeeds, open [http://localhost:8080](http://localhost:8080). The web UI and HTTP APIs use port `8080`; Git over SSH uses port `2222`.

## Documentation

- [User guide](docs/user-guide.md) — setup, CLI, Git, MCP, API, configuration, and operations.
- [Architecture and implementation docs](docs/design/00-adr-and-v0.1-scope.md) — product scope and design decisions.
- [Database schema](docs/design/01-database-schema.md)
- [Git, Jujutsu, and mirror design](docs/design/02-vcs-and-jj-engine.md)
- [MCP, API, and verification contracts](docs/design/03-mcp-and-api-contracts.md)
- [Project structure and delivery plan](docs/design/04-repo-structure-and-dev-plan.md)
- [Contributing](CONTRIBUTING.md)

## Build from source

See the [user guide](docs/user-guide.md#building-from-source) for prerequisites and detailed steps. The short version:

```bash
./scripts/fetch-jj-binary.sh
(cd web && npm ci --legacy-peer-deps && npm run build)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/verset ./cmd/verset
```

Verset is licensed under the [Apache License 2.0](LICENSE).
