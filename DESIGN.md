---
version: alpha
name: Verset Primer Forge
description: >-
  GitHub Primer-inspired engineering code forge design system for Verset's
  embedded SvelteKit HITL workbench, combining flat hairline-bordered surfaces,
  dense tabular metadata, and dual light/dark code-review polarity.
colors:
  primary: "#1F2328"
  secondary: "#59636E"
  tertiary: "#0969DA"
  neutral: "#FFFFFF"
  light:
    canvas-default: "#FFFFFF"
    canvas-subtle: "#F6F8FA"
    canvas-inset: "#EFF2F5"
    fg-default: "#1F2328"
    fg-muted: "#59636E"
    fg-on-emphasis: "#FFFFFF"
    border-default: "#D1D9E0"
    border-muted: "#E1E7ED"
    accent-fg: "#0969DA"
    accent-emphasis: "#0969DA"
    accent-subtle: "#DDF4FF"
    success-fg: "#1A7F37"
    success-emphasis: "#1F883D"
    success-subtle: "#DAFBE1"
    danger-fg: "#CF222E"
    danger-emphasis: "#CF222E"
    danger-subtle: "#FFEBE9"
    attention-fg: "#9A6700"
    attention-emphasis: "#9A6700"
    attention-subtle: "#FFF8C5"
    done-fg: "#8250DF"
    done-emphasis: "#8250DF"
    done-subtle: "#FBEFFF"
    tab-indicator: "#FD8C73"
    diff-add-bg: "#E6FFEC"
    diff-add-num-bg: "#CCFFD8"
    diff-del-bg: "#FFEBE9"
    diff-del-num-bg: "#FFD7D5"
    diff-hunk-bg: "#DDF4FF"
  dark:
    canvas-default: "#0D1117"
    canvas-subtle: "#161B22"
    canvas-inset: "#010409"
    fg-default: "#E6EDF3"
    fg-muted: "#8D96A0"
    fg-on-emphasis: "#FFFFFF"
    border-default: "#30363D"
    border-muted: "#21262D"
    accent-fg: "#58A6FF"
    accent-emphasis: "#1F6FEB"
    accent-subtle: "#121D2F"
    success-fg: "#3FB950"
    success-emphasis: "#238636"
    success-subtle: "#12261E"
    danger-fg: "#F85149"
    danger-emphasis: "#DA3633"
    danger-subtle: "#2D1619"
    attention-fg: "#D29922"
    attention-emphasis: "#9A6700"
    attention-subtle: "#2B2111"
    done-fg: "#A371F7"
    done-emphasis: "#8957E5"
    done-subtle: "#241935"
    tab-indicator: "#F78166"
    diff-add-bg: "#12261E"
    diff-add-num-bg: "#1B3B2B"
    diff-del-bg: "#2D1619"
    diff-del-num-bg: "#491E22"
    diff-hunk-bg: "#121D2F"
typography:
  page-title:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Noto Sans', Helvetica, Arial, sans-serif"
    fontSize: 24px
    fontWeight: 600
    lineHeight: 1.25
    letterSpacing: -0.01em
  section-heading:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Noto Sans', Helvetica, Arial, sans-serif"
    fontSize: 16px
    fontWeight: 600
    lineHeight: 1.4
  body:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Noto Sans', Helvetica, Arial, sans-serif"
    fontSize: 14px
    fontWeight: 400
    lineHeight: 1.5
  ui-label:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Noto Sans', Helvetica, Arial, sans-serif"
    fontSize: 12px
    fontWeight: 600
    lineHeight: 1.4
  code:
    fontFamily: "ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace"
    fontSize: 12px
    fontWeight: 400
    lineHeight: 1.66
rounded:
  sm: 4px
  md: 6px
  lg: 8px
  pill: 9999px
spacing:
  xs: 4px
  sm: 8px
  md: 12px
  lg: 16px
  xl: 24px
  page-max: 1280px
motion:
  hover: 100ms
  panel: 160ms
