<script lang="ts">
  import type {
    AgentsMDResponse,
    BlameLine,
    BranchInfo,
    CodeOwnersResponse,
    CommitInfo,
    CompareResult,
    FileBlob,
    LexicalSearchResult,
    Release,
    RepoMemoryEntry,
    RepoSummary,
    Repository,
    TagInfo,
    TreeEntry
  } from '../types';
  import * as api from '../api';
  import { detectLanguage, highlightCodeLine, parseUnifiedFileDiff } from '../diff';
  import { formatBytes, formatUTC, shortID, statusBadgeClasses } from '../format';
  import { renderMarkdownSafe } from '../markdown';
  import { repoTabPath } from '../router';
  import Icons from './Icons.svelte';

  type CodeSubView = 'files' | 'commits' | 'compare' | 'search' | 'agents-md' | 'memory';

  interface Props {
    owner: string;
    repo: string;
    defaultBranch: string;
    selectedRepo?: Repository | null;
    repoSummary?: RepoSummary | null;
    initialRef?: string;
    initialPath?: string;
    onLocationChange?: (ref: string, path: string) => void;
    onNavigate?: (path: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    defaultBranch,
    selectedRepo = null,
    repoSummary = null,
    initialRef = '',
    initialPath = '',
    onLocationChange,
    onNavigate,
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

  // Files / Blob / Blame / README / Latest Commit state
  let treeEntries = $state<TreeEntry[]>([]);
  let activeBlob = $state<FileBlob | null>(null);
  let readmeBlob = $state<FileBlob | null>(null);
  let loadingReadme = $state(false);
  let latestCommit = $state<CommitInfo | null>(null);
  let totalCommitsLabel = $state<string>('');
  let blameLines = $state<BlameLine[]>([]);
  let showBlame = $state(false);
  let showRawText = $state(false);
  let renderMdPreview = $state(true);
  let copiedContent = $state(false);
  let copiedPath = $state(false);
  let loadingFiles = $state(false);
  let filesError = $state<string | null>(null);

  // Sidebar "About" metadata state
  let codeOwners = $state<CodeOwnersResponse | null>(null);
  let releases = $state<Release[]>([]);
  let collaboratorsCount = $state<number | null>(null);
  let agentsMDPresent = $state<boolean | null>(null);
  let sidebarMemoryCount = $state<number>(0);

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
      const rank = (t: string) => (t === 'tree' ? 0 : t === 'commit' ? 1 : 2);
      const ra = rank(a.type);
      const rb = rank(b.type);
      if (ra !== rb) return ra - rb;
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

  const uniqueCodeOwners = $derived.by(() => {
    if (!codeOwners || !codeOwners.found) return [] as string[];
    const set = new Set<string>();
    for (const o of codeOwners.required_owners ?? []) set.add(o);
    for (const r of codeOwners.rules ?? []) {
      for (const o of r.owners ?? []) set.add(o);
    }
    return Array.from(set).slice(0, 8);
  });

  const latestRelease = $derived<Release | null>(
    releases.find((r) => !r.is_draft && !r.is_prerelease) ??
      releases.find((r) => !r.is_draft) ??
      releases[0] ??
      null
  );

  const displayCollaboratorCount = $derived(
    repoSummary?.collaborator_count ?? collaboratorsCount ?? 0
  );

  const displayDescription = $derived(
    selectedRepo?.description || repoSummary?.description || ''
  );

  let lastLoadedRepoKey = '';
  let lastLoadedLocKey = '';
  let pathLoadSeq = 0;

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
      readmeBlob = null;
      latestCommit = null;
      totalCommitsLabel = '';
      showBlame = false;
      showRawText = false;
      blameLines = [];
      void loadRefs(o, r);
      void loadSidebarMetadata(o, r, targetRef);
      void loadPath(o, r, targetRef, targetPath);
    } else if (locKey !== lastLoadedLocKey) {
      lastLoadedLocKey = locKey;
      const refChanged = activeRef !== targetRef;
      activeRef = targetRef;
      activePath = targetPath;
      if (refChanged) {
        void loadRefContextMetadata(o, r, targetRef);
      }
      void loadPath(o, r, targetRef, targetPath);
    }
  });

  function authorInitials(name: string): string {
    const parts = (name || '?').trim().split(/\s+/).filter(Boolean);
    if (parts.length >= 2) return `${parts[0][0]}${parts[1][0]}`.toUpperCase();
    return (parts[0] || '?').slice(0, 2).toUpperCase();
  }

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

  async function loadRefContextMetadata(o: string, r: string, ref: string) {
    const [coRes, amdRes] = await Promise.all([
      api.getCodeOwners(o, r, ref).catch(() => null),
      api.getAgentsMD(o, r, ref).catch(() => null)
    ]);
    codeOwners = coRes;
    agentsMD = amdRes;
    agentsMDPresent = Boolean(amdRes && amdRes.content);
  }

  async function loadSidebarMetadata(o: string, r: string, ref: string) {
    const [coRes, amdRes, relList, memList, collabList] = await Promise.all([
      api.getCodeOwners(o, r, ref).catch(() => null),
      api.getAgentsMD(o, r, ref).catch(() => null),
      api.listReleases(o, r).catch(() => [] as Release[]),
      api.listMemory(o, r).catch(() => [] as RepoMemoryEntry[]),
      repoSummary?.collaborator_count !== undefined
        ? Promise.resolve(null)
        : api.listRepoCollaborators(o, r).catch(() => [] as unknown[])
    ]);
    codeOwners = coRes;
    agentsMD = amdRes;
    agentsMDPresent = Boolean(amdRes && amdRes.content);
    releases = relList;
    memoryEntries = memList;
    sidebarMemoryCount = memList.length;
    if (Array.isArray(collabList)) {
      collaboratorsCount = collabList.length;
    }
  }

  async function loadLatestCommitForPath(o: string, r: string, ref: string, dirPath: string, seq: number) {
    try {
      const [latestRes, countRes] = await Promise.all([
        api.listCommits(o, r, { ref, path: dirPath || undefined, limit: 1 }),
        dirPath
          ? Promise.resolve(null)
          : api.listCommits(o, r, { ref, limit: 100 }).catch(() => null)
      ]);
      if (seq !== pathLoadSeq) return;
      latestCommit = latestRes.items?.[0] ?? null;
      if (countRes && Array.isArray(countRes.items)) {
        const n = countRes.items.length;
        totalCommitsLabel = n >= 100 ? '100+ commits' : `${n} commit${n === 1 ? '' : 's'}`;
      } else if (!totalCommitsLabel && latestCommit) {
        totalCommitsLabel = 'History';
      }
    } catch {
      if (seq === pathLoadSeq) {
        latestCommit = null;
      }
    }
  }

  async function loadReadmeForDirectory(o: string, r: string, ref: string, entries: TreeEntry[], seq: number) {
    const readmeEntry =
      entries.find((e) => e.type === 'blob' && e.name === 'README.md') ??
      entries.find((e) => e.type === 'blob' && /^readme\.(md|markdown)$/i.test(e.name)) ??
      entries.find((e) => e.type === 'blob' && /^readme(\.txt)?$/i.test(e.name));
    if (!readmeEntry) {
      readmeBlob = null;
      return;
    }
    loadingReadme = true;
    try {
      const blob = await api.getBlob(o, r, readmeEntry.path, ref);
      if (seq === pathLoadSeq) {
        readmeBlob = blob.is_binary ? null : blob;
      }
    } catch {
      if (seq === pathLoadSeq) {
        readmeBlob = null;
      }
    } finally {
      if (seq === pathLoadSeq) {
        loadingReadme = false;
      }
    }
  }

  async function loadPath(o: string, r: string, ref: string, targetPath: string) {
    const seq = ++pathLoadSeq;
    loadingFiles = true;
    filesError = null;
    showBlame = false;
    showRawText = false;
    blameLines = [];
    readmeBlob = null;
    try {
      if (!targetPath) {
        const res = await api.getTree(o, r, ref, '');
        if (seq !== pathLoadSeq) return;
        treeEntries = res.entries ?? [];
        activeBlob = null;
        void loadLatestCommitForPath(o, r, ref, '', seq);
        void loadReadmeForDirectory(o, r, ref, treeEntries, seq);
        return;
      }
      try {
        const treeRes = await api.getTree(o, r, ref, targetPath);
        if (seq !== pathLoadSeq) return;
        if (treeRes.entries && treeRes.entries.length > 0) {
          treeEntries = treeRes.entries;
          activeBlob = null;
          void loadLatestCommitForPath(o, r, ref, targetPath, seq);
          void loadReadmeForDirectory(o, r, ref, treeEntries, seq);
          return;
        }
      } catch {
        // likely a file path
      }
      const blobRes = await api.getBlob(o, r, targetPath, ref);
      if (seq !== pathLoadSeq) return;
      activeBlob = blobRes;
    } catch (err) {
      if (seq !== pathLoadSeq) return;
      filesError = err instanceof Error ? err.message : 'Failed to load repository path';
      treeEntries = [];
      activeBlob = null;
    } finally {
      if (seq === pathLoadSeq) {
        loadingFiles = false;
      }
    }
  }

  function navigateTo(ref: string, path: string, entryType?: string) {
    if (entryType === 'commit') {
      onNotify('success', `Submodule entry at ${path} (gitlink commit)`);
      return;
    }
    const refChanged = ref !== activeRef;
    lastLoadedLocKey = `${owner}/${repo}@${ref}:${path}`;
    activeRef = ref;
    activePath = path;
    subView = 'files';
    onLocationChange?.(ref, path);
    if (refChanged) {
      void loadRefContextMetadata(owner, repo, ref);
    }
    if (entryType === 'blob') {
      void loadFileBlob(owner, repo, ref, path);
    } else if (entryType === 'tree' || !path) {
      void loadDirectoryTree(owner, repo, ref, path);
    } else {
      void loadPath(owner, repo, ref, path);
    }
  }

  async function loadDirectoryTree(o: string, r: string, ref: string, dirPath: string) {
    const seq = ++pathLoadSeq;
    loadingFiles = true;
    filesError = null;
    activeBlob = null;
    readmeBlob = null;
    showBlame = false;
    showRawText = false;
    blameLines = [];
    try {
      const res = await api.getTree(o, r, ref, dirPath);
      if (seq !== pathLoadSeq) return;
      treeEntries = res.entries ?? [];
      void loadLatestCommitForPath(o, r, ref, dirPath, seq);
      void loadReadmeForDirectory(o, r, ref, treeEntries, seq);
    } catch (err) {
      if (seq !== pathLoadSeq) return;
      filesError = err instanceof Error ? err.message : 'Failed to load tree';
      treeEntries = [];
    } finally {
      if (seq === pathLoadSeq) {
        loadingFiles = false;
      }
    }
  }

  async function loadFileBlob(o: string, r: string, ref: string, filePath: string) {
    const seq = ++pathLoadSeq;
    loadingFiles = true;
    filesError = null;
    readmeBlob = null;
    showBlame = false;
    showRawText = false;
    blameLines = [];
    try {
      const blob = await api.getBlob(o, r, filePath, ref);
      if (seq !== pathLoadSeq) return;
      activeBlob = blob;
    } catch (err) {
      if (seq !== pathLoadSeq) return;
      filesError = err instanceof Error ? err.message : 'Failed to load file';
      activeBlob = null;
    } finally {
      if (seq === pathLoadSeq) {
        loadingFiles = false;
      }
    }
  }

  async function toggleBlameView() {
    if (!activeBlob) return;
    if (showBlame) {
      showBlame = false;
      return;
    }
    showRawText = false;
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

  async function copyBlobContent() {
    if (!activeBlob) return;
    try {
      await navigator.clipboard.writeText(activeBlob.content);
      copiedContent = true;
      onNotify('success', `Copied ${activeBlob.path} content to clipboard`);
      setTimeout(() => (copiedContent = false), 1500);
    } catch {
      onNotify('error', 'Clipboard copy failed');
    }
  }

  async function copyActiveFilePath() {
    if (!activePath) return;
    try {
      await navigator.clipboard.writeText(activePath);
      copiedPath = true;
      setTimeout(() => (copiedPath = false), 1400);
    } catch {
      // ignore
    }
  }

  function jumpToFileHistory(filePath: string) {
    commitsPathFilter = filePath;
    subView = 'commits';
    void loadCommits(0);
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
      agentsMDPresent = Boolean(agentsMD && agentsMD.content);
    } catch (err) {
      agentsMDError = err instanceof Error ? err.message : 'AGENTS.md not found';
      agentsMD = null;
      agentsMDPresent = false;
    } finally {
      loadingAgentsMD = false;
    }
  }

  async function loadMemory() {
    loadingMemory = true;
    try {
      memoryEntries = await api.listMemory(owner, repo, memoryCategoryFilter || undefined);
      if (!memoryCategoryFilter) {
        sidebarMemoryCount = memoryEntries.length;
      }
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
  <!-- Top Toolbar: Ref Selector + Counts + Branch Actions + Source Archive Downloads -->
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
            class="gh-input min-w-[164px] cursor-pointer appearance-none pl-8 pr-7 font-mono text-xs font-semibold"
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

        <span class="hidden items-center gap-1 text-xs text-gh-muted sm:inline-flex" title="Branches">
          <Icons name="git-branch" size={13} />
          <strong class="font-semibold text-gh-fg">{branches.length}</strong>
          <span>branch{branches.length === 1 ? '' : 'es'}</span>
        </span>
        <span class="hidden items-center gap-1 text-xs text-gh-muted sm:inline-flex" title="Tags">
          <Icons name="tag" size={13} />
          <strong class="font-semibold text-gh-fg">{tags.length}</strong>
          <span>tag{tags.length === 1 ? '' : 's'}</span>
        </span>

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
        {#if item.id === 'agents-md' && agentsMDPresent}
          <span class="h-1.5 w-1.5 rounded-full bg-gh-success-emphasis" title="AGENTS.md detected"></span>
        {/if}
        {#if item.id === 'memory' && sidebarMemoryCount > 0}
          <span class="gh-counter">{sidebarMemoryCount}</span>
        {/if}
      </button>
    {/each}
  </div>

  <!-- Sub-view 1: True GitHub 2-Column Files View (or Full-Width File Viewer) -->
  {#if subView === 'files'}
    <div class={activeBlob ? 'space-y-4' : 'gh-grid-2'} data-testid="code-files-view">
      <!-- Main Column -->
      <div class="min-w-0 space-y-4">
        <div class="gh-box overflow-hidden">
          <!-- Breadcrumb / File Action Header -->
          <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs">
            <nav class="flex min-w-0 flex-wrap items-center gap-1 font-mono" aria-label="File path breadcrumbs">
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
              {#if activePath}
                <button
                  type="button"
                  onclick={copyActiveFilePath}
                  title="Copy path"
                  class="ml-1 inline-flex items-center gap-1 rounded px-1.5 py-0.5 font-sans text-[11px] text-gh-muted hover:bg-gh-btn-hover hover:text-gh-fg"
                >
                  <Icons name={copiedPath ? 'check' : 'copy'} size={11} class={copiedPath ? 'text-gh-success' : ''} />
                </button>
              {/if}
            </nav>

            {#if activeBlob}
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="font-mono text-[11px] text-gh-muted">
                  {#if !activeBlob.is_binary}
                    {activeBlobLines.length} lines ·
                  {/if}
                  {formatBytes(activeBlob.size)} · {shortID(activeBlob.sha, 8)}
                </span>

                {#if isMarkdownBlob}
                  <button
                    type="button"
                    onclick={() => {
                      showBlame = false;
                      showRawText = false;
                      renderMdPreview = !renderMdPreview;
                    }}
                    class="gh-btn py-0.5 text-[11px]"
                  >
                    {renderMdPreview ? 'Code' : 'Preview'}
                  </button>
                {/if}

                {#if !activeBlob.is_binary}
                  <button
                    type="button"
                    data-testid="code-raw-toggle"
                    onclick={() => {
                      showBlame = false;
                      showRawText = !showRawText;
                    }}
                    class="gh-btn py-0.5 text-[11px] {showRawText ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent' : ''}"
                  >
                    <span>Raw</span>
                  </button>

                  <button
                    type="button"
                    data-testid="code-copy-content-btn"
                    onclick={copyBlobContent}
                    class="gh-btn py-0.5 text-[11px]"
                    title="Copy file contents"
                  >
                    <Icons name={copiedContent ? 'check' : 'copy'} size={12} class={copiedContent ? 'text-gh-success' : ''} />
                    <span>{copiedContent ? 'Copied' : 'Copy'}</span>
                  </button>

                  <button
                    type="button"
                    data-testid="code-blame-toggle"
                    onclick={toggleBlameView}
                    class="gh-btn py-0.5 text-[11px] {showBlame ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent' : ''}"
                  >
                    <Icons name="eye" size={12} />
                    <span>{showBlame ? 'Normal' : 'Blame'}</span>
                  </button>
                {/if}

                <button
                  type="button"
                  data-testid="code-file-history-btn"
                  onclick={() => jumpToFileHistory(activeBlob!.path)}
                  class="gh-btn py-0.5 text-[11px]"
                  title="View commit history for {activeBlob.path}"
                >
                  <Icons name="history" size={12} />
                  <span>History</span>
                </button>
              </div>
            {/if}
          </div>

          <!-- Latest Commit Bar (GitHub Iconic Directory Commit Strip) -->
          {#if !activeBlob && latestCommit && !loadingFiles && !filesError}
            <div
              data-testid="code-latest-commit-bar"
              class="latest-commit-bar flex flex-wrap items-center justify-between gap-2 border-b border-gh-border px-4 py-2 text-xs"
            >
              <div class="flex min-w-0 flex-1 items-center gap-2">
                <span class="gh-avatar gh-avatar-sm">{authorInitials(latestCommit.author_name)}</span>
                <span class="shrink-0 font-semibold text-gh-fg">{latestCommit.author_name}</span>
                <span class="truncate text-gh-muted" title={latestCommit.subject}>{latestCommit.subject}</span>
              </div>
              <div class="flex shrink-0 items-center gap-3 font-mono text-[11px] text-gh-muted">
                <button
                  type="button"
                  onclick={() => {
                    commitsPathFilter = activePath;
                    switchSubView('commits');
                  }}
                  title="View commit {latestCommit.sha}"
                  class="rounded border border-gh-border bg-gh-canvas px-1.5 py-0.5 text-gh-accent hover:border-gh-accent-border hover:underline"
                >
                  {shortID(latestCommit.sha, 7)}
                </button>
                <span class="hidden sm:inline">{formatUTC(latestCommit.authored_at)}</span>
                <button
                  type="button"
                  data-testid="code-commits-count-btn"
                  onclick={() => {
                    commitsPathFilter = activePath;
                    switchSubView('commits');
                  }}
                  class="inline-flex items-center gap-1 font-sans font-semibold text-gh-fg hover:text-gh-accent"
                >
                  <Icons name="history" size={13} class="text-gh-muted" />
                  <span>{totalCommitsLabel || 'Commits'}</span>
                </button>
              </div>
            </div>
          {/if}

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
            {:else if showRawText}
              <pre class="overflow-x-auto bg-gh-subtle/40 p-4 font-mono text-[12px] leading-5 text-gh-fg" data-testid="code-raw-viewer">{activeBlob.content}</pre>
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
                        name={entry.type === 'tree' ? 'folder' : entry.type === 'commit' ? 'package' : 'file'}
                        size={15}
                        class={entry.type === 'tree'
                          ? 'text-gh-accent'
                          : entry.type === 'commit'
                            ? 'text-gh-done'
                            : 'text-gh-muted'}
                      />
                      <span class="truncate font-mono font-medium text-gh-fg">{entry.name}</span>
                      {#if entry.type === 'commit'}
                        <span class="gh-pill gh-pill-done font-mono text-[10px]">
                          submodule @ {shortID(entry.sha, 7)}
                        </span>
                      {/if}
                    </div>
                    <div class="flex shrink-0 items-center gap-4 font-mono text-[11px] text-gh-muted">
                      <span>
                        {entry.type === 'blob'
                          ? formatBytes(entry.size)
                          : entry.type === 'commit'
                            ? 'submodule'
                            : 'dir'}
                      </span>
                      <span class="hidden sm:inline">{shortID(entry.sha, 8)}</span>
                    </div>
                  </button>
                {/each}
              </div>
            {/if}
          {/if}
        </div>

        <!-- Auto-Rendered README.md Card directly below the file tree -->
        {#if !activeBlob && (loadingReadme || readmeBlob)}
          <article class="gh-card" data-testid="code-readme-card">
            <div class="gh-card-header">
              <div class="flex items-center gap-2">
                <Icons name="book" size={14} class="text-gh-muted" />
                {#if readmeBlob}
                  <button
                    type="button"
                    onclick={() => navigateTo(activeRef, readmeBlob!.path, 'blob')}
                    class="font-mono text-xs font-semibold text-gh-fg hover:text-gh-accent hover:underline"
                  >
                    {readmeBlob.path}
                  </button>
                {:else}
                  <span class="font-mono text-xs font-semibold text-gh-fg">README.md</span>
                {/if}
              </div>
              {#if readmeBlob}
                <button
                  type="button"
                  onclick={() => navigateTo(activeRef, readmeBlob!.path, 'blob')}
                  class="gh-btn py-0.5 text-[11px]"
                >
                  Open file
                </button>
              {/if}
            </div>
            {#if loadingReadme}
              <div class="p-6 text-center text-xs text-gh-muted">Rendering README…</div>
            {:else if readmeBlob}
              <div class="gh-markdown p-6">
                {@html renderMarkdownSafe(readmeBlob.content)}
              </div>
            {/if}
          </article>
        {/if}
      </div>

      <!-- Right "About" Sidebar (visible on Repo Root & Directories in Files view) -->
      {#if !activeBlob}
        <aside class="space-y-4" data-testid="code-about-sidebar">
          <!-- About Repository Card -->
          <div class="gh-card">
            <div class="gh-card-header">
              <span>About</span>
              {#if selectedRepo}
                <span class="gh-pill capitalize">{selectedRepo.visibility}</span>
              {/if}
            </div>
            <div class="space-y-3 p-4 text-xs">
              <p class="leading-relaxed {displayDescription ? 'text-gh-fg' : 'italic text-gh-muted'}">
                {displayDescription || 'No description provided.'}
              </p>

              <div class="space-y-1.5 border-t border-gh-border-muted pt-3 text-gh-muted">
                <div class="flex items-center justify-between gap-2">
                  <span class="inline-flex items-center gap-1.5">
                    <Icons name="git-branch" size={13} />
                    <span>Default branch</span>
                  </span>
                  <code class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[11px] text-gh-fg">
                    {defaultBranch}
                  </code>
                </div>
                <div class="flex items-center justify-between gap-2">
                  <span class="inline-flex items-center gap-1.5">
                    <Icons name="layers" size={13} />
                    <span>Branches / Tags</span>
                  </span>
                  <span class="font-mono text-[11px] text-gh-fg">{branches.length} / {tags.length}</span>
                </div>
                {#if selectedRepo?.mirror_upstream_url}
                  <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-2">
                    <div class="flex items-center justify-between gap-1.5 text-[11px] font-semibold text-gh-fg">
                      <span class="inline-flex items-center gap-1">
                        <Icons name="sync" size={12} class="text-gh-accent" />
                        <span>Upstream Mirror</span>
                      </span>
                      <span class="gh-label border uppercase {statusBadgeClasses(selectedRepo.mirror_last_status ?? 'never')}">
                        {selectedRepo.mirror_last_status ?? 'never'}
                      </span>
                    </div>
                    <div class="mt-1 truncate font-mono text-[10px] text-gh-muted" title={selectedRepo.mirror_upstream_url}>
                      {selectedRepo.mirror_upstream_url}
                    </div>
                  </div>
                {/if}
              </div>
            </div>
          </div>

          <!-- Coding Agent Context Card -->
          <div class="gh-card" data-testid="code-agent-context-card">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="bot" size={14} class="text-gh-done" />
                <span>Coding Agent Context</span>
              </span>
            </div>
            <div class="divide-y divide-gh-border-muted text-xs">
              <div class="flex items-center justify-between gap-2 px-4 py-2.5">
                <div class="flex items-center gap-2">
                  <Icons name="book" size={13} class="text-gh-done" />
                  <span class="font-mono font-semibold text-gh-fg">AGENTS.md</span>
                </div>
                <button
                  type="button"
                  data-testid="about-agents-md-jump"
                  onclick={() => switchSubView('agents-md')}
                  class="gh-pill transition-colors hover:border-gh-accent-border {agentsMDPresent
                    ? 'gh-pill-success'
                    : ''}"
                >
                  {#if agentsMDPresent}
                    <Icons name="check" size={10} />
                    <span>Present</span>
                  {:else if agentsMDPresent === false}
                    <span>Missing</span>
                  {:else}
                    <span>View</span>
                  {/if}
                </button>
              </div>

              <div class="space-y-1.5 px-4 py-2.5">
                <div class="flex items-center justify-between gap-2">
                  <span class="flex items-center gap-2 font-mono font-semibold text-gh-fg">
                    <Icons name="users" size={13} class="text-gh-accent" />
                    <span>CODEOWNERS</span>
                  </span>
                  <span class="font-mono text-[11px] text-gh-muted">
                    {codeOwners?.found ? `${codeOwners.rules?.length ?? 0} rule${(codeOwners.rules?.length ?? 0) === 1 ? '' : 's'}` : 'None'}
                  </span>
                </div>
                {#if uniqueCodeOwners.length > 0}
                  <div class="flex flex-wrap gap-1 pt-0.5">
                    {#each uniqueCodeOwners as co (co)}
                      <span class="rounded border border-gh-accent-border bg-gh-accent-subtle px-1.5 py-0.5 font-mono text-[10px] text-gh-accent">
                        {co}
                      </span>
                    {/each}
                  </div>
                {:else}
                  <div class="text-[11px] text-gh-muted">No CODEOWNERS rules found on {activeRef}.</div>
                {/if}
              </div>

              <div class="flex items-center justify-between gap-2 px-4 py-2.5">
                <div class="flex items-center gap-2">
                  <Icons name="brain" size={13} class="text-gh-done" />
                  <span class="font-semibold text-gh-fg">Repo Memory</span>
                </div>
                <button
                  type="button"
                  data-testid="about-memory-jump"
                  onclick={() => switchSubView('memory')}
                  class="gh-pill gh-pill-accent transition-opacity hover:opacity-85"
                >
                  <span>{sidebarMemoryCount} entr{sidebarMemoryCount === 1 ? 'y' : 'ies'}</span>
                </button>
              </div>
            </div>
          </div>

          <!-- Releases Summary Card -->
          <div class="gh-card" data-testid="code-releases-summary">
            <div class="gh-card-header">
              <button
                type="button"
                onclick={() => onNavigate?.(repoTabPath(owner, repo, 'releases'))}
                class="flex items-center gap-1.5 text-gh-fg hover:text-gh-accent"
              >
                <Icons name="package" size={14} class="text-gh-muted" />
                <span>Releases</span>
                <span class="gh-counter">{releases.length}</span>
              </button>
            </div>
            <div class="p-4 text-xs">
              {#if latestRelease}
                <button
                  type="button"
                  onclick={() => onNavigate?.(repoTabPath(owner, repo, 'releases'))}
                  class="block w-full text-left group"
                >
                  <div class="flex flex-wrap items-center gap-1.5">
                    <Icons name="tag" size={13} class="text-gh-success" />
                    <span class="font-mono font-semibold text-gh-fg group-hover:text-gh-accent group-hover:underline">
                      {latestRelease.tag_name}
                    </span>
                    {#if latestRelease.is_prerelease}
                      <span class="gh-pill gh-pill-attention">Pre-release</span>
                    {:else if !latestRelease.is_draft}
                      <span class="gh-pill gh-pill-success">Latest</span>
                    {/if}
                    {#if latestRelease.is_immutable}
                      <span class="gh-pill gh-pill-done" title="Immutable Ed25519 DSSE signed release">
                        <Icons name="shield-check" size={10} />
                        <span>Immutable DSSE</span>
                      </span>
                    {/if}
                  </div>
                  {#if latestRelease.name && latestRelease.name !== latestRelease.tag_name}
                    <div class="mt-1 truncate text-gh-fg">{latestRelease.name}</div>
                  {/if}
                  <div class="mt-1 font-mono text-[10px] text-gh-muted">
                    {formatUTC(latestRelease.published_at || latestRelease.created_at)}
                  </div>
                </button>
                {#if releases.length > 1}
                  <button
                    type="button"
                    onclick={() => onNavigate?.(repoTabPath(owner, repo, 'releases'))}
                    class="mt-2.5 text-[11px] font-medium text-gh-accent hover:underline"
                  >
                    + {releases.length - 1} more release{releases.length - 1 === 1 ? '' : 's'}
                  </button>
                {/if}
              {:else}
                <p class="text-gh-muted">No releases published yet.</p>
                {#if onNavigate}
                  <button
                    type="button"
                    onclick={() => onNavigate?.(repoTabPath(owner, repo, 'releases'))}
                    class="mt-1.5 text-[11px] font-medium text-gh-accent hover:underline"
                  >
                    Create a new release
                  </button>
                {/if}
              {/if}
            </div>
          </div>

          <!-- Contributors / Collaborators Summary -->
          <div class="gh-card">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="people" size={14} class="text-gh-muted" />
                <span>Collaborators</span>
                <span class="gh-counter">{displayCollaboratorCount}</span>
              </span>
            </div>
            <div class="flex items-center justify-between gap-2 p-4 text-xs">
              <span class="text-gh-muted">
                {displayCollaboratorCount} direct collaborator{displayCollaboratorCount === 1 ? '' : 's'}
              </span>
              {#if onNavigate}
                <button
                  type="button"
                  onclick={() => onNavigate?.(repoTabPath(owner, repo, 'settings'))}
                  class="font-medium text-gh-accent hover:underline"
                >
                  Manage access →
                </button>
              {/if}
            </div>
          </div>
        </aside>
      {/if}
    </div>

  <!-- Sub-view 2: Commits -->
  {:else if subView === 'commits'}
    <div class="gh-box overflow-hidden" data-testid="code-commits-view">
      <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs">
        <div class="flex items-center gap-2 font-semibold text-gh-fg">
          <Icons name="git-commit" size={14} class="text-gh-muted" />
          <span>Commit History on <code class="font-mono text-gh-accent">{activeRef}</code></span>
          {#if commitsPathFilter.trim()}
            <span class="gh-pill gh-pill-accent font-mono">{commitsPathFilter.trim()}</span>
          {/if}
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
          {#if commitsPathFilter.trim()}
            <button
              type="button"
              onclick={() => {
                commitsPathFilter = '';
                void loadCommits(0);
              }}
              class="gh-btn py-1 text-[11px]"
            >
              Clear
            </button>
          {/if}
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

<style>
  .latest-commit-bar {
    background-color: var(--accent-subtle);
  }
</style>
