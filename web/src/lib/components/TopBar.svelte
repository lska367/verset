<script lang="ts">
  import type { HealthzResponse, Repository } from '../types';
  import Icons, { type IconName } from './Icons.svelte';

  export type ActiveTab = 'stacks' | 'intents' | 'repos' | 'audit';

  interface TabCounts {
    stacks: number;
    intents: number;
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
    patValue: string;
    onSavePat: (val: string) => void;
    onClearPat: () => void;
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
    patValue,
    onSavePat,
    onClearPat,
    healthz,
    healthzError,
    onRefreshHealthz,
    theme,
    onToggleTheme,
    counts = { stacks: 0, intents: 0, tokens: 0, audit: 0 }
  }: Props = $props();

  let patDraft = $state('');
  let patInputOpen = $state(false);

  $effect(() => {
    patDraft = patValue;
  });

  function handlePatSubmit(e: SubmitEvent) {
    e.preventDefault();
    onSavePat(patDraft.trim());
    patInputOpen = false;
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

  const tabs: Array<{ id: ActiveTab; label: string; icon: IconName; testid: string; countKey: keyof TabCounts }> = [
    { id: 'stacks', label: 'Change Stacks', icon: 'git-pull-request', testid: 'nav-tab-stacks', countKey: 'stacks' },
    { id: 'intents', label: 'Intents & Plan Gate', icon: 'checklist', testid: 'nav-tab-intents', countKey: 'intents' },
    { id: 'repos', label: 'Settings & Tokens', icon: 'sliders', testid: 'nav-tab-repos', countKey: 'tokens' },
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

      <span class="text-gh-muted/60 select-none" aria-hidden="true">/</span>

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

    <!-- Right Control Cluster: Healthz + Human PAT + Refresh + Theme -->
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
          <span class="hidden font-mono text-[11px] text-gh-muted lg:inline">
            wal:{healthz.sqlite_wal ?? '?'} · jj:{healthz.jj_version ?? '?'} · git:{healthz.git_version ?? '?'}
          </span>
        {:else}
          <span>{healthzError ? 'API offline' : 'Checking…'}</span>
        {/if}
      </button>

      <!-- Human PAT (vsp_...) -->
      <div class="flex items-center gap-1.5">
        <span
          data-testid="pat-status"
          class="hidden items-center gap-1 rounded-md border px-2 py-1 font-mono text-[11px] md:inline-flex {patValue
            ? 'border-gh-success-border bg-gh-success-subtle text-gh-success'
            : 'border-gh-attention-border bg-gh-attention-subtle text-gh-attention'}"
        >
          <Icons name="key" size={12} />
          PAT: {maskPat(patValue)}
        </span>
        <button
          type="button"
          data-testid="pat-toggle-btn"
          onclick={() => (patInputOpen = !patInputOpen)}
          class="gh-btn"
        >
          <Icons name="key" size={13} class="text-gh-muted" />
          <span>{patInputOpen ? 'Close PAT' : 'Configure PAT'}</span>
        </button>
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

  <!-- Collapsible PAT Drawer -->
  {#if patInputOpen}
    <div class="border-t border-gh-border bg-gh-subtle">
      <form
        onsubmit={handlePatSubmit}
        data-testid="pat-config-panel"
        class="mx-auto flex max-w-[1440px] flex-wrap items-center gap-2.5 px-4 py-2.5 sm:px-6"
      >
        <label for="pat-input" class="flex items-center gap-1.5 text-xs font-medium text-gh-fg">
          <Icons name="lock" size={13} class="text-gh-muted" />
          <span>Human PAT (<code class="font-mono text-gh-accent">vsp_…</code>, stored in sessionStorage)</span>
        </label>
        <input
          id="pat-input"
          data-testid="pat-input"
          type="password"
          bind:value={patDraft}
          placeholder="vsp_..."
          autocomplete="off"
          class="gh-input min-w-[260px] flex-1 font-mono"
        />
        <button type="submit" data-testid="pat-save-btn" class="gh-btn-primary">
          Save PAT
        </button>
        <button type="button" data-testid="pat-clear-btn" onclick={handleClearPat} class="gh-btn">
          Clear
        </button>
      </form>
    </div>
  {/if}

  <!-- Row 2: GitHub Repository Underline Navigation -->
  <nav class="mx-auto flex max-w-[1440px] items-center gap-1 overflow-x-auto px-4 sm:px-6" aria-label="Workspace navigation">
    {#each tabs as tab (tab.id)}
      {@const isActive = activeTab === tab.id}
      {@const count = counts[tab.countKey] ?? 0}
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
