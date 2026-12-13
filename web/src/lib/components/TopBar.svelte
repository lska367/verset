<script lang="ts">
  import type { HealthzResponse, Notification, Repository, User } from '../types';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  export type ActiveTab = 'code' | 'stacks' | 'intents' | 'releases' | 'settings' | 'audit';

  interface TabCounts {
    stacks: number;
    intents: number;
    releases: number;
    tokens: number;
    audit: number;
  }

  interface Props {
    activeTab: ActiveTab;
    onTabChange: (tab: ActiveTab) => void;
    repositories: Repository[];
    selectedRepo: Repository | null;
    selectedRepoSlug: string;
    onSelectRepo: (slug: string) => void;
    onRefreshAll: () => void;
    currentUser: User | null;
    authMethod: string;
    patValue: string;
    onLogin: (username: string, password: string) => Promise<void>;
    onLogout: () => Promise<void>;
    onSavePat: (val: string) => void;
    onClearPat: () => void;
    notifications: Notification[];
    unreadCount: number;
    sseConnected: boolean;
    onMarkNotificationRead: (notificationId: string) => Promise<void>;
    onMarkAllNotificationsRead: () => Promise<void>;
    onJumpNotification: (n: Notification) => void;
    healthz: HealthzResponse | null;
    healthzError: string | null;
    onRefreshHealthz: () => void;
    theme: 'dark' | 'light';
    onToggleTheme: () => void;
    counts?: TabCounts;
  }

  let {
    activeTab,
    onTabChange,
    repositories,
    selectedRepo,
    selectedRepoSlug,
    onSelectRepo,
    onRefreshAll,
    currentUser,
    authMethod,
    patValue,
    onLogin,
    onLogout,
    onSavePat,
    onClearPat,
    notifications,
    unreadCount,
    sseConnected,
    onMarkNotificationRead,
    onMarkAllNotificationsRead,
    onJumpNotification,
    healthz,
    healthzError,
    onRefreshHealthz,
    theme,
    onToggleTheme,
    counts = { stacks: 0, intents: 0, releases: 0, tokens: 0, audit: 0 }
  }: Props = $props();

  let authPanelOpen = $state(false);
  let notifOpen = $state(false);

  // Login form state
  let loginUsername = $state('');
  let loginPassword = $state('');
  let loggingIn = $state(false);
  let loginError = $state<string | null>(null);

  // PAT form state
  let patDraft = $state('');

  $effect(() => {
    patDraft = patValue;
  });

  async function handleLoginSubmit(e: SubmitEvent) {
    e.preventDefault();
    if (!loginUsername.trim() || !loginPassword) return;
    loggingIn = true;
    loginError = null;
    try {
      await onLogin(loginUsername.trim(), loginPassword);
      loginPassword = '';
      authPanelOpen = false;
    } catch (err) {
      loginError = err instanceof Error ? err.message : 'Login failed';
    } finally {
      loggingIn = false;
    }
  }

  function handlePatSubmit(e: SubmitEvent) {
    e.preventDefault();
    onSavePat(patDraft.trim());
    authPanelOpen = false;
  }

  function handleClearPat() {
    patDraft = '';
    onClearPat();
  }

  function maskPat(token: string): string {
    if (!token) return 'Not set';
    if (token.length <= 12) return `${token.slice(0, 4)}…`;
    return `${token.slice(0, 8)}…${token.slice(-4)}`;
  }

  const tabs: Array<{ id: ActiveTab; label: string; icon: IconName; testid: string; countKey?: keyof TabCounts }> = [
    { id: 'code', label: 'Code', icon: 'code', testid: 'nav-tab-code' },
    { id: 'stacks', label: 'Change Stacks', icon: 'git-pull-request', testid: 'nav-tab-stacks', countKey: 'stacks' },
    { id: 'intents', label: 'Intents & Plan Gate', icon: 'checklist', testid: 'nav-tab-intents', countKey: 'intents' },
    { id: 'releases', label: 'Releases & Tags', icon: 'package', testid: 'nav-tab-releases', countKey: 'releases' },
    { id: 'settings', label: 'Settings & Access', icon: 'sliders', testid: 'nav-tab-repos', countKey: 'tokens' },
    { id: 'audit', label: 'Audit Ledger', icon: 'shield-check', testid: 'nav-tab-audit', countKey: 'audit' }
  ];
</script>

