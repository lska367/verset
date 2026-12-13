# Contributing to Verset

Thank you for your interest in contributing to **Verset**! Because Verset is an Apache-2.0, zero-trust, AI-native code hosting control plane, every contribution—whether authored by a human, a coding agent, or both—must follow the repository code standards, supply-chain rules, and pull request workflow below.

> **Quick References**
> - Agent & engineering guardrails: [AGENTS.md](AGENTS.md)
> - Frontend visual design system: [DESIGN.md](DESIGN.md)
> - Phase 1 (v0.1) ADRs & architecture specs: [docs/design/00-adr-and-v0.1-scope.md](docs/design/00-adr-and-v0.1-scope.md)
> - Pull request checklist: [.github/PULL_REQUEST_TEMPLATE.md](.github/PULL_REQUEST_TEMPLATE.md)

---

## 1. Prerequisites & Local Setup

| Tool | Minimum Version | Notes |
| :--- | :--- | :--- |
| **Go** | `1.26+` | Static builds (`CGO_ENABLED=0`) |
| **Git** | `>= 2.42.0` | Enforced at startup by `jjengine.ResolveBinaries` |
| **Jujutsu (`jj`)** | `>= 0.48.0` | Install pinned static binary via `./scripts/fetch-jj-binary.sh` |
| **Node.js / npm** | Node `22+` / npm `10+` | Required only for building `web/` static assets |
| **Docker** *(optional)* | Engine `24+` + Compose v2 | Required for container build & `./scripts/e2e-container.sh` |

```bash
# 1. Install pinned static jj v0.48.0 (SHA-256 verified)
./scripts/fetch-jj-binary.sh

# 2. Build embedded SvelteKit frontend
(cd web && npm ci --legacy-peer-deps && npm run build)

# 3. Verify tests, static analysis, and licenses
go vet ./...
go test -count=1 -race ./...
./scripts/license-audit.sh
```

---

## 2. Code Requirements & Engineering Standards

### 2.1 Supply-Chain License Redline (ADR-004 — Zero Tolerance)
Verset is licensed under **Apache-2.0** and enforces a strict permissive-only dependency supply chain across both Go and NPM:
- **Allowed licenses ONLY**: `Apache-2.0`, `MIT`, `BSD-2-Clause`, `BSD-3-Clause`, `ISC`, `Unlicense`, `0BSD`.
- **Strictly forbidden**: `GPL`, `LGPL`, `AGPL`, `MPL`, `FSL`, `CDDL`, `EPL`, `CC-BY`.
  - Never introduce copyleft or weak-copyleft packages (for example `odvcencio/gotreesitter`, `vite@8`, `@tailwindcss/vite`/`lightningcss` under `MPL-2.0`, or `autoprefixer`/`caniuse-lite` under `CC-BY-4.0`).
  - Never copy external `CC-BY 4.0` documentation text into the repository.
- Any PR modifying `go.mod`, `go.sum`, `web/package.json`, or `web/package-lock.json` **must**:
  1. Pass `./scripts/license-audit.sh` with zero violations;
  2. Regenerate [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) via `./scripts/generate-notices.sh` and commit the updated file.

### 2.2 Go Control Plane (`cmd/`, `internal/`)
- **Static binary invariant**: Keep `CGO_ENABLED=0` cleanly buildable with `modernc.org/sqlite`. Do not introduce CGO dependencies.
- **Formatting & static checks**: Run `gofmt -s -w .` and `go vet ./...` with zero warnings.
- **Error handling & security**:
  - Wrap errors with context (`fmt.Errorf("...: %w", err)`); never silently discard errors on security, storage, or VCS paths.
  - Keep all REST errors aligned with RFC 9457 (`application/problem+json`).
  - Enforce server-side authorization (`Human-Only` gates, `Author/Approver` isolation, `PathGuard`, and sticky taint checks) inside `internal/auth`, `internal/hitl`, `internal/mcp`, and `internal/api`—never rely on UI-only checks.
  - Never bind diagnostic endpoints (`VERSET_PPROF_ADDR`) to non-loopback addresses or enable them by default.
- **SQLite & `jj` concurrency invariants**:
  - Preserve per-repository write mutex + `flock` lock ordering: never invoke external `git`/`jj` subprocesses while holding a SQLite write transaction.
  - Remember `jj workspace add -r <target>` creates a child commit on top of `<target>`; when amending `<target>` in place, explicitly run `jj edit <target>`.
  - Keep `audit_events` append-only and never bypass database immutability triggers.
- **MCP protocol compliance**:
  - Maintain dual-mode Streamable HTTP support (`2025-03-26`/`06-18`/`11-25` stateful and `2026-07-28` stateless, including `Mcp-Name` enforcement on `tools/call`, `resources/read`, and `prompts/get`).
  - Keep `vsp_` PATs strictly blocked on `/mcp`.
- **Testing**:
  - Every bug fix or feature must include focused unit or integration tests; concurrency-sensitive changes must pass `go test -count=1 -race ./...`.
  - Keep tests deterministic and offline-capable (no flaky external internet dependencies).

