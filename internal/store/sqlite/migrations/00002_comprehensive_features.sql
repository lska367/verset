-- +goose Up
-- Verset Comprehensive Features Migration (Phase 2/3 Single-Node: Sessions, Orgs/Teams/RBAC,
-- Releases & Assets, Outbound Webhooks, Notifications, Idempotency, Repo Memory,
-- Mirror Extensions, Suggested Patches, Structured Diagnostics & Coverage, Token Quota Links).

-- 15. user_sessions: Browser / Web UI login sessions with CSRF binding.
CREATE TABLE user_sessions (
    session_id TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    csrf_token TEXT NOT NULL,
    user_agent TEXT NOT NULL DEFAULT '',
    ip_addr    TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_user_sessions_user_id
    ON user_sessions (user_id);

CREATE INDEX idx_user_sessions_expires_at
    ON user_sessions (expires_at);

-- 16. organizations: Multi-user repository ownership namespaces and org-level policy defaults.
CREATE TABLE organizations (
    org_id             TEXT PRIMARY KEY,
    slug               TEXT NOT NULL UNIQUE,
    display_name       TEXT NOT NULL,
    description        TEXT NOT NULL DEFAULT '',
    policy_json        TEXT NOT NULL DEFAULT '{}',
    created_by_user_id TEXT NOT NULL REFERENCES users(id),
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL
);

-- 17. organization_members: Membership roles within an organization.
CREATE TABLE organization_members (
    org_id     TEXT NOT NULL REFERENCES organizations(org_id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('owner', 'maintainer', 'member')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (org_id, user_id)
);

CREATE INDEX idx_organization_members_user
    ON organization_members (user_id, org_id);

-- 18. teams: Hierarchical organization teams for repository RBAC grants.
CREATE TABLE teams (
    team_id        TEXT PRIMARY KEY,
    org_id         TEXT NOT NULL REFERENCES organizations(org_id) ON DELETE CASCADE,
    slug           TEXT NOT NULL,
    name           TEXT NOT NULL,
    description    TEXT NOT NULL DEFAULT '',
    parent_team_id TEXT REFERENCES teams(team_id) ON DELETE SET NULL,
    created_at     TEXT NOT NULL,
    updated_at     TEXT NOT NULL,
    UNIQUE (org_id, slug)
);

CREATE INDEX idx_teams_org
    ON teams (org_id, slug);

-- 19. team_members: Team memberships with maintainer/member role.
CREATE TABLE team_members (
    team_id    TEXT NOT NULL REFERENCES teams(team_id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('maintainer', 'member')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (team_id, user_id)
);

CREATE INDEX idx_team_members_user
    ON team_members (user_id, team_id);

-- 20. repository_collaborators: Direct per-user repository permission grants.
CREATE TABLE repository_collaborators (
    repo_id    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    permission TEXT NOT NULL CHECK (permission IN ('read', 'triage', 'write', 'maintain', 'admin')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (repo_id, user_id)
);

CREATE INDEX idx_repository_collaborators_user
    ON repository_collaborators (user_id, repo_id);

-- 21. repository_teams: Per-team repository permission grants.
CREATE TABLE repository_teams (
    repo_id    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    team_id    TEXT NOT NULL REFERENCES teams(team_id) ON DELETE CASCADE,
    permission TEXT NOT NULL CHECK (permission IN ('read', 'triage', 'write', 'maintain', 'admin')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (repo_id, team_id)
);

CREATE INDEX idx_repository_teams_team
    ON repository_teams (team_id, repo_id);

-- 22. releases: Tagged repository releases with optional immutability lock & attestation blob.
CREATE TABLE releases (
    release_id              TEXT PRIMARY KEY,
    repo_id                 TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    tag_name                TEXT NOT NULL,
    target_commitish        TEXT NOT NULL DEFAULT '',
    name                    TEXT NOT NULL,
    body_markdown           TEXT NOT NULL DEFAULT '',
    is_draft                INTEGER NOT NULL DEFAULT 0 CHECK (is_draft IN (0, 1)),
    is_prerelease           INTEGER NOT NULL DEFAULT 0 CHECK (is_prerelease IN (0, 1)),
    is_immutable            INTEGER NOT NULL DEFAULT 0 CHECK (is_immutable IN (0, 1)),
    attestation_blob_sha256 TEXT NOT NULL DEFAULT '',
    created_by_user_id      TEXT NOT NULL REFERENCES users(id),
    published_at            TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL,
    UNIQUE (repo_id, tag_name)
);

CREATE INDEX idx_releases_repo_created
    ON releases (repo_id, created_at DESC);

CREATE INDEX idx_releases_attest_blob
    ON releases (attestation_blob_sha256)
    WHERE attestation_blob_sha256 != '';

-- 23. release_assets: Content-addressed release binaries and artifacts.
CREATE TABLE release_assets (
    asset_id       TEXT PRIMARY KEY,
    release_id     TEXT NOT NULL REFERENCES releases(release_id) ON DELETE CASCADE,
    repo_id        TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    content_type   TEXT NOT NULL DEFAULT 'application/octet-stream',
    size_bytes     INTEGER NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    blob_sha256    TEXT NOT NULL,
    download_count INTEGER NOT NULL DEFAULT 0 CHECK (download_count >= 0),
    created_at     TEXT NOT NULL,
    UNIQUE (release_id, name)
);

CREATE INDEX idx_release_assets_release
    ON release_assets (release_id);

CREATE INDEX idx_release_assets_blob
    ON release_assets (blob_sha256);

-- 24. outbound_webhooks: Repository event webhook subscriptions.
CREATE TABLE outbound_webhooks (
    webhook_id         TEXT PRIMARY KEY,
    repo_id            TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    url                TEXT NOT NULL,
    secret             TEXT NOT NULL DEFAULT '',
    events_json        TEXT NOT NULL DEFAULT '[]',
    is_active          INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
    created_by_user_id TEXT NOT NULL REFERENCES users(id),
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL
);

CREATE INDEX idx_outbound_webhooks_repo
    ON outbound_webhooks (repo_id, is_active);

-- 25. webhook_deliveries: Delivery ledger and retry attempts for outbound webhooks.
CREATE TABLE webhook_deliveries (
    delivery_id   TEXT PRIMARY KEY,
    webhook_id    TEXT NOT NULL REFERENCES outbound_webhooks(webhook_id) ON DELETE CASCADE,
    repo_id       TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    event_type    TEXT NOT NULL,
    payload_json  TEXT NOT NULL,
    status_code   INTEGER NOT NULL DEFAULT 0,
    response_body TEXT NOT NULL DEFAULT '',
    attempt_count INTEGER NOT NULL DEFAULT 1 CHECK (attempt_count >= 1),
    delivered_at  TEXT,
    error_message TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
);

CREATE INDEX idx_webhook_deliveries_webhook
    ON webhook_deliveries (webhook_id, created_at DESC);

CREATE INDEX idx_webhook_deliveries_repo
    ON webhook_deliveries (repo_id, created_at DESC);

-- 26. notifications: Per-user inbox notifications for reviews, plans, and merges.
CREATE TABLE notifications (
    notification_id TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repo_id         TEXT REFERENCES repositories(id) ON DELETE CASCADE,
    kind            TEXT NOT NULL,
    title           TEXT NOT NULL,
    body            TEXT NOT NULL DEFAULT '',
    target_type     TEXT NOT NULL DEFAULT '',
    target_id       TEXT NOT NULL DEFAULT '',
    is_read         INTEGER NOT NULL DEFAULT 0 CHECK (is_read IN (0, 1)),
    read_at         TEXT,
    created_at      TEXT NOT NULL
);

CREATE INDEX idx_notifications_user_read_created
    ON notifications (user_id, is_read, created_at DESC);

-- 27. idempotency_records: HTTP idempotency key cache with TTL expiration.
CREATE TABLE idempotency_records (
    cache_key     TEXT PRIMARY KEY,
    method        TEXT NOT NULL,
    path          TEXT NOT NULL,
    request_hash  TEXT NOT NULL,
    status_code   INTEGER NOT NULL,
    content_type  TEXT NOT NULL DEFAULT 'application/json',
    response_body BLOB NOT NULL,
    expires_at    TEXT NOT NULL,
    created_at    TEXT NOT NULL
);

CREATE INDEX idx_idempotency_records_expires
    ON idempotency_records (expires_at);

-- 28. repo_memory_entries: Structured persistent per-repository knowledge entries.
CREATE TABLE repo_memory_entries (
    memory_id     TEXT PRIMARY KEY,
    repo_id       TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    key           TEXT NOT NULL,
    category      TEXT NOT NULL DEFAULT 'general',
    content       TEXT NOT NULL,
    source_run_id TEXT NOT NULL DEFAULT '',
    updated_by    TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    UNIQUE (repo_id, key)
);

CREATE INDEX idx_repo_memory_entries_repo_cat
    ON repo_memory_entries (repo_id, category, updated_at DESC);

-- Extend repositories with organization ownership and bidirectional mirror fields.
ALTER TABLE repositories ADD COLUMN org_id TEXT REFERENCES organizations(org_id) ON DELETE SET NULL;
ALTER TABLE repositories ADD COLUMN mirror_provider TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN mirror_upstream_trunk_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN mirror_webhook_secret_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN mirror_bidirectional INTEGER NOT NULL DEFAULT 0 CHECK (mirror_bidirectional IN (0, 1));
ALTER TABLE repositories ADD COLUMN mirror_remote_api_base TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_repositories_org_id
    ON repositories (org_id)
    WHERE org_id IS NOT NULL;

-- Extend review_comments with inline suggested patch support.
ALTER TABLE review_comments ADD COLUMN suggested_patch TEXT NOT NULL DEFAULT '';
ALTER TABLE review_comments ADD COLUMN suggestion_applied_rev_id TEXT NOT NULL DEFAULT '';

-- Extend verification_bundles with token quota linkage, structured diagnostics, and coverage reports.
ALTER TABLE verification_bundles ADD COLUMN triggered_by_token_id TEXT REFERENCES capability_tokens(id) ON DELETE SET NULL;
ALTER TABLE verification_bundles ADD COLUMN diagnostics_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE verification_bundles ADD COLUMN coverage_report_json TEXT NOT NULL DEFAULT '{}';

CREATE INDEX idx_verification_bundles_token_status
    ON verification_bundles (triggered_by_token_id, status)
    WHERE triggered_by_token_id IS NOT NULL;

CREATE INDEX idx_verification_bundles_repo_status
    ON verification_bundles (repo_id, status);

-- +goose Down
DROP INDEX IF EXISTS idx_verification_bundles_repo_status;
DROP INDEX IF EXISTS idx_verification_bundles_token_status;
ALTER TABLE verification_bundles DROP COLUMN coverage_report_json;
ALTER TABLE verification_bundles DROP COLUMN diagnostics_json;
ALTER TABLE verification_bundles DROP COLUMN triggered_by_token_id;

ALTER TABLE review_comments DROP COLUMN suggestion_applied_rev_id;
ALTER TABLE review_comments DROP COLUMN suggested_patch;

DROP INDEX IF EXISTS idx_repositories_org_id;
ALTER TABLE repositories DROP COLUMN mirror_remote_api_base;
ALTER TABLE repositories DROP COLUMN mirror_bidirectional;
ALTER TABLE repositories DROP COLUMN mirror_webhook_secret_ref;
ALTER TABLE repositories DROP COLUMN mirror_upstream_trunk_branch;
ALTER TABLE repositories DROP COLUMN mirror_provider;
ALTER TABLE repositories DROP COLUMN org_id;

DROP TABLE IF EXISTS repo_memory_entries;
DROP TABLE IF EXISTS idempotency_records;
DROP TABLE IF EXISTS notifications;
DROP TABLE IF EXISTS webhook_deliveries;
DROP TABLE IF EXISTS outbound_webhooks;
DROP TABLE IF EXISTS release_assets;
DROP TABLE IF EXISTS releases;
DROP TABLE IF EXISTS repository_teams;
DROP TABLE IF EXISTS repository_collaborators;
DROP TABLE IF EXISTS team_members;
DROP TABLE IF EXISTS teams;
DROP TABLE IF EXISTS organization_members;
DROP TABLE IF EXISTS organizations;
DROP TABLE IF EXISTS user_sessions;
