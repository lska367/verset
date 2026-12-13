<script lang="ts">
  import type {
    HealthzResponse,
    MissionControlSummary,
    Notification,
    RepoSummary,
    User
  } from '../types';
  import type { AppRoute } from '../router';
  import { formatUTC } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    route: AppRoute;
    activeRepo: RepoSummary | null;
    currentUser: User | null;
    authMethod: string;
    patValue: string;
    health: HealthzResponse | null;
    healthError: string | null;
    theme: 'dark' | 'light';
    missionSummary: MissionControlSummary | null;
    notifications: Notification[];
    unreadCount: number;
    sseConnected: boolean;
    onToggleDrawer: () => void;
    onOpenPalette: () => void;
    onNavigate: (path: string) => void;
    onOpenNewRepo: (orgSlug?: string) => void;
    onOpenAuth: () => void;
    onLogout: () => Promise<void>;
    onToggleTheme: () => void;
    onRefreshHealthz: () => void;
    onRefreshAll: () => void;
    onMarkNotificationRead: (notificationId: string) => Promise<void>;
    onMarkAllNotificationsRead: () => Promise<void>;
    onJumpNotification: (n: Notification) => void;
  }

  let {
    route,
    activeRepo,
    currentUser,
    authMethod,
    patValue,
    health,
    healthError,
    theme,
    missionSummary,
    notifications,
    unreadCount,
    sseConnected,
    onToggleDrawer,
    onOpenPalette,
    onNavigate,
    onOpenNewRepo,
    onOpenAuth,
    onLogout,
    onToggleTheme,
    onRefreshHealthz,
    onRefreshAll,
    onMarkNotificationRead,
    onMarkAllNotificationsRead,
    onJumpNotification
  }: Props = $props();

  type OpenMenu = 'none' | 'create' | 'notifications' | 'user';
  let openMenu = $state<OpenMenu>('none');

  const pendingHitlCount = $derived(
    (missionSummary?.pending_hitl1 ?? 0) + (missionSummary?.pending_hitl2 ?? 0)
  );
  const taintedCount = $derived(missionSummary?.tainted_tokens ?? 0);

  function toggleMenu(menu: OpenMenu) {
    openMenu = openMenu === menu ? 'none' : menu;
  }

  function closeMenus() {
    openMenu = 'none';
  }

  function userInitials(user: User | null): string {
    if (!user) return '?';
    const src = (user.display_name || user.username || '?').trim();
    const parts = src.split(/\s+/).filter(Boolean);
    if (parts.length >= 2) {
      return `${parts[0][0]}${parts[1][0]}`.toUpperCase();
    }
    return src.slice(0, 2).toUpperCase();
  }

  function maskPat(token: string): string {
    if (!token) return 'Not set';
    if (token.length <= 12) return `${token.slice(0, 4)}…`;
    return `${token.slice(0, 8)}…${token.slice(-4)}`;
  }

  function ownerLinkForRepo(owner: string): string {
    if (activeRepo?.org_slug && activeRepo.org_slug === owner) {
      return `/orgs/${encodeURIComponent(owner)}`;
    }
    return `/people/${encodeURIComponent(owner)}`;
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && openMenu !== 'none') {
      closeMenus();
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if openMenu !== 'none'}
  <button
    type="button"
    aria-label="Close header menu"
    onclick={closeMenus}
    class="fixed inset-0 z-30 cursor-default bg-transparent"
  ></button>
{/if}

