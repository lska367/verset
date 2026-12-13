<script lang="ts">
  import type { User, UserProfileResponse } from '../types';
  import type { ProfileTab } from '../router';
  import * as api from '../api';
  import { repoTabPath } from '../router';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    username: string;
    activeTab: ProfileTab;
    currentUser: User | null;
    sseTick: number;
    onNavigate: (path: string, replace?: boolean) => void;
    onOpenNewRepo: (orgSlug?: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    username,
    activeTab,
    currentUser,
    sseTick,
    onNavigate,
    onOpenNewRepo,
    onNotify
  }: Props = $props();

  let profile = $state<UserProfileResponse | null>(null);
  let loading = $state(false);
  let loadError = $state<string | null>(null);
  let loadSeq = 0;

  // Repos tab local filter
  let repoFilter = $state('');
  let repoVisFilter = $state('');

  const isSelf = $derived(Boolean(currentUser && currentUser.username === username));

  async function loadProfile(targetUsername: string) {
    if (!targetUsername || !currentUser) return;
    const seq = ++loadSeq;
    loading = true;
    loadError = null;
    try {
      const res = await api.getUserProfile(targetUsername);
      if (seq === loadSeq) {
        profile = res;
      }
    } catch (err) {
      if (seq === loadSeq) {
        const msg = err instanceof Error ? err.message : 'Failed to load profile';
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
    const u = username;
    const _uid = currentUser?.id;
    const _tick = sseTick;
    void _uid;
    void _tick;
    if (!u || !currentUser) {
      profile = null;
      return;
    }
    void loadProfile(u);
  });

  const filteredRepos = $derived.by(() => {
    const list = profile?.repositories ?? [];
    const term = repoFilter.trim().toLowerCase();
    return list.filter((r) => {
      if (repoVisFilter && r.visibility !== repoVisFilter) return false;
      if (!term) return true;
      return (
        `${r.owner_slug}/${r.name}`.toLowerCase().includes(term) ||
        (r.description || '').toLowerCase().includes(term)
      );
    });
  });

  const tabs = $derived<Array<{ id: ProfileTab; label: string; icon: IconName; count?: number }>>([
    { id: 'overview', label: 'Overview', icon: 'book' },
    { id: 'repos', label: 'Repositories', icon: 'repo', count: profile?.repositories.length },
    { id: 'orgs', label: 'Organizations', icon: 'org', count: profile?.organizations.length },
    { id: 'teams', label: 'Teams', icon: 'team', count: profile?.teams.length }
  ]);
</script>

<div class="gh-page space-y-4" data-testid="user-profile-page">
  {#if !currentUser}
    <div class="gh-empty">
      <Icons name="user" size={26} class="mx-auto text-gh-muted" />
      <h2 class="mt-2 text-sm font-semibold text-gh-fg">Sign in to view @{username}</h2>
      <p class="mt-1 text-xs text-gh-muted">User profiles require an authenticated session.</p>
    </div>
  {:else if loading && !profile}
    <div class="gh-card p-10 text-center text-xs text-gh-muted">Loading profile for @{username}…</div>
  {:else if loadError && !profile}
    <div class="gh-empty">
      <Icons name="alert" size={26} class="mx-auto text-gh-danger" />
      <h2 class="mt-2 text-sm font-semibold text-gh-fg">Profile unavailable</h2>
      <p class="mt-1 text-xs text-gh-danger">{loadError}</p>
      <div class="mt-4">
        <button type="button" onclick={() => onNavigate('/people')} class="gh-btn">
          Back to People
        </button>
      </div>
    </div>
  {:else if profile}
    <div class="gh-grid-2-left">
      <!-- Left GitHub-style Profile Sidebar -->
      <aside class="space-y-4" data-testid="profile-sidebar">
        <div class="gh-card p-4">
          <div class="flex items-center gap-3.5 lg:block">
            <span class="profile-avatar-xl">
              {(profile.user.display_name || profile.user.username).slice(0, 2)}
            </span>
            <div class="min-w-0 lg:mt-3.5">
              <h1 class="truncate text-lg font-semibold text-gh-fg">
                {profile.user.display_name || profile.user.username}
              </h1>
              <div class="truncate font-mono text-sm text-gh-muted">@{profile.user.username}</div>
              <div class="mt-2 flex flex-wrap items-center gap-1.5">
                <span class="gh-label border {statusBadgeClasses(profile.user.role)}">
                  {profile.user.role}
                </span>
                <span class="gh-label border {statusBadgeClasses(profile.user.is_active ? 'active' : 'disabled')}">
                  {profile.user.is_active ? 'active' : 'disabled'}
                </span>
              </div>
            </div>
          </div>

          {#if isSelf}
            <div class="mt-4 flex flex-col gap-2">
              <button
                type="button"
                onclick={() => onNavigate('/settings')}
                class="gh-btn w-full"
                data-testid="profile-edit-settings-btn"
              >
                <Icons name="sliders" size={13} />
                <span>Edit Account Settings</span>
              </button>
              <button
                type="button"
                onclick={() => onOpenNewRepo()}
                class="gh-btn-primary w-full"
              >
                <Icons name="plus" size={13} />
                <span>New Repository</span>
              </button>
            </div>
          {/if}

          <div class="mt-4 space-y-2 border-t border-gh-border-muted pt-3 text-xs text-gh-muted">
            {#if profile.user.email}
              <div class="flex items-center gap-2">
                <Icons name="inbox" size={13} class="shrink-0" />
                <span class="truncate font-mono text-gh-fg">{profile.user.email}</span>
              </div>
            {/if}
            <div class="flex items-center gap-2">
              <Icons name="key" size={13} class="shrink-0" />
              <span>
                <strong class="font-mono text-gh-fg">{profile.ssh_key_count}</strong> SSH key{profile.ssh_key_count === 1 ? '' : 's'}
              </span>
            </div>
            <div class="flex items-center gap-2">
              <Icons name="repo" size={13} class="shrink-0" />
              <span>
                <strong class="font-mono text-gh-fg">{profile.repositories.length}</strong> visible repositor{profile.repositories.length === 1 ? 'y' : 'ies'}
              </span>
            </div>
            <div class="flex items-center gap-2">
              <Icons name="clock" size={13} class="shrink-0" />
              <span class="font-mono text-[11px]">Joined {formatUTC(profile.user.created_at)}</span>
            </div>
          </div>

          {#if profile.organizations.length > 0}
            <div class="mt-4 border-t border-gh-border-muted pt-3">
              <div class="mb-2 text-xs font-semibold text-gh-fg">Organizations</div>
              <div class="flex flex-wrap gap-1.5">
                {#each profile.organizations as org (org.org_id)}
                  <button
                    type="button"
                    title="{org.display_name || org.slug} (@{org.slug}) · {org.role}"
                    onclick={() => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)}
                    class="gh-avatar gh-avatar-org transition-transform hover:scale-105"
                  >
                    {(org.display_name || org.slug).slice(0, 2)}
                  </button>
                {/each}
              </div>
            </div>
          {/if}
        </div>
      </aside>

      <!-- Right Tabbed Content -->
      <section class="min-w-0 space-y-4">
        <nav class="gh-tab-bar" aria-label="User profile tabs">
          {#each tabs as t (t.id)}
            <button
              type="button"
              onclick={() =>
                onNavigate(
                  t.id === 'overview'
                    ? `/people/${encodeURIComponent(username)}`
                    : `/people/${encodeURIComponent(username)}/${t.id}`
                )}
              class="gh-tab-item {activeTab === t.id ? 'active' : ''}"
              data-testid="profile-tab-{t.id}"
            >
              <Icons name={t.icon} size={14} />
              <span>{t.label}</span>
              {#if t.count !== undefined}
                <span class="gh-counter">{t.count}</span>
              {/if}
            </button>
          {/each}
        </nav>

        {#if activeTab === 'overview'}
          <!-- OVERVIEW TAB -->
          <div class="space-y-4" data-testid="profile-overview-tab">
            <!-- Popular / Recent Repositories Grid (up to 6) -->
            <div>
              <div class="mb-2.5 flex items-center justify-between">
                <h2 class="text-xs font-semibold text-gh-fg">Repositories</h2>
                {#if profile.repositories.length > 6}
                  <button
                    type="button"
                    onclick={() => onNavigate(`/people/${encodeURIComponent(username)}/repos`)}
                    class="text-xs font-medium text-gh-accent hover:underline"
                  >
                    View all {profile.repositories.length} →
                  </button>
                {/if}
              </div>

              {#if profile.repositories.length === 0}
                <div class="gh-card p-6 text-center text-xs text-gh-muted">
                  No visible repositories for @{username}.
                </div>
              {:else}
                <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
                  {#each profile.repositories.slice(0, 6) as r (r.id)}
                    <article class="gh-card flex flex-col justify-between p-3.5">
                      <div>
                        <div class="flex items-center justify-between gap-2">
                          <button
                            type="button"
                            onclick={() =>
                              onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)}
                            class="flex min-w-0 items-center gap-1.5 font-mono text-xs font-semibold text-gh-accent hover:underline"
                          >
                            <Icons name={r.visibility === 'public' ? 'repo' : 'lock'} size={13} class="text-gh-muted" />
                            <span class="truncate">{r.owner_slug}/{r.name}</span>
                          </button>
                          <span class="gh-pill shrink-0 capitalize">{r.visibility}</span>
                        </div>
                        {#if r.description}
                          <p class="mt-1.5 line-clamp-2 text-xs text-gh-muted">{r.description}</p>
                        {/if}
                      </div>
                      <div class="mt-3 flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
                        <span>{r.default_branch || 'main'}</span>
                        <span>{r.open_stacks_count} stacks</span>
                        <span>{r.pending_intents_count} intents</span>
                        {#if r.releases_count > 0}
                          <span>{r.releases_count} rel</span>
                        {/if}
                      </div>
                    </article>
                  {/each}
                </div>
              {/if}
            </div>

            <!-- Organizations & Teams Membership Summary -->
            <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div class="gh-card">
                <div class="gh-card-header">
                  <span class="flex items-center gap-1.5">
                    <Icons name="org" size={14} class="text-gh-done" />
                    <span>Organizations</span>
                  </span>
                  <span class="gh-counter">{profile.organizations.length}</span>
                </div>
                {#if profile.organizations.length === 0}
                  <div class="p-4 text-xs text-gh-muted">Not a member of any visible organizations.</div>
                {:else}
                  <div class="divide-y divide-gh-border-muted">
                    {#each profile.organizations.slice(0, 5) as org (org.org_id)}
                      <button
                        type="button"
                        onclick={() => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)}
                        class="flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left text-xs hover:bg-gh-subtle"
                      >
                        <div class="flex min-w-0 items-center gap-2">
                          <span class="gh-avatar gh-avatar-sm gh-avatar-org">
                            {(org.display_name || org.slug).slice(0, 2)}
                          </span>
                          <div class="min-w-0">
                            <div class="truncate font-semibold text-gh-fg">{org.display_name || org.slug}</div>
                            <div class="truncate font-mono text-[10px] text-gh-muted">
                              @{org.slug} · {org.repo_count} repos
                            </div>
                          </div>
                        </div>
                        <span class="gh-label shrink-0 border {statusBadgeClasses(org.role)}">{org.role}</span>
                      </button>
                    {/each}
                  </div>
                {/if}
              </div>

              <div class="gh-card">
                <div class="gh-card-header">
                  <span class="flex items-center gap-1.5">
                    <Icons name="team" size={14} class="text-gh-accent" />
                    <span>Teams</span>
                  </span>
                  <span class="gh-counter">{profile.teams.length}</span>
                </div>
                {#if profile.teams.length === 0}
                  <div class="p-4 text-xs text-gh-muted">No team memberships found.</div>
                {:else}
                  <div class="divide-y divide-gh-border-muted">
                    {#each profile.teams.slice(0, 5) as tm (tm.team_id)}
                      <button
                        type="button"
                        onclick={() => onNavigate(`/orgs/${encodeURIComponent(tm.org_slug)}/teams`)}
                        class="flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left text-xs hover:bg-gh-subtle"
                      >
                        <div class="min-w-0">
                          <div class="truncate font-semibold text-gh-fg">{tm.name || tm.slug}</div>
                          <div class="truncate font-mono text-[10px] text-gh-muted">@{tm.org_slug}/{tm.slug}</div>
                        </div>
                        <span class="gh-pill shrink-0">{tm.role}</span>
                      </button>
                    {/each}
                  </div>
                {/if}
              </div>
            </div>
          </div>
        {:else if activeTab === 'repos'}
          <!-- REPOSITORIES TAB -->
          <div class="space-y-3" data-testid="profile-repos-tab">
            <div class="gh-card flex flex-wrap items-center gap-2 p-3">
              <input
                type="search"
                bind:value={repoFilter}
                aria-label="Filter user repositories"
                placeholder="Find a repository…"
                class="gh-input min-w-[200px] flex-1"
              />
              <select bind:value={repoVisFilter} aria-label="Filter visibility" class="gh-input">
                <option value="">All visibility</option>
                <option value="public">Public</option>
                <option value="internal">Internal</option>
                <option value="private">Private</option>
              </select>
            </div>

            <div class="gh-card">
              {#if filteredRepos.length === 0}
                <div class="p-8 text-center text-xs text-gh-muted">No matching repositories.</div>
              {:else}
                <div class="divide-y divide-gh-border-muted">
                  {#each filteredRepos as r (r.id)}
                    <div class="gh-card-row flex-wrap">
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
                        </div>
                        {#if r.description}
                          <p class="mt-1 text-xs text-gh-muted">{r.description}</p>
                        {/if}
                        <div class="mt-1.5 flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
                          <span class="gh-pill">{r.default_branch || 'main'}</span>
                          <span>{r.open_stacks_count} open stacks</span>
                          <span>{r.pending_intents_count} intents</span>
                          <span>Updated {formatUTC(r.updated_at)}</span>
                        </div>
                      </div>
                      <div class="flex shrink-0 items-center gap-1.5">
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
              {/if}
            </div>
          </div>
        {:else if activeTab === 'orgs'}
          <!-- ORGANIZATIONS TAB -->
          <div class="gh-card" data-testid="profile-orgs-tab">
            {#if profile.organizations.length === 0}
              <div class="p-8 text-center text-xs text-gh-muted">
                @{username} is not a member of any visible organizations.
              </div>
            {:else}
              <div class="divide-y divide-gh-border-muted">
                {#each profile.organizations as org (org.org_id)}
                  <div class="gh-card-row items-center">
                    <div class="flex min-w-0 items-start gap-3">
                      <span class="gh-avatar gh-avatar-org">
                        {(org.display_name || org.slug).slice(0, 2)}
                      </span>
                      <div class="min-w-0">
                        <div class="flex flex-wrap items-center gap-2">
                          <button
                            type="button"
                            onclick={() => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)}
                            class="text-sm font-semibold text-gh-accent hover:underline"
                          >
                            {org.display_name || org.slug}
                          </button>
                          <span class="font-mono text-xs text-gh-muted">@{org.slug}</span>
                          <span class="gh-label border {statusBadgeClasses(org.role)}">{org.role}</span>
                        </div>
                        {#if org.description}
                          <p class="mt-0.5 text-xs text-gh-muted">{org.description}</p>
                        {/if}
                        <div class="mt-1 flex flex-wrap gap-3 font-mono text-[11px] text-gh-muted">
                          <span>{org.member_count} members</span>
                          <span>{org.repo_count} repos</span>
                          <span>Joined {formatUTC(org.joined_at)}</span>
                        </div>
                      </div>
                    </div>
                    <button
                      type="button"
                      onclick={() => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)}
                      class="gh-btn shrink-0 py-1 text-[11px]"
                    >
                      Open Org
                    </button>
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        {:else if activeTab === 'teams'}
          <!-- TEAMS TAB -->
          <div class="gh-card" data-testid="profile-teams-tab">
            {#if profile.teams.length === 0}
              <div class="p-8 text-center text-xs text-gh-muted">
                @{username} does not belong to any teams yet.
              </div>
            {:else}
              <div class="divide-y divide-gh-border-muted">
                {#each profile.teams as tm (tm.team_id)}
                  <div class="gh-card-row items-center">
                    <div class="min-w-0">
                      <div class="flex flex-wrap items-center gap-2">
                        <Icons name="team" size={14} class="text-gh-accent" />
                        <button
                          type="button"
                          onclick={() => onNavigate(`/orgs/${encodeURIComponent(tm.org_slug)}/teams`)}
                          class="text-sm font-semibold text-gh-accent hover:underline"
                        >
                          {tm.name || tm.slug}
                        </button>
                        <span class="font-mono text-xs text-gh-muted">@{tm.org_slug}/{tm.slug}</span>
                        <span class="gh-pill">{tm.role}</span>
                      </div>
                      {#if tm.description}
                        <p class="mt-1 text-xs text-gh-muted">{tm.description}</p>
                      {/if}
                      <div class="mt-1 font-mono text-[11px] text-gh-muted">
                        Joined {formatUTC(tm.joined_at)}
                      </div>
                    </div>
                    <button
                      type="button"
                      onclick={() => onNavigate(`/orgs/${encodeURIComponent(tm.org_slug)}/teams`)}
                      class="gh-btn shrink-0 py-1 text-[11px]"
                    >
                      View in Org
                    </button>
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        {/if}
      </section>
    </div>
  {/if}
</div>

<style>
  .profile-avatar-xl {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 72px;
    height: 72px;
    border-radius: 9999px;
    border: 1px solid var(--border-default);
    background-color: var(--accent-subtle);
    color: var(--accent-fg);
    font-size: 24px;
    font-weight: 700;
    text-transform: uppercase;
    user-select: none;
  }
</style>
