<script lang="ts">
  import type { BestOfNCandidate, CompareStacksResponse } from '../types';
  import * as api from '../api';
  import {
    formatDurationMs,
    formatTokens,
    formatUSD,
    statusBadgeClasses
  } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    owner: string;
    repo: string;
    intentId: string;
    open: boolean;
    onClose: () => void;
    onSelectWinner?: (stackId: string) => Promise<void> | void;
    onJumpToStack?: (stackId: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    intentId,
    open,
    onClose,
    onSelectWinner,
    onJumpToStack,
    onNotify
  }: Props = $props();

  let data = $state<CompareStacksResponse | null>(null);
  let loading = $state(false);
  let loadError = $state<string | null>(null);
  let selectingStackId = $state<string | null>(null);

  async function loadComparison(o = owner, r = repo, iid = intentId) {
    if (!o || !r || !iid) return;
    loading = true;
    loadError = null;
    try {
      data = await api.compareIntentStacks(o, r, iid);
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to compare candidate stacks';
      loadError = msg;
      onNotify('error', msg);
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    if (!open || !owner || !repo || !intentId) return;
    void loadComparison(owner, repo, intentId);
  });

  function handleWindowKeydown(e: KeyboardEvent) {
    if (open && e.key === 'Escape') {
      e.preventDefault();
      onClose();
    }
  }

  const candidates = $derived<BestOfNCandidate[]>(data?.candidates ?? []);

  // Best-in-row highlights (only highlight when >= 2 candidates or clear win)
  const bestVerifyIds = $derived.by(() => {
    const passed = candidates.filter((c) => c.verify_status === 'passed');
    if (passed.length === 0) return new Set<string>();
    const maxPassed = Math.max(...passed.map((c) => c.tests_passed));
    return new Set(
      passed
        .filter((c) => c.tests_failed === 0 && c.tests_passed === maxPassed)
        .map((c) => c.stack.id)
    );
  });

  const bestCoverageIds = $derived.by(() => {
    const withCov = candidates.filter(
      (c) => c.coverage_line_rate !== undefined && c.coverage_line_rate !== null
    );
    if (withCov.length === 0) return new Set<string>();
    const best = Math.max(...withCov.map((c) => c.coverage_line_rate ?? -1));
    return new Set(withCov.filter((c) => (c.coverage_line_rate ?? -1) === best).map((c) => c.stack.id));
  });

  const bestSarifIds = $derived.by(() => {
    if (candidates.length === 0) return new Set<string>();
    const minErr = Math.min(...candidates.map((c) => c.sarif_errors));
    const tiedErr = candidates.filter((c) => c.sarif_errors === minErr);
    const minWarn = Math.min(...tiedErr.map((c) => c.sarif_warnings));
    return new Set(tiedErr.filter((c) => c.sarif_warnings === minWarn).map((c) => c.stack.id));
  });

  const bestDsseIds = $derived.by(
    () => new Set(candidates.filter((c) => c.dsse_verified).map((c) => c.stack.id))
  );

  const bestDiffIds = $derived.by(() => {
    const clean = candidates.filter((c) => !c.has_conflicts);
    if (clean.length === 0) return new Set<string>();
    const withChanges = clean.filter((c) => c.total_additions + c.total_deletions > 0);
    const pool = withChanges.length > 0 ? withChanges : clean;
    const minChurn = Math.min(...pool.map((c) => c.total_additions + c.total_deletions));
    return new Set(
      pool.filter((c) => c.total_additions + c.total_deletions === minChurn).map((c) => c.stack.id)
    );
  });

  const bestReviewIds = $derived.by(() => {
    const cleanRev = candidates.filter(
      (c) => c.reviews_changes_requested === 0 && c.reviews_approved > 0
    );
    if (cleanRev.length === 0) return new Set<string>();
    const maxApp = Math.max(...cleanRev.map((c) => c.reviews_approved));
    return new Set(cleanRev.filter((c) => c.reviews_approved === maxApp).map((c) => c.stack.id));
  });

  const bestTaintIds = $derived.by(
    () => new Set(candidates.filter((c) => !c.tainted).map((c) => c.stack.id))
  );

  const bestCostIds = $derived.by(() => {
    const withCost = candidates.filter((c) => c.total_cost_usd > 0 || c.total_tokens > 0);
    if (withCost.length === 0) return new Set<string>();
    const minCost = Math.min(...withCost.map((c) => c.total_cost_usd));
    const tiedCost = withCost.filter((c) => c.total_cost_usd === minCost);
    const minTok = Math.min(...tiedCost.map((c) => c.total_tokens));
    return new Set(tiedCost.filter((c) => c.total_tokens === minTok).map((c) => c.stack.id));
  });

  function isWinner(c: BestOfNCandidate): boolean {
    return Boolean(c.stack.is_selected) || c.stack.rank === 1;
  }

  async function handleSelectWinner(c: BestOfNCandidate) {
    selectingStackId = c.stack.id;
    try {
      await api.selectBestOfNStack(owner, repo, c.stack.id, {
        intent_id: intentId,
        rank: 1
      });
      await loadComparison();
      await onSelectWinner?.(c.stack.id);
      onNotify('success', `Selected Stack #${c.stack.sequence_no} "${c.stack.title}" as Best-of-N Winner #1`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to select winner stack');
    } finally {
      selectingStackId = null;
    }
  }

  function handleInspectDiff(stackId: string) {
    onJumpToStack?.(stackId);
    onClose();
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if open}
  <div class="gh-modal-backdrop" data-testid="best-of-n-compare-modal">
    <button
      type="button"
      aria-label="Close Best-of-N comparison modal"
      onclick={onClose}
      class="fixed inset-0 cursor-default bg-transparent"
    ></button>

    <div
      role="dialog"
      aria-modal="true"
      aria-label="Best-of-N Stack Comparison Matrix"
      class="gh-modal bon-modal-wide relative z-10"
    >
      <!-- Modal Header -->
      <div class="gh-card-header flex-wrap gap-3 px-5 py-3">
        <div class="flex min-w-0 items-center gap-2.5">
          <div class="bon-icon-badge">
            <Icons name="compare" size={16} />
          </div>
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <h2 class="text-sm font-semibold text-gh-fg">Best-of-N Candidate Comparison Matrix</h2>
              <span class="gh-counter">{candidates.length}</span>
              {#if data?.intent}
                <span class="gh-label border uppercase {statusBadgeClasses(data.intent.status)}">
                  {data.intent.status}
                </span>
              {/if}
            </div>
            {#if data?.intent}
              <p class="truncate text-xs font-normal text-gh-muted">
                <span class="font-mono">Intent #{data.intent.sequence_no}</span> · {data.intent.title}
              </p>
            {:else}
              <p class="text-xs font-normal text-gh-muted">{owner}/{repo}</p>
            {/if}
          </div>
        </div>

        <div class="flex items-center gap-2">
          <button
            type="button"
            disabled={loading}
            onclick={() => void loadComparison()}
            class="gh-btn py-1 text-[11px]"
          >
            <Icons name="sync" size={12} />
            <span>{loading ? 'Refreshing…' : 'Refresh'}</span>
          </button>
          <button
            type="button"
            onclick={onClose}
            aria-label="Close modal"
            class="gh-btn-ghost"
            data-testid="bon-close-btn"
          >
            <Icons name="x" size={15} />
          </button>
        </div>
      </div>

      <!-- Modal Body -->
      <div class="bon-body">
        {#if loading && !data}
          <div class="p-12 text-center text-xs text-gh-muted">
            Comparing verification evidence, coverage, SARIF diagnostics, DSSE attestations, and GenAI telemetry…
          </div>
        {:else if loadError && !data}
          <div class="p-10 text-center text-xs">
            <p class="font-semibold text-gh-danger">{loadError}</p>
            <button type="button" onclick={() => void loadComparison()} class="gh-btn mt-3">Retry</button>
          </div>
        {:else if candidates.length === 0}
          <div class="p-12 text-center text-xs text-gh-muted">
            No candidate Change Stacks are linked to this Intent yet.
          </div>
        {:else}
          <div class="bon-legend">
            <span class="inline-flex items-center gap-1.5 text-[11px] text-gh-muted">
              <span class="bon-legend-dot"></span>
              <span>Green highlighted cells indicate the best-in-row metric across competing candidates.</span>
            </span>
            <span class="font-mono text-[11px] text-gh-muted">
              Press <kbd class="gh-kbd">Esc</kbd> to close
            </span>
          </div>

          <div class="bon-table-scroll">
            <table class="bon-matrix" data-testid="bon-matrix-table">
              <thead>
                <tr>
                  <th class="bon-metric-col">Evaluation Dimension</th>
                  {#each candidates as c (c.stack.id)}
                    {@const winner = isWinner(c)}
                    <th class="bon-cand-col {winner ? 'bon-cand-winner-head' : ''}" data-testid="bon-col-{c.stack.id}">
                      <div class="space-y-1.5 text-left">
                        <div class="flex flex-wrap items-center gap-1.5">
                          {#if winner}
                            <span class="gh-pill gh-pill-done" data-testid="bon-winner-badge">
                              <Icons name="award" size={11} />
                              <span>Winner #1</span>
                            </span>
                          {:else if c.stack.rank}
                            <span class="gh-pill font-mono">Rank #{c.stack.rank}</span>
                          {/if}
                          <span class="gh-label border uppercase {statusBadgeClasses(c.stack.status)}">
                            {c.stack.status}
                          </span>
                        </div>
                        <div class="text-xs font-semibold text-gh-fg">
                          <span class="font-mono text-gh-muted">#{c.stack.sequence_no}</span>
                          {c.stack.title}
                        </div>
                        <div class="flex flex-wrap gap-1">
                          {#if c.agent_models && c.agent_models.length > 0}
                            {#each c.agent_models as model (model)}
                              <span class="rounded border border-gh-border bg-gh-canvas px-1.5 py-0.5 font-mono text-[10px] font-normal text-gh-muted">
                                {model}
                              </span>
                            {/each}
                          {:else}
                            <span class="font-mono text-[10px] font-normal text-gh-muted">No model telemetry</span>
                          {/if}
                        </div>
                      </div>
                    </th>
                  {/each}
                </tr>
              </thead>

              <tbody>
                <!-- Row 1: Verification Status & Tests -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="check-circle" size={13} class="text-gh-muted" />
                      <span>Verification &amp; Tests</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestVerifyIds.has(c.stack.id)}
                    {@const vStatus = c.verify_status || 'none'}
                    <td class={isBest ? 'bon-best' : ''}>
                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="gh-label border uppercase {statusBadgeClasses(vStatus)}">
                          {vStatus}
                        </span>
                        {#if isBest}
                          <Icons name="check" size={12} class="text-gh-success" />
                        {/if}
                      </div>
                      <div class="mt-1 font-mono text-[11px] text-gh-fg">
                        <span class="text-gh-success">{c.tests_passed} passed</span>
                        <span class="text-gh-muted"> / </span>
                        <span class={c.tests_failed > 0 ? 'font-semibold text-gh-danger' : 'text-gh-muted'}>
                          {c.tests_failed} failed
                        </span>
                      </div>
                    </td>
                  {/each}
                </tr>

                <!-- Row 2: Code Coverage -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="activity" size={13} class="text-gh-muted" />
                      <span>Code Coverage</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestCoverageIds.has(c.stack.id)}
                    <td class={isBest ? 'bon-best' : ''}>
                      {#if c.coverage_line_rate !== undefined && c.coverage_line_rate !== null}
                        <div class="flex items-center justify-between gap-2 font-mono text-xs font-semibold text-gh-fg">
                          <span>{c.coverage_line_rate.toFixed(1)}%</span>
                          {#if c.coverage_delta !== undefined && c.coverage_delta !== null}
                            <span
                              class="text-[11px] {c.coverage_delta >= 0 ? 'text-gh-success' : 'text-gh-danger'}"
                            >
                              {c.coverage_delta >= 0 ? '+' : ''}{c.coverage_delta.toFixed(1)}%
                            </span>
                          {/if}
                        </div>
                        <div class="gh-progress mt-1.5">
                          <div
                            class="gh-progress-bar {c.coverage_line_rate >= 80
                              ? 'bon-bar-success'
                              : c.coverage_line_rate >= 50
                                ? 'bon-bar-attention'
                                : 'bon-bar-danger'}"
                            style="width: {Math.max(0, Math.min(100, c.coverage_line_rate))}%"
                          ></div>
                        </div>
                      {:else}
                        <span class="font-mono text-[11px] text-gh-muted">—</span>
                      {/if}
                    </td>
                  {/each}
                </tr>

                <!-- Row 3: SARIF Security / Lint -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="alert" size={13} class="text-gh-muted" />
                      <span>SARIF Security / Lint</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestSarifIds.has(c.stack.id)}
                    <td class={isBest ? 'bon-best' : ''}>
                      <div class="flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
                        <span class="gh-pill {c.sarif_errors > 0 ? 'gh-pill-danger' : 'gh-pill-success'}">
                          {c.sarif_errors} err
                        </span>
                        <span class="gh-pill {c.sarif_warnings > 0 ? 'gh-pill-attention' : ''}">
                          {c.sarif_warnings} warn
                        </span>
                      </div>
                    </td>
                  {/each}
                </tr>

                <!-- Row 4: in-toto DSSE Attestation -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="shield-check" size={13} class="text-gh-muted" />
                      <span>in-toto DSSE Attestation</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestDsseIds.has(c.stack.id)}
                    <td class={isBest ? 'bon-best' : ''}>
                      {#if c.dsse_verified}
                        <span class="gh-pill gh-pill-success">
                          <Icons name="shield-check" size={11} />
                          <span>Ed25519 Verified</span>
                        </span>
                      {:else}
                        <span class="gh-pill">Unverified</span>
                      {/if}
                    </td>
                  {/each}
                </tr>

                <!-- Row 5: Diff Footprint -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="file-diff" size={13} class="text-gh-muted" />
                      <span>Diff Footprint</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestDiffIds.has(c.stack.id)}
                    <td class={isBest ? 'bon-best' : ''}>
                      <div class="flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
                        <span class="font-semibold text-gh-fg">
                          {c.change_count} change{c.change_count === 1 ? '' : 's'}
                        </span>
                        <span class="text-gh-success">+{c.total_additions}</span>
                        <span class="text-gh-danger">-{c.total_deletions}</span>
                      </div>
                      <div class="mt-1">
                        {#if c.has_conflicts}
                          <span class="gh-pill gh-pill-danger">CONFLICTED</span>
                        {:else}
                          <span class="gh-pill gh-pill-success">Clean merge tree</span>
                        {/if}
                      </div>
                    </td>
                  {/each}
                </tr>

                <!-- Row 6: HITL-2 Reviews -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="users" size={13} class="text-gh-muted" />
                      <span>HITL-2 Reviews</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestReviewIds.has(c.stack.id)}
                    <td class={isBest ? 'bon-best' : ''}>
                      <div class="flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
                        <span class="gh-pill {c.reviews_approved > 0 ? 'gh-pill-success' : ''}">
                          {c.reviews_approved} approved
                        </span>
                        {#if c.reviews_changes_requested > 0}
                          <span class="gh-pill gh-pill-danger">
                            {c.reviews_changes_requested} changes req
                          </span>
                        {:else}
                          <span class="text-gh-muted">0 blockers</span>
                        {/if}
                      </div>
                    </td>
                  {/each}
                </tr>

                <!-- Row 7: Zero-Trust Taint -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="shield" size={13} class="text-gh-muted" />
                      <span>Zero-Trust Taint</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestTaintIds.has(c.stack.id)}
                    <td class={isBest ? 'bon-best' : ''}>
                      {#if c.tainted}
                        <span class="gh-pill gh-pill-danger">
                          <Icons name="shield-alert" size={11} />
                          <span>TAINTED</span>
                        </span>
                      {:else}
                        <span class="gh-pill gh-pill-success">
                          <Icons name="shield-check" size={11} />
                          <span>CLEAN</span>
                        </span>
                      {/if}
                    </td>
                  {/each}
                </tr>

                <!-- Row 8: GenAI Cost & Efficiency -->
                <tr>
                  <th class="bon-metric-col">
                    <div class="bon-metric-label">
                      <Icons name="dollar" size={13} class="text-gh-muted" />
                      <span>GenAI Cost &amp; Efficiency</span>
                    </div>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const isBest = bestCostIds.has(c.stack.id)}
                    <td class={isBest ? 'bon-best' : ''}>
                      <div class="font-mono text-xs font-semibold text-gh-fg">
                        {formatUSD(c.total_cost_usd)}
                      </div>
                      <div class="mt-0.5 font-mono text-[11px] text-gh-muted">
                        {formatTokens(c.total_tokens)} tok · {formatDurationMs(c.duration_ms)}
                      </div>
                    </td>
                  {/each}
                </tr>

                <!-- Action Row -->
                <tr class="bon-action-row">
                  <th class="bon-metric-col">
                    <span class="text-[11px] font-semibold text-gh-fg">Decision</span>
                  </th>
                  {#each candidates as c (c.stack.id)}
                    {@const winner = isWinner(c)}
                    <td>
                      <div class="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          disabled={selectingStackId !== null}
                          onclick={() => void handleSelectWinner(c)}
                          data-testid="bon-select-winner-{c.stack.id}"
                          class={winner ? 'gh-btn text-gh-done border-gh-done-border' : 'gh-btn-primary'}
                        >
                          <Icons name="award" size={13} />
                          <span>
                            {selectingStackId === c.stack.id
                              ? 'Selecting…'
                              : winner
                                ? 'Selected Winner #1'
                                : 'Select as Winner'}
                          </span>
                        </button>
                        {#if onJumpToStack}
                          <button
                            type="button"
                            onclick={() => handleInspectDiff(c.stack.id)}
                            data-testid="bon-inspect-diff-{c.stack.id}"
                            class="gh-btn"
                          >
                            <Icons name="file-diff" size={13} />
                            <span>Inspect Diff</span>
                          </button>
                        {/if}
                      </div>
                    </td>
                  {/each}
                </tr>
              </tbody>
            </table>
          </div>
        {/if}
      </div>
    </div>
  </div>
{/if}

<style>
  .bon-modal-wide {
    max-width: min(95vw, 1200px);
  }

  .bon-icon-badge {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    flex-shrink: 0;
    border-radius: var(--gh-rounded-md);
    border: 1px solid var(--done-border);
    background-color: var(--done-subtle);
    color: var(--done-fg);
  }

  .bon-body {
    max-height: calc(100vh - 160px);
    overflow-y: auto;
  }

  .bon-legend {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 8px 16px;
    border-bottom: 1px solid var(--border-muted);
    background-color: var(--canvas-subtle);
  }

  .bon-legend-dot {
    display: inline-block;
    width: 10px;
    height: 10px;
    border-radius: 3px;
    border: 1px solid var(--success-border);
    background-color: var(--success-subtle);
  }

  .bon-table-scroll {
    overflow-x: auto;
  }

  .bon-matrix {
    width: 100%;
    border-collapse: separate;
    border-spacing: 0;
    font-size: 12px;
  }

  .bon-matrix th,
  .bon-matrix td {
    padding: 12px 14px;
    border-bottom: 1px solid var(--border-muted);
    border-right: 1px solid var(--border-muted);
    vertical-align: top;
  }

  .bon-matrix tr:last-child th,
  .bon-matrix tr:last-child td {
    border-bottom: 0;
  }

  .bon-matrix th:last-child,
  .bon-matrix td:last-child {
    border-right: 0;
  }

  .bon-metric-col {
    position: sticky;
    left: 0;
    z-index: 2;
    min-width: 196px;
    width: 196px;
    text-align: left;
    font-weight: 600;
    background-color: var(--canvas-subtle);
    color: var(--fg-default);
    border-right: 1px solid var(--border-default) !important;
  }

  .bon-metric-label {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 11.5px;
    font-weight: 600;
    color: var(--fg-default);
  }

  .bon-cand-col {
    min-width: 240px;
    background-color: var(--canvas-subtle);
    border-bottom: 1px solid var(--border-default) !important;
  }

  .bon-cand-winner-head {
    background-color: var(--done-subtle);
  }

  .bon-best {
    background-color: var(--success-subtle);
  }

  .bon-action-row th,
  .bon-action-row td {
    background-color: var(--canvas-subtle);
    border-top: 1px solid var(--border-default);
  }

  .bon-bar-success {
    background-color: var(--success-emphasis);
  }

  .bon-bar-attention {
    background-color: var(--attention-emphasis);
  }

  .bon-bar-danger {
    background-color: var(--danger-emphasis);
  }
</style>