<header class="sticky top-0 z-40 border-b border-gh-border bg-gh-inset">
  <div class="mx-auto flex h-14 max-w-[1440px] items-center justify-between gap-2 px-3 sm:px-5">
    <!-- Left Cluster: Drawer Toggle + Verset Brand + Dynamic Breadcrumb -->
    <div class="flex min-w-0 items-center gap-2">
      <button
        type="button"
        data-testid="global-nav-toggle"
        aria-label="Open global navigation"
        onclick={() => {
          closeMenus();
          onToggleDrawer();
        }}
        class="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-gh-border bg-gh-canvas text-gh-muted transition-colors hover:bg-gh-subtle hover:text-gh-fg"
      >
        <Icons name="menu" size={16} />
      </button>

      <button
        type="button"
        data-testid="verset-brand"
        aria-label="Verset Home"
        onclick={() => {
          closeMenus();
          onNavigate('/');
        }}
        class="flex shrink-0 items-center gap-2 rounded-md py-1 pr-1 text-left text-gh-fg transition-opacity hover:opacity-85"
      >
        <span class="flex h-8 w-8 items-center justify-center rounded-full border border-gh-border bg-gh-canvas">
          <Icons name="verset" size={18} />
        </span>
      </button>

      <!-- Dynamic GitHub-style Context Breadcrumb -->
      <nav aria-label="Breadcrumb" class="flex min-w-0 items-center gap-1.5 text-sm">
        {#if route.kind === 'home'}
          <span class="truncate font-semibold text-gh-fg">Dashboard</span>
        {:else if route.kind === 'repositories'}
          <span class="truncate font-semibold text-gh-fg">Repositories</span>
        {:else if route.kind === 'search'}
          <span class="truncate font-semibold text-gh-fg">Search</span>
        {:else if route.kind === 'orgs'}
          <span class="truncate font-semibold text-gh-fg">Organizations</span>
        {:else if route.kind === 'org'}
          <button
            type="button"
            onclick={() => onNavigate('/orgs')}
            class="hidden truncate text-gh-muted hover:text-gh-fg hover:underline sm:inline"
          >
            Organizations
          </button>
          <span class="hidden text-gh-muted/60 sm:inline" aria-hidden="true">/</span>
          <button
            type="button"
            onclick={() => onNavigate(`/orgs/${encodeURIComponent(route.org)}`)}
            class="truncate font-semibold text-gh-fg hover:underline"
          >
            {route.org}
          </button>
        {:else if route.kind === 'people'}
          <span class="truncate font-semibold text-gh-fg">People</span>
        {:else if route.kind === 'profile'}
          <button
            type="button"
            onclick={() => onNavigate('/people')}
            class="hidden truncate text-gh-muted hover:text-gh-fg hover:underline sm:inline"
          >
            People
          </button>
          <span class="hidden text-gh-muted/60 sm:inline" aria-hidden="true">/</span>
          <span class="truncate font-mono font-semibold text-gh-fg">@{route.username}</span>
        {:else if route.kind === 'agents'}
          <span class="truncate font-semibold text-gh-fg">Agent Mission Control</span>
        {:else if route.kind === 'notifications'}
          <span class="truncate font-semibold text-gh-fg">Notifications</span>
        {:else if route.kind === 'settings'}
          <span class="truncate font-semibold text-gh-fg">Settings</span>
        {:else if route.kind === 'audit'}
          <span class="truncate font-semibold text-gh-fg">Global Audit Ledger</span>
        {:else if route.kind === 'repo'}
          <button
            type="button"
            onclick={() => onNavigate(ownerLinkForRepo(route.owner))}
            class="truncate text-gh-fg hover:text-gh-accent hover:underline"
          >
            {route.owner}
          </button>
          <span class="select-none text-gh-muted/60" aria-hidden="true">/</span>
          <button
            type="button"
            data-testid="header-repo-link"
            onclick={() =>
              onNavigate(`/${encodeURIComponent(route.owner)}/${encodeURIComponent(route.repo)}`)}
            class="truncate font-semibold text-gh-fg hover:text-gh-accent hover:underline"
          >
            {route.repo}
          </button>
          {#if activeRepo}
            <span class="gh-pill hidden md:inline-flex" title="Repository visibility">
              <Icons name={activeRepo.visibility === 'public' ? 'globe' : 'lock'} size={11} />
              <span>{activeRepo.visibility}</span>
            </span>
            {#if activeRepo.is_archived}
              <span class="gh-pill gh-pill-attention hidden lg:inline-flex">Archived</span>
            {/if}
          {/if}
        {/if}
      </nav>
    </div>

    <!-- Right Cluster: Command Palette + Mission Control + Quick Create + Notifications + Health + Theme + User -->
    <div class="flex shrink-0 items-center gap-1.5 sm:gap-2">
      <!-- Search Pill (Type / or Cmd/Ctrl+K) -->
      <button
        type="button"
        data-testid="command-palette-trigger"
        onclick={() => {
          closeMenus();
          onOpenPalette();
        }}
        title="Search repositories, code, stacks, intents, orgs, and people (/ or ⌘K)"
        class="inline-flex h-8 items-center gap-2 rounded-md border border-gh-border bg-gh-canvas px-2.5 text-xs text-gh-muted transition-colors hover:border-gh-fg/40 hover:text-gh-fg sm:w-52 md:w-64 lg:w-72"
      >
        <Icons name="search" size={14} class="text-gh-muted" />
        <span class="hidden flex-1 truncate text-left sm:inline">
          Type <kbd class="gh-kbd mx-0.5">/</kbd> to search
        </span>
        <kbd class="gh-kbd hidden md:inline-flex">⌘K</kbd>
      </button>

      <!-- Agent Mission Control Quick Link with live HITL + Taint badges -->
      <button
        type="button"
        data-testid="header-agents-btn"
        onclick={() => {
          closeMenus();
          onNavigate('/agents');
        }}
        title="Coding Agent Mission Control"
        class="inline-flex h-8 items-center gap-1.5 rounded-md border px-2 text-xs font-medium transition-colors {route.kind === 'agents'
          ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
          : 'border-gh-border bg-gh-canvas text-gh-fg hover:bg-gh-subtle'}"
      >
        <Icons name="bot" size={14} class={route.kind === 'agents' ? 'text-gh-accent' : 'text-gh-muted'} />
        <span class="hidden xl:inline">Agents</span>
        {#if pendingHitlCount > 0}
          <span
            data-testid="header-hitl-badge"
            title="Pending HITL approvals (Plan Gate + Review)"
            class="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-gh-accent-emphasis px-1 font-mono text-[10px] font-bold text-gh-on-emphasis"
          >
            {pendingHitlCount}
          </span>
        {/if}
        {#if taintedCount > 0}
          <span
            data-testid="header-tainted-badge"
            title="Tainted agent capability tokens requiring review"
            class="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-gh-attention-emphasis px-1 font-mono text-[10px] font-bold text-gh-on-emphasis"
          >
            {taintedCount}
          </span>
        {/if}
      </button>

      <!-- + Quick Create Popover -->
      <div class="relative">
        <button
          type="button"
          data-testid="quick-create-btn"
          aria-label="Create new…"
          aria-expanded={openMenu === 'create'}
          onclick={() => toggleMenu('create')}
          class="inline-flex h-8 items-center gap-1 rounded-md border border-gh-border bg-gh-canvas px-2 text-xs text-gh-muted transition-colors hover:bg-gh-subtle hover:text-gh-fg"
        >
          <Icons name="plus" size={14} />
          <Icons name="chevron-down" size={11} />
        </button>

        {#if openMenu === 'create'}
          <div class="gh-dropdown w-56" data-testid="quick-create-menu" role="menu">
            <div class="border-b border-gh-border-muted bg-gh-subtle px-3 py-1.5 text-[11px] font-semibold text-gh-muted">
              Quick Actions
            </div>
            <div class="py-1">
              <button
                type="button"
                role="menuitem"
                data-testid="quick-create-repo"
                onclick={() => {
                  closeMenus();
                  onOpenNewRepo(route.kind === 'org' ? route.org : undefined);
                }}
                class="gh-dropdown-item"
              >
                <Icons name="repo" size={14} class="text-gh-muted" />
                <span>New repository</span>
              </button>
              <button
                type="button"
                role="menuitem"
                data-testid="quick-create-org"
                onclick={() => {
                  closeMenus();
                  onNavigate('/orgs');
                }}
                class="gh-dropdown-item"
              >
                <Icons name="org" size={14} class="text-gh-muted" />
                <span>New organization</span>
              </button>
              <div class="my-1 border-t border-gh-border-muted"></div>
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  closeMenus();
                  onNavigate('/agents');
                }}
                class="gh-dropdown-item"
              >
                <Icons name="bot" size={14} class="text-gh-muted" />
                <span>Agent Mission Control</span>
              </button>
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  closeMenus();
                  onNavigate('/agents/connect');
                }}
                class="gh-dropdown-item"
              >
                <Icons name="terminal" size={14} class="text-gh-muted" />
                <span>Connect Coding Agent</span>
              </button>
            </div>
          </div>
        {/if}
      </div>

      <!-- Notifications Bell + Dropdown -->
      <div class="relative">
        <button
          type="button"
          data-testid="notifications-btn"
          aria-label="Notifications"
          aria-expanded={openMenu === 'notifications'}
          onclick={() => toggleMenu('notifications')}
          class="inline-flex h-8 items-center gap-1.5 rounded-md border border-gh-border bg-gh-canvas px-2 text-xs text-gh-muted transition-colors hover:bg-gh-subtle hover:text-gh-fg"
        >
          <Icons name="bell" size={14} class={unreadCount > 0 ? 'text-gh-accent' : 'text-gh-muted'} />
          {#if unreadCount > 0}
            <span
              data-testid="notifications-unread-badge"
              class="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-gh-accent-emphasis px-1 font-mono text-[10px] font-bold text-gh-on-emphasis"
            >
              {unreadCount > 99 ? '99+' : unreadCount}
            </span>
          {/if}
          {#if sseConnected}
            <span title="Live SSE connected" class="h-1.5 w-1.5 rounded-full bg-gh-success-emphasis"></span>
          {/if}
        </button>

        {#if openMenu === 'notifications'}
          <div class="gh-dropdown w-80 sm:w-96" data-testid="notifications-drawer">
            <div class="gh-box-header flex items-center justify-between gap-2 px-3 py-2 text-xs">
              <div class="flex items-center gap-2 font-semibold text-gh-fg">
                <Icons name="inbox" size={13} />
                <span>Notifications</span>
                <span class="gh-counter">{unreadCount}</span>
              </div>
              <div class="flex items-center gap-2">
                {#if unreadCount > 0}
                  <button
                    type="button"
                    data-testid="notifications-mark-all-btn"
                    onclick={() => void onMarkAllNotificationsRead()}
                    class="text-[11px] font-medium text-gh-accent hover:underline"
                  >
                    Mark all read
                  </button>
                {/if}
                <button
                  type="button"
                  onclick={closeMenus}
                  aria-label="Close notifications"
                  class="text-gh-muted hover:text-gh-fg"
                >
                  <Icons name="x" size={13} />
                </button>
              </div>
            </div>

            <div class="max-h-80 divide-y divide-gh-border-muted overflow-y-auto text-xs">
              {#if notifications.length === 0}
                <div class="p-6 text-center text-gh-muted">All caught up — no notifications.</div>
              {:else}
                {#each notifications.slice(0, 12) as n (n.notification_id)}
                  <div
                    class="p-3 transition-colors hover:bg-gh-subtle/70 {n.is_read
                      ? 'opacity-70'
                      : 'bg-gh-accent-subtle/25'}"
                  >
                    <div class="flex items-start justify-between gap-2">
                      <button
                        type="button"
                        onclick={() => {
                          onJumpNotification(n);
                          closeMenus();
                        }}
                        class="min-w-0 flex-1 text-left"
                      >
                        <div class="flex items-center gap-1.5">
                          {#if !n.is_read}
                            <span class="h-2 w-2 shrink-0 rounded-full bg-gh-accent-emphasis"></span>
                          {/if}
                          <span class="truncate font-semibold text-gh-fg">{n.title}</span>
                        </div>
                        {#if n.body}
                          <p class="mt-0.5 line-clamp-2 text-[11px] text-gh-muted">{n.body}</p>
                        {/if}
                        <div class="mt-1 font-mono text-[10px] text-gh-muted">
                          {n.target_type} · {formatUTC(n.created_at)}
                        </div>
                      </button>
                      {#if !n.is_read}
                        <button
                          type="button"
                          title="Mark as read"
                          aria-label="Mark notification as read"
                          onclick={() => void onMarkNotificationRead(n.notification_id)}
                          class="gh-btn shrink-0 px-1.5 py-0.5 text-[10px]"
                        >
                          <Icons name="check" size={11} />
                        </button>
                      {/if}
                    </div>
                  </div>
                {/each}
              {/if}
            </div>

            <div class="border-t border-gh-border-muted bg-gh-subtle px-3 py-2 text-center">
              <button
                type="button"
                onclick={() => {
                  closeMenus();
                  onNavigate('/notifications');
                }}
                class="text-xs font-medium text-gh-accent hover:underline"
              >
                View all notifications
              </button>
            </div>
          </div>
        {/if}
      </div>

      <!-- Compact API Health Status Button -->
      <button
        type="button"
        data-testid="healthz-badge"
        onclick={onRefreshHealthz}
        title={health
          ? `API ${health.status} · wal:${health.sqlite_wal ?? '?'} · jj:${health.jj_version ?? '?'} · git:${health.git_version ?? '?'}`
          : healthError || 'Checking API health…'}
        aria-label="API health status"
        class="hidden h-8 items-center gap-1.5 rounded-md border px-2 text-[11px] font-medium transition-colors lg:inline-flex {health &&
        health.status === 'ok'
          ? 'border-gh-border bg-gh-canvas text-gh-muted hover:bg-gh-subtle hover:text-gh-fg'
          : 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger'}"
      >
        <span
          class="h-2 w-2 rounded-full {health && health.status === 'ok'
            ? 'bg-gh-success-emphasis'
            : 'bg-gh-danger-emphasis'}"
        ></span>
        <span>{health ? (health.status === 'ok' ? 'OK' : health.status) : healthError ? 'Offline' : '…'}</span>
      </button>

      <!-- Refresh Button -->
      <button
        type="button"
        data-testid="refresh-all-btn"
        onclick={onRefreshAll}
        title="Refresh data"
        aria-label="Refresh workspace data"
        class="hidden h-8 w-8 items-center justify-center rounded-md border border-gh-border bg-gh-canvas text-gh-muted transition-colors hover:bg-gh-subtle hover:text-gh-fg sm:inline-flex"
      >
        <Icons name="sync" size={14} />
      </button>

      <!-- Light / Dark Theme Toggle -->
      <button
        type="button"
        data-testid="theme-toggle"
        onclick={onToggleTheme}
        title="Switch between GitHub Light and Dark themes"
        aria-label="Toggle color theme"
        class="inline-flex h-8 w-8 items-center justify-center rounded-md border border-gh-border bg-gh-canvas text-gh-muted transition-colors hover:bg-gh-subtle hover:text-gh-fg"
      >
        <Icons name={theme === 'dark' ? 'sun' : 'moon'} size={14} />
      </button>

      <!-- User Avatar Dropdown OR Sign In Trigger -->
      {#if currentUser}
        <div class="relative">
          <button
            type="button"
            data-testid="user-menu-btn"
            aria-label="Account menu for {currentUser.username}"
            aria-expanded={openMenu === 'user'}
            onclick={() => toggleMenu('user')}
            class="inline-flex h-8 items-center gap-1.5 rounded-full border border-gh-border bg-gh-canvas pl-1 pr-2 transition-colors hover:bg-gh-subtle"
          >
            <span class="gh-avatar gh-avatar-sm">{userInitials(currentUser)}</span>
            <span
              data-testid="session-user-badge"
              class="hidden max-w-[100px] truncate font-mono text-xs font-semibold text-gh-fg md:inline"
            >
              @{currentUser.username}
            </span>
            <Icons name="chevron-down" size={11} class="text-gh-muted" />
          </button>

          {#if openMenu === 'user'}
            <div class="gh-dropdown w-60" data-testid="user-menu-dropdown" role="menu">
              <div class="border-b border-gh-border-muted bg-gh-subtle px-3 py-2.5 text-xs">
                <div class="truncate font-semibold text-gh-fg">
                  {currentUser.display_name || currentUser.username}
                </div>
                <div class="mt-0.5 flex items-center gap-1.5 font-mono text-[11px] text-gh-muted">
                  <span>@{currentUser.username}</span>
                  <span class="gh-pill uppercase">{currentUser.role}</span>
                </div>
                <div class="mt-1 font-mono text-[10px] text-gh-muted" data-testid="pat-status">
                  Auth: {authMethod || 'session'} · PAT: {maskPat(patValue)}
                </div>
              </div>

              <div class="py-1">
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    closeMenus();
                    onNavigate(`/people/${encodeURIComponent(currentUser.username)}`);
                  }}
                  class="gh-dropdown-item"
                >
                  <Icons name="user" size={14} class="text-gh-muted" />
                  <span>Your profile</span>
                </button>
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    closeMenus();
                    onNavigate(`/repositories?owner=${encodeURIComponent(currentUser.username)}`);
                  }}
                  class="gh-dropdown-item"
                >
                  <Icons name="repo" size={14} class="text-gh-muted" />
                  <span>Your repositories</span>
                </button>
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    closeMenus();
                    onNavigate('/orgs');
                  }}
                  class="gh-dropdown-item"
                >
                  <Icons name="org" size={14} class="text-gh-muted" />
                  <span>Your organizations</span>
                </button>
                <div class="my-1 border-t border-gh-border-muted"></div>
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    closeMenus();
                    onNavigate('/settings');
                  }}
                  class="gh-dropdown-item"
                >
                  <Icons name="sliders" size={14} class="text-gh-muted" />
                  <span>Account settings</span>
                </button>
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    closeMenus();
                    onNavigate('/settings/ssh');
                  }}
                  class="gh-dropdown-item"
                >
                  <Icons name="key" size={14} class="text-gh-muted" />
                  <span>SSH keys</span>
                </button>
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    closeMenus();
                    onNavigate('/settings/tokens');
                  }}
                  class="gh-dropdown-item"
                >
                  <Icons name="lock" size={14} class="text-gh-muted" />
                  <span>Personal access tokens</span>
                </button>
                <button
                  type="button"
                  role="menuitem"
                  data-testid="pat-toggle-btn"
                  onclick={() => {
                    closeMenus();
                    onOpenAuth();
                  }}
                  class="gh-dropdown-item"
                >
                  <Icons name="terminal" size={14} class="text-gh-muted" />
                  <span>Switch Session / Configure PAT</span>
                </button>
                <div class="my-1 border-t border-gh-border-muted"></div>
                <button
                  type="button"
                  role="menuitem"
                  data-testid="logout-btn"
                  onclick={() => {
                    closeMenus();
                    void onLogout();
                  }}
                  class="gh-dropdown-item text-gh-danger"
                >
                  <Icons name="log-out" size={14} />
                  <span>Sign out</span>
                </button>
              </div>
            </div>
          {/if}
        </div>
      {:else}
        <button
          type="button"
          data-testid="pat-toggle-btn"
          onclick={() => {
            closeMenus();
            onOpenAuth();
          }}
          class="gh-btn-primary h-8"
        >
          <Icons name="log-in" size={13} />
          <span>Sign in</span>
        </button>
      {/if}
    </div>
  </div>
</header>
