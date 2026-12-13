<script lang="ts">
  import { onMount } from 'svelte';
  import type {
    AgentIdentity,
    AuditEvent,
    CapabilityToken,
    ChangeStack,
    HealthzResponse,
    Intent,
    Repository
  } from '../types';
  import * as api from '../api';
  import Icons from './Icons.svelte';
  import TopBar, { type ActiveTab } from './TopBar.svelte';
  import StackReviewWorkbench from './StackReviewWorkbench.svelte';
  import IntentsPanel from './IntentsPanel.svelte';
  import RepoTokenPanel from './RepoTokenPanel.svelte';
  import AuditPanel from './AuditPanel.svelte';

  let activeTab = $state<ActiveTab>('stacks');
  let theme = $state<'dark' | 'light'>('light');
  let patValue = $state('');

  let healthz = $state<HealthzResponse | null>(null);
  let healthzError = $state<string | null>(null);

  let repositories = $state<Repository[]>([]);
  let selectedRepoSlug = $state('');
  let agents = $state<AgentIdentity[]>([]);

  // Per-repo state
  let intents = $state<Intent[]>([]);
  let stacks = $state<ChangeStack[]>([]);
  let selectedStackId = $state('');
  let selectedStackDetail = $state<ChangeStack | null>(null);
  let selectedJJChangeId = $state('');
  let tokens = $state<CapabilityToken[]>([]);
  let auditEvents = $state<AuditEvent[]>([]);
  let auditNextCursor = $state<string | null>(null);
  let loadingAuditMore = $state(false);

  // Toast / banner feedback
  let banner = $state<{ kind: 'success' | 'error'; message: string } | null>(null);
  let loadingRepoData = $state(false);

  const selectedRepo = $derived<Repository | null>(
    repositories.find((r) => `${r.owner_slug}/${r.name}` === selectedRepoSlug) ?? null
  );

  const tabCounts = $derived({
    stacks: stacks.filter((s) => s.status === 'open' || s.status === 'merging').length || stacks.length,
    intents: intents.filter((i) => i.status !== 'completed' && i.status !== 'abandoned').length || intents.length,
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

  function parseInitialRouteHints(): {
    repoSlug?: string;
    tab?: ActiveTab;
    stackId?: string;
    changeId?: string;
  } {
    if (typeof window === 'undefined') return {};
    const hints: { repoSlug?: string; tab?: ActiveTab; stackId?: string; changeId?: string } = {};

    const parts = window.location.pathname.split('/').filter(Boolean);
    if (parts.length >= 4 && parts[2] === 'stacks') {
      hints.repoSlug = `${decodeURIComponent(parts[0])}/${decodeURIComponent(parts[1])}`;
      hints.tab = 'stacks';
      hints.stackId = decodeURIComponent(parts[3]);
    } else if (parts.length >= 4 && parts[2] === 'intents') {
      hints.repoSlug = `${decodeURIComponent(parts[0])}/${decodeURIComponent(parts[1])}`;
      hints.tab = 'intents';
    } else if (parts.length === 2 && parts[0] !== 'api' && parts[0] !== 'mcp') {
      hints.repoSlug = `${decodeURIComponent(parts[0])}/${decodeURIComponent(parts[1])}`;
    }

    const q = new URLSearchParams(window.location.search);
    if (q.get('repo')) hints.repoSlug = q.get('repo') ?? undefined;
    const qTab = q.get('tab');
    if (qTab === 'stacks' || qTab === 'intents' || qTab === 'repos' || qTab === 'audit') {
      hints.tab = qTab;
    }
    if (q.get('stack')) hints.stackId = q.get('stack') ?? undefined;
    if (q.get('change')) hints.changeId = q.get('change') ?? undefined;

    return hints;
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
      const target = preferSlug || selectedRepoSlug;
      if (target && list.some((r) => `${r.owner_slug}/${r.name}` === target)) {
        selectedRepoSlug = target;
      } else {
        selectedRepoSlug = `${list[0].owner_slug}/${list[0].name}`;
      }
    } catch (err) {
      repositories = [];
      if (err instanceof api.ApiError && err.status === 401) {
        notify('error', 'Configure a valid Human PAT (vsp_...) to load repositories.');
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
    } catch {
      intents = [];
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
      return;
    }
    loadingRepoData = true;
    try {
      await Promise.all([
        refreshStacksForRepo(r.owner_slug, r.name),
        refreshIntentsForRepo(r.owner_slug, r.name),
        refreshTokensForRepo(r.owner_slug, r.name),
        refreshAuditForRepo(r.owner_slug, r.name)
      ]);
    } finally {
      loadingRepoData = false;
    }
  }

  async function refreshAll(preferRepoSlug?: string) {
    await Promise.all([refreshHealthz(), refreshAgents(), refreshRepositories(preferRepoSlug)]);
    await refreshRepoScopedData();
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

  async function handleSelectRepo(slug: string) {
    selectedRepoSlug = slug;
    selectedStackId = '';
    selectedJJChangeId = '';
    selectedStackDetail = null;
    await refreshRepoScopedData();
  }

  async function handleSelectStack(stackId: string) {
    selectedStackId = stackId;
    selectedJJChangeId = '';
    if (selectedRepo) {
      await refreshStackDetail(selectedRepo.owner_slug, selectedRepo.name, stackId);
    }
  }

  onMount(() => {
    applyTheme(api.getStoredTheme());
    patValue = api.getStoredPAT();
    const hints = parseInitialRouteHints();
    if (hints.tab) activeTab = hints.tab;
    if (hints.stackId) selectedStackId = hints.stackId;
    if (hints.changeId) selectedJJChangeId = hints.changeId;
    void refreshAll(hints.repoSlug);
  });
</script>

<div class="min-h-screen bg-gh-canvas text-gh-fg">
  <TopBar
    {activeTab}
    onTabChange={(tab) => (activeTab = tab)}
    {repositories}
    {selectedRepo}
    {selectedRepoSlug}
    onSelectRepo={handleSelectRepo}
    onRefreshAll={() => void refreshAll()}
    {patValue}
    onSavePat={handleSavePat}
    onClearPat={handleClearPat}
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
    {:else if activeTab === 'repos'}
      <RepoTokenPanel
        {selectedRepo}
        {agents}
        {tokens}
        {intents}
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
          Configure your Human PAT (<code class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-gh-fg">vsp_…</code>) in the header above or initialize a repository in Settings &amp; Tokens.
        </p>
        <div class="mt-5 flex justify-center">
          <button
            type="button"
            data-testid="goto-repos-tab-btn"
            onclick={() => (activeTab = 'repos')}
            class="gh-btn-primary"
          >
            <Icons name="plus" size={14} />
            <span>Open Settings &amp; Tokens</span>
          </button>
        </div>
      </div>
    {:else if activeTab === 'stacks'}
      <StackReviewWorkbench
        owner={selectedRepo.owner_slug}
        repo={selectedRepo.name}
        {stacks}
        {selectedStackId}
        selectedStack={selectedStackDetail}
        {selectedJJChangeId}
        onSelectStack={handleSelectStack}
        onSelectChange={(id) => (selectedJJChangeId = id)}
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
        onRefreshIntents={() => refreshIntentsForRepo(selectedRepo.owner_slug, selectedRepo.name)}
        onRefreshTokens={() => refreshTokensForRepo(selectedRepo.owner_slug, selectedRepo.name)}
        onNotify={notify}
      />
    {:else if activeTab === 'audit'}
      <AuditPanel
        owner={selectedRepo.owner_slug}
        repo={selectedRepo.name}
        events={auditEvents}
        nextCursor={auditNextCursor}
        loadingMore={loadingAuditMore}
        onLoadMore={loadMoreAudit}
        onRefresh={() => refreshAuditForRepo(selectedRepo.owner_slug, selectedRepo.name)}
      />
    {/if}
  </div>
</div>
