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

export interface HealthzResponse {
  status: string;
  service?: string;
  schema_version?: number;
  sqlite_wal?: string;
  jj_version?: string;
  git_version?: string;
  timestamp?: string;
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
}

export interface Repository {
  id: string;
  owner_id: string;
  owner_slug: string;
  name: string;
  description: string;
  visibility: 'public' | 'internal' | 'private';
  default_branch: string;
  storage_rel_path?: string;
  agents_md_sha256?: string | null;
  agents_md_cached?: string;
  policy_json: string;
  mirror_enabled: boolean;
  mirror_upstream_url?: string | null;
  mirror_auth_kind?: string;
  mirror_auth_ref?: string | null;
  mirror_interval_sec?: number;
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
  taint_state: TaintState;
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
  head_jj_change_id?: string | null;
  merge_commit_sha?: string | null;
  merged_by_user_id?: string | null;
  merged_at?: string | null;
  needs_rebase?: boolean;
  behind_trunk_count?: number;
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
  created_at: string;
  updated_at: string;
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
  attestation_format?: string;
  attestation_blob_sha256?: string | null;
  external_run_url?: string | null;
  created_at?: string;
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

export interface MirrorSyncResponse {
  updated: boolean;
  diverged?: boolean;
  old_head_sha?: string;
  new_head_sha?: string;
  jj_op_id?: string;
}