components:
  header-bar-light:
    backgroundColor: "{colors.light.canvas-inset}"
    textColor: "{colors.primary}"
    padding: "{spacing.md}"
    typography: "{typography.body}"
  header-bar-dark:
    backgroundColor: "{colors.dark.canvas-inset}"
    textColor: "{colors.dark.fg-default}"
    padding: "{spacing.md}"
    typography: "{typography.body}"
  nav-tab-active-light:
    backgroundColor: "{colors.light.canvas-inset}"
    textColor: "{colors.light.fg-default}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  nav-tab-active-dark:
    backgroundColor: "{colors.dark.canvas-inset}"
    textColor: "{colors.dark.fg-default}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  nav-indicator-light:
    backgroundColor: "{colors.light.tab-indicator}"
    height: 2px
  nav-indicator-dark:
    backgroundColor: "{colors.dark.tab-indicator}"
    height: 2px
  divider-default-light:
    backgroundColor: "{colors.light.border-default}"
    height: 1px
  divider-default-dark:
    backgroundColor: "{colors.dark.border-default}"
    height: 1px
  divider-muted-light:
    backgroundColor: "{colors.light.border-muted}"
    height: 1px
  divider-muted-dark:
    backgroundColor: "{colors.dark.border-muted}"
    height: 1px
  button-primary-light:
    backgroundColor: "{colors.light.success-emphasis}"
    textColor: "{colors.light.fg-on-emphasis}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  button-primary-dark:
    backgroundColor: "{colors.dark.success-emphasis}"
    textColor: "{colors.dark.fg-on-emphasis}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  button-secondary-light:
    backgroundColor: "{colors.light.canvas-subtle}"
    textColor: "{colors.light.fg-default}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  button-secondary-dark:
    backgroundColor: "{colors.dark.canvas-subtle}"
    textColor: "{colors.dark.fg-default}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  button-accent-light:
    backgroundColor: "{colors.light.accent-emphasis}"
    textColor: "{colors.neutral}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  button-accent-dark:
    backgroundColor: "{colors.dark.accent-emphasis}"
    textColor: "{colors.dark.fg-on-emphasis}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  button-danger-light:
    backgroundColor: "{colors.light.danger-emphasis}"
    textColor: "{colors.light.fg-on-emphasis}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  button-danger-dark:
    backgroundColor: "{colors.dark.danger-emphasis}"
    textColor: "{colors.dark.fg-on-emphasis}"
    rounded: "{rounded.md}"
    padding: "{spacing.sm}"
    typography: "{typography.ui-label}"
  box-card-light:
    backgroundColor: "{colors.light.canvas-default}"
    textColor: "{colors.light.fg-default}"
    rounded: "{rounded.md}"
    padding: "{spacing.lg}"
  box-card-dark:
    backgroundColor: "{colors.dark.canvas-default}"
    textColor: "{colors.dark.fg-default}"
    rounded: "{rounded.md}"
    padding: "{spacing.lg}"
  link-inline-light:
    backgroundColor: "{colors.light.canvas-default}"
    textColor: "{colors.tertiary}"
    typography: "{typography.body}"
  link-inline-dark:
    backgroundColor: "{colors.dark.canvas-default}"
    textColor: "{colors.dark.accent-fg}"
    typography: "{typography.body}"
  meta-row-light:
    backgroundColor: "{colors.light.canvas-default}"
    textColor: "{colors.light.fg-muted}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  meta-row-dark:
    backgroundColor: "{colors.dark.canvas-default}"
    textColor: "{colors.dark.fg-muted}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-success-light:
    backgroundColor: "{colors.light.success-subtle}"
    textColor: "{colors.light.success-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-success-dark:
    backgroundColor: "{colors.dark.success-subtle}"
    textColor: "{colors.dark.success-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-danger-light:
    backgroundColor: "{colors.light.danger-subtle}"
    textColor: "{colors.light.danger-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-danger-dark:
    backgroundColor: "{colors.dark.danger-subtle}"
    textColor: "{colors.dark.danger-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-accent-light:
    backgroundColor: "{colors.light.accent-subtle}"
    textColor: "{colors.light.accent-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-accent-dark:
    backgroundColor: "{colors.dark.accent-subtle}"
    textColor: "{colors.dark.accent-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-ai-light:
    backgroundColor: "{colors.light.done-subtle}"
    textColor: "{colors.light.done-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  badge-ai-dark:
    backgroundColor: "{colors.dark.done-subtle}"
    textColor: "{colors.dark.done-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  pill-merged-light:
    backgroundColor: "{colors.light.done-emphasis}"
    textColor: "{colors.light.fg-on-emphasis}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  pill-merged-dark:
    backgroundColor: "{colors.dark.done-emphasis}"
    textColor: "{colors.dark.fg-on-emphasis}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  pill-taint-light:
    backgroundColor: "{colors.light.attention-subtle}"
    textColor: "{colors.light.attention-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  pill-taint-dark:
    backgroundColor: "{colors.dark.attention-subtle}"
    textColor: "{colors.dark.attention-fg}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  pill-attention-solid-light:
    backgroundColor: "{colors.light.attention-emphasis}"
    textColor: "{colors.light.fg-on-emphasis}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  pill-attention-solid-dark:
    backgroundColor: "{colors.dark.attention-emphasis}"
    textColor: "{colors.dark.fg-on-emphasis}"
    rounded: "{rounded.pill}"
    padding: "{spacing.xs}"
    typography: "{typography.ui-label}"
  diff-line-add-light:
    backgroundColor: "{colors.light.diff-add-bg}"
    textColor: "{colors.light.fg-default}"
    typography: "{typography.code}"
  diff-line-add-dark:
    backgroundColor: "{colors.dark.diff-add-bg}"
    textColor: "{colors.dark.fg-default}"
    typography: "{typography.code}"
  diff-gutter-add-light:
    backgroundColor: "{colors.light.diff-add-num-bg}"
    textColor: "{colors.light.fg-default}"
    typography: "{typography.code}"
  diff-gutter-add-dark:
    backgroundColor: "{colors.dark.diff-add-num-bg}"
    textColor: "{colors.dark.fg-default}"
    typography: "{typography.code}"
  diff-line-del-light:
    backgroundColor: "{colors.light.diff-del-bg}"
    textColor: "{colors.light.fg-default}"
    typography: "{typography.code}"
  diff-line-del-dark:
    backgroundColor: "{colors.dark.diff-del-bg}"
    textColor: "{colors.dark.fg-default}"
    typography: "{typography.code}"
  diff-gutter-del-light:
    backgroundColor: "{colors.light.diff-del-num-bg}"
    textColor: "{colors.light.fg-default}"
    typography: "{typography.code}"
  diff-gutter-del-dark:
    backgroundColor: "{colors.dark.diff-del-num-bg}"
    textColor: "{colors.dark.fg-default}"
    typography: "{typography.code}"
  diff-hunk-light:
    backgroundColor: "{colors.light.diff-hunk-bg}"
    textColor: "{colors.secondary}"
    typography: "{typography.code}"
  diff-hunk-dark:
    backgroundColor: "{colors.dark.diff-hunk-bg}"
    textColor: "{colors.dark.fg-muted}"
    typography: "{typography.code}"
