<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import type {
    AgentIdentity,
    AuditEvent,
    CapabilityToken,
    ChangeStack,
    HealthzResponse,
    Intent,
    Notification,
    Repository,
    SSEEvent,
    User
  } from '../types';
  import * as api from '../api';
  import Icons from './Icons.svelte';
  import TopBar, { type ActiveTab } from './TopBar.svelte';
  import CodeBrowserPanel from './CodeBrowserPanel.svelte';
  import StackReviewWorkbench from './StackReviewWorkbench.svelte';
  import IntentsPanel from './IntentsPanel.svelte';
  import ReleasesPanel from './ReleasesPanel.svelte';
  import RepoTokenPanel from './RepoTokenPanel.svelte';
  import AuditPanel from './AuditPanel.svelte';

  let activeTab = $state<ActiveTab>('stacks');
  let theme = $state<'dark' | 'light'>('light');
  let patValue = $state('');

  // Authenticated session state
  let currentUser = $state<User | null>(null);
  let authMethod = $state<string>('');

  // Notifications & Real-Time SSE
  let notifications = $state<Notification[]>([]);
  let unreadCount = $state(0);
  let sseConnected = $state(false);
  let stackRefreshSignal = $state(0);

  let healthz = $state<HealthzResponse | null>(null);
  let healthzError = $state<string | null>(null);

  let repositories = $state<Repository[]>([]);
  let selectedRepoSlug = $state('');
  let agents = $state<AgentIdentity[]>([]);

  // Per-repo state
  let intents = $state<Intent[]>([]);
  let selectedIntentId = $state('');
  let stacks = $state<ChangeStack[]>([]);
  let selectedStackId = $state('');
  let selectedStackDetail = $state<ChangeStack | null>(null);
  let selectedJJChangeId = $state('');
  let codeRef = $state('');
  let codePath = $state('');
  let releasesCount = $state(0);
  let tokens = $state<CapabilityToken[]>([]);
  let auditEvents = $state<AuditEvent[]>([]);
  let auditNextCursor = $state<string | null>(null);
  let loadingAuditMore = $state(false);

  // Toast / banner feedback
  let banner = $state<{ kind: 'success' | 'error'; message: string } | null>(null);
  let loadingRepoData = $state(false);

  // SSE connection lifecycle
  let activeEventSource: EventSource | null = null;
  let sseReconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let sseBackoffMs = 2000;
  let mounted = false;

  const selectedRepo = $derived<Repository | null>(
    repositories.find((r) => `${r.owner_slug}/${r.name}` === selectedRepoSlug) ?? null
  );

  const tabCounts = $derived({
    stacks: stacks.filter((s) => s.status === 'open' || s.status === 'merging').length || stacks.length,
    intents: intents.filter((i) => i.status !== 'completed' && i.status !== 'abandoned').length || intents.length,
    releases: releasesCount,
    tokens: tokens.filter((t) => !t.revoked_at).length,
    audit: auditEvents.length
  });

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

  function normalizeTab(raw: string | null): ActiveTab | undefined {
    if (!raw) return undefined;
    if (raw === 'repos' || raw === 'settings') return 'settings';
    if (raw === 'code' || raw === 'stacks' || raw === 'intents' || raw === 'releases' || raw === 'audit') {
      return raw;
    }
    return undefined;
  }

  interface RouteHints {
    repoSlug?: string;
    tab?: ActiveTab;
    stackId?: string;
    changeId?: string;
    intentId?: string;
    ref?: string;
    path?: string;
  }

  function parseRouteHintsFromLocation(): RouteHints {
    if (typeof window === 'undefined') return {};
    const hints: RouteHints = {};

    const parts = window.location.pathname.split('/').filter(Boolean);
    if (parts.length >= 2 && parts[0] !== 'api' && parts[0] !== 'mcp' && parts[0] !== 'metrics') {
      hints.repoSlug = `${decodeURIComponent(parts[0])}/${decodeURIComponent(parts[1])}`;
      if (parts.length >= 3) {
        const seg = decodeURIComponent(parts[2]);
        const tabFromSeg = normalizeTab(seg);
        if (tabFromSeg) {
          hints.tab = tabFromSeg;
        }
        if (seg === 'stacks' && parts.length >= 4) {
          hints.stackId = decodeURIComponent(parts[3]);
        } else if (seg === 'intents' && parts.length >= 4) {
          hints.intentId = decodeURIComponent(parts[3]);
        } else if (seg === 'code' && parts.length >= 4) {
          hints.ref = decodeURIComponent(parts[3]);
          if (parts.length >= 5) {
            hints.path = parts.slice(4).map((p) => decodeURIComponent(p)).join('/');
          }
        }
      }
    }

    const q = new URLSearchParams(window.location.search);
    if (q.get('repo')) hints.repoSlug = q.get('repo') ?? undefined;
    const qTab = normalizeTab(q.get('tab'));
    if (qTab) hints.tab = qTab;
    if (q.get('stack')) hints.stackId = q.get('stack') ?? undefined;
    if (q.get('change')) hints.changeId = q.get('change') ?? undefined;
    if (q.get('intent')) hints.intentId = q.get('intent') ?? undefined;
    if (q.get('ref')) hints.ref = q.get('ref') ?? undefined;
    if (q.get('path')) hints.path = q.get('path') ?? undefined;

    return hints;
  }

  function syncBrowserURL(replace = false) {
    if (typeof window === 'undefined' || !mounted) return;
    let pathname = '/';
    const params = new URLSearchParams();

    if (selectedRepoSlug) {
      const [owner, name] = selectedRepoSlug.split('/');
      if (owner && name) {
        const base = `/${encodeURIComponent(owner)}/${encodeURIComponent(name)}`;
        if (activeTab === 'stacks' && selectedStackId) {
          pathname = `${base}/stacks/${encodeURIComponent(selectedStackId)}`;
          if (selectedJJChangeId) params.set('change', selectedJJChangeId);
        } else if (activeTab === 'intents' && selectedIntentId) {
          pathname = `${base}/intents/${encodeURIComponent(selectedIntentId)}`;
        } else {
          pathname = `${base}/${activeTab}`;
          if (activeTab === 'code') {
            if (codeRef) params.set('ref', codeRef);
            if (codePath) params.set('path', codePath);
          }
        }
      }
    } else if (activeTab !== 'stacks') {
      params.set('tab', activeTab);
    }

    const search = params.toString() ? `?${params.toString()}` : '';
    const nextUrl = `${pathname}${search}`;
    const currentUrl = `${window.location.pathname}${window.location.search}`;
    if (nextUrl === currentUrl) return;

    try {
      if (replace) {
        window.history.replaceState({}, '', nextUrl);
      } else {
        window.history.pushState({}, '', nextUrl);
      }
    } catch {
      // ignore history errors in sandboxed iframes
    }
  }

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

  function handleIncomingSSEEvent(ev: SSEEvent) {
    void refreshNotifications();
    const r = selectedRepo;
    if (!r) return;
    const t = ev.type || '';
    if (t.startsWith('stack.') || t.startsWith('review.') || t.startsWith('comment.') || t.startsWith('verification.')) {
      void refreshStacksForRepo(r.owner_slug, r.name);
      stackRefreshSignal += 1;
    } else if (t.startsWith('intent.')) {
      void refreshIntentsForRepo(r.owner_slug, r.name);
    } else if (t.startsWith('release.')) {
      void refreshReleasesCount(r.owner_slug, r.name);
    } else if (t.startsWith('taint.')) {
      void refreshTokensForRepo(r.owner_slug, r.name);
    }
  }

  function connectSSE() {
    closeSSE();
    if (typeof window === 'undefined' || typeof EventSource === 'undefined') return;
    // EventSource authenticates via same-origin session cookie.
    if (!currentUser || authMethod !== 'session') return;

    const url = api.eventsStreamURL(selectedRepo?.id);
    const es = new EventSource(url, { withCredentials: true });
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
        // ignore keepalive / non-JSON chunks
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
    const _repoId = selectedRepo?.id;
    if (mounted && _uid && _method === 'session') {
      connectSSE();
    } else {
      closeSSE();
    }
  });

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
      // notifications unavailable when unauthenticated
    }
  }

  async function refreshHealthz() {
    try {
      healthz = await api.getHealthz();
      healthzError = null;
    } catch (err) {
      healthz = null;
      healthzError = err instanceof Error ? err.message : 'Unavailable';
    }
  }

  async function refreshAgents() {
    try {
      agents = await api.listAgents();
    } catch {
      agents = [];
    }
  }

  async function refreshRepositories(preferSlug?: string) {
    try {
      const list = await api.listRepositories();
      repositories = list;
      if (list.length === 0) {
        selectedRepoSlug = '';
        return;
      }
      const target = preferSlug !== undefined ? preferSlug : selectedRepoSlug;
      if (target && list.some((r) => `${r.owner_slug}/${r.name}` === target)) {
        selectedRepoSlug = target;
      } else {
        selectedRepoSlug = `${list[0].owner_slug}/${list[0].name}`;
      }
    } catch (err) {
      repositories = [];
      if (err instanceof api.ApiError && err.status === 401) {
        notify('error', 'Sign in with username/password or configure a Human PAT (vsp_...) to load repositories.');
      } else {
        notify('error', err instanceof Error ? err.message : 'Failed to list repositories');
      }
    }
  }

  async function refreshStackDetail(owner: string, repo: string, stackId: string) {
    if (!owner || !repo || !stackId) {
      selectedStackDetail = null;
      return;
    }
    try {
      const detail = await api.getStack(owner, repo, stackId);
      selectedStackDetail = detail;
      const changes = detail.changes ?? [];
      if (changes.length > 0 && !changes.some((c) => c.jj_change_id === selectedJJChangeId)) {
        selectedJJChangeId = changes[0].jj_change_id;
      } else if (changes.length === 0) {
        selectedJJChangeId = '';
      }
    } catch {
      selectedStackDetail = stacks.find((s) => s.id === stackId) ?? null;
    }
  }

  async function refreshStacksForRepo(owner: string, repo: string) {
    try {
      const list = await api.listStacks(owner, repo);
      stacks = list;
      if (list.length === 0) {
        selectedStackId = '';
        selectedStackDetail = null;
        selectedJJChangeId = '';
        return;
      }
      if (!selectedStackId || !list.some((s) => s.id === selectedStackId)) {
        selectedStackId = list[0].id;
      }
      await refreshStackDetail(owner, repo, selectedStackId);
    } catch {
      stacks = [];
      selectedStackDetail = null;
    }
  }

  async function refreshIntentsForRepo(owner: string, repo: string) {
    try {
      intents = await api.listIntents(owner, repo);
      if (selectedIntentId && !intents.some((i) => i.id === selectedIntentId)) {
        selectedIntentId = intents[0]?.id ?? '';
      }
    } catch {
      intents = [];
    }
  }

  async function refreshReleasesCount(owner: string, repo: string) {
    try {
      const list = await api.listReleases(owner, repo);
      releasesCount = list.length;
    } catch {
      releasesCount = 0;
    }
  }

  async function refreshTokensForRepo(owner: string, repo: string) {
    try {
      tokens = await api.listTokens(owner, repo);
    } catch {
      tokens = [];
    }
  }

  async function refreshAuditForRepo(owner: string, repo: string) {
    try {
      const res = await api.listAuditEvents(owner, repo);
      auditEvents = res.items;
      auditNextCursor = res.next_cursor;
    } catch {
      auditEvents = [];
      auditNextCursor = null;
    }
  }

  async function loadMoreAudit() {
    if (!selectedRepo || !auditNextCursor) return;
    loadingAuditMore = true;
    try {
      const res = await api.listAuditEvents(selectedRepo.owner_slug, selectedRepo.name, auditNextCursor);
      auditEvents = [...auditEvents, ...res.items];
      auditNextCursor = res.next_cursor;
    } finally {
      loadingAuditMore = false;
    }
  }

  async function refreshRepoScopedData() {
    const r = selectedRepo;
    if (!r) {
      intents = [];
      stacks = [];
      selectedStackDetail = null;
      tokens = [];
      auditEvents = [];
      auditNextCursor = null;
      releasesCount = 0;
      return;
    }
    loadingRepoData = true;
    try {
      await Promise.all([
        refreshStacksForRepo(r.owner_slug, r.name),
        refreshIntentsForRepo(r.owner_slug, r.name),
        refreshTokensForRepo(r.owner_slug, r.name),
        refreshAuditForRepo(r.owner_slug, r.name),
        refreshReleasesCount(r.owner_slug, r.name)
      ]);
    } finally {
      loadingRepoData = false;
    }
  }

  async function refreshAll(preferRepoSlug?: string) {
    await refreshSession();
    await Promise.all([
      refreshHealthz(),
      refreshAgents(),
      refreshRepositories(preferRepoSlug),
      refreshNotifications()
    ]);
    await refreshRepoScopedData();
    syncBrowserURL(true);
  }

  // --- Auth Actions ---

  async function handleLogin(username: string, password: string) {
    const res = await api.login(username, password);
    currentUser = res.user;
    authMethod = 'session';
    banner = null;
    notify('success', `Signed in as @${res.user.username} (${res.user.role})`);
    await refreshAll();
  }

  async function handleLogout() {
    closeSSE();
    try {
      await api.logout();
    } catch {
      // ignore if only PAT was active
    }
    api.setStoredPAT('');
    patValue = '';
    currentUser = null;
    authMethod = '';
    notifications = [];
    unreadCount = 0;
    notify('success', 'Signed out');
    await refreshAll();
  }

  function handleSavePat(nextPat: string) {
    api.setStoredPAT(nextPat);
    patValue = nextPat;
    banner = null;
    void refreshAll();
  }

  function handleClearPat() {
    api.setStoredPAT('');
    patValue = '';
    void refreshAll();
  }

  // --- Navigation Actions (with History API sync) ---

  function handleTabChange(tab: ActiveTab) {
    activeTab = tab;
    syncBrowserURL(false);
  }

  async function handleSelectRepo(slug: string) {
    selectedRepoSlug = slug;
    selectedStackId = '';
    selectedJJChangeId = '';
    selectedStackDetail = null;
    selectedIntentId = '';
    codeRef = '';
    codePath = '';
    syncBrowserURL(false);
    await refreshRepoScopedData();
  }

  async function handleSelectStack(stackId: string) {
    selectedStackId = stackId;
    selectedJJChangeId = '';
    syncBrowserURL(false);
    if (selectedRepo) {
      await refreshStackDetail(selectedRepo.owner_slug, selectedRepo.name, stackId);
    }
  }

  function handleSelectChange(jjChangeId: string) {
    selectedJJChangeId = jjChangeId;
    syncBrowserURL(true);
  }

  function handleSelectIntent(intentId: string) {
    selectedIntentId = intentId;
    syncBrowserURL(false);
  }

  async function handleJumpToStack(stackId: string) {
    activeTab = 'stacks';
    selectedStackId = stackId;
    selectedJJChangeId = '';
    syncBrowserURL(false);
    if (selectedRepo) {
      await refreshStackDetail(selectedRepo.owner_slug, selectedRepo.name, stackId);
    }
  }

  function handleCodeLocationChange(ref: string, path: string) {
    codeRef = ref;
    codePath = path;
    syncBrowserURL(false);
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
    if (n.repo_id) {
      const targetRepo = repositories.find((r) => r.id === n.repo_id);
      if (targetRepo) {
        selectedRepoSlug = `${targetRepo.owner_slug}/${targetRepo.name}`;
      }
    }
    const kind = (n.target_type || '').toLowerCase();
    if (kind === 'change_stack' || kind === 'stack') {
      void handleJumpToStack(n.target_id);
    } else if (kind === 'intent') {
      activeTab = 'intents';
      selectedIntentId = n.target_id;
      syncBrowserURL(false);
    } else if (kind === 'release') {
      activeTab = 'releases';
      syncBrowserURL(false);
    }
  }

  function applyHintsFromLocation() {
    const hints = parseRouteHintsFromLocation();
    if (hints.tab) activeTab = hints.tab;
    if (hints.stackId) selectedStackId = hints.stackId;
    if (hints.changeId) selectedJJChangeId = hints.changeId;
    if (hints.intentId) selectedIntentId = hints.intentId;
    if (hints.ref) codeRef = hints.ref;
    if (hints.path !== undefined) codePath = hints.path;
    return hints;
  }

  onMount(() => {
    mounted = true;
    applyTheme(api.getStoredTheme());
    patValue = api.getStoredPAT();
    const hints = applyHintsFromLocation();
    void refreshAll(hints.repoSlug);

    const onPopState = () => {
      const next = applyHintsFromLocation();
      if (next.repoSlug && next.repoSlug !== selectedRepoSlug) {
        selectedRepoSlug = next.repoSlug;
        void refreshRepoScopedData();
      } else if (next.stackId && selectedRepo) {
        void refreshStackDetail(selectedRepo.owner_slug, selectedRepo.name, next.stackId);
      }
    };
    window.addEventListener('popstate', onPopState);
    return () => {
      window.removeEventListener('popstate', onPopState);
    };
  });

  onDestroy(() => {
    mounted = false;
    closeSSE();
  });
