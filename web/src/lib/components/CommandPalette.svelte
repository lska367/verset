<script lang="ts">
  import type { GlobalSearchResponse, RepoSummary, User } from '../types';
  import * as api from '../api';
  import { repoTabPath } from '../router';
  import { statusBadgeClasses } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    open: boolean;
    repos: RepoSummary[];
    currentUser: User | null;
    onClose: () => void;
    onNavigate: (path: string) => void;
    onOpenNewRepo: () => void;
    onToggleTheme: () => void;
  }

  let {
    open,
    repos,
    currentUser,
    onClose,
    onNavigate,
    onOpenNewRepo,
    onToggleTheme
  }: Props = $props();

  interface PaletteItem {
    id: string;
    group: string;
    title: string;
    subtitle?: string;
    badge?: string;
    icon: IconName;
    action: () => void;
  }

  let query = $state('');
  let loading = $state(false);
  let error = $state<string | null>(null);
  let results = $state<GlobalSearchResponse | null>(null);
  let activeIndex = $state(0);
  let inputEl = $state<HTMLInputElement | null>(null);

  let debounceTimer: ReturnType<typeof setTimeout> | null = null;
  let searchSeq = 0;

  $effect(() => {
    if (open) {
      query = '';
      results = null;
      error = null;
      activeIndex = 0;
      setTimeout(() => inputEl?.focus(), 10);
    } else if (debounceTimer) {
      clearTimeout(debounceTimer);
      debounceTimer = null;
    }
  });

  $effect(() => {
    if (!open) return;
    const q = query.trim();
    if (debounceTimer) clearTimeout(debounceTimer);
    if (!q) {
      results = null;
      loading = false;
      error = null;
      return;
    }

    const seq = ++searchSeq;
    loading = true;
    error = null;
    debounceTimer = setTimeout(async () => {
      try {
        const res = await api.searchGlobal({ q, type: 'all', limit: 6 });
        if (seq === searchSeq) {
          results = res;
          activeIndex = 0;
        }
      } catch (err) {
        if (seq === searchSeq) {
          error = err instanceof Error ? err.message : 'Search failed';
          results = null;
        }
      } finally {
        if (seq === searchSeq) {
          loading = false;
        }
      }
    }, 180);
  });

  function splitSlug(slug: string): [string, string] {
    const idx = slug.indexOf('/');
    if (idx === -1) return [slug, ''];
    return [slug.slice(0, idx), slug.slice(idx + 1)];
  }

  function runAndClose(fn: () => void) {
    fn();
    onClose();
  }

  const quickNavItems = $derived.by(() => {
    const navs: PaletteItem[] = [
      {
        id: 'nav-home',
        group: 'Quick Navigation',
        title: 'Home Dashboard',
        subtitle: '/',
        icon: 'home',
        action: () => onNavigate('/')
      },
      {
        id: 'nav-repos',
        group: 'Quick Navigation',
        title: 'Repositories Directory',
        subtitle: '/repositories',
        icon: 'repo',
        action: () => onNavigate('/repositories')
      },
      {
        id: 'nav-agents',
        group: 'Quick Navigation',
        title: 'Agent Mission Control',
        subtitle: '/agents — HITL queues, taint radar, fleet & telemetry',
        icon: 'bot',
        action: () => onNavigate('/agents')
      },
      {
        id: 'nav-orgs',
        group: 'Quick Navigation',
        title: 'Organizations',
        subtitle: '/orgs',
        icon: 'org',
        action: () => onNavigate('/orgs')
      },
      {
        id: 'nav-people',
        group: 'Quick Navigation',
        title: 'People Directory',
        subtitle: '/people',
        icon: 'people',
        action: () => onNavigate('/people')
      },
      {
        id: 'nav-notifications',
        group: 'Quick Navigation',
        title: 'Notifications Inbox',
        subtitle: '/notifications',
        icon: 'bell',
        action: () => onNavigate('/notifications')
      },
      {
        id: 'nav-settings',
        group: 'Quick Navigation',
        title: 'Account Settings & SSH Keys',
        subtitle: '/settings',
        icon: 'sliders',
        action: () => onNavigate('/settings')
      },
      {
        id: 'act-new-repo',
        group: 'Quick Navigation',
        title: 'Create New Repository',
        subtitle: 'Initialize a personal or organization repository',
        icon: 'plus',
        action: () => onOpenNewRepo()
      },
      {
        id: 'act-theme',
        group: 'Quick Navigation',
        title: 'Toggle Light / Dark Theme',
        subtitle: 'Switch Primer surface polarity',
        icon: 'sun',
        action: () => onToggleTheme()
      }
    ];
    if (currentUser?.role === 'admin') {
      navs.splice(7, 0, {
        id: 'nav-audit',
        group: 'Quick Navigation',
        title: 'Global Audit Ledger',
        subtitle: '/audit',
        icon: 'shield',
        action: () => onNavigate('/audit')
      });
    }
    const q = query.trim().toLowerCase();
    if (!q) return navs.slice(0, 7);
    return navs.filter(
      (item) =>
        item.title.toLowerCase().includes(q) ||
        (item.subtitle || '').toLowerCase().includes(q)
    );
  });

  const flatItems = $derived.by(() => {
    const items: PaletteItem[] = [...quickNavItems];
    const q = query.trim();

    if (!q) {
      for (const r of repos.slice(0, 6)) {
        const slug = `${r.owner_slug}/${r.name}`;
        items.push({
          id: `local-repo-${r.id}`,
          group: 'Repositories',
          title: slug,
          subtitle: r.description || `Default branch: ${r.default_branch}`,
          badge: r.visibility,
          icon: r.visibility === 'public' ? 'repo' : 'lock',
          action: () => onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)
        });
      }
      return items;
    }

    if (results) {
      for (const r of results.repositories) {
        const slug = `${r.owner_slug}/${r.name}`;
        items.push({
          id: `repo-${r.id}`,
          group: 'Repositories',
          title: slug,
          subtitle: r.description || `${r.open_stacks_count} open stacks`,
          badge: r.visibility,
          icon: r.visibility === 'public' ? 'repo' : 'lock',
          action: () => onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)
        });
      }
      for (const hit of results.code) {
        const [o, n] = splitSlug(hit.repo_slug);
        items.push({
          id: `code-${hit.repo_id}-${hit.path}-${hit.line_number}`,
          group: 'Code Matches',
          title: `${hit.repo_slug}:${hit.path}:${hit.line_number}`,
          subtitle: hit.line.trim(),
          icon: 'code',
          action: () =>
            onNavigate(repoTabPath(o, n, 'code', { ref: hit.ref, path: hit.path }))
        });
      }
      for (const st of results.stacks) {
        const [o, n] = splitSlug(st.repo_slug);
        items.push({
          id: `stack-${st.id}`,
          group: 'Change Stacks',
          title: `#${st.sequence_no} ${st.title}`,
          subtitle: `${st.repo_slug} · ${st.change_count} change(s)`,
          badge: st.status,
          icon: 'git-pull-request',
          action: () => onNavigate(repoTabPath(o, n, 'stacks', { stackId: st.id }))
        });
      }
      for (const intent of results.intents) {
        const [o, n] = splitSlug(intent.repo_slug);
        items.push({
          id: `intent-${intent.id}`,
          group: 'Intents',
          title: `#${intent.sequence_no} ${intent.title}`,
          subtitle: `${intent.repo_slug} · ${intent.linked_stacks_count} stack(s)`,
          badge: intent.status,
          icon: 'checklist',
          action: () => onNavigate(repoTabPath(o, n, 'intents', { intentId: intent.id }))
        });
      }
      for (const org of results.organizations) {
        items.push({
          id: `org-${org.org_id}`,
          group: 'Organizations',
          title: org.display_name || org.slug,
          subtitle: `orgs/${org.slug} · ${org.repo_count} repos · ${org.member_count} members`,
          badge: org.my_role,
          icon: 'org',
          action: () => onNavigate(`/orgs/${encodeURIComponent(org.slug)}`)
        });
      }
      for (const u of results.users) {
        items.push({
          id: `user-${u.id}`,
          group: 'People',
          title: `@${u.username}${u.display_name && u.display_name !== u.username ? ` · ${u.display_name}` : ''}`,
          subtitle: `${u.owned_repos_count} repos · ${u.org_count} orgs`,
          badge: u.role,
          icon: 'user',
          action: () => onNavigate(`/people/${encodeURIComponent(u.username)}`)
        });
      }
    }

    return items;
  });

  const groupedItems = $derived.by(() => {
    const groups: Array<{ name: string; items: Array<{ item: PaletteItem; index: number }> }> = [];
    const map = new Map<string, Array<{ item: PaletteItem; index: number }>>();
    flatItems.forEach((item, index) => {
      let arr = map.get(item.group);
      if (!arr) {
        arr = [];
        map.set(item.group, arr);
        groups.push({ name: item.group, items: arr });
      }
      arr.push({ item, index });
    });
    return groups;
  });

  function handleKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      e.preventDefault();
      onClose();
      return;
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (flatItems.length > 0) {
        activeIndex = (activeIndex + 1) % flatItems.length;
      }
      return;
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (flatItems.length > 0) {
        activeIndex = (activeIndex - 1 + flatItems.length) % flatItems.length;
      }
      return;
    }
    if (e.key === 'Enter') {
      e.preventDefault();
      const selected = flatItems[activeIndex];
      if (selected) {
        runAndClose(selected.action);
      } else if (query.trim()) {
        runAndClose(() => onNavigate(`/search?q=${encodeURIComponent(query.trim())}`));
      }
    }
  }
