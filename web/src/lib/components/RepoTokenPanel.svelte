<script lang="ts">
  import type {
    AgentIdentity,
    BranchInfo,
    CapabilityToken,
    ChangeStack,
    Intent,
    OrgSummary,
    OutboundWebhook,
    RepoCollaborator,
    RepoPermission,
    RepoTeamAccess,
    Repository,
    Team,
    User,
    UserSummary,
    WebhookDelivery
  } from '../types';
  import * as api from '../api';
  import { formatUTC, shortID, statusBadgeClasses } from '../format';
  import { repoTabPath } from '../router';
  import Icons from './Icons.svelte';

  type SettingsSection = 'general' | 'access' | 'mirror' | 'webhooks';

  interface Props {
    selectedRepo: Repository | null;
    currentUser: User | null;
    agents?: AgentIdentity[];
    tokens?: CapabilityToken[];
    intents?: Intent[];
    stacks?: ChangeStack[];
    onRepositoriesChanged: (selectSlug?: string) => Promise<void>;
    onAgentsChanged?: () => Promise<void>;
    onTokensChanged?: () => Promise<void>;
    onNavigate?: (path: string) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    selectedRepo,
    currentUser,
    tokens = [],
    stacks = [],
    onRepositoriesChanged,
    onNavigate,
    onNotify
  }: Props = $props();

  let activeSection = $state<SettingsSection>('general');

  // --- Section 1: General + Danger Zone ---
  let editDescription = $state('');
  let editVisibility = $state<'private' | 'internal' | 'public'>('private');
  let editDefaultBranch = $state('main');
  let branches = $state<BranchInfo[]>([]);
  let savingGeneral = $state(false);
  let togglingArchive = $state(false);
  let deleteConfirmSlug = $state('');
  let deletingRepo = $state(false);

  // --- Section 2: Collaborators & Teams ---
  let users = $state<UserSummary[]>([]);
  let orgs = $state<OrgSummary[]>([]);
  let availableTeams = $state<Array<Team & { org_slug: string }>>([]);
  let repoCollabs = $state<RepoCollaborator[]>([]);
  let repoTeams = $state<RepoTeamAccess[]>([]);
  let collabUserId = $state('');
  let collabPerm = $state<RepoPermission>('write');
  let repoTeamId = $state('');
  let repoTeamPerm = $state<RepoPermission>('write');
  let loadingAccess = $state(false);
  let accessBusy = $state(false);

  // --- Section 3: Upstream Git Mirror ---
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

  // --- Section 4: Outbound Webhooks ---
  const WEBHOOK_EVENT_PRESETS = [
    '*',
    'intent.plan_pending',
    'intent.plan_approved',
    'stack.created',
    'stack.submitted',
    'stack.merged',
    'stack.closed',
    'review.submitted',
    'comment.created',
    'verification.completed',
    'taint.triggered',
    'release.published'
  ];

  let webhooks = $state<OutboundWebhook[]>([]);
  let newHookURL = $state('');
  let newHookSecret = $state('');
  let newHookEvents = $state<string[]>(['*']);
  let creatingHook = $state(false);
  let activeDeliveriesHookId = $state<string | null>(null);
  let deliveries = $state<WebhookDelivery[]>([]);
  let loadingDeliveries = $state(false);
  let redeliveringId = $state<string | null>(null);

  const activeTokensCount = $derived(tokens.filter((t) => !t.revoked_at).length);
  const taintedTokensCount = $derived(
    tokens.filter((t) => !t.revoked_at && t.taint_state !== 'clean').length
  );
  const totalAccessCount = $derived(repoCollabs.length + repoTeams.length);

  let loadedRepoId = '';

  $effect(() => {
    const r = selectedRepo;
    if (!r) {
      loadedRepoId = '';
      branches = [];
      repoCollabs = [];
      repoTeams = [];
      webhooks = [];
      activeDeliveriesHookId = null;
      deliveries = [];
      return;
    }

    // Sync General fields
    editDescription = r.description ?? '';
    editVisibility = r.visibility ?? 'private';
    editDefaultBranch = r.default_branch || 'main';
    deleteConfirmSlug = '';

    // Sync Mirror fields
    mirrorEnabled = Boolean(r.mirror_enabled);
    mirrorProvider = r.mirror_provider || 'github';
    mirrorUpstreamURL = r.mirror_upstream_url ?? '';
    mirrorTrunkBranch = r.mirror_upstream_trunk_branch || r.default_branch || 'main';
    mirrorAuthKind = r.mirror_auth_kind || 'none';
    mirrorAuthCredentialRef = r.mirror_auth_ref ?? '';
    mirrorWebhookSecretRef = r.mirror_webhook_secret_ref ?? '';
    mirrorBidirectional = Boolean(r.mirror_bidirectional);
    mirrorRemoteAPIBase = r.mirror_remote_api_base ?? '';
    const sec = r.mirror_interval_sec ?? 900;
    mirrorInterval = sec > 0 ? `${Math.max(1, Math.round(sec / 60))}m` : '0';

    if (r.id !== loadedRepoId) {
      loadedRepoId = r.id;
      activeDeliveriesHookId = null;
      deliveries = [];
      void loadRepoSettingsData(r);
    }
  });

  async function loadRepoSettingsData(r: Repository) {
    loadingAccess = true;
    try {
      const [brList, cList, rtList, whList, uList, oList] = await Promise.all([
        api.listBranches(r.owner_slug, r.name).catch(() => [] as BranchInfo[]),
        api.listRepoCollaborators(r.owner_slug, r.name).catch(() => [] as RepoCollaborator[]),
        api.listRepoTeams(r.owner_slug, r.name).catch(() => [] as RepoTeamAccess[]),
        api.listWebhooks(r.owner_slug, r.name).catch(() => [] as OutboundWebhook[]),
        currentUser ? api.listUsers({ limit: 100 }).catch(() => [] as UserSummary[]) : Promise.resolve([] as UserSummary[]),
        currentUser ? api.listOrgs(undefined, 50).catch(() => [] as OrgSummary[]) : Promise.resolve([] as OrgSummary[])
      ]);
      branches = brList;
      repoCollabs = cList;
      repoTeams = rtList;
      webhooks = whList;
      users = uList;
      orgs = oList;

      // Load teams for repo's org (or all accessible orgs up to 6) so team names resolve cleanly
      const targetOrgs = r.org_id
        ? oList.filter((o) => o.org_id === r.org_id || o.slug === r.owner_slug)
        : oList.slice(0, 6);
      const teamBatches = await Promise.all(
        targetOrgs.map(async (org) => {
          const list = await api.listOrgTeams(org.slug).catch(() => [] as Team[]);
          return list.map((t) => ({ ...t, org_slug: org.slug }));
        })
      );
      availableTeams = teamBatches.flat();
    } finally {
      loadingAccess = false;
    }
  }

  function userInitials(u?: { display_name?: string; username?: string } | null): string {
    const src = (u?.display_name || u?.username || '?').trim();
    const parts = src.split(/\s+/).filter(Boolean);
    if (parts.length >= 2) return `${parts[0][0]}${parts[1][0]}`.toUpperCase();
    return src.slice(0, 2).toUpperCase();
  }

  // --- General Handlers ---
  async function handleSaveGeneral(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo) return;
    savingGeneral = true;
    try {
      await api.updateRepository(selectedRepo.owner_slug, selectedRepo.name, {
        description: editDescription.trim(),
        visibility: editVisibility,
        default_branch: editDefaultBranch.trim() || selectedRepo.default_branch || 'main'
      });
      await onRepositoriesChanged();
      onNotify('success', 'Saved repository general settings');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to save repository settings');
    } finally {
      savingGeneral = false;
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

  // --- Collaborators & Teams Handlers ---
  async function handleUpsertCollab(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo || !collabUserId.trim()) return;
    accessBusy = true;
    try {
      await api.upsertRepoCollaborator(selectedRepo.owner_slug, selectedRepo.name, collabUserId.trim(), collabPerm);
      collabUserId = '';
      repoCollabs = await api.listRepoCollaborators(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Updated repository collaborator');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update collaborator');
    } finally {
      accessBusy = false;
    }
  }

  async function handleChangeCollabPerm(userId: string, permission: RepoPermission) {
    if (!selectedRepo) return;
    accessBusy = true;
    try {
      await api.upsertRepoCollaborator(selectedRepo.owner_slug, selectedRepo.name, userId, permission);
      repoCollabs = await api.listRepoCollaborators(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', `Updated collaborator permission → ${permission}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update permission');
    } finally {
      accessBusy = false;
    }
  }

  async function handleRemoveCollab(userId: string) {
    if (!selectedRepo) return;
    accessBusy = true;
    try {
      await api.removeRepoCollaborator(selectedRepo.owner_slug, selectedRepo.name, userId);
      repoCollabs = await api.listRepoCollaborators(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Removed repository collaborator');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove collaborator');
    } finally {
      accessBusy = false;
    }
  }

  async function handleUpsertRepoTeam(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo || !repoTeamId.trim()) return;
    accessBusy = true;
    try {
      await api.upsertRepoTeam(selectedRepo.owner_slug, selectedRepo.name, repoTeamId.trim(), repoTeamPerm);
      repoTeamId = '';
      repoTeams = await api.listRepoTeams(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Updated repository team access');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update repository team');
    } finally {
      accessBusy = false;
    }
  }

  async function handleChangeRepoTeamPerm(teamId: string, permission: RepoPermission) {
    if (!selectedRepo) return;
    accessBusy = true;
    try {
      await api.upsertRepoTeam(selectedRepo.owner_slug, selectedRepo.name, teamId, permission);
      repoTeams = await api.listRepoTeams(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', `Updated team permission → ${permission}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update team permission');
    } finally {
      accessBusy = false;
    }
  }

  async function handleRemoveRepoTeam(teamId: string) {
    if (!selectedRepo) return;
    accessBusy = true;
    try {
      await api.removeRepoTeam(selectedRepo.owner_slug, selectedRepo.name, teamId);
      repoTeams = await api.listRepoTeams(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Removed repository team access');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove repository team');
    } finally {
      accessBusy = false;
    }
  }

  // --- Mirror Handlers ---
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

  // --- Webhook Handlers ---
  function toggleHookEvent(ev: string) {
    if (ev === '*') {
      newHookEvents = ['*'];
      return;
    }
    const withoutWild = newHookEvents.filter((e) => e !== '*');
    if (withoutWild.includes(ev)) {
      const next = withoutWild.filter((e) => e !== ev);
      newHookEvents = next.length > 0 ? next : ['*'];
    } else {
      newHookEvents = [...withoutWild, ev];
    }
  }

  async function handleCreateWebhook(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo || !newHookURL.trim()) return;
    creatingHook = true;
    try {
      await api.createWebhook(selectedRepo.owner_slug, selectedRepo.name, {
        url: newHookURL.trim(),
        secret: newHookSecret.trim() || undefined,
        events: newHookEvents.length > 0 ? newHookEvents : ['*'],
        is_active: true
      });
      newHookURL = '';
      newHookSecret = '';
      webhooks = await api.listWebhooks(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Created outbound webhook');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create outbound webhook');
    } finally {
      creatingHook = false;
    }
  }

  async function handleToggleWebhook(wh: OutboundWebhook) {
    if (!selectedRepo) return;
    try {
      await api.updateWebhook(selectedRepo.owner_slug, selectedRepo.name, wh.webhook_id, {
        is_active: !wh.is_active
      });
      webhooks = await api.listWebhooks(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', `${wh.is_active ? 'Paused' : 'Activated'} webhook`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update webhook');
    }
  }

  async function handleDeleteWebhook(webhookId: string) {
    if (!selectedRepo) return;
    try {
      await api.deleteWebhook(selectedRepo.owner_slug, selectedRepo.name, webhookId);
      if (activeDeliveriesHookId === webhookId) {
        activeDeliveriesHookId = null;
        deliveries = [];
      }
      webhooks = await api.listWebhooks(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Deleted outbound webhook');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete webhook');
    }
  }

  async function inspectDeliveries(webhookId: string) {
    if (!selectedRepo) return;
    if (activeDeliveriesHookId === webhookId) {
      activeDeliveriesHookId = null;
      deliveries = [];
      return;
    }
    activeDeliveriesHookId = webhookId;
    loadingDeliveries = true;
    try {
      deliveries = await api.listWebhookDeliveries(selectedRepo.owner_slug, selectedRepo.name, webhookId);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load deliveries');
      deliveries = [];
    } finally {
      loadingDeliveries = false;
    }
  }

  async function handleRedeliver(webhookId: string, deliveryId: string) {
    if (!selectedRepo) return;
    redeliveringId = deliveryId;
    try {
      await api.redeliverWebhook(selectedRepo.owner_slug, selectedRepo.name, webhookId, deliveryId);
      deliveries = await api.listWebhookDeliveries(selectedRepo.owner_slug, selectedRepo.name, webhookId);
      onNotify('success', `Redelivered webhook ${shortID(deliveryId, 8)}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Redelivery failed');
    } finally {
      redeliveringId = null;
    }
  }
</script>

<!-- Focused GitHub Repository Settings Two-Column Layout -->
<div class="gh-grid-2-left" data-testid="repos-tokens-workbench">
  <!-- Left Settings Navigation Sidebar + Quick Links Card -->
  <aside class="space-y-4">
    <nav class="gh-card p-2 text-xs" aria-label="Repository settings navigation">
      <div class="px-2.5 pb-1.5 pt-1 text-[11px] font-semibold uppercase tracking-wide text-gh-muted">
        Repository Settings
      </div>
      <div class="space-y-0.5">
        <button
          type="button"
          data-testid="settings-nav-general"
          aria-current={activeSection === 'general' ? 'page' : undefined}
          onclick={() => (activeSection = 'general')}
          class="settings-nav-item {activeSection === 'general' ? 'active' : ''}"
        >
          <span class="flex items-center gap-2">
            <Icons name="sliders" size={14} class={activeSection === 'general' ? 'text-gh-accent' : 'text-gh-muted'} />
            <span>General</span>
          </span>
          {#if selectedRepo?.is_archived}
            <span class="gh-pill gh-pill-attention px-1.5 py-0 text-[10px]">Archived</span>
          {/if}
        </button>

        <button
          type="button"
          data-testid="settings-nav-access"
          aria-current={activeSection === 'access' ? 'page' : undefined}
          onclick={() => (activeSection = 'access')}
          class="settings-nav-item {activeSection === 'access' ? 'active' : ''}"
        >
          <span class="flex items-center gap-2">
            <Icons name="users" size={14} class={activeSection === 'access' ? 'text-gh-accent' : 'text-gh-muted'} />
            <span>Collaborators &amp; Teams</span>
          </span>
          {#if totalAccessCount > 0}
            <span class="gh-counter">{totalAccessCount}</span>
          {/if}
        </button>

        <button
          type="button"
          data-testid="settings-nav-mirror"
          aria-current={activeSection === 'mirror' ? 'page' : undefined}
          onclick={() => (activeSection = 'mirror')}
          class="settings-nav-item {activeSection === 'mirror' ? 'active' : ''}"
        >
          <span class="flex items-center gap-2">
            <Icons name="sync" size={14} class={activeSection === 'mirror' ? 'text-gh-accent' : 'text-gh-muted'} />
            <span>Upstream Git Mirror</span>
          </span>
          {#if selectedRepo?.mirror_enabled}
            <span
              class="h-2 w-2 rounded-full {selectedRepo.mirror_last_status === 'failed'
                ? 'bg-gh-danger-emphasis'
                : 'bg-gh-success-emphasis'}"
              title="Mirror enabled ({selectedRepo.mirror_last_status ?? 'ok'})"
            ></span>
          {/if}
        </button>

        <button
          type="button"
          data-testid="settings-nav-webhooks"
          aria-current={activeSection === 'webhooks' ? 'page' : undefined}
          onclick={() => (activeSection = 'webhooks')}
          class="settings-nav-item {activeSection === 'webhooks' ? 'active' : ''}"
        >
          <span class="flex items-center gap-2">
            <Icons name="webhook" size={14} class={activeSection === 'webhooks' ? 'text-gh-accent' : 'text-gh-muted'} />
            <span>Outbound Webhooks</span>
          </span>
          {#if webhooks.length > 0}
            <span class="gh-counter">{webhooks.length}</span>
          {/if}
        </button>
      </div>
    </nav>

    <!-- Quick Links Card (Security, Organizations, People, Account) -->
    <div class="gh-card" data-testid="settings-quick-links">
      <div class="gh-card-header text-xs">
        <span>Related Settings &amp; Directories</span>
      </div>
      <div class="divide-y divide-gh-border-muted text-xs">
        {#if selectedRepo}
          <button
            type="button"
            data-testid="quicklink-repo-security"
            onclick={() => onNavigate?.(repoTabPath(selectedRepo.owner_slug, selectedRepo.name, 'security'))}
            class="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors hover:bg-gh-subtle"
          >
            <span class="flex min-w-0 items-center gap-2">
              <Icons name="shield" size={14} class="text-gh-accent" />
              <span class="min-w-0">
                <span class="block font-semibold text-gh-fg">Security &amp; Zero-Trust Tokens</span>
                <span class="block text-[11px] text-gh-muted">vsc_ tokens, PathGuard &amp; HITL policy</span>
              </span>
            </span>
            {#if taintedTokensCount > 0}
              <span class="gh-pill gh-pill-attention">{taintedTokensCount} tainted</span>
            {:else}
              <span class="gh-counter">{activeTokensCount}</span>
            {/if}
          </button>
        {/if}

        <button
          type="button"
          data-testid="quicklink-orgs"
          onclick={() =>
            onNavigate?.(
              selectedRepo?.org_id
                ? `/orgs/${encodeURIComponent(selectedRepo.owner_slug)}`
                : '/orgs'
            )}
          class="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors hover:bg-gh-subtle"
        >
          <span class="flex items-center gap-2">
            <Icons name="org" size={14} class="text-gh-done" />
            <span>
              <span class="block font-semibold text-gh-fg">Organizations</span>
              <span class="block text-[11px] text-gh-muted">Org memberships, teams &amp; org repos</span>
            </span>
          </span>
          <Icons name="arrow-right" size={13} class="text-gh-muted" />
        </button>

        <button
          type="button"
          data-testid="quicklink-people"
          onclick={() => onNavigate?.('/people')}
          class="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors hover:bg-gh-subtle"
        >
          <span class="flex items-center gap-2">
            <Icons name="people" size={14} class="text-gh-muted" />
            <span>
              <span class="block font-semibold text-gh-fg">People</span>
              <span class="block text-[11px] text-gh-muted">User directory &amp; admin roles</span>
            </span>
          </span>
          <Icons name="arrow-right" size={13} class="text-gh-muted" />
        </button>

        <button
          type="button"
          data-testid="quicklink-account-settings"
          onclick={() => onNavigate?.('/settings')}
          class="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors hover:bg-gh-subtle"
        >
          <span class="flex items-center gap-2">
            <Icons name="key" size={14} class="text-gh-muted" />
            <span>
              <span class="block font-semibold text-gh-fg">Account, SSH Keys &amp; PATs</span>
              <span class="block text-[11px] text-gh-muted">Personal profile, SSH keys &amp; vsp_ PATs</span>
            </span>
          </span>
          <Icons name="arrow-right" size={13} class="text-gh-muted" />
        </button>
      </div>
    </div>
  </aside>

  <!-- Right Main Settings Content -->
  <div class="min-w-0 space-y-6">
    {#if !selectedRepo}
      <div class="gh-empty text-xs text-gh-muted">
        Select a repository to configure its settings.
      </div>

    <!-- Section 1: General + Danger Zone -->
    {:else if activeSection === 'general'}
      {@const fullSlug = `${selectedRepo.owner_slug}/${selectedRepo.name}`}
      <section id="settings-general" class="gh-box overflow-hidden" data-testid="repo-general-settings">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
          <div>
            <h2 class="text-sm font-semibold text-gh-fg">General</h2>
            <p class="text-xs text-gh-muted">
              Update repository description, visibility, and default branch for <code class="font-mono">{fullSlug}</code>.
            </p>
          </div>
          <span class="gh-pill capitalize">{selectedRepo.visibility}</span>
        </div>

        <form onsubmit={handleSaveGeneral} class="space-y-4 p-4 text-xs" data-testid="repo-general-form">
          <div>
            <label for="repo-desc-input" class="block font-semibold text-gh-fg">Description</label>
            <textarea
              id="repo-desc-input"
              rows="2"
              bind:value={editDescription}
              data-testid="repo-description-input"
              placeholder="Short description of this repository…"
              class="gh-input mt-1 w-full"
            ></textarea>
          </div>

          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div>
              <label for="repo-vis-select" class="block font-semibold text-gh-fg">Visibility</label>
              <select
                id="repo-vis-select"
                bind:value={editVisibility}
                data-testid="repo-visibility-select"
                class="gh-input mt-1 w-full"
              >
                <option value="private">Private — only collaborators &amp; org teams</option>
                <option value="internal">Internal — visible to authenticated users</option>
                <option value="public">Public — visible to everyone</option>
              </select>
            </div>

            <div>
              <label for="repo-default-branch" class="block font-semibold text-gh-fg">Default Branch</label>
              {#if branches.length > 0}
                <select
                  id="repo-default-branch"
                  bind:value={editDefaultBranch}
                  data-testid="repo-default-branch-select"
                  class="gh-input mt-1 w-full font-mono"
                >
                  {#if !branches.some((b) => b.name === editDefaultBranch)}
                    <option value={editDefaultBranch}>{editDefaultBranch}</option>
                  {/if}
                  {#each branches as br (br.name)}
                    <option value={br.name}>{br.name}{br.is_default ? ' (current default)' : ''}</option>
                  {/each}
                </select>
              {:else}
                <input
                  id="repo-default-branch"
                  type="text"
                  bind:value={editDefaultBranch}
                  placeholder="main"
                  class="gh-input mt-1 w-full font-mono"
                />
              {/if}
            </div>
          </div>

          <div class="grid grid-cols-2 gap-3 rounded-md border border-gh-border-muted bg-gh-subtle/60 p-3 font-mono text-[11px] text-gh-muted sm:grid-cols-4">
            <div>
              <span class="block text-[10px] uppercase">Repo ID</span>
              <span class="text-gh-fg">{shortID(selectedRepo.id, 12)}</span>
            </div>
            <div>
              <span class="block text-[10px] uppercase">HEAD SHA</span>
              <span class="text-gh-fg">{shortID(selectedRepo.head_commit_sha, 10)}</span>
            </div>
            <div>
              <span class="block text-[10px] uppercase">Created</span>
              <span class="text-gh-fg">{formatUTC(selectedRepo.created_at).slice(0, 10)}</span>
            </div>
            <div>
              <span class="block text-[10px] uppercase">Updated</span>
              <span class="text-gh-fg">{formatUTC(selectedRepo.updated_at).slice(0, 10)}</span>
            </div>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-2 border-t border-gh-border-muted pt-3">
            <span class="text-[11px] text-gh-muted">
              Looking for HITL gates, PathGuard rules, or <code class="font-mono">vsc_</code> tokens?
              <button
                type="button"
                onclick={() => onNavigate?.(repoTabPath(selectedRepo.owner_slug, selectedRepo.name, 'security'))}
                class="font-medium text-gh-accent hover:underline"
              >
                Open Security tab →
              </button>
            </span>
            <button
              type="submit"
              disabled={savingGeneral}
              data-testid="repo-general-save-btn"
              class="gh-btn-primary"
            >
              {savingGeneral ? 'Saving…' : 'Save Changes'}
            </button>
          </div>
        </form>
      </section>

      <!-- Danger Zone: Archive & Delete -->
      <section
        id="settings-danger"
        class="gh-box overflow-hidden border-gh-danger-border"
        data-testid="repo-danger-zone"
      >
        <div class="gh-box-header bg-gh-danger-subtle/60 px-4 py-3">
          <h2 class="text-sm font-semibold text-gh-danger">Danger Zone</h2>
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
                Permanently deletes <code class="font-mono text-gh-fg">{fullSlug}</code> and its metadata. Type
                <code class="font-mono font-semibold text-gh-fg">{fullSlug}</code> below to confirm.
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

    <!-- Section 2: Collaborators & Teams -->
    {:else if activeSection === 'access'}
      <section id="settings-access" class="gh-box overflow-hidden" data-testid="repo-access-section">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
          <div>
            <h2 class="text-sm font-semibold text-gh-fg">Collaborators &amp; Teams</h2>
            <p class="text-xs text-gh-muted">
              Manage fine-grained RBAC permissions (<code class="font-mono">read · triage · write · maintain · admin</code>) for this repository.
            </p>
          </div>
          {#if loadingAccess}
            <span class="font-mono text-[11px] text-gh-muted">Loading…</span>
          {/if}
        </div>

        <div class="grid grid-cols-1 gap-6 p-4 text-xs xl:grid-cols-2">
          <!-- Direct Collaborators -->
          <div class="space-y-3">
            <div class="flex items-center justify-between gap-2">
              <span class="flex items-center gap-1.5 font-semibold text-gh-fg">
                <Icons name="people" size={14} class="text-gh-muted" />
                <span>Direct Collaborators</span>
                <span class="gh-counter">{repoCollabs.length}</span>
              </span>
              {#if onNavigate}
                <button type="button" onclick={() => onNavigate?.('/people')} class="text-[11px] text-gh-accent hover:underline">
                  People directory →
                </button>
              {/if}
            </div>

            <form onsubmit={handleUpsertCollab} class="flex flex-wrap items-center gap-2" data-testid="add-collab-form">
              {#if users.length > 0}
                <select bind:value={collabUserId} aria-label="Select collaborator user" class="gh-input min-w-[160px] flex-1">
                  <option value="">Select user…</option>
                  {#each users as u (u.id)}
                    <option value={u.id}>@{u.username} ({u.display_name || u.role})</option>
                  {/each}
                </select>
              {:else}
                <input bind:value={collabUserId} placeholder="user_id (UUIDv7)" class="gh-input min-w-[160px] flex-1 font-mono" />
              {/if}
              <select bind:value={collabPerm} aria-label="Collaborator permission" class="gh-input">
                <option value="read">read</option>
                <option value="triage">triage</option>
                <option value="write">write</option>
                <option value="maintain">maintain</option>
                <option value="admin">admin</option>
              </select>
              <button type="submit" disabled={accessBusy || !collabUserId.trim()} class="gh-btn-primary">
                <Icons name="plus" size={12} />
                <span>Grant</span>
              </button>
            </form>

            <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
              {#if repoCollabs.length === 0}
                <div class="p-4 text-center text-gh-muted">No direct collaborators assigned yet.</div>
              {:else}
                {#each repoCollabs as col (col.user_id)}
                  {@const matchedUser = users.find((u) => u.id === col.user_id)}
                  <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5 hover:bg-gh-subtle/50">
                    <div class="flex min-w-0 items-center gap-2.5">
                      <span class="gh-avatar gh-avatar-sm">{userInitials(matchedUser)}</span>
                      <div class="min-w-0">
                        {#if matchedUser && onNavigate}
                          <button
                            type="button"
                            onclick={() => onNavigate?.(`/people/${encodeURIComponent(matchedUser.username)}`)}
                            class="truncate font-semibold text-gh-fg hover:text-gh-accent hover:underline"
                          >
                            {matchedUser.display_name || matchedUser.username}
                          </button>
                          <div class="font-mono text-[10px] text-gh-muted">@{matchedUser.username}</div>
                        {:else}
                          <span class="font-mono font-semibold text-gh-fg">
                            {matchedUser ? `@${matchedUser.username}` : shortID(col.user_id, 12)}
                          </span>
                        {/if}
                      </div>
                    </div>

                    <div class="flex items-center gap-1.5">
                      <select
                        value={col.permission}
                        disabled={accessBusy}
                        aria-label="Permission for {matchedUser?.username ?? col.user_id}"
                        onchange={(e) =>
                          handleChangeCollabPerm(col.user_id, (e.currentTarget as HTMLSelectElement).value as RepoPermission)}
                        class="gh-input py-0.5 font-mono text-[11px]"
                      >
                        <option value="read">read</option>
                        <option value="triage">triage</option>
                        <option value="write">write</option>
                        <option value="maintain">maintain</option>
                        <option value="admin">admin</option>
                      </select>
                      <button
                        type="button"
                        disabled={accessBusy}
                        onclick={() => handleRemoveCollab(col.user_id)}
                        class="gh-btn-danger px-2 py-0.5 text-[11px]"
                      >
                        Remove
                      </button>
                    </div>
                  </div>
                {/each}
              {/if}
            </div>
          </div>

          <!-- Organization Teams -->
          <div class="space-y-3">
            <div class="flex items-center justify-between gap-2">
              <span class="flex items-center gap-1.5 font-semibold text-gh-fg">
                <Icons name="team" size={14} class="text-gh-done" />
                <span>Team Access</span>
                <span class="gh-counter">{repoTeams.length}</span>
              </span>
              {#if onNavigate}
                <button
                  type="button"
                  onclick={() =>
                    onNavigate?.(
                      selectedRepo?.org_id
                        ? `/orgs/${encodeURIComponent(selectedRepo.owner_slug)}/teams`
                        : '/orgs'
                    )}
                  class="text-[11px] text-gh-accent hover:underline"
                >
                  Manage org teams →
                </button>
              {/if}
            </div>

            <form onsubmit={handleUpsertRepoTeam} class="flex flex-wrap items-center gap-2" data-testid="add-repo-team-form">
              {#if availableTeams.length > 0}
                <select bind:value={repoTeamId} aria-label="Select organization team" class="gh-input min-w-[160px] flex-1">
                  <option value="">Select team…</option>
                  {#each availableTeams as tm (tm.team_id)}
                    <option value={tm.team_id}>{tm.org_slug}/{tm.slug} ({tm.name})</option>
                  {/each}
                </select>
              {:else}
                <input bind:value={repoTeamId} placeholder="team_id (UUIDv7)" class="gh-input min-w-[160px] flex-1 font-mono" />
              {/if}
              <select bind:value={repoTeamPerm} aria-label="Team permission" class="gh-input">
                <option value="read">read</option>
                <option value="triage">triage</option>
                <option value="write">write</option>
                <option value="maintain">maintain</option>
                <option value="admin">admin</option>
              </select>
              <button type="submit" disabled={accessBusy || !repoTeamId.trim()} class="gh-btn-primary">
                <Icons name="plus" size={12} />
                <span>Grant</span>
              </button>
            </form>

            <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
              {#if repoTeams.length === 0}
                <div class="p-4 text-center text-gh-muted">No organization teams assigned to this repository.</div>
              {:else}
                {#each repoTeams as rt (rt.team_id)}
                  {@const matchedTeam = availableTeams.find((t) => t.team_id === rt.team_id)}
                  <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5 hover:bg-gh-subtle/50">
                    <div class="min-w-0">
                      <div class="font-semibold text-gh-fg">
                        {matchedTeam ? matchedTeam.name || matchedTeam.slug : shortID(rt.team_id, 12)}
                      </div>
                      {#if matchedTeam}
                        <div class="font-mono text-[10px] text-gh-muted">{matchedTeam.org_slug}/{matchedTeam.slug}</div>
                      {/if}
                    </div>
                    <div class="flex items-center gap-1.5">
                      <select
                        value={rt.permission}
                        disabled={accessBusy}
                        aria-label="Permission for team {matchedTeam?.slug ?? rt.team_id}"
                        onchange={(e) =>
                          handleChangeRepoTeamPerm(rt.team_id, (e.currentTarget as HTMLSelectElement).value as RepoPermission)}
                        class="gh-input py-0.5 font-mono text-[11px]"
                      >
                        <option value="read">read</option>
                        <option value="triage">triage</option>
                        <option value="write">write</option>
                        <option value="maintain">maintain</option>
                        <option value="admin">admin</option>
                      </select>
                      <button
                        type="button"
                        disabled={accessBusy}
                        onclick={() => handleRemoveRepoTeam(rt.team_id)}
                        class="gh-btn-danger px-2 py-0.5 text-[11px]"
                      >
                        Remove
                      </button>
                    </div>
                  </div>
                {/each}
              {/if}
            </div>
          </div>
        </div>
      </section>

    <!-- Section 3: Upstream Git Mirror & Bidirectional Bridge -->
    {:else if activeSection === 'mirror'}
      <section id="settings-mirror" class="gh-box overflow-hidden" data-testid="mirror-panel">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
          <div>
            <h2 class="text-sm font-semibold text-gh-fg">Upstream Git Mirror &amp; Bidirectional Bridge</h2>
            <p class="text-xs text-gh-muted">
              Pull-mirror an upstream forge into <code class="font-mono">refs/mirrors/upstream/*</code> and optionally push trunk or sync ChangeStack PRs upstream.
            </p>
          </div>
          <span class="gh-label border uppercase {statusBadgeClasses(selectedRepo.mirror_last_status ?? 'never')}">
            {selectedRepo.mirror_last_status ?? 'never'}
          </span>
        </div>

        <div class="p-4 text-xs">
          <form onsubmit={handleSaveMirror} class="space-y-3.5">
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
        </div>
      </section>

    <!-- Section 4: Outbound Webhooks & Delivery Inspector -->
    {:else if activeSection === 'webhooks'}
      <section id="settings-webhooks" class="gh-box overflow-hidden" data-testid="repo-webhooks-section">
        <div class="gh-box-header flex flex-wrap items-center justify-between gap-2 px-4 py-3">
          <div>
            <h2 class="text-sm font-semibold text-gh-fg">Outbound Webhooks</h2>
            <p class="text-xs text-gh-muted">
              HMAC-SHA256 signed event notifications with delivery logs and one-click redelivery.
            </p>
          </div>
          <span class="gh-counter">{webhooks.length}</span>
        </div>

        <div class="space-y-5 p-4 text-xs">
          <!-- Create Webhook Form -->
          <form onsubmit={handleCreateWebhook} class="space-y-3 rounded-md border border-gh-border bg-gh-subtle/40 p-3.5" data-testid="create-webhook-form">
            <div class="font-semibold text-gh-fg">Add Outbound Webhook</div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label for="hook-url" class="block font-medium text-gh-fg">Payload URL</label>
                <input
                  id="hook-url"
                  type="url"
                  required
                  bind:value={newHookURL}
                  placeholder="https://ci.example.com/verset-webhook"
                  class="gh-input mt-1 w-full font-mono"
                />
              </div>
              <div>
                <label for="hook-secret" class="block font-medium text-gh-fg">HMAC Secret (optional)</label>
                <input
                  id="hook-secret"
                  type="password"
                  bind:value={newHookSecret}
                  placeholder="whsec_…"
                  class="gh-input mt-1 w-full font-mono"
                />
              </div>
            </div>

            <div>
              <div class="mb-1.5 font-medium text-gh-fg">Subscribed Events</div>
              <div class="flex flex-wrap gap-1.5">
                {#each WEBHOOK_EVENT_PRESETS as ev (ev)}
                  <label
                    class="inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors {newHookEvents.includes(ev)
                      ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                      : 'border-gh-border bg-gh-canvas text-gh-muted hover:text-gh-fg'}"
                  >
                    <input
                      type="checkbox"
                      checked={newHookEvents.includes(ev)}
                      onchange={() => toggleHookEvent(ev)}
                      class="h-3 w-3 rounded accent-gh-accent-emphasis"
                    />
                    <span>{ev}</span>
                  </label>
                {/each}
              </div>
            </div>

            <div class="pt-1">
              <button type="submit" disabled={creatingHook || !newHookURL.trim()} class="gh-btn-primary">
                <Icons name="plus" size={13} />
                <span>{creatingHook ? 'Adding…' : 'Add Webhook'}</span>
              </button>
            </div>
          </form>

          <!-- Webhooks List -->
          <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
            {#if webhooks.length === 0}
              <div class="p-6 text-center text-gh-muted">No outbound webhooks configured for this repository.</div>
            {:else}
              {#each webhooks as wh (wh.webhook_id)}
                <div class="p-3.5" data-testid="webhook-row-{wh.webhook_id}">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="min-w-0 flex-1">
                      <div class="flex flex-wrap items-center gap-2">
                        <code class="truncate font-mono font-semibold text-gh-fg">{wh.url}</code>
                        <span class="gh-label border uppercase {statusBadgeClasses(wh.is_active ? 'active' : 'disabled')}">
                          {wh.is_active ? 'active' : 'paused'}
                        </span>
                      </div>
                      <div class="mt-1.5 flex flex-wrap items-center gap-1">
                        {#each wh.events ?? [] as ev (ev)}
                          <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0 font-mono text-[10px] text-gh-muted">
                            {ev}
                          </span>
                        {/each}
                      </div>
                    </div>

                    <div class="flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        onclick={() => inspectDeliveries(wh.webhook_id)}
                        class="gh-btn py-0.5 text-[11px] {activeDeliveriesHookId === wh.webhook_id
                          ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                          : ''}"
                      >
                        <Icons name="activity" size={12} />
                        <span>Deliveries</span>
                      </button>
                      <button
                        type="button"
                        onclick={() => handleToggleWebhook(wh)}
                        class="gh-btn py-0.5 text-[11px]"
                      >
                        {wh.is_active ? 'Pause' : 'Resume'}
                      </button>
                      <button
                        type="button"
                        onclick={() => handleDeleteWebhook(wh.webhook_id)}
                        class="gh-btn-danger py-0.5 text-[11px]"
                      >
                        Delete
                      </button>
                    </div>
                  </div>

                  <!-- Delivery Logs Drawer -->
                  {#if activeDeliveriesHookId === wh.webhook_id}
                    <div class="mt-3 rounded-md border border-gh-border-muted bg-gh-subtle/50 p-3" data-testid="webhook-deliveries-panel">
                      <div class="mb-2 flex items-center justify-between text-[11px] font-semibold text-gh-fg">
                        <span>Recent Deliveries ({deliveries.length})</span>
                        {#if loadingDeliveries}
                          <span class="font-mono font-normal text-gh-muted">Loading…</span>
                        {/if}
                      </div>

                      {#if !loadingDeliveries && deliveries.length === 0}
                        <p class="text-[11px] text-gh-muted">No delivery attempts recorded yet.</p>
                      {:else}
                        <div class="divide-y divide-gh-border-muted rounded border border-gh-border bg-gh-canvas">
                          {#each deliveries as del (del.delivery_id)}
                            {@const isOk = del.status_code >= 200 && del.status_code < 300}
                            <div class="space-y-1 p-2.5 text-[11px]">
                              <div class="flex flex-wrap items-center justify-between gap-2">
                                <div class="flex flex-wrap items-center gap-2">
                                  <span
                                    class="gh-label border font-mono {isOk
                                      ? 'border-gh-success-border bg-gh-success-subtle text-gh-success'
                                      : 'border-gh-danger-border bg-gh-danger-subtle text-gh-danger'}"
                                  >
                                    HTTP {del.status_code || 'ERR'}
                                  </span>
                                  <code class="font-mono font-semibold text-gh-fg">{del.event_type}</code>
                                  <span class="font-mono text-gh-muted">attempt #{del.attempt_count}</span>
                                </div>
                                <div class="flex items-center gap-2">
                                  <span class="font-mono text-[10px] text-gh-muted">{formatUTC(del.delivered_at || del.created_at)}</span>
                                  <button
                                    type="button"
                                    data-testid="redeliver-btn-{del.delivery_id}"
                                    disabled={redeliveringId === del.delivery_id}
                                    onclick={() => handleRedeliver(wh.webhook_id, del.delivery_id)}
                                    class="gh-btn px-2 py-0.5 text-[10px]"
                                  >
                                    <Icons name="sync" size={10} />
                                    <span>{redeliveringId === del.delivery_id ? 'Sending…' : 'Redeliver'}</span>
                                  </button>
                                </div>
                              </div>
                              {#if del.error_message}
                                <div class="font-mono text-[10px] text-gh-danger">{del.error_message}</div>
                              {:else if del.response_body}
                                <pre class="max-h-20 overflow-auto rounded bg-gh-subtle p-1.5 font-mono text-[10px] text-gh-muted">{del.response_body}</pre>
                              {/if}
                            </div>
                          {/each}
                        </div>
                      {/if}
                    </div>
                  {/if}
                </div>
              {/each}
            {/if}
          </div>
        </div>
      </section>
    {/if}
  </div>
</div>

<style>
  .settings-nav-item {
    display: flex;
    width: 100%;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    border-radius: var(--gh-rounded-md);
    padding: 7px 10px;
    text-align: left;
    font-weight: 500;
    color: var(--fg-default);
    border-left: 2px solid transparent;
    transition: background-color 100ms ease-out, color 100ms ease-out;
  }

  .settings-nav-item:hover {
    background-color: var(--canvas-subtle);
  }

  .settings-nav-item.active {
    background-color: var(--accent-subtle);
    color: var(--fg-default);
    font-weight: 600;
    border-left-color: var(--accent-emphasis);
  }
</style>
