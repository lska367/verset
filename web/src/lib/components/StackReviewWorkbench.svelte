<script lang="ts">
  import type {
    AgentRun,
    Change,
    ChangeDiffResponse,
    ChangeStack,
    CodeOwnersResponse,
    CommentSeverity,
    DiagnosticAnnotation,
    ReviewComment,
    ReviewDecision,
    ReviewDecisionValue,
    RunnerKind,
    StackStatus,
    VerificationBundle
  } from '../types';
  import * as api from '../api';
  import { parseUnifiedFileDiff } from '../diff';
  import {
    extractLineAttributionsFromRuns,
    formatUTC,
    shortID,
    solidStatePillClasses,
    statusBadgeClasses
  } from '../format';
  import { renderMarkdownSafe } from '../markdown';
  import { repoTabPath } from '../router';
  import Icons from './Icons.svelte';
  import DiffViewer from './DiffViewer.svelte';
  import EvidencePanel from './EvidencePanel.svelte';
  import BestOfNCompareModal from './BestOfNCompareModal.svelte';

  type SubView = 'all' | 'conversation' | 'files';

  interface Props {
    owner: string;
    repo: string;
    stacks: ChangeStack[];
    selectedStackId: string;
    selectedStack: ChangeStack | null;
    selectedJJChangeId: string;
    refreshSignal?: number;
    onSelectStack: (stackId: string) => void;
    onSelectChange: (jjChangeId: string) => void;
    onRefreshStacks: () => Promise<void>;
    onNavigate?: (path: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    stacks,
    selectedStackId,
    selectedStack,
    selectedJJChangeId,
    refreshSignal = 0,
    onSelectStack,
    onSelectChange,
    onRefreshStacks,
    onNavigate,
    onNotify
  }: Props = $props();

  let statusFilter = $state<StackStatus | ''>('');
  let subView = $state<SubView>('all');
  let diffData = $state<ChangeDiffResponse | null>(null);
  let selectedRevisionId = $state<string>('');
  let comments = $state<ReviewComment[]>([]);
  let reviews = $state<ReviewDecision[]>([]);
  let verifications = $state<VerificationBundle[]>([]);
  let agentRuns = $state<AgentRun[]>([]);
  let codeOwners = $state<CodeOwnersResponse | null>(null);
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

  // Stack lifecycle controls (close / reopen / rebase / best-of-N)
  let showCloseConfirm = $state(false);
  let closeReason = $state('');
  let lifecycleBusy = $state(false);
  let selectingWinnerId = $state<string | null>(null);
  let rankDraft = $state<number>(1);
  let compareOpen = $state(false);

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

  const openStackCount = $derived(stacks.filter((s) => s.status === 'open' || s.status === 'merging').length);
  const mergedStackCount = $derived(stacks.filter((s) => s.status === 'merged').length);

  // Best-of-N peer candidate stacks sharing the same intent_id
  const peerCandidates = $derived.by(() => {
    const intentId = selectedStack?.intent_id;
    if (!intentId) return [] as ChangeStack[];
    return stacks
      .filter((s) => s.intent_id === intentId)
      .sort((a, b) => {
        if (Boolean(a.is_selected) !== Boolean(b.is_selected)) return a.is_selected ? -1 : 1;
        const ra = a.rank ?? 9999;
        const rb = b.rank ?? 9999;
        if (ra !== rb) return ra - rb;
        return a.sequence_no - b.sequence_no;
      });
  });

  const winnerCandidate = $derived(peerCandidates.find((c) => c.is_selected) ?? null);

  // Aggregate SARIF diagnostics from latest verification bundle(s) for inline DiffViewer annotations
  const activeDiagnostics = $derived.by<DiagnosticAnnotation[]>(() => {
    const out: DiagnosticAnnotation[] = [];
    for (const b of verifications) {
      if (Array.isArray(b.diagnostics) && b.diagnostics.length > 0) {
        out.push(...b.diagnostics);
        break; // use latest bundle with diagnostics
      }
    }
    return out;
  });

  // Compute exact AI vs. Mixed vs. Human attribution summary from diffData + agentRuns Agent Trace
  const attributionSummary = $derived.by(() => {
    const files = diffData?.files ?? [];
    let aiLines = 0;
    let mixedLines = 0;
    let humanLines = 0;
    let attributedAdded = 0;
    const models = new Set<string>();

    // Optional fallback: if diffData carries a raw `agent_trace` structure dynamically
    const rawDiffAny = diffData as unknown as {
      agent_trace?: {
        files?: Array<{
          path?: string;
          conversations?: Array<{
            contributor?: { type?: string; model_id?: string };
            ranges?: Array<{ start_line?: number; end_line?: number }>;
          }>;
        }>;
      };
    } | null;

    const traceRuns: AgentRun[] = [...agentRuns];
    if (rawDiffAny?.agent_trace && Array.isArray(rawDiffAny.agent_trace.files)) {
      traceRuns.push({
        id: 'diff-trace',
        repo_id: '',
        operator_id: '',
        agent_identity_id: '',
        gen_ai_provider: '',
        gen_ai_request_model: '',
        status: 'completed',
        input_tokens: 0,
        output_tokens: 0,
        cache_read_tokens: 0,
        cost_usd: 0,
        duration_ms: 0,
        trajectory_format: '',
        trajectory_size_bytes: 0,
        agent_trace_json: JSON.stringify(rawDiffAny.agent_trace),
        summary_text: '',
        started_at: '',
        created_at: ''
      });
    }

    for (const file of files) {
      const mergedAttrs = [
        ...(file.line_attributions ?? []),
        ...extractLineAttributionsFromRuns(traceRuns, file.path)
      ];
      for (const a of mergedAttrs) {
        if (a.model_id) {
          models.add(a.model_id.split('/').pop() || a.model_id);
        }
      }
      const hunks = parseUnifiedFileDiff(file.path, file.unified_diff, file.language, mergedAttrs);
      let fileAdded = 0;
      for (const hk of hunks) {
        for (const ln of hk.lines) {
          if (ln.kind !== 'add') continue;
          fileAdded += 1;
          if (ln.attribution) {
            attributedAdded += 1;
            if (ln.attribution.contributor_type === 'ai') {
              aiLines += 1;
            } else if (ln.attribution.contributor_type === 'mixed') {
              mixedLines += 1;
            } else {
              humanLines += 1;
            }
          } else {
            humanLines += 1;
          }
        }
      }
      // If unified diff had no parsed added lines but range attributions exist, sum attributed ranges
      if (fileAdded === 0 && mergedAttrs.length > 0) {
        for (const a of mergedAttrs) {
          const span = Math.max(1, a.end_line - a.start_line + 1);
          attributedAdded += span;
          if (a.contributor_type === 'ai') aiLines += span;
          else if (a.contributor_type === 'mixed') mixedLines += span;
          else humanLines += span;
        }
      }
    }

    for (const run of agentRuns) {
      if (run.gen_ai_request_model) {
        models.add(run.gen_ai_request_model.split('/').pop() || run.gen_ai_request_model);
      }
    }

    const total = aiLines + mixedLines + humanLines;
    const aiPct = total > 0 ? Math.round((aiLines / total) * 100) : 0;
    const mixedPct = total > 0 ? Math.round((mixedLines / total) * 100) : 0;
    const humanPct = total > 0 ? Math.max(0, 100 - aiPct - mixedPct) : 0;

    return {
      total,
      aiLines,
      mixedLines,
      humanLines,
      aiPct,
      mixedPct,
      humanPct,
      hasTrace: attributedAdded > 0 || models.size > 0,
      models: Array.from(models)
    };
  });

  $effect(() => {
    const ch = activeChange;
    const o = owner;
    const r = repo;
    const _sig = refreshSignal;
    void _sig;
    if (!o || !r || !ch) {
      diffData = null;
      comments = [];
      reviews = [];
      verifications = [];
      agentRuns = [];
      codeOwners = null;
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

      const filePaths = (diffRes?.files ?? []).map((f) => f.path).filter(Boolean);
      if (filePaths.length > 0) {
        codeOwners = await api
          .getCodeOwners(o, r, selectedStack?.target_branch, filePaths)
          .catch(() => null);
      } else {
        codeOwners = null;
      }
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
    parent_comment_id?: string | null;
    file_path?: string;
    line_start?: number;
    line_end?: number;
    side?: 'base' | 'head';
    severity: CommentSeverity;
    anchor_hunk_hash?: string;
    body_markdown: string;
    suggested_patch?: string;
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

  async function handleResolveComment(commentId: string) {
    if (!activeChange) return;
    try {
      await api.resolveComment(owner, repo, activeChange.jj_change_id, commentId);
      comments = await api.listComments(owner, repo, activeChange.jj_change_id);
      onNotify('success', 'Comment marked resolved');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to resolve comment');
    }
  }

  async function handleApplySuggestion(commentId: string) {
    if (!activeChange) return;
    try {
      const res = await api.applySuggestion(owner, repo, activeChange.jj_change_id, commentId);
      await onRefreshStacks();
      await loadChangeArtifacts(owner, repo, activeChange.jj_change_id);
      const revNo = res.revision?.revision_no ?? res.revision_no;
      onNotify('success', revNo ? `Applied suggested change → revision #${revNo}` : 'Applied suggested change');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to apply suggestion');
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

  async function handleCloseStack() {
    if (!selectedStack) return;
    lifecycleBusy = true;
    try {
      await api.closeStack(owner, repo, selectedStack.id, closeReason.trim());
      showCloseConfirm = false;
      closeReason = '';
      await onRefreshStacks();
      onNotify('success', `Closed ChangeStack #${selectedStack.sequence_no}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to close stack');
    } finally {
      lifecycleBusy = false;
    }
  }

  async function handleReopenStack() {
    if (!selectedStack) return;
    lifecycleBusy = true;
    try {
      await api.reopenStack(owner, repo, selectedStack.id);
      await onRefreshStacks();
      onNotify('success', `Reopened ChangeStack #${selectedStack.sequence_no}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to reopen stack');
    } finally {
      lifecycleBusy = false;
    }
  }

  async function handleRebaseStack() {
    if (!selectedStack) return;
    lifecycleBusy = true;
    try {
      const res = await api.rebaseStack(owner, repo, selectedStack.id);
      await onRefreshStacks();
      if (activeChange) {
        await loadChangeArtifacts(owner, repo, activeChange.jj_change_id);
      }
      const conflictNote = res.has_conflicts ? ' (conflicts detected)' : ' (clean)';
      onNotify(
        'success',
        `Rebased ${res.changes?.length ?? 0} change(s) onto trunk ${shortID(res.new_base_commit_sha, 8)}${conflictNote}`
      );
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Rebase onto trunk failed');
    } finally {
      lifecycleBusy = false;
    }
  }

  async function handleSelectBestOfN(candidateId: string) {
    if (!selectedStack?.intent_id) return;
    selectingWinnerId = candidateId;
    try {
      await api.selectBestOfNStack(owner, repo, candidateId, {
        intent_id: selectedStack.intent_id,
        rank: Number(rankDraft) > 0 ? Number(rankDraft) : 1
      });
      await onRefreshStacks();
      onNotify('success', `Selected stack ${shortID(candidateId, 8)} as Best-of-N winner`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to select Best-of-N winner');
    } finally {
      selectingWinnerId = null;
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

  function spineNodeTone(ch: Change): string {
    if (ch.review_state === 'merged') return 'node-done';
    if (
      ch.conflict_state !== 'clean' ||
      ch.review_state === 'changes_requested' ||
      ch.latest_verification_status === 'failed'
    ) {
      return 'node-danger';
    }
    if (ch.tainted_origin || ch.latest_verification_status === 'flaky') {
      return 'node-attention';
    }
    if (ch.review_state === 'approved' && ch.latest_verification_status === 'passed') {
      return 'node-success';
    }
    return 'node-accent';
  }

  const allConflictsClean = $derived(orderedChanges.length > 0 && orderedChanges.every((c) => c.conflict_state === 'clean'));
  const allApproved = $derived(
    orderedChanges.length > 0 && orderedChanges.every((c) => c.review_state === 'approved' || c.review_state === 'merged')
  );
  const allVerified = $derived(
    orderedChanges.length > 0 && orderedChanges.every((c) => c.latest_verification_status === 'passed')
  );
</script>

<div class="grid grid-cols-1 gap-5 lg:grid-cols-12" data-testid="stacks-workbench">
  <!-- Left Rail: GitHub PR Box List + Visual jj Stack Graph / DAG Rail -->
  <aside class="space-y-4 lg:col-span-4 xl:col-span-3">
    <!-- Change Stacks List Box -->
    <section class="gh-box overflow-hidden">
      <div class="gh-box-header flex items-center justify-between gap-2 px-3 py-2.5">
        <div class="flex items-center gap-2 text-xs font-semibold text-gh-fg">
          <Icons name="git-pull-request" size={14} class="text-gh-success" />
          <span>Change Stacks</span>
          <span class="gh-counter">{filteredStacks.length}</span>
        </div>
        <select
          bind:value={statusFilter}
          data-testid="stack-status-filter"
          aria-label="Filter stacks by status"
          class="gh-input py-0.5 text-[11px]"
        >
          <option value="">All ({stacks.length})</option>
          <option value="open">Open ({openStackCount})</option>
          <option value="merging">Merging</option>
          <option value="merged">Merged ({mergedStackCount})</option>
          <option value="closed">Closed</option>
        </select>
      </div>

      <div class="divide-y divide-gh-border-muted" data-testid="stack-list">
        {#if filteredStacks.length === 0}
          <div class="p-6 text-center text-xs text-gh-muted">
            No ChangeStacks in <code class="font-mono">{owner}/{repo}</code>.
          </div>
        {:else}
          {#each filteredStacks as stack (stack.id)}
            {@const isSelected = stack.id === (selectedStack?.id ?? selectedStackId)}
            <button
              type="button"
              data-testid="stack-item-{stack.id}"
              onclick={() => onSelectStack(stack.id)}
              class="block w-full border-l-2 px-3 py-2.5 text-left transition-colors {isSelected
                ? 'border-l-gh-accent-emphasis bg-gh-accent-subtle/60'
                : 'border-l-transparent bg-gh-canvas hover:bg-gh-subtle'}"
            >
              <div class="flex items-start gap-2">
                <span class="mt-0.5 shrink-0">
                  {#if stack.status === 'merged'}
                    <Icons name="git-merge" size={14} class="text-gh-done" />
                  {:else if stack.status === 'closed'}
                    <Icons name="x-circle" size={14} class="text-gh-danger" />
                  {:else}
                    <Icons name="git-pull-request" size={14} class="text-gh-success" />
                  {/if}
                </span>
                <div class="min-w-0 flex-1">
                  <div class="flex items-center justify-between gap-1.5">
                    <span class="truncate text-xs font-semibold text-gh-fg">{stack.title}</span>
                  </div>
                  <div class="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-gh-muted">
                    <span>#{stack.sequence_no}</span>
                    <span>→ {stack.target_branch}</span>
                    <span class="rounded border border-gh-border bg-gh-subtle px-1 py-0 text-[10px]">{stack.source_kind}</span>
                  </div>
                  <div class="mt-1.5 flex flex-wrap items-center gap-1.5">
                    <span class="gh-label border uppercase {statusBadgeClasses(stack.status)}">
                      {stack.status}
                    </span>
                    {#if stack.is_selected}
                      <span class="gh-label border border-gh-done-border bg-gh-done-subtle text-gh-done">
                        <Icons name="award" size={10} />
                        Winner{#if stack.rank} #{stack.rank}{/if}
                      </span>
                    {:else if stack.rank}
                      <span class="gh-label border border-gh-border bg-gh-subtle font-mono text-gh-muted">
                        rank #{stack.rank}
                      </span>
                    {/if}
                    {#if stack.needs_rebase}
                      <span
                        data-testid="stack-needs-rebase-badge"
                        class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention"
                      >
                        needs rebase ({stack.behind_trunk_count ?? 1} behind)
                      </span>
                    {/if}
                  </div>
                </div>
              </div>
            </button>
          {/each}
        {/if}
      </div>
    </section>

    <!-- Visual Stack Graph / DAG Spine Rail (jj Commit Graph) -->
    {#if selectedStack}
      <section class="gh-box overflow-hidden" data-testid="stack-dag-rail">
        <div class="gh-box-header flex items-center justify-between gap-2 px-3 py-2.5">
          <div class="flex items-center gap-1.5 text-xs font-semibold text-gh-fg">
            <Icons name="git-branch" size={14} class="text-gh-accent" />
            <span>Stack Graph</span>
            <span class="gh-counter">{orderedChanges.length}</span>
          </div>
          <span class="font-mono text-[11px] text-gh-muted">jj spine</span>
        </div>

        <div class="p-2.5" data-testid="change-list">
          {#if orderedChanges.length === 0}
            <p class="p-2 text-xs text-gh-muted">No changes found in stack.</p>
          {:else}
            <!-- Trunk Base Anchor Node -->
            <div class="dag-row dag-trunk-row">
              <div class="dag-track" aria-hidden="true">
                <span class="dag-dot node-trunk"></span>
                <span class="dag-line"></span>
              </div>
              <div class="flex min-w-0 flex-1 items-center justify-between gap-1.5 pb-2.5">
                <div class="flex min-w-0 items-center gap-1.5 text-[11px]">
                  <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono font-semibold text-gh-fg">
                    {selectedStack.target_branch}
                  </span>
                  <span class="text-gh-muted">trunk base</span>
                </div>
                <code class="font-mono text-[10px] text-gh-muted">
                  {shortID(selectedStack.base_commit_sha, 7)}
                </code>
              </div>
            </div>

            <!-- Connected Change Nodes (#1 -> #2 -> ... -> HEAD) -->
            {#each orderedChanges as ch, idx (ch.id)}
              {@const isCurrent = activeChange?.jj_change_id === ch.jj_change_id}
              {@const isHead = idx === orderedChanges.length - 1}
              {@const nodeTone = spineNodeTone(ch)}
              <div class="dag-row">
                <div class="dag-track" aria-hidden="true">
                  <span class="dag-line-top"></span>
                  <span class="dag-dot {nodeTone} {isCurrent ? 'dag-dot-active' : ''}"></span>
                  {#if !isHead}
                    <span class="dag-line"></span>
                  {/if}
                </div>

                <button
                  type="button"
                  data-testid="change-item-{ch.jj_change_id}"
                  onclick={() => onSelectChange(ch.jj_change_id)}
                  class="mb-2 block min-w-0 flex-1 rounded-md border px-2.5 py-2 text-left transition-colors {isCurrent
                    ? 'border-gh-accent-border bg-gh-accent-subtle/65'
                    : 'border-gh-border-muted bg-gh-canvas hover:border-gh-border hover:bg-gh-subtle'}"
                >
                  <div class="flex items-center justify-between gap-1">
                    <div class="flex min-w-0 items-center gap-1.5">
                      <span class="truncate font-mono text-[11px] font-semibold text-gh-accent">
                        #{ch.position} · {shortID(ch.jj_change_id, 10)}
                      </span>
                      {#if isHead}
                        <span class="rounded bg-gh-done-subtle px-1 py-0 font-mono text-[9px] font-bold uppercase text-gh-done">
                          HEAD
                        </span>
                      {/if}
                    </div>
                    <span class="gh-label border uppercase {statusBadgeClasses(ch.tainted_origin ? 'tainted' : 'clean')}">
                      {ch.tainted_origin ? 'TAINTED' : 'CLEAN'}
                    </span>
                  </div>

                  <div class="mt-1 truncate text-xs font-semibold text-gh-fg" title={ch.title}>{ch.title}</div>

                  <div class="mt-1.5 flex flex-wrap items-center gap-1 text-[10px]">
                    <span class="gh-label border uppercase {statusBadgeClasses(ch.review_state)}">
                      REV:{ch.review_state}
                    </span>
                    <span class="gh-label border uppercase {statusBadgeClasses(ch.latest_verification_status)}">
                      VERIFY:{ch.latest_verification_status}
                    </span>
                    {#if ch.conflict_state !== 'clean'}
                      <span class="gh-label border uppercase {statusBadgeClasses(ch.conflict_state)}">
                        {ch.conflict_state}
                      </span>
                    {/if}
                  </div>

                  <div class="mt-1.5 flex items-center justify-between gap-2 font-mono text-[11px]">
                    <span class="flex items-center gap-1.5">
                      <span class="font-semibold text-gh-success">+{ch.additions}</span>
                      <span class="font-semibold text-gh-danger">-{ch.deletions}</span>
                    </span>
                    <span class="text-[10px] text-gh-muted">
                      {ch.files_changed} file{ch.files_changed === 1 ? '' : 's'}
                    </span>
                  </div>
                </button>
              </div>
            {/each}
          {/if}
        </div>
      </section>
    {/if}
  </aside>

  <!-- Main GitHub Pull Request / Change Review Workspace -->
  <main class="space-y-5 lg:col-span-8 xl:col-span-9">
    {#if !selectedStack || !activeChange}
      <div class="gh-box border-dashed p-10 text-center text-sm text-gh-muted">
        Select a ChangeStack and Change on the left to inspect its syntax-highlighted unified/split diff, Agent Trace line attributions, VerificationBundle checks, and submit HITL review decisions.
      </div>
    {:else}
      <!-- Best-of-N Candidate Bar + Side-by-Side Comparison Trigger -->
      {#if peerCandidates.length > 1 && selectedStack.intent_id}
        <section
          data-testid="best-of-n-banner"
          class="gh-box overflow-hidden border-gh-done-border"
        >
          <div class="gh-box-header flex flex-wrap items-center justify-between gap-2.5 bg-gh-done-subtle/75 px-4 py-2.5 text-xs">
            <div class="flex flex-wrap items-center gap-2 font-semibold text-gh-done">
              <Icons name="award" size={15} />
              <span>Best-of-N Candidates</span>
              <span class="gh-counter">{peerCandidates.length}</span>
              {#if winnerCandidate}
                <span class="gh-pill gh-pill-done">
                  <Icons name="sparkles" size={10} />
                  <span>Winner #{winnerCandidate.rank ?? 1} · #{winnerCandidate.sequence_no}</span>
                </span>
              {/if}
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                data-testid="compare-best-of-n-btn"
                onclick={() => (compareOpen = true)}
                class="gh-btn-accent py-1 text-[11px]"
              >
                <Icons name="compare" size={13} />
                <span>Compare {peerCandidates.length} Candidates Side-by-Side</span>
              </button>
              <div class="flex items-center gap-1.5">
                <label for="best-of-n-rank" class="text-[11px] text-gh-muted">Rank</label>
                <input
                  id="best-of-n-rank"
                  type="number"
                  min="1"
                  bind:value={rankDraft}
                  class="gh-input w-14 py-0.5 font-mono text-[11px]"
                />
              </div>
            </div>
          </div>

          <div class="divide-y divide-gh-border-muted">
            {#each peerCandidates as cand (cand.id)}
              <div class="flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs {cand.id === selectedStack.id ? 'bg-gh-accent-subtle/40' : ''}">
                <div class="flex min-w-0 flex-wrap items-center gap-2">
                  <button
                    type="button"
                    onclick={() => onSelectStack(cand.id)}
                    class="truncate font-semibold text-gh-accent hover:underline"
                  >
                    #{cand.sequence_no} {cand.title}
                  </button>
                  <span class="gh-label border uppercase {statusBadgeClasses(cand.status)}">{cand.status}</span>
                  {#if cand.is_selected}
                    <span class="gh-label border border-gh-done-border bg-gh-done-subtle text-gh-done">
                      <Icons name="award" size={10} /> Winner #{cand.rank ?? 1}
                    </span>
                  {:else if cand.rank}
                    <span class="font-mono text-[11px] text-gh-muted">rank #{cand.rank}</span>
                  {/if}
                </div>
                <button
                  type="button"
                  data-testid="select-best-of-n-btn-{cand.id}"
                  disabled={selectingWinnerId === cand.id}
                  onclick={() => handleSelectBestOfN(cand.id)}
                  class={cand.is_selected ? 'gh-btn py-0.5 text-[11px]' : 'gh-btn-primary py-0.5 text-[11px]'}
                >
                  {selectingWinnerId === cand.id ? 'Selecting…' : cand.is_selected ? 'Update Rank' : 'Select Winner'}
                </button>
              </div>
            {/each}
          </div>
        </section>

        <BestOfNCompareModal
          open={compareOpen}
          {owner}
          {repo}
          intentId={selectedStack.intent_id}
          onClose={() => (compareOpen = false)}
          onSelectWinner={async (sid) => {
            await onRefreshStacks();
            onSelectStack(sid);
            compareOpen = false;
          }}
          onJumpToStack={(sid) => {
            onSelectStack(sid);
            compareOpen = false;
          }}
          {onNotify}
        />
      {/if}

      <!-- GitHub PR Title Header -->
      <section class="border-b border-gh-border pb-4" data-testid="stack-header">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <h1 class="text-2xl font-semibold tracking-tight text-gh-fg">
            {selectedStack.title}
            <span class="ml-1.5 font-normal text-gh-muted">#{selectedStack.sequence_no}</span>
          </h1>

          <!-- Stack Lifecycle Controls (Rebase / Close / Reopen) -->
          <div class="flex flex-wrap items-center gap-2">
            {#if selectedStack.status === 'open'}
              <button
                type="button"
                data-testid="rebase-stack-btn"
                disabled={lifecycleBusy}
                onclick={handleRebaseStack}
                class="gh-btn"
              >
                <Icons name="sync" size={13} class="text-gh-accent" />
                <span>{lifecycleBusy ? 'Working…' : 'Rebase onto Trunk'}</span>
              </button>
              <button
                type="button"
                data-testid="close-stack-toggle-btn"
                disabled={lifecycleBusy}
                onclick={() => (showCloseConfirm = !showCloseConfirm)}
                class="gh-btn-danger"
              >
                <Icons name="x-circle" size={13} />
                <span>Close Stack</span>
              </button>
            {:else if selectedStack.status === 'closed'}
              <button
                type="button"
                data-testid="reopen-stack-btn"
                disabled={lifecycleBusy}
                onclick={handleReopenStack}
                class="gh-btn-primary"
              >
                <Icons name="git-pull-request" size={13} />
                <span>{lifecycleBusy ? 'Reopening…' : 'Reopen Stack'}</span>
              </button>
            {/if}
            <div class="flex items-center gap-1.5 font-mono text-xs text-gh-muted">
              <span class="font-semibold text-gh-success">+{activeChange.additions}</span>
              <span class="font-semibold text-gh-danger">-{activeChange.deletions}</span>
            </div>
          </div>
        </div>

        {#if showCloseConfirm && selectedStack.status === 'open'}
          <div class="mt-3 flex flex-wrap items-center gap-2 rounded-md border border-gh-danger-border bg-gh-danger-subtle p-3 text-xs" data-testid="close-stack-confirm">
            <span class="font-semibold text-gh-danger">Confirm close stack #{selectedStack.sequence_no}:</span>
            <input
              type="text"
              bind:value={closeReason}
              placeholder="Optional closure reason…"
              class="gh-input min-w-[200px] flex-1"
            />
            <button type="button" onclick={() => (showCloseConfirm = false)} class="gh-btn">Cancel</button>
            <button
              type="button"
              data-testid="close-stack-confirm-btn"
              disabled={lifecycleBusy}
              onclick={handleCloseStack}
              class="gh-btn-danger-solid"
            >
              {lifecycleBusy ? 'Closing…' : 'Confirm Close'}
            </button>
          </div>
        {/if}

        <div class="mt-2.5 flex flex-wrap items-center gap-2.5 text-xs text-gh-muted">
          <span
            class="inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs font-semibold capitalize {solidStatePillClasses(selectedStack.status)}"
          >
            <Icons name={selectedStack.status === 'merged' ? 'git-merge' : 'git-pull-request'} size={14} />
            {selectedStack.status}
          </span>

          <span>
            <strong class="font-mono font-semibold text-gh-fg">{selectedStack.source_kind}</strong>
            wants to merge {orderedChanges.length} change{orderedChanges.length === 1 ? '' : 's'} into
            <code class="rounded bg-gh-accent-subtle px-1.5 py-0.5 font-mono text-gh-accent">{selectedStack.target_branch}</code>
          </span>

          {#if selectedStack.is_selected}
            <span class="gh-label border border-gh-done-border bg-gh-done-subtle text-gh-done">
              <Icons name="award" size={11} />
              Best-of-N Winner{#if selectedStack.rank} (#{selectedStack.rank}){/if}
            </span>
          {/if}

          {#if selectedStack.needs_rebase}
            <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
              Behind {selectedStack.target_branch} by {selectedStack.behind_trunk_count ?? 1} commit(s)
            </span>
          {/if}

          {#if selectedStack.merge_commit_sha}
            <span class="gh-label border border-gh-done-border bg-gh-done-subtle font-mono text-gh-done">
              merged:{shortID(selectedStack.merge_commit_sha, 12)}
            </span>
          {/if}

          {#if selectedStack.intent_id}
            {#if onNavigate}
              <button
                type="button"
                onclick={() => onNavigate?.(repoTabPath(owner, repo, 'intents', { intentId: selectedStack!.intent_id! }))}
                class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[11px] text-gh-accent hover:border-gh-accent-border hover:underline"
              >
                intent:{shortID(selectedStack.intent_id, 12)}
              </button>
            {:else}
              <span class="font-mono text-[11px] text-gh-muted">intent:{shortID(selectedStack.intent_id, 12)}</span>
            {/if}
          {/if}

          <!-- Matched CODEOWNERS Badge -->
          {#if codeOwners && codeOwners.found && codeOwners.required_owners.length > 0}
            <span
              data-testid="stack-codeowners-badge"
              title="Matched CODEOWNERS ({codeOwners.path})"
              class="gh-label border border-gh-accent-border bg-gh-accent-subtle font-mono text-gh-accent"
            >
              <Icons name="users" size={11} />
              CODEOWNERS: {codeOwners.required_owners.join(', ')}
            </span>
          {/if}
        </div>

        <!-- GitHub PR Sub-Navigation Tabs -->
        <div class="mt-4 flex flex-wrap items-center justify-between gap-3 border-b border-gh-border">
          <div class="flex items-center gap-1" role="tablist" aria-label="Change stack detail views">
            <button
              type="button"
              role="tab"
              aria-selected={subView === 'all'}
              onclick={() => (subView = 'all')}
              class="flex items-center gap-1.5 rounded-t-md border border-b-0 px-3.5 py-2 text-xs font-medium transition-colors {subView === 'all'
                ? 'relative -mb-px border-gh-border bg-gh-canvas font-semibold text-gh-fg'
                : 'border-transparent text-gh-muted hover:text-gh-fg'}"
            >
              <Icons name="book" size={14} />
              <span>Unified View</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subView === 'conversation'}
              onclick={() => (subView = 'conversation')}
              class="flex items-center gap-1.5 rounded-t-md border border-b-0 px-3.5 py-2 text-xs font-medium transition-colors {subView === 'conversation'
                ? 'relative -mb-px border-gh-border bg-gh-canvas font-semibold text-gh-fg'
                : 'border-transparent text-gh-muted hover:text-gh-fg'}"
            >
              <Icons name="comment" size={14} />
              <span>Checks &amp; Review</span>
              <span class="gh-counter">{verifications.length + reviews.length}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subView === 'files'}
              onclick={() => (subView = 'files')}
              class="flex items-center gap-1.5 rounded-t-md border border-b-0 px-3.5 py-2 text-xs font-medium transition-colors {subView === 'files'
                ? 'relative -mb-px border-gh-border bg-gh-canvas font-semibold text-gh-fg'
                : 'border-transparent text-gh-muted hover:text-gh-fg'}"
            >
              <Icons name="file-diff" size={14} />
              <span>Files Changed</span>
              <span class="gh-counter">{diffData?.files?.length ?? activeChange.files_changed}</span>
            </button>
          </div>

          {#if diffData?.revisions && diffData.revisions.length > 0}
            <div class="mb-1.5 flex items-center gap-2">
              <label for="revision-select" class="text-[11px] font-medium text-gh-muted">Revision</label>
              <select
                id="revision-select"
                data-testid="revision-selector"
                value={selectedRevisionId || diffData.revision_id}
                onchange={(e) => handleRevisionSwitch((e.currentTarget as HTMLSelectElement).value)}
                class="gh-input py-1 font-mono text-[11px]"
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

      <!-- Active Change Identifier Strip -->
      <section class="gh-box p-4" data-testid="active-change-header">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <code class="rounded border border-gh-accent-border bg-gh-accent-subtle px-2 py-0.5 font-mono text-xs font-semibold text-gh-accent">
                {activeChange.jj_change_id}
              </code>
              <h2 class="text-sm font-semibold text-gh-fg">{activeChange.title}</h2>
              <span class="gh-label border uppercase {statusBadgeClasses(activeChange.conflict_state)}">
                {activeChange.conflict_state}
              </span>
              <span class="gh-label border uppercase {statusBadgeClasses(activeChange.review_state)}">
                {activeChange.review_state}
              </span>
            </div>
            {#if activeChange.description}
              <div class="gh-markdown mt-2 text-xs text-gh-muted">
                {@html renderMarkdownSafe(activeChange.description)}
              </div>
            {/if}
            <div class="mt-2 flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
              <span>stack:{shortID(selectedStack.id, 12)}</span>
              <span>commit:{shortID(diffData?.commit_sha ?? activeChange.current_commit_sha, 10)}</span>
              <span>tree:{shortID(diffData?.tree_sha ?? activeChange.current_tree_sha, 10)}</span>
              <span>+{activeChange.additions} / -{activeChange.deletions} across {activeChange.files_changed} file(s)</span>
            </div>
          </div>

          {#if activeChange.tainted_origin}
            <div
              data-testid="change-tainted-warning"
              class="flex items-center gap-2 rounded-md border border-gh-attention-border bg-gh-attention-subtle px-3 py-1.5 text-xs font-semibold text-gh-attention"
            >
              <Icons name="shield-alert" size={15} />
              <span>Tainted Session Origin — Explicit Ack Required to Approve</span>
            </div>
          {/if}
        </div>
      </section>

      {#if detailError}
        <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle p-3 text-xs text-gh-danger">
          {detailError}
        </div>
      {/if}

      {#if subView === 'all' || subView === 'conversation'}
        <!-- GitHub-style Merge Readiness & Human-Only Merge Box -->
        <section class="gh-box overflow-hidden">
          <div class="divide-y divide-gh-border-muted">
            <div class="flex items-center gap-3 px-4 py-3 text-xs">
              <Icons
                name={allConflictsClean ? 'check-circle' : 'x-circle'}
                size={18}
                class={allConflictsClean ? 'text-gh-success' : 'text-gh-danger'}
              />
              <div>
                <div class="font-semibold text-gh-fg">
                  {allConflictsClean ? 'This stack has no conflicts with the base branch' : 'Conflict detected in ChangeStack'}
                </div>
                <div class="text-gh-muted">Jujutsu immutable change graph verified clean across {orderedChanges.length} change(s).</div>
              </div>
            </div>

            <div class="flex items-center gap-3 px-4 py-3 text-xs">
              <Icons
                name={allVerified ? 'check-circle' : 'clock'}
                size={18}
                class={allVerified ? 'text-gh-success' : 'text-gh-attention'}
              />
              <div>
                <div class="font-semibold text-gh-fg">
                  {allVerified ? 'VerificationBundle checks passed' : 'VerificationBundle checks pending or incomplete'}
                </div>
                <div class="text-gh-muted">Bound to exact <code class="font-mono">tree_sha</code> snapshot before merge gate clearance.</div>
              </div>
            </div>

            <div class="flex items-center gap-3 px-4 py-3 text-xs">
              <Icons
                name={allApproved ? 'check-circle' : 'clock'}
                size={18}
                class={allApproved ? 'text-gh-success' : 'text-gh-muted'}
              />
              <div>
                <div class="font-semibold text-gh-fg">
                  {allApproved ? 'Human review approved' : 'Human review required'}
                </div>
                <div class="text-gh-muted">Author/Approver isolation enforced server-side — agents can never self-approve.</div>
              </div>
            </div>

            <!-- Action Footer -->
            <div class="flex flex-wrap items-center justify-between gap-3 bg-gh-subtle px-4 py-3">
              <div class="text-xs text-gh-muted">
                {#if selectedStack.status === 'merged'}
                  <span class="font-semibold text-gh-done">Stack merged into <code class="font-mono">{selectedStack.target_branch}</code>.</span>
                {:else if selectedStack.status === 'closed'}
                  <span class="font-semibold text-gh-danger">Stack is closed. Reopen to resume review or merge.</span>
                {:else}
                  Rebase &amp; fast-forward serial merge (Human-Only).
                {/if}
              </div>

              <div class="flex flex-wrap items-center gap-2">
                {#if orderedChanges.length > 1}
                  <select
                    bind:value={mergeUptoJJChangeId}
                    aria-label="Merge prefix up to jj_change_id"
                    class="gh-input font-mono text-[11px]"
                  >
                    {#each orderedChanges as ch (ch.id)}
                      <option value={ch.jj_change_id}>upto #{ch.position} ({shortID(ch.jj_change_id, 12)})</option>
                    {/each}
                  </select>
                {/if}
                <button
                  type="button"
                  data-testid="merge-stack-btn"
                  disabled={mergingStack || selectedStack.status !== 'open'}
                  onclick={handleMergeStack}
                  title={stackCanMerge(selectedStack)
                    ? 'Rebase & fast-forward merge stack into trunk'
                    : 'Merge gate requires clean conflict_state, approved review_state, and passed verification'}
                  class={selectedStack.status === 'merged'
                    ? 'inline-flex cursor-default items-center gap-1.5 rounded-md border border-gh-done-border bg-gh-done-subtle px-4 py-1.5 text-xs font-semibold text-gh-done'
                    : stackCanMerge(selectedStack)
                      ? 'gh-btn-primary px-4'
                      : 'gh-btn px-4'}
                >
                  <Icons name="git-merge" size={14} />
                  <span>{mergingStack ? 'Merging…' : selectedStack.status === 'merged' ? 'Merged' : 'Merge Stack'}</span>
                </button>
              </div>
            </div>
          </div>
        </section>

        <!-- HITL-2 Review Decision Box -->
        <section class="gh-box overflow-hidden" data-testid="review-decision-panel">
          <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
            <div class="flex items-center gap-2 text-xs font-semibold text-gh-fg">
              <Icons name="shield-check" size={15} class="text-gh-muted" />
              <span>HITL-2 Review Decision</span>
            </div>
            <span class="font-mono text-[11px] text-gh-muted">
              ({shortID(activeChange.jj_change_id, 16)}, rev:{shortID(activeRevisionId, 8)})
            </span>
          </div>

          <form onsubmit={handleSubmitReview} class="space-y-3 p-4" data-testid="review-decision-form">
            <textarea
              rows="2"
              bind:value={reviewBody}
              data-testid="review-body-input"
              placeholder="Summarize verification evidence, plan alignment, or requested changes…"
              class="gh-input w-full"
            ></textarea>

            <div class="flex flex-wrap items-center justify-between gap-3">
              <div class="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  data-testid="review-decision-approve"
                  onclick={() => (reviewDecision = 'approved')}
                  class={reviewDecision === 'approved' ? 'gh-btn-primary' : 'gh-btn'}
                >
                  <Icons name="check-circle" size={13} />
                  <span>Approve</span>
                </button>
                <button
                  type="button"
                  data-testid="review-decision-changes-requested"
                  onclick={() => (reviewDecision = 'changes_requested')}
                  class={reviewDecision === 'changes_requested' ? 'gh-btn-danger-solid' : 'gh-btn'}
                >
                  <Icons name="x-circle" size={13} />
                  <span>Request Changes</span>
                </button>
                <button
                  type="button"
                  data-testid="review-decision-commented"
                  onclick={() => (reviewDecision = 'commented')}
                  class="gh-btn {reviewDecision === 'commented'
                    ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                    : ''}"
                >
                  <Icons name="comment" size={13} />
                  <span>Comment Only</span>
                </button>
              </div>

              <div class="flex flex-wrap items-center gap-3">
                <label class="flex items-center gap-1.5 text-xs text-gh-muted">
                  <input
                    type="checkbox"
                    bind:checked={acknowledgeTaintedOrigin}
                    data-testid="review-ack-taint-checkbox"
                    class="h-3.5 w-3.5 rounded border-gh-border accent-gh-attention-emphasis"
                  />
                  <span class={activeChange.tainted_origin ? 'font-semibold text-gh-attention' : ''}>
                    acknowledge_tainted_origin
                  </span>
                </label>

                <button
                  type="submit"
                  disabled={submittingReview || !activeRevisionId}
                  data-testid="review-submit-btn"
                  class="gh-btn-primary px-4"
                >
                  {submittingReview ? 'Submitting…' : 'Submit Review'}
                </button>
              </div>
            </div>
          </form>

          {#if reviews.length > 0}
            <div class="border-t border-gh-border-muted bg-gh-subtle/50 px-4 py-3">
              <div class="mb-2 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">Review History</div>
              <div class="space-y-1.5">
                {#each reviews as rd (rd.id)}
                  <div class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-gh-border-muted bg-gh-canvas px-3 py-2 text-xs">
                    <div class="flex flex-wrap items-center gap-2">
                      <span class="gh-label border uppercase {statusBadgeClasses(rd.decision)}">
                        {rd.decision}
                      </span>
                      <span class="font-mono text-[11px] font-medium text-gh-fg">
                        {rd.reviewer_agent_id ? `agent:${shortID(rd.reviewer_agent_id)}` : `user:${shortID(rd.reviewer_user_id)}`}
                      </span>
                      {#if rd.acknowledge_tainted_origin}
                        <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
                          taint-acked
                        </span>
                      {/if}
                      {#if rd.is_superseded}
                        <span class="text-[11px] text-gh-muted line-through">superseded</span>
                      {/if}
                      {#if rd.body}
                        <span class="text-gh-fg">{rd.body}</span>
                      {/if}
                    </div>
                    <span class="font-mono text-[11px] text-gh-muted">{formatUTC(rd.created_at)}</span>
                  </div>
                {/each}
              </div>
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
      {/if}

      {#if subView === 'all' || subView === 'files'}
        {#if loadingChangeDetails && !diffData}
          <div class="gh-box p-6 text-center text-xs text-gh-muted">
            Loading change diff and Agent Trace annotations…
          </div>
        {:else}
          <!-- AI vs. Human Attribution Summary Bar (above Diff) -->
          {#if attributionSummary.total > 0}
            <section
              class="gh-box p-3.5 text-xs"
              data-testid="attribution-summary-bar"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="inline-flex items-center gap-1.5 font-semibold text-gh-fg">
                    <Icons name="sparkles" size={14} class="text-gh-done" />
                    <span>Authorship &amp; Agent Trace Attribution</span>
                  </span>
                  <span class="font-mono text-[11px] text-gh-muted">
                    <strong class="text-gh-done">{attributionSummary.aiPct}% AI</strong>
                    <span> · </span>
                    <strong class="text-gh-attention">{attributionSummary.mixedPct}% Mixed</strong>
                    <span> · </span>
                    <strong class="text-gh-success">{attributionSummary.humanPct}% Human</strong>
                    <span class="ml-1 opacity-75">({attributionSummary.total} added lines)</span>
                  </span>
                </div>

                {#if attributionSummary.models.length > 0}
                  <div class="flex flex-wrap items-center gap-1.5">
                    {#each attributionSummary.models as model (model)}
                      <span class="gh-pill gh-pill-done font-mono text-[10px]">
                        <Icons name="cpu" size={10} />
                        <span>{model}</span>
                      </span>
                    {/each}
                  </div>
                {/if}
              </div>

              <!-- Segmented Authorship Bar -->
              <div
                class="attr-bar mt-2.5 flex h-2 w-full overflow-hidden rounded-full bg-gh-inset"
                role="img"
                aria-label="{attributionSummary.aiPct}% AI, {attributionSummary.mixedPct}% Mixed, {attributionSummary.humanPct}% Human"
              >
                {#if attributionSummary.aiPct > 0}
                  <div
                    class="attr-seg-ai h-full transition-all"
                    style="width: {attributionSummary.aiPct}%"
                    title="AI: {attributionSummary.aiLines} line(s) ({attributionSummary.aiPct}%)"
                  ></div>
                {/if}
                {#if attributionSummary.mixedPct > 0}
                  <div
                    class="attr-seg-mixed h-full transition-all"
                    style="width: {attributionSummary.mixedPct}%"
                    title="Mixed: {attributionSummary.mixedLines} line(s) ({attributionSummary.mixedPct}%)"
                  ></div>
                {/if}
                {#if attributionSummary.humanPct > 0}
                  <div
                    class="attr-seg-human h-full transition-all"
                    style="width: {attributionSummary.humanPct}%"
                    title="Human: {attributionSummary.humanLines} line(s) ({attributionSummary.humanPct}%)"
                  ></div>
                {/if}
              </div>

              <div class="mt-2 flex flex-wrap items-center gap-4 text-[11px] text-gh-muted">
                <span class="inline-flex items-center gap-1.5">
                  <span class="h-2 w-2 rounded-full bg-gh-done-emphasis"></span>
                  <span>AI: <strong class="font-mono text-gh-fg">{attributionSummary.aiLines}</strong></span>
                </span>
                <span class="inline-flex items-center gap-1.5">
                  <span class="h-2 w-2 rounded-full bg-gh-attention-emphasis"></span>
                  <span>Mixed: <strong class="font-mono text-gh-fg">{attributionSummary.mixedLines}</strong></span>
                </span>
                <span class="inline-flex items-center gap-1.5">
                  <span class="h-2 w-2 rounded-full bg-gh-success-emphasis"></span>
                  <span>Human: <strong class="font-mono text-gh-fg">{attributionSummary.humanLines}</strong></span>
                </span>
              </div>
            </section>
          {/if}

          <DiffViewer
            jjChangeId={activeChange.jj_change_id}
            revisionId={activeRevisionId}
            files={diffData?.files ?? []}
            {comments}
            {agentRuns}
            diagnostics={activeDiagnostics}
            {submittingComment}
            onCreateComment={handleCreateComment}
            onResolveComment={handleResolveComment}
            onApplySuggestion={handleApplySuggestion}
          />
        {/if}
      {/if}
    {/if}
  </main>
</div>

<style>
  .dag-row {
    display: flex;
    align-items: stretch;
    gap: 8px;
  }

  .dag-track {
    position: relative;
    display: flex;
    width: 18px;
    flex-shrink: 0;
    flex-direction: column;
    align-items: center;
  }

  .dag-line-top {
    width: 2px;
    height: 12px;
    background-color: var(--border-default);
  }

  .dag-line {
    width: 2px;
    flex: 1;
    min-height: 12px;
    background-color: var(--border-default);
  }

  .dag-trunk-row .dag-dot {
    margin-top: 5px;
  }

  .dag-dot {
    width: 11px;
    height: 11px;
    border-radius: 9999px;
    border: 2px solid var(--canvas-default);
    flex-shrink: 0;
    z-index: 1;
  }

  .dag-dot-active {
    box-shadow: 0 0 0 2px var(--accent-emphasis);
  }

  .node-trunk {
    background-color: var(--fg-muted);
  }

  .node-success {
    background-color: var(--success-emphasis);
  }

  .node-danger {
    background-color: var(--danger-emphasis);
  }

  .node-attention {
    background-color: var(--attention-emphasis);
  }

  .node-done {
    background-color: var(--done-emphasis);
  }

  .node-accent {
    background-color: var(--accent-emphasis);
  }

  .attr-bar {
    border: 1px solid var(--border-muted);
  }

  .attr-seg-ai {
    background-color: var(--done-emphasis);
  }

  .attr-seg-mixed {
    background-color: var(--attention-emphasis);
  }

  .attr-seg-human {
    background-color: var(--success-emphasis);
  }
</style>
