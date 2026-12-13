export type IntentStatus =
  | 'draft'
  | 'plan_pending'
  | 'plan_approved'
  | 'in_progress'
  | 'completed'
  | 'abandoned';

export type StackStatus = 'open' | 'merging' | 'merged' | 'closed';
export type ConflictState = 'clean' | 'conflicted';
export type ReviewState = 'pending' | 'changes_requested' | 'approved' | 'merged';
export type VerificationStatus = 'pending' | 'passed' | 'failed' | 'flaky';
export type RunnerKind = 'rootless_container' | 'dagger' | 'external_webhook';
export type TaintState = 'clean' | 'tainted' | 'quarantined';
export type ReviewDecisionValue = 'approved' | 'changes_requested' | 'commented';
export type PlanDecisionValue = 'approve' | 'request_revision' | 'abandon';
export type CommentSeverity = 'info' | 'suggestion' | 'blocking';
export type CommentStatus = 'open' | 'resolved' | 'outdated';
export type UserRole = 'admin' | 'member' | 'viewer';
export type OrgRole = 'owner' | 'maintainer' | 'member';
export type TeamRole = 'maintainer' | 'member';
export type RepoPermission = 'read' | 'triage' | 'write' | 'maintain' | 'admin';
export type DiagnosticSeverity = 'error' | 'warning' | 'note';

export interface HealthzResponse {
  status: string;
  service?: string;
  schema_version?: number;
  sqlite_wal?: string;
  jj_version?: string;
  git_version?: string;
  timestamp?: string;
}

export interface SSHPublicKey {
  id: string;
  title: string;
  fingerprint_sha256: string;
  public_key: string;
  created_at: string;
}

export interface User {
  id: string;
  username: string;
  email?: string;
  display_name: string;
  role: UserRole;
  is_active: boolean;
  ssh_public_keys_json?: string;
  created_at: string;
  updated_at: string;
}

export interface AuthLoginResponse {
  user: User;
  session_id: string;
  csrf_token: string;
  expires_at: string;
}

export interface AuthSessionResponse {
  authenticated: boolean;
  auth_method: 'session' | 'pat' | 'capability_token' | string;
  user: User;
  session_id?: string;
  csrf_token?: string;
  token_id?: string;
  expires_at?: string;
}

export interface RepoPolicy {
  allow_operator_approve_agent: boolean;
  allow_human_self_approve: boolean;
  require_plan_gate: boolean;
  require_verification: boolean;
  require_hitl_untaint_before_write: boolean;
  allow_clean_agents_md_edit: boolean;
  sensitive_path_globs?: string[];
  protected_branches?: string[];
  debounce_window_sec: number;
  read_deny_path_globs?: string[];
  secret_scan_push_enabled?: boolean | null;
  require_attestation_on_merge?: boolean;
  require_codeowners?: boolean;
}

export interface Repository {
  id: string;
  owner_id: string;
  owner_slug: string;
  org_id?: string | null;
  name: string;
  description: string;
  visibility: 'public' | 'internal' | 'private';
  default_branch: string;
  storage_rel_path?: string;
  agents_md_sha256?: string | null;
  agents_md_cached?: string;
  policy_json: string;
  policy?: RepoPolicy;
  mirror_enabled: boolean;
  mirror_upstream_url?: string | null;
  mirror_provider?: string;
  mirror_upstream_trunk_branch?: string;
  mirror_auth_kind?: string;
  mirror_auth_ref?: string | null;
  mirror_webhook_secret_ref?: string;
  mirror_interval_sec?: number;
  mirror_bidirectional?: boolean;
  mirror_remote_api_base?: string;
  mirror_last_synced_at?: string | null;
  mirror_last_status?: 'never' | 'syncing' | 'ok' | 'failed';
  mirror_last_error?: string | null;
  head_commit_sha?: string | null;
  jj_last_op_id?: string | null;
  is_archived?: boolean;
  created_at: string;
  updated_at: string;
}

