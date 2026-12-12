# Verset

**Verset** is an open-source, AI-native code hosting and human-agent collaboration platform licensed under the **Apache-2.0** license.

Designed for 5–50 person AI-native engineering teams and self-hosted developers, Verset replaces loose Branch-PR workflows with four natively linked primitives:

1. **Intent / Spec (`Intent`)** — Task specifications, repository rules (`AGENTS.md`), and **HITL-1 Plan Gate** approval snapshots before write scopes are unlocked.
2. **Stable Change Stack (`ChangeStack` & `Change`)** — Jujutsu (`jj`) concurrency semantics anchored on immutable `jj_change_id` values, first-class conflicts, and operation-log recovery, while maintaining 100% standard `git` HTTP/SSH and AGit-Flow compatibility.
3. **Agent Run / Trajectory (`AgentRun`)** — Structured `OpenTelemetry GenAI` (`gen_ai.*`) and `Agent Trace` execution telemetry with content-addressed blob storage.
4. **Reproducible Verification (`VerificationBundle`)** — Evidence bundles bound to `(change_id, tree_sha)` with environment digests, test/SAST summaries, flaky tracking, and isolated sandbox adapters (`rootless_container`, `dagger`, `external_webhook`).

## Core Security & Identity Model

- **Dual-Subject Identity (`Operator × AgentIdentity`)**: Separates the accountable human operator (`operator_id`) from the autonomous coding/reviewing agent (`agent_identity_id`), eliminating `Author = Approver` deadlocks while strictly blocking self-approval by agents at both policy and database layers.
- **Scoped Capability Tokens (`vsc_*`) & Taint Isolation**: Short-lived tokens bound to `operator_id × agent_identity_id × repo_id` (and optional `intent_id`), path allowlists/denylists, token/cost budgets, and sticky taint tracking (`clean | tainted | quarantined`) to structurally break the Lethal Trifecta.
- **Human CLI PATs (`vsp_*`)**: Separate credential class for human CLI/Git operations.

## Phase 1 (v0.1) Architecture

- **Control Plane**: Single static Go binary (`cmd/verset`, Go `1.26+`, `CGO_ENABLED=0`) bundling embedded SQLite WAL (`modernc.org/sqlite` + `goose/v3`), `chi/v5` HTTP router, SSH Git gateway, controlled `git` + `jj` engine, `/mcp` Streamable HTTP gateway, and embedded static HITL web console (`web/build/`).
- **Permissive-Only Supply Chain**: Strict **Apache-2.0** compliance across all dependencies (`Apache-2.0`, `MIT`, `BSD-2-Clause`, `BSD-3-Clause`, `ISC`, `Unlicense`, `0BSD` only — verified via `scripts/license-audit.sh`).
- **Unified Runtime Storage**: All persistent state resides under `$VERSET_DATA_DIR` (default `/var/lib/verset`): `db/verset.db`, `repos/`, `blobs/sha256/`, `tmp/`, and `backups/`.

## Documentation

- [Initial Product & Technical Blueprint](docs/initial-proposal.md)
- [00. Phase 1 (v0.1) ADR & Canonical Scope](docs/design/00-adr-and-v0.1-scope.md)
- [01. Database Schema, State Machines & Storage Layout](docs/design/01-database-schema.md)
- [02. VCS Gateway & Jujutsu (`jj`) Concurrency Engine](docs/design/02-vcs-and-jj-engine.md)
- [03. MCP Protocol, REST API, Zero-Trust Policy & Verification Contracts](docs/design/03-mcp-and-api-contracts.md)
- [04. Repository Structure, Tech Stack & Development Plan](docs/design/04-repo-structure-and-dev-plan.md)

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
