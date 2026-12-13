<script lang="ts">
  import type {
    HealthzResponse,
    MissionControlSummary,
    OrgSummary,
    RepoSummary,
    User
  } from '../types';
  import type { AppRoute } from '../router';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    open: boolean;
    route: AppRoute;
    currentUser: User | null;
    repos: RepoSummary[];
    orgs: OrgSummary[];
    missionSummary: MissionControlSummary | null;
    unreadCount: number;
    health: HealthzResponse | null;
    onClose: () => void;
    onNavigate: (path: string) => void;
    onOpenNewRepo: (orgSlug?: string) => void;
  }

  let {
    open,
    route,
    currentUser,
    repos,
    orgs,
    missionSummary,
    unreadCount,
    health,
    onClose,
    onNavigate,
    onOpenNewRepo
  }: Props = $props();

  let repoFilter = $state('');

  const pendingHitlCount = $derived(
    (missionSummary?.pending_hitl1 ?? 0) + (missionSummary?.pending_hitl2 ?? 0)
  );

  const filteredRepos = $derived.by(() => {
    const q = repoFilter.trim().toLowerCase();
    if (!q) return repos.slice(0, 12);
    return repos
      .filter((r) => {
        const slug = `${r.owner_slug}/${r.name}`.toLowerCase();
        return slug.includes(q) || (r.description || '').toLowerCase().includes(q);
      })
      .slice(0, 15);
  });

  const navItems = $derived.by(() => {
    const items: Array<{
      id: string;
      label: string;
      path: string;
      icon: IconName;
      active: boolean;
      count?: number;
      attention?: boolean;
    }> = [
      { id: 'home', label: 'Home', path: '/', icon: 'home', active: route.kind === 'home' },
      {
        id: 'repositories',
        label: 'Repositories',
        path: '/repositories',
        icon: 'repo',
        active: route.kind === 'repositories',
        count: repos.length
      },
      {
        id: 'search',
        label: 'Global Search',
        path: '/search',
        icon: 'search',
        active: route.kind === 'search'
      },
      {
        id: 'agents',
        label: 'Agent Mission Control',
        path: '/agents',
        icon: 'bot',
        active: route.kind === 'agents',
        count: pendingHitlCount,
        attention: (missionSummary?.tainted_tokens ?? 0) > 0
      },
      {
        id: 'orgs',
        label: 'Organizations',
        path: '/orgs',
        icon: 'org',
        active: route.kind === 'orgs' || route.kind === 'org',
        count: orgs.length
      },
      {
        id: 'people',
        label: 'People',
        path: '/people',
        icon: 'people',
        active: route.kind === 'people' || route.kind === 'profile'
      },
      {
        id: 'notifications',
        label: 'Notifications',
        path: '/notifications',
        icon: 'bell',
        active: route.kind === 'notifications',
        count: unreadCount
      }
    ];

    if (currentUser?.role === 'admin') {
      items.push({
        id: 'audit',
        label: 'Global Audit',
        path: '/audit',
        icon: 'shield',
        active: route.kind === 'audit'
      });
    }

    items.push({
      id: 'settings',
      label: 'Account Settings',
      path: '/settings',
      icon: 'sliders',
      active: route.kind === 'settings'
    });

    return items;
  });

  function go(path: string) {
    onNavigate(path);
    onClose();
  }
</script>

