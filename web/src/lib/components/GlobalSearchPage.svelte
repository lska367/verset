<script lang="ts">
  import type { GlobalSearchCounts, GlobalSearchResponse, OrgSummary, User } from '../types';
  import * as api from '../api';
  import { buildPath, repoTabPath } from '../router';
  import { detectLanguage, highlightCodeLine } from '../diff';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    currentUser: User | null;
    orgs: OrgSummary[];
    initialQuery: string;
    initialType: string;
    initialVisibility: string;
    initialOrg: string;
    onNavigate: (path: string, replace?: boolean) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    currentUser,
    orgs,
    initialQuery,
    initialType,
    initialVisibility,
    initialOrg,
    onNavigate,
    onNotify
  }: Props = $props();

  type FacetId = 'all' | 'code' | 'repos' | 'stacks' | 'intents' | 'orgs' | 'users';

  function normalizeFacet(raw: string): FacetId {
    switch ((raw || '').toLowerCase()) {
      case 'code':
        return 'code';
      case 'repos':
      case 'repositories':
        return 'repos';
      case 'stacks':
        return 'stacks';
      case 'intents':
        return 'intents';
      case 'orgs':
      case 'organizations':
        return 'orgs';
      case 'users':
      case 'people':
        return 'users';
      default:
        return 'all';
    }
  }

  let q = $state('');
  let searchType = $state<FacetId>('all');
  let visibility = $state('');
  let org = $state('');
  let loading = $state(false);
  let result = $state<GlobalSearchResponse | null>(null);
  let facetCounts = $state<GlobalSearchCounts>({
    repos: 0,
    code: 0,
    stacks: 0,
    intents: 0,
    orgs: 0,
    users: 0
  });
  let searchSeq = 0;

  async function runSearch(query: string, type: FacetId, vis: string, orgSlug: string) {
    const trimmed = query.trim();
    if (!trimmed) {
      result = null;
      facetCounts = { repos: 0, code: 0, stacks: 0, intents: 0, orgs: 0, users: 0 };
      return;
    }
    const seq = ++searchSeq;
    loading = true;
    try {
      // Query type='all' first (or in parallel with focused facet) so left sidebar counts stay accurate
      const allRes = await api.searchGlobal({
        q: trimmed,
        type: 'all',
        visibility: vis || undefined,
        org: orgSlug || undefined,
        limit: 40
      });
      if (seq !== searchSeq) return;
      facetCounts = allRes.counts;
      if (type === 'all') {
        result = allRes;
      } else {
        // Fetch focused facet up to max limit (50) while preserving global counts
        const focused = await api.searchGlobal({
          q: trimmed,
          type,
          visibility: vis || undefined,
          org: orgSlug || undefined,
          limit: 50
        });
        if (seq !== searchSeq) return;
        result = {
          ...allRes,
          repositories: type === 'repos' ? focused.repositories : allRes.repositories,
          code: type === 'code' ? focused.code : allRes.code,
          stacks: type === 'stacks' ? focused.stacks : allRes.stacks,
          intents: type === 'intents' ? focused.intents : allRes.intents,
          organizations: type === 'orgs' ? focused.organizations : allRes.organizations,
          users: type === 'users' ? focused.users : allRes.users
        };
      }
    } catch (err) {
      if (seq === searchSeq) {
        onNotify('error', err instanceof Error ? err.message : 'Search failed');
      }
    } finally {
      if (seq === searchSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const nextType = normalizeFacet(initialType);
    q = initialQuery;
    searchType = nextType;
    visibility = initialVisibility || '';
    org = initialOrg || '';
    if (initialQuery.trim()) {
      void runSearch(initialQuery, nextType, initialVisibility || '', initialOrg || '');
    } else {
      result = null;
      facetCounts = { repos: 0, code: 0, stacks: 0, intents: 0, orgs: 0, users: 0 };
    }
  });

  const totalCount = $derived(
    facetCounts.code +
      facetCounts.repos +
      facetCounts.stacks +
      facetCounts.intents +
      facetCounts.orgs +
      facetCounts.users
  );

  const facets: Array<{ id: FacetId; label: string; icon: IconName }> = [
    { id: 'all', label: 'All results', icon: 'search' },
    { id: 'code', label: 'Code', icon: 'code' },
    { id: 'repos', label: 'Repositories', icon: 'repo' },
    { id: 'stacks', label: 'Change Stacks', icon: 'git-pull-request' },
    { id: 'intents', label: 'Intents', icon: 'checklist' },
    { id: 'orgs', label: 'Organizations', icon: 'org' },
    { id: 'users', label: 'People', icon: 'people' }
  ];

  function countForFacet(id: FacetId): number {
    switch (id) {
      case 'all':
        return totalCount;
      case 'code':
        return facetCounts.code;
      case 'repos':
        return facetCounts.repos;
      case 'stacks':
        return facetCounts.stacks;
      case 'intents':
        return facetCounts.intents;
      case 'orgs':
        return facetCounts.orgs;
      case 'users':
        return facetCounts.users;
    }
  }

  function syncAndSearch(nextType: FacetId = searchType) {
    searchType = nextType;
    const trimmed = q.trim();
    onNavigate(
      buildPath({
        kind: 'search',
        q: trimmed,
        type: nextType,
        visibility,
        org
      }),
      true
    );
    void runSearch(trimmed, nextType, visibility, org);
  }

  function handleSubmit(e: SubmitEvent) {
    e.preventDefault();
    syncAndSearch(searchType);
  }

  function splitSlug(slug: string): [string, string] {
    const idx = slug.indexOf('/');
    if (idx === -1) return [slug, ''];
    return [slug.slice(0, idx), slug.slice(idx + 1)];
  }

  function showSection(id: Exclude<FacetId, 'all'>): boolean {
    return searchType === 'all' || searchType === id;
  }

  function activeFacetEmpty(): boolean {
    if (!result) return true;
    if (searchType === 'all') return totalCount === 0;
    return countForFacet(searchType) === 0;
  }
</script>

<div class="gh-page-wide space-y-4" data-testid="global-search-page" data-authed={Boolean(currentUser)}>
  <!-- Top Search Bar & Filters -->
  <form onsubmit={handleSubmit} class="gh-card flex flex-wrap items-center gap-2 p-3" data-testid="search-form">
    <input
      type="search"
      bind:value={q}
      aria-label="Global search query"
      placeholder="Search code, repositories, Change Stacks, intents, organizations, people…"
      class="gh-input min-w-[240px] flex-1"
      data-testid="search-query-input"
    />

    <select
      bind:value={visibility}
      onchange={() => syncAndSearch(searchType)}
      aria-label="Visibility filter"
      class="gh-input"
    >
      <option value="">Visibility: All</option>
      <option value="public">Public</option>
      <option value="internal">Internal</option>
      <option value="private">Private</option>
    </select>

    <select
      bind:value={org}
      onchange={() => syncAndSearch(searchType)}
      aria-label="Organization filter"
      class="gh-input"
    >
      <option value="">Org: All</option>
      {#each orgs as o (o.org_id)}
        <option value={o.slug}>{o.display_name || o.slug}</option>
      {/each}
    </select>

    <button type="submit" class="gh-btn-primary">
      <Icons name="search" size={13} />
      <span>Search</span>
    </button>
  </form>

  <!-- 2-Column Facet Sidebar + Results Pane -->
  <div class="gh-grid-2-left">
    <!-- Left Facet Sidebar -->
    <aside class="space-y-3">
      <nav class="gh-card overflow-hidden" aria-label="Search result facets" data-testid="search-facet-nav">
        <div class="gh-card-header">
          <span class="flex items-center gap-1.5">
            <Icons name="filter" size={13} class="text-gh-muted" />
            <span>Filter by type</span>
          </span>
        </div>
        <div class="divide-y divide-gh-border-muted">
          {#each facets as f (f.id)}
            {@const count = countForFacet(f.id)}
            <button
              type="button"
              onclick={() => syncAndSearch(f.id)}
              class="search-facet-btn {searchType === f.id ? 'active' : ''}"
              data-testid="search-facet-{f.id}"
            >
              <span class="flex items-center gap-2">
                <Icons name={f.icon} size={14} class={searchType === f.id ? 'text-gh-accent' : 'text-gh-muted'} />
                <span>{f.label}</span>
              </span>
              <span class="gh-counter">{count}</span>
            </button>
          {/each}
        </div>
      </nav>

      <div class="gh-card p-3 text-xs text-gh-muted">
        <div class="font-semibold text-gh-fg">Search tips</div>
        <ul class="mt-1.5 space-y-1 text-[11px]">
          <li>• Code search scans across accessible repositories respecting <code class="font-mono">read_deny_path_globs</code>.</li>
          <li>• Press <kbd class="gh-kbd">/</kbd> or <kbd class="gh-kbd">⌘K</kbd> from any page for quick jump.</li>
        </ul>
      </div>
    </aside>

    <!-- Right Results Pane -->
    <section class="min-w-0 space-y-4">
      {#if loading}
        <div class="gh-card p-10 text-center text-xs text-gh-muted">
          Searching across repositories, code, stacks, intents, organizations, and people…
        </div>
      {:else if !result}
        <div class="gh-empty">
          <Icons name="search" size={26} class="mx-auto text-gh-muted" />
          <h2 class="mt-2.5 text-sm font-semibold text-gh-fg">Search across Verset</h2>
          <p class="mt-1 text-xs text-gh-muted">
            Find source code lines, repositories, Jujutsu Change Stacks, HITL intents, organizations, and teammates.
          </p>
        </div>
      {:else if activeFacetEmpty()}
        <div class="gh-empty">
          <Icons name="search" size={24} class="mx-auto text-gh-muted" />
          <h2 class="mt-2 text-sm font-semibold text-gh-fg">
            No matching {searchType === 'all' ? 'results' : searchType} for "{result.query}"
          </h2>
          <p class="mt-1 text-xs text-gh-muted">
            Try a different keyword or clear the visibility / organization filters.
          </p>
        </div>
      {:else}
        <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-gh-muted">
          <div>
            Showing results for <strong class="font-mono text-gh-fg">"{result.query}"</strong>
          </div>
          <div class="font-mono text-[11px]">
            {totalCount} total match{totalCount === 1 ? '' : 'es'}
          </div>
        </div>

        <!-- CODE HITS -->
        {#if showSection('code') && result.code.length > 0}
          <div class="gh-card" data-testid="search-results-code">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="code" size={14} class="text-gh-accent" />
                <span>Code</span>
                <span class="gh-counter">{facetCounts.code}</span>
              </span>
              {#if searchType === 'all' && result.code.length > 8}
                <button
                  type="button"
                  onclick={() => syncAndSearch('code')}
                  class="text-xs font-medium text-gh-accent hover:underline"
                >
                  View all {facetCounts.code} →
                </button>
              {/if}
            </div>
            <div class="divide-y divide-gh-border-muted">
              {#each (searchType === 'all' ? result.code.slice(0, 8) : result.code) as hit (`${hit.repo_id}:${hit.path}:${hit.line_number}`)}
                {@const [owner, repoName] = splitSlug(hit.repo_slug)}
                {@const lang = detectLanguage(hit.path)}
                <div class="p-3.5 transition-colors hover:bg-gh-subtle/60">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="flex min-w-0 flex-wrap items-center gap-1.5 font-mono text-xs">
                      <button
                        type="button"
                        onclick={() => onNavigate(`/${encodeURIComponent(owner)}/${encodeURIComponent(repoName)}`)}
                        class="text-gh-muted hover:text-gh-accent hover:underline"
                      >
                        {hit.repo_slug}
                      </button>
                      <span class="text-gh-muted">/</span>
                      <button
                        type="button"
                        onclick={() =>
                          onNavigate(repoTabPath(owner, repoName, 'code', { ref: hit.ref, path: hit.path }))}
                        class="truncate font-semibold text-gh-accent hover:underline"
                      >
                        {hit.path}
                      </button>
                    </div>
                    <div class="flex items-center gap-1.5 font-mono text-[11px]">
                      <span class="gh-pill gh-pill-accent">L{hit.line_number}</span>
                      {#if hit.ref}
                        <span class="gh-pill">{hit.ref}</span>
                      {/if}
                    </div>
                  </div>
                  <button
                    type="button"
                    onclick={() =>
                      onNavigate(repoTabPath(owner, repoName, 'code', { ref: hit.ref, path: hit.path }))}
                    class="search-code-snippet mt-2 block w-full text-left"
                  >
                    <span class="search-code-linenum">{hit.line_number}</span>
                    <!-- eslint-disable-next-line svelte/no-at-html-tags -->
                    <code class="search-code-line">{@html highlightCodeLine(hit.line, lang)}</code>
                  </button>
                </div>
              {/each}
            </div>
          </div>
        {/if}

        <!-- REPOSITORIES -->
        {#if showSection('repos') && result.repositories.length > 0}
          <div class="gh-card" data-testid="search-results-repos">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="repo" size={14} class="text-gh-muted" />
                <span>Repositories</span>
                <span class="gh-counter">{facetCounts.repos}</span>
              </span>
              {#if searchType === 'all' && result.repositories.length > 6}
                <button
                  type="button"
                  onclick={() => syncAndSearch('repos')}
                  class="text-xs font-medium text-gh-accent hover:underline"
                >
                  View all {facetCounts.repos} →
                </button>
              {/if}
            </div>
            <div class="divide-y divide-gh-border-muted">
              {#each (searchType === 'all' ? result.repositories.slice(0, 6) : result.repositories) as r (r.id)}
                <div class="gh-card-row">
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-2">
                      <Icons name={r.visibility === 'public' ? 'repo' : 'lock'} size={14} class="text-gh-muted" />
                      <button
                        type="button"
                        onclick={() =>
                          onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)}
                        class="font-mono text-sm font-semibold text-gh-accent hover:underline"
                      >
                        {r.owner_slug}/{r.name}
                      </button>
                      <span class="gh-pill capitalize">{r.visibility}</span>
                      {#if r.is_archived}
                        <span class="gh-pill gh-pill-attention">Archived</span>
                      {/if}
                      {#if r.tainted_tokens_count > 0}
                        <span class="gh-pill gh-pill-danger">{r.tainted_tokens_count} tainted</span>
                      {/if}
                    </div>
                    {#if r.description}
                      <p class="mt-1 text-xs text-gh-muted">{r.description}</p>
                    {/if}
                    <div class="mt-1.5 flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
                      <span class="gh-pill">{r.default_branch || 'main'}</span>
                      <span>{r.open_stacks_count} open stacks</span>
                      <span>{r.pending_intents_count} intents</span>
                      <span>{r.releases_count} releases</span>
                      <span>Updated {formatUTC(r.updated_at)}</span>
                    </div>
                  </div>
                  <div class="flex shrink-0 items-center gap-1">
                    <button
                      type="button"
                      onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'code'))}
                      class="gh-btn py-0.5 text-[11px]"
                    >
                      Code
                    </button>
                    <button
                      type="button"
                      onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'stacks'))}
                      class="gh-btn py-0.5 text-[11px]"
                    >
                      Stacks
                    </button>
                  </div>
                </div>
              {/each}
            </div>
          </div>
        {/if}

        <!-- CHANGE STACKS -->
        {#if showSection('stacks') && result.stacks.length > 0}
          <div class="gh-card" data-testid="search-results-stacks">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="git-pull-request" size={14} class="text-gh-success" />
                <span>Change Stacks</span>
                <span class="gh-counter">{facetCounts.stacks}</span>
              </span>
              {#if searchType === 'all' && result.stacks.length > 6}
                <button
                  type="button"
                  onclick={() => syncAndSearch('stacks')}
                  class="text-xs font-medium text-gh-accent hover:underline"
                >
                  View all {facetCounts.stacks} →
                </button>
              {/if}
            </div>
            <div class="divide-y divide-gh-border-muted">
              {#each (searchType === 'all' ? result.stacks.slice(0, 6) : result.stacks) as st (st.id)}
                {@const [owner, repoName] = splitSlug(st.repo_slug)}
                <div class="gh-card-row">
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-2">
                      <span class="gh-label border {statusBadgeClasses(st.status)}">{st.status}</span>
                      <button
                        type="button"
                        onclick={() =>
                          onNavigate(repoTabPath(owner, repoName, 'stacks', { stackId: st.id }))}
                        class="text-sm font-semibold text-gh-accent hover:underline"
                      >
                        #{st.sequence_no} {st.title}
                      </button>
                    </div>
                    {#if st.description}
                      <p class="mt-1 line-clamp-2 text-xs text-gh-muted">{st.description}</p>
                    {/if}
                    <div class="mt-1.5 flex flex-wrap items-center gap-2 font-mono text-[11px] text-gh-muted">
                      <span class="gh-pill">{st.repo_slug}</span>
                      <span>{st.change_count} change{st.change_count === 1 ? '' : 's'}</span>
                      <span>→ {st.target_branch}</span>
                      {#if st.operator_username || st.owner_username}
                        <span>by @{st.operator_username || st.owner_username}</span>
                      {/if}
                      <span>{formatUTC(st.updated_at)}</span>
                    </div>
                  </div>
                  <button
                    type="button"
                    onclick={() =>
                      onNavigate(repoTabPath(owner, repoName, 'stacks', { stackId: st.id }))}
                    class="gh-btn shrink-0 py-1 text-[11px]"
                  >
                    Open Stack
                  </button>
                </div>
              {/each}
            </div>
          </div>
        {/if}

        <!-- INTENTS -->
        {#if showSection('intents') && result.intents.length > 0}
          <div class="gh-card" data-testid="search-results-intents">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="checklist" size={14} class="text-gh-attention" />
                <span>Intents</span>
                <span class="gh-counter">{facetCounts.intents}</span>
              </span>
              {#if searchType === 'all' && result.intents.length > 6}
                <button
                  type="button"
                  onclick={() => syncAndSearch('intents')}
                  class="text-xs font-medium text-gh-accent hover:underline"
                >
                  View all {facetCounts.intents} →
                </button>
              {/if}
            </div>
            <div class="divide-y divide-gh-border-muted">
              {#each (searchType === 'all' ? result.intents.slice(0, 6) : result.intents) as intent (intent.id)}
                {@const [owner, repoName] = splitSlug(intent.repo_slug)}
                <div class="gh-card-row">
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-2">
                      <span class="gh-label border {statusBadgeClasses(intent.status)}">{intent.status}</span>
                      <button
                        type="button"
                        onclick={() =>
                          onNavigate(repoTabPath(owner, repoName, 'intents', { intentId: intent.id }))}
                        class="text-sm font-semibold text-gh-accent hover:underline"
                      >
                        #{intent.sequence_no} {intent.title}
                      </button>
                      {#if intent.is_tainted}
                        <span class="gh-pill gh-pill-danger">tainted</span>
                      {/if}
                    </div>
                    <div class="mt-1.5 flex flex-wrap items-center gap-2 font-mono text-[11px] text-gh-muted">
                      <span class="gh-pill">{intent.repo_slug}</span>
                      <span>plan v{intent.plan_version}</span>
                      <span>{intent.linked_stacks_count} linked stack{intent.linked_stacks_count === 1 ? '' : 's'}</span>
                      <span>{formatUTC(intent.updated_at)}</span>
                    </div>
                  </div>
                  <button
                    type="button"
                    onclick={() =>
                      onNavigate(repoTabPath(owner, repoName, 'intents', { intentId: intent.id }))}
                    class="gh-btn shrink-0 py-1 text-[11px]"
                  >
                    Open Intent
                  </button>
                </div>
              {/each}
            </div>
          </div>
        {/if}

        <!-- ORGANIZATIONS -->
        {#if showSection('orgs') && result.organizations.length > 0}
          <div class="gh-card" data-testid="search-results-orgs">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="org" size={14} class="text-gh-done" />
                <span>Organizations</span>
                <span class="gh-counter">{facetCounts.orgs}</span>
              </span>
            </div>
            <div class="divide-y divide-gh-border-muted">
              {#each (searchType === 'all' ? result.organizations.slice(0, 6) : result.organizations) as o (o.org_id)}
                <div class="gh-card-row">
                  <div class="flex min-w-0 items-start gap-3">
                    <span class="gh-avatar gh-avatar-org">{(o.display_name || o.slug).slice(0, 2)}</span>
                    <div class="min-w-0">
                      <div class="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          onclick={() => onNavigate(`/orgs/${encodeURIComponent(o.slug)}`)}
                          class="text-sm font-semibold text-gh-accent hover:underline"
                        >
                          {o.display_name || o.slug}
                        </button>
                        <span class="font-mono text-xs text-gh-muted">@{o.slug}</span>
                        {#if o.my_role}
                          <span class="gh-pill">{o.my_role}</span>
                        {/if}
                      </div>
                      {#if o.description}
                        <p class="mt-0.5 text-xs text-gh-muted">{o.description}</p>
                      {/if}
                      <div class="mt-1 flex flex-wrap gap-3 font-mono text-[11px] text-gh-muted">
                        <span>{o.member_count} members</span>
                        <span>{o.team_count} teams</span>
                        <span>{o.repo_count} repos</span>
                      </div>
                    </div>
                  </div>
                </div>
              {/each}
            </div>
          </div>
        {/if}

        <!-- PEOPLE -->
        {#if showSection('users') && result.users.length > 0}
          <div class="gh-card" data-testid="search-results-users">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="people" size={14} class="text-gh-accent" />
                <span>People</span>
                <span class="gh-counter">{facetCounts.users}</span>
              </span>
            </div>
            <div class="divide-y divide-gh-border-muted">
              {#each (searchType === 'all' ? result.users.slice(0, 6) : result.users) as u (u.id)}
                <div class="gh-card-row">
                  <div class="flex min-w-0 items-center gap-3">
                    <span class="gh-avatar">{(u.display_name || u.username).slice(0, 2)}</span>
                    <div class="min-w-0">
                      <div class="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          onclick={() => onNavigate(`/people/${encodeURIComponent(u.username)}`)}
                          class="text-sm font-semibold text-gh-accent hover:underline"
                        >
                          {u.display_name || u.username}
                        </button>
                        <span class="font-mono text-xs text-gh-muted">@{u.username}</span>
                        <span class="gh-label border {statusBadgeClasses(u.role)}">{u.role}</span>
                        {#if !u.is_active}
                          <span class="gh-pill gh-pill-danger">disabled</span>
                        {/if}
                      </div>
                      <div class="mt-0.5 flex flex-wrap gap-3 font-mono text-[11px] text-gh-muted">
                        <span>{u.owned_repos_count} repos</span>
                        <span>{u.org_count} orgs</span>
                        <span>{u.ssh_key_count} SSH keys</span>
                      </div>
                    </div>
                  </div>
                </div>
              {/each}
            </div>
          </div>
        {/if}
      {/if}
    </section>
  </div>
</div>

<style>
  .search-facet-btn {
    display: flex;
    width: 100%;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 9px 12px;
    font-size: 12px;
    font-weight: 500;
    color: var(--fg-default);
    border-left: 2px solid transparent;
    transition: background-color 100ms ease-out;
  }

  .search-facet-btn:hover {
    background-color: var(--canvas-subtle);
  }

  .search-facet-btn.active {
    background-color: var(--accent-subtle);
    border-left-color: var(--accent-emphasis);
    font-weight: 600;
  }

  .search-code-snippet {
    display: flex;
    align-items: baseline;
    gap: 10px;
    overflow-x: auto;
    border: 1px solid var(--border-muted);
    border-radius: var(--gh-rounded-md);
    background-color: var(--canvas-subtle);
    padding: 6px 10px;
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 12px;
    line-height: 1.5;
    transition: border-color 100ms ease-out;
  }

  .search-code-snippet:hover {
    border-color: var(--accent-emphasis);
  }

  .search-code-linenum {
    flex-shrink: 0;
    min-width: 28px;
    text-align: right;
    color: var(--fg-muted);
    user-select: none;
  }

  .search-code-line {
    white-space: pre;
    color: var(--fg-default);
  }
</style>