---

## Overview

Verset's workbench takes **GitHub's Primer engineering forge** as its concrete visual reference: a flat, high-density code review instrument built out of `1px` hairline-bordered boxes, subtle header chrome, underline repository navigation with counter pills, and unmistakable code-diff polarity.

The interface serves human reviewers supervising autonomous coding agents through four linked workflows: **Change Stacks & Review** (styled like GitHub Pull Requests + Files Changed), **Intents & HITL-1 Plan Gate** (styled like GitHub Issues + Approval Gates), **Repos, Mirror & Tokens** (styled like GitHub Repository Settings + Personal Access Tokens), and **Audit Ledger** (styled like GitHub Organization Audit Logs). Every pixel prioritizes legibility of diffs, immutable `jj_change_id` identifiers, verification proofs, and taint-isolation boundaries over decorative ornament.

## Colors

Color carries strict semantic meaning across both light and dark polarities (switched via `.dark` on `<html>`):

- **Primary / Canvas Neutrals**: Light mode sits on `{colors.light.canvas-default}` with `{colors.light.canvas-subtle}` box headers, `{colors.light.canvas-inset}` global navigation chrome, `{colors.light.border-default}` `1px` hairlines, and `{colors.light.fg-default}` (`{colors.primary}`) ink paired with `{colors.light.fg-muted}` (`{colors.secondary}`) metadata. Dark mode mirrors GitHub Dark Default: `{colors.dark.canvas-default}` main canvas, `{colors.dark.canvas-subtle}` headers/cards, `{colors.dark.canvas-inset}` top utility chrome, `{colors.dark.border-default}` hairlines, `{colors.dark.fg-default}` text, and `{colors.dark.fg-muted}` secondary text.
- **Interactive Accent (Blue)**: `{colors.light.accent-fg}` (`{colors.tertiary}`) / `{colors.dark.accent-fg}` for links, active selections, focus rings, inline `+` diff comment triggers, and `{colors.light.diff-hunk-bg}` / `{colors.dark.diff-hunk-bg}` hunk headers. Accent emphasis uses `{colors.light.accent-emphasis}` / `{colors.dark.accent-emphasis}` and `{colors.light.accent-subtle}` / `{colors.dark.accent-subtle}`.
- **Positive / Merge / Approve (Green)**: `{colors.light.success-emphasis}` / `{colors.dark.success-emphasis}` exclusively for primary affirming actions (`Merge Stack`, `Approve Plan`, `Create`, `Submit Review` approve), Open state pills, `{colors.light.success-fg}` / `{colors.dark.success-fg}` checkmarks, and `{colors.light.success-subtle}` / `{colors.dark.success-subtle}` / `{colors.light.diff-add-bg}` / `{colors.light.diff-add-num-bg}` / `{colors.dark.diff-add-bg}` / `{colors.dark.diff-add-num-bg}` diff additions.
- **Merged / AI Attribution (Purple)**: `{colors.light.done-emphasis}` / `{colors.dark.done-emphasis}` (`{colors.light.done-fg}` / `{colors.dark.done-fg}` and `{colors.light.done-subtle}` / `{colors.dark.done-subtle}`) marks merged stacks, completed intents, and AI-authored Agent Trace line attribution badges.
- **Danger / Conflict / Revoke (Red)**: `{colors.light.danger-emphasis}` / `{colors.dark.danger-emphasis}` (`{colors.light.danger-fg}` / `{colors.dark.danger-fg}`, `{colors.light.danger-subtle}` / `{colors.dark.danger-subtle}`) marks failed checks, conflicted changes, `changes_requested`, `security_block`, revoke actions, and `{colors.light.diff-del-bg}` / `{colors.light.diff-del-num-bg}` / `{colors.dark.diff-del-bg}` / `{colors.dark.diff-del-num-bg}` diff deletions.
- **Attention / Taint / Plan Pending (Amber)**: `{colors.light.attention-fg}` / `{colors.dark.attention-fg}` with `{colors.light.attention-subtle}` / `{colors.dark.attention-subtle}` and `{colors.light.attention-emphasis}` / `{colors.dark.attention-emphasis}` marks `tainted` tokens, `tainted_origin` changes, `plan_pending` HITL-1 gates, `needs_rebase`, and flaky tests.
- **Active Navigation Indicator (Coral)**: `{colors.light.tab-indicator}` / `{colors.dark.tab-indicator}` renders the crisp `2px` underline beneath the active repository tab, echoing GitHub's iconic underline navigation bar. Neutral text fallback `{colors.neutral}` aligns with light canvas defaults.

