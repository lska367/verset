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
  import Icons from './Icons.svelte';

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

  const summaryState = $derived.by(() => {
    if (verifications.length === 0) return 'none';
    if (verifications.some((v) => v.status === 'failed')) return 'failed';
    if (verifications.some((v) => v.status === 'pending')) return 'pending';
    if (verifications.some((v) => v.status === 'flaky')) return 'flaky';
    return 'passed';
  });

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
  <!-- GitHub Checks-style VerificationBundle Box -->
  <section class="gh-box overflow-hidden" data-testid="verification-panel">
    <div class="gh-box-header flex items-start justify-between gap-2 px-4 py-2.5">
      <div class="flex min-w-0 flex-1 items-start gap-2">
        <span class="mt-0.5 shrink-0">
          {#if summaryState === 'passed'}
            <Icons name="check-circle" size={16} class="text-gh-success" />
          {:else if summaryState === 'failed'}
            <Icons name="x-circle" size={16} class="text-gh-danger" />
          {:else if summaryState === 'flaky' || summaryState === 'pending'}
            <Icons name="alert" size={16} class="text-gh-attention" />
          {:else}
            <Icons name="clock" size={16} class="text-gh-muted" />
          {/if}
        </span>
        <div class="min-w-0">
          <h3 class="text-xs font-semibold text-gh-fg">
            {#if summaryState === 'passed'}
              All verification checks passed
            {:else if summaryState === 'failed'}
              Verification checks reported failures
            {:else if summaryState === 'flaky'}
              Verification passed with flaky warnings
            {:else if summaryState === 'pending'}
              Verification checks in progress
            {:else}
              VerificationBundle Checks
            {/if}
          </h3>
          <p class="truncate font-mono text-[11px] text-gh-muted">
            {owner}/{repo} · {shortID(jjChangeId, 16)} · rev:{shortID(revisionId, 8)}
          </p>
        </div>
      </div>
      <span class="gh-counter shrink-0">{verifications.length}</span>
    </div>

    <!-- Trigger Verification Toolbar -->
    <form
      onsubmit={handleTrigger}
      class="flex flex-wrap items-center gap-2 border-b border-gh-border-muted bg-gh-subtle/60 px-4 py-2.5"
      data-testid="trigger-verify-form"
    >
      <select
        bind:value={runnerKind}
        data-testid="verify-runner-select"
        aria-label="Verification runner kind"
        class="gh-input"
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
        class="gh-input w-28 font-mono"
      />
      <button
        type="submit"
        disabled={triggeringVerification}
        data-testid="trigger-verify-btn"
        class="gh-btn ml-auto"
      >
        <Icons name="terminal" size={13} class="text-gh-muted" />
        <span>{triggeringVerification ? 'Triggering…' : 'Trigger Verification'}</span>
      </button>
    </form>

    {#if verifications.length === 0}
      <div class="p-6 text-center text-xs text-gh-muted">
        No VerificationBundle recorded for <code class="font-mono">stack:{shortID(stackId)}</code> yet.
      </div>
    {:else}
      <div class="divide-y divide-gh-border-muted">
        {#each verifications as bundle (bundle.id)}
          {@const norm = normalizeBundle(bundle)}
          <div class="p-4 text-xs" data-testid="verification-bundle-card">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-1.5">
                <span data-testid="verification-status-badge" class="gh-label border uppercase {statusBadgeClasses(bundle.status)}">
                  {bundle.status}
                </span>
                <span class="rounded border border-gh-border bg-gh-subtle px-2 py-0.5 font-mono text-[11px] text-gh-fg">
                  {bundle.runner_kind}
                </span>
                <span class="rounded border border-gh-border bg-gh-subtle px-2 py-0.5 font-mono text-[11px] text-gh-muted">
                  net:{bundle.network_policy}
                </span>
                {#if norm.isFlaky}
                  <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">
                    flaky ({Math.round(norm.flakyConfidence * 100)}%)
                  </span>
                {/if}
              </div>
              <div class="font-mono text-[11px] text-gh-muted">
                exit:{bundle.exit_code ?? 'pending'} · {formatDurationMs(bundle.duration_ms)}
              </div>
            </div>

            <!-- Compact Primer Metrics Row -->
            <div class="mt-3 grid grid-cols-2 gap-2 sm:grid-cols-4">
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Tests Passed</div>
                <div class="mt-0.5 font-mono text-sm font-semibold text-gh-fg" data-testid="verification-tests-passed">
                  {norm.passed}/{norm.total}
                  {#if norm.failed > 0}
                    <span class="text-xs text-gh-danger">({norm.failed} fail)</span>
                  {/if}
                </div>
              </div>
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Coverage Delta</div>
                <div class="mt-0.5 font-mono text-sm font-semibold text-gh-fg" data-testid="verification-coverage-delta">
                  {#if norm.coverageAvailable && norm.coverageDeltaPct !== null}
                    {norm.coverageDeltaPct >= 0 ? '+' : ''}{norm.coverageDeltaPct.toFixed(1)}%
                  {:else}
                    —
                  {/if}
                </div>
              </div>
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Dagger Cache</div>
                <div class="mt-0.5 font-mono text-sm font-semibold text-gh-fg">
                  {norm.cacheHitRatio !== null ? `${Math.round(norm.cacheHitRatio * 100)}%` : '—'}
                </div>
              </div>
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Tree SHA</div>
                <div class="mt-0.5 font-mono text-xs font-medium text-gh-fg">
                  {shortID(bundle.tree_sha, 10)}
                </div>
              </div>
            </div>

            {#if bundle.command && bundle.command.length > 0}
              <div class="mt-2.5 rounded border border-gh-border-muted bg-gh-subtle px-2.5 py-1.5 font-mono text-[11px] text-gh-muted">
                $ {bundle.command.join(' ')}
              </div>
            {/if}

            {#if norm.staticChecks.length > 0}
              <div class="mt-2.5 flex flex-wrap gap-1.5">
                {#each norm.staticChecks as check (`${bundle.id}-${check.tool}`)}
                  <span class="gh-label border font-mono {statusBadgeClasses(check.status)}">
                    {check.tool}: {check.status} ({check.findings_count})
                  </span>
                {/each}
              </div>
            {/if}

            {#if norm.failedTests.length > 0}
              <div class="mt-2.5 space-y-1 rounded-md border border-gh-danger-border bg-gh-danger-subtle p-2.5">
                {#each norm.failedTests as ft (ft.name)}
                  <div class="font-mono text-[11px] text-gh-danger">
                    <strong>{ft.name}</strong>: {ft.message}
                  </div>
                {/each}
              </div>
            {/if}

            {#if bundle.stdout_blob_sha256 || bundle.stderr_blob_sha256 || (bundle.artifacts?.length ?? 0) > 0}
              <div class="mt-3 flex flex-wrap items-center gap-2">
                {#if bundle.stdout_blob_sha256}
                  <button
                    type="button"
                    data-testid="view-stdout-blob-btn"
                    onclick={() => inspectBlob('stdout.log', bundle.stdout_blob_sha256)}
                    class="gh-btn py-1 font-mono text-[11px]"
                  >
                    <Icons name="terminal" size={12} class="text-gh-muted" />
                    <span>Preview stdout blob</span>
                  </button>
                {/if}
                {#if bundle.stderr_blob_sha256}
                  <button
                    type="button"
                    data-testid="view-stderr-blob-btn"
                    onclick={() => inspectBlob('stderr.log', bundle.stderr_blob_sha256)}
                    class="gh-btn py-1 font-mono text-[11px]"
                  >
                    <Icons name="terminal" size={12} class="text-gh-muted" />
                    <span>Preview stderr blob</span>
                  </button>
                {/if}
                {#each bundle.artifacts ?? [] as art (art.blob_sha256 + art.kind)}
                  <button
                    type="button"
                    onclick={() => inspectBlob(art.kind, art.blob_sha256)}
                    class="gh-btn py-1 font-mono text-[11px] text-gh-accent"
                  >
                    {art.kind} ({art.size_bytes} B)
                  </button>
                {/each}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <!-- AgentRun OTel GenAI Timeline Box -->
  <section class="gh-box overflow-hidden" data-testid="agent-runs-panel">
    <div class="gh-box-header flex items-start justify-between gap-2 px-4 py-2.5">
      <div class="flex min-w-0 flex-1 items-start gap-2">
        <Icons name="sparkle" size={15} class="mt-0.5 text-gh-done" />
        <div class="min-w-0">
          <h3 class="text-xs font-semibold text-gh-fg">AgentRun OTel GenAI Timeline</h3>
          <p class="truncate text-[11px] text-gh-muted">
            Token usage (<code class="font-mono">input_tokens</code> includes <code class="font-mono">cache_read_tokens</code>), cost &amp; spans
          </p>
        </div>
      </div>
      <span class="gh-counter shrink-0">{agentRuns.length}</span>
    </div>

    {#if agentRuns.length === 0}
      <div class="p-6 text-center text-xs text-gh-muted">
        No AgentRun telemetry attached to this Change.
      </div>
    {:else}
      <div class="divide-y divide-gh-border-muted">
        {#each agentRuns as run (run.id)}
          {@const parsedTrace = parseJSONSafe<{ tool?: { name?: string }; files?: Array<{ path?: string }> }>(run.agent_trace_json, {})}
          <div class="p-4 text-xs" data-testid="agent-run-card">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-2">
                <span class="gh-label border uppercase {statusBadgeClasses(run.status)}">
                  {run.status}
                </span>
                <span class="rounded border border-gh-done-border bg-gh-done-subtle px-2 py-0.5 font-mono text-[11px] font-semibold text-gh-done">
                  {run.gen_ai_provider}/{run.gen_ai_request_model}
                </span>
              </div>
              <span class="font-mono text-[11px] text-gh-muted">
                {formatDurationMs(run.duration_ms)} · {formatUTC(run.started_at)}
              </span>
            </div>

            <div class="mt-3 grid grid-cols-2 gap-2 font-mono sm:grid-cols-4">
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="font-sans text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Input (incl. cache)</div>
                <div class="mt-0.5 text-sm font-semibold text-gh-fg">{formatTokens(run.input_tokens)}</div>
              </div>
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="font-sans text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Output Tokens</div>
                <div class="mt-0.5 text-sm font-semibold text-gh-fg">{formatTokens(run.output_tokens)}</div>
              </div>
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="font-sans text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Cache Read</div>
                <div class="mt-0.5 text-sm font-semibold text-gh-fg">{formatTokens(run.cache_read_tokens)}</div>
              </div>
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2">
                <div class="font-sans text-[10px] font-semibold uppercase tracking-wide text-gh-muted">Est. Cost</div>
                <div class="mt-0.5 text-sm font-semibold text-gh-success">{formatUSD(run.cost_usd)}</div>
              </div>
            </div>

            {#if run.summary_text}
              <p class="mt-2.5 whitespace-pre-wrap text-gh-fg">{run.summary_text}</p>
            {/if}
            {#if run.error_message}
              <p class="mt-2 rounded-md border border-gh-danger-border bg-gh-danger-subtle p-2.5 font-mono text-[11px] text-gh-danger">
                {run.error_message}
              </p>
            {/if}

            <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-2.5 font-mono text-[11px] text-gh-muted">
                {#if run.otel_trace_id}
                  <span>trace:{shortID(run.otel_trace_id, 16)}</span>
                {/if}
                {#if parsedTrace.files && parsedTrace.files.length > 0}
                  <span>traced files:{parsedTrace.files.length}</span>
                {/if}
              </div>
              {#if run.trajectory_blob_sha256}
                <button
                  type="button"
                  data-testid="view-trajectory-blob-btn"
                  onclick={() => inspectBlob('trajectory', run.trajectory_blob_sha256)}
                  class="gh-btn py-1 font-mono text-[11px] text-gh-accent"
                >
                  <Icons name="terminal" size={12} />
                  <span>Preview trajectory ({run.trajectory_size_bytes} B)</span>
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
  <section class="mt-4 overflow-hidden rounded-lg border border-[#30363d] bg-[#0d1117] text-[#e6edf3]">
    <div class="flex items-center justify-between gap-2 border-b border-[#30363d] bg-[#161b22] px-4 py-2">
      <div class="flex items-center gap-2 font-mono text-xs font-semibold text-[#58a6ff]">
        <Icons name="terminal" size={14} />
        <span>{activeBlobTitle}</span>
      </div>
      <button
        type="button"
        onclick={() => (activeBlobTitle = null)}
        class="inline-flex items-center gap-1 rounded-md border border-[#30363d] bg-[#21262d] px-2.5 py-1 text-xs font-medium text-[#e6edf3] hover:bg-[#30363d]"
      >
        <Icons name="x" size={12} />
        <span>Close</span>
      </button>
    </div>
    <div class="p-4">
      {#if blobLoading}
        <p class="font-mono text-xs text-[#8d96a0]">Loading content-addressed blob…</p>
      {:else if blobError}
        <p class="font-mono text-xs text-[#f85149]">{blobError}</p>
      {:else}
        <pre data-testid="blob-log-preview" class="max-h-80 overflow-auto font-mono text-xs leading-relaxed text-[#e6edf3]">{activeBlobContent || '(empty blob)'}</pre>
      {/if}
    </div>
  </section>
{/if}