<header class="sticky top-0 z-30 border-b border-gh-border bg-gh-inset">
  <!-- Row 1: GitHub-style Global Utility Bar -->
  <div class="mx-auto flex min-h-[56px] max-w-[1440px] flex-wrap items-center justify-between gap-3 px-4 py-2 sm:px-6">
    <!-- Brand Mark + Repository Breadcrumb Switcher -->
    <div class="flex min-w-0 flex-wrap items-center gap-2.5">
      <button
        type="button"
        data-testid="verset-brand"
        onclick={() => onTabChange('stacks')}
        class="flex items-center gap-2 rounded-md py-1 pr-1 text-left text-gh-fg transition-colors hover:opacity-85"
      >
        <span class="flex h-8 w-8 items-center justify-center rounded-full border border-gh-border bg-gh-canvas text-gh-fg">
          <Icons name="verset" size={18} />
        </span>
        <span class="text-sm font-semibold tracking-tight text-gh-fg">Verset</span>
      </button>

      <span class="select-none text-gh-muted/60" aria-hidden="true">/</span>

      <!-- Repo Breadcrumb Dropdown -->
      <div class="flex items-center gap-2">
        <div class="relative flex items-center">
          <Icons name="repo" size={15} class="pointer-events-none absolute left-2.5 text-gh-muted" />
          <label for="repo-selector" class="sr-only">Repository</label>
          <select
            id="repo-selector"
            data-testid="repo-selector"
            value={selectedRepoSlug}
            onchange={(e) => onSelectRepo((e.currentTarget as HTMLSelectElement).value)}
            class="gh-input min-w-[170px] cursor-pointer appearance-none bg-gh-canvas pl-8 pr-7 font-mono text-xs font-semibold text-gh-fg hover:bg-gh-subtle"
          >
            {#if repositories.length === 0}
              <option value="">No repositories</option>
            {:else}
              {#each repositories as repo (repo.id)}
                {@const slug = `${repo.owner_slug}/${repo.name}`}
                <option value={slug}>{slug}</option>
              {/each}
            {/if}
          </select>
          <Icons name="chevron-down" size={13} class="pointer-events-none absolute right-2 text-gh-muted" />
        </div>

        {#if selectedRepo}
          <span
            class="gh-label hidden border-gh-border bg-gh-canvas text-gh-muted sm:inline-flex"
            title="Repository visibility"
          >
            <Icons name={selectedRepo.visibility === 'public' ? 'globe' : 'lock'} size={12} />
            {selectedRepo.visibility}
          </span>
          {#if selectedRepo.is_archived}
            <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
              Archived
            </span>
          {/if}
          <span
            class="hidden items-center gap-1 rounded border border-gh-border bg-gh-canvas px-1.5 py-0.5 font-mono text-[11px] text-gh-muted xl:inline-flex"
            title="Default trunk branch"
          >
            <Icons name="git-branch" size={12} />
            {selectedRepo.default_branch}
          </span>
        {/if}
      </div>
    </div>

    <!-- Right Control Cluster: Healthz + Notifications + Session/Auth + Refresh + Theme -->
    <div class="flex flex-wrap items-center gap-2">
      <!-- /api/v1/healthz indicator -->
      <button
        type="button"
        data-testid="healthz-badge"
        onclick={onRefreshHealthz}
        title="Click to re-check /api/v1/healthz"
        class="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium transition-colors {healthz && healthz.status === 'ok'
          ? 'border-gh-border bg-gh-canvas text-gh-fg hover:bg-gh-subtle'
          : 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger'}"
      >
        <span
          class="h-2 w-2 rounded-full {healthz && healthz.status === 'ok'
            ? 'bg-gh-success-emphasis'
            : 'bg-gh-danger-emphasis'}"
        ></span>
        {#if healthz}
          <span>API {healthz.status}</span>
          <span class="hidden font-mono text-[11px] text-gh-muted xl:inline">
            wal:{healthz.sqlite_wal ?? '?'} · jj:{healthz.jj_version ?? '?'}
          </span>
        {:else}
          <span>{healthzError ? 'API offline' : 'Checking…'}</span>
        {/if}
      </button>

      <!-- Notifications Bell & Popover -->
      <div class="relative">
        <button
          type="button"
          data-testid="notifications-btn"
          aria-label="Notifications"
          onclick={() => {
            notifOpen = !notifOpen;
            if (notifOpen) authPanelOpen = false;
          }}
          class="gh-btn relative px-2.5"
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
            <span title="Real-time SSE connected" class="h-1.5 w-1.5 rounded-full bg-gh-success-emphasis"></span>
          {/if}
        </button>

        {#if notifOpen}
          <div
            data-testid="notifications-drawer"
            class="gh-box absolute right-0 mt-2 w-80 overflow-hidden sm:w-96"
          >
            <div class="gh-box-header flex items-center justify-between gap-2 px-3 py-2 text-xs">
              <div class="flex items-center gap-2 font-semibold text-gh-fg">
                <Icons name="bell" size={13} />
                <span>Notifications</span>
                <span class="gh-counter">{unreadCount}</span>
              </div>
              <div class="flex items-center gap-1.5">
                {#if unreadCount > 0}
                  <button
                    type="button"
                    data-testid="notifications-mark-all-btn"
                    onclick={() => onMarkAllNotificationsRead()}
                    class="text-[11px] font-medium text-gh-accent hover:underline"
                  >
                    Mark all read
                  </button>
                {/if}
                <button type="button" onclick={() => (notifOpen = false)} aria-label="Close notifications" class="text-gh-muted hover:text-gh-fg">
                  <Icons name="x" size={13} />
                </button>
              </div>
            </div>

            <div class="max-h-80 divide-y divide-gh-border-muted overflow-y-auto text-xs">
              {#if notifications.length === 0}
                <div class="p-6 text-center text-gh-muted">No notifications yet.</div>
              {:else}
                {#each notifications as n (n.notification_id)}
                  <div class="p-3 transition-colors hover:bg-gh-subtle/70 {n.is_read ? 'opacity-70' : 'bg-gh-accent-subtle/25'}">
                    <div class="flex items-start justify-between gap-2">
                      <button
                        type="button"
                        onclick={() => {
                          onJumpNotification(n);
                          notifOpen = false;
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
                          onclick={() => onMarkNotificationRead(n.notification_id)}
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
          </div>
        {/if}
      </div>

      <!-- Current User / Session / PAT Status -->
      <div class="flex items-center gap-1.5">
        {#if currentUser}
          <span
            data-testid="session-user-badge"
            class="hidden items-center gap-1.5 rounded-md border border-gh-success-border bg-gh-success-subtle px-2 py-1 text-[11px] font-medium text-gh-success md:inline-flex"
          >
            <span class="font-mono font-semibold">@{currentUser.username}</span>
            <span class="rounded border border-gh-success-border/60 bg-gh-canvas px-1 py-0 text-[10px] uppercase text-gh-fg">
              {currentUser.role}
            </span>
          </span>
        {/if}
        {#if patValue || !currentUser}
          <span
            data-testid="pat-status"
            class="hidden items-center gap-1 rounded-md border px-2 py-1 font-mono text-[11px] md:inline-flex {patValue
              ? 'border-gh-success-border bg-gh-success-subtle text-gh-success'
              : 'border-gh-attention-border bg-gh-attention-subtle text-gh-attention'}"
          >
            <Icons name="key" size={12} />
            PAT: {maskPat(patValue)}
          </span>
        {/if}

        <button
          type="button"
          data-testid="pat-toggle-btn"
          onclick={() => {
            authPanelOpen = !authPanelOpen;
            if (authPanelOpen) notifOpen = false;
          }}
          class="gh-btn"
        >
          <Icons name={currentUser ? 'key' : 'log-in'} size={13} class="text-gh-muted" />
          <span>{authPanelOpen ? 'Close Auth' : currentUser ? 'Auth' : 'Sign In'}</span>
        </button>

        {#if currentUser}
          <button
            type="button"
            data-testid="logout-btn"
            onclick={() => onLogout()}
            title="Sign out ({authMethod})"
            class="gh-btn px-2"
          >
            <Icons name="log-out" size={13} class="text-gh-muted" />
            <span class="hidden sm:inline">Sign Out</span>
          </button>
        {/if}
      </div>

      <button
        type="button"
        data-testid="refresh-all-btn"
        onclick={onRefreshAll}
        title="Refresh workspace data"
        aria-label="Refresh workspace data"
        class="gh-btn px-2"
      >
        <Icons name="sync" size={14} class="text-gh-muted" />
        <span class="hidden sm:inline">Refresh</span>
      </button>

      <button
        type="button"
        data-testid="theme-toggle"
        onclick={onToggleTheme}
        title="Switch between GitHub Light and Dark themes"
        aria-label="Toggle color theme"
        class="gh-btn px-2.5"
      >
        <Icons name={theme === 'dark' ? 'sun' : 'moon'} size={14} class="text-gh-muted" />
        <span>{theme === 'dark' ? 'Light' : 'Dark'}</span>
      </button>
    </div>
  </div>

  <!-- Collapsible Dual-Mode Auth Drawer: Cookie Session Login + Human PAT (vsp_) -->
  {#if authPanelOpen}
    <div class="border-t border-gh-border bg-gh-subtle" data-testid="pat-config-panel">
      <div class="mx-auto grid max-w-[1440px] grid-cols-1 gap-4 px-4 py-3.5 sm:px-6 lg:grid-cols-2">
        <!-- Mode A: Username + Password Cookie Session Login -->
        <form
          onsubmit={handleLoginSubmit}
          data-testid="session-login-form"
          class="gh-box space-y-2.5 p-3 text-xs"
        >
          <div class="flex items-center justify-between">
            <span class="flex items-center gap-1.5 font-semibold text-gh-fg">
              <Icons name="log-in" size={13} class="text-gh-accent" />
              <span>Sign In with Password (HttpOnly Cookie + CSRF)</span>
            </span>
            {#if currentUser}
              <span class="gh-label border {statusBadgeClasses('active')}">
                @{currentUser.username} ({authMethod})
              </span>
            {/if}
          </div>
          {#if loginError}
            <div class="rounded border border-gh-danger-border bg-gh-danger-subtle px-2.5 py-1.5 text-gh-danger">
              {loginError}
            </div>
          {/if}
          <div class="flex flex-wrap items-center gap-2">
            <input
              type="text"
              required
              bind:value={loginUsername}
              data-testid="login-username-input"
              placeholder="Username"
              autocomplete="username"
              class="gh-input min-w-[130px] flex-1"
            />
            <input
              type="password"
              required
              bind:value={loginPassword}
              data-testid="login-password-input"
              placeholder="Password"
              autocomplete="current-password"
              class="gh-input min-w-[150px] flex-1"
            />
            <button type="submit" disabled={loggingIn} data-testid="login-submit-btn" class="gh-btn-primary">
              {loggingIn ? 'Signing in…' : 'Sign In'}
            </button>
          </div>
        </form>

        <!-- Mode B: Human PAT (vsp_...) -->
        <form onsubmit={handlePatSubmit} class="gh-box space-y-2.5 p-3 text-xs">
          <div class="flex items-center justify-between">
            <label for="pat-input" class="flex items-center gap-1.5 font-semibold text-gh-fg">
              <Icons name="key" size={13} class="text-gh-muted" />
              <span>Human PAT (<code class="font-mono text-gh-accent">vsp_…</code>, sessionStorage)</span>
            </label>
            <span class="font-mono text-[11px] text-gh-muted">{maskPat(patValue)}</span>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <input
              id="pat-input"
              data-testid="pat-input"
              type="password"
              bind:value={patDraft}
              placeholder="vsp_..."
              autocomplete="off"
              class="gh-input min-w-[200px] flex-1 font-mono"
            />
            <button type="submit" data-testid="pat-save-btn" class="gh-btn-primary">
              Save PAT
            </button>
            <button type="button" data-testid="pat-clear-btn" onclick={handleClearPat} class="gh-btn">
              Clear
            </button>
          </div>
        </form>
      </div>
    </div>
  {/if}

  <!-- Row 2: GitHub Repository Underline Navigation (6 Tabs) -->
  <nav class="mx-auto flex max-w-[1440px] items-center gap-1 overflow-x-auto px-4 sm:px-6" aria-label="Workspace navigation">
    {#each tabs as tab (tab.id)}
      {@const isActive = activeTab === tab.id}
      {@const count = tab.countKey ? (counts[tab.countKey] ?? 0) : 0}
      <button
        type="button"
        data-testid={tab.testid}
        onclick={() => onTabChange(tab.id)}
        aria-current={isActive ? 'page' : undefined}
        class="relative flex shrink-0 items-center gap-2 border-b-2 px-3 py-2.5 text-xs transition-colors {isActive
          ? 'border-gh-tab-indicator font-semibold text-gh-fg'
          : 'border-transparent font-medium text-gh-muted hover:border-gh-border hover:text-gh-fg'}"
      >
        <Icons name={tab.icon} size={15} class={isActive ? 'text-gh-fg' : 'text-gh-muted'} />
        <span>{tab.label}</span>
        {#if count > 0}
          <span class="gh-counter">{count}</span>
        {/if}
      </button>
    {/each}
  </nav>
</header>
