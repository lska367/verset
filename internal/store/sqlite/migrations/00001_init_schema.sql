-- +goose Up
-- Verset Phase 1 (v0.1) Canonical SQLite Schema (14 tables + append-only triggers).
-- Connection-level PRAGMAs (journal_mode=WAL, foreign_keys=ON, busy_timeout, synchronous=NORMAL)
-- are enforced non-transactionally by internal/store/sqlite.Open prior to running migrations.

-- 1. users: Human operators, maintainers, and reviewers.
CREATE TABLE users (
    id                   TEXT PRIMARY KEY,
    username             TEXT NOT NULL UNIQUE,
    email                TEXT NOT NULL UNIQUE,
    display_name         TEXT NOT NULL,
    password_hash        TEXT,
    role                 TEXT NOT NULL DEFAULT 'member'
                         CHECK (role IN ('admin', 'member', 'viewer')),
    is_active            INTEGER NOT NULL DEFAULT 1
                         CHECK (is_active IN (0, 1)),
    ssh_public_keys_json TEXT NOT NULL DEFAULT '[]',
    created_at           TEXT NOT NULL,
    updated_at           TEXT NOT NULL
);

CREATE INDEX idx_users_active_role
    ON users (is_active, role);

-- 2. agent_identities: First-class registered AI agent identities.
CREATE TABLE agent_identities (
    id              TEXT PRIMARY KEY,
    owner_user_id   TEXT REFERENCES users(id) ON DELETE SET NULL,
    slug            TEXT NOT NULL UNIQUE,
    display_name    TEXT NOT NULL,
    agent_kind      TEXT NOT NULL
                    CHECK (agent_kind IN ('local_cli', 'ide_agent', 'cloud_runner', 'review_bot', 'healer', 'external_a2a')),
    runtime_family  TEXT NOT NULL DEFAULT 'unknown',
    default_model   TEXT,
    agent_card_json TEXT NOT NULL DEFAULT '{}',
    public_key_pem  TEXT,
    is_active       INTEGER NOT NULL DEFAULT 1
                    CHECK (is_active IN (0, 1)),
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

CREATE INDEX idx_agent_identities_owner
    ON agent_identities (owner_user_id, is_active);

CREATE INDEX idx_agent_identities_kind
    ON agent_identities (agent_kind, is_active);

-- 3. repositories: Repository metadata, policy configuration, and mirror state.
CREATE TABLE repositories (
    id                    TEXT PRIMARY KEY,
    owner_id              TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    owner_slug            TEXT NOT NULL,
    name                  TEXT NOT NULL,
    description           TEXT NOT NULL DEFAULT '',
    visibility            TEXT NOT NULL DEFAULT 'private'
                          CHECK (visibility IN ('public', 'internal', 'private')),
    default_branch        TEXT NOT NULL DEFAULT 'main',
    storage_rel_path      TEXT NOT NULL UNIQUE,
    agents_md_sha256      TEXT,
    agents_md_cached      TEXT NOT NULL DEFAULT '',
    policy_json           TEXT NOT NULL DEFAULT '{}',
    mirror_enabled        INTEGER NOT NULL DEFAULT 0
                          CHECK (mirror_enabled IN (0, 1)),
    mirror_upstream_url   TEXT,
    mirror_auth_kind      TEXT NOT NULL DEFAULT 'none'
                          CHECK (mirror_auth_kind IN ('none', 'https_token_env', 'ssh_key_path')),
    mirror_auth_ref       TEXT,
    mirror_interval_sec   INTEGER NOT NULL DEFAULT 0
                          CHECK (mirror_interval_sec >= 0),
    mirror_last_synced_at TEXT,
    mirror_last_status    TEXT NOT NULL DEFAULT 'never'
                          CHECK (mirror_last_status IN ('never', 'syncing', 'ok', 'failed')),
    mirror_last_error     TEXT,
    head_commit_sha       TEXT,
    jj_last_op_id         TEXT,
    is_archived           INTEGER NOT NULL DEFAULT 0
                          CHECK (is_archived IN (0, 1)),
    created_at            TEXT NOT NULL,
    updated_at            TEXT NOT NULL,
    UNIQUE (owner_id, name),
    UNIQUE (owner_slug, name)
);

CREATE INDEX idx_repositories_mirror_sync
    ON repositories (mirror_enabled, mirror_last_status, mirror_last_synced_at)
    WHERE mirror_enabled = 1;

-- 4. intents: Task specs and HITL-1 Plan Gate snapshots.
CREATE TABLE intents (
    id                        TEXT PRIMARY KEY,
    repo_id                   TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    sequence_no               INTEGER NOT NULL CHECK (sequence_no >= 1),
    title                     TEXT NOT NULL,
    spec_markdown             TEXT NOT NULL DEFAULT '',
    origin_kind               TEXT NOT NULL DEFAULT 'web_ui'
                              CHECK (origin_kind IN ('web_ui', 'mcp', 'external_issue', 'spec_file', 'implicit_git_push')),
    external_ref              TEXT,
    status                    TEXT NOT NULL DEFAULT 'draft'
                              CHECK (status IN ('draft', 'plan_pending', 'plan_approved', 'in_progress', 'completed', 'abandoned')),
    plan_markdown             TEXT NOT NULL DEFAULT '',
    plan_structured_json      TEXT NOT NULL DEFAULT '{}',
    plan_digest_sha256        TEXT,
    plan_version              INTEGER NOT NULL DEFAULT 0 CHECK (plan_version >= 0),
    created_by_user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    assigned_agent_id         TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    plan_proposed_by_agent_id TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    plan_proposed_at          TEXT,
    plan_approved_by_user_id  TEXT REFERENCES users(id) ON DELETE RESTRICT,
    plan_approved_at          TEXT,
    acceptance_criteria_json  TEXT NOT NULL DEFAULT '[]',
    is_tainted                INTEGER NOT NULL DEFAULT 0
                              CHECK (is_tainted IN (0, 1)),
    completed_at              TEXT,
    created_at                TEXT NOT NULL,
    updated_at                TEXT NOT NULL,
    UNIQUE (repo_id, sequence_no),
    CHECK (
        status != 'plan_approved'
        OR (plan_approved_by_user_id IS NOT NULL AND plan_approved_at IS NOT NULL)
    )
);

CREATE INDEX idx_intents_repo_status
    ON intents (repo_id, status, updated_at DESC);

CREATE INDEX idx_intents_assigned_agent
    ON intents (assigned_agent_id, status)
    WHERE assigned_agent_id IS NOT NULL;

-- 5. capability_tokens: Scoped capability tokens (vsc_*) and human CLI PATs (vsp_*).
CREATE TABLE capability_tokens (
    id                       TEXT PRIMARY KEY,
    token_kind               TEXT NOT NULL DEFAULT 'agent_capability'
                             CHECK (token_kind IN ('agent_capability', 'human_cli_pat')),
    token_prefix             TEXT NOT NULL
                             CHECK (token_prefix IN ('vsc_', 'vsp_')),
    token_hint               TEXT NOT NULL,
    token_hash               TEXT NOT NULL UNIQUE,
    operator_id              TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_identity_id        TEXT REFERENCES agent_identities(id) ON DELETE CASCADE,
    repo_id                  TEXT REFERENCES repositories(id) ON DELETE CASCADE,
    intent_id                TEXT REFERENCES intents(id) ON DELETE SET NULL,
    scopes_json              TEXT NOT NULL DEFAULT '["read:repo","write:changes"]',
    write_path_globs_json    TEXT NOT NULL DEFAULT '["**"]',
    deny_path_globs_json     TEXT NOT NULL DEFAULT '[".git/**",".jj/**",".verset/**",".forge/**",".github/workflows/**",".gitlab-ci.yml","AGENTS.md"]',
    allowed_branches_json    TEXT NOT NULL DEFAULT '[]',
    egress_policy_json       TEXT NOT NULL DEFAULT '{"mode":"deny_all","allowlist":[]}',
    max_cost_usd             REAL CHECK (max_cost_usd IS NULL OR max_cost_usd >= 0),
    max_tokens               INTEGER CHECK (max_tokens IS NULL OR max_tokens >= 0),
    max_verification_runs    INTEGER CHECK (max_verification_runs IS NULL OR max_verification_runs >= 0),
    max_concurrent_sandboxes INTEGER NOT NULL DEFAULT 1
                             CHECK (max_concurrent_sandboxes >= 0),
    taint_state              TEXT NOT NULL DEFAULT 'clean'
                             CHECK (taint_state IN ('clean', 'tainted', 'quarantined')),
    tainted_at               TEXT,
    taint_reason             TEXT,
    expires_at               TEXT NOT NULL,
    revoked_at               TEXT,
    last_used_at             TEXT,
    created_at               TEXT NOT NULL,
    CHECK (
        (token_kind = 'agent_capability' AND token_prefix = 'vsc_' AND agent_identity_id IS NOT NULL AND repo_id IS NOT NULL)
        OR
        (token_kind = 'human_cli_pat' AND token_prefix = 'vsp_' AND agent_identity_id IS NULL)
    )
);

CREATE INDEX idx_capability_tokens_binding
    ON capability_tokens (operator_id, agent_identity_id, repo_id)
    WHERE revoked_at IS NULL;

CREATE INDEX idx_capability_tokens_repo_intent
    ON capability_tokens (repo_id, intent_id, taint_state)
    WHERE revoked_at IS NULL;

CREATE INDEX idx_capability_tokens_expires
    ON capability_tokens (expires_at)
    WHERE revoked_at IS NULL;

-- 6. change_stacks: Ordered change stacks (1:N under intents with Best-of-N reservation).
CREATE TABLE change_stacks (
    id                TEXT PRIMARY KEY,
    repo_id           TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    intent_id         TEXT REFERENCES intents(id) ON DELETE SET NULL,
    sequence_no       INTEGER NOT NULL CHECK (sequence_no >= 1),
    title             TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    target_branch     TEXT NOT NULL DEFAULT 'main',
    base_commit_sha   TEXT NOT NULL,
    status            TEXT NOT NULL DEFAULT 'open'
                      CHECK (status IN ('open', 'merging', 'merged', 'closed')),
    source_kind       TEXT NOT NULL DEFAULT 'git_push'
                      CHECK (source_kind IN ('git_push', 'agit', 'jj_sync', 'mcp', 'mirror')),
    source_ref        TEXT,
    operator_id       TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    is_selected       INTEGER NOT NULL DEFAULT 1
                      CHECK (is_selected IN (0, 1)),
    rank              INTEGER CHECK (rank IS NULL OR rank >= 1),
    head_jj_change_id TEXT,
    merge_commit_sha  TEXT,
    merged_by_user_id TEXT REFERENCES users(id) ON DELETE RESTRICT,
    merged_at         TEXT,
    closed_at         TEXT,
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL,
    UNIQUE (repo_id, sequence_no)
);

CREATE INDEX idx_change_stacks_repo_status
    ON change_stacks (repo_id, status, updated_at DESC);

CREATE INDEX idx_change_stacks_intent_rank
    ON change_stacks (intent_id, is_selected DESC, rank ASC, created_at ASC)
    WHERE intent_id IS NOT NULL;

CREATE INDEX idx_change_stacks_repo_source_ref
    ON change_stacks (repo_id, source_ref, status)
    WHERE source_ref IS NOT NULL;

-- 7. changes: Atomic changes anchored by immutable repo-scoped jj_change_id.
CREATE TABLE changes (
    id                         TEXT PRIMARY KEY,
    repo_id                    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    stack_id                   TEXT NOT NULL REFERENCES change_stacks(id) ON DELETE CASCADE,
    jj_change_id               TEXT NOT NULL,
    parent_change_id           TEXT REFERENCES changes(id) ON DELETE SET NULL,
    position                   INTEGER NOT NULL CHECK (position >= 1),
    title                      TEXT NOT NULL,
    description                TEXT NOT NULL DEFAULT '',
    current_revision_id        TEXT REFERENCES change_revisions(id) ON DELETE SET NULL,
    current_revision_no        INTEGER NOT NULL DEFAULT 0 CHECK (current_revision_no >= 0),
    current_commit_sha         TEXT NOT NULL DEFAULT '',
    current_tree_sha           TEXT NOT NULL DEFAULT '',
    conflict_state             TEXT NOT NULL DEFAULT 'clean'
                               CHECK (conflict_state IN ('clean', 'conflicted')),
    conflict_paths_json        TEXT NOT NULL DEFAULT '[]',
    review_state               TEXT NOT NULL DEFAULT 'pending'
                               CHECK (review_state IN ('pending', 'changes_requested', 'approved', 'merged')),
    latest_verification_status TEXT NOT NULL DEFAULT 'pending'
                               CHECK (latest_verification_status IN ('pending', 'passed', 'failed', 'flaky')),
    operator_id                TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id          TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    tainted_origin             INTEGER NOT NULL DEFAULT 0 CHECK (tainted_origin IN (0, 1)),
    additions                  INTEGER NOT NULL DEFAULT 0 CHECK (additions >= 0),
    deletions                  INTEGER NOT NULL DEFAULT 0 CHECK (deletions >= 0),
    files_changed              INTEGER NOT NULL DEFAULT 0 CHECK (files_changed >= 0),
    merged_at                  TEXT,
    created_at                 TEXT NOT NULL,
    updated_at                 TEXT NOT NULL,
    UNIQUE (repo_id, jj_change_id)
);

CREATE INDEX idx_changes_stack_position
    ON changes (stack_id, position ASC);

CREATE INDEX idx_changes_parent
    ON changes (parent_change_id)
    WHERE parent_change_id IS NOT NULL;

CREATE INDEX idx_changes_repo_review_state
    ON changes (repo_id, review_state, conflict_state);

CREATE INDEX idx_changes_operator_agent
    ON changes (operator_id, agent_identity_id);

-- 8. agent_runs: Agent execution sessions and OTel GenAI / Agent Trace metadata.
CREATE TABLE agent_runs (
    id                     TEXT PRIMARY KEY,
    repo_id                TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    intent_id              TEXT REFERENCES intents(id) ON DELETE SET NULL,
    stack_id               TEXT REFERENCES change_stacks(id) ON DELETE SET NULL,
    change_id              TEXT REFERENCES changes(id) ON DELETE SET NULL,
    operator_id            TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id      TEXT NOT NULL REFERENCES agent_identities(id) ON DELETE RESTRICT,
    capability_token_id    TEXT REFERENCES capability_tokens(id) ON DELETE SET NULL,
    otel_trace_id          TEXT,
    otel_root_span_id      TEXT,
    gen_ai_provider        TEXT NOT NULL DEFAULT 'unknown',
    gen_ai_request_model   TEXT NOT NULL DEFAULT 'unknown',
    gen_ai_response_model  TEXT,
    status                 TEXT NOT NULL DEFAULT 'running'
                           CHECK (status IN ('planning', 'running', 'waiting_hitl', 'completed', 'failed', 'aborted')),
    input_tokens           INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens          INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens      INTEGER NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cost_usd               REAL NOT NULL DEFAULT 0.0 CHECK (cost_usd >= 0.0),
    duration_ms            INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    prompt_digest_sha256   TEXT,
    trajectory_format      TEXT NOT NULL DEFAULT 'otel_genai_jsonl'
                           CHECK (trajectory_format IN ('otel_genai_jsonl', 'agent_trace_json', 'raw_text')),
    trajectory_blob_sha256 TEXT,
    trajectory_size_bytes  INTEGER NOT NULL DEFAULT 0 CHECK (trajectory_size_bytes >= 0),
    agent_trace_json       TEXT NOT NULL DEFAULT '{}',
    summary_text           TEXT NOT NULL DEFAULT '',
    error_message          TEXT,
    started_at             TEXT NOT NULL,
    ended_at               TEXT,
    created_at             TEXT NOT NULL,
    updated_at             TEXT NOT NULL
);

CREATE INDEX idx_agent_runs_repo_status
    ON agent_runs (repo_id, status, started_at DESC);

CREATE INDEX idx_agent_runs_change
    ON agent_runs (change_id, started_at DESC)
    WHERE change_id IS NOT NULL;

CREATE INDEX idx_agent_runs_intent_stack
    ON agent_runs (intent_id, stack_id);

CREATE INDEX idx_agent_runs_otel_trace
    ON agent_runs (otel_trace_id)
    WHERE otel_trace_id IS NOT NULL;

CREATE INDEX idx_agent_runs_trajectory_blob
    ON agent_runs (trajectory_blob_sha256)
    WHERE trajectory_blob_sha256 IS NOT NULL;

-- 9. change_revisions: Immutable revision snapshots per Change across rebases/amends.
CREATE TABLE change_revisions (
    id                      TEXT PRIMARY KEY,
    repo_id                 TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    change_id               TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    revision_no             INTEGER NOT NULL CHECK (revision_no >= 1),
    commit_sha              TEXT NOT NULL,
    tree_sha                TEXT NOT NULL,
    parent_commit_shas_json TEXT NOT NULL DEFAULT '[]',
    jj_op_id                TEXT,
    operator_id             TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    agent_identity_id       TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    agent_run_id            TEXT REFERENCES agent_runs(id) ON DELETE SET NULL,
    change_source           TEXT NOT NULL DEFAULT 'git_push'
                            CHECK (change_source IN ('git_push', 'agit', 'jj_sync', 'mcp', 'server_rebase', 'mirror_sync')),
    conflict_state          TEXT NOT NULL DEFAULT 'clean'
                            CHECK (conflict_state IN ('clean', 'conflicted')),
    is_divergent            INTEGER NOT NULL DEFAULT 0 CHECK (is_divergent IN (0, 1)),
    tainted_origin          INTEGER NOT NULL DEFAULT 0 CHECK (tainted_origin IN (0, 1)),
    commit_message          TEXT NOT NULL DEFAULT '',
    touched_paths_json      TEXT NOT NULL DEFAULT '[]',
    provenance_json         TEXT NOT NULL DEFAULT '{}',
    created_at              TEXT NOT NULL,
    UNIQUE (change_id, revision_no)
);

CREATE INDEX idx_change_revisions_repo_commit
    ON change_revisions (repo_id, commit_sha);

CREATE INDEX idx_change_revisions_change_tree
    ON change_revisions (change_id, tree_sha);

CREATE INDEX idx_change_revisions_agent_run
    ON change_revisions (agent_run_id)
    WHERE agent_run_id IS NOT NULL;

CREATE INDEX idx_change_revisions_jj_op
    ON change_revisions (repo_id, jj_op_id)
    WHERE jj_op_id IS NOT NULL;

-- 10. review_decisions: Review verdicts with hard Author/Approver isolation constraint.
CREATE TABLE review_decisions (
    id                         TEXT PRIMARY KEY,
    repo_id                    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    change_id                  TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    change_revision_id         TEXT NOT NULL REFERENCES change_revisions(id) ON DELETE CASCADE,
    reviewer_user_id           TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reviewer_agent_id          TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    decision                   TEXT NOT NULL
                               CHECK (decision IN ('approved', 'changes_requested', 'commented')),
    approved_tree_sha          TEXT NOT NULL,
    acknowledge_tainted_origin INTEGER NOT NULL DEFAULT 0 CHECK (acknowledge_tainted_origin IN (0, 1)),
    body                       TEXT NOT NULL DEFAULT '',
    is_superseded              INTEGER NOT NULL DEFAULT 0 CHECK (is_superseded IN (0, 1)),
    created_at                 TEXT NOT NULL,
    updated_at                 TEXT NOT NULL,
    CHECK (reviewer_agent_id IS NULL OR decision != 'approved')
);

CREATE INDEX idx_review_decisions_change_active
    ON review_decisions (change_id, is_superseded, decision, approved_tree_sha);

CREATE INDEX idx_review_decisions_reviewer
    ON review_decisions (reviewer_user_id, created_at DESC);

CREATE UNIQUE INDEX uq_review_decisions_active_human
    ON review_decisions (change_id, reviewer_user_id)
    WHERE reviewer_agent_id IS NULL AND is_superseded = 0;

CREATE UNIQUE INDEX uq_review_decisions_active_agent
    ON review_decisions (change_id, reviewer_agent_id)
    WHERE reviewer_agent_id IS NOT NULL AND is_superseded = 0;

-- 11. review_comments: Line-anchored threaded review comments immune to rebases.
CREATE TABLE review_comments (
    id                  TEXT PRIMARY KEY,
    repo_id             TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    change_id           TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    change_revision_id  TEXT NOT NULL REFERENCES change_revisions(id) ON DELETE CASCADE,
    parent_comment_id   TEXT REFERENCES review_comments(id) ON DELETE CASCADE,
    author_user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    author_agent_id     TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    file_path           TEXT,
    line_start          INTEGER CHECK (line_start IS NULL OR line_start >= 1),
    line_end            INTEGER CHECK (line_end IS NULL OR (line_start IS NOT NULL AND line_end >= line_start)),
    side                TEXT CHECK (side IS NULL OR side IN ('base', 'head')),
    anchor_hunk_hash    TEXT,
    body_markdown       TEXT NOT NULL,
    severity            TEXT NOT NULL DEFAULT 'info'
                        CHECK (severity IN ('info', 'suggestion', 'blocking')),
    status              TEXT NOT NULL DEFAULT 'open'
                        CHECK (status IN ('open', 'resolved', 'outdated')),
    resolved_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
    resolved_at         TEXT,
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL
);

CREATE INDEX idx_review_comments_change_status
    ON review_comments (change_id, status, created_at ASC);

CREATE INDEX idx_review_comments_revision
    ON review_comments (change_revision_id);

CREATE INDEX idx_review_comments_parent
    ON review_comments (parent_comment_id)
    WHERE parent_comment_id IS NOT NULL;

-- 12. verification_bundles: Reproducible verification proof tied to (change_id, tree_sha).
CREATE TABLE verification_bundles (
    id                      TEXT PRIMARY KEY,
    repo_id                 TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    stack_id                TEXT NOT NULL REFERENCES change_stacks(id) ON DELETE CASCADE,
    change_id               TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    change_revision_id      TEXT NOT NULL REFERENCES change_revisions(id) ON DELETE CASCADE,
    intent_id               TEXT REFERENCES intents(id) ON DELETE SET NULL,
    agent_run_id            TEXT REFERENCES agent_runs(id) ON DELETE SET NULL,
    commit_sha              TEXT NOT NULL,
    tree_sha                TEXT NOT NULL,
    runner_kind             TEXT NOT NULL
                            CHECK (runner_kind IN ('rootless_container', 'dagger', 'external_webhook')),
    status                  TEXT NOT NULL DEFAULT 'pending'
                            CHECK (status IN ('pending', 'passed', 'failed', 'flaky')),
    triggered_by_user_id    TEXT REFERENCES users(id) ON DELETE SET NULL,
    triggered_by_agent_id   TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    environment_digest      TEXT NOT NULL DEFAULT '',
    network_policy          TEXT NOT NULL DEFAULT 'none'
                            CHECK (network_policy IN ('none', 'allowlist_proxy')),
    command_json            TEXT NOT NULL DEFAULT '[]',
    dagger_cache_hit        INTEGER NOT NULL DEFAULT 0 CHECK (dagger_cache_hit IN (0, 1)),
    exit_code               INTEGER,
    duration_ms             INTEGER CHECK (duration_ms IS NULL OR duration_ms >= 0),
    tests_total             INTEGER NOT NULL DEFAULT 0 CHECK (tests_total >= 0),
    tests_passed            INTEGER NOT NULL DEFAULT 0 CHECK (tests_passed >= 0),
    tests_failed            INTEGER NOT NULL DEFAULT 0 CHECK (tests_failed >= 0),
    tests_skipped           INTEGER NOT NULL DEFAULT 0 CHECK (tests_skipped >= 0),
    coverage_delta_pct      REAL,
    flaky_tests_json        TEXT NOT NULL DEFAULT '[]',
    sast_summary_json       TEXT NOT NULL DEFAULT '{}',
    stdout_blob_sha256      TEXT,
    stdout_size_bytes       INTEGER NOT NULL DEFAULT 0 CHECK (stdout_size_bytes >= 0),
    stderr_blob_sha256      TEXT,
    stderr_size_bytes       INTEGER NOT NULL DEFAULT 0 CHECK (stderr_size_bytes >= 0),
    artifacts_json          TEXT NOT NULL DEFAULT '[]',
    attestation_format      TEXT NOT NULL DEFAULT 'none'
                            CHECK (attestation_format IN ('none', 'in-toto-dsse-v1')),
    attestation_blob_sha256 TEXT,
    external_run_url        TEXT,
    started_at              TEXT,
    finished_at             TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL
);

CREATE INDEX idx_verification_bundles_change_tree
    ON verification_bundles (change_id, tree_sha, created_at DESC, id DESC);

CREATE INDEX idx_verification_bundles_stack_status
    ON verification_bundles (stack_id, status, created_at DESC);

CREATE INDEX idx_verification_bundles_stdout_blob
    ON verification_bundles (stdout_blob_sha256)
    WHERE stdout_blob_sha256 IS NOT NULL;

CREATE INDEX idx_verification_bundles_stderr_blob
    ON verification_bundles (stderr_blob_sha256)
    WHERE stderr_blob_sha256 IS NOT NULL;

CREATE INDEX idx_verification_bundles_attest_blob
    ON verification_bundles (attestation_blob_sha256)
    WHERE attestation_blob_sha256 IS NOT NULL;

-- 13. context_snapshots: Incremental Tree-sitter Repo Map and Repo Memory snapshots.
CREATE TABLE context_snapshots (
    id                   TEXT PRIMARY KEY,
    repo_id              TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    branch_name          TEXT NOT NULL DEFAULT 'main',
    commit_sha           TEXT NOT NULL,
    tree_sha             TEXT NOT NULL,
    index_kind           TEXT NOT NULL
                         CHECK (index_kind IN ('tree_sitter_repomap', 'repo_memory', 'scip_graph', 'zoekt_shard')),
    status               TEXT NOT NULL DEFAULT 'ready'
                         CHECK (status IN ('building', 'ready', 'failed', 'stale')),
    token_budget         INTEGER NOT NULL DEFAULT 1500 CHECK (token_budget >= 0),
    token_count          INTEGER NOT NULL DEFAULT 0 CHECK (token_count >= 0),
    file_count           INTEGER NOT NULL DEFAULT 0 CHECK (file_count >= 0),
    symbol_count         INTEGER NOT NULL DEFAULT 0 CHECK (symbol_count >= 0),
    summary_inline       TEXT NOT NULL DEFAULT '',
    snapshot_blob_sha256 TEXT,
    snapshot_size_bytes  INTEGER NOT NULL DEFAULT 0 CHECK (snapshot_size_bytes >= 0),
    build_duration_ms    INTEGER NOT NULL DEFAULT 0 CHECK (build_duration_ms >= 0),
    error_message        TEXT,
    created_at           TEXT NOT NULL,
    UNIQUE (repo_id, tree_sha, index_kind)
);

CREATE INDEX idx_context_snapshots_repo_latest
    ON context_snapshots (repo_id, branch_name, index_kind, created_at DESC);

CREATE INDEX idx_context_snapshots_blob
    ON context_snapshots (snapshot_blob_sha256)
    WHERE snapshot_blob_sha256 IS NOT NULL;

-- 14. audit_events: Append-only security, taint, HITL, and merge provenance ledger.
CREATE TABLE audit_events (
    id                  TEXT PRIMARY KEY,
    repo_id             TEXT REFERENCES repositories(id) ON DELETE SET NULL,
    actor_user_id       TEXT REFERENCES users(id) ON DELETE SET NULL,
    actor_agent_id      TEXT REFERENCES agent_identities(id) ON DELETE SET NULL,
    capability_token_id TEXT REFERENCES capability_tokens(id) ON DELETE SET NULL,
    event_type          TEXT NOT NULL,
    severity            TEXT NOT NULL DEFAULT 'info'
                        CHECK (severity IN ('info', 'warning', 'security_block', 'critical')),
    resource_type       TEXT NOT NULL,
    resource_id         TEXT,
    outcome             TEXT NOT NULL
                        CHECK (outcome IN ('allowed', 'denied', 'succeeded', 'failed')),
    client_ip           TEXT,
    request_id          TEXT,
    metadata_json       TEXT NOT NULL DEFAULT '{}',
    created_at          TEXT NOT NULL
);

CREATE INDEX idx_audit_events_repo_time
    ON audit_events (repo_id, created_at DESC);

CREATE INDEX idx_audit_events_actor_time
    ON audit_events (actor_user_id, actor_agent_id, created_at DESC);

CREATE INDEX idx_audit_events_type_sev_time
    ON audit_events (event_type, severity, created_at DESC);

CREATE INDEX idx_audit_events_resource
    ON audit_events (resource_type, resource_id, created_at DESC);

-- +goose StatementBegin
CREATE TRIGGER trg_audit_events_no_delete
BEFORE DELETE ON audit_events
BEGIN
    SELECT RAISE(ABORT, 'audit_events is append-only: DELETE is forbidden');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_audit_events_no_content_update
BEFORE UPDATE ON audit_events
WHEN OLD.id IS NOT NEW.id
  OR OLD.event_type IS NOT NEW.event_type
  OR OLD.severity IS NOT NEW.severity
  OR OLD.resource_type IS NOT NEW.resource_type
  OR OLD.resource_id IS NOT NEW.resource_id
  OR OLD.outcome IS NOT NEW.outcome
  OR OLD.metadata_json IS NOT NEW.metadata_json
  OR OLD.created_at IS NOT NEW.created_at
BEGIN
    SELECT RAISE(ABORT, 'audit_events is append-only: content UPDATE is forbidden');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS trg_audit_events_no_content_update;
DROP TRIGGER IF EXISTS trg_audit_events_no_delete;
DROP TABLE IF EXISTS audit_events;
DROP TABLE IF EXISTS context_snapshots;
DROP TABLE IF EXISTS verification_bundles;
DROP TABLE IF EXISTS review_comments;
DROP TABLE IF EXISTS review_decisions;
DROP TABLE IF EXISTS change_revisions;
DROP TABLE IF EXISTS agent_runs;
DROP TABLE IF EXISTS changes;
DROP TABLE IF EXISTS change_stacks;
DROP TABLE IF EXISTS capability_tokens;
DROP TABLE IF EXISTS intents;
DROP TABLE IF EXISTS repositories;
DROP TABLE IF EXISTS agent_identities;
DROP TABLE IF EXISTS users;