export interface AgentIdentity {
  id: string;
  owner_user_id?: string | null;
  slug: string;
  display_name: string;
  agent_kind: string;
  runtime_family: string;
  default_model?: string | null;
  agent_card_json?: string;
  public_key_pem?: string | null;
  is_active: boolean;
  created_at: string;
  updated_at: string;
}

export interface CapabilityToken {
  id: string;
  token_kind: 'agent_capability' | 'human_cli_pat';
  token_prefix: 'vsc_' | 'vsp_';
  token_hint: string;
  operator_id: string;
  agent_identity_id?: string | null;
  repo_id?: string | null;
  intent_id?: string | null;
  scopes: string[];
  write_path_globs: string[];
  deny_path_globs: string[];
  allowed_branches?: string[];
  max_cost_usd?: number | null;
  max_tokens?: number | null;
  max_verification_runs?: number | null;
  max_concurrent_sandboxes?: number;
  taint_state: TaintState;
  tainted_at?: string | null;
  taint_reason?: string | null;
  expires_at: string;
  revoked_at?: string | null;
  last_used_at?: string | null;
  created_at: string;
}

export interface MintTokenResponse {
  token_id: string;
  plaintext_token: string;
  token_hint: string;
  operator_id: string;
  agent_identity_id?: string | null;
  repo_id?: string | null;
  intent_id?: string | null;
  taint_state?: TaintState;
  expires_at: string;
  created_at: string;
  token?: CapabilityToken;
}

export interface PlannedChangeItem {
  order: number;
  title: string;
  rationale: string;
  files: string[];
  depends_on_orders?: number[];
}

export interface StructuredPlan {
  summary?: string;
  planned_changes?: PlannedChangeItem[];
  target_path_globs?: string[];
  test_strategy?: {
    commands?: string[];
    expected_risks?: string[];
  };
}

