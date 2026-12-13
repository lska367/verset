<script lang="ts">
  import type {
    AgentsMDResponse,
    BlameLine,
    BranchInfo,
    CommitInfo,
    CompareResult,
    FileBlob,
    LexicalSearchResult,
    RepoMemoryEntry,
    TagInfo,
    TreeEntry
  } from '../types';
  import * as api from '../api';
  import { detectLanguage, highlightCodeLine, parseUnifiedFileDiff } from '../diff';
  import { formatBytes, formatUTC, shortID, statusBadgeClasses } from '../format';
  import { renderMarkdownSafe } from '../markdown';
  import Icons from './Icons.svelte';

  type CodeSubView = 'files' | 'commits' | 'compare' | 'search' | 'agents-md' | 'memory';

  interface Props {
    owner: string;
    repo: string;
    defaultBranch: string;
    initialRef?: string;
    initialPath?: string;
    onLocationChange?: (ref: string, path: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    defaultBranch,
    initialRef = '',
    initialPath = '',
    onLocationChange,
    onNotify
  }: Props = $props();

  let subView = $state<CodeSubView>('files');
  let activeRef = $state('');
  let activePath = $state('');
  let branches = $state<BranchInfo[]>([]);
  let tags = $state<TagInfo[]>([]);
  let loadingRefs = $state(false);

  // Branch create popover
  let showCreateBranch = $state(false);
  let newBranchName = $state('');
  let newBranchTarget = $state('');
  let branchBusy = $state(false);

  // Files / Blob / Blame state
  let treeEntries = $state<TreeEntry[]>([]);
  let activeBlob = $state<FileBlob | null>(null);
  let blameLines = $state<BlameLine[]>([]);
  let showBlame = $state(false);
  let renderMdPreview = $state(true);
  let loadingFiles = $state(false);
  let filesError = $state<string | null>(null);

  // Commits state
  let commits = $state<CommitInfo[]>([]);
  let commitsOffset = $state(0);
  let commitsLimit = 25;
  let commitsPathFilter = $state('');
  let loadingCommits = $state(false);
  let expandedCommitSha = $state<string | null>(null);

  // Compare state
  let compareBase = $state('');
  let compareHead = $state('');
  let compareResult = $state<CompareResult | null>(null);
  let loadingCompare = $state(false);
  let compareError = $state<string | null>(null);

  // Search state
  let searchQuery = $state('');
  let searchGlob = $state('');
  let searchRegex = $state(false);
  let searchCaseSensitive = $state(false);
  let searchResult = $state<LexicalSearchResult | null>(null);
  let searching = $state(false);
  let searchError = $state<string | null>(null);

  // AGENTS.md state
  let agentsMD = $state<AgentsMDResponse | null>(null);
  let agentsMDRaw = $state(false);
  let loadingAgentsMD = $state(false);
  let agentsMDError = $state<string | null>(null);

  // Repo Memory state
  let memoryEntries = $state<RepoMemoryEntry[]>([]);
  let memoryCategoryFilter = $state('');
  let loadingMemory = $state(false);
  let memKey = $state('');
  let memCategory = $state('architecture');
  let memContent = $state('');
  let savingMemory = $state(false);

  const breadcrumbs = $derived.by(() => {
    if (!activePath) return [] as Array<{ name: string; path: string }>;
    const segs = activePath.split('/').filter(Boolean);
    const out: Array<{ name: string; path: string }> = [];
    let acc = '';
    for (const seg of segs) {
      acc = acc ? `${acc}/${seg}` : seg;
      out.push({ name: seg, path: acc });
    }
    return out;
  });

  const sortedTreeEntries = $derived(
    [...treeEntries].sort((a, b) => {
      if (a.type !== b.type) {
        if (a.type === 'tree') return -1;
        if (b.type === 'tree') return 1;
      }
      return a.name.localeCompare(b.name);
    })
  );

  const isMarkdownBlob = $derived(
    Boolean(activeBlob && /\.(md|markdown)$/i.test(activeBlob.path))
  );

  const activeBlobLines = $derived.by(() => {
    if (!activeBlob || activeBlob.is_binary) return [] as Array<{ lineNo: number; html: string }>;
    const lang = detectLanguage(activeBlob.path);
    const rawLines = activeBlob.content.replace(/\r\n/g, '\n').split('\n');
    return rawLines.map((line, i) => ({
      lineNo: i + 1,
      html: highlightCodeLine(line, lang)
    }));
  });

  let lastLoadedRepoKey = '';
  let lastLoadedLocKey = '';

  // Sync repo switch & external URL changes without double-fetching on internal clicks
  $effect(() => {
    const o = owner;
    const r = repo;
    const defBr = defaultBranch || 'main';
    if (!o || !r) return;
    const repoKey = `${o}/${r}`;
    const targetRef = initialRef || defBr;
    const targetPath = initialPath || '';
    const locKey = `${repoKey}@${targetRef}:${targetPath}`;

    if (repoKey !== lastLoadedRepoKey) {
      lastLoadedRepoKey = repoKey;
      lastLoadedLocKey = locKey;
      activeRef = targetRef;
      activePath = targetPath;
      compareBase = defBr;
      compareHead = targetRef;
      activeBlob = null;
      showBlame = false;
      blameLines = [];
      void loadRefs(o, r);
      void loadPath(o, r, targetRef, targetPath);
    } else if (locKey !== lastLoadedLocKey) {
      lastLoadedLocKey = locKey;
      activeRef = targetRef;
      activePath = targetPath;
      void loadPath(o, r, targetRef, targetPath);
    }
  });

  async function loadRefs(o: string, r: string) {
    loadingRefs = true;
    try {
      const [brList, tagList] = await Promise.all([
        api.listBranches(o, r).catch(() => [] as BranchInfo[]),
        api.listTags(o, r).catch(() => [] as TagInfo[])
      ]);
      branches = brList;
      tags = tagList;
      if (brList.length > 0 && !compareHead) {
        compareHead = brList[0].name;
      }
    } finally {
      loadingRefs = false;
    }
  }

  async function loadPath(o: string, r: string, ref: string, targetPath: string) {
    loadingFiles = true;
    filesError = null;
    showBlame = false;
    blameLines = [];
    try {
      // If empty path, definitely a directory tree
      if (!targetPath) {
        const res = await api.getTree(o, r, ref, '');
        treeEntries = res.entries ?? [];
        activeBlob = null;
        return;
      }
      // Try tree first; if it fails or returns empty while blob succeeds, open blob.
      try {
        const treeRes = await api.getTree(o, r, ref, targetPath);
        if (treeRes.entries && treeRes.entries.length > 0) {
          treeEntries = treeRes.entries;
          activeBlob = null;
          return;
        }
      } catch {
        // likely a file path
      }
      const blobRes = await api.getBlob(o, r, targetPath, ref);
      activeBlob = blobRes;
    } catch (err) {
      filesError = err instanceof Error ? err.message : 'Failed to load repository path';
      treeEntries = [];
      activeBlob = null;
    } finally {
      loadingFiles = false;
    }
  }

  function navigateTo(ref: string, path: string, entryType?: string) {
    lastLoadedLocKey = `${owner}/${repo}@${ref}:${path}`;
    activeRef = ref;
    activePath = path;
    subView = 'files';
    onLocationChange?.(ref, path);
    if (entryType === 'blob') {
      void loadFileBlob(owner, repo, ref, path);
    } else if (entryType === 'tree' || !path) {
      void loadDirectoryTree(owner, repo, ref, path);
    } else {
      void loadPath(owner, repo, ref, path);
    }
  }

  async function loadDirectoryTree(o: string, r: string, ref: string, dirPath: string) {
    loadingFiles = true;
    filesError = null;
    activeBlob = null;
    showBlame = false;
    blameLines = [];
    try {
      const res = await api.getTree(o, r, ref, dirPath);
      treeEntries = res.entries ?? [];
    } catch (err) {
      filesError = err instanceof Error ? err.message : 'Failed to load tree';
      treeEntries = [];
    } finally {
      loadingFiles = false;
    }
  }

  async function loadFileBlob(o: string, r: string, ref: string, filePath: string) {
    loadingFiles = true;
    filesError = null;
    showBlame = false;
    blameLines = [];
    try {
      activeBlob = await api.getBlob(o, r, filePath, ref);
    } catch (err) {
      filesError = err instanceof Error ? err.message : 'Failed to load file';
      activeBlob = null;
    } finally {
      loadingFiles = false;
    }
  }

  async function toggleBlameView() {
    if (!activeBlob) return;
    if (showBlame) {
      showBlame = false;
      return;
    }
    showBlame = true;
    if (blameLines.length > 0) return;
    loadingFiles = true;
    try {
      const res = await api.getBlame(owner, repo, activeBlob.path, activeRef);
      blameLines = res.lines ?? [];
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load blame');
      showBlame = false;
    } finally {
      loadingFiles = false;
    }
  }

  async function handleCreateBranch(e: SubmitEvent) {
    e.preventDefault();
    if (!newBranchName.trim()) return;
    branchBusy = true;
    try {
      const br = await api.createBranch(owner, repo, newBranchName.trim(), newBranchTarget.trim() || activeRef);
      newBranchName = '';
      showCreateBranch = false;
      await loadRefs(owner, repo);
      navigateTo(br.name, '');
      onNotify('success', `Created branch ${br.name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create branch');
    } finally {
      branchBusy = false;
    }
  }

  async function handleDeleteBranch(name: string) {
    branchBusy = true;
    try {
      await api.deleteBranch(owner, repo, name);
      await loadRefs(owner, repo);
      if (activeRef === name) {
        navigateTo(defaultBranch || 'main', '');
      }
      onNotify('success', `Deleted branch ${name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete branch');
    } finally {
      branchBusy = false;
    }
  }

  async function handleDownloadArchive(format: 'tar.gz' | 'zip') {
    const ref = activeRef || defaultBranch || 'main';
    try {
      await api.downloadAuthenticatedFile(
        api.archiveURL(owner, repo, ref, format),
        `${repo}-${ref.replaceAll('/', '-')}.${format}`
      );
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to download source archive');
    }
  }

  async function loadCommits(offset = 0) {
    loadingCommits = true;
    try {
      const res = await api.listCommits(owner, repo, {
        ref: activeRef,
        path: commitsPathFilter.trim() || undefined,
        limit: commitsLimit,
        offset
      });
      commits = res.items ?? [];
      commitsOffset = offset;
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to list commits');
      commits = [];
    } finally {
      loadingCommits = false;
    }
  }

  async function runCompare(e?: SubmitEvent) {
    e?.preventDefault();
    if (!compareHead.trim()) return;
    loadingCompare = true;
    compareError = null;
    try {
      compareResult = await api.compareRefs(
        owner,
        repo,
        compareBase.trim() || defaultBranch || 'main',
        compareHead.trim()
      );
    } catch (err) {
      compareError = err instanceof Error ? err.message : 'Compare failed';
      compareResult = null;
    } finally {
      loadingCompare = false;
    }
  }

  async function runSearch(e: SubmitEvent) {
    e.preventDefault();
    if (!searchQuery.trim()) return;
    searching = true;
    searchError = null;
    try {
      searchResult = await api.searchCode(owner, repo, {
        q: searchQuery.trim(),
        ref: activeRef,
        path_glob: searchGlob.trim() || undefined,
        is_regex: searchRegex,
        case_sensitive: searchCaseSensitive,
        limit: 50
      });
    } catch (err) {
      searchError = err instanceof Error ? err.message : 'Search failed';
      searchResult = null;
    } finally {
      searching = false;
    }
  }

  async function loadAgentsMD() {
    loadingAgentsMD = true;
    agentsMDError = null;
    try {
      agentsMD = await api.getAgentsMD(owner, repo, activeRef);
    } catch (err) {
      agentsMDError = err instanceof Error ? err.message : 'AGENTS.md not found';
      agentsMD = null;
    } finally {
      loadingAgentsMD = false;
    }
  }

  async function loadMemory() {
    loadingMemory = true;
    try {
      memoryEntries = await api.listMemory(owner, repo, memoryCategoryFilter || undefined);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load repo memory');
      memoryEntries = [];
    } finally {
      loadingMemory = false;
    }
  }

  async function handleUpsertMemory(e: SubmitEvent) {
    e.preventDefault();
    if (!memKey.trim() || !memContent.trim()) return;
    savingMemory = true;
    try {
      await api.upsertMemory(owner, repo, memKey.trim(), {
        category: memCategory.trim() || 'architecture',
        content: memContent
      });
      memKey = '';
      memContent = '';
      await loadMemory();
      onNotify('success', 'Saved repository memory entry');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to save memory entry');
    } finally {
      savingMemory = false;
    }
  }

  async function handleDeleteMemory(key: string) {
    try {
      await api.deleteMemory(owner, repo, key);
      await loadMemory();
      onNotify('success', `Deleted memory key "${key}"`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete memory entry');
    }
  }

  function editMemoryEntry(entry: RepoMemoryEntry) {
    memKey = entry.key;
    memCategory = entry.category;
    memContent = entry.content;
  }

  function switchSubView(next: CodeSubView) {
    subView = next;
    if (next === 'commits') void loadCommits(0);
    if (next === 'agents-md') void loadAgentsMD();
    if (next === 'memory') void loadMemory();
  }
</script>

<section class="space-y-4" data-testid="code-browser-panel">
  <!-- Top Toolbar: Ref Selector + Branch Actions + Source Archive Downloads -->
  <div class="gh-box p-3">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap items-center gap-2">
        <div class="relative flex items-center">
          <Icons name="git-branch" size={14} class="pointer-events-none absolute left-2.5 text-gh-muted" />
          <select
            aria-label="Select Git branch or tag"
            data-testid="code-ref-selector"
            value={activeRef}
            onchange={(e) => {
              const nextRef = (e.currentTarget as HTMLSelectElement).value;
              navigateTo(nextRef, activePath);
            }}
            class="gh-input min-w-[160px] cursor-pointer appearance-none pl-8 pr-7 font-mono text-xs font-semibold"
          >
            {#if branches.length === 0 && tags.length === 0}
              <option value={activeRef || defaultBranch}>{activeRef || defaultBranch}</option>
            {/if}
            {#if branches.length > 0}
              <optgroup label="Branches ({branches.length})">
                {#each branches as br (br.name)}
                  <option value={br.name}>{br.name}{br.is_default ? ' (default)' : ''}</option>
                {/each}
              </optgroup>
            {/if}
            {#if tags.length > 0}
              <optgroup label="Tags ({tags.length})">
                {#each tags as tg (tg.name)}
                  <option value={tg.name}>{tg.name}</option>
                {/each}
              </optgroup>
            {/if}
          </select>
          <Icons name="chevron-down" size={13} class="pointer-events-none absolute right-2 text-gh-muted" />
        </div>

        <button
          type="button"
          data-testid="toggle-create-branch-btn"
          onclick={() => {
            showCreateBranch = !showCreateBranch;
            newBranchTarget = activeRef;
          }}
          class="gh-btn"
        >
          <Icons name="plus" size={13} />
          <span>New Branch</span>
        </button>

        {#if activeRef && activeRef !== defaultBranch && branches.some((b) => b.name === activeRef)}
          <button
            type="button"
            data-testid="delete-active-branch-btn"
            disabled={branchBusy}
            onclick={() => handleDeleteBranch(activeRef)}
            class="gh-btn-danger"
          >
            <Icons name="trash" size={13} />
            <span>Delete Branch</span>
          </button>
        {/if}

        {#if loadingRefs}
          <span class="font-mono text-[11px] text-gh-muted">Loading refs…</span>
        {/if}
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <button
          type="button"
          data-testid="archive-targz-btn"
          onclick={() => handleDownloadArchive('tar.gz')}
          class="gh-btn font-mono text-[11px]"
        >
          <Icons name="download" size={13} class="text-gh-muted" />
          <span>.tar.gz</span>
        </button>
        <button
          type="button"
          data-testid="archive-zip-btn"
          onclick={() => handleDownloadArchive('zip')}
          class="gh-btn font-mono text-[11px]"
        >
          <Icons name="download" size={13} class="text-gh-muted" />
          <span>.zip</span>
        </button>
      </div>
    </div>

    {#if showCreateBranch}
      <form
        onsubmit={handleCreateBranch}
        data-testid="create-branch-form"
        class="mt-3 flex flex-wrap items-center gap-2 border-t border-gh-border-muted pt-3 text-xs"
      >
        <input
          type="text"
          required
          bind:value={newBranchName}
          placeholder="feature/my-branch"
          class="gh-input min-w-[180px] flex-1 font-mono"
        />
        <span class="text-gh-muted">from</span>
        <input
          type="text"
          bind:value={newBranchTarget}
          placeholder={defaultBranch}
          class="gh-input w-40 font-mono"
        />
        <button type="submit" disabled={branchBusy} class="gh-btn-primary">
          {branchBusy ? 'Creating…' : 'Create Branch'}
        </button>
        <button type="button" onclick={() => (showCreateBranch = false)} class="gh-btn">Cancel</button>
      </form>
    {/if}
  </div>

  <!-- Sub-view Navigation Strip -->
  <div class="flex flex-wrap items-center gap-1 border-b border-gh-border" role="tablist" aria-label="Code browser views">
    {#each [
      { id: 'files', label: 'Files', icon: 'folder', testid: 'code-subtab-files' },
      { id: 'commits', label: 'Commits', icon: 'git-commit', testid: 'code-subtab-commits' },
      { id: 'compare', label: 'Compare', icon: 'git-compare', testid: 'code-subtab-compare' },
      { id: 'search', label: 'Search', icon: 'search', testid: 'code-subtab-search' },
      { id: 'agents-md', label: 'AGENTS.md', icon: 'book', testid: 'code-subtab-agents-md' },
      { id: 'memory', label: 'Repo Memory', icon: 'brain', testid: 'code-subtab-memory' }
    ] as const as item (item.id)}
      <button
        type="button"
        role="tab"
        data-testid={item.testid}
        aria-selected={subView === item.id}
        onclick={() => switchSubView(item.id)}
        class="flex items-center gap-1.5 rounded-t-md border border-b-0 px-3.5 py-2 text-xs font-medium transition-colors {subView === item.id
          ? 'relative -mb-px border-gh-border bg-gh-canvas font-semibold text-gh-fg'
          : 'border-transparent text-gh-muted hover:text-gh-fg'}"
      >
        <Icons name={item.icon} size={14} />
        <span>{item.label}</span>
      </button>
    {/each}
  </div>

  <!-- Sub-view 1: Files & Blame -->
  {#if subView === 'files'}
    <div class="gh-box overflow-hidden" data-testid="code-files-view">
      <!-- Breadcrumb Header -->
      <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs">
        <nav class="flex flex-wrap items-center gap-1 font-mono" aria-label="File path breadcrumbs">
          <button
            type="button"
            onclick={() => navigateTo(activeRef, '', 'tree')}
            class="font-semibold text-gh-accent hover:underline"
          >
            {repo}
          </button>
          {#each breadcrumbs as crumb, idx (crumb.path)}
            <span class="text-gh-muted">/</span>
            {#if idx === breadcrumbs.length - 1}
              <span class="font-semibold text-gh-fg">{crumb.name}</span>
            {:else}
              <button
                type="button"
                onclick={() => navigateTo(activeRef, crumb.path, 'tree')}
                class="text-gh-accent hover:underline"
              >
                {crumb.name}
              </button>
            {/if}
          {/each}
        </nav>

        {#if activeBlob}
          <div class="flex flex-wrap items-center gap-2">
            <span class="font-mono text-[11px] text-gh-muted">
              {formatBytes(activeBlob.size)} · sha:{shortID(activeBlob.sha, 8)}
            </span>
            {#if isMarkdownBlob}
              <button
                type="button"
                onclick={() => (renderMdPreview = !renderMdPreview)}
                class="gh-btn py-0.5 text-[11px]"
              >
                {renderMdPreview ? 'Raw Code' : 'Rendered Markdown'}
              </button>
            {/if}
            {#if !activeBlob.is_binary}
              <button
                type="button"
                data-testid="code-blame-toggle"
                onclick={toggleBlameView}
                class="gh-btn py-0.5 text-[11px] {showBlame ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent' : ''}"
              >
                <Icons name="history" size={12} />
                <span>{showBlame ? 'Normal View' : 'Blame'}</span>
              </button>
            {/if}
          </div>
        {/if}
      </div>

      {#if loadingFiles}
        <div class="p-8 text-center text-xs text-gh-muted">Loading repository tree…</div>
      {:else if filesError}
        <div class="p-6 text-xs text-gh-danger">{filesError}</div>
      {:else if activeBlob}
        <!-- File Blob Viewer -->
        {#if activeBlob.is_binary}
          <div class="p-6 text-center text-xs text-gh-muted">
            Binary file ({formatBytes(activeBlob.size)}). Use archive download to retrieve binary assets.
          </div>
        {:else if showBlame}
          <div class="overflow-x-auto font-mono text-[12px] leading-5" data-testid="code-blame-table">
            <table class="w-full border-collapse">
              <tbody class="divide-y divide-gh-border-muted/50">
                {#each blameLines as bl (bl.line_no)}
                  <tr class="hover:bg-gh-subtle/60">
                    <td class="w-20 whitespace-nowrap bg-gh-subtle/50 px-2 py-0.5 text-[11px] text-gh-accent" title={bl.summary}>
                      {shortID(bl.commit_sha, 8)}
                    </td>
                    <td class="w-36 max-w-[144px] truncate bg-gh-subtle/50 px-2 py-0.5 text-[11px] text-gh-muted" title="{bl.author_name} <{bl.author_email}>">
                      {bl.author_name}
                    </td>
                    <td class="w-24 whitespace-nowrap border-r border-gh-border-muted bg-gh-subtle/50 px-2 py-0.5 text-[10px] text-gh-muted">
                      {bl.authored_at.slice(0, 10)}
                    </td>
                    <td class="w-11 select-none border-r border-gh-border-muted px-2 text-right text-[11px] text-gh-muted">
                      {bl.line_no}
                    </td>
                    <td class="whitespace-pre px-3 py-0.5 text-gh-fg">{bl.content}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {:else if isMarkdownBlob && renderMdPreview}
          <div class="gh-markdown p-6">
            {@html renderMarkdownSafe(activeBlob.content)}
          </div>
        {:else}
          <div class="overflow-x-auto font-mono text-[12px] leading-5" data-testid="code-blob-viewer">
            {#if activeBlob.truncated}
              <div class="border-b border-gh-attention-border bg-gh-attention-subtle px-4 py-1.5 font-sans text-xs text-gh-attention">
                File truncated for display ({formatBytes(activeBlob.size)} total).
              </div>
            {/if}
            <table class="w-full border-collapse">
              <tbody>
                {#each activeBlobLines as ln (ln.lineNo)}
                  <tr class="hover:bg-gh-subtle/60">
                    <td class="w-12 select-none border-r border-gh-border-muted px-2.5 text-right text-[11px] text-gh-muted">
                      {ln.lineNo}
                    </td>
                    <td class="whitespace-pre px-3 py-0.5 text-gh-fg">{@html ln.html || '&nbsp;'}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      {:else}
        <!-- Directory Listing Table -->
        {#if sortedTreeEntries.length === 0}
          <div class="p-8 text-center text-xs text-gh-muted">
            Empty directory or repository has no commits on <code class="font-mono">{activeRef}</code>.
          </div>
        {:else}
          <div class="divide-y divide-gh-border-muted text-xs" data-testid="code-tree-list">
            {#if activePath}
              {@const parentPath = activePath.includes('/') ? activePath.slice(0, activePath.lastIndexOf('/')) : ''}
              <button
                type="button"
                onclick={() => navigateTo(activeRef, parentPath, 'tree')}
                class="flex w-full items-center gap-2.5 px-4 py-2 text-left font-mono text-gh-accent hover:bg-gh-subtle"
              >
                <Icons name="folder" size={14} class="text-gh-muted" />
                <span>..</span>
              </button>
            {/if}
            {#each sortedTreeEntries as entry (entry.path)}
              <button
                type="button"
                data-testid="tree-entry-{entry.name}"
                onclick={() => navigateTo(activeRef, entry.path, entry.type)}
                class="flex w-full items-center justify-between gap-3 px-4 py-2 text-left transition-colors hover:bg-gh-subtle"
              >
                <div class="flex min-w-0 items-center gap-2.5">
                  <Icons
                    name={entry.type === 'tree' ? 'folder' : 'file'}
                    size={15}
                    class={entry.type === 'tree' ? 'text-gh-accent' : 'text-gh-muted'}
                  />
                  <span class="truncate font-mono font-medium text-gh-fg">{entry.name}</span>
                </div>
                <div class="flex shrink-0 items-center gap-4 font-mono text-[11px] text-gh-muted">
                  <span>{entry.type === 'blob' ? formatBytes(entry.size) : 'dir'}</span>
                  <span class="hidden sm:inline">{shortID(entry.sha, 8)}</span>
                </div>
              </button>
            {/each}
          </div>
        {/if}
      {/if}
    </div>

  <!-- Sub-view 2: Commits -->
  {:else if subView === 'commits'}
    <div class="gh-box overflow-hidden" data-testid="code-commits-view">
      <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs">
        <div class="flex items-center gap-2 font-semibold text-gh-fg">
          <Icons name="git-commit" size={14} class="text-gh-muted" />
          <span>Commit History on <code class="font-mono text-gh-accent">{activeRef}</code></span>
        </div>
        <form
          onsubmit={(e) => {
            e.preventDefault();
            void loadCommits(0);
          }}
          class="flex items-center gap-2"
        >
          <input
            type="text"
            bind:value={commitsPathFilter}
            placeholder="Filter by path (optional)…"
            class="gh-input w-48 font-mono text-[11px]"
          />
          <button type="submit" class="gh-btn py-1 text-[11px]">Filter</button>
        </form>
      </div>

      {#if loadingCommits}
        <div class="p-8 text-center text-xs text-gh-muted">Loading commits…</div>
      {:else if commits.length === 0}
        <div class="p-8 text-center text-xs text-gh-muted">No commits found for this ref/path.</div>
      {:else}
        <div class="divide-y divide-gh-border-muted">
          {#each commits as cm (cm.sha)}
            <div class="px-4 py-3 text-xs hover:bg-gh-subtle/50">
              <div class="flex flex-wrap items-start justify-between gap-2">
                <div class="min-w-0 flex-1">
                  <div class="font-semibold text-gh-fg">{cm.subject}</div>
                  <div class="mt-1 flex flex-wrap items-center gap-2 text-[11px] text-gh-muted">
                    <span class="font-medium text-gh-fg">{cm.author_name}</span>
                    <span class="font-mono">&lt;{cm.author_email}&gt;</span>
                    <span class="font-mono">{formatUTC(cm.authored_at)}</span>
                  </div>
                  {#if cm.body}
                    <button
                      type="button"
                      onclick={() => (expandedCommitSha = expandedCommitSha === cm.sha ? null : cm.sha)}
                      class="mt-1 text-[11px] text-gh-accent hover:underline"
                    >
                      {expandedCommitSha === cm.sha ? 'Hide message body' : 'Show message body'}
                    </button>
                    {#if expandedCommitSha === cm.sha}
                      <pre class="mt-1.5 whitespace-pre-wrap rounded border border-gh-border-muted bg-gh-subtle p-2 font-mono text-[11px] text-gh-fg">{cm.body}</pre>
                    {/if}
                  {/if}
                </div>
                <div class="flex items-center gap-1.5 font-mono text-[11px]">
                  <button
                    type="button"
                    onclick={() => navigateTo(cm.sha, '', 'tree')}
                    title="Browse tree at this commit"
                    class="gh-btn px-2 py-0.5 font-mono text-[11px] text-gh-accent"
                  >
                    {shortID(cm.sha, 10)}
                  </button>
                </div>
              </div>
            </div>
          {/each}
        </div>
        <div class="flex items-center justify-between border-t border-gh-border-muted bg-gh-subtle px-4 py-2 text-xs">
          <button
            type="button"
            disabled={commitsOffset === 0 || loadingCommits}
            onclick={() => loadCommits(Math.max(0, commitsOffset - commitsLimit))}
            class="gh-btn py-1"
          >
            Newer
          </button>
          <span class="font-mono text-[11px] text-gh-muted">
            Showing {commitsOffset + 1}–{commitsOffset + commits.length}
          </span>
          <button
            type="button"
            disabled={commits.length < commitsLimit || loadingCommits}
            onclick={() => loadCommits(commitsOffset + commitsLimit)}
            class="gh-btn py-1"
          >
            Older
          </button>
        </div>
      {/if}
    </div>

  <!-- Sub-view 3: Compare Refs -->
  {:else if subView === 'compare'}
    <div class="space-y-4" data-testid="code-compare-view">
      <form onsubmit={runCompare} class="gh-box flex flex-wrap items-end gap-3 p-4 text-xs">
        <div class="min-w-[180px] flex-1">
          <label for="compare-base" class="block font-semibold text-gh-fg">Base Ref</label>
          <input id="compare-base" bind:value={compareBase} placeholder={defaultBranch} class="gh-input mt-1 w-full font-mono" />
        </div>
        <span class="pb-1.5 font-mono text-gh-muted">...</span>
        <div class="min-w-[180px] flex-1">
          <label for="compare-head" class="block font-semibold text-gh-fg">Head Ref</label>
          <input id="compare-head" bind:value={compareHead} placeholder="feature-branch or SHA" class="gh-input mt-1 w-full font-mono" />
        </div>
        <button type="submit" disabled={loadingCompare || !compareHead.trim()} data-testid="compare-submit-btn" class="gh-btn-primary">
          <Icons name="git-compare" size={13} />
          <span>{loadingCompare ? 'Comparing…' : 'Compare'}</span>
        </button>
      </form>

      {#if compareError}
        <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle p-3 text-xs text-gh-danger">{compareError}</div>
      {/if}

      {#if compareResult}
        <div class="gh-box p-4 text-xs">
          <div class="flex flex-wrap items-center gap-3 font-mono">
            <span>base:{shortID(compareResult.base_sha, 10)}</span>
            <span>head:{shortID(compareResult.head_sha, 10)}</span>
            <span class="gh-label border border-gh-success-border bg-gh-success-subtle text-gh-success">
              ahead {compareResult.ahead_by}
            </span>
            <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
              behind {compareResult.behind_by}
            </span>
            <span class="text-gh-muted">{compareResult.commits?.length ?? 0} commit(s) · {compareResult.files?.length ?? 0} file(s)</span>
          </div>
        </div>

        {#each compareResult.files ?? [] as cf (cf.path)}
          {@const hunks = parseUnifiedFileDiff(cf.path, cf.unified_diff, cf.language)}
          <section class="gh-box overflow-hidden">
            <div class="gh-box-header flex items-center justify-between px-3 py-2 font-mono text-xs">
              <span class="font-semibold text-gh-fg">{cf.path}</span>
              <span>
                <span class="text-gh-success">+{cf.additions}</span>
                <span class="ml-1.5 text-gh-danger">-{cf.deletions}</span>
              </span>
            </div>
            <div class="overflow-x-auto font-mono text-[12px] leading-5">
              <table class="w-full border-collapse">
                <tbody>
                  {#each hunks as hk, hi (`cmp-${cf.path}-${hi}`)}
                    <tr class="bg-gh-diff-hunk text-gh-muted">
                      <td colspan="3" class="border-y border-gh-border-muted px-3 py-0.5 text-[11px]">{hk.header}</td>
                    </tr>
                    {#each hk.lines as ln, li (`cmp-${cf.path}-${hi}-${li}`)}
                      <tr class={ln.kind === 'add' ? 'bg-gh-diff-add' : ln.kind === 'del' ? 'bg-gh-diff-del' : ''}>
                        <td class="w-10 select-none px-2 text-right text-[11px] text-gh-muted">{ln.oldLine ?? ''}</td>
                        <td class="w-10 select-none border-r border-gh-border-muted px-2 text-right text-[11px] text-gh-muted">{ln.newLine ?? ''}</td>
                        <td class="whitespace-pre px-3 py-0.5 text-gh-fg">
                          <span class="mr-2 inline-block w-3 select-none">{ln.prefix}</span>{@html ln.highlightedHTML || '&nbsp;'}
                        </td>
                      </tr>
                    {/each}
                  {/each}
                </tbody>
              </table>
            </div>
          </section>
        {/each}
      {/if}
    </div>

  <!-- Sub-view 4: Lexical Code Search -->
  {:else if subView === 'search'}
    <div class="space-y-4" data-testid="code-search-view">
      <form onsubmit={runSearch} class="gh-box space-y-3 p-4 text-xs">
        <div class="flex flex-wrap items-center gap-2">
          <div class="relative min-w-[240px] flex-1">
            <Icons name="search" size={14} class="pointer-events-none absolute left-2.5 top-2.5 text-gh-muted" />
            <input
              type="search"
              required
              bind:value={searchQuery}
              data-testid="code-search-input"
              placeholder="Search code across {activeRef}…"
              class="gh-input w-full pl-8 font-mono"
            />
          </div>
          <input
            type="text"
            bind:value={searchGlob}
            placeholder="path_glob (e.g. **/*.go)"
            class="gh-input w-48 font-mono"
          />
          <button type="submit" disabled={searching} data-testid="code-search-submit" class="gh-btn-primary">
            {searching ? 'Searching…' : 'Search'}
          </button>
        </div>
        <div class="flex flex-wrap items-center gap-4 text-xs text-gh-muted">
          <label class="inline-flex items-center gap-1.5">
            <input type="checkbox" bind:checked={searchRegex} class="h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
            <span>RE2 Regex</span>
          </label>
          <label class="inline-flex items-center gap-1.5">
            <input type="checkbox" bind:checked={searchCaseSensitive} class="h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
            <span>Case Sensitive</span>
          </label>
        </div>
      </form>

      {#if searchError}
        <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle p-3 text-xs text-gh-danger">{searchError}</div>
      {/if}

      {#if searchResult}
        <div class="gh-box overflow-hidden">
          <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs">
            <span class="font-semibold text-gh-fg">
              {searchResult.matches?.length ?? 0} match{(searchResult.matches?.length ?? 0) === 1 ? '' : 'es'}
              {#if searchResult.truncated}(truncated from ~{searchResult.total_matches_estimate}){/if}
            </span>
            <span class="font-mono text-[11px] text-gh-muted">tree:{shortID(searchResult.tree_sha, 10)} · ~{searchResult.estimated_tokens} tok</span>
          </div>
          {#if (searchResult.matches?.length ?? 0) === 0}
            <div class="p-6 text-center text-xs text-gh-muted">No matches found.</div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each searchResult.matches as m, idx (`sm-${m.path}-${m.line}-${idx}`)}
                <div class="px-4 py-2.5 text-xs hover:bg-gh-subtle/60">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <button
                      type="button"
                      onclick={() => navigateTo(activeRef, m.path, 'blob')}
                      class="font-mono font-semibold text-gh-accent hover:underline"
                    >
                      {m.path}:{m.line}
                    </button>
                    <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[10px] text-gh-muted">
                      {m.trust_tier}
                    </span>
                  </div>
                  <pre class="mt-1 overflow-x-auto rounded bg-gh-subtle px-2.5 py-1 font-mono text-[11px] text-gh-fg">{m.snippet}</pre>
                </div>
              {/each}
            </div>
          {/if}
        </div>
      {/if}
    </div>

  <!-- Sub-view 5: AGENTS.md -->
  {:else if subView === 'agents-md'}
    <div class="gh-box overflow-hidden" data-testid="code-agents-md-view">
      <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs">
        <div class="flex items-center gap-2 font-semibold text-gh-fg">
          <Icons name="book" size={14} class="text-gh-done" />
          <span>{agentsMD?.path || 'AGENTS.md'}</span>
          {#if agentsMD?.trust_tier}
            <span class="gh-label border {statusBadgeClasses(agentsMD.trust_tier === 'trusted_local' ? 'clean' : 'tainted')}">
              {agentsMD.trust_tier}
            </span>
          {/if}
        </div>
        <div class="flex items-center gap-2">
          {#if agentsMD?.estimated_tokens}
            <span class="font-mono text-[11px] text-gh-muted">~{agentsMD.estimated_tokens} tokens</span>
          {/if}
          <button type="button" onclick={() => (agentsMDRaw = !agentsMDRaw)} class="gh-btn py-0.5 text-[11px]">
            {agentsMDRaw ? 'Rendered' : 'Raw'}
          </button>
          <button type="button" onclick={loadAgentsMD} class="gh-btn py-0.5 text-[11px]">Reload</button>
        </div>
      </div>
      {#if loadingAgentsMD}
        <div class="p-8 text-center text-xs text-gh-muted">Loading AGENTS.md…</div>
      {:else if agentsMDError}
        <div class="p-6 text-xs text-gh-muted">{agentsMDError}</div>
      {:else if agentsMD}
        {#if agentsMDRaw}
          <pre class="overflow-x-auto p-4 font-mono text-xs text-gh-fg">{agentsMD.content}</pre>
        {:else}
          <div class="gh-markdown p-6">
            {@html renderMarkdownSafe(agentsMD.content)}
          </div>
        {/if}
      {/if}
    </div>

  <!-- Sub-view 6: Repo Memory -->
  {:else if subView === 'memory'}
    <div class="grid grid-cols-1 gap-5 lg:grid-cols-12" data-testid="code-memory-view">
      <div class="space-y-4 lg:col-span-7">
        <section class="gh-box overflow-hidden">
          <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs">
            <div class="flex items-center gap-2 font-semibold text-gh-fg">
              <Icons name="brain" size={14} class="text-gh-done" />
              <span>Repository Memory Entries</span>
              <span class="gh-counter">{memoryEntries.length}</span>
            </div>
            <div class="flex items-center gap-2">
              <input
                type="text"
                bind:value={memoryCategoryFilter}
                placeholder="Filter category…"
                class="gh-input w-36 py-0.5 text-[11px]"
              />
              <button type="button" onclick={loadMemory} class="gh-btn py-0.5 text-[11px]">Reload</button>
            </div>
          </div>

          {#if loadingMemory}
            <div class="p-6 text-center text-xs text-gh-muted">Loading repository memory…</div>
          {:else if memoryEntries.length === 0}
            <div class="p-6 text-center text-xs text-gh-muted">
              No repository memory entries stored yet. Add architectural conventions or invariants on the right.
            </div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each memoryEntries as entry (entry.memory_id || entry.key)}
                <article class="space-y-2 p-4 text-xs">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="flex flex-wrap items-center gap-2">
                      <code class="rounded border border-gh-accent-border bg-gh-accent-subtle px-2 py-0.5 font-mono font-semibold text-gh-accent">
                        {entry.key}
                      </code>
                      <span class="gh-label border border-gh-border bg-gh-subtle text-gh-muted">{entry.category}</span>
                    </div>
                    <div class="flex items-center gap-1.5">
                      <button type="button" onclick={() => editMemoryEntry(entry)} class="gh-btn px-2 py-0.5 text-[11px]">Edit</button>
                      <button type="button" onclick={() => handleDeleteMemory(entry.key)} class="gh-btn-danger px-2 py-0.5 text-[11px]">Delete</button>
                    </div>
                  </div>
                  <div class="gh-markdown">
                    {@html renderMarkdownSafe(entry.content)}
                  </div>
                  <div class="font-mono text-[10px] text-gh-muted">
                    updated {formatUTC(entry.updated_at)}{entry.updated_by ? ` by ${entry.updated_by}` : ''}
                  </div>
                </article>
              {/each}
            </div>
          {/if}
        </section>
      </div>

      <div class="lg:col-span-5">
        <form onsubmit={handleUpsertMemory} class="gh-box overflow-hidden" data-testid="repo-memory-form">
          <div class="gh-box-header px-4 py-2.5 text-xs font-semibold text-gh-fg">
            Add / Update Memory Entry
          </div>
          <div class="space-y-3 p-4 text-xs">
            <div>
              <label for="mem-key" class="block font-semibold text-gh-fg">Key</label>
              <input id="mem-key" required bind:value={memKey} placeholder="build-invariants" class="gh-input mt-1 w-full font-mono" />
            </div>
            <div>
              <label for="mem-cat" class="block font-semibold text-gh-fg">Category</label>
              <select id="mem-cat" bind:value={memCategory} class="gh-input mt-1 w-full">
                <option value="architecture">architecture</option>
                <option value="convention">convention</option>
                <option value="pitfall">pitfall</option>
                <option value="testing">testing</option>
                <option value="security">security</option>
              </select>
            </div>
            <div>
              <label for="mem-content" class="block font-semibold text-gh-fg">Content (Markdown)</label>
              <textarea
                id="mem-content"
                rows="6"
                required
                bind:value={memContent}
                placeholder="Document durable repository invariants for humans and coding agents…"
                class="gh-input mt-1 w-full"
              ></textarea>
            </div>
            <button type="submit" disabled={savingMemory} class="gh-btn-primary w-full">
              {savingMemory ? 'Saving…' : 'Save Memory Entry'}
            </button>
          </div>
        </form>
      </div>
    </div>
  {/if}
</section>
