<script lang="ts">
  import type { OrgSummary, User } from '../types';
  import * as api from '../api';
  import { buildPath } from '../router';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    currentUser: User | null;
    orgs: OrgSummary[];
    initialQuery: string;
    sseTick: number;
    onNavigate: (path: string, replace?: boolean) => void;
    onOrgsChanged: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    currentUser,
    orgs,
    initialQuery,
    sseTick,
    onNavigate,
    onOrgsChanged,
    onNotify
  }: Props = $props();

  let q = $state('');
  let items = $state<OrgSummary[]>([]);
  let loading = $state(false);
  let loadSeq = 0;

  // Create Organization drawer state
  let createOpen = $state(false);
  let newSlug = $state('');
  let newDisplayName = $state('');
  let newDescription = $state('');
  let creating = $state(false);
  let createError = $state<string | null>(null);

  $effect(() => {
    q = initialQuery;
  });

  async function loadOrgs(query: string) {
    if (!currentUser) {
      items = [];
      return;
    }
    const seq = ++loadSeq;
    loading = true;
    try {
      const res = await api.listOrgs(query.trim() || undefined, 100);
      if (seq === loadSeq) {
        items = res;
      }
    } catch (err) {
      if (seq === loadSeq) {
        onNotify('error', err instanceof Error ? err.message : 'Failed to load organizations');
      }
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const _uid = currentUser?.id;
    const _tick = sseTick;
    const _orgsLen = orgs.length;
    const initial = initialQuery;
    void _uid;
    void _tick;
    void _orgsLen;
    if (!currentUser) {
      items = [];
      return;
    }
    void loadOrgs(initial);
  });

  const displayOrgs = $derived.by(() => {
    if (items.length > 0 || q.trim() || !loading) {
      return items;
    }
    return orgs;
  });

  function handleSearchSubmit(e: SubmitEvent) {
    e.preventDefault();
    const trimmed = q.trim();
    onNavigate(buildPath({ kind: 'orgs', q: trimmed }), true);
    void loadOrgs(trimmed);
  }

  function clearSearch() {
    q = '';
    onNavigate('/orgs', true);
    void loadOrgs('');
  }

  function slugify(val: string): string {
    return val
      .toLowerCase()
      .replace(/[^a-z0-9-_]+/g, '-')
      .replace(/^-+|-+$/g, '');
  }

  function handleDisplayNameInput() {
    if (!newSlug.trim() && newDisplayName.trim()) {
      newSlug = slugify(newDisplayName);
    }
  }

  async function handleCreateOrg(e: SubmitEvent) {
    e.preventDefault();
    const slug = newSlug.trim().toLowerCase();
    if (!slug) {
      createError = 'Organization slug is required.';
      return;
    }
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]*$/.test(slug) || slug.includes('..')) {
      createError = 'Slug must start with a letter or digit and use only letters, digits, hyphens, dots, or underscores.';
      return;
    }
    creating = true;
    createError = null;
    try {
      const created = await api.createOrg({
        slug,
        display_name: newDisplayName.trim() || slug,
        description: newDescription.trim()
      });
      createOpen = false;
      newSlug = '';
      newDisplayName = '';
      newDescription = '';
      await Promise.all([onOrgsChanged(), loadOrgs(q)]);
      onNotify('success', `Organization @${created.slug} created`);
      onNavigate(`/orgs/${encodeURIComponent(created.slug)}`);
    } catch (err) {
      createError = err instanceof Error ? err.message : 'Failed to create organization';
    } finally {
      creating = false;
    }
  }

  async function handleRefresh() {
    await Promise.all([onOrgsChanged(), loadOrgs(q)]);
    onNotify('success', 'Organizations refreshed');
  }
</script>

