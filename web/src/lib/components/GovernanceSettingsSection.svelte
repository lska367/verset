<script lang="ts">
  import type {
    OrgMember,
    OrgRole,
    Organization,
    OutboundWebhook,
    RepoCollaborator,
    RepoPermission,
    RepoTeamAccess,
    Repository,
    SSHPublicKey,
    Team,
    TeamMember,
    TeamRole,
    User,
    UserRole,
    WebhookDelivery
  } from '../types';
  import * as api from '../api';
  import { formatUTC, shortID, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    selectedRepo: Repository | null;
    currentUser: User | null;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let { selectedRepo, currentUser, onNotify }: Props = $props();

  const isGlobalAdmin = $derived(currentUser?.role === 'admin');

  // --- SSH Public Keys ---
  let sshKeys = $state<SSHPublicKey[]>([]);
  let newSSHTitle = $state('');
  let newSSHKey = $state('');
  let savingSSH = $state(false);

  // --- Users (Admin) & Self Password ---
  let users = $state<User[]>([]);
  let newUsername = $state('');
  let newUserEmail = $state('');
  let newUserDisplayName = $state('');
  let newUserPassword = $state('');
  let newUserRole = $state<UserRole>('member');
  let creatingUser = $state(false);

  let pwTargetUserId = $state('');
  let currentPassword = $state('');
  let newPassword = $state('');
  let updatingPassword = $state(false);

  // --- Organizations & Teams ---
  let orgs = $state<Organization[]>([]);
  let selectedOrgSlug = $state('');
  let orgMembers = $state<OrgMember[]>([]);
  let orgTeams = $state<Team[]>([]);
  let selectedTeamSlug = $state('');
  let teamMembers = $state<TeamMember[]>([]);

  let newOrgSlug = $state('');
  let newOrgDisplay = $state('');
  let newOrgDesc = $state('');
  let creatingOrg = $state(false);

  let orgMemberUserId = $state('');
  let orgMemberRole = $state<OrgRole>('member');

  let newTeamSlug = $state('');
  let newTeamName = $state('');
  let newTeamDesc = $state('');

  let teamMemberUserId = $state('');
  let teamMemberRole = $state<TeamRole>('member');

  // --- Repo Collaborators & Repo Teams ---
  let repoCollabs = $state<RepoCollaborator[]>([]);
  let repoTeams = $state<RepoTeamAccess[]>([]);
  let collabUserId = $state('');
  let collabPerm = $state<RepoPermission>('write');
  let repoTeamId = $state('');
  let repoTeamPerm = $state<RepoPermission>('write');

  // --- Outbound Webhooks & Deliveries ---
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

  // Load account-level governance data when currentUser changes
  $effect(() => {
    if (!currentUser) {
      sshKeys = [];
      users = [];
      orgs = [];
      return;
    }
    pwTargetUserId = currentUser.id;
    void loadAccountGovernance();
  });

  // Load repo-scoped access & webhooks when selectedRepo changes
  $effect(() => {
    const r = selectedRepo;
    if (!r) {
      repoCollabs = [];
      repoTeams = [];
      webhooks = [];
      activeDeliveriesHookId = null;
      deliveries = [];
      return;
    }
    void loadRepoGovernance(r.owner_slug, r.name);
  });

  // Load selected org members & teams
  $effect(() => {
    const slug = selectedOrgSlug;
    if (!slug) {
      orgMembers = [];
      orgTeams = [];
      selectedTeamSlug = '';
      teamMembers = [];
      return;
    }
    void loadOrgDetails(slug);
  });

  $effect(() => {
    const oSlug = selectedOrgSlug;
    const tSlug = selectedTeamSlug;
    if (!oSlug || !tSlug) {
      teamMembers = [];
      return;
    }
    void api
      .listTeamMembers(oSlug, tSlug)
      .then((m) => (teamMembers = m))
      .catch(() => (teamMembers = []));
  });

  async function loadAccountGovernance() {
    const [kList, uList, oList] = await Promise.all([
      api.listSSHKeys().catch(() => [] as SSHPublicKey[]),
      api.listUsers().catch(() => [] as User[]),
      api.listOrgs().catch(() => [] as Organization[])
    ]);
    sshKeys = kList;
    users = uList;
    orgs = oList;
    if (oList.length > 0 && !oList.some((o) => o.slug === selectedOrgSlug)) {
      selectedOrgSlug = oList[0].slug;
    }
  }

  async function loadOrgDetails(slug: string) {
    const [mList, tList] = await Promise.all([
      api.listOrgMembers(slug).catch(() => [] as OrgMember[]),
      api.listOrgTeams(slug).catch(() => [] as Team[])
    ]);
    orgMembers = mList;
    orgTeams = tList;
    if (tList.length > 0 && !tList.some((t) => t.slug === selectedTeamSlug)) {
      selectedTeamSlug = tList[0].slug;
    } else if (tList.length === 0) {
      selectedTeamSlug = '';
    }
  }

  async function loadRepoGovernance(owner: string, repo: string) {
    const [cList, rtList, whList] = await Promise.all([
      api.listRepoCollaborators(owner, repo).catch(() => [] as RepoCollaborator[]),
      api.listRepoTeams(owner, repo).catch(() => [] as RepoTeamAccess[]),
      api.listWebhooks(owner, repo).catch(() => [] as OutboundWebhook[])
    ]);
    repoCollabs = cList;
    repoTeams = rtList;
    webhooks = whList;
  }

  // --- SSH Key Handlers ---
  async function handleAddSSHKey(e: SubmitEvent) {
    e.preventDefault();
    if (!newSSHKey.trim()) return;
    savingSSH = true;
    try {
      await api.addSSHKey({ title: newSSHTitle.trim() || undefined, public_key: newSSHKey.trim() });
      newSSHTitle = '';
      newSSHKey = '';
      sshKeys = await api.listSSHKeys();
      onNotify('success', 'Added SSH public key');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to add SSH key');
    } finally {
      savingSSH = false;
    }
  }

  async function handleDeleteSSHKey(keyId: string) {
    try {
      await api.deleteSSHKey(keyId);
      sshKeys = await api.listSSHKeys();
      onNotify('success', 'Deleted SSH public key');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete SSH key');
    }
  }

  // --- User Handlers ---
  async function handleCreateUser(e: SubmitEvent) {
    e.preventDefault();
    if (!newUsername.trim() || !newUserEmail.trim()) return;
    creatingUser = true;
    try {
      await api.createUser({
        username: newUsername.trim(),
        email: newUserEmail.trim(),
        display_name: newUserDisplayName.trim() || undefined,
        password: newUserPassword || undefined,
        role: newUserRole
      });
      newUsername = '';
      newUserEmail = '';
      newUserDisplayName = '';
      newUserPassword = '';
      users = await api.listUsers();
      onNotify('success', 'Created user account');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create user');
    } finally {
      creatingUser = false;
    }
  }

  async function handleToggleUserActive(u: User) {
    try {
      await api.updateUser(u.id, { is_active: !u.is_active });
      users = await api.listUsers();
      onNotify('success', `${u.is_active ? 'Disabled' : 'Activated'} user @${u.username}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update user');
    }
  }

  async function handleChangeUserRole(u: User, role: UserRole) {
    try {
      await api.updateUser(u.id, { role });
      users = await api.listUsers();
      onNotify('success', `Updated @${u.username} role → ${role}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to change user role');
    }
  }

  async function handleDeleteUser(u: User) {
    try {
      await api.deleteUser(u.id);
      users = await api.listUsers();
      onNotify('success', `Deleted user @${u.username}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete user');
    }
  }

  async function handleSetPassword(e: SubmitEvent) {
    e.preventDefault();
    const targetId = pwTargetUserId || currentUser?.id;
    if (!targetId || !newPassword) return;
    updatingPassword = true;
    try {
      await api.setUserPassword(targetId, {
        current_password: currentPassword || undefined,
        new_password: newPassword
      });
      currentPassword = '';
      newPassword = '';
      onNotify('success', 'Password updated');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update password');
    } finally {
      updatingPassword = false;
    }
  }

  // --- Org & Team Handlers ---
  async function handleCreateOrg(e: SubmitEvent) {
    e.preventDefault();
    if (!newOrgSlug.trim()) return;
    creatingOrg = true;
    try {
      const created = await api.createOrg({
        slug: newOrgSlug.trim(),
        display_name: newOrgDisplay.trim() || undefined,
        description: newOrgDesc.trim() || undefined
      });
      newOrgSlug = '';
      newOrgDisplay = '';
      newOrgDesc = '';
      orgs = await api.listOrgs();
      selectedOrgSlug = created.slug;
      onNotify('success', `Created organization ${created.slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create organization');
    } finally {
      creatingOrg = false;
    }
  }

  async function handleDeleteOrg(slug: string) {
    try {
      await api.deleteOrg(slug);
      orgs = await api.listOrgs();
      selectedOrgSlug = orgs[0]?.slug ?? '';
      onNotify('success', `Deleted organization ${slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete organization');
    }
  }

  async function handleAddOrgMember(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedOrgSlug || !orgMemberUserId.trim()) return;
    try {
      await api.upsertOrgMember(selectedOrgSlug, orgMemberUserId.trim(), orgMemberRole);
      orgMemberUserId = '';
      await loadOrgDetails(selectedOrgSlug);
      onNotify('success', 'Updated organization member');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to add org member');
    }
  }

  async function handleRemoveOrgMember(userId: string) {
    if (!selectedOrgSlug) return;
    try {
      await api.removeOrgMember(selectedOrgSlug, userId);
      await loadOrgDetails(selectedOrgSlug);
      onNotify('success', 'Removed organization member');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove org member');
    }
  }

  async function handleCreateTeam(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedOrgSlug || !newTeamSlug.trim()) return;
    try {
      const created = await api.createOrgTeam(selectedOrgSlug, {
        slug: newTeamSlug.trim(),
        name: newTeamName.trim() || undefined,
        description: newTeamDesc.trim() || undefined
      });
      newTeamSlug = '';
      newTeamName = '';
      newTeamDesc = '';
      await loadOrgDetails(selectedOrgSlug);
      selectedTeamSlug = created.slug;
      onNotify('success', `Created team ${created.slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create team');
    }
  }

  async function handleDeleteTeam(slug: string) {
    if (!selectedOrgSlug) return;
    try {
      await api.deleteOrgTeam(selectedOrgSlug, slug);
      await loadOrgDetails(selectedOrgSlug);
      onNotify('success', `Deleted team ${slug}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete team');
    }
  }

  async function handleAddTeamMember(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedOrgSlug || !selectedTeamSlug || !teamMemberUserId.trim()) return;
    try {
      await api.upsertTeamMember(selectedOrgSlug, selectedTeamSlug, teamMemberUserId.trim(), teamMemberRole);
      teamMemberUserId = '';
      teamMembers = await api.listTeamMembers(selectedOrgSlug, selectedTeamSlug);
      onNotify('success', 'Updated team member');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to add team member');
    }
  }

  async function handleRemoveTeamMember(userId: string) {
    if (!selectedOrgSlug || !selectedTeamSlug) return;
    try {
      await api.removeTeamMember(selectedOrgSlug, selectedTeamSlug, userId);
      teamMembers = await api.listTeamMembers(selectedOrgSlug, selectedTeamSlug);
      onNotify('success', 'Removed team member');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove team member');
    }
  }

  // --- Repo Collaborators & Teams Handlers ---
  async function handleUpsertCollab(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo || !collabUserId.trim()) return;
    try {
      await api.upsertRepoCollaborator(selectedRepo.owner_slug, selectedRepo.name, collabUserId.trim(), collabPerm);
      collabUserId = '';
      repoCollabs = await api.listRepoCollaborators(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Updated repository collaborator');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update collaborator');
    }
  }

  async function handleRemoveCollab(userId: string) {
    if (!selectedRepo) return;
    try {
      await api.removeRepoCollaborator(selectedRepo.owner_slug, selectedRepo.name, userId);
      repoCollabs = await api.listRepoCollaborators(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Removed repository collaborator');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove collaborator');
    }
  }

  async function handleUpsertRepoTeam(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedRepo || !repoTeamId.trim()) return;
    try {
      await api.upsertRepoTeam(selectedRepo.owner_slug, selectedRepo.name, repoTeamId.trim(), repoTeamPerm);
      repoTeamId = '';
      repoTeams = await api.listRepoTeams(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Updated repository team access');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update repository team');
    }
  }

  async function handleRemoveRepoTeam(teamId: string) {
    if (!selectedRepo) return;
    try {
      await api.removeRepoTeam(selectedRepo.owner_slug, selectedRepo.name, teamId);
      repoTeams = await api.listRepoTeams(selectedRepo.owner_slug, selectedRepo.name);
      onNotify('success', 'Removed repository team access');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove repository team');
    }
  }

  // --- Outbound Webhook Handlers ---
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

<!-- SSH Public Keys -->
<section id="settings-ssh-keys" class="gh-box scroll-mt-32 overflow-hidden" data-testid="ssh-keys-section">
  <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
    <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
      <Icons name="key" size={15} class="text-gh-muted" />
      <span>SSH Public Keys</span>
      <span class="gh-counter">{sshKeys.length}</span>
    </div>
    <span class="text-xs text-gh-muted">Ed25519 / RSA / ECDSA (DSA rejected)</span>
  </div>

  <div class="space-y-4 p-4 text-xs">
    <form onsubmit={handleAddSSHKey} class="space-y-2.5" data-testid="add-ssh-key-form">
      <input bind:value={newSSHTitle} placeholder="Key title (e.g. Work Laptop)" class="gh-input w-full" />
      <textarea
        rows="2"
        required
        bind:value={newSSHKey}
        placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI… user@host"
        class="gh-input w-full font-mono"
      ></textarea>
      <button type="submit" disabled={savingSSH} class="gh-btn-primary">
        {savingSSH ? 'Adding Key…' : 'Add SSH Public Key'}
      </button>
    </form>

    {#if sshKeys.length > 0}
      <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
        {#each sshKeys as k (k.id)}
          <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
            <div class="min-w-0">
              <div class="font-semibold text-gh-fg">{k.title}</div>
              <div class="font-mono text-[11px] text-gh-muted">{k.fingerprint_sha256}</div>
              <div class="font-mono text-[10px] text-gh-muted">added {formatUTC(k.created_at)}</div>
            </div>
            <button type="button" onclick={() => handleDeleteSSHKey(k.id)} class="gh-btn-danger py-0.5 text-[11px]">
              Delete
            </button>
          </div>
        {/each}
      </div>
    {:else}
      <p class="text-gh-muted">No SSH public keys registered for your account.</p>
    {/if}
  </div>
</section>

<!-- Access Control: Repo Collaborators & Repo Teams -->
<section id="settings-access" class="gh-box scroll-mt-32 overflow-hidden" data-testid="repo-access-section">
  <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
    <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
      <Icons name="users" size={15} class="text-gh-muted" />
      <span>Repository Access (Collaborators &amp; Teams)</span>
    </div>
    <span class="text-xs text-gh-muted">RBAC: read · triage · write · maintain · admin</span>
  </div>

  <div class="grid grid-cols-1 gap-6 p-4 text-xs xl:grid-cols-2">
    {#if !selectedRepo}
      <p class="text-gh-muted xl:col-span-2">Select a repository to manage collaborators and team access.</p>
    {:else}
      <!-- Collaborators -->
      <div class="space-y-3">
        <div class="font-semibold text-gh-fg">Collaborators ({repoCollabs.length})</div>
        <form onsubmit={handleUpsertCollab} class="flex flex-wrap items-center gap-2">
          {#if users.length > 0}
            <select bind:value={collabUserId} class="gh-input min-w-[150px] flex-1">
              <option value="">Select user…</option>
              {#each users as u (u.id)}
                <option value={u.id}>@{u.username} ({u.display_name})</option>
              {/each}
            </select>
          {:else}
            <input bind:value={collabUserId} placeholder="user_id (UUIDv7)" class="gh-input min-w-[150px] flex-1 font-mono" />
          {/if}
          <select bind:value={collabPerm} class="gh-input">
            <option value="read">read</option>
            <option value="triage">triage</option>
            <option value="write">write</option>
            <option value="maintain">maintain</option>
            <option value="admin">admin</option>
          </select>
          <button type="submit" disabled={!collabUserId.trim()} class="gh-btn-primary">Grant</button>
        </form>

        <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
          {#if repoCollabs.length === 0}
            <div class="p-3 text-gh-muted">No direct collaborators assigned.</div>
          {:else}
            {#each repoCollabs as col (col.user_id)}
              {@const matchedUser = users.find((u) => u.id === col.user_id)}
              <div class="flex items-center justify-between gap-2 px-3 py-2">
                <div class="flex items-center gap-2">
                  <span class="font-mono font-semibold text-gh-fg">
                    {matchedUser ? `@${matchedUser.username}` : shortID(col.user_id, 12)}
                  </span>
                  <span class="gh-label border uppercase {statusBadgeClasses(col.permission)}">{col.permission}</span>
                </div>
                <button type="button" onclick={() => handleRemoveCollab(col.user_id)} class="gh-btn-danger px-2 py-0.5 text-[11px]">
                  Remove
                </button>
              </div>
            {/each}
          {/if}
        </div>
      </div>

      <!-- Repo Teams -->
      <div class="space-y-3">
        <div class="font-semibold text-gh-fg">Repository Teams ({repoTeams.length})</div>
        <form onsubmit={handleUpsertRepoTeam} class="flex flex-wrap items-center gap-2">
          {#if orgTeams.length > 0}
            <select bind:value={repoTeamId} class="gh-input min-w-[150px] flex-1">
              <option value="">Select team…</option>
              {#each orgTeams as tm (tm.team_id)}
                <option value={tm.team_id}>{tm.slug} ({tm.name})</option>
              {/each}
            </select>
          {:else}
            <input bind:value={repoTeamId} placeholder="team_id (UUIDv7)" class="gh-input min-w-[150px] flex-1 font-mono" />
          {/if}
          <select bind:value={repoTeamPerm} class="gh-input">
            <option value="read">read</option>
            <option value="triage">triage</option>
            <option value="write">write</option>
            <option value="maintain">maintain</option>
            <option value="admin">admin</option>
          </select>
          <button type="submit" disabled={!repoTeamId.trim()} class="gh-btn-primary">Grant</button>
        </form>

        <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
          {#if repoTeams.length === 0}
            <div class="p-3 text-gh-muted">No organization teams assigned to this repository.</div>
          {:else}
            {#each repoTeams as rt (rt.team_id)}
              <div class="flex items-center justify-between gap-2 px-3 py-2">
                <div class="flex items-center gap-2">
                  <span class="font-mono font-semibold text-gh-fg">{shortID(rt.team_id, 12)}</span>
                  <span class="gh-label border uppercase {statusBadgeClasses(rt.permission)}">{rt.permission}</span>
                </div>
                <button type="button" onclick={() => handleRemoveRepoTeam(rt.team_id)} class="gh-btn-danger px-2 py-0.5 text-[11px]">
                  Remove
                </button>
              </div>
            {/each}
          {/if}
        </div>
      </div>
    {/if}
  </div>
</section>

<!-- Organizations & Teams Governance -->
<section id="settings-orgs" class="gh-box scroll-mt-32 overflow-hidden" data-testid="orgs-teams-section">
  <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
    <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
      <Icons name="building" size={15} class="text-gh-muted" />
      <span>Organizations &amp; Teams</span>
      <span class="gh-counter">{orgs.length}</span>
    </div>
  </div>

  <div class="space-y-4 p-4 text-xs">
    <form onsubmit={handleCreateOrg} class="grid grid-cols-1 gap-2 sm:grid-cols-4">
      <input required bind:value={newOrgSlug} placeholder="org-slug" class="gh-input font-mono" />
      <input bind:value={newOrgDisplay} placeholder="Display Name" class="gh-input" />
      <input bind:value={newOrgDesc} placeholder="Description" class="gh-input" />
      <button type="submit" disabled={creatingOrg} class="gh-btn-primary">
        {creatingOrg ? 'Creating…' : 'Create Org'}
      </button>
    </form>

    {#if orgs.length > 0}
      <div class="flex flex-wrap items-center gap-2 border-t border-gh-border-muted pt-3">
        <label for="org-selector" class="font-semibold text-gh-fg">Active Org:</label>
        <select id="org-selector" bind:value={selectedOrgSlug} class="gh-input font-mono">
          {#each orgs as o (o.org_id)}
            <option value={o.slug}>{o.slug} ({o.display_name})</option>
          {/each}
        </select>
        {#if selectedOrgSlug}
          <button type="button" onclick={() => handleDeleteOrg(selectedOrgSlug)} class="gh-btn-danger ml-auto py-1 text-[11px]">
            Delete Org
          </button>
        {/if}
      </div>

      {#if selectedOrgSlug}
        <div class="grid grid-cols-1 gap-4 xl:grid-cols-2">
          <!-- Org Members -->
          <div class="space-y-2.5 rounded-md border border-gh-border p-3">
            <div class="font-semibold text-gh-fg">Org Members ({orgMembers.length})</div>
            <form onsubmit={handleAddOrgMember} class="flex flex-wrap gap-1.5">
              {#if users.length > 0}
                <select bind:value={orgMemberUserId} class="gh-input flex-1">
                  <option value="">Select user…</option>
                  {#each users as u (u.id)}
                    <option value={u.id}>@{u.username}</option>
                  {/each}
                </select>
              {:else}
                <input bind:value={orgMemberUserId} placeholder="user_id" class="gh-input flex-1 font-mono" />
              {/if}
              <select bind:value={orgMemberRole} class="gh-input">
                <option value="member">member</option>
                <option value="maintainer">maintainer</option>
                <option value="owner">owner</option>
              </select>
              <button type="submit" class="gh-btn">Upsert</button>
            </form>
            <div class="divide-y divide-gh-border-muted">
              {#each orgMembers as om (om.user_id)}
                <div class="flex items-center justify-between py-1.5">
                  <span class="font-mono">{users.find((u) => u.id === om.user_id)?.username ?? shortID(om.user_id, 10)} · <strong>{om.role}</strong></span>
                  <button type="button" onclick={() => handleRemoveOrgMember(om.user_id)} class="text-gh-danger hover:underline">Remove</button>
                </div>
              {/each}
            </div>
          </div>

          <!-- Org Teams & Team Members -->
          <div class="space-y-2.5 rounded-md border border-gh-border p-3">
            <div class="font-semibold text-gh-fg">Org Teams ({orgTeams.length})</div>
            <form onsubmit={handleCreateTeam} class="flex flex-wrap gap-1.5">
              <input required bind:value={newTeamSlug} placeholder="team-slug" class="gh-input w-28 font-mono" />
              <input bind:value={newTeamName} placeholder="Team Name" class="gh-input flex-1" />
              <button type="submit" class="gh-btn">Create</button>
            </form>

            {#if orgTeams.length > 0}
              <div class="flex flex-wrap items-center gap-2 pt-1">
                <select bind:value={selectedTeamSlug} class="gh-input flex-1 font-mono">
                  {#each orgTeams as tm (tm.team_id)}
                    <option value={tm.slug}>{tm.slug} ({tm.name})</option>
                  {/each}
                </select>
                {#if selectedTeamSlug}
                  <button type="button" onclick={() => handleDeleteTeam(selectedTeamSlug)} class="gh-btn-danger py-0.5 text-[11px]">
                    Delete Team
                  </button>
                {/if}
              </div>

              {#if selectedTeamSlug}
                <form onsubmit={handleAddTeamMember} class="flex flex-wrap gap-1.5 pt-1">
                  {#if users.length > 0}
                    <select bind:value={teamMemberUserId} class="gh-input flex-1">
                      <option value="">Add member…</option>
                      {#each users as u (u.id)}
                        <option value={u.id}>@{u.username}</option>
                      {/each}
                    </select>
                  {:else}
                    <input bind:value={teamMemberUserId} placeholder="user_id" class="gh-input flex-1 font-mono" />
                  {/if}
                  <select bind:value={teamMemberRole} class="gh-input">
                    <option value="member">member</option>
                    <option value="maintainer">maintainer</option>
                  </select>
                  <button type="submit" class="gh-btn">Add</button>
                </form>
                <div class="divide-y divide-gh-border-muted">
                  {#each teamMembers as tmem (tmem.user_id)}
                    <div class="flex items-center justify-between py-1">
                      <span class="font-mono">{users.find((u) => u.id === tmem.user_id)?.username ?? shortID(tmem.user_id, 10)} · {tmem.role}</span>
                      <button type="button" onclick={() => handleRemoveTeamMember(tmem.user_id)} class="text-gh-danger hover:underline">Remove</button>
                    </div>
                  {/each}
                </div>
              {/if}
            {/if}
          </div>
        </div>
      {/if}
    {/if}
  </div>
</section>

<!-- Users & Passwords (Admin CRUD + Self Password Change) -->
<section id="settings-users" class="gh-box scroll-mt-32 overflow-hidden" data-testid="users-admin-section">
  <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
    <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
      <Icons name="users" size={15} class="text-gh-muted" />
      <span>Users &amp; Password Security</span>
      <span class="gh-counter">{users.length}</span>
    </div>
    {#if isGlobalAdmin}
      <span class="gh-label border border-gh-accent-border bg-gh-accent-subtle text-gh-accent">Admin</span>
    {/if}
  </div>

  <div class="space-y-4 p-4 text-xs">
    <!-- Password Update -->
    <form onsubmit={handleSetPassword} class="rounded-md border border-gh-border bg-gh-subtle/50 p-3 space-y-2.5">
      <div class="font-semibold text-gh-fg">Update Password</div>
      <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
        {#if isGlobalAdmin && users.length > 0}
          <select bind:value={pwTargetUserId} class="gh-input">
            {#each users as u (u.id)}
              <option value={u.id}>@{u.username} ({u.role})</option>
            {/each}
          </select>
        {:else}
          <input type="password" bind:value={currentPassword} placeholder="Current password" class="gh-input" />
        {/if}
        <input type="password" required bind:value={newPassword} placeholder="New password (min 12 chars)" class="gh-input" />
        <button type="submit" disabled={updatingPassword} class="gh-btn">
          {updatingPassword ? 'Updating…' : 'Set Password'}
        </button>
      </div>
    </form>

    {#if isGlobalAdmin}
      <form onsubmit={handleCreateUser} class="space-y-2.5 rounded-md border border-gh-border p-3" data-testid="create-user-form">
        <div class="font-semibold text-gh-fg">Create User (Admin)</div>
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <input required bind:value={newUsername} placeholder="username" class="gh-input font-mono" />
          <input required type="email" bind:value={newUserEmail} placeholder="user@example.com" class="gh-input" />
          <input bind:value={newUserDisplayName} placeholder="Display Name" class="gh-input" />
        </div>
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <input type="password" bind:value={newUserPassword} placeholder="Initial password (optional)" class="gh-input" />
          <select bind:value={newUserRole} class="gh-input">
            <option value="member">member</option>
            <option value="viewer">viewer</option>
            <option value="admin">admin</option>
          </select>
          <button type="submit" disabled={creatingUser} class="gh-btn-primary">
            {creatingUser ? 'Creating…' : 'Create User'}
          </button>
        </div>
      </form>

      {#if users.length > 0}
        <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
          {#each users as u (u.id)}
            <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
              <div class="flex flex-wrap items-center gap-2">
                <span class="font-mono font-semibold text-gh-fg">@{u.username}</span>
                <span class="text-gh-muted">{u.email}</span>
                <span class="gh-label border uppercase {statusBadgeClasses(u.is_active ? 'active' : 'disabled')}">
                  {u.is_active ? 'active' : 'disabled'}
                </span>
              </div>
              <div class="flex items-center gap-1.5">
                <select
                  value={u.role}
                  aria-label="User role for {u.username}"
                  onchange={(e) => handleChangeUserRole(u, (e.currentTarget as HTMLSelectElement).value as UserRole)}
                  class="gh-input py-0.5 text-[11px]"
                >
                  <option value="admin">admin</option>
                  <option value="member">member</option>
                  <option value="viewer">viewer</option>
                </select>
                <button type="button" onclick={() => handleToggleUserActive(u)} class="gh-btn py-0.5 text-[11px]">
                  {u.is_active ? 'Disable' : 'Enable'}
                </button>
                {#if u.id !== currentUser?.id}
                  <button type="button" onclick={() => handleDeleteUser(u)} class="gh-btn-danger py-0.5 text-[11px]">
                    Delete
                  </button>
                {/if}
              </div>
            </div>
          {/each}
        </div>
      {/if}
    {/if}
  </div>
</section>

<!-- Outbound Webhooks Manager -->
<section id="settings-webhooks" class="gh-box scroll-mt-32 overflow-hidden" data-testid="webhooks-section">
  <div class="gh-box-header flex items-center justify-between gap-2 px-4 py-3">
    <div class="flex items-center gap-2 text-sm font-semibold text-gh-fg">
      <Icons name="webhook" size={15} class="text-gh-muted" />
      <span>Outbound Webhooks</span>
      <span class="gh-counter">{webhooks.length}</span>
    </div>
    <span class="text-xs text-gh-muted">HMAC-SHA256 signed &amp; SSRF-hardened</span>
  </div>

  <div class="space-y-4 p-4 text-xs">
    {#if !selectedRepo}
      <p class="text-gh-muted">Select a repository to manage outbound webhooks.</p>
    {:else}
      <form onsubmit={handleCreateWebhook} class="space-y-3" data-testid="create-webhook-form">
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <input required type="url" bind:value={newHookURL} placeholder="https://hooks.example.com/verset" class="gh-input font-mono" />
          <input type="password" bind:value={newHookSecret} placeholder="HMAC signing secret (optional)" class="gh-input font-mono" />
        </div>
        <div class="flex flex-wrap gap-1.5">
          {#each WEBHOOK_EVENT_PRESETS as ev (ev)}
            <label
              class="inline-flex cursor-pointer items-center gap-1 rounded border px-2 py-0.5 font-mono text-[10px] {newHookEvents.includes(ev)
                ? 'border-gh-accent-border bg-gh-accent-subtle text-gh-accent'
                : 'border-gh-border bg-gh-subtle text-gh-muted'}"
            >
              <input
                type="checkbox"
                checked={newHookEvents.includes(ev)}
                onchange={() => toggleHookEvent(ev)}
                class="h-3 w-3 accent-gh-accent-emphasis"
              />
              <span>{ev}</span>
            </label>
          {/each}
        </div>
        <button type="submit" disabled={creatingHook} class="gh-btn-primary">
          {creatingHook ? 'Creating…' : 'Add Outbound Webhook'}
        </button>
      </form>

      {#if webhooks.length > 0}
        <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
          {#each webhooks as wh (wh.webhook_id)}
            <div class="space-y-2 p-3">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <code class="truncate font-mono font-semibold text-gh-fg">{wh.url}</code>
                    <span class="gh-label border uppercase {statusBadgeClasses(wh.is_active ? 'active' : 'disabled')}">
                      {wh.is_active ? 'active' : 'paused'}
                    </span>
                  </div>
                  <div class="mt-1 flex flex-wrap gap-1">
                    {#each wh.events ?? [] as ev (ev)}
                      <span class="rounded border border-gh-border bg-gh-subtle px-1.5 py-0 font-mono text-[10px] text-gh-muted">{ev}</span>
                    {/each}
                  </div>
                </div>
                <div class="flex items-center gap-1.5">
                  <button type="button" onclick={() => inspectDeliveries(wh.webhook_id)} class="gh-btn py-0.5 text-[11px]">
                    Deliveries
                  </button>
                  <button type="button" onclick={() => handleToggleWebhook(wh)} class="gh-btn py-0.5 text-[11px]">
                    {wh.is_active ? 'Pause' : 'Enable'}
                  </button>
                  <button type="button" onclick={() => handleDeleteWebhook(wh.webhook_id)} class="gh-btn-danger py-0.5 text-[11px]">
                    Delete
                  </button>
                </div>
              </div>

              {#if activeDeliveriesHookId === wh.webhook_id}
                <div class="rounded-md border border-gh-border-muted bg-gh-subtle/60 p-2.5" data-testid="webhook-deliveries-panel">
                  {#if loadingDeliveries}
                    <div class="text-gh-muted">Loading deliveries…</div>
                  {:else if deliveries.length === 0}
                    <div class="text-gh-muted">No deliveries recorded yet.</div>
                  {:else}
                    <div class="space-y-1.5">
                      {#each deliveries as deliv (deliv.delivery_id)}
                        <div class="flex flex-wrap items-center justify-between gap-2 rounded border border-gh-border bg-gh-canvas px-2.5 py-1.5 font-mono text-[11px]">
                          <div class="flex flex-wrap items-center gap-2">
                            <span class="gh-label border {deliv.status_code >= 200 && deliv.status_code < 300 ? statusBadgeClasses('passed') : statusBadgeClasses('failed')}">
                              HTTP {deliv.status_code || 'ERR'}
                            </span>
                            <span class="font-semibold text-gh-fg">{deliv.event_type}</span>
                            <span class="text-gh-muted">attempts:{deliv.attempt_count}</span>
                            {#if deliv.error_message}
                              <span class="text-gh-danger">{deliv.error_message}</span>
                            {/if}
                          </div>
                          <button
                            type="button"
                            data-testid="redeliver-webhook-btn"
                            disabled={redeliveringId === deliv.delivery_id}
                            onclick={() => handleRedeliver(wh.webhook_id, deliv.delivery_id)}
                            class="gh-btn px-2 py-0.5 font-sans text-[11px]"
                          >
                            {redeliveringId === deliv.delivery_id ? 'Sending…' : 'Redeliver'}
                          </button>
                        </div>
                      {/each}
                    </div>
                  {/if}
                </div>
              {/if}
            </div>
          {/each}
        </div>
      {/if}
    {/if}
  </div>
</section>
