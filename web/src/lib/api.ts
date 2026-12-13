import type {
  AgentIdentity,
  AgentRun,
  AgentsMDResponse,
  ApplySuggestionResponse,
  AuditEvent,
  AuthLoginResponse,
  AuthSessionResponse,
  BlameResponse,
  BranchInfo,
  CapabilityToken,
  ChangeDiffResponse,
  ChangeStack,
  CodeOwnersResponse,
  CommitsResponse,
  CompareResult,
  CompareStacksResponse,
  FileBlob,
  GlobalSearchResponse,
  GlobalSearchType,
  HealthzResponse,
  Intent,
  IntentStatus,
  LexicalSearchResult,
  LockReleaseResponse,
  MergeStackResponse,
  MintTokenResponse,
  MirrorPushResponse,
  MirrorSyncResponse,
  MissionControlResponse,
  NotificationsResponse,
  OrgMember,
  OrgRole,
  OrgSummary,
  Organization,
  OutboundWebhook,
  PlanDecisionValue,
  ProblemDetail,
  RebaseStackResult,
  Release,
  ReleaseAsset,
  RepoCollaborator,
  RepoListParams,
  RepoMemoryEntry,
  RepoPermission,
  RepoPolicy,
  RepoSummary,
  RepoTeamAccess,
  Repository,
  ReviewComment,
  ReviewDecision,
  ReviewDecisionValue,
  RunnerKind,
  SSHPublicKey,
  StackStatus,
  TagInfo,
  Team,
  TeamMember,
  TeamRole,
  TreeResponse,
  User,
  UserProfileResponse,
  UserRole,
  UserSummary,
  VerificationAttestationResponse,
  VerificationBundle,
  VerifyAttestationResponse,
  WebhookDelivery
} from './types';

const PAT_STORAGE_KEY = 'verset.pat';
const THEME_STORAGE_KEY = 'verset.theme';
const CSRF_COOKIE_NAME = 'verset_csrf';

let csrfTokenMemory = '';

export class ApiError extends Error {
  status: number;
  code: string;
  title: string;
  detail: string;
  requestId?: string;
  auditEventId?: string;

  constructor(status: number, problem: ProblemDetail, fallbackMessage: string) {
    const msg = problem.detail || problem.title || problem.error || fallbackMessage;
    super(msg);
    this.name = 'ApiError';
    this.status = status;
    this.code = problem.code || `HTTP_${status}`;
    this.title = problem.title || fallbackMessage;
    this.detail = msg;
    this.requestId = problem.request_id;
    this.auditEventId = problem.audit_event_id;
  }
}

export function getStoredPAT(): string {
  if (typeof window === 'undefined') return '';
  try {
    return window.sessionStorage.getItem(PAT_STORAGE_KEY) ?? '';
  } catch {
    return '';
  }
}

export function setStoredPAT(token: string): void {
  if (typeof window === 'undefined') return;
  try {
    const trimmed = token.trim();
    if (trimmed) {
      window.sessionStorage.setItem(PAT_STORAGE_KEY, trimmed);
    } else {
      window.sessionStorage.removeItem(PAT_STORAGE_KEY);
    }
  } catch {
    // ignore storage errors in restricted contexts
  }
}

/**
 * Light Mode is the explicit default (DESIGN.md / README.md) unless the user
 * explicitly persisted "dark" in localStorage.
 */
export function getStoredTheme(): 'dark' | 'light' {
  if (typeof window === 'undefined') return 'light';
  try {
    const val = window.localStorage.getItem(THEME_STORAGE_KEY);
    if (val === 'dark') return 'dark';
    return 'light';
  } catch {
    return 'light';
  }
}

export function setStoredTheme(theme: 'dark' | 'light'): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, theme);
  } catch {
    // ignore
  }
}

export function setCSRFToken(token: string): void {
  csrfTokenMemory = (token || '').trim();
}

export function getCSRFToken(): string {
  if (typeof document !== 'undefined' && document.cookie) {
    const parts = document.cookie.split(';');
    for (const part of parts) {
      const idx = part.indexOf('=');
      if (idx === -1) continue;
      const name = part.slice(0, idx).trim();
      if (name === CSRF_COOKIE_NAME) {
        try {
          const val = decodeURIComponent(part.slice(idx + 1).trim());
          if (val) return val;
        } catch {
          const val = part.slice(idx + 1).trim();
          if (val) return val;
        }
      }
    }
  }
  return csrfTokenMemory;
}

export function generateIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  const bytes = new Uint8Array(16);
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i += 1) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

function isUnsafeMethod(method?: string): boolean {
  const m = (method || 'GET').toUpperCase();
  return m === 'POST' || m === 'PUT' || m === 'PATCH' || m === 'DELETE';
}

function buildAuthHeaders(init: RequestInit = {}, isJSONBody = false): Headers {
  const headers = new Headers(init.headers);
  const method = (init.method || 'GET').toUpperCase();

  if (isJSONBody && init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const pat = getStoredPAT();
  if (pat) {
    headers.set('Authorization', `Bearer ${pat}`);
  }

  if (isUnsafeMethod(method)) {
    const csrf = getCSRFToken();
    if (csrf && !headers.has('X-CSRF-Token')) {
      headers.set('X-CSRF-Token', csrf);
    }
  }

  if (method === 'POST' && !headers.has('Idempotency-Key')) {
    headers.set('Idempotency-Key', generateIdempotencyKey());
  }

  return headers;
}

async function requestJSON<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = buildAuthHeaders(init, true);
  if (!headers.has('Accept')) {
    headers.set('Accept', 'application/json');
  }

  const resp = await fetch(path, {
    ...init,
    credentials: 'same-origin',
    headers
  });

  const text = await resp.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = null;
    }
  }

  if (!resp.ok) {
    const problem: ProblemDetail =
      parsed && typeof parsed === 'object' ? (parsed as ProblemDetail) : { detail: text || resp.statusText };
    throw new ApiError(resp.status, problem, `Request failed (${resp.status})`);
  }

  return parsed as T;
}

async function requestText(path: string): Promise<string> {
  const headers = buildAuthHeaders({ method: 'GET' }, false);
  const resp = await fetch(path, { credentials: 'same-origin', headers });
  const text = await resp.text();
  if (!resp.ok) {
    let problem: ProblemDetail = { detail: text || resp.statusText };
    try {
      const maybe = JSON.parse(text);
      if (maybe && typeof maybe === 'object') problem = maybe as ProblemDetail;
    } catch {
      // plain text error
    }
    throw new ApiError(resp.status, problem, `Request failed (${resp.status})`);
  }
  return text;
}

