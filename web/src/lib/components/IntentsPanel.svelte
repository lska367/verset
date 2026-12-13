<script lang="ts">
  import type {
    AgentIdentity,
    CapabilityToken,
    ChangeStack,
    Intent,
    IntentStatus,
    PlanDecisionValue
  } from '../types';
  import * as api from '../api';
  import {
    formatUTC,
    parseAcceptanceCriteria,
    parseStructuredPlan,
    shortID,
    solidStatePillClasses,
    statusBadgeClasses
  } from '../format';
  import { renderMarkdownSafe } from '../markdown';
  import Icons from './Icons.svelte';
  import BestOfNCompareModal from './BestOfNCompareModal.svelte';

  interface PlanStepDraft {
    order: number;
    title: string;
    rationale: string;
    filesText: string;
    dependsOnText: string;
  }

  interface Props {
    owner: string;
    repo: string;
    intents: Intent[];
    agents: AgentIdentity[];
    tokens: CapabilityToken[];
    selectedIntentId?: string;
    onSelectIntent?: (intentId: string) => void;
    onJumpToStack?: (stackId: string) => void;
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
    selectedIntentId = '',
    onSelectIntent,
    onJumpToStack,
    onRefreshIntents,
    onRefreshTokens,
    onNotify
  }: Props = $props();

  let statusFilter = $state<IntentStatus | ''>('');
  let searchQuery = $state('');
  let localSelectedIntentId = $state('');

  // Linked ChangeStacks fetched from GET /intents/{intent_id}
  let linkedStacks = $state<ChangeStack[]>([]);
  let loadingLinkedStacks = $state(false);
  let compareModalOpen = $state(false);

  // New Intent form
  let showCreateForm = $state(false);
  let newTitle = $state('');
  let newSpec = $state('');
  let newCriteriaText = $state('');
  let newAgentId = $state('');
  let creatingIntent = $state(false);

  // Multi-Step Plan Editor
  let showProposePlan = $state(false);
  let planSummary = $state('');
  let planSteps = $state<PlanStepDraft[]>([
    { order: 1, title: '', rationale: '', filesText: '', dependsOnText: '' }
  ]);
  let planGlobsText = $state('');
  let planCommandsText = $state('go test ./...');
  let proposingPlan = $state(false);

  // HITL-1 Plan Gate decision form
  let decisionComment = $state('');
  let grantTokenUnlock = $state(true);
  let approvedGlobsText = $state('');
  let tokenIdToUnlock = $state('');
  let submittingDecision = $state(false);

  $effect(() => {
    if (selectedIntentId) {
      localSelectedIntentId = selectedIntentId;
    }
  });

  const filteredIntents = $derived.by(() => {
    const q = searchQuery.trim().toLowerCase();
    return intents.filter((item) => {
      if (statusFilter && item.status !== statusFilter) return false;
      if (!q) return true;
      return (
        item.title.toLowerCase().includes(q) ||
        (item.spec_markdown || '').toLowerCase().includes(q) ||
        `#${item.sequence_no}`.includes(q) ||
        (item.origin_kind || '').toLowerCase().includes(q)
      );
    });
  });

  const statusCounts = $derived({
    all: intents.length,
    plan_pending: intents.filter((i) => i.status === 'plan_pending').length,
    plan_approved: intents.filter((i) => i.status === 'plan_approved').length,
    in_progress: intents.filter((i) => i.status === 'in_progress').length,
    completed: intents.filter((i) => i.status === 'completed').length
  });

  const activeIntent = $derived<Intent | null>(
    filteredIntents.find((i) => i.id === localSelectedIntentId) ?? filteredIntents[0] ?? null
  );

  const activePlan = $derived(activeIntent ? parseStructuredPlan(activeIntent) : null);
  const activeCriteria = $derived(activeIntent ? parseAcceptanceCriteria(activeIntent) : []);

  const intentTokens = $derived(
    activeIntent ? tokens.filter((t) => !t.revoked_at && t.intent_id === activeIntent.id) : []
  );

  function selectIntent(id: string) {
    localSelectedIntentId = id;
    onSelectIntent?.(id);
  }

  $effect(() => {
    if (activeIntent && activePlan) {
      const globs = activePlan.target_path_globs ?? [];
      approvedGlobsText = globs.join('\n');
      tokenIdToUnlock = intentTokens[0]?.id ?? '';
    }
  });

  async function reloadLinkedStacks(o = owner, r = repo, id = activeIntent?.id) {
    if (!o || !r || !id) {
      linkedStacks = [];
      return;
    }
    loadingLinkedStacks = true;
    try {
      const res = await api.getIntent(o, r, id);
      linkedStacks = Array.isArray(res.stacks) ? res.stacks : [];
    } catch {
      linkedStacks = [];
    } finally {
      loadingLinkedStacks = false;
    }
  }

  // Load linked ChangeStacks via GET /intents/{intent_id}
  $effect(() => {
    const o = owner;
    const r = repo;
    const intent = activeIntent;
    if (!o || !r || !intent) {
      linkedStacks = [];
      compareModalOpen = false;
      return;
    }
    let cancelled = false;
    loadingLinkedStacks = true;
    api
      .getIntent(o, r, intent.id)
      .then((res) => {
        if (!cancelled) {
          linkedStacks = Array.isArray(res.stacks) ? res.stacks : [];
        }
      })
      .catch(() => {
        if (!cancelled) {
          linkedStacks = [];
        }
      })
      .finally(() => {
        if (!cancelled) {
          loadingLinkedStacks = false;
        }
      });
    return () => {
      cancelled = true;
    };
  });

  function openPlanEditorWithExisting() {
    if (activePlan && (activePlan.planned_changes?.length ?? 0) > 0) {
      planSummary = activePlan.summary || '';
      planSteps = (activePlan.planned_changes ?? []).map((st, idx) => ({
        order: st.order || idx + 1,
        title: st.title || '',
        rationale: st.rationale || '',
        filesText: (st.files ?? []).join(', '),
        dependsOnText: (st.depends_on_orders ?? []).join(', ')
      }));
      planGlobsText = (activePlan.target_path_globs ?? []).join('\n');
      planCommandsText = (activePlan.test_strategy?.commands ?? ['go test ./...']).join('\n');
    } else if (planSteps.length === 0) {
      planSteps = [{ order: 1, title: '', rationale: '', filesText: '', dependsOnText: '' }];
    }
    showProposePlan = !showProposePlan;
  }

  function addPlanStep() {
    const nextOrder = planSteps.length > 0 ? Math.max(...planSteps.map((s) => s.order)) + 1 : 1;
    planSteps = [
      ...planSteps,
      {
        order: nextOrder,
        title: '',
        rationale: '',
        filesText: '',
        dependsOnText: nextOrder > 1 ? String(nextOrder - 1) : ''
      }
    ];
  }

  function removePlanStep(idx: number) {
    if (planSteps.length <= 1) return;
    planSteps = planSteps.filter((_, i) => i !== idx).map((s, i) => ({ ...s, order: i + 1 }));
  }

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
      selectIntent(created.id);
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
      const globs = planGlobsText
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const commands = planCommandsText
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean);

      const planned_changes = planSteps.map((step, idx) => {
        const files = step.filesText
          .split(/[,\n]/)
          .map((s) => s.trim())
          .filter(Boolean);
        const deps = step.dependsOnText
          .split(/[,\s]+/)
          .map((s) => Number(s.trim()))
          .filter((n) => Number.isInteger(n) && n > 0);
        return {
          order: Number(step.order) > 0 ? Number(step.order) : idx + 1,
          title: step.title.trim() || `Step ${idx + 1}`,
          rationale: step.rationale.trim() || planSummary.trim(),
          files: files.length > 0 ? files : ['**'],
          depends_on_orders: deps.length > 0 ? deps : undefined
        };
      });

      const allStepFiles = planned_changes.flatMap((c) => c.files).filter((f) => f !== '**');

      await api.proposeIntentPlan(owner, repo, activeIntent.id, {
        summary: planSummary.trim(),
        planned_changes,
        target_path_globs: globs.length > 0 ? globs : allStepFiles.length > 0 ? allStepFiles : ['**'],
        test_strategy: {
          commands: commands.length > 0 ? commands : ['go test ./...']
        }
      });
      showProposePlan = false;
      await onRefreshIntents();
      onNotify('success', `Plan (${planned_changes.length} step${planned_changes.length === 1 ? '' : 's'}) proposed for Intent #${activeIntent.sequence_no}`);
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

