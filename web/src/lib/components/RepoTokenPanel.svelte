<script lang="ts">
  import type { AgentIdentity, CapabilityToken, Intent, MintTokenResponse, Repository } from '../types';
  import * as api from '../api';
  import { formatUTC, parseRepoPolicy, shortID, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';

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

<!-- GitHub Repository Settings Two-Column Layout -->
<div class="grid grid-cols-1 gap-6 lg:grid-cols-12" data-testid="repos-tokens-workbench">
  <!-- Left Settings Navigation Sidebar -->
  <aside class="lg:col-span-3">
    <nav class="sticky top-28 space-y-1 text-xs" aria-label="Settings sections">
      <div class="px-3 pb-1 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">Repository</div>
      <a href="#settings-create-repo" class="flex items-center gap-2 rounded-md px-3 py-2 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="repo" size={14} class="text-gh-muted" />
        <span>Create Repository</span>
      </a>
      <a href="#settings-mirror" class="flex items-center gap-2 rounded-md px-3 py-2 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="sync" size={14} class="text-gh-muted" />
        <span>Upstream Git Mirror</span>
      </a>
      <a href="#settings-policy" class="flex items-center gap-2 rounded-md px-3 py-2 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="shield-check" size={14} class="text-gh-muted" />
        <span>Security &amp; HITL Policy</span>
      </a>

      <div class="mt-3 border-t border-gh-border-muted px-3 pb-1 pt-3 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
        Zero-Trust Access
      </div>
      <a href="#settings-tokens" class="flex items-center justify-between gap-2 rounded-md px-3 py-2 font-medium text-gh-fg hover:bg-gh-subtle">
        <span class="flex items-center gap-2">
          <Icons name="key" size={14} class="text-gh-muted" />
          <span>Capability Tokens</span>
        </span>
        <span class="gh-counter">{tokens.length}</span>
      </a>
      <a href="#settings-agents" class="flex items-center justify-between gap-2 rounded-md px-3 py-2 font-medium text-gh-fg hover:bg-gh-subtle">
        <span class="flex items-center gap-2">
          <Icons name="sparkle" size={14} class="text-gh-muted" />
          <span>Agent Identities</span>
        </span>
        <span class="gh-counter">{agents.length}</span>
      </a>
    </nav>
  </aside>

  <!-- Right Settings Sections -->
  <div class="space-y-6 lg:col-span-9">
    <!-- Section 1: Create Repository -->
    <section id="settings-create-repo" class="gh-box scroll-mt-32 overflow-hidden">
      <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
        <div>
          <h2 class="text-sm font-semibold text-gh-fg">Create Repository</h2>
          <p class="text-xs text-gh-muted">Initializes an isolated bare Git + non-colocated Jujutsu (<code class="font-mono">jj</code>) repository on the server</p>
        </div>
      </div>

      <form onsubmit={handleCreateRepo} class="space-y-3 p-4 text-xs" data-testid="create-repo-form">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="new-repo-owner" class="block font-semibold text-gh-fg">Owner Slug</label>
            <input
              id="new-repo-owner"
              data-testid="create-repo-owner"
              required
              bind:value={newOwnerSlug}
              class="gh-input mt-1 w-full font-mono"
            />
          </div>
          <div>
            <label for="new-repo-name" class="block font-semibold text-gh-fg">Repository Name</label>
            <input
              id="new-repo-name"
              data-testid="create-repo-name"
              required
              bind:value={newRepoName}
              placeholder="core"
              class="gh-input mt-1 w-full font-mono"
            />
          </div>
        </div>
        <div>
          <label for="new-repo-desc" class="block font-semibold text-gh-fg">Description <span class="font-normal text-gh-muted">(optional)</span></label>
          <input
            id="new-repo-desc"
            type="text"
            bind:value={newRepoDesc}
            placeholder="AI-native service repository…"
            class="gh-input mt-1 w-full"
          />
        </div>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="new-repo-vis" class="block font-semibold text-gh-fg">Visibility</label>
            <select
              id="new-repo-vis"
              bind:value={newRepoVisibility}
              aria-label="Repository visibility"
              class="gh-input mt-1 w-full"
            >
              <option value="private">private</option>
              <option value="internal">internal</option>
              <option value="public">public</option>
            </select>
          </div>
          <div>
            <label for="new-repo-branch" class="block font-semibold text-gh-fg">Default Branch</label>
            <input
              id="new-repo-branch"
              type="text"
              bind:value={newDefaultBranch}
              placeholder="main"
              aria-label="Default branch"
              class="gh-input mt-1 w-full font-mono"
            />
          </div>
        </div>
        <div class="border-t border-gh-border-muted pt-3">
          <button
            type="submit"
            disabled={creatingRepo || !newRepoName.trim()}
            data-testid="create-repo-submit"
            class="gh-btn-primary"
          >
            <Icons name="plus" size={14} />
            <span>{creatingRepo ? 'Initializing…' : 'Create repository'}</span>
          </button>
        </div>
      </form>
    </section>

    <!-- Section 2: Upstream Git Mirror & HITL Security Policy -->
    <div class="grid grid-cols-1 gap-6 xl:grid-cols-2">
      <!-- Upstream Git Mirror -->
      <section id="settings-mirror" class="gh-box scroll-mt-32 overflow-hidden" data-testid="mirror-panel">
        <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
          <h2 class="text-sm font-semibold text-gh-fg">Upstream Git Mirror</h2>
          {#if selectedRepo}
            <span class="gh-label border uppercase {statusBadgeClasses(selectedRepo.mirror_last_status ?? 'never')}">
              {selectedRepo.mirror_last_status ?? 'never'}
            </span>
          {/if}
        </div>

        <div class="p-4 text-xs">
          {#if !selectedRepo}
            <p class="text-gh-muted">Select a repository in the header to configure or trigger upstream mirror sync.</p>
          {:else}
            <form onsubmit={handleSaveMirror} class="space-y-3">
              <label class="flex items-center gap-2 font-medium text-gh-fg">
                <input
                  type="checkbox"
                  bind:checked={mirrorEnabled}
                  class="h-3.5 w-3.5 rounded border-gh-border accent-gh-accent-emphasis"
                />
                <span>Enable <code class="font-mono">refs/mirrors/upstream/*</code> sync</span>
              </label>

              <div>
                <label for="mirror-url" class="block font-semibold text-gh-fg">Upstream Clone URL</label>
                <input
                  id="mirror-url"
                  type="url"
                  bind:value={mirrorUpstreamURL}
                  data-testid="mirror-url-input"
                  placeholder="https://github.com/acme/core.git"
                  class="gh-input mt-1 w-full font-mono"
                />
              </div>

              <div class="grid grid-cols-3 gap-2">
                <div>
                  <label for="mirror-provider" class="block text-[11px] font-medium text-gh-muted">Provider</label>
                  <select id="mirror-provider" bind:value={mirrorProvider} aria-label="Mirror provider" class="gh-input mt-1 w-full">
                    <option value="github">github</option>
                    <option value="gitlab">gitlab</option>
                    <option value="forgejo">forgejo</option>
                  </select>
                </div>
                <div>
                  <label for="mirror-branch" class="block text-[11px] font-medium text-gh-muted">Trunk</label>
                  <input id="mirror-branch" type="text" bind:value={mirrorTrunkBranch} placeholder="main" aria-label="Upstream trunk branch" class="gh-input mt-1 w-full font-mono" />
                </div>
                <div>
                  <label for="mirror-interval" class="block text-[11px] font-medium text-gh-muted">Interval</label>
                  <input id="mirror-interval" type="text" bind:value={mirrorInterval} placeholder="15m" aria-label="Sync interval" class="gh-input mt-1 w-full font-mono" />
                </div>
              </div>

              {#if selectedRepo.mirror_last_synced_at}
                <p class="font-mono text-[11px] text-gh-muted">Last synced: {formatUTC(selectedRepo.mirror_last_synced_at)}</p>
              {/if}
              {#if selectedRepo.mirror_last_error}
                <p class="rounded-md border border-gh-danger-border bg-gh-danger-subtle p-2.5 font-mono text-[11px] text-gh-danger">
                  {selectedRepo.mirror_last_error}
                </p>
              {/if}

              <div class="flex flex-wrap gap-2 border-t border-gh-border-muted pt-3">
                <button type="submit" disabled={savingMirror} data-testid="mirror-save-btn" class="gh-btn">
                  {savingMirror ? 'Saving…' : 'Save Mirror'}
                </button>
                <button
                  type="button"
                  disabled={syncingMirror}
                  data-testid="mirror-sync-btn"
                  onclick={handleSyncMirror}
                  class="gh-btn-primary"
                >
                  <Icons name="sync" size={13} />
                  <span>{syncingMirror ? 'Syncing…' : 'Sync Mirror Now'}</span>
                </button>
              </div>
            </form>
          {/if}
        </div>
      </section>

      <!-- HITL & Isolation Security Policy -->
      <section id="settings-policy" class="gh-box scroll-mt-32 overflow-hidden">
        <div class="gh-box-header px-4 py-3">
          <h2 class="text-sm font-semibold text-gh-fg">Repository Security &amp; HITL Policy</h2>
        </div>

        <div class="p-4 text-xs">
          {#if !selectedRepo}
            <p class="text-gh-muted">Select a repository to manage Author/Approver and Plan Gate rules.</p>
          {:else}
            <form onsubmit={handleSavePolicy} class="space-y-2.5" data-testid="repo-policy-form">
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requirePlanGate} class="mt-0.5 h-3.5 w-3.5 rounded border-gh-border accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_plan_gate</strong>
                  <span class="block text-gh-muted">Require HITL-1 Plan approval before unlocking write scopes</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requireVerification} class="mt-0.5 h-3.5 w-3.5 rounded border-gh-border accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_verification</strong>
                  <span class="block text-gh-muted">Require passed VerificationBundle bound to head tree_sha before merge</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={allowOperatorApprove} class="mt-0.5 h-3.5 w-3.5 rounded border-gh-border accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">allow_operator_approve_agent</strong>
                  <span class="block text-gh-muted">Allow human operator to review &amp; approve changes authored by their agent</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={allowHumanSelfApprove} class="mt-0.5 h-3.5 w-3.5 rounded border-gh-border accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">allow_human_self_approve</strong>
                  <span class="block text-gh-muted">Permit human operators to self-approve directly authored commits</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requireUntaint} class="mt-0.5 h-3.5 w-3.5 rounded border-gh-border accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_hitl_untaint_before_write</strong>
                  <span class="block text-gh-muted">Force human review &amp; untaint before tainted tokens resume writes</span>
                </span>
              </label>
              <div class="border-t border-gh-border-muted pt-3">
                <button type="submit" disabled={savingPolicy} data-testid="save-policy-btn" class="gh-btn">
                  {savingPolicy ? 'Saving…' : 'Update Policy'}
                </button>
              </div>
            </form>
          {/if}
        </div>
      </section>
    </div>

    <!-- Section 3: Zero-Trust Capability Tokens & Agent Identities -->
    <div id="settings-tokens" class="scroll-mt-32 space-y-6" data-testid="tokens-panel">
      <!-- Mint Scoped vsc_ Token -->
      <section class="gh-box overflow-hidden">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
          <div>
            <h3 class="text-sm font-semibold text-gh-fg">
              Mint Scoped <code class="font-mono text-gh-accent">vsc_</code> Capability Token
            </h3>
            <p class="text-xs text-gh-muted">Human-Only · Short-lived tokens bound to operator × agent × repo with path globs and sticky taint</p>
          </div>
        </div>

        <div class="p-4 text-xs">
          {#if !selectedRepo}
            <p class="text-gh-muted">Select a repository first.</p>
          {:else}
            <form onsubmit={handleMintToken} class="space-y-3" data-testid="mint-token-form">
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label for="mint-agent-select" class="block font-semibold text-gh-fg">Agent Identity</label>
                  <select
                    id="mint-agent-select"
                    bind:value={mintAgentId}
                    data-testid="mint-token-agent-select"
                    class="gh-input mt-1 w-full"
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
                  <label for="mint-intent-select" class="block font-semibold text-gh-fg">Optional Intent Binding</label>
                  <select
                    id="mint-intent-select"
                    bind:value={mintIntentId}
                    data-testid="mint-token-intent-select"
                    class="gh-input mt-1 w-full"
                  >
                    <option value="">Repo-wide (no intent)</option>
                    {#each intents as intent (intent.id)}
                      <option value={intent.id}>#{intent.sequence_no} {intent.title}</option>
                    {/each}
                  </select>
                </div>
              </div>

              <div>
                <div class="font-semibold text-gh-fg">Capability Scopes</div>
                <div class="mt-1.5 flex flex-wrap gap-1.5">
                  {#each ALL_SCOPES as scope (scope)}
                    <label
                      class="inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-[11px] transition-colors {mintScopes.includes(scope)
                        ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                        : 'border-gh-border bg-gh-subtle text-gh-muted hover:text-gh-fg'}"
                    >
                      <input
                        type="checkbox"
                        checked={mintScopes.includes(scope)}
                        onchange={() => toggleScope(scope)}
                        class="h-3 w-3 rounded border-gh-border accent-gh-accent-emphasis"
                      />
                      <span>{scope}</span>
                    </label>
                  {/each}
                </div>
              </div>

              <div class="grid grid-cols-1 gap-3 md:grid-cols-12">
                <div class="md:col-span-6">
                  <label for="mint-path-globs" class="block font-semibold text-gh-fg">Allowed write_path_globs</label>
                  <textarea
                    id="mint-path-globs"
                    rows="2"
                    bind:value={mintPathGlobs}
                    data-testid="mint-token-globs"
                    class="gh-input mt-1 w-full font-mono"
                  ></textarea>
                </div>
                <div class="grid grid-cols-3 gap-2 md:col-span-6">
                  <div>
                    <label for="mint-ttl" class="block text-[11px] font-medium text-gh-muted">TTL (sec)</label>
                    <input id="mint-ttl" type="number" min="60" bind:value={mintTTLSeconds} class="gh-input mt-1 w-full font-mono" />
                  </div>
                  <div>
                    <label for="mint-budget" class="block text-[11px] font-medium text-gh-muted">Max Tokens</label>
                    <input id="mint-budget" type="number" min="1000" bind:value={mintMaxTokens} class="gh-input mt-1 w-full font-mono" />
                  </div>
                  <div>
                    <label for="mint-runs" class="block text-[11px] font-medium text-gh-muted">Verify Runs</label>
                    <input id="mint-runs" type="number" min="1" bind:value={mintMaxVerifyRuns} class="gh-input mt-1 w-full font-mono" />
                  </div>
                </div>
              </div>

              <div class="border-t border-gh-border-muted pt-3">
                <button
                  type="submit"
                  disabled={mintingToken || !mintAgentId}
                  data-testid="mint-token-submit"
                  class="gh-btn-primary"
                >
                  <Icons name="key" size={14} />
                  <span>{mintingToken ? 'Minting…' : 'Generate vsc_ capability token'}</span>
                </button>
              </div>
            </form>

            {#if mintedSecret}
              <div class="mt-4 rounded-md border border-gh-success-border bg-gh-success-subtle p-3 text-xs" data-testid="minted-token-secret">
                <div class="font-semibold text-gh-success">
                  Make sure to copy your new capability token now — you won't be able to see it again.
                </div>
                <div class="mt-2 flex items-center gap-2">
                  <code class="flex-1 overflow-x-auto rounded border border-[#30363d] bg-[#0d1117] px-3 py-1.5 font-mono text-[11px] text-[#3fb950]">
                    {mintedSecret.plaintext_token}
                  </code>
                  <button
                    type="button"
                    onclick={() => copyToken(mintedSecret!.plaintext_token)}
                    class="gh-btn-primary"
                  >
                    <Icons name="copy" size={13} />
                    <span>Copy</span>
                  </button>
                </div>
              </div>
            {/if}
          {/if}
        </div>
      </section>

      <!-- Issued Capability Tokens List (GitHub PAT List Style) -->
      <section class="gh-box overflow-hidden">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
          <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
            <span>Repository Capability Tokens</span>
            <span class="gh-counter">{tokens.length}</span>
          </div>
          <span class="text-xs text-gh-muted">Zero-trust sticky taint &amp; path_globs enforcement</span>
        </div>

        <div class="divide-y divide-gh-border-muted" data-testid="tokens-table">
          {#if tokens.length === 0}
            <div class="p-6 text-center text-xs text-gh-muted">
              No capability tokens issued for this repository.
            </div>
          {:else}
            {#each tokens as tok (tok.id)}
              <div class="p-4 text-xs" data-testid="token-row-{tok.id}">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <div class="flex flex-wrap items-center gap-2">
                    <Icons name="key" size={14} class="text-gh-muted" />
                    <code class="font-mono font-semibold text-gh-fg">{tok.token_hint}</code>
                    <span data-testid="token-taint-badge" class="gh-label border uppercase {statusBadgeClasses(tok.taint_state)}">
                      {tok.taint_state}
                    </span>
                    {#if tok.revoked_at}
                      <span class="gh-label border border-gh-danger-border bg-gh-danger-subtle uppercase text-gh-danger">
                        revoked
                      </span>
                    {/if}
                  </div>
                  <span class="font-mono text-[11px] text-gh-muted">expires {formatUTC(tok.expires_at)}</span>
                </div>

                {#if tok.taint_reason}
                  <p class="mt-2 rounded-md border border-gh-attention-border bg-gh-attention-subtle px-2.5 py-1.5 font-mono text-[11px] text-gh-attention">
                    taint_reason: {tok.taint_reason}
                  </p>
                {/if}

                <div class="mt-2.5 flex flex-wrap gap-1.5">
                  {#each tok.scopes ?? [] as sc (sc)}
                    <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0.5 font-mono text-[10px] text-gh-fg">{sc}</span>
                  {/each}
                </div>

                <div class="mt-2 flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-gh-muted">
                  <span>write_path_globs:</span>
                  {#each tok.write_path_globs ?? [] as g (g)}
                    <code class="rounded border border-gh-accent-border bg-gh-accent-subtle px-1.5 py-0.5 text-gh-accent">{g}</code>
                  {/each}
                </div>

                {#if !tok.revoked_at}
                  <div class="mt-3 flex flex-wrap items-center gap-2 border-t border-gh-border-muted pt-2.5">
                    {#if tok.taint_state !== 'clean'}
                      <input
                        type="text"
                        bind:value={untaintReasons[tok.id]}
                        placeholder="Untaint verification reason…"
                        class="gh-input min-w-[200px] flex-1"
                      />
                      <button
                        type="button"
                        data-testid="untaint-token-btn"
                        onclick={() => handleUntaint(tok.id)}
                        class="gh-btn border-gh-attention-border bg-gh-attention-subtle text-gh-attention"
                      >
                        Untaint
                      </button>
                    {/if}
                    <button
                      type="button"
                      data-testid="revoke-token-btn"
                      onclick={() => handleRevoke(tok.id)}
                      class="gh-btn-danger ml-auto"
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

      <!-- Register Agent Identity -->
      <section id="settings-agents" class="gh-box scroll-mt-32 overflow-hidden">
        <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
          <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
            <span>Register Agent Identity</span>
            <span class="gh-counter">{agents.length}</span>
          </div>
          <span class="text-xs text-gh-muted">Separates autonomous agent subject from accountable human operator</span>
        </div>

        <form onsubmit={handleCreateAgent} class="grid grid-cols-1 gap-3 p-4 text-xs sm:grid-cols-2" data-testid="create-agent-form">
          <input required bind:value={newAgentSlug} data-testid="create-agent-slug" placeholder="claude-code-local" class="gh-input font-mono" />
          <input required bind:value={newAgentDisplayName} data-testid="create-agent-name" placeholder="Claude Code Local" class="gh-input" />
          <select bind:value={newAgentKind} aria-label="Agent kind" class="gh-input">
            <option value="local_cli">local_cli</option>
            <option value="ide_agent">ide_agent</option>
            <option value="cloud_runner">cloud_runner</option>
            <option value="review_bot">review_bot</option>
          </select>
          <input bind:value={newAgentRuntime} placeholder="claude-code" class="gh-input font-mono" />
          <div class="sm:col-span-2">
            <button type="submit" disabled={creatingAgent} data-testid="create-agent-submit" class="gh-btn">
              <Icons name="plus" size={13} class="text-gh-muted" />
              <span>{creatingAgent ? 'Registering…' : 'Register Agent'}</span>
            </button>
          </div>
        </form>
      </section>
    </div>
  </div>
</div>
