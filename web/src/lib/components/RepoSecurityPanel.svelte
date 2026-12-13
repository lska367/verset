<script lang="ts">
  import type {
    AgentIdentity,
    AgentRun,
    AuditEvent,
    CapabilityToken,
    MintTokenResponse,
    RepoPolicy,
    Repository
  } from '../types';
  import * as api from '../api';
  import {
    formatTokens,
    formatUSD,
    formatUTC,
    parseRepoPolicy,
    shortID,
    statusBadgeClasses
  } from '../format';
  import Icons, { type IconName } from './Icons.svelte';
  import AuditPanel from './AuditPanel.svelte';

  interface Props {
    owner: string;
    repo: string;
    selectedRepo: Repository;
    tokens: CapabilityToken[];
    agents: AgentIdentity[];
    sseTick: number;
    onTokensChanged: () => Promise<void>;
    onRepoChanged: () => Promise<void>;
    onNavigate: (path: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    owner,
    repo,
    selectedRepo,
    tokens,
    agents,
    sseTick,
    onTokensChanged,
    onRepoChanged,
    onNavigate,
    onNotify
  }: Props = $props();

  type SecuritySection = 'tokens' | 'policy' | 'audit';
  let activeSection = $state<SecuritySection>('tokens');

  // --- Section 1: vsc_ Tokens, Usage Telemetry & MCP Connect ---
  type TokenFilter = 'active' | 'tainted' | 'revoked' | 'all';
  let tokenFilter = $state<TokenFilter>('active');
  let repoRuns = $state<AgentRun[]>([]);
  let untaintReasons = $state<Record<string, string>>({});
  let busyTokenId = $state<string | null>(null);
  let mintPanelOpen = $state(false);
  let mcpSnippetKind = $state<'claude' | 'cursor'>('claude');
  let copiedKey = $state<string | null>(null);

  const ALL_SCOPES = [
    'read:repo',
    'read:external_context',
    'write:intent_plan',
    'write:changes',
    'exec:verify',
    'write:telemetry',
    'write:review_feedback'
  ] as const;

  let mintAgentId = $state('');
  let mintLabel = $state('');
  let mintScopes = $state<string[]>([
    'read:repo',
    'write:intent_plan',
    'write:changes',
    'exec:verify',
    'write:telemetry'
  ]);
  let mintWriteGlobs = $state('src/**\ntests/**');
  let mintDenyGlobs = $state('.env*\nsecrets/**');
  let mintAllowedBranches = $state('');
  let mintTTLSeconds = $state(14400);
  let mintMaxTokens = $state(2000000);
  let mintMaxCostUSD = $state('5.00');
  let mintMaxVerifyRuns = $state(15);
  let mintMaxConcurrentSandboxes = $state(2);
  let mintingToken = $state(false);
  let mintedSecret = $state<MintTokenResponse | null>(null);

  // --- Section 2: Security Policy & Guardrails ---
  let secretScanPushMode = $state<'default' | 'enabled' | 'disabled'>('default');
  let readDenyGlobs = $state<string[]>([]);
  let readDenyDraft = $state('');
  let sensitiveGlobs = $state<string[]>([]);
  let sensitiveDraft = $state('');
  let protectedBranches = $state<string[]>([]);
  let protectedBranchDraft = $state('');
  let requireAttestationOnMerge = $state(false);
  let requireCodeOwners = $state(false);
  let requirePlanGate = $state(true);
  let requireVerification = $state(true);
  let requireUntaintBeforeWrite = $state(false);
  let allowCleanAgentsMD = $state(false);
  let allowOperatorApproveAgent = $state(true);
  let allowHumanSelfApprove = $state(false);
  let debounceWindowSec = $state(20);
  let savingPolicy = $state(false);

  // --- Section 3: Embedded Immutable Audit Ledger ---
  let auditEvents = $state<AuditEvent[]>([]);
  let auditNextCursor = $state<string | null>(null);
  let loadingAuditMore = $state(false);

  function syncPolicyFromRepo(rp: Repository) {
    const pol: RepoPolicy = rp.policy
      ? { ...parseRepoPolicy(rp.policy_json), ...rp.policy }
      : parseRepoPolicy(rp.policy_json);
    secretScanPushMode =
      pol.secret_scan_push_enabled === true
        ? 'enabled'
        : pol.secret_scan_push_enabled === false
          ? 'disabled'
          : 'default';
    readDenyGlobs = [...(pol.read_deny_path_globs ?? [])];
    sensitiveGlobs = [...(pol.sensitive_path_globs ?? [])];
    protectedBranches = [...(pol.protected_branches ?? [])];
    requireAttestationOnMerge = Boolean(pol.require_attestation_on_merge);
    requireCodeOwners = Boolean(pol.require_codeowners);
    requirePlanGate = Boolean(pol.require_plan_gate);
    requireVerification = Boolean(pol.require_verification);
    requireUntaintBeforeWrite = Boolean(pol.require_hitl_untaint_before_write);
    allowCleanAgentsMD = Boolean(pol.allow_clean_agents_md_edit);
    allowOperatorApproveAgent = Boolean(pol.allow_operator_approve_agent);
    allowHumanSelfApprove = Boolean(pol.allow_human_self_approve);
    debounceWindowSec = pol.debounce_window_sec ?? 20;
  }

  $effect(() => {
    syncPolicyFromRepo(selectedRepo);
  });

  $effect(() => {
    if (!mintAgentId && agents.length > 0) {
      const firstActive = agents.find((a) => a.is_active) ?? agents[0];
      mintAgentId = firstActive.id;
    }
  });

  async function loadRepoRunUsage(o = owner, r = repo) {
    if (!o || !r) return;
    try {
      repoRuns = await api.listRepoRuns(o, r, { limit: 100 });
    } catch {
      repoRuns = [];
    }
  }

  async function refreshAudit(o = owner, r = repo) {
    if (!o || !r) return;
    try {
      const res = await api.listAuditEvents(o, r, { limit: 50 });
      auditEvents = res.items;
      auditNextCursor = res.next_cursor;
    } catch {
      auditEvents = [];
      auditNextCursor = null;
    }
  }

  async function loadMoreAudit() {
    if (!auditNextCursor) return;
    loadingAuditMore = true;
    try {
      const res = await api.listAuditEvents(owner, repo, { cursor: auditNextCursor, limit: 50 });
      auditEvents = [...auditEvents, ...res.items];
      auditNextCursor = res.next_cursor;
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load more audit events');
    } finally {
      loadingAuditMore = false;
    }
  }

  $effect(() => {
    const o = owner;
    const r = repo;
    const _tick = sseTick;
    void _tick;
    void loadRepoRunUsage(o, r);
    void refreshAudit(o, r);
  });

  // Derived lookups & metrics
  const agentMap = $derived.by(() => {
    const m: Record<string, AgentIdentity> = {};
    for (const a of agents) m[a.id] = a;
    return m;
  });

  const usageByTokenId = $derived.by(() => {
    const m: Record<string, { tokens: number; cost: number; runs: number }> = {};
    for (const run of repoRuns) {
      if (!run.capability_token_id) continue;
      const entry = (m[run.capability_token_id] ??= { tokens: 0, cost: 0, runs: 0 });
      entry.tokens += (run.input_tokens || 0) + (run.output_tokens || 0);
      entry.cost += run.cost_usd || 0;
      entry.runs += 1;
    }
    return m;
  });

  const activeTokens = $derived(tokens.filter((t) => !t.revoked_at));
  const taintedTokens = $derived(activeTokens.filter((t) => t.taint_state !== 'clean'));
  const revokedTokens = $derived(tokens.filter((t) => Boolean(t.revoked_at)));

  const filteredTokens = $derived.by(() => {
    const list =
      tokenFilter === 'active'
        ? activeTokens
        : tokenFilter === 'tainted'
          ? taintedTokens
          : tokenFilter === 'revoked'
            ? revokedTokens
            : tokens;
    return [...list].sort((a, b) => {
      const score = (t: CapabilityToken) =>
        t.revoked_at ? 0 : t.taint_state === 'quarantined' ? 3 : t.taint_state === 'tainted' ? 2 : 1;
      const diff = score(b) - score(a);
      if (diff !== 0) return diff;
      return b.created_at.localeCompare(a.created_at);
    });
  });

  function ratioPct(used: number, max?: number | null): number {
    if (!max || max <= 0) return 0;
    return Math.min(100, Math.max(0, Math.round((used / max) * 100)));
  }

  function barColorClass(pct: number): string {
    if (pct >= 90) return 'sec-bar-danger';
    if (pct >= 70) return 'sec-bar-attention';
    return 'sec-bar-accent';
  }

  function splitGlobLines(raw: string): string[] {
    return raw
      .split(/[,\n]/)
      .map((s) => s.trim())
      .filter(Boolean);
  }

  function toggleScope(scope: string) {
    if (mintScopes.includes(scope)) {
      mintScopes = mintScopes.filter((s) => s !== scope);
    } else {
      mintScopes = [...mintScopes, scope];
    }
  }

  async function handleMintToken(e: SubmitEvent) {
    e.preventDefault();
    if (!mintAgentId) {
      onNotify('error', 'Select an Agent Identity first.');
      return;
    }
    mintingToken = true;
    try {
      const writeGlobs = splitGlobLines(mintWriteGlobs);
      const denyGlobs = splitGlobLines(mintDenyGlobs);
      const allowedBranches = splitGlobLines(mintAllowedBranches);
      const parsedCost = mintMaxCostUSD.trim() ? Number(mintMaxCostUSD) : null;
      const res = await api.mintToken(owner, repo, {
        agent_identity_id: mintAgentId,
        label: mintLabel.trim() || undefined,
        scopes: mintScopes.length > 0 ? mintScopes : ['read:repo'],
        path_globs: writeGlobs,
        write_path_globs: writeGlobs,
        deny_path_globs: denyGlobs.length > 0 ? denyGlobs : undefined,
        allowed_branches: allowedBranches.length > 0 ? allowedBranches : undefined,
        ttl_seconds: Math.max(60, Number(mintTTLSeconds) || 14400),
        max_token_budget: Math.max(1000, Number(mintMaxTokens) || 2000000),
        max_cost_usd: parsedCost !== null && !Number.isNaN(parsedCost) ? parsedCost : null,
        max_verification_runs: Math.max(1, Number(mintMaxVerifyRuns) || 15),
        max_concurrent_sandboxes: Math.max(1, Number(mintMaxConcurrentSandboxes) || 2)
      });
      mintedSecret = res;
      await onTokensChanged();
      onNotify('success', `Minted vsc_ capability token (${res.token_hint})`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to mint capability token');
    } finally {
      mintingToken = false;
    }
  }

  async function handleUntaint(tok: CapabilityToken) {
    const reason = (untaintReasons[tok.id] || 'Reviewed untrusted external context in Repo Security Hub').trim();
    busyTokenId = tok.id;
    try {
      await api.untaintToken(owner, repo, tok.id, reason);
      await onTokensChanged();
      onNotify('success', `Untainted capability token ${tok.token_hint}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to untaint token');
    } finally {
      busyTokenId = null;
    }
  }

  async function handleRevoke(tok: CapabilityToken) {
    busyTokenId = tok.id;
    try {
      await api.revokeToken(owner, repo, tok.id);
      await onTokensChanged();
      onNotify('success', `Revoked capability token ${tok.token_hint}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to revoke token');
    } finally {
      busyTokenId = null;
    }
  }

  // Visual tag-chip helpers for Policy globs
  function addTag(list: string[], draft: string): { next: string[]; cleared: string } {
    const additions = draft
      .split(/[,\n]/)
      .map((s) => s.trim())
      .filter((s) => s.length > 0 && !list.includes(s));
    return { next: additions.length > 0 ? [...list, ...additions] : list, cleared: '' };
  }

  function addReadDenyTag() {
    const res = addTag(readDenyGlobs, readDenyDraft);
    readDenyGlobs = res.next;
    readDenyDraft = res.cleared;
  }

  function addSensitiveTag() {
    const res = addTag(sensitiveGlobs, sensitiveDraft);
    sensitiveGlobs = res.next;
    sensitiveDraft = res.cleared;
  }

  function addProtectedBranchTag() {
    const res = addTag(protectedBranches, protectedBranchDraft);
    protectedBranches = res.next;
    protectedBranchDraft = res.cleared;
  }

  async function handleSavePolicy(e: SubmitEvent) {
    e.preventDefault();
    // Flush any pending draft values in inputs before saving
    if (readDenyDraft.trim()) addReadDenyTag();
    if (sensitiveDraft.trim()) addSensitiveTag();
    if (protectedBranchDraft.trim()) addProtectedBranchTag();

    savingPolicy = true;
    try {
      await api.updateRepository(owner, repo, {
        policy: {
          secret_scan_push_enabled:
            secretScanPushMode === 'enabled' ? true : secretScanPushMode === 'disabled' ? false : null,
          read_deny_path_globs: readDenyGlobs,
          sensitive_path_globs: sensitiveGlobs,
          protected_branches: protectedBranches,
          require_attestation_on_merge: requireAttestationOnMerge,
          require_codeowners: requireCodeOwners,
          require_plan_gate: requirePlanGate,
          require_verification: requireVerification,
          require_hitl_untaint_before_write: requireUntaintBeforeWrite,
          allow_clean_agents_md_edit: allowCleanAgentsMD,
          allow_operator_approve_agent: allowOperatorApproveAgent,
          allow_human_self_approve: allowHumanSelfApprove,
          debounce_window_sec: Math.max(0, Number(debounceWindowSec) || 0)
        }
      });
      await onRepoChanged();
      onNotify('success', `Saved security policy & guardrails for ${owner}/${repo}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update security policy');
    } finally {
      savingPolicy = false;
    }
  }

  const originURL = $derived(
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'http://localhost:8080'
  );

  const snippetToken = $derived(mintedSecret?.plaintext_token || '<VERSET_VSC_TOKEN>');

  const repoMcpSnippet = $derived.by(() => {
    if (mcpSnippetKind === 'claude') {
      return `claude mcp add --transport http verset-${repo} ${originURL}/mcp \\\n  --header "Authorization: Bearer ${snippetToken}" \\\n  --header "MCP-Protocol-Version: 2026-07-28"`;
    }
    return JSON.stringify(
      {
        mcpServers: {
          [`verset-${repo}`]: {
            url: `${originURL}/mcp`,
            headers: {
              Authorization: `Bearer ${snippetToken}`,
              'MCP-Protocol-Version': '2026-07-28'
            }
          }
        }
      },
      null,
      2
    );
  });

  async function copyText(text: string, key: string, label: string) {
    try {
      await navigator.clipboard.writeText(text);
      copiedKey = key;
      onNotify('success', `Copied ${label} to clipboard`);
      setTimeout(() => {
        if (copiedKey === key) copiedKey = null;
      }, 1600);
    } catch {
      onNotify('error', 'Clipboard copy failed');
    }
  }

  const navItems = $derived<Array<{ id: SecuritySection; label: string; desc: string; icon: IconName; badge?: number; alert?: boolean }>>([
    {
      id: 'tokens',
      label: 'Agent Tokens (vsc_)',
      desc: 'Sticky taint, PathGuard & MCP',
      icon: 'key',
      badge: activeTokens.length,
      alert: taintedTokens.length > 0
    },
    {
      id: 'policy',
      label: 'Security Policy',
      desc: 'Secret scan, deny globs & HITL gates',
      icon: 'shield-check'
    },
    {
      id: 'audit',
      label: 'Audit Ledger',
      desc: 'Immutable security & merge log',
      icon: 'history',
      badge: auditEvents.length
    }
  ]);
</script>

<div
  class="space-y-4"
  data-testid="repo-security-panel"
  data-sse-tick={sseTick}
  data-agents={agents.length}
>
  <!-- Top Security Posture Header -->
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div>
      <div class="flex flex-wrap items-center gap-2">
        <h2 class="text-base font-semibold text-gh-fg">Security &amp; Zero-Trust Hub</h2>
        {#if taintedTokens.length > 0}
          <span class="gh-pill gh-pill-danger">
            <Icons name="shield-alert" size={11} />
            <span>{taintedTokens.length} Tainted Token{taintedTokens.length === 1 ? '' : 's'}</span>
          </span>
        {:else}
          <span class="gh-pill gh-pill-success">
            <Icons name="shield-check" size={11} />
            <span>Clean Posture</span>
          </span>
        {/if}
      </div>
      <p class="mt-0.5 text-xs text-gh-muted">
        Zero-trust capability tokens, Lethal-Trifecta taint isolation, PathGuard policies, and immutable audit ledger for <code class="font-mono text-gh-fg">{owner}/{repo}</code>.
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2">
      <button type="button" onclick={() => onNavigate('/agents?tab=taint')} class="gh-btn">
        <Icons name="shield" size={13} />
        <span>Global Taint Radar</span>
      </button>
      <button
        type="button"
        onclick={() =>
          void Promise.all([onTokensChanged(), onRepoChanged(), loadRepoRunUsage(), refreshAudit()]).then(() =>
            onNotify('success', 'Repository security posture refreshed')
          )}
        class="gh-btn"
      >
        <Icons name="sync" size={13} />
        <span>Refresh</span>
      </button>
    </div>
  </div>

  <!-- 4-Card Compact Security KPI Strip -->
  <div class="gh-kpi-grid">
    <div class="gh-kpi-card">
      <div class="gh-kpi-label">
        <Icons name="key" size={13} class="text-gh-accent" />
        <span>Active <code class="font-mono">vsc_</code> Tokens</span>
      </div>
      <div class="gh-kpi-value">{activeTokens.length}</div>
      <div class="mt-1 text-[11px] text-gh-muted">{revokedTokens.length} revoked historically</div>
    </div>

    <div class="gh-kpi-card {taintedTokens.length > 0 ? 'sec-kpi-danger' : ''}">
      <div class="gh-kpi-label {taintedTokens.length > 0 ? 'text-gh-danger' : ''}">
        <Icons
          name={taintedTokens.length > 0 ? 'shield-alert' : 'shield-check'}
          size={13}
          class={taintedTokens.length > 0 ? 'text-gh-danger' : 'text-gh-success'}
        />
        <span>Tainted / Quarantined</span>
      </div>
      <div class="gh-kpi-value {taintedTokens.length > 0 ? 'text-gh-danger' : ''}">
        {taintedTokens.length}
      </div>
      <div class="mt-1 text-[11px] {taintedTokens.length > 0 ? 'text-gh-danger' : 'text-gh-muted'}">
        {taintedTokens.length > 0 ? 'Write-locked until HITL untaint' : 'No tainted sessions'}
      </div>
    </div>

    <div class="gh-kpi-card">
      <div class="gh-kpi-label">
        <Icons name="checklist" size={13} class="text-gh-done" />
        <span>HITL-1 Plan Gate</span>
      </div>
      <div class="gh-kpi-value text-base">{requirePlanGate ? 'Enforced' : 'Optional'}</div>
      <div class="mt-1 text-[11px] text-gh-muted">
        Verify gate: {requireVerification ? 'Required' : 'Optional'} · CODEOWNERS: {requireCodeOwners ? 'On' : 'Off'}
      </div>
    </div>

    <div class="gh-kpi-card">
      <div class="gh-kpi-label">
        <Icons name="lock" size={13} class="text-gh-success" />
        <span>DSSE &amp; Secret Scan</span>
      </div>
      <div class="gh-kpi-value text-base">
        {requireAttestationOnMerge ? 'DSSE Required' : 'DSSE Optional'}
      </div>
      <div class="mt-1 text-[11px] text-gh-muted">
        Push secret scan: {secretScanPushMode} · {readDenyGlobs.length} read-deny rules
      </div>
    </div>
  </div>

  <!-- 2-Column GitHub-Security Layout: Left Nav + Main Section -->
  <div class="sec-layout-grid">
    <!-- Left Nav -->
    <aside aria-label="Security hub navigation">
      <nav class="gh-card p-2">
        <div class="px-2.5 pb-1.5 pt-1 text-[10px] font-semibold uppercase tracking-wide text-gh-muted">
          Security Controls
        </div>
        <div class="space-y-1">
          {#each navItems as item (item.id)}
            <button
              type="button"
              onclick={() => (activeSection = item.id)}
              data-testid="sec-nav-{item.id}"
              aria-current={activeSection === item.id ? 'page' : undefined}
              class="sec-nav-item {activeSection === item.id ? 'active' : ''}"
            >
              <div class="flex items-start gap-2.5">
                <Icons
                  name={item.icon}
                  size={15}
                  class="mt-0.5 {activeSection === item.id ? 'text-gh-accent' : 'text-gh-muted'}"
                />
                <div class="min-w-0 flex-1 text-left">
                  <div class="flex items-center justify-between gap-2">
                    <span class="text-xs font-semibold leading-snug text-gh-fg">{item.label}</span>
                    <div class="flex shrink-0 items-center gap-1">
                      {#if item.alert}
                        <span class="h-2 w-2 rounded-full bg-gh-danger-emphasis" title="Tainted tokens present"></span>
                      {/if}
                      {#if item.badge !== undefined}
                        <span class="gh-counter">{item.badge}</span>
                      {/if}
                    </div>
                  </div>
                  <div class="mt-0.5 text-[11px] leading-snug text-gh-muted">{item.desc}</div>
                </div>
              </div>
            </button>
          {/each}
        </div>
      </nav>
    </aside>

    <!-- Right Main Workspace -->
    <div class="min-w-0 space-y-4">
      <!-- ==================== SECTION 1: ZERO-TRUST TOKENS & MCP CONNECT ==================== -->
      {#if activeSection === 'tokens'}
        <div class="space-y-4" data-testid="sec-section-tokens">
          <!-- Action Toolbar + Mint Toggle -->
          <div class="gh-box flex flex-wrap items-center justify-between gap-2 p-3 text-xs">
            <div class="gh-subnav" role="group" aria-label="Filter capability tokens">
              <button
                type="button"
                onclick={() => (tokenFilter = 'active')}
                class="gh-subnav-item {tokenFilter === 'active' ? 'active' : ''}"
              >
                Active <span class="font-mono opacity-80">{activeTokens.length}</span>
              </button>
              <button
                type="button"
                onclick={() => (tokenFilter = 'tainted')}
                class="gh-subnav-item {tokenFilter === 'tainted' ? 'active' : ''}"
              >
                Tainted <span class="font-mono opacity-80">{taintedTokens.length}</span>
              </button>
              <button
                type="button"
                onclick={() => (tokenFilter = 'revoked')}
                class="gh-subnav-item {tokenFilter === 'revoked' ? 'active' : ''}"
              >
                Revoked <span class="font-mono opacity-80">{revokedTokens.length}</span>
              </button>
              <button
                type="button"
                onclick={() => (tokenFilter = 'all')}
                class="gh-subnav-item {tokenFilter === 'all' ? 'active' : ''}"
              >
                All <span class="font-mono opacity-80">{tokens.length}</span>
              </button>
            </div>

            <button
              type="button"
              onclick={() => (mintPanelOpen = !mintPanelOpen)}
              class="gh-btn-primary"
              data-testid="sec-toggle-mint-btn"
            >
              <Icons name="key" size={13} />
              <span>{mintPanelOpen ? 'Hide Mint Form' : 'Mint vsc_ Token'}</span>
            </button>
          </div>

          <!-- Mint Scoped vsc_ Form -->
          {#if mintPanelOpen}
            <section class="gh-card" data-testid="mint-token-form">
              <div class="gh-card-header">
                <div class="flex items-center gap-2">
                  <Icons name="key" size={14} class="text-gh-accent" />
                  <span>Mint Scoped <code class="font-mono">vsc_</code> Capability Token for {owner}/{repo}</span>
                </div>
                <button type="button" onclick={() => (mintPanelOpen = false)} class="gh-btn-ghost" aria-label="Close">
                  <Icons name="x" size={13} />
                </button>
              </div>
              <form onsubmit={handleMintToken} class="space-y-3 p-4 text-xs">
                <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label for="sec-mint-agent" class="block font-semibold text-gh-fg">Agent Identity</label>
                    <select
                      id="sec-mint-agent"
                      bind:value={mintAgentId}
                      data-testid="mint-token-agent-select"
                      class="gh-input mt-1 w-full"
                    >
                      {#if agents.length === 0}
                        <option value="">No registered agents — register in Mission Control</option>
                      {:else}
                        {#each agents as ag (ag.id)}
                          <option value={ag.id}>{ag.display_name} ({ag.slug} · {ag.agent_kind})</option>
                        {/each}
                      {/if}
                    </select>
                  </div>
                  <div>
                    <label for="sec-mint-label" class="block font-semibold text-gh-fg">Label (optional)</label>
                    <input
                      id="sec-mint-label"
                      type="text"
                      bind:value={mintLabel}
                      placeholder="feature-sprint-agent"
                      class="gh-input mt-1 w-full"
                    />
                  </div>
                </div>

                <div>
                  <div class="font-semibold text-gh-fg">Capability Scopes</div>
                  <div class="mt-1.5 flex flex-wrap gap-1.5">
                    {#each ALL_SCOPES as scope (scope)}
                      <label
                        class="inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 font-mono text-[11px] transition-colors {mintScopes.includes(scope)
                          ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                          : 'border-gh-border bg-gh-subtle text-gh-muted hover:text-gh-fg'}"
                      >
                        <input
                          type="checkbox"
                          checked={mintScopes.includes(scope)}
                          onchange={() => toggleScope(scope)}
                          class="h-3 w-3 rounded accent-gh-accent-emphasis"
                        />
                        <span>{scope}</span>
                      </label>
                    {/each}
                  </div>
                </div>

                <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div>
                    <label for="sec-mint-write" class="block font-semibold text-gh-fg">write_path_globs</label>
                    <textarea
                      id="sec-mint-write"
                      rows="2"
                      bind:value={mintWriteGlobs}
                      data-testid="mint-token-globs"
                      placeholder="src/**&#10;tests/**"
                      class="gh-input mt-1 w-full font-mono"
                    ></textarea>
                  </div>
                  <div>
                    <label for="sec-mint-deny" class="block font-semibold text-gh-fg">deny_path_globs</label>
                    <textarea
                      id="sec-mint-deny"
                      rows="2"
                      bind:value={mintDenyGlobs}
                      placeholder=".env*&#10;secrets/**"
                      class="gh-input mt-1 w-full font-mono"
                    ></textarea>
                  </div>
                  <div>
                    <label for="sec-mint-branches" class="block font-semibold text-gh-fg">allowed_branches</label>
                    <textarea
                      id="sec-mint-branches"
                      rows="2"
                      bind:value={mintAllowedBranches}
                      placeholder="agent/*&#10;feature/*"
                      class="gh-input mt-1 w-full font-mono"
                    ></textarea>
                  </div>
                </div>

                <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-5">
                  <div>
                    <label for="sec-mint-ttl" class="block text-[11px] font-medium text-gh-muted">TTL (sec)</label>
                    <input id="sec-mint-ttl" type="number" min="60" bind:value={mintTTLSeconds} class="gh-input mt-1 w-full font-mono" />
                  </div>
                  <div>
                    <label for="sec-mint-tokens" class="block text-[11px] font-medium text-gh-muted">Max Tokens</label>
                    <input id="sec-mint-tokens" type="number" min="1000" bind:value={mintMaxTokens} class="gh-input mt-1 w-full font-mono" />
                  </div>
                  <div>
                    <label for="sec-mint-cost" class="block text-[11px] font-medium text-gh-muted">Max Cost USD</label>
                    <input id="sec-mint-cost" type="number" step="0.01" min="0" bind:value={mintMaxCostUSD} placeholder="5.00" class="gh-input mt-1 w-full font-mono" />
                  </div>
                  <div>
                    <label for="sec-mint-vruns" class="block text-[11px] font-medium text-gh-muted">Verify Runs</label>
                    <input id="sec-mint-vruns" type="number" min="1" bind:value={mintMaxVerifyRuns} class="gh-input mt-1 w-full font-mono" />
                  </div>
                  <div>
                    <label for="sec-mint-sbx" class="block text-[11px] font-medium text-gh-muted">Max Sandboxes</label>
                    <input id="sec-mint-sbx" type="number" min="1" bind:value={mintMaxConcurrentSandboxes} class="gh-input mt-1 w-full font-mono" />
                  </div>
                </div>

                <div class="flex items-center justify-end gap-2 border-t border-gh-border-muted pt-3">
                  <button type="button" onclick={() => (mintPanelOpen = false)} class="gh-btn">Cancel</button>
                  <button
                    type="submit"
                    disabled={mintingToken || !mintAgentId}
                    data-testid="mint-token-submit"
                    class="gh-btn-primary"
                  >
                    <Icons name="key" size={13} />
                    <span>{mintingToken ? 'Minting…' : 'Generate vsc_ Token'}</span>
                  </button>
                </div>
              </form>
            </section>
          {/if}

          <!-- One-time Minted Secret Banner -->
          {#if mintedSecret}
            <div
              class="rounded-md border border-gh-success-border bg-gh-success-subtle p-3.5 text-xs"
              data-testid="minted-token-secret"
            >
              <div class="flex flex-wrap items-center justify-between gap-2 font-semibold text-gh-success">
                <span>Copy your new capability token now — it won't be shown again (also pre-filled in MCP Config below).</span>
                <span class="font-mono text-[11px]">expires {formatUTC(mintedSecret.expires_at)}</span>
              </div>
              <div class="mt-2 flex items-center gap-2">
                <code class="sec-code-inline flex-1 overflow-x-auto">{mintedSecret.plaintext_token}</code>
                <button
                  type="button"
                  onclick={() => void copyText(mintedSecret!.plaintext_token, 'minted-vsc', 'vsc_ token')}
                  class="gh-btn-primary shrink-0"
                >
                  <Icons name={copiedKey === 'minted-vsc' ? 'check' : 'copy'} size={13} />
                  <span>{copiedKey === 'minted-vsc' ? 'Copied' : 'Copy'}</span>
                </button>
              </div>
            </div>
          {/if}

          <!-- Capability Tokens List -->
          <section class="gh-card" data-testid="tokens-table">
            <div class="gh-card-header">
              <div class="flex items-center gap-2">
                <Icons name="key" size={14} class="text-gh-muted" />
                <span>Repository Capability Tokens (<code class="font-mono">vsc_</code>)</span>
                <span class="gh-counter">{filteredTokens.length}</span>
              </div>
              <span class="text-[11px] font-normal text-gh-muted">PathGuard · Sticky Taint · Sandboxes</span>
            </div>

            {#if filteredTokens.length === 0}
              <div class="p-8 text-center text-xs text-gh-muted">
                No capability tokens in this filter view. Click <strong>Mint vsc_ Token</strong> to issue a scoped agent credential.
              </div>
            {:else}
              <div class="divide-y divide-gh-border-muted">
                {#each filteredTokens as tok (tok.id)}
                  {@const ag = tok.agent_identity_id ? agentMap[tok.agent_identity_id] : null}
                  {@const usage = usageByTokenId[tok.id] ?? { tokens: 0, cost: 0, runs: 0 }}
                  {@const tokPct = ratioPct(usage.tokens, tok.max_tokens)}
                  {@const costPct = ratioPct(usage.cost, tok.max_cost_usd)}
                  <article class="space-y-3 p-4 text-xs" data-testid="token-row-{tok.id}">
                    <div class="flex flex-wrap items-center justify-between gap-2">
                      <div class="flex flex-wrap items-center gap-2">
                        <Icons
                          name={tok.taint_state === 'clean' ? 'key' : 'shield-alert'}
                          size={14}
                          class={tok.taint_state === 'clean' ? 'text-gh-muted' : 'text-gh-danger'}
                        />
                        <code class="font-mono font-semibold text-gh-fg">{tok.token_hint}</code>
                        <span
                          data-testid="token-taint-badge"
                          class="gh-label border uppercase {statusBadgeClasses(tok.taint_state)}"
                        >
                          {tok.taint_state}
                        </span>
                        {#if tok.revoked_at}
                          <span class="gh-pill gh-pill-danger uppercase">Revoked</span>
                        {/if}
                        {#if ag}
                          <span class="gh-pill font-mono">{ag.display_name} ({ag.slug})</span>
                        {/if}
                      </div>
                      <div class="flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
                        {#if tok.last_used_at}
                          <span>used {formatUTC(tok.last_used_at)}</span>
                        {/if}
                        <span>expires {formatUTC(tok.expires_at)}</span>
                      </div>
                    </div>

                    {#if tok.taint_reason}
                      <div class="rounded-md border border-gh-attention-border bg-gh-attention-subtle px-3 py-2 font-mono text-[11px] text-gh-attention">
                        <strong>taint_reason:</strong> {tok.taint_reason}
                      </div>
                    {/if}

                    <!-- Visual PathGuard Rules Chips -->
                    <div class="space-y-1.5">
                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="text-[11px] font-semibold text-gh-muted">PathGuard Write:</span>
                        {#if tok.write_path_globs && tok.write_path_globs.length > 0}
                          {#each tok.write_path_globs as g (g)}
                            <code class="gh-pill gh-pill-accent font-mono">{g}</code>
                          {/each}
                        {:else}
                          <span class="gh-pill font-mono">read-only (0 write globs)</span>
                        {/if}

                        {#if tok.deny_path_globs && tok.deny_path_globs.length > 0}
                          <span class="ml-2 text-[11px] font-semibold text-gh-muted">Deny:</span>
                          {#each tok.deny_path_globs as dg (dg)}
                            <code class="gh-pill gh-pill-danger font-mono">{dg}</code>
                          {/each}
                        {/if}

                        {#if tok.allowed_branches && tok.allowed_branches.length > 0}
                          <span class="ml-2 text-[11px] font-semibold text-gh-muted">Branches:</span>
                          {#each tok.allowed_branches as br (br)}
                            <code class="gh-pill gh-pill-done font-mono">{br}</code>
                          {/each}
                        {/if}
                      </div>

                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="text-[11px] font-semibold text-gh-muted">Scopes:</span>
                        {#each tok.scopes ?? [] as sc (sc)}
                          <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[10px] text-gh-fg">
                            {sc}
                          </span>
                        {/each}
                      </div>
                    </div>

                    <!-- Quota Progress Bars -->
                    <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                      <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-2.5">
                        <div class="flex items-center justify-between gap-1 text-[11px]">
                          <span class="font-semibold text-gh-fg">Tokens</span>
                          <span class="font-mono text-gh-muted">
                            {formatTokens(usage.tokens)}{tok.max_tokens ? ` / ${formatTokens(tok.max_tokens)}` : ' (uncapped)'}
                          </span>
                        </div>
                        <div class="gh-progress mt-1.5">
                          <div
                            class="gh-progress-bar {barColorClass(tokPct)}"
                            style="width: {tok.max_tokens ? tokPct : usage.tokens > 0 ? 10 : 0}%"
                          ></div>
                        </div>
                      </div>

                      <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-2.5">
                        <div class="flex items-center justify-between gap-1 text-[11px]">
                          <span class="font-semibold text-gh-fg">Budget (USD)</span>
                          <span class="font-mono text-gh-muted">
                            {formatUSD(usage.cost)}{tok.max_cost_usd !== undefined && tok.max_cost_usd !== null
                              ? ` / ${formatUSD(tok.max_cost_usd)}`
                              : ' (uncapped)'}
                          </span>
                        </div>
                        <div class="gh-progress mt-1.5">
                          <div
                            class="gh-progress-bar {barColorClass(costPct)}"
                            style="width: {tok.max_cost_usd ? costPct : usage.cost > 0 ? 10 : 0}%"
                          ></div>
                        </div>
                      </div>

                      <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-2.5">
                        <div class="flex items-center justify-between gap-1 text-[11px]">
                          <span class="font-semibold text-gh-fg">Sandbox Limits</span>
                          <span class="font-mono text-gh-muted">
                            {tok.max_concurrent_sandboxes ?? 2} parallel
                          </span>
                        </div>
                        <div class="mt-1.5 flex flex-wrap items-center gap-1.5 font-mono text-[10px] text-gh-muted">
                          <span class="gh-pill">max verify: {tok.max_verification_runs ?? '∞'}</span>
                          <span class="gh-pill">{usage.runs} logged runs</span>
                        </div>
                      </div>
                    </div>

                    <!-- Inline Untaint & Revoke -->
                    {#if !tok.revoked_at}
                      <div class="flex flex-wrap items-center gap-2 border-t border-gh-border-muted pt-2.5">
                        {#if tok.taint_state !== 'clean'}
                          <input
                            type="text"
                            bind:value={untaintReasons[tok.id]}
                            placeholder="Operator audit justification to untaint…"
                            class="gh-input min-w-[200px] flex-1"
                          />
                          <button
                            type="button"
                            disabled={busyTokenId === tok.id}
                            data-testid="untaint-token-btn"
                            onclick={() => void handleUntaint(tok)}
                            class="gh-btn border-gh-attention-border bg-gh-attention-subtle text-gh-attention"
                          >
                            <Icons name="shield-check" size={13} />
                            <span>Untaint</span>
                          </button>
                        {/if}
                        <button
                          type="button"
                          disabled={busyTokenId === tok.id}
                          data-testid="revoke-token-btn"
                          onclick={() => void handleRevoke(tok)}
                          class="gh-btn-danger ml-auto"
                        >
                          <Icons name="x-circle" size={13} />
                          <span>Revoke</span>
                        </button>
                      </div>
                    {/if}
                  </article>
                {/each}
              </div>
            {/if}
          </section>

          <!-- Quick Copy MCP Config for This Repo -->
          <section class="gh-card" data-testid="sec-mcp-quick-config">
            <div class="gh-card-header flex-wrap">
              <div class="flex items-center gap-2">
                <Icons name="terminal" size={14} class="text-gh-done" />
                <span>Quick Copy MCP Config (<code class="font-mono">{owner}/{repo}</code>)</span>
              </div>
              <div class="flex items-center gap-2">
                <div class="gh-subnav">
                  <button
                    type="button"
                    onclick={() => (mcpSnippetKind = 'claude')}
                    class="gh-subnav-item py-0.5 text-[11px] {mcpSnippetKind === 'claude' ? 'active' : ''}"
                  >
                    Claude Code CLI
                  </button>
                  <button
                    type="button"
                    onclick={() => (mcpSnippetKind = 'cursor')}
                    class="gh-subnav-item py-0.5 text-[11px] {mcpSnippetKind === 'cursor' ? 'active' : ''}"
                  >
                    .cursor/mcp.json
                  </button>
                </div>
                <button
                  type="button"
                  onclick={() => void copyText(repoMcpSnippet, 'repo-mcp', 'MCP config snippet')}
                  class="gh-btn py-0.5 text-[11px]"
                >
                  <Icons name={copiedKey === 'repo-mcp' ? 'check' : 'copy'} size={12} />
                  <span>{copiedKey === 'repo-mcp' ? 'Copied!' : 'Copy MCP Config'}</span>
                </button>
              </div>
            </div>
            <div class="space-y-2 p-4 text-xs">
              <pre class="sec-code-block"><code>{repoMcpSnippet}</code></pre>
              <div class="flex flex-wrap items-center justify-between gap-2 text-[11px] text-gh-muted">
                <span>
                  Stateless MCP <code class="font-mono">2026-07-28</code> endpoint: <code class="font-mono text-gh-fg">{originURL}/mcp</code>
                </span>
                <button
                  type="button"
                  onclick={() => onNavigate('/agents?tab=connect')}
                  class="font-medium text-gh-accent hover:underline"
                >
                  Open full 5-client Connect Kit →
                </button>
              </div>
            </div>
          </section>
        </div>

      <!-- ==================== SECTION 2: SECURITY POLICY & GUARDRAILS ==================== -->
      {:else if activeSection === 'policy'}
        <section class="gh-card" data-testid="sec-section-policy">
          <div class="gh-card-header flex-wrap">
            <div class="flex items-center gap-2">
              <Icons name="shield-check" size={15} class="text-gh-accent" />
              <span>Security Policy &amp; HITL Guardrails</span>
            </div>
            <span class="font-mono text-[11px] font-normal text-gh-muted">{owner}/{repo}</span>
          </div>

          <form onsubmit={handleSavePolicy} class="space-y-5 p-4 text-xs" data-testid="repo-policy-form">
            <!-- Push Secret Scan & Debounce -->
            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/50 p-3">
                <label for="sec-pol-secret-scan" class="block font-semibold text-gh-fg">
                  Push Secret Scanning (<code class="font-mono">secret_scan_push_enabled</code>)
                </label>
                <p class="mt-0.5 text-[11px] text-gh-muted">
                  Inspect commits and diffs for API keys, tokens, and private keys before accepting pushes.
                </p>
                <select id="sec-pol-secret-scan" bind:value={secretScanPushMode} class="gh-input mt-2 w-full">
                  <option value="default">Inherit server default</option>
                  <option value="enabled">Enabled (block leaked secrets)</option>
                  <option value="disabled">Disabled</option>
                </select>
              </div>

              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/50 p-3">
                <label for="sec-pol-debounce" class="block font-semibold text-gh-fg">
                  Verification Debounce (<code class="font-mono">debounce_window_sec</code>)
                </label>
                <p class="mt-0.5 text-[11px] text-gh-muted">
                  Coalesce rapid agent verification triggers within this window (seconds) to prevent sandbox storms.
                </p>
                <input
                  id="sec-pol-debounce"
                  type="number"
                  min="0"
                  bind:value={debounceWindowSec}
                  class="gh-input mt-2 w-full font-mono"
                />
              </div>
            </div>

            <!-- Visual Tag-Chip Editors for Path & Branch Guardrails -->
            <div class="space-y-3 border-t border-gh-border-muted pt-4">
              <h3 class="text-xs font-semibold uppercase tracking-wide text-gh-muted">
                Path &amp; Branch Protection Rules
              </h3>

              <!-- read_deny_path_globs -->
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/40 p-3">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <label for="sec-read-deny-input" class="font-semibold text-gh-fg">
                    Read-Deny Path Globs (<code class="font-mono text-gh-danger">read_deny_path_globs</code>)
                  </label>
                  <span class="text-[11px] text-gh-muted">Hard-blocked from agent reads &amp; lexical search</span>
                </div>
                <div class="mt-2 flex flex-wrap gap-1.5">
                  {#if readDenyGlobs.length === 0}
                    <span class="text-[11px] italic text-gh-muted">No read-deny globs configured.</span>
                  {:else}
                    {#each readDenyGlobs as glob (glob)}
                      <span class="gh-pill gh-pill-danger font-mono">
                        <span>{glob}</span>
                        <button
                          type="button"
                          aria-label="Remove {glob}"
                          onclick={() => (readDenyGlobs = readDenyGlobs.filter((g) => g !== glob))}
                          class="ml-0.5 hover:opacity-75"
                        >
                          <Icons name="x" size={10} />
                        </button>
                      </span>
                    {/each}
                  {/if}
                </div>
                <div class="mt-2 flex items-center gap-2">
                  <input
                    id="sec-read-deny-input"
                    type="text"
                    bind:value={readDenyDraft}
                    onkeydown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        addReadDenyTag();
                      }
                    }}
                    placeholder="e.g. .env*, secrets/**, **/*.pem (press Enter)"
                    class="gh-input flex-1 font-mono"
                    data-testid="sec-read-deny-input"
                  />
                  <button type="button" onclick={addReadDenyTag} class="gh-btn">
                    <Icons name="plus" size={12} />
                    <span>Add</span>
                  </button>
                </div>
              </div>

              <!-- sensitive_path_globs -->
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/40 p-3">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <label for="sec-sensitive-input" class="font-semibold text-gh-fg">
                    Sensitive Path Globs (<code class="font-mono text-gh-attention">sensitive_path_globs</code>)
                  </label>
                  <span class="text-[11px] text-gh-muted">Triggers heightened review &amp; taint sensitivity</span>
                </div>
                <div class="mt-2 flex flex-wrap gap-1.5">
                  {#if sensitiveGlobs.length === 0}
                    <span class="text-[11px] italic text-gh-muted">No sensitive path globs configured.</span>
                  {:else}
                    {#each sensitiveGlobs as glob (glob)}
                      <span class="gh-pill gh-pill-attention font-mono">
                        <span>{glob}</span>
                        <button
                          type="button"
                          aria-label="Remove {glob}"
                          onclick={() => (sensitiveGlobs = sensitiveGlobs.filter((g) => g !== glob))}
                          class="ml-0.5 hover:opacity-75"
                        >
                          <Icons name="x" size={10} />
                        </button>
                      </span>
                    {/each}
                  {/if}
                </div>
                <div class="mt-2 flex items-center gap-2">
                  <input
                    id="sec-sensitive-input"
                    type="text"
                    bind:value={sensitiveDraft}
                    onkeydown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        addSensitiveTag();
                      }
                    }}
                    placeholder="e.g. internal/auth/**, .github/workflows/**"
                    class="gh-input flex-1 font-mono"
                    data-testid="sec-sensitive-input"
                  />
                  <button type="button" onclick={addSensitiveTag} class="gh-btn">
                    <Icons name="plus" size={12} />
                    <span>Add</span>
                  </button>
                </div>
              </div>

              <!-- protected_branches -->
              <div class="rounded-md border border-gh-border-muted bg-gh-subtle/40 p-3">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <label for="sec-branches-input" class="font-semibold text-gh-fg">
                    Protected Branches (<code class="font-mono text-gh-accent">protected_branches</code>)
                  </label>
                  <span class="text-[11px] text-gh-muted">Direct non-stack pushes blocked on matching refs</span>
                </div>
                <div class="mt-2 flex flex-wrap gap-1.5">
                  {#if protectedBranches.length === 0}
                    <span class="text-[11px] italic text-gh-muted">No explicit protected branch patterns.</span>
                  {:else}
                    {#each protectedBranches as br (br)}
                      <span class="gh-pill gh-pill-accent font-mono">
                        <span>{br}</span>
                        <button
                          type="button"
                          aria-label="Remove {br}"
                          onclick={() => (protectedBranches = protectedBranches.filter((b) => b !== br))}
                          class="ml-0.5 hover:opacity-75"
                        >
                          <Icons name="x" size={10} />
                        </button>
                      </span>
                    {/each}
                  {/if}
                </div>
                <div class="mt-2 flex items-center gap-2">
                  <input
                    id="sec-branches-input"
                    type="text"
                    bind:value={protectedBranchDraft}
                    onkeydown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        addProtectedBranchTag();
                      }
                    }}
                    placeholder="e.g. main, release/*"
                    class="gh-input flex-1 font-mono"
                    data-testid="sec-protected-branches-input"
                  />
                  <button type="button" onclick={addProtectedBranchTag} class="gh-btn">
                    <Icons name="plus" size={12} />
                    <span>Add</span>
                  </button>
                </div>
              </div>
            </div>

            <!-- Boolean Guardrails Matrix -->
            <div class="space-y-3 border-t border-gh-border-muted pt-4">
              <h3 class="text-xs font-semibold uppercase tracking-wide text-gh-muted">
                HITL Gates, Attestation &amp; Agent Boundaries
              </h3>

              <div class="grid grid-cols-1 gap-2.5 md:grid-cols-2">
                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={requirePlanGate}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">require_plan_gate</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Require HITL-1 plan approval before unlocking agent write scopes
                    </span>
                  </span>
                </label>

                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={requireVerification}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">require_verification</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Require passed VerificationBundle bound to head <code class="font-mono">tree_sha</code> before merge
                    </span>
                  </span>
                </label>

                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={requireAttestationOnMerge}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">require_attestation_on_merge</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Require verified Ed25519 <code class="font-mono">in-toto</code> DSSE signature before merging
                    </span>
                  </span>
                </label>

                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={requireCodeOwners}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">require_codeowners</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Require HITL-2 approval from matched <code class="font-mono">CODEOWNERS</code> reviewers
                    </span>
                  </span>
                </label>

                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={requireUntaintBeforeWrite}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">require_hitl_untaint_before_write</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Force explicit human untaint review before tainted tokens resume writes
                    </span>
                  </span>
                </label>

                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={allowCleanAgentsMD}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">allow_clean_agents_md_edit</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Permit clean agent sessions to propose edits to <code class="font-mono">AGENTS.md</code>
                    </span>
                  </span>
                </label>

                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={allowOperatorApproveAgent}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">allow_operator_approve_agent</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Allow human operators to approve stacks authored by their own coding agent
                    </span>
                  </span>
                </label>

                <label class="sec-toggle-card">
                  <input
                    type="checkbox"
                    bind:checked={allowHumanSelfApprove}
                    class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis"
                  />
                  <span>
                    <strong class="font-mono text-gh-fg">allow_human_self_approve</strong>
                    <span class="block text-[11px] text-gh-muted">
                      Permit human operators to self-approve directly authored commits (disable for strict 2-person HITL)
                    </span>
                  </span>
                </label>
              </div>
            </div>

            <div class="flex flex-wrap items-center justify-end gap-2 border-t border-gh-border-muted pt-4">
              <button
                type="button"
                onclick={() => syncPolicyFromRepo(selectedRepo)}
                class="gh-btn"
              >
                Reset
              </button>
              <button
                type="submit"
                disabled={savingPolicy}
                data-testid="save-policy-btn"
                class="gh-btn-primary"
              >
                <Icons name="shield-check" size={13} />
                <span>{savingPolicy ? 'Saving Policy…' : 'Save Security Policy'}</span>
              </button>
            </div>
          </form>
        </section>

      <!-- ==================== SECTION 3: IMMUTABLE AUDIT LEDGER ==================== -->
      {:else if activeSection === 'audit'}
        <div data-testid="sec-section-audit">
          <AuditPanel
            {owner}
            {repo}
            events={auditEvents}
            nextCursor={auditNextCursor}
            loadingMore={loadingAuditMore}
            onLoadMore={loadMoreAudit}
            onRefresh={() => refreshAudit(owner, repo)}
            {onNotify}
          />
        </div>
      {/if}
    </div>
  </div>
</div>

<style>
  .sec-layout-grid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 20px;
    align-items: start;
  }

  @media (min-width: 1024px) {
    .sec-layout-grid {
      grid-template-columns: 284px minmax(0, 1fr);
    }
  }

  .sec-kpi-danger {
    border-color: var(--danger-border);
    background-color: var(--danger-subtle);
  }

  .sec-nav-item {
    display: block;
    width: 100%;
    padding: 8px 10px;
    border-radius: var(--gh-rounded-md);
    border: 1px solid transparent;
    background-color: transparent;
    transition: background-color 100ms ease-out, border-color 100ms ease-out;
  }

  .sec-nav-item:hover {
    background-color: var(--canvas-subtle);
  }

  .sec-nav-item.active {
    background-color: var(--accent-subtle);
    border-color: var(--accent-border);
  }

  .sec-toggle-card {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    padding: 10px 12px;
    border-radius: var(--gh-rounded-md);
    border: 1px solid var(--border-muted);
    background-color: var(--canvas-subtle);
    cursor: pointer;
    transition: border-color 100ms ease-out;
  }

  .sec-toggle-card:hover {
    border-color: var(--border-default);
  }

  .sec-bar-accent {
    background-color: var(--accent-emphasis);
  }

  .sec-bar-attention {
    background-color: var(--attention-emphasis);
  }

  .sec-bar-danger {
    background-color: var(--danger-emphasis);
  }

  .sec-code-block {
    margin: 0;
    padding: 10px 12px;
    border-radius: var(--gh-rounded-md);
    border: 1px solid var(--border-default);
    background-color: var(--canvas-inset);
    color: var(--fg-default);
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 11.5px;
    line-height: 1.55;
    overflow-x: auto;
    white-space: pre;
  }

  .sec-code-inline {
    padding: 5px 8px;
    border-radius: var(--gh-rounded-sm);
    border: 1px solid var(--border-default);
    background-color: var(--canvas-default);
    color: var(--fg-default);
    font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace;
    font-size: 11px;
  }
</style>
