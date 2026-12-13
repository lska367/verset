<script lang="ts">
  import { onDestroy } from 'svelte';
  import type {
    AgentIdentity,
    AgentRun,
    Change,
    ChangeStack,
    Intent,
    RunnerKind,
    VerificationAttestationResponse,
    VerificationBundle,
    VerifyAttestationResponse
  } from '../types';
  import { repoTabPath } from '../router';
  import * as api from '../api';
  import {
    formatBytes,
    formatDurationMs,
    formatTokens,
    formatUSD,
    formatUTC,
    isImageMimeType,
    isTextMimeType,
    normalizeBundle,
    parseJSONSafe,
    shortID,
    statusBadgeClasses
  } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    owner: string;
    repo: string;
    stacks: ChangeStack[];
    intents: Intent[];
    agents: AgentIdentity[];
    sseTick: number;
    onNavigate: (path: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let { owner, repo, stacks, intents, agents, sseTick, onNavigate, onNotify }: Props = $props();

  type RunsSubView = 'all' | 'agent_runs' | 'verifications';
  let subView = $state<RunsSubView>('all');
  let statusFilter = $state('');
  let stackFilter = $state('');
  let searchQuery = $state('');

  let runs = $state<AgentRun[]>([]);
  let verifications = $state<VerificationBundle[]>([]);
  let loading = $state(false);

  // Expanded rows
  let expandedRunIds = $state<Record<string, boolean>>({});
  let expandedBundleIds = $state<Record<string, boolean>>({});
  let expandedCovIds = $state<Record<string, boolean>>({});
  let expandedSarifIds = $state<Record<string, boolean>>({});

  // Trigger Verification quick form
  let triggerOpen = $state(false);
  let trigStackId = $state('');
  let trigChanges = $state<Change[]>([]);
  let loadingTrigChanges = $state(false);
  let trigJJChangeId = $state('');
  let trigRunner = $state<RunnerKind>('rootless_container');
  let trigCommandOrSuite = $state('default');
  let trigAffectedOnly = $state(false);
  let triggering = $state(false);

  // DSSE Attestation verify & modal state
  let verifyingBundleId = $state<string | null>(null);
  let verifyResults = $state<Record<string, VerifyAttestationResponse>>({});
  let inspectedAttestation = $state<VerificationAttestationResponse | null>(null);
  let loadingAttestation = $state(false);

  // Authenticated Blob / Trajectory / Artifact Preview Drawer
  let blobTitle = $state<string | null>(null);
  let blobMode = $state<'text' | 'image' | 'binary'>('text');
  let blobText = $state('');
  let blobImageUrl = $state<string | null>(null);
  let blobSha = $state<string | null>(null);
  let blobMime = $state('text/plain');
  let blobFilename = $state('artifact.txt');
  let blobLoading = $state(false);
  let blobError = $state<string | null>(null);
  let copiedBlob = $state(false);

  function revokeBlobImage() {
    if (blobImageUrl) {
      URL.revokeObjectURL(blobImageUrl);
      blobImageUrl = null;
    }
  }

  onDestroy(() => {
    revokeBlobImage();
  });

  function closeBlobDrawer() {
    revokeBlobImage();
    blobTitle = null;
    blobText = '';
    blobSha = null;
    blobError = null;
  }

  async function loadAll(o = owner, r = repo) {
    if (!o || !r) return;
    loading = true;
    try {
      const [rList, vList] = await Promise.all([
        api.listRepoRuns(o, r, { limit: 50 }),
        api.listRepoVerifications(o, r, { limit: 50 })
      ]);
      runs = rList;
      verifications = vList;
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load runs & verification bundles');
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    const o = owner;
    const r = repo;
    const _tick = sseTick;
    void _tick;
    void loadAll(o, r);
  });

  $effect(() => {
    if (!trigStackId && stacks.length > 0) {
      trigStackId = stacks[0].id;
    }
  });

  $effect(() => {
    const sid = trigStackId;
    if (!triggerOpen || !sid || !owner || !repo) return;
    const localStack = stacks.find((s) => s.id === sid);
    if (localStack?.changes && localStack.changes.length > 0) {
      trigChanges = localStack.changes;
      if (!trigJJChangeId || !localStack.changes.some((c) => c.jj_change_id === trigJJChangeId)) {
        trigJJChangeId = localStack.changes[0].jj_change_id;
      }
      return;
    }
    loadingTrigChanges = true;
    void api
      .getStack(owner, repo, sid)
      .then((detail) => {
        trigChanges = detail.changes ?? [];
        if (trigChanges.length > 0) {
          trigJJChangeId = trigChanges[0].jj_change_id;
        }
      })
      .catch(() => {
        trigChanges = [];
      })
      .finally(() => {
        loadingTrigChanges = false;
      });
  });

  // Lookups
  const agentMap = $derived.by(() => {
    const m: Record<string, AgentIdentity> = {};
    for (const a of agents) m[a.id] = a;
    return m;
  });

  const stackMap = $derived.by(() => {
    const m: Record<string, ChangeStack> = {};
    for (const s of stacks) m[s.id] = s;
    return m;
  });

  const intentMap = $derived.by(() => {
    const m: Record<string, Intent> = {};
    for (const i of intents) m[i.id] = i;
    return m;
  });

  // Filtered lists
  const filteredRuns = $derived.by(() => {
    const q = searchQuery.trim().toLowerCase();
    return runs.filter((run) => {
      if (stackFilter && run.stack_id !== stackFilter) return false;
      if (statusFilter) {
        const st = run.status.toLowerCase();
        if (statusFilter === 'passed' && st !== 'completed' && st !== 'succeeded' && st !== 'passed') return false;
        if (statusFilter === 'failed' && st !== 'failed' && st !== 'aborted' && st !== 'error') return false;
        if (statusFilter === 'running' && st !== 'running' && st !== 'pending' && st !== 'in_progress') return false;
        if (statusFilter === 'flaky') return false;
      }
      if (q) {
        const ag = agentMap[run.agent_identity_id];
        return (
          run.gen_ai_request_model.toLowerCase().includes(q) ||
          run.gen_ai_provider.toLowerCase().includes(q) ||
          (run.otel_trace_id ?? '').toLowerCase().includes(q) ||
          (run.summary_text ?? '').toLowerCase().includes(q) ||
          (ag?.display_name ?? '').toLowerCase().includes(q) ||
          (ag?.slug ?? '').toLowerCase().includes(q)
        );
      }
      return true;
    });
  });

  const filteredVerifications = $derived.by(() => {
    const q = searchQuery.trim().toLowerCase();
    return verifications.filter((b) => {
      if (stackFilter && b.stack_id !== stackFilter) return false;
      if (statusFilter) {
        const st = b.status.toLowerCase();
        if (statusFilter === 'passed' && st !== 'passed') return false;
        if (statusFilter === 'failed' && st !== 'failed') return false;
        if (statusFilter === 'running' && st !== 'pending' && st !== 'running') return false;
        if (statusFilter === 'flaky' && st !== 'flaky') return false;
      }
      if (q) {
        return (
          (b.jj_change_id ?? '').toLowerCase().includes(q) ||
          b.runner_kind.toLowerCase().includes(q) ||
          (b.command ?? []).join(' ').toLowerCase().includes(q) ||
          b.tree_sha.toLowerCase().includes(q) ||
          b.id.toLowerCase().includes(q)
        );
      }
      return true;
    });
  });

  // Aggregate metrics
  const totalInputTokens = $derived(runs.reduce((acc, r) => acc + (r.input_tokens || 0), 0));
  const totalCacheReadTokens = $derived(runs.reduce((acc, r) => acc + (r.cache_read_tokens || 0), 0));
  const totalOutputTokens = $derived(runs.reduce((acc, r) => acc + (r.output_tokens || 0), 0));
  const totalCostUSD = $derived(runs.reduce((acc, r) => acc + (r.cost_usd || 0), 0));
  const aggregateCachePct = $derived(
    totalInputTokens > 0 ? Math.min(100, Math.round((totalCacheReadTokens / totalInputTokens) * 100)) : 0
  );
  const passedVerifications = $derived(verifications.filter((v) => v.status === 'passed').length);
  const failedVerifications = $derived(verifications.filter((v) => v.status === 'failed').length);
  const dsseSignedCount = $derived(verifications.filter((v) => Boolean(v.attestation_blob_sha256)).length);

  function runCacheHitPct(run: AgentRun): number | null {
    if (!run.input_tokens || run.input_tokens <= 0) return null;
    if (!run.cache_read_tokens || run.cache_read_tokens <= 0) return 0;
    return Math.min(100, Math.round((run.cache_read_tokens / run.input_tokens) * 100));
  }

  function toggleRunExpand(id: string) {
    expandedRunIds = { ...expandedRunIds, [id]: !expandedRunIds[id] };
  }

  function toggleBundleExpand(id: string) {
    expandedBundleIds = { ...expandedBundleIds, [id]: !expandedBundleIds[id] };
  }

  function toggleCovExpand(id: string) {
    expandedCovIds = { ...expandedCovIds, [id]: !expandedCovIds[id] };
  }

  function toggleSarifExpand(id: string) {
    expandedSarifIds = { ...expandedSarifIds, [id]: !expandedSarifIds[id] };
  }

  function jumpToStackChange(stackId?: string | null, jjChangeId?: string | null) {
    if (!stackId) return;
    onNavigate(
      repoTabPath(owner, repo, 'stacks', {
        stackId,
        changeId: jjChangeId || undefined
      })
    );
  }

  function jumpToIntent(intentId?: string | null) {
    if (!intentId) return;
    onNavigate(repoTabPath(owner, repo, 'intents', { intentId }));
  }

  async function handleTriggerVerification(e: SubmitEvent) {
    e.preventDefault();
    const changeIdTrim = trigJJChangeId.trim();
    if (!changeIdTrim) {
      onNotify('error', 'Select or enter a jj Change ID to verify.');
      return;
    }
    triggering = true;
    try {
      const selectedChange = trigChanges.find((c) => c.jj_change_id === changeIdTrim);
      await api.triggerVerification(owner, repo, {
        stack_id: trigStackId || selectedChange?.stack_id || '',
        jj_change_id: changeIdTrim,
        revision_id: selectedChange?.current_revision_id ?? undefined,
        runner_kind: trigRunner,
        target_suite: trigCommandOrSuite.trim() || 'default',
        affected_paths_only: trigAffectedOnly
      });
      onNotify('success', `Triggered ${trigRunner} verification for change ${shortID(changeIdTrim, 12)}`);
      triggerOpen = false;
      await loadAll();
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to trigger verification');
    } finally {
      triggering = false;
    }
  }

  function prettyFormatTrajectory(raw: string): string {
    const trimmed = raw.trim();
    if (!trimmed) return '(empty blob)';
    // Try single JSON document first
    try {
      return JSON.stringify(JSON.parse(trimmed), null, 2);
    } catch {
      // Try JSONL line-by-line pretty print
      const lines = trimmed.split('\n').filter((l) => l.trim().length > 0);
      if (lines.length > 1) {
        let allJson = true;
        const formatted: string[] = [];
        for (const line of lines) {
          try {
            formatted.push(JSON.stringify(JSON.parse(line), null, 2));
          } catch {
            allJson = false;
            break;
          }
        }
        if (allJson) return formatted.join('\n\n---\n\n');
      }
      return raw;
    }
  }

  async function previewBlob(label: string, sha256?: string | null, mimeType?: string | null) {
    if (!sha256) return;
    revokeBlobImage();
    blobTitle = `${label} (${shortID(sha256, 12)})`;
    blobSha = sha256;
    blobMime = mimeType || 'text/plain';
    blobFilename = label.includes('.') ? label : `${label}-${shortID(sha256, 8)}`;
    blobText = '';
    blobError = null;
    blobLoading = true;

    try {
      const { blob, contentType } = await api.fetchAuthenticatedBlob(api.blobURL(owner, repo, sha256));
      const effectiveMime = mimeType || contentType || 'application/octet-stream';
      blobMime = effectiveMime;

      if (isImageMimeType(effectiveMime)) {
        blobMode = 'image';
        const typedBlob = new Blob([blob], { type: effectiveMime });
        blobImageUrl = URL.createObjectURL(typedBlob);
      } else if (isTextMimeType(effectiveMime) || label.endsWith('.jsonl') || label.endsWith('.json') || label.endsWith('.log')) {
        blobMode = 'text';
        const raw = await blob.text();
        blobText =
          label.endsWith('.json') || label.endsWith('.jsonl') || effectiveMime.includes('json')
            ? prettyFormatTrajectory(raw)
            : raw || '(empty blob)';
      } else {
        blobMode = 'binary';
      }
    } catch (err) {
      blobError = err instanceof Error ? err.message : 'Failed to fetch blob';
    } finally {
      blobLoading = false;
    }
  }

  async function downloadActiveBlob() {
    if (!blobSha) return;
    try {
      await api.downloadAuthenticatedFile(api.blobURL(owner, repo, blobSha), blobFilename);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Download failed');
    }
  }

  async function copyBlobText() {
    if (!blobText) return;
    try {
      await navigator.clipboard.writeText(blobText);
      copiedBlob = true;
      onNotify('success', 'Copied blob content to clipboard');
      setTimeout(() => (copiedBlob = false), 1500);
    } catch {
      onNotify('error', 'Clipboard copy failed');
    }
  }

  async function handleVerifyAttestation(bundleId: string) {
    verifyingBundleId = bundleId;
    try {
      const res = await api.verifyAttestation(owner, repo, bundleId);
      verifyResults = { ...verifyResults, [bundleId]: res };
      onNotify(
        res.valid ? 'success' : 'error',
        res.valid
          ? `Ed25519 DSSE signature verified (key ${shortID(res.key_id, 10)})`
          : `Attestation verification failed: ${res.detail || 'invalid signature'}`
      );
    } catch (err) {
      const detail = err instanceof Error ? err.message : 'Attestation verification error';
      verifyResults = {
        ...verifyResults,
        [bundleId]: { valid: false, bundle_id: bundleId, detail }
      };
      onNotify('error', detail);
    } finally {
      verifyingBundleId = null;
    }
  }

  async function handleInspectDSSE(bundleId: string) {
    loadingAttestation = true;
    try {
      inspectedAttestation = await api.getAttestation(owner, repo, bundleId);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load DSSE envelope');
    } finally {
      loadingAttestation = false;
    }
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && inspectedAttestation) {
      inspectedAttestation = null;
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<div
  class="space-y-4"
  data-testid="agent-runs-panel"
  data-stacks={stacks.length}
  data-intents={intents.length}
  data-agents={agents.length}
>
  <!-- Header -->
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div>
      <h2 class="text-base font-semibold text-gh-fg">Agent Runs &amp; Verification Telemetry</h2>
      <p class="mt-0.5 text-xs text-gh-muted">
        GitHub Actions-style execution ledger combining OTel GenAI coding agent runs, Cobertura coverage, SARIF diagnostics, and Ed25519 <code class="font-mono">in-toto</code> DSSE attestations.
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <button
        type="button"
        onclick={() => (triggerOpen = !triggerOpen)}
        class="gh-btn-primary"
        data-testid="runs-trigger-toggle-btn"
      >
        <Icons name="play" size={13} />
        <span>{triggerOpen ? 'Close Trigger Form' : 'Trigger Verification'}</span>
      </button>
      <button type="button" onclick={() => onNavigate('/agents')} class="gh-btn">
        <Icons name="bot" size={13} />
        <span>Mission Control</span>
      </button>
      <button type="button" disabled={loading} onclick={() => void loadAll()} class="gh-btn">
        <Icons name="sync" size={13} />
        <span>{loading ? 'Refreshing…' : 'Refresh'}</span>
      </button>
    </div>
  </div>

  <!-- Compact KPI Summary Strip -->
  <div class="gh-kpi-grid">
    <div class="gh-kpi-card">
      <div class="gh-kpi-label">
        <Icons name="sparkles" size={13} class="text-gh-done" />
        <span>Agent Runs</span>
      </div>
      <div class="gh-kpi-value">{runs.length}</div>
      <div class="mt-1 font-mono text-[11px] text-gh-muted">
        {runs.filter((r) => r.status === 'completed' || r.status === 'succeeded').length} completed · {runs.filter((r) => r.status === 'failed' || r.status === 'aborted').length} failed
      </div>
    </div>
    <div class="gh-kpi-card">
      <div class="gh-kpi-label">
        <Icons name="cpu" size={13} class="text-gh-accent" />
        <span>Tokens &amp; Prompt Cache</span>
      </div>
      <div class="gh-kpi-value text-lg">{formatTokens(totalInputTokens + totalOutputTokens)}</div>
      <div class="mt-1 font-mono text-[11px] text-gh-muted">
        Cache hit: <strong class="text-gh-success">{aggregateCachePct}%</strong> ({formatTokens(totalCacheReadTokens)} read)
      </div>
    </div>
    <div class="gh-kpi-card">
      <div class="gh-kpi-label">
        <Icons name="dollar" size={13} class="text-gh-success" />
        <span>Estimated GenAI Spend</span>
      </div>
      <div class="gh-kpi-value text-lg font-mono">{formatUSD(totalCostUSD)}</div>
      <div class="mt-1 font-mono text-[11px] text-gh-muted">
        In: {formatTokens(totalInputTokens)} · Out: {formatTokens(totalOutputTokens)}
      </div>
    </div>
    <div class="gh-kpi-card">
      <div class="gh-kpi-label">
        <Icons name="shield-check" size={13} class="text-gh-done" />
        <span>Verification Bundles</span>
      </div>
      <div class="gh-kpi-value">{verifications.length}</div>
      <div class="mt-1 font-mono text-[11px] text-gh-muted">
        <span class="text-gh-success">{passedVerifications} pass</span> ·
        <span class={failedVerifications > 0 ? 'text-gh-danger' : ''}>{failedVerifications} fail</span> ·
        <span class="text-gh-done">{dsseSignedCount} DSSE</span>
      </div>
    </div>
  </div>

  <!-- Trigger Verification Quick Form -->
  {#if triggerOpen}
    <section class="gh-card" data-testid="runs-trigger-form-card">
      <div class="gh-card-header">
        <div class="flex items-center gap-2">
          <Icons name="terminal" size={14} class="text-gh-success" />
          <span>Trigger Sandboxed Verification Bundle</span>
        </div>
        <button type="button" onclick={() => (triggerOpen = false)} class="gh-btn-ghost" aria-label="Close trigger form">
          <Icons name="x" size={13} />
        </button>
      </div>
      <form onsubmit={handleTriggerVerification} class="space-y-3 p-4 text-xs" data-testid="runs-trigger-verify-form">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <div>
            <label for="trig-stack" class="block font-semibold text-gh-fg">Change Stack</label>
            <select id="trig-stack" bind:value={trigStackId} class="gh-input mt-1 w-full">
              {#if stacks.length === 0}
                <option value="">No stacks available</option>
              {:else}
                {#each stacks as st (st.id)}
                  <option value={st.id}>#{st.sequence_no} {st.title} ({st.status})</option>
                {/each}
              {/if}
            </select>
          </div>
          <div>
            <label for="trig-change" class="block font-semibold text-gh-fg">
              Change ID (<code class="font-mono">jj_change_id</code>)
            </label>
            {#if trigChanges.length > 0}
              <select
                id="trig-change"
                bind:value={trigJJChangeId}
                class="gh-input mt-1 w-full font-mono"
                data-testid="runs-trig-change-select"
              >
                {#each trigChanges as ch (ch.id)}
                  <option value={ch.jj_change_id}>
                    {shortID(ch.jj_change_id, 12)} · {ch.title}
                  </option>
                {/each}
              </select>
            {:else}
              <input
                id="trig-change"
                type="text"
                bind:value={trigJJChangeId}
                placeholder={loadingTrigChanges ? 'Loading changes…' : 'Enter jj_change_id…'}
                class="gh-input mt-1 w-full font-mono"
                data-testid="runs-trig-change-input"
              />
            {/if}
          </div>
          <div>
            <label for="trig-runner" class="block font-semibold text-gh-fg">Sandbox Runner</label>
            <select
              id="trig-runner"
              bind:value={trigRunner}
              class="gh-input mt-1 w-full font-mono"
              data-testid="runs-trig-runner-select"
            >
              <option value="rootless_container">rootless_container</option>
              <option value="dagger">dagger</option>
              <option value="external_webhook">external_webhook</option>
            </select>
          </div>
          <div>
            <label for="trig-suite" class="block font-semibold text-gh-fg">Suite / Command Profile</label>
            <input
              id="trig-suite"
              type="text"
              bind:value={trigCommandOrSuite}
              placeholder="default (or unit / lint / full)"
              class="gh-input mt-1 w-full font-mono"
              data-testid="runs-trig-suite-input"
            />
          </div>
        </div>
        <div class="flex flex-wrap items-center justify-between gap-2 border-t border-gh-border-muted pt-3">
          <label class="inline-flex cursor-pointer items-center gap-2 text-gh-fg">
            <input
              type="checkbox"
              bind:checked={trigAffectedOnly}
              class="h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
            />
            <span>Run affected paths subset only</span>
          </label>
          <div class="flex items-center gap-2">
            <button type="button" onclick={() => (triggerOpen = false)} class="gh-btn">Cancel</button>
            <button
              type="submit"
              disabled={triggering || !trigJJChangeId.trim()}
              class="gh-btn-primary"
              data-testid="runs-trig-submit-btn"
            >
              <Icons name="play" size={13} />
              <span>{triggering ? 'Triggering…' : 'Run Verification'}</span>
            </button>
          </div>
        </div>
      </form>
    </section>
  {/if}

  <!-- Top Filter Bar -->
  <div class="gh-box flex flex-wrap items-center gap-2 p-3 text-xs">
    <div class="gh-subnav" role="group" aria-label="Runs view mode">
      <button
        type="button"
        onclick={() => (subView = 'all')}
        class="gh-subnav-item {subView === 'all' ? 'active' : ''}"
        data-testid="runs-subview-all"
      >
        All Runs <span class="font-mono opacity-80">{filteredRuns.length + filteredVerifications.length}</span>
      </button>
      <button
        type="button"
        onclick={() => (subView = 'agent_runs')}
        class="gh-subnav-item {subView === 'agent_runs' ? 'active' : ''}"
        data-testid="runs-subview-agent"
      >
        Agent Runs (OTel GenAI) <span class="font-mono opacity-80">{filteredRuns.length}</span>
      </button>
      <button
        type="button"
        onclick={() => (subView = 'verifications')}
        class="gh-subnav-item {subView === 'verifications' ? 'active' : ''}"
        data-testid="runs-subview-verify"
      >
        Verification Bundles <span class="font-mono opacity-80">{filteredVerifications.length}</span>
      </button>
    </div>

    <div class="relative min-w-[200px] flex-1">
      <Icons name="search" size={13} class="pointer-events-none absolute left-2.5 top-2 text-gh-muted" />
      <input
        type="search"
        bind:value={searchQuery}
        placeholder="Filter model, trace ID, command, change ID…"
        class="gh-input w-full pl-8"
      />
    </div>

    <select bind:value={statusFilter} aria-label="Filter by status" class="gh-input">
      <option value="">All statuses</option>
      <option value="passed">Passed / Completed</option>
      <option value="running">Running / Pending</option>
      <option value="failed">Failed / Aborted</option>
      <option value="flaky">Flaky</option>
    </select>

    <select bind:value={stackFilter} aria-label="Filter by stack" class="gh-input">
      <option value="">All stacks</option>
      {#each stacks as st (st.id)}
        <option value={st.id}>#{st.sequence_no} {st.title}</option>
      {/each}
    </select>
  </div>

  <!-- ==================== SECTION A: AGENT RUNS (OTel GenAI) ==================== -->
  {#if subView === 'all' || subView === 'agent_runs'}
    <section class="gh-card" data-testid="runs-agent-table-section">
      <div class="gh-card-header">
        <div class="flex items-center gap-2">
          <Icons name="sparkles" size={15} class="text-gh-done" />
          <span>Agent Runs (OTel GenAI Telemetry)</span>
          <span class="gh-counter">{filteredRuns.length}</span>
        </div>
        <span class="font-mono text-[11px] font-normal text-gh-muted">
          Click any row to inspect spans, token breakdown &amp; trajectory blob
        </span>
      </div>

      {#if loading && runs.length === 0}
        <div class="p-8 text-center text-xs text-gh-muted">Loading OTel GenAI agent runs…</div>
      {:else if filteredRuns.length === 0}
        <div class="p-8 text-center text-xs text-gh-muted">
          No agent runs recorded for <code class="font-mono">{owner}/{repo}</code> matching the current filters.
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="gh-table">
            <thead>
              <tr>
                <th class="w-8"></th>
                <th>Status</th>
                <th>Agent &amp; Model</th>
                <th>Linked Stack / Change</th>
                <th>Tokens (In / Cache / Out)</th>
                <th>Est. Cost</th>
                <th>Duration</th>
                <th>Trace ID</th>
                <th class="text-right">Trajectory</th>
              </tr>
            </thead>
            <tbody>
              {#each filteredRuns as run (run.id)}
                {@const isOpen = Boolean(expandedRunIds[run.id])}
                {@const ag = agentMap[run.agent_identity_id]}
                {@const st = run.stack_id ? stackMap[run.stack_id] : null}
                {@const hitPct = runCacheHitPct(run)}
                {@const parsedTrace = parseJSONSafe<{ tool?: { name?: string }; files?: Array<{ path?: string }> }>(
                  run.agent_trace_json,
                  {}
                )}
                <tr
                  class="cursor-pointer {isOpen ? 'bg-gh-subtle/70' : ''}"
                  onclick={() => toggleRunExpand(run.id)}
                  data-testid="runs-agent-row"
                >
                  <td>
                    <Icons
                      name={isOpen ? 'chevron-down' : 'chevron-right'}
                      size={13}
                      class="text-gh-muted"
                    />
                  </td>
                  <td>
                    <span class="gh-label border uppercase {statusBadgeClasses(run.status)}">
                      {run.status}
                    </span>
                  </td>
                  <td>
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="font-semibold text-gh-fg">
                        {ag?.display_name || ag?.slug || shortID(run.agent_identity_id, 8)}
                      </span>
                      <span class="rounded border border-gh-done-border bg-gh-done-subtle px-1.5 py-0.5 font-mono text-[10px] font-semibold text-gh-done">
                        {run.gen_ai_provider}/{run.gen_ai_request_model}
                      </span>
                    </div>
                    <div class="mt-0.5 font-mono text-[10px] text-gh-muted">{formatUTC(run.started_at)}</div>
                  </td>
                  <td>
                    {#if run.stack_id}
                      <button
                        type="button"
                        onclick={(e) => {
                          e.stopPropagation();
                          jumpToStackChange(run.stack_id, null);
                        }}
                        class="rounded border border-gh-border bg-gh-subtle px-2 py-0.5 font-mono text-[11px] text-gh-accent hover:underline"
                      >
                        {st ? `#${st.sequence_no} ${shortID(st.title, 22)}` : `stack:${shortID(run.stack_id, 8)}`}
                      </button>
                    {:else if run.intent_id}
                      <button
                        type="button"
                        onclick={(e) => {
                          e.stopPropagation();
                          jumpToIntent(run.intent_id);
                        }}
                        class="rounded border border-gh-border bg-gh-subtle px-2 py-0.5 font-mono text-[11px] text-gh-accent hover:underline"
                      >
                        intent:{shortID(run.intent_id, 8)}
                      </button>
                    {:else}
                      <span class="text-gh-muted">—</span>
                    {/if}
                  </td>
                  <td class="font-mono text-[11px]">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="text-gh-fg">{formatTokens(run.input_tokens)} in</span>
                      <span class="text-gh-muted">/</span>
                      <span class="text-gh-fg">{formatTokens(run.output_tokens)} out</span>
                      {#if hitPct !== null && hitPct > 0}
                        <span class="gh-pill gh-pill-success" title="Prompt cache read hit ratio">
                          {hitPct}% cache
                        </span>
                      {/if}
                    </div>
                    {#if run.cache_read_tokens > 0}
                      <div class="text-[10px] text-gh-muted">
                        cache read: {formatTokens(run.cache_read_tokens)}
                      </div>
                    {/if}
                  </td>
                  <td class="font-mono font-semibold text-gh-success">{formatUSD(run.cost_usd)}</td>
                  <td class="font-mono text-gh-muted">{formatDurationMs(run.duration_ms)}</td>
                  <td class="font-mono text-[11px] text-gh-muted">
                    {run.otel_trace_id ? shortID(run.otel_trace_id, 14) : '—'}
                  </td>
                  <td class="text-right">
                    {#if run.trajectory_blob_sha256}
                      <button
                        type="button"
                        data-testid="runs-preview-trajectory-btn"
                        onclick={(e) => {
                          e.stopPropagation();
                          void previewBlob(
                            `trajectory-${shortID(run.id, 8)}.jsonl`,
                            run.trajectory_blob_sha256,
                            'application/json'
                          );
                        }}
                        class="gh-btn py-0.5 font-mono text-[11px] text-gh-accent"
                      >
                        <Icons name="terminal" size={12} />
                        <span>Preview ({formatBytes(run.trajectory_size_bytes)})</span>
                      </button>
                    {:else}
                      <span class="text-[11px] text-gh-muted">Inline</span>
                    {/if}
                  </td>
                </tr>

                {#if isOpen}
                  <tr class="runs-drawer-row">
                    <td colspan="9" class="p-0">
                      <div class="space-y-3 border-t border-gh-border-muted bg-gh-subtle/50 p-4 text-xs" data-testid="runs-otel-drawer">
                        <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                          <div class="rounded-md border border-gh-border-muted bg-gh-canvas px-3 py-2">
                            <div class="text-[10px] font-semibold uppercase text-gh-muted">Input (Uncached / Cached)</div>
                            <div class="mt-0.5 font-mono text-xs font-semibold text-gh-fg">
                              {formatTokens(Math.max(0, run.input_tokens - run.cache_read_tokens))} / {formatTokens(run.cache_read_tokens)}
                            </div>
                          </div>
                          <div class="rounded-md border border-gh-border-muted bg-gh-canvas px-3 py-2">
                            <div class="text-[10px] font-semibold uppercase text-gh-muted">Response Model</div>
                            <div class="mt-0.5 truncate font-mono text-xs text-gh-fg">
                              {run.gen_ai_response_model || run.gen_ai_request_model}
                            </div>
                          </div>
                          <div class="rounded-md border border-gh-border-muted bg-gh-canvas px-3 py-2">
                            <div class="text-[10px] font-semibold uppercase text-gh-muted">OTel Trace / Root Span</div>
                            <div class="mt-0.5 truncate font-mono text-[11px] text-gh-fg">
                              {run.otel_trace_id || '—'} {run.otel_root_span_id ? `/ ${shortID(run.otel_root_span_id, 10)}` : ''}
                            </div>
                          </div>
                          <div class="rounded-md border border-gh-border-muted bg-gh-canvas px-3 py-2">
                            <div class="text-[10px] font-semibold uppercase text-gh-muted">Format &amp; Timing</div>
                            <div class="mt-0.5 font-mono text-[11px] text-gh-fg">
                              {run.trajectory_format} · {formatDurationMs(run.duration_ms)}
                            </div>
                          </div>
                        </div>

                        {#if run.summary_text}
                          <div class="rounded-md border border-gh-border-muted bg-gh-canvas p-3">
                            <div class="text-[10px] font-semibold uppercase text-gh-muted">Run Summary</div>
                            <p class="mt-1 whitespace-pre-wrap text-gh-fg">{run.summary_text}</p>
                          </div>
                        {/if}

                        {#if run.error_message}
                          <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle p-3 font-mono text-[11px] text-gh-danger">
                            {run.error_message}
                          </div>
                        {/if}

                        <div class="flex flex-wrap items-center justify-between gap-2">
                          <div class="flex flex-wrap items-center gap-2 font-mono text-[11px] text-gh-muted">
                            <span>run:{shortID(run.id, 12)}</span>
                            {#if run.intent_id}
                              {@const linkedIntent = intentMap[run.intent_id]}
                              <button
                                type="button"
                                onclick={() => jumpToIntent(run.intent_id)}
                                class="text-gh-accent hover:underline"
                              >
                                Intent {linkedIntent ? `#${linkedIntent.sequence_no} ${linkedIntent.title}` : shortID(run.intent_id, 8)}
                              </button>
                            {/if}
                            {#if parsedTrace.files && parsedTrace.files.length > 0}
                              <span>· Traced files: {parsedTrace.files.map((f) => f.path).filter(Boolean).slice(0, 4).join(', ')}</span>
                            {/if}
                          </div>
                          {#if run.trajectory_blob_sha256}
                            <button
                              type="button"
                              onclick={() =>
                                void previewBlob(
                                  `trajectory-${shortID(run.id, 8)}.jsonl`,
                                  run.trajectory_blob_sha256,
                                  'application/json'
                                )}
                              class="gh-btn-accent py-1 text-[11px]"
                            >
                              <Icons name="terminal" size={12} />
                              <span>Inspect Full Trajectory Blob</span>
                            </button>
                          {/if}
                        </div>
                      </div>
                    </td>
                  </tr>
                {/if}
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  {/if}

  <!-- ==================== SECTION B: VERIFICATION BUNDLES ==================== -->
  {#if subView === 'all' || subView === 'verifications'}
    <section class="gh-card" data-testid="runs-verifications-section">
      <div class="gh-card-header">
        <div class="flex items-center gap-2">
          <Icons name="shield-check" size={15} class="text-gh-success" />
          <span>Verification Bundles</span>
          <span class="gh-counter">{filteredVerifications.length}</span>
        </div>
        <span class="font-mono text-[11px] font-normal text-gh-muted">
          Cobertura coverage · SARIF diagnostics · Ed25519 in-toto DSSE v1
        </span>
      </div>

      {#if loading && verifications.length === 0}
        <div class="p-8 text-center text-xs text-gh-muted">Loading verification bundles…</div>
      {:else if filteredVerifications.length === 0}
        <div class="p-8 text-center text-xs text-gh-muted">
          No verification bundles recorded for <code class="font-mono">{owner}/{repo}</code> matching the current filters.
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="gh-table">
            <thead>
              <tr>
                <th class="w-8"></th>
                <th>Status</th>
                <th>Runner &amp; Network</th>
                <th>Change / Exit</th>
                <th>Tests</th>
                <th>Cobertura Coverage</th>
                <th>SARIF</th>
                <th>in-toto DSSE</th>
              </tr>
            </thead>
            <tbody>
              {#each filteredVerifications as bundle (bundle.id)}
                {@const norm = normalizeBundle(bundle)}
                {@const isOpen = Boolean(expandedBundleIds[bundle.id])}
                {@const verifyRes = verifyResults[bundle.id]}
                {@const diagErrors = (bundle.diagnostics ?? []).filter((d) => d.severity === 'error').length}
                {@const diagWarnings = (bundle.diagnostics ?? []).filter((d) => d.severity === 'warning').length}
                {@const covRate = bundle.coverage_report?.line_rate_pct ?? norm.coverageAfter}
                <tr
                  class="cursor-pointer {isOpen ? 'bg-gh-subtle/70' : ''}"
                  onclick={() => toggleBundleExpand(bundle.id)}
                  data-testid="runs-verify-row"
                >
                  <td>
                    <Icons name={isOpen ? 'chevron-down' : 'chevron-right'} size={13} class="text-gh-muted" />
                  </td>
                  <td>
                    <span class="gh-label border uppercase {statusBadgeClasses(bundle.status)}">
                      {bundle.status}
                    </span>
                  </td>
                  <td>
                    <div class="flex flex-wrap items-center gap-1">
                      <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[11px] text-gh-fg">
                        {bundle.runner_kind}
                      </span>
                      <span class="rounded border border-gh-border-muted bg-gh-canvas px-1.5 py-0.5 font-mono text-[10px] text-gh-muted">
                        net:{bundle.network_policy}
                      </span>
                    </div>
                  </td>
                  <td class="font-mono text-[11px]">
                    <div class="flex items-center gap-1.5">
                      {#if bundle.stack_id}
                        <button
                          type="button"
                          onclick={(e) => {
                            e.stopPropagation();
                            jumpToStackChange(bundle.stack_id, bundle.jj_change_id);
                          }}
                          class="text-gh-accent hover:underline"
                        >
                          {shortID(bundle.jj_change_id || bundle.change_id, 10)}
                        </button>
                      {:else}
                        <span>{shortID(bundle.jj_change_id || bundle.change_id, 10)}</span>
                      {/if}
                      <span class="text-gh-muted">· exit:{bundle.exit_code ?? '…'}</span>
                    </div>
                    <div class="text-[10px] text-gh-muted">{formatDurationMs(bundle.duration_ms)}</div>
                  </td>
                  <td class="font-mono text-[11px]">
                    <span class="font-semibold text-gh-fg">{norm.passed}/{norm.total}</span>
                    {#if norm.failed > 0}
                      <span class="ml-1 text-gh-danger">({norm.failed} fail)</span>
                    {/if}
                  </td>
                  <td>
                    {#if covRate !== null && covRate !== undefined}
                      <span
                        class="gh-pill font-mono {covRate >= 80
                          ? 'gh-pill-success'
                          : covRate >= 50
                            ? 'gh-pill-attention'
                            : 'gh-pill-danger'}"
                      >
                        {covRate.toFixed(1)}%
                        {#if norm.coverageDeltaPct !== null}
                          <span>({norm.coverageDeltaPct >= 0 ? '+' : ''}{norm.coverageDeltaPct.toFixed(1)}%)</span>
                        {/if}
                      </span>
                    {:else}
                      <span class="text-gh-muted">—</span>
                    {/if}
                  </td>
                  <td>
                    {#if (bundle.diagnostics?.length ?? 0) > 0}
                      <div class="flex flex-wrap items-center gap-1 font-mono">
                        {#if diagErrors > 0}
                          <span class="gh-pill gh-pill-danger">{diagErrors} err</span>
                        {/if}
                        {#if diagWarnings > 0}
                          <span class="gh-pill gh-pill-attention">{diagWarnings} warn</span>
                        {/if}
                        {#if diagErrors === 0 && diagWarnings === 0}
                          <span class="gh-pill gh-pill-accent">{bundle.diagnostics?.length} note</span>
                        {/if}
                      </div>
                    {:else}
                      <span class="gh-pill gh-pill-success">0 issues</span>
                    {/if}
                  </td>
                  <td>
                    {#if bundle.attestation_blob_sha256}
                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="gh-pill gh-pill-done font-mono">DSSE v1</span>
                        {#if verifyRes}
                          <span class="gh-pill {verifyRes.valid ? 'gh-pill-success' : 'gh-pill-danger'}">
                            {verifyRes.valid ? 'Verified' : 'Invalid'}
                          </span>
                        {/if}
                      </div>
                    {:else}
                      <span class="text-gh-muted">Unsigned</span>
                    {/if}
                  </td>
                </tr>

                {#if isOpen}
                  <tr class="runs-drawer-row">
                    <td colspan="8" class="p-0">
                      <div class="space-y-3 border-t border-gh-border-muted bg-gh-subtle/50 p-4 text-xs" data-testid="runs-verify-inspector">
                        <!-- Command & Metadata -->
                        <div class="flex flex-wrap items-center justify-between gap-2">
                          <div class="flex flex-wrap items-center gap-2 font-mono text-[11px] text-gh-muted">
                            <span>bundle:{shortID(bundle.id, 10)}</span>
                            <span>· tree:{shortID(bundle.tree_sha, 10)}</span>
                            {#if bundle.environment_digest}
                              <span>· env:{shortID(bundle.environment_digest, 10)}</span>
                            {/if}
                            {#if norm.cacheHitRatio !== null}
                              <span class="gh-pill gh-pill-accent">
                                Dagger cache {Math.round(norm.cacheHitRatio * 100)}%
                              </span>
                            {/if}
                          </div>
                          {#if bundle.external_run_url}
                            <a
                              href={bundle.external_run_url}
                              target="_blank"
                              rel="noopener noreferrer"
                              class="inline-flex items-center gap-1 text-gh-accent hover:underline"
                            >
                              <span>External CI Run</span>
                              <Icons name="external" size={12} />
                            </a>
                          {/if}
                        </div>

                        {#if bundle.command && bundle.command.length > 0}
                          <div class="rounded border border-gh-border bg-gh-canvas px-3 py-1.5 font-mono text-[11px] text-gh-fg">
                            $ {bundle.command.join(' ')}
                          </div>
                        {/if}

                        <!-- in-toto DSSE Attestation Strip -->
                        {#if bundle.attestation_blob_sha256}
                          <div class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-gh-done-border bg-gh-done-subtle/70 px-3 py-2">
                            <div class="flex flex-wrap items-center gap-2">
                              <Icons name="shield-check" size={14} class="text-gh-done" />
                              <span class="font-semibold text-gh-done">
                                {bundle.attestation_format || 'in_toto_dsse_v1'}
                              </span>
                              <code class="font-mono text-[11px] text-gh-muted">
                                sha256:{shortID(bundle.attestation_blob_sha256, 12)}
                              </code>
                              {#if verifyRes}
                                <span
                                  data-testid="runs-dsse-verify-badge"
                                  class="gh-label border {verifyRes.valid
                                    ? 'border-gh-success-border bg-gh-success-subtle text-gh-success'
                                    : 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger'}"
                                >
                                  {verifyRes.valid
                                    ? `Ed25519 Verified (${shortID(verifyRes.key_id, 10)})`
                                    : `Invalid: ${verifyRes.detail || 'signature mismatch'}`}
                                </span>
                              {/if}
                            </div>
                            <div class="flex items-center gap-1.5">
                              <button
                                type="button"
                                disabled={loadingAttestation}
                                onclick={() => void handleInspectDSSE(bundle.id)}
                                class="gh-btn py-0.5 text-[11px]"
                                data-testid="runs-inspect-dsse-btn"
                              >
                                Inspect DSSE Envelope
                              </button>
                              <button
                                type="button"
                                disabled={verifyingBundleId === bundle.id}
                                onclick={() => void handleVerifyAttestation(bundle.id)}
                                class="gh-btn-primary py-0.5 text-[11px]"
                                data-testid="runs-verify-dsse-btn"
                              >
                                {verifyingBundleId === bundle.id ? 'Verifying…' : 'Verify Ed25519 Signature'}
                              </button>
                            </div>
                          </div>
                        {/if}

                        <!-- Expandable Cobertura Coverage Report -->
                        {#if bundle.coverage_report}
                          {@const cov = bundle.coverage_report}
                          {@const covOpen = expandedCovIds[bundle.id] ?? true}
                          <div class="rounded-md border border-gh-border bg-gh-canvas p-3">
                            <div class="flex flex-wrap items-center justify-between gap-2">
                              <button
                                type="button"
                                onclick={() => toggleCovExpand(bundle.id)}
                                class="flex items-center gap-1.5 font-semibold text-gh-fg"
                              >
                                <Icons name={covOpen ? 'chevron-down' : 'chevron-right'} size={13} class="text-gh-muted" />
                                <span>Cobertura Coverage Report</span>
                                {#if cov.format}
                                  <span class="font-mono text-[10px] font-normal text-gh-muted">({cov.format})</span>
                                {/if}
                              </button>
                              <span class="font-mono text-xs font-semibold text-gh-fg">
                                {cov.line_rate_pct.toFixed(1)}%
                                <span class="font-normal text-gh-muted">({cov.covered_lines}/{cov.total_lines} lines)</span>
                              </span>
                            </div>
                            <div class="gh-progress mt-2">
                              <div
                                class="gh-progress-bar {cov.line_rate_pct >= 80
                                  ? 'runs-bar-success'
                                  : cov.line_rate_pct >= 50
                                    ? 'runs-bar-attention'
                                    : 'runs-bar-danger'}"
                                style="width: {Math.max(0, Math.min(100, cov.line_rate_pct))}%"
                              ></div>
                            </div>
                            {#if covOpen && cov.files && cov.files.length > 0}
                              <div class="mt-3 max-h-48 space-y-1.5 overflow-y-auto">
                                {#each cov.files as fc (fc.path)}
                                  <div class="flex items-center gap-2 font-mono text-[11px]">
                                    <span class="min-w-0 flex-1 truncate text-gh-fg" title={fc.path}>{fc.path}</span>
                                    <div class="h-1.5 w-24 shrink-0 overflow-hidden rounded-full bg-gh-inset">
                                      <div
                                        class="h-full {fc.line_rate_pct >= 80
                                          ? 'runs-bar-success'
                                          : fc.line_rate_pct >= 50
                                            ? 'runs-bar-attention'
                                            : 'runs-bar-danger'}"
                                        style="width: {Math.max(0, Math.min(100, fc.line_rate_pct))}%"
                                      ></div>
                                    </div>
                                    <span class="w-20 shrink-0 text-right text-gh-muted">
                                      {fc.line_rate_pct.toFixed(0)}% ({fc.lines_covered}/{fc.lines_total})
                                    </span>
                                  </div>
                                {/each}
                              </div>
                            {/if}
                          </div>
                        {/if}

                        <!-- Expandable SARIF Diagnostics -->
                        {#if bundle.diagnostics && bundle.diagnostics.length > 0}
                          {@const sarifOpen = expandedSarifIds[bundle.id] ?? true}
                          <div class="rounded-md border border-gh-border bg-gh-canvas p-3">
                            <div class="flex flex-wrap items-center justify-between gap-2">
                              <button
                                type="button"
                                onclick={() => toggleSarifExpand(bundle.id)}
                                class="flex items-center gap-1.5 font-semibold text-gh-fg"
                              >
                                <Icons name={sarifOpen ? 'chevron-down' : 'chevron-right'} size={13} class="text-gh-muted" />
                                <span>SARIF Diagnostics ({bundle.diagnostics.length})</span>
                              </button>
                              <div class="flex items-center gap-1.5 font-mono text-[10px]">
                                {#if diagErrors > 0}
                                  <span class="gh-pill gh-pill-danger">{diagErrors} errors</span>
                                {/if}
                                {#if diagWarnings > 0}
                                  <span class="gh-pill gh-pill-attention">{diagWarnings} warnings</span>
                                {/if}
                              </div>
                            </div>
                            {#if sarifOpen}
                              <div class="mt-2.5 max-h-52 space-y-1.5 overflow-y-auto">
                                {#each bundle.diagnostics as diag, idx (`${bundle.id}-d-${idx}`)}
                                  <div class="rounded border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-1.5 text-[11px]">
                                    <div class="flex flex-wrap items-center gap-1.5 font-mono">
                                      <span class="gh-label border uppercase {statusBadgeClasses(diag.severity)}">
                                        {diag.severity}
                                      </span>
                                      <span class="font-semibold text-gh-fg">{diag.path}:{diag.start_line}</span>
                                      {#if diag.code}
                                        <span class="text-gh-muted">[{diag.code}]</span>
                                      {/if}
                                      {#if diag.source}
                                        <span class="text-gh-muted">({diag.source})</span>
                                      {/if}
                                    </div>
                                    <p class="mt-1 text-gh-fg">{diag.message}</p>
                                  </div>
                                {/each}
                              </div>
                            {/if}
                          </div>
                        {/if}

                        <!-- Failed Tests -->
                        {#if norm.failedTests.length > 0}
                          <div class="space-y-1 rounded-md border border-gh-danger-border bg-gh-danger-subtle p-2.5">
                            <div class="font-semibold text-gh-danger">Failed Tests ({norm.failedTests.length})</div>
                            {#each norm.failedTests as ft (ft.name)}
                              <div class="font-mono text-[11px] text-gh-danger">
                                <strong>{ft.name}</strong>: {ft.message}
                              </div>
                            {/each}
                          </div>
                        {/if}

                        <!-- Logs & Artifacts -->
                        {#if bundle.stdout_blob_sha256 || bundle.stderr_blob_sha256 || (bundle.artifacts?.length ?? 0) > 0}
                          <div class="flex flex-wrap items-center gap-2 pt-1">
                            {#if bundle.stdout_blob_sha256}
                              <button
                                type="button"
                                onclick={() => void previewBlob('stdout.log', bundle.stdout_blob_sha256, 'text/plain')}
                                class="gh-btn py-1 font-mono text-[11px]"
                              >
                                <Icons name="terminal" size={12} />
                                <span>stdout.log</span>
                              </button>
                            {/if}
                            {#if bundle.stderr_blob_sha256}
                              <button
                                type="button"
                                onclick={() => void previewBlob('stderr.log', bundle.stderr_blob_sha256, 'text/plain')}
                                class="gh-btn py-1 font-mono text-[11px]"
                              >
                                <Icons name="terminal" size={12} />
                                <span>stderr.log</span>
                              </button>
                            {/if}
                            {#each bundle.artifacts ?? [] as art (art.blob_sha256 + art.kind)}
                              <button
                                type="button"
                                onclick={() => void previewBlob(art.kind, art.blob_sha256, art.mime_type)}
                                class="gh-btn py-1 font-mono text-[11px] text-gh-accent"
                              >
                                <Icons
                                  name={isImageMimeType(art.mime_type)
                                    ? 'eye'
                                    : isTextMimeType(art.mime_type)
                                      ? 'file'
                                      : 'download'}
                                  size={12}
                                />
                                <span>{art.kind} ({formatBytes(art.size_bytes)})</span>
                              </button>
                            {/each}
                          </div>
                        {/if}
                      </div>
                    </td>
                  </tr>
                {/if}
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  {/if}

  <!-- ==================== TRAJECTORY & ARTIFACT PREVIEW DRAWER ==================== -->
  {#if blobTitle}
    <section class="gh-card" data-testid="runs-blob-drawer">
      <div class="gh-card-header flex-wrap">
        <div class="flex items-center gap-2 font-mono text-xs text-gh-accent">
          <Icons name={blobMode === 'image' ? 'eye' : blobMode === 'binary' ? 'download' : 'terminal'} size={14} />
          <span>{blobTitle}</span>
          <span class="gh-pill font-mono font-normal">{blobMime}</span>
        </div>
        <div class="flex items-center gap-1.5">
          {#if blobMode === 'text' && blobText}
            <button type="button" onclick={() => void copyBlobText()} class="gh-btn py-0.5 text-[11px]">
              <Icons name={copiedBlob ? 'check' : 'copy'} size={12} />
              <span>{copiedBlob ? 'Copied' : 'Copy'}</span>
            </button>
          {/if}
          {#if blobSha}
            <button type="button" onclick={() => void downloadActiveBlob()} class="gh-btn py-0.5 text-[11px]">
              <Icons name="download" size={12} />
              <span>Download</span>
            </button>
          {/if}
          <button type="button" onclick={closeBlobDrawer} class="gh-btn py-0.5 text-[11px]">
            <Icons name="x" size={12} />
            <span>Close</span>
          </button>
        </div>
      </div>

      <div class="p-4">
        {#if blobLoading}
          <p class="font-mono text-xs text-gh-muted">Loading authenticated content-addressed blob…</p>
        {:else if blobError}
          <p class="font-mono text-xs text-gh-danger">{blobError}</p>
        {:else if blobMode === 'image' && blobImageUrl}
          <div class="flex flex-col items-center rounded-md border border-gh-border-muted bg-gh-subtle p-3">
            <img
              src={blobImageUrl}
              alt={blobTitle}
              class="max-h-[440px] max-w-full rounded border border-gh-border object-contain"
            />
          </div>
        {:else if blobMode === 'binary'}
          <div class="flex flex-wrap items-center justify-between gap-3 rounded-md border border-gh-border-muted bg-gh-subtle p-4 text-xs">
            <div>
              <div class="font-semibold text-gh-fg">Binary artifact ({blobMime})</div>
              <div class="mt-0.5 text-gh-muted">Use authenticated download to inspect locally.</div>
            </div>
            <button type="button" onclick={() => void downloadActiveBlob()} class="gh-btn-primary">
              <Icons name="download" size={13} />
              <span>Download Artifact</span>
            </button>
          </div>
        {:else}
          <pre class="runs-code-viewer" data-testid="runs-blob-text-preview"><code>{blobText}</code></pre>
        {/if}
      </div>
    </section>
  {/if}
</div>

<!-- ==================== DSSE ENVELOPE INSPECTOR MODAL ==================== -->
{#if inspectedAttestation}
  <div class="gh-modal-backdrop" data-testid="runs-dsse-modal">
    <button
      type="button"
      aria-label="Close DSSE envelope modal"
      onclick={() => (inspectedAttestation = null)}
      class="fixed inset-0 cursor-default bg-transparent"
    ></button>
    <div
      role="dialog"
      aria-modal="true"
      aria-label="in-toto DSSE Attestation Envelope"
      class="gh-modal gh-modal-lg relative z-10"
    >
      <div class="gh-card-header">
        <div class="flex items-center gap-2 font-mono text-xs text-gh-done">
          <Icons name="shield-check" size={15} />
          <span>in-toto DSSE Envelope · {inspectedAttestation.attestation_format}</span>
        </div>
        <button
          type="button"
          onclick={() => (inspectedAttestation = null)}
          aria-label="Close"
          class="gh-btn-ghost"
        >
          <Icons name="x" size={14} />
        </button>
      </div>
      <div class="space-y-3 p-4 text-xs">
        <div class="flex flex-wrap items-center justify-between gap-2 font-mono text-[11px] text-gh-muted">
          <span>bundle: {inspectedAttestation.bundle_id}</span>
          <span>sha256: {shortID(inspectedAttestation.attestation_blob_sha256, 16)}</span>
        </div>
        {#if inspectedAttestation.statement}
          <div>
            <div class="mb-1 text-[11px] font-semibold uppercase text-gh-muted">Decoded in-toto Statement</div>
            <pre class="runs-code-viewer"><code>{JSON.stringify(inspectedAttestation.statement, null, 2)}</code></pre>
          </div>
        {/if}
        <div>
          <div class="mb-1 text-[11px] font-semibold uppercase text-gh-muted">Raw DSSE Envelope &amp; Signatures</div>
          <pre class="runs-code-viewer"><code>{JSON.stringify(inspectedAttestation.envelope, null, 2)}</code></pre>
        </div>
      </div>
    </div>
  </div>
{/if}

<style>
  .runs-drawer-row:hover {
    background-color: transparent !important;
  }

  .runs-bar-success {
    background-color: var(--success-emphasis);
  }

  .runs-bar-attention {
    background-color: var(--attention-emphasis);
  }

  .runs-bar-danger {
    background-color: var(--danger-emphasis);
  }

  .runs-code-viewer {
    margin: 0;
    max-height: 360px;
    overflow: auto;
    padding: 12px 14px;
    border-radius: var(--gh-rounded-md);
    border: 1px solid var(--border-default);
    background-color: var(--canvas-inset);
    color: var(--fg-default);
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 11.5px;
    line-height: 1.55;
    white-space: pre-wrap;
    word-break: break-word;
  }
</style>
