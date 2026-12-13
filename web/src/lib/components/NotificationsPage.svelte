<script lang="ts">
  import type { Notification, RepoSummary, User } from '../types';
  import { repoTabPath } from '../router';
  import { formatUTC } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    currentUser: User | null;
    repos: RepoSummary[];
    notifications: Notification[];
    unreadCount: number;
    sseTick: number;
    onMarkRead: (notificationId: string) => Promise<void>;
    onMarkAllRead: () => Promise<void>;
    onRefreshNotifications: () => Promise<void>;
    onNavigate: (path: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    currentUser,
    repos,
    notifications,
    unreadCount,
    sseTick,
    onMarkRead,
    onMarkAllRead,
    onRefreshNotifications,
    onNavigate,
    onNotify
  }: Props = $props();

  type ReadFilter = 'unread' | 'all';
  type KindCategory = 'all' | 'intent' | 'stack' | 'review' | 'verification' | 'release' | 'taint';

  let readFilter = $state<ReadFilter>('unread');
  let selectedRepoId = $state<string>('');
  let selectedKind = $state<KindCategory>('all');
  let searchFilter = $state('');
  let markingAll = $state(false);
  let markingId = $state<string | null>(null);
  let refreshing = $state(false);

  // If user opens inbox with 0 unread but has read items, smoothly default to 'all' once on initial load
  let autoSwitchedOnce = $state(false);
  $effect(() => {
    if (!autoSwitchedOnce && notifications.length > 0 && unreadCount === 0) {
      readFilter = 'all';
      autoSwitchedOnce = true;
    } else if (unreadCount > 0) {
      autoSwitchedOnce = true;
    }
  });

  const repoById = $derived.by(() => {
    const map = new Map<string, RepoSummary>();
    for (const r of repos) map.set(r.id, r);
    return map;
  });

  function classifyKind(n: Notification): Exclude<KindCategory, 'all'> {
    const k = (n.kind || '').toLowerCase();
    const t = (n.target_type || '').toLowerCase();
    if (k.includes('taint') || t.includes('token')) return 'taint';
    if (k.includes('release') || t.includes('release')) return 'release';
    if (k.includes('verification') || k.includes('verify') || t.includes('verification')) {
      return 'verification';
    }
    if (k.includes('review') || k.includes('comment') || t.includes('comment') || t.includes('review')) {
      return 'review';
    }
    if (k.includes('intent') || k.includes('plan') || t.includes('intent')) return 'intent';
    return 'stack';
  }

  function kindVisual(cat: Exclude<KindCategory, 'all'>): {
    icon: IconName;
    label: string;
    pillClass: string;
    iconClass: string;
  } {
    switch (cat) {
      case 'intent':
        return {
          icon: 'checklist',
          label: 'Intent',
          pillClass: 'gh-pill-attention',
          iconClass: 'text-gh-attention'
        };
      case 'stack':
        return {
          icon: 'git-pull-request',
          label: 'Stack',
          pillClass: 'gh-pill-success',
          iconClass: 'text-gh-success'
        };
      case 'review':
        return {
          icon: 'comment',
          label: 'Review',
          pillClass: 'gh-pill-accent',
          iconClass: 'text-gh-accent'
        };
      case 'verification':
        return {
          icon: 'shield-check',
          label: 'Verification',
          pillClass: 'gh-pill-done',
          iconClass: 'text-gh-done'
        };
      case 'release':
        return {
          icon: 'tag',
          label: 'Release',
          pillClass: 'gh-pill-done',
          iconClass: 'text-gh-done'
        };
      case 'taint':
        return {
          icon: 'shield-alert',
          label: 'Taint Alert',
          pillClass: 'gh-pill-danger',
          iconClass: 'text-gh-danger'
        };
    }
  }

  interface RepoFilterGroup {
    repoId: string;
    label: string;
    unread: number;
    total: number;
  }

  const repoFilterGroups = $derived.by<RepoFilterGroup[]>(() => {
    const counts = new Map<string, { unread: number; total: number }>();
    for (const n of notifications) {
      if (!n.repo_id) continue;
      const cur = counts.get(n.repo_id) ?? { unread: 0, total: 0 };
      cur.total += 1;
      if (!n.is_read) cur.unread += 1;
      counts.set(n.repo_id, cur);
    }
    const groups: RepoFilterGroup[] = [];
    for (const [repoId, c] of counts.entries()) {
      const r = repoById.get(repoId);
      groups.push({
        repoId,
        label: r ? `${r.owner_slug}/${r.name}` : repoId.slice(0, 12),
        unread: c.unread,
        total: c.total
      });
    }
    groups.sort((a, b) => b.unread - a.unread || b.total - a.total || a.label.localeCompare(b.label));
    return groups;
  });

  const filteredNotifications = $derived.by(() => {
    const term = searchFilter.trim().toLowerCase();
    return notifications.filter((n) => {
      if (readFilter === 'unread' && n.is_read) return false;
      if (selectedRepoId && n.repo_id !== selectedRepoId) return false;
      if (selectedKind !== 'all' && classifyKind(n) !== selectedKind) return false;
      if (term) {
        const r = n.repo_id ? repoById.get(n.repo_id) : null;
        const repoSlug = r ? `${r.owner_slug}/${r.name}` : '';
        const haystack = `${n.title} ${n.body} ${n.kind} ${repoSlug}`.toLowerCase();
        if (!haystack.includes(term)) return false;
      }
      return true;
    });
  });

  function targetPathFor(n: Notification): string | null {
    const r = n.repo_id ? repoById.get(n.repo_id) : null;
    if (!r) return null;
    const cat = classifyKind(n);
    const tt = (n.target_type || '').toLowerCase();
    if (tt === 'intent' || cat === 'intent') {
      return repoTabPath(r.owner_slug, r.name, 'intents', {
        intentId: n.target_id || undefined
      });
    }
    if (tt === 'change_stack' || tt === 'stack' || cat === 'stack' || cat === 'review') {
      return repoTabPath(r.owner_slug, r.name, 'stacks', {
        stackId: tt === 'change_stack' || tt === 'stack' ? n.target_id || undefined : undefined
      });
    }
    if (tt === 'release' || cat === 'release') {
      return repoTabPath(r.owner_slug, r.name, 'releases');
    }
    if (cat === 'taint') {
      return repoTabPath(r.owner_slug, r.name, 'security');
    }
    if (cat === 'verification') {
      return repoTabPath(r.owner_slug, r.name, 'runs');
    }
    return repoTabPath(r.owner_slug, r.name, 'code');
  }

  async function handleOpenNotification(n: Notification) {
    if (!n.is_read) {
      void onMarkRead(n.notification_id);
    }
    const target = targetPathFor(n);
    if (target) {
      onNavigate(target);
    }
  }

  async function handleSingleMarkRead(id: string) {
    markingId = id;
    try {
      await onMarkRead(id);
    } finally {
      markingId = null;
    }
  }

  async function handleBulkMarkAllRead() {
    markingAll = true;
    try {
      await onMarkAllRead();
      onNotify('success', 'All notifications marked as read');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to mark all as read');
    } finally {
      markingAll = false;
    }
  }

  async function handleRefresh() {
    refreshing = true;
    try {
      await onRefreshNotifications();
      onNotify('success', 'Notifications refreshed');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to refresh notifications');
    } finally {
      refreshing = false;
    }
  }

  const kindChips: Array<{ id: KindCategory; label: string }> = [
    { id: 'all', label: 'All types' },
    { id: 'intent', label: 'Intents' },
    { id: 'stack', label: 'Stacks' },
    { id: 'review', label: 'Reviews' },
    { id: 'verification', label: 'Verification' },
    { id: 'release', label: 'Releases' },
    { id: 'taint', label: 'Taint' }
  ];
