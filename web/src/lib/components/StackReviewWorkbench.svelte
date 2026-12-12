<script lang="ts">
  import type {
    AgentRun,
    CapabilityToken,
    Change,
    ChangeDiffResponse,
    ChangeStack,
    CommentSeverity,
    ReviewComment,
    ReviewDecision,
    ReviewDecisionValue,
    RunnerKind,
    StackStatus,
    VerificationBundle
  } from '../types';
  import * as api from '../api';
  import { formatUTC, shortID, statusBadgeClasses } from '../format';
  import DiffViewer from './DiffViewer.svelte';
  import EvidencePanel from './EvidencePanel.svelte';

  interface Props {
    owner: string;
    repo: string;
    stacks: ChangeStack[];
    selectedStackId: string;
    selectedStack: ChangeStack | null;
    selectedJJChangeId: string;
    onSelectStack: (stackId: string) => void;
    onSelectChange: (jjChangeId: string) => void;
    onRefreshStacks: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    stacks,
    selectedStackId,
    selectedStack,
    selectedJJChangeId,
    onSelectStack,
    onSelectChange,
    onRefreshStacks,
    onNotify
  }: Props = $props();

  let statusFilter = $state<StackStatus | ''>('');
  let diffData = $state<ChangeDiffResponse | null>(null);
  let selectedRevisionId = $state<string>('');
  let comments = $state<ReviewComment[]>([]);
  let reviews = $state<ReviewDecision[]>([]);
  let verifications = $state<VerificationBundle[]>([]);
  let agentRuns = $state<AgentRun[]>([]);
  let loadingChangeDetails = $state(false);
  let detailError = $state<string | null>(null);

  // Review decision state
  let reviewDecision = $state<ReviewDecisionValue>('approved');
  let reviewBody = $state('');
  let acknowledgeTaintedOrigin = $state(false);
  let submittingReview = $state(false);
  let submittingComment = $state(false);
  let triggeringVerification = $state(false);
  let mergingStack = $state(false);
  let mergeUptoJJChangeId = $state('');

  const filteredStacks = $derived(
    statusFilter ? stacks.filter((s) => s.status === statusFilter) : stacks
  );

  const orderedChanges = $derived(
    [...(selectedStack?.changes ?? [])].sort((a, b) => a.position - b.position)
  );

  const activeChange = $derived<Change | null>(
    orderedChanges.find((c) => c.jj_change_id === selectedJJChangeId) ?? orderedChanges[0] ?? null
  );

  const activeRevisionId = $derived(
    selectedRevisionId || diffData?.revision_id || activeChange?.current_revision_id || ''
  );

  $effect(() => {
    const ch = activeChange;
    const o = owner;
    const r = repo;
    if (!o || !r || !ch) {
      diffData = null;
      comments = [];
      reviews = [];
      verifications = [];
      agentRuns = [];
      return;
    }
    selectedRevisionId = '';
    void loadChangeArtifacts(o, r, ch.jj_change_id);
  });

  $effect(() => {
    if (orderedChanges.length > 0 && !mergeUptoJJChangeId) {
      mergeUptoJJChangeId = orderedChanges[orderedChanges.length - 1].jj_change_id;
    } else if (orderedChanges.length === 0) {
      mergeUptoJJChangeId = '';
    }
  });

  async function loadChangeArtifacts(o: string, r: string, jjChangeId: string, revisionId?: string) {
    loadingChangeDetails = true;
    detailError = null;
    try {
      const [diffRes, commentRes, reviewRes, verifRes, runRes] = await Promise.all([
        api.getChangeDiff(o, r, jjChangeId, revisionId).catch((err) => {
          detailError = err instanceof Error ? err.message : 'Failed to load diff';
          return null;
        }),
        api.listComments(o, r, jjChangeId).catch(() => [] as ReviewComment[]),
        api.listReviews(o, r, jjChangeId).catch(() => [] as ReviewDecision[]),
        api.listVerifications(o, r, jjChangeId).catch(() => [] as VerificationBundle[]),
        api.listAgentRuns(o, r, jjChangeId).catch(() => [] as AgentRun[])
      ]);
      diffData = diffRes;
      comments = commentRes;
      reviews = reviewRes;
      verifications = verifRes;
      agentRuns = runRes;
    } finally {
      loadingChangeDetails = false;
    }
  }

  async function handleRevisionSwitch(revId: string) {
    if (!activeChange) return;
    selectedRevisionId = revId;
    await loadChangeArtifacts(owner, repo, activeChange.jj_change_id, revId || undefined);
  }

  async function handleCreateComment(payload: {
    change_revision_id: string;
    file_path?: string;
    line_start?: number;
    line_end?: number;
    side?: 'base' | 'head';
    severity: CommentSeverity;
    anchor_hunk_hash?: string;
    body_markdown: string;
  }) {
    if (!activeChange) return;
    submittingComment = true;
    try {
      await api.createComment(owner, repo, activeChange.jj_change_id, payload);
      comments = await api.listComments(owner, repo, activeChange.jj_change_id);
      onNotify('success', `Comment anchored to ${activeChange.jj_change_id}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create comment');
    } finally {
      submittingComment = false;
    }
  }

  async function handleSubmitReview(e: SubmitEvent) {
    e.preventDefault();
    if (!activeChange || !activeRevisionId) return;
    submittingReview = true;
    try {
      await api.submitReview(owner, repo, activeChange.jj_change_id, {
        decision: reviewDecision,
        change_revision_id: activeRevisionId,
        body: reviewBody.trim(),
        acknowledge_tainted_origin: acknowledgeTaintedOrigin
      });
      reviewBody = '';
      await Promise.all([
        onRefreshStacks(),
        loadChangeArtifacts(owner, repo, activeChange.jj_change_id, selectedRevisionId || undefined)
      ]);
      onNotify('success', `Submitted ${reviewDecision} decision for ${activeChange.jj_change_id}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Review submission rejected');
    } finally {
      submittingReview = false;
    }
  }

  async function handleTriggerVerification(runnerKind: RunnerKind, targetSuite: string) {
    if (!activeChange || !selectedStack) return;
    triggeringVerification = true;
    try {
      await api.triggerVerification(owner, repo, {
        stack_id: selectedStack.id,
        jj_change_id: activeChange.jj_change_id,
        revision_id: activeRevisionId || undefined,
        runner_kind: runnerKind,
        target_suite: targetSuite,
        affected_paths_only: true
      });
      await Promise.all([
        onRefreshStacks(),
        loadChangeArtifacts(owner, repo, activeChange.jj_change_id, selectedRevisionId || undefined)
      ]);
      onNotify('success', `Verification triggered (${runnerKind})`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Verification trigger failed');
    } finally {
      triggeringVerification = false;
    }
  }

  async function handleMergeStack() {
    if (!selectedStack) return;
    mergingStack = true;
    try {
      const expectedHeadIds = orderedChanges
        .map((c) => c.current_revision_id)
        .filter((x): x is string => Boolean(x));
      const res = await api.mergeStack(owner, repo, selectedStack.id, {
        strategy: 'rebase_fast_forward',
        upto_jj_change_id: mergeUptoJJChangeId || undefined,
        expected_head_revision_ids: expectedHeadIds.length > 0 ? expectedHeadIds : undefined
      });
      await onRefreshStacks();
      if (activeChange) {
        await loadChangeArtifacts(owner, repo, activeChange.jj_change_id);
      }
      onNotify(
        'success',
        `Merged ${res.merged_jj_change_ids?.length ?? 0} change(s) into ${res.trunk_branch} (${shortID(res.merge_commit_sha, 10)})`
      );
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Merge stack blocked by gate');
    } finally {
      mergingStack = false;
    }
  }

  function stackCanMerge(stack: ChangeStack | null): boolean {
    if (!stack || stack.status !== 'open') return false;
    if (orderedChanges.length === 0) return false;
    return orderedChanges.every(
      (c) =>
        c.conflict_state === 'clean' &&
        (c.review_state === 'approved' || c.review_state === 'merged')
    );
  }
</script>

<div class="grid grid-cols-1 gap-4 lg:grid-cols-12" data-testid="stacks-workbench">
  <!-- Left Sidebar: ChangeStack Selector & Ordered Changes -->
  <aside class="space-y-4 lg:col-span-4 xl:col-span-3">
    <section class="rounded-lg border border-slate-200 bg-white p-3 dark:border-slate-800 dark:bg-slate-900">
      <div class="flex items-center justify-between gap-2">
        <h2 class="text-sm font-semibold text-slate-900 dark:text-white">Change Stacks</h2>
        <select
          bind:value={statusFilter}
          data-testid="stack-status-filter"
          aria-label="Filter stacks by status"
          class="rounded border border-slate-300 bg-white px-2 py-1 text-xs dark:border-slate-700 dark:bg-slate-950"
        >
          <option value="">All</option>
          <option value="open">open</option>
          <option value="merging">merging</option>
          <option value="merged">merged</option>
          <option value="closed">closed</option>
        </select>
      </div>

      <div class="mt-2.5 space-y-2" data-testid="stack-list">
        {#if filteredStacks.length === 0}
          <div class="rounded-md border border-dashed border-slate-300 p-4 text-center text-xs text-slate-500 dark:border-slate-700">
            No ChangeStacks in {owner}/{repo}.
          </div>
        {:else}
          {#each filteredStacks as stack (stack.id)}
            {@const isSelected = stack.id === (selectedStack?.id ?? selectedStackId)}
            <button
              type="button"
              data-testid="stack-item-{stack.id}"
              onclick={() => onSelectStack(stack.id)}
              class="w-full rounded-md border p-2.5 text-left transition-colors {isSelected
                ? 'border-sky-500 bg-sky-500/10 dark:border-sky-500/70'
                : 'border-slate-200 bg-slate-50/70 hover:bg-slate-100 dark:border-slate-800 dark:bg-slate-950/60 dark:hover:bg-slate-800/70'}"
            >
              <div class="flex items-center justify-between gap-1.5">
                <span class="font-mono text-[11px] text-slate-500">#{stack.sequence_no} · {stack.target_branch}</span>
                <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(stack.status)}">
                  {stack.status}
                </span>
              </div>
              <div class="mt-1 truncate text-xs font-semibold text-slate-900 dark:text-slate-100">
                {stack.title}
              </div>
              <div class="mt-1.5 flex flex-wrap items-center gap-1.5 text-[10px]">
                <span class="rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-slate-700 dark:bg-slate-800 dark:text-slate-300">
                  {stack.source_kind}
                </span>
                {#if stack.needs_rebase}
                  <span
                    data-testid="stack-needs-rebase-badge"
                    class="rounded border border-amber-500/40 bg-amber-500/15 px-1.5 py-0.5 font-medium text-amber-700 dark:text-amber-300"
                  >
                    needs rebase ({stack.behind_trunk_count ?? 1} behind)
                  </span>
                {/if}
              </div>
            </button>
          {/each}
        {/if}
      </div>
    </section>

    {#if selectedStack}
      <section class="rounded-lg border border-slate-200 bg-white p-3 dark:border-slate-800 dark:bg-slate-900">
        <div class="flex items-center justify-between gap-2">
          <h3 class="text-xs font-semibold uppercase tracking-wider text-slate-500 dark:text-slate-400">
            Ordered Changes ({orderedChanges.length})
          </h3>
          <span class="font-mono text-[11px] text-slate-400">base:{shortID(selectedStack.base_commit_sha, 8)}</span>
        </div>

        <div class="mt-2.5 space-y-2" data-testid="change-list">
          {#if orderedChanges.length === 0}
            <p class="text-xs text-slate-500">No changes found in stack.</p>
          {:else}
            {#each orderedChanges as ch (ch.id)}
              {@const isCurrent = activeChange?.jj_change_id === ch.jj_change_id}
              <button
                type="button"
                data-testid="change-item-{ch.jj_change_id}"
                onclick={() => onSelectChange(ch.jj_change_id)}
                class="w-full rounded-md border p-2.5 text-left transition-colors {isCurrent
                  ? 'border-sky-500 bg-sky-500/10'
                  : 'border-slate-200 bg-slate-50/70 hover:bg-slate-100 dark:border-slate-800 dark:bg-slate-950/60 dark:hover:bg-slate-800/70'}"
              >
                <div class="flex items-center justify-between gap-1.5">
                  <span class="font-mono text-[11px] font-semibold text-sky-700 dark:text-sky-300">
                    #{ch.position} · {ch.jj_change_id}
                  </span>
                  <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(ch.conflict_state)}">
                    {ch.conflict_state}
                  </span>
                </div>
                <div class="mt-1 truncate text-xs font-medium text-slate-900 dark:text-slate-100">
                  {ch.title}
                </div>
                <div class="mt-1.5 flex flex-wrap items-center gap-1.5 text-[10px]">
                  <span class="rounded border px-1.5 py-0.5 uppercase {statusBadgeClasses(ch.review_state)}">
                    rev:{ch.review_state}
                  </span>
                  <span class="rounded border px-1.5 py-0.5 uppercase {statusBadgeClasses(ch.latest_verification_status)}">
                    verify:{ch.latest_verification_status}
                  </span>
                  {#if ch.tainted_origin}
                    <span class="rounded border border-amber-500/40 bg-amber-500/15 px-1.5 py-0.5 font-semibold text-amber-700 dark:text-amber-300">
                      TAINTED ORIGIN
                    </span>
                  {/if}
                </div>
              </button>
            {/each}
          {/if}
        </div>
      </section>
    {/if}
  </aside>

  <!-- Main Review Workspace -->
  <main class="space-y-4 lg:col-span-8 xl:col-span-9">
    {#if !selectedStack || !activeChange}
      <div class="rounded-lg border border-dashed border-slate-300 bg-white p-10 text-center text-sm text-slate-500 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-400">
        Select a ChangeStack and Change on the left to inspect its syntax-highlighted unified diff, Agent Trace line attributions, VerificationBundle evidence, and submit HITL review decisions.
      </div>
    {:else}
      <!-- Stack Header & Merge Stack Bar -->
      <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="stack-header">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div>
            <div class="flex flex-wrap items-center gap-2">
              <span class="rounded border px-2 py-0.5 text-xs font-semibold uppercase {statusBadgeClasses(selectedStack.status)}">
                {selectedStack.status}
              </span>
              <h2 class="text-base font-semibold text-slate-900 dark:text-white">{selectedStack.title}</h2>
              {#if selectedStack.needs_rebase}
                <span class="rounded border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300">
                  Behind {selectedStack.target_branch} by {selectedStack.behind_trunk_count ?? 1} commit(s)
                </span>
              {/if}
            </div>
            <div class="mt-1 flex flex-wrap items-center gap-3 font-mono text-xs text-slate-500 dark:text-slate-400">
              <span>stack:{shortID(selectedStack.id, 12)}</span>
              <span>target:{selectedStack.target_branch}</span>
              {#if selectedStack.intent_id}
                <span>intent:{shortID(selectedStack.intent_id, 12)}</span>
              {/if}
              {#if selectedStack.merge_commit_sha}
                <span class="text-emerald-600 dark:text-emerald-400">merged:{shortID(selectedStack.merge_commit_sha, 12)}</span>
              {/if}
            </div>
          </div>

          <!-- Human-Only Merge Stack Control -->
          <div class="flex flex-wrap items-center gap-2">
            {#if orderedChanges.length > 1}
              <select
                bind:value={mergeUptoJJChangeId}
                aria-label="Merge prefix up to jj_change_id"
                class="rounded-md border border-slate-300 bg-white px-2 py-1.5 font-mono text-xs dark:border-slate-700 dark:bg-slate-950"
              >
                {#each orderedChanges as ch (ch.id)}
                  <option value={ch.jj_change_id}>upto #{ch.position} ({ch.jj_change_id})</option>
                {/each}
              </select>
            {/if}
            <button
              type="button"
              data-testid="merge-stack-btn"
              disabled={mergingStack || selectedStack.status !== 'open'}
              onclick={handleMergeStack}
              title={stackCanMerge(selectedStack) ? 'Rebase & fast-forward merge stack into trunk' : 'Merge gate requires clean conflict_state, approved review_state, and passed verification'}
              class="rounded-md px-3.5 py-1.5 text-xs font-semibold text-white shadow-sm disabled:opacity-50 {stackCanMerge(selectedStack)
                ? 'bg-emerald-600 hover:bg-emerald-500'
                : 'bg-slate-600 hover:bg-slate-500'}"
            >
              {mergingStack ? 'Merging...' : selectedStack.status === 'merged' ? 'Merged' : 'Merge Stack'}
            </button>
          </div>
        </div>
      </section>

      <!-- Active Change Summary + Revision Switcher -->
      <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="active-change-header">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div>
            <div class="flex flex-wrap items-center gap-2">
              <code class="rounded bg-sky-500/15 px-2 py-0.5 font-mono text-xs font-semibold text-sky-700 dark:text-sky-300">
                {activeChange.jj_change_id}
              </code>
              <h3 class="text-sm font-semibold text-slate-900 dark:text-white">{activeChange.title}</h3>
              <span class="rounded border px-2 py-0.5 text-[11px] font-semibold uppercase {statusBadgeClasses(activeChange.conflict_state)}">
                {activeChange.conflict_state}
              </span>
              <span class="rounded border px-2 py-0.5 text-[11px] font-semibold uppercase {statusBadgeClasses(activeChange.review_state)}">
                {activeChange.review_state}
              </span>
              {#if activeChange.tainted_origin}
                <span data-testid="change-tainted-warning" class="rounded border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[11px] font-semibold text-amber-700 dark:text-amber-300">
                  Tainted Session Origin — Explicit Ack Required to Approve
                </span>
              {/if}
            </div>
            {#if activeChange.description}
              <p class="mt-1.5 text-xs text-slate-600 dark:text-slate-300">{activeChange.description}</p>
            {/if}
            <div class="mt-2 flex flex-wrap items-center gap-3 font-mono text-[11px] text-slate-500">
              <span>commit:{shortID(diffData?.commit_sha ?? activeChange.current_commit_sha, 10)}</span>
              <span>tree:{shortID(diffData?.tree_sha ?? activeChange.current_tree_sha, 10)}</span>
              <span>+{activeChange.additions} / -{activeChange.deletions} across {activeChange.files_changed} file(s)</span>
            </div>
          </div>

          {#if diffData?.revisions && diffData.revisions.length > 0}
            <div class="flex items-center gap-2">
              <label for="revision-select" class="text-xs text-slate-500">Revision</label>
              <select
                id="revision-select"
                data-testid="revision-selector"
                value={selectedRevisionId || diffData.revision_id}
                onchange={(e) => handleRevisionSwitch((e.currentTarget as HTMLSelectElement).value)}
                class="rounded-md border border-slate-300 bg-white px-2 py-1 font-mono text-xs dark:border-slate-700 dark:bg-slate-950"
              >
                {#each diffData.revisions as rev (rev.revision_id ?? rev.id ?? rev.revision_number)}
                  {@const rid = rev.revision_id ?? rev.id ?? ''}
                  {@const rno = rev.revision_number ?? rev.revision_no ?? 1}
                  <option value={rid}>rev #{rno} ({shortID(rid, 8)})</option>
                {/each}
              </select>
            </div>
          {/if}
        </div>
      </section>

      {#if detailError}
        <div class="rounded-md border border-rose-500/40 bg-rose-500/10 p-3 text-xs text-rose-700 dark:text-rose-300">
          {detailError}
        </div>
      {/if}

      <!-- Review Decision Form (Human-Only Approval / Author-Approver Isolation) -->
      <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="review-decision-panel">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="text-sm font-semibold text-slate-900 dark:text-white">HITL-2 Review Decision</h3>
          <span class="font-mono text-[11px] text-slate-400">
            Bound to ({activeChange.jj_change_id}, rev:{shortID(activeRevisionId, 8)})
          </span>
        </div>

        <form onsubmit={handleSubmitReview} class="mt-3 space-y-3" data-testid="review-decision-form">
          <div class="flex flex-wrap items-center gap-2">
            <button
              type="button"
              data-testid="review-decision-approve"
              onclick={() => (reviewDecision = 'approved')}
              class="rounded-md border px-3 py-1.5 text-xs font-semibold transition-colors {reviewDecision === 'approved'
                ? 'border-emerald-500 bg-emerald-600 text-white'
                : 'border-slate-300 bg-white text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-300'}"
            >
              Approve
            </button>
            <button
              type="button"
              data-testid="review-decision-changes-requested"
              onclick={() => (reviewDecision = 'changes_requested')}
              class="rounded-md border px-3 py-1.5 text-xs font-semibold transition-colors {reviewDecision === 'changes_requested'
                ? 'border-rose-500 bg-rose-600 text-white'
                : 'border-slate-300 bg-white text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-300'}"
            >
              Request Changes
            </button>
            <button
              type="button"
              data-testid="review-decision-commented"
              onclick={() => (reviewDecision = 'commented')}
              class="rounded-md border px-3 py-1.5 text-xs font-semibold transition-colors {reviewDecision === 'commented'
                ? 'border-sky-500 bg-sky-600 text-white'
                : 'border-slate-300 bg-white text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-300'}"
            >
              Comment Only
            </button>

            <label class="ml-auto flex items-center gap-2 text-xs text-slate-700 dark:text-slate-300">
              <input
                type="checkbox"
                bind:checked={acknowledgeTaintedOrigin}
                data-testid="review-ack-taint-checkbox"
                class="rounded border-slate-300 text-amber-600 focus:ring-amber-500"
              />
              <span class={activeChange.tainted_origin ? 'font-semibold text-amber-600 dark:text-amber-300' : ''}>
                acknowledge_tainted_origin
              </span>
            </label>
          </div>

          <textarea
            rows="2"
            bind:value={reviewBody}
            data-testid="review-body-input"
            placeholder="Summarize verification evidence, plan alignment, or requested changes..."
            class="w-full rounded-md border border-slate-300 bg-white p-2.5 text-xs text-slate-900 focus:border-sky-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
          ></textarea>

          <div class="flex items-center justify-between gap-2">
            <p class="text-[11px] text-slate-500 dark:text-slate-400">
              Author/Approver isolation enforced server-side: agents cannot approve; human operator approval requires passed verification when configured.
            </p>
            <button
              type="submit"
              disabled={submittingReview || !activeRevisionId}
              data-testid="review-submit-btn"
              class="rounded-md bg-sky-600 px-4 py-1.5 text-xs font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
            >
              {submittingReview ? 'Submitting...' : 'Submit Review'}
            </button>
          </div>
        </form>

        {#if reviews.length > 0}
          <div class="mt-3 space-y-1.5 border-t border-slate-200 pt-3 dark:border-slate-800">
            <div class="text-[11px] font-semibold uppercase tracking-wider text-slate-400">Review History</div>
            {#each reviews as rd (rd.id)}
              <div class="flex flex-wrap items-center justify-between gap-2 rounded border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-xs dark:border-slate-800 dark:bg-slate-950">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(rd.decision)}">
                    {rd.decision}
                  </span>
                  <span class="font-mono text-[11px] text-slate-600 dark:text-slate-300">
                    {rd.reviewer_agent_id ? `agent:${shortID(rd.reviewer_agent_id)}` : `user:${shortID(rd.reviewer_user_id)}`}
                  </span>
                  {#if rd.acknowledge_tainted_origin}
                    <span class="rounded border border-amber-500/40 bg-amber-500/10 px-1.5 py-0.5 text-[10px] text-amber-700 dark:text-amber-300">
                      taint-acked
                    </span>
                  {/if}
                  {#if rd.is_superseded}
                    <span class="text-[10px] text-slate-400 line-through">superseded</span>
                  {/if}
                  {#if rd.body}
                    <span class="text-slate-700 dark:text-slate-200">{rd.body}</span>
                  {/if}
                </div>
                <span class="font-mono text-[11px] text-slate-400">{formatUTC(rd.created_at)}</span>
              </div>
            {/each}
          </div>
        {/if}
      </section>

      <!-- VerificationBundle & AgentRun Timeline -->
      <EvidencePanel
        {owner}
        {repo}
        stackId={selectedStack.id}
        jjChangeId={activeChange.jj_change_id}
        revisionId={activeRevisionId}
        {verifications}
        {agentRuns}
        {triggeringVerification}
        onTriggerVerification={handleTriggerVerification}
        onLoadBlob={(sha) => api.fetchBlobText(owner, repo, sha)}
      />

      <!-- Unified Syntax-Highlighted Diff + Agent Trace Attribution + Line Comments -->
      {#if loadingChangeDetails && !diffData}
        <div class="rounded-lg border border-slate-200 bg-white p-6 text-center text-xs text-slate-500 dark:border-slate-800 dark:bg-slate-900">
          Loading change diff and trace annotations...
        </div>
      {:else}
        <DiffViewer
          jjChangeId={activeChange.jj_change_id}
          revisionId={activeRevisionId}
          files={diffData?.files ?? []}
          {comments}
          {agentRuns}
          {submittingComment}
          onCreateComment={handleCreateComment}
        />
      {/if}
    {/if}
  </main>
</div>
