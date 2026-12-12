<script lang="ts">
  import type { AgentRun, CommentSeverity, DiffFile, ReviewComment } from '../types';
  import { parseUnifiedFileDiff, sha256HunkDigest, type ParsedDiffLine } from '../diff';
  import { extractLineAttributionsFromRuns, formatUTC, shortID, statusBadgeClasses } from '../format';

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
</script>

<div class="space-y-4" data-testid="diff-viewer">
  <!-- General / unanchored Change Comments -->
  <div class="rounded-lg border border-slate-200 bg-white p-3 dark:border-slate-800 dark:bg-slate-900">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h4 class="text-xs font-semibold uppercase tracking-wider text-slate-500 dark:text-slate-400">
        Change Comments ({comments.length}) · Anchored to <code class="font-mono text-sky-600 dark:text-sky-400">{jjChangeId}</code>
      </h4>
      <span class="font-mono text-[11px] text-slate-400">rev {shortID(revisionId, 10)}</span>
    </div>

    {#if unanchoredComments.length > 0}
      <div class="mt-2.5 space-y-2">
        {#each unanchoredComments as c (c.id)}
          <div class="rounded-md border border-slate-200 bg-slate-50 p-2.5 text-xs dark:border-slate-700 dark:bg-slate-950" data-testid="review-comment-item">
            <div class="flex flex-wrap items-center gap-2">
              <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(c.severity)}">
                {c.severity}
              </span>
              <span class="rounded border px-1.5 py-0.5 text-[10px] uppercase {statusBadgeClasses(c.status)}">
                {c.status}
              </span>
              <span class="font-mono text-[11px] text-slate-500">
                {c.author_agent_id ? `agent:${shortID(c.author_agent_id)}` : `user:${shortID(c.author_user_id)}`}
              </span>
              <span class="text-[11px] text-slate-400">{formatUTC(c.created_at)}</span>
            </div>
            <p class="mt-1.5 whitespace-pre-wrap text-slate-800 dark:text-slate-200">{c.body_markdown}</p>
          </div>
        {/each}
      </div>
    {/if}

    <form onsubmit={submitGeneralComment} class="mt-3 flex flex-wrap items-center gap-2" data-testid="general-comment-form">
      <select
        bind:value={generalSeverity}
        aria-label="General comment severity"
        class="rounded-md border border-slate-300 bg-white px-2 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950"
      >
        <option value="info">info</option>
        <option value="suggestion">suggestion</option>
        <option value="blocking">blocking</option>
      </select>
      <input
        type="text"
        bind:value={generalBody}
        data-testid="general-comment-input"
        placeholder="Add a change-level review comment anchored to jj_change_id..."
        class="min-w-[240px] flex-1 rounded-md border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-900 focus:border-sky-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
      />
      <button
        type="submit"
        disabled={submittingComment || !generalBody.trim()}
        data-testid="general-comment-submit"
        class="rounded-md bg-slate-800 px-3 py-1.5 text-xs font-medium text-white hover:bg-slate-700 disabled:opacity-50 dark:bg-sky-600 dark:hover:bg-sky-500"
      >
        Add Comment
      </button>
    </form>
  </div>

  <!-- Per-file Unified Line Diffs -->
  {#if files.length === 0}
    <div class="rounded-lg border border-dashed border-slate-300 p-8 text-center text-sm text-slate-500 dark:border-slate-700 dark:text-slate-400">
      No file diff hunks available for this revision.
    </div>
  {:else}
    {#each files as file (file.path)}
      {@const mergedAttrs = [
        ...(file.line_attributions ?? []),
        ...extractLineAttributionsFromRuns(agentRuns, file.path)
      ]}
      {@const hunks = parseUnifiedFileDiff(file.path, file.unified_diff, file.language, mergedAttrs)}
      <section class="overflow-hidden rounded-lg border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900" data-testid="diff-file-card">
        <header class="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-slate-50 px-3 py-2 dark:border-slate-800 dark:bg-slate-950/70">
          <div class="flex flex-wrap items-center gap-2">
            <span class="rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold uppercase {statusBadgeClasses(file.change_type === 'deleted' ? 'failed' : file.change_type === 'added' ? 'passed' : 'open')}">
              {file.change_type}
            </span>
            <code class="font-mono text-xs font-semibold text-slate-900 dark:text-slate-100">{file.path}</code>
            {#if file.language}
              <span class="rounded bg-slate-200/70 px-1.5 py-0.5 font-mono text-[10px] text-slate-600 dark:bg-slate-800 dark:text-slate-400">
                {file.language}
              </span>
            {/if}
            {#if file.truncated}
              <span class="rounded border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 text-[10px] text-amber-700 dark:text-amber-300">
                truncated
              </span>
            {/if}
          </div>
          <div class="flex items-center gap-2 font-mono text-xs">
            <span class="text-emerald-600 dark:text-emerald-400">+{file.additions}</span>
            <span class="text-rose-600 dark:text-rose-400">-{file.deletions}</span>
          </div>
        </header>

        {#if hunks.length === 0}
          <div class="px-4 py-3 text-xs text-slate-500 dark:text-slate-400">Binary file or empty unified diff.</div>
        {:else}
          <div class="overflow-x-auto font-mono text-[12px] leading-5">
            <table class="w-full border-collapse">
              <tbody>
                {#each hunks as hunk, hIdx (`${file.path}-h-${hIdx}`)}
                  <tr class="bg-slate-100/80 text-slate-500 dark:bg-slate-800/60 dark:text-slate-400">
                    <td colspan="5" class="border-y border-slate-200 px-3 py-1 text-[11px] dark:border-slate-800">
                      <span>{hunk.header}</span>
                      <span class="ml-3 opacity-70">anchor:{hunk.hunkHash}</span>
                    </td>
                  </tr>

                  {#each hunk.lines as line, lIdx (`${file.path}-${hIdx}-${lIdx}`)}
                    {@const lineSide = line.kind === 'del' ? 'base' : 'head'}
                    {@const lineNo = lineSide === 'base' ? line.oldLine : line.newLine}
                    {@const composerKey = `${file.path}:${lineSide}:${lineNo ?? 0}`}
                    {@const matchedComments = commentsForLine(file.path, line)}
                    <tr
                      class="group {line.kind === 'add'
                        ? 'bg-emerald-500/10 dark:bg-emerald-500/10'
                        : line.kind === 'del'
                          ? 'bg-rose-500/10 dark:bg-rose-500/10'
                          : 'hover:bg-slate-50 dark:hover:bg-slate-800/40'}"
                    >
                      <!-- Add comment button -->
                      <td class="w-7 select-none border-r border-slate-200/70 px-1 text-center align-top dark:border-slate-800">
                        {#if line.kind !== 'meta' && lineNo !== null}
                          <button
                            type="button"
                            data-testid="add-line-comment-btn"
                            title="Add line comment at line {lineNo}"
                            onclick={() => openLineComposer(file.path, line, hunk.header)}
                            class="inline-flex h-4 w-4 items-center justify-center rounded bg-sky-600/10 text-[11px] font-bold text-sky-700 opacity-70 hover:bg-sky-600 hover:text-white group-hover:opacity-100 dark:text-sky-300"
                          >
                            +
                          </button>
                        {/if}
                      </td>
                      <!-- Old / New line numbers -->
                      <td class="w-11 select-none px-2 text-right text-[11px] text-slate-400">
                        {line.oldLine ?? ''}
                      </td>
                      <td class="w-11 select-none border-r border-slate-200/70 px-2 text-right text-[11px] text-slate-400 dark:border-slate-800">
                        {line.newLine ?? ''}
                      </td>
                      <!-- Agent Trace AI Attribution Badge -->
                      <td class="w-36 select-none border-r border-slate-200/70 px-2 py-0.5 align-top dark:border-slate-800">
                        {#if line.attribution}
                          <span
                            data-testid="line-attribution-badge"
                            title="Contributor: {line.attribution.contributor_type}{line.attribution.model_id ? ` | Model: ${line.attribution.model_id}` : ''}{line.attribution.agent_run_id ? ` | Run: ${line.attribution.agent_run_id}` : ''}"
                            class="inline-flex items-center gap-1 rounded border px-1.5 py-0 text-[10px] font-medium {line.attribution.contributor_type === 'ai'
                              ? 'border-violet-500/40 bg-violet-500/15 text-violet-700 dark:text-violet-300'
                              : line.attribution.contributor_type === 'mixed'
                                ? 'border-amber-500/40 bg-amber-500/15 text-amber-700 dark:text-amber-300'
                                : 'border-emerald-500/40 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'}"
                          >
                            <span class="uppercase">{line.attribution.contributor_type}</span>
                            {#if line.attribution.model_id}
                              <span class="max-w-[85px] truncate opacity-80">
                                {line.attribution.model_id.split('/').pop()}
                              </span>
                            {/if}
                          </span>
                        {/if}
                      </td>
                      <!-- Highlighted Code Content -->
                      <td class="whitespace-pre px-3 py-0.5">
                        <span
                          class="mr-2 inline-block w-3 select-none {line.kind === 'add'
                            ? 'text-emerald-600 dark:text-emerald-400'
                            : line.kind === 'del'
                              ? 'text-rose-600 dark:text-rose-400'
                              : 'text-slate-400'}"
                        >{line.prefix}</span><span>{@html line.highlightedHTML || '&nbsp;'}</span>
                      </td>
                    </tr>

                    {#if matchedComments.length > 0}
                      <tr>
                        <td colspan="5" class="border-y border-slate-200 bg-slate-50/90 px-6 py-2 font-sans dark:border-slate-800 dark:bg-slate-950/80">
                          <div class="space-y-2">
                            {#each matchedComments as c (c.id)}
                              <div class="rounded-md border border-slate-200 bg-white p-2.5 text-xs shadow-sm dark:border-slate-700 dark:bg-slate-900" data-testid="line-comment-card">
                                <div class="flex flex-wrap items-center gap-2">
                                  <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(c.severity)}">
                                    {c.severity}
                                  </span>
                                  <span class="rounded border px-1.5 py-0.5 text-[10px] uppercase {statusBadgeClasses(c.status)}">
                                    {c.status}
                                  </span>
                                  <span class="font-mono text-[11px] text-slate-500">
                                    line {c.line_start}{c.line_end && c.line_end !== c.line_start ? `-${c.line_end}` : ''} ({c.side ?? 'head'})
                                  </span>
                                  {#if c.anchor_hunk_hash}
                                    <span class="font-mono text-[10px] text-slate-400">hunk:{shortID(c.anchor_hunk_hash, 16)}</span>
                                  {/if}
                                  <span class="text-[11px] text-slate-400">{formatUTC(c.created_at)}</span>
                                </div>
                                <p class="mt-1.5 whitespace-pre-wrap text-slate-800 dark:text-slate-200">{c.body_markdown}</p>
                              </div>
                            {/each}
                          </div>
                        </td>
                      </tr>
                    {/if}

                    {#if activeComposerKey === composerKey}
                      <tr>
                        <td colspan="5" class="border-y border-sky-500/40 bg-sky-500/5 px-6 py-3 font-sans">
                          <form onsubmit={submitLineComment} class="space-y-2" data-testid="comment-form">
                            <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
                              <span class="font-medium text-slate-700 dark:text-slate-200">
                                New Comment on <code class="font-mono text-sky-600 dark:text-sky-400">{composerFilePath}:{composerLineNo}</code> ({composerSide})
                              </span>
                              <span class="font-mono text-[11px] text-slate-400">
                                jj_change_id={jjChangeId} · {composerHunkHash}
                              </span>
                            </div>
                            <textarea
                              rows="2"
                              bind:value={composerBody}
                              data-testid="comment-body-input"
                              placeholder="Write line-anchored review feedback (Rebase-immune via jj_change_id + anchor_hunk_hash)..."
                              class="w-full rounded-md border border-slate-300 bg-white p-2 text-xs text-slate-900 focus:border-sky-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                            ></textarea>
                            <div class="flex flex-wrap items-center gap-2">
                              <select
                                bind:value={composerSeverity}
                                data-testid="comment-severity-select"
                                class="rounded-md border border-slate-300 bg-white px-2 py-1 text-xs dark:border-slate-700 dark:bg-slate-950"
                              >
                                <option value="info">info</option>
                                <option value="suggestion">suggestion</option>
                                <option value="blocking">blocking</option>
                              </select>
                              <button
                                type="submit"
                                disabled={submittingComment || !composerBody.trim()}
                                data-testid="comment-submit-btn"
                                class="rounded-md bg-sky-600 px-3 py-1 text-xs font-medium text-white hover:bg-sky-500 disabled:opacity-50"
                              >
                                Post Line Comment
                              </button>
                              <button
                                type="button"
                                onclick={() => (activeComposerKey = null)}
                                class="rounded-md border border-slate-300 px-2.5 py-1 text-xs text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                              >
                                Cancel
                              </button>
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
      </section>
    {/each}
  {/if}
</div>