## Typography

Typography relies on zero-network system UI sans and system monospace stacks so the embedded Go binary loads instantaneously offline with zero webfont flicker:

- **Page / PR / Intent Title** (`{typography.page-title}`): `24px` semibold with tight `-0.01em` tracking, always followed by a muted `#sequence_no`.
- **Section & Box Headers** (`{typography.section-heading}`): `16px` semibold for major pane headers; `14px` semibold for card header bars.
- **Body Prose** (`{typography.body}`): `14px` regular at `1.5` line height for descriptions, specifications, and review comments.
- **UI Labels & Controls** (`{typography.ui-label}`): `12px` semibold for buttons, badges, tab counts, table headers, and metadata keys.
- **Code, Diffs & Identifiers** (`{typography.code}`): `12px` monospace at `1.66` line height (`20px` row rhythm) with `font-variant-numeric: tabular-nums` on every `jj_change_id`, commit/tree SHA, line number gutter, token hint, and diffstat count.

## Layout

The application uses a two-tier GitHub repository chrome above a centered `1280px` (`{spacing.page-max}`) content container (expanding cleanly up to `1440px` for wide unified diffs):

1. **Global Utility Bar (`56px`)**: Full-bleed `{colors.light.canvas-inset}` / `{colors.dark.canvas-inset}` strip housing the Verset mark, interactive `owner / repo` breadcrumb selector with visibility pill, live `/api/v1/healthz` status indicator, Human PAT (`vsp_...`) control, refresh trigger, and Light/Dark toggle.
2. **Repository Underline Navigation (`48px`)**: Full-bleed `{colors.light.canvas-inset}` / `{colors.dark.canvas-inset}` strip ending in a `1px` `{colors.light.border-default}` / `{colors.dark.border-default}` divider, listing the four primary tabs with `16px` inline SVG icons, live rounded counter pills, and a `2px` bottom coral indicator (`{colors.light.tab-indicator}` / `{colors.dark.tab-indicator}`).
3. **Content Grids**:
   - **Change Stacks & Review**: Master-detail layout (`300px` left Stack & Ordered Changes rail + main GitHub PR header, segmented sub-tabs, Checks/Merge box, Review timeline, and Files Changed unified diff cards; optional `260px` right metadata rail on wide viewports for commit/tree SHAs, diffstat bars, and taint state).
   - **Intents & HITL-1 Plan Gate**: Left GitHub Issues-style bordered list (`320px`) + right Issue Detail & HITL-1 Plan Gate workspace.
   - **Repos, Mirror & Tokens**: GitHub Repository Settings layout with sticky left section index (`240px`) and clean right-column settings boxes.
   - **Audit Ledger**: Full-width GitHub Audit Log filter toolbar attached flush to a flat bordered event table.