export async function fetchAuthenticatedBlob(url: string): Promise<{ blob: Blob; contentType: string; filename: string | null }> {
  const headers = buildAuthHeaders({ method: 'GET' }, false);
  const resp = await fetch(url, { credentials: 'same-origin', headers });
  if (!resp.ok) {
    const text = await resp.text();
    let problem: ProblemDetail = { detail: text || resp.statusText };
    try {
      const maybe = JSON.parse(text);
      if (maybe && typeof maybe === 'object') problem = maybe as ProblemDetail;
    } catch {
      // plain text
    }
    throw new ApiError(resp.status, problem, `Download failed (${resp.status})`);
  }
  const contentType = resp.headers.get('Content-Type') || 'application/octet-stream';
  const disp = resp.headers.get('Content-Disposition') || '';
  const fnMatch = disp.match(/filename="?([^";]+)"?/i);
  const blob = await resp.blob();
  return { blob, contentType, filename: fnMatch ? fnMatch[1] : null };
}

export async function downloadAuthenticatedFile(url: string, fallbackFilename: string): Promise<void> {
  const { blob, filename } = await fetchAuthenticatedBlob(url);
  const objectUrl = URL.createObjectURL(blob);
  try {
    const a = document.createElement('a');
    a.href = objectUrl;
    a.download = filename || fallbackFilename;
    document.body.appendChild(a);
    a.click();
    a.remove();
  } finally {
    setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
  }
}

function unwrapItems<T>(payload: unknown): { items: T[]; next_cursor: string | null } {
  if (Array.isArray(payload)) {
    return { items: payload as T[], next_cursor: null };
  }
  if (payload && typeof payload === 'object') {
    const obj = payload as Record<string, unknown>;
    const list =
      (Array.isArray(obj.items) && obj.items) ||
      (Array.isArray(obj.repositories) && obj.repositories) ||
      (Array.isArray(obj.stacks) && obj.stacks) ||
      (Array.isArray(obj.data) && obj.data) ||
      [];
    const nextCursor = typeof obj.next_cursor === 'string' && obj.next_cursor ? obj.next_cursor : null;
    return { items: list as T[], next_cursor: nextCursor };
  }
  return { items: [], next_cursor: null };
}

function repoBase(owner: string, repo: string): string {
  return `/api/v1/repositories/${encodeURIComponent(owner)}/${encodeURIComponent(repo)}`;
}

// --- Health ---

export function getHealthz(): Promise<HealthzResponse> {
  return requestJSON<HealthzResponse>('/api/v1/healthz');
}

// --- Browser Session Authentication & CSRF ---

export async function login(username: string, password: string): Promise<AuthLoginResponse> {
  const res = await requestJSON<AuthLoginResponse>('/api/v1/auth/login', {
    method: 'POST',
    body: JSON.stringify({ username, password })
  });
  if (res.csrf_token) {
    setCSRFToken(res.csrf_token);
  }
  return res;
}

export async function logout(): Promise<{ logged_out: boolean }> {
  const res = await requestJSON<{ logged_out: boolean }>('/api/v1/auth/logout', {
    method: 'POST',
    body: JSON.stringify({})
  });
  setCSRFToken('');
  return res;
}

export async function getSession(): Promise<AuthSessionResponse> {
  const res = await requestJSON<AuthSessionResponse>('/api/v1/auth/session');
  if (res.csrf_token) {
    setCSRFToken(res.csrf_token);
  }
  return res;
}

// --- Users, Passwords, SSH Keys & Human PATs ---

export async function listUsers(params?: {
  q?: string;
  role?: string;
  status?: string;
  limit?: number;
}): Promise<UserSummary[]> {
  const qs = new URLSearchParams();
  qs.set('limit', String(params?.limit ?? 100));
  if (params?.q) qs.set('q', params.q);
  if (params?.role) qs.set('role', params.role);
  if (params?.status) qs.set('status', params.status);
  const res = await requestJSON<unknown>(`/api/v1/users?${qs.toString()}`);
  return unwrapItems<UserSummary>(res).items;
}

export function getUserProfile(idOrUsername: string): Promise<UserProfileResponse> {
  return requestJSON<UserProfileResponse>(`/api/v1/users/${encodeURIComponent(idOrUsername)}/profile`);
}