</script>

<div class="min-h-screen bg-gh-canvas text-gh-fg">
  <TopBar
    {activeTab}
    onTabChange={handleTabChange}
    {repositories}
    {selectedRepo}
    {selectedRepoSlug}
    onSelectRepo={handleSelectRepo}
    onRefreshAll={() => void refreshAll()}
    {currentUser}
    {authMethod}
    {patValue}
    onLogin={handleLogin}
    onLogout={handleLogout}
    onSavePat={handleSavePat}
    onClearPat={handleClearPat}
    {notifications}
    {unreadCount}
    {sseConnected}
    onMarkNotificationRead={handleMarkNotificationRead}
    onMarkAllNotificationsRead={handleMarkAllNotificationsRead}
    onJumpNotification={handleJumpNotification}
    {healthz}
    {healthzError}
    onRefreshHealthz={() => void refreshHealthz()}
    {theme}
    onToggleTheme={toggleTheme}
    counts={tabCounts}
  />

  <div class="mx-auto max-w-[1440px] px-4 py-5 sm:px-6">
    {#if banner}
      <div
        data-testid="status-banner"
        role="status"
        class="mb-4 flex items-center justify-between gap-3 rounded-md border px-4 py-2.5 text-xs {banner.kind === 'error'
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
    {/if}

    {#if loadingRepoData && !selectedRepo}
      <div class="gh-box p-10 text-center text-sm text-gh-muted">
        Loading Verset workspace…
      </div>
    {:else if activeTab === 'settings'}
      <RepoTokenPanel
        {selectedRepo}
        {currentUser}
        {agents}
        {tokens}
        {intents}
        {stacks}
        onRepositoriesChanged={async (slug) => {
          await refreshRepositories(slug);
          await refreshRepoScopedData();
        }}
        onAgentsChanged={refreshAgents}
        onTokensChanged={async () => {
          if (selectedRepo) await refreshTokensForRepo(selectedRepo.owner_slug, selectedRepo.name);
        }}
        onNotify={notify}
      />
    {:else if !selectedRepo}
      <div class="gh-box mx-auto max-w-xl p-10 text-center" data-testid="empty-repo-state">
        <div class="mx-auto flex h-12 w-12 items-center justify-center rounded-full border border-gh-border bg-gh-subtle text-gh-muted">
          <Icons name="repo" size={22} />
        </div>
        <h2 class="mt-4 text-base font-semibold text-gh-fg">No repository selected</h2>
        <p class="mt-1.5 text-xs leading-relaxed text-gh-muted">
          Sign in with your username/password or configure a Human PAT (<code class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-gh-fg">vsp_…</code>) in the header above, or initialize a repository in Settings &amp; Access.
        </p>
        <div class="mt-5 flex justify-center">
          <button
            type="button"
            data-testid="goto-repos-tab-btn"
            onclick={() => handleTabChange('settings')}
            class="gh-btn-primary"
          >
            <Icons name="plus" size={14} />
            <span>Open Settings &amp; Access</span>
          </button>
        </div>
      </div>
    {:else if activeTab === 'code'}
      <CodeBrowserPanel
        owner={selectedRepo.owner_slug}
        repo={selectedRepo.name}
        defaultBranch={selectedRepo.default_branch}
        initialRef={codeRef}
        initialPath={codePath}
        onLocationChange={handleCodeLocationChange}
        onNotify={notify}
      />
    {:else if activeTab === 'stacks'}
      <StackReviewWorkbench
        owner={selectedRepo.owner_slug}
        repo={selectedRepo.name}
        {stacks}
        {selectedStackId}
        selectedStack={selectedStackDetail}
        {selectedJJChangeId}
        refreshSignal={stackRefreshSignal}
        onSelectStack={handleSelectStack}
        onSelectChange={handleSelectChange}
        onRefreshStacks={() => refreshStacksForRepo(selectedRepo.owner_slug, selectedRepo.name)}
        onNotify={notify}
      />
    {:else if activeTab === 'intents'}
      <IntentsPanel
        owner={selectedRepo.owner_slug}
        repo={selectedRepo.name}
        {intents}
        {agents}
        {tokens}
        {selectedIntentId}
        onSelectIntent={handleSelectIntent}
        onJumpToStack={handleJumpToStack}
        onRefreshIntents={() => refreshIntentsForRepo(selectedRepo.owner_slug, selectedRepo.name)}
        onRefreshTokens={() => refreshTokensForRepo(selectedRepo.owner_slug, selectedRepo.name)}
        onNotify={notify}
      />
    {:else if activeTab === 'releases'}
      <ReleasesPanel
        owner={selectedRepo.owner_slug}
        repo={selectedRepo.name}
        defaultBranch={selectedRepo.default_branch}
        onReleasesChanged={(c) => (releasesCount = c)}
        onNotify={notify}
      />
    {:else if activeTab === 'audit'}
      <AuditPanel
        owner={selectedRepo.owner_slug}
        repo={selectedRepo.name}
        isAdmin={currentUser?.role === 'admin'}
        events={auditEvents}
        nextCursor={auditNextCursor}
        loadingMore={loadingAuditMore}
        onLoadMore={loadMoreAudit}
        onRefresh={() => refreshAuditForRepo(selectedRepo.owner_slug, selectedRepo.name)}
        onNotify={notify}
      />
    {/if}
  </div>
</div>