<div class="gh-page space-y-4" data-testid="organizations-page" data-sse-tick={sseTick}>
  <!-- Header -->
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div>
      <div class="flex items-center gap-2">
        <h1 class="text-lg font-semibold text-gh-fg">Organizations</h1>
        <span class="gh-counter">{displayOrgs.length}</span>
      </div>
      <p class="mt-0.5 text-xs text-gh-muted">
        Group repositories, nested teams, members, and shared agent governance policies.
      </p>
    </div>

    <div class="flex items-center gap-2">
      <button type="button" onclick={() => void handleRefresh()} class="gh-btn">
        <Icons name="sync" size={13} />
        <span>Refresh</span>
      </button>
      {#if currentUser}
        <button
          type="button"
          onclick={() => {
            createError = null;
            createOpen = !createOpen;
          }}
          class="gh-btn-primary"
          data-testid="toggle-create-org-btn"
        >
          <Icons name={createOpen ? 'x' : 'plus'} size={14} />
          <span>{createOpen ? 'Close' : 'New Organization'}</span>
        </button>
      {/if}
    </div>
  </div>

  <!-- Inline Create Organization Drawer -->
  {#if createOpen && currentUser}
    <section class="gh-card" data-testid="create-org-panel">
      <div class="gh-card-header">
        <span class="flex items-center gap-1.5">
          <Icons name="org" size={14} class="text-gh-done" />
          <span>Create a new organization</span>
        </span>
        <button type="button" onclick={() => (createOpen = false)} class="gh-btn-ghost py-0.5">
          <Icons name="x" size={13} />
        </button>
      </div>
      <form onsubmit={handleCreateOrg} class="gh-card-body space-y-3">
        {#if createError}
          <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-xs text-gh-danger">
            {createError}
          </div>
        {/if}

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="new-org-display" class="mb-1 block text-xs font-semibold text-gh-fg">
              Display name
            </label>
            <input
              id="new-org-display"
              type="text"
              bind:value={newDisplayName}
              oninput={handleDisplayNameInput}
              placeholder="Acme Platform Engineering"
              class="gh-input w-full"
              data-testid="create-org-display-input"
            />
          </div>
          <div>
            <label for="new-org-slug" class="mb-1 block text-xs font-semibold text-gh-fg">
              Organization slug <span class="text-gh-danger">*</span>
            </label>
            <input
              id="new-org-slug"
              type="text"
              required
              bind:value={newSlug}
              placeholder="acme-platform"
              class="gh-input w-full font-mono"
              data-testid="create-org-slug-input"
            />
          </div>
        </div>

        <div>
          <label for="new-org-desc" class="mb-1 block text-xs font-semibold text-gh-fg">
            Description
          </label>
          <input
            id="new-org-desc"
            type="text"
            bind:value={newDescription}
            placeholder="Shared repositories, nested teams, and HITL governance for platform services."
            class="gh-input w-full"
            data-testid="create-org-desc-input"
          />
        </div>

        <div class="flex items-center justify-end gap-2 pt-1">
          <button type="button" onclick={() => (createOpen = false)} class="gh-btn">
            Cancel
          </button>
          <button
            type="submit"
            disabled={creating}
            class="gh-btn-primary"
            data-testid="create-org-submit-btn"
          >
            <Icons name="plus" size={13} />
            <span>{creating ? 'Creating…' : 'Create organization'}</span>
          </button>
        </div>
      </form>
    </section>
  {/if}

  <!-- Search Toolbar -->
  <form onsubmit={handleSearchSubmit} class="gh-card flex flex-wrap items-center gap-2 p-3">
    <input
      type="search"
      bind:value={q}
      aria-label="Filter organizations"
      placeholder="Find an organization by slug or name…"
      class="gh-input min-w-[220px] flex-1"
      data-testid="orgs-search-input"
    />
    <button type="submit" class="gh-btn">
      <Icons name="search" size={13} />
      <span>Search</span>
    </button>
    {#if q.trim()}
      <button type="button" onclick={clearSearch} class="gh-btn-ghost">
        <Icons name="x" size={12} />
        <span>Clear</span>
      </button>
    {/if}
  </form>

  <!-- Organizations Grid -->
  {#if !currentUser}
    <div class="gh-empty">
      <Icons name="org" size={26} class="mx-auto text-gh-muted" />
      <h2 class="mt-2 text-sm font-semibold text-gh-fg">Sign in to view organizations</h2>
      <p class="mt-1 text-xs text-gh-muted">
        Organization workspaces and team memberships require a signed-in human session or PAT.
      </p>
    </div>
  {:else if loading && displayOrgs.length === 0}
    <div class="gh-card p-10 text-center text-xs text-gh-muted">Loading organizations…</div>
  {:else if displayOrgs.length === 0}
    <div class="gh-empty">
      <Icons name="org" size={26} class="mx-auto text-gh-muted" />
      <h2 class="mt-2 text-sm font-semibold text-gh-fg">
        {q.trim() ? `No organizations matching "${q.trim()}"` : 'No organizations yet'}
      </h2>
      <p class="mt-1 text-xs text-gh-muted">
        Create your first organization to collaborate with teams and manage shared repositories.
      </p>
      <div class="mt-4 flex justify-center gap-2">
        {#if q.trim()}
          <button type="button" onclick={clearSearch} class="gh-btn">Clear filter</button>
        {/if}
        <button type="button" onclick={() => (createOpen = true)} class="gh-btn-primary">
          <Icons name="plus" size={13} />
          <span>New Organization</span>
        </button>
      </div>
    </div>
  {:else}
    <div class="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3" data-testid="orgs-grid">
      {#each displayOrgs as org (org.org_id)}
        <article class="gh-card flex flex-col justify-between" data-testid="org-card-{org.slug}">
          <div class="p-4">
            <div class="flex items-start justify-between gap-2">
              <div class="flex min-w-0 items-center gap-3">
                <span class="gh-avatar gh-avatar-org">
                  {(org.display_name || org.slug).slice(0, 2)}
                </span>
                <div class="min-w-0">
                  <button
                    type="button"
                    onclick={() => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)}
                    class="block truncate text-left text-sm font-semibold text-gh-accent hover:underline"
                  >
                    {org.display_name || org.slug}
                  </button>
                  <div class="truncate font-mono text-[11px] text-gh-muted">@{org.slug}</div>
                </div>
              </div>
              {#if org.my_role}
                <span class="gh-label shrink-0 border {statusBadgeClasses(org.my_role)}">
                  {org.my_role}
                </span>
              {/if}
            </div>

            <p class="mt-3 min-h-[2.25rem] text-xs leading-relaxed text-gh-muted">
              {org.description || 'No description provided.'}
            </p>

            <div class="mt-3 flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
              <span class="inline-flex items-center gap-1">
                <Icons name="people" size={12} />
                <strong class="text-gh-fg">{org.member_count}</strong> members
              </span>
              <span class="inline-flex items-center gap-1">
                <Icons name="team" size={12} />
                <strong class="text-gh-fg">{org.team_count}</strong> teams
              </span>
              <span class="inline-flex items-center gap-1">
                <Icons name="repo" size={12} />
                <strong class="text-gh-fg">{org.repo_count}</strong> repos
              </span>
            </div>
          </div>

          <div class="flex items-center justify-between gap-2 border-t border-gh-border-muted bg-gh-subtle px-4 py-2.5">
            <span class="font-mono text-[10px] text-gh-muted">
              Updated {formatUTC(org.updated_at)}
            </span>
            <button
              type="button"
              onclick={() => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)}
              class="gh-btn py-1 text-[11px]"
            >
              <span>Open Organization</span>
              <Icons name="arrow-right" size={12} />
            </button>
          </div>
        </article>
      {/each}
    </div>
  {/if}
</div>
