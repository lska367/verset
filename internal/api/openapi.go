package api

import (
	"encoding/json"
	"net/http"
	"sync"
)

var (
	openAPIOnce  sync.Once
	openAPIBytes []byte
)

func (s *Router) handleOpenAPISpec(w http.ResponseWriter, _ *http.Request) {
	openAPIOnce.Do(func() {
		spec := buildOpenAPISpec()
		b, err := json.MarshalIndent(spec, "", "  ")
		if err != nil {
			b = []byte(`{"openapi":"3.1.0","info":{"title":"Verset API","version":"1.0.0"},"paths":{}}`)
		}
		openAPIBytes = b
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openAPIBytes)
}

func openAPIOp(summary, tag string, authReq bool, respCode string) map[string]any {
	op := map[string]any{
		"summary": summary,
		"tags":    []string{tag},
		"responses": map[string]any{
			respCode: map[string]any{"description": "Success"},
			"400":    map[string]any{"description": "Bad Request", "content": map[string]any{"application/problem+json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/ProblemDetail"}}}},
			"401":    map[string]any{"description": "Unauthorized"},
			"403":    map[string]any{"description": "Forbidden"},
			"404":    map[string]any{"description": "Not Found"},
		},
	}
	if authReq {
		op["security"] = []map[string]any{
			{"bearerAuth": []string{}},
			{"cookieAuth": []string{}},
		}
	} else {
		op["security"] = []map[string]any{}
	}
	return op
}