<div class="grid grid-cols-1 gap-5 lg:grid-cols-12" data-testid="intents-workbench">
  <!-- Left Rail: GitHub Issues-style Intents List -->
  <aside class="space-y-4 lg:col-span-4 xl:col-span-3">
    <section class="gh-box overflow-hidden">
      <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
        <div class="flex items-center gap-2 text-xs font-semibold text-gh-fg">
          <Icons name="checklist" size={14} class="text-gh-success" />
          <span>Intents</span>
          <span class="gh-counter">{filteredIntents.length}</span>
        </div>
        <div class="flex items-center gap-1.5">
          <select
            bind:value={statusFilter}
            data-testid="intent-status-filter"
            aria-label="Filter intents by status"
            class="gh-input py-0.5 text-[11px]"
          >
            <option value="">All ({intents.length})</option>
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
            class="gh-btn-primary py-1"
          >
            <Icons name={showCreateForm ? 'x' : 'plus'} size={13} />
            <span>{showCreateForm ? 'Close' : 'New'}</span>
          </button>
        </div>
      </div>

      <!-- GitHub-Issues-Style Search & Status Filter Pills -->
      <div class="space-y-2 border-b border-gh-border-muted bg-gh-subtle/60 p-2.5">
        <div class="relative">
          <Icons name="search" size={13} class="pointer-events-none absolute left-2.5 top-2 text-gh-muted" />
          <input
            type="search"
            bind:value={searchQuery}
            data-testid="intent-search-input"
            placeholder="Filter intents by title or spec…"
            class="gh-input w-full py-1 pl-7 text-xs"
          />
        </div>
        <div class="flex flex-wrap items-center gap-1" role="group" aria-label="Quick status filters">
          {#each [
            { value: '' as IntentStatus | '', label: 'All', count: statusCounts.all },
            { value: 'plan_pending' as IntentStatus | '', label: 'PLAN_PENDING', count: statusCounts.plan_pending },
            { value: 'plan_approved' as IntentStatus | '', label: 'APPROVED', count: statusCounts.plan_approved },
            { value: 'in_progress' as IntentStatus | '', label: 'IN_PROGRESS', count: statusCounts.in_progress },
            { value: 'completed' as IntentStatus | '', label: 'COMPLETED', count: statusCounts.completed }
          ] as pill (pill.label)}
            <button
              type="button"
              data-testid="intent-pill-{pill.value || 'all'}"
              onclick={() => (statusFilter = pill.value)}
              class="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-[10px] font-semibold transition-colors {statusFilter === pill.value
                ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                : 'border-gh-border bg-gh-canvas text-gh-muted hover:text-gh-fg'}"
            >
              <span>{pill.label}</span>
              <span class="opacity-75">{pill.count}</span>
            </button>
          {/each}
        </div>
      </div>

      {#if showCreateForm}
        <form
          onsubmit={handleCreateIntent}
          class="space-y-2.5 border-b border-gh-border bg-gh-subtle p-3"
          data-testid="create-intent-form"
        >
          <div class="text-xs font-semibold text-gh-fg">Create Intent Specification</div>
          <input
            type="text"
            required
            bind:value={newTitle}
            data-testid="create-intent-title"
            placeholder="Intent title (e.g. Harden auth token TTL)"
            class="gh-input w-full"
          />
          <textarea
            rows="3"
            bind:value={newSpec}
            data-testid="create-intent-spec"
            placeholder="Specification markdown…"
            class="gh-input w-full"
          ></textarea>
          <textarea
            rows="2"
            bind:value={newCriteriaText}
            data-testid="create-intent-criteria"
            placeholder="Acceptance criteria (one per line)…"
            class="gh-input w-full"
          ></textarea>
          <select
            bind:value={newAgentId}
            data-testid="create-intent-agent"
            aria-label="Assigned agent"
            class="gh-input w-full"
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
            class="gh-btn-primary w-full"
          >
            {creatingIntent ? 'Creating…' : 'Create Intent'}
          </button>
        </form>
      {/if}

      <div class="divide-y divide-gh-border-muted" data-testid="intent-list">
        {#if filteredIntents.length === 0}
          <div class="p-6 text-center text-xs text-gh-muted">
            No Intents matching filter in <code class="font-mono">{owner}/{repo}</code>.
          </div>
        {:else}
          {#each filteredIntents as item (item.id)}
            {@const isSelected = activeIntent?.id === item.id}
            <button
              type="button"
              data-testid="intent-item-{item.id}"
              onclick={() => selectIntent(item.id)}
              class="block w-full border-l-2 px-3 py-2.5 text-left transition-colors {isSelected
                ? 'border-l-gh-accent-emphasis bg-gh-accent-subtle/60'
                : 'border-l-transparent bg-gh-canvas hover:bg-gh-subtle'}"
            >
              <div class="flex items-start gap-2">
                <span class="mt-0.5 shrink-0">
                  {#if item.status === 'completed'}
                    <Icons name="check-circle" size={14} class="text-gh-done" />
                  {:else if item.status === 'abandoned'}
                    <Icons name="x-circle" size={14} class="text-gh-danger" />
                  {:else if item.status === 'plan_pending'}
                    <Icons name="alert" size={14} class="text-gh-attention" />
                  {:else}
                    <Icons name="checklist" size={14} class="text-gh-success" />
                  {/if}
                </span>
                <div class="min-w-0 flex-1">
                  <div class="truncate text-xs font-semibold text-gh-fg">{item.title}</div>
                  <div class="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-gh-muted">
                    <span>#{item.sequence_no}</span>
                    <span>v{item.plan_version}</span>
                    <span class="rounded border border-gh-border bg-gh-subtle px-1 py-0 text-[10px]">{item.origin_kind}</span>
                  </div>
                  <div class="mt-1.5 flex flex-wrap items-center gap-1.5">
                    <span class="gh-label border uppercase {statusBadgeClasses(item.status)}">
                      {item.status}
                    </span>
                    {#if item.is_tainted}
                      <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
                        untrusted_external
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
  </aside>

  <!-- Right Pane: GitHub Issue Detail + Linked ChangeStacks + Multi-Step Plan + HITL-1 Plan Gate -->
  <main class="space-y-5 lg:col-span-8 xl:col-span-9">
    {#if !activeIntent}
      <div class="gh-box border-dashed p-10 text-center text-sm text-gh-muted">
        Create or select an Intent on the left to review its specification, structured implementation plan, and HITL-1 Plan Gate approval.
      </div>
    {:else}
      <!-- GitHub Issue-style Title Header -->
      <section class="border-b border-gh-border pb-4" data-testid="intent-detail">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 class="text-2xl font-semibold tracking-tight text-gh-fg">
              {activeIntent.title}
              <span class="ml-1.5 font-normal text-gh-muted">#{activeIntent.sequence_no}</span>
            </h1>

            <div class="mt-2.5 flex flex-wrap items-center gap-2.5 text-xs text-gh-muted">
              <span
                data-testid="intent-status-badge"
                class="inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs font-semibold uppercase {solidStatePillClasses(activeIntent.status)}"
              >
                {activeIntent.status}
              </span>
              {#if activeIntent.is_tainted}
                <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
                  <Icons name="shield-alert" size={12} />
                  untrusted_external (Tainted)
                </span>
              {/if}
              <span class="font-mono text-[11px]">plan_version:{activeIntent.plan_version}</span>
              {#if activeIntent.plan_digest_sha256}
                <span class="font-mono text-[11px]">digest:{shortID(activeIntent.plan_digest_sha256, 12)}</span>
              {/if}
              <span class="font-mono text-[11px]">updated:{formatUTC(activeIntent.updated_at)}</span>
            </div>
          </div>

          {#if activeIntent.status === 'draft' || activeIntent.status === 'plan_pending'}
            <button
              type="button"
              data-testid="toggle-propose-plan-btn"
              onclick={openPlanEditorWithExisting}
              class="gh-btn"
            >
              <Icons name={showProposePlan ? 'x' : 'plus'} size={13} class="text-gh-muted" />
              <span>{showProposePlan ? 'Hide Plan Editor' : 'Propose / Revise Plan'}</span>
            </button>
          {/if}
        </div>

        <!-- Multi-Step Plan Editor -->
        {#if showProposePlan}
          <form
            onsubmit={handleProposePlan}
            class="gh-box mt-4 overflow-hidden"
            data-testid="propose-plan-form"
          >
            <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs font-semibold text-gh-fg">
              <span>Propose Multi-Step Structured Plan (transitions Intent → <code class="font-mono text-gh-attention">plan_pending</code>)</span>
              <button
                type="button"
                data-testid="add-plan-step-btn"
                onclick={addPlanStep}
                class="gh-btn py-0.5 text-[11px]"
              >
                <Icons name="plus" size={12} />
                <span>Add Step</span>
              </button>
            </div>
            <div class="space-y-3 p-4">
              <textarea
                rows="2"
                required
                bind:value={planSummary}
                data-testid="propose-plan-summary"
                placeholder="Plan summary (Markdown supported, min 10 chars)…"
                class="gh-input w-full"
              ></textarea>

              <div class="space-y-2.5">
                {#each planSteps as step, idx (`plan-step-${idx}`)}
                  <div class="rounded-md border border-gh-border bg-gh-subtle/50 p-3 text-xs" data-testid="plan-step-editor-row">
                    <div class="mb-2 flex items-center justify-between gap-2">
                      <div class="flex items-center gap-2">
                        <span class="font-semibold text-gh-fg">Step Order</span>
                        <input
                          type="number"
                          min="1"
                          bind:value={step.order}
                          class="gh-input w-16 py-0.5 font-mono text-[11px]"
                        />
                      </div>
                      {#if planSteps.length > 1}
                        <button
                          type="button"
                          onclick={() => removePlanStep(idx)}
                          class="gh-btn-danger px-2 py-0.5 text-[11px]"
                        >
                          Remove
                        </button>
                      {/if}
                    </div>
                    <div class="grid grid-cols-1 gap-2 md:grid-cols-2">
                      <input
                        type="text"
                        bind:value={step.title}
                        placeholder="Step #{step.order} title"
                        class="gh-input"
                      />
                      <input
                        type="text"
                        bind:value={step.filesText}
                        placeholder="Target files (comma-separated, e.g. internal/auth/token.go)"
                        class="gh-input font-mono"
                      />
                    </div>
                    <div class="mt-2 grid grid-cols-1 gap-2 md:grid-cols-3">
                      <input
                        type="text"
                        bind:value={step.rationale}
                        placeholder="Step #{step.order} description / rationale"
                        class="gh-input md:col-span-2"
                      />
                      <input
                        type="text"
                        bind:value={step.dependsOnText}
                        placeholder="depends_on_orders (e.g. 1, 2)"
                        class="gh-input font-mono"
                      />
                    </div>
                  </div>
                {/each}
              </div>

              <div class="grid grid-cols-1 gap-2 md:grid-cols-2">
                <textarea
                  rows="2"
                  bind:value={planGlobsText}
                  placeholder="Requested target_path_globs (e.g. internal/auth/**)"
                  class="gh-input font-mono"
                ></textarea>
                <textarea
                  rows="2"
                  bind:value={planCommandsText}
                  placeholder="Verification commands (one per line)"
                  class="gh-input font-mono"
                ></textarea>
              </div>
              <div class="flex justify-end">
                <button
                  type="submit"
                  disabled={proposingPlan}
                  data-testid="propose-plan-submit"
                  class="gh-btn-primary"
                >
                  {proposingPlan ? 'Submitting Plan…' : 'Submit Plan for HITL-1'}
                </button>
              </div>
            </div>
          </form>
        {/if}
      </section>

      <!-- Linked ChangeStacks Card (Best-of-N Candidates & Direct Navigation) -->
      <section class="gh-box overflow-hidden" data-testid="intent-linked-stacks">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs">
          <div class="flex items-center gap-2 font-semibold text-gh-fg">
            <Icons name="git-pull-request" size={14} class="text-gh-success" />
            <span>Linked ChangeStacks</span>
            <span class="gh-counter">{linkedStacks.length}</span>
          </div>
          <div class="flex items-center gap-2">
            {#if loadingLinkedStacks}
              <span class="font-mono text-[11px] text-gh-muted">Loading…</span>
            {/if}
            {#if linkedStacks.length >= 2}
              <button
                type="button"
                data-testid="intent-compare-best-of-n-btn"
                onclick={() => (compareModalOpen = true)}
                class="gh-btn-accent py-0.5 text-[11px]"
              >
                <Icons name="compare" size={12} />
                <span>Compare Best-of-N ({linkedStacks.length})</span>
              </button>
            {/if}
          </div>
        </div>
        {#if linkedStacks.length === 0}
          <div class="px-4 py-3 text-xs text-gh-muted">
            No ChangeStacks linked to Intent #{activeIntent.sequence_no} yet.
          </div>
        {:else}
          <div class="divide-y divide-gh-border-muted">
            {#each linkedStacks as st (st.id)}
              <div class="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs hover:bg-gh-subtle/60">
                <div class="flex min-w-0 flex-wrap items-center gap-2">
                  <button
                    type="button"
                    data-testid="linked-stack-jump-{st.id}"
                    onclick={() => onJumpToStack?.(st.id)}
                    class="truncate font-semibold text-gh-accent hover:underline"
                  >
                    #{st.sequence_no} {st.title}
                  </button>
                  <span class="gh-label border uppercase {statusBadgeClasses(st.status)}">{st.status}</span>
                  {#if st.is_selected}
                    <span class="gh-label border border-gh-done-border bg-gh-done-subtle text-gh-done">
                      <Icons name="award" size={10} /> Winner{#if st.rank} #{st.rank}{/if}
                    </span>
                  {:else if st.rank}
                    <span class="gh-label border border-gh-border bg-gh-subtle font-mono text-gh-muted">
                      rank #{st.rank}
                    </span>
                  {/if}
                  <span class="font-mono text-[11px] text-gh-muted">→ {st.target_branch}</span>
                </div>
                <button
                  type="button"
                  onclick={() => onJumpToStack?.(st.id)}
                  class="gh-btn py-0.5 text-[11px]"
                >
                  Open Stack
                </button>
              </div>
            {/each}
          </div>
        {/if}
      </section>

      {#if linkedStacks.length >= 2}
        <BestOfNCompareModal
          open={compareModalOpen}
          {owner}
          {repo}
          intentId={activeIntent.id}
          onClose={() => (compareModalOpen = false)}
          onSelectWinner={async () => {
            await Promise.all([reloadLinkedStacks(owner, repo, activeIntent.id), onRefreshIntents()]);
            compareModalOpen = false;
          }}
          onJumpToStack={(sid) => {
            compareModalOpen = false;
            onJumpToStack?.(sid);
          }}
          {onNotify}
        />
      {/if}

      <!-- Specification Box (Safe Markdown Rendering) -->
      <section class="gh-box overflow-hidden">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-xs">
          <div class="flex items-center gap-2 font-semibold text-gh-fg">
            <Icons name="book" size={14} class="text-gh-muted" />
            <span>Specification</span>
            <span class="rounded border border-gh-border bg-gh-canvas px-1.5 py-0.5 font-mono text-[10px] font-normal text-gh-muted">
              {activeIntent.origin_kind}
            </span>
          </div>
          <span class="font-mono text-[11px] text-gh-muted">id:{shortID(activeIntent.id, 14)}</span>
        </div>
        <div class="p-4">
          {#if activeIntent.spec_markdown}
            <div class="gh-markdown" data-testid="intent-spec-markdown">
              {@html renderMarkdownSafe(activeIntent.spec_markdown)}
            </div>
          {:else}
            <p class="text-xs text-gh-muted">(empty specification)</p>
          {/if}
          {#if activeCriteria.length > 0}
            <div class="mt-4 border-t border-gh-border-muted pt-3">
              <div class="text-xs font-semibold text-gh-fg">Acceptance Criteria</div>
              <ul class="mt-2 space-y-1.5 text-xs text-gh-fg">
                {#each activeCriteria as criterion (criterion)}
                  <li class="flex items-start gap-2">
                    <Icons name="check-circle" size={14} class="mt-0.5 text-gh-muted" />
                    <span>{criterion}</span>
                  </li>
                {/each}
              </ul>
            </div>
          {/if}
        </div>
      </section>

      <!-- Structured Implementation Plan Box -->
      {#if activePlan && (activeIntent.plan_version > 0 || activePlan.summary || (activePlan.planned_changes?.length ?? 0) > 0)}
        <section class="gh-box overflow-hidden" data-testid="structured-plan-view">
          <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs">
            <div class="flex items-center gap-2 font-semibold text-gh-fg">
              <Icons name="sparkle" size={14} class="text-gh-done" />
              <span>Structured Implementation Plan</span>
              <span class="gh-counter">v{activeIntent.plan_version}</span>
            </div>
            {#if activeIntent.plan_digest_sha256}
              <span class="font-mono text-[11px] text-gh-muted">sha256:{shortID(activeIntent.plan_digest_sha256, 12)}</span>
            {/if}
          </div>

          <div class="space-y-4 p-4">
            {#if activePlan.summary}
              <div class="gh-markdown">
                {@html renderMarkdownSafe(activePlan.summary)}
              </div>
            {/if}

            {#if activePlan.planned_changes && activePlan.planned_changes.length > 0}
              <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
                {#each activePlan.planned_changes as step (step.order)}
                  <div class="p-3 text-xs">
                    <div class="flex flex-wrap items-center gap-2">
                      <span class="rounded border border-gh-accent-border bg-gh-accent-subtle px-1.5 py-0.5 font-mono text-[11px] font-semibold text-gh-accent">
                        Step {step.order}
                      </span>
                      <span class="font-semibold text-gh-fg">{step.title}</span>
                      {#if step.depends_on_orders && step.depends_on_orders.length > 0}
                        <span class="font-mono text-[11px] text-gh-muted">
                          depends_on: {step.depends_on_orders.join(', ')}
                        </span>
                      {/if}
                    </div>
                    <p class="mt-1.5 text-gh-muted">{step.rationale}</p>
                    <div class="mt-2 flex flex-wrap gap-1.5">
                      {#each step.files ?? [] as f (f)}
                        <code class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[11px] text-gh-fg">{f}</code>
                      {/each}
                    </div>
                  </div>
                {/each}
              </div>
            {/if}

            <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-3">
                <div class="text-[11px] font-semibold uppercase tracking-wide text-gh-muted">Requested Target Path Globs</div>
                <div class="mt-2 flex flex-wrap gap-1.5">
                  {#if (activePlan.target_path_globs?.length ?? 0) === 0}
                    <span class="text-xs text-gh-muted">None specified</span>
                  {:else}
                    {#each activePlan.target_path_globs ?? [] as g (g)}
                      <code class="rounded border border-gh-accent-border bg-gh-accent-subtle px-1.5 py-0.5 font-mono text-[11px] text-gh-accent">{g}</code>
                    {/each}
                  {/if}
                </div>
              </div>
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-3">
                <div class="text-[11px] font-semibold uppercase tracking-wide text-gh-muted">Test Strategy Commands</div>
                <div class="mt-2 space-y-1 font-mono text-[11px] text-gh-fg">
                  {#if (activePlan.test_strategy?.commands?.length ?? 0) === 0}
                    <span class="font-sans text-xs text-gh-muted">None specified</span>
                  {:else}
                    {#each activePlan.test_strategy?.commands ?? [] as cmd (cmd)}
                      <div>$ {cmd}</div>
                    {/each}
                  {/if}
                </div>
              </div>
            </div>
          </div>
        </section>
      {/if}

      <!-- Human-Only HITL-1 Plan Gate Approval Box -->
      <section class="gh-box overflow-hidden" data-testid="plan-gate-panel">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-xs">
          <div class="flex items-center gap-2 font-semibold text-gh-fg">
            <Icons name="shield-check" size={15} class="text-gh-success" />
            <span>HITL-1 Plan Gate (Human-Only)</span>
          </div>
          <span class="text-gh-muted">
            Requires <code class="font-mono text-gh-fg">plan_pending</code> · current: <code class="font-mono text-gh-fg">{activeIntent.status}</code>
          </span>
        </div>

        <div class="space-y-3.5 p-4">
          <textarea
            rows="2"
            bind:value={decisionComment}
            data-testid="plan-decision-comment"
            placeholder="Approval note or revision feedback for the agent…"
            class="gh-input w-full"
          ></textarea>

          <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div class="space-y-2.5">
              <label class="flex items-start gap-2 text-xs font-medium text-gh-fg">
                <input
                  type="checkbox"
                  bind:checked={grantTokenUnlock}
                  data-testid="plan-grant-unlock-checkbox"
                  class="mt-0.5 h-3.5 w-3.5 rounded border-gh-border accent-gh-success-emphasis"
                />
                <span>
                  <strong class="font-mono">grant_token_unlock</strong>
                  <span class="block font-normal text-gh-muted">Unlock <code class="font-mono">write:changes</code> scope on the bound <code class="font-mono">vsc_</code> token</span>
                </span>
              </label>

              {#if grantTokenUnlock}
                <div>
                  <label for="token-unlock-select" class="block text-[11px] font-medium text-gh-muted">Optional token_id_to_unlock</label>
                  <select
                    id="token-unlock-select"
                    bind:value={tokenIdToUnlock}
                    data-testid="plan-unlock-token-select"
                    class="gh-input mt-1 w-full font-mono"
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
              <label for="plan-approved-globs" class="block text-[11px] font-medium text-gh-muted">
                approved_path_globs (comma or newline separated)
              </label>
              <textarea
                id="plan-approved-globs"
                rows="3"
                bind:value={approvedGlobsText}
                data-testid="plan-approved-globs"
                placeholder="internal/auth/**&#10;internal/mcp/*_test.go"
                class="gh-input mt-1 w-full font-mono"
              ></textarea>
            </div>
          </div>

          <div class="flex flex-wrap items-center gap-2 border-t border-gh-border-muted pt-3">
            <button
              type="button"
              data-testid="plan-approve-btn"
              disabled={submittingDecision || activeIntent.status !== 'plan_pending'}
              onclick={() => submitPlanDecision('approve')}
              class="gh-btn-primary px-4"
            >
              <Icons name="check-circle" size={14} />
              <span>Approve Plan</span>
            </button>
            <button
              type="button"
              data-testid="plan-revision-btn"
              disabled={submittingDecision || activeIntent.status !== 'plan_pending'}
              onclick={() => submitPlanDecision('request_revision')}
              class="gh-btn"
            >
              <Icons name="alert" size={14} class="text-gh-attention" />
              <span>Request Revision</span>
            </button>
            <button
              type="button"
              data-testid="plan-abandon-btn"
              disabled={submittingDecision || activeIntent.status !== 'plan_pending'}
              onclick={() => submitPlanDecision('abandon')}
              class="gh-btn-danger ml-auto"
            >
              <Icons name="x-circle" size={14} />
              <span>Abandon</span>
            </button>
          </div>
        </div>
      </section>
    {/if}
  </main>
</div>
