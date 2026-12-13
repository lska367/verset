<script lang="ts">
  import type {
    AuditEvent,
    HealthzResponse,
    MissionAgentRunItem,
    MissionControlResponse,
    MissionControlSummary,
    MissionIntentItem,
    MissionStackItem,
    MissionTokenItem,
    Notification,
    OrgSummary,
    RepoSummary,
    User
  } from '../types';
  import * as api from '../api';
  import { repoTabPath } from '../router';
  import {
    formatDurationMs,
    formatTokens,
    formatUSD,
    formatUTC,
    shortID,
    statusBadgeClasses
  } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    currentUser: User | null;
    repos: RepoSummary[];
    orgs: OrgSummary[];
    missionSummary: MissionControlSummary | null;
    notifications: Notification[];
    unreadCount: number;
    health: HealthzResponse | null;
    sseTick: number;
    onNavigate: (path: string) => void;
    onOpenNewRepo: (orgSlug?: string) => void;
    onOpenAuth: () => void;
    onRefreshAll: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    currentUser,
    repos,
    orgs,
    missionSummary,
    notifications,
    unreadCount,
    health,
    sseTick,
    onNavigate,
    onOpenNewRepo,
    onOpenAuth,
    onRefreshAll,
    onNotify
  }: Props = $props();

  let repoFilter = $state('');
  let showAllSidebarRepos = $state(false);
  let quickSearch = $state('');
  let feedTab = $state<'all' | 'runs' | 'audit'>('all');

  let missionData = $state<MissionControlResponse | null>(null);
  let missionLoading = $state(false);
  let missionError = $state<string | null>(null);
  let refreshing = $state(false);
  let loadSeq = 0;

  async function loadMission() {
    if (!currentUser) {
      missionData = null;
      missionError = null;
      return;
    }
    const seq = ++loadSeq;
    missionLoading = true;
    missionError = null;
    try {
      const data = await api.getMissionControl(20);
      if (seq === loadSeq) {
        missionData = data;
      }
    } catch (err) {
      if (seq === loadSeq) {
        missionError = err instanceof Error ? err.message : 'Unable to load Mission Control feed';
      }
    } finally {
      if (seq === loadSeq) {
        missionLoading = false;
      }
    }
  }

  $effect(() => {
    const _uid = currentUser?.id;
    const _tick = sseTick;
    void _uid;
    void _tick;
    void loadMission();
  });

  const summary = $derived<MissionControlSummary | null>(
    missionData?.summary ?? missionSummary ?? null
  );

  const pendingPlans = $derived<MissionIntentItem[]>(missionData?.pending_plan_intents ?? []);
  const pendingStacks = $derived<MissionStackItem[]>(missionData?.pending_review_stacks ?? []);
  const activeTokens = $derived<MissionTokenItem[]>(missionData?.active_capability_tokens ?? []);
  const recentRuns = $derived<MissionAgentRunItem[]>(missionData?.recent_agent_runs ?? []);
  const recentAudits = $derived<AuditEvent[]>(missionData?.recent_audit_events ?? []);
  const registeredAgents = $derived(missionData?.registered_agents ?? []);

  const totalPendingReview = $derived(
    summary ? summary.pending_hitl1 + summary.pending_hitl2 : pendingPlans.length + pendingStacks.length
  );

  const filteredSidebarRepos = $derived.by(() => {
    const q = repoFilter.trim().toLowerCase();
    const list = q
      ? repos.filter(
          (r) =>
            `${r.owner_slug}/${r.name}`.toLowerCase().includes(q) ||
            (r.description || '').toLowerCase().includes(q)
        )
      : repos;
    return showAllSidebarRepos ? list : list.slice(0, 10);
  });

  const repoById = $derived.by(() => {
    const m = new Map<string, RepoSummary>();
    for (const r of repos) m.set(r.id, r);
    return m;
  });

  type FeedEntry =
    | { kind: 'run'; id: string; timestamp: string; run: MissionAgentRunItem }
    | { kind: 'audit'; id: string; timestamp: string; event: AuditEvent };

  const combinedFeed = $derived.by<FeedEntry[]>(() => {
    const entries: FeedEntry[] = [];
    if (feedTab === 'all' || feedTab === 'runs') {
      for (const run of recentRuns) {
        entries.push({
          kind: 'run',
          id: `run:${run.id}`,
          timestamp: run.started_at || run.created_at,
          run
        });
      }
    }
    if (feedTab === 'all' || feedTab === 'audit') {
      for (const ev of recentAudits) {
        entries.push({
          kind: 'audit',
          id: `audit:${ev.id}`,
          timestamp: ev.created_at,
          event: ev
        });
      }
    }
    entries.sort((a, b) => (b.timestamp || '').localeCompare(a.timestamp || ''));
    return entries.slice(0, 24);
  });

  function splitSlug(slug: string): [string, string] {
    const idx = slug.indexOf('/');
    if (idx === -1) return [slug, ''];
    return [slug.slice(0, idx), slug.slice(idx + 1)];
  }

  function visibilityIcon(vis: string): IconName {
    if (vis === 'public') return 'repo';
    if (vis === 'internal') return 'building';
    return 'lock';
  }

  function auditEventIcon(ev: AuditEvent): IconName {
    const t = (ev.event_type || '').toLowerCase();
    if (t.includes('merge')) return 'git-merge';
    if (t.includes('release')) return 'tag';
    if (t.includes('taint') || ev.severity === 'security_block' || ev.severity === 'critical') {
      return 'shield-alert';
    }
    if (t.includes('verify') || t.includes('attest')) return 'shield-check';
    if (t.includes('intent') || t.includes('plan')) return 'checklist';
    if (t.includes('stack') || t.includes('review')) return 'git-pull-request';
    if (t.includes('token')) return 'key';
    if (t.includes('agent')) return 'bot';
    if (t.includes('repo')) return 'repo';
    return 'activity';
  }

  function tokenBudgetRatio(tok: MissionTokenItem): number | null {
    if (tok.max_cost_usd && tok.max_cost_usd > 0) {
      return Math.min(100, Math.round((tok.spent_cost_usd / tok.max_cost_usd) * 100));
    }
    if (tok.max_tokens && tok.max_tokens > 0) {
      return Math.min(100, Math.round((tok.used_tokens / tok.max_tokens) * 100));
    }
    return null;
  }

  function handleQuickSearch(e: SubmitEvent) {
    e.preventDefault();
    const term = quickSearch.trim();
    if (!term) {
      onNavigate('/search');
      return;
    }
    onNavigate(`/search?q=${encodeURIComponent(term)}`);
  }

  async function handleRefreshDashboard() {
    refreshing = true;
    try {
      await Promise.all([onRefreshAll(), loadMission()]);
      onNotify('success', 'Dashboard refreshed');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to refresh dashboard');
    } finally {
      refreshing = false;
    }
  }
