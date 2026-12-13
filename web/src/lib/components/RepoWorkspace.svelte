<script lang="ts">
  import type {
    AgentIdentity,
    AuditEvent,
    CapabilityToken,
    ChangeStack,
    Intent,
    RepoSummary,
    Repository,
    User
  } from '../types';
  import * as api from '../api';
  import { repoTabPath, type RepoTab } from '../router';
  import Icons, { type IconName } from './Icons.svelte';
  import CodeBrowserPanel from './CodeBrowserPanel.svelte';
  import StackReviewWorkbench from './StackReviewWorkbench.svelte';
  import IntentsPanel from './IntentsPanel.svelte';
  import AgentRunsPanel from './AgentRunsPanel.svelte';
  import ReleasesPanel from './ReleasesPanel.svelte';
  import RepoSecurityPanel from './RepoSecurityPanel.svelte';
  import RepoTokenPanel from './RepoTokenPanel.svelte';
  import AuditPanel from './AuditPanel.svelte';

  interface Props {
    owner: string;
    repo: string;
    activeTab: RepoTab;
    stackId?: string;
    intentId?: string;
    changeId?: string;
    codeRef?: string;
    codePath?: string;
    currentUser: User | null;
    repos: RepoSummary[];
    agents: AgentIdentity[];
    sseTick: number;
    onNavigate: (path: string, replace?: boolean) => void;
    onRepositoriesChanged: (selectSlug?: string) => Promise<void>;
    onAgentsChanged: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    activeTab,
    stackId = '',
    intentId = '',
    changeId = '',
    codeRef = '',
    codePath = '',
    currentUser,
    repos,
    agents,
    sseTick,
    onNavigate,
    onRepositoriesChanged,
    onAgentsChanged,
    onNotify
  }: Props = $props();

  type CloneTab = 'https' | 'ssh' | 'agit' | 'mcp';

  let repoRecord = $state<Repository | null>(null);
  let repoLoadError = $state<string | null>(null);
  let loadingRepo = $state(false);

  let stacks = $state<ChangeStack[]>([]);
  let selectedStackId = $state('');
  let selectedStackDetail = $state<ChangeStack | null>(null);
  let selectedJJChangeId = $state('');

  let intents = $state<Intent[]>([]);
  let selectedIntentId = $state('');

  let tokens = $state<CapabilityToken[]>([]);
  let releasesCount = $state(0);
  let runsCount = $state(0);

  let auditEvents = $state<AuditEvent[]>([]);
  let auditNextCursor = $state<string | null>(null);
  let loadingAuditMore = $state(false);

  // Header Popovers
  let codePopoverOpen = $state(false);
  let cloneTab = $state<CloneTab>('https');
  let agitTopic = $state('feature-stack');
  let copiedKey = $state<string | null>(null);

  let repoSwitcherOpen = $state(false);
  let repoSwitcherFilter = $state('');

  const selectedRepoSummary = $derived<RepoSummary | null>(
    repos.find((r) => r.owner_slug === owner && r.name === repo) ?? null
  );

  const selectedRepo = $derived<Repository | null>(repoRecord ?? selectedRepoSummary ?? null);

  const ownerTargetPath = $derived.by(() => {
    if (selectedRepoSummary?.org_slug) {
      return `/orgs/${encodeURIComponent(selectedRepoSummary.org_slug)}`;
    }
    if (selectedRepo?.org_id) {
      return `/orgs/${encodeURIComponent(owner)}`;
    }
    return `/people/${encodeURIComponent(owner)}`;
  });

  const isOrgOwned = $derived(Boolean(selectedRepoSummary?.org_slug || selectedRepo?.org_id));

  const openStacksCount = $derived(
    stacks.filter((s) => s.status === 'open' || s.status === 'merging').length
  );
  const openIntentsCount = $derived(
    intents.filter((i) => i.status !== 'completed' && i.status !== 'abandoned').length
  );
  const activeTokensCount = $derived(tokens.filter((t) => !t.revoked_at).length);
  const taintedTokensCount = $derived(
    tokens.filter((t) => !t.revoked_at && t.taint_state !== 'clean').length
  );

  const filteredSwitcherRepos = $derived.by(() => {
    const q = repoSwitcherFilter.trim().toLowerCase();
    if (!q) return repos.slice(0, 20);
    return repos
      .filter((r) => `${r.owner_slug}/${r.name}`.toLowerCase().includes(q) || (r.description || '').toLowerCase().includes(q))
      .slice(0, 20);
  });

  const webOrigin = $derived(
    typeof window !== 'undefined' && window.location?.origin ? window.location.origin : 'http://localhost:8080'
  );
  const sshHost = $derived(
    typeof window !== 'undefined' && window.location?.hostname ? window.location.hostname : 'localhost'
  );
  const defaultBranchName = $derived(selectedRepo?.default_branch || 'main');

  const httpsCloneCmd = $derived(`git clone ${webOrigin}/${owner}/${repo}.git`);
  const sshCloneCmd = $derived(`git clone ssh://git@${sshHost}:2222/${owner}/${repo}.git`);
  const sshURLOnly = $derived(`ssh://git@${sshHost}:2222/${owner}/${repo}.git`);
  const agitPushCmd = $derived(
    `git push origin HEAD:refs/for/${defaultBranchName}/${(agitTopic || 'topic').trim().replace(/\s+/g, '-')}`
  );
  const mcpEndpointURL = $derived(`${webOrigin}/mcp`);

  let lastLoadedSlug = '';

  async function loadRepositoryMetadata(o: string, r: string) {
    try {
      repoRecord = await api.getRepository(o, r);
      repoLoadError = null;
    } catch (err) {
      repoRecord = null;
      repoLoadError = err instanceof Error ? err.message : `Repository ${o}/${r} not found`;
    }
  }

  async function refreshStackDetail(o: string, r: string, sid: string) {
    if (!o || !r || !sid) {
      selectedStackDetail = null;
      return;
    }
    try {
      const detail = await api.getStack(o, r, sid);
      selectedStackDetail = detail;
      const changes = detail.changes ?? [];
      if (changes.length > 0 && !changes.some((c) => c.jj_change_id === selectedJJChangeId)) {
        selectedJJChangeId = changes[0].jj_change_id;
      } else if (changes.length === 0) {
        selectedJJChangeId = '';
      }
    } catch {
      selectedStackDetail = stacks.find((s) => s.id === sid) ?? null;
    }
  }

  async function refreshStacks(o = owner, r = repo) {
    try {
      const list = await api.listStacks(o, r);
      stacks = list;
      if (list.length === 0) {
        selectedStackId = '';
        selectedStackDetail = null;
        selectedJJChangeId = '';
        return;
      }
      const preferred = stackId && list.some((s) => s.id === stackId) ? stackId : selectedStackId;
      if (!preferred || !list.some((s) => s.id === preferred)) {
        selectedStackId = list[0].id;
      } else {
        selectedStackId = preferred;
      }
      await refreshStackDetail(o, r, selectedStackId);
    } catch {
      stacks = [];
      selectedStackDetail = null;
    }
  }

  async function refreshIntents(o = owner, r = repo) {
    try {
      intents = await api.listIntents(o, r);
      if (intentId && intents.some((i) => i.id === intentId)) {
        selectedIntentId = intentId;
      } else if (selectedIntentId && !intents.some((i) => i.id === selectedIntentId)) {
        selectedIntentId = intents[0]?.id ?? '';
      }
    } catch {
      intents = [];
    }
  }

  async function refreshTokens(o = owner, r = repo) {
    try {
      tokens = await api.listTokens(o, r);
    } catch {
      tokens = [];
    }
  }

  async function refreshReleasesCount(o = owner, r = repo) {
    try {
      const list = await api.listReleases(o, r);
      releasesCount = list.length;
    } catch {
      releasesCount = 0;
    }
  }

  async function refreshRunsCount(o = owner, r = repo) {
    try {
      const list = await api.listRepoRuns(o, r, { limit: 50 });
      runsCount = list.length;
    } catch {
      runsCount = 0;
    }
  }

  async function refreshAudit(o = owner, r = repo) {
    try {
      const res = await api.listAuditEvents(o, r);
      auditEvents = res.items;
      auditNextCursor = res.next_cursor;
    } catch {
      auditEvents = [];
      auditNextCursor = null;
    }
  }

  async function loadMoreAudit() {
    if (!auditNextCursor) return;
    loadingAuditMore = true;
    try {
      const res = await api.listAuditEvents(owner, repo, auditNextCursor);
      auditEvents = [...auditEvents, ...res.items];
      auditNextCursor = res.next_cursor;
    } finally {
      loadingAuditMore = false;
    }
  }

  async function refreshAllRepoData(o = owner, r = repo) {
    if (!o || !r) return;
    loadingRepo = true;
    try {
      await loadRepositoryMetadata(o, r);
      await Promise.all([
        refreshStacks(o, r),
        refreshIntents(o, r),
        refreshTokens(o, r),
        refreshReleasesCount(o, r),
        refreshRunsCount(o, r),
        refreshAudit(o, r)
      ]);
    } finally {
      loadingRepo = false;
    }
  }

  // Sync URL query / route params into local selection
  $effect(() => {
    if (stackId && stackId !== selectedStackId) {
      selectedStackId = stackId;
      void refreshStackDetail(owner, repo, stackId);
    }
    if (changeId && changeId !== selectedJJChangeId) {
      selectedJJChangeId = changeId;
    }
    if (intentId && intentId !== selectedIntentId) {
      selectedIntentId = intentId;
    }
  });

  // Load repo data on repo change or SSE tick
  $effect(() => {
    const o = owner;
    const r = repo;
    const _tick = sseTick;
    void _tick;
    const slug = `${o}/${r}`;
    if (slug !== lastLoadedSlug) {
      lastLoadedSlug = slug;
      selectedStackId = stackId || '';
      selectedJJChangeId = changeId || '';
      selectedIntentId = intentId || '';
      selectedStackDetail = null;
      codePopoverOpen = false;
      repoSwitcherOpen = false;
    }
    void refreshAllRepoData(o, r);
  });

  function closePopovers() {
    codePopoverOpen = false;
    repoSwitcherOpen = false;
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && (codePopoverOpen || repoSwitcherOpen)) {
      closePopovers();
    }
  }

  async function copySnippet(text: string, key: string, label: string) {
    try {
      await navigator.clipboard.writeText(text);
      copiedKey = key;
      onNotify('success', `Copied ${label} to clipboard`);
      setTimeout(() => {
        if (copiedKey === key) copiedKey = null;
      }, 1600);
    } catch {
      onNotify('error', 'Clipboard copy failed');
    }
  }

  async function handleDownloadArchive(format: 'tar.gz' | 'zip') {
    const ref = codeRef || defaultBranchName || 'main';
    try {
      await api.downloadAuthenticatedFile(
        api.archiveURL(owner, repo, ref, format),
        `${repo}-${ref.replaceAll('/', '-')}.${format}`
      );
      codePopoverOpen = false;
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to download source archive');
    }
  }

  function switchTab(tab: RepoTab) {
    closePopovers();
    onNavigate(repoTabPath(owner, repo, tab));
  }

  function handleSelectStack(sid: string) {
    selectedStackId = sid;
    selectedJJChangeId = '';
    onNavigate(repoTabPath(owner, repo, 'stacks', { stackId: sid }));
    void refreshStackDetail(owner, repo, sid);
  }

  function handleSelectChange(jjChangeId: string) {
    selectedJJChangeId = jjChangeId;
    onNavigate(
      repoTabPath(owner, repo, 'stacks', { stackId: selectedStackId, changeId: jjChangeId }),
      true
    );
  }

  function handleSelectIntent(iid: string) {
    selectedIntentId = iid;
    onNavigate(repoTabPath(owner, repo, 'intents', { intentId: iid }));
  }

  function handleJumpToStack(sid: string) {
    selectedStackId = sid;
    selectedJJChangeId = '';
    onNavigate(repoTabPath(owner, repo, 'stacks', { stackId: sid }));
    void refreshStackDetail(owner, repo, sid);
  }

  function handleCodeLocationChange(ref: string, path: string) {
    onNavigate(repoTabPath(owner, repo, 'code', { ref, path }), true);
  }

  const tabs = $derived<
    Array<{
      id: RepoTab;
      label: string;
      icon: IconName;
      testid: string;
      count?: number;
      taintedCount?: number;
    }>
  >([
    { id: 'code', label: 'Code', icon: 'code', testid: 'nav-tab-code' },
    {
      id: 'intents',
      label: 'Intents',
      icon: 'checklist',
      testid: 'nav-tab-intents',
      count: openIntentsCount
    },
    {
      id: 'stacks',
      label: 'Change Stacks',
      icon: 'git-pull-request',
      testid: 'nav-tab-stacks',
      count: openStacksCount
    },
    {
      id: 'runs',
      label: 'Agent Runs',
      icon: 'play',
      testid: 'nav-tab-runs',
      count: runsCount
    },
    {
      id: 'releases',
      label: 'Releases',
      icon: 'package',
      testid: 'nav-tab-releases',
      count: releasesCount
    },
    {
      id: 'security',
      label: 'Security',
      icon: 'shield',
      testid: 'nav-tab-security',
      count: activeTokensCount,
      taintedCount: taintedTokensCount
    },
    {
      id: 'settings',
      label: 'Settings',
      icon: 'sliders',
      testid: 'nav-tab-repos'
    }
  ]);
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if codePopoverOpen || repoSwitcherOpen}
  <button
    type="button"
    aria-label="Close popover"
    onclick={closePopovers}
    class="fixed inset-0 z-20 cursor-default bg-transparent"
  ></button>
{/if}

