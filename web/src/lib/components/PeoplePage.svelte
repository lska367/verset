<script lang="ts">
  import type { User, UserRole, UserSummary } from '../types';
  import * as api from '../api';
  import { buildPath } from '../router';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons from './Icons.svelte';

  interface Props {
    currentUser: User | null;
    initialQuery: string;
    initialRole: string;
    initialStatus: string;
    sseTick: number;
    onNavigate: (path: string, replace?: boolean) => void;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    currentUser,
    initialQuery,
    initialRole,
    initialStatus,
    sseTick,
    onNavigate,
    onNotify
  }: Props = $props();

  let q = $state('');
  let role = $state('');
  let status = $state('');
  let users = $state<UserSummary[]>([]);
  let loading = $state(false);
  let loadSeq = 0;

  // Admin: Create User modal
  let createOpen = $state(false);
  let newUsername = $state('');
  let newDisplayName = $state('');
  let newEmail = $state('');
  let newRole = $state<UserRole>('member');
  let newPassword = $state('');
  let creating = $state(false);
  let createError = $state<string | null>(null);

  // Admin: Edit User modal
  let editTarget = $state<UserSummary | null>(null);
  let editDisplayName = $state('');
  let editEmail = $state('');
  let editRole = $state<UserRole>('member');
  let editStatus = $state<'active' | 'disabled'>('active');
  let savingEdit = $state(false);
  let editError = $state<string | null>(null);

  // Admin: Reset Password modal
  let pwTarget = $state<UserSummary | null>(null);
  let resetPasswordVal = $state('');
  let resetPasswordConfirm = $state('');
  let savingPw = $state(false);
  let pwError = $state<string | null>(null);

  // Admin: Delete User confirm modal
  let deleteTarget = $state<UserSummary | null>(null);
  let deleting = $state(false);

  const isAdmin = $derived(currentUser?.role === 'admin');
  const hasFilters = $derived(Boolean(q.trim() || role || status));
  const showEmailColumn = $derived(
    isAdmin || users.some((u) => Boolean(u.email && u.email.trim()))
  );

  $effect(() => {
    q = initialQuery;
    role = initialRole;
    status = initialStatus;
  });

  async function loadPeople(params?: { q: string; role: string; status: string }) {
    if (!currentUser) {
      users = [];
      return;
    }
    const p = params ?? { q, role, status };
    const seq = ++loadSeq;
    loading = true;
    try {
      const res = await api.listUsers({
        q: p.q.trim() || undefined,
        role: p.role || undefined,
        status: p.status || undefined,
        limit: 100
      });
      if (seq === loadSeq) {
        users = res;
      }
    } catch (err) {
      if (seq === loadSeq) {
        onNotify('error', err instanceof Error ? err.message : 'Failed to load people');
      }
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    const _uid = currentUser?.id;
    const _tick = sseTick;
    const nextParams = { q: initialQuery, role: initialRole, status: initialStatus };
    void _uid;
    void _tick;
    if (!currentUser) {
      users = [];
      return;
    }
    void loadPeople(nextParams);
  });

  function applyFilters(e?: Event) {
    e?.preventDefault();
    const trimmed = q.trim();
    onNavigate(buildPath({ kind: 'people', q: trimmed, role, status }), true);
    void loadPeople({ q: trimmed, role, status });
  }

  function clearFilters() {
    q = '';
    role = '';
    status = '';
    onNavigate('/people', true);
    void loadPeople({ q: '', role: '', status: '' });
  }

  function openCreateModal() {
    newUsername = '';
    newDisplayName = '';
    newEmail = '';
    newRole = 'member';
    newPassword = '';
    createError = null;
    createOpen = true;
  }

  async function handleCreateUser(e: SubmitEvent) {
    e.preventDefault();
    const uname = newUsername.trim();
    const mail = newEmail.trim();
    if (!uname || !mail) {
      createError = 'Username and email are required.';
      return;
    }
    creating = true;
    createError = null;
    try {
      const created = await api.createUser({
        username: uname,
        display_name: newDisplayName.trim() || uname,
        email: mail,
        role: newRole,
        password: newPassword || undefined,
        is_active: true
      });
      createOpen = false;
      await loadPeople();
      onNotify('success', `User @${created.username} created`);
    } catch (err) {
      createError = err instanceof Error ? err.message : 'Failed to create user';
    } finally {
      creating = false;
    }
  }

  function openEditModal(u: UserSummary) {
    editTarget = u;
    editDisplayName = u.display_name || u.username;
    editEmail = u.email || '';
    editRole = u.role;
    editStatus = u.is_active ? 'active' : 'disabled';
    editError = null;
  }

  async function handleSaveEdit(e: SubmitEvent) {
    e.preventDefault();
    if (!editTarget) return;
    savingEdit = true;
    editError = null;
    try {
      const payload: {
        display_name?: string;
        email?: string;
        role?: UserRole;
        is_active?: boolean;
        status?: 'active' | 'disabled';
      } = {
        display_name: editDisplayName.trim() || editTarget.username,
        role: editRole,
        is_active: editStatus === 'active',
        status: editStatus
      };
      if (editEmail.trim()) {
        payload.email = editEmail.trim();
      }
      await api.updateUser(editTarget.id, payload);
      const uname = editTarget.username;
      editTarget = null;
      await loadPeople();
      onNotify('success', `Updated @${uname}`);
    } catch (err) {
      editError = err instanceof Error ? err.message : 'Failed to update user';
    } finally {
      savingEdit = false;
    }
  }

  function openResetPasswordModal(u: UserSummary) {
    pwTarget = u;
    resetPasswordVal = '';
    resetPasswordConfirm = '';
    pwError = null;
  }

  async function handleResetPassword(e: SubmitEvent) {
    e.preventDefault();
    if (!pwTarget) return;
    if (!resetPasswordVal || resetPasswordVal.length < 6) {
      pwError = 'New password must be at least 6 characters.';
      return;
    }
    if (resetPasswordVal !== resetPasswordConfirm) {
      pwError = 'Passwords do not match.';
      return;
    }
    savingPw = true;
    pwError = null;
    try {
      await api.setUserPassword(pwTarget.id, { new_password: resetPasswordVal });
      const uname = pwTarget.username;
      pwTarget = null;
      onNotify('success', `Password updated for @${uname}`);
    } catch (err) {
      pwError = err instanceof Error ? err.message : 'Failed to reset password';
    } finally {
      savingPw = false;
    }
  }

  async function handleConfirmDeleteUser() {
    if (!deleteTarget) return;
    deleting = true;
    const uname = deleteTarget.username;
    try {
      await api.deleteUser(deleteTarget.id);
      deleteTarget = null;
      await loadPeople();
      onNotify('success', `Deleted user @${uname}`);
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete user');
    } finally {
      deleting = false;
    }
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      if (createOpen) createOpen = false;
      else if (editTarget) editTarget = null;
      else if (pwTarget) pwTarget = null;
      else if (deleteTarget) deleteTarget = null;
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<div class="gh-page space-y-4" data-testid="people-page">
  <!-- Header -->
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div>
      <div class="flex items-center gap-2">
        <h1 class="text-lg font-semibold text-gh-fg">People</h1>
        <span class="gh-counter">{users.length}</span>
      </div>
      <p class="mt-0.5 text-xs text-gh-muted">
        Directory of human operators, reviewers, and global administrators.
      </p>
    </div>

    <div class="flex items-center gap-2">
      <button type="button" onclick={() => void loadPeople()} class="gh-btn">
        <Icons name="sync" size={13} />
        <span>Refresh</span>
      </button>
      {#if isAdmin}
        <button
          type="button"
          onclick={openCreateModal}
          class="gh-btn-primary"
          data-testid="people-new-user-btn"
        >
          <Icons name="plus" size={14} />
          <span>New User</span>
        </button>
      {/if}
    </div>
  </div>

  <!-- Filter Bar -->
  <form onsubmit={applyFilters} class="gh-card flex flex-wrap items-center gap-2 p-3" data-testid="people-filter-form">
    <input
      type="search"
      bind:value={q}
      aria-label="Filter people by username or name"
      placeholder="Filter people by username or name…"
      class="gh-input min-w-[220px] flex-1"
      data-testid="people-search-input"
    />
    <select bind:value={role} onchange={applyFilters} aria-label="Filter by role" class="gh-input">
      <option value="">Role: All</option>
      <option value="admin">Admin</option>
      <option value="member">Member</option>
      <option value="viewer">Viewer</option>
    </select>
    <select bind:value={status} onchange={applyFilters} aria-label="Filter by status" class="gh-input">
      <option value="">Status: All</option>
      <option value="active">Active</option>
      <option value="disabled">Disabled</option>
    </select>
    <button type="submit" class="gh-btn">
      <Icons name="search" size={13} />
      <span>Filter</span>
    </button>
    {#if hasFilters}
      <button type="button" onclick={clearFilters} class="gh-btn-ghost">
        <Icons name="x" size={12} />
        <span>Clear</span>
      </button>
    {/if}
  </form>

  <!-- Directory Table -->
  <div class="gh-card overflow-hidden">
    {#if !currentUser}
      <div class="p-10 text-center text-xs text-gh-muted">Sign in to browse the People directory.</div>
    {:else if loading && users.length === 0}
      <div class="p-10 text-center text-xs text-gh-muted">Loading people…</div>
    {:else if users.length === 0}
      <div class="p-10 text-center text-xs text-gh-muted">
        No matching people found.
      </div>
    {:else}
      <div class="overflow-x-auto">
        <table class="gh-table" data-testid="people-table">
          <thead>
            <tr>
              <th>Person</th>
              {#if showEmailColumn}
                <th>Email</th>
              {/if}
              <th>Role</th>
              <th>Status</th>
              <th>SSH Keys</th>
              <th>Repos</th>
              <th>Orgs</th>
              <th>Joined</th>
              {#if isAdmin}
                <th class="text-right">Admin Actions</th>
              {/if}
            </tr>
          </thead>
          <tbody>
            {#each users as u (u.id)}
              {@const isSelf = currentUser?.id === u.id}
              <tr data-testid="person-row-{u.username}">
                <td>
                  <div class="flex items-center gap-2.5">
                    <span class="gh-avatar">{(u.display_name || u.username).slice(0, 2)}</span>
                    <div class="min-w-0">
                      <div class="flex items-center gap-1.5">
                        <button
                          type="button"
                          onclick={() => onNavigate(`/people/${encodeURIComponent(u.username)}`)}
                          class="truncate text-xs font-semibold text-gh-accent hover:underline"
                        >
                          {u.display_name || u.username}
                        </button>
                        {#if isSelf}
                          <span class="gh-pill">you</span>
                        {/if}
                      </div>
                      <div class="font-mono text-[11px] text-gh-muted">@{u.username}</div>
                    </div>
                  </div>
                </td>
                {#if showEmailColumn}
                  <td class="font-mono text-[11px] text-gh-muted">{u.email || '—'}</td>
                {/if}
                <td>
                  <span class="gh-label border {statusBadgeClasses(u.role)}">{u.role}</span>
                </td>
                <td>
                  <span class="gh-label border {statusBadgeClasses(u.is_active ? 'active' : 'disabled')}">
                    {u.is_active ? 'active' : 'disabled'}
                  </span>
                </td>
                <td class="font-mono text-gh-fg">{u.ssh_key_count}</td>
                <td class="font-mono text-gh-fg">{u.owned_repos_count}</td>
                <td class="font-mono text-gh-fg">{u.org_count}</td>
                <td class="whitespace-nowrap font-mono text-[11px] text-gh-muted">
                  {formatUTC(u.created_at)}
                </td>
                {#if isAdmin}
                  <td class="text-right">
                    <div class="inline-flex items-center justify-end gap-1.5">
                      <button
                        type="button"
                        onclick={() => openEditModal(u)}
                        class="gh-btn py-0.5 text-[11px]"
                        title="Edit role, status, or profile"
                      >
                        <Icons name="edit" size={12} />
                        <span>Edit</span>
                      </button>
                      <button
                        type="button"
                        onclick={() => openResetPasswordModal(u)}
                        class="gh-btn py-0.5 text-[11px]"
                        title="Reset password"
                      >
                        <Icons name="key" size={12} />
                        <span>Password</span>
                      </button>
                      <button
                        type="button"
                        disabled={isSelf}
                        onclick={() => (deleteTarget = u)}
                        class="gh-btn-danger py-0.5 text-[11px]"
                        title={isSelf ? 'Cannot delete your own active account' : 'Delete user'}
                      >
                        <Icons name="trash" size={12} />
                      </button>
                    </div>
                  </td>
                {/if}
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </div>
</div>

<!-- Admin Modal: Create User -->
{#if createOpen && isAdmin}
  <div class="gh-modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="create-user-title">
    <div class="gh-modal" data-testid="create-user-modal">
      <div class="gh-card-header">
        <span id="create-user-title" class="flex items-center gap-1.5">
          <Icons name="user" size={14} class="text-gh-accent" />
          <span>Create New User</span>
        </span>
        <button type="button" onclick={() => (createOpen = false)} aria-label="Close modal" class="gh-btn-ghost py-0.5">
          <Icons name="x" size={13} />
        </button>
      </div>
      <form onsubmit={handleCreateUser} class="gh-card-body space-y-3">
        {#if createError}
          <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-xs text-gh-danger">
            {createError}
          </div>
        {/if}
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="cu-username" class="mb-1 block text-xs font-semibold text-gh-fg">
              Username <span class="text-gh-danger">*</span>
            </label>
            <input id="cu-username" type="text" required bind:value={newUsername} placeholder="alice" class="gh-input w-full font-mono" />
          </div>
          <div>
            <label for="cu-display" class="mb-1 block text-xs font-semibold text-gh-fg">
              Display name
            </label>
            <input id="cu-display" type="text" bind:value={newDisplayName} placeholder="Alice Chen" class="gh-input w-full" />
          </div>
        </div>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="cu-email" class="mb-1 block text-xs font-semibold text-gh-fg">
              Email <span class="text-gh-danger">*</span>
            </label>
            <input id="cu-email" type="email" required bind:value={newEmail} placeholder="alice@example.com" class="gh-input w-full" />
          </div>
          <div>
            <label for="cu-role" class="mb-1 block text-xs font-semibold text-gh-fg">
              Global role
            </label>
            <select id="cu-role" bind:value={newRole} class="gh-input w-full">
              <option value="member">member</option>
              <option value="admin">admin</option>
              <option value="viewer">viewer</option>
            </select>
          </div>
        </div>
        <div>
          <label for="cu-password" class="mb-1 block text-xs font-semibold text-gh-fg">
            Initial password (optional)
          </label>
          <input
            id="cu-password"
            type="password"
            autocomplete="new-password"
            bind:value={newPassword}
            placeholder="Set initial login password…"
            class="gh-input w-full"
          />
        </div>
        <div class="flex justify-end gap-2 pt-2">
          <button type="button" onclick={() => (createOpen = false)} class="gh-btn">Cancel</button>
          <button type="submit" disabled={creating} class="gh-btn-primary">
            <Icons name="plus" size={13} />
            <span>{creating ? 'Creating…' : 'Create User'}</span>
          </button>
        </div>
      </form>
    </div>
  </div>
{/if}

<!-- Admin Modal: Edit User Role / Status -->
{#if editTarget && isAdmin}
  <div class="gh-modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="edit-user-title">
    <div class="gh-modal" data-testid="edit-user-modal">
      <div class="gh-card-header">
        <span id="edit-user-title">Edit @{editTarget.username}</span>
        <button type="button" onclick={() => (editTarget = null)} aria-label="Close modal" class="gh-btn-ghost py-0.5">
          <Icons name="x" size={13} />
        </button>
      </div>
      <form onsubmit={handleSaveEdit} class="gh-card-body space-y-3">
        {#if editError}
          <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-xs text-gh-danger">
            {editError}
          </div>
        {/if}
        <div>
          <label for="eu-display" class="mb-1 block text-xs font-semibold text-gh-fg">Display name</label>
          <input id="eu-display" type="text" required bind:value={editDisplayName} class="gh-input w-full" />
        </div>
        <div>
          <label for="eu-email" class="mb-1 block text-xs font-semibold text-gh-fg">Email</label>
          <input id="eu-email" type="email" bind:value={editEmail} class="gh-input w-full" />
        </div>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label for="eu-role" class="mb-1 block text-xs font-semibold text-gh-fg">Global role</label>
            <select id="eu-role" bind:value={editRole} class="gh-input w-full">
              <option value="admin">admin</option>
              <option value="member">member</option>
              <option value="viewer">viewer</option>
            </select>
          </div>
          <div>
            <label for="eu-status" class="mb-1 block text-xs font-semibold text-gh-fg">Account status</label>
            <select id="eu-status" bind:value={editStatus} class="gh-input w-full">
              <option value="active">active</option>
              <option value="disabled">disabled (revokes sessions)</option>
            </select>
          </div>
        </div>
        <div class="flex justify-end gap-2 pt-2">
          <button type="button" onclick={() => (editTarget = null)} class="gh-btn">Cancel</button>
          <button type="submit" disabled={savingEdit} class="gh-btn-primary">
            {savingEdit ? 'Saving…' : 'Save Changes'}
          </button>
        </div>
      </form>
    </div>
  </div>
{/if}

<!-- Admin Modal: Reset Password -->
{#if pwTarget && isAdmin}
  <div class="gh-modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="reset-pw-title">
    <div class="gh-modal" data-testid="reset-password-modal">
      <div class="gh-card-header">
        <span id="reset-pw-title">Reset Password for @{pwTarget.username}</span>
        <button type="button" onclick={() => (pwTarget = null)} aria-label="Close modal" class="gh-btn-ghost py-0.5">
          <Icons name="x" size={13} />
        </button>
      </div>
      <form onsubmit={handleResetPassword} class="gh-card-body space-y-3">
        {#if pwError}
          <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-xs text-gh-danger">
            {pwError}
          </div>
        {/if}
        <div>
          <label for="rp-new" class="mb-1 block text-xs font-semibold text-gh-fg">New password</label>
          <input id="rp-new" type="password" required autocomplete="new-password" bind:value={resetPasswordVal} class="gh-input w-full" />
        </div>
        <div>
          <label for="rp-confirm" class="mb-1 block text-xs font-semibold text-gh-fg">Confirm new password</label>
          <input id="rp-confirm" type="password" required autocomplete="new-password" bind:value={resetPasswordConfirm} class="gh-input w-full" />
        </div>
        <div class="flex justify-end gap-2 pt-2">
          <button type="button" onclick={() => (pwTarget = null)} class="gh-btn">Cancel</button>
          <button type="submit" disabled={savingPw} class="gh-btn-primary">
            {savingPw ? 'Updating…' : 'Set Password'}
          </button>
        </div>
      </form>
    </div>
  </div>
{/if}

<!-- Admin Modal: Confirm Delete User -->
{#if deleteTarget && isAdmin}
  <div class="gh-modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="delete-user-title">
    <div class="gh-modal" data-testid="delete-user-modal">
      <div class="gh-card-header">
        <span id="delete-user-title" class="text-gh-danger">Delete User @{deleteTarget.username}</span>
        <button type="button" onclick={() => (deleteTarget = null)} aria-label="Close modal" class="gh-btn-ghost py-0.5">
          <Icons name="x" size={13} />
        </button>
      </div>
      <div class="gh-card-body space-y-4">
        <p class="text-xs leading-relaxed text-gh-muted">
          This permanently deletes <strong class="font-mono text-gh-fg">@{deleteTarget.username}</strong> and invalidates all active sessions. This action cannot be undone.
        </p>
        <div class="flex justify-end gap-2">
          <button type="button" onclick={() => (deleteTarget = null)} class="gh-btn">Cancel</button>
          <button
            type="button"
            disabled={deleting}
            onclick={() => void handleConfirmDeleteUser()}
            class="gh-btn-danger-solid"
          >
            <Icons name="trash" size={13} />
            <span>{deleting ? 'Deleting…' : 'Delete User'}</span>
          </button>
        </div>
      </div>
    </div>
  </div>
{/if}