4. **Spacing Rhythm**: Consistent `4px` (`{spacing.xs}`), `8px` (`{spacing.sm}`), `12px` (`{spacing.md}`), `16px` (`{spacing.lg}`), and `24px` (`{spacing.xl}`) increments.

## Elevation & Depth

Hierarchy comes from **surface tint stepping and crisp `1px` hairline borders**, never drop shadows:

- Recessed navigation chrome uses `canvas-inset`; card header bars, list headers, and filter toolbars use `canvas-subtle`; primary reading surfaces, diffs, and text inputs use `canvas-default`.
- Subtle `1px` borders (`border-default` on outer boxes, `border-muted` on internal row dividers) separate every structural region cleanly.
- Only floating popovers (such as the PAT configuration panel) may use a restrained hairline border plus minimal subtle separation; cards and buttons remain strictly flat.

## Shapes

- **Structural Boxes, Inputs, Buttons & File Diff Cards**: `{rounded.md}` (`6px`) uniform corner radius across every container and control.
- **Inline Code Chips & Small Tags**: `{rounded.sm}` (`4px`) for `jj_change_id` chips, path globs, and keyboard hints.
- **Modals / Drawers / Large Callouts**: `{rounded.lg}` (`8px`) for prominent alert banners and log viewers.
- **State Pills & Counter Badges**: `{rounded.pill}` (`9999px`) reserved strictly for Open/Merged/Closed PR state pills, visibility badges, and navigation counter badges.

## Motion & Micro-interaction

Interactions are instantaneous and mechanical — matching GitHub's zero-distraction developer cadence:

- Hover background and border color transitions on rows, tabs, and buttons run in `{motion.hover}` (`100ms`) ease-out.
- Collapsible diff files, log blob drawers, and PAT configuration panels transition in `{motion.panel}` (`160ms`).
- All transitions collapse to `0ms` under `prefers-reduced-motion: reduce`.

## Voice & Content Strategy

- **Direct engineering vocabulary**: Label controls with exact Verset and Git terms (`Change Stacks`, `Merge Stack`, `Approve Plan`, `Request Changes`, `Files Changed`, `Untaint`, `Revoke`). Never substitute vague marketing copy.
- **Explicit security boundaries**: Clearly mark Human-Only actions, `tainted_origin` acknowledgement requirements, and irreversible token/merge operations in calm, factual single-line notes.
- **Compact tabular identifiers**: Truncate UUIDs and SHAs via `shortID()` in headers while preserving full `jj_change_id` values and copy buttons where operators need exact strings.

