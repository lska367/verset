<script lang="ts">
  import type {
    CapabilityToken,
    MintTokenResponse,
    RepoSummary,
    SSHPublicKey,
    User
  } from '../types';
  import type { AccountSettingsTab } from '../router';
  import * as api from '../api';
  import { formatUTC, statusBadgeClasses } from '../format';
  import Icons, { type IconName } from './Icons.svelte';

  interface Props {
    activeTab: AccountSettingsTab;
    currentUser: User | null;
    authMethod: string;
    repos: RepoSummary[];
    onNavigate: (path: string, replace?: boolean) => void;
    onSessionChanged: () => Promise<void>;
    onNotify: (kind: 'success' | 'error', message: string) => void;
  }

  let {
    activeTab,
    currentUser,
    authMethod,
    repos,
    onNavigate,
    onSessionChanged,
    onNotify
  }: Props = $props();

  // Tab 1: Profile & Password state
  let profileDisplayName = $state('');
  let profileEmail = $state('');
  let savingProfile = $state(false);

  let currentPassword = $state('');
  let newPassword = $state('');
  let confirmPassword = $state('');
  let savingPassword = $state(false);
  let passwordError = $state<string | null>(null);

  // Tab 2: SSH Public Keys state
  let sshKeys = $state<SSHPublicKey[]>([]);
  let sshLoading = $state(false);
  let sshTitle = $state('');
  let sshPublicKey = $state('');
  let addingSSH = $state(false);
  let sshError = $state<string | null>(null);
  let deletingSSHId = $state<string | null>(null);

  // Tab 3: Personal Access Tokens state
  let pats = $state<CapabilityToken[]>([]);
  let patsLoading = $state(false);
  let patRepoId = $state('');
  let patTTLSeconds = $state(30 * 86400);
  let patSelectedScopes = $state<string[]>([
    'read:repo',
    'write:intent_plan',
    'write:changes',
    'exec:verify',
    'write:review_feedback'
  ]);
  let mintingPAT = $state(false);
  let mintedPAT = $state<MintTokenResponse | null>(null);
  let copiedMinted = $state(false);
  let revokingPATId = $state<string | null>(null);

  const ALL_PAT_SCOPES: Array<{ value: string; label: string; desc: string }> = [
    { value: 'read:repo', label: 'read:repo', desc: 'Clone, fetch, and inspect code/diffs' },
    { value: 'write:intent_plan', label: 'write:intent_plan', desc: 'Create intents and propose plans' },
    { value: 'write:changes', label: 'write:changes', desc: 'Push commits and update Change Stacks' },
    { value: 'exec:verify', label: 'exec:verify', desc: 'Trigger verification bundles' },
    { value: 'write:review_feedback', label: 'write:review_feedback', desc: 'Post comments and review decisions' },
    { value: 'write:telemetry', label: 'write:telemetry', desc: 'Ingest OTLP agent run traces' },
    { value: 'read:external_context', label: 'read:external_context', desc: 'Read external context sources' }
  ];

  const repoById = $derived.by(() => {
    const map = new Map<string, RepoSummary>();
    for (const r of repos) map.set(r.id, r);
    return map;
  });

  const activePATCount = $derived(
    pats.filter((t) => !t.revoked_at && !isExpired(t.expires_at)).length
  );

  // Sync profile inputs whenever currentUser changes
  $effect(() => {
    if (currentUser) {
      profileDisplayName = currentUser.display_name || currentUser.username;
      profileEmail = currentUser.email || '';
    }
  });

  async function loadSSHKeys() {
    if (!currentUser) {
      sshKeys = [];
      return;
    }
    sshLoading = true;
    try {
      sshKeys = await api.listSSHKeys();
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load SSH keys');
    } finally {
      sshLoading = false;
    }
  }

  async function loadPATs() {
    if (!currentUser) {
      pats = [];
      return;
    }
    patsLoading = true;
    try {
      pats = await api.listPATs();
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to load Personal Access Tokens');
    } finally {
      patsLoading = false;
    }
  }

  $effect(() => {
    const uid = currentUser?.id;
    if (!uid) {
      sshKeys = [];
      pats = [];
      return;
    }
    void Promise.all([loadSSHKeys(), loadPATs()]);
  });

  function isExpired(ts?: string | null): boolean {
    if (!ts) return false;
    const ms = Date.parse(ts);
    return !Number.isNaN(ms) && ms < Date.now();
  }

  function parseSSHKeyParts(raw: string): { algo: string; comment: string } {
    const parts = raw.trim().split(/\s+/);
    const algo = parts[0] || 'ssh-key';
    const comment = parts.length >= 3 ? parts.slice(2).join(' ') : '';
    return { algo, comment };
  }

  function validateSSHKey(raw: string): string | null {
    const trimmed = raw.trim();
    if (!trimmed) return 'SSH public key is required.';
    const parts = trimmed.split(/\s+/);
    if (parts.length < 2) {
      return 'Invalid OpenSSH public key format. Expected "<type> <base64-key> [comment]".';
    }
    const algo = parts[0];
    if (algo === 'ssh-dss') {
      return 'Insecure ssh-dss (DSA) keys are rejected by Verset. Use ssh-ed25519 or ssh-rsa.';
    }
    const allowedPrefixes = [
      'ssh-ed25519',
      'ssh-rsa',
      'ecdsa-sha2-nistp256',
      'ecdsa-sha2-nistp384',
      'ecdsa-sha2-nistp521',
      'sk-ssh-ed25519@openssh.com',
      'sk-ecdsa-sha2-nistp256@openssh.com'
    ];
    if (!allowedPrefixes.includes(algo)) {
      return `Unsupported key type "${algo}". Use ssh-ed25519, ssh-rsa, or ecdsa-sha2-*.`;
    }
    return null;
  }

  // Profile & Password handlers
  async function handleSaveProfile(e: SubmitEvent) {
    e.preventDefault();
    if (!currentUser) return;
    savingProfile = true;
    try {
      await api.updateUser(currentUser.id, {
        display_name: profileDisplayName.trim() || currentUser.username,
        email: profileEmail.trim() || undefined
      });
      await onSessionChanged();
      onNotify('success', 'Profile updated');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to update profile');
    } finally {
      savingProfile = false;
    }
  }

  async function handleChangePassword(e: SubmitEvent) {
    e.preventDefault();
    if (!currentUser) return;
    passwordError = null;
    if (!newPassword || newPassword.length < 6) {
      passwordError = 'New password must be at least 6 characters.';
      return;
    }
    if (newPassword !== confirmPassword) {
      passwordError = 'New password and confirmation do not match.';
      return;
    }
    if (currentUser.role !== 'admin' && !currentPassword) {
      passwordError = 'Current password is required.';
      return;
    }
    savingPassword = true;
    try {
      await api.setUserPassword(currentUser.id, {
        current_password: currentPassword || undefined,
        new_password: newPassword
      });
      currentPassword = '';
      newPassword = '';
      confirmPassword = '';
      onNotify('success', 'Password changed successfully');
    } catch (err) {
      passwordError = err instanceof Error ? err.message : 'Failed to update password';
    } finally {
      savingPassword = false;
    }
  }

  // SSH Key handlers
  async function handleAddSSHKey(e: SubmitEvent) {
    e.preventDefault();
    sshError = validateSSHKey(sshPublicKey);
    if (sshError) return;
    addingSSH = true;
    try {
      await api.addSSHKey({
        title: sshTitle.trim() || undefined,
        public_key: sshPublicKey.trim()
      });
      sshTitle = '';
      sshPublicKey = '';
      await loadSSHKeys();
      onNotify('success', 'SSH public key added');
    } catch (err) {
      sshError = err instanceof Error ? err.message : 'Failed to add SSH key';
    } finally {
      addingSSH = false;
    }
  }

  async function handleDeleteSSHKey(keyId: string) {
    deletingSSHId = keyId;
    try {
      await api.deleteSSHKey(keyId);
      await loadSSHKeys();
      onNotify('success', 'SSH key deleted');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to delete SSH key');
    } finally {
      deletingSSHId = null;
    }
  }

  // PAT handlers
  function togglePATScope(scope: string) {
    if (patSelectedScopes.includes(scope)) {
      patSelectedScopes = patSelectedScopes.filter((s) => s !== scope);
    } else {
      patSelectedScopes = [...patSelectedScopes, scope];
    }
  }

  async function handleMintPAT(e: SubmitEvent) {
    e.preventDefault();
    mintingPAT = true;
    copiedMinted = false;
    try {
      const res = await api.mintPAT({
        repo_id: patRepoId || null,
        scopes: patSelectedScopes.length > 0 ? patSelectedScopes : undefined,
        ttl_seconds: patTTLSeconds
      });
      mintedPAT = res;
      await loadPATs();
      onNotify('success', 'Personal Access Token minted — copy it now, it will not be shown again');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to mint Personal Access Token');
    } finally {
      mintingPAT = false;
    }
  }

  async function copyMintedToken() {
    if (!mintedPAT?.plaintext_token) return;
    try {
      await navigator.clipboard.writeText(mintedPAT.plaintext_token);
      copiedMinted = true;
      onNotify('success', 'Copied PAT to clipboard');
    } catch {
      onNotify('error', 'Clipboard unavailable — select and copy the token manually');
    }
  }

  async function handleRevokePAT(tokenId: string) {
    revokingPATId = tokenId;
    try {
      await api.revokePAT(tokenId);
      await loadPATs();
      onNotify('success', 'Personal Access Token revoked');
    } catch (err) {
      onNotify('error', err instanceof Error ? err.message : 'Failed to revoke PAT');
    } finally {
      revokingPATId = null;
    }
  }

  const navItems = $derived<Array<{ id: AccountSettingsTab; label: string; icon: IconName; count?: number }>>([
    { id: 'profile', label: 'Profile & Password', icon: 'user' },
    { id: 'ssh', label: 'SSH Public Keys', icon: 'key', count: sshKeys.length },
    { id: 'tokens', label: 'Personal Access Tokens', icon: 'shield-check', count: activePATCount }
  ]);