{#if open}
  <div class="gh-drawer-backdrop" data-testid="global-nav-drawer">
    <div
      role="dialog"
      aria-modal="true"
      aria-label="Global navigation"
      class="gh-drawer relative z-10"
    >
      <!-- Drawer Header -->
      <div class="flex h-14 shrink-0 items-center justify-between border-b border-gh-border bg-gh-inset px-4">
        <button
          type="button"
          onclick={() => go('/')}
          class="flex items-center gap-2 text-left text-gh-fg"
        >
          <span class="flex h-7 w-7 items-center justify-center rounded-full border border-gh-border bg-gh-canvas">
            <Icons name="verset" size={16} />
          </span>
          <span class="text-sm font-semibold tracking-tight">Verset</span>
        </button>

        <button
          type="button"
          data-testid="global-nav-close"
          aria-label="Close navigation drawer"
          onclick={onClose}
          class="inline-flex h-7 w-7 items-center justify-center rounded-md text-gh-muted hover:bg-gh-subtle hover:text-gh-fg"
        >
          <Icons name="x" size={15} />
        </button>
      </div>

      <!-- Scrollable Drawer Body -->
      <div class="flex-1 overflow-y-auto px-3 py-3">
        <!-- Primary Navigation -->
        <nav aria-label="Primary pages" class="space-y-0.5">
          {#each navItems as item (item.id)}
            <button
              type="button"
              data-testid="drawer-nav-{item.id}"
              onclick={() => go(item.path)}
              class="flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors {item.active
                ? 'bg-gh-subtle font-semibold text-gh-fg'
                : 'font-medium text-gh-fg/85 hover:bg-gh-subtle'}"
            >
              <span class="flex min-w-0 items-center gap-2.5">
                <Icons
                  name={item.icon}
                  size={15}
                  class={item.active ? 'text-gh-accent' : 'text-gh-muted'}
                />
                <span class="truncate">{item.label}</span>
              </span>
              <span class="flex items-center gap-1">
                {#if item.attention}
                  <span
                    class="h-2 w-2 rounded-full bg-gh-attention-emphasis"
                    title="Tainted tokens active"
                  ></span>
                {/if}
                {#if item.count && item.count > 0}
                  <span class="gh-counter">{item.count}</span>
                {/if}
              </span>
            </button>
          {/each}
        </nav>

        <!-- Your Repositories -->
        <div class="mt-4 border-t border-gh-border-muted pt-3">
          <div class="mb-2 flex items-center justify-between px-1">
            <span class="text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
              Your Repositories
            </span>
            <button
              type="button"
              onclick={() => {
                onClose();
                onOpenNewRepo();
              }}
              class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-semibold text-gh-accent hover:bg-gh-accent-subtle"
            >
              <Icons name="plus" size={11} />
              <span>New</span>
            </button>
          </div>

          <div class="mb-2">
            <input
              type="search"
              bind:value={repoFilter}
              aria-label="Filter repositories"
              placeholder="Find a repository…"
              class="gh-input w-full text-xs"
            />
          </div>

          {#if filteredRepos.length === 0}
            <p class="px-2 py-2 text-xs text-gh-muted">
              {repos.length === 0 ? 'No repositories yet.' : 'No matching repositories.'}
            </p>
          {:else}
            <div class="space-y-0.5">
              {#each filteredRepos as r (r.id)}
                {@const slug = `${r.owner_slug}/${r.name}`}
                {@const isCurrentRepo =
                  route.kind === 'repo' && route.owner === r.owner_slug && route.repo === r.name}
                <button
                  type="button"
                  onclick={() =>
                    go(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)}
                  class="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors {isCurrentRepo
                    ? 'bg-gh-accent-subtle/60 font-semibold text-gh-accent'
                    : 'text-gh-fg hover:bg-gh-subtle'}"
                >
                  <span class="flex min-w-0 items-center gap-2">
                    <Icons
                      name={r.visibility === 'public' ? 'repo' : 'lock'}
                      size={13}
                      class="text-gh-muted"
                    />
                    <span class="truncate font-mono text-[12px]">{slug}</span>
                  </span>
                  {#if r.open_stacks_count > 0}
                    <span class="gh-counter" title="Open change stacks">{r.open_stacks_count}</span>
                  {/if}
                </button>
              {/each}
            </div>
            {#if repos.length > filteredRepos.length}
              <button
                type="button"
                onclick={() => go('/repositories')}
                class="mt-1.5 block w-full rounded-md px-2 py-1 text-left text-[11px] font-medium text-gh-accent hover:bg-gh-subtle"
              >
                Show all {repos.length} repositories…
              </button>
            {/if}
          {/if}
        </div>

        <!-- Your Organizations -->
        <div class="mt-4 border-t border-gh-border-muted pt-3">
          <div class="mb-2 flex items-center justify-between px-1">
            <span class="text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
              Organizations
            </span>
            <button
              type="button"
              onclick={() => go('/orgs')}
              class="text-[11px] font-medium text-gh-accent hover:underline"
            >
              Manage
            </button>
          </div>

          {#if orgs.length === 0}
            <p class="px-2 py-1 text-xs text-gh-muted">No organizations.</p>
          {:else}
            <div class="space-y-0.5">
              {#each orgs as org (org.org_id)}
                <button
                  type="button"
                  onclick={() => go(`/orgs/${encodeURIComponent(org.slug)}`)}
                  class="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs text-gh-fg transition-colors hover:bg-gh-subtle"
                >
                  <span class="flex min-w-0 items-center gap-2">
                    <span class="gh-avatar gh-avatar-sm gh-avatar-org">
                      {(org.display_name || org.slug).slice(0, 2)}
                    </span>
                    <span class="truncate font-medium">{org.display_name || org.slug}</span>
                  </span>
                  <span class="gh-counter">{org.repo_count}</span>
                </button>
              {/each}
            </div>
          {/if}
        </div>
      </div>

      <!-- Drawer Footer -->
      <div class="shrink-0 border-t border-gh-border bg-gh-subtle px-4 py-2.5 text-[11px] text-gh-muted">
        <div class="flex items-center justify-between font-mono">
          <span>Verset Control Plane</span>
          {#if health}
            <span>jj {health.jj_version ?? '?'}</span>
          {/if}
        </div>
      </div>
    </div>

    <!-- Clickable Backdrop to Close Drawer -->
    <button
      type="button"
      aria-label="Dismiss navigation drawer"
      onclick={onClose}
      class="flex-1 cursor-default bg-transparent"
    ></button>
  </div>
{/if}
