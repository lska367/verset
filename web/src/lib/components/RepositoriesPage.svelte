<script lang="ts">
  import type { OrgSummary, RepoListSort, RepoSummary, User } from '../types';
  import * as api from '../api';
  import { buildPath, repoTabPath } from '../router';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    currentUser: User | null;
    orgs: OrgSummary[];
    initialQuery: string;
    initialVisibility: string;
    initialOrg: string;
    initialArchived: string;
    initialSort: string;
    sseTick: number;
    onNavigate: (path: string, replace?: boolean) => void;
    onOpenNewRepo: (orgSlug?: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    currentUser,
    orgs,
    initialQuery,
    initialVisibility,
    initialOrg,
    initialArchived,
    initialSort,
    sseTick,
    onNavigate,
    onOpenNewRepo,
    onNotify
  }: Props = $props();

  let q = $state('');
  let visibility = $state('');
  let org = $state('');
  let archived = $state('');
  let sort = $state<RepoListSort>('updated');
  let items = $state<RepoSummary[]>([]);
  let loading = $state(false);
  let loadError = $state<string | null>(null);
  let loadSeq = 0;

  $effect(() => {
    q = initialQuery;
    visibility = initialVisibility;
    org = initialOrg;
    archived = initialArchived;
    sort = initialSort === 'name' || initialSort === 'stacks' ? initialSort : 'updated';
  });

  async function loadRepos(params?: {
    q: string;
    visibility: string;
    org: string;
    archived: string;
    sort: RepoListSort;
  }) {
    const p = params ?? { q, visibility, org, archived, sort };
    const seq = ++loadSeq;
    loading = true;
    loadError = null;
    try {
      const res = await api.listRepositories({
        q: p.q.trim() || undefined,
        visibility: (p.visibility as 'public' | 'internal' | 'private' | '') || undefined,
        org: p.org || undefined,
        archived: p.archived === 'true' || p.archived === 'false' ? p.archived : undefined,
        sort: p.sort,
        limit: 100
      });
      if (seq === loadSeq) {
        items = res;
      }
    } catch (err) {
      if (seq === loadSeq) {
        const msg = err instanceof Error ? err.message : 'Failed to load repositories';
        loadError = msg;
        onNotify('error', msg);
      }
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const _tick = sseTick;
    const _u = currentUser?.id;
    const nextParams = {
      q: initialQuery,
      visibility: initialVisibility,
      org: initialOrg,
      archived: initialArchived,
      sort: (initialSort === 'name' || initialSort === 'stacks'
        ? initialSort
        : 'updated') as RepoListSort
    };
    void _tick;
    void _u;
    void loadRepos(nextParams);
  });

  const hasActiveFilters = $derived(
    Boolean(q.trim() || visibility || org || archived || sort !== 'updated')
  );

  function applyFilters(e?: Event) {
    e?.preventDefault();
    const trimmedQ = q.trim();
    onNavigate(
      buildPath({
        kind: 'repositories',
        q: trimmedQ,
        visibility,
        org,
        archived,
        sort
      }),
      true
    );
    void loadRepos({ q: trimmedQ, visibility, org, archived, sort });
  }

  function clearFilters() {
    q = '';
    visibility = '';
    org = '';
    archived = '';
    sort = 'updated';
    onNavigate('/repositories', true);
    void loadRepos({ q: '', visibility: '', org: '', archived: '', sort: 'updated' });
  }

  function visibilityIcon(vis: string): IconName {
    if (vis === 'public') return 'repo';
    if (vis === 'internal') return 'building';
    return 'lock';
  }
</script>

