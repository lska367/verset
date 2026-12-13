<script lang="ts">
  import type { AgentRun, CommentSeverity, DiffFile, ReviewComment } from '../types';
  import { parseUnifiedFileDiff, sha256HunkDigest, type ParsedDiffLine } from '../diff';
  import { extractLineAttributionsFromRuns, formatUTC, shortID, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    jjChangeId: string;
    revisionId: string;
    files: DiffFile[];
    comments: ReviewComment[];
    agentRuns: AgentRun[];
    submittingComment: boolean;
    onCreateComment: (payload: {
      change_revision_id: string;
      file_path?: string;
      line_start?: number;
      line_end?: number;
      side?: 'base' | 'head';
      severity: CommentSeverity;
      anchor_hunk_hash?: string;
      body_markdown: string;
    }) => Promise<void>;
  }

  let {
    jjChangeId,
    revisionId,
    files,
    comments,
    agentRuns,
    submittingComment,
    onCreateComment
  }: Props = $props();

  let activeComposerKey = $state<string | null>(null);
  let composerFilePath = $state('');
  let composerLineNo = $state(1);
  let composerSide = $state<'base' | 'head'>('head');
  let composerHunkHash = $state('');
  let composerSeverity = $state<CommentSeverity>('suggestion');
  let composerBody = $state('');

  let generalBody = $state('');
  let generalSeverity = $state<CommentSeverity>('info');

  let collapsedFiles = $state<Record<string, boolean>>({});
  let viewedFiles = $state<Record<string, boolean>>({});
  let copiedPath = $state<string | null>(null);

  function toggleCollapse(path: string) {
    collapsedFiles = { ...collapsedFiles, [path]: !collapsedFiles[path] };
  }

  function toggleViewed(path: string) {
    const nextViewed = !viewedFiles[path];
    viewedFiles = { ...viewedFiles, [path]: nextViewed };
    collapsedFiles = { ...collapsedFiles, [path]: nextViewed };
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
    composerHunkHash = await sha256HunkDigest(`${filePath}:${hunkHeader}:${line.content}`);
  }

  async function submitLineComment(e: SubmitEvent) {
    e.preventDefault();
    if (!composerBody.trim()) return;
    await onCreateComment({
      change_revision_id: revisionId,
      file_path: composerFilePath,
      line_start: composerLineNo,
      line_end: composerLineNo,
      side: composerSide,
      severity: composerSeverity,
      anchor_hunk_hash: composerHunkHash,
      body_markdown: composerBody.trim()
    });
    composerBody = '';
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

  function commentsForLine(filePath: string, line: ParsedDiffLine): ReviewComment[] {
    const targetSide: 'base' | 'head' = line.kind === 'del' ? 'base' : 'head';
    const targetLine = targetSide === 'base' ? line.oldLine : line.newLine;
    if (targetLine === null) return [];
    return comments.filter((c) => {
      if (c.file_path !== filePath) return false;
      if (c.side && c.side !== targetSide) return false;
      const start = c.line_start ?? 0;
      const end = c.line_end ?? start;
      return targetLine >= start && targetLine <= end;
    });
  }

  const unanchoredComments = $derived(
    comments.filter((c) => !c.file_path || c.line_start === null || c.line_start === undefined)
  );

  const totalStats = $derived(
    files.reduce(
      (acc, f) => ({ additions: acc.additions + f.additions, deletions: acc.deletions + f.deletions }),
      { additions: 0, deletions: 0 }
    )
  );

  const viewedCount = $derived(files.filter((f) => viewedFiles[f.path]).length);
</script>

<div class="space-y-4" data-testid="diff-viewer">
  <!-- Change-level Conversation / General Comments (GitHub PR Comment Box) -->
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
      {#if unanchoredComments.length > 0}
        <div class="mb-3 space-y-2.5">
          {#each unanchoredComments as c (c.id)}
            <article class="gh-box overflow-hidden text-xs" data-testid="review-comment-item">
              <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-1.5">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="font-mono font-semibold text-gh-fg">
                    {c.author_agent_id ? `agent:${shortID(c.author_agent_id)}` : `user:${shortID(c.author_user_id)}`}
                  </span>
                  <span class="gh-label border {statusBadgeClasses(c.severity)}">{c.severity}</span>
                  <span class="gh-label border {statusBadgeClasses(c.status)}">{c.status}</span>
                </div>
                <span class="font-mono text-[11px] text-gh-muted">{formatUTC(c.created_at)}</span>
              </div>
              <p class="whitespace-pre-wrap px-3 py-2.5 text-gh-fg">{c.body_markdown}</p>
            </article>
          {/each}
        </div>
      {/if}

      <form onsubmit={submitGeneralComment} class="flex flex-wrap items-center gap-2" data-testid="general-comment-form">
        <select
          bind:value={generalSeverity}
          aria-label="General comment severity"
          class="gh-input"
        >
          <option value="info">info</option>
          <option value="suggestion">suggestion</option>
          <option value="blocking">blocking</option>
        </select>
        <input
          type="text"
          bind:value={generalBody}
          data-testid="general-comment-input"
          placeholder="Leave a change-level review comment anchored to jj_change_id…"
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

  <!-- Files Changed Summary Bar -->
  <div class="flex flex-wrap items-center justify-between gap-2 px-0.5 text-xs">
    <div class="flex flex-wrap items-center gap-2 text-gh-muted">
      <Icons name="file-diff" size={15} />
      <span>
        Showing <strong class="font-semibold text-gh-fg">{files.length} changed {files.length === 1 ? 'file' : 'files'}</strong>
        with <strong class="font-mono font-semibold text-gh-success">+{totalStats.additions}</strong> additions
        and <strong class="font-mono font-semibold text-gh-danger">-{totalStats.deletions}</strong> deletions.
      </span>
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

  <!-- Per-file GitHub Unified Line Diffs -->
  {#if files.length === 0}
    <div class="gh-box border-dashed p-8 text-center text-sm text-gh-muted">
      No file diff hunks available for this revision.
    </div>
  {:else}
    {#each files as file (file.path)}
      {@const mergedAttrs = [
        ...(file.line_attributions ?? []),
        ...extractLineAttributionsFromRuns(agentRuns, file.path)
      ]}
      {@const hunks = parseUnifiedFileDiff(file.path, file.unified_diff, file.language, mergedAttrs)}
      {@const badge = fileChangeBadge(file.change_type)}
      {@const isCollapsed = Boolean(collapsedFiles[file.path])}
      {@const isViewed = Boolean(viewedFiles[file.path])}
      {@const blocks = diffstatBlocks(file.additions, file.deletions)}

      <section class="gh-box overflow-hidden" data-testid="diff-file-card">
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
          {#if hunks.length === 0}
            <div class="px-4 py-3 text-xs text-gh-muted">Binary file or empty unified diff.</div>
          {:else}
            <div class="overflow-x-auto bg-gh-canvas font-mono text-[12px] leading-5">
              <table class="w-full border-collapse">
                <tbody>
                  {#each hunks as hunk, hIdx (`${file.path}-h-${hIdx}`)}
                    <tr class="bg-gh-diff-hunk text-gh-muted">
                      <td colspan="5" class="border-y border-gh-border-muted px-3 py-1 text-[11px]">
                        <span class="font-medium text-gh-fg/80">{hunk.header}</span>
                        <span class="ml-3 text-[10px] opacity-75">anchor:{hunk.hunkHash}</span>
                      </td>
                    </tr>

                    {#each hunk.lines as line, lIdx (`${file.path}-${hIdx}-${lIdx}`)}
                      {@const lineSide = line.kind === 'del' ? 'base' : 'head'}
                      {@const lineNo = lineSide === 'base' ? line.oldLine : line.newLine}
                      {@const composerKey = `${file.path}:${lineSide}:${lineNo ?? 0}`}
                      {@const matchedComments = commentsForLine(file.path, line)}
                      <tr
                        class="group {line.kind === 'add'
                          ? 'bg-gh-diff-add'
                          : line.kind === 'del'
                            ? 'bg-gh-diff-del'
                            : 'hover:bg-gh-subtle/70'}"
                      >
                        <!-- GitHub-style blue hover + line comment button -->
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
                              title="Add line comment at line {lineNo}"
                              onclick={() => openLineComposer(file.path, line, hunk.header)}
                              class="inline-flex h-[18px] w-[18px] items-center justify-center rounded bg-gh-accent-emphasis text-[12px] font-bold text-gh-on-emphasis opacity-0 transition-opacity hover:opacity-100 focus:opacity-100 group-hover:opacity-100"
                            >
                              +
                            </button>
                          {/if}
                        </td>

                        <!-- Old / New line numbers -->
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

                        <!-- Agent Trace AI Attribution Column -->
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

                        <!-- Highlighted Code Content -->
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

                      {#if matchedComments.length > 0}
                        <tr>
                          <td colspan="5" class="border-y border-gh-border bg-gh-subtle px-5 py-3 font-sans">
                            <div class="space-y-2.5">
                              {#each matchedComments as c (c.id)}
                                <article class="gh-box overflow-hidden text-xs" data-testid="line-comment-card">
                                  <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-1.5">
                                    <div class="flex flex-wrap items-center gap-2">
                                      <span class="gh-label border {statusBadgeClasses(c.severity)}">{c.severity}</span>
                                      <span class="gh-label border {statusBadgeClasses(c.status)}">{c.status}</span>
                                      <span class="font-mono text-[11px] text-gh-muted">
                                        line {c.line_start}{c.line_end && c.line_end !== c.line_start ? `-${c.line_end}` : ''} ({c.side ?? 'head'})
                                      </span>
                                      {#if c.anchor_hunk_hash}
                                        <span class="font-mono text-[10px] text-gh-muted">hunk:{shortID(c.anchor_hunk_hash, 16)}</span>
                                      {/if}
                                    </div>
                                    <span class="font-mono text-[11px] text-gh-muted">{formatUTC(c.created_at)}</span>
                                  </div>
                                  <p class="whitespace-pre-wrap px-3 py-2.5 text-gh-fg">{c.body_markdown}</p>
                                </article>
                              {/each}
                            </div>
                          </td>
                        </tr>
                      {/if}

                      {#if activeComposerKey === composerKey}
                        <tr>
                          <td colspan="5" class="border-y border-gh-accent-border bg-gh-subtle px-5 py-3 font-sans">
                            <form onsubmit={submitLineComment} class="gh-box overflow-hidden" data-testid="comment-form">
                              <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                                <span class="font-semibold text-gh-fg">
                                  Commenting on <code class="font-mono text-gh-accent">{composerFilePath}:{composerLineNo}</code> ({composerSide})
                                </span>
                                <span class="font-mono text-[11px] text-gh-muted">
                                  jj_change_id={jjChangeId} · {composerHunkHash}
                                </span>
                              </div>
                              <div class="space-y-2.5 p-3">
                                <textarea
                                  rows="3"
                                  bind:value={composerBody}
                                  data-testid="comment-body-input"
                                  placeholder="Write line-anchored review feedback (rebase-immune via jj_change_id + anchor_hunk_hash)…"
                                  class="gh-input w-full"
                                ></textarea>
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
                                      disabled={submittingComment || !composerBody.trim()}
                                      data-testid="comment-submit-btn"
                                      class="gh-btn-primary"
                                    >
                                      Add review comment
                                    </button>
                                  </div>
                                </div>
                              </div>
                            </form>
                          </td>
                        </tr>
                      {/if}
                    {/each}
                  {/each}
                </tbody>
              </table>
            </div>
          {/if}
        {/if}
      </section>
    {/each}
  {/if}
</div>
