<script lang="ts">
  import type { AgentRun, RunnerKind, VerificationBundle } from '../types';
  import {
    formatDurationMs,
    formatTokens,
    formatUSD,
    formatUTC,
    normalizeBundle,
    parseJSONSafe,
    shortID,
    statusBadgeClasses
  } from '../format';

  interface Props {
    owner: string;
    repo: string;
    stackId: string;
    jjChangeId: string;
    revisionId: string;
    verifications: VerificationBundle[];
    agentRuns: AgentRun[];
    triggeringVerification: boolean;
    onTriggerVerification: (runnerKind: RunnerKind, targetSuite: string) => Promise<void>;
    onLoadBlob: (sha256: string) => Promise<string>;
  }

  let {
    owner,
    repo,
    stackId,
    jjChangeId,
    revisionId,
    verifications,
    agentRuns,
    triggeringVerification,
    onTriggerVerification,
    onLoadBlob
  }: Props = $props();

  let runnerKind = $state<RunnerKind>('rootless_container');
  let targetSuite = $state('default');
  let activeBlobTitle = $state<string | null>(null);
  let activeBlobContent = $state<string>('');
  let blobLoading = $state(false);
  let blobError = $state<string | null>(null);

  async function handleTrigger(e: SubmitEvent) {
    e.preventDefault();
    await onTriggerVerification(runnerKind, targetSuite.trim() || 'default');
  }

  async function inspectBlob(label: string, sha256?: string | null) {
    if (!sha256) return;
    activeBlobTitle = `${label} (${shortID(sha256, 12)})`;
    activeBlobContent = '';
    blobError = null;
    blobLoading = true;
    try {
      activeBlobContent = await onLoadBlob(sha256);
    } catch (err) {
      blobError = err instanceof Error ? err.message : 'Failed to load blob';
    } finally {
      blobLoading = false;
    }
  }
</script>

