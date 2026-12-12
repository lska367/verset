<script lang="ts">
  import type {
    AgentIdentity,
    CapabilityToken,
    Intent,
    IntentStatus,
    PlanDecisionValue
  } from '../types';
  import * as api from '../api';
  import { formatUTC, parseAcceptanceCriteria, parseStructuredPlan, shortID, statusBadgeClasses } from '../format';

  interface Props {
    owner: string;
    repo: string;
    intents: Intent[];
    agents: AgentIdentity[];
    tokens: CapabilityToken[];
    onRefreshIntents: () => Promise<void>;
    onRefreshTokens: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    intents,
    agents,
    tokens,
    onRefreshIntents,
    onRefreshTokens,
    onNotify
  }: Props = $props();

  let statusFilter = $state<IntentStatus | ''>('');
  let selectedIntentId = $state('');

  // New Intent form
  let showCreateForm = $state(false);
  let newTitle = $state('');
  let newSpec = $state('');
  let newCriteriaText = $state('');
  let newAgentId = $state('');
  let creatingIntent = $state(false);

  // Manual Propose Plan drawer (helpful for testing/human-in-the-loop planning)
  let showProposePlan = $state(false);
  let planSummary = $state('');
  let planStepTitle = $state('');
  let planStepRationale = $state('');
  let planStepFiles = $state('');
  let planGlobsText = $state('');
  let planCommandsText = $state('go test ./...');
  let proposingPlan = $state(false);

  // HITL-1 Plan Gate decision form
  let decisionComment = $state('');
  let grantTokenUnlock = $state(true);
  let approvedGlobsText = $state('');
  let tokenIdToUnlock = $state('');
  let submittingDecision = $state(false);

  const filteredIntents = $derived(
    statusFilter ? intents.filter((i) => i.status === statusFilter) : intents
  );

  const activeIntent = $derived<Intent | null>(
    filteredIntents.find((i) => i.id === selectedIntentId) ?? filteredIntents[0] ?? null
  );

  const activePlan = $derived(activeIntent ? parseStructuredPlan(activeIntent) : null);
  const activeCriteria = $derived(activeIntent ? parseAcceptanceCriteria(activeIntent) : []);

  const intentTokens = $derived(
    activeIntent ? tokens.filter((t) => !t.revoked_at && t.intent_id === activeIntent.id) : []
  );

  $effect(() => {
    if (activeIntent && activePlan) {
      const globs = activePlan.target_path_globs ?? [];
      approvedGlobsText = globs.join('\n');
      tokenIdToUnlock = intentTokens[0]?.id ?? '';
    }
  });

  async function handleCreateIntent(e: SubmitEvent) {
    e.preventDefault();
    if (!newTitle.trim()) return;
    creatingIntent = true;
    try {
      const criteria = newCriteriaText
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean);
      const created = await api.createIntent(owner, repo, {
        title: newTitle.trim(),
        spec_markdown: newSpec.trim(),
        acceptance_criteria: criteria.length > 0 ? criteria : undefined,
        assigned_agent_id: newAgentId || null
      });
      newTitle = '';
      newSpec = '';
      newCriteriaText = '';
      showCreateForm = false;
      await onRefreshIntents();
      selectedIntentId = created.id;
      onNotify('success', `Created Intent #${created.sequence_no}: ${created.title}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create intent');
    } finally {
      creatingIntent = false;
    }
  }

  async function handleProposePlan(e: SubmitEvent) {
    e.preventDefault();
    if (!activeIntent || !planSummary.trim()) return;
    proposingPlan = true;
    try {
      const files = planStepFiles
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const globs = planGlobsText
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const commands = planCommandsText
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean);

      await api.proposeIntentPlan(owner, repo, activeIntent.id, {
        summary: planSummary.trim(),
        planned_changes: [
          {
            order: 1,
            title: planStepTitle.trim() || 'Implement planned changes',
            rationale: planStepRationale.trim() || planSummary.trim(),
            files: files.length > 0 ? files : ['**']
          }
        ],
        target_path_globs: globs.length > 0 ? globs : files.length > 0 ? files : ['**'],
        test_strategy: {
          commands: commands.length > 0 ? commands : ['go test ./...']
        }
      });
      showProposePlan = false;
      await onRefreshIntents();
      onNotify('success', `Plan proposed for Intent #${activeIntent.sequence_no}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to propose plan');
    } finally {
      proposingPlan = false;
    }
  }

  async function submitPlanDecision(decision: PlanDecisionValue) {
    if (!activeIntent) return;
    submittingDecision = true;
    try {
      const globs = approvedGlobsText
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      await api.decideIntentPlan(owner, repo, activeIntent.id, {
        decision,
        plan_version: activeIntent.plan_version,
        comment: decisionComment.trim() || undefined,
        approved_path_globs: decision === 'approve' && globs.length > 0 ? globs : undefined,
        grant_token_unlock: decision === 'approve' ? grantTokenUnlock : false,
        token_id_to_unlock: decision === 'approve' && grantTokenUnlock && tokenIdToUnlock ? tokenIdToUnlock : undefined
      });
      decisionComment = '';
      await Promise.all([onRefreshIntents(), onRefreshTokens()]);
      onNotify('success', `HITL-1 decision "${decision}" recorded for Intent #${activeIntent.sequence_no}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'HITL-1 Plan decision failed');
    } finally {
      submittingDecision = false;
    }
  }
</script>

<div class="grid grid-cols-1 gap-4 lg:grid-cols-12" data-testid="intents-workbench">
  <!-- Left List + New Intent Trigger -->
  <aside class="space-y-4 lg:col-span-4 xl:col-span-3">
    <section class="rounded-lg border border-slate-200 bg-white p-3 dark:border-slate-800 dark:bg-slate-900">
      <div class="flex items-center justify-between gap-2">
        <h2 class="text-sm font-semibold text-slate-900 dark:text-white">Intents</h2>
        <div class="flex items-center gap-1.5">
          <select
            bind:value={statusFilter}
            data-testid="intent-status-filter"
            aria-label="Filter intents by status"
            class="rounded border border-slate-300 bg-white px-2 py-1 text-xs dark:border-slate-700 dark:bg-slate-950"
          >
            <option value="">All</option>
            <option value="draft">draft</option>
            <option value="plan_pending">plan_pending</option>
            <option value="plan_approved">plan_approved</option>
            <option value="in_progress">in_progress</option>
            <option value="completed">completed</option>
            <option value="abandoned">abandoned</option>
          </select>
          <button
            type="button"
            data-testid="toggle-create-intent-btn"
            onclick={() => (showCreateForm = !showCreateForm)}
            class="rounded bg-sky-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-sky-500"
          >
            {showCreateForm ? 'Close' : '+ New'}
          </button>
        </div>
      </div>

      {#if showCreateForm}
        <form onsubmit={handleCreateIntent} class="mt-3 space-y-2 rounded-md border border-slate-200 bg-slate-50 p-2.5 dark:border-slate-800 dark:bg-slate-950" data-testid="create-intent-form">
          <input
            type="text"
            required
            bind:value={newTitle}
            data-testid="create-intent-title"
            placeholder="Intent title (e.g. Harden auth token TTL)"
            class="w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-900"
          />
          <textarea
            rows="3"
            bind:value={newSpec}
            data-testid="create-intent-spec"
            placeholder="Spec markdown..."
            class="w-full rounded border border-slate-300 bg-white p-2 text-xs dark:border-slate-700 dark:bg-slate-900"
          ></textarea>
          <textarea
            rows="2"
            bind:value={newCriteriaText}
            data-testid="create-intent-criteria"
            placeholder="Acceptance criteria (one per line)..."
            class="w-full rounded border border-slate-300 bg-white p-2 text-xs dark:border-slate-700 dark:bg-slate-900"
          ></textarea>
          <select
            bind:value={newAgentId}
            data-testid="create-intent-agent"
            aria-label="Assigned agent"
            class="w-full rounded border border-slate-300 bg-white px-2 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-900"
          >
            <option value="">Unassigned / Local Human</option>
            {#each agents as ag (ag.id)}
              <option value={ag.id}>{ag.slug} ({ag.agent_kind})</option>
            {/each}
          </select>
          <button
            type="submit"
            disabled={creatingIntent || !newTitle.trim()}
            data-testid="create-intent-submit"
            class="w-full rounded bg-sky-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
          >
            {creatingIntent ? 'Creating...' : 'Create Intent'}
          </button>
        </form>
      {/if}

      <div class="mt-2.5 space-y-2" data-testid="intent-list">
        {#if filteredIntents.length === 0}
          <div class="rounded-md border border-dashed border-slate-300 p-4 text-center text-xs text-slate-500 dark:border-slate-700">
            No Intents matching filter in {owner}/{repo}.
          </div>
        {:else}
          {#each filteredIntents as item (item.id)}
            {@const isSelected = activeIntent?.id === item.id}
            <button
              type="button"
              data-testid="intent-item-{item.id}"
              onclick={() => (selectedIntentId = item.id)}
              class="w-full rounded-md border p-2.5 text-left transition-colors {isSelected
                ? 'border-sky-500 bg-sky-500/10'
                : 'border-slate-200 bg-slate-50/70 hover:bg-slate-100 dark:border-slate-800 dark:bg-slate-950/60 dark:hover:bg-slate-800/70'}"
            >
              <div class="flex items-center justify-between gap-1.5">
                <span class="font-mono text-[11px] text-slate-500">#{item.sequence_no} · v{item.plan_version}</span>
                <span class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(item.status)}">
                  {item.status}
                </span>
              </div>
              <div class="mt-1 truncate text-xs font-semibold text-slate-900 dark:text-slate-100">{item.title}</div>
              <div class="mt-1 flex flex-wrap gap-1 text-[10px]">
                <span class="rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-slate-700 dark:bg-slate-800 dark:text-slate-300">
                  {item.origin_kind}
                </span>
                {#if item.is_tainted}
                  <span class="rounded border border-amber-500/40 bg-amber-500/15 px-1.5 py-0.5 font-semibold text-amber-700 dark:text-amber-300">
                    untrusted_external
                  </span>
                {/if}
              </div>
            </button>
          {/each}
        {/if}
      </div>
    </section>
  </aside>

  <!-- Right Pane: Spec, Structured Plan & HITL-1 Plan Gate -->
  <main class="space-y-4 lg:col-span-8 xl:col-span-9">
    {#if !activeIntent}
      <div class="rounded-lg border border-dashed border-slate-300 bg-white p-10 text-center text-sm text-slate-500 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-400">
        Create or select an Intent to review its specification, structured change plan, and HITL-1 Plan Gate approval.
      </div>
    {:else}
      <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="intent-detail">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div>
            <div class="flex flex-wrap items-center gap-2">
              <span class="font-mono text-xs text-slate-500">Intent #{activeIntent.sequence_no}</span>
              <h2 class="text-base font-semibold text-slate-900 dark:text-white">{activeIntent.title}</h2>
              <span data-testid="intent-status-badge" class="rounded border px-2 py-0.5 text-xs font-semibold uppercase {statusBadgeClasses(activeIntent.status)}">
                {activeIntent.status}
              </span>
              {#if activeIntent.is_tainted}
                <span class="rounded border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-xs font-semibold text-amber-700 dark:text-amber-300">
                  untrusted_external (Tainted)
                </span>
              {/if}
            </div>
            <div class="mt-1 flex flex-wrap gap-3 font-mono text-[11px] text-slate-500">
              <span>id:{activeIntent.id}</span>
              <span>plan_version:{activeIntent.plan_version}</span>
              {#if activeIntent.plan_digest_sha256}
                <span>digest:{shortID(activeIntent.plan_digest_sha256, 12)}</span>
              {/if}
              <span>updated:{formatUTC(activeIntent.updated_at)}</span>
            </div>
          </div>

          {#if activeIntent.status === 'draft' || activeIntent.status === 'plan_pending'}
            <button
              type="button"
              data-testid="toggle-propose-plan-btn"
              onclick={() => (showProposePlan = !showProposePlan)}
              class="rounded-md border border-slate-300 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-200 dark:hover:bg-slate-800"
            >
              {showProposePlan ? 'Hide Plan Editor' : 'Propose / Revise Plan'}
            </button>
          {/if}
        </div>

        <!-- Spec Markdown -->
        <div class="mt-4 rounded-md border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-950">
          <div class="text-[11px] font-semibold uppercase tracking-wider text-slate-400">Spec Markdown</div>
          <pre class="mt-1.5 whitespace-pre-wrap font-sans text-xs leading-relaxed text-slate-800 dark:text-slate-200">{activeIntent.spec_markdown || '(empty spec)'}</pre>
          {#if activeCriteria.length > 0}
            <div class="mt-3 border-t border-slate-200 pt-2 dark:border-slate-800">
              <div class="text-[11px] font-semibold uppercase tracking-wider text-slate-400">Acceptance Criteria</div>
              <ul class="mt-1 list-disc space-y-0.5 pl-5 text-xs text-slate-700 dark:text-slate-300">
                {#each activeCriteria as criterion (criterion)}
                  <li>{criterion}</li>
                {/each}
              </ul>
            </div>
          {/if}
        </div>

        {#if showProposePlan}
          <form onsubmit={handleProposePlan} class="mt-4 space-y-2.5 rounded-md border border-sky-500/40 bg-sky-500/5 p-3" data-testid="propose-plan-form">
            <div class="text-xs font-semibold text-slate-900 dark:text-white">Propose Structured Plan (→ plan_pending)</div>
            <textarea
              rows="2"
              required
              bind:value={planSummary}
              data-testid="propose-plan-summary"
              placeholder="Plan summary (min 10 chars)..."
              class="w-full rounded border border-slate-300 bg-white p-2 text-xs dark:border-slate-700 dark:bg-slate-950"
            ></textarea>
            <div class="grid grid-cols-1 gap-2 md:grid-cols-2">
              <input
                type="text"
                bind:value={planStepTitle}
                placeholder="Step #1 title"
                class="rounded border border-slate-300 bg-white px-2.5 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950"
              />
              <input
                type="text"
                bind:value={planStepFiles}
                placeholder="Step #1 files (comma-separated, e.g. internal/auth/token.go)"
                class="rounded border border-slate-300 bg-white px-2.5 py-1.5 font-mono text-xs dark:border-slate-700 dark:bg-slate-950"
              />
            </div>
            <input
              type="text"
              bind:value={planStepRationale}
              placeholder="Step #1 rationale"
              class="w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950"
            />
            <div class="grid grid-cols-1 gap-2 md:grid-cols-2">
              <textarea
                rows="2"
                bind:value={planGlobsText}
                placeholder="Requested target_path_globs (e.g. internal/auth/**)"
                class="rounded border border-slate-300 bg-white p-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-950"
              ></textarea>
              <textarea
                rows="2"
                bind:value={planCommandsText}
                placeholder="Verification commands (one per line)"
                class="rounded border border-slate-300 bg-white p-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-950"
              ></textarea>
            </div>
            <button
              type="submit"
              disabled={proposingPlan}
              data-testid="propose-plan-submit"
              class="rounded bg-sky-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
            >
              {proposingPlan ? 'Submitting Plan...' : 'Submit Plan for HITL-1'}
            </button>
          </form>
        {/if}
      </section>

      <!-- Structured Plan View -->
      {#if activePlan && (activeIntent.plan_version > 0 || activePlan.summary || (activePlan.planned_changes?.length ?? 0) > 0)}
        <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="structured-plan-view">
          <h3 class="text-sm font-semibold text-slate-900 dark:text-white">
            Structured Implementation Plan (v{activeIntent.plan_version})
          </h3>
          {#if activePlan.summary}
            <p class="mt-2 whitespace-pre-wrap text-xs text-slate-700 dark:text-slate-300">{activePlan.summary}</p>
          {/if}

          {#if activePlan.planned_changes && activePlan.planned_changes.length > 0}
            <div class="mt-3 space-y-2">
              {#each activePlan.planned_changes as step (step.order)}
                <div class="rounded-md border border-slate-200 bg-slate-50/70 p-3 text-xs dark:border-slate-800 dark:bg-slate-950/70">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="rounded bg-sky-600/15 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-sky-700 dark:text-sky-300">
                      Step {step.order}
                    </span>
                    <span class="font-semibold text-slate-900 dark:text-white">{step.title}</span>
                    {#if step.depends_on_orders && step.depends_on_orders.length > 0}
                      <span class="font-mono text-[11px] text-slate-400">
                        depends_on: {step.depends_on_orders.join(', ')}
                      </span>
                    {/if}
                  </div>
                  <p class="mt-1 text-slate-600 dark:text-slate-300">{step.rationale}</p>
                  <div class="mt-1.5 flex flex-wrap gap-1.5">
                    {#each step.files ?? [] as f (f)}
                      <code class="rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-[11px] text-slate-800 dark:bg-slate-800 dark:text-slate-200">{f}</code>
                    {/each}
                  </div>
                </div>
              {/each}
            </div>
          {/if}

          <div class="mt-3 grid grid-cols-1 gap-3 md:grid-cols-2">
            <div class="rounded-md border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-950">
              <div class="text-[11px] font-semibold uppercase tracking-wider text-slate-400">Requested Target Path Globs</div>
              <div class="mt-1.5 flex flex-wrap gap-1.5">
                {#if (activePlan.target_path_globs?.length ?? 0) === 0}
                  <span class="text-xs text-slate-400">None specified</span>
                {:else}
                  {#each activePlan.target_path_globs ?? [] as g (g)}
                    <code class="rounded border border-sky-500/30 bg-sky-500/10 px-1.5 py-0.5 font-mono text-[11px] text-sky-700 dark:text-sky-300">{g}</code>
                  {/each}
                {/if}
              </div>
            </div>
            <div class="rounded-md border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-950">
              <div class="text-[11px] font-semibold uppercase tracking-wider text-slate-400">Test Strategy Commands</div>
              <div class="mt-1.5 space-y-1 font-mono text-[11px] text-slate-700 dark:text-slate-300">
                {#if (activePlan.test_strategy?.commands?.length ?? 0) === 0}
                  <span class="font-sans text-xs text-slate-400">None specified</span>
                {:else}
                  {#each activePlan.test_strategy?.commands ?? [] as cmd (cmd)}
                    <div>$ {cmd}</div>
                  {/each}
                {/if}
              </div>
            </div>
          </div>
        </section>
      {/if}

      <!-- HITL-1 Human-Only Plan Gate Decision Panel -->
      <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="plan-gate-panel">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="text-sm font-semibold text-slate-900 dark:text-white">HITL-1 Plan Gate (Human-Only)</h3>
          <span class="text-xs text-slate-500">
            Requires status <code class="font-mono">plan_pending</code> (current: <code class="font-mono">{activeIntent.status}</code>)
          </span>
        </div>

        <div class="mt-3 space-y-3">
          <textarea
            rows="2"
            bind:value={decisionComment}
            data-testid="plan-decision-comment"
            placeholder="Approval note or revision feedback for the agent..."
            class="w-full rounded-md border border-slate-300 bg-white p-2.5 text-xs text-slate-900 focus:border-sky-500 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
          ></textarea>

          <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
            <div>
              <label class="flex items-center gap-2 text-xs font-medium text-slate-800 dark:text-slate-200">
                <input
                  type="checkbox"
                  bind:checked={grantTokenUnlock}
                  data-testid="plan-grant-unlock-checkbox"
                  class="rounded border-slate-300 text-sky-600 focus:ring-sky-500"
                />
                <span>grant_token_unlock (unlock write:changes on bound vsc_ token)</span>
              </label>

              {#if grantTokenUnlock}
                <div class="mt-2">
                  <label for="token-unlock-select" class="block text-[11px] text-slate-500">Optional token_id_to_unlock</label>
                  <select
                    id="token-unlock-select"
                    bind:value={tokenIdToUnlock}
                    data-testid="plan-unlock-token-select"
                    class="mt-1 w-full rounded-md border border-slate-300 bg-white px-2 py-1.5 font-mono text-xs dark:border-slate-700 dark:bg-slate-950"
                  >
                    <option value="">Auto-resolve bound intent tokens</option>
                    {#each intentTokens as tok (tok.id)}
                      <option value={tok.id}>{tok.token_hint} ({tok.taint_state})</option>
                    {/each}
                  </select>
                </div>
              {/if}
            </div>

            <div>
              <label for="plan-approved-globs" class="block text-[11px] font-medium text-slate-600 dark:text-slate-400">
                approved_path_globs (comma or newline separated)
              </label>
              <textarea
                id="plan-approved-globs"
                rows="3"
                bind:value={approvedGlobsText}
                data-testid="plan-approved-globs"
                placeholder="internal/auth/**&#10;internal/mcp/*_test.go"
                class="mt-1 w-full rounded-md border border-slate-300 bg-white p-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-950"
              ></textarea>
            </div>
          </div>

          <div class="flex flex-wrap items-center gap-2 pt-1">
            <button
              type="button"
              data-testid="plan-approve-btn"
              disabled={submittingDecision || activeIntent.status !== 'plan_pending'}
              onclick={() => submitPlanDecision('approve')}
              class="rounded-md bg-emerald-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-emerald-500 disabled:opacity-50"
            >
              Approve Plan
            </button>
            <button
              type="button"
              data-testid="plan-revision-btn"
              disabled={submittingDecision || activeIntent.status !== 'plan_pending'}
              onclick={() => submitPlanDecision('request_revision')}
              class="rounded-md bg-amber-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-amber-500 disabled:opacity-50"
            >
              Request Revision
            </button>
            <button
              type="button"
              data-testid="plan-abandon-btn"
              disabled={submittingDecision || activeIntent.status !== 'plan_pending'}
              onclick={() => submitPlanDecision('abandon')}
              class="rounded-md bg-rose-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-rose-500 disabled:opacity-50"
            >
              Abandon
            </button>
          </div>
        </div>
      </section>
    {/if}
  </main>
</div>