</script>

<div class="gh-page-wide space-y-4" data-testid="notifications-page" data-sse-tick={sseTick}>
  <!-- Header -->
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div>
      <div class="flex items-center gap-2">
        <h1 class="text-lg font-semibold text-gh-fg">Notifications</h1>
        {#if unreadCount > 0}
          <span class="gh-pill gh-pill-accent">{unreadCount} unread</span>
        {/if}
      </div>
      <p class="mt-0.5 text-xs text-gh-muted">
        Real-time HITL plan gates, stack reviews, verification outcomes, releases, and taint alerts.
      </p>
    </div>

    <div class="flex items-center gap-2">
      {#if currentUser && unreadCount > 0}
        <button
          type="button"
          disabled={markingAll}
          onclick={() => void handleBulkMarkAllRead()}
          class="gh-btn"
          data-testid="notif-mark-all-btn"
        >
          <Icons name="check" size={13} />
          <span>{markingAll ? 'Marking…' : 'Mark all as read'}</span>
        </button>
      {/if}
      <button
        type="button"
        disabled={refreshing}
        onclick={() => void handleRefresh()}
        class="gh-btn"
      >
        <Icons name="sync" size={13} />
        <span>{refreshing ? 'Refreshing…' : 'Refresh'}</span>
      </button>
    </div>
  </div>

  {#if !currentUser}
    <div class="gh-empty">
      <Icons name="bell" size={26} class="mx-auto text-gh-muted" />
      <h2 class="mt-2 text-sm font-semibold text-gh-fg">Sign in to view notifications</h2>
      <p class="mt-1 text-xs text-gh-muted">Your personal notification inbox requires an authenticated session.</p>
    </div>
  {:else}
    <div class="gh-grid-2-left">
      <!-- Left Filter Rail -->
      <aside class="space-y-4" data-testid="notifications-sidebar">
        <!-- Inbox Read Filter -->
        <div class="gh-card overflow-hidden">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="inbox" size={14} class="text-gh-muted" />
              <span>Inbox</span>
            </span>
          </div>
          <div class="divide-y divide-gh-border-muted">
            <button
              type="button"
              onclick={() => (readFilter = 'unread')}
              class="notif-rail-btn {readFilter === 'unread' ? 'active' : ''}"
              data-testid="notif-filter-unread"
            >
              <span class="flex items-center gap-2">
                <Icons name="bell" size={13} class={readFilter === 'unread' ? 'text-gh-accent' : 'text-gh-muted'} />
                <span>Unread</span>
              </span>
              <span class="gh-counter">{unreadCount}</span>
            </button>
            <button
              type="button"
              onclick={() => (readFilter = 'all')}
              class="notif-rail-btn {readFilter === 'all' ? 'active' : ''}"
              data-testid="notif-filter-all"
            >
              <span class="flex items-center gap-2">
                <Icons name="inbox" size={13} class={readFilter === 'all' ? 'text-gh-accent' : 'text-gh-muted'} />
                <span>All notifications</span>
              </span>
              <span class="gh-counter">{notifications.length}</span>
            </button>
          </div>
        </div>

        <!-- Filter by Repository -->
        <div class="gh-card overflow-hidden" data-testid="notifications-repo-rail">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="repo" size={13} class="text-gh-muted" />
              <span>Repositories</span>
            </span>
            {#if selectedRepoId}
              <button
                type="button"
                onclick={() => (selectedRepoId = '')}
                class="text-[11px] font-medium text-gh-accent hover:underline"
              >
                Clear
              </button>
            {/if}
          </div>
          {#if repoFilterGroups.length === 0}
            <div class="p-3 text-xs text-gh-muted">No repository notifications.</div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              <button
                type="button"
                onclick={() => (selectedRepoId = '')}
                class="notif-rail-btn {selectedRepoId === '' ? 'active' : ''}"
              >
                <span class="truncate">All repositories</span>
                <span class="gh-counter">{unreadCount}</span>
              </button>
              {#each repoFilterGroups as grp (grp.repoId)}
                <button
                  type="button"
                  onclick={() => (selectedRepoId = grp.repoId)}
                  class="notif-rail-btn {selectedRepoId === grp.repoId ? 'active' : ''}"
                >
                  <span class="truncate font-mono text-[11px]">{grp.label}</span>
                  <span
                    class="gh-counter"
                    title="{grp.unread} unread / {grp.total} total"
                  >
                    {readFilter === 'unread' ? grp.unread : grp.total}
                  </span>
                </button>
              {/each}
            </div>
          {/if}
        </div>
      </aside>

      <!-- Right Notification Feed -->
      <section class="min-w-0 space-y-3">
        <!-- Toolbar -->
        <div class="gh-card flex flex-wrap items-center justify-between gap-2 p-2.5">
          <div class="flex flex-wrap items-center gap-1">
            {#each kindChips as chip (chip.id)}
              <button
                type="button"
                onclick={() => (selectedKind = chip.id)}
                class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors {selectedKind === chip.id
                  ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                  : 'border-gh-border bg-gh-subtle text-gh-muted hover:text-gh-fg'}"
              >
                {chip.label}
              </button>
            {/each}
          </div>
          <input
            type="search"
            bind:value={searchFilter}
            aria-label="Filter notifications"
            placeholder="Filter inbox…"
            class="gh-input w-52"
          />
        </div>

        <!-- Notification Rows -->
        <div class="gh-card" data-testid="notifications-list">
          {#if filteredNotifications.length === 0}
            <div class="p-10 text-center">
              <Icons name="check-circle" size={26} class="mx-auto text-gh-success" />
              <h2 class="mt-2 text-sm font-semibold text-gh-fg">
                {readFilter === 'unread' ? 'All caught up!' : 'No notifications match your filters'}
              </h2>
              <p class="mt-1 text-xs text-gh-muted">
                {#if readFilter === 'unread' && notifications.length > 0}
                  You have no unread notifications in this view.
                {:else}
                  New events from your repositories will arrive automatically via SSE.
                {/if}
              </p>
              {#if readFilter === 'unread' && notifications.length > 0}
                <div class="mt-3">
                  <button type="button" onclick={() => (readFilter = 'all')} class="gh-btn">
                    View read notifications ({notifications.length})
                  </button>
                </div>
              {/if}
            </div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each filteredNotifications as n (n.notification_id)}
                {@const cat = classifyKind(n)}
                {@const vis = kindVisual(cat)}
                {@const targetRepo = n.repo_id ? repoById.get(n.repo_id) : null}
                {@const jumpPath = targetPathFor(n)}
                <div
                  class="notif-row {n.is_read ? 'is-read' : 'is-unread'}"
                  data-testid="notification-item-{n.notification_id}"
                >
                  <div class="flex min-w-0 flex-1 items-start gap-3">
                    <!-- Unread dot -->
                    <span
                      class="mt-2 h-2 w-2 shrink-0 rounded-full {n.is_read
                        ? 'bg-transparent'
                        : 'bg-gh-accent-emphasis'}"
                      title={n.is_read ? 'Read' : 'Unread'}
                    ></span>

                    <!-- Kind Icon -->
                    <span class="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border border-gh-border bg-gh-subtle">
                      <Icons name={vis.icon} size={13} class={vis.iconClass} />
                    </span>

                    <div class="min-w-0 flex-1">
                      <div class="flex flex-wrap items-center gap-2">
                        {#if jumpPath}
                          <button
                            type="button"
                            onclick={() => void handleOpenNotification(n)}
                            class="text-left text-xs font-semibold text-gh-fg hover:text-gh-accent hover:underline"
                          >
                            {n.title}
                          </button>
                        {:else}
                          <span class="text-xs font-semibold text-gh-fg">{n.title}</span>
                        {/if}
                        <span class="gh-pill {vis.pillClass}">{vis.label}</span>
                      </div>

                      {#if n.body}
                        <p class="mt-1 text-xs leading-relaxed text-gh-muted">{n.body}</p>
                      {/if}

                      <div class="mt-1.5 flex flex-wrap items-center gap-2.5 font-mono text-[11px] text-gh-muted">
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
                        <span>{n.kind}</span>
                        <span>{formatUTC(n.created_at)}</span>
                      </div>
                    </div>
                  </div>

                  <!-- Row actions -->
                  <div class="flex shrink-0 items-center gap-1.5">
                    {#if !n.is_read}
                      <button
                        type="button"
                        disabled={markingId === n.notification_id}
                        onclick={() => void handleSingleMarkRead(n.notification_id)}
                        class="gh-btn py-0.5 text-[11px]"
                        title="Mark as read"
                      >
                        <Icons name="check" size={12} />
                        <span>{markingId === n.notification_id ? '…' : 'Mark read'}</span>
                      </button>
                    {/if}
                    {#if jumpPath}
                      <button
                        type="button"
                        onclick={() => void handleOpenNotification(n)}
                        class="gh-btn-ghost py-0.5 text-[11px]"
                        title="Jump to target"
                      >
                        <span>Open</span>
                        <Icons name="arrow-right" size={12} />
                      </button>
                    {/if}
                  </div>
                </div>
              {/each}
            </div>
          {/if}
        </div>
      </section>
    </div>
  {/if}
</div>

<style>
  .notif-rail-btn {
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

  .notif-rail-btn:hover {
    background-color: var(--canvas-subtle);
  }

  .notif-rail-btn.active {
    background-color: var(--accent-subtle);
    border-left-color: var(--accent-emphasis);
    font-weight: 600;
  }

  .notif-row {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 12px 16px;
    transition: background-color 100ms ease-out;
  }

  @media (min-width: 768px) {
    .notif-row {
      flex-direction: row;
      align-items: flex-start;
      justify-content: space-between;
    }
  }

  .notif-row:hover {
    background-color: var(--canvas-subtle);
  }

  .notif-row.is-unread {
    background-color: color-mix(in srgb, var(--accent-subtle) 22%, var(--canvas-default));
  }

  .notif-row.is-unread:hover {
    background-color: color-mix(in srgb, var(--accent-subtle) 38%, var(--canvas-default));
  }

  .notif-row.is-read {
    opacity: 0.78;
  }
</style>
