<script lang="ts">
  import type {
    AgentRun,
    CommentSeverity,
    DiagnosticAnnotation,
    DiffFile,
    ReviewComment
  } from '../types';
  import {
    buildSplitRows,
    extractStructuralOutline,
    parseUnifiedFileDiff,
    sha256HunkDigest,
    type ParsedDiffLine
  } from '../diff';
  import { extractLineAttributionsFromRuns, formatUTC, shortID, statusBadgeClasses } from '../format';
  import { extractSuggestedPatch, renderMarkdownSafe } from '../markdown';
  import Icons from './Icons.svelte';

  interface Props {
    jjChangeId: string;
    revisionId: string;
    files: DiffFile[];
    comments: ReviewComment[];
    agentRuns: AgentRun[];
    diagnostics?: DiagnosticAnnotation[];
    submittingComment: boolean;
    onCreateComment: (payload: {
      change_revision_id: string;
      parent_comment_id?: string | null;
      file_path?: string;
      line_start?: number;
      line_end?: number;
      side?: 'base' | 'head';
      severity: CommentSeverity;
      anchor_hunk_hash?: string;
      body_markdown: string;
      suggested_patch?: string;
    }) => Promise<void>;
    onResolveComment?: (commentId: string) => Promise<void>;
    onApplySuggestion?: (commentId: string) => Promise<void>;
  }

  let {
    jjChangeId,
    revisionId,
    files,
    comments,
    agentRuns,
    diagnostics = [],
    submittingComment,
    onCreateComment,
    onResolveComment,
    onApplySuggestion
  }: Props = $props();

  const DIFF_MODE_KEY = 'verset.diff_mode';

  function loadDiffMode(): 'unified' | 'split' {
    if (typeof window === 'undefined') return 'unified';
    try {
      return window.localStorage.getItem(DIFF_MODE_KEY) === 'split' ? 'split' : 'unified';
    } catch {
      return 'unified';
    }
  }

  let viewMode = $state<'unified' | 'split'>(loadDiffMode());
  let activeComposerKey = $state<string | null>(null);
  let composerFilePath = $state('');
  let composerLineNo = $state(1);
  let composerSide = $state<'base' | 'head'>('head');
  let composerHunkHash = $state('');
  let composerSeverity = $state<CommentSeverity>('suggestion');
  let composerBody = $state('');
  let composerLineContent = $state('');
  let composerSuggestedPatch = $state('');
  let showSuggestionBox = $state(false);

  // Reply state (threaded comments via parent_comment_id)
  let replyParentId = $state<string | null>(null);
  let replyBody = $state('');
  let replySeverity = $state<CommentSeverity>('info');

  // Action busy flags
  let resolvingCommentId = $state<string | null>(null);
  let applyingSuggestionId = $state<string | null>(null);

  let generalBody = $state('');
  let generalSeverity = $state<CommentSeverity>('info');

  let collapsedFiles = $state<Record<string, boolean>>({});
  let viewedFiles = $state<Record<string, boolean>>({});
  let copiedPath = $state<string | null>(null);
  let showFileTree = $state(true);
  let fileTreeFilter = $state('');
  let activeTreePath = $state<string | null>(null);

  function setViewMode(mode: 'unified' | 'split') {
    viewMode = mode;
    if (typeof window !== 'undefined') {
      try {
        window.localStorage.setItem(DIFF_MODE_KEY, mode);
      } catch {
        // ignore
      }
    }
  }

  function viewedStorageKey(path: string): string {
    return `verset.viewed:${jjChangeId}:${revisionId}:${path}`;
  }

  // Hydrate persistent Viewed state from localStorage whenever change/revision/files update.
  $effect(() => {
    const _cid = jjChangeId;
    const _rid = revisionId;
    const nextViewed: Record<string, boolean> = {};
    const nextCollapsed: Record<string, boolean> = {};
    if (typeof window !== 'undefined' && _cid) {
      for (const f of files) {
        try {
          const isV = window.localStorage.getItem(viewedStorageKey(f.path)) === '1';
          if (isV) {
            nextViewed[f.path] = true;
            nextCollapsed[f.path] = true;
          }
        } catch {
          // ignore
        }
      }
    }
    viewedFiles = nextViewed;
    collapsedFiles = nextCollapsed;
  });

  function toggleCollapse(path: string) {
    collapsedFiles = { ...collapsedFiles, [path]: !collapsedFiles[path] };
  }

  function toggleViewed(path: string) {
    const nextViewed = !viewedFiles[path];
    viewedFiles = { ...viewedFiles, [path]: nextViewed };
    collapsedFiles = { ...collapsedFiles, [path]: nextViewed };
    if (typeof window !== 'undefined') {
      try {
        const key = viewedStorageKey(path);
        if (nextViewed) {
          window.localStorage.setItem(key, '1');
        } else {
          window.localStorage.removeItem(key);
        }
      } catch {
        // ignore
      }
    }
  }

  async function copyFilePath(path: string) {
    try {
      await navigator.clipboard.writeText(path);
      copiedPath = path;
      setTimeout(() => {
        if (copiedPath === path) copiedPath = null;
      }, 1400);
    } catch {
      // ignore clipboard restriction
    }
  }

  function diffstatBlocks(additions: number, deletions: number): Array<'add' | 'del' | 'neutral'> {
    const total = additions + deletions;
    if (total === 0) return ['neutral', 'neutral', 'neutral', 'neutral', 'neutral'];
    const addBlocks = Math.round((additions / total) * 5);
    const delBlocks = Math.min(5 - addBlocks, Math.round((deletions / total) * 5));
    const blocks: Array<'add' | 'del' | 'neutral'> = [];
    for (let i = 0; i < addBlocks; i += 1) blocks.push('add');
    for (let i = 0; i < delBlocks; i += 1) blocks.push('del');
    while (blocks.length < 5) blocks.push('neutral');
    return blocks;
  }

  function fileChangeBadge(changeType: string): { letter: string; cls: string } {
    switch (changeType) {
      case 'added':
        return { letter: 'A', cls: 'border-gh-success-border bg-gh-success-subtle text-gh-success' };
      case 'deleted':
        return { letter: 'D', cls: 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger' };
      case 'renamed':
        return { letter: 'R', cls: 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent' };
      default:
        return { letter: 'M', cls: 'border-gh-attention-border bg-gh-attention-subtle text-gh-attention' };
    }
  }

  function normalizePath(p: string): string {
    return p.replace(/^\.?\//, '');
  }

  function diagnosticsForLine(filePath: string, lineNo: number | null): DiagnosticAnnotation[] {
    if (lineNo === null || diagnostics.length === 0) return [];
    const normFile = normalizePath(filePath);
    return diagnostics.filter((d) => {
      if (normalizePath(d.path) !== normFile) return false;
      const start = d.start_line;
      const end = d.end_line && d.end_line >= start ? d.end_line : start;
      return lineNo >= start && lineNo <= end;
    });
  }

  function diagnosticsCountForFile(filePath: string): number {
    if (diagnostics.length === 0) return 0;
    const normFile = normalizePath(filePath);
    return diagnostics.filter((d) => normalizePath(d.path) === normFile).length;
  }

  function hasErrorDiagnosticForFile(filePath: string): boolean {
    if (diagnostics.length === 0) return false;
    const normFile = normalizePath(filePath);
    return diagnostics.some((d) => normalizePath(d.path) === normFile && d.severity === 'error');
  }

  function fileCardId(filePath: string): string {
    return 'diff-file-' + filePath.replace(/[^A-Za-z0-9_-]/g, '_');
  }

  function splitFilePath(fullPath: string): { dir: string; base: string } {
    const idx = fullPath.lastIndexOf('/');
    if (idx === -1) return { dir: '', base: fullPath };
    return { dir: fullPath.slice(0, idx + 1), base: fullPath.slice(idx + 1) };
  }

  function selectAndJumpToFile(filePath: string) {
    activeTreePath = filePath;
    if (collapsedFiles[filePath]) {
      collapsedFiles = { ...collapsedFiles, [filePath]: false };
    }
    jumpToElement(fileCardId(filePath));
  }

  function diagnosticToneClasses(sev: DiagnosticAnnotation['severity']): string {
    if (sev === 'error') {
      return 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger';
    }
    if (sev === 'warning') {
      return 'border-gh-attention-border bg-gh-attention-subtle text-gh-attention';
    }
    return 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent';
  }

  async function openLineComposer(filePath: string, line: ParsedDiffLine, hunkHeader: string) {
    const side: 'base' | 'head' = line.kind === 'del' ? 'base' : 'head';
    const lineNo = (side === 'base' ? line.oldLine : line.newLine) ?? 1;
    const key = `${filePath}:${side}:${lineNo}`;
    if (activeComposerKey === key) {
      activeComposerKey = null;
      return;
    }
    activeComposerKey = key;
    composerFilePath = filePath;
    composerLineNo = lineNo;
    composerSide = side;
    composerSeverity = 'suggestion';
    composerBody = '';
    composerLineContent = line.content;
    composerSuggestedPatch = '';
    showSuggestionBox = false;
    composerHunkHash = await sha256HunkDigest(`${filePath}:${hunkHeader}:${line.content}`);
  }

  function insertSuggestionTemplate() {
    showSuggestionBox = true;
    if (!composerBody.includes('```suggestion')) {
      const prefix = composerBody.trim() ? `${composerBody.trim()}\n\n` : '';
      composerBody = `${prefix}\`\`\`suggestion\n${composerLineContent}\n\`\`\``;
    }
  }

  async function submitLineComment(e: SubmitEvent) {
    e.preventDefault();
    if (!composerBody.trim() && !composerSuggestedPatch.trim()) return;
    const extracted = extractSuggestedPatch(composerBody);
    const patch = extracted !== null ? extracted : composerSuggestedPatch.trim();
    const body =
      composerBody.trim() ||
      (patch ? `\`\`\`suggestion\n${patch}\n\`\`\`` : '');
    await onCreateComment({
      change_revision_id: revisionId,
      file_path: composerFilePath,
      line_start: composerLineNo,
      line_end: composerLineNo,
      side: composerSide,
      severity: composerSeverity,
      anchor_hunk_hash: composerHunkHash,
      body_markdown: body,
      suggested_patch: patch || undefined
    });
    composerBody = '';
    composerSuggestedPatch = '';
    showSuggestionBox = false;
    activeComposerKey = null;
  }

  async function submitGeneralComment(e: SubmitEvent) {
    e.preventDefault();
    if (!generalBody.trim()) return;
    await onCreateComment({
      change_revision_id: revisionId,
      severity: generalSeverity,
      body_markdown: generalBody.trim()
    });
    generalBody = '';
  }

  async function submitReply(parent: ReviewComment, e: SubmitEvent) {
    e.preventDefault();
    if (!replyBody.trim()) return;
    await onCreateComment({
      change_revision_id: revisionId,
      parent_comment_id: parent.id,
      file_path: parent.file_path ?? undefined,
      line_start: parent.line_start ?? undefined,
      line_end: parent.line_end ?? undefined,
      side: parent.side ?? undefined,
      anchor_hunk_hash: parent.anchor_hunk_hash ?? undefined,
      severity: replySeverity,
      body_markdown: replyBody.trim()
    });
    replyBody = '';
    replyParentId = null;
  }

  async function handleResolve(commentId: string) {
    if (!onResolveComment) return;
    resolvingCommentId = commentId;
    try {
      await onResolveComment(commentId);
    } finally {
      resolvingCommentId = null;
    }
  }

  async function handleApplySuggestion(commentId: string) {
    if (!onApplySuggestion) return;
    applyingSuggestionId = commentId;
    try {
      await onApplySuggestion(commentId);
    } finally {
      applyingSuggestionId = null;
    }
  }

  const repliesByParent = $derived.by(() => {
    const map = new Map<string, ReviewComment[]>();
    for (const c of comments) {
      if (c.parent_comment_id) {
        const list = map.get(c.parent_comment_id) ?? [];
        list.push(c);
        map.set(c.parent_comment_id, list);
      }
    }
    return map;
  });

  function rootCommentsForLine(filePath: string, line: ParsedDiffLine | null): ReviewComment[] {
    if (!line) return [];
    const targetSide: 'base' | 'head' = line.kind === 'del' ? 'base' : 'head';
    const targetLine = targetSide === 'base' ? line.oldLine : line.newLine;
    if (targetLine === null) return [];
    return comments.filter((c) => {
      if (c.parent_comment_id) return false;
      if (c.file_path !== filePath) return false;
      if (c.side && c.side !== targetSide) return false;
      const start = c.line_start ?? 0;
      const end = c.line_end ?? start;
      return targetLine >= start && targetLine <= end;
    });
  }

  const unanchoredRootComments = $derived(
    comments.filter(
      (c) => !c.parent_comment_id && (!c.file_path || c.line_start === null || c.line_start === undefined)
    )
  );

  const totalStats = $derived(
    files.reduce(
      (acc, f) => ({ additions: acc.additions + f.additions, deletions: acc.deletions + f.deletions }),
      { additions: 0, deletions: 0 }
    )
  );

  const viewedCount = $derived(files.filter((f) => viewedFiles[f.path]).length);

  const filteredTreeFiles = $derived.by(() => {
    const q = fileTreeFilter.trim().toLowerCase();
    if (!q) return files;
    return files.filter((f) => f.path.toLowerCase().includes(q));
  });

  function jumpToElement(id: string) {
    if (typeof document === 'undefined') return;
    const el = document.getElementById(id);
    if (el) {
      el.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  }

  function safeDomId(raw: string): string {
    return 'diff-anchor-' + raw.replace(/[^A-Za-z0-9_-]/g, '_');
  }
</script>

{#snippet commentThreadCard(c: ReviewComment, isInline: boolean)}
  {@const replies = repliesByParent.get(c.id) ?? []}
  {@const suggestedCode = c.suggested_patch || extractSuggestedPatch(c.body_markdown) || ''}
  <article class="gh-box overflow-hidden text-xs" data-testid={isInline ? 'line-comment-card' : 'review-comment-item'}>
    <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-1.5">
      <div class="flex flex-wrap items-center gap-2">
        <span class="font-mono font-semibold text-gh-fg">
          {c.author_agent_id ? `agent:${shortID(c.author_agent_id)}` : `user:${shortID(c.author_user_id)}`}
        </span>
        <span class="gh-label border {statusBadgeClasses(c.severity)}">{c.severity}</span>
        <span class="gh-label border {statusBadgeClasses(c.status)}">{c.status}</span>
        {#if isInline && c.line_start}
          <span class="font-mono text-[11px] text-gh-muted">
            line {c.line_start}{c.line_end && c.line_end !== c.line_start ? `-${c.line_end}` : ''} ({c.side ?? 'head'})
          </span>
        {/if}
        {#if c.anchor_hunk_hash}
          <span class="font-mono text-[10px] text-gh-muted">hunk:{shortID(c.anchor_hunk_hash, 14)}</span>
        {/if}
      </div>

      <div class="flex flex-wrap items-center gap-1.5">
        <span class="font-mono text-[11px] text-gh-muted">{formatUTC(c.created_at)}</span>
        <button
          type="button"
          data-testid="reply-comment-btn"
          onclick={() => {
            replyParentId = replyParentId === c.id ? null : c.id;
            replyBody = '';
          }}
          class="gh-btn px-2 py-0.5 text-[11px]"
        >
          <Icons name="reply" size={11} />
          <span>Reply</span>
        </button>
        {#if c.status === 'open' && onResolveComment}
          <button
            type="button"
            data-testid="resolve-comment-btn"
            disabled={resolvingCommentId === c.id}
            onclick={() => handleResolve(c.id)}
            class="gh-btn px-2 py-0.5 text-[11px]"
          >
            <Icons name="check" size={11} class="text-gh-success" />
            <span>{resolvingCommentId === c.id ? 'Resolving…' : 'Resolve'}</span>
          </button>
        {/if}
      </div>
    </div>

    <div class="space-y-2.5 px-3 py-2.5">
      <div class="gh-markdown">
        {@html renderMarkdownSafe(c.body_markdown)}
      </div>

      {#if suggestedCode}
        <div class="overflow-hidden rounded-md border border-gh-success-border bg-gh-canvas" data-testid="suggested-change-box">
          <div class="flex flex-wrap items-center justify-between gap-2 border-b border-gh-success-border bg-gh-success-subtle px-3 py-1.5 text-[11px]">
            <span class="font-semibold text-gh-success">Inline Suggested Change</span>
            {#if c.suggestion_applied_rev_id}
              <span class="gh-label border border-gh-done-border bg-gh-done-subtle font-mono text-gh-done">
                Applied in rev {shortID(c.suggestion_applied_rev_id, 8)}
              </span>
            {:else if c.status === 'open' && onApplySuggestion}
              <button
                type="button"
                data-testid="apply-suggestion-btn"
                disabled={applyingSuggestionId === c.id}
                onclick={() => handleApplySuggestion(c.id)}
                class="gh-btn-primary px-2.5 py-0.5 text-[11px]"
              >
                <Icons name="check" size={11} />
                <span>{applyingSuggestionId === c.id ? 'Applying…' : 'Apply Suggestion'}</span>
              </button>
            {/if}
          </div>
          {#if !c.body_markdown.includes('```suggestion')}
            <pre class="overflow-x-auto bg-gh-diff-add px-3 py-2 font-mono text-[12px] text-gh-fg">{suggestedCode}</pre>
          {/if}
        </div>
      {/if}

      <!-- Nested Threaded Replies -->
      {#if replies.length > 0}
        <div class="space-y-2 border-l-2 border-gh-border pl-3 pt-1">
          {#each replies as rep (rep.id)}
            <div class="rounded-md border border-gh-border-muted bg-gh-subtle/50 p-2.5" data-testid="comment-reply-item">
              <div class="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                <div class="flex items-center gap-1.5">
                  <span class="font-mono font-semibold text-gh-fg">
                    {rep.author_agent_id ? `agent:${shortID(rep.author_agent_id)}` : `user:${shortID(rep.author_user_id)}`}
                  </span>
                  <span class="gh-label border {statusBadgeClasses(rep.severity)}">{rep.severity}</span>
                  <span class="gh-label border {statusBadgeClasses(rep.status)}">{rep.status}</span>
                </div>
                <span class="font-mono text-gh-muted">{formatUTC(rep.created_at)}</span>
              </div>
              <div class="gh-markdown mt-1.5">
                {@html renderMarkdownSafe(rep.body_markdown)}
              </div>
            </div>
          {/each}
        </div>
      {/if}

      {#if replyParentId === c.id}
        <form onsubmit={(e) => submitReply(c, e)} class="space-y-2 rounded-md border border-gh-accent-border bg-gh-subtle p-2.5" data-testid="reply-comment-form">
          <textarea
            rows="2"
            bind:value={replyBody}
            placeholder="Write a threaded reply (Markdown supported)…"
            class="gh-input w-full"
          ></textarea>
          <div class="flex items-center justify-between gap-2">
            <select bind:value={replySeverity} class="gh-input text-[11px]">
              <option value="info">info</option>
              <option value="suggestion">suggestion</option>
              <option value="blocking">blocking</option>
            </select>
            <div class="flex items-center gap-1.5">
              <button type="button" onclick={() => (replyParentId = null)} class="gh-btn py-0.5 text-[11px]">Cancel</button>
              <button
                type="submit"
                disabled={submittingComment || !replyBody.trim()}
                class="gh-btn-primary py-0.5 text-[11px]"
              >
                Post Reply
              </button>
            </div>
          </div>
        </form>
      {/if}
    </div>
  </article>
{/snippet}

<div class="space-y-4" data-testid="diff-viewer">
  <!-- Change-level Conversation / General Comments -->
  <section class="gh-box overflow-hidden">
    <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
      <div class="flex items-center gap-2 text-xs font-semibold text-gh-fg">
        <Icons name="comment" size={14} class="text-gh-muted" />
        <span>Change Comments</span>
        <span class="gh-counter">{comments.length}</span>
        <span class="hidden font-normal text-gh-muted sm:inline">
          · anchored to <code class="rounded bg-gh-canvas px-1.5 py-0.5 font-mono text-[11px] text-gh-accent">{jjChangeId}</code>
        </span>
      </div>
      <span class="font-mono text-[11px] text-gh-muted">rev {shortID(revisionId, 10)}</span>
    </div>

    <div class="p-3.5">
      {#if unanchoredRootComments.length > 0}
        <div class="mb-3 space-y-2.5">
          {#each unanchoredRootComments as c (c.id)}
            {@render commentThreadCard(c, false)}
          {/each}
        </div>
      {/if}

      <form onsubmit={submitGeneralComment} class="flex flex-wrap items-center gap-2" data-testid="general-comment-form">
        <select bind:value={generalSeverity} aria-label="General comment severity" class="gh-input">
          <option value="info">info</option>
          <option value="suggestion">suggestion</option>
          <option value="blocking">blocking</option>
        </select>
        <input
          type="text"
          bind:value={generalBody}
          data-testid="general-comment-input"
          placeholder="Leave a change-level review comment (Markdown supported)…"
          class="gh-input min-w-[240px] flex-1"
        />
        <button
          type="submit"
          disabled={submittingComment || !generalBody.trim()}
          data-testid="general-comment-submit"
          class="gh-btn-primary"
        >
          Add Comment
        </button>
      </form>
    </div>
  </section>

  <!-- Files Changed Summary Bar + File Tree Toggle + Unified / Split Diff Switcher -->
  <div class="flex flex-wrap items-center justify-between gap-2 px-0.5 text-xs">
    <div class="flex flex-wrap items-center gap-2 text-gh-muted">
      {#if files.length > 0}
        <button
          type="button"
          data-testid="diff-file-tree-toggle"
          aria-expanded={showFileTree}
          onclick={() => (showFileTree = !showFileTree)}
          class="gh-btn px-2 py-1 text-[11px] {showFileTree ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent' : ''}"
          title={showFileTree ? 'Hide changed files tree' : 'Show changed files tree'}
        >
          <Icons name="folder" size={13} />
          <span>Files ({files.length})</span>
        </button>
      {/if}
      <Icons name="file-diff" size={15} />
      <span>
        Showing <strong class="font-semibold text-gh-fg">{files.length} changed {files.length === 1 ? 'file' : 'files'}</strong>
        with <strong class="font-mono font-semibold text-gh-success">+{totalStats.additions}</strong> additions
        and <strong class="font-mono font-semibold text-gh-danger">-{totalStats.deletions}</strong> deletions.
      </span>
      {#if diagnostics.length > 0}
        <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
          {diagnostics.length} SARIF annotation{diagnostics.length === 1 ? '' : 's'}
        </span>
      {/if}
    </div>

    <div class="flex flex-wrap items-center gap-3">
      <!-- Unified / Split Toggle -->
      <div class="inline-flex overflow-hidden rounded-md border border-gh-border bg-gh-canvas" role="group" aria-label="Diff layout mode">
        <button
          type="button"
          data-testid="diff-mode-unified"
          onclick={() => setViewMode('unified')}
          class="px-2.5 py-1 text-[11px] font-semibold transition-colors {viewMode === 'unified'
            ? 'bg-gh-accent-subtle text-gh-accent'
            : 'text-gh-muted hover:bg-gh-subtle hover:text-gh-fg'}"
        >
          Unified
        </button>
        <button
          type="button"
          data-testid="diff-mode-split"
          onclick={() => setViewMode('split')}
          class="inline-flex items-center gap-1 border-l border-gh-border px-2.5 py-1 text-[11px] font-semibold transition-colors {viewMode === 'split'
            ? 'bg-gh-accent-subtle text-gh-accent'
            : 'text-gh-muted hover:bg-gh-subtle hover:text-gh-fg'}"
        >
          <Icons name="split" size={12} />
          <span>Split</span>
        </button>
      </div>

      {#if files.length > 0}
        <div class="flex items-center gap-2 font-mono text-[11px] text-gh-muted">
          <span>{viewedCount}/{files.length} viewed</span>
          <div class="h-1.5 w-20 overflow-hidden rounded-full bg-gh-border-muted">
            <div
              class="h-full bg-gh-accent-emphasis transition-all"
              style="width: {Math.round((viewedCount / files.length) * 100)}%"
            ></div>
          </div>
        </div>
      {/if}
    </div>
  </div>

  <!-- Per-file GitHub Unified / Split Line Diffs + Toggleable Changed Files Tree Sidebar -->
  {#if files.length === 0}
    <div class="gh-box border-dashed p-8 text-center text-sm text-gh-muted">
      No file diff hunks available for this revision.
    </div>
  {:else}
    <div class={showFileTree ? 'diff-tree-layout' : 'space-y-4'}>
      {#if showFileTree}
        <aside class="diff-tree-sidebar" data-testid="diff-file-tree" aria-label="Changed files tree">
          <div class="gh-box overflow-hidden">
            <div class="gh-box-header space-y-2 px-3 py-2.5 text-xs">
              <div class="flex items-center justify-between gap-2">
                <span class="flex items-center gap-1.5 font-semibold text-gh-fg">
                  <Icons name="file-diff" size={13} class="text-gh-muted" />
                  <span>Files ({files.length})</span>
                </span>
                <span class="font-mono text-[10px] text-gh-muted">
                  {viewedCount} / {files.length} viewed
                </span>
              </div>

              <!-- Viewed Progress Bar -->
              <div class="gh-progress" title="{viewedCount} of {files.length} files marked viewed">
                <div
                  class="gh-progress-bar"
                  style="width: {files.length > 0 ? Math.round((viewedCount / files.length) * 100) : 0}%"
                ></div>
              </div>

              {#if files.length > 3}
                <div class="relative">
                  <Icons name="filter" size={11} class="pointer-events-none absolute left-2 top-2 text-gh-muted" />
                  <input
                    type="search"
                    bind:value={fileTreeFilter}
                    placeholder="Filter changed files…"
                    class="gh-input w-full py-0.5 pl-6 text-[11px]"
                  />
                </div>
              {/if}
            </div>

            <div class="diff-tree-list divide-y divide-gh-border-muted">
              {#if filteredTreeFiles.length === 0}
                <div class="p-3 text-center text-[11px] text-gh-muted">No files match "{fileTreeFilter}".</div>
              {:else}
                {#each filteredTreeFiles as f (f.path)}
                  {@const badge = fileChangeBadge(f.change_type)}
                  {@const parts = splitFilePath(f.path)}
                  {@const fDiagCount = diagnosticsCountForFile(f.path)}
                  {@const fHasError = hasErrorDiagnosticForFile(f.path)}
                  {@const fViewed = Boolean(viewedFiles[f.path])}
                  {@const isSelected = activeTreePath === f.path}
                  <button
                    type="button"
                    data-testid="diff-tree-item-{f.path}"
                    onclick={() => selectAndJumpToFile(f.path)}
                    title={f.path}
                    class="flex w-full items-start gap-2 border-l-2 px-2.5 py-2 text-left text-xs transition-colors {isSelected
                      ? 'border-l-gh-accent-emphasis bg-gh-accent-subtle/60'
                      : 'border-l-transparent hover:bg-gh-subtle'}"
                  >
                    <span
                      class="mt-0.5 inline-flex h-4 w-4 shrink-0 items-center justify-center rounded border font-mono text-[9px] font-bold uppercase {badge.cls}"
                    >
                      {badge.letter}
                    </span>

                    <div class="min-w-0 flex-1">
                      <div class="flex items-center justify-between gap-1">
                        <span class="truncate font-mono text-[11px] font-semibold {fViewed ? 'text-gh-muted line-through' : 'text-gh-fg'}">
                          {parts.base}
                        </span>
                        <span class="flex shrink-0 items-center gap-1">
                          {#if fDiagCount > 0}
                            <span
                              title="{fDiagCount} SARIF diagnostic(s)"
                              class="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full px-1 font-mono text-[9px] font-bold {fHasError
                                ? 'bg-gh-danger-emphasis text-gh-on-emphasis'
                                : 'bg-gh-attention-emphasis text-gh-on-emphasis'}"
                            >
                              {fDiagCount}
                            </span>
                          {/if}
                          {#if fViewed}
                            <span title="Viewed" class="text-gh-success">
                              <Icons name="check" size={12} />
                            </span>
                          {/if}
                        </span>
                      </div>
                      {#if parts.dir}
                        <div class="truncate font-mono text-[10px] text-gh-muted">{parts.dir}</div>
                      {/if}
                      <div class="mt-0.5 flex items-center gap-1.5 font-mono text-[10px]">
                        <span class="text-gh-success">+{f.additions}</span>
                        <span class="text-gh-danger">-{f.deletions}</span>
                      </div>
                    </div>
                  </button>
                {/each}
              {/if}
            </div>
          </div>
        </aside>
      {/if}

      <div class="min-w-0 space-y-4">
    {#each files as file (file.path)}
      {@const mergedAttrs = [
        ...(file.line_attributions ?? []),
        ...extractLineAttributionsFromRuns(agentRuns, file.path)
      ]}
      {@const hunks = parseUnifiedFileDiff(file.path, file.unified_diff, file.language, mergedAttrs)}
      {@const outline = extractStructuralOutline(file.path, hunks)}
      {@const badge = fileChangeBadge(file.change_type)}
      {@const isCollapsed = Boolean(collapsedFiles[file.path])}
      {@const isViewed = Boolean(viewedFiles[file.path])}
      {@const blocks = diffstatBlocks(file.additions, file.deletions)}
      {@const fileDiagCount = diagnosticsCountForFile(file.path)}

      <section id={fileCardId(file.path)} class="gh-box scroll-mt-20 overflow-hidden" data-testid="diff-file-card">
        <header class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-2 {isCollapsed ? 'border-b-0 rounded-b-[5px]' : ''}">
          <div class="flex min-w-0 flex-wrap items-center gap-2">
            <button
              type="button"
              onclick={() => toggleCollapse(file.path)}
              aria-label={isCollapsed ? `Expand ${file.path}` : `Collapse ${file.path}`}
              class="inline-flex h-6 w-6 items-center justify-center rounded text-gh-muted hover:bg-gh-btn-hover hover:text-gh-fg"
            >
              <Icons name={isCollapsed ? 'chevron-right' : 'chevron-down'} size={14} />
            </button>

            <span
              title={file.change_type}
              class="inline-flex h-5 w-5 items-center justify-center rounded border font-mono text-[10px] font-bold uppercase {badge.cls}"
            >
              {badge.letter}
            </span>

            <code class="truncate font-mono text-xs font-semibold text-gh-fg">{file.path}</code>

            <button
              type="button"
              onclick={() => copyFilePath(file.path)}
              title="Copy file path"
              class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-gh-muted hover:bg-gh-btn-hover hover:text-gh-fg"
            >
              <Icons name="copy" size={12} />
              {#if copiedPath === file.path}
                <span class="text-gh-success">Copied</span>
              {/if}
            </button>

            {#if file.language}
              <span class="rounded border border-gh-border bg-gh-canvas px-1.5 py-0.5 font-mono text-[10px] text-gh-muted">
                {file.language}
              </span>
            {/if}

            {#if fileDiagCount > 0}
              <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
                {fileDiagCount} diag
              </span>
            {/if}

            {#if file.truncated}
              <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
                truncated
              </span>
            {/if}
          </div>

          <div class="flex items-center gap-3">
            <!-- GitHub 5-square diffstat meter -->
            <div class="flex items-center gap-1.5 font-mono text-xs" title="+{file.additions} additions, -{file.deletions} deletions">
              <span class="font-semibold text-gh-success">+{file.additions}</span>
              <span class="font-semibold text-gh-danger">-{file.deletions}</span>
              <span class="hidden items-center gap-0.5 sm:inline-flex" aria-hidden="true">
                {#each blocks as b, i (`${file.path}-blk-${i}`)}
                  <span
                    class="inline-block h-2 w-2 rounded-[1px] {b === 'add'
                      ? 'bg-gh-success-emphasis'
                      : b === 'del'
                        ? 'bg-gh-danger-emphasis'
                        : 'bg-gh-border'}"
                  ></span>
                {/each}
              </span>
            </div>

            <label
              class="inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors {isViewed
                ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                : 'border-gh-border bg-gh-canvas text-gh-muted hover:text-gh-fg'}"
            >
              <input
                type="checkbox"
                checked={isViewed}
                onchange={() => toggleViewed(file.path)}
                class="h-3 w-3 rounded border-gh-border accent-gh-accent-emphasis"
              />
              <span>Viewed</span>
            </label>
          </div>
        </header>

        {#if !isCollapsed}
          <!-- Structural Outline Jump Bar -->
          {#if outline.length > 0}
            <div
              class="flex flex-wrap items-center gap-1.5 border-b border-gh-border-muted bg-gh-subtle/40 px-3 py-1.5 text-[11px]"
              data-testid="diff-structural-outline"
            >
              <span class="font-semibold text-gh-muted">Outline:</span>
              {#each outline as item (item.id)}
                <button
                  type="button"
                  onclick={() => jumpToElement(safeDomId(`${file.path}-h-${item.hunkIndex}`))}
                  class="inline-flex items-center gap-1 rounded border border-gh-border bg-gh-canvas px-1.5 py-0.5 font-mono text-[10px] text-gh-fg transition-colors hover:border-gh-accent-border hover:bg-gh-accent-subtle hover:text-gh-accent"
                >
                  <span class="uppercase text-gh-muted">{item.kind === 'function' ? 'fn' : item.kind === 'type' ? 'T' : item.kind === 'class' ? 'C' : '§'}</span>
                  <span class="max-w-[200px] truncate">{item.label}</span>
                  {#if item.lineNo !== null}
                    <span class="text-gh-muted">:{item.lineNo}</span>
                  {/if}
                </button>
              {/each}
            </div>
          {/if}

          {#if hunks.length === 0}
            <div class="px-4 py-3 text-xs text-gh-muted">Binary file or empty unified diff.</div>
          {:else if viewMode === 'unified'}
            <!-- UNIFIED DIFF TABLE -->
            <div class="diff-viewport bg-gh-canvas">
              <div class="overflow-x-auto font-mono text-[12px] leading-5">
              <table class="w-full border-collapse">
                <tbody>
                  {#each hunks as hunk, hIdx (`${file.path}-h-${hIdx}`)}
                    <tr id={safeDomId(`${file.path}-h-${hIdx}`)} class="bg-gh-diff-hunk text-gh-muted">
                      <td colspan="5" class="border-y border-gh-border-muted px-3 py-1 text-[11px]">
                        <span class="font-medium text-gh-fg/80">{hunk.header}</span>
                        <span class="ml-3 text-[10px] opacity-75">anchor:{hunk.hunkHash}</span>
                      </td>
                    </tr>

                    {#each hunk.lines as line, lIdx (`${file.path}-${hIdx}-${lIdx}`)}
                      {@const lineSide = line.kind === 'del' ? 'base' : 'head'}
                      {@const lineNo = lineSide === 'base' ? line.oldLine : line.newLine}
                      {@const composerKey = `${file.path}:${lineSide}:${lineNo ?? 0}`}
                      {@const matchedComments = rootCommentsForLine(file.path, line)}
                      {@const matchedDiags = line.kind !== 'del' ? diagnosticsForLine(file.path, line.newLine) : []}
                      <tr
                        class="group {line.kind === 'add'
                          ? 'bg-gh-diff-add'
                          : line.kind === 'del'
                            ? 'bg-gh-diff-del'
                            : 'hover:bg-gh-subtle/70'}"
                      >
                        <td
                          class="w-7 select-none px-1 text-center align-top {line.kind === 'add'
                            ? 'bg-gh-diff-add-num'
                            : line.kind === 'del'
                              ? 'bg-gh-diff-del-num'
                              : ''}"
                        >
                          {#if line.kind !== 'meta' && lineNo !== null}
                            <button
                              type="button"
                              data-testid="add-line-comment-btn"
                              title="Add line comment or suggestion at line {lineNo}"
                              onclick={() => openLineComposer(file.path, line, hunk.header)}
                              class="inline-flex h-[18px] w-[18px] items-center justify-center rounded bg-gh-accent-emphasis text-[12px] font-bold text-gh-on-emphasis opacity-0 transition-opacity hover:opacity-100 focus:opacity-100 group-hover:opacity-100"
                            >
                              +
                            </button>
                          {/if}
                        </td>

                        <td
                          class="w-11 select-none px-2 text-right text-[11px] text-gh-muted {line.kind === 'add'
                            ? 'bg-gh-diff-add-num'
                            : line.kind === 'del'
                              ? 'bg-gh-diff-del-num'
                              : ''}"
                        >
                          {line.oldLine ?? ''}
                        </td>
                        <td
                          class="w-11 select-none border-r border-gh-border-muted px-2 text-right text-[11px] text-gh-muted {line.kind === 'add'
                            ? 'bg-gh-diff-add-num'
                            : line.kind === 'del'
                              ? 'bg-gh-diff-del-num'
                              : ''}"
                        >
                          {line.newLine ?? ''}
                        </td>

                        <td class="w-36 select-none border-r border-gh-border-muted px-2 py-0.5 align-top">
                          {#if line.attribution}
                            <span
                              data-testid="line-attribution-badge"
                              title="Contributor: {line.attribution.contributor_type}{line.attribution.model_id ? ` | Model: ${line.attribution.model_id}` : ''}{line.attribution.agent_run_id ? ` | Run: ${line.attribution.agent_run_id}` : ''}"
                              class="inline-flex items-center gap-1 rounded-full border px-1.5 py-0 text-[10px] font-semibold {line.attribution.contributor_type === 'ai'
                                ? 'border-gh-done-border bg-gh-done-subtle text-gh-done'
                                : line.attribution.contributor_type === 'mixed'
                                  ? 'border-gh-attention-border bg-gh-attention-subtle text-gh-attention'
                                  : 'border-gh-success-border bg-gh-success-subtle text-gh-success'}"
                            >
                              <span class="uppercase">{line.attribution.contributor_type}</span>
                              {#if line.attribution.model_id}
                                <span class="max-w-[82px] truncate font-normal opacity-90">
                                  {line.attribution.model_id.split('/').pop()}
                                </span>
                              {/if}
                            </span>
                          {/if}
                        </td>

                        <td class="whitespace-pre px-3 py-0.5 text-gh-fg">
                          <span
                            class="mr-2 inline-block w-3 select-none font-semibold {line.kind === 'add'
                              ? 'text-gh-success'
                              : line.kind === 'del'
                                ? 'text-gh-danger'
                                : 'text-gh-muted/60'}"
                          >{line.prefix}</span><span>{@html line.highlightedHTML || '&nbsp;'}</span>
                        </td>
                      </tr>

                      <!-- SARIF Inline Diagnostic Callouts -->
                      {#if matchedDiags.length > 0}
                        <tr>
                          <td colspan="5" class="border-y border-gh-border-muted bg-gh-subtle/60 p-0 font-sans">
                            <div class="diff-inline-slot space-y-1.5 px-4 py-2">
                              {#each matchedDiags as diag, dIdx (`${file.path}-d-${lIdx}-${dIdx}`)}
                                <div
                                  data-testid="sarif-diff-annotation"
                                  class="flex flex-wrap items-start gap-2 rounded-md border px-3 py-1.5 text-xs {diagnosticToneClasses(diag.severity)}"
                                >
                                  <Icons
                                    name={diag.severity === 'error' ? 'x-circle' : 'alert'}
                                    size={14}
                                    class="mt-0.5 shrink-0"
                                  />
                                  <div class="min-w-0 flex-1">
                                    <div class="flex flex-wrap items-center gap-1.5 font-mono text-[11px] font-semibold">
                                      <span class="uppercase">{diag.severity}</span>
                                      {#if diag.source}<span>{diag.source}</span>{/if}
                                      {#if diag.code}<span class="rounded border border-current/25 px-1">{diag.code}</span>{/if}
                                      <span class="opacity-80">L{diag.start_line}{diag.column ? `:${diag.column}` : ''}</span>
                                    </div>
                                    <p class="mt-0.5 text-gh-fg">{diag.message}</p>
                                  </div>
                                </div>
                              {/each}
                            </div>
                          </td>
                        </tr>
                      {/if}

                      {#if matchedComments.length > 0}
                        <tr>
                          <td colspan="5" class="border-y border-gh-border bg-gh-subtle p-0 font-sans">
                            <div class="diff-inline-slot space-y-2.5 px-4 py-3">
                              {#each matchedComments as c (c.id)}
                                {@render commentThreadCard(c, true)}
                              {/each}
                            </div>
                          </td>
                        </tr>
                      {/if}

                      {#if activeComposerKey === composerKey}
                        <tr>
                          <td colspan="5" class="border-y border-gh-accent-border bg-gh-subtle p-0 font-sans">
                            <div class="diff-inline-slot px-4 py-3">
                            <form onsubmit={submitLineComment} class="gh-box overflow-hidden" data-testid="comment-form">
                              <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                                <span class="font-semibold text-gh-fg">
                                  Commenting on <code class="font-mono text-gh-accent">{composerFilePath}:{composerLineNo}</code> ({composerSide})
                                </span>
                                <div class="flex items-center gap-2">
                                  <button
                                    type="button"
                                    data-testid="insert-suggestion-btn"
                                    onclick={insertSuggestionTemplate}
                                    class="gh-btn px-2 py-0.5 text-[11px]"
                                  >
                                    <Icons name="edit" size={11} class="text-gh-success" />
                                    <span>Insert Suggestion</span>
                                  </button>
                                  <span class="hidden font-mono text-[11px] text-gh-muted sm:inline">
                                    {composerHunkHash}
                                  </span>
                                </div>
                              </div>
                              <div class="space-y-2.5 p-3">
                                <textarea
                                  rows="3"
                                  bind:value={composerBody}
                                  data-testid="comment-body-input"
                                  placeholder="Write line-anchored review feedback (Markdown & ```suggestion blocks supported)…"
                                  class="gh-input w-full"
                                ></textarea>
                                {#if showSuggestionBox}
                                  <div class="space-y-1">
                                    <label for="suggested-patch-input" class="block text-[11px] font-semibold text-gh-success">
                                      Suggested replacement line(s) (sent as <code class="font-mono">suggested_patch</code>)
                                    </label>
                                    <textarea
                                      id="suggested-patch-input"
                                      rows="2"
                                      bind:value={composerSuggestedPatch}
                                      data-testid="comment-suggested-patch-input"
                                      class="gh-input w-full font-mono"
                                    ></textarea>
                                  </div>
                                {/if}
                                <div class="flex flex-wrap items-center justify-between gap-2">
                                  <select
                                    bind:value={composerSeverity}
                                    data-testid="comment-severity-select"
                                    class="gh-input"
                                  >
                                    <option value="info">info</option>
                                    <option value="suggestion">suggestion</option>
                                    <option value="blocking">blocking</option>
                                  </select>
                                  <div class="flex items-center gap-2">
                                    <button
                                      type="button"
                                      onclick={() => (activeComposerKey = null)}
                                      class="gh-btn"
                                    >
                                      Cancel
                                    </button>
                                    <button
                                      type="submit"
                                      disabled={submittingComment || (!composerBody.trim() && !composerSuggestedPatch.trim())}
                                      data-testid="comment-submit-btn"
                                      class="gh-btn-primary"
                                    >
                                      Add review comment
                                    </button>
                                  </div>
                                </div>
                              </div>
                            </form>
                            </div>
                          </td>
                        </tr>
                      {/if}
                    {/each}
                  {/each}
                </tbody>
              </table>
              </div>
            </div>
          {:else}
            <!-- SIDE-BY-SIDE SPLIT DIFF TABLE -->
            <div class="diff-viewport bg-gh-canvas" data-testid="split-diff-table">
              <div class="overflow-x-auto font-mono text-[12px] leading-5">
              <table class="w-full table-fixed border-collapse">
                <colgroup>
                  <col class="w-7" />
                  <col class="w-11" />
                  <col class="w-[calc(50%-4.5rem)]" />
                  <col class="w-7" />
                  <col class="w-11" />
                  <col class="w-[calc(50%-4.5rem)]" />
                </colgroup>
                <tbody>
                  {#each hunks as hunk, hIdx (`${file.path}-sh-${hIdx}`)}
                    {@const splitRows = buildSplitRows(hunk.lines)}
                    <tr id={safeDomId(`${file.path}-h-${hIdx}`)} class="bg-gh-diff-hunk text-gh-muted">
                      <td colspan="6" class="border-y border-gh-border-muted px-3 py-1 text-[11px]">
                        <span class="font-medium text-gh-fg/80">{hunk.header}</span>
                        <span class="ml-3 text-[10px] opacity-75">anchor:{hunk.hunkHash}</span>
                      </td>
                    </tr>

                    {#each splitRows as row, rIdx (`${file.path}-sr-${hIdx}-${rIdx}`)}
                      {@const leftLine = row.left}
                      {@const rightLine = row.right}
                      {@const leftKey = leftLine && leftLine.oldLine !== null ? `${file.path}:base:${leftLine.oldLine}` : ''}
                      {@const rightKey = rightLine && rightLine.newLine !== null ? `${file.path}:head:${rightLine.newLine}` : ''}
                      {@const rowComments = [
                        ...rootCommentsForLine(file.path, leftLine?.kind === 'del' ? leftLine : null),
                        ...rootCommentsForLine(file.path, rightLine)
                      ]}
                      {@const rowDiags = rightLine && rightLine.kind !== 'del' ? diagnosticsForLine(file.path, rightLine.newLine) : []}

                      <tr class="group align-top">
                        <!-- Left (Base) -->
                        <td class="select-none px-1 text-center {leftLine?.kind === 'del' ? 'bg-gh-diff-del-num' : leftLine === null ? 'bg-gh-subtle/50' : ''}">
                          {#if leftLine && leftLine.kind === 'del' && leftLine.oldLine !== null}
                            <button
                              type="button"
                              title="Comment on base line {leftLine.oldLine}"
                              onclick={() => openLineComposer(file.path, leftLine, hunk.header)}
                              class="inline-flex h-[18px] w-[18px] items-center justify-center rounded bg-gh-accent-emphasis text-[12px] font-bold text-gh-on-emphasis opacity-0 transition-opacity group-hover:opacity-100 focus:opacity-100"
                            >
                              +
                            </button>
                          {/if}
                        </td>
                        <td class="select-none border-r border-gh-border-muted px-2 text-right text-[11px] text-gh-muted {leftLine?.kind === 'del' ? 'bg-gh-diff-del-num' : leftLine === null ? 'bg-gh-subtle/50' : ''}">
                          {leftLine?.oldLine ?? ''}
                        </td>
                        <td class="overflow-x-auto whitespace-pre border-r border-gh-border px-2.5 py-0.5 text-gh-fg {leftLine?.kind === 'del' ? 'bg-gh-diff-del' : leftLine === null ? 'bg-gh-subtle/40' : ''}">
                          {#if leftLine}
                            <span class="mr-1.5 inline-block w-3 select-none font-semibold {leftLine.kind === 'del' ? 'text-gh-danger' : 'text-gh-muted/60'}">{leftLine.prefix}</span><span>{@html leftLine.highlightedHTML || '&nbsp;'}</span>
                          {/if}
                        </td>

                        <!-- Right (Head) -->
                        <td class="select-none px-1 text-center {rightLine?.kind === 'add' ? 'bg-gh-diff-add-num' : rightLine === null ? 'bg-gh-subtle/50' : ''}">
                          {#if rightLine && rightLine.kind !== 'meta' && rightLine.newLine !== null}
                            <button
                              type="button"
                              data-testid="add-line-comment-btn"
                              title="Comment on head line {rightLine.newLine}"
                              onclick={() => openLineComposer(file.path, rightLine, hunk.header)}
                              class="inline-flex h-[18px] w-[18px] items-center justify-center rounded bg-gh-accent-emphasis text-[12px] font-bold text-gh-on-emphasis opacity-0 transition-opacity group-hover:opacity-100 focus:opacity-100"
                            >
                              +
                            </button>
                          {/if}
                        </td>
                        <td class="select-none border-r border-gh-border-muted px-2 text-right text-[11px] text-gh-muted {rightLine?.kind === 'add' ? 'bg-gh-diff-add-num' : rightLine === null ? 'bg-gh-subtle/50' : ''}">
                          {rightLine?.newLine ?? ''}
                        </td>
                        <td class="overflow-x-auto whitespace-pre px-2.5 py-0.5 text-gh-fg {rightLine?.kind === 'add' ? 'bg-gh-diff-add' : rightLine === null ? 'bg-gh-subtle/40' : ''}">
                          {#if rightLine}
                            <span class="mr-1.5 inline-block w-3 select-none font-semibold {rightLine.kind === 'add' ? 'text-gh-success' : 'text-gh-muted/60'}">{rightLine.prefix}</span><span>{@html rightLine.highlightedHTML || '&nbsp;'}</span>
                            {#if rightLine.attribution}
                              <span
                                data-testid="line-attribution-badge"
                                class="ml-2 inline-flex items-center gap-1 rounded-full border border-gh-done-border bg-gh-done-subtle px-1.5 py-0 text-[9px] font-semibold uppercase text-gh-done"
                              >
                                {rightLine.attribution.contributor_type}
                              </span>
                            {/if}
                          {/if}
                        </td>
                      </tr>

                      {#if rowDiags.length > 0}
                        <tr>
                          <td colspan="6" class="border-y border-gh-border-muted bg-gh-subtle/60 p-0 font-sans">
                            <div class="diff-inline-slot space-y-1.5 px-4 py-2">
                              {#each rowDiags as diag, dIdx (`${file.path}-sd-${rIdx}-${dIdx}`)}
                                <div class="flex items-start gap-2 rounded-md border px-3 py-1.5 text-xs {diagnosticToneClasses(diag.severity)}">
                                  <Icons name={diag.severity === 'error' ? 'x-circle' : 'alert'} size={14} class="mt-0.5 shrink-0" />
                                  <div>
                                    <span class="font-mono text-[11px] font-semibold uppercase">{diag.severity}</span>
                                    {#if diag.code}<span class="ml-1 font-mono text-[11px]">[{diag.code}]</span>{/if}
                                    <span class="ml-1.5 text-gh-fg">{diag.message}</span>
                                  </div>
                                </div>
                              {/each}
                            </div>
                          </td>
                        </tr>
                      {/if}

                      {#if rowComments.length > 0}
                        <tr>
                          <td colspan="6" class="border-y border-gh-border bg-gh-subtle p-0 font-sans">
                            <div class="diff-inline-slot space-y-2.5 px-4 py-3">
                              {#each rowComments as c (c.id)}
                                {@render commentThreadCard(c, true)}
                              {/each}
                            </div>
                          </td>
                        </tr>
                      {/if}

                      {#if (leftKey && activeComposerKey === leftKey) || (rightKey && activeComposerKey === rightKey)}
                        <tr>
                          <td colspan="6" class="border-y border-gh-accent-border bg-gh-subtle p-0 font-sans">
                            <div class="diff-inline-slot px-4 py-3">
                            <form onsubmit={submitLineComment} class="gh-box overflow-hidden" data-testid="comment-form">
                              <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                                <span class="font-semibold text-gh-fg">
                                  Commenting on <code class="font-mono text-gh-accent">{composerFilePath}:{composerLineNo}</code> ({composerSide})
                                </span>
                                <button
                                  type="button"
                                  data-testid="insert-suggestion-btn"
                                  onclick={insertSuggestionTemplate}
                                  class="gh-btn px-2 py-0.5 text-[11px]"
                                >
                                  <Icons name="edit" size={11} class="text-gh-success" />
                                  <span>Insert Suggestion</span>
                                </button>
                              </div>
                              <div class="space-y-2.5 p-3">
                                <textarea
                                  rows="3"
                                  bind:value={composerBody}
                                  data-testid="comment-body-input"
                                  placeholder="Write line-anchored review feedback (Markdown & ```suggestion blocks supported)…"
                                  class="gh-input w-full"
                                ></textarea>
                                {#if showSuggestionBox}
                                  <textarea
                                    rows="2"
                                    bind:value={composerSuggestedPatch}
                                    data-testid="comment-suggested-patch-input"
                                    placeholder="Suggested replacement code…"
                                    class="gh-input w-full font-mono"
                                  ></textarea>
                                {/if}
                                <div class="flex flex-wrap items-center justify-between gap-2">
                                  <select bind:value={composerSeverity} data-testid="comment-severity-select" class="gh-input">
                                    <option value="info">info</option>
                                    <option value="suggestion">suggestion</option>
                                    <option value="blocking">blocking</option>
                                  </select>
                                  <div class="flex items-center gap-2">
                                    <button type="button" onclick={() => (activeComposerKey = null)} class="gh-btn">Cancel</button>
                                    <button
                                      type="submit"
                                      disabled={submittingComment || (!composerBody.trim() && !composerSuggestedPatch.trim())}
                                      data-testid="comment-submit-btn"
                                      class="gh-btn-primary"
                                    >
                                      Add review comment
                                    </button>
                                  </div>
                                </div>
                              </div>
                            </form>
                            </div>
                          </td>
                        </tr>
                      {/if}
                    {/each}
                  {/each}
                </tbody>
              </table>
              </div>
            </div>
          {/if}
        {/if}
      </section>
    {/each}
      </div>
    </div>
  {/if}
</div>

<style>
  .diff-tree-layout {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 16px;
    align-items: start;
  }

  @media (min-width: 1280px) {
    .diff-tree-layout {
      grid-template-columns: 248px minmax(0, 1fr);
    }

    .diff-tree-sidebar {
      position: sticky;
      top: 72px;
    }
  }

  .diff-tree-list {
    max-height: 68vh;
    overflow-y: auto;
  }

  .diff-viewport {
    container-type: inline-size;
  }

  .diff-inline-slot {
    position: sticky;
    left: 0;
    width: 100cqi;
    max-width: 100%;
    box-sizing: border-box;
  }
</style>
