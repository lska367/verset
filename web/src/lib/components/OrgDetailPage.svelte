<script lang="ts">
  import type {
    OrgMember,
    OrgRole,
    OrgSummary,
    RepoListSort,
    RepoPermission,
    RepoSummary,
    RepoTeamAccess,
    Team,
    TeamMember,
    TeamRole,
    User,
    UserSummary
  } from '../types';
  import type { OrgTab } from '../router';
  import * as api from '../api';
  import { repoTabPath } from '../router';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    orgSlug: string;
    activeTab: OrgTab;
    currentUser: User | null;
    sseTick: number;
    onNavigate: (path: string, replace?: boolean) => void;
    onOpenNewRepo: (orgSlug?: string) => void;
    onOrgsChanged: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    orgSlug,
    activeTab,
    currentUser,
    sseTick,
    onNavigate,
    onOpenNewRepo,
    onOrgsChanged,
    onNotify
  }: Props = $props();

  // Core org state
  let org = $state<OrgSummary | null>(null);
  let orgRepos = $state<RepoSummary[]>([]);
  let members = $state<OrgMember[]>([]);
  let teams = $state<Team[]>([]);
  let directoryUsers = $state<UserSummary[]>([]);
  let loading = $state(false);
  let loadError = $state<string | null>(null);
  let loadSeq = 0;

  // Tab 1: Repositories filter state
  let repoQ = $state('');
  let repoVis = $state('');
  let repoArchived = $state('');
  let repoSort = $state<RepoListSort>('updated');
  let reposLoading = $state(false);

  // Tab 2: People state
  let memberSearch = $state('');
  let addMemberUserId = $state('');
  let addMemberRole = $state<OrgRole>('member');
  let addingMember = $state(false);
  let busyMemberId = $state<string | null>(null);

  // Tab 3: Teams state
  let selectedTeamId = $state<string | null>(null);
  let teamMembers = $state<TeamMember[]>([]);
  let teamMembersLoading = $state(false);
  let teamRepoAccessMap = $state<Record<string, RepoTeamAccess>>({});
  let teamReposLoading = $state(false);

  let createTeamOpen = $state(false);
  let newTeamSlug = $state('');
  let newTeamName = $state('');
  let newTeamDesc = $state('');
  let newTeamParentId = $state('');
  let creatingTeam = $state(false);

  let editTeamOpen = $state(false);
  let editTeamName = $state('');
  let editTeamDesc = $state('');
  let editTeamParentId = $state('');
  let savingTeam = $state(false);
  let confirmDeleteTeam = $state(false);
  let deletingTeam = $state(false);

  let addTeamMemberUserId = $state('');
  let addTeamMemberRole = $state<TeamRole>('member');
  let addingTeamMember = $state(false);

  let grantRepoId = $state('');
  let grantRepoPerm = $state<RepoPermission>('write');
  let grantingRepo = $state(false);

  // Tab 4: Settings state
  let settingsDisplayName = $state('');
  let settingsDescription = $state('');
  let settingsPolicyJSON = $state('{}');
  let savingSettings = $state(false);
  let deleteConfirmSlug = $state('');
  let deletingOrg = $state(false);

  const canManageOrg = $derived(
    Boolean(
      currentUser &&
        (currentUser.role === 'admin' ||
          org?.my_role === 'owner' ||
          org?.my_role === 'maintainer')
    )
  );

  const isOrgOwner = $derived(
    Boolean(currentUser && (currentUser.role === 'admin' || org?.my_role === 'owner'))
  );

  const userById = $derived.by(() => {
    const map = new Map<string, UserSummary>();
    for (const u of directoryUsers) map.set(u.id, u);
    return map;
  });

  const memberIds = $derived(new Set(members.map((m) => m.user_id)));

  const nonMemberUsers = $derived(
    directoryUsers.filter((u) => !memberIds.has(u.id) && u.is_active)
  );

  const filteredMembers = $derived.by(() => {
    const term = memberSearch.trim().toLowerCase();
    if (!term) return members;
    return members.filter((m) => {
      const u = userById.get(m.user_id);
      return (
        m.role.toLowerCase().includes(term) ||
        m.user_id.toLowerCase().includes(term) ||
        (u?.username || '').toLowerCase().includes(term) ||
        (u?.display_name || '').toLowerCase().includes(term)
      );
    });
  });

  interface TreeTeamRow {
    team: Team;
    depth: number;
  }

  const nestedTeamRows = $derived.by<TreeTeamRow[]>(() => {
    const byId = new Map<string, Team>();
    const children = new Map<string, Team[]>();
    for (const t of teams) {
      byId.set(t.team_id, t);
    }
    const roots: Team[] = [];
    for (const t of teams) {
      const pid = t.parent_team_id && byId.has(t.parent_team_id) ? t.parent_team_id : null;
      if (!pid) {
        roots.push(t);
      } else {
        const list = children.get(pid) ?? [];
        list.push(t);
        children.set(pid, list);
      }
    }
    const sortByName = (a: Team, b: Team) => (a.name || a.slug).localeCompare(b.name || b.slug);
    roots.sort(sortByName);
    for (const list of children.values()) list.sort(sortByName);

    const out: TreeTeamRow[] = [];
    const visited = new Set<string>();
    function walk(node: Team, depth: number) {
      if (visited.has(node.team_id)) return;
      visited.add(node.team_id);
      out.push({ team: node, depth });
      for (const ch of children.get(node.team_id) ?? []) {
        walk(ch, depth + 1);
      }
    }
    for (const r of roots) walk(r, 0);
    // Catch any cyclic orphans
    for (const t of teams) {
      if (!visited.has(t.team_id)) walk(t, 0);
    }
    return out;
  });

  const selectedTeam = $derived(teams.find((t) => t.team_id === selectedTeamId) ?? null);

  const selectedTeamMemberIds = $derived(new Set(teamMembers.map((m) => m.user_id)));

  const availableTeamMemberCandidates = $derived.by(() => {
    // Prefer org members not yet in this team, falling back to active directory users
    const orgMemberUsers: UserSummary[] = [];
    for (const m of members) {
      if (selectedTeamMemberIds.has(m.user_id)) continue;
      const u = userById.get(m.user_id);
      if (u) orgMemberUsers.push(u);
    }
    if (orgMemberUsers.length > 0) return orgMemberUsers;
    return directoryUsers.filter((u) => !selectedTeamMemberIds.has(u.id) && u.is_active);
  });

  const canManageSelectedTeam = $derived.by(() => {
    if (canManageOrg) return true;
    if (!currentUser || !selectedTeam) return false;
    return teamMembers.some((m) => m.user_id === currentUser.id && m.role === 'maintainer');
  });

  const grantedReposForTeam = $derived.by(() => {
    return orgRepos
      .filter((r) => Boolean(teamRepoAccessMap[r.id]))
      .map((r) => ({ repo: r, access: teamRepoAccessMap[r.id] }));
  });

  const ungrantedOrgRepos = $derived(orgRepos.filter((r) => !teamRepoAccessMap[r.id]));

  const policyValidationError = $derived.by(() => {
    const raw = settingsPolicyJSON.trim();
    if (!raw) return null;
    try {
      const parsed = JSON.parse(raw);
      if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
        return 'Policy JSON should be a JSON object ({ ... }).';
      }
      return null;
    } catch (err) {
      return err instanceof Error ? err.message : 'Invalid JSON syntax';
    }
  });

  async function loadOrgWorkspace(slug: string) {
    if (!slug || !currentUser) return;
    const seq = ++loadSeq;
    loading = true;
    loadError = null;
    try {
      const [orgData, repoList, memberList, teamList, usersList] = await Promise.all([
        api.getOrg(slug),
        api.listOrgRepositories(slug, {
          q: repoQ.trim() || undefined,
          visibility: (repoVis as 'public' | 'internal' | 'private' | '') || undefined,
          archived: repoArchived === 'true' || repoArchived === 'false' ? repoArchived : undefined,
          sort: repoSort,
          limit: 100
        }),
        api.listOrgMembers(slug),
        api.listOrgTeams(slug),
        api.listUsers({ limit: 200 }).catch(() => [] as UserSummary[])
      ]);
      if (seq !== loadSeq) return;
      org = orgData;
      orgRepos = repoList;
      members = memberList;
      teams = teamList;
      directoryUsers = usersList;

      // Sync settings editor fields when org loads
      settingsDisplayName = orgData.display_name || orgData.slug;
      settingsDescription = orgData.description || '';
      try {
        settingsPolicyJSON = JSON.stringify(JSON.parse(orgData.policy_json || '{}'), null, 2);
      } catch {
        settingsPolicyJSON = orgData.policy_json || '{}';
      }

      if (teamList.length > 0 && (!selectedTeamId || !teamList.some((t) => t.team_id === selectedTeamId))) {
        selectedTeamId = teamList[0].team_id;
      } else if (teamList.length === 0) {
        selectedTeamId = null;
      }
    } catch (err) {
      if (seq === loadSeq) {
        const msg = err instanceof Error ? err.message : 'Failed to load organization';
        loadError = msg;
        onNotify('error', msg);
      }
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const slug = orgSlug;
    const _uid = currentUser?.id;
    const _tick = sseTick;
    void _uid;
    void _tick;
    if (!slug || !currentUser) return;
    void loadOrgWorkspace(slug);
  });

  async function loadFilteredOrgRepos(e?: Event) {
    e?.preventDefault();
    if (!orgSlug || !currentUser) return;
    reposLoading = true;
    try {
      orgRepos = await api.listOrgRepositories(orgSlug, {
        q: repoQ.trim() || undefined,
        visibility: (repoVis as 'public' | 'internal' | 'private' | '') || undefined,
        archived: repoArchived === 'true' || repoArchived === 'false' ? repoArchived : undefined,
        sort: repoSort,
        limit: 100
      });
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to filter org repositories');
    } finally {
      reposLoading = false;
    }
  }

  // Load selected team details (members + repo access)
  let teamDetailSeq = 0;

  async function loadSelectedTeamDetails(team: Team) {
    const seq = ++teamDetailSeq;
    teamMembersLoading = true;
    teamReposLoading = true;
    confirmDeleteTeam = false;
    editTeamOpen = false;
    editTeamName = team.name || team.slug;
    editTeamDesc = team.description || '';
    editTeamParentId = team.parent_team_id || '';
    try {
      const mList = await api.listTeamMembers(orgSlug, team.slug);
      if (seq !== teamDetailSeq) return;
      teamMembers = mList;
    } catch (err) {
      if (seq === teamDetailSeq) {
        teamMembers = [];
        onNotify('error', err instanceof Error ? err.message : 'Failed to load team members');
      }
    } finally {
      if (seq === teamDetailSeq) teamMembersLoading = false;
    }

    try {
      // Inspect org repositories for this team's access grants
      const accessMap: Record<string, RepoTeamAccess> = {};
      await Promise.all(
        orgRepos.slice(0, 30).map(async (r) => {
          try {
            const list = await api.listRepoTeams(r.owner_slug, r.name);
            const found = list.find((item) => item.team_id === team.team_id);
            if (found) {
              accessMap[r.id] = found;
            }
          } catch {
            // Caller may lack repo admin/read for repo teams on a specific repo
          }
        })
      );
      if (seq === teamDetailSeq) {
        teamRepoAccessMap = accessMap;
      }
    } finally {
      if (seq === teamDetailSeq) teamReposLoading = false;
    }
  }

  $effect(() => {
    const t = selectedTeam;
    const _tab = activeTab;
    const _reposCount = orgRepos.length;
    void _reposCount;
    if (t && _tab === 'teams') {
      void loadSelectedTeamDetails(t);
    }
  });

  // Member mutations
  async function handleAddMember(e: SubmitEvent) {
    e.preventDefault();
    if (!addMemberUserId) return;
    addingMember = true;
    try {
      await api.upsertOrgMember(orgSlug, addMemberUserId, addMemberRole);
      addMemberUserId = '';
      addMemberRole = 'member';
      await Promise.all([loadOrgWorkspace(orgSlug), onOrgsChanged()]);
      onNotify('success', 'Organization member added');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to add member');
    } finally {
      addingMember = false;
    }
  }

  async function handleUpdateMemberRole(userId: string, role: OrgRole) {
    busyMemberId = userId;
    try {
      await api.upsertOrgMember(orgSlug, userId, role);
      await loadOrgWorkspace(orgSlug);
      onNotify('success', 'Member role updated');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update member role');
    } finally {
      busyMemberId = null;
    }
  }

  async function handleRemoveMember(userId: string) {
    busyMemberId = userId;
    try {
      await api.removeOrgMember(orgSlug, userId);
      await Promise.all([loadOrgWorkspace(orgSlug), onOrgsChanged()]);
      onNotify('success', 'Member removed from organization');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove member');
    } finally {
      busyMemberId = null;
    }
  }

  // Team mutations (including PATCH /api/v1/orgs/{org}/teams/{team})
  async function patchOrgTeam(
    orgParam: string,
    teamSlugOrId: string,
    payload: { name?: string; description?: string; parent_team_id?: string | null }
  ): Promise<Team> {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Accept: 'application/json'
    };
    const pat = api.getStoredPAT();
    if (pat) headers['Authorization'] = `Bearer ${pat}`;
    const csrf = api.getCSRFToken();
    if (csrf) headers['X-CSRF-Token'] = csrf;

    const resp = await fetch(
      `/api/v1/orgs/${encodeURIComponent(orgParam)}/teams/${encodeURIComponent(teamSlugOrId)}`,
      {
        method: 'PATCH',
        credentials: 'same-origin',
        headers,
        body: JSON.stringify(payload)
      }
    );
    const text = await resp.text();
    let parsed: Record<string, unknown> = {};
    try {
      parsed = text ? (JSON.parse(text) as Record<string, unknown>) : {};
    } catch {
      parsed = {};
    }
    if (!resp.ok) {
      throw new Error(
        (typeof parsed.detail === 'string' && parsed.detail) ||
          (typeof parsed.title === 'string' && parsed.title) ||
          `Failed to update team (${resp.status})`
      );
    }
    return parsed as unknown as Team;
  }

  async function handleCreateTeam(e: SubmitEvent) {
    e.preventDefault();
    const slug = newTeamSlug.trim().toLowerCase();
    if (!slug) return;
    creatingTeam = true;
    try {
      const created = await api.createOrgTeam(orgSlug, {
        slug,
        name: newTeamName.trim() || slug,
        description: newTeamDesc.trim(),
        parent_team_id: newTeamParentId || null
      });
      createTeamOpen = false;
      newTeamSlug = '';
      newTeamName = '';
      newTeamDesc = '';
      newTeamParentId = '';
      selectedTeamId = created.team_id;
      await Promise.all([loadOrgWorkspace(orgSlug), onOrgsChanged()]);
      onNotify('success', `Team @${orgSlug}/${created.slug} created`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to create team');
    } finally {
      creatingTeam = false;
    }
  }

  async function handleSaveTeamEdit(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedTeam) return;
    savingTeam = true;
    try {
      await patchOrgTeam(orgSlug, selectedTeam.slug, {
        name: editTeamName.trim() || selectedTeam.slug,
        description: editTeamDesc.trim(),
        parent_team_id: editTeamParentId || ''
      });
      editTeamOpen = false;
      await loadOrgWorkspace(orgSlug);
      onNotify('success', `Team @${orgSlug}/${selectedTeam.slug} updated`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update team');
    } finally {
      savingTeam = false;
    }
  }

  async function handleDeleteTeam() {
    if (!selectedTeam) return;
    deletingTeam = true;
    const deletedSlug = selectedTeam.slug;
    try {
      await api.deleteOrgTeam(orgSlug, selectedTeam.slug);
      selectedTeamId = null;
      confirmDeleteTeam = false;
      await Promise.all([loadOrgWorkspace(orgSlug), onOrgsChanged()]);
      onNotify('success', `Team @${orgSlug}/${deletedSlug} deleted`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete team');
    } finally {
      deletingTeam = false;
    }
  }

  async function handleAddTeamMember(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedTeam || !addTeamMemberUserId) return;
    addingTeamMember = true;
    try {
      await api.upsertTeamMember(orgSlug, selectedTeam.slug, addTeamMemberUserId, addTeamMemberRole);
      addTeamMemberUserId = '';
      addTeamMemberRole = 'member';
      await loadSelectedTeamDetails(selectedTeam);
      onNotify('success', 'Team member added');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to add team member');
    } finally {
      addingTeamMember = false;
    }
  }

  async function handleUpdateTeamMemberRole(userId: string, role: TeamRole) {
    if (!selectedTeam) return;
    try {
      await api.upsertTeamMember(orgSlug, selectedTeam.slug, userId, role);
      await loadSelectedTeamDetails(selectedTeam);
      onNotify('success', 'Team member role updated');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update team member role');
    }
  }

  async function handleRemoveTeamMember(userId: string) {
    if (!selectedTeam) return;
    try {
      await api.removeTeamMember(orgSlug, selectedTeam.slug, userId);
      await loadSelectedTeamDetails(selectedTeam);
      onNotify('success', 'Team member removed');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to remove team member');
    }
  }

  async function handleGrantTeamRepo(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedTeam || !grantRepoId) return;
    const target = orgRepos.find((r) => r.id === grantRepoId);
    if (!target) return;
    const perm = grantRepoPerm;
    grantingRepo = true;
    try {
      await api.upsertRepoTeam(target.owner_slug, target.name, selectedTeam.team_id, perm);
      grantRepoId = '';
      grantRepoPerm = 'write';
      await loadSelectedTeamDetails(selectedTeam);
      onNotify('success', `Granted ${perm} access on ${target.owner_slug}/${target.name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to grant repository access');
    } finally {
      grantingRepo = false;
    }
  }

  async function handleUpdateTeamRepoPerm(repo: RepoSummary, perm: RepoPermission) {
    if (!selectedTeam) return;
    try {
      await api.upsertRepoTeam(repo.owner_slug, repo.name, selectedTeam.team_id, perm);
      await loadSelectedTeamDetails(selectedTeam);
      onNotify('success', `Updated ${repo.name} permission to ${perm}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update repository access');
    }
  }

  async function handleRevokeTeamRepo(repo: RepoSummary) {
    if (!selectedTeam) return;
    try {
      await api.removeRepoTeam(repo.owner_slug, repo.name, selectedTeam.team_id);
      await loadSelectedTeamDetails(selectedTeam);
      onNotify('success', `Revoked team access to ${repo.name}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to revoke repository access');
    }
  }

  // Settings mutations
  function formatPolicyJSON() {
    if (policyValidationError) return;
    try {
      const parsed = JSON.parse(settingsPolicyJSON.trim() || '{}');
      settingsPolicyJSON = JSON.stringify(parsed, null, 2);
    } catch {
      // ignore
    }
  }

  async function handleSaveOrgSettings(e: SubmitEvent) {
    e.preventDefault();
    if (policyValidationError) {
      onNotify('error', `Invalid policy_json: ${policyValidationError}`);
      return;
    }
    savingSettings = true;
    try {
      await api.updateOrg(orgSlug, {
        display_name: settingsDisplayName.trim() || orgSlug,
        description: settingsDescription.trim(),
        policy_json: settingsPolicyJSON.trim() || '{}'
      });
      await Promise.all([loadOrgWorkspace(orgSlug), onOrgsChanged()]);
      onNotify('success', 'Organization settings saved');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to save organization settings');
    } finally {
      savingSettings = false;
    }
  }

  async function handleDeleteOrg(e: SubmitEvent) {
    e.preventDefault();
    if (deleteConfirmSlug.trim() !== orgSlug) return;
    deletingOrg = true;
    try {
      await api.deleteOrg(orgSlug);
      await onOrgsChanged();
      onNotify('success', `Organization @${orgSlug} deleted`);
      onNavigate('/orgs');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete organization');
    } finally {
      deletingOrg = false;
    }
  }

  const tabs = $derived<Array<{ id: OrgTab; label: string; icon: IconName; count?: number }>>([
    { id: 'repos', label: 'Repositories', icon: 'repo', count: org?.repo_count ?? orgRepos.length },
    { id: 'people', label: 'People', icon: 'people', count: org?.member_count ?? members.length },
    { id: 'teams', label: 'Teams', icon: 'team', count: org?.team_count ?? teams.length },
    { id: 'settings', label: 'Settings', icon: 'sliders' }
  ]);
</script>

<div class="gh-page space-y-4" data-testid="org-detail-page">
  {#if !currentUser}
    <div class="gh-empty">
      <Icons name="org" size={26} class="mx-auto text-gh-muted" />
      <h2 class="mt-2 text-sm font-semibold text-gh-fg">Sign in to view @{orgSlug}</h2>
      <p class="mt-1 text-xs text-gh-muted">Organization access requires an authenticated human account.</p>
    </div>
  {:else if loadError && !org}
    <div class="gh-empty">
      <Icons name="alert" size={26} class="mx-auto text-gh-danger" />
      <h2 class="mt-2 text-sm font-semibold text-gh-fg">Unable to load @{orgSlug}</h2>
      <p class="mt-1 text-xs text-gh-danger">{loadError}</p>
      <div class="mt-4">
        <button type="button" onclick={() => onNavigate('/orgs')} class="gh-btn">
          Back to Organizations
        </button>
      </div>
    </div>
  {:else}
    <!-- Org Header -->
    <header class="flex flex-wrap items-start justify-between gap-4">
      <div class="flex min-w-0 items-start gap-3.5">
        <span class="gh-avatar gh-avatar-lg gh-avatar-org">
          {(org?.display_name || orgSlug).slice(0, 2)}
        </span>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <h1 class="text-xl font-semibold text-gh-fg">{org?.display_name || orgSlug}</h1>
            <span class="font-mono text-xs text-gh-muted">@{orgSlug}</span>
            {#if org?.my_role}
              <span class="gh-label border {statusBadgeClasses(org.my_role)}">{org.my_role}</span>
            {:else if currentUser.role === 'admin'}
              <span class="gh-label border {statusBadgeClasses('admin')}">global admin</span>
            {/if}
          </div>
          {#if org?.description}
            <p class="mt-1 max-w-2xl text-xs leading-relaxed text-gh-muted">{org.description}</p>
          {/if}
          <div class="mt-2 flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
            <span class="inline-flex items-center gap-1">
              <Icons name="repo" size={12} />
              <strong class="text-gh-fg">{org?.repo_count ?? orgRepos.length}</strong> repositories
            </span>
            <span class="inline-flex items-center gap-1">
              <Icons name="people" size={12} />
              <strong class="text-gh-fg">{org?.member_count ?? members.length}</strong> people
            </span>
            <span class="inline-flex items-center gap-1">
              <Icons name="team" size={12} />
              <strong class="text-gh-fg">{org?.team_count ?? teams.length}</strong> teams
            </span>
          </div>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        {#if canManageOrg}
          <button
            type="button"
            onclick={() => onOpenNewRepo(orgSlug)}
            class="gh-btn-primary"
            data-testid="org-new-repo-btn"
          >
            <Icons name="plus" size={14} />
            <span>New Repository in Org</span>
          </button>
        {/if}
        <button
          type="button"
          onclick={() => void loadOrgWorkspace(orgSlug)}
          class="gh-btn"
        >
          <Icons name="sync" size={13} />
          <span>Refresh</span>
        </button>
      </div>
    </header>

    <!-- Tabs -->
    <nav class="gh-tab-bar" aria-label="Organization workspace tabs">
      {#each tabs as t (t.id)}
        <button
          type="button"
          onclick={() =>
            onNavigate(
              t.id === 'repos'
                ? `/orgs/${encodeURIComponent(orgSlug)}`
                : `/orgs/${encodeURIComponent(orgSlug)}/${t.id}`
            )}
          class="gh-tab-item {activeTab === t.id ? 'active' : ''}"
          data-testid="org-tab-{t.id}"
        >
          <Icons name={t.icon} size={14} />
          <span>{t.label}</span>
          {#if t.count !== undefined}
            <span class="gh-counter">{t.count}</span>
          {/if}
        </button>
      {/each}
    </nav>

    {#if loading && !org}
      <div class="gh-card p-10 text-center text-xs text-gh-muted">Loading organization…</div>
    {:else if activeTab === 'repos'}
      <!-- TAB 1: REPOSITORIES -->
      <div class="space-y-3" data-testid="org-repos-tab">
        <form onsubmit={loadFilteredOrgRepos} class="gh-card flex flex-wrap items-center gap-2 p-3">
          <input
            type="search"
            bind:value={repoQ}
            aria-label="Filter organization repositories"
            placeholder="Find a repository in @{orgSlug}…"
            class="gh-input min-w-[200px] flex-1"
          />
          <select bind:value={repoVis} onchange={loadFilteredOrgRepos} aria-label="Visibility" class="gh-input">
            <option value="">All visibility</option>
            <option value="public">Public</option>
            <option value="internal">Internal</option>
            <option value="private">Private</option>
          </select>
          <select bind:value={repoArchived} onchange={loadFilteredOrgRepos} aria-label="Archive status" class="gh-input">
            <option value="">All status</option>
            <option value="false">Active</option>
            <option value="true">Archived</option>
          </select>
          <select bind:value={repoSort} onchange={loadFilteredOrgRepos} aria-label="Sort" class="gh-input">
            <option value="updated">Recently updated</option>
            <option value="name">Name</option>
            <option value="stacks">Most open stacks</option>
          </select>
          <button type="submit" class="gh-btn">Filter</button>
          {#if canManageOrg}
            <button type="button" onclick={() => onOpenNewRepo(orgSlug)} class="gh-btn-primary">
              <Icons name="plus" size={13} />
              <span>New Repository</span>
            </button>
          {/if}
        </form>

        <div class="gh-card">
          {#if reposLoading}
            <div class="p-8 text-center text-xs text-gh-muted">Loading repositories…</div>
          {:else if orgRepos.length === 0}
            <div class="p-8 text-center text-xs text-gh-muted">
              No repositories found in <span class="font-mono">@{orgSlug}</span>.
            </div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each orgRepos as r (r.id)}
                <div class="gh-card-row flex-wrap">
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-2">
                      <Icons name={r.visibility === 'public' ? 'repo' : 'lock'} size={14} class="text-gh-muted" />
                      <button
                        type="button"
                        onclick={() =>
                          onNavigate(`/${encodeURIComponent(r.owner_slug)}/${encodeURIComponent(r.name)}`)}
                        class="font-mono text-sm font-semibold text-gh-accent hover:underline"
                      >
                        {r.name}
                      </button>
                      <span class="gh-pill capitalize">{r.visibility}</span>
                      {#if r.is_archived}
                        <span class="gh-pill gh-pill-attention">Archived</span>
                      {/if}
                      {#if r.tainted_tokens_count > 0}
                        <span class="gh-pill gh-pill-danger">{r.tainted_tokens_count} tainted</span>
                      {/if}
                    </div>
                    {#if r.description}
                      <p class="mt-1 text-xs text-gh-muted">{r.description}</p>
                    {/if}
                    <div class="mt-1.5 flex flex-wrap items-center gap-3 font-mono text-[11px] text-gh-muted">
                      <span class="gh-pill">{r.default_branch || 'main'}</span>
                      <span>{r.open_stacks_count} open stacks</span>
                      <span>{r.pending_intents_count} intents</span>
                      <span>{r.releases_count} releases</span>
                      <span>Updated {formatUTC(r.updated_at)}</span>
                    </div>
                  </div>
                  <div class="flex shrink-0 items-center gap-1.5">
                    <button
                      type="button"
                      onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'code'))}
                      class="gh-btn py-0.5 text-[11px]"
                    >
                      Code
                    </button>
                    <button
                      type="button"
                      onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'stacks'))}
                      class="gh-btn py-0.5 text-[11px]"
                    >
                      Stacks
                    </button>
                    <button
                      type="button"
                      onclick={() => onNavigate(repoTabPath(r.owner_slug, r.name, 'intents'))}
                      class="gh-btn py-0.5 text-[11px]"
                    >
                      Intents
                    </button>
                  </div>
                </div>
              {/each}
            </div>
          {/if}
        </div>
      </div>
    {:else if activeTab === 'people'}
      <!-- TAB 2: PEOPLE -->
      <div class="space-y-4" data-testid="org-people-tab">
        {#if canManageOrg}
          <form onsubmit={handleAddMember} class="gh-card p-3.5" data-testid="org-add-member-form">
            <div class="mb-2 text-xs font-semibold text-gh-fg">Add a member to @{orgSlug}</div>
            <div class="flex flex-wrap items-center gap-2">
              <select
                bind:value={addMemberUserId}
                aria-label="Select user to add"
                class="gh-input min-w-[220px] flex-1"
                required
              >
                <option value="">Choose a user…</option>
                {#each nonMemberUsers as u (u.id)}
                  <option value={u.id}>{u.display_name || u.username} (@{u.username})</option>
                {/each}
              </select>
              <select bind:value={addMemberRole} aria-label="Organization role" class="gh-input">
                <option value="member">Member</option>
                <option value="maintainer">Maintainer</option>
                {#if isOrgOwner}
                  <option value="owner">Owner</option>
                {/if}
              </select>
              <button
                type="submit"
                disabled={addingMember || !addMemberUserId}
                class="gh-btn-primary"
              >
                <Icons name="plus" size={13} />
                <span>{addingMember ? 'Adding…' : 'Add Member'}</span>
              </button>
            </div>
          </form>
        {/if}

        <div class="gh-card">
          <div class="gh-card-header flex-wrap">
            <span>Organization Members ({filteredMembers.length})</span>
            <input
              type="search"
              bind:value={memberSearch}
              aria-label="Filter organization members"
              placeholder="Filter members…"
              class="gh-input w-56"
            />
          </div>

          {#if filteredMembers.length === 0}
            <div class="p-8 text-center text-xs text-gh-muted">No matching members found.</div>
          {:else}
            <div class="divide-y divide-gh-border-muted">
              {#each filteredMembers as m (m.user_id)}
                {@const u = userById.get(m.user_id)}
                {@const isSelf = currentUser?.id === m.user_id}
                <div class="gh-card-row items-center">
                  <div class="flex min-w-0 items-center gap-3">
                    <span class="gh-avatar">
                      {(u?.display_name || u?.username || m.user_id).slice(0, 2)}
                    </span>
                    <div class="min-w-0">
                      <div class="flex flex-wrap items-center gap-1.5">
                        {#if u}
                          <button
                            type="button"
                            onclick={() => onNavigate(`/people/${encodeURIComponent(u.username)}`)}
                            class="text-sm font-semibold text-gh-accent hover:underline"
                          >
                            {u.display_name || u.username}
                          </button>
                          <span class="font-mono text-xs text-gh-muted">@{u.username}</span>
                        {:else}
                          <span class="font-mono text-xs font-semibold text-gh-fg">{m.user_id}</span>
                        {/if}
                        {#if isSelf}
                          <span class="gh-pill">you</span>
                        {/if}
                      </div>
                      <div class="font-mono text-[11px] text-gh-muted">
                        Joined {formatUTC(m.created_at)}
                      </div>
                    </div>
                  </div>

                  <div class="flex shrink-0 items-center gap-2">
                    {#if canManageOrg && (isOrgOwner || m.role !== 'owner')}
                      <select
                        value={m.role}
                        disabled={busyMemberId === m.user_id}
                        aria-label="Change role for {u?.username || m.user_id}"
                        onchange={(e) =>
                          void handleUpdateMemberRole(
                            m.user_id,
                            (e.currentTarget as HTMLSelectElement).value as OrgRole
                          )}
                        class="gh-input"
                      >
                        <option value="member">member</option>
                        <option value="maintainer">maintainer</option>
                        {#if isOrgOwner}
                          <option value="owner">owner</option>
                        {/if}
                      </select>
                    {:else}
                      <span class="gh-label border {statusBadgeClasses(m.role)}">{m.role}</span>
                    {/if}

                    {#if canManageOrg || isSelf}
                      <button
                        type="button"
                        disabled={busyMemberId === m.user_id}
                        onclick={() => void handleRemoveMember(m.user_id)}
                        class="gh-btn-danger py-1 text-[11px]"
                      >
                        {isSelf ? 'Leave' : 'Remove'}
                      </button>
                    {/if}
                  </div>
                </div>
              {/each}
            </div>
          {/if}
        </div>
      </div>
    {:else if activeTab === 'teams'}
      <!-- TAB 3: NESTED TEAMS, TEAM MEMBERS & REPO ACCESS -->
      <div class="gh-grid-2-left" data-testid="org-teams-tab">
        <!-- Left Column: Nested Team Tree & Create Team -->
        <aside class="space-y-3">
          <div class="gh-card">
            <div class="gh-card-header">
              <span class="flex items-center gap-1.5">
                <Icons name="team" size={14} class="text-gh-muted" />
                <span>Teams</span>
                <span class="gh-counter">{teams.length}</span>
              </span>
              {#if canManageOrg}
                <button
                  type="button"
                  onclick={() => (createTeamOpen = !createTeamOpen)}
                  class="gh-btn-primary py-0.5 text-[11px]"
                  data-testid="org-create-team-toggle"
                >
                  <Icons name={createTeamOpen ? 'x' : 'plus'} size={12} />
                  <span>{createTeamOpen ? 'Close' : 'New'}</span>
                </button>
              {/if}
            </div>

            {#if createTeamOpen && canManageOrg}
              <form
                onsubmit={handleCreateTeam}
                class="space-y-2.5 border-b border-gh-border bg-gh-subtle p-3"
                data-testid="org-create-team-form"
              >
                <div>
                  <label for="new-team-name" class="mb-1 block text-[11px] font-semibold text-gh-fg">
                    Team name
                  </label>
                  <input
                    id="new-team-name"
                    type="text"
                    bind:value={newTeamName}
                    oninput={() => {
                      if (!newTeamSlug.trim()) {
                        newTeamSlug = newTeamName
                          .toLowerCase()
                          .replace(/[^a-z0-9-_]+/g, '-')
                          .replace(/^-+|-+$/g, '');
                      }
                    }}
                    placeholder="Core Infrastructure"
                    class="gh-input w-full"
                  />
                </div>
                <div>
                  <label for="new-team-slug" class="mb-1 block text-[11px] font-semibold text-gh-fg">
                    Slug <span class="text-gh-danger">*</span>
                  </label>
                  <input
                    id="new-team-slug"
                    type="text"
                    required
                    bind:value={newTeamSlug}
                    placeholder="core-infra"
                    class="gh-input w-full font-mono"
                  />
                </div>
                <div>
                  <label for="new-team-desc" class="mb-1 block text-[11px] font-semibold text-gh-fg">
                    Description
                  </label>
                  <input
                    id="new-team-desc"
                    type="text"
                    bind:value={newTeamDesc}
                    placeholder="Owns control-plane repos"
                    class="gh-input w-full"
                  />
                </div>
                <div>
                  <label for="new-team-parent" class="mb-1 block text-[11px] font-semibold text-gh-fg">
                    Parent team (optional)
                  </label>
                  <select id="new-team-parent" bind:value={newTeamParentId} class="gh-input w-full">
                    <option value="">None (top-level team)</option>
                    {#each nestedTeamRows as row (row.team.team_id)}
                      <option value={row.team.team_id}>
                        {'— '.repeat(row.depth)}{row.team.name || row.team.slug}
                      </option>
                    {/each}
                  </select>
                </div>
                <div class="flex justify-end gap-1.5 pt-1">
                  <button type="button" onclick={() => (createTeamOpen = false)} class="gh-btn py-0.5 text-[11px]">
                    Cancel
                  </button>
                  <button type="submit" disabled={creatingTeam} class="gh-btn-primary py-0.5 text-[11px]">
                    {creatingTeam ? 'Creating…' : 'Create team'}
                  </button>
                </div>
              </form>
            {/if}

            {#if nestedTeamRows.length === 0}
              <div class="p-4 text-center text-xs text-gh-muted">No teams in @{orgSlug} yet.</div>
            {:else}
              <div class="divide-y divide-gh-border-muted">
                {#each nestedTeamRows as row (row.team.team_id)}
                  {@const active = selectedTeamId === row.team.team_id}
                  <button
                    type="button"
                    onclick={() => (selectedTeamId = row.team.team_id)}
                    class="team-tree-item {active ? 'active' : ''}"
                    style="padding-left: {12 + row.depth * 18}px;"
                    data-testid="team-tree-item-{row.team.slug}"
                  >
                    <span class="flex min-w-0 items-center gap-1.5">
                      {#if row.depth > 0}
                        <span class="font-mono text-gh-muted">└</span>
                      {/if}
                      <Icons name="team" size={13} class={active ? 'text-gh-accent' : 'text-gh-muted'} />
                      <span class="truncate font-medium text-gh-fg">{row.team.name || row.team.slug}</span>
                    </span>
                    <span class="shrink-0 font-mono text-[10px] text-gh-muted">@{row.team.slug}</span>
                  </button>
                {/each}
              </div>
            {/if}
          </div>
        </aside>

        <!-- Right Column: Selected Team Details (Edit, Members, Repo Access) -->
        <section class="min-w-0 space-y-4">
          {#if !selectedTeam}
            <div class="gh-empty">
              <Icons name="team" size={24} class="mx-auto text-gh-muted" />
              <h2 class="mt-2 text-sm font-semibold text-gh-fg">Select or create a team</h2>
              <p class="mt-1 text-xs text-gh-muted">
                Organize members into nested teams and grant repository-level permissions.
              </p>
            </div>
          {:else}
            {@const parentTeam = selectedTeam.parent_team_id
              ? teams.find((t) => t.team_id === selectedTeam.parent_team_id)
              : null}
            <div class="gh-card">
              <div class="gh-card-header flex-wrap">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="text-sm font-semibold text-gh-fg">{selectedTeam.name || selectedTeam.slug}</span>
                    <span class="font-mono text-xs text-gh-muted">@{orgSlug}/{selectedTeam.slug}</span>
                    {#if parentTeam}
                      <span class="gh-pill">child of {parentTeam.name || parentTeam.slug}</span>
                    {/if}
                  </div>
                  {#if selectedTeam.description}
                    <p class="mt-0.5 text-xs font-normal text-gh-muted">{selectedTeam.description}</p>
                  {/if}
                </div>

                <div class="flex items-center gap-1.5">
                  {#if canManageSelectedTeam}
                    <button
                      type="button"
                      onclick={() => (editTeamOpen = !editTeamOpen)}
                      class="gh-btn py-1 text-[11px]"
                    >
                      <Icons name="edit" size={12} />
                      <span>{editTeamOpen ? 'Cancel Edit' : 'Edit Team'}</span>
                    </button>
                  {/if}
                  {#if canManageOrg}
                    <button
                      type="button"
                      onclick={() => (confirmDeleteTeam = !confirmDeleteTeam)}
                      class="gh-btn-danger py-1 text-[11px]"
                    >
                      <Icons name="trash" size={12} />
                      <span>Delete</span>
                    </button>
                  {/if}
                </div>
              </div>

              {#if editTeamOpen && canManageSelectedTeam}
                <form onsubmit={handleSaveTeamEdit} class="space-y-3 border-b border-gh-border bg-gh-subtle p-4">
                  <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div>
                      <label for="edit-team-name" class="mb-1 block text-xs font-semibold text-gh-fg">
                        Team name
                      </label>
                      <input id="edit-team-name" type="text" required bind:value={editTeamName} class="gh-input w-full" />
                    </div>
                    <div>
                      <label for="edit-team-parent" class="mb-1 block text-xs font-semibold text-gh-fg">
                        Parent team
                      </label>
                      <select id="edit-team-parent" bind:value={editTeamParentId} class="gh-input w-full">
                        <option value="">None (top-level)</option>
                        {#each teams.filter((t) => t.team_id !== selectedTeam.team_id) as candidate (candidate.team_id)}
                          <option value={candidate.team_id}>{candidate.name || candidate.slug}</option>
                        {/each}
                      </select>
                    </div>
                  </div>
                  <div>
                    <label for="edit-team-desc" class="mb-1 block text-xs font-semibold text-gh-fg">
                      Description
                    </label>
                    <input id="edit-team-desc" type="text" bind:value={editTeamDesc} class="gh-input w-full" />
                  </div>
                  <div class="flex justify-end gap-2">
                    <button type="button" onclick={() => (editTeamOpen = false)} class="gh-btn">Cancel</button>
                    <button type="submit" disabled={savingTeam} class="gh-btn-primary">
                      {savingTeam ? 'Saving…' : 'Save changes'}
                    </button>
                  </div>
                </form>
              {/if}

              {#if confirmDeleteTeam && canManageOrg}
                <div class="flex flex-wrap items-center justify-between gap-2 border-b border-gh-danger-border bg-gh-danger-subtle px-4 py-3 text-xs text-gh-danger">
                  <span>
                    Permanently delete team <strong class="font-mono">@{orgSlug}/{selectedTeam.slug}</strong> and its repository grants?
                  </span>
                  <div class="flex items-center gap-2">
                    <button type="button" onclick={() => (confirmDeleteTeam = false)} class="gh-btn">Cancel</button>
                    <button
                      type="button"
                      disabled={deletingTeam}
                      onclick={() => void handleDeleteTeam()}
                      class="gh-btn-danger-solid"
                    >
                      {deletingTeam ? 'Deleting…' : 'Confirm Delete Team'}
                    </button>
                  </div>
                </div>
              {/if}

              <!-- Team Members Sub-section -->
              <div class="border-b border-gh-border p-4">
                <div class="mb-2.5 flex items-center justify-between">
                  <h3 class="text-xs font-semibold text-gh-fg">
                    Team Members ({teamMembers.length})
                  </h3>
                </div>

                {#if canManageSelectedTeam}
                  <form onsubmit={handleAddTeamMember} class="mb-3 flex flex-wrap items-center gap-2">
                    <select
                      bind:value={addTeamMemberUserId}
                      aria-label="Add user to team"
                      class="gh-input min-w-[200px] flex-1"
                    >
                      <option value="">Add member to {selectedTeam.name || selectedTeam.slug}…</option>
                      {#each availableTeamMemberCandidates as u (u.id)}
                        <option value={u.id}>{u.display_name || u.username} (@{u.username})</option>
                      {/each}
                    </select>
                    <select bind:value={addTeamMemberRole} aria-label="Team member role" class="gh-input">
                      <option value="member">member</option>
                      <option value="maintainer">maintainer</option>
                    </select>
                    <button
                      type="submit"
                      disabled={addingTeamMember || !addTeamMemberUserId}
                      class="gh-btn-primary"
                    >
                      <Icons name="plus" size={12} />
                      <span>Add</span>
                    </button>
                  </form>
                {/if}

                {#if teamMembersLoading}
                  <div class="py-4 text-xs text-gh-muted">Loading team members…</div>
                {:else if teamMembers.length === 0}
                  <div class="rounded-md border border-gh-border-muted bg-gh-subtle p-4 text-center text-xs text-gh-muted">
                    No members in this team yet.
                  </div>
                {:else}
                  <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
                    {#each teamMembers as tm (tm.user_id)}
                      {@const u = userById.get(tm.user_id)}
                      <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                        <div class="flex min-w-0 items-center gap-2.5">
                          <span class="gh-avatar gh-avatar-sm">
                            {(u?.display_name || u?.username || tm.user_id).slice(0, 2)}
                          </span>
                          {#if u}
                            <button
                              type="button"
                              onclick={() => onNavigate(`/people/${encodeURIComponent(u.username)}`)}
                              class="font-semibold text-gh-accent hover:underline"
                            >
                              {u.display_name || u.username}
                            </button>
                            <span class="font-mono text-[11px] text-gh-muted">@{u.username}</span>
                          {:else}
                            <span class="font-mono text-gh-fg">{tm.user_id}</span>
                          {/if}
                        </div>

                        <div class="flex items-center gap-2">
                          {#if canManageSelectedTeam}
                            <select
                              value={tm.role}
                              aria-label="Team role"
                              onchange={(e) =>
                                void handleUpdateTeamMemberRole(
                                  tm.user_id,
                                  (e.currentTarget as HTMLSelectElement).value as TeamRole
                                )}
                              class="gh-input py-0.5 text-[11px]"
                            >
                              <option value="member">member</option>
                              <option value="maintainer">maintainer</option>
                            </select>
                            <button
                              type="button"
                              onclick={() => void handleRemoveTeamMember(tm.user_id)}
                              class="gh-btn-danger py-0.5 text-[11px]"
                            >
                              Remove
                            </button>
                          {:else}
                            <span class="gh-pill">{tm.role}</span>
                          {/if}
                        </div>
                      </div>
                    {/each}
                  </div>
                {/if}
              </div>

              <!-- Team Repository Access Sub-section -->
              <div class="p-4">
                <div class="mb-2.5 flex items-center justify-between">
                  <h3 class="text-xs font-semibold text-gh-fg">
                    Repository Access ({grantedReposForTeam.length})
                  </h3>
                </div>

                {#if canManageOrg && ungrantedOrgRepos.length > 0}
                  <form onsubmit={handleGrantTeamRepo} class="mb-3 flex flex-wrap items-center gap-2">
                    <select
                      bind:value={grantRepoId}
                      aria-label="Select repository to grant team access"
                      class="gh-input min-w-[200px] flex-1"
                    >
                      <option value="">Grant repository access…</option>
                      {#each ungrantedOrgRepos as r (r.id)}
                        <option value={r.id}>{r.owner_slug}/{r.name} ({r.visibility})</option>
                      {/each}
                    </select>
                    <select bind:value={grantRepoPerm} aria-label="Repository permission" class="gh-input">
                      <option value="read">read</option>
                      <option value="triage">triage</option>
                      <option value="write">write</option>
                      <option value="maintain">maintain</option>
                      <option value="admin">admin</option>
                    </select>
                    <button
                      type="submit"
                      disabled={grantingRepo || !grantRepoId}
                      class="gh-btn-primary"
                    >
                      <Icons name="plus" size={12} />
                      <span>Grant</span>
                    </button>
                  </form>
                {/if}

                {#if teamReposLoading}
                  <div class="py-4 text-xs text-gh-muted">Loading repository permissions…</div>
                {:else if grantedReposForTeam.length === 0}
                  <div class="rounded-md border border-gh-border-muted bg-gh-subtle p-4 text-center text-xs text-gh-muted">
                    This team does not have explicit access to any organization repositories yet.
                  </div>
                {:else}
                  <div class="divide-y divide-gh-border-muted rounded-md border border-gh-border">
                    {#each grantedReposForTeam as item (item.repo.id)}
                      <div class="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                        <div class="flex min-w-0 items-center gap-2">
                          <Icons name="repo" size={13} class="text-gh-muted" />
                          <button
                            type="button"
                            onclick={() =>
                              onNavigate(
                                `/${encodeURIComponent(item.repo.owner_slug)}/${encodeURIComponent(item.repo.name)}`
                              )}
                            class="font-mono font-semibold text-gh-accent hover:underline"
                          >
                            {item.repo.owner_slug}/{item.repo.name}
                          </button>
                          <span class="gh-pill">{item.repo.visibility}</span>
                        </div>
                        <div class="flex items-center gap-2">
                          {#if canManageOrg}
                            <select
                              value={item.access.permission}
                              aria-label="Repository permission for {item.repo.name}"
                              onchange={(e) =>
                                void handleUpdateTeamRepoPerm(
                                  item.repo,
                                  (e.currentTarget as HTMLSelectElement).value as RepoPermission
                                )}
                              class="gh-input py-0.5 text-[11px]"
                            >
                              <option value="read">read</option>
                              <option value="triage">triage</option>
                              <option value="write">write</option>
                              <option value="maintain">maintain</option>
                              <option value="admin">admin</option>
                            </select>
                            <button
                              type="button"
                              onclick={() => void handleRevokeTeamRepo(item.repo)}
                              class="gh-btn-danger py-0.5 text-[11px]"
                            >
                              Revoke
                            </button>
                          {:else}
                            <span class="gh-pill gh-pill-accent">{item.access.permission}</span>
                          {/if}
                        </div>
                      </div>
                    {/each}
                  </div>
                {/if}
              </div>
            </div>
          {/if}
        </section>
      </div>
    {:else if activeTab === 'settings'}
      <!-- TAB 4: ORGANIZATION SETTINGS & DANGER ZONE -->
      <div class="space-y-4" data-testid="org-settings-tab">
        <section class="gh-card">
          <div class="gh-card-header">
            <span class="flex items-center gap-1.5">
              <Icons name="sliders" size={14} class="text-gh-muted" />
              <span>Organization Profile & Governance Policy</span>
            </span>
          </div>
          <form onsubmit={handleSaveOrgSettings} class="gh-card-body space-y-4">
            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div>
                <label for="org-settings-name" class="mb-1 block text-xs font-semibold text-gh-fg">
                  Display name
                </label>
                <input
                  id="org-settings-name"
                  type="text"
                  required
                  disabled={!canManageOrg}
                  bind:value={settingsDisplayName}
                  class="gh-input w-full"
                />
              </div>
              <div>
                <label for="org-settings-slug" class="mb-1 block text-xs font-semibold text-gh-fg">
                  Organization slug
                </label>
                <input
                  id="org-settings-slug"
                  type="text"
                  disabled
                  value={orgSlug}
                  class="gh-input w-full font-mono opacity-75"
                />
              </div>
            </div>

            <div>
              <label for="org-settings-desc" class="mb-1 block text-xs font-semibold text-gh-fg">
                Description
              </label>
              <input
                id="org-settings-desc"
                type="text"
                disabled={!canManageOrg}
                bind:value={settingsDescription}
                placeholder="Describe this organization's mission and repositories…"
                class="gh-input w-full"
              />
            </div>

            <div>
              <div class="mb-1 flex items-center justify-between">
                <label for="org-settings-policy" class="text-xs font-semibold text-gh-fg">
                  Default Governance Policy JSON (<code class="font-mono text-[11px]">policy_json</code>)
                </label>
                {#if canManageOrg}
                  <button
                    type="button"
                    disabled={Boolean(policyValidationError)}
                    onclick={formatPolicyJSON}
                    class="gh-btn-ghost py-0.5 text-[11px]"
                  >
                    Format JSON
                  </button>
                {/if}
              </div>
              <textarea
                id="org-settings-policy"
                rows={8}
                disabled={!canManageOrg}
                bind:value={settingsPolicyJSON}
                spellcheck="false"
                class="gh-input w-full font-mono text-xs"
              ></textarea>
              {#if policyValidationError}
                <p class="mt-1 text-xs text-gh-danger">JSON error: {policyValidationError}</p>
              {:else}
                <p class="mt-1 text-[11px] text-gh-success">Valid JSON object.</p>
              {/if}
            </div>

            {#if canManageOrg}
              <div class="flex justify-end">
                <button
                  type="submit"
                  disabled={savingSettings || Boolean(policyValidationError)}
                  class="gh-btn-primary"
                >
                  <Icons name="check" size={13} />
                  <span>{savingSettings ? 'Saving…' : 'Save Organization Settings'}</span>
                </button>
              </div>
            {:else}
              <p class="text-xs text-gh-muted">
                Read-only view. Organization owner or maintainer permissions are required to update settings.
              </p>
            {/if}
          </form>
        </section>

        {#if isOrgOwner}
          <section class="rounded-md border border-gh-danger-border bg-gh-canvas overflow-hidden">
            <div class="border-b border-gh-danger-border bg-gh-danger-subtle px-4 py-2.5 text-xs font-semibold text-gh-danger">
              Danger Zone
            </div>
            <form onsubmit={handleDeleteOrg} class="space-y-3 p-4">
              <div class="text-xs text-gh-fg">
                <p class="font-semibold">Delete this organization</p>
                <p class="mt-0.5 text-gh-muted">
                  Deleting <strong class="font-mono text-gh-fg">@{orgSlug}</strong> removes all team definitions and memberships permanently. Type <code class="font-mono text-gh-danger">{orgSlug}</code> below to confirm.
                </p>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <input
                  type="text"
                  bind:value={deleteConfirmSlug}
                  aria-label="Type organization slug to confirm deletion"
                  placeholder={orgSlug}
                  class="gh-input w-60 font-mono"
                />
                <button
                  type="submit"
                  disabled={deletingOrg || deleteConfirmSlug.trim() !== orgSlug}
                  class="gh-btn-danger-solid"
                >
                  <Icons name="trash" size={13} />
                  <span>{deletingOrg ? 'Deleting…' : 'Delete Organization'}</span>
                </button>
              </div>
            </form>
          </section>
        {/if}
      </div>
    {/if}
  {/if}
</div>

<style>
  .team-tree-item {
    display: flex;
    width: 100%;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding-top: 8px;
    padding-bottom: 8px;
    padding-right: 12px;
    font-size: 12px;
    border-left: 2px solid transparent;
    transition: background-color 100ms ease-out;
  }

  .team-tree-item:hover {
    background-color: var(--canvas-subtle);
  }

  .team-tree-item.active {
    background-color: var(--accent-subtle);
    border-left-color: var(--accent-emphasis);
  }
</style>
