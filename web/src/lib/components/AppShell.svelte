<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import type {
    AgentIdentity,
    AuditEvent,
    HealthzResponse,
    MissionControlSummary,
    Notification,
    OrgSummary,
    RepoSummary,
    SSEEvent,
    User
  } from '../types';
  import * as api from '../api';
  import {
    NAVIGATE_EVENT,
    navigate,
    parseRoute,
    repoTabPath,
    type AppRoute
  } from '../router';
  import { formatUTC, shortID, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';
  import AppHeader from './AppHeader.svelte';
  import GlobalNavDrawer from './GlobalNavDrawer.svelte';
  import CommandPalette from './CommandPalette.svelte';
  import HomeDashboardPage from './HomeDashboardPage.svelte';
  import RepositoriesPage from './RepositoriesPage.svelte';
  import GlobalSearchPage from './GlobalSearchPage.svelte';
  import OrganizationsPage from './OrganizationsPage.svelte';
  import OrgDetailPage from './OrgDetailPage.svelte';
  import PeoplePage from './PeoplePage.svelte';
  import UserProfilePage from './UserProfilePage.svelte';
  import AgentMissionControlPage from './AgentMissionControlPage.svelte';
  import NotificationsPage from './NotificationsPage.svelte';
  import AccountSettingsPage from './AccountSettingsPage.svelte';
  import RepoWorkspace from './RepoWorkspace.svelte';

  let route = $state<AppRoute>({ kind: 'home' });
  let theme = $state<'dark' | 'light'>('light');

  // Auth / Session state
  let currentUser = $state<User | null>(null);
  let authMethod = $state<string>('');
  let patValue = $state('');

  // Global Platform Data
  let health = $state<HealthzResponse | null>(null);
  let healthError = $state<string | null>(null);
  let repos = $state<RepoSummary[]>([]);
  let orgs = $state<OrgSummary[]>([]);
  let agents = $state<AgentIdentity[]>([]);
  let missionSummary = $state<MissionControlSummary | null>(null);
  let notifications = $state<Notification[]>([]);
  let unreadCount = $state(0);

  // SSE Real-time state
  let sseConnected = $state(false);
  let sseTick = $state(0);
  let activeEventSource: EventSource | null = null;
  let sseReconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let sseBackoffMs = 2000;
  let mounted = false;

  // Overlays & Modals
  let drawerOpen = $state(false);
  let paletteOpen = $state(false);
  let authModalOpen = $state(false);
  let newRepoModalOpen = $state(false);

  // Banner feedback
  let banner = $state<{ kind: 'success' | 'error'; message: string } | null>(null);

  // Auth Modal form state
  let loginUsername = $state('');
  let loginPassword = $state('');
  let loggingIn = $state(false);
  let loginError = $state<string | null>(null);
  let patDraft = $state('');

  // New Repository Modal state
  let newRepoOwnerType = $state<'personal' | 'org'>('personal');
  let newRepoOrgSlug = $state('');
  let newRepoName = $state('');
  let newRepoDesc = $state('');
  let newRepoVisibility = $state<'private' | 'internal' | 'public'>('private');
  let newRepoBranch = $state('main');
  let creatingRepo = $state(false);
  let createRepoError = $state<string | null>(null);

  // Global Audit Page (/audit) state
  let globalAuditEvents = $state<AuditEvent[]>([]);
  let globalAuditCursor = $state<string | null>(null);
  let globalAuditLoading = $state(false);
  let globalAuditSeverity = $state('');
  let globalAuditEventType = $state('');
  let globalAuditSince = $state('');
  let globalAuditUntil = $state('');

  const activeRepo = $derived.by<RepoSummary | null>(() => {
    const current = route;
    if (current.kind !== 'repo') return null;
    return repos.find((r) => r.owner_slug === current.owner && r.name === current.repo) ?? null;
  });

  const manageableOrgs = $derived(
    orgs.filter(
      (o) =>
        currentUser?.role === 'admin' || o.my_role === 'owner' || o.my_role === 'maintainer'
    )
  );

  function notify(kind: 'success' | 'error', message: string) {
    banner = { kind, message };
  }

  function applyTheme(next: 'dark' | 'light') {
    theme = next;
    api.setStoredTheme(next);
    if (typeof document !== 'undefined') {
      document.documentElement.classList.toggle('dark', next === 'dark');
    }
  }

  function toggleTheme() {
    applyTheme(theme === 'dark' ? 'light' : 'dark');
  }

  function handleNavigate(path: string, replace = false) {
    navigate(path, replace);
  }

  function openNewRepoModal(orgSlug?: string) {
    if (!currentUser) {
      authModalOpen = true;
      notify('error', 'Sign in to create a repository.');
      return;
    }
    createRepoError = null;
    newRepoName = '';
    newRepoDesc = '';
    newRepoVisibility = 'private';
    newRepoBranch = 'main';
    if (orgSlug && manageableOrgs.some((o) => o.slug === orgSlug)) {
      newRepoOwnerType = 'org';
      newRepoOrgSlug = orgSlug;
    } else {
      newRepoOwnerType = 'personal';
      newRepoOrgSlug = manageableOrgs[0]?.slug ?? '';
    }
    newRepoModalOpen = true;
  }

  function openAuthModal() {
    patDraft = patValue;
    loginError = null;
    authModalOpen = true;
  }

  // --- Data Loaders ---

  async function refreshSession() {
    try {
      const res = await api.getSession();
      currentUser = res.user;
      authMethod = res.auth_method || 'session';
    } catch {
      currentUser = null;
      authMethod = '';
    }
  }

  async function refreshHealthz() {
    try {
      health = await api.getHealthz();
      healthError = null;
    } catch (err) {
      health = null;
      healthError = err instanceof Error ? err.message : 'Unavailable';
    }
  }

  async function refreshRepositories() {
    if (!currentUser && !patValue) {
      repos = [];
      return;
    }
    try {
      repos = await api.listRepositories({ limit: 100 });
    } catch {
      repos = [];
    }
  }

  async function refreshOrgs() {
    if (!currentUser && !patValue) {
      orgs = [];
      return;
    }
    try {
      orgs = await api.listOrgs(undefined, 100);
    } catch {
      orgs = [];
    }
  }

  async function refreshAgents() {
    if (!currentUser && !patValue) {
      agents = [];
      return;
    }
    try {
      agents = await api.listAgents();
    } catch {
      agents = [];
    }
  }

  async function refreshMissionSummary() {
    if (!currentUser) {
      missionSummary = null;
      return;
    }
    try {
      const res = await api.getMissionControl(1);
      missionSummary = res.summary;
    } catch {
      missionSummary = null;
    }
  }

  async function refreshNotifications() {
    if (!currentUser && !patValue) {
      notifications = [];
      unreadCount = 0;
      return;
    }
    try {
      const res = await api.listNotifications(false, 40);
      notifications = res.items ?? [];
      unreadCount = res.unread_count ?? 0;
    } catch {
      // ignore if unauthenticated
    }
  }

  async function refreshAll() {
    await refreshSession();
    await Promise.all([
      refreshHealthz(),
      refreshRepositories(),
      refreshOrgs(),
      refreshAgents(),
      refreshMissionSummary(),
      refreshNotifications()
    ]);
  }

  // --- Global Audit Ledger Loader (/audit) ---

  async function loadGlobalAudit(cursor: string | null = null) {
    if (currentUser?.role !== 'admin') return;
    globalAuditLoading = true;
    try {
      const res = await api.listGlobalAuditEvents({
        cursor,
        severity: globalAuditSeverity || undefined,
        event_type: globalAuditEventType.trim() || undefined,
        since: globalAuditSince ? `${globalAuditSince}T00:00:00Z` : undefined,
        until: globalAuditUntil ? `${globalAuditUntil}T23:59:59Z` : undefined,
        limit: 50
      });
      globalAuditEvents = cursor ? [...globalAuditEvents, ...res.items] : res.items;
      globalAuditCursor = res.next_cursor;
    } catch (err) {
      notify('error', err instanceof Error ? err.message : 'Failed to load global audit events');
    } finally {
      globalAuditLoading = false;
    }
  }

  async function exportGlobalAudit(format: 'csv' | 'json') {
    try {
      const url = api.auditExportURL('_', '_', {
        global: true,
        format,
        severity: globalAuditSeverity || undefined,
        event_type: globalAuditEventType.trim() || undefined,
        since: globalAuditSince ? `${globalAuditSince}T00:00:00Z` : undefined,
        until: globalAuditUntil ? `${globalAuditUntil}T23:59:59Z` : undefined
      });
      await api.downloadAuthenticatedFile(url, `verset-global-audit.${format}`);
      notify('success', `Exported global audit log (${format.toUpperCase()})`);
    } catch (err) {
      notify('error', err instanceof Error ? err.message : 'Audit export failed');
    }
  }

  $effect(() => {
    if (route.kind === 'audit' && currentUser?.role === 'admin') {
      const _tick = sseTick;
      void _tick;
      void loadGlobalAudit(null);
    }
  });

  // --- SSE Real-Time Event Stream ---

  function closeSSE() {
    if (sseReconnectTimer) {
      clearTimeout(sseReconnectTimer);
      sseReconnectTimer = null;
    }
    if (activeEventSource) {
      activeEventSource.close();
      activeEventSource = null;
    }
    sseConnected = false;
  }

  function handleIncomingSSEEvent(_ev: SSEEvent) {
    sseTick += 1;
    void refreshNotifications();
    void refreshMissionSummary();
  }

  function connectSSE() {
    closeSSE();
    if (typeof window === 'undefined' || typeof EventSource === 'undefined') return;
    if (!currentUser || authMethod !== 'session') return;

    const es = new EventSource(api.eventsStreamURL(), { withCredentials: true });
    activeEventSource = es;

    es.onopen = () => {
      sseConnected = true;
      sseBackoffMs = 2000;
    };

    const dispatchRaw = (raw: MessageEvent) => {
      if (!raw.data) return;
      try {
        const parsed = JSON.parse(raw.data) as SSEEvent;
        handleIncomingSSEEvent(parsed);
      } catch {
        // ignore keepalive chunks
      }
    };

    es.onmessage = dispatchRaw;
    for (const evType of [
      'notification.created',
      'intent.plan_pending',
      'intent.plan_approved',
      'intent.plan_revised',
      'intent.plan_abandoned',
      'stack.created',
      'stack.submitted',
      'stack.merged',
      'stack.closed',
      'stack.reopened',
      'stack.rebased',
      'stack.best_of_n_selected',
      'review.submitted',
      'comment.created',
      'comment.suggestion_applied',
      'verification.completed',
      'taint.triggered',
      'release.published'
    ]) {
      es.addEventListener(evType, dispatchRaw as EventListener);
    }

    es.onerror = () => {
      sseConnected = false;
      es.close();
      if (activeEventSource === es) {
        activeEventSource = null;
      }
      if (!mounted || !currentUser || authMethod !== 'session') return;
      const delay = sseBackoffMs;
      sseBackoffMs = Math.min(30000, sseBackoffMs * 2);
      sseReconnectTimer = setTimeout(() => {
        if (mounted && currentUser && authMethod === 'session') {
          connectSSE();
        }
      }, delay);
    };
  }

  $effect(() => {
    const _uid = currentUser?.id;
    const _method = authMethod;
    if (mounted && _uid && _method === 'session') {
      connectSSE();
    } else {
      closeSSE();
    }
  });

  // --- Auth & Form Actions ---

  async function handleLoginSubmit(e: SubmitEvent) {
    e.preventDefault();
    if (!loginUsername.trim() || !loginPassword) return;
    loggingIn = true;
    loginError = null;
    try {
      const res = await api.login(loginUsername.trim(), loginPassword);
      currentUser = res.user;
      authMethod = 'session';
      loginPassword = '';
      authModalOpen = false;
      notify('success', `Signed in as @${res.user.username} (${res.user.role})`);
      await refreshAll();
    } catch (err) {
      loginError = err instanceof Error ? err.message : 'Login failed';
    } finally {
      loggingIn = false;
    }
  }

  async function handleLogout() {
    closeSSE();
    try {
      await api.logout();
    } catch {
      // ignore if PAT-only
    }
    api.setStoredPAT('');
    patValue = '';
    currentUser = null;
    authMethod = '';
    repos = [];
    orgs = [];
    agents = [];
    missionSummary = null;
    notifications = [];
    unreadCount = 0;
    notify('success', 'Signed out');
    await refreshHealthz();
  }

  function handleSavePat(e: SubmitEvent) {
    e.preventDefault();
    const trimmed = patDraft.trim();
    api.setStoredPAT(trimmed);
    patValue = trimmed;
    authModalOpen = false;
    banner = null;
    void refreshAll();
  }

  function handleClearPat() {
    api.setStoredPAT('');
    patValue = '';
    patDraft = '';
    void refreshAll();
  }

  async function handleCreateRepoSubmit(e: SubmitEvent) {
    e.preventDefault();
    const cleanName = newRepoName.trim();
    if (!cleanName) return;
    creatingRepo = true;
    createRepoError = null;
    try {
      const created = await api.createRepository({
        name: cleanName,
        description: newRepoDesc.trim(),
        visibility: newRepoVisibility,
        default_branch: newRepoBranch.trim() || 'main',
        ...(newRepoOwnerType === 'org' && newRepoOrgSlug
          ? { org_slug: newRepoOrgSlug }
          : { owner_slug: currentUser?.username })
      });
      newRepoModalOpen = false;
      await Promise.all([refreshRepositories(), refreshOrgs(), refreshMissionSummary()]);
      notify('success', `Repository ${created.owner_slug}/${created.name} created`);
      handleNavigate(`/${encodeURIComponent(created.owner_slug)}/${encodeURIComponent(created.name)}`);
    } catch (err) {
      createRepoError = err instanceof Error ? err.message : 'Failed to create repository';
    } finally {
      creatingRepo = false;
    }
  }

  // --- Notification Actions ---

  async function handleMarkNotificationRead(notificationId: string) {
    try {
      await api.markNotificationRead(notificationId);
      await refreshNotifications();
    } catch {
      // ignore
    }
  }

  async function handleMarkAllNotificationsRead() {
    try {
      await api.markAllNotificationsRead();
      await refreshNotifications();
    } catch {
      // ignore
    }
  }

  function handleJumpNotification(n: Notification) {
    if (!n.is_read) {
      void handleMarkNotificationRead(n.notification_id);
    }
    const targetRepo = n.repo_id ? repos.find((r) => r.id === n.repo_id) : null;
    if (!targetRepo) {
      handleNavigate('/notifications');
      return;
    }
    const kind = (n.target_type || '').toLowerCase();
    if (kind === 'change_stack' || kind === 'stack') {
      handleNavigate(repoTabPath(targetRepo.owner_slug, targetRepo.name, 'stacks', { stackId: n.target_id }));
    } else if (kind === 'intent') {
      handleNavigate(repoTabPath(targetRepo.owner_slug, targetRepo.name, 'intents', { intentId: n.target_id }));
    } else if (kind === 'release') {
      handleNavigate(repoTabPath(targetRepo.owner_slug, targetRepo.name, 'releases'));
    } else {
      handleNavigate(repoTabPath(targetRepo.owner_slug, targetRepo.name, 'code'));
    }
  }

  // --- Global Keyboard Shortcuts ---

  function isTypingTarget(target: EventTarget | null): boolean {
    if (!(target instanceof HTMLElement)) return false;
    const tag = target.tagName;
    return (
      tag === 'INPUT' ||
      tag === 'TEXTAREA' ||
      tag === 'SELECT' ||
      target.isContentEditable
    );
  }

  function handleGlobalKeydown(e: KeyboardEvent) {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      drawerOpen = false;
      authModalOpen = false;
      newRepoModalOpen = false;
      paletteOpen = !paletteOpen;
      return;
    }

    if (
      e.key === '/' &&
      !e.metaKey &&
      !e.ctrlKey &&
      !e.altKey &&
      !paletteOpen &&
      !authModalOpen &&
      !newRepoModalOpen &&
      !isTypingTarget(e.target)
    ) {
      e.preventDefault();
      drawerOpen = false;
      paletteOpen = true;
      return;
    }

    if (e.key === 'Escape') {
      if (paletteOpen) {
        paletteOpen = false;
      } else if (authModalOpen) {
        authModalOpen = false;
      } else if (newRepoModalOpen) {
        newRepoModalOpen = false;
      } else if (drawerOpen) {
        drawerOpen = false;
      }
    }
  }

  onMount(() => {
    mounted = true;
    applyTheme(api.getStoredTheme());
    patValue = api.getStoredPAT();
    route = parseRoute(window.location);
    void refreshAll();

    const syncRoute = () => {
      route = parseRoute(window.location);
    };

    window.addEventListener('popstate', syncRoute);
    window.addEventListener(NAVIGATE_EVENT, syncRoute);
    return () => {
      window.removeEventListener('popstate', syncRoute);
      window.removeEventListener(NAVIGATE_EVENT, syncRoute);
    };
  });

  onDestroy(() => {
    mounted = false;
    closeSSE();
  });