### 2.3 Frontend (`web/`) & Visual Design System (`DESIGN.md`)
- **Stack**: SvelteKit 2 + Svelte 5 runes + Tailwind CSS 3 + Vite 7 (`@sveltejs/adapter-static`), embedded into Go via `//go:embed all:build`.
- **Single source of truth for styling**:
  - All colors, typography, radii, spacing, and component contrast contracts are defined in [DESIGN.md](DESIGN.md).
  - If you change tokens in `DESIGN.md`, regenerate `web/src/styles/design-tokens.css` and validate with zero errors/warnings:
    ```bash
    npx --yes @google/design.md lint DESIGN.md
    { echo "/* Auto-generated from DESIGN.md via: npx @google/design.md export --format css-vars --prefix gh DESIGN.md */"; npx --yes @google/design.md export --format css-vars --prefix gh DESIGN.md; } > web/src/styles/design-tokens.css
    ```
  - Use semantic `gh-*` Tailwind tokens and `.gh-*` utility classes so both GitHub Light and GitHub Dark Default themes stay WCAG AA+ compliant.
  - Do not add external icon libraries or webfont CDNs; use inline SVGs in `web/src/lib/components/Icons.svelte` and system font stacks.
- **Type & build checks**:
  - Run `(cd web && npm run check && npm run build)` with zero errors and zero warnings.
  - Preserve existing `data-testid` attributes used by Playwright E2E checks unless intentionally updating the corresponding tests.
  - **Never commit built assets** under `web/build/*` (only `web/build/placeholder.txt` is tracked).

### 2.4 Container, Deployment & Documentation Hygiene
- Keep [Dockerfile](Dockerfile) runtime stage on `debian:trixie-slim` (providing `git >= 2.47` to satisfy `git >= 2.42.0`; never downgrade to `debian:bookworm-slim`) and running as non-root UID/GID `10001`.
- Verify `docker compose -f deploy/compose.yaml config >/dev/null` after editing `deploy/`.
- Use **relative Markdown links** inside `README.md`, `CONTRIBUTING.md`, `DESIGN.md`, and `docs/`—never commit local `file:///...` machine paths.
- Never commit secrets, credentials, temporary binaries (`bin/`), SQLite database files (`*.db*`), or Unix sockets (`*.sock`).

---

## 3. Branching, Commit & Pull Request Workflow

### 3.1 Before Writing Code
- For small bug fixes or docs improvements, open a PR directly.
- For architectural changes, schema migrations, MCP/API contract updates, or new dependencies, **open an Issue or discussion first** to align on scope and ADR compliance (especially v0.1 vs. Phase 2 boundaries).

### 3.2 Branching & Commit Conventions
- Branch off the latest `main` using a descriptive branch name:
  - `feat/<short-topic>` — new feature or capability
  - `fix/<short-topic>` — bug fix
  - `refactor/<short-topic>` — internal restructuring without behavior change
  - `docs/<short-topic>` — documentation updates
  - `chore/<short-topic>` — build, CI, dependency, or maintenance work
- Keep PRs **small, focused, and single-purpose**. Split unrelated refactors into separate PRs (or stacked PRs).
- Follow **Conventional Commits** for commit messages and PR titles:
  - Examples: `feat(mcp): enforce Mcp-Name header on resources/read`, `fix(jjengine): disarm push lease watchdog before commit`, `docs: clarify systemd deployment permissions`.

### 3.3 AI-Assisted Contributions (Human-in-the-Loop Policy)
Verset welcomes AI-assisted development, subject to the same accountability model Verset enforces on its own platform:
1. **Human accountability**: The human PR author is fully responsible for every line submitted. Do not open unreviewed, drive-by AI PRs.
2. **Disclose AI assistance**: Note in the PR description if coding agents were used and which verification commands you personally ran to confirm correctness.
3. **No agent self-approval**: All PRs require review and approval from a human maintainer before merging.

### 3.4 Opening a Pull Request
1. Rebase onto the latest `main` (`git fetch origin && git rebase origin/main`).
2. Run the local pre-PR verification suite:
   ```bash
   go vet ./...
   go test -count=1 -race ./...
   ./scripts/license-audit.sh
   (cd web && npm run check && npm run build)
   npx --yes @google/design.md lint DESIGN.md
   ```
   *(If you modified `Dockerfile`, `deploy/`, or container startup logic, also run `docker build -t verset:v0.1-rc .` and `./scripts/e2e-container.sh`.)*
3. Open a PR against `main` and fill out every applicable section in [.github/PULL_REQUEST_TEMPLATE.md](.github/PULL_REQUEST_TEMPLATE.md).
4. For UI changes in `web/`, attach before/after screenshots (Light and Dark themes).

### 3.5 Code Review & Merge Rules
- **Required CI gates**: All checks in [.github/workflows/ci.yml](.github/workflows/ci.yml) (`license-and-hygiene`, `web-and-design`, `go-vet-and-test`, `docker-build`) must be green before merge.
- **Review turnaround & feedback**:
  - Address review comments in follow-up commits during active review (avoid force-pushing mid-review unless asked to rebase, so reviewers can inspect incremental diffs cleanly).
  - Resolve blocking security, race-condition, or license findings before requesting re-review.
- **Merge strategy**:
  - Maintainers merge approved PRs using **Squash and merge** (for single-topic PRs) or **Rebase and merge** (for clean multi-commit stacks), maintaining a linear `main` history.
  - Delete merged feature branches after merge.

---

## 4. Security Vulnerabilities

Do **not** open public GitHub issues for suspected security vulnerabilities (authentication bypass, taint-isolation escape, path traversal, or sandbox breakout). Report them privately via GitHub Security Advisories on `lska367/verset` or contact the maintainer directly with minimal reproduction steps.

---

## 5. License

By contributing to Verset, you agree that your contributions will be licensed under the [Apache License, Version 2.0](LICENSE).
