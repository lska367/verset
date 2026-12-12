<script lang="ts">
  import type { AgentIdentity, CapabilityToken, Intent, MintTokenResponse, Repository } from '../types';
  import * as api from '../api';
  import { formatUTC, parseRepoPolicy, shortID, statusBadgeClasses } from '../format';

  interface Props {
    selectedRepo: Repository | null;
    agents: AgentIdentity[];
    tokens: CapabilityToken[];
    intents: Intent[];
    onRepositoriesChanged: (selectSlug?: string) => Promise<void>;
    onAgentsChanged: () => Promise<void>;
    onTokensChanged: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    selectedRepo,
    agents,
    tokens,
    intents,
    onRepositoriesChanged,
    onAgentsChanged,
    onTokensChanged,
    onNotify
  }: Props = $props();

  // Create Repository Form
  let newOwnerSlug = $state('acme');
  let newRepoName = $state('');
  let newRepoDesc = $state('');
  let newRepoVisibility = $state<'private' | 'internal' | 'public'>('private');
  let newDefaultBranch = $state('main');
  let creatingRepo = $state(false);

  // Mirror Config
  let mirrorEnabled = $state(false);
  let mirrorProvider = $state('github');
  let mirrorUpstreamURL = $state('');
  let mirrorTrunkBranch = $state('main');
  let mirrorInterval = $state('15m');
  let savingMirror = $state(false);
  let syncingMirror = $state(false);

  // Policy Config
  let allowOperatorApprove = $state(true);
  let allowHumanSelfApprove = $state(false);
  let requirePlanGate = $state(true);
  let requireVerification = $state(true);
  let requireUntaint = $state(false);
  let savingPolicy = $state(false);

  // Register Agent Identity
  let newAgentSlug = $state('');
  let newAgentDisplayName = $state('');
  let newAgentKind = $state('local_cli');
  let newAgentRuntime = $state('claude-code');
  let creatingAgent = $state(false);

  // Mint vsc_ Token Form
  const ALL_SCOPES = [
    'read:repo',
    'read:external_context',
    'write:intent_plan',
    'write:changes',
    'exec:verify',
    'write:telemetry',
    'write:review_feedback'
  ];
  let mintAgentId = $state('');
  let mintIntentId = $state('');
  let mintScopes = $state<string[]>(['read:repo', 'write:intent_plan', 'exec:verify', 'write:telemetry']);
  let mintPathGlobs = $state('**');
  let mintTTLSeconds = $state(14400);
  let mintMaxTokens = $state(2000000);
  let mintMaxVerifyRuns = $state(15);
  let mintingToken = $state(false);
  let mintedSecret = $state<MintTokenResponse | null>(null);
  let untaintReasons = $state<Record<string, string>>({});

  $effect(() => {
    if (selectedRepo) {
      mirrorEnabled = selectedRepo.mirror_enabled;
      mirrorUpstreamURL = selectedRepo.mirror_upstream_url ?? '';
      mirrorTrunkBranch = selectedRepo.default_branch || 'main';
      const sec = selectedRepo.mirror_interval_sec ?? 900;
      mirrorInterval = sec > 0 ? `${Math.max(1, Math.round(sec / 60))}m` : '0';

      const pol = parseRepoPolicy(selectedRepo.policy_json);
      allowOperatorApprove = pol.allow_operator_approve_agent;
      allowHumanSelfApprove = pol.allow_human_self_approve;
      requirePlanGate = pol.require_plan_gate;
      requireVerification = pol.require_verification;
      requireUntaint = pol.require_hitl_untaint_before_write;
    }
  });

  $effect(() => {
    if (!mintAgentId && agents.length > 0) {
      mintAgentId = agents[0].id;
    }
  });

  async function handleCreateRepo(e: SubmitEvent) {
    e.preventDefault();
    if (!newOwnerSlug.trim() || !newRepoName.trim()) return;
    creatingRepo = true;
    try {
      const created = await api.createRepository({
        owner_slug: newOwnerSlug.trim(),
        name: newRepoName.trim(),
        description: newRepoDesc.trim(),
        visibility: newRepoVisibility,
        default_branch: newDefaultBranch.trim() || 'main'
      });
      newRepoName = '';
      newRepoDesc = '';
      await onRepositoriesChanged(`${created.owner_slug}/${created.name}`);
      onNotify('success', `Repository ${created.owner_slug}/${created.name} initialized`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create repository');
    } finally {
      creatingRepo = false;
    }
  }

  async function handleSavePolicy(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo) return;
    savingPolicy = true;
    try {
      await api.updateRepositoryPolicy(selectedRepo.owner_slug, selectedRepo.name, {
        allow_operator_approve_agent: allowOperatorApprove,
        allow_human_self_approve: allowHumanSelfApprove,
        require_plan_gate: requirePlanGate,
        require_verification: requireVerification,
        require_hitl_untaint_before_write: requireUntaint
      });
      await onRepositoriesChanged();
      onNotify('success', 'Updated repository HITL policy');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update policy');
    } finally {
      savingPolicy = false;
    }
  }

  async function handleSaveMirror(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo) return;
    savingMirror = true;
    try {
      await api.updateMirror(selectedRepo.owner_slug, selectedRepo.name, {
        enabled: mirrorEnabled,
        provider: mirrorProvider,
        upstream_url: mirrorUpstreamURL.trim(),
        upstream_trunk_branch: mirrorTrunkBranch.trim() || 'main',
        sync_interval: mirrorInterval.trim() || '15m'
      });
      await onRepositoriesChanged();
      onNotify('success', 'Saved upstream mirror configuration');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update mirror');
    } finally {
      savingMirror = false;
    }
  }

  async function handleSyncMirror() {
    if (!selectedRepo) return;
    syncingMirror = true;
    try {
      const res = await api.syncMirror(selectedRepo.owner_slug, selectedRepo.name);
      await onRepositoriesChanged();
      onNotify('success', res.updated ? `Mirror synced (${shortID(res.new_head_sha, 10)})` : 'Mirror already up-to-date');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Mirror sync failed');
    } finally {
      syncingMirror = false;
    }
  }

  async function handleCreateAgent(e: SubmitEvent) {
    e.preventDefault();
    if (!newAgentSlug.trim() || !newAgentDisplayName.trim()) return;
    creatingAgent = true;
    try {
      const ag = await api.createAgent({
        slug: newAgentSlug.trim(),
        display_name: newAgentDisplayName.trim(),
        agent_kind: newAgentKind,
        runtime_family: newAgentRuntime.trim() || 'custom'
      });
      newAgentSlug = '';
      newAgentDisplayName = '';
      await onAgentsChanged();
      mintAgentId = ag.id;
      onNotify('success', `Registered agent ${ag.slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to register agent');
    } finally {
      creatingAgent = false;
    }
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
    if (!selectedRepo || !mintAgentId) return;
    mintingToken = true;
    try {
      const globs = mintPathGlobs
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const res = await api.mintToken(selectedRepo.owner_slug, selectedRepo.name, {
        agent_identity_id: mintAgentId,
        intent_id: mintIntentId || null,
        scopes: mintScopes,
        path_globs: globs.length > 0 ? globs : ['**'],
        ttl_seconds: Number(mintTTLSeconds) || 14400,
        max_token_budget: Number(mintMaxTokens) || 2000000,
        max_verification_runs: Number(mintMaxVerifyRuns) || 15
      });
      mintedSecret = res;
      await onTokensChanged();
      onNotify('success', `Minted vsc_ capability token (${res.token_hint})`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to mint vsc_ token');
    } finally {
      mintingToken = false;
    }
  }

  async function handleUntaint(tokenId: string) {
    if (!selectedRepo) return;
    const reason = (untaintReasons[tokenId] || 'Reviewed external context in HITL workbench').trim();
    try {
      await api.untaintToken(selectedRepo.owner_slug, selectedRepo.name, tokenId, reason);
      await onTokensChanged();
      onNotify('success', `Untainted token ${shortID(tokenId)}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to untaint token');
    }
  }

  async function handleRevoke(tokenId: string) {
    if (!selectedRepo) return;
    try {
      await api.revokeToken(selectedRepo.owner_slug, selectedRepo.name, tokenId);
      await onTokensChanged();
      onNotify('success', `Revoked token ${shortID(tokenId)}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to revoke token');
    }
  }

  async function copyToken(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      onNotify('success', 'Copied vsc_ token to clipboard');
    } catch {
      onNotify('error', 'Clipboard copy failed');
    }
  }
</script>

<div class="space-y-6" data-testid="repos-tokens-workbench">
  <!-- Top Row: Create Repo + Mirror + Policy -->
  <div class="grid grid-cols-1 gap-4 lg:grid-cols-3">
    <!-- Create Repository -->
    <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900">
      <h2 class="text-sm font-semibold text-slate-900 dark:text-white">Create Repository</h2>
      <p class="mt-0.5 text-xs text-slate-500 dark:text-slate-400">Initializes bare Git + Jujutsu (`jj`) repo on server</p>

      <form onsubmit={handleCreateRepo} class="mt-3 space-y-2.5 text-xs" data-testid="create-repo-form">
        <div class="grid grid-cols-2 gap-2">
          <div>
            <label for="new-repo-owner" class="block text-[11px] text-slate-500">Owner Slug</label>
            <input
              id="new-repo-owner"
              data-testid="create-repo-owner"
              required
              bind:value={newOwnerSlug}
              class="mt-1 w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950"
            />
          </div>
          <div>
            <label for="new-repo-name" class="block text-[11px] text-slate-500">Repo Name</label>
            <input
              id="new-repo-name"
              data-testid="create-repo-name"
              required
              bind:value={newRepoName}
              placeholder="core"
              class="mt-1 w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950"
            />
          </div>
        </div>
        <input
          type="text"
          bind:value={newRepoDesc}
          placeholder="Description..."
          class="w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 dark:border-slate-700 dark:bg-slate-950"
        />
        <div class="grid grid-cols-2 gap-2">
          <select
            bind:value={newRepoVisibility}
            aria-label="Repository visibility"
            class="rounded border border-slate-300 bg-white px-2 py-1.5 dark:border-slate-700 dark:bg-slate-950"
          >
            <option value="private">private</option>
            <option value="internal">internal</option>
            <option value="public">public</option>
          </select>
          <input
            type="text"
            bind:value={newDefaultBranch}
            placeholder="main"
            aria-label="Default branch"
            class="rounded border border-slate-300 bg-white px-2.5 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950"
          />
        </div>
        <button
          type="submit"
          disabled={creatingRepo || !newRepoName.trim()}
          data-testid="create-repo-submit"
          class="w-full rounded-md bg-sky-600 px-3 py-1.5 font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
        >
          {creatingRepo ? 'Initializing...' : 'Create Repository'}
        </button>
      </form>
    </section>

    <!-- Upstream Mirror Bridge -->
    <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900" data-testid="mirror-panel">
      <div class="flex items-center justify-between gap-2">
        <h2 class="text-sm font-semibold text-slate-900 dark:text-white">Upstream Git Mirror</h2>
        {#if selectedRepo}
          <span class="rounded border px-2 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(selectedRepo.mirror_last_status ?? 'never')}">
            {selectedRepo.mirror_last_status ?? 'never'}
          </span>
        {/if}
      </div>

      {#if !selectedRepo}
        <p class="mt-4 text-xs text-slate-500">Select a repository to configure or trigger upstream mirror sync.</p>
      {:else}
        <form onsubmit={handleSaveMirror} class="mt-3 space-y-2.5 text-xs">
          <label class="flex items-center gap-2 font-medium text-slate-700 dark:text-slate-200">
            <input type="checkbox" bind:checked={mirrorEnabled} class="rounded border-slate-300 text-sky-600" />
            <span>Enable refs/mirrors/upstream/* sync</span>
          </label>
          <input
            type="url"
            bind:value={mirrorUpstreamURL}
            data-testid="mirror-url-input"
            placeholder="https://github.com/acme/core.git"
            class="w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950"
          />
          <div class="grid grid-cols-3 gap-2">
            <select bind:value={mirrorProvider} aria-label="Mirror provider" class="rounded border border-slate-300 bg-white px-2 py-1.5 dark:border-slate-700 dark:bg-slate-950">
              <option value="github">github</option>
              <option value="gitlab">gitlab</option>
              <option value="forgejo">forgejo</option>
            </select>
            <input type="text" bind:value={mirrorTrunkBranch} placeholder="main" aria-label="Upstream trunk branch" class="rounded border border-slate-300 bg-white px-2 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950" />
            <input type="text" bind:value={mirrorInterval} placeholder="15m" aria-label="Sync interval" class="rounded border border-slate-300 bg-white px-2 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950" />
          </div>
          {#if selectedRepo.mirror_last_synced_at}
            <p class="font-mono text-[11px] text-slate-500">Last synced: {formatUTC(selectedRepo.mirror_last_synced_at)}</p>
          {/if}
          {#if selectedRepo.mirror_last_error}
            <p class="rounded border border-rose-500/30 bg-rose-500/10 p-2 font-mono text-[11px] text-rose-700 dark:text-rose-300">
              {selectedRepo.mirror_last_error}
            </p>
          {/if}
          <div class="flex flex-wrap gap-2">
            <button
              type="submit"
              disabled={savingMirror}
              data-testid="mirror-save-btn"
              class="rounded bg-slate-800 px-3 py-1.5 font-medium text-white hover:bg-slate-700 dark:bg-slate-700 dark:hover:bg-slate-600"
            >
              {savingMirror ? 'Saving...' : 'Save Mirror'}
            </button>
            <button
              type="button"
              disabled={syncingMirror}
              data-testid="mirror-sync-btn"
              onclick={handleSyncMirror}
              class="rounded bg-sky-600 px-3 py-1.5 font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
            >
              {syncingMirror ? 'Syncing...' : 'Sync Mirror Now'}
            </button>
          </div>
        </form>
      {/if}
    </section>

    <!-- HITL & Isolation Policy -->
    <section class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900">
      <h2 class="text-sm font-semibold text-slate-900 dark:text-white">Repository Security Policy</h2>
      {#if !selectedRepo}
        <p class="mt-4 text-xs text-slate-500">Select a repository to manage Author/Approver and Plan Gate rules.</p>
      {:else}
        <form onsubmit={handleSavePolicy} class="mt-3 space-y-2 text-xs" data-testid="repo-policy-form">
          <label class="flex items-center gap-2">
            <input type="checkbox" bind:checked={requirePlanGate} class="rounded border-slate-300 text-sky-600" />
            <span>require_plan_gate (HITL-1 before writes)</span>
          </label>
          <label class="flex items-center gap-2">
            <input type="checkbox" bind:checked={requireVerification} class="rounded border-slate-300 text-sky-600" />
            <span>require_verification (passed bundle for merge)</span>
          </label>
          <label class="flex items-center gap-2">
            <input type="checkbox" bind:checked={allowOperatorApprove} class="rounded border-slate-300 text-sky-600" />
            <span>allow_operator_approve_agent</span>
          </label>
          <label class="flex items-center gap-2">
            <input type="checkbox" bind:checked={allowHumanSelfApprove} class="rounded border-slate-300 text-sky-600" />
            <span>allow_human_self_approve</span>
          </label>
          <label class="flex items-center gap-2">
            <input type="checkbox" bind:checked={requireUntaint} class="rounded border-slate-300 text-sky-600" />
            <span>require_hitl_untaint_before_write</span>
          </label>
          <button
            type="submit"
            disabled={savingPolicy}
            data-testid="save-policy-btn"
            class="mt-2 rounded bg-slate-800 px-3 py-1.5 font-medium text-white hover:bg-slate-700 dark:bg-sky-600 dark:hover:bg-sky-500"
          >
            {savingPolicy ? 'Saving...' : 'Update Policy'}
          </button>
        </form>
      {/if}
    </section>
  </div>

  <!-- Bottom Row: Agent Identities + Zero-Trust vsc_ Capability Tokens -->
  <div class="grid grid-cols-1 gap-4 lg:grid-cols-12" data-testid="tokens-panel">
    <!-- Agent Identities + Mint Token -->
    <section class="space-y-4 lg:col-span-5">
      <div class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900">
        <h3 class="text-sm font-semibold text-slate-900 dark:text-white">Mint Scoped <code class="font-mono text-sky-500">vsc_</code> Token (Human-Only)</h3>
        {#if !selectedRepo}
          <p class="mt-2 text-xs text-slate-500">Select a repository first.</p>
        {:else}
          <form onsubmit={handleMintToken} class="mt-3 space-y-2.5 text-xs" data-testid="mint-token-form">
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <div>
                <label for="mint-agent-select" class="block text-[11px] text-slate-500">Agent Identity</label>
                <select
                  id="mint-agent-select"
                  bind:value={mintAgentId}
                  data-testid="mint-token-agent-select"
                  class="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1.5 dark:border-slate-700 dark:bg-slate-950"
                >
                  {#if agents.length === 0}
                    <option value="">No registered agents</option>
                  {:else}
                    {#each agents as ag (ag.id)}
                      <option value={ag.id}>{ag.slug} ({ag.agent_kind})</option>
                    {/each}
                  {/if}
                </select>
              </div>
              <div>
                <label for="mint-intent-select" class="block text-[11px] text-slate-500">Optional Intent Binding</label>
                <select
                  id="mint-intent-select"
                  bind:value={mintIntentId}
                  data-testid="mint-token-intent-select"
                  class="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1.5 dark:border-slate-700 dark:bg-slate-950"
                >
                  <option value="">Repo-wide (no intent)</option>
                  {#each intents as intent (intent.id)}
                    <option value={intent.id}>#{intent.sequence_no} {intent.title}</option>
                  {/each}
                </select>
              </div>
            </div>

            <div>
              <div class="text-[11px] text-slate-500">Capability Scopes</div>
              <div class="mt-1 flex flex-wrap gap-1.5">
                {#each ALL_SCOPES as scope (scope)}
                  <label class="flex items-center gap-1 rounded border border-slate-200 bg-slate-50 px-2 py-1 font-mono text-[11px] dark:border-slate-800 dark:bg-slate-950">
                    <input
                      type="checkbox"
                      checked={mintScopes.includes(scope)}
                      onchange={() => toggleScope(scope)}
                      class="rounded border-slate-300 text-sky-600"
                    />
                    <span>{scope}</span>
                  </label>
                {/each}
              </div>
            </div>

            <div>
              <label for="mint-path-globs" class="block text-[11px] text-slate-500">Allowed write_path_globs (comma/newline)</label>
              <textarea
                id="mint-path-globs"
                rows="2"
                bind:value={mintPathGlobs}
                data-testid="mint-token-globs"
                class="mt-1 w-full rounded border border-slate-300 bg-white p-2 font-mono dark:border-slate-700 dark:bg-slate-950"
              ></textarea>
            </div>

            <div class="grid grid-cols-3 gap-2">
              <div>
                <label for="mint-ttl" class="block text-[11px] text-slate-500">TTL (sec)</label>
                <input id="mint-ttl" type="number" min="60" bind:value={mintTTLSeconds} class="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 font-mono dark:border-slate-700 dark:bg-slate-950" />
              </div>
              <div>
                <label for="mint-budget" class="block text-[11px] text-slate-500">Max Tokens</label>
                <input id="mint-budget" type="number" min="1000" bind:value={mintMaxTokens} class="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 font-mono dark:border-slate-700 dark:bg-slate-950" />
              </div>
              <div>
                <label for="mint-runs" class="block text-[11px] text-slate-500">Verify Runs</label>
                <input id="mint-runs" type="number" min="1" bind:value={mintMaxVerifyRuns} class="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 font-mono dark:border-slate-700 dark:bg-slate-950" />
              </div>
            </div>

            <button
              type="submit"
              disabled={mintingToken || !mintAgentId}
              data-testid="mint-token-submit"
              class="w-full rounded-md bg-sky-600 px-3 py-1.5 font-semibold text-white hover:bg-sky-500 disabled:opacity-50"
            >
              {mintingToken ? 'Minting...' : 'Mint vsc_ Capability Token'}
            </button>
          </form>

          {#if mintedSecret}
            <div class="mt-3 rounded-md border border-emerald-500/40 bg-emerald-500/10 p-3 text-xs" data-testid="minted-token-secret">
              <div class="font-semibold text-emerald-800 dark:text-emerald-300">
                One-Time Plaintext Token (copy now — never stored or shown again)
              </div>
              <div class="mt-1.5 flex items-center gap-2">
                <code class="flex-1 overflow-x-auto rounded bg-slate-950 px-2.5 py-1.5 font-mono text-[11px] text-emerald-300">
                  {mintedSecret.plaintext_token}
                </code>
                <button
                  type="button"
                  onclick={() => copyToken(mintedSecret!.plaintext_token)}
                  class="rounded bg-emerald-700 px-2.5 py-1.5 text-white hover:bg-emerald-600"
                >
                  Copy
                </button>
              </div>
            </div>
          {/if}
        {/if}
      </div>

      <!-- Register Agent Identity -->
      <div class="rounded-lg border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900">
        <h3 class="text-sm font-semibold text-slate-900 dark:text-white">Register Agent Identity ({agents.length})</h3>
        <form onsubmit={handleCreateAgent} class="mt-2.5 grid grid-cols-2 gap-2 text-xs" data-testid="create-agent-form">
          <input required bind:value={newAgentSlug} data-testid="create-agent-slug" placeholder="claude-code-local" class="rounded border border-slate-300 bg-white px-2.5 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950" />
          <input required bind:value={newAgentDisplayName} data-testid="create-agent-name" placeholder="Claude Code Local" class="rounded border border-slate-300 bg-white px-2.5 py-1.5 dark:border-slate-700 dark:bg-slate-950" />
          <select bind:value={newAgentKind} aria-label="Agent kind" class="rounded border border-slate-300 bg-white px-2 py-1.5 dark:border-slate-700 dark:bg-slate-950">
            <option value="local_cli">local_cli</option>
            <option value="ide_agent">ide_agent</option>
            <option value="cloud_runner">cloud_runner</option>
            <option value="review_bot">review_bot</option>
          </select>
          <input bind:value={newAgentRuntime} placeholder="claude-code" class="rounded border border-slate-300 bg-white px-2.5 py-1.5 font-mono dark:border-slate-700 dark:bg-slate-950" />
          <button
            type="submit"
            disabled={creatingAgent}
            data-testid="create-agent-submit"
            class="col-span-2 rounded bg-slate-800 px-3 py-1.5 font-medium text-white hover:bg-slate-700 dark:bg-slate-700 dark:hover:bg-slate-600"
          >
            {creatingAgent ? 'Registering...' : 'Register Agent'}
          </button>
        </form>
      </div>
    </section>

    <!-- Tokens Table -->
    <section class="rounded-lg border border-slate-200 bg-white p-4 lg:col-span-7 dark:border-slate-800 dark:bg-slate-900">
      <div class="flex items-center justify-between gap-2">
        <h3 class="text-sm font-semibold text-slate-900 dark:text-white">
          Repository Capability Tokens ({tokens.length})
        </h3>
        <span class="text-xs text-slate-500">Zero-trust sticky taint &amp; path_globs enforcement</span>
      </div>

      <div class="mt-3 space-y-2.5" data-testid="tokens-table">
        {#if tokens.length === 0}
          <div class="rounded-md border border-dashed border-slate-300 p-6 text-center text-xs text-slate-500 dark:border-slate-700">
            No capability tokens issued for this repository.
          </div>
        {:else}
          {#each tokens as tok (tok.id)}
            <div class="rounded-md border border-slate-200 bg-slate-50/70 p-3 text-xs dark:border-slate-800 dark:bg-slate-950/70" data-testid="token-row-{tok.id}">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-2">
                  <code class="font-mono font-semibold text-slate-900 dark:text-white">{tok.token_hint}</code>
                  <span data-testid="token-taint-badge" class="rounded border px-1.5 py-0.5 text-[10px] font-semibold uppercase {statusBadgeClasses(tok.taint_state)}">
                    {tok.taint_state}
                  </span>
                  {#if tok.revoked_at}
                    <span class="rounded border border-rose-500/40 bg-rose-500/15 px-1.5 py-0.5 text-[10px] font-semibold uppercase text-rose-700 dark:text-rose-300">
                      revoked
                    </span>
                  {/if}
                </div>
                <span class="font-mono text-[11px] text-slate-500">exp:{formatUTC(tok.expires_at)}</span>
              </div>

              {#if tok.taint_reason}
                <p class="mt-1 font-mono text-[11px] text-amber-700 dark:text-amber-300">taint_reason: {tok.taint_reason}</p>
              {/if}

              <div class="mt-2 flex flex-wrap gap-1">
                {#each tok.scopes ?? [] as sc (sc)}
                  <span class="rounded bg-slate-200/80 px-1.5 py-0.5 font-mono text-[10px] text-slate-700 dark:bg-slate-800 dark:text-slate-300">{sc}</span>
                {/each}
              </div>

              <div class="mt-1.5 flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-slate-600 dark:text-slate-400">
                <span>path_globs:</span>
                {#each tok.write_path_globs ?? [] as g (g)}
                  <code class="rounded border border-sky-500/30 bg-sky-500/10 px-1.5 py-0.5 text-sky-700 dark:text-sky-300">{g}</code>
                {/each}
              </div>

              {#if !tok.revoked_at}
                <div class="mt-2.5 flex flex-wrap items-center gap-2 border-t border-slate-200 pt-2 dark:border-slate-800">
                  {#if tok.taint_state !== 'clean'}
                    <input
                      type="text"
                      bind:value={untaintReasons[tok.id]}
                      placeholder="Untaint verification reason..."
                      class="min-w-[180px] flex-1 rounded border border-slate-300 bg-white px-2 py-1 text-xs dark:border-slate-700 dark:bg-slate-900"
                    />
                    <button
                      type="button"
                      data-testid="untaint-token-btn"
                      onclick={() => handleUntaint(tok.id)}
                      class="rounded bg-amber-600 px-2.5 py-1 font-medium text-white hover:bg-amber-500"
                    >
                      Untaint
                    </button>
                  {/if}
                  <button
                    type="button"
                    data-testid="revoke-token-btn"
                    onclick={() => handleRevoke(tok.id)}
                    class="ml-auto rounded border border-rose-500/40 bg-rose-500/10 px-2.5 py-1 font-medium text-rose-700 hover:bg-rose-600 hover:text-white dark:text-rose-300"
                  >
                    Revoke
                  </button>
                </div>
              {/if}
            </div>
          {/each}
        {/if}
      </div>
    </section>
  </div>
</div>