export interface Intent {
  id: string;
  repo_id: string;
  sequence_no: number;
  title: string;
  spec_markdown: string;
  origin_kind: string;
  external_ref?: string | null;
  status: IntentStatus;
  plan_markdown: string;
  plan_structured_json: string;
  plan_digest_sha256?: string | null;
  plan_version: number;
  created_by_user_id: string;
  assigned_agent_id?: string | null;
  plan_proposed_by_agent_id?: string | null;
  plan_proposed_at?: string | null;
  plan_approved_by_user_id?: string | null;
  plan_approved_at?: string | null;
  acceptance_criteria_json: string;
  is_tainted: boolean;
  completed_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface ChangeStack {
  id: string;
  stack_id?: string;
  repo_id: string;
  intent_id?: string | null;
  sequence_no: number;
  title: string;
  description: string;
  target_branch: string;
  base_commit_sha: string;
  status: StackStatus;
  source_kind: string;
  source_ref?: string | null;
  operator_id: string;
  agent_identity_id?: string | null;
  is_selected?: boolean;
  rank?: number | null;
  head_jj_change_id?: string | null;
  merge_commit_sha?: string | null;
  merged_by_user_id?: string | null;
  merged_at?: string | null;
  closed_at?: string | null;
  needs_rebase?: boolean;
  behind_trunk_count?: number;
  trunk_head_sha?: string;
  changes?: Change[];
  created_at: string;
  updated_at: string;
}

export interface Change {
  id: string;
  change_id?: string;
  repo_id: string;
  stack_id: string;
  jj_change_id: string;
  parent_change_id?: string | null;
  position: number;
  title: string;
  description: string;
  current_revision_id?: string | null;
  current_revision_no: number;
  current_commit_sha: string;
  current_tree_sha: string;
  conflict_state: ConflictState;
  conflict_paths: string[];
  review_state: ReviewState;
  latest_verification_status: VerificationStatus;
  operator_id: string;
  agent_identity_id?: string | null;
  tainted_origin: boolean;
  additions: number;
  deletions: number;
  files_changed: number;
  merged_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface ChangeRevision {
  id: string;
  repo_id: string;
  change_id: string;
  revision_no: number;
  commit_sha: string;
  tree_sha: string;
  parent_commit_shas: string[];
  jj_op_id?: string | null;
  operator_id: string;
  agent_identity_id?: string | null;
  agent_run_id?: string | null;
  change_source: string;
  conflict_state: ConflictState;
  is_divergent: boolean;
  tainted_origin: boolean;
  commit_message: string;
  touched_paths: string[];
  provenance_json: string;
  created_at: string;
}

export interface ChangeRevisionSummary {
  revision_id?: string;
  id?: string;
  revision_number?: number;
  revision_no?: number;
  commit_sha?: string;
  tree_sha?: string;
  created_at: string;
}

export interface LineAttribution {
  start_line: number;
  end_line: number;
  contributor_type: 'human' | 'ai' | 'mixed' | 'unknown';
  model_id?: string | null;
  agent_run_id?: string | null;
  content_hash?: string | null;
}

export interface DiffFile {
  path: string;
  old_path?: string;
  change_type: 'added' | 'modified' | 'deleted' | 'renamed' | string;
  language?: string;
  additions: number;
  deletions: number;
  unified_diff: string;
  truncated?: boolean;
  line_attributions?: LineAttribution[];
}

export interface ChangeDiffResponse {
  jj_change_id: string;
  revision_id: string;
  revision_number: number;
  base_commit_sha: string;
  commit_sha: string;
  tree_sha: string;
  revisions?: ChangeRevisionSummary[];
  files: DiffFile[];
}

export interface ReviewComment {
  id: string;
  repo_id: string;
  change_id: string;
  change_revision_id: string;
  parent_comment_id?: string | null;
  author_user_id: string;
  author_agent_id?: string | null;
  file_path?: string | null;
  line_start?: number | null;
  line_end?: number | null;
  side?: 'base' | 'head' | null;
  anchor_hunk_hash?: string | null;
  body_markdown: string;
  severity: CommentSeverity;
  status: CommentStatus;
  resolved_by_user_id?: string | null;
  resolved_at?: string | null;
  suggested_patch?: string;
  suggestion_applied_rev_id?: string;
  created_at: string;
  updated_at: string;
}

export interface ApplySuggestionResponse extends Partial<ChangeRevision> {
  comment_id: string;
  revision?: ChangeRevision;
}

export interface ReviewDecision {
  id: string;
  repo_id: string;
  change_id: string;
  change_revision_id: string;
  reviewer_user_id: string;
  reviewer_agent_id?: string | null;
  decision: ReviewDecisionValue;
  approved_tree_sha: string;
  acknowledge_tainted_origin: boolean;
  body: string;
  is_superseded: boolean;
  created_at: string;
  updated_at: string;
}

export interface VerificationArtifact {
  kind: string;
  blob_sha256: string;
  size_bytes: number;
  mime_type: string;
  uri?: string;
}

export interface StaticCheckResult {
  tool: string;
  status: string;
  findings_count: number;
}

export interface FailedTestDetail {
  name: string;
  file?: string;
  line?: number;
  message: string;
}

export interface DiagnosticAnnotation {
  path: string;
  start_line: number;
  end_line?: number;
  column?: number;
  severity: DiagnosticSeverity;
  code?: string;
  source?: string;
  message: string;
}

export interface FileCoverage {
  path: string;
  lines_total: number;
  lines_covered: number;
  line_rate_pct: number;
  uncovered_lines?: number[];
  changed_lines_total?: number;
  changed_covered?: number;
}

export interface CoverageReport {
  format?: string;
  total_lines: number;
  covered_lines: number;
  line_rate_pct: number;
  base_line_rate_pct?: number | null;
  delta_pct?: number | null;
  files?: FileCoverage[];
}

export interface VerificationBundle {
  id: string;
  repo_id: string;
  stack_id: string;
  change_id?: string;
  jj_change_id?: string;
  change_revision_id?: string;
  revision_id?: string;
  tree_sha: string;
  runner_kind: RunnerKind;
  status: VerificationStatus;
  environment_digest: string;
  dagger_cache_hit?: boolean;
  dagger_cache_hit_ratio?: number | null;
  network_policy: 'none' | 'allowlist_proxy';
  command: string[];
  exit_code?: number | null;
  duration_ms?: number | null;
  started_at?: string | null;
  finished_at?: string | null;
  // Flat domain fields
  tests_total?: number;
  tests_passed?: number;
  tests_failed?: number;
  tests_skipped?: number;
  coverage_delta_pct?: number | null;
  flaky_tests?: string[];
  sast_summary_json?: string;
  stdout_blob_sha256?: string | null;
  stderr_blob_sha256?: string | null;
  // Canonical §3.4 nested fields
  test_summary?: {
    total: number;
    passed: number;
    failed: number;
    skipped: number;
    affected_subset_only?: boolean;
    failed_tests?: FailedTestDetail[];
  };
  coverage_delta?: {
    available: boolean;
    line_pct_before?: number | null;
    line_pct_after?: number | null;
    delta_pct?: number | null;
  };
  static_checks?: StaticCheckResult[];
  flaky?: {
    is_flaky: boolean;
    flaky_confidence: number;
    retried_count: number;
    flaky_test_names?: string[];
    historical_pass_rate?: number | null;
  };
  artifacts?: VerificationArtifact[];
  diagnostics?: DiagnosticAnnotation[];
  coverage_report?: CoverageReport | null;
  attestation_format?: string;
  attestation_blob_sha256?: string | null;
  external_run_url?: string | null;
  created_at?: string;
}

export interface DSSEEnvelope {
  payloadType: string;
  payload: string;
  signatures: Array<{ keyid: string; sig: string }>;
}

export interface InTotoStatement {
  _type: string;
  subject: Array<{ name: string; digest: Record<string, string> }>;
  predicateType: string;
  predicate?: unknown;
}

export interface VerificationAttestationResponse {
  bundle_id: string;
  attestation_format: string;
  attestation_blob_sha256: string;
  envelope: DSSEEnvelope;
  statement?: InTotoStatement | null;
}

export interface VerifyAttestationResponse {
  valid: boolean;
  bundle_id: string;
  attestation_format?: string;
  attestation_blob_sha256?: string | null;
  key_id?: string;
  public_key_pem?: string;
  statement?: InTotoStatement | null;
  detail?: string;
}

export interface AgentRun {
  id: string;
  repo_id: string;
  intent_id?: string | null;
  stack_id?: string | null;
  change_id?: string | null;
  operator_id: string;
  agent_identity_id: string;
  capability_token_id?: string | null;
  otel_trace_id?: string | null;
  otel_root_span_id?: string | null;
  gen_ai_provider: string;
  gen_ai_request_model: string;
  gen_ai_response_model?: string | null;
  status: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cost_usd: number;
  duration_ms: number;
  trajectory_format: string;
  trajectory_blob_sha256?: string | null;
  trajectory_size_bytes: number;
  agent_trace_json: string;
  summary_text: string;
  error_message?: string | null;
  started_at: string;
  ended_at?: string | null;
  created_at: string;
}

export interface AuditEvent {
  id: string;
  repo_id?: string | null;
  actor_user_id?: string | null;
  actor_agent_id?: string | null;
  capability_token_id?: string | null;
  event_type: string;
  severity: 'info' | 'warning' | 'security_block' | 'critical';
  resource_type: string;
  resource_id?: string | null;
  outcome: 'allowed' | 'denied' | 'succeeded' | 'failed';
  client_ip?: string | null;
  request_id?: string | null;
  metadata_json: string;
  created_at: string;
}

export interface ProblemDetail {
  type?: string;
  title?: string;
  status?: number;
  code?: string;
  detail?: string;
  request_id?: string;
  audit_event_id?: string;
  timestamp?: string;
  error?: string;
}

export interface MergeStackResponse {
  stack_id: string;
  merge_commit_sha: string;
  merged_jj_change_ids: string[];
  trunk_branch: string;
  jj_op_id: string;
}

export interface RebasedChangeSummary {
  change_id: string;
  jj_change_id: string;
  new_revision_id?: string;
  new_revision_no: number;
  commit_changed: boolean;
  tree_changed: boolean;
  approval_preserved: boolean;
  conflict_state: ConflictState;
  conflict_files?: string[];
  outdated_comments_count: number;
}

export interface RebaseStackResult {
  stack_id: string;
  new_base_commit_sha?: string;
  jj_op_id?: string;
  has_conflicts: boolean;
  outdated_comments_total: number;
  changes: RebasedChangeSummary[];
}

export interface MirrorSyncResponse {
  updated: boolean;
  diverged?: boolean;
  old_head_sha?: string;
  new_head_sha?: string;
  jj_op_id?: string;
}

export interface MirrorPushResponse {
  pushed?: boolean;
  local_branch?: string;
  upstream_branch?: string;
  provider?: string;
  branch_name?: string;
  base_branch?: string;
  head_commit_sha?: string;
  pr_number?: number;
  pr_url?: string;
  action?: string;
  commit_status_posted?: boolean;
}

// --- Organizations, Teams & Repo Access ---

export interface Organization {
  org_id: string;
  slug: string;
  display_name: string;
  description: string;
  policy_json: string;
  created_by_user_id: string;
  created_at: string;
  updated_at: string;
}

export interface OrgMember {
  org_id: string;
  user_id: string;
  role: OrgRole;
  created_at: string;
}

export interface Team {
  team_id: string;
  org_id: string;
  slug: string;
  name: string;
  description: string;
  parent_team_id?: string | null;
  created_at: string;
  updated_at: string;
}

export interface TeamMember {
  team_id: string;
  user_id: string;
  role: TeamRole;
  created_at: string;
}

export interface RepoCollaborator {
  repo_id: string;
  user_id: string;
  permission: RepoPermission;
  created_at: string;
  updated_at: string;
}

export interface RepoTeamAccess {
  repo_id: string;
  team_id: string;
  permission: RepoPermission;
  created_at: string;
  updated_at: string;
}

// --- Code Browser, Refs, Search & Repo Memory ---

export interface TreeEntry {
  name: string;
  path: string;
  type: 'blob' | 'tree' | 'commit' | string;
  mode: string;
  sha: string;
  size: number;
}

export interface TreeResponse {
  ref: string;
  path: string;
  entries: TreeEntry[];
}

export interface FileBlob {
  path: string;
  ref: string;
  sha: string;
  size: number;
  is_binary: boolean;
  content: string;
  truncated: boolean;
}

export interface BlameLine {
  line_no: number;
  orig_line_no: number;
  commit_sha: string;
  author_name: string;
  author_email: string;
  authored_at: string;
  summary: string;
  content: string;
}

export interface BlameResponse {
  ref: string;
  path: string;
  lines: BlameLine[];
}

export interface CommitInfo {
  sha: string;
  parents: string[];
  author_name: string;
  author_email: string;
  authored_at: string;
  subject: string;
  body: string;
}

export interface CommitsResponse {
  ref: string;
  path: string;
  limit: number;
  offset: number;
  items: CommitInfo[];
}

export interface BranchInfo {
  name: string;
  commit_sha: string;
  is_default: boolean;
  subject?: string;
  author?: string;
  updated_at?: string;
}

export interface TagInfo {
  name: string;
  object_sha: string;
  commit_sha: string;
  is_annotated: boolean;
  message?: string;
  tagger_name?: string;
  tagger_email?: string;
  tagged_at?: string;
}

export interface CompareResult {
  base_sha: string;
  head_sha: string;
  merge_base?: string;
  ahead_by: number;
  behind_by: number;
  commits: CommitInfo[];
  files: DiffFile[];
  unified_diff: string;
  truncated?: boolean;
}

export interface CodeOwnerRule {
  line_number: number;
  pattern: string;
  owners: string[];
}

export interface CodeOwnersResponse {
  found: boolean;
  ref: string;
  path: string;
  rules: CodeOwnerRule[];
  matches: Record<string, string[]>;
  required_owners: string[];
}

export interface AgentsMDResponse {
  tree_sha?: string;
  ref?: string;
  path: string;
  content: string;
  trust_tier?: string;
  estimated_tokens?: number;
  truncated?: boolean;
}

export interface LexicalMatch {
  path: string;
  line: number;
  snippet: string;
  trust_tier: string;
}

export interface LexicalSearchResult {
  tree_sha: string;
  estimated_tokens: number;
  truncated: boolean;
  total_matches_estimate: number;
  matches: LexicalMatch[];
}

export interface RepoMemoryEntry {
  memory_id: string;
  repo_id: string;
  key: string;
  category: string;
  content: string;
  source_run_id?: string;
  updated_by?: string;
  created_at: string;
  updated_at: string;
}

// --- Releases & Assets ---

export interface ReleaseAsset {
  asset_id: string;
  release_id: string;
  repo_id: string;
  name: string;
  content_type: string;
  size_bytes: number;
  blob_sha256: string;
  download_count: number;
  created_at: string;
}

export interface Release {
  release_id: string;
  repo_id: string;
  tag_name: string;
  target_commitish: string;
  name: string;
  body_markdown: string;
  is_draft: boolean;
  is_prerelease: boolean;
  is_immutable: boolean;
  attestation_blob_sha256?: string;
  created_by_user_id: string;
  published_at?: string | null;
  created_at: string;
  updated_at: string;
  assets?: ReleaseAsset[];
}

export interface LockReleaseResponse extends Release {
  attestation_format?: string;
  key_id?: string;
}

// --- Outbound Webhooks & Notifications & SSE ---

export interface OutboundWebhook {
  webhook_id: string;
  repo_id: string;
  url: string;
  events: string[];
  is_active: boolean;
  created_by_user_id: string;
  created_at: string;
  updated_at: string;
}

export interface WebhookDelivery {
  delivery_id: string;
  webhook_id: string;
  repo_id: string;
  event_type: string;
  payload_json: string;
  status_code: number;
  response_body: string;
  attempt_count: number;
  delivered_at?: string | null;
  error_message?: string;
  created_at: string;
}

export interface Notification {
  notification_id: string;
  user_id: string;
  repo_id?: string | null;
  kind: string;
  title: string;
  body: string;
  target_type: string;
  target_id: string;
  is_read: boolean;
  read_at?: string | null;
  created_at: string;
}

export interface NotificationsResponse {
  items: Notification[];
  next_cursor: string | null;
  unread_count: number;
}

export interface SSEEvent {
  id: string;
  type: string;
  repo_id?: string;
  user_id?: string;
  timestamp: string;
  payload?: Record<string, unknown>;
}

// --- Platform Directory, Global Search, Profiles, Mission Control & Best-of-N ---

export type RepoListSort = 'updated' | 'name' | 'stacks';
export type GlobalSearchType = 'all' | 'repos' | 'code' | 'stacks' | 'intents' | 'orgs' | 'users';

export interface RepoListParams {
  q?: string;
  visibility?: 'public' | 'internal' | 'private' | '';
  org?: string;
  owner?: string;
  archived?: boolean | 'true' | 'false' | '';
  sort?: RepoListSort | '';
  limit?: number;
  offset?: number;
  cursor?: string;
}

export interface RepoSummary extends Repository {
  owner_username: string;
  org_slug?: string;
  org_display_name?: string;
  open_stacks_count: number;
  pending_intents_count: number;
  active_tokens_count: number;
  tainted_tokens_count: number;
  releases_count: number;
  collaborator_count: number;
}

export interface CodeSearchHit {
  repo_id: string;
  repo_slug: string;
  path: string;
  line_number: number;
  line: string;
  ref: string;
}

export interface StackSearchHit extends ChangeStack {
  repo_slug: string;
  owner_username: string;
  operator_username?: string;
  change_count: number;
}

export interface IntentSearchHit extends Intent {
  repo_slug: string;
  linked_stacks_count: number;
}

export interface OrgSummary extends Organization {
  member_count: number;
  team_count: number;
  repo_count: number;
  my_role?: OrgRole;
}

export interface UserSummary extends User {
  status: 'active' | 'disabled' | string;
  ssh_key_count: number;
  owned_repos_count: number;
  org_count: number;
}

export interface GlobalSearchCounts {
  repos: number;
  code: number;
  stacks: number;
  intents: number;
  orgs: number;
  users: number;
}

export interface GlobalSearchResponse {
  query: string;
  counts: GlobalSearchCounts;
  repositories: RepoSummary[];
  code: CodeSearchHit[];
  stacks: StackSearchHit[];
  intents: IntentSearchHit[];
  organizations: OrgSummary[];
  users: UserSummary[];
}

export interface OrganizationMembershipView {
  org_id: string;
  slug: string;
  display_name: string;
  description: string;
  role: OrgRole;
  member_count: number;
  repo_count: number;
  joined_at: string;
}

export interface TeamMembershipView {
  team_id: string;
  org_id: string;
  org_slug: string;
  slug: string;
  name: string;
  description: string;
  role: TeamRole;
  joined_at: string;
}

export interface UserProfileResponse {
  user: UserSummary;
  ssh_key_count: number;
  organizations: OrganizationMembershipView[];
  teams: TeamMembershipView[];
  repositories: RepoSummary[];
}

export interface MissionControlSummary {
  total_repos: number;
  total_orgs: number;
  active_agents: number;
  active_vsc_tokens: number;
  tainted_tokens: number;
  pending_hitl1: number;
  pending_hitl2: number;
  runs_24h: number;
  tokens_24h: number;
  cost_24h_usd: number;
  verifications_passed_24h: number;
  verifications_failed_24h: number;
}

export interface MissionIntentItem extends Intent {
  repo_slug: string;
  linked_stacks_count: number;
}

export interface MissionStackItem extends ChangeStack {
  repo_slug: string;
  change_count: number;
  approved_count: number;
  verified_passed_count: number;
  has_conflicts: boolean;
  tainted: boolean;
  intent_title?: string;
}

export interface MissionTokenItem {
  id: string;
  token_hint: string;
  repo_id: string;
  repo_slug: string;
  intent_id?: string | null;
  agent_identity_id: string;
  agent_name: string;
  agent_slug: string;
  operator_id: string;
  operator_username: string;
  scopes: string[];
  spent_cost_usd: number;
  used_tokens: number;
  max_tokens?: number | null;
  max_cost_usd?: number | null;
  taint_state: TaintState;
  tainted_at?: string | null;
  taint_reason?: string | null;
  expires_at: string;
  last_used_at?: string | null;
  created_at: string;
}

export interface MissionAgentRunItem extends AgentRun {
  repo_slug: string;
  agent_name: string;
  agent_slug: string;
}

export interface MissionControlResponse {
  summary: MissionControlSummary;
  pending_plan_intents: MissionIntentItem[];
  pending_review_stacks: MissionStackItem[];
  active_capability_tokens: MissionTokenItem[];
  recent_agent_runs: MissionAgentRunItem[];
  registered_agents: AgentIdentity[];
  recent_audit_events: AuditEvent[];
}

export interface BestOfNCandidate {
  stack: ChangeStack;
  change_count: number;
  total_additions: number;
  total_deletions: number;
  has_conflicts: boolean;
  tainted: boolean;
  reviews_approved: number;
  reviews_changes_requested: number;
  verify_status: VerificationStatus;
  tests_passed: number;
  tests_failed: number;
  coverage_line_rate?: number | null;
  coverage_delta?: number | null;
  sarif_errors: number;
  sarif_warnings: number;
  dsse_verified: boolean;
  total_tokens: number;
  total_cost_usd: number;
  duration_ms: number;
  agent_models: string[];
}

export interface CompareStacksResponse {
  intent: Intent;
  candidates: BestOfNCandidate[];
}
