---
description: Verset repository engineering guardrails, ADR-004 permissive license redline, container/frontend build constraints, and pre-push hygiene.
---

# Verset Repository Rules

## 1. Supply-Chain License Redline (ADR-004)
- Allowed licenses ONLY across all Go and NPM dependencies: `Apache-2.0`, `MIT`, `BSD-2-Clause`, `BSD-3-Clause`, `ISC`, `Unlicense`, `0BSD`.
- Strictly forbidden (zero tolerance): `GPL`, `LGPL`, `AGPL`, `MPL`, `FSL`, `CDDL`, `EPL`, `CC-BY`.
  - Never add `odvcencio/gotreesitter`, `vite@8`, `@tailwindcss/vite`/`lightningcss` (`MPL-2.0`), or `autoprefixer`/`caniuse-lite` (`CC-BY-4.0`).
  - Never copy external `CC-BY 4.0` documentation (e.g., `modern-web-guidance` guides) into the repository.
- After any `go.mod` or `web/package-lock.json` change, run:
  - `./scripts/license-audit.sh`
  - `./scripts/generate-notices.sh` (keep `THIRD_PARTY_NOTICES` synced)

## 2. Build, Runtime & Container Constraints
- Go control plane must remain a static binary (`CGO_ENABLED=0`, `modernc.org/sqlite`).
- Runtime requires `git >= 2.42.0` and `jj >= 0.48.0`:
  - Keep `Dockerfile` runtime stage on `debian:trixie-slim` (never `debian:bookworm-slim`, which ships `git 2.39.5` and fails `jjengine.ResolveBinaries` at startup).
- Frontend (`web/`) uses SvelteKit 2 + Tailwind 3 + Vite 7 embedded via `//go:embed all:build`:
  - Follow [DESIGN.md](DESIGN.md) as the visual design source of truth; run `npx --yes @google/design.md lint DESIGN.md` and keep `web/src/styles/design-tokens.css` synced after any token edit.
  - Install dependencies with `npm ci --legacy-peer-deps` (bypasses npm 10 `fdir`/`picomatch` optional peerDependency conflict in `web/package-lock.json`).
  - Never commit built assets under `web/build/*` (only `web/build/placeholder.txt` is tracked).

## 3. VCS (`jj`) & MCP Implementation Invariants
- `jj workspace add -r <target>` creates a new child commit on top of `<target>` — when amending `<target>` in place, explicitly run `jj edit <target>` inside the workspace.
- In MCP `2026-07-28` stateless mode, clients must send the `Mcp-Name` header on `tools/call`, `resources/read`, and `prompts/get`.
- Keep `VERSET_PPROF_ADDR` disabled by default and restricted strictly to loopback addresses (`127.0.0.1`, `::1`, `localhost`).

## 4. Verification & Pre-Push Hygiene
- Follow [CONTRIBUTING.md](CONTRIBUTING.md) for coding conventions, Conventional Commits, and PR checklists.
- Before committing or pushing:
  - Run `go vet ./...`, `go test -count=1 -race ./...`, `./scripts/license-audit.sh`, `(cd web && npm run check && npm run build)`, and `npx --yes @google/design.md lint DESIGN.md` (when UI/design files change).
  - Use relative Markdown links inside `docs/` — never commit local `file:///...` machine paths.
  - Ensure no temporary binaries (`bin/`), SQLite databases (`*.db*`), sockets (`*.sock`), or secrets are tracked.