<div class="gh-page space-y-4" data-testid="repositories-page">
  <!-- Header -->
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div>
      <div class="flex items-center gap-2">
        <h1 class="text-lg font-semibold text-gh-fg">Repositories</h1>
        <span class="gh-counter">{items.length}</span>
      </div>
      <p class="mt-0.5 text-xs text-gh-muted">
        Explore, search, and jump into Verset repositories across personal and organization namespaces.
      </p>
    </div>
    {#if currentUser}
      <button
        type="button"
        onclick={() => onOpenNewRepo(org || undefined)}
        class="gh-btn-primary"
        data-testid="repos-new-btn"
      >
        <Icons name="plus" size={14} />
        <span>New</span>
      </button>
    {/if}
  </div>

  <!-- GitHub Repositories Toolbar -->
  <form
    onsubmit={applyFilters}
    class="gh-card flex flex-wrap items-center gap-2 p-3"
    data-testid="repos-filter-form"
  >
    <input
      type="search"
      bind:value={q}
      aria-label="Find a repository"
      placeholder="Find a repository…"
      class="gh-input min-w-[220px] flex-1"
      data-testid="repos-search-input"
    />

    <select
      bind:value={visibility}
      onchange={applyFilters}
      aria-label="Filter by visibility"
      class="gh-input"
      data-testid="repos-visibility-select"
    >
      <option value="">Visibility: All</option>
      <option value="public">Public</option>
      <option value="internal">Internal</option>
      <option value="private">Private</option>
    </select>

    <select
      bind:value={org}
      onchange={applyFilters}
      aria-label="Filter by organization"
      class="gh-input"
      data-testid="repos-org-select"
    >
      <option value="">Org: All</option>
      {#each orgs as o (o.org_id)}
        <option value={o.slug}>{o.display_name || o.slug}</option>
      {/each}
    </select>

    <select
      bind:value={archived}
      onchange={applyFilters}
      aria-label="Filter by archive status"
      class="gh-input"
      data-testid="repos-archived-select"
    >
      <option value="">Status: All</option>
      <option value="false">Active</option>
      <option value="true">Archived</option>
    </select>

    <select
      bind:value={sort}
      onchange={applyFilters}
      aria-label="Sort repositories"
      class="gh-input"
      data-testid="repos-sort-select"
    >
      <option value="updated">Sort: Recently updated</option>
      <option value="name">Sort: Name</option>
      <option value="stacks">Sort: Most open stacks</option>
    </select>

    <button type="submit" class="gh-btn">
      <Icons name="search" size={13} />
      <span>Filter</span>
    </button>

    {#if hasActiveFilters}
      <button type="button" onclick={clearFilters} class="gh-btn-ghost">
        <Icons name="x" size={12} />
        <span>Clear</span>
      </button>
    {/if}
  </form>

  <!-- Results List -->
  <div class="gh-card" data-testid="repos-list">
    {#if loading && items.length === 0}
      <div class="p-10 text-center text-xs text-gh-muted">Loading repositories…</div>
    {:else if loadError && items.length === 0}
      <div class="p-10 text-center text-xs text-gh-danger">{loadError}</div>
    {:else if items.length === 0}
      <div class="p-10 text-center">
        <Icons name="repo" size={24} class="mx-auto text-gh-muted" />
        <h2 class="mt-2 text-sm font-semibold text-gh-fg">No matching repositories</h2>
        <p class="mt-1 text-xs text-gh-muted">
          {#if hasActiveFilters}
            Try adjusting or clearing your search filters.
          {:else}
            Create a repository to start managing Jujutsu Change Stacks and Coding Agent runs.
          {/if}
        </p>
        <div class="mt-4 flex justify-center gap-2">
          {#if hasActiveFilters}
            <button type="button" onclick={clearFilters} class="gh-btn">Clear filters</button>
          {/if}
          {#if currentUser}
            <button type="button" onclick={() => onOpenNewRepo(org || undefined)} class="gh-btn-primary">
              <Icons name="plus" size={13} />
              <span>New repository</span>
            </button>
          {/if}
        </div>
      </div>
    {:else}
      <div class="divide-y divide-gh-border-muted">
        {#each items as r (r.id)}
          <article class="repo-card-row" data-testid="repo-card-{r.owner_slug}-{r.name}">
            <div class="min-w-0 flex-1">
              <!-- Title & Badges -->
              <div class="flex flex-wrap items-center gap-2">
                <Icons name={visibilityIcon(r.visibility)} size={15} class="text-gh-muted" />
                <button
                  type="button"
                  onclick={() =>
                    onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)}
                  class="font-mono text-sm text-gh-accent hover:underline"
                >
                  <span class="font-normal">{r.owner_slug}</span><span class="mx-0.5 text-gh-muted">/</span><span class="font-semibold">{r.name}</span>
                </button>

                <span class="gh-pill capitalize">{r.visibility}</span>

                {#if r.is_archived}
                  <span class="gh-pill gh-pill-attention">
                    <Icons name="archive" size={11} />
                    <span>Archived</span>
                  </span>
                {/if}

                {#if r.mirror_enabled}
                  <span
                    class="gh-label border {statusBadgeClasses(r.mirror_last_status || 'ok')}"
                    title={r.mirror_upstream_url || 'Upstream mirror enabled'}
                  >
                    <Icons name="sync" size={11} />
                    <span>Mirror{r.mirror_last_status ? `: ${r.mirror_last_status}` : ''}</span>
                  </span>
                {/if}

                {#if r.tainted_tokens_count > 0}
                  <button
                    type="button"
                    onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'security'))}
                    class="gh-pill gh-pill-danger"
                    title="Tainted agent capability tokens require HITL review"
                  >
                    <Icons name="shield-alert" size={11} />
                    <span>{r.tainted_tokens_count} tainted token{r.tainted_tokens_count === 1 ? '' : 's'}</span>
                  </button>
                {:else if r.active_tokens_count > 0}
                  <button
                    type="button"
                    onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'security'))}
                    class="gh-pill gh-pill-accent"
                  >
                    <Icons name="key" size={11} />
                    <span>{r.active_tokens_count} active token{r.active_tokens_count === 1 ? '' : 's'}</span>
                  </button>
                {/if}
              </div>

              <!-- Description -->
              {#if r.description}
                <p class="mt-1.5 max-w-3xl text-xs leading-relaxed text-gh-muted">
                  {r.description}
                </p>
              {/if}

              <!-- Metadata Strip -->
              <div class="mt-2.5 flex flex-wrap items-center gap-x-4 gap-y-1.5 font-mono text-[11px] text-gh-muted">
                <span class="gh-pill">
                  <Icons name="git-branch" size={11} />
                  <span>{r.default_branch || 'main'}</span>
                </span>

                <span class="inline-flex items-center gap-1" title="Open Change Stacks">
                  <Icons name="git-pull-request" size={12} class={r.open_stacks_count > 0 ? 'text-gh-success' : ''} />
                  <strong class="text-gh-fg">{r.open_stacks_count}</strong> open stacks
                </span>

                <span class="inline-flex items-center gap-1" title="Pending Intents">
                  <Icons name="checklist" size={12} class={r.pending_intents_count > 0 ? 'text-gh-attention' : ''} />
                  <strong class="text-gh-fg">{r.pending_intents_count}</strong> pending intents
                </span>

                <span class="inline-flex items-center gap-1" title="Releases">
                  <Icons name="tag" size={12} />
                  <span>{r.releases_count} release{r.releases_count === 1 ? '' : 's'}</span>
                </span>

                <span class="inline-flex items-center gap-1" title="Collaborators">
                  <Icons name="users" size={12} />
                  <span>{r.collaborator_count} collaborator{r.collaborator_count === 1 ? '' : 's'}</span>
                </span>

                <span>Updated {formatUTC(r.updated_at)}</span>
              </div>
            </div>

            <!-- Quick Jump Links -->
            <div class="flex shrink-0 flex-wrap items-center gap-1.5">
              <button
                type="button"
                onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'code'))}
                class="gh-btn py-1 text-[11px]"
              >
                <Icons name="code" size={12} />
                <span>Code</span>
              </button>
              <button
                type="button"
                onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'stacks'))}
                class="gh-btn py-1 text-[11px]"
              >
                <Icons name="git-pull-request" size={12} />
                <span>Stacks</span>
              </button>
              <button
                type="button"
                onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'intents'))}
                class="gh-btn py-1 text-[11px]"
              >
                <Icons name="checklist" size={12} />
                <span>Intents</span>
              </button>
              <button
                type="button"
                onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'runs'))}
                class="gh-btn py-1 text-[11px]"
              >
                <Icons name="bot" size={12} />
                <span>Agent Runs</span>
              </button>
            </div>
          </article>
        {/each}
      </div>
    {/if}
  </div>
</div>

<style>
  .repo-card-row {
    display: flex;
    flex-direction: column;
    gap: 12px;
    padding: 16px;
    transition: background-color 100ms ease-out;
  }

  .repo-card-row:hover {
    background-color: var(--canvas-subtle);
  }

  @media (min-width: 900px) {
    .repo-card-row {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
    }
  }
</style>