</script>

<div class="gh-page-wide" data-testid="home-dashboard-page" data-sse-tick={sseTick}>
  {#if !currentUser}
    <!-- Signed-out GitHub-style Landing CTA -->
    <div class="mx-auto max-w-4xl space-y-6 py-4" data-testid="empty-repo-state">
      <section class="gh-card overflow-hidden">
        <div class="home-hero px-6 py-10 text-center sm:px-10">
          <div class="mx-auto flex h-14 w-14 items-center justify-center rounded-xl border border-gh-border bg-gh-canvas text-gh-accent shadow-sm">
            <Icons name="verset" size={28} />
          </div>
          <h1 class="mt-4 text-2xl font-semibold tracking-tight text-gh-fg">
            Verset Control Plane
          </h1>
          <p class="mx-auto mt-2 max-w-xl text-sm leading-relaxed text-gh-muted">
            Intent-first Jujutsu (<code class="font-mono text-gh-fg">jj</code>) code collaboration and Coding Agent governance. Review plans before writes, inspect stacked diffs with verifiable DSSE attestations, and supervise scoped capability tokens.
          </p>
          <div class="mt-6 flex flex-wrap items-center justify-center gap-3">
            <button
              type="button"
              onclick={onOpenAuth}
              class="gh-btn-primary px-4 py-2 text-sm"
              data-testid="home-signin-btn"
            >
              <Icons name="log-in" size={15} />
              <span>Sign In / Configure PAT</span>
            </button>
            <button
              type="button"
              onclick={() => onNavigate('/repositories')}
              class="gh-btn px-4 py-2 text-sm"
            >
              <Icons name="repo" size={15} />
              <span>Explore Repositories</span>
            </button>
          </div>
        </div>

        <div class="grid grid-cols-1 divide-y divide-gh-border-muted border-t border-gh-border bg-gh-subtle sm:grid-cols-3 sm:divide-x sm:divide-y-0">
          <div class="p-4">
            <div class="flex items-center gap-2 text-xs font-semibold text-gh-fg">
              <Icons name="checklist" size={14} class="text-gh-accent" />
              <span>HITL-1 Plan Gate</span>
            </div>
            <p class="mt-1 text-xs text-gh-muted">
              Require structured change plans and approved write globs before coding agents mutate repository trees.
            </p>
          </div>
          <div class="p-4">
            <div class="flex items-center gap-2 text-xs font-semibold text-gh-fg">
              <Icons name="git-pull-request" size={14} class="text-gh-done" />
              <span>Stacked jj Reviews</span>
            </div>
            <p class="mt-1 text-xs text-gh-muted">
              Review multi-commit Change Stacks with inline suggestions, Best-of-N comparisons, and clean rebases.
            </p>
          </div>
          <div class="p-4">
            <div class="flex items-center gap-2 text-xs font-semibold text-gh-fg">
              <Icons name="shield-check" size={14} class="text-gh-success" />
              <span>Zero-Trust Capabilities</span>
            </div>
            <p class="mt-1 text-xs text-gh-muted">
              Repository-scoped <code class="font-mono">vsc_</code> tokens with taint tracking, budget caps, and full audit trails.
            </p>
          </div>
        </div>
      </section>

      {#if repos.length > 0}
        <section class="gh-card">
          <div class="gh-card-header">
            <span class="flex items-center gap-2">
              <Icons name="globe" size={14} class="text-gh-muted" />
              <span>Public Repositories</span>
              <span class="gh-counter">{repos.length}</span>
            </span>
            <button
              type="button"
              onclick={() => onNavigate('/repositories')}
              class="text-xs font-medium text-gh-accent hover:underline"
            >
              View all →
            </button>
          </div>
          <div class="divide-y divide-gh-border-muted">
            {#each repos.slice(0, 6) as r (r.id)}
              <div class="gh-card-row">
                <div class="min-w-0 flex-1">
                  <div class="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onclick={() =>
                        onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)}
                      class="font-mono text-xs font-semibold text-gh-accent hover:underline"
                    >
                      {r.owner_slug}/{r.name}
                    </button>
                    <span class="gh-pill">{r.visibility}</span>
                  </div>
                  {#if r.description}
                    <p class="mt-0.5 text-xs text-gh-muted">{r.description}</p>
                  {/if}
                </div>
                <span class="shrink-0 font-mono text-[11px] text-gh-muted">
                  {r.open_stacks_count} stacks
                </span>
              </div>
            {/each}
          </div>
        </section>
      {/if}
    </div>
  {:else}
    <!-- Authentic 3-Column GitHub Home Dashboard -->
    <div class="gh-grid-3">
      <!-- LEFT SIDEBAR: Top Repositories & Your Organizations -->
      <aside class="space-y-4">
        <div class="gh-card" data-testid="home-top-repos">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="repo" size={14} class="text-gh-muted" />
              <span>Top Repositories</span>
            </span>
            <button
              type="button"
              onclick={() => onOpenNewRepo()}
              class="gh-btn-primary py-0.5 text-[11px]"
              data-testid="home-new-repo-btn"
            >
              <Icons name="plus" size={12} />
              <span>New</span>
            </button>
          </div>

          <div class="border-b border-gh-border-muted bg-gh-subtle/50 p-2.5">
            <div class="relative">
              <input
                type="search"
                bind:value={repoFilter}
                aria-label="Filter your repositories"
                placeholder="Find a repository…"
                class="gh-input w-full"
              />
            </div>
          </div>

          {#if filteredSidebarRepos.length === 0}
            <div class="p-4 text-center text-xs text-gh-muted">
              {#if repos.length === 0}
                No repositories yet.
              {:else}
                No repositories match "{repoFilter.trim()}".
              {/if}
            </div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each filteredSidebarRepos as r (r.id)}
                <button
                  type="button"
                  onclick={() =>
                    onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)}
                  class="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-xs transition-colors hover:bg-gh-subtle"
                >
                  <span class="flex min-w-0 items-center gap-2">
                    <Icons name={visibilityIcon(r.visibility)} size={13} class="text-gh-muted" />
                    <span class="truncate font-mono text-gh-fg">
                      <span class="text-gh-muted">{r.owner_slug}/</span><span class="font-semibold">{r.name}</span>
                    </span>
                  </span>
                  <span class="flex shrink-0 items-center gap-1">
                    {#if r.tainted_tokens_count > 0}
                      <span
                        title="{r.tainted_tokens_count} tainted token(s)"
                        class="inline-flex h-2 w-2 rounded-full bg-gh-danger-emphasis"
                      ></span>
                    {/if}
                    {#if r.open_stacks_count > 0}
                      <span class="gh-counter" title="{r.open_stacks_count} open change stacks">
                        {r.open_stacks_count}
                      </span>
                    {/if}
                  </span>
                </button>
              {/each}
            </div>
          {/if}

          <div class="flex items-center justify-between border-t border-gh-border-muted bg-gh-subtle px-3 py-2 text-xs">
            {#if !repoFilter.trim() && repos.length > 10}
              <button
                type="button"
                onclick={() => (showAllSidebarRepos = !showAllSidebarRepos)}
                class="font-medium text-gh-muted hover:text-gh-fg"
              >
                {showAllSidebarRepos ? 'Show less' : `Show more (${repos.length - 10})`}
              </button>
            {:else}
              <span class="text-[11px] text-gh-muted">{repos.length} total</span>
            {/if}
            <button
              type="button"
              onclick={() => onNavigate('/repositories')}
              class="font-medium text-gh-accent hover:underline"
            >
              All repos →
            </button>
          </div>
        </div>

        <!-- Your Organizations -->
        <div class="gh-card" data-testid="home-orgs-card">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="org" size={14} class="text-gh-muted" />
              <span>Your Organizations</span>
            </span>
            <span class="gh-counter">{orgs.length}</span>
          </div>
          {#if orgs.length === 0}
            <div class="p-4 text-center text-xs text-gh-muted">
              No organizations yet.
            </div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each orgs.slice(0, 8) as org (org.org_id)}
                <button
                  type="button"
                  onclick={() => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)}
                  class="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-xs transition-colors hover:bg-gh-subtle"
                >
                  <span class="flex min-w-0 items-center gap-2">
                    <span class="gh-avatar gh-avatar-sm gh-avatar-org">
                      {(org.display_name || org.slug).slice(0, 2)}
                    </span>
                    <span class="min-w-0">
                      <span class="block truncate font-medium text-gh-fg">
                        {org.display_name || org.slug}
                      </span>
                      <span class="block truncate font-mono text-[10px] text-gh-muted">
                        @{org.slug}{org.my_role ? ` · ${org.my_role}` : ''}
                      </span>
                    </span>
                  </span>
                  <span class="gh-counter" title="{org.repo_count} repositories">{org.repo_count}</span>
                </button>
              {/each}
            </div>
          {/if}
          <div class="border-t border-gh-border-muted bg-gh-subtle px-3 py-2">
            <button
              type="button"
              onclick={() => onNavigate('/orgs')}
              class="inline-flex items-center gap-1 text-xs font-medium text-gh-accent hover:underline"
            >
              <Icons name="plus" size={12} />
              <span>New Organization</span>
            </button>
          </div>
        </div>
      </aside>

      <!-- CENTER COLUMN: Mission Control Summary, Quick Search & Activity Feed -->
      <section class="min-w-0 space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 class="text-lg font-semibold text-gh-fg">Home</h1>
            <p class="text-xs text-gh-muted">
              Signed in as <span class="font-mono font-semibold text-gh-fg">@{currentUser.username}</span>
              <span class="ml-1.5 gh-label border {statusBadgeClasses(currentUser.role)}">{currentUser.role}</span>
            </p>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <button type="button" onclick={() => onNavigate('/agents')} class="gh-btn">
              <Icons name="bot" size={14} class="text-gh-accent" />
              <span>Mission Control</span>
            </button>
            <button
              type="button"
              onclick={() => void handleRefreshDashboard()}
              disabled={refreshing}
              class="gh-btn"
            >
              <Icons name="sync" size={13} />
              <span>{refreshing ? 'Refreshing…' : 'Refresh'}</span>
            </button>
          </div>
        </div>

        <!-- Quick Search Bar -->
        <form onsubmit={handleQuickSearch} class="gh-card flex items-center gap-2 p-2.5" data-testid="home-quick-search">
          <div class="relative flex-1">
            <input
              type="search"
              bind:value={quickSearch}
              aria-label="Search repositories, code, stacks, intents, organizations, or people"
              placeholder="Search code, repositories, Change Stacks, intents, people…"
              class="gh-input w-full"
            />
          </div>
          <button type="submit" class="gh-btn">
            <Icons name="search" size={13} />
            <span>Search</span>
          </button>
        </form>

        <!-- Mission Control Summary Strip -->
        <div class="gh-kpi-grid" data-testid="home-mission-strip">
          <button
            type="button"
            onclick={() => onNavigate('/repositories')}
            class="gh-kpi-card home-kpi-btn text-left"
          >
            <div class="gh-kpi-label">
              <Icons name="repo" size={13} class="text-gh-accent" />
              <span>Repositories</span>
            </div>
            <div class="gh-kpi-value">{summary?.total_repos ?? repos.length}</div>
            <div class="mt-1 font-mono text-[11px] text-gh-muted">
              {summary?.total_orgs ?? orgs.length} orgs
            </div>
          </button>

          <button
            type="button"
            onclick={() => onNavigate('/agents/queue')}
            class="gh-kpi-card home-kpi-btn text-left"
          >
            <div class="gh-kpi-label">
              <Icons name="checklist" size={13} class={totalPendingReview > 0 ? 'text-gh-attention' : 'text-gh-muted'} />
              <span>Pending HITL-1/2</span>
            </div>
            <div class="gh-kpi-value {totalPendingReview > 0 ? 'text-gh-attention' : ''}">
              {totalPendingReview}
            </div>
            <div class="mt-1 font-mono text-[11px] text-gh-muted">
              {summary?.pending_hitl1 ?? pendingPlans.length} plans · {summary?.pending_hitl2 ?? pendingStacks.length} stacks
            </div>
          </button>

          <button
            type="button"
            onclick={() => onNavigate('/agents/taint')}
            class="gh-kpi-card home-kpi-btn text-left {(summary?.tainted_tokens ?? 0) > 0 ? 'home-kpi-danger' : ''}"
          >
            <div class="gh-kpi-label">
              <Icons
                name="shield-alert"
                size={13}
                class={(summary?.tainted_tokens ?? 0) > 0 ? 'text-gh-danger' : 'text-gh-success'}
              />
              <span>Tainted Tokens</span>
            </div>
            <div class="gh-kpi-value {(summary?.tainted_tokens ?? 0) > 0 ? 'text-gh-danger' : ''}">
              {summary?.tainted_tokens ?? 0}
            </div>
            <div class="mt-1 font-mono text-[11px] text-gh-muted">
              {summary?.active_vsc_tokens ?? activeTokens.length} active vsc_
            </div>
          </button>

          <button
            type="button"
            onclick={() => onNavigate('/agents')}
            class="gh-kpi-card home-kpi-btn text-left"
          >
            <div class="gh-kpi-label">
              <Icons name="dollar" size={13} class="text-gh-done" />
              <span>24h Agent Cost</span>
            </div>
            <div class="gh-kpi-value text-lg">{formatUSD(summary?.cost_24h_usd ?? 0)}</div>
            <div class="mt-1 font-mono text-[11px] text-gh-muted">
              {summary?.runs_24h ?? recentRuns.length} runs · {formatTokens(summary?.tokens_24h ?? 0)} tok
            </div>
          </button>
        </div>

        {#if missionError}
          <div class="rounded-md border border-gh-attention-border bg-gh-attention-subtle px-3.5 py-2.5 text-xs text-gh-attention">
            Could not load live Mission Control feed: {missionError}
          </div>
        {/if}

        <!-- Activity & Agent Feed -->
        <div class="gh-card" data-testid="home-activity-feed">
          <div class="gh-card-header flex-wrap">
            <span class="flex items-center gap-1.5">
              <Icons name="activity" size={14} class="text-gh-muted" />
              <span>Activity & Agent Feed</span>
            </span>
            <div class="gh-subnav" role="tablist" aria-label="Activity feed filter">
              <button
                type="button"
                role="tab"
                aria-selected={feedTab === 'all'}
                onclick={() => (feedTab = 'all')}
                class="gh-subnav-item {feedTab === 'all' ? 'active' : ''}"
              >
                All
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={feedTab === 'runs'}
                onclick={() => (feedTab = 'runs')}
                class="gh-subnav-item {feedTab === 'runs' ? 'active' : ''}"
              >
                Agent Runs ({recentRuns.length})
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={feedTab === 'audit'}
                onclick={() => (feedTab = 'audit')}
                class="gh-subnav-item {feedTab === 'audit' ? 'active' : ''}"
              >
                Audit & Events ({recentAudits.length})
              </button>
            </div>
          </div>

          {#if missionLoading && !missionData}
            <div class="p-8 text-center text-xs text-gh-muted">Loading live agent runs and audit activity…</div>
          {:else if combinedFeed.length === 0}
            <div class="p-8 text-center text-xs text-gh-muted">
              <p class="font-medium text-gh-fg">No recent activity yet</p>
              <p class="mt-1">
                Agent runs, merges, HITL approvals, and releases across your repositories will stream here live.
              </p>
              <div class="mt-3 flex justify-center gap-2">
                <button type="button" onclick={() => onOpenNewRepo()} class="gh-btn-primary">
                  <Icons name="plus" size={13} />
                  <span>Create repository</span>
                </button>
                <button type="button" onclick={() => onNavigate('/agents/connect')} class="gh-btn">
                  <Icons name="bot" size={13} />
                  <span>Connect an agent</span>
                </button>
              </div>
            </div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each combinedFeed as item (item.id)}
                {#if item.kind === 'run'}
                  {@const r = item.run}
                  {@const [owner, repoName] = splitSlug(r.repo_slug)}
                  <div class="gh-card-row">
                    <div class="flex min-w-0 flex-1 items-start gap-2.5">
                      <span class="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border border-gh-accent-border bg-gh-accent-subtle text-gh-accent">
                        <Icons name="bot" size={13} />
                      </span>
                      <div class="min-w-0 flex-1">
                        <div class="flex flex-wrap items-center gap-1.5 text-xs">
                          <span class="font-semibold text-gh-fg">{r.agent_name || r.agent_slug || 'Agent'}</span>
                          <span class="text-gh-muted">ran on</span>
                          {#if owner && repoName}
                            <button
                              type="button"
                              onclick={() => onNavigate(repoTabPath(owner, repoName, 'runs'))}
                              class="font-mono font-semibold text-gh-accent hover:underline"
                            >
                              {r.repo_slug}
                            </button>
                          {:else}
                            <span class="font-mono text-gh-fg">{r.repo_slug}</span>
                          {/if}
                          <span class="gh-label border {statusBadgeClasses(r.status)}">{r.status}</span>
                        </div>
                        {#if r.summary_text}
                          <p class="mt-1 line-clamp-2 text-xs text-gh-muted">{r.summary_text}</p>
                        {/if}
                        <div class="mt-1.5 flex flex-wrap items-center gap-2 font-mono text-[11px] text-gh-muted">
                          <span class="gh-pill">
                            <Icons name="cpu" size={11} />
                            <span>{r.gen_ai_request_model || r.gen_ai_provider || 'model'}</span>
                          </span>
                          <span>{formatTokens(r.input_tokens + r.output_tokens)} tok</span>
                          <span class="font-semibold text-gh-fg">{formatUSD(r.cost_usd)}</span>
                          <span>{formatDurationMs(r.duration_ms)}</span>
                          <span>{formatUTC(r.started_at || r.created_at)}</span>
                        </div>
                      </div>
                    </div>
                    {#if owner && repoName}
                      <div class="flex shrink-0 items-center gap-1">
                        {#if r.stack_id}
                          <button
                            type="button"
                            onclick={() =>
                              onNavigate(repoTabPath(owner, repoName, 'stacks', { stackId: r.stack_id ?? undefined }))}
                            class="gh-btn py-0.5 text-[11px]"
                          >
                            Stack
                          </button>
                        {/if}
                        <button
                          type="button"
                          onclick={() => onNavigate(repoTabPath(owner, repoName, 'runs'))}
                          class="gh-btn-ghost py-0.5 text-[11px]"
                          title="Inspect run in repository"
                        >
                          <Icons name="arrow-right" size={13} />
                        </button>
                      </div>
                    {/if}
                  </div>
                {:else}
                  {@const ev = item.event}
                  {@const targetRepo = ev.repo_id ? repoById.get(ev.repo_id) : null}
                  <div class="gh-card-row">
                    <div class="flex min-w-0 flex-1 items-start gap-2.5">
                      <span
                        class="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border {statusBadgeClasses(ev.severity)}"
                      >
                        <Icons name={auditEventIcon(ev)} size={13} />
                      </span>
                      <div class="min-w-0 flex-1">
                        <div class="flex flex-wrap items-center gap-1.5 text-xs">
                          <span class="font-mono font-semibold text-gh-fg">{ev.event_type}</span>
                          <span class="gh-label border {statusBadgeClasses(ev.outcome)}">{ev.outcome}</span>
                          {#if ev.severity !== 'info'}
                            <span class="gh-label border {statusBadgeClasses(ev.severity)}">{ev.severity}</span>
                          {/if}
                        </div>
                        <div class="mt-1 flex flex-wrap items-center gap-2 font-mono text-[11px] text-gh-muted">
                          {#if targetRepo}
                            <button
                              type="button"
                              onclick={() =>
                                onNavigate(
                                  `/${encodeURIComponent(targetRepo.owner_slug)}/${encodeURIComponent(targetRepo.name)}`
                                )}
                              class="text-gh-accent hover:underline"
                            >
                              {targetRepo.owner_slug}/{targetRepo.name}
                            </button>
                          {/if}
                          <span>{ev.resource_type}{ev.resource_id ? `:${shortID(ev.resource_id)}` : ''}</span>
                          <span>{formatUTC(ev.created_at)}</span>
                        </div>
                      </div>
                    </div>
                  </div>
                {/if}
              {/each}
            </div>
          {/if}
        </div>
      </section>

      <!-- RIGHT RAIL: Needs Your Review (HITL-1 & HITL-2) + Active Agents & Taint Radar -->
      <aside class="space-y-4">
        <!-- Needs Your Review Actionable HITL Queue -->
        <div class="gh-card" data-testid="home-hitl-queue">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="checklist" size={14} class="text-gh-attention" />
              <span>Needs Your Review</span>
            </span>
            <span class="gh-counter">{pendingPlans.length + pendingStacks.length}</span>
          </div>

          {#if missionLoading && !missionData}
            <div class="p-4 text-xs text-gh-muted">Loading HITL queue…</div>
          {:else if pendingPlans.length === 0 && pendingStacks.length === 0}
            <div class="p-4 text-center text-xs text-gh-muted">
              <Icons name="check-circle" size={18} class="mx-auto text-gh-success" />
              <div class="mt-1.5 font-medium text-gh-fg">All caught up</div>
              <p class="mt-0.5 text-[11px]">No pending HITL-1 plans or HITL-2 Change Stacks awaiting review.</p>
            </div>
          {:else}
            {#if pendingPlans.length > 0}
              <div class="border-b border-gh-border-muted bg-gh-subtle px-3 py-1.5 text-[11px] font-semibold text-gh-muted">
                Pending Plan Gates (HITL-1) · {pendingPlans.length}
              </div>
              <div class="divide-y divide-gh-border-muted">
                {#each pendingPlans.slice(0, 5) as intent (intent.id)}
                  {@const [owner, repoName] = splitSlug(intent.repo_slug)}
                  <button
                    type="button"
                    onclick={() =>
                      onNavigate(repoTabPath(owner, repoName, 'intents', { intentId: intent.id }))}
                    class="flex w-full items-start justify-between gap-2 px-3 py-2.5 text-left transition-colors hover:bg-gh-subtle"
                  >
                    <div class="min-w-0 flex-1">
                      <div class="flex items-center gap-1.5">
                        <span class="gh-pill gh-pill-attention">HITL-1</span>
                        <span class="truncate text-xs font-semibold text-gh-fg">
                          #{intent.sequence_no} {intent.title}
                        </span>
                      </div>
                      <div class="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[10px] text-gh-muted">
                        <span>{intent.repo_slug}</span>
                        <span>· v{intent.plan_version}</span>
                        {#if intent.is_tainted}
                          <span class="text-gh-danger">· tainted</span>
                        {/if}
                      </div>
                    </div>
                    <Icons name="chevron-right" size={13} class="mt-0.5 text-gh-muted" />
                  </button>
                {/each}
              </div>
            {/if}

            {#if pendingStacks.length > 0}
              <div class="border-y border-gh-border-muted bg-gh-subtle px-3 py-1.5 text-[11px] font-semibold text-gh-muted">
                Open Change Stacks (HITL-2) · {pendingStacks.length}
              </div>
              <div class="divide-y divide-gh-border-muted">
                {#each pendingStacks.slice(0, 6) as stack (stack.id)}
                  {@const [owner, repoName] = splitSlug(stack.repo_slug)}
                  <button
                    type="button"
                    onclick={() =>
                      onNavigate(repoTabPath(owner, repoName, 'stacks', { stackId: stack.id }))}
                    class="flex w-full items-start justify-between gap-2 px-3 py-2.5 text-left transition-colors hover:bg-gh-subtle"
                  >
                    <div class="min-w-0 flex-1">
                      <div class="flex items-center gap-1.5">
                        <Icons name="git-pull-request" size={12} class="text-gh-success" />
                        <span class="truncate text-xs font-semibold text-gh-fg">
                          #{stack.sequence_no} {stack.title}
                        </span>
                      </div>
                      <div class="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[10px] text-gh-muted">
                        <span>{stack.repo_slug}</span>
                        <span>· {stack.change_count} chg</span>
                        <span>· {stack.approved_count}/{stack.change_count} appr</span>
                        {#if stack.has_conflicts}
                          <span class="text-gh-danger">· conflict</span>
                        {/if}
                        {#if stack.tainted}
                          <span class="text-gh-attention">· tainted</span>
                        {/if}
                      </div>
                    </div>
                    <Icons name="chevron-right" size={13} class="mt-0.5 text-gh-muted" />
                  </button>
                {/each}
              </div>
            {/if}
          {/if}

          <div class="border-t border-gh-border-muted bg-gh-subtle px-3 py-2">
            <button
              type="button"
              onclick={() => onNavigate('/agents/queue')}
              class="text-xs font-medium text-gh-accent hover:underline"
            >
              Open full review queue →
            </button>
          </div>
        </div>

        <!-- Active Coding Agents & Taint Status Mini-Radar -->
        <div class="gh-card" data-testid="home-agent-radar">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="bot" size={14} class="text-gh-accent" />
              <span>Coding Agents & Taint</span>
            </span>
            <span class="gh-counter">{activeTokens.length}</span>
          </div>

          <div class="border-b border-gh-border-muted bg-gh-subtle/60 px-3 py-2 font-mono text-[11px] text-gh-muted">
            <div class="flex items-center justify-between">
              <span>Registered fleet: <strong class="text-gh-fg">{summary?.active_agents ?? registeredAgents.length}</strong></span>
              {#if (summary?.tainted_tokens ?? 0) > 0}
                <span class="gh-pill gh-pill-danger">{summary?.tainted_tokens} tainted</span>
              {:else}
                <span class="gh-pill gh-pill-success">All clean</span>
              {/if}
            </div>
          </div>

          {#if activeTokens.length === 0}
            <div class="p-4 text-xs text-gh-muted">
              No active agent capability tokens (<code class="font-mono">vsc_</code>).
            </div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each activeTokens.slice(0, 5) as tok (tok.id)}
                {@const ratio = tokenBudgetRatio(tok)}
                {@const [owner, repoName] = splitSlug(tok.repo_slug)}
                <div class="px-3 py-2.5 text-xs">
                  <div class="flex items-center justify-between gap-2">
                    <span class="truncate font-semibold text-gh-fg">
                      {tok.agent_name || tok.agent_slug}
                    </span>
                    <span class="gh-label border {statusBadgeClasses(tok.taint_state)}">
                      {tok.taint_state}
                    </span>
                  </div>
                  <div class="mt-0.5 flex items-center justify-between gap-2 font-mono text-[10px] text-gh-muted">
                    <button
                      type="button"
                      onclick={() =>
                        owner && repoName
                          ? onNavigate(repoTabPath(owner, repoName, 'security'))
                          : onNavigate('/agents/taint')}
                      class="truncate text-gh-accent hover:underline"
                    >
                      {tok.repo_slug}
                    </button>
                    <span>{tok.token_hint}</span>
                  </div>
                  {#if ratio !== null}
                    <div class="mt-1.5">
                      <div class="gh-progress">
                        <div
                          class="gh-progress-bar"
                          style="width: {ratio}%; background-color: {ratio >= 85 ? 'var(--danger-emphasis)' : 'var(--accent-emphasis)'};"
                        ></div>
                      </div>
                      <div class="mt-0.5 flex justify-between font-mono text-[10px] text-gh-muted">
                        <span>{formatUSD(tok.spent_cost_usd)}</span>
                        <span>{ratio}% budget</span>
                      </div>
                    </div>
                  {/if}
                </div>
              {/each}
            </div>
          {/if}

          <div class="flex items-center justify-between border-t border-gh-border-muted bg-gh-subtle px-3 py-2 text-xs">
            <button
              type="button"
              onclick={() => onNavigate('/agents')}
              class="font-medium text-gh-accent hover:underline"
            >
              Mission Control →
            </button>
            {#if (summary?.tainted_tokens ?? 0) > 0}
              <button
                type="button"
                onclick={() => onNavigate('/agents/taint')}
                class="font-medium text-gh-danger hover:underline"
              >
                Inspect Taint
              </button>
            {/if}
          </div>
        </div>

        <!-- Notifications & Control Plane Health Compact Card -->
        <div class="gh-card">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="bell" size={14} class="text-gh-muted" />
              <span>Inbox</span>
            </span>
            <span class="gh-counter">{unreadCount}</span>
          </div>
          {#if notifications.length === 0}
            <div class="p-3 text-xs text-gh-muted">Inbox clear.</div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each notifications.slice(0, 3) as n (n.notification_id)}
                <button
                  type="button"
                  onclick={() => onNavigate('/notifications')}
                  class="block w-full px-3 py-2 text-left text-xs hover:bg-gh-subtle {n.is_read ? 'opacity-70' : ''}"
                >
                  <div class="flex items-center gap-1.5">
                    {#if !n.is_read}
                      <span class="h-1.5 w-1.5 shrink-0 rounded-full bg-gh-accent-emphasis"></span>
                    {/if}
                    <span class="truncate font-medium text-gh-fg">{n.title}</span>
                  </div>
                  <div class="mt-0.5 font-mono text-[10px] text-gh-muted">{formatUTC(n.created_at)}</div>
                </button>
              {/each}
            </div>
          {/if}
          <div class="flex items-center justify-between border-t border-gh-border-muted bg-gh-subtle px-3 py-2 text-xs">
            <button
              type="button"
              onclick={() => onNavigate('/notifications')}
              class="font-medium text-gh-accent hover:underline"
            >
              Open inbox
            </button>
            {#if health}
              <span class="font-mono text-[10px] text-gh-muted" title="jj {health.jj_version ?? ''} · git {health.git_version ?? ''}">
                <span class="text-gh-success">●</span> {health.status} · jj {health.jj_version ?? '?'}
              </span>
            {/if}
          </div>
        </div>
      </aside>
    </div>
  {/if}
</div>

<style>
  .home-hero {
    background: radial-gradient(
        circle at top center,
        color-mix(in srgb, var(--accent-subtle) 65%, transparent),
        transparent 68%
      ),
      var(--canvas-default);
  }

  .home-kpi-btn {
    cursor: pointer;
    transition: border-color 120ms ease-out, background-color 120ms ease-out;
  }

  .home-kpi-btn:hover {
    border-color: var(--accent-emphasis);
    background-color: var(--canvas-subtle);
  }

  .home-kpi-danger {
    border-color: var(--danger-border);
    background-color: color-mix(in srgb, var(--danger-subtle) 38%, var(--canvas-default));
  }
</style>