<div data-testid="repo-workspace">
  <!-- Authentic GitHub Repository Header & 7-Tab Underline Bar -->
  <div class="border-b border-gh-border bg-gh-inset">
    <!-- Repository Title & Action Bar -->
    <div
      class="mx-auto flex max-w-[1440px] flex-wrap items-center justify-between gap-3 px-3 pb-2.5 pt-3.5 sm:px-5"
      data-testid="repo-header-bar"
    >
      <!-- Left: Repo Icon + Owner / Repo + Visibility + Archived + Mirror -->
      <div class="flex min-w-0 flex-wrap items-center gap-2">
        <span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-md border border-gh-border bg-gh-canvas text-gh-muted">
          <Icons name={selectedRepo?.visibility === 'private' ? 'lock' : 'repo'} size={15} />
        </span>

        <div class="flex min-w-0 flex-wrap items-center gap-1 text-base leading-tight sm:text-[18px]">
          <button
            type="button"
            data-testid="repo-header-owner-link"
            onclick={() => onNavigate(ownerTargetPath)}
            title={isOrgOwned ? `Open organization ${owner}` : `Open profile @${owner}`}
            class="inline-flex items-center gap-1 truncate font-normal text-gh-accent hover:underline"
          >
            {#if isOrgOwned}
              <Icons name="org" size={14} class="text-gh-muted" />
            {/if}
            <span>{owner}</span>
          </button>
          <span class="select-none text-gh-muted/70" aria-hidden="true">/</span>
          <button
            type="button"
            data-testid="repo-header-name-link"
            onclick={() => switchTab('code')}
            class="truncate font-semibold text-gh-fg hover:text-gh-accent hover:underline"
          >
            {repo}
          </button>
        </div>

        {#if selectedRepo}
          <span
            data-testid="repo-visibility-pill"
            class="gh-pill capitalize"
            title="Repository visibility"
          >
            <Icons name={selectedRepo.visibility === 'public' ? 'globe' : 'lock'} size={11} />
            <span>{selectedRepo.visibility}</span>
          </span>

          {#if selectedRepo.is_archived}
            <span
              data-testid="repo-archived-badge"
              class="gh-pill gh-pill-attention"
              title="This repository is archived and read-only"
            >
              <Icons name="archive" size={11} />
              <span>Archived</span>
            </span>
          {/if}

          {#if selectedRepo.mirror_upstream_url}
            <button
              type="button"
              data-testid="repo-mirror-badge"
              onclick={() => switchTab('settings')}
              title="Upstream mirror: {selectedRepo.mirror_upstream_url} (status: {selectedRepo.mirror_last_status ?? 'never'})"
              class="gh-pill transition-colors hover:border-gh-accent-border {selectedRepo.mirror_last_status === 'failed'
                ? 'gh-pill-danger'
                : selectedRepo.mirror_last_status === 'ok'
                  ? 'gh-pill-accent'
                  : ''}"
            >
              <Icons name="sync" size={11} />
              <span>Mirror</span>
              {#if selectedRepo.mirror_last_status && selectedRepo.mirror_last_status !== 'never'}
                <span class="font-mono text-[10px] opacity-85">· {selectedRepo.mirror_last_status}</span>
              {/if}
            </button>
          {/if}
        {/if}
      </div>

      <!-- Right: Quick Repo Switcher + Green <> Code Clone / AGit / MCP Popover + Archive Indicator -->
      <div class="flex shrink-0 flex-wrap items-center gap-2">
        {#if selectedRepo?.is_archived}
          <span
            class="hidden items-center gap-1 rounded-md border border-gh-attention-border bg-gh-attention-subtle px-2.5 py-1 text-[11px] font-semibold text-gh-attention md:inline-flex"
          >
            <Icons name="archive" size={12} />
            <span>Read-only archive</span>
          </span>
        {/if}

        <!-- Quick Repo Switcher Dropdown -->
        {#if repos.length > 0}
          <div class="relative">
            <button
              type="button"
              data-testid="repo-switcher-btn"
              aria-expanded={repoSwitcherOpen}
              onclick={() => {
                codePopoverOpen = false;
                repoSwitcherOpen = !repoSwitcherOpen;
                repoSwitcherFilter = '';
              }}
              class="gh-btn h-8"
              title="Switch repository"
            >
              <Icons name="repo" size={13} class="text-gh-muted" />
              <span class="hidden max-w-[140px] truncate sm:inline">Switch repo</span>
              <Icons name="chevron-down" size={12} class="text-gh-muted" />
            </button>

            {#if repoSwitcherOpen}
              <div
                class="gh-dropdown w-72 shadow-lg"
                data-testid="repo-switcher-menu"
                role="menu"
              >
                <div class="border-b border-gh-border-muted bg-gh-subtle p-2">
                  <div class="relative">
                    <Icons name="search" size={13} class="pointer-events-none absolute left-2.5 top-2 text-gh-muted" />
                    <input
                      type="search"
                      bind:value={repoSwitcherFilter}
                      placeholder="Find a repository…"
                      class="gh-input w-full py-1 pl-7 text-xs"
                    />
                  </div>
                </div>
                <div class="max-h-64 divide-y divide-gh-border-muted overflow-y-auto py-0.5">
                  {#if filteredSwitcherRepos.length === 0}
                    <div class="px-3 py-4 text-center text-xs text-gh-muted">No matching repositories.</div>
                  {:else}
                    {#each filteredSwitcherRepos as item (item.id)}
                      {@const isCurrent = item.owner_slug === owner && item.name === repo}
                      <button
                        type="button"
                        role="menuitem"
                        onclick={() => {
                          repoSwitcherOpen = false;
                          onNavigate(repoTabPath(item.owner_slug, item.name, activeTab === 'audit' ? 'code' : activeTab));
                        }}
                        class="gh-dropdown-item justify-between {isCurrent ? 'bg-gh-accent-subtle/50 font-semibold text-gh-accent' : ''}"
                      >
                        <span class="flex min-w-0 items-center gap-1.5">
                          <Icons name={item.visibility === 'private' ? 'lock' : 'repo'} size={13} class="text-gh-muted" />
                          <span class="truncate font-mono text-[11px]">{item.owner_slug}/{item.name}</span>
                        </span>
                        {#if isCurrent}
                          <Icons name="check" size={13} class="text-gh-accent" />
                        {:else if item.open_stacks_count > 0}
                          <span class="gh-counter">{item.open_stacks_count}</span>
                        {/if}
                      </button>
                    {/each}
                  {/if}
                </div>
                <div class="border-t border-gh-border-muted bg-gh-subtle px-3 py-1.5 text-center">
                  <button
                    type="button"
                    onclick={() => {
                      repoSwitcherOpen = false;
                      onNavigate('/repositories');
                    }}
                    class="text-[11px] font-medium text-gh-accent hover:underline"
                  >
                    View all repositories ({repos.length})
                  </button>
                </div>
              </div>
            {/if}
          </div>
        {/if}

        <!-- Green <> Code Clone / AGit / MCP Popover -->
        <div class="relative">
          <button
            type="button"
            data-testid="repo-code-popover-btn"
            aria-expanded={codePopoverOpen}
            onclick={() => {
              repoSwitcherOpen = false;
              codePopoverOpen = !codePopoverOpen;
            }}
            class="gh-btn-primary h-8"
          >
            <Icons name="code" size={14} />
            <span>Code</span>
            <Icons name="chevron-down" size={12} />
          </button>

          {#if codePopoverOpen}
            <div
              class="gh-dropdown code-popover shadow-xl"
              data-testid="repo-code-popover"
              role="dialog"
              aria-label="Clone, AGit Push, and MCP endpoints"
            >
              <div class="border-b border-gh-border-muted bg-gh-subtle px-3.5 py-2.5">
                <div class="flex items-center justify-between gap-2 text-xs font-semibold text-gh-fg">
                  <span class="flex items-center gap-1.5">
                    <Icons name="terminal" size={13} class="text-gh-muted" />
                    <span>Clone, AGit &amp; Coding Agent MCP</span>
                  </span>
                  <button
                    type="button"
                    onclick={() => (codePopoverOpen = false)}
                    aria-label="Close code popover"
                    class="text-gh-muted hover:text-gh-fg"
                  >
                    <Icons name="x" size={13} />
                  </button>
                </div>

                <!-- 4 Protocol Tabs -->
                <div class="mt-2.5 flex items-center gap-1 border-b border-gh-border-muted" role="tablist">
                  {#each [
                    { id: 'https', label: 'HTTPS' },
                    { id: 'ssh', label: 'SSH' },
                    { id: 'agit', label: 'AGit Stack' },
                    { id: 'mcp', label: 'MCP' }
                  ] as const as tab (tab.id)}
                    <button
                      type="button"
                      role="tab"
                      data-testid="code-popover-tab-{tab.id}"
                      aria-selected={cloneTab === tab.id}
                      onclick={() => (cloneTab = tab.id)}
                      class="border-b-2 px-2.5 py-1.5 text-[11px] font-semibold transition-colors {cloneTab === tab.id
                        ? 'border-gh-tab-indicator text-gh-fg'
                        : 'border-transparent text-gh-muted hover:text-gh-fg'}"
                    >
                      {tab.label}
                    </button>
                  {/each}
                </div>
              </div>

              <div class="space-y-3 p-3.5 text-xs">
                {#if cloneTab === 'https'}
                  <div>
                    <div class="mb-1 text-[11px] font-semibold text-gh-fg">Smart HTTP Clone</div>
                    <div class="flex items-center gap-1.5">
                      <input
                        type="text"
                        readonly
                        value={httpsCloneCmd}
                        data-testid="clone-https-input"
                        class="gh-input min-w-0 flex-1 bg-gh-subtle font-mono text-[11px]"
                      />
                      <button
                        type="button"
                        data-testid="copy-https-btn"
                        onclick={() => copySnippet(httpsCloneCmd, 'https', 'HTTPS clone command')}
                        class="gh-btn px-2.5 py-1.5"
                        title="Copy HTTPS clone command"
                      >
                        <Icons name={copiedKey === 'https' ? 'check' : 'copy'} size={13} class={copiedKey === 'https' ? 'text-gh-success' : ''} />
                      </button>
                    </div>
                    <p class="mt-1.5 text-[11px] text-gh-muted">
                      Authenticate with your username and a Human <code class="font-mono">vsp_</code> PAT or scoped <code class="font-mono">vsc_</code> token.
                    </p>
                  </div>
                {:else if cloneTab === 'ssh'}
                  <div>
                    <div class="mb-1 text-[11px] font-semibold text-gh-fg">SSH Clone (Ed25519 / RSA / ECDSA)</div>
                    <div class="flex items-center gap-1.5">
                      <input
                        type="text"
                        readonly
                        value={sshURLOnly}
                        data-testid="clone-ssh-input"
                        class="gh-input min-w-0 flex-1 bg-gh-subtle font-mono text-[11px]"
                      />
                      <button
                        type="button"
                        data-testid="copy-ssh-btn"
                        onclick={() => copySnippet(sshCloneCmd, 'ssh', 'SSH clone command')}
                        class="gh-btn px-2.5 py-1.5"
                        title="Copy git clone ssh://... command"
                      >
                        <Icons name={copiedKey === 'ssh' ? 'check' : 'copy'} size={13} class={copiedKey === 'ssh' ? 'text-gh-success' : ''} />
                      </button>
                    </div>
                    <p class="mt-1.5 text-[11px] text-gh-muted">
                      Manage SSH keys in
                      <button
                        type="button"
                        onclick={() => {
                          codePopoverOpen = false;
                          onNavigate('/settings/ssh');
                        }}
                        class="font-medium text-gh-accent hover:underline"
                      >
                        Account Settings → SSH Keys
                      </button>.
                    </p>
                  </div>
                {:else if cloneTab === 'agit'}
                  <div class="space-y-2">
                    <div class="flex items-center justify-between gap-2">
                      <span class="text-[11px] font-semibold text-gh-fg">AGit Stacked Push (No Remote Branch Needed)</span>
                      <span class="gh-pill gh-pill-done">jj-native</span>
                    </div>
                    <div class="flex items-center gap-1.5">
                      <label for="agit-topic-input" class="text-[11px] text-gh-muted">Topic:</label>
                      <input
                        id="agit-topic-input"
                        type="text"
                        bind:value={agitTopic}
                        placeholder="my-stack"
                        class="gh-input w-40 py-0.5 font-mono text-[11px]"
                      />
                    </div>
                    <div class="flex items-center gap-1.5">
                      <input
                        type="text"
                        readonly
                        value={agitPushCmd}
                        data-testid="clone-agit-input"
                        class="gh-input min-w-0 flex-1 bg-gh-subtle font-mono text-[11px]"
                      />
                      <button
                        type="button"
                        data-testid="copy-agit-btn"
                        onclick={() => copySnippet(agitPushCmd, 'agit', 'AGit stack push command')}
                        class="gh-btn px-2.5 py-1.5"
                        title="Copy AGit push command"
                      >
                        <Icons name={copiedKey === 'agit' ? 'check' : 'copy'} size={13} class={copiedKey === 'agit' ? 'text-gh-success' : ''} />
                      </button>
                    </div>
                    <p class="text-[11px] text-gh-muted">
                      Each commit becomes an immutable <code class="font-mono">jj</code> Change in a reviewable ChangeStack targeting <code class="font-mono">{defaultBranchName}</code>.
                    </p>
                  </div>
                {:else if cloneTab === 'mcp'}
                  <div class="space-y-2">
                    <div class="flex items-center justify-between gap-2">
                      <span class="text-[11px] font-semibold text-gh-fg">MCP 2026-07-28 Stateless Endpoint</span>
                      <span class="gh-pill gh-pill-accent">Zero-Trust vsc_</span>
                    </div>
                    <div class="flex items-center gap-1.5">
                      <input
                        type="text"
                        readonly
                        value={mcpEndpointURL}
                        data-testid="clone-mcp-input"
                        class="gh-input min-w-0 flex-1 bg-gh-subtle font-mono text-[11px]"
                      />
                      <button
                        type="button"
                        data-testid="copy-mcp-btn"
                        onclick={() => copySnippet(mcpEndpointURL, 'mcp', 'MCP endpoint URL')}
                        class="gh-btn px-2.5 py-1.5"
                        title="Copy MCP endpoint URL"
                      >
                        <Icons name={copiedKey === 'mcp' ? 'check' : 'copy'} size={13} class={copiedKey === 'mcp' ? 'text-gh-success' : ''} />
                      </button>
                    </div>
                    <p class="text-[11px] text-gh-muted">
                      Pass <code class="font-mono">Authorization: Bearer &lt;vsc_...&gt;</code>, <code class="font-mono">MCP-Protocol-Version: 2026-07-28</code>, and <code class="font-mono">Mcp-Name</code> on stateless tool/resource calls.
                    </p>
                    <div class="flex flex-wrap items-center gap-2 pt-0.5">
                      <button
                        type="button"
                        onclick={() => {
                          codePopoverOpen = false;
                          switchTab('security');
                        }}
                        class="gh-btn py-1 text-[11px]"
                      >
                        <Icons name="key" size={12} class="text-gh-accent" />
                        <span>Mint vsc_ Token</span>
                      </button>
                      <button
                        type="button"
                        onclick={() => {
                          codePopoverOpen = false;
                          onNavigate('/agents/connect');
                        }}
                        class="gh-btn py-1 text-[11px]"
                      >
                        <Icons name="bot" size={12} class="text-gh-done" />
                        <span>Agent Connect Kit</span>
                      </button>
                    </div>
                  </div>
                {/if}

                <!-- Source Archive Quick Download Footer -->
                <div class="flex items-center justify-between gap-2 border-t border-gh-border-muted pt-2.5 text-[11px]">
                  <span class="text-gh-muted">Download source ({codeRef || defaultBranchName})</span>
                  <div class="flex items-center gap-1.5">
                    <button
                      type="button"
                      onclick={() => handleDownloadArchive('tar.gz')}
                      class="gh-btn px-2 py-0.5 font-mono text-[11px]"
                    >
                      <Icons name="download" size={11} />
                      <span>.tar.gz</span>
                    </button>
                    <button
                      type="button"
                      onclick={() => handleDownloadArchive('zip')}
                      class="gh-btn px-2 py-0.5 font-mono text-[11px]"
                    >
                      <Icons name="download" size={11} />
                      <span>.zip</span>
                    </button>
                  </div>
                </div>
              </div>
            </div>
          {/if}
        </div>
      </div>
    </div>

    <!-- GitHub 7-Tab Repository Underline Navigation Strip -->
    <nav
      class="mx-auto flex max-w-[1440px] items-center gap-1 overflow-x-auto px-3 sm:px-5"
      aria-label="Repository navigation"
    >
      {#each tabs as tab (tab.id)}
        {@const isActive = activeTab === tab.id || (tab.id === 'security' && activeTab === 'audit')}
        <button
          type="button"
          data-testid={tab.testid}
          aria-current={isActive ? 'page' : undefined}
          onclick={() => switchTab(tab.id)}
          class="gh-tab-item {isActive ? 'active' : ''}"
        >
          <Icons name={tab.icon} size={15} class={isActive ? 'text-gh-fg' : 'text-gh-muted'} />
          <span>{tab.label}</span>
          {#if tab.taintedCount && tab.taintedCount > 0}
            <span
              data-testid="nav-security-tainted-badge"
              class="gh-pill gh-pill-attention px-1.5 py-0 font-mono text-[10px]"
              title="{tab.taintedCount} tainted agent capability token(s) require human review"
            >
              <Icons name="shield-alert" size={10} />
              <span>{tab.taintedCount} tainted</span>
            </span>
          {:else if tab.count && tab.count > 0}
            <span class="gh-counter">{tab.count}</span>
          {/if}
        </button>
      {/each}
    </nav>
  </div>

  <!-- Archived Repository Notice Bar -->
  {#if selectedRepo?.is_archived}
    <div class="border-b border-gh-attention-border bg-gh-attention-subtle/70 px-4 py-2 text-center text-xs font-medium text-gh-attention">
      <span class="inline-flex items-center gap-1.5">
        <Icons name="archive" size={14} />
        <span>
          This repository has been archived and is now <strong>read-only</strong>. Audit history and change stacks remain browsable.
        </span>
      </span>
    </div>
  {/if}

  <!-- Repository Tab Body -->
  <div class="gh-page-wide">
    {#if loadingRepo && !selectedRepo}
      <div class="gh-card p-10 text-center text-xs text-gh-muted">
        Loading {owner}/{repo}…
      </div>
    {:else if repoLoadError && !selectedRepo}
      <div class="gh-empty mx-auto max-w-xl">
        <div class="mx-auto flex h-12 w-12 items-center justify-center rounded-full border border-gh-danger-border bg-gh-danger-subtle text-gh-danger">
          <Icons name="alert" size={20} />
        </div>
        <h2 class="mt-3 text-base font-semibold text-gh-fg">Repository unavailable</h2>
        <p class="mt-1 text-xs text-gh-muted">{repoLoadError}</p>
        <div class="mt-4 flex justify-center gap-2">
          <button type="button" onclick={() => onNavigate('/repositories')} class="gh-btn">
            Browse Repositories
          </button>
          <button type="button" onclick={() => void refreshAllRepoData()} class="gh-btn-primary">
            Retry
          </button>
        </div>
      </div>
    {:else if selectedRepo}
      {#if activeTab === 'code'}
        <CodeBrowserPanel
          owner={selectedRepo.owner_slug}
          repo={selectedRepo.name}
          defaultBranch={selectedRepo.default_branch}
          {selectedRepo}
          repoSummary={selectedRepoSummary}
          initialRef={codeRef}
          initialPath={codePath}
          onLocationChange={handleCodeLocationChange}
          {onNavigate}
          onNotify={onNotify}
        />
      {:else if activeTab === 'stacks'}
        <StackReviewWorkbench
          owner={selectedRepo.owner_slug}
          repo={selectedRepo.name}
          {stacks}
          {selectedStackId}
          selectedStack={selectedStackDetail}
          {selectedJJChangeId}
          refreshSignal={sseTick}
          onSelectStack={handleSelectStack}
          onSelectChange={handleSelectChange}
          onRefreshStacks={() => refreshStacks(selectedRepo.owner_slug, selectedRepo.name)}
          {onNavigate}
          onNotify={onNotify}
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
          onRefreshIntents={() => refreshIntents(selectedRepo.owner_slug, selectedRepo.name)}
          onRefreshTokens={() => refreshTokens(selectedRepo.owner_slug, selectedRepo.name)}
          onNotify={onNotify}
        />
      {:else if activeTab === 'runs'}
        <AgentRunsPanel
          owner={selectedRepo.owner_slug}
          repo={selectedRepo.name}
          {stacks}
          {intents}
          {agents}
          {sseTick}
          {onNavigate}
          {onNotify}
        />
      {:else if activeTab === 'releases'}
        <ReleasesPanel
          owner={selectedRepo.owner_slug}
          repo={selectedRepo.name}
          defaultBranch={selectedRepo.default_branch}
          onReleasesChanged={(c) => (releasesCount = c)}
          onNotify={onNotify}
        />
      {:else if activeTab === 'security'}
        <RepoSecurityPanel
          owner={selectedRepo.owner_slug}
          repo={selectedRepo.name}
          {selectedRepo}
          {tokens}
          {agents}
          {sseTick}
          onTokensChanged={() => refreshTokens(selectedRepo.owner_slug, selectedRepo.name)}
          onRepoChanged={() => loadRepositoryMetadata(selectedRepo.owner_slug, selectedRepo.name)}
          {onNavigate}
          {onNotify}
        />
      {:else if activeTab === 'settings'}
        <RepoTokenPanel
          {selectedRepo}
          {currentUser}
          {agents}
          {tokens}
          {intents}
          {stacks}
          onRepositoriesChanged={async (slug) => {
            await onRepositoriesChanged(slug);
            if (slug === '') {
              onNavigate('/repositories');
            } else if (slug && slug !== `${owner}/${repo}`) {
              const [o, n] = slug.split('/');
              if (o && n) onNavigate(repoTabPath(o, n, 'code'));
            } else {
              await refreshAllRepoData(owner, repo);
            }
          }}
          {onAgentsChanged}
          onTokensChanged={() => refreshTokens(selectedRepo.owner_slug, selectedRepo.name)}
          {onNavigate}
          onNotify={onNotify}
        />
      {:else if activeTab === 'audit'}
        <div class="space-y-3" data-testid="repo-legacy-audit-view">
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-gh-border bg-gh-subtle px-3.5 py-2 text-xs">
            <div class="flex items-center gap-2 text-gh-muted">
              <Icons name="shield-check" size={14} class="text-gh-accent" />
              <span>Viewing repository audit ledger. Security tokens, guardrails &amp; audit also live under the <strong class="text-gh-fg">Security</strong> tab.</span>
            </div>
            <button
              type="button"
              onclick={() => switchTab('security')}
              class="gh-btn py-0.5 text-[11px]"
            >
              Open Security Hub
            </button>
          </div>
          <AuditPanel
            owner={selectedRepo.owner_slug}
            repo={selectedRepo.name}
            isAdmin={currentUser?.role === 'admin'}
            events={auditEvents}
            nextCursor={auditNextCursor}
            loadingMore={loadingAuditMore}
            onLoadMore={loadMoreAudit}
            onRefresh={() => refreshAudit(selectedRepo.owner_slug, selectedRepo.name)}
            onNotify={onNotify}
          />
        </div>
      {/if}
    {/if}
  </div>
</div>

<style>
  .code-popover {
    width: 390px;
    max-width: calc(100vw - 24px);
  }
</style>