<div class="grid grid-cols-1 gap-4 xl:grid-cols-2">
  <!-- VerificationBundle Evidence Cards -->
  <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="verification-panel">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h3 class="text-sm font-semibold text-slate-900 dark:text-white">VerificationBundle Evidence</h3>
        <p class="text-xs text-slate-500 dark:text-slate-400">
          Reproducible sandbox proof bound to <code class="font-mono">{owner}/{repo}</code> · <code class="font-mono">{jjChangeId}</code>
        </p>
      </div>
      <span class="font-mono text-[11px] text-slate-400">stack:{shortID(stackId)} rev:{shortID(revisionId)}</span>
    </div>

    <!-- Trigger Verification Form -->
    <form onsubmit={handleTrigger} class="mt-3 flex flex-wrap items-center gap-2 rounded-md border border-slate-200 bg-slate-50 p-2.5 dark:border-slate-800 dark:bg-slate-950" data-testid="trigger-verify-form">
      <select
        bind:value={runnerKind}
        data-testid="verify-runner-select"
        aria-label="Verification runner kind"
        class="rounded-md border border-slate-300 bg-white px-2 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-900"
      >
        <option value="rootless_container">rootless_container</option>
        <option value="dagger">dagger</option>
        <option value="external_webhook">external_webhook</option>
      </select>
      <input
        type="text"
        bind:value={targetSuite}
        data-testid="verify-suite-input"
        placeholder="default"
        aria-label="Verification target suite"
        class="w-32 rounded-md border border-slate-300 bg-white px-2.5 py-1.5 font-mono text-xs dark:border-slate-700 dark:bg-slate-900"
      />
      <button
        type="submit"
        disabled={triggeringVerification}
        data-testid="trigger-verify-btn"
        class="rounded-md bg-sky-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-sky-500 disabled:opacity-50"
      >
        {triggeringVerification ? 'Triggering...' : 'Trigger Verification'}
      </button>
    </form>

    {#if verifications.length === 0}
      <div class="mt-3 rounded-md border border-dashed border-slate-300 p-4 text-center text-xs text-slate-500 dark:border-slate-700 dark:text-slate-400">
        No VerificationBundle recorded for this Change yet.
      </div>
    {:else}
      <div class="mt-3 space-y-3">
        {#each verifications as bundle (bundle.id)}
          {@const norm = normalizeBundle(bundle)}
          <div class="rounded-md border border-slate-200 bg-slate-50/70 p-3 text-xs dark:border-slate-800 dark:bg-slate-950/70" data-testid="verification-bundle-card">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-1.5">
                <span data-testid="verification-status-badge" class="rounded border px-2 py-0.5 font-semibold uppercase {statusBadgeClasses(bundle.status)}">
                  {bundle.status}
                </span>
                <span class="rounded border border-slate-300 bg-white px-2 py-0.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-900">
                  {bundle.runner_kind}
                </span>
                <span class="rounded border border-slate-300 bg-white px-2 py-0.5 font-mono text-[11px] dark:border-slate-700 dark:bg-slate-900">
                  net:{bundle.network_policy}
                </span>
                {#if norm.isFlaky}
                  <span class="rounded border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                    flaky ({Math.round(norm.flakyConfidence * 100)}%)
                  </span>
                {/if}
              </div>
              <div class="font-mono text-[11px] text-slate-500">
                exit:{bundle.exit_code ?? 'pending'} · {formatDurationMs(bundle.duration_ms)}
              </div>
            </div>

            <!-- Metrics Grid -->
            <div class="mt-2.5 grid grid-cols-2 gap-2 sm:grid-cols-4">
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="text-[10px] uppercase text-slate-400">Tests Passed</div>
                <div class="mt-0.5 font-mono text-sm font-semibold text-slate-900 dark:text-white" data-testid="verification-tests-passed">
                  {norm.passed}/{norm.total}
                  {#if norm.failed > 0}
                    <span class="text-xs text-rose-500">({norm.failed} fail)</span>
                  {/if}
                </div>
              </div>
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="text-[10px] uppercase text-slate-400">Coverage Delta</div>
                <div class="mt-0.5 font-mono text-sm font-semibold text-slate-900 dark:text-white" data-testid="verification-coverage-delta">
                  {#if norm.coverageAvailable && norm.coverageDeltaPct !== null}
                    {norm.coverageDeltaPct >= 0 ? '+' : ''}{norm.coverageDeltaPct.toFixed(1)}%
                  {:else}
                    —
                  {/if}
                </div>
              </div>
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="text-[10px] uppercase text-slate-400">Dagger Cache</div>
                <div class="mt-0.5 font-mono text-sm font-semibold text-slate-900 dark:text-white">
                  {norm.cacheHitRatio !== null ? `${Math.round(norm.cacheHitRatio * 100)}%` : '—'}
                </div>
              </div>
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="text-[10px] uppercase text-slate-400">Tree SHA</div>
                <div class="mt-0.5 font-mono text-xs text-slate-700 dark:text-slate-300">
                  {shortID(bundle.tree_sha, 10)}
                </div>
              </div>
            </div>

            {#if bundle.command && bundle.command.length > 0}
              <div class="mt-2 font-mono text-[11px] text-slate-600 dark:text-slate-400">
                $ {bundle.command.join(' ')}
              </div>
            {/if}

            {#if norm.staticChecks.length > 0}
              <div class="mt-2 flex flex-wrap gap-1.5">
                {#each norm.staticChecks as check (`${bundle.id}-${check.tool}`)}
                  <span class="rounded border px-2 py-0.5 font-mono text-[11px] {statusBadgeClasses(check.status)}">
                    {check.tool}: {check.status} ({check.findings_count})
                  </span>
                {/each}
              </div>
            {/if}

            {#if norm.failedTests.length > 0}
              <div class="mt-2 space-y-1 rounded border border-rose-500/30 bg-rose-500/5 p-2">
                {#each norm.failedTests as ft (ft.name)}
                  <div class="font-mono text-[11px] text-rose-700 dark:text-rose-300">
                    <strong>{ft.name}</strong>: {ft.message}
                  </div>
                {/each}
              </div>
            {/if}

            <!-- Log / Artifact Blob Loaders -->
            <div class="mt-2.5 flex flex-wrap items-center gap-2">
              {#if bundle.stdout_blob_sha256}
                <button
                  type="button"
                  data-testid="view-stdout-blob-btn"
                  onclick={() => inspectBlob('stdout.log', bundle.stdout_blob_sha256)}
                  class="rounded border border-slate-300 bg-white px-2 py-1 font-mono text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
                >
                  Preview stdout blob
                </button>
              {/if}
              {#if bundle.stderr_blob_sha256}
                <button
                  type="button"
                  data-testid="view-stderr-blob-btn"
                  onclick={() => inspectBlob('stderr.log', bundle.stderr_blob_sha256)}
                  class="rounded border border-slate-300 bg-white px-2 py-1 font-mono text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
                >
                  Preview stderr blob
                </button>
              {/if}
              {#each bundle.artifacts ?? [] as art (art.blob_sha256 + art.kind)}
                <button
                  type="button"
                  onclick={() => inspectBlob(art.kind, art.blob_sha256)}
                  class="rounded border border-slate-300 bg-white px-2 py-1 font-mono text-[11px] text-sky-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-sky-300 dark:hover:bg-slate-800"
                >
                  {art.kind} ({art.size_bytes} B)
                </button>
              {/each}
            </div>
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <!-- AgentRun OTel GenAI Trajectory Timeline -->
  <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="agent-runs-panel">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h3 class="text-sm font-semibold text-slate-900 dark:text-white">AgentRun OTel GenAI Timeline</h3>
        <p class="text-xs text-slate-500 dark:text-slate-400">
          Token usage (`input_tokens` includes `cache_read_tokens`), cost &amp; trace spans
        </p>
      </div>
      <span class="font-mono text-xs text-slate-500">{agentRuns.length} run(s)</span>
    </div>

    {#if agentRuns.length === 0}
      <div class="mt-3 rounded-md border border-dashed border-slate-300 p-4 text-center text-xs text-slate-500 dark:border-slate-700 dark:text-slate-400">
        No AgentRun telemetry attached to this Change.
      </div>
    {:else}
      <div class="mt-3 space-y-3">
        {#each agentRuns as run (run.id)}
          {@const parsedTrace = parseJSONSafe<{ tool?: { name?: string }; files?: Array<{ path?: string }> }>(run.agent_trace_json, {})}
          <div class="rounded-md border border-slate-200 bg-slate-50/70 p-3 text-xs dark:border-slate-800 dark:bg-slate-950/70" data-testid="agent-run-card">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="rounded border px-2 py-0.5 font-semibold uppercase {statusBadgeClasses(run.status)}">
                  {run.status}
                </span>
                <span class="font-mono font-medium text-slate-900 dark:text-slate-100">
                  {run.gen_ai_provider}/{run.gen_ai_request_model}
                </span>
              </div>
              <span class="font-mono text-[11px] text-slate-500">
                {formatDurationMs(run.duration_ms)} · {formatUTC(run.started_at)}
              </span>
            </div>

            <div class="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-4 font-mono">
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="font-sans text-[10px] uppercase text-slate-400">Input (incl. cache)</div>
                <div class="mt-0.5 font-semibold text-slate-900 dark:text-white">{formatTokens(run.input_tokens)}</div>
              </div>
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="font-sans text-[10px] uppercase text-slate-400">Output Tokens</div>
                <div class="mt-0.5 font-semibold text-slate-900 dark:text-white">{formatTokens(run.output_tokens)}</div>
              </div>
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="font-sans text-[10px] uppercase text-slate-400">Cache Read</div>
                <div class="mt-0.5 font-semibold text-slate-900 dark:text-white">{formatTokens(run.cache_read_tokens)}</div>
              </div>
              <div class="rounded border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-slate-900">
                <div class="font-sans text-[10px] uppercase text-slate-400">Est. Cost</div>
                <div class="mt-0.5 font-semibold text-emerald-700 dark:text-emerald-300">{formatUSD(run.cost_usd)}</div>
              </div>
            </div>

            {#if run.summary_text}
              <p class="mt-2 whitespace-pre-wrap text-slate-700 dark:text-slate-300">{run.summary_text}</p>
            {/if}
            {#if run.error_message}
              <p class="mt-1.5 rounded border border-rose-500/30 bg-rose-500/10 p-2 font-mono text-[11px] text-rose-700 dark:text-rose-300">
                {run.error_message}
              </p>
            {/if}

            <div class="mt-2 flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-2 font-mono text-[11px] text-slate-500">
                {#if run.otel_trace_id}
                  <span>trace:{shortID(run.otel_trace_id, 16)}</span>
                {/if}
                {#if parsedTrace.files && parsedTrace.files.length > 0}
                  <span>trace files:{parsedTrace.files.length}</span>
                {/if}
              </div>
              {#if run.trajectory_blob_sha256}
                <button
                  type="button"
                  data-testid="view-trajectory-blob-btn"
                  onclick={() => inspectBlob('trajectory', run.trajectory_blob_sha256)}
                  class="rounded border border-slate-300 bg-white px-2 py-1 font-mono text-[11px] text-sky-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-sky-300 dark:hover:bg-slate-800"
                >
                  Preview trajectory ({run.trajectory_size_bytes} B)
                </button>
              {/if}
            </div>
          </div>
        {/each}
      </div>
    {/if}
  </section>
</div>

{#if activeBlobTitle}
  <div class="mt-4 rounded-lg border border-slate-300 bg-slate-950 p-3 text-slate-100 shadow-sm dark:border-slate-700">
    <div class="flex items-center justify-between gap-2 border-b border-slate-800 pb-2">
      <span class="font-mono text-xs font-semibold text-sky-400">{activeBlobTitle}</span>
      <button
        type="button"
        onclick={() => (activeBlobTitle = null)}
        class="rounded border border-slate-700 px-2 py-0.5 text-xs text-slate-300 hover:bg-slate-800"
      >
        Close
      </button>
    </div>
    {#if blobLoading}
      <p class="py-3 font-mono text-xs text-slate-400">Loading content-addressed blob...</p>
    {:else if blobError}
      <p class="py-3 font-mono text-xs text-rose-400">{blobError}</p>
    {:else}
      <pre data-testid="blob-log-preview" class="mt-2 max-h-80 overflow-auto font-mono text-xs leading-relaxed text-slate-200">{activeBlobContent || '(empty blob)'}</pre>
    {/if}
  </div>
{/if}