func buildOpenAPISpec() map[string]any {
	repoPrefix := "/api/v1/repositories/{owner}/{repo}"
	paths := map[string]any{
		"/metrics": map[string]any{
			"get": openAPIOp("Prometheus metrics exposition v0.0.4", "Observability", false, "200"),
		},
		"/api/v1/healthz": map[string]any{
			"get": openAPIOp("Control-plane health and version diagnostics", "Observability", false, "200"),
		},
		"/api/v1/metrics": map[string]any{
			"get": openAPIOp("Prometheus metrics exposition v0.0.4 (API alias)", "Observability", false, "200"),
		},
		"/api/v1/openapi.json": map[string]any{
			"get": openAPIOp("OpenAPI 3.1 machine-readable API specification", "Observability", false, "200"),
		},
		"/api/v1/auth/login": map[string]any{
			"post": openAPIOp("Authenticate human user and issue HttpOnly session + CSRF cookies", "Auth", false, "200"),
		},
		"/api/v1/auth/logout": map[string]any{
			"post": openAPIOp("Revoke active browser session and clear auth cookies", "Auth", false, "200"),
		},
		"/api/v1/auth/session": map[string]any{
			"get": openAPIOp("Inspect currently authenticated human session or PAT", "Auth", true, "200"),
		},
		"/api/v1/users": map[string]any{
			"get":  openAPIOp("List or search users directory (with ?q=&role=&status=; emails reserved for admin/self)", "Users", true, "200"),
			"post": openAPIOp("Create human user (admin only)", "Users", true, "201"),
		},
		"/api/v1/users/{user_id}": map[string]any{
			"get":    openAPIOp("Get user profile (admin or self)", "Users", true, "200"),
			"patch":  openAPIOp("Update user profile or role/status", "Users", true, "200"),
			"delete": openAPIOp("Delete user (admin only)", "Users", true, "200"),
		},
		"/api/v1/users/{user_id}/profile": map[string]any{
			"get": openAPIOp("Get safe user profile by ID or username with memberships and RBAC-filtered repositories", "Users", true, "200"),
		},
		"/api/v1/users/{user_id}/password": map[string]any{
			"put": openAPIOp("Update user password", "Users", true, "200"),
		},
		"/api/v1/me/ssh-keys": map[string]any{
			"get":    openAPIOp("List own SSH public keys", "Users", true, "200"),
			"post":   openAPIOp("Register SSH public key", "Users", true, "201"),
			"delete": openAPIOp("Delete own SSH public key by query id", "Users", true, "200"),
		},
		"/api/v1/me/ssh-keys/{key_id}": map[string]any{
			"delete": openAPIOp("Delete own SSH public key", "Users", true, "200"),
		},
		"/api/v1/users/{user_id}/ssh-keys": map[string]any{
			"get":    openAPIOp("List user SSH public keys", "Users", true, "200"),
			"post":   openAPIOp("Add SSH public key for user", "Users", true, "201"),
			"delete": openAPIOp("Delete user SSH public key by query id", "Users", true, "200"),
		},
		"/api/v1/users/{user_id}/ssh-keys/{key_id}": map[string]any{
			"delete": openAPIOp("Delete user SSH public key", "Users", true, "200"),
		},
		"/api/v1/tokens/pat": map[string]any{
			"get":  openAPIOp("List authenticated user's personal access tokens (vsp_)", "Tokens", true, "200"),
			"post": openAPIOp("Mint a new personal access token (vsp_)", "Tokens", true, "201"),
		},
		"/api/v1/tokens/pat/{token_id}": map[string]any{
			"delete": openAPIOp("Revoke a personal access token", "Tokens", true, "200"),
		},
		"/api/v1/agents": map[string]any{
			"get":  openAPIOp("List agent identities", "Agents", true, "200"),
			"post": openAPIOp("Register a new first-class agent identity", "Agents", true, "201"),
		},
		"/api/v1/agents/{agent_id}": map[string]any{
			"patch": openAPIOp("Update agent identity status, card, or public key", "Agents", true, "200"),
		},
		"/api/v1/orgs": map[string]any{
			"get":  openAPIOp("List or search organizations with member, team, and repository counts (?q=)", "Organizations", true, "200"),
			"post": openAPIOp("Create organization", "Organizations", true, "201"),
		},
		"/api/v1/orgs/{org}": map[string]any{
			"get":    openAPIOp("Get organization details and summary counts", "Organizations", true, "200"),
			"patch":  openAPIOp("Update organization settings", "Organizations", true, "200"),
			"delete": openAPIOp("Delete organization", "Organizations", true, "200"),
		},
		"/api/v1/orgs/{org}/repositories": map[string]any{
			"get": openAPIOp("List RBAC-accessible repositories belonging to organization", "Organizations", true, "200"),
		},
		"/api/v1/orgs/{org}/members": map[string]any{
			"get": openAPIOp("List organization members", "Organizations", true, "200"),
			"put": openAPIOp("Add or update organization member", "Organizations", true, "200"),
		},
		"/api/v1/orgs/{org}/members/{user_id}": map[string]any{
			"put":    openAPIOp("Upsert organization member role", "Organizations", true, "200"),
			"delete": openAPIOp("Remove organization member", "Organizations", true, "200"),
		},
		"/api/v1/orgs/{org}/teams": map[string]any{
			"get":  openAPIOp("List teams in organization", "Organizations", true, "200"),
			"post": openAPIOp("Create team in organization", "Organizations", true, "201"),
		},
		"/api/v1/orgs/{org}/teams/{team}": map[string]any{
			"get":    openAPIOp("Get team details", "Organizations", true, "200"),
			"patch":  openAPIOp("Update team metadata or parent", "Organizations", true, "200"),
			"delete": openAPIOp("Delete team", "Organizations", true, "200"),
		},
		"/api/v1/orgs/{org}/teams/{team}/members": map[string]any{
			"get": openAPIOp("List team members", "Organizations", true, "200"),
			"put": openAPIOp("Add or update team member", "Organizations", true, "200"),
		},
		"/api/v1/orgs/{org}/teams/{team}/members/{user_id}": map[string]any{
			"put":    openAPIOp("Upsert team member role", "Organizations", true, "200"),
			"delete": openAPIOp("Remove team member", "Organizations", true, "200"),
		},
		"/api/v1/search": map[string]any{
			"get": openAPIOp("Unified RBAC-filtered global search across repositories, code, stacks, intents, organizations, and users", "Platform", true, "200"),
		},
		"/api/v1/mission-control": map[string]any{
			"get": openAPIOp("RBAC-filtered Coding Agent Mission Control dashboard metrics, pending HITL queues, active tokens, runs, and audit feed", "Platform", true, "200"),
		},
		"/api/v1/notifications": map[string]any{
			"get": openAPIOp("List authenticated user notifications", "Events", true, "200"),
		},
		"/api/v1/notifications/read-all": map[string]any{
			"post": openAPIOp("Mark all notifications read for current user", "Events", true, "200"),
		},
		"/api/v1/notifications/{notification_id}/read": map[string]any{
			"post": openAPIOp("Mark a single notification read", "Events", true, "200"),
		},
		"/api/v1/events/stream": map[string]any{
			"get": openAPIOp("Server-Sent Events (SSE) live stream with 20s heartbeat", "Events", true, "200"),
		},
		"/api/v1/audit-events": map[string]any{
			"get": openAPIOp("Global admin audit ledger with filtering and JSON/CSV export", "Audit", true, "200"),
		},
		"/api/v1/otel/v1/traces": map[string]any{
			"post": openAPIOp("OTLP/HTTP JSON trace collector bridge for AgentRuns", "Telemetry", true, "200"),
		},
		"/api/v1/webhooks/upstream/{provider}": map[string]any{
			"post": openAPIOp("Ingest signed upstream forge webhooks (github/gitlab/forgejo/gitea)", "Webhooks", false, "200"),
		},
		"/api/v1/verification-bundles/{bundle_id}/ingest": map[string]any{
			"post": openAPIOp("Ingest external CI verification results, SARIF 2.1.0, and Cobertura XML", "Verification", false, "200"),
		},
		"/api/v1/repositories": map[string]any{
			"get":  openAPIOp("List and filter repositories accessible to caller (?q=&visibility=&org=&owner=&archived=&sort=updated|name|stacks&limit=&offset=)", "Repositories", true, "200"),
			"post": openAPIOp("Create a new Jujutsu/Git repository (optionally under org_slug or org_id)", "Repositories", true, "201"),
		},
		repoPrefix: map[string]any{
			"get":    openAPIOp("Get repository metadata and policy", "Repositories", true, "200"),
			"patch":  openAPIOp("Update repository settings and policy", "Repositories", true, "200"),
			"delete": openAPIOp("Delete repository (owner/admin only)", "Repositories", true, "200"),
		},
		repoPrefix + "/mirror": map[string]any{
			"put": openAPIOp("Configure repository upstream mirror settings", "Mirror", true, "200"),
		},
		repoPrefix + "/mirror/sync": map[string]any{
			"post": openAPIOp("Trigger immediate upstream mirror pull sync", "Mirror", true, "200"),
		},
		repoPrefix + "/mirror/push": map[string]any{
			"post": openAPIOp("Push trunk or ChangeStack to upstream forge (opt-in bidirectional mirror)", "Mirror", true, "200"),
		},
		repoPrefix + "/collaborators": map[string]any{
			"get": openAPIOp("List repository collaborators", "Repositories", true, "200"),
			"put": openAPIOp("Upsert repository collaborator", "Repositories", true, "200"),
		},
		repoPrefix + "/collaborators/{user_id}": map[string]any{
			"put":    openAPIOp("Upsert repository collaborator permission", "Repositories", true, "200"),
			"delete": openAPIOp("Remove repository collaborator", "Repositories", true, "200"),
		},
		repoPrefix + "/teams": map[string]any{
			"get": openAPIOp("List teams granted access to repository", "Repositories", true, "200"),
			"put": openAPIOp("Grant or update team access to repository", "Repositories", true, "200"),
		},
		repoPrefix + "/teams/{team_id}": map[string]any{
			"put":    openAPIOp("Upsert team permission on repository", "Repositories", true, "200"),
			"delete": openAPIOp("Revoke team access to repository", "Repositories", true, "200"),
		},
		repoPrefix + "/tokens": map[string]any{
			"get":  openAPIOp("List capability tokens for repository", "Tokens", true, "200"),
			"post": openAPIOp("Mint a single-repo scoped agent capability token (vsc_)", "Tokens", true, "201"),
		},
		repoPrefix + "/tokens/{token_id}": map[string]any{
			"delete": openAPIOp("Revoke capability token", "Tokens", true, "200"),
		},
		repoPrefix + "/tokens/{token_id}/untaint": map[string]any{
			"post": openAPIOp("Human-in-the-loop untaint of capability token", "Tokens", true, "200"),
		},
		repoPrefix + "/intents": map[string]any{
			"get":  openAPIOp("List repository intents", "Intents", true, "200"),
			"post": openAPIOp("Create intent / specification", "Intents", true, "201"),
		},
		repoPrefix + "/intents/{intent_id}": map[string]any{
			"get": openAPIOp("Get intent and linked candidate stacks", "Intents", true, "200"),
		},
		repoPrefix + "/intents/{intent_id}/compare-stacks": map[string]any{
			"get": openAPIOp("Best-of-N side-by-side comparison matrix of candidate stacks linked to intent", "Intents", true, "200"),
		},
		repoPrefix + "/intents/{intent_id}/plan": map[string]any{
			"post": openAPIOp("Propose structured execution plan for HITL-1 Plan Gate", "Intents", true, "200"),
		},
		repoPrefix + "/intents/{intent_id}/plan/decision": map[string]any{
			"post": openAPIOp("Approve, request revisions, or abandon proposed plan (human-only)", "Intents", true, "200"),
		},
		repoPrefix + "/stacks": map[string]any{
			"get": openAPIOp("List change stacks with rebase status and Best-of-N metadata", "Stacks", true, "200"),
		},
		repoPrefix + "/stacks/{stack_id}": map[string]any{
			"get": openAPIOp("Get change stack detail and ordered changes", "Stacks", true, "200"),
		},
		repoPrefix + "/stacks/{stack_id}/merge": map[string]any{
			"post": openAPIOp("Merge approved, verified change stack into trunk (human-only)", "Stacks", true, "200"),
		},
		repoPrefix + "/stacks/{stack_id}/close": map[string]any{
			"post": openAPIOp("Close an open change stack (human-only)", "Stacks", true, "200"),
		},
		repoPrefix + "/stacks/{stack_id}/reopen": map[string]any{
			"post": openAPIOp("Reopen a closed change stack (human-only)", "Stacks", true, "200"),
		},
		repoPrefix + "/stacks/{stack_id}/rebase": map[string]any{
			"post": openAPIOp("Rebase an open change stack onto trunk preserving tree-identical approvals", "Stacks", true, "200"),
		},
		repoPrefix + "/stacks/{stack_id}/select": map[string]any{
			"post": openAPIOp("Select winning Best-of-N candidate stack for an intent", "Stacks", true, "200"),
		},
		repoPrefix + "/changes/{jj_change_id}/diff": map[string]any{
			"get": openAPIOp("Get change unified diff with Agent Trace line attributions", "Reviews", true, "200"),
		},
		repoPrefix + "/changes/{jj_change_id}/comments": map[string]any{
			"get":  openAPIOp("List line-anchored review comments", "Reviews", true, "200"),
			"post": openAPIOp("Create review comment with optional suggested_patch", "Reviews", true, "201"),
		},
		repoPrefix + "/changes/{jj_change_id}/comments/{comment_id}/resolve": map[string]any{
			"post": openAPIOp("Resolve a review comment (human-only)", "Reviews", true, "200"),
		},
		repoPrefix + "/comments/{comment_id}/apply-suggestion": map[string]any{
			"post": openAPIOp("Apply a comment's suggested_patch as a new ChangeRevision (human-only)", "Reviews", true, "200"),
		},
		repoPrefix + "/changes/{jj_change_id}/reviews": map[string]any{
			"get":  openAPIOp("List review decisions for change", "Reviews", true, "200"),
			"post": openAPIOp("Submit Author/Approver-isolated review decision", "Reviews", true, "201"),
		},
		repoPrefix + "/agent-runs": map[string]any{
			"post": openAPIOp("Report an AgentRun with OTel GenAI usage and Agent Trace", "Telemetry", true, "201"),
		},
		repoPrefix + "/runs": map[string]any{
			"get": openAPIOp("List repository-wide AgentRuns (?limit=50&status=&stack_id=&intent_id=)", "Telemetry", true, "200"),
		},
		repoPrefix + "/changes/{jj_change_id}/agent-runs": map[string]any{
			"get": openAPIOp("List AgentRuns linked to a change", "Telemetry", true, "200"),
		},
		repoPrefix + "/verifications/trigger": map[string]any{
			"post": openAPIOp("Trigger isolated verification bundle run", "Verification", true, "200"),
		},
		repoPrefix + "/verifications/bundles": map[string]any{
			"post": openAPIOp("Ingest verification bundle result", "Verification", false, "200"),
		},
		repoPrefix + "/verifications": map[string]any{
			"get": openAPIOp("List verification bundles for repository or change", "Verification", true, "200"),
		},
		repoPrefix + "/verifications/{bundle_id}": map[string]any{
			"get": openAPIOp("Get verification bundle with diagnostics, coverage, and attestation metadata", "Verification", true, "200"),
		},
		repoPrefix + "/verifications/{bundle_id}/attestation": map[string]any{
			"get": openAPIOp("Retrieve in-toto DSSE v1 attestation envelope and decoded statement", "Verification", true, "200"),
		},
		repoPrefix + "/verifications/{bundle_id}/attestation/verify": map[string]any{
			"post": openAPIOp("Verify Ed25519 DSSE cryptographic signature for verification bundle", "Verification", true, "200"),
		},
		repoPrefix + "/blobs/{sha256}": map[string]any{
			"get": openAPIOp("Download repository-owned content-addressed blob", "Blobs", true, "200"),
		},
		repoPrefix + "/tree": map[string]any{
			"get": openAPIOp("Browse repository tree at ref and path", "Code", true, "200"),
		},
		repoPrefix + "/blob": map[string]any{
			"get": openAPIOp("Read file blob at ref and path (honors read_deny_path_globs for agents)", "Code", true, "200"),
		},
		repoPrefix + "/blame": map[string]any{
			"get": openAPIOp("Line-by-line git blame attribution", "Code", true, "200"),
		},
		repoPrefix + "/commits": map[string]any{
			"get": openAPIOp("List commit history for ref and optional path", "Code", true, "200"),
		},
		repoPrefix + "/branches": map[string]any{
			"get":  openAPIOp("List Git branches", "Code", true, "200"),
			"post": openAPIOp("Create Git branch", "Code", true, "201"),
		},
		repoPrefix + "/branches/{branch}": map[string]any{
			"delete": openAPIOp("Delete unprotected Git branch", "Code", true, "200"),
		},
		repoPrefix + "/tags": map[string]any{
			"get":  openAPIOp("List Git tags", "Code", true, "200"),
			"post": openAPIOp("Create Git tag", "Code", true, "201"),
		},
		repoPrefix + "/tags/{tag}": map[string]any{
			"delete": openAPIOp("Delete mutable Git tag (blocks immutable release tags)", "Code", true, "200"),
		},
		repoPrefix + "/compare": map[string]any{
			"get": openAPIOp("Compare two Git refs (commits, files, unified diff)", "Code", true, "200"),
		},
		repoPrefix + "/archive/{ref}": map[string]any{
			"get": openAPIOp("Download repository archive in tar.gz or zip format", "Code", true, "200"),
		},
		repoPrefix + "/codeowners": map[string]any{
			"get": openAPIOp("Inspect parsed CODEOWNERS rules and match paths", "Code", true, "200"),
		},
		repoPrefix + "/agents-md": map[string]any{
			"get": openAPIOp("Resolve nearest AGENTS.md instructions for ref", "Code", true, "200"),
		},
		repoPrefix + "/search": map[string]any{
			"get": openAPIOp("RE2-safe lexical code search over repository tree", "Code", true, "200"),
		},
		repoPrefix + "/memory": map[string]any{
			"get": openAPIOp("List persistent repository memory entries", "Memory", true, "200"),
			"put": openAPIOp("Upsert a repository memory entry", "Memory", true, "200"),
		},
		repoPrefix + "/memory/{key}": map[string]any{
			"get":    openAPIOp("Get repository memory entry by key", "Memory", true, "200"),
			"put":    openAPIOp("Upsert repository memory entry by key", "Memory", true, "200"),
			"delete": openAPIOp("Delete repository memory entry by key", "Memory", true, "200"),
		},
		repoPrefix + "/releases": map[string]any{
			"get":  openAPIOp("List repository releases", "Releases", true, "200"),
			"post": openAPIOp("Create repository release", "Releases", true, "201"),
		},
		repoPrefix + "/releases/{release_id}": map[string]any{
			"get":    openAPIOp("Get release detail and assets", "Releases", true, "200"),
			"patch":  openAPIOp("Update mutable release", "Releases", true, "200"),
			"delete": openAPIOp("Delete mutable release", "Releases", true, "200"),
		},
		repoPrefix + "/releases/{release_id}/lock": map[string]any{
			"post": openAPIOp("Cryptographically sign and permanently lock release & tag as immutable", "Releases", true, "200"),
		},
		repoPrefix + "/releases/{release_id}/assets": map[string]any{
			"post": openAPIOp("Upload release asset blob to mutable release", "Releases", true, "201"),
		},
		repoPrefix + "/releases/{release_id}/assets/{asset_id}/download": map[string]any{
			"get": openAPIOp("Stream release asset blob and increment download count", "Releases", true, "200"),
		},
		repoPrefix + "/webhooks": map[string]any{
			"get":  openAPIOp("List repository outbound webhooks", "Webhooks", true, "200"),
			"post": openAPIOp("Register SSRF-validated outbound webhook", "Webhooks", true, "201"),
		},
		repoPrefix + "/webhooks/{webhook_id}": map[string]any{
			"patch":  openAPIOp("Update outbound webhook configuration", "Webhooks", true, "200"),
			"delete": openAPIOp("Delete outbound webhook", "Webhooks", true, "200"),
		},
		repoPrefix + "/webhooks/{webhook_id}/deliveries": map[string]any{
			"get": openAPIOp("List outbound webhook delivery attempts", "Webhooks", true, "200"),
		},
		repoPrefix + "/webhooks/{webhook_id}/deliveries/{delivery_id}/redeliver": map[string]any{
			"post": openAPIOp("Redeliver an outbound webhook event", "Webhooks", true, "200"),
		},
		repoPrefix + "/audit-events": map[string]any{
			"get": openAPIOp("Query repository audit ledger with time range filtering and JSON/CSV export", "Audit", true, "200"),
		},
	}

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "Verset Control Plane API",
			"version":     "1.0.0",
			"description": "Zero-trust Jujutsu/Git control plane API for human-in-the-loop agentic software development.",
		},
		"servers": []map[string]any{
			{"url": "/", "description": "Current Verset server"},
		},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{
					"type":         "http",
					"scheme":       "bearer",
					"bearerFormat": "vsp_ (human PAT) or vsc_ (single-repo agent capability token)",
				},
				"cookieAuth": map[string]any{
					"type": "apiKey",
					"in":   "cookie",
					"name": "verset_session",
				},
				"csrfHeader": map[string]any{
					"type": "apiKey",
					"in":   "header",
					"name": "X-CSRF-Token",
				},
			},
			"schemas": map[string]any{
				"ProblemDetail": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":           map[string]any{"type": "string"},
						"title":          map[string]any{"type": "string"},
						"status":         map[string]any{"type": "integer"},
						"code":           map[string]any{"type": "string"},
						"detail":         map[string]any{"type": "string"},
						"request_id":     map[string]any{"type": "string"},
						"timestamp":      map[string]any{"type": "string", "format": "date-time"},
						"audit_event_id": map[string]any{"type": "string"},
					},
					"required": []string{"type", "title", "status", "code", "detail"},
				},
				"Repository": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":             map[string]any{"type": "string"},
						"owner_slug":     map[string]any{"type": "string"},
						"name":           map[string]any{"type": "string"},
						"visibility":     map[string]any{"type": "string", "enum": []string{"private", "internal", "public"}},
						"default_branch": map[string]any{"type": "string"},
					},
				},
				"ChangeStack": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":          map[string]any{"type": "string"},
						"status":      map[string]any{"type": "string", "enum": []string{"open", "merging", "merged", "closed"}},
						"is_selected": map[string]any{"type": "boolean"},
						"rank":        map[string]any{"type": []string{"integer", "null"}},
					},
				},
				"VerificationBundle": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":                      map[string]any{"type": "string"},
						"status":                  map[string]any{"type": "string"},
						"attestation_format":      map[string]any{"type": "string"},
						"attestation_blob_sha256": map[string]any{"type": []string{"string", "null"}},
					},
				},
				"Release": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"release_id":              map[string]any{"type": "string"},
						"tag_name":                map[string]any{"type": "string"},
						"is_immutable":            map[string]any{"type": "boolean"},
						"attestation_blob_sha256": map[string]any{"type": "string"},
					},
				},
			},
		},
		"paths": paths,
	}
}
