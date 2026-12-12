import type {
  AgentIdentity,
  AgentRun,
  AuditEvent,
  CapabilityToken,
  ChangeDiffResponse,
  ChangeStack,
  HealthzResponse,
  Intent,
  IntentStatus,
  MergeStackResponse,
  MintTokenResponse,
  MirrorSyncResponse,
  PlanDecisionValue,
  ProblemDetail,
  RepoPolicy,
  Repository,
  ReviewComment,
  ReviewDecision,
  ReviewDecisionValue,
  RunnerKind,
  StackStatus,
  VerificationBundle
} from './types';

const PAT_STORAGE_KEY = 'verset.pat';
const THEME_STORAGE_KEY = 'verset.theme';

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

export function getStoredTheme(): 'dark' | 'light' {
  if (typeof window === 'undefined') return 'dark';
  try {
    const val = window.localStorage.getItem(THEME_STORAGE_KEY);
    if (val === 'light' || val === 'dark') return val;
    return window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  } catch {
    return 'dark';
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

async function requestJSON<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  headers.set('Accept', 'application/json');
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const pat = getStoredPAT();
  if (pat) {
    headers.set('Authorization', `Bearer ${pat}`);
  }

  const resp = await fetch(path, { ...init, headers });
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
  const headers = new Headers();
  const pat = getStoredPAT();
  if (pat) {
    headers.set('Authorization', `Bearer ${pat}`);
  }
  const resp = await fetch(path, { headers });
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

function unwrapItems<T>(payload: unknown): { items: T[]; next_cursor: string | null } {
  if (Array.isArray(payload)) {
    return { items: payload as T[], next_cursor: null };
  }
  if (payload && typeof payload === 'object') {
    const obj = payload as Record<string, unknown>;
    const list =
      (Array.isArray(obj.items) && obj.items) ||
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

// --- Repositories & Mirror ---

export async function listRepositories(): Promise<Repository[]> {
  const res = await requestJSON<unknown>('/api/v1/repositories?limit=100');
  return unwrapItems<Repository>(res).items;
}

export function createRepository(payload: {
  owner_slug: string;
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

export function getRepository(owner: string, repo: string): Promise<Repository> {
  return requestJSON<Repository>(repoBase(owner, repo));
}

export function updateRepositoryPolicy(owner: string, repo: string, policy: Partial<RepoPolicy>): Promise<Repository> {
  return requestJSON<Repository>(repoBase(owner, repo), {
    method: 'PATCH',
    body: JSON.stringify({ policy })
  });
}

export function updateMirror(
  owner: string,
  repo: string,
  payload: {
    enabled: boolean;
    provider?: string;
    upstream_url: string;
    upstream_trunk_branch?: string;
    sync_interval?: string;
    auth_kind?: string;
    auth_credential_ref?: string;
    webhook_secret_ref?: string;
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
    deny_path_globs?: string[];
    ttl_seconds?: number;
    max_token_budget?: number;
    max_verification_runs?: number;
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
    body: JSON.stringify({ reason })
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

export function getIntent(owner: string, repo: string, intentId: string): Promise<{ intent?: Intent; stacks?: ChangeStack[] } & Partial<Intent>> {
  return requestJSON(`${repoBase(owner, repo)}/intents/${encodeURIComponent(intentId)}`);
}

export function proposeIntentPlan(
  owner: string,
  repo: string,
  intentId: string,
  payload: {
    summary: string;
    planned_changes: Array<{ order: number; title: string; rationale: string; files: string[]; depends_on_orders?: number[] }>;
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

// --- Change Stacks, Diffs, Comments, Reviews & Merge ---

export async function listStacks(owner: string, repo: string, status?: StackStatus | ''): Promise<ChangeStack[]> {
  const q = status ? `?status=${encodeURIComponent(status)}&limit=100` : '?limit=100';
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/stacks${q}`);
  return unwrapItems<ChangeStack>(res).items;
}

export function getStack(owner: string, repo: string, stackId: string): Promise<ChangeStack> {
  return requestJSON<ChangeStack>(`${repoBase(owner, repo)}/stacks/${encodeURIComponent(stackId)}`);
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
    file_path?: string;
    line_start?: number;
    line_end?: number;
    side?: 'base' | 'head';
    severity: 'info' | 'suggestion' | 'blocking';
    anchor_hunk_hash?: string;
    body_markdown: string;
  }
): Promise<ReviewComment> {
  return requestJSON<ReviewComment>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/comments`, {
    method: 'POST',
    body: JSON.stringify(payload)
  });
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

// --- Agent Runs, Verifications & Blobs ---

export async function listAgentRuns(owner: string, repo: string, jjChangeId: string): Promise<AgentRun[]> {
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/changes/${encodeURIComponent(jjChangeId)}/agent-runs`);
  return unwrapItems<AgentRun>(res).items;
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

export function fetchBlobText(owner: string, repo: string, sha256: string): Promise<string> {
  return requestText(`${repoBase(owner, repo)}/blobs/${encodeURIComponent(sha256)}`);
}

// --- Audit Ledger ---

export async function listAuditEvents(
  owner: string,
  repo: string,
  cursor?: string | null
): Promise<{ items: AuditEvent[]; next_cursor: string | null }> {
  const q = cursor ? `?limit=50&cursor=${encodeURIComponent(cursor)}` : '?limit=50';
  const res = await requestJSON<unknown>(`${repoBase(owner, repo)}/audit-events${q}`);
  return unwrapItems<AuditEvent>(res);
}