</script>

{#if open}
  <div class="gh-modal-backdrop" data-testid="command-palette">
    <button
      type="button"
      aria-label="Close command palette"
      onclick={onClose}
      class="fixed inset-0 cursor-default bg-transparent"
    ></button>

    <div
      role="dialog"
      aria-modal="true"
      aria-label="Global Command Palette"
      class="gh-modal gh-modal-lg relative z-10 flex max-h-[78vh] flex-col"
    >
      <!-- Search Input Bar -->
      <div class="flex items-center gap-2.5 border-b border-gh-border bg-gh-canvas px-3.5 py-2.5">
        <Icons name="search" size={16} class="text-gh-muted" />
        <input
          bind:this={inputEl}
          bind:value={query}
          onkeydown={handleKeydown}
          data-testid="command-palette-input"
          type="text"
          aria-label="Search Verset"
          placeholder="Search repositories, code, stacks, intents, organizations, people, or jump to a page…"
          class="w-full bg-transparent text-sm text-gh-fg placeholder:text-gh-muted focus:outline-none"
        />
        {#if loading}
          <span class="shrink-0 font-mono text-[11px] text-gh-muted">Searching…</span>
        {:else if query}
          <button
            type="button"
            onclick={() => (query = '')}
            aria-label="Clear search"
            class="text-gh-muted hover:text-gh-fg"
          >
            <Icons name="x" size={14} />
          </button>
        {/if}
        <kbd class="gh-kbd">Esc</kbd>
      </div>

      <!-- Results Body -->
      <div class="flex-1 overflow-y-auto p-2">
        {#if error}
          <div class="m-2 rounded-md border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-xs text-gh-danger">
            {error}
          </div>
        {/if}

        {#if groupedItems.length === 0 && !loading}
          <div class="py-10 text-center text-xs text-gh-muted">
            No matches for <span class="font-mono font-semibold text-gh-fg">"{query}"</span>. Press
            <kbd class="gh-kbd mx-1">Enter</kbd> to open full search.
          </div>
        {:else}
          {#each groupedItems as grp (grp.name)}
            <div class="mb-2 last:mb-0">
              <div class="px-2.5 py-1 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
                {grp.name}
              </div>
              <div class="space-y-0.5">
                {#each grp.items as entry (entry.item.id)}
                  {@const isSelected = entry.index === activeIndex}
                  <button
                    type="button"
                    onmouseenter={() => (activeIndex = entry.index)}
                    onclick={() => runAndClose(entry.item.action)}
                    class="flex w-full items-center justify-between gap-3 rounded-md px-2.5 py-2 text-left text-xs transition-colors {isSelected
                      ? 'bg-gh-accent-subtle text-gh-fg'
                      : 'text-gh-fg hover:bg-gh-subtle'}"
                  >
                    <div class="flex min-w-0 items-center gap-2.5">
                      <Icons
                        name={entry.item.icon}
                        size={14}
                        class={isSelected ? 'text-gh-accent' : 'text-gh-muted'}
                      />
                      <div class="min-w-0">
                        <div class="truncate font-semibold">{entry.item.title}</div>
                        {#if entry.item.subtitle}
                          <div class="truncate font-mono text-[11px] text-gh-muted">
                            {entry.item.subtitle}
                          </div>
                        {/if}
                      </div>
                    </div>
                    {#if entry.item.badge}
                      <span class="gh-label shrink-0 border {statusBadgeClasses(entry.item.badge)}">
                        {entry.item.badge}
                      </span>
                    {/if}
                  </button>
                {/each}
              </div>
            </div>
          {/each}
        {/if}
      </div>

      <!-- Footer -->
      <div class="flex flex-wrap items-center justify-between gap-2 border-t border-gh-border bg-gh-subtle px-3.5 py-2 text-[11px] text-gh-muted">
        <div class="flex items-center gap-3">
          <span><kbd class="gh-kbd">↑</kbd><kbd class="gh-kbd ml-0.5">↓</kbd> Navigate</span>
          <span><kbd class="gh-kbd">↵</kbd> Open</span>
          <span><kbd class="gh-kbd">Esc</kbd> Close</span>
        </div>
        {#if query.trim()}
          <button
            type="button"
            data-testid="command-palette-view-all"
            onclick={() =>
              runAndClose(() => onNavigate(`/search?q=${encodeURIComponent(query.trim())}`))}
            class="inline-flex items-center gap-1 font-semibold text-gh-accent hover:underline"
          >
            <span>View all results in /search?q={query.trim()}</span>
            <Icons name="arrow-right" size={12} />
          </button>
        {:else}
          <button
            type="button"
            onclick={() => runAndClose(() => onNavigate('/search'))}
            class="font-medium text-gh-accent hover:underline"
          >
            Open full search
          </button>
        {/if}
      </div>
    </div>
  </div>
{/if}