export function createUser(payload: {
  username: string;
  email: string;
  display_name?: string;
  password?: string;
  role?: UserRole;
  is_active?: boolean;
}): Promise<User> {
  return requestJSON<User>('/api/v1/users', {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function updateUser(
  userId: string,
  payload: {
    display_name?: string;
    email?: string;
    role?: UserRole;
    is_active?: boolean;
    status?: 'active' | 'disabled';
  }
): Promise<User> {
  return requestJSON<User>(`/api/v1/users/${encodeURIComponent(userId)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload)
  });
}

export function deleteUser(userId: string): Promise<{ deleted: boolean; user_id: string }> {
  return requestJSON(`/api/v1/users/${encodeURIComponent(userId)}`, {
    method: 'DELETE'
  });
}

export function setUserPassword(
  userId: string,
  payload: { current_password?: string; new_password: string }
): Promise<{ updated: boolean; user_id: string }> {
  return requestJSON(`/api/v1/users/${encodeURIComponent(userId)}/password`, {
    method: 'PUT',
    body: JSON.stringify(payload)
  });
}

export async function listSSHKeys(userId?: string): Promise<SSHPublicKey[]> {
  const path = userId ? `/api/v1/users/${encodeURIComponent(userId)}/ssh-keys` : '/api/v1/me/ssh-keys';
  const res = await requestJSON<unknown>(path);
  return unwrapItems<SSHPublicKey>(res).items;
}

export function addSSHKey(payload: { title?: string; public_key: string }, userId?: string): Promise<SSHPublicKey> {
  const path = userId ? `/api/v1/users/${encodeURIComponent(userId)}/ssh-keys` : '/api/v1/me/ssh-keys';
  return requestJSON<SSHPublicKey>(path, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function deleteSSHKey(keyId: string, userId?: string): Promise<{ deleted: boolean; key_id: string }> {
  const base = userId ? `/api/v1/users/${encodeURIComponent(userId)}/ssh-keys` : '/api/v1/me/ssh-keys';
  return requestJSON(`${base}/${encodeURIComponent(keyId)}`, {
    method: 'DELETE'
  });
}

export async function listPATs(): Promise<CapabilityToken[]> {
  const res = await requestJSON<unknown>('/api/v1/tokens/pat');
  return unwrapItems<CapabilityToken>(res).items;
}

export function mintPAT(payload: {
  repo_id?: string | null;
  scopes?: string[];
  ttl_seconds?: number;
  ttl?: string;
}): Promise<MintTokenResponse> {
  return requestJSON<MintTokenResponse>('/api/v1/tokens/pat', {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function revokePAT(tokenId: string): Promise<{ revoked: boolean; token_id: string }> {
  return requestJSON(`/api/v1/tokens/pat/${encodeURIComponent(tokenId)}`, {
    method: 'DELETE'
  });
}

// --- Organizations, Teams & Repo Access ---

export async function listOrgs(q?: string, limit = 100): Promise<OrgSummary[]> {
  const qs = new URLSearchParams();
  qs.set('limit', String(limit));
  if (q && q.trim()) qs.set('q', q.trim());
  const res = await requestJSON<unknown>(`/api/v1/orgs?${qs.toString()}`);
  return unwrapItems<OrgSummary>(res).items;
}

export function getOrg(orgSlug: string): Promise<OrgSummary> {
  return requestJSON<OrgSummary>(`/api/v1/orgs/${encodeURIComponent(orgSlug)}`);
}

export async function listOrgRepositories(orgSlug: string, params?: RepoListParams): Promise<RepoSummary[]> {
  const qs = buildRepoListParams(params);
  const suffix = qs ? `?${qs}` : '';
  const res = await requestJSON<unknown>(`/api/v1/orgs/${encodeURIComponent(orgSlug)}/repositories${suffix}`);
  return unwrapItems<RepoSummary>(res).items;
}

export function createOrg(payload: {
  slug: string;
  display_name?: string;
  description?: string;
}): Promise<Organization> {
  return requestJSON<Organization>('/api/v1/orgs', {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function updateOrg(
  orgSlugOrId: string,
  payload: { display_name?: string; description?: string; policy_json?: string }
): Promise<Organization> {
  return requestJSON<Organization>(`/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload)
  });
}

export function deleteOrg(orgSlugOrId: string): Promise<{ deleted: boolean; org_id: string; slug: string }> {
  return requestJSON(`/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}`, {
    method: 'DELETE'
  });
}

export async function listOrgMembers(orgSlugOrId: string): Promise<OrgMember[]> {
  const res = await requestJSON<unknown>(`/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/members`);
  return unwrapItems<OrgMember>(res).items;
}

export function upsertOrgMember(orgSlugOrId: string, userId: string, role: OrgRole): Promise<OrgMember> {
  return requestJSON<OrgMember>(
    `/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/members/${encodeURIComponent(userId)}`,
    {
      method: 'PUT',
      body: JSON.stringify({ user_id: userId, role })
    }
  );
}

export function removeOrgMember(orgSlugOrId: string, userId: string): Promise<{ removed: boolean }> {
  return requestJSON(`/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/members/${encodeURIComponent(userId)}`, {
    method: 'DELETE'
  });
}

export async function listOrgTeams(orgSlugOrId: string): Promise<Team[]> {
  const res = await requestJSON<unknown>(`/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/teams`);
  return unwrapItems<Team>(res).items;
}

export function createOrgTeam(
  orgSlugOrId: string,
  payload: { slug: string; name?: string; description?: string; parent_team_id?: string | null }
): Promise<Team> {
  return requestJSON<Team>(`/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/teams`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function deleteOrgTeam(orgSlugOrId: string, teamSlugOrId: string): Promise<{ deleted: boolean }> {
  return requestJSON(
    `/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/teams/${encodeURIComponent(teamSlugOrId)}`,
    { method: 'DELETE' }
  );
}

export async function listTeamMembers(orgSlugOrId: string, teamSlugOrId: string): Promise<TeamMember[]> {
  const res = await requestJSON<unknown>(
    `/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/teams/${encodeURIComponent(teamSlugOrId)}/members`
  );
  return unwrapItems<TeamMember>(res).items;
}

export function upsertTeamMember(
  orgSlugOrId: string,
  teamSlugOrId: string,
  userId: string,
  role: TeamRole
): Promise<TeamMember> {
  return requestJSON<TeamMember>(
    `/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/teams/${encodeURIComponent(teamSlugOrId)}/members/${encodeURIComponent(userId)}`,
    {
      method: 'PUT',
      body: JSON.stringify({ user_id: userId, role })
    }
  );
}

export function removeTeamMember(
  orgSlugOrId: string,
  teamSlugOrId: string,
  userId: string
): Promise<{ removed: boolean }> {
  return requestJSON(
    `/api/v1/orgs/${encodeURIComponent(orgSlugOrId)}/teams/${encodeURIComponent(teamSlugOrId)}/members/${encodeURIComponent(userId)}`,
    { method: 'DELETE' }
  );
}

export async function listRepoCollaborators(owner: string, repo: string): Promise<RepoCollaborator[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/collaborators`);
  return unwrapItems<RepoCollaborator>(res).items;
}

export function upsertRepoCollaborator(
  owner: string,
  repo: string,
  userId: string,
  permission: RepoPermission
): Promise<RepoCollaborator> {
  return requestJSON<RepoCollaborator>(
    `${repoBase(owner, repo)}/collaborators/${encodeURIComponent(userId)}`,
    {
      method: 'PUT',
      body: JSON.stringify({ user_id: userId, permission })
    }
  );
}

export function removeRepoCollaborator(owner: string, repo: string, userId: string): Promise<{ removed: boolean }> {
  return requestJSON(`${repoBase(owner, repo)}/collaborators/${encodeURIComponent(userId)}`, {
    method: 'DELETE'
  });
}

export async function listRepoTeams(owner: string, repo: string): Promise<RepoTeamAccess[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/teams`);
  return unwrapItems<RepoTeamAccess>(res).items;
}

export function upsertRepoTeam(
  owner: string,
  repo: string,
  teamId: string,
  permission: RepoPermission
): Promise<RepoTeamAccess> {
  return requestJSON<RepoTeamAccess>(`${repoBase(owner, repo)}/teams/${encodeURIComponent(teamId)}`, {
    method: 'PUT',
    body: JSON.stringify({ team_id: teamId, permission })
  });
}

export function removeRepoTeam(owner: string, repo: string, teamId: string): Promise<{ removed: boolean }> {
  return requestJSON(`${repoBase(owner, repo)}/teams/${encodeURIComponent(teamId)}`, {
    method: 'DELETE'
  });
}

// --- Repositories & Mirror ---

function buildRepoListParams(params?: RepoListParams, defaultLimit?: number): string {
  const qs = new URLSearchParams();
  const limit = params?.limit ?? defaultLimit;
  if (limit && limit > 0) qs.set('limit', String(limit));
  if (params?.q && params.q.trim()) qs.set('q', params.q.trim());
  if (params?.visibility) qs.set('visibility', params.visibility);
  if (params?.org && params.org.trim()) qs.set('org', params.org.trim());
  if (params?.owner && params.owner.trim()) qs.set('owner', params.owner.trim());
  if (params?.archived !== undefined && params.archived !== '') {
    qs.set('archived', String(params.archived));
  }
  if (params?.sort) qs.set('sort', params.sort);
  if (params?.offset !== undefined && params.offset > 0) qs.set('offset', String(params.offset));
  if (params?.cursor) qs.set('cursor', params.cursor);
  return qs.toString();
}

export async function listRepositories(params?: RepoListParams): Promise<RepoSummary[]> {
  const qs = buildRepoListParams(params, 100);
  const suffix = qs ? `?${qs}` : '';
  const res = await requestJSON<unknown>(`/api/v1/repositories${suffix}`);
  return unwrapItems<RepoSummary>(res).items;
}

export function createRepository(payload: {
  owner_slug?: string;
  org_slug?: string;
  org_id?: string | null;
  name: string;
  description?: string;
  visibility?: 'public' | 'internal' | 'private';
  default_branch?: string;
}): Promise<Repository> {
  return requestJSON<Repository>('/api/v1/repositories', {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

// --- Global Search & Coding Agent Mission Control ---

export function searchGlobal(params: {
  q: string;
  type?: GlobalSearchType | string;
  visibility?: string;
  org?: string;
  limit?: number;
}): Promise<GlobalSearchResponse> {
  const qs = new URLSearchParams();
  qs.set('q', params.q);
  if (params.type) qs.set('type', params.type);
  if (params.visibility) qs.set('visibility', params.visibility);
  if (params.org) qs.set('org', params.org);
  if (params.limit && params.limit > 0) qs.set('limit', String(params.limit));
  return requestJSON<GlobalSearchResponse>(`/api/v1/search?${qs.toString()}`);
}

export function getMissionControl(limit = 25): Promise<MissionControlResponse> {
  const qs = new URLSearchParams();
  if (limit > 0) qs.set('limit', String(limit));
  return requestJSON<MissionControlResponse>(`/api/v1/mission-control?${qs.toString()}`);
}

export function getRepository(owner: string, repo: string): Promise<Repository> {
  return requestJSON<Repository>(repoBase(owner, repo));
}

export function updateRepository(
  owner: string,
  repo: string,
  payload: {
    description?: string;
    visibility?: 'public' | 'internal' | 'private';
    default_branch?: string;
    is_archived?: boolean;
    policy?: Partial<RepoPolicy>;
  }
): Promise<Repository> {
  return requestJSON<Repository>(repoBase(owner, repo), {
    method: 'PATCH',
    body: JSON.stringify(payload)
  });
}

export function updateRepositoryPolicy(owner: string, repo: string, policy: Partial<RepoPolicy>): Promise<Repository> {
  return updateRepository(owner, repo, { policy });
}

export function deleteRepository(owner: string, repo: string): Promise<{ deleted: boolean; repo_id: string; slug: string }> {
  return requestJSON(repoBase(owner, repo), {
    method: 'DELETE'
  });
}

export function updateMirror(
  owner: string,
  repo: string,
  payload: {
    enabled?: boolean;
    mirror_enabled?: boolean;
    provider?: string;
    mirror_provider?: string;
    upstream_url?: string;
    mirror_upstream_url?: string;
    upstream_trunk_branch?: string;
    mirror_upstream_trunk_branch?: string;
    sync_interval?: string;
    mirror_sync_interval_sec?: number;
    auth_kind?: string;
    mirror_auth_kind?: string;
    auth_credential_ref?: string;
    mirror_auth_credential_ref?: string;
    webhook_secret_ref?: string;
    mirror_webhook_secret_ref?: string;
    bidirectional?: boolean;
    mirror_bidirectional?: boolean;
    remote_api_base?: string;
    mirror_remote_api_base?: string;
  }
): Promise<Repository> {
  return requestJSON<Repository>(`${repoBase(owner, repo)}/mirror`, {
    method: 'PUT',
    body: JSON.stringify(payload)
  });
}

export function syncMirror(owner: string, repo: string): Promise<MirrorSyncResponse> {
  return requestJSON<MirrorSyncResponse>(`${repoBase(owner, repo)}/mirror/sync`, {
    method: 'POST',
    body: JSON.stringify({})
  });
}

export function pushMirror(
  owner: string,
  repo: string,
  payload: {
    mode?: 'trunk' | 'stack';
    stack_id?: string;
    title?: string;
    body?: string;
    commit_status?: string;
    status_context?: string;
    status_description?: string;
    target_url?: string;
    draft?: boolean;
  } = {}
): Promise<MirrorPushResponse> {
  return requestJSON<MirrorPushResponse>(`${repoBase(owner, repo)}/mirror/push`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

// --- Agents & Capability Tokens ---

export async function listAgents(): Promise<AgentIdentity[]> {
  const res = await requestJSON<unknown>('/api/v1/agents');
  return unwrapItems<AgentIdentity>(res).items;
}

export function createAgent(payload: {
  slug: string;
  display_name: string;
  agent_kind: string;
  runtime_family: string;
  default_model?: string;
}): Promise<AgentIdentity> {
  return requestJSON<AgentIdentity>('/api/v1/agents', {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function updateAgent(
  agentId: string,
  payload: {
    status?: 'active' | 'disabled';
    is_active?: boolean;
    display_name?: string;
    default_model?: string;
    runtime_family?: string;
    agent_kind?: string;
  }
): Promise<AgentIdentity> {
  return requestJSON<AgentIdentity>(`/api/v1/agents/${encodeURIComponent(agentId)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload)
  });
}

export async function listTokens(owner: string, repo: string): Promise<CapabilityToken[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/tokens`);
  return unwrapItems<CapabilityToken>(res).items;
}

export function mintToken(
  owner: string,
  repo: string,
  payload: {
    agent_identity_id: string;
    intent_id?: string | null;
    label?: string;
    scopes: string[];
    path_globs: string[];
    write_path_globs?: string[];
    deny_path_globs?: string[];
    allowed_branches?: string[];
    ttl_seconds?: number;
    max_token_budget?: number;
    max_cost_usd?: number | null;
    max_verification_runs?: number;
    max_concurrent_sandboxes?: number;
  }
): Promise<MintTokenResponse> {
  return requestJSON<MintTokenResponse>(`${repoBase(owner, repo)}/tokens`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function untaintToken(owner: string, repo: string, tokenId: string, reason: string): Promise<CapabilityToken> {
  return requestJSON<CapabilityToken>(`${repoBase(owner, repo)}/tokens/${encodeURIComponent(tokenId)}/untaint`, {
    method: 'POST',
    body: JSON.stringify({ reason, justification: reason })
  });
}

export async function revokeToken(owner: string, repo: string, tokenId: string): Promise<void> {
  await requestJSON<unknown>(`${repoBase(owner, repo)}/tokens/${encodeURIComponent(tokenId)}`, {
    method: 'DELETE'
  });
}

// --- Intents & HITL-1 Plan Gate ---

export async function listIntents(owner: string, repo: string, status?: IntentStatus | ''): Promise<Intent[]> {
  const q = status ? `?status=${encodeURIComponent(status)}&limit=100` : '?limit=100';
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/intents${q}`);
  return unwrapItems<Intent>(res).items;
}

export function createIntent(
  owner: string,
  repo: string,
  payload: {
    title: string;
    spec_markdown: string;
    acceptance_criteria?: string[];
    assigned_agent_id?: string | null;
  }
): Promise<Intent> {
  return requestJSON<Intent>(`${repoBase(owner, repo)}/intents`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function getIntent(
  owner: string,
  repo: string,
  intentId: string
): Promise<{ intent?: Intent; stacks?: ChangeStack[] } & Partial<Intent>> {
  return requestJSON(`${repoBase(owner, repo)}/intents/${encodeURIComponent(intentId)}`);
}

export function proposeIntentPlan(
  owner: string,
  repo: string,
  intentId: string,
  payload: {
    summary: string;
    planned_changes: Array<{
      order: number;
      title: string;
      rationale: string;
      files: string[];
      depends_on_orders?: number[];
    }>;
    target_path_globs: string[];
    test_strategy: { commands: string[]; expected_risks?: string[] };
  }
): Promise<Intent> {
  return requestJSON<Intent>(`${repoBase(owner, repo)}/intents/${encodeURIComponent(intentId)}/plan`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function decideIntentPlan(
  owner: string,
  repo: string,
  intentId: string,
  payload: {
    decision: PlanDecisionValue;
    plan_version: number;
    comment?: string;
    approved_path_globs?: string[];
    grant_token_unlock?: boolean;
    token_id_to_unlock?: string;
  }
): Promise<Intent> {
  return requestJSON<Intent>(`${repoBase(owner, repo)}/intents/${encodeURIComponent(intentId)}/plan/decision`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function compareIntentStacks(
  owner: string,
  repo: string,
  intentId: string
): Promise<CompareStacksResponse> {
  return requestJSON<CompareStacksResponse>(
    `${repoBase(owner, repo)}/intents/${encodeURIComponent(intentId)}/compare-stacks`
  );
}

// --- Change Stacks, Diffs, Comments, Suggestions, Reviews & Lifecycle ---

export async function listStacks(owner: string, repo: string, status?: StackStatus | ''): Promise<ChangeStack[]> {
  const q = status ? `?status=${encodeURIComponent(status)}&limit=100` : '?limit=100';
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/stacks${q}`);
  return unwrapItems<ChangeStack>(res).items;
}

export function getStack(owner: string, repo: string, stackId: string): Promise<ChangeStack> {
  return requestJSON<ChangeStack>(`${repoBase(owner, repo)}/stacks/${encodeURIComponent(stackId)}`);
}

export function closeStack(owner: string, repo: string, stackId: string, reason = ''): Promise<ChangeStack> {
  return requestJSON<ChangeStack>(`${repoBase(owner, repo)}/stacks/${encodeURIComponent(stackId)}/close`, {
    method: 'POST',
    body: JSON.stringify({ reason })
  });
}

export function reopenStack(owner: string, repo: string, stackId: string): Promise<ChangeStack> {
  return requestJSON<ChangeStack>(`${repoBase(owner, repo)}/stacks/${encodeURIComponent(stackId)}/reopen`, {
    method: 'POST',
    body: JSON.stringify({})
  });
}

export function rebaseStack(owner: string, repo: string, stackId: string): Promise<RebaseStackResult> {
  return requestJSON<RebaseStackResult>(`${repoBase(owner, repo)}/stacks/${encodeURIComponent(stackId)}/rebase`, {
    method: 'POST',
    body: JSON.stringify({})
  });
}

export function selectBestOfNStack(
  owner: string,
  repo: string,
  stackId: string,
  payload: { intent_id?: string; rank?: number | null } = {}
): Promise<ChangeStack> {
  return requestJSON<ChangeStack>(`${repoBase(owner, repo)}/stacks/${encodeURIComponent(stackId)}/select`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function getChangeDiff(
  owner: string,
  repo: string,
  jjChangeId: string,
  revisionId?: string
): Promise<ChangeDiffResponse> {
  const q = revisionId ? `?revision_id=${encodeURIComponent(revisionId)}` : '';
  return requestJSON<ChangeDiffResponse>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/diff${q}`);
}

export async function listComments(owner: string, repo: string, jjChangeId: string): Promise<ReviewComment[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/comments`);
  return unwrapItems<ReviewComment>(res).items;
}

export function createComment(
  owner: string,
  repo: string,
  jjChangeId: string,
  payload: {
    change_revision_id: string;
    parent_comment_id?: string | null;
    file_path?: string;
    line_start?: number;
    line_end?: number;
    side?: 'base' | 'head';
    severity: 'info' | 'suggestion' | 'blocking';
    anchor_hunk_hash?: string;
    body_markdown: string;
    suggested_patch?: string;
  }
): Promise<ReviewComment> {
  return requestJSON<ReviewComment>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/comments`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function resolveComment(
  owner: string,
  repo: string,
  jjChangeId: string,
  commentId: string
): Promise<ReviewComment> {
  return requestJSON<ReviewComment>(
    `${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/comments/${encodeURIComponent(commentId)}/resolve`,
    {
      method: 'POST',
      body: JSON.stringify({})
    }
  );
}

export function applySuggestion(
  owner: string,
  repo: string,
  jjChangeId: string,
  commentId: string
): Promise<ApplySuggestionResponse> {
  return requestJSON<ApplySuggestionResponse>(
    `${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/comments/${encodeURIComponent(commentId)}/apply-suggestion`,
    {
      method: 'POST',
      body: JSON.stringify({})
    }
  );
}

export async function listReviews(owner: string, repo: string, jjChangeId: string): Promise<ReviewDecision[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/reviews`);
  return unwrapItems<ReviewDecision>(res).items;
}

export function submitReview(
  owner: string,
  repo: string,
  jjChangeId: string,
  payload: {
    decision: ReviewDecisionValue;
    change_revision_id: string;
    body: string;
    acknowledge_tainted_origin: boolean;
  }
): Promise<ReviewDecision> {
  return requestJSON<ReviewDecision>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/reviews`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function mergeStack(
  owner: string,
  repo: string,
  stackId: string,
  payload: {
    strategy?: string;
    upto_jj_change_id?: string;
    expected_head_revision_ids?: string[];
  }
): Promise<MergeStackResponse> {
  return requestJSON<MergeStackResponse>(`${repoBase(owner, repo)}/stacks/${encodeURIComponent(stackId)}/merge`, {
    method: 'POST',
    body: JSON.stringify({ strategy: 'rebase_fast_forward', ...payload })
  });
}

// --- Agent Runs, Verifications, Attestations & Blobs ---

export async function listRepoRuns(
  owner: string,
  repo: string,
  params?: { limit?: number; status?: string; stack_id?: string; intent_id?: string }
): Promise<AgentRun[]> {
  const qs = new URLSearchParams();
  qs.set('limit', String(params?.limit ?? 50));
  if (params?.status) qs.set('status', params.status);
  if (params?.stack_id) qs.set('stack_id', params.stack_id);
  if (params?.intent_id) qs.set('intent_id', params.intent_id);
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/runs?${qs.toString()}`);
  return unwrapItems<AgentRun>(res).items;
}

export async function listAgentRuns(owner: string, repo: string, jjChangeId: string): Promise<AgentRun[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/agent-runs`);
  return unwrapItems<AgentRun>(res).items;
}

export async function listRepoVerifications(
  owner: string,
  repo: string,
  params?: { limit?: number; jj_change_id?: string; cursor?: string }
): Promise<VerificationBundle[]> {
  const qs = new URLSearchParams();
  qs.set('limit', String(params?.limit ?? 50));
  if (params?.jj_change_id) qs.set('jj_change_id', params.jj_change_id);
  if (params?.cursor) qs.set('cursor', params.cursor);
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/verifications?${qs.toString()}`);
  return unwrapItems<VerificationBundle>(res).items;
}

export async function listVerifications(owner: string, repo: string, jjChangeId: string): Promise<VerificationBundle[]> {
  const res = await requestJSON<unknown>(
    `${repoBase(owner, repo)}/verifications?jj_change_id=${encodeURIComponent(jjChangeId)}`
  );
  return unwrapItems<VerificationBundle>(res).items;
}

export function getVerification(owner: string, repo: string, bundleId: string): Promise<VerificationBundle> {
  return requestJSON<VerificationBundle>(`${repoBase(owner, repo)}/verifications/${encodeURIComponent(bundleId)}`);
}

export function getAttestation(owner: string, repo: string, bundleId: string): Promise<VerificationAttestationResponse> {
  return requestJSON<VerificationAttestationResponse>(
    `${repoBase(owner, repo)}/verifications/${encodeURIComponent(bundleId)}/attestation`
  );
}

export async function verifyAttestation(owner: string, repo: string, bundleId: string): Promise<VerifyAttestationResponse> {
  const url = `${repoBase(owner, repo)}/verifications/${encodeURIComponent(bundleId)}/attestation/verify`;
  const headers = buildAuthHeaders({ method: 'POST', body: '{}' }, true);
  headers.set('Accept', 'application/json');
  const resp = await fetch(url, {
    method: 'POST',
    credentials: 'same-origin',
    headers,
    body: '{}'
  });
  const text = await resp.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = null;
    }
  }
  if (resp.status === 422 && parsed && typeof parsed === 'object') {
    return parsed as VerifyAttestationResponse;
  }
  if (!resp.ok) {
    const problem: ProblemDetail =
      parsed && typeof parsed === 'object' ? (parsed as ProblemDetail) : { detail: text || resp.statusText };
    throw new ApiError(resp.status, problem, `Attestation verification failed (${resp.status})`);
  }
  return parsed as VerifyAttestationResponse;
}

export function triggerVerification(
  owner: string,
  repo: string,
  payload: {
    stack_id: string;
    jj_change_id: string;
    revision_id?: string;
    runner_kind: RunnerKind;
    target_suite?: string;
    affected_paths_only?: boolean;
  }
): Promise<VerificationBundle & { bundle_id?: string }> {
  return requestJSON(`${repoBase(owner, repo)}/verifications/trigger`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function blobURL(owner: string, repo: string, sha256: string): string {
  return `${repoBase(owner, repo)}/blobs/${encodeURIComponent(sha256)}`;
}

export function fetchBlobText(owner: string, repo: string, sha256: string): Promise<string> {
  return requestText(blobURL(owner, repo, sha256));
}

export function fetchBlobBinary(owner: string, repo: string, sha256: string): Promise<{ blob: Blob; contentType: string; filename: string | null }> {
  return fetchAuthenticatedBlob(blobURL(owner, repo, sha256));
}

// --- Code Browser, Refs, Search & Repo Memory ---

export function getTree(owner: string, repo: string, ref?: string, path?: string): Promise<TreeResponse> {
  const params = new URLSearchParams();
  if (ref) params.set('ref', ref);
  if (path) params.set('path', path);
  const qs = params.toString() ? `?${params.toString()}` : '';
  return requestJSON<TreeResponse>(`${repoBase(owner, repo)}/tree${qs}`);
}

export function getBlob(owner: string, repo: string, path: string, ref?: string, maxBytes?: number): Promise<FileBlob> {
  const params = new URLSearchParams({ path });
  if (ref) params.set('ref', ref);
  if (maxBytes && maxBytes > 0) params.set('max_bytes', String(maxBytes));
  return requestJSON<FileBlob>(`${repoBase(owner, repo)}/blob?${params.toString()}`);
}

export function getBlame(owner: string, repo: string, path: string, ref?: string): Promise<BlameResponse> {
  const params = new URLSearchParams({ path });
  if (ref) params.set('ref', ref);
  return requestJSON<BlameResponse>(`${repoBase(owner, repo)}/blame?${params.toString()}`);
}

export function listCommits(
  owner: string,
  repo: string,
  opts: { ref?: string; path?: string; limit?: number; offset?: number } = {}
): Promise<CommitsResponse> {
  const params = new URLSearchParams();
  if (opts.ref) params.set('ref', opts.ref);
  if (opts.path) params.set('path', opts.path);
  if (opts.limit) params.set('limit', String(opts.limit));
  if (opts.offset) params.set('offset', String(opts.offset));
  const qs = params.toString() ? `?${params.toString()}` : '';
  return requestJSON<CommitsResponse>(`${repoBase(owner, repo)}/commits${qs}`);
}

export async function listBranches(owner: string, repo: string): Promise<BranchInfo[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/branches`);
  return unwrapItems<BranchInfo>(res).items;
}

export function createBranch(owner: string, repo: string, name: string, targetRef?: string): Promise<BranchInfo> {
  return requestJSON<BranchInfo>(`${repoBase(owner, repo)}/branches`, {
    method: 'POST',
    body: JSON.stringify({ name, target_ref: targetRef || undefined })
  });
}

export function deleteBranch(owner: string, repo: string, name: string): Promise<{ deleted: boolean; branch: string }> {
  const encodedPath = name
    .split('/')
    .map((seg) => encodeURIComponent(seg))
    .join('/');
  return requestJSON(`${repoBase(owner, repo)}/branches/${encodedPath}`, {
    method: 'DELETE'
  });
}

export async function listTags(owner: string, repo: string): Promise<TagInfo[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/tags`);
  return unwrapItems<TagInfo>(res).items;
}

export function createTag(
  owner: string,
  repo: string,
  payload: { name: string; target_ref?: string; message?: string }
): Promise<TagInfo> {
  return requestJSON<TagInfo>(`${repoBase(owner, repo)}/tags`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function deleteTag(owner: string, repo: string, name: string): Promise<{ deleted: boolean; tag: string }> {
  const encodedPath = name
    .split('/')
    .map((seg) => encodeURIComponent(seg))
    .join('/');
  return requestJSON(`${repoBase(owner, repo)}/tags/${encodedPath}`, {
    method: 'DELETE'
  });
}

export function compareRefs(owner: string, repo: string, base: string, head: string): Promise<CompareResult> {
  const params = new URLSearchParams({ base, head });
  return requestJSON<CompareResult>(`${repoBase(owner, repo)}/compare?${params.toString()}`);
}

export function archiveURL(owner: string, repo: string, ref: string, format: 'tar.gz' | 'zip' = 'tar.gz'): string {
  const encodedRef = ref
    .split('/')
    .map((seg) => encodeURIComponent(seg))
    .join('/');
  return `${repoBase(owner, repo)}/archive/${encodedRef}.${format}`;
}

export function getCodeOwners(owner: string, repo: string, ref?: string, paths?: string[]): Promise<CodeOwnersResponse> {
  const params = new URLSearchParams();
  if (ref) params.set('ref', ref);
  if (paths && paths.length > 0) params.set('paths', paths.join(','));
  const qs = params.toString() ? `?${params.toString()}` : '';
  return requestJSON<CodeOwnersResponse>(`${repoBase(owner, repo)}/codeowners${qs}`);
}

export function getAgentsMD(owner: string, repo: string, ref?: string, subpath?: string): Promise<AgentsMDResponse> {
  const params = new URLSearchParams();
  if (ref) params.set('ref', ref);
  if (subpath) params.set('subpath', subpath);
  const qs = params.toString() ? `?${params.toString()}` : '';
  return requestJSON<AgentsMDResponse>(`${repoBase(owner, repo)}/agents-md${qs}`);
}

export function searchCode(
  owner: string,
  repo: string,
  opts: { q: string; ref?: string; path_glob?: string; is_regex?: boolean; case_sensitive?: boolean; limit?: number }
): Promise<LexicalSearchResult> {
  const params = new URLSearchParams({ q: opts.q });
  if (opts.ref) params.set('ref', opts.ref);
  if (opts.path_glob) params.set('path_glob', opts.path_glob);
  if (opts.is_regex) params.set('is_regex', 'true');
  if (opts.case_sensitive) params.set('case_sensitive', 'true');
  if (opts.limit) params.set('limit', String(opts.limit));
  return requestJSON<LexicalSearchResult>(`${repoBase(owner, repo)}/search?${params.toString()}`);
}

export async function listMemory(owner: string, repo: string, category?: string): Promise<RepoMemoryEntry[]> {
  const qs = category ? `?category=${encodeURIComponent(category)}` : '';
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/memory${qs}`);
  return unwrapItems<RepoMemoryEntry>(res).items;
}

export function upsertMemory(
  owner: string,
  repo: string,
  key: string,
  payload: { category?: string; content: string; source_run_id?: string }
): Promise<RepoMemoryEntry> {
  return requestJSON<RepoMemoryEntry>(`${repoBase(owner, repo)}/memory/${encodeURIComponent(key)}`, {
    method: 'PUT',
    body: JSON.stringify({ key, ...payload })
  });
}

export function deleteMemory(owner: string, repo: string, key: string): Promise<{ deleted: boolean; key: string }> {
  return requestJSON(`${repoBase(owner, repo)}/memory/${encodeURIComponent(key)}`, {
    method: 'DELETE'
  });
}

// --- Releases & Release Assets ---

export async function listReleases(owner: string, repo: string): Promise<Release[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/releases?limit=100`);
  return unwrapItems<Release>(res).items;
}

export function createRelease(
  owner: string,
  repo: string,
  payload: {
    tag_name: string;
    target_commitish?: string;
    name?: string;
    body_markdown?: string;
    is_draft?: boolean;
    is_prerelease?: boolean;
  }
): Promise<Release> {
  return requestJSON<Release>(`${repoBase(owner, repo)}/releases`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function updateRelease(
  owner: string,
  repo: string,
  releaseId: string,
  payload: {
    tag_name?: string;
    target_commitish?: string;
    name?: string;
    body_markdown?: string;
    is_draft?: boolean;
    is_prerelease?: boolean;
  }
): Promise<Release> {
  return requestJSON<Release>(`${repoBase(owner, repo)}/releases/${encodeURIComponent(releaseId)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload)
  });
}

export function deleteRelease(owner: string, repo: string, releaseId: string): Promise<{ deleted: boolean; release_id: string }> {
  return requestJSON(`${repoBase(owner, repo)}/releases/${encodeURIComponent(releaseId)}`, {
    method: 'DELETE'
  });
}

export function lockRelease(owner: string, repo: string, releaseId: string): Promise<LockReleaseResponse> {
  return requestJSON<LockReleaseResponse>(`${repoBase(owner, repo)}/releases/${encodeURIComponent(releaseId)}/lock`, {
    method: 'POST',
    body: JSON.stringify({})
  });
}

export function uploadReleaseAsset(
  owner: string,
  repo: string,
  releaseId: string,
  file: File,
  customName?: string
): Promise<ReleaseAsset> {
  const form = new FormData();
  form.append('file', file);
  if (customName && customName.trim()) {
    form.append('name', customName.trim());
  }
  if (file.type) {
    form.append('content_type', file.type);
  }
  return requestJSON<ReleaseAsset>(`${repoBase(owner, repo)}/releases/${encodeURIComponent(releaseId)}/assets`, {
    method: 'POST',
    body: form
  });
}

export function deleteReleaseAsset(
  owner: string,
  repo: string,
  releaseId: string,
  assetId: string
): Promise<{ deleted: boolean; asset_id: string }> {
  return requestJSON(
    `${repoBase(owner, repo)}/releases/${encodeURIComponent(releaseId)}/assets/${encodeURIComponent(assetId)}`,
    { method: 'DELETE' }
  );
}

export function releaseAssetDownloadURL(owner: string, repo: string, releaseId: string, assetId: string): string {
  return `${repoBase(owner, repo)}/releases/${encodeURIComponent(releaseId)}/assets/${encodeURIComponent(assetId)}/download`;
}

// --- Outbound Webhooks & Deliveries ---

export async function listWebhooks(owner: string, repo: string): Promise<OutboundWebhook[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/webhooks`);
  return unwrapItems<OutboundWebhook>(res).items;
}

export function createWebhook(
  owner: string,
  repo: string,
  payload: { url: string; secret?: string; events: string[]; is_active?: boolean }
): Promise<OutboundWebhook> {
  return requestJSON<OutboundWebhook>(`${repoBase(owner, repo)}/webhooks`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
}

export function updateWebhook(
  owner: string,
  repo: string,
  webhookId: string,
  payload: { url?: string; secret?: string; events?: string[]; is_active?: boolean }
): Promise<OutboundWebhook> {
  return requestJSON<OutboundWebhook>(`${repoBase(owner, repo)}/webhooks/${encodeURIComponent(webhookId)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload)
  });
}

export function deleteWebhook(owner: string, repo: string, webhookId: string): Promise<{ deleted: boolean; webhook_id: string }> {
  return requestJSON(`${repoBase(owner, repo)}/webhooks/${encodeURIComponent(webhookId)}`, {
    method: 'DELETE'
  });
}

export async function listWebhookDeliveries(owner: string, repo: string, webhookId: string, limit = 50): Promise<WebhookDelivery[]> {
  const res = await requestJSON<unknown>(
    `${repoBase(owner, repo)}/webhooks/${encodeURIComponent(webhookId)}/deliveries?limit=${limit}`
  );
  return unwrapItems<WebhookDelivery>(res).items;
}

export function redeliverWebhook(
  owner: string,
  repo: string,
  webhookId: string,
  deliveryId: string
): Promise<WebhookDelivery> {
  return requestJSON<WebhookDelivery>(
    `${repoBase(owner, repo)}/webhooks/${encodeURIComponent(webhookId)}/deliveries/${encodeURIComponent(deliveryId)}/redeliver`,
    {
      method: 'POST',
      body: JSON.stringify({})
    }
  );
}

// --- Notifications & SSE Stream ---

export function listNotifications(unreadOnly = false, limit = 50): Promise<NotificationsResponse> {
  const params = new URLSearchParams({ limit: String(limit) });
  if (unreadOnly) params.set('unread_only', 'true');
  return requestJSON<NotificationsResponse>(`/api/v1/notifications?${params.toString()}`);
}

export function markNotificationRead(notificationId: string): Promise<{ read: boolean; notification_id: string; read_at: string }> {
  return requestJSON(`/api/v1/notifications/${encodeURIComponent(notificationId)}/read`, {
    method: 'POST',
    body: JSON.stringify({})
  });
}

export function markAllNotificationsRead(): Promise<{ updated: number; read_at: string }> {
  return requestJSON('/api/v1/notifications/read-all', {
    method: 'POST',
    body: JSON.stringify({})
  });
}

export function eventsStreamURL(repoId?: string): string {
  if (repoId) {
    return `/api/v1/events/stream?repo_id=${encodeURIComponent(repoId)}`;
  }
  return '/api/v1/events/stream';
}

// --- Audit Ledger ---

export interface AuditQueryOptions {
  cursor?: string | null;
  since?: string;
  until?: string;
  severity?: string;
  event_type?: string;
  limit?: number;
}

function buildAuditParams(opts: AuditQueryOptions = {}, format?: 'csv' | 'json'): string {
  const params = new URLSearchParams();
  params.set('limit', String(opts.limit ?? 50));
  if (opts.cursor) params.set('cursor', opts.cursor);
  if (opts.since) params.set('since', opts.since);
  if (opts.until) params.set('until', opts.until);
  if (opts.severity) params.set('severity', opts.severity);
  if (opts.event_type) params.set('event_type', opts.event_type);
  if (format) params.set('format', format);
  return params.toString();
}

export async function listAuditEvents(
  owner: string,
  repo: string,
  cursorOrOpts?: string | null | AuditQueryOptions
): Promise<{ items: AuditEvent[]; next_cursor: string | null }> {
  const opts: AuditQueryOptions =
    typeof cursorOrOpts === 'string' || cursorOrOpts === null || cursorOrOpts === undefined
      ? { cursor: cursorOrOpts ?? null }
      : cursorOrOpts;
  const qs = buildAuditParams(opts);
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/audit-events?${qs}`);
  return unwrapItems<AuditEvent>(res);
}

export async function listGlobalAuditEvents(
  opts: AuditQueryOptions & { repo_id?: string } = {}
): Promise<{ items: AuditEvent[]; next_cursor: string | null }> {
  const params = new URLSearchParams(buildAuditParams(opts));
  if (opts.repo_id) params.set('repo_id', opts.repo_id);
  const res = await requestJSON<unknown>(`/api/v1/audit-events?${params.toString()}`);
  return unwrapItems<AuditEvent>(res);
}

export function auditExportURL(
  owner: string,
  repo: string,
  opts: AuditQueryOptions & { global?: boolean; format: 'csv' | 'json' }
): string {
  const qs = buildAuditParams({ ...opts, limit: 100 }, opts.format);
  if (opts.global) {
    return `/api/v1/audit-events?${qs}`;
  }
  return `${repoBase(owner, repo)}/audit-events?${qs}`;
}