</script>

<div class="gh-page space-y-4" data-testid="account-settings-page">
  {#if !currentUser}
    <div class="gh-empty">
      <Icons name="sliders" size={26} class="mx-auto text-gh-muted" />
      <h1 class="mt-2 text-base font-semibold text-gh-fg">Account Settings</h1>
      <p class="mt-1 text-xs text-gh-muted">
        Sign in to update your profile, manage SSH public keys, and mint Personal Access Tokens (<code class="font-mono">vsp_</code>).
      </p>
    </div>
  {:else}
    <!-- Top Context Header -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex items-center gap-3">
        <span class="gh-avatar gh-avatar-lg">
          {(currentUser.display_name || currentUser.username).slice(0, 2)}
        </span>
        <div>
          <div class="flex flex-wrap items-center gap-2">
            <h1 class="text-lg font-semibold text-gh-fg">
              {currentUser.display_name || currentUser.username}
            </h1>
            <span class="font-mono text-xs text-gh-muted">(@{currentUser.username})</span>
          </div>
          <div class="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-gh-muted">
            <span>Personal settings</span>
            <span class="gh-pill {authMethod === 'pat' ? 'gh-pill-attention' : 'gh-pill-accent'}">
              auth: {authMethod || 'session'}
            </span>
            <span class="gh-label border {statusBadgeClasses(currentUser.role)}">
              {currentUser.role}
            </span>
          </div>
        </div>
      </div>

      <div class="flex items-center gap-2">
        <button
          type="button"
          onclick={() => onNavigate(`/people/${encodeURIComponent(currentUser.username)}`)}
          class="gh-btn"
        >
          <Icons name="user" size={13} />
          <span>Go to profile</span>
        </button>
        <button
          type="button"
          onclick={() => void onSessionChanged().then(() => onNotify('success', 'Session refreshed'))}
          class="gh-btn"
        >
          <Icons name="sync" size={13} />
          <span>Refresh Session</span>
        </button>
      </div>
    </div>

    <!-- 2-Column GitHub Personal Settings Layout -->
    <div class="gh-grid-2-left">
      <!-- Left Settings Sidebar -->
      <aside class="space-y-3" data-testid="settings-sidebar">
        <nav class="gh-card overflow-hidden" aria-label="Personal settings navigation">
          <div class="divide-y divide-gh-border-muted">
            {#each navItems as item (item.id)}
              <button
                type="button"
                onclick={() => onNavigate(item.id === 'profile' ? '/settings' : `/settings/${item.id}`)}
                class="settings-nav-btn {activeTab === item.id ? 'active' : ''}"
                data-testid="settings-nav-{item.id}"
              >
                <span class="flex items-center gap-2">
                  <Icons name={item.icon} size={14} class={activeTab === item.id ? 'text-gh-accent' : 'text-gh-muted'} />
                  <span>{item.label}</span>
                </span>
                {#if item.count !== undefined}
                  <span class="gh-counter">{item.count}</span>
                {/if}
              </button>
            {/each}
          </div>
        </nav>

        <div class="gh-card p-3 text-xs text-gh-muted">
          <div class="font-semibold text-gh-fg">Current Authentication</div>
          <div class="mt-1.5 flex items-center gap-1.5">
            <Icons name={authMethod === 'pat' ? 'key' : 'shield-check'} size={13} class="text-gh-accent" />
            <span class="font-mono text-gh-fg">
              {authMethod === 'pat' ? 'Personal Access Token (vsp_)' : 'Browser Session (Cookie + CSRF)'}
            </span>
          </div>
          <p class="mt-1.5 text-[11px]">
            Account created {formatUTC(currentUser.created_at)}.
          </p>
        </div>
      </aside>

      <!-- Right Settings Panel -->
      <section class="min-w-0 space-y-4">
        {#if activeTab === 'profile'}
          <!-- PROFILE & PASSWORD -->
          <div class="space-y-4" data-testid="settings-profile-panel">
            <section class="gh-card">
              <div class="gh-card-header">
                <span>Public Profile</span>
              </div>
              <form onsubmit={handleSaveProfile} class="gh-card-body space-y-3">
                <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label for="sp-display" class="mb-1 block text-xs font-semibold text-gh-fg">
                      Display name
                    </label>
                    <input
                      id="sp-display"
                      type="text"
                      required
                      bind:value={profileDisplayName}
                      class="gh-input w-full"
                      data-testid="settings-display-name-input"
                    />
                  </div>
                  <div>
                    <label for="sp-username" class="mb-1 block text-xs font-semibold text-gh-fg">
                      Username
                    </label>
                    <input
                      id="sp-username"
                      type="text"
                      disabled
                      value={currentUser.username}
                      class="gh-input w-full font-mono opacity-75"
                    />
                  </div>
                </div>

                <div>
                  <label for="sp-email" class="mb-1 block text-xs font-semibold text-gh-fg">
                    Email address
                  </label>
                  <input
                    id="sp-email"
                    type="email"
                    required
                    bind:value={profileEmail}
                    class="gh-input w-full"
                    data-testid="settings-email-input"
                  />
                </div>

                <div class="flex items-center justify-between pt-1">
                  <span class="font-mono text-[11px] text-gh-muted">
                    Updated {formatUTC(currentUser.updated_at)}
                  </span>
                  <button
                    type="submit"
                    disabled={savingProfile}
                    class="gh-btn-primary"
                    data-testid="settings-save-profile-btn"
                  >
                    <Icons name="check" size={13} />
                    <span>{savingProfile ? 'Saving…' : 'Update Profile'}</span>
                  </button>
                </div>
              </form>
            </section>

            <section class="gh-card">
              <div class="gh-card-header">
                <span class="flex items-center gap-1.5">
                  <Icons name="lock" size={14} class="text-gh-muted" />
                  <span>Change Password</span>
                </span>
              </div>
              <form onsubmit={handleChangePassword} class="gh-card-body space-y-3" data-testid="settings-password-form">
                {#if passwordError}
                  <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-xs text-gh-danger">
                    {passwordError}
                  </div>
                {/if}

                <div>
                  <label for="cp-current" class="mb-1 block text-xs font-semibold text-gh-fg">
                    Current password {currentUser.role === 'admin' ? '(optional for admins)' : ''}
                  </label>
                  <input
                    id="cp-current"
                    type="password"
                    autocomplete="current-password"
                    required={currentUser.role !== 'admin'}
                    bind:value={currentPassword}
                    class="gh-input w-full max-w-md"
                  />
                </div>

                <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label for="cp-new" class="mb-1 block text-xs font-semibold text-gh-fg">
                      New password
                    </label>
                    <input
                      id="cp-new"
                      type="password"
                      autocomplete="new-password"
                      required
                      bind:value={newPassword}
                      class="gh-input w-full"
                    />
                  </div>
                  <div>
                    <label for="cp-confirm" class="mb-1 block text-xs font-semibold text-gh-fg">
                      Confirm new password
                    </label>
                    <input
                      id="cp-confirm"
                      type="password"
                      autocomplete="new-password"
                      required
                      bind:value={confirmPassword}
                      class="gh-input w-full"
                    />
                  </div>
                </div>

                <div class="flex justify-end pt-1">
                  <button type="submit" disabled={savingPassword} class="gh-btn">
                    <Icons name="key" size={13} />
                    <span>{savingPassword ? 'Updating…' : 'Update Password'}</span>
                  </button>
                </div>
              </form>
            </section>
          </div>
        {:else if activeTab === 'ssh'}
          <!-- SSH PUBLIC KEYS -->
          <div class="space-y-4" data-testid="settings-ssh-panel">
            <section class="gh-card">
              <div class="gh-card-header">
                <span class="flex items-center gap-1.5">
                  <Icons name="key" size={14} class="text-gh-muted" />
                  <span>Your SSH Public Keys</span>
                  <span class="gh-counter">{sshKeys.length}</span>
                </span>
                <button type="button" onclick={() => void loadSSHKeys()} class="gh-btn-ghost py-0.5 text-[11px]">
                  <Icons name="sync" size={12} />
                  <span>Refresh</span>
                </button>
              </div>

              {#if sshLoading && sshKeys.length === 0}
                <div class="p-8 text-center text-xs text-gh-muted">Loading SSH keys…</div>
              {:else if sshKeys.length === 0}
                <div class="p-8 text-center text-xs text-gh-muted">
                  No SSH keys registered yet. Add an <code class="font-mono">ssh-ed25519</code> or <code class="font-mono">ssh-rsa</code> key below for Git/Jujutsu SSH transport.
                </div>
              {:else}
                <div class="divide-y divide-gh-border-muted">
                  {#each sshKeys as k (k.id)}
                    {@const parts = parseSSHKeyParts(k.public_key)}
                    <div class="gh-card-row items-center" data-testid="ssh-key-row-{k.id}">
                      <div class="flex min-w-0 flex-1 items-start gap-3">
                        <span class="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-gh-border bg-gh-subtle text-gh-muted">
                          <Icons name="key" size={15} />
                        </span>
                        <div class="min-w-0 flex-1">
                          <div class="flex flex-wrap items-center gap-2">
                            <span class="text-xs font-semibold text-gh-fg">{k.title || 'SSH Key'}</span>
                            <span class="gh-pill font-mono">{parts.algo}</span>
                            {#if parts.comment && parts.comment !== k.title}
                              <span class="font-mono text-[11px] text-gh-muted">{parts.comment}</span>
                            {/if}
                          </div>
                          <div class="mt-1 truncate font-mono text-[11px] text-gh-muted">
                            {k.fingerprint_sha256}
                          </div>
                          <div class="mt-0.5 font-mono text-[10px] text-gh-muted">
                            Added {formatUTC(k.created_at)}
                          </div>
                        </div>
                      </div>
                      <button
                        type="button"
                        disabled={deletingSSHId === k.id}
                        onclick={() => void handleDeleteSSHKey(k.id)}
                        class="gh-btn-danger shrink-0 py-1 text-[11px]"
                      >
                        <Icons name="trash" size={12} />
                        <span>{deletingSSHId === k.id ? 'Deleting…' : 'Delete'}</span>
                      </button>
                    </div>
                  {/each}
                </div>
              {/if}
            </section>

            <section class="gh-card">
              <div class="gh-card-header">
                <span>Add New SSH Public Key</span>
              </div>
              <form onsubmit={handleAddSSHKey} class="gh-card-body space-y-3" data-testid="add-ssh-key-form">
                {#if sshError}
                  <div class="rounded-md border border-gh-danger-border bg-gh-danger-subtle px-3 py-2 text-xs text-gh-danger">
                    {sshError}
                  </div>
                {/if}
                <div>
                  <label for="ssh-title" class="mb-1 block text-xs font-semibold text-gh-fg">
                    Title (optional)
                  </label>
                  <input
                    id="ssh-title"
                    type="text"
                    bind:value={sshTitle}
                    placeholder="Workstation MacBook Pro"
                    class="gh-input w-full max-w-md"
                  />
                </div>
                <div>
                  <label for="ssh-pubkey" class="mb-1 block text-xs font-semibold text-gh-fg">
                    Public key <span class="text-gh-danger">*</span>
                  </label>
                  <textarea
                    id="ssh-pubkey"
                    rows={4}
                    required
                    bind:value={sshPublicKey}
                    oninput={() => (sshError = null)}
                    placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI... user@host"
                    spellcheck="false"
                    class="gh-input w-full font-mono text-xs"
                  ></textarea>
                  <p class="mt-1 text-[11px] text-gh-muted">
                    Supports <code class="font-mono">ssh-ed25519</code>, <code class="font-mono">ssh-rsa</code>, and <code class="font-mono">ecdsa-sha2-*</code>. Legacy DSA (<code class="font-mono">ssh-dss</code>) keys are blocked.
                  </p>
                </div>
                <div class="flex justify-end">
                  <button type="submit" disabled={addingSSH} class="gh-btn-primary">
                    <Icons name="plus" size={13} />
                    <span>{addingSSH ? 'Adding…' : 'Add SSH Key'}</span>
                  </button>
                </div>
              </form>
            </section>
          </div>
        {:else if activeTab === 'tokens'}
          <!-- PERSONAL ACCESS TOKENS (vsp_) -->
          <div class="space-y-4" data-testid="settings-tokens-panel">
            <!-- Copy-Once Minted Token Banner -->
            {#if mintedPAT}
              <div
                class="rounded-md border border-gh-success-border bg-gh-success-subtle p-4"
                data-testid="minted-pat-banner"
              >
                <div class="flex items-start justify-between gap-2">
                  <div class="flex items-center gap-2 text-xs font-semibold text-gh-success">
                    <Icons name="check-circle" size={15} />
                    <span>Make sure to copy your new Personal Access Token now — you won't be able to see it again!</span>
                  </div>
                  <button
                    type="button"
                    onclick={() => (mintedPAT = null)}
                    aria-label="Dismiss token banner"
                    class="gh-btn-ghost py-0.5 text-gh-success"
                  >
                    <Icons name="x" size={13} />
                  </button>
                </div>
                <div class="mt-2.5 flex flex-wrap items-center gap-2">
                  <input
                    type="text"
                    readonly
                    value={mintedPAT.plaintext_token}
                    aria-label="Newly minted personal access token"
                    class="gh-input min-w-[240px] flex-1 font-mono text-xs"
                    data-testid="minted-pat-value"
                  />
                  <button type="button" onclick={() => void copyMintedToken()} class="gh-btn-primary">
                    <Icons name={copiedMinted ? 'check' : 'copy'} size={13} />
                    <span>{copiedMinted ? 'Copied!' : 'Copy Token'}</span>
                  </button>
                </div>
                <div class="mt-2 font-mono text-[11px] text-gh-success">
                  Hint: {mintedPAT.token_hint} · Expires {formatUTC(mintedPAT.expires_at)}
                </div>
              </div>
            {/if}

            <!-- Mint PAT Form -->
            <section class="gh-card">
              <div class="gh-card-header">
                <span class="flex items-center gap-1.5">
                  <Icons name="plus" size={14} class="text-gh-success" />
                  <span>Generate New Personal Access Token (<code class="font-mono">vsp_</code>)</span>
                </span>
              </div>
              <form onsubmit={handleMintPAT} class="gh-card-body space-y-4" data-testid="mint-pat-form">
                <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label for="pat-ttl" class="mb-1 block text-xs font-semibold text-gh-fg">
                      Expiration (TTL)
                    </label>
                    <select id="pat-ttl" bind:value={patTTLSeconds} class="gh-input w-full">
                      <option value={86400}>24 hours</option>
                      <option value={7 * 86400}>7 days</option>
                      <option value={30 * 86400}>30 days</option>
                      <option value={90 * 86400}>90 days</option>
                      <option value={365 * 86400}>365 days</option>
                    </select>
                  </div>
                  <div>
                    <label for="pat-repo" class="mb-1 block text-xs font-semibold text-gh-fg">
                      Repository scope (optional)
                    </label>
                    <select id="pat-repo" bind:value={patRepoId} class="gh-input w-full">
                      <option value="">All accessible repositories</option>
                      {#each repos as r (r.id)}
                        <option value={r.id}>{r.owner_slug}/{r.name}</option>
                      {/each}
                    </select>
                  </div>
                </div>

                <div>
                  <div class="mb-2 text-xs font-semibold text-gh-fg">Scopes</div>
                  <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {#each ALL_PAT_SCOPES as sc (sc.value)}
                      <label class="flex cursor-pointer items-start gap-2 rounded-md border border-gh-border-muted bg-gh-subtle/60 px-2.5 py-2 text-xs hover:bg-gh-subtle">
                        <input
                          type="checkbox"
                          checked={patSelectedScopes.includes(sc.value)}
                          onchange={() => togglePATScope(sc.value)}
                          class="mt-0.5"
                        />
                        <span class="min-w-0">
                          <span class="block font-mono font-semibold text-gh-fg">{sc.label}</span>
                          <span class="block text-[11px] text-gh-muted">{sc.desc}</span>
                        </span>
                      </label>
                    {/each}
                  </div>
                </div>

                <div class="flex justify-end">
                  <button
                    type="submit"
                    disabled={mintingPAT}
                    class="gh-btn-primary"
                    data-testid="mint-pat-submit-btn"
                  >
                    <Icons name="key" size={13} />
                    <span>{mintingPAT ? 'Generating…' : 'Generate Token'}</span>
                  </button>
                </div>
              </form>
            </section>

            <!-- PAT List -->
            <section class="gh-card">
              <div class="gh-card-header">
                <span class="flex items-center gap-1.5">
                  <Icons name="shield-check" size={14} class="text-gh-muted" />
                  <span>Your Personal Access Tokens</span>
                  <span class="gh-counter">{pats.length}</span>
                </span>
                <button type="button" onclick={() => void loadPATs()} class="gh-btn-ghost py-0.5 text-[11px]">
                  <Icons name="sync" size={12} />
                  <span>Refresh</span>
                </button>
              </div>

              {#if patsLoading && pats.length === 0}
                <div class="p-8 text-center text-xs text-gh-muted">Loading Personal Access Tokens…</div>
              {:else if pats.length === 0}
                <div class="p-8 text-center text-xs text-gh-muted">
                  No Personal Access Tokens minted yet.
                </div>
              {:else}
                <div class="divide-y divide-gh-border-muted">
                  {#each pats as tok (tok.id)}
                    {@const revoked = Boolean(tok.revoked_at)}
                    {@const expired = !revoked && isExpired(tok.expires_at)}
                    {@const boundRepo = tok.repo_id ? repoById.get(tok.repo_id) : null}
                    <div class="gh-card-row items-start {revoked || expired ? 'opacity-70' : ''}" data-testid="pat-row-{tok.id}">
                      <div class="min-w-0 flex-1">
                        <div class="flex flex-wrap items-center gap-2">
                          <code class="font-mono text-xs font-semibold text-gh-fg">{tok.token_hint}</code>
                          {#if revoked}
                            <span class="gh-pill gh-pill-danger">Revoked</span>
                          {:else if expired}
                            <span class="gh-pill gh-pill-attention">Expired</span>
                          {:else}
                            <span class="gh-pill gh-pill-success">Active</span>
                          {/if}
                          {#if boundRepo}
                            <span class="gh-pill font-mono">{boundRepo.owner_slug}/{boundRepo.name}</span>
                          {:else if tok.repo_id}
                            <span class="gh-pill font-mono">repo:{tok.repo_id.slice(0, 8)}</span>
                          {:else}
                            <span class="gh-pill">All repos</span>
                          {/if}
                        </div>

                        {#if tok.scopes && tok.scopes.length > 0}
                          <div class="mt-1.5 flex flex-wrap gap-1">
                            {#each tok.scopes as sc (sc)}
                              <span class="rounded border border-gh-border-muted bg-gh-subtle px-1.5 py-0.5 font-mono text-[10px] text-gh-muted">
                                {sc}
                              </span>
                            {/each}
                          </div>
                        {/if}

                        <div class="mt-1.5 flex flex-wrap items-center gap-3 font-mono text-[10px] text-gh-muted">
                          <span>Created {formatUTC(tok.created_at)}</span>
                          <span>Expires {formatUTC(tok.expires_at)}</span>
                          {#if tok.last_used_at}
                            <span>Last used {formatUTC(tok.last_used_at)}</span>
                          {:else}
                            <span>Never used</span>
                          {/if}
                        </div>
                      </div>

                      {#if !revoked}
                        <button
                          type="button"
                          disabled={revokingPATId === tok.id}
                          onclick={() => void handleRevokePAT(tok.id)}
                          class="gh-btn-danger shrink-0 py-1 text-[11px]"
                        >
                          <Icons name="trash" size={12} />
                          <span>{revokingPATId === tok.id ? 'Revoking…' : 'Revoke'}</span>
                        </button>
                      {/if}
                    </div>
                  {/each}
                </div>
              {/if}
            </section>
          </div>
        {/if}
      </section>
    </div>
  {/if}
</div>

<style>
  .settings-nav-btn {
    display: flex;
    width: 100%;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 9px 12px;
    font-size: 12px;
    font-weight: 500;
    color: var(--fg-default);
    border-left: 2px solid transparent;
    transition: background-color 100ms ease-out;
  }

  .settings-nav-btn:hover {
    background-color: var(--canvas-subtle);
  }

  .settings-nav-btn.active {
    background-color: var(--accent-subtle);
    border-left-color: var(--accent-emphasis);
    font-weight: 600;
  }
</style>