## Components

Every component uses flat Primer `Box` geometry (`border-default`, `canvas-subtle` header bar, `canvas-default` body) and `16×16` inline monochrome icons:

- **Icon Set** -> `@web/src/lib/components/Icons.svelte` — `16×16` Octicon-inspired inline SVGs (`repo`, `git-pull-request`, `git-merge`, `git-commit`, `checklist`, `shield-check`, `key`, `file-diff`, `check-circle`, `x-circle`, `alert`, `comment`, `terminal`, `sliders`, `sun`, `moon`).
- **Global & Repo Header** -> `@web/src/lib/components/TopBar.svelte` — two-row GitHub header (`canvas-inset`), breadcrumb repo switcher, live `/api/v1/healthz` badge, PAT popover, theme switch, and underline tab bar with counters.
- **Change Stack PR Workbench** -> `@web/src/lib/components/StackReviewWorkbench.svelte` — Stack & Ordered Change sidebar rail, GitHub PR title header with `{components.pill-merged-light}` / `{components.pill-merged-dark}` and Open green pills, sub-view tabs (`All`, `Overview & Checks`, `Files Changed`), GitHub Merge Box, and HITL-2 Review Decision panel.
- **Unified Diff Viewer** -> `@web/src/lib/components/DiffViewer.svelte` — collapsible GitHub file diff cards (`{components.box-card-light}` / `{components.box-card-dark}`) with sticky file headers, 5-block `+`/`-` diffstat meter, `Viewed` checkbox, dual line-number gutters, blue hover `+` line-comment trigger, inline comment threads, and purple AI Agent Trace line badges.
- **Checks & Trajectory Panel** -> `@web/src/lib/components/EvidencePanel.svelte` — GitHub Checks summary card (`VerificationBundle` status, test counts, coverage delta, cache hit, static checks, terminal blob log viewer) paired with `AgentRun` OTel GenAI timeline cards.
- **Intents & HITL-1 Plan Gate** -> `@web/src/lib/components/IntentsPanel.svelte` — GitHub Issues-style filterable list and detail view with Spec Markdown, Acceptance Criteria checklist, Structured Implementation Plan steps, and Human-Only HITL-1 Plan Gate (`{components.button-primary-light}`, `{components.button-secondary-light}`, `{components.button-danger-light}`).
- **Repository Settings & Tokens** -> `@web/src/lib/components/RepoTokenPanel.svelte` — GitHub Settings two-column layout for Create Repository, Upstream Mirror Bridge, HITL Security Policy toggles, Agent Identities, and scoped `vsc_` Capability Tokens with `{components.pill-taint-light}` / `{components.pill-taint-dark}` warnings.
- **Immutable Audit Ledger** -> `@web/src/lib/components/AuditPanel.svelte` — GitHub Audit Log search/filter bar joined flush to a tabular append-only event stream.

## Do's and Don'ts

- **Don't** use generic sky-blue SaaS gradients, glowing hover shadows, glassmorphism blur overlays, or heavy drop shadows on cards or buttons.
- **Don't** make standard action buttons full-pill (`9999px`); keep all buttons and inputs at `6px` (`{rounded.md}`).
- **Don't** replace GitHub's semantic green primary buttons (`Merge Stack`, `Approve Plan`, `New Intent`) with blue or slate fills.
- **Don't** hide `jj_change_id`, `tainted_origin`, or `VerificationBundle` check states behind extra hover tooltips — display them directly in scannable monochrome/semantic badges.
- **Don't** introduce external icon packages, Google Fonts CDN links, or non-permissive npm packages; keep all icons inline SVG and all typography on local system stacks (ADR-004).
- **Do** preserve `1px` hairline borders and subtle header tinting (`canvas-subtle` header over `canvas-default` body) on every Box container.
- **Do** use `tabular-nums` monospace typography for line numbers, diffstats, token counts, costs, timestamps, and commit/change IDs.
- **Do** support both GitHub Light and GitHub Dark Default polarities with WCAG AA+ contrast verified by `@google/design.md lint`.
- **Do** keep every existing `data-testid` attribute intact so Playwright E2E checks remain deterministic.
