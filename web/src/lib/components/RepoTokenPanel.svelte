<script lang="ts">
  import type {
    AgentIdentity,
    CapabilityToken,
    ChangeStack,
    Intent,
    MintTokenResponse,
    Repository,
    User
  } from '../types';
  import * as api from '../api';
  import { formatUTC, parseRepoPolicy, shortID, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';
  import GovernanceSettingsSection from './GovernanceSettingsSection.svelte';

  interface Props {
    selectedRepo: Repository | null;
    currentUser: User | null;
    agents: AgentIdentity[];
    tokens: CapabilityToken[];
    intents: Intent[];
    stacks: ChangeStack[];
    onRepositoriesChanged: (selectSlug?: string) => Promise<void>;
    onAgentsChanged: () => Promise<void>;
    onTokensChanged: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    selectedRepo,
    currentUser,
    agents,
    tokens,
    intents,
    stacks,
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

  // Mirror Config (all G7 fields + bidirectional writeback)
  let mirrorEnabled = $state(false);
  let mirrorProvider = $state('github');
  let mirrorUpstreamURL = $state('');
  let mirrorTrunkBranch = $state('main');
  let mirrorInterval = $state('15m');
  let mirrorAuthKind = $state('none');
  let mirrorAuthCredentialRef = $state('');
  let mirrorWebhookSecretRef = $state('');
  let mirrorBidirectional = $state(false);
  let mirrorRemoteAPIBase = $state('');
  let savingMirror = $state(false);
  let syncingMirror = $state(false);
  let pushingMirror = $state(false);
  let pushStackId = $state('');

  // Policy Config (ALL RepoPolicy fields)
  let allowOperatorApprove = $state(true);
  let allowHumanSelfApprove = $state(false);
  let requirePlanGate = $state(true);
  let requireVerification = $state(true);
  let requireUntaint = $state(false);
  let allowCleanAgentsMD = $state(false);
  let secretScanPushMode = $state<'default' | 'enabled' | 'disabled'>('default');
  let requireAttestationOnMerge = $state(false);
  let requireCodeOwners = $state(false);
  let debounceWindowSec = $state(20);
  let protectedBranchesText = $state('');
  let sensitivePathGlobsText = $state('');
  let readDenyPathGlobsText = $state('');
  let savingPolicy = $state(false);

  // Register & Manage Agent Identities
  let newAgentSlug = $state('');
  let newAgentDisplayName = $state('');
  let newAgentKind = $state('local_cli');
  let newAgentRuntime = $state('claude-code');
  let newAgentModel = $state('');
  let creatingAgent = $state(false);
  let togglingAgentId = $state<string | null>(null);

  // Mint vsc_ Capability Token Form (complete fields)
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
  let mintLabel = $state('');
  let mintScopes = $state<string[]>(['read:repo', 'write:intent_plan', 'exec:verify', 'write:telemetry']);
  let mintPathGlobs = $state('**');
  let mintDenyPathGlobs = $state('');
  let mintAllowedBranches = $state('');
  let mintTTLSeconds = $state(14400);
  let mintMaxTokens = $state(2000000);
  let mintMaxCostUSD = $state('');
  let mintMaxVerifyRuns = $state(15);
  let mintMaxConcurrentSandboxes = $state(2);
  let mintingToken = $state(false);
  let mintedSecret = $state<MintTokenResponse | null>(null);
  let untaintReasons = $state<Record<string, string>>({});

  // Human vsp_ Personal Access Tokens
  let pats = $state<CapabilityToken[]>([]);
  let patTTL = $state('720h');
  let patRepoScoped = $state(false);
  let mintingPAT = $state(false);
  let mintedPAT = $state<MintTokenResponse | null>(null);

  // Archive & Danger Zone
  let togglingArchive = $state(false);
  let deleteConfirmSlug = $state('');
  let deletingRepo = $state(false);

  function splitList(raw: string): string[] {
    return raw
      .split(/[,\n]/)
      .map((s) => s.trim())
      .filter(Boolean);
  }

  $effect(() => {
    if (selectedRepo) {
      mirrorEnabled = selectedRepo.mirror_enabled;
      mirrorProvider = selectedRepo.mirror_provider || 'github';
      mirrorUpstreamURL = selectedRepo.mirror_upstream_url ?? '';
      mirrorTrunkBranch = selectedRepo.mirror_upstream_trunk_branch || selectedRepo.default_branch || 'main';
      mirrorAuthKind = selectedRepo.mirror_auth_kind || 'none';
      mirrorAuthCredentialRef = selectedRepo.mirror_auth_ref ?? '';
      mirrorWebhookSecretRef = selectedRepo.mirror_webhook_secret_ref ?? '';
      mirrorBidirectional = Boolean(selectedRepo.mirror_bidirectional);
      mirrorRemoteAPIBase = selectedRepo.mirror_remote_api_base ?? '';
      const sec = selectedRepo.mirror_interval_sec ?? 900;
      mirrorInterval = sec > 0 ? `${Math.max(1, Math.round(sec / 60))}m` : '0';

      const pol = parseRepoPolicy(selectedRepo.policy_json);
      allowOperatorApprove = pol.allow_operator_approve_agent;
      allowHumanSelfApprove = pol.allow_human_self_approve;
      requirePlanGate = pol.require_plan_gate;
      requireVerification = pol.require_verification;
      requireUntaint = pol.require_hitl_untaint_before_write;
      allowCleanAgentsMD = pol.allow_clean_agents_md_edit;
      secretScanPushMode =
        pol.secret_scan_push_enabled === true
          ? 'enabled'
          : pol.secret_scan_push_enabled === false
            ? 'disabled'
            : 'default';
      requireAttestationOnMerge = Boolean(pol.require_attestation_on_merge);
      requireCodeOwners = Boolean(pol.require_codeowners);
      debounceWindowSec = pol.debounce_window_sec ?? 20;
      protectedBranchesText = (pol.protected_branches ?? []).join('\n');
      sensitivePathGlobsText = (pol.sensitive_path_globs ?? []).join('\n');
      readDenyPathGlobsText = (pol.read_deny_path_globs ?? []).join('\n');
      deleteConfirmSlug = '';
    }
  });

  $effect(() => {
    if (currentUser?.username) {
      newOwnerSlug = currentUser.username;
    }
    if (currentUser) {
      void loadPATs();
    } else {
      pats = [];
    }
  });

  $effect(() => {
    if (!mintAgentId && agents.length > 0) {
      mintAgentId = agents[0].id;
    }
  });

  async function loadPATs() {
    try {
      pats = await api.listPATs();
    } catch {
      pats = [];
    }
  }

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
        require_hitl_untaint_before_write: requireUntaint,
        allow_clean_agents_md_edit: allowCleanAgentsMD,
        secret_scan_push_enabled:
          secretScanPushMode === 'enabled' ? true : secretScanPushMode === 'disabled' ? false : null,
        require_attestation_on_merge: requireAttestationOnMerge,
        require_codeowners: requireCodeOwners,
        debounce_window_sec: Math.max(0, Number(debounceWindowSec) || 0),
        protected_branches: splitList(protectedBranchesText),
        sensitive_path_globs: splitList(sensitivePathGlobsText),
        read_deny_path_globs: splitList(readDenyPathGlobsText)
      });
      await onRepositoriesChanged();
      onNotify('success', 'Updated repository security & HITL policy');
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
        mirror_provider: mirrorProvider,
        upstream_url: mirrorUpstreamURL.trim(),
        mirror_upstream_trunk_branch: mirrorTrunkBranch.trim() || 'main',
        sync_interval: mirrorInterval.trim() || '15m',
        mirror_auth_kind: mirrorAuthKind,
        mirror_auth_credential_ref: mirrorAuthCredentialRef.trim() || undefined,
        mirror_webhook_secret_ref: mirrorWebhookSecretRef.trim(),
        mirror_bidirectional: mirrorBidirectional,
        mirror_remote_api_base: mirrorRemoteAPIBase.trim()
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

  async function handlePushMirror(mode: 'trunk' | 'stack') {
    if (!selectedRepo) return;
    if (mode === 'stack' && !pushStackId) return;
    pushingMirror = true;
    try {
      const res = await api.pushMirror(
        selectedRepo.owner_slug,
        selectedRepo.name,
        mode === 'stack' ? { mode: 'stack', stack_id: pushStackId } : { mode: 'trunk' }
      );
      if (mode === 'stack') {
        onNotify(
          'success',
          res.pr_url
            ? `Synced stack to upstream (${res.action}): ${res.pr_url}`
            : `Pushed stack branch ${res.branch_name ?? ''} (${res.action ?? 'pushed'})`
        );
      } else {
        onNotify('success', `Pushed ${res.local_branch ?? selectedRepo.default_branch} → upstream ${res.upstream_branch ?? ''}`);
      }
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Mirror push failed');
    } finally {
      pushingMirror = false;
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
        runtime_family: newAgentRuntime.trim() || 'custom',
        default_model: newAgentModel.trim() || undefined
      });
      newAgentSlug = '';
      newAgentDisplayName = '';
      newAgentModel = '';
      await onAgentsChanged();
      mintAgentId = ag.id;
      onNotify('success', `Registered agent ${ag.slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to register agent');
    } finally {
      creatingAgent = false;
    }
  }

  async function handleToggleAgentActive(ag: AgentIdentity) {
    togglingAgentId = ag.id;
    try {
      await api.updateAgent(ag.id, { is_active: !ag.is_active });
      await onAgentsChanged();
      onNotify('success', `${ag.is_active ? 'Disabled' : 'Activated'} agent ${ag.slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update agent status');
    } finally {
      togglingAgentId = null;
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
      const globs = splitList(mintPathGlobs);
      const denyGlobs = splitList(mintDenyPathGlobs);
      const allowedBranches = splitList(mintAllowedBranches);
      const parsedCost = mintMaxCostUSD.trim() ? Number(mintMaxCostUSD) : null;
      const res = await api.mintToken(selectedRepo.owner_slug, selectedRepo.name, {
        agent_identity_id: mintAgentId,
        intent_id: mintIntentId || null,
        label: mintLabel.trim() || undefined,
        scopes: mintScopes,
        path_globs: globs.length > 0 ? globs : ['**'],
        deny_path_globs: denyGlobs.length > 0 ? denyGlobs : undefined,
        allowed_branches: allowedBranches.length > 0 ? allowedBranches : undefined,
        ttl_seconds: Number(mintTTLSeconds) || 14400,
        max_token_budget: Number(mintMaxTokens) || 2000000,
        max_cost_usd: parsedCost !== null && !Number.isNaN(parsedCost) ? parsedCost : null,
        max_verification_runs: Number(mintMaxVerifyRuns) || 15,
        max_concurrent_sandboxes: Number(mintMaxConcurrentSandboxes) || 2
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

  async function handleMintPAT(e: SubmitEvent) {
    e.preventDefault();
    mintingPAT = true;
    try {
      const res = await api.mintPAT({
        repo_id: patRepoScoped && selectedRepo ? selectedRepo.id : null,
        ttl: patTTL.trim() || '720h'
      });
      mintedPAT = res;
      await loadPATs();
      onNotify('success', `Minted Human PAT (${res.token_hint})`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to mint Human PAT');
    } finally {
      mintingPAT = false;
    }
  }

  async function handleRevokePAT(tokenId: string) {
    try {
      await api.revokePAT(tokenId);
      await loadPATs();
      onNotify('success', `Revoked PAT ${shortID(tokenId)}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to revoke PAT');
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

  async function handleToggleArchive() {
    if (!selectedRepo) return;
    togglingArchive = true;
    try {
      const nextArchived = !Boolean(selectedRepo.is_archived);
      await api.updateRepository(selectedRepo.owner_slug, selectedRepo.name, { is_archived: nextArchived });
      await onRepositoriesChanged();
      onNotify('success', nextArchived ? 'Repository archived (read-only)' : 'Repository unarchived');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to toggle archive state');
    } finally {
      togglingArchive = false;
    }
  }

  async function handleDeleteRepository() {
    if (!selectedRepo) return;
    const fullSlug = `${selectedRepo.owner_slug}/${selectedRepo.name}`;
    if (deleteConfirmSlug.trim() !== fullSlug) return;
    deletingRepo = true;
    try {
      await api.deleteRepository(selectedRepo.owner_slug, selectedRepo.name);
      deleteConfirmSlug = '';
      await onRepositoriesChanged('');
      onNotify('success', `Deleted repository ${fullSlug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete repository');
    } finally {
      deletingRepo = false;
    }
  }

  async function copyToken(text: string, label = 'token') {
    try {
      await navigator.clipboard.writeText(text);
      onNotify('success', `Copied ${label} to clipboard`);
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
      <a href="#settings-create-repo" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="repo" size={14} class="text-gh-muted" />
        <span>Create Repository</span>
      </a>
      <a href="#settings-mirror" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="sync" size={14} class="text-gh-muted" />
        <span>Upstream Git Mirror</span>
      </a>
      <a href="#settings-policy" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="shield-check" size={14} class="text-gh-muted" />
        <span>Security &amp; HITL Policy</span>
      </a>
      <a href="#settings-webhooks" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="webhook" size={14} class="text-gh-muted" />
        <span>Outbound Webhooks</span>
      </a>
      <a href="#settings-danger" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-danger hover:bg-gh-danger-subtle/50">
        <Icons name="archive" size={14} />
        <span>Archive &amp; Danger Zone</span>
      </a>

      <div class="mt-3 border-t border-gh-border-muted px-3 pb-1 pt-3 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
        Zero-Trust Credentials
      </div>
      <a href="#settings-tokens" class="flex items-center justify-between gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <span class="flex items-center gap-2">
          <Icons name="key" size={14} class="text-gh-muted" />
          <span>vsc_ Capability Tokens</span>
        </span>
        <span class="gh-counter">{tokens.length}</span>
      </a>
      <a href="#settings-pats" class="flex items-center justify-between gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <span class="flex items-center gap-2">
          <Icons name="lock" size={14} class="text-gh-muted" />
          <span>Human PATs (vsp_)</span>
        </span>
        <span class="gh-counter">{pats.length}</span>
      </a>
      <a href="#settings-agents" class="flex items-center justify-between gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <span class="flex items-center gap-2">
          <Icons name="sparkle" size={14} class="text-gh-muted" />
          <span>Agent Identities</span>
        </span>
        <span class="gh-counter">{agents.length}</span>
      </a>
      <a href="#settings-ssh-keys" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="key" size={14} class="text-gh-muted" />
        <span>SSH Public Keys</span>
      </a>

      <div class="mt-3 border-t border-gh-border-muted px-3 pb-1 pt-3 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
        Access &amp; Governance
      </div>
      <a href="#settings-access" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="users" size={14} class="text-gh-muted" />
        <span>Collaborators &amp; Teams</span>
      </a>
      <a href="#settings-orgs" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="building" size={14} class="text-gh-muted" />
        <span>Organizations</span>
      </a>
      <a href="#settings-users" class="flex items-center gap-2 rounded-md px-3 py-1.5 font-medium text-gh-fg hover:bg-gh-subtle">
        <Icons name="users" size={14} class="text-gh-muted" />
        <span>Users &amp; Passwords</span>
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
            <label for="new-repo-owner" class="block font-semibold text-gh-fg">Owner / Org Slug</label>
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

    <!-- Section 2: Upstream Git Mirror (Full G7 Fields + Bidirectional Push) -->
    <section id="settings-mirror" class="gh-box scroll-mt-32 overflow-hidden" data-testid="mirror-panel">
      <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
        <h2 class="text-sm font-semibold text-gh-fg">Upstream Git Mirror &amp; Bidirectional Bridge</h2>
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
            <div class="flex flex-wrap items-center gap-5">
              <label class="flex items-center gap-2 font-medium text-gh-fg">
                <input
                  type="checkbox"
                  bind:checked={mirrorEnabled}
                  class="h-3.5 w-3.5 rounded border-gh-border accent-gh-accent-emphasis"
                />
                <span>Enable <code class="font-mono">refs/mirrors/upstream/*</code> sync</span>
              </label>
              <label class="flex items-center gap-2 font-medium text-gh-fg">
                <input
                  type="checkbox"
                  bind:checked={mirrorBidirectional}
                  data-testid="mirror-bidirectional-checkbox"
                  class="h-3.5 w-3.5 rounded border-gh-border accent-gh-done-emphasis"
                />
                <span>Enable opt-in bidirectional push &amp; upstream PR sync</span>
              </label>
            </div>

            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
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
              <div>
                <label for="mirror-api-base" class="block font-semibold text-gh-fg">Remote Forge API Base (optional)</label>
                <input
                  id="mirror-api-base"
                  type="url"
                  bind:value={mirrorRemoteAPIBase}
                  placeholder="https://api.github.com"
                  class="gh-input mt-1 w-full font-mono"
                />
              </div>
            </div>

            <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div>
                <label for="mirror-provider" class="block text-[11px] font-medium text-gh-muted">Provider</label>
                <select id="mirror-provider" bind:value={mirrorProvider} aria-label="Mirror provider" class="gh-input mt-1 w-full">
                  <option value="github">github</option>
                  <option value="gitlab">gitlab</option>
                  <option value="forgejo">forgejo</option>
                  <option value="gitea">gitea</option>
                  <option value="generic">generic</option>
                </select>
              </div>
              <div>
                <label for="mirror-branch" class="block text-[11px] font-medium text-gh-muted">Upstream Trunk Branch</label>
                <input id="mirror-branch" type="text" bind:value={mirrorTrunkBranch} placeholder="main" aria-label="Upstream trunk branch" class="gh-input mt-1 w-full font-mono" />
              </div>
              <div>
                <label for="mirror-interval" class="block text-[11px] font-medium text-gh-muted">Sync Interval</label>
                <input id="mirror-interval" type="text" bind:value={mirrorInterval} placeholder="15m" aria-label="Sync interval" class="gh-input mt-1 w-full font-mono" />
              </div>
            </div>

            <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div>
                <label for="mirror-auth-kind" class="block text-[11px] font-medium text-gh-muted">Auth Kind</label>
                <select id="mirror-auth-kind" bind:value={mirrorAuthKind} class="gh-input mt-1 w-full">
                  <option value="none">none</option>
                  <option value="https_token_env">https_token_env</option>
                  <option value="ssh_key_path">ssh_key_path</option>
                </select>
              </div>
              <div>
                <label for="mirror-auth-ref" class="block text-[11px] font-medium text-gh-muted">Auth Credential Ref (env var / path)</label>
                <input
                  id="mirror-auth-ref"
                  type="text"
                  bind:value={mirrorAuthCredentialRef}
                  placeholder="GITHUB_MIRROR_TOKEN"
                  class="gh-input mt-1 w-full font-mono"
                />
              </div>
              <div>
                <label for="mirror-webhook-ref" class="block text-[11px] font-medium text-gh-muted">Webhook Secret Ref</label>
                <input
                  id="mirror-webhook-ref"
                  type="text"
                  bind:value={mirrorWebhookSecretRef}
                  placeholder="env:VERSET_GH_WEBHOOK_SECRET"
                  class="gh-input mt-1 w-full font-mono"
                />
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

            <div class="flex flex-wrap items-center gap-2 border-t border-gh-border-muted pt-3">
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
              <button
                type="button"
                disabled={pushingMirror || !mirrorBidirectional}
                data-testid="mirror-push-trunk-btn"
                onclick={() => handlePushMirror('trunk')}
                class="gh-btn"
              >
                <Icons name="upload" size={13} />
                <span>Push Trunk to Upstream</span>
              </button>
            </div>

            {#if mirrorBidirectional && stacks.length > 0}
              <div class="flex flex-wrap items-center gap-2 rounded-md border border-gh-border-muted bg-gh-subtle/60 p-2.5">
                <span class="font-semibold text-gh-fg">Sync Stack PR to Upstream:</span>
                <select bind:value={pushStackId} class="gh-input flex-1 font-mono">
                  <option value="">Select ChangeStack…</option>
                  {#each stacks as st (st.id)}
                    <option value={st.id}>#{st.sequence_no} {st.title} ({st.status})</option>
                  {/each}
                </select>
                <button
                  type="button"
                  data-testid="mirror-push-stack-btn"
                  disabled={pushingMirror || !pushStackId}
                  onclick={() => handlePushMirror('stack')}
                  class="gh-btn"
                >
                  Sync PR Upstream
                </button>
              </div>
            {/if}
          </form>
        {/if}
      </div>
    </section>

    <!-- Section 3: Complete Repository Security & HITL Policy -->
    <section id="settings-policy" class="gh-box scroll-mt-32 overflow-hidden">
      <div class="gh-box-header px-4 py-3">
        <h2 class="text-sm font-semibold text-gh-fg">Repository Security &amp; HITL Policy</h2>
      </div>

      <div class="p-4 text-xs">
        {#if !selectedRepo}
          <p class="text-gh-muted">Select a repository to manage Author/Approver, Plan Gate, and Zero-Trust path rules.</p>
        {:else}
          <form onsubmit={handleSavePolicy} class="space-y-4" data-testid="repo-policy-form">
            <div class="grid grid-cols-1 gap-2.5 md:grid-cols-2">
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requirePlanGate} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_plan_gate</strong>
                  <span class="block text-gh-muted">Require HITL-1 Plan approval before unlocking write scopes</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requireVerification} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_verification</strong>
                  <span class="block text-gh-muted">Require passed VerificationBundle bound to head tree_sha before merge</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={allowOperatorApprove} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">allow_operator_approve_agent</strong>
                  <span class="block text-gh-muted">Allow human operator to approve changes authored by their agent</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={allowHumanSelfApprove} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">allow_human_self_approve</strong>
                  <span class="block text-gh-muted">Permit human operators to self-approve directly authored commits</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requireUntaint} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_hitl_untaint_before_write</strong>
                  <span class="block text-gh-muted">Force human review &amp; untaint before tainted tokens resume writes</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={allowCleanAgentsMD} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">allow_clean_agents_md_edit</strong>
                  <span class="block text-gh-muted">Allow clean agent sessions to propose edits to AGENTS.md</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requireAttestationOnMerge} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_attestation_on_merge</strong>
                  <span class="block text-gh-muted">Require valid Ed25519 in-toto DSSE attestation on verification bundles</span>
                </span>
              </label>
              <label class="flex items-start gap-2.5">
                <input type="checkbox" bind:checked={requireCodeOwners} class="mt-0.5 h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
                <span>
                  <strong class="font-mono text-gh-fg">require_codeowners</strong>
                  <span class="block text-gh-muted">Require approval from matched CODEOWNERS reviewers before merge</span>
                </span>
              </label>
            </div>

            <div class="grid grid-cols-1 gap-3 border-t border-gh-border-muted pt-3 sm:grid-cols-2">
              <div>
                <label for="pol-secret-scan" class="block font-semibold text-gh-fg">secret_scan_push_enabled</label>
                <select id="pol-secret-scan" bind:value={secretScanPushMode} class="gh-input mt-1 w-full">
                  <option value="default">Inherit server default</option>
                  <option value="enabled">Enabled (block leaked secrets on push)</option>
                  <option value="disabled">Disabled</option>
                </select>
              </div>
              <div>
                <label for="pol-debounce" class="block font-semibold text-gh-fg">debounce_window_sec</label>
                <input id="pol-debounce" type="number" min="0" bind:value={debounceWindowSec} class="gh-input mt-1 w-full font-mono" />
              </div>
            </div>

            <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div>
                <label for="pol-protected-br" class="block font-semibold text-gh-fg">protected_branches</label>
                <textarea
                  id="pol-protected-br"
                  rows="3"
                  bind:value={protectedBranchesText}
                  placeholder="main&#10;release/*"
                  class="gh-input mt-1 w-full font-mono"
                ></textarea>
              </div>
              <div>
                <label for="pol-sensitive-globs" class="block font-semibold text-gh-fg">sensitive_path_globs</label>
                <textarea
                  id="pol-sensitive-globs"
                  rows="3"
                  bind:value={sensitivePathGlobsText}
                  placeholder="internal/auth/**&#10;.github/workflows/**"
                  class="gh-input mt-1 w-full font-mono"
                ></textarea>
              </div>
              <div>
                <label for="pol-read-deny" class="block font-semibold text-gh-fg">read_deny_path_globs</label>
                <textarea
                  id="pol-read-deny"
                  rows="3"
                  bind:value={readDenyPathGlobsText}
                  placeholder=".env*&#10;secrets/**"
                  class="gh-input mt-1 w-full font-mono"
                ></textarea>
              </div>
            </div>

            <div class="border-t border-gh-border-muted pt-3">
              <button type="submit" disabled={savingPolicy} data-testid="save-policy-btn" class="gh-btn-primary">
                {savingPolicy ? 'Saving…' : 'Update Policy'}
              </button>
            </div>
          </form>
        {/if}
      </div>
    </section>

    <!-- Section 4: Zero-Trust vsc_ Capability Tokens -->
    <div id="settings-tokens" class="scroll-mt-32 space-y-6" data-testid="tokens-panel">
      <section class="gh-box overflow-hidden">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
          <div>
            <h3 class="text-sm font-semibold text-gh-fg">
              Mint Scoped <code class="font-mono text-gh-accent">vsc_</code> Capability Token
            </h3>
            <p class="text-xs text-gh-muted">Human-Only · Short-lived tokens bound to operator × agent × repo with path globs, branch guards, cost ceilings &amp; sticky taint</p>
          </div>
        </div>

        <div class="p-4 text-xs">
          {#if !selectedRepo}
            <p class="text-gh-muted">Select a repository first.</p>
          {:else}
            <form onsubmit={handleMintToken} class="space-y-3" data-testid="mint-token-form">
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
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
                <div>
                  <label for="mint-label" class="block font-semibold text-gh-fg">Label (optional)</label>
                  <input id="mint-label" bind:value={mintLabel} placeholder="nightly-refactor" class="gh-input mt-1 w-full" />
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
                        class="h-3 w-3 rounded accent-gh-accent-emphasis"
                      />
                      <span>{scope}</span>
                    </label>
                  {/each}
                </div>
              </div>

              <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div>
                  <label for="mint-path-globs" class="block font-semibold text-gh-fg">Allowed write_path_globs</label>
                  <textarea
                    id="mint-path-globs"
                    rows="2"
                    bind:value={mintPathGlobs}
                    data-testid="mint-token-globs"
                    class="gh-input mt-1 w-full font-mono"
                  ></textarea>
                </div>
                <div>
                  <label for="mint-deny-globs" class="block font-semibold text-gh-fg">deny_path_globs</label>
                  <textarea
                    id="mint-deny-globs"
                    rows="2"
                    bind:value={mintDenyPathGlobs}
                    placeholder="secrets/**&#10;.github/**"
                    class="gh-input mt-1 w-full font-mono"
                  ></textarea>
                </div>
                <div>
                  <label for="mint-branches" class="block font-semibold text-gh-fg">allowed_branches</label>
                  <textarea
                    id="mint-branches"
                    rows="2"
                    bind:value={mintAllowedBranches}
                    placeholder="agent/*&#10;feature/*"
                    class="gh-input mt-1 w-full font-mono"
                  ></textarea>
                </div>
              </div>

              <div class="grid grid-cols-2 gap-2 sm:grid-cols-5">
                <div>
                  <label for="mint-ttl" class="block text-[11px] font-medium text-gh-muted">TTL (sec)</label>
                  <input id="mint-ttl" type="number" min="60" bind:value={mintTTLSeconds} class="gh-input mt-1 w-full font-mono" />
                </div>
                <div>
                  <label for="mint-budget" class="block text-[11px] font-medium text-gh-muted">Max Tokens</label>
                  <input id="mint-budget" type="number" min="1000" bind:value={mintMaxTokens} class="gh-input mt-1 w-full font-mono" />
                </div>
                <div>
                  <label for="mint-cost" class="block text-[11px] font-medium text-gh-muted">Max Cost USD</label>
                  <input id="mint-cost" type="number" step="0.01" min="0" bind:value={mintMaxCostUSD} placeholder="5.00" class="gh-input mt-1 w-full font-mono" />
                </div>
                <div>
                  <label for="mint-runs" class="block text-[11px] font-medium text-gh-muted">Verify Runs</label>
                  <input id="mint-runs" type="number" min="1" bind:value={mintMaxVerifyRuns} class="gh-input mt-1 w-full font-mono" />
                </div>
                <div>
                  <label for="mint-sandboxes" class="block text-[11px] font-medium text-gh-muted">Max Sandboxes</label>
                  <input id="mint-sandboxes" type="number" min="1" bind:value={mintMaxConcurrentSandboxes} class="gh-input mt-1 w-full font-mono" />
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
                    onclick={() => copyToken(mintedSecret!.plaintext_token, 'vsc_ token')}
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

      <!-- Issued Capability Tokens List -->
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
                  {#if tok.deny_path_globs && tok.deny_path_globs.length > 0}
                    <span class="ml-2">deny:</span>
                    {#each tok.deny_path_globs as dg (dg)}
                      <code class="rounded border border-gh-danger-border bg-gh-danger-subtle px-1.5 py-0.5 text-gh-danger">{dg}</code>
                    {/each}
                  {/if}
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
    </div>

    <!-- Section 5: Human Personal Access Tokens (vsp_) -->
    <section id="settings-pats" class="gh-box scroll-mt-32 overflow-hidden" data-testid="human-pats-section">
      <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
        <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
          <Icons name="lock" size={15} class="text-gh-muted" />
          <span>Human Personal Access Tokens (<code class="font-mono text-gh-accent">vsp_</code>)</span>
          <span class="gh-counter">{pats.length}</span>
        </div>
        <span class="text-xs text-gh-muted">For CLI, Git HTTPS &amp; automation</span>
      </div>

      <div class="space-y-4 p-4 text-xs">
        <form onsubmit={handleMintPAT} class="flex flex-wrap items-center gap-3" data-testid="mint-pat-form">
          <div class="flex items-center gap-1.5">
            <label for="pat-ttl-input" class="font-semibold text-gh-fg">TTL</label>
            <input id="pat-ttl-input" bind:value={patTTL} placeholder="720h" class="gh-input w-28 font-mono" />
          </div>
          {#if selectedRepo}
            <label class="inline-flex items-center gap-1.5">
              <input type="checkbox" bind:checked={patRepoScoped} class="h-3.5 w-3.5 rounded accent-gh-accent-emphasis" />
              <span>Scope to <code class="font-mono">{selectedRepo.owner_slug}/{selectedRepo.name}</code></span>
            </label>
          {/if}
          <button type="submit" disabled={mintingPAT} class="gh-btn-primary">
            <Icons name="plus" size={13} />
            <span>{mintingPAT ? 'Minting…' : 'Generate vsp_ PAT'}</span>
          </button>
        </form>

        {#if mintedPAT}
          <div class="rounded-md border border-gh-success-border bg-gh-success-subtle p-3">
            <div class="font-semibold text-gh-success">Copy your new Human PAT now — it will not be shown again:</div>
            <div class="mt-2 flex items-center gap-2">
              <code class="flex-1 overflow-x-auto rounded border border-[#30363d] bg-[#0d1117] px-3 py-1.5 font-mono text-[11px] text-[#3fb950]">
                {mintedPAT.plaintext_token}
              </code>
              <button type="button" onclick={() => copyToken(mintedPAT!.plaintext_token, 'vsp_ PAT')} class="gh-btn-primary">
                Copy
              </button>
            </div>
          </div>
        {/if}

        {#if pats.length > 0}
          <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
            {#each pats as pt (pt.id)}
              <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
                <div class="flex flex-wrap items-center gap-2">
                  <code class="font-mono font-semibold text-gh-fg">{pt.token_hint}</code>
                  <span class="font-mono text-[11px] text-gh-muted">expires {formatUTC(pt.expires_at)}</span>
                  {#if pt.revoked_at}
                    <span class="gh-label border border-gh-danger-border bg-gh-danger-subtle text-gh-danger">revoked</span>
                  {/if}
                </div>
                {#if !pt.revoked_at}
                  <button type="button" onclick={() => handleRevokePAT(pt.id)} class="gh-btn-danger py-0.5 text-[11px]">
                    Revoke
                  </button>
                {/if}
              </div>
            {/each}
          </div>
        {:else}
          <p class="text-gh-muted">No active Human PATs found.</p>
        {/if}
      </div>
    </section>

    <!-- Section 6: Registered Agent Identities (Table + Active/Disabled Toggle + Create Form) -->
    <section id="settings-agents" class="gh-box scroll-mt-32 overflow-hidden" data-testid="agents-section">
      <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
        <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
          <span>Registered Agent Identities</span>
          <span class="gh-counter">{agents.length}</span>
        </div>
        <span class="text-xs text-gh-muted">Separates autonomous agent subject from accountable human operator</span>
      </div>

      {#if agents.length > 0}
        <div class="overflow-x-auto border-b border-gh-border">
          <table class="w-full border-collapse text-left text-xs">
            <thead>
              <tr class="border-b border-gh-border bg-gh-subtle/60 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
                <th class="px-4 py-2">Agent</th>
                <th class="px-3 py-2">Kind / Runtime</th>
                <th class="px-3 py-2">Default Model</th>
                <th class="px-3 py-2">Status</th>
                <th class="px-4 py-2 text-right">Action</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-gh-border-muted">
              {#each agents as ag (ag.id)}
                <tr class="hover:bg-gh-subtle/50" data-testid="agent-row-{ag.id}">
                  <td class="px-4 py-2.5">
                    <div class="font-semibold text-gh-fg">{ag.display_name}</div>
                    <div class="font-mono text-[11px] text-gh-muted">{ag.slug}</div>
                  </td>
                  <td class="px-3 py-2.5 font-mono text-[11px] text-gh-fg">
                    {ag.agent_kind} · {ag.runtime_family}
                  </td>
                  <td class="px-3 py-2.5 font-mono text-[11px] text-gh-muted">
                    {ag.default_model || '—'}
                  </td>
                  <td class="px-3 py-2.5">
                    <span class="gh-label border uppercase {statusBadgeClasses(ag.is_active ? 'active' : 'disabled')}">
                      {ag.is_active ? 'active' : 'disabled'}
                    </span>
                  </td>
                  <td class="px-4 py-2.5 text-right">
                    <button
                      type="button"
                      data-testid="toggle-agent-active-{ag.id}"
                      disabled={togglingAgentId === ag.id}
                      onclick={() => handleToggleAgentActive(ag)}
                      class={ag.is_active ? 'gh-btn-danger py-0.5 text-[11px]' : 'gh-btn-primary py-0.5 text-[11px]'}
                    >
                      {togglingAgentId === ag.id ? 'Updating…' : ag.is_active ? 'Disable' : 'Activate'}
                    </button>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}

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
        <input bind:value={newAgentModel} placeholder="Optional default model (e.g. claude-sonnet-4)" class="gh-input font-mono sm:col-span-2" />
        <div class="sm:col-span-2">
          <button type="submit" disabled={creatingAgent} data-testid="create-agent-submit" class="gh-btn">
            <Icons name="plus" size={13} class="text-gh-muted" />
            <span>{creatingAgent ? 'Registering…' : 'Register Agent'}</span>
          </button>
        </div>
      </form>
    </section>

    <!-- Section 7+: SSH Keys, Repo Collaborators & Teams, Orgs & Teams, Users, Outbound Webhooks -->
    <GovernanceSettingsSection {selectedRepo} {currentUser} {onNotify} />

    <!-- Section 8: Repository Archive & Danger Zone -->
    {#if selectedRepo}
      {@const fullSlug = `${selectedRepo.owner_slug}/${selectedRepo.name}`}
      <section id="settings-danger" class="gh-box scroll-mt-32 overflow-hidden border-gh-danger-border" data-testid="repo-danger-zone">
        <div class="gh-box-header bg-gh-danger-subtle/60 px-4 py-3">
          <h2 class="text-sm font-semibold text-gh-danger">Archive &amp; Danger Zone</h2>
        </div>
        <div class="divide-y divide-gh-border-muted p-4 text-xs">
          <div class="flex flex-wrap items-center justify-between gap-3 pb-4">
            <div>
              <div class="font-semibold text-gh-fg">
                {selectedRepo.is_archived ? 'Unarchive this repository' : 'Archive this repository'}
              </div>
              <p class="mt-0.5 text-gh-muted">
                Mark <code class="font-mono text-gh-fg">{fullSlug}</code> as read-only to prevent further mutations while preserving audit history.
              </p>
            </div>
            <button
              type="button"
              data-testid="toggle-archive-repo-btn"
              disabled={togglingArchive}
              onclick={handleToggleArchive}
              class="gh-btn"
            >
              <Icons name="archive" size={13} />
              <span>{togglingArchive ? 'Saving…' : selectedRepo.is_archived ? 'Unarchive Repository' : 'Archive Repository'}</span>
            </button>
          </div>

          <div class="space-y-3 pt-4">
            <div>
              <div class="font-semibold text-gh-danger">Delete this repository</div>
              <p class="mt-0.5 text-gh-muted">
                Permanently deletes <code class="font-mono text-gh-fg">{fullSlug}</code> and its metadata. Type <code class="font-mono font-semibold text-gh-fg">{fullSlug}</code> below to confirm.
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <input
                type="text"
                bind:value={deleteConfirmSlug}
                data-testid="delete-repo-confirm-input"
                placeholder={fullSlug}
                class="gh-input min-w-[220px] flex-1 font-mono"
              />
              <button
                type="button"
                data-testid="delete-repo-btn"
                disabled={deletingRepo || deleteConfirmSlug.trim() !== fullSlug}
                onclick={handleDeleteRepository}
                class="gh-btn-danger-solid"
              >
                <Icons name="trash" size={13} />
                <span>{deletingRepo ? 'Deleting…' : 'Delete Repository'}</span>
              </button>
            </div>
          </div>
        </div>
      </section>
    {/if}
  </div>
</div>
