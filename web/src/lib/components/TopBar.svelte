<script lang="ts">
  import type { HealthzResponse, Repository } from '../types';
  import { statusBadgeClasses } from '../format';

  export type ActiveTab = 'stacks' | 'intents' | 'repos' | 'audit';

  interface Props {
    activeTab: ActiveTab;
    onTabChange: (tab: ActiveTab) => void;
    repositories: Repository[];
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
  }

  let {
    activeTab,
    onTabChange,
    repositories,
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
    onToggleTheme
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
    if (token.length <= 12) return `${token.slice(0, 4)}...`;
    return `${token.slice(0, 8)}...${token.slice(-4)}`;
  }

  const tabs: Array<{ id: ActiveTab; label: string; testid: string }> = [
    { id: 'stacks', label: 'Change Stacks & Review', testid: 'nav-tab-stacks' },
    { id: 'intents', label: 'Intents & HITL-1 Gate', testid: 'nav-tab-intents' },
    { id: 'repos', label: 'Repos, Mirror & Tokens', testid: 'nav-tab-repos' },
    { id: 'audit', label: 'Audit Ledger', testid: 'nav-tab-audit' }
  ];
</script>

<header class="sticky top-0 z-30 border-b border-slate-200 bg-white/95 backdrop-blur dark:border-slate-800 dark:bg-slate-950/95">
  <div class="mx-auto max-w-[1600px] px-4 py-2.5">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <!-- Brand + Repo Switcher -->
      <div class="flex flex-wrap items-center gap-3">
        <div class="flex items-center gap-2" data-testid="verset-brand">
          <div class="flex h-8 w-8 items-center justify-center rounded-lg bg-sky-600 text-sm font-bold text-white shadow-sm">
            V
          </div>
          <div>
            <div class="flex items-center gap-1.5">
              <span class="text-base font-semibold tracking-tight text-slate-900 dark:text-white">Verset</span>
              <span class="rounded border border-sky-500/30 bg-sky-500/10 px-1.5 py-0.5 font-mono text-[10px] font-medium text-sky-700 dark:text-sky-300">
                v0.1
              </span>
            </div>
            <p class="text-[11px] text-slate-500 dark:text-slate-400">Zero-Trust AI-Native HITL Forge</p>
          </div>
        </div>

        <div class="h-6 w-px bg-slate-200 dark:bg-slate-800 hidden sm:block"></div>

        <div class="flex items-center gap-2">
          <label for="repo-selector" class="text-xs font-medium text-slate-500 dark:text-slate-400">Repo</label>
          <select
            id="repo-selector"
            data-testid="repo-selector"
            value={selectedRepoSlug}
            onchange={(e) => onSelectRepo((e.currentTarget as HTMLSelectElement).value)}
            class="rounded-md border border-slate-300 bg-white px-2.5 py-1.5 font-mono text-xs text-slate-900 shadow-sm focus:border-sky-500 focus:outline-none focus:ring-1 focus:ring-sky-500 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100"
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
          <button
            type="button"
            data-testid="refresh-all-btn"
            onclick={onRefreshAll}
            title="Refresh workspace data"
            class="rounded-md border border-slate-300 bg-white px-2.5 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"
          >
            Refresh
          </button>
        </div>
      </div>

      <!-- Healthz + Human PAT + Theme -->
      <div class="flex flex-wrap items-center gap-2.5">
        <!-- /api/v1/healthz Badge -->
        <button
          type="button"
          data-testid="healthz-badge"
          onclick={onRefreshHealthz}
          title="Click to re-check /api/v1/healthz"
          class="flex items-center gap-2 rounded-md border px-2.5 py-1 text-xs {healthz && healthz.status === 'ok'
            ? statusBadgeClasses('ok')
            : statusBadgeClasses('failed')}"
        >
          <span
            class="h-2 w-2 rounded-full {healthz && healthz.status === 'ok'
              ? 'bg-emerald-500'
              : 'bg-rose-500'}"
          ></span>
          {#if healthz}
            <span class="font-medium">API {healthz.status}</span>
            <span class="hidden md:inline font-mono text-[11px] opacity-85">
              wal:{healthz.sqlite_wal ?? '?'} · jj:{healthz.jj_version ?? '?'} · git:{healthz.git_version ?? '?'}
            </span>
          {:else}
            <span class="font-medium">{healthzError ? 'API offline' : 'Checking...'}</span>
          {/if}
        </button>

        <!-- Human PAT (vsp_...) -->
        <div class="flex items-center gap-1.5">
          <span
            data-testid="pat-status"
            class="rounded-md border px-2 py-1 font-mono text-xs {patValue
              ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
              : 'border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300'}"
          >
            PAT: {maskPat(patValue)}
          </span>
          <button
            type="button"
            data-testid="pat-toggle-btn"
            onclick={() => (patInputOpen = !patInputOpen)}
            class="rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
          >
            {patInputOpen ? 'Close PAT' : 'Configure PAT'}
          </button>
        </div>

        <button
          type="button"
          data-testid="theme-toggle"
          onclick={onToggleTheme}
          title="Toggle light/dark theme"
          class="rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
        >
          {theme === 'dark' ? 'Light' : 'Dark'}
        </button>
      </div>
    </div>

    {#if patInputOpen}
      <form
        onsubmit={handlePatSubmit}
        data-testid="pat-config-panel"
        class="mt-2.5 flex flex-wrap items-center gap-2 rounded-lg border border-slate-200 bg-slate-50 p-2.5 dark:border-slate-800 dark:bg-slate-900"
      >
        <label for="pat-input" class="text-xs font-medium text-slate-700 dark:text-slate-300">
          Human PAT (<code class="font-mono text-sky-600 dark:text-sky-400">vsp_...</code>, stored in sessionStorage):
        </label>
        <input
          id="pat-input"
          data-testid="pat-input"
          type="password"
          bind:value={patDraft}
          placeholder="vsp_..."
          autocomplete="off"
          class="min-w-[260px] flex-1 rounded-md border border-slate-300 bg-white px-2.5 py-1 font-mono text-xs text-slate-900 focus:border-sky-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
        />
        <button
          type="submit"
          data-testid="pat-save-btn"
          class="rounded-md bg-sky-600 px-3 py-1 text-xs font-medium text-white hover:bg-sky-500"
        >
          Save PAT
        </button>
        <button
          type="button"
          data-testid="pat-clear-btn"
          onclick={handleClearPat}
          class="rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-300 dark:hover:bg-slate-800"
        >
          Clear
        </button>
      </form>
    {/if}

    <!-- Navigation Tabs -->
    <nav class="mt-2.5 flex flex-wrap gap-1 border-t border-slate-200/80 pt-2 dark:border-slate-800/80" aria-label="Workspace navigation">
      {#each tabs as tab (tab.id)}
        <button
          type="button"
          data-testid={tab.testid}
          onclick={() => onTabChange(tab.id)}
          class="rounded-md px-3 py-1.5 text-xs font-medium transition-colors {activeTab === tab.id
            ? 'bg-sky-600 text-white shadow-sm'
            : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100'}"
        >
          {tab.label}
        </button>
      {/each}
    </nav>
  </div>
</header>
