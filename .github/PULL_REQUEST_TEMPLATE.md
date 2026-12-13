## Summary

<!-- Briefly describe what this PR changes and why. -->

- Related Issue / Intent: <!-- e.g. Closes #123 or Intent #4 -->

## Change Type

- [ ] Bug fix (`fix:`)
- [ ] New feature (`feat:`)
- [ ] Refactor (`refactor:`)
- [ ] Documentation (`docs:`)
- [ ] Build / CI / Dependencies (`chore:`)
- [ ] UI / Visual Design System (`DESIGN.md` / `web/`)

## Verification Evidence

<!-- List the exact commands you ran locally and key results. -->

- [ ] `go vet ./...`
- [ ] `go test -count=1 -race ./...`
- [ ] `./scripts/license-audit.sh`
- [ ] `(cd web && npm run check && npm run build)` *(if `web/` touched)*
- [ ] `npx --yes @google/design.md lint DESIGN.md` *(if `DESIGN.md` or `web/` tokens touched)*
- [ ] `docker build` / `./scripts/e2e-container.sh` *(if `Dockerfile`, `deploy/`, or startup logic touched)*

## AI-Assisted Contribution Disclosure

<!-- Per CONTRIBUTING.md §3.3, disclose agent assistance and confirm human review of all changes. -->

- [ ] No AI coding agent was used
- [ ] AI coding agent assisted (agent/model: `...`), and I personally reviewed and verified every line changed

## Supply-Chain, Security & Hygiene Checklist

- [ ] **ADR-004 License Redline**: No `GPL`, `LGPL`, `AGPL`, `MPL`, `FSL`, `CDDL`, `EPL`, or `CC-BY` dependencies or copied docs were introduced
- [ ] If `go.mod` or `web/package-lock.json` changed, ran `./scripts/generate-notices.sh` and updated `THIRD_PARTY_NOTICES`
- [ ] No built frontend assets (`web/build/*` except `placeholder.txt`), temp binaries (`bin/`), SQLite files (`*.db*`), or secrets are staged
- [ ] All Markdown links in `docs/` and root docs are relative (no local `file:///...` machine paths)
- [ ] Server-side security invariants preserved (`CGO_ENABLED=0`, Author/Approver isolation, PathGuard, sticky taint, loopback-only `VERSET_PPROF_ADDR`)

## Screenshots (UI Changes Only)

<!-- Attach Light and Dark theme screenshots when modifying `web/` or `DESIGN.md`. -->
