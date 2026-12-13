<script lang="ts">
  import { onDestroy } from 'svelte';
  import type {
    AgentRun,
    RunnerKind,
    VerificationAttestationResponse,
    VerificationBundle,
    VerifyAttestationResponse
  } from '../types';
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

  // Content-addressed blob / artifact viewer (supports text, images, binary downloads)
  let activeBlobTitle = $state<string | null>(null);
  let activeBlobMode = $state<'text' | 'image' | 'binary'>('text');
  let activeBlobContent = $state<string>('');
  let activeBlobImageUrl = $state<string | null>(null);
  let activeBlobSha = $state<string | null>(null);
  let activeBlobMime = $state<string>('');
  let activeBlobFilename = $state<string>('artifact.bin');
  let blobLoading = $state(false);
  let blobError = $state<string | null>(null);

  // DSSE Attestation state keyed by bundle ID
  let verifyResults = $state<Record<string, VerifyAttestationResponse>>({});
  let verifyingBundleId = $state<string | null>(null);
  let inspectedAttestation = $state<VerificationAttestationResponse | null>(null);

  function revokeImageUrl() {
    if (activeBlobImageUrl) {
      URL.revokeObjectURL(activeBlobImageUrl);
      activeBlobImageUrl = null;
    }
  }

  onDestroy(() => {
    revokeImageUrl();
  });

  function closeBlobViewer() {
    revokeImageUrl();
    activeBlobTitle = null;
    activeBlobContent = '';
    activeBlobSha = null;
    blobError = null;
  }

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

  async function inspectBlob(label: string, sha256?: string | null, mimeType?: string | null) {
    if (!sha256) return;
    revokeImageUrl();
    activeBlobTitle = `${label} (${shortID(sha256, 12)})`;
    activeBlobSha = sha256;
    activeBlobMime = mimeType || 'text/plain';
    activeBlobFilename = label.includes('.') ? label : `${label}-${shortID(sha256, 8)}`;
    activeBlobContent = '';
    blobError = null;
    blobLoading = true;

    try {
      if (isImageMimeType(mimeType)) {
        activeBlobMode = 'image';
        const res = await api.fetchBlobBinary(owner, repo, sha256);
        const typedBlob = mimeType ? new Blob([res.blob], { type: mimeType }) : res.blob;
        activeBlobImageUrl = URL.createObjectURL(typedBlob);
      } else if (mimeType && !isTextMimeType(mimeType)) {
        activeBlobMode = 'binary';
      } else {
        activeBlobMode = 'text';
        activeBlobContent = await onLoadBlob(sha256);
      }
    } catch (err) {
      blobError = err instanceof Error ? err.message : 'Failed to load blob';
    } finally {
      blobLoading = false;
    }
  }

  async function downloadActiveBlob() {
    if (!activeBlobSha) return;
    try {
      await api.downloadAuthenticatedFile(api.blobURL(owner, repo, activeBlobSha), activeBlobFilename);
    } catch (err) {
      blobError = err instanceof Error ? err.message : 'Download failed';
    }
  }

  async function handleVerifyAttestation(bundleId: string) {
    verifyingBundleId = bundleId;
    try {
      const res = await api.verifyAttestation(owner, repo, bundleId);
      verifyResults = { ...verifyResults, [bundleId]: res };
    } catch (err) {
      verifyResults = {
        ...verifyResults,
        [bundleId]: {
          valid: false,
          bundle_id: bundleId,
          detail: err instanceof Error ? err.message : 'Verification request failed'
        }
      };
    } finally {
      verifyingBundleId = null;
    }
  }

  async function handleInspectAttestation(bundleId: string) {
    try {
      inspectedAttestation = await api.getAttestation(owner, repo, bundleId);
    } catch (err) {
      blobError = err instanceof Error ? err.message : 'Failed to load attestation';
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
          {@const verifyRes = verifyResults[bundle.id]}
          {@const diagErrors = (bundle.diagnostics ?? []).filter((d) => d.severity === 'error').length}
          {@const diagWarnings = (bundle.diagnostics ?? []).filter((d) => d.severity === 'warning').length}
          {@const diagNotes = (bundle.diagnostics ?? []).filter((d) => d.severity === 'note').length}

          <div class="space-y-3 p-4 text-xs" data-testid="verification-bundle-card">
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

            <!-- in-toto DSSE Attestation Strip -->
            {#if bundle.attestation_blob_sha256}
              <div
                data-testid="attestation-badge-row"
                class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-gh-done-border bg-gh-done-subtle/60 px-3 py-2"
              >
                <div class="flex flex-wrap items-center gap-1.5">
                  <Icons name="shield-check" size={14} class="text-gh-done" />
                  <span class="font-semibold text-gh-done">{bundle.attestation_format || 'in_toto_dsse_v1'}</span>
                  <code class="font-mono text-[11px] text-gh-muted">sha256:{shortID(bundle.attestation_blob_sha256, 12)}</code>
                  {#if verifyRes}
                    <span
                      data-testid="attestation-verify-result"
                      class="gh-label border {verifyRes.valid
                        ? 'border-gh-success-border bg-gh-success-subtle text-gh-success'
                        : 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger'}"
                    >
                      {verifyRes.valid ? `Ed25519 Verified (${shortID(verifyRes.key_id, 10)})` : `Invalid: ${verifyRes.detail || 'signature mismatch'}`}
                    </span>
                  {/if}
                </div>
                <div class="flex items-center gap-1.5">
                  <button
                    type="button"
                    onclick={() => handleInspectAttestation(bundle.id)}
                    class="gh-btn px-2 py-0.5 text-[11px]"
                  >
                    Inspect
                  </button>
                  <button
                    type="button"
                    data-testid="verify-attestation-btn"
                    disabled={verifyingBundleId === bundle.id}
                    onclick={() => handleVerifyAttestation(bundle.id)}
                    class="gh-btn-primary px-2.5 py-0.5 text-[11px]"
                  >
                    {verifyingBundleId === bundle.id ? 'Verifying…' : 'Verify Signature'}
                  </button>
                </div>
              </div>
            {/if}

            <!-- Compact Primer Metrics Row -->
            <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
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
                  {:else if bundle.coverage_report}
                    {bundle.coverage_report.line_rate_pct.toFixed(1)}%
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
              <div class="rounded border border-gh-border-muted bg-gh-subtle px-2.5 py-1.5 font-mono text-[11px] text-gh-muted">
                $ {bundle.command.join(' ')}
              </div>
            {/if}

            <!-- Cobertura Coverage Report Card -->
            {#if bundle.coverage_report}
              {@const cov = bundle.coverage_report}
              <div class="rounded-md border border-gh-border bg-gh-subtle/50 p-3" data-testid="coverage-report-card">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <span class="font-semibold text-gh-fg">
                    Coverage Report {#if cov.format}<span class="font-mono text-[10px] text-gh-muted">({cov.format})</span>{/if}
                  </span>
                  <span class="font-mono text-xs font-semibold text-gh-fg">
                    {cov.line_rate_pct.toFixed(1)}%
                    <span class="font-normal text-gh-muted">({cov.covered_lines}/{cov.total_lines} lines)</span>
                  </span>
                </div>
                <div class="mt-1.5 h-2 w-full overflow-hidden rounded-full bg-gh-border-muted">
                  <div
                    class="h-full {cov.line_rate_pct >= 80
                      ? 'bg-gh-success-emphasis'
                      : cov.line_rate_pct >= 50
                        ? 'bg-gh-attention-emphasis'
                        : 'bg-gh-danger-emphasis'}"
                    style="width: {Math.max(0, Math.min(100, cov.line_rate_pct))}%"
                  ></div>
                </div>
                {#if cov.files && cov.files.length > 0}
                  <div class="mt-2.5 max-h-40 space-y-1.5 overflow-y-auto">
                    {#each cov.files as fc (fc.path)}
                      <div class="flex items-center gap-2 font-mono text-[11px]">
                        <span class="min-w-0 flex-1 truncate text-gh-fg" title={fc.path}>{fc.path}</span>
                        <div class="h-1.5 w-20 shrink-0 overflow-hidden rounded-full bg-gh-border-muted">
                          <div
                            class="h-full {fc.line_rate_pct >= 80
                              ? 'bg-gh-success-emphasis'
                              : fc.line_rate_pct >= 50
                                ? 'bg-gh-attention-emphasis'
                                : 'bg-gh-danger-emphasis'}"
                            style="width: {Math.max(0, Math.min(100, fc.line_rate_pct))}%"
                          ></div>
                        </div>
                        <span class="w-12 shrink-0 text-right text-gh-muted">{fc.line_rate_pct.toFixed(0)}%</span>
                      </div>
                    {/each}
                  </div>
                {/if}
              </div>
            {/if}

            <!-- SARIF Diagnostics Summary -->
            {#if bundle.diagnostics && bundle.diagnostics.length > 0}
              <div class="rounded-md border border-gh-border bg-gh-subtle/40 p-3" data-testid="sarif-diagnostics-summary">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <span class="font-semibold text-gh-fg">SARIF Diagnostics</span>
                  <div class="flex items-center gap-1.5 font-mono text-[10px]">
                    {#if diagErrors > 0}
                      <span class="gh-label border border-gh-danger-border bg-gh-danger-subtle text-gh-danger">{diagErrors} error</span>
                    {/if}
                    {#if diagWarnings > 0}
                      <span class="gh-label border border-gh-attention-border bg-gh-attention-subtle text-gh-attention">{diagWarnings} warn</span>
                    {/if}
                    {#if diagNotes > 0}
                      <span class="gh-label border border-gh-accent-border bg-gh-accent-subtle text-gh-accent">{diagNotes} note</span>
                    {/if}
                  </div>
                </div>
                <div class="mt-2 max-h-40 space-y-1.5 overflow-y-auto">
                  {#each bundle.diagnostics as diag, idx (`${bundle.id}-diag-${idx}`)}
                    <div class="rounded border border-gh-border-muted bg-gh-canvas px-2.5 py-1.5 text-[11px]">
                      <div class="flex flex-wrap items-center gap-1.5 font-mono">
                        <span class="gh-label border uppercase {statusBadgeClasses(diag.severity)}">{diag.severity}</span>
                        <span class="font-semibold text-gh-fg">{diag.path}:{diag.start_line}</span>
                        {#if diag.code}<span class="text-gh-muted">[{diag.code}]</span>{/if}
                        {#if diag.source}<span class="text-gh-muted">({diag.source})</span>{/if}
                      </div>
                      <p class="mt-1 text-gh-fg">{diag.message}</p>
                    </div>
                  {/each}
                </div>
              </div>
            {/if}

            {#if norm.staticChecks.length > 0}
              <div class="flex flex-wrap gap-1.5">
                {#each norm.staticChecks as check (`${bundle.id}-${check.tool}`)}
                  <span class="gh-label border font-mono {statusBadgeClasses(check.status)}">
                    {check.tool}: {check.status} ({check.findings_count})
                  </span>
                {/each}
              </div>
            {/if}

            {#if norm.failedTests.length > 0}
              <div class="space-y-1 rounded-md border border-gh-danger-border bg-gh-danger-subtle p-2.5">
                {#each norm.failedTests as ft (ft.name)}
                  <div class="font-mono text-[11px] text-gh-danger">
                    <strong>{ft.name}</strong>: {ft.message}
                  </div>
                {/each}
              </div>
            {/if}

            {#if bundle.stdout_blob_sha256 || bundle.stderr_blob_sha256 || (bundle.artifacts?.length ?? 0) > 0}
              <div class="flex flex-wrap items-center gap-2">
                {#if bundle.stdout_blob_sha256}
                  <button
                    type="button"
                    data-testid="view-stdout-blob-btn"
                    onclick={() => inspectBlob('stdout.log', bundle.stdout_blob_sha256, 'text/plain')}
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
                    onclick={() => inspectBlob('stderr.log', bundle.stderr_blob_sha256, 'text/plain')}
                    class="gh-btn py-1 font-mono text-[11px]"
                  >
                    <Icons name="terminal" size={12} class="text-gh-muted" />
                    <span>Preview stderr blob</span>
                  </button>
                {/if}
                {#each bundle.artifacts ?? [] as art (art.blob_sha256 + art.kind)}
                  <button
                    type="button"
                    data-testid="artifact-blob-btn"
                    onclick={() => inspectBlob(art.kind, art.blob_sha256, art.mime_type)}
                    class="gh-btn py-1 font-mono text-[11px] text-gh-accent"
                  >
                    <Icons name={isImageMimeType(art.mime_type) ? 'eye' : isTextMimeType(art.mime_type) ? 'file' : 'download'} size={12} />
                    <span>{art.kind} ({formatBytes(art.size_bytes)})</span>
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
                  onclick={() => inspectBlob('trajectory.jsonl', run.trajectory_blob_sha256, 'text/plain')}
                  class="gh-btn py-1 font-mono text-[11px] text-gh-accent"
                >
                  <Icons name="terminal" size={12} />
                  <span>Preview trajectory ({formatBytes(run.trajectory_size_bytes)})</span>
                </button>
              {/if}
            </div>
          </div>
        {/each}
      </div>
    {/if}
  </section>
</div>

<!-- Inspected DSSE Attestation Drawer -->
{#if inspectedAttestation}
  <section class="mt-4 gh-box overflow-hidden" data-testid="attestation-inspector">
    <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-2 text-xs">
      <div class="flex items-center gap-2 font-mono font-semibold text-gh-done">
        <Icons name="shield-check" size={14} />
        <span>in-toto DSSE Attestation · {inspectedAttestation.attestation_format}</span>
        <span class="text-gh-muted">({shortID(inspectedAttestation.attestation_blob_sha256, 12)})</span>
      </div>
      <button type="button" onclick={() => (inspectedAttestation = null)} class="gh-btn px-2 py-0.5 text-[11px]">
        Close
      </button>
    </div>
    <div class="p-4">
      <pre class="max-h-72 overflow-auto rounded-md border border-gh-border bg-gh-subtle p-3 font-mono text-[11px] text-gh-fg">{JSON.stringify(inspectedAttestation.statement ?? inspectedAttestation.envelope, null, 2)}</pre>
    </div>
  </section>
{/if}

<!-- Content-Addressed Artifact Preview Drawer (Text / Image / Binary Download) -->
{#if activeBlobTitle}
  <section class="mt-4 overflow-hidden rounded-lg border border-gh-border bg-gh-canvas" data-testid="blob-viewer-drawer">
    <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-2">
      <div class="flex items-center gap-2 font-mono text-xs font-semibold text-gh-accent">
        <Icons name={activeBlobMode === 'image' ? 'eye' : activeBlobMode === 'binary' ? 'download' : 'terminal'} size={14} />
        <span>{activeBlobTitle}</span>
        <span class="rounded border border-gh-border bg-gh-canvas px-1.5 py-0.5 text-[10px] font-normal text-gh-muted">
          {activeBlobMime}
        </span>
      </div>
      <div class="flex items-center gap-2">
        {#if activeBlobSha}
          <button type="button" data-testid="download-blob-btn" onclick={downloadActiveBlob} class="gh-btn py-1 text-[11px]">
            <Icons name="download" size={12} />
            <span>Download blob</span>
          </button>
        {/if}
        <button type="button" onclick={closeBlobViewer} class="gh-btn py-1 text-[11px]">
          <Icons name="x" size={12} />
          <span>Close</span>
        </button>
      </div>
    </div>
    <div class="p-4">
      {#if blobLoading}
        <p class="font-mono text-xs text-gh-muted">Loading content-addressed blob…</p>
      {:else if blobError}
        <p class="font-mono text-xs text-gh-danger">{blobError}</p>
      {:else if activeBlobMode === 'image' && activeBlobImageUrl}
        <div class="flex flex-col items-center gap-2 rounded-md border border-gh-border-muted bg-gh-subtle p-3">
          <img
            src={activeBlobImageUrl}
            alt={activeBlobTitle}
            data-testid="blob-image-preview"
            class="max-h-[420px] max-w-full rounded border border-gh-border object-contain"
          />
        </div>
      {:else if activeBlobMode === 'binary'}
        <div class="flex flex-wrap items-center justify-between gap-3 rounded-md border border-gh-border-muted bg-gh-subtle p-4 text-xs" data-testid="blob-binary-notice">
          <div>
            <div class="font-semibold text-gh-fg">Binary artifact ({activeBlobMime})</div>
            <div class="mt-0.5 text-gh-muted">Inline text preview is disabled for non-text binary blobs.</div>
          </div>
          <button type="button" onclick={downloadActiveBlob} class="gh-btn-primary">
            <Icons name="download" size={13} />
            <span>Download blob</span>
          </button>
        </div>
      {:else}
        <pre data-testid="blob-log-preview" class="max-h-80 overflow-auto rounded-md border border-[#30363d] bg-[#0d1117] p-3 font-mono text-xs leading-relaxed text-[#e6edf3]">{activeBlobContent || '(empty blob)'}</pre>
      {/if}
    </div>
  </section>
{/if}