</script>

<svelte:window onkeydown={handleGlobalKeydown} />

<div class="gh-shell">
  <AppHeader
    {route}
    {activeRepo}
    {currentUser}
    {authMethod}
    {patValue}
    {health}
    {healthError}
    {theme}
    {missionSummary}
    {notifications}
    {unreadCount}
    {sseConnected}
    onToggleDrawer={() => (drawerOpen = !drawerOpen)}
    onOpenPalette={() => (paletteOpen = true)}
    onNavigate={handleNavigate}
    onOpenNewRepo={openNewRepoModal}
    onOpenAuth={openAuthModal}
    onLogout={handleLogout}
    onToggleTheme={toggleTheme}
    onRefreshHealthz={() => void refreshHealthz()}
    onRefreshAll={() => void refreshAll()}
    onMarkNotificationRead={handleMarkNotificationRead}
    onMarkAllNotificationsRead={handleMarkAllNotificationsRead}
    onJumpNotification={handleJumpNotification}
  />

  <GlobalNavDrawer
    open={drawerOpen}
    {route}
    {currentUser}
    {repos}
    {orgs}
    {missionSummary}
    {unreadCount}
    {health}
    onClose={() => (drawerOpen = false)}
    onNavigate={handleNavigate}
    onOpenNewRepo={openNewRepoModal}
  />

  <CommandPalette
    open={paletteOpen}
    {repos}
    {currentUser}
    onClose={() => (paletteOpen = false)}
    onNavigate={handleNavigate}
    onOpenNewRepo={() => openNewRepoModal()}
    onToggleTheme={toggleTheme}
  />

  <!-- Global Status Banner -->
  {#if banner}
    <div class="mx-auto w-full max-w-[1440px] px-4 pt-3 sm:px-6">
      <div
        data-testid="status-banner"
        role="status"
        class="flex items-center justify-between gap-3 rounded-md border px-4 py-2 text-xs {banner.kind === 'error'
          ? 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger'
          : 'border-gh-success-border bg-gh-success-subtle text-gh-success'}"
      >
        <div class="flex items-center gap-2 font-medium">
          <Icons name={banner.kind === 'error' ? 'x-circle' : 'check-circle'} size={15} />
          <span>{banner.message}</span>
        </div>
        <button
          type="button"
          onclick={() => (banner = null)}
          aria-label="Dismiss message"
          class="inline-flex items-center gap-1 rounded px-2 py-0.5 font-medium opacity-80 transition-opacity hover:opacity-100"
        >
          <Icons name="x" size={13} />
          <span>Dismiss</span>
        </button>
      </div>
    </div>
  {/if}

  <!-- Main Multi-Page Content Region -->
  <main class="flex-1">
    {#if route.kind === 'home'}
      <HomeDashboardPage
        {currentUser}
        {repos}
        {orgs}
        {missionSummary}
        {notifications}
        {unreadCount}
        {health}
        {sseTick}
        onNavigate={handleNavigate}
        onOpenNewRepo={openNewRepoModal}
        onOpenAuth={openAuthModal}
        onRefreshAll={refreshAll}
        onNotify={notify}
      />
    {:else if route.kind === 'repositories'}
      <RepositoriesPage
        {currentUser}
        {orgs}
        initialQuery={route.q}
        initialVisibility={route.visibility}
        initialOrg={route.org}
        initialArchived={route.archived}
        initialSort={route.sort}
        {sseTick}
        onNavigate={handleNavigate}
        onOpenNewRepo={openNewRepoModal}
        onNotify={notify}
      />
    {:else if route.kind === 'search'}
      <GlobalSearchPage
        {currentUser}
        {orgs}
        initialQuery={route.q}
        initialType={route.type}
        initialVisibility={route.visibility}
        initialOrg={route.org}
        onNavigate={handleNavigate}
        onNotify={notify}
      />
    {:else if route.kind === 'orgs'}
      <OrganizationsPage
        {currentUser}
        {orgs}
        initialQuery={route.q}
        {sseTick}
        onNavigate={handleNavigate}
        onOrgsChanged={refreshOrgs}
        onNotify={notify}
      />
    {:else if route.kind === 'org'}
      <OrgDetailPage
        orgSlug={route.org}
        activeTab={route.tab}
        {currentUser}
        {sseTick}
        onNavigate={handleNavigate}
        onOpenNewRepo={openNewRepoModal}
        onOrgsChanged={refreshOrgs}
        onNotify={notify}
      />
    {:else if route.kind === 'people'}
      <PeoplePage
        {currentUser}
        initialQuery={route.q}
        initialRole={route.role}
        initialStatus={route.status}
        {sseTick}
        onNavigate={handleNavigate}
        onNotify={notify}
      />
    {:else if route.kind === 'profile'}
      <UserProfilePage
        username={route.username}
        activeTab={route.tab}
        {currentUser}
        {sseTick}
        onNavigate={handleNavigate}
        onOpenNewRepo={openNewRepoModal}
        onNotify={notify}
      />
    {:else if route.kind === 'agents'}
      <AgentMissionControlPage
        activeTab={route.tab}
        {currentUser}
        {repos}
        {sseTick}
        onNavigate={handleNavigate}
        onMissionUpdated={refreshMissionSummary}
        onNotify={notify}
      />
    {:else if route.kind === 'notifications'}
      <NotificationsPage
        {currentUser}
        {repos}
        {notifications}
        {unreadCount}
        {sseTick}
        onMarkRead={handleMarkNotificationRead}
        onMarkAllRead={handleMarkAllNotificationsRead}
        onRefreshNotifications={refreshNotifications}
        onNavigate={handleNavigate}
        onNotify={notify}
      />
    {:else if route.kind === 'settings'}
      <AccountSettingsPage
        activeTab={route.tab}
        {currentUser}
        {authMethod}
        {repos}
        onNavigate={handleNavigate}
        onSessionChanged={refreshAll}
        onNotify={notify}
      />
    {:else if route.kind === 'audit'}
      <div class="gh-page space-y-4" data-testid="global-audit-page">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h1 class="text-lg font-semibold text-gh-fg">Global Audit Ledger</h1>
            <p class="text-xs text-gh-muted">
              Append-only platform security, capability token, and HITL governance events.
            </p>
          </div>
          {#if currentUser?.role === 'admin'}
            <div class="flex items-center gap-2">
              <button type="button" onclick={() => void exportGlobalAudit('csv')} class="gh-btn">
                <Icons name="download" size={13} />
                <span>CSV</span>
              </button>
              <button type="button" onclick={() => void exportGlobalAudit('json')} class="gh-btn">
                <Icons name="download" size={13} />
                <span>JSON</span>
              </button>
              <button type="button" onclick={() => void loadGlobalAudit(null)} class="gh-btn">
                <Icons name="sync" size={13} />
                <span>Refresh</span>
              </button>
            </div>
          {/if}
        </div>

        {#if currentUser?.role !== 'admin'}
          <div class="gh-empty text-xs text-gh-muted">
            Global audit ledger access requires administrator privileges. Repository-scoped audit logs remain available inside each repository's Audit tab.
          </div>
        {:else}
          <form
            onsubmit={(e) => {
              e.preventDefault();
              void loadGlobalAudit(null);
            }}
            class="gh-card flex flex-wrap items-center gap-2 p-3"
          >
            <input
              type="text"
              bind:value={globalAuditEventType}
              aria-label="Filter by event type"
              placeholder="Event type (e.g. stack.merged, taint.triggered)…"
              class="gh-input min-w-[200px] flex-1 font-mono"
            />
            <select bind:value={globalAuditSeverity} aria-label="Severity filter" class="gh-input">
              <option value="">All severities</option>
              <option value="info">info</option>
              <option value="warning">warning</option>
              <option value="security_block">security_block</option>
              <option value="critical">critical</option>
            </select>
            <input type="date" bind:value={globalAuditSince} aria-label="Since date" class="gh-input" />
            <input type="date" bind:value={globalAuditUntil} aria-label="Until date" class="gh-input" />
            <button type="submit" class="gh-btn-primary">Apply</button>
          </form>

          <div class="gh-card overflow-x-auto">
            {#if globalAuditLoading && globalAuditEvents.length === 0}
              <div class="p-8 text-center text-xs text-gh-muted">Loading global audit events…</div>
            {:else if globalAuditEvents.length === 0}
              <div class="p-8 text-center text-xs text-gh-muted">No matching audit events.</div>
            {:else}
              <table class="gh-table">
                <thead>
                  <tr>
                    <th>Timestamp (UTC)</th>
                    <th>Severity</th>
                    <th>Event</th>
                    <th>Outcome</th>
                    <th>Resource</th>
                    <th>Request ID</th>
                  </tr>
                </thead>
                <tbody>
                  {#each globalAuditEvents as ev (ev.id)}
                    <tr>
                      <td class="whitespace-nowrap font-mono text-[11px] text-gh-muted">
                        {formatUTC(ev.created_at)}
                      </td>
                      <td>
                        <span class="gh-label border {statusBadgeClasses(ev.severity)}">
                          {ev.severity}
                        </span>
                      </td>
                      <td class="font-mono font-semibold text-gh-fg">{ev.event_type}</td>
                      <td>
                        <span class="gh-label border {statusBadgeClasses(ev.outcome)}">
                          {ev.outcome}
                        </span>
                      </td>
                      <td class="font-mono text-[11px] text-gh-muted">
                        {ev.resource_type}{ev.resource_id ? `:${shortID(ev.resource_id)}` : ''}
                      </td>
                      <td class="font-mono text-[11px] text-gh-muted">
                        {shortID(ev.request_id)}
                      </td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            {/if}
          </div>

          {#if globalAuditCursor}
            <div class="flex justify-center">
              <button
                type="button"
                disabled={globalAuditLoading}
                onclick={() => void loadGlobalAudit(globalAuditCursor)}
                class="gh-btn"
              >
                {globalAuditLoading ? 'Loading…' : 'Load more events'}
              </button>
            </div>
          {/if}
        {/if}
      </div>
    {:else if route.kind === 'repo'}
      <RepoWorkspace
        owner={route.owner}
        repo={route.repo}
        activeTab={route.tab}
        stackId={route.stackId}
        intentId={route.intentId}
        changeId={route.changeId}
        codeRef={route.ref}
        codePath={route.path}
        {currentUser}
        {repos}
        {agents}
        {sseTick}
        onNavigate={handleNavigate}
        onRepositoriesChanged={async () => {
          await refreshRepositories();
          await refreshMissionSummary();
        }}
        onAgentsChanged={refreshAgents}
        onNotify={notify}
      />
    {/if}
  </main>
</div>

<!-- Dual-Mode Auth Modal (Cookie Session Login + Human PAT vsp_) -->
{#if authModalOpen}
  <div class="gh-modal-backdrop" data-testid="pat-config-panel">
    <button
      type="button"
      aria-label="Close authentication modal"
      onclick={() => (authModalOpen = false)}
      class="fixed inset-0 cursor-default bg-transparent"
    ></button>
    <div role="dialog" aria-modal="true" aria-label="Sign in or configure PAT" class="gh-modal gh-modal-lg relative z-10">
      <div class="gh-card-header">
        <span class="flex items-center gap-2">
          <Icons name="key" size={15} class="text-gh-accent" />
          <span>Sign In &amp; Personal Access Token</span>
        </span>
        <button
          type="button"
          onclick={() => (authModalOpen = false)}
          aria-label="Close authentication modal"
          class="text-gh-muted hover:text-gh-fg"
        >
          <Icons name="x" size={14} />
        </button>
      </div>

      <div class="grid grid-cols-1 gap-4 p-4 lg:grid-cols-2">
        <!-- Mode A: Username + Password Cookie Session Login -->
        <form onsubmit={handleLoginSubmit} data-testid="session-login-form" class="gh-box space-y-3 p-3.5 text-xs">
          <div class="flex items-center justify-between">
            <span class="flex items-center gap-1.5 font-semibold text-gh-fg">
              <Icons name="log-in" size={13} class="text-gh-accent" />
              <span>Password Sign In (HttpOnly Cookie)</span>
            </span>
          </div>
          {#if loginError}
            <div class="rounded border border-gh-danger-border bg-gh-danger-subtle px-2.5 py-1.5 text-gh-danger">
              {loginError}
            </div>
          {/if}
          <div class="space-y-2">
            <div>
              <label for="auth-username" class="mb-1 block text-[11px] font-semibold text-gh-muted">Username</label>
              <input
                id="auth-username"
                type="text"
                required
                bind:value={loginUsername}
                data-testid="login-username-input"
                placeholder="Username"
                autocomplete="username"
                class="gh-input w-full"
              />
            </div>
            <div>
              <label for="auth-password" class="mb-1 block text-[11px] font-semibold text-gh-muted">Password</label>
              <input
                id="auth-password"
                type="password"
                required
                bind:value={loginPassword}
                data-testid="login-password-input"
                placeholder="Password"
                autocomplete="current-password"
                class="gh-input w-full"
              />
            </div>
          </div>
          <div class="flex items-center justify-between pt-1">
            {#if currentUser}
              <span class="font-mono text-[11px] text-gh-success">Active: @{currentUser.username}</span>
            {:else}
              <span class="text-[11px] text-gh-muted">CSRF-protected cookie session</span>
            {/if}
            <button type="submit" disabled={loggingIn} data-testid="login-submit-btn" class="gh-btn-primary">
              {loggingIn ? 'Signing in…' : 'Sign In'}
            </button>
          </div>
        </form>

        <!-- Mode B: Human PAT (vsp_...) -->
        <form onsubmit={handleSavePat} class="gh-box space-y-3 p-3.5 text-xs">
          <div class="flex items-center justify-between">
            <label for="pat-input" class="flex items-center gap-1.5 font-semibold text-gh-fg">
              <Icons name="key" size={13} class="text-gh-muted" />
              <span>Human PAT (<code class="font-mono text-gh-accent">vsp_…</code>)</span>
            </label>
          </div>
          <p class="text-[11px] leading-relaxed text-gh-muted">
            Stored strictly in <code class="font-mono">sessionStorage</code> for Bearer authentication on API requests.
          </p>
          <div>
            <input
              id="pat-input"
              data-testid="pat-input"
              type="password"
              bind:value={patDraft}
              placeholder="vsp_..."
              autocomplete="off"
              class="gh-input w-full font-mono"
            />
          </div>
          <div class="flex items-center justify-end gap-2 pt-1">
            <button type="button" data-testid="pat-clear-btn" onclick={handleClearPat} class="gh-btn">
              Clear
            </button>
            <button type="submit" data-testid="pat-save-btn" class="gh-btn-primary">
              Save PAT
            </button>
          </div>
        </form>
      </div>
    </div>
  </div>
{/if}

<!-- Global Create Repository Modal (Personal OR Organization Owner) -->
{#if newRepoModalOpen}
  <div class="gh-modal-backdrop" data-testid="new-repo-modal">
    <button
      type="button"
      aria-label="Close new repository modal"
      onclick={() => (newRepoModalOpen = false)}
      class="fixed inset-0 cursor-default bg-transparent"
    ></button>
    <div role="dialog" aria-modal="true" aria-label="Create a new repository" class="gh-modal relative z-10">
      <div class="gh-card-header">
        <span class="flex items-center gap-2">
          <Icons name="repo" size={15} class="text-gh-muted" />
          <span>Create a new repository</span>
        </span>
        <button
          type="button"
          onclick={() => (newRepoModalOpen = false)}
          aria-label="Close new repository modal"
          class="text-gh-muted hover:text-gh-fg"
        >
          <Icons name="x" size={14} />
        </button>
      </div>

      <form onsubmit={handleCreateRepoSubmit} class="space-y-4 p-4 text-xs">
        {#if createRepoError}
          <div class="rounded border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-gh-danger">
            {createRepoError}
          </div>
        {/if}

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="new-repo-owner" class="mb-1 block font-semibold text-gh-fg">Owner</label>
            <select
              id="new-repo-owner"
              data-testid="new-repo-owner-select"
              value={newRepoOwnerType === 'org' ? `org:${newRepoOrgSlug}` : 'personal'}
              onchange={(e) => {
                const val = (e.currentTarget as HTMLSelectElement).value;
                if (val.startsWith('org:')) {
                  newRepoOwnerType = 'org';
                  newRepoOrgSlug = val.slice(4);
                } else {
                  newRepoOwnerType = 'personal';
                }
              }}
              class="gh-input w-full font-mono"
            >
              {#if currentUser}
                <option value="personal">@{currentUser.username} (Personal)</option>
              {/if}
              {#each manageableOrgs as org (org.org_id)}
                <option value="org:{org.slug}">{org.slug} (Organization)</option>
              {/each}
            </select>
          </div>

          <div>
            <label for="new-repo-name" class="mb-1 block font-semibold text-gh-fg">Repository name *</label>
            <input
              id="new-repo-name"
              data-testid="new-repo-name-input"
              type="text"
              required
              bind:value={newRepoName}
              placeholder="my-service"
              class="gh-input w-full font-mono"
            />
          </div>
        </div>

        <div>
          <label for="new-repo-desc" class="mb-1 block font-semibold text-gh-fg">Description (optional)</label>
          <input
            id="new-repo-desc"
            data-testid="new-repo-desc-input"
            type="text"
            bind:value={newRepoDesc}
            placeholder="Short summary of this repository"
            class="gh-input w-full"
          />
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="new-repo-visibility" class="mb-1 block font-semibold text-gh-fg">Visibility</label>
            <select
              id="new-repo-visibility"
              data-testid="new-repo-visibility-select"
              bind:value={newRepoVisibility}
              class="gh-input w-full"
            >
              <option value="private">Private — Invite-only collaborators &amp; org teams</option>
              <option value="internal">Internal — Visible to authenticated users</option>
              <option value="public">Public — Visible to everyone</option>
            </select>
          </div>
          <div>
            <label for="new-repo-branch" class="mb-1 block font-semibold text-gh-fg">Default trunk branch</label>
            <input
              id="new-repo-branch"
              type="text"
              bind:value={newRepoBranch}
              placeholder="main"
              class="gh-input w-full font-mono"
            />
          </div>
        </div>

        <div class="flex items-center justify-end gap-2 border-t border-gh-border-muted pt-3">
          <button type="button" onclick={() => (newRepoModalOpen = false)} class="gh-btn">
            Cancel
          </button>
          <button
            type="submit"
            disabled={creatingRepo || !newRepoName.trim()}
            data-testid="new-repo-submit-btn"
            class="gh-btn-primary"
          >
            <Icons name="plus" size={13} />
            <span>{creatingRepo ? 'Creating…' : 'Create repository'}</span>
          </button>
        </div>
      </form>
    </div>
  </div>
{/if}
